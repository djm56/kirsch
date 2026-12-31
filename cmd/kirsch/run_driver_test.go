package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/jsonfe"
	"github.com/djm56/kirsch/internal/policy"
)

// goroutineID returns the id of the calling goroutine, read from its stack
// header ("goroutine 18 [running]:"). Tests use it to show which goroutine made
// each App call; nothing outside tests does.
func goroutineID() uint64 {
	buf := make([]byte, 64)
	buf = buf[:runtime.Stack(buf, false)]
	f := strings.Fields(string(buf))
	id, _ := strconv.ParseUint(f[1], 10, 64)
	return id
}

// spyApp is a headlessApp that records each call, in order, with the goroutine
// that made it, and stands in for the app's outbox by passing events straight to
// the observer. onSubmit plays the model: it sends the events a turn would.
type spyApp struct {
	obs *observer

	mu    sync.Mutex
	calls []string
	gids  map[string]uint64 // call name to the goroutine of its last call

	onSubmit          func(s *spyApp)
	submitGate        chan struct{} // when set, Submit waits for it to close
	submitEntered     chan struct{} // when set, Submit closes it on entry
	waitTurns         func(call int, ctx context.Context) error
	waitTurnsCalls    int
	waitEntered       chan struct{} // when set, WaitTurns closes it on its first call
	acquireErr        error
	closeFEErr        error
	setHeadlessErr    error
	setFileErr        error                           // what SetApprovalFile returns
	dropBarrier       bool                            // SendEvent swallows the barrier, so it never reaches the observer
	closeFE           func(ctx context.Context) error // when set, CloseFrontend calls it with its context
	refused           int                             // what RefusedApprovals reports: refusals a loaded file counted
	fileSet           *policy.File                    // what SetApprovalFile was given
	setShadowErr      error                           // what SetShadow returns
	proposed          int                             // what ProposedCount reports
	hasStartHook      bool                            // what HasSessionStartHook reports
	rootCtx           context.Context                 // what RootContext returns; nil means a background context
	runStart          func(ctx context.Context) error // when set, RunSessionStart calls it with its context
	startStatus       io.Writer                       // the writer RunSessionStart was given
	startCtxNil       bool                            // RunSessionStart was given a nil context
	onStartNewSession func()                          // when set, StartNewSession calls it
	worktree          *event.WorktreeInfo             // what WorktreeInfo reports; nil is a run with none

	// closing is set by Close and by CloseFrontend, as the real App's outbox is
	// when Close runs before CloseFrontend: SendEvent then refuses, as it does with
	// ErrFrontendClosing. CancelRoot does not set it.
	closing bool
	// closeHurry is the context CloseHurry was given, nil before the call, and
	// hurryAtClose says whether it was already done when CloseHurry was called.
	closeHurry   context.Context
	hurryAtClose bool
}

// errSpyClosing stands for app.ErrFrontendClosing.
var errSpyClosing = errors.New("frontend closing")

func newSpy(obs *observer) *spyApp {
	return &spyApp{obs: obs, gids: map[string]uint64{}}
}

// rec records one call.
func (s *spyApp) rec(name string) {
	s.mu.Lock()
	s.calls = append(s.calls, name)
	s.gids[name] = goroutineID()
	s.mu.Unlock()
}

// Calls returns a copy of the call log.
func (s *spyApp) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func (s *spyApp) gid(name string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gids[name]
}

func (s *spyApp) SetHeadless(fe event.HeadlessFrontend) error {
	s.rec("SetHeadless")
	return s.setHeadlessErr
}

// SetApprovalFile records the file it was given. The driver calls it only for a
// run with a file, so the ordering test without one does not list it.
func (s *spyApp) SetApprovalFile(f *policy.File) error {
	s.rec("SetApprovalFile")
	s.fileSet = f
	return s.setFileErr
}

// RefusedApprovals reports the count the test set.
func (s *spyApp) RefusedApprovals() int { return s.refused }

// SetShadow records the call. The driver calls it only for a shadow run.
func (s *spyApp) SetShadow() error {
	s.rec("SetShadow")
	return s.setShadowErr
}

// ProposedCount reports the count the test set.
func (s *spyApp) ProposedCount() int { return s.proposed }

// WorktreeInfo reports the worktree the test set, if any. It is a read, so it is
// not in the call log the ordering tests compare.
func (s *spyApp) WorktreeInfo() (event.WorktreeInfo, bool) {
	if s.worktree == nil {
		return event.WorktreeInfo{}, false
	}
	return *s.worktree, true
}

func (s *spyApp) SetSessionID(string) { s.rec("SetSessionID") }
func (s *spyApp) SetVersion(string)   { s.rec("SetVersion") }
func (s *spyApp) AcquireLock() error  { s.rec("AcquireLock"); return s.acquireErr }
func (s *spyApp) StartNewSession() error {
	s.rec("StartNewSession")
	if s.onStartNewSession != nil {
		s.onStartNewSession()
	}
	return nil
}
func (s *spyApp) StartSession(func(string) string) { s.rec("StartSession") }

// RunSessionStart records the call and the writer it got, then runs runStart.
func (s *spyApp) RunSessionStart(ctx context.Context, status io.Writer) error {
	s.rec("RunSessionStart")
	s.startCtxNil = ctx == nil
	s.startStatus = status
	if s.runStart != nil {
		return s.runStart(ctx)
	}
	return nil
}

// HasSessionStartHook reports what the test set. It is not recorded: it is a
// question, not a step of the run.
func (s *spyApp) HasSessionStartHook() bool { return s.hasStartHook }

// WaitHookRuns records the call and reports the hook runs over.
func (s *spyApp) WaitHookRuns(time.Duration) bool {
	s.rec("WaitHookRuns")
	return true
}

// RootContext is the context the test owns, or a background context.
func (s *spyApp) RootContext() context.Context {
	if s.rootCtx != nil {
		return s.rootCtx
	}
	return context.Background()
}

func (s *spyApp) Submit(text string, _ func(string) string) {
	s.rec("Submit")
	if s.submitEntered != nil {
		close(s.submitEntered)
	}
	if s.submitGate != nil {
		<-s.submitGate
	}
	if s.onSubmit != nil {
		s.onSubmit(s)
	}
}
func (s *spyApp) CancelTurn() { s.rec("CancelTurn") }
func (s *spyApp) CancelRoot() { s.rec("CancelRoot") }
func (s *spyApp) WaitTurns(ctx context.Context) error {
	s.rec("WaitTurns")
	s.mu.Lock()
	s.waitTurnsCalls++
	n := s.waitTurnsCalls
	s.mu.Unlock()
	if n == 1 && s.waitEntered != nil {
		close(s.waitEntered)
	}
	if s.waitTurns != nil {
		return s.waitTurns(n, ctx)
	}
	return nil
}

// SendEvent records the event by its line type and hands it to the observer, as
// the outbox would.
func (s *spyApp) SendEvent(msg any) error {
	name := "SendEvent:?"
	switch msg.(type) {
	case event.SessionStarted:
		name = "SendEvent:session_started"
	case event.SessionEnded:
		name = "SendEvent:session_ended"
	case barrierMsg:
		name = "SendEvent:barrier"
	}
	s.mu.Lock()
	closing := s.closing
	s.mu.Unlock()
	if closing {
		s.rec(name + " (refused)")
		return errSpyClosing
	}
	s.rec(name)
	if _, isBarrier := msg.(barrierMsg); isBarrier && s.dropBarrier {
		return nil
	}
	s.obs.Send(msg)
	return nil
}

