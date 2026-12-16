package config

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

// loadProject loads body as a project file over the defaults and returns the
// config and the warnings for the project file.
func loadProject(t *testing.T, body string) (Config, []Warning) {
	t.Helper()
	p := write(t, t.TempDir(), "p.toml", body)
	cfg, warns, err := Load(Options{ProjectPath: p})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg, warns
}

// warnTexts returns Warning.String for each warning, for substring checks.
func warnTexts(warns []Warning) []string {
	var out []string
	for _, w := range warns {
		out = append(out, w.String())
	}
	return out
}

// TestProjectPolicyKeys drives Load with a project file for each [policy] key.
// Accepted values change the config and warn nothing; every other value leaves
// the config as Defaults built it and warns once, naming the key and saying why.
// The warning text is pinned.
func TestProjectPolicyKeys(t *testing.T) {
	base := Defaults()
	cases := []struct {
		name     string
		body     string
		wantWarn string // "" means no warning
		check    func(Policy PolicyConfig) bool
	}{
		{
			"patches true is taken", "[policy]\nrequire_approval_for_patches = true\n", "",
			func(p PolicyConfig) bool { return p.RequireApprovalForPatches },
		},
		{
			"commands true is taken", "[policy]\nrequire_approval_for_commands = true\n", "",
			func(p PolicyConfig) bool { return p.RequireApprovalForCommands },
		},
		{
			"grants false is taken", "[policy]\nallow_session_scoped_grants = false\n", "",
			func(p PolicyConfig) bool { return !p.AllowSessionScopedGrants },
		},
		{
			"patches false loosens", "[policy]\nrequire_approval_for_patches = false\n",
			`key "policy.require_approval_for_patches" = false would loosen the global policy; ignored`,
			func(p PolicyConfig) bool { return p.RequireApprovalForPatches == base.Policy.RequireApprovalForPatches },
		},
		{
			"commands false loosens", "[policy]\nrequire_approval_for_commands = false\n",
			`key "policy.require_approval_for_commands" = false would loosen the global policy; ignored`,
			func(p PolicyConfig) bool {
				return p.RequireApprovalForCommands == base.Policy.RequireApprovalForCommands
			},
		},
		{
			"grants true loosens", "[policy]\nallow_session_scoped_grants = true\n",
			`key "policy.allow_session_scoped_grants" = true would loosen the global policy; ignored`,
			func(p PolicyConfig) bool { return p.AllowSessionScopedGrants == base.Policy.AllowSessionScopedGrants },
		},
		{
			"env_passthrough is refused", "[policy]\nenv_passthrough = [\"HOME\"]\n",
			`key "policy.env_passthrough" would loosen the global policy and a project config may not set it; ignored`,
			func(p PolicyConfig) bool { return len(p.EnvPassthrough) == 0 },
		},
		{
			"timeout is refused", "[policy]\ndefault_command_timeout_seconds = 5\n",
			`key "policy.default_command_timeout_seconds" would loosen the global policy and a project config may not set it; ignored`,
			func(p PolicyConfig) bool {
				return p.DefaultCommandTimeoutSeconds == base.Policy.DefaultCommandTimeoutSeconds
			},
		},
		{
			"non-boolean patches", "[policy]\nrequire_approval_for_patches = \"yes\"\n",
			`key "policy.require_approval_for_patches" must be a boolean; ignored`,
			func(p PolicyConfig) bool { return p.RequireApprovalForPatches == base.Policy.RequireApprovalForPatches },
		},
		{
			"non-boolean grants", "[policy]\nallow_session_scoped_grants = 0\n",
			`key "policy.allow_session_scoped_grants" must be a boolean; ignored`,
			func(p PolicyConfig) bool { return p.AllowSessionScopedGrants == base.Policy.AllowSessionScopedGrants },
		},
		{
			"allow not a list", "[policy]\nallow = \"make\"\n",
			"policy.allow must be a list of strings; ignored",
			func(p PolicyConfig) bool { return len(p.ProjectAllow) == 0 },
		},
		{
			"allow list with a non-string", "[policy]\nallow = [\"make\", 3]\n",
			"policy.allow must be a list of strings; ignored",
			func(p PolicyConfig) bool { return len(p.ProjectAllow) == 0 },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, warns := loadProject(t, tc.body)
			if !tc.check(cfg.Policy) {
				t.Errorf("policy = %+v does not match the expected outcome", cfg.Policy)
			}
			texts := warnTexts(warns)
			if tc.wantWarn == "" {
				if len(warns) != 0 {
					t.Errorf("warnings = %q, want none", texts)
				}
				return
			}
			if len(warns) != 1 || warns[0].Kind != WarnProjectIgnored || !strings.Contains(texts[0], tc.wantWarn) {
				t.Errorf("warnings = %q, want one WarnProjectIgnored containing %q", texts, tc.wantWarn)
			}
		})
	}
}

