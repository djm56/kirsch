package app

import (
	"testing"

	"github.com/djm56/kirsch/internal/config"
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
