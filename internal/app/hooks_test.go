package app

// Tests for the hook host of m85-d4 (hooks.go) and its wiring in app.go: the
// patch_applied and command_finished events, the tool-side session capture, the
// exit and /new orders, the record units, the /new message buffer, and the
// headless approval origin.
//
// Every test runs the host with a fake runner (hkEnv.fakeRun) unless it says
// otherwise, so no process starts. Timing: no test depends on a sleep for a
// positive result. The two negative checks (a call that must not have returned
// yet) wait 300 ms, the longest the suite can afford, and state it.

import (
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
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
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// fakeCall is one run of the fake runner.
type fakeCall struct {
	Event     string
	SessionID string
	Payload   []byte
}

// decode returns the payload as a generic map.
func (c fakeCall) decode(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(c.Payload, &m); err != nil {
		t.Fatalf("payload is not JSON: %v\n%s", err, c.Payload)
	}
	return m
}

// hkEnv is an App over a throwaway git repository with hooks configured and the
// host's runner replaced by fakeRun. Approval cards are answered "once", as a
// user pressing y would, unless the env is headless.
type hkEnv struct {
	*App
	repo    string
	storage string

	mu    sync.Mutex
	msgs  []any
	calls []fakeCall
	// behave, when set, answers a run; the default answers success at once.
	behave func(ctx context.Context, in hook.Input) hook.Result
	// approvalGate, when set (under mu), holds every approval card unanswered until
	// the channel is closed; the default answers "once" at once.
	approvalGate chan struct{}
}

// hkOK is the result of a hook that started and exited 0. The zero Result is not
// that: its Failure is empty, not hook.FailNone.
func hkOK() hook.Result { return hook.Result{Failure: hook.FailNone} }

// hkHook builds the configuration of one hook with the defaults a loaded config
// would give it.
func hkHook(name, ev string) config.HookConfig {
	return config.HookConfig{
		Name:    name,
		Event:   ev,
		Run:     []string{"hook-binary"},
		Timeout: time.Second,
		OnError: config.HookOnErrorWarn,
		Source:  config.HookSourceGlobal,
	}
}

// newHKEnv builds an env at patch level level, interactive, with hooks.
func newHKEnv(t *testing.T, level string, hooks ...config.HookConfig) *hkEnv {
	t.Helper()
	return buildHKEnv(t, level, false, hooks)
}

// buildHKEnv builds the env. A headless env sets no send function, so the test
// connects its own frontend with SetHeadless.
func buildHKEnv(t *testing.T, level string, headless bool, hooks []config.HookConfig) *hkEnv {
	t.Helper()
	repo := newGitRepo(t, map[string]string{
		"a.go":     "package main\n",
		"b.go":     "package main\n",
		"c.go":     "package main\n",
		"Makefile": "all:\n",
	})
	ws, err := workspace.Detect(repo)
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	cfg.Policy.PatchApproval = level
	cfg.Policy.RequireApprovalForCommands = true
	cfg.Policy.Deny = []string{"git push *"}
	cfg.Hooks = config.HookList(hooks)
	e := &hkEnv{repo: repo, storage: cfg.Session.StorageDir}
	e.App = New(ws, cfg, telemetry.Disabled())
	t.Cleanup(e.Close)
	if !headless {
		e.sendFn = func(msg any) {
			e.mu.Lock()
			e.msgs = append(e.msgs, msg)
			gate := e.approvalGate
			e.mu.Unlock()
			if req, ok := msg.(tui.ApprovalRequestedMsg); ok {
				if gate == nil {
					e.Resolve(req.ID, ApprovalOutcomeOnce)
					return
				}
				go func() {
					<-gate
					e.Resolve(req.ID, ApprovalOutcomeOnce)
				}()
			}
		}
	}
	e.lockHeld.Store(true)
	if err := e.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}
	if e.hooks != nil {
		e.hooks.run = e.fakeRun
	}
	return e
}

// fakeRun is the host's runner in the tests.
func (e *hkEnv) fakeRun(ctx context.Context, _ hook.Spec, in hook.Input) hook.Result {
	e.mu.Lock()
	e.calls = append(e.calls, fakeCall{Event: in.Event, SessionID: in.SessionID, Payload: in.Payload})
	fn := e.behave
	e.mu.Unlock()
	if fn != nil {
		return fn(ctx, in)
	}
	return hkOK()
}

// callsFor returns the runs of one event so far, in order.
func (e *hkEnv) callsFor(ev string) []fakeCall {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []fakeCall
	for _, c := range e.calls {
		if c.Event == ev {
			out = append(out, c)
		}
	}
	return out
}

// allCalls returns every run so far, in order.
func (e *hkEnv) allCalls() []fakeCall {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]fakeCall(nil), e.calls...)
}

