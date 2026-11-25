package app

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
)

// TestMainRoleSelectsActiveEndpoint: with [models].main naming an endpoint
// other than provider.default, ActiveModelInfo (called directly) reports that
// endpoint's model. The same config without [models] is the control and reports
// provider.default's model.
func TestMainRoleSelectsActiveEndpoint(t *testing.T) {
	cfg := config.Defaults()
	cfg.Session.StorageDir = t.TempDir() + "/sessions"
	if cfg.Provider.Default != "opencode" {
		t.Fatal("control: expected the built-in default to be opencode")
	}
	defaultWindow := model.Embedded().Lookup(cfg.Provider.Endpoints["opencode"].Model).ContextWindow
	otherModel := cfg.Provider.Endpoints["anthropic"].Model
	otherWindow := model.Embedded().Lookup(otherModel).ContextWindow
	if defaultWindow == otherWindow {
		t.Fatal("control: the two endpoints' models have the same window, so the test could not tell them apart")
	}

	a := testAppWithConfig(t, cfg, newCollector(-1))
	defer a.Close()
	if got := a.ActiveModelInfo(); got.Model != cfg.Provider.Endpoints["opencode"].Model || got.ContextWindow != defaultWindow {
		t.Errorf("without [models]: ActiveModelInfo = %+v, want the provider.default model", got)
	}

	cfg.Models.Main = "anthropic"
	b := testAppWithConfig(t, cfg, newCollector(-1))
	defer b.Close()
	if got := b.ActiveModelInfo(); got.Model != otherModel || got.ContextWindow != otherWindow {
		t.Errorf("with [models].main: ActiveModelInfo = %+v, want model %q window %d", got, otherModel, otherWindow)
	}
}

// mainRoleCase is one side of a main-role test: whether [models].main is set,
// and the endpoint, model and key variable the entry point must then use.
type mainRoleCase struct {
	name              string
	withMain          bool
	endpoint, modelID string
	apiKeyEnv         string
}

// mainRoleCases: the first case is the control (no [models].main, so
// provider.default "dflt" is used); the second sets [models].main to "chosen".
// The two endpoints differ in name, model and key variable, so each assertion
// tells them apart.
var mainRoleCases = []mainRoleCase{
	{"provider.default (control)", false, "dflt", "minimax-m3", "DFLT_KEY"},
	{"models.main", true, "chosen", "claude-sonnet-5-5", "CHOSEN_KEY"},
}

// mainRoleConfig returns a config with endpoints "dflt" (provider.default) and
// "chosen". With withMain, [models].main names "chosen".
func mainRoleConfig(withMain bool) config.Config {
	cfg := config.Config{
		Provider: config.ProviderConfig{
			Default: "dflt",
			Endpoints: map[string]config.EndpointConfig{
				"dflt":   {BaseURL: "https://dflt.example", Auth: "x-api-key", APIKeyEnv: "DFLT_KEY", Model: "minimax-m3", Thinking: "off"},
				"chosen": {BaseURL: "https://chosen.example", Auth: "bearer", APIKeyEnv: "CHOSEN_KEY", Model: "claude-sonnet-5-5", Thinking: "off"},
			},
		},
	}
	if withMain {
		cfg.Models.Main = "chosen"
	}
	return cfg
}

// recordingBuilder returns a provider builder that stores the endpoint name it
// is called with in *got and returns fake.
func recordingBuilder(got *string, fake provider.Provider) providerBuilder {
	return func(endpoint string, _ config.EndpointConfig, _, _, _ string, _ *telemetry.Logger) (provider.Provider, error) {
		*got = endpoint
		return fake, nil
	}
}

// TestSubmitUsesMainEndpoint: entry point App.Submit. With [models].main set,
// Submit builds its provider for that endpoint and the request it sends
// carries that endpoint's model; the control without [models] uses
// provider.default. This is the site that decides where the user's
// conversation is sent (ADR 0008).
func TestSubmitUsesMainEndpoint(t *testing.T) {
	for _, tc := range mainRoleCases {
		t.Run(tc.name, func(t *testing.T) {
			c := newCollector(5) // Budget, Delta, Usage, SessionUsage, Complete
			a := testAppWithConfig(t, mainRoleConfig(tc.withMain), c)
			defer a.Close()
			fake := provider.NewFake(provider.Turn{Text: "h"})
			var built string
			a.providerBuilder = recordingBuilder(&built, fake)

			a.Submit("hello", func(string) string { return "k" })
			c.wait(t, 2*time.Second)

			if built != tc.endpoint {
				t.Errorf("provider built for endpoint %q, want %q", built, tc.endpoint)
			}
			reqs := fake.Requests()
			if len(reqs) != 1 {
				t.Fatalf("provider received %d requests, want 1", len(reqs))
			}
			if reqs[0].Model != tc.modelID {
				t.Errorf("request model = %q, want %q", reqs[0].Model, tc.modelID)
			}
		})
	}
}

