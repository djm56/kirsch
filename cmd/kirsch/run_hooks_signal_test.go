//go:build !windows

package main

// SIGINT proofs of `kirsch run` and the pin of W-a (m85-d9 step C, design 2.8 and
// 4.3): the binary tests build the real program and signal only the process the test
// started, by its pid; the in-process tests drive the real App and the real hook
// runner through drive, or the driver and the real EndSession seam against a spy.
//
// The binary tests need a model whose first answer stays open until the test says
// so (gatedModel), so a signal can land while a turn is in flight. Timing: each
// binary test keeps the margins of the existing signal tests, a 10 s outer bound
// around a mechanism that needs about 1 s, against hooks that sleep 30 s, so a
// missed kill fails the bound and cannot pass by luck.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/jsonfe"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/workspace"
)

// gatedModel is an openai-chat endpoint on loopback whose first answer stays open,
// headers sent and no body, until release is called or the client goes away. Every
// later answer, and the first one once released, is a closing text. It counts the
// requests it receives.
type gatedModel struct {
	srv      *httptest.Server
	requests atomic.Int32

	gate chan struct{}
	once sync.Once
}

// newGatedModel starts the endpoint and closes it with the test. The cleanup
// releases the gate first, so no handler holds the server's Close.
func newGatedModel(t *testing.T) *gatedModel {
	t.Helper()
	g := &gatedModel{gate: make(chan struct{})}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		n := g.requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if n == 1 {
			select {
			case <-g.gate:
			case <-r.Context().Done(): // the client cancelled: nothing is left to answer
				return
			}
		}
		_, _ = io.WriteString(w, sseChunk(map[string]any{"content": "All done."}, ""))
		_, _ = io.WriteString(w, sseChunk(map[string]any{}, "stop"))
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(func() {
		g.release()
		g.srv.Close()
	})
	return g
}

// release lets the first answer finish. It is safe to call more than once.
func (g *gatedModel) release() { g.once.Do(func() { close(g.gate) }) }

// config is a user config that makes the endpoint the main one, followed by extra.
func (g *gatedModel) config(extra string) string {
	return "[provider]\ndefault = \"lm\"\n\n[provider.lm]\napi = \"openai-chat\"\nbase_url = \"" +
		g.srv.URL + "/v1\"\nauth = \"none\"\nmodel = \"m\"\n\n" + extra
}

// waitRequest waits up to 20 s for the first request to arrive, so a turn is in
// flight, and fails the test if it never does.
func (g *gatedModel) waitRequest(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if g.requests.Load() > 0 {
			return
		}
	}
	t.Fatal("the model never received a request")
}

// newGatedE2E is newE2E with a gated model: an isolated home and config, a workspace
// repository holding a.go, and the endpoint above. Its e2e has no scripted model.
func newGatedE2E(t *testing.T, extraConfig string) (*e2e, *gatedModel) {
	t.Helper()
	repo := gitRepoOrSkip(t)
	cfgHome := isolatedEnv(t)
	g := newGatedModel(t)
	writeUserConfig(t, cfgHome, g.config(extraConfig))
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &e2e{t: t, repo: repo}, g
}

// readPgid reads the pid file a hook script wrote into dir: the pid of the leader of
// the process group the runner gave the hook.
func readPgid(t *testing.T, dir string) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "pid")) // #nosec G304 -- the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	pgid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatalf("pid file %q: %v", b, err)
	}
	return pgid
}

// groupDeadSoon polls for up to 2 s for process group pgid to be gone. A killed
// process lingers in the table until init reaps it, a moment after its parent has
// gone; the hooks sleep 30 s, so a group nobody killed still shows.
func groupDeadSoon(t *testing.T, pgid int) bool {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if !groupAlive(t, pgid) {
			return true
		}
	}
	return false
}

// countLines returns how many lines have type typ.
func countLines(ls []runLine, typ string) int {
	n := 0
	for _, l := range ls {
		if l.Type == typ {
			n++
		}
	}
	return n
}

