package config

import (
	"reflect"
	"strings"
	"testing"
)

// secondEndpoint is a complete user endpoint table, so a [models] value can
// name an endpoint other than the built-in ones.
const secondEndpoint = `
[provider.second]
base_url = "https://second.example/v1"
auth = "bearer"
api_key_env = "SECOND_KEY"
model = "second-model"
`

// TestModelsDecode: a global [models] table fills ModelsConfig through the
// Load entry point; an absent table leaves it zero.
func TestModelsDecode(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "c.toml", secondEndpoint+`
[models]
main = "second"
compact = "opencode"
quick = "anthropic"
fallback = ["anthropic", "opencode"]
`)
	cfg, warns, err := Load(Options{GlobalPath: p})
	if err != nil {
		t.Fatal(err)
	}
	want := ModelsConfig{Main: "second", Compact: "opencode", Quick: "anthropic", Fallback: []string{"anthropic", "opencode"}}
	if !reflect.DeepEqual(cfg.Models, want) {
		t.Errorf("Models = %+v, want %+v", cfg.Models, want)
	}
	for _, w := range warns {
		if w.Kind == WarnUnknownKey {
			t.Errorf("unexpected unknown-key warning: %s", w)
		}
	}
	if def := Defaults(); !reflect.DeepEqual(def.Models, ModelsConfig{}) {
		t.Errorf("Defaults().Models = %+v, want zero", def.Models)
	}
}

// TestModelsTypoKeyWarns: a misspelt key under [models] gives the unknown-key
// warning naming it, and the file still loads.
func TestModelsTypoKeyWarns(t *testing.T) {
	p := write(t, t.TempDir(), "c.toml", "[models]\nmian = \"opencode\"\nquick = \"anthropic\"\n")
	cfg, warns, err := Load(Options{GlobalPath: p})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Models.Quick != "anthropic" {
		t.Error("control: the valid key beside the typo was not applied")
	}
	found := false
	for _, w := range warns {
		if w.Kind == WarnUnknownKey && strings.Contains(w.String(), "models.mian") {
			found = true
		}
	}
	if !found {
		t.Errorf("no unknown-key warning naming models.mian: %v", warns)
	}
}

// TestProjectModelsIgnored: a project file's [models] changes nothing and each
// key is reported as ignored. The context.project_files key in the same file is
// the control that the file was read.
func TestProjectModelsIgnored(t *testing.T) {
	dir := t.TempDir()
	g := write(t, dir, "g.toml", secondEndpoint+"[models]\nmain = \"second\"\nfallback = [\"anthropic\"]\n")
	pr := write(t, dir, "p.toml", `
[context]
project_files = ["X.md"]

[models]
main = "anthropic"
compact = "anthropic"
quick = "anthropic"
fallback = ["opencode"]
`)
	cfg, warns, err := Load(Options{GlobalPath: g, ProjectPath: pr})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.Context.ProjectFiles, []string{"X.md"}) {
		t.Fatal("control: the project file was not read")
	}
	want := ModelsConfig{Main: "second", Fallback: []string{"anthropic"}}
	if !reflect.DeepEqual(cfg.Models, want) {
		t.Errorf("Models = %+v, want the global values %+v", cfg.Models, want)
	}
	ignored := map[string]bool{}
	for _, w := range warns {
		if w.Kind == WarnProjectIgnored && w.File == pr {
			ignored[w.Key] = true
		}
	}
	for _, k := range []string{"models.main", "models.compact", "models.quick", "models.fallback"} {
		if !ignored[k] {
			t.Errorf("no project-ignored warning for %s: %v", k, warns)
		}
	}
}

