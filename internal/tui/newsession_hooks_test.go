package tui

// Tests for the end of /new with hooks (milestone 8.5, m85-d6 build B): the hook
// messages /new produced are shown after the reset (NewSessionDoneMsg.Msgs), the
// read-only notice is shown once per transcript whatever order its sources arrive
// in, and a refusal by the app quits with QuitRefused.

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/event"
)

// refusedErr is the error type the app returns when it refuses a new session: it
// implements SessionRefused, which the TUI finds through errors.As. internal/tui
// cannot import the app's own type.
type refusedErr struct{}

func (refusedErr) Error() string        { return `new session refused by hook "gate": exit status 3` }
func (refusedErr) SessionRefused() bool { return true }

// notRefusedErr has the method but answers false: not a refusal.
type notRefusedErr struct{}

func (notRefusedErr) Error() string        { return "plain failure" }
func (notRefusedErr) SessionRefused() bool { return false }

// kindsAndTexts describes the transcript as `kind:text` strings, text empty for a
// card with none, so a test asserts order and kind at once.
func kindsAndTexts(m Model) []string {
	var out []string
	for _, it := range m.tr.Items() {
		switch it.Kind {
		case KindNotice:
			out = append(out, "notice:"+it.Notice.Text)
		case KindContext:
			out = append(out, "context:"+it.Context.Summary)
		default:
			out = append(out, "other")
		}
	}
	return out
}

// bufferedMsgs is the hand-over of a /new: a notice, a context card, a notice.
func bufferedMsgs() []tea.Msg {
	return []tea.Msg{
		event.Notice{Text: "first warning"},
		event.ContextAdded{Source: "hook", Summary: "record", Bytes: 12},
		event.Notice{Text: "second warning"},
	}
}

// TestNewSessionDoneAppliesMsgs: entry point Model.Update with a NewSessionDoneMsg
// that carries Msgs. On success the old transcript is gone and holds exactly the
// buffered messages, in order, the card drawn as a card. On an ordinary error the
// old transcript is kept, with the failure notice and then the messages. On a
// refusal the messages come before the last notice and the program quits. With no
// Msgs the result is the v0.3.0 transcript.
func TestNewSessionDoneAppliesMsgs(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := readyModel(t)
		if len(m.tr.Items()) == 0 {
			t.Fatal("fixture transcript is empty: a reset would be unobservable")
		}
		m.newSessionPending = true
		m = drive(m, NewSessionDoneMsg{Msgs: bufferedMsgs()})
		got := kindsAndTexts(m)
		want := []string{"notice:first warning", "context:record", "notice:second warning"}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("transcript = %q, want exactly %q (no old item)", got, want)
		}
		if m.newSessionPending || m.busy.Active {
			t.Error("the done message left /new pending or busy")
		}
	})

	t.Run("ordinary error keeps the transcript", func(t *testing.T) {
		m := readyModel(t)
		before := len(m.tr.Items())
		m.newSessionPending = true
		next, cmd := m.Update(NewSessionDoneMsg{Err: errors.New("disk full"), Msgs: bufferedMsgs()})
		m = next.(Model)
		got := kindsAndTexts(m)
		if len(got) != before+4 {
			t.Fatalf("transcript has %d items, want the old %d plus the failure notice and the 3 messages", len(got), before)
		}
		tail := got[before:]
		want := []string{"notice:new session failed: disk full", "notice:first warning", "context:record", "notice:second warning"}
		if strings.Join(tail, "|") != strings.Join(want, "|") {
			t.Errorf("new items = %q, want %q", tail, want)
		}
		if cmd != nil {
			for _, msg := range runCmd(cmd) {
				if _, quit := msg.(tea.QuitMsg); quit {
					t.Error("an ordinary error quit the program")
				}
			}
		}
		if m.QuitReason() != "" {
			t.Errorf("QuitReason = %q after an ordinary error", m.QuitReason())
		}
	})

	t.Run("an error whose SessionRefused is false is ordinary", func(t *testing.T) {
		m := readyModel(t)
		m.newSessionPending = true
		next, cmd := m.Update(NewSessionDoneMsg{Err: notRefusedErr{}})
		m = next.(Model)
		if m.QuitReason() != "" || cmd != nil {
			t.Errorf("QuitReason = %q, cmd = %v: a false SessionRefused is not a refusal", m.QuitReason(), cmd != nil)
		}
		if got := lastNotice(t, m); got != "new session failed: plain failure" {
			t.Errorf("notice = %q", got)
		}
	})

	t.Run("refusal quits", func(t *testing.T) {
		m := readyModel(t)
		before := len(m.tr.Items())
		m.newSessionPending = true
		next, cmd := m.Update(NewSessionDoneMsg{Err: refusedErr{}, Msgs: bufferedMsgs()})
		m = next.(Model)
		got := kindsAndTexts(m)
		want := []string{"notice:first warning", "context:record", "notice:second warning", `notice:new session refused by hook "gate": exit status 3`}
		if len(got) != before+4 || strings.Join(got[before:], "|") != strings.Join(want, "|") {
			t.Errorf("transcript tail = %q, want the 3 messages, then the refusal as the last notice", got[min(before, len(got)):])
		}
		if m.QuitReason() != QuitRefused {
			t.Errorf("QuitReason = %q, want %q", m.QuitReason(), QuitRefused)
		}
		quit := false
		for _, msg := range runCmd(cmd) {
			if _, ok := msg.(tea.QuitMsg); ok {
				quit = true
			}
		}
		if !quit {
			t.Error("a refusal did not return tea.Quit")
		}
		if m.busy.Active || m.newSessionPending {
			t.Error("a refusal left the model busy or pending")
		}
	})

	t.Run("a refusal wrapped in another error is found by errors.As", func(t *testing.T) {
		m := readyModel(t)
		m.newSessionPending = true
		next, _ := m.Update(NewSessionDoneMsg{Err: errors.Join(errors.New("context"), refusedErr{})})
		if got := next.(Model).QuitReason(); got != QuitRefused {
			t.Errorf("QuitReason = %q, want %q", got, QuitRefused)
		}
	})

	t.Run("no Msgs is the v0.3.0 behaviour", func(t *testing.T) {
		m := readyModel(t)
		m.newSessionPending = true
		m = drive(m, NewSessionDoneMsg{})
		if n := len(m.tr.Items()); n != 0 {
			t.Errorf("transcript holds %d items after /new, want 0", n)
		}
	})

	t.Run("only the buffered kinds are applied", func(t *testing.T) {
		m := readyModel(t)
		m.newSessionPending = true
		next, cmd := m.Update(NewSessionDoneMsg{Msgs: []tea.Msg{tea.Quit(), NewSessionDoneMsg{}, event.Notice{Text: "kept"}}})
		m = next.(Model)
		if got := kindsAndTexts(m); len(got) != 1 || got[0] != "notice:kept" {
			t.Errorf("transcript = %q, want only the notice", got)
		}
		if cmd != nil && m.QuitReason() != "" {
			t.Errorf("a smuggled message set QuitReason %q", m.QuitReason())
		}
	})
}