// TestProjectPolicyTightensGlobal: a project file that tightens stacks over a
// global file that loosened, and a project file that tries to loosen does not
// undo a global file that tightened. The global value is the control.
func TestProjectPolicyTightensGlobal(t *testing.T) {
	dir := t.TempDir()
	g := write(t, dir, "g.toml", "[policy]\nrequire_approval_for_commands = false\nallow_session_scoped_grants = true\n")
	pr := write(t, dir, "p.toml", "[policy]\nrequire_approval_for_commands = true\nallow_session_scoped_grants = false\n")
	cfg, warns, err := Load(Options{GlobalPath: g, ProjectPath: pr})
	if err != nil || len(warns) != 0 {
		t.Fatalf("Load: %v, warnings %v", err, warns)
	}
	if !cfg.Policy.RequireApprovalForCommands || cfg.Policy.AllowSessionScopedGrants {
		t.Errorf("project tightening not applied: %+v", cfg.Policy)
	}

	g = write(t, dir, "g2.toml", "[policy]\nrequire_approval_for_commands = true\nallow_session_scoped_grants = false\n")
	pr = write(t, dir, "p2.toml", "[policy]\nrequire_approval_for_commands = false\nallow_session_scoped_grants = true\n")
	cfg, warns, err = Load(Options{GlobalPath: g, ProjectPath: pr})
	if err != nil || len(warns) != 2 {
		t.Fatalf("Load: %v, warnings %v", err, warns)
	}
	if !cfg.Policy.RequireApprovalForCommands || cfg.Policy.AllowSessionScopedGrants {
		t.Errorf("project loosening undid the global value: %+v", cfg.Policy)
	}
}

// TestProjectPolicyTightensEachRequireKey: for each of the two require keys the
// global file sets false and the project file sets true, and the result is true.
// The global-only load beside each is the control: it proves the global false
// took, so a true result can only have come from the project file. The default
// for both keys is true, so without the global false this test could not fail.
func TestProjectPolicyTightensEachRequireKey(t *testing.T) {
	cases := []struct {
		key string
		got func(PolicyConfig) bool
	}{
		{"require_approval_for_patches", func(p PolicyConfig) bool { return p.RequireApprovalForPatches }},
		{"require_approval_for_commands", func(p PolicyConfig) bool { return p.RequireApprovalForCommands }},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			dir := t.TempDir()
			g := write(t, dir, "g.toml", "[policy]\n"+tc.key+" = false\n")
			pr := write(t, dir, "p.toml", "[policy]\n"+tc.key+" = true\n")

			control, _, err := Load(Options{GlobalPath: g})
			if err != nil {
				t.Fatal(err)
			}
			if tc.got(control.Policy) {
				t.Fatalf("setup: global %s = false did not take", tc.key)
			}

			// A global require_approval_for_patches = false now warns, once (operator
			// decision Q1 of 2026-12-16, amendment 119): it maps to "ask" and the
			// warning says so. Nothing else may warn.
			wantWarns := 0
			if tc.key == "require_approval_for_patches" {
				wantWarns = 1
			}
			cfg, warns, err := Load(Options{GlobalPath: g, ProjectPath: pr})
			if err != nil || len(warns) != wantWarns {
				t.Fatalf("Load: %v, warnings %v, want %d", err, warns, wantWarns)
			}
			if !tc.got(cfg.Policy) {
				t.Errorf("%s = false after a project file set it true over a global false", tc.key)
			}
		})
	}
}

