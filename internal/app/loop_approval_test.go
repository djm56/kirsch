package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// loopCall is the call every loop test puts to ApproveLoop.
var loopCall = agent.ToolCall{ID: "call-1", Name: "read_file", Input: json.RawMessage(`{"path":"a.go"}`)}

// loopAnswer is what a toolExecutor.ApproveLoop call returned.
type loopAnswer struct {
	ok  bool
	err error
}

// errNotLoopApprover is the answer startApproveLoop gives when toolExecutor
// does not implement agent.LoopApprover.
var errNotLoopApprover = errors.New("toolExecutor does not implement agent.LoopApprover")

// startApproveLoop finds ApproveLoop on a toolExecutor the way
// agent.loopGuard.admit does, by asserting agent.LoopApprover on an
// agent.Tools at run time, calls it on its own goroutine and returns the
// channel its answer arrives on. When the assertion fails the answer is
// errNotLoopApprover, so a toolExecutor without the method fails these tests
// on an assertion and not at compile time.
func startApproveLoop(a *App, ctx context.Context, repeats int) <-chan loopAnswer {
	out := make(chan loopAnswer, 1)
	var tools agent.Tools = &toolExecutor{app: a}
	ap, isApprover := tools.(agent.LoopApprover)
	if !isApprover {
		out <- loopAnswer{err: errNotLoopApprover}
		return out
	}
	go func() {
		ok, err := ap.ApproveLoop(ctx, loopCall, repeats)
		out <- loopAnswer{ok, err}
	}()
	return out
}

// TestToolExecutorIsALoopApprover asserts at run time, as
// agent.loopGuard.admit does, that the agent.Tools the app hands the agent
// implements agent.LoopApprover. Without it every repeated call would be
// rejected without a card. The control is a type that implements only
// agent.Tools, for which the same assertion fails.
func TestToolExecutorIsALoopApprover(t *testing.T) {
	var plain agent.Tools = toolsOnly{}
	if _, ok := plain.(agent.LoopApprover); ok {
		t.Fatal("control: a type with only the agent.Tools methods passed the assertion")
	}
	var tools agent.Tools = &toolExecutor{}
	if _, ok := tools.(agent.LoopApprover); !ok {
		t.Error("toolExecutor does not implement agent.LoopApprover")
	}
}

// toolsOnly implements agent.Tools and nothing else. It is the control in
// TestToolExecutorIsALoopApprover and is never called.
type toolsOnly struct{}

// Describe implements agent.Tools.
func (toolsOnly) Describe() []agent.ToolSpec { return nil }

// Invoke implements agent.Tools.
func (toolsOnly) Invoke(context.Context, agent.ToolCall) agent.ToolResult { return agent.ToolResult{} }

