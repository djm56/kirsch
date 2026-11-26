package app

// Tests for compaction on the compact role (amendment 109). Each test names the
// part of the amendment it pins, as "amendment 109 (n)".
//
// Entry points, per test: the auto-compaction tests drive App.Submit (which
// reaches RunTurn and runCompaction), the manual ones drive App.ManualCompact,
// the /status ones call App.StatusInfo, and the onboarding ones call
// App.CheckOnboarding or App.SetMainEndpoint. The /status and onboarding text
// itself is tested in internal/tui. Nothing here calls RunTurn, runCompaction or
// resolveCompaction directly.
//
// Endpoints: "main" (main-model) is [provider].default, "cmp" (cmp-model) is
// the compact endpoint under test and "alt" (alt-model) is a third endpoint, used
// as a session override or a fallback. Each has its own scripted provider, so a
// test reads which endpoint a request went to from which provider holds it.
// The models have different catalog rates, so a cost tells them apart.

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
)

// roleCatalogTOML gives the models different per-token rates, in USD per
// MTok: main-model 100/200/10/20, cmp-model 7/9/1/3, alt-model 3/4/1/2
// (input/output/cache read/cache write).
const roleCatalogTOML = "[[model]]\nid = \"main-model\"\ncontext_window = 200000\nmax_output = 8192\n" +
	"pricing = \"per_token\"\ninput_per_mtok = 100\noutput_per_mtok = 200\ncache_read_per_mtok = 10\ncache_write_per_mtok = 20\n" +
	"[[model]]\nid = \"cmp-model\"\ncontext_window = 200000\nmax_output = 8192\n" +
	"pricing = \"per_token\"\ninput_per_mtok = 7\noutput_per_mtok = 9\ncache_read_per_mtok = 1\ncache_write_per_mtok = 3\n" +
	"[[model]]\nid = \"alt-model\"\ncontext_window = 200000\nmax_output = 8192\n" +
	"pricing = \"per_token\"\ninput_per_mtok = 3\noutput_per_mtok = 4\ncache_read_per_mtok = 1\ncache_write_per_mtok = 2\n"

// altCost prices u at alt-model's rates in roleCatalogTOML. mainCost and fbCost
// (cmp-model has fb-model's rates) are in fallback_hook_test.go.
func altCost(u provider.Usage) float64 { return rateCost(u, 3, 4, 1, 2) }

// cmpCost prices u at cmp-model's rates in roleCatalogTOML.
func cmpCost(u provider.Usage) float64 { return fbCost(u) }

// roleEnv is a compactionEnv whose endpoints are served by scripted
// providers.
type roleEnv struct {
	*compactionEnv
	provs map[string]*seqProvider
	// infos overrides the budget figures a.modelInfo reports per model id; a
	// model not in it gets the compaction tests' window and an 8192 MaxOutput.
	infos map[string]model.ModelInfo

	mu       sync.Mutex
	built    []string         // endpoint names the builder was called for
	buildErr map[string]error // endpoints whose provider fails to build
	// atSummary holds, for each summary request that reached any provider, the
	// number of NoticeMsgs already delivered to the collector at that moment,
	// after the app's outbox had been drained (see streamProbe).
	atSummary []int
}

// streamProbe wraps an endpoint's provider. When a compaction summary request
// reaches it, it waits for the app's outbox to drain, so every message queued
// before the request has been delivered, and records how many NoticeMsgs the
// collector then holds. A notice queued after the request is not in the count.
type streamProbe struct {
	r     *roleEnv
	inner provider.Provider
}

// Stream records the notice count when req is a summary request, then passes
// the request to the wrapped provider.
func (p *streamProbe) Stream(ctx context.Context, req provider.Request, onEvent func(provider.StreamEvent)) error {
	if isSummaryRequest(req) {
		p.r.a.out.wg.Wait()
		n := 0
		for _, m := range p.r.c.snapshot() {
			if _, ok := m.(tui.NoticeMsg); ok {
				n++
			}
		}
		p.r.mu.Lock()
		p.r.atSummary = append(p.r.atSummary, n)
		p.r.mu.Unlock()
	}
	return p.inner.Stream(ctx, req, onEvent)
}

// newRoleEnv builds the env with [models].compact set to compact (empty for
// unset) and one provider per endpoint name in provs.
func newRoleEnv(t *testing.T, compact string, provs map[string]*seqProvider) *roleEnv {
	t.Helper()
	e := newCompactionEnvOn(t, "", 8192)
	r := &roleEnv{compactionEnv: e, provs: provs, infos: map[string]model.ModelInfo{}, buildErr: map[string]error{}}
	e.a.cfg.Provider.Default = "main"
	e.a.cfg.Models.Main = ""
	e.a.cfg.Models.Compact = compact
	e.a.cfg.Provider.Endpoints = map[string]config.EndpointConfig{
		"main": {APIKeyEnv: "MAIN_KEY", Model: "main-model"},
		"cmp":  {APIKeyEnv: "CMP_KEY", Model: "cmp-model"},
		"alt":  {APIKeyEnv: "ALT_KEY", Model: "alt-model"},
	}
	e.a.SetCatalog(userCatalog(t, roleCatalogTOML))
	e.a.modelInfo = func(id string) model.ModelInfo {
		if info, ok := r.infos[id]; ok {
			return info
		}
		return model.ModelInfo{ID: id, Known: true, ContextWindow: compactionWindow, MaxOutput: 8192}
	}
	e.a.providerBuilder = func(endpoint string, _ config.EndpointConfig, _, _, _ string, _ *telemetry.Logger) (provider.Provider, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.built = append(r.built, endpoint)
		if err := r.buildErr[endpoint]; err != nil {
			return nil, err
		}
		return &streamProbe{r: r, inner: r.provs[endpoint]}, nil
	}
	return r
}

// builtEndpoints returns the endpoint names the builder has been called for.
func (r *roleEnv) builtEndpoints() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.built...)
}

// requestsOf returns every request p has received, in order.
func requestsOf(p *seqProvider) []provider.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []provider.Request
	for i := 0; i < p.n && i < len(p.steps); i++ {
		out = append(out, p.steps[i].reqs...)
	}
	return out
}

// isSummaryRequest reports whether r is a compaction summary request, by the
// summary prompt in its system blocks.
func isSummaryRequest(r provider.Request) bool {
	return len(r.System) > 0 && strings.Contains(r.System[0].Text, "Objective")
}

