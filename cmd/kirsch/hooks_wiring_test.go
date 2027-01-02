package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/command"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// hooksWiringApp builds an App over a temporary workspace, with one global
// session_start hook configured when withHook is true. Nothing is run: only the
// configuration the wiring reads.
func hooksWiringApp(t *testing.T, withHook bool) *app.App {
	t.Helper()
	ws, err := workspace.Detect(t.TempDir())
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	if withHook {
		cfg.Hooks = config.HookList{{
			Name: "record", Event: "session_start", Run: []string{"record-hook"},
			Timeout: time.Second, OnError: config.HookOnErrorWarn, Source: config.HookSourceGlobal,
		}}
	}
	a := app.New(ws, cfg, telemetry.Disabled())
	t.Cleanup(func() { a.Close() })
	return a
}

// TestHooksCommandWiredOnlyWithHooks: entry point wireCallbacks and hookBuiltins,
// the production wiring, over a real App. With no hook configured Model.Hooks is
// nil and no extra built-in name is reserved, so the run reads as it did before
// hooks existed (H18). With one, Model.Hooks is set and answers with the hook as the
// App holds it, and /hooks is reserved from custom commands.
func TestHooksCommandWiredOnlyWithHooks(t *testing.T) {
	log := telemetry.Disabled()

	none := hooksWiringApp(t, false)
	m := tui.New(tui.Options{Version: "0.1.0-test", Caps: tui.Caps{Colour: false, Unicode: true}})
	wireCallbacks(&m, none, log)
	if m.Hooks != nil {
		t.Error("Model.Hooks is set with no hook configured")
	}
	if got := hookBuiltins(none); len(got) != 0 {
		t.Errorf("hookBuiltins with no hook = %v, want none", got)
	}

	with := hooksWiringApp(t, true)
	m = tui.New(tui.Options{Version: "0.1.0-test", Caps: tui.Caps{Colour: false, Unicode: true}})
	wireCallbacks(&m, with, log)
	if m.Hooks == nil {
		t.Fatal("Model.Hooks is nil with a hook configured")
	}
	info := m.Hooks()
	want := tui.HookRow{Name: "record", Event: "session_start", Source: "global", Taken: true}
	if len(info.Rows) != 1 || info.Rows[0] != want {
		t.Errorf("rows = %+v, want [%+v]", info.Rows, want)
	}
	if info.Context != "" {
		t.Errorf("context = %q before any hook ran, want empty", info.Context)
	}
	if got := hookBuiltins(with); len(got) != 1 || got[0] != tui.HooksCommand {
		t.Errorf("hookBuiltins with a hook = %v, want [%s]", got, tui.HooksCommand)
	}

	// Through the keypress: /hooks opens the view the wiring built.
	var tm tea.Model = m
	tm, _ = tm.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	tm, _ = slash(tm, "/hooks")
	if view := tm.View(); !strings.Contains(view, "record") || !strings.Contains(view, "session_start") {
		t.Errorf("the frame does not show the hook:\n%s", view)
	}
}

// TestReadOnlyStateWiredFromApp: entry point wireCallbacks. With a hook configured
// Model.ReadOnlyState is set and reports no latch on a fresh App; with none it stays
// nil, so the screen is the one it was before hooks existed.
func TestReadOnlyStateWiredFromApp(t *testing.T) {
	log := telemetry.Disabled()

	none := hooksWiringApp(t, false)
	m := tui.New(tui.Options{Version: "0.1.0-test", Caps: tui.Caps{Colour: false, Unicode: true}})
	wireCallbacks(&m, none, log)
	if m.ReadOnlyState != nil {
		t.Error("Model.ReadOnlyState is set with no hook configured")
	}

	with := hooksWiringApp(t, true)
	m = tui.New(tui.Options{Version: "0.1.0-test", Caps: tui.Caps{Colour: false, Unicode: true}})
	wireCallbacks(&m, with, log)
	if m.ReadOnlyState == nil {
		t.Fatal("Model.ReadOnlyState is nil with a hook configured")
	}
	if _, _, _, ok := m.ReadOnlyState(); ok {
		t.Error("a fresh App reports the read-only latch")
	}
	if with.ReadOnly() != nil {
		t.Error("App.ReadOnly() is set on a fresh App")
	}
}

