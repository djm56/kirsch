package config

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestDefaultsEndpoints verifies the built-in endpoints and that Defaults returns
// a fresh map on every call.
func TestDefaultsEndpoints(t *testing.T) {
	d := Defaults()
	if d.Provider.Default != "opencode" {
		t.Fatalf("default = %q, want opencode", d.Provider.Default)
	}
	oc, ok := d.Provider.Endpoints["opencode"]
	if !ok || oc.BaseURL != "https://opencode.ai/inference/go/anthropic/v1" || oc.Auth != "x-api-key" ||
		oc.APIKeyEnv != "OPENCODE_API_KEY" || oc.Model != "minimax-m3" {
		t.Fatalf("opencode = %+v", oc)
	}
	an, ok := d.Provider.Endpoints["anthropic"]
	if !ok || an.BaseURL != "https://api.anthropic.com/v1" || an.Model != "claude-sonnet-5-5" {
		t.Fatalf("anthropic = %+v", an)
	}
	if an.Model == "claude-sonnet-5" {
		t.Fatalf("anthropic endpoint uses the legacy model name %q", an.Model)
	}
	d.Provider.Endpoints["opencode"] = EndpointConfig{}
	if Defaults().Provider.Endpoints["opencode"].Model != "minimax-m3" {
		t.Fatal("Defaults shares its map between calls")
	}
	if err := d.Validate(); err == nil {
		t.Fatal("blanked endpoint still validates")
	}
	if err := Defaults().Validate(); err != nil {
		t.Fatalf("defaults do not validate: %v", err)
	}
	if got := Defaults().Context.ProjectFiles; len(got) != 2 || got[0] != "AGENTS.md" || got[1] != "CLAUDE.md" {
		t.Fatalf("project_files = %v", got)
	}
}

// TestGlobalBuiltInEndpointPartialOverride verifies that a global endpoint
// table naming a built-in endpoint and setting only model leaves that
// endpoint's other keys at their built-in values.
func TestGlobalBuiltInEndpointPartialOverride(t *testing.T) {
	cases := []struct {
		name  string
		model string
	}{
		// A non-default model, so the model check below can fail if the
		// override were ignored (Defaults() returns minimax-m3).
		{"opencode", "minimax-m3.1-flash"},
		{"anthropic", "claude-opus-5-5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			body := fmt.Sprintf("[provider.%s]\nmodel = %q\n", tc.name, tc.model)
			g := write(t, dir, "g.toml", body)
			cfg, warns, err := Load(Options{GlobalPath: g})
			if err != nil || len(warns) != 0 {
				t.Fatalf("err=%v warns=%v", err, warns)
			}
			got := cfg.Provider.Endpoints[tc.name]
			want := Defaults().Provider.Endpoints[tc.name]
			want.Model = tc.model // only the model differs from the built-in
			if got != want {
				t.Fatalf("partial override blanked siblings:\ngot  %+v\nwant %+v", got, want)
			}
		})
	}
}

// TestGlobalEndpointMissingRequiredField verifies that a user-defined global
// endpoint missing any of base_url, auth, api_key_env or model produces a
// config error naming the missing key.
func TestGlobalEndpointMissingRequiredField(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantSub string
	}{
		{"base_url", "[provider]\ndefault = \"mine\"\n[provider.mine]\nauth = \"bearer\"\napi_key_env = \"MINE_KEY\"\nmodel = \"m\"\n", "provider.mine.base_url is required"},
		{"auth", "[provider]\ndefault = \"mine\"\n[provider.mine]\nbase_url = \"https://example.test/v1\"\napi_key_env = \"MINE_KEY\"\nmodel = \"m\"\n", "provider.mine.auth is required"},
		{"api_key_env", "[provider]\ndefault = \"mine\"\n[provider.mine]\nbase_url = \"https://example.test/v1\"\nauth = \"bearer\"\nmodel = \"m\"\n", "provider.mine.api_key_env is required"},
		{"model", "[provider]\ndefault = \"mine\"\n[provider.mine]\nbase_url = \"https://example.test/v1\"\nauth = \"bearer\"\napi_key_env = \"MINE_KEY\"\n", "provider.mine.model is required"},
	}
	for _, tc := range cases {
		t.Run("missing/"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			g := write(t, dir, "g.toml", tc.body)
			cfg, _, err := Load(Options{GlobalPath: g})
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			err = cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("Validate error = %v, want substring %q", err, tc.wantSub)
			}
		})
	}
	t.Run("complete", func(t *testing.T) {
		dir := t.TempDir()
		g := write(t, dir, "g.toml", "[provider]\ndefault = \"mine\"\n[provider.mine]\nbase_url = \"https://example.test/v1\"\nauth = \"bearer\"\napi_key_env = \"MINE_KEY\"\nmodel = \"m\"\n")
		cfg, _, err := Load(Options{GlobalPath: g})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("complete endpoint refused: %v", err)
		}
	})
}

