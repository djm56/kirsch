package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/textsafe"
)

// The exit codes of `kirsch run`. 0, 2, 3, 4, 5 and 130 are the milestone's
// (m8-d2). 1 is every other failure: a usage or configuration error, a session
// that could not start, an output stream that failed or lost lines, a turn that
// ended in a way none of the listed codes names. 129 and 143 are the signal
// forms of 130, for SIGHUP and SIGTERM (128 plus the signal number).
const (
	exitDone        = 0
	exitFailure     = 1
	exitMaxTurns    = 2
	exitBudget      = 3
	exitDenied      = 4
	exitProvider    = 5
	exitSIGHUP      = 129
	exitInterrupted = 130
	exitSIGTERM     = 143
)

// The Status values the driver writes in the session_ended line.
const (
	statusDone        = "done"
	statusMaxTurns    = "max_turns"
	statusBudget      = "budget"
	statusDenied      = "denied"
	statusProvider    = "provider_error"
	statusError       = "error"
	statusInterrupted = "interrupted"
)

// budgetNoticePrefix starts the notice the app sends, followed by a
// TurnComplete, when Submit refuses a turn because the session cost cap would be
// passed (costCapNotice in internal/app/budget.go). The app gives that refusal no
// event of its own, so the driver recognises it by this text. The match is
// coupling to a string in another package. This package cannot reach the app's
// unexported costCapNotice, so TestCostCapNoticeText in internal/app pins the
// prefix instead and fails if the wording moves. A typed event for the refusal,
// in internal/app, is the proper fix and is not part of m8-d2.
const budgetNoticePrefix = "budget cap reached"

// runOutcome is what the observer learned from the events of one run, in the
// order they reached Send. It is the input of exitCodeFor and statusFor.
type runOutcome struct {
	// Denied counts approval requests the frontend saw and denied: one per
	// approval_denied line jsonfe writes (an orphan denial writes no line and is
	// not counted).
	Denied int
	// Completed is set by a turn_complete and Cancelled by a turn_cancelled.
	Completed, Cancelled bool
	// TurnErrKind and TurnErrMsg are the kind and message of the last turn_error,
	// empty when there was none.
	TurnErrKind, TurnErrMsg string
	// BudgetRefused is set when Submit refused the turn for the cost cap.
	BudgetRefused bool
	// Errored is set by an error event: an infrastructure failure such as a
	// session log that would not flush.
	Errored bool
	// ReadOnly is set by a read_only event with Active true: a `block` hook of
	// patch_applied or command_finished failed and the App refuses every change from
	// then on (m85-d9). The run ends with exit 4 for it (H4), as for a denial.
	ReadOnly bool
	// CostUSD and PerToken come from the last session_usage line. PerToken is
	// true only when the cost state is "per_token", the one state where CostUSD
	// means money.
	CostUSD  float64
	PerToken bool
}

// observer wraps a headless frontend. It reads every event on its way to the
// inner frontend, keeps the facts the exit code needs (runOutcome), and prints
// progress lines when progress is not nil. It forwards Send, Decide, Emits and
// Close, so it satisfies event.HeadlessFrontend as SetHeadless requires: a
// wrapper that dropped Decide or Emits would not compile.
//
// It observes in Send, ahead of the inner Send, because Send is the point at
// which the app's outbox hands an item over, in order. Decide is counted there
// too: the app sends approval_requested and waits for delivery before it calls
// Decide, so the request is always seen first.
//
// Send is called from the outbox goroutine and Decide from tool goroutines, so
// the state is behind a mutex.
type observer struct {
	inner    event.HeadlessFrontend
	capUSD   float64
	progress io.Writer

	mu       sync.Mutex
	out      runOutcome
	requests map[int64]struct{} // approval IDs Send has seen and Decide has not answered

	// shadow is what a shadow run's report needs: the proposals in the order they
	// were sent and the refusals by kind. It is empty outside a shadow run. Its
	// memory is bounded by the run caps of the proposals (256 of at most 256 KiB, 8
	// MiB in all).
	shadow shadowFacts

	barrier     chan struct{}
	barrierOnce sync.Once

	// Progress lines go through lines to a writer goroutine, so a stderr that
	// nobody drains cannot block Send, and with it the outbox (design 3.3: a run
	// must end). A full buffer drops the line and counts it in dropped. quit asks
	// the writer to finish, and writerDone closes when it has.
	lines      chan string
	dropped    atomic.Int64
	quit       chan struct{}
	quitOnce   sync.Once
	writerDone chan struct{}
}

