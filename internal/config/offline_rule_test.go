package config

import (
	"net/url"
	"testing"

	"golang.org/x/net/http/httpproxy"
)

// TestMayCallEndpoint: entry point MayCallEndpoint, the one rule. With offline
// off every endpoint may be called; with it on only a loopback base_url may, and a
// URL that does not parse, has userinfo or has no host may not.
func TestMayCallEndpoint(t *testing.T) {
	for _, tc := range []struct {
		baseURL        string
		offline, allow bool
	}{
		{"https://far.example/v1", false, true},
		{"https://far.example/v1", true, false},
		{"http://127.0.0.1:8080/v1", true, true},
		{"http://127.9.9.9/v1", true, true},
		{"http://localhost:11434/v1", true, true},
		{"http://[::1]:8080/v1", true, true},
		{"https://localhost.evil.example/v1", true, false},
		{"http://127.0.0.1@far.example/v1", true, false},
		{"http://10.0.0.5/v1", true, false},
		{"", true, false},
		{"not a url", true, false},
		// Go's proxy exemption matches only the lowercase "localhost", so these
		// would be sent to HTTP_PROXY: offline refuses them, offline off does not.
		{"http://LOCALHOST:11434/v1", true, false},
		{"http://Localhost:11434/v1", true, false},
		{"http://localHost:11434/v1", true, false},
		{"https://LOCALHOST/v1", true, false},
		{"http://LOCALHOST:11434/v1", false, true},
		{"http://Localhost:11434/v1", false, true},
		{"http://localHost:11434/v1", false, true},
	} {
		got := MayCallEndpoint(tc.offline, EndpointConfig{BaseURL: tc.baseURL})
		if got != tc.allow {
			t.Errorf("MayCallEndpoint(offline=%v, %q) = %v, want %v", tc.offline, tc.baseURL, got, tc.allow)
		}
	}
}

// TestMayCallEndpointAgreesWithProxyRule: entry point MayCallEndpoint against
// Go's own proxy rule. For every base_url offline accepts, the proxy func built
// from a non-loopback proxy returns nil (the request goes direct), so the offline
// check and the real connection agree. Spellings offline refuses are listed with
// what the proxy rule does for them, so a mixed-case localhost is shown to be the
// proxied case.
func TestMayCallEndpointAgreesWithProxyRule(t *testing.T) {
	proxyFor := (&httpproxy.Config{
		HTTPProxy:  "http://proxy.invalid:3128",
		HTTPSProxy: "http://proxy.invalid:3128",
	}).ProxyFunc()
	for _, tc := range []struct {
		baseURL string
		allowed bool // MayCallEndpoint(true, ...)
	}{
		{"http://localhost:11434/v1", true},
		{"https://localhost/v1", true},
		{"http://127.0.0.1:8080/v1", true},
		{"http://127.9.9.9/v1", true},
		{"http://[::1]:8080/v1", true},
		{"http://LOCALHOST:11434/v1", false},
		{"http://Localhost:11434/v1", false},
		{"http://localHost:11434/v1", false},
		{"https://far.example/v1", false},
	} {
		got := MayCallEndpoint(true, EndpointConfig{BaseURL: tc.baseURL})
		if got != tc.allowed {
			t.Errorf("MayCallEndpoint(offline, %q) = %v, want %v", tc.baseURL, got, tc.allowed)
		}
		u, err := url.Parse(tc.baseURL)
		if err != nil {
			t.Fatal(err)
		}
		proxied, err := proxyFor(u)
		if err != nil {
			t.Fatal(err)
		}
		if got && proxied != nil {
			t.Errorf("offline accepts %q but Go would send it to the proxy %v", tc.baseURL, proxied)
		}
		// The accepted set is exactly the unproxied loopback set for these rows.
		if tc.allowed != (proxied == nil) {
			t.Errorf("%q: allowed = %v but proxied = %v", tc.baseURL, tc.allowed, proxied)
		}
	}
}

// offlineTestConfig has a loopback endpoint "loc" and a remote one "far", with
// offline as given.
func offlineTestConfig(offline bool) Config {
	return Config{Provider: ProviderConfig{
		Default: "loc",
		Offline: offline,
		Endpoints: map[string]EndpointConfig{
			"loc": {BaseURL: "http://127.0.0.1:11434/v1"},
			"far": {BaseURL: "https://far.example/v1"},
		},
	}}
}

