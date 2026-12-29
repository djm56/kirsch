package app

// Tests for /new with failure handling (milestone 8.5, m85-d6 build B): the order of
// session_end and session_start, the wait for a straggler's hook and its fail-closed
// rule, the read-only state carried into each new session, the refusal of a new
// session by a `block` session_start hook, a quit during /new's session_start, the
// rule that a failed `block` session_start stops its run, and the `block` failure of
// the exit's session_end.
//
// Every test runs the host with the fake runner of hooks_test.go. The negative checks
// that wait on a clock (a call that must still be waiting) wait 300 ms, as the
// existing /new tests do, and never fail falsely.

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/hook"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
)

// newSess runs /new with an empty environment.
func (e *hkEnv) newSess() error {
	return e.NewSession(func(string) string { return "" })
}

// hkWaitBound is how long a test waits on one step of a hook choreography before it
// fails naming the step. It is far above any real wait, so a pass never depends on it;
// it exists so a missed signal fails the test at once instead of at the global go
// test timeout.
const hkWaitBound = 30 * time.Second

// hkAwait receives from ch and returns the value, or fails the test, naming what,
// when nothing arrives within hkWaitBound. Call it from the test goroutine only: it
// uses t.Fatalf. A closed channel counts as arrived.
func hkAwait[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(hkWaitBound):
		t.Fatalf("timed out after %v waiting for %s", hkWaitBound, what)
		panic("unreachable")
	}
}

// hkHookWait is what a fake hook body waits with: it returns when ch closes or
// delivers, when ctx ends (a quit or the hook's own timeout cuts the hook, as for a
// real one) or, failing the test with t.Errorf and naming what, after hkWaitBound. It
// reports whether ch was the one that arrived. It uses t.Errorf, not Fatalf, because
// a hook body does not run on the test goroutine.
func hkHookWait(ctx context.Context, t *testing.T, ch <-chan struct{}, what string) bool {
	t.Helper()
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return false
	case <-time.After(hkWaitBound):
		t.Errorf("timed out after %v inside the fake hook waiting for %s", hkWaitBound, what)
		return false
	}
}

// readOnlyMsgs returns the event.ReadOnly values among msgs, in order.
func readOnlyMsgs(msgs []any) []event.ReadOnly {
	var out []event.ReadOnly
	for _, m := range msgs {
		if r, ok := m.(event.ReadOnly); ok {
			out = append(out, r)
		}
	}
	return out
}

// noticeMsgs returns the text of each event.Notice among msgs, in order.
func noticeMsgs(msgs []any) []string {
	var out []string
	for _, m := range msgs {
		if n, ok := m.(event.Notice); ok {
			out = append(out, n.Text)
		}
	}
	return out
}

// TestNewSessionFiresEndThenStart (D3): /new fires session_end for the old session
// (reason `new`, the old id, the old turn count) and then session_start for the new
// one (`resumed` false, the new id); each run's hook_ran line is in its own session's
// file; the hook context is replaced, not duplicated.
func TestNewSessionFiresEndThenStart(t *testing.T) {
	e := newHKEnv(t, "ask", hkStartHook("ss"), hkHook("se", hook.EventSessionEnd))
	e.say(sayAll(map[string]any{"context": "the context"}))
	e.start(t)
	oldID := e.sessionID()
	e.turnCount.Store(4)
	before := len(e.allCalls())

	if err := e.newSess(); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	newID := e.sessionID()
	if newID == oldID {
		t.Fatal("NewSession installed no new session")
	}
	calls := e.allCalls()[before:]
	if len(calls) != 2 || calls[0].Event != hook.EventSessionEnd || calls[1].Event != hook.EventSessionStart {
		t.Fatalf("runs = %+v, want session_end then session_start", calls)
	}
	if calls[0].SessionID != oldID || calls[1].SessionID != newID {
		t.Errorf("session ids = %q, %q, want old %q then new %q", calls[0].SessionID, calls[1].SessionID, oldID, newID)
	}
	end, start := calls[0].decode(t), calls[1].decode(t)
	if end["reason"] != EndReasonNew || end["turns"] != float64(4) || end["session_id"] != oldID {
		t.Errorf("session_end payload = %v, want reason new, turns 4, the old id", end)
	}
	if start["resumed"] != false || start["session_id"] != newID {
		t.Errorf("session_start payload = %v, want resumed false and the new id", start)
	}

	old := e.hookLines(t, oldID)
	if len(old) != 2 || old[0]["event"] != hook.EventSessionStart || old[1]["event"] != hook.EventSessionEnd {
		t.Errorf("old file's hook_ran lines = %v, want the start's session_start then session_end", old)
	}
	if got := e.hookLines(t, newID); len(got) != 1 || got[0]["event"] != hook.EventSessionStart {
		t.Errorf("new file's hook_ran lines = %v, want its own session_start", got)
	}
	if got := e.HookContextText(); strings.Count(got, "the context") != 1 {
		t.Errorf("the hook context holds the text %d times after /new, want once:\n%s", strings.Count(got, "the context"), got)
	}
}

