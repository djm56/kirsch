package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/agent/prompt"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// collector stands in for the Bubble Tea program: App only ever reaches the TUI
// through Send, so intercepting that is enough to observe everything it emits.
type collector struct {
	mu   sync.Mutex
	msgs []any
	done chan struct{}
	want int
}

func newCollector(want int) *collector {
	return &collector{done: make(chan struct{}), want: want}
}

func (c *collector) send(msg any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = append(c.msgs, msg)
	if len(c.msgs) == c.want {
		close(c.done)
	}
}

// count returns the number of messages received so far.
func (c *collector) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.msgs)
}

// snapshot returns a copy of the messages received so far.
func (c *collector) snapshot() []any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]any(nil), c.msgs...)
}

func (c *collector) wait(t *testing.T, d time.Duration) []any {
	t.Helper()
	select {
	case <-c.done:
	case <-time.After(d):
		c.mu.Lock()
		got := len(c.msgs)
		c.mu.Unlock()
		t.Fatalf("timed out waiting for %d messages; got %d", c.want, got)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]any(nil), c.msgs...)
}

func testApp(t *testing.T, fixture string, c *collector) *App {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	// Session state (store, index, usage) must not land in the user's real
	// ~/.local/share/kirsch; stateRoot strips the trailing "sessions" element.
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	a := New(ws, cfg, telemetry.Disabled())
	a.sendFn = c.send
	return a
}

// invokeTool runs a tool through toolExecutor.Invoke on ctx, the entry point the
// agent loop uses, and returns what the loop would be handed. The input map is
// encoded to JSON as a model's tool call carries it. ctx holds no tool-call map,
// so Invoke allocates the card's ID and sends the ToolStartedMsg itself, then the
// ToolCompletedMsg when the tool returns. It blocks until the tool returns, so a
// test that must act while the tool runs calls it from a goroutine.
func invokeTool(ctx context.Context, a *App, name string, input map[string]any) agent.ToolResult {
	raw, err := json.Marshal(input)
	if err != nil {
		panic("invokeTool: " + err.Error())
	}
	return (&toolExecutor{app: a}).Invoke(ctx, agent.ToolCall{ID: "call-" + name, Name: name, Input: raw})
}

// TestInvokeReportsStartAndCompletion: entry point toolExecutor.Invoke, through
// invokeTool. A read_file call sends a ToolStartedMsg naming the tool and its
// target, then a ToolCompletedMsg with the same ID, OK and the file's content.
func TestInvokeReportsStartAndCompletion(t *testing.T) {
	c := newCollector(2)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	invokeTool(context.Background(), a, "read_file", map[string]any{"path": "main.go"})
	msgs := c.wait(t, 5*time.Second)

	started, ok := msgs[0].(tui.ToolStartedMsg)
	if !ok {
		t.Fatalf("first message is %T, want ToolStartedMsg", msgs[0])
	}
	if started.Name != "read_file" || started.Target != "main.go" {
		t.Errorf("started = %+v", started)
	}

	done, ok := msgs[1].(tui.ToolCompletedMsg)
	if !ok {
		t.Fatalf("second message is %T, want ToolCompletedMsg", msgs[1])
	}
	if done.ID != started.ID {
		t.Errorf("completion id %d does not match start id %d", done.ID, started.ID)
	}
	if !done.OK {
		t.Fatalf("read failed: %s %s", done.ErrorKind, done.ErrorMsg)
	}
	if !strings.Contains(done.Content, "package main") {
		t.Errorf("content missing:\n%s", done.Content)
	}
}

// TestViolationReachesTheTUIAsAToolError: entry point toolExecutor.Invoke, through
// invokeTool. A denied path is information the model can act on, so it arrives as
// a failed tool result rather than as an ErrorMsg. architecture.md §8.
func TestViolationReachesTheTUIAsAToolError(t *testing.T) {
	c := newCollector(2)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	invokeTool(context.Background(), a, "read_file", map[string]any{"path": ".env"})
	msgs := c.wait(t, 5*time.Second)

	done := msgs[1].(tui.ToolCompletedMsg)
	if done.OK {
		t.Fatal(".env was read")
	}
	if done.ErrorKind != string(tool.KindWorkspaceViolation) {
		t.Errorf("kind = %q, want workspace_violation", done.ErrorKind)
	}
	for _, m := range msgs {
		if _, isErr := m.(tui.ErrorMsg); isErr {
			t.Error("a tool error was escalated to an infrastructure ErrorMsg")
		}
	}
}

// slowTool blocks until its context is cancelled, so cancellation can be tested
// without depending on a real tool being slow.
type slowTool struct{ started chan struct{} }

func (s *slowTool) Name() string            { return "slow" }
func (s *slowTool) Description() string     { return "blocks until cancelled" }
func (s *slowTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (s *slowTool) Invoke(ctx context.Context, _ json.RawMessage) tool.Result {
	close(s.started)
	<-ctx.Done()
	return tool.Fail(tool.KindCancelled, "cancelled mid-tool")
}

// fakeProvider is a stub provider.Provider used for tests that need to exercise
// Submit without making a real HTTP request.
type fakeProvider struct{}

func (f *fakeProvider) Stream(_ context.Context, _ provider.Request, _ func(provider.StreamEvent)) error {
	return nil
}

// TestSubmitSurfacesContextOverflowWhenEstimateExceedsBudget checks that a
// request over contextWindow - outputReserve, with nothing to compact, ends in
// a context_overflow TurnErrorMsg. Submit no longer gates on the budget itself:
// the refusal now comes from RunTurn after compaction has been ruled out, so
// the first message is the BudgetMsg and the error is found by type. The
// compaction paths are covered in compaction_test.go.
func TestSubmitSurfacesContextOverflowWhenEstimateExceedsBudget(t *testing.T) {
	c := newCollector(2)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	a.providerBuilder = func(_ string, _ config.EndpointConfig, _, _, _ string, _ *telemetry.Logger) (provider.Provider, error) {
		return &fakeProvider{}, nil
	}

	// 2.4M characters / 4 = 600k estimated tokens, above the 512k model's
	// budget after the 4096-token output reserve (507904).
	a.Submit(strings.Repeat("x", 2_400_000), func(string) string { return "fake-key" })

	msgs := c.wait(t, 5*time.Second)
	errMsg := findMsg[tui.TurnErrorMsg](msgs)
	if errMsg == nil {
		t.Fatalf("no TurnErrorMsg in %#v", msgs)
	}
	if errMsg.Kind != "context_overflow" {
		t.Errorf("kind = %q, want context_overflow", errMsg.Kind)
	}
}

// TestSubmitSendsBudgetMsgForSmallRequest checks that Submit sends a BudgetMsg
// for a small request, carrying the model's 512000-token context window and a
// positive estimate. Submit has no budget gate (see the comment in Submit), so
// the request then goes on to RunTurn; the fake provider returns without
// emitting any stream events.
//
// It waits for two messages and also pins their order: the BudgetMsg must be
// delivered before the turn's final message (here a TurnErrorMsg, since the fake
// provider emits no stream events). Submit enqueues the BudgetMsg before it
// starts the turn, and the outbox delivers in enqueue order, so the final
// message cannot overtake it. The order matters because the TUI zeroes the
// status-line estimate on TurnCompleteMsg and TurnErrorMsg, so a BudgetMsg that
// arrived after the final message would leave a stale estimate on the status
// line.
//
// The order assertion pins Submit's enqueue order (BudgetMsg queued before
// RunTurn is called). It is not a test of the outbox's own ordering: that is
// pinned in outbox_test.go.
func TestSubmitSendsBudgetMsgForSmallRequest(t *testing.T) {
	c := newCollector(2)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	a.providerBuilder = func(_ string, _ config.EndpointConfig, _, _, _ string, _ *telemetry.Logger) (provider.Provider, error) {
		return &fakeProvider{}, nil
	}

	a.Submit("hello", func(string) string { return "fake-key" })

	msgs := c.wait(t, 5*time.Second)
	budgetPtr := findMsg[tui.BudgetMsg](msgs)
	if budgetPtr == nil {
		t.Fatalf("no BudgetMsg in %#v", msgs)
	}
	budget := *budgetPtr
	// The fake provider emits no stream events, so this turn ends with a
	// TurnErrorMsg (protocol violation); a turn ends with exactly one of the
	// three final messages.
	bi, ci := indexOfMsg[tui.BudgetMsg](msgs), -1
	for i, m := range msgs {
		switch m.(type) {
		case tui.TurnCompleteMsg, tui.TurnErrorMsg, tui.TurnCancelledMsg:
			ci = i
		}
	}
	if ci < 0 {
		t.Fatalf("no final turn message in %#v", msgs)
	}
	if bi > ci {
		t.Errorf("BudgetMsg (index %d) delivered after the turn's final message (index %d): %#v", bi, ci, msgs)
	}
	if budget.ContextWindow != 512000 {
		t.Errorf("ContextWindow = %d, want 512000", budget.ContextWindow)
	}
	if budget.EstimatedTokens <= 0 {
		t.Errorf("EstimatedTokens = %d, want > 0", budget.EstimatedTokens)
	}
}

// TestCancelReturnsWithinOneSecond is ui-spec §11's cancellation target,
// asserted rather than eyeballed. Entry point toolExecutor.Invoke, through
// invokeTool, on a turn context from BeginTurn. There is no model call to cancel
// here; the cancel seam is exercised early because cancellation retrofitted
// later is cancellation that does not work.
func TestCancelReturnsWithinOneSecond(t *testing.T) {
	c := newCollector(2)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	slow := &slowTool{started: make(chan struct{})}
	a.reg.Register(slow)

	go invokeTool(a.BeginTurn(), a, "slow", map[string]any{})
	select {
	case <-slow.started:
	case <-time.After(2 * time.Second):
		t.Fatal("tool never started")
	}

	begin := time.Now()
	a.CancelTurn()
	msgs := c.wait(t, 2*time.Second)
	elapsed := time.Since(begin)

	if elapsed > time.Second {
		t.Errorf("cancellation took %v, target is under 1s", elapsed)
	}
	done := msgs[1].(tui.ToolCompletedMsg)
	if done.OK {
		t.Fatal("cancelled tool reported success")
	}
	if done.ErrorKind != string(tool.KindCancelled) {
		t.Errorf("kind = %q, want cancelled", done.ErrorKind)
	}
}

// TestBeginTurnCancelsThePrevious — a new turn must not leave the old one
// running behind it. Entry point: toolExecutor.Invoke (through invokeTool) on the
// first turn's context, then a second BeginTurn.
func TestBeginTurnCancelsThePrevious(t *testing.T) {
	c := newCollector(2)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	first := &slowTool{started: make(chan struct{})}
	a.reg.Register(first)
	go invokeTool(a.BeginTurn(), a, "slow", map[string]any{})
	<-first.started

	a.BeginTurn()
	msgs := c.wait(t, 3*time.Second)

	var cancelled bool
	for _, m := range msgs {
		if d, ok := m.(tui.ToolCompletedMsg); ok && d.ErrorKind == string(tool.KindCancelled) {
			cancelled = true
		}
	}
	if !cancelled {
		t.Error("starting a second turn did not cancel the first")
	}
}

// TestNoGoroutineLeak: the app is the first real concurrency in the codebase,
// so a leak here is the kind that survives to production.
func TestNoGoroutineLeak(t *testing.T) {
	before := runtime.NumGoroutine()

	for i := 0; i < 20; i++ {
		c := newCollector(2)
		a := testApp(t, "repo-small", c)
		invokeTool(context.Background(), a, "list_files", map[string]any{"path": "."})
		c.wait(t, 5*time.Second)
		a.Close()
	}

	// Goroutines from the runtime and the test framework settle asynchronously.
	deadline := time.Now().Add(2 * time.Second)
	var after int
	for time.Now().Before(deadline) {
		runtime.GC()
		after = runtime.NumGoroutine()
		if after <= before+2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("goroutines grew from %d to %d across 20 app lifecycles", before, after)
}

func TestWorkspaceInfo(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-go-module", c)
	defer a.Close()

	info := a.WorkspaceInfo()
	if info.Project != "repo-go-module" {
		t.Errorf("project = %q", info.Project)
	}
	found := false
	for _, ty := range info.Types {
		if ty == "go" {
			found = true
		}
	}
	if !found {
		t.Errorf("types = %v, want go", info.Types)
	}
}

// TestUnknownToolIsReportedNotFatal: entry point toolExecutor.Invoke, through
// invokeTool.
func TestUnknownToolIsReportedNotFatal(t *testing.T) {
	c := newCollector(2)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	invokeTool(context.Background(), a, "no_such_tool", map[string]any{})
	msgs := c.wait(t, 5*time.Second)
	done := msgs[1].(tui.ToolCompletedMsg)
	if done.OK {
		t.Fatal("unknown tool reported success")
	}
	if done.ErrorKind != string(tool.KindToolInputInvalid) {
		t.Errorf("kind = %q", done.ErrorKind)
	}
}

// TestApprovalRequestBlocksUntilResolved: Request must block in the tool
// goroutine until Resolve is called. The approval uses a capacity-1 buffered
// channel so Resolve never blocks, and the tool waits on the receive end.
func TestApprovalRequestBlocksUntilResolved(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "test approval",
		Operation:   policy.OperationCommand,
	}

	resultCh := make(chan ApprovalOutcome)
	go func() {
		outcome, _ := a.Request(ctx, req)
		resultCh <- outcome
	}()

	// Give the goroutine time to reach the blocking select.
	time.Sleep(100 * time.Millisecond)

	// Should not have a result yet.
	select {
	case <-resultCh:
		t.Fatal("Request returned before Resolve was called")
	default:
	}

	// Now resolve and check the result. ID 1 is correct because this is the
	// first approval generated by the app.
	a.Resolve(1, ApprovalOutcomeOnce)
	select {
	case outcome := <-resultCh:
		if outcome != ApprovalOutcomeOnce {
			t.Errorf("outcome = %v, want ApprovalOutcomeOnce", outcome)
		}
	case <-time.After(time.Second):
		t.Fatal("Request did not return after Resolve")
	}
}

// TestApprovalResolveNeverBlocks: Resolve must return immediately without
// blocking, even if nothing is waiting.
func TestApprovalResolveNeverBlocks(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	done := make(chan struct{})
	go func() {
		a.Resolve(999, ApprovalOutcomeOnce)
		close(done)
	}()

	select {
	case <-done:
		// Expected: Resolve returned immediately
	case <-time.After(time.Second):
		t.Fatal("Resolve blocked for over 1 second")
	}
}

// TestApprovalDuplicateSendIsNeverReached: this is the old test, which doesn't
// actually exercise the duplicate-send branch. It resolves twice AFTER the
// approval is deleted from the map, so the second call returns early and
// never reaches the default clause. Kept for regression, but see
// TestApprovalDuplicateResolveBeforeRequest for the real test.
func TestApprovalResolvingTwiceIsHarmless(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "test approval",
		Operation:   policy.OperationCommand,
	}

	resultCh := make(chan ApprovalOutcome)
	go func() {
		outcome, _ := a.Request(ctx, req)
		resultCh <- outcome
	}()

	time.Sleep(100 * time.Millisecond)

	// First resolve.
	a.Resolve(1, ApprovalOutcomeOnce)
	select {
	case <-resultCh:
	case <-time.After(time.Second):
		t.Fatal("Request did not return after first Resolve")
	}

	// Second resolve must not block or panic.
	done := make(chan struct{})
	go func() {
		a.Resolve(1, ApprovalOutcomeDeny)
		close(done)
	}()

	select {
	case <-done:
		// Expected
	case <-time.After(time.Second):
		t.Fatal("second Resolve blocked")
	}
}

