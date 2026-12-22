package config

import (
	"strings"
	"testing"
)

// mineEndpoint is a user-defined endpoint body; extra is appended to the table.
func mineEndpoint(auth, extra string) string {
	return "[provider]\ndefault = \"mine\"\n[provider.mine]\nbase_url = \"https://example.test/v1\"\n" +
		"auth = \"" + auth + "\"\napi_key_env = \"MINE_KEY\"\nmodel = \"m\"\n" + extra
}

// loadAndValidate loads body as the global file and validates the result, the
// two steps cmd/kirsch takes at start-up.
func loadAndValidate(t *testing.T, body string) (Config, error) {
	t.Helper()
	g := write(t, t.TempDir(), "g.toml", body)
	cfg, _, err := Load(Options{GlobalPath: g})
	if err != nil {
		return cfg, err
	}
	return cfg, cfg.Validate()
}

// TestAPIAbsentIsAnthropicMessages: an endpoint without an api key reads as
// anthropic-messages.
func TestAPIAbsentIsAnthropicMessages(t *testing.T) {
	cfg, err := loadAndValidate(t, mineEndpoint("x-api-key", ""))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := cfg.Provider.Endpoints["mine"].APIName(); got != "anthropic-messages" {
		t.Fatalf("api = %q, want anthropic-messages", got)
	}
	// A hand-built endpoint with no API reads the same.
	if got := (EndpointConfig{}).APIName(); got != "anthropic-messages" {
		t.Fatalf("zero EndpointConfig api = %q", got)
	}
}

// TestAPIOpenAIChatAccepted: api = "openai-chat" with auth = "bearer" loads.
func TestAPIOpenAIChatAccepted(t *testing.T) {
	cfg, err := loadAndValidate(t, mineEndpoint("bearer", "api = \"openai-chat\"\n"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := cfg.Provider.Endpoints["mine"].APIName(); got != "openai-chat" {
		t.Fatalf("api = %q, want openai-chat", got)
	}
}

// TestAPIUnknownFailsAtLoad: an unknown value names the endpoint, the value and
// the allowed list.
func TestAPIUnknownFailsAtLoad(t *testing.T) {
	_, err := loadAndValidate(t, mineEndpoint("bearer", "api = \"gemini\"\n"))
	if err == nil {
		t.Fatal("unknown api loaded")
	}
	for _, want := range []string{"provider.mine.api", `"gemini"`, "anthropic-messages", "openai-chat"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

// TestAPINonStringFails: a non-string api is a load error naming the key.
func TestAPINonStringFails(t *testing.T) {
	_, err := loadAndValidate(t, mineEndpoint("bearer", "api = 3\n"))
	if err == nil || !strings.Contains(err.Error(), "provider.mine.api must be a string") {
		t.Fatalf("err = %v, want a must-be-a-string error", err)
	}
}

// TestAPIOpenAIChatRefusesXAPIKeyAuth: the Chat Completions client only sends a
// bearer token, so x-api-key is refused rather than silently ignored.
func TestAPIOpenAIChatRefusesXAPIKeyAuth(t *testing.T) {
	_, err := loadAndValidate(t, mineEndpoint("x-api-key", "api = \"openai-chat\"\n"))
	if err == nil {
		t.Fatal("openai-chat with x-api-key loaded")
	}
	for _, want := range []string{"provider.mine.auth", "x-api-key", "bearer"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

// TestBuiltInEndpointsAreAnthropicMessages and an override of another field
// leaves the api alone.
func TestBuiltInEndpointsAreAnthropicMessages(t *testing.T) {
	for name, ep := range Defaults().Provider.Endpoints {
		if ep.API != "anthropic-messages" {
			t.Errorf("built-in %s api = %q, want anthropic-messages", name, ep.API)
		}
	}
	cfg, err := loadAndValidate(t, "[provider.opencode]\nmodel = \"other\"\n")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	oc := cfg.Provider.Endpoints["opencode"]
	if oc.Model != "other" || oc.API != "anthropic-messages" {
		t.Fatalf("opencode = %+v, want model other and api anthropic-messages", oc)
	}
}

// TestProjectFileCannotSetAPI: endpoints are global only, so a project file's
// api key, on a built-in or a new endpoint, changes nothing.
func TestProjectFileCannotSetAPI(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "p.toml", "[provider.opencode]\napi = \"openai-chat\"\n[provider.mine]\napi = \"openai-chat\"\n")
	cfg, warns, err := Load(Options{ProjectPath: p})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Provider.Endpoints["opencode"].APIName(); got != "anthropic-messages" {
		t.Errorf("project file changed opencode api to %q", got)
	}
	if _, ok := cfg.Provider.Endpoints["mine"]; ok {
		t.Error("project file created an endpoint")
	}
	ignored := 0
	for _, w := range warns {
		if w.Kind == WarnProjectIgnored {
			ignored++
		}
	}
	if ignored != 2 {
		t.Errorf("got %d project-ignored warnings, want 2: %v", ignored, warns)
	}
}
