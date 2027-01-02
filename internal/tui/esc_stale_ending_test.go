package tui

// Tests of the fix in plan/milestones/esc-stale-ending-design.md: busy belongs to the
// turn, from sendUser to the turn's ending message, so a late ending message, a late
// tool message or a refusal cannot take over a turn the user started after Esc.
// Each test drives Update with the real message order. They use settlingModel,
// drive and keyType from commit_settling_test.go and view_smoke_test.go.

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// enter types text into the composer and presses Enter, as a user would once the
// composer accepts input (InsertString sidesteps the typing refusal while busy, so
// the test shows Enter itself is what is swallowed).
func enter(m Model, text string) Model {
	m.comp.ta.InsertString(text)
	return drive(m, keyType(tea.KeyEnter))
}

// toolCardState returns the state of the card for app tool id id.
func toolCardState(t *testing.T, m Model, id int64) CardState {
	t.Helper()
	cardID, ok := m.toolCards[id]
	if !ok {
		t.Fatalf("no card for tool %d", id)
	}
	it, _, ok := m.tr.Find(cardID)
	if !ok || it.Tool == nil {
		t.Fatalf("card for tool %d is gone", id)
	}
	return it.Tool.State
}

// TestToolResultKeepsBusyForTheTurn: a tool result does not end busy. Enter after
// it sends nothing (so the app can never queue a busy refusal during a live turn),
// Esc still cancels, and the turn's ending message ends busy.
func TestToolResultKeepsBusyForTheTurn(t *testing.T) {
	m, cancels, submits := settlingModel(t, false)
	m = drive(m, ToolCompletedMsg{ID: 7, Name: "git_commit", OK: true, Summary: "committed abc123"})
	if !m.busy.Active || m.busy.Verb != "thinking" {
		t.Fatalf("after the tool result: busy = %+v, want active and thinking", m.busy)
	}
	m = enter(m, "too early")
	if submits.Load() != 0 {
		t.Errorf("Enter after a tool result sent a prompt %d times during a live turn, want 0", submits.Load())
	}
	m = drive(m, keyType(tea.KeyEsc))
	if cancels.Load() != 1 || !m.turnEnding || !m.busy.Active {
		t.Errorf("Esc after a tool result: cancels = %d, turnEnding = %v, busy = %+v; want 1, true, active", cancels.Load(), m.turnEnding, m.busy)
	}
	m = drive(m, TurnCompleteMsg{})
	if m.busy.Active || m.turnEnding {
		t.Errorf("after TurnCompleteMsg: busy = %+v, turnEnding = %v, want idle", m.busy, m.turnEnding)
	}
}

// TestEscHoldsBusyUntilTheEndingMessage: Esc with no commit settling cancels once,
// keeps busy with the label "cancelling", marks the running card cancelled and
// swallows Enter until the ending message, which clears the hold without calling
// Cancel again.
func TestEscHoldsBusyUntilTheEndingMessage(t *testing.T) {
	m, cancels, submits := settlingModel(t, false)
	m = drive(m, keyType(tea.KeyEsc))
	if cancels.Load() != 1 {
		t.Errorf("Cancel calls after Esc = %d, want 1", cancels.Load())
	}
	if !m.busy.Active || m.busy.Verb != "cancelling" || !m.turnEnding {
		t.Fatalf("after Esc: busy = %+v, turnEnding = %v; want busy cancelling", m.busy, m.turnEnding)
	}
	if got := commitCardState(t, m); got != StateCancelled {
		t.Errorf("card = %v after Esc, want cancelled at once", got)
	}
	m = enter(m, "p2")
	if submits.Load() != 0 {
		t.Errorf("Enter during the hold sent a prompt %d times, want 0", submits.Load())
	}
	m = drive(m, TurnCancelledMsg{})
	if m.busy.Active || m.turnEnding || cancels.Load() != 1 {
		t.Errorf("after the ending: busy = %+v, turnEnding = %v, cancels = %d; want idle, false, 1", m.busy, m.turnEnding, cancels.Load())
	}
}

