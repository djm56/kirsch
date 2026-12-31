package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
)

// Tests of the approval kind of a commit (m8-d9 step 4b): the request the App sends
// for git_commit, that it is never auto-approved or granted, and what the approval
// file answers for it. No tool is registered yet, so these call App.Request,
// RequestToolApproval and fileAnswer directly.

// commitProposal is the proposal the tests hand the App: a message with its trailers,
// one modified file and one left out, and the tool's two fixed notes.
func commitProposal(branch string) *tool.CommitProposal {
	return &tool.CommitProposal{
		Message: "Fix the thing\n\nKirsch-Session: sess-1\nKirsch-Model: ep/model-x\n",
		Branch:  branch,
		Files:   []tool.CommitFile{{Path: "a.go", Status: "M"}},
		LeftOut: []tool.CommitLeftOut{{Path: "c.go", Reason: "changed after the last patch (not by Kirsch)"}},
		Notes:   []string{"git hooks: not run", "signing: not configured"},
	}
}

// commitToolRequest is the request git_commit hands RequestToolApproval.
func commitToolRequest(branch string) tool.ApprovalRequest {
	return tool.ApprovalRequest{
		Operation:   policy.OperationCommit,
		Description: "commit 1 files to " + branch,
		Commit:      commitProposal(branch),
	}
}

// setWorktreeRecord gives e the worktree record SetWorktree would have stored. SetWorktree
// refuses once a session file is open, which newFileEnv has done, so the tests set the
// state directly.
func setWorktreeRecord(e *App, rec session.WorktreeRecord) {
	e.storeMu.Lock()
	e.worktree = &worktreeState{rec: rec}
	e.storeMu.Unlock()
}

// waitForNotice polls the messages the env was sent until one is a NoticeMsg whose text
// holds part, or two seconds pass. It reports whether one arrived.
func (e *patchEnv) waitForNotice(part string) bool {
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		e.mu.Lock()
		for _, m := range e.msgs {
			if n, ok := m.(tui.NoticeMsg); ok && strings.Contains(n.Text, part) {
				e.mu.Unlock()
				return true
			}
		}
		e.mu.Unlock()
	}
	return false
}

