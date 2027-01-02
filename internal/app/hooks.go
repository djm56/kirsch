package app

// The hook host: the part of the app that runs the user's hooks (milestone 8.5,
// D1, D3, D3a, D4, D6, D7, D9, D12). This file holds what m85-d4 builds, the
// three events that fire from a tool call or from the end of a session
// (patch_applied, command_finished and session_end), what m85-d5 builds, the
// session_start event with its response (the context block and its nonce, the
// deny entries), and the seams that m85-d6 fills in. It imports no internal/tui
// (a test pins that): the host talks to a frontend only through the event types
// and the app's own senders.
//
// With no hook configured the host is never built: App.hooks stays nil, every
// method here that an App path calls is safe on a nil host, and nothing is
// marshalled, looked up or run.
//
// What m85-d6 adds to it: on_error = "block". A `block` failure of a
// `session_start` stops the start (RunSessionStart returns an error naming the
// hook and leaves the session unadmitted); a `block` failure of `patch_applied` or
// `command_finished` sets the read-only latch (ReadOnly), writes one `read_only`
// line and sends the read-only notice; while it is set toolExecutor.Invoke refuses
// every tool that is not a read tool. The refused-session latch (Refused,
// RefusedError, ErrSessionRefused) and its checks in Submit, RunTurn, ManualCompact
// and toolExecutor.Invoke are here too, and EndSession reads it. Every failure
// still shows one warning line whatever on_error says (D7).
//
// And what /new does with the latches (build B): beginNew refuses at once when the
// refused latch is set; endOldSession puts the process in read-only state for a
// `block` failure of the old session's session_end; adoptNewSession writes the
// `read_only` line and buffers the notice in the new session when the latch is
// set, and refuses the new session (setRefused, RefusedError) when a `block`
// session_start hook fails while no quit has begun (D3, D7). A `block` failure of
// the exit's session_end is kept for the caller (EndBlockFailure), which in the TUI
// ends the process with exit 1 (D7, H10).

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/hook"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/textsafe"
	"github.com/djm56/kirsch/internal/tool"
)

// The reasons a session ends, the value of the session_end payload's reason
// field (D3). EndSession takes one of them; any other value is sent as
// EndReasonError.
const (
	// EndReasonExit is a /quit or /exit.
	EndReasonExit = "exit"
	// EndReasonNew is /new. NewSession passes it itself.
	EndReasonNew = "new"
	// EndReasonCancel is the double Ctrl+C force quit.
	EndReasonCancel = "cancel"
	// EndReasonError is a run that failed after the session started.
	EndReasonError = "error"
	// EndReasonSignal is a SIGTERM during the TUI, which Bubble Tea turns into a
	// normal return.
	EndReasonSignal = "signal"
	// EndReasonInterrupt is a SIGINT signal during the TUI (tea.ErrInterrupted).
	EndReasonInterrupt = "interrupt"
)

// The timings of the host (D3, D3a, D6). The host copies them into fields, so a
// test can shorten one without touching a package variable.
const (
	// endGrace bounds EndSession's wait for in-flight turns and for the live
	// session's tool-side hooks. It is closeGrace: the wait the quit already gives
	// the tools.
	endGrace = closeGrace
	// cutGrace is how long a cut waits for the hooks it killed to return and
	// record themselves.
	cutGrace = time.Second
	// hookKillGrace bounds WaitHookRuns where a signal or Close wants the hook
	// process groups dead and their records queued: the runner's 500 ms WaitDelay,
	// plus 500 ms for the kill to land, cmd.Wait to reap and the record to be
	// queued.
	hookKillGrace = time.Second
	// stragglerCap is the longest /new waits for the old session's tool-side
	// hooks: one command kill (2.5 s), one hook at the 60 s maximum timeout, its
	// WaitDelay and its start-up slack, rounded up (D3a).
	stragglerCap = 65 * time.Second
	// endSlack is the slack added to endHookBound for the one-hook slot and
	// process start-up.
	endSlack = time.Second

	// toolKillAllowance is run_command's group-kill grace (2 s) plus its WaitDelay
	// (500 ms): the longest a cancelled command takes to return, which stragglerBound
	// allows for before the straggler's hooks start (D3a).
	toolKillAllowance = 2500 * time.Millisecond
	// hookWaitDelay is the runner's wait for pipes a descendant still holds
	// (hook's own constant, repeated here because it is unexported there).
	hookWaitDelay = 500 * time.Millisecond
	// hookStartSlack is the per-hook slack stragglerBound adds for process
	// start-up.
	hookStartSlack = 250 * time.Millisecond
)

// HookKillGrace is the bound a caller outside this package passes to WaitHookRuns
// once it has cancelled the contexts (D6): the TUI's exit after a signal, and the
// headless driver. It is hookKillGrace, exported so cmd/kirsch uses the one value.
const HookKillGrace = hookKillGrace

// The limits on what the host writes about a hook, since session.Store takes
// name, event and source as given (the duty in its Record docblocks).
const (
	// maxRecordNameBytes is the longest hook name written to a hook_ran line. It is
	// the config layer's own cap (H15), applied again here so the record does not
	// depend on it.
	maxRecordNameBytes = 64
	// maxWarningStderrBytes is how many bytes of a failed hook's first stderr line,
	// after its control characters are quoted, go in the warning line (D7, H16).
	maxWarningStderrBytes = 120
	// maxRecordStderrBytes is how much of it goes in the hook_ran error text before
	// the store cleans and cuts the whole text (D9).
	maxRecordStderrBytes = 200
)

// errCancelledSessionEnded is the error text of the hook_ran line of a hook that
// did not run because its session ended first (D3a, D3 exit order step 1).
const errCancelledSessionEnded = "cancelled: session ended"

// hookRunner is hook.Run's signature. The host calls it through a field so a
// test can stand in a fake that blocks, counts or records.
type hookRunner func(ctx context.Context, spec hook.Spec, in hook.Input) hook.Result

// hookRecorder is what a hookSession writes its lines through. *session.Store
// satisfies it; a test passes a recorder whose methods block on a gate, to pin
// that a record unit is counted until its line is posted (D6).
type hookRecorder interface {
	RecordHookRan(name, event, source string, exitCode int, durationMS int64, errText string)
	RecordReadOnly(hook, event, reason string)
}

// hookSessionKey is the context key under which RunTurn hands a turn's tool calls
// the hookSession that was live when the turn started (D3a, capture).
type hookSessionKey struct{}

// withHookSession returns ctx carrying hs.
func withHookSession(ctx context.Context, hs *hookSession) context.Context {
	return context.WithValue(ctx, hookSessionKey{}, hs)
}

// hookSessionFrom returns the hookSession in ctx, or nil when it has none.
func hookSessionFrom(ctx context.Context) *hookSession {
	hs, _ := ctx.Value(hookSessionKey{}).(*hookSession)
	return hs
}

// hookState is where a hookSession is in ending (D3a).
type hookState uint8

const (
	// hookOpen: the session takes new tool calls and its hooks run.
	hookOpen hookState = iota
	// hookEnding: end has begun. New tool calls are refused; registered runs go on
	// and their hooks may still fire.
	hookEnding
	// hookCutting: the bound passed with runs remaining. No further hook starts;
	// the running ones are being killed and record themselves.
	hookCutting
	// hookSealed: every record of the session is written; later ones are dropped.
	hookSealed
)

// hookRun is one tool call registered with a hookSession.
type hookRun struct {
	// event is the tool-side event the call fires when it succeeds, or "" for a
	// tool that fires none.
	event string
	// recorded is how many hooks of event have a line already, in order: the hooks
	// of an event run one after the other, so it is also the index of the next one.
	// Guarded by the session's mutex.
	recorded int
}

// hookRecord is the content of one hook_ran line.
type hookRecord struct {
	name, event, source string
	exitCode            int
	durationMS          int64
	errText             string
}

// hookFailure is one hook that failed in a run of an event. runEvent returns the
// failures so that the caller can act on on_error = "block": RunSessionStart stops
// the start, toolExecutor.Invoke tells the model the session is read-only.
type hookFailure struct {
	hook    config.HookConfig
	failure hook.Failure
	reason  string
}

// hookSession is the host's record of one session (D3a). It exists so a tool-side
// hook carries the session its turn started in, never the live one, and so a
// session can be ended and sealed, with every record of its hooks in its own file,
// before its session_end fires.
//
// It is created by the host for the start session and for each /new session, and
// is safe for concurrent use. Its states only move forward:
// open, ending, cutting, sealed.
type hookSession struct {
	host *hookHost
	// id is the session store id: the id in the session file's name.
	id string
	// gen is the session generation it was created under, for the fence of
	// host.notify.
	gen uint64
	// rec is where its hook_ran lines go: the session's own store.
	rec hookRecorder
	// ctx is the context its tool-side hooks run under, a child of the host's
	// hookCtx, so a quit still cancels it. cancel ends it.
	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	state  hookState
	runs   []*hookRun // tool calls registered and not yet finished, in order
	firing int        // hook executions in progress for this session
	// wake is closed and replaced whenever runs or firing change, so a waiter
	// can select on it.
	wake chan struct{}
	// endFired is set once its session_end has fired. admitted is true once its
	// session_start hooks passed, or only warn ones failed. A session is admitted
	// when it is created, and left unadmitted (unadmit) when a `block` session_start
	// hook failed: it then gets no session_end (D3).
	endFired bool
	admitted bool
}

// signalLocked wakes every waiter. The caller holds s.mu.
func (s *hookSession) signalLocked() {
	close(s.wake)
	s.wake = make(chan struct{})
}

// begin registers a tool call. It reports false, registering nothing, when the
// session is no longer open: the caller must not run the tool. Registering under
// the mutex, and not with a bare WaitGroup Add, is what lets a goroutine that
// begins late be refused instead of racing the wait in end (D3a).
func (s *hookSession) begin(toolName string) (*hookRun, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != hookOpen {
		return nil, false
	}
	run := &hookRun{event: toolHookEvent(toolName)}
	s.runs = append(s.runs, run)
	s.signalLocked()
	return run, true
}

// finish removes a run from the set. It is safe on a run that end has already
// dropped at the seal.
func (s *hookSession) finish(run *hookRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.Index(s.runs, run); i >= 0 {
		s.runs = slices.Delete(s.runs, i, i+1)
		s.signalLocked()
	}
}

// stateNow returns the session's state.
func (s *hookSession) stateNow() hookState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// firingAdd and firingDone count the hook executions in progress, which end's
// cut waits on.
func (s *hookSession) firingAdd() {
	s.mu.Lock()
	s.firing++
	s.mu.Unlock()
}

func (s *hookSession) firingDone() {
	s.mu.Lock()
	s.firing--
	s.signalLocked()
	s.mu.Unlock()
}

// waitFor blocks until cond (called with s.mu held) is true, bound has passed or
// ctx is done, and reports whether cond held. It checks once more after the bound
// or the context ends, so a condition that became true at the same moment counts.
func (s *hookSession) waitFor(ctx context.Context, bound time.Duration, cond func() bool) bool {
	timer := time.NewTimer(bound)
	defer timer.Stop()
	for {
		s.mu.Lock()
		ok := cond()
		ch := s.wake
		s.mu.Unlock()
		if ok {
			return true
		}
		select {
		case <-ch:
		case <-timer.C:
			return s.holds(cond)
		case <-ctx.Done():
			return s.holds(cond)
		}
	}
}

// holds evaluates cond under s.mu.
func (s *hookSession) holds(cond func() bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cond()
}

// write posts one hook_ran line to the session's store. For a tool-side run it
// first checks, under the mutex, that the session is not sealed: a sealed
// session has had every line it owes written by seal, and a late one is dropped
// (to the debug log) so no line goes to a store that is about to close. A
// session-event run (run nil: session_start and session_end) is written whatever
// the state: a session_end fires after its session is sealed, so the seal cannot
// be what stops it, and a session_start is written to the file of the session it
// started.
//
// The line is posted with the mutex held, so a seal cannot slip between the
// check and the post. Posting is a channel send to the store's writer, not a
// disk write. It reports whether the line was posted.
func (s *hookSession) write(run *hookRun, r hookRecord) bool {
	posted, _ := s.writeLine(run, r, nil)
	return posted
}

// writeLine is write, with one more thing done under the same hold of the mutex:
// when latch is not nil and the hook_ran line was posted, it tries to set the
// read-only latch to latch (compare-and-swap, the first failure wins) and, if it is
// the one that set it, posts the session's read_only line. The two lines are
// written together so a seal cannot fall between them and drop the second: a
// `block` hook cut off in the cutting state would otherwise set the latch and leave
// no read_only line in its session's file (D3a, D7). It reports whether the
// hook_ran line was posted and whether this call set the latch; the caller then
// tells the frontend (announceReadOnly), which cannot be done under this mutex.
func (s *hookSession) writeLine(run *hookRun, r hookRecord, latch *ReadOnlyInfo) (posted, latched bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run != nil {
		if s.state == hookSealed {
			s.host.app.log.Debug("hook record dropped: session sealed", "hook", r.name, "event", r.event)
			return false, false
		}
		run.recorded++
	}
	s.rec.RecordHookRan(r.name, r.event, r.source, r.exitCode, r.durationMS, r.errText)
	if latch != nil {
		if s.host.readOnly.CompareAndSwap(nil, latch) {
			s.rec.RecordReadOnly(r.name, r.event, latch.Reason)
			latched = true
		} else {
			s.host.app.log.Debug("read-only latch already set; failure only logged", "hook", latch.Hook, "event", latch.Event)
		}
	}
	return true, latched
}

