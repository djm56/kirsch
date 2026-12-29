package app

// Tests of the hook host's contexts, its exit and /new orders, the Close wait, the
// one-warning rule, the payload goldens and the exit facts (milestone 8.5, m85-d4:
// D3, D3a, D4, D6, D7), in the names of the Test plan. The host's fake runner
// (hkEnv.fakeRun) is the default; the tests that say "real" run the scripts of
// testdata/hooks through the real runner (useRealRunner), the end-to-end half.
//
// Parts of a Test plan entry that belong to m85-d5 (session_start) or m85-d6 (the
// read-only latch, the refused-session latch, `block`) are not tested here; each
// test says which part it leaves out.
//
// Timing: no test relies on a sleep for a positive result. A negative check (a
// call that must not have returned yet, a marker that must never appear) states
// its margin where it is made. Margins come from the mechanism: a hook that
// sleeps cannot return before its sleep ends, and a wait with a stuck in-flight
// count cannot return before its bound.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/hook"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
)

// hkJSONString returns s as a JSON string literal, quotes included.
func hkJSONString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic("hkJSONString: " + err.Error())
	}
	return string(b)
}

// hkModuleRoot walks up from the test's working directory to the directory that
// holds go.mod, where testdata/hooks lives.
func hkModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

// hkScriptHook is the configuration of a hook that runs a fake hook of
// testdata/hooks through sh, so it needs no executable bit, with args after it.
func hkScriptHook(t *testing.T, name, ev string, timeout time.Duration, script string, args ...string) config.HookConfig {
	t.Helper()
	hc := hkHook(name, ev)
	hc.Timeout = timeout
	hc.Run = append([]string{"sh", filepath.Join(hkModuleRoot(t), "testdata", "hooks", script)}, args...)
	return hc
}

// useRealRunner makes the host run hooks through the real runner, with only PATH
// in the environment it passes (the runner adds KIRSCH_EVENT and
// KIRSCH_SESSION_ID itself), instead of the fake.
func (e *hkEnv) useRealRunner() {
	e.hooks.run = hook.Run
	e.hooks.environ = func() []string { return []string{"PATH=" + os.Getenv("PATH")} }
}

// hkTrace returns the lines of a trace.sh file, nil when it does not exist yet.
func hkTrace(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- a path in the test's own temp dir
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read trace: %v", err)
	}
	text := strings.TrimSpace(string(b))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// hookRunning reports whether the frontend has been told a hook started.
func (e *hkEnv) hookRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, m := range e.msgs {
		if a, ok := m.(event.Activity); ok && a.Active {
			return true
		}
	}
	return false
}

// sessionFileCount is the number of session files under the env's storage.
func (e *hkEnv) sessionFileCount(t *testing.T) int {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(e.storage, "*", "*.jsonl"))
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	return len(matches)
}

// hkLineErrors returns the error text of each hook_ran line, in order.
func hkLineErrors(lines []map[string]any) []string {
	var out []string
	for _, l := range lines {
		s, _ := l["error"].(string)
		out = append(out, s)
	}
	return out
}

// cancelledResult is what a fake hook returns when its context ends.
func cancelledResult(ctx context.Context) hook.Result {
	return hook.Result{ExitCode: -1, Failure: hook.FailCancelled, Err: ctx.Err()}
}

// ---- Hook context (D6, C1) --------------------------------------------------------

// TestToolHookRunsAfterTurnCancel: cancel the turn while run_command runs. The
// command_finished hook still runs once, with exit_code -1 and a live context, and
// a warn hook that exits 0 produces no warning (it would, as `cancelled`, if the
// hook were given the turn's context). The command is a real process.
func TestToolHookRunsAfterTurnCancel(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("cf", hook.EventCommandFinished))
	var seen error
	e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
		seen = ctx.Err() // read after the tool call returns, which orders it
		return hkOK()
	}
	marker := filepath.Join(t.TempDir(), "started")
	turn := e.BeginTurn()
	done := make(chan agent.ToolResult, 1)
	go func() {
		done <- e.runCommandCall(turn, "sh", "-c", `touch "$1"; exec sleep 30`, "sh", marker)
	}()
	hkUntil(t, "the command to start", func() bool { _, err := os.Stat(marker); return err == nil })
	e.CancelTurn()
	<-done

	calls := e.callsFor(hook.EventCommandFinished)
	if len(calls) != 1 {
		t.Fatalf("command_finished ran %d times, want 1", len(calls))
	}
	if got := calls[0].decode(t)["exit_code"]; got != float64(-1) {
		t.Errorf("exit_code = %v, want -1 for a cancelled command", got)
	}
	if seen != nil {
		t.Errorf("the hook's context was done when it started: %v", seen)
	}
	lines := e.hookLines(t, e.sessionID())
	if len(lines) != 1 || lines[0]["exit_code"] != float64(0) || lines[0]["error"] != nil {
		t.Errorf("hook_ran lines = %v, want one clean run", lines)
	}
	if got := e.noticeTexts(t); len(got) != 0 {
		t.Errorf("a turn cancel showed warnings: %v", got)
	}
}

// cancelTurnTool stands in for apply_patch: it cancels the turn as the patch
// lands, then reports success, so the executor reaches its fire site with a turn
// context that is already done. (The real tool refuses a context that is done
// before it starts, and has no later point a test can cancel at.)
type cancelTurnTool struct{ cancel func() }

func (cancelTurnTool) Name() string            { return "apply_patch" }
func (cancelTurnTool) Description() string     { return "test double" }
func (cancelTurnTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (c cancelTurnTool) Invoke(context.Context, json.RawMessage) tool.Result {
	c.cancel()
	return tool.Result{OK: true, Content: "applied"}
}

// TestPatchHookRunsWithDoneTurnCtx: patch_applied still runs, under a live
// context, when the turn's context is already done by the time the tool returns.
func TestPatchHookRunsWithDoneTurnCtx(t *testing.T) {
	e := newHKEnv(t, "edits", hkHook("pa", hook.EventPatchApplied))
	var seen error
	e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
		seen = ctx.Err()
		return hkOK()
	}
	turn := e.BeginTurn()
	e.reg.Register(cancelTurnTool{cancel: e.CancelTurn})
	res := invokeTool(turn, e.App, "apply_patch", map[string]any{"diff": modifyA})
	if !res.OK {
		t.Fatalf("the patch call failed: %s", res.Content)
	}
	if turn.Err() == nil {
		t.Fatal("control: the turn context was not cancelled")
	}
	if n := len(e.callsFor(hook.EventPatchApplied)); n != 1 {
		t.Fatalf("patch_applied ran %d times, want 1", n)
	}
	if seen != nil {
		t.Errorf("the hook's context was done when it started: %v", seen)
	}
	if lines := e.hookLines(t, e.sessionID()); len(lines) != 1 || lines[0]["error"] != nil {
		t.Errorf("hook_ran lines = %v, want one clean run", lines)
	}
}

// TestHookFailsOnRootCancel: cancelling the root context during a tool-side hook
// is a `cancelled` failure, recorded as such.
func TestHookFailsOnRootCancel(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("pa", hook.EventPatchApplied))
	started := make(chan struct{})
	e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
		close(started)
		<-ctx.Done()
		return cancelledResult(ctx)
	}
	done := make(chan agent.ToolResult, 1)
	go func() {
		done <- invokeTool(context.Background(), e.App, "apply_patch", map[string]any{"diff": modifyA})
	}()
	<-started
	e.CancelRoot()
	<-done
	lines := e.hookLines(t, e.sessionID())
	if len(lines) != 1 || lines[0]["exit_code"] != float64(-1) {
		t.Fatalf("hook_ran lines = %v, want one failed run", lines)
	}
	if msg, _ := lines[0]["error"].(string); !strings.HasPrefix(msg, "cancelled") {
		t.Errorf("error = %q, want cancelled", msg)
	}
}

