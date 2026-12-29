package app

// Tests for /undo beside tool-side hooks (m85-d4 and m8-d6, review 8, C1): /undo is
// refused while a hook of a patch is still running, because a formatter on
// patch_applied could write the patched content back over the restore.

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/hook"
)

// undoHookEnv is an App with a patch_applied hook whose run blocks while gated.
type undoHookEnv struct {
	*cpEnv
	a *App

	mu      sync.Mutex
	gated   bool
	entered chan struct{} // receives once for each gated run that has started
	release chan struct{} // closed by the test to let gated runs finish
}

// newUndoHookEnv builds the env over a plain folder holding a.txt = "a\n", with one
// patch_applied hook, not gated yet.
func newUndoHookEnv(t *testing.T) *undoHookEnv {
	t.Helper()
	e := &undoHookEnv{
		cpEnv:   newCPEnv(t, false, map[string]string{"a.txt": "a\n"}),
		entered: make(chan struct{}, 4),
		release: make(chan struct{}),
	}
	e.cfg.Hooks = config.HookList([]config.HookConfig{hkHook("fmt", hook.EventPatchApplied)})
	e.a = e.newApp()
	if err := e.a.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}
	if e.a.hooks == nil {
		t.Fatal("no hook host: the hook is not configured")
	}
	e.a.hooks.run = func(ctx context.Context, _ hook.Spec, in hook.Input) hook.Result {
		e.mu.Lock()
		gated := e.gated
		e.mu.Unlock()
		if gated {
			e.entered <- struct{}{}
			<-e.release
		}
		return hkOK()
	}
	return e
}

// gate makes the next hook runs block until the test closes release.
func (e *undoHookEnv) gate() {
	e.mu.Lock()
	e.gated = true
	e.mu.Unlock()
}

// waitEntered fails the test unless a gated hook run starts soon.
func (e *undoHookEnv) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-e.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the hook never started")
	}
}

// TestUndoRefusesWhileAToolHookRuns: a patch's patch_applied hook is still running
// (as after Esc, when the turn is gone but the tool goroutine goes on to its hook).
// /undo is refused with a plain text and changes nothing; once the hook has ended it
// goes through. Without the check the restore would run beside the hook.
func TestUndoRefusesWhileAToolHookRuns(t *testing.T) {
	e := newUndoHookEnv(t)
	e.gate()
	done := make(chan bool, 1)
	go func() { done <- e.applyOn(e.a, modifyDiff("a.txt", "a\n", "A\n")).OK }()
	e.waitEntered(t) // the patch is committed and sealed, its hook is running

	if got := e.read("a.txt"); got != "A\n" {
		t.Fatalf("a.txt = %q before the undo, want the patched content", got)
	}
	msg := undoRefused(t, e.a, "a tool hook is still running")
	if !strings.HasPrefix(msg, "cannot undo: ") {
		t.Errorf("refusal %q does not follow the undo refusal style", msg)
	}
	if got := e.read("a.txt"); got != "A\n" {
		t.Errorf("a.txt = %q after a refused undo, want it unchanged", got)
	}

	close(e.release)
	if !<-done {
		t.Fatal("apply_patch failed")
	}
	if !e.a.WaitHookRuns(10 * time.Second) {
		t.Fatal("the hook run did not end")
	}
	undoOKOn(t, e.a)
	if got := e.read("a.txt"); got != "a\n" {
		t.Errorf("a.txt = %q after the undo, want the original", got)
	}
}