// summaryRequests returns the summary requests among p's.
func summaryRequests(p *seqProvider) []provider.Request {
	var out []provider.Request
	for _, r := range requestsOf(p) {
		if isSummaryRequest(r) {
			out = append(out, r)
		}
	}
	return out
}

// summaryProvider answers one summary request with usage u.
func summaryProvider(u provider.Usage) *seqProvider {
	return &seqProvider{steps: []*scriptProvider{answerStep(compactionSummary, u)}}
}

// summaryThenTurn answers a summary request, then a turn.
func summaryThenTurn() *seqProvider {
	return &seqProvider{steps: []*scriptProvider{
		answerStep(compactionSummary, hookUsage1), answerStep("done", hookUsage2),
	}}
}

// idleProvider is a provider no request is expected to reach; a request that
// does reach it fails, and the test sees it in its calls count.
func idleProvider() *seqProvider { return &seqProvider{} }

// noticeTexts waits until a sentinel sent through the app's outbox has been
// delivered, so every message queued before it has arrived, and returns the
// text of every NoticeMsg before it.
func (r *roleEnv) noticeTexts() []string {
	r.t.Helper()
	const sentinel = "role-test-sentinel"
	r.a.sendAsyncSequenceFenced(r.a.currentGen(), []tea.Msg{tui.NoticeMsg{Text: sentinel}})
	deadline := time.Now().Add(2 * time.Second)
	for {
		var texts []string
		for _, m := range r.c.snapshot() {
			if n, ok := m.(tui.NoticeMsg); ok {
				if n.Text == sentinel {
					return texts
				}
				texts = append(texts, n.Text)
			}
		}
		if time.Now().After(deadline) {
			r.t.Fatal("the outbox sentinel did not arrive within 2s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// checkCost asserts that usage.json's cost and the session cost equal want.
func (r *roleEnv) checkCost(what string, want float64) {
	r.t.Helper()
	u, err := session.ReadUsage(r.a.layout.Root)
	if err != nil {
		r.t.Fatalf("%s: ReadUsage: %v", what, err)
	}
	if math.Abs(u.CostUSD-want) > 1e-12 {
		r.t.Errorf("%s: usage.json cost_usd = %v, want %v", what, u.CostUSD, want)
	}
	r.a.storeMu.Lock()
	sess := r.a.sessionCostUSD
	r.a.storeMu.Unlock()
	if math.Abs(sess-want) > 1e-12 {
		r.t.Errorf("%s: session cost = %v, want %v", what, sess, want)
	}
}

// requireApplied fails the test unless a ManualCompact returned applied.
func requireApplied(t *testing.T, msg tui.ManualCompactMsg) {
	t.Helper()
	if msg.Outcome != tui.ManualCompactApplied {
		t.Fatalf("ManualCompact = %#v, want applied", msg)
	}
}

// TestSubmitCompactsOnCompactEndpointWhenSet (amendment 109 (1)): entry point App.Submit with a
// history above the main model's threshold. With [models].compact naming cmp the
// summary request goes to cmp and carries cmp-model, and the turn goes to main.
// The control is the same run with compact unset, where main takes both
// requests and cmp is never built.
func TestSubmitCompactsOnCompactEndpointWhenSet(t *testing.T) {
	t.Run("compact set", func(t *testing.T) {
		r := newRoleEnv(t, "cmp", map[string]*seqProvider{
			"main": {steps: []*scriptProvider{answerStep("done", hookUsage2)}},
			"cmp":  summaryProvider(hookUsage1), "alt": idleProvider(),
		})
		r.seed(8, compactionThreshold+2500)

		msgs := r.submit()

		if !findMsgType[tui.TurnCompleteMsg](msgs) {
			t.Fatalf("turn did not complete: %#v", msgs)
		}
		sum := summaryRequests(r.provs["cmp"])
		if len(sum) != 1 || sum[0].Model != "cmp-model" {
			t.Fatalf("cmp summary requests = %+v, want exactly one for cmp-model", sum)
		}
		if got := requestsOf(r.provs["main"]); len(got) != 1 || isSummaryRequest(got[0]) || got[0].Model != "main-model" {
			t.Errorf("main requests = %+v, want exactly the turn on main-model", got)
		}
	})
	t.Run("compact unset (control)", func(t *testing.T) {
		r := newRoleEnv(t, "", map[string]*seqProvider{"main": summaryThenTurn(), "cmp": idleProvider(), "alt": idleProvider()})
		r.seed(8, compactionThreshold+2500)

		msgs := r.submit()

		if !findMsgType[tui.TurnCompleteMsg](msgs) {
			t.Fatalf("turn did not complete: %#v", msgs)
		}
		if sum := summaryRequests(r.provs["main"]); len(sum) != 1 || sum[0].Model != "main-model" {
			t.Errorf("main summary requests = %+v, want exactly one for main-model", sum)
		}
		for _, name := range r.builtEndpoints() {
			if name == "cmp" {
				t.Errorf("the cmp provider was built with [models].compact unset; built %v", r.builtEndpoints())
			}
		}
	})
}

// TestSubmitCompactUnsetFollowsSessionOverride (amendment 109 (1)): entry point App.Submit
// after App.SetMainEndpoint("alt") with [models].compact unset and
// [models].main naming main. The summary request goes to alt, the effective
// main, and not to main, which cfg.Roles would name.
func TestSubmitCompactUnsetFollowsSessionOverride(t *testing.T) {
	r := newRoleEnv(t, "", map[string]*seqProvider{"main": idleProvider(), "cmp": idleProvider(), "alt": summaryThenTurn()})
	r.a.cfg.Models.Main = "main"
	r.a.SetGetenv(getenvKey)
	if err := r.a.SetMainEndpoint("alt"); err != nil {
		t.Fatalf("SetMainEndpoint: %v", err)
	}
	if name, _ := r.a.cfg.Roles().Endpoint(model.RoleCompact); name != "main" {
		t.Fatalf("control: cfg.Roles names compact %q, want the raw [models].main \"main\"", name)
	}
	r.seed(8, compactionThreshold+2500)

	msgs := r.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Fatalf("turn did not complete: %#v", msgs)
	}
	if sum := summaryRequests(r.provs["alt"]); len(sum) != 1 || sum[0].Model != "alt-model" {
		t.Errorf("alt summary requests = %+v, want exactly one for alt-model", sum)
	}
	if n := r.provs["main"].calls(); n != 0 {
		t.Errorf("main received %d requests, want 0 (the override is the effective main)", n)
	}
}

// TestManualCompactSendsSummaryToCompactEndpoint (amendment 109 (1)): entry point
// App.ManualCompact. With compact set the summary goes to cmp and main sees
// nothing; the control with compact unset sends it to main and builds no cmp.
func TestManualCompactSendsSummaryToCompactEndpoint(t *testing.T) {
	t.Run("compact set", func(t *testing.T) {
		r := newRoleEnv(t, "cmp", map[string]*seqProvider{"main": idleProvider(), "cmp": summaryProvider(hookUsage1), "alt": idleProvider()})
		r.seed(6, 15000)

		requireApplied(t, r.a.ManualCompact(getenvKey))

		if sum := summaryRequests(r.provs["cmp"]); len(sum) != 1 || sum[0].Model != "cmp-model" {
			t.Errorf("cmp summary requests = %+v, want exactly one for cmp-model", sum)
		}
		if n := r.provs["main"].calls(); n != 0 {
			t.Errorf("main received %d requests, want 0", n)
		}
	})
	t.Run("compact unset (control)", func(t *testing.T) {
		r := newRoleEnv(t, "", map[string]*seqProvider{"main": summaryProvider(hookUsage1), "cmp": idleProvider(), "alt": idleProvider()})
		r.seed(6, 15000)

		requireApplied(t, r.a.ManualCompact(getenvKey))

		if sum := summaryRequests(r.provs["main"]); len(sum) != 1 || sum[0].Model != "main-model" {
			t.Errorf("main summary requests = %+v, want exactly one for main-model", sum)
		}
		for _, name := range r.builtEndpoints() {
			if name == "cmp" {
				t.Errorf("the cmp provider was built with [models].compact unset; built %v", r.builtEndpoints())
			}
		}
	})
}

// TestManualCompactCompactUnsetFollowsSessionOverride (amendment 109 (1)): entry point
// App.ManualCompact after App.SetMainEndpoint("alt"), [models].main naming
// main and compact unset. The summary goes to alt.
func TestManualCompactCompactUnsetFollowsSessionOverride(t *testing.T) {
	r := newRoleEnv(t, "", map[string]*seqProvider{"main": idleProvider(), "cmp": idleProvider(), "alt": summaryProvider(hookUsage1)})
	r.a.cfg.Models.Main = "main"
	r.a.SetGetenv(getenvKey)
	if err := r.a.SetMainEndpoint("alt"); err != nil {
		t.Fatalf("SetMainEndpoint: %v", err)
	}
	r.seed(6, 15000)

	requireApplied(t, r.a.ManualCompact(getenvKey))

	if sum := summaryRequests(r.provs["alt"]); len(sum) != 1 || sum[0].Model != "alt-model" {
		t.Errorf("alt summary requests = %+v, want exactly one for alt-model", sum)
	}
	if n := r.provs["main"].calls(); n != 0 {
		t.Errorf("main received %d requests, want 0", n)
	}
}

// TestSubmitCompactEndpointWithoutKeyCompactsOnMainWithNotice (amendment 109 (2)): entry point
// App.Submit with a getenv that resolves no key for cmp. The summary goes to
// main, priced at main-model's rates, and exactly one notice carries the text
// the decision fixes, with the reason "no API key". cmp is never built (the
// absence is paired with the summary arriving at main).
func TestSubmitCompactEndpointWithoutKeyCompactsOnMainWithNotice(t *testing.T) {
	r := newRoleEnv(t, "cmp", map[string]*seqProvider{"main": summaryThenTurn(), "cmp": idleProvider(), "alt": idleProvider()})
	r.seed(8, compactionThreshold+2500)
	getenv := func(name string) string {
		if strings.Contains(name, "CMP_KEY") {
			return ""
		}
		return "fake-key"
	}

	r.a.Submit(compactionUserText, getenv)
	msgs := r.settle()

	if !findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Fatalf("turn did not complete: %#v", msgs)
	}
	if sum := summaryRequests(r.provs["main"]); len(sum) != 1 {
		t.Fatalf("main summary requests = %d, want 1", len(sum))
	}
	want := "compact endpoint cmp is not usable (no API key); compacting on main"
	var notices []string
	for _, n := range allMsgs[tui.NoticeMsg](msgs) {
		notices = append(notices, n.Text)
	}
	if len(notices) != 1 || notices[0] != want {
		t.Errorf("notices = %q, want exactly %q", notices, want)
	}
	// This orders the notice against SessionCompactedMsg, which is sent after the
	// summary call returns; it does not show the notice left before the call.
	// TestCompactionNoticeIsQueuedBeforeSummaryRequest pins that.
	ni := firstMsgIndex(msgs, isNotice)
	ci := firstMsgIndex(msgs, func(m any) bool { _, ok := m.(tui.SessionCompactedMsg); return ok })
	if ni < 0 || ci < 0 || ni > ci {
		t.Errorf("notice at %d, SessionCompactedMsg at %d; want the notice first", ni, ci)
	}
	for _, name := range r.builtEndpoints() {
		if name == "cmp" {
			t.Errorf("cmp was built although its key does not resolve; built %v", r.builtEndpoints())
		}
	}
	r.checkCost("summary on main after the key fell through", mainCost(hookUsage1)+mainCost(hookUsage2))
}

// TestManualCompactProviderBuildFailureCompactsOnMainWithNotice (amendment 109 (2)): entry
// point App.ManualCompact with a cmp provider that fails to build with an error
// whose text contains the key. The summary goes to main, priced at main-model's
// rates, and the notice carries the error text with the key replaced.
func TestManualCompactProviderBuildFailureCompactsOnMainWithNotice(t *testing.T) {
	r := newRoleEnv(t, "cmp", map[string]*seqProvider{"main": summaryProvider(hookUsage1), "cmp": idleProvider(), "alt": idleProvider()})
	r.buildErr["cmp"] = errors.New("dial failed for key fake-key")
	r.seed(6, 15000)

	requireApplied(t, r.a.ManualCompact(getenvKey))

	want := "compact endpoint cmp is not usable (dial failed for key [key]); compacting on main"
	notices := r.noticeTexts()
	if len(notices) != 1 || notices[0] != want {
		t.Errorf("notices = %q, want exactly %q", notices, want)
	}
	if sum := summaryRequests(r.provs["main"]); len(sum) != 1 {
		t.Errorf("main summary requests = %d, want 1", len(sum))
	}
	r.checkCost("summary on main after the build failed", mainCost(hookUsage1))
}

// TestManualCompactFailureOnCompactEndpointDoesNotUseFallback (amendment 109 (3)): entry point
// App.ManualCompact with [models].fallback naming alt and a cmp provider whose
// request fails with a rate-limit error. The compaction fails, alt receives
// nothing and the log has no fallback_used event. The control compacts on main
// with the same fallback list: main fails, alt answers, and fallback_used is
// written, so the absence is not a broken fallback.
func TestManualCompactFailureOnCompactEndpointDoesNotUseFallback(t *testing.T) {
	t.Run("compact endpoint", func(t *testing.T) {
		r := newRoleEnv(t, "cmp", map[string]*seqProvider{
			"main": idleProvider(), "cmp": {steps: []*scriptProvider{failStep()}}, "alt": summaryProvider(hookUsage1),
		})
		r.a.cfg.Models.Fallback = []string{"alt"}
		r.seed(6, 15000)

		msg := r.a.ManualCompact(getenvKey)

		if msg.Outcome != tui.ManualCompactFailed {
			t.Fatalf("ManualCompact = %#v, want a failed outcome", msg)
		}
		if n := r.provs["cmp"].calls(); n != 1 {
			t.Errorf("cmp received %d requests, want 1", n)
		}
		if n := r.provs["alt"].calls(); n != 0 {
			t.Errorf("the fallback alt received %d requests, want 0", n)
		}
		if ev := linesOf(readJSONLines(t, r.logPath()), "type", "fallback_used"); len(ev) != 0 {
			t.Errorf("fallback_used events = %v, want none", ev)
		}
	})
	t.Run("compact on main (control)", func(t *testing.T) {
		r := newRoleEnv(t, "", map[string]*seqProvider{
			"main": {steps: []*scriptProvider{failStep()}}, "cmp": idleProvider(), "alt": summaryProvider(hookUsage1),
		})
		r.a.cfg.Models.Fallback = []string{"alt"}
		r.seed(6, 15000)

		requireApplied(t, r.a.ManualCompact(getenvKey))

		if n := r.provs["alt"].calls(); n != 1 {
			t.Errorf("the fallback alt received %d requests, want 1", n)
		}
		if ev := linesOf(readJSONLines(t, r.logPath()), "type", "fallback_used"); len(ev) != 1 {
			t.Errorf("fallback_used events = %v, want exactly one", ev)
		}
	})
}

// TestManualCompactSummaryCapComesFromCompactModel (amendment 109 (4)): entry point
// App.ManualCompact. The summary request's MaxTokens is the smaller of the
// compact model's MaxOutput and the output reserve, whatever main's MaxOutput
// is. The cases separate "from the compact model" from "from main" and
// from "the reserve alone"; the last is the control with compact unset, where
// the compact model is main.
func TestManualCompactSummaryCapComesFromCompactModel(t *testing.T) {
	for _, tc := range []struct {
		name               string
		compact            string
		cmpMax, mainMax    int
		wantMaxTokens      int
		summaryOn, otherOn string
	}{
		{"compact model below the reserve, main above", "cmp", 1000, 8192, 1000, "cmp", "main"},
		{"compact model above the reserve, main below", "cmp", 8192, 1000, outputReserve, "cmp", "main"},
		{"compact unset, main's figure applies (control)", "", 1000, 2000, 2000, "main", "cmp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRoleEnv(t, tc.compact, map[string]*seqProvider{"main": idleProvider(), "cmp": idleProvider(), "alt": idleProvider()})
			r.provs[tc.summaryOn] = summaryProvider(hookUsage1)
			r.infos["cmp-model"] = model.ModelInfo{ID: "cmp-model", Known: true, ContextWindow: compactionWindow, MaxOutput: tc.cmpMax}
			r.infos["main-model"] = model.ModelInfo{ID: "main-model", Known: true, ContextWindow: compactionWindow, MaxOutput: tc.mainMax}
			r.seed(6, 15000)

			requireApplied(t, r.a.ManualCompact(getenvKey))

			sum := summaryRequests(r.provs[tc.summaryOn])
			if len(sum) != 1 {
				t.Fatalf("summary requests on %s = %d, want 1", tc.summaryOn, len(sum))
			}
			if sum[0].MaxTokens != tc.wantMaxTokens {
				t.Errorf("summary request MaxTokens = %d, want %d", sum[0].MaxTokens, tc.wantMaxTokens)
			}
		})
	}
}

// TestSubmitCompactionTriggerStaysOnMainWindow (amendment 109 (4)): entry point App.Submit.
// Whether compaction runs is decided against the main model's window alone. A
// history under main's threshold does not compact even when cmp's window is so
// small that its own threshold would be passed; a history over main's
// threshold compacts even when cmp's window is large enough that its own
// threshold would not be reached.
func TestSubmitCompactionTriggerStaysOnMainWindow(t *testing.T) {
	t.Run("under main's threshold, cmp window small", func(t *testing.T) {
		r := newRoleEnv(t, "cmp", map[string]*seqProvider{
			"main": {steps: []*scriptProvider{answerStep("done", hookUsage2)}}, "cmp": idleProvider(), "alt": idleProvider(),
		})
		r.infos["cmp-model"] = model.ModelInfo{ID: "cmp-model", Known: true, ContextWindow: 5000, MaxOutput: 1000}
		r.seed(8, compactionThreshold-1000)

		msgs := r.submit()

		if !findMsgType[tui.TurnCompleteMsg](msgs) || findMsgType[tui.CompactingMsg](msgs) {
			t.Errorf("under main's threshold: want a turn and no compaction; messages %#v", msgs)
		}
		if n := r.provs["cmp"].calls(); n != 0 {
			t.Errorf("cmp received %d requests, want 0", n)
		}
	})
	t.Run("over main's threshold, cmp window large", func(t *testing.T) {
		r := newRoleEnv(t, "cmp", map[string]*seqProvider{
			"main": {steps: []*scriptProvider{answerStep("done", hookUsage2)}}, "cmp": summaryProvider(hookUsage1), "alt": idleProvider(),
		})
		r.infos["cmp-model"] = model.ModelInfo{ID: "cmp-model", Known: true, ContextWindow: 200000, MaxOutput: 8192}
		r.seed(8, compactionThreshold+2500)

		msgs := r.submit()

		if !findMsgType[tui.CompactingMsg](msgs) {
			t.Errorf("over main's threshold: want a compaction; messages %#v", msgs)
		}
		if sum := summaryRequests(r.provs["cmp"]); len(sum) != 1 {
			t.Errorf("cmp summary requests = %d, want 1", len(sum))
		}
	})
}

// summaryRequestEstimate sizes the summary request over conv with the app's own
// estimator, as the check of amendment 109 (5) does, with the cap maxTokens.
func summaryRequestEstimate(t *testing.T, conv []agent.Message, maxTokens int) int {
	t.Helper()
	req, ok := session.SummaryRequest(conv, maxTokens)
	if !ok {
		t.Fatal("nothing to compact in the seeded history")
	}
	est := estimateTokens(req.System, "", &agent.Conversation{Messages: req.Messages}, emptyTools{})
	if est <= 0 {
		t.Fatalf("control: estimate = %d, want a positive size", est)
	}
	return est
}

// TestManualCompactFallsBackToMainWhenSummaryDoesNotFit (amendment 109 (5)): entry point
// App.ManualCompact. The compact model's window is set so that the summary
// request's estimate plus the summary cap is exactly the window (it fits) or one
// token over (it does not). When it does not fit, the summary goes to main with
// the notice the decision fixes and cmp is never sent a request; when it fits
// there is no notice and cmp takes the summary.
func TestManualCompactFallsBackToMainWhenSummaryDoesNotFit(t *testing.T) {
	const cmpMax = 1000 // below the reserve, so the cap is cmpMax
	for _, tc := range []struct {
		name       string
		slack      int // window = estimate + cap + slack
		wantOnCmp  bool
		wantNotice bool
	}{
		{"estimate plus cap equals the window: fits", 0, true, false},
		{"estimate plus cap is one over the window: does not fit", -1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRoleEnv(t, "cmp", map[string]*seqProvider{
				"main": summaryProvider(hookUsage1), "cmp": summaryProvider(hookUsage1), "alt": idleProvider(),
			})
			r.seed(6, 15000)
			est := summaryRequestEstimate(t, r.a.conv.Messages, cmpMax)
			r.infos["cmp-model"] = model.ModelInfo{ID: "cmp-model", Known: true, ContextWindow: est + cmpMax + tc.slack, MaxOutput: cmpMax}

			requireApplied(t, r.a.ManualCompact(getenvKey))

			cmpN, mainN := len(summaryRequests(r.provs["cmp"])), len(summaryRequests(r.provs["main"]))
			if tc.wantOnCmp && (cmpN != 1 || mainN != 0) {
				t.Errorf("summary requests cmp/main = %d/%d, want 1/0", cmpN, mainN)
			}
			if !tc.wantOnCmp && (cmpN != 0 || mainN != 1) {
				t.Errorf("summary requests cmp/main = %d/%d, want 0/1", cmpN, mainN)
			}
			notices := r.noticeTexts()
			if tc.wantNotice {
				if want := "compaction does not fit cmp; compacting on main"; len(notices) != 1 || notices[0] != want {
					t.Errorf("notices = %q, want exactly %q", notices, want)
				}
			} else if len(notices) != 0 {
				t.Errorf("notices = %q, want none", notices)
			}
		})
	}
}

