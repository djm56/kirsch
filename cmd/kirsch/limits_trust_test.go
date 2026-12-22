package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/config"
)

// TestStartupShowsLimitWarningsFromLoad: a limit value Load did not take, because
// it is out of range or not a whole number, in the global or the project file, is
// shown as a transcript notice at start, not only logged (operator decision
// 2026-12-16, amendment 117). The value in force is the lower layer's.
func TestStartupShowsLimitWarningsFromLoad(t *testing.T) {
	e := newTrustEnv(t, "[agent]\nmax_tool_rounds = 500\n[tools]\nsearch_max_results = \"many\"\n")
	global := filepath.Join(e.cfgHome, "kirsch", "config.toml")
	body := fmt.Sprintf("[session]\nstorage_dir = %q\n[agent]\nloop_threshold = 99\n", filepath.Join(e.dataRoot, "sessions"))
	if err := os.WriteFile(global, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	_, notices, cfg := startup(t, e)
	for _, key := range []string{"agent.max_tool_rounds", "tools.search_max_results", "agent.loop_threshold"} {
		if !anyContains(notices, key) {
			t.Errorf("no start-up notice naming %s: %q", key, notices)
		}
	}
	if !anyContains(notices, "agent.max_tool_rounds", "500", "1-200") {
		t.Errorf("the range notice for agent.max_tool_rounds does not give the value and range: %q", notices)
	}
	if !anyContains(notices, "tools.search_max_results", "whole number") {
		t.Errorf("the wrong-type notice does not say whole number: %q", notices)
	}
	if cfg.Agent.MaxToolRounds != 25 || cfg.Agent.LoopThreshold != 3 || cfg.Tools.SearchMaxResults != 50 {
		t.Errorf("values in force: rounds %d, loop %d, search %d; want the defaults 25, 3, 50",
			cfg.Agent.MaxToolRounds, cfg.Agent.LoopThreshold, cfg.Tools.SearchMaxResults)
	}
}

// TestLimitIgnoredNoticesTakeOnlyLimitWarnings: of the warnings Load returns, only
// those of kind WarnLimitIgnored become notices here; the project-file-ignored
// kind and an unknown-key warning keep their own routes.
func TestLimitIgnoredNoticesTakeOnlyLimitWarnings(t *testing.T) {
	warnings := []config.Warning{
		{Key: "a.b", Kind: config.WarnProjectFileIgnored, Msg: "ignored whole"},
		{Key: "agent.max_tool_rounds", Kind: config.WarnLimitIgnored, Msg: "agent.max_tool_rounds = 500 is outside the range 1-200"},
		{Key: "nope", Msg: "unknown key"},
	}
	got := limitIgnoredNotices(warnings)
	if len(got) != 1 || !strings.Contains(got[0], "agent.max_tool_rounds") {
		t.Fatalf("notices = %q, want exactly the limit warning", got)
	}
}

// TestStartupShowsIgnoredChatEndpointKeys: thinking and prompt_caching on an
// openai-chat endpoint have no effect, and the start-up notices say so for each
// key, naming the endpoint.
func TestStartupShowsIgnoredChatEndpointKeys(t *testing.T) {
	e := newTrustEnv(t, "")
	global := filepath.Join(e.cfgHome, "kirsch", "config.toml")
	body := fmt.Sprintf("[session]\nstorage_dir = %q\n", filepath.Join(e.dataRoot, "sessions")) + `
[provider.chat]
api = "openai-chat"
base_url = "https://chat.example/v1"
auth = "bearer"
api_key_env = "CHAT_KEY"
model = "chat-model"
thinking = "high"
prompt_caching = true
`
	if err := os.WriteFile(global, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	_, notices, _ := startup(t, e)
	if !anyContains(notices, `"chat"`, "thinking", "no effect") {
		t.Errorf("no start-up notice for thinking on the chat endpoint: %q", notices)
	}
	if !anyContains(notices, `"chat"`, "prompt_caching", "no effect") {
		t.Errorf("no start-up notice for prompt_caching on the chat endpoint: %q", notices)
	}
}

// TestStartupGivesAppTheResolvedLimits: ResolveLimits runs before app.New copies
// the config, so the App's tools see the resolved value. A project file lowers
// tools.max_command_timeout_seconds, which applies untrusted; the run_command
// schema the App registered says so.
func TestStartupGivesAppTheResolvedLimits(t *testing.T) {
	e := newTrustEnv(t, "[tools]\nmax_command_timeout_seconds = 120\n")
	a, notices, cfg := startup(t, e)
	if cfg.Tools.MaxCommandTimeoutSeconds != 120 {
		t.Fatalf("cfg holds %d, want 120; notices %q", cfg.Tools.MaxCommandTimeoutSeconds, notices)
	}
	rc, ok := a.Registry().Get("run_command")
	if !ok || !strings.Contains(string(rc.Schema()), "Maximum 120.") {
		t.Fatalf("the App's run_command schema does not carry the resolved 120")
	}
}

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
