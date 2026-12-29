package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// stubFE is a recording event.HeadlessFrontend. Its Emits is true for the
// internal/event types and false for everything else (the TUI-only messages), as
// jsonfe's is. Its Decide records the request's ID and the answer the App handed
// it, and returns decide's decision, a denial by default. It keeps no seen set, so
// it needs no prior Send. Unlike jsonfe it does not hold itself to the answer, so
// a test can make it loosen one and see the App overrule it.
type stubFE struct {
	mu         sync.Mutex
	got        []any    // messages recorded by Send
	order      []string // "send:<type>" and "close", in the order they happened
	sends      int      // Send calls begun, recorded or not
	afterClose int      // Send calls begun after Close had begun
	closes     int
	closing    bool
	closeErr   error
	decided    []int64
	answers    []event.ApprovalDecision // the answer the App handed Decide, per request
	closedCh   chan struct{}

	// onSend, when set, runs at the start of each Send with the 1-based count of
	// Sends begun. It may block. A false return makes Send return without
	// recording the message, as jsonfe's Send does when Close wakes it.
	onSend func(n int, msg any) bool
	// decide, when set, answers Decide.
	decide func(event.ApprovalRequested) event.ApprovalDecision
	// keep, when set and decide is not, makes Decide return the answer it was
	// handed unchanged: the frontend that records what the App decided.
	keep bool
}

var _ event.HeadlessFrontend = (*stubFE)(nil)

func newStubFE() *stubFE { return &stubFE{closedCh: make(chan struct{})} }

func (s *stubFE) Send(msg any) {
	s.mu.Lock()
	s.sends++
	n := s.sends
	if s.closing {
		s.afterClose++
	}
	hook := s.onSend
	s.mu.Unlock()
	if hook != nil && !hook(n, msg) {
		return
	}
	s.mu.Lock()
	s.got = append(s.got, msg)
	s.order = append(s.order, fmt.Sprintf("send:%T", msg))
	s.mu.Unlock()
}

func (s *stubFE) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closing = true
	s.closes++
	s.order = append(s.order, "close")
	if s.closes == 1 {
		close(s.closedCh)
	}
	return s.closeErr
}

func (s *stubFE) Decide(req event.ApprovalRequested, answer event.ApprovalDecision) event.ApprovalDecision {
	s.mu.Lock()
	s.decided = append(s.decided, req.ID)
	s.answers = append(s.answers, answer)
	fn := s.decide
	s.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	if s.keep {
		return answer // a frontend that keeps the answer, as jsonfe does
	}
	return event.ApprovalDecision{Verdict: event.ApprovalDeny, Source: event.ApprovalSourceDecider}
}

func (s *stubFE) Emits(msg any) bool {
	return strings.HasPrefix(fmt.Sprintf("%T", msg), "event.")
}

// received returns a copy of the recorded messages.
func (s *stubFE) received() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]any(nil), s.got...)
}

// closeCount returns how many times Close ran.
func (s *stubFE) closeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closes
}

// sendsAfterClose returns how many Send calls began after Close had begun.
func (s *stubFE) sendsAfterClose() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.afterClose
}

// orderLog returns a copy of the stub's event log.
func (s *stubFE) orderLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.order...)
}

// newHeadlessApp builds an App over the repo-small fixture with fe connected by
// SetHeadless and no SetSendFn, so items reach fe.Send. The App's Close runs at
// test cleanup.
func newHeadlessApp(t *testing.T, fe event.HeadlessFrontend) *App {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "repo-small"))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	a := New(ws, cfg, telemetry.Disabled())
	t.Cleanup(a.Close)
	if err := a.SetHeadless(fe); err != nil {
		t.Fatalf("SetHeadless: %v", err)
	}
	return a
}

