package app

// Tests of the App's half of the verify-before-done nudge (m8-d8 step 4c, design
// note section 8, tests 8 to 15). The tracker and the agent's check are tested in
// internal/agent; these pin what only the App decides: which tool results count as
// an applied patch or as a command that ran, where the state is reset, and the
// nudge's message and session line.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

// pendingPatches returns how many applied patches the App's verify tracker holds
// with no command since, without changing it. The tracker has no read-only
// accessor, so the probe takes the nudge and then puts the state back: reset, then
// the same number of PatchApplied calls, which also clears the taken flag. It is
// only for tests that never take the nudge themselves.
func pendingPatches(a *App) int {
	n, ok := a.verify.Take()
	if !ok {
		return 0
	}
	a.verify.CommandRan()
	for i := 0; i < n; i++ {
		a.verify.PatchApplied()
	}
	return n
}

// newNudgeEnv builds the interactive hook env with the given hooks (none is the
// usual case). Every approval card is answered "once" at once, patches are at
// level ask, and the host, when there is one, runs fake hooks.
func newNudgeEnv(t *testing.T, hooks ...config.HookConfig) *hkEnv {
	t.Helper()
	return buildHKEnv(t, "ask", false, hooks)
}

// denyApprovals makes e answer every approval card "reject", as a person pressing
// n would. It records each message as the env's own function does, so
// approvalsAsked still counts the cards.
func denyApprovals(e *hkEnv) {
	e.sendFn = func(msg any) {
		e.mu.Lock()
		e.msgs = append(e.msgs, msg)
		e.mu.Unlock()
		if req, ok := msg.(tui.ApprovalRequestedMsg); ok {
			e.Resolve(req.ID, ApprovalOutcomeDeny)
		}
	}
}

// approvalsAsked returns how many approval cards e's frontend has been sent.
func approvalsAsked(e *hkEnv) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, m := range e.msgs {
		if _, ok := m.(tui.ApprovalRequestedMsg); ok {
			n++
		}
	}
	return n
}

// TestExecutorCountsOnlyAppliedPatches (m8-d8 test 8): through the real
// toolExecutor.Invoke, an apply_patch that returned OK counts one patch; a patch
// the person rejected, one the workspace refused, one that did not stage and one
// that failed after it was approved count none, and a shadow run's OK proposal
// counts none. Control: the non-shadow OK case counts, and two applied patches
// count two.
func TestExecutorCountsOnlyAppliedPatches(t *testing.T) {
	const (
		outside = "--- /dev/null\n+++ b/../outside.txt\n@@ -0,0 +1 @@\n+x\n"
		stale   = "--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n package nope\n+// one\n"
	)
	rows := []struct {
		name       string
		setup      func(t *testing.T, e *hkEnv)
		diff       string
		wantOK     bool
		wantAsked  bool // an approval card was shown, so the failure came after the question
		wantStaged int
	}{
		{"applied (control)", nil, modifyA, true, true, 1},
		{"rejected by the person", func(_ *testing.T, e *hkEnv) { denyApprovals(e) }, modifyA, false, true, 0},
		{"refused by a workspace path", nil, outside, false, false, 0},
		{"failed to stage", nil, stale, false, false, 0},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			e := newNudgeEnv(t)
			if r.setup != nil {
				r.setup(t, e)
			}
			res := applyPatchCall(t, e.App, r.diff)
			if res.OK != r.wantOK {
				t.Fatalf("result OK = %v (%s), want %v", res.OK, res.Content, r.wantOK)
			}
			if asked := approvalsAsked(e) > 0; asked != r.wantAsked {
				t.Errorf("approval asked = %v, want %v (so the row is not the case its name says)", asked, r.wantAsked)
			}
			if got := pendingPatches(e.App); got != r.wantStaged {
				t.Errorf("pending patches = %d, want %d", got, r.wantStaged)
			}
		})
	}

	// A patch that fails after the person approved it: the file's name cannot be
	// written to a checkpoint line, which is checked after the approval and before
	// anything is written (as TestCheckpointPathValidationRefusalHasThePrefix pins).
	// It may have changed files in other failures (Q8), but only OK counts.
	t.Run("failed after approval", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("a backslash is a path separator on windows")
		}
		const file = `we\ird.txt`
		e := newCPEnv(t, false, map[string]string{file: "old\n"})
		res := e.apply(modifyDiff(file, "old\n", "new\n"))
		if res.OK || !strings.Contains(res.Content, "patch not applied: could not save a checkpoint:") {
			t.Fatalf("result = %+v, want the checkpoint failure, which comes after the approval", res)
		}
		if got := pendingPatches(e.a); got != 0 {
			t.Errorf("pending patches = %d, want 0", got)
		}
	})

	t.Run("two applied patches count two", func(t *testing.T) {
		e := newNudgeEnv(t)
		for _, d := range []string{createNew, modifyA} {
			if res := applyPatchCall(t, e.App, d); !res.OK {
				t.Fatalf("patch failed: %s", res.Content)
			}
		}
		if got := pendingPatches(e.App); got != 2 {
			t.Errorf("pending patches = %d, want 2", got)
		}
	})

	t.Run("a shadow run's proposal", func(t *testing.T) {
		e := newShadowEnv(t, shadowOpts{File: allowAll})
		res := applyPatchCall(t, e.App, modifyA)
		if !res.OK || !strings.HasPrefix(res.Content, "patch proposed (#1, not applied)") {
			t.Fatalf("result = %+v, want an OK proposal", res)
		}
		if got := pendingPatches(e.App); got != 0 {
			t.Errorf("a shadow proposal counted: pending patches = %d, want 0", got)
		}

		// Control: the same file and patch in a normal headless App apply and count.
		n := newShadowEnv(t, shadowOpts{Normal: true, File: allowAll})
		if res := applyPatchCall(t, n.App, modifyA); !res.OK || strings.HasPrefix(res.Content, "patch proposed") {
			t.Fatalf("control: result = %+v, want an applied patch", res)
		}
		if got := pendingPatches(n.App); got != 1 {
			t.Errorf("control: pending patches = %d, want 1", got)
		}
	})
}

