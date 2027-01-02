package app

// Tests for the failure modes of m85-d6 build A (hooks.go, app.go): `warn` shows one
// line and goes on; `block` stops a session_start and puts the session in read-only
// state for the tool-side events; the read-only latch refuses every tool that is not
// a read tool and lets the read tools run; the sessionRefused latch makes the app
// refuse every prompt, turn, compaction and tool call by itself.
//
// Every test runs the host with the fake runner of hooks_test.go. The refused latch
// is set directly through the host (build B's /new sets it in production).

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/hook"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
)

// hkBlock is hkHook with on_error = "block".
func hkBlock(name, ev string) config.HookConfig {
	hc := hkHook(name, ev)
	hc.OnError = config.HookOnErrorBlock
	return hc
}

// hkFail is the result of a hook that exited 3 and said "refused" on stderr.
func hkFail(context.Context, hook.Input) hook.Result {
	return hook.Result{ExitCode: 3, Failure: hook.FailExit, Stderr: []byte("refused\nmore")}
}

// sessionLinesOfType returns the lines of type typ in session id's file, in file
// order, after flushing the store when id is the live session.
func (e *hkEnv) sessionLinesOfType(t *testing.T, id, typ string) []map[string]any {
	t.Helper()
	e.storeMu.Lock()
	cur, st := e.currentSessionID, e.store
	e.storeMu.Unlock()
	if id == cur && st != nil {
		if err := st.Flush(); err != nil {
			t.Fatalf("Flush: %v", err)
		}
	}
	matches, err := filepath.Glob(filepath.Join(e.storage, "*", id+".jsonl"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("session file of %s: %v, %v", id, matches, err)
	}
	lines, err := readSessionLines(matches[0])
	if err != nil {
		t.Fatalf("read session file: %v", err)
	}
	var out []map[string]any
	for _, l := range lines {
		if l["type"] == typ {
			out = append(out, l)
		}
	}
	return out
}

// readOnlyEvents returns the event.ReadOnly values the frontend has received, after
// the outbox has delivered what was queued before this call.
func (e *hkEnv) readOnlyEvents(t *testing.T) []event.ReadOnly {
	t.Helper()
	e.noticeTexts(t) // flushes the outbox
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []event.ReadOnly
	for _, m := range e.msgs {
		if r, ok := m.(event.ReadOnly); ok {
			out = append(out, r)
		}
	}
	return out
}

// TestWarnShowsOneLineAndGoesOn: a failing `warn` hook of a tool-side event shows
// exactly one warning line in the D7 format, sets no latch, writes no read_only line,
// sends no event.ReadOnly, and leaves the call's result and the next call alone.
func TestWarnShowsOneLineAndGoesOn(t *testing.T) {
	e := newHKEnv(t, "edits", hkHook("gate", hook.EventPatchApplied))
	e.behave = hkFail

	res := applyPatchCall(t, e.App, modifyA)
	if !res.OK {
		t.Fatalf("the patch failed: %s", res.Content)
	}
	if strings.Contains(res.Content, "read-only") {
		t.Errorf("a warn failure put read-only text in the result: %q", res.Content)
	}
	if res2 := applyPatchCall(t, e.App, createNew); !res2.OK {
		t.Fatalf("the next patch was refused after a warn failure: %s", res2.Content)
	}

	got := e.noticeTexts(t)
	want := `hook "gate" (patch_applied) failed: exit status 3: refused`
	if len(got) != 2 || got[0] != want || got[1] != want {
		t.Errorf("warning lines = %q, want the line %q once for each of the two patches", got, want)
	}
	if e.ReadOnly() != nil {
		t.Errorf("a warn hook set the read-only latch: %+v", e.ReadOnly())
	}
	if lines := e.sessionLinesOfType(t, e.sessionID(), "read_only"); len(lines) != 0 {
		t.Errorf("read_only lines = %v for a warn hook", lines)
	}
	if evs := e.readOnlyEvents(t); len(evs) != 0 {
		t.Errorf("event.ReadOnly sent for a warn hook: %+v", evs)
	}
}

// TestWarnStderrFirstLineCutAt120Bytes: the warning line carries the first line of
// stderr only, with every control character shown quoted and the quoted text cut to
// at most 120 bytes (D7, H16). The cut is made after the quoting and falls between
// characters: a stderr of escapes cannot make the shown text longer than 120 bytes,
// and neither a UTF-8 character nor an escape is split.
func TestWarnStderrFirstLineCutAt120Bytes(t *testing.T) {
	const prefix = `hook "gate" (patch_applied) failed: exit status 3: `
	for _, tc := range []struct {
		name   string
		stderr string
		want   string // the stderr part of the line
	}{
		{
			// x, ESC (shown as \x1b: 4 bytes), "[31m" and a's: the quoted text is cut at
			// 120 bytes, not the raw text, so 111 a's follow the 9 bytes before them.
			"escape and a long run", "x\x1b[31m" + strings.Repeat("a", 130) + "\nsecond line",
			`x\x1b[31m` + strings.Repeat("a", 120-len(`x\x1b[31m`)),
		},
		{
			// 40 escapes quote to 160 bytes; 30 of them fit in 120 and none is cut in
			// two. The old rule (cut the raw text at 120, then quote) gave 480 bytes.
			"only escapes", strings.Repeat("\x1b", 40) + "\nmore",
			strings.Repeat(`\x1b`, 30),
		},
		{
			// 119 a's then a two-byte character: the character would end at byte 121, so
			// it is left out whole.
			"a character straddling the limit", strings.Repeat("a", 119) + "é" + "tail",
			strings.Repeat("a", 119),
		},
		{
			// An escape that would end past the limit is left out whole too, not shown
			// as a stub such as \x1.
			"an escape straddling the limit", strings.Repeat("a", 118) + "\x1b" + "tail",
			strings.Repeat("a", 118),
		},
		{
			"exactly 120 bytes", strings.Repeat("a", 120) + "\nmore",
			strings.Repeat("a", 120),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newHKEnv(t, "edits", hkHook("gate", hook.EventPatchApplied))
			e.behave = func(context.Context, hook.Input) hook.Result {
				return hook.Result{ExitCode: 3, Failure: hook.FailExit, Stderr: []byte(tc.stderr)}
			}
			if res := applyPatchCall(t, e.App, modifyA); !res.OK {
				t.Fatalf("the patch failed: %s", res.Content)
			}
			got := e.noticeTexts(t)
			if len(got) != 1 || !strings.HasPrefix(got[0], prefix) {
				t.Fatalf("warning lines = %q, want one with prefix %q", got, prefix)
			}
			rest := strings.TrimPrefix(got[0], prefix)
			if rest != tc.want {
				t.Errorf("stderr part = %q, want %q", rest, tc.want)
			}
			if len(rest) > 120 {
				t.Errorf("stderr part is %d bytes, want at most 120", len(rest))
			}
			if strings.ContainsAny(got[0], "\x1b\n") || strings.Contains(got[0], "second") {
				t.Errorf("the line holds a raw control character or the second stderr line: %q", got[0])
			}
		})
	}
}