// until polls cond for up to ten seconds and fails the test if it never holds.
func hkUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// hookLines returns the hook_ran lines of session id, in file order. It flushes
// the store first when id is the live session.
func (e *hkEnv) hookLines(t *testing.T, id string) []map[string]any {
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
		if l["type"] == "hook_ran" {
			out = append(out, l)
		}
	}
	return out
}

// sessionID returns the live session's id.
func (e *hkEnv) sessionID() string {
	e.storeMu.Lock()
	defer e.storeMu.Unlock()
	return e.currentSessionID
}

// noticeTexts returns the event.Notice texts the frontend has received, after a
// sentinel notice has come through: the outbox delivers in order, so everything
// sent before the sentinel has arrived by then.
func (e *hkEnv) noticeTexts(t *testing.T) []string {
	t.Helper()
	const sentinel = "hk-sentinel"
	e.SendNotice(sentinel)
	var out []string
	hkUntil(t, "the sentinel notice", func() bool {
		out = nil
		e.mu.Lock()
		defer e.mu.Unlock()
		seen := false
		for _, m := range e.msgs {
			if n, ok := m.(event.Notice); ok {
				if n.Text == sentinel {
					seen = true
				} else {
					out = append(out, n.Text)
				}
			}
		}
		return seen
	})
	return out
}

// runCommandCall runs run_command through the executor with ctx.
func (e *hkEnv) runCommandCall(ctx context.Context, argv ...string) agent.ToolResult {
	return invokeTool(ctx, e.App, "run_command", map[string]any{"argv": argv})
}

// TestNoHooksBuildsNoHost: with no hook configured nothing is built and nothing
// runs: the host is nil, every entry point is a no-op, and no hook_ran line is
// written for a patch or a command.
func TestNoHooksBuildsNoHost(t *testing.T) {
	e := newHKEnv(t, "ask")
	if e.hooks != nil {
		t.Fatal("a host was built with no hook configured")
	}
	e.BeginEnd()
	e.EndSession(context.Background(), EndReasonExit)
	if !e.WaitHookRuns(time.Millisecond) {
		t.Error("WaitHookRuns = false with no host")
	}
	if got := e.EndBound(); got != 0 {
		t.Errorf("EndBound = %v, want 0", got)
	}
	if got := e.TakeNewSessionMessages(); got != nil {
		t.Errorf("TakeNewSessionMessages = %v, want nil", got)
	}
	if got := e.currentHookSession(); got != nil {
		t.Errorf("currentHookSession = %v, want nil", got)
	}
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	if res := e.runCommandCall(context.Background(), "echo", "hi"); !res.OK {
		t.Fatalf("command failed: %s", res.Content)
	}
	if n := len(e.hookLines(t, e.sessionID())); n != 0 {
		t.Errorf("%d hook_ran lines with no hook configured", n)
	}
}

// TestHookHostImportsNoTUI parses hooks.go (and any other hooks*.go that is not a
// test) and fails if one imports internal/tui: the host talks to a frontend only
// through the event types.
func TestHookHostImportsNoTUI(t *testing.T) {
	files, err := filepath.Glob("hooks*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no hooks*.go found: %v", err)
	}
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		checked++
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		for _, imp := range parsed.Imports {
			if strings.Contains(imp.Path.Value, "internal/tui") {
				t.Errorf("%s imports %s", f, imp.Path.Value)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no non-test hooks file was checked")
	}
}

// TestPatchAppliedHookPayloadAndRecord: a patch applied with no card at the edits
// level fires patch_applied with the files, the diff and approval "edits", and
// the hook is recorded; one that asked and was approved reads "manual". A patch
// that fails fires nothing.
func TestPatchAppliedHookPayloadAndRecord(t *testing.T) {
	e := newHKEnv(t, "edits", hkHook("pa", hook.EventPatchApplied))

	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("modify failed: %s", res.Content)
	}
	if res := applyPatchCall(t, e.App, createNew); !res.OK {
		t.Fatalf("create failed: %s", res.Content)
	}
	if res := applyPatchCall(t, e.App, "--- a/zzz.go\n+++ b/zzz.go\n@@ -1 +1,2 @@\n nothing\n+x\n"); res.OK {
		t.Fatal("a patch to a missing file succeeded")
	}

	calls := e.callsFor(hook.EventPatchApplied)
	if len(calls) != 2 {
		t.Fatalf("patch_applied ran %d times, want 2 (the failed patch fires none)", len(calls))
	}
	first, second := calls[0].decode(t), calls[1].decode(t)
	if first["approval"] != "edits" {
		t.Errorf("modify approval = %v, want edits", first["approval"])
	}
	if second["approval"] != "manual" {
		t.Errorf("create approval = %v, want manual (it asked)", second["approval"])
	}
	if files, _ := first["files"].([]any); len(files) != 1 || files[0] != "a.go" {
		t.Errorf("files = %v, want [a.go]", first["files"])
	}
	if first["diff"] != modifyA {
		t.Errorf("diff = %q, want the model's diff", first["diff"])
	}
	if first["event"] != hook.EventPatchApplied || first["session_id"] != e.sessionID() {
		t.Errorf("common fields = %v / %v", first["event"], first["session_id"])
	}
	if calls[0].SessionID != e.sessionID() {
		t.Errorf("Input.SessionID = %q", calls[0].SessionID)
	}

	lines := e.hookLines(t, e.sessionID())
	if len(lines) != 2 || lines[0]["name"] != "pa" || lines[0]["event"] != hook.EventPatchApplied ||
		lines[0]["source"] != config.HookSourceGlobal || lines[0]["exit_code"] != float64(0) {
		t.Errorf("hook_ran lines = %v", lines)
	}
}

