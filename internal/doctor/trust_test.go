package doctor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/projectfiles"
	"github.com/djm56/kirsch/internal/session"
)

// trustFix is one workspace, global config and home for the trust line tests.
type trustFix struct {
	ws      string
	cfg     string
	home    string
	storage string
}

// newTrustFix builds a trustFix whose workspace holds files (paths relative to the
// workspace) and whose global config puts the data root under a temp folder.
func newTrustFix(t *testing.T, files map[string]string) trustFix {
	t.Helper()
	f := trustFix{
		ws:      workspaceDir(t, ""),
		cfg:     filepath.Join(t.TempDir(), "config.toml"),
		home:    t.TempDir(),
		storage: filepath.Join(t.TempDir(), "kr"),
	}
	writeFile(t, f.cfg, "[session]\nstorage_dir = \""+f.storage+"\"\n")
	for p, c := range files {
		writeFile(t, filepath.Join(f.ws, p), c)
	}
	chdirOutsideRepo(t, f.ws)
	return f
}

// outside, isInside and checkFails are the DataRootInsideWorkspace answers of a
// data root that is outside the workspace, inside it, and one that could not be
// checked.
func outside(string, string) (bool, error)    { return false, nil }
func isInside(string, string) (bool, error)   { return true, nil }
func checkFails(string, string) (bool, error) { return false, errors.New("boom") }

// run runs doctor and returns the outcome and the trust line, which must be the
// last one and the only one of its name.
func (f trustFix) run(t *testing.T, inside func(string, string) (bool, error)) (Outcome, Result) {
	t.Helper()
	out := Run(Options{
		LookPath:                lookWithout(),
		WorkspaceFlag:           f.ws,
		GlobalConfigPath:        f.cfg,
		HomeDir:                 f.home,
		DataRootInsideWorkspace: inside,
	})
	lines := find(out.Results, "trust")
	if len(lines) != 1 || out.Results[len(out.Results)-1].Name != "trust" {
		t.Fatalf("want one trust line, last; results = %+v", out.Results)
	}
	return out, lines[0]
}

// trust records the workspace's current covered files as trusted.
func (f trustFix) trust(t *testing.T) {
	t.Helper()
	out, _ := f.run(t, outside)
	set, _ := projectfiles.Enumerate(out.Workspace.Root, out.Config.ProjectConfigData)
	root, err := stateRootFor(f.storage, f.home)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.RecordTrust(root, out.Workspace.CanonicalRoot, set.Manifest()); err != nil {
		t.Fatal(err)
	}
}

const (
	trustCfg = ".kirsch/config.toml"
	trustCmd = ".kirsch/commands/ship.md"
)

// TestTrustLine: entry point Run. The trust line in each state: nothing to trust,
// not trusted with no record, trusted, changed since it was trusted (naming the
// file and not its content), the old record format, an unreadable record, a record
// location inside the workspace, a location check that failed, and no location
// check supplied. Each is ok or warn, never fail, and none prints file content.
func TestTrustLine(t *testing.T) {
	files := map[string]string{trustCfg: "[policy]\nallow = [\"true\"]\n", trustCmd: "SECRET-BODY\n"}
	cases := []struct {
		name   string
		files  map[string]string
		prep   func(t *testing.T, f trustFix)
		inside func(string, string) (bool, error)
		status Status
		want   []string
	}{
		{"nothing to trust", nil, nil, outside, StatusOK, []string{"nothing to trust: no project config, commands or agent profiles"}},
		{"no record", files, nil, outside, StatusWarn, []string{"not trusted: run kirsch trust", "1 config, 1 command"}},
		{"trusted", files, func(t *testing.T, f trustFix) { f.trust(t) }, outside, StatusOK, []string{"trusted: 1 config, 1 command"}},
		{"changed", files, func(t *testing.T, f trustFix) {
			f.trust(t)
			writeFile(t, filepath.Join(f.ws, trustCmd), "OTHER-BODY\n")
			writeFile(t, filepath.Join(f.ws, ".kirsch/agents/new.md"), "x\n")
		}, outside, StatusWarn, []string{"not trusted: changed since it was trusted: added .kirsch/agents/new.md; changed .kirsch/commands/ship.md; run kirsch trust"}},
		{"old format", files, func(t *testing.T, f trustFix) {
			out, _ := f.run(t, outside)
			root, _ := stateRootFor(f.storage, f.home)
			writeFile(t, session.TrustPath(root), `{"`+out.Workspace.CanonicalRoot+`": "deadbeef"}`)
		}, outside, StatusWarn, []string{"not trusted: the earlier trust record is in an old format and trusts nothing; run kirsch trust"}},
		{"unreadable record", files, func(t *testing.T, f trustFix) {
			root, _ := stateRootFor(f.storage, f.home)
			writeFile(t, session.TrustPath(root), "{not json")
		}, outside, StatusWarn, []string{"trust record unreadable, nothing is trusted", "run kirsch trust to replace it"}},
		{"inside the workspace", files, nil, isInside, StatusWarn, []string{"trust record would be inside the workspace, nothing is trusted", "storage_dir"}},
		{"location check failed", files, nil, checkFails, StatusWarn, []string{"trust record unavailable, nothing is trusted: boom"}},
		{"no location check", files, nil, nil, StatusWarn, []string{"not checked"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newTrustFix(t, tc.files)
			if tc.prep != nil {
				tc.prep(t, f)
			}
			out, res := f.run(t, tc.inside)
			if res.Status != tc.status {
				t.Errorf("status = %v, want %v (%q)", res.Status, tc.status, res.Detail)
			}
			for _, w := range tc.want {
				if !strings.Contains(res.Detail, w) {
					t.Errorf("detail %q lacks %q", res.Detail, w)
				}
			}
			if strings.Contains(res.Detail, "SECRET-BODY") || strings.Contains(res.Detail, "OTHER-BODY") || strings.Contains(res.Detail, `"true"`) {
				t.Errorf("detail %q holds file content", res.Detail)
			}
			if Failed(out.Results) {
				t.Errorf("an untrusted project failed the run: %+v", out.Results)
			}
		})
	}
}