func (s *spyApp) CloseFrontend(ctx context.Context) error {
	s.rec("CloseFrontend")
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	if s.closeFE != nil {
		return errors.Join(s.obs.Close(), s.closeFE(ctx))
	}
	return errors.Join(s.obs.Close(), s.closeFEErr)
}

// CloseHurry records the call as "Close", the App step it is, and keeps the hurry
// context it was given and whether it was already done at the call, so a test can
// ask whether a second signal reached it (drive cancels it on return anyway).
func (s *spyApp) CloseHurry(hurry context.Context) {
	s.rec("Close")
	s.mu.Lock()
	s.closing = true
	s.closeHurry = hurry
	s.hurryAtClose = hurry.Err() != nil
	s.mu.Unlock()
}

// closeHurryDone reports whether CloseHurry was called and whether its hurry
// context was done at that moment.
func (s *spyApp) closeHurryDone() (called, done bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeHurry != nil, s.hurryAtClose
}

// harness is one drive run with a real jsonfe frontend writing to out.
type harness struct {
	spy  *spyApp
	obs  *observer
	out  *syncBuf
	sink *reportSink
	cfg  driveConfig
	sigs chan os.Signal
}

// syncBuf is a bytes.Buffer safe for the jsonfe writer goroutine and the test.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func newHarness(t *testing.T, capUSD float64) *harness {
	t.Helper()
	h := &harness{out: &syncBuf{}, sigs: make(chan os.Signal, 4)}
	fe := jsonfe.New(io.MultiWriter(h.out, h.sinkWriter()))
	h.obs = newObserver(fe, capUSD, nil)
	h.spy = newSpy(h.obs)
	h.cfg = driveConfig{
		App:       h.spy,
		Obs:       h.obs,
		Failed:    fe.Failed(),
		Sigs:      h.sigs,
		Task:      "do it",
		Getenv:    func(string) string { return "" },
		Version:   "1.2.3",
		SessionID: "sess",
		Endpoint:  "ep",
		Model:     "m",
		CapUSD:    capUSD,
		Stderr:    io.Discard,
		// Short bounds keep the fallback tests quick.
		WaitBound:        50 * time.Millisecond,
		CloseBound:       time.Second,
		NormalCloseBound: time.Second,
	}
	return h
}

// sinkWriter creates the report sink the harness tees the stream into.
func (h *harness) sinkWriter() io.Writer {
	h.sink = &reportSink{}
	return h.sink
}

// run calls drive and fails the test if it does not return within 10s.
func (h *harness) run(t *testing.T) driveResult {
	t.Helper()
	done := make(chan driveResult, 1)
	go func() { done <- drive(h.cfg) }()
	select {
	case r := <-done:
		return r
	case <-time.After(10 * time.Second):
		t.Fatalf("drive did not return; calls so far: %v", h.spy.Calls())
		return driveResult{}
	}
}

// lines parses the stream into its lines' type and data.
func (h *harness) lines(t *testing.T) []struct {
	Type string
	Data map[string]any
} {
	t.Helper()
	var out []struct {
		Type string
		Data map[string]any
	}
	for _, l := range strings.Split(strings.TrimSpace(h.out.String()), "\n") {
		if l == "" {
			continue
		}
		var v struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Fatalf("bad line %q: %v", l, err)
		}
		out = append(out, struct {
			Type string
			Data map[string]any
		}{v.Type, v.Data})
	}
	return out
}

// TestDriveCallOrder pins the order the design fixes: SetHeadless before the
// lock and the session start, session_started before Submit, then WaitTurns,
// session_ended, CloseFrontend, App.Close. The barrier is the driver's own event
// between WaitTurns and session_ended. It fails if SetHeadless moves after
// AcquireLock (the lock warnings would be dropped) or Close comes before
// CloseFrontend (queued events would be discarded).
func TestDriveCallOrder(t *testing.T) {
	h := newHarness(t, 0)
	h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
	res := h.run(t)
	want := []string{
		"SetHeadless", "SetSessionID", "SetVersion", "SendEvent:session_started",
		"AcquireLock", "StartNewSession", "RunSessionStart", "StartSession",
		"Submit", "WaitTurns", "SendEvent:barrier",
		"SendEvent:session_ended", "CloseFrontend", "Close",
	}
	if got := h.spy.Calls(); !slices.Equal(got, want) {
		t.Errorf("calls:\n got %v\nwant %v", got, want)
	}
	if res.Code != exitDone || res.Status != statusDone {
		t.Errorf("result = %+v, want done", res)
	}
	ls := h.lines(t)
	if len(ls) < 2 || ls[0].Type != "session_started" || ls[len(ls)-1].Type != "session_ended" {
		t.Fatalf("stream = %+v, want session_started first and session_ended last", ls)
	}
	if s := ls[len(ls)-1].Data["status"]; s != "done" {
		t.Errorf("session_ended status = %v, want done", s)
	}
}

// TestDriveExitCodes runs the driver against a model that ends each way and
// checks the exit code, the Status in session_ended (read off the observed
// events by the barrier, before the lines are all written) and the Turns count.
func TestDriveExitCodes(t *testing.T) {
	approval := func(s *spyApp) {
		s.obs.Send(event.ApprovalRequested{ID: 7, Description: "run ls"})
		s.obs.Decide(event.ApprovalRequested{ID: 7}, event.ApprovalDecision{})
		s.obs.Send(event.TurnComplete{})
	}
	cases := []struct {
		name       string
		capUSD     float64
		submit     func(*spyApp)
		wantCode   int
		wantStatus string
		wantTurns  float64
	}{
		{"done", 0, func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }, 0, "done", 1},
		{"max turns", 0, func(s *spyApp) {
			s.obs.Send(event.TurnError{Kind: "max_turns_exceeded", Message: "x"})
		}, 2, "max_turns", 1},
		{"budget refused", 5, func(s *spyApp) {
			s.obs.Send(event.Notice{Text: "budget cap reached — $5.00 spent of $5.00; this turn could cost up to $1.00"})
			s.obs.Send(event.TurnComplete{})
		}, 3, "budget", 0},
		{"budget overrun", 1, func(s *spyApp) {
			s.obs.Send(event.SessionUsage{CostUSD: 1.5, CostState: "per_token"})
			s.obs.Send(event.TurnComplete{})
		}, 3, "budget", 1},
		{"denied", 0, approval, 4, "denied", 1},
		{"provider in turn", 0, func(s *spyApp) {
			s.obs.Send(event.TurnError{Kind: "turn_error", Message: "boom"})
		}, 5, "provider_error", 1},
		{"provider no key", 0, func(s *spyApp) {
			s.obs.Send(event.TurnError{Kind: "auth", Message: "no key"})
		}, 5, "provider_error", 0},
		{"other failure", 0, func(s *spyApp) {
			s.obs.Send(event.TurnError{Kind: "session_store", Message: "x"})
		}, 1, "error", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.capUSD)
			h.spy.onSubmit = tc.submit
			res := h.run(t)
			if res.Code != tc.wantCode || res.Status != tc.wantStatus {
				t.Errorf("result = %+v, want code %d status %s", res, tc.wantCode, tc.wantStatus)
			}
			ls := h.lines(t)
			end := ls[len(ls)-1]
			if end.Type != "session_ended" || end.Data["status"] != tc.wantStatus || end.Data["turns"] != tc.wantTurns {
				t.Errorf("session_ended = %+v, want status %s turns %v", end, tc.wantStatus, tc.wantTurns)
			}
		})
	}
}