// TestCommandFinishedHookPayload: command_finished carries the argv, the exit
// code (also for a non-zero one), the approval and a non-negative duration; a
// command the policy refuses never ran and fires nothing.
func TestCommandFinishedHookPayload(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("cf", hook.EventCommandFinished))

	if res := e.runCommandCall(context.Background(), "echo", "hi"); !res.OK {
		t.Fatalf("echo failed: %s", res.Content)
	}
	e.runCommandCall(context.Background(), "false")
	// Denied by the policy before any process starts, so it fires nothing.
	if res := e.runCommandCall(context.Background(), "git", "push", "origin", "x"); res.OK {
		t.Fatal("the denied command ran")
	}

	calls := e.callsFor(hook.EventCommandFinished)
	if len(calls) != 2 {
		t.Fatalf("command_finished ran %d times, want 2 (a refused command never ran)", len(calls))
	}
	p := calls[0].decode(t)
	if argv, _ := p["argv"].([]any); len(argv) != 2 || argv[0] != "echo" || argv[1] != "hi" {
		t.Errorf("argv = %v", p["argv"])
	}
	if p["exit_code"] != float64(0) || p["approval"] != "manual" {
		t.Errorf("exit_code/approval = %v/%v", p["exit_code"], p["approval"])
	}
	if d, _ := p["duration_ms"].(float64); d < 0 {
		t.Errorf("duration_ms = %v", p["duration_ms"])
	}
	if got := calls[1].decode(t)["exit_code"]; got != float64(1) {
		t.Errorf("exit_code of false = %v, want 1", got)
	}
}

