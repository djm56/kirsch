package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// loopCardRequest is the message the app sends for a repeated call of
// read_file: kind ApprovalKindLoop, the title and body app.ApproveLoop builds,
// and CanApproveForSession true on purpose, so that a test of the card shows
// the card ignoring it.
func loopCardRequest(id int64) ApprovalRequestedMsg {
	return ApprovalRequestedMsg{
		ID:                   id,
		Description:          "repeated tool call",
		Kind:                 ApprovalKindLoop,
		CanApproveForSession: true,
		Subject:              "read_file",
		Detail:               []string{"read_file requested 3 times in a row with the same input"},
		GrantScope:           "read_file",
	}
}

// loopCardWanted is the pending loop card at the standard width, 80 cells, as
// renderApproval draws it with plain styles and the Unicode glyphs.
var loopCardWanted = []string{
	"┌─ approval required ──────────────────────────────────────────────────────────┐",
	"│ repeated tool call                                                           │",
	"│                                                                              │",
	"│ read_file requested 3 times in a row with the same input                     │",
	"│                                                                              │",
	"│ [y] run it again   [n] stop the turn                                         │",
	"└──────────────────────────────────────────────────────────────────────────────┘",
}

// loopCardWantedASCII is the same card with the ASCII glyphs.
var loopCardWantedASCII = []string{
	"+- approval required ----------------------------------------------------------+",
	"| repeated tool call                                                           |",
	"|                                                                              |",
	"| read_file requested 3 times in a row with the same input                     |",
	"|                                                                              |",
	"| [y] run it again   [n] stop the turn                                         |",
	"+------------------------------------------------------------------------------+",
}

// TestLoopCardRendersTitleBodyAndActions drives the message through Update,
// then draws the card it made with renderApproval, the card renderer, at width
// 80, once with Unicode glyphs and once with the ASCII fallback. The test calls
// renderApproval directly, not View, so it pins the card and not the frame.
func TestLoopCardRendersTitleBodyAndActions(t *testing.T) {
	m := New(Options{})
	updated, _ := m.Update(loopCardRequest(1))
	m = updated.(Model)

	var card *ApprovalCard
	for _, it := range m.tr.Items() {
		if it.Kind == KindApproval {
			card = it.Approval
		}
	}
	if card == nil {
		t.Fatal("no approval card in the transcript")
	}
	if card.Kind != ApprovalLoop {
		t.Fatalf("card kind = %v, want ApprovalLoop", card.Kind)
	}

	for _, tc := range []struct {
		name    string
		unicode bool
		want    []string
	}{
		{"unicode", true, loopCardWanted},
		{"ascii", false, loopCardWantedASCII},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := renderCtx{W: 80, Sty: NewStyles(NewRenderer(false), false), G: NewGlyphs(tc.unicode)}
			got := renderApproval(card, ctx)
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("loop card:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

// TestLoopCardNeverOffersSessionGrant pins OffersSessionGrant false for a loop
// card built from a message that asks for a grant and carries a grant scope,
// and shows the control: the same message with Kind "command" does offer one.
func TestLoopCardNeverOffersSessionGrant(t *testing.T) {
	cardFor := func(kind string) ApprovalCard {
		req := loopCardRequest(1)
		req.Kind = kind
		m := New(Options{})
		updated, _ := m.Update(req)
		m = updated.(Model)
		for _, it := range m.tr.Items() {
			if it.Kind == KindApproval {
				return *it.Approval
			}
		}
		t.Fatal("no approval card in the transcript")
		return ApprovalCard{}
	}

	if got := cardFor("command"); !got.OffersSessionGrant() {
		t.Fatal("control: a command card from the same message should offer a session grant")
	}
	loop := cardFor(ApprovalKindLoop)
	if loop.OffersSessionGrant() {
		t.Error("loop card offers a session grant")
	}
	if loop.GrantScope != "" {
		t.Errorf("loop card GrantScope = %q, want empty", loop.GrantScope)
	}
}

// TestLoopCardKeys presses y, a, d and n on a pending loop card through
// Update, the real key path. a does nothing and d opens nothing, and the hint
// row names no detail key; y and n resolve the card. A command card, built from
// the same message, is the control for the a key, for the d key and for the
// hint: on it, a resolves for the session, d opens a modal through the same
// Update call, and the hint names d detail.
func TestLoopCardKeys(t *testing.T) {
	press := func(m Model, r rune) Model {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		return updated.(Model)
	}
	pending := func(kind string) Model {
		req := loopCardRequest(1)
		req.Kind = kind
		m := New(Options{})
		updated, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		updated, _ = updated.(Model).Update(req)
		return updated.(Model)
	}
	outcomeOf := func(m Model) ApprovalOutcome {
		for _, it := range m.tr.Items() {
			if it.Kind == KindApproval {
				return it.Approval.Outcome
			}
		}
		t.Fatal("no approval card in the transcript")
		return Unresolved
	}

	// Control: on a command card, a resolves for the session.
	if got := outcomeOf(press(pending("command"), 'a')); got != ApprovedSession {
		t.Fatalf("control: a on a command card gave outcome %v, want ApprovedSession", got)
	}
	// Control: on a command card, d opens a modal.
	if ctl := press(pending("command"), 'd'); !ctl.overlayOpen() {
		t.Fatal("control: d on a command card opened no modal")
	}

	m := pending(ApprovalKindLoop)
	if hint := m.hintRow(m.layout()); strings.Contains(hint, "detail") {
		t.Errorf("loop card hint %q names a detail key", hint)
	}
	if hint := pending("command").hintRow(m.layout()); !strings.Contains(hint, "d detail") {
		t.Errorf("control: command card hint %q lacks d detail", hint)
	}

	after := press(m, 'a')
	if got := outcomeOf(after); got != Unresolved {
		t.Errorf("a on a loop card gave outcome %v, want Unresolved", got)
	}
	after = press(after, 'd')
	if after.overlayOpen() {
		t.Error("d on a loop card opened a modal")
	}
	if got := outcomeOf(press(m, 'y')); got != Approved {
		t.Errorf("y on a loop card gave outcome %v, want Approved", got)
	}
	if got := outcomeOf(press(m, 'n')); got != Rejected {
		t.Errorf("n on a loop card gave outcome %v, want Rejected", got)
	}
}

// TestLoopCardResolvedLineNamesTheTool draws a resolved loop card for each
// outcome the keys give. The line reads "repeated tool call <tool>" and the
// outcome, and the card never folds, since it is linked to no tool card.
func TestLoopCardResolvedLineNamesTheTool(t *testing.T) {
	ctx := renderCtx{W: 80, Sty: NewStyles(NewRenderer(false), false), G: NewGlyphs(true)}
	for _, tc := range []struct {
		outcome ApprovalOutcome
		want    string
	}{
		{Approved, "▸ repeated tool call read_file · ✓ approved"},
		{Rejected, "▸ repeated tool call read_file · ✗ rejected"},
	} {
		card := &ApprovalCard{Kind: ApprovalLoop, Title: "repeated tool call", Subject: "read_file", Outcome: tc.outcome}
		got := renderApproval(card, ctx)
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("outcome %v rendered %q, want %q", tc.outcome, got, tc.want)
		}
	}
}