// TestHookTimeoutIndependentOfTurn: the hook's own timeout, not a turn cancel,
// ends a slow tool-side hook. A real hook sleeps past its 1 s timeout; the turn is
// cancelled while it runs; the line says `timed out after 1s`, not `cancelled`,
// and the run lasted about the timeout, not the moment of the cancel. The lower
// bound is 800 ms of the 1 s: the runner starts the timeout just before the
// process, so a hook cannot be timed out earlier than that.
func TestHookTimeoutIndependentOfTurn(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	e := newHKEnv(t, "edits", hkScriptHook(t, "slow", hook.EventPatchApplied, time.Second, "sleep.sh", marker))
	e.useRealRunner()
	turn := e.BeginTurn()
	done := make(chan agent.ToolResult, 1)
	go func() { done <- invokeTool(turn, e.App, "apply_patch", map[string]any{"diff": modifyA}) }()
	hkUntil(t, "the hook to start", e.hookRunning)
	e.CancelTurn()
	if res := <-done; !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	lines := e.hookLines(t, e.sessionID())
	if len(lines) != 1 {
		t.Fatalf("hook_ran lines = %v", lines)
	}
	if msg, _ := lines[0]["error"].(string); !strings.HasPrefix(msg, "timed out after 1s") {
		t.Errorf("error = %q, want `timed out after 1s` (the turn cancel must not end the hook)", msg)
	}
	if d, _ := lines[0]["duration_ms"].(float64); d < 800 {
		t.Errorf("duration_ms = %v, want about the 1 s timeout", d)
	}
}

// ---- Exit order (D3, N3) -----------------------------------------------------------

// TestEndSessionWaitBounded: EndSession's wait for in-flight turns is endGrace,
// not unbounded, and the end hooks still run after it under a live root context.
// endGrace is set to 300 ms through the host's field (the plan's 2 s is its
// default); a stuck in-flight count makes the wait last exactly its bound, so
// 300 ms is a hard lower bound, and 5 s is the generous upper one.
func TestEndSessionWaitBounded(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	e.hooks.endGrace = 300 * time.Millisecond
	var seen error
	e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
		seen = ctx.Err()
		return hkOK()
	}
	e.inFlight.Add(1) // a turn that never ends within the test
	defer e.inFlight.Done()

	began := time.Now()
	e.EndSession(context.Background(), EndReasonExit)
	elapsed := time.Since(began)
	if elapsed < 300*time.Millisecond {
		t.Errorf("EndSession took %v, less than endGrace: it did not wait for the in-flight turn", elapsed)
	}
	if elapsed > 5*time.Second {
		t.Errorf("EndSession took %v: the in-flight wait is not bounded", elapsed)
	}
	if n := len(e.callsFor(hook.EventSessionEnd)); n != 1 {
		t.Fatalf("session_end ran %d times, want 1", n)
	}
	if seen != nil || e.rootCtx.Err() != nil {
		t.Errorf("a context was done while the end hooks ran: hook %v, root %v", seen, e.rootCtx.Err())
	}
}

// TestEndSessionDeadlineBuiltAtStep8 (H40, the regression guard): the session_end
// deadline is built just before the first hook (step 8), so the waits before it
// cannot eat into the hooks' timeouts. Two parts.
//
// (1) No timing: the fake runner records the deadline of its context. Step 5 is
// held for the whole endGrace (500 ms, a stuck in-flight count), so a deadline
// built at step 8 is at least tCall + endGrace + endHookBound, where tCall was read
// before the call; one built when EndSession was called is that far earlier, by the
// whole hold, unless 500 ms passed between the two reads of the clock.
//
// (2) A real hook: slack zero, endGrace and the hold 1.5 s, a 2 s timeout, a hook
// that sleeps 1.5 s. Built at step 8: 2.5 s from then, the hook completes. Built
// at call time: 1 s left, the hook is cut. The hook sleeps 500 ms under its own
// timeout because the runner starts that timeout before the process starts.
func TestEndSessionDeadlineBuiltAtStep8(t *testing.T) {
	t.Run("deadline", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
		e.hooks.endGrace = 500 * time.Millisecond
		var deadline time.Time
		var ok bool
		e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
			deadline, ok = ctx.Deadline()
			return hkOK()
		}
		e.inFlight.Add(1)
		defer e.inFlight.Done()

		tCall := time.Now()
		e.EndSession(context.Background(), EndReasonExit)
		if !ok {
			t.Fatal("the session_end hook's context has no deadline")
		}
		if got, want := deadline.Sub(tCall), e.hooks.endGrace+e.hooks.endHookBound(); got < want {
			t.Errorf("deadline is %v after the call, want at least %v: it was built before step 5's wait", got, want)
		}
	})

	t.Run("a real hook", func(t *testing.T) {
		se := hkHook("se", hook.EventSessionEnd)
		se.Timeout = 2 * time.Second
		se.Run = []string{"sh", "-c", "sleep 1.5"}
		e := newHKEnv(t, "ask", se)
		e.useRealRunner()
		e.hooks.endSlack = 0
		e.hooks.endGrace = 1500 * time.Millisecond
		e.inFlight.Add(1)
		defer e.inFlight.Done()

		e.EndSession(context.Background(), EndReasonExit)
		lines := e.hookLines(t, e.sessionID())
		if len(lines) != 1 || lines[0]["exit_code"] != float64(0) || lines[0]["error"] != nil {
			t.Errorf("hook_ran lines = %v, want one clean run (a deadline built at call time cuts the hook)", lines)
		}
	})
}

// TestNoToolHookAfterSessionEnd (N3, real hooks): quit while a run_command's
// command_finished hook is in flight. The hooks append to one file: the cut hook's
// start line, then session_end's, which is last, and nothing starts after it; a
// tool call that arrives later is refused. The cut hook is recorded `cancelled`
// and no warning is shown, since a quit has begun.
func TestNoToolHookAfterSessionEnd(t *testing.T) {
	trace := filepath.Join(t.TempDir(), "trace")
	e := newHKEnv(t, "ask",
		hkScriptHook(t, "cf", hook.EventCommandFinished, 20*time.Second, "trace.sh", trace, "30"),
		hkScriptHook(t, "se", hook.EventSessionEnd, 5*time.Second, "trace.sh", trace))
	e.useRealRunner()
	id := e.sessionID()
	sess := e.currentHookSession()

	done := make(chan agent.ToolResult, 1)
	go func() { done <- e.runCommandCall(context.Background(), "echo", "hi") }()
	hkUntil(t, "the command_finished hook to start", func() bool { return len(hkTrace(t, trace)) == 1 })

	e.EndSession(context.Background(), EndReasonExit)
	<-done

	want := []string{hook.EventCommandFinished + " " + id, hook.EventSessionEnd + " " + id}
	if got := hkTrace(t, trace); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("hooks started in order %v, want %v (session_end last)", got, want)
	}
	lines := e.hookLines(t, id)
	if len(lines) != 2 || lines[0]["event"] != hook.EventCommandFinished || lines[1]["event"] != hook.EventSessionEnd {
		t.Fatalf("hook_ran lines = %v", lines)
	}
	if msg, _ := lines[0]["error"].(string); !strings.HasPrefix(msg, "cancelled") {
		t.Errorf("the cut hook's error = %q, want cancelled", msg)
	}
	if got := e.noticeTexts(t); len(got) != 0 {
		t.Errorf("a quit showed warnings: %v", got)
	}

	late := invokeTool(withHookSession(context.Background(), sess), e.App, "run_command", map[string]any{"argv": []string{"echo", "late"}})
	if late.OK {
		t.Error("a tool call after the session ended ran")
	}
	if got := hkTrace(t, trace); len(got) != 2 {
		t.Errorf("a hook started after session_end: %v", got)
	}
}