// TestDriveDeniedCountMatchesDeniedLines runs three approvals through the real
// jsonfe and checks that the observer's count equals the number of approval_denied
// lines in the stream, which is how exit 4 is defined (design 3.2).
func TestDriveDeniedCountMatchesDeniedLines(t *testing.T) {
	h := newHarness(t, 0)
	h.spy.onSubmit = func(s *spyApp) {
		for id := int64(1); id <= 3; id++ {
			s.obs.Send(event.ApprovalRequested{ID: id})
			s.obs.Decide(event.ApprovalRequested{ID: id}, event.ApprovalDecision{})
		}
		// An orphan: Send never saw ID 99, so jsonfe writes no line and it is not counted.
		s.obs.Decide(event.ApprovalRequested{ID: 99}, event.ApprovalDecision{})
		s.obs.Send(event.TurnComplete{})
	}
	res := h.run(t)
	n := 0
	for _, l := range h.lines(t) {
		if l.Type == "approval_denied" {
			n++
		}
	}
	if n != 3 || h.obs.Outcome().Denied != 3 || res.Code != exitDenied {
		t.Errorf("lines %d, counted %d, code %d; want 3, 3, 4", n, h.obs.Outcome().Denied, res.Code)
	}
}

// TestDriveFinalReportIsLastTextEvent sends two text blocks with a tool event
// between them and checks that the report is the text of the last text line, the
// whole closing block, and that it matches the last text line of the stream.
func TestDriveFinalReportIsLastTextEvent(t *testing.T) {
	h := newHarness(t, 0)
	h.spy.onSubmit = func(s *spyApp) {
		s.obs.Send(event.AssistantTextDelta{BlockID: 1, Delta: "looking "})
		s.obs.Send(event.AssistantTextDelta{BlockID: 1, Delta: "around"})
		s.obs.Send(event.ToolStarted{ID: 1, Name: "read_file"})
		s.obs.Send(event.AssistantTextDelta{BlockID: 2, Delta: "The final "})
		s.obs.Send(event.AssistantTextDelta{BlockID: 2, Delta: "report."})
		s.obs.Send(event.TurnComplete{})
	}
	h.run(t)
	if got := h.sink.Report(); got != "The final report." {
		t.Errorf("report = %q, want the last text block", got)
	}
	var last string
	for _, l := range h.lines(t) {
		if l.Type == "text" {
			last = l.Data["text"].(string)
		}
	}
	if last != "The final report." {
		t.Errorf("last text line = %q", last)
	}
}

// TestDriveStartFailure: a session that cannot start submits nothing, still ends
// the stream and closes in order, and exits 1.
func TestDriveStartFailure(t *testing.T) {
	h := newHarness(t, 0)
	h.spy.acquireErr = errors.New("lock broke")
	res := h.run(t)
	want := []string{
		"SetHeadless", "SetSessionID", "SetVersion", "SendEvent:session_started",
		"AcquireLock", "SendEvent:session_ended", "CloseFrontend", "Close",
	}
	if got := h.spy.Calls(); !slices.Equal(got, want) {
		t.Errorf("calls:\n got %v\nwant %v", got, want)
	}
	if res.Code != exitFailure {
		t.Errorf("code = %d, want 1", res.Code)
	}
}

// TestDriveSetHeadlessFailure: a refused frontend closes the App and exits 1
// without starting a session.
func TestDriveSetHeadlessFailure(t *testing.T) {
	h := newHarness(t, 0)
	h.spy.setHeadlessErr = errors.New("already connected")
	res := h.run(t)
	if got := h.spy.Calls(); !slices.Equal(got, []string{"SetHeadless", "Close"}) || res.Code != exitFailure {
		t.Errorf("calls %v, code %d", got, res.Code)
	}
}

// TestDriveCloseErrorIsNeverExitZero: lost lines on a run that was otherwise
// done must not exit 0 (design open question 7); a more specific code is kept.
func TestDriveCloseErrorIsNeverExitZero(t *testing.T) {
	h := newHarness(t, 0)
	h.spy.closeFEErr = errors.New("events dropped: 2 items")
	h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
	if res := h.run(t); res.Code != exitFailure {
		t.Errorf("done with a close error: code = %d, want 1", res.Code)
	}

	h = newHarness(t, 0)
	h.spy.closeFEErr = errors.New("events dropped: 2 items")
	h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnError{Kind: "max_turns_exceeded"}) }
	if res := h.run(t); res.Code != exitMaxTurns {
		t.Errorf("max turns with a close error: code = %d, want 2", res.Code)
	}
}

// TestDriveInterruptRunsOnSubmitGoroutineAfterSubmit sends SIGINT while Submit is
// still running. Nothing of the shutdown may run until Submit has returned, and
// then every call of it, WaitTurns included, runs on the goroutine that called
// Submit and never on the signal watcher (A4; WaitTurns must not overlap
// Submit). Run under -race. It fails if the watcher calls CancelTurn or any
// other App method itself.
func TestDriveInterruptRunsOnSubmitGoroutineAfterSubmit(t *testing.T) {
	h := newHarness(t, 0)
	h.spy.submitGate = make(chan struct{})
	h.spy.submitEntered = make(chan struct{})
	done := make(chan driveResult, 1)
	go func() { done <- drive(h.cfg) }()

	<-h.spy.submitEntered
	h.sigs <- syscall.SIGINT
	// Give the watcher time to act on the signal. A watcher that called the App
	// would show up here; the test can only miss a bug this way, never fail wrongly.
	time.Sleep(100 * time.Millisecond)
	for _, c := range h.spy.Calls() {
		if c == "CancelTurn" || c == "WaitTurns" || c == "SendEvent:session_ended" || c == "CloseFrontend" || c == "Close" {
			t.Fatalf("%s ran while Submit was still running: %v", c, h.spy.Calls())
		}
	}
	close(h.spy.submitGate)

	var res driveResult
	select {
	case res = <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("drive did not return: %v", h.spy.Calls())
	}
	want := []string{"CancelTurn", "WaitTurns", "SendEvent:session_ended", "CloseFrontend", "Close"}
	calls := h.spy.Calls()
	i := slices.Index(calls, "Submit")
	if i < 0 || !slices.Equal(calls[i+1:], want) {
		t.Fatalf("calls after Submit = %v, want %v", calls[i+1:], want)
	}
	submitG := h.spy.gid("Submit")
	for _, name := range want {
		if g := h.spy.gid(name); g != submitG {
			t.Errorf("%s ran on goroutine %d, Submit on %d", name, g, submitG)
		}
	}
	if res.Code != exitInterrupted || res.Status != statusInterrupted {
		t.Errorf("result = %+v, want 130 interrupted", res)
	}
}

