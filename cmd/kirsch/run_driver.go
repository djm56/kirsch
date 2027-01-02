package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/policy"
)

// headlessApp is the part of *app.App the headless driver calls. It is an
// interface so a test can spy on the order and the goroutine of the calls; the
// real App satisfies it unchanged.
type headlessApp interface {
	SetHeadless(fe event.HeadlessFrontend) error
	SetSessionID(id string)
	SetVersion(v string)
	AcquireLock() error
	StartNewSession() error
	StartSession(getenv func(string) string)
	Submit(userText string, getenv func(string) string)
	CancelTurn()
	CancelRoot()
	WaitTurns(ctx context.Context) error
	SendEvent(msg any) error
	CloseFrontend(ctx context.Context) error
	// CloseHurry is App.Close whose extra wait for a settling git_commit call ends
	// when hurry is done. The driver passes its second-signal context (hurryCtx).
	CloseHurry(hurry context.Context)
	// SetApprovalFile gives the App the approval policy file that answers the
	// run's approval requests (design 8.2). The driver calls it, with a loaded
	// file, right after SetHeadless and before AcquireLock, so no request can
	// arrive before it. It is not called for a run with no file.
	SetApprovalFile(f *policy.File) error
	// SetShadow turns the App into a shadow App (m8-d4). The driver calls it, for a
	// shadow run only, right after SetHeadless and before SetApprovalFile, the lock
	// and the session start (design note section 7, call order). It returns
	// app.ErrNotHeadless, app.ErrShadowSet or app.ErrShadowLate, three distinct
	// sentinels, and a run that gets one of them ends with exit 1.
	SetShadow() error
	// ProposedCount is the number of proposals the run recorded and reported as
	// proposed, for session_ended.proposed; zero outside a shadow run.
	ProposedCount() int
	// RefusedApprovals is how many refusals tools made before asking for an
	// approval while a file was loaded (design 8.4); zero with no file. The driver
	// adds it to the run's denials.
	RefusedApprovals() int
	// RunSessionStart fires the session_start hooks (m85-d9). The driver calls it
	// once, after StartNewSession and before StartSession, in a run that is not
	// shadow, with a context derived from RootContext that a signal also ends, and a
	// nil writer so the hooks' running status goes out as activity lines. It returns
	// *app.SessionStartBlockedError when a block hook failed.
	RunSessionStart(ctx context.Context, status io.Writer) error
	// HasSessionStartHook reports whether a session_start hook is configured. The
	// driver reads it to decide whether a signal during the start cuts the run short
	// (see driveConfig.startSession).
	HasSessionStartHook() bool
	// WaitHookRuns waits, at most bound, for the hook runs still being recorded.
	WaitHookRuns(bound time.Duration) bool
	// RootContext is the App's root context, the parent of the start hook context.
	RootContext() context.Context
	// WorktreeInfo is the linked worktree SetWorktree stored (m8-d5), with false
	// when the run has none. The driver reads it for session_started.
	WorktreeInfo() (event.WorktreeInfo, bool)
}

// The defaults of driveConfig's bounds. interruptWaitBound is Lane A's suggested
// 2s, used for WaitTurns and for CloseFrontend after a signal. normalCloseBound
// bounds the drain at a normal end, where a slow but live consumer may still be
// reading the last lines; it equals jsonfe's write timeout, the longest the
// frontend lets one line wait before it latches a failure.
//
// The two bounds of design 2.5 ("Two points, two bounds"), for a first signal:
//
//   - CloseFrontend returns at most CloseBound (2s) plus jsonfe's close limit
//     (15s) after it is called, or CloseBound plus jsonfe's close timeout (5s)
//     against a consumer that has stopped reading. That point is the end of the
//     close of the output stream.
//   - The process exits (130, 129 or 143) after App.Close, whose wait for
//     in-flight work adds its own 2s: at most 2s + 15s + 2s = 19s, or
//     2s + 5s + 2s = 9s against a stopped consumer, counted from the end of the
//     WaitTurns bound. That point is the end of the process.
//   - One exception (m8-d9 step 4d-fp, review 5d-f W2): while a git_commit call
//     is still settling when App.Close's 2s run out, Close waits up to
//     commitCloseGrace (20s) more, so the session line of a commit that was made
//     is written. The process then exits at most 19s + 20s = 39s, or
//     9s + 20s = 29s against a stopped consumer, after the WaitTurns bound. A
//     second signal ends that extra wait at once (App.CloseHurry is given
//     hurryCtx), and a second signal that came before Close skips it, so the
//     figures above hold again; the commit stays in the history and only its
//     session line is lost.
//
// A first signal that arrives during the normal end (the drain of the last
// lines) shortens that drain to CloseBound counted from the signal, so the same
// two figures hold counted from the signal. A second signal cancels every
// context the driver made. If it comes during CloseFrontend, the drain is cut
// short, so only jsonfe's own close limit and App.Close's 2s remain. If it comes
// before CloseFrontend (during the session_end hook, say), the close still gets
// its own CloseBound (see closeBase), so that 2s is added: the figures of the
// first signal hold, counted from the end of the hook's own bounded wait. Both
// figures assume stderr accepts the progress lines: a plain run
// waits at most progressFlushBound more for them (see observer.stopProgress)
// before it gives up on a stderr that nobody reads.
const (
	interruptWaitBound = 2 * time.Second
	normalCloseBound   = 30 * time.Second
	// barrierBound is how long a normal end waits for the barrier event, which
	// the outbox delivers behind the turn's last events. It matches
	// normalCloseBound: the longest jsonfe lets one line wait.
	barrierBound = 30 * time.Second
	// progressFlushBound is how long drive waits for queued progress lines to
	// reach stderr before it ends the run.
	progressFlushBound = time.Second
)