// failingEndHook is a session_end hook script that saves its payload in $1/end.json,
// adds a line to $1/runs (so a test counts the runs) and fails with exit 1.
const failingEndHook = "#!/bin/sh\ncat > \"$1/end.json\"\necho ran >> \"$1/runs\"\necho bad >&2\nexit 1\n"

// TestHeadlessSigintRunsSessionEnd (m85-d9 step C, design 4.3; the binary, the real
// App): SIGINT while the model's answer is open. The session_end hook runs once and
// its payload reason is `cancel`; its activity pair and the notice of the failing
// `warn` hook come before session_ended, which is the last line (status
// interrupted); the hook_ran line is in the session file; the exit is 130. The
// control is the same run with the answer released instead of a signal: reason
// `exit`, the same lines, status done, exit 0.
func TestHeadlessSigintRunsSessionEnd(t *testing.T) {
	bin := builtKirsch(t)
	for _, tc := range []struct {
		name         string
		signal       bool
		code         int
		reason, stat string
	}{
		{"SIGINT", true, exitInterrupted, "cancel", "interrupted"},
		{"no signal (control)", false, exitDone, "exit", "done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, storage := hookDir(t), t.TempDir()
			end := writeHookScript(t, dir, "end.sh", failingEndHook)
			e, g := newGatedE2E(t, storageConfig(storage)+hookCfg("closer", "session_end", end, dir, "warn"))
			r := startKirschRun(t, bin, e)
			g.waitRequest(t)
			if tc.signal {
				if err := r.cmd.Process.Signal(syscall.SIGINT); err != nil {
					t.Fatal(err)
				}
			} else {
				g.release()
			}
			if code := r.waitExit(t, 10*time.Second); code != tc.code {
				t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tc.code, r.out.String(), r.err.String())
			}

			if p := readPayload(t, filepath.Join(dir, "end.json")); p["event"] != "session_end" || p["reason"] != tc.reason {
				t.Errorf("payload = %+v, want event session_end and reason %s", p, tc.reason)
			}
			runs, err := os.ReadFile(filepath.Join(dir, "runs")) // #nosec G304 -- the test's own temp file
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(runs), "ran"); n != 1 {
				t.Errorf("the hook ran %d times, want once", n)
			}

			ls := parseLines(t, r.out.String())
			if len(ls) == 0 {
				t.Fatalf("stdout holds no event line\nstderr:\n%s", r.err.String())
			}
			last := len(ls) - 1
			if ls[last].Type != "session_ended" || ls[last].Data["status"] != tc.stat {
				t.Errorf("last line = %+v, want session_ended %s", ls[last], tc.stat)
			}
			if n := countLines(ls, "session_ended"); n != 1 {
				t.Errorf("%d session_ended lines, want 1", n)
			}
			if notices, acts := countLines(ls, "notice"), countLines(ls, "activity"); notices != 1 || acts != 2 {
				t.Errorf("notice lines %d, activity lines %d; want the one notice and the pair\n%s", notices, acts, r.out.String())
			}
			// The hook's lines come before session_ended, wherever it sits in the stream.
			ended := slices.IndexFunc(ls, func(l runLine) bool { return l.Type == "session_ended" })
			var active, inactive int
			for i, l := range ls {
				if (l.Type == "activity" || l.Type == "notice") && ended >= 0 && i > ended {
					t.Errorf("a %s line comes after session_ended", l.Type)
				}
				if l.Type == "activity" {
					if l.Data["active"] == true {
						active++
					} else {
						inactive++
					}
				}
			}
			if active != 1 || inactive != 1 {
				t.Errorf("activity lines: %d active and %d inactive, want one of each\n%s", active, inactive, r.out.String())
			}
			ran := false
			for _, l := range sessionLines(t, storage, "hook_ran") {
				if l["name"] == "closer" && l["event"] == "session_end" {
					ran = true
				}
			}
			if !ran {
				t.Error("no hook_ran line for the session_end hook in the session file")
			}
		})
	}
}