// progressBuffer is how many progress lines may wait for stderr. A run writes
// about one line per event, so this is generous; past it lines are dropped.
const progressBuffer = 256

// barrierMsg is a private event the driver queues after the last turn has
// ended. The outbox delivers items in order, so when Send receives it, every
// event of the run has already been observed. The frontend ignores unknown
// values, and Emits is false for it, so it is never a line.
type barrierMsg struct{}

// newObserver wraps inner. capUSD is the session cost cap in force (0 for none),
// which the observer compares with the session_usage totals. progress, when not
// nil, gets one plain line per notable event, written by a goroutine of its own
// that stopProgress ends.
func newObserver(inner event.HeadlessFrontend, capUSD float64, progress io.Writer) *observer {
	o := &observer{
		inner:      inner,
		capUSD:     capUSD,
		progress:   progress,
		requests:   map[int64]struct{}{},
		barrier:    make(chan struct{}),
		quit:       make(chan struct{}),
		writerDone: make(chan struct{}),
	}
	if progress != nil {
		o.lines = make(chan string, progressBuffer)
		go o.writeProgress()
	} else {
		close(o.writerDone)
	}
	return o
}

// writeProgress is the progress writer goroutine. It writes each queued line and,
// once quit is closed, whatever is still queued, then returns. A write error is
// ignored: progress is a courtesy. A write that blocks holds only this goroutine.
func (o *observer) writeProgress() {
	defer close(o.writerDone)
	for {
		select {
		case l := <-o.lines:
			_, _ = io.WriteString(o.progress, l)
		case <-o.quit:
			for {
				select {
				case l := <-o.lines:
					_, _ = io.WriteString(o.progress, l)
				default:
					return
				}
			}
		}
	}
}

// stopProgress asks the progress writer to flush what is queued and stop, and
// waits at most wait for it. It returns false when the writer was still blocked
// in a write at that point (stderr is not being read); the goroutine is then left
// behind, which is harmless in a process that is about to exit. Lines said after
// it are queued or dropped and never written. Safe to call more than once.
func (o *observer) stopProgress(wait time.Duration) bool {
	o.quitOnce.Do(func() { close(o.quit) })
	select {
	case <-o.writerDone:
		return true
	case <-time.After(wait):
		return false
	}
}

// Send records msg, then hands it to the inner frontend.
func (o *observer) Send(msg any) {
	o.observe(msg)
	o.inner.Send(msg)
}

// Close closes the inner frontend and returns its error.
func (o *observer) Close() error { return o.inner.Close() }

// Emits reports what the inner frontend does. barrierMsg is not emitted.
func (o *observer) Emits(msg any) bool {
	if _, ok := msg.(barrierMsg); ok {
		return false
	}
	return o.inner.Emits(msg)
}

// Decide hands the App's answer to the inner frontend, says what came back, and
// counts the result when it is a denial of a request Send saw. That is the rule
// jsonfe uses for writing an approval_denied line (an ID it never saw is an
// orphan denial and writes none), so the count equals the number of
// approval_denied lines. A denial is any verdict other than ApprovalOnce, not
// only ApprovalDeny: the App treats an unknown value as a denial, so it counts as
// one here. The progress line follows the request's own line: "approval granted
// (<source>)" or "approval denied (<source>): <reason>".
func (o *observer) Decide(req event.ApprovalRequested, answer event.ApprovalDecision) event.ApprovalDecision {
	d := o.inner.Decide(req, answer)
	o.mu.Lock()
	_, seen := o.requests[req.ID]
	if seen {
		delete(o.requests, req.ID)
		if d.Verdict != event.ApprovalOnce {
			o.out.Denied++
		}
	}
	o.mu.Unlock()
	if seen {
		src := string(d.Source)
		if src == "" {
			src = string(event.ApprovalSourceDecider)
		}
		if d.Verdict == event.ApprovalOnce {
			o.say("approval granted (" + src + ")")
		} else {
			o.say("approval denied (" + src + "): " + d.Reason)
		}
	}
	return d
}

