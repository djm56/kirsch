package app

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
)

// fakeDiscovery answers a DiscoveryCache's requests from a table keyed by base
// URL and counts them, so no test reaches the network.
type fakeDiscovery struct {
	mu    sync.Mutex
	ids   map[string][]string // base URL -> ids
	errs  map[string]error    // base URL -> failure (wins over ids)
	calls map[string]int      // base URL -> requests made
}

// fetch is the model.DiscoveryFetch the cache is built with.
func (f *fakeDiscovery) fetch(_ context.Context, baseURL, _ string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[baseURL]++
	if err := f.errs[baseURL]; err != nil {
		return nil, err
	}
	return f.ids[baseURL], nil
}

// asked returns how many requests went to baseURL.
func (f *fakeDiscovery) asked(baseURL string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[baseURL]
}

const (
	localURL   = "http://127.0.0.1:8080/v1"
	remoteURL  = "https://remote.example/v1"
	keylessURL = "https://keyless.example/v1"
)

// newDiscoveryApp is a switchApp with three discover endpoints on top of
// mainRoleConfig: "local" (loopback, auth none, configured loc-model), "remote"
// (a remote host whose key resolves, configured rem-model) and "keyless" (a key
// that does not resolve). "chosen" and "dflt" do not discover. The App's
// DiscoveryCache fetches through the returned fake.
func newDiscoveryApp(t *testing.T, f *fakeDiscovery) *switchApp {
	t.Helper()
	s := newSwitchApp(t, -1)
	s.cfg.Provider.Endpoints["local"] = config.EndpointConfig{BaseURL: localURL, API: "openai-chat", Auth: "none", Model: "loc-model", Thinking: "off", Discover: true}
	s.cfg.Provider.Endpoints["remote"] = config.EndpointConfig{BaseURL: remoteURL, API: "openai-chat", Auth: "bearer", APIKeyEnv: "DFLT_KEY", Model: "rem-model", Thinking: "off", Discover: true}
	s.cfg.Provider.Endpoints["keyless"] = config.EndpointConfig{BaseURL: keylessURL, API: "openai-chat", Auth: "bearer", APIKeyEnv: "THIRD_KEY", Model: "k-model", Thinking: "off", Discover: true}
	s.discovery = model.NewDiscoveryCache(f.fetch)
	return s
}

// TestDiscoverChoices: entry point App.DiscoverChoices. Discovered rows come
// grouped by endpoint in name order; an endpoint's configured model is not
// repeated; a failing endpoint gives one failure and no rows while the others
// still answer; an endpoint that does not discover ("chosen") and one whose key
// does not resolve ("keyless") are never asked. Ids that are too long or hold a
// space or a control character are not offered, and the endpoint that sent them
// gets one skip with the count.
func TestDiscoverChoices(t *testing.T) {
	f := &fakeDiscovery{
		ids: map[string][]string{
			localURL: {"loc-model", "qwen-x", "bad\x1b[31m\nid", "two words", strings.Repeat("a", model.MaxDiscoveredIDBytes+1), "qwen-y"},
		},
		errs: map[string]error{remoteURL: errors.New("HTTP 502")},
	}
	s := newDiscoveryApp(t, f)

	choices, failures, skips := s.DiscoverChoices()

	wantChoices := []Choice{
		{Endpoint: "local", Model: "qwen-x", Discovered: true},
		{Endpoint: "local", Model: "qwen-y", Discovered: true},
	}
	if !reflect.DeepEqual(choices, wantChoices) {
		t.Errorf("choices = %+v, want %+v", choices, wantChoices)
	}
	if wantSkips := []DiscoverySkip{{Endpoint: "local", Count: 3}}; !reflect.DeepEqual(skips, wantSkips) {
		t.Errorf("skips = %+v, want %+v", skips, wantSkips)
	}
	wantFailures := []DiscoveryFailure{{Endpoint: "remote", Reason: "HTTP 502"}}
	if !reflect.DeepEqual(failures, wantFailures) {
		t.Errorf("failures = %+v, want %+v", failures, wantFailures)
	}
	if n := f.asked(keylessURL); n != 0 {
		t.Errorf("the endpoint with no key was asked %d times, want 0", n)
	}
	if n := f.asked(localURL); n != 1 {
		t.Errorf("local was asked %d times, want 1", n)
	}
}