// TestNoToolHookAfterSessionEndOnNew: as TestNoToolHookAfterSessionEnd, for /new
// (real hooks). /new while a command_finished hook sleeps 1 s waits for it (its
// 5 s timeout is the straggler bound's), then fires the old session's session_end
// with reason new; the trace holds the tool hook then session_end, both with the
// old id, and a tool call of the old session that arrives after is refused and
// starts nothing. The new session's file holds no hook line. (There is no `closing`
// flag on /new: D3a alone keeps session_end last.)
func TestNoToolHookAfterSessionEndOnNew(t *testing.T) {
	trace := filepath.Join(t.TempDir(), "trace")
	e := newHKEnv(t, "ask",
		hkScriptHook(t, "cf", hook.EventCommandFinished, 5*time.Second, "trace.sh", trace, "1"),
		hkScriptHook(t, "se", hook.EventSessionEnd, 5*time.Second, "trace.sh", trace))
	e.useRealRunner()
	oldID := e.sessionID()
	oldSess := e.currentHookSession()

	done := make(chan agent.ToolResult, 1)
	go func() { done <- e.runCommandCall(context.Background(), "echo", "hi") }()
	hkUntil(t, "the command_finished hook to start", func() bool { return len(hkTrace(t, trace)) == 1 })

	if err := e.NewSession(func(string) string { return "" }); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	<-done

	want := []string{hook.EventCommandFinished + " " + oldID, hook.EventSessionEnd + " " + oldID}
	if got := hkTrace(t, trace); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("hooks started in order %v, want %v (session_end last, old id)", got, want)
	}
	old := e.hookLines(t, oldID)
	if len(old) != 2 || old[0]["event"] != hook.EventCommandFinished || old[0]["error"] != nil || old[1]["event"] != hook.EventSessionEnd {
		t.Errorf("old session's hook_ran lines = %v", old)
	}
	if newID := e.sessionID(); newID == oldID {
		t.Fatal("NewSession did not install a new session")
	} else if lines := e.hookLines(t, newID); len(lines) != 0 {
		t.Errorf("the new session's file holds hook lines: %v", lines)
	}

	late := invokeTool(withHookSession(context.Background(), oldSess), e.App, "run_command", map[string]any{"argv": []string{"echo", "late"}})
	if late.OK {
		t.Error("a tool call of the replaced session ran")
	}
	if got := hkTrace(t, trace); len(got) != 2 {
		t.Errorf("a hook started after session_end: %v", got)
	}
}

// TestEndSessionCancelsToolHook (real hook, the cut): a tool-side hook still
// running at /quit is killed with its process group and recorded `cancelled`, with
// no warning. The hook's background child would create a marker 1 s after the hook
// started; the check is made 1.5 s after the kill, so a child the kill missed would
// have written it by then.
func TestEndSessionCancelsToolHook(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	e := newHKEnv(t, "ask", hkScriptHook(t, "cf", hook.EventCommandFinished, 30*time.Second, "sleep.sh", marker))
	e.useRealRunner()
	done := make(chan agent.ToolResult, 1)
	go func() { done <- e.runCommandCall(context.Background(), "echo", "hi") }()
	hkUntil(t, "the hook to start", e.hookRunning)

	e.EndSession(context.Background(), EndReasonExit)
	<-done

	lines := e.hookLines(t, e.sessionID())
	if len(lines) != 1 || lines[0]["exit_code"] != float64(-1) {
		t.Fatalf("hook_ran lines = %v, want one killed run", lines)
	}
	if msg, _ := lines[0]["error"].(string); !strings.HasPrefix(msg, "cancelled") {
		t.Errorf("error = %q, want cancelled", msg)
	}
	if got := e.noticeTexts(t); len(got) != 0 {
		t.Errorf("a quit showed warnings: %v", got)
	}
	// The no-latch half of the Test plan entry is m85-d6's: there is no latch yet.
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Lstat(marker); err == nil {
		t.Error("the hook's background child survived the kill and wrote its marker")
	}
}

// TestNoSessionEndAfterNewSessionGaveUp: a quit lands while /new waits for a
// straggler's hook (D3a). NewSession returns errAppClosing without firing
// session_end, installs nothing, and EndSession fires exactly one session_end, for
// the old session, with the quit's reason.
func TestNoSessionEndAfterNewSessionGaveUp(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("pa", hook.EventPatchApplied), hkHook("se", hook.EventSessionEnd))
	oldID := e.sessionID()
	oldSess := e.currentHookSession()
	started := make(chan struct{})
	e.behave = func(ctx context.Context, in hook.Input) hook.Result {
		if in.Event == hook.EventPatchApplied {
			close(started)
			<-ctx.Done()
			return cancelledResult(ctx)
		}
		return hkOK()
	}
	toolDone := make(chan agent.ToolResult, 1)
	go func() {
		toolDone <- invokeTool(context.Background(), e.App, "apply_patch", map[string]any{"diff": modifyA})
	}()
	<-started
	newDone := make(chan error, 1)
	go func() { newDone <- e.NewSession(func(string) string { return "" }) }()
	hkUntil(t, "/new to start waiting for the straggler", func() bool { return oldSess.stateNow() == hookEnding })

	endDone := make(chan struct{})
	go func() {
		e.EndSession(context.Background(), EndReasonCancel)
		close(endDone)
	}()
	if err := <-newDone; err != errAppClosing {
		t.Fatalf("NewSession = %v, want errAppClosing", err)
	}
	<-endDone
	<-toolDone

	ends := e.callsFor(hook.EventSessionEnd)
	if len(ends) != 1 {
		t.Fatalf("session_end fired %d times, want exactly 1", len(ends))
	}
	if ends[0].SessionID != oldID {
		t.Errorf("session_end is for %q, want the old session %q", ends[0].SessionID, oldID)
	}
	if got := ends[0].decode(t)["reason"]; got != EndReasonCancel {
		t.Errorf("session_end reason = %v, want the quit's (cancel), not new", got)
	}
	if got := e.sessionID(); got != oldID {
		t.Errorf("the live session is %q, want the old one %q: nothing was installed", got, oldID)
	}
}

// TestEndSessionDuringNewSessionHooks, case (a) (2b-W1, 2c-Wb): the old session's
// session_end (reason new) is sleeping when a quit lands, for on_error `warn` and
// again `block`. EndSession cancels newCtx, then takes opMu, and returns well
// before the hook's timeout; the hook is recorded `cancelled` in the old file with
// no warning; no new session is installed; the old session gets no second
// session_end, and neither latch is set. Cases (b) and (c) are about session_start:
// TestEndSessionDuringNewSessionStart.
func TestEndSessionDuringNewSessionHooks(t *testing.T) {
	for _, onError := range []string{config.HookOnErrorWarn, config.HookOnErrorBlock} {
		t.Run("on_error "+onError, func(t *testing.T) {
			se := hkHook("se", hook.EventSessionEnd)
			se.OnError = onError
			se.Timeout = 60 * time.Second
			e := newHKEnv(t, "ask", se)
			oldID := e.sessionID()
			started := make(chan struct{})
			e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
				close(started)
				<-ctx.Done()
				return cancelledResult(ctx)
			}
			newDone := make(chan error, 1)
			go func() { newDone <- e.NewSession(func(string) string { return "" }) }()
			<-started

			began := time.Now()
			warnings := e.EndSession(context.Background(), EndReasonExit)
			if d := time.Since(began); d > 10*time.Second {
				t.Errorf("EndSession took %v, nowhere near the hook's 60 s timeout it must not wait out", d)
			}
			if err := <-newDone; err != errAppClosing {
				t.Fatalf("NewSession = %v, want errAppClosing", err)
			}
			if len(warnings) != 0 {
				t.Errorf("EndSession returned warnings %v for a cancelled hook", warnings)
			}
			if got := e.sessionID(); got != oldID {
				t.Errorf("the live session is %q, want the old one: no session is installed", got)
			}
			if n := len(e.callsFor(hook.EventSessionEnd)); n != 1 {
				t.Errorf("session_end ran %d times, want 1 (no second one for the old session)", n)
			}
			lines := e.hookLines(t, oldID)
			if len(lines) != 1 || lines[0]["event"] != hook.EventSessionEnd {
				t.Fatalf("old file's hook_ran lines = %v, want one session_end", lines)
			}
			if msg, _ := lines[0]["error"].(string); !strings.HasPrefix(msg, "cancelled") {
				t.Errorf("error = %q, want cancelled", msg)
			}
			if got := e.TakeNewSessionMessages(); len(got) != 0 {
				t.Errorf("a quit-cancelled hook buffered messages: %v", got)
			}
			if got := e.noticeTexts(t); len(got) != 0 {
				t.Errorf("a quit-cancelled hook showed warnings: %v", got)
			}
			if e.Refused() != nil || e.ReadOnly() != nil {
				t.Errorf("a quit set a latch: refused %v, read-only %+v", e.Refused(), e.ReadOnly())
			}
			if l := e.sessionLinesOfType(t, oldID, "read_only"); len(l) != 0 {
				t.Errorf("read_only lines = %v after a quit", l)
			}
		})
	}
}