// endHookMarkerDelay is how long the child of lateMarkerHook waits before it writes
// its marker. It is far longer than the 1 s of the TUI's sleeperHook, so the early
// kill of TestHeadlessSecondSigintKillsEndHook has seconds, not milliseconds, between
// the hook's start and the marker: the test polls for the file (20 ms), reads the pid,
// forks ps for groupAlive and sends the signal inside that window, and each of those
// can be slow under load. lateMarkerHook builds its sleep from this value, so the two
// cannot drift apart. It must be a whole number of seconds.
const endHookMarkerDelay = 4 * time.Second

// lateMarkerHook is sleeperHook with a marker delay of endHookMarkerDelay.
var lateMarkerHook = `#!/bin/sh
cat > "$1/payload.json"
echo $$ > "$1/pid"
( sleep ` + strconv.Itoa(int(endHookMarkerDelay/time.Second)) + `; : > "$1/marker" ) &
echo started > "$1/started"
sleep 30
`

// TestHeadlessSecondSigintKillsEndHook (design 4.3; the binary, the real App): the
// session_end hook sleeps 30 s and starts a background child that would create a
// marker endHookMarkerDelay (4 s) after the hook started. A first SIGINT ends the
// turn and starts the hook; a second SIGINT, sent as soon as the hook has started,
// kills the hook's process group. The binary exits 130 within 10 s, the group is gone
// when it has exited, and the marker never appears. The control is the same run
// where the second signal waits until the marker has appeared (the child is alive
// and writes it), then ends the run: the marker is there.
//
// What the bound shows. App.EndBound() is endGrace + cutGrace (1 s) + endHookBound,
// and the hook's timeout (hookCfg gives 60 s) makes that well over 60 s, so the
// hook's 30 s sleep does not exceed it, and EndBound does not decide this test. The
// mechanism is the second signal: the driver then waits at most HookKillGrace (1 s)
// for the killed hook's run to return, and the runner kills the group and waits its
// WaitDelay (500 ms) for the pipes. So the binary exits at most about 1.5 s after the
// second signal. The 10 s bound is stricter than the spec's EndBound plus HookKillGrace on
// purpose: a second signal that did nothing would leave the hook's 30 s sleep to run
// out first and fail the bound, and the spec's bound would hide that.
func TestHeadlessSecondSigintKillsEndHook(t *testing.T) {
	bin := builtKirsch(t)
	for _, tc := range []struct {
		name       string
		earlyKill  bool
		wantMarker bool
	}{
		{"second signal at once", true, false},
		{"second signal after the marker (control)", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, storage := hookDir(t), t.TempDir()
			end := writeHookScript(t, dir, "end.sh", lateMarkerHook)
			e, g := newGatedE2E(t, storageConfig(storage)+hookCfg("closer", "session_end", end, dir, "warn"))
			r := startKirschRun(t, bin, e)
			g.waitRequest(t)
			if err := r.cmd.Process.Signal(syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			r.waitFile(t, filepath.Join(dir, "started"))
			startedAt := time.Now() // after the hook's own start, the child started its sleep no later than this, so the marker is due no later than this plus the delay
			pgid := readPgid(t, dir)
			if !groupAlive(t, pgid) {
				t.Fatal("control: the hook's process group is not running before the second signal")
			}
			if !tc.earlyKill {
				r.waitFile(t, filepath.Join(dir, "marker")) // the child lives and writes it
				if !groupAlive(t, pgid) {
					t.Fatal("control: the hook's group is gone before any second signal")
				}
			}
			if err := r.cmd.Process.Signal(syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			if code := r.waitExit(t, 10*time.Second); code != exitInterrupted {
				t.Fatalf("exit code = %d, want 130\nstdout:\n%s\nstderr:\n%s", code, r.out.String(), r.err.String())
			}
			if !groupDeadSoon(t, pgid) {
				t.Errorf("the hook's process group %d is alive after the binary exited", pgid)
			}
			// Let the child's due time pass, so a missing marker means it was killed.
			if rest := endHookMarkerDelay + 500*time.Millisecond - time.Since(startedAt); rest > 0 {
				time.Sleep(rest)
			}
			if got := exists(filepath.Join(dir, "marker")); got != tc.wantMarker {
				t.Errorf("marker present = %v, want %v", got, tc.wantMarker)
			}
		})
	}
}

// fallbackApp is the real App with two changes for the fallback test. CloseFrontend
// keeps the error it returns, which drive does not expose for a signalled run. And
// with stuckTurn, WaitTurns waits for its context to end and returns its error, which
// is a turn that outlasts every bound: the real App cannot be made to do that, since
// a cancelled model request ends at once, so the wait is what is replaced. The turn
// itself, the model request, the hook, the outbox and the store are the real ones.
type fallbackApp struct {
	*app.App
	stuckTurn bool

	mu       sync.Mutex
	closeErr error
	closed   bool
}

// WaitTurns is the real wait, or with stuckTurn one only its context can end.
func (f *fallbackApp) WaitTurns(ctx context.Context) error {
	if f.stuckTurn {
		<-ctx.Done()
		return ctx.Err()
	}
	return f.App.WaitTurns(ctx)
}

// CloseFrontend calls the real one and keeps its error.
func (f *fallbackApp) CloseFrontend(ctx context.Context) error {
	err := f.App.CloseFrontend(ctx)
	f.mu.Lock()
	f.closeErr, f.closed = err, true
	f.mu.Unlock()
	return err
}

// closeResult is what CloseFrontend returned and whether it was called.
func (f *fallbackApp) closeResult() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed, f.closeErr
}

