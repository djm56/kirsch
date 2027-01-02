package tui

// Tests of the cancel of a turn whose git_commit call is still settling (m8-d9 step
// 4d-fp, review 5d-f W1): Esc keeps the TUI busy, with a notice, until the turn's
// ending message, and an ending message never cancels a turn.

import (
	"strings"
	"sync/atomic"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// settlingModel is a sized, busy model with a running git_commit card (app id 7),
// wired with Cancel, Submit and CommitSettling counters. settling is what
// CommitSettling reports.
func settlingModel(t *testing.T, settling bool) (m Model, cancels, submits *atomic.Int32) {
	t.Helper()
	m = sizedModel(t, 80, 24, false)
	cancels, submits = &atomic.Int32{}, &atomic.Int32{}
	m.Cancel = func() { cancels.Add(1) }
	m.Submit = func(string) { submits.Add(1) }
	m.CommitSettling = func() bool { return settling }
	// A turn in flight: sendUser made the model busy before the tool started. A tool
	// start only relabels busy (busy belongs to the turn), so the fixture sets it.
	m.busy = Busy{Active: true, Verb: "thinking"}
	m = drive(m, ToolStartedMsg{ID: 7, Name: "git_commit", Target: "change a"})
	if !m.busy.Active {
		t.Fatal("setup: the tool start did not make the model busy")
	}
	return m, cancels, submits
}

// settlingNotices counts the commitSettlingNotice cards in m's transcript.
func settlingNotices(m Model) int {
	n := 0
	for _, it := range m.tr.Items() {
		if it.Kind == KindNotice && it.Notice != nil && strings.HasPrefix(it.Notice.Text, "cancelling: waiting for git_commit") {
			n++
		}
	}
	return n
}

// commitCardState returns the state of the git_commit card.
func commitCardState(t *testing.T, m Model) CardState {
	t.Helper()
	it, _, ok := m.tr.Find(m.toolCards[7])
	if !ok || it.Tool == nil {
		t.Fatal("the git_commit card is gone")
	}
	return it.Tool.State
}

// TestEscWhileCommitSettlesStaysBusyUntilTheTurnEnds: entry points Update with Esc,
// ToolCompletedMsg, Enter and TurnCancelledMsg. With CommitSettling true, Esc cancels
// once, keeps busy ("finishing git commit"), shows the notice and leaves the commit
// card running; the commit's own ToolCompletedMsg does not clear busy, so Enter sends
// nothing; the turn's TurnCancelledMsg clears busy and does not call Cancel. Control:
// with CommitSettling false, Esc also holds busy (label "cancelling") until the
// ending message, and marks the card cancelled at once.
func TestEscWhileCommitSettlesStaysBusyUntilTheTurnEnds(t *testing.T) {
	m, cancels, submits := settlingModel(t, true)
	m = drive(m, keyType(tea.KeyEsc))
	if cancels.Load() != 1 {
		t.Errorf("Cancel calls after Esc = %d, want 1", cancels.Load())
	}
	if !m.busy.Active || m.busy.Verb != "finishing git commit" || !m.turnEnding {
		t.Fatalf("after Esc: busy = %+v, turnEnding = %v; want busy finishing git commit", m.busy, m.turnEnding)
	}
	if got := lastNotice(t, m); got != commitSettlingNotice {
		t.Errorf("notice = %q, want %q", got, commitSettlingNotice)
	}
	if got := commitCardState(t, m); got != StateRunning {
		t.Errorf("git_commit card = %v after Esc, want still running", got)
	}

	// A second Esc says nothing new and stays busy.
	notices := settlingNotices(m)
	m = drive(m, keyType(tea.KeyEsc))
	if !m.busy.Active || !m.turnEnding || settlingNotices(m) != notices {
		t.Errorf("a second Esc: busy = %+v, turnEnding = %v, notices %d then %d", m.busy, m.turnEnding, notices, settlingNotices(m))
	}

	// The commit settles; its card shows the outcome, and busy is held.
	m = drive(m, ToolCompletedMsg{ID: 7, Name: "git_commit", OK: true, Summary: "committed abc123"})
	if !m.busy.Active || !m.turnEnding {
		t.Fatalf("the commit's ToolCompletedMsg cleared busy: busy = %+v, turnEnding = %v", m.busy, m.turnEnding)
	}
	m.comp.ta.InsertString("next prompt")
	m = drive(m, keyType(tea.KeyEnter))
	if submits.Load() != 0 {
		t.Errorf("Enter sent a prompt while the cancelled turn was ending (%d calls)", submits.Load())
	}

	cancelsBefore := cancels.Load()
	m = drive(m, TurnCancelledMsg{})
	if m.busy.Active || m.turnEnding {
		t.Errorf("after TurnCancelledMsg: busy = %+v, turnEnding = %v; want idle", m.busy, m.turnEnding)
	}
	if cancels.Load() != cancelsBefore {
		t.Errorf("TurnCancelledMsg called Cancel %d times, want none", cancels.Load()-cancelsBefore)
	}

	// Control: no commit settling. Esc still holds busy until the ending message
	// (label "cancelling", no commit notice), and the card is cancelled at once.
	c, _, _ := settlingModel(t, false)
	c = drive(c, keyType(tea.KeyEsc))
	if !c.busy.Active || c.busy.Verb != "cancelling" || !c.turnEnding {
		t.Errorf("control: busy = %+v, turnEnding = %v after Esc with no commit settling, want busy cancelling", c.busy, c.turnEnding)
	}
	if settlingNotices(c) != 0 {
		t.Errorf("control: the commit notice was shown with no commit settling")
	}
	c = drive(c, TurnCancelledMsg{})
	if c.busy.Active || c.turnEnding {
		t.Errorf("control: busy = %+v, turnEnding = %v after the ending message, want idle", c.busy, c.turnEnding)
	}
	if got := commitCardState(t, c); got != StateCancelled {
		t.Errorf("control: card = %v after Esc, want cancelled", got)
	}
}

// TestStaleTurnCancelledDoesNotCancel: entry point Update with TurnCancelledMsg. An
// ending message that arrives while a later turn runs (busy, nothing cancelled) does
// not call Cancel, so it cannot cut that turn off. Control: Esc in the same state
// does call it.
func TestStaleTurnCancelledDoesNotCancel(t *testing.T) {
	m, cancels, _ := settlingModel(t, false)
	_ = drive(m, TurnCancelledMsg{})
	if cancels.Load() != 0 {
		t.Errorf("a TurnCancelledMsg called Cancel %d times, want none", cancels.Load())
	}
	c, ccancels, _ := settlingModel(t, false)
	_ = drive(c, keyType(tea.KeyEsc))
	if ccancels.Load() != 1 {
		t.Errorf("control: Esc called Cancel %d times, want 1", ccancels.Load())
	}
}
