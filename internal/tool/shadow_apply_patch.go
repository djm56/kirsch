package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/workspace"
)

// The shadow form of apply_patch (m8-d4, design note sections 3.1 to 3.4). In a
// shadow run a patch is validated in memory, goes through the same approval as a
// real one, and is recorded as a proposal. Nothing is written to the workspace.
//
// This file must stay free of anything that writes: it names no staging or commit
// call of the patch package, no file-writing, renaming, removing or creating call
// of package os, no process start and no git runner.
// TestShadowApplyPatchSourceWritesNothing reads this source and fails on any of
// them, so the guarantee does not rest on review alone.

// Proposer records one validated and approved patch. It is a narrow interface for
// the same reason Checkpointer is: the implementation lives in internal/app, which
// imports this package.
type Proposer interface {
	// CheckProposal reports, before approval is asked, whether the proposal would
	// pass the caps Propose enforces (the size of one diff, the size of the fields
	// besides the diff, the number of proposals, the diff text of the run). A
	// non-nil error means Propose would
	// refuse it now, and is a *ProposeError carrying the text the model is told.
	// It records nothing and uses no proposal number. ctx is the tool call's
	// context, the one Propose gets: it carries the provider's call id, which is part
	// of what Propose records, so the check measures the same line. It is a courtesy
	// to the approval trail, not a guarantee: another proposal may land before
	// Propose, so Propose checks again and its answer is the one that counts.
	CheckProposal(ctx context.Context, p Proposal) error
	// Propose records one validated and approved patch and returns its number and
	// the earlier proposals of this run that touch a file it touches. An error
	// means the patch was not recorded and must not be reported as proposed. An
	// error that is a *ProposeError carries the kind and the text the model is
	// told; any other error is reported as "could not record it".
	Propose(ctx context.Context, p Proposal) (Receipt, error)
}

// Proposal is what ShadowApplyPatch hands a Proposer: one patch that validated
// and was approved. Every slice has one entry per change, in patch order.
type Proposal struct {
	// Description is the model's description of the patch; it may be empty.
	Description string
	// Diff is the diff the model sent, byte for byte.
	Diff string
	// Paths are the workspace-relative slash paths of the changes, as
	// Workspace.Rel gives them for the resolved path.
	Paths []string
	// Ops are "create", "modify", "delete" or "rename".
	Ops []string
	// OldPaths are the rename sources in the same form, "" for any other op.
	OldPaths []string
	// AfterSHA256 is the hex SHA-256 of the content each change would leave, ""
	// for a delete (patch.Validate's answer).
	AfterSHA256 []string
	// Added and Removed count the diff's added and removed lines.
	Added, Removed int
	// Moves has one text per hunk applied away from its declared position.
	Moves []string
}

// Receipt is a Proposer's answer for a recorded proposal.
type Receipt struct {
	// N is the proposal's number in the run.
	N int
	// Overlaps holds the numbers of the earlier proposals that touch a file this
	// one touches, in increasing order. It is empty when none does.
	Overlaps []int
}

// PatchNotProposedLead begins the text of every patch a shadow run did not
// propose, so a program can match it. internal/app builds its ProposeError
// messages with it and ShadowApplyPatch trims it off the reason it reports to the
// approver (review 7-c, S3); one constant keeps the two from drifting apart.
const PatchNotProposedLead = "patch not proposed: "

// ProposeError is the error a Proposer returns when it refuses or fails to
// record a patch and wants the model told in fixed words. Message is the whole
// text the model reads, including its PatchNotProposedLead prefix.
type ProposeError struct {
	Kind    Kind
	Message string
	// Cap is set when the proposal was stopped by one of the run's size or count
	// caps (the diff, the fields besides it, the number of proposals, the diff text
	// of the run), before or after approval. ShadowApplyPatch reports such a stop
	// through Approver.Refused, so it is counted, listed in the report and makes the
	// run exit 4, as a patch denied by policy does. A failure to record (a write
	// error) is not a cap.
	Cap bool
}

// Error implements error.
func (e *ProposeError) Error() string { return e.Message }

// ShadowApplyPatch is apply_patch for a shadow run. It runs, in this order:
// parse, resolve every path, patch.Validate, Proposer.CheckProposal (the caps),
// approval, a context check, and Proposer.Propose. A parse or resolve failure is returned exactly as ApplyPatch
// returns it, so the model sees the same errors in both modes.
//
// It has no Checkpoints field: a proposal takes no checkpoint (m8-d6), and the
// tool holds nothing that could write.
type ShadowApplyPatch struct {
	WS       *workspace.Workspace
	Approver Approver
	// Proposer records the proposal. It must not be nil.
	Proposer Proposer
}