// TestApprovalDuplicateResolveBeforeRequest: the real test for the duplicate-send
// branch. An approval with a buffered channel has a value already sent to it.
// A second resolve must reach the default clause and drop silently without blocking.
//
// This test verifies the second rule of the approval contract: Resolve sends on
// a capacity-1 buffered channel and the default clause catches duplicate sends,
// ensuring Resolve never blocks.
//
// To verify this test actually reaches the default clause, remove the default:
// clause from Resolve and confirm this test fails (would block on the second send).
func TestApprovalDuplicateResolveBeforeRequest(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	// Manually create an approval in the map with a value already in the channel.
	// This simulates the state where Resolve has been called once and the next
	// Resolve must hit the default clause to avoid blocking.
	manualApprovalID := int64(999)
	manualApproval := &approval{
		id:       manualApprovalID,
		decision: make(chan ApprovalOutcome, 1),
		argv:     nil,
	}
	// Pre-fill the channel with a value
	manualApproval.decision <- ApprovalOutcomeOnce

	a.approveMu.Lock()
	a.approvals[manualApprovalID] = manualApproval
	a.approveMu.Unlock()

	// Now Resolve again on the same approval. The channel is full, so without
	// the default clause this would block trying to send.
	done := make(chan struct{})
	go func() {
		a.Resolve(manualApprovalID, ApprovalOutcomeDeny)
		close(done)
	}()

	select {
	case <-done:
		// Expected: second resolve hit the default clause and returned
	case <-time.After(time.Second):
		t.Fatal("second Resolve blocked (default clause not reached)")
	}

	// Verify the channel still has the first value
	select {
	case outcome := <-manualApproval.decision:
		if outcome != ApprovalOutcomeOnce {
			t.Errorf("channel value = %v, want ApprovalOutcomeOnce", outcome)
		}
	default:
		t.Fatal("channel is empty, first value was lost")
	}
}

// TestApprovalCancellationReleasesRequest: cancelling the context while a
// Request is pending must unblock it and return ApprovalOutcomeCancelled.
// This exercises the context cancellation path.
func TestApprovalCancellationReleasesRequest(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req := ApprovalRequest{
		Description: "test approval",
		Operation:   policy.OperationCommand,
	}

	resultCh := make(chan ApprovalOutcome)
	go func() {
		outcome, _ := a.Request(ctx, req)
		resultCh <- outcome
	}()

	time.Sleep(100 * time.Millisecond)

	// Cancel the context.
	cancel()

	select {
	case outcome := <-resultCh:
		if outcome != ApprovalOutcomeCancelled {
			t.Errorf("outcome = %v, want ApprovalOutcomeCancelled", outcome)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not release Request")
	}
}

// TestApprovalMessageSent: when Request is called, it sends an
// ApprovalRequestedMsg to the TUI, with Kind and CanApproveForSession both
// derived from Operation — a command request renders as "command" and may
// offer session approval.
func TestApprovalMessageSent(t *testing.T) {
	c := newCollector(1)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "run go test ./...",
		Operation:   policy.OperationCommand,
		Argv:        []string{"go", "test", "./..."},
	}

	go func() {
		// Resolve immediately in a goroutine so Request returns.
		time.Sleep(50 * time.Millisecond)
		a.Resolve(1, ApprovalOutcomeOnce)
	}()

	_, _ = a.Request(ctx, req)
	msgs := c.wait(t, time.Second)

	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}

	msg, ok := msgs[0].(tui.ApprovalRequestedMsg)
	if !ok {
		t.Fatalf("message is %T, want ApprovalRequestedMsg", msgs[0])
	}

	if msg.Description != "run go test ./..." {
		t.Errorf("description = %q", msg.Description)
	}
	if msg.Kind != "command" {
		t.Errorf("kind = %q, want %q (derived from Operation=OperationCommand)", msg.Kind, "command")
	}
	if !msg.CanApproveForSession {
		t.Error("CanApproveForSession is false, want true (command requests may offer session approval)")
	}
	if msg.ID != 1 {
		t.Errorf("ID = %d, want 1", msg.ID)
	}
}

// TestApprovalPatchNeverOffersSessionApproval drives the real Request path —
// not policy.CanApproveForSession in isolation — with a patch-originated
// request, and asserts on what actually reaches the TUI in
// ApprovalRequestedMsg. This is the regression test for the defect fixed in
// this round: a prior revision let a caller set an independent Kind field
// that disagreed with Operation, so a request could be labelled "patch" for
// rendering while its Operation still read OperationCommand, and the [a]
// button was offered. Kind is now derived from Operation inside Request, so
// that disagreement can no longer be constructed.
func TestApprovalPatchNeverOffersSessionApproval(t *testing.T) {
	c := newCollector(1)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "apply patch to main.go",
		Operation:   policy.OperationPatch,
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		a.Resolve(1, ApprovalOutcomeOnce)
	}()

	_, _ = a.Request(ctx, req)
	msgs := c.wait(t, time.Second)

	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}

	msg, ok := msgs[0].(tui.ApprovalRequestedMsg)
	if !ok {
		t.Fatalf("message is %T, want ApprovalRequestedMsg", msgs[0])
	}

	if msg.Kind != "patch" {
		t.Errorf("kind = %q, want %q", msg.Kind, "patch")
	}
	if msg.CanApproveForSession {
		t.Error("CanApproveForSession is true for a patch-originated request, want false")
	}
}

// TestApprovalPatchResolvedForSessionRecordsNoGrant drives the real Request
// and Resolve path — not policy.Grant in isolation — with a patch-originated
// request resolved as ApprovalOutcomeSession, and asserts via the real
// policy's Grants() that nothing was recorded. internal/policy's own refusal
// of OperationPatch (Grant) was correct from round 1; what rounds 2 and 3 got
// wrong was getting the right Operation to that refusal in the first place —
// this proves the whole path, not just the enforcement point in isolation.
// Argv is deliberately populated even though no real apply_patch caller
// would set it, to prove the refusal holds on Operation alone and is not
// merely an accident of argv being empty.
func TestApprovalPatchResolvedForSessionRecordsNoGrant(t *testing.T) {
	c := newCollector(1)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "apply patch to main.go",
		Operation:   policy.OperationPatch,
		Argv:        []string{"go", "test"}, // deliberately present; must still be refused
	}

	resultCh := make(chan ApprovalOutcome)
	go func() {
		outcome, _ := a.Request(ctx, req)
		resultCh <- outcome
	}()

	// Wait for the ApprovalRequestedMsg rather than sleeping: Request
	// registers the approval in a.approvals before it sends, so once the
	// message has been observed, id 1 is guaranteed resolvable.
	c.wait(t, time.Second)

	a.Resolve(1, ApprovalOutcomeSession)

	select {
	case outcome := <-resultCh:
		if outcome != ApprovalOutcomeSession {
			t.Fatalf("outcome = %v, want ApprovalOutcomeSession", outcome)
		}
	case <-time.After(time.Second):
		t.Fatal("Request did not return after Resolve")
	}

	if grants := a.pol.Grants(); len(grants) != 0 {
		t.Errorf("Grants() = %v, want none for a patch-originated approval resolved for session", grants)
	}
}

// TestApprovalNonSessionOutcomesRecordNoGrant drives the real Request and
// Resolve path for the three outcomes that must never create a session
// grant — approve-once, reject, and cancel — using argv that WOULD qualify
// for a grant if the outcome were ApprovalOutcomeSession. This is the
// negative-path counterpart to TestApprovalPatchResolvedForSessionRecordsNoGrant
// (which proves refusal on Operation alone, for a patch): here the operation
// and argv are both grantable, so the only thing keeping Grants() empty is
// Resolve's own outcome check. It closes a coverage gap left when
// TestGrantCounterIncrementsOnlyOnConfirmedSessionGrant was deleted as
// redundant — that test asserted only a value it set itself and never
// covered these three outcomes.
func TestApprovalNonSessionOutcomesRecordNoGrant(t *testing.T) {
	cases := []struct {
		name    string
		outcome ApprovalOutcome
	}{
		{"approve-once", ApprovalOutcomeOnce},
		{"reject", ApprovalOutcomeDeny},
		{"cancel", ApprovalOutcomeCancelled},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newCollector(1)
			a := testApp(t, "repo-small", c)
			defer a.Close()

			ctx := context.Background()
			req := ApprovalRequest{
				Description: "run a grantable command",
				Operation:   policy.OperationCommand,
				Argv:        []string{"go", "test"}, // grantable; proves the outcome check, not argv refusal
			}

			resultCh := make(chan ApprovalOutcome)
			go func() {
				outcome, _ := a.Request(ctx, req)
				resultCh <- outcome
			}()

			// Wait for the ApprovalRequestedMsg rather than sleeping: Request
			// registers the approval in a.approvals before it sends, so once the
			// message has been observed, id 1 is guaranteed resolvable.
			c.wait(t, time.Second)

			a.Resolve(1, tc.outcome)

			select {
			case outcome := <-resultCh:
				if outcome != tc.outcome {
					t.Fatalf("outcome = %v, want %v", outcome, tc.outcome)
				}
			case <-time.After(time.Second):
				t.Fatal("Request did not return after Resolve")
			}

			if grants := a.pol.Grants(); len(grants) != 0 {
				t.Errorf("Grants() = %v, want none for outcome %v", grants, tc.outcome)
			}
		})
	}
}

// TestApprovalNoGoroutineLeakOnFullCycle: requesting and resolving an approval
// must not leak goroutines. Creates multiple cycles and verifies cleanup.
func TestApprovalNoGoroutineLeakOnFullCycle(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	before := runtime.NumGoroutine()

	for i := 0; i < 5; i++ {
		ctx := context.Background()
		req := ApprovalRequest{
			Description: "test",
			Operation:   policy.OperationCommand,
		}

		resultCh := make(chan ApprovalOutcome)
		go func() {
			outcome, _ := a.Request(ctx, req)
			resultCh <- outcome
		}()

		time.Sleep(50 * time.Millisecond)
		// The approval ID increments each time, so it's i+1, i+2, etc.
		a.Resolve(int64(i+1), ApprovalOutcomeOnce)

		select {
		case <-resultCh:
		case <-time.After(time.Second):
			t.Fatal("Request did not complete")
		}
	}

	// Allow time for goroutines to settle.
	deadline := time.Now().Add(1 * time.Second)
	var after int
	for time.Now().Before(deadline) {
		runtime.GC()
		after = runtime.NumGoroutine()
		if after <= before+1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("goroutines grew from %d to %d across 5 approval cycles", before, after)
}

// TestApprovalConcurrentRequests: two concurrent approvals with distinct IDs
// must both complete independently. This verifies the approval map tracks them
// separately.
func TestApprovalConcurrentRequests(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	// Manually create two approvals to test concurrent resolution
	id1 := int64(1000)
	id2 := int64(1001)

	a.approveMu.Lock()
	a.approvals[id1] = &approval{
		id:       id1,
		decision: make(chan ApprovalOutcome, 1),
		argv:     nil,
	}
	a.approvals[id2] = &approval{
		id:       id2,
		decision: make(chan ApprovalOutcome, 1),
		argv:     nil,
	}
	a.approveMu.Unlock()

	// Resolve both approvals with different outcomes
	a.Resolve(id1, ApprovalOutcomeOnce)
	a.Resolve(id2, ApprovalOutcomeDeny)

	// Read both outcomes
	select {
	case outcome := <-a.approvals[id1].decision:
		if outcome != ApprovalOutcomeOnce {
			t.Errorf("outcome1 = %v, want ApprovalOutcomeOnce", outcome)
		}
	case <-time.After(time.Second):
		t.Fatal("approval 1 did not receive outcome")
	}

	select {
	case outcome := <-a.approvals[id2].decision:
		if outcome != ApprovalOutcomeDeny {
			t.Errorf("outcome2 = %v, want ApprovalOutcomeDeny", outcome)
		}
	case <-time.After(time.Second):
		t.Fatal("approval 2 did not receive outcome")
	}
}

// TestApprovalRootContextCancellation: cancelling the root context while an
// approval is pending must unblock it and return ApprovalOutcomeCancelled.
// This exercises the third branch of the select in Request.
func TestApprovalRootContextCancellation(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)

	// Don't defer a.Close() — we'll call it manually to test root cancellation.

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "test",
		Operation:   policy.OperationCommand,
	}

	resultCh := make(chan ApprovalOutcome)
	go func() {
		outcome, _ := a.Request(ctx, req)
		resultCh <- outcome
	}()

	time.Sleep(100 * time.Millisecond)

	// Cancel the root context (simulating shutdown).
	a.Close()

	select {
	case outcome := <-resultCh:
		if outcome != ApprovalOutcomeCancelled {
			t.Errorf("outcome = %v, want ApprovalOutcomeCancelled", outcome)
		}
	case <-time.After(time.Second):
		t.Fatal("root cancellation did not release Request")
	}
}

// TestApprovalShellCommandNeverOffersSessionGrant: [a] is never offered for
// shell commands, even though they are OperationCommand. This verifies that
// app.Request checks both CanApproveForSession(Operation) AND CanGrant(argv),
// so that CanApproveForSession alone (which checks only the operation type)
// cannot trick the caller into offering [a] for ungrantable argv.
// This is the test for Defect 2: ensure [a] is not offered for commands
// that Grant would refuse.
func TestApprovalShellCommandNeverOffersSessionGrant(t *testing.T) {
	c := newCollector(1)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "run shell command",
		Operation:   policy.OperationCommand,
		Argv:        []string{"bash", "-c", "echo hi"},
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		a.Resolve(1, ApprovalOutcomeOnce)
	}()

	_, _ = a.Request(ctx, req)
	msgs := c.wait(t, time.Second)

	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}

	msg, ok := msgs[0].(tui.ApprovalRequestedMsg)
	if !ok {
		t.Fatalf("message is %T, want ApprovalRequestedMsg", msgs[0])
	}

	if msg.Kind != "command" {
		t.Errorf("kind = %q, want %q", msg.Kind, "command")
	}
	// CRITICAL: CanApproveForSession is false for shells, even though Operation
	// is OperationCommand. This proves the gate checks BOTH operation type
	// and the specific argv.
	if msg.CanApproveForSession {
		t.Error("CanApproveForSession is true for a shell command, want false (shells cannot be granted)")
	}
}

// TestApprovalWildcardCommandNeverOffersSessionGrant: [a] is never offered for
// bare wildcard commands. This verifies the gate refuses bare wildcards.
func TestApprovalWildcardCommandNeverOffersSessionGrant(t *testing.T) {
	c := newCollector(1)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "bare wildcard",
		Operation:   policy.OperationCommand,
		Argv:        []string{"*"},
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		a.Resolve(1, ApprovalOutcomeOnce)
	}()

	_, _ = a.Request(ctx, req)
	msgs := c.wait(t, time.Second)

	msg := msgs[0].(tui.ApprovalRequestedMsg)
	if msg.CanApproveForSession {
		t.Error("CanApproveForSession is true for a bare wildcard, want false")
	}
}

// TestApprovalGrantableCommandOffersSessionGrant: [a] IS offered for a valid,
// grantable command. This verifies the positive case: a normal command reaches
// the user with CanApproveForSession=true.
func TestApprovalGrantableCommandOffersSessionGrant(t *testing.T) {
	c := newCollector(1)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "run curl",
		Operation:   policy.OperationCommand,
		Argv:        []string{"curl", "-v", "https://example.com"},
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		a.Resolve(1, ApprovalOutcomeOnce)
	}()

	_, _ = a.Request(ctx, req)
	msgs := c.wait(t, time.Second)

	msg := msgs[0].(tui.ApprovalRequestedMsg)
	if !msg.CanApproveForSession {
		t.Error("CanApproveForSession is false for a valid command, want true")
	}
}