// TestNewSessionWaitsForStragglerHook (D3a, `warn`): /new while a run_command's
// command_finished hook is still running waits for it; all hooks run in the order
// command_finished, then the old session's session_end (reason new), then the new
// session's session_start; the command_finished run carries the old id and its
// hook_ran line is in the old file, not the new one; no warning is shown.
func TestNewSessionWaitsForStragglerHook(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("cf", hook.EventCommandFinished), hkHook("se", hook.EventSessionEnd), hkHook("ss", hook.EventSessionStart))
	oldID := e.sessionID()
	started, gate := make(chan struct{}), make(chan struct{})
	e.behave = func(ctx context.Context, in hook.Input) hook.Result {
		if in.Event == hook.EventCommandFinished {
			close(started)
			select {
			case <-gate:
			case <-ctx.Done():
				return cancelledResult(ctx)
			}
		}
		return hkOK()
	}
	toolDone := make(chan agent.ToolResult, 1)
	go func() { toolDone <- e.runCommandCall(context.Background(), "echo", "hi") }()
	<-started

	newDone := make(chan error, 1)
	go func() { newDone <- e.newSess() }()
	// Negative check, 300 ms: /new must still be waiting for the straggler's hook.
	select {
	case err := <-newDone:
		t.Fatalf("NewSession returned (%v) while the old session's command_finished hook ran", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(gate)
	if err := <-newDone; err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if res := <-toolDone; !res.OK {
		t.Fatalf("the command failed: %s", res.Content)
	}
	newID := e.sessionID()

	calls := e.allCalls()
	if len(calls) != 3 || calls[0].Event != hook.EventCommandFinished || calls[1].Event != hook.EventSessionEnd || calls[2].Event != hook.EventSessionStart {
		t.Fatalf("runs = %+v, want command_finished, session_end, session_start", calls)
	}
	if calls[0].SessionID != oldID || calls[1].SessionID != oldID || calls[2].SessionID != newID {
		t.Errorf("session ids = %q, %q, %q, want old, old, new", calls[0].SessionID, calls[1].SessionID, calls[2].SessionID)
	}
	if got := calls[0].decode(t)["session_id"]; got != oldID {
		t.Errorf("command_finished payload session_id = %v, want the old id", got)
	}
	if got := calls[1].decode(t)["reason"]; got != EndReasonNew {
		t.Errorf("session_end reason = %v, want new", got)
	}
	old := e.hookLines(t, oldID)
	if len(old) != 2 || old[0]["event"] != hook.EventCommandFinished || old[1]["event"] != hook.EventSessionEnd {
		t.Errorf("old file's hook_ran lines = %v, want command_finished then session_end", old)
	}
	for _, l := range e.hookLines(t, newID) {
		if l["event"] == hook.EventCommandFinished {
			t.Errorf("the straggler's hook_ran line is in the new file: %v", l)
		}
	}
	if got := e.TakeNewSessionMessages(); len(got) != 0 {
		t.Errorf("buffered messages %v for a clean straggler", got)
	}
	if got := e.noticeTexts(t); len(got) != 0 {
		t.Errorf("warnings %v for a clean straggler", got)
	}
}

// TestNewSessionStragglerBlockFailsClosed (D3a invariant 3, `block`): the same with a
// command_finished hook that exits 3. The read-only latch is set; a read_only line is
// in the old file (before the seal) and one in the new file (after installSession);
// the hand-over holds an event.ReadOnly naming the hook and none was sent while
// NewSession ran; App.ReadOnly() reports the hook; in the new session apply_patch is
// refused and read_file works.
func TestNewSessionStragglerBlockFailsClosed(t *testing.T) {
	e := newHKEnv(t, "edits", hkBlock("cf", hook.EventCommandFinished), hkHook("se", hook.EventSessionEnd))
	oldID := e.sessionID()
	oldSess := e.currentHookSession()
	started, gate := make(chan struct{}), make(chan struct{})
	e.behave = func(ctx context.Context, in hook.Input) hook.Result {
		if in.Event != hook.EventCommandFinished {
			return hkOK()
		}
		close(started)
		<-gate
		return hkFail(ctx, in)
	}
	toolDone := make(chan agent.ToolResult, 1)
	go func() { toolDone <- e.runCommandCall(context.Background(), "echo", "hi") }()
	<-started
	newDone := make(chan error, 1)
	go func() { newDone <- e.newSess() }()
	hkUntil(t, "/new to start waiting for the straggler", func() bool { return oldSess.stateNow() == hookEnding })
	close(gate)
	if err := <-newDone; err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	<-toolDone
	newID := e.sessionID()

	got := e.ReadOnly()
	if got == nil || got.Hook != "cf" || got.Event != hook.EventCommandFinished || got.Reason != "exit status 3" {
		t.Fatalf("ReadOnly() = %+v, want the straggler's failure", got)
	}
	for _, id := range []string{oldID, newID} {
		lines := e.sessionLinesOfType(t, id, "read_only")
		if len(lines) != 1 || lines[0]["hook"] != "cf" || lines[0]["event"] != hook.EventCommandFinished {
			t.Errorf("session %s read_only lines = %v, want one naming cf", id, lines)
		}
	}
	// The new file's line follows installSession: it comes after the old session's
	// session_end in time, and before the new session's own hook lines (none here).
	if ro := readOnlyMsgs(e.TakeNewSessionMessages()); len(ro) == 0 || ro[0].Source != "cf" || ro[0].Event != hook.EventCommandFinished {
		t.Errorf("hand-over event.ReadOnly = %+v, want one naming cf", ro)
	}
	if evs := e.readOnlyEvents(t); len(evs) != 0 {
		t.Errorf("event.ReadOnly sent while NewSession ran: %+v", evs)
	}

	if res := invokeTool(context.Background(), e.App, "apply_patch", map[string]any{"diff": modifyA}); res.OK || res.ErrorKind != string(tool.KindPolicyDenied) {
		t.Errorf("apply_patch in the new session = %+v, want a read-only refusal", res)
	}
	if res := invokeTool(context.Background(), e.App, "read_file", map[string]any{"path": "a.go"}); !res.OK {
		t.Errorf("read_file in the new session = %+v, want it to work", res)
	}
}

// TestReadOnlyCarriedAcrossNewSession (D7, Read-only visible from state): the latch
// is set by a `block` patch_applied failure in an ordinary turn, and again by the
// old session's `block` session_end on /new. Then /new, twice. After each, the new
// session's file holds a read_only line naming the hook, the hand-over holds an
// event.ReadOnly naming it, and App.ReadOnly() is unchanged.
func TestReadOnlyCarriedAcrossNewSession(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hooks []config.HookConfig
		set   func(*testing.T, *hkEnv)
		want  ReadOnlyInfo
	}{
		{
			"block patch_applied in an ordinary turn",
			[]config.HookConfig{hkBlock("gate", hook.EventPatchApplied)},
			func(t *testing.T, e *hkEnv) {
				if res := applyPatchCall(t, e.App, modifyA); !res.OK {
					t.Fatalf("the patch failed: %s", res.Content)
				}
			},
			ReadOnlyInfo{Hook: "gate", Event: hook.EventPatchApplied, Reason: "exit status 3"},
		},
		{
			"block session_end of the old session on /new",
			[]config.HookConfig{hkBlock("gate", hook.EventSessionEnd)},
			func(*testing.T, *hkEnv) {},
			ReadOnlyInfo{Hook: "gate", Event: hook.EventSessionEnd, Reason: "exit status 3"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newHKEnv(t, "edits", tc.hooks...)
			e.behave = hkFail
			tc.set(t, e)
			e.TakeNewSessionMessages()
			for i := 1; i <= 2; i++ {
				if err := e.newSess(); err != nil {
					t.Fatalf("/new %d: %v", i, err)
				}
				got := e.ReadOnly()
				if got == nil || *got != tc.want {
					t.Fatalf("/new %d: ReadOnly() = %+v, want %+v", i, got, tc.want)
				}
				lines := e.sessionLinesOfType(t, e.sessionID(), "read_only")
				if len(lines) != 1 || lines[0]["hook"] != tc.want.Hook || lines[0]["event"] != tc.want.Event {
					t.Errorf("/new %d: the new file's read_only lines = %v, want one naming %s", i, lines, tc.want.Hook)
				}
				ro := readOnlyMsgs(e.TakeNewSessionMessages())
				if len(ro) == 0 {
					t.Errorf("/new %d: no event.ReadOnly in the hand-over", i)
				}
				for _, r := range ro {
					if !r.Active || r.Source != tc.want.Hook || r.Event != tc.want.Event || r.Reason != tc.want.Reason {
						t.Errorf("/new %d: event.ReadOnly = %+v, want one naming %+v", i, r, tc.want)
					}
				}
			}
		})
	}
}

