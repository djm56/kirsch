package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/pathkey"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tool"
)

// This file is the App's side of shadow mode (m8-d4, design note sections 3 to 6):
// the closed tool set, the read-only git reads, no hooks, and the recording of
// proposals. The shadow tools themselves are in internal/tool; the proposal's
// session line and its caps are in internal/session.

// ErrShadowSet is returned by SetShadow when shadow mode is already set. SetShadow
// is not idempotent, as SetApprovalFile is not.
var ErrShadowSet = errors.New("shadow mode is already set")

// ErrShadowLate is returned by SetShadow when it was called too late: a session
// store is open, a turn has begun, or the workspace's branch and dirty state have
// already been read (by a plain git status, which may rewrite the index). The App
// is left unchanged, so a wrong call order fails closed and does not leave a run
// half in shadow mode.
var ErrShadowLate = errors.New("shadow mode must be set before a session starts, a turn runs or the workspace is read")

// shadowState is the App's shadow-mode state. The zero value is a normal run.
type shadowState struct {
	// on is set by SetShadow. It is the one flag every shadow-only behaviour reads
	// (the touched-files guard, RefusedApproval, the call-id context value).
	on atomic.Bool

	// mu is held across a whole Propose, store write and stream line included, so
	// proposals are numbered, recorded and sent in one order. It guards every field
	// below that is not atomic.
	mu sync.Mutex
	// lastN is the last proposal number the Store consumed: the next proposal is
	// numbered lastN+1. It moves on whenever the Store may have used the number,
	// even when the record then failed (see Propose).
	lastN int
	// consumed and diffBytes mirror the Store's own counts of what it posted
	// (session.MaxProposals, session.MaxProposedTotalBytes), so the App refuses
	// before the Store would. They include a proposal whose flush failed, because
	// the Store counted it.
	consumed  int
	diffBytes int64
	// byKey maps the pathkey of every path a recorded proposal touched (targets and
	// rename sources) to the numbers of the proposals that touched it. Only
	// proposals reported to the model as proposed are in it.
	byKey map[string][]int

	// proposed counts the proposals recorded and reported as proposed: the number
	// that session_ended.proposed and the report carry. unconfirmed counts the
	// proposals whose record failed after the Store may have written the line.
	proposed    atomic.Int64
	unconfirmed atomic.Int64

	// wrapRecorder, when set by a test, wraps the Store each Propose writes to, so
	// a test can make a write fail after the Store consumed its number. Production
	// leaves it nil.
	wrapRecorder func(proposalRecorder) proposalRecorder
}

// proposalRecorder is the part of session.Store that Propose writes through. It is
// an interface only so a test can make the write fail the way a flush error does.
type proposalRecorder interface {
	RecordPatchProposed(p session.Proposal) error
}

// callIDKey is the context key under which toolExecutor.Invoke hands Propose the
// provider's id for the call, in a shadow run only.
type callIDKey struct{}

// callIDFrom returns the provider's call id that toolExecutor.Invoke put in ctx, or
// "" when there is none. Propose and CheckProposal both read it, so both measure
// the line with the same id.
func callIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(callIDKey{}).(string)
	return id
}