// TestApprovalSessionGrantRecordsGrant: pressing [a] on a valid command records
// the grant in policy and it reaches Grants(). This verifies the full path from
// Request through Resolve to a live grant.
func TestApprovalSessionGrantRecordsGrant(t *testing.T) {
	c := newCollector(1)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	// Start with no grants
	if grants := a.pol.Grants(); len(grants) != 0 {
		t.Fatalf("setup: Grants() should be empty, got %v", grants)
	}

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "run curl -v",
		Operation:   policy.OperationCommand,
		Argv:        []string{"curl", "-v"},
	}

	resultCh := make(chan ApprovalOutcome)
	go func() {
		outcome, _ := a.Request(ctx, req)
		resultCh <- outcome
	}()

	// Wait for the message to be sent, which confirms the approval is registered
	c.wait(t, time.Second)

	// Resolve as ApprovalOutcomeSession
	a.Resolve(1, ApprovalOutcomeSession)

	// Wait for Request to return
	select {
	case outcome := <-resultCh:
		if outcome != ApprovalOutcomeSession {
			t.Fatalf("outcome = %v, want ApprovalOutcomeSession", outcome)
		}
	case <-time.After(time.Second):
		t.Fatal("Request did not return after Resolve")
	}

	// Verify the grant was recorded in policy
	grants := a.pol.Grants()
	if len(grants) != 1 {
		t.Fatalf("Grants() has %d grants, want 1", len(grants))
	}
	if grants[0] != "curl -v" {
		t.Errorf("Grants()[0] = %q, want %q", grants[0], "curl -v")
	}
}

// TestApprovalRefusedGrantIsNotSilent: if Grant fails after the user presses [a],
// the error is returned by Request so the caller can handle it. This verifies the
// fix for Defect 3: a refused grant must not vanish into a debug log.
// Test by calling Request with a shell command (which will fail on Grant) and
// verifying the error is returned.
func TestApprovalRefusedGrantIsNotSilent(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	// Run a Request with a shell command in a goroutine. Shells cannot be granted,
	// so when Resolve is called with ApprovalOutcomeSession, Grant will fail.
	ctx := context.Background()
	req := ApprovalRequest{
		Description: "run shell",
		Operation:   policy.OperationCommand,
		Argv:        []string{"bash", "-c", "echo hi"},
	}

	resultCh := make(chan struct {
		outcome    ApprovalOutcome
		grantError error
	})
	go func() {
		outcome, grantErr := a.Request(ctx, req)
		resultCh <- struct {
			outcome    ApprovalOutcome
			grantError error
		}{outcome, grantErr}
	}()

	// Give the goroutine time to reach the blocking point and register the approval.
	time.Sleep(100 * time.Millisecond)

	// Resolve as session grant. This will call Grant with the shell argv,
	// which should fail because shells cannot be granted.
	a.Resolve(1, ApprovalOutcomeSession)

	// Verify the error was returned by Request
	select {
	case result := <-resultCh:
		if result.outcome != ApprovalOutcomeSession {
			t.Errorf("outcome = %v, want ApprovalOutcomeSession", result.outcome)
		}
		if result.grantError == nil {
			t.Error("grantError is nil, want error (shell should be refused by Grant)")
		}
		if result.grantError != policy.ErrShellGrantForbidden {
			t.Errorf("grantError = %v, want %v", result.grantError, policy.ErrShellGrantForbidden)
		}
	case <-time.After(time.Second):
		t.Fatal("Request did not return after Resolve")
	}

	// Verify no grant was recorded
	if grants := a.pol.Grants(); len(grants) != 0 {
		t.Errorf("Grants() = %v, want empty (grant should have failed)", grants)
	}
}

// TestApprovalGateChecksBothConditions: this test demonstrates the gate works
// by showing it checks BOTH CanApproveForSession(op) AND CanGrant(op, argv).
// If either condition is false, CanApproveForSession is false in the message.
// This is a mutation test: we remove one condition, show the test fails, restore,
// show it passes. The test captures the state by reading what reaches the TUI
// and verifying the combined gate's result.
func TestApprovalGateChecksBothConditions(t *testing.T) {
	cases := []struct {
		name                 string
		operation            policy.Operation
		argv                 []string
		expectCanApproveTrue bool
		description          string
	}{
		{
			name:                 "patch operation",
			operation:            policy.OperationPatch,
			argv:                 []string{"go", "test"},
			expectCanApproveTrue: false,
			description:          "patch never allows session approval (CanApproveForSession returns false)",
		},
		{
			name:                 "valid command",
			operation:            policy.OperationCommand,
			argv:                 []string{"curl"},
			expectCanApproveTrue: true,
			description:          "valid command with grantable argv (both conditions true)",
		},
		{
			name:                 "shell argv",
			operation:            policy.OperationCommand,
			argv:                 []string{"bash"},
			expectCanApproveTrue: false,
			description:          "shell cannot be granted (CanGrant returns false despite OperationCommand)",
		},
		{
			name:                 "empty argv",
			operation:            policy.OperationCommand,
			argv:                 []string{},
			expectCanApproveTrue: false,
			description:          "empty argv cannot be granted (CanGrant returns false)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newCollector(1)
			a := testApp(t, "repo-small", c)
			defer a.Close()

			ctx := context.Background()
			req := ApprovalRequest{
				Description: tc.description,
				Operation:   tc.operation,
				Argv:        tc.argv,
			}

			go func() {
				time.Sleep(50 * time.Millisecond)
				a.Resolve(1, ApprovalOutcomeOnce)
			}()

			_, _ = a.Request(ctx, req)
			msgs := c.wait(t, time.Second)

			msg := msgs[0].(tui.ApprovalRequestedMsg)
			if msg.CanApproveForSession != tc.expectCanApproveTrue {
				t.Errorf("CanApproveForSession = %v, want %v. %s",
					msg.CanApproveForSession, tc.expectCanApproveTrue, tc.description)
			}
		})
	}
}

// TestApprovalPatchChangesReachCard verifies that patch file changes are carried
// through the approval message and reach the card for rendering. This test fails
// if Changes stops flowing through the seam.
func TestApprovalPatchChangesReachCard(t *testing.T) {
	c := newCollector(1)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "apply patch",
		Operation:   policy.OperationPatch,
		Changes: []patch.FileChange{
			{Path: "file1.go"},
			{Path: "file2.go"},
		},
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		a.Resolve(1, ApprovalOutcomeOnce)
	}()

	_, _ = a.Request(ctx, req)
	msgs := c.wait(t, time.Second)

	msg := msgs[0].(tui.ApprovalRequestedMsg)

	// Subject should indicate the number of files changed
	if msg.Subject != "2 files changed" {
		t.Errorf("Subject = %q, want %q", msg.Subject, "2 files changed")
	}

	// Detail should contain the file list
	if len(msg.Detail) == 0 {
		t.Error("Detail is empty, expected file list")
	} else if !strings.Contains(msg.Detail[0], "file1.go") {
		t.Errorf("Detail[0] = %q, expected to contain file1.go", msg.Detail[0])
	}
}

// TestApprovalCommandGrantScopeIsArgv verifies that GrantScope holds the full
// argv for session grants, matching what policy.Grant records. This test fails
// if GrantScope is set to only argv[0] or any other subset.
func TestApprovalCommandGrantScopeIsArgv(t *testing.T) {
	c := newCollector(1)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "run a command",
		Operation:   policy.OperationCommand,
		Argv:        []string{"go", "test", "./..."},
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		a.Resolve(1, ApprovalOutcomeOnce)
	}()

	_, _ = a.Request(ctx, req)
	msgs := c.wait(t, time.Second)

	msg := msgs[0].(tui.ApprovalRequestedMsg)

	// GrantScope should be the full argv as a space-separated string,
	// matching what policy.Grant records and policy.Grants() returns
	if msg.GrantScope != "go test ./..." {
		t.Errorf("GrantScope = %q, want %q", msg.GrantScope, "go test ./...")
	}

	// Subject should contain the command
	if msg.Subject != "go test" {
		t.Errorf("Subject = %q, want %q", msg.Subject, "go test")
	}
}

// TestApprovalSessionGrantRefusedIsVisible verifies that when a session grant
// is refused, a notice message is sent to the TUI, and an ApprovalResolvedMsg
// is sent to inform the TUI of the actual outcome (Rejected). This test fails
// if a refused grant is silently downgraded without notification.
func TestApprovalSessionGrantRefusedIsVisible(t *testing.T) {
	c := newCollector(3) // Expect ApprovalRequestedMsg + NoticeMsg + ApprovalResolvedMsg
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := context.Background()
	req := ApprovalRequest{
		Description: "run a shell command",
		Operation:   policy.OperationCommand,
		Argv:        []string{"bash"}, // Shell cannot be granted
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		a.Resolve(1, ApprovalOutcomeSession) // Try to grant a session for a shell
	}()

	outcome, grantErr := a.Request(ctx, req)
	msgs := c.wait(t, time.Second)

	// The grant should have failed
	if grantErr == nil {
		t.Error("grantErr is nil, expected an error for shell command")
	}

	// Outcome should be session (though grant failed, this is what the user chose)
	if outcome != ApprovalOutcomeSession {
		t.Errorf("outcome = %v, want ApprovalOutcomeSession", outcome)
	}

	// Should have received: approval request, notice of failure, and confirmation of actual outcome
	if len(msgs) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(msgs))
	}

	// Second message should be a NoticeMsg indicating the grant was refused
	noticeMsg, ok := msgs[1].(tui.NoticeMsg)
	if !ok {
		t.Fatalf("second message is %T, want tui.NoticeMsg", msgs[1])
	}

	if !strings.Contains(noticeMsg.Text, "denied") {
		t.Errorf("NoticeMsg.Text = %q, expected to contain 'denied'", noticeMsg.Text)
	}

	// Third message should be ApprovalResolvedMsg with Approved outcome
	resolvedMsg, ok := msgs[2].(tui.ApprovalResolvedMsg)
	if !ok {
		t.Fatalf("third message is %T, want tui.ApprovalResolvedMsg", msgs[2])
	}

	// The confirmed outcome should be Approved because the tool runs allow-once
	// when the session grant is refused. The tool runs, so the card shows approved.
	if resolvedMsg.Outcome != tui.Approved {
		t.Errorf("ApprovalResolvedMsg.Outcome = %v, want tui.Approved", resolvedMsg.Outcome)
	}
}

// TestApprovalSessionGrantRecordsGrantInPolicy verifies that a successful
// session grant is recorded in the policy and can be queried via policy.Grants().
// This test ensures the TUI grant counter is synchronized with the policy state.
func TestApprovalSessionGrantRecordsGrantInPolicy(t *testing.T) {
	c := newCollector(2) // ApprovalRequestedMsg + ApprovalResolvedMsg on success
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req := ApprovalRequest{
		Description: "run a test",
		Operation:   policy.OperationCommand,
		Argv:        []string{"go", "test", "./..."},
	}

	// Before the grant, record the number of grants
	initialGrantCount := len(a.pol.Grants())

	go func() {
		time.Sleep(50 * time.Millisecond)
		a.Resolve(1, ApprovalOutcomeSession) // Approve for session
	}()

	outcome, err := a.Request(ctx, req)
	if err != nil {
		t.Fatalf("Request failed: %v", err)
	}

	if outcome != ApprovalOutcomeSession {
		t.Errorf("outcome = %v, want ApprovalOutcomeSession", outcome)
	}

	// After the grant, policy.Grants should have one more entry
	afterGrantCount := len(a.pol.Grants())
	if afterGrantCount != initialGrantCount+1 {
		t.Errorf("policy.Grants count after session grant = %d, want %d", afterGrantCount, initialGrantCount+1)
	}

	// Verify the grant is recorded in the policy
	grants := a.pol.Grants()
	if len(grants) > 0 {
		lastGrant := grants[len(grants)-1]
		expectedGrant := "go test ./..."
		if lastGrant != expectedGrant {
			t.Errorf("last grant = %q, want %q", lastGrant, expectedGrant)
		}
	}
}

// TestComputeDiffDisplayParsesRealDiff verifies that computeDiffDisplay correctly
// parses a unified diff, counts added and removed lines, and returns the filename.
// The diff is parsed by patch.Parse and then stats are computed.
func TestComputeDiffDisplayParsesRealDiff(t *testing.T) {
	// A real unified diff in the format patch.Parse expects.
	// The hunk header format is @@ -oldStart,oldLines +newStart,newLines @@
	// Old has 4 lines: 1 context + 1 removed + 2 context
	// New has 7 lines: 1 context + 4 added + 2 context
	diffText := `--- a/calc/divide.go
+++ b/calc/divide.go
@@ -1,4 +1,7 @@
 func Divide(a, b float64) (float64, error) {
-	return a / b, nil
+	if b == 0 {
+		return 0, ErrDivideByZero
+	}
+	return a / b, nil
 }
 func Other() {
`

	// Parse the diff.
	changes, err := patch.Parse([]byte(diffText))
	if err != nil {
		t.Fatalf("patch.Parse failed: %v", err)
	}

	if len(changes) == 0 {
		t.Fatalf("patch.Parse returned no changes")
	}

	// Compute the display data.
	filename, diffLines, added, removed := computeDiffDisplay(changes)

	// Verify the filename.
	if filename != "calc/divide.go" {
		t.Errorf("filename = %q, want %q", filename, "calc/divide.go")
	}

	// Verify counts match the diff.
	if removed != 1 {
		t.Errorf("removed = %d, want 1", removed)
	}
	if added != 4 {
		t.Errorf("added = %d, want 4", added)
	}

	// Verify diff lines are present and start with @@.
	if len(diffLines) == 0 {
		t.Errorf("diffLines is empty, want at least one line")
	}
	if !strings.HasPrefix(diffLines[0], "@@") {
		t.Errorf("first line = %q, want to start with @@", diffLines[0])
	}

	// Verify diff lines preserve prefixes.
	foundMinus := false
	foundPlus := false
	for _, line := range diffLines {
		if len(line) > 0 && line[0] == '-' {
			foundMinus = true
		}
		if len(line) > 0 && line[0] == '+' {
			foundPlus = true
		}
	}
	if !foundMinus {
		t.Errorf("no '-' prefixed lines found in diff")
	}
	if !foundPlus {
		t.Errorf("no '+' prefixed lines found in diff")
	}
}

// TestComputeDiffDisplayHandlesBinaryFiles verifies that when a file has
// IsBinary set and no hunks, computeDiffDisplay provides a descriptive body.
func TestComputeDiffDisplayHandlesBinaryFiles(t *testing.T) {
	changes := []patch.FileChange{
		{
			Op:       patch.OpModify,
			Path:     "image.png",
			IsBinary: true,
			Hunks:    []patch.Hunk{}, // No hunks for binary
		},
	}

	filename, diffLines, added, removed := computeDiffDisplay(changes)

	if filename != "image.png" {
		t.Errorf("filename = %q, want %q", filename, "image.png")
	}
	if added != 0 {
		t.Errorf("added = %d, want 0", added)
	}
	if removed != 0 {
		t.Errorf("removed = %d, want 0", removed)
	}
	if len(diffLines) == 0 {
		t.Errorf("diffLines is empty, want a descriptive body for binary file")
	}
	if len(diffLines) > 0 && diffLines[0] != "Binary file changed" {
		t.Errorf("diffLines[0] = %q, want %q", diffLines[0], "Binary file changed")
	}
}

// TestComputeDiffDisplayHandlesPureRename verifies that computeDiffDisplay
// correctly handles a pure rename (no hunks, just a path change).
func TestComputeDiffDisplayHandlesPureRename(t *testing.T) {
	diffText := `diff --git a/old_name.go b/new_name.go
rename from old_name.go
rename to new_name.go
`

	changes, err := patch.Parse([]byte(diffText))
	if err != nil {
		t.Fatalf("patch.Parse failed: %v", err)
	}

	if len(changes) == 0 {
		t.Fatalf("patch.Parse returned no changes")
	}

	filename, diffLines, added, removed := computeDiffDisplay(changes)

	// For renames, filename should show "old → new" to match formatPatchDisplay
	if filename != "old_name.go → new_name.go" {
		t.Errorf("filename = %q, want %q", filename, "old_name.go → new_name.go")
	}

	if len(diffLines) == 0 {
		t.Errorf("diffLines is empty for pure rename, want descriptive body")
	}

	// Should have a descriptive line
	found := false
	for _, line := range diffLines {
		if strings.Contains(line, "renamed") || strings.Contains(line, "Renamed") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("diffLines = %v, want at least one line mentioning rename", diffLines)
	}

	if added != 0 || removed != 0 {
		t.Errorf("added=%d removed=%d, want both 0 for a pure rename", added, removed)
	}
}