// TestNewSessionRefusesWhenClosing: with `closing` set, and again with newCtx
// cancelled and `closing` clear, NewSession returns errAppClosing, fires no hook
// and creates no session file, and sets neither latch.
func TestNewSessionRefusesWhenClosing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(e *hkEnv)
	}{
		{"closing set", func(e *hkEnv) { e.BeginEnd() }},
		{"newCtx cancelled, closing clear", func(e *hkEnv) { e.hooks.newCancel() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
			oldID := e.sessionID()
			before := e.sessionFileCount(t)
			tc.setup(e)
			if tc.name != "closing set" && e.hooks.isClosing() {
				t.Fatal("control: closing was set")
			}
			if err := e.NewSession(func(string) string { return "" }); err != errAppClosing {
				t.Fatalf("NewSession = %v, want errAppClosing", err)
			}
			if n := len(e.allCalls()); n != 0 {
				t.Errorf("%d hooks ran for a refused /new", n)
			}
			if got := e.sessionFileCount(t); got != before {
				t.Errorf("session files = %d, want %d: a refused /new created one", got, before)
			}
			if got := e.sessionID(); got != oldID {
				t.Errorf("the live session changed to %q", got)
			}
			if e.Refused() != nil || e.ReadOnly() != nil {
				t.Errorf("a refused /new set a latch: refused %v, read-only %+v", e.Refused(), e.ReadOnly())
			}
		})
	}
}

// TestNewSessionAfterEndSessionFiresNoSecondEnd: a NewSession that takes opMu
// after EndSession has released it fires no second session_end for the old
// session, creates no file and leaves App.Refused() nil.
func TestNewSessionAfterEndSessionFiresNoSecondEnd(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	e.EndSession(context.Background(), EndReasonExit)
	before := e.sessionFileCount(t)
	if err := e.NewSession(func(string) string { return "" }); err != errAppClosing {
		t.Fatalf("NewSession after EndSession = %v, want errAppClosing", err)
	}
	if n := len(e.callsFor(hook.EventSessionEnd)); n != 1 {
		t.Errorf("session_end fired %d times, want 1", n)
	}
	if got := e.sessionFileCount(t); got != before {
		t.Errorf("session files = %d, want %d", got, before)
	}
	if e.Refused() != nil {
		t.Errorf("a NewSession after EndSession set the refused latch: %v", e.Refused())
	}
}

// ---- /new during a running command (D3a) --------------------------------------------

// TestStragglerOutstandingAtSealIsRecorded: a registered apply_patch run that has
// not reached its fire site at the bound (its approval card is still open) gets
// one `cancelled: session ended` line per patch_applied hook in the old file, and
// one warning per hook; when it is released afterwards the patch is applied but no
// hook starts and no line is written anywhere. Hook b is `block`: the seal sets the
// read-only latch for it (fail closed, D3a), naming b and `cancelled: session ended`.
func TestStragglerOutstandingAtSealIsRecorded(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("a", hook.EventPatchApplied), hkBlock("b", hook.EventPatchApplied))
	id := e.sessionID()
	sess := e.currentHookSession()
	gate := make(chan struct{})
	e.mu.Lock()
	e.approvalGate = gate
	e.mu.Unlock()

	done := make(chan agent.ToolResult, 1)
	go func() {
		done <- invokeTool(context.Background(), e.App, "apply_patch", map[string]any{"diff": modifyA})
	}()
	hkUntil(t, "the approval card", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, m := range e.msgs {
			if _, ok := m.(tui.ApprovalRequestedMsg); ok {
				return true
			}
		}
		return false
	})

	sess.end(20 * time.Millisecond)
	lines := e.hookLines(t, id)
	if got := hkLineErrors(lines); len(got) != 2 || got[0] != errCancelledSessionEnded || got[1] != errCancelledSessionEnded {
		t.Fatalf("lines at the seal = %v, want one `cancelled: session ended` per hook", got)
	}
	if got := e.noticeTexts(t); len(got) != 2 {
		t.Errorf("warnings = %v, want one per hook", got)
	}
	if got := e.ReadOnly(); got == nil || got.Hook != "b" || got.Reason != errCancelledSessionEnded {
		t.Errorf("ReadOnly() = %+v, want the block hook b, cancelled: session ended", got)
	}
	if l := e.sessionLinesOfType(t, id, "read_only"); len(l) != 1 {
		t.Errorf("read_only lines = %v, want one", l)
	}

	close(gate)
	if res := <-done; !res.OK {
		t.Fatalf("the released patch failed: %s", res.Content)
	}
	if n := len(e.callsFor(hook.EventPatchApplied)); n != 0 {
		t.Errorf("%d hooks started after the seal", n)
	}
	if got := len(e.hookLines(t, id)); got != 2 {
		t.Errorf("hook_ran lines after the release = %d, want still 2", got)
	}
	if n := e.sessionFileCount(t); n != 1 {
		t.Errorf("session files = %d, want 1", n)
	}
}

