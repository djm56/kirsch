package main

// Tests for the exit tail's handling of a refused new session and a failed `block`
// session_end, the two adapters wireCallbacks gives the TUI for /new, and /new through
// the real wiring with hooks (milestone 8.5, m85-d6).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/hook"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// refusal is the *RefusedError the exit-tail tests give the fake app.
func refusal() *app.RefusedError {
	return &app.RefusedError{Hook: "gate", Event: hook.EventSessionStart, Reason: "exit status 3"}
}

// TestRefusedNewSessionExit (D7, N1): a refused session makes the exit tail return the
// *RefusedError without calling EndSession (no session_end for a refused session),
// the status is 1, the line main prints is `kirsch: new session refused by hook
// "<name>": <reason>`, and the captured warnings are still printed first.
func TestRefusedNewSessionExit(t *testing.T) {
	// end is set so that a tail that wrongly called EndSession fails the check on
	// the recorded calls below, not with a nil-function panic.
	f := &fakeEndApp{ctx: context.Background(), refused: refusal(), end: func(context.Context, string) []string { return nil }}
	f.addCaptured("hook \"gate\" (session_start) failed: exit status 3")
	var stderr bytes.Buffer
	got := endTUI(f, reasonModel{tui.QuitRefused}, nil, &stderr, notifyExitSignals)
	if got != error(f.refused) {
		t.Fatalf("endTUI returned %v, want the *RefusedError", got)
	}
	if strings.Contains(strings.Join(f.calls, ","), "EndSession") {
		t.Errorf("calls %v: EndSession ran for a refused session", f.calls)
	}
	if status := exitStatus(got); status != 1 {
		t.Errorf("exit status = %d, want 1", status)
	}
	if line := fmt.Sprintf("kirsch: %v", got); line != `kirsch: new session refused by hook "gate": exit status 3` {
		t.Errorf("printed line = %q", line)
	}
	if want := "kirsch: hook \"gate\" (session_start) failed: exit status 3\n"; stderr.String() != want {
		t.Errorf("stderr = %q, want the captured warning %q", stderr.String(), want)
	}
}

// TestRefusedLatchBeatsQuitReason: the latch decides, whatever reason the model gave
// when it quit and whether p.Run failed; and a run with no latch and no failure is no
// error (a nil *RefusedError never becomes a non-nil error).
func TestRefusedLatchBeatsQuitReason(t *testing.T) {
	for _, reason := range []string{tui.QuitRefused, "", tui.QuitCancel, tui.QuitExit} {
		for _, runErr := range []error{nil, errors.New("from p.Run")} {
			f := &fakeEndApp{ctx: context.Background(), refused: refusal(), end: func(context.Context, string) []string { return nil }}
			got := endTUI(f, reasonModel{reason}, runErr, &bytes.Buffer{}, notifyExitSignals)
			if got != error(f.refused) {
				t.Errorf("reason %q, runErr %v: endTUI returned %v, want the refusal", reason, runErr, got)
			}
		}
	}
}

// TestRunTailNilRefusedIsNoError: with no latch, no failure and no run error the
// tail returns a nil error, exit status 0, and EndSession ran.
func TestRunTailNilRefusedIsNoError(t *testing.T) {
	f := &fakeEndApp{ctx: context.Background(), end: func(context.Context, string) []string { return nil }}
	got := endTUI(f, reasonModel{tui.QuitExit}, nil, &bytes.Buffer{}, notifyExitSignals)
	if got != nil {
		t.Fatalf("endTUI returned %#v, want a nil error", got)
	}
	if exitStatus(got) != 0 {
		t.Errorf("exit status = %d, want 0", exitStatus(got))
	}
	if !strings.Contains(strings.Join(f.calls, ","), "EndSession") {
		t.Errorf("calls %v: EndSession did not run", f.calls)
	}
}