// commandOutcomeOf runs run_command straight through the registry on ctx with an
// outcome holder, as toolExecutor.Invoke does, and returns the filled outcome. It
// is the pin of design note section 1.3: the exit code a cancelled or timed-out
// command leaves in the outcome is -1, which is what keeps it from resetting.
func commandOutcomeOf(e *hkEnv, ctx context.Context, input map[string]any) tool.CommandOutcome {
	raw, err := json.Marshal(input)
	if err != nil {
		panic(err)
	}
	var out tool.CommandOutcome
	e.reg.Invoke(tool.WithCommandOutcome(ctx, &out), "run_command", raw)
	return out
}

// TestExecutorCommandResetsOnlyWhenRan (m8-d8 test 9): with real short processes, a
// run_command that exits 0 and one that exits 1 reset the state; a command the
// turn's context cancels while it runs, one that passes its timeout, one ended by a
// signal, and every command that never ran (denied by policy, rejected by the
// person, bad input, refused by the workspace, failed to start, refused while the
// session is read-only, withheld by the profile) leave it pending. For the cancel
// and the timeout the test also reads the filled CommandOutcome and requires a
// non-empty Argv and ExitCode -1. Control: exit 0 resets.
func TestExecutorCommandResetsOnlyWhenRan(t *testing.T) {
	sh := func(script string) map[string]any { return map[string]any{"argv": []string{"sh", "-c", script}} }
	run := func(input map[string]any) func(*testing.T, *hkEnv) agent.ToolResult {
		return func(_ *testing.T, e *hkEnv) agent.ToolResult {
			return invokeTool(context.Background(), e.App, "run_command", input)
		}
	}
	// startedFile makes a command that creates name, then sleeps for a long time.
	startedFile := func(name string) map[string]any { return sh("touch " + name + "; sleep 30") }
	waitFile := func(t *testing.T, e *hkEnv, name string) {
		t.Helper()
		hkUntil(t, "the command to start", func() bool {
			_, err := os.Stat(filepath.Join(e.repo, name))
			return err == nil
		})
	}

	rows := []struct {
		name      string
		hooks     []config.HookConfig
		setup     func(t *testing.T, e *hkEnv)
		call      func(t *testing.T, e *hkEnv) agent.ToolResult
		wantReset bool
	}{
		{name: "exit 0 (control)", call: run(sh("exit 0")), wantReset: true},
		{name: "exit 1", call: run(sh("exit 1")), wantReset: true},
		{name: "cancelled while it runs", call: func(t *testing.T, e *hkEnv) agent.ToolResult {
			turn := e.BeginTurn()
			done := make(chan agent.ToolResult, 1)
			go func() { done <- invokeTool(turn, e.App, "run_command", startedFile("cancel-started")) }()
			waitFile(t, e, "cancel-started")
			e.CancelTurn()
			return <-done
		}},
		{name: "past its timeout", call: run(map[string]any{"argv": []string{"sleep", "30"}, "timeout_seconds": 1})},
		{name: "ended by a signal", call: run(sh("kill -9 $$"))},
		{name: "denied by policy", call: run(map[string]any{"argv": []string{"git", "push", "origin"}})},
		{name: "rejected by the person", setup: func(_ *testing.T, e *hkEnv) { denyApprovals(e) }, call: run(map[string]any{"argv": []string{"echo", "hi"}})},
		{name: "bad input", call: run(map[string]any{"argv": []string{}})},
		{name: "refused by the workspace", call: run(map[string]any{"argv": []string{"echo", "hi"}, "cwd": "../outside"})},
		{name: "failed to start", call: run(map[string]any{"argv": []string{"kirsch-no-such-binary-xyz"}})},
		{
			name:  "refused while read-only",
			hooks: []config.HookConfig{hkBlock("gate", hook.EventPatchApplied)},
			setup: func(t *testing.T, e *hkEnv) {
				if e.hooks == nil {
					t.Fatal("no hook host")
				}
				e.hooks.readOnly.Store(&ReadOnlyInfo{Hook: "gate", Event: hook.EventPatchApplied, Reason: "exit status 3"})
			},
			call: run(map[string]any{"argv": []string{"echo", "hi"}}),
		},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			e := newNudgeEnv(t, r.hooks...)
			if r.setup != nil {
				r.setup(t, e)
			}
			e.verify.PatchApplied()
			if got := pendingPatches(e.App); got != 1 {
				t.Fatalf("pending before the call = %d, want 1", got)
			}
			res := r.call(t, e)
			t.Logf("result: ok=%v kind=%q", res.OK, res.ErrorKind)
			want := 1
			if r.wantReset {
				want = 0
			}
			if got := pendingPatches(e.App); got != want {
				t.Errorf("pending after the call = %d, want %d", got, want)
			}
		})
	}

	// A profile withholds run_command before it runs. The profile env is a different
	// fixture from the hook env above, so this row stands apart from the table.
	t.Run("withheld by the profile", func(t *testing.T) {
		e, _ := newAgentEnv(t, agentConfig(), 0, profileSet())
		if err := e.SetStartupAgent("review"); err != nil {
			t.Fatalf("SetStartupAgent(review): %v", err)
		}
		e.verify.PatchApplied()
		res := invokeTool(context.Background(), e.App, "run_command", map[string]any{"argv": []string{"echo", "hi"}})
		if res.OK || res.ErrorKind != string(tool.KindPolicyDenied) {
			t.Fatalf("result = %+v, want the profile's refusal", res)
		}
		if got := pendingPatches(e.App); got != 1 {
			t.Errorf("pending after a withheld command = %d, want 1", got)
		}
	})

	// The outcome pin: for the cancel and the timeout, the outcome run_command fills
	// holds the command and exit code -1, so the executor's rule keeps them pending.
	t.Run("outcome of a cancelled command", func(t *testing.T) {
		e := newNudgeEnv(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		got := make(chan tool.CommandOutcome, 1)
		go func() { got <- commandOutcomeOf(e, ctx, startedFile("outcome-started")) }()
		waitFile(t, e, "outcome-started")
		cancel()
		out := <-got
		if len(out.Argv) == 0 || out.ExitCode != -1 {
			t.Errorf("outcome = %+v, want a non-empty Argv and ExitCode -1", out)
		}
	})
	t.Run("outcome of a timed-out command", func(t *testing.T) {
		e := newNudgeEnv(t)
		out := commandOutcomeOf(e, context.Background(), map[string]any{"argv": []string{"sleep", "30"}, "timeout_seconds": 1})
		if len(out.Argv) == 0 || out.ExitCode != -1 {
			t.Errorf("outcome = %+v, want a non-empty Argv and ExitCode -1", out)
		}
	})
	t.Run("outcome of a command that exits 3 (control)", func(t *testing.T) {
		e := newNudgeEnv(t)
		out := commandOutcomeOf(e, context.Background(), sh("exit 3"))
		if len(out.Argv) == 0 || out.ExitCode != 3 {
			t.Errorf("outcome = %+v, want a non-empty Argv and ExitCode 3", out)
		}
	})
}