// driveConfig is everything drive needs, so a test can supply fakes for all of it.
type driveConfig struct {
	// App is what drive calls; Obs is the frontend it connects (the observer
	// around the real one).
	App headlessApp
	Obs *observer
	// Failed closes when the output stream has failed (jsonfe's Failed); nil for
	// none. Sigs delivers the signals to handle.
	Failed <-chan struct{}
	Sigs   <-chan os.Signal

	// Task is the prompt to submit. Getenv is the environment lookup Submit and
	// StartSession use.
	Task   string
	Getenv func(string) string

	// Version, SessionID, Endpoint and Model fill session_started. CapUSD is the
	// session cost cap in force, 0 for none.
	Version, SessionID, Endpoint, Model string
	CapUSD                              float64

	// ApprovalFile, when not nil, is the approval policy file loaded at start. drive
	// gives it to the App right after SetHeadless and before AcquireLock and the
	// first Submit. A nil file is a run with none: every request is denied, as m8-d2
	// built it.
	ApprovalFile *policy.File

	// Shadow is true for `kirsch run --shadow`. drive then calls SetShadow right
	// after SetHeadless and before SetApprovalFile, and writes shadow: true in
	// session_started and the proposal count in session_ended.
	Shadow bool

	// Announce, when not nil, runs once the session is initialised and before
	// Submit: start-up notices go to the frontend there, after session_started.
	Announce func()

	// EndSession is the insertion point for the hooks lane's session_end
	// (milestone-8.5-hooks.md D13, request A4). `kirsch run` sets it to
	// headlessEndSession(app) (m85-d4); it is nil in a test that does not care, and
	// then skipped. Drive calls it with reason "exit", "cancel" or "error"
	// after the turns have ended and before SendEvent(session_ended), on the
	// goroutine that called Submit, on every path including the fallback, and
	// waits for it to return. Its context is not cancelled by the first signal and
	// is cancelled by a second. It is not derived from the App's root context
	// either: on the fallback the root has already been cancelled (CancelRoot) when
	// EndSession runs, and the session store is still open, so the hook's record
	// can reach the session file. The exit code, not the session_ended status, is
	// the authoritative result of a run.
	//
	// It returns true when a session_end hook with on_error = "block" failed (or
	// could not be shown to have passed). A normal end then gives exit 4 instead of
	// 0 or 1 (withEndBlock); every other code, a signal and an output failure
	// included, is unchanged. The reason was chosen before the call, so the result
	// cannot change it.
	EndSession func(ctx context.Context, reason string) (blocked bool)

	// WaitBound and CloseBound bound WaitTurns and CloseFrontend after a signal,
	// NormalCloseBound bounds CloseFrontend at a normal end, and BarrierBound
	// bounds the wait for the barrier event. Zero means the defaults above.
	WaitBound, CloseBound, NormalCloseBound, BarrierBound time.Duration

	// Stderr gets the driver's own diagnostics.
	Stderr io.Writer
}

// driveResult is how a run ended: the process exit code and the matching
// session_ended status.
type driveResult struct {
	Code   int
	Status string
}

// signalExitCode is 128 plus the signal number, the shell's convention, which for
// SIGINT is the milestone's 130. SIGTERM and SIGHUP are handled like SIGINT (the
// more restrictive reading: a process stopped by the system gets the same
// orderly end and a non-zero code, not a bare kill) and exit 143 and 129. Any
// other signal that reaches the channel is treated as an interrupt.
func signalExitCode(s os.Signal) int32 {
	switch s {
	case syscall.SIGTERM:
		return exitSIGTERM
	case syscall.SIGHUP:
		return exitSIGHUP
	default:
		return exitInterrupted
	}
}