// withDebugLog gives a a file logger and returns the file's path.
func withDebugLog(t *testing.T, a *App) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "debug.log")
	log, err := telemetry.New(telemetry.Options{Path: path, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	a.log = log
	return path
}

// ctxFor returns a context that ends after d.
func ctxFor(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

// ---- SetHeadless, Attach, NewSession, SendEvent --------------------------------

// TestSetHeadlessRejects: SetHeadless refuses a nil frontend (an interface or a
// typed nil) and a second one; it refuses after Attach; Attach after it panics;
// NewSession after it returns ErrHeadlessNewSession and creates no session file;
// SendEvent and CloseFrontend before it return ErrNotHeadless; Attach(nil) leaves
// the App open to SetHeadless.
func TestSetHeadlessRejects(t *testing.T) {
	newBare := func(t *testing.T) *App {
		t.Helper()
		root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "repo-small"))
		if err != nil {
			t.Fatal(err)
		}
		ws, err := workspace.Detect(root)
		if err != nil {
			t.Fatal(err)
		}
		cfg := config.Defaults()
		cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
		a := New(ws, cfg, telemetry.Disabled())
		t.Cleanup(a.Close)
		return a
	}

	t.Run("nil and typed nil", func(t *testing.T) {
		a := newBare(t)
		if err := a.SetHeadless(nil); err == nil {
			t.Error("SetHeadless(nil) returned no error")
		}
		var typed *stubFE
		if err := a.SetHeadless(typed); err == nil {
			t.Error("SetHeadless(typed nil) returned no error")
		}
		if a.headless.Load() || a.fe != nil || a.hfe != nil {
			t.Error("a refused SetHeadless changed the App")
		}
	})
	t.Run("second frontend", func(t *testing.T) {
		a := newBare(t)
		if err := a.SetHeadless(newStubFE()); err != nil {
			t.Fatal(err)
		}
		if err := a.SetHeadless(newStubFE()); err == nil {
			t.Error("a second SetHeadless returned no error")
		}
	})
	t.Run("after Attach", func(t *testing.T) {
		a := newBare(t)
		p := tea.NewProgram(nil, tea.WithInput(nil), tea.WithOutput(io.Discard))
		a.Attach(p)
		if err := a.SetHeadless(newStubFE()); err == nil {
			t.Error("SetHeadless after Attach returned no error")
		}
		if a.headless.Load() {
			t.Error("a refused SetHeadless left the App headless")
		}
	})
	t.Run("Attach(nil) leaves the App open", func(t *testing.T) {
		a := newBare(t)
		a.Attach(nil)
		if a.fe != nil {
			t.Error("Attach(nil) set a frontend")
		}
		if err := a.SetHeadless(newStubFE()); err != nil {
			t.Errorf("SetHeadless after Attach(nil): %v", err)
		}
	})
	t.Run("Attach after SetHeadless panics", func(t *testing.T) {
		a := newBare(t)
		if err := a.SetHeadless(newStubFE()); err != nil {
			t.Fatal(err)
		}
		defer func() {
			r := recover()
			msg, _ := r.(string)
			if !strings.Contains(msg, "Attach") || !strings.Contains(msg, "SetHeadless") {
				t.Errorf("panic = %v, want a message naming Attach and SetHeadless", r)
			}
		}()
		a.Attach(tea.NewProgram(nil, tea.WithInput(nil), tea.WithOutput(io.Discard)))
		t.Error("Attach after SetHeadless did not panic")
	})
	t.Run("NewSession is refused", func(t *testing.T) {
		a := newBare(t)
		if err := a.SetHeadless(newStubFE()); err != nil {
			t.Fatal(err)
		}
		err := a.NewSession(getenvKey)
		if !errors.Is(err, ErrHeadlessNewSession) {
			t.Fatalf("NewSession = %v, want ErrHeadlessNewSession", err)
		}
		entries, rerr := os.ReadDir(a.cfg.Session.StorageDir)
		if rerr == nil && len(entries) != 0 {
			t.Errorf("NewSession created %d entries under the storage directory", len(entries))
		}
	})
	t.Run("before SetHeadless", func(t *testing.T) {
		a := newBare(t)
		if err := a.SendEvent(event.SessionStarted{}); !errors.Is(err, ErrNotHeadless) {
			t.Errorf("SendEvent = %v, want ErrNotHeadless", err)
		}
		if err := a.CloseFrontend(context.Background()); !errors.Is(err, ErrNotHeadless) {
			t.Errorf("CloseFrontend = %v, want ErrNotHeadless", err)
		}
	})
}

