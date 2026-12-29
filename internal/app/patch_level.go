package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
)

// This file holds the App's side of patch approval levels (plan amendment 119):
// the level the session runs at, the one reader that turns a parsed patch into a
// policy decision, and the /patches command's route. internal/policy decides;
// everything that reads a patch, the workspace or the process state is here.

// ErrPatchLevelBusy is returned by SetPatchLevel while a turn, a compaction or
// another session operation that holds opMu is running.
var ErrPatchLevelBusy = errors.New("cannot change the patch level while a turn or session operation is running")

// ErrPatchLevelStrict is wrapped by the error SetPatchLevel returns while an agent
// profile with a stricter preset is in use.
var ErrPatchLevelStrict = errors.New("the patch level cannot be changed under a stricter agent profile")

// autoApprovalNote is added to a successful apply_patch result that a level
// approved without a card: it is what makes the auto-approval visible on the tool
// card and in the session log (the tool.completed content). The argument is the
// level's name.
const autoApprovalNote = " (auto-approved by patch level %s)"

// configuredPatchLevel is the level the config resolves to: PatchApproval after
// the layers, and ask for an empty or unknown value (a hand-built Config).
func (a *App) configuredPatchLevel() policy.PatchLevel {
	l, _ := policy.ParsePatchLevel(a.cfg.Policy.PatchApproval)
	return l
}

// patchRules is the policy's patch settings: the session's level and the lists
// and cap from the config.
func (a *App) patchRules() policy.PatchRules {
	return policy.PatchRules{
		Level:        a.patchLevel.Load(),
		AutoPaths:    a.cfg.Policy.PatchAutoPaths,
		AskPaths:     a.cfg.Policy.PatchAskPaths,
		AutoMaxLines: a.cfg.Policy.PatchAutoMaxLines,
	}
}

// resetPatchLevel puts the session level back to the configured one and updates
// the policy in use. A new session starts here; so does a resumed one, since the
// level is held in memory only and never written to the session file.
//
// It returns true when the level was not already the configured one, so a caller
// that tells the TUI sends nothing for the common case of no change.
func (a *App) resetPatchLevel() bool {
	l := a.configuredPatchLevel()
	changed := a.patchLevel.Load() != l
	a.patchLevel.Store(l)
	a.policy().SetPatchLevel(l)
	return changed
}

// PatchLevelInfo is what /patches shows: the level the session is set to, the
// level the config resolved to, the level in force for the next patch, and why
// that differs from the session's when it does.
type PatchLevelInfo struct {
	// Session is the session's level.
	Session string
	// Configured is the level the layers and the agent preset resolve to at start.
	Configured string
	// Effective is the level a patch is decided at now: ask unless this Kirsch
	// holds the workspace lock (not yet taken, held by another Kirsch and a failed
	// lock check all give ask) and no stricter agent profile is in use, else Session.
	Effective string
	// Reason says why Effective is not Session, or is empty when it is.
	Reason string
}

// PatchLevelInfo returns the facts /patches and the status bar show.
func (a *App) PatchLevelInfo() PatchLevelInfo {
	session := a.patchLevel.Load()
	eff, reason := a.effectivePatchLevel()
	return PatchLevelInfo{
		Session:    session.String(),
		Configured: a.configuredPatchLevel().String(),
		Effective:  eff.String(),
		Reason:     reason,
	}
}

// lockForcesAsk says whether the workspace lock state forces every patch to ask,
// and why. The single-instance guard (§7) must be known to be held by this
// instance for a level above ask to apply, so the default is ask: only
// a.lockHeld, set by a successful AcquireLock and cleared as the first step of
// Close, lifts it. Another instance holding the lock, a lock that could not be
// taken at all (a failed state root or a real error from Acquire), AcquireLock not
// having run yet and a Close that has begun each force ask. A started Kirsch runs
// AcquireLock before its first turn.
//
// It reads a.lockHeld, an atomic, and never a.lock: a tool goroutine still
// running past Close's grace period calls this while Close clears a.lock, and
// reading the pointer there would be a data race (step 2d review, W-2).
func (a *App) lockForcesAsk() (string, bool) {
	switch {
	case a.concurrentInstance:
		return "another Kirsch is running here, so every patch asks", true
	case a.lockUnavailable:
		return "the workspace lock is unavailable, so every patch asks", true
	case !a.lockHeld.Load():
		return "this Kirsch does not hold the workspace lock, so every patch asks", true
	}
	return "", false
}

