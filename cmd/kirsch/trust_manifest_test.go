package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/session"
)

// writeFile creates rel under e's workspace with body, making parent folders.
func (e trustEnv) writeFile(t *testing.T, rel, body string) {
	t.Helper()
	p := filepath.Join(e.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const (
	cmdBody   = "---\ndescription: say hi\n---\nSay hi to $ARGUMENTS\n"
	agentBody = "---\nrole: quick\n---\nBe brief.\n"
)

// fullEnv is a workspace with a config holding one allow entry, a command and a
// profile.
func fullEnv(t *testing.T) trustEnv {
	t.Helper()
	e := newTrustEnv(t, projectAllowTrue)
	e.writeFile(t, ".kirsch/commands/hi.md", cmdBody)
	e.writeFile(t, ".kirsch/agents/scout.md", agentBody)
	return e
}

// TestTrustListsEveryKindAndRecordsOneManifest: the listing groups the config,
// the commands and the profiles in that order, with each allow entry under the
// config; y records all three together, and the same start is then trusted.
func TestTrustListsEveryKindAndRecordsOneManifest(t *testing.T) {
	e := fullEnv(t)
	ws := canonical(t, e)
	stdout, stderr, err := runTrustCmd(t, e, "y\n")
	if err != nil || stderr != "" {
		t.Fatalf("run = %v, stderr %q", err, stderr)
	}
	want := "workspace: " + ws + "\n" +
		"config:\n  .kirsch/config.toml\n    allow: true\n" +
		"commands:\n  .kirsch/commands/hi.md\n" +
		"profiles:\n  .kirsch/agents/scout.md\n" +
		"trust these files? [y/N] trusted 3 files in " + ws + "\n"
	if stdout != want {
		t.Errorf("stdout = %q\nwant     %q", stdout, want)
	}
	if _, notices, cfg := startup(t, e); !cfg.Policy.ProjectAllowTrusted || len(notices) != 0 {
		t.Errorf("after trust: trusted=%v notices=%q", cfg.Policy.ProjectAllowTrusted, notices)
	}
}

// TestTrustAnswersForAManifest: n and end of input record nothing for a full
// project, --yes records without reading stdin; the record then holds one entry
// per file.
func TestTrustAnswersForAManifest(t *testing.T) {
	for name, in := range map[string]string{"n": "n\n", "EOF": ""} {
		e := fullEnv(t)
		stdout, _, err := runTrustCmd(t, e, in)
		if err != nil || !strings.HasSuffix(stdout, "trust these files? [y/N] nothing trusted\n") {
			t.Errorf("%s: stdout %q err %v", name, stdout, err)
		}
		if _, statErr := os.Stat(e.trustFile()); statErr == nil {
			t.Errorf("%s: trust.json was written", name)
		}
		if _, _, cfg := startup(t, e); cfg.Policy.ProjectAllowTrusted {
			t.Errorf("%s: trusted", name)
		}
	}

	e := fullEnv(t)
	stdout, _, err := runTrustWith(t, e, failingReader{t}, "--yes")
	if err != nil || strings.Contains(stdout, "[y/N]") || !strings.HasSuffix(stdout, "trusted 3 files in "+canonical(t, e)+"\n") {
		t.Errorf("--yes: stdout %q err %v", stdout, err)
	}
	root, _ := session.StateRoot(mustStorage(t, e))
	rec, err := session.LookupTrust(root, canonical(t, e))
	if err != nil || !rec.Present || len(rec.Manifest) != 3 {
		t.Errorf("record = %+v, %v; want a 3-entry manifest", rec, err)
	}
}

// mustStorage returns the [session] storage_dir newTrustEnv configured.
func mustStorage(t *testing.T, e trustEnv) string {
	t.Helper()
	return filepath.Join(e.dataRoot, "sessions")
}

// TestTrustCoversConfigWithoutAllowEntries: a config with no allow entries, an
// empty allow list and only refused entries is still a covered file, so
// `kirsch trust` lists and asks; it lists no allow lines. (These were the
// "nothing to trust" rows under amendment 110.)
func TestTrustCoversConfigWithoutAllowEntries(t *testing.T) {
	for name, body := range map[string]string{
		"no policy table":      "[context]\nproject_files = [\"A.md\"]\n",
		"empty allow":          "[policy]\nallow = []\n",
		"only refused entries": "[policy]\nallow = [\"sh\"]\n",
		"empty file":           "# nothing\n",
	} {
		e := newTrustEnv(t, body)
		stdout, _, err := runTrustCmd(t, e, "y\n")
		want := "workspace: " + canonical(t, e) + "\nconfig:\n  .kirsch/config.toml\ntrust these files? [y/N] trusted 1 files in " + canonical(t, e) + "\n"
		if err != nil || stdout != want {
			t.Errorf("%s: stdout %q err %v, want %q", name, stdout, err, want)
		}
	}
}

// TestTrustOnlyCommandsAndProfiles: with no project config the commands and
// profiles alone are listed and trusted.
func TestTrustOnlyCommandsAndProfiles(t *testing.T) {
	e := newTrustEnv(t, "")
	e.writeFile(t, ".kirsch/commands/hi.md", cmdBody)
	stdout, _, err := runTrustCmd(t, e, "y\n")
	want := "workspace: " + canonical(t, e) + "\ncommands:\n  .kirsch/commands/hi.md\ntrust these files? [y/N] trusted 1 files in " + canonical(t, e) + "\n"
	if err != nil || stdout != want {
		t.Errorf("stdout %q err %v, want %q", stdout, err, want)
	}
}

// TestProjectAllowNeedsTheWholeSetTrusted: after trust, the allow entry applies;
// then each kind of change to any covered file (an edited command, an edited
// profile, a command added, a profile removed, an edited config) makes the whole
// set untrusted again, and `kirsch trust` names what changed.
func TestProjectAllowNeedsTheWholeSetTrusted(t *testing.T) {
	steps := []struct {
		name   string
		change func(t *testing.T, e trustEnv)
		diff   string
	}{
		{"command edited", func(t *testing.T, e trustEnv) { e.writeFile(t, ".kirsch/commands/hi.md", cmdBody+"more\n") }, "changed .kirsch/commands/hi.md"},
		{"profile edited", func(t *testing.T, e trustEnv) { e.writeFile(t, ".kirsch/agents/scout.md", agentBody+"more\n") }, "changed .kirsch/agents/scout.md"},
		{"command added", func(t *testing.T, e trustEnv) { e.writeFile(t, ".kirsch/commands/new.md", "new\n") }, "added .kirsch/commands/new.md"},
		{"profile removed", func(t *testing.T, e trustEnv) {
			if err := os.Remove(filepath.Join(e.dir, ".kirsch", "agents", "scout.md")); err != nil {
				t.Fatal(err)
			}
		}, "removed .kirsch/agents/scout.md"},
		{"config edited", func(t *testing.T, e trustEnv) { e.writeProject(t, projectAllowTrue+"# edited\n") }, "changed .kirsch/config.toml"},
	}
	for _, tc := range steps {
		t.Run(tc.name, func(t *testing.T) {
			e := fullEnv(t)
			if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
				t.Fatal(err)
			}
			a, notices, cfg := startup(t, e)
			if !cfg.Policy.ProjectAllowTrusted || len(notices) != 0 {
				t.Fatalf("control: trusted=%v notices=%q", cfg.Policy.ProjectAllowTrusted, notices)
			}
			if asked, res := runCommandAsks(t, a, "true"); asked || !res.OK {
				t.Fatalf("control: true asked=%v ok=%v", asked, res.OK)
			}

			tc.change(t, e)
			a, notices, cfg = startup(t, e)
			if cfg.Policy.ProjectAllowTrusted || len(notices) != 1 || !strings.HasPrefix(notices[0], "project policy not trusted: run kirsch trust") {
				t.Errorf("after the change: trusted=%v notices=%q", cfg.Policy.ProjectAllowTrusted, notices)
			}
			if asked, _ := runCommandAsks(t, a, "true"); !asked {
				t.Error("the allow entry still ran without asking after a covered file changed")
			}

			stdout, _, err := runTrustCmd(t, e, "n\n")
			if err != nil || !strings.Contains(stdout, "changed since it was trusted: "+tc.diff+"\n") {
				t.Errorf("stdout %q err %v, want the diff %q", stdout, err, tc.diff)
			}
			// Trusting again restores it.
			if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
				t.Fatal(err)
			}
			if _, notices, cfg := startup(t, e); !cfg.Policy.ProjectAllowTrusted || len(notices) != 0 {
				t.Errorf("after trusting again: trusted=%v notices=%q", cfg.Policy.ProjectAllowTrusted, notices)
			}
		})
	}
}

