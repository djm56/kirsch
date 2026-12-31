package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/workspace"
)

// ApplyPatch applies a unified diff to files in the workspace.
// The order of operations is critical: parse → resolve → dry-run → approval → commit.
// No approval prompt is shown for patches that would fail or escape the workspace.
// A context done by the time approval returns stops the patch before commit,
// with nothing written. So does a target file that changed while the patch
// waited for approval: Commit refuses the whole patch and the user's edit stays.
//
// Checkpoints, when set, is asked to save the state of every touched file after
// approval and immediately before Commit (m8-d6). A patch whose checkpoint
// cannot be saved is not applied.
type ApplyPatch struct {
	WS       *workspace.Workspace
	Approver Approver
	// Checkpoints saves a checkpoint before each commit. Nil means none is
	// taken: the tool's own tests build the tool without one. The app always
	// sets it.
	Checkpoints Checkpointer
	// Touches, when set, records the files this tool writes, for git_commit (m8-d9).
	// Begin runs after the approval and the context check and before the
	// checkpoint; Applied runs right after Commit succeeded. Nil means nothing is
	// recorded, as with Checkpoints; production leaves it nil until the commit tool
	// is wired in.
	Touches *TouchSet
}

// Checkpointer saves the state of the files a patch will change, so the patch
// can be undone later. It is a narrow interface for the same reason Approver
// is: the implementation lives in internal/app, which imports this package.
type Checkpointer interface {
	// Begin saves the state of every file the patch will touch and returns the
	// open checkpoint. changes holds the resolved (absolute, symlink-free) paths
	// that patch.Stage was given. A non-nil error means no checkpoint was saved
	// and the patch must not be applied; nothing is left open then.
	//
	// A returned PatchCheckpoint is open: the caller must call exactly one of its
	// Applied or Failed, because Begin may hold a lock that only they release.
	Begin(ctx context.Context, changes []patch.FileChange) (PatchCheckpoint, error)
}

// PatchCheckpoint is a checkpoint that Begin saved and that the patch's commit
// has not yet sealed or abandoned.
type PatchCheckpoint interface {
	// Applied seals the checkpoint after a successful Commit. It returns a note
	// for the tool result: "" when sealed, else why it was not.
	Applied(ctx context.Context) string
	// Failed abandons the checkpoint after Commit returned cause, or after the
	// patch stopped some other way (a panic). It returns a note for the tool
	// result, "" when there is nothing to add; the note names where the saved
	// state is when the tree may be half changed.
	Failed(ctx context.Context, cause error) string
}

// errPatchAbandoned is the cause given to PatchCheckpoint.Failed when Invoke
// leaves after Begin without reaching a Commit result, which only a panic does.
var errPatchAbandoned = errors.New("the patch stopped before it finished")

// Approver is the narrow interface for requesting patch approval.
// It is not the full app.Approver to avoid a compile cycle (app imports tool).
type Approver interface {
	// Request blocks until the user responds to the approval request.
	// It never returns before the user presses y/n/a.
	Request(ctx context.Context, req ApprovalRequest) policy.Decision

	// Resolve is called from the TUI's Update and must never block.
	// It records the decision and unblocks a pending Request.
	Resolve(id int64, decision policy.Decision)

	// Refused tells the approver that a tool refused something by policy before
	// it asked for an approval: a command a deny entry matches, a working folder
	// or a patch path the workspace refuses (its denylist or its containment). No
	// request exists for it, so nothing else records it. kind is "command", "patch"
	// or "tool" (a shadow run's refusing tool, m8-d4) and reason is the tool's own
	// text. It must never block and has no result. An approver that counts refusals
	// (the App, when an approval policy file is loaded, or always in a shadow run)
	// counts this one; any other ignores it.
	Refused(kind, reason string)
}

// refused tells a, when it is not nil, about a policy refusal made before
// approval was asked (Approver.Refused). A nil approver is allowed, since a
// refusal path must not panic on a tool built without one.
func refused(a Approver, kind, reason string) {
	if a != nil {
		a.Refused(kind, reason)
	}
}