// drive runs one headless session from SetHeadless to App.Close and returns how
// it ended. The call order is the one the design fixes (m8-d1 design 2.4 and
// 2.5): SetHeadless before AcquireLock and the session start, then
// session_started, Submit, WaitTurns, session_ended, CloseFrontend, App.Close.
//
// Every App call that follows Submit, WaitTurns included, is made on the
// goroutine that called drive, which is the one that called Submit, never on the
// signal watcher: WaitTurns must not overlap Submit, and A4 says the handler only
// signals. The watcher records a signal or an output failure and cancels a
// context; it calls nothing of the App.
//
// A normal end: WaitTurns, a barrier event (below), EndSession, session_ended,
// CloseFrontend, App.Close.
//
// On the first signal, or when the output stream fails, the same goroutine runs
// CancelTurn, WaitTurns bounded by WaitBound, EndSession, session_ended,
// CloseFrontend bounded by CloseBound, App.Close. CancelTurn comes first because
// cancelling the root first would make the outbox discard the final events. The
// fallback is the root cancel (request A4): when that WaitTurns bound runs out,
// or the hurry context is already cancelled by a second signal, drive calls
// App.CancelRoot, which cancels the root context and nothing else, and carries
// on in the same order: EndSession, session_ended, CloseFrontend, App.Close
// (once). Queued lines are then discarded and reported by CloseFrontend, but the
// session store stays open for the hook's record and the session_ended line is
// still accepted, because the outbox is not yet closing.
//
// Exit codes, first match: a signal (130, 143 or 129), an output failure (1),
// then the run's own result (exitCodeFor), where a clean run whose CloseFrontend
// reported lost or unfinished lines is 1, never 0. A normal end whose barrier did
// not arrive within BarrierBound is 1.
//
// The run's own result also covers the hook forms (m85-d9, D13, H4). A start error
// is 4 for a block failure of a session_start hook and 1 for any other (a lock or
// session error, a hook failure the root's cancel caused). A run that entered
// read-only state (a `block` patch_applied or command_finished hook failed) is 4
// over 0 and 1. A failed `block` session_end hook gives 4 over 0 and 1 at a normal
// end (withEndBlock). In each case 5, 3 and 2 win over 4, and a signal and an
// output failure win over all of them, so the interrupted path ignores the
// session_end result.
//
// Each shutdown step gets a context of its own (WaitTurns, EndSession,
// CloseFrontend), made when the step starts and never reused. CloseFrontend runs
// WaitTurns and then the drain wait on the one context it is given (m8-d1 review
// 4b, S3: step 3 shares ctx with step 1), so handing it a context that WaitTurns
// had already spent would start its drain with nothing left.
func drive(c driveConfig) driveResult {
	if c.WaitBound <= 0 {
		c.WaitBound = interruptWaitBound
	}
	if c.CloseBound <= 0 {
		c.CloseBound = interruptWaitBound
	}
	if c.NormalCloseBound <= 0 {
		c.NormalCloseBound = normalCloseBound
	}
	if c.BarrierBound <= 0 {
		c.BarrierBound = barrierBound
	}
	// hurryCtx ends on a second signal (the watcher below). It is made here, before
	// closeApp, because App.Close is given it: a second signal ends Close's extra wait
	// for a settling git_commit call (review 5d-f W2).
	hurryCtx, hurry := context.WithCancel(context.Background())
	defer hurry()
	// App.Close is not safe to call twice for its own sake and the fallback calls
	// it early, so every call goes through one Once.
	closeApp := sync.OnceFunc(func() { c.App.CloseHurry(hurryCtx) })

	if err := c.App.SetHeadless(c.Obs); err != nil {
		closeApp()
		_, _ = fmt.Fprintf(c.Stderr, "kirsch run: %v\n", err)
		return driveResult{exitFailure, statusError}
	}
	// Shadow mode goes in right after SetHeadless and before the approval file, the
	// lock and the session start (design note section 7): after SetHeadless, because
	// its ErrNotHeadless interlock is what keeps a TUI App out of shadow mode and it
	// can only test the headless frontend SetHeadless connects; before the rest, so
	// the first branch and dirty read is already the read-only one and no tool runs
	// in the full set. A refusal ends the run as a refused approval file does:
	// SetHeadless succeeded, so the frontend is closed before the App, nothing was
	// sent, no model is called.
	if c.Shadow {
		if err := c.App.SetShadow(); err != nil {
			ctx, cancel := context.WithTimeout(context.Background(), c.CloseBound)
			_ = c.App.CloseFrontend(ctx)
			cancel()
			closeApp()
			_, _ = fmt.Fprintf(c.Stderr, "kirsch run: shadow: %v\n", err)
			return driveResult{exitFailure, statusError}
		}
	}
	// The approval file goes in right after SetHeadless (and SetShadow): SetApprovalFile needs the
	// headless frontend SetHeadless connects, and it must be set before AcquireLock,
	// the session start and Submit so no request can arrive without it (design 8.2).
	// The App refuses it for a stricter agent profile (careful, read-only), which
	// asks for every approval: the run then ends with exit 1 before any model call.
	if c.ApprovalFile != nil {
		if err := c.App.SetApprovalFile(c.ApprovalFile); err != nil {
			// SetHeadless succeeded, so the frontend is connected and CloseFrontend
			// must come before Close, as at every other end. Nothing was sent.
			ctx, cancel := context.WithTimeout(context.Background(), c.CloseBound)
			_ = c.App.CloseFrontend(ctx)
			cancel()
			closeApp()
			_, _ = fmt.Fprintf(c.Stderr, "kirsch run: approval file: %v\n", err)
			return driveResult{exitFailure, statusError}
		}
	}

	// stopCtx ends on the first signal or an output failure; hurryCtx (made above) on
	// a second signal. Neither is the App's root context, which the driver never
	// cancels before the fallback.
	stopCtx, stop := context.WithCancel(context.Background())
	defer stop()
	var sigCode atomic.Int32
	var outFailed atomic.Bool
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		failed := c.Failed
		signals := 0
		for {
			select {
			case s := <-c.Sigs:
				signals++
				sigCode.CompareAndSwap(0, signalExitCode(s))
				stop()
				if signals > 1 {
					hurry()
				}
			case <-failed:
				outFailed.Store(true)
				stop()
				failed = nil // a closed channel would fire forever
			case <-watchDone:
				return
			}
		}
	}()

	// Session start. SetHeadless came first so the lock warnings AcquireLock and
	// the session start send are not dropped, and session_started is queued before
	// them so it opens the stream.
	c.App.SetSessionID(c.SessionID)
	c.App.SetVersion(c.Version)
	c.sendEvent(event.SessionStarted{SessionID: c.SessionID, Endpoint: c.Endpoint, Model: c.Model, Version: c.Version, Shadow: c.Shadow, Worktree: sessionWorktree(c.App)})
	start := c.startSession(stopCtx)
	startErr := start.Err
	// blocked is true for a block failure of a session_start hook: the run ends with
	// exit 4 (D13), not 1, and before any model call.
	blocked := false
	// startErrPending is a start error whose own stderr line waits on whether the
	// progress writer wrote the error event's line (nil when there is none).
	var startErrPending error
	if startErr != nil {
		sent := false
		if start.FromHook {
			// One error line before session_ended: the stream says why the run
			// stopped. Only RunSessionStart's own failures get one (lock and session
			// errors keep today's stderr-only report).
			kind := "session_start"
			var sb *app.SessionStartBlockedError
			if errors.As(startErr, &sb) {
				kind, blocked = "hook_blocked", true
			}
			sent = c.sendEvent(event.Error{Kind: kind, Message: startErr.Error()})
		}
		// A plain run's progress writer says an error event on stderr
		// ("kirsch: error (<kind>): <message>"), so the driver adds its own line only
		// when that one does not appear: --json (no progress writer), an error with no
		// event, or an event that was refused print it now. Otherwise the choice waits
		// until the progress writer has stopped (see below): a queued event is not a
		// written one, since a cancelled root makes the outbox discard what it holds
		// and a full progress buffer drops the line.
		if !sent || c.Obs.progress == nil {
			_, _ = fmt.Fprintf(c.Stderr, "kirsch run: %v\n", startErr)
		} else {
			startErrPending = startErr
		}
	}

	submitted := false
	if startErr == nil && stopCtx.Err() == nil {
		c.App.Submit(c.Task, c.Getenv)
		submitted = true
	}

	// Wait for the turn. stopCtx ends the wait on a signal, and the interrupted
	// path below takes over. WaitTurns runs here, after Submit has returned.
	if submitted && stopCtx.Err() == nil && c.App.WaitTurns(stopCtx) == nil && stopCtx.Err() == nil {
		// Every turn's final event is in the outbox, not yet delivered. The barrier
		// is queued behind them; when the observer sees it they have all been
		// observed, so session_ended's status can be read off the outcome.
		if c.App.SendEvent(barrierMsg{}) == nil {
			// Bounded, so a run always ends (design 3.3): an outbox that is stuck
			// behind a consumer jsonfe has not yet latched as failed must not hold
			// the run past BarrierBound. A barrier that did not come means the
			// outcome may be incomplete, so the run is a failure.
			timer := time.NewTimer(c.BarrierBound)
			select {
			case <-c.Obs.barrier:
			case <-stopCtx.Done():
			case <-timer.C:
				startErr = errors.New("the last events were not delivered in time")
				_, _ = fmt.Fprintf(c.Stderr, "kirsch run: %v\n", startErr)
			}
			timer.Stop()
		}
	}

	var closeErr error
	var result driveResult
	if stopCtx.Err() != nil {
		result = c.endInterrupted(hurryCtx, closeApp, &closeErr, sigCode.Load() != 0, submitted, start.Cut)
	} else {
		result = c.endNormally(stopCtx, hurryCtx, closeApp, &closeErr, &sigCode, startErr, submitted, blocked)
	}
	// Plain-mode progress lines still queued get a short, bounded chance to reach
	// stderr before the closing diagnostics below.
	flushed := c.Obs.stopProgress(progressFlushBound)
	// The progress writer wrote the start error's line only if the observer saw the
	// event (Errored), no line was dropped for a full buffer, and the writer finished
	// its queue. Anything less and the driver says the error itself, so a start
	// error reaches stderr at least once; a line lost to a drop may then appear
	// twice, which is the rarer and harmless side.
	if startErrPending != nil && (!flushed || !c.Obs.Outcome().Errored || c.Obs.dropped.Load() != 0) {
		_, _ = fmt.Fprintf(c.Stderr, "kirsch run: %v\n", startErrPending)
	}

	// Exit-code precedence (S9): a signal, then an output failure, then the run.
	switch {
	case sigCode.Load() != 0:
		result.Code = int(sigCode.Load())
	case outFailed.Load() || chanClosed(c.Failed):
		result.Code = exitFailure
	case result.Code == exitDone && closeErr != nil:
		// The stream lost lines or the close did not finish: not a clean run.
		result.Code = exitFailure
	}
	result.Status = statusFor(result.Code)
	if sigCode.Load() == 0 && closeErr != nil {
		_, _ = fmt.Fprintf(c.Stderr, "kirsch run: closing the output: %v\n", closeErr)
	}
	return result
}