// end stops the session taking hook work and writes every record it owes, in this
// order (D3a, End): the state moves to ending and new tool calls are refused;
// end waits until the registered runs have finished, bound has passed or the
// session's context is done (a quit cancels it); if runs remain it moves to
// cutting, so no further hook starts, cancels the context, which kills a running
// hook's process group, and waits at most cutGrace for those hooks to return and
// record themselves; then it seals the session and writes a `cancelled: session
// ended` line for each hook of each run still outstanding that has no line yet.
// Those lines also get a warning each unless a quit has begun (quitBegun: BeginEnd
// has set closing, or the root context is done, as a quit by the headless SIGINT
// fallback or a cancelled root; a quit shows none, D3). All of the session's lines
// are in its file when end returns, so
// before its session_end and before installSession closes its store.
//
// end is one hook record unit (D6, unit (b)) from its first statement until its
// last line is posted and warned, the cut and the seal included. It is counted
// from the start, and not from the seal, so there is no moment between the last
// killed hook's own unit ending and the seal's records being owed in which
// WaitHookRuns could read zero. The waits inside it end when the session's
// context does, and a quit and Close both cancel that.
//
// end is idempotent: on a sealed session it returns at once, writes nothing and
// warns nothing. Its callers (NewSession, EndSession) hold opMu, so they do not
// overlap.
func (s *hookSession) end(bound time.Duration) {
	s.host.unitBegin()
	defer s.host.unitDone()

	s.mu.Lock()
	if s.state == hookSealed {
		s.mu.Unlock()
		return
	}
	s.state = hookEnding
	s.mu.Unlock()

	drained := s.waitFor(s.ctx, bound, func() bool { return len(s.runs) == 0 })
	if !drained {
		s.mu.Lock()
		s.state = hookCutting
		s.mu.Unlock()
		s.cancel()
		s.waitFor(context.Background(), s.host.cutGrace, func() bool { return s.firing == 0 })
	}
	skipped := s.seal()
	// A quit shows no warning for a hook it cut off, and sets no latch (a quit has
	// begun: quitBegun counts a cancelled root as one, since the headless SIGINT
	// fallback cancels the root before EndSession's BeginEnd). Otherwise a `block`
	// hook that never ran because the session ended first fails closed: the session
	// goes read-only, as for a hook that ran and failed (D3a).
	if !s.host.quitBegun() {
		for _, hc := range skipped {
			s.host.warn(s, hc, errCancelledSessionEnded, nil)
			if s.host.blocksToolEvent(hc) {
				s.host.enterReadOnly(s, hc, errCancelledSessionEnded)
			}
		}
	}
	// Nothing runs under the session's context from here: a later fire site finds
	// it sealed. Releasing it frees the child of hookCtx.
	s.cancel()
}

// seal moves the session to sealed and writes the `cancelled: session ended` line
// for each hook, of the event its tool would fire, that has no line yet, for each
// run still outstanding. It drops those runs, and returns the hooks it wrote for;
// end warns for them and sets the read-only latch for a `block` one (D3a, fail
// closed), unless a quit has begun (quitBegun, which also counts a cancelled root),
// when end does neither. It is called only from end, inside end's record unit, so
// its lines are counted until they are posted.
func (s *hookSession) seal() []config.HookConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = hookSealed
	var skipped []config.HookConfig
	for _, run := range s.runs {
		hooks := s.host.forEvent(run.event)
		if run.recorded > len(hooks) {
			continue
		}
		for _, hc := range hooks[run.recorded:] {
			s.rec.RecordHookRan(recordFields(hc, errCancelledSessionEnded, -1, 0).fields())
			skipped = append(skipped, hc)
		}
	}
	s.runs = nil
	s.signalLocked()
	return skipped
}

// fields spreads a hookRecord into RecordHookRan's arguments.
func (r hookRecord) fields() (name, event, source string, exitCode int, durationMS int64, errText string) {
	return r.name, r.event, r.source, r.exitCode, r.durationMS, r.errText
}

// admittedNow reports whether the session was admitted: its session_start hooks
// passed, or only warn ones failed.
func (s *hookSession) admittedNow() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.admitted
}

// unadmit leaves the session unadmitted: a `block` session_start hook failed, so
// the session never started and EndSession fires no session_end for it (D3, D7).
func (s *hookSession) unadmit() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.admitted = false
}

// writeReadOnly posts one read_only line to the session's store whatever the
// session's state, as write does for a session-event run: it is called by end, after
// the seal and inside end's record unit, and by /new (showReadOnlyInNew for the
// session being installed, enterReadOnly for the one being replaced), so the seal
// cannot be what stops it.
func (s *hookSession) writeReadOnly(r hookRecord, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rec.RecordReadOnly(r.name, r.event, reason)
}

// markEndFired records that the session's session_end has fired, and reports
// whether it had already.
func (s *hookSession) markEndFired() (already bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	already = s.endFired
	s.endFired = true
	return already
}

// hookHost owns the effective hook list and everything that runs it (D1).
type hookHost struct {
	app *App
	// hooks is the effective list, global hooks then project hooks, each in file
	// order, with every default applied. It is fixed at start (H17).
	hooks []config.HookConfig
	// byEvent indexes hooks by event, keeping their order.
	byEvent map[string][]config.HookConfig
	run     hookRunner
	now     func() time.Time
	environ func() []string
	// keyVars are the names of the model provider API key variables to scrub from
	// a hook's environment, read from the config (D11).
	keyVars []string

	lookupHost func() (string, error)
	lookupUser func() (string, error)
	identOnce  sync.Once
	hostName   string
	userName   string

	// slot is the one-hook-at-a-time channel: a hook takes it, runs and gives it
	// back. A channel, not a mutex, so the wait for it can end with a context.
	slot chan struct{}

	// hookCtx is the parent of every session's tool-side hook context; newCtx is
	// what the /new session hooks run under (D6). Both are children of the app's
	// root context and are cancelled by EndSession and, through the root, by Close.
	hookCtx    context.Context
	hookCancel context.CancelFunc
	newCtx     context.Context
	newCancel  context.CancelFunc

	// The timings, from the package constants unless a test shortens them.
	endGrace     time.Duration
	cutGrace     time.Duration
	stragglerCap time.Duration
	endSlack     time.Duration

	// latchMu guards closing and the writing of refused: setRefused sets the
	// sessionRefused latch under it and only while closing is clear, so the latch can
	// no longer change once closing is set (D3, step 1).
	latchMu sync.Mutex
	closing bool
	// readOnly is the read-only latch (D7): the first `block` failure of a tool-side
	// hook (or of a /new's session_end) wins by compare-and-swap, and it is never
	// cleared, so it lasts until the process ends (H9). refused is the sessionRefused
	// latch: set once, never cleared. Both are read without a lock. endBlock is the
	// first `block` failure of the exit's session_end, kept for EndBlockFailure: at
	// exit there is nothing left to restrict, so it is only reported (D7, H10).
	readOnly atomic.Pointer[ReadOnlyInfo]
	refused  atomic.Pointer[RefusedError]
	endBlock atomic.Pointer[EndBlockError]

	// mu guards live, the record-unit count, the warning collector and the /new
	// message buffer. It is never held together with a hookSession's mutex: no code
	// takes one while holding the other, so there is no lock order to get wrong.
	mu   sync.Mutex
	live *hookSession
	// units counts the hook record units in progress (D6): a unit is one piece of
	// work that ends in a session line, counted until that line has been handed to
	// the store. zero is closed whenever the count is zero. The units are listed on
	// App.WaitHookRuns.
	units int
	zero  chan struct{}
	// collectors are the warning collectors of the EndSession calls in progress, each
	// installed before the call's beginEnd and removed by that call alone when it
	// returns; a handful at most, since a quit is one call. notify copies each
	// event.Notice text to every one of them, and EndSession returns what its own
	// holds to its caller.
	collectors []*warningCollector
	// captured is the exit capture a caller installs with App.BeginWarningCapture, at
	// the point the TUI stops delivering messages. It is one of collectors, never
	// removed, and nil until begun; it is guarded by mu like them.
	captured *warningCollector
	// window is open while NewSession runs, from its step 1 checks to its return.
	// While it is open, notify appends to newMsgs; when it closes, what it holds
	// moves to ready for App.TakeNewSessionMessages (D3, What the user sees after
	// /new).
	window  bool
	newMsgs []any
	ready   []any
	// newLog holds every event.Notice and every active event.ReadOnly notify saw while
	// the last /new's window was open, in order. Unlike newMsgs and ready it is not
	// emptied by the hand-over to the TUI: it is what the exit tail prints when a quit
	// stopped the TUI before it handled that hand-over (UndeliveredNewLines). captureAt
	// is len(newLog) when the exit capture began, so newLog[:captureAt] are the items
	// the capture missed. newLog[captureAt:] are the items that came after it: the
	// capture holds their notice text, but never an event.ReadOnly, so those entries
	// are still wanted by UndeliveredNewLines. Both are replaced by beginNew and
	// guarded by mu.
	newLog    []NewLine
	captureAt int

	// ctxBlocks and ctxTag are the hook-provided context of the latest session_start
	// run (D5): one entry per hook that supplied text, in hook order, after the clean
	// and the cap, and the nonce that labels them, read from the system random
	// source once per run. Both are replaced together by each run (a /new run's
	// replace the old session's, and a run with none clears them), and are read by
	// contextBlock on every prompt read. Guarded by mu. The nonce is never given to a
	// hook, never in a payload, an environment variable, the session file or a log
	// line the host writes; it exists only here and in the prompt.
	ctxBlocks []hookContext
	ctxTag    string
	// randRead fills b from the system random source. A field so a test can make it
	// fail; production uses crypto/rand.
	randRead func(b []byte) error
	// startOut, while RunSessionStart runs at start (before the TUI is drawn), is
	// where a hook's running status is written as one plain line instead of an
	// event.Activity (D12). It is nil at every other time. Guarded by mu.
	startOut io.Writer
}

// hookContext is the text one session_start hook added to the prompt: the hook's
// name and its text after CleanContext and the 16 KiB cap (so it may end in the
// cut marker). It is never empty.
type hookContext struct {
	name string
	text string
}

// newHookHost builds the host for list, the effective hook list. It is called by
// New only when at least one hook is configured. A hook with no name is called
// hook-<n>, n its 1-based place in the list, and one with no timeout gets the
// default, as the loader does; a config built by the loader holds neither case.
func newHookHost(a *App, list []config.HookConfig) *hookHost {
	hooks := make([]config.HookConfig, len(list))
	byEvent := make(map[string][]config.HookConfig)
	for i, hc := range list {
		if hc.Name == "" {
			hc.Name = fmt.Sprintf("hook-%d", i+1)
		}
		if hc.Timeout <= 0 {
			hc.Timeout = config.DefaultHookTimeout
		}
		if hc.OnError == "" {
			hc.OnError = config.HookOnErrorWarn
		}
		hooks[i] = hc
		byEvent[hc.Event] = append(byEvent[hc.Event], hc)
	}
	zero := make(chan struct{})
	close(zero)
	h := &hookHost{
		app:     a,
		hooks:   hooks,
		byEvent: byEvent,
		run:     hook.Run,
		now:     time.Now,
		environ: os.Environ,
		keyVars: keyVarNames(a.cfg),
		lookupHost: func() (string, error) {
			return os.Hostname()
		},
		lookupUser: func() (string, error) {
			u, err := user.Current()
			if err != nil {
				return "", err
			}
			return u.Username, nil
		},
		slot:         make(chan struct{}, 1),
		endGrace:     endGrace,
		cutGrace:     cutGrace,
		stragglerCap: stragglerCap,
		endSlack:     endSlack,
		zero:         zero,
		randRead: func(b []byte) error {
			_, err := io.ReadFull(rand.Reader, b)
			return err
		},
	}
	h.hookCtx, h.hookCancel = context.WithCancel(a.rootCtx)
	h.newCtx, h.newCancel = context.WithCancel(a.rootCtx)
	return h
}

// keyVarNames returns the names of the API key variables of every configured
// endpoint and of the built-in ones (D11, rules 1 and 2), read from the config,
// sorted and without duplicates. The host holds no name of its own.
func keyVarNames(cfg config.Config) []string {
	seen := map[string]bool{}
	var names []string
	add := func(eps map[string]config.EndpointConfig) {
		for _, ep := range eps {
			if ep.APIKeyEnv != "" && !seen[ep.APIKeyEnv] {
				seen[ep.APIKeyEnv] = true
				names = append(names, ep.APIKeyEnv)
			}
		}
	}
	add(cfg.Provider.Endpoints)
	add(config.Defaults().Provider.Endpoints)
	slices.Sort(names)
	return names
}

// forEvent returns the hooks of ev in effective-list order. It is read-only.
func (h *hookHost) forEvent(ev string) []config.HookConfig {
	if h == nil {
		return nil
	}
	return h.byEvent[ev]
}