// SetShadow turns the App into a shadow App (m8-d4): patches are validated and
// recorded as proposals and never applied, every command is refused, no hook runs
// and every git read is the read-only form. The driver calls it right after
// SetHeadless and before SetApprovalFile, the lock and the session start, so no
// tool has run in the full set and the first branch and dirty read is already the
// read-only one (design note section 7, call order).
//
// It returns ErrNotHeadless on an App SetHeadless has not connected, so a TUI App
// can never hold it, ErrShadowSet when it was already called, and ErrShadowLate
// when a session store is open, a turn has begun or the workspace's branch and
// dirty state were already read. A refused call changes nothing. On success it:
//
//   - sets the workspace's git status reads read-only (Workspace.SetMetaReadOnly);
//   - replaces every registered tool: read_file, list_files and search_code stay,
//     git_status becomes its read-only form, apply_patch becomes ShadowApplyPatch,
//     run_command and every other name become a refusing tool of the same name, and
//     the real types are not kept anywhere. apply_patch and run_command are
//     registered in their shadow forms whether or not the App had them. A tool
//     registered after this call is refused at call time (toolExecutor.Invoke,
//     tool.IsShadowForm);
//   - drops the hook host and clears the App's own copy of the hook list, so no hook
//     runs and the two agree (layer 1 of design note section 6).
//
// It must run before the first turn, like SetHeadless, so the plain writes to the
// hook fields cannot race a reader.
//
// What the ErrShadowLate guard is and is not (review 5c-p, S-1). It catches a wrong
// call order in one goroutine: a session open, a turn begun, or the workspace read
// before the call. It does not catch concurrent misuse: a goroutine that starts a
// turn or reads the workspace while SetShadow runs can pass the check and then race
// the tool swap. The driver calls SetShadow on one goroutine before anything else
// can run, and that sequential order is what the guard enforces.
//
// What the closed tool set does not cover (review 5c-p, S-3). The registry's
// replacements and the executor's call-time check (shadowAllow) hold for every call
// the model makes, through toolExecutor.Invoke. App.Registry() returns the registry
// itself, and a caller that runs a tool through it skips the executor's check. No
// code on the run path does; later code must not.
func (a *App) SetShadow() error {
	if a.hfe == nil {
		return ErrNotHeadless
	}
	if a.shadow.on.Load() {
		return ErrShadowSet
	}
	// Fail closed on a wrong call order: refuse, changing nothing, once a session
	// store is open, a turn has begun (so also one in flight), or the start-up git
	// read has run (m8-d4, review 5c W1). Each is read under the lock its other readers use,
	// one at a time (no lock is held across two, so no lock order is in play).
	a.storeMu.Lock()
	late := a.store != nil
	a.storeMu.Unlock()
	a.mu.Lock()
	late = late || a.turnStop != nil // set by the first BeginTurn and never cleared
	a.mu.Unlock()
	if a.ws != nil && a.ws.MetaRead() {
		late = true
	}
	if late {
		return ErrShadowLate
	}
	if !a.shadow.on.CompareAndSwap(false, true) {
		return ErrShadowSet
	}
	if a.ws != nil {
		a.ws.SetMetaReadOnly()
	}

	approver := &approvalAdapter{app: a}
	runSchema := json.RawMessage(nil)
	for _, t := range a.reg.List() {
		switch t.Name() {
		case "apply_patch":
			continue // replaced below, always
		case "run_command":
			runSchema = t.Schema()
			continue // replaced below, always
		case "git_status":
			if _, ok := t.(*tool.GitStatus); ok {
				a.reg.Register(&tool.GitStatus{WS: a.ws, ReadOnly: true})
				continue
			}
		case "read_file":
			if _, ok := t.(*tool.ReadFile); ok {
				continue
			}
		case "list_files":
			if _, ok := t.(*tool.ListFiles); ok {
				continue
			}
		case "search_code":
			if _, ok := t.(*tool.SearchCode); ok {
				continue
			}
		}
		// Anything else, including a tool registered under a shadow-list name that is
		// not the expected type, is refused. Only its name and schema are kept.
		a.reg.Register(tool.NewRefusingTool(t.Name(), t.Schema(), approver))
	}
	a.reg.Register(&tool.ShadowApplyPatch{WS: a.ws, Approver: approver, Proposer: a})
	a.reg.Register(tool.NewRefusingTool("run_command", runSchema, approver))

	// Layer 1 of the hook stop. New built a host from cfg.Hooks when the list was not
	// empty; a nil host is the state of a run with no hook, and every entry point
	// returns at once on it. Clearing the App's copy of the list keeps the two in
	// agreement (today the host is nil exactly when the list is empty). a.cfg is
	// otherwise not written after New; this runs before any goroutine reads it.
	a.hooks = nil
	a.cfg.Hooks = nil
	return nil
}

// ProposedCount is the number of proposals recorded and reported to the model as
// proposed in this run: the figure for session_ended.proposed and the report. It
// is zero outside a shadow run. A proposal whose record failed is not in it
// (see Propose and UnconfirmedProposals).
func (a *App) ProposedCount() int { return int(a.shadow.proposed.Load()) }

// UnconfirmedProposals is the number of proposals whose record failed after the
// Store may already have written the line (a flush error, a store closing under
// the call). Each was reported to the model as not recorded and is not in
// ProposedCount, but its line may be in the session file. It is zero in a normal
// run. A report that wants to be exact about the file says this number.
func (a *App) UnconfirmedProposals() int { return int(a.shadow.unconfirmed.Load()) }

// The fixed texts of a patch that was not proposed (design note section 3.4). Each
// begins with tool.PatchNotProposedLead so a program can match them.
func diffTooLargeMessage() string {
	return fmt.Sprintf(tool.PatchNotProposedLead+"the diff is over %d KiB, which a proposal records in full; send smaller patches",
		session.MaxProposedDiffBytes>>10)
}