// TestNewSessionStragglerCutAtBound (real hook, `warn`): a command_finished hook
// still sleeping at the straggler bound is killed with its process group and
// recorded `cancelled` in the old file, before the old session's session_end. It
// shows exactly one warning line, held for TakeNewSessionMessages and not sent
// while NewSession ran. The bound is shortened through the host's stragglerCap
// field. The hook's background child would create a marker 1 s after the hook
// started; the check is made 1.5 s after NewSession returned, so a child the kill
// missed would have written it by then. The read-only latch of a cut `block` hook is
// TestStragglerWaitCapped's, and the same case through the TUI's reset is
// cmd/kirsch's TestNewSessionTranscriptAfterReset.
func TestNewSessionStragglerCutAtBound(t *testing.T) {
	const bound = 300 * time.Millisecond
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	trace := filepath.Join(dir, "trace")
	e := newHKEnv(t, "ask",
		hkScriptHook(t, "cf", hook.EventCommandFinished, 30*time.Second, "sleep.sh", marker),
		hkScriptHook(t, "se", hook.EventSessionEnd, 5*time.Second, "trace.sh", trace))
	e.useRealRunner()
	e.hooks.stragglerCap = bound
	oldID := e.sessionID()

	done := make(chan agent.ToolResult, 1)
	go func() { done <- e.runCommandCall(context.Background(), "echo", "hi") }()
	hkUntil(t, "the hook to start", e.hookRunning)

	began := time.Now()
	if err := e.NewSession(func(string) string { return "" }); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	// The hook sleeps for 30 s and nothing but the cut ends it, so /new cannot have
	// returned before the bound. The upper bound is 10 s, far past the bound plus
	// cutGrace (1 s) that the mechanism allows: a missed cut would leave /new
	// waiting for the whole 30 s sleep and fail here at once, not at the test timeout.
	d := time.Since(began)
	if d < bound {
		t.Errorf("NewSession returned after %v, before the bound %v", d, bound)
	}
	if d > 10*time.Second {
		t.Errorf("NewSession took %v, want under 10s (the bound %v plus cutGrace %v, with a wide margin): the cut was missed", d, bound, cutGrace)
	}
	<-done

	lines := e.hookLines(t, oldID)
	if len(lines) != 2 || lines[0]["event"] != hook.EventCommandFinished || lines[1]["event"] != hook.EventSessionEnd {
		t.Fatalf("old file's hook_ran lines = %v, want command_finished then session_end", lines)
	}
	if msg, _ := lines[0]["error"].(string); !strings.HasPrefix(msg, "cancelled") {
		t.Errorf("the cut hook's error = %q, want cancelled", msg)
	}
	if got, want := hkTrace(t, trace), []string{hook.EventSessionEnd + " " + oldID}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("session_end trace = %v, want %v", got, want)
	}

	msgs := e.TakeNewSessionMessages()
	if len(msgs) != 1 {
		t.Fatalf("buffered messages = %v, want exactly one warning", msgs)
	}
	if n, ok := msgs[0].(event.Notice); !ok || !strings.HasPrefix(n.Text, `hook "cf" (command_finished) failed: cancelled`) {
		t.Errorf("message = %#v, want the cancelled warning of hook cf", msgs[0])
	}
	if got := e.noticeTexts(t); len(got) != 0 {
		t.Errorf("a warning was sent while NewSession ran: %v", got)
	}

	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Lstat(marker); err == nil {
		t.Error("the hook's background child survived the cut and wrote its marker")
	}
}

// TestStragglerWaitCapped: with the straggler bound shortened to a cap through the
// host's stragglerCap field, two command_finished hooks sleep. At the cap the
// running one is killed and recorded `cancelled`, the second never starts and is
// recorded `cancelled: session ended`, and /new goes on to session_end within the
// cap plus cutGrace. Both hooks are `block`, so the read-only latch is set, by the
// cut running one first, with a read_only line in the old file and one in the new.
//
// Timing: the hook returns only when it is cancelled, so /new cannot return before
// the cap; the upper bound is 10 s, far past the cap plus cutGrace (1 s) that the
// mechanism allows.
func TestStragglerWaitCapped(t *testing.T) {
	const bound = 300 * time.Millisecond
	cf1 := hkHook("cf1", hook.EventCommandFinished)
	cf1.OnError = config.HookOnErrorBlock
	cf2 := hkHook("cf2", hook.EventCommandFinished)
	cf2.OnError = config.HookOnErrorBlock
	e := newHKEnv(t, "ask", cf1, cf2, hkHook("se", hook.EventSessionEnd))
	e.hooks.stragglerCap = bound
	oldID := e.sessionID()
	var once sync.Once
	started := make(chan struct{})
	e.behave = func(ctx context.Context, in hook.Input) hook.Result {
		if in.Event != hook.EventCommandFinished {
			return hkOK()
		}
		once.Do(func() { close(started) })
		<-ctx.Done()
		return cancelledResult(ctx)
	}

	done := make(chan agent.ToolResult, 1)
	go func() { done <- e.runCommandCall(context.Background(), "echo", "hi") }()
	<-started

	began := time.Now()
	if err := e.NewSession(func(string) string { return "" }); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	d := time.Since(began)
	if d < bound {
		t.Errorf("NewSession returned after %v, before the cap %v", d, bound)
	}
	if d > 10*time.Second {
		t.Errorf("NewSession took %v, want under 10s (the cap %v plus cutGrace %v, with a wide margin)", d, bound, cutGrace)
	}
	<-done

	lines := e.hookLines(t, oldID)
	if len(lines) != 3 {
		t.Fatalf("old file's hook_ran lines = %v, want cf1, cf2 and session_end", lines)
	}
	if lines[0]["name"] != "cf1" || lines[1]["name"] != "cf2" || lines[2]["event"] != hook.EventSessionEnd {
		t.Errorf("lines are not in order cf1, cf2, session_end: %v", lines)
	}
	if msg, _ := lines[0]["error"].(string); !strings.HasPrefix(msg, "cancelled") || msg == errCancelledSessionEnded {
		t.Errorf("the running hook's error = %q, want `cancelled` from the kill", msg)
	}
	if msg, _ := lines[1]["error"].(string); msg != errCancelledSessionEnded {
		t.Errorf("the second hook's error = %q, want %q", msg, errCancelledSessionEnded)
	}
	if n := len(e.callsFor(hook.EventCommandFinished)); n != 1 {
		t.Errorf("%d command_finished hooks started, want only the first", n)
	}
	if n := len(e.callsFor(hook.EventSessionEnd)); n != 1 {
		t.Errorf("session_end ran %d times, want once", n)
	}
	// Fail closed (D3a invariant 3): the cut `block` hook set the latch, which the
	// new session shows from its first screen.
	if got := e.ReadOnly(); got == nil || got.Hook != "cf1" || !strings.HasPrefix(got.Reason, "cancelled") {
		t.Errorf("ReadOnly() = %+v, want the cut hook cf1", got)
	}
	for _, id := range []string{oldID, e.sessionID()} {
		if l := e.sessionLinesOfType(t, id, "read_only"); len(l) != 1 {
			t.Errorf("session %s read_only lines = %v, want one", id, l)
		}
	}
}

// ---- The Close wait (D6) ------------------------------------------------------------

// TestCloseWaitsForHookRecord: a hook record posted during Close's wait is in the
// session file when Close returns. The tool-side hook is cancelled by Close's root
// cancel and returns at once, and its line is held at a gated recorder; Close must
// not return, nor close the store, while it is held. The negative check waits
// 300 ms, under the 1 s hookKillGrace that would end Close's wait; the gate then
// opens. Without the wait the store would be closed within the first 300 ms and
// the later post dropped.
func TestCloseWaitsForHookRecord(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("pa", hook.EventPatchApplied))
	id := e.sessionID()
	sess := e.currentHookSession()
	gate, entered := gateRecords(sess)
	started := make(chan struct{})
	e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
		close(started)
		<-ctx.Done()
		return cancelledResult(ctx)
	}
	toolDone := make(chan agent.ToolResult, 1)
	go func() {
		toolDone <- invokeTool(context.Background(), e.App, "apply_patch", map[string]any{"diff": modifyA})
	}()
	<-started

	closed := make(chan struct{})
	go func() {
		e.Close()
		close(closed)
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the hook's line never reached the recorder")
	}
	select {
	case <-closed:
		t.Fatal("Close returned while a hook record was held at the store")
	case <-time.After(300 * time.Millisecond):
	}
	close(gate)
	<-closed
	<-toolDone

	lines := e.hookLines(t, id)
	if len(lines) != 1 {
		t.Fatalf("hook_ran lines on disk after Close = %v, want the held one", lines)
	}
	if msg, _ := lines[0]["error"].(string); !strings.HasPrefix(msg, "cancelled") {
		t.Errorf("error = %q, want cancelled", msg)
	}
}

