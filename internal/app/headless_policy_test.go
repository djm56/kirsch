package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/workspace"
)

// policyEnv is an App over a throwaway git repository whose config turns on every
// interactive auto-approval setting: patches at the edits level over *.go, ls and
// another command on the allowlist, command approval off, and session grants
// allowed. With headless set, a stub frontend is connected and decides; without
// it, a collector stands for the TUI and no card is expected.
type policyEnv struct {
	a    *App
	repo string
	fe   *stubFE

	mu   sync.Mutex
	msgs []any
}

// newPolicyEnv builds the env. The workspace lock is marked held before anything
// asks about a patch (the precondition of design section 2.3): without it
// lockForcesAsk makes every patch ask, headless or not, and the patch half of the
// tests would prove nothing.
func newPolicyEnv(t *testing.T, headless bool) *policyEnv {
	t.Helper()
	repo := newGitRepo(t, map[string]string{"a.go": "package main\n"})
	ws, err := workspace.Detect(repo)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	cfg.Policy.PatchApproval = "edits"
	cfg.Policy.PatchAutoPaths = []string{"*.go"}
	cfg.Policy.Allow = []string{"make build"}
	cfg.Policy.Deny = []string{"git push *"}
	cfg.Policy.RequireApprovalForCommands = false
	cfg.Policy.AllowSessionScopedGrants = true

	e := &policyEnv{repo: repo}
	e.a = New(ws, cfg, telemetry.Disabled())
	t.Cleanup(e.a.Close)
	// A patch is checkpointed before it is applied (m8-d6), which needs an open
	// session file; a real run has one by the time a tool runs.
	if err := e.a.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}
	e.a.lockHeld.Store(true)
	if headless {
		e.fe = newStubFE()
		// Record a session grant first, so the test shows SetHeadless drops it.
		if err := e.a.policy().Grant(policy.OperationCommand, []string{"echo", "hello"}); err != nil {
			t.Fatalf("setup: Grant: %v", err)
		}
		if got := e.a.policy().Grants(); len(got) != 1 {
			t.Fatalf("setup: Grants() = %v, want the one grant", got)
		}
		if err := e.a.SetHeadless(e.fe); err != nil {
			t.Fatal(err)
		}
	} else {
		e.a.sendFn = func(msg any) {
			e.mu.Lock()
			e.msgs = append(e.msgs, msg)
			e.mu.Unlock()
		}
	}
	return e
}

// cards counts the ApprovalRequested events the collector received.
func (e *policyEnv) cards() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, m := range e.msgs {
		if _, ok := m.(event.ApprovalRequested); ok {
			n++
		}
	}
	return n
}

// runCommand calls the registered run_command tool the way the agent loop's
// executor does, through the registry, so the policy read is the live one
// (appCommandPolicy) and the approver is the app's adapter.
func (e *policyEnv) runCommand(argv ...string) tool.Result {
	raw, _ := json.Marshal(map[string]any{"argv": argv})
	return e.a.reg.Invoke(context.Background(), "run_command", raw)
}

// applyPatch calls the registered apply_patch tool.
func (e *policyEnv) applyPatch(diff string) tool.Result {
	raw, _ := json.Marshal(map[string]string{"diff": diff})
	return e.a.reg.Invoke(context.Background(), "apply_patch", raw)
}

// decided returns how many times the stub's Decide ran.
func (e *policyEnv) decided() int {
	e.fe.mu.Lock()
	defer e.fe.mu.Unlock()
	return len(e.fe.decided)
}

// patchDecision is the policy's answer for a patch to a.go.
func (e *policyEnv) patchDecision(t *testing.T) policy.Decision {
	t.Helper()
	desc, _, ok := e.a.describePatch(patchRequestFor("a.go").Changes)
	if !ok {
		t.Fatal("setup: describePatch failed")
	}
	d, _ := e.a.policy().ForPatch(desc)
	return d
}

// TestHeadlessIgnoresInteractiveAutoApproval (test 1): with auto-approval
// configured every way and a session grant recorded, SetHeadless leaves a command
// and a patch asking and no grants.
func TestHeadlessIgnoresInteractiveAutoApproval(t *testing.T) {
	e := newPolicyEnv(t, true)
	pol := e.a.policy()
	if d, _ := pol.ForCommand([]string{"ls"}); d != policy.DecisionAskUser {
		t.Errorf("ForCommand(ls) = %v, want ask", d)
	}
	if d, _ := pol.ForCommand([]string{"make", "build"}); d != policy.DecisionAskUser {
		t.Errorf("ForCommand(make build), an allow entry in the config, = %v, want ask", d)
	}
	if d, _ := pol.ForCommand([]string{"echo", "hello"}); d != policy.DecisionAskUser {
		t.Errorf("ForCommand(echo hello), the recorded grant, = %v, want ask", d)
	}
	if d := e.patchDecision(t); d != policy.DecisionAskUser {
		t.Errorf("ForPatch = %v, want ask", d)
	}
	if got := pol.Grants(); len(got) != 0 {
		t.Errorf("Grants() = %v, want none", got)
	}
}

