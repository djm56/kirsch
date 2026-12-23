package app

import (
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"

	"golang.org/x/net/http/httpproxy"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/telemetry"
)

// offlineKeys resolves every key, so a refusal in these tests is never a key
// problem.
func offlineKeys(string) string { return "k" }

// builderLog is a provider builder that records every endpoint it is asked to
// build and returns a Fake, so a test can assert that a remote endpoint was never
// built for (and so no request could be sent).
type builderLog struct {
	mu    sync.Mutex
	names []string
	fake  *provider.Fake
}

// newBuilderLog returns a builderLog over a Fake with no scripted turns.
func newBuilderLog() *builderLog { return &builderLog{fake: provider.NewFake()} }

// build is the providerBuilder to install on an App.
func (b *builderLog) build(endpoint string, _ config.EndpointConfig, _, _, _ string, _ *telemetry.Logger) (provider.Provider, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.names = append(b.names, endpoint)
	return b.fake, nil
}

// built returns the endpoints built so far.
func (b *builderLog) built() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.names...)
}

// noRequests fails the test unless the builder was never called and the Fake
// received no request.
func (b *builderLog) noRequests(t *testing.T) {
	t.Helper()
	if got := b.built(); len(got) != 0 {
		t.Errorf("a provider was built for %q, want none", got)
	}
	if n := len(b.fake.Requests()); n != 0 {
		t.Errorf("the provider received %d requests, want 0", n)
	}
}

// offlineConfig has two loopback endpoints ("loc", the default and so main, and
// "loc2") and two remote ones ("far" and "far2"). Offline is as given. No role
// names a remote endpoint, so the config starts; a test changes one role.
func offlineConfig(offline bool) config.Config {
	return config.Config{
		Provider: config.ProviderConfig{
			Default: "loc",
			Offline: offline,
			Endpoints: map[string]config.EndpointConfig{
				"loc":  {BaseURL: "http://127.0.0.1:11434/v1", API: "openai-chat", Auth: "none", Model: "loc-model", Thinking: "off", Discover: true},
				"loc2": {BaseURL: "http://localhost:8080/v1", API: "openai-chat", Auth: "none", Model: "loc2-model", Thinking: "off"},
				"far":  {BaseURL: "https://far.example/v1", Auth: "bearer", APIKeyEnv: "FAR_KEY", Model: "far-model", Thinking: "off", Discover: true},
				"far2": {BaseURL: "https://far2.example/v1", Auth: "bearer", APIKeyEnv: "FAR_KEY", Model: "far2-model", Thinking: "off"},
			},
		},
	}
}

// newOfflineApp builds an App over cfg whose provider builder is the returned
// builderLog.
func newOfflineApp(t *testing.T, cfg config.Config) (*App, *builderLog) {
	t.Helper()
	a := testAppWithConfig(t, cfg, newCollector(-1))
	t.Cleanup(a.Close)
	b := newBuilderLog()
	a.providerBuilder = b.build
	a.SetGetenv(offlineKeys)
	return a, b
}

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
		got := MayCallEndpoint(tc.offline, config.EndpointConfig{BaseURL: tc.baseURL})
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
		got := MayCallEndpoint(true, config.EndpointConfig{BaseURL: tc.baseURL})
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