// TestDriveInterruptWhileWaiting is the usual case: Submit has returned and the
// driver is in its WaitTurns when SIGINT arrives. The sequence is CancelTurn,
// a second, bounded WaitTurns, session_ended, CloseFrontend, Close, with no barrier
// and no wait for the turn, and the exit is 130 whatever CloseFrontend returns.
func TestDriveInterruptWhileWaiting(t *testing.T) {
	h := newHarness(t, 0)
	h.spy.waitEntered = make(chan struct{})
	h.spy.waitTurns = func(call int, ctx context.Context) error {
		if call == 1 {
			<-ctx.Done() // the turn is still running
			return ctx.Err()
		}
		return nil // CancelTurn ended it
	}
	h.spy.closeFEErr = errors.New("events dropped: 1 items") // the normal SIGINT outcome
	done := make(chan driveResult, 1)
	go func() { done <- drive(h.cfg) }()
	<-h.spy.waitEntered
	h.sigs <- syscall.SIGINT

	res := <-done
	calls := h.spy.Calls()
	i := slices.Index(calls, "Submit")
	want := []string{"WaitTurns", "CancelTurn", "WaitTurns", "SendEvent:session_ended", "CloseFrontend", "Close"}
	if !slices.Equal(calls[i+1:], want) {
		t.Errorf("calls after Submit = %v, want %v", calls[i+1:], want)
	}
	if res.Code != exitInterrupted {
		t.Errorf("code = %d, want 130", res.Code)
	}
	ls := h.lines(t)
	if end := ls[len(ls)-1]; end.Type != "session_ended" || end.Data["status"] != "interrupted" {
		t.Errorf("last line = %+v, want session_ended interrupted", end)
	}
	// One signal: App.Close is given a hurry context that is not done, so it still
	// waits for a settling git_commit call (the control of TestDriveSecondSignalHurries).
	if called, done := h.spy.closeHurryDone(); !called || done {
		t.Errorf("CloseHurry called %v with hurry done %v, want called with hurry not done", called, done)
	}
}

