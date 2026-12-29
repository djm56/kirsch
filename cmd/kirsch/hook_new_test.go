package main

// Tests for the exit tail's handling of a refused new session and a failed `block`
// session_end, the two adapters wireCallbacks gives the TUI for /new, and /new through
// the real wiring with hooks (milestone 8.5, m85-d6).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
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

// pendingModel is a tea.Model that reports whether a /new's done message was never
// handled, and the refused notices it holds, standing in for the model p.Run returns.
type pendingModel struct {
	reasonModel
	pending bool
	refused []string
}

func (m pendingModel) Update(tea.Msg) (tea.Model, tea.Cmd) { return m, nil }
func (m pendingModel) NewSessionPending() bool             { return m.pending }
func (m pendingModel) RefusedNotices() []string            { return m.refused }

// TestEndTUIPrintsUndeliveredNewLines (review 5-p W-2): the /new lines from before the
// capture began are printed once, in order, before the capture's lines, and only when
// the model says the /new's done message was never handled; the refused notices come
// before both, and EndSession is not called for a refused session.
func TestEndTUIPrintsUndeliveredNewLines(t *testing.T) {
	run := func(f *fakeEndApp, m tea.Model) string {
		var stderr bytes.Buffer
		endTUI(f, m, nil, &stderr, notifyExitSignals)
		return stderr.String()
	}
	t.Run("pending: undelivered then captured", func(t *testing.T) {
		f := &fakeEndApp{ctx: context.Background(), refused: refusal(), undelivered: []string{"u1", "u2"}}
		f.addCaptured("c1")
		got := run(f, pendingModel{reasonModel: reasonModel{tui.QuitExit}, pending: true})
		if want := "kirsch: u1\nkirsch: u2\nkirsch: c1\n"; got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
		if strings.Contains(strings.Join(f.calls, ","), "EndSession") {
			t.Errorf("calls %v: EndSession ran for a refused session", f.calls)
		}
	})
	t.Run("pending, not refused: still printed", func(t *testing.T) {
		f := &fakeEndApp{ctx: context.Background(), undelivered: []string{"u1"}}
		got := run(f, pendingModel{reasonModel: reasonModel{tui.QuitExit}, pending: true})
		if want := "kirsch: u1\n"; got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
	})
	t.Run("handled: undelivered is not printed", func(t *testing.T) {
		f := &fakeEndApp{ctx: context.Background(), refused: refusal(), undelivered: []string{"u1"}}
		f.addCaptured("c1")
		got := run(f, pendingModel{reasonModel: reasonModel{tui.QuitRefused}, refused: []string{"r1"}})
		if want := "kirsch: r1\nkirsch: c1\n"; got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
	})
	// Review 7 W-1: the read-only state a /new entered is printed among the undelivered
	// lines, in order, worded for after exit and cleaned of control characters, and
	// like them only when the done message was never handled.
	t.Run("pending: the read-only notice is printed in order, worded for after exit", func(t *testing.T) {
		items := []app.NewLine{
			{Text: "u1"},
			{ReadOnly: &event.ReadOnly{Active: true, Source: "ga\x1bte", Event: "session_end", Reason: "exit status 3"}},
			{Text: "u2"},
		}
		f := &fakeEndApp{ctx: context.Background(), undeliveredItems: items}
		f.addCaptured("c1")
		got := run(f, pendingModel{reasonModel: reasonModel{tui.QuitExit}, pending: true})
		// The expected notice is a literal, not tui.ReadOnlyExitNotice (the function under
		// test), so a change to the wording or the cleaning fails here: the cleaning shows
		// the escape character in the source as a middle dot.
		notice := `read-only: hook "ga·te" (session_end) failed: exit status 3. Patches and commands were refused from then on; read tools still worked.`
		if want := "kirsch: u1\nkirsch: " + notice + "\nkirsch: u2\nkirsch: c1\n"; got != want {
			t.Errorf("stderr = %q, want %q", got, want)
		}
		if strings.Contains(got, "\x1b") || !strings.Contains(got, "were refused from then on") {
			t.Errorf("stderr = %q, want a notice with no control character, worded for after exit", got)
		}
	})
	t.Run("handled: the read-only notice is not printed", func(t *testing.T) {
		items := []app.NewLine{{ReadOnly: &event.ReadOnly{Active: true, Source: "gate", Event: "session_end", Reason: "x"}}}
		f := &fakeEndApp{ctx: context.Background(), undeliveredItems: items}
		if got := run(f, reasonModel{tui.QuitExit}); got != "" {
			t.Errorf("stderr = %q, want none", got)
		}
	})
	t.Run("a model that says nothing prints no undelivered line", func(t *testing.T) {
		f := &fakeEndApp{ctx: context.Background(), undelivered: []string{"u1"}}
		if got := run(f, reasonModel{tui.QuitExit}); got != "" {
			t.Errorf("stderr = %q, want none", got)
		}
	})
}

