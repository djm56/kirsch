package tui

import (
	"strings"
	"testing"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

// commitCardRequest is the message the app sends for a git_commit approval: kind
// ApprovalKindCommit, the title and subject app.formatCommitDisplay builds, and the
// detail lines it builds (the message with its trailers, the files, what is left
// out and the two fixed notes). CanApproveForSession and GrantScope are set on
// purpose, so a test of the card shows the card ignoring them.
func commitCardRequest(id int64) ApprovalRequestedMsg {
	return ApprovalRequestedMsg{
		ID:                   id,
		Description:          "Commit 2 files to kirsch/t1",
		Kind:                 ApprovalKindCommit,
		CanApproveForSession: true,
		Subject:              "2 files to kirsch/t1",
		Detail: []string{
			"message:",
			"  Fix the thing",
			"",
			"  Kirsch-Session: sess-1",
			"  Kirsch-Model: ep/model-x",
			"files:",
			"  M a.go",
			"  A b.go",
			"not committed:",
			"  c.go: had uncommitted changes before the first patch",
			"git hooks: not run",
			"signing: not configured",
		},
		GrantScope: "git commit",
	}
}

// pendingCommitModel is a Model at 80 by 24 that has received req and shows it as the
// pending approval.
func pendingCommitModel(req ApprovalRequestedMsg) Model {
	m := New(Options{})
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	updated, _ = updated.(Model).Update(req)
	return updated.(Model)
}

// approvalCardOf returns the one approval card of m.
func approvalCardOf(t *testing.T, m Model) *ApprovalCard {
	t.Helper()
	for _, it := range m.tr.Items() {
		if it.Kind == KindApproval {
			return it.Approval
		}
	}
	t.Fatal("no approval card in the transcript")
	return nil
}

// TestApprovalCommitCard (m8-d9 test 31): a commit request renders the title, the
// message block, the files, the left-out block and "git hooks: not run"; the action row
// is "[y] approve   [n] reject   [d] detail" with no [a] and no "view diff"; a does
// nothing; d opens the detail modal with the detail lines; y and n resolve the card; the
// resolved line names git_commit; escape sequences and line breaks in the message, a
// path and the title render as neither. Control: a command card made from the same
// message still offers [a], which a resolves for the session.
func TestApprovalCommitCard(t *testing.T) {
	press := func(m Model, r rune) Model {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		return updated.(Model)
	}
	ctx := renderCtx{W: 80, Sty: NewStyles(NewRenderer(false), false), G: NewGlyphs(true)}

	t.Run("the pending card", func(t *testing.T) {
		m := pendingCommitModel(commitCardRequest(1))
		card := approvalCardOf(t, m)
		if card.Kind != ApprovalCommit {
			t.Fatalf("card kind = %v, want ApprovalCommit", card.Kind)
		}
		if card.OffersSessionGrant() || card.GrantScope != "" {
			t.Errorf("the commit card offers a session grant (scope %q)", card.GrantScope)
		}
		got := strings.Join(renderApproval(card, ctx), "\n")
		for _, want := range []string{
			"Commit 2 files to kirsch/t1",
			"message:", "Fix the thing", "Kirsch-Session: sess-1", "Kirsch-Model: ep/model-x",
			"files:", "M a.go", "A b.go",
			"not committed:", "c.go: had uncommitted changes before the first patch",
			"git hooks: not run", "signing: not configured",
			"[y] approve   [n] reject   [d] detail",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("the card lacks %q:\n%s", want, got)
			}
		}
		for _, bad := range []string{"[a]", "view diff", "session"} {
			if strings.Contains(got, bad) {
				t.Errorf("the card holds %q:\n%s", bad, got)
			}
		}
		if hint := m.hintRow(m.layout()); !strings.Contains(hint, "d detail") {
			t.Errorf("hint %q lacks d detail", hint)
		}
	})

	t.Run("the keys", func(t *testing.T) {
		m := pendingCommitModel(commitCardRequest(1))
		after := press(m, 'a')
		if got := approvalCardOf(t, after).Outcome; got != Unresolved {
			t.Errorf("a on a commit card gave outcome %v, want Unresolved (still pending)", got)
		}
		opened := press(after, 'd')
		if !opened.overlayOpen() || opened.modal == nil {
			t.Fatal("d on a commit card opened no modal")
		}
		if got, want := strings.Join(opened.modal.Lines, "\n"), strings.Join(commitCardRequest(1).Detail, "\n"); got != want {
			t.Errorf("the detail modal holds\n%s\nwant\n%s", got, want)
		}
		if got := approvalCardOf(t, press(m, 'y')).Outcome; got != Approved {
			t.Errorf("y gave outcome %v, want Approved", got)
		}
		if got := approvalCardOf(t, press(m, 'n')).Outcome; got != Rejected {
			t.Errorf("n gave outcome %v, want Rejected", got)
		}
	})

	t.Run("the resolved line", func(t *testing.T) {
		for _, tc := range []struct {
			outcome ApprovalOutcome
			want    string
		}{
			{Approved, "▸ git_commit 2 files to kirsch/t1 · ✓ approved"},
			{Rejected, "▸ git_commit 2 files to kirsch/t1 · ✗ rejected"},
		} {
			card := &ApprovalCard{Kind: ApprovalCommit, Title: "Commit 2 files to kirsch/t1", Subject: "2 files to kirsch/t1", Outcome: tc.outcome}
			got := renderApproval(card, ctx)
			if len(got) != 1 || got[0] != tc.want {
				t.Errorf("outcome %v rendered %q, want %q", tc.outcome, got, tc.want)
			}
		}
	})

	t.Run("hostile text renders as neither an escape nor a line break", func(t *testing.T) {
		req := commitCardRequest(1)
		req.Description = "Commit 1 file to kirsch/\x1b[2Jx"
		req.Subject = "1 file to \x1b]0;title\x07x"
		req.Detail = []string{
			"message:",
			"  red \x1b[31mtext\x1b[0m and a bell \x07",
			"files:",
			"  M dir/\x1b[1mbold.go",
			"  A new\nline.go",
		}
		m := pendingCommitModel(req)
		card := approvalCardOf(t, m)
		rows := renderApproval(card, ctx)
		rows = append(rows, card.Title, card.Subject)
		rows = append(rows, card.Detail...)
		for _, row := range rows {
			if strings.ContainsFunc(row, func(r rune) bool { return r == '\x1b' || (unicode.IsControl(r) && r != '\n') }) {
				t.Errorf("a card row holds a control character: %q", row)
			}
		}
		for _, row := range card.Detail {
			if strings.Contains(row, "\n") {
				t.Errorf("a detail row holds a line break: %q", row)
			}
		}
		if got := strings.Join(rows, "\n"); !strings.Contains(got, "bold.go") || !strings.Contains(got, "line.go") {
			t.Errorf("the sanitised card lost its paths:\n%s", got)
		}
	})

	t.Run("control: a command card from the same message offers a", func(t *testing.T) {
		req := commitCardRequest(1)
		req.Kind = "command"
		m := pendingCommitModel(req)
		card := approvalCardOf(t, m)
		if !card.OffersSessionGrant() {
			t.Fatal("control: a command card from the same message should offer a session grant")
		}
		if got := strings.Join(renderApproval(card, ctx), "\n"); !strings.Contains(got, "[a] approve for session") {
			t.Errorf("control: the command card lacks [a]:\n%s", got)
		}
		if got := approvalCardOf(t, press(m, 'a')).Outcome; got != ApprovedSession {
			t.Errorf("control: a on a command card gave outcome %v, want ApprovedSession", got)
		}
	})
}