// TestHeadlessSigintFallbackStillRunsSessionEnd (design 2.8 and 4.3; the real App
// through drive; this also pins W-a of m8-d2). A SIGINT arrives while the model's
// answer is open, and the turn does not end inside WaitBound (see fallbackApp), so
// drive cancels the root and goes on. The session_end hook still runs, with reason
// `cancel`, and its hook_ran line is in the session file, because its context is not
// the root's. The stream has no session_ended, since the outbox discards what it
// holds once the root is cancelled, so the close reports app.ErrEventsDropped
// (errors.Is on the error CloseFrontend returned), and the exit is 130. The control is
// the normal SIGINT path, where the turn ends inside the bound: session_ended is the
// last line and the close error is nil. If a later step makes the outbox keep
// session_ended past the root cancel, this test fails on purpose: update 2.8 then.
func TestHeadlessSigintFallbackStillRunsSessionEnd(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stuck bool
	}{
		{"turn outlasts WaitBound", true},
		{"turn ends in bound (control)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, storage := hookDir(t), t.TempDir()
			end := writeHookScript(t, dir, "end.sh", recordScript("end.json"))
			e, g := newGatedE2E(t, storageConfig(storage)+hookCfg("closer", "session_end", end, dir, "warn"))
			ws, err := workspace.Detect(e.repo)
			if err != nil {
				t.Fatal(err)
			}
			home, _ := os.UserHomeDir()
			cfg, warnings, err := loadStartConfig(ws, home)
			if err != nil {
				t.Fatal(err)
			}
			a, _, _ := buildApp(ws, &cfg, warnings, telemetry.Disabled())
			catalog, err := model.Load(config.ModelsPath(os.Getenv("XDG_CONFIG_HOME"), home))
			if err != nil {
				t.Fatal(err)
			}
			a.SetCatalog(catalog)
			a.SetGetenv(os.Getenv)

			out, stderr := &syncBuf{}, &syncBuf{}
			fe := jsonfe.New(out)
			wrapped := &fallbackApp{App: a, stuckTurn: tc.stuck}
			sigs := make(chan os.Signal, 2)
			dc := driveConfig{
				App: wrapped, Obs: newObserver(fe, 0, nil), Failed: fe.Failed(), Sigs: sigs,
				Task: "do the task", Getenv: os.Getenv, Version: "test", SessionID: "sess",
				Endpoint: "lm", Model: "m", EndSession: headlessEndSession(a), Stderr: stderr,
			}
			if tc.stuck {
				dc.WaitBound = 300 * time.Millisecond // so the fallback is quick
			}
			done := make(chan driveResult, 1)
			go func() { done <- drive(dc) }()
			g.waitRequest(t) // the turn is in flight
			sigs <- syscall.SIGINT
			var res driveResult
			select {
			case res = <-done:
			case <-time.After(30 * time.Second):
				t.Fatalf("drive did not return\nstdout:\n%s", out.String())
			}

			if res.Code != exitInterrupted {
				t.Errorf("code = %d, want 130\nstderr:\n%s", res.Code, stderr.String())
			}
			if p := readPayload(t, filepath.Join(dir, "end.json")); p["event"] != "session_end" || p["reason"] != "cancel" {
				t.Errorf("payload = %+v, want event session_end and reason cancel", p)
			}
			ran := false
			for _, l := range sessionLines(t, storage, "hook_ran") {
				if l["name"] == "closer" && l["event"] == "session_end" {
					ran = true
				}
			}
			if !ran {
				t.Error("no hook_ran line for the session_end hook in the session file")
			}
			ls := parseLines(t, out.String())
			closed, closeErr := wrapped.closeResult()
			if !closed {
				t.Fatal("CloseFrontend was never called")
			}
			if tc.stuck {
				if n := countLines(ls, "session_ended"); n != 0 {
					t.Errorf("%d session_ended lines, want none: W-a, the root cancel discards it\n%s", n, out.String())
				}
				if !errors.Is(closeErr, app.ErrEventsDropped) {
					t.Errorf("close error = %v, want one that is app.ErrEventsDropped", closeErr)
				}
				// The driver queued the line (the root cancel discarded it afterwards), so
				// the loss is the outbox's and not a refusal the driver reports.
				if strings.Contains(stderr.String(), "event.SessionEnded not sent") {
					t.Errorf("the driver reports that session_ended was not sent, so the loss is not the outbox's:\n%s", stderr.String())
				}
			} else {
				if len(ls) == 0 {
					t.Fatalf("stdout holds no event line\nstderr:\n%s", stderr.String())
				}
				if last := ls[len(ls)-1]; last.Type != "session_ended" || last.Data["status"] != "interrupted" {
					t.Errorf("last line = %+v, want session_ended interrupted\n%s", last, out.String())
				}
				if closeErr != nil {
					t.Errorf("close error = %v, want nil", closeErr)
				}
			}
		})
	}
}