// awaitLoopRequest polls c until an ApprovalRequestedMsg has arrived and
// returns it.
func awaitLoopRequest(t *testing.T, c *collector) tui.ApprovalRequestedMsg {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range c.snapshot() {
			if req, ok := m.(tui.ApprovalRequestedMsg); ok {
				return req
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no ApprovalRequestedMsg arrived")
	return tui.ApprovalRequestedMsg{}
}

// awaitLoopAnswer returns what ApproveLoop returned, failing the test when it
// has not returned in time.
func awaitLoopAnswer(t *testing.T, ch <-chan loopAnswer) loopAnswer {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(3 * time.Second):
		t.Fatal("ApproveLoop did not return")
		return loopAnswer{}
	}
}

// pendingApprovals reports how many approvals the App holds.
func pendingApprovals(a *App) int {
	a.approveMu.Lock()
	defer a.approveMu.Unlock()
	return len(a.approvals)
}

// TestApproveLoopSendsALoopCardAndApproves calls ApproveLoop directly on a
// toolExecutor, not through a turn. The card message it sends is checked field
// by field, and Resolve with ApprovalOutcomeOnce, the answer [y] gives, makes
// it return true.
func TestApproveLoopSendsALoopCardAndApproves(t *testing.T) {
	c := newCollector(1000)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	got := startApproveLoop(a, context.Background(), 3)
	req := awaitLoopRequest(t, c)

	if req.Kind != tui.ApprovalKindLoop {
		t.Errorf("Kind = %q, want %q", req.Kind, tui.ApprovalKindLoop)
	}
	if req.Description != "repeated tool call" {
		t.Errorf("Description = %q", req.Description)
	}
	if req.Subject != "read_file" {
		t.Errorf("Subject = %q, want the tool name", req.Subject)
	}
	wantDetail := []string{"read_file requested 3 times in a row with the same input"}
	if len(req.Detail) != 1 || req.Detail[0] != wantDetail[0] {
		t.Errorf("Detail = %q, want %q", req.Detail, wantDetail)
	}
	if req.CanApproveForSession {
		t.Error("the loop card offers a session grant")
	}
	if req.ToolID != 0 {
		t.Errorf("ToolID = %d, want 0: the loop card links to no tool card", req.ToolID)
	}

	a.Resolve(req.ID, ApprovalOutcomeOnce)
	if ans := awaitLoopAnswer(t, got); !ans.ok || ans.err != nil {
		t.Errorf("answer after approve = %+v, want true, nil", ans)
	}
	if n := pendingApprovals(a); n != 0 {
		t.Errorf("%d approvals still registered after the answer", n)
	}
}

// TestApproveLoopRejectReturnsFalse resolves the card with the answer [n]
// gives. ApproveLoop returns false and no error, so the agent ends the turn
// with ErrLoopRejected and does not treat it as cancellation.
func TestApproveLoopRejectReturnsFalse(t *testing.T) {
	c := newCollector(1000)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	got := startApproveLoop(a, context.Background(), 3)
	req := awaitLoopRequest(t, c)
	a.Resolve(req.ID, ApprovalOutcomeDeny)
	if ans := awaitLoopAnswer(t, got); ans.ok || ans.err != nil {
		t.Errorf("answer after reject = %+v, want false, nil", ans)
	}
}

// TestApproveLoopSessionAnswerApprovesOnceWithoutGrant resolves a loop card
// with ApprovalOutcomeSession, which no key on the card gives. Resolve's grant
// attempt fails, since the loop approval carries policy.OperationUnspecified,
// so it sends the TUI a "Session grant denied" notice and then the card's
// resolution as approved once. ApproveLoop returns true and no error, so the
// call runs as the card says, and the policy holds no grant afterwards. The
// control is the same Resolve on a command approval from Request, which does
// grant.
func TestApproveLoopSessionAnswerApprovesOnceWithoutGrant(t *testing.T) {
	c := newCollector(1000)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	// Control: a command approval resolved for the session records a grant.
	ctl := make(chan ApprovalOutcome, 1)
	go func() {
		out, _ := a.Request(context.Background(), ApprovalRequest{
			Operation: policy.OperationCommand, Description: "ctl", Argv: []string{"go", "test"},
		})
		ctl <- out
	}()
	creq := awaitLoopRequest(t, c)
	a.Resolve(creq.ID, ApprovalOutcomeSession)
	<-ctl
	if len(a.pol.Grants()) == 0 {
		t.Fatal("control: a session answer on a command approval recorded no grant")
	}
	a.pol.ClearGrants()

	// Loop card: a fresh collector view is not needed; take the second request.
	got := startApproveLoop(a, context.Background(), 3)
	var req tui.ApprovalRequestedMsg
	deadline := time.Now().Add(3 * time.Second)
	for req.Kind != tui.ApprovalKindLoop && time.Now().Before(deadline) {
		for _, m := range c.snapshot() {
			if r, ok := m.(tui.ApprovalRequestedMsg); ok && r.Kind == tui.ApprovalKindLoop {
				req = r
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if req.Kind != tui.ApprovalKindLoop {
		t.Fatal("no loop card arrived")
	}
	a.Resolve(req.ID, ApprovalOutcomeSession)
	if ans := awaitLoopAnswer(t, got); !ans.ok || ans.err != nil {
		t.Errorf("answer after a session outcome = %+v, want true, nil", ans)
	}
	if g := a.pol.Grants(); len(g) != 0 {
		t.Errorf("grants after a loop card: %v, want none", g)
	}

	// The messages Resolve sent the TUI for this card, in order: everything
	// after the loop card's request that is a notice or this card's resolution.
	var after []any
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		after = after[:0]
		seen := false
		for _, m := range c.snapshot() {
			if r, ok := m.(tui.ApprovalRequestedMsg); ok && r.ID == req.ID {
				seen = true
				continue
			}
			if !seen {
				continue
			}
			switch v := m.(type) {
			case tui.NoticeMsg:
				after = append(after, v)
			case tui.ApprovalResolvedMsg:
				if v.ID == req.ID {
					after = append(after, v)
				}
			}
		}
		if n := len(after); n > 0 {
			if _, ok := after[n-1].(tui.ApprovalResolvedMsg); ok {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	want := []any{
		tui.NoticeMsg{Text: "Session grant denied: " + policy.ErrOperationUnspecified.Error()},
		tui.ApprovalResolvedMsg{ID: req.ID, Outcome: tui.Approved},
	}
	if !reflect.DeepEqual(after, want) {
		t.Errorf("messages to the TUI after the session answer = %#v, want %#v", after, want)
	}
}

// TestApproveLoopReturnsWhenCtxIsDone cancels the turn context while the card
// waits. ApproveLoop returns the context's error, and drops its registration.
func TestApproveLoopReturnsWhenCtxIsDone(t *testing.T) {
	c := newCollector(1000)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx, cancel := context.WithCancel(context.Background())
	got := startApproveLoop(a, ctx, 3)
	awaitLoopRequest(t, c)
	cancel()
	ans := awaitLoopAnswer(t, got)
	if ans.ok || !errors.Is(ans.err, context.Canceled) {
		t.Errorf("answer after cancel = %+v, want false and context.Canceled", ans)
	}
	if n := pendingApprovals(a); n != 0 {
		t.Errorf("%d approvals still registered after cancel", n)
	}
}

// TestApproveLoopReturnsWhenRootIsDone closes the App, which cancels its root
// context, while the card waits. ApproveLoop returns an error, so the agent
// treats the turn as cancelled and not as rejected.
func TestApproveLoopReturnsWhenRootIsDone(t *testing.T) {
	c := newCollector(1000)
	a := testApp(t, "repo-small", c)

	got := startApproveLoop(a, context.Background(), 3)
	awaitLoopRequest(t, c)
	a.Close()
	ans := awaitLoopAnswer(t, got)
	if ans.ok || !errors.Is(ans.err, context.Canceled) {
		t.Errorf("answer after root cancel = %+v, want false and context.Canceled", ans)
	}
}

// TestApproveLoopCancelledAnswerIsAnError resolves the card with
// ApprovalOutcomeCancelled, as the TUI does when the turn is cancelled from the
// keyboard, while ctx and the root are still live. ApproveLoop returns
// context.Canceled and not (false, nil), which would read as a rejection.
func TestApproveLoopCancelledAnswerIsAnError(t *testing.T) {
	c := newCollector(1000)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	got := startApproveLoop(a, context.Background(), 3)
	req := awaitLoopRequest(t, c)
	a.Resolve(req.ID, ApprovalOutcomeCancelled)
	ans := awaitLoopAnswer(t, got)
	if ans.ok || !errors.Is(ans.err, context.Canceled) {
		t.Errorf("answer = %+v, want false and context.Canceled", ans)
	}
}

// resolveLoopCards resolves each loop card that arrives in c with outcome, from
// its own goroutine, until stop is closed. Other approvals are left alone.
func resolveLoopCards(a *App, c *collector, outcome ApprovalOutcome, stop <-chan struct{}) {
	seen := map[int64]bool{}
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
			for _, m := range c.snapshot() {
				if req, ok := m.(tui.ApprovalRequestedMsg); ok && req.Kind == tui.ApprovalKindLoop && !seen[req.ID] {
					seen[req.ID] = true
					a.Resolve(req.ID, outcome)
				}
			}
		}
	}()
}

// repeatingAgent returns an agent whose model asks for the same fake_tool call,
// with the same input, in every round.
func repeatingAgent() *agent.Agent {
	return &agent.Agent{
		Model: &fakeModel{
			stream: func(_ context.Context, onEvent func(agent.Event)) (agent.Message, error) {
				call := &agent.ToolCall{ID: "call", Name: "fake_tool", Input: json.RawMessage(`{"n":1}`)}
				onEvent(agent.Event{Type: agent.EventToolCallStart, ToolCall: call})
				onEvent(agent.Event{Type: agent.EventToolCallEnd, ToolCall: call})
				onEvent(agent.Event{Type: agent.EventMessageDone})
				return agent.Message{
					Role:    agent.RoleAssistant,
					Content: []agent.Block{{Kind: agent.BlockToolCall, ToolCall: call}},
				}, nil
			},
		},
	}
}

// TestRunTurnMapsLoopRejectionToNoticeAndCancelled drives RunTurn, the real
// entry point, with a model that repeats one call, and rejects the loop card
// when it arrives. The turn ends with a notice card of exactly the fixed text
// and a TurnCancelledMsg, and with no TurnErrorMsg and no TurnCompleteMsg.
func TestRunTurnMapsLoopRejectionToNoticeAndCancelled(t *testing.T) {
	c := newCollector(1000)
	a := testApp(t, "repo-small", c)
	defer a.Close()
	a.reg.Register(fakeTool{})

	stop := make(chan struct{})
	defer close(stop)
	resolveLoopCards(a, c, ApprovalOutcomeDeny, stop)

	a.RunTurn(repeatingAgent(), &agent.Conversation{}, "hi", compactionParams{})
	deadline := time.Now().Add(5 * time.Second)
	var msgs []any
	for time.Now().Before(deadline) {
		msgs = c.snapshot()
		if findMsgType[tui.TurnCancelledMsg](msgs) || findMsgType[tui.TurnErrorMsg](msgs) || findMsgType[tui.TurnCompleteMsg](msgs) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	if !findMsgType[tui.TurnCancelledMsg](msgs) {
		t.Fatalf("want TurnCancelledMsg, got %#v", msgs)
	}
	if findMsgType[tui.TurnErrorMsg](msgs) {
		t.Error("a rejected loop produced a TurnErrorMsg")
	}
	if findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Error("a rejected loop produced a TurnCompleteMsg")
	}
	notice := findMsg[tui.NoticeMsg](msgs)
	if notice == nil {
		t.Fatalf("want NoticeMsg, got %#v", msgs)
	}
	if want := "turn stopped — a repeated tool call was not run"; notice.Text != want {
		t.Errorf("notice = %q, want %q", notice.Text, want)
	}
	// The rejected call is the third identical one: two ran, the third did not.
	completed := 0
	for _, m := range msgs {
		if _, ok := m.(tui.ToolCompletedMsg); ok {
			completed++
		}
	}
	if completed != 2 {
		t.Errorf("%d tool calls completed before the rejection, want 2", completed)
	}
}

// TestSubmitRecordsLoopRejectionAsCancelled drives Submit with a fake provider
// that repeats one call, rejects the loop card, and reads the session log
// back: the turn.completed event carries status "cancelled".
func TestSubmitRecordsLoopRejectionAsCancelled(t *testing.T) {
	tmp := t.TempDir()
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "repo-small"))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(tmp, "sessions")
	a := New(ws, cfg, telemetry.Disabled())
	a.reg.Register(fakeTool{})

	calls := 0
	a.providerBuilder = func(_ string, _ config.EndpointConfig, _, _, _ string, _ *telemetry.Logger) (provider.Provider, error) {
		return &recordingProvider{stream: func(_ context.Context, onEvent func(provider.StreamEvent)) {
			calls++
			call := &provider.ToolCall{ID: "call-" + string(rune('a'+calls)), Name: "fake_tool", Input: json.RawMessage(`{"n":1}`)}
			onEvent(provider.StreamEvent{Type: provider.EventToolCallStart, ToolCall: call})
			onEvent(provider.StreamEvent{Type: provider.EventToolCallEnd, ToolCall: call})
			onEvent(provider.StreamEvent{Type: provider.EventMessageDone, StopReason: provider.StopToolUse})
		}}, nil
	}

	done := make(chan struct{})
	once := make(chan struct{}, 1)
	a.sendFn = func(msg any) {
		switch m := msg.(type) {
		case tui.ApprovalRequestedMsg:
			go a.Resolve(m.ID, ApprovalOutcomeDeny)
		case tui.TurnCancelledMsg, tui.TurnCompleteMsg, tui.TurnErrorMsg:
			select {
			case once <- struct{}{}:
				close(done)
			default:
			}
		}
	}

	a.Submit("go", func(key string) string {
		if key == "OPENCODE_API_KEY" {
			return "fake-key"
		}
		return ""
	})
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the turn to end")
	}
	a.Close()

	matches, err := filepath.Glob(filepath.Join(tmp, "sessions", "*", "*.jsonl"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("session files = %v, err = %v", matches, err)
	}
	lines, err := readSessionLines(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	last := lines[len(lines)-1]
	assertTurnCompleted(t, last, "cancelled")
}
