package config

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// loadLayers loads global and project bodies (an empty body means no file) and
// returns the config, the Load warnings and a function that resolves the layers
// for a trust state and returns its warnings.
func loadLayers(t *testing.T, global, project string) (*Config, []Warning, func(trusted bool) []Warning) {
	t.Helper()
	dir := t.TempDir()
	var o Options
	if global != "" {
		o.GlobalPath = write(t, dir, "g.toml", global)
	}
	if project != "" {
		o.ProjectPath = write(t, dir, "p.toml", project)
	}
	cfg, warns, err := Load(o)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return &cfg, warns, cfg.ResolveLimits
}

// patchWarns returns the warnings of kind WarnPatchIgnored.
func patchWarns(warns []Warning) []Warning {
	var out []Warning
	for _, w := range warns {
		if w.Kind == WarnPatchIgnored {
			out = append(out, w)
		}
	}
	return out
}

// TestPatchDefaults: entry points Defaults and Load with no file. The level is
// ask, the auto paths are the whole workspace (an empty list), the ask list holds
// only what the user adds (none), and the cap is 200.
func TestPatchDefaults(t *testing.T) {
	cfg, warns, resolve := loadLayers(t, "", "")
	if w := resolve(false); len(w) != 0 || len(warns) != 0 {
		t.Fatalf("warnings: load %v, resolve %v", warns, w)
	}
	p := cfg.Policy
	if p.PatchApproval != "ask" || len(p.PatchAutoPaths) != 0 || len(p.PatchAskPaths) != 0 || p.PatchAutoMaxLines != 200 {
		t.Errorf("defaults = %+v", p)
	}
	if d := Defaults().Policy; d.PatchApproval != "ask" || d.PatchAutoMaxLines != 200 {
		t.Errorf("Defaults().Policy = %+v", d)
	}
}

// TestPatchApprovalValues: entry point Load with a global file. Each of the four
// level names is taken; anything else, of any case or type that decodes, is
// ignored with one warning naming policy.patch_approval and the level stays ask.
func TestPatchApprovalValues(t *testing.T) {
	for _, level := range []string{"ask", "edits", "files", "all"} {
		cfg, warns, resolve := loadLayers(t, "[policy]\npatch_approval = \""+level+"\"\n", "")
		resolve(false)
		if cfg.Policy.PatchApproval != level || len(warns) != 0 {
			t.Errorf("level %q: got %q, warnings %v", level, cfg.Policy.PatchApproval, warns)
		}
	}
	for _, bad := range []string{"Edits", "everything", "", "true", "edits "} {
		cfg, warns, resolve := loadLayers(t, "[policy]\npatch_approval = \""+bad+"\"\n", "")
		resolve(false)
		pw := patchWarns(warns)
		if cfg.Policy.PatchApproval != "ask" || len(pw) != 1 || pw[0].Key != "policy.patch_approval" || !strings.Contains(pw[0].String(), "ask, edits, files or all") {
			t.Errorf("value %q: level %q, warnings %v", bad, cfg.Policy.PatchApproval, warns)
		}
	}
}

// TestPatchAliasMapping: entry point Load with a global file, the require_approval_for_patches
// alias (operator decision Q1, 2026-12-16). true maps to ask with no warning.
// false maps to ask too, with a warning that names policy.patch_approval. When
// patch_approval is set as well it wins, whichever the alias says, and the
// alias then adds no warning.
func TestPatchAliasMapping(t *testing.T) {
	cases := []struct {
		name, body string
		level      string
		warn       bool
	}{
		{"true", "require_approval_for_patches = true\n", "ask", false},
		{"false", "require_approval_for_patches = false\n", "ask", true},
		{"false, patch_approval edits wins", "require_approval_for_patches = false\npatch_approval = \"edits\"\n", "edits", false},
		{"true, patch_approval all wins", "patch_approval = \"all\"\nrequire_approval_for_patches = true\n", "all", false},
	}
	for _, tc := range cases {
		cfg, warns, resolve := loadLayers(t, "[policy]\n"+tc.body, "")
		resolve(false)
		if cfg.Policy.PatchApproval != tc.level {
			t.Errorf("%s: level %q, want %q", tc.name, cfg.Policy.PatchApproval, tc.level)
		}
		pw := patchWarns(warns)
		if tc.warn != (len(pw) == 1) {
			t.Errorf("%s: warnings %v, want warning %v", tc.name, warns, tc.warn)
		}
		if tc.warn && (pw[0].Key != "policy.require_approval_for_patches" || !strings.Contains(pw[0].String(), "policy.patch_approval")) {
			t.Errorf("%s: warning %q does not name the new key", tc.name, pw[0].String())
		}
	}
}