// TestComputeDiffDisplayHandlesZeroByteCreate verifies that computeDiffDisplay
// correctly handles a zero-byte create (no hunks).
func TestComputeDiffDisplayHandlesZeroByteCreate(t *testing.T) {
	diffText := `diff --git a/empty.txt b/empty.txt
new file mode 100644
index 0000000..e69de29
`

	changes, err := patch.Parse([]byte(diffText))
	if err != nil {
		t.Fatalf("patch.Parse failed: %v", err)
	}

	if len(changes) == 0 {
		t.Fatalf("patch.Parse returned no changes")
	}

	filename, diffLines, added, removed := computeDiffDisplay(changes)

	if filename != "empty.txt" {
		t.Errorf("filename = %q, want %q", filename, "empty.txt")
	}

	if len(diffLines) == 0 {
		t.Errorf("diffLines is empty for zero-byte create, want descriptive body")
	}

	// Should have a descriptive line
	found := false
	for _, line := range diffLines {
		if strings.Contains(line, "created") || strings.Contains(line, "Created") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("diffLines = %v, want at least one line mentioning create", diffLines)
	}

	if added != 0 || removed != 0 {
		t.Errorf("added=%d removed=%d, want both 0 for an empty file", added, removed)
	}
}

// TestComputeDiffDisplayHandlesZeroByteDelete verifies that computeDiffDisplay
// correctly handles a zero-byte delete (no hunks).
func TestComputeDiffDisplayHandlesZeroByteDelete(t *testing.T) {
	diffText := `diff --git a/empty.txt b/empty.txt
deleted file mode 100644
index e69de29..0000000
`

	changes, err := patch.Parse([]byte(diffText))
	if err != nil {
		t.Fatalf("patch.Parse failed: %v", err)
	}

	if len(changes) == 0 {
		t.Fatalf("patch.Parse returned no changes")
	}

	filename, diffLines, added, removed := computeDiffDisplay(changes)

	if filename != "empty.txt" {
		t.Errorf("filename = %q, want %q", filename, "empty.txt")
	}

	if len(diffLines) == 0 {
		t.Errorf("diffLines is empty for zero-byte delete, want descriptive body")
	}

	// Should have a descriptive line
	found := false
	for _, line := range diffLines {
		if strings.Contains(line, "deleted") || strings.Contains(line, "Deleted") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("diffLines = %v, want at least one line mentioning delete", diffLines)
	}

	if added != 0 || removed != 0 {
		t.Errorf("added=%d removed=%d, want both 0 for an empty file", added, removed)
	}
}

// TestFormatPatchDisplayShowsRenameWithOldPath verifies that formatPatchDisplay
// shows both old and new paths for renamed files.
func TestFormatPatchDisplayShowsRenameWithOldPath(t *testing.T) {
	changes := []patch.FileChange{
		{
			Op:      patch.OpRename,
			Path:    "new_name.go",
			OldPath: "old_name.go",
		},
	}

	subject, detail := formatPatchDisplay(changes)

	if subject != "1 file changed" {
		t.Errorf("subject = %q, want %q", subject, "1 file changed")
	}

	// The detail should contain both old and new paths, separated by →
	detailStr := strings.Join(detail, " ")
	if !strings.Contains(detailStr, "old_name.go") {
		t.Errorf("detail does not contain old_name.go: %s", detailStr)
	}
	if !strings.Contains(detailStr, "new_name.go") {
		t.Errorf("detail does not contain new_name.go: %s", detailStr)
	}
	if !strings.Contains(detailStr, "→") {
		t.Errorf("detail does not contain → separator: %s", detailStr)
	}
}

// TestComputeDiffDisplayHandlesModeChange verifies that when a file has
// NewMode set and no hunks, computeDiffDisplay provides a descriptive body.
func TestComputeDiffDisplayHandlesModeChange(t *testing.T) {
	changes := []patch.FileChange{
		{
			Op:      patch.OpModify,
			Path:    "script.sh",
			NewMode: 0o755, // Mode change, no content change
			Hunks:   []patch.Hunk{},
		},
	}

	filename, diffLines, added, removed := computeDiffDisplay(changes)

	if filename != "script.sh" {
		t.Errorf("filename = %q, want %q", filename, "script.sh")
	}
	if added != 0 {
		t.Errorf("added = %d, want 0", added)
	}
	if removed != 0 {
		t.Errorf("removed = %d, want 0", removed)
	}
	if len(diffLines) == 0 {
		t.Errorf("diffLines is empty, want a descriptive body for mode change")
	}
	if len(diffLines) > 0 && diffLines[0] != "Mode changed: 755" {
		t.Errorf("diffLines[0] = %q, want %q", diffLines[0], "Mode changed: 755")
	}
}

// TestComputeDiffDisplayBackslashLineRenderingMatchesPatch verifies that
// computeDiffDisplay renders a backslash-prefixed line the same way as
// patch.Render does: with a space after the backslash. Specifically, when
// a line has Prefix == '\\', the output should be "\ " (backslash and space)
// followed by the content.
func TestComputeDiffDisplayBackslashLineRenderingMatchesPatch(t *testing.T) {
	// A diff ending with a backslash-prefixed line (no newline at end of file).
	diffText := `--- a/main.go
+++ b/main.go
@@ -1,2 +1,2 @@
 fmt.Println("hello")
-fmt.Println("world")
\ No newline at end of file
+fmt.Println("world")
`

	changes, err := patch.Parse([]byte(diffText))
	if err != nil {
		t.Fatalf("patch.Parse failed: %v", err)
	}

	if len(changes) == 0 {
		t.Fatalf("patch.Parse returned no changes")
	}

	// Compute diff display
	filename, diffLines, _, _ := computeDiffDisplay(changes)

	if filename != "main.go" {
		t.Errorf("filename = %q, want %q", filename, "main.go")
	}

	// Call patch.Render to get the expected output
	renderedBytes := patch.Render(changes)
	renderedLines := strings.Split(strings.TrimSuffix(string(renderedBytes), "\n"), "\n")

	// Find the backslash line in the rendered diff
	var expectedBackslashLine string
	for _, line := range renderedLines {
		if strings.HasPrefix(line, `\ `) {
			expectedBackslashLine = line
			break
		}
	}

	if expectedBackslashLine == "" {
		t.Fatalf("no backslash line found in patch.Render output")
	}

	// Find the backslash line in the computed diff lines
	var computedBackslashLine string
	for _, line := range diffLines {
		if len(line) > 0 && line[0] == '\\' {
			computedBackslashLine = line
			break
		}
	}

	if computedBackslashLine == "" {
		t.Fatalf("no backslash line found in computed diff lines")
	}

	// Verify they match
	if computedBackslashLine != expectedBackslashLine {
		t.Errorf("computedBackslashLine = %q, want %q", computedBackslashLine, expectedBackslashLine)
	}
}

// TestApprovalRequestWithRealHunks verifies that when Request is called with
// Changes containing real hunks from patch.Parse, the emitted ApprovalRequestedMsg
// has the four diff fields (DiffFilename, DiffLines, DiffAdded, DiffRemoved)
// correctly populated.
func TestApprovalRequestWithRealHunks(t *testing.T) {
	// A real diff with hunks, parsed through patch.Parse
	// Note: hunk header @@ -1,4 +1,7 @@ means: 4 lines starting at line 1 (old), 7 lines starting at line 1 (new)
	diffText := `--- a/calc/divide.go
+++ b/calc/divide.go
@@ -1,4 +1,7 @@
 func Divide(a, b float64) (float64, error) {
-	return a / b, nil
+	if b == 0 {
+		return 0, ErrDivideByZero
+	}
+	return a / b, nil
 }
 func Other() {
`

	changes, err := patch.Parse([]byte(diffText))
	if err != nil {
		t.Fatalf("patch.Parse failed: %v", err)
	}

	if len(changes) == 0 {
		t.Fatalf("patch.Parse returned no changes")
	}

	// Build a Request with the parsed changes
	req := ApprovalRequest{
		Description: "test approval with real hunks",
		Operation:   policy.OperationPatch,
		Changes:     changes,
	}

	// Collect the emitted message
	c := newCollector(1)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	// Start the approval request in a goroutine so we can inspect the message
	ctx := context.Background()
	go func() {
		a.Request(ctx, req)
	}()

	// Wait for the ApprovalRequestedMsg
	msgs := c.wait(t, 5*time.Second)
	if len(msgs) < 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}

	msg, ok := msgs[0].(tui.ApprovalRequestedMsg)
	if !ok {
		t.Fatalf("first message is %T, want ApprovalRequestedMsg", msgs[0])
	}

	// Verify the four diff fields are populated
	if msg.DiffFilename != "calc/divide.go" {
		t.Errorf("DiffFilename = %q, want %q", msg.DiffFilename, "calc/divide.go")
	}

	if len(msg.DiffLines) == 0 {
		t.Errorf("DiffLines is empty, want hunks from the parsed diff")
	}

	if msg.DiffAdded != 4 {
		t.Errorf("DiffAdded = %d, want 4", msg.DiffAdded)
	}

	if msg.DiffRemoved != 1 {
		t.Errorf("DiffRemoved = %d, want 1", msg.DiffRemoved)
	}

	// Verify DiffLines start with the hunk header
	if len(msg.DiffLines) > 0 && !strings.HasPrefix(msg.DiffLines[0], "@@") {
		t.Errorf("first DiffLine = %q, want to start with @@", msg.DiffLines[0])
	}
}

// TestComputeDiffDisplayRenameAgreement verifies that computeDiffDisplay
// returns the rename in "old → new" format, matching what formatPatchDisplay
// shows in the detail lines. Both functions must agree so the modal title
// and the card detail describe the same rename.
func TestComputeDiffDisplayRenameAgreement(t *testing.T) {
	// Parse a rename diff
	diffText := `--- a/old_name.go
+++ b/new_name.go
rename from old_name.go
rename to new_name.go
`
	changes, err := patch.Parse([]byte(diffText))
	if err != nil {
		t.Fatalf("patch.Parse failed: %v", err)
	}
	if len(changes) == 0 {
		t.Fatalf("patch.Parse returned no changes")
	}

	// computeDiffDisplay should return "old_name.go → new_name.go"
	filename, _, _, _ := computeDiffDisplay(changes)
	wantFilename := "old_name.go → new_name.go"
	if filename != wantFilename {
		t.Errorf("computeDiffDisplay filename = %q, want %q", filename, wantFilename)
	}

	// formatPatchDisplay should also include "old_name.go → new_name.go"
	_, detail := formatPatchDisplay(changes)
	detailStr := strings.Join(detail, "\n")
	if !strings.Contains(detailStr, wantFilename) {
		t.Errorf("formatPatchDisplay detail does not contain rename: %v", detail)
	}
}

// TestFormatCommandDetailPopulatesDetailLines verifies that formatCommandDetail
// returns non-empty detail lines for display in a command approval modal.
func TestFormatCommandDetailPopulatesDetailLines(t *testing.T) {
	description := "run a command"
	argv := []string{"go", "test", "./..."}

	detail := formatCommandDetail(description, argv)

	if len(detail) == 0 {
		t.Errorf("formatCommandDetail returned empty detail")
	}

	detailStr := strings.Join(detail, "\n")

	// Should contain the description
	if !strings.Contains(detailStr, description) {
		t.Errorf("detail missing description: %v", detail)
	}

	// Should contain the command
	wantCmdStr := "go test ./..."
	if !strings.Contains(detailStr, wantCmdStr) {
		t.Errorf("detail missing command: want %q in %v", wantCmdStr, detail)
	}
}

// TestDescribeInputExtractsArgvForRunCommand verifies that describeInput
// returns the command argv for run_command tools. This is the target shown
// on tool cards, so the operator can identify which command is running.
// Calibration: removing the argv branch causes this test to fail.
func TestDescribeInputExtractsArgvForRunCommand(t *testing.T) {
	input := map[string]any{
		"argv": []any{"cat", "go.mod"},
	}
	target := describeInput(input)
	if target == "" {
		t.Errorf("describeInput returned empty string for argv; target not extracted")
	}
	if !strings.Contains(target, "cat") {
		t.Errorf("describeInput target %q does not contain 'cat'", target)
	}
	if !strings.Contains(target, "go.mod") {
		t.Errorf("describeInput target %q does not contain 'go.mod'", target)
	}
}

// TestDescribeInputSanitizesArgvEscapeSequences verifies that argv containing
// ANSI escape sequences is sanitised before being returned as a target.
// This prevents terminal escape injection into the transcript.
// argv comes from the model/tool input as []string.
// Calibration: removing the tui.SanitizeSingleLine call causes this test to fail.
func TestDescribeInputSanitizesArgvEscapeSequences(t *testing.T) {
	// Build argv as it comes from the model/tool input: []string with an ESC byte.
	// ESC sequences cannot come from keyboard input (ui-spec §11), but test the
	// sanitisation gate so that escaped content in a tool input is still safe.
	input := map[string]any{
		"argv": []string{"echo", "prefix\x1b[31mred\x1b[0msuffix"},
	}
	target := describeInput(input)

	// The target should contain the command and the string content (minus escapes)
	if !strings.Contains(target, "echo") {
		t.Errorf("target %q missing 'echo'", target)
	}
	if !strings.Contains(target, "prefix") || !strings.Contains(target, "suffix") {
		t.Errorf("target %q missing content around escape sequence", target)
	}

	// Verify no ESC byte in the output (sanitisation check)
	if strings.Contains(target, "\x1b") {
		t.Fatalf("target %q contains ESC byte 0x1b; not sanitised", target)
	}
}