// TestBlockSessionEndOnNewWritesReadOnlyToOldFile (D3 step 5): a `block` failure of
// the old session's session_end, fired by /new, sets the latch and writes its
// read_only line to the OLD session's file as well as the new one; a `warn` failure
// sets none.
func TestBlockSessionEndOnNewWritesReadOnlyToOldFile(t *testing.T) {
	e := newHKEnv(t, "ask", hkBlock("gate", hook.EventSessionEnd))
	e.behave = hkFail
	oldID := e.sessionID()
	if err := e.newSess(); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if lines := e.sessionLinesOfType(t, oldID, "read_only"); len(lines) != 1 || lines[0]["event"] != hook.EventSessionEnd {
		t.Errorf("old file's read_only lines = %v, want one for session_end", lines)
	}
	if e.ReadOnly() == nil {
		t.Error("the latch was not set")
	}
	if w := noticeMsgs(e.TakeNewSessionMessages()); len(w) != 1 || !strings.Contains(w[0], `hook "gate" (session_end) failed: exit status 3`) {
		t.Errorf("warning lines = %q, want the one line", w)
	}

	warn := newHKEnv(t, "ask", hkHook("gate", hook.EventSessionEnd))
	warn.behave = hkFail
	if err := warn.newSess(); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if warn.ReadOnly() != nil {
		t.Errorf("a warn session_end set the latch: %+v", warn.ReadOnly())
	}
}

// refuseStart is the runner behaviour that fails every session_start run and passes
// every other event.
func refuseStart(ctx context.Context, in hook.Input) hook.Result {
	if in.Event == hook.EventSessionStart {
		return hkFail(ctx, in)
	}
	return hkOK()
}

// refusedEnv builds an env whose /new has been refused by a `block` session_start
// hook named gate, and returns it with the old and the refused session's ids. A
// session_end hook is configured too, to see that none runs for the refused one.
func refusedEnv(t *testing.T) (e *hkEnv, oldID, refusedID string, err error) {
	t.Helper()
	e = newHKEnv(t, "ask", hkBlock("gate", hook.EventSessionStart), hkHook("se", hook.EventSessionEnd))
	e.behave = refuseStart
	oldID = e.sessionID()
	err = e.newSess()
	return e, oldID, e.sessionID(), err
}

// TestRefusedNewSessionFailsClosed (D7, N1): a failing `block` session_start on /new
// makes NewSession return a *RefusedError naming the hook (errors.Is ErrSessionRefused);
// then Submit makes no model call, RunTurn and ManualCompact refuse, and a tool call
// is refused, a read tool too; the refused session's file holds no turn line (its
// hook_ran line only); no session_end runs for it.
func TestRefusedNewSessionFailsClosed(t *testing.T) {
	e, oldID, refusedID, err := refusedEnv(t)
	if !errors.Is(err, ErrSessionRefused) {
		t.Fatalf("NewSession = %v, want an error that is ErrSessionRefused", err)
	}
	var re *RefusedError
	if !errors.As(err, &re) || re.Hook != "gate" || re.Event != hook.EventSessionStart || re.Reason != "exit status 3" {
		t.Fatalf("error = %#v, want a *RefusedError naming gate", err)
	}
	if e.Refused() != re {
		t.Error("App.Refused() is not the error NewSession returned")
	}
	if refusedID == oldID {
		t.Fatal("the new session was not installed: the refusal came too early to be the D7 case")
	}

	built := 0
	e.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		built++
		return nil, errors.New("no provider in this test")
	}
	text := re.Error()
	e.Submit("hello", getenvKey)
	if built != 0 {
		t.Errorf("Submit prepared a model call (%d providers built)", built)
	}
	if got := e.ManualCompact(getenvKey); got.Outcome != tui.ManualCompactFailed || got.Detail != text {
		t.Errorf("ManualCompact = %+v, want a refusal naming the hook", got)
	}
	probe := &probeModel{}
	e.RunTurn(&agent.Agent{Model: probe}, &agent.Conversation{}, "hello", compactionParams{})
	e.inFlight.Wait()
	if probe.calls.Load() != 0 {
		t.Error("RunTurn called the model of a refused app")
	}
	for _, name := range []string{"read_file", "apply_patch", "run_command"} {
		input := map[string]any{"path": "a.go"}
		switch name {
		case "apply_patch":
			input = map[string]any{"diff": modifyA}
		case "run_command":
			input = map[string]any{"argv": []string{"echo", "hi"}}
		}
		res := invokeTool(context.Background(), e.App, name, input)
		if res.OK || res.ErrorKind != string(tool.KindPolicyDenied) || res.Content != text {
			t.Errorf("%s: result = %+v, want the refusal naming the hook", name, res)
		}
	}

	for _, typ := range []string{"user.message", "turn.started", "tool.completed"} {
		if l := e.sessionLinesOfType(t, refusedID, typ); len(l) != 0 {
			t.Errorf("%s lines = %v in the refused session", typ, l)
		}
	}
	if l := e.hookLines(t, refusedID); len(l) != 1 || l[0]["event"] != hook.EventSessionStart || l[0]["exit_code"] != float64(3) {
		t.Errorf("the refused session's hook_ran lines = %v, want the failed session_start", l)
	}
	if w := noticeMsgs(e.TakeNewSessionMessages()); len(w) != 1 || !strings.Contains(w[0], `hook "gate" (session_start) failed: exit status 3`) {
		t.Errorf("hand-over warnings = %q, want the failed hook's line", w)
	}

	// One session_end ran, the old session's, with reason new; none for the refused
	// one, from /new or from the exit, whatever the reason.
	e.EndSession(context.Background(), EndReasonSignal)
	ends := e.callsFor(hook.EventSessionEnd)
	if len(ends) != 1 || ends[0].SessionID != oldID {
		t.Errorf("session_end runs = %+v, want exactly the old session's", ends)
	}
}

// probeModel is a model that counts the calls made to it and fails each one, so a
// test can assert that a refused app never reaches it, with an assertion that fails
// cleanly and not a panic in a goroutine.
type probeModel struct {
	calls atomic.Int32
}

func (*probeModel) Info() agent.ModelInfo { return agent.ModelInfo{} }