// TestTrustLineReportsSkippedFiles: entry point Run. A symlinked .kirsch/commands
// is skipped with a warning; the trust line says so, as a warn, when it is the only
// thing in the project (an empty covered set), when other files are untrusted and
// when they are trusted. It never reads ok "nothing to trust" or "trusted" while a
// folder was skipped.
func TestTrustLineReportsSkippedFiles(t *testing.T) {
	link := func(t *testing.T, f trustFix) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(f.ws, ".kirsch"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(f.ws, ".kirsch", "commands")); err != nil {
			t.Skipf("cannot make a symlink here: %v", err)
		}
	}
	agent := map[string]string{".kirsch/agents/helper.md": "SECRET-BODY\n"}
	cases := []struct {
		name  string
		files map[string]string
		prep  func(t *testing.T, f trustFix)
		want  []string
	}{
		{"empty set", nil, nil, []string{"nothing to trust, but project files were skipped", "symlink"}},
		{"untrusted", agent, nil, []string{"not trusted: run kirsch trust", "project files were skipped", "symlink"}},
		{"trusted", agent, func(t *testing.T, f trustFix) { f.trust(t) }, []string{"trusted: 1 agent profile", "project files were skipped", "symlink"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newTrustFix(t, tc.files)
			link(t, f)
			if tc.prep != nil {
				tc.prep(t, f)
			}
			out, res := f.run(t, outside)
			if res.Status != StatusWarn {
				t.Errorf("status = %v, want warn (%q)", res.Status, res.Detail)
			}
			for _, w := range tc.want {
				if !strings.Contains(res.Detail, w) {
					t.Errorf("detail %q lacks %q", res.Detail, w)
				}
			}
			if strings.Contains(res.Detail, "SECRET-BODY") {
				t.Errorf("detail %q holds file content", res.Detail)
			}
			if Failed(out.Results) {
				t.Errorf("skipped files failed the run: %+v", out.Results)
			}
		})
	}
}

// TestSkippedTextCountsTheRest: only the first maxSkippedShown skip warnings are
// spelled out, the others counted, and a control character is quoted.
func TestSkippedTextCountsTheRest(t *testing.T) {
	got := skippedText([]string{"a", "b", "c", "d", "e"})
	if got != "a; b; c; and 2 more" {
		t.Errorf("skippedText = %q", got)
	}
	if got := skippedText([]string{"x\x1b[2Jy"}); strings.ContainsRune(got, 0x1b) {
		t.Errorf("skippedText = %q, want the escape quoted", got)
	}
}

// TestTrustLineWithoutHome: entry point Run with an empty home. The data root
// cannot be worked out, so the line says the record is unavailable and nothing is
// trusted, as a warn.
func TestTrustLineWithoutHome(t *testing.T) {
	f := newTrustFix(t, map[string]string{trustCmd: "x\n"})
	f.home = ""
	_, res := f.run(t, outside)
	if res.Status != StatusWarn || !strings.Contains(res.Detail, "trust record unavailable, nothing is trusted: home directory unknown") {
		t.Errorf("line = %+v", res)
	}
}

// TestTrustLineSkippedWithoutConfig: entry point Run with a global config that
// does not parse. Nothing can be read, so the line is the skipped warn the lines
// around it give.
func TestTrustLineSkippedWithoutConfig(t *testing.T) {
	f := newTrustFix(t, map[string]string{trustCmd: "x\n"})
	writeFile(t, f.cfg, "[session\n")
	_, res := f.run(t, outside)
	if res.Status != StatusWarn || res.Detail != skippedNoConfig {
		t.Errorf("line = %+v, want the skipped warn", res)
	}
}