// TestProjectAllowIsNeverMerged: policy.allow in a project file lands in
// ProjectAllow, never in Allow, and ProjectAllowTrusted stays false. The global
// file's allow is the control that does land in Allow.
func TestProjectAllowIsNeverMerged(t *testing.T) {
	dir := t.TempDir()
	g := write(t, dir, "g.toml", "[policy]\nallow = [\"make build\"]\n")
	pr := write(t, dir, "p.toml", "[policy]\nallow = [\"cargo test *\", \"npm run lint\"]\n")
	cfg, warns, err := Load(Options{GlobalPath: g, ProjectPath: pr})
	if err != nil || len(warns) != 0 {
		t.Fatalf("Load: %v, warnings %v", err, warns)
	}
	if want := []string{"make build"}; !reflect.DeepEqual(cfg.Policy.Allow, want) {
		t.Errorf("Allow = %q, want only the global entries %q", cfg.Policy.Allow, want)
	}
	if want := []string{"cargo test *", "npm run lint"}; !reflect.DeepEqual(cfg.Policy.ProjectAllow, want) {
		t.Errorf("ProjectAllow = %q, want %q", cfg.Policy.ProjectAllow, want)
	}
	if cfg.Policy.ProjectAllowTrusted {
		t.Error("ProjectAllowTrusted = true after Load; only the caller may set it")
	}
	if got := cfg.Policy.AllowEntries(); len(got) != 1 || got[0].String() != "make build" {
		t.Errorf("AllowEntries = %v, want only the global entry while untrusted", got)
	}
	cfg.Policy.ProjectAllowTrusted = true
	var got []string
	for _, e := range cfg.Policy.AllowEntries() {
		got = append(got, e.String())
	}
	if want := []string{"make build", "cargo test *", "npm run lint"}; !reflect.DeepEqual(got, want) {
		t.Errorf("AllowEntries after trust = %q, want %q", got, want)
	}
}

// TestProjectAllowHashOverExactBytes: the hash is the SHA-256 of the file's
// bytes, so a change that does not alter the entries (a comment, trailing
// spaces) still changes it. A file with no accepted allow entry carries no hash.
func TestProjectAllowHashOverExactBytes(t *testing.T) {
	body := "[policy]\nallow = [\"make *\"]\n"
	cfg, _ := loadProject(t, body)
	sum := sha256.Sum256([]byte(body))
	if want := hex.EncodeToString(sum[:]); cfg.ProjectConfigSHA256 != want {
		t.Errorf("ProjectConfigSHA256 = %q, want %q", cfg.ProjectConfigSHA256, want)
	}

	same, _ := loadProject(t, body)
	if same.ProjectConfigSHA256 != cfg.ProjectConfigSHA256 {
		t.Error("the same bytes gave two hashes")
	}
	for name, changed := range map[string]string{
		"comment":        body + "# note\n",
		"trailing space": "[policy]\nallow = [\"make *\"] \n",
		"CRLF":           strings.ReplaceAll(body, "\n", "\r\n"),
	} {
		got, _ := loadProject(t, changed)
		if got.ProjectConfigSHA256 == cfg.ProjectConfigSHA256 || got.ProjectConfigSHA256 == "" {
			t.Errorf("%s: hash %q does not differ from %q", name, got.ProjectConfigSHA256, cfg.ProjectConfigSHA256)
		}
		if !reflect.DeepEqual(got.Policy.ProjectAllow, cfg.Policy.ProjectAllow) {
			t.Errorf("%s: control failed, entries differ: %q", name, got.Policy.ProjectAllow)
		}
	}

	for _, none := range []string{"[policy]\nallow = []\n", "[policy]\nallow = [\"sh\"]\n", "[context]\nproject_files = [\"A.md\"]\n"} {
		got, _ := loadProject(t, none)
		if got.ProjectConfigSHA256 != "" {
			t.Errorf("%q: hash = %q, want none without an accepted allow entry", none, got.ProjectConfigSHA256)
		}
	}
}