func (p *probeModel) Stream(context.Context, agent.Request, func(agent.Event)) error {
	p.calls.Add(1)
	return errors.New("the model was reached")
}

// TestNewSessionRefusesAtOnceWhenLatched (D7): once the app has refused a new
// session, a second /new returns the same *RefusedError with no hook run, no session
// file created and nothing buffered; the same when the latch was set directly.
func TestNewSessionRefusesAtOnceWhenLatched(t *testing.T) {
	e, _, refusedID, err := refusedEnv(t)
	if err == nil {
		t.Fatal("the first /new was not refused")
	}
	e.TakeNewSessionMessages()
	runs, files := len(e.allCalls()), e.sessionFileCount(t)

	for i := 0; i < 2; i++ {
		again := e.newSess()
		if !errors.Is(again, ErrSessionRefused) || again != error(e.Refused()) {
			t.Fatalf("second /new = %v, want the latch's *RefusedError", again)
		}
	}
	if got := len(e.allCalls()); got != runs {
		t.Errorf("%d hooks ran for a /new refused at once", got-runs)
	}
	if got := e.sessionFileCount(t); got != files {
		t.Errorf("session files = %d, want %d: a refused /new created one", got, files)
	}
	if got := e.sessionID(); got != refusedID {
		t.Errorf("the live session changed to %q", got)
	}
	if got := e.TakeNewSessionMessages(); len(got) != 0 {
		t.Errorf("a /new refused at step 1 buffered %v", got)
	}

	direct := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	direct.hooks.setRefused("gate", hook.EventSessionStart, "exit status 3")
	if err := direct.newSess(); !errors.Is(err, ErrSessionRefused) {
		t.Errorf("NewSession with the latch set = %v, want ErrSessionRefused", err)
	}
	if n := len(direct.allCalls()); n != 0 {
		t.Errorf("%d hooks ran", n)
	}
}

// TestEndSessionDuringNewSessionStart (D3 /new step 6, H36, H37; cases (b) and (c) of
// TestEndSessionDuringNewSessionHooks): a quit lands while the new session's
// session_start sleeps. NewSession returns errAppClosing, the hook is recorded
// `cancelled` in the NEW file, and no latch of either kind is set, whatever the
// hook's on_error (a quit is never exit 1). With `warn` the session was admitted, so
// EndSession fires session_end for the NEW session with the quit's reason; with
// `block` it was not, so none fires for it, and its file is kept with index.json
// back on the old session.
func TestEndSessionDuringNewSessionStart(t *testing.T) {
	for _, onError := range []string{config.HookOnErrorWarn, config.HookOnErrorBlock} {
		t.Run("on_error "+onError, func(t *testing.T) {
			ss := hkHook("ss", hook.EventSessionStart)
			ss.OnError = onError
			ss.Timeout = 60 * time.Second
			e := newHKEnv(t, "ask", ss, hkHook("se", hook.EventSessionEnd))
			// The old session holds a turn, so index.json can go back to it.
			store, _, err := e.ensureStore()
			if err != nil {
				t.Fatalf("ensureStore: %v", err)
			}
			for _, m := range []agent.Message{
				{Role: agent.RoleUser, Content: []agent.Block{{Kind: agent.BlockText, Text: "a turn"}}},
				{Role: agent.RoleAssistant, Content: []agent.Block{{Kind: agent.BlockText, Text: "an answer"}}},
			} {
				store.Record(agent.RecordAppend, m)
			}
			oldID := e.sessionID()
			started := make(chan struct{})
			e.behave = func(ctx context.Context, in hook.Input) hook.Result {
				if in.Event != hook.EventSessionStart {
					return hkOK()
				}
				close(started)
				<-ctx.Done()
				return cancelledResult(ctx)
			}
			newDone := make(chan error, 1)
			go func() { newDone <- e.newSess() }()
			<-started

			began := time.Now()
			e.EndSession(context.Background(), EndReasonExit)
			if d := time.Since(began); d > 10*time.Second {
				t.Errorf("EndSession took %v: it waited out the 60 s hook", d)
			}
			if err := <-newDone; err != errAppClosing {
				t.Fatalf("NewSession = %v, want errAppClosing", err)
			}
			newID := e.sessionID()
			if newID == oldID {
				t.Fatal("the new session was not installed before the hook ran")
			}
			if e.Refused() != nil || e.ReadOnly() != nil {
				t.Errorf("a quit set a latch: refused %v, read-only %+v", e.Refused(), e.ReadOnly())
			}
			// The cancelled session_start is the first line; with `warn` the session
			// was admitted, so its session_end line follows.
			lines := e.hookLines(t, newID)
			wantLines := 1
			if onError == config.HookOnErrorWarn {
				wantLines = 2
			}
			if len(lines) != wantLines || lines[0]["event"] != hook.EventSessionStart {
				t.Fatalf("new file's hook_ran lines = %v, want the cancelled session_start first (%d lines)", lines, wantLines)
			}
			if msg, _ := lines[0]["error"].(string); !strings.HasPrefix(msg, "cancelled") {
				t.Errorf("error = %q, want cancelled", msg)
			}
			ends := e.callsFor(hook.EventSessionEnd)
			if onError == config.HookOnErrorWarn {
				if len(ends) != 2 || ends[1].SessionID != newID || ends[1].decode(t)["reason"] != EndReasonExit {
					t.Errorf("session_end runs = %+v, want the old session's and the new one's with reason exit", ends)
				}
			} else if len(ends) != 1 || ends[0].SessionID != oldID {
				t.Errorf("session_end runs = %+v, want only the old session's: the new one was never admitted", ends)
			}

			e.Close()
			if _, err := os.Stat(session.SessionPath(e.layout.Root, e.layout.Workspace, newID)); err != nil {
				t.Errorf("the new session's file was lost: %v", err)
			}
			idx, err := session.ReadIndex(e.layout.Root)
			if err != nil {
				t.Fatalf("ReadIndex: %v", err)
			}
			if got := idx.Sessions[e.layout.Workspace].LastSessionID; got != oldID {
				t.Errorf("index.json points at %q, want the old session %q", got, oldID)
			}
		})
	}
}