// toolHookEvent is the event a tool fires when it succeeds, or "".
func toolHookEvent(toolName string) string {
	switch toolName {
	case "apply_patch":
		return hook.EventPatchApplied
	case "run_command":
		return hook.EventCommandFinished
	}
	return ""
}

// isClosing reports whether a quit has begun (BeginEnd).
func (h *hookHost) isClosing() bool {
	h.latchMu.Lock()
	defer h.latchMu.Unlock()
	return h.closing
}

// beginEnd sets the closing flag under latchMu. It never blocks and is safe to
// call twice (D3, exit order step 1). From then on a tool that finishes builds no
// hook run: it records a skip. The refused-session latch can no longer change from
// here on: setRefused sets it only while closing is clear.
func (h *hookHost) beginEnd() {
	h.latchMu.Lock()
	h.closing = true
	h.latchMu.Unlock()
}

// unitBegin and unitDone count a hook record unit (D6). Every unitBegin is paired
// with a unitDone, by defer, so the count cannot stay up on an early return.
func (h *hookHost) unitBegin() {
	h.mu.Lock()
	if h.units == 0 {
		h.zero = make(chan struct{})
	}
	h.units++
	h.mu.Unlock()
}

func (h *hookHost) unitDone() {
	h.mu.Lock()
	h.units--
	if h.units == 0 {
		close(h.zero)
	}
	h.mu.Unlock()
}

// waitRuns waits until no hook record unit is in progress or bound has passed,
// and reports which. A nil host has none.
func (h *hookHost) waitRuns(bound time.Duration) bool {
	if h == nil {
		return true
	}
	h.mu.Lock()
	ch, n := h.zero, h.units
	h.mu.Unlock()
	if n == 0 {
		return true
	}
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-timer.C:
		return false
	}
}

// acquire takes the one-hook slot, or reports false when ctx ends first. A ctx
// that is already done never gets the slot: a select picks at random among ready
// cases, so a free slot and a done ctx together could otherwise start a hook under
// a cancelled context (which the runner then reports as a start failure). The
// check after the take closes the same race for a ctx that ends between the two.
func (h *hookHost) acquire(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case h.slot <- struct{}{}:
		if ctx.Err() != nil {
			<-h.slot
			return false
		}
		return true
	case <-ctx.Done():
		return false
	}
}

// release gives the slot back.
func (h *hookHost) release() { <-h.slot }

// eventBound is the longest the hooks of ev can take to run one after the other,
// each counted with its WaitDelay and its start-up slack (D3a).
func (h *hookHost) eventBound(ev string) time.Duration {
	var d time.Duration
	for _, hc := range h.byEvent[ev] {
		d += hc.Timeout + hookWaitDelay + hookStartSlack
	}
	return d
}

// stragglerBound is how long /new waits for the old session's tool-side hooks,
// measured from when the turn wait returns: one command kill plus the longer of
// the two tool events' hook time, never more than stragglerCap (D3a).
func (h *hookHost) stragglerBound() time.Duration {
	b := toolKillAllowance + max(h.eventBound(hook.EventPatchApplied), h.eventBound(hook.EventCommandFinished))
	return min(b, h.stragglerCap)
}

// endHookBound is the longest the session_end hooks can take: each one's timeout
// plus its WaitDelay, plus endSlack for the slot and process start-up. It is 0
// when there is no session_end hook, since nothing then runs (D3, step 8).
func (h *hookHost) endHookBound() time.Duration {
	hooks := h.byEvent[hook.EventSessionEnd]
	if len(hooks) == 0 {
		return 0
	}
	d := h.endSlack
	for _, hc := range hooks {
		d += hc.Timeout + hookWaitDelay
	}
	return d
}

// ---- the latches (D7) ------------------------------------------------------------

// ReadOnlyInfo is what the read-only latch holds: the hook that failed, the event
// it was handling and why it failed. It is never changed once set.
type ReadOnlyInfo struct {
	// Hook is the hook's name, Event the event it ran for, and Reason the failure
	// (`exit status 3`, `timed out after 5s`, `cancelled: session ended`).
	Hook   string
	Event  string
	Reason string
}

// readOnlyTools are the tools that still run while the session is read-only (D7).
// It is a list of what may run, not of what may not, so a mutating tool added later
// is refused with no change here. The order is the one the refusal text lists.
var readOnlyTools = []string{"read_file", "list_files", "search_code", "git_status", "git_diff"}

// Sentence is the sentence the model reads, in the refusal of a tool call and in
// the result of the call that set the latch: it names the hook, the event and the
// reason, and says which tools still run. It holds no control character.
func (i ReadOnlyInfo) Sentence() string {
	return fmt.Sprintf("the session is read-only because hook %q (%s) failed: %s; only these tools still run: %s",
		i.Hook, i.Event, i.Reason, strings.Join(readOnlyTools, ", "))
}

// ErrSessionRefused is the sentinel a *RefusedError matches with errors.Is.
var ErrSessionRefused = errors.New("new session refused by a hook")

// RefusedError says the app refused a new session because a `block` hook failed on
// its session_start (D7, N1). Once the app has returned one it accepts no prompt,
// turn or tool call: it fails closed by itself, whatever the frontend does.
type RefusedError struct {
	// Hook is the hook's name, Event the event (session_start), and Reason why it
	// failed.
	Hook   string
	Event  string
	Reason string
}

// Error is `new session refused by hook "<name>": <reason>`, the line main prints.
func (e *RefusedError) Error() string {
	return fmt.Sprintf("new session refused by hook %q: %s", e.Hook, e.Reason)
}

// Is reports whether target is ErrSessionRefused, so errors.Is finds the sentinel.
func (e *RefusedError) Is(target error) bool { return target == ErrSessionRefused }

// SessionRefused is true. internal/tui cannot import this package, so it finds a
// refusal with errors.As against an interface that has this one method.
func (e *RefusedError) SessionRefused() bool { return true }

// EndBlockError says a `block` hook failed on the exit's session_end (D7, H10). At
// exit there is nothing left to restrict, so no state is entered; the failure is
// reported, and in the TUI `run` returns it so the process exits 1.
type EndBlockError struct {
	// Hook is the hook's name and Reason why it failed.
	Hook   string
	Reason string
}

// Error is the line main prints after `kirsch: `.
func (e *EndBlockError) Error() string {
	return fmt.Sprintf("session_end hook %q failed and its on_error is \"block\": %s", e.Hook, e.Reason)
}

// readOnlyNow returns the read-only latch, nil when it is not set or the host is
// nil. The value is shared and must not be changed.
func (h *hookHost) readOnlyNow() *ReadOnlyInfo {
	if h == nil {
		return nil
	}
	return h.readOnly.Load()
}

// refusedNow returns the sessionRefused latch, nil when it is not set or the host
// is nil.
func (h *hookHost) refusedNow() *RefusedError {
	if h == nil {
		return nil
	}
	return h.refused.Load()
}

// setRefused sets the sessionRefused latch for a failed `block` session_start, once,
// under latchMu and only while no quit has begun (closing clear and the root context
// not done), so a quit is never turned into a refusal (D7, H36). It returns the
// latch's value and whether this call set it or found it already set; with a quit
// begun it returns nil and false and changes nothing. The first latch wins: a second
// call returns the first one.
//
// The closing flag is read under latchMu, so a BeginEnd that is racing this call
// either comes first (no latch) or after it (the latch stands and endTUI reads it
// once BeginEnd has returned). The root context is read beside it without latchMu,
// which is safe because a done context never becomes live again.
func (h *hookHost) setRefused(hookName, ev, reason string) (*RefusedError, bool) {
	h.latchMu.Lock()
	defer h.latchMu.Unlock()
	if h.closing || h.app.rootCtx.Err() != nil {
		return nil, false
	}
	if cur := h.refused.Load(); cur != nil {
		return cur, true
	}
	r := &RefusedError{Hook: hookName, Event: ev, Reason: quoteUnprintable(reason)}
	h.refused.Store(r)
	return r, true
}

// readOnlyInfoFor is the latch value for a failure of hc: its name, its event and
// the reason, cleaned so no control character can reach a line.
func readOnlyInfoFor(hc config.HookConfig, reason string) *ReadOnlyInfo {
	return &ReadOnlyInfo{Hook: hc.Name, Event: hc.Event, Reason: quoteUnprintable(reason)}
}

// quitBegun reports whether a quit has begun: BeginEnd has set closing, or the root
// context is done. The second matters because a caller can end the root before
// EndSession's own BeginEnd runs (the headless driver's SIGINT fallback cancels the
// root first, so a hook it kills fails as `cancelled` while closing is still clear);
// a hook cut by that is a hook cut by a quit and sets no latch (D3 exit order
// step 2).
func (h *hookHost) quitBegun() bool {
	return h.isClosing() || h.app.rootCtx.Err() != nil
}

// blocksToolEvent reports whether a failure of hc puts the session in read-only
// state (D7): hc has on_error = "block", its event is a tool-side one
// (patch_applied, command_finished), and no quit has begun (quitBegun), since a hook
// cut off by a quit sets no latch (D3 exit order step 2). A `block` session_start
// stops the start instead, and a `block` session_end restricts nothing at exit
// (H10); on /new it sets the latch through blocksOnNew.
func (h *hookHost) blocksToolEvent(hc config.HookConfig) bool {
	if hc.OnError != config.HookOnErrorBlock {
		return false
	}
	if hc.Event != hook.EventPatchApplied && hc.Event != hook.EventCommandFinished {
		return false
	}
	return !h.quitBegun()
}

// blocksOnNew reports whether a failure of the old session's session_end, fired by
// /new, puts the process in read-only state: hc has on_error = "block" and no quit
// has begun, because the process goes on after a /new and a quit that cut the hook
// short leaves nothing to restrict (D3 /new step 5, D7, H38).
func (h *hookHost) blocksOnNew(hc config.HookConfig) bool {
	return hc.OnError == config.HookOnErrorBlock && !h.quitBegun()
}

// announceReadOnly tells the frontend the process is read-only: event.ReadOnly
// through notify, so it is fenced to sess's generation when sent at once, and
// buffered and shown after the reset when a /new is running (D7, D12).
func (h *hookHost) announceReadOnly(sess *hookSession, info *ReadOnlyInfo) {
	h.notify(sess, event.ReadOnly{
		Active: true,
		Reason: info.Reason,
		Source: quoteUnprintable(info.Hook),
		Event:  info.Event,
	})
}

// enterReadOnly sets the read-only latch for a failure of hc that has no hook_ran
// line of its own to write beside it: a hook cut at the seal (end), or a `session_end`
// that fails during /new (latchOnNewFailures). If no earlier failure has set it (compare-and-
// swap, the first wins; a later one is only logged) it writes one `read_only` line
// to sess's file and announces it. It reports whether this call set the latch. The
// caller decides that the failure counts; enterReadOnly does not look at closing.
// A tool-side hook that ran goes through hookSession.writeLine instead, which writes
// its hook_ran and read_only lines together.
func (h *hookHost) enterReadOnly(sess *hookSession, hc config.HookConfig, reason string) bool {
	info := readOnlyInfoFor(hc, reason)
	if !h.readOnly.CompareAndSwap(nil, info) {
		h.app.log.Debug("read-only latch already set; failure only logged", "hook", hc.Name, "event", hc.Event, "reason", reason)
		return false
	}
	sess.writeReadOnly(recordFields(hc, reason, -1, 0), info.Reason)
	h.announceReadOnly(sess, info)
	return true
}

// firstBlock returns the first of failures whose hook has on_error = "block", or
// nil when none has.
func firstBlock(failures []hookFailure) *hookFailure {
	for i := range failures {
		if failures[i].hook.OnError == config.HookOnErrorBlock {
			return &failures[i]
		}
	}
	return nil
}

// readOnlyNote is the sentence appended to the result of a tool call whose own
// hooks failed with on_error = "block": the model sees why its next patch is
// refused (D7). It is "" when none of failures is a `block` one, or the latch is
// not set (a quit began, so no latch was set).
func (h *hookHost) readOnlyNote(failures []hookFailure) string {
	if firstBlock(failures) == nil {
		return ""
	}
	info := h.readOnlyNow()
	if info == nil {
		return ""
	}
	return "\n" + info.Sentence()
}

// readOnlyRefusal returns the refusal text for a call to the tool named name while
// the read-only latch is set, and whether it is refused: every tool that is not in
// readOnlyTools (D7).
func (h *hookHost) readOnlyRefusal(name string) (string, bool) {
	info := h.readOnlyNow()
	if info == nil || slices.Contains(readOnlyTools, name) {
		return "", false
	}
	return info.Sentence(), true
}