// TestApprovalOutcomeForIsClosed: a request is approved once only when the App's
// answer and the frontend's decision are both ApprovalOnce. Every other pair is a
// denial: a frontend that loosens a denying answer, a frontend that denies an
// allowing one, ApprovalSession in either place, and any unknown value, the zero
// decision, the first value past ApprovalSession and 0xff included.
func TestApprovalOutcomeForIsClosed(t *testing.T) {
	verdicts := []struct {
		name string
		v    event.ApprovalVerdict
	}{
		{"once", event.ApprovalOnce},
		{"session", event.ApprovalSession},
		{"deny", event.ApprovalDeny},
		{"zero", 0},
		{"first past session", event.ApprovalVerdict(3)},
		{"0xff", event.ApprovalVerdict(0xff)},
	}
	for _, ans := range verdicts {
		for _, dec := range verdicts {
			want := ApprovalOutcomeDeny
			if ans.v == event.ApprovalOnce && dec.v == event.ApprovalOnce {
				want = ApprovalOutcomeOnce
			}
			got := approvalOutcomeFor(event.ApprovalDecision{Verdict: ans.v}, event.ApprovalDecision{Verdict: dec.v})
			if got != want {
				t.Errorf("answer %s, decision %s: outcome = %d, want %d", ans.name, dec.name, got, want)
			}
		}
	}
	// The source does not change the outcome.
	once := event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourcePolicyFile}
	if got := approvalOutcomeFor(once, once); got != ApprovalOutcomeOnce {
		t.Errorf("once from the policy file = %d, want Once", got)
	}
}

// TestHeadlessApprovalIsAnsweredByTheFrontend: Request, on a headless App, sends
// the ApprovalRequested event to the frontend, then asks Decide, and returns its
// outcome without blocking. A denial gives ApprovalOutcomeDeny. A frontend's Once
// gives Once only when the App's own answer allows it, here an approval file that
// allows "ls"; with no file the answer is a denial and the same frontend is
// overruled.
func TestHeadlessApprovalIsAnsweredByTheFrontend(t *testing.T) {
	for _, tc := range []struct {
		name    string
		verdict event.ApprovalVerdict
		file    bool
		want    ApprovalOutcome
	}{
		{"deny", event.ApprovalDeny, true, ApprovalOutcomeDeny},
		{"once with a file that allows it", event.ApprovalOnce, true, ApprovalOutcomeOnce},
		{"once with no file is overruled", event.ApprovalOnce, false, ApprovalOutcomeDeny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fe := newStubFE()
			fe.decide = func(event.ApprovalRequested) event.ApprovalDecision {
				return event.ApprovalDecision{Verdict: tc.verdict, Source: event.ApprovalSourceDecider}
			}
			a := newHeadlessApp(t, fe)
			if tc.file {
				setAllowFile(t, a, `commands = { allow = ["ls"] }`)
			}
			type result struct {
				out ApprovalOutcome
				err error
			}
			done := make(chan result, 1)
			go func() {
				out, err := a.Request(context.Background(), ApprovalRequest{
					ID: 41, Description: "run ls", Operation: policy.OperationCommand, Argv: []string{"ls"},
				})
				done <- result{out, err}
			}()
			select {
			case r := <-done:
				if r.err != nil || r.out != tc.want {
					t.Fatalf("Request = %d, %v; want %d", r.out, r.err, tc.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Request blocked on a headless App")
			}
			got := fe.received()
			if len(got) != 1 {
				t.Fatalf("frontend received %d messages, want the one request", len(got))
			}
			req, ok := got[0].(event.ApprovalRequested)
			if !ok || req.ID != 41 {
				t.Errorf("message = %#v, want an ApprovalRequested with ID 41", got[0])
			}
			fe.mu.Lock()
			decided := append([]int64(nil), fe.decided...)
			fe.mu.Unlock()
			if len(decided) != 1 || decided[0] != 41 {
				t.Errorf("Decide ran for %v, want once for 41", decided)
			}
		})
	}
}

// ---- WaitTurns and CloseFrontend (design section 2.5, tests 1-12) ---------------

// TestWaitTurnsReturnsWhenTurnsEnd (1): with one inFlight held, WaitTurns with a
// 50ms context returns the context's error; after Done it returns nil.
func TestWaitTurnsReturnsWhenTurnsEnd(t *testing.T) {
	a := newHeadlessApp(t, newStubFE())
	a.inFlight.Add(1)
	err := a.WaitTurns(ctxFor(t, 50*time.Millisecond))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitTurns with a turn running = %v, want DeadlineExceeded", err)
	}
	a.inFlight.Done()
	if err := a.WaitTurns(ctxFor(t, 5*time.Second)); err != nil {
		t.Fatalf("WaitTurns after the turn ended = %v, want nil", err)
	}
}