// TestOfflineSettingsOrder: entry point OfflineSettings. With --model given the
// list holds --model first and no configured main (D-m7-d6-model-flag-suffices),
// then compact, quick and each fallback. With no --model it holds the configured
// main first, labelled by where it came from.
func TestOfflineSettingsOrder(t *testing.T) {
	cfg := offlineTestConfig(true)
	cfg.Models.Compact = "loc"
	cfg.Models.Fallback = []string{"far", "loc"}
	got := OfflineSettings(cfg, "far")
	want := []OfflineSetting{
		{"--model", "far"},
		{"[models].compact", "loc"},
		{"[models].quick", ""},
		{"[models].fallback", "far"},
		{"[models].fallback", "loc"},
	}
	if len(got) != len(want) {
		t.Fatalf("OfflineSettings = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("setting %d = %v, want %v", i, got[i], want[i])
		}
	}

	got = OfflineSettings(cfg, "")
	if got[0] != (OfflineSetting{"[provider].default", "loc"}) || len(got) != len(want) {
		t.Errorf("settings with no --model = %v, want the configured main first", got)
	}

	cfg.Models.Main = "far"
	if got := OfflineSettings(cfg, ""); got[0] != (OfflineSetting{"[models].main", "far"}) {
		t.Errorf("first setting with [models].main set and no --model = %v", got[0])
	}
}

// TestOfflineModelFlagSkipsConfiguredMain: entry point FirstOfflineRefusal. With
// a remote configured main and a loopback --model the main is not refused; with
// no --model it is; a remote compact still is, with --model given; a remote
// --model is refused as itself.
func TestOfflineModelFlagSkipsConfiguredMain(t *testing.T) {
	cfg := offlineTestConfig(true)
	cfg.Provider.Default = "far"
	if s, bad := FirstOfflineRefusal(cfg, "loc"); bad {
		t.Errorf("--model loc with a remote configured main refused %v", s)
	}
	if s, bad := FirstOfflineRefusal(cfg, ""); !bad || s != (OfflineSetting{"[provider].default", "far"}) {
		t.Errorf("no --model refusal = %v, %v, want [provider].default far", s, bad)
	}
	cfg.Models.Compact = "far"
	if s, bad := FirstOfflineRefusal(cfg, "loc"); !bad || s.What != "[models].compact" {
		t.Errorf("--model loc with a remote compact = %v, %v, want [models].compact", s, bad)
	}
	cfg.Models.Compact = ""
	if s, bad := FirstOfflineRefusal(cfg, "far"); !bad || s.What != "--model" {
		t.Errorf("--model far = %v, %v, want --model", s, bad)
	}
}

// TestFirstOfflineRefusal: entry point FirstOfflineRefusal. Offline off finds
// nothing; on, it finds the first refused setting in order and skips unset roles
// and names the config does not hold.
func TestFirstOfflineRefusal(t *testing.T) {
	cfg := offlineTestConfig(true)
	if s, bad := FirstOfflineRefusal(cfg, ""); bad {
		t.Errorf("all-loopback config refused %v", s)
	}
	cfg.Models.Quick = "missing" // not in the config: skipped, Validate reports it
	if s, bad := FirstOfflineRefusal(cfg, ""); bad {
		t.Errorf("an unknown name was refused: %v", s)
	}
	cfg.Models.Fallback = []string{"loc", "far"}
	s, bad := FirstOfflineRefusal(cfg, "")
	if !bad || s != (OfflineSetting{"[models].fallback", "far"}) {
		t.Errorf("FirstOfflineRefusal = %v, %v, want the fallback far", s, bad)
	}
	cfg.Models.Compact = "far"
	if s, _ := FirstOfflineRefusal(cfg, ""); s.What != "[models].compact" {
		t.Errorf("first refusal = %v, want [models].compact (it comes before fallback)", s)
	}
	cfg.Provider.Offline = false
	if s, bad := FirstOfflineRefusal(cfg, "far"); bad {
		t.Errorf("offline off refused %v", s)
	}
}