// TestGetActiveModelUsesMainEndpoint: entry point App.GetActiveModel, which
// ManualCompact also calls. With [models].main set, the provider is built for
// that endpoint and the returned providerModel carries its model.
func TestGetActiveModelUsesMainEndpoint(t *testing.T) {
	for _, tc := range mainRoleCases {
		t.Run(tc.name, func(t *testing.T) {
			a := testAppWithConfig(t, mainRoleConfig(tc.withMain), newCollector(-1))
			defer a.Close()
			var built string
			a.providerBuilder = recordingBuilder(&built, provider.NewFake())

			m := a.GetActiveModel(func(string) string { return "k" })
			pm, ok := m.(*providerModel)
			if !ok {
				t.Fatalf("GetActiveModel returned %T, want *providerModel", m)
			}
			if built != tc.endpoint {
				t.Errorf("provider built for endpoint %q, want %q", built, tc.endpoint)
			}
			if pm.model != tc.modelID {
				t.Errorf("providerModel.model = %q, want %q", pm.model, tc.modelID)
			}
		})
	}
}

// TestStatusInfoUsesMainEndpoint: entry point App.StatusInfo. With
// [models].main set, /status names that endpoint and its base URL host.
func TestStatusInfoUsesMainEndpoint(t *testing.T) {
	for _, tc := range mainRoleCases {
		t.Run(tc.name, func(t *testing.T) {
			a := testAppWithConfig(t, mainRoleConfig(tc.withMain), newCollector(-1))
			defer a.Close()

			got := a.StatusInfo(func(string) string { return "" })
			if got.Endpoint != tc.endpoint {
				t.Errorf("StatusInfo Endpoint = %q, want %q", got.Endpoint, tc.endpoint)
			}
			if want := tc.endpoint + ".example"; got.BaseURLHost != want {
				t.Errorf("StatusInfo BaseURLHost = %q, want %q", got.BaseURLHost, want)
			}
		})
	}
}

// TestCheckOnboardingUsesMainEndpoint: entry point App.CheckOnboarding. With no
// key in the environment, the onboarding message names the [models].main
// endpoint and its key variables when that is set.
func TestCheckOnboardingUsesMainEndpoint(t *testing.T) {
	for _, tc := range mainRoleCases {
		t.Run(tc.name, func(t *testing.T) {
			c := newCollector(1)
			a := testAppWithConfig(t, mainRoleConfig(tc.withMain), c)
			defer a.Close()

			a.CheckOnboarding(func(string) string { return "" })
			msgs := c.wait(t, 2*time.Second)
			ob, ok := msgs[0].(tui.OnboardingStateMsg)
			if !ok {
				t.Fatalf("got %T, want OnboardingStateMsg", msgs[0])
			}
			if ob.Endpoint != tc.endpoint {
				t.Errorf("Endpoint = %q, want %q", ob.Endpoint, tc.endpoint)
			}
			if want := [2]string{"KIRSCH_" + tc.apiKeyEnv, tc.apiKeyEnv}; ob.KeyVars != want {
				t.Errorf("KeyVars = %v, want %v", ob.KeyVars, want)
			}
		})
	}
}

// compactRoleCase is one side of TestManualCompactUsesMainEndpoint: whether
// [models].main is set, and the model ManualCompact must then size, send and
// price the summary call with.
type compactRoleCase struct {
	name     string
	withMain bool
	modelID  string
}