// TestCheckOfflineMixedCaseLocalhost: entry point CheckOffline. A role whose
// base_url host is LOCALHOST is refused with the reason naming the lowercase
// rule; the same config with offline off starts.
func TestCheckOfflineMixedCaseLocalhost(t *testing.T) {
	cfg := offlineConfig(true)
	cfg.Provider.Endpoints["mixed"] = config.EndpointConfig{BaseURL: "http://LOCALHOST:11434/v1", API: "openai-chat", Auth: "none", Model: "m", Thinking: "off"}
	cfg.Models.Compact = "mixed"
	a, b := newOfflineApp(t, cfg)
	err := a.CheckOffline()
	if err == nil {
		t.Fatal("CheckOffline = nil, want a refusal")
	}
	for _, want := range []string{"[models].compact", `"mixed"`, "lowercase", "loopback"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	b.noRequests(t)

	cfg.Provider.Offline = false
	off, _ := newOfflineApp(t, cfg)
	if err := off.CheckOffline(); err != nil {
		t.Errorf("offline off: CheckOffline = %v, want nil", err)
	}
}

// TestCheckOfflineConfiguredMain: entry point CheckOffline. The configured main
// ([models].main, else [provider].default) is checked whatever --model or an
// agent profile puts in effect, because /agent none or a /reload can bring it
// back. Each refusal is labelled by the setting it reads. Offline off starts.
func TestCheckOfflineConfiguredMain(t *testing.T) {
	t.Run("loopback --model hides remote [models].main", func(t *testing.T) {
		cfg := offlineConfig(true)
		cfg.Models.Main = "far"
		a, b := newOfflineApp(t, cfg)
		if err := a.SetStartupMainEndpoint("loc2"); err != nil {
			t.Fatalf("SetStartupMainEndpoint(loc2) = %v", err)
		}
		err := a.CheckOffline()
		if err == nil || !strings.Contains(err.Error(), "[models].main") || !strings.Contains(err.Error(), `"far"`) {
			t.Fatalf("CheckOffline = %v, want a refusal naming [models].main and far", err)
		}
		if strings.Contains(err.Error(), "--model") {
			t.Errorf("error %q is labelled from what is in effect (--model)", err)
		}
		b.noRequests(t)

		cfg.Provider.Offline = false
		off, _ := newOfflineApp(t, cfg)
		if err := off.SetStartupMainEndpoint("loc2"); err != nil {
			t.Fatal(err)
		}
		if err := off.CheckOffline(); err != nil {
			t.Errorf("offline off: CheckOffline = %v, want nil", err)
		}
	})
	t.Run("loopback --model hides remote [provider].default", func(t *testing.T) {
		cfg := offlineConfig(true)
		cfg.Provider.Default = "far"
		a, _ := newOfflineApp(t, cfg)
		if err := a.SetStartupMainEndpoint("loc2"); err != nil {
			t.Fatalf("SetStartupMainEndpoint(loc2) = %v", err)
		}
		err := a.CheckOffline()
		if err == nil || !strings.Contains(err.Error(), "[provider].default") {
			t.Fatalf("CheckOffline = %v, want a refusal naming [provider].default", err)
		}
	})
	t.Run("quick profile hides remote default", func(t *testing.T) {
		files := map[string]string{"r-quick": profileFile("q.", "role: quick")}
		newEnv := func(offline bool) *agentEnv {
			cfg := offlineConfig(offline)
			cfg.Provider.Default = "far"
			cfg.Models.Quick = "loc2"
			e, warns := newAgentEnv(t, cfg, 0, files)
			if len(warns) != 0 {
				t.Fatalf("profile warnings: %v", warns)
			}
			if err := e.SetStartupAgent("r-quick"); err != nil {
				t.Fatalf("SetStartupAgent = %v", err)
			}
			return e
		}
		e := newEnv(true)
		err := e.CheckOffline()
		if err == nil || !strings.Contains(err.Error(), "[provider].default") || !strings.Contains(err.Error(), `"far"`) {
			t.Fatalf("CheckOffline = %v, want a refusal naming [provider].default and far", err)
		}
		if len(e.fake.Requests()) != 0 || e.built != "" {
			t.Error("a provider was built or called")
		}
		if err := newEnv(false).CheckOffline(); err != nil {
			t.Errorf("offline off: CheckOffline = %v, want nil", err)
		}
	})
}

// TestCheckOfflineRoles: entry point CheckOffline. With offline on, each role that
// names a remote endpoint refuses the start with an error naming the role and the
// endpoint and giving the reason, and no provider is built. The same config with
// offline off starts (the regression half of each row). A loopback main with a
// remote endpoint that no role names starts, and so does a loopback fallback.
func TestCheckOfflineRoles(t *testing.T) {
	for _, tc := range []struct {
		name     string
		set      func(*config.Config)
		wantRole string // "" means the start is allowed
		wantEP   string
	}{
		{"remote unused", func(*config.Config) {}, "", ""},
		{"loopback roles", func(c *config.Config) {
			c.Models.Compact, c.Models.Quick, c.Models.Fallback = "loc2", "loc2", []string{"loc2"}
		}, "", ""},
		{"default is remote", func(c *config.Config) { c.Provider.Default = "far" }, "[provider].default", "far"},
		{"main is remote", func(c *config.Config) { c.Models.Main = "far" }, "[models].main", "far"},
		{"compact is remote", func(c *config.Config) { c.Models.Compact = "far" }, "[models].compact", "far"},
		{"quick is remote", func(c *config.Config) { c.Models.Quick = "far2" }, "[models].quick", "far2"},
		{"first fallback is remote", func(c *config.Config) { c.Models.Fallback = []string{"far", "loc2"} }, "[models].fallback", "far"},
		{"second fallback is remote", func(c *config.Config) { c.Models.Fallback = []string{"loc2", "far2"} }, "[models].fallback", "far2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := offlineConfig(true)
			tc.set(&cfg)
			a, b := newOfflineApp(t, cfg)
			err := a.CheckOffline()
			if tc.wantRole == "" {
				if err != nil {
					t.Errorf("CheckOffline = %v, want nil", err)
				}
			} else {
				if err == nil {
					t.Fatal("CheckOffline = nil, want a refusal")
				}
				for _, want := range []string{"offline:", tc.wantRole, `"` + tc.wantEP + `"`, "not on this machine", "loopback"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q lacks %q", err, want)
					}
				}
				for _, banned := range []string{"network", "internet"} {
					if strings.Contains(strings.ToLower(err.Error()), banned) {
						t.Errorf("error %q mentions %q", err, banned)
					}
				}
			}
			b.noRequests(t)

			// Regression: the same config with offline off always starts.
			off := cfg
			off.Provider.Offline = false
			a2, _ := newOfflineApp(t, off)
			if err := a2.CheckOffline(); err != nil {
				t.Errorf("offline off: CheckOffline = %v, want nil", err)
			}
		})
	}
}