// TestPolicyAllowRefusals: refused entries are dropped and warned by name, in
// the project file and the global file alike; accepted entries around them stay.
func TestPolicyAllowRefusals(t *testing.T) {
	body := "[policy]\nallow = [\"make *\", \"\", \"*\", \"sh -c *\", \"x && y\", \"ls\"]\n"
	wantMsgs := []string{
		`policy.allow entry "" refused: entry is empty`,
		`policy.allow entry "*" refused: a bare "*" would allow every command`,
		`policy.allow entry "sh -c *" refused: a shell or runner cannot be allowlisted`,
		`policy.allow entry "x && y" refused: the entry contains a separator, operator, "$(", a backtick or "eval" and could never match`,
	}

	cfg, warns := loadProject(t, body)
	if want := []string{"make *", "ls"}; !reflect.DeepEqual(cfg.Policy.ProjectAllow, want) {
		t.Errorf("ProjectAllow = %q, want %q", cfg.Policy.ProjectAllow, want)
	}
	assertRefusals(t, warns, wantMsgs)

	dir := t.TempDir()
	g := write(t, dir, "g.toml", body)
	cfg, warns, err := Load(Options{GlobalPath: g})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"make *", "ls"}; !reflect.DeepEqual(cfg.Policy.Allow, want) {
		t.Errorf("Allow = %q, want %q", cfg.Policy.Allow, want)
	}
	assertRefusals(t, warns, wantMsgs)
}

// assertRefusals checks that warns holds exactly one WarnAllowRefused warning
// per want message, in order, and nothing else.
func assertRefusals(t *testing.T, warns []Warning, want []string) {
	t.Helper()
	if len(warns) != len(want) {
		t.Fatalf("got %d warnings %q, want %d", len(warns), warnTexts(warns), len(want))
	}
	for i, w := range warns {
		if w.Kind != WarnAllowRefused || w.Key != "policy.allow" || !strings.HasSuffix(w.String(), want[i]) {
			t.Errorf("warning %d = %+v (%q), want a WarnAllowRefused ending %q", i, w, w.String(), want[i])
		}
	}
}

// TestPolicyAllowBypassShapes: dotted, inline and array-table spellings of
// policy.allow reach no further than the table form, and a differently-cased
// table is ignored whole.
func TestPolicyAllowBypassShapes(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		wantAllow []string
	}{
		{"dotted", "policy.allow = [\"make *\"]\n", []string{"make *"}},
		{"inline", "policy = { allow = [\"make *\"] }\n", []string{"make *"}},
		{"array-table", "[[policy]]\nallow = [\"make *\"]\n", nil},
		{"case", "[Policy]\nallow = [\"make *\"]\n", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := loadProject(t, tc.body)
			if !reflect.DeepEqual(cfg.Policy.ProjectAllow, tc.wantAllow) {
				t.Errorf("ProjectAllow = %q, want %q", cfg.Policy.ProjectAllow, tc.wantAllow)
			}
			if len(cfg.Policy.Allow) != 0 || cfg.Policy.ProjectAllowTrusted {
				t.Errorf("Allow = %q trusted=%v, want neither set", cfg.Policy.Allow, cfg.Policy.ProjectAllowTrusted)
			}
		})
	}
}

// TestGlobalAllowTomlKey: a global file's allow key decodes into Allow, and a
// global file may not set the runtime-only fields. The keys below are the ones
// that would decode into those fields if their `toml:"-"` tags were removed: the
// decoder matches a key to a field by its tag name, or by the Go field name
// compared without regard to case. "project_allow" (the first pair of keys in the
// earlier form of this test) matches neither, so it could not tell whether the
// tags were there.
func TestGlobalAllowTomlKey(t *testing.T) {
	body := "ProjectConfigSHA256 = \"deadbeef\"\n" +
		"[policy]\n" +
		"allow = [\"make *\"]\n" +
		"ProjectAllowTrusted = true\n" +
		"projectallowtrusted = true\n" +
		"ProjectAllow = [\"x\"]\n"
	g := write(t, t.TempDir(), "g.toml", body)
	cfg, warns, err := Load(Options{GlobalPath: g})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"make *"}; !reflect.DeepEqual(cfg.Policy.Allow, want) {
		t.Errorf("Allow = %q, want %q", cfg.Policy.Allow, want)
	}
	if len(cfg.Policy.ProjectAllow) != 0 || cfg.Policy.ProjectAllowTrusted || cfg.ProjectConfigSHA256 != "" {
		t.Errorf("a global file set a runtime-only field: ProjectAllow=%q ProjectAllowTrusted=%v ProjectConfigSHA256=%q",
			cfg.Policy.ProjectAllow, cfg.Policy.ProjectAllowTrusted, cfg.ProjectConfigSHA256)
	}
	if len(warns) != 4 {
		t.Errorf("warnings = %q, want one unknown-key warning for each of the four runtime-only keys", warnTexts(warns))
	}
}