// TestDiscoverChoicesIsCached: entry point App.DiscoverChoices called twice. A
// success is asked once for the run; a failure is not stored, so the next call
// asks again and gets the answer once the server is up.
func TestDiscoverChoicesIsCached(t *testing.T) {
	f := &fakeDiscovery{
		ids:  map[string][]string{localURL: {"qwen-x"}},
		errs: map[string]error{remoteURL: errors.New("connection refused")},
	}
	s := newDiscoveryApp(t, f)

	s.DiscoverChoices()
	f.mu.Lock()
	delete(f.errs, remoteURL)
	f.ids[remoteURL] = []string{"rem-two"}
	f.mu.Unlock()
	choices, failures, _ := s.DiscoverChoices()

	if len(failures) != 0 {
		t.Errorf("failures after the server came up = %+v, want none", failures)
	}
	if len(choices) != 2 || choices[1].Endpoint != "remote" || choices[1].Model != "rem-two" {
		t.Errorf("choices = %+v, want local/qwen-x and remote/rem-two", choices)
	}
	if n := f.asked(localURL); n != 1 {
		t.Errorf("local was asked %d times across two calls, want 1 (cached)", n)
	}
	if n := f.asked(remoteURL); n != 2 {
		t.Errorf("remote was asked %d times, want 2 (a failure is retried)", n)
	}
}

// TestFailedDiscoveryLeavesConfiguredChoices: entry points App.ModelChoices and
// App.DiscoverChoices. When every discover endpoint fails, the configured rows
// are the same as before and each is still accepted by SetMainEndpoint.
func TestFailedDiscoveryLeavesConfiguredChoices(t *testing.T) {
	f := &fakeDiscovery{errs: map[string]error{localURL: errors.New("down"), remoteURL: errors.New("down")}}
	s := newDiscoveryApp(t, f)
	before := s.ModelChoices()

	choices, failures, _ := s.DiscoverChoices()

	if len(choices) != 0 || len(failures) != 2 {
		t.Fatalf("choices = %+v, failures = %+v, want none and two", choices, failures)
	}
	if after := s.ModelChoices(); !reflect.DeepEqual(after, before) {
		t.Errorf("configured choices changed: %+v, was %+v", after, before)
	}
	for _, c := range before {
		if c.Discovered {
			t.Errorf("configured choice %+v is marked discovered", c)
		}
	}
	if err := s.SetMainEndpoint("local"); err != nil {
		t.Errorf("SetMainEndpoint(local) after a failed discovery: %v", err)
	}
}