// TestBlockToolEventSetsReadOnly: a failing `block` hook on patch_applied or
// command_finished sets the read-only latch, once, writes one read_only line to the
// failing session's file, sends one event.ReadOnly naming the hook and the event,
// and tells the model in the result of the call that caused it.
func TestBlockToolEventSetsReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name string
		ev   string
		run  func(*testing.T, *hkEnv) agent.ToolResult
	}{
		{"patch_applied", hook.EventPatchApplied, func(t *testing.T, e *hkEnv) agent.ToolResult {
			return applyPatchCall(t, e.App, modifyA)
		}},
		{"command_finished", hook.EventCommandFinished, func(t *testing.T, e *hkEnv) agent.ToolResult {
			return e.runCommandCall(context.Background(), "echo", "hi")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newHKEnv(t, "edits", hkBlock("gate", tc.ev))
			e.behave = hkFail
			id := e.sessionID()

			res := tc.run(t, e)
			if !res.OK {
				t.Fatalf("the call that caused the latch failed itself: %s", res.Content)
			}
			for _, want := range []string{"read-only", `"gate"`, tc.ev, "exit status 3"} {
				if !strings.Contains(res.Content, want) {
					t.Errorf("the result does not say %q: %q", want, res.Content)
				}
			}
			got := e.ReadOnly()
			if got == nil || got.Hook != "gate" || got.Event != tc.ev || got.Reason != "exit status 3" {
				t.Fatalf("ReadOnly() = %+v", got)
			}

			lines := e.sessionLinesOfType(t, id, "read_only")
			if len(lines) != 1 || lines[0]["hook"] != "gate" || lines[0]["event"] != tc.ev || lines[0]["reason"] != "exit status 3" {
				t.Errorf("read_only lines = %v, want one naming gate, %s and the reason", lines, tc.ev)
			}
			evs := e.readOnlyEvents(t)
			if len(evs) != 1 || !evs[0].Active || evs[0].Source != "gate" || evs[0].Event != tc.ev || evs[0].Reason != "exit status 3" {
				t.Errorf("event.ReadOnly = %+v, want one naming gate, %s and the reason", evs, tc.ev)
			}
			// The warning line is shown as well, once (D7: a failure shows one warning
			// line whatever on_error says).
			if w := e.noticeTexts(t); len(w) != 1 || !strings.Contains(w[0], `hook "gate" (`+tc.ev+`) failed: exit status 3`) {
				t.Errorf("warning lines = %q", w)
			}
		})
	}
}