// TestEndTUIReturnsSessionEndBlockFailure (m85-d6 review W1, D7, H10): a `block`
// session_end failure makes a clean quit return it (exit 1, the hook named); with a
// p.Run error that error is returned and the failure is printed as its own line; a
// signal outranks it.
func TestEndTUIReturnsSessionEndBlockFailure(t *testing.T) {
	failure := &app.EndBlockError{Hook: "gate", Reason: "exit status 3"}
	quiet := func(context.Context, string) []string { return nil }

	t.Run("clean quit", func(t *testing.T) {
		f := &fakeEndApp{ctx: context.Background(), endBlock: failure, end: quiet}
		var stderr bytes.Buffer
		got := endTUI(f, reasonModel{tui.QuitExit}, nil, &stderr, notifyExitSignals)
		if got != error(failure) || exitStatus(got) != 1 {
			t.Errorf("endTUI = %v (status %d), want the failure and status 1", got, exitStatus(got))
		}
		if stderr.Len() != 0 {
			t.Errorf("stderr = %q: main prints it, the tail must not print it twice", stderr.String())
		}
	})
	t.Run("run error", func(t *testing.T) {
		f := &fakeEndApp{ctx: context.Background(), endBlock: failure, end: quiet}
		var stderr bytes.Buffer
		runErr := errors.New("from p.Run")
		got := endTUI(f, reasonModel{tui.QuitExit}, runErr, &stderr, notifyExitSignals)
		if got != runErr {
			t.Errorf("endTUI = %v, want p.Run's error", got)
		}
		if want := "kirsch: " + failure.Error() + "\n"; stderr.String() != want {
			t.Errorf("stderr = %q, want %q", stderr.String(), want)
		}
	})
	t.Run("signal wins", func(t *testing.T) {
		f := &fakeEndApp{ctx: context.Background(), endBlock: failure}
		sigs, fire, _ := cancelSignals(os.Interrupt)
		f.end = func(ctx context.Context, _ string) []string {
			fire()
			<-ctx.Done()
			return nil
		}
		var stderr bytes.Buffer
		got := endTUI(f, reasonModel{tui.QuitExit}, nil, &stderr, sigs)
		var se *signalError
		if !errors.As(got, &se) {
			t.Errorf("endTUI = %v, want a *signalError", got)
		}
	})
	t.Run("none", func(t *testing.T) {
		f := &fakeEndApp{ctx: context.Background(), end: quiet}
		if got := endTUI(f, reasonModel{tui.QuitExit}, nil, &bytes.Buffer{}, notifyExitSignals); got != nil {
			t.Errorf("endTUI = %#v, want nil", got)
		}
	})
}

// TestReadOnlyStateAdapter: each field of the app's latch reaches the place the TUI
// reads it from, and a nil latch reads as not set.
func TestReadOnlyStateAdapter(t *testing.T) {
	get := readOnlyState(func() *app.ReadOnlyInfo {
		return &app.ReadOnlyInfo{Hook: "h", Event: "e", Reason: "r"}
	})
	if h, e, r, ok := get(); h != "h" || e != "e" || r != "r" || !ok {
		t.Errorf("state = %q, %q, %q, %v, want h, e, r, true", h, e, r, ok)
	}
	none := readOnlyState(func() *app.ReadOnlyInfo { return nil })
	if h, e, r, ok := none(); h != "" || e != "" || r != "" || ok {
		t.Errorf("a nil latch gave %q, %q, %q, %v, want not set", h, e, r, ok)
	}
}

// TestNewSessionMsgsAdapter: the buffered values come through in order and as they
// are; nothing buffered is nil, not an empty slice.
func TestNewSessionMsgsAdapter(t *testing.T) {
	notice, ro := event.Notice{Text: "n"}, event.ReadOnly{Active: true, Source: "gate"}
	got := newSessionMsgs(func() []any { return []any{notice, ro} })()
	if len(got) != 2 || got[0] != tea.Msg(notice) || got[1] != tea.Msg(ro) {
		t.Errorf("messages = %#v, want the notice then the read-only event", got)
	}
	if got := newSessionMsgs(func() []any { return nil })(); got != nil {
		t.Errorf("an empty hand-over gave %#v, want nil", got)
	}
	if got := newSessionMsgs(func() []any { return []any{} })(); got != nil {
		t.Errorf("an empty hand-over gave %#v, want nil", got)
	}
}