// TestNewSessionDoneReshowsReadOnly: entry point Model.Update with a model whose
// ReadOnlyState reports the latch. After a successful /new the new transcript holds
// exactly one read-only notice naming the hook: from the buffer when it carries one
// (once or twice), from state when it does not, and whether an event.ReadOnly was
// delivered to the old transcript just before or to the new one just after.
func TestNewSessionDoneReshowsReadOnly(t *testing.T) {
	ro := event.ReadOnly{Active: true, Reason: "exit status 3", Source: "gate", Event: "patch_applied"}
	for _, tc := range []struct {
		name   string
		before bool
		msgs   []tea.Msg
		after  bool
	}{
		{"no event at all: from state", false, nil, false},
		{"one buffered", false, []tea.Msg{ro}, false},
		{"two buffered", false, []tea.Msg{ro, ro}, false},
		{"one before the reset", true, nil, false},
		{"one before the reset and one buffered", true, []tea.Msg{ro}, false},
		{"one after the reset", false, nil, true},
		{"one buffered and one after", false, []tea.Msg{ro}, true},
		{"before, buffered twice and after", true, []tea.Msg{ro, ro}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &readOnlyGetter{set: true}
			m := readyModel(t)
			m.ReadOnlyState = g.state
			if tc.before {
				m = drive(m, ro)
			}
			m.newSessionPending = true
			m = drive(m, NewSessionDoneMsg{Msgs: tc.msgs})
			if tc.after {
				m = drive(m, ro)
			}
			if n := noticeCount(m, "read-only"); n != 1 {
				t.Errorf("%d read-only notices in the new transcript, want 1: %q", n, kindsAndTexts(m))
			}
			if got := lastNotice(t, m); !strings.Contains(got, `"gate"`) || !strings.Contains(got, "exit status 3") {
				t.Errorf("notice %q does not name the hook and the reason", got)
			}
		})
	}

	t.Run("no latch, no notice", func(t *testing.T) {
		m := readyModel(t)
		m.ReadOnlyState = (&readOnlyGetter{}).state
		m.newSessionPending = true
		m = drive(m, NewSessionDoneMsg{})
		if n := noticeCount(m, "read-only"); n != 0 {
			t.Errorf("%d read-only notices with no latch", n)
		}
	})
}