// outcome is what the observer has seen, with the refusals that never reached
// Decide counted as denials (design 8.4): a command a deny entry matched, or a
// path the workspace refused, while an approval file was loaded. The App counts
// them only with a file, so a run without one adds nothing.
func (c driveConfig) outcome() runOutcome {
	out := c.Obs.Outcome()
	out.Denied += c.App.RefusedApprovals()
	return out
}

// endNormally is the end of a run nobody interrupted: EndSession, session_ended,
// CloseFrontend, App.Close, in that order. startErr and submitted say how far
// the run got; a session that did not start, or a barrier that never came
// (drive puts that in startErr), is a failure whatever the observer saw.
//
// CloseFrontend's drain is bounded by NormalCloseBound, but a first signal
// (stopCtx) during it shortens that to CloseBound counted from the signal, so
// the exit bound drive documents holds here too.
//
// blocked is true when startErr is a block failure of a session_start hook: the
// code is then 4, not 1, and so the reason EndSession gets is "exit" (the session
// is unadmitted, so no hook receives it either way).
//
// A failed `block` session_end hook (the EndSession seam returns true) turns a 0 or
// a 1 into 4 (withEndBlock), in the status written to session_ended and in the
// final code. The reason is chosen before the call and is not changed by it.
//
// sigCode is the first signal's exit code, 0 while none has come. A signal that
// arrives before session_ended is sent (during EndSession, say) makes the line's
// status "interrupted", so it agrees with the exit code drive gives (a signal
// outranks everything, S9).
func (c driveConfig) endNormally(stopCtx, hurryCtx context.Context, closeApp func(), closeErr *error, sigCode *atomic.Int32, startErr error, submitted, blocked bool) driveResult {
	out := c.outcome()
	code := exitCodeFor(out, c.CapUSD)
	if startErr != nil {
		code = startErrCode(blocked)
	}
	reason := "exit"
	if code == exitProvider || code == exitFailure {
		reason = "error"
	}
	endBlocked := c.endSession(hurryCtx, reason)
	code = withEndBlock(code, endBlocked)
	turns := 0
	if submitted {
		turns = out.turnsRan()
	}
	status := statusFor(code)
	if s := sigCode.Load(); s != 0 {
		status = statusFor(int(s))
	}
	c.sendEvent(event.SessionEnded{Status: status, Turns: turns, Proposed: c.proposed()})

	// A context of its own for CloseFrontend (see drive).
	ctx, cancel := c.normalCloseContext(stopCtx, hurryCtx)
	*closeErr = c.App.CloseFrontend(ctx)
	cancel()
	closeApp()

	// The code from what the observer saw by the end, which includes every event
	// the drain delivered after session_ended was queued.
	final := exitCodeFor(c.outcome(), c.CapUSD)
	if startErr != nil {
		final = startErrCode(blocked)
	}
	return driveResult{Code: withEndBlock(final, endBlocked)}
}

