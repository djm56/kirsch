package config

import (
	"reflect"
	"strings"
	"testing"
)

// assertDenyRefusals checks that warns holds exactly one WarnAllowRefused
// warning per want message, in order, each with the key policy.deny.
func assertDenyRefusals(t *testing.T, warns []Warning, want []string) {
	t.Helper()
	if len(warns) != len(want) {
		t.Fatalf("got %d warnings %q, want %d", len(warns), warnTexts(warns), len(want))
	}
	for i, w := range warns {
		if w.Kind != WarnAllowRefused || w.Key != "policy.deny" || !strings.HasSuffix(w.String(), want[i]) {
			t.Errorf("warning %d = %+v (%q), want a WarnAllowRefused for policy.deny ending %q", i, w, w.String(), want[i])
		}
	}
}

// TestPolicyDenyGlobalAndProjectBothApply: the global list and the project list
// are both in force, in that order, and the project list needs no trust.
func TestPolicyDenyGlobalAndProjectBothApply(t *testing.T) {
	dir := t.TempDir()
	g := write(t, dir, "g.toml", "[policy]\ndeny = [\"sudo *\", \"git  push   *\"]\n")
	p := write(t, dir, "p.toml", "[policy]\ndeny = [\"rm -rf *\"]\n")
	cfg, warns, err := Load(Options{GlobalPath: g, ProjectPath: p})
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 0 {
		t.Errorf("warnings = %q, want none", warnTexts(warns))
	}
	if want := []string{"sudo *", "git push *", "rm -rf *"}; !reflect.DeepEqual(cfg.Policy.Deny, want) {
		t.Errorf("Deny = %q, want %q", cfg.Policy.Deny, want)
	}
	if cfg.Policy.ProjectAllowTrusted {
		t.Error("ProjectAllowTrusted is set; deny must not depend on it")
	}
	if got := len(cfg.Policy.DenyEntries()); got != 3 {
		t.Errorf("DenyEntries = %d, want 3", got)
	}
}

// TestPolicyDenyRefusals: refused entries are dropped with a warning naming the
// entry and the reason, in the project file and the global file alike; accepted
// entries around them stay. A shell is a fine first word of a deny entry.
func TestPolicyDenyRefusals(t *testing.T) {
	body := "[policy]\ndeny = [\"git push *\", \"\", \"*\", \"* build\", \"g*t push\", \"cat [\", \"x && y\", \"sudo *\"]\n"
	wantMsgs := []string{
		`policy.deny entry "" refused: entry is empty`,
		`policy.deny entry "*" refused: a bare "*" would deny every command`,
		`policy.deny entry "* build" refused: the first word must be a literal command name; a wildcard (*, ?, [ or a backslash) is not allowed there`,
		`policy.deny entry "g*t push" refused: the first word must be a literal command name; a wildcard (*, ?, [ or a backslash) is not allowed there`,
		`policy.deny entry "cat [" refused: the word "[" is not a valid pattern (syntax error in pattern)`,
		`policy.deny entry "x && y" refused: the entry contains a separator, operator, "$(", a backtick or "eval" and could never match`,
	}
	want := []string{"git push *", "sudo *"}

	cfg, warns := loadProject(t, body)
	if !reflect.DeepEqual(cfg.Policy.Deny, want) {
		t.Errorf("project Deny = %q, want %q", cfg.Policy.Deny, want)
	}
	assertDenyRefusals(t, warns, wantMsgs)

	g := write(t, t.TempDir(), "g.toml", body)
	cfg, warns, err := Load(Options{GlobalPath: g})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.Policy.Deny, want) {
		t.Errorf("global Deny = %q, want %q", cfg.Policy.Deny, want)
	}
	assertDenyRefusals(t, warns, wantMsgs)
}

// TestPolicyDenyProjectWrongType: a project deny that is not a list of strings is
// ignored with a warning naming the key.
func TestPolicyDenyProjectWrongType(t *testing.T) {
	for _, body := range []string{"[policy]\ndeny = \"git push\"\n", "[policy]\ndeny = [\"git push\", 3]\n"} {
		cfg, warns := loadProject(t, body)
		if len(cfg.Policy.Deny) != 0 {
			t.Errorf("%q: Deny = %q, want none", body, cfg.Policy.Deny)
		}
		texts := warnTexts(warns)
		if len(warns) != 1 || warns[0].Kind != WarnProjectIgnored || !strings.Contains(texts[0], "policy.deny must be a list of strings; ignored") {
			t.Errorf("%q: warnings = %q", body, texts)
		}
	}
}

// TestPolicyAllowWildcardRefusals: the allow-entry rules for wildcards reach the
// config: a wildcard in the first word and a malformed bracket are refused with
// a warning, and a glob word is kept.
func TestPolicyAllowWildcardRefusals(t *testing.T) {
	body := "[policy]\nallow = [\"cat *.md\", \"*  build\", \"cat [\"]\n"
	cfg, warns := loadProject(t, body)
	if want := []string{"cat *.md"}; !reflect.DeepEqual(cfg.Policy.ProjectAllow, want) {
		t.Errorf("ProjectAllow = %q, want %q", cfg.Policy.ProjectAllow, want)
	}
	assertRefusals(t, warns, []string{
		`policy.allow entry "*  build" refused: the first word must be a literal command name; a wildcard (*, ?, [ or a backslash) is not allowed there`,
		`policy.allow entry "cat [" refused: the word "[" is not a valid pattern (syntax error in pattern)`,
	})
}
