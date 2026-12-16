package main

import (
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// TestSecondInstanceStatusBarDoesNotShowTheConfiguredPatchLevel runs the real
// startup order, run()'s: the status the TUI is built from is read first
// (a.ActiveModelInfo), and startupPostAttach then tries the workspace lock. A
// second instance configured at patch level "all" must not leave "patches all" on
// the status bar: the lock outcome forces ask, and the status bar is sent that.
// The first instance holds the lock, the second is the one under test, and the
// messages the second sends are fed to a real tui.Model.
func TestSecondInstanceStatusBarDoesNotShowTheConfiguredPatchLevel(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "repo-small"))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	cfg.Policy.PatchApproval = "all"

	first := app.New(ws, cfg, telemetry.Disabled())
	defer first.Close()
	if err := first.AcquireLock(); err != nil {
		t.Fatalf("first instance AcquireLock: %v", err)
	}

	second := app.New(ws, cfg, telemetry.Disabled())
	defer second.Close()
	var mu sync.Mutex
	var msgs []tea.Msg
	second.SetSendFn(func(m any) {
		mu.Lock()
		defer mu.Unlock()
		msgs = append(msgs, m)
	})

	var model tea.Model = tui.New(tui.Options{
		Version: "0.1.0-test",
		Caps:    tui.Caps{Colour: false, Unicode: false},
		Session: tui.SessionInfo{Project: "test-project", Branch: "main"},
		Status:  second.ActiveModelInfo(),
	})
	model, _ = model.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	// Before the lock outcome the level in force is ask, whatever the config says.
	if strings.Contains(model.View(), "patches all") {
		t.Fatalf("the status bar built before the lock outcome shows patches all:\n%s", model.View())
	}

	oldSession, oldOnboarding := startSessionCheck, onboardingCheck
	startSessionCheck = func(*app.App) {}
	onboardingCheck = func(*app.App) {}
	defer func() { startSessionCheck, onboardingCheck = oldSession, oldOnboarding }()

	p := tea.NewProgram(model, tea.WithOutput(io.Discard), tea.WithInput(nil))
	if err := startupPostAttach(second, p, "0.1.0-test", func(*app.App) error { return nil }); err != nil {
		t.Fatalf("startupPostAttach: %v", err)
	}

	// The outbox delivers on its own goroutine, so wait for the level message.
	var levels []tui.PatchLevelChangedMsg
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && len(levels) == 0; time.Sleep(time.Millisecond) {
		mu.Lock()
		for _, m := range msgs {
			if l, ok := m.(tui.PatchLevelChangedMsg); ok {
				levels = append(levels, l)
			}
		}
		mu.Unlock()
	}
	if len(levels) == 0 {
		t.Fatal("startup sent no PatchLevelChangedMsg after the lock outcome")
	}
	for _, l := range levels {
		model, _ = model.Update(l)
	}
	if view := model.View(); strings.Contains(view, "patches all") {
		t.Errorf("a second instance configured at all still shows patches all:\n%s", view)
	}
	if got := levels[len(levels)-1].Level; got != "ask" {
		t.Errorf("last PatchLevelChangedMsg level = %q, want ask", got)
	}
}

// TestFirstInstanceStatusBarShowsThePatchLevelOnceTheLockIsHeld is the control
// for the test above, through the same startup order: the status bar is built at
// ask, and once startupPostAttach has taken the workspace lock the instance is
// sent its configured level (all).
func TestFirstInstanceStatusBarShowsThePatchLevelOnceTheLockIsHeld(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "repo-small"))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	cfg.Policy.PatchApproval = "all"

	a := app.New(ws, cfg, telemetry.Disabled())
	defer a.Close()
	var mu sync.Mutex
	var msgs []tea.Msg
	a.SetSendFn(func(m any) {
		mu.Lock()
		defer mu.Unlock()
		msgs = append(msgs, m)
	})
	if got := a.ActiveModelInfo().Patches; got != "ask" {
		t.Fatalf("status bar level before the lock is taken = %q, want ask", got)
	}

	oldSession, oldOnboarding := startSessionCheck, onboardingCheck
	startSessionCheck = func(*app.App) {}
	onboardingCheck = func(*app.App) {}
	defer func() { startSessionCheck, onboardingCheck = oldSession, oldOnboarding }()

	p := tea.NewProgram(tui.New(tui.Options{
		Version: "0.1.0-test",
		Caps:    tui.Caps{Colour: false, Unicode: false},
		Session: tui.SessionInfo{Project: "test-project", Branch: "main"},
		Status:  a.ActiveModelInfo(),
	}), tea.WithOutput(io.Discard), tea.WithInput(nil))
	if err := startupPostAttach(a, p, "0.1.0-test", func(*app.App) error { return nil }); err != nil {
		t.Fatalf("startupPostAttach: %v", err)
	}

	var last string
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && last == ""; time.Sleep(time.Millisecond) {
		mu.Lock()
		for _, m := range msgs {
			if l, ok := m.(tui.PatchLevelChangedMsg); ok {
				last = l.Level
			}
		}
		mu.Unlock()
	}
	if last != "all" {
		t.Errorf("last PatchLevelChangedMsg level = %q after the lock was taken, want all", last)
	}
}
