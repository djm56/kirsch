package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/workspace"
)

// Tests added with step D of m8-d4 for the carried review items: the cap check
// before approval (review 5c, S2) and the executor's workspace check (review 5c-p,
// S-2). The single-lookup run (W-a) is pinned at the registry, in internal/tool.

// bigCreateDiff is a patch that creates big.txt with enough lines to take more than
// session.MaxProposedDiffBytes as a diff. It validates: the file does not exist.
func bigCreateDiff() string {
	const lines = 30000
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/big.txt b/big.txt\nnew file mode 100644\n--- /dev/null\n+++ b/big.txt\n@@ -0,0 +1,%d @@\n", lines)
	for i := 0; i < lines; i++ {
		b.WriteString("+0123456789\n")
	}
	return b.String()
}

// TestShadowPatchOverCapIsRefusedBeforeApproval (review 5c, S2): a patch whose diff
// is over the cap is refused with the cap's message before approval is asked, so the
// frontend is never asked, no approval line is left behind and nothing is recorded.
// The control: a small patch right after is asked about, granted and proposed as #1.
func TestShadowPatchOverCapIsRefusedBeforeApproval(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	diff := bigCreateDiff()
	if len(diff) <= session.MaxProposedDiffBytes {
		t.Fatalf("control: the test diff is %d bytes, not over the cap", len(diff))
	}
	res := applyPatchCall(t, e.App, diff)
	if res.OK || !strings.Contains(res.Content, diffTooLargeMessage()) {
		t.Fatalf("result = %+v, want the diff-too-large refusal", res)
	}
	if got := e.answered(); len(got) != 0 {
		t.Errorf("approval was asked %d times for a patch over a cap, want 0", len(got))
	}
	for _, m := range e.fe.received() {
		switch m.(type) {
		case event.ApprovalRequested, event.ApprovalGranted, event.ApprovalDenied:
			t.Errorf("an approval event %T was sent for a patch over a cap", m)
		}
	}
	if len(e.proposalsOnDisk(t)) != 0 || e.ProposedCount() != 0 || e.UnconfirmedProposals() != 0 {
		t.Error("a patch over a cap was recorded or counted")
	}
	// The stop is a refusal, so it is counted and the run exits 4 (review 5d, W2).
	if got := e.RefusedApprovals(); got != 1 {
		t.Errorf("refusals = %d after a patch over a cap, want 1", got)
	}

	res = applyPatchCall(t, e.App, modifyA)
	if !res.OK || !strings.HasPrefix(res.Content, "patch proposed (#1, not applied)") {
		t.Fatalf("control: result = %+v, want proposal #1", res)
	}
	if got := e.answered(); len(got) != 1 {
		t.Errorf("control: approval answers = %d, want 1", len(got))
	}
	if got := e.RefusedApprovals(); got != 1 {
		t.Errorf("control: refusals = %d after a patch under the caps, want still 1", got)
	}
}

// patchCallWith runs one apply_patch call through toolExecutor.Invoke with a
// description and a provider call id, which applyPatchCall leaves out.
func patchCallWith(t *testing.T, a *App, diff, description, callID string) agent.ToolResult {
	t.Helper()
	input, err := json.Marshal(map[string]string{"diff": diff, "description": description})
	if err != nil {
		t.Fatal(err)
	}
	te := &toolExecutor{app: a}
	return te.Invoke(context.Background(), agent.ToolCall{ID: callID, Name: "apply_patch", Input: input})
}