// TestSessionStartStopsAtFirstBlockFailure (m85-d6 review W2, H46): when a `block`
// session_start hook fails, the hooks after it do not run, at the start and on /new
// alike; each of them has no hook_ran line; what the hooks before it supplied is not
// applied and no context card is sent.
func TestSessionStartStopsAtFirstBlockFailure(t *testing.T) {
	setup := func(t *testing.T) (*hkEnv, *[]string) {
		e := newHKEnv(t, "ask", hkStartHook("a"), hkBlockStart("b"), hkStartHook("c"))
		var ran []string
		e.say(func(name string) hook.Result {
			ran = append(ran, name)
			if name == "b" {
				return hook.Result{ExitCode: 3, Failure: hook.FailExit}
			}
			return hkSay(map[string]any{"context": "from " + name})
		})
		return e, &ran
	}
	names := func(lines []map[string]any) string {
		var out []string
		for _, l := range lines {
			out = append(out, l["name"].(string))
		}
		return strings.Join(out, ",")
	}

	t.Run("at the start", func(t *testing.T) {
		e, ran := setup(t)
		if err := e.RunSessionStart(context.Background(), nil); err == nil || !strings.Contains(err.Error(), `"b"`) {
			t.Fatalf("RunSessionStart = %v, want the stop naming b", err)
		}
		if got := strings.Join(*ran, ","); got != "a,b" {
			t.Errorf("hooks run = %s, want a,b (c must not run)", got)
		}
		if got := names(e.hookLines(t, e.sessionID())); got != "a,b" {
			t.Errorf("hook_ran lines for %s, want a,b only", got)
		}
		if got := e.HookContextText(); got != "" {
			t.Errorf("context %q applied for a session that did not start", got)
		}
		if n := len(e.cards(t)); n != 0 {
			t.Errorf("%d context cards for a session that did not start", n)
		}
	})

	t.Run("on /new", func(t *testing.T) {
		e, ran := setup(t)
		err := e.newSess()
		if !errors.Is(err, ErrSessionRefused) {
			t.Fatalf("NewSession = %v, want a refusal", err)
		}
		if got := strings.Join(*ran, ","); got != "a,b" {
			t.Errorf("hooks run = %s, want a,b (c must not run)", got)
		}
		if got := names(e.hookLines(t, e.sessionID())); got != "a,b" {
			t.Errorf("hook_ran lines for %s, want a,b only", got)
		}
		for _, m := range e.TakeNewSessionMessages() {
			if _, ok := m.(event.ContextAdded); ok {
				t.Error("a context card was handed over for a refused session")
			}
		}
	})
}

// hkBlockStart is a session_start hook with on_error = "block" whose fake runner key
// is "hk-"+name.
func hkBlockStart(name string) config.HookConfig {
	hc := hkStartHook(name)
	hc.OnError = config.HookOnErrorBlock
	return hc
}

// TestEndSessionKeepsBlockFailure (m85-d6 review W1, D7, H10): a `block` session_end
// that fails at exit is kept for EndBlockFailure with the hook and the reason; a
// `warn` one is not; the first of two wins; with no session_end run (a refused
// session, no hook) there is none.
func TestEndSessionKeepsBlockFailure(t *testing.T) {
	t.Run("block", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkBlock("gate", hook.EventSessionEnd), hkBlock("second", hook.EventSessionEnd))
		e.behave = hkFail
		e.EndSession(context.Background(), EndReasonExit)
		got := e.EndBlockFailure()
		if got == nil || got.Hook != "gate" || got.Reason != "exit status 3" {
			t.Fatalf("EndBlockFailure() = %+v, want the first block hook", got)
		}
		if want := `session_end hook "gate" failed and its on_error is "block": exit status 3`; got.Error() != want {
			t.Errorf("error = %q, want %q", got.Error(), want)
		}
		if e.ReadOnly() != nil {
			t.Errorf("a session_end failure set the read-only latch: %+v", e.ReadOnly())
		}
	})
	t.Run("warn", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkHook("gate", hook.EventSessionEnd))
		e.behave = hkFail
		e.EndSession(context.Background(), EndReasonExit)
		if got := e.EndBlockFailure(); got != nil {
			t.Errorf("a warn failure was kept: %+v", got)
		}
	})
	t.Run("passing block hook", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkBlock("gate", hook.EventSessionEnd))
		e.EndSession(context.Background(), EndReasonExit)
		if got := e.EndBlockFailure(); got != nil {
			t.Errorf("a passing hook left a failure: %+v", got)
		}
	})
	t.Run("refused session", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkBlock("gate", hook.EventSessionEnd))
		e.behave = hkFail
		e.hooks.setRefused("x", hook.EventSessionStart, "exit status 3")
		e.EndSession(context.Background(), EndReasonExit)
		if got := e.EndBlockFailure(); got != nil {
			t.Errorf("EndBlockFailure() = %+v for a refused session that ran no hook", got)
		}
	})
	t.Run("no hook configured", func(t *testing.T) {
		e := newHKEnv(t, "ask")
		e.EndSession(context.Background(), EndReasonExit)
		if got := e.EndBlockFailure(); got != nil {
			t.Errorf("EndBlockFailure() = %+v with no host", got)
		}
	})
}

// TestHookCutByRootCancelSetsNoLatch (m85-d6 review W4, D3 exit order step 2): a
// `block` tool-side hook that fails because the root context is done (the headless
// driver cancels it before EndSession's BeginEnd runs) sets no read-only latch, as
// one cut by closing does not. The control: the same hook failing with its own exit
// status sets it. The decision is blocksToolEvent's, tested directly: a patch cannot
// be applied once the root context is done (the tool call is refused first), so the
// rule is checked at the function that holds it, for each of its inputs.
func TestHookCutByRootCancelSetsNoLatch(t *testing.T) {
	block := hkBlock("gate", hook.EventPatchApplied)
	warn := hkHook("gate", hook.EventPatchApplied)
	e := newHKEnv(t, "edits", block)
	if !e.hooks.blocksToolEvent(block) {
		t.Fatal("control: a live app's block patch_applied hook does not latch")
	}
	if e.hooks.blocksToolEvent(warn) {
		t.Error("a warn hook latches")
	}
	other := hkBlock("gate", hook.EventSessionEnd)
	if e.hooks.blocksToolEvent(other) {
		t.Error("a session_end hook latches through the tool-event rule")
	}
	e.rootCancel()
	if e.hooks.isClosing() {
		t.Fatal("control: closing is set")
	}
	if e.hooks.blocksToolEvent(block) {
		t.Error("a hook cut by a done root context latches")
	}
	if e.hooks.blocksOnNew(hkBlock("gate", hook.EventSessionEnd)) {
		t.Error("a session_end cut by a done root context latches on /new")
	}
}