// TestHeadlessRegisteredToolsAreDenied (test 2): driven through the registered
// tools, the production wiring. The command and the patch reach the stub's Decide
// exactly once each, which denies; run_command returns "command rejected" and
// apply_patch "patch rejected", and the file is unchanged on disk.
func TestHeadlessRegisteredToolsAreDenied(t *testing.T) {
	e := newPolicyEnv(t, true)

	res := e.runCommand("ls")
	if res.OK || res.Error == nil || res.Error.Kind != tool.KindPolicyDenied || !strings.Contains(res.Error.Message, "command rejected") {
		t.Fatalf("run_command ls = %+v, want a policy denial: command rejected", res)
	}
	if n := e.decided(); n != 1 {
		t.Fatalf("Decide ran %d times after the command, want 1", n)
	}

	res = e.applyPatch(modifyA)
	if res.OK || res.Error == nil || res.Error.Kind != tool.KindPolicyDenied || !strings.Contains(res.Error.Message, "patch rejected") {
		t.Fatalf("apply_patch = %+v, want a policy denial: patch rejected", res)
	}
	if n := e.decided(); n != 2 {
		t.Fatalf("Decide ran %d times after the patch, want 2", n)
	}
	got, err := os.ReadFile(filepath.Join(e.repo, "a.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "package main\n" {
		t.Errorf("a.go = %q, the denied patch changed the file", got)
	}
}

// TestHeadlessDenyEntryStillWins (test 3): a command that matches a deny entry is
// denied by the policy itself, and Decide is never asked.
func TestHeadlessDenyEntryStillWins(t *testing.T) {
	e := newPolicyEnv(t, true)
	if d, _ := e.a.policy().ForCommand([]string{"git", "push", "origin"}); d != policy.DecisionDeny {
		t.Fatalf("ForCommand(git push) = %v, want deny", d)
	}
	res := e.runCommand("git", "push", "origin")
	if res.OK || res.Error == nil || res.Error.Kind != tool.KindPolicyDenied || !strings.Contains(res.Error.Message, "denied by policy") {
		t.Errorf("run_command git push = %+v, want a denial by policy", res)
	}
	if n := e.decided(); n != 0 {
		t.Errorf("Decide ran %d times for a command the deny list refuses", n)
	}
}

// TestInteractiveControlAutoApproves (test 4, the control): the same config and
// the same two registered-tool calls with no SetHeadless. ls is allowlisted and
// runs, and the patch is auto-approved: the file changes and no card is sent. So
// the headless switch, not the config or a missing lock, made test 2 deny.
func TestInteractiveControlAutoApproves(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ls is not on a stock Windows PATH")
	}
	e := newPolicyEnv(t, false)
	if res := e.runCommand("ls"); !res.OK {
		t.Fatalf("run_command ls = %+v, want it to run", res)
	}
	// The config entry is effective interactively, so test 1's ask under headless
	// comes from the headless switch and not from a missing entry.
	if d, _ := e.a.policy().ForCommand([]string{"make", "build"}); d != policy.DecisionAllow {
		t.Errorf("ForCommand(make build) = %v, want allow", d)
	}
	if res := e.applyPatch(modifyA); !res.OK {
		t.Fatalf("apply_patch = %+v, want it auto-approved", res)
	}
	got, err := os.ReadFile(filepath.Join(e.repo, "a.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "// one") {
		t.Errorf("a.go = %q, the auto-approved patch was not applied", got)
	}
	if n := e.cards(); n != 0 {
		t.Errorf("%d approval cards were sent, want none", n)
	}
}

// TestHeadlessSurvivesAnAgentProfileSwitch (test 5): switching to the default
// preset leaves test 1's assertions true.
func TestHeadlessSurvivesAnAgentProfileSwitch(t *testing.T) {
	e := newPolicyEnv(t, true)
	p := &agent.Profile{Name: "plain", Policy: agent.PolicyDefault}
	e.a.mu.Lock()
	e.a.profile = p
	e.a.mu.Unlock()
	e.a.applyPolicyFor(p)

	pol := e.a.policy()
	if d, _ := pol.ForCommand([]string{"ls"}); d != policy.DecisionAskUser {
		t.Errorf("ForCommand(ls) after a profile switch = %v, want ask", d)
	}
	if d := e.patchDecision(t); d != policy.DecisionAskUser {
		t.Errorf("ForPatch after a profile switch = %v, want ask", d)
	}
	if got := pol.Grants(); len(got) != 0 {
		t.Errorf("Grants() after a profile switch = %v, want none", got)
	}
}
