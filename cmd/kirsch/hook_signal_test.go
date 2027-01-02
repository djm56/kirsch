//go:build !windows

package main

// Tests of the exit tail's signal handling (milestone 8.5, m85-d4: D3, D6; Test plan,
// Signals and Exit order). The binary tests build the real program and run it as a
// subprocess, the only path through main and its exit status. Hook scripts are
// written into each test's temp directory.
//
// Signals are sent only to a process the test started itself, by its pid. The
// in-process tests never signal the test process: they end the context the exit
// tail waits on by cancelling it (the exitSignals parameter), which is the same
// event the signal handling produces. The Test plan's two tests that signal the
// test process during p.Run (a SIGTERM giving `signal`, a SIGINT giving
// `interrupt`) are not here for that reason; TestEndReasonFromRun covers the
// mapping they pin.
//
// Timing: a negative check states its margin where it is made. The hook sleeps
// 30 s, so a kill that was missed shows as a run that is still going after the
// 10 s bound, never as a flake of a few milliseconds.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/tui"
)

// hookTestBin is the binary the subprocess tests share, built once per test
// process into isolatedRoot (which TestMain removes) and not once per test: a
// cold build takes tens of seconds.
var (
	hookTestBinOnce sync.Once
	hookTestBin     string
	hookTestBinErr  error
)

// builtKirsch returns the path of the real binary, building it on first use. It
// skips the test when go is not on PATH, as the other binary tests do.
func builtKirsch(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the binary; skipped under -short")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not on PATH; cannot build the binary")
	}
	hookTestBinOnce.Do(func() {
		hookTestBin = filepath.Join(isolatedRoot, "kirsch-hook-test")
		if out, err := exec.Command("go", "build", "-o", hookTestBin, ".").CombinedOutput(); err != nil { // #nosec G204 -- fixed arguments
			hookTestBinErr = fmt.Errorf("go build: %v\n%s", err, out)
		}
	})
	if hookTestBinErr != nil {
		t.Fatal(hookTestBinErr)
	}
	return hookTestBin
}

// hookRun is one run of the built binary against a directory that holds a global
// config with a single session_end hook.
type hookRun struct {
	dir string
	cmd *exec.Cmd
	out bytes.Buffer
	err bytes.Buffer
	// stdin is kept open: with stdin a pipe the program passes no input option, and
	// Bubble Tea opens /dev/tty, which the new session (Setsid) does not have.
	stdin interface{ Close() error }
}

// startHookRun writes script as the hook (run with sh, given the run's directory as
// $1), points the config, data and state folders at dir, and starts the binary in
// its own session, so it has no controlling terminal even when `go test` runs in
// one. p.Run then fails at once on /dev/tty, before it installs its own signal
// handler, and run's tail calls EndSession with reason `error` (Test plan, 2c-S4).
func startHookRun(t *testing.T, bin, script string) *hookRun {
	t.Helper()
	return startHookRuns(t, bin, hookScript{name: "sleeper", body: script})
}

// hookScript is one session_end hook of startHookRuns: its configured name and the
// body of its sh script.
type hookScript struct{ name, body string }

// startHookRuns is startHookRun for several session_end hooks, which run one after
// the other in the order given. See startHookRun for the rest.
func startHookRuns(t *testing.T, bin string, hooks ...hookScript) *hookRun {
	t.Helper()
	return startEventHookRuns(t, bin, "session_end", hooks...)
}

// startEventHookRuns is startHookRuns for hooks of the event given: "session_end"
// for the exit tail's tests, "session_start" for the start's.
func startEventHookRuns(t *testing.T, bin, event string, hooks ...hookScript) *hookRun {
	t.Helper()
	dir := t.TempDir()
	ws := filepath.Join(dir, "ws")
	if err := os.MkdirAll(ws, 0o750); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", ws, "init", "-q").CombinedOutput(); err != nil { // #nosec G204 -- fixed arguments
		t.Skipf("git is needed for a workspace: %v\n%s", err, out)
	}
	cfgDir := filepath.Join(dir, "config", "kirsch")
	if err := os.MkdirAll(cfgDir, 0o750); err != nil {
		t.Fatal(err)
	}
	var toml string
	for i, h := range hooks {
		scriptPath := filepath.Join(dir, fmt.Sprintf("hook-%d.sh", i))
		if err := os.WriteFile(scriptPath, []byte(h.body), 0o600); err != nil {
			t.Fatal(err)
		}
		toml += fmt.Sprintf("[[hooks]]\nname = %q\nevent = %q\nrun = [\"sh\", %q, %q]\ntimeout = \"60s\"\n",
			h.name, event, scriptPath, dir)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}

	r := &hookRun{dir: dir}
	r.cmd = exec.Command(bin, "--workspace", ws) // #nosec G204 -- the binary this test built
	r.cmd.Env = append(os.Environ(),
		"HOME="+filepath.Join(dir, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(dir, "config"),
		"XDG_DATA_HOME="+filepath.Join(dir, "data"),
		"XDG_STATE_HOME="+filepath.Join(dir, "state"),
	)
	r.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	r.cmd.Stdout, r.cmd.Stderr = &r.out, &r.err
	in, err := r.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	r.stdin = in
	if err := r.cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", bin, err)
	}
	t.Cleanup(func() {
		// Only the process this test started, by its pid, and only if it is still
		// running (a test that failed early).
		if r.cmd.ProcessState == nil {
			_ = r.cmd.Process.Kill()
			_ = r.cmd.Wait()
		}
	})
	return r
}

// waitFor polls for the file name in the run's directory for up to 20 s and fails
// the test if it never appears, with what the program printed.
func (r *hookRun) waitFor(t *testing.T, name string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(r.dir, name)); err == nil {
			return
		}
	}
	t.Fatalf("timed out waiting for %s\nstdout:\n%s\nstderr:\n%s", name, r.out.String(), r.err.String())
}

// wait waits for the process to exit, at most bound, and returns its exit code
// (-1 when a signal ended it).
func (r *hookRun) wait(t *testing.T, bound time.Duration) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- r.cmd.Wait() }()
	select {
	case err := <-done:
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) {
			t.Fatalf("wait: %v", err)
		}
		_ = r.stdin.Close()
		return r.cmd.ProcessState.ExitCode()
	case <-time.After(bound):
		t.Fatalf("the program was still running %v after the signal\nstdout:\n%s\nstderr:\n%s", bound, r.out.String(), r.err.String())
		return 0
	}
}