// TestMainEndpoint: [models].main wins when set; otherwise provider.default.
func TestMainEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name, def, main, want string
	}{
		{"models absent", "opencode", "", "opencode"},
		{"models set and different", "opencode", "anthropic", "anthropic"},
		{"models set and equal", "opencode", "opencode", "opencode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Defaults()
			c.Provider.Default = tc.def
			c.Models.Main = tc.main
			if got := c.MainEndpoint(); got != tc.want {
				t.Errorf("MainEndpoint() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestModelsMainOverridesDefaultWarning: entry point Load, with a global file
// only (no flags). Load warns, with the new kind and text naming both
// endpoints, when the file sets both keys to different values, and not when
// either key is absent or the two are equal. A flag-supplied provider.default
// also sets off the warning; TestModelsMainWithFlagDefault covers that path.
func TestModelsMainOverridesDefaultWarning(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantWarn   bool
	}{
		{"both set, different", "[provider]\ndefault = \"opencode\"\n[models]\nmain = \"anthropic\"\n", true},
		{"both set, equal", "[provider]\ndefault = \"anthropic\"\n[models]\nmain = \"anthropic\"\n", false},
		{"only models set", "[models]\nmain = \"anthropic\"\n", false},
		{"only provider set", "[provider]\ndefault = \"anthropic\"\n", false},
		{"models set without main", "[provider]\ndefault = \"anthropic\"\n[models]\nquick = \"opencode\"\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := write(t, t.TempDir(), "c.toml", tc.body)
			_, warns, err := Load(Options{GlobalPath: p})
			if err != nil {
				t.Fatal(err)
			}
			var got []Warning
			for _, w := range warns {
				if w.Kind == WarnModelsMainOverridesDefault {
					got = append(got, w)
				}
			}
			if !tc.wantWarn {
				if len(got) != 0 {
					t.Errorf("unexpected warning: %v", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("got %d override warnings, want 1: %v", len(got), warns)
			}
			want := p + `: [models].main = "anthropic" and [provider].default = "opencode" name different endpoints; [models].main is used`
			if got[0].String() != want {
				t.Errorf("warning = %q, want %q", got[0].String(), want)
			}
		})
	}
}

// TestModelsMainWithFlagDefault: entry point Load with Options.Flags. The
// global file sets [models].main = "second" and no provider.default; the flag
// sets provider.default to "anthropic". MainEndpoint stays "second", because
// it prefers Models.Main, and Load emits one override warning naming both
// endpoints (ApplyFlags marks the flag value as user-supplied). The same Load
// without the flag is the control: no override warning, since the default is
// the built-in one.
func TestModelsMainWithFlagDefault(t *testing.T) {
	p := write(t, t.TempDir(), "c.toml", secondEndpoint+"[models]\nmain = \"second\"\n")
	overrides := func(warns []Warning) []Warning {
		var got []Warning
		for _, w := range warns {
			if w.Kind == WarnModelsMainOverridesDefault {
				got = append(got, w)
			}
		}
		return got
	}

	ctl, ctlWarns, err := Load(Options{GlobalPath: p})
	if err != nil {
		t.Fatal(err)
	}
	if ctl.MainEndpoint() != "second" {
		t.Fatalf("control: MainEndpoint() = %q, want %q", ctl.MainEndpoint(), "second")
	}
	if got := overrides(ctlWarns); len(got) != 0 {
		t.Errorf("control: override warning without a flag default: %v", got)
	}

	flags := &Config{Provider: ProviderConfig{Default: "anthropic"}}
	cfg, warns, err := Load(Options{GlobalPath: p, Flags: flags})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.Default != "anthropic" {
		t.Errorf("Provider.Default = %q, want the flag value %q", cfg.Provider.Default, "anthropic")
	}
	if got := cfg.MainEndpoint(); got != "second" {
		t.Errorf("MainEndpoint() = %q, want [models].main %q", got, "second")
	}
	got := overrides(warns)
	if len(got) != 1 {
		t.Fatalf("got %d override warnings, want 1: %v", len(got), warns)
	}
	if want := `[models].main = "second" and [provider].default = "anthropic" name different endpoints; [models].main is used`; got[0].Msg != want {
		t.Errorf("warning text = %q, want %q", got[0].Msg, want)
	}
}

// TestValidateModels: each [models] rule is its own case, and the error names
// the key and the offending value. The first case is the control: a valid
// table passes.
func TestValidateModels(t *testing.T) {
	for _, tc := range []struct {
		name    string
		models  ModelsConfig
		wantErr string // empty: must validate
	}{
		{"valid", ModelsConfig{Main: "anthropic", Compact: "opencode", Quick: "opencode", Fallback: []string{"opencode"}}, ""},
		{"unknown main", ModelsConfig{Main: "nope"}, `models.main = "nope"; endpoint does not exist`},
		{"unknown compact", ModelsConfig{Compact: "nope"}, `models.compact = "nope"; endpoint does not exist`},
		{"unknown quick", ModelsConfig{Quick: "nope"}, `models.quick = "nope"; endpoint does not exist`},
		{"unknown fallback", ModelsConfig{Fallback: []string{"nope"}}, `models.fallback entry "nope"; endpoint does not exist`},
		{"repeated fallback", ModelsConfig{Fallback: []string{"anthropic", "anthropic"}}, `models.fallback entry "anthropic"; repeated`},
		{"fallback equals main (default)", ModelsConfig{Fallback: []string{"opencode"}}, `models.fallback entry "opencode"; is the main endpoint`},
		{"fallback equals main (models.main)", ModelsConfig{Main: "anthropic", Fallback: []string{"anthropic"}}, `models.fallback entry "anthropic"; is the main endpoint`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Defaults()
			c.Models = tc.models
			err := c.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Validate() = %v, want an error containing %q", err, tc.wantErr)
			}
		})
	}
}

// TestRolesAndEndpointModels: the bridge to internal/model carries the
// effective main endpoint and each endpoint's model id.
func TestRolesAndEndpointModels(t *testing.T) {
	c := Defaults()
	c.Models = ModelsConfig{Main: "anthropic", Compact: "anthropic", Quick: "opencode", Fallback: []string{"opencode"}}
	r := c.Roles()
	if r.Main != "anthropic" || r.Compact != "anthropic" || r.Quick != "opencode" || !reflect.DeepEqual(r.Fallback, []string{"opencode"}) {
		t.Errorf("Roles() = %+v", r)
	}
	c.Models.Main = ""
	if got := c.Roles().Main; got != "opencode" {
		t.Errorf("Roles().Main without [models].main = %q, want the provider default", got)
	}
	em := c.EndpointModels()
	for name, e := range c.Provider.Endpoints {
		if em[name] != e.Model {
			t.Errorf("EndpointModels()[%q] = %q, want %q", name, em[name], e.Model)
		}
	}
	if len(em) != len(c.Provider.Endpoints) {
		t.Errorf("EndpointModels has %d entries for %d endpoints", len(em), len(c.Provider.Endpoints))
	}
}

// TestRolesFallbackIsACopy: writing to the Fallback slice Config.Roles returns
// leaves c.Models.Fallback unchanged. The first comparison is the control that
// Roles carried the values across.
func TestRolesFallbackIsACopy(t *testing.T) {
	c := Defaults()
	c.Models.Fallback = []string{"anthropic", "opencode"}
	r := c.Roles()
	if !reflect.DeepEqual(r.Fallback, c.Models.Fallback) {
		t.Fatalf("control: Roles().Fallback = %v, want %v", r.Fallback, c.Models.Fallback)
	}
	r.Fallback[0] = "changed"
	if c.Models.Fallback[0] != "anthropic" {
		t.Errorf("c.Models.Fallback[0] = %q after writing to Roles().Fallback, want %q", c.Models.Fallback[0], "anthropic")
	}
}