// Name implements Tool.
func (t *ShadowApplyPatch) Name() string { return "apply_patch" }

// Description implements Tool. It tells the model, before it calls, that nothing
// is written in this run.
func (t *ShadowApplyPatch) Description() string {
	return "Propose a unified diff for files in the workspace. This is a shadow run: nothing is written. " +
		"The diff is validated against the files as they are now, goes through the usual approval, and is recorded as a proposal. " +
		"Files you read keep their old content after a proposal, so send each patch against the old content. " +
		"Send one change per file: a patch that changes, renames or deletes the same file twice is refused."
}

// Schema implements Tool. It is ApplyPatch's schema, so the model sends the same
// input in both modes.
func (t *ShadowApplyPatch) Schema() json.RawMessage { return (&ApplyPatch{}).Schema() }

// Invoke implements Tool.
func (t *ShadowApplyPatch) Invoke(ctx context.Context, raw json.RawMessage) Result {
	var in applyPatchInput
	if e := DecodeInput(raw, &in); e != nil {
		return Result{OK: false, Error: e, DisplaySummary: e.Message}
	}
	// The error mappers of ApplyPatch read no field, so one with no fields set
	// gives the model the same messages in a shadow run.
	mapper := &ApplyPatch{}

	// Step 1: parse the diff.
	changes, err := patch.Parse([]byte(in.Diff))
	if err != nil {
		return mapper.mapParseError(err)
	}

	// Step 2: resolve every path, targets and rename sources, as ApplyPatch does.
	resolved := make([]patch.FileChange, len(changes))
	for i, change := range changes {
		resolved[i] = change
		abs, res, bad := resolve(t.WS, change.Path)
		if bad {
			refusedByWorkspace(t.Approver, "patch", change.Path, res)
			return res
		}
		resolved[i].Path = abs
		if change.OldPath != "" {
			absOld, res, bad := resolve(t.WS, change.OldPath)
			if bad {
				refusedByWorkspace(t.Approver, "patch", change.OldPath, res)
				return res
			}
			resolved[i].OldPath = absOld
		}
	}

	// Step 3: validate in memory. Nothing is written, not even a temp file.
	val, err := patch.Validate(resolved)
	if err != nil {
		return mapper.mapApplyError(err)
	}

	// Step 3b: refuse a patch over a cap before approval is asked, so a patch that
	// can never be recorded leaves no approval_granted line with no patch_proposed
	// behind it (review 5c, S2). Propose checks the caps again after approval. A stop
	// by a cap, here or there, is reported as a refusal (review 5d, W2).
	if t.Proposer == nil {
		return Fail(KindInternal, PatchNotProposedLead+"no proposal recorder is set")
	}
	proposal := t.buildProposal(in, changes, resolved, val)
	if err := t.Proposer.CheckProposal(ctx, proposal); err != nil {
		return t.proposeFailure(ctx, err)
	}

	// Step 4: ask for approval with the original changes, as ApplyPatch sends them.
	decision := t.Approver.Request(ctx, ApprovalRequest{
		ID:          ToolIDFrom(ctx),
		Operation:   policy.OperationPatch,
		Description: in.Description,
		Changes:     changes,
	})
	// Step 5: only allow-once and allow-session mean yes; anything else is a denial.
	if decision != policy.DecisionAllow && decision != policy.DecisionSession {
		return Fail(KindPolicyDenied, "patch rejected")
	}

	// Step 6: a turn cancelled, or an App closing, while approval was decided
	// records nothing.
	if ctx.Err() != nil {
		return Fail(KindCancelled, PatchNotProposedLead+"the turn was cancelled before it was recorded")
	}

	// Step 7: record the proposal. An error means nothing was recorded.
	rcpt, err := t.Proposer.Propose(ctx, proposal)
	if err != nil {
		return t.proposeFailure(ctx, err)
	}
	return OKResult(proposedMessage(rcpt), "proposed", false)
}