// TestCloseFrontendWaitsForTurnsThenDelivers (2): a goroutine standing for a tool
// goroutine queues turn_complete after CloseFrontend has entered its wait (a hook
// forces that), then ends the turn. CloseFrontend returns nil only after the stub
// has received the item, and the stub's Close runs after that Send.
func TestCloseFrontendWaitsForTurnsThenDelivers(t *testing.T) {
	fe := newStubFE()
	a := newHeadlessApp(t, fe)
	entered := make(chan struct{})
	a.waitTurnsHook = func() { close(entered) }
	a.inFlight.Add(1)
	go func() {
		<-entered
		a.sendAsyncSequence([]tea.Msg{event.TurnComplete{}})
		a.inFlight.Done()
	}()
	if err := a.CloseFrontend(ctxFor(t, 5*time.Second)); err != nil {
		t.Fatalf("CloseFrontend = %v, want nil", err)
	}
	want := []string{"send:event.TurnComplete", "close"}
	if got := fe.orderLog(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("frontend saw %v, want %v", got, want)
	}
}

// TestCloseFrontendBoundedWhenTurnsHang (3): a turn that never ends and nothing
// queued: CloseFrontend returns within a second with ErrTurnsStillRunning, no
// ErrDrainIncomplete (the drain was idle), and the stub's Close ran once.
func TestCloseFrontendBoundedWhenTurnsHang(t *testing.T) {
	fe := newStubFE()
	a := newHeadlessApp(t, fe)
	a.inFlight.Add(1)
	t.Cleanup(a.inFlight.Done)
	start := time.Now()
	err := a.CloseFrontend(ctxFor(t, 50*time.Millisecond))
	if took := time.Since(start); took > time.Second {
		t.Errorf("CloseFrontend took %v", took)
	}
	if !errors.Is(err, ErrTurnsStillRunning) {
		t.Errorf("CloseFrontend = %v, want ErrTurnsStillRunning", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("ErrTurnsStillRunning does not wrap the context's error: %v", err)
	}
	if errors.Is(err, ErrDrainIncomplete) {
		t.Errorf("an idle drain was reported incomplete: %v", err)
	}
	if n := fe.closeCount(); n != 1 {
		t.Errorf("the frontend was closed %d times, want 1", n)
	}
}

// TestEnqueueAfterClosingDoesNotAddToWaitGroup (4): (a) after CloseFrontend, an
// async sequence and a send both return at once and nothing reaches the stub;
// (b) a burst of async sequences racing CloseFrontend ends with no panic and no
// Send after Close.
func TestEnqueueAfterClosingDoesNotAddToWaitGroup(t *testing.T) {
	t.Run("after CloseFrontend", func(t *testing.T) {
		fe := newStubFE()
		a := newHeadlessApp(t, fe)
		if err := a.CloseFrontend(ctxFor(t, 5*time.Second)); err != nil {
			t.Fatal(err)
		}
		before := len(fe.received())
		sendsBefore := func() int { fe.mu.Lock(); defer fe.mu.Unlock(); return fe.sends }()
		done := make(chan struct{})
		go func() {
			a.sendAsyncSequence([]tea.Msg{event.Notice{Text: "late"}})
			a.send(a.currentGen(), event.Notice{Text: "late, waited for"})
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("a send after closing did not return")
		}
		fe.mu.Lock()
		sends := fe.sends
		fe.mu.Unlock()
		if sends != sendsBefore || len(fe.received()) != before {
			t.Errorf("a refused item reached the frontend (sends %d -> %d)", sendsBefore, sends)
		}
		if n := fe.sendsAfterClose(); n != 0 {
			t.Errorf("%d Sends began after Close", n)
		}
	})
	t.Run("race", func(t *testing.T) {
		iterations := 1000
		if testing.Short() {
			iterations = 100
		}
		for i := 0; i < iterations; i++ {
			fe := newStubFE()
			a := newHeadlessApp(t, fe)
			var wg sync.WaitGroup
			for g := 0; g < 4; g++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for k := 0; k < 5; k++ {
						a.sendAsyncSequence([]tea.Msg{event.Notice{Text: "x"}})
					}
				}()
			}
			_ = a.CloseFrontend(ctxFor(t, 5*time.Second))
			wg.Wait()
			if n := fe.sendsAfterClose(); n != 0 {
				t.Fatalf("iteration %d: %d Sends began after Close", i, n)
			}
		}
	})
}