// TestNudgeHooksDoNotCount (m8-d8 test 10): a patch_applied and a command_finished
// hook that fire neither reset nor add to the pending state. The same session with
// no hooks gives the same trace. The trace is the pending count after a patch, after
// a denied command (which never ran) and after a command that ran.
func TestNudgeHooksDoNotCount(t *testing.T) {
	trace := func(e *hkEnv) []int {
		var out []int
		if res := applyPatchCall(t, e.App, modifyA); !res.OK {
			t.Fatalf("patch failed: %s", res.Content)
		}
		out = append(out, pendingPatches(e.App))
		invokeTool(context.Background(), e.App, "run_command", map[string]any{"argv": []string{"git", "push", "origin"}})
		out = append(out, pendingPatches(e.App))
		if res := invokeTool(context.Background(), e.App, "run_command", map[string]any{"argv": []string{"echo", "hi"}}); !res.OK {
			t.Fatalf("command failed: %s", res.Content)
		}
		return append(out, pendingPatches(e.App))
	}
	want := []int{1, 1, 0}

	withHooks := newNudgeEnv(t, hkHook("pa", hook.EventPatchApplied), hkHook("cf", hook.EventCommandFinished))
	if withHooks.hooks == nil {
		t.Fatal("no hook host")
	}
	got := trace(withHooks)
	if !slices.Equal(got, want) {
		t.Errorf("trace with hooks = %v, want %v", got, want)
	}
	if !withHooks.WaitHookRuns(10 * time.Second) {
		t.Fatal("the hook runs did not end")
	}
	if n := len(withHooks.callsFor(hook.EventPatchApplied)); n != 1 {
		t.Errorf("patch_applied hook ran %d times, want 1 (the hook must have fired for the test to mean anything)", n)
	}
	if n := len(withHooks.callsFor(hook.EventCommandFinished)); n < 1 {
		t.Errorf("command_finished hook ran %d times, want at least 1", n)
	}

	// Control: the same session without hooks.
	if got := trace(newNudgeEnv(t)); !slices.Equal(got, want) {
		t.Errorf("trace without hooks = %v, want %v", got, want)
	}
}

