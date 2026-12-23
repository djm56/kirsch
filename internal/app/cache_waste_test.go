package app

// Tests for m7-d8: the cache waste figure on /status.
//
// Cache waste is the cache_write tokens of a turn call after the session's
// first, priced at write rate minus read rate (claude-sonnet-5-5: 2.5 - 0.1 =
// 2.4 USD per million tokens, written out below rather than taken from
// cacheWasteCost). A compaction summary's call is never waste and is never the
// session's first call.
//
// Entry points:
//   - the Submit tests drive App.Submit with a provider.Fake behind
//     a.providerBuilder, and read App.StatusInfo, what the /status command reads;
//   - the compaction test also calls App.ManualCompact;
//   - the resume tests call App.ResumeLastSession over a log written with
//     session.Store, and the pricing tests call recordUsageCall directly, where
//     they say so.

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tui"
)

// wasteUSD is the price of tokens of re-written cache on claude-sonnet-5-5:
// (2.5 write - 0.1 read) USD per million tokens.
func wasteUSD(tokens int64) float64 { return float64(tokens) * (2.5 - 0.1) / 1e6 }

// cacheWasteEnv builds the compaction env on the anthropic endpoint (its model
// has per-token pricing) with a small seeded history, so no turn compacts.
func cacheWasteEnv(t *testing.T, script ...provider.Turn) *compactionEnv {
	t.Helper()
	e := newCompactionEnvOn(t, "anthropic", 8192, script...)
	e.seed(6, 15000)
	return e
}

// ask submits one user message and waits for the turn to finish.
func (e *compactionEnv) ask(text string) {
	e.t.Helper()
	e.a.Submit(text, getenvKey)
	waitTurnsIdle(e.t, e.a)
}

// cacheWaste returns the cache-waste part of /status.
func (e *compactionEnv) cacheWaste() string {
	e.t.Helper()
	return e.a.StatusInfo(getenvKey).CacheWaste
}

// TestCacheWasteThreeTurnsThenUnchangedFourth: the first turn writes the cache
// and is not waste; the second and third rewrite it and are; a fourth turn that
// only reads leaves the figure where it was.
func TestCacheWasteThreeTurnsThenUnchangedFourth(t *testing.T) {
	e := cacheWasteEnv(t,
		provider.Turn{Text: "one", Usage: provider.Usage{InputTokens: 100, CacheWriteTokens: 1_000_000}},
		provider.Turn{Text: "two", Usage: provider.Usage{InputTokens: 100, CacheReadTokens: 1_000_000, CacheWriteTokens: 500_000}},
		provider.Turn{Text: "three", Usage: provider.Usage{InputTokens: 100, CacheReadTokens: 1_500_000, CacheWriteTokens: 250_000}},
		provider.Turn{Text: "four", Usage: provider.Usage{InputTokens: 100, CacheReadTokens: 1_750_000}},
	)

	e.ask("one")
	if got, want := e.cacheWaste(), "$0.00 (0 calls)"; got != want {
		t.Errorf("after the first turn cache waste = %q, want %q (the first write is not waste)", got, want)
	}
	e.ask("two")
	if got, want := e.cacheWaste(), "$1.20 (1 call)"; got != want {
		t.Errorf("after the second turn cache waste = %q, want %q", got, want)
	}
	e.ask("three")
	three := e.cacheWaste()
	if want := "$1.80 (2 calls)"; three != want {
		t.Errorf("after the third turn cache waste = %q, want %q", three, want)
	}
	if got := wasteUSD(750_000); got < 1.79999 || got > 1.80001 {
		t.Fatalf("control: wasteUSD(750000) = %v, want 1.80", got)
	}
	e.ask("four")
	if got := e.cacheWaste(); got != three {
		t.Errorf("an unchanged fourth turn moved cache waste from %q to %q", three, got)
	}
}