// TestStaleEndingAfterEscCannotEndTheNextTurn is the real order: Esc, Enter, the
// stale ending, Enter, turn 2's tool start, a late turn-1 tool result. The ending
// message of turn 1 must arrive before any prompt is sent, turn 2 must then run
// with its card running and busy on, and the late result must not touch either.
// Each subtest uses a different ending message.
func TestStaleEndingAfterEscCannotEndTheNextTurn(t *testing.T) {
	endings := []struct {
		name string
		msg  tea.Msg
	}{
		{"cancelled", TurnCancelledMsg{}},
		{"complete", TurnCompleteMsg{}},
		{"error", TurnErrorMsg{Kind: "provider", Message: "boom"}},
	}
	for _, e := range endings {
		t.Run(e.name, func(t *testing.T) {
			m, _, submits := settlingModel(t, false)
			m = drive(m, keyType(tea.KeyEsc))
			m = enter(m, "p2")
			if submits.Load() != 0 {
				t.Fatalf("Enter after Esc, before the ending: Submit called %d times, want 0", submits.Load())
			}
			m = drive(m, e.msg)
			if m.busy.Active || m.turnEnding {
				t.Fatalf("after the ending: busy = %+v, turnEnding = %v, want idle", m.busy, m.turnEnding)
			}
			if e.name == "error" {
				// The ending's error card belongs to turn 1: it is in the
				// transcript before any user block of turn 2.
				errAt, userAt := -1, -1
				for i, it := range m.tr.Items() {
					if it.Kind == KindError && errAt < 0 {
						errAt = i
					}
					if it.Kind == KindUser {
						userAt = i
					}
				}
				if errAt < 0 || (userAt >= 0 && userAt < errAt) {
					t.Errorf("error card at %d, user block at %d: want the error card first", errAt, userAt)
				}
			}
			m = enter(m, "p2")
			if submits.Load() != 1 {
				t.Fatalf("Enter after the ending: Submit called %d times, want exactly 1", submits.Load())
			}
			m = drive(m, ToolStartedMsg{ID: 9, Name: "read_file", Target: "b.go"})
			if !m.busy.Active {
				t.Fatalf("turn 2 did not become busy: %+v", m.busy)
			}
			// Turn 1's tool finishes after its turn ended.
			m = drive(m, ToolCompletedMsg{ID: 7, Name: "git_commit", ErrorKind: "cancelled", ErrorMsg: "cancelled"})
			if !m.busy.Active || m.busy.Verb != "read_file" {
				t.Errorf("after the late tool result: busy = %+v, want turn 2's busy and verb read_file kept", m.busy)
			}
			if got := toolCardState(t, m, 9); got != StateRunning {
				t.Errorf("turn 2's card = %v after the late result, want running", got)
			}
		})
	}
}

// TestLateFlushErrorDoesNotClearTheNextTurn: a flush ErrorMsg that reaches a live
// turn adds its card and leaves busy alone.
func TestLateFlushErrorDoesNotClearTheNextTurn(t *testing.T) {
	m, _, _ := settlingModel(t, false)
	m = drive(m, ErrorMsg{Kind: "session_store", Message: "Failed to flush session log"})
	if !m.busy.Active {
		t.Errorf("the flush ErrorMsg cleared busy during a live turn")
	}
	cards := 0
	for _, it := range m.tr.Items() {
		if it.Kind == KindError {
			cards++
		}
	}
	if cards != 1 {
		t.Errorf("%d error cards, want 1", cards)
	}
}

// TestLateToolStartAfterTheEndingLeavesBusyIdle: Invoke's fallback can send a
// ToolStartedMsg from a goroutine the agent does not wait for, after the turn's
// ending. It adds its card but must not make the model busy: nothing would clear
// it. The composer stays usable.
func TestLateToolStartAfterTheEndingLeavesBusyIdle(t *testing.T) {
	m, _, submits := settlingModel(t, false)
	m = drive(m, keyType(tea.KeyEsc))
	m = drive(m, TurnCancelledMsg{})
	m = drive(m, ToolStartedMsg{ID: 12, Name: "run_command", Target: "make"})
	if m.busy.Active {
		t.Fatalf("a late ToolStartedMsg made the idle model busy: %+v", m.busy)
	}
	m = enter(m, "next")
	if submits.Load() != 1 {
		t.Errorf("the composer was not usable: Submit called %d times, want 1", submits.Load())
	}
}