// groupAlive reports whether any process is in process group pgid, from the
// process table (ps), so no signal is sent to anything. A zombie (state Z) is dead:
// it has been killed and waits only for its parent or init to reap it, so it is not
// counted, and a killed group that lingers as zombies for a moment does not read as
// alive.
func groupAlive(t *testing.T, pgid int) bool {
	t.Helper()
	out, err := exec.Command("ps", "-A", "-o", "pgid=,stat=").Output() // #nosec G204 -- fixed arguments
	if err != nil {
		t.Skipf("ps is needed to read the process table: %v", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || strings.HasPrefix(f[1], "Z") {
			continue
		}
		if n, err := strconv.Atoi(f[0]); err == nil && n == pgid {
			return true
		}
	}
	return false
}

// groupRows returns the process table rows (pid, pgid, stat, command) of every
// process in process group pgid, one per line, for a failure message: it tells a
// survivor that is still running (a sleep in state S), one that is exiting, and a
// reused pid of another command apart. It reads only; no signal is sent. Zombies
// are included, since the reader wants the whole picture. When ps fails or the
// group has no rows, it says so instead.
func groupRows(pgid int) string {
	out, err := exec.Command("ps", "-A", "-o", "pid=,pgid=,stat=,command=").Output() // #nosec G204 -- fixed arguments
	if err != nil {
		return fmt.Sprintf("(ps failed: %v)", err)
	}
	var rows []string
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		if n, err := strconv.Atoi(f[1]); err == nil && n == pgid {
			rows = append(rows, strings.TrimSpace(line))
		}
	}
	if len(rows) == 0 {
		return "(no ps rows for the group)"
	}
	return strings.Join(rows, "\n")
}

// sleeperHook is the hook script of the signal tests: it saves its payload, records
// its pid (the pid of its process group's leader, since the runner starts it in a
// group of its own), starts a background child that would create `marker` 1 s later,
// reports `started`, and sleeps 30 s. $1 is the run's directory.
const sleeperHook = `#!/bin/sh
cat > "$1/payload.json"
echo $$ > "$1/pid"
( sleep 1; : > "$1/marker" ) &
echo started > "$1/started"
sleep 30
`

// TestSessionEndSignalKillsHookGroup: the built binary runs a session_end hook that
// starts a background child; SIGINT, SIGTERM and SIGHUP are each sent to the
// program (once the hook has started), and each time the program exits 130, 143 or
// 129, the hook's process group is gone when it has exited, and the child never
// writes its marker. The hook's payload carries reason `error`, which shows that
// p.Run returned (it failed on /dev/tty) and the program did not hang in it, and
// that the signal reached the exit tail's wrapper and not Bubble Tea's.
//
// Timing: the program must exit within 10 s of the signal. The mechanism needs well
// under 2 s (the runner's 500 ms WaitDelay and the 1 s WaitHookRuns grace), and the
// hook sleeps 30 s, so a missed kill fails the bound and cannot pass by luck. The
// marker check is made 1.5 s after exit; the child would have written it 1 s after
// the hook started, which was before the signal.
func TestSessionEndSignalKillsHookGroup(t *testing.T) {
	bin := builtKirsch(t)
	for _, tc := range []struct {
		name string
		sig  syscall.Signal
		code int
	}{
		{"SIGINT", syscall.SIGINT, 130},
		{"SIGTERM", syscall.SIGTERM, 143},
		{"SIGHUP", syscall.SIGHUP, 129},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := startHookRun(t, bin, sleeperHook)
			r.waitFor(t, "started")
			pidText, err := os.ReadFile(filepath.Join(r.dir, "pid")) // #nosec G304 -- the test's own temp file
			if err != nil {
				t.Fatal(err)
			}
			pgid, err := strconv.Atoi(strings.TrimSpace(string(pidText)))
			if err != nil {
				t.Fatalf("pid file %q: %v", pidText, err)
			}
			if !groupAlive(t, pgid) {
				t.Fatal("control: the hook's process group is not running before the signal")
			}

			if err := r.cmd.Process.Signal(tc.sig); err != nil {
				t.Fatalf("signal: %v", err)
			}
			if got := r.wait(t, 10*time.Second); got != tc.code {
				t.Errorf("exit status = %d, want %d\nstderr:\n%s", got, tc.code, r.err.String())
			}
			if groupAlive(t, pgid) {
				t.Errorf("the hook's process group was still running when the program had exited; ps rows (pid pgid stat command):\n%s", groupRows(pgid))
			}
			time.Sleep(1500 * time.Millisecond)
			if _, err := os.Stat(filepath.Join(r.dir, "marker")); err == nil {
				t.Error("the hook's background child survived and wrote its marker")
			}
			if strings.Contains(r.err.String(), "interrupted by") {
				t.Errorf("stderr has a line for the signal, want none: %q", r.err.String())
			}

			var payload struct {
				Event  string `json:"event"`
				Reason string `json:"reason"`
			}
			b, err := os.ReadFile(filepath.Join(r.dir, "payload.json")) // #nosec G304 -- the test's own temp file
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(b, &payload); err != nil {
				t.Fatalf("payload is not JSON: %v\n%s", err, b)
			}
			if payload.Event != "session_end" || payload.Reason != "error" {
				t.Errorf("payload event %q reason %q, want session_end and error", payload.Event, payload.Reason)
			}
		})
	}
}