// TestCommandOutcomeAttachedWithoutHooks (m8-d8 test 11): with no hook configured
// there is no host, yet a command that ran and exited non-zero still clears the
// state, which it can only do if the executor attached an outcome holder and read
// it. With a hook configured the result is the same, and the hook still runs once.
func TestCommandOutcomeAttachedWithoutHooks(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hooks []config.HookConfig
	}{
		{"no hooks", nil},
		{"a command_finished hook", []config.HookConfig{hkHook("cf", hook.EventCommandFinished)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newNudgeEnv(t, tc.hooks...)
			if (e.hooks == nil) != (len(tc.hooks) == 0) {
				t.Fatalf("hook host present = %v for %d hooks", e.hooks != nil, len(tc.hooks))
			}
			e.verify.PatchApplied()
			res := invokeTool(context.Background(), e.App, "run_command", map[string]any{"argv": []string{"sh", "-c", "exit 3"}})
			if res.OK {
				t.Fatalf("a command that exited 3 was OK: %+v", res)
			}
			if got := pendingPatches(e.App); got != 0 {
				t.Errorf("pending after a command that ran = %d, want 0", got)
			}
			if len(tc.hooks) > 0 {
				if !e.WaitHookRuns(10 * time.Second) {
					t.Fatal("the hook run did not end")
				}
				if n := len(e.callsFor(hook.EventCommandFinished)); n != 1 {
					t.Errorf("command_finished ran %d times, want 1", n)
				}
			}
		})
	}
}

// nudgesIn returns the event.Nudge messages in msgs, in order.
func nudgesIn(msgs []any) []event.Nudge {
	var out []event.Nudge
	for _, m := range msgs {
		if n, ok := m.(event.Nudge); ok {
			out = append(out, n)
		}
	}
	return out
}