// effectivePatchLevel is the level a patch is decided at now, and the reason when
// it is ask though the session's level is higher. The workspace lock outcome
// (lockForcesAsk) and a stricter agent profile each force ask.
func (a *App) effectivePatchLevel() (policy.PatchLevel, string) {
	session := a.patchLevel.Load()
	if session == policy.PatchAsk {
		return policy.PatchAsk, ""
	}
	if reason, forced := a.lockForcesAsk(); forced {
		return policy.PatchAsk, reason
	}
	if p, ok := a.activeProfile(); ok && strictPolicy(&p) {
		return policy.PatchAsk, fmt.Sprintf("agent %s asks for every patch", p.Name)
	}
	return session, ""
}

// SetPatchLevel sets the patch level for the rest of this session, as /patches
// does. name is one of ask, edits, files or all. It never writes the config, and
// it can set a level above the configured one: typing /patches is the approval.
// A new session (/new) goes back to the configured level, and so does a resumed
// one.
//
// It returns ErrPatchLevelBusy while a turn, a compaction or another session
// operation is running (the rule of /model and /agent), an error wrapping
// ErrPatchLevelStrict while a stricter agent profile is in use, and an error that
// lists the four names for any other value. With another Kirsch running, or with
// the workspace lock unavailable or not yet taken, the level is accepted and
// recorded but every patch still asks, and PatchLevelInfo says so.
//
// On success the TUI is sent a PatchLevelChangedMsg for the status bar.
func (a *App) SetPatchLevel(name string) error {
	l, ok := policy.ParsePatchLevel(name)
	if !ok {
		return fmt.Errorf("unknown patch level %q; the levels are ask, edits, files and all", name)
	}
	if !a.opMu.TryLock() {
		return ErrPatchLevelBusy
	}
	defer a.opMu.Unlock()
	a.mu.Lock()
	busy := a.compacting || a.turnsLive > 0
	a.mu.Unlock()
	if busy {
		return ErrPatchLevelBusy
	}
	if p, ok := a.activeProfile(); ok && strictPolicy(&p) {
		return fmt.Errorf("agent %s asks for every patch: %w", p.Name, ErrPatchLevelStrict)
	}
	a.patchLevel.Store(l)
	a.policy().SetPatchLevel(l)
	a.sendAsyncSequenceFenced(a.currentGen(), []tea.Msg{a.patchLevelChangedMsg()})
	return nil
}

// patchLevelChangedMsg is the status-bar update for the level in force.
func (a *App) patchLevelChangedMsg() tui.PatchLevelChangedMsg {
	eff, _ := a.effectivePatchLevel()
	return tui.PatchLevelChangedMsg{Level: eff.String()}
}

// sendPatchLevelChanged queues the status-bar update for the level in force now.
// AcquireLock uses it: the status bar is first built before the lock is tried, so
// when the lock outcome forces ask it must be told. Not fenced to a session
// generation, since the lock belongs to the process.
func (a *App) sendPatchLevelChanged() {
	a.sendAsyncSequence([]tea.Msg{a.patchLevelChangedMsg()})
}

// patchLevelStatus is the level the status bar starts on: the one in force.
func (a *App) patchLevelStatus() string {
	eff, _ := a.effectivePatchLevel()
	return eff.String()
}

// patchStatusPart is the /status part for patch approval: the level in force,
// then, in brackets, what differs from it: the session's level when another
// Kirsch or a stricter profile forces ask, and the configured level when the
// session has moved off it.
func (a *App) patchStatusPart() string {
	info := a.PatchLevelInfo()
	part := "patches " + info.Effective
	switch {
	case info.Reason != "":
		part += " (" + info.Reason + "; session level " + info.Session + ")"
	case info.Session != info.Configured:
		part += " (configured " + info.Configured + ")"
	}
	return part
}

// maxCountedFileBytes is the largest file whose lines describePatch will count
// for a delete or for a rename's replaced target. A bigger one is not read: the
// patch asks.
const maxCountedFileBytes = 4 << 20