// TestHeadlessDriverWaitsForEndSession (design 4.3; the driver, the real
// headlessEndSession seam over a gated EndSession runner, a spy App): two SIGINTs end
// the context the runner is given, as a kill of the hook would, but the runner holds
// its return, as a hook run still recording its result does. Neither CloseFrontend
// nor Close is called while it is held, and once it returns (inside the seam's
// HookKillGrace) both are, in that order after session_ended, and the runner saw that
// Close had not yet run, so the late record is not written to a closed store
// (session.ErrClosed in the real App). The control opens the gate at once: both calls
// are made, in the same order.
//
// Timing: the held check is made 200 ms after the runner saw its context end and the
// gate opens inside the seam's 1 s grace, so the margin is 800 ms.
func TestHeadlessDriverWaitsForEndSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		hold bool
	}{
		{"runner return held", true},
		{"gate open at once (control)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 0)
			h.spy.waitEntered = make(chan struct{})
			h.spy.waitTurns = func(call int, ctx context.Context) error {
				if call == 1 {
					<-ctx.Done() // the turn is running until the first signal
					return ctx.Err()
				}
				return nil // CancelTurn ended it in the bound
			}
			// The gate is closed once whoever gets there first, and at the latest by the
			// cleanup, so a failed check cannot leave the runner goroutine blocked.
			gate := make(chan struct{})
			var gateOnce sync.Once
			openGate := func() { gateOnce.Do(func() { close(gate) }) }
			t.Cleanup(openGate)
			if !tc.hold {
				openGate()
			}
			entered, ctxDone := make(chan struct{}), make(chan struct{})
			closedAtReturn := make(chan bool, 1)
			f := &fakeHeadlessEnd{bound: time.Minute}
			f.end = func(ctx context.Context, _ string) []string {
				close(entered)
				<-ctx.Done() // the second signal: the runner's kill
				close(ctxDone)
				<-gate
				closedAtReturn <- slices.Contains(h.spy.Calls(), "Close")
				return nil
			}
			h.cfg.EndSession = headlessEndSession(f)

			done := make(chan driveResult, 1)
			go func() { done <- drive(h.cfg) }()
			<-h.spy.waitEntered
			h.sigs <- syscall.SIGINT
			select {
			case <-entered:
			case <-time.After(10 * time.Second):
				t.Fatal("EndSession was never called after the first signal")
			}
			h.sigs <- syscall.SIGINT
			select {
			case <-ctxDone:
			case <-time.After(10 * time.Second):
				t.Fatal("the second signal did not end the runner's context")
			}
			if tc.hold {
				time.Sleep(200 * time.Millisecond) // the driver would have gone on by now if it did not wait
				select {
				case res := <-done:
					t.Fatalf("drive returned (%+v) while the EndSession runner still held its return; calls %v", res, h.spy.Calls())
				default:
				}
				for _, c := range h.spy.Calls() {
					if c == "CloseFrontend" || c == "Close" {
						t.Fatalf("%s was called while the EndSession runner still held its return; calls %v", c, h.spy.Calls())
					}
				}
				openGate()
			}
			var res driveResult
			select {
			case res = <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("drive did not return once EndSession had; calls %v", h.spy.Calls())
			}

			if res.Code != exitInterrupted {
				t.Errorf("code = %d, want 130", res.Code)
			}
			if <-closedAtReturn {
				t.Error("the runner returned after Close: its late record would hit a closed store")
			}
			calls := h.spy.Calls()
			ended, cf, cl := slices.Index(calls, "SendEvent:session_ended"), slices.Index(calls, "CloseFrontend"), slices.Index(calls, "Close")
			if ended < 0 || cf < ended || cl < cf {
				t.Errorf("want SendEvent:session_ended, CloseFrontend, Close in that order; calls %v", calls)
			}
			if n := countOf(calls, "Close"); n != 1 {
				t.Errorf("Close called %d times, want 1", n)
			}
			// The gate opened inside the seam's grace, so the seam returned on the
			// runner's return and never went on to cancel the root or wait for the runs.
			f.mu.Lock()
			fakeCalls := slices.Clone(f.calls)
			f.mu.Unlock()
			if !slices.Equal(fakeCalls, []string{"EndSession:cancel"}) {
				t.Errorf("the EndSession fake's calls = %v, want only EndSession:cancel", fakeCalls)
			}
		})
	}
}