// TestSetMainModelDrivesEveryReader: entry points App.SetMainModel, App.Submit,
// App.GetActiveModel, App.ActiveModelInfo, App.StatusInfo, the ModelChangedMsg
// builder and the onboarding refresh. After choosing local/qwen-x each reads
// qwen-x, while the endpoint's configured model is still loc-model. The
// compaction summary route is covered by TestManualCompactUsesDiscoveredModel,
// and usage pricing by TestDiscoveredModelUsageIsPricedByEndpoint.
func TestSetMainModelDrivesEveryReader(t *testing.T) {
	s := newDiscoveryApp(t, &fakeDiscovery{})
	if err := s.SetMainModel("local", "qwen-x"); err != nil {
		t.Fatalf("SetMainModel: %v", err)
	}
	if got := s.mainEndpoint(); got != "local" {
		t.Fatalf("main endpoint = %q, want local", got)
	}

	t.Run("activeModel", func(t *testing.T) {
		pm, ok := s.GetActiveModel(switchKeys).(*providerModel)
		if !ok || pm.model != "qwen-x" {
			t.Errorf("GetActiveModel = %+v, want a model qwen-x", pm)
		}
	})
	t.Run("ActiveModelInfo", func(t *testing.T) {
		if got := s.ActiveModelInfo(); got.Endpoint != "local" || got.Model != "qwen-x" {
			t.Errorf("ActiveModelInfo = %+v, want local / qwen-x", got)
		}
	})
	t.Run("StatusInfo compact role on main", func(t *testing.T) {
		got := s.StatusInfo(switchKeys)
		if got.Endpoint != "local" || got.CompactEndpoint != "local" || got.CompactModel != "qwen-x" {
			t.Errorf("StatusInfo = endpoint %q compact %q/%q, want local and local/qwen-x", got.Endpoint, got.CompactEndpoint, got.CompactModel)
		}
	})
	t.Run("modelChangedMsg", func(t *testing.T) {
		msg := s.modelChangedMsg("local")
		if msg.Endpoint != "local" || msg.Model != "qwen-x" {
			t.Errorf("modelChangedMsg = %+v, want local / qwen-x", msg)
		}
	})
	t.Run("onboarding", func(t *testing.T) {
		msg, _, ok := s.onboardingFor("local", switchKeys)
		if !ok || !msg.UnknownModel {
			t.Errorf("onboardingFor(local) = %+v, ok %v; want UnknownModel (qwen-x is not in the catalog)", msg, ok)
		}
	})
	t.Run("Submit request", func(t *testing.T) {
		s.Submit("hello", switchKeys)
		waitTurnsIdle(t, s.App)
		reqs := s.fake.Requests()
		if len(reqs) != 1 || reqs[0].Model != "qwen-x" {
			t.Errorf("requests = %+v, want one for qwen-x", reqs)
		}
	})
	t.Run("config is not written", func(t *testing.T) {
		if got := s.cfg.Provider.Endpoints["local"].Model; got != "loc-model" {
			t.Errorf("configured model = %q, want loc-model", got)
		}
	})
}

// TestManualCompactUsesDiscoveredModel: entry points App.SetMainModel and
// App.ManualCompact over a seeded history. The summary request carries the
// discovered id (qwen-x), not the endpoint's configured model, and sizes its
// max_tokens from the discovered id's figures (the modelInfo seam gives the two
// ids different MaxOutput values). A ManualCompact that read the configured model
// would send loc-model with 99 tokens.
func TestManualCompactUsesDiscoveredModel(t *testing.T) {
	s := newDiscoveryApp(t, &fakeDiscovery{})
	rows := map[string]model.ModelInfo{
		"loc-model": {ID: "loc-model", Known: true, ContextWindow: 30000, MaxOutput: 99},
		"qwen-x":    {ID: "qwen-x", Known: true, ContextWindow: 30000, MaxOutput: 1234},
	}
	s.modelInfo = func(id string) model.ModelInfo {
		if r, ok := rows[id]; ok {
			return r
		}
		t.Errorf("modelInfo called for unexpected model %q", id)
		return model.ModelInfo{ID: id}
	}
	fake := provider.NewFake(provider.Turn{Text: compactionSummary, Usage: summaryUsage})
	s.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return fake, nil
	}
	s.StartSession(getenvKey)
	if err := s.SetMainModel("local", "qwen-x"); err != nil {
		t.Fatal(err)
	}
	e := &compactionEnv{t: t, a: s.App, c: s.c, fake: fake, model: "qwen-x"}
	e.seed(6, 15000)

	if msg := s.ManualCompact(getenvKey); msg.Outcome != tui.ManualCompactApplied {
		t.Fatalf("ManualCompact outcome = %#v, want applied", msg)
	}
	reqs := fake.Requests()
	if len(reqs) != 1 {
		t.Fatalf("provider received %d requests, want 1 (the summary call)", len(reqs))
	}
	if reqs[0].Model != "qwen-x" {
		t.Errorf("summary request model = %q, want qwen-x", reqs[0].Model)
	}
	if reqs[0].MaxTokens != 1234 {
		t.Errorf("summary request max_tokens = %d, want 1234 (qwen-x's MaxOutput)", reqs[0].MaxTokens)
	}
}