// TestOfflineModelFlag: entry point SetStartupMainEndpoint (what --model calls). A
// remote endpoint is refused with an error naming --model and the endpoint, and
// the override stays unset. A loopback endpoint is accepted, but a remote
// [provider].default is still refused by CheckOffline, since the configured main
// can come back into effect. With offline off the remote endpoint is accepted.
func TestOfflineModelFlag(t *testing.T) {
	cfg := offlineConfig(true)
	cfg.Provider.Default = "far"
	a, b := newOfflineApp(t, cfg)

	err := a.SetStartupMainEndpoint("far2")
	if err == nil {
		t.Fatal("SetStartupMainEndpoint(far2) = nil, want a refusal")
	}
	for _, want := range []string{"--model", `"far2"`, "offline:", "not on this machine"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if got := a.mainEndpoint(); got != "far" {
		t.Errorf("main endpoint = %q after the refusal, want it unchanged (far)", got)
	}
	if err := a.CheckOffline(); err == nil || !strings.Contains(err.Error(), "[provider].default") {
		t.Errorf("CheckOffline = %v, want a refusal naming [provider].default", err)
	}

	if err := a.SetStartupMainEndpoint("loc2"); err != nil {
		t.Fatalf("SetStartupMainEndpoint(loc2) = %v", err)
	}
	if err := a.CheckOffline(); err == nil || !strings.Contains(err.Error(), "[provider].default") {
		t.Errorf("CheckOffline with a loopback --model and a remote default = %v, want a refusal naming [provider].default", err)
	}
	b.noRequests(t)

	cfg.Provider.Offline = false
	c, _ := newOfflineApp(t, cfg)
	if err := c.SetStartupMainEndpoint("far2"); err != nil {
		t.Errorf("offline off: SetStartupMainEndpoint(far2) = %v, want nil", err)
	}
}

// TestOfflineAgentProfile: entry points SetStartupAgent (--agent) and SetAgent
// (/agent). A profile with the quick role, whose [models].quick endpoint is
// remote, is refused with an error naming the agent and the endpoint, and no
// profile becomes active. With offline off it is accepted. A loopback quick
// endpoint is accepted offline.
func TestOfflineAgentProfile(t *testing.T) {
	files := map[string]string{"r-quick": profileFile("q.", "role: quick")}
	newEnv := func(t *testing.T, offline bool, quick string) *agentEnv {
		cfg := offlineConfig(offline)
		cfg.Models.Quick = quick
		e, warns := newAgentEnv(t, cfg, 0, files)
		if len(warns) != 0 {
			t.Fatalf("profile warnings: %v", warns)
		}
		return e
	}

	t.Run("startup flag", func(t *testing.T) {
		e := newEnv(t, true, "far")
		err := e.SetStartupAgent("r-quick")
		if err == nil {
			t.Fatal("SetStartupAgent = nil, want a refusal")
		}
		for _, want := range []string{"--agent", "r-quick", `"far"`, "not on this machine"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q lacks %q", err, want)
			}
		}
		if _, ok := e.activeProfile(); ok {
			t.Error("the refused profile became active")
		}
		if len(e.fake.Requests()) != 0 || e.built != "" {
			t.Error("a provider was built or called")
		}
	})
	t.Run("runtime switch", func(t *testing.T) {
		e := newEnv(t, true, "far")
		err := e.SetAgent("r-quick")
		if err == nil || !strings.Contains(err.Error(), `"far"`) || !strings.Contains(err.Error(), "not on this machine") {
			t.Fatalf("SetAgent = %v, want a refusal naming far", err)
		}
		if _, ok := e.activeProfile(); ok {
			t.Error("the refused profile became active")
		}
		if e.built != "" {
			t.Errorf("a provider was built for %q", e.built)
		}
	})
	t.Run("offline off", func(t *testing.T) {
		e := newEnv(t, false, "far")
		if err := e.SetAgent("r-quick"); err != nil {
			t.Errorf("SetAgent = %v, want nil", err)
		}
	})
	t.Run("loopback quick", func(t *testing.T) {
		e := newEnv(t, true, "loc2")
		if err := e.SetAgent("r-quick"); err != nil {
			t.Errorf("SetAgent = %v, want nil", err)
		}
	})
}