// TestCloseKillsToolHookAndKeepsItsRecord (real hook, no signal): Close with a
// tool-side hook running kills its process group and returns with the hook's
// `cancelled` line on disk. The marker check is made 1.5 s after the kill, past
// the 1 s the hook's child would take to write it.
func TestCloseKillsToolHookAndKeepsItsRecord(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	e := newHKEnv(t, "ask", hkScriptHook(t, "cf", hook.EventCommandFinished, 30*time.Second, "sleep.sh", marker))
	e.useRealRunner()
	id := e.sessionID()
	done := make(chan agent.ToolResult, 1)
	go func() { done <- e.runCommandCall(context.Background(), "echo", "hi") }()
	hkUntil(t, "the hook to start", e.hookRunning)

	e.Close()
	<-done

	lines := e.hookLines(t, id)
	if len(lines) != 1 || lines[0]["exit_code"] != float64(-1) {
		t.Fatalf("hook_ran lines on disk = %v, want one killed run", lines)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Lstat(marker); err == nil {
		t.Error("the hook's background child survived Close and wrote its marker")
	}
}

// ---- One warning per hook run (D7) --------------------------------------------------

// TestSealedRunWarnsOnce: a hook run that waits for the one-hook slot when its
// session is sealed gets one line (written by the seal) and one warning, not a
// second of each when it then returns from the wait.
func TestSealedRunWarnsOnce(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("cf", hook.EventCommandFinished))
	id := e.sessionID()
	sess := e.currentHookSession()
	run, _ := sess.begin("run_command")
	e.hooks.slot <- struct{}{} // another run holds the slot
	waitCtx, release := context.WithCancel(context.Background())
	defer release()
	done := make(chan []hookFailure, 1)
	go func() {
		done <- e.hooks.runEvent(waitCtx, sess, run, hook.EventCommandFinished,
			hook.CommandFinished{Common: e.hooks.common(sess)})
	}()
	hkUntil(t, "the run to wait for the slot", func() bool {
		e.hooks.mu.Lock()
		defer e.hooks.mu.Unlock()
		return e.hooks.units > 0
	})

	sess.end(0) // the run is outstanding: the seal writes its line and warns
	release()   // the wait ends; the run's own write finds the session sealed
	<-done
	<-e.hooks.slot

	if got := hkLineErrors(e.hookLines(t, id)); len(got) != 1 || got[0] != errCancelledSessionEnded {
		t.Errorf("hook_ran lines = %v, want one `cancelled: session ended`", got)
	}
	if got := e.noticeTexts(t); len(got) != 1 {
		t.Errorf("warnings = %v, want exactly one for the one run", got)
	}
	if n := len(e.allCalls()); n != 0 {
		t.Errorf("the runner was called %d times for a sealed run", n)
	}
}

// TestAcquireNeverTakesSlotWithDoneContext: a done context never gets the one-hook
// slot, even when the slot is free, so no hook starts under a cancelled context
// (and is reported as `could not start`). A select picks at random between two
// ready cases, so 1000 tries make a wrong choice all but certain to show.
func TestAcquireNeverTakesSlotWithDoneContext(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < 1000; i++ {
		if e.hooks.acquire(ctx) {
			t.Fatalf("acquire took the slot with a done context (try %d)", i)
		}
		if len(e.hooks.slot) != 0 {
			t.Fatalf("the slot is held after a refused acquire (try %d)", i)
		}
	}

	// Through runEvent: the runner is never called, and the failure is a
	// cancellation with its line, not a start failure.
	failures := e.hooks.runEvent(ctx, e.currentHookSession(), nil, hook.EventSessionEnd,
		hook.SessionEnd{Common: e.hooks.common(e.currentHookSession()), Reason: EndReasonExit})
	if len(failures) != 1 || failures[0].failure != hook.FailCancelled {
		t.Fatalf("failures = %+v, want one cancelled", failures)
	}
	if n := len(e.allCalls()); n != 0 {
		t.Errorf("the runner was called %d times under a done context", n)
	}
	if got := hkLineErrors(e.hookLines(t, e.sessionID())); len(got) != 1 || !strings.HasPrefix(got[0], "cancelled") {
		t.Errorf("hook_ran errors = %v, want one cancelled", got)
	}
}

// ---- EndSession's warnings (W3) -----------------------------------------------------

// TestEndSessionReturnsItsWarnings: a failing session_end hook's one warning line
// is handed back by EndSession, so a caller that runs after the TUI has stopped can
// print it, and it is also sent as a notice (a headless frontend delivers it). A
// clean end returns none, and with no host there is nothing to return.
func TestEndSessionReturnsItsWarnings(t *testing.T) {
	t.Run("failing hook", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
		e.behave = func(context.Context, hook.Input) hook.Result {
			return hook.Result{ExitCode: 3, Failure: hook.FailExit, Stderr: []byte("refused\nmore")}
		}
		const want = `hook "se" (session_end) failed: exit status 3: refused`
		got := e.EndSession(context.Background(), EndReasonExit)
		if len(got) != 1 || got[0] != want {
			t.Fatalf("EndSession returned %q, want [%q]", got, want)
		}
		if sent := e.noticeTexts(t); len(sent) != 1 || sent[0] != want {
			t.Errorf("the notice sent to the frontend = %q, want [%q]", sent, want)
		}
		if again := e.EndSession(context.Background(), EndReasonExit); again != nil {
			t.Errorf("a second EndSession returned %q", again)
		}
	})
	t.Run("clean hook", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
		if got := e.EndSession(context.Background(), EndReasonExit); got != nil {
			t.Errorf("EndSession returned %q for a clean hook", got)
		}
	})
	t.Run("no hooks", func(t *testing.T) {
		e := newHKEnv(t, "ask")
		if got := e.EndSession(context.Background(), EndReasonExit); got != nil {
			t.Errorf("EndSession returned %q with no hook configured", got)
		}
	})
}

// TestEndSessionOverlappingCallsKeepTheirOwnWarnings: two EndSession calls that
// overlap each keep their own collector. The first call's session_end hooks are
// two: the first fails at once, the second blocks. While it blocks the second
// EndSession call starts and installs its collector (the test waits for both to be
// installed), and then the second hook is released and fails. The first call still
// returns both lines, in order: the second call's start did not clear or replace
// its collector. The second call returns the one line produced after it started,
// the second hook's, and not the first hook's, which came before: with a set of
// collectors every call is handed what was produced while it was installed, so a
// line produced during an overlap reaches both (a duplicate, never a loss). The
// earlier design, one collector for the call that held opMu, returned none from
// the second call, and lost a line produced while a call waited for opMu.
//
// No sleep decides the order: the test waits on the host's installed collectors,
// and the second call cannot get past opMu while the first holds it.
func TestEndSessionOverlappingCallsKeepTheirOwnWarnings(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("s1", hook.EventSessionEnd), hkHook("s2", hook.EventSessionEnd))
	var mu sync.Mutex
	runs := 0
	blocked := make(chan struct{})
	release := make(chan struct{})
	e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
		mu.Lock()
		runs++
		n := runs
		mu.Unlock()
		if n == 1 {
			return hook.Result{ExitCode: 3, Failure: hook.FailExit, Stderr: []byte("first")}
		}
		close(blocked)
		select {
		case <-release:
		case <-ctx.Done():
			return cancelledResult(ctx)
		}
		return hook.Result{ExitCode: 4, Failure: hook.FailExit, Stderr: []byte("second")}
	}

	first := make(chan []string, 1)
	go func() { first <- e.EndSession(context.Background(), EndReasonExit) }()
	<-blocked // the first hook's line has been produced and the second hook runs

	second := make(chan []string, 1)
	go func() { second <- e.EndSession(context.Background(), EndReasonExit) }()
	hkUntil(t, "both calls to install a collector", func() bool { return e.collectorCount() == 2 })
	close(release)

	want := []string{
		`hook "s1" (session_end) failed: exit status 3: first`,
		`hook "s2" (session_end) failed: exit status 4: second`,
	}
	if got := <-first; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("the first call returned %q, want %q", got, want)
	}
	if got := <-second; strings.Join(got, "|") != want[1] {
		t.Errorf("the second call returned %q, want only the line produced after it started, %q", got, want[1])
	}
	if n := e.collectorCount(); n != 0 {
		t.Errorf("%d collectors still installed after both calls returned", n)
	}
}