// TestReadOnlyRefusesNonReadToolsAndKeepsReadToolsWorking: with the latch set,
// apply_patch, run_command and a tool the host has never heard of are refused as
// policy_denied with the hook named, and no hook runs for a refused call; read_file,
// list_files, search_code, git_status and git_diff still work (D7).
func TestReadOnlyRefusesNonReadToolsAndKeepsReadToolsWorking(t *testing.T) {
	e := newHKEnv(t, "edits", hkBlock("gate", hook.EventPatchApplied), hkHook("cf", hook.EventCommandFinished))
	e.behave = hkFail
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("the first patch failed: %s", res.Content)
	}
	if e.ReadOnly() == nil {
		t.Fatal("the latch was not set")
	}
	hookRuns := len(e.allCalls())

	refused := []struct {
		name  string
		input map[string]any
	}{
		{"apply_patch", map[string]any{"diff": createNew}},
		{"run_command", map[string]any{"argv": []string{"touch", "refused.txt"}}},
		{"git_commit", map[string]any{"message": "a future tool"}},
	}
	for _, c := range refused {
		res := invokeTool(context.Background(), e.App, c.name, c.input)
		if res.OK || res.ErrorKind != string(tool.KindPolicyDenied) {
			t.Errorf("%s: result = %+v, want a policy_denied refusal", c.name, res)
		}
		for _, want := range []string{"read-only", `"gate"`, hook.EventPatchApplied, "exit status 3"} {
			if !strings.Contains(res.Content, want) {
				t.Errorf("%s: the refusal does not say %q: %q", c.name, want, res.Content)
			}
		}
	}
	for _, name := range []string{"new.go", "refused.txt"} {
		if _, err := os.Lstat(filepath.Join(e.repo, name)); err == nil {
			t.Errorf("%s exists although the call was refused", name)
		}
	}
	if got := len(e.allCalls()); got != hookRuns {
		t.Errorf("%d hook runs after the refusals, want none beyond the %d before", got-hookRuns, hookRuns)
	}

	for _, c := range []struct {
		name  string
		input map[string]any
	}{
		{"read_file", map[string]any{"path": "a.go"}},
		{"list_files", map[string]any{}},
		{"search_code", map[string]any{"query": "package"}},
		{"git_status", map[string]any{}},
		{"git_diff", map[string]any{}},
	} {
		if res := invokeTool(context.Background(), e.App, c.name, c.input); !res.OK {
			t.Errorf("%s was refused or failed while read-only: %+v", c.name, res)
		}
	}
}

// TestReadOnlyFirstFailureWins: a second `block` failure while the latch is set
// changes nothing and adds no read_only line or event; the first hook stays named.
func TestReadOnlyFirstFailureWins(t *testing.T) {
	e := newHKEnv(t, "edits", hkBlock("first", hook.EventPatchApplied), hkBlock("second", hook.EventPatchApplied))
	e.behave = hkFail
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("the patch failed: %s", res.Content)
	}
	if got := e.ReadOnly(); got == nil || got.Hook != "first" {
		t.Fatalf("ReadOnly() = %+v, want the first failing hook", got)
	}
	if lines := e.sessionLinesOfType(t, e.sessionID(), "read_only"); len(lines) != 1 {
		t.Errorf("read_only lines = %v, want one", lines)
	}
	if evs := e.readOnlyEvents(t); len(evs) != 1 {
		t.Errorf("event.ReadOnly sent %d times, want once", len(evs))
	}
	// Both hooks failed, so both are warned for.
	if w := e.noticeTexts(t); len(w) != 2 {
		t.Errorf("warning lines = %q, want one per failing hook", w)
	}
}