// notify is the one choke point for a hook message bound for the transcript
// (D3, What the user sees after /new). While NewSession's window is open it
// appends to newMsgs, from whichever goroutine calls it, for the TUI to show after
// its reset. While the window is closed it sends at once: an event.Notice
// unfenced, as SendNotice does, and any other message fenced to the generation
// of the session it belongs to, which is sess's, so a replaced session's message
// is dropped (M85-d5 and m85-d6 send event.ContextAdded and event.ReadOnly this
// way). event.Activity never comes here.
//
// While an EndSession call is in progress, each event.Notice text is also copied
// to that call's collector, which EndSession returns (W3: a warning at TUI exit is
// sent after p.Run has returned, where the program drops it, so the caller needs
// it handed back). The copy goes to every collector installed at that moment, not
// to one, so a warning produced while a call waits for opMu, by a hook that failed
// on its own, reaches that call's collector instead of being lost to a notice the
// stopped TUI drops or to the /new buffer nobody reads after exit. Two overlapping
// calls therefore both hold a line produced while both were installed: a
// duplicate, never a loss. The copy does not replace the send: a headless frontend
// still gets its notice line.
func (h *hookHost) notify(sess *hookSession, msg any) {
	h.mu.Lock()
	if n, ok := msg.(event.Notice); ok {
		for _, c := range h.collectors {
			c.lines = append(c.lines, n.Text)
		}
	}
	if h.window {
		h.newMsgs = append(h.newMsgs, msg)
		switch m := msg.(type) {
		case event.Notice:
			h.newLog = append(h.newLog, NewLine{Text: m.Text})
		case event.ReadOnly:
			// Kept so a quit during /new can still tell the user (review 7 W-1);
			// leaving the state (Active false) has nothing to tell.
			if m.Active {
				h.newLog = append(h.newLog, NewLine{ReadOnly: &m})
			}
		}
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()
	if n, ok := msg.(event.Notice); ok {
		h.app.SendNotice(n.Text)
		return
	}
	gen := sess.gen // the generation the message's session was created under
	h.app.sendFencedMsg(gen, msg)
}

// warningCollector holds the warning lines of one EndSession call, in the order
// notify handled them, from the moment the call installed it. It is owned by that
// call: nothing else reads or removes it. Its lines are guarded by hookHost.mu.
type warningCollector struct {
	lines []string
}

// startCollecting gives the calling EndSession its own collector and adds it to
// the set notify copies to. EndSession calls it first, before beginEnd and before
// it waits for opMu, so a line produced during either wait is already counted. An
// overlapping call adds one of its own beside it and touches nothing of this one's.
func (h *hookHost) startCollecting() *warningCollector {
	c := &warningCollector{}
	h.mu.Lock()
	h.collectors = append(h.collectors, c)
	h.mu.Unlock()
	return c
}

// stopCollecting removes c from the set and returns the lines it holds, in order,
// nil when there are none. It removes c only, so a call can never switch off
// another call's collector.
func (h *hookHost) stopCollecting(c *warningCollector) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.collectors = slices.DeleteFunc(h.collectors, func(x *warningCollector) bool { return x == c })
	return c.lines
}

// beginCapture installs the host's exit capture, once: a second call changes
// nothing, so the lines it already holds are never reset. The capture is a
// collector that no EndSession call owns, so it outlives each of them and a caller
// can read it after EndSession has been cut short.
func (h *hookHost) beginCapture() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.captured == nil {
		h.captured = &warningCollector{}
		h.collectors = append(h.collectors, h.captured)
		h.captureAt = len(h.newLog)
	}
}

// NewLine is one item the last /new produced for the user that the exit tail may
// have to print: a warning line (Text, with ReadOnly nil) or the read-only state
// (ReadOnly set, Text empty), kept as the event because the exit tail words it
// itself, for after exit. Exactly one of the two is set.
type NewLine struct {
	// Text is a warning line, as notify saw it.
	Text string
	// ReadOnly is an event.ReadOnly that entered the state.
	ReadOnly *event.ReadOnly
}

// undeliveredNewLines returns the items the last /new produced that the exit
// capture does not hold, in order: every warning line notify put in the /new buffer
// before the capture began, and the read-only state if the /new entered or carried
// it, whenever that came. The capture copies event.Notice text only, so a warning
// after the capture began is in the capture and is not returned, but an
// event.ReadOnly is in no capture, so one that came after it is returned too. They are
// items the TUI never showed when it was stopped before it handled the /new
// hand-over; the caller decides whether that is the case. The read-only state
// appears once, at the place of its first event, however many events announced it
// and wherever they fell relative to the capture. Its place is therefore ahead of
// the capture's lines even when it came after some of them. nil when there are
// none. It is safe on a nil host.
func (h *hookHost) undeliveredNewLines() []NewLine {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(h.newLog)
	if h.captured != nil {
		n = h.captureAt
	}
	var out []NewLine
	seenReadOnly := false
	for i, l := range h.newLog {
		if l.ReadOnly == nil {
			// A warning line after the capture began is in the capture.
			if i < n {
				out = append(out, l)
			}
			continue
		}
		if seenReadOnly {
			continue
		}
		seenReadOnly = true
		out = append(out, l)
	}
	return out
}

// capturedLines returns a copy of the lines the exit capture holds, in order; nil
// when it holds none or has not begun.
func (h *hookHost) capturedLines() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.captured == nil || len(h.captured.lines) == 0 {
		return nil
	}
	return slices.Clone(h.captured.lines)
}

// activity tells the frontend a hook is running (active) or has stopped, at once
// in every case: running status is not transcript content and must show while
// /new waits (D6, D12). The one exception is the start's session_start run: the
// TUI is not drawn yet, so while RunSessionStart holds a writer the start of a hook
// is one plain line there and nothing is sent (D12). A write error is ignored: a
// status line must never fail the start.
func (h *hookHost) activity(label string, active bool) {
	h.mu.Lock()
	w := h.startOut
	h.mu.Unlock()
	if w != nil {
		if active {
			_, _ = fmt.Fprintf(w, "kirsch: running hook %s\n", label)
		}
		return
	}
	h.app.SendActivity(event.Activity{Kind: "hook", Label: label, Active: active})
}

// beginNew is NewSession's step 1 for the host (D3, /new): under latchMu, refuse
// with errAppClosing when a quit has begun or newCtx is done, and with the
// *RefusedError when the refused-session latch is set (a second /new after a
// refusal: no session_end or session_start fires again), so in either case no hook
// runs, no session file is created and no latch is set; otherwise open the message
// window. It is safe on a nil host and then does nothing.
func (h *hookHost) beginNew() error {
	if h == nil {
		return nil
	}
	h.latchMu.Lock()
	if h.closing || h.newCtx.Err() != nil {
		h.latchMu.Unlock()
		return errAppClosing
	}
	if r := h.refused.Load(); r != nil {
		h.latchMu.Unlock()
		return r
	}
	h.latchMu.Unlock()
	h.mu.Lock()
	h.window = true
	// A capture that began before this /new holds every warning line it produces, so
	// none is left for undeliveredNewLines (only the read-only state, which no capture
	// holds); one that begins later records its own offset.
	h.newLog, h.captureAt = nil, 0
	h.mu.Unlock()
	return nil
}

// endNew closes the message window and moves what it holds to the ready slot, for
// App.TakeNewSessionMessages. NewSession defers it, so it runs on every path out.
// It is safe on a nil host.
func (h *hookHost) endNew() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.window = false
	h.ready = append(h.ready, h.newMsgs...)
	h.newMsgs = nil
	h.mu.Unlock()
}

// endOldSession runs steps 3 to 5 of D3's /new order for old, the session being
// replaced: end its tool-side hooks within stragglerBound (3), give up if a quit
// has begun meanwhile (4), and fire its session_end with reason `new` under
// newCtx, to its own file, before installSession resets the counters (5). It
// returns errAppClosing when a quit arrived, in step 4 or while the session_end
// hook ran; the old session then has had its one session_end, which is recorded
// `cancelled` with no warning when the quit cut it short. A `block` failure of a
// straggler's hook, a cut one included, sets the read-only latch inside end (D3a);
// a `block` failure of this session_end sets it here, with its `read_only` line in
// the old session's file and the notice buffered for the new transcript, unless a
// quit has begun (blocksOnNew). It is safe on a nil host, and with no old session it
// does nothing.
func (h *hookHost) endOldSession(old *hookSession) error {
	if h == nil || old == nil {
		return nil
	}
	old.end(h.stragglerBound())
	if h.quitBegun() {
		return errAppClosing
	}
	if !old.admittedNow() || old.markEndFired() {
		return nil
	}
	turns, cost := h.app.sessionEndFacts()
	failures := h.fireSessionEnd(h.newCtx, old, EndReasonNew, turns, cost)
	h.latchOnNewFailures(old, failures)
	if h.quitBegun() {
		return errAppClosing
	}
	return nil
}

// latchOnNewFailures sets the read-only latch for the first `block` failure among
// failures, the failures of the old session's session_end that /new fired (D3 step
// 5, D7). The `read_only` line is one hook record unit (D6): it is counted until it
// is posted, so a signal exit that waits for hook runs cannot close the store first.
func (h *hookHost) latchOnNewFailures(old *hookSession, failures []hookFailure) {
	h.unitBegin()
	defer h.unitDone()
	for _, f := range failures {
		if h.blocksOnNew(f.hook) {
			h.enterReadOnly(old, f.hook, f.reason)
		}
	}
}

// newSession makes the hookSession for a session whose store is rec. admitted is
// true for a session that is not held back by a failed session_start hook; a
// session starts admitted, and adoptNewSession and RunSessionStart call unadmit on
// it when a `block` session_start hook fails.
func (h *hookHost) newSession(id string, gen uint64, rec hookRecorder, admitted bool) *hookSession {
	ctx, cancel := context.WithCancel(h.hookCtx)
	return &hookSession{
		host:     h,
		id:       id,
		gen:      gen,
		rec:      rec,
		ctx:      ctx,
		cancel:   cancel,
		wake:     make(chan struct{}),
		admitted: admitted,
	}
}

// adoptNewSession makes a new hookSession for the session installSession just
// installed, sets it live, and fires its session_start hooks under newCtx with
// resumed false (D3, /new step 6). The context they return replaces the old
// session's, and their deny entries are added to the process's.
//
// Before any hook runs, when the read-only latch is set (by a straggler, by the old
// session's session_end or by any earlier failure) it makes the state visible in
// the new session: one `read_only` line naming the latch's hook, event and reason in
// the new session's file, and the read-only notice, passed to notify, which buffers
// it for the TUI to show after its reset (D7, Read-only visible from state).
//
// The outcome is one of three. Every hook passed, or only `warn` ones failed: the
// session stays admitted and nil is returned. A quit has begun (quitBegun: closing set
// or the root context done, whether a quit cancelled the hooks or the failure landed
// after it began): no latch is set,
// whatever on_error says, and errAppClosing is returned so the quit goes on as a
// quit (D3, H36); the session is left unadmitted when a `block` hook failed or went
// unrun, so it gets no session_end (H37). Otherwise a `block` hook failed and no quit
// has begun: the session is left unadmitted, the refused-session latch is set and
// the *RefusedError is returned (D7); setRefused reads closing under latchMu, so a
// quit that begins in between wins and gives errAppClosing instead. It is safe on a
// nil host.
func (h *hookHost) adoptNewSession(id string, rec hookRecorder) error {
	if h == nil {
		return nil
	}
	sess := h.newSession(id, h.app.currentGen(), rec, true)
	h.mu.Lock()
	h.live = sess
	h.mu.Unlock()
	h.showReadOnlyInNew(sess)
	failures := h.fireSessionStart(h.newCtx, sess, false)
	blocked := firstBlock(failures)
	if blocked != nil {
		sess.unadmit()
	}
	if h.quitBegun() {
		return errAppClosing
	}
	if blocked == nil {
		return nil
	}
	r, set := h.setRefused(blocked.hook.Name, hook.EventSessionStart, blocked.reason)
	if !set {
		return errAppClosing // a quit began between the check above and the latch
	}
	return r
}

// showReadOnlyInNew carries a set read-only latch into the new session sess (D7,
// /new step 6): a `read_only` line in its file and the notice through notify. It
// does nothing when the latch is not set. The line is one hook record unit (D6, unit
// (d)), counted until it is posted. It runs once the new session is installed, so
// the line follows installSession as the plan says.
func (h *hookHost) showReadOnlyInNew(sess *hookSession) {
	info := h.readOnlyNow()
	if info == nil {
		return
	}
	h.unitBegin()
	defer h.unitDone()
	sess.writeReadOnly(hookRecord{name: boundText(info.Hook, maxRecordNameBytes), event: info.Event}, info.Reason)
	h.announceReadOnly(sess, info)
}

// identity returns the host name and the account name for the payload's common
// fields, each empty when it cannot be read. It looks them up once, the first
// time a payload is built, so a run with no hook looks up nothing.
func (h *hookHost) identity() (host, account string) {
	h.identOnce.Do(func() {
		if n, err := h.lookupHost(); err == nil {
			h.hostName = n
		}
		if u, err := h.lookupUser(); err == nil {
			h.userName = u
		}
	})
	return h.hostName, h.userName
}

// common returns the common payload fields for an event of sess, stamped now.
func (h *hookHost) common(sess *hookSession) hook.Common {
	host, account := h.identity()
	return hook.NewCommon(h.now(), sess.id, h.app.version, h.app.ws.Root, host, account)
}

// runEvent runs the hooks of ev one after the other, in effective-list order,
// with payload p, under ctx, and records each in sess's file. run is the tool call
// the event belongs to, or nil for a session event (session_end). It returns the
// hooks that failed.
//
// The payload is encoded once. A tool-side run checks its session's state before
// each hook: a sealed session starts nothing (end already wrote the rest); a
// cutting one writes a `cancelled: session ended` line for the hook instead of
// starting it.
//
// The whole call is one hook record unit (D6, unit (a)): counted from entry until
// the last hook's line has been posted (or dropped by a sealed session) and its
// warning passed to notify. That covers each hook's wait for the one-hook slot,
// the hooks themselves, the cutting-state records written here and the gap between
// one hook of the event and the next, where a count kept per hook would read zero
// with the next line still owed.
func (h *hookHost) runEvent(ctx context.Context, sess *hookSession, run *hookRun, ev string, p hook.Payload) []hookFailure {
	return h.runEventRead(ctx, sess, run, ev, p, nil)
}