// TestNudgeSurvivesCompaction (m8-d8 test 12): a patch pending, an automatic
// compaction before the turn, then a text-only end: the nudge still comes, and its
// session line is written. Control: the same run with no pending patch has neither.
func TestNudgeSurvivesCompaction(t *testing.T) {
	for _, pending := range []bool{true, false} {
		name := map[bool]string{true: "a patch pending", false: "no patch (control)"}[pending]
		t.Run(name, func(t *testing.T) {
			e := newCompactionEnv(t, 8192, provider.Turn{Text: compactionSummary}, turnReply)
			e.a.cfg.Verify.TestCommand = config.VerifyCommand{"go", "test", "./..."}
			if pending {
				e.a.verify.PatchApplied()
			}
			e.seed(8, compactionThreshold+2500)
			msgs := e.submit()

			if !findMsgType[tui.SessionCompactedMsg](msgs) {
				t.Fatal("the run did not compact, so the test does not cover compaction")
			}
			got := nudgesIn(msgs)
			lines := countOf(e.logTypes(), "nudge")
			if !pending {
				if len(got) != 0 || lines != 0 {
					t.Errorf("control: %d nudge messages and %d lines, want none", len(got), lines)
				}
				return
			}
			want := []event.Nudge{{Reason: "unverified_patches", Patches: 1, Command: []string{"go", "test", "./..."}}}
			if len(got) != 1 || got[0].Reason != want[0].Reason || got[0].Patches != 1 || !slices.Equal(got[0].Command, want[0].Command) {
				t.Errorf("nudges = %+v, want %+v", got, want)
			}
			if lines != 1 {
				t.Errorf("nudge lines in the session file = %d, want 1", lines)
			}
		})
	}
}

// TestNudgeResets (m8-d8 test 12): a successful /undo, /new and a resumed session
// each clear a pending state; an undo that returns a Refusal does not, whether it
// refused before it touched a file or failed part way. Control: with no reset call
// the state stays pending.
func TestNudgeResets(t *testing.T) {
	setup := func(t *testing.T) *cpEnv {
		t.Helper()
		e := newCPEnv(t, false, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
		e.mustApply(modifyDiff("a.txt", "a\n", "A\n") + modifyDiff("b.txt", "b\n", "B\n"))
		if got := pendingPatches(e.a); got != 1 {
			t.Fatalf("pending after an applied patch = %d, want 1", got)
		}
		return e
	}

	t.Run("control: no reset", func(t *testing.T) {
		e := setup(t)
		if got := pendingPatches(e.a); got != 1 {
			t.Errorf("pending = %d, want it still 1", got)
		}
	})
	t.Run("a successful undo", func(t *testing.T) {
		e := setup(t)
		undoOK(t, e)
		if got := pendingPatches(e.a); got != 0 {
			t.Errorf("pending after /undo = %d, want 0", got)
		}
	})
	t.Run("an undo refused before it touched a file", func(t *testing.T) {
		e := setup(t)
		e.write("a.txt", "edited by hand\n")
		undoRefused(t, e.a, "cannot undo")
		if got := pendingPatches(e.a); got != 1 {
			t.Errorf("pending after a refused /undo = %d, want 1", got)
		}
	})
	// A refusal that comes from the restore itself, after the plan was accepted: the
	// first swap fails and everything is put back. This is the path on which Undo
	// reaches the reset check, so it is the row that fails if the check is dropped.
	t.Run("an undo whose restore was rolled back", func(t *testing.T) {
		e := setup(t)
		e.a.checkpoints.swapHook = func(step int, rollback bool) error {
			if !rollback && step == 0 {
				return errors.New("disk on fire")
			}
			return nil
		}
		undoRefused(t, e.a, "every file is as it was")
		if got := pendingPatches(e.a); got != 1 {
			t.Errorf("pending after a rolled-back /undo = %d, want 1", got)
		}
	})
	t.Run("an undo that failed part way", func(t *testing.T) {
		e := setup(t)
		e.a.checkpoints.swapHook = func(step int, rollback bool) error {
			if step == 1 && !rollback || step == 0 && rollback {
				return errors.New("disk on fire")
			}
			return nil
		}
		if got := e.a.Undo(1, liveSession(e.a)).Refusal; !strings.Contains(got, "undo failed part way") {
			t.Fatalf("refusal = %q, want the part-way failure", got)
		}
		if got := pendingPatches(e.a); got != 1 {
			t.Errorf("pending after an undo that failed part way = %d, want 1", got)
		}
	})
	t.Run("/new", func(t *testing.T) {
		e := setup(t)
		if err := e.a.NewSession(getenvKey); err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		if got := pendingPatches(e.a); got != 0 {
			t.Errorf("pending after /new = %d, want 0", got)
		}
	})
	t.Run("a resumed session", func(t *testing.T) {
		e := setup(t)
		e.a.Close()
		a2 := e.newApp()
		a2.verify.PatchApplied() // pending in this process before the resume
		if got := pendingPatches(a2); got != 1 {
			t.Fatalf("pending before the resume = %d, want 1", got)
		}
		if err := a2.ResumeLastSession(); err != nil {
			t.Fatalf("ResumeLastSession: %v", err)
		}
		if got := pendingPatches(a2); got != 0 {
			t.Errorf("pending after a resume = %d, want 0", got)
		}
	})
}

// nudgeTurn runs one prompt through Submit on e with the fake provider's scripted
// turns already installed, waits for the turn to end and for the outbox to deliver
// everything queued, and returns the messages e's frontend holds.
func nudgeTurn(t *testing.T, e *hkEnv, text string) []any {
	t.Helper()
	completed := func() int {
		e.mu.Lock()
		defer e.mu.Unlock()
		n := 0
		for _, m := range e.msgs {
			if _, ok := m.(event.TurnComplete); ok {
				n++
			}
		}
		return n
	}
	before := completed()
	e.Submit(text, getenvKey)
	hkUntil(t, "the turn to complete", func() bool { return completed() > before })
	e.inFlight.Wait()
	e.noticeTexts(t) // flushes the outbox
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]any(nil), e.msgs...)
}