// TestSubmitFallsBackToMainWhenSummaryDoesNotFit (amendment 109 (5)): entry point App.Submit.
// A small cmp window sends the automatic compaction's summary to main with the
// notice, and the cap on that request is main's, not cmp's.
func TestSubmitFallsBackToMainWhenSummaryDoesNotFit(t *testing.T) {
	r := newRoleEnv(t, "cmp", map[string]*seqProvider{"main": summaryThenTurn(), "cmp": idleProvider(), "alt": idleProvider()})
	r.infos["cmp-model"] = model.ModelInfo{ID: "cmp-model", Known: true, ContextWindow: 5000, MaxOutput: 1000}
	r.seed(8, compactionThreshold+2500)

	msgs := r.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Fatalf("turn did not complete: %#v", msgs)
	}
	want := "compaction does not fit cmp; compacting on main"
	var notices []string
	for _, n := range allMsgs[tui.NoticeMsg](msgs) {
		notices = append(notices, n.Text)
	}
	if len(notices) != 1 || notices[0] != want {
		t.Errorf("notices = %q, want exactly %q", notices, want)
	}
	sum := summaryRequests(r.provs["main"])
	if len(sum) != 1 || sum[0].MaxTokens != outputReserve {
		t.Errorf("main summary requests = %+v, want one with MaxTokens %d (main's cap)", sum, outputReserve)
	}
	if n := r.provs["cmp"].calls(); n != 0 {
		t.Errorf("cmp received %d requests, want 0", n)
	}
}