// TestRootCancelCountsAsQuitForWarningsAndRefusal (m85-d6 review 5 S-1, D3 exit order
// step 2, H36): the headless driver's SIGINT fallback cancels the root before
// BeginEnd, so closing is still clear while a hook it kills fails as `cancelled`.
// That hook shows no warning (quitBegun, not isClosing), sets no latch, and a refusal
// is never latched for a quit that has begun this way. The control, with the root
// live, warns for the same failure.
func TestRootCancelCountsAsQuitForWarningsAndRefusal(t *testing.T) {
	// run returns the app and the warning lines notify produced. A collector, not the
	// frontend's notices, is read: with the root cancelled the outbox sends nothing,
	// which would make "no warning" true for the wrong reason.
	run := func(t *testing.T, cancelRoot bool) (*hkEnv, []string) {
		t.Helper()
		e := newHKEnv(t, "edits", hkBlock("gate", hook.EventPatchApplied))
		stop := e.CollectWarnings()
		started := make(chan struct{})
		e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
			close(started)
			if !cancelRoot {
				return hkFail(ctx, hook.Input{})
			}
			<-ctx.Done()
			return cancelledResult(ctx)
		}
		done := make(chan agent.ToolResult, 1)
		go func() {
			done <- invokeTool(context.Background(), e.App, "apply_patch", map[string]any{"diff": modifyA})
		}()
		<-started
		if cancelRoot {
			e.CancelRoot()
		}
		<-done
		if e.hooks.isClosing() {
			t.Fatal("control: closing is set")
		}
		return e, stop()
	}

	t.Run("cut by the root: no warning, no latch", func(t *testing.T) {
		e, w := run(t, true)
		if len(w) != 0 {
			t.Errorf("warnings = %q for a hook the root's cancel cut, want none", w)
		}
		if e.ReadOnly() != nil {
			t.Errorf("latch = %+v for a hook the root's cancel cut", e.ReadOnly())
		}
	})
	t.Run("control: the same failure with a live root warns and latches", func(t *testing.T) {
		e, w := run(t, false)
		if len(w) != 1 {
			t.Errorf("warnings = %q, want the one line", w)
		}
		if e.ReadOnly() == nil {
			t.Error("a block failure with a live root set no latch")
		}
	})
	t.Run("a refusal is not latched after the root is cancelled", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
		e.rootCancel()
		if r, set := e.hooks.setRefused("gate", hook.EventSessionStart, "exit status 3"); set || r != nil {
			t.Errorf("setRefused = %v, %v with the root done, want nil and false", r, set)
		}
		if e.Refused() != nil {
			t.Error("the refused latch is set for a quit")
		}
	})
}

// TestQuitChecksCountACancelledRoot (m85-d6 review 7 W-2, review 5 S-1): each place
// that asks "has a quit begun?" counts a cancelled root context as one, with closing
// still clear (the headless SIGINT fallback cancels the root before BeginEnd). One
// subtest per place; each fails if that place is turned back into isClosing(). A
// control with a live root, where there is one, shows the same setup does act when no
// quit has begun, so "nothing happened" is not true for the wrong reason.
//
// The warnings are read from a collector, not from the frontend: with the root
// cancelled the outbox sends nothing, which would make "no warning" true for any
// reason.
func TestQuitChecksCountACancelledRoot(t *testing.T) {
	const timeout = 60 * time.Second

	// The seal's warning loop (hookSession.end): a registered run that never reached
	// its hook when the session ended.
	t.Run("seal warning loop", func(t *testing.T) {
		for _, cancelRoot := range []bool{true, false} {
			e := newHKEnv(t, "ask", hkBlock("gate", hook.EventPatchApplied))
			stop := e.CollectWarnings()
			sess := e.currentHookSession()
			if _, ok := sess.begin("apply_patch"); !ok {
				t.Fatal("begin refused")
			}
			if cancelRoot {
				e.rootCancel()
			}
			sess.end(10 * time.Millisecond)
			w := stop()
			if e.hooks.isClosing() {
				t.Fatal("control: closing is set")
			}
			switch {
			case cancelRoot && (len(w) != 0 || e.ReadOnly() != nil):
				t.Errorf("a seal after the root's cancel warned %q or latched %+v", w, e.ReadOnly())
			case !cancelRoot && (len(w) != 1 || e.ReadOnly() == nil):
				t.Errorf("control: a seal with a live root warned %q and latched %+v, want one warning and the latch", w, e.ReadOnly())
			}
		}
	})

	// runEventRead's cutting-state branch: a hook that never started because its
	// session was being cut. The state is set directly: the branch is reached in
	// production only by a race between end's cut and the run's loop, and setting it
	// makes the test deterministic.
	t.Run("cutting-state warning", func(t *testing.T) {
		for _, cancelRoot := range []bool{true, false} {
			e := newHKEnv(t, "ask", hkHook("a", hook.EventPatchApplied), hkHook("b", hook.EventPatchApplied))
			stop := e.CollectWarnings()
			sess := e.currentHookSession()
			run, ok := sess.begin("apply_patch")
			if !ok {
				t.Fatal("begin refused")
			}
			sess.mu.Lock()
			sess.state = hookCutting
			sess.mu.Unlock()
			if cancelRoot {
				e.rootCancel()
			}
			failures := e.hooks.runEvent(context.Background(), sess, run, hook.EventPatchApplied,
				hook.PatchApplied{Common: e.hooks.common(sess)})
			sess.finish(run)
			w := stop()
			if len(failures) != 2 {
				t.Fatalf("failures = %d, want one per hook that never started", len(failures))
			}
			if want := map[bool]int{true: 0, false: 2}[cancelRoot]; len(w) != want {
				t.Errorf("root cancelled %v: warnings = %q, want %d", cancelRoot, w, want)
			}
		}
	})

	// endOldSession's first check: after the stragglers are ended and before the old
	// session's session_end. A quit there fires none, so the old file gets no line for
	// it and it is not marked fired. The control, a live root, fires it.
	t.Run("endOldSession before session_end", func(t *testing.T) {
		for _, cancelRoot := range []bool{true, false} {
			e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
			old, id := e.currentHookSession(), e.sessionID()
			if cancelRoot {
				e.rootCancel()
			}
			err := e.hooks.endOldSession(old)
			if e.hooks.isClosing() {
				t.Fatal("control: closing is set")
			}
			lines := e.hookLines(t, id)
			if cancelRoot {
				if err != errAppClosing {
					t.Fatalf("endOldSession = %v, want errAppClosing", err)
				}
				if len(lines) != 0 {
					t.Errorf("old file's hook_ran lines = %v, want none: the quit began before session_end", lines)
				}
				if old.markEndFired() {
					t.Error("session_end was marked fired for a quit that began before it")
				}
				continue
			}
			if err != nil {
				t.Fatalf("control: endOldSession with a live root = %v, want nil", err)
			}
			if len(lines) != 1 {
				t.Errorf("control: old file's hook_ran lines = %v, want the one session_end run", lines)
			}
			if !old.markEndFired() {
				t.Error("control: session_end was not marked fired with a live root")
			}
		}
	})

	// endOldSession's second check: the root is cancelled while the old session's
	// session_end runs. It is cut, and the call reports the quit; a `block` hook
	// sets no latch.
	t.Run("endOldSession after session_end", func(t *testing.T) {
		se := hkBlock("se", hook.EventSessionEnd)
		se.Timeout = timeout
		e := newHKEnv(t, "ask", se)
		started := make(chan struct{})
		e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
			close(started)
			<-ctx.Done()
			return cancelledResult(ctx)
		}
		done := make(chan error, 1)
		old := e.currentHookSession()
		go func() { done <- e.hooks.endOldSession(old) }()
		<-started
		e.rootCancel()
		if err := <-done; err != errAppClosing {
			t.Errorf("endOldSession = %v, want errAppClosing", err)
		}
		if e.hooks.isClosing() {
			t.Fatal("control: closing is set")
		}
		if e.ReadOnly() != nil {
			t.Errorf("a quit cut the session_end and set the latch %+v", e.ReadOnly())
		}
	})

	// adoptNewSession's check after session_start: the root is cancelled while the new
	// session's hook runs, so NewSession reports the quit, whatever on_error says.
	// Only the `warn` case reaches the check: a `block` failure is also caught by
	// setRefused, which tests the root itself, so that subtest passes either way and
	// pins the outcome (no refusal) and not this line.
	for _, onError := range []string{config.HookOnErrorWarn, config.HookOnErrorBlock} {
		t.Run("adoptNewSession after session_start, on_error "+onError, func(t *testing.T) {
			ss := hkHook("ss", hook.EventSessionStart)
			ss.OnError = onError
			ss.Timeout = timeout
			e := newHKEnv(t, "ask", ss)
			started := make(chan struct{})
			e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
				close(started)
				<-ctx.Done()
				return cancelledResult(ctx)
			}
			done := make(chan error, 1)
			go func() { done <- e.newSess() }()
			<-started
			e.rootCancel()
			if err := <-done; err != errAppClosing {
				t.Errorf("NewSession = %v, want errAppClosing", err)
			}
			if e.hooks.isClosing() {
				t.Fatal("control: closing is set")
			}
			if e.Refused() != nil || e.ReadOnly() != nil {
				t.Errorf("a quit set a latch: refused %v, read-only %+v", e.Refused(), e.ReadOnly())
			}
		})
	}
}

