package app

// The contract the TUI's hold depends on (plan/milestones/esc-stale-ending-design.md,
// section 2): every Submit gets exactly one ending message, TurnCompleteMsg,
// TurnErrorMsg or TurnCancelledMsg. The TUI keeps busy from the prompt until that
// message, so a Submit that sent none would leave it busy for good, and one that
// sent two would end a later turn's busy state early.
//
// The table covers the exits that a scripted provider or a plain Submit can reach.
// The other exits keep their own tests: a cancelled or failed compaction
// (compaction_test.go), a rejected loop card (loop_approval_test.go), the cost cap
// and a refused session (app_test.go, session_fence_test.go) and a cancel while
// git_commit settles (commit_record_test.go).

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// funcProvider is a provider.Provider that runs a function for each Stream call.
type funcProvider func(ctx context.Context, onEvent func(provider.StreamEvent)) error

// Stream runs the function.
func (f funcProvider) Stream(ctx context.Context, _ provider.Request, onEvent func(provider.StreamEvent)) error {
	return f(ctx, onEvent)
}

// newEndingEnv builds an App over a temporary repo whose provider is p, and starts
// its session. Every message the app sends the tui goes to the returned collector,
// and then to onMsg when it is not nil, on the sending goroutine.
func newEndingEnv(t *testing.T, p provider.Provider, onMsg func(any)) (*App, *collector) {
	t.Helper()
	isolateGit(t)
	repo := newGitRepo(t, map[string]string{"seed.txt": "seed\n"})
	ws, err := workspace.Detect(repo)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Provider.Default = "anthropic"
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	c := newCollector(-1)
	a := New(ws, cfg, telemetry.Disabled())
	a.sendFn = func(msg any) {
		c.send(msg)
		if onMsg != nil {
			onMsg(msg)
		}
	}
	t.Cleanup(a.Close)
	a.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return p, nil
	}
	a.StartSession(getenvKey)
	return a, c
}

// endings counts the ending messages in msgs by type.
func endings(msgs []any) (complete, failed, cancelled int) {
	return countMsgs[tui.TurnCompleteMsg](msgs), countMsgs[tui.TurnErrorMsg](msgs), countMsgs[tui.TurnCancelledMsg](msgs)
}

// settledEndings waits until at least want ending messages have arrived, then until
// the message count has not moved for 150 ms (so a second, wrong ending would show),
// and returns every message the app sent.
func settledEndings(t *testing.T, c *collector, want int) []any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	total := func() int { a, b, d := endings(c.snapshot()); return a + b + d }
	for total() < want {
		if time.Now().After(deadline) {
			t.Fatalf("%d ending messages after 15s, want %d: %#v", total(), want, c.snapshot())
		}
		time.Sleep(5 * time.Millisecond)
	}
	last, stableSince := len(c.snapshot()), time.Now()
	for time.Since(stableSince) < 150*time.Millisecond {
		if n := len(c.snapshot()); n != last {
			last, stableSince = n, time.Now()
		}
		time.Sleep(10 * time.Millisecond)
	}
	return c.snapshot()
}