// TestShadowMetaCapIsCheckedBeforeApprovalAndRefused (review 5d, W2): a patch whose
// fields besides the diff pass session.MaxProposalMetaBytes is refused with the cap's
// message before approval is asked (so no approval line is left behind), is counted
// as a refusal, and is not recorded. The control, a description just under the cap,
// is asked about, granted and proposed, and adds no refusal. The check measures with
// session.ProposalMetaBytes, the Store's own measure: the test pins the boundary
// from both sides with it.
func TestShadowMetaCapIsCheckedBeforeApprovalAndRefused(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	over := strings.Repeat("d", session.MaxProposalMetaBytes+1000)
	res := patchCallWith(t, e.App, modifyA, over, "call")
	if res.OK || !strings.Contains(res.Content, metaTooLargeMessage()) {
		t.Fatalf("result = %+v, want the meta-too-large refusal", res)
	}
	if got := e.answered(); len(got) != 0 {
		t.Errorf("approval was asked %d times for a patch over the meta cap, want 0", len(got))
	}
	for _, m := range e.fe.received() {
		switch m.(type) {
		case event.ApprovalRequested, event.ApprovalGranted, event.ApprovalDenied:
			t.Errorf("an approval event %T was sent for a patch over the meta cap", m)
		}
	}
	if got := e.RefusedApprovals(); got != 1 {
		t.Errorf("refusals = %d, want 1", got)
	}
	if len(e.proposalsOnDisk(t)) != 0 || e.ProposedCount() != 0 || e.UnconfirmedProposals() != 0 {
		t.Error("a patch over the meta cap was recorded or counted")
	}

	// The boundary, by the shared measure: a proposal exactly at the cap passes the
	// check, one byte over is refused, and the Store would say the same.
	// The description is omitted from the line when empty, so measure with one byte.
	// The call id is in the line, so the context carries one, as a real call's does.
	ctx := context.WithValue(context.Background(), callIDKey{}, "call")
	withX := smallProposal("a.go", "d")
	withX.Description = "x"
	base, err := session.ProposalMetaBytes(proposalLine(1, withX, nil, "call"))
	if err != nil {
		t.Fatal(err)
	}
	atCap := smallProposal("a.go", "d")
	atCap.Description = "x" + strings.Repeat("d", session.MaxProposalMetaBytes-base)
	if err := e.CheckProposal(ctx, atCap); err != nil {
		t.Errorf("a proposal at exactly the cap was refused: %v", err)
	}
	atCap.Description += "d"
	var pe *tool.ProposeError
	if err := e.CheckProposal(ctx, atCap); !errors.As(err, &pe) || pe.Message != metaTooLargeMessage() || !pe.Cap {
		t.Errorf("one byte over the cap: %v, want the meta message with Cap set", err)
	}

	under := strings.Repeat("d", session.MaxProposalMetaBytes-2500)
	res = patchCallWith(t, e.App, modifyA, under, "call")
	if !res.OK || !strings.HasPrefix(res.Content, "patch proposed (#1, not applied)") {
		t.Fatalf("control: result = %+v, want proposal #1", res)
	}
	if got := e.answered(); len(got) != 1 {
		t.Errorf("control: approval answers = %d, want 1", len(got))
	}
	if got := e.RefusedApprovals(); got != 1 {
		t.Errorf("control: refusals = %d, want still 1", got)
	}
}

// TestShadowMetaCapCountsTheCallID (review 5d-p, S-a): the provider's call id is part
// of the line, and the check before approval reads it from the call's context, so a
// patch that passes the cap only without its id is refused before approval is asked,
// like any other patch over the cap: the model is told the cap's message, the refusal
// is counted, no approval is asked and nothing is recorded. The control, the same
// patch with an ordinary call id, is proposed and not refused.
func TestShadowMetaCapCountsTheCallID(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	nearCap := strings.Repeat("d", session.MaxProposalMetaBytes-2500)
	res := patchCallWith(t, e.App, modifyA, nearCap, strings.Repeat("c", 5000))
	if res.OK || !strings.Contains(res.Content, metaTooLargeMessage()) {
		t.Fatalf("result = %+v, want the meta-too-large refusal", res)
	}
	if got := e.answered(); len(got) != 0 {
		t.Errorf("approval was asked %d times, want 0: the call id is measured before approval", len(got))
	}
	for _, m := range e.fe.received() {
		switch m.(type) {
		case event.ApprovalRequested, event.ApprovalGranted, event.ApprovalDenied:
			t.Errorf("an approval event %T was sent for a patch over the meta cap", m)
		}
	}
	if got := e.RefusedApprovals(); got != 1 {
		t.Errorf("refusals = %d, want 1", got)
	}
	if len(e.proposalsOnDisk(t)) != 0 || e.ProposedCount() != 0 {
		t.Error("a patch over the meta cap was recorded or counted")
	}
	// Control: the same patch with an ordinary call id is proposed and not refused.
	res = patchCallWith(t, e.App, modifyA, nearCap, "call")
	if !res.OK {
		t.Fatalf("control: result = %+v", res)
	}
	if got := e.RefusedApprovals(); got != 1 {
		t.Errorf("control: refusals = %d, want still 1", got)
	}
}