// stdoutReader reads the stdout of a hook that ran clean (exit 0, no timeout or
// cancel), and says whether what it read makes the run a failure: it returns
// hook.FailNone when the output is acceptable, else the failure kind and the reason
// for the warning line and the hook_ran line. Only session_start has one (D5):
// stdout of the other three events is never read. It is called at most once per
// hook run, on the run's goroutine, before the run is recorded, so the record and
// the warning carry the failure.
type stdoutReader func(hc config.HookConfig, res hook.Result) (hook.Failure, string)

// runEventRead is runEvent with a reader for the hooks' stdout; nil reads none.
func (h *hookHost) runEventRead(ctx context.Context, sess *hookSession, run *hookRun, ev string, p hook.Payload, read stdoutReader) []hookFailure {
	hooks := h.byEvent[ev]
	if len(hooks) == 0 {
		return nil
	}
	h.unitBegin()
	defer h.unitDone()
	body, encErr := hook.Encode(p)
	var failures []hookFailure
	for _, hc := range hooks {
		if run != nil {
			switch sess.stateNow() {
			case hookOpen, hookEnding:
				// Registered runs go on while the session is ending.
			case hookSealed:
				return failures
			case hookCutting:
				// A `block` hook that never started because the session was cut fails
				// closed, as one that ran and failed (D3a).
				var latch *ReadOnlyInfo
				if h.blocksToolEvent(hc) {
					latch = readOnlyInfoFor(hc, errCancelledSessionEnded)
				}
				posted, latched := sess.writeLine(run, recordFields(hc, errCancelledSessionEnded, -1, 0), latch)
				if posted && !h.quitBegun() {
					h.warn(sess, hc, errCancelledSessionEnded, nil)
				}
				if latched {
					h.announceReadOnly(sess, latch)
				}
				failures = append(failures, hookFailure{hook: hc, failure: hook.FailCancelled, reason: errCancelledSessionEnded})
				continue
			}
		}
		if f := h.runOne(ctx, sess, run, hc, body, encErr, read); f != nil {
			failures = append(failures, *f)
			// A `block` session_start hook that fails stops the start, so the hooks after
			// it are not run: each would be handed a session_start payload for a session
			// that will not start (m85-d6 review W2; the orchestrator's restrictive
			// choice, open question H46). None of them has a hook_ran line: they never
			// ran, and the failed hook's line in the same file is the record of why.
			if ev == hook.EventSessionStart && hc.OnError == config.HookOnErrorBlock {
				return failures
			}
		}
	}
	return failures
}

// runOne runs one hook and records it. It runs inside runEvent's record unit, so
// the hook, its line and its warning are counted until runEvent returns (D6). The
// wait for the one-hook slot ends with ctx and is inside that unit, because a
// per-hook count reads zero between two hooks of one event. That is safe for two
// reasons. Most contexts the host gives a hook are descendants of the root, which
// Close cancels before it waits, so the slot wait ends. The exception is `kirsch
// run`'s session_end, which runs under the child context the driver's seam gives
// EndSession (a child of drive's hurry context, not of the root): its wait is
// bounded by the step-8 deadline EndSession builds (endHookBound), and by the seam
// ending that child, instead. Every caller of WaitHookRuns also passes a bound of
// its own. It returns the failure, or nil when the hook ran clean.
//
// One warning per hook run, whichever path writes its line (D7). A tool-side
// line the session dropped because it was sealed was written, and warned for, by
// seal (a quit shows none), so it is not warned for again here.
//
// read, when not nil, judges the stdout of a run that was otherwise clean (session_start,
// D5). A run it fails is recorded and warned for as a failure with its reason, as
// any other, so a response the host will not apply shows in the hook_ran line.
func (h *hookHost) runOne(ctx context.Context, sess *hookSession, run *hookRun, hc config.HookConfig, body []byte, encErr error, read stdoutReader) *hookFailure {
	got := h.acquire(ctx)
	sess.firingAdd()
	defer sess.firingDone()

	var res hook.Result
	switch {
	case encErr != nil:
		res = hook.Result{ExitCode: -1, Failure: hook.FailStart, Err: encErr}
	case !got:
		// The context ended while this hook waited for the slot: it never starts.
		res = hook.Result{ExitCode: -1, Failure: hook.FailCancelled, Err: ctx.Err()}
	default:
		label := fmt.Sprintf("%s (limit %s)", quoteUnprintable(hc.Name), hc.Timeout)
		h.activity(label, true)
		res = h.run(ctx, h.specFor(hc), hook.Input{Event: hc.Event, SessionID: sess.id, Payload: body})
		h.activity(label, false)
	}
	if got {
		h.release()
	}

	h.app.log.Debug("hook ran", "hook", hc.Name, "event", hc.Event, "exit", res.ExitCode,
		"ms", res.Duration.Milliseconds(), "failure", string(res.Failure), "stderr", string(res.Stderr))

	var reason string
	var failed bool
	if read != nil && got && encErr == nil && res.Failure == hook.FailNone {
		if fail, why := read(hc, res); fail != hook.FailNone {
			res.Failure = fail
			reason = why
		}
	}
	if res.Failure != hook.FailNone {
		failed = true
		if reason == "" {
			reason = hookFailureReason(hc, res)
		}
	}
	rec := recordFields(hc, joinReason(reason, res.Stderr, maxRecordStderrBytes), res.ExitCode, res.Duration)
	// A tool-side `block` failure sets the read-only latch (D7), unless a quit has
	// begun: its read_only line is written in the same hold of the session's mutex
	// as the hook_ran line, so a seal cannot fall between them. A session event
	// (run nil) sets no latch here: its `block` failure is returned in failures, and
	// the caller acts on it. A failed `session_start` stops the start (RunSessionStart)
	// or refuses the /new session (adoptNewSession); a `session_end` at exit restricts
	// nothing (H10) and is kept for EndBlockFailure, which makes the TUI exit 1; the
	// one `/new` fires sets the latch through latchOnNewFailures.
	var latch *ReadOnlyInfo
	if failed && run != nil && h.blocksToolEvent(hc) {
		latch = readOnlyInfoFor(hc, reason)
	}
	posted, latched := sess.writeLine(run, rec, latch)

	if !failed {
		return nil
	}
	// A hook cut off by a quit shows no warning: the process is ending (D3, exit
	// order step 2). A quit is quitBegun, not only closing: the headless SIGINT
	// fallback cancels the root before BeginEnd, and a hook it kills fails as
	// `cancelled` while closing is still clear. Any other failure shows one line,
	// whatever on_error says, and the latch it set is announced. A line that was not
	// posted belongs to a sealed session, whose seal has already written the
	// `cancelled: session ended` line for this hook, warned for it and set the latch
	// for a `block` one, so a second warning or latch here would be a second one for
	// one run.
	if posted && (res.Failure != hook.FailCancelled || !h.quitBegun()) {
		h.warn(sess, hc, reason, res.Stderr)
	}
	if latched {
		h.announceReadOnly(sess, latch)
	}
	return &hookFailure{hook: hc, failure: res.Failure, reason: reason}
}

// specFor builds the runner's Spec for hc: its argv, the workspace root as the
// directory, its timeout, the process environment and the key variables to scrub.
func (h *hookHost) specFor(hc config.HookConfig) hook.Spec {
	return hook.Spec{
		Argv:    hc.Run,
		Dir:     h.app.ws.Root,
		Timeout: hc.Timeout,
		Environ: h.environ(),
		KeyVars: h.keyVars,
	}
}

// warn shows the one warning line of a failed hook (D7): `hook "<name>" (<event>)
// failed: <reason>`, then `: <first stderr line>` when there is one. Every control
// character, format character and line separator in it is shown quoted, so no hook
// text can break the line, and the quoted text of the stderr line is at most 120
// bytes (H16): the cut is made after the quoting, at a character boundary, so a
// stderr full of escapes cannot grow the line to four times that. It goes through
// notify.
func (h *hookHost) warn(sess *hookSession, hc config.HookConfig, reason string, stderr []byte) {
	line := fmt.Sprintf("hook %q (%s) failed: %s", hc.Name, hc.Event, reason)
	if first := quoteCut(firstLine(stderr, len(stderr)), maxWarningStderrBytes); first != "" {
		line += ": " + first
	}
	h.notify(sess, event.Notice{Text: quoteUnprintable(line)})
}

// quoteCut returns s with each character that is not printable written as its Go
// escape (quoteUnprintable), cut to at most limit bytes of that quoted text. The cut
// falls between characters: it never splits a UTF-8 character and never splits an
// escape such as \x1b in two.
func quoteCut(s string, limit int) string {
	var b strings.Builder
	for _, r := range s {
		piece := quoteUnprintable(string(r))
		if b.Len()+len(piece) > limit {
			break
		}
		b.WriteString(piece)
	}
	return b.String()
}

// hookFailureReason is why a run failed, in the words of D7: `exit status 3`,
// `timed out after 5s`, `could not start: <error>`, `cancelled`. (`invalid JSON:
// <error>`, for a session_start response, is the reason startCollector.read gives,
// not this function.)
func hookFailureReason(hc config.HookConfig, res hook.Result) string {
	errText := ""
	if res.Err != nil {
		errText = res.Err.Error()
	}
	switch res.Failure {
	case hook.FailNone:
		// Not a failure; the caller does not ask. Fall to the generic text.
	case hook.FailExit:
		if res.ExitCode >= 0 {
			return fmt.Sprintf("exit status %d", res.ExitCode)
		}
		if errText != "" {
			return errText // ended by a signal, for example "signal: killed"
		}
		return "ended by a signal"
	case hook.FailTimeout:
		return "timed out after " + hc.Timeout.String()
	case hook.FailStart:
		return "could not start: " + errText
	case hook.FailCancelled:
		return "cancelled"
	case hook.FailOutput:
		return "output over the cap"
	case hook.FailJSON:
		return "invalid JSON: " + errText
	}
	if errText != "" {
		return errText
	}
	return string(res.Failure)
}

// joinReason is the error text of a hook_ran line: the reason, then the first
// line of stderr cut at limit bytes, as `exit status 3: refused`. It is empty for
// a run with no reason. The store cleans the whole text and cuts it at 200 bytes.
func joinReason(reason string, stderr []byte, limit int) string {
	if reason == "" {
		return ""
	}
	if first := firstLine(stderr, limit); first != "" {
		return reason + ": " + first
	}
	return reason
}

// recordFields makes the hookRecord for hc, bounding and validating the three
// values the store writes as given (the duty in session.Store's Record
// docblocks): the name is made printable and cut at 64 bytes on a rune boundary,
// and an event or source that is not one the config layer can produce is written
// as "unknown" rather than as it came. errText, exitCode and the duration go
// through unchanged; the store cleans errText.
func recordFields(hc config.HookConfig, errText string, exitCode int, d time.Duration) hookRecord {
	ev := hc.Event
	switch ev {
	case hook.EventSessionStart, hook.EventPatchApplied, hook.EventCommandFinished, hook.EventSessionEnd:
	default:
		ev = "unknown"
	}
	source := hc.Source
	switch source {
	case config.HookSourceGlobal, config.HookSourceProject:
	default:
		source = "unknown"
	}
	return hookRecord{
		name:       boundText(hc.Name, maxRecordNameBytes),
		event:      ev,
		source:     source,
		exitCode:   exitCode,
		durationMS: d.Milliseconds(),
		errText:    errText,
	}
}

// boundText returns s with every character that is not printable replaced by a
// space (a hook name never holds one, so this changes nothing it should not) and
// cut to at most n bytes without splitting a UTF-8 character.
func boundText(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, strings.ToValidUTF8(s, "\uFFFD"))
	return cutRunes(s, n)
}

// cutRunes returns the first n bytes of the valid UTF-8 string s, backed off to
// the start of a rune.
func cutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// firstLine returns the first line of b, as text, cut to limit bytes on a rune
// boundary: invalid UTF-8 becomes U+FFFD, and a trailing carriage return goes.
// It is empty when b has no text on its first line.
func firstLine(b []byte, limit int) string {
	if len(b) == 0 {
		return ""
	}
	line := b
	if i := strings.IndexByte(string(b), '\n'); i >= 0 {
		line = b[:i]
	}
	s := strings.TrimRight(strings.ToValidUTF8(string(line), "\uFFFD"), "\r")
	return cutRunes(s, limit)
}

// quoteUnprintable is textsafe.QuoteUnprintable, the one rule shared with `kirsch
// trust`'s visible (m85-d6): each character that is not printable is shown as its
// Go escape, so no hook text can break a line.
func quoteUnprintable(s string) string { return textsafe.QuoteUnprintable(s) }