// TestHeadlessSigintKillsSessionStartHook (design 4.3; the binary, the real App):
// SIGINT while a session_start hook sleeps 30 s. The binary exits 130 within 10 s,
// the hook's process group is gone when it has exited, and the model received no
// request. The session_end side of a signal during the start is
// TestRunSignalDuringSessionStartRunsNoSessionEnd (design 4.1). Design 4.3 names no
// control; the check that the group is running before the signal stands for it, so
// the test cannot pass by never starting the hook.
func TestHeadlessSigintKillsSessionStartHook(t *testing.T) {
	bin := builtKirsch(t)
	dir, storage := hookDir(t), t.TempDir()
	start := writeHookScript(t, dir, "start.sh", sleeperStart)
	e, g := newGatedE2E(t, storageConfig(storage)+hookCfg("starter", "session_start", start, dir, "warn"))
	r := startKirschRun(t, bin, e)
	r.waitFile(t, filepath.Join(dir, "started"))
	pgid := readPgid(t, dir)
	if !groupAlive(t, pgid) {
		t.Fatal("control: the hook's process group is not running before the signal")
	}
	if err := r.cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if code := r.waitExit(t, 10*time.Second); code != exitInterrupted {
		t.Fatalf("exit code = %d, want 130\nstdout:\n%s\nstderr:\n%s", code, r.out.String(), r.err.String())
	}
	if !groupDeadSoon(t, pgid) {
		t.Errorf("the hook's process group %d is alive after the binary exited", pgid)
	}
	if n := g.requests.Load(); n != 0 {
		t.Errorf("the model received %d requests, want none", n)
	}
}