// TestCacheWasteCountsEachCallOfAToolLoop: n counts model calls, not user turns.
// The first user turn makes two calls (a tool call, then the answer) and the
// second makes three; every call after the session's first that writes cache is
// one waste call.
func TestCacheWasteCountsEachCallOfAToolLoop(t *testing.T) {
	// nosuchtool is not in the registry, so the loop answers it with an error
	// result and goes on to the next call, with no approval and no side effect.
	call := []provider.ToolCall{{ID: "c1", Name: "nosuchtool", Input: []byte(`{}`)}}
	e := cacheWasteEnv(t,
		provider.Turn{ToolCalls: call, Usage: provider.Usage{CacheWriteTokens: 1_000_000}},                           // session's first call
		provider.Turn{Text: "a", Usage: provider.Usage{CacheReadTokens: 1_000_000, CacheWriteTokens: 500_000}},       // waste
		provider.Turn{ToolCalls: call, Usage: provider.Usage{CacheReadTokens: 1_500_000, CacheWriteTokens: 100_000}}, // waste
		provider.Turn{ToolCalls: call, Usage: provider.Usage{CacheReadTokens: 1_600_000}},                            // read only
		provider.Turn{Text: "b", Usage: provider.Usage{CacheReadTokens: 1_600_000, CacheWriteTokens: 200_000}},       // waste
	)

	e.ask("first")
	if got, want := e.cacheWaste(), "$1.20 (1 call)"; got != want {
		t.Errorf("after a two-call turn cache waste = %q, want %q", got, want)
	}
	e.ask("second")
	if got, want := e.cacheWaste(), "$1.92 (3 calls)"; got != want {
		t.Errorf("after a three-call turn cache waste = %q, want %q (n counts calls)", got, want)
	}
	if n := len(e.fake.Requests()); n != 5 {
		t.Errorf("provider requests = %d, want 5", n)
	}
}

// TestCacheWasteIgnoresCompactionSummaryCalls: a manual compaction between turns
// writes cache with its own system prompt. That write is in the token totals and
// marked in the log, and is not waste and not a turn call.
func TestCacheWasteIgnoresCompactionSummaryCalls(t *testing.T) {
	e := cacheWasteEnv(t,
		provider.Turn{Text: "one", Usage: provider.Usage{CacheWriteTokens: 1_000_000}},
		provider.Turn{Text: compactionSummary, Usage: provider.Usage{CacheWriteTokens: 700_000}},
		provider.Turn{Text: "two", Usage: provider.Usage{CacheReadTokens: 1_000_000}},
		provider.Turn{Text: "three", Usage: provider.Usage{CacheReadTokens: 1_000_000, CacheWriteTokens: 100_000}},
	)

	e.ask("one")
	if msg := e.a.ManualCompact(getenvKey); msg.Outcome != tui.ManualCompactApplied {
		t.Fatalf("ManualCompact outcome = %#v, want applied", msg)
	}
	e.ask("two")
	if got, want := e.cacheWaste(), "$0.00 (0 calls)"; got != want {
		t.Errorf("after a compaction that wrote cache, cache waste = %q, want %q", got, want)
	}
	e.ask("three")
	if got, want := e.cacheWaste(), "$0.24 (1 call)"; got != want {
		t.Errorf("after one real rewrite, cache waste = %q, want %q", got, want)
	}

	e.a.storeMu.Lock()
	write := e.a.sessionTokensWrite
	e.a.storeMu.Unlock()
	if write != 1_800_000 {
		t.Errorf("session cache write tokens = %d, want 1800000 (the summary's write stays in the totals)", write)
	}
	if err := e.a.store.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	data, err := os.ReadFile(e.logPath())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), `"compaction":true`); n != 1 {
		t.Errorf("usage events marked compaction in the log = %d, want 1", n)
	}
}

