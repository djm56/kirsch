package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/djm56/kirsch/internal/event"
)

// The errors of a headless run. Each is matched with errors.Is; the counts are in
// the message. ErrFrontendClosing and ErrNotHeadless come back from SendEvent;
// ErrHeadlessNewSession from NewSession; the other three from CloseFrontend.
var (
	// ErrTurnsStillRunning means CloseFrontend's wait for the turn goroutines ended
	// with its context. It wraps the context's error.
	ErrTurnsStillRunning = errors.New("turns still running")
	// ErrDrainIncomplete means CloseFrontend's wait for the outbox ended with its
	// context while the drain was still running. The message carries the number of
	// items the frontend emits that were still queued, plus the one in delivery,
	// none of them confirmed delivered.
	ErrDrainIncomplete = errors.New("outbox drain incomplete")
	// ErrEventsDropped means the outbox dropped items the frontend emits: refused
	// by enqueue after CloseFrontend set the closing flag, or discarded by the
	// drain because the root context was already cancelled. The message carries
	// the count.
	ErrEventsDropped = errors.New("events dropped")
	// ErrFrontendClosing is returned by SendEvent once CloseFrontend (or App.Close
	// on a headless App) has set the closing flag: the event was not queued.
	ErrFrontendClosing = errors.New("frontend is closing")
	// ErrHeadlessNewSession is returned by NewSession on a headless App.
	ErrHeadlessNewSession = errors.New("a headless run cannot start a new session")
	// ErrNotHeadless is returned by SendEvent and CloseFrontend on an App that
	// SetHeadless has not connected.
	ErrNotHeadless = errors.New("no headless frontend is connected")
)

// SetHeadless connects a headless frontend, the headless counterpart of Attach.
// It must be called before the first turn, as Attach is, and before AcquireLock
// and ResumeLastSession: both send through the outbox, and the lock warnings go
// through SendStatusWarning, which does nothing while no frontend is set, so a
// later call drops them silently.
//
// It returns an error if fe is nil (a nil interface or a nil pointer inside one),
// or if a frontend is already connected (an earlier SetHeadless, or Attach). A
// second frontend is refused, not replaced. Attach after SetHeadless panics.
//
// On success the App is headless: approvals are answered with no card, by the
// App's own answer (the approval policy file's, once SetApprovalFile has set one,
// and a denial until then) handed to fe.Decide, which records it and may only
// tighten it; the policy is rebuilt from the strict flags (configPolicyFlags),
// which drops every session grant and ignores the interactive auto-approval
// settings;
// patchAutoBlocked is always true; NewSession returns ErrHeadlessNewSession; and
// App.Close expects CloseFrontend to have run. The type is event.HeadlessFrontend
// so the compiler checks that fe can decide approvals and report what it emits: a
// wrapper around a frontend that forwards Send and Close but not Decide and Emits
// does not compile here.
func (a *App) SetHeadless(fe event.HeadlessFrontend) error {
	if isNilFrontend(fe) {
		return errors.New("app: SetHeadless needs a frontend, got nil")
	}
	if a.fe != nil {
		return errors.New("app: SetHeadless: a frontend is already connected")
	}
	a.fe = fe
	a.hfe = fe
	a.headless.Store(true)
	// Rebuild the policy under the strict flags. applyPolicyFor keeps the current
	// policy when the flags are already equal; then AllowSessionGrants was already
	// false and Policy.Grant refuses every grant, so it holds none either way.
	if p, ok := a.activeProfile(); ok {
		a.applyPolicyFor(&p)
	} else {
		a.applyPolicyFor(nil)
	}
	return nil
}

// isNilFrontend reports whether fe is a nil interface, or an interface holding a
// nil pointer, map, slice, function or channel, whose methods could not run.
func isNilFrontend(fe event.HeadlessFrontend) bool {
	if fe == nil {
		return true
	}
	v := reflect.ValueOf(fe)
	nilable := map[reflect.Kind]bool{
		reflect.Pointer: true, reflect.Map: true, reflect.Slice: true,
		reflect.Func: true, reflect.Chan: true, reflect.Interface: true,
	}
	return nilable[v.Kind()] && v.IsNil()
}

