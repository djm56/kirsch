package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/workspace"
)

// Tests of the shadow form of apply_patch (m8-d4 step C, design note sections 3.1
// to 3.4 and 11.3): the order of calls, what is recorded, what the model is told,
// and that nothing is written.

// shadowLog records the order in which the approver and the proposer were called.
type shadowLog struct {
	calls []string
}

// logApprover is a policy approver that logs its call and returns decision.
type logApprover struct {
	*fakeApprover
	log *shadowLog
}

func (a *logApprover) Request(ctx context.Context, req ApprovalRequest) policy.Decision {
	a.log.calls = append(a.log.calls, "approve")
	return a.fakeApprover.Request(ctx, req)
}

// fakeProposer records each proposal it is given, and answers with receipt and err.
type fakeProposer struct {
	log     *shadowLog
	got     []Proposal
	receipt Receipt
	err     error
	// checkErr is what CheckProposal returns; checked holds the proposals it saw.
	checkErr error
	checked  []Proposal
}

func (p *fakeProposer) CheckProposal(_ context.Context, prop Proposal) error {
	p.log.calls = append(p.log.calls, "check")
	p.checked = append(p.checked, prop)
	return p.checkErr
}

func (p *fakeProposer) Propose(_ context.Context, prop Proposal) (Receipt, error) {
	p.log.calls = append(p.log.calls, "propose")
	p.got = append(p.got, prop)
	return p.receipt, p.err
}

// shadowFixture is a workspace holding a.go ("one\ntwo\nthree\n") and the tool
// over it, with an approver that decides decision.
func shadowFixture(t *testing.T, decision policy.Decision) (*ShadowApplyPatch, *fakeProposer, *logApprover, *workspace.Workspace) {
	t.Helper()
	ws := newTestWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws.Root, "a.go"), []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	log := &shadowLog{}
	ap := &logApprover{fakeApprover: newFakeApprover(decision), log: log}
	pr := &fakeProposer{log: log, receipt: Receipt{N: 1}}
	return &ShadowApplyPatch{WS: ws, Approver: ap, Proposer: pr}, pr, ap, ws
}

// shadowInvoke calls the tool with a diff and a description.
func shadowInvoke(tl *ShadowApplyPatch, diff, description string) Result {
	raw, _ := json.Marshal(map[string]string{"diff": diff, "description": description})
	return tl.Invoke(context.Background(), raw)
}

const (
	shadowModifyA = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,3 @@\n one\n-two\n+TWO\n three\n"
	// shadowCreateNew creates new.go with two lines.
	shadowCreateNew = "diff --git a/new.go b/new.go\nnew file mode 100644\n--- /dev/null\n+++ b/new.go\n@@ -0,0 +1,2 @@\n+x\n+y\n"
)

// TestShadowPatchValidatesThenAsksThenRecords: the order of calls is validate,
// approval, propose, and a patch that does not validate never reaches approval or
// the proposer.
func TestShadowPatchValidatesThenAsksThenRecords(t *testing.T) {
	tl, pr, ap, _ := shadowFixture(t, policy.DecisionAllow)

	// A patch that conflicts with the file: validation fails first.
	bad := "--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,3 @@\n one\n-NOPE\n+TWO\n three\n"
	res := shadowInvoke(tl, bad, "")
	if res.OK || res.Error == nil || res.Error.Kind != KindPatchConflict {
		t.Fatalf("conflicting patch result = %+v, want a patch_conflict failure", res)
	}
	if len(pr.log.calls) != 0 {
		t.Errorf("an invalid patch reached %v, want neither approval nor the proposer", pr.log.calls)
	}

	res = shadowInvoke(tl, shadowModifyA, "uppercase two")
	if !res.OK {
		t.Fatalf("valid patch result = %+v", res)
	}
	if got := strings.Join(pr.log.calls, ","); got != "check,approve,propose" {
		t.Errorf("call order = %q, want check,approve,propose", got)
	}
	if !ap.called || ap.lastReq.Operation != policy.OperationPatch || ap.lastReq.Description != "uppercase two" {
		t.Errorf("approval request = %+v", ap.lastReq)
	}
	// The approver is sent the original changes, with the paths as the diff gave them.
	if len(ap.lastReq.Changes) != 1 || ap.lastReq.Changes[0].Path != "a.go" {
		t.Errorf("approval changes = %+v, want the relative change", ap.lastReq.Changes)
	}
}