// TestProjectAllowNotTrustedWithoutCommandsRecorded: trust recorded for a config
// alone does not carry over once a command appears (the set must match
// exactly), so adding a file the operator never saw cannot ride on old trust.
func TestProjectAllowNotTrustedWithoutCommandsRecorded(t *testing.T) {
	e := newTrustEnv(t, projectAllowTrue)
	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	if _, _, cfg := startup(t, e); !cfg.Policy.ProjectAllowTrusted {
		t.Fatal("control: not trusted after trust")
	}
	e.writeFile(t, ".kirsch/commands/sneaky.md", "x\n")
	if _, _, cfg := startup(t, e); cfg.Policy.ProjectAllowTrusted {
		t.Error("a command added after trust was covered by the old record")
	}
}

// TestTighteningAppliesUntrusted: a project value that only tightens applies
// with no trust record at all, and a file with no allow entries gives no notice
// (amendment 110 (7), unchanged). The control is the same file after trust.
func TestTighteningAppliesUntrusted(t *testing.T) {
	e := newTrustEnv(t, "[policy]\nallow_session_scoped_grants = false\nallow = [\"true\"]\n")
	e.writeFile(t, ".kirsch/commands/hi.md", cmdBody)
	_, notices, cfg := startup(t, e)
	if cfg.Policy.AllowSessionScopedGrants {
		t.Error("a tightening key did not apply while untrusted")
	}
	if cfg.Policy.ProjectAllowTrusted || len(notices) != 1 {
		t.Errorf("trusted=%v notices=%q, want untrusted with the one notice", cfg.Policy.ProjectAllowTrusted, notices)
	}

	only := newTrustEnv(t, "[policy]\nallow_session_scoped_grants = false\n")
	_, notices, cfg = startup(t, only)
	if cfg.Policy.AllowSessionScopedGrants || len(notices) != 0 {
		t.Errorf("tightening only: grants=%v notices=%q", cfg.Policy.AllowSessionScopedGrants, notices)
	}
}