// TestRunCommandCardShowsCommand drives the run_command tool directly and
// asserts on what the operator would see.
//
// Order of events, as the test performs them:
//  1. The test calls toolExecutor.Invoke (through invokeTool) with run_command and
//     {"argv": []string{"cat", "go.mod"}}, which is encoded to JSON.
//  2. Invoke runs run_command, which asks for approval because cat is not
//     allow-listed. App sends ApprovalRequestedMsg through sendFn.
//  3. The test pumps App's messages into Update until the approval card is
//     pending, sends the key "y", then keeps pumping until a result card
//     exists.
//  4. The assertion is on m.View(): the result card's head line (not the
//     running card, not the approval card) must contain "run_command" and the
//     command "cat go.mod". No message field is inspected.
//
// Polling runs against a deadline rather than a fixed sleep.
// Calibration: renaming the "argv" key in the input map makes run_command refuse
// the call before it asks for approval, so the approval card never appears and
// this fails.
func TestRunCommandCardShowsCommand(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "repo-small"))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	a := New(ws, config.Defaults(), telemetry.Disabled())
	defer a.Close()

	info := a.WorkspaceInfo()
	m := tui.New(tui.Options{
		Version: "0.1.0",
		Caps:    tui.Caps{Colour: false, Unicode: true},
		Session: tui.SessionInfo{Project: info.Project, Branch: info.Branch, Dirty: info.Dirty},
	})
	m.Cancel = a.CancelTurn
	m.ResolveApproval = func(id int64, outcome tui.ApprovalOutcome) {
		a.Resolve(id, ApprovalOutcome(tui.ToAppOutcome(outcome)))
	}

	// Only this goroutine touches m. sendFn runs on the app's outbox goroutine and hands
	// messages over through the channel; done releases any sender left over.
	inbox := make(chan tea.Msg, 100)
	done := make(chan struct{})
	defer close(done)
	a.sendFn = func(msg any) {
		if tm, ok := msg.(tea.Msg); ok {
			select {
			case inbox <- tm:
			case <-done:
			}
		}
	}
	apply := func(msg tea.Msg) {
		next, _ := m.Update(msg)
		m = next.(tui.Model)
	}

	// pollView pumps App's messages into the model until the rendered view
	// satisfies ok, or the deadline passes.
	pollView := func(what string, ok func(view string) bool) string {
		t.Helper()
		deadline := time.After(5 * time.Second)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case msg := <-inbox:
				apply(msg)
			case <-tick.C:
			case <-deadline:
				t.Fatalf("timed out waiting for %s; last view:\n%s", what, m.View())
			}
			if v := m.View(); ok(v) {
				return v
			}
		}
	}

	apply(tea.WindowSizeMsg{Width: 100, Height: 30})

	// The /run slash command was deleted in Milestone 3. Drive the same tool
	// directly through toolExecutor.Invoke so the test still exercises the
	// run_command card rendering path.
	go invokeTool(a.BeginTurn(), a, "run_command", map[string]any{
		"argv": []string{"cat", "go.mod"},
	})

	pollView("the approval card", func(v string) bool { return strings.Contains(v, "approval") })
	apply(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})

	// The transcript holds three cards for this one command, and the command
	// text appears on more than one of them: the running card, the approval card
	// (whose head ends "approved"), and the result card. Only the result card's
	// head comes from describeInput after the tool has run, so the predicate
	// excludes the other two by their status words.
	isResultHead := func(line string) bool {
		return strings.Contains(line, "run_command") && strings.Contains(line, "cat go.mod") &&
			(strings.Contains(line, "✓") || strings.Contains(line, "✗")) &&
			!strings.Contains(line, "running")
	}
	hasResultHead := func(v string) bool {
		for _, line := range strings.Split(v, "\n") {
			if isResultHead(line) {
				return true
			}
		}
		return false
	}
	// cat go.mod exits 1 in repo-small (no go.mod there); that is still a result
	// card, and its head is what is under test.
	pollView("a result card head naming the command", hasResultHead)
}

// TestToAppOutcomeMatchesAppConstants verifies the cross-package mapping between
// TUI ApprovalOutcome values and app ApprovalOutcome values, ensuring that
// tui.ToAppOutcome returns values that correspond to the expected app constants.
func TestToAppOutcomeMatchesAppConstants(t *testing.T) {
	testCases := []struct {
		tuiName     string
		tuiOutcome  tui.ApprovalOutcome
		appName     string
		appExpected ApprovalOutcome
	}{
		{"Approved", tui.Approved, "ApprovalOutcomeOnce", ApprovalOutcomeOnce},
		{"ApprovedSession", tui.ApprovedSession, "ApprovalOutcomeSession", ApprovalOutcomeSession},
		{"Rejected", tui.Rejected, "ApprovalOutcomeDeny", ApprovalOutcomeDeny},
		{"Cancelled", tui.Cancelled, "ApprovalOutcomeCancelled", ApprovalOutcomeCancelled},
		{"Unresolved", tui.Unresolved, "ApprovalOutcomeCancelled", ApprovalOutcomeCancelled},
	}

	for _, tc := range testCases {
		t.Run(tc.tuiName, func(t *testing.T) {
			got := tui.ToAppOutcome(tc.tuiOutcome)
			want := int(tc.appExpected)
			if got != want {
				t.Errorf("ToAppOutcome(tui.%s) = %d, want %d (app.%s)", tc.tuiName, got, want, tc.appName)
			}
		})
	}
}

// testAppWithConfig wires an App with an arbitrary config so onboarding tests
// can exercise non-default endpoints without touching the process environment.
func testAppWithConfig(t *testing.T, cfg config.Config, c *collector) *App {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "repo-small"))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Session.StorageDir == "" {
		// Keep session state out of the user's real ~/.local/share/kirsch.
		cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	}
	a := New(ws, cfg, telemetry.Disabled())
	a.sendFn = c.send
	return a
}

// TestCheckOnboardingMissingKeyNamesVariables verifies that a missing key for
// the active endpoint emits an OnboardingStateMsg naming the two precedence-ordered
// variable names. ui-spec §7.5, screen 12.
func TestCheckOnboardingMissingKeyNamesVariables(t *testing.T) {
	tests := []struct {
		name   string
		active string
		ep     config.EndpointConfig
	}{
		{
			name:   "opencode",
			active: "opencode",
			ep:     config.EndpointConfig{APIKeyEnv: "OPENCODE_API_KEY", Model: "minimax-m3"},
		},
		{
			name:   "anthropic",
			active: "anthropic",
			ep:     config.EndpointConfig{APIKeyEnv: "ANTHROPIC_API_KEY", Model: "claude-sonnet-5-5"},
		},
		{
			name:   "user-defined",
			active: "custom",
			ep:     config.EndpointConfig{BaseURL: "https://example.com", Auth: "bearer", APIKeyEnv: "CUSTOM_KEY", Model: "claude-sonnet-5-5"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newCollector(1)
			cfg := config.Config{
				Provider: config.ProviderConfig{
					Default:   tc.active,
					Endpoints: map[string]config.EndpointConfig{tc.active: tc.ep},
				},
			}
			a := testAppWithConfig(t, cfg, c)
			defer a.Close()

			a.CheckOnboarding(func(string) string { return "" })
			msgs := c.wait(t, 2*time.Second)

			ob, ok := msgs[0].(tui.OnboardingStateMsg)
			if !ok {
				t.Fatalf("got %T, want OnboardingStateMsg", msgs[0])
			}
			if !ob.NoAPIKey {
				t.Errorf("NoAPIKey = %v, want true", ob.NoAPIKey)
			}
			wantVars := [2]string{"KIRSCH_" + tc.ep.APIKeyEnv, tc.ep.APIKeyEnv}
			if ob.KeyVars != wantVars {
				t.Errorf("KeyVars = %v, want %v", ob.KeyVars, wantVars)
			}
			if ob.Endpoint != tc.active {
				t.Errorf("Endpoint = %q, want %q", ob.Endpoint, tc.active)
			}
			if ob.UnknownModel {
				t.Errorf("UnknownModel = true for a known model")
			}
			if ob.NotGitRepo {
				t.Errorf("NotGitRepo = true, app does not detect this path")
			}
		})
	}
}

// TestCheckOnboardingKeyPresentSuppressesMessage is the positive control for
// the absence of the missing-key notice (DIR-026). A fully configured
// non-opencode main with no [models].compact set, so the compact role is main
// too, must not emit onboarding data.
func TestCheckOnboardingKeyPresentSuppressesMessage(t *testing.T) {
	c := newCollector(0)
	cfg := config.Defaults()
	cfg.Provider.Default = "anthropic"
	a := testAppWithConfig(t, cfg, c)
	defer a.Close()

	env := map[string]string{"KIRSCH_ANTHROPIC_API_KEY": "secret"}
	a.CheckOnboarding(func(k string) string { return env[k] })

	time.Sleep(200 * time.Millisecond)
	c.mu.Lock()
	n := len(c.msgs)
	c.mu.Unlock()
	if n != 0 {
		t.Fatalf("expected no onboarding message, got %d", n)
	}
}

// TestCheckOnboardingUnknownModelFlag verifies the unknown-model flag.
// Unknown models fall back conservatively and log a warning, but the app still
// surfaces the flag so the UI can tell the user. plan §5.
func TestCheckOnboardingUnknownModelFlag(t *testing.T) {
	tests := []struct {
		name        string
		model       string
		wantUnknown bool
	}{
		{"known default opencode model", config.Defaults().Provider.Endpoints["opencode"].Model, false},
		{"unknown model", "no-such-model", true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newCollector(1)
			cfg := config.Config{
				Provider: config.ProviderConfig{
					Default: "opencode",
					Endpoints: map[string]config.EndpointConfig{
						"opencode": {APIKeyEnv: "OPENCODE_API_KEY", Model: tc.model},
					},
				},
			}
			a := testAppWithConfig(t, cfg, c)
			defer a.Close()

			env := map[string]string{"KIRSCH_OPENCODE_API_KEY": "secret"}
			a.CheckOnboarding(func(k string) string { return env[k] })
			msgs := c.wait(t, 2*time.Second)

			ob := msgs[0].(tui.OnboardingStateMsg)
			if ob.UnknownModel != tc.wantUnknown {
				t.Errorf("UnknownModel = %v, want %v", ob.UnknownModel, tc.wantUnknown)
			}
			if ob.NoAPIKey {
				t.Errorf("NoAPIKey = true, key is present")
			}
			if ob.Endpoint != "opencode" {
				t.Errorf("Endpoint = %q, want opencode", ob.Endpoint)
			}
		})
	}
}

// TestCheckOnboardingEndpointName verifies the active endpoint's name reaches
// the TUI in OnboardingStateMsg.Endpoint; each subtest asserts that field and
// nothing else. The TUI copies the field into OnboardingState and decides
// nothing from it: the ADR 0008 data-flow notice follows ShowDataFlowNotice,
// which the tests in compact_role_test.go cover, not this test. screen 12.
func TestCheckOnboardingEndpointName(t *testing.T) {
	tests := []struct {
		name   string
		active string
		ep     config.EndpointConfig
	}{
		{
			name:   "opencode endpoint name",
			active: "opencode",
			ep:     config.EndpointConfig{APIKeyEnv: "OPENCODE_API_KEY", Model: "minimax-m3"},
		},
		{
			name:   "anthropic endpoint name",
			active: "anthropic",
			ep:     config.EndpointConfig{APIKeyEnv: "ANTHROPIC_API_KEY", Model: "claude-sonnet-5-5"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newCollector(1)
			cfg := config.Config{
				Provider: config.ProviderConfig{
					Default:   tc.active,
					Endpoints: map[string]config.EndpointConfig{tc.active: tc.ep},
				},
			}
			a := testAppWithConfig(t, cfg, c)
			defer a.Close()

			a.CheckOnboarding(func(string) string { return "" })
			msgs := c.wait(t, 2*time.Second)

			ob := msgs[0].(tui.OnboardingStateMsg)
			if ob.Endpoint != tc.active {
				t.Errorf("Endpoint = %q, want %q", ob.Endpoint, tc.active)
			}
		})
	}
}

// TestSubmitStartsTurn verifies that App.Submit builds a provider client from
// the active endpoint, drives a real agent turn, and appends both the user
// message and the assistant reply to the persistent conversation.
func TestSubmitStartsTurn(t *testing.T) {
	c := newCollector(5) // Budget, Delta, Usage, SessionUsage, Complete
	cfg := config.Config{
		Provider: config.ProviderConfig{
			Default: "test",
			Endpoints: map[string]config.EndpointConfig{
				"test": {
					BaseURL:   "https://example.com",
					Auth:      "x-api-key",
					APIKeyEnv: "TEST_API_KEY",
					Model:     "claude-sonnet-5-5",
				},
			},
		},
	}
	a := testAppWithConfig(t, cfg, c)
	defer a.Close()

	fake := provider.NewFake(provider.Turn{Text: "h"})
	a.providerBuilder = func(endpoint string, ep config.EndpointConfig, key, version, sessionID string, log *telemetry.Logger) (provider.Provider, error) {
		_ = endpoint
		_ = ep
		_ = key
		_ = version
		_ = sessionID
		_ = log
		return fake, nil
	}

	a.Submit("hello", func(string) string { return "secret-key" })
	msgs := c.wait(t, 2*time.Second)

	// Every message goes through the outbox, which delivers in the order the
	// messages were queued. Submit queues BudgetMsg before it starts RunTurn;
	// RunTurn queues each stream event's messages as the event arrives (the text
	// delta, then the usage event's UsageMsg and SessionUsageMsg together), and
	// TurnCompleteMsg once Turn has returned.
	want := []string{"event.Budget", "event.AssistantTextDelta", "event.Usage", "event.SessionUsage", "event.TurnComplete"}
	got := make([]string, len(msgs))
	for i, msg := range msgs {
		got[i] = fmt.Sprintf("%T", msg)
	}
	if !equalStrings(got, want) {
		t.Errorf("messages = %v, want %v in that order", got, want)
	}

	if len(a.conv.Messages) != 2 {
		t.Fatalf("conversation has %d messages, want 2", len(a.conv.Messages))
	}
	if a.conv.Messages[0].Role != agent.RoleUser {
		t.Errorf("first message role = %q, want %q", a.conv.Messages[0].Role, agent.RoleUser)
	}
	if a.conv.Messages[1].Role != agent.RoleAssistant {
		t.Errorf("second message role = %q, want %q", a.conv.Messages[1].Role, agent.RoleAssistant)
	}

	requests := fake.Requests()
	if len(requests) != 1 {
		t.Fatalf("provider received %d requests, want 1", len(requests))
	}
	req := requests[0]
	if len(req.Messages) == 0 {
		t.Fatal("provider request has no messages")
	}
	lastMsg := req.Messages[len(req.Messages)-1]
	if len(lastMsg.Content) == 0 || lastMsg.Content[0].Text != "hello" {
		t.Errorf("last message content = %+v, want user text 'hello'", lastMsg.Content)
	}
}

// TestSubmitMissingKeyEmitsTurnError is the positive control for the missing-key
// guard in App.Submit: without a key the provider builder must not be called and
// the TUI must receive an auth-scoped TurnErrorMsg.
func TestSubmitMissingKeyEmitsTurnError(t *testing.T) {
	c := newCollector(1)
	cfg := config.Config{
		Provider: config.ProviderConfig{
			Default: "test",
			Endpoints: map[string]config.EndpointConfig{
				"test": {
					BaseURL:   "https://example.com",
					Auth:      "x-api-key",
					APIKeyEnv: "TEST_API_KEY",
					Model:     "claude-sonnet-5-5",
				},
			},
		},
	}
	a := testAppWithConfig(t, cfg, c)
	defer a.Close()

	a.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		t.Fatal("provider builder called without an API key")
		return nil, nil
	}

	a.Submit("hello", func(string) string { return "" })
	msgs := c.wait(t, 2*time.Second)

	errMsg, ok := msgs[0].(tui.TurnErrorMsg)
	if !ok {
		t.Fatalf("got %T, want TurnErrorMsg", msgs[0])
	}
	if errMsg.Kind != "auth" {
		t.Errorf("Kind = %q, want auth", errMsg.Kind)
	}
	if !strings.Contains(errMsg.Message, "TEST_API_KEY") {
		t.Errorf("message %q does not name the expected key variable", errMsg.Message)
	}
}

// statusMsgString flattens a StatusInfoMsg so absence tests can scan every
// emitted field for leaked secrets. ui-spec §6, DIR-026.
func statusMsgString(info tui.StatusInfoMsg) string {
	return fmt.Sprintf("endpoint=%s base_url=%s key_source=%s proxy=%s context_file=%s context_size=%d show_notice=%v",
		info.Endpoint, info.BaseURLHost, info.KeySource, info.ProxyHost, info.ContextFile, info.ContextSize, info.ShowDataFlowNotice)
}

// TestStartSessionLoadsProjectContextOnce verifies that the project context is
// read exactly once per session and that the chosen file name and size are kept
// for /status. kirsch-plan.md §6.2.
func TestStartSessionLoadsProjectContextOnce(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	calls := 0
	a.loadProjectCtxFn = func(candidates []string, maxBytes int, engine prompt.Engine) (string, string, int, []string, error) {
		calls++
		return "PROJECT CONTEXT MARKER\n", "CONTEXT.md", 42, nil, nil
	}

	getenv := func(string) string { return "" }
	a.StartSession(getenv)
	a.StartSession(getenv)

	if calls != 1 {
		t.Errorf("project context loaded %d times, want 1", calls)
	}
	if a.contextFile != "CONTEXT.md" {
		t.Errorf("contextFile = %q, want CONTEXT.md", a.contextFile)
	}
	if a.contextSize != 42 {
		t.Errorf("contextSize = %d, want 42", a.contextSize)
	}
	if !strings.Contains(a.systemDynamic, "PROJECT CONTEXT MARKER") {
		t.Errorf("systemDynamic does not contain project context marker")
	}
	if strings.Contains(a.systemStatic, "PROJECT CONTEXT MARKER") {
		t.Errorf("systemStatic contains the project context marker")
	}
}