// TestSendAfterClosingReturnsAtOnce (5): after CloseFrontend, send returns within
// a second though the root context is not cancelled.
func TestSendAfterClosingReturnsAtOnce(t *testing.T) {
	a := newHeadlessApp(t, newStubFE())
	if err := a.CloseFrontend(ctxFor(t, 5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if a.rootCtx.Err() != nil {
		t.Fatal("setup: the root context is cancelled")
	}
	done := make(chan struct{})
	go func() { a.send(a.currentGen(), event.Notice{Text: "x"}); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("send blocked after the outbox closed: a refused item's done channel is not closed")
	}
}

// TestCloseFrontendOnce (6): two calls close the frontend once, and the second
// returns the first's result.
func TestCloseFrontendOnce(t *testing.T) {
	fe := newStubFE()
	fe.closeErr = errors.New("close failed")
	a := newHeadlessApp(t, fe)
	first := a.CloseFrontend(ctxFor(t, 5*time.Second))
	second := a.CloseFrontend(ctxFor(t, 5*time.Second))
	if n := fe.closeCount(); n != 1 {
		t.Errorf("the frontend was closed %d times, want 1", n)
	}
	if !errors.Is(first, fe.closeErr) || first != second {
		t.Errorf("first = %v, second = %v; want the same error, wrapping the Close error", first, second)
	}
}

// TestShutdownOrderKeepsFinalEvents (7): with turn_complete, session_ended and a
// last text delta queued, CloseFrontend then App.Close leaves the stub with all
// three and CloseFrontend nil. The control closes the App first, with the first
// Send held until App.Close has returned: only turn_complete arrives, and the
// order warning is logged.
func TestShutdownOrderKeepsFinalEvents(t *testing.T) {
	queue := func(a *App) {
		a.sendAsyncSequence([]tea.Msg{event.TurnComplete{}})
		if err := a.SendEvent(event.SessionEnded{Status: "done", Turns: 1}); err != nil {
			t.Fatalf("SendEvent: %v", err)
		}
		a.sendAsyncSequence([]tea.Msg{event.AssistantTextDelta{BlockID: 1, Delta: "bye"}})
	}
	const warning = "App.Close before CloseFrontend"

	t.Run("CloseFrontend first", func(t *testing.T) {
		fe := newStubFE()
		a := newHeadlessApp(t, fe)
		logPath := withDebugLog(t, a)
		queue(a)
		if err := a.CloseFrontend(ctxFor(t, 5*time.Second)); err != nil {
			t.Fatalf("CloseFrontend = %v, want nil", err)
		}
		a.Close()
		got := fe.received()
		if len(got) != 3 {
			t.Fatalf("frontend received %d items, want 3: %#v", len(got), got)
		}
		if _, ok := got[0].(event.TurnComplete); !ok {
			t.Errorf("first item = %T, want TurnComplete", got[0])
		}
		if _, ok := got[1].(event.SessionEnded); !ok {
			t.Errorf("second item = %T, want SessionEnded", got[1])
		}
		if _, ok := got[2].(event.AssistantTextDelta); !ok {
			t.Errorf("third item = %T, want the text delta", got[2])
		}
		if raw, _ := os.ReadFile(logPath); strings.Contains(string(raw), warning) {
			t.Errorf("the order warning was logged though CloseFrontend ran first")
		}
	})

	t.Run("App.Close first", func(t *testing.T) {
		fe := newStubFE()
		entered := make(chan struct{})
		release := make(chan struct{})
		t.Cleanup(func() {
			select {
			case <-release:
			default:
				close(release)
			}
		})
		fe.onSend = func(n int, _ any) bool {
			if n == 1 {
				close(entered)
				<-release
			}
			return true
		}
		a := newHeadlessApp(t, fe)
		logPath := withDebugLog(t, a)
		queue(a)
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("the first Send never started")
		}
		a.Close() // the root context is cancelled while the first item is in Send
		close(release)
		a.out.wg.Wait()
		got := fe.received()
		if len(got) != 1 {
			t.Fatalf("frontend received %d items, want only turn_complete: %#v", len(got), got)
		}
		if _, ok := got[0].(event.TurnComplete); !ok {
			t.Errorf("item = %T, want TurnComplete", got[0])
		}
		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), warning) {
			t.Errorf("the order warning is missing from the log: %s", raw)
		}
		if n := a.out.lost.Load(); n != 2 {
			t.Errorf("out.lost = %d, want 2 (session_ended and the text delta)", n)
		}
	})
}