// TestManualCompactUsagePricedAtCompactModel (amendment 109 (6)): entry point
// App.ManualCompact. The summary's usage is priced at the model that answered
// it: cmp-model's rates when cmp took it, main-model's when the compaction fell
// back to main. The control checks that the rate rows these tests compare price
// the usage differently.
func TestManualCompactUsagePricedAtCompactModel(t *testing.T) {
	if cmpCost(hookUsage1) == mainCost(hookUsage1) || cmpCost(hookUsage1) == altCost(hookUsage1) {
		t.Fatal("control: two rows price the usage alike")
	}
	t.Run("answered by cmp", func(t *testing.T) {
		r := newRoleEnv(t, "cmp", map[string]*seqProvider{"main": idleProvider(), "cmp": summaryProvider(hookUsage1), "alt": idleProvider()})
		r.seed(6, 15000)

		requireApplied(t, r.a.ManualCompact(getenvKey))

		r.checkCost("summary answered by cmp", cmpCost(hookUsage1))
	})
	t.Run("answered by alt, the effective main", func(t *testing.T) {
		r := newRoleEnv(t, "", map[string]*seqProvider{"main": idleProvider(), "cmp": idleProvider(), "alt": summaryProvider(hookUsage1)})
		r.a.SetGetenv(getenvKey)
		if err := r.a.SetMainEndpoint("alt"); err != nil {
			t.Fatalf("SetMainEndpoint: %v", err)
		}
		r.seed(6, 15000)

		requireApplied(t, r.a.ManualCompact(getenvKey))

		r.checkCost("summary answered by the overridden main", altCost(hookUsage1))
	})
}