// Refused says on the progress stream that a tool refused something by policy
// before it asked for an approval (design 8.4): "approval refused (<source>):
// <reason>". The App calls it, through an optional interface, when an approval
// file is loaded and in every shadow run, whose refusing tools report here with
// the kind "tool" (or "command" for run_command). The count is the App's
// (RefusedApprovals); this only writes the line.
func (o *observer) Refused(source, reason string) {
	o.mu.Lock()
	o.shadow.countRefusal(reason)
	o.mu.Unlock()
	o.say("approval refused (" + source + "): " + reason)
}

// ShadowFacts returns a copy of what the observer collected for a shadow run's
// report: the proposals, in order, and the refusals by kind. The proposals' slices
// are shared with the observer and are never written after they were sent.
func (o *observer) ShadowFacts() shadowFacts {
	o.mu.Lock()
	defer o.mu.Unlock()
	f := o.shadow
	f.proposals = append([]event.PatchProposed(nil), o.shadow.proposals...)
	f.denied = o.out.Denied
	return f
}

// Outcome returns a copy of what has been observed so far.
func (o *observer) Outcome() runOutcome {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.out
}

// observe updates the outcome for msg and writes its progress line.
//
// event.Nudge (m8-d8) has no case here, deliberately: it is an event line only.
// It never reaches runOutcome, so it cannot change an exit code, a status or the
// turn count, and it writes no progress line in plain mode.
func (o *observer) observe(msg any) {
	switch m := msg.(type) {
	case barrierMsg:
		o.barrierOnce.Do(func() { close(o.barrier) })
	case event.ApprovalRequested:
		o.mu.Lock()
		o.requests[m.ID] = struct{}{}
		o.mu.Unlock()
		o.say("approval requested: " + m.Description)
	case event.TurnComplete:
		o.update(func(r *runOutcome) { r.Completed = true })
	case event.TurnCancelled:
		o.update(func(r *runOutcome) { r.Cancelled = true })
	case event.TurnError:
		o.update(func(r *runOutcome) { r.TurnErrKind, r.TurnErrMsg = m.Kind, m.Message })
		o.say("turn error (" + m.Kind + "): " + m.Message)
	case event.Error:
		o.update(func(r *runOutcome) { r.Errored = true })
		o.say("error (" + m.Kind + "): " + m.Message)
	case event.Notice:
		if strings.HasPrefix(m.Text, budgetNoticePrefix) {
			o.update(func(r *runOutcome) { r.BudgetRefused = true })
		}
		o.say("notice: " + m.Text)
	case event.StatusWarning:
		o.say("warning: " + m.Text)
	case event.ToolStarted:
		o.say("tool " + m.Name + " " + m.Target)
	case event.SessionUsage:
		o.update(func(r *runOutcome) { r.CostUSD, r.PerToken = m.CostUSD, m.CostState == "per_token" })
	case event.ContextAdded:
		// Hook context. The line names the source and the hooks and counts bytes; the
		// text itself is never printed, here or in the event stream.
		o.say("context added: " + m.Summary + " (" + strconv.Itoa(m.Bytes) + " bytes)")
	case event.ReadOnly:
		// Only entering the state counts: the line the App sends on leaving one (none
		// in a run today) must not turn a run's code into 4. The progress line names
		// the hook and the event, and the reason the hook gave.
		if m.Active {
			o.update(func(r *runOutcome) { r.ReadOnly = true })
			o.say("read-only: " + m.Source + " (" + m.Event + "): " + m.Reason)
		}
	case event.PatchProposed:
		// The App sends it after the session file holds the line. The diff is the exact
		// text here; the frontend scrubs its own copy and the report scrubs again.
		o.mu.Lock()
		o.shadow.proposals = append(o.shadow.proposals, m)
		o.mu.Unlock()
		o.say("patch proposed #" + strconv.Itoa(m.N) + ": " + proposalPaths(m))
	}
}

// update runs f on the outcome under the mutex.
func (o *observer) update(f func(*runOutcome)) {
	o.mu.Lock()
	f(&o.out)
	o.mu.Unlock()
}