// projectOnlyHooksApp builds an App whose only hook configuration is a project
// file holding body, loaded the way run loads it: through config.Load, so the
// project layer is untrusted and applies to nothing.
func projectOnlyHooksApp(t *testing.T, body string) *app.App {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "project.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(config.Options{ProjectPath: path})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	ws, err := workspace.Detect(t.TempDir())
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	a := app.New(ws, cfg, telemetry.Disabled())
	t.Cleanup(func() { a.Close() })
	return a
}

// TestHooksCommandWiredForProjectOnlyHooks: entry point wireCallbacks and
// hookBuiltins over a real App whose only hooks sit in the project file. An
// untrusted project hook, and a project list refused whole, are both configured
// hooks that run nothing, and /hooks is registered for both so the view can say
// why (screen 17).
func TestHooksCommandWiredForProjectOnlyHooks(t *testing.T) {
	log := telemetry.Disabled()
	for _, tc := range []struct {
		name string
		body string
		want tui.HookRow
	}{
		{
			"untrusted hook",
			"[[hooks]]\nname = \"gate\"\nevent = \"session_end\"\nrun = [\"gate-hook\"]\n",
			tui.HookRow{Name: "gate", Event: "session_end", Source: "project", Taken: false, Reason: config.HookEntryNotTrusted},
		},
		{
			"list refused whole",
			"[[hooks]]\nevent = \"nope\"\nrun = [\"x\"]\n",
			tui.HookRow{Source: "project", Taken: false},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := projectOnlyHooksApp(t, tc.body)
			m := tui.New(tui.Options{Version: "0.1.0-test", Caps: tui.Caps{Colour: false, Unicode: true}})
			wireCallbacks(&m, a, log)
			if m.Hooks == nil {
				t.Fatal("Model.Hooks is nil with a project hook configured")
			}
			if got := hookBuiltins(a); len(got) != 1 || got[0] != tui.HooksCommand {
				t.Errorf("hookBuiltins = %v, want [%s]", got, tui.HooksCommand)
			}
			rows := m.Hooks().Rows
			if len(rows) != 1 {
				t.Fatalf("rows = %+v, want one", rows)
			}
			got := rows[0]
			if got.Name != tc.want.Name || got.Event != tc.want.Event || got.Source != tc.want.Source || got.Taken {
				t.Errorf("row = %+v, want %+v", got, tc.want)
			}
			if tc.want.Reason != "" && got.Reason != tc.want.Reason {
				t.Errorf("reason = %q, want %q", got.Reason, tc.want.Reason)
			}
			if tc.want.Reason == "" && got.Reason == "" {
				t.Error("a refused project list carries no reason")
			}

			var tm tea.Model = m
			tm, _ = tm.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
			tm, _ = slash(tm, "/hooks")
			if view := tm.View(); !strings.Contains(view, "project") {
				t.Errorf("/hooks did not open the view:\n%s", view)
			}
		})
	}
}

// TestCustomHooksCommandRefusedOnlyWithHooks: entry point commandLoader as run calls
// it. A file hooks.md is a custom command when no hook is configured, and is
// shadowed with a warning, like any built-in name, when one is.
func TestCustomHooksCommandRefusedOnlyWithHooks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "g")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks.md"), []byte("body"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmds, warns := commandLoader(dir, &command.DirFiles{})()
	if len(cmds) != 1 || cmds[0].Name != "hooks" || len(warns) != 0 {
		t.Errorf("with no hook: commands %+v, warnings %q, want hooks loaded clean", cmds, warns)
	}

	cmds, warns = commandLoader(dir, &command.DirFiles{}, tui.HooksCommand)()
	if len(cmds) != 0 {
		t.Errorf("with a hook: commands %+v, want hooks refused", cmds)
	}
	found := false
	for _, w := range warns {
		found = found || strings.Contains(w, "hooks.md")
	}
	if !found {
		t.Errorf("no shadow warning for hooks.md in %q", warns)
	}
}