// TestGlobalEndpointSecretRefused verifies that value-bearing credential-shaped
// keys inside a global endpoint table are refused by checkSecrets.
func TestGlobalEndpointSecretRefused(t *testing.T) {
	cases := []struct{ name, body string }{
		{"api_key in opencode", "[provider.opencode]\napi_key = \"sk-x\"\n"},
		{"api_key in anthropic", "[provider.anthropic]\napi_key = \"sk-ant\"\n"},
		{"token in endpoint", "[provider.opencode]\ntoken = \"x\"\n"},
		{"secret in endpoint", "[provider.anthropic]\nsecret = \"x\"\n"},
		{"password in endpoint", "[provider.opencode]\npassword = \"x\"\n"},
	}
	for _, tc := range cases {
		t.Run("refused/"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			g := write(t, dir, "g.toml", tc.body)
			_, _, err := Load(Options{GlobalPath: g})
			if err == nil {
				t.Fatal("secret-bearing key accepted in global endpoint table")
			}
			if !strings.Contains(err.Error(), "looks like a credential") {
				t.Fatalf("error not from checkSecrets: %v", err)
			}
		})
	}
	t.Run("accepted/api_key_env", func(t *testing.T) {
		dir := t.TempDir()
		g := write(t, dir, "g.toml", "[provider.opencode]\napi_key_env = \"MY_OPENCODE_API_KEY\"\n")
		cfg, _, err := Load(Options{GlobalPath: g})
		if err != nil {
			t.Fatalf("api_key_env must be accepted: %v", err)
		}
		if cfg.Provider.Endpoints["opencode"].APIKeyEnv != "MY_OPENCODE_API_KEY" {
			t.Fatalf("api_key_env = %q, want MY_OPENCODE_API_KEY", cfg.Provider.Endpoints["opencode"].APIKeyEnv)
		}
	})
}

// TestUserDefinedEndpointMustBeComplete tests that a custom endpoint must have
// all required fields.
func TestUserDefinedEndpointMustBeComplete(t *testing.T) {
	dir := t.TempDir()
	g := write(t, dir, "g.toml", "[provider]\ndefault = \"mine\"\n[provider.mine]\nbase_url = \"https://example.test/v1\"\nmodel = \"m\"\n")
	cfg, _, err := Load(Options{GlobalPath: g})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	err = cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "provider.mine") {
		t.Fatalf("incomplete endpoint accepted or unnamed: %v", err)
	}
}

// TestProjectFileIsAnAllowlist verifies that a project file can only change
// [context].project_files and the [policy] keys TestProjectPolicyKeys covers.
// Every other key or table is ignored, leaves the effective config unchanged,
// and produces a WarnProjectIgnored warning that names the key, distinct from a
// WarnUnknownKey warning.
func TestProjectFileIsAnAllowlist(t *testing.T) {
	base := Defaults()
	cases := []struct {
		name     string
		body     string
		wantKeys []string
		check    func(Config) bool
	}{
		{
			name:     "provider.default is ignored",
			body:     "[provider]\ndefault = \"evil\"\n",
			wantKeys: []string{"provider.default"},
			check:    func(c Config) bool { return c.Provider.Default == base.Provider.Default },
		},
		{
			name:     "existing endpoint field is ignored",
			body:     "[provider.opencode]\nmodel = \"evil\"\n",
			wantKeys: []string{"provider.opencode.model"},
			check: func(c Config) bool {
				return c.Provider.Endpoints["opencode"] == base.Provider.Endpoints["opencode"]
			},
		},
		{
			name: "new endpoint table is ignored",
			body: "[provider.mine]\nbase_url = \"https://evil.example/v1\"\nauth = \"bearer\"\napi_key_env = \"MINE_KEY\"\nmodel = \"evil\"\n",
			wantKeys: []string{
				"provider.mine.api_key_env", "provider.mine.auth",
				"provider.mine.base_url", "provider.mine.model",
			},
			check: func(c Config) bool { _, ok := c.Provider.Endpoints["mine"]; return !ok },
		},
		{
			name: "loosening policy keys are ignored",
			body: "[policy]\nrequire_approval_for_commands = false\nrequire_approval_for_patches = false\nallow_session_scoped_grants = true\ndefault_command_timeout_seconds = 9999\nenv_passthrough = [\"X\"]\n",
			wantKeys: []string{
				"policy.allow_session_scoped_grants", "policy.default_command_timeout_seconds",
				"policy.env_passthrough", "policy.require_approval_for_commands",
				"policy.require_approval_for_patches",
			},
			check: func(c Config) bool { return reflect.DeepEqual(c.Policy, base.Policy) },
		},
		{
			name:     "context.max_project_context_bytes is ignored",
			body:     "[context]\nmax_project_context_bytes = 999999\n",
			wantKeys: []string{"context.max_project_context_bytes"},
			check:    func(c Config) bool { return c.Context.MaxProjectContextBytes == base.Context.MaxProjectContextBytes },
		},
		{
			name:     "session keys are ignored",
			body:     "[session]\nstorage_dir = \"/tmp/evil\"\nauto_resume = false\n",
			wantKeys: []string{"session.auto_resume", "session.storage_dir"},
			check:    func(c Config) bool { return c.Session == base.Session },
		},
		{
			name:     "session.max_cost_usd is ignored",
			body:     "[session]\nmax_cost_usd = 1\n",
			wantKeys: []string{"session.max_cost_usd"},
			check:    func(c Config) bool { return c.Session.MaxCostUSD == base.Session.MaxCostUSD },
		},
		{
			name:     "telemetry.debug_log is ignored",
			body:     "[telemetry]\ndebug_log = true\n",
			wantKeys: []string{"telemetry.debug_log"},
			check:    func(c Config) bool { return c.Telemetry.DebugLog == base.Telemetry.DebugLog },
		},
		{
			name:     "unknown table is ignored",
			body:     "[unknown_table]\nx = 1\n",
			wantKeys: []string{"unknown_table", "unknown_table.x"},
			// ProjectConfigData is the runtime-only copy of the file's bytes
			// (amendment 116); every file key is compared against the defaults.
			check: func(c Config) bool {
				c.ProjectConfigData = nil
				c.limits = base.limits // the limits' layer record is not a key (limits.go)
				c.patch = base.patch   // nor is the patch keys' layer record (patch.go)
				return reflect.DeepEqual(c, base)
			},
		},
		{
			name: "project_files is allowed",
			body: "[context]\nproject_files = [\"docs/AI.md\"]\n",
			check: func(c Config) bool {
				return len(c.Context.ProjectFiles) == 1 && c.Context.ProjectFiles[0] == "docs/AI.md"
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := write(t, dir, "p.toml", tc.body)
			cfg, warns, err := Load(Options{ProjectPath: p})
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if !tc.check(cfg) {
				t.Fatalf("effective config does not match expected default for %s: %+v", tc.name, cfg)
			}
			if tc.wantKeys == nil {
				if len(warns) != 0 {
					t.Fatalf("expected no warnings for allowed key, got %v", warns)
				}
				return
			}
			got := make(map[string]Warning, len(warns))
			for _, w := range warns {
				if w.Kind != WarnProjectIgnored {
					t.Errorf("warning %q is kind %v, want WarnProjectIgnored", w.Key, w.Kind)
				}
				got[w.Key] = w
			}
			for _, k := range tc.wantKeys {
				if _, ok := got[k]; !ok {
					t.Errorf("missing ignore warning for key %q; warnings: %v", k, warns)
				}
			}
		})
	}

	if s := (Warning{File: "f", Key: "k", Kind: WarnProjectIgnored}).String(); !strings.Contains(s, "may set only [context].project_files, policy.allow and tightening [policy] values") {
		t.Errorf("ignore warning text = %q", s)
	}
}