// withEndBlock applies a failed `block` session_end hook to the run's own code:
// 4 replaces 0 and 1 (H4, D13: exit 1 is in neither precedence list, so 4 beats it
// as it does for a denial). 2, 3, 5, 130, 129 and 143 are unchanged, and 4 stays 4.
// Nothing changes when blocked is false.
func withEndBlock(code int, blocked bool) int {
	if blocked && (code == exitDone || code == exitFailure) {
		return exitDenied
	}
	return code
}

// endInterrupted is the end of a run a signal or an output failure cut short:
// CancelTurn, a bounded WaitTurns, EndSession, session_ended, a bounded
// CloseFrontend, App.Close. Its result is overwritten by drive's precedence
// switch; only the status written to session_ended is chosen here: "interrupted"
// when signalled is true, "error" for an output failure, never "denied".
//
// startCut is true when the signal or output failure cut a session_start hook
// short (see startSession): the run then ends without EndSession, as the TUI's
// start does, and everything else runs as before.
//
// A failed `block` session_end hook (the seam's result) changes nothing here: a
// signal gives 130 (143, 129) and an output failure 1, both ahead of 4 (D13), so the
// code and status stay what the interruption chose. The hook's notice is written
// only when the hook failed on its own; a hook the second signal cut off writes
// none (the host warns nothing for a hook a quit cut off).
func (c driveConfig) endInterrupted(hurryCtx context.Context, closeApp func(), closeErr *error, signalled, submitted, startCut bool) driveResult {
	c.App.CancelTurn()

	waitCtx, cancelWait := context.WithTimeout(hurryCtx, c.WaitBound)
	waitErr := c.App.WaitTurns(waitCtx)
	cancelWait()
	if waitErr != nil {
		// Fallback: the turn did not end in its bound, or a second signal came.
		// Cancel the root, and only the root (see drive), so the turn is cut off
		// while the store stays open and session_ended is still accepted, then go
		// on in the same order.
		c.App.CancelRoot()
	}

	reason, status, code := "cancel", statusInterrupted, exitInterrupted
	if !signalled {
		reason, status, code = "error", statusError, exitFailure
	}
	if !startCut {
		_ = c.endSession(hurryCtx, reason) // 130 and an output failure outrank a block result
	}
	turns := 0
	if submitted {
		turns = c.outcome().turnsRan()
	}
	c.sendEvent(event.SessionEnded{Status: status, Turns: turns, Proposed: c.proposed()})

	// A context of its own for CloseFrontend (see drive).
	closeCtx, cancelClose := context.WithTimeout(closeBase(hurryCtx), c.CloseBound)
	*closeErr = c.App.CloseFrontend(closeCtx)
	cancelClose()
	closeApp()
	return driveResult{Code: code, Status: status}
}