// approvalOutcomeFor is the outcome of a headless request, from the answer the
// App computed and the decision the frontend returned for it. It approves once
// only when both are ApprovalOnce. Any other pair is a denial: a frontend that
// returns allow-once for a denying answer is overruled, ApprovalSession is never
// returned for any answer (a grant is a literal prefix that always extends, so
// session grants stay off and a file cannot return one), and an unknown verdict
// value is a denial. The App computed the answer, so it can hold every frontend
// to it and does not rely on the frontend's own checks.
//
// The comparisons are explicit and there is no numeric cast: ApprovalOutcomeOnce
// is the zero value of ApprovalOutcome and an allow, so an unmapped verdict that
// fell through to a zero would allow.
func approvalOutcomeFor(answer, d event.ApprovalDecision) ApprovalOutcome {
	if answer.Verdict == event.ApprovalOnce && d.Verdict == event.ApprovalOnce {
		return ApprovalOutcomeOnce
	}
	return ApprovalOutcomeDeny
}

// SendEvent queues an event for the frontend through the outbox, so it stays in
// order with every other event and Send keeps its one-caller guarantee. The
// headless driver uses it for the events the app does not produce itself
// (event.SessionStarted, event.SessionEnded).
//
// It returns ErrNotHeadless before SetHeadless, and ErrFrontendClosing, queuing
// nothing, once CloseFrontend has set the outbox's closing flag: the flag is read
// in the same hold of the outbox mutex as the append, so a driver that queues its
// own event too late is told so instead of losing it silently. The refused event
// is not also counted in CloseFrontend's ErrEventsDropped.
//
// Queue it after WaitTurns and before CloseFrontend.
func (a *App) SendEvent(msg any) error {
	if a.hfe == nil {
		return ErrNotHeadless
	}
	if !a.tryEnqueue([]outboxItem{{msg: msg}}) {
		return ErrFrontendClosing
	}
	return nil
}

// WaitTurns blocks until every turn goroutine RunTurn started, and a ManualCompact
// in progress (beginManualCompact), has returned, or until ctx is done. It returns
// nil in the first case and ctx.Err() in the second. It never cancels anything.
// Like App.Close's wait it runs the WaitGroup wait on its own goroutine, which
// outlives an expired ctx until the count reaches zero.
//
// It must not overlap Submit, RunTurn or ManualCompact: an inFlight.Add at a zero
// count that runs concurrently with this Wait is a WaitGroup misuse. The headless
// driver calls it from the goroutine that called Submit, after Submit has
// returned, and never calls ManualCompact.
//
// After a nil return each turn's final event (turn_complete, turn_error or
// turn_cancelled) is already in the outbox. A nil return does not mean no tool
// goroutine is running: the agent returns from a cancelled turn without waiting
// for the tool's goroutine (agent.go), which can still send events, ask for an
// approval or stream output. The closing flag handles those (CloseFrontend).
//
// WaitTurns counts goroutines. It reads no event, so it does not depend on which
// events a turn sent: a TurnError of kind context_overflow is sent both before a
// turn starts and inside one (event.TurnError).
func (a *App) WaitTurns(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		a.inFlight.Wait()
		close(done)
	}()
	if h := a.waitTurnsHook; h != nil {
		h()
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		// Prefer the finished wait when both are ready.
		select {
		case <-done:
			return nil
		default:
		}
		return ctx.Err()
	}
}