// TestCacheWasteSummaryBeforeFirstTurnIsNotTheFirstCall: an automatic compaction
// runs its summary call before the turn's first model call. The summary is not
// the session's first call, so the turn's own first write is still not waste.
func TestCacheWasteSummaryBeforeFirstTurnIsNotTheFirstCall(t *testing.T) {
	e := newCompactionEnvOn(t, "anthropic", 8192,
		provider.Turn{Text: compactionSummary, Usage: provider.Usage{CacheWriteTokens: 700_000}},
		provider.Turn{Text: "done", Usage: provider.Usage{CacheWriteTokens: 1_000_000}},
	)
	e.seed(8, compactionThreshold+2500)
	e.ask(compactionUserText)
	if n := len(e.fake.Requests()); n != 2 {
		t.Fatalf("provider requests = %d, want 2 (summary, turn)", n)
	}
	if got, want := e.cacheWaste(), "$0.00 (0 calls)"; got != want {
		t.Errorf("cache waste = %q, want %q (the first turn call's write is not waste)", got, want)
	}
}

// TestCacheWasteStatusLineWording covers the wording through recordUsageCall:
// dollars for a per-token model, tokens for a flat or unknown one, the part
// omitted when the session has no cache tokens at all.
func TestCacheWasteStatusLineWording(t *testing.T) {
	first := agent.Usage{CacheWriteTokens: 1000}
	later := agent.Usage{CacheReadTokens: 1000, CacheWriteTokens: 400}

	t.Run("flat rate shows tokens", func(t *testing.T) {
		a, info := statusInfoApp(t)
		a.SetCatalog(flatTestCatalog(t, "flat-test-model"))
		ep := a.cfg.Provider.Endpoints[a.cfg.Provider.Default]
		ep.Model = "flat-test-model"
		a.cfg.Provider.Endpoints[a.cfg.Provider.Default] = ep
		a.recordUsageCall(first, "flat-test-model", false)
		a.recordUsageCall(later, "flat-test-model", false)
		if got, want := info().CacheWaste, "400 tokens (1 call)"; got != want {
			t.Errorf("cache waste = %q, want %q", got, want)
		}
	})
	t.Run("unknown pricing shows tokens", func(t *testing.T) {
		a, info := statusInfoApp(t)
		ep := a.cfg.Provider.Endpoints[a.cfg.Provider.Default]
		ep.Model = "no-such-model"
		a.cfg.Provider.Endpoints[a.cfg.Provider.Default] = ep
		a.recordUsageCall(first, "no-such-model", false)
		a.recordUsageCall(later, "no-such-model", false)
		a.recordUsageCall(later, "no-such-model", false)
		if got, want := info().CacheWaste, "800 tokens (2 calls)"; got != want {
			t.Errorf("cache waste = %q, want %q", got, want)
		}
	})
	t.Run("no cache tokens omits the part", func(t *testing.T) {
		a, info := statusInfoApp(t)
		if got := info().CacheWaste; got != "" {
			t.Errorf("before any call cache waste = %q, want it omitted", got)
		}
		// An endpoint with no cache (openai-chat, prompt_caching off) reports 0
		// for both cache fields.
		a.recordUsageCall(agent.Usage{InputTokens: 500, OutputTokens: 50}, sonnetID, false)
		a.recordUsageCall(agent.Usage{InputTokens: 500, OutputTokens: 50}, sonnetID, false)
		if got := info().CacheWaste; got != "" {
			t.Errorf("after calls with no cache tokens cache waste = %q, want it omitted", got)
		}
	})
}

// perTokenCatalog returns a catalog holding one per-token row named id with the
// given cache read and write prices (USD per million tokens).
func perTokenCatalog(t *testing.T, id string, read, write string) *model.Catalog {
	t.Helper()
	return userCatalog(t, "[[model]]\nid = \""+id+"\"\ncontext_window = 128000\nmax_output = 4096\n"+
		"pricing = \"per_token\"\ninput_per_mtok = 1\noutput_per_mtok = 2\n"+
		"cache_read_per_mtok = "+read+"\ncache_write_per_mtok = "+write+"\n")
}