// TestUntrackedProducerAfterClosing (8): the quota gauge goroutine reaches its
// enqueue only after CloseFrontend has run. Nothing panics or blocks, nothing is
// delivered, nothing is counted (the gauge is a TUI-only message, so the stub does
// not emit it), and CloseFrontend returned nil.
func TestUntrackedProducerAfterClosing(t *testing.T) {
	h := newHookEnv(t, &seqProvider{}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": gaugeQuotas}
	h.a.SetGetenv(getenvKey)
	h.a.sendFn = nil // items must reach the frontend
	fe := newStubFE()
	if err := h.a.SetHeadless(fe); err != nil {
		t.Fatal(err)
	}

	hook, entered, release := holdHook(t)
	h.a.quotaQueueHook = hook
	h.a.sendQuotaGaugeAsync(h.a.currentGen(), "main")
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the gauge goroutine never reached its queueing step: the test proves nothing")
	}
	if err := h.a.CloseFrontend(ctxFor(t, 5*time.Second)); err != nil {
		t.Fatalf("CloseFrontend = %v, want nil", err)
	}
	release()
	// The goroutine holds gaugeMu until it has returned, so the checks run under
	// it, after the goroutine is done.
	h.a.gaugeMu.Lock()
	defer h.a.gaugeMu.Unlock()
	if got := fe.received(); len(got) != 0 {
		t.Errorf("the frontend received %#v after closing", got)
	}
	if n := h.a.out.lost.Load(); n != 0 {
		t.Errorf("out.lost = %d: a message the frontend does not emit was counted", n)
	}
}

// TestCloseFrontendReportsUndrainedItems (9, CR-1, the step 3 timeout): the stub's
// Send for the first item blocks until the stub's Close, then returns without
// recording it, as jsonfe's woken Send does. Three queued items and a 50ms
// context give ErrDrainIncomplete counting 3 (two queued, one in delivery), no
// recorded line, and no Send started after Close.
func TestCloseFrontendReportsUndrainedItems(t *testing.T) {
	fe := newStubFE()
	entered := make(chan struct{})
	fe.onSend = func(n int, _ any) bool {
		if n == 1 {
			close(entered)
			<-fe.closedCh
			return false
		}
		return true
	}
	a := newHeadlessApp(t, fe)
	a.sendAsyncSequence([]tea.Msg{event.Notice{Text: "1"}, event.Notice{Text: "2"}, event.Notice{Text: "3"}})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first Send never started")
	}
	start := time.Now()
	err := a.CloseFrontend(ctxFor(t, 50*time.Millisecond))
	if took := time.Since(start); took > time.Second {
		t.Errorf("CloseFrontend took %v", took)
	}
	if !errors.Is(err, ErrDrainIncomplete) || !strings.Contains(err.Error(), "3 items") {
		t.Fatalf("CloseFrontend = %v, want ErrDrainIncomplete counting 3 items", err)
	}
	a.out.wg.Wait() // the abandoned drain exits
	if got := fe.received(); len(got) != 0 {
		t.Errorf("the stub recorded %#v, want nothing", got)
	}
	if n := fe.sendsAfterClose(); n != 0 {
		t.Errorf("%d Sends began after Close", n)
	}
}