// TestEndSessionAfterCloseFailsHookAtOnce (2c-S, the App half of cmd/kirsch's
// TestEndSessionLockNotCancellable): opMu is held, so EndSession waits in its
// blocking Lock, which no context ends. Close runs meanwhile and ends the root,
// and with it both hook contexts. Released after that, EndSession goes on, and its
// session_end hook meets a context that has already ended: it never starts (the
// fake runner is not called, so it cannot run for its timeout) and EndSession
// returns at once, with no warning, since a quit has begun. The wait for the
// result is bounded by 10 s, far above the instant the mechanism takes.
//
// Two things make the test prove that (W4). The live hook session is made before
// Close, by currentHookSession: Close sets the store to nil, and with no live
// session EndSession would return before it reached the hook, so the test would pass
// whatever the contexts were. And EndSession is given a context derived from the
// App's root, as cmd/kirsch's exit tail gives it, so that Close's root cancel is
// what ends it. Checked by mutation: with context.Background() in place of ctx the
// fake runner is called once and the test fails on the count below.
func TestEndSessionAfterCloseFailsHookAtOnce(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	if e.currentHookSession() == nil {
		t.Fatal("setup: no live hook session before Close, so EndSession would return before the hook")
	}
	ctx, cancel := context.WithCancel(e.RootContext())
	defer cancel()
	e.opMu.Lock()
	endDone := make(chan []string, 1)
	go func() { endDone <- e.EndSession(ctx, EndReasonExit) }()
	hkUntil(t, "EndSession to begin and wait for opMu", func() bool {
		return e.collectorCount() == 1 && e.hooks.isClosing()
	})
	e.Close()
	select {
	case got := <-endDone:
		t.Fatalf("EndSession returned %q while opMu was held", got)
	default:
	}
	e.opMu.Unlock()

	select {
	case got := <-endDone:
		if len(got) != 0 {
			t.Errorf("EndSession returned warnings %q, want none for a hook a quit cut off", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("EndSession did not return once released")
	}
	if n := len(e.callsFor(hook.EventSessionEnd)); n != 0 {
		t.Errorf("the session_end hook started %d times under an ended context, want 0", n)
	}
}

// collectorCount returns how many EndSession collectors are installed.
func (e *hkEnv) collectorCount() int {
	e.hooks.mu.Lock()
	defer e.hooks.mu.Unlock()
	return len(e.hooks.collectors)
}

// TestEndSessionReturnsWarningProducedWhileWaitingForOpMu: a tool-side hook of the
// ending session fails on its own (exit 3, not a cancel) while EndSession waits for
// an opMu that NewSession holds. The line must come back from EndSession. It is
// produced after EndSession began and before it took opMu; while NewSession's
// message window is open notify puts it in the /new buffer, which nothing reads
// after exit, so a collector installed only once opMu was held would lose it.
//
// The hook ignores the cancel EndSession's step 2 sends and returns on a gate the
// test opens, so its failure is its own and warns even though the quit has begun.
// The test opens the gate only when EndSession has installed its collector and set
// `closing`; NewSession is then still inside its straggler wait, holding opMu. No
// sleep decides the order. NewSession gives up for the quit (errAppClosing) and
// EndSession then runs normally.
func TestEndSessionReturnsWarningProducedWhileWaitingForOpMu(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("cf", hook.EventCommandFinished))
	gate := make(chan struct{})
	e.behave = func(context.Context, hook.Input) hook.Result {
		<-gate // ignores ctx on purpose: the failure must be the hook's own
		return hook.Result{ExitCode: 3, Failure: hook.FailExit, Stderr: []byte("boom")}
	}
	toolDone := make(chan agent.ToolResult, 1)
	go func() { toolDone <- e.runCommandCall(context.Background(), "echo", "hi") }()
	hkUntil(t, "the hook to start", e.hookRunning)

	newDone := make(chan error, 1)
	go func() { newDone <- e.NewSession(func(string) string { return "" }) }()
	// NewSession holds opMu from its step 1 and then waits for the straggler hook.
	hkUntil(t, "NewSession to open its message window", func() bool {
		e.hooks.mu.Lock()
		defer e.hooks.mu.Unlock()
		return e.hooks.window
	})

	endDone := make(chan []string, 1)
	go func() { endDone <- e.EndSession(context.Background(), EndReasonExit) }()
	hkUntil(t, "EndSession to install its collector and begin the end", func() bool {
		return e.collectorCount() == 1 && e.hooks.isClosing()
	})
	select {
	case got := <-endDone:
		t.Fatalf("EndSession returned %q while NewSession held opMu", got)
	default:
	}

	close(gate)
	<-toolDone
	if err := <-newDone; !errors.Is(err, errAppClosing) {
		t.Fatalf("NewSession = %v, want errAppClosing: the quit began during its wait", err)
	}
	const want = `hook "cf" (command_finished) failed: exit status 3: boom`
	if got := <-endDone; len(got) != 1 || got[0] != want {
		t.Errorf("EndSession returned %q, want [%q]", got, want)
	}
}

// TestExitCapture (W1, W2): the capture BeginWarningCapture starts keeps the
// warning lines produced from then on, with no EndSession call in progress to own
// them: a tool-side hook that fails on its own after the capture began is in it
// before EndSession starts, one produced before it began is not (the TUI showed it),
// a second BeginWarningCapture resets nothing, and the session_end hook's line
// joins it when EndSession runs, in order. EndSession's own result holds only what
// came after it started. With no hook configured both calls do nothing.
func TestExitCapture(t *testing.T) {
	t.Run("lines before and after", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkHook("cf", hook.EventCommandFinished), hkHook("se", hook.EventSessionEnd))
		e.behave = func(context.Context, hook.Input) hook.Result {
			return hook.Result{ExitCode: 3, Failure: hook.FailExit, Stderr: []byte("boom")}
		}
		if got := e.CapturedWarnings(); got != nil {
			t.Fatalf("CapturedWarnings before the capture began = %q, want nil", got)
		}
		e.runCommandCall(context.Background(), "echo", "before") // its line is not captured
		e.BeginWarningCapture()
		e.runCommandCall(context.Background(), "echo", "after")
		const cfLine = `hook "cf" (command_finished) failed: exit status 3: boom`
		const seLine = `hook "se" (session_end) failed: exit status 3: boom`
		hkUntil(t, "the tool hook's line to be captured", func() bool { return len(e.CapturedWarnings()) == 1 })
		if got := e.CapturedWarnings(); got[0] != cfLine {
			t.Fatalf("captured %q, want [%q]", got, cfLine)
		}
		e.BeginWarningCapture() // a second call keeps what is held
		own := e.EndSession(context.Background(), EndReasonExit)
		if len(own) != 1 || own[0] != seLine {
			t.Errorf("EndSession returned %q, want only [%q]", own, seLine)
		}
		if got := e.CapturedWarnings(); strings.Join(got, "|") != cfLine+"|"+seLine {
			t.Errorf("captured %q, want [%q %q]", got, cfLine, seLine)
		}
	})
	t.Run("no hooks", func(t *testing.T) {
		e := newHKEnv(t, "ask")
		e.BeginWarningCapture()
		if got := e.CapturedWarnings(); got != nil {
			t.Errorf("CapturedWarnings = %q with no hook configured", got)
		}
	})
}

// ---- session_end facts (W4, D4) -----------------------------------------------------

