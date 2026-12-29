// Package hook runs one configured hook command and reports what happened.
//
// It is a leaf: it imports no package of ours (internal/arch enforces that), so
// it knows nothing of sessions, policy, config or the UI, and nothing a hook
// prints can reach them from here. The caller, the app's hook host, decides
// which hooks run, builds the payload, picks the context and reads the Result.
//
// A hook is started as an argv with no shell, in a given directory, with a
// scrubbed environment (see ScrubEnv). The payload is written to its stdin,
// which is then closed. A timeout and the caller's context both end the run by
// killing the hook's whole process group. Output is read into capped buffers so
// a noisy hook can neither block on a full pipe nor use unbounded memory.
package hook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"time"
)

const (
	// MaxStdout is the most stdout bytes a Result keeps (64 KiB).
	MaxStdout = 64 * 1024
	// MaxStderr is the most stderr bytes a Result keeps (16 KiB).
	MaxStderr = 16 * 1024

	// waitDelay bounds the wait for output pipes that a descendant of the hook
	// still holds open after the hook itself has exited or been killed, the same
	// bound RunCommand uses.
	waitDelay = 500 * time.Millisecond
)

// Failure says how a run failed. The zero value is not used: a run that did not
// fail reports FailNone.
type Failure string

// The failure kinds of a Result. Run sets the first five. FailOutput and
// FailJSON exist for the caller: Run does not know whether stdout is read for
// this event, or whether it parsed as JSON, so it leaves both to the caller.
const (
	// FailNone means the hook started and exited with status 0.
	FailNone Failure = "none"
	// FailStart means the process could not be started: the run was refused
	// (bad Spec, unsupported OS), the binary was not found, or the directory
	// was missing.
	FailStart Failure = "start"
	// FailExit means the hook exited non-zero, or was ended by a signal that
	// neither the timeout nor the caller's context sent.
	FailExit Failure = "exit"
	// FailTimeout means Spec.Timeout expired and the process group was killed.
	FailTimeout Failure = "timeout"
	// FailCancelled means the caller's context ended the run, and the process
	// group was killed.
	FailCancelled Failure = "cancelled"
	// FailOutput is set by a caller that reads stdout when Result.StdoutTruncated
	// is true.
	FailOutput Failure = "output"
	// FailJSON is set by a caller whose stdout parse failed.
	FailJSON Failure = "json"
)

// Spec says what to run and how. Argv, Dir and Timeout are required; Environ
// and KeyVars may be empty.
type Spec struct {
	// Argv is the command and its arguments. It is started directly, never
	// through a shell, so shell syntax in an element is an ordinary character.
	// A first element with no path separator is looked up on Kirsch's own PATH
	// (not on Environ's), and a result that would come from the current
	// directory is refused. A first element with a separator is used as given,
	// and a relative one is read from Dir.
	Argv []string
	// Dir is the working directory, an absolute path to the repository root.
	Dir string
	// Timeout ends the run, counted from before the process starts. It must be
	// above zero; the config layer holds the 60 s maximum.
	Timeout time.Duration
	// Environ is the environment the hook starts from, usually os.Environ().
	// Run scrubs it with ScrubEnv. A nil Environ gives the hook no inherited
	// variables, which is the safe reading of a caller that forgot it.
	Environ []string
	// KeyVars are the names of the model provider API key variables to remove
	// from Environ, matched case-insensitively (D11).
	KeyVars []string
}

// Input is what the hook is told about the event.
type Input struct {
	// Event is the event name, passed as KIRSCH_EVENT.
	Event string
	// SessionID is the session store id, passed as KIRSCH_SESSION_ID.
	SessionID string
	// Payload is written to the hook's stdin, which is then closed. The runner
	// treats it as opaque bytes.
	Payload []byte
}

// Result is what happened. Run always returns one, and never panics or errors
// out of band: every problem is a Failure.
type Result struct {
	// ExitCode is the exit status, or -1 when there is none: the process did not
	// start, was ended by a signal, or was killed by the timeout or the context.
	ExitCode int
	// Duration is the wall time from before the start to after the last wait.
	Duration time.Duration
	// Stdout is the first MaxStdout bytes of the hook's stdout.
	Stdout []byte
	// Stderr is the first MaxStderr bytes of the hook's stderr.
	Stderr []byte
	// StdoutTruncated is true when the hook wrote more than MaxStdout bytes.
	StdoutTruncated bool
	// StderrTruncated is true when the hook wrote more than MaxStderr bytes.
	StderrTruncated bool
	// Failure is FailNone for a clean run, else the kind of failure.
	Failure Failure
	// Err carries the detail behind Failure: the start error, the *exec.ExitError,
	// context.DeadlineExceeded for a timeout, or the context's error for a
	// cancel. It is nil when Failure is FailNone.
	Err error
}