// TestCommitApprovalNeverAutoApproves (m8-d9 test 28): with the patch level at all, a
// patch is approved with no card, and a commit still sends an ApprovalRequestedMsg of
// kind "commit" that cannot be granted for a session and carries no grant scope. A
// session outcome is downgraded to allow-once with the notice, and no scope_granted
// line is written. Controls: the patch at the same level is auto-approved, and a
// session outcome on a command does write a scope_granted line.
func TestCommitApprovalNeverAutoApproves(t *testing.T) {
	e := newHeldPatchEnv(t, "all")
	ctx := context.Background()

	// The control: a patch at level all asks nobody.
	if got := e.RequestToolApproval(ctx, patchRequestFor("a.go")); got != policy.DecisionAllow {
		t.Fatalf("control: the patch at level all = %v, want allow", got)
	}
	if n := e.cardCount(); n != 0 {
		t.Fatalf("control: the patch at level all showed %d cards, want none", n)
	}

	// A commit at the same level asks.
	if got := e.RequestToolApproval(ctx, commitToolRequest("kirsch/t1")); got != policy.DecisionAllow {
		t.Fatalf("the commit the card approved = %v, want allow", got)
	}
	if n := e.cardCount(); n != 1 {
		t.Fatalf("a commit at level all showed %d cards, want 1", n)
	}
	card := e.lastCard(t)
	if card.Kind != "commit" {
		t.Errorf("Kind = %q, want commit", card.Kind)
	}
	if card.CanApproveForSession || card.GrantScope != "" {
		t.Errorf("the commit card offers a session grant: CanApproveForSession %v, GrantScope %q", card.CanApproveForSession, card.GrantScope)
	}
	if card.Description != "Commit 1 file to kirsch/t1" || card.Subject != "1 file to kirsch/t1" {
		t.Errorf("title %q, subject %q", card.Description, card.Subject)
	}

	// A session outcome is downgraded: the commit is allowed once, the user is told why,
	// and no grant is recorded.
	e.mu.Lock()
	e.sendFn = func(msg any) {
		e.mu.Lock()
		e.msgs = append(e.msgs, msg)
		e.mu.Unlock()
		if req, ok := msg.(tui.ApprovalRequestedMsg); ok {
			e.Resolve(req.ID, ApprovalOutcomeSession)
		}
	}
	e.mu.Unlock()
	if got := e.RequestToolApproval(ctx, commitToolRequest("kirsch/t1")); got != policy.DecisionAllow {
		t.Fatalf("a session outcome on a commit = %v, want allow once", got)
	}
	if !e.waitForNotice("Session grant denied") {
		t.Error("the user was not told the session grant was denied")
	}
	if got := len(linesOf(liveLog(t, e.App), "type", "approval.scope_granted")); got != 0 {
		t.Errorf("%d scope_granted lines were written for a commit, want none", got)
	}
	if err := e.policy().Grant(policy.OperationCommit, []string{"git", "commit"}); err != policy.ErrCommitGrantForbidden {
		t.Errorf("Grant(OperationCommit) = %v, want ErrCommitGrantForbidden", err)
	}

	// The control: the same outcome on a command writes the line.
	if got := e.RequestToolApproval(ctx, tool.ApprovalRequest{
		Operation: policy.OperationCommand, Argv: []string{"go", "test", "./..."}, Cwd: ".",
	}); got != policy.DecisionSession {
		t.Fatalf("control: a session outcome on a command = %v, want session", got)
	}
	if got := len(linesOf(liveLog(t, e.App), "type", "approval.scope_granted")); got != 1 {
		t.Errorf("control: %d scope_granted lines after a command grant, want 1", got)
	}
}

// TestCommitCardText: the detail the App builds for a commit card holds, in order, the
// message with its trailers (each line indented, the blank line kept), the files, the
// files left out with the reason and the two fixed notes; and an escape sequence or a
// newline in the message, a path, a reason or the branch reaches the card as neither.
// Controls: a plain proposal reads as the design shows it.
func TestCommitCardText(t *testing.T) {
	title, subject, detail := formatCommitDisplay(commitProposal("kirsch/t1"))
	want := []string{
		"message:",
		"  | Fix the thing",
		"",
		"  | Kirsch-Session: sess-1",
		"  | Kirsch-Model: ep/model-x",
		"files:",
		"  M a.go",
		"not committed:",
		"  c.go: changed after the last patch (not by Kirsch)",
		"git hooks: not run",
		"signing: not configured",
	}
	if title != "Commit 1 file to kirsch/t1" || subject != "1 file to kirsch/t1" {
		t.Errorf("title %q, subject %q", title, subject)
	}
	if strings.Join(detail, "\n") != strings.Join(want, "\n") {
		t.Errorf("detail =\n%s\nwant\n%s", strings.Join(detail, "\n"), strings.Join(want, "\n"))
	}

	// A message line that looks like a file row ("M secrets.env") is shown under the
	// message prefix, so no message line can be mistaken for a row of the files list:
	// every line between "message:" and "files:" starts with "  | " or is blank, and
	// no file row starts with "  | ".
	_, _, detail = formatCommitDisplay(&tool.CommitProposal{
		Message: "subject\n\nM secrets.env\n  M secrets.env\n",
		Branch:  "kirsch/t1",
		Files:   []tool.CommitFile{{Path: "a.go", Status: "M"}},
	})
	inMessage := false
	for _, line := range detail {
		switch {
		case line == "message:":
			inMessage = true
		case line == "files:":
			inMessage = false
		case inMessage && line != "" && !strings.HasPrefix(line, "  | "):
			t.Errorf("a message line lacks the message prefix: %q", line)
		case !inMessage && strings.HasPrefix(line, "  | "):
			t.Errorf("a line outside the message carries the message prefix: %q", line)
		}
	}
	if !slices.Contains(detail, "  | M secrets.env") || !slices.Contains(detail, "  |   M secrets.env") {
		t.Errorf("a lookalike message line is not shown under the prefix: %q", detail)
	}

	hostile := &tool.CommitProposal{
		Message: "subject \x1b[31mred\x1b[0m\nbody\x1b]0;title\x07 line\r\nnext\n",
		Branch:  "kirsch/\x1b[2Jx",
		Files:   []tool.CommitFile{{Path: "dir/\x1b[1mbold.go", Status: "M"}, {Path: "new\nline.go", Status: "A"}},
		LeftOut: []tool.CommitLeftOut{{Path: "x\x1b[0K.go", Reason: "r\x1b[1m"}},
		Notes:   []string{"git hooks: not run"},
	}
	title, subject, detail = formatCommitDisplay(hostile)
	for _, s := range append([]string{title, subject}, detail...) {
		if strings.ContainsAny(s, "\x1b\x07\r\n") {
			t.Errorf("a card line holds an escape or a line break: %q", s)
		}
	}
	if title != "Commit 2 files to kirsch/x" {
		t.Errorf("hostile title = %q", title)
	}

	if title, subject, detail := formatCommitDisplay(nil); title == "" || subject == "" || detail != nil {
		t.Errorf("a nil proposal = %q, %q, %v", title, subject, detail)
	}
}

