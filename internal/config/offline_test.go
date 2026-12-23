package config

import (
	"strings"
	"testing"
)

// TestProviderOfflineKey: entry point Load, with [provider] offline in the global
// file. A boolean sets Provider.Offline (true and false), and neither gives the
// unknown-key warning that a non-table [provider] value would get without the
// key's own branch in UnmarshalTOML. A value of another type fails the load with
// the message that names the key. Absent, the field is false.
func TestProviderOfflineKey(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		want    bool
		wantErr string
	}{
		{"absent", "[provider]\ndefault = \"opencode\"\n", false, ""},
		{"true", "[provider]\noffline = true\n", true, ""},
		{"false", "[provider]\noffline = false\n", false, ""},
		{"string", "[provider]\noffline = \"yes\"\n", false, "provider.offline must be true or false"},
		{"number", "[provider]\noffline = 1\n", false, "provider.offline must be true or false"},
		{"table", "[provider.offline]\nbase_url = \"http://127.0.0.1/v1\"\n", false, "provider.offline is a setting, not an endpoint name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := write(t, t.TempDir(), "c.toml", tc.body)
			cfg, warns, err := Load(Options{GlobalPath: p})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Load error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Provider.Offline != tc.want {
				t.Errorf("Provider.Offline = %v, want %v", cfg.Provider.Offline, tc.want)
			}
			for _, w := range warns {
				if w.Kind == WarnUnknownKey {
					t.Errorf("unexpected unknown-key warning: %s", w)
				}
			}
		})
	}
}

// TestProviderOfflineGlobalOnly: entry point Load with a global file and a project
// file. A project file that sets provider.offline = true turns nothing on and is
// reported as ignored; the context.project_files key in the same file is the
// control that the file was read. The global file's own true is not undone by a
// project false.
func TestProviderOfflineGlobalOnly(t *testing.T) {
	dir := t.TempDir()
	pr := write(t, dir, "p.toml", "[context]\nproject_files = [\"X.md\"]\n\n[provider]\noffline = true\n")
	g := write(t, dir, "g.toml", "[provider]\ndefault = \"opencode\"\n")
	cfg, warns, err := Load(Options{GlobalPath: g, ProjectPath: pr})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Context.ProjectFiles) != 1 {
		t.Fatal("control: the project file was not read")
	}
	if cfg.Provider.Offline {
		t.Error("a project file turned offline mode on")
	}
	ignored := false
	for _, w := range warns {
		if w.Kind == WarnProjectIgnored && w.File == pr && w.Key == "provider.offline" {
			ignored = true
		}
	}
	if !ignored {
		t.Errorf("no ignored warning for provider.offline in the project file: %v", warns)
	}

	g2 := write(t, dir, "g2.toml", "[provider]\noffline = true\n")
	pr2 := write(t, dir, "p2.toml", "[provider]\noffline = false\n")
	cfg, _, err = Load(Options{GlobalPath: g2, ProjectPath: pr2})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Provider.Offline {
		t.Error("a project file turned offline mode off")
	}
}

// TestApplyFlagsOffline: entry point ApplyFlags and Load's Flags option. The flag
// can only turn offline on: a true flag sets it over a false config, and a false
// flag leaves a config true alone.
func TestApplyFlagsOffline(t *testing.T) {
	for _, tc := range []struct {
		name         string
		cfgOffline   bool
		flagOffline  bool
		wantInEffect bool
	}{
		{"flag on, config off", false, true, true},
		{"flag off, config on", true, false, true},
		{"both on", true, true, true},
		{"both off (regression)", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Defaults()
			cfg.Provider.Offline = tc.cfgOffline
			flags := &Config{Provider: ProviderConfig{Offline: tc.flagOffline}}
			ApplyFlags(&cfg, flags)
			if cfg.Provider.Offline != tc.wantInEffect {
				t.Errorf("Offline = %v, want %v", cfg.Provider.Offline, tc.wantInEffect)
			}
		})
	}

	p := write(t, t.TempDir(), "c.toml", "[provider]\ndefault = \"opencode\"\n")
	cfg, _, err := Load(Options{GlobalPath: p, Flags: &Config{Provider: ProviderConfig{Offline: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Provider.Offline {
		t.Error("Load did not apply the offline flag")
	}
}