// TestShadowCapsAreCheckedBeforeApproval (review 5c, S2): a patch the proposer says
// is over a cap is refused with the proposer's own words before the approver is
// asked, so no approval is requested and nothing is proposed. The control, a proposer
// that passes the check, reaches the approver and the proposer, and sees the very
// proposal that is then proposed.
func TestShadowCapsAreCheckedBeforeApproval(t *testing.T) {
	tl, pr, ap, _ := shadowFixture(t, policy.DecisionAllow)
	pr.checkErr = &ProposeError{Kind: KindToolInputInvalid, Message: "patch not proposed: the diff is over 256 KiB", Cap: true}
	res := shadowInvoke(tl, shadowModifyA, "")
	if res.OK || res.Error == nil || res.Error.Kind != KindToolInputInvalid || res.Error.Message != "patch not proposed: the diff is over 256 KiB" {
		t.Fatalf("result = %+v, want the proposer's refusal", res)
	}
	if ap.called {
		t.Error("the approver was asked about a patch over a cap")
	}
	if got := strings.Join(pr.log.calls, ","); got != "check" {
		t.Errorf("calls = %q, want only check", got)
	}
	// A patch stopped by a cap is a refusal: the approver is told (review 5d, W2).
	if want := []string{"patch: the diff is over 256 KiB"}; !reflect.DeepEqual(ap.refusals, want) {
		t.Errorf("refusals = %q, want %q", ap.refusals, want)
	}

	pr.checkErr = nil
	pr.log.calls = nil
	if res := shadowInvoke(tl, shadowModifyA, ""); !res.OK {
		t.Fatalf("control result = %+v", res)
	}
	if len(ap.refusals) != 1 {
		t.Errorf("control: a patch under the caps was reported as refused: %q", ap.refusals)
	}
	if !ap.called || len(pr.got) != 1 || len(pr.checked) != 2 || !reflect.DeepEqual(pr.checked[1], pr.got[0]) {
		t.Errorf("control: approved %v, proposed %d, checked %d; the checked proposal must be the proposed one", ap.called, len(pr.got), len(pr.checked))
	}
}

// TestShadowCapAfterApprovalIsRefused (review 5d, W2): a patch the proposer stops
// with a cap only when it records it, after approval was granted, is reported to the
// approver as a refusal ("patch"), so it is counted and the run exits 4. The model
// reads the proposer's text. Two controls: a failure to record that is not a cap
// (a write error, or a ProposeError without Cap) is not reported as refused, and a
// patch that records is not either.
func TestShadowCapAfterApprovalIsRefused(t *testing.T) {
	const msg = "patch not proposed: the description and file list of this patch take more than 64 KiB to record"
	tl, pr, ap, _ := shadowFixture(t, policy.DecisionAllow)
	pr.err = &ProposeError{Kind: KindToolInputInvalid, Message: msg, Cap: true}
	res := shadowInvoke(tl, shadowModifyA, "")
	if res.OK || res.Error == nil || res.Error.Message != msg {
		t.Fatalf("result = %+v, want the proposer's refusal", res)
	}
	if got := strings.Join(pr.log.calls, ","); got != "check,approve,propose" {
		t.Errorf("calls = %q, want the cap to be met after approval", got)
	}
	if want := []string{"patch: " + strings.TrimPrefix(msg, "patch not proposed: ")}; !reflect.DeepEqual(ap.refusals, want) {
		t.Errorf("refusals = %q, want %q", ap.refusals, want)
	}

	ap.refusals = nil
	pr.err = errors.New("disk on fire")
	shadowInvoke(tl, shadowModifyA, "")
	pr.err = &ProposeError{Kind: KindInternal, Message: "patch not proposed: could not record it: x"}
	shadowInvoke(tl, shadowModifyA, "")
	pr.err = nil
	if res := shadowInvoke(tl, shadowModifyA, ""); !res.OK {
		t.Fatalf("control result = %+v", res)
	}
	if len(ap.refusals) != 0 {
		t.Errorf("a failure that is not a cap, or a recorded patch, was reported as refused: %q", ap.refusals)
	}
}