// TestDriveSignalExitCodes: SIGTERM and SIGHUP are handled like SIGINT, with the
// shell's 128+n codes.
func TestDriveSignalExitCodes(t *testing.T) {
	for _, tc := range []struct {
		sig  os.Signal
		want int
	}{{syscall.SIGINT, 130}, {syscall.SIGTERM, 143}, {syscall.SIGHUP, 129}} {
		h := newHarness(t, 0)
		h.spy.waitEntered = make(chan struct{})
		h.spy.waitTurns = func(call int, ctx context.Context) error {
			if call == 1 {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		done := make(chan driveResult, 1)
		go func() { done <- drive(h.cfg) }()
		<-h.spy.waitEntered
		h.sigs <- tc.sig
		if res := <-done; res.Code != tc.want {
			t.Errorf("%v: code = %d, want %d", tc.sig, res.Code, tc.want)
		}
	}
}

// TestDriveFallbackWhenWaitBoundRunsOut: after the first signal the turn does not
// end inside WaitBound. The driver then cancels the root, and only the root
// (CancelRoot, request A4), before EndSession and session_ended; App.Close comes
// once, last. The spy refuses SendEvent once Close has run, as the real App does,
// so the test fails if the fallback closes the App early: session_ended would be
// refused and missing from the stream.
func TestDriveFallbackWhenWaitBoundRunsOut(t *testing.T) {
	h := newHarness(t, 0)
	var reasons []string
	h.cfg.EndSession = func(ctx context.Context, reason string) bool {
		reasons = append(reasons, reason)
		h.spy.rec("EndSession")
		return false
	}
	h.spy.waitEntered = make(chan struct{})
	h.spy.waitTurns = func(call int, ctx context.Context) error {
		<-ctx.Done() // never ends in time, both waits
		return ctx.Err()
	}
	done := make(chan driveResult, 1)
	go func() { done <- drive(h.cfg) }()
	<-h.spy.waitEntered
	h.sigs <- syscall.SIGINT
	res := <-done

	calls := h.spy.Calls()
	i := slices.Index(calls, "Submit")
	want := []string{"WaitTurns", "CancelTurn", "WaitTurns", "CancelRoot", "EndSession", "SendEvent:session_ended", "CloseFrontend", "Close"}
	if !slices.Equal(calls[i+1:], want) {
		t.Errorf("calls after Submit = %v, want %v", calls[i+1:], want)
	}
	if ls := h.lines(t); ls[len(ls)-1].Type != "session_ended" {
		t.Errorf("the stream does not end with session_ended: %+v", ls)
	}
	if res.Code != exitInterrupted {
		t.Errorf("code = %d, want 130", res.Code)
	}
	if !slices.Equal(reasons, []string{"cancel"}) {
		t.Errorf("EndSession reasons = %v, want [cancel]", reasons)
	}
}

// TestDriveSecondSignalHurries: a second signal cancels the contexts the driver
// made, so a long WaitBound does not hold the exit, and the fallback runs.
func TestDriveSecondSignalHurries(t *testing.T) {
	h := newHarness(t, 0)
	h.cfg.WaitBound = time.Minute
	h.spy.waitEntered = make(chan struct{})
	h.spy.waitTurns = func(call int, ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}
	done := make(chan driveResult, 1)
	go func() { done <- drive(h.cfg) }()
	<-h.spy.waitEntered
	h.sigs <- syscall.SIGINT
	// Wait until the driver is in the bounded wait after CancelTurn.
	deadline := time.After(5 * time.Second)
	for !slices.Contains(h.spy.Calls(), "CancelTurn") {
		select {
		case <-deadline:
			t.Fatal("driver never reached CancelTurn")
		case <-time.After(5 * time.Millisecond):
		}
	}
	h.sigs <- syscall.SIGINT
	select {
	case res := <-done:
		if res.Code != exitInterrupted {
			t.Errorf("code = %d, want 130", res.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a second signal did not end the bounded wait")
	}
	if n := countOf(h.spy.Calls(), "Close"); n != 1 {
		t.Errorf("Close called %d times, want 1", n)
	}
	// Review 5d-f W2: App.Close gets the hurry context, already done, so its extra
	// wait for a settling git_commit call is skipped and the exit bound holds.
	// TestDriveInterruptWhileWaiting is the control (one signal: not done).
	if called, done := h.spy.closeHurryDone(); !called || !done {
		t.Errorf("CloseHurry called %v with hurry done %v, want the second signal to reach it", called, done)
	}
}

// TestCloseContextAfterSecondSignal pins the drain's context without timing: when the
// second signal came before CloseFrontend (it killed a session_end hook), the context
// CloseFrontend gets is not already done, or the drain would be abandoned before the
// lines queued behind the hook (session_ended) were delivered. It is still ended by
// the driver's own bound, and a second signal that has not come yet still cuts it.
func TestCloseContextAfterSecondSignal(t *testing.T) {
	cfg := driveConfig{NormalCloseBound: time.Minute, CloseBound: 50 * time.Millisecond}

	t.Run("second signal already came", func(t *testing.T) {
		stopCtx, stop := context.WithCancel(context.Background())
		stop()
		hurryCtx, hurry := context.WithCancel(context.Background())
		hurry()
		ctx, cancel := cfg.normalCloseContext(stopCtx, hurryCtx)
		defer cancel()
		if ctx.Err() != nil {
			t.Fatalf("the normal close context is done at once: %v", ctx.Err())
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("the normal close context was never bounded")
		}
		if base := closeBase(hurryCtx); base.Err() != nil {
			t.Errorf("closeBase is done: %v", base.Err())
		}
	})

	t.Run("second signal still to come", func(t *testing.T) {
		hurryCtx, hurry := context.WithCancel(context.Background())
		defer hurry()
		base := closeBase(hurryCtx)
		if base.Err() != nil {
			t.Fatalf("closeBase is done before any second signal: %v", base.Err())
		}
		hurry()
		if base.Err() == nil {
			t.Error("a second signal during the drain does not end its context")
		}
	})
}

// TestDriveEndSessionSeam: the hooks lane's insertion point is called with
// reason "exit" at a normal end, after the barrier and before session_ended, and
// is skipped when nil (every other test).
func TestDriveEndSessionSeam(t *testing.T) {
	h := newHarness(t, 0)
	h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnError{Kind: "turn_error"}) }
	var reasons []string
	h.cfg.EndSession = func(_ context.Context, reason string) bool {
		reasons = append(reasons, reason)
		h.spy.rec("EndSession")
		return false
	}
	h.run(t)
	calls := h.spy.Calls()
	if !slices.Equal(reasons, []string{"error"}) {
		t.Errorf("reasons = %v, want [error] for a provider failure", reasons)
	}
	i, j := slices.Index(calls, "EndSession"), slices.Index(calls, "SendEvent:session_ended")
	if i < 0 || j != i+1 || calls[i-1] != "SendEvent:barrier" {
		t.Errorf("EndSession is not between the barrier and session_ended: %v", calls)
	}
}

// TestDriveOutputFailure: when the output stream fails the driver ends the run
// and exits 1, and a signal on top of it still wins with 130.
func TestDriveOutputFailure(t *testing.T) {
	h := newHarness(t, 0)
	failed := make(chan struct{})
	close(failed)
	h.cfg.Failed = failed
	h.spy.waitTurns = func(call int, ctx context.Context) error {
		if call == 1 {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	if res := h.run(t); res.Code != exitFailure {
		t.Errorf("output failure: code = %d, want 1", res.Code)
	}

	h = newHarness(t, 0)
	h.cfg.Failed = failed
	h.sigs <- syscall.SIGINT
	h.spy.waitTurns = func(call int, ctx context.Context) error {
		if call == 1 {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	if res := h.run(t); res.Code != exitInterrupted {
		t.Errorf("output failure and SIGINT: code = %d, want 130", res.Code)
	}
}

// TestDriveFirstSignalShortensNormalClose: a first signal that arrives while
// CloseFrontend is draining at a normal end cuts its context to CloseBound counted
// from the signal, not NormalCloseBound, so the documented exit bound holds
// (m8-d2 review W5). It fails if the normal-end context ignores stopCtx: the wait
// would last the full minute and the harness would give up at 10s.
func TestDriveFirstSignalShortensNormalClose(t *testing.T) {
	h := newHarness(t, 0)
	h.cfg.NormalCloseBound = time.Minute
	h.cfg.CloseBound = 100 * time.Millisecond
	h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
	var waited time.Duration
	h.spy.closeFE = func(ctx context.Context) error {
		start := time.Now()
		h.sigs <- syscall.SIGINT
		<-ctx.Done()
		waited = time.Since(start)
		return ctx.Err()
	}
	res := h.run(t)
	if waited > 5*time.Second {
		t.Errorf("CloseFrontend waited %v after the signal, want about CloseBound", waited)
	}
	if res.Code != exitInterrupted {
		t.Errorf("code = %d, want 130", res.Code)
	}
}

// TestDriveBarrierBoundEndsRun: when the barrier never reaches the observer (an
// outbox stuck behind its consumer) the normal end waits only BarrierBound, then
// goes on in order and exits 1, never 0.
func TestDriveBarrierBoundEndsRun(t *testing.T) {
	h := newHarness(t, 0)
	h.cfg.BarrierBound = 50 * time.Millisecond
	h.spy.dropBarrier = true
	h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
	res := h.run(t)
	if res.Code != exitFailure {
		t.Errorf("code = %d, want 1", res.Code)
	}
	calls := h.spy.Calls()
	if !slices.Contains(calls, "SendEvent:session_ended") || calls[len(calls)-1] != "Close" {
		t.Errorf("the run did not finish in order: %v", calls)
	}
}

// blockedWriter is a stderr nobody reads: Write blocks until release is closed.
type blockedWriter struct{ release chan struct{} }

func (w blockedWriter) Write(p []byte) (int, error) {
	<-w.release
	return len(p), nil
}

// TestDriveEndsWithStderrNobodyReads: plain-mode progress goes to a stderr whose
// reader has stopped. Delivery must not block on it (design 3.3: a run must end):
// the run finishes, with the code its events earn, inside the bound for flushing
// progress. It fails if say writes inline, because the events below would then
// stall in Send and the harness would give up at 10s.
func TestDriveEndsWithStderrNobodyReads(t *testing.T) {
	h := newHarness(t, 0)
	blk := blockedWriter{release: make(chan struct{})}
	t.Cleanup(func() { close(blk.release) })
	h.obs = newObserver(h.obs.inner, 0, blk)
	h.spy.obs, h.cfg.Obs = h.obs, h.obs
	h.spy.onSubmit = func(s *spyApp) {
		for i := 0; i < progressBuffer+10; i++ {
			s.obs.Send(event.Notice{Text: "n"})
		}
		s.obs.Send(event.TurnComplete{})
	}
	res := h.run(t)
	if res.Code != exitDone {
		t.Errorf("code = %d, want 0", res.Code)
	}
	if h.obs.dropped.Load() == 0 {
		t.Error("no progress line was dropped although the writer was blocked")
	}
}

func countOf(s []string, v string) int {
	n := 0
	for _, x := range s {
		if x == v {
			n++
		}
	}
	return n
}

// runUntil calls drive, runs ready once drive is under way, and fails the test if
// drive does not return within 10s. ready is where a test sends a signal or
// cancels a context while the spy is blocked in a call.
func (h *harness) runUntil(t *testing.T, ready func()) driveResult {
	t.Helper()
	done := make(chan driveResult, 1)
	go func() { done <- drive(h.cfg) }()
	ready()
	select {
	case r := <-done:
		return r
	case <-time.After(10 * time.Second):
		t.Fatalf("drive did not return; calls so far: %v", h.spy.Calls())
		return driveResult{}
	}
}

// recordEnd sets the EndSession seam to one that records its reasons, and returns
// where it records them. They are safe to read once drive has returned. The seam
// reports no block failure.
func (h *harness) recordEnd() *[]string {
	return h.recordEndResult(false)
}

// recordEndResult is recordEnd with a seam that returns blocked, as a failed `block`
// session_end hook would.
func (h *harness) recordEndResult(blocked bool) *[]string {
	var reasons []string
	h.cfg.EndSession = func(_ context.Context, reason string) bool {
		reasons = append(reasons, reason)
		h.spy.rec("EndSession")
		return blocked
	}
	return &reasons
}

// streamLines is what harness.lines returns: the stream's lines, type and data.
type streamLines = []struct {
	Type string
	Data map[string]any
}

// typeIndex is the position of the first line of the given type in the stream, or
// -1.
func typeIndex(ls streamLines, typ string) int {
	for i, l := range ls {
		if l.Type == typ {
			return i
		}
	}
	return -1
}

// TestDriveSessionStartOrder (m85-d9 step A): the session_start hooks run after the
// lock and the new session, before the prompt is assembled and before Submit, with
// a context and a nil writer (so the status goes out as activity lines). It fails if
// RunSessionStart moves before StartNewSession (no session yet) or after Submit (a
// model call would precede the hooks). The control is a run with no approval file,
// which has the same order minus SetApprovalFile.
func TestDriveSessionStartOrder(t *testing.T) {
	for _, withFile := range []bool{true, false} {
		h := newHarness(t, 0)
		want := []string{"SetHeadless"}
		if withFile {
			h.cfg.ApprovalFile = testFile(t)
			want = append(want, "SetApprovalFile")
		}
		want = append(want, "SetSessionID", "SetVersion", "SendEvent:session_started",
			"AcquireLock", "StartNewSession", "RunSessionStart", "StartSession", "Submit")
		h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
		h.run(t)
		calls := h.spy.Calls()
		if len(calls) < len(want) || !slices.Equal(calls[:len(want)], want) {
			t.Errorf("file %v: calls:\n got %v\nwant a start of %v", withFile, calls, want)
		}
		if h.spy.startCtxNil || h.spy.startStatus != nil {
			t.Errorf("file %v: RunSessionStart got ctx nil %v, writer %v; want a context and a nil writer",
				withFile, h.spy.startCtxNil, h.spy.startStatus)
		}
	}
}

// TestDriveSessionStartBlockExits4 (m85-d9 step A): a block failure of a
// session_start hook ends the run with exit 4 and status denied, one error line of
// kind hook_blocked before session_ended, and no StartSession, Announce or Submit
// (no model call). Its EndSession reason is "exit": it follows the code, which is 4
// (S-b). The control is a plain start error, which stays exit 1 with kind
// session_start and reason "error". It fails if the driver stops telling the typed
// error from a plain one (the code would be 1 for both).
func TestDriveSessionStartBlockExits4(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		code   int
		status string
		kind   string
		reason string
	}{
		{"block", &app.SessionStartBlockedError{Hook: "gate", Reason: "exit status 3"}, exitDenied, "denied", "hook_blocked", "exit"},
		{"plain error (control)", errors.New("session_start: no session is open"), exitFailure, "error", "session_start", "error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 0)
			stderr := &syncBuf{}
			h.cfg.Stderr = stderr
			h.cfg.Announce = func() { h.spy.rec("Announce") }
			reasons := h.recordEnd()
			h.spy.hasStartHook = true
			h.spy.runStart = func(context.Context) error { return tc.err }
			res := h.run(t)

			if res.Code != tc.code || res.Status != tc.status {
				t.Errorf("result = %+v, want code %d status %s", res, tc.code, tc.status)
			}
			calls := h.spy.Calls()
			for _, banned := range []string{"StartSession", "Announce", "Submit"} {
				if slices.Contains(calls, banned) {
					t.Errorf("%s was called after a failed start: %v", banned, calls)
				}
			}
			if !slices.Equal(*reasons, []string{tc.reason}) {
				t.Errorf("EndSession reasons = %v, want [%s]", *reasons, tc.reason)
			}
			ls := h.lines(t)
			ei, si := typeIndex(ls, "error"), typeIndex(ls, "session_ended")
			if ei < 0 || si != len(ls)-1 || ei > si {
				t.Fatalf("stream = %+v, want an error line before the last line session_ended", ls)
			}
			if n := countOf(lineTypes(ls), "error"); n != 1 {
				t.Errorf("%d error lines, want 1", n)
			}
			if k := ls[ei].Data["kind"]; k != tc.kind {
				t.Errorf("error kind = %v, want %s", k, tc.kind)
			}
			if s := ls[si].Data["status"]; s != tc.status {
				t.Errorf("session_ended status = %v, want %s", s, tc.status)
			}
			if !strings.Contains(stderr.String(), "kirsch run: "+tc.err.Error()) {
				t.Errorf("stderr = %q, want the error line", stderr.String())
			}
		})
	}
}

// lineTypes is the type of each line of the stream, in order.
func lineTypes(ls streamLines) []string {
	var out []string
	for _, l := range ls {
		out = append(out, l.Type)
	}
	return out
}

// TestDriveShadowSkipsSessionStart (m85-d9 step A): a shadow run never calls
// RunSessionStart, whatever the App reports about hooks: the third layer beside the
// two that clear the hook list. The control is the same run without shadow, which
// calls it once.
func TestDriveShadowSkipsSessionStart(t *testing.T) {
	for _, shadow := range []bool{true, false} {
		h := newHarness(t, 0)
		h.cfg.Shadow = shadow
		h.spy.hasStartHook = true
		h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
		h.run(t)
		want := 1
		if shadow {
			want = 0
		}
		if n := countOf(h.spy.Calls(), "RunSessionStart"); n != want {
			t.Errorf("shadow %v: RunSessionStart called %d times, want %d", shadow, n, want)
		}
	}
}

// TestDriveSignalDuringSessionStart (m85-d9 step A, Q9): with a session_start hook
// configured, a first signal while it runs ends its context while the root is
// alive, waits for the hook records, calls no StartSession or Submit, and does
// NOT call EndSession: exit 130, status interrupted, and no error line even when
// the cut hook then reports a block failure (a signal, not a block). The control is
// a run with no signal, which calls EndSession. A second case shows that the hook
// context descends from the root: the root is cancelled, the hook context ends, but
// stopCtx does not, so it is not a cut but a plain start error (code 1, kind
// session_start, EndSession with reason "error").
func TestDriveSignalDuringSessionStart(t *testing.T) {
	t.Run("first signal cuts the start", func(t *testing.T) {
		h := newHarness(t, 0)
		root, cancelRoot := context.WithCancel(context.Background())
		defer cancelRoot()
		h.spy.rootCtx = root
		h.spy.hasStartHook = true
		reasons := h.recordEnd()
		entered := make(chan struct{})
		var rootAlive bool
		h.spy.runStart = func(ctx context.Context) error {
			close(entered)
			<-ctx.Done()
			rootAlive = root.Err() == nil
			return &app.SessionStartBlockedError{Hook: "gate", Reason: "killed"}
		}
		res := h.runUntil(t, func() {
			<-entered
			h.sigs <- syscall.SIGINT
		})
		if res.Code != exitInterrupted || res.Status != statusInterrupted {
			t.Errorf("result = %+v, want 130 interrupted", res)
		}
		if !rootAlive {
			t.Error("the root was cancelled: the signal must end the hook context only")
		}
		calls := h.spy.Calls()
		if !slices.Contains(calls, "WaitHookRuns") {
			t.Errorf("WaitHookRuns not called: %v", calls)
		}
		for _, banned := range []string{"StartSession", "Submit", "EndSession"} {
			if slices.Contains(calls, banned) {
				t.Errorf("%s called after a cut start: %v", banned, calls)
			}
		}
		if len(*reasons) != 0 {
			t.Errorf("EndSession reasons = %v, want none", *reasons)
		}
		ls := h.lines(t)
		if typeIndex(ls, "error") >= 0 {
			t.Errorf("stream has an error line for a signal: %+v", ls)
		}
		if last := ls[len(ls)-1]; last.Type != "session_ended" || last.Data["status"] != "interrupted" {
			t.Errorf("last line = %+v, want session_ended interrupted", last)
		}
	})

	t.Run("no signal (control)", func(t *testing.T) {
		h := newHarness(t, 0)
		h.spy.hasStartHook = true
		reasons := h.recordEnd()
		h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
		res := h.run(t)
		if res.Code != exitDone || !slices.Equal(*reasons, []string{"exit"}) {
			t.Errorf("code %d, EndSession reasons %v; want 0 and [exit]", res.Code, *reasons)
		}
	})

	t.Run("root cancel is a start error", func(t *testing.T) {
		h := newHarness(t, 0)
		root, cancelRoot := context.WithCancel(context.Background())
		defer cancelRoot()
		h.spy.rootCtx = root
		h.spy.hasStartHook = true
		reasons := h.recordEnd()
		entered := make(chan struct{})
		h.spy.runStart = func(ctx context.Context) error {
			close(entered)
			<-ctx.Done() // ends only because it descends from the root
			return ctx.Err()
		}
		res := h.runUntil(t, func() {
			<-entered
			cancelRoot()
		})
		if res.Code != exitFailure || res.Status != statusError {
			t.Errorf("result = %+v, want 1 error", res)
		}
		calls := h.spy.Calls()
		for _, banned := range []string{"StartSession", "Submit", "WaitHookRuns"} {
			if slices.Contains(calls, banned) {
				t.Errorf("%s called: %v", banned, calls)
			}
		}
		if !slices.Equal(*reasons, []string{"error"}) {
			t.Errorf("EndSession reasons = %v, want [error]", *reasons)
		}
		ls := h.lines(t)
		if i := typeIndex(ls, "error"); i < 0 || ls[i].Data["kind"] != "session_start" {
			t.Errorf("stream = %+v, want one error line of kind session_start", ls)
		}
	})
}

// TestDriveSignalWithoutStartHookTakesInterruptedPath (m85-d9 step A, W-B): the cut
// rule needs a configured session_start hook and a run that is not shadow. A signal
// that lands during the start of a run with no start hook, or of a shadow run, takes
// today's interrupted path: EndSession IS called (reason cancel), exit 130. A run
// that has only session_end hooks therefore keeps its session_end on an early
// SIGINT. The control reports a start hook and gets the cut path: no EndSession.
func TestDriveSignalWithoutStartHookTakesInterruptedPath(t *testing.T) {
	cases := []struct {
		name     string
		hasStart bool
		shadow   bool
		wantEnd  bool
	}{
		{"no start hook", false, false, true},
		{"shadow run", true, true, true},
		{"start hook (control)", true, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 0)
			h.cfg.Shadow = tc.shadow
			h.spy.hasStartHook = tc.hasStart
			reasons := h.recordEnd()
			// The signal lands during the start. WaitTurns blocks until the first
			// signal has been handled, so a signal the watcher has not yet seen when
			// Submit would be reached still ends in the interrupted path: the
			// outcome does not depend on timing.
			h.spy.waitTurns = func(call int, ctx context.Context) error {
				if call == 1 {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			}
			h.spy.onStartNewSession = func() { h.sigs <- syscall.SIGINT }
			h.spy.runStart = func(ctx context.Context) error {
				<-ctx.Done() // a signal during a start hook, or during none
				return nil
			}
			res := h.run(t)
			if res.Code != exitInterrupted || res.Status != statusInterrupted {
				t.Errorf("result = %+v, want 130 interrupted", res)
			}
			wantReasons := []string(nil)
			if tc.wantEnd {
				wantReasons = []string{"cancel"}
			}
			if !slices.Equal(*reasons, wantReasons) {
				t.Errorf("EndSession reasons = %v, want %v", *reasons, wantReasons)
			}
		})
	}
}

// TestDriveRootCancelDuringSessionStartIsAPlainError (m85-d9 step B, review 5a W1):
// a root cancelled while a session_start hook runs is a failed start (code 1, status
// error, one error line of kind session_start, no StartSession, Announce or Submit,
// EndSession reason "error"), whatever the hook's on_error and so whatever the host
// returns: a `block` hook the root killed comes back as a block failure (which must
// not become exit 4 and a hook_blocked line), and a `warn` one as nil (which must not
// go on to Submit under a cancelled root). The control is a block failure with the
// root alive, which is still exit 4 and hook_blocked. It fails if the driver checks
// the error's type before the root.
func TestDriveRootCancelDuringSessionStartIsAPlainError(t *testing.T) {
	blockErr := &app.SessionStartBlockedError{Hook: "gate", Reason: "killed"}
	cases := []struct {
		name       string
		rootCancel bool
		ret        error
		code       int
		status     string
		kind       string
		reason     string
	}{
		{"block hook killed by the root", true, blockErr, exitFailure, "error", "session_start", "error"},
		{"warn hook killed by the root", true, nil, exitFailure, "error", "session_start", "error"},
		{"hook returns the context error", true, context.Canceled, exitFailure, "error", "session_start", "error"},
		{"block failure, root alive (control)", false, blockErr, exitDenied, "denied", "hook_blocked", "exit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 0)
			stderr := &syncBuf{}
			h.cfg.Stderr = stderr
			h.cfg.Announce = func() { h.spy.rec("Announce") }
			root, cancelRoot := context.WithCancel(context.Background())
			defer cancelRoot()
			h.spy.rootCtx = root
			h.spy.hasStartHook = true
			reasons := h.recordEnd()
			h.spy.runStart = func(context.Context) error {
				if tc.rootCancel {
					cancelRoot()
				}
				return tc.ret
			}
			res := h.run(t)
			if res.Code != tc.code || res.Status != tc.status {
				t.Errorf("result = %+v, want code %d status %s", res, tc.code, tc.status)
			}
			calls := h.spy.Calls()
			for _, banned := range []string{"StartSession", "Announce", "Submit", "WaitHookRuns"} {
				if slices.Contains(calls, banned) {
					t.Errorf("%s was called: %v", banned, calls)
				}
			}
			if !slices.Equal(*reasons, []string{tc.reason}) {
				t.Errorf("EndSession reasons = %v, want [%s]", *reasons, tc.reason)
			}
			ls := h.lines(t)
			if n := countOf(lineTypes(ls), "error"); n != 1 {
				t.Fatalf("%d error lines, want 1: %+v", n, ls)
			}
			if k := ls[typeIndex(ls, "error")].Data["kind"]; k != tc.kind {
				t.Errorf("error kind = %v, want %s", k, tc.kind)
			}
			if stderr.String() == "" {
				t.Error("nothing was written to stderr for the failed start")
			}
		})
	}
}

// TestDriveStartErrorPrintedOnce (m85-d9 step B, review 5a S2; 5b W1): a failed start
// is written to stderr once. In a plain run the progress writer says the error
// event ("kirsch: error (<kind>): <message>") when it is delivered, so the driver adds
// no line of its own (it decides after the writer has stopped, and says the error
// itself when the writer did not; the real-App plain root-cancel run in
// TestRunRootCancelDuringSessionStartIsAPlainErrorRealApp covers that side);
// in a --json run (no progress writer) the driver's line is the only one; and an error
// that has no event (a lock error) is printed by the driver in either mode. The
// progress writer and the driver's stderr are one buffer here, as they are one stream
// in a real run.
func TestDriveStartErrorPrintedOnce(t *testing.T) {
	const msg = "start went wrong"
	cases := []struct {
		name     string
		plain    bool
		fromHook bool
	}{
		{"plain run, hook error", true, true},
		{"json run, hook error", false, true},
		{"plain run, lock error (no event)", true, false},
		{"json run, lock error", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 0)
			stderr := &syncBuf{}
			h.cfg.Stderr = stderr
			if tc.plain {
				h.obs = newObserver(h.obs.inner, 0, stderr)
				h.spy.obs, h.cfg.Obs = h.obs, h.obs
			}
			if tc.fromHook {
				h.spy.hasStartHook = true
				h.spy.runStart = func(context.Context) error { return errors.New(msg) }
			} else {
				h.spy.acquireErr = errors.New(msg)
			}
			h.run(t)
			h.obs.stopProgress(time.Second)
			if n := strings.Count(stderr.String(), msg); n != 1 {
				t.Errorf("stderr holds the error %d times, want once:\n%s", n, stderr.String())
			}
		})
	}
}