// TestShadowStoreCapStopAfterApprovalIsRefused: the check before approval and the
// Store measure one line, so a cap stop after approval is rare (an overlap that
// lands between the two calls adds bytes). When the Store does stop a patch with a
// cap after approval was granted, here a recorder that answers as the Store does for
// a line over the cap, the patch is still a refusal: the model is told the cap's
// message, the refusal is counted, nothing is recorded and no number is used.
func TestShadowStoreCapStopAfterApprovalIsRefused(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	e.shadow.wrapRecorder = func(proposalRecorder) proposalRecorder {
		return recorderFunc(func(session.Proposal) error {
			return fmt.Errorf("%w: fields other than the diff take too much", session.ErrProposalTooLarge)
		})
	}
	res := applyPatchCall(t, e.App, modifyA)
	if res.OK || !strings.Contains(res.Content, metaTooLargeMessage()) {
		t.Fatalf("result = %+v, want the meta-too-large refusal", res)
	}
	if got := e.answered(); len(got) != 1 {
		t.Errorf("approval answers = %d, want 1: the stop is after approval here", len(got))
	}
	if got := e.RefusedApprovals(); got != 1 {
		t.Errorf("refusals = %d, want 1", got)
	}
	if e.ProposedCount() != 0 || e.UnconfirmedProposals() != 0 || e.shadow.lastN != 0 {
		t.Errorf("counts = %d proposed, %d unconfirmed, lastN %d, want 0, 0, 0", e.ProposedCount(), e.UnconfirmedProposals(), e.shadow.lastN)
	}
}

// TestShadowCountCapIsRefused (review 5d, W2): the 257th proposal is stopped before
// approval by the proposal-count cap, counted as a refusal and not asked about.
func TestShadowCountCapIsRefused(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	for i := 1; i <= session.MaxProposals; i++ {
		if _, err := e.Propose(context.Background(), smallProposal(fmt.Sprintf("f%d.go", i), "d")); err != nil {
			t.Fatalf("proposal %d: %v", i, err)
		}
	}
	if got := e.RefusedApprovals(); got != 0 {
		t.Fatalf("control: refusals = %d before the cap, want 0", got)
	}
	res := applyPatchCall(t, e.App, modifyA)
	if res.OK || !strings.Contains(res.Content, tooManyProposalsMessage()) {
		t.Fatalf("result = %+v, want the too-many-proposals refusal", res)
	}
	if got := e.answered(); len(got) != 0 {
		t.Errorf("approval was asked %d times for a patch over the count cap, want 0", len(got))
	}
	if got := e.RefusedApprovals(); got != 1 {
		t.Errorf("refusals = %d, want 1", got)
	}
}

