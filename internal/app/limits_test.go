package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
)

// summaryText flattens a provider request's messages to one string.
func summaryText(r provider.Request) string {
	var b strings.Builder
	for _, m := range r.Messages {
		for _, blk := range m.Content {
			b.WriteString(blk.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// TestCompactionTriggerPercentFollowsConfig seeds a history 1000 tokens under the
// default trigger (75% of the budget). Under the default it does not compact;
// with compaction.trigger_percent 50 the same history does.
func TestCompactionTriggerPercentFollowsConfig(t *testing.T) {
	t.Run("default 75 does not compact", func(t *testing.T) {
		r := newRoleEnv(t, "", map[string]*seqProvider{
			"main": {steps: []*scriptProvider{answerStep("done", hookUsage2)}}, "cmp": idleProvider(), "alt": idleProvider(),
		})
		r.seed(8, compactionThreshold-1000)
		msgs := r.submit()
		if findMsgType[tui.CompactingMsg](msgs) {
			t.Fatalf("compacted under the default trigger; messages %#v", msgs)
		}
	})
	t.Run("50 compacts", func(t *testing.T) {
		r := newRoleEnv(t, "", map[string]*seqProvider{"main": summaryThenTurn(), "cmp": idleProvider(), "alt": idleProvider()})
		r.a.cfg.Compaction.TriggerPercent = 50
		r.a.cfg.Compaction.KeepRecentTurns = 4
		r.a.cfg.Compaction.MinTurns = 6
		r.seed(8, compactionThreshold-1000)
		msgs := r.submit()
		if !findMsgType[tui.CompactingMsg](msgs) {
			t.Fatalf("did not compact with trigger_percent 50; messages %#v", msgs)
		}
		if n := len(summaryRequests(r.provs["main"])); n != 1 {
			t.Fatalf("summary requests = %d, want 1", n)
		}
	})
}

// TestCompactionTurnCountsFollowConfig seeds 8 turns over the trigger. With the
// default counts (keep 4, min 6) the summary covers turns u01-u03. With
// keep_recent_turns 2 it covers u01-u05. With min_turns 9 an 8-turn history is
// not compacted at all.
func TestCompactionTurnCountsFollowConfig(t *testing.T) {
	run := func(t *testing.T, keep, min int, steps *seqProvider) (*roleEnv, []any) {
		t.Helper()
		r := newRoleEnv(t, "", map[string]*seqProvider{"main": steps, "cmp": idleProvider(), "alt": idleProvider()})
		if keep != 0 {
			r.a.cfg.Compaction = config.CompactionConfig{TriggerPercent: 75, KeepRecentTurns: keep, MinTurns: min}
		}
		r.seed(8, compactionThreshold+2500)
		return r, r.submit()
	}

	t.Run("default", func(t *testing.T) {
		r, _ := run(t, 0, 0, summaryThenTurn())
		sum := summaryRequests(r.provs["main"])
		if len(sum) != 1 {
			t.Fatalf("summary requests = %d, want 1", len(sum))
		}
		if txt := summaryText(sum[0]); !strings.Contains(txt, "u03-") || strings.Contains(txt, "u04-") {
			t.Fatalf("default summary should cover u01-u03 only:\n%.300s", txt)
		}
	})
	t.Run("keep_recent_turns 2", func(t *testing.T) {
		r, _ := run(t, 2, 6, summaryThenTurn())
		sum := summaryRequests(r.provs["main"])
		if len(sum) != 1 {
			t.Fatalf("summary requests = %d, want 1", len(sum))
		}
		if txt := summaryText(sum[0]); !strings.Contains(txt, "u05-") || strings.Contains(txt, "u06-") {
			t.Fatalf("summary should cover u01-u05 only:\n%.300s", txt)
		}
	})
	t.Run("min_turns 9 does not compact 8 turns", func(t *testing.T) {
		r, msgs := run(t, 2, 9, &seqProvider{steps: []*scriptProvider{answerStep("done", hookUsage2)}})
		if findMsgType[tui.CompactingMsg](msgs) || len(summaryRequests(r.provs["main"])) != 0 {
			t.Fatalf("compacted an 8-turn history with min_turns 9; messages %#v", msgs)
		}
		if !findMsgType[tui.TurnCompleteMsg](msgs) {
			t.Fatalf("the turn did not complete without compaction; messages %#v", msgs)
		}
	})
}

// TestAppWiresTheLimitsIntoItsConsumers builds an App from a config with
// non-default values and checks what New hands out: the tool schemas quote the
// configured numbers, and the agent gets the three agent.* values.
func TestAppWiresTheLimitsIntoItsConsumers(t *testing.T) {
	cfg := config.Defaults()
	cfg.Tools.MaxCommandTimeoutSeconds = 120
	cfg.Policy.DefaultCommandTimeoutSeconds = 60
	cfg.Tools.SearchMaxResults = 25
	cfg.Agent = config.AgentConfig{MaxToolRounds: 7, UnknownToolRetries: 0, LoopThreshold: 5}
	a := testAppWithConfig(t, cfg, newCollector(-1))
	t.Cleanup(a.Close)

	rc, ok := a.Registry().Get("run_command")
	if !ok || !strings.Contains(string(rc.Schema()), "Maximum 120.") {
		t.Errorf("run_command schema does not state the configured ceiling 120")
	}
	sc, ok := a.Registry().Get("search_code")
	if !ok || !strings.Contains(string(sc.Schema()), "Defaults to 25; a larger value is capped at 25.") {
		t.Errorf("search_code schema does not state the configured limit 25")
	}
	tl := a.turnLimits()
	if tl.MaxToolRounds != 7 || tl.UnknownToolRetries != 0 || tl.LoopThreshold != 5 {
		t.Errorf("turnLimits = %+v, want 7, 0, 5", *tl)
	}
}

// TestSubmitPassesAgentLimitsToTheAgent drives a real Submit with
// agent.max_tool_rounds 2 against a model that asks for a tool on every round. The
// turn must stop after two model requests with the max-turns error; if Submit did
// not hand its limits to the agent, the default of 25 would let the script run on.
func TestSubmitPassesAgentLimitsToTheAgent(t *testing.T) {
	toolStep := func(id string) *scriptProvider {
		call := &provider.ToolCall{ID: id, Name: "read_file", Input: json.RawMessage(`{"path":"missing-` + id + `.txt"}`)}
		return &scriptProvider{events: []provider.StreamEvent{
			{Type: provider.EventToolCallStart, ToolCall: call},
			{Type: provider.EventToolCallEnd, ToolCall: call},
			{Type: provider.EventMessageDone, StopReason: provider.StopToolUse},
		}}
	}
	var steps []*scriptProvider
	for _, id := range []string{"c1", "c2", "c3", "c4", "c5"} {
		steps = append(steps, toolStep(id))
	}
	prov := &seqProvider{steps: steps}

	e := newCompactionEnvOn(t, "", 8192)
	e.a.cfg.Agent = config.AgentConfig{MaxToolRounds: 2, UnknownToolRetries: 2, LoopThreshold: 99}
	e.a.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return prov, nil
	}
	msgs := e.submit()

	te := findMsg[tui.TurnErrorMsg](msgs)
	if te == nil || te.Kind != "max_turns_exceeded" {
		t.Fatalf("want a max_turns_exceeded turn error; messages %#v", msgs)
	}
	if got := prov.calls(); got != 2 {
		t.Fatalf("model got %d requests, want 2 (agent.max_tool_rounds)", got)
	}
}

// TestLimitsOfAHandBuiltConfigAreTheDefaults pins that a Config whose sections are
// all zero (as many tests build) reads as the built-in limits.
func TestLimitsOfAHandBuiltConfigAreTheDefaults(t *testing.T) {
	a := &App{}
	if got, want := a.limits(), config.Defaults().Limits(); got != want {
		t.Fatalf("limits of a zero Config = %+v, want %+v", got, want)
	}
	tl := a.turnLimits()
	if tl.MaxToolRounds != 25 || tl.UnknownToolRetries != 2 || tl.LoopThreshold != 3 {
		t.Fatalf("turnLimits of a zero Config = %+v", *tl)
	}
}

// tinyRequest is a one-message request for the provider tests.
func tinyRequest() provider.Request {
	msg := provider.Message{
		Role:    provider.RoleUser,
		Content: []provider.Block{{Kind: provider.BlockText, Text: "hi"}},
	}
	return provider.Request{Model: "m", MaxTokens: 8, Messages: []provider.Message{msg}}
}

// providerFor builds the App's real provider client against srv with the given
// two provider limits.
func providerFor(t *testing.T, srv *httptest.Server, attempts, timeoutSeconds int) provider.Provider {
	t.Helper()
	cfg := config.Defaults()
	cfg.Provider.RetryAttempts = attempts
	cfg.Provider.RequestTimeoutSeconds = timeoutSeconds
	a := testAppWithConfig(t, cfg, newCollector(-1))
	t.Cleanup(a.Close)
	ep := config.EndpointConfig{BaseURL: srv.URL + "/v1", Auth: "x-api-key", APIKeyEnv: "K", Model: "m"}
	p, err := a.defaultProviderBuilder("anthropic", ep, "sk-test", "1.0.0", "sess", telemetry.Disabled())
	if err != nil {
		t.Fatalf("defaultProviderBuilder: %v", err)
	}
	return p
}

// TestProviderRequestTimeoutSecondsReachesTheClient points the real client at a
// server that never answers, with provider.request_timeout_seconds 1: the request
// fails after about a second with the stall text, where the default (600 s)
// would still be waiting.
func TestProviderRequestTimeoutSecondsReachesTheClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// The body is read first: the server notices a closed connection, and so
		// cancels r.Context(), only once the request body has been consumed.
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	p := providerFor(t, srv, 1, 1)

	start := time.Now()
	err := p.Stream(context.Background(), tinyRequest(), func(provider.StreamEvent) {})
	if err == nil || !strings.Contains(err.Error(), "no data from the provider for 1 s") {
		t.Fatalf("err = %v, want the stall text for 1 s", err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("took %v", d)
	}
}

// TestProviderRetryAttemptsReachesTheClient points the real client at a server
// that always answers 503, with provider.retry_attempts 2: the server sees two
// requests, not the default three.
func TestProviderRetryAttemptsReachesTheClient(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	p := providerFor(t, srv, 2, 600)

	_ = p.Stream(context.Background(), tinyRequest(), func(provider.StreamEvent) {})
	if got := n.Load(); got != 2 {
		t.Fatalf("server saw %d requests, want 2", got)
	}
}