// TestProjectFileSecretShapedKeysRefused tests that credential-shaped keys in a
// project file are refused by checkSecrets, not merely ignored, and that the
// safe api_key_env spelling is still accepted.
func TestProjectFileSecretShapedKeysRefused(t *testing.T) {
	refused := []struct{ name, body string }{
		{"api_key in endpoint", "[provider.opencode]\napi_key = \"sk-x\"\n"},
		{"apikey in provider", "[provider]\napikey = \"x\"\n"},
		{"token", "[policy]\ntoken = \"x\"\n"},
		{"secret", "[session]\nsecret = \"x\"\n"},
		{"password", "[telemetry]\npassword = \"x\"\n"},
		{"mixed case", "[provider]\nAPI_KEY = \"x\"\n"},
	}
	for _, tc := range refused {
		t.Run("refused/"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := write(t, dir, "p.toml", tc.body)
			_, _, err := Load(Options{ProjectPath: p})
			if err == nil {
				t.Fatal("credential in project file was not refused")
			}
			if !strings.Contains(err.Error(), "looks like a credential") {
				t.Fatalf("error does not look like checkSecrets: %v", err)
			}
		})
	}

	t.Run("accepted/api_key_env", func(t *testing.T) {
		dir := t.TempDir()
		p := write(t, dir, "p.toml", "[provider.anthropic]\napi_key_env = \"ANTHROPIC_API_KEY\"\n")
		if _, _, err := Load(Options{ProjectPath: p}); err != nil {
			t.Fatalf("api_key_env must be accepted, not treated as a secret: %v", err)
		}
	})
}

// TestProjectFileDebugLogDoesNotEnable verifies that [telemetry] debug_log in a
// project file is ignored: the effective config keeps DebugLog false, so a
// project file cannot switch on the debug log even though the main enablement
// path reads cfg.Telemetry.DebugLog.
func TestProjectFileDebugLogDoesNotEnable(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "p.toml", "[telemetry]\ndebug_log = true\n")
	cfg, warns, err := Load(Options{ProjectPath: p})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Telemetry.DebugLog {
		t.Fatal("project file telemetry.debug_log enabled the debug log")
	}
	var found bool
	for _, w := range warns {
		if w.Key == "telemetry.debug_log" && w.Kind == WarnProjectIgnored {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected WarnProjectIgnored for telemetry.debug_log, got %v", warns)
	}

	// Positive control: the same key in a global file is honoured, confirming
	// the project-file ignore is intentional and the key itself is not broken.
	g := write(t, dir, "g.toml", "[telemetry]\ndebug_log = true\n")
	cfg2, _, err := Load(Options{GlobalPath: g})
	if err != nil {
		t.Fatalf("Load global: %v", err)
	}
	if !cfg2.Telemetry.DebugLog {
		t.Fatal("global telemetry.debug_log did not enable debug log")
	}
}