// TestCacheWasteCostIsFlooredAtZero: a model whose cache write price is below, or
// equal to, its read price adds $0.00 for a rewrite, never a negative figure,
// while the tokens and n still count it. The same figure comes back from the log
// on resume.
func TestCacheWasteCostIsFlooredAtZero(t *testing.T) {
	first := agent.Usage{CacheWriteTokens: 1_000_000}
	rewrite := agent.Usage{CacheReadTokens: 1_000_000, CacheWriteTokens: 500_000}

	cases := []struct {
		name        string
		read, write string
		wantCost    float64
		wantStatus  string
	}{
		{"write below read", "0.5", "0", 0, "$0.00 (2 calls)"},
		{"write equal to read", "0.5", "0.5", 0, "$0.00 (2 calls)"},
		// Control: 1000000 tokens at (2.5 - 0.5) USD per million.
		{"write above read, control", "0.5", "2.5", 2.0, "$2.00 (2 calls)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info := model.ModelInfo{Pricing: model.PricingPerToken}
			info.CacheReadPerMTok, _ = strconv.ParseFloat(tc.read, 64)
			info.CacheWritePerMTok, _ = strconv.ParseFloat(tc.write, 64)
			if got := cacheWasteCost(info, 1_000_000); got != tc.wantCost {
				t.Errorf("cacheWasteCost = %v, want %v", got, tc.wantCost)
			}

			// Live: each call is floored when it is added.
			a, status := statusInfoApp(t)
			a.SetCatalog(perTokenCatalog(t, "floor-test-model", tc.read, tc.write))
			ep := a.cfg.Provider.Endpoints[a.cfg.Provider.Default]
			ep.Model = "floor-test-model"
			a.cfg.Provider.Endpoints[a.cfg.Provider.Default] = ep
			a.recordUsageCall(first, "floor-test-model", false)
			a.recordUsageCall(rewrite, "floor-test-model", false)
			a.recordUsageCall(rewrite, "floor-test-model", false)
			if got := status().CacheWaste; got != tc.wantStatus {
				t.Errorf("live cache waste = %q, want %q", got, tc.wantStatus)
			}
			a.storeMu.Lock()
			tokens, usd := a.sessionWasteTokens, a.sessionWasteUSD
			a.storeMu.Unlock()
			if tokens != 1_000_000 {
				t.Errorf("waste tokens = %d, want 1000000 (the floor changes the cost, not the count)", tokens)
			}
			if usd < 0 {
				t.Errorf("waste USD = %v, want it never below zero", usd)
			}
		})
	}
}

// TestCacheWasteResumeFloorsAtZero: on resume the summed waste tokens are priced
// once, and a model whose write price is below its read price gives $0.00 there
// too.
func TestCacheWasteResumeFloorsAtZero(t *testing.T) {
	a, _ := resumeApp(t, t.TempDir())
	a.SetCatalog(perTokenCatalog(t, sonnetID, "0.5", "0"))
	writeWasteLog(t, a, wasteCalls)
	if err := a.ResumeLastSession(); err != nil {
		t.Fatalf("ResumeLastSession: %v", err)
	}
	if got, want := a.StatusInfo(getenvKey).CacheWaste, "$0.00 (2 calls)"; got != want {
		t.Errorf("resumed cache waste = %q, want %q", got, want)
	}
}

// wasteCall is one usage event of a fixture log: a turn call, or a compaction
// summary's.
type wasteCall struct {
	u          agent.Usage
	compaction bool
}

// wasteCalls is a session history with two compaction calls and two rewrites:
// 500000 + 250000 tokens, which is $1.80 over 2 calls.
var wasteCalls = []wasteCall{
	{agent.Usage{CacheWriteTokens: 700_000}, true},
	{agent.Usage{CacheWriteTokens: 1_000_000}, false},
	{agent.Usage{CacheReadTokens: 1_000_000, CacheWriteTokens: 500_000}, false},
	{agent.Usage{CacheWriteTokens: 300_000}, true},
	{agent.Usage{CacheReadTokens: 1_500_000}, false},
	{agent.Usage{CacheReadTokens: 1_500_000, CacheWriteTokens: 250_000}, false},
}