// TestQuitDuringNewKeepsReadOnlyForExitTail (m85-d6 review 7 W-1, D7): a quit lands
// while /new's session_start runs, after the old session's `block` session_end has
// failed and latched read-only. The TUI never handles the /new's done message, so the
// exit tail prints what /new produced: the failure's warning line and the read-only
// state, once, in that order, though two events announced it (the latch and the new
// session's carry-over). The control, a `warn` session_end, holds the warning only.
func TestQuitDuringNewKeepsReadOnlyForExitTail(t *testing.T) {
	for _, block := range []bool{true, false} {
		endHook := hkHook("gate", hook.EventSessionEnd)
		if block {
			endHook = hkBlock("gate", hook.EventSessionEnd)
		}
		ss := hkHook("ss", hook.EventSessionStart)
		ss.Timeout = 60 * time.Second
		e := newHKEnv(t, "ask", endHook, ss)
		started := make(chan struct{})
		e.behave = func(ctx context.Context, in hook.Input) hook.Result {
			if in.Event == hook.EventSessionEnd {
				return hkFail(ctx, in)
			}
			close(started)
			<-ctx.Done()
			return cancelledResult(ctx)
		}
		newDone := make(chan error, 1)
		go func() { newDone <- e.newSess() }()
		hkAwait(t, started, "/new's session_start hook to start")

		// What cmd/kirsch's endTUI does first: the capture begins, then the exit runs.
		e.BeginWarningCapture()
		e.EndSession(context.Background(), EndReasonExit)
		if err := hkAwait(t, newDone, "NewSession to return after the quit"); err != errAppClosing {
			t.Fatalf("block %v: NewSession = %v, want errAppClosing", block, err)
		}

		got := e.UndeliveredNewLines()
		wantLen := 1
		if block {
			wantLen = 2
		}
		if len(got) != wantLen {
			t.Fatalf("block %v: undelivered = %+v, want %d items", block, got, wantLen)
		}
		if got[0].ReadOnly != nil || !strings.Contains(got[0].Text, `hook "gate" (session_end) failed: exit status 3`) {
			t.Errorf("block %v: first item = %+v, want the session_end warning line", block, got[0])
		}
		if block {
			ro := got[1].ReadOnly
			if ro == nil || !ro.Active || ro.Source != "gate" || ro.Event != hook.EventSessionEnd || ro.Reason != "exit status 3" {
				t.Errorf("second item = %+v, want the read-only state of the gate hook, once", got[1])
			}
		}
	}
}

// TestQuitDuringNewReadOnlyWhenCaptureBeganFirst (m85-d6 review 7-p W-a, D7): the exit
// capture begins while /new's old session_end hook still runs, before its `block`
// failure latches read-only; a quit then cuts the new session's session_start. The
// capture holds the failure's warning line, once, but no capture holds an
// event.ReadOnly, so the read-only state must come back from UndeliveredNewLines, once
// and alone: the warning is not returned a second time.
func TestQuitDuringNewReadOnlyWhenCaptureBeganFirst(t *testing.T) {
	ss := hkHook("ss", hook.EventSessionStart)
	ss.Timeout = 60 * time.Second
	e := newHKEnv(t, "ask", hkBlock("gate", hook.EventSessionEnd), ss)
	endStarted := make(chan struct{})
	endGo := make(chan struct{})
	startStarted := make(chan struct{})
	var endOnce sync.Once
	e.behave = func(ctx context.Context, in hook.Input) hook.Result {
		if in.Event == hook.EventSessionEnd {
			// Only /new's session_end waits and fails. The quit's own EndSession fires one
			// too, after endGo is closed; it succeeds, so the capture holds /new's warning
			// alone.
			first := false
			endOnce.Do(func() { first = true; close(endStarted) })
			// Ends on ctx too, so a quit or the hook's own timeout cuts it as it would a
			// real hook, and on a bound, so a missed release fails the test by name.
			hkHookWait(ctx, t, endGo, "endGo (the release of /new's session_end hook)")
			if first {
				return hkFail(ctx, in)
			}
			return hkOK()
		}
		close(startStarted)
		<-ctx.Done()
		return cancelledResult(ctx)
	}
	newDone := make(chan error, 1)
	go func() { newDone <- e.newSess() }()
	hkAwait(t, endStarted, "endStarted (/new's session_end hook to start)")
	e.BeginWarningCapture() // before the failure: the latch is not set yet
	if e.ReadOnly() != nil {
		t.Fatal("precondition: the latch is already set")
	}
	close(endGo)
	hkAwait(t, startStarted, "startStarted (the new session's session_start hook to start)")
	e.EndSession(context.Background(), EndReasonExit)
	if err := hkAwait(t, newDone, "NewSession to return after the quit"); err != errAppClosing {
		t.Fatalf("NewSession = %v, want errAppClosing", err)
	}

	got := e.UndeliveredNewLines()
	if len(got) != 1 || got[0].ReadOnly == nil {
		t.Fatalf("undelivered = %+v, want the read-only state alone", got)
	}
	if ro := got[0].ReadOnly; !ro.Active || ro.Source != "gate" || ro.Event != hook.EventSessionEnd || ro.Reason != "exit status 3" {
		t.Errorf("read-only item = %+v, want the state of the gate hook", ro)
	}
	captured := e.CapturedWarnings()
	if len(captured) != 1 || !strings.Contains(captured[0], `hook "gate" (session_end) failed: exit status 3`) {
		t.Errorf("captured = %q, want the session_end warning once", captured)
	}
}

