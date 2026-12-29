package tui

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/event"
)

// TestQuitReasonFromQuitPaths: entry points Model.runSlash and Model.Update. /quit
// and /exit record `exit`, the double Ctrl+C records `cancel`, and a model that has
// not quit reports no reason. The reason is on the model the update returns, which
// is the one p.Run hands back, and the update still returns the quit command.
func TestQuitReasonFromQuitPaths(t *testing.T) {
	fresh := New(Options{Caps: Caps{Unicode: true}})
	if got := fresh.QuitReason(); got != "" {
		t.Fatalf("a model that has not quit has reason %q", got)
	}

	for _, cmd := range []string{"quit", "exit"} {
		t.Run("/"+cmd, func(t *testing.T) {
			m := drive(fresh, tea.WindowSizeMsg{Width: 80, Height: 24})
			next, teaCmd := m.runSlash(cmd, "", m.layout())
			if teaCmd == nil {
				t.Fatal("/" + cmd + " returned no quit command")
			}
			if _, ok := teaCmd().(tea.QuitMsg); !ok {
				t.Errorf("/%s did not return tea.Quit", cmd)
			}
			if got := next.(Model).QuitReason(); got != QuitExit {
				t.Errorf("QuitReason after /%s = %q, want %q", cmd, got, QuitExit)
			}
		})
	}

	t.Run("double Ctrl+C", func(t *testing.T) {
		base := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)
		now := base
		m := New(Options{Caps: Caps{Unicode: true}, Now: func() time.Time { return now }})
		m = drive(m, tea.WindowSizeMsg{Width: 80, Height: 24})

		first, _ := m.Update(keyType(tea.KeyCtrlC))
		if got := first.(Model).QuitReason(); got != "" {
			t.Errorf("one Ctrl+C set the reason %q", got)
		}
		now = base.Add(500 * time.Millisecond)
		second, cmd := first.(Model).Update(keyType(tea.KeyCtrlC))
		if cmd == nil {
			t.Fatal("the second Ctrl+C did not quit")
		}
		if got := second.(Model).QuitReason(); got != QuitCancel {
			t.Errorf("QuitReason after the double Ctrl+C = %q, want %q", got, QuitCancel)
		}
	})
}

// hookStatusModel is a model on a clock the test moves, at a width with room for
// the status row's longest form.
func hookStatusModel(now *time.Time) Model {
	return New(Options{
		Version: fixtureVersion,
		Caps:    Caps{Colour: false, Unicode: true},
		Status:  Status{Endpoint: "anthropic", Model: "claude-sonnet-5-5"},
		Now:     func() time.Time { return *now },
	})
}

// activity returns m after it has been sent an event.Activity of Kind "hook".
func activity(t *testing.T, m Model, label string, active bool) Model {
	t.Helper()
	next, _ := m.Update(event.Activity{Kind: "hook", Label: label, Active: active})
	return next.(Model)
}

// TestActivitySegmentShowsHookAndTimeLeft: entry point Model.Update with an
// event.Activity, read through Model.statusRow. A hook starting adds `hook "NAME":
// Ns left` after the state, counted down from its limit by the model's clock and
// never below zero; the hook ending takes it away and leaves the row, and the whole
// view, exactly as it was before. An end for another hook does not clear it, and an
// activity of another Kind changes nothing. A label with no limit shows the name.
func TestActivitySegmentShowsHookAndTimeLeft(t *testing.T) {
	lay := Layout{TermW: 120, ContentW: 116, Pad: 2}
	base := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	now := base
	m := drive(hookStatusModel(&now), tea.WindowSizeMsg{Width: 120, Height: 24})
	dot := " " + m.gly.Bullet + " "
	label := "anthropic/claude-sonnet-5-5"
	idle := label + dot + "idle"
	viewBefore := m.View()

	if got := m.statusRow(lay); got != idle {
		t.Fatalf("control: row with no hook = %q, want %q", got, idle)
	}

	m = activity(t, m, "gate (limit 60s)", true)
	if got, want := m.statusRow(lay), idle+dot+`hook "gate": 60s left`; got != want {
		t.Errorf("row at the start = %q, want %q", got, want)
	}

	now = base.Add(19 * time.Second)
	if got, want := m.statusRow(lay), idle+dot+`hook "gate": 41s left`; got != want {
		t.Errorf("row 19 s in = %q, want %q", got, want)
	}

	now = base.Add(19*time.Second + 500*time.Millisecond)
	if got, want := m.statusRow(lay), idle+dot+`hook "gate": 41s left`; got != want {
		t.Errorf("row 19.5 s in = %q, want %q (whole seconds, rounded up)", got, want)
	}

	now = base.Add(90 * time.Second)
	if got, want := m.statusRow(lay), idle+dot+`hook "gate": 0s left`; got != want {
		t.Errorf("row past the limit = %q, want %q", got, want)
	}

	// An end for a hook that is not the one showing is stale and changes nothing.
	m = activity(t, m, "other (limit 5s)", false)
	if m.hookAct == nil {
		t.Error("the end of another hook cleared the segment")
	}
	// Another Kind is ignored in both directions.
	next, _ := m.Update(event.Activity{Kind: "compact", Label: "gate (limit 60s)", Active: false})
	m = next.(Model)
	if m.hookAct == nil {
		t.Error("an activity of another Kind cleared the segment")
	}

	m = activity(t, m, "gate (limit 60s)", false)
	if got := m.statusRow(lay); got != idle {
		t.Errorf("row after the hook ended = %q, want %q", got, idle)
	}
	if got := m.View(); got != viewBefore {
		t.Error("the view after the hook ended differs from the view before it started")
	}

	// An activity of another Kind alone never draws a segment.
	other := drive(hookStatusModel(&now), tea.WindowSizeMsg{Width: 120, Height: 24})
	next, _ = other.Update(event.Activity{Kind: "compact", Label: "x (limit 5s)", Active: true})
	if got := next.(Model).statusRow(lay); got != idle {
		t.Errorf("row for an unknown Kind = %q, want %q", got, idle)
	}

	// A label with no limit that parses shows the name alone.
	m = activity(t, other, "plain", true)
	if got, want := m.statusRow(lay), idle+dot+`hook "plain"`; got != want {
		t.Errorf("row for a label with no limit = %q, want %q", got, want)
	}
}

// TestParseHookLabel: the label the app sends is `name (limit 60s)`; the name may
// itself hold " (limit " text, and the last marker is the limit's.
func TestParseHookLabel(t *testing.T) {
	for _, tc := range []struct {
		label string
		name  string
		limit time.Duration
	}{
		{"gate (limit 60s)", "gate", 60 * time.Second},
		{"slow (limit 1m30s)", "slow", 90 * time.Second},
		{"a (limit 5s) (limit 2s)", "a (limit 5s)", 2 * time.Second},
		{"no-limit", "no-limit", 0},
		{"bad (limit soon)", "bad (limit soon)", 0},
		{"zero (limit 0s)", "zero (limit 0s)", 0},
		{"open (limit 5s", "open (limit 5s", 0},
	} {
		name, limit := parseHookLabel(tc.label)
		if name != tc.name || limit != tc.limit {
			t.Errorf("parseHookLabel(%q) = (%q, %v), want (%q, %v)", tc.label, name, limit, tc.name, tc.limit)
		}
	}
}