// TestOfflineRuntimeGuard: entry points GetActiveModel and Submit's builder step.
// Even when the start check is bypassed (main set to a remote endpoint directly),
// no provider is built for it: GetActiveModel returns nil and the builder is
// never called.
func TestOfflineRuntimeGuard(t *testing.T) {
	cfg := offlineConfig(true)
	cfg.Provider.Default = "far"
	a, b := newOfflineApp(t, cfg)
	if m := a.GetActiveModel(offlineKeys); m != nil {
		t.Errorf("GetActiveModel = %T, want nil for a remote main", m)
	}
	b.noRequests(t)

	// Control: loopback main builds.
	cfg.Provider.Default = "loc"
	c, cb := newOfflineApp(t, cfg)
	if m := c.GetActiveModel(offlineKeys); m == nil {
		t.Error("control: GetActiveModel = nil for a loopback main")
	}
	if got := cb.built(); len(got) != 1 || got[0] != "loc" {
		t.Errorf("control: built %q, want [loc]", got)
	}
}

// TestOfflineModelChoices: entry point ModelChoices. Offline leaves out every
// remote endpoint; with offline off all four are listed.
func TestOfflineModelChoices(t *testing.T) {
	names := func(cs []Choice) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.Endpoint)
		}
		return out
	}
	on, _ := newOfflineApp(t, offlineConfig(true))
	if got, want := names(on.ModelChoices()), []string{"loc", "loc2"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("offline choices = %v, want %v", got, want)
	}
	off, _ := newOfflineApp(t, offlineConfig(false))
	if got, want := names(off.ModelChoices()), []string{"far", "far2", "loc", "loc2"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("offline off choices = %v, want %v", got, want)
	}
}