// TestEndBlockExitCode (m85-d9 step B, H4, D13): withEndBlock turns 0 and 1 into 4
// and leaves 2, 3, 5, 130, 129, 143 (which win over 4) and 4 itself alone. The
// control column is the same code with no block failure, which is never changed.
func TestEndBlockExitCode(t *testing.T) {
	cases := []struct {
		code, want int
	}{
		{exitDone, exitDenied},
		{exitFailure, exitDenied},
		{exitMaxTurns, exitMaxTurns},
		{exitBudget, exitBudget},
		{exitDenied, exitDenied},
		{exitProvider, exitProvider},
		{exitSIGHUP, exitSIGHUP},
		{exitInterrupted, exitInterrupted},
		{exitSIGTERM, exitSIGTERM},
	}
	for _, tc := range cases {
		if got := withEndBlock(tc.code, true); got != tc.want {
			t.Errorf("withEndBlock(%d, true) = %d, want %d", tc.code, got, tc.want)
		}
		if got := withEndBlock(tc.code, false); got != tc.code {
			t.Errorf("withEndBlock(%d, false) = %d, want %d (control)", tc.code, got, tc.code)
		}
	}
}

// TestDriveSignalDuringNormalEndSessionStatus (m85-d9 step B, review 5b W2): a first
// signal that arrives while EndSession runs on the normal path (the turn finished
// and the run is ending as done) gives exit 130, and the session_ended line says
// "interrupted" with it, whatever the seam returns: it does not say "done", or
// "denied" for a cut `block` hook, over an exit code of 130. The controls are the same
// runs with no signal, which keep done/0 and denied/4. The line is read from the
// stream, because drive overwrites the result's own status from the final code.
func TestDriveSignalDuringNormalEndSessionStatus(t *testing.T) {
	cases := []struct {
		name    string
		blocked bool
		signal  bool
		code    int
		status  string
	}{
		{"no hook failure, signal", false, true, exitInterrupted, "interrupted"},
		{"block failure, signal", true, true, exitInterrupted, "interrupted"},
		{"no hook failure, no signal (control)", false, false, exitDone, "done"},
		{"block failure, no signal (control)", true, false, exitDenied, "denied"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, 0)
			h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
			h.cfg.EndSession = func(context.Context, string) bool {
				if tc.signal {
					h.sigs <- syscall.SIGINT
					// The watcher goroutine takes the signal and records its code; the
					// line is written after this returns.
					time.Sleep(200 * time.Millisecond)
				}
				return tc.blocked
			}
			res := h.run(t)
			if res.Code != tc.code {
				t.Errorf("code = %d, want %d", res.Code, tc.code)
			}
			ls := h.lines(t)
			if last := ls[len(ls)-1]; last.Type != "session_ended" || last.Data["status"] != tc.status {
				t.Errorf("last line = %+v, want session_ended with status %s", last, tc.status)
			}
		})
	}
}