// say queues one progress line, cleaned: text a model or a tool wrote goes
// through textsafe.Scrub, and its newlines become spaces so one event stays one
// line. It never blocks: when the writer is behind and the buffer is full the
// line is dropped and counted, because the exit code and the event stream do not
// depend on progress and a stuck stderr must not stall delivery.
func (o *observer) say(s string) {
	if o.progress == nil {
		return
	}
	s = strings.NewReplacer("\n", " ", "\t", " ").Replace(textsafe.Scrub(s))
	select {
	case o.lines <- fmt.Sprintf("kirsch: %s\n", s):
	default:
		o.dropped.Add(1)
	}
}

// budgetExceeded reports whether the run hit the cost cap: Submit refused the
// turn for it, or the session's cost is above a cap that is set. The second
// case is a turn that started under the cap and finished above it, which the
// app allows (the cap is checked once, before the turn).
func (r runOutcome) budgetExceeded(capUSD float64) bool {
	return r.BudgetRefused || (capUSD > 0 && r.PerToken && r.CostUSD > capUSD)
}

// providerKind reports whether a turn_error kind is the provider's side:
// "auth" (no key) and "provider" (the client could not be built) are Submit's
// refusals, and "turn_error" is what the app calls every other failure inside a
// turn, in practice the provider's. max_turns_exceeded and context_overflow are
// not.
func providerKind(kind string) bool {
	return kind == "auth" || kind == "provider" || kind == "turn_error"
}

// exitCodeFor maps the run's own result to an exit code. A signal and an output
// failure are not in it: the driver puts them ahead (130 first, then an output
// failure, then this). The order here is the one D13 of the hooks design fixes
// for the codes the two designs share: 5, 3 and 2 win over 4, and 4 wins over 0.
// 4 is a denial or a read-only state a `block` hook caused (H4); it also wins over
// 1, as a denial always did. Any turn that did not end in turn_complete, and any
// other failure, is 1.
func exitCodeFor(o runOutcome, capUSD float64) int {
	switch {
	case providerKind(o.TurnErrKind):
		return exitProvider
	case o.budgetExceeded(capUSD):
		return exitBudget
	case o.TurnErrKind == "max_turns_exceeded":
		return exitMaxTurns
	case o.Denied > 0 || o.ReadOnly:
		return exitDenied
	case o.TurnErrKind != "" || o.Errored || o.Cancelled || !o.Completed:
		return exitFailure
	default:
		return exitDone
	}
}

// statusFor is the session_ended Status that matches exitCodeFor.
func statusFor(code int) string {
	switch code {
	case exitDone:
		return statusDone
	case exitMaxTurns:
		return statusMaxTurns
	case exitBudget:
		return statusBudget
	case exitDenied:
		return statusDenied
	case exitProvider:
		return statusProvider
	case exitInterrupted, exitSIGHUP, exitSIGTERM:
		return statusInterrupted
	default:
		return statusError
	}
}

// turnsRan is the SessionEnded.Turns value: 1 when a turn ran, 0 when Submit
// refused the request before one started. The driver submits one task, so there
// is no other count, and the app has no turn-count accessor yet (design 2.5).
// The refusals are the Submit ones: a busy or missing session, a missing key, a
// client that could not be built, and the cost cap. A context_overflow is counted
// as a turn, because the app sends it both before and inside one.
func (o runOutcome) turnsRan() int {
	switch o.TurnErrKind {
	case "busy", "config", "auth", "session_store", "provider":
		return 0
	}
	if o.BudgetRefused {
		return 0
	}
	return 1
}

// reportSink is the writer jsonfe writes to when --json is not given. It keeps
// the text of the last "text" line, which is the final report ("the last text
// event", design 3.4), and discards everything else. Write is called from one
// goroutine (jsonfe's writer) and Report after the frontend is closed, but both
// take the mutex because a Close that gave up on a stuck writer leaves that
// goroutine running.
type reportSink struct {
	mu   sync.Mutex
	buf  []byte
	last string
}

// Write splits p into lines and records the text of each complete "text" line.
// It never fails: a line that is not the expected JSON is skipped.
func (s *reportSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, p...)
	for {
		i := bytes.IndexByte(s.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := s.buf[:i]
		s.buf = s.buf[i+1:]
		var l struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(line, &l) != nil || l.Type != "text" {
			continue
		}
		var d struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(l.Data, &d) == nil {
			s.last = d.Text
		}
	}
}

// Report returns the text of the last "text" line written, or "" when none was.
func (s *reportSink) Report() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}