// TestSessionStartSignalKillsHookGroup: the built binary runs a session_start hook
// that starts a background child and sleeps; SIGINT, SIGTERM and SIGHUP are each
// sent to the program once the hook has started. Each time the program exits 130,
// 143 or 129, the hook's process group is gone when it has exited, the child never
// writes its marker, and the hook's payload event is session_start (so the signal
// came during the start, before p.Run, and not in the exit tail). The hook runs
// before p.Run, so no terminal is needed.
//
// Timing is as in TestSessionEndSignalKillsHookGroup: a 10 s bound against a hook
// that sleeps 30 s, and the marker check 1.5 s after exit.
func TestSessionStartSignalKillsHookGroup(t *testing.T) {
	bin := builtKirsch(t)
	for _, tc := range []struct {
		name string
		sig  syscall.Signal
		code int
	}{
		{"SIGINT", syscall.SIGINT, 130},
		{"SIGTERM", syscall.SIGTERM, 143},
		{"SIGHUP", syscall.SIGHUP, 129},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := startEventHookRuns(t, bin, "session_start", hookScript{name: "sleeper", body: sleeperHook})
			r.waitFor(t, "started")
			pidText, err := os.ReadFile(filepath.Join(r.dir, "pid")) // #nosec G304 -- the test's own temp file
			if err != nil {
				t.Fatal(err)
			}
			pgid, err := strconv.Atoi(strings.TrimSpace(string(pidText)))
			if err != nil {
				t.Fatalf("pid file %q: %v", pidText, err)
			}
			if !groupAlive(t, pgid) {
				t.Fatal("control: the hook's process group is not running before the signal")
			}

			if err := r.cmd.Process.Signal(tc.sig); err != nil {
				t.Fatalf("signal: %v", err)
			}
			if got := r.wait(t, 10*time.Second); got != tc.code {
				t.Errorf("exit status = %d, want %d\nstderr:\n%s", got, tc.code, r.err.String())
			}
			if groupAlive(t, pgid) {
				t.Errorf("the hook's process group was still running when the program had exited; ps rows (pid pgid stat command):\n%s", groupRows(pgid))
			}
			time.Sleep(1500 * time.Millisecond)
			if _, err := os.Stat(filepath.Join(r.dir, "marker")); err == nil {
				t.Error("the hook's background child survived and wrote its marker")
			}
			if !strings.Contains(r.err.String(), "kirsch: running hook") {
				t.Errorf("stderr has no running-hook status line: %q", r.err.String())
			}

			var payload struct {
				Event   string `json:"event"`
				Resumed *bool  `json:"resumed"`
			}
			b, err := os.ReadFile(filepath.Join(r.dir, "payload.json")) // #nosec G304 -- the test's own temp file
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(b, &payload); err != nil {
				t.Fatalf("payload is not JSON: %v\n%s", err, b)
			}
			if payload.Event != "session_start" || payload.Resumed == nil || *payload.Resumed {
				t.Errorf("payload event %q resumed %v, want session_start and resumed false", payload.Event, payload.Resumed)
			}
		})
	}
}

// fakeStartApp stands in for the App in startSessionHooks' tests. RunSessionStart
// runs run, which a test makes return, or wait on ctx the way a killed hook does.
type fakeStartApp struct {
	ctx     context.Context
	hasHook bool
	run     func(ctx context.Context, status io.Writer) error
	waited  bool
	// warnings are the lines CollectWarnings' stop function returns: what the hooks'
	// warn lines would have been while RunSessionStart ran.
	warnings []string
}

// CollectWarnings stands in for the app's collector: its stop function returns the
// fake's warnings.
func (f *fakeStartApp) CollectWarnings() func() []string {
	return func() []string { return f.warnings }
}

func (f *fakeStartApp) RootContext() context.Context { return f.ctx }
func (f *fakeStartApp) HasSessionStartHook() bool    { return f.hasHook }
func (f *fakeStartApp) WaitHookRuns(time.Duration) bool {
	f.waited = true
	return true
}

func (f *fakeStartApp) RunSessionStart(ctx context.Context, status io.Writer) error {
	return f.run(ctx, status)
}

// TestStartSessionHooks: with no session_start hook nothing runs and no signal
// handling is installed; a hook failure that is not a signal is no error; a signal
// during the call returns a signalError with the signal's status, after the call has
// returned; and the root context ending is not mistaken for a signal.
func TestStartSessionHooks(t *testing.T) {
	t.Run("no hook", func(t *testing.T) {
		f := &fakeStartApp{ctx: context.Background(), run: func(context.Context, io.Writer) error {
			t.Error("RunSessionStart was called with no session_start hook")
			return nil
		}}
		installed := false
		sigs := func(parent context.Context) (context.Context, func() os.Signal, func()) {
			installed = true
			return parent, func() os.Signal { return nil }, func() {}
		}
		if err := startSessionHooks(f, io.Discard, sigs); err != nil {
			t.Errorf("error = %v, want none", err)
		}
		if installed {
			t.Error("signal handling was installed for a start with no session_start hook")
		}
	})
	t.Run("returns the call's error", func(t *testing.T) {
		want := errors.New("no session")
		f := &fakeStartApp{ctx: context.Background(), hasHook: true, run: func(context.Context, io.Writer) error { return want }}
		sigs, _, _ := cancelSignals(syscall.SIGINT)
		if err := startSessionHooks(f, io.Discard, sigs); !errors.Is(err, want) {
			t.Errorf("error = %v, want %v", err, want)
		}
	})
	for _, tc := range []struct {
		name string
		sig  syscall.Signal
		code int
	}{
		{"SIGINT", syscall.SIGINT, 130},
		{"SIGTERM", syscall.SIGTERM, 143},
		{"SIGHUP", syscall.SIGHUP, 129},
	} {
		t.Run("signal "+tc.name, func(t *testing.T) {
			sigs, signalNow, stopped := cancelSignals(tc.sig)
			returned := false
			f := &fakeStartApp{ctx: context.Background(), hasHook: true}
			f.run = func(ctx context.Context, _ io.Writer) error {
				signalNow()
				<-ctx.Done() // the runner's kill
				returned = true
				return nil
			}
			err := startSessionHooks(f, io.Discard, sigs)
			var se *signalError
			if !errors.As(err, &se) || exitStatus(err) != tc.code {
				t.Fatalf("error = %v (status %d), want a signalError with status %d", err, exitStatus(err), tc.code)
			}
			if !returned {
				t.Error("startSessionHooks returned before the session_start run had")
			}
			select {
			case <-stopped:
			default:
				t.Error("the signal handling was not stopped")
			}
		})
	}
	t.Run("root context ending is not a signal", func(t *testing.T) {
		root, cancel := context.WithCancel(context.Background())
		f := &fakeStartApp{ctx: root, hasHook: true, run: func(ctx context.Context, _ io.Writer) error {
			cancel()
			<-ctx.Done()
			return nil
		}}
		sigs, _, _ := cancelSignals(syscall.SIGINT)
		if err := startSessionHooks(f, io.Discard, sigs); err != nil {
			t.Errorf("error = %v, want none", err)
		}
	})
}

// TestTUIExitPrintsHookWarning: a session_end hook that fails on its own, with the
// TUI having stopped (here p.Run fails at once on /dev/tty), shows exactly one
// warning line on stderr, in the words of D7, before the error line that explains
// the exit; the exit status is the v0.3.0 one, 1. The line is printed only on the
// TUI path, where the stopped program drops the notice.
func TestTUIExitPrintsHookWarning(t *testing.T) {
	bin := builtKirsch(t)
	r := startHookRun(t, bin, "#!/bin/sh\ncat > /dev/null\necho refused >&2\nexit 3\n")
	if got := r.wait(t, 30*time.Second); got != 1 {
		t.Errorf("exit status = %d, want 1\nstderr:\n%s", got, r.err.String())
	}
	const want = `kirsch: hook "sleeper" (session_end) failed: exit status 3: refused`
	lines := strings.Split(strings.TrimSpace(r.err.String()), "\n")
	count := 0
	for _, l := range lines {
		if l == want {
			count++
		}
	}
	if count != 1 {
		t.Errorf("stderr has %d warning lines, want exactly 1:\n%s", count, r.err.String())
	}
	if n := len(lines); n < 2 || lines[0] != want || !strings.HasPrefix(lines[n-1], "kirsch: ") {
		t.Errorf("the warning is not before the exit error line:\n%s", r.err.String())
	}
}