func tooManyProposalsMessage() string {
	return fmt.Sprintf(tool.PatchNotProposedLead+"this run holds the most proposals it records (%d)", session.MaxProposals)
}

func tooMuchDiffMessage() string {
	return fmt.Sprintf(tool.PatchNotProposedLead+"this run holds the most diff text it records (%d MiB)", session.MaxProposedTotalBytes>>20)
}

// metaTooLargeMessage is for a patch whose fields other than the diff text (the
// description, the paths, the file list) take more than session.MaxProposalMetaBytes
// of JSON. It names what the model can shorten (amended in step C, review 5b-p, W1).
func metaTooLargeMessage() string {
	return fmt.Sprintf(tool.PatchNotProposedLead+"the description and file list of this patch take more than %d KiB to record; "+
		"shorten the description, use shorter paths or send fewer files in one patch", session.MaxProposalMetaBytes>>10)
}

// notRecorded is the result for a patch the Store could not record: the model is
// told it was not proposed, with the reason.
func notRecorded(err error) *tool.ProposeError {
	return &tool.ProposeError{
		Kind:    tool.KindInternal,
		Message: fmt.Sprintf(tool.PatchNotProposedLead+"could not record it: %v", err),
	}
}

// storeRefusal maps an error of Store.RecordPatchProposed to what the model is
// told. The two too-large cases are told apart by ErrInvalidProposal, which the
// Store wraps only for a diff over its cap (and which the pre-check already
// catches, so that case is defence in depth).
func (a *App) storeRefusal(err error) *tool.ProposeError {
	switch {
	case errors.Is(err, session.ErrProposalTooLarge) && errors.Is(err, session.ErrInvalidProposal):
		return &tool.ProposeError{Kind: tool.KindToolInputInvalid, Message: diffTooLargeMessage(), Cap: true}
	case errors.Is(err, session.ErrProposalTooLarge):
		return &tool.ProposeError{Kind: tool.KindToolInputInvalid, Message: metaTooLargeMessage(), Cap: true}
	case errors.Is(err, session.ErrProposalLimit):
		if a.shadow.consumed >= session.MaxProposals {
			return &tool.ProposeError{Kind: tool.KindPolicyDenied, Message: tooManyProposalsMessage(), Cap: true}
		}
		return &tool.ProposeError{Kind: tool.KindPolicyDenied, Message: tooMuchDiffMessage(), Cap: true}
	}
	return notRecorded(err)
}

// storeConsumedNumber reports whether a failed RecordPatchProposed may have used
// its proposal number. It is false only for the errors the Store returns before it
// posts anything (a refused input, a size, a limit, a used file); every other
// error, ErrClosed and a flush error among them, is taken to have consumed the
// number. That is the restrictive reading: a number skipped in error is a gap, and
// a number reused in error would make the Store refuse every later proposal.
func storeConsumedNumber(err error) bool {
	switch {
	case errors.Is(err, session.ErrInvalidProposal),
		errors.Is(err, session.ErrProposalTooLarge),
		errors.Is(err, session.ErrProposalLimit),
		errors.Is(err, session.ErrProposalFileUsed):
		return false
	}
	return true
}