// closeBase is the parent of the context CloseFrontend gets. It is hurryCtx, so a
// second signal that arrives during the drain still cuts it short. When the second
// signal came before the drain began (it killed a session_end hook, say), hurryCtx
// is already done and a child of it would abandon the drain on its first check,
// before the drain goroutine had delivered the lines queued behind the hook
// (its closing activity line and session_ended); which lines made it out then
// depended on scheduling. The caller's own bound (CloseBound, or the shortened
// normal-close bound) still ends the drain, so the exit stays bounded.
func closeBase(hurryCtx context.Context) context.Context {
	if hurryCtx.Err() != nil {
		return context.Background()
	}
	return hurryCtx
}

// normalCloseContext returns the context for CloseFrontend at a normal end: it
// ends after NormalCloseBound, on a second signal (hurryCtx), or CloseBound after
// the first signal (stopCtx), whichever comes first. The returned cancel
// releases the timer and the stopCtx hook and must be called.
func (c driveConfig) normalCloseContext(stopCtx, hurryCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(closeBase(hurryCtx))
	start := time.Now()
	timer := time.AfterFunc(c.NormalCloseBound, cancel)
	unhook := context.AfterFunc(stopCtx, func() {
		// Only ever shorten: a signal late in the drain leaves the sooner deadline.
		if c.NormalCloseBound-time.Since(start) > c.CloseBound {
			timer.Reset(c.CloseBound)
		}
	})
	return ctx, func() {
		unhook()
		timer.Stop()
		cancel()
	}
}

// startErrCode is the exit code of a run whose session did not start: 4 for a
// block failure of a session_start hook (D13), 1 for every other start error.
func startErrCode(blocked bool) int {
	if blocked {
		return exitDenied
	}
	return exitFailure
}