// TestShadowCheckProposalMatchesPropose: CheckProposal refuses what Propose would
// refuse, with the same text, at each cap, writes nothing and uses no number; a
// proposal under the caps passes it.
func TestShadowCheckProposalMatchesPropose(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{})
	messageOf := func(err error) string {
		var pe *tool.ProposeError
		switch {
		case err == nil:
			return ""
		case errors.As(err, &pe):
			return pe.Message
		}
		return err.Error()
	}
	bg := context.Background()
	if err := e.CheckProposal(bg, smallProposal("a.go", "d")); err != nil {
		t.Fatalf("a small proposal: %v", err)
	}
	if got := messageOf(e.CheckProposal(bg, smallProposal("a.go", strings.Repeat("x", session.MaxProposedDiffBytes+1)))); got != diffTooLargeMessage() {
		t.Errorf("a diff over the cap: %q", got)
	}
	for i := 1; i <= session.MaxProposals; i++ {
		if _, err := e.Propose(context.Background(), smallProposal(fmt.Sprintf("f%d.go", i), "d")); err != nil {
			t.Fatalf("proposal %d: %v", i, err)
		}
	}
	p := smallProposal("one-more.go", "d")
	if got := messageOf(e.CheckProposal(bg, p)); got != tooManyProposalsMessage() {
		t.Errorf("the 257th proposal: %q, want %q", got, tooManyProposalsMessage())
	}
	_, err := e.Propose(context.Background(), p)
	if got := messageOf(err); got != tooManyProposalsMessage() {
		t.Errorf("Propose of the same: %q, want the same text", got)
	}
	if n := len(e.proposalsOnDisk(t)); n != session.MaxProposals {
		t.Errorf("lines on disk = %d, want %d: a check wrote or a refusal wrote", n, session.MaxProposals)
	}

	t.Run("run total", func(t *testing.T) {
		e := newShadowEnv(t, shadowOpts{})
		big := strings.Repeat("x", session.MaxProposedDiffBytes)
		for i := 1; i <= session.MaxProposedTotalBytes/session.MaxProposedDiffBytes; i++ {
			if _, err := e.Propose(context.Background(), smallProposal(fmt.Sprintf("f%d.go", i), big)); err != nil {
				t.Fatalf("proposal %d: %v", i, err)
			}
		}
		if got := messageOf(e.CheckProposal(bg, smallProposal("over.go", "x"))); got != tooMuchDiffMessage() {
			t.Errorf("past the run total: %q, want %q", got, tooMuchDiffMessage())
		}
	})

	t.Run("not a shadow App", func(t *testing.T) {
		n := newShadowEnv(t, shadowOpts{Normal: true})
		if err := n.CheckProposal(bg, smallProposal("a.go", "d")); err == nil {
			t.Error("a normal App passed CheckProposal")
		}
	})
}

// TestShadowExecutorRefusesAToolOnAnotherWorkspace (review 5c-p, S-2): a tool of a
// shadow-form type registered after SetShadow, whose workspace is not the App's own,
// is refused at call time and reads nothing of the other tree. Control: the same
// types over the App's own workspace run.
func TestShadowExecutorRefusesAToolOnAnotherWorkspace(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	otherRepo := newGitRepo(t, map[string]string{"secret.txt": "other tree\n"})
	other, err := workspace.Detect(otherRepo)
	if err != nil {
		t.Fatal(err)
	}

	for name, tl := range map[string]tool.Tool{
		"read_file":   &tool.ReadFile{WS: other},
		"list_files":  &tool.ListFiles{WS: other},
		"search_code": &tool.SearchCode{WS: other},
		"git_status":  &tool.GitStatus{WS: other, ReadOnly: true},
		"apply_patch": &tool.ShadowApplyPatch{WS: other, Approver: &approvalAdapter{app: e.App}, Proposer: e.App},
	} {
		t.Run(name, func(t *testing.T) {
			e.reg.Register(tl)
			before := e.RefusedApprovals()
			input := map[string]any{"path": "secret.txt", "query": "other", "diff": modifyA}
			res := invokeTool(context.Background(), e.App, name, input)
			if res.OK || res.Content != "policy_denied: "+tool.ShadowRefusalMessage(name) {
				t.Errorf("result = %+v, want the shadow refusal", res)
			}
			if strings.Contains(res.Content, "other tree") {
				t.Error("the refused tool read the other workspace")
			}
			if got := e.RefusedApprovals(); got != before+1 {
				t.Errorf("refusals = %d, want %d", got, before+1)
			}
		})
	}

	// Control: the same types over the App's own workspace.
	if err := os.WriteFile(filepath.Join(e.repo, "own.txt"), []byte("own tree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.reg.Register(&tool.ReadFile{WS: e.ws})
	res := invokeTool(context.Background(), e.App, "read_file", map[string]any{"path": "own.txt"})
	if !res.OK || !strings.Contains(res.Content, "own tree") {
		t.Errorf("control: read_file over the App's own workspace = %+v", res)
	}
}