// describePatch turns the parsed patch into what policy.ForPatch decides from.
//
// Paths are cleaned lexically (path.Clean, slash separators) so "./a/../b" is
// "b". Each path is also resolved through the workspace (Workspace.Resolve, the
// same call that refused a denylisted path before approval was asked), and when
// the canonical workspace-relative spelling after symlinks differs from the
// cleaned one it is added as an alias, so a symlink cannot carry a file past a
// path list. ok is false when a path cannot be resolved; the caller then asks.
// Two changes that share a path in any of those spellings (compared by
// pathkey.Key) make policy.ForPatch ask, since a later change acts on what an
// earlier one leaves and the disk counts below would be stale; apply_patch also
// refuses such a patch outright (patch.ErrDuplicatePath) before approval is
// reached. The second return value is the changes with every path replaced by
// its resolved absolute form, for decidePatch's disk-identity check.
//
// The changed-line count of a patch is, per file:
//   - modify, create: the added plus the removed lines of every hunk;
//   - delete: the number of lines the file holds on disk now, whatever the hunks
//     say, because applying a delete removes the whole file and never compares
//     the hunks with it. A header with no hunk counts the same;
//   - rename: the hunk lines, as a modify counts them, plus the lines of the file
//     at the new path when one exists, since a rename replaces it.
//
// ok is false, and the caller asks, when a file whose lines must be counted
// cannot be read, is not a regular file, is binary or is over maxCountedFileBytes.
// The count is per patch, a sum over its files, not over a session.
//
// A file the patch gives an executable bit or any other mode change is flagged
// (PatchFile.ModeChange) so the policy asks for it.
func (a *App) describePatch(changes []patch.FileChange) (policy.PatchDescription, []patch.FileChange, bool) {
	var d policy.PatchDescription
	resolved := make([]patch.FileChange, 0, len(changes))
	for _, c := range changes {
		f := policy.PatchFile{
			Op: patchOp(c.Op),
			// NewMode is a mode change on a modify or rename; a create carries its mode
			// in CreateMode, and only a plain file (no execute bit) is not a change.
			ModeChange: c.NewMode != 0 || c.CreateMode&0o111 != 0,
		}
		r := c
		var abs string
		var ok bool
		if f.Path, abs, f.Aliases, ok = a.patchPathSpellings(c.Path, f.Aliases); !ok {
			return policy.PatchDescription{}, nil, false
		}
		r.Path = abs
		if c.OldPath != "" {
			var old, oldAbs string
			if old, oldAbs, f.Aliases, ok = a.patchPathSpellings(c.OldPath, f.Aliases); !ok {
				return policy.PatchDescription{}, nil, false
			}
			f.OldPath = old
			r.OldPath = oldAbs
		}
		d.Files = append(d.Files, f)
		resolved = append(resolved, r)

		hunkLines := 0
		for _, h := range c.Hunks {
			for _, l := range h.Lines {
				if l.Prefix == '+' || l.Prefix == '-' {
					hunkLines++
				}
			}
		}
		switch c.Op {
		case patch.OpDelete:
			n, err := countFileLines(abs)
			if err != nil {
				a.log.Debug("patch asks: cannot count the lines of a delete", "path", f.Path, "error", err)
				return policy.PatchDescription{}, nil, false
			}
			d.ChangedLines += n
		case patch.OpRename:
			d.ChangedLines += hunkLines
			n, err := countFileLines(abs)
			switch {
			case err == nil:
				d.ChangedLines += n
			case errors.Is(err, fs.ErrNotExist):
				// Nothing at the new path is replaced.
			default:
				a.log.Debug("patch asks: cannot count the lines of a rename target", "path", f.Path, "error", err)
				return policy.PatchDescription{}, nil, false
			}
		default:
			d.ChangedLines += hunkLines
		}
	}
	return d, resolved, true
}

// countFileLines returns the number of lines in the regular file at abs: the
// newline-ended lines, plus a last line with no newline. An empty file has none.
// It returns an error wrapping fs.ErrNotExist when the file is absent, and an
// error for a directory or other non-regular file, a file over
// maxCountedFileBytes, a file holding a NUL byte (binary), and a read failure.
//
// abs MUST be a path that Workspace.Resolve returned: the #nosec G304 on the open
// below rests on that, because countFileLines itself does not check that abs lies
// inside the workspace or off the path denylist. Both callers, in describePatch,
// pass the abs that patchPathSpellings took from Workspace.Resolve; a new caller
// must do the same.
//
// The file is opened once and every check reads that open file (f.Stat, then a
// read capped at maxCountedFileBytes+1), so the file cannot change between the
// size check and the read. There is no Stat of the path before the open: that
// would leave a window in which the path could be swapped for a named pipe, and
// a plain read-only open of a pipe with no writer blocks. Instead the open is
// O_NONBLOCK, which returns at once for a pipe, and the regular-file check is
// made on the open file. O_NONBLOCK changes nothing for a regular file. It is
// available on every target the repo builds (darwin and linux; internal/tool
// already relies on Unix-only syscalls).
func countFileLines(abs string) (int, error) {
	f, err := os.OpenFile(abs, os.O_RDONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- abs is a Workspace.Resolve path (see the docblock)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }() // read-only: a close error loses nothing
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("%s is not a regular file", abs)
	}
	if info.Size() > maxCountedFileBytes {
		return 0, fmt.Errorf("%s is larger than %d bytes", abs, maxCountedFileBytes)
	}
	// One byte past the cap: a file that grew after the Stat is still refused, and
	// the read is bounded whatever the file does.
	data, err := io.ReadAll(io.LimitReader(f, maxCountedFileBytes+1))
	if err != nil {
		return 0, err
	}
	if len(data) > maxCountedFileBytes {
		return 0, fmt.Errorf("%s is larger than %d bytes", abs, maxCountedFileBytes)
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return 0, fmt.Errorf("%s is binary", abs)
	}
	n := bytes.Count(data, []byte{'\n'})
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n, nil
}