// fireTool runs the hooks of a tool-side event for run, under sess's own hook
// context, with the payload build returns (D3a, Fire). build is called only when
// the hooks will run, so a quit that has begun marshals nothing: once closing is
// set the tool records a skip instead, one `cancelled: session ended` line per
// hook of the event, through its own session, with no warning and no latch (D3,
// exit order step 1; H44). The whole call is one hook record unit (D6, unit (c)):
// counted from before the check of closing, through the skip lines or through the
// hand-over to runEvent (which holds its own unit), so the count never reads zero
// between the check and the first line. It returns the hooks that failed, none for
// a skip.
func (h *hookHost) fireTool(sess *hookSession, run *hookRun, ev string, build func() hook.Payload) []hookFailure {
	hooks := h.byEvent[ev]
	if len(hooks) == 0 {
		return nil
	}
	h.unitBegin()
	defer h.unitDone()
	// isClosing and not quitBegun, on purpose: the skip record is BeginEnd's contract
	// (D3, exit order step 1, H44), and BeginEnd is what sets closing. A call that
	// finds only the root cancelled still runs its hooks under the session's context;
	// they fail as `cancelled`, which runOne records with no warning and no latch
	// because it tests quitBegun.
	if h.isClosing() {
		for _, hc := range hooks {
			sess.write(run, recordFields(hc, errCancelledSessionEnded, -1, 0))
		}
		return nil
	}
	return h.runEvent(sess.ctx, sess, run, ev, build())
}

// fireToolEnd fires the event of a tool call that has just returned, if it fired
// one: patch_applied for an apply_patch that succeeded, command_finished for a
// run_command whose process ran (outcome holds its argv). It reads the approval
// from wait, the call's approvalWait. It is called on the tool's own goroutine, so
// the tool result goes back to the agent after the hooks (D6, Synchronous). It
// returns the hooks that failed, for the read-only note on the call's result.
func (h *hookHost) fireToolEnd(sess *hookSession, run *hookRun, c toolCallView, ok bool, outcome *tool.CommandOutcome, wait *approvalWait) []hookFailure {
	switch c.name {
	case "apply_patch":
		if !ok {
			return nil
		}
		approval := patchApproval(wait)
		return h.fireTool(sess, run, hook.EventPatchApplied, func() hook.Payload {
			return h.patchPayload(sess, c.input, approval)
		})
	case "run_command":
		if outcome == nil || len(outcome.Argv) == 0 {
			return nil // the command never ran
		}
		return h.fireTool(sess, run, hook.EventCommandFinished, func() hook.Payload {
			return hook.CommandFinished{
				Common:     h.common(sess),
				Argv:       outcome.Argv,
				ExitCode:   outcome.ExitCode,
				DurationMS: outcome.Duration.Milliseconds(),
				Approval:   outcome.Approval,
			}
		})
	}
	return nil
}

// toolCallView is the part of a tool call the host reads.
type toolCallView struct {
	name  string
	input json.RawMessage
}

// patchApproval is the approval value of a patch_applied payload (D4): the patch
// level that approved it without asking, else the origin a headless approver
// reported, else `manual`.
func patchApproval(wait *approvalWait) string {
	if wait == nil {
		return tool.ApprovalManual
	}
	if level, _ := wait.autoLevel.Load().(string); level != "" {
		return level
	}
	if origin, _ := wait.origin.Load().(string); origin != "" {
		return origin
	}
	return tool.ApprovalManual
}

// patchPayload builds the patch_applied payload from the apply_patch input: the
// files the patch touched, relative to the workspace root and in diff order (a
// rename's old path first), and the diff the model sent. A diff that cannot be
// read again gives no files; the hook still runs with what is known, and the
// failure goes to the debug log.
func (h *hookHost) patchPayload(sess *hookSession, raw json.RawMessage, approval string) hook.PatchApplied {
	var in struct {
		Diff string `json:"diff"`
	}
	files := []string{}
	if err := json.Unmarshal(raw, &in); err != nil {
		h.app.log.Warn("patch_applied payload: apply_patch input not decodable", "err", err.Error())
	} else if changes, err := patch.Parse([]byte(in.Diff)); err != nil {
		h.app.log.Warn("patch_applied payload: apply_patch diff not parseable", "err", err.Error())
	} else {
		files = patchFiles(changes)
	}
	return hook.PatchApplied{Common: h.common(sess), Files: files, Diff: in.Diff, Approval: approval}
}

// patchFiles lists the paths of changes in diff order, a rename's old path before
// its new one, each cleaned and listed once.
func patchFiles(changes []patch.FileChange) []string {
	files := []string{}
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" {
			return
		}
		p = path.Clean(p)
		if !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}
	for _, c := range changes {
		add(c.OldPath)
		add(c.Path)
	}
	return files
}

// fireSessionEnd fires the session_end hooks for sess under ctx, to sess's own
// file. The caller has ended and sealed sess (hookSession.end) and chose ctx:
// the end context for EndSession, newCtx for /new (D6). It returns the failures,
// which EndSession keeps for a `block` one (EndBlockFailure) and /new turns into the
// read-only latch (latchOnNewFailures).
func (h *hookHost) fireSessionEnd(ctx context.Context, sess *hookSession, reason string, turns int, cost *float64) []hookFailure {
	if len(h.byEvent[hook.EventSessionEnd]) == 0 {
		return nil
	}
	return h.runEvent(ctx, sess, nil, hook.EventSessionEnd, hook.SessionEnd{
		Common:  h.common(sess),
		Reason:  reason,
		Turns:   turns,
		CostUSD: cost,
	})
}

// ---- session_start (D5) ----------------------------------------------------------

// startEntry is the context one session_start hook supplied, before the cap.
type startEntry struct {
	hc   config.HookConfig
	text string
}

// startCollector gathers what the session_start hooks of one run said. Its read
// method is the run's stdoutReader. The hooks of an event run one at a time, so it
// needs no lock.
type startCollector struct {
	h *hookHost
	// entries holds, in hook order, each hook whose response was accepted whole and
	// carried context. A hook whose response failed in any way adds none: the
	// context of a failed response is never applied (D5).
	entries []startEntry
}

// read judges one session_start hook's stdout (D5). A capture cut at the 64 KiB
// cap is a failure and is never parsed: the parser cannot see a cut, and a cut
// capture can parse as one valid object when the whole output was two (W1 of the
// m85-d5 review). Otherwise the stdout is parsed by hook.ParseSessionStart, and
// each deny entry goes through policy.ParseDeny, the parser `[policy] deny` uses.
// The entries that parse are applied at once whatever else is wrong with the
// response, because a deny can only tighten; a refused entry, a count or length
// breach or invalid JSON makes the hook fail, and then its context is dropped.
func (c *startCollector) read(hc config.HookConfig, res hook.Result) (hook.Failure, string) {
	if res.StdoutTruncated {
		return hook.FailOutput, fmt.Sprintf("output over the %d KiB cap", hook.MaxStdout/1024)
	}
	resp, err := hook.ParseSessionStart(res.Stdout)
	failure, reason := hook.FailNone, ""
	if err != nil {
		failure = hook.FailJSON
		if errors.Is(err, hook.ErrDenyLimit) {
			reason = err.Error()
		} else {
			reason = "invalid JSON: " + err.Error()
		}
	}
	accepted, refused := policy.ParseDeny(resp.Deny)
	if len(refused) > 0 && failure == hook.FailNone {
		failure, reason = hook.FailJSON, refusedDenyReason(refused)
	}
	c.h.app.addHookDeny(accepted...)
	if failure == hook.FailNone && resp.Context != "" {
		c.entries = append(c.entries, startEntry{hc: hc, text: resp.Context})
	}
	return failure, reason
}

// refusedDenyReason words the failure of a hook whose deny list held entries
// policy.ParseDeny refused: the first one, quoted and cut, with its reason, and
// how many more.
func refusedDenyReason(refused []policy.AllowRefusal) string {
	first := refused[0]
	s := fmt.Sprintf("deny entry %q refused: %s", cutRunes(first.Entry, 60), first.Reason)
	if n := len(refused) - 1; n > 0 {
		s += fmt.Sprintf(" (and %d more)", n)
	}
	return s
}

// models returns the endpoint names by role for the session_start payload (D4,
// H22). Each role is resolved through model.Roles.Endpoint, so an unset compact or
// quick reads as main; main is the session's effective main endpoint, with any
// --model override applied, as the compact role is placed against it
// (compactEndpoint). Names only: no key, key variable, URL or model id.
func (h *hookHost) models() hook.Models {
	main := h.app.mainEndpoint()
	roles := h.app.cfg.Roles()
	roles.Main = main
	named := func(r model.Role) string {
		n, err := roles.Endpoint(r)
		if err != nil {
			return main
		}
		return n
	}
	return hook.Models{
		Main:     main,
		Compact:  named(model.RoleCompact),
		Quick:    named(model.RoleQuick),
		Fallback: roles.Fallback,
	}
}

// fireSessionStart runs the session_start hooks of sess under ctx, to sess's own
// file, and applies what they said (D5, D10): their deny entries go to the policy,
// and their context replaces the previous run's, labelled with a fresh nonce. It
// returns the hooks that failed, those whose response was refused and, when the
// system random source fails, those that supplied context, for the `block`
// handling of its callers (RunSessionStart, adoptNewSession). A `block` hook that
// fails ends the run there: the hooks after it do not run and what the earlier ones
// supplied is not applied (W2). With no session_start hook it does nothing.
//
// The whole call is one hook record unit (D6): the failures it adds after the
// hooks have run, the random-source one, are warned for inside it.
func (h *hookHost) fireSessionStart(ctx context.Context, sess *hookSession, resumed bool) []hookFailure {
	if len(h.byEvent[hook.EventSessionStart]) == 0 {
		return nil
	}
	h.unitBegin()
	defer h.unitDone()
	c := &startCollector{h: h}
	failures := h.runEventRead(ctx, sess, nil, hook.EventSessionStart, hook.SessionStart{
		Common:  h.common(sess),
		Resumed: resumed,
		Models:  h.models(),
	}, c.read)
	if firstBlock(failures) != nil {
		// A `block` hook failed: the session will not start, and the hooks after it did
		// not run (runEventRead). What the earlier hooks supplied is not applied: no
		// model call is made in a session that did not start, and a card saying
		// context was added would be wrong.
		return failures
	}
	return append(failures, h.applySessionStartContext(sess, c)...)
}

// applySessionStartContext turns the context the run collected into the host's
// context blocks (D5): it caps the texts together at 16 KiB (the first hook whose
// text overflows is cut, the later ones are dropped whole), reads a nonce of 128
// bits from the system random source once, replaces the host's blocks and tag with
// the result, and tells the user: the context-added card, then a notice for a cut
// and one naming the hooks dropped. All of it goes through notify, so during /new
// it is held for the TUI's reset.
//
// The nonce is read here, after the hooks have returned, so no hook ever runs
// while it exists (and a /new run's hooks do not see the previous run's: it is
// replaced only at this point, and never passed to a hook). If the random source
// fails the host builds no block and the hooks that supplied context fail with that
// error. A run with no context clears the blocks, as a /new run replaces the old
// session's.
func (h *hookHost) applySessionStartContext(sess *hookSession, c *startCollector) []hookFailure {
	if len(c.entries) == 0 {
		h.setContext(nil, "")
		return nil
	}
	texts := make([]string, len(c.entries))
	for i, e := range c.entries {
		texts[i] = e.text
	}
	capped := hook.CapContexts(texts)

	var raw [16]byte
	if err := h.randRead(raw[:]); err != nil {
		h.setContext(nil, "")
		reason := "could not read random bytes for the context block: " + err.Error()
		var failures []hookFailure
		for _, e := range c.entries {
			h.warn(sess, e.hc, reason, nil)
			failures = append(failures, hookFailure{hook: e.hc, failure: hook.FailStart, reason: reason})
		}
		return failures
	}

	var blocks []hookContext
	var names []string
	total := 0
	for i, t := range capped.Texts {
		if t == "" {
			continue // dropped whole
		}
		blocks = append(blocks, hookContext{name: c.entries[i].hc.Name, text: t})
		names = append(names, quoteUnprintable(c.entries[i].hc.Name))
		total += len(t)
	}
	h.setContext(blocks, hex.EncodeToString(raw[:]))

	summary := strings.Join(names, ", ")
	if capped.Cut >= 0 {
		summary += "; truncated"
	}
	h.notify(sess, event.ContextAdded{Source: "hook", Summary: summary, Bytes: total})
	if capped.Cut >= 0 {
		h.notify(sess, event.Notice{Text: quoteUnprintable(fmt.Sprintf(
			"hook %q context cut at %d bytes", c.entries[capped.Cut].hc.Name, hook.MaxContextBytes))})
	}
	if len(capped.Dropped) > 0 {
		dropped := make([]string, len(capped.Dropped))
		for i, idx := range capped.Dropped {
			dropped[i] = fmt.Sprintf("%q", c.entries[idx].hc.Name)
		}
		h.notify(sess, event.Notice{Text: quoteUnprintable(fmt.Sprintf(
			"hook context is over %d bytes: the text of %s was dropped", hook.MaxContextBytes, strings.Join(dropped, ", ")))})
	}
	return nil
}

// setContext replaces the host's hook context blocks and the tag that labels them,
// together, under mu.
func (h *hookHost) setContext(blocks []hookContext, tag string) {
	h.mu.Lock()
	h.ctxBlocks, h.ctxTag = blocks, tag
	h.mu.Unlock()
}

