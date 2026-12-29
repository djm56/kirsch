package app

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
)

// hookDenyEntries parses raw deny entries the way the host does for a hook's
// response, and fails the test on a refusal.
func hookDenyEntries(t *testing.T, raw ...string) []policy.DenyEntry {
	t.Helper()
	entries, refused := policy.ParseDeny(raw)
	if len(refused) != 0 {
		t.Fatalf("ParseDeny refused %v", refused)
	}
	return entries
}

// wantDenied fails the test unless the App's live policy denies argv.
func wantDenied(t *testing.T, a *App, label string, argv ...string) {
	t.Helper()
	if d, reason := a.policy().ForCommand(argv); d != policy.DecisionDeny {
		t.Errorf("%s: %v %v (%s), want deny", label, argv, d, reason)
	}
}

// carefulProfile is an agent profile whose preset builds the policy with no
// allowlist, the other branch of buildPolicy from the default.
func carefulProfile() *agent.Profile {
	return &agent.Profile{Name: "careful-test", Policy: agent.PolicyCareful}
}

// TestHookDenyRefusesCommand: entries from addHookDeny refuse commands on the
// live policy, together with the config's own deny entries, and a command no entry
// names is not denied.
func TestHookDenyRefusesCommand(t *testing.T) {
	a, _ := denyApp(t, func(p *config.PolicyConfig) { p.Deny = []string{"git push *"} })
	argv := []string{"curl", "https://example.invalid"}
	if d, _ := a.policy().ForCommand(argv); d == policy.DecisionDeny {
		t.Fatal("curl denied before the hook entry")
	}

	a.addHookDeny(hookDenyEntries(t, "curl *")...)

	wantDenied(t, a, "hook entry", argv...)
	wantDenied(t, a, "config entry", "git", "push", "origin")
	if d, _ := a.policy().ForCommand([]string{"ls"}); d == policy.DecisionDeny {
		t.Error("ls is denied: a hook entry reached too far")
	}
	a.addHookDeny() // no entries: nothing happens
}

// TestHookDenySurvivesPolicyRebuild: a hook deny entry and a config deny entry are
// both still on the live policy after the policy is rebuilt, by an agent switch in
// each branch of buildPolicy (allowlist on, then off, then on again) and by the
// SetHeadless rebuild under the strict flags. A rebuild that replaced the deny
// list with the config's entries alone fails it.
func TestHookDenySurvivesPolicyRebuild(t *testing.T) {
	a, _ := denyApp(t, func(p *config.PolicyConfig) { p.Deny = []string{"git push *"} })
	a.addHookDeny(hookDenyEntries(t, "curl *")...)
	check := func(label string) {
		t.Helper()
		wantDenied(t, a, label+": hook entry", "curl", "x")
		wantDenied(t, a, label+": config entry", "git", "push", "origin")
	}
	check("before any rebuild")

	before := a.policy()
	a.applyPolicyFor(carefulProfile()) // no allowlist branch
	if a.policy() == before {
		t.Fatal("the careful preset did not rebuild the policy; the test proves nothing")
	}
	if a.polFlags.UseAllowlist {
		t.Fatal("the careful preset kept the allowlist; this is not the other branch")
	}
	check("careful agent (no allowlist)")

	before = a.policy()
	a.applyPolicyFor(nil) // allowlist branch again
	if a.policy() == before || !a.polFlags.UseAllowlist {
		t.Fatal("switching back did not rebuild with the allowlist")
	}
	check("agent none (allowlist)")

	// An entry added after a rebuild lands on the new policy and survives the next.
	a.addHookDeny(hookDenyEntries(t, "wget *")...)
	wantDenied(t, a, "added after rebuild", "wget", "x")
	a.applyPolicyFor(carefulProfile())
	wantDenied(t, a, "added after rebuild, then rebuilt", "wget", "x")
	a.applyPolicyFor(nil)

	before = a.policy()
	if err := a.SetHeadless(newStubFE()); err != nil {
		t.Fatal(err)
	}
	if a.policy() == before {
		t.Fatal("SetHeadless did not rebuild the policy; the test proves nothing")
	}
	if a.polFlags.UseAllowlist || a.polFlags.AllowSessionGrants {
		t.Fatalf("headless flags = %+v, want the strict set", a.polFlags)
	}
	check("SetHeadless (strict flags)")
	wantDenied(t, a, "SetHeadless, entry added after a rebuild", "wget", "x")
}

// TestHookDenyRacesAgentSwitch (run with -race): agent switches, which swap the
// policy under polMu, run in a loop while session_start deny entries are added.
// Afterwards every entry refuses its command on the live policy, so none landed
// only on a discarded policy, and no race is reported.
//
// What it forces (W4 of the m85-d5 review): the switcher and the adder start
// together behind one start channel, and after every add the adder waits until a
// swap that began after the add returned has finished, so there is a swap between
// any two adds and the test asserts the switcher ran at least once per entry. The
// swap count is read after the add returns, and two more counts are waited for: the
// first can belong to a swap that was already in flight and took polMu before the
// add did, and the second can only belong to a swap that began after the first
// finished, so after the add. The switcher is free-running between those waits, so
// a swap can also land while an add is in progress; whether it does is the
// scheduler's, and that part is what -race watches.
func TestHookDenyRacesAgentSwitch(t *testing.T) {
	a, _ := denyApp(t, func(p *config.PolicyConfig) { p.Deny = []string{"git push *"} })
	const entries = 40
	parsed := make([][]policy.DenyEntry, entries)
	for i := range parsed {
		parsed[i] = hookDenyEntries(t, fmt.Sprintf("hookcmd%d *", i))
	}

	start := make(chan struct{})
	stop := make(chan struct{})
	var swaps atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		profile := carefulProfile()
		<-start
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			// Alternating the profile changes the flags every time, so every call
			// really swaps the policy.
			if i%2 == 0 {
				a.applyPolicyFor(profile)
			} else {
				a.applyPolicyFor(nil)
			}
			a.policy().ForCommand([]string{"ls"}) // a reader at the same time
			swaps.Add(1)
		}
	}()
	close(start)
	for _, e := range parsed {
		a.addHookDeny(e...)
		// Read after the add has returned (W4 of the m85-d5 review), so what is
		// counted from here on is a swap after this add, before the next: the entry
		// must survive it. Two counts, not one: see the docblock.
		seen := swaps.Load()
		deadline := time.Now().Add(10 * time.Second)
		for swaps.Load() < seen+2 {
			if time.Now().After(deadline) {
				close(stop)
				wg.Wait()
				t.Fatal("the switcher made no swap between two adds")
			}
			runtime.Gosched()
		}
	}
	close(stop)
	wg.Wait()
	if got := swaps.Load(); got < entries {
		t.Errorf("the switcher swapped %d times for %d adds, want a swap after every add", got, entries)
	}

	for i := 0; i < entries; i++ {
		wantDenied(t, a, "after the race", fmt.Sprintf("hookcmd%d", i), "x")
	}
	wantDenied(t, a, "config entry after the race", "git", "push", "origin")
	a.polMu.RLock()
	n := len(a.hookDeny)
	a.polMu.RUnlock()
	if n != entries {
		t.Errorf("hookDeny holds %d entries, want %d", n, entries)
	}
}