// TestLegacyTrustRecordTrustsNothing: a trust.json that holds the old string hash
// for the workspace trusts nothing, gives no unreadable notice (it is not an
// error) and no extra notice, `kirsch trust` says the old record trusts nothing,
// and answering y replaces it with a manifest.
func TestLegacyTrustRecordTrustsNothing(t *testing.T) {
	e := newTrustEnv(t, projectAllowTrue)
	if err := os.MkdirAll(e.dataRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := `{"` + canonical(t, e) + `": "` + strings.Repeat("a", 64) + `"}`
	if err := os.WriteFile(e.trustFile(), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	_, notices, cfg := startup(t, e)
	if cfg.Policy.ProjectAllowTrusted || len(notices) != 1 || !strings.HasPrefix(notices[0], "project policy not trusted: run kirsch trust") {
		t.Errorf("trusted=%v notices=%q, want untrusted with only the not-trusted notice", cfg.Policy.ProjectAllowTrusted, notices)
	}
	stdout, stderr, err := runTrustCmd(t, e, "y\n")
	if err != nil || stderr != "" || !strings.Contains(stdout, "the earlier trust record for this workspace is in an old format and trusts nothing\n") {
		t.Errorf("stdout %q stderr %q err %v", stdout, stderr, err)
	}
	if _, notices, cfg := startup(t, e); !cfg.Policy.ProjectAllowTrusted || len(notices) != 0 {
		t.Errorf("after trust: trusted=%v notices=%q", cfg.Policy.ProjectAllowTrusted, notices)
	}
}

// TestTrustSymlinkedFilesAreNotCovered: a symlinked command, a symlinked profile
// directory and a command whose target is outside the workspace are not listed,
// not hashed and not trusted; the loader's warning is shown on stderr. A regular
// command beside them is the control.
func TestTrustSymlinkedFilesAreNotCovered(t *testing.T) {
	e := newTrustEnv(t, "")
	e.writeFile(t, ".kirsch/commands/ok.md", cmdBody)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "evil.md"), []byte("evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "evil.md"), filepath.Join(e.dir, ".kirsch", "commands", "evil.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(outside, "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "agents", "x.md"), []byte(agentBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "agents"), filepath.Join(e.dir, ".kirsch", "agents")); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runTrustCmd(t, e, "y\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout, "evil") || strings.Contains(stdout, "x.md") || !strings.Contains(stdout, "  .kirsch/commands/ok.md\n") {
		t.Errorf("stdout = %q, want only the regular command", stdout)
	}
	if !strings.Contains(stderr, "evil.md") || !strings.Contains(stderr, "agents directory") {
		t.Errorf("stderr = %q, want a warning for the symlinked file and directory", stderr)
	}
}

// TestTrustEmptySetWithARecord: when the project has nothing covered any more,
// `kirsch trust` says so and exits 0 without reading stdin, whatever the record
// holds.
func TestTrustEmptySetWithARecord(t *testing.T) {
	e := newTrustEnv(t, projectAllowTrue)
	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(e.projectPath); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := runTrustWith(t, e, failingReader{t})
	if err != nil || stdout != "nothing to trust: "+e.dir+" has no project config, commands or agent profiles\n" {
		t.Errorf("stdout %q err %v", stdout, err)
	}
}