// TestSessionEndFactsPricedLikeStatus: cost_usd is present exactly when /status
// shows a per-token cost state for the main model, with a model override active:
// an unknown id on a loopback endpoint is flat (no cost), a catalog id on a remote
// endpoint is per-token (cost). It reads the same route /status does, not the
// a.modelInfo seam: a seam that claims per-token pricing for a flat model must not
// change the answer.
func TestSessionEndFactsPricedLikeStatus(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	e.cfg.Provider.Endpoints["local"] = config.EndpointConfig{BaseURL: "http://127.0.0.1:1/v1", API: "openai-chat", Auth: "none", Model: "loc-model", Thinking: "off", Discover: true}
	e.cfg.Provider.Endpoints["remote"] = config.EndpointConfig{BaseURL: "https://models.invalid/v1", API: "openai-chat", Auth: "none", Model: "rem-model", Thinking: "off", Discover: true}
	e.storeMu.Lock()
	e.sessionCostUSD = 0.5
	e.storeMu.Unlock()
	e.turnCount.Store(4)

	for _, tc := range []struct {
		name       string
		endpoint   string
		modelID    string
		seamClaims bool // the a.modelInfo seam is replaced by one that says per-token
		wantCost   bool
	}{
		{"loopback override, unknown id", "local", "qwen-x", false, false},
		{"loopback override, seam says per-token", "local", "qwen-x", true, false},
		{"remote override, catalog id", "remote", "claude-sonnet-5-5", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e.App.mu.Lock()
			e.mainOverride, e.mainModel = tc.endpoint, tc.modelID
			e.App.mu.Unlock()
			if tc.seamClaims {
				saved := e.modelInfo
				e.modelInfo = func(string) model.ModelInfo { return model.ModelInfo{Pricing: model.PricingPerToken} }
				defer func() { e.modelInfo = saved }()
			}

			status := e.buildSessionUsageMsg(tc.modelID).CostState
			if (status == "per_token") != tc.wantCost {
				t.Fatalf("control: /status cost state for %s is %q, want per_token = %v", tc.modelID, status, tc.wantCost)
			}
			turns, cost := e.sessionEndFacts()
			if turns != 4 {
				t.Errorf("turns = %d, want 4", turns)
			}
			if (cost != nil) != tc.wantCost {
				t.Errorf("cost_usd present = %v, want %v (/status says %q)", cost != nil, tc.wantCost, status)
			}
			if cost != nil && *cost != 0.5 {
				t.Errorf("cost_usd = %v, want the session's 0.5", *cost)
			}
		})
	}
}

// ---- Payload goldens (D4) ------------------------------------------------------------

// goldenPayload returns testdata/hooks/payload_<event>.json with its two
// run-specific values filled in: the session id and the workspace root. Every
// other value is fixed by the test: the clock, the host and the user, the Kirsch
// version. The trailing newline of the file is not part of the payload.
func goldenPayload(t *testing.T, ev, sessionID, root string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(hkModuleRoot(t), "testdata", "hooks", "payload_"+ev+".json")) // #nosec G304 -- a fixed path under the module
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	text := strings.TrimSuffix(string(b), "\n")
	text = strings.ReplaceAll(text, `"{{session_id}}"`, hkJSONString(sessionID))
	return strings.ReplaceAll(text, `"{{repo_root}}"`, hkJSONString(root))
}

// TestHookPayloadGoldens: the payload the host builds for each tool-side event and
// for session_end is byte for byte the golden, with a fixed clock, host, user and
// version. (session_start's golden is m85-d5's.) The command and the patch are
// given to the fire site directly, so no process or timing is in the output.
func TestHookPayloadGoldens(t *testing.T) {
	e := newHKEnv(t, "ask",
		hkHook("pa", hook.EventPatchApplied), hkHook("cf", hook.EventCommandFinished), hkHook("se", hook.EventSessionEnd))
	h := e.hooks
	h.now = func() time.Time { return time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC) }
	h.lookupHost = func() (string, error) { return "test-host", nil }
	h.lookupUser = func() (string, error) { return "test-user", nil }
	e.version = "0.0.0-test"
	sess := e.currentHookSession()
	root := e.ws.Root

	t.Run("patch_applied", func(t *testing.T) {
		diff := "--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n package main\n+// one\n--- /dev/null\n+++ b/docs/new.md\n@@ -0,0 +1 @@\n+# new\n"
		run, _ := sess.begin("apply_patch")
		defer sess.finish(run)
		wait := &approvalWait{}
		wait.autoLevel.Store("edits")
		h.fireToolEnd(sess, run, toolCallView{name: "apply_patch", input: []byte(`{"diff":` + hkJSONString(diff) + `}`)}, true, nil, wait)
		calls := e.callsFor(hook.EventPatchApplied)
		if len(calls) != 1 {
			t.Fatalf("patch_applied ran %d times", len(calls))
		}
		if got, want := string(calls[0].Payload), goldenPayload(t, hook.EventPatchApplied, sess.id, root); got != want {
			t.Errorf("payload:\n got %s\nwant %s", got, want)
		}
	})

	t.Run("command_finished", func(t *testing.T) {
		run, _ := sess.begin("run_command")
		defer sess.finish(run)
		outcome := &tool.CommandOutcome{Argv: []string{"go", "test", "./..."}, ExitCode: 1, Duration: 1234 * time.Millisecond, Approval: tool.ApprovalPolicyFile}
		h.fireToolEnd(sess, run, toolCallView{name: "run_command"}, true, outcome, &approvalWait{})
		calls := e.callsFor(hook.EventCommandFinished)
		if len(calls) != 1 {
			t.Fatalf("command_finished ran %d times", len(calls))
		}
		if got, want := string(calls[0].Payload), goldenPayload(t, hook.EventCommandFinished, sess.id, root); got != want {
			t.Errorf("payload:\n got %s\nwant %s", got, want)
		}
	})

	t.Run("session_end", func(t *testing.T) {
		cost := 0.25
		h.fireSessionEnd(context.Background(), sess, EndReasonExit, 3, &cost)
		calls := e.callsFor(hook.EventSessionEnd)
		if len(calls) != 1 {
			t.Fatalf("session_end ran %d times", len(calls))
		}
		if got, want := string(calls[0].Payload), goldenPayload(t, hook.EventSessionEnd, sess.id, root); got != want {
			t.Errorf("payload:\n got %s\nwant %s", got, want)
		}
		// No per-token pricing: cost_usd is absent, not zero.
		h.fireSessionEnd(context.Background(), sess, EndReasonExit, 3, nil)
		calls = e.callsFor(hook.EventSessionEnd)
		if len(calls) != 2 || strings.Contains(string(calls[1].Payload), "cost_usd") {
			t.Errorf("a session_end with no cost carries cost_usd: %s", calls[len(calls)-1].Payload)
		}
	})
}

// TestHookHostUnfencedCallsAreNamed narrows knownUnfenced's entries for the host
// (S2): hookHost.notify may send unfenced only through SendNotice, and
// hookHost.activity only through SendActivity. Any other unfenced sender added to
// either function fails here, though the function stays listed.
func TestHookHostUnfencedCallsAreNamed(t *testing.T) {
	fset, files := parsePackageApp(t)
	found := collectSenders(fset, files)
	for fn, only := range map[string]string{"hookHost.notify": "SendNotice", "hookHost.activity": "SendActivity"} {
		sc := found[fn]
		if sc == nil || len(sc.unfenced) == 0 {
			t.Fatalf("control: %s not found or makes no unfenced call", fn)
		}
		for _, u := range sc.unfenced {
			if u.name != only {
				t.Errorf("%s: %s: calls unfenced %s, only %s is allowed", fn, u.where, u.name, only)
			}
		}
	}
}