// TestSignalPrintsWarningOfHookThatFailedOnItsOwn (W1, the Test plan's two-hook
// case): two session_end hooks, the first fails on its own (exit 3), the second is
// still running when SIGTERM arrives. The program exits 143 and stderr holds exactly
// one warning line, the first hook's, and none for the second, which the signal cut
// off. SIGTERM goes only to the process this test started, by its pid, once the
// second hook has reported that it started.
//
// Timing: the program must exit within 10 s of the signal; the mechanism needs well
// under 2 s, and the second hook sleeps 30 s.
func TestSignalPrintsWarningOfHookThatFailedOnItsOwn(t *testing.T) {
	bin := builtKirsch(t)
	r := startHookRuns(t, bin,
		hookScript{"first", "#!/bin/sh\ncat > /dev/null\necho refused >&2\nexit 3\n"},
		hookScript{"second", sleeperHook})
	r.waitFor(t, "started")
	if err := r.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal: %v", err)
	}
	if got := r.wait(t, 10*time.Second); got != 143 {
		t.Errorf("exit status = %d, want 143\nstderr:\n%s", got, r.err.String())
	}
	const want = `kirsch: hook "first" (session_end) failed: exit status 3: refused`
	count := 0
	for _, l := range strings.Split(r.err.String(), "\n") {
		if l == want {
			count++
		}
		if strings.Contains(l, `"second"`) {
			t.Errorf("a warning line for the hook the signal cut off: %q", l)
		}
	}
	if count != 1 {
		t.Errorf("stderr has %d warning lines for the first hook, want exactly 1:\n%s", count, r.err.String())
	}
}

// fakeEndApp stands in for the App in the exit tail's tests. Its EndSession runs
// end, so a test can make it return, wait on a gate, or block ignoring ctx the way
// a wait for opMu does.
type fakeEndApp struct {
	ctx context.Context

	mu       sync.Mutex
	calls    []string
	reasons  []string
	waitedOn []time.Duration
	// captured stands for the App's exit capture: addCaptured, and the lines
	// EndSession returns, are appended to it, as the real collectors are.
	captured []string

	end        func(ctx context.Context, reason string) []string
	waitHookFn func(bound time.Duration) bool
	// undoRunning is what UndoRunning reports: an /undo restore in progress.
	undoRunning bool
	// refused and endBlock are what Refused and EndBlockFailure report; nil for
	// neither latch nor failure.
	refused  *app.RefusedError
	endBlock *app.EndBlockError
	// undelivered is what UndeliveredNewLines reports: the /new lines from before the
	// capture began.
	undelivered []string
	// undeliveredItems, when set, is reported instead of undelivered: items in their
	// own order, read-only state included.
	undeliveredItems []app.NewLine
	// undoReadAfterEnd is set when UndoRunning was called after BeginEnd, which is
	// what makes its answer final (BeginEnd seals /undo).
	undoReadAfterEnd bool
}

// UndoRunning reports the fake's undoRunning. It records no call, so the call
// order the tests pin is unchanged; it notes whether BeginEnd came first.
func (f *fakeEndApp) UndoRunning() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == "BeginEnd" {
			f.undoReadAfterEnd = true
		}
	}
	return f.undoRunning
}

func (f *fakeEndApp) rec(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

// addCaptured adds a warning line to the fake's exit capture, as a hook that
// failed on its own would.
func (f *fakeEndApp) addCaptured(line string) {
	f.mu.Lock()
	f.captured = append(f.captured, line)
	f.mu.Unlock()
}

// Refused and EndBlockFailure report the fake's latch and session_end failure. They
// record no call, so the call order the tests pin is unchanged.
func (f *fakeEndApp) Refused() *app.RefusedError { return f.refused }

func (f *fakeEndApp) EndBlockFailure() *app.EndBlockError { return f.endBlock }

// UndeliveredNewLines reports the fake's undelivered lines. It records no call.
func (f *fakeEndApp) UndeliveredNewLines() []app.NewLine {
	if f.undeliveredItems != nil {
		return f.undeliveredItems
	}
	var out []app.NewLine
	for _, u := range f.undelivered {
		out = append(out, app.NewLine{Text: u})
	}
	return out
}

func (f *fakeEndApp) RootContext() context.Context { return f.ctx }
func (f *fakeEndApp) BeginEnd()                    { f.rec("BeginEnd") }
func (f *fakeEndApp) BeginWarningCapture()         { f.rec("BeginWarningCapture") }

func (f *fakeEndApp) CapturedWarnings() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.captured...)
}

func (f *fakeEndApp) EndSession(ctx context.Context, reason string) []string {
	f.rec("EndSession")
	f.mu.Lock()
	f.reasons = append(f.reasons, reason)
	f.mu.Unlock()
	// A fake with no end function returns no lines, like an app with nothing to say.
	var lines []string
	if f.end != nil {
		lines = f.end(ctx, reason)
	}
	for _, l := range lines {
		f.addCaptured(l)
	}
	return lines
}

func (f *fakeEndApp) WaitHookRuns(bound time.Duration) bool {
	f.rec("WaitHookRuns")
	f.mu.Lock()
	f.waitedOn = append(f.waitedOn, bound)
	f.mu.Unlock()
	if f.waitHookFn != nil {
		return f.waitHookFn(bound)
	}
	return true
}

// cancelSignals returns an exitSignals whose context the test ends by calling the
// returned function, reporting `sig` as the signal. stopped is closed when the exit
// tail calls stop, which a real run does to restore the default action.
func cancelSignals(sig os.Signal) (exitSignals, func(), <-chan struct{}) {
	stopped := make(chan struct{})
	ready := make(chan struct{}) // closed once the exit tail has asked for its context
	var cancel context.CancelFunc
	src := func(parent context.Context) (context.Context, func() os.Signal, func()) {
		ctx, c := context.WithCancel(parent)
		cancel = c
		close(ready)
		return ctx, func() os.Signal { return sig }, func() { c(); close(stopped) }
	}
	return src, func() { <-ready; cancel() }, stopped
}