// TestOfflineSetMain: entry points SetMainEndpoint and SetMainModel (/model). A
// remote endpoint is refused with an error naming /model and the endpoint, the
// override is unchanged and no provider is built; SetMainModel refuses it even
// though the endpoint discovers. A loopback endpoint is accepted. With offline off
// the remote endpoint is accepted (regression).
func TestOfflineSetMain(t *testing.T) {
	a, b := newOfflineApp(t, offlineConfig(true))
	for name, call := range map[string]func() error{
		"SetMainEndpoint": func() error { return a.SetMainEndpoint("far") },
		"SetMainModel":    func() error { return a.SetMainModel("far", "other-id") },
	} {
		err := call()
		if err == nil {
			t.Errorf("%s(far) = nil, want a refusal", name)
			continue
		}
		for _, want := range []string{"offline:", "/model", `"far"`, "not on this machine"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s error %q lacks %q", name, err, want)
			}
		}
	}
	if got := a.mainEndpoint(); got != "loc" {
		t.Errorf("main endpoint = %q after the refusals, want loc", got)
	}
	b.noRequests(t)

	if err := a.SetMainEndpoint("loc2"); err != nil {
		t.Errorf("SetMainEndpoint(loc2) = %v, want nil", err)
	}
	if got := a.mainEndpoint(); got != "loc2" {
		t.Errorf("main endpoint = %q, want loc2", got)
	}

	c, _ := newOfflineApp(t, offlineConfig(false))
	if err := c.SetMainEndpoint("far"); err != nil {
		t.Errorf("offline off: SetMainEndpoint(far) = %v, want nil", err)
	}
}

// TestOfflineResumeMainChoice: entry point restoreMainChoice, the resume route. A
// session log whose last model_changed names a remote endpoint is not applied
// offline: the override stays unset and the notice says why. Offline off applies it.
func TestOfflineResumeMainChoice(t *testing.T) {
	a, _ := newOfflineApp(t, offlineConfig(true))
	path := writeModelLog(t, a, [2]string{"far", "far-model"})
	applied, notice := a.restoreMainChoice(path, nil)
	if applied {
		t.Error("restoreMainChoice applied a remote endpoint offline")
	}
	if !strings.Contains(notice, "far") || !strings.Contains(notice, "offline") {
		t.Errorf("notice = %q, want it to name far and offline", notice)
	}
	if got := a.mainEndpoint(); got != "loc" {
		t.Errorf("main endpoint = %q, want loc", got)
	}

	b, _ := newOfflineApp(t, offlineConfig(false))
	path = writeModelLog(t, b, [2]string{"far", "far-model"})
	if applied, _ := b.restoreMainChoice(path, nil); !applied {
		t.Error("offline off: restoreMainChoice did not apply the endpoint")
	}
}

// TestOfflineDiscoverChoices: entry point DiscoverChoices. Offline, the remote
// discover endpoint is never asked (no fetch is made for its base URL) while the
// loopback one is; offline off asks both.
func TestOfflineDiscoverChoices(t *testing.T) {
	for _, tc := range []struct {
		name            string
		offline         bool
		wantLocal, want int
	}{
		{"offline", true, 1, 0},
		{"offline off (regression)", false, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeDiscovery{ids: map[string][]string{
				localURL:  {"qwen-x"},
				remoteURL: {"rem-two"},
			}}
			s := newDiscoveryApp(t, f)
			s.cfg.Provider.Offline = tc.offline
			choices, failures, _ := s.DiscoverChoices()
			if n := f.asked(localURL); n != tc.wantLocal {
				t.Errorf("local asked %d times, want %d", n, tc.wantLocal)
			}
			if n := f.asked(remoteURL); n != tc.want {
				t.Errorf("remote asked %d times, want %d", n, tc.want)
			}
			if len(failures) != 0 {
				t.Errorf("failures = %+v, want none", failures)
			}
			for _, c := range choices {
				if tc.offline && c.Endpoint == "remote" {
					t.Errorf("offline: a remote row was offered: %+v", c)
				}
			}
		})
	}
}