// CloseFrontend flushes and closes the headless frontend, in a fixed order, and
// is the one call the headless driver makes at the end of a run, after
// SendEvent(session_ended) and before App.Close. It runs once: later calls, and
// concurrent ones, get the first call's result. It returns ErrNotHeadless, doing
// nothing, if SetHeadless has not connected a frontend.
//
// The order is:
//
//  1. WaitTurns(ctx). If ctx ends first, ErrTurnsStillRunning (wrapping
//     ctx.Err()) is recorded and the sequence goes on: it must reach Close.
//  2. The outbox's closing flag is set under its mutex. From then on enqueue
//     appends nothing, starts no goroutine and adds nothing to the WaitGroup, and
//     closes the done channel of each item it refuses, counting the ones the
//     frontend emits.
//  3. A wait for the drain goroutine, bounded by ctx. If ctx ends first,
//     CloseFrontend decides under the outbox mutex, not by which channel won: a
//     drain that has already finished is no error. Otherwise it sets abandon and
//     records ErrDrainIncomplete with the number of items the frontend emits among
//     those still queued plus the one in delivery. None of them is confirmed
//     delivered. The drain makes no new Send call: the Send for the item already
//     in delivery is running and may still finish. A count of zero (only TUI-only messages remained) is
//     no error.
//  4. The frontend's Close, once. It is called even if step 1 or 3 timed out.
//  5. The report: ErrEventsDropped with the count of items refused or discarded
//     that the frontend emits.
//
// It returns nil only when every item queued for the frontend was handed to it
// and Close reported no loss. Otherwise it returns errors.Join of each of these
// that applies, in this order: ErrTurnsStillRunning, ErrDrainIncomplete,
// ErrEventsDropped and Close's error. The counts can overlap: the item that was in
// delivery when the drain was abandoned is counted in ErrDrainIncomplete, and the
// line the frontend held for it is counted again in Close's own report.
//
// After the first call returns, an item refused by enqueue cannot be returned by
// it. enqueue logs each such item at Warn, with its Go type.
func (a *App) CloseFrontend(ctx context.Context) error {
	h := a.hfe
	if h == nil {
		return ErrNotHeadless
	}
	a.cfStarted.Store(true)
	a.cfOnce.Do(func() { a.cfErr = a.closeFrontend(ctx, h) })
	return a.cfErr
}

// closeFrontend is the body of CloseFrontend, run once.
func (a *App) closeFrontend(ctx context.Context, h event.HeadlessFrontend) error {
	var errs []error

	// Step 1: wait for the tracked producers.
	if err := a.WaitTurns(ctx); err != nil {
		errs = append(errs, fmt.Errorf("%w: %w", ErrTurnsStillRunning, err))
	}

	// Step 2: stop new items. wg.Add and this write are both under mu, so every Add
	// that will ever happen has happened before the Wait below begins.
	a.out.mu.Lock()
	a.out.closing = true
	a.out.mu.Unlock()
	if hook := a.afterClosingHook; hook != nil {
		hook()
	}

	// Step 3: drain what is queued, and account for what is not.
	drained := make(chan struct{})
	go func() {
		a.out.wg.Wait()
		close(drained)
	}()
	select {
	case <-drained:
	case <-ctx.Done():
		if n := a.abandonDrain(h); n > 0 {
			errs = append(errs, fmt.Errorf("%w: %d items not confirmed delivered", ErrDrainIncomplete, n))
		}
	}

	// Step 4: close the frontend once. A headless Close is safe while a Send is in
	// progress: it releases that Send and reports its line as lost.
	closeErr := h.Close()

	// Step 5: report.
	if n := a.out.lost.Load(); n > 0 {
		errs = append(errs, fmt.Errorf("%w: %d items", ErrEventsDropped, n))
	}
	if closeErr != nil {
		errs = append(errs, closeErr)
	}
	return errors.Join(errs...)
}

// abandonDrain is step 3's decision when ctx ended. Under the outbox mutex it
// checks whether the drain goroutine is still running; if it is not, the drain
// finished and the result is 0. If it is, it sets abandon, so the goroutine takes
// the rest of the queue without delivering it, and snapshots the messages still
// queued plus the one in delivery. It returns how many of those h emits, asked
// outside the mutex.
func (a *App) abandonDrain(h event.HeadlessFrontend) int {
	a.out.mu.Lock()
	if !a.out.running {
		a.out.mu.Unlock()
		return 0
	}
	a.out.abandon = true
	pending := make([]any, 0, len(a.out.queue)+1)
	for _, it := range a.out.queue {
		pending = append(pending, it.msg)
	}
	if a.out.delivering {
		pending = append(pending, a.out.deliveringMsg)
	}
	a.out.mu.Unlock()

	n := 0
	for _, msg := range pending {
		if h.Emits(msg) {
			n++
		}
	}
	return n
}