// Run starts spec.Argv with no shell in spec.Dir, writes in.Payload to its stdin
// and closes it, and waits for it to end. It never returns an error: a failure
// is reported in Result.Failure.
//
// The environment is spec.Environ scrubbed by ScrubEnv, plus KIRSCH_EVENT and
// KIRSCH_SESSION_ID. The run ends at spec.Timeout, or when ctx ends, whichever
// is first; either way the hook's whole process group is sent SIGKILL (H14: no
// terminate-first grace), and Run returns once the process has been reaped,
// bounded by a 500 ms wait for pipes that a surviving descendant still holds.
// Which context the host passes for which event is the host's business (D6).
//
// A hook that exits 0 but leaves a background child holding its output pipes
// is a clean run: the wait on those pipes is cut at 500 ms and what was read is
// kept. A descendant that outlives a clean exit is not killed, because the
// leader has been reaped and its process group id could by then belong to
// something else.
//
// The hook runs with the user's privileges; the argv comes from the user's own
// config, or from a project config only after the user trusted it.
//
// Run panics if ctx is nil, as exec.CommandContext does. On an OS without
// process groups it refuses to run, with FailStart.
func Run(ctx context.Context, spec Spec, in Input) Result {
	res := Result{ExitCode: -1, Failure: FailNone}

	if err := spec.validate(); err != nil {
		return failedStart(res, err)
	}

	runCtx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()

	// #nosec G204 -- the argv is the user's own configured hook command, or a
	// project hook the user has trusted (D6, D8); no shell is involved.
	cmd := exec.CommandContext(runCtx, spec.Argv[0], spec.Argv[1:]...)
	cmd.Dir = spec.Dir
	// The two KIRSCH_ names come last so no inherited value can shadow them,
	// and appending guarantees Env is non-nil: a nil Env would mean "inherit
	// everything", which is exactly what the scrub exists to prevent.
	cmd.Env = append(ScrubEnv(spec.Environ, spec.KeyVars),
		"KIRSCH_EVENT="+in.Event,
		"KIRSCH_SESSION_ID="+in.SessionID,
	)
	// exec copies the reader to the pipe and closes it, and ignores a broken
	// pipe, so a hook that never reads its input is allowed (D6).
	cmd.Stdin = bytes.NewReader(in.Payload)

	stdout := &capWriter{limit: MaxStdout}
	stderr := &capWriter{limit: MaxStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := configureGroup(cmd); err != nil {
		return failedStart(res, err)
	}
	cmd.Cancel = func() error { return killGroup(cmd) }
	cmd.WaitDelay = waitDelay

	began := time.Now()
	startErr := cmd.Start()
	var waitErr error
	if startErr == nil {
		waitErr = cmd.Wait()
	}
	res.Duration = time.Since(began)

	res.Stdout, res.StdoutTruncated = stdout.snapshot()
	res.Stderr, res.StderrTruncated = stderr.snapshot()

	switch {
	case runCtx.Err() != nil:
		// The deadline or the caller ended the run. The caller's context wins when
		// both are done, so a shutdown is never reported as a slow hook. A hook
		// that finished at the very instant of the deadline is reported as failed,
		// which errs toward the stricter reading.
		if ctx.Err() != nil {
			res.Failure, res.Err = FailCancelled, ctx.Err()
		} else {
			res.Failure, res.Err = FailTimeout, context.DeadlineExceeded
		}
	case startErr != nil:
		res.Failure, res.Err = FailStart, startErr
	case waitErr == nil || errors.Is(waitErr, exec.ErrWaitDelay):
		// ErrWaitDelay: the hook itself exited 0 and only a descendant held the
		// pipes past the delay.
		res.ExitCode = 0
	default:
		res.Failure, res.Err = FailExit, waitErr
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode() // -1 when ended by a signal
		}
	}
	return res
}

// validate refuses a Spec the runner will not start. Each refusal is the
// stricter reading: the runner never guesses a directory or a timeout.
func (s Spec) validate() error {
	switch {
	case len(s.Argv) == 0 || s.Argv[0] == "":
		return errors.New("hook: argv is empty")
	case s.Dir == "":
		return errors.New("hook: no working directory")
	case s.Timeout <= 0:
		return fmt.Errorf("hook: timeout %v must be above zero", s.Timeout)
	}
	return nil
}

// failedStart fills res as a FailStart with err and returns it.
func failedStart(res Result, err error) Result {
	res.Failure, res.Err = FailStart, err
	return res
}

// capWriter keeps the first limit bytes written to it and counts the rest as
// dropped. Write never fails and never short-writes, so a hook that prints more
// than the cap is not blocked on a full pipe and not killed for it. It is safe
// for concurrent use.
type capWriter struct {
	mu        sync.Mutex
	limit     int
	buf       []byte
	truncated bool
}

// Write keeps what fits under the limit and reports all of p as written.
func (w *capWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	room := w.limit - len(w.buf)
	if room > len(p) {
		room = len(p)
	}
	if room > 0 {
		w.buf = append(w.buf, p[:room]...)
	}
	if room < len(p) {
		w.truncated = true
	}
	return len(p), nil
}

// snapshot returns a copy of what was kept and whether anything was dropped.
func (w *capWriter) snapshot() ([]byte, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.buf...), w.truncated
}