// TestReportApprovalOriginReadsTheDecisionItIsGiven: the helper reads Source from
// the decision it is passed, and nothing else: empty and any value other than
// policy-file read "decider", policy-file reads "policy-file", and a denial
// reports nothing. askApproval passes it the App's own answer (the next test).
func TestReportApprovalOriginReadsTheDecisionItIsGiven(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    event.ApprovalDecision
		want string // "" is nothing reported
	}{
		{"empty source", event.ApprovalDecision{Verdict: event.ApprovalOnce}, tool.ApprovalDecider},
		{"decider source", event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourceDecider}, tool.ApprovalDecider},
		{"policy-file source", event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourcePolicyFile}, tool.ApprovalPolicyFile},
		{"unknown source", event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: "something-else"}, tool.ApprovalDecider},
		{"a denial", event.ApprovalDecision{Verdict: event.ApprovalDeny, Source: event.ApprovalSourcePolicyFile}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &approvalWait{}
			reportApprovalOrigin(context.WithValue(context.Background(), approvalWaitKey{}, w), tc.d)
			got, _ := w.origin.Load().(string)
			if got != tc.want {
				t.Errorf("origin = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestHeadlessApprovalOriginIsTheAnswersNeverTheFrontends (W1; review 7b, S4): the
// origin a headless approval reports in command_finished and patch_applied is the
// App's own answer's, "policy-file" for an approval the file made, whatever the
// frontend writes in the Source of the decision it returns, and never "manual". A
// frontend that returned an empty, "decider" or unknown Source cannot change what
// the hook payload says.
func TestHeadlessApprovalOriginIsTheAnswersNeverTheFrontends(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source event.ApprovalSource
		want   string
	}{
		{"empty source", "", tool.ApprovalPolicyFile},
		{"decider source", event.ApprovalSourceDecider, tool.ApprovalPolicyFile},
		{"policy-file source", event.ApprovalSourcePolicyFile, tool.ApprovalPolicyFile},
		{"unknown source", "something-else", tool.ApprovalPolicyFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := buildHKEnv(t, "ask", true, []config.HookConfig{
				hkHook("cf", hook.EventCommandFinished), hkHook("pa", hook.EventPatchApplied),
			})
			fe := newStubFE()
			fe.decide = func(event.ApprovalRequested) event.ApprovalDecision {
				return event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: tc.source}
			}
			if err := e.SetHeadless(fe); err != nil {
				t.Fatal(err)
			}

			// The App approves only what its file allows; the stub frontend's
			// Source is what this test pins, so the file must allow both calls.
			setAllowFile(t, e.App, "[commands]\nallow = [\"echo *\"]\n[patches]\nlevel = \"all\"\npaths = [\"**\"]\n")
			if res := e.runCommandCall(context.Background(), "echo", "hi"); !res.OK {
				t.Fatalf("command failed: %s", res.Content)
			}
			if res := applyPatchCall(t, e.App, modifyA); !res.OK {
				t.Fatalf("patch failed: %s", res.Content)
			}
			cf := e.callsFor(hook.EventCommandFinished)
			pa := e.callsFor(hook.EventPatchApplied)
			if len(cf) != 1 || len(pa) != 1 {
				t.Fatalf("runs: command_finished %d, patch_applied %d", len(cf), len(pa))
			}
			if got := cf[0].decode(t)["approval"]; got != tc.want {
				t.Errorf("command_finished approval = %v, want %v", got, tc.want)
			}
			if got := pa[0].decode(t)["approval"]; got != tc.want {
				t.Errorf("patch_applied approval = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestHookContextSurvivesATurnCancel: a turn cancel does not reach a running
// tool-side hook (D6): its context is a child of the root, not of the turn.
func TestHookContextSurvivesATurnCancel(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("pa", hook.EventPatchApplied))
	started := make(chan struct{})
	gate := make(chan struct{})
	var seen error
	e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
		close(started)
		<-gate
		seen = ctx.Err()
		return hkOK()
	}

	turn := e.BeginTurn()
	done := make(chan agent.ToolResult, 1)
	go func() { done <- invokeTool(turn, e.App, "apply_patch", map[string]any{"diff": modifyA}) }()
	<-started
	e.CancelTurn()
	close(gate)
	if res := <-done; !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	if seen != nil {
		t.Errorf("the hook's context was cancelled by the turn cancel: %v", seen)
	}
	if lines := e.hookLines(t, e.sessionID()); len(lines) != 1 || lines[0]["exit_code"] != float64(0) {
		t.Errorf("hook_ran lines = %v", lines)
	}
}

// TestToolHookCapturesItsSessionAcrossNew: a tool whose turn started in session A
// fires its hook for A, with A's id and into A's file, even though /new makes B
// live meanwhile; /new waits for that hook, and the old session's session_end
// (reason "new") comes after it, in A's file. B's file holds none of it.
func TestToolHookCapturesItsSessionAcrossNew(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("pa", hook.EventPatchApplied), hkHook("se", hook.EventSessionEnd))
	oldID := e.sessionID()
	started := make(chan struct{})
	gate := make(chan struct{})
	e.behave = func(ctx context.Context, in hook.Input) hook.Result {
		if in.Event == hook.EventPatchApplied {
			close(started)
			select {
			case <-gate:
			case <-ctx.Done():
				return hook.Result{ExitCode: -1, Failure: hook.FailCancelled, Err: ctx.Err()}
			}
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

	// Negative check: /new must still be waiting for the straggler's hook. 300 ms.
	select {
	case err := <-newDone:
		t.Fatalf("NewSession returned (%v) while the old session's hook was running", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(gate)
	if err := <-newDone; err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if res := <-toolDone; !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}

	calls := e.allCalls()
	if len(calls) != 2 || calls[0].Event != hook.EventPatchApplied || calls[1].Event != hook.EventSessionEnd {
		t.Fatalf("runs = %+v, want patch_applied then session_end", calls)
	}
	if calls[0].SessionID != oldID || calls[1].SessionID != oldID {
		t.Errorf("session ids = %q, %q, want the old session %q", calls[0].SessionID, calls[1].SessionID, oldID)
	}
	if got := calls[1].decode(t)["reason"]; got != EndReasonNew {
		t.Errorf("session_end reason = %v, want new", got)
	}
	old := e.hookLines(t, oldID)
	if len(old) != 2 || old[0]["event"] != hook.EventPatchApplied || old[1]["event"] != hook.EventSessionEnd {
		t.Errorf("old session's hook_ran lines = %v", old)
	}
	if newID := e.sessionID(); newID == oldID {
		t.Fatal("NewSession did not install a new session")
	} else if lines := e.hookLines(t, newID); len(lines) != 0 {
		t.Errorf("the new session's file holds hook lines: %v", lines)
	}
}

// TestInvokeRefusedOnceTheSessionIsEnding: a tool call that begins after its
// session started ending is not run, and says it was cancelled.
func TestInvokeRefusedOnceTheSessionIsEnding(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("pa", hook.EventPatchApplied))
	sess := e.currentHookSession()
	sess.end(0)

	ctx := withHookSession(context.Background(), sess)
	res := invokeTool(ctx, e.App, "run_command", map[string]any{"argv": []string{"touch", "refused.txt"}})
	if res.OK || res.ErrorKind != string(tool.KindCancelled) {
		t.Errorf("result = %+v, want a cancelled refusal", res)
	}
	if _, err := os.Lstat(filepath.Join(e.repo, "refused.txt")); err == nil {
		t.Error("the tool ran although its session was ending")
	}
}

// TestQuitSeesNoToolHookAfterSessionEnd: EndSession cancels a running tool-side
// hook (recorded cancelled, no warning on a quit), then fires session_end with
// reason exit, and no tool hook starts after it; a call that arrives later is
// refused.
func TestQuitSeesNoToolHookAfterSessionEnd(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("pa", hook.EventPatchApplied), hkHook("se", hook.EventSessionEnd))
	id := e.sessionID()
	sess := e.currentHookSession()
	started := make(chan struct{})
	e.behave = func(ctx context.Context, in hook.Input) hook.Result {
		if in.Event == hook.EventPatchApplied {
			close(started)
			<-ctx.Done()
			return hook.Result{ExitCode: -1, Failure: hook.FailCancelled, Err: ctx.Err()}
		}
		return hkOK()
	}

	toolDone := make(chan agent.ToolResult, 1)
	go func() {
		toolDone <- invokeTool(context.Background(), e.App, "apply_patch", map[string]any{"diff": modifyA})
	}()
	<-started
	endDone := make(chan struct{})
	go func() {
		e.EndSession(context.Background(), EndReasonExit)
		close(endDone)
	}()
	<-endDone
	<-toolDone

	calls := e.allCalls()
	if len(calls) != 2 || calls[0].Event != hook.EventPatchApplied || calls[1].Event != hook.EventSessionEnd {
		t.Fatalf("runs = %+v, want patch_applied then session_end", calls)
	}
	if got := calls[1].decode(t)["reason"]; got != EndReasonExit {
		t.Errorf("reason = %v", got)
	}
	lines := e.hookLines(t, id)
	if len(lines) != 2 || lines[0]["event"] != hook.EventPatchApplied || lines[1]["event"] != hook.EventSessionEnd {
		t.Fatalf("hook_ran lines = %v", lines)
	}
	if msg, _ := lines[0]["error"].(string); !strings.HasPrefix(msg, "cancelled") {
		t.Errorf("the cut hook's error = %q, want cancelled", msg)
	}
	if got := e.noticeTexts(t); len(got) != 0 {
		t.Errorf("a quit showed warnings: %v", got)
	}

	// After EndSession: refused, and no further run.
	before := len(e.allCalls())
	res := invokeTool(withHookSession(context.Background(), sess), e.App, "apply_patch", map[string]any{"diff": createNew})
	if res.OK {
		t.Error("a tool call after EndSession ran")
	}
	if len(e.allCalls()) != before {
		t.Error("a hook ran after session_end")
	}
	// A second EndSession writes no second session_end.
	e.EndSession(context.Background(), EndReasonExit)
	if len(e.callsFor(hook.EventSessionEnd)) != 1 {
		t.Error("a second session_end fired")
	}
}

// TestToolFinishingAfterBeginEndRecordsASkip: once closing is set, a tool that
// finishes runs no hook; it records `cancelled: session ended` for the hook, shows
// no warning, and the tool's own result is unaffected.
func TestToolFinishingAfterBeginEndRecordsASkip(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("pa", hook.EventPatchApplied))
	e.BeginEnd()
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	if n := len(e.callsFor(hook.EventPatchApplied)); n != 0 {
		t.Errorf("the hook ran %d times after BeginEnd", n)
	}
	lines := e.hookLines(t, e.sessionID())
	if len(lines) != 1 || lines[0]["error"] != errCancelledSessionEnded || lines[0]["exit_code"] != float64(-1) {
		t.Errorf("hook_ran lines = %v", lines)
	}
	if got := e.noticeTexts(t); len(got) != 0 {
		t.Errorf("warnings after BeginEnd: %v", got)
	}
}

// TestEndCutsAStuckHookAndRecordsEachHookOnce: end with a short bound cuts a
// running hook (its context is cancelled), the hook after it never starts, each
// of the two gets exactly one line starting "cancelled", and a second end writes
// nothing.
func TestEndCutsAStuckHookAndRecordsEachHookOnce(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("one", hook.EventPatchApplied), hkHook("two", hook.EventPatchApplied))
	sess := e.currentHookSession()
	started := make(chan struct{})
	e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
		close(started)
		<-ctx.Done()
		return hook.Result{ExitCode: -1, Failure: hook.FailCancelled, Err: ctx.Err()}
	}
	toolDone := make(chan agent.ToolResult, 1)
	go func() {
		toolDone <- invokeTool(context.Background(), e.App, "apply_patch", map[string]any{"diff": modifyA})
	}()
	<-started

	sess.end(20 * time.Millisecond)
	<-toolDone
	sess.end(0)

	if n := len(e.callsFor(hook.EventPatchApplied)); n != 1 {
		t.Errorf("the runner ran %d times, want 1 (the second hook never starts)", n)
	}
	lines := e.hookLines(t, e.sessionID())
	if len(lines) != 2 {
		t.Fatalf("hook_ran lines = %v, want one per hook", lines)
	}
	names := map[any]bool{}
	for _, l := range lines {
		names[l["name"]] = true
		if msg, _ := l["error"].(string); !strings.HasPrefix(msg, "cancelled") {
			t.Errorf("line %v: error = %q, want cancelled", l["name"], msg)
		}
	}
	if !names["one"] || !names["two"] {
		t.Errorf("lines are for %v, want both hooks", names)
	}
}

// TestEndAndStragglerBounds: the bound arithmetic of D3 and D3a. The straggler
// bound is 2.5 s plus the longer tool event's hooks, each timeout + 500 ms +
// 250 ms, and never more than 65 s; the end bound is endGrace + cutGrace + the
// session_end hooks' timeout + 500 ms each, plus 1 s, and 0 hooks adds nothing.
func TestEndAndStragglerBounds(t *testing.T) {
	e := newHKEnv(t, "ask",
		hkHook("a", hook.EventPatchApplied), hkHook("b", hook.EventPatchApplied), hkHook("c", hook.EventPatchApplied),
		hkHook("d", hook.EventCommandFinished),
		hkHook("x", hook.EventSessionEnd), hkHook("y", hook.EventSessionEnd))
	// Timeouts are all 1 s: three patch hooks = 3 * 1.75 s.
	if got, want := e.hooks.stragglerBound(), 2500*time.Millisecond+3*1750*time.Millisecond; got != want {
		t.Errorf("stragglerBound = %v, want %v", got, want)
	}
	// 2 s + 1 s + (1 s + 2 * (1 s + 0.5 s)).
	if got, want := e.EndBound(), 7*time.Second; got != want {
		t.Errorf("EndBound = %v, want %v", got, want)
	}

	var many []config.HookConfig
	for i := 0; i < 64; i++ {
		h := hkHook("h", hook.EventPatchApplied)
		h.Timeout = 60 * time.Second
		many = append(many, h)
	}
	capped := newHKEnv(t, "ask", many...)
	if got := capped.hooks.stragglerBound(); got != stragglerCap {
		t.Errorf("stragglerBound with 64 x 60 s = %v, want the cap %v", got, stragglerCap)
	}
	if got := capped.EndBound(); got != endGrace+cutGrace {
		t.Errorf("EndBound with no session_end hook = %v, want %v", got, endGrace+cutGrace)
	}
}

// gatedRecorder holds RecordHookRan until its gate closes. When entered is set,
// each held write first sends on it (without blocking), so a test can wait until a
// line is really held at the store before it checks anything.
type gatedRecorder struct {
	hookRecorder
	gate    chan struct{}
	entered chan struct{}
}

func (g gatedRecorder) RecordHookRan(name, ev, source string, exitCode int, durationMS int64, errText string) {
	if g.entered != nil {
		select {
		case g.entered <- struct{}{}:
		default:
		}
	}
	<-g.gate
	g.hookRecorder.RecordHookRan(name, ev, source, exitCode, durationMS, errText)
}

// gateRecords replaces sess's recorder with a gated one and returns the gate (the
// test closes it to let the held lines through) and the channel that reports a
// line arriving at the gate.
func gateRecords(sess *hookSession) (gate, entered chan struct{}) {
	gate, entered = make(chan struct{}), make(chan struct{}, 16)
	sess.rec = gatedRecorder{hookRecorder: sess.rec, gate: gate, entered: entered}
	return gate, entered
}

// TestWaitHookRunsCoversRecord (D6, 2e-W-B): every hook record unit is counted
// until its line has been handed to the store, not until the runner or the step
// that owes it returns. Each subtest holds the line at a gated recorder, checks
// that WaitHookRuns does not return while it is held, opens the gate, and checks
// that it returns and the line is in the file. The negative checks wait 200 ms,
// the bound passed to WaitHookRuns; they never fail falsely, since a unit that is
// counted keeps the wait from returning true at any bound.
func TestWaitHookRunsCoversRecord(t *testing.T) {
	// held checks the gate half of the test once a line is held at the recorder.
	held := func(t *testing.T, e *hkEnv, entered chan struct{}) {
		t.Helper()
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("no line reached the recorder")
		}
		if e.WaitHookRuns(200 * time.Millisecond) {
			t.Error("WaitHookRuns returned true while a line was held at the store")
		}
	}

	t.Run("a hook run", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
		sess := e.currentHookSession()
		gate, entered := gateRecords(sess)
		done := make(chan struct{})
		go func() {
			e.hooks.runEvent(context.Background(), sess, nil, hook.EventSessionEnd,
				hook.SessionEnd{Common: e.hooks.common(sess), Reason: EndReasonExit})
			close(done)
		}()
		held(t, e, entered)
		close(gate)
		if !e.WaitHookRuns(10 * time.Second) {
			t.Error("WaitHookRuns = false after the record was handed over")
		}
		<-done
		if n := len(e.hookLines(t, e.sessionID())); n != 1 {
			t.Errorf("hook_ran lines = %d, want 1", n)
		}
	})

	t.Run("a tool-side hook run", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkHook("pa", hook.EventPatchApplied))
		sess := e.currentHookSession()
		run, _ := sess.begin("apply_patch")
		gate, entered := gateRecords(sess)
		done := make(chan struct{})
		go func() {
			e.hooks.fireTool(sess, run, hook.EventPatchApplied, func() hook.Payload {
				return hook.PatchApplied{Common: e.hooks.common(sess), Approval: "manual"}
			})
			close(done)
		}()
		held(t, e, entered)
		close(gate)
		if !e.WaitHookRuns(10 * time.Second) {
			t.Error("WaitHookRuns = false after the record was handed over")
		}
		<-done
		sess.finish(run)
		if n := len(e.hookLines(t, e.sessionID())); n != 1 {
			t.Errorf("hook_ran lines = %d, want 1", n)
		}
	})

	t.Run("the gap between two hooks of one event", func(t *testing.T) {
		// Hook one's fake runner queues a taker of the one-hook slot before it
		// returns. The runner's slot is released after the run, and the queued taker
		// is first in line, so hook two finds the slot taken and waits for it with no
		// hook running and no line held. A count kept per hook reads zero there; the
		// event's own unit does not. The runner holds the slot for 200 ms after it
		// starts the taker, which is what lets the taker reach its blocked send
		// first. If it did not (a stalled goroutine), hook two would win the slot, and
		// the check is skipped rather than failed: the test then proves nothing about
		// the gap, but it can never fail falsely.
		e := newHKEnv(t, "ask", hkHook("one", hook.EventPatchApplied), hkHook("two", hook.EventPatchApplied))
		sess := e.currentHookSession()
		run, _ := sess.begin("apply_patch")
		taken := make(chan struct{})
		first := true
		e.behave = func(context.Context, hook.Input) hook.Result {
			if first {
				first = false
				go func() {
					e.hooks.slot <- struct{}{}
					close(taken)
				}()
				time.Sleep(200 * time.Millisecond)
			}
			return hkOK()
		}
		done := make(chan struct{})
		go func() {
			e.hooks.runEvent(sess.ctx, sess, run, hook.EventPatchApplied,
				hook.PatchApplied{Common: e.hooks.common(sess), Approval: "manual"})
			close(done)
		}()
		<-taken // the taker holds the slot
		if n := len(e.callsFor(hook.EventPatchApplied)); n == 1 {
			if e.WaitHookRuns(200 * time.Millisecond) {
				t.Error("WaitHookRuns returned true while the second hook of the event was still to run")
			}
		} else {
			t.Logf("hook two won the slot (%d runs): the gap was not exercised", n)
		}
		e.hooks.release() // the taker gives the slot back; hook two runs
		if !e.WaitHookRuns(10 * time.Second) {
			t.Error("WaitHookRuns = false after the second hook ran")
		}
		<-done
		sess.finish(run)
		if n := len(e.hookLines(t, e.sessionID())); n != 2 {
			t.Errorf("hook_ran lines = %d, want 2", n)
		}
	})

	t.Run("end's step 4 lines", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkHook("a", hook.EventPatchApplied), hkHook("b", hook.EventPatchApplied))
		sess := e.currentHookSession()
		sess.begin("apply_patch") // a run that never reaches its fire site
		gate, entered := gateRecords(sess)
		done := make(chan struct{})
		go func() {
			sess.end(10 * time.Millisecond)
			close(done)
		}()
		held(t, e, entered)
		close(gate)
		if !e.WaitHookRuns(10 * time.Second) {
			t.Error("WaitHookRuns = false after the seal's lines were handed over")
		}
		<-done
		lines := e.hookLines(t, e.sessionID())
		if len(lines) != 2 {
			t.Fatalf("hook_ran lines = %v, want one per hook", lines)
		}
		for _, l := range lines {
			if l["error"] != errCancelledSessionEnded {
				t.Errorf("line %v: error = %v", l["name"], l["error"])
			}
		}
	})

	t.Run("a skip record between BeginEnd and the seal", func(t *testing.T) {
		e := newHKEnv(t, "ask", hkHook("pa", hook.EventPatchApplied))
		sess := e.currentHookSession()
		run, _ := sess.begin("apply_patch")
		gate, entered := gateRecords(sess)
		e.BeginEnd()
		done := make(chan struct{})
		go func() {
			e.hooks.fireTool(sess, run, hook.EventPatchApplied, func() hook.Payload {
				t.Error("a payload was built after BeginEnd")
				return nil
			})
			close(done)
		}()
		held(t, e, entered)
		close(gate)
		if !e.WaitHookRuns(10 * time.Second) {
			t.Error("WaitHookRuns = false after the skip record was handed over")
		}
		<-done
		sess.finish(run)
		lines := e.hookLines(t, e.sessionID())
		if len(lines) != 1 || lines[0]["error"] != errCancelledSessionEnded {
			t.Errorf("hook_ran lines = %v, want one skip record", lines)
		}
	})
}