// TestSubmitCompactionUsagePricedAtCompactModel (amendment 109 (6)): entry point App.Submit.
// The automatic compaction's summary usage is priced at cmp-model's rates and
// the turn after it at main-model's.
func TestSubmitCompactionUsagePricedAtCompactModel(t *testing.T) {
	r := newRoleEnv(t, "cmp", map[string]*seqProvider{
		"main": {steps: []*scriptProvider{answerStep("done", hookUsage2)}}, "cmp": summaryProvider(hookUsage1), "alt": idleProvider(),
	})
	r.seed(8, compactionThreshold+2500)

	msgs := r.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Fatalf("turn did not complete: %#v", msgs)
	}
	r.checkCost("summary on cmp, turn on main", cmpCost(hookUsage1)+mainCost(hookUsage2))
}

// originalTaskSuffix is what a summary must end with for a history whose
// message 0 reads first.
func originalTaskSuffix(first string) string {
	return "\n\n" + session.OriginalTaskLabel + "\n\n" + first
}

// TestSubmitCompactionSummaryEndsWithOriginalTask (amendment 109 (7)): entry point App.Submit.
// After an automatic compaction the summary message in the live conversation
// ends with message 0's text under the label, the recorded compaction.applied
// event carries the same text, and message 0 is unchanged. A session resumed
// from the log (session.Resume) holds the same summary, with the original once.
func TestSubmitCompactionSummaryEndsWithOriginalTask(t *testing.T) {
	r := newRoleEnv(t, "cmp", map[string]*seqProvider{
		"main": {steps: []*scriptProvider{answerStep("done", hookUsage2)}}, "cmp": summaryProvider(hookUsage1), "alt": idleProvider(),
	})
	r.seed(8, compactionThreshold+2500)
	msg0 := r.a.conv.Messages[0]
	first := msg0.Content[0].Text

	msgs := r.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Fatalf("turn did not complete: %#v", msgs)
	}
	live := r.a.conv.Messages
	want := compactionSummary + originalTaskSuffix(first)
	if got := live[1].Content[0].Text; got != want {
		t.Errorf("live summary message = %q, want %q", got, want)
	}
	if live[0].Content[0].Text != first || len(live[0].Content) != len(msg0.Content) {
		t.Errorf("message 0 changed: %+v, want %+v", live[0], msg0)
	}
	var recorded []string
	for _, ev := range linesOf(readJSONLines(t, r.logPath()), "type", "compaction.applied") {
		s, _ := ev["summary"].(string)
		recorded = append(recorded, s)
	}
	if len(recorded) != 1 || recorded[0] != want {
		t.Errorf("recorded compaction.applied summaries = %q, want exactly %q", recorded, want)
	}

	r.a.Close()
	resumed, _, err := session.Resume(r.logPath())
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	got := resumed.Messages[1].Content[0].Text
	if got != want || strings.Count(got, first) != 1 {
		t.Errorf("resumed summary = %q, want %q with the original once", got, want)
	}
}