// TestEveryTurnExitSendsOneEndingMessage: entry point App.Submit (and CancelTurn).
// Each case is one way out of a Submit; each expects the named ending messages and
// nothing else of that family.
func TestEveryTurnExitSendsOneEndingMessage(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		a, c := newEndingEnv(t, &scriptedSSE{bodies: []string{sseReply("done")}}, nil)
		a.Submit("hello", getenvKey)
		msgs := settledEndings(t, c, 1)
		a.inFlight.Wait()
		if ok, bad, can := endings(msgs); ok != 1 || bad != 0 || can != 0 {
			t.Errorf("success: complete=%d error=%d cancelled=%d, want 1, 0, 0", ok, bad, can)
		}
	})

	t.Run("provider error", func(t *testing.T) {
		a, c := newEndingEnv(t, funcProvider(func(context.Context, func(provider.StreamEvent)) error {
			return errors.New("provider exploded")
		}), nil)
		a.Submit("hello", getenvKey)
		msgs := settledEndings(t, c, 1)
		a.inFlight.Wait()
		if ok, bad, can := endings(msgs); ok != 0 || bad != 1 || can != 0 {
			t.Errorf("provider error: complete=%d error=%d cancelled=%d, want 0, 1, 0", ok, bad, can)
		}
	})

	t.Run("cancel", func(t *testing.T) {
		entered := make(chan struct{})
		var once sync.Once
		a, c := newEndingEnv(t, funcProvider(func(ctx context.Context, _ func(provider.StreamEvent)) error {
			once.Do(func() { close(entered) })
			<-ctx.Done()
			return ctx.Err()
		}), nil)
		a.Submit("hello", getenvKey)
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("the provider was never called")
		}
		a.CancelTurn()
		msgs := settledEndings(t, c, 1)
		a.inFlight.Wait()
		if ok, bad, can := endings(msgs); ok != 0 || bad != 0 || can != 1 {
			t.Errorf("cancel: complete=%d error=%d cancelled=%d, want 0, 0, 1", ok, bad, can)
		}
	})

	t.Run("no key", func(t *testing.T) {
		a, c := newEndingEnv(t, &scriptedSSE{bodies: []string{sseReply("done")}}, nil)
		a.Submit("hello", func(string) string { return "" })
		msgs := settledEndings(t, c, 1)
		a.inFlight.Wait()
		if ok, bad, can := endings(msgs); ok != 0 || bad != 1 || can != 0 {
			t.Errorf("no key: complete=%d error=%d cancelled=%d, want 0, 1, 0", ok, bad, can)
		}
	})

	// A second prompt while a turn is open is refused with its own TurnErrorMsg, and
	// the first turn still ends with one message of its own: two Submits, two endings.
	t.Run("turn open refusal", func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		a, c := newEndingEnv(t, funcProvider(func(ctx context.Context, _ func(provider.StreamEvent)) error {
			once.Do(func() { close(entered) })
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
			return errors.New("released")
		}), nil)
		a.Submit("first", getenvKey)
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("the provider was never called")
		}
		a.Submit("second", getenvKey)
		// The refusal is one ending-type message while the first turn is still open.
		deadline := time.Now().Add(10 * time.Second)
		for countMsgs[tui.TurnErrorMsg](c.snapshot()) == 0 {
			if time.Now().After(deadline) {
				t.Fatal("no refusal of the second prompt")
			}
			time.Sleep(5 * time.Millisecond)
		}
		close(release)
		msgs := settledEndings(t, c, 2)
		a.inFlight.Wait()
		if ok, bad, can := endings(msgs); ok+bad+can != 2 {
			t.Errorf("turn open refusal: complete=%d error=%d cancelled=%d, want 2 endings for 2 prompts", ok, bad, can)
		}
	})
}

// TestEscThenPromptsNeverMeetTheAppsBusyRefusal is the end-to-end check of the fix:
// a real tui.Model, fed every message the real App sends it, with Submit and Cancel
// wired to the App. A provider that blocks until its context ends keeps turn 1
// open. After Esc the test types and sends a prompt every millisecond for about
// 300 ms. The TUI must hold busy until turn 1's ending message has arrived, so no
// prompt reaches Submit while the App's turn is open and the App sends no `busy`
// refusal; once the ending has arrived, the next prompt starts turn 2.
//
// Timing decides whether the unfixed TUI would have sent a prompt inside the
// window, so this is a regression stress check, not a deterministic reproduction of
// the old failure; the deterministic ones are in internal/tui/esc_stale_ending_test.go.
func TestEscThenPromptsNeverMeetTheAppsBusyRefusal(t *testing.T) {
	var mu sync.Mutex // guards m and submits: the test and the app's outbox goroutine both drive the model
	m := liveModel(false)
	submits := 0
	entered := make(chan struct{})
	var once sync.Once
	a, c := newEndingEnv(t, funcProvider(func(ctx context.Context, _ func(provider.StreamEvent)) error {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		return ctx.Err()
	}), func(msg any) {
		mu.Lock()
		m = feed(m, msg)
		mu.Unlock()
	})
	mu.Lock()
	m.Submit = func(text string) {
		submits++
		a.Submit(text, getenvKey)
	}
	m.Cancel = a.CancelTurn
	mu.Unlock()
	press := func(msgs ...tea.Msg) {
		mu.Lock()
		m = feed(m, msgs...)
		mu.Unlock()
	}

	press(keysOf("first")...)
	press(tea.KeyMsg{Type: tea.KeyEnter})
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("turn 1 never reached the provider")
	}
	press(tea.KeyMsg{Type: tea.KeyEsc})
	for i := 0; i < 300; i++ {
		press(keysOf("again")...)
		press(tea.KeyMsg{Type: tea.KeyEnter})
		time.Sleep(time.Millisecond)
	}
	a.CancelTurn() // ends turn 2, if it started, so the cleanup does not wait on it

	for _, msg := range c.snapshot() {
		if e, ok := msg.(tui.TurnErrorMsg); ok && e.Kind == "busy" {
			t.Errorf("the app refused a prompt as busy: %q", e.Message)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if submits < 2 {
		t.Errorf("Submit called %d times, want at least 2: the prompt after the ending must start turn 2", submits)
	}
}