// TestRefusedNoticesReadOnlyBranch (review 5-p W-1): entry point Model.Update with a
// refused NewSessionDoneMsg. RefusedNotices holds each warning, and the read-only
// notice once, worded for after exit, at the place of the first active ReadOnlyMsg:
// after the warning of the hook that set it and before the later ones. A second
// active message adds no second line, and an inactive one adds none at all.
func TestRefusedNoticesReadOnlyBranch(t *testing.T) {
	ro := event.ReadOnly{Active: true, Source: "gate", Event: "session_end", Reason: "exit status 3"}
	const roLine = `read-only: hook "gate" (session_end) failed: exit status 3. Patches and commands were refused from then on; read tools still worked.`
	for _, tc := range []struct {
		name string
		msgs []tea.Msg
		want []string
	}{
		{"warning, read-only, warning", []tea.Msg{event.Notice{Text: "w1"}, ro, event.Notice{Text: "w2"}}, []string{"w1", roLine, "w2"}},
		{"a second active message adds no line", []tea.Msg{event.Notice{Text: "w1"}, ro, event.Notice{Text: "w2"}, ro}, []string{"w1", roLine, "w2"}},
		{"an inactive message adds none", []tea.Msg{event.Notice{Text: "w1"}, event.ReadOnly{Active: false, Source: "gate"}}, []string{"w1"}},
		{"an inactive one does not use up the once", []tea.Msg{event.ReadOnly{Active: false}, ro}, []string{roLine}},
		{"cards are left out", []tea.Msg{event.ContextAdded{Source: "hook", Summary: "record", Bytes: 1}, ro}, []string{roLine}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := readyModel(t)
			m.newSessionPending = true
			next, _ := m.Update(NewSessionDoneMsg{Err: refusedErr{}, Msgs: tc.msgs})
			got := next.(Model).RefusedNotices()
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("RefusedNotices = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("the hook text is cleaned", func(t *testing.T) {
		dirty := event.ReadOnly{Active: true, Source: "ga\x1b[2Jte", Event: "session_end", Reason: "bad\nreason"}
		got := refusalNotices([]tea.Msg{dirty})
		if len(got) != 1 || strings.ContainsAny(got[0], "\x1b\n") {
			t.Errorf("refusalNotices = %q, want one line with no control character", got)
		}
	})
}

// TestReadOnlyNoticeWordings: the transcript's notice says the state lasts "until
// Kirsch exits"; the exit tail's, printed after Kirsch has exited, does not.
func TestReadOnlyNoticeWordings(t *testing.T) {
	live := readOnlyNoticeText("gate", "patch_applied", "exit status 3")
	if !strings.Contains(live, "until Kirsch exits") {
		t.Errorf("transcript notice = %q, want the live wording", live)
	}
	tail := readOnlyExitNoticeText("gate", "patch_applied", "exit status 3")
	if strings.Contains(tail, "until Kirsch exits") || !strings.HasPrefix(tail, `read-only: hook "gate" (patch_applied) failed: exit status 3.`) {
		t.Errorf("exit notice = %q, want the same hook, event and reason with wording true after exit", tail)
	}
}

// TestNewSessionPendingAccessor: the model says a /new's done message was never
// handled until it is.
func TestNewSessionPendingAccessor(t *testing.T) {
	m := readyModel(t)
	if m.NewSessionPending() {
		t.Fatal("NewSessionPending is true before any /new")
	}
	m.newSessionPending = true
	if !m.NewSessionPending() {
		t.Error("NewSessionPending is false with a /new in flight")
	}
	m = drive(m, NewSessionDoneMsg{})
	if m.NewSessionPending() {
		t.Error("NewSessionPending is true after the done message was handled")
	}
}

// TestNewSessionCommandTakesTheHandOver: entry point the /new keypress. The Cmd the
// confirm returns calls TakeNewSessionMsgs on its goroutine right after NewSession
// returns, and puts the result in NewSessionDoneMsg.Msgs; with no getter Msgs is nil.
func TestNewSessionCommandTakesTheHandOver(t *testing.T) {
	m := readyModel(t)
	var order []string
	m.NewSession = func(func(string) string) error { order = append(order, "new"); return nil }
	m.TakeNewSessionMsgs = func() []tea.Msg {
		order = append(order, "take")
		return []tea.Msg{event.Notice{Text: "from the app"}}
	}
	m, cmd := submitSlash(t, m, "/new")
	var done NewSessionDoneMsg
	for _, msg := range runCmd(cmd) {
		if d, ok := msg.(NewSessionDoneMsg); ok {
			done = d
		}
	}
	if strings.Join(order, ",") != "new,take" {
		t.Errorf("call order = %v, want NewSession then the take", order)
	}
	if len(done.Msgs) != 1 {
		t.Fatalf("Msgs = %v, want the one taken message", done.Msgs)
	}
	m = drive(m, done)
	if got := lastNotice(t, m); got != "from the app" {
		t.Errorf("last notice = %q", got)
	}

	// No getter: Msgs stays nil.
	plain := readyModel(t)
	plain.NewSession = func(func(string) string) error { return nil }
	_, cmd = submitSlash(t, plain, "/new")
	for _, msg := range runCmd(cmd) {
		if d, ok := msg.(NewSessionDoneMsg); ok && d.Msgs != nil {
			t.Errorf("Msgs = %v with no getter, want nil", d.Msgs)
		}
	}
}
