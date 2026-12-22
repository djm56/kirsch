package app

import (
	"errors"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
)

// newKeylessApp is a switchApp with a third endpoint "local" that has
// auth = "none", no api_key_env and nothing set in the environment lookup.
func newKeylessApp(t *testing.T) *switchApp {
	t.Helper()
	s := newSwitchApp(t, -1)
	s.cfg.Provider.Endpoints["local"] = config.EndpointConfig{
		BaseURL: "http://127.0.0.1:8080/v1", API: "openai-chat", Auth: "none", Model: "local-model", Thinking: "off",
	}
	return s
}

// TestAuthNoneEndpointIsOffered: entry points App.ModelChoices and
// App.SetMainEndpoint. A keyless endpoint is listed and can be made main with no
// variable set; "third" (a keyed endpoint with no key) is the control that the
// key check still refuses.
func TestAuthNoneEndpointIsOffered(t *testing.T) {
	s := newKeylessApp(t)
	s.cfg.Provider.Endpoints["third"] = config.EndpointConfig{APIKeyEnv: "THIRD_KEY", Model: "t-model"}

	listed := map[string]bool{}
	for _, c := range s.ModelChoices() {
		listed[c.Endpoint] = true
	}
	if !listed["local"] {
		t.Error("ModelChoices left out the auth = none endpoint")
	}
	if listed["third"] {
		t.Error("control: ModelChoices listed a keyed endpoint with no key")
	}
	if err := s.SetMainEndpoint("local"); err != nil {
		t.Fatalf("SetMainEndpoint(local): %v", err)
	}
	if got := s.mainEndpoint(); got != "local" {
		t.Errorf("main endpoint = %q, want local", got)
	}
	if err := s.SetMainEndpoint("third"); err == nil {
		t.Error("control: SetMainEndpoint accepted a keyed endpoint with no key")
	}
}

// TestAuthNoneEndpointNotMissingKey: entry points App.CheckOnboarding's worker
// onboardingFor, App.StatusInfo, App.GetActiveModel and App.Submit. With "local"
// as main and no variable set, onboarding does not report a missing key, /status
// says the key source is none, a provider builds, and Submit builds it for
// "local" and sends no auth error.
func TestAuthNoneEndpointNotMissingKey(t *testing.T) {
	s := newKeylessApp(t)
	if err := s.SetMainEndpoint("local"); err != nil {
		t.Fatal(err)
	}

	msg, _, ok := s.onboardingFor("local", switchKeys)
	if !ok {
		t.Fatal("onboardingFor: endpoint not found")
	}
	if msg.NoAPIKey {
		t.Error("onboarding reports NoAPIKey for an auth = none endpoint")
	}

	if info := s.StatusInfo(switchKeys); info.KeySource != "none (auth = none)" {
		t.Errorf("KeySource = %q, want %q", info.KeySource, "none (auth = none)")
	}

	if s.GetActiveModel(switchKeys) == nil {
		t.Fatal("GetActiveModel returned nil for an auth = none endpoint")
	}

	s.built = ""
	s.Submit("hello", switchKeys)
	waitTurnsIdle(t, s.App)
	if s.built != "local" {
		t.Errorf("provider built for %q, want local", s.built)
	}
	for _, m := range s.c.snapshot() {
		if e, isErr := m.(tui.TurnErrorMsg); isErr && e.Kind == "auth" {
			t.Errorf("Submit sent an auth error: %q", e.Message)
		}
	}
}

// withKeyedThird adds "third", a keyed endpoint whose key never resolves, as the
// control that the key check still applies.
func withKeyedThird(s *switchApp) {
	s.cfg.Provider.Endpoints["third"] = config.EndpointConfig{APIKeyEnv: "THIRD_KEY", Model: "t-model"}
}