// TestOfflineFallbackSkip: entry point resolveFallback. A remote fallback entry is
// skipped offline and the next loopback one is used; with only remote entries
// there is no fallback; the builder is never called for a remote one. Offline off
// uses the first entry (regression).
func TestOfflineFallbackSkip(t *testing.T) {
	for _, tc := range []struct {
		name     string
		offline  bool
		fallback []string
		want     string // "" means none
		built    []string
	}{
		{"remote then loopback", true, []string{"far", "loc2"}, "loc2", []string{"loc2"}},
		{"only remote", true, []string{"far", "far2"}, "", nil},
		{"offline off", false, []string{"far", "loc2"}, "far", []string{"far"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := offlineConfig(tc.offline)
			cfg.Models.Fallback = tc.fallback
			a, b := newOfflineApp(t, cfg)
			got := a.resolveFallback(offlineKeys, "loc")
			switch {
			case tc.want == "" && got != nil:
				t.Errorf("resolveFallback = %q, want none", got.endpoint)
			case tc.want != "" && (got == nil || got.endpoint != tc.want):
				t.Errorf("resolveFallback = %v, want %q", got, tc.want)
			}
			if gotBuilt := strings.Join(b.built(), ","); gotBuilt != strings.Join(tc.built, ",") {
				t.Errorf("built %q, want %q", gotBuilt, tc.built)
			}
		})
	}
}

// TestOfflineCompactModel: entry point buildCompactModel (and compactRoleFor
// over it). A remote compact endpoint is not built offline: the model is nil with
// the reason "offline", the role reads unusable (so the summary goes to main),
// and the builder is not called. Offline off builds it.
func TestOfflineCompactModel(t *testing.T) {
	a, b := newOfflineApp(t, offlineConfig(true))
	pm, _, reason := a.buildCompactModel(offlineKeys, "far")
	if pm != nil || reason != "offline" {
		t.Errorf("buildCompactModel(far) = (%v, %q), want (nil, offline)", pm, reason)
	}
	a.cfg.Models.Compact = "far"
	if ep, _, unusable := a.compactRoleFor(offlineKeys, "loc", "loc-model"); ep != "far" || !unusable {
		t.Errorf("compactRoleFor = (%q, unusable %v), want (far, true)", ep, unusable)
	}
	b.noRequests(t)

	// Control: a loopback compact endpoint builds.
	if pm, _, reason := a.buildCompactModel(offlineKeys, "loc2"); pm == nil || reason != "" {
		t.Errorf("buildCompactModel(loc2) = (%v, %q), want a model", pm, reason)
	}

	c, _ := newOfflineApp(t, offlineConfig(false))
	if pm, _, reason := c.buildCompactModel(offlineKeys, "far"); pm == nil || reason != "" {
		t.Errorf("offline off: buildCompactModel(far) = (%v, %q), want a model", pm, reason)
	}
}

// TestOfflineBuildProviderRefusal: entry point buildProvider. A remote endpoint
// gets the offline error and the builder is not called; a builder error for a
// loopback endpoint is passed through.
func TestOfflineBuildProviderRefusal(t *testing.T) {
	a, b := newOfflineApp(t, offlineConfig(true))
	_, err := a.buildProvider("far", a.cfg.Provider.Endpoints["far"], "k")
	if err == nil || !strings.Contains(err.Error(), "offline:") || !strings.Contains(err.Error(), `"far"`) {
		t.Errorf("buildProvider(far) = %v, want the offline refusal", err)
	}
	b.noRequests(t)

	boom := errors.New("boom")
	a.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return nil, boom
	}
	if _, err := a.buildProvider("loc", a.cfg.Provider.Endpoints["loc"], ""); !errors.Is(err, boom) {
		t.Errorf("buildProvider(loc) = %v, want the builder's error", err)
	}
}