// TestManualCompactUsesMainEndpoint: entry point App.ManualCompact (the
// /compact callback), over a seeded history on config.Defaults(). The built-in
// provider.default is "opencode" (minimax-m3); [models].main, when set, names
// "anthropic" (claude-sonnet-5-5). The modelInfo seam gives the two models
// different MaxOutput and ContextWindow figures, both under outputReserve, and
// the embedded catalog prices them at different rates. With [models].main set
// the summary request carries the main endpoint's model and its MaxOutput as
// max_tokens, usage.json and the session cost are priced at that model's rates,
// and the window stored for /status is that model's. The case without
// [models].main is the control and gets provider.default's figures.
func TestManualCompactUsesMainEndpoint(t *testing.T) {
	rows := map[string]model.ModelInfo{
		"minimax-m3":        {ID: "minimax-m3", Known: true, ContextWindow: 40000, MaxOutput: 1000},
		"claude-sonnet-5-5": {ID: "claude-sonnet-5-5", Known: true, ContextWindow: 30000, MaxOutput: 2000},
	}
	for _, tc := range []compactRoleCase{
		{"provider.default (control)", false, "minimax-m3"},
		{"models.main", true, "claude-sonnet-5-5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := config.Defaults()
			cfg.Session.StorageDir = filepath.Join(dir, "sessions")
			if cfg.Provider.Endpoints[cfg.Provider.Default].Model != "minimax-m3" {
				t.Fatal("control: expected the built-in default endpoint's model to be minimax-m3")
			}
			if tc.withMain {
				cfg.Models.Main = "anthropic"
			}
			c := newCollector(-1)
			a := testAppWithConfig(t, cfg, c)
			t.Cleanup(a.Close)
			a.modelInfo = func(id string) model.ModelInfo {
				if r, ok := rows[id]; ok {
					return r
				}
				t.Errorf("modelInfo called for unexpected model %q", id)
				return model.ModelInfo{ID: id}
			}
			fake := provider.NewFake(provider.Turn{Text: compactionSummary, Usage: summaryUsage})
			a.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
				return fake, nil
			}
			a.StartSession(getenvKey)
			e := &compactionEnv{t: t, a: a, c: c, fake: fake, dir: dir, model: tc.modelID}
			e.seed(6, 15000)

			msg := a.ManualCompact(getenvKey)
			if msg.Outcome != tui.ManualCompactApplied {
				t.Fatalf("ManualCompact outcome = %#v, want applied", msg)
			}

			reqs := fake.Requests()
			if len(reqs) != 1 {
				t.Fatalf("provider received %d requests, want 1 (the summary call)", len(reqs))
			}
			// Cross-check only: GetActiveModel picks the model and
			// TestGetActiveModelUsesMainEndpoint owns that assertion.
			if reqs[0].Model != tc.modelID {
				t.Errorf("summary request model = %q, want %q", reqs[0].Model, tc.modelID)
			}
			if want := min(rows[tc.modelID].MaxOutput, outputReserve); reqs[0].MaxTokens != want {
				t.Errorf("summary request max_tokens = %d, want %d (MaxOutput of %s)", reqs[0].MaxTokens, want, tc.modelID)
			}

			wantCost, ok := a.catalog.Lookup(tc.modelID).Cost(
				int64(summaryUsage.InputTokens), int64(summaryUsage.OutputTokens),
				int64(summaryUsage.CacheReadTokens), int64(summaryUsage.CacheWriteTokens))
			if !ok {
				t.Fatalf("control: the catalog has no per-token price for %s", tc.modelID)
			}
			other := "claude-sonnet-5-5"
			if tc.modelID == other {
				other = "minimax-m3"
			}
			otherCost, _ := a.catalog.Lookup(other).Cost(
				int64(summaryUsage.InputTokens), int64(summaryUsage.OutputTokens),
				int64(summaryUsage.CacheReadTokens), int64(summaryUsage.CacheWriteTokens))
			if math.Abs(wantCost-otherCost) < 1e-12 {
				t.Fatal("control: the two models price the summary usage the same, so the test could not tell them apart")
			}
			u, err := session.ReadUsage(a.layout.Root)
			if err != nil {
				t.Fatalf("ReadUsage: %v", err)
			}
			if math.Abs(u.CostUSD-wantCost) > 1e-12 {
				t.Errorf("usage.json cost_usd = %v, want %v (priced as %s)", u.CostUSD, wantCost, tc.modelID)
			}
			a.storeMu.Lock()
			cost, window := a.sessionCostUSD, a.lastContextWindow
			a.storeMu.Unlock()
			if math.Abs(cost-wantCost) > 1e-12 {
				t.Errorf("session cost = %v, want %v (priced as %s)", cost, wantCost, tc.modelID)
			}
			if want := rows[tc.modelID].ContextWindow; window != want {
				t.Errorf("stored context window = %d, want %d (%s)", window, want, tc.modelID)
			}
		})
	}
}

// TestResumeLastSessionPricesAtMainEndpoint: entry point App.ResumeLastSession,
// over a session log written with session.Store (writeUsageLog). The resumed
// totals are priced once at the main endpoint's model: with [models].main
// naming "anthropic" that is claude-sonnet-5-5, and the control without
// [models].main uses provider.default "opencode" (minimax-m3). The two models'
// rates differ, so the session cost tells them apart.
func TestResumeLastSessionPricesAtMainEndpoint(t *testing.T) {
	for _, tc := range []compactRoleCase{
		{"provider.default (control)", false, "minimax-m3"},
		{"models.main", true, "claude-sonnet-5-5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Defaults()
			cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
			if tc.withMain {
				cfg.Models.Main = "anthropic"
			}
			a := testAppWithConfig(t, cfg, newCollector(-1))
			t.Cleanup(a.Close)
			writeUsageLog(t, a, resumeUsageEvents, nil)

			if err := a.ResumeLastSession(); err != nil {
				t.Fatalf("ResumeLastSession: %v", err)
			}

			price := func(id string) float64 {
				c, ok := a.catalog.Lookup(id).Cost(
					int64(resumeSumUsage.InputTokens), int64(resumeSumUsage.OutputTokens),
					int64(resumeSumUsage.CacheReadTokens), int64(resumeSumUsage.CacheWriteTokens))
				if !ok {
					t.Fatalf("control: the catalog has no per-token price for %s", id)
				}
				return c
			}
			if math.Abs(price("minimax-m3")-price("claude-sonnet-5-5")) < 1e-12 {
				t.Fatal("control: the two models price the totals the same, so the test could not tell them apart")
			}
			want := price(tc.modelID)
			a.storeMu.Lock()
			got := a.sessionCostUSD
			a.storeMu.Unlock()
			if math.Abs(got-want) > 1e-12 {
				t.Errorf("resumed session cost = %v, want %v (priced as %s)", got, want, tc.modelID)
			}
		})
	}
}