// TestAuthNoneRestoreMainChoice: entry point restoreMainChoice (session resume).
// A logged choice of an auth = none endpoint is applied with no key set; the
// keyed control with no key is refused with a notice.
func TestAuthNoneRestoreMainChoice(t *testing.T) {
	s := newKeylessApp(t)
	withKeyedThird(s)

	path := writeModelLog(t, s.App, [2]string{"local", "local-model"})
	applied, notice := s.restoreMainChoice(path, nil)
	if !applied || notice != "" {
		t.Fatalf("restoreMainChoice(local) = %v, %q; want applied with no notice", applied, notice)
	}
	if got := s.mainEndpoint(); got != "local" {
		t.Errorf("main endpoint = %q, want local", got)
	}

	s = newKeylessApp(t)
	withKeyedThird(s)
	path = writeModelLog(t, s.App, [2]string{"third", "t-model"})
	if applied, notice := s.restoreMainChoice(path, nil); applied || notice == "" {
		t.Errorf("control: restoreMainChoice(third) = %v, %q; want refused with a notice", applied, notice)
	}
}

// TestAuthNoneCompactEndpoint: entry points compactRoleFor and
// buildCompactModel. An auth = none compact endpoint is usable with no key set
// and is built with an empty key; the keyed control with no key is unusable.
func TestAuthNoneCompactEndpoint(t *testing.T) {
	s := newKeylessApp(t)
	withKeyedThird(s)

	s.cfg.Models.Compact = "local"
	ep, modelID, unusable := s.compactRoleFor(switchKeys, "dflt", "minimax-m3")
	if ep != "local" || modelID != "local-model" || unusable {
		t.Errorf("compactRoleFor(local) = %q, %q, %v; want local, local-model, usable", ep, modelID, unusable)
	}

	s.cfg.Models.Compact = "third"
	if _, _, unusable := s.compactRoleFor(switchKeys, "dflt", "minimax-m3"); !unusable {
		t.Error("control: a keyed compact endpoint with no key was usable")
	}
}

// TestAuthNoneCompactBuildErrorNotGarbled: entry point buildCompactModel. With
// an empty key, a provider build error is returned as it is; replacing the empty
// key with [key] would put [key] between every character. The keyed control
// still has its key masked.
func TestAuthNoneCompactBuildErrorNotGarbled(t *testing.T) {
	s := newKeylessApp(t)
	s.providerBuilder = func(endpoint string, _ config.EndpointConfig, key, _, _ string, _ *telemetry.Logger) (provider.Provider, error) {
		return nil, errors.New("cannot build " + endpoint + " (key=" + key + ")")
	}

	_, _, reason := s.buildCompactModel(switchKeys, "local")
	if want := "cannot build local (key=)"; reason != want {
		t.Errorf("reason = %q, want %q", reason, want)
	}

	_, _, reason = s.buildCompactModel(func(string) string { return "SECRET-VALUE" }, "chosen")
	if want := "cannot build chosen (key=[key])"; reason != want {
		t.Errorf("control: reason = %q, want %q", reason, want)
	}
}

// TestAuthNoneFallback: entry point resolveFallback. An auth = none fallback
// entry is used with no key set; a keyed entry with no key ahead of it is skipped.
func TestAuthNoneFallback(t *testing.T) {
	s := newKeylessApp(t)
	withKeyedThird(s)

	s.cfg.Models.Fallback = []string{"third", "local"}
	got := s.resolveFallback(switchKeys, "dflt")
	if got == nil || got.endpoint != "local" {
		t.Fatalf("resolveFallback = %+v, want the local entry", got)
	}

	s.cfg.Models.Fallback = []string{"third"}
	if s.resolveFallback(switchKeys, "dflt") != nil {
		t.Error("control: a keyed fallback with no key was used")
	}
}

// TestAuthNoneQuickProfileEndpoint: entry point endpointProblem (the check
// SetAgent and SetStartupAgent make). A quick-role profile whose endpoint is
// auth = none reports no problem with no key set; the keyed control does.
func TestAuthNoneQuickProfileEndpoint(t *testing.T) {
	s := newKeylessApp(t)
	withKeyedThird(s)
	quick := &agent.Profile{Name: "q", Role: agent.RoleQuick}

	s.cfg.Models.Quick = "local"
	if problem := s.endpointProblem(quick); problem != "" {
		t.Errorf("endpointProblem(local) = %q, want none", problem)
	}

	s.cfg.Models.Quick = "third"
	if problem := s.endpointProblem(quick); problem == "" {
		t.Error("control: endpointProblem accepted a keyed endpoint with no key")
	}
}
