package hook

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// moduleRoot walks up from the test's working directory to the directory that
// holds go.mod, where testdata/hooks lives. It deliberately copies the helper in
// internal/config/key_coverage_test.go, because helpers in a _test file cannot
// be imported from another package.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

// script returns the path of a fake hook in testdata/hooks. The fake hooks are
// started as ["sh", script, args...], so they need no executable bit.
func script(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join(moduleRoot(t), "testdata", "hooks", name)
}

// spec builds a Spec that runs a fake hook through sh in dir, with just PATH in
// its environment so the fake hooks can find their tools.
func spec(t *testing.T, dir string, timeout time.Duration, name string, args ...string) Spec {
	t.Helper()
	return Spec{
		Argv:    append([]string{"sh", script(t, name)}, args...),
		Dir:     dir,
		Timeout: timeout,
		Environ: []string{"PATH=" + os.Getenv("PATH")},
	}
}

// readFile returns the content of path, failing the test if it cannot be read.
func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- a path inside the test's own temp dir
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// exists reports whether path exists.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestRunStdinWrittenThenClosed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out := filepath.Join(dir, "stdin.txt")
	payload := []byte("{\"version\":1}\nsecond line\n")

	// record.sh runs "cat", which returns only when stdin reaches EOF, so a clean
	// run is itself the proof that the pipe was closed after the write.
	res := Run(context.Background(), spec(t, dir, 10*time.Second, "record.sh", out),
		Input{Event: "patch_applied", SessionID: "s1", Payload: payload})

	if res.Failure != FailNone || res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("run = %+v, want a clean run", res)
	}
	if got := readFile(t, out); got != string(payload) {
		t.Errorf("hook read %q, want %q", got, payload)
	}
	if res.Duration <= 0 {
		t.Errorf("Duration = %v, want above zero", res.Duration)
	}
}

func TestRunHookThatIgnoresStdin(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Larger than any pipe buffer, so the write is still pending when the hook
	// exits and fails with a broken pipe, which must not fail the run.
	payload := bytes.Repeat([]byte("x"), 4<<20)

	res := Run(context.Background(), spec(t, dir, 10*time.Second, "nostdin.sh"),
		Input{Event: "patch_applied", SessionID: "s1", Payload: payload})

	if res.Failure != FailNone || res.ExitCode != 0 {
		t.Fatalf("run = %+v, want a clean run", res)
	}
}

func TestRunWorkingDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	want, err := filepath.EvalSymlinks(dir) // the hook prints the resolved path
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	out := filepath.Join(dir, "cwd.txt")

	res := Run(context.Background(), spec(t, dir, 10*time.Second, "cwd.sh", out), Input{})

	if res.Failure != FailNone {
		t.Fatalf("run = %+v", res)
	}
	if got := strings.TrimSpace(readFile(t, out)); got != want {
		t.Errorf("hook ran in %q, want %q", got, want)
	}
}

// TestRunNoShell passes shell metacharacters as argv elements to a real binary
// and checks they come back byte for byte, and that none of them ran.
func TestRunNoShell(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	args := []string{
		"a;touch semicolon.marker",
		"$(touch subst.marker)",
		"`touch backtick.marker`",
		"x && touch and.marker",
		"> redirect.marker",
		"*",
		"has space",
	}
	res := Run(context.Background(), Spec{
		Argv:    append([]string{"printf", "%s\\n"}, args...),
		Dir:     dir,
		Timeout: 10 * time.Second,
		// No PATH here on purpose: argv[0] is found on Kirsch's own PATH, not on
		// the hook's.
		Environ: nil,
	}, Input{})

	if res.Failure != FailNone {
		t.Fatalf("run = %+v", res)
	}
	want := strings.Join(args, "\n") + "\n"
	if got := string(res.Stdout); got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("hook left files behind: %v", entries)
	}
}

func TestRunNonZeroExit(t *testing.T) {
	t.Parallel()
	res := Run(context.Background(), spec(t, t.TempDir(), 10*time.Second, "fail.sh"), Input{})

	if res.Failure != FailExit || res.ExitCode != 3 {
		t.Fatalf("run = %+v, want FailExit with exit code 3", res)
	}
	var exitErr *exec.ExitError
	if !errors.As(res.Err, &exitErr) {
		t.Errorf("Err = %v, want an *exec.ExitError", res.Err)
	}
	if got := string(res.Stderr); got != "hook refused\n" {
		t.Errorf("stderr = %q", got)
	}
}

func TestRunStartErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cases := []struct {
		name     string
		spec     Spec
		wantIs   error // checked with errors.Is when non-nil
		wantText string
	}{
		{
			name:   "missing binary",
			spec:   Spec{Argv: []string{"kirsch-no-such-hook-binary"}, Dir: dir, Timeout: time.Second},
			wantIs: exec.ErrNotFound,
		},
		{
			name:   "missing relative binary",
			spec:   Spec{Argv: []string{"./no-such-hook"}, Dir: dir, Timeout: time.Second},
			wantIs: os.ErrNotExist,
		},
		{
			name: "missing directory",
			spec: Spec{
				Argv: []string{"printf", "x"}, Dir: filepath.Join(dir, "absent"),
				Timeout: time.Second,
			},
		},
		{
			name:     "empty argv",
			spec:     Spec{Dir: dir, Timeout: time.Second},
			wantText: "argv is empty",
		},
		{
			name:     "empty program",
			spec:     Spec{Argv: []string{""}, Dir: dir, Timeout: time.Second},
			wantText: "argv is empty",
		},
		{
			name:     "no directory",
			spec:     Spec{Argv: []string{"printf", "x"}, Timeout: time.Second},
			wantText: "no working directory",
		},
		{
			name:     "relative directory",
			spec:     Spec{Argv: []string{"printf", "x"}, Dir: "relative/dir", Timeout: time.Second},
			wantText: "not absolute",
		},
		{
			name:     "no timeout",
			spec:     Spec{Argv: []string{"printf", "x"}, Dir: dir},
			wantText: "must be above zero",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := Run(context.Background(), tc.spec, Input{})
			if res.Failure != FailStart || res.ExitCode != -1 || res.Err == nil {
				t.Fatalf("run = %+v, want FailStart, exit code -1 and an error", res)
			}
			if tc.wantIs != nil && !errors.Is(res.Err, tc.wantIs) {
				t.Errorf("Err = %v, want it to wrap %v", res.Err, tc.wantIs)
			}
			if tc.wantText != "" && !strings.Contains(res.Err.Error(), tc.wantText) {
				t.Errorf("Err = %q, want text %q", res.Err, tc.wantText)
			}
		})
	}
}

func TestRunEnvironment(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out := filepath.Join(dir, "env.txt")
	s := spec(t, dir, 10*time.Second, "env.sh", out)
	s.Environ = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=/home/someone",
		"KEEP_ME=kept",
		"DATABASE_URL=scheme://user:pw@host/db", // fits no rule, so it is kept
		"MODEL_PROVIDER_VAR=removed-by-name",
		"some_token=removed",
		"SOME_SECRET=removed",
		"SOME_API_KEY_ID=removed",
		"SOME_PASSWORD=removed",
		"SOME_CREDENTIALS=removed",
		"SOME_APIKEY=removed",
		"AWS_REGION=removed",
		"KIRSCH_EVENT=stale",
		"KIRSCH_SESSION_ID=stale",
		"KIRSCH_EXTRA=removed",
	}
	s.KeyVars = []string{"model_provider_var"} // matched case-insensitively

	res := Run(context.Background(), s, Input{Event: "command_finished", SessionID: "sess-42"})
	if res.Failure != FailNone {
		t.Fatalf("run = %+v", res)
	}

	got := map[string]string{}
	for _, line := range strings.Split(readFile(t, out), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			got[name] = value
		}
	}
	for _, name := range []string{
		"MODEL_PROVIDER_VAR", "some_token", "SOME_SECRET", "SOME_API_KEY_ID",
		"SOME_PASSWORD", "SOME_CREDENTIALS", "SOME_APIKEY", "AWS_REGION", "KIRSCH_EXTRA",
	} {
		if v, ok := got[name]; ok {
			t.Errorf("hook inherited %s=%s, want it removed", name, v)
		}
	}
	for name, want := range map[string]string{
		"KEEP_ME":           "kept",
		"HOME":              "/home/someone",
		"DATABASE_URL":      "scheme://user:pw@host/db",
		"KIRSCH_EVENT":      "command_finished",
		"KIRSCH_SESSION_ID": "sess-42",
	} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
}