// TestBlockHookNotDodgedByCancel (H8): a `block` hook that exits 1 after the turn's
// context was cancelled still sets the latch, because the hook runs under the
// session's context and not the turn's.
func TestBlockHookNotDodgedByCancel(t *testing.T) {
	e := newHKEnv(t, "edits", hkBlock("gate", hook.EventPatchApplied))
	turn, cancel := context.WithCancel(context.Background())
	e.behave = func(ctx context.Context, in hook.Input) hook.Result {
		cancel() // the user cancels the turn while the hook runs
		if ctx.Err() != nil {
			return hook.Result{ExitCode: -1, Failure: hook.FailCancelled, Err: ctx.Err()}
		}
		return hkFail(ctx, in)
	}
	res := invokeTool(turn, e.App, "apply_patch", map[string]any{"diff": modifyA})
	if !res.OK {
		t.Fatalf("the patch failed: %s", res.Content)
	}
	if got := e.ReadOnly(); got == nil || got.Reason != "exit status 3" {
		t.Errorf("ReadOnly() = %+v, want the exit-status failure (the hook was not cancelled with the turn)", got)
	}
}

// TestBlockHookCutByQuitSetsNoLatch: a `block` tool-side hook that EndSession cancels
// sets no latch and shows no warning, because a quit has begun (D3 exit order step 2).
func TestBlockHookCutByQuitSetsNoLatch(t *testing.T) {
	e := newHKEnv(t, "edits", hkBlock("gate", hook.EventPatchApplied))
	started := make(chan struct{})
	e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
		close(started)
		<-ctx.Done()
		return hook.Result{ExitCode: -1, Failure: hook.FailCancelled, Err: ctx.Err()}
	}
	done := make(chan agent.ToolResult, 1)
	go func() {
		done <- invokeTool(context.Background(), e.App, "apply_patch", map[string]any{"diff": modifyA})
	}()
	<-started
	e.EndSession(context.Background(), EndReasonExit)
	<-done
	if e.ReadOnly() != nil {
		t.Errorf("a hook cut off by a quit set the latch: %+v", e.ReadOnly())
	}
	if lines := e.sessionLinesOfType(t, e.sessionID(), "read_only"); len(lines) != 0 {
		t.Errorf("read_only lines = %v after a quit", lines)
	}
	if evs := e.readOnlyEvents(t); len(evs) != 0 {
		t.Errorf("event.ReadOnly sent after a quit: %+v", evs)
	}
}

// TestCutBlockHookFailsClosed (D3a): when end cuts a running hook, a later `block`
// hook of the same event that never started is recorded `cancelled: session ended`
// and sets the latch, as the killed running one would have; and a `block` hook of a
// run that never reached its fire site gets the same from the seal. A quit
// (closing) sets none.
func TestCutBlockHookFailsClosed(t *testing.T) {
	t.Run("a hook after the cut one never starts", func(t *testing.T) {
		e := newHKEnv(t, "edits", hkHook("one", hook.EventPatchApplied), hkBlock("two", hook.EventPatchApplied))
		sess := e.currentHookSession()
		started := make(chan struct{})
		e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
			close(started)
			<-ctx.Done()
			return hook.Result{ExitCode: -1, Failure: hook.FailCancelled, Err: ctx.Err()}
		}
		done := make(chan agent.ToolResult, 1)
		go func() {
			done <- invokeTool(context.Background(), e.App, "apply_patch", map[string]any{"diff": modifyA})
		}()
		<-started
		sess.end(20 * time.Millisecond)
		<-done
		got := e.ReadOnly()
		if got == nil || got.Hook != "two" || got.Reason != errCancelledSessionEnded {
			t.Errorf("ReadOnly() = %+v, want hook two, cancelled: session ended", got)
		}
		if n := len(e.sessionLinesOfType(t, e.sessionID(), "read_only")); n != 1 {
			t.Errorf("%d read_only lines, want 1", n)
		}
	})

	t.Run("an outstanding run at the seal", func(t *testing.T) {
		e := newHKEnv(t, "edits", hkBlock("gate", hook.EventPatchApplied))
		sess := e.currentHookSession()
		if _, ok := sess.begin("apply_patch"); !ok {
			t.Fatal("begin refused")
		}
		sess.end(10 * time.Millisecond)
		got := e.ReadOnly()
		if got == nil || got.Hook != "gate" || got.Event != hook.EventPatchApplied || got.Reason != errCancelledSessionEnded {
			t.Fatalf("ReadOnly() = %+v, want gate, patch_applied, cancelled: session ended", got)
		}
		lines := e.sessionLinesOfType(t, e.sessionID(), "read_only")
		if len(lines) != 1 {
			t.Errorf("read_only lines = %v, want one", lines)
		}
		// end is idempotent: a second call writes nothing and changes no latch.
		sess.end(10 * time.Millisecond)
		if again := e.sessionLinesOfType(t, e.sessionID(), "read_only"); len(again) != 1 {
			t.Errorf("a second end wrote another read_only line: %v", again)
		}
		if e.ReadOnly().Hook != "gate" {
			t.Error("a second end changed the latch")
		}
	})

	t.Run("a quit sets no latch at the seal", func(t *testing.T) {
		e := newHKEnv(t, "edits", hkBlock("gate", hook.EventPatchApplied))
		sess := e.currentHookSession()
		if _, ok := sess.begin("apply_patch"); !ok {
			t.Fatal("begin refused")
		}
		e.BeginEnd()
		sess.end(10 * time.Millisecond)
		if e.ReadOnly() != nil {
			t.Errorf("the seal set the latch after BeginEnd: %+v", e.ReadOnly())
		}
		if lines := e.hookLines(t, e.sessionID()); len(lines) != 1 {
			t.Errorf("hook_ran lines = %v, want the one skip record", lines)
		}
	})
}