// Propose implements tool.Proposer: it records one validated and approved patch
// as a patch_proposed line, then sends the stream event, and returns the proposal's
// number and its overlaps. It runs the whole of one proposal under one mutex.
//
// In order it: refuses a diff over session.MaxProposedDiffBytes, a run at
// session.MaxProposals, and a run whose diffs would pass session.MaxProposedTotalBytes,
// each with a fixed message; numbers the proposal; finds the earlier proposals that
// touch a file it touches (the pathkey of every path, rename sources included, so
// case and Unicode spellings overlap too); writes the session line with
// Store.RecordPatchProposed, which flushes and returns an error; and only then sends
// event.PatchProposed, so the stream line follows the durable one. A shadow App with
// no session file open refuses.
//
// The numbering and failure rule (design note section 3.3). The number goes up
// whenever the Store may have used it: after a flush error, or an ErrClosed that
// arrives after the line was posted, the Store has counted that number, and a
// second proposal with it would get ErrInvalidProposal for ever. So on such an error
// Propose moves its own counter on (and its caps counts with it, as the Store's
// did), and the proposal is reported to the model as "could not record it", not as
// proposed. It is not counted in ProposedCount, not sent to the stream and not an
// overlap for later proposals, so the report, the count and what the model was told
// agree with one another. What they cannot promise is the session file: the line may
// be there. UnconfirmedProposals counts those, so the number of patch_proposed lines
// on disk is ProposedCount plus at most UnconfirmedProposals, and numbers on disk
// may skip. An error the Store returns before it posts anything uses no number.
//
// Lock held while waiting (review 5c, S4). Propose holds the shadow mutex for the
// whole call, and that includes the send of the stream line to the frontend (the
// outbox may block when the consumer is slow). A concurrent Propose or
// CheckProposal therefore waits for it. That is intended: it keeps the numbers, the
// session lines and the stream lines in one order. Tool calls of one turn run one at
// a time, so in practice nothing waits.
//
// ctx is the tool call's context: it carries the turn's generation, which fences
// the stream line, and the provider's call id when the executor set it.
func (a *App) Propose(ctx context.Context, p tool.Proposal) (tool.Receipt, error) {
	if !a.shadow.on.Load() {
		return tool.Receipt{}, &tool.ProposeError{Kind: tool.KindInternal, Message: tool.PatchNotProposedLead + "this is not a shadow run"}
	}
	st := &a.shadow
	st.mu.Lock()
	defer st.mu.Unlock()

	if pe := st.capRefusal(p); pe != nil {
		return tool.Receipt{}, pe
	}

	a.storeMu.Lock()
	store := a.store
	a.storeMu.Unlock()
	if store == nil {
		return tool.Receipt{}, notRecorded(errors.New("no session file is open"))
	}
	var rec proposalRecorder = store
	if st.wrapRecorder != nil {
		rec = st.wrapRecorder(rec)
	}

	n := st.lastN + 1
	keys := proposalKeys(p)
	overlaps := st.overlapsFor(keys)
	line := proposalLine(n, p, overlaps, callIDFrom(ctx))

	if err := rec.RecordPatchProposed(line); err != nil {
		if storeConsumedNumber(err) {
			st.lastN = n
			st.consumed++
			st.diffBytes += int64(len(p.Diff))
			st.unconfirmed.Add(1)
		}
		return tool.Receipt{}, a.storeRefusal(err)
	}

	st.lastN = n
	st.consumed++
	st.diffBytes += int64(len(p.Diff))
	if st.byKey == nil {
		st.byKey = make(map[string][]int)
	}
	for _, k := range keys {
		st.byKey[k] = append(st.byKey[k], n)
	}
	st.proposed.Add(1)

	// The session line is flushed: the stream line may follow it now.
	a.send(a.turnGen(ctx), streamProposal(line))
	return tool.Receipt{N: n, Overlaps: overlaps}, nil
}

// capRefusal returns the refusal for a proposal that would pass one of the App's
// three caps (the size of one diff, the number of proposals, the diff text of the
// run), or nil. The caller holds st.mu. Propose and CheckProposal share it, so the
// check before approval and the check after it are one rule.
func (st *shadowState) capRefusal(p tool.Proposal) *tool.ProposeError {
	if len(p.Diff) > session.MaxProposedDiffBytes {
		return &tool.ProposeError{Kind: tool.KindToolInputInvalid, Message: diffTooLargeMessage(), Cap: true}
	}
	if st.consumed >= session.MaxProposals {
		return &tool.ProposeError{Kind: tool.KindPolicyDenied, Message: tooManyProposalsMessage(), Cap: true}
	}
	if st.diffBytes+int64(len(p.Diff)) > session.MaxProposedTotalBytes {
		return &tool.ProposeError{Kind: tool.KindPolicyDenied, Message: tooMuchDiffMessage(), Cap: true}
	}
	return nil
}

// proposalLine builds the session line of proposal n for p with the given overlaps
// and the provider's call id (call, "" when the context holds none): every field
// Propose records. CheckProposal measures this same line, so the size it checks is
// the size Propose writes.
func proposalLine(n int, p tool.Proposal, overlaps []int, call string) session.Proposal {
	sum := sha256.Sum256([]byte(p.Diff))
	return session.Proposal{
		N:           n,
		Call:        call,
		Description: p.Description,
		Paths:       p.Paths,
		Ops:         p.Ops,
		OldPaths:    p.OldPaths,
		AfterSHA256: p.AfterSHA256,
		Added:       p.Added,
		Removed:     p.Removed,
		Moves:       p.Moves,
		Overlaps:    overlaps,
		Diff:        p.Diff,
		DiffBytes:   len(p.Diff),
		DiffSHA256:  hex.EncodeToString(sum[:]),
	}
}