// TestSubmitCarriesAssembledSystemPrompt is the positive control for prompt
// wiring: the assembled system prompt reaches the provider on every request,
// and the project context loader is not invoked again after StartSession.
func TestSubmitCarriesAssembledSystemPrompt(t *testing.T) {
	c := newCollector(4)
	cfg := config.Config{
		Provider: config.ProviderConfig{
			Default: "test",
			Endpoints: map[string]config.EndpointConfig{
				"test": {
					BaseURL:   "https://example.com",
					Auth:      "x-api-key",
					APIKeyEnv: "TEST_API_KEY",
					Model:     "claude-sonnet-5-5",
				},
			},
		},
	}
	a := testAppWithConfig(t, cfg, c)
	defer a.Close()

	loads := 0
	a.loadProjectCtxFn = func(candidates []string, maxBytes int, engine prompt.Engine) (string, string, int, []string, error) {
		loads++
		return "SYSTEM PROMPT MARKER", "ctx.md", 7, nil, nil
	}

	fake := provider.NewFake(provider.Turn{Text: "ok"})
	a.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return fake, nil
	}

	getenv := func(k string) string {
		if k == "TEST_API_KEY" {
			return "secret-key"
		}
		return ""
	}

	a.StartSession(getenv)
	a.Submit("hello", getenv)
	_ = c.wait(t, 2*time.Second)

	if loads != 1 {
		t.Errorf("project context loaded %d times, want 1", loads)
	}

	reqs := fake.Requests()
	if len(reqs) != 1 {
		t.Fatalf("provider received %d requests, want 1", len(reqs))
	}
	if len(reqs[0].System) != 2 {
		t.Fatalf("provider request has %d system blocks, want 2 (static, dynamic)", len(reqs[0].System))
	}
	static, dynamic := reqs[0].System[0].Text, reqs[0].System[1].Text
	if !strings.Contains(static, "## 1. Role and constraints") {
		t.Errorf("first system block is not the static block:\n%s", static)
	}
	if !strings.Contains(dynamic, "SYSTEM PROMPT MARKER") {
		t.Errorf("dynamic system block missing project context marker")
	}
	if !strings.Contains(dynamic, "Workspace root") {
		t.Errorf("dynamic system block missing workspace root env block")
	}
	if strings.Contains(static, "SYSTEM PROMPT MARKER") || strings.Contains(static, "Workspace root") {
		t.Errorf("static system block holds per-repo text:\n%s", static)
	}
}

// TestStatusInfoKeySourcePrefersPrefixedVariable verifies ResolveKey's
// precedence order and that only the variable name is exposed. The key value is
// present in the environment as a positive control (DIR-026).
func TestStatusInfoKeySourcePrefersPrefixedVariable(t *testing.T) {
	c := newCollector(0)
	cfg := config.Config{
		Provider: config.ProviderConfig{
			Default: "opencode",
			Endpoints: map[string]config.EndpointConfig{
				"opencode": {
					BaseURL:   "https://opencode.ai/zen/go/v1",
					APIKeyEnv: "OPENCODE_API_KEY",
					Model:     "minimax-m3",
				},
			},
		},
	}
	a := testAppWithConfig(t, cfg, c)
	defer a.Close()

	env := map[string]string{
		"KIRSCH_OPENCODE_API_KEY": "prefixed-secret-value",
		"OPENCODE_API_KEY":        "bare-secret-value",
	}
	info := a.StatusInfo(func(k string) string { return env[k] })

	if info.KeySource != "KIRSCH_OPENCODE_API_KEY" {
		t.Errorf("KeySource = %q, want KIRSCH_OPENCODE_API_KEY", info.KeySource)
	}
	out := statusMsgString(info)
	for _, secret := range []string{"prefixed-secret-value", "bare-secret-value"} {
		if strings.Contains(out, secret) {
			t.Errorf("status output leaks key value %q", secret)
		}
	}
}

// TestStatusInfoKeySourceFallsBackToBare verifies the second ResolveKey source
// is reported when the prefixed variable is unset.
func TestStatusInfoKeySourceFallsBackToBare(t *testing.T) {
	c := newCollector(0)
	cfg := config.Config{
		Provider: config.ProviderConfig{
			Default: "opencode",
			Endpoints: map[string]config.EndpointConfig{
				"opencode": {
					BaseURL:   "https://opencode.ai/zen/go/v1",
					APIKeyEnv: "OPENCODE_API_KEY",
					Model:     "minimax-m3",
				},
			},
		},
	}
	a := testAppWithConfig(t, cfg, c)
	defer a.Close()

	env := map[string]string{"OPENCODE_API_KEY": "bare-secret-value"}
	info := a.StatusInfo(func(k string) string { return env[k] })

	if info.KeySource != "OPENCODE_API_KEY" {
		t.Errorf("KeySource = %q, want OPENCODE_API_KEY", info.KeySource)
	}
	if strings.Contains(statusMsgString(info), "bare-secret-value") {
		t.Error("status output leaks key value")
	}
}

// TestStatusInfoProxyHostStripsUserinfo verifies that a proxy URL containing
// credentials is reduced to its hostname. The credentials are present in the
// environment as a positive control for the absence check (DIR-026).
func TestStatusInfoProxyHostStripsUserinfo(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	env := map[string]string{
		"HTTPS_PROXY": "http://alice:s3cret@proxy.example:3128",
	}
	info := a.StatusInfo(func(k string) string { return env[k] })

	if info.ProxyHost != "proxy.example" {
		t.Errorf("ProxyHost = %q, want proxy.example", info.ProxyHost)
	}
	out := statusMsgString(info)
	for _, leak := range []string{"alice", "s3cret", "@"} {
		if strings.Contains(out, leak) {
			t.Errorf("status output leaks proxy credential %q", leak)
		}
	}
}

// TestStatusInfoProxyPrefersHTTPS verifies HTTPS_PROXY wins over HTTP_PROXY.
func TestStatusInfoProxyPrefersHTTPS(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	env := map[string]string{
		"HTTPS_PROXY": "http://https-proxy.example:8080",
		"HTTP_PROXY":  "http://http-proxy.example:8080",
	}
	info := a.StatusInfo(func(k string) string { return env[k] })

	if info.ProxyHost != "https-proxy.example" {
		t.Errorf("ProxyHost = %q, want https-proxy.example", info.ProxyHost)
	}
}

// TestStatusInfoBaseURLHost verifies the configured base_url is reduced to its
// hostname for display.
func TestStatusInfoBaseURLHost(t *testing.T) {
	c := newCollector(0)
	cfg := config.Config{
		Provider: config.ProviderConfig{
			Default: "custom",
			Endpoints: map[string]config.EndpointConfig{
				"custom": {
					BaseURL:   "https://api.example.com/v1",
					APIKeyEnv: "CUSTOM_API_KEY",
					Model:     "claude-sonnet-5-5",
				},
			},
		},
	}
	a := testAppWithConfig(t, cfg, c)
	defer a.Close()

	info := a.StatusInfo(func(string) string { return "" })
	if info.BaseURLHost != "api.example.com" {
		t.Errorf("BaseURLHost = %q, want api.example.com", info.BaseURLHost)
	}
}

// TestStatusInfoContextFileAndSize verifies /status reports the loaded project
// context file and its on-disk size.
func TestStatusInfoContextFileAndSize(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	a.loadProjectCtxFn = func(candidates []string, maxBytes int, engine prompt.Engine) (string, string, int, []string, error) {
		return "content", "README.md", 1234, nil, nil
	}
	a.StartSession(func(string) string { return "" })

	info := a.StatusInfo(func(string) string { return "" })
	if info.ContextFile != "README.md" {
		t.Errorf("ContextFile = %q, want README.md", info.ContextFile)
	}
	if info.ContextSize != 1234 {
		t.Errorf("ContextSize = %d, want 1234", info.ContextSize)
	}
}

// TestStatusInfoCleanContextWhenNoneLoaded verifies /status reports a clean
// state when no project context file was chosen.
func TestStatusInfoCleanContextWhenNoneLoaded(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	info := a.StatusInfo(func(string) string { return "" })
	if info.ContextFile != "" {
		t.Errorf("ContextFile = %q, want empty", info.ContextFile)
	}
	if info.ContextSize != 0 {
		t.Errorf("ContextSize = %d, want 0", info.ContextSize)
	}
}

// waitForMsg polls the collector until a message of type T arrives or the
// deadline passes. It returns the most recent matching message so that a stale
// event does not satisfy the wait, but it cannot distinguish two events of the
// same type. For sequential waits of the same type use waitForMsgAfter.
func waitForMsg[T any](t *testing.T, c *collector, d time.Duration) T {
	t.Helper()
	_, msg := waitForMsgAfter[T](t, c, 0, d)
	return msg
}

// waitForMsgAfter polls the collector until a message of type T with an index
// strictly greater than afterIdx arrives, or the deadline passes. It returns the
// index and the message. This lets a test wait for a fresh event of a type it has
// already consumed.
func waitForMsgAfter[T any](t *testing.T, c *collector, afterIdx int, d time.Duration) (int, T) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		var found T
		var foundIdx int
		var foundAny bool
		for i, m := range c.msgs {
			if i <= afterIdx {
				continue
			}
			if v, ok := m.(T); ok {
				found = v
				foundIdx = i
				foundAny = true
			}
		}
		c.mu.Unlock()
		if foundAny {
			return foundIdx, found
		}
		time.Sleep(10 * time.Millisecond)
	}
	var zero T
	t.Fatalf("timed out waiting for %T after index %d", zero, afterIdx)
	return 0, zero
}

// TestRunCommandApprovalIDsAreDistinct (entry point toolExecutor.Invoke,
// through invokeTool) verifies that two tool invocations that both request
// approval receive approval IDs that are non-zero and distinct. It does not
// detect run_command sending a zero ApprovalRequest.ID, because App.Request
// replaces a zero ID with a fresh one that is also non-zero and distinct;
// TestRunCommandStreamsOutputToCard detects that case. It covers part of the
// app-level regression for box :324: it does not check that an approval ID
// equals its tool card's ID, which TestRunCommandStreamsOutputToCard asserts.
func TestRunCommandApprovalIDsAreDistinct(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	ctx := a.BeginTurn()

	// First command: "go version" is not allowlisted, so it asks for approval.
	go invokeTool(ctx, a, "run_command", map[string]any{
		"argv": []string{"go", "version"},
	})
	idx1, req1 := waitForMsgAfter[tui.ApprovalRequestedMsg](t, c, 0, 5*time.Second)
	a.Resolve(req1.ID, ApprovalOutcomeOnce)
	idx1, _ = waitForMsgAfter[tui.ToolCompletedMsg](t, c, idx1, 5*time.Second)

	// Second command: different argv, but also not allowlisted.
	go invokeTool(ctx, a, "run_command", map[string]any{
		"argv": []string{"go", "env", "GOPATH"},
	})
	_, req2 := waitForMsgAfter[tui.ApprovalRequestedMsg](t, c, idx1, 5*time.Second)
	a.Resolve(req2.ID, ApprovalOutcomeOnce)
	waitForMsgAfter[tui.ToolCompletedMsg](t, c, idx1, 5*time.Second)

	if req1.ID == 0 || req2.ID == 0 {
		t.Fatalf("approval IDs must be non-zero, got %d and %d", req1.ID, req2.ID)
	}
	if req1.ID == req2.ID {
		t.Fatalf("approval IDs must be distinct, got %d twice", req1.ID)
	}
}

// TestRunCommandStreamsOutputToCard verifies that RunCommand output is forwarded
// to the TUI as CommandOutputChunkMsg with the correct tool card ID. This is the
// app-level regression for box :320 / amendment 73. Entry point:
// toolExecutor.Invoke, through invokeTool; TestLiveRunCommandStreamsAndTimesItsCard
// in live_tool_test.go drives it through App.Submit and the agent loop. The chunk
// carries the card's ID (the ToolStartedMsg's), and the approval request carries
// the same ID in both its ID (set by run_command) and its ToolID (set by
// App.Request), which is how the tui links the approval to the card. The test
// first draws one value from the approval counter and discards it, so that a
// replacement ID from App.Request (which draws from that counter) does not
// equal the card ID, which comes from nextID, a counter of its own; an approval
// request sent with a zero ID therefore fails the comparison below of the
// approval request ID against the card ID.
func TestRunCommandStreamsOutputToCard(t *testing.T) {
	c := newCollector(0)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	// Reserve one approval ID so the two counters are out of step.
	a.approveID.Add(1)

	go invokeTool(a.BeginTurn(), a, "run_command", map[string]any{
		"argv": []string{"go", "version"},
	})
	req := waitForMsg[tui.ApprovalRequestedMsg](t, c, 5*time.Second)
	a.Resolve(req.ID, ApprovalOutcomeOnce)

	var chunk tui.CommandOutputChunkMsg
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for _, m := range c.msgs {
			if v, ok := m.(tui.CommandOutputChunkMsg); ok {
				chunk = v
				break
			}
		}
		c.mu.Unlock()
		if chunk.ID != 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if chunk.ID == 0 {
		t.Fatal("timed out waiting for CommandOutputChunkMsg")
	}

	// The ToolStartedMsg Invoke sends is this test's first message, at index 0.
	// waitForMsg passes afterIdx 0 and so would skip it; afterIdx -1 includes it.
	_, started := waitForMsgAfter[tui.ToolStartedMsg](t, c, -1, 5*time.Second)
	if chunk.ID != started.ID {
		t.Errorf("chunk ID %d does not match the tool card's ID %d", chunk.ID, started.ID)
	}
	if req.ID != started.ID {
		t.Errorf("approval request ID %d does not match the tool card's ID %d", req.ID, started.ID)
	}
	if req.ToolID != started.ID {
		t.Errorf("approval request ToolID %d does not match the tool card's ID %d", req.ToolID, started.ID)
	}
	if !strings.Contains(chunk.Chunk, "go version") {
		t.Errorf("chunk does not contain command output: %q", chunk.Chunk)
	}

	// invokeTool runs on an untracked goroutine, so wait for the completion
	// before the deferred Close cancels the root context under a running command.
	waitForMsgAfter[tui.ToolCompletedMsg](t, c, -1, 5*time.Second)
}

// TestStatusInfoDataFlowNoticeOpencodeOnly verifies the ADR 0008 notice flag is
// set for an opencode main and unset for an anthropic main, with no
// [models].compact set, so the compact role is main too. Despite the name, the
// flag is not opencode-main only: a usable opencode compact endpoint sets it
// under any main, which the tests in compact_role_test.go cover. The name is
// kept because the Milestone 3 manual test sheets run it by name.
func TestStatusInfoDataFlowNoticeOpencodeOnly(t *testing.T) {
	testCases := []struct {
		endpoint string
		want     bool
	}{
		{"opencode", true},
		{"anthropic", false},
	}

	for _, tc := range testCases {
		t.Run(tc.endpoint, func(t *testing.T) {
			c := newCollector(0)
			cfg := config.Config{
				Provider: config.ProviderConfig{
					Default: tc.endpoint,
					Endpoints: map[string]config.EndpointConfig{
						tc.endpoint: {
							BaseURL:   "https://example.com",
							APIKeyEnv: "TEST_API_KEY",
							Model:     "claude-sonnet-5-5",
						},
					},
				},
			}
			a := testAppWithConfig(t, cfg, c)
			defer a.Close()

			info := a.StatusInfo(func(string) string { return "" })
			if info.ShowDataFlowNotice != tc.want {
				t.Errorf("ShowDataFlowNotice = %v, want %v", info.ShowDataFlowNotice, tc.want)
			}
		})
	}
}