// TestBlockSessionEndSetsNoReadOnly (H10): a failing `block` session_end at exit
// restricts nothing: no latch, no read_only line, no event.ReadOnly. It is shown as
// a warning line, which EndSession also returns.
func TestBlockSessionEndSetsNoReadOnly(t *testing.T) {
	e := newHKEnv(t, "edits", hkBlock("gate", hook.EventSessionEnd))
	e.behave = hkFail
	lines := e.EndSession(context.Background(), EndReasonExit)
	if len(lines) != 1 || lines[0] != `hook "gate" (session_end) failed: exit status 3: refused` {
		t.Errorf("EndSession returned %q, want the one warning line", lines)
	}
	if e.ReadOnly() != nil {
		t.Errorf("session_end block set the latch: %+v", e.ReadOnly())
	}
	if l := e.sessionLinesOfType(t, e.sessionID(), "read_only"); len(l) != 0 {
		t.Errorf("read_only lines = %v", l)
	}
	if evs := e.readOnlyEvents(t); len(evs) != 0 {
		t.Errorf("event.ReadOnly sent for session_end: %+v", evs)
	}
}

// TestHasBlockSessionEndHook (m85-d9 step B): the accessor `kirsch run`'s EndSession
// seam reads when its bound ran out. It is true only for a session_end hook with
// on_error = "block"; each case below differs from the true one by one swap, so a
// check that ignored the event or the on_error value would fail one of them. A
// shadow App holds no hook, so the answer is false there too, and its control is a
// normal headless App with the same config.
func TestHasBlockSessionEndHook(t *testing.T) {
	cases := []struct {
		name  string
		hooks []config.HookConfig
		want  bool
	}{
		{"session_end block", []config.HookConfig{hkBlock("gate", hook.EventSessionEnd)}, true},
		{"session_end warn", []config.HookConfig{hkHook("gate", hook.EventSessionEnd)}, false},
		{"block on another event", []config.HookConfig{hkBlock("gate", hook.EventSessionStart)}, false},
		{"warn end and block start", []config.HookConfig{hkHook("end", hook.EventSessionEnd), hkBlock("gate", hook.EventSessionStart)}, false},
		{"warn end beside block end", []config.HookConfig{hkHook("end", hook.EventSessionEnd), hkBlock("gate", hook.EventSessionEnd)}, true},
		{"no hooks", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newHKEnv(t, "ask", tc.hooks...)
			if got := e.HasBlockSessionEndHook(); got != tc.want {
				t.Errorf("HasBlockSessionEndHook() = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("shadow App", func(t *testing.T) {
		hooks := config.HookList{hkBlock("gate", hook.EventSessionEnd)}
		mutate := func(c *config.Config) { c.Hooks = hooks }
		normal := newShadowEnv(t, shadowOpts{Normal: true, Mutate: mutate})
		if !normal.HasBlockSessionEndHook() {
			t.Fatal("control: a normal headless App with a block session_end hook reports none")
		}
		shadow := newShadowEnv(t, shadowOpts{Mutate: mutate})
		if shadow.HasBlockSessionEndHook() {
			t.Error("a shadow App reports a block session_end hook")
		}
	})
}

// TestBlockSessionStartStopsTheStart: a failing `block` session_start returns an
// error that names the hook and the reason and leaves the session unadmitted, so no
// session_end runs for it and no turn line is in its file; the same failure with
// `warn` goes on, and the session is admitted. A `block` hook whose response is
// refused (invalid JSON) stops the start the same way. None of it sets read-only.
func TestBlockSessionStartStopsTheStart(t *testing.T) {
	t.Run("exit status", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkBlock("gate", hook.EventSessionStart), hkHook("se", hook.EventSessionEnd))
		e.behave = func(_ context.Context, in hook.Input) hook.Result {
			if in.Event == hook.EventSessionStart {
				return hkFail(context.Background(), in)
			}
			return hkOK()
		}
		err := e.RunSessionStart(context.Background(), nil)
		if err == nil {
			t.Fatal("RunSessionStart returned nil for a failing block hook")
		}
		for _, want := range []string{`"gate"`, "exit status 3", "block"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not say %q", err, want)
			}
		}
		if e.ReadOnly() != nil {
			t.Errorf("a blocked start set the read-only latch: %+v", e.ReadOnly())
		}
		e.EndSession(context.Background(), EndReasonExit)
		if n := len(e.callsFor(hook.EventSessionEnd)); n != 0 {
			t.Errorf("session_end ran %d times for a session that never started", n)
		}
		lines := e.hookLines(t, e.sessionID())
		if len(lines) != 1 || lines[0]["event"] != hook.EventSessionStart || lines[0]["exit_code"] != float64(3) {
			t.Errorf("hook_ran lines = %v, want the failed session_start run", lines)
		}
		for _, typ := range []string{"user.message", "turn.started"} {
			if l := e.sessionLinesOfType(t, e.sessionID(), typ); len(l) != 0 {
				t.Errorf("%s lines = %v in a session that never started", typ, l)
			}
		}
	})

	t.Run("warn goes on (control)", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkHook("gate", hook.EventSessionStart), hkHook("se", hook.EventSessionEnd))
		e.behave = func(_ context.Context, in hook.Input) hook.Result {
			if in.Event == hook.EventSessionStart {
				return hkFail(context.Background(), in)
			}
			return hkOK()
		}
		if err := e.RunSessionStart(context.Background(), nil); err != nil {
			t.Fatalf("a warn hook stopped the start: %v", err)
		}
		e.EndSession(context.Background(), EndReasonExit)
		if n := len(e.callsFor(hook.EventSessionEnd)); n != 1 {
			t.Errorf("session_end ran %d times for an admitted session, want 1", n)
		}
		if w := e.noticeTexts(t); len(w) != 1 || !strings.Contains(w[0], `hook "gate" (session_start) failed: exit status 3`) {
			t.Errorf("warning lines = %q, want the one line", w)
		}
	})

	t.Run("a refused response", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkBlock("gate", hook.EventSessionStart))
		e.hooks.run = func(ctx context.Context, spec hook.Spec, in hook.Input) hook.Result {
			e.fakeRun(ctx, spec, in)
			return hkSayRaw("not json")
		}
		err := e.RunSessionStart(context.Background(), nil)
		if err == nil || !strings.Contains(err.Error(), "invalid JSON") {
			t.Errorf("RunSessionStart = %v, want the invalid-JSON stop", err)
		}
	})
}