// TestManualCompactSummaryEndsWithOriginalTask (amendment 109 (7)): entry point
// App.ManualCompact. The summary message ends with message 0's text under the
// label, and a second manual compaction over a longer history keeps it once and
// does not send it in the summary request.
func TestManualCompactSummaryEndsWithOriginalTask(t *testing.T) {
	r := newRoleEnv(t, "", map[string]*seqProvider{
		"main": {steps: []*scriptProvider{answerStep(compactionSummary, hookUsage1), answerStep(compactionSummary, hookUsage1)}},
		"cmp":  idleProvider(), "alt": idleProvider(),
	})
	r.seed(6, 15000)
	first := r.a.conv.Messages[0].Content[0].Text

	requireApplied(t, r.a.ManualCompact(getenvKey))
	if got, want := r.a.conv.Messages[1].Content[0].Text, compactionSummary+originalTaskSuffix(first); got != want {
		t.Fatalf("first summary message = %q, want %q", got, want)
	}

	// Later turns, enough for PlanCompaction to find a range in the compacted
	// conversation again.
	for _, text := range []string{"later turn a", "later turn b"} {
		r.a.conv.Messages = append(r.a.conv.Messages,
			agent.Message{Role: agent.RoleUser, Content: []agent.Block{{Kind: agent.BlockText, Text: text}}},
			agent.Message{Role: agent.RoleAssistant, Content: []agent.Block{{Kind: agent.BlockText, Text: "ok"}}})
	}
	requireApplied(t, r.a.ManualCompact(getenvKey))

	sum := summaryRequests(r.provs["main"])
	if len(sum) != 2 {
		t.Fatalf("main summary requests = %d, want 2", len(sum))
	}
	if !strings.Contains(msgText(sum[1].Messages[0]), compactionSummary) {
		t.Fatalf("control: the second summary request lacks the first summary's text")
	}
	if n := strings.Count(msgText(sum[1].Messages[0]), first); n != 0 {
		t.Errorf("second summary request carries the original text %d times, want 0", n)
	}
	got := r.a.conv.Messages[1].Content[0].Text
	if want := compactionSummary + originalTaskSuffix(first); got != want || strings.Count(got, first) != 1 {
		t.Errorf("second summary message = %q, want %q with the original once", got, want)
	}
}

// statusEnv is an App on the built-in endpoints (opencode and anthropic) for
// the /status tests, with mainEndpoint as [provider].default and compact as
// [models].compact. Its provider builder returns a fake provider.
func statusEnv(t *testing.T, mainEndpoint, compact string) *App {
	t.Helper()
	cfg := config.Defaults()
	cfg.Provider.Default = mainEndpoint
	cfg.Models.Compact = compact
	cfg.Session.StorageDir = t.TempDir()
	a := testAppWithConfig(t, cfg, newCollector(-1))
	t.Cleanup(a.Close)
	a.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return provider.NewFake(), nil
	}
	return a
}

// TestStatusInfoNamesCompactEndpoint (amendment 109 (8)): entry point App.StatusInfo. The
// compact fields name the compact endpoint and its model when it is usable,
// name main when [models].compact is unset, and report the endpoint as not
// usable, with main used, when its key does not resolve or its provider does
// not build. ShowDataFlowNotice follows the main endpoint and the compact
// endpoint as the endpoint table and the keys show it (amendment 109 (8)): a
// usable opencode compact shows it with an anthropic main, and an unusable one
// does not, since main is used.
func TestStatusInfoNamesCompactEndpoint(t *testing.T) {
	all := func(string) string { return "fake-key" }
	noOpencode := func(name string) string {
		if strings.Contains(name, "OPENCODE") {
			return ""
		}
		return "fake-key"
	}
	for _, tc := range []struct {
		name                         string
		main, compact                string
		getenv                       func(string) string
		buildErr                     error
		wantEndpoint, wantModel      string
		wantUnusable, wantDataNotice bool
	}{
		{"compact set and usable", "anthropic", "opencode", all, nil, "opencode", "minimax-m3", false, true},
		{"compact unset names main", "anthropic", "", all, nil, "anthropic", "claude-sonnet-5-5", false, false},
		{"compact unset names the opencode main", "opencode", "", all, nil, "opencode", "minimax-m3", false, true},
		{"compact key missing", "anthropic", "opencode", noOpencode, nil, "opencode", "", true, false},
		{"compact provider does not build", "anthropic", "opencode", all, errors.New("no build"), "opencode", "", true, false},
		{"compact is anthropic, main opencode (control)", "opencode", "anthropic", all, nil, "anthropic", "claude-sonnet-5-5", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := statusEnv(t, tc.main, tc.compact)
			if tc.buildErr != nil {
				a.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
					return nil, tc.buildErr
				}
			}

			info := a.StatusInfo(tc.getenv)

			if info.CompactEndpoint != tc.wantEndpoint || info.CompactModel != tc.wantModel || info.CompactUnusable != tc.wantUnusable {
				t.Errorf("compact = %q/%q unusable %v, want %q/%q unusable %v",
					info.CompactEndpoint, info.CompactModel, info.CompactUnusable, tc.wantEndpoint, tc.wantModel, tc.wantUnusable)
			}
			if info.ShowDataFlowNotice != tc.wantDataNotice {
				t.Errorf("ShowDataFlowNotice = %v, want %v", info.ShowDataFlowNotice, tc.wantDataNotice)
			}
		})
	}
}

