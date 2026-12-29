package tui

// The TUI's side of the hook events m85-d4 sends (milestone 8.5, D3, D6, D12): why
// the program quit, so cmd/kirsch can give the session_end hooks the right reason,
// and the status segment that names a running hook and the time it has left.
//
// And what m85-d6 adds: the event.ReadOnly arm (one notice per transcript) and the
// read-only status segment, computed from App state on every render (D7).
//
// And the end of /new (build B): the `refused` quit reason, and the
// NewSessionDoneMsg handler, which shows the hook messages /new produced after the
// reset and quits when the app refused the new session. The event.ContextAdded arm
// and /hooks are in hooksview.go (m85-d5).
//
// With no hook configured the app sends no event.Activity or event.ReadOnly and
// Model.ReadOnlyState is nil, so none of this runs and the screen is the one it was
// before hooks existed.

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/event"
)

// The reasons Model.QuitReason reports. The first two are the session_end reasons a
// quit that the TUI itself chose maps to; cmd/kirsch decides the others (signal,
// interrupt, error) from how p.Run ended. QuitRefused is not a session_end reason:
// no session_end runs for a refused session.
const (
	// QuitExit is /quit and /exit.
	QuitExit = "exit"
	// QuitCancel is the double Ctrl+C force quit.
	QuitCancel = "cancel"
	// QuitRefused is the quit after /new when the app refused the new session
	// because a `block` session_start hook failed (D7). cmd/kirsch does not depend
	// on it: it reads the app's own latch.
	QuitRefused = "refused"
)

// QuitReason returns why the TUI asked the program to quit: QuitExit, QuitCancel or
// QuitRefused, or "" when it did not. An empty reason on a model that p.Run
// returned normally means something outside the TUI ended the program (a SIGTERM,
// which Bubble Tea turns into a QuitMsg). Read it from the model p.Run returns.
func (m Model) QuitReason() string { return m.quitReason }

// RefusedNotices returns the one-line notices a refused /new produced (the old
// session's session_end warnings, the read-only notice, earlier session_start
// warnings), cleaned as single lines and in the order produced, or nil when the
// session was not refused. The program quits the moment the refusal arrives, so the
// transcript they were written to is torn down unseen; cmd/kirsch prints these on
// stderr after teardown. Read it from the model p.Run returns. The refusal's own
// error text is not included: main prints that.
func (m Model) RefusedNotices() []string { return m.refusedNotices }

// refusalNotices picks the lines of a refused /new's hand-over that the user must
// still see after teardown: each NoticeMsg's text and, once, the read-only notice a
// ReadOnlyMsg would have shown, worded for after exit (readOnlyExitNoticeText), at
// the place of the first active ReadOnlyMsg among the others, so it follows the
// warning of the hook that set it. They are cleaned the way the transcript cleans
// them. Cards (ContextAddedMsg) carry no warning and are left out.
func refusalNotices(msgs []tea.Msg) []string {
	var out []string
	readOnly := false
	for _, sub := range msgs {
		switch s := sub.(type) {
		case NoticeMsg:
			out = append(out, SanitizeSingleLine(s.Text))
		case ReadOnlyMsg:
			if s.Active && !readOnly {
				readOnly = true
				out = append(out, readOnlyExitNoticeText(s.Source, s.Event, s.Reason))
			}
		}
	}
	return out
}

// NewSessionPending reports whether a /new was still waiting for its
// NewSessionDoneMsg when this model was returned: the message never reached the
// handler, because the program stopped first. The hook lines that /new produced then
// went to a hand-over nobody applied, and cmd/kirsch prints them on the exit tail.
// Read it from the model p.Run returns.
func (m Model) NewSessionPending() bool { return m.newSessionPending }

// quitWith records reason and returns the model with tea.Quit. The reason is set
// on the model the caller returns, which is the one p.Run hands back.
func (m Model) quitWith(reason string) (tea.Model, tea.Cmd) {
	m.quitReason = reason
	return m, tea.Quit
}

// ActivityMsg is an event.Activity: something the app is doing is running, or has
// stopped. The TUI renders only Kind "hook", as a status segment; any other Kind is
// ignored, so a frontend event it does not know changes nothing.
type ActivityMsg = event.Activity

// hookActivity is the hook the status bar is showing, with the clock the TUI started
// when its event arrived (D6: the TUI shows the limit minus the clock).
type hookActivity struct {
	// label is the Label the app sent, kept to match the event that ends it.
	label string
	// name is the hook's name, the label without its "(limit ...)" suffix.
	name string
	// limit is the hook's timeout; zero when the label carried none that parses, and
	// the segment then shows the name alone.
	limit time.Duration
	// started is when the event arrived, by the model's clock.
	started time.Time
}