// TestUndoRefusesWhenAHookStartsAfterThePlan: UndoPlan finds nothing running, then a
// hook starts, then the confirmed Undo runs. Undo checks again under opMu and refuses.
func TestUndoRefusesWhenAHookStartsAfterThePlan(t *testing.T) {
	e := newUndoHookEnv(t)
	e.mustApplyOn(t, modifyDiff("a.txt", "a\n", "A\n")) // hook not gated: runs and ends
	if !e.a.WaitHookRuns(10 * time.Second) {
		t.Fatal("the hook run did not end")
	}
	plan := e.a.UndoPlan()
	if plan.Refusal != "" {
		t.Fatalf("UndoPlan refused with no hook running: %s", plan.Refusal)
	}

	// A later tool call of the same session fires its hook now, between the plan and
	// the confirm.
	e.gate()
	sess := e.a.currentHookSession()
	run, ok := sess.begin("apply_patch")
	if !ok {
		t.Fatal("session refused the tool call")
	}
	fired := make(chan struct{})
	go func() {
		defer close(fired)
		defer sess.finish(run)
		diff := modifyDiff("a.txt", "a\n", "A\n")
		e.a.hooks.fireToolEnd(sess, run, toolCallView{name: "apply_patch", input: []byte(`{"diff":` + hkJSONString(diff) + `}`)}, true, nil, &approvalWait{})
	}()
	e.waitEntered(t)

	out := e.a.Undo(plan.Seq, plan.Session)
	checkRefusal(t, out.Refusal, "a tool hook is still running")
	if got := e.read("a.txt"); got != "A\n" {
		t.Errorf("a.txt = %q after a refused undo, want it unchanged", got)
	}

	close(e.release)
	<-fired
	if out := e.a.Undo(plan.Seq, plan.Session); out.Refusal != "" {
		t.Errorf("Undo after the hook ended refused: %s", out.Refusal)
	}
}

// TestUndoRefusesWhileAHookCallIsRegistered: a tool call that fires a configured
// event is registered with the hook session before its tool runs and until its
// hooks end, which covers the gap between the patch freeing the checkpointer's
// slot and the hook's record unit beginning. A call of a tool that fires nothing
// does not hold /undo.
func TestUndoRefusesWhileAHookCallIsRegistered(t *testing.T) {
	e := newUndoHookEnv(t)
	e.mustApplyOn(t, modifyDiff("a.txt", "a\n", "A\n"))
	if !e.a.WaitHookRuns(10 * time.Second) {
		t.Fatal("the hook run did not end")
	}
	sess := e.a.currentHookSession()

	read, _ := sess.begin("read_file")
	if plan := e.a.UndoPlan(); plan.Refusal != "" {
		t.Errorf("UndoPlan refused while only a read_file call is registered: %s", plan.Refusal)
	}
	sess.finish(read)

	run, _ := sess.begin("apply_patch")
	undoRefused(t, e.a, "a tool hook is still running")
	sess.finish(run)
	if plan := e.a.UndoPlan(); plan.Refusal != "" {
		t.Errorf("UndoPlan refused after the call finished: %s", plan.Refusal)
	}
}

// TestCloseWaitsForARunningUndo (review 8, W1): while a restore runs, UndoRunning
// reports it, and waitUndo (which Close calls before it cancels the root context)
// blocks until the restore has ended; with none running it returns at once.
func TestCloseWaitsForARunningUndo(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	a := e.a
	if a.UndoRunning() {
		t.Fatal("UndoRunning before any undo")
	}
	a.waitUndo() // returns at once

	end := a.beginUndo()
	if !a.UndoRunning() {
		t.Fatal("UndoRunning = false during a restore")
	}
	waited := make(chan struct{})
	go func() {
		a.waitUndo()
		close(waited)
	}()
	select {
	case <-waited:
		t.Fatal("waitUndo returned while the restore was running")
	case <-time.After(100 * time.Millisecond):
	}
	end()
	select {
	case <-waited:
	case <-time.After(10 * time.Second):
		t.Fatal("waitUndo did not return after the restore ended")
	}
	if a.UndoRunning() {
		t.Error("UndoRunning = true after the restore ended")
	}
}

// mustApplyOn applies diff on the env's hook App and fails the test unless it works.
func (e *undoHookEnv) mustApplyOn(t *testing.T, diff string) {
	t.Helper()
	if res := e.applyOn(e.a, diff); !res.OK {
		t.Fatalf("apply_patch failed: %s", res.Content)
	}
}