// TestPatchGlobalLists: entry point Load with a global file. Usable globs are
// kept; each unusable glob is dropped with a warning naming the key and the
// entry. A patch_auto_paths with no usable entry keeps the whole workspace.
func TestPatchGlobalLists(t *testing.T) {
	cfg, warns, resolve := loadLayers(t, "[policy]\npatch_auto_paths = [\"src/**\", \"/abs\"]\npatch_ask_paths = [\"docs/**\", \"a/../b\"]\n", "")
	resolve(false)
	if !slices.Equal(cfg.Policy.PatchAutoPaths, []string{"src/**"}) || !slices.Equal(cfg.Policy.PatchAskPaths, []string{"docs/**"}) {
		t.Errorf("lists = %v and %v", cfg.Policy.PatchAutoPaths, cfg.Policy.PatchAskPaths)
	}
	if pw := patchWarns(warns); len(pw) != 2 {
		t.Errorf("warnings = %v, want two refused entries", warns)
	}

	cfg, warns, resolve = loadLayers(t, "[policy]\npatch_auto_paths = []\n", "")
	resolve(false)
	if len(cfg.Policy.PatchAutoPaths) != 0 || len(patchWarns(warns)) != 1 {
		t.Errorf("empty auto list: %v, warnings %v", cfg.Policy.PatchAutoPaths, warns)
	}
}

// TestPatchAutoMaxLinesRange: entry point Load with a global file. 1 and 10000
// are taken; 0, -1 and 10001 are ignored with a warning naming the range, and
// the built-in 200 stays.
func TestPatchAutoMaxLinesRange(t *testing.T) {
	for _, v := range []string{"1", "10000", "250"} {
		cfg, warns, resolve := loadLayers(t, "[policy]\npatch_auto_max_lines = "+v+"\n", "")
		resolve(false)
		if len(warns) != 0 || strconv.Itoa(cfg.Policy.PatchAutoMaxLines) != v {
			t.Errorf("value %s: got %d, warnings %v", v, cfg.Policy.PatchAutoMaxLines, warns)
		}
	}
	for _, v := range []string{"0", "-1", "10001"} {
		cfg, warns, resolve := loadLayers(t, "[policy]\npatch_auto_max_lines = "+v+"\n", "")
		resolve(false)
		pw := patchWarns(warns)
		if cfg.Policy.PatchAutoMaxLines != 200 || len(pw) != 1 || !strings.Contains(pw[0].String(), "1-10000") {
			t.Errorf("value %s: got %d, warnings %v", v, cfg.Policy.PatchAutoMaxLines, warns)
		}
	}
}