// refusedByWorkspace tells a about the failure res that resolve returned for
// path: it reports it when the workspace refused the path by policy (the
// denylist, containment, a link out: KindWorkspaceViolation), and when the path
// is absolute (amended 2026-12-29, m8-d3 review 7b W2).
//
// An absolute path is a path outside the workspace by the caller's own words: the
// workspace refuses it as malformed input (Resolve returns InvalidPath, which
// resolve maps to KindToolInputInvalid), but the effect is the same as for
// "../etc/hosts", which is a violation and counts. With an approval file loaded
// the restrictive reading is that both count, so the run does not exit 0 after
// the agent reached for /etc/hosts.
//
// The line falls here. Reported: a violation of any kind, and an absolute path.
// Not reported: an empty path (the only other input Resolve calls invalid), a path
// holding a NUL byte (text no filesystem takes, so no path outside the workspace
// is named; the failed lookup that results is not a policy refusal), and
// everything that is not a path problem, which never reaches this function (an
// unparseable patch, a file that is not there). A result that is not a failure
// reports nothing either. path is the string the tool passed to resolve, as the
// caller wrote it.
func refusedByWorkspace(a Approver, kind, path string, res Result) {
	if res.Error == nil || strings.ContainsRune(path, 0) {
		return
	}
	switch {
	case res.Error.Kind == KindWorkspaceViolation:
		refused(a, kind, res.Error.Message)
	case res.Error.Kind == KindToolInputInvalid && filepath.IsAbs(path):
		refused(a, kind, res.Error.Message)
	}
}

// ApprovalRequest carries the information the approver needs to present to the user.
type ApprovalRequest struct {
	ID          int64
	Operation   policy.Operation
	Description string
	Changes     []patch.FileChange
	Argv        []string // Command argv for session grant; nil for patches
	// Cwd is the working folder of a command, cleaned and relative to the
	// workspace root ("." for the root), the folder run_command passes to the
	// policy. It is empty for a patch.
	Cwd string
	// Commit is the commit a git_commit call asks the user to approve: the message,
	// the branch, the files and the files left out. It is set only when Operation is
	// OperationCommit and is nil for a command and a patch.
	Commit *CommitProposal
}

type applyPatchInput struct {
	Diff        string `json:"diff"`
	Description string `json:"description"`
}

// Name implements Tool.
func (t *ApplyPatch) Name() string { return "apply_patch" }

// Description implements Tool.
func (t *ApplyPatch) Description() string {
	return "Apply a unified diff to files in the workspace. " +
		"The diff is validated before anything is applied. Depending on the operator's patch level, " +
		"the patch is either shown to the user for approval or applied without asking. " +
		"Send one change per file: a patch that changes, renames or deletes the same file twice is refused."
}