// TestRunWorktreeSignalDuringSessionStart (m8-d5 review 7, W3; startRun with the
// test's own signal channel, the real App and hook runner): a signal that arrives
// after a successful --worktree create still reaches drive. startRun wraps the
// channel (newStartSignals) and hands drive the wrapper's output, and the wrapper
// only works until stopSigs runs, which is deferred to the end of startRun. If
// stopSigs ran right after the create, nothing would read the channel and the run
// would ignore SIGINT, SIGTERM and SIGHUP. Here a session_start hook sleeps 30 s in
// the new worktree; SIGTERM goes on the test's channel (no process signal is sent)
// once the hook has started. The run ends with 143, the hook's group is gone, the
// model saw no request, and the session_end hook wrote no marker (Q9: a start hook
// is configured, so a signal during the start runs no session_end). The worktree
// exists, so the signal came after a create that succeeded and not during it.
//
// Timing: the hook sleeps 30 s and startRun must return within 10 s of the signal,
// so a signal nobody reads fails the bound and cannot pass by luck.
func TestRunWorktreeSignalDuringSessionStart(t *testing.T) {
	// As newWorktreeE2E, with the hooks added to the user config: git reads no global
	// or system config, and the repository ignores the worktree folder.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir, storage := hookDir(t), t.TempDir()
	start := writeHookScript(t, dir, "start.sh", sleeperStart)
	end := writeHookScript(t, dir, "end.sh", markerScript("end-marker"))
	s := newShadowE2E(t, "repo", storageConfig(storage)+
		hookCfg("starter", "session_start", start, dir, "warn")+
		hookCfg("closer", "session_end", end, dir, "warn"))
	writeIn(t, s.repo, ".gitignore", "/.kirsch/worktrees/\n")
	gitIn(t, s.repo, "add", ".gitignore")
	gitIn(t, s.repo, "commit", "-q", "-m", "ignore worktrees")

	var stdout, stderr syncBuf
	f, done, err := parseRunFlags([]string{"--json", "--workspace", s.repo, "--worktree", "sig1"}, &stdout, &stderr)
	if err != nil || done {
		t.Fatalf("parseRunFlags: done %v, err %v", done, err)
	}
	sigs := make(chan os.Signal, 4)
	result := make(chan int, 1)
	returned := make(chan struct{}) // closed when startRun has returned, however it was reached
	go func() {
		result <- startRun(f, "do the task", sigs, &stdout, &stderr)
		close(returned)
	}()
	// A failed check must not leave the hook's group or the run behind: kill the group
	// of the hook this test started (its own pid file) and wait for startRun.
	t.Cleanup(func() {
		if b, err := os.ReadFile(filepath.Join(dir, "pid")); err == nil { // #nosec G304 -- the test's own temp file
			if pgid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pgid > 1 {
				_ = syscall.Kill(-pgid, syscall.SIGKILL)
			}
		}
		select {
		case <-returned:
		case <-time.After(30 * time.Second):
		}
	})

	waitForFile(t, filepath.Join(dir, "started"))
	if !pathExists(worktreePath(s.repo, "sig1")) {
		t.Fatal("control: the worktree is not there when the start hook runs")
	}
	pgid := readPgid(t, dir)
	if !groupAlive(t, pgid) {
		t.Fatal("control: the hook's process group is not running before the signal")
	}
	sigs <- syscall.SIGTERM

	var code int
	select {
	case code = <-result:
	case <-time.After(10 * time.Second):
		t.Fatalf("startRun still running 10 s after the signal: it ignored it\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}
	if code != 143 {
		t.Errorf("exit code = %d, want 143\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	if exists(filepath.Join(dir, "end-marker")) {
		t.Error("session_end ran after a signal during session_start")
	}
	if !groupDeadSoon(t, pgid) {
		t.Errorf("the hook's process group %d is alive after startRun returned", pgid)
	}
	if n := s.model.requests.Load(); n != 0 {
		t.Errorf("the model received %d requests, want none", n)
	}
}