// sendRecorder is the App's send function in the wiring test: it records what the
// app sent while the TUI was not looking, so the test can say that nothing was sent
// to the transcript during /new except through the hand-over.
type sendRecorder struct {
	mu   sync.Mutex
	msgs []any
}

func (r *sendRecorder) send(m any) {
	r.mu.Lock()
	r.msgs = append(r.msgs, m)
	r.mu.Unlock()
}

// writeHookScript writes an executable hook script into dir and returns its path.
func writeHookScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatalf("write hook script: %v", err)
	}
	return p
}

// TestNewSessionTranscriptAfterReset (D7, the Test plan's /new wiring row): /new
// through wireCallbacks, a real App and a real hook run. The warning a hook's failure
// produced while /new ran is in the transcript after the reset, once, and not
// before; for a `block` hook the read-only notice is there too and the status row
// carries the read-only segment; with no failure the transcript is the reset one.
func TestNewSessionTranscriptAfterReset(t *testing.T) {
	failing := "#!/bin/sh\ncat > /dev/null\necho denied >&2\nexit 3\n"
	for _, tc := range []struct {
		name     string
		script   string
		onError  string
		warning  bool
		readOnly bool
	}{
		{"clean", "#!/bin/sh\ncat > /dev/null\nexit 0\n", config.HookOnErrorWarn, false, false},
		{"warn failure", failing, config.HookOnErrorWarn, true, false},
		{"block failure", failing, config.HookOnErrorBlock, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			ws, err := workspace.Detect(t.TempDir())
			if err != nil {
				t.Fatalf("workspace.Detect: %v", err)
			}
			cfg := config.Defaults()
			cfg.Session.StorageDir = filepath.Join(dir, "sessions")
			cfg.Hooks = config.HookList{{
				Name:    "gate",
				Event:   hook.EventSessionEnd,
				Run:     []string{writeHookScript(t, dir, "end.sh", tc.script)},
				Timeout: 10 * time.Second,
				OnError: tc.onError,
				Source:  config.HookSourceGlobal,
			}}
			log := telemetry.Disabled()
			a := app.New(ws, cfg, log)
			t.Cleanup(a.Close)
			rec := &sendRecorder{}
			a.SetSendFn(rec.send)
			if err := a.StartNewSession(); err != nil {
				t.Fatalf("StartNewSession: %v", err)
			}
			// An empty session is dropped by /new; give the old one an event.
			a.ClearGrants()

			m := tui.New(tui.Options{Version: "0.1.0-test", Caps: tui.Caps{Colour: false, Unicode: false}})
			wireCallbacks(&m, a, log)
			var tm tea.Model = m
			tm, _ = tm.Update(tea.WindowSizeMsg{Width: 240, Height: 30})

			tm, cmd := slash(tm, "/new")
			dones := doneMessages(cmd)
			if len(dones) != 1 || dones[0].Err != nil {
				t.Fatalf("/new produced %+v, want one NewSessionDoneMsg without an error", dones)
			}
			const warning = `hook "gate" (session_end) failed: exit status 3: denied`
			if tm.View() != "" && strings.Contains(tm.View(), warning) {
				t.Errorf("the warning is on screen before the hand-over was applied")
			}
			rec.mu.Lock()
			for _, m := range rec.msgs {
				if n, ok := m.(event.Notice); ok && strings.Contains(n.Text, "gate") {
					t.Errorf("the app sent the warning during /new: %q", n.Text)
				}
			}
			rec.mu.Unlock()

			tm, _ = tm.Update(dones[0])
			view := tm.View()
			if got := strings.Count(view, warning); tc.warning && got != 1 {
				t.Errorf("the warning is on screen %d times after /new, want once:\n%s", got, view)
			} else if !tc.warning && got != 0 {
				t.Errorf("a warning on screen for a clean hook:\n%s", view)
			}
			notice := strings.Count(view, "read-only: hook")
			segment := false
			for _, line := range strings.Split(view, "\n") {
				if strings.Contains(line, "read-only") && !strings.Contains(line, "read-only:") {
					segment = true
				}
			}
			if tc.readOnly && (notice != 1 || !segment) {
				t.Errorf("read-only notices %d, status segment %v, want 1 and true:\n%s", notice, segment, view)
			}
			if !tc.readOnly && (notice != 0 || segment) {
				t.Errorf("read-only notices %d, status segment %v, want none:\n%s", notice, segment, view)
			}
		})
	}
}