// TestEndReasonFromRun: how p.Run ended gives the session_end reason (D3): a nil
// error with QuitReason `exit` or `cancel` gives those; a nil error with an empty
// one is `signal`; tea.ErrInterrupted is `interrupt`, also when wrapped; any other
// error is `error`, and wins over a QuitReason. A model with no QuitReason method,
// and a nil model, read as no reason.
func TestEndReasonFromRun(t *testing.T) {
	quit := func(reason string) tea.Model { return reasonModel{reason} }
	for _, tc := range []struct {
		name   string
		final  tea.Model
		runErr error
		want   string
	}{
		{"/quit", quit(tui.QuitExit), nil, app.EndReasonExit},
		{"double Ctrl+C", quit(tui.QuitCancel), nil, app.EndReasonCancel},
		{"empty reason, a SIGTERM QuitMsg", quit(""), nil, app.EndReasonSignal},
		{"model without a reason method", noReasonModel{}, nil, app.EndReasonSignal},
		{"nil model", nil, nil, app.EndReasonSignal},
		{"interrupted", quit(""), tea.ErrInterrupted, app.EndReasonInterrupt},
		{"interrupted, wrapped", quit(""), fmt.Errorf("run: %w", tea.ErrInterrupted), app.EndReasonInterrupt},
		{"interrupted beats a reason", quit(tui.QuitExit), tea.ErrInterrupted, app.EndReasonInterrupt},
		{"other error", quit(""), errors.New("could not open a new TTY"), app.EndReasonError},
		{"other error beats a reason", quit(tui.QuitExit), errors.New("boom"), app.EndReasonError},
		{"killed", nil, tea.ErrProgramKilled, app.EndReasonError},
	} {
		if got := endReason(tc.final, tc.runErr); got != tc.want {
			t.Errorf("%s: endReason = %q, want %q", tc.name, got, tc.want)
		}
	}

	// The real model: /quit and the double Ctrl+C give the reasons the TUI records.
	real := tui.New(tui.Options{})
	next, _ := real.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	next, cmd := next.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("the double Ctrl+C did not quit the real model")
	}
	if got := endReason(next, nil); got != app.EndReasonCancel {
		t.Errorf("endReason after the real double Ctrl+C = %q, want %q", got, app.EndReasonCancel)
	}
}

// reasonModel is a tea.Model that reports a QuitReason, standing in for the model
// p.Run returns.
type reasonModel struct{ reason string }

func (reasonModel) Init() tea.Cmd                         { return nil }
func (m reasonModel) Update(tea.Msg) (tea.Model, tea.Cmd) { return m, nil }
func (reasonModel) View() string                          { return "" }
func (m reasonModel) QuitReason() string                  { return m.reason }

// noReasonModel is a tea.Model with no QuitReason method.
type noReasonModel struct{}

func (noReasonModel) Init() tea.Cmd                       { return nil }
func (noReasonModel) Update(tea.Msg) (tea.Model, tea.Cmd) { return noReasonModel{}, nil }
func (noReasonModel) View() string                        { return "" }

// TestExitStatus: exitStatus gives 0 for nil, 1 for any error and for a failed
// doctor check, and 128 plus the signal for a signalError, also wrapped: SIGINT
// 130, SIGTERM 143, SIGHUP 129, any other signal 130.
func TestExitStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"nil", nil, 0},
		{"error", errors.New("x"), 1},
		{"doctor", errDoctorFailed, 1},
		{"SIGINT", &signalError{sig: syscall.SIGINT}, 130},
		{"SIGTERM", &signalError{sig: syscall.SIGTERM}, 143},
		{"SIGHUP", &signalError{sig: syscall.SIGHUP}, 129},
		{"other signal", &signalError{sig: syscall.SIGUSR1}, 130},
		{"wrapped", fmt.Errorf("run: %w", &signalError{sig: syscall.SIGTERM}), 143},
	} {
		if got := exitStatus(tc.err); got != tc.want {
			t.Errorf("%s: exitStatus = %d, want %d", tc.name, got, tc.want)
		}
	}
}

// TestEndTUIPrintsCapturedWarnings: the exit tail prints each captured warning line
// to stderr once, in order, after BeginEnd and EndSession, passes the reason, and
// returns the error p.Run gave unchanged. With no lines it prints nothing.
func TestEndTUIPrintsCapturedWarnings(t *testing.T) {
	f := &fakeEndApp{ctx: context.Background()}
	f.end = func(context.Context, string) []string { return []string{"one", "two"} }
	var stderr bytes.Buffer
	runErr := errors.New("from p.Run")
	got := endTUI(f, reasonModel{tui.QuitExit}, runErr, &stderr, notifyExitSignals)
	if got != runErr {
		t.Errorf("endTUI returned %v, want p.Run's error unchanged", got)
	}
	if want := "kirsch: one\nkirsch: two\n"; stderr.String() != want {
		t.Errorf("stderr = %q, want %q", stderr.String(), want)
	}
	// p.Run failed, so the reason is `error` whatever the model says.
	if strings.Join(f.calls, ",") != "BeginWarningCapture,BeginEnd,EndSession" || f.reasons[0] != app.EndReasonError {
		t.Errorf("calls %v reasons %v, want BeginWarningCapture, BeginEnd, then EndSession with reason error", f.calls, f.reasons)
	}

	f2 := &fakeEndApp{ctx: context.Background(), end: func(context.Context, string) []string { return nil }}
	stderr.Reset()
	if err := endTUI(f2, reasonModel{tui.QuitCancel}, nil, &stderr, notifyExitSignals); err != nil {
		t.Errorf("endTUI returned %v, want nil", err)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want nothing", stderr.String())
	}
	if f2.reasons[0] != app.EndReasonCancel {
		t.Errorf("reason = %q, want cancel", f2.reasons[0])
	}
	if len(f2.waitedOn) != 0 {
		t.Error("a normal return waited for hook runs")
	}
}