// hookLimitMarker is what the app puts between a hook's name and its limit in the
// Label: `gate (limit 60s)`.
const hookLimitMarker = " (limit "

// parseHookLabel splits an activity Label of the form `name (limit 60s)` into the
// name and the limit. A label with no limit, or one that does not parse, returns
// the whole label as the name and a zero limit.
func parseHookLabel(label string) (name string, limit time.Duration) {
	i := strings.LastIndex(label, hookLimitMarker)
	if i < 0 || !strings.HasSuffix(label, ")") {
		return label, 0
	}
	d, err := time.ParseDuration(label[i+len(hookLimitMarker) : len(label)-1])
	if err != nil || d <= 0 {
		return label, 0
	}
	return label[:i], d
}

// applyActivity handles an event.Activity. A hook starting sets the segment and
// starts its clock; the same hook finishing clears it. An end whose label is not
// the one showing is stale (a later hook has already started) and changes nothing.
// Activity of another Kind is ignored.
func (m Model) applyActivity(a ActivityMsg) (tea.Model, tea.Cmd) {
	if a.Kind != "hook" {
		return m, nil
	}
	if a.Active {
		name, limit := parseHookLabel(a.Label)
		m.hookAct = &hookActivity{label: a.Label, name: name, limit: limit, started: m.now()}
	} else if m.hookAct != nil && m.hookAct.label == a.Label {
		m.hookAct = nil
	}
	m.relayout(m.layout())
	return m, nil
}

// ReadOnlyMsg is an event.ReadOnly: the app put the process in read-only state, or
// took it out. The TUI shows a notice when it is entered, once per transcript. The
// status segment does not come from this message but from Model.ReadOnlyState, so
// it shows whatever happens to the message.
type ReadOnlyMsg = event.ReadOnly

// readOnlySegment is the status segment of the read-only state: "read-only" while
// Model.ReadOnlyState reports the latch, else "". It reads the getter on every call,
// so a /new that cleared the transcript, a message the outbox dropped or an event
// that arrived in any order cannot hide it. It is a persistent condition like
// "offline": on every rung of the status bar.
func (m Model) readOnlySegment() string {
	if m.ReadOnlyState == nil {
		return ""
	}
	if _, _, _, ok := m.ReadOnlyState(); !ok {
		return ""
	}
	return "read-only"
}

// readOnlyNoticeText words the read-only notice: the hook, its event and the
// reason, then what is refused. Source, event and reason come from config and from
// a hook, so each is cleaned as a single line. Any of them may be empty (an event
// from a sender that said only why), and the text then leaves that part out.
func readOnlyNoticeText(source, ev, reason string) string {
	return readOnlyLine(source, ev, reason, ". Patches and commands are refused until Kirsch exits; read tools still work.")
}

// readOnlyExitNoticeText is the read-only notice as the exit tail prints it, after
// Kirsch has exited: the same hook, event and reason, cleaned the same way, with a
// closing sentence that is true once the process is gone ("refused until Kirsch
// exits" is not).
func readOnlyExitNoticeText(source, ev, reason string) string {
	return readOnlyLine(source, ev, reason, ". Patches and commands were refused from then on; read tools still worked.")
}

// ReadOnlyExitNotice is readOnlyExitNoticeText for cmd/kirsch, whose exit tail prints
// the read-only notice of a /new that a quit stopped before the TUI handled it. The
// text is cleaned as a single line, so it is safe to print on a terminal.
func ReadOnlyExitNotice(source, ev, reason string) string {
	return readOnlyExitNoticeText(source, ev, reason)
}

// readOnlyLine builds a read-only notice: the hook, its event and the reason, each
// cleaned as a single line, then closing as given (it starts with the full stop).
func readOnlyLine(source, ev, reason, closing string) string {
	var b strings.Builder
	b.WriteString("read-only: ")
	if source != "" {
		fmt.Fprintf(&b, "hook %q", SanitizeSingleLine(source))
		if ev != "" {
			fmt.Fprintf(&b, " (%s)", SanitizeSingleLine(ev))
		}
		b.WriteString(" failed")
		if reason != "" {
			b.WriteString(": " + SanitizeSingleLine(reason))
		}
	} else {
		b.WriteString(SanitizeSingleLine(reason))
	}
	b.WriteString(closing)
	return b.String()
}