// TestDiscoveredModelUsageIsPricedByEndpoint: entry points App.SetMainModel and
// App.Submit, through the turn's usage event (adaptTurnEvent, recordUsage, with
// the model id providerModel.AnsweredModel gives). A call answered by a discovered
// id the catalog lacks reports cost state "flat" on a loopback endpoint and
// "unknown" on a remote one (O34), and is not a known catalog model on either.
func TestDiscoveredModelUsageIsPricedByEndpoint(t *testing.T) {
	for _, tc := range []struct{ name, endpoint, state string }{
		{"loopback", "local", "flat"},
		{"remote", "remote", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newDiscoveryApp(t, &fakeDiscovery{})
			fake := provider.NewFake(provider.Turn{Text: "ok", Usage: summaryUsage})
			s.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
				return fake, nil
			}
			if err := s.SetMainModel(tc.endpoint, "qwen-x"); err != nil {
				t.Fatal(err)
			}
			s.Submit("hello", getenvKey)
			waitTurnsIdle(t, s.App)

			var got *tui.SessionUsageMsg
			for deadline := time.Now().Add(3 * time.Second); got == nil && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				got = findMsg[tui.SessionUsageMsg](s.c.snapshot())
			}
			if got == nil {
				t.Fatal("no SessionUsageMsg after the turn")
			}
			if got.CostState != tc.state || got.ModelKnown {
				t.Errorf("SessionUsageMsg = {state %q known %v}, want {%q false}", got.CostState, got.ModelKnown, tc.state)
			}
			if got.TokensIn != summaryUsage.InputTokens {
				t.Errorf("TokensIn = %d, want %d: the usage event was not recorded", got.TokensIn, summaryUsage.InputTokens)
			}
			s.storeMu.Lock()
			cost := s.sessionCostUSD
			s.storeMu.Unlock()
			if cost != 0 {
				t.Errorf("session cost = %v, want 0 (flat or unpriced)", cost)
			}
		})
	}
}

// TestSetMainModelPricing: entry point App.SetMainModel, read through
// App.lookupModel (the route every price and limit lookup of the main model
// takes). An id the catalog does not hold is priced flat on a loopback endpoint
// and unknown on a remote one (O34); an id the catalog knows uses its catalog
// row on either.
func TestSetMainModelPricing(t *testing.T) {
	known := model.Embedded().Lookup("claude-sonnet-5-5")
	if !known.Known {
		t.Fatal("control: claude-sonnet-5-5 is not in the embedded catalog")
	}
	for _, tc := range []struct {
		name     string
		endpoint string
		id       string
		pricing  model.Pricing
		known    bool
	}{
		{"loopback, unknown id", "local", "qwen-x", model.PricingFlat, false},
		{"remote, unknown id", "remote", "qwen-x", model.PricingUnknown, false},
		{"remote, catalog id", "remote", "claude-sonnet-5-5", known.Pricing, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newDiscoveryApp(t, &fakeDiscovery{})
			if err := s.SetMainModel(tc.endpoint, tc.id); err != nil {
				t.Fatal(err)
			}
			got := s.lookupModel(tc.id)
			if got.Pricing != tc.pricing || got.Known != tc.known {
				t.Errorf("lookupModel(%q) = pricing %v known %v, want %v / %v", tc.id, got.Pricing, got.Known, tc.pricing, tc.known)
			}
			if again := s.modelInfo(tc.id); again.Pricing != tc.pricing {
				t.Errorf("modelInfo(%q).Pricing = %v, want %v", tc.id, again.Pricing, tc.pricing)
			}
		})
	}
}

