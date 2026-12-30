package app

// Test of the context `kirsch run`'s headless exit gives EndSession (m85-d9 step C,
// design 2.8 and 4.3). Like hooks_test.go it runs the host with the fake runner, so
// no process starts.

import (
	"context"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/hook"
)

// TestHeadlessEndCtxNotDerivedFromRoot: with the App's root already cancelled (the
// headless SIGINT fallback does CancelRoot before EndSession), EndSession given
// context.WithoutCancel(root) starts the session_end hook and records it as run: the
// runner is called, its context is alive when it starts, the payload says `cancel`,
// and the hook_ran line carries no error. That is why the seam's context must not
// descend from RootContext. The control gives EndSession the root itself: the hook
// never starts, the runner is not called, and the hook_ran line reads `cancelled`.
func TestHeadlessEndCtxNotDerivedFromRoot(t *testing.T) {
	for _, tc := range []struct {
		name    string
		derive  func(root context.Context) context.Context
		wantRun bool
	}{
		{"WithoutCancel(root)", context.WithoutCancel, true},
		{"the root itself (control)", func(root context.Context) context.Context { return root }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newHKEnv(t, "edits", hkHook("closer", hook.EventSessionEnd))
			// fakeRun calls behave on EndSession's own goroutine, which is this one, so
			// the variable needs no lock.
			ctxAliveAtStart := false
			e.behave = func(ctx context.Context, _ hook.Input) hook.Result {
				ctxAliveAtStart = ctx.Err() == nil
				return hkOK()
			}
			root := e.RootContext()
			e.CancelRoot()
			if root.Err() == nil {
				t.Fatal("control: the root is not cancelled")
			}

			e.EndSession(tc.derive(root), EndReasonCancel)

			calls := e.callsFor(hook.EventSessionEnd)
			lines := e.hookLines(t, e.sessionID())
			if len(lines) != 1 || lines[0]["name"] != "closer" {
				t.Fatalf("hook_ran lines = %v, want one for closer", lines)
			}
			errText, _ := lines[0]["error"].(string)
			if tc.wantRun {
				if len(calls) != 1 {
					t.Fatalf("the runner was called %d times, want once", len(calls))
				}
				if p := calls[0].decode(t); p["reason"] != EndReasonCancel {
					t.Errorf("payload reason = %v, want %s", p["reason"], EndReasonCancel)
				}
				if !ctxAliveAtStart {
					t.Error("the hook's context was already ended when it started")
				}
				if errText != "" {
					t.Errorf("hook_ran error = %q, want none: the hook ran", errText)
				}
				return
			}
			if len(calls) != 0 {
				t.Errorf("the runner was called %d times, want none under the cancelled root", len(calls))
			}
			if !strings.Contains(errText, "cancelled") {
				t.Errorf("hook_ran error = %q, want it to read cancelled", errText)
			}
		})
	}
}