// startResult is how startSession ended.
type startResult struct {
	// Err is why the session did not start; nil when it started or was cut.
	Err error
	// FromHook is true when Err is RunSessionStart's own error, as opposed to a
	// lock or session error.
	FromHook bool
	// Cut is true when a first signal or an output failure ended the session_start
	// hook context while a session_start hook was configured. Err is nil then: a
	// failure a signal caused is a signal, not a block.
	Cut bool
}

// startSession acquires the workspace lock, starts a fresh session (a headless
// run never resumes one: the more restrictive reading, a run starts from nothing
// but its task), runs the session_start hooks, assembles the session prompt and
// runs Announce.
//
// The hooks run in a run that is not shadow (a shadow run has no hooks: this is a
// third layer beside the two that clear the list). Their context descends from
// the App's root, as D6 has it for the TUI, and is also ended by stopCtx, the
// first signal or an output failure: the runner then kills the hook's process
// group, and RunSessionStart returns only after it is dead.
//
// The start is cut (result.Cut) only when a session_start hook is configured and
// stopCtx ended by the time RunSessionStart returned, the rule the TUI applies
// (main.go startSessionHooks). It waits for the cut hook's record, then returns
// before StartSession, Announce and Submit. With no start hook a signal is not a
// cut: it takes the interrupted path that ends with session_end, as before.
//
// A root that was cancelled while a start hook was configured is a plain start
// error (exit 1, kind session_start), checked after the cut rule and before the
// error's type, so a `block` hook the root killed does not exit 4 and a `warn` hook
// it killed does not go on to Submit (review 5a W1).
func (c driveConfig) startSession(stopCtx context.Context) startResult {
	if err := c.App.AcquireLock(); err != nil {
		return startResult{Err: err}
	}
	if err := c.App.StartNewSession(); err != nil {
		return startResult{Err: err}
	}
	if !c.Shadow {
		hasStart := c.App.HasSessionStartHook()
		root := c.App.RootContext()
		hookCtx, cancel := context.WithCancel(root)
		defer cancel()
		defer context.AfterFunc(stopCtx, cancel)()
		err := c.App.RunSessionStart(hookCtx, nil)
		if hasStart && stopCtx.Err() != nil {
			// RunSessionStart has returned, so the group is dead; the wait only covers
			// a record still being posted.
			c.App.WaitHookRuns(app.HookKillGrace)
			return startResult{Cut: true}
		}
		if hasStart && root.Err() != nil {
			// The root was cancelled while the hooks ran (not a signal: stopCtx is
			// alive). Whatever the hook's on_error, that is a failed start and not a
			// hook's refusal: a `block` hook the root killed is reported as a block
			// failure by the host, and a `warn` hook as no failure at all, so the
			// error is rebuilt as a plain one. Without this a cut `block` hook would
			// exit 4, and a cut `warn` hook would go on to Submit under a cancelled
			// root. The TUI separates the two the same way (startSessionHooks).
			if err != nil {
				err = errors.New(err.Error()) // drops the *SessionStartBlockedError type
			} else {
				err = errors.New("session_start: the session was cancelled before the hooks finished")
			}
			return startResult{Err: err, FromHook: true}
		}
		if err != nil {
			return startResult{Err: err, FromHook: true}
		}
	}
	c.App.StartSession(c.Getenv)
	if c.Announce != nil {
		c.Announce()
	}
	return startResult{}
}

// proposed is session_ended.proposed: the proposals the App recorded and reported
// as proposed. It is 0 outside a shadow run without asking the App.
func (c driveConfig) proposed() int {
	if !c.Shadow {
		return 0
	}
	return c.App.ProposedCount()
}

// endSession calls the EndSession seam when it is set, and does nothing, returning
// false, when it is not. The result is true when a `block` session_end hook failed.
// See driveConfig.EndSession.
func (c driveConfig) endSession(ctx context.Context, reason string) (blocked bool) {
	if c.EndSession != nil {
		return c.EndSession(ctx, reason)
	}
	return false
}

// sendEvent queues an event the driver owns and reports whether it was queued. A
// refusal is reported on stderr and otherwise ignored: the run's exit code does not
// depend on a driver line, and CloseFrontend reports what the stream lost.
func (c driveConfig) sendEvent(msg any) bool {
	if err := c.App.SendEvent(msg); err != nil {
		_, _ = fmt.Fprintf(c.Stderr, "kirsch run: %T not sent: %v\n", msg, err)
		return false
	}
	return true
}

