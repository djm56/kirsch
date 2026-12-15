package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProjectConfigDataIsTheParsedBytes: an accepted project file's exact bytes
// are kept whether or not it holds allow entries (trust covers the whole file),
// an empty file gives a non-nil empty slice, and a missing file gives nil.
func TestProjectConfigDataIsTheParsedBytes(t *testing.T) {
	for name, body := range map[string]string{
		"allow entries": "[policy]\nallow = [\"make *\"]\n",
		"no allow":      "[context]\nproject_files = [\"A.md\"]\n",
		"tightening":    "[policy]\nrequire_approval_for_patches = true\n",
		"empty":         "",
	} {
		cfg, _ := loadProject(t, body)
		if cfg.ProjectConfigData == nil || string(cfg.ProjectConfigData) != body {
			t.Errorf("%s: ProjectConfigData = %q (nil %v), want %q", name, cfg.ProjectConfigData, cfg.ProjectConfigData == nil, body)
		}
	}
	cfg, _, err := Load(Options{ProjectPath: filepath.Join(t.TempDir(), "missing.toml")})
	if err != nil || cfg.ProjectConfigData != nil {
		t.Errorf("missing file: data %q, err %v; want nil and nil", cfg.ProjectConfigData, err)
	}
	// A global file never sets it.
	g := write(t, t.TempDir(), "g.toml", "[context]\nproject_files = [\"A.md\"]\n")
	if cfg, _, _ := Load(Options{GlobalPath: g}); cfg.ProjectConfigData != nil {
		t.Error("a global file set ProjectConfigData")
	}
}

// TestProjectConfigRefusesSymlinks: a project file that is a symlink, or sits in
// a folder that is a symlink, is ignored whole with one warning and sets nothing,
// its allow entries and tightening keys included; a file that is not regular is
// refused the same way. The same bytes in a plain file are the control.
func TestProjectConfigRefusesSymlinks(t *testing.T) {
	body := "[policy]\nallow = [\"make *\"]\nallow_session_scoped_grants = false\n"
	outside := t.TempDir()
	real := write(t, outside, "real.toml", body)

	ws := t.TempDir()
	if err := os.Mkdir(filepath.Join(ws, ".kirsch"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(ws, ".kirsch", "config.toml")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	check := func(name, path string) {
		t.Helper()
		cfg, warns, err := Load(Options{ProjectPath: path})
		if err != nil {
			t.Fatalf("%s: Load: %v", name, err)
		}
		if cfg.ProjectConfigData != nil || len(cfg.Policy.ProjectAllow) != 0 || cfg.ProjectConfigSHA256 != "" || !cfg.Policy.AllowSessionScopedGrants {
			t.Errorf("%s: the refused file set something: data %q allow %q grants %v", name, cfg.ProjectConfigData, cfg.Policy.ProjectAllow, cfg.Policy.AllowSessionScopedGrants)
		}
		texts := warnTexts(warns)
		if len(texts) != 1 || !strings.Contains(texts[0], "project config ignored") {
			t.Errorf("%s: warnings = %q, want one saying the project config is ignored", name, texts)
		}
		if len(warns) == 1 && warns[0].Kind != WarnProjectFileIgnored {
			t.Errorf("%s: warning kind = %v, want WarnProjectFileIgnored", name, warns[0].Kind)
		}
	}
	check("symlinked file", link)

	// A symlinked .kirsch folder.
	ws2 := t.TempDir()
	write(t, outside, "dotkirsch/config.toml", body)
	if err := os.Symlink(filepath.Join(outside, "dotkirsch"), filepath.Join(ws2, ".kirsch")); err != nil {
		t.Fatal(err)
	}
	check("symlinked folder", filepath.Join(ws2, ".kirsch", "config.toml"))

	// A directory where the file should be.
	ws3 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws3, ".kirsch", "config.toml"), 0o755); err != nil {
		t.Fatal(err)
	}
	check("directory", filepath.Join(ws3, ".kirsch", "config.toml"))

	// Control: the same bytes as a plain file are read.
	plain := write(t, t.TempDir(), "config.toml", body)
	cfg, warns, err := Load(Options{ProjectPath: plain})
	if err != nil || len(warns) != 0 || string(cfg.ProjectConfigData) != body || len(cfg.Policy.ProjectAllow) != 1 {
		t.Errorf("control: data %q allow %q warns %v err %v", cfg.ProjectConfigData, cfg.Policy.ProjectAllow, warns, err)
	}
}