// TestRunNilEnvironIsEmpty pins that a Spec with no Environ does not fall back
// to the process environment.
func TestRunNilEnvironIsEmpty(t *testing.T) {
	// The canary's name must fit no ScrubEnv rule (not KIRSCH_, no secret-like
	// word), or the scrub would hide a fallback to os.Environ() placed before it.
	t.Setenv("HOOKTEST_CANARY", "present")
	res := Run(context.Background(), Spec{
		Argv:    []string{"sh", "-c", "printf %s \"${HOOKTEST_CANARY-unset}\""},
		Dir:     t.TempDir(),
		Timeout: 10 * time.Second,
	}, Input{})
	if res.Failure != FailNone {
		t.Fatalf("run = %+v", res)
	}
	if got := string(res.Stdout); got != "unset" {
		t.Errorf("hook saw %q, want the variable unset", got)
	}
}

func TestRunOutputCaps(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cases := []struct {
		name       string
		script     string
		size       int
		wantLen    int
		wantCut    bool
		fromStdout bool
		letter     byte
	}{
		{"stdout exactly at the cap", "big_stdout.sh", MaxStdout, MaxStdout, false, true, 'a'},
		{"stdout one byte over", "big_stdout.sh", MaxStdout + 1, MaxStdout, true, true, 'a'},
		{"stderr exactly at the cap", "big_stderr.sh", MaxStderr, MaxStderr, false, false, 'b'},
		{"stderr one byte over", "big_stderr.sh", MaxStderr + 1, MaxStderr, true, false, 'b'},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := Run(context.Background(),
				spec(t, dir, 10*time.Second, tc.script, strconv.Itoa(tc.size)), Input{})
			if res.Failure != FailNone {
				t.Fatalf("run = %+v", res)
			}
			kept, cut, other, otherCut := res.Stdout, res.StdoutTruncated, res.Stderr, res.StderrTruncated
			if !tc.fromStdout {
				kept, cut, other, otherCut = res.Stderr, res.StderrTruncated, res.Stdout, res.StdoutTruncated
			}
			if len(kept) != tc.wantLen || cut != tc.wantCut {
				t.Errorf("kept %d bytes, truncated=%v; want %d bytes, truncated=%v",
					len(kept), cut, tc.wantLen, tc.wantCut)
			}
			if !bytes.Equal(kept, bytes.Repeat([]byte{tc.letter}, tc.wantLen)) {
				t.Error("kept bytes are not the first bytes the hook wrote")
			}
			if len(other) != 0 || otherCut {
				t.Errorf("the other stream holds %d bytes, truncated=%v; want none", len(other), otherCut)
			}
		})
	}
}

// TestRunNoisyHookIsNotBlocked has a hook write far past both caps. The writers
// drain the pipes, so the hook is neither blocked nor killed for it.
func TestRunNoisyHookIsNotBlocked(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := spec(t, dir, 20*time.Second, "big_stdout.sh", strconv.Itoa(8<<20))
	// The stderr variant has to be a second process; run both in turn.
	res := Run(context.Background(), s, Input{})
	if res.Failure != FailNone || !res.StdoutTruncated || len(res.Stdout) != MaxStdout {
		t.Errorf("stdout run = failure %q, truncated %v, %d bytes", res.Failure, res.StdoutTruncated, len(res.Stdout))
	}
	res = Run(context.Background(), spec(t, dir, 20*time.Second, "big_stderr.sh", strconv.Itoa(8<<20)), Input{})
	if res.Failure != FailNone || !res.StderrTruncated || len(res.Stderr) != MaxStderr {
		t.Errorf("stderr run = failure %q, truncated %v, %d bytes", res.Failure, res.StderrTruncated, len(res.Stderr))
	}
}