// refusalApp builds a real App for the refused-/new tests: an old session with one
// event, a session_end hook "endhook" with the given on_error that fails with exit 3
// and stderr `denied`, and a `block` session_start hook "startgate" that runs startBody
// and then fails with exit 4 and stderr `nope`. startBody gets the directory the hook
// scripts live in, so the shell it returns can use marker files there; nil runs
// nothing first. The directory is returned too.
func refusalApp(t *testing.T, endOnError string, startBody func(dir string) string) (a *app.App, dir string) {
	t.Helper()
	return refusalAppWithEnd(t, endOnError, nil, startBody)
}

// refusalAppWithEnd is refusalApp with a body for the session_end hook too: endBody,
// like startBody, returns shell that runs before the hook prints `denied` and fails,
// and nil runs nothing first.
func refusalAppWithEnd(t *testing.T, endOnError string, endBody, startBody func(dir string) string) (a *app.App, dir string) {
	t.Helper()
	dir = t.TempDir()
	endShell := ""
	if endBody != nil {
		endShell = endBody(dir)
	}
	endScript := "#!/bin/sh\ncat > /dev/null\n" + endShell + "echo denied >&2\nexit 3\n"
	body := ""
	if startBody != nil {
		body = startBody(dir)
	}
	startScript := "#!/bin/sh\ncat > /dev/null\n" + body + "echo nope >&2\nexit 4\n"
	ws, err := workspace.Detect(t.TempDir())
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(dir, "sessions")
	cfg.Hooks = config.HookList{
		{
			Name: "endhook", Event: hook.EventSessionEnd, Run: []string{writeHookScript(t, dir, "end.sh", endScript)},
			Timeout: 10 * time.Second, OnError: endOnError, Source: config.HookSourceGlobal,
		},
		{
			Name: "startgate", Event: hook.EventSessionStart, Run: []string{writeHookScript(t, dir, "start.sh", startScript)},
			Timeout: 10 * time.Second, OnError: config.HookOnErrorBlock, Source: config.HookSourceGlobal,
		},
	}
	log := telemetry.Disabled()
	a = app.New(ws, cfg, log)
	t.Cleanup(a.Close)
	a.SetSendFn((&sendRecorder{}).send)
	if err := a.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}
	// An empty session is dropped by /new; give the old one an event.
	a.ClearGrants()
	return a, dir
}

// newModelFor returns a TUI model wired to a, sized, with /new typed: the model p.Run
// would hold with the /new in flight, and the Cmd that runs it.
func newModelFor(t *testing.T, a *app.App) (tea.Model, tea.Cmd) {
	t.Helper()
	m := tui.New(tui.Options{Version: "0.1.0-test", Caps: tui.Caps{Colour: false, Unicode: false}})
	wireCallbacks(&m, a, telemetry.Disabled())
	var tm tea.Model = m
	tm, _ = tm.Update(tea.WindowSizeMsg{Width: 240, Height: 30})
	return slash(tm, "/new")
}

// TestRefusedNewSessionPrintsReadOnlyNoticeOnce (review 5-p W-1, D7): a `block`
// session_end on the old session latches read-only during /new, then the new
// session's `block` session_start refuses it. The exit tail prints, in this order,
// the session_end warning, the read-only notice (once, worded for after exit), the
// refusing hook's own warning, and main then prints the refusal line.
func TestRefusedNewSessionPrintsReadOnlyNoticeOnce(t *testing.T) {
	a, _ := refusalApp(t, config.HookOnErrorBlock, nil)
	tm, cmd := newModelFor(t, a)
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
	_, _ = fmt.Fprintln(&stderr, "kirsch:", got)

	want := `kirsch: hook "endhook" (session_end) failed: exit status 3: denied
kirsch: read-only: hook "endhook" (session_end) failed: exit status 3. Patches and commands were refused from then on; read tools still worked.
kirsch: hook "startgate" (session_start) failed: exit status 4: nope
kirsch: new session refused by hook "startgate": exit status 4
`
	if stderr.String() != want {
		t.Errorf("stderr:\n%s\nwant:\n%s", stderr.String(), want)
	}
	if n := strings.Count(stderr.String(), "read-only:"); n != 1 {
		t.Errorf("%d read-only lines, want 1", n)
	}
}