// useFake gives e a fake provider that replays turns.
func useFake(e *hkEnv, turns ...provider.Turn) *provider.Fake {
	fake := provider.NewFake(turns...)
	e.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return fake, nil
	}
	return fake
}

// patchCall is the fake model's call of apply_patch with diff.
func patchCall(t *testing.T, id, diff string) provider.ToolCall {
	t.Helper()
	input, err := json.Marshal(map[string]string{"diff": diff})
	if err != nil {
		t.Fatal(err)
	}
	return provider.ToolCall{ID: id, Name: "apply_patch", Input: input}
}

// sessionLinesOf returns every line of e's live session file, in file order, after
// flushing the store.
func sessionLinesOf(t *testing.T, e *hkEnv) []map[string]any {
	t.Helper()
	id := e.sessionID()
	e.storeMu.Lock()
	st := e.store
	e.storeMu.Unlock()
	if st != nil {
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
	return lines
}

// TestNudgeSessionLineOrder (m8-d8 test 13, and the App wiring of the whole
// feature): a real Submit whose model applies an approved patch and then ends with
// text. The App gave the Agent its tracker, so a nudge comes: one event.Nudge with
// the count and the configured command, after the final reply's usage and before
// TurnComplete, and one session `nudge` line before the turn.completed line of the
// same turn. The command is cleaned and capped in the line. A second prompt that
// ends with text and applies nothing gives no second nudge (once per stretch), and
// a run whose model applies no patch gives none (control).
func TestNudgeSessionLineOrder(t *testing.T) {
	dirty := "te\nst\x1b[31m"
	long := strings.Repeat("a", 300)

	e := newNudgeEnv(t)
	e.cfg.Verify.TestCommand = config.VerifyCommand{"go", dirty, long}
	useFake(e,
		provider.Turn{ToolCalls: []provider.ToolCall{patchCall(t, "p1", modifyA)}},
		provider.Turn{Text: "done", Usage: provider.Usage{InputTokens: 1, OutputTokens: 1}},
		provider.Turn{Text: "anything else?"},
	)
	msgs := nudgeTurn(t, e, "fix it")

	nudges := nudgesIn(msgs)
	if len(nudges) != 1 {
		t.Fatalf("nudge messages = %d, want 1: %+v", len(nudges), nudges)
	}
	n := nudges[0]
	if n.Reason != "unverified_patches" || n.Patches != 1 || !slices.Equal(n.Command, []string{"go", dirty, long}) {
		t.Errorf("nudge = %+v, want one unverified patch and the configured command as set", n)
	}
	// Order on the stream: after the reply's usage, before TurnComplete.
	idx := func(match func(any) bool) int {
		for i, m := range msgs {
			if match(m) {
				return i
			}
		}
		return -1
	}
	nudgeAt := idx(func(m any) bool { _, ok := m.(event.Nudge); return ok })
	completeAt := idx(func(m any) bool { _, ok := m.(event.TurnComplete); return ok })
	lastUsage := -1
	for i, m := range msgs {
		if _, ok := m.(event.Usage); ok {
			lastUsage = i
		}
	}
	if lastUsage < 0 || lastUsage >= nudgeAt || nudgeAt >= completeAt {
		t.Errorf("order: last usage at %d, nudge at %d, turn complete at %d; want usage < nudge < complete", lastUsage, nudgeAt, completeAt)
	}

	// The session line: before this turn's turn.completed line, with the fields of
	// design note section 4 and the command cleaned and cut.
	lines := sessionLinesOf(t, e)
	nudgeLine, completedLine := -1, -1
	for i, l := range lines {
		switch l["type"] {
		case "nudge":
			nudgeLine = i
		case "turn.completed":
			completedLine = i
		}
	}
	if nudgeLine < 0 || completedLine < 0 || nudgeLine > completedLine {
		t.Fatalf("nudge line at %d, turn.completed at %d; want the nudge first", nudgeLine, completedLine)
	}
	l := lines[nudgeLine]
	cmd, _ := l["command"].([]any)
	if l["turn"] != float64(1) || l["patches"] != float64(1) || len(cmd) != 3 {
		t.Fatalf("nudge line = %v, want turn 1, patches 1 and three command elements", l)
	}
	if got := cmd[1].(string); got != "te st [31m" {
		t.Errorf("command[1] = %q, want the control characters made spaces", got)
	}
	if got := cmd[2].(string); len(got) != 256 {
		t.Errorf("command[2] is %d bytes, want it cut to 256", len(got))
	}

	// Once per stretch: a second prompt that applies nothing nudges no more.
	msgs = nudgeTurn(t, e, "and now?")
	if got := len(nudgesIn(msgs)); got != 1 {
		t.Errorf("nudge messages after a second text-only turn = %d, want still 1", got)
	}
	if got := len(sessionLinesOfType(sessionLinesOf(t, e), "nudge")); got != 1 {
		t.Errorf("nudge lines after a second text-only turn = %d, want still 1", got)
	}

	// Control: a model that applies no patch gets no nudge and no line.
	c := newNudgeEnv(t)
	useFake(c, provider.Turn{Text: "nothing to change"})
	if got := len(nudgesIn(nudgeTurn(t, c, "look"))); got != 0 {
		t.Errorf("control: %d nudge messages, want none", got)
	}
	if got := len(sessionLinesOfType(sessionLinesOf(t, c), "nudge")); got != 0 {
		t.Errorf("control: %d nudge lines, want none", got)
	}
}

// sessionLinesOfType filters lines to those of type typ.
func sessionLinesOfType(lines []map[string]any, typ string) []map[string]any {
	var out []map[string]any
	for _, l := range lines {
		if l["type"] == typ {
			out = append(out, l)
		}
	}
	return out
}

// TestNudgeRunsNothing (m8-d8 test 15): after a nudge with a test command
// configured, no run_command was invoked (no tool card for one, and the command's
// own side effect is absent), the registry's tool set is unchanged, and the model
// was asked exactly twice, for the turn's two replies, so the nudge did not start
// a model request.
func TestNudgeRunsNothing(t *testing.T) {
	e := newNudgeEnv(t)
	e.cfg.Verify.TestCommand = config.VerifyCommand{"touch", "nudge-ran.txt"}
	fake := useFake(e,
		provider.Turn{ToolCalls: []provider.ToolCall{patchCall(t, "p1", modifyA)}},
		provider.Turn{Text: "done"},
		provider.Turn{Text: "unexpected third request"},
	)
	namesBefore := slices.Clone(e.Registry().Names())

	msgs := nudgeTurn(t, e, "fix it")
	if len(nudgesIn(msgs)) != 1 {
		t.Fatalf("nudges = %+v, want one (otherwise this test proves nothing)", nudgesIn(msgs))
	}
	for _, m := range msgs {
		if s, ok := m.(tui.ToolStartedMsg); ok && s.Name == "run_command" {
			t.Errorf("a run_command card was started: %+v", s)
		}
	}
	if _, err := os.Stat(filepath.Join(e.repo, "nudge-ran.txt")); err == nil {
		t.Error("the configured test command ran")
	}
	if got := len(fake.Requests()); got != 2 {
		t.Errorf("model requests = %d, want 2 (the patch turn and the reply)", got)
	}
	if got := e.Registry().Names(); !slices.Equal(got, namesBefore) {
		t.Errorf("registry tools changed: %v, was %v", got, namesBefore)
	}
}