// endSessionApp is the part of *app.App headlessEndSession calls. It is an
// interface so a test can stand in an App whose EndSession is gated.
type endSessionApp interface {
	EndSession(ctx context.Context, reason string) []string
	EndBound() time.Duration
	CancelRoot()
	WaitHookRuns(bound time.Duration) bool
	// EndBlockFailure is the first `block` failure EndSession recorded, nil for none.
	// The seam reads it only after EndSession has returned.
	EndBlockFailure() *app.EndBlockError
	// HasBlockSessionEndHook reports, from configuration alone, whether a `block`
	// session_end hook exists. The seam reads it when the bound ran out and
	// EndSession may still be running, so a late store cannot change the answer.
	HasBlockSessionEndHook() bool
}

// headlessEndSession returns the function `kirsch run` gives driveConfig.EndSession
// (D13, request A4): it runs App.EndSession with the reason and the context drive
// passes, and waits for it to return, so the hook's `hook_ran` line is queued before
// CloseFrontend and App.Close, and the group is dead before the process exits.
//
// The reason is drive's: `exit` for exit codes 0, 2, 3 and 4, `cancel` for a signal,
// `error` for 5 and an internal failure, each known before the hook runs. The
// context drive passes is not derived from the App's root (it ends only on a second
// signal), so the hook still runs on the fallback path, after the root was
// cancelled. EndSession builds the hook deadline itself.
//
// The wait is bounded by EndBound plus HookKillGrace. A second signal cancels ctx,
// which makes the runner kill the hook's group; the wait then shortens to
// HookKillGrace more. When a bound runs out, the seam does three things, in this
// order, and then returns:
//   - It ends the context it gave EndSession (a child of ctx that the seam owns). The
//     session_end hook runs under that context and not under the App's root, so the
//     root cancel below does not reach it: ending the child kills a hook that is
//     running (its process group, through the runner) and makes one that has not yet
//     started, because EndSession is still blocked on opMu, refuse to start when it
//     goes on (restrictive choice, D7). That hook is recorded `cancelled` only if
//     EndSession is released (it gets opMu) and writes the record before Close closes
//     the store; EndSession may still be blocked on opMu when the seam returns, and a
//     record written after the store is closed is lost. Either way the hook never
//     starts. A hook that is running is killed and waited for, up to HookKillGrace
//     (the last step below), so it is not absolutely dead when the seam returns: a
//     group that outlives the grace is left.
//   - It cancels the App's root (CancelRoot), which ends the turn and the hook
//     contexts the App owns, and which also makes the headless outbox discard the
//     lines it still holds. Those can include `session_ended` and any queued hook
//     notice. CloseFrontend then reports the lost lines, and on a normal end that
//     report turns a clean run's exit status from 0 into 1 (drive, exit codes).
//   - It waits HookKillGrace for the hook runs to be over.
//
// EndSession's returned warning lines are dropped on purpose: the frontend already
// delivered each as a `notice` line, and printing them too would make two lines for
// one hook run (D7). Only the TUI path, whose program has stopped, prints them.
//
// The result says whether a `block` session_end hook failed, which drive turns into
// exit 4 at a normal end (withEndBlock; D13, H4). It is read two ways, so that it
// never depends on timing:
//   - EndSession returned (also inside the second signal's grace): the result is
//     App.EndBlockFailure() != nil. The host keeps a `block` failure that a signal cut
//     short too, which is the fail-closed reading; drive gives the signal's code
//     precedence.
//   - A bound ran out: EndSession may still be blocked on opMu or killing a hook, so
//     EndBlockFailure is never read (a read could precede a store of the call still
//     running). The result is App.HasBlockSessionEndHook(), a fact from the
//     configuration: a `block` hook that was cut or never started counts.
//
// This is the headless frontend's reading only. The TUI's exit (main.go endOnExit
// and run's tail) reads EndBlockFailure itself and is not changed by it.
func headlessEndSession(a endSessionApp) func(ctx context.Context, reason string) bool {
	return func(ctx context.Context, reason string) bool {
		// endCtx is what EndSession runs the hook under; the seam cancels it when it
		// gives up, and on return, which is harmless after a normal one.
		endCtx, cancelEnd := context.WithCancel(ctx)
		defer cancelEnd()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = a.EndSession(endCtx, reason) // already sent to the frontend as notices
		}()
		bound := time.NewTimer(a.EndBound() + app.HookKillGrace)
		defer bound.Stop()
		select {
		case <-done:
			return a.EndBlockFailure() != nil
		case <-bound.C:
		case <-ctx.Done():
			grace := time.NewTimer(app.HookKillGrace)
			defer grace.Stop()
			select {
			case <-done:
				return a.EndBlockFailure() != nil
			case <-grace.C:
			}
		}
		cancelEnd() // kill a running hook, refuse to start one: before the root cancel
		a.CancelRoot()
		a.WaitHookRuns(app.HookKillGrace)
		return a.HasBlockSessionEndHook()
	}
}

// chanClosed reports whether ch is closed. A nil channel is not.
func chanClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