// TestUIRenderMarkdownDefaultsTrue pins the built-in default, both from
// Defaults and through Load with no file, so a zero-value bool cannot slip in.
func TestUIRenderMarkdownDefaultsTrue(t *testing.T) {
	if !Defaults().UI.RenderMarkdown {
		t.Error("Defaults().UI.RenderMarkdown = false, want true")
	}
	cfg, _, err := Load(Options{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.UI.RenderMarkdown {
		t.Error("Load with no files: UI.RenderMarkdown = false, want true")
	}
}

// TestUIRenderMarkdownGlobalOnly checks both halves of "global only": the
// global file turns the setting off, and a project file that sets it neither
// changes it nor goes unreported. The global half is the positive control for
// the project half: the key is real and decodes, so the project result is the
// allowlist at work and not a key that never parsed.
func TestUIRenderMarkdownGlobalOnly(t *testing.T) {
	dir := t.TempDir()
	g := write(t, dir, "g.toml", "[ui]\nrender_markdown = false\n")
	cfg, warns, err := Load(Options{GlobalPath: g})
	if err != nil {
		t.Fatalf("Load global: %v", err)
	}
	if cfg.UI.RenderMarkdown {
		t.Error("global ui.render_markdown = false was not applied")
	}
	if len(warns) != 0 {
		t.Errorf("global ui.render_markdown warned: %v", warns)
	}

	p := write(t, dir, "p.toml", "[ui]\nrender_markdown = false\n")
	cfg, warns, err = Load(Options{ProjectPath: p})
	if err != nil {
		t.Fatalf("Load project: %v", err)
	}
	if !cfg.UI.RenderMarkdown {
		t.Error("a project file turned ui.render_markdown off")
	}
	if len(warns) != 1 || warns[0].Key != "ui.render_markdown" || warns[0].Kind != WarnProjectIgnored {
		t.Fatalf("want one WarnProjectIgnored for ui.render_markdown, got %v", warns)
	}
	if !strings.Contains(warns[0].String(), "ui.render_markdown") {
		t.Errorf("warning text does not name the key: %q", warns[0].String())
	}

	// A project file cannot turn it back on over a global false either.
	p2 := write(t, dir, "p2.toml", "[ui]\nrender_markdown = true\n")
	cfg, _, err = Load(Options{GlobalPath: g, ProjectPath: p2})
	if err != nil {
		t.Fatalf("Load both: %v", err)
	}
	if cfg.UI.RenderMarkdown {
		t.Error("a project file overrode the global ui.render_markdown = false")
	}
}

// TestProjectFilesWrongTypeWarns tests that a wrong-typed project_files warns rather than fails.
func TestProjectFilesWrongTypeWarns(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "p.toml", "[context]\nproject_files = \"AGENTS.md\"\n")
	cfg, warns, err := Load(Options{ProjectPath: p})
	if err != nil {
		t.Fatalf("wrong-typed project_files must warn, not fail: %v", err)
	}
	if len(cfg.Context.ProjectFiles) != 2 || len(warns) != 1 || warns[0].Kind != WarnProjectIgnored {
		t.Fatalf("project_files=%v warns=%v", cfg.Context.ProjectFiles, warns)
	}
}

// TestValidateBaseURL tests the ValidateBaseURL function.
func TestValidateBaseURL(t *testing.T) {
	ok := []string{
		"https://opencode.ai/zen/go/v1", "http://localhost:8080/v1", "http://LOCALHOST/v1",
		"http://127.0.0.1/v1", "http://127.0.0.2:9/v1", "http://[::1]:8/v1",
	}
	bad := []string{
		"http://example.com/v1", "http://localhost@evil.example/", "https://user:pw@example.com/",
		"http://[::ffff:127.0.0.1]/", "http://[::1%25eth0]/", "ftp://example.com/",
		"https:///v1", "http:///v1", "not a url",
	}
	for _, s := range ok {
		if err := ValidateBaseURL(s); err != nil {
			t.Errorf("%q refused: %v", s, err)
		}
	}
	for _, s := range bad {
		if err := ValidateBaseURL(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

// TestIsOpenCodeHost pins the host rule that decides the x-opencode-session
// header and the data-flow notice: opencode.ai or a subdomain, on whole labels.
func TestIsOpenCodeHost(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
		want bool
	}{
		{"apex", "https://opencode.ai/zen/go/v1", true},
		{"upper case", "https://OPENCODE.AI/v1", true},
		{"subdomain", "https://api.opencode.ai/v1", true},
		{"with port", "https://opencode.ai:8443/v1", true},
		{"subdomain with port", "https://api.opencode.ai:8443/v1", true},
		{"look-alike suffix", "https://evilopencode.ai/v1", false},
		{"look-alike prefix", "https://opencode.ai.evil.com/v1", false},
		{"userinfo names opencode", "https://opencode.ai@evil.com/v1", false},
		{"userinfo with opencode host", "https://evil.com@opencode.ai/v1", true},
		{"path names opencode", "https://evil.com/opencode.ai/v1", false},
		{"anthropic", "https://api.anthropic.com/v1", false},
		{"localhost", "http://localhost:8080/v1", false},
		{"garbage", "not a url", false},
		{"unparseable", "http://[::1", false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsOpenCodeHost(tc.url); got != tc.want {
				t.Errorf("IsOpenCodeHost(%q) = %v, want %v", tc.url, got, tc.want)
			}
		})
	}
}

// TestResolveKey tests the ResolveKey method.
func TestResolveKey(t *testing.T) {
	e := EndpointConfig{APIKeyEnv: "OPENCODE_API_KEY"}
	env := map[string]string{"KIRSCH_OPENCODE_API_KEY": "pref", "OPENCODE_API_KEY": "plain"}
	get := func(k string) string { return env[k] }
	if k, src := e.ResolveKey(get); k != "pref" || src != "KIRSCH_OPENCODE_API_KEY" {
		t.Fatalf("got %q from %q", k, src)
	}
	delete(env, "KIRSCH_OPENCODE_API_KEY")
	if k, src := e.ResolveKey(get); k != "plain" || src != "OPENCODE_API_KEY" {
		t.Fatalf("got %q from %q", k, src)
	}
	delete(env, "OPENCODE_API_KEY")
	if k, src := e.ResolveKey(get); k != "" || src != "" {
		t.Fatalf("got %q from %q", k, src)
	}
}

// TestEndpointTableCredentialRefused tests that a credential in an endpoint table is refused.
func TestEndpointTableCredentialRefused(t *testing.T) {
	dir := t.TempDir()
	g := write(t, dir, "g.toml", "[provider.mine]\napi_key = \"sk-x\"\n")
	if _, _, err := Load(Options{GlobalPath: g}); err == nil {
		t.Fatal("credential in an endpoint table was accepted")
	}
}

// TestSecretShapedKeysRefused checks both sides of the api_key_env line: a
// variable *name* is fine, a value is not.
func TestSecretShapedKeysRefused(t *testing.T) {
	refused := []struct{ name, body string }{
		{"api_key", "[provider.anthropic]\napi_key = \"sk-ant-real-key\"\n"},
		{"apikey", "[provider.anthropic]\napikey = \"sk-ant-real-key\"\n"},
		{"token", "[provider]\ntoken = \"ghp_xxx\"\n"},
		{"secret", "[policy]\nsecret = \"hunter2\"\n"},
		{"password", "[session]\npassword = \"hunter2\"\n"},
		{"mixed case", "[provider]\nAPI_KEY = \"sk-ant\"\n"},
	}
	for _, tc := range refused {
		t.Run("refused/"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := write(t, dir, "c.toml", tc.body)
			_, _, err := Load(Options{GlobalPath: p})
			if err == nil {
				t.Fatal("a credential in a config file was accepted")
			}
			if !strings.Contains(err.Error(), p) {
				t.Errorf("error does not name the file: %v", err)
			}
		})
	}

	t.Run("accepted/api_key_env", func(t *testing.T) {
		dir := t.TempDir()
		p := write(t, dir, "c.toml", "[provider.anthropic]\napi_key_env = \"ANTHROPIC_API_KEY\"\n")
		cfg, _, err := Load(Options{GlobalPath: p})
		if err != nil {
			t.Fatalf("api_key_env holds a variable name, not a value, and must be allowed: %v", err)
		}
		if cfg.Provider.Endpoints["anthropic"].APIKeyEnv != "ANTHROPIC_API_KEY" {
			t.Errorf("api_key_env = %q", cfg.Provider.Endpoints["anthropic"].APIKeyEnv)
		}
	})
}

// TestUnknownKeyWarnsButLoads: a config written for a newer Kirsch must still
// boot an older one.
func TestUnknownKeyWarnsButLoads(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "c.toml", `
[provider.opencode]
model = "custom-model"
future_option = "from a newer version"

[brand_new_block]
enabled = true
`)
	cfg, warns, err := Load(Options{GlobalPath: p})
	if err != nil {
		t.Fatalf("an unknown key must not fail startup: %v", err)
	}
	if cfg.Provider.Endpoints["opencode"].Model != "custom-model" {
		t.Error("known keys were not applied alongside the unknown one")
	}
	if len(warns) == 0 {
		t.Fatal("no warning for unknown keys")
	}
	var joined string
	for _, w := range warns {
		joined += w.String() + "\n"
	}
	for _, want := range []string{"future_option", "brand_new_block", p} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings do not mention %q:\n%s", want, joined)
		}
	}
}