// TestPatchProjectDirection: entry points Load and ResolveLimits. For each
// project value, whether it applies without trust and with trust. The global
// layer is files/["src/**","docs/**"]/100 so a project can go both ways. A value
// that needs trust and has none is ignored with one warning naming its key.
func TestPatchProjectDirection(t *testing.T) {
	global := "[policy]\npatch_approval = \"files\"\npatch_auto_paths = [\"src/**\", \"docs/**\"]\npatch_ask_paths = [\"g/**\"]\npatch_auto_max_lines = 100\n"
	cases := []struct {
		name, project string
		key           string
		check         func(p PolicyConfig) bool
		untrusted     bool // applies without trust
	}{
		{"lower level", "patch_approval = \"edits\"", "policy.patch_approval", func(p PolicyConfig) bool { return p.PatchApproval == "edits" }, true},
		{"level to ask", "patch_approval = \"ask\"", "policy.patch_approval", func(p PolicyConfig) bool { return p.PatchApproval == "ask" }, true},
		{"same level", "patch_approval = \"files\"", "policy.patch_approval", func(p PolicyConfig) bool { return p.PatchApproval == "files" }, true},
		{"raise level", "patch_approval = \"all\"", "policy.patch_approval", func(p PolicyConfig) bool { return p.PatchApproval == "all" }, false},
		{"old key true lowers to ask", "require_approval_for_patches = true", "", func(p PolicyConfig) bool { return p.PatchApproval == "ask" }, true},
		{"explicit level beats old key", "require_approval_for_patches = true\npatch_approval = \"all\"", "policy.patch_approval", func(p PolicyConfig) bool { return p.PatchApproval == "all" }, false},
		{"add ask paths", "patch_ask_paths = [\"p/**\"]", "", func(p PolicyConfig) bool { return slices.Equal(p.PatchAskPaths, []string{"g/**", "p/**"}) }, true},
		{"narrow auto paths", "patch_auto_paths = [\"src/**\"]", "", func(p PolicyConfig) bool { return slices.Equal(p.PatchAutoPaths, []string{"src/**"}) }, true},
		{"narrow auto paths below a dir", "patch_auto_paths = [\"src/a/**\"]", "", func(p PolicyConfig) bool { return slices.Equal(p.PatchAutoPaths, []string{"src/a/**"}) }, true},
		{"widen auto paths", "patch_auto_paths = [\"**\"]", "policy.patch_auto_paths", func(p PolicyConfig) bool { return slices.Equal(p.PatchAutoPaths, []string{"**"}) }, false},
		{"other auto paths", "patch_auto_paths = [\"lib/**\"]", "policy.patch_auto_paths", func(p PolicyConfig) bool { return slices.Equal(p.PatchAutoPaths, []string{"lib/**"}) }, false},
		{"dotdot is not a narrowing", "patch_auto_paths = [\"src/**/../x\"]", "", nil, false},
		{"lower max lines", "patch_auto_max_lines = 50", "", func(p PolicyConfig) bool { return p.PatchAutoMaxLines == 50 }, true},
		{"same max lines", "patch_auto_max_lines = 100", "", func(p PolicyConfig) bool { return p.PatchAutoMaxLines == 100 }, true},
		{"raise max lines", "patch_auto_max_lines = 500", "policy.patch_auto_max_lines", func(p PolicyConfig) bool { return p.PatchAutoMaxLines == 500 }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, loadWarns, resolve := loadLayers(t, global, "[policy]\n"+tc.project+"\n")
			// The "dotdot" row is refused at load (an unusable glob), so it never
			// reaches the project layer: nothing to apply either way.
			if tc.check == nil {
				if len(patchWarns(loadWarns)) == 0 {
					t.Errorf("an unusable glob gave no warning")
				}
				return
			}
			warns := resolve(false)
			if got := tc.check(cfg.Policy); got != tc.untrusted {
				t.Errorf("untrusted: applied = %v, want %v (policy %+v)", got, tc.untrusted, cfg.Policy)
			}
			if tc.untrusted != (len(warns) == 0) {
				t.Errorf("untrusted: warnings %v, want a warning exactly when it does not apply", warns)
			}
			if !tc.untrusted && (len(warns) != 1 || warns[0].Key != tc.key || warns[0].Kind != WarnPatchIgnored || !strings.Contains(warns[0].String(), "kirsch trust")) {
				t.Errorf("untrusted: warnings %v, want one naming %s and kirsch trust", warns, tc.key)
			}
			warns = resolve(true)
			if len(warns) != 0 || !tc.check(cfg.Policy) {
				t.Errorf("trusted: applied = %v, warnings %v", tc.check(cfg.Policy), warns)
			}
			// Resolving again with the other state restores the first answer: the
			// layers are rebuilt, never accumulated.
			resolve(false)
			if got := tc.check(cfg.Policy); got != tc.untrusted {
				t.Errorf("untrusted again: applied = %v, want %v", got, tc.untrusted)
			}
		})
	}
}

