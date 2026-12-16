package main

import (
	"strings"
	"testing"
)

// anyContains reports whether some notice holds every one of parts.
func anyContains(notices []string, parts ...string) bool {
	for _, n := range notices {
		ok := true
		for _, p := range parts {
			if !strings.Contains(n, p) {
				ok = false
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// TestStartupResolvesLimitsWithTrust: the tunable limits of a project file are
// resolved with the real trust state at start (amendment 117). Untrusted, the
// lowering value applies and the raising one is ignored with a notice naming the
// key; after `kirsch trust` the raising one applies and the notice is gone; an
// edit after trust makes it untrusted again, so the loosening value does not apply.
func TestStartupResolvesLimitsWithTrust(t *testing.T) {
	const body = "[agent]\nmax_tool_rounds = 100\n[tools]\nsearch_max_results = 20\n"
	e := newTrustEnv(t, body)

	_, notices, cfg := startup(t, e)
	if cfg.Agent.MaxToolRounds != 25 || cfg.Tools.SearchMaxResults != 20 {
		t.Errorf("untrusted: rounds %d (want 25), search %d (want 20)", cfg.Agent.MaxToolRounds, cfg.Tools.SearchMaxResults)
	}
	if !anyContains(notices, "agent.max_tool_rounds", "kirsch trust") {
		t.Errorf("untrusted: no notice naming agent.max_tool_rounds: %q", notices)
	}
	if anyContains(notices, "tools.search_max_results") {
		t.Errorf("untrusted: a notice for the lowering key: %q", notices)
	}

	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	_, notices, cfg = startup(t, e)
	if cfg.Agent.MaxToolRounds != 100 || cfg.Tools.SearchMaxResults != 20 || anyContains(notices, "agent.max_tool_rounds") {
		t.Errorf("trusted: rounds %d (want 100), search %d, notices %q", cfg.Agent.MaxToolRounds, cfg.Tools.SearchMaxResults, notices)
	}

	e.writeProject(t, body+"[compaction]\ntrigger_percent = 60\n")
	_, notices, cfg = startup(t, e)
	if cfg.Agent.MaxToolRounds != 25 || cfg.Compaction.TriggerPercent != 75 || !anyContains(notices, "compaction.trigger_percent") {
		t.Errorf("edited after trust: rounds %d, trigger %d, notices %q; want 25, 75 and a notice", cfg.Agent.MaxToolRounds, cfg.Compaction.TriggerPercent, notices)
	}
}