// TestKindStringCommit: kindString gives "commit" for OperationCommit and still gives
// command and patch for the others. Control: unspecified still reads patch.
func TestKindStringCommit(t *testing.T) {
	for op, want := range map[policy.Operation]string{
		policy.OperationCommand:     "command",
		policy.OperationPatch:       "patch",
		policy.OperationUnspecified: "patch",
		policy.OperationCommit:      event.ApprovalKindCommit,
	} {
		if got := kindString(op); got != want {
			t.Errorf("kindString(%d) = %q, want %q", op, got, want)
		}
	}
}

// commitAnswerFile is a file that allows commits and one command, with a patch level
// above ask, so a commit's answer is decided by the commit rule alone.
const commitAnswerFile = "commit = \"allow\"\n" + allowAll

// TestFileAnswerCommit (m8-d9 test 30, the second half): the commit branch of fileAnswer
// reads WorktreeInfo and requires ok, Created, Branch equal to the commit's branch and
// the kirsch/ prefix; a table over Created true and false, a branch that is not the
// info's, no worktree and a branch with no kirsch/ prefix; no commit key and no payload
// deny; the lock-not-held, strict-profile and cancelled-turn denials apply to a commit
// as to a patch. Control: the row with everything in place approves once, with the
// policy-file source.
func TestFileAnswerCommit(t *testing.T) {
	rec := func(name, branch string, created bool) *session.WorktreeRecord {
		return &session.WorktreeRecord{Name: name, Path: ".kirsch/worktrees/" + name, Branch: branch, Base: worktreeRec.Base, Created: created}
	}
	for _, c := range []struct {
		name    string
		file    string
		wt      *session.WorktreeRecord // nil: no worktree was set
		branch  string
		payload bool
		allow   bool
		reason  string
	}{
		{"control: a worktree this run created", commitAnswerFile, rec("t1", "kirsch/t1", true), "kirsch/t1", true, true, `allowed by commit = "allow"`},
		{"a worktree this run reused", commitAnswerFile, rec("t1", "kirsch/t1", false), "kirsch/t1", true, false, "created its own --worktree"},
		{"no worktree at all", commitAnswerFile, nil, "kirsch/t1", true, false, "created its own --worktree"},
		{"a branch that is not the worktree's", commitAnswerFile, rec("t1", "kirsch/t1", true), "kirsch/other", true, false, "created its own --worktree"},
		{"the main branch in a created record", commitAnswerFile, rec("t1", "main", true), "main", true, false, "created its own --worktree"},
		{"a record branch without the prefix", commitAnswerFile, rec("t1", "feature/x", true), "feature/x", true, false, "created its own --worktree"},
		{"a branch that differs from the worktree's only in case", commitAnswerFile, rec("t1", "kirsch/t1", true), "KIRSCH/t1", true, false, "created its own --worktree"},
		{"no commit key", allowAll, rec("t1", "kirsch/t1", true), "kirsch/t1", true, false, `the file has no commit = "allow"`},
		{"no payload", commitAnswerFile, rec("t1", "kirsch/t1", true), "kirsch/t1", false, false, "carries no commit"},
		{"a file under paths_deny", "paths_deny = [\"a.go\"]\n" + commitAnswerFile, rec("t1", "kirsch/t1", true), "kirsch/t1", true, false, "matches paths_deny"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newFileEnv(t, nil)
			setAllowFile(t, e.App, c.file)
			if c.wt != nil {
				setWorktreeRecord(e.App, *c.wt)
			}
			ap := &approval{operation: policy.OperationCommit}
			if c.payload {
				ap.commit = commitProposal(c.branch)
			}
			ans := e.fileAnswer(context.Background(), ap)
			if c.allow {
				if ans.Verdict != event.ApprovalOnce || ans.Source != event.ApprovalSourcePolicyFile || ans.Reason != c.reason {
					t.Errorf("answer = %+v, want an approval once from the policy file with %q", ans, c.reason)
				}
				return
			}
			if ans.Verdict != event.ApprovalDeny || ans.Source != event.ApprovalSourcePolicyFile || !strings.Contains(ans.Reason, c.reason) {
				t.Errorf("answer = %+v, want a policy-file denial holding %q", ans, c.reason)
			}
		})
	}

	// The three holds every request gets apply to a commit as to a patch.
	setup := func(t *testing.T) *fileEnv {
		e := newFileEnv(t, nil)
		setAllowFile(t, e.App, commitAnswerFile)
		setWorktreeRecord(e.App, *rec0())
		return e
	}
	approved := func(ctx context.Context, e *fileEnv) event.ApprovalDecision {
		return e.fileAnswer(ctx, &approval{operation: policy.OperationCommit, commit: commitProposal("kirsch/t1")})
	}
	t.Run("the lock is not held", func(t *testing.T) {
		e := setup(t)
		e.lockHeld.Store(false)
		reason, forced := e.lockForcesAsk()
		if !forced {
			t.Fatal("the lock is not held but lockForcesAsk is false")
		}
		if ans := approved(context.Background(), e); ans.Verdict != event.ApprovalDeny || !strings.Contains(ans.Reason, reason) {
			t.Errorf("answer = %+v, want a denial carrying %q", ans, reason)
		}
		e.lockHeld.Store(true)
		if ans := approved(context.Background(), e); ans.Verdict != event.ApprovalOnce {
			t.Errorf("control: with the lock held the answer = %+v", ans)
		}
	})
	t.Run("a strict profile", func(t *testing.T) {
		e := setup(t)
		strict(e.App, agent.PolicyCareful)
		if ans := approved(context.Background(), e); ans.Verdict != event.ApprovalDeny || !strings.Contains(ans.Reason, "careful") {
			t.Errorf("answer = %+v, want a denial naming the profile", ans)
		}
	})
	t.Run("a cancelled turn", func(t *testing.T) {
		e := setup(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if ans := approved(ctx, e); ans.Verdict != event.ApprovalDeny || !strings.Contains(ans.Reason, "the turn was cancelled") {
			t.Errorf("answer = %+v, want the cancelled-turn denial", ans)
		}
	})
}

// rec0 is the record of a worktree this run created, on kirsch/t1.
func rec0() *session.WorktreeRecord {
	r := worktreeRec
	return &r
}