// TestDriveEndSessionBlockedGivesExit4 (m85-d9 step B, design 2.6): the EndSession
// seam returning true (a `block` session_end hook failed) makes a normal end exit 4
// and session_ended status denied where it would be 0, or 1 (a barrier that never
// came, a plain start error); 2, 3 and 5 keep their code. The reason the seam got was
// chosen before the call and is not changed by its result. A signal keeps 130 and
// status interrupted, and an output failure keeps 1 and status error: both outrank 4.
// Every row has a control with the seam returning false, which gives the code the
// run would have had.
func TestDriveEndSessionBlockedGivesExit4(t *testing.T) {
	turnErr := func(kind string) func(s *spyApp) {
		return func(s *spyApp) { s.obs.Send(event.TurnError{Kind: kind, Message: "m"}) }
	}
	complete := func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
	cases := []struct {
		name   string
		setup  func(h *harness)
		code   int // with the seam blocked
		status string
		ctl    int // with the seam not blocked
		reason string
	}{
		{"complete turn", func(h *harness) { h.spy.onSubmit = complete }, exitDenied, "denied", exitDone, "exit"},
		{"barrier never came", func(h *harness) {
			h.cfg.BarrierBound = 50 * time.Millisecond
			h.spy.dropBarrier = true
			h.spy.onSubmit = complete
		}, exitDenied, "denied", exitFailure, "error"},
		{"plain start error", func(h *harness) {
			h.spy.hasStartHook = true
			h.spy.runStart = func(context.Context) error { return errors.New("no session") }
		}, exitDenied, "denied", exitFailure, "error"},
		{"max turns", func(h *harness) { h.spy.onSubmit = turnErr("max_turns_exceeded") }, exitMaxTurns, "max_turns", exitMaxTurns, "exit"},
		{"budget", func(h *harness) {
			h.spy.onSubmit = func(s *spyApp) {
				s.obs.Send(event.Notice{Text: budgetNoticePrefix + ": x"})
				s.obs.Send(event.TurnComplete{})
			}
		}, exitBudget, "budget", exitBudget, "exit"},
		{"provider", func(h *harness) { h.spy.onSubmit = turnErr("turn_error") }, exitProvider, "provider_error", exitProvider, "error"},
		{"signal", func(h *harness) {
			h.sigs <- syscall.SIGINT
			h.spy.waitTurns = func(call int, ctx context.Context) error {
				if call == 1 {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			}
		}, exitInterrupted, "interrupted", exitInterrupted, "cancel"},
		{"output failure", func(h *harness) {
			failed := make(chan struct{})
			close(failed)
			h.cfg.Failed = failed
			h.spy.waitTurns = func(call int, ctx context.Context) error {
				if call == 1 {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			}
		}, exitFailure, "error", exitFailure, "error"},
	}
	for _, tc := range cases {
		for _, blocked := range []bool{true, false} {
			name := tc.name + " blocked"
			want := tc.code
			if !blocked {
				name, want = tc.name+" (control)", tc.ctl
			}
			t.Run(name, func(t *testing.T) {
				h := newHarness(t, 0)
				tc.setup(h)
				reasons := h.recordEndResult(blocked)
				res := h.run(t)
				if res.Code != want {
					t.Errorf("code = %d, want %d", res.Code, want)
				}
				wantStatus := statusFor(want)
				if res.Status != wantStatus {
					t.Errorf("status = %s, want %s", res.Status, wantStatus)
				}
				if blocked && tc.status != res.Status {
					t.Errorf("status = %s, want %s", res.Status, tc.status)
				}
				ls := h.lines(t)
				if last := ls[len(ls)-1]; last.Type != "session_ended" || last.Data["status"] != res.Status {
					t.Errorf("last line = %+v, want session_ended with status %s", last, res.Status)
				}
				if !slices.Equal(*reasons, []string{tc.reason}) {
					t.Errorf("EndSession reasons = %v, want [%s]: the result must not change the reason", *reasons, tc.reason)
				}
			})
		}
	}
}