// CheckProposal implements tool.Proposer. It is the cap check of Propose, made
// before the approval is asked (m8-d4, review 5c S2): a patch over a cap is refused
// with the same fixed text, and no approval_granted line is left behind with no
// patch_proposed after it. It records nothing, uses no number and sends nothing. It
// checks the three caps the App counts and the fields-other-than-the-diff cap
// (session.MaxProposalMetaBytes, review 5d W2), the last with the Store's own
// measure (session.ProposalMetaBytes) on the line Propose would write, call id
// included (ctx is the tool call's context, which holds it), so the two measures
// agree exactly. The one thing that can differ is the overlaps: a proposal that
// lands between the check and Propose can add a few bytes to them, and the Store
// then stops the patch after approval, which the tool reports as a refusal too.
// Propose checks again, because another proposal can land between the two calls.
// It returns a *tool.ProposeError, or nil.
func (a *App) CheckProposal(ctx context.Context, p tool.Proposal) error {
	if !a.shadow.on.Load() {
		return &tool.ProposeError{Kind: tool.KindInternal, Message: tool.PatchNotProposedLead + "this is not a shadow run"}
	}
	st := &a.shadow
	st.mu.Lock()
	defer st.mu.Unlock()
	if pe := st.capRefusal(p); pe != nil {
		return pe
	}
	// The overlaps are part of the line, so they are measured as Propose will write
	// them now; one that lands in between can only add a few bytes, and the Store
	// still holds the cap.
	line := proposalLine(st.lastN+1, p, st.overlapsFor(proposalKeys(p)), callIDFrom(ctx))
	n, err := session.ProposalMetaBytes(line)
	if err != nil {
		// Not a cap: the measure failed, so say so and do not report a refusal.
		return notRecorded(err)
	}
	if n > session.MaxProposalMetaBytes {
		return &tool.ProposeError{Kind: tool.KindToolInputInvalid, Message: metaTooLargeMessage(), Cap: true}
	}
	return nil
}

// shadowAllow is the gate of a shadow run's tool calls, for Registry.InvokeIf: it
// is handed the one tool the registry looked up for name and says whether that tool
// may run. A tool runs only when it is one of the six shadow forms (tool.IsShadowForm,
// by type) and, where its type holds a workspace, that workspace is this App's own
// (tool.ShadowWorkspace). Anything else is refused: nothing of it runs, and the
// refusal is counted like any other shadow refusal. The check and the run use the
// same value, so a tool registered between a check and a call cannot slip through.
func (a *App) shadowAllow(name string) func(tool.Tool) (tool.Result, bool) {
	return func(t tool.Tool) (tool.Result, bool) {
		if tool.IsShadowForm(t) {
			if ws, carries := tool.ShadowWorkspace(t); !carries || ws == a.ws {
				return tool.Result{}, true
			}
		}
		return tool.RefuseShadow(&approvalAdapter{app: a}, name), false
	}
}

// proposalKeys returns the distinct pathkeys of every path p touches, targets and
// rename sources both. A key never decides placement, only the overlap flag, so
// folding can add an overlap and never remove one.
func proposalKeys(p tool.Proposal) []string {
	seen := make(map[string]bool, len(p.Paths)+len(p.OldPaths))
	var keys []string
	for _, paths := range [][]string{p.Paths, p.OldPaths} {
		for _, path := range paths {
			if path == "" {
				continue
			}
			if k := pathkey.Key(path); !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	return keys
}

// overlapsFor returns, in increasing order and without repeats, the numbers of the
// recorded proposals that touched any of keys. The caller holds st.mu.
func (st *shadowState) overlapsFor(keys []string) []int {
	set := map[int]bool{}
	for _, k := range keys {
		for _, n := range st.byKey[k] {
			set[n] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]int, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// streamProposal is the stream event for a recorded proposal: the session line's
// fields as the event's flat strings, ints and string slices. Every slice is
// non-nil, so the frontend writes [] and not null for an empty one.
func streamProposal(p session.Proposal) event.PatchProposed {
	overlaps := make([]string, len(p.Overlaps))
	for i, n := range p.Overlaps {
		overlaps[i] = strconv.Itoa(n)
	}
	return event.PatchProposed{
		N:           p.N,
		Call:        p.Call,
		Description: p.Description,
		Paths:       nonNil(p.Paths),
		Ops:         nonNil(p.Ops),
		OldPaths:    nonNil(p.OldPaths),
		AfterSHA256: nonNil(p.AfterSHA256),
		Added:       p.Added,
		Removed:     p.Removed,
		Moves:       nonNil(p.Moves),
		Overlaps:    overlaps,
		Diff:        p.Diff,
		DiffBytes:   p.DiffBytes,
		DiffSHA256:  p.DiffSHA256,
	}
}

// nonNil returns s, or an empty slice when s is nil.
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