// TestSessionStartBlockedErrorType (m85-d9): the error of a failed `block`
// session_start is a *SessionStartBlockedError that names the hook, and its text is
// the text RunSessionStart returned before the type existed, so the TUI message does
// not change. "No session is open" is a different error: `kirsch run` ends with exit
// 4 for the first only.
func TestSessionStartBlockedErrorType(t *testing.T) {
	e := newHKEnv(t, "ask", hkBlock("gate", hook.EventSessionStart))
	e.behave = hkFail
	err := e.RunSessionStart(context.Background(), nil)
	var blocked *SessionStartBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("error %v (%T) is not a *SessionStartBlockedError", err, err)
	}
	if blocked.Hook != "gate" {
		t.Errorf("Hook = %q, want gate", blocked.Hook)
	}
	// The exact text of today: the hook, the block rule, and the quoted reason.
	want := `session_start hook "gate" failed and its on_error is "block", so the session did not start: exit status 3`
	if err.Error() != want {
		t.Errorf("Error() = %q\nwant %q", err.Error(), want)
	}

	// Control: with no session open the call fails with another error.
	cfg := e.cfg
	cfg.Hooks = config.HookList{hkBlock("gate", hook.EventSessionStart)}
	bare := New(e.ws, cfg, telemetry.Disabled())
	t.Cleanup(bare.Close)
	err = bare.RunSessionStart(context.Background(), nil)
	if err == nil || errors.As(err, &blocked) {
		t.Errorf("no session open: error = %v (%T), want a plain error", err, err)
	}
}