// TestNewSessionBuffersHookMessages: what a hook says while /new runs is held for
// TakeNewSessionMessages, in order, once; it is not sent while the window is open.
func TestNewSessionBuffersHookMessages(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	e.behave = func(context.Context, hook.Input) hook.Result {
		return hook.Result{ExitCode: 3, Failure: hook.FailExit, Err: nil, Stderr: []byte("refused\nmore")}
	}
	if err := e.NewSession(func(string) string { return "" }); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	msgs := e.TakeNewSessionMessages()
	if len(msgs) != 1 {
		t.Fatalf("buffered messages = %v, want one warning", msgs)
	}
	n, ok := msgs[0].(event.Notice)
	if !ok || n.Text != `hook "se" (session_end) failed: exit status 3: refused` {
		t.Errorf("message = %#v", msgs[0])
	}
	if again := e.TakeNewSessionMessages(); again != nil {
		t.Errorf("a second take returned %v", again)
	}
	// Best effort: nothing was sent to the frontend directly (the outbox is
	// ordered, so a sentinel flushes anything that was).
	if got := e.noticeTexts(t); len(got) != 0 {
		t.Errorf("the warning was also sent directly: %v", got)
	}
}

// TestHookWarningLineQuotesLineSeparators: the warning line and the record text
// of a hook that wrote U+2028, U+2029 or an escape sequence to stderr hold no
// character that could break a displayed line (m85-d3 S2).
func TestHookWarningLineQuotesLineSeparators(t *testing.T) {
	e := newHKEnv(t, "ask", hkHook("se", hook.EventSessionEnd))
	stderr := "bad\u2028line\u2029two\x1b[31mred\nsecond line"
	e.behave = func(context.Context, hook.Input) hook.Result {
		return hook.Result{ExitCode: 1, Failure: hook.FailExit, Stderr: []byte(stderr)}
	}
	sess := e.currentHookSession()
	e.hooks.beginNew()
	e.hooks.runEvent(context.Background(), sess, nil, hook.EventSessionEnd,
		hook.SessionEnd{Common: e.hooks.common(sess), Reason: EndReasonExit})
	e.hooks.endNew()

	msgs := e.TakeNewSessionMessages()
	if len(msgs) != 1 {
		t.Fatalf("messages = %v", msgs)
	}
	text := msgs[0].(event.Notice).Text
	for _, bad := range []string{"\u2028", "\u2029", "\x1b", "\n", "second"} {
		if strings.Contains(text, bad) {
			t.Errorf("warning %q contains %q", text, bad)
		}
	}
	if !strings.Contains(text, `\u2028`) || !strings.Contains(text, `\x1b`) {
		t.Errorf("warning %q does not show the quoted characters", text)
	}

	lines := e.hookLines(t, e.sessionID())
	if len(lines) != 1 {
		t.Fatalf("hook_ran lines = %v", lines)
	}
	rec, _ := lines[0]["error"].(string)
	for _, bad := range []string{"\u2028", "\u2029", "\x1b", "\n"} {
		if strings.Contains(rec, bad) {
			t.Errorf("record error %q contains %q", rec, bad)
		}
	}
}

