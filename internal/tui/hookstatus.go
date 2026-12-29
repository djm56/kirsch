package tui

// The TUI's side of the hook events m85-d4 sends (milestone 8.5, D3, D6, D12): why
// the program quit, so cmd/kirsch can give the session_end hooks the right reason,
// and the status segment that names a running hook and the time it has left.
//
// And what m85-d6 adds: the event.ReadOnly arm (one notice per transcript) and the
// read-only status segment, computed from App state on every render (D7).
//
// What is not here: the `refused` quit reason (m85-d6 build B). The
// event.ContextAdded arm and /hooks are in hooksview.go (m85-d5).
//
// With no hook configured the app sends no event.Activity or event.ReadOnly and
// Model.ReadOnlyState is nil, so none of this runs and the screen is the one it was
// before hooks existed.

import (
	"fmt"
	"math"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/event"
)

// The reasons Model.QuitReason reports. They are the session_end reasons a quit
// that the TUI itself chose maps to; cmd/kirsch decides the others (signal,
// interrupt, error) from how p.Run ended. M85-d6 adds `refused`.
const (
	// QuitExit is /quit and /exit.
	QuitExit = "exit"
	// QuitCancel is the double Ctrl+C force quit.
	QuitCancel = "cancel"
)

// QuitReason returns why the TUI asked the program to quit: QuitExit or QuitCancel,
// or "" when it did not. An empty reason on a model that p.Run returned normally
// means something outside the TUI ended the program (a SIGTERM, which Bubble Tea
// turns into a QuitMsg). Read it from the model p.Run returns.
func (m Model) QuitReason() string { return m.quitReason }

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
	b.WriteString(". Patches and commands are refused until Kirsch exits; read tools still work.")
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