// TestPatchProjectOverDefaultsRaise: entry point ResolveLimits. With no global
// file the project's raise needs trust the same way: the layer below is the
// built-in ask.
func TestPatchProjectOverDefaultsRaise(t *testing.T) {
	cfg, _, resolve := loadLayers(t, "", "[policy]\npatch_approval = \"edits\"\n")
	if w := resolve(false); cfg.Policy.PatchApproval != "ask" || len(w) != 1 {
		t.Errorf("untrusted: level %q, warnings %v", cfg.Policy.PatchApproval, w)
	}
	if w := resolve(true); cfg.Policy.PatchApproval != "edits" || len(w) != 0 {
		t.Errorf("trusted: level %q, warnings %v", cfg.Policy.PatchApproval, w)
	}
}

// TestPatchProjectWrongValues: entry point Load with a project file. A wrong
// type or value for each key is ignored with one warning naming it, and nothing
// applies even when trusted.
func TestPatchProjectWrongValues(t *testing.T) {
	cases := []struct{ body, key string }{
		{"patch_approval = \"sometimes\"", "policy.patch_approval"},
		{"patch_approval = 3", "policy.patch_approval"},
		{"patch_auto_paths = \"src/**\"", "policy.patch_auto_paths"},
		{"patch_auto_paths = [3]", "policy.patch_auto_paths"},
		{"patch_auto_paths = []", "policy.patch_auto_paths"},
		{"patch_ask_paths = \"x\"", "policy.patch_ask_paths"},
		{"patch_auto_max_lines = \"many\"", "policy.patch_auto_max_lines"},
		{"patch_auto_max_lines = 0", "policy.patch_auto_max_lines"},
		{"patch_auto_max_lines = 10001", "policy.patch_auto_max_lines"},
	}
	for _, tc := range cases {
		cfg, warns, resolve := loadLayers(t, "", "[policy]\n"+tc.body+"\n")
		resolve(true)
		pw := patchWarns(warns)
		if len(pw) == 0 || pw[0].Key != tc.key {
			t.Errorf("%s: warnings %v, want one naming %s", tc.body, warns, tc.key)
		}
		if cfg.Policy.PatchApproval != "ask" || len(cfg.Policy.PatchAutoPaths) != 0 || cfg.Policy.PatchAutoMaxLines != 200 {
			t.Errorf("%s: applied %+v", tc.body, cfg.Policy)
		}
	}
}

// TestPatchHandBuiltConfigIsLeftAlone: entry point ResolveLimits on a Config not
// built by Load leaves the patch fields as given, with no warning.
func TestPatchHandBuiltConfigIsLeftAlone(t *testing.T) {
	hand := Config{Policy: PolicyConfig{PatchApproval: "all", PatchAutoMaxLines: 7}}
	if w := hand.ResolveLimits(true); w != nil || hand.Policy.PatchApproval != "all" || hand.Policy.PatchAutoMaxLines != 7 {
		t.Errorf("hand-built config changed: %+v, warnings %v", hand.Policy, w)
	}
}

// TestPatchKeysDoNotWarnAsUnknownInProjectFile: entry point Load. The four keys
// are in the project allowlist, so none gets the generic "ignored" warning.
func TestPatchKeysDoNotWarnAsUnknownInProjectFile(t *testing.T) {
	_, warns, _ := loadLayers(t, "", "[policy]\npatch_approval = \"ask\"\npatch_auto_paths = [\"src/**\"]\npatch_ask_paths = [\"x/**\"]\npatch_auto_max_lines = 5\n")
	for _, w := range warns {
		if w.Kind == WarnProjectIgnored {
			t.Errorf("generic ignore warning for an allowlisted key: %v", w)
		}
	}
}