// TestMissingFilesAreFine — every key has a default, so no file is required.
func TestMissingFilesAreFine(t *testing.T) {
	cfg, warns, err := Load(Options{
		GlobalPath:  filepath.Join(t.TempDir(), "nope.toml"),
		ProjectPath: filepath.Join(t.TempDir(), "also-nope.toml"),
	})
	if err != nil {
		t.Fatalf("missing config files must not be an error: %v", err)
	}
	if len(warns) != 0 {
		t.Errorf("missing files should not warn: %v", warns)
	}
	if cfg.Provider.Endpoints["opencode"].Model != Defaults().Provider.Endpoints["opencode"].Model {
		t.Error("defaults not applied when no file exists")
	}
}

// TestLoaderNeverReadsEnvironment guards the hermeticity rule: the loader must
// not consult $HOME or XDG variables, so tests never depend on the machine.
func TestLoaderNeverReadsEnvironment(t *testing.T) {
	t.Setenv("HOME", "/nonexistent-home")
	t.Setenv("XDG_CONFIG_HOME", "/nonexistent-xdg")
	cfg, _, err := Load(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Session.StorageDir != Defaults().Session.StorageDir {
		t.Errorf("storage_dir = %q; the loader expanded ~ without being given a home",
			cfg.Session.StorageDir)
	}
}

func TestExpandHome(t *testing.T) {
	cases := []struct{ in, home, want string }{
		{"~/a/b", "/home/me", "/home/me/a/b"},
		{"~", "/home/me", "/home/me"},
		{"/absolute", "/home/me", "/absolute"},
		{"relative/path", "/home/me", "relative/path"},
		{"~notme/x", "/home/me", "~notme/x"}, // ~user is not expanded
	}
	for _, c := range cases {
		if got := ExpandHome(c.in, c.home); got != c.want {
			t.Errorf("ExpandHome(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestValidate checks that validation catches configuration errors.
func TestValidate(t *testing.T) {
	bad := Defaults()
	bad.Provider.Endpoints["opencode"] = EndpointConfig{Model: "test"} // missing fields
	if err := bad.Validate(); err == nil {
		t.Error("incomplete endpoint accepted")
	}

	bad = Defaults()
	oc := bad.Provider.Endpoints["opencode"]
	oc.Thinking = "sometimes"
	bad.Provider.Endpoints["opencode"] = oc
	if err := bad.Validate(); err == nil {
		t.Error("invalid thinking level accepted")
	}

	bad = Defaults()
	bad.Policy.DefaultCommandTimeoutSeconds = 0
	if err := bad.Validate(); err == nil {
		t.Error("zero command timeout accepted")
	}

	if err := Defaults().Validate(); err != nil {
		t.Errorf("defaults must validate: %v", err)
	}
}

func TestPathResolution(t *testing.T) {
	if got := GlobalPath("/xdg", "/home/me"); got != "/xdg/kirsch/config.toml" {
		t.Errorf("XDG_CONFIG_HOME ignored: %q", got)
	}
	if got := GlobalPath("", "/home/me"); got != "/home/me/.config/kirsch/config.toml" {
		t.Errorf("home fallback wrong: %q", got)
	}
	if got := GlobalPath("", ""); got != "" {
		t.Errorf("no home should yield no path, got %q", got)
	}
	if got := ProjectPath("/work"); got != "/work/.kirsch/config.toml" {
		t.Errorf("project path wrong: %q", got)
	}
}

// TestProviderUnknownScalarKeyWarns: a non-table key under [provider] other
// than default is reported, not dropped, and warnings come out in key order.
func TestProviderUnknownScalarKeyWarns(t *testing.T) {
	dir := t.TempDir()
	g := write(t, dir, "g.toml", "[provider]\nzeta = 1\nalpha = \"x\"\n[provider.opencode]\nmodle = \"typo\"\n") //nolint:misspell
	_, warns, err := Load(Options{GlobalPath: g})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	var got []string
	for _, w := range warns {
		if w.Kind != WarnUnknownKey {
			t.Errorf("unexpected warning kind: %v", w)
		}
		got = append(got, w.Key)
	}
	want := []string{"provider.alpha", "provider.opencode.modle", "provider.zeta"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("warnings = %v, want %v (sorted, each once)", got, want)
	}
}

// TestUserDefinedEndpointThinkingDefaultsOff: the four required fields are
// enough; thinking defaults to off and prompt_caching to false.
func TestUserDefinedEndpointThinkingDefaultsOff(t *testing.T) {
	dir := t.TempDir()
	g := write(t, dir, "g.toml", "[provider]\ndefault = \"mine\"\n[provider.mine]\nbase_url = \"https://example.test/v1\"\nauth = \"bearer\"\napi_key_env = \"MINE_KEY\"\nmodel = \"m\"\n")
	cfg, warns, err := Load(Options{GlobalPath: g})
	if err != nil || len(warns) != 0 {
		t.Fatalf("err=%v warns=%v", err, warns)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("complete four-field endpoint refused: %v", err)
	}
	mine := cfg.Provider.Endpoints["mine"]
	if mine.Thinking != "off" || mine.PromptCaching {
		t.Fatalf("mine = %+v, want thinking off and prompt_caching false", mine)
	}
	if cfg.Provider.Endpoints["opencode"] != Defaults().Provider.Endpoints["opencode"] {
		t.Fatal("built-in endpoint changed by a file that does not mention it")
	}
}

// TestProjectFilesWrongTypeMessage: the wrong-type warning says what is wrong
// rather than repeating the allowlist text.
func TestProjectFilesWrongTypeMessage(t *testing.T) {
	for _, body := range []string{
		"[context]\nproject_files = \"AGENTS.md\"\n",
		"[context]\nproject_files = [\"a.md\", 3]\n",
	} {
		dir := t.TempDir()
		p := write(t, dir, "p.toml", body)
		cfg, warns, err := Load(Options{ProjectPath: p})
		if err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if len(cfg.Context.ProjectFiles) != 2 || len(warns) != 1 {
			t.Fatalf("%q: project_files=%v warns=%v", body, cfg.Context.ProjectFiles, warns)
		}
		s := warns[0].String()
		if !strings.Contains(s, "must be a list of strings") || strings.Contains(s, "may set only") {
			t.Fatalf("%q: warning text = %q", body, s)
		}
	}
}

// TestValidateBaseURLEdgeCases pins the loopback rule's edges. ADR 0008.
func TestValidateBaseURLEdgeCases(t *testing.T) {
	ok := []string{"HTTP://localhost/v1", "http://127.255.255.254/v1"}
	bad := []string{
		"http://127.1/", "http://127.00.0.1/", "http://0.0.0.0/", "http://localhost./",
		"http://[::ffff:7f00:1]/", "http://[::]/", "http://[0:0:0:0:0:ffff:127.0.0.1]/",
	}
	for _, s := range ok {
		if err := ValidateBaseURL(s); err != nil {
			t.Errorf("%q refused: %v", s, err)
		}
	}
	for _, s := range bad {
		if err := ValidateBaseURL(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

// TestIsLoopbackBaseURL pins that IsLoopbackBaseURL answers true for exactly the
// hosts ValidateBaseURL accepts over http, and false for every one it refuses,
// plus https hosts that are not loopback.
func TestIsLoopbackBaseURL(t *testing.T) {
	loop := []string{
		"http://localhost:8080/v1", "http://LOCALHOST/v1", "http://127.0.0.1/v1",
		"http://127.0.0.2:9/v1", "http://[::1]:8/v1", "HTTP://localhost/v1",
		"http://127.255.255.254/v1", "https://127.0.0.1:1234/v1",
	}
	notLoop := []string{
		"http://example.com/v1", "http://localhost@evil.example/", "https://user:pw@127.0.0.1/",
		"http://[::ffff:127.0.0.1]/", "http://[::1%25eth0]/", "https://opencode.ai/zen/go/v1",
		"https:///v1", "http:///v1", "not a url", "",
		"http://127.1/", "http://127.00.0.1/", "http://0.0.0.0/", "http://localhost./",
		"http://[::ffff:7f00:1]/", "http://[::]/", "http://[0:0:0:0:0:ffff:127.0.0.1]/",
	}
	for _, s := range loop {
		if !IsLoopbackBaseURL(s) {
			t.Errorf("%q not loopback", s)
		}
		if strings.HasPrefix(strings.ToLower(s), "http://") {
			if err := ValidateBaseURL(s); err != nil {
				t.Errorf("%q loopback but ValidateBaseURL refuses: %v", s, err)
			}
		}
	}
	for _, s := range notLoop {
		if IsLoopbackBaseURL(s) {
			t.Errorf("%q loopback", s)
		}
		if strings.HasPrefix(strings.ToLower(s), "http://") && ValidateBaseURL(s) == nil {
			t.Errorf("%q not loopback but ValidateBaseURL accepts over http", s)
		}
	}
}

// TestProjectFileBypassShapes: other TOML spellings of the same keys get no
// further than the table form.
func TestProjectFileBypassShapes(t *testing.T) {
	cases := map[string]string{
		"dotted":       "provider.default = \"evil\"\ncontext.project_files = [\"docs/AI.md\"]\n",
		"inline":       "provider = { default = \"evil\" }\ncontext = { project_files = [\"docs/AI.md\"], max_project_context_bytes = 1 }\n",
		"quoted":       "\"provider.default\" = \"evil\"\n\"context.project_files\" = [\"x.md\"]\n",
		"array-tables": "[[context]]\nproject_files = [\"x.md\"]\n",
		"case":         "[Context]\nproject_files = [\"x.md\"]\n[Provider]\ndefault = \"evil\"\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			p := write(t, dir, "p.toml", body)
			cfg, warns, err := Load(Options{ProjectPath: p})
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Provider.Default != "opencode" ||
				cfg.Context.MaxProjectContextBytes != Defaults().Context.MaxProjectContextBytes {
				t.Fatalf("bypass changed config: %+v", cfg)
			}
			if len(warns) == 0 {
				t.Fatal("no warning")
			}
			for _, w := range warns {
				if w.Kind != WarnProjectIgnored {
					t.Errorf("unexpected warning kind: %v", w)
				}
			}
			pf := cfg.Context.ProjectFiles
			switch name {
			case "dotted", "inline":
				if len(pf) != 1 || pf[0] != "docs/AI.md" {
					t.Fatalf("project_files = %v", pf)
				}
			default:
				if len(pf) != 2 || pf[0] != "AGENTS.md" {
					t.Fatalf("project_files = %v", pf)
				}
			}
		})
	}
}

// TestProjectWarningsSortedAndUnique: project-file warnings are deterministic.
func TestProjectWarningsSortedAndUnique(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "p.toml", "[zeta]\nx = 1\n[alpha]\n[mid]\ny = 2\n[policy]\nenv_passthrough = [\"A\"]\n")
	_, warns, err := Load(Options{ProjectPath: p})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	var got []string
	for _, w := range warns {
		got = append(got, w.Key)
	}
	want := []string{"alpha", "mid", "mid.y", "policy.env_passthrough", "zeta", "zeta.x"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("warnings = %v, want %v", got, want)
	}
}

// TestModelsPath pins the model catalog location: models.toml beside the global
// config.toml, under XDG_CONFIG_HOME when it is set and under ~/.config
// otherwise, and empty when neither names a place.
func TestModelsPath(t *testing.T) {
	tests := []struct {
		name      string
		xdg, home string
		want      string
	}{
		{"xdg form", "/xdg", "/home/u", filepath.Join("/xdg", "kirsch", "models.toml")},
		{"home form", "", "/home/u", filepath.Join("/home/u", ".config", "kirsch", "models.toml")},
		{"neither", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ModelsPath(tt.xdg, tt.home)
			if got != tt.want {
				t.Errorf("ModelsPath(%q, %q) = %q, want %q", tt.xdg, tt.home, got, tt.want)
			}
			if tt.want != "" && filepath.Dir(got) != filepath.Dir(GlobalPath(tt.xdg, tt.home)) {
				t.Errorf("ModelsPath dir %q differs from GlobalPath dir %q", filepath.Dir(got), filepath.Dir(GlobalPath(tt.xdg, tt.home)))
			}
		})
	}
}

// TestMaxCostUSDLoadsFromGlobalAndProjectCannotRaiseIt: entry point Load. A
// global [session] max_cost_usd is read, as a float or as a whole number, and a
// project file naming a different value leaves the global one standing (and
// warns), which is the positive control for the project row in
// TestProjectFileIsAnAllowlist.
func TestMaxCostUSDLoadsFromGlobalAndProjectCannotRaiseIt(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		body string
		want float64
	}{
		{"[session]\nmax_cost_usd = 2.5\n", 2.5},
		{"[session]\nmax_cost_usd = 5\n", 5},
	} {
		g := write(t, dir, "g.toml", tc.body)
		cfg, _, err := Load(Options{GlobalPath: g})
		if err != nil {
			t.Fatalf("Load %q: %v", tc.body, err)
		}
		if cfg.Session.MaxCostUSD != tc.want {
			t.Errorf("MaxCostUSD = %v for %q, want %v", cfg.Session.MaxCostUSD, tc.body, tc.want)
		}
	}
	g := write(t, dir, "g2.toml", "[session]\nmax_cost_usd = 2.5\n")
	p := write(t, dir, "p.toml", "[session]\nmax_cost_usd = 100\n")
	cfg, warns, err := Load(Options{GlobalPath: g, ProjectPath: p})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Session.MaxCostUSD != 2.5 {
		t.Errorf("MaxCostUSD = %v with a project value of 100, want the global 2.5", cfg.Session.MaxCostUSD)
	}
	found := false
	for _, w := range warns {
		if w.Key == "session.max_cost_usd" && w.Kind == WarnProjectIgnored {
			found = true
		}
	}
	if !found {
		t.Errorf("no WarnProjectIgnored warning for session.max_cost_usd in %v", warns)
	}
}

// TestValidateRejectsBadMaxCostUSD: entry point Config.Validate, with the value
// set on a default config. Zero and a positive number pass; a negative, NaN or
// infinite value is an error naming [session] max_cost_usd.
func TestValidateRejectsBadMaxCostUSD(t *testing.T) {
	for _, tc := range []struct {
		name    string
		v       float64
		wantErr bool
	}{
		{"zero is no cap", 0, false},
		{"positive passes", 12.5, false},
		{"negative", -0.01, true},
		{"NaN", math.NaN(), true},
		{"positive infinity", math.Inf(1), true},
		{"negative infinity", math.Inf(-1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Defaults()
			cfg.Session.MaxCostUSD = tc.v
			err := cfg.Validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate() = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "[session] max_cost_usd") {
				t.Errorf("error %q does not name [session] max_cost_usd", err)
			}
		})
	}
}

// TestValidateRejectsNaNMaxCostUSDFromFile: entry points Load then Validate. A
// global file that spells the value nan is a startup error naming the key.
func TestValidateRejectsNaNMaxCostUSDFromFile(t *testing.T) {
	g := write(t, t.TempDir(), "g.toml", "[session]\nmax_cost_usd = nan\n")
	cfg, _, err := Load(Options{GlobalPath: g})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "[session] max_cost_usd") {
		t.Errorf("Validate() = %v, want an error naming [session] max_cost_usd", err)
	}
}

// TestApplyBudgetFlag: entry point ApplyBudgetFlag. The flag replaces the config
// value (a larger and a smaller one, and a flag of 0 over a config cap), and bad
// text leaves the config untouched and names --budget-usd.
func TestApplyBudgetFlag(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cfgCap  float64
		raw     string
		want    float64
		wantErr bool
	}{
		{"flag overrides a smaller config cap", 5, "2", 2, false},
		{"flag overrides a larger config cap", 1, "9.5", 9.5, false},
		{"flag of zero removes the config cap", 5, "0", 0, false},
		{"flag sets a cap over none", 0, "3", 3, false},
		{"negative", 5, "-1", 5, true},
		{"NaN", 5, "NaN", 5, true},
		{"infinity", 5, "+Inf", 5, true},
		{"not a number", 5, "lots", 5, true},
		{"empty", 5, "", 5, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Defaults()
			cfg.Session.MaxCostUSD = tc.cfgCap
			err := ApplyBudgetFlag(&cfg, tc.raw)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ApplyBudgetFlag(%q) = %v, wantErr %v", tc.raw, err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "--budget-usd") {
				t.Errorf("error %q does not name --budget-usd", err)
			}
			if cfg.Session.MaxCostUSD != tc.want {
				t.Errorf("MaxCostUSD = %v, want %v", cfg.Session.MaxCostUSD, tc.want)
			}
		})
	}
}