// TestStatusInfoCompactUnsetFollowsSessionOverride (amendment 109 (8)): entry point
// App.StatusInfo after App.SetMainEndpoint. With compact unset the compact
// fields name the overridden main, not [provider].default.
func TestStatusInfoCompactUnsetFollowsSessionOverride(t *testing.T) {
	a := statusEnv(t, "opencode", "")
	a.SetGetenv(getenvKey)
	if err := a.SetMainEndpoint("anthropic"); err != nil {
		t.Fatalf("SetMainEndpoint: %v", err)
	}

	info := a.StatusInfo(getenvKey)

	if info.CompactEndpoint != "anthropic" || info.CompactModel != "claude-sonnet-5-5" || info.CompactUnusable {
		t.Errorf("compact = %q/%q unusable %v, want anthropic/claude-sonnet-5-5 usable", info.CompactEndpoint, info.CompactModel, info.CompactUnusable)
	}
	if info.ShowDataFlowNotice {
		t.Error("ShowDataFlowNotice = true with neither main nor compact on opencode")
	}
}

// compactNoticeKeyGetenv resolves a key for every variable except the compact
// endpoint's (CMP_KEY, with or without the KIRSCH_ prefix).
func compactNoticeKeyGetenv(name string) string {
	if strings.Contains(name, "CMP_KEY") {
		return ""
	}
	return "fake-key"
}

// TestCompactionNoticeIsQueuedBeforeSummaryRequest: the notices of amendment 109
// (2) and (5) are handed to the outbox before the summary request is sent. The
// provider each endpoint serves is wrapped in a streamProbe, which drains the
// outbox when a summary request arrives and counts the NoticeMsgs delivered by
// then. Entry points: App.Submit (the RunTurn path, key missing for cmp) and
// App.ManualCompact (the /compact path, summary does not fit cmp); the control
// is a ManualCompact with compact unset, which raises no notice. A notice sent
// after the call would be missing from the count (the probe sees 0, not 1), and
// the control shows the probe does see a summary request and counts 0 when no
// notice is due.
func TestCompactionNoticeIsQueuedBeforeSummaryRequest(t *testing.T) {
	t.Run("Submit, cmp key missing", func(t *testing.T) {
		r := newRoleEnv(t, "cmp", map[string]*seqProvider{"main": summaryThenTurn(), "cmp": idleProvider(), "alt": idleProvider()})
		r.seed(8, compactionThreshold+2500)

		r.a.Submit(compactionUserText, compactNoticeKeyGetenv)
		r.settle()

		if got := r.atSummary; len(got) != 1 || got[0] != 1 {
			t.Errorf("notices delivered when the summary request arrived = %v, want [1]", got)
		}
	})
	t.Run("ManualCompact, summary does not fit cmp", func(t *testing.T) {
		r := newRoleEnv(t, "cmp", map[string]*seqProvider{"main": summaryProvider(hookUsage1), "cmp": idleProvider(), "alt": idleProvider()})
		r.infos["cmp-model"] = model.ModelInfo{ID: "cmp-model", Known: true, ContextWindow: 2000, MaxOutput: 1000}
		r.seed(6, 15000)

		requireApplied(t, r.a.ManualCompact(getenvKey))

		if got := r.atSummary; len(got) != 1 || got[0] != 1 {
			t.Errorf("notices delivered when the summary request arrived = %v, want [1]", got)
		}
	})
	t.Run("ManualCompact, compact unset (control)", func(t *testing.T) {
		r := newRoleEnv(t, "", map[string]*seqProvider{"main": summaryProvider(hookUsage1), "cmp": idleProvider(), "alt": idleProvider()})
		r.seed(6, 15000)

		requireApplied(t, r.a.ManualCompact(getenvKey))

		if got := r.atSummary; len(got) != 1 || got[0] != 0 {
			t.Errorf("notices delivered when the summary request arrived = %v, want [0]", got)
		}
	})
}

// TestManualCompactUnknownCompactEndpointCompactsOnMainWithNotice: entry point
// App.ManualCompact with [models].compact naming an endpoint that is not in the
// endpoint table (config validation refuses it at load; this reaches
// buildCompactModel's own check). The summary goes to main and the notice gives
// the reason "unknown endpoint" (amendment 109 (2)). The provider builder is not
// called for it, and the absence is paired with the summary arriving at main.
func TestManualCompactUnknownCompactEndpointCompactsOnMainWithNotice(t *testing.T) {
	r := newRoleEnv(t, "ghost", map[string]*seqProvider{"main": summaryProvider(hookUsage1), "cmp": idleProvider(), "alt": idleProvider()})
	r.seed(6, 15000)

	requireApplied(t, r.a.ManualCompact(getenvKey))

	want := "compact endpoint ghost is not usable (unknown endpoint); compacting on main"
	if notices := r.noticeTexts(); len(notices) != 1 || notices[0] != want {
		t.Errorf("notices = %q, want exactly %q", notices, want)
	}
	if sum := summaryRequests(r.provs["main"]); len(sum) != 1 {
		t.Errorf("main summary requests = %d, want 1", len(sum))
	}
	for _, name := range r.builtEndpoints() {
		if name == "ghost" {
			t.Errorf("a provider was built for the unknown endpoint; built %v", r.builtEndpoints())
		}
	}
}