// TestLateToolResultDoesNotRelabelTheNextTurn: a result for a card Esc already
// settled leaves turn 2's verb alone, while a result for a running card relabels
// busy as thinking.
func TestLateToolResultDoesNotRelabelTheNextTurn(t *testing.T) {
	m, _, _ := settlingModel(t, false)
	m = drive(m, keyType(tea.KeyEsc), TurnCancelledMsg{})
	m = enter(m, "p2")
	m = drive(m, ToolStartedMsg{ID: 9, Name: "read_file"})
	m = drive(m, ToolCompletedMsg{ID: 7, Name: "git_commit", ErrorKind: "cancelled"})
	if m.busy.Verb != "read_file" {
		t.Errorf("verb = %q after a late result for a settled card, want read_file", m.busy.Verb)
	}
	m = drive(m, ToolCompletedMsg{ID: 9, Name: "read_file", OK: true})
	if !m.busy.Active || m.busy.Verb != "thinking" {
		t.Errorf("busy = %+v after turn 2's own result, want thinking", m.busy)
	}
}

// TestSecondEscWhileEndingKeepsBusy: a second Esc calls Cancel again, shows
// nothing new and keeps the label.
func TestSecondEscWhileEndingKeepsBusy(t *testing.T) {
	m, cancels, _ := settlingModel(t, false)
	m = drive(m, keyType(tea.KeyEsc), keyType(tea.KeyEsc))
	if cancels.Load() != 2 || !m.busy.Active || m.busy.Verb != "cancelling" || !m.turnEnding {
		t.Errorf("after two Esc: cancels = %d, busy = %+v, turnEnding = %v", cancels.Load(), m.busy, m.turnEnding)
	}
}

// TestHeldBusyIgnoresStaleToolStart: during the hold, late turn messages change
// cards, not the label.
func TestHeldBusyIgnoresStaleToolStart(t *testing.T) {
	m, _, _ := settlingModel(t, false)
	m = drive(m, keyType(tea.KeyEsc))
	m = drive(m, ToolStartedMsg{ID: 9, Name: "read_file"}, AssistantTextDeltaMsg{BlockID: 3, Delta: "x"})
	if !m.busy.Active || m.busy.Verb != "cancelling" || !m.turnEnding {
		t.Errorf("during the hold: busy = %+v, turnEnding = %v, want the cancelling label kept", m.busy, m.turnEnding)
	}
}

// TestEscHoldIsClearedByNewSession: resetForNewSession drops the hold with busy.
func TestEscHoldIsClearedByNewSession(t *testing.T) {
	m, _, _ := settlingModel(t, false)
	m = drive(m, keyType(tea.KeyEsc))
	m.resetForNewSession()
	if m.turnEnding || m.busy.Active {
		t.Errorf("after resetForNewSession: turnEnding = %v, busy = %+v, want both clear", m.turnEnding, m.busy)
	}
}

// TestDoubleCtrlCQuitsWhileHeld: the escape from a hold whose ending never comes.
func TestDoubleCtrlCQuitsWhileHeld(t *testing.T) {
	m, _, _ := settlingModel(t, false)
	m = drive(m, keyType(tea.KeyCtrlC))
	if !m.turnEnding {
		t.Fatalf("the first Ctrl+C did not start the hold")
	}
	next, cmd := m.Update(keyType(tea.KeyCtrlC))
	if cmd == nil || next.(Model).QuitReason() != QuitCancel {
		t.Errorf("the second Ctrl+C did not quit (cmd nil: %v, reason %q)", cmd == nil, next.(Model).QuitReason())
	}
}

// TestEscCancelsAfterAToolResult: in the pause between a tool result and the
// model's next message the turn is still live, so Esc cancels it (it used to only
// reset the composer).
func TestEscCancelsAfterAToolResult(t *testing.T) {
	m, cancels, _ := settlingModel(t, false)
	m = drive(m, ToolCompletedMsg{ID: 7, Name: "git_commit", OK: true})
	_ = drive(m, keyType(tea.KeyEsc))
	if cancels.Load() != 1 {
		t.Errorf("Cancel calls = %d after Esc in the pause after a tool result, want 1", cancels.Load())
	}
}