// writeWasteLog creates a session for a's workspace and records calls in it.
// A call that is not a compaction summary goes through RecordUsage, which writes
// the event exactly as a log from before the compaction mark existed has it.
func writeWasteLog(t *testing.T, a *App, calls []wasteCall) {
	t.Helper()
	root, err := a.stateRoot()
	if err != nil {
		t.Fatal(err)
	}
	layout, err := session.NewLayout(root, a.ws.CanonicalRoot)
	if err != nil {
		t.Fatal(err)
	}
	path, _, err := layout.CreateSession(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	s, err := session.New(path, session.WithCadence(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s.Record(agent.RecordAppend, userTextMessage("hello"))
	for _, c := range calls {
		if c.compaction {
			s.RecordCompactionUsage(c.u)
		} else {
			s.RecordUsage(c.u)
		}
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestCacheWasteResumeRebuildsTheLiveFigure: the same calls give the same
// /status figure when they were recorded live and when they are read back from
// the log on resume, and the resumed session carries on counting from there.
func TestCacheWasteResumeRebuildsTheLiveFigure(t *testing.T) {
	live, _ := resumeApp(t, t.TempDir())
	for _, c := range wasteCalls {
		live.recordUsageCall(c.u, sonnetID, c.compaction)
	}
	want := live.StatusInfo(getenvKey).CacheWaste
	if want != "$1.80 (2 calls)" {
		t.Fatalf("control: live cache waste = %q, want %q", want, "$1.80 (2 calls)")
	}

	a, _ := resumeApp(t, t.TempDir())
	writeWasteLog(t, a, wasteCalls)
	if err := a.ResumeLastSession(); err != nil {
		t.Fatalf("ResumeLastSession: %v", err)
	}
	if got := a.StatusInfo(getenvKey).CacheWaste; got != want {
		t.Errorf("resumed cache waste = %q, want the live %q", got, want)
	}

	// The next call is not taken for the session's first: it counts.
	a.recordUsageCall(agent.Usage{CacheReadTokens: 1_750_000, CacheWriteTokens: 100_000}, sonnetID, false)
	if got, want := a.StatusInfo(getenvKey).CacheWaste, "$2.04 (3 calls)"; got != want {
		t.Errorf("after one more rewrite cache waste = %q, want %q", got, want)
	}
}

// TestCacheWasteResumeEdges: a log with one turn call counts the next write as
// waste; a log with no usage event counts the next write as the first.
func TestCacheWasteResumeEdges(t *testing.T) {
	t.Run("one turn call", func(t *testing.T) {
		a, _ := resumeApp(t, t.TempDir())
		writeWasteLog(t, a, wasteCalls[1:2])
		if err := a.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		if got, want := a.StatusInfo(getenvKey).CacheWaste, "$0.00 (0 calls)"; got != want {
			t.Errorf("resumed cache waste = %q, want %q", got, want)
		}
		a.recordUsageCall(agent.Usage{CacheWriteTokens: 100_000}, sonnetID, false)
		if got, want := a.StatusInfo(getenvKey).CacheWaste, "$0.24 (1 call)"; got != want {
			t.Errorf("cache waste after the next write = %q, want %q", got, want)
		}
	})
	t.Run("no usage event", func(t *testing.T) {
		a, _ := resumeApp(t, t.TempDir())
		writeWasteLog(t, a, nil)
		if err := a.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		a.recordUsageCall(agent.Usage{CacheWriteTokens: 100_000}, sonnetID, false)
		if got, want := a.StatusInfo(getenvKey).CacheWaste, "$0.00 (0 calls)"; got != want {
			t.Errorf("cache waste after the first write = %q, want %q", got, want)
		}
	})
}

// TestCacheWasteHideRuleUsesTurnCallCacheOnly: the line is shown only when the
// main role's turn calls (not compaction summaries) read or write cache
// (D-m7-d8-main-only-hide). A summary's cache tokens alone hide it; a turn call
// that only reads cache shows "$0.00 (0 calls)". The live path and the resume
// path give the same answers.
func TestCacheWasteHideRuleUsesTurnCallCacheOnly(t *testing.T) {
	compactionOnly := []wasteCall{
		{agent.Usage{CacheWriteTokens: 700_000}, true},
		{agent.Usage{InputTokens: 500, OutputTokens: 50}, false}, // a turn call with no cache tokens
		{agent.Usage{CacheReadTokens: 100_000, CacheWriteTokens: 300_000}, true},
	}
	turnRead := []wasteCall{
		{agent.Usage{CacheWriteTokens: 700_000}, true},
		{agent.Usage{CacheReadTokens: 1_000}, false}, // a turn call that only reads: no waste
	}

	t.Run("live, only compaction calls cache", func(t *testing.T) {
		a, _ := resumeApp(t, t.TempDir())
		for _, c := range compactionOnly {
			a.recordUsageCall(c.u, sonnetID, c.compaction)
		}
		if got := a.StatusInfo(getenvKey).CacheWaste; got != "" {
			t.Errorf("cache waste = %q, want it omitted (only compaction calls cached)", got)
		}
	})
	t.Run("live, a turn call reads cache", func(t *testing.T) {
		a, _ := resumeApp(t, t.TempDir())
		for _, c := range turnRead {
			a.recordUsageCall(c.u, sonnetID, c.compaction)
		}
		if got, want := a.StatusInfo(getenvKey).CacheWaste, "$0.00 (0 calls)"; got != want {
			t.Errorf("cache waste = %q, want %q", got, want)
		}
	})
	t.Run("resume, only compaction calls cache", func(t *testing.T) {
		a, _ := resumeApp(t, t.TempDir())
		writeWasteLog(t, a, compactionOnly)
		if err := a.ResumeLastSession(); err != nil {
			t.Fatalf("ResumeLastSession: %v", err)
		}
		if got := a.StatusInfo(getenvKey).CacheWaste; got != "" {
			t.Errorf("resumed cache waste = %q, want it omitted (only compaction calls cached)", got)
		}
	})
	t.Run("resume, a turn call reads cache", func(t *testing.T) {
		a, _ := resumeApp(t, t.TempDir())
		writeWasteLog(t, a, turnRead)
		if err := a.ResumeLastSession(); err != nil {
			t.Fatalf("ResumeLastSession: %v", err)
		}
		if got, want := a.StatusInfo(getenvKey).CacheWaste, "$0.00 (0 calls)"; got != want {
			t.Errorf("resumed cache waste = %q, want %q", got, want)
		}
	})
}

// TestCacheWasteResetsOnNewSession: /new starts a session whose figure is empty,
// and its first call is a first call again.
func TestCacheWasteResetsOnNewSession(t *testing.T) {
	e := cacheWasteEnv(t)
	for _, c := range wasteCalls {
		e.a.recordUsageCall(c.u, sonnetID, c.compaction)
	}
	if got := e.cacheWaste(); got != "$1.80 (2 calls)" {
		t.Fatalf("control: cache waste = %q, want %q", got, "$1.80 (2 calls)")
	}
	if err := e.a.NewSession(getenvKey); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if got := e.cacheWaste(); got != "" {
		t.Errorf("after /new cache waste = %q, want it omitted", got)
	}
	e.a.recordUsageCall(agent.Usage{CacheWriteTokens: 1_000_000}, sonnetID, false)
	if got, want := e.cacheWaste(), "$0.00 (0 calls)"; got != want {
		t.Errorf("after /new the first write gave %q, want %q", got, want)
	}
}