// waitPastMarkerDelay sleeps until the background child of sleep.sh (which would
// write its marker 1 s after it started) has had every chance to do so.
func waitPastMarkerDelay(began time.Time) {
	if rest := 1800*time.Millisecond - time.Since(began); rest > 0 {
		time.Sleep(rest)
	}
}

func TestRunTimeoutKillsProcessGroup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	timeout := 300 * time.Millisecond

	began := time.Now()
	res := Run(context.Background(), spec(t, dir, timeout, "sleep.sh", marker), Input{})
	elapsed := time.Since(began)

	if res.Failure != FailTimeout || res.ExitCode != -1 || !errors.Is(res.Err, context.DeadlineExceeded) {
		t.Fatalf("run = %+v, want FailTimeout", res)
	}
	// The hook sleeps 30 s. Returning near the timeout shows it was killed, and
	// not waited for; the bound is loose for a loaded runner.
	if elapsed < timeout || elapsed > 5*time.Second {
		t.Errorf("Run took %v, want about %v", elapsed, timeout)
	}
	waitPastMarkerDelay(began)
	if exists(marker) {
		t.Error("the background child outlived the kill and wrote its marker")
	}
}

func TestRunCancelKillsProcessGroup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(300*time.Millisecond, cancel)

	began := time.Now()
	res := Run(ctx, spec(t, dir, 30*time.Second, "sleep.sh", marker), Input{})
	elapsed := time.Since(began)

	if res.Failure != FailCancelled || res.ExitCode != -1 || !errors.Is(res.Err, context.Canceled) {
		t.Fatalf("run = %+v, want FailCancelled", res)
	}
	if elapsed > 5*time.Second {
		t.Errorf("Run took %v after the cancel", elapsed)
	}
	waitPastMarkerDelay(began)
	if exists(marker) {
		t.Error("the background child outlived the cancel and wrote its marker")
	}
}

// TestRunExitedHookIsNotGradedByDrainTimeout pins that a deadline ending inside
// the wait for pipes, after the hook has exited on its own, does not turn its
// own result into a timeout. orphan.sh exits at once and leaves a child holding
// the pipes for 2 s; the timeout ends inside the 500 ms drain, so Cancel never
// runs.
//
// The timeout must fall in the window between the hook's exit (e, a few
// milliseconds after the start) and the end of the drain (e + 500 ms). A timeout
// that is too short fires before sh has started, exited and been reaped, and the
// test fails although the code is right; one that is too long outlasts the drain,
// and the test then passes without testing the case. 300 ms leaves a margin of
// about 300 ms on the first side (sh may take that long to start, exit and be
// reaped on a loaded runner) and about 200 ms on the second, which can only make
// the test pass vacuously, never fail.
func TestRunExitedHookIsNotGradedByDrainTimeout(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		args         []string
		wantFailure  Failure
		wantExitCode int
	}{
		{"exit 0", nil, FailNone, 0},
		{"exit 4", []string{"4"}, FailExit, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := Run(context.Background(),
				spec(t, t.TempDir(), 300*time.Millisecond, "orphan.sh", tc.args...), Input{})
			if res.Failure != tc.wantFailure || res.ExitCode != tc.wantExitCode {
				t.Fatalf("run = %+v, want failure %q and exit code %d", res, tc.wantFailure, tc.wantExitCode)
			}
		})
	}
}

// TestRunContextDeadlineIsCancelled pins that an expired deadline on the
// caller's own context is a cancel, not the hook's timeout.
func TestRunContextDeadlineIsCancelled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	res := Run(ctx, spec(t, t.TempDir(), 30*time.Second, "sleep.sh", filepath.Join(t.TempDir(), "m")), Input{})

	if res.Failure != FailCancelled || !errors.Is(res.Err, context.DeadlineExceeded) {
		t.Fatalf("run = %+v, want FailCancelled", res)
	}
}

func TestRunAlreadyCancelledContextStartsNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out := filepath.Join(dir, "stdin.txt")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res := Run(ctx, spec(t, dir, 10*time.Second, "record.sh", out), Input{Payload: []byte("x")})

	if res.Failure != FailCancelled {
		t.Fatalf("run = %+v, want FailCancelled", res)
	}
	if exists(out) {
		t.Error("the hook ran although its context was already done")
	}
}