// TestRecordFieldsBoundsWhatTheStoreWritesAsGiven: the name is made printable and
// cut at 64 bytes on a rune boundary, and an unknown event or source is written
// as "unknown".
func TestRecordFieldsBoundsWhatTheStoreWritesAsGiven(t *testing.T) {
	long := strings.Repeat("\u00e9", 100) // 200 bytes
	hc := config.HookConfig{Name: long, Event: "bogus", Source: "elsewhere"}
	r := recordFields(hc, "x", 2, 1500*time.Microsecond)
	if len(r.name) > maxRecordNameBytes || strings.ToValidUTF8(r.name, "") != r.name || r.name == "" {
		t.Errorf("name = %q (%d bytes)", r.name, len(r.name))
	}
	if r.event != "unknown" || r.source != "unknown" {
		t.Errorf("event/source = %q/%q, want unknown", r.event, r.source)
	}
	if r.exitCode != 2 || r.durationMS != 1 || r.errText != "x" {
		t.Errorf("record = %+v", r)
	}
	ctrl := recordFields(config.HookConfig{Name: "a\nb\x1bc", Event: hook.EventSessionEnd, Source: config.HookSourceProject}, "", 0, 0)
	if ctrl.name != "a b c" || ctrl.event != hook.EventSessionEnd || ctrl.source != config.HookSourceProject {
		t.Errorf("record = %+v", ctrl)
	}
}