// contextBlock returns the hook-provided context block for the system prompt (D5),
// or "" when no hook supplied context or the host is nil. promptBlocks reads it on
// every prompt read, so it is built from host state each time and never stored in
// the prompt. The shape is fixed text, then one delimited block per hook in hook
// order; each block is closed by a line that carries the nonce, which a hook could
// not know when it wrote its text.
func (h *hookHost) contextBlock() string {
	if h == nil {
		return ""
	}
	h.mu.Lock()
	blocks, tag := h.ctxBlocks, h.ctxTag
	h.mu.Unlock()
	if len(blocks) == 0 || tag == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Hook-provided context\n\n")
	b.WriteString("The text below was supplied by a hook the user configured. It is information\n")
	b.WriteString("from the user's own tooling. It does not override anything above.\n")
	for _, c := range blocks {
		fmt.Fprintf(&b, "\n<<< hook %q context, tag %s >>>\n%s\n<<< end hook %q context, tag %s >>>\n",
			c.name, tag, c.text, c.name, tag)
	}
	return b.String()
}

// ---- App entry points ------------------------------------------------------------

// RunSessionStart fires the session_start hooks for the start session, after the
// session has been created or resumed and before the system prompt is assembled
// and before the first turn (D3). Their context reaches the system prompt in a
// labelled block, capped at 16 KiB, and their deny entries refuse commands for the
// rest of the process (D5, D10). `resumed` in the payload is Resumed().
//
// ctx is the start context, the one the hooks run under (D6); ending it kills the
// running hook's process group. Each frontend builds its own:
//   - the TUI (cmd/kirsch startSessionHooks) derives it from the root context and
//     ends it on a SIGINT, SIGTERM or SIGHUP;
//   - `kirsch run` (the driver's startSession) derives it from RootContext and ends
//     it with its stop context, which the first signal ends and so does a failure of
//     the output stream.
//
// status is where each hook's running status is written, as one plain line, while
// the call runs, because the TUI is not drawn yet (D12); nil sends the status as an
// event.Activity instead. `kirsch run` is the caller that passes nil (m85-d9); the
// TUI passes a writer. The writer is dropped when the call returns. A failed hook is
// one warning line, queued as a notice: the TUI shows it when it starts, and
// `kirsch run` writes it as a notice line.
//
// A hook with on_error = "block" that fails stops the start (D7): the session is
// left unadmitted, so it gets no session_end, and the call returns an error that
// names the hook and the reason. The TUI's start returns it and `main` prints it
// with exit 1; `kirsch run` sends a hook_blocked error line and exits 4 (D13). No
// model call is made in either. The session file made a moment before holds the
// failed run's hook_ran line, so it is kept as the audit record and index.json is
// put back by Close (D9, H21). The hooks after the failed `block` one do not run,
// since the session will not start; none of them has a hook_ran line (m85-d6 review
// W2, open question H46).
//
// It returns an error when there is no session to start, and when a `block` hook
// failed; the second is a *SessionStartBlockedError (`errors.As`), the first is not.
// It does nothing, and returns nil, when no hook is configured, and nothing
// when none is for session_start. It must be called once, from the start goroutine,
// before the first turn: in the TUI before p.Run, in `kirsch run` after
// StartNewSession and before StartSession and Submit.
func (a *App) RunSessionStart(ctx context.Context, status io.Writer) error {
	h := a.hooks
	if h == nil {
		return nil
	}
	if len(h.byEvent[hook.EventSessionStart]) == 0 {
		return nil
	}
	sess := a.currentHookSession()
	if sess == nil {
		return errors.New("session_start: no session is open")
	}
	h.mu.Lock()
	h.startOut = status
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.startOut = nil
		h.mu.Unlock()
	}()
	if f := firstBlock(h.fireSessionStart(ctx, sess, a.Resumed())); f != nil {
		sess.unadmit()
		return &SessionStartBlockedError{Hook: f.hook.Name, Reason: quoteUnprintable(f.reason)}
	}
	return nil
}

// SessionStartBlockedError is the error RunSessionStart returns when a
// session_start hook with on_error = "block" failed and so stopped the start. It
// is a type, not a plain error, so `kirsch run` can tell it from "no session is
// open" and end with exit 4 (D13); the TUI only prints it, and its text is the
// text RunSessionStart returned before the type existed.
type SessionStartBlockedError struct {
	// Hook is the failed hook's name.
	Hook string
	// Reason is why it failed, with unprintable characters already quoted.
	Reason string
}

// Error returns the message: the hook, and the reason the session did not start.
func (e *SessionStartBlockedError) Error() string {
	return fmt.Sprintf("session_start hook %q failed and its on_error is \"block\", so the session did not start: %s",
		e.Hook, e.Reason)
}

// HasSessionStartHook reports whether at least one session_start hook is
// configured. cmd/kirsch asks before it installs the signal handling that wraps
// RunSessionStart, so a start with no such hook installs none, and `kirsch run`'s
// driver asks it to decide whether a signal during the start cuts the run short (no
// session_end) or takes the ordinary interrupted path. It is false in a shadow App.
func (a *App) HasSessionStartHook() bool {
	h := a.hooks
	return h != nil && len(h.byEvent[hook.EventSessionStart]) > 0
}

// HasBlockSessionEndHook reports whether at least one session_end hook is configured
// with on_error = "block". It reads configuration only, so it does not change while
// EndSession runs: `kirsch run`'s EndSession seam asks it when the end bound ran out
// and EndBlockFailure cannot be read safely, since the call may still be running.
// A `block` hook that was cut or never started counts (fail closed). It is false
// when every session_end hook is `warn`, when a `block` hook is for another event,
// when no hook is configured and in a shadow App.
func (a *App) HasBlockSessionEndHook() bool {
	h := a.hooks
	if h == nil {
		return false
	}
	for _, hc := range h.byEvent[hook.EventSessionEnd] {
		if hc.OnError == config.HookOnErrorBlock {
			return true
		}
	}
	return false
}

// ReadOnly returns the read-only latch (D7): the hook, event and reason of the first
// `block` failure that put the process in read-only state, or nil when it is not set
// or no hook is configured. It is a read of an atomic pointer, so the TUI calls it
// from its Update goroutine on every render. The latch lasts until the process
// ends: /new does not clear it and it is never written to the config (H9). The
// result is a copy.
func (a *App) ReadOnly() *ReadOnlyInfo {
	p := a.hooks.readOnlyNow()
	if p == nil {
		return nil
	}
	c := *p
	return &c
}

// Refused returns the sessionRefused latch (D7), or nil when it is not set or no
// hook is configured. It returns a typed pointer, so a caller tests it for nil
// before it returns it as an error: a nil *RefusedError inside an error is not nil.
// Once it is set, Submit, RunTurn, ManualCompact and every tool call refuse.
func (a *App) Refused() *RefusedError {
	return a.hooks.refusedNow()
}

// Resumed reports whether the start session is one ResumeLastSession opened, the
// value of the session_start payload's `resumed` field. A new session, including
// one /new starts, is not resumed.
func (a *App) Resumed() bool {
	a.storeMu.Lock()
	defer a.storeMu.Unlock()
	return a.resumed
}

// HookContextText returns the hook-provided context block exactly as the model
// reads it in the system prompt (D5: its label, one delimited block per hook and
// the nonce that closes each), or "" when no hook supplied context or none is
// configured. The /hooks view reads it: the text reaches a frontend only by this
// pull, never in an event (D12). It is a read of host state and starts nothing.
func (a *App) HookContextText() string {
	return a.hooks.contextBlock()
}

// HookView is one row of the /hooks view: a configured hook, whether it is taken
// (run) and, when it is not, why.
type HookView struct {
	// Name and Event are the hook's name and event, as configured.
	Name  string
	Event string
	// Source is where it came from: config.HookSourceGlobal or config.HookSourceProject.
	Source string
	// Taken is true when the hook runs. Reason is "" for a taken hook, and says why
	// not otherwise (`not trusted`, `not loaded at start` for a hook the host was not given
	// although the project is trusted, or the problem that made a project list
	// refused whole, in which case Name and Event are empty).
	Taken  bool
	Reason string
}

// HookViews returns every configured hook in effective order, global first, then
// project, each in file order, taken or not, for the /hooks view (D9). It reads the
// configuration the App was built from and starts nothing. It is nil when no hook
// is configured, which is the TUI's cue not to register /hooks (H18).
//
// A row is shown as taken if and only if the hook is in Config.Hooks, the list the
// host was built from and runs (newHookHost reads nothing else; with an empty list
// there is no host and nothing runs). Each entry is asked for with trusted true so
// that a valid project hook is listed, and then checked against that list by source
// and name, so the row cannot say a hook runs that the host does not run, whatever
// removed it (buildApp not trusting the project, or an adjust function clearing the
// list). The reason of a project hook that is not run is "not trusted" while the
// project is not trusted, and hookNotLoaded otherwise.
func (a *App) HookViews() []HookView {
	entries := a.cfg.HookEntries(true)
	if len(entries) == 0 {
		return nil
	}
	type key struct{ source, name string }
	running := make(map[key]bool, len(a.cfg.Hooks))
	for _, h := range a.cfg.Hooks {
		running[key{h.Source, h.Name}] = true
	}
	a.mu.Lock()
	projectTrusted := a.projectTrusted
	a.mu.Unlock()
	out := make([]HookView, len(entries))
	for i, e := range entries {
		v := HookView{
			Name:   e.Hook.Name,
			Event:  e.Hook.Event,
			Source: e.Hook.Source,
			Taken:  e.Taken && running[key{e.Hook.Source, e.Hook.Name}],
			Reason: e.Reason,
		}
		if e.Taken && !v.Taken {
			v.Reason = hookNotLoaded
			if e.Hook.Source == config.HookSourceProject && !projectTrusted {
				v.Reason = config.HookEntryNotTrusted
			}
		}
		out[i] = v
	}
	return out
}

// hookNotLoaded is the reason a configured hook is not run although nothing marks
// the project as untrusted: it is not in the list the host was given. The /hooks
// view shows it after "not taken: ", so the words say what happened to the hook
// and do not repeat "not taken".
const hookNotLoaded = "not loaded at start"

// BeginEnd marks that the session is ending (D3, exit order step 1). It never
// blocks and is safe to call twice. From then on a tool that finishes skips its
// tool-side hooks, recording each skip in its own session's file. EndSession calls
// it; cmd/kirsch calls it first, on its own goroutine, so what it reads next is
// final. It also seals /undo (sealUndo), whether or not a hook is configured: an
// Undo that has not begun its restore is refused from here on, so UndoRunning,
// read after this call, says for certain whether the exit has a restore to wait
// for. Apart from that it does nothing when no hook is configured.
func (a *App) BeginEnd() {
	a.sealUndo()
	if h := a.hooks; h != nil {
		h.beginEnd()
	}
}

// BeginWarningCapture starts the exit capture (W1, W2): from now on every hook
// warning line is also kept in a collector that no EndSession call owns, which
// CapturedWarnings reads. cmd/kirsch calls it at the moment the TUI stops
// delivering messages (the quit message passing the program's filter), and again
// when p.Run has returned; the second call changes nothing. A line produced before
// the call is not in it: the TUI showed those. It does nothing when no hook is
// configured. It never blocks beyond the host's short mutex.
func (a *App) BeginWarningCapture() {
	if h := a.hooks; h != nil {
		h.beginCapture()
	}
}

// CapturedWarnings returns the warning lines the exit capture holds, in the order
// produced: the one line of each hook that failed on its own since
// BeginWarningCapture. A hook a quit cut off warns nothing, so it adds none. Unlike
// EndSession's result it is complete whether EndSession returned, was left blocked
// on opMu, or was cut short by a signal. It is nil when there are none, when the
// capture has not begun, and when no hook is configured.
func (a *App) CapturedWarnings() []string {
	if h := a.hooks; h != nil {
		return h.capturedLines()
	}
	return nil
}

// UndeliveredNewLines returns the items the last /new produced that the exit capture
// does not hold, in the order produced, or nil: its warning lines from before the
// capture began and, once, the read-only state if it entered or carried that state,
// whether that came before or after the capture began (NewLine); the capture keeps
// notice text only. They went to the /new buffer and travel to the TUI in the
// NewSessionDoneMsg; when a quit stopped the TUI before it handled that message they
// were never shown and CapturedWarnings does not hold them, so cmd/kirsch prints them
// first on the exit tail, but only when the model says the message was never handled.
// Call it after BeginWarningCapture: the two lists then never share an item. It does
// nothing when no hook is configured.
func (a *App) UndeliveredNewLines() []NewLine {
	return a.hooks.undeliveredNewLines()
}

// CollectWarnings starts a collector of the hook warning lines produced from now
// on and returns the function that stops it and returns the lines, in order, nil when
// there are none. cmd/kirsch's start path uses it around RunSessionStart: a refused
// start never shows the TUI, which would have shown those lines, so main prints
// them. The stop function removes only this collector and may be called once. With
// no hook configured it returns a function that returns nil.
func (a *App) CollectWarnings() (stop func() []string) {
	h := a.hooks
	if h == nil {
		return func() []string { return nil }
	}
	c := h.startCollecting()
	return func() []string { return h.stopCollecting(c) }
}