// TestShadowDeniedPatchIsNotProposed: a denial returns "patch rejected" and
// reaches no proposer.
func TestShadowDeniedPatchIsNotProposed(t *testing.T) {
	tl, pr, _, _ := shadowFixture(t, policy.DecisionDeny)
	res := shadowInvoke(tl, shadowModifyA, "")
	if res.OK || res.Error == nil || res.Error.Kind != KindPolicyDenied || res.Error.Message != "patch rejected" {
		t.Fatalf("denied patch result = %+v, want policy_denied \"patch rejected\"", res)
	}
	if len(pr.got) != 0 {
		t.Errorf("a denied patch was proposed: %+v", pr.got)
	}
}

// TestShadowProposalCarriesTheValidatedFields: the proposal holds the diff byte for
// byte, the workspace-relative paths, the operations, the digest of what each
// change would leave, the line counts and the description.
func TestShadowProposalCarriesTheValidatedFields(t *testing.T) {
	tl, pr, _, ws := shadowFixture(t, policy.DecisionAllow)
	diff := shadowModifyA + shadowCreateNew
	if res := shadowInvoke(tl, diff, "two files"); !res.OK {
		t.Fatalf("result = %+v", res)
	}
	if len(pr.got) != 1 {
		t.Fatalf("proposals = %d, want 1", len(pr.got))
	}
	got := pr.got[0]
	if got.Diff != diff || got.Description != "two files" {
		t.Errorf("diff or description changed: %q %q", got.Diff, got.Description)
	}
	if !reflect.DeepEqual(got.Paths, []string{"a.go", "new.go"}) {
		t.Errorf("Paths = %v", got.Paths)
	}
	if !reflect.DeepEqual(got.Ops, []string{"modify", "create"}) {
		t.Errorf("Ops = %v", got.Ops)
	}
	if !reflect.DeepEqual(got.OldPaths, []string{"", ""}) {
		t.Errorf("OldPaths = %v", got.OldPaths)
	}
	if got.Added != 3 || got.Removed != 1 {
		t.Errorf("counts = +%d -%d, want +3 -1", got.Added, got.Removed)
	}
	for i, sha := range got.AfterSHA256 {
		if len(sha) != 64 {
			t.Errorf("AfterSHA256[%d] = %q, want 64 hex digits", i, sha)
		}
	}
	// The digest of a.go after the change is the digest patch.Validate reports.
	changes, _ := patch.Parse([]byte(diff))
	for i := range changes {
		changes[i].Path = filepath.Join(ws.CanonicalRoot, changes[i].Path)
	}
	val, err := patch.Validate(changes)
	if err != nil {
		t.Fatal(err)
	}
	if got.AfterSHA256[0] != val.Files[0].AfterSHA256 {
		t.Errorf("AfterSHA256[0] = %s, want %s", got.AfterSHA256[0], val.Files[0].AfterSHA256)
	}
}