// TestEndTUISaysItWaitsForAnUndo (m8-d6 / m85-d4 review W1): when an /undo restore
// is running at the quit, the exit tail prints one `kirsch: ` line saying it is
// finishing the undo before EndSession is called, so the blank wait is explained;
// with none running it prints no such line.
func TestEndTUISaysItWaitsForAnUndo(t *testing.T) {
	var atEnd []string
	var stderr bytes.Buffer
	f := &fakeEndApp{ctx: context.Background(), undoRunning: true}
	f.end = func(context.Context, string) []string {
		atEnd = append(atEnd, stderr.String()) // what was on screen when EndSession began
		return nil
	}
	if err := endTUI(f, reasonModel{tui.QuitExit}, nil, &stderr, notifyExitSignals); err != nil {
		t.Fatalf("endTUI returned %v, want nil", err)
	}
	want := "kirsch: " + undoExitNotice + "\n"
	// The line makes no fixed-bound promise and names the escape hatch and its cost
	// (review 8-f, W2).
	for _, part := range []string{"finishing an undo before exiting", "Ctrl+C", "half done"} {
		if !strings.Contains(want, part) {
			t.Errorf("the notice %q lacks %q", want, part)
		}
	}
	if strings.Contains(want, "up to 2 minutes") {
		t.Errorf("the notice %q still states a fixed 2 minute bound", want)
	}
	if stderr.String() != want {
		t.Errorf("stderr = %q, want %q", stderr.String(), want)
	}
	if len(atEnd) != 1 || atEnd[0] != want {
		t.Errorf("stderr when EndSession began = %q, want the line already printed", atEnd)
	}
	// BeginEnd seals /undo, so the read must come after it: a restore that began
	// later would be refused, and one that began earlier is seen (review 8-f, W1/W2).
	if !f.undoReadAfterEnd {
		t.Error("UndoRunning was read before BeginEnd, so an undo could still begin after the read")
	}

	stderr.Reset()
	f2 := &fakeEndApp{ctx: context.Background(), end: func(context.Context, string) []string { return nil }}
	if err := endTUI(f2, reasonModel{tui.QuitExit}, nil, &stderr, notifyExitSignals); err != nil {
		t.Fatalf("endTUI returned %v, want nil", err)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q with no undo running, want nothing", stderr.String())
	}
}

// TestEndTUISaysItWaitsForAnUndoOnTheSignalPath (review 8-f, W2): with a restore
// running and EndSession blocked on opMu, the notice is printed once, before the
// wait; a signal then ends the wait and the exit tail returns the signal's status.
func TestEndTUISaysItWaitsForAnUndoOnTheSignalPath(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	f := &fakeEndApp{ctx: context.Background(), undoRunning: true}
	f.end = func(context.Context, string) []string {
		close(started)
		<-release
		return nil
	}
	sigs, signalNow, _ := cancelSignals(syscall.SIGINT)
	var stderr bytes.Buffer
	result := make(chan error, 1)
	go func() { result <- endTUI(f, reasonModel{tui.QuitExit}, nil, &stderr, sigs) }()
	<-started
	signalNow()
	var err error
	select {
	case err = <-result:
	case <-time.After(10 * time.Second):
		t.Fatal("a signal did not end the wait")
	}
	close(release)
	if exitStatus(err) != 130 {
		t.Errorf("exit status = %d, want 130", exitStatus(err))
	}
	if want := "kirsch: " + undoExitNotice + "\n"; stderr.String() != want {
		t.Errorf("stderr = %q, want the notice once: %q", stderr.String(), want)
	}
}