// TestResumeAfterBlockedStartOpensLastRealSession (carried in from m85-d5): after a
// start that a `block` session_start stopped, `kirsch resume` opens the last session
// that holds turns. The blocked start's file is kept on disk as the audit record and
// index.json is put back to the real session.
func TestResumeAfterBlockedStartOpensLastRealSession(t *testing.T) {
	first := newHKEnv(t, "ask")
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

	cfg := first.cfg
	cfg.Hooks = config.HookList{hkBlock("gate", hook.EventSessionStart)}
	blocked := &hkEnv{repo: first.repo, storage: first.storage}
	blocked.App = New(first.ws, cfg, telemetry.Disabled())
	blocked.sendFn = func(any) {}
	blocked.hooks.run = func(ctx context.Context, spec hook.Spec, in hook.Input) hook.Result {
		blocked.fakeRun(ctx, spec, in)
		return hkFail(ctx, in)
	}
	if err := blocked.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}
	blockedID := blocked.sessionID()
	if err := blocked.RunSessionStart(context.Background(), nil); err == nil {
		t.Fatal("the blocked start returned no error")
	}
	blocked.Close()

	matches, err := filepath.Glob(filepath.Join(first.storage, "*", blockedID+".jsonl"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("the blocked start's file was not kept: %v, %v", matches, err)
	}

	cfg.Hooks = nil
	resume := &hkEnv{repo: first.repo, storage: first.storage}
	resume.App = New(first.ws, cfg, telemetry.Disabled())
	resume.sendFn = func(any) {}
	t.Cleanup(resume.Close)
	if err := resume.ResumeLastSession(); err != nil {
		t.Fatalf("ResumeLastSession: %v", err)
	}
	if got := resume.sessionID(); got != realID {
		t.Errorf("resume opened %q, want the last session that holds turns %q (not the blocked start's %q)", got, realID, blockedID)
	}
}

// TestRefusedErrorShape: the typed error of D7: its message, the sentinel, the
// method the TUI finds with errors.As, and a first-wins latch that a quit (closing)
// keeps from being set.
func TestRefusedErrorShape(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	if e.Refused() != nil {
		t.Fatal("Refused() is set at the start")
	}
	r, set := e.hooks.setRefused("gate", hook.EventSessionStart, "exit status 3")
	if !set || r == nil {
		t.Fatal("setRefused did not set the latch")
	}
	var err error = e.Refused()
	if err.Error() != `new session refused by hook "gate": exit status 3` {
		t.Errorf("error = %v", err)
	}
	if !errors.Is(err, ErrSessionRefused) {
		t.Error("errors.Is(err, ErrSessionRefused) = false")
	}
	var target interface{ SessionRefused() bool }
	if !errors.As(err, &target) || !target.SessionRefused() {
		t.Error("errors.As to a SessionRefused() interface failed")
	}
	if got, _ := e.hooks.setRefused("other", hook.EventSessionStart, "x"); got == nil || got.Hook != "gate" {
		t.Errorf("a second setRefused returned %+v, want the first latch", got)
	}

	// A quit keeps the latch from being set: a refusal is never made out of a quit.
	q := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	q.BeginEnd()
	if r, set := q.hooks.setRefused("gate", hook.EventSessionStart, "cancelled"); set || r != nil || q.Refused() != nil {
		t.Errorf("setRefused after BeginEnd = %+v, %v; Refused() = %v", r, set, q.Refused())
	}

	// With no host there is no latch.
	none := newHKEnv(t, "ask")
	if none.Refused() != nil || none.ReadOnly() != nil {
		t.Error("a latch with no hook configured")
	}
}