// TestShadowProposalRecordsDeleteAndRename: a delete has an empty digest and a
// rename carries its source in OldPaths.
func TestShadowProposalRecordsDeleteAndRename(t *testing.T) {
	tl, pr, _, ws := shadowFixture(t, policy.DecisionAllow)
	if err := os.WriteFile(filepath.Join(ws.Root, "b.go"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := "diff --git a/b.go b/b.go\ndeleted file mode 100644\n--- a/b.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-b\n" +
		"diff --git a/a.go b/c.go\nsimilarity index 100%\nrename from a.go\nrename to c.go\n"
	if res := shadowInvoke(tl, diff, ""); !res.OK {
		t.Fatalf("result = %+v", res)
	}
	got := pr.got[0]
	if !reflect.DeepEqual(got.Ops, []string{"delete", "rename"}) {
		t.Fatalf("Ops = %v", got.Ops)
	}
	if got.AfterSHA256[0] != "" || got.AfterSHA256[1] == "" {
		t.Errorf("AfterSHA256 = %v, want empty for the delete only", got.AfterSHA256)
	}
	if got.Paths[1] != "c.go" || got.OldPaths[1] != "a.go" || got.OldPaths[0] != "" {
		t.Errorf("paths = %v old = %v", got.Paths, got.OldPaths)
	}
}

// TestShadowApplyPatchWritesNothing: a proposed patch leaves the folder as it was
// (names, sizes and modification times, the folder's own included), and a later
// read sees the old bytes.
func TestShadowApplyPatchWritesNothing(t *testing.T) {
	tl, _, _, ws := shadowFixture(t, policy.DecisionAllow)
	before := snapshotDir(t, ws.Root)
	diff := shadowModifyA + shadowCreateNew
	if res := shadowInvoke(tl, diff, ""); !res.OK {
		t.Fatalf("result = %+v", res)
	}
	if after := snapshotDir(t, ws.Root); !reflect.DeepEqual(before, after) {
		t.Errorf("the folder changed:\nbefore %v\nafter  %v", before, after)
	}
	if b, _ := os.ReadFile(filepath.Join(ws.Root, "a.go")); string(b) != "one\ntwo\nthree\n" {
		t.Errorf("a.go = %q, want the old content", b)
	}
}

// snapshotDir lists every entry under dir with its mode, size and modification
// time, directories included.
func snapshotDir(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out = append(out, fmt.Sprintf("%s|%s|%s|%d", rel, info.Mode(), info.ModTime(), info.Size()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestShadowRecordFailureIsNotProposed: a proposer that fails gives a failure the
// model reads as "not proposed", whatever the error; a *ProposeError keeps its own
// kind and text.
func TestShadowRecordFailureIsNotProposed(t *testing.T) {
	tl, pr, _, _ := shadowFixture(t, policy.DecisionAllow)

	pr.err = errors.New("disk on fire")
	res := shadowInvoke(tl, shadowModifyA, "")
	if res.OK || res.Error == nil || !strings.HasPrefix(res.Error.Message, "patch not proposed: could not record it: disk on fire") {
		t.Errorf("record failure result = %+v", res)
	}
	if strings.Contains(res.Content+res.DisplaySummary, "patch proposed") {
		t.Errorf("a failed record was reported as proposed: %+v", res)
	}

	pr.err = &ProposeError{Kind: KindToolInputInvalid, Message: "patch not proposed: fixed text"}
	res = shadowInvoke(tl, shadowModifyA, "")
	if res.OK || res.Error.Kind != KindToolInputInvalid || res.Error.Message != "patch not proposed: fixed text" {
		t.Errorf("ProposeError result = %+v", res)
	}
}

// TestShadowProposalResultText: the prefix is fixed, and the overlap sentence is
// there only when an earlier proposal touches a file this one touches.
func TestShadowProposalResultText(t *testing.T) {
	const prefix = "patch proposed (#2, not applied): this is a shadow run, so the working tree is unchanged."
	plain := proposedMessage(Receipt{N: 2})
	if !strings.HasPrefix(plain, prefix) {
		t.Errorf("message = %q, want prefix %q", plain, prefix)
	}
	if strings.Contains(plain, "overlap") || strings.Contains(plain, "also in proposal") {
		t.Errorf("a patch with no overlap got the overlap sentence: %q", plain)
	}
	if !strings.Contains(plain, "Files you read still show their old content") {
		t.Errorf("message lacks the old-content hint: %q", plain)
	}
	one := proposedMessage(Receipt{N: 2, Overlaps: []int{1}})
	if !strings.HasPrefix(one, prefix) || !strings.Contains(one, "It touches a file also in proposal #1; both were checked against the unchanged tree and the second may not apply after the first.") {
		t.Errorf("one overlap: %q", one)
	}
	many := proposedMessage(Receipt{N: 4, Overlaps: []int{1, 3}})
	if !strings.Contains(many, "proposals #1, #3") {
		t.Errorf("two overlaps: %q", many)
	}
}

// TestShadowMoveTextsMatchAppliedMessage: the text of a moved hunk is the one
// ApplyPatch reports, so the two modes cannot drift apart.
func TestShadowMoveTextsMatchAppliedMessage(t *testing.T) {
	changes := []patch.FileChange{{Path: "a.go"}, {Path: "sub/b.go"}}
	moves := []patch.HunkMove{
		{Change: 0, Hunk: 2, Declared: 38, Applied: 40},
		{Change: 1, Hunk: 1, Declared: 5, Applied: 3, Insertion: true},
	}
	want := appliedMessage(changes, moves)
	got := "patch applied; " + strings.Join(moveTexts(changes, moves), "; ")
	if got != want {
		t.Errorf("moveTexts = %q, want %q", got, want)
	}
	if len(moveTexts(changes, nil)) != 0 {
		t.Error("no moves must give no texts")
	}
}

// TestShadowApplyPatchSharesErrorsWithApplyPatch: parse and workspace failures are
// the same results ApplyPatch gives, and a path the workspace refuses is reported
// to the approver as a refusal, before any approval.
func TestShadowApplyPatchSharesErrorsWithApplyPatch(t *testing.T) {
	tl, pr, ap, ws := shadowFixture(t, policy.DecisionAllow)
	real := &ApplyPatch{WS: ws, Approver: newFakeApprover(policy.DecisionAllow)}
	for name, diff := range map[string]string{
		"malformed":  "not a diff at all",
		"denylisted": "--- a/.git/config\n+++ b/.git/config\n@@ -1 +1 @@\n-a\n+b\n",
		"escaping":   "--- a/../x\n+++ b/../x\n@@ -1 +1 @@\n-a\n+b\n",
	} {
		t.Run(name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]string{"diff": diff})
			got := tl.Invoke(context.Background(), raw)
			want := real.Invoke(context.Background(), raw)
			if got.OK || !reflect.DeepEqual(got.Error, want.Error) {
				t.Errorf("shadow result %+v, ApplyPatch result %+v", got, want)
			}
		})
	}
	if ap.called || len(pr.got) != 0 {
		t.Error("a refused path reached approval or the proposer")
	}
	if len(ap.refusals) == 0 {
		t.Error("a path the workspace refuses was not reported to the approver")
	}
}

// TestShadowApplyPatchNeedsAProposer: a tool with no proposer fails closed, after
// approval, and records nothing.
func TestShadowApplyPatchNeedsAProposer(t *testing.T) {
	tl, _, _, _ := shadowFixture(t, policy.DecisionAllow)
	tl.Proposer = nil
	res := shadowInvoke(tl, shadowModifyA, "")
	if res.OK || res.Error == nil || res.Error.Kind != KindInternal {
		t.Errorf("result = %+v, want an internal failure", res)
	}
}

// TestShadowApplyPatchSourceWritesNothing: the source of the shadow tools holds no
// call that stages, commits, writes, renames, removes, creates, starts a process or
// runs git. The tokens are searched for in the whole text, comments included, so
// the files must not even name them.
func TestShadowApplyPatchSourceWritesNothing(t *testing.T) {
	forbidden := []string{
		"patch.Stage", ".Commit(", "os.WriteFile", "os.Rename", "os.Remove",
		"os.Create", "os.Mkdir", "os.CreateTemp", "os.OpenFile", "exec.", "RunGit",
	}
	for _, name := range []string{"shadow_apply_patch.go", "shadow_tools.go"} {
		src, err := os.ReadFile(name) // #nosec G304 -- fixed names in this package's folder
		if err != nil {
			t.Fatal(err)
		}
		for _, tok := range forbidden {
			if strings.Contains(string(src), tok) {
				t.Errorf("%s names %q, which the shadow tools must not use", name, tok)
			}
		}
	}
}