// Schema implements Tool.
func (t *ApplyPatch) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "diff": {
      "type": "string",
      "description": "A unified diff (git diff format). Parsed and applied to workspace-relative paths."
    },
    "description": {
      "type": "string",
      "description": "Human-readable description of what the patch does."
    }
  },
  "required": ["diff"],
  "additionalProperties": false
}`)
}

// Invoke implements Tool.
func (t *ApplyPatch) Invoke(ctx context.Context, raw json.RawMessage) Result {
	var in applyPatchInput
	if e := DecodeInput(raw, &in); e != nil {
		return Result{OK: false, Error: e, DisplaySummary: e.Message}
	}

	// Step 1: Parse the diff.
	changes, err := patch.Parse([]byte(in.Diff))
	if err != nil {
		return t.mapParseError(err)
	}

	// Step 2: Resolve every path — both targets and rename sources.
	resolvedChanges := make([]patch.FileChange, len(changes))
	for i, change := range changes {
		resolvedChanges[i] = change

		// Resolve the target path
		abs, res, bad := resolve(t.WS, change.Path)
		if bad {
			refusedByWorkspace(t.Approver, "patch", change.Path, res)
			return res
		}
		resolvedChanges[i].Path = abs

		// Resolve rename source if present
		if change.OldPath != "" {
			absOld, res, bad := resolve(t.WS, change.OldPath)
			if bad {
				refusedByWorkspace(t.Approver, "patch", change.OldPath, res)
				return res
			}
			resolvedChanges[i].OldPath = absOld
		}
	}

	// Step 3: Dry-run the application against temp copies.
	handle, err := patch.Stage(resolvedChanges)
	if err != nil {
		return t.mapApplyError(err)
	}
	// Handle is now staged. If anything goes wrong from here, we must discard it.

	// Ensure the handle is discarded if the approval flow does not complete normally.
	// The patch.StageHandle.Discard method checks state internally: it only succeeds
	// if the handle is in StateStaged, and returns ErrInvalidState otherwise. This
	// prevents double-discard and ensures discard does not fire after a successful commit.
	defer func() {
		_ = handle.Discard()
	}()

	// Step 4: Request approval (never for a patch that would fail).
	// The approval ID is the app-side tool invocation ID carried in ctx.
	decision := t.Approver.Request(ctx, ApprovalRequest{
		ID:          ToolIDFrom(ctx),
		Operation:   policy.OperationPatch,
		Description: in.Description,
		Changes:     changes, // Send original changes (with relative paths) for display
	})

	// Step 5: On approval, commit; on denial, discard.
	// DecisionAllow means allow once; DecisionSession means allow and record a grant.
	// Both mean we proceed. Any other decision means denial.
	if decision != policy.DecisionAllow && decision != policy.DecisionSession {
		// User or policy denied the patch.
		// The defer will attempt to discard, but we also do it explicitly here.
		// The defer's discard will fail (handle no longer staged) but that's safe.
		_ = handle.Discard()
		return Fail(KindPolicyDenied, "patch rejected")
	}

	// A turn cancelled, or an App closing, while approval was decided must not
	// write. Nothing on disk has changed yet: Stage wrote only temp files, which
	// the Discard below removes, so stopping here is always safe. This narrows,
	// and cannot close, the window in which a patch approved just before Close
	// commits after Close has released the workspace lock (plan amendment 119 (8)).
	if ctx.Err() != nil {
		_ = handle.Discard()
		return Fail(KindCancelled, "patch not applied: the turn was cancelled before it was written")
	}

	// Step 5b: read what the touched files hold, for git_commit's touched set
	// (m8-d9 design 2.2). After the approval and the context check, so an edit made
	// while the card was open is seen; before the checkpoint, so its git calls (under
	// their own 20 second budget) are not spent holding the checkpoint's lock. Begin
	// refuses nothing; a context done by the time it returns stops the patch with
	// nothing written, since Begin may have spent seconds on git.
	var pending *PendingTouch
	if t.Touches != nil {
		pending = t.Touches.Begin(ctx, t.WS, changes)
		if ctx.Err() != nil {
			_ = handle.Discard()
			return Fail(KindCancelled, "patch not applied: the turn was cancelled before it was written")
		}
	}

	// Step 6: save the checkpoint. It comes after approval, because approval can
	// wait minutes and the checkpoint must hold what Commit is about to replace,
	// and after the ctx check, so a cancelled patch never takes one.
	var cp PatchCheckpoint
	closed := false // set once Applied or Failed has been called
	if t.Checkpoints != nil {
		var cpErr error
		cp, cpErr = t.Checkpoints.Begin(ctx, resolvedChanges)
		if cpErr != nil {
			_ = handle.Discard()
			return checkpointRefusal(ctx, cpErr)
		}
		// Begin may hold a lock that only Applied or Failed release, so exactly
		// one of them runs on every path from here, a panic included. A normal
		// path calls one itself and sets closed; only a panic reaches this.
		defer func() {
			if !closed {
				cp.Failed(ctx, errPatchAbandoned)
			}
		}()
	}

	commitErr := handle.Commit()
	if commitErr != nil {
		res := t.mapApplyError(commitErr)
		if cp != nil {
			closed = true
			if note := cp.Failed(ctx, commitErr); note != "" && res.Error != nil {
				res.Error.Message += note
				res.DisplaySummary += note
			}
		}
		return res
	}

	// Record the paths right after the write, before the checkpoint seals and long
	// before any tool-side hook can run, so each fingerprint is as close to the
	// write as it can be. A failed Commit returned above and never gets here.
	pending.Applied(ctx)

	note := ""
	if cp != nil {
		closed = true
		note = cp.Applied(ctx)
	}
	return OKResult(appliedMessage(changes, handle.Moves())+note, "applied", false)
}

// checkpointRefusal is the result of a patch whose checkpoint could not be
// saved. The fixed prefix lets a program that reads `kirsch run` output tell it
// from a patch conflict or a denial. A context that is done means the turn was
// cancelled, which is reported as such.
func checkpointRefusal(ctx context.Context, err error) Result {
	if ctx.Err() != nil {
		return Fail(KindCancelled, "patch not applied: the turn was cancelled while its checkpoint was being saved")
	}
	return Fail(KindInternal, "patch not applied: could not save a checkpoint: %v", err)
}

// appliedMessage is the success text the model reads. It is "patch applied"
// alone when every hunk went where its header declares. Otherwise it names each
// hunk that went elsewhere, by the path the diff gave, with the old line it was
// applied at, the line its header declared, and the signed difference.
func appliedMessage(changes []patch.FileChange, moves []patch.HunkMove) string {
	if len(moves) == 0 {
		return "patch applied"
	}
	parts := make([]string, 0, len(moves))
	for _, m := range moves {
		where := "at old line"
		if m.Insertion {
			where = "after old line"
		}
		parts = append(parts, fmt.Sprintf("%s hunk %d applied %s %d (declared %d, offset %+d)",
			changes[m.Change].Path, m.Hunk, where, m.Applied, m.Declared, m.Offset()))
	}
	return "patch applied; " + strings.Join(parts, "; ")
}

// mapParseError maps parse errors to tool error kinds.
func (t *ApplyPatch) mapParseError(err error) Result {
	parseErr, ok := err.(*patch.ParseError)
	if !ok {
		return Fail(KindInternal, "unexpected error type in patch parsing: %v", err)
	}

	switch parseErr.Kind {
	case patch.ErrMissingHeader:
		return Fail(KindToolInputInvalid, "malformed diff: %s", parseErr.Message)
	case patch.ErrBadMode:
		return Fail(KindToolInputInvalid, "invalid file mode in diff: %s", parseErr.Message)
	case patch.ErrHunkCountMismatch:
		return Fail(KindToolInputInvalid, "hunk arithmetic error in diff: %s", parseErr.Message)
	default:
		return Fail(KindToolInputInvalid, "diff parse error: %s", parseErr.Message)
	}
}

// mapApplyError maps patch.ApplyError to tool.Error kinds.
// This is the key mapping from patch layer error kinds to tool layer kinds.
func (t *ApplyPatch) mapApplyError(err error) Result {
	applyErr, ok := err.(*patch.ApplyError)
	if !ok {
		// Not an ApplyError, treat as internal
		return Fail(KindInternal, "unexpected error during patch application: %v", err)
	}

	switch applyErr.Kind {
	case patch.ErrPatchConflict:
		return Fail(KindPatchConflict, "patch cannot be applied: %s", applyErr.Message)
	case patch.ErrLineEnding:
		return Fail(KindToolInputInvalid, "patch would change line endings: %s", applyErr.Message)
	case patch.ErrBinaryNotSupported:
		return Fail(KindToolInputInvalid, "binary files cannot be patched: %s", applyErr.Message)
	case patch.ErrDuplicatePath:
		return Fail(KindToolInputInvalid, "patch refused: %s", applyErr.Message)
	case patch.ErrTargetChanged:
		// A file was edited while the patch waited for approval. The model should
		// read the file again and send a new patch.
		return Fail(KindPatchConflict, "patch not applied: %s", applyErr.Message)
	case patch.ErrInvalidState:
		return Fail(KindInternal, "internal error: %s", applyErr.Message)
	default:
		// Catch any remaining error kinds from patch package
		return t.mapApplyErrorKind(applyErr.Kind, applyErr.Message)
	}
}

// mapApplyErrorKind handles all distinct error kinds from internal/patch.
// The patch package emits 8 distinct inline kinds: backup_failed, cleanup_failed,
// file_exists, file_not_found, invalid_op, io_error, partial_rollback, rename_failed.
// Each is mapped deliberately to a tool error kind. Unknown kinds fall through to default.
func (t *ApplyPatch) mapApplyErrorKind(kind patch.ApplyErrorKind, message string) Result {
	// Map the error kind to a tool.Kind. Every kind from patch is listed explicitly.
	switch kind {
	// Already handled above
	case patch.ErrPatchConflict, patch.ErrLineEnding, patch.ErrBinaryNotSupported, patch.ErrDuplicatePath, patch.ErrTargetChanged, patch.ErrInvalidState:
		return Fail(KindInternal, "error kind already handled: %s", kind)

	// IO and file errors
	case "io_error":
		return Fail(KindInternal, "I/O error during patch: %s", message)
	case "file_not_found":
		return Fail(KindFileNotFound, "file not found during patch: %s", message)
	case "file_exists":
		return Fail(KindToolInputInvalid, "target file already exists: %s", message)

	// Backup and rename errors
	case "backup_failed":
		return Fail(KindInternal, "backup failed: %s", message)
	case "rename_failed":
		return Fail(KindInternal, "file operation failed: %s", message)
	case "partial_rollback":
		return Fail(KindInternal, "partial failure during rollback: %s", message)
	case "cleanup_failed":
		return Fail(KindInternal, "cleanup failed: %s", message)

	// Operation errors
	case "invalid_op":
		return Fail(KindInternal, "unsupported operation in patch: %s", message)

	// Catch-all for unknown kinds
	default:
		return Fail(KindInternal, "unknown patch error: %s: %s", kind, message)
	}
}