// TestEndIdempotentWhenSealed (D3a, 2d-S2): end on a session that is already sealed
// returns at once, writes no line, sets no latch and warns nothing.
func TestEndIdempotentWhenSealed(t *testing.T) {
	e := newHKEnv(t, "ask", hkBlock("gate", hook.EventPatchApplied))
	sess := e.currentHookSession()
	if _, ok := sess.begin("apply_patch"); !ok {
		t.Fatal("begin refused")
	}
	sess.end(10 * time.Millisecond) // seals; writes the outstanding run's line and sets the latch
	if sess.stateNow() != hookSealed {
		t.Fatal("end did not seal the session")
	}
	id := e.sessionID()
	hookLines, roLines := len(e.hookLines(t, id)), len(e.sessionLinesOfType(t, id, "read_only"))
	notices := len(e.noticeTexts(t))
	latch := e.ReadOnly()
	if latch != nil {
		want := *latch
		defer func() {
			if got := e.ReadOnly(); got == nil || *got != want {
				t.Errorf("end on a sealed session changed the latch to %+v, want %+v", got, want)
			}
		}()
	}
	if latch == nil {
		t.Fatal("control: the seal set no latch for the outstanding block hook")
	}

	began := time.Now()
	sess.end(time.Minute)
	if d := time.Since(began); d > 5*time.Second {
		t.Errorf("end on a sealed session took %v, want it to return at once", d)
	}
	if got := len(e.hookLines(t, id)); got != hookLines {
		t.Errorf("hook_ran lines went from %d to %d", hookLines, got)
	}
	if got := len(e.sessionLinesOfType(t, id, "read_only")); got != roLines {
		t.Errorf("read_only lines went from %d to %d", roLines, got)
	}
	if got := len(e.noticeTexts(t)); got != notices {
		t.Errorf("warnings went from %d to %d", notices, got)
	}
}

// TestSubmitChecksRefusedAfterTheLock (m85-d6 review S1): a prompt that passed
// Submit's first refused check and then found the lock free after a /new refused the
// session is refused too, with no model call. The test sets the latch between the
// two, through the seam Submit offers there.
func TestSubmitChecksRefusedAfterTheLock(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	built := 0
	e.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		built++
		return nil, errors.New("no provider in this test")
	}
	e.beforeSubmitLockHook = func() { e.hooks.setRefused("gate", hook.EventSessionStart, "exit status 3") }
	e.Submit("hello", getenvKey)
	e.noticeTexts(t) // flush the outbox
	e.mu.Lock()
	var kinds []string
	for _, m := range e.msgs {
		if te, ok := m.(tui.TurnErrorMsg); ok {
			kinds = append(kinds, te.Kind)
		}
	}
	e.mu.Unlock()
	if built != 0 {
		t.Errorf("the provider was built %d times: the prompt reached the model path", built)
	}
	if len(kinds) != 1 || kinds[0] != "refused" {
		t.Errorf("turn errors = %v, want one refused", kinds)
	}
}

// TestResumeAfterRefusedNewSessionOpensLastRealSession (the /new half of the m85-d5
// carry-in; the start's half is TestResumeAfterBlockedStartOpensLastRealSession):
// after a /new that a `block` session_start refused, `kirsch resume` opens the last
// session that holds turns. The refused session's file is kept with its hook_ran
// line as the audit record.
func TestResumeAfterRefusedNewSessionOpensLastRealSession(t *testing.T) {
	first := newHKEnv(t, "ask", hkBlock("gate", hook.EventSessionStart))
	first.behave = refuseStart
	store, _, err := first.ensureStore()
	if err != nil {
		t.Fatalf("ensureStore: %v", err)
	}
	for _, m := range []agent.Message{
		{Role: agent.RoleUser, Content: []agent.Block{{Kind: agent.BlockText, Text: "a turn to resume"}}},
		{Role: agent.RoleAssistant, Content: []agent.Block{{Kind: agent.BlockText, Text: "an answer"}}},
	} {
		store.Record(agent.RecordAppend, m)
	}
	if err := store.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	realID := first.sessionID()
	if err := first.newSess(); !errors.Is(err, ErrSessionRefused) {
		t.Fatalf("NewSession = %v, want a refusal", err)
	}
	refusedID := first.sessionID()
	first.Close()

	if l := first.hookLines(t, refusedID); len(l) != 1 || l[0]["event"] != hook.EventSessionStart {
		t.Errorf("the refused session's file lost its hook line: %v", l)
	}

	cfg := first.cfg
	cfg.Hooks = nil
	resume := &hkEnv{repo: first.repo, storage: first.storage}
	resume.App = New(first.ws, cfg, telemetry.Disabled())
	resume.sendFn = func(any) {}
	t.Cleanup(resume.Close)
	if err := resume.ResumeLastSession(); err != nil {
		t.Fatalf("ResumeLastSession: %v", err)
	}
	if got := resume.sessionID(); got != realID {
		t.Errorf("resume opened %q, want the last session that holds turns %q (not the refused %q)", got, realID, refusedID)
	}
}

// TestNoNewSessionHookRunsWhenNoHost:/new with no hook configured is unchanged:
// no host, nothing buffered, no read_only line.
func TestNoNewSessionHookRunsWhenNoHost(t *testing.T) {
	e := newHKEnv(t, "ask")
	if err := e.newSess(); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if got := e.TakeNewSessionMessages(); got != nil {
		t.Errorf("hand-over = %v with no host", got)
	}
	if e.Refused() != nil || e.ReadOnly() != nil || e.EndBlockFailure() != nil {
		t.Error("a latch with no host")
	}
}