// TestRefusedNewSessionPrintsWarningsAfterTeardown (review 5 W-1, D7): /new through
// wireCallbacks, a real App and real hooks, where the old session's `warn` session_end
// hook fails and the new session's `block` session_start hook fails, so the new
// session is refused and the TUI quits at once. The warning the session_end hook
// produced was written to a transcript that is torn down unseen, so the exit tail
// must print it on stderr, once, before the refusal line main prints.
func TestRefusedNewSessionPrintsWarningsAfterTeardown(t *testing.T) {
	dir := t.TempDir()
	// The session_start hook fails only once this file exists, so the first session
	// (StartNewSession below) is not itself refused.
	flag := filepath.Join(dir, "refuse")
	startScript := "#!/bin/sh\ncat > /dev/null\nif [ -e " + flag + " ]; then echo nope >&2; exit 4; fi\nexit 0\n"
	endScript := "#!/bin/sh\ncat > /dev/null\necho denied >&2\nexit 3\n"
	ws, err := workspace.Detect(t.TempDir())
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(dir, "sessions")
	cfg.Hooks = config.HookList{
		{
			Name: "endwarn", Event: hook.EventSessionEnd, Run: []string{writeHookScript(t, dir, "end.sh", endScript)},
			Timeout: 10 * time.Second, OnError: config.HookOnErrorWarn, Source: config.HookSourceGlobal,
		},
		{
			Name: "startgate", Event: hook.EventSessionStart, Run: []string{writeHookScript(t, dir, "start.sh", startScript)},
			Timeout: 10 * time.Second, OnError: config.HookOnErrorBlock, Source: config.HookSourceGlobal,
		},
	}
	log := telemetry.Disabled()
	a := app.New(ws, cfg, log)
	t.Cleanup(a.Close)
	rec := &sendRecorder{}
	a.SetSendFn(rec.send)
	if err := a.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}
	// An empty session is dropped by /new; give the old one an event.
	a.ClearGrants()
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatalf("write flag: %v", err)
	}

	m := tui.New(tui.Options{Version: "0.1.0-test", Caps: tui.Caps{Colour: false, Unicode: false}})
	wireCallbacks(&m, a, log)
	var tm tea.Model = m
	tm, _ = tm.Update(tea.WindowSizeMsg{Width: 240, Height: 30})
	tm, cmd := slash(tm, "/new")
	dones := doneMessages(cmd)
	if len(dones) != 1 || dones[0].Err == nil {
		t.Fatalf("/new produced %+v, want one NewSessionDoneMsg with the refusal", dones)
	}
	tm, _ = tm.Update(dones[0])

	var stderr bytes.Buffer
	got := endTUI(a, tm, nil, &stderr, notifyExitSignals)
	if got == nil || exitStatus(got) != 1 {
		t.Fatalf("endTUI = %v, want the refusal and status 1", got)
	}
	// main prints the returned error after endTUI has printed its lines.
	_, _ = fmt.Fprintln(&stderr, "kirsch:", got)

	const warning = `kirsch: hook "endwarn" (session_end) failed: exit status 3: denied` + "\n"
	out := stderr.String()
	if n := strings.Count(out, warning); n != 1 {
		t.Fatalf("the session_end warning is on stderr %d times, want once:\n%s", n, out)
	}
	refusalAt := strings.Index(out, `new session refused by hook "startgate"`)
	if refusalAt < 0 || strings.Index(out, warning) > refusalAt {
		t.Errorf("want the warning, then the refusal line, on stderr:\n%s", out)
	}
}