// TestReadOnlyNoticeWhenCaptureBeginsBeforeTheLatch (review 7-p W-a, D7): a quit's
// exit capture begins while /new's old session_end hook is still running, so before
// that `block` failure latches read-only; the program never handles the done message.
// The capture holds the warning lines but never the read-only state, so the notice
// comes from App.UndeliveredNewLines, once, ahead of the capture's lines, and the
// refusal line main prints follows. Without it the notice would be lost.
func TestReadOnlyNoticeWhenCaptureBeginsBeforeTheLatch(t *testing.T) {
	endBody := func(dir string) string {
		return "touch " + filepath.Join(dir, "endstarted") + "\n" +
			"while [ ! -e " + filepath.Join(dir, "endgo") + " ]; do sleep 0.05; done\n"
	}
	a, dir := refusalAppWithEnd(t, config.HookOnErrorBlock, endBody, nil)
	tm, cmd := newModelFor(t, a)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		if dones := doneMessages(cmd); len(dones) != 1 {
			t.Errorf("/new produced %d done messages, want 1", len(dones))
		}
	}()
	waitForFile(t, filepath.Join(dir, "endstarted"))
	a.BeginWarningCapture() // the hook has not failed yet: the latch is not set
	if a.ReadOnly() != nil {
		t.Fatal("precondition: the read-only latch is already set")
	}
	if err := os.WriteFile(filepath.Join(dir, "endgo"), nil, 0o600); err != nil {
		t.Fatalf("write endgo: %v", err)
	}
	<-finished

	var stderr bytes.Buffer
	got := endTUI(a, tm, nil, &stderr, notifyExitSignals)
	if got == nil || exitStatus(got) != 1 {
		t.Fatalf("endTUI = %v, want the refusal and status 1", got)
	}
	_, _ = fmt.Fprintln(&stderr, "kirsch:", got)
	want := `kirsch: read-only: hook "endhook" (session_end) failed: exit status 3. Patches and commands were refused from then on; read tools still worked.
kirsch: hook "endhook" (session_end) failed: exit status 3: denied
kirsch: hook "startgate" (session_start) failed: exit status 4: nope
kirsch: new session refused by hook "startgate": exit status 4
`
	if stderr.String() != want {
		t.Errorf("stderr:\n%s\nwant:\n%s", stderr.String(), want)
	}
	if n := strings.Count(stderr.String(), "read-only:"); n != 1 {
		t.Errorf("%d read-only lines, want 1", n)
	}
}

// TestStartRefusalPrintsTheSamePairAsNewRefusal (review 5-p S-1, D7): a `block`
// session_start that fails at start stops the start, and what the user sees is what a
// refused /new shows: the failed hook's own warning line, then main's refusal line.
// With the start-time fake: the collected lines go to status before the error is
// returned, only when there is an error; a signal prints none.
func TestStartRefusalPrintsTheSamePairAsNewRefusal(t *testing.T) {
	t.Run("real app", func(t *testing.T) {
		a, _ := refusalApp(t, config.HookOnErrorWarn, nil)
		var status bytes.Buffer
		err := startSessionHooks(a, &status, notifyExitSignals)
		if err == nil || exitStatus(err) != 1 {
			t.Fatalf("startSessionHooks = %v, want the block failure and status 1", err)
		}
		// main prints the returned error after run has printed these lines.
		_, _ = fmt.Fprintln(&status, "kirsch:", err)
		out := status.String()
		const warning = `kirsch: hook "startgate" (session_start) failed: exit status 4: nope` + "\n"
		if n := strings.Count(out, warning); n != 1 {
			t.Fatalf("the hook's warning is on stderr %d times, want once:\n%s", n, out)
		}
		at := strings.Index(out, `session_start hook "startgate" failed and its on_error is "block"`)
		if at < 0 || strings.Index(out, warning) > at {
			t.Errorf("want the warning, then the refusal line:\n%s", out)
		}
	})

	t.Run("lines only with an error", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  error
			want string
		}{
			{"error", errors.New("stopped"), "kirsch: w1\nkirsch: w2\n"},
			{"no error", nil, ""},
		} {
			f := &fakeStartApp{
				ctx: context.Background(), hasHook: true, warnings: []string{"w1", "w2"},
				run: func(context.Context, io.Writer) error { return tc.err },
			}
			sigs, _, _ := cancelSignals(syscall.SIGINT)
			var status bytes.Buffer
			if err := startSessionHooks(f, &status, sigs); err != tc.err {
				t.Errorf("%s: error = %v, want %v", tc.name, err, tc.err)
			}
			if status.String() != tc.want {
				t.Errorf("%s: status = %q, want %q", tc.name, status.String(), tc.want)
			}
		}
	})

	t.Run("a signal prints none", func(t *testing.T) {
		sigs, signalNow, _ := cancelSignals(syscall.SIGINT)
		f := &fakeStartApp{ctx: context.Background(), hasHook: true, warnings: []string{"w1"}}
		f.run = func(ctx context.Context, _ io.Writer) error {
			signalNow()
			<-ctx.Done()
			return errors.New("killed")
		}
		var status bytes.Buffer
		err := startSessionHooks(f, &status, sigs)
		var se *signalError
		if !errors.As(err, &se) || status.Len() != 0 {
			t.Errorf("error = %v, status = %q, want a signalError and no line", err, status.String())
		}
	})
}