// TestSetMainModelRecordsAndRestores: entry points App.SetMainModel,
// recordMainChoice (through NewSession) and App.ResumeLastSession
// (restoreMainChoice). The model_changed event carries the chosen model id; a
// new session records it again; resuming a log whose last event names a
// discovered model restores that model, and an event with the endpoint's
// configured model restores the configured one.
func TestSetMainModelRecordsAndRestores(t *testing.T) {
	t.Run("record", func(t *testing.T) {
		s := newDiscoveryApp(t, &fakeDiscovery{})
		if err := s.StartNewSession(); err != nil {
			t.Fatal(err)
		}
		if err := s.SetMainModel("local", "qwen-x"); err != nil {
			t.Fatal(err)
		}
		got := modelChangedLines(liveLog(t, s.App))
		want := map[string]any{"v": float64(1), "type": "model_changed", "endpoint": "local", "model": "qwen-x", "discovered": true}
		if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Fatalf("model_changed lines = %v, want [%v]", got, want)
		}
		if err := s.NewSession(switchKeys); err != nil {
			t.Fatal(err)
		}
		got = modelChangedLines(liveLog(t, s.App))
		if len(got) != 1 || got[0]["endpoint"] != "local" || got[0]["model"] != "qwen-x" || got[0]["discovered"] != true {
			t.Errorf("the new session's model_changed lines = %v, want one for local/qwen-x flagged discovered", got)
		}
	})
	t.Run("restore a discovered model", func(t *testing.T) {
		s := newDiscoveryApp(t, &fakeDiscovery{})
		writeModelLogEntries(t, s.App, modelLogEntry{endpoint: "local", model: "qwen-x", discovered: true})
		if err := s.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		if got := s.ActiveModelInfo(); got.Endpoint != "local" || got.Model != "qwen-x" {
			t.Errorf("after resume ActiveModelInfo = %+v, want local / qwen-x", got)
		}
	})
	t.Run("restore the configured model", func(t *testing.T) {
		s := newDiscoveryApp(t, &fakeDiscovery{})
		writeModelLog(t, s.App, [2]string{"local", "loc-model"})
		if err := s.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		if got := s.ActiveModelInfo(); got.Endpoint != "local" || got.Model != "loc-model" {
			t.Errorf("after resume ActiveModelInfo = %+v, want local / loc-model", got)
		}
		if s.mainModel != "" {
			t.Errorf("mainModel = %q, want none for the configured model", s.mainModel)
		}
	})
	t.Run("a model on an endpoint that does not discover is not restored", func(t *testing.T) {
		s := newDiscoveryApp(t, &fakeDiscovery{})
		writeModelLog(t, s.App, [2]string{"chosen", "old-config-model"})
		if err := s.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		if got := s.ActiveModelInfo(); got.Endpoint != "chosen" || got.Model != "claude-sonnet-5-5" {
			t.Errorf("after resume ActiveModelInfo = %+v, want chosen / its configured model", got)
		}
	})
}

// TestResumeDoesNotUndoAConfigEdit: entry points App.SetMainModel,
// App.ResumeLastSession (restoreMainChoice). The configured model of a discover
// endpoint is picked and recorded; the operator then edits that endpoint's model
// in the config; resume runs the new configured model with no override. Controls:
// the same log read as a discovered pick (flag set) does restore its override, and
// a flagless line from an older Kirsch whose model differs from the configured one
// is not restored.
func TestResumeDoesNotUndoAConfigEdit(t *testing.T) {
	t.Run("configured pick, then a config edit", func(t *testing.T) {
		s := newDiscoveryApp(t, &fakeDiscovery{})
		if err := s.StartNewSession(); err != nil {
			t.Fatal(err)
		}
		if err := s.SetMainModel("local", "qwen-x"); err != nil {
			t.Fatal(err)
		}
		// Back to the configured row: records loc-model with no flag.
		if err := s.SetMainEndpoint("local"); err != nil {
			t.Fatal(err)
		}
		lines := modelChangedLines(liveLog(t, s.App))
		last := lines[len(lines)-1]
		if last["model"] != "loc-model" || last["discovered"] != nil {
			t.Fatalf("last model_changed = %v, want loc-model with no discovered key", last)
		}

		// The live log is still open, so the line it holds is replayed into a
		// second App's last session, whose config then has the model edited.
		recorded := modelLogEntry{endpoint: last["endpoint"].(string), model: last["model"].(string), discovered: last["discovered"] == true}
		s2 := newDiscoveryApp(t, &fakeDiscovery{})
		ep := s2.cfg.Provider.Endpoints["local"]
		ep.Model = "loc-model-2"
		s2.cfg.Provider.Endpoints["local"] = ep
		writeModelLogEntries(t, s2.App, recorded)
		s = s2

		if err := s.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		if got := s.ActiveModelInfo(); got.Endpoint != "local" || got.Model != "loc-model-2" {
			t.Errorf("after resume ActiveModelInfo = %+v, want local / loc-model-2", got)
		}
		if s.mainModel != "" {
			t.Errorf("mainModel = %q, want no override", s.mainModel)
		}
	})
	t.Run("flagless line from an older version", func(t *testing.T) {
		s := newDiscoveryApp(t, &fakeDiscovery{})
		writeModelLog(t, s.App, [2]string{"local", "qwen-x"})
		if err := s.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		if got := s.ActiveModelInfo(); got.Endpoint != "local" || got.Model != "loc-model" || s.mainModel != "" {
			t.Errorf("after resume ActiveModelInfo = %+v, override %q; want local / loc-model, none", got, s.mainModel)
		}
	})
	t.Run("flagged pick on an endpoint that stopped discovering", func(t *testing.T) {
		s := newDiscoveryApp(t, &fakeDiscovery{})
		ep := s.cfg.Provider.Endpoints["local"]
		ep.Discover = false
		s.cfg.Provider.Endpoints["local"] = ep
		writeModelLogEntries(t, s.App, modelLogEntry{endpoint: "local", model: "qwen-x", discovered: true})
		if err := s.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		if got := s.ActiveModelInfo(); got.Model != "loc-model" || s.mainModel != "" {
			t.Errorf("after resume ActiveModelInfo = %+v, override %q; want loc-model, none", got, s.mainModel)
		}
	})
}

