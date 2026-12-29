package app

// The hook host: the part of the app that runs the user's hooks (milestone 8.5,
// D1, D3, D3a, D4, D6, D7, D9, D12). This file holds what m85-d4 builds, the
// three events that fire from a tool call or from the end of a session
// (patch_applied, command_finished and session_end), and the seams that m85-d5
// and m85-d6 fill in. It imports no internal/tui (a test pins that): the host
// talks to a frontend only through the event types and the app's own senders.
//
// With no hook configured the host is never built: App.hooks stays nil, every
// method here that an App path calls is safe on a nil host, and nothing is
// marshalled, looked up or run.
//
// What is not here, and which deliverable adds it:
//   - session_start, RunSessionStart, the context block and its nonce, the deny
//     entries, and the session's `admitted` outcome: m85-d5. Until then a session
//     is admitted when it is created.
//   - on_error = "block": the read-only latch, the refused-session latch, the
//     read-only and refused checks in toolExecutor.Invoke, Submit, RunTurn and
//     ManualCompact, and the `read_only` line: m85-d6. In m85-d4 every failure
//     shows one warning line whatever on_error says (D7).
//   - the `/new` message buffer carries event.Notice only; m85-d5 and m85-d6 add
//     the context-added card and the read-only notice to it.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/hook"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/patch"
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
	// maxWarningStderrBytes is how much of a failed hook's first stderr line goes
	// in the warning line (D7).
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
// failures so that m85-d6 can act on on_error = "block"; m85-d4 only warns.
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
	// session_start hooks passed, or only warn ones failed (m85-d5; until then a
	// session is admitted when it is created).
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
// session-event run (run nil: session_end and, later, session_start) is written
// whatever the state, because its session is sealed before session_end fires.
//
// The line is posted with the mutex held, so a seal cannot slip between the
// check and the post. Posting is a channel send to the store's writer, not a
// disk write. It reports whether the line was posted.
func (s *hookSession) write(run *hookRun, r hookRecord) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run != nil {
		if s.state == hookSealed {
			s.host.app.log.Debug("hook record dropped: session sealed", "hook", r.name, "event", r.event)
			return false
		}
		run.recorded++
	}
	s.rec.RecordHookRan(r.name, r.event, r.source, r.exitCode, r.durationMS, r.errText)
	return true
}

// end stops the session taking hook work and writes every record it owes, in this
// order (D3a, End): the state moves to ending and new tool calls are refused;
// end waits until the registered runs have finished, bound has passed or the
// session's context is done (a quit cancels it); if runs remain it moves to
// cutting, so no further hook starts, cancels the context, which kills a running
// hook's process group, and waits at most cutGrace for those hooks to return and
// record themselves; then it seals the session and writes a `cancelled: session
// ended` line for each hook of each run still outstanding that has no line yet.
// Those lines also get a warning each unless a quit has begun (a quit shows
// none, D3). All of the session's lines are in its file when end returns, so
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
	// A quit shows no warning for a hook it cut off.
	if !s.host.isClosing() {
		for _, hc := range skipped {
			s.host.warn(s, hc, errCancelledSessionEnded, nil)
		}
	}
	// Nothing runs under the session's context from here: a later fire site finds
	// it sealed. Releasing it frees the child of hookCtx.
	s.cancel()
}

// seal moves the session to sealed and writes the `cancelled: session ended` line
// for each hook, of the event its tool would fire, that has no line yet, for each
// run still outstanding. It drops those runs, and returns the hooks it wrote for.
// M85-d6 sets the read-only latch for a `block` hook among them (D3a, fail
// closed); here they are only recorded. It is called only from end, inside end's
// record unit, so its lines are counted until they are posted.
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

	// latchMu guards closing. M85-d6 puts the sessionRefused latch under it too,
	// so the latch can no longer change once closing is set (D3, step 1).
	latchMu sync.Mutex
	closing bool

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
// hook run: it records a skip. M85-d6 adds that the refused-session latch can no
// longer change.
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
	}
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
// /new waits (D6, D12).
func (h *hookHost) activity(label string, active bool) {
	h.app.SendActivity(event.Activity{Kind: "hook", Label: label, Active: active})
}