// patchPathSpellings returns the cleaned slash form of rel and the absolute,
// symlink-resolved path Workspace.Resolve gives for it, and adds the resolved
// workspace-relative form to aliases when it differs.
func (a *App) patchPathSpellings(rel string, aliases []string) (clean, abs string, _ []string, ok bool) {
	clean = path.Clean(filepath.ToSlash(rel))
	if a.ws == nil {
		return clean, "", aliases, false
	}
	abs, err := a.ws.Resolve(filepath.FromSlash(clean))
	if err != nil {
		return clean, "", aliases, false
	}
	inside, err := filepath.Rel(a.ws.CanonicalRoot, abs)
	if err != nil {
		return clean, "", aliases, false
	}
	if canon := filepath.ToSlash(inside); canon != clean {
		aliases = append(aliases, canon)
	}
	return clean, abs, aliases, true
}

// patchOp maps a parsed operation to the policy's. An operation the policy does
// not know is passed as a value it does not know, and so asks.
func patchOp(op patch.Op) policy.PatchOp {
	switch op {
	case patch.OpModify:
		return policy.PatchModify
	case patch.OpCreate:
		return policy.PatchCreate
	case patch.OpDelete:
		return policy.PatchDelete
	case patch.OpRename:
		return policy.PatchRename
	}
	return policy.PatchOp(255)
}

// decidePatch is the reader of the patch level: it decides whether req, an
// apply_patch approval request, may be answered without asking. It returns true
// and the level's name only when the policy allows the patch. It asks (false)
// unless this Kirsch holds the workspace lock (another Kirsch holds it, the lock
// could not be taken, AcquireLock has not run, or Close has begun), when ctx or
// the App's root context is done, when a path could not be resolved or a file
// whose lines must be counted could not be read, when two changes name one file
// by the filesystem's own answer (patch.CheckDistinctPaths over the resolved
// paths, which asks os.SameFile), and for everything the policy asks for, which
// includes every patch under a stricter agent profile (the policy is then forced
// to ask) and a patch in which two changes share a path by pathkey.Key.
//
// The lock and the contexts are checked first and again last, after the disk has
// been read, so a Close or a cancellation that starts while the patch is being
// described is seen. What it cannot see is a Close that starts after it returns;
// apply_patch checks ctx once more just before Commit (tool.ApplyPatch.Invoke).
//
// It is consulted only for a patch that apply_patch already parsed, resolved and
// dry-run; a denylisted path or .kirsch/ was refused there, before any approval,
// and is never decided here.
func (a *App) decidePatch(ctx context.Context, req tool.ApprovalRequest) (auto bool, level string) {
	if a.patchAutoBlocked(ctx) {
		return false, ""
	}
	desc, resolved, ok := a.describePatch(req.Changes)
	if !ok {
		return false, ""
	}
	if err := patch.CheckDistinctPaths(resolved); err != nil {
		a.log.Debug("patch asks", "reason", err.Error())
		return false, ""
	}
	pol := a.policy() // read once, so the decision and the level come from one policy
	if decision, reason := pol.ForPatch(desc); decision != policy.DecisionAllow {
		a.log.Debug("patch asks", "reason", reason)
		return false, ""
	}
	if a.patchAutoBlocked(ctx) {
		return false, ""
	}
	return true, pol.PatchLevel().String()
}

// patchAutoBlocked reports whether nothing may be auto-approved now: the lock
// state forces ask (lockForcesAsk, which includes a Close that has begun), ctx is
// done (the turn was cancelled), or the App's root context is done (Close
// cancelled it). Every field it reads is an atomic or a context, so a tool
// goroutine may call it while Close runs.
//
// A headless App is always blocked: no patch is auto-approved by the patch level,
// even if some path built a loose policy (belt and braces beside
// configPolicyFlags). A headless patch is approved only by the approval policy
// file's answer (fileAnswer), which has its own level.
func (a *App) patchAutoBlocked(ctx context.Context) bool {
	if a.headless.Load() {
		return true
	}
	if _, forced := a.lockForcesAsk(); forced {
		return true
	}
	if ctx.Err() != nil {
		return true
	}
	return a.rootCtx != nil && a.rootCtx.Err() != nil
}