// waitForFile waits until path exists, or fails the test after a few seconds.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", path)
}

// TestQuitDuringNewThenRefusedPrintsEveryLineOnce (review 5-p W-2, D7 item 5): a quit
// lands while /new runs, the program stops before it handles the /new's done message,
// and the new session is then refused. The old session's session_end warning and the
// refusing hook's warning are each printed once, in order, before the refusal line,
// whichever side of the start of the exit capture each was produced on: the capture
// began before /new, in the middle of it (after the session_end warning, before the
// start hook failed), or after it had returned.
func TestQuitDuringNewThenRefusedPrintsEveryLineOnce(t *testing.T) {
	for _, when := range []string{"before /new", "during /new", "after /new"} {
		t.Run(when, func(t *testing.T) {
			// The start hook of the "during" case holds until the test lets it go, so the
			// capture can begin between the session_end warning and the start hook's.
			var startBody func(string) string
			if when == "during /new" {
				startBody = func(dir string) string {
					return "touch " + filepath.Join(dir, "started") + "\n" +
						"while [ ! -e " + filepath.Join(dir, "go") + " ]; do sleep 0.05; done\n"
				}
			}
			a, dir := refusalApp(t, config.HookOnErrorWarn, startBody)
			tm, cmd := newModelFor(t, a)
			if p, ok := tm.(tui.Model); !ok || !p.NewSessionPending() {
				t.Fatalf("precondition: the model has no /new in flight")
			}
			// The done message is never given to the model: the quit stopped it first.
			runNew := func() {
				if dones := doneMessages(cmd); len(dones) != 1 {
					t.Errorf("/new produced %d done messages, want 1", len(dones))
				}
			}
			switch when {
			case "before /new":
				a.BeginWarningCapture()
				runNew()
			case "after /new":
				runNew()
				a.BeginWarningCapture()
			case "during /new":
				finished := make(chan struct{})
				go func() {
					defer close(finished)
					runNew()
				}()
				waitForFile(t, filepath.Join(dir, "started"))
				a.BeginWarningCapture()
				if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o600); err != nil {
					t.Fatalf("write go: %v", err)
				}
				<-finished
			}
			var stderr bytes.Buffer
			got := endTUI(a, tm, nil, &stderr, notifyExitSignals)
			if got == nil || exitStatus(got) != 1 {
				t.Fatalf("endTUI = %v, want the refusal and status 1", got)
			}
			assertEachOnceInOrder(t, stderr.String(), []string{
				`kirsch: hook "endhook" (session_end) failed: exit status 3: denied` + "\n",
				`kirsch: hook "startgate" (session_start) failed: exit status 4: nope` + "\n",
			})
		})
	}
}

// assertEachOnceInOrder fails unless each of lines is in out exactly once, in the
// order given, and out holds nothing else.
func assertEachOnceInOrder(t *testing.T, out string, lines []string) {
	t.Helper()
	if want := strings.Join(lines, ""); out != want {
		t.Errorf("stderr:\n%s\nwant each line once, in order:\n%s", out, want)
	}
}