// TestManualCompactFallThroughToMainKeepsMainFallback: entry point
// App.ManualCompact with [models].fallback naming alt and main's request failing
// with a rate-limit error. When the compact endpoint is passed over for main,
// because its key is missing (amendment 109 (2)) or the summary does not fit it
// (5), the summary is a request through the main model, so alt answers and one
// fallback_used event is written (amendment 109 (3)). cmp is never sent a
// request. The control is the compaction on a separate cmp endpoint in
// TestManualCompactFailureOnCompactEndpointDoesNotUseFallback, where the same
// fallback list is not tried.
func TestManualCompactFallThroughToMainKeepsMainFallback(t *testing.T) {
	for _, tc := range []struct {
		name   string
		getenv func(string) string
		cmpWin int // cmp-model's window; 0 leaves the compaction tests' window
		notice string
	}{
		{"compact key missing", compactNoticeKeyGetenv, 0, "compact endpoint cmp is not usable (no API key); compacting on main"},
		{"summary does not fit", getenvKey, 2000, "compaction does not fit cmp; compacting on main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRoleEnv(t, "cmp", map[string]*seqProvider{
				"main": {steps: []*scriptProvider{failStep()}}, "cmp": idleProvider(), "alt": summaryProvider(hookUsage1),
			})
			r.a.cfg.Models.Fallback = []string{"alt"}
			if tc.cmpWin > 0 {
				r.infos["cmp-model"] = model.ModelInfo{ID: "cmp-model", Known: true, ContextWindow: tc.cmpWin, MaxOutput: 1000}
			}
			r.seed(6, 15000)

			requireApplied(t, r.a.ManualCompact(tc.getenv))

			if n := r.provs["alt"].calls(); n != 1 {
				t.Errorf("the fallback alt received %d requests, want 1", n)
			}
			if n := r.provs["cmp"].calls(); n != 0 {
				t.Errorf("cmp received %d requests, want 0", n)
			}
			if ev := linesOf(readJSONLines(t, r.logPath()), "type", "fallback_used"); len(ev) != 1 {
				t.Errorf("fallback_used events = %v, want exactly one", ev)
			}
			if notices := r.noticeTexts(); len(notices) < 1 || notices[0] != tc.notice {
				t.Errorf("first notice = %q, want %q", notices, tc.notice)
			}
		})
	}
}

// onboardingApp is an App on the built-in endpoints (opencode and anthropic) plus
// "other", a third endpoint that is not opencode, with mainEndpoint as
// [provider].default and compact as [models].compact. Its collector expects want
// messages; its provider builder returns a fake provider.
func onboardingApp(t *testing.T, mainEndpoint, compact string, want int) (*App, *collector) {
	t.Helper()
	cfg := config.Defaults()
	cfg.Provider.Default = mainEndpoint
	cfg.Models.Compact = compact
	cfg.Provider.Endpoints["other"] = config.EndpointConfig{APIKeyEnv: "OTHER_API_KEY", Model: "claude-sonnet-5-5"}
	cfg.Session.StorageDir = t.TempDir()
	c := newCollector(want)
	a := testAppWithConfig(t, cfg, c)
	t.Cleanup(a.Close)
	a.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return provider.NewFake(), nil
	}
	return a, c
}

// TestCheckOnboardingDataFlowNoticeFollowsMainAndCompact: entry point
// App.CheckOnboarding. The OnboardingStateMsg carries ShowDataFlowNotice when the
// effective main or the usable compact endpoint is opencode (amendment 109 (8)),
// as StatusInfo does. Every case delivers one message, so a clear flag is a
// message that arrived with the flag clear: an anthropic main with an opencode
// compact (all keys present) is sent only because of the compact endpoint; the
// controls are two non-opencode endpoints, and an opencode compact whose key
// is missing (unusable, so main is the endpoint the summary goes to).
func TestCheckOnboardingDataFlowNoticeFollowsMainAndCompact(t *testing.T) {
	has := func(string) string { return "fake-key" }
	noKeys := func(string) string { return "" }
	for _, tc := range []struct {
		name          string
		main, compact string
		getenv        func(string) string
		wantNotice    bool
		wantNoKey     bool
	}{
		{"main anthropic, compact opencode", "anthropic", "opencode", has, true, false},
		{"main opencode, compact anthropic", "opencode", "anthropic", has, true, false},
		{"main anthropic, compact other, no keys (control)", "anthropic", "other", noKeys, false, true},
		{"main anthropic, compact opencode without a key (control)", "anthropic", "opencode", noKeys, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, c := onboardingApp(t, tc.main, tc.compact, 1)

			a.CheckOnboarding(tc.getenv)
			ob, ok := c.wait(t, 2*time.Second)[0].(tui.OnboardingStateMsg)

			if !ok {
				t.Fatal("first message is not an OnboardingStateMsg")
			}
			if ob.ShowDataFlowNotice != tc.wantNotice || ob.NoAPIKey != tc.wantNoKey {
				t.Errorf("ShowDataFlowNotice/NoAPIKey = %v/%v, want %v/%v", ob.ShowDataFlowNotice, ob.NoAPIKey, tc.wantNotice, tc.wantNoKey)
			}
		})
	}
}

// TestSetMainEndpointOnboardingRefreshFollowsCompact: entry point
// App.SetMainEndpoint from an opencode main to anthropic. With [models].compact
// naming opencode the refresh is an OnboardingStateMsg with ShowDataFlowNotice,
// so the notice stays; with compact unset it is an OnboardingClearMsg, so the
// notice goes (amendment 109 (8)).
func TestSetMainEndpointOnboardingRefreshFollowsCompact(t *testing.T) {
	t.Run("compact opencode keeps the notice", func(t *testing.T) {
		a, c := onboardingApp(t, "opencode", "opencode", 2)
		a.SetGetenv(getenvKey)

		if err := a.SetMainEndpoint("anthropic"); err != nil {
			t.Fatalf("SetMainEndpoint: %v", err)
		}

		ob, ok := c.wait(t, 2*time.Second)[1].(tui.OnboardingStateMsg)
		if !ok || !ob.ShowDataFlowNotice {
			t.Errorf("refresh = %#v, want an OnboardingStateMsg with ShowDataFlowNotice", ob)
		}
	})
	t.Run("compact unset clears it (control)", func(t *testing.T) {
		a, c := onboardingApp(t, "opencode", "", 2)
		a.SetGetenv(getenvKey)

		if err := a.SetMainEndpoint("anthropic"); err != nil {
			t.Fatalf("SetMainEndpoint: %v", err)
		}

		if got := c.wait(t, 2*time.Second)[1]; got != (tui.OnboardingClearMsg{}) {
			t.Errorf("refresh = %#v, want OnboardingClearMsg", got)
		}
	})
}