// TestChoosingAConfiguredRowClearsTheModel: entry points App.SetMainModel,
// App.SetMainEndpoint and App.ModelChoices. With a discovered model in use,
// naming the same endpoint (SetMainEndpoint) is a change back to its configured
// model and is recorded; naming another endpoint clears it too. ModelChoices
// marks the discovered row current while it is in use, and the configured row
// after.
func TestChoosingAConfiguredRowClearsTheModel(t *testing.T) {
	s := newDiscoveryApp(t, &fakeDiscovery{})
	if err := s.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMainModel("local", "qwen-x"); err != nil {
		t.Fatal(err)
	}

	var current []Choice
	for _, c := range s.ModelChoices() {
		if c.Current {
			current = append(current, c)
		}
	}
	if want := []Choice{{Endpoint: "local", Model: "qwen-x", Current: true, Discovered: true}}; !reflect.DeepEqual(current, want) {
		t.Errorf("current rows while qwen-x runs = %+v, want %+v", current, want)
	}

	if err := s.SetMainEndpoint("local"); err != nil {
		t.Fatal(err)
	}
	if got := s.ActiveModelInfo(); got.Model != "loc-model" {
		t.Errorf("after choosing local's configured row the model is %q, want loc-model", got.Model)
	}
	got := modelChangedLines(liveLog(t, s.App))
	if len(got) != 2 || got[1]["model"] != "loc-model" {
		t.Errorf("model_changed lines = %v, want a second one for loc-model", got)
	}
	for _, c := range s.ModelChoices() {
		if c.Discovered {
			t.Errorf("ModelChoices lists %+v as discovered after the override was cleared", c)
		}
		if c.Current && (c.Endpoint != "local" || c.Model != "loc-model") {
			t.Errorf("current row = %+v, want local/loc-model", c)
		}
	}

	// Another endpoint's configured row clears it as well.
	if err := s.SetMainModel("local", "qwen-y"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMainEndpoint("chosen"); err != nil {
		t.Fatal(err)
	}
	if s.mainModel != "" || s.mainEndpoint() != "chosen" {
		t.Errorf("main = %q with model override %q, want chosen with none", s.mainEndpoint(), s.mainModel)
	}
}

// TestSetMainModelIsANoOpWhenInUse: entry point App.SetMainModel. Choosing the
// endpoint and model already in use writes no event, and an id equal to the
// endpoint's configured model is the configured choice.
func TestSetMainModelIsANoOpWhenInUse(t *testing.T) {
	s := newDiscoveryApp(t, &fakeDiscovery{})
	if err := s.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := s.SetMainModel("local", "qwen-x"); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(modelChangedLines(liveLog(t, s.App))); n != 1 {
		t.Errorf("two identical choices wrote %d model_changed lines, want 1", n)
	}
	if err := s.SetMainModel("local", "loc-model"); err != nil {
		t.Fatal(err)
	}
	if s.mainModel != "" {
		t.Errorf("the configured id left a model override %q", s.mainModel)
	}
}

// TestSetMainModelRefusals: entry point App.SetMainModel. An empty id, an
// unknown endpoint and an endpoint that does not discover are refused and change
// nothing; the busy and key refusals are SetMainEndpoint's.
func TestSetMainModelRefusals(t *testing.T) {
	s := newDiscoveryApp(t, &fakeDiscovery{})
	for _, tc := range []struct{ endpoint, id, want string }{
		{"local", "", "no model named"},
		{"nope", "m", `unknown endpoint "nope"`},
		{"chosen", "m", `endpoint "chosen" does not discover models (discover = true)`},
		{"keyless", "m", `no API key for endpoint "keyless" (set KIRSCH_THIRD_KEY or THIRD_KEY)`},
	} {
		if err := s.SetMainModel(tc.endpoint, tc.id); err == nil || err.Error() != tc.want {
			t.Errorf("SetMainModel(%q, %q) error = %v, want %q", tc.endpoint, tc.id, err, tc.want)
		}
	}
	if got := s.mainEndpoint(); got != "dflt" || s.mainModel != "" {
		t.Errorf("after the refusals main = %q, model override %q; want dflt and none", got, s.mainModel)
	}

	s.mu.Lock()
	s.compacting = true
	s.mu.Unlock()
	if err := s.SetMainModel("local", "qwen-x"); err != ErrModelSwitchBusy {
		t.Errorf("during a compaction: error = %v, want ErrModelSwitchBusy", err)
	}
	if s.mainModel != "" {
		t.Errorf("a refused switch left model override %q", s.mainModel)
	}
}

// TestSetMainModelFallbackKeepsItsOwnModel: entry points App.SetMainModel and
// App.GetActiveModel. The fallback entry is another endpoint, so it keeps its
// configured model; the main model runs the discovered one.
func TestSetMainModelFallbackKeepsItsOwnModel(t *testing.T) {
	s := newDiscoveryApp(t, &fakeDiscovery{})
	s.cfg.Models.Fallback = []string{"chosen"}
	if err := s.SetMainModel("local", "qwen-x"); err != nil {
		t.Fatal(err)
	}
	pm, ok := s.GetActiveModel(switchKeys).(*providerModel)
	if !ok || pm.fallback == nil {
		t.Fatalf("GetActiveModel = %v, want a model with a fallback", pm)
	}
	if pm.model != "qwen-x" || pm.fallback.endpoint != "chosen" || pm.fallback.model != "claude-sonnet-5-5" {
		t.Errorf("main model %q, fallback %q/%q; want qwen-x and chosen/claude-sonnet-5-5", pm.model, pm.fallback.endpoint, pm.fallback.model)
	}
}

// TestSetMainModelSendsTheModelToTheTUI: entry point App.SetMainModel. The
// ModelChangedMsg it sends names the chosen model and is followed by the
// onboarding refresh.
func TestSetMainModelSendsTheModelToTheTUI(t *testing.T) {
	s := newDiscoveryApp(t, &fakeDiscovery{})
	s.c = newCollector(2)
	s.sendFn = s.c.send
	if err := s.SetMainModel("local", "qwen-x"); err != nil {
		t.Fatal(err)
	}
	msgs := s.c.wait(t, 2*time.Second)
	msg, ok := msgs[0].(tui.ModelChangedMsg)
	if !ok || msg.Endpoint != "local" || msg.Model != "qwen-x" || msg.ContextWindow == 0 {
		t.Errorf("first message = %+v, want a ModelChangedMsg for local/qwen-x with a window", msgs[0])
	}
}
