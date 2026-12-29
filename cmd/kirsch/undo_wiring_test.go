package main

import (
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// undoPlanMessages runs cmd, flattening tea.Batch, and returns the UndoPlanMsg
// values it produced. The spinner's tick is run and ignored.
func undoPlanMessages(cmd tea.Cmd) []tui.UndoPlanMsg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tui.UndoPlanMsg
		for _, c := range batch {
			out = append(out, undoPlanMessages(c)...)
		}
		return out
	}
	if plan, ok := msg.(tui.UndoPlanMsg); ok {
		return []tui.UndoPlanMsg{plan}
	}
	return nil
}

// TestUndoWiredInMain: entry point wireCallbacks, the production wiring, over a
// real App. Deleting either assignment from wireCallbacks fails here: the model's
// UndoPlan and Undo are set, and /undo typed into the composer reaches the app
// (its refusal text shows as a notice).
func TestUndoWiredInMain(t *testing.T) {
	ws, err := workspace.Detect(t.TempDir())
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	log := telemetry.Disabled()
	a := app.New(ws, cfg, log)
	t.Cleanup(func() { a.Close() })
	if err := a.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}

	m := tui.New(tui.Options{Version: "0.1.0-test", Caps: tui.Caps{Colour: false, Unicode: false}})
	if m.UndoPlan != nil || m.Undo != nil {
		t.Fatal("UndoPlan and Undo should be nil before wireCallbacks")
	}
	wireCallbacks(&m, a, log)
	if m.UndoPlan == nil || m.Undo == nil {
		t.Fatalf("wireCallbacks left UndoPlan (%v) or Undo (%v) unwired", m.UndoPlan == nil, m.Undo == nil)
	}

	// Through the app: the mapping carries the refusal text.
	// This App holds no workspace lock (tests do not take one), so the app's own
	// prologue refuses with its "cannot undo:" text, which only the app writes.
	if plan := m.UndoPlan(); plan.Seq != 0 || !strings.HasPrefix(plan.Refusal, "cannot undo:") {
		t.Errorf("UndoPlan = %+v, want the app's refusal", plan)
	}
	if res := m.Undo(1, "no-such-session"); res.Restored != 0 || res.Refusal == "" {
		t.Errorf("Undo for another session = %+v, want a refusal", res)
	}

	// Through the keypress: /undo runs the plan in a Cmd and its answer is shown.
	var tm tea.Model = m
	tm, _ = tm.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	tm, cmd := slash(tm, "/undo")
	plans := undoPlanMessages(cmd)
	if len(plans) != 1 {
		t.Fatalf("/undo produced %d UndoPlanMsg, want 1", len(plans))
	}
	tm, _ = tm.Update(plans[0])
	if view := tm.View(); !strings.Contains(view, "cannot undo:") {
		t.Errorf("the frame does not show the refusal:\n%s", view)
	}
}