// TestEndSessionLockNotCancellable (2c-S): EndSession is blocked the way a wait for
// opMu is, which no context ends. A signal still ends the exit tail's wait: it
// returns a *signalError after WaitHookRuns(HookKillGrace), with the signal's exit
// status, while EndSession stays blocked. Released afterwards (after Close in a real
// run), EndSession goes on under the context that signal ended, and its hook then
// sees an ended context; the fake reports what it saw.
//
// The App half, that a released EndSession starts its hook under ended contexts and
// records it `cancelled`, is internal/app's TestEndSessionAfterCloseFailsHookAtOnce.
func TestEndSessionLockNotCancellable(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	sawEndedCtx := make(chan bool, 1)
	f := &fakeEndApp{ctx: context.Background()}
	f.end = func(ctx context.Context, _ string) []string {
		close(started)
		<-release // ignores ctx, as a sync.Mutex Lock does
		sawEndedCtx <- ctx.Err() != nil
		return nil
	}
	sigs, signalNow, stopped := cancelSignals(syscall.SIGTERM)

	result := make(chan error, 1)
	go func() { result <- endTUI(f, reasonModel{tui.QuitExit}, nil, &bytes.Buffer{}, sigs) }()
	<-started
	select {
	case err := <-result:
		t.Fatalf("the exit tail returned %v while EndSession was blocked and no signal had come", err)
	default:
	}

	signalNow()
	var err error
	select {
	case err = <-result:
	case <-time.After(10 * time.Second):
		t.Fatal("a signal did not end the wait for the blocked EndSession")
	}
	var se *signalError
	if !errors.As(err, &se) || exitStatus(err) != 143 {
		t.Errorf("exit tail returned %v (status %d), want a SIGTERM signalError with status 143", err, exitStatus(err))
	}
	select {
	case <-stopped:
	default:
		t.Error("the exit tail returned without calling stop, so the default signal action was not restored")
	}
	if len(f.waitedOn) != 1 || f.waitedOn[0] != app.HookKillGrace {
		t.Errorf("WaitHookRuns bounds = %v, want one wait of HookKillGrace", f.waitedOn)
	}

	close(release)
	select {
	case ended := <-sawEndedCtx:
		if !ended {
			t.Error("the released EndSession ran under a context that was not ended")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the blocked EndSession did not go on once released")
	}
}

// TestSignalWaitsForHookRunReturn (2d-W3): when the signal case fires, the exit
// tail does not return until WaitHookRuns has returned. The fake EndSession stands
// for hook.Run: it blocks until its context is done (the kill), and the fake
// WaitHookRuns stands for the record unit and blocks on a gate the test controls.
// The test ends the context, checks that the tail has not returned while the gate is
// closed, opens the gate, and checks that it returns after. No sleep decides the
// order: the check is a select with a default branch, made after the fake has
// reported that WaitHookRuns was entered. Like the Test plan entry, it never fails
// falsely, and catches a tail that does not wait with high probability, not
// certainty: a buggy tail may not have returned yet when the check runs.
func TestSignalWaitsForHookRunReturn(t *testing.T) {
	gate := make(chan struct{})
	waiting := make(chan struct{})
	f := &fakeEndApp{ctx: context.Background()}
	f.end = func(ctx context.Context, _ string) []string {
		<-ctx.Done() // the runner's kill
		return nil
	}
	f.waitHookFn = func(time.Duration) bool {
		close(waiting)
		<-gate
		return true
	}
	sigs, signalNow, _ := cancelSignals(syscall.SIGINT)

	result := make(chan error, 1)
	go func() { result <- endTUI(f, reasonModel{tui.QuitExit}, nil, &bytes.Buffer{}, sigs) }()
	signalNow()
	select {
	case <-waiting:
	case <-time.After(10 * time.Second):
		t.Fatal("the exit tail never waited for the hook runs after the signal")
	}
	select {
	case err := <-result:
		t.Fatalf("the exit tail returned %v before the hook run's return was recorded", err)
	default:
	}
	close(gate)
	select {
	case err := <-result:
		if exitStatus(err) != 130 {
			t.Errorf("status = %d, want 130 (%v)", exitStatus(err), err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the exit tail did not return once the hook run had returned")
	}
}

// TestSignalPathPrintsCapturedWarnings (W1): a line the exit capture already holds
// (a hook that failed on its own) is printed when a signal ends the exit tail, once,
// before the *signalError is returned, although EndSession never returned it. The
// same holds when the signal arrives just as EndSession returns: the line the call
// produced is already in the capture. The fake EndSession adds a line to the
// capture before the signal, so neither case depends on an ordering race.
func TestSignalPathPrintsCapturedWarnings(t *testing.T) {
	for _, tc := range []struct {
		name  string
		end   func(f *fakeEndApp, signalNow func()) func(context.Context, string) []string
		wants string
	}{
		{"signal while EndSession runs", func(f *fakeEndApp, signalNow func()) func(context.Context, string) []string {
			return func(ctx context.Context, _ string) []string {
				signalNow()
				<-ctx.Done() // the second hook, cut off: it adds no line
				return nil
			}
		}, "kirsch: first failed\n"},
		{"signal as EndSession returns", func(f *fakeEndApp, signalNow func()) func(context.Context, string) []string {
			return func(ctx context.Context, _ string) []string {
				f.addCaptured("last failed")
				signalNow()
				<-ctx.Done()
				return nil
			}
		}, "kirsch: first failed\nkirsch: last failed\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeEndApp{ctx: context.Background()}
			f.addCaptured("first failed")
			sigs, signalNow, _ := cancelSignals(syscall.SIGINT)
			f.end = tc.end(f, signalNow)
			var stderr bytes.Buffer
			err := endTUI(f, reasonModel{tui.QuitExit}, nil, &stderr, sigs)
			var se *signalError
			if !errors.As(err, &se) || exitStatus(err) != 130 {
				t.Errorf("exit tail returned %v (status %d), want a SIGINT signalError", err, exitStatus(err))
			}
			if stderr.String() != tc.wants {
				t.Errorf("stderr = %q, want %q", stderr.String(), tc.wants)
			}
		})
	}
}

// TestQuitCaptureFilter (W2): the program filter starts the exit capture when a
// QuitMsg or an InterruptMsg passes it, and for no other message, and it returns
// every message unchanged.
func TestQuitCaptureFilter(t *testing.T) {
	for _, tc := range []struct {
		name string
		msg  tea.Msg
		want int
	}{
		{"quit", tea.QuitMsg{}, 1},
		{"interrupt", tea.InterruptMsg{}, 1},
		{"key", tea.KeyMsg{Type: tea.KeyCtrlC}, 0},
		{"nil", nil, 0},
	} {
		f := &fakeEndApp{ctx: context.Background()}
		if got := quitCaptureFilter(f)(nil, tc.msg); !reflect.DeepEqual(got, tc.msg) {
			t.Errorf("%s: the filter returned %v, want the message unchanged", tc.name, got)
		}
		if n := len(f.calls); n != tc.want {
			t.Errorf("%s: BeginWarningCapture called %d times, want %d", tc.name, n, tc.want)
		}
	}
}

// fakeHeadlessEnd stands in for the App in the headless EndSession wiring's tests.
type fakeHeadlessEnd struct {
	end   func(ctx context.Context, reason string) []string
	bound time.Duration
	// onWait, when set, runs inside WaitHookRuns, where a hook run would still be
	// going if the seam had not ended its context.
	onWait func()
	// endBlock is what EndBlockFailure returns (nil for none) and hasBlock what
	// HasBlockSessionEndHook reports. Both are set before the seam runs, and the
	// test may change endBlock later under mu to stand for a late store.
	endBlock *app.EndBlockError
	hasBlock bool

	mu         sync.Mutex
	calls      []string
	blockReads int // how often EndBlockFailure was called
}

func (f *fakeHeadlessEnd) rec(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

// EndBlockFailure counts the read and returns endBlock. It is not in calls, so the
// call-list assertions of the older tests do not change.
func (f *fakeHeadlessEnd) EndBlockFailure() *app.EndBlockError {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blockReads++
	return f.endBlock
}

// HasBlockSessionEndHook reports hasBlock. Like a configuration read it is not in
// calls.
func (f *fakeHeadlessEnd) HasBlockSessionEndHook() bool { return f.hasBlock }

func (f *fakeHeadlessEnd) EndSession(ctx context.Context, reason string) []string {
	f.rec("EndSession:" + reason)
	return f.end(ctx, reason)
}
func (f *fakeHeadlessEnd) EndBound() time.Duration { return f.bound }
func (f *fakeHeadlessEnd) CancelRoot()             { f.rec("CancelRoot") }
func (f *fakeHeadlessEnd) WaitHookRuns(time.Duration) bool {
	f.rec("WaitHookRuns")
	if f.onWait != nil {
		f.onWait()
	}
	return true
}

// TestHeadlessEndSessionWaits (D13, A4): kirsch run's EndSession seam waits for
// App.EndSession to return, with the reason drive gave and the context it gave, and
// drops the returned warning lines (the frontend delivered them already). While
// EndSession is held on a gate the seam has not returned; it returns once the gate
// opens, and does not cancel the root or wait for the hook runs on that path.
func TestHeadlessEndSessionWaits(t *testing.T) {
	gate := make(chan struct{})
	entered := make(chan struct{})
	f := &fakeHeadlessEnd{bound: time.Minute}
	f.end = func(context.Context, string) []string {
		close(entered)
		<-gate
		return []string{"hook failed"}
	}
	done := make(chan struct{})
	go func() {
		headlessEndSession(f)(context.Background(), "cancel")
		close(done)
	}()
	<-entered
	select {
	case <-done:
		t.Fatal("the seam returned while EndSession was still running")
	default:
	}
	close(gate)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the seam did not return once EndSession had")
	}
	if got := strings.Join(f.calls, ","); got != "EndSession:cancel" {
		t.Errorf("calls = %q, want only EndSession with reason cancel", got)
	}
}

// TestHeadlessEndSessionBounds: when EndSession outlasts the bound (EndBound plus
// HookKillGrace), or a second signal has cancelled the context and the hook still
// has not returned HookKillGrace later, the seam cancels the root and waits for the
// hook runs, then returns without waiting any longer for EndSession.
//
// Timing: each case takes about HookKillGrace (1 s) by design. The upper bound on
// each is 10 s, far above the mechanism's 1 s, since EndSession never returns.
func TestHeadlessEndSessionBounds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool
	}{{"bound runs out", false}, {"second signal", true}} {
		t.Run(tc.name, func(t *testing.T) {
			stuck := make(chan struct{})
			t.Cleanup(func() { close(stuck) })
			f := &fakeHeadlessEnd{bound: 0}
			f.end = func(context.Context, string) []string {
				<-stuck
				return nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				f.bound = time.Minute // so only the context can end the first wait
				cancel()
			}
			done := make(chan struct{})
			go func() {
				headlessEndSession(f)(ctx, "exit")
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the seam did not give up on a stuck EndSession")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if got := strings.Join(f.calls, ","); got != "EndSession:exit,CancelRoot,WaitHookRuns" {
				t.Errorf("calls = %q, want EndSession, then CancelRoot, then WaitHookRuns", got)
			}
		})
	}
}