// beginNew is NewSession's step 1 for the host (D3, /new): under latchMu, refuse
// with errAppClosing when a quit has begun or newCtx is done, so no hook runs, no
// session file is created and no latch is set; otherwise open the message window.
// M85-d6 adds the refused-session check here. It is safe on a nil host and then
// does nothing.
func (h *hookHost) beginNew() error {
	if h == nil {
		return nil
	}
	h.latchMu.Lock()
	if h.closing || h.newCtx.Err() != nil {
		h.latchMu.Unlock()
		return errAppClosing
	}
	h.latchMu.Unlock()
	h.mu.Lock()
	h.window = true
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
// `cancelled` with no warning when the quit cut it short. M85-d6 adds the
// read-only latch for a `block` failure of a straggler or of this session_end. It
// is safe on a nil host, and with no old session it does nothing.
func (h *hookHost) endOldSession(old *hookSession) error {
	if h == nil || old == nil {
		return nil
	}
	old.end(h.stragglerBound())
	if h.isClosing() {
		return errAppClosing
	}
	if !old.admittedNow() || old.markEndFired() {
		return nil
	}
	turns, cost := h.app.sessionEndFacts()
	h.fireSessionEnd(h.newCtx, old, EndReasonNew, turns, cost)
	if h.isClosing() {
		return errAppClosing
	}
	return nil
}

// newSession makes the hookSession for a session whose store is rec. admitted is
// true for a session that took no session_start hook yet (m85-d5 decides it).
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
// installed and sets it live (D3, /new step 6). M85-d5 fires session_start for it
// here, and m85-d6 writes the read_only line into its file when the latch is set;
// until then it is admitted at once. It is safe on a nil host.
func (h *hookHost) adoptNewSession(id string, rec hookRecorder) {
	if h == nil {
		return
	}
	sess := h.newSession(id, h.app.currentGen(), rec, true)
	h.mu.Lock()
	h.live = sess
	h.mu.Unlock()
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
				if sess.write(run, recordFields(hc, errCancelledSessionEnded, -1, 0)) && !h.isClosing() {
					h.warn(sess, hc, errCancelledSessionEnded, nil)
				}
				failures = append(failures, hookFailure{hook: hc, failure: hook.FailCancelled, reason: errCancelledSessionEnded})
				continue
			}
		}
		if f := h.runOne(ctx, sess, run, hc, body, encErr); f != nil {
			failures = append(failures, *f)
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
func (h *hookHost) runOne(ctx context.Context, sess *hookSession, run *hookRun, hc config.HookConfig, body []byte, encErr error) *hookFailure {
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
	if res.Failure != hook.FailNone {
		failed = true
		reason = hookFailureReason(hc, res)
	}
	rec := recordFields(hc, joinReason(reason, res.Stderr, maxRecordStderrBytes), res.ExitCode, res.Duration)
	posted := sess.write(run, rec)

	if !failed {
		return nil
	}
	// A hook cut off by a quit shows no warning: the process is ending (D3, exit
	// order step 2). Any other failure shows one line, whatever on_error says;
	// m85-d6 adds the read-only latch for on_error = "block" here, unless a quit
	// has begun. A line that was not posted belongs to a sealed session, whose seal
	// has already written the `cancelled: session ended` line for this hook and
	// warned for it, so a second warning here would be a second line for one run.
	if posted && (res.Failure != hook.FailCancelled || !h.isClosing()) {
		h.warn(sess, hc, reason, res.Stderr)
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
// failed: <reason>`, then `: <first stderr line>` cut at 120 bytes when there is
// one. Every control character, format character and line separator in it is
// shown quoted, so no hook text can break the line. It goes through notify.
func (h *hookHost) warn(sess *hookSession, hc config.HookConfig, reason string, stderr []byte) {
	line := fmt.Sprintf("hook %q (%s) failed: %s", hc.Name, hc.Event, reason)
	if first := firstLine(stderr, maxWarningStderrBytes); first != "" {
		line += ": " + first
	}
	h.notify(sess, event.Notice{Text: quoteUnprintable(line)})
}

// hookFailureReason is why a run failed, in the words of D7: `exit status 3`,
// `timed out after 5s`, `could not start: <error>`, `cancelled`. (`invalid JSON:
// <error>` is m85-d5's, for a session_start response.)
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

// quoteUnprintable returns s with each character that is not printable written as
// its Go escape (\n, \x1b, \u2028): control characters, format characters such as
// a bidirectional override, and the Unicode line and paragraph separators U+2028
// and U+2029, which end a displayed line though they are not control characters.
// It is the rule of cmd/kirsch's visible, applied to each character, so one odd
// character does not quote the whole line. M85-d6 moves the shared rule to one
// helper.
func quoteUnprintable(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		q := strconv.QuoteRune(r)
		b.WriteString(q[1 : len(q)-1])
	}
	return b.String()
}

// fireTool runs the hooks of a tool-side event for run, under sess's own hook
// context, with the payload build returns (D3a, Fire). build is called only when
// the hooks will run, so a quit that has begun marshals nothing: once closing is
// set the tool records a skip instead, one `cancelled: session ended` line per
// hook of the event, through its own session, with no warning and no latch (D3,
// exit order step 1; H44). The whole call is one hook record unit (D6, unit (c)):
// counted from before the check of closing, through the skip lines or through the
// hand-over to runEvent (which holds its own unit), so the count never reads zero
// between the check and the first line.
func (h *hookHost) fireTool(sess *hookSession, run *hookRun, ev string, build func() hook.Payload) {
	hooks := h.byEvent[ev]
	if len(hooks) == 0 {
		return
	}
	h.unitBegin()
	defer h.unitDone()
	if h.isClosing() {
		for _, hc := range hooks {
			sess.write(run, recordFields(hc, errCancelledSessionEnded, -1, 0))
		}
		return
	}
	h.runEvent(sess.ctx, sess, run, ev, build())
}

// fireToolEnd fires the event of a tool call that has just returned, if it fired
// one: patch_applied for an apply_patch that succeeded, command_finished for a
// run_command whose process ran (outcome holds its argv). It reads the approval
// from wait, the call's approvalWait. It is called on the tool's own goroutine, so
// the tool result goes back to the agent after the hooks (D6, Synchronous).
func (h *hookHost) fireToolEnd(sess *hookSession, run *hookRun, c toolCallView, ok bool, outcome *tool.CommandOutcome, wait *approvalWait) {
	switch c.name {
	case "apply_patch":
		if !ok {
			return
		}
		approval := patchApproval(wait)
		h.fireTool(sess, run, hook.EventPatchApplied, func() hook.Payload {
			return h.patchPayload(sess, c.input, approval)
		})
	case "run_command":
		if outcome == nil || len(outcome.Argv) == 0 {
			return // the command never ran
		}
		h.fireTool(sess, run, hook.EventCommandFinished, func() hook.Payload {
			return hook.CommandFinished{
				Common:     h.common(sess),
				Argv:       outcome.Argv,
				ExitCode:   outcome.ExitCode,
				DurationMS: outcome.Duration.Milliseconds(),
				Approval:   outcome.Approval,
			}
		})
	}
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
// the end context for EndSession, newCtx for /new (D6). It returns the failures
// for m85-d6's `block` handling.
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

// ---- App entry points ------------------------------------------------------------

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
// fire it. A session gets at most one. M85-d6 adds the refused-session stop after
// the lock and the admitted check before the end hook.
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
	// Step 4, m85-d6: stop here when the sessionRefused latch is set.

	began := time.Now()
	h.waitInFlight(h.endGrace) // step 5
	live := a.currentHookSession()
	if live == nil {
		return nil
	}
	live.end(max(h.endGrace-time.Since(began), 0)) // step 6
	// Step 7: a session gets at most one session_end, and none when it was never
	// admitted (m85-d5 and m85-d6 leave a session unadmitted when a block
	// session_start hook failed or went unrun; until then every session is
	// admitted when it is created).
	if !live.admittedNow() || live.markEndFired() {
		return nil
	}
	// Step 8: the deadline is built here, just before the first hook.
	endCtx, cancel := context.WithTimeout(ctx, h.endHookBound())
	defer cancel()
	turns, cost := a.sessionEndFacts()
	h.fireSessionEnd(endCtx, live, reason, turns, cost)
	return nil // the deferred collector sets the result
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
//     `cancelled: session ended` lines to the last warning.
//
// Not counted: a registered tool call that has not yet reached its fire site (a
// command still in its group-kill grace). Its hook, if it starts after the store
// is closed, finds its line dropped; waiting for the call would hold a quit for up
// to 2.5 s. M85-d6's `read_only` line of /new is a unit of its own, added there.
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
// frontend already handles (event.Notice here).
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
// from the start code: m85-d5's RunSessionStart creates that record itself, and
// this fallback then only serves a session started some other way (a test). It
// returns nil when no hook is configured or no session store is open.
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

// reportApprovalOrigin is what a headless approver's answer reports about where
// it came from (D12, A2): it passes the origin to the run_command outcome holder
// (tool.ReportApprovalOrigin) and keeps it on the call's approvalWait for a
// patch. An empty Source reads as `decider`, as does any value other than
// `policy-file`. It does nothing for a denial, since only an approval is
// reported. Call it from the headless branch of askApproval, with the context
// the approval was asked with.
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