// TestDrainIncompleteCountsOnlyWhatTheFrontendEmits (S1 of review 2c): a TUI-only
// message in the abandoned queue is not counted, and when only such messages remain
// the timeout is no error.
func TestDrainIncompleteCountsOnlyWhatTheFrontendEmits(t *testing.T) {
	fe := newStubFE()
	entered := make(chan struct{})
	fe.onSend = func(n int, _ any) bool {
		if n == 1 {
			close(entered)
			<-fe.closedCh
			return false
		}
		return true
	}
	a := newHeadlessApp(t, fe)
	a.sendAsyncSequence([]tea.Msg{
		event.Notice{Text: "in delivery"},
		tui.QuotaGaugeMsg{}, // queued, TUI-only
		event.Notice{Text: "queued"},
	})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first Send never started")
	}
	err := a.CloseFrontend(ctxFor(t, 50*time.Millisecond))
	if !errors.Is(err, ErrDrainIncomplete) || !strings.Contains(err.Error(), "2 items") {
		t.Fatalf("CloseFrontend = %v, want ErrDrainIncomplete counting 2 items", err)
	}
}

// TestCloseFrontendReportsRefusedEvents (10): between steps 2 and 3 a hook queues
// an event and a TUI-only message. Only the event is counted, and the stub gets
// neither.
func TestCloseFrontendReportsRefusedEvents(t *testing.T) {
	fe := newStubFE()
	a := newHeadlessApp(t, fe)
	a.afterClosingHook = func() {
		a.sendAsyncSequence([]tea.Msg{event.Notice{Text: "refused"}, tui.QuotaGaugeMsg{}})
	}
	err := a.CloseFrontend(ctxFor(t, 5*time.Second))
	if !errors.Is(err, ErrEventsDropped) || !strings.Contains(err.Error(), "1 items") {
		t.Fatalf("CloseFrontend = %v, want ErrEventsDropped counting 1", err)
	}
	if got := fe.received(); len(got) != 0 {
		t.Errorf("the frontend received %#v", got)
	}
}

// TestCloseFrontendReportsDiscardAfterCancel (11): the first Send is held; three
// items are queued; the root context is cancelled and the Send released. The first
// is delivered, the other two are discarded, and CloseFrontend returns
// ErrEventsDropped counting 2.
func TestCloseFrontendReportsDiscardAfterCancel(t *testing.T) {
	fe := newStubFE()
	entered := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	fe.onSend = func(n int, _ any) bool {
		if n == 1 {
			close(entered)
			<-release
		}
		return true
	}
	a := newHeadlessApp(t, fe)
	a.sendAsyncSequence([]tea.Msg{event.Notice{Text: "1"}, event.Notice{Text: "2"}, event.Notice{Text: "3"}})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first Send never started")
	}
	a.rootCancel()
	close(release)
	err := a.CloseFrontend(ctxFor(t, 5*time.Second))
	if !errors.Is(err, ErrEventsDropped) || !strings.Contains(err.Error(), "2 items") {
		t.Fatalf("CloseFrontend = %v, want ErrEventsDropped counting 2", err)
	}
	if got := fe.received(); len(got) != 1 {
		t.Errorf("the frontend recorded %d items, want the first only", len(got))
	}
}

// TestSendEventAfterClosing (12): SendEvent before CloseFrontend delivers; after
// it, ErrFrontendClosing and the stub receives nothing more. The refused event is
// not also counted as dropped.
func TestSendEventAfterClosing(t *testing.T) {
	fe := newStubFE()
	a := newHeadlessApp(t, fe)
	if err := a.SendEvent(event.SessionStarted{SessionID: "s"}); err != nil {
		t.Fatalf("SendEvent before closing = %v", err)
	}
	if err := a.CloseFrontend(ctxFor(t, 5*time.Second)); err != nil {
		t.Fatalf("CloseFrontend = %v", err)
	}
	if got := fe.received(); len(got) != 1 {
		t.Fatalf("frontend received %d items, want the session_started", len(got))
	}
	if err := a.SendEvent(event.SessionEnded{}); !errors.Is(err, ErrFrontendClosing) {
		t.Errorf("SendEvent after closing = %v, want ErrFrontendClosing", err)
	}
	if got := fe.received(); len(got) != 1 {
		t.Errorf("frontend received %d items after closing, want still 1", len(got))
	}
	if n := a.out.lost.Load(); n != 0 {
		t.Errorf("the refused SendEvent was also counted as dropped: out.lost = %d", n)
	}
}
