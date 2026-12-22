package app

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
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
// does not resolve ("keyless") are never asked.
func TestDiscoverChoices(t *testing.T) {
	f := &fakeDiscovery{
		ids: map[string][]string{
			localURL: {"loc-model", "qwen-x", "bad\x1b[31m\nid"},
		},
		errs: map[string]error{remoteURL: errors.New("HTTP 502")},
	}
	s := newDiscoveryApp(t, f)

	choices, failures := s.DiscoverChoices()

	wantChoices := []Choice{
		{Endpoint: "local", Model: "qwen-x", Discovered: true},
		{Endpoint: "local", Model: "bad\x1b[31m\nid", Discovered: true},
	}
	if !reflect.DeepEqual(choices, wantChoices) {
		t.Errorf("choices = %+v, want %+v", choices, wantChoices)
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
	choices, failures := s.DiscoverChoices()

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

	choices, failures := s.DiscoverChoices()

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
// App.GetActiveModel, App.ActiveModelInfo, App.StatusInfo, App.ManualCompact's
// summary route (resolveCompaction on main), the ModelChangedMsg builder and the
// onboarding refresh. After choosing local/qwen-x each reads qwen-x, while the
// endpoint's configured model is still loc-model.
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
	t.Run("Submit request and compaction target", func(t *testing.T) {
		s.Submit("hello", switchKeys)
		waitTurnsIdle(t, s.App)
		reqs := s.fake.Requests()
		if len(reqs) != 1 || reqs[0].Model != "qwen-x" {
			t.Errorf("requests = %+v, want one for qwen-x", reqs)
		}
		target := s.resolveCompaction(switchKeys, nil, "qwen-x", s.conv)
		if target.modelID != "qwen-x" {
			t.Errorf("compaction on main uses %q, want qwen-x", target.modelID)
		}
	})
	t.Run("config is not written", func(t *testing.T) {
		if got := s.cfg.Provider.Endpoints["local"].Model; got != "loc-model" {
			t.Errorf("configured model = %q, want loc-model", got)
		}
	})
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
		want := map[string]any{"v": float64(1), "type": "model_changed", "endpoint": "local", "model": "qwen-x"}
		if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Fatalf("model_changed lines = %v, want [%v]", got, want)
		}
		if err := s.NewSession(switchKeys); err != nil {
			t.Fatal(err)
		}
		got = modelChangedLines(liveLog(t, s.App))
		if len(got) != 1 || got[0]["endpoint"] != "local" || got[0]["model"] != "qwen-x" {
			t.Errorf("the new session's model_changed lines = %v, want one for local/qwen-x", got)
		}
	})
	t.Run("restore a discovered model", func(t *testing.T) {
		s := newDiscoveryApp(t, &fakeDiscovery{})
		writeModelLog(t, s.App, [2]string{"local", "qwen-x"})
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