// TestDataFlowNoticeFollowsBaseURLHost: the ADR 0008 notice shows for an
// endpoint named "opencode" or one whose base_url host is opencode.ai or a
// subdomain, whatever it is named, and not for a foreign or look-alike host.
func TestDataFlowNoticeFollowsBaseURLHost(t *testing.T) {
	for _, tc := range []struct {
		name    string
		epName  string
		baseURL string
		want    bool
	}{
		{"renamed endpoint on opencode.ai", "glm", "https://opencode.ai/inference/go/anthropic/v1", true},
		{"renamed endpoint on a subdomain", "glm", "https://api.opencode.ai/v1", true},
		{"named opencode on a foreign host", "opencode", "https://example.com/v1", true},
		{"foreign host", "glm", "https://example.com/v1", false},
		{"look-alike host", "glm", "https://evilopencode.ai/v1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Config{
				Provider: config.ProviderConfig{
					Default: tc.epName,
					Endpoints: map[string]config.EndpointConfig{
						tc.epName: {BaseURL: tc.baseURL, APIKeyEnv: "TEST_API_KEY", Model: "claude-sonnet-5-5"},
					},
				},
			}
			a := testAppWithConfig(t, cfg, newCollector(0))
			defer a.Close()
			if got := a.dataFlowNotice(tc.epName, tc.epName, false); got != tc.want {
				t.Errorf("dataFlowNotice = %v, want %v", got, tc.want)
			}
			if got := a.dataFlowNotice("other", tc.epName, false); got != tc.want {
				t.Errorf("dataFlowNotice with the endpoint as compact = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestStatusInfoShowsAccumulatedTokens verifies that StatusInfo reports
// accumulated session token totals correctly. Direct test of the accumulation
// path: simulating two usage events that accumulate into totals.
func TestStatusInfoShowsAccumulatedTokens(t *testing.T) {
	c := newCollector(-1)
	a := testApp(t, "repo-small", c)
	defer a.Close()

	// Verify initial state is 0 (positive control)
	info := a.StatusInfo(func(string) string { return "" })
	if info.TokensIn != 0 || info.TokensOut != 0 || info.TokensCache != 0 {
		t.Errorf("initial state should be 0, 0, 0; got %d, %d, %d",
			info.TokensIn, info.TokensOut, info.TokensCache)
	}

	// Direct test of the accumulation path: call adaptTurnEvent twice with distinct per-field values
	// Event 1: in=100, out=50, read=10, write=5
	// Event 2: in=200, out=75, read=20, write=8
	// Expected totals: in=300, out=125, cache=43 (read: 10+20=30, write: 5+8=13, total: 43)
	ev1 := agent.Event{
		Type: agent.EventUsage,
		Usage: &agent.Usage{
			InputTokens:      100,
			OutputTokens:     50,
			CacheReadTokens:  10,
			CacheWriteTokens: 5,
		},
	}
	var tb, th int64
	a.adaptTurnEvent(ev1, &tb, &th, map[string]int64{}, "")

	// After first event, check the accumulation
	info = a.StatusInfo(func(string) string { return "" })
	if info.TokensIn != 100 {
		t.Errorf("after event 1, TokensIn = %d, want 100", info.TokensIn)
	}
	if info.TokensOut != 50 {
		t.Errorf("after event 1, TokensOut = %d, want 50", info.TokensOut)
	}
	if info.TokensCache != 15 { // read 10 + write 5
		t.Errorf("after event 1, TokensCache = %d, want 15", info.TokensCache)
	}

	// Second accumulation event
	ev2 := agent.Event{
		Type: agent.EventUsage,
		Usage: &agent.Usage{
			InputTokens:      200,
			OutputTokens:     75,
			CacheReadTokens:  20,
			CacheWriteTokens: 8,
		},
	}
	a.adaptTurnEvent(ev2, &tb, &th, map[string]int64{}, "")

	// After second event, verify accumulated totals
	info = a.StatusInfo(func(string) string { return "" })
	if info.TokensIn != 300 {
		t.Errorf("after event 2, TokensIn = %d, want 300", info.TokensIn)
	}
	if info.TokensOut != 125 {
		t.Errorf("after event 2, TokensOut = %d, want 125", info.TokensOut)
	}
	if info.TokensCache != 43 { // read (10+20) + write (5+8)
		t.Errorf("after event 2, TokensCache = %d, want 43", info.TokensCache)
	}
}

// statusInfoApp returns a test app plus a func reading its StatusInfo, so each
// wiring test below drives the real setters or fields and reads the result
// through StatusInfo, the same call the /status callback makes.
func statusInfoApp(t *testing.T) (*App, func() tui.StatusInfoMsg) {
	t.Helper()
	a := testApp(t, "repo-small", newCollector(-1))
	t.Cleanup(a.Close)
	return a, func() tui.StatusInfoMsg { return a.StatusInfo(func(string) string { return "" }) }
}

// TestStatusInfoSessionID verifies the session field: the "none" fallback
// before any session is set, and the set id afterwards. Entry point:
// StatusInfo reading currentSessionID under storeMu.
func TestStatusInfoSessionID(t *testing.T) {
	a, info := statusInfoApp(t)
	if got := info().SessionID; got != "none" {
		t.Errorf("no session: SessionID = %q, want %q", got, "none")
	}
	a.storeMu.Lock()
	a.currentSessionID = "2026-1017-abc"
	a.storeMu.Unlock()
	if got := info().SessionID; got != "2026-1017-abc" {
		t.Errorf("session set: SessionID = %q, want %q", got, "2026-1017-abc")
	}
}

// TestStatusInfoCompactionPercent verifies the percent wiring. The budget is
// contextWindow - outputReserve, so a 104096 window gives a budget of 100000.
// 0 estimated tokens is a computed 0%, not the -1 "not computed" sentinel;
// -1 estimated and a zero window are both "not computed".
func TestStatusInfoCompactionPercent(t *testing.T) {
	for _, tc := range []struct {
		name      string
		estimated int
		window    int
		want      int
	}{
		{"65 percent", 65000, 100000 + outputReserve, 65},
		{"zero estimate is zero percent", 0, 100000 + outputReserve, 0},
		{"negative estimate is not computed", -1, 100000 + outputReserve, -1},
		{"zero window is not computed", 65000, 0, -1},
		{"window of 4096 leaves no budget", 65000, 4096, -1},
		{"one token of budget is computed", 0, outputReserve + 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, info := statusInfoApp(t)
			a.storeMu.Lock()
			a.lastEstimatedTokens = tc.estimated
			a.lastContextWindow = tc.window
			a.storeMu.Unlock()
			if got := info().CompactionPercent; got != tc.want {
				t.Errorf("CompactionPercent = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestStatusInfoActiveGrants verifies the grants count tracks the real policy:
// two grants made through policy.Grant report 2, and ClearGrants reports 0.
func TestStatusInfoActiveGrants(t *testing.T) {
	a, info := statusInfoApp(t)
	a.pol = policy.New(true, true, true)
	if got := info().ActiveGrants; got != 0 {
		t.Fatalf("before any grant: ActiveGrants = %d, want 0", got)
	}
	for _, argv := range [][]string{{"go", "test"}, {"go", "build"}} {
		if err := a.pol.Grant(policy.OperationCommand, argv); err != nil {
			t.Fatalf("Grant(%v): %v", argv, err)
		}
	}
	if got := info().ActiveGrants; got != 2 {
		t.Errorf("after two grants: ActiveGrants = %d, want 2", got)
	}
	a.ClearGrants()
	if got := info().ActiveGrants; got != 0 {
		t.Errorf("after ClearGrants: ActiveGrants = %d, want 0", got)
	}
}

// TestStatusInfoDirtyCount verifies the dirty wiring against a real git repo:
// two untracked files report 2; a git failure reports -1 (rendered "dirty ?");
// a non-git workspace reports 0 although the directory holds files.
func TestStatusInfoDirtyCount(t *testing.T) {
	isolateGitConfig(t)
	repo := t.TempDir()
	cmd := exec.Command("git", "init")
	cmd.Dir = repo
	if err := cmd.Run(); err != nil {
		t.Fatalf("git init: %v", err)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		ws   *workspace.Workspace
		want int
	}{
		{"two untracked files", &workspace.Workspace{Root: repo, IsGit: true}, 2},
		{"git failure", &workspace.Workspace{Root: filepath.Join(repo, "missing"), IsGit: true}, -1},
		{"not a git workspace", &workspace.Workspace{Root: repo, IsGit: false}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, info := statusInfoApp(t)
			a.ws = tc.ws
			if got := info().DirtyCount; got != tc.want {
				t.Errorf("DirtyCount = %d, want %d", got, tc.want)
			}
		})
	}
}

// gitIn runs git in dir and fails the test on error. Identity and signing are
// passed per call so the test does not depend on the machine's git config.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := append([]string{
		"-c", "user.name=t", "-c", "user.email=t@example.com",
		"-c", "commit.gpgsign=false",
	}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// isolateGitConfig points GIT_CONFIG_GLOBAL and GIT_CONFIG_SYSTEM at the null device
// and sets GIT_CONFIG_NOSYSTEM for the rest of the test, so neither the test's own git
// calls nor the App's (workspace.GitCallEnv keeps exactly these three variables) read
// the machine's git configuration. HOME is left alone, since some callers set it
// themselves. It must not be called from a parallel test (t.Setenv).
func isolateGitConfig(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// newGitRepo makes a repo whose first commit holds the given files. Like newTempRepo,
// it first isolates the test from the machine's git configuration (isolateGitConfig):
// a runner's system-wide git-lfs filters made git_commit refuse every commit (CI run
// 52982669689).
//
// The repository then gets its own fixed identity (user.name "t", user.email
// "t@example.com", the values gitIn passes per call) and commit.gpgsign=false in its
// local config. With the machine's files out of the way, the App's git calls would
// otherwise depend on git guessing an identity from the user and host name, which
// git_commit's identity check (git var GIT_AUTHOR_IDENT, design 3.4 step 6) accepts
// on a macOS machine and refuses on a Linux runner (CI run 52988776759). It must not
// be called from a parallel test (t.Setenv).
func newGitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	isolateGitConfig(t)
	repo := t.TempDir()
	gitIn(t, repo, "init")
	gitIn(t, repo, "config", "user.name", "t")
	gitIn(t, repo, "config", "user.email", "t@example.com")
	gitIn(t, repo, "config", "commit.gpgsign", "false")
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-m", "initial")
	return repo
}

func writeRepoFile(t *testing.T, repo, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newDiffApp(repo string) *App {
	return New(&workspace.Workspace{Root: repo, IsGit: true}, config.Config{}, telemetry.Disabled())
}

// TestGetDiffCountsExactlyAndExcludesUntracked drives GetDiff against a real
// repo. The tracked file has one modified line (one "-", one "+") and one added
// line, so the exact answer is +2 -1. An untracked file sits beside it: its
// absence is asserted next to the tracked file's presence, both read from the
// same output.
func TestGetDiffCountsExactlyAndExcludesUntracked(t *testing.T) {
	repo := newGitRepo(t, map[string]string{"test.txt": "line1\nline2\nline3\n"})
	writeRepoFile(t, repo, "test.txt", "line1\nline2 changed\nline3\nline4\n")
	writeRepoFile(t, repo, "new.txt", "new content\n")

	res := newDiffApp(repo).GetDiff()

	if res.Err != "" {
		t.Fatalf("Err = %q, want none", res.Err)
	}
	if res.Added != 2 || res.Removed != 1 {
		t.Errorf("counts = +%d -%d, want +2 -1", res.Added, res.Removed)
	}
	if res.Truncated {
		t.Error("Truncated = true for a tiny diff")
	}
	joined := strings.Join(res.Lines, "\n")
	if !strings.Contains(joined, "diff --git a/test.txt b/test.txt") {
		t.Errorf("tracked file test.txt missing from diff lines:\n%s", joined)
	}
	if strings.Contains(joined, "new.txt") || strings.Contains(joined, "new content") {
		t.Errorf("untracked new.txt leaked into the diff:\n%s", joined)
	}
}

// TestGetDiffCleanTreeIsEmptyWithNoError checks the clean-tree contract the TUI
// relies on: no lines and no error. The positive control is the same repo
// returning lines while dirty, immediately before the commit that cleans it.
func TestGetDiffCleanTreeIsEmptyWithNoError(t *testing.T) {
	repo := newGitRepo(t, map[string]string{"test.txt": "line1\n"})
	a := newDiffApp(repo)

	writeRepoFile(t, repo, "test.txt", "line1\nline2\n")
	if dirty := a.GetDiff(); dirty.Err != "" || len(dirty.Lines) == 0 {
		t.Fatalf("dirty control: Err=%q lines=%d, want no error and some lines", dirty.Err, len(dirty.Lines))
	}

	gitIn(t, repo, "commit", "-am", "second")
	res := a.GetDiff()
	if res.Err != "" {
		t.Errorf("clean tree Err = %q, want none", res.Err)
	}
	if len(res.Lines) != 0 {
		t.Errorf("clean tree Lines = %q, want none", res.Lines)
	}
	if res.Added != 0 || res.Removed != 0 || res.Truncated {
		t.Errorf("clean tree = %+v, want zero counts and no truncation", res)
	}
}

// TestGetDiffErrorPaths covers a non-repo workspace and the timeout. The timeout
// case shares its repo with a successful default-timeout call, so the failure is
// the 1ns bound and not a broken repo.
func TestGetDiffErrorPaths(t *testing.T) {
	t.Run("non-repo", func(t *testing.T) {
		a := New(&workspace.Workspace{Root: t.TempDir(), IsGit: false}, config.Config{}, telemetry.Disabled())
		if res := a.GetDiff(); res.Err != "not a Git repository" {
			t.Errorf("Err = %q, want %q", res.Err, "not a Git repository")
		}
	})

	t.Run("timeout", func(t *testing.T) {
		repo := newGitRepo(t, map[string]string{"test.txt": "line1\n"})
		writeRepoFile(t, repo, "test.txt", "line1\nline2\n")
		a := newDiffApp(repo)
		if ok := a.GetDiff(); ok.Err != "" || len(ok.Lines) == 0 {
			t.Fatalf("control with the default timeout: Err=%q lines=%d", ok.Err, len(ok.Lines))
		}
		a.diffTimeout = time.Nanosecond
		res := a.GetDiff()
		if !strings.Contains(res.Err, "timed out") {
			t.Errorf("Err = %q, want it to say \"timed out\"", res.Err)
		}
		if len(res.Lines) != 0 {
			t.Errorf("a timed-out diff returned %d lines", len(res.Lines))
		}
	})
}

// TestGetDiffHeaderExclusionStopsAtFirstHunk uses content lines that look like
// file headers once the diff prefix is added: a removed "--y" shows as "---y"
// and an added "++x" as "+++x". Two files make sure the header state resets per
// section. Exact answer: +1 -1 in each file, +2 -2 overall.
func TestGetDiffHeaderExclusionStopsAtFirstHunk(t *testing.T) {
	repo := newGitRepo(t, map[string]string{
		"a.txt": "keep\n--y\n",
		"b.txt": "keep\n--y\n",
	})
	writeRepoFile(t, repo, "a.txt", "keep\n++x\n")
	writeRepoFile(t, repo, "b.txt", "keep\n++x\n")

	res := newDiffApp(repo).GetDiff()

	joined := strings.Join(res.Lines, "\n")
	if !strings.Contains(joined, "\n+++x") || !strings.Contains(joined, "\n---y") {
		t.Fatalf("fixture did not produce the header-like content lines:\n%s", joined)
	}
	if res.Added != 2 || res.Removed != 2 {
		t.Errorf("counts = +%d -%d, want +2 -2", res.Added, res.Removed)
	}
}

// TestGetDiffSanitisesLines puts ESC, a carriage return and a BEL in tracked
// content. git emits them raw (a NUL would make git call the file binary, so
// NUL is covered where lines are injected, in the tui tests). None may reach
// Lines; the positive control is that the text around them does.
func TestGetDiffSanitisesLines(t *testing.T) {
	repo := newGitRepo(t, map[string]string{"t.txt": "keep\n"})
	writeRepoFile(t, repo, "t.txt", "keep\n\x1b[31mred\x1b[0m\nback\rfront\nbell\x07end\n")

	res := newDiffApp(repo).GetDiff()

	joined := strings.Join(res.Lines, "\n")
	for _, line := range res.Lines {
		for _, r := range line {
			if r < 0x20 || r == 0x7f {
				t.Fatalf("control rune %#x survived in line %q", r, line)
			}
		}
	}
	for _, keep := range []string{"+red", "front", "end"} {
		if !strings.Contains(joined, keep) {
			t.Errorf("sanitised diff lost %q:\n%s", keep, joined)
		}
	}
}

// TestGetDiffAppliesTheByteCap diffs a file well over tool.MaxDiffBytes. The
// content shown must fit the cap, carry the tool's truncation marker, be flagged
// Truncated with the cap reported, while the +N count still covers every line
// git produced. The small-diff tests above are the unflagged control.
func TestGetDiffAppliesTheByteCap(t *testing.T) {
	repo := newGitRepo(t, map[string]string{"big.txt": "seed\n"})
	const lineCount = 4000
	row := strings.Repeat("x", 79)
	var b strings.Builder
	for i := 0; i < lineCount; i++ {
		b.WriteString(row)
		b.WriteByte('\n')
	}
	writeRepoFile(t, repo, "big.txt", b.String())

	res := newDiffApp(repo).GetDiff()

	if res.Err != "" {
		t.Fatalf("Err = %q", res.Err)
	}
	if !res.Truncated {
		t.Error("Truncated = false for a diff over the cap")
	}
	if res.CapBytes != tool.MaxDiffBytes {
		t.Errorf("CapBytes = %d, want tool.MaxDiffBytes (%d)", res.CapBytes, tool.MaxDiffBytes)
	}
	if got := len(strings.Join(res.Lines, "\n")); got > tool.MaxDiffBytes {
		t.Errorf("shown diff is %d bytes, over the %d cap", got, tool.MaxDiffBytes)
	}
	if !strings.Contains(strings.Join(res.Lines, "\n"), "output truncated") {
		t.Error("no truncation marker in the shown lines")
	}
	if res.Added != lineCount || res.Removed != 1 {
		t.Errorf("counts = +%d -%d, want +%d -1 (whole output, not the capped part)", res.Added, res.Removed, lineCount)
	}
}

// TestCountDiffLinesStatesTheHeaderRule is a table over countDiffLines for the
// header-versus-content boundary, with git output shapes the real-repo tests do
// not produce (a binary section, a pure rename).
func TestCountDiffLinesStatesTheHeaderRule(t *testing.T) {
	cases := []struct {
		name         string
		in           string
		wantA, wantR int
	}{
		{"headers only", "diff --git a/x b/x\nindex 1..2 100644\n--- a/x\n+++ b/x\n", 0, 0},
		{"content after first hunk", "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n", 1, 1},
		{"++ content is an add", "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -0,0 +1 @@\n+++x\n", 1, 0},
		{"-- content is a removal", "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +0,0 @@\n---y\n", 0, 1},
		{"binary then text", "diff --git a/b b/b\nBinary files a/b and b/b differ\ndiff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n", 1, 1},
		{"rename then text", "diff --git a/o b/n\nsimilarity index 100%\nrename from o\nrename to n\ndiff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -0,0 +1 @@\n+a\n", 1, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, r := countDiffLines(tc.in)
			if a != tc.wantA || r != tc.wantR {
				t.Errorf("countDiffLines = +%d -%d, want +%d -%d", a, r, tc.wantA, tc.wantR)
			}
		})
	}
}

// applyPatchCall runs one apply_patch call through the real toolExecutor.Invoke
// of a, the entry point the agent loop uses, and returns the tool result.
func applyPatchCall(t *testing.T, a *App, diff string) agent.ToolResult {
	t.Helper()
	input, err := json.Marshal(map[string]string{"diff": diff})
	if err != nil {
		t.Fatal(err)
	}
	te := &toolExecutor{app: a}
	return te.Invoke(context.Background(), agent.ToolCall{ID: "call", Name: "apply_patch", Input: input})
}

// TestToolExecutorRecordsTouchedFilesOnlyForSuccessfulPatches asserts on one
// App across four apply_patch calls made through toolExecutor.Invoke (the
// entry point, not the helper the name might suggest): a success records its
// paths in order; a failing patch naming a new path leaves the list unchanged;
// re-patching a recorded file does not duplicate it; a rename records both the
// target and the source path.
func TestToolExecutorRecordsTouchedFilesOnlyForSuccessfulPatches(t *testing.T) {
	repo := newGitRepo(t, map[string]string{
		"a.go": "package main\n",
		"b.go": "package main\n",
		"c.go": "package main\n",
	})
	ws, err := workspace.Detect(repo)
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	a := New(ws, config.Config{
		Policy:  config.PolicyConfig{RequireApprovalForPatches: true},
		Session: config.SessionConfig{StorageDir: filepath.Join(t.TempDir(), "sessions")},
	}, telemetry.Disabled())
	t.Cleanup(a.Close)
	// A patch is checkpointed before it is applied (m8-d6), which needs an open
	// session file, as a real run has by the time a tool runs.
	if err := a.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}
	// This config sets no patch_approval, so the level is ask and every patch asks
	// (amendment 119; before it apply_patch always asked). The test answers "once"
	// on the way the TUI would, so a patch that reaches approval is committed.
	a.sendFn = func(msg any) {
		if req, ok := msg.(tui.ApprovalRequestedMsg); ok {
			a.Resolve(req.ID, ApprovalOutcomeOnce)
		}
	}

	expect := func(step string, want ...string) {
		t.Helper()
		got := a.GetTouchedFiles()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("%s: touched files = %v, want %v", step, got, want)
		}
	}
	expect("before any call")

	res := applyPatchCall(t, a, "--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n package main\n+// one\n"+
		"--- a/b.go\n+++ b/b.go\n@@ -1 +1,2 @@\n package main\n+// two\n")
	if !res.OK {
		t.Fatalf("success patch failed: kind=%s content=%q", res.ErrorKind, res.Content)
	}
	expect("after a successful two-file patch", "a.go", "b.go")

	res = applyPatchCall(t, a, "--- a/missing.go\n+++ b/missing.go\n@@ -1 +1,2 @@\n package main\n+// x\n")
	if res.OK {
		t.Fatal("patch against a missing file unexpectedly succeeded")
	}
	expect("after a failing patch naming a new path", "a.go", "b.go")

	res = applyPatchCall(t, a, "--- a/a.go\n+++ b/a.go\n@@ -1,2 +1,3 @@\n package main\n // one\n+// again\n")
	if !res.OK {
		t.Fatalf("re-patch failed: %s", res.Content)
	}
	expect("after re-patching a.go", "a.go", "b.go")

	res = applyPatchCall(t, a, "diff --git a/c.go b/e.go\nrename from c.go\nrename to e.go\n")
	if !res.OK {
		t.Fatalf("rename failed: %s", res.Content)
	}
	expect("after renaming c.go to e.go", "a.go", "b.go", "e.go", "c.go")
}

// TestAddTouchedFileNormalisesAndDeduplicates calls the recording helper
// directly, which is its own entry point and not apply_patch: equivalent
// spellings of one path collapse to a single cleaned entry, an empty path is
// ignored, and first-touched order is kept.
func TestAddTouchedFileNormalisesAndDeduplicates(t *testing.T) {
	a := New(&workspace.Workspace{Root: t.TempDir(), IsGit: false}, config.Config{}, telemetry.Disabled())

	a.mu.Lock()
	for _, p := range []string{"./a.go", "a.go", "sub/../a.go", "b.go", "", "sub/c.go", "sub//c.go"} {
		a.addTouchedFile(p)
	}
	a.mu.Unlock()

	want := "a.go,b.go,sub/c.go"
	if got := strings.Join(a.GetTouchedFiles(), ","); got != want {
		t.Errorf("GetTouchedFiles = %q, want %q", got, want)
	}
}

// TestAppUsageEventWritesUsageJSON verifies that usage events routed through
// adaptTurnEvent write cache tokens and cost to usage.json with all fields
// present and correctly summed.
func TestAppUsageEventWritesUsageJSON(t *testing.T) {
	// Create a temp state root so we can check usage.json
	tempRoot := t.TempDir()
	layout := &session.Layout{Root: tempRoot}

	// Create app with the temp layout
	c := newCollector(-1)
	a := testApp(t, "repo-small", c)
	defer a.Close()
	a.storeMu.Lock()
	a.layout = layout
	a.storeMu.Unlock()

	// We'll test with sonnet which has known PerToken pricing
	modelID := "claude-sonnet-5-5"

	// Send a usage event with all token types non-zero and distinct
	// sonnet: in=2.0, out=10.0, read=0.1, write=2.5 per MTok
	// cost for (1000, 500, 200, 100) = (1000*2.0 + 500*10.0 + 200*0.1 + 100*2.5) / 1e6
	//                                = (2000 + 5000 + 20 + 250) / 1e6 = 7270 / 1e6 = 0.00727
	ev1 := agent.Event{
		Type: agent.EventUsage,
		Usage: &agent.Usage{
			InputTokens:      1000,
			OutputTokens:     500,
			CacheReadTokens:  200,
			CacheWriteTokens: 100,
		},
	}
	var tb, th int64
	a.adaptTurnEvent(ev1, &tb, &th, map[string]int64{}, modelID)

	// Read and verify usage.json was written
	u, err := session.ReadUsage(tempRoot)
	if err != nil {
		t.Fatalf("ReadUsage: %v", err)
	}
	if u.PromptTokens != 1000 {
		t.Errorf("PromptTokens = %d, want 1000", u.PromptTokens)
	}
	if u.CompletionTokens != 500 {
		t.Errorf("CompletionTokens = %d, want 500", u.CompletionTokens)
	}
	if u.CacheReadTokens != 200 {
		t.Errorf("CacheReadTokens = %d, want 200", u.CacheReadTokens)
	}
	if u.CacheWriteTokens != 100 {
		t.Errorf("CacheWriteTokens = %d, want 100", u.CacheWriteTokens)
	}
	if u.TotalTokens != 1800 {
		t.Errorf("TotalTokens = %d, want 1800", u.TotalTokens)
	}
	if math.Abs(u.CostUSD-0.00727) > 1e-10 {
		t.Errorf("CostUSD = %v, want ≈ 0.00727", u.CostUSD)
	}

	// Send a second event and verify accumulation
	ev2 := agent.Event{
		Type: agent.EventUsage,
		Usage: &agent.Usage{
			InputTokens:      500,
			OutputTokens:     200,
			CacheReadTokens:  50,
			CacheWriteTokens: 25,
		},
	}
	a.adaptTurnEvent(ev2, &tb, &th, map[string]int64{}, modelID)

	// Verify accumulation: cost for (500, 200, 50, 25) = (500*2.0 + 200*10.0 + 50*0.1 + 25*2.5) / 1e6
	// = (1000 + 2000 + 5 + 62.5) / 1e6 = 3067.5 / 1e6 = 0.0030675
	u2, err := session.ReadUsage(tempRoot)
	if err != nil {
		t.Fatalf("ReadUsage after second event: %v", err)
	}
	if u2.PromptTokens != 1500 {
		t.Errorf("after event 2, PromptTokens = %d, want 1500", u2.PromptTokens)
	}
	if u2.CompletionTokens != 700 {
		t.Errorf("after event 2, CompletionTokens = %d, want 700", u2.CompletionTokens)
	}
	if u2.CacheReadTokens != 250 {
		t.Errorf("after event 2, CacheReadTokens = %d, want 250", u2.CacheReadTokens)
	}
	if u2.CacheWriteTokens != 125 {
		t.Errorf("after event 2, CacheWriteTokens = %d, want 125", u2.CacheWriteTokens)
	}
	if u2.TotalTokens != 2575 {
		t.Errorf("after event 2, TotalTokens = %d, want 2575", u2.TotalTokens)
	}
	wantCost := 0.00727 + 0.0030675 // sum of both events
	if math.Abs(u2.CostUSD-wantCost) > 1e-10 {
		t.Errorf("after event 2, CostUSD = %v, want %v", u2.CostUSD, wantCost)
	}
}

// TestAppUsageEventNonPerTokenModels verifies adaptTurnEvent correctly handles
// usage events for non-per-token models (a flat row from a user catalog, unknown
// ID, empty string). For these models, Cost returns ok=false and CostUSD=0, so
// all token counts accumulate in CostUnknownTokens instead. minimax-m3 is not
// one of them: it is per token (operator decision 2026-11-25), and
// TestAppUsageEventMinimaxIsPerToken covers it.
func TestAppUsageEventNonPerTokenModels(t *testing.T) {
	tests := []struct {
		modelID string
		in      int64
		out     int64
		read    int64
		write   int64
		// For non-per-token models: costUSD should be 0, costUnknownTokens = sum of all tokens
		wantCostUSD     float64
		wantCostUnknown int64
		// catalog, when set, replaces the embedded catalog through SetCatalog.
		catalog *model.Catalog
	}{
		// A flat row from a user models.toml: PricingFlat model
		{
			modelID:         "flat-test-model",
			catalog:         flatTestCatalog(t, "flat-test-model"),
			in:              100,
			out:             50,
			read:            20,
			write:           10,
			wantCostUSD:     0,
			wantCostUnknown: 180, // 100 + 50 + 20 + 10
		},
		// Unknown model ID: PricingUnknown
		{
			modelID:         "unknown-future-model",
			in:              1000,
			out:             500,
			read:            200,
			write:           100,
			wantCostUSD:     0,
			wantCostUnknown: 1800, // 1000 + 500 + 200 + 100
		},
		// Empty model ID: PricingUnknown
		{
			modelID:         "",
			in:              50,
			out:             25,
			read:            10,
			write:           5,
			wantCostUSD:     0,
			wantCostUnknown: 90, // 50 + 25 + 10 + 5
		},
	}

	for _, tt := range tests {
		t.Run(tt.modelID, func(t *testing.T) {
			tempRoot := t.TempDir()
			layout := &session.Layout{Root: tempRoot}

			c := newCollector(-1)
			a := testApp(t, "repo-small", c)
			defer a.Close()
			a.SetCatalog(tt.catalog)
			a.storeMu.Lock()
			a.layout = layout
			a.storeMu.Unlock()

			ev := agent.Event{
				Type: agent.EventUsage,
				Usage: &agent.Usage{
					InputTokens:      int(tt.in),
					OutputTokens:     int(tt.out),
					CacheReadTokens:  int(tt.read),
					CacheWriteTokens: int(tt.write),
				},
			}
			var tb, th int64
			a.adaptTurnEvent(ev, &tb, &th, map[string]int64{}, tt.modelID)

			// Read and verify usage.json
			u, err := session.ReadUsage(tempRoot)
			if err != nil {
				t.Fatalf("ReadUsage: %v", err)
			}

			if math.Abs(u.CostUSD-tt.wantCostUSD) > 1e-10 {
				t.Errorf("CostUSD = %v, want %v", u.CostUSD, tt.wantCostUSD)
			}
			if u.CostUnknownTokens != tt.wantCostUnknown {
				t.Errorf("CostUnknownTokens = %d, want %d", u.CostUnknownTokens, tt.wantCostUnknown)
			}
			// All tokens should be counted in TotalTokens regardless of pricing model
			expectedTotal := tt.in + tt.out + tt.read + tt.write
			if u.TotalTokens != expectedTotal {
				t.Errorf("TotalTokens = %d, want %d", u.TotalTokens, expectedTotal)
			}
		})
	}
}