// applyReadOnly handles an event.ReadOnly. Entering the state appends one notice to
// the transcript, unless this transcript already has one (readOnlyNoticeShown); the
// flag is cleared by resetForNewSession, so each transcript gets exactly one.
// Leaving the state (Active false) changes nothing here: the segment follows
// Model.ReadOnlyState, and the app never leaves read-only state in this milestone.
func (m Model) applyReadOnly(r ReadOnlyMsg) (tea.Model, tea.Cmd) {
	if !r.Active || m.readOnlyNoticeShown {
		return m, nil
	}
	m.notice(readOnlyNoticeText(r.Source, r.Event, r.Reason))
	m.readOnlyNoticeShown = true
	m.relayout(m.layout())
	return m, nil
}

// sessionRefusal is what the app's refusal error implements. internal/tui cannot
// import internal/app, so the handler finds the error with errors.As against this
// interface and not against the app's sentinel (D7).
type sessionRefusal interface{ SessionRefused() bool }

// applyNewSessionDone handles the end of /new (D3, D7). In every branch busy and
// the pending flag are cleared first, and the hook messages /new produced
// (msg.Msgs) are applied through the same case arms as when they come from the
// app's outbox, in the order produced, so a card stays a card and the read-only
// notice still appears once per transcript.
//
//   - The app refused the new session (the error implements SessionRefused): a
//     session exists and the app has refused it, so the process must end. Msgs are
//     applied, their notice lines are kept for the exit tail (RefusedNotices: the
//     screen goes at once), then the error text is the last notice, then the program
//     quits with QuitRefused. busy is not left set and the user is not given a prompt to type
//     into: the app would refuse it anyway.
//   - Any other error: no new session was started, so the transcript and counters
//     still describe the live one and are kept; the failure notice, then Msgs.
//   - Success: reset, then Msgs, then the read-only notice from state if none of
//     them showed one (D7, Read-only visible from state).
func (m Model) applyNewSessionDone(msg NewSessionDoneMsg) (tea.Model, tea.Cmd) {
	m.newSessionPending = false
	m.busy = Busy{}
	var refusal sessionRefusal
	switch {
	case msg.Err != nil && errors.As(msg.Err, &refusal) && refusal.SessionRefused():
		m = m.applyNewSessionMsgs(msg.Msgs)
		m.refusedNotices = refusalNotices(msg.Msgs)
		m.notice(SanitizeSingleLine(msg.Err.Error()))
		m.relayout(m.layout())
		return m.quitWith(QuitRefused)
	case msg.Err != nil:
		m.notice("new session failed: " + SanitizeSingleLine(msg.Err.Error()))
		m = m.applyNewSessionMsgs(msg.Msgs)
	default:
		m.resetForNewSession()
		m = m.applyNewSessionMsgs(msg.Msgs)
		// The app's latch, not a message, is what the user must see: when no buffered
		// message showed the notice (a message the app never sent, or one that landed in
		// the old transcript before the reset), show it from state.
		if !m.readOnlyNoticeShown && m.ReadOnlyState != nil {
			if hook, ev, reason, ok := m.ReadOnlyState(); ok {
				m.notice(readOnlyNoticeText(hook, ev, reason))
				m.readOnlyNoticeShown = true
			}
		}
	}
	m.relayout(m.layout())
	return m, nil
}

// applyNewSessionMsgs passes each hook message /new produced through update, in
// order. Only the three kinds the host buffers are applied: a notice, the
// context-added card and the read-only event. Anything else is dropped, so a
// hand-over cannot carry a message that does something else (a quit, a second
// NewSessionDoneMsg) into the handler.
func (m Model) applyNewSessionMsgs(msgs []tea.Msg) Model {
	for _, sub := range msgs {
		switch sub.(type) {
		case NoticeMsg, ContextAddedMsg, ReadOnlyMsg:
		default:
			continue
		}
		if next, _ := m.update(sub); next != nil {
			if nm, ok := next.(Model); ok {
				m = nm
			}
		}
	}
	return m
}

// hookStatus returns the status segment for the running hook, or "" when none is
// showing: `hook "gate": 41s left`, the limit minus the time since its event
// arrived, in whole seconds rounded up and never below zero. With no limit it is
// `hook "gate"`. The name is cleaned as a single line, since it comes from config.
// The status bar redraws on the spinner's tick, so the count moves without a clock
// of its own.
func (m Model) hookStatus() string {
	h := m.hookAct
	if h == nil {
		return ""
	}
	name := SanitizeSingleLine(h.name)
	if h.limit <= 0 {
		return fmt.Sprintf(`hook "%s"`, name)
	}
	left := h.limit - m.now().Sub(h.started)
	secs := int(math.Ceil(left.Seconds()))
	if secs < 0 {
		secs = 0
	}
	return fmt.Sprintf(`hook "%s": %ds left`, name, secs)
}