// buildProposal assembles what the Proposer records. changes are the parsed
// changes with the paths as the diff gave them; resolved are the same with
// absolute paths, which Workspace.Rel turns into the recorded form.
func (t *ShadowApplyPatch) buildProposal(in applyPatchInput, changes, resolved []patch.FileChange, val *patch.Validation) Proposal {
	n := len(changes)
	p := Proposal{
		Description: in.Description,
		Diff:        in.Diff,
		Paths:       make([]string, n),
		Ops:         make([]string, n),
		OldPaths:    make([]string, n),
		AfterSHA256: make([]string, n),
	}
	for i, c := range changes {
		p.Paths[i] = t.WS.Rel(resolved[i].Path)
		if resolved[i].OldPath != "" {
			p.OldPaths[i] = t.WS.Rel(resolved[i].OldPath)
		}
		p.Ops[i] = opName(c.Op)
		p.AfterSHA256[i] = val.Files[i].AfterSHA256
		for _, h := range c.Hunks {
			for _, l := range h.Lines {
				switch l.Prefix {
				case '+':
					p.Added++
				case '-':
					p.Removed++
				}
			}
		}
	}
	p.Moves = moveTexts(changes, val.Moves)
	return p
}

// opName is the name of op in a proposal: "create", "modify", "delete" or
// "rename". An unknown op gives "", which the recorder refuses.
func opName(op patch.Op) string {
	switch op {
	case patch.OpCreate:
		return "create"
	case patch.OpModify:
		return "modify"
	case patch.OpDelete:
		return "delete"
	case patch.OpRename:
		return "rename"
	}
	return ""
}

// moveTexts returns one text per hunk that went away from its declared position,
// in the form appliedMessage uses, with the path as the diff gave it. A test
// compares the two, so they cannot drift apart.
func moveTexts(changes []patch.FileChange, moves []patch.HunkMove) []string {
	out := make([]string, 0, len(moves))
	for _, m := range moves {
		where := "at old line"
		if m.Insertion {
			where = "after old line"
		}
		out = append(out, fmt.Sprintf("%s hunk %d applied %s %d (declared %d, offset %+d)",
			changes[m.Change].Path, m.Hunk, where, m.Applied, m.Declared, m.Offset()))
	}
	return out
}

// proposeFailure is the package-level proposeFailure, plus: when the error is a
// *ProposeError stopped by a cap (Cap), it tells the approver the patch was refused
// ("patch", the model's own text), so the run counts it, lists it and exits 4. A
// patch is refused this way whether the cap stopped it before approval or after.
// The fixed "patch not proposed: " lead of the text is left off the reason: the kind
// already says "patch", and the progress line would read "patch: patch not
// proposed: ..." with it (review 5d-p, S-b). The model still reads the whole text.
func (t *ShadowApplyPatch) proposeFailure(ctx context.Context, err error) Result {
	var pe *ProposeError
	if errors.As(err, &pe) && pe.Cap {
		refused(t.Approver, "patch", strings.TrimPrefix(pe.Message, PatchNotProposedLead))
	}
	return proposeFailure(ctx, err)
}

// proposeFailure turns a Proposer error into the model's result. A *ProposeError
// carries its own kind and text; a done context is a cancellation; any other
// error is "could not record it". In every case the patch was not recorded.
func proposeFailure(ctx context.Context, err error) Result {
	var pe *ProposeError
	if errors.As(err, &pe) {
		return Fail(pe.Kind, "%s", pe.Message)
	}
	if ctx.Err() != nil {
		return Fail(KindCancelled, PatchNotProposedLead+"the turn was cancelled before it was recorded")
	}
	return Fail(KindInternal, PatchNotProposedLead+"could not record it: %v", err)
}

// proposedMessage is the success text the model reads. Its prefix, "patch
// proposed (#n, not applied)", is fixed so a program can match it. The overlap
// sentence is added only when an earlier proposal touches a file this one touches.
func proposedMessage(r Receipt) string {
	msg := fmt.Sprintf("patch proposed (#%d, not applied): this is a shadow run, so the working tree is unchanged. "+
		"Files you read still show their old content; send any later patch against that old content.", r.N)
	switch len(r.Overlaps) {
	case 0:
	case 1:
		msg += fmt.Sprintf(" It touches a file also in proposal #%d; both were checked against the unchanged tree and the second may not apply after the first.", r.Overlaps[0])
	default:
		nums := make([]string, len(r.Overlaps))
		for i, n := range r.Overlaps {
			nums[i] = fmt.Sprintf("#%d", n)
		}
		msg += fmt.Sprintf(" It touches files also in proposals %s; all were checked against the unchanged tree and this one may not apply after them.", strings.Join(nums, ", "))
	}
	return msg
}