// TestHeadlessEndSessionBoundEndsHookContext (W3): when the bound runs out, the
// context the seam gave EndSession is ended, so a session_end hook that is running
// is killed and one that has not started (EndSession is blocked on opMu, which no
// context ends) finds an ended context when it goes on and does not start. The
// context is a child of drive's, not of the App's root, which is why the root cancel
// alone would not reach it. On a normal return the context is not ended while
// EndSession runs. The fake reports what ctx looked like at the point the hook
// would start, after the seam has returned.
//
// Timing: the seam takes about HookKillGrace (1 s) on the bound path, and each wait
// is bounded by 10 s.
func TestHeadlessEndSessionBoundEndsHookContext(t *testing.T) {
	t.Run("bound runs out", func(t *testing.T) {
		release := make(chan struct{})
		sawEnded := make(chan bool, 1)
		given := make(chan context.Context, 1)
		endedAtWait := make(chan bool, 1)
		f := &fakeHeadlessEnd{bound: 0}
		f.end = func(ctx context.Context, _ string) []string {
			given <- ctx
			<-release // blocked on opMu: ignores ctx
			sawEnded <- ctx.Err() != nil
			return nil
		}
		// A running hook is killed by its context ending, which has to happen before
		// the seam waits for the runs, not only when it returns.
		f.onWait = func() { endedAtWait <- (<-given).Err() != nil }
		done := make(chan struct{})
		go func() {
			headlessEndSession(f)(context.Background(), "exit")
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the seam did not give up on a stuck EndSession")
		}
		if !<-endedAtWait {
			t.Error("the hook context was not ended when the seam waited for the hook runs")
		}
		close(release)
		select {
		case ended := <-sawEnded:
			if !ended {
				t.Error("the released EndSession's hook context was not ended after the seam gave up")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the blocked EndSession did not go on once released")
		}
	})
	t.Run("normal return", func(t *testing.T) {
		f := &fakeHeadlessEnd{bound: time.Minute}
		duringRun := make(chan bool, 1)
		f.end = func(ctx context.Context, _ string) []string {
			duringRun <- ctx.Err() != nil
			return nil
		}
		headlessEndSession(f)(context.Background(), "exit")
		if <-duringRun {
			t.Error("the hook context was ended while EndSession ran on a normal path")
		}
	})
}

// TestHeadlessEndSessionReportsBlock (m85-d9 step B, design 2.6): the seam says
// whether a `block` session_end hook failed. Where EndSession returned (normally, or
// inside the second signal's grace) it is EndBlockFailure() != nil, read once. Where
// the bound ran out it never calls EndBlockFailure, which a still-running EndSession
// could store to later, and answers HasBlockSessionEndHook() instead; EndSession is
// then released after the seam returned and stores a failure, and the answer given
// does not change. The controls are a nil failure (false) and a bound path whose
// HasBlockSessionEndHook is false while a failure is stored anyway (false: the stored
// value is not read), which fails if the bound path reads EndBlockFailure.
//
// Timing: the bound path takes about HookKillGrace (1 s) by design; each wait is
// bounded by 10 s.
func TestHeadlessEndSessionReportsBlock(t *testing.T) {
	failure := &app.EndBlockError{Hook: "gate", Reason: "exit status 3"}

	t.Run("returned", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			fail *app.EndBlockError
			want bool
		}{{"failure set", failure, true}, {"no failure (control)", nil, false}} {
			f := &fakeHeadlessEnd{bound: time.Minute, endBlock: tc.fail}
			f.end = func(context.Context, string) []string { return nil }
			if got := headlessEndSession(f)(context.Background(), "exit"); got != tc.want {
				t.Errorf("%s: the seam returned %v, want %v", tc.name, got, tc.want)
			}
			if f.blockReads != 1 {
				t.Errorf("%s: EndBlockFailure read %d times, want 1", tc.name, f.blockReads)
			}
		}
	})

	t.Run("returned inside the second signal's grace", func(t *testing.T) {
		f := &fakeHeadlessEnd{bound: time.Minute, endBlock: failure}
		f.end = func(ctx context.Context, _ string) []string {
			<-ctx.Done() // the second signal kills the hook; the call returns at once
			return nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if !headlessEndSession(f)(ctx, "cancel") {
			t.Error("a failure stored by an EndSession that returned in the grace was lost")
		}
		if got := strings.Join(f.calls, ","); strings.Contains(got, "CancelRoot") {
			t.Errorf("calls = %q: the root was cancelled although EndSession returned", got)
		}
	})

	t.Run("bound runs out", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			hasBlock bool
			want     bool
		}{{"block hook configured", true, true}, {"no block hook (control)", false, false}} {
			t.Run(tc.name, func(t *testing.T) {
				release := make(chan struct{})
				stored := make(chan struct{})
				f := &fakeHeadlessEnd{bound: 0, hasBlock: tc.hasBlock}
				f.end = func(context.Context, string) []string {
					<-release // blocked on opMu: ignores its context
					f.mu.Lock()
					f.endBlock = failure // the late store the seam must not depend on
					f.mu.Unlock()
					close(stored)
					return nil
				}
				got := make(chan bool, 1)
				go func() { got <- headlessEndSession(f)(context.Background(), "exit") }()
				var result bool
				select {
				case result = <-got:
				case <-time.After(10 * time.Second):
					t.Fatal("the seam did not give up on a stuck EndSession")
				}
				f.mu.Lock()
				reads := f.blockReads
				f.mu.Unlock()
				if reads != 0 {
					t.Errorf("EndBlockFailure was read %d times on the bound path, want none", reads)
				}
				if result != tc.want {
					t.Errorf("the seam returned %v, want %v", result, tc.want)
				}
				close(release)
				select {
				case <-stored:
				case <-time.After(10 * time.Second):
					t.Fatal("the blocked EndSession did not go on once released")
				}
			})
		}
	})
}