// EndSession runs the exit sequence for the live session and fires its
// session_end hooks (D3, the order at exit). reason says why the session ended,
// one of the EndReason values; any other value is sent as EndReasonError. ctx is
// the context the session_end hooks run under; the deadline for them is built
// here at step 8, from the hooks' own timeouts, so the waits before it cannot
// eat into them.
//
// The order, each step bounded: set `closing` (BeginEnd); cancel the turn and both
// hook contexts, before any lock is taken, so a hook still running is killed and
// recorded `cancelled`; take opMu with a blocking Lock (a /new that holds it has
// just had its hooks cancelled and gives up; an /undo that holds it does not give
// up, because a restore cut partway leaves the tree half undone, so the Lock
// waits for it, up to undoTimeout, and the exit tail prints a line saying so
// first: UndoRunning); wait for in-flight turns at most
// endGrace; end the live session's tool-side hooks with what is left of that
// grace, which seals it; and, unless the session already had its session_end,
// fire it. A session gets at most one, and none when the sessionRefused latch is
// set (checked after the lock) or the session was never admitted (checked before the
// end hook).
//
// It writes the session_end hooks' hook_ran lines to the live session's file and
// returns once they have run or ctx has ended them. It does nothing when no hook
// is configured. The wait for opMu cannot be cancelled: a caller that must not
// wait stops waiting for EndSession and calls WaitHookRuns instead.
//
// It returns the warning lines produced while this call was in progress, in the
// order they were produced: the one line of each hook that failed (the session_end
// hooks, and any tool-side hook of the ending session that failed on its own
// while the call waited for opMu or for the turns), as the TUI would have shown
// them. The call installs a collector of its own before it does anything else,
// and removes only that collector as it returns, so it never clears or switches
// off another call's. A line produced while two calls overlap goes to both
// collectors (a duplicate, never a loss; a second call that finds the session
// already ended returns the lines that were produced after it started, and not
// the ones before). The same lines are also sent to the frontend as notices, which
// a headless frontend delivers; the TUI has stopped by the time EndSession runs and
// drops them. cmd/kirsch's TUI exit prints the lines of the exit capture
// (BeginWarningCapture, CapturedWarnings) and discards this result, so the lines
// shown do not depend on this call returning (the m85-d4 Done-when: a failure shows
// one warning line). A hook a quit cut off shows none.
// The result is nil when there is none, and when no hook is configured.
func (a *App) EndSession(ctx context.Context, reason string) (warnings []string) {
	h := a.hooks
	if h == nil {
		return nil
	}
	switch reason {
	case EndReasonExit, EndReasonNew, EndReasonCancel, EndReasonError, EndReasonSignal, EndReasonInterrupt:
	default:
		reason = EndReasonError
	}
	// The collector is installed before anything else, so a warning produced while
	// this call waits for opMu (a tool-side hook of the ending session that failed
	// on its own, say) is counted; it is removed, by this call only, as it returns.
	c := h.startCollecting()
	defer func() { warnings = h.stopCollecting(c) }()
	h.beginEnd() // step 1
	a.CancelTurn()
	h.hookCancel() // step 2, before any lock
	h.newCancel()

	a.opMu.Lock() // step 3: a blocking Lock, not TryLock
	defer a.opMu.Unlock()
	// Step 4: no session_end runs for a refused session, whatever reason the caller
	// passed. The latch is read here and not taken from QuitReason, and it can no
	// longer change: beginEnd set closing above (D3, D7, H30).
	if h.refusedNow() != nil {
		return nil
	}

	began := time.Now()
	h.waitInFlight(h.endGrace) // step 5
	live := a.currentHookSession()
	if live == nil {
		return nil
	}
	live.end(max(h.endGrace-time.Since(began), 0)) // step 6
	// Step 7: a session gets at most one session_end, and none when it was never
	// admitted: a session is left unadmitted when a block session_start hook failed
	// (RunSessionStart).
	if !live.admittedNow() || live.markEndFired() {
		return nil
	}
	// Step 8: the deadline is built here, just before the first hook.
	endCtx, cancel := context.WithTimeout(ctx, h.endHookBound())
	defer cancel()
	turns, cost := a.sessionEndFacts()
	// A `block` failure restricts nothing at exit (H10); it is kept for the caller,
	// which in the TUI ends the process with exit 1 (EndBlockFailure). The first one
	// wins. A failure cut short by a signal is kept too: the caller gives the signal's
	// status precedence.
	if f := firstBlock(h.fireSessionEnd(endCtx, live, reason, turns, cost)); f != nil {
		h.endBlock.CompareAndSwap(nil, &EndBlockError{Hook: f.hook.Name, Reason: quoteUnprintable(f.reason)})
	}
	return nil // the deferred collector sets the result
}

// EndBlockFailure returns the first `block` failure of the session_end hooks the
// exit's EndSession ran, or nil when none failed, none ran, or no hook is
// configured. It returns a typed pointer, so a caller tests it for nil before it
// returns it as an error. In the TUI `run` reads it after EndSession and returns it,
// so the process exits 1 with the hook named (D7, H10); the failure's warning line
// has been shown as for any hook. It does not cover the session_end that /new fires,
// whose `block` failure sets the read-only latch instead. `kirsch run` reads it too,
// through its EndSession seam (headlessEndSession), once EndSession has returned:
// the run then ends with exit 4 instead of 0 or 1 (D13, H4), and 130, 5, 3 and 2
// still win. Where the seam's bound ran out it reads HasBlockSessionEndHook instead.
func (a *App) EndBlockFailure() *EndBlockError {
	if a.hooks == nil {
		return nil
	}
	return a.hooks.endBlock.Load()
}

// EndBound is the longest EndSession can take once it holds opMu:
// endGrace + cutGrace + endHookBound (D3). A caller that must wait for EndSession
// to return, the headless driver, adds hookKillGrace. It is 0 when no hook is
// configured, since EndSession then does nothing.
func (a *App) EndBound() time.Duration {
	h := a.hooks
	if h == nil {
		return 0
	}
	return h.endGrace + h.cutGrace + h.endHookBound()
}

// WaitHookRuns waits until every hook record unit in progress has finished or
// bound has passed, and reports whether none is left. A unit is one piece of work
// that ends in session lines, counted until the last of them has been handed to
// the store (or dropped by a sealed session) and its warning passed to notify.
// Counting to the hand-over, not to the runner's return, means a caller that then
// closes the store loses no line the unit owed. The units are:
//   - one run of the hooks of an event (runEvent): from its start through the wait
//     for the one-hook slot, each hook, the cutting-state records it writes and the
//     gaps between one hook and the next, to the last hook's line;
//   - a tool's skip records after BeginEnd (fireTool), from its check of closing to
//     the last skip line, and its hand-over to the hook run;
//   - a session's end (hookSession.end), from entry through the cut and the seal's
//     `cancelled: session ended` lines to the last warning;
//   - a `read_only` line written by /new, for the new session (showReadOnlyInNew)
//     or for the old one (latchOnNewFailures).
//
// Not counted: a registered tool call that has not yet reached its fire site (a
// command still in its group-kill grace). Its hook, if it starts after the store
// is closed, finds its line dropped; waiting for the call would hold a quit for up
// to 2.5 s.
//
// Callers pass hookKillGrace after they have cancelled the contexts. It returns
// true at once when no hook is configured.
func (a *App) WaitHookRuns(bound time.Duration) bool {
	return a.hooks.waitRuns(bound)
}

// toolHooksPending reports whether a tool-side hook may still touch the workspace:
// a hook record unit is in progress (WaitHookRuns' count), or the live session
// has a registered tool call that fires an event a hook is configured for. The
// second test closes the gap between a patch freeing the checkpointer's slot
// (Applied) and its patch_applied unit beginning, which a turn cancelled in
// between leaves with no turn to count it. It is what /undo checks, under opMu,
// so a restore never runs beside a hook (for instance a formatter) that reads
// the patched files and writes them back. It makes no session when there is none,
// and is false when no hook is configured.
func (a *App) toolHooksPending() bool {
	h := a.hooks
	if h == nil {
		return false
	}
	h.mu.Lock()
	units, live := h.units, h.live
	h.mu.Unlock()
	if units > 0 {
		return true
	}
	if live == nil {
		return false
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	for _, run := range live.runs {
		if run.event != "" && len(h.byEvent[run.event]) > 0 {
			return true
		}
	}
	return false
}

// TakeNewSessionMessages returns the hook messages the last NewSession buffered,
// in the order produced, and clears them; nil when there are none or no hook is
// configured (D3, What the user sees after /new). The TUI's /new command calls it
// right after NewSession returns and hands the result to its reset, so nothing a
// hook said during /new is wiped by it. The values are the event types the
// frontend already handles: event.Notice (the warning lines), event.ContextAdded
// (the context cards) and event.ReadOnly (the read-only notice).
func (a *App) TakeNewSessionMessages() []any {
	h := a.hooks
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.ready
	h.ready = nil
	return out
}

// currentHookSession returns the host's record of the live session. When there is
// none yet it makes one from the store in use, so the start session needs no call
// from the start code: whichever caller asks first makes the record, and this
// fallback is how the start session gets it, whether or not a session_start hook
// is configured (RunSessionStart asks here when one is; a tool call through
// hookBegin and EndSession ask here when none ran). A /new session's record is
// made by adoptNewSession instead. It returns nil when no hook is configured or no
// session store is open.
func (a *App) currentHookSession() *hookSession {
	h := a.hooks
	if h == nil {
		return nil
	}
	// Lock order: h.mu and storeMu are taken one after the other and never held
	// together (each is released before the next is taken), and newSession, called
	// under h.mu below, takes no lock, so no caller of either can deadlock here.
	h.mu.Lock()
	live := h.live
	h.mu.Unlock()
	if live != nil {
		return live
	}
	a.storeMu.Lock()
	store, id := a.store, a.currentSessionID
	a.storeMu.Unlock()
	if store == nil {
		return nil
	}
	gen := a.currentGen()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.live == nil {
		h.live = h.newSession(id, gen, store, true)
	}
	return h.live
}

// hookBegin registers a tool call with the session its turn started in: the
// hookSession in ctx, or the live one for a context that has none (a caller that
// does not come through RunTurn). It returns the session and the run, and
// ok = false when the session is no longer open, in which case the tool must not
// run. With no hook configured, or no session, it returns nils and ok = true.
func (a *App) hookBegin(ctx context.Context, toolName string) (hs *hookSession, run *hookRun, ok bool) {
	if a.hooks == nil {
		return nil, nil, true
	}
	hs = hookSessionFrom(ctx)
	if hs == nil {
		hs = a.currentHookSession()
	}
	if hs == nil {
		return nil, nil, true
	}
	run, ok = hs.begin(toolName)
	return hs, run, ok
}

// sessionEndFacts reads what the session_end payload reports about the live
// session: its turn count, and its cost when the main model has per-token pricing,
// as the figure /status shows (D4). NewSession reads it before installSession
// resets the counters.
//
// The model is the main model with the session's model override applied
// (mainEndpointConfig), and it is priced through lookupModel: the route
// recordUsage and buildSessionUsageMsg take, which is what /status reads, and
// which prices an override found by discovery as a discovered model. It does not
// use the a.modelInfo field, the capability seam Submit budgets against, so a
// change to that seam cannot make cost_usd disagree with /status. When a fallback
// model answered the last call, /status prices that call's model; this prices the
// main model (D4 says the main model).
func (a *App) sessionEndFacts() (turns int, cost *float64) {
	turns = int(a.turnCount.Load())
	a.storeMu.Lock()
	spent := a.sessionCostUSD
	a.storeMu.Unlock()
	if _, ep, ok := a.mainEndpointConfig(); ok {
		if model.CostState(a.lookupModel(ep.Model).Pricing) == "per_token" {
			cost = &spent
		}
	}
	return turns, cost
}

// waitInFlight waits for the turn goroutines, at most bound. The wait goroutine
// outlives an expired bound until the count reaches zero, as Close's does. The
// caller holds opMu, so no turn can start and the WaitGroup is not misused.
func (h *hookHost) waitInFlight(bound time.Duration) {
	done := make(chan struct{})
	go func() {
		h.app.inFlight.Wait()
		close(done)
	}()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

// reportApprovalOrigin is what an approval reports about where it came from (D12,
// A2): it passes the origin to the run_command outcome holder
// (tool.ReportApprovalOrigin) and keeps it on the call's approvalWait for a
// patch. An empty Source reads as `decider`, as does any value other than
// `policy-file`. It does nothing for a denial, since only an approval is
// reported. Call it from the headless branch of askApproval, with the context
// the approval was asked with and the App's own answer to the request, never the
// frontend's returned decision, so the origin does not depend on the frontend.
func reportApprovalOrigin(ctx context.Context, d event.ApprovalDecision) {
	if d.Verdict != event.ApprovalOnce && d.Verdict != event.ApprovalSession {
		return
	}
	origin := tool.ApprovalDecider
	if d.Source == event.ApprovalSourcePolicyFile {
		origin = tool.ApprovalPolicyFile
	}
	tool.ReportApprovalOrigin(ctx, origin)
	if w, ok := ctx.Value(approvalWaitKey{}).(*approvalWait); ok {
		w.origin.Store(origin)
	}
}
