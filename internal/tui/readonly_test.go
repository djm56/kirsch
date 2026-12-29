package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/event"
)

// readOnlyGetter is a Model.ReadOnlyState that reports the latch as set or not, as
// the App's latch does: the getter is the source of truth, not any message.
type readOnlyGetter struct{ set bool }

func (g *readOnlyGetter) state() (hook, ev, reason string, ok bool) {
	return "gate", "patch_applied", "exit status 3", g.set
}

// noticeCount returns how many notices of the transcript contain text.
func noticeCount(m Model, text string) int {
	n := 0
	for _, it := range m.tr.Items() {
		if it.Kind == KindNotice && strings.Contains(it.Notice.Text, text) {
			n++
		}
	}
	return n
}

// TestReadOnlySegmentFromAppState: entry point Model.statusRow with Model.ReadOnlyState
// set. The row carries a read-only segment as soon as the getter reports the latch,
// with no event.ReadOnly sent (the state comes from the App, not from a message), it
// stays through resetForNewSession (a /new does not clear the latch), and it is
// absent while the getter reports none or is nil.
func TestReadOnlySegmentFromAppState(t *testing.T) {
	lay := Layout{TermW: 120, ContentW: 116, Pad: 2}
	g := &readOnlyGetter{}
	m := drive(New(Options{Version: fixtureVersion, Caps: Caps{Unicode: true}, Status: Status{Endpoint: "anthropic", Model: "m"}}),
		tea.WindowSizeMsg{Width: 120, Height: 24})
	if strings.Contains(m.statusRow(lay), "read-only") {
		t.Fatalf("control: the row shows read-only with no getter: %q", m.statusRow(lay))
	}
	m.ReadOnlyState = g.state
	if strings.Contains(m.statusRow(lay), "read-only") {
		t.Errorf("the row shows read-only while the getter reports none: %q", m.statusRow(lay))
	}

	g.set = true
	if row := m.statusRow(lay); !strings.Contains(row, "read-only") {
		t.Errorf("the row lacks the read-only segment with the latch set: %q", row)
	}
	if !strings.Contains(stripSGR(m.View()), "read-only") {
		t.Error("the frame lacks the read-only segment")
	}

	m.resetForNewSession()
	if row := m.statusRow(lay); !strings.Contains(row, "read-only") {
		t.Errorf("the segment went away on a new session: %q", row)
	}
}

// TestReadOnlyEventAddsOneNoticePerTranscript: entry point Model.Update with an
// event.ReadOnly. The first appends one notice naming the hook, the event and the
// reason; a repeat adds none; an inactive one adds none; and after
// resetForNewSession the next one adds a notice to the new transcript.
func TestReadOnlyEventAddsOneNoticePerTranscript(t *testing.T) {
	m := drive(New(Options{Version: fixtureVersion, Caps: Caps{Unicode: true}}), tea.WindowSizeMsg{Width: 120, Height: 24})
	ro := event.ReadOnly{Active: true, Reason: "exit status 3", Source: "gate", Event: "patch_applied"}

	m = drive(m, event.ReadOnly{Active: false, Source: "gate", Event: "patch_applied"})
	if n := noticeCount(m, "read-only"); n != 0 {
		t.Fatalf("an inactive event.ReadOnly added %d notices", n)
	}
	m = drive(m, ro)
	got := lastNotice(t, m)
	for _, want := range []string{"read-only", `"gate"`, "patch_applied", "exit status 3"} {
		if !strings.Contains(got, want) {
			t.Errorf("notice %q does not say %q", got, want)
		}
	}
	m = drive(m, ro)
	if n := noticeCount(m, "read-only"); n != 1 {
		t.Errorf("%d notices after a repeat, want 1", n)
	}

	m.resetForNewSession()
	m = drive(m, ro)
	if n := noticeCount(m, "read-only"); n != 1 {
		t.Errorf("%d notices in the new transcript, want 1 (the flag is per transcript)", n)
	}
}

// TestHooksViewShowsReadOnlyLine: entry point /hooks with Model.ReadOnlyState set.
// The view carries one read-only line naming the hook, its event and the reason
// after the hook rows, and has none while the latch is not set (D9).
func TestHooksViewShowsReadOnlyLine(t *testing.T) {
	g := &readOnlyGetter{}
	m, _ := hooksModel(t, sampleHooks)
	m.ReadOnlyState = g.state

	m = typeCmd(m, "/hooks")
	if strings.Contains(strings.Join(m.modal.Lines, "\n"), "read-only") {
		t.Errorf("the view shows read-only with no latch: %q", m.modal.Lines)
	}
	m = drive(m, keyType(tea.KeyEsc))

	g.set = true
	m = typeCmd(m, "/hooks")
	want := `read-only: hook "gate" (patch_applied) failed: exit status 3`
	n := 0
	for _, l := range m.modal.Lines {
		if l == want {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the view has %d lines equal to %q:\n%q", n, want, m.modal.Lines)
	}
}
