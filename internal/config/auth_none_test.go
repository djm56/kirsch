package config

import (
	"strings"
	"testing"
)

// keylessEndpoint is a user-defined endpoint body with auth = "none" and no
// api_key_env; extra is appended to the table.
func keylessEndpoint(extra string) string {
	return "[provider]\ndefault = \"mine\"\n[provider.mine]\nbase_url = \"https://example.test/v1\"\n" +
		"auth = \"none\"\nmodel = \"m\"\n" + extra
}

// TestAuthNoneLoads: auth = "none" loads with and without api_key_env, on
// either api, and NeedsKey is false for it only.
func TestAuthNoneLoads(t *testing.T) {
	tests := []struct{ name, body string }{
		{"no api_key_env, anthropic-messages", keylessEndpoint("")},
		{"no api_key_env, openai-chat", keylessEndpoint("api = \"openai-chat\"\n")},
		{"with api_key_env, anthropic-messages", keylessEndpoint("api_key_env = \"IGNORED\"\n")},
		{"with api_key_env, openai-chat", keylessEndpoint("api = \"openai-chat\"\napi_key_env = \"IGNORED\"\n")},
		{"mineEndpoint helper", mineEndpoint("none", "")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadAndValidate(t, tc.body)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if cfg.Provider.Endpoints["mine"].NeedsKey() {
				t.Error("NeedsKey = true for auth = none")
			}
		})
	}
	if !(EndpointConfig{Auth: "bearer"}).NeedsKey() || !(EndpointConfig{Auth: "x-api-key"}).NeedsKey() {
		t.Error("NeedsKey = false for a keyed auth")
	}
}

// TestAuthNoneResolveKeyReadsNothing: an auth = "none" endpoint resolves no key
// even when its api_key_env variable is set.
func TestAuthNoneResolveKeyReadsNothing(t *testing.T) {
	e := EndpointConfig{Auth: "none", APIKeyEnv: "X"}
	get := func(string) string { return "secret" }
	if k, src := e.ResolveKey(get); k != "" || src != "" {
		t.Errorf("ResolveKey = %q, %q; want empty", k, src)
	}
}

// TestAuthKeyedStillNeedsAPIKeyEnv: bearer without api_key_env still fails, and
// an unknown auth names the three choices.
func TestAuthKeyedStillNeedsAPIKeyEnv(t *testing.T) {
	body := "[provider]\ndefault = \"mine\"\n[provider.mine]\nbase_url = \"https://example.test/v1\"\nauth = \"bearer\"\nmodel = \"m\"\n"
	_, err := loadAndValidate(t, body)
	if err == nil || !strings.Contains(err.Error(), "provider.mine.api_key_env is required") {
		t.Fatalf("err = %v, want an api_key_env required error", err)
	}
	_, err = loadAndValidate(t, mineEndpoint("basic", ""))
	if err == nil || !strings.Contains(err.Error(), "x-api-key, bearer or none") {
		t.Fatalf("err = %v, want the three auth choices", err)
	}
}

// TestDiscoverOnOpenAIChatLoads: discover = true on openai-chat loads and is
// read; it defaults to false.
func TestDiscoverOnOpenAIChatLoads(t *testing.T) {
	cfg, err := loadAndValidate(t, mineEndpoint("bearer", "api = \"openai-chat\"\ndiscover = true\n"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.Provider.Endpoints["mine"].Discover {
		t.Error("Discover = false, want true")
	}
	cfg, err = loadAndValidate(t, mineEndpoint("bearer", "api = \"openai-chat\"\n"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Provider.Endpoints["mine"].Discover {
		t.Error("Discover defaults to true")
	}
	// auth = "none" with discover is the local-server case.
	if _, err := loadAndValidate(t, keylessEndpoint("api = \"openai-chat\"\ndiscover = true\n")); err != nil {
		t.Fatalf("auth none with discover: %v", err)
	}
}

// TestDiscoverRefusedOffOpenAIChat: discover = true on anthropic-messages, or
// with api omitted, fails at load naming the key and the api.
func TestDiscoverRefusedOffOpenAIChat(t *testing.T) {
	tests := []struct{ name, extra, wantAPI string }{
		{"anthropic-messages", "api = \"anthropic-messages\"\ndiscover = true\n", "anthropic-messages"},
		{"api omitted", "discover = true\n", "anthropic-messages"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadAndValidate(t, mineEndpoint("x-api-key", tc.extra))
			if err == nil {
				t.Fatal("discover = true loaded")
			}
			for _, want := range []string{"provider.mine.discover", tc.wantAPI} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
		})
	}
}

// TestDiscoverFalseAnywhereLoads: discover = false is fine on any api.
func TestDiscoverFalseAnywhereLoads(t *testing.T) {
	if _, err := loadAndValidate(t, mineEndpoint("x-api-key", "discover = false\n")); err != nil {
		t.Fatalf("load: %v", err)
	}
}

// TestDiscoverNonBoolFails: a non-bool discover is a load error naming the key.
func TestDiscoverNonBoolFails(t *testing.T) {
	_, err := loadAndValidate(t, mineEndpoint("bearer", "api = \"openai-chat\"\ndiscover = \"yes\"\n"))
	if err == nil || !strings.Contains(err.Error(), "provider.mine.discover must be a bool") {
		t.Fatalf("err = %v, want a must-be-a-bool error", err)
	}
}

// TestProjectFileCannotSetAuthOrDiscover: endpoints are global only, so auth and
// discover in a project file, on a built-in or a new endpoint, change nothing
// and are reported as ignored.
func TestProjectFileCannotSetAuthOrDiscover(t *testing.T) {
	wantAuth := Defaults().Provider.Endpoints["opencode"].Auth
	dir := t.TempDir()
	p := write(t, dir, "p.toml", "[provider.opencode]\nauth = \"none\"\ndiscover = true\n[provider.mine]\nauth = \"none\"\ndiscover = true\n")
	cfg, warns, err := Load(Options{ProjectPath: p})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	oc := cfg.Provider.Endpoints["opencode"]
	if oc.Auth != wantAuth || !oc.NeedsKey() {
		t.Errorf("project file changed opencode auth to %q (want %q)", oc.Auth, wantAuth)
	}
	if oc.Discover {
		t.Error("project file set discover on opencode")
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
	if ignored == 0 {
		t.Errorf("no project-ignored warning: %v", warns)
	}
}

// TestDiscoverStillNeedsModel: model stays required with discover.
func TestDiscoverStillNeedsModel(t *testing.T) {
	body := "[provider]\ndefault = \"mine\"\n[provider.mine]\nbase_url = \"https://example.test/v1\"\n" +
		"auth = \"none\"\napi = \"openai-chat\"\ndiscover = true\n"
	_, err := loadAndValidate(t, body)
	if err == nil || !strings.Contains(err.Error(), "provider.mine.model is required") {
		t.Fatalf("err = %v, want a model required error", err)
	}
}