// TestRefusedLatchFailsClosed (N1): with the latch set, Submit makes no model call,
// RunTurn and ManualCompact refuse, a tool call is refused (a read tool too), the
// refused session's file holds no turn lines, and EndSession fires no session_end
// whatever the reason.
func TestRefusedLatchFailsClosed(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	built := 0
	e.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		built++
		return nil, errors.New("no provider in this test")
	}
	if _, set := e.hooks.setRefused("gate", hook.EventSessionStart, "exit status 3"); !set {
		t.Fatal("setRefused failed")
	}
	const text = `new session refused by hook "gate": exit status 3`

	e.Submit("hello", getenvKey)
	// RunTurn gets an agent whose model counts its calls: were the refused check
	// missing, the turn would reach it and the assertion below fails, where an agent
	// with no model panics in the turn's goroutine instead (m85-d6 review S4).
	probe := &probeModel{}
	e.RunTurn(&agent.Agent{Model: probe}, &agent.Conversation{}, "hello", compactionParams{})
	e.inFlight.Wait()
	if n := probe.calls.Load(); n != 0 {
		t.Errorf("RunTurn called the model %d times for a refused app", n)
	}
	e.noticeTexts(t) // flush the outbox
	e.mu.Lock()
	var errs []tui.TurnErrorMsg
	for _, m := range e.msgs {
		if te, ok := m.(tui.TurnErrorMsg); ok {
			errs = append(errs, te)
		}
	}
	e.mu.Unlock()
	if len(errs) != 2 {
		t.Fatalf("turn errors = %+v, want one from Submit and one from RunTurn", errs)
	}
	for _, te := range errs {
		if te.Kind != "refused" || te.Message != text {
			t.Errorf("turn error = %+v, want kind refused and the hook named", te)
		}
	}
	if built != 0 {
		t.Errorf("the provider was built %d times: a model call was prepared", built)
	}
	if e.turnStop != nil || e.turnsLive != 0 {
		t.Error("RunTurn started a turn for a refused app")
	}

	if got := e.ManualCompact(getenvKey); got.Outcome != tui.ManualCompactFailed || got.Detail != text {
		t.Errorf("ManualCompact = %+v, want a refusal naming the hook", got)
	}
	for _, c := range []struct {
		name  string
		input map[string]any
	}{
		{"read_file", map[string]any{"path": "a.go"}},
		{"apply_patch", map[string]any{"diff": modifyA}},
		{"run_command", map[string]any{"argv": []string{"echo", "hi"}}},
	} {
		res := invokeTool(context.Background(), e.App, c.name, c.input)
		if res.OK || res.ErrorKind != string(tool.KindPolicyDenied) || res.Content != text {
			t.Errorf("%s: result = %+v, want the refusal naming the hook", c.name, res)
		}
	}
	if n := len(e.callsFor(hook.EventPatchApplied)) + len(e.callsFor(hook.EventCommandFinished)); n != 0 {
		t.Errorf("%d tool hooks ran for refused calls", n)
	}

	for _, typ := range []string{"user.message", "turn.started", "tool.completed"} {
		if l := e.sessionLinesOfType(t, e.sessionID(), typ); len(l) != 0 {
			t.Errorf("%s lines = %v in a refused session", typ, l)
		}
	}
}

// TestEndSessionSkipsRefusedSession: with the latch set EndSession fires no
// session_end, whichever reason the caller passes: the latch, not QuitReason, decides
// (H30).
func TestEndSessionSkipsRefusedSession(t *testing.T) {
	for _, reason := range []string{EndReasonSignal, EndReasonCancel, EndReasonExit} {
		t.Run(reason, func(t *testing.T) {
			e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
			if _, set := e.hooks.setRefused("gate", hook.EventSessionStart, "exit status 3"); !set {
				t.Fatal("setRefused failed")
			}
			e.EndSession(context.Background(), reason)
			if n := len(e.callsFor(hook.EventSessionEnd)); n != 0 {
				t.Errorf("session_end ran %d times for a refused session", n)
			}
		})
	}
	// The control: with no latch the same call fires it once.
	e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	e.EndSession(context.Background(), EndReasonSignal)
	if n := len(e.callsFor(hook.EventSessionEnd)); n != 1 {
		t.Errorf("control: session_end ran %d times, want 1", n)
	}
}
