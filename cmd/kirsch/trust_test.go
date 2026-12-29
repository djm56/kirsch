package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/projectfiles"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// trustEnv is one isolated project for the trust tests: a workspace folder with
// a project config, a global config that points [session] storage_dir at a temp
// data root, and HOME and the XDG folders replaced by isolatedEnv.
type trustEnv struct {
	dir         string // the workspace
	projectPath string // dir/.kirsch/config.toml
	dataRoot    string // where trust.json goes
	cfgHome     string
}

// newTrustEnv builds a trustEnv whose project file holds body. A body of "" means
// no project file.
func newTrustEnv(t *testing.T, body string) trustEnv {
	t.Helper()
	cfgHome := isolatedEnv(t)
	e := trustEnv{
		dir:      t.TempDir(),
		dataRoot: filepath.Join(t.TempDir(), "data"),
		cfgHome:  cfgHome,
	}
	e.projectPath = filepath.Join(e.dir, ".kirsch", "config.toml")
	global := filepath.Join(cfgHome, "kirsch", "config.toml")
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	storage := fmt.Sprintf("[session]\nstorage_dir = %q\n", filepath.Join(e.dataRoot, "sessions"))
	if err := os.WriteFile(global, []byte(storage), 0o600); err != nil {
		t.Fatal(err)
	}
	if body != "" {
		e.writeProject(t, body)
	}

	// The data root must not be the one HOME would give: a trust record written
	// there would be the operator's.
	home, _ := os.UserHomeDir()
	if strings.HasPrefix(e.dataRoot, home) {
		t.Fatalf("data root %q is inside HOME %q", e.dataRoot, home)
	}
	return e
}

// writeProject replaces the project config with body.
func (e trustEnv) writeProject(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.projectPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.projectPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// trustFile returns the path of trust.json in the data root.
func (e trustEnv) trustFile() string { return session.TrustPath(e.dataRoot) }

// runTrustCmd calls run() with "trust" for e's workspace, feeding input as
// stdin, and returns stdout, stderr and run's error.
func runTrustCmd(t *testing.T, e trustEnv, input string, extra ...string) (string, string, error) {
	t.Helper()
	return runTrustWith(t, e, strings.NewReader(input), extra...)
}

// runTrustWith is runTrustCmd with the stdin reader given.
func runTrustWith(t *testing.T, e trustEnv, in io.Reader, extra ...string) (string, string, error) {
	t.Helper()
	old := trustInput
	trustInput = in
	t.Cleanup(func() { trustInput = old })
	var stdout, stderr bytes.Buffer
	args := append([]string{"trust", "--workspace", e.dir}, extra...)
	err := run(args, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

// failingReader fails the test if anything reads it.
type failingReader struct{ t *testing.T }

func (r failingReader) Read([]byte) (int, error) {
	r.t.Helper()
	r.t.Error("kirsch trust read stdin when it should not have")
	return 0, io.EOF
}

// startup runs the two functions run() calls between workspace detection and
// starting the TUI, for e's workspace: loadStartConfig, then buildApp (which does
// resolveProject and app.New). run() itself cannot be called here because
// it goes on to start the TUI; what it does besides these two calls is not
// covered by a test that uses startup. It returns the App, the notices buildApp
// produced, and the config as buildApp left it.
func startup(t *testing.T, e trustEnv) (*app.App, []string, config.Config) {
	t.Helper()
	a, _, notices, cfg := startupState(t, e)
	return a, notices, cfg
}

// startupState is startup that also returns the projectState buildApp made, which
// the project commands and profiles are loaded from.
func startupState(t *testing.T, e trustEnv) (*app.App, projectState, []string, config.Config) {
	t.Helper()
	ws, err := workspace.Detect(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	cfg, warnings, err := loadStartConfig(ws, home)
	if err != nil {
		t.Fatal(err)
	}
	log, err := telemetry.New(telemetry.Options{Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	a, st, notices := buildApp(ws, &cfg, warnings, log)
	t.Cleanup(a.Close)
	return a, st, notices, cfg
}

// recordingApprover answers every approval request with Deny and counts them.
type recordingApprover struct{ asked int }

func (r *recordingApprover) Request(context.Context, tool.ApprovalRequest) policy.Decision {
	r.asked++
	return policy.DecisionDeny
}
func (r *recordingApprover) Resolve(int64, policy.Decision) {}
func (r *recordingApprover) Refused(string, string)         {}

// runCommandAsks invokes run_command through a's registry with argv, after
// swapping the tool's approver for a recording one. The tool, and so its policy,
// is the one app.New built. It reports whether the policy asked, and the result.
func runCommandAsks(t *testing.T, a *app.App, argv ...string) (asked bool, res tool.Result) {
	t.Helper()
	tl, ok := a.Registry().Get("run_command")
	if !ok {
		t.Fatal("no run_command tool")
	}
	rc, ok := tl.(*tool.RunCommand)
	if !ok {
		t.Fatalf("run_command is a %T", tl)
	}
	ap := &recordingApprover{}
	rc.Approver = ap
	raw, err := json.Marshal(map[string]any{"argv": argv})
	if err != nil {
		t.Fatal(err)
	}
	res = a.Registry().Invoke(context.Background(), "run_command", raw)
	return ap.asked > 0, res
}

const projectAllowTrue = "[policy]\nallow = [\"true\"]\n"

// canonical returns e's workspace as workspace.Detect spells it, the key of the
// trust record and the path `kirsch trust` prints.
func canonical(t *testing.T, e trustEnv) string {
	t.Helper()
	ws, err := workspace.Detect(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	return ws.CanonicalRoot
}

// TestTrustCommandAnswers drives `kirsch trust` through run() with each answer.
// The workspace, the covered file and every entry are printed before the prompt;
// only y and Y (around whitespace) record the manifest, and a changed file is
// then untrusted. Output is asserted for each, including the nothing-trusted
// line. (Adapted for amendment 116: the listing and the prompt text changed.)
func TestTrustCommandAnswers(t *testing.T) {
	cases := []struct {
		name        string
		input       string
		wantTrusted bool
	}{
		{"y", "y\n", true},
		{"Y", "Y\n", true},
		{"y without newline", "y", true},
		{"y with spaces", "  y  \n", true},
		{"n", "n\n", false},
		{"N", "N\n", false},
		{"empty line", "\n", false},
		{"end of input", "", false},
		{"yes is not y", "yes\n", false},
		{"other text", "sure\n", false},
	}
	body := "[policy]\nallow = [\"make *\", \"true\"]\n"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newTrustEnv(t, body)
			stdout, stderr, err := runTrustCmd(t, e, tc.input)
			if err != nil || stderr != "" {
				t.Fatalf("run = %v, stderr %q; want nil and empty", err, stderr)
			}
			wantLead := "workspace: " + canonical(t, e) + "\nconfig:\n  .kirsch/config.toml\n    allow: make *\n    allow: true\ntrust these files? [y/N] "
			if !strings.HasPrefix(stdout, wantLead) {
				t.Errorf("stdout = %q, want it to start %q", stdout, wantLead)
			}
			rest := strings.TrimPrefix(stdout, wantLead)
			if tc.wantTrusted {
				if rest != fmt.Sprintf("trusted 1 files in %s\n", canonical(t, e)) {
					t.Errorf("after the prompt: %q, want the trusted line", rest)
				}
			} else if rest != "nothing trusted\n" {
				t.Errorf("after the prompt: %q, want %q", rest, "nothing trusted\n")
			}

			_, notices, cfg := startup(t, e)
			gotTrusted := cfg.Policy.ProjectAllowTrusted
			if gotTrusted != tc.wantTrusted {
				t.Errorf("ProjectAllowTrusted after the run = %v, want %v (notices %q)", gotTrusted, tc.wantTrusted, notices)
			}
			if _, statErr := os.Stat(e.trustFile()); (statErr == nil) != tc.wantTrusted {
				t.Errorf("trust.json exists = %v, want %v", statErr == nil, tc.wantTrusted)
			}
		})
	}
}

// TestTrustCommandYesFlag: --yes skips the question, never reads stdin, prints
// the entries and the confirmation, and records trust. Its control is the same
// run without --yes and an empty stdin, which records nothing.
func TestTrustCommandYesFlag(t *testing.T) {
	e := newTrustEnv(t, projectAllowTrue)
	stdout, _, err := runTrustWith(t, e, failingReader{t}, "--yes")
	if err != nil {
		t.Fatal(err)
	}
	want := "workspace: " + canonical(t, e) + "\nconfig:\n  .kirsch/config.toml\n    allow: true\ntrusted 1 files in " + canonical(t, e) + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if _, _, cfg := startup(t, e); !cfg.Policy.ProjectAllowTrusted {
		t.Error("project policy not trusted after --yes")
	}

	ctl := newTrustEnv(t, projectAllowTrue)
	if _, _, err := runTrustCmd(t, ctl, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, cfg := startup(t, ctl); cfg.Policy.ProjectAllowTrusted {
		t.Error("control: a run without --yes and an empty stdin trusted the file")
	}
}

// TestTrustCommandNothingToTrust: a workspace with no project config, commands or
// agent profiles, and one whose only config is a symlink (refused, so not
// covered), each print one line, exit with nil, never read stdin and write no
// trust.json. The control is a project file, which does write one. (Adapted for
// amendment 116: a config with no allow entries is now covered, so the three
// "no allow entries" rows moved to TestTrustCoversConfigWithoutAllowEntries.)
func TestTrustCommandNothingToTrust(t *testing.T) {
	cases := []struct {
		name       string
		setup      func(t *testing.T, e trustEnv)
		wantStdout func(e trustEnv) string
		wantStderr func(e trustEnv) string
	}{
		{
			name:  "no file",
			setup: func(*testing.T, trustEnv) {},
			wantStdout: func(e trustEnv) string {
				return "nothing to trust: " + e.dir + " has no project config, commands or agent profiles\n"
			},
			wantStderr: func(trustEnv) string { return "" },
		},
		{
			name: "symlinked config",
			setup: func(t *testing.T, e trustEnv) {
				real := filepath.Join(t.TempDir(), "real.toml")
				if err := os.WriteFile(real, []byte(projectAllowTrue), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(e.projectPath), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(real, e.projectPath); err != nil {
					t.Fatal(err)
				}
			},
			// An ignored config is not "no project config": stdout names it and
			// stderr carries the loud warning (amendment 116, option A).
			wantStdout: func(e trustEnv) string {
				return "nothing to trust: the project config at " + e.projectPath + " was ignored (see the warning), and " + e.dir + " has no commands or agent profiles\n"
			},
			wantStderr: func(e trustEnv) string {
				return "warning: " + e.projectPath + ": project config ignored: it is a symlink or not a regular file; none of its settings apply, tightening keys included. Make it a regular file, not a link, to use it\n"
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newTrustEnv(t, "")
			tc.setup(t, e)
			stdout, stderr, err := runTrustWith(t, e, failingReader{t})
			if err != nil {
				t.Fatal(err)
			}
			if want := tc.wantStdout(e); stdout != want {
				t.Errorf("stdout = %q, want %q", stdout, want)
			}
			if want := tc.wantStderr(e); stderr != want {
				t.Errorf("stderr = %q, want %q", stderr, want)
			}
			if _, statErr := os.Stat(e.trustFile()); statErr == nil {
				t.Error("trust.json was written with nothing to trust")
			}
		})
	}

	ctl := newTrustEnv(t, projectAllowTrue)
	if _, _, err := runTrustCmd(t, ctl, "y\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ctl.trustFile()); err != nil {
		t.Errorf("control: no trust.json after trusting an entry: %v", err)
	}
}

// TestTrustCommandRefusedEntriesOnStderr: an entry policy.ParseAllow refuses is
// named on stderr and is not listed or trusted, and an accepted one beside it is.
func TestTrustCommandRefusedEntriesOnStderr(t *testing.T) {
	e := newTrustEnv(t, "[policy]\nallow = [\"true\", \"sh -c *\"]\n")
	stdout, stderr, err := runTrustCmd(t, e, "y\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, `warning: `+e.projectPath+`: policy.allow entry "sh -c *" refused: a shell or runner cannot be allowlisted`) {
		t.Errorf("stderr = %q, want the refusal named", stderr)
	}
	if strings.Contains(stdout, "sh -c") {
		t.Errorf("stdout lists the refused entry: %q", stdout)
	}
	if !strings.Contains(stdout, "    allow: true\n") {
		t.Errorf("stdout lacks the accepted entry: %q", stdout)
	}
}

// TestTrustCommandQuotesControlCharacters: an entry holding an escape character
// is printed as a quoted string, so a repository cannot draw over the prompt; a
// plain entry beside it is printed as written.
func TestTrustCommandQuotesControlCharacters(t *testing.T) {
	// The escape is followed by "c" (terminal reset), not by "[": a word holding
	// "[" is a pattern now (plan amendment 118), and "[2K" is a malformed one that
	// would be refused before it was ever printed.
	e := newTrustEnv(t, "[policy]\nallow = [\"true\", \"make \\u001bc\"]\n")
	stdout, _, err := runTrustCmd(t, e, "n\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout, "\x1b") {
		t.Errorf("stdout carries a raw escape: %q", stdout)
	}
	if !strings.Contains(stdout, "    allow: \"make \\x1bc\"\n") || !strings.Contains(stdout, "    allow: true\n") {
		t.Errorf("stdout = %q, want the escaped entry quoted and the plain one bare", stdout)
	}
}

// TestYesFlagOnlyWithTrust: --yes on another command is an error.
func TestYesFlagOnlyWithTrust(t *testing.T) {
	isolatedEnv(t)
	var out, errOut bytes.Buffer
	if err := run([]string{"--yes", "--version"}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "--yes is only valid with `kirsch trust`") {
		t.Errorf("run(--yes --version) = %v, want the --yes error", err)
	}
	if err := run([]string{"models", "--yes"}, &out, &errOut); err == nil {
		t.Error("run(models --yes) returned nil")
	}
}

// TestUsageNamesTrust: the help text lists the trust command and --yes.
func TestUsageNamesTrust(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run([]string{"--help"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"kirsch trust [--yes]", "  trust     trust this project's config, commands and agent profiles", "--yes               trust without asking"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help lacks %q:\n%s", want, out.String())
		}
	}
}

// TestStartupProjectAllowGatedByTrust drives loadStartConfig and buildApp, the
// start-up functions run() calls, then a run_command call through the tool the
// App built. An untrusted project entry asks and the not-trusted notice is
// returned; after `kirsch trust` the same command runs without asking and there
// is no notice; after the file's content changes, it asks again and the notice
// returns. The command is `true`, which the project file allows.
func TestStartupProjectAllowGatedByTrust(t *testing.T) {
	const notice = "project files not trusted: run kirsch trust to use 1 allow entry from .kirsch"
	e := newTrustEnv(t, projectAllowTrue)

	// Untrusted.
	a, notices, _ := startup(t, e)
	if len(notices) != 1 || notices[0] != notice {
		t.Errorf("untrusted notices = %q, want [%q]", notices, notice)
	}
	if asked, _ := runCommandAsks(t, a, "true"); !asked {
		t.Error("an untrusted project allow entry did not ask")
	}
	// Control: the built-in allowlist still allows without asking, so the ask
	// above is the project entry's doing and not an approver that always fires.
	if asked, res := runCommandAsks(t, a, "ls"); asked || !res.OK {
		t.Errorf("control: ls asked=%v ok=%v, want allowed", asked, res.OK)
	}
	if got := a.StatusInfo(os.Getenv).ProjectTrust; got != "project files not trusted" {
		t.Errorf("untrusted /status part = %q", got)
	}

	// Trusted.
	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	a, notices, _ = startup(t, e)
	if len(notices) != 0 {
		t.Errorf("trusted notices = %q, want none", notices)
	}
	if asked, res := runCommandAsks(t, a, "true"); asked || !res.OK {
		t.Errorf("trusted: true asked=%v ok=%v, want allowed without asking", asked, res.OK)
	}
	if asked, _ := runCommandAsks(t, a, "false"); !asked {
		t.Error("control: a command the file does not name did not ask after trust")
	}
	if got := a.StatusInfo(os.Getenv).ProjectTrust; got != "project files trusted (1 file)" {
		t.Errorf("trusted /status part = %q", got)
	}

	// The file's content changes; the entries do not.
	e.writeProject(t, projectAllowTrue+"# edited\n")
	a, notices, _ = startup(t, e)
	if len(notices) != 1 || notices[0] != notice {
		t.Errorf("changed-file notices = %q, want [%q]", notices, notice)
	}
	if asked, _ := runCommandAsks(t, a, "true"); !asked {
		t.Error("a changed project file still allowed its entry")
	}
}

// TestStartupNoticeCountsEntries: the notice carries the entry count, and a
// shell entry the parser refused is not counted.
func TestStartupNoticeCountsEntries(t *testing.T) {
	e := newTrustEnv(t, "[policy]\nallow = [\"true\", \"make *\", \"cargo test *\", \"sh\"]\n")
	_, notices, _ := startup(t, e)
	want := "project files not trusted: run kirsch trust to use 3 allow entries from .kirsch"
	if len(notices) != 1 || notices[0] != want {
		t.Errorf("notices = %q, want [%q]", notices, want)
	}
}

// TestStartupNoAllowEntriesNoNotice: a project config with no allow entries and
// nothing else covered leaves nothing out, so it gives no notice, though /status
// still reports the covered file as not trusted; a file with an entry is the
// control. A project with no covered file at all has no /status part.
func TestStartupNoAllowEntriesNoNotice(t *testing.T) {
	e := newTrustEnv(t, "[context]\nproject_files = [\"A.md\"]\n")
	a, notices, _ := startup(t, e)
	if len(notices) != 0 {
		t.Errorf("notices = %q, want none", notices)
	}
	if got := a.StatusInfo(os.Getenv).ProjectTrust; got != "project files not trusted" {
		t.Errorf("/status part = %q, want not trusted", got)
	}

	ctl := newTrustEnv(t, projectAllowTrue)
	a, notices, _ = startup(t, ctl)
	if len(notices) == 0 || a.StatusInfo(os.Getenv).ProjectTrust == "" {
		t.Error("control: a file with an entry gave no notice or no /status part")
	}

	none := newTrustEnv(t, "")
	a, notices, _ = startup(t, none)
	if len(notices) != 0 || a.StatusInfo(os.Getenv).ProjectTrust != "" {
		t.Errorf("no project files: notices %q, /status part %q, want neither", notices, a.StatusInfo(os.Getenv).ProjectTrust)
	}
}

// TestStartupTrustForAnotherWorkspaceDoesNotApply: trust is keyed by workspace,
// so the same file content in a second workspace is untrusted.
func TestStartupTrustForAnotherWorkspaceDoesNotApply(t *testing.T) {
	e := newTrustEnv(t, projectAllowTrue)
	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	other := e
	other.dir = t.TempDir()
	other.projectPath = filepath.Join(other.dir, ".kirsch", "config.toml")
	other.writeProject(t, projectAllowTrue)
	if _, notices, cfg := startup(t, other); cfg.Policy.ProjectAllowTrusted || len(notices) != 1 {
		t.Errorf("second workspace trusted=%v notices=%q; want untrusted with the notice", cfg.Policy.ProjectAllowTrusted, notices)
	}
	if _, notices, cfg := startup(t, e); !cfg.Policy.ProjectAllowTrusted || len(notices) != 0 {
		t.Errorf("control: first workspace trusted=%v notices=%q; want trusted", cfg.Policy.ProjectAllowTrusted, notices)
	}
}

// TestStartupCorruptTrustRecord: an unreadable trust.json trusts nothing, the
// start does not fail, and the user is told both that the record is unreadable
// and that the policy is not trusted.
func TestStartupCorruptTrustRecord(t *testing.T) {
	e := newTrustEnv(t, projectAllowTrue)
	if err := os.MkdirAll(e.dataRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.trustFile(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, notices, cfg := startup(t, e)
	if cfg.Policy.ProjectAllowTrusted {
		t.Error("a corrupt trust record trusted the project file")
	}
	if len(notices) != 2 || !strings.HasPrefix(notices[0], "project policy trust record unreadable, nothing is trusted: ") ||
		!strings.HasPrefix(notices[1], "project files not trusted: run kirsch trust") {
		t.Errorf("notices = %q, want the unreadable notice then the not-trusted notice", notices)
	}
	if asked, _ := runCommandAsks(t, a, "true"); !asked {
		t.Error("a corrupt trust record still allowed the project entry")
	}

	// `kirsch trust` repairs it.
	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	if _, notices, cfg := startup(t, e); !cfg.Policy.ProjectAllowTrusted || len(notices) != 0 {
		t.Errorf("after trust: trusted=%v notices=%q", cfg.Policy.ProjectAllowTrusted, notices)
	}
}

// TestTrustWritesOnlyUnderTheConfiguredDataRoot: the record lands in the data
// root [session] storage_dir names, not under HOME's default root.
func TestTrustWritesOnlyUnderTheConfiguredDataRoot(t *testing.T) {
	e := newTrustEnv(t, projectAllowTrue)
	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.trustFile()); err != nil {
		t.Errorf("no trust.json in the configured data root: %v", err)
	}
	def, err := session.DefaultStateRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(session.TrustPath(def)); err == nil {
		t.Errorf("trust.json written under the default data root %s", def)
	}
}

// TestAnnouncePolicyNotices: entry point announcePolicyNotices, the call run()
// makes after the program is attached. Each notice reaches the TUI as a
// tui.NoticeMsg, in order, with the exact not-trusted text. The control is an
// empty list, which sends nothing.
func TestAnnouncePolicyNotices(t *testing.T) {
	e := newTrustEnv(t, projectAllowTrue)
	a, notices, _ := startup(t, e)
	got := make(chan string, 4)
	a.SetSendFn(func(m any) {
		if n, ok := m.(tui.NoticeMsg); ok {
			got <- n.Text
		}
	})
	log, err := telemetry.New(telemetry.Options{Enabled: false})
	if err != nil {
		t.Fatal(err)
	}

	announcePolicyNotices(a, log, nil)
	select {
	case n := <-got:
		t.Fatalf("an empty notice list sent %q", n)
	case <-time.After(100 * time.Millisecond):
	}

	announcePolicyNotices(a, log, notices)
	want := "project files not trusted: run kirsch trust to use 1 allow entry from .kirsch"
	select {
	case n := <-got:
		if n != want {
			t.Errorf("notice = %q, want %q", n, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no notice reached the TUI")
	}
}

// TestStartupNoticeForIgnoredProjectConfig: a project config that is a symlink is
// ignored whole, and the start queues a transcript notice naming the path, the
// reason and that tightening keys are lost too, through announcePolicyNotices,
// ahead of any trust notice. The controls, a plain file and no file, give none.
func TestStartupNoticeForIgnoredProjectConfig(t *testing.T) {
	e := newTrustEnv(t, "")
	real := filepath.Join(t.TempDir(), "real.toml")
	if err := os.WriteFile(real, []byte("[policy]\nallow_session_scoped_grants = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(e.projectPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, e.projectPath); err != nil {
		t.Fatal(err)
	}

	a, notices, cfg := startup(t, e)
	if !cfg.Policy.AllowSessionScopedGrants {
		t.Error("the symlinked config's tightening key applied")
	}
	want := e.projectPath + ": project config ignored: it is a symlink or not a regular file; none of its settings apply, tightening keys included. Make it a regular file, not a link, to use it"
	if len(notices) != 1 || notices[0] != want {
		t.Fatalf("notices = %q, want [%q]", notices, want)
	}

	got := make(chan string, 4)
	a.SetSendFn(func(m any) {
		if n, ok := m.(tui.NoticeMsg); ok {
			got <- n.Text
		}
	})
	log, err := telemetry.New(telemetry.Options{Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	announcePolicyNotices(a, log, notices)
	select {
	case n := <-got:
		if n != want {
			t.Errorf("notice = %q, want %q", n, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no notice reached the TUI")
	}

	for name, body := range map[string]string{"plain file": "[policy]\nallow_session_scoped_grants = false\n", "no file": ""} {
		_, notices, _ := startup(t, newTrustEnv(t, body))
		if len(notices) != 0 {
			t.Errorf("control %s: notices = %q, want none", name, notices)
		}
	}
}

// setStorageDir rewrites e's global config so [session] storage_dir is dir, and
// returns the data root that implies (dir's parent when dir ends in "sessions").
func setStorageDir(t *testing.T, e trustEnv, dir string) string {
	t.Helper()
	global := filepath.Join(e.cfgHome, "kirsch", "config.toml")
	if err := os.WriteFile(global, []byte(fmt.Sprintf("[session]\nstorage_dir = %q\n", dir)), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := session.StateRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// TestDataRootInsideWorkspace calls dataRootInsideWorkspace directly. The
// outside rows are the controls: a sibling that shares a name prefix with the
// workspace, a parent, and an unrelated folder must all be false.
func TestDataRootInsideWorkspace(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "ws")
	if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "ws2"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A symlink outside the workspace that points at a folder inside it.
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(ws, "sub"), link); err != nil {
		t.Fatal(err)
	}
	// A symlink to the workspace itself, and a symlinked workspace path.
	wsLink := filepath.Join(base, "wslink")
	if err := os.Symlink(ws, wsLink); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		root string
		ws   string
		want bool
	}{
		{"inside, existing folder", filepath.Join(ws, "sub"), ws, true},
		{"inside, folder not made yet", filepath.Join(ws, "not", "yet", "kirsch"), ws, true},
		{"equal", ws, ws, true},
		{"symlinked root resolving inside", link, ws, true},
		{"symlinked root, folder not made yet below it", filepath.Join(link, "new"), ws, true},
		{"root through a symlink to the workspace", filepath.Join(wsLink, "x"), ws, true},
		{"workspace given through a symlink", filepath.Join(ws, "sub"), wsLink, true},
		{"outside: sibling sharing the name prefix", filepath.Join(base, "ws2"), ws, false},
		{"outside: folder not made yet beside it", filepath.Join(base, "other", "kirsch"), ws, false},
		{"outside: the parent of the workspace", base, ws, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := dataRootInsideWorkspace(tc.root, tc.ws)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("dataRootInsideWorkspace(%q, %q) = %v, want %v", tc.root, tc.ws, got, tc.want)
			}
		})
	}
}

// TestDataRootInsideWorkspaceDanglingLink calls dataRootInsideWorkspace
// directly with a data root that is a symlink outside the workspace whose
// target, a folder inside the workspace, does not exist yet. existingAncestor
// treats the dangling link as not existing and moves to the folder holding it,
// which is outside: false, with no error. Once the target is made the same link
// resolves inside: true. The data root is checked at every start, so a target
// made later is caught then.
func TestDataRootInsideWorkspaceDanglingLink(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(ws, "later")
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("setup: the link is not dangling: %v", err)
	}

	got, err := dataRootInsideWorkspace(link, ws)
	if err != nil || got {
		t.Errorf("dangling link to a missing folder inside: = %v, %v; want false, nil", got, err)
	}

	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = dataRootInsideWorkspace(link, ws)
	if err != nil || !got {
		t.Errorf("the same link after its target was made: = %v, %v; want true, nil", got, err)
	}
}

// TestExistingAncestorErrorNamesThePathOnce calls existingAncestor directly and
// checks that every error names a path, and names it once. Under a regular file
// EvalSymlinks returns a bare "not a directory", which existingAncestor wraps
// with the path. Through a symlink cycle it returns "EvalSymlinks: too many
// links", also wrapped. Under a folder that cannot be searched it returns an
// *fs.PathError that already names the path, which must not be wrapped again.
// The control is a path under an existing folder, which resolves with no error.
func TestExistingAncestorErrorNamesThePathOnce(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = existingAncestor(filepath.Join(file, "sub"))
	if err == nil || strings.Count(err.Error(), file) != 1 || !strings.HasSuffix(err.Error(), ": not a directory") {
		t.Errorf("under a file: error = %v; want one naming %s once and ending in not a directory", err, file)
	}

	a, b := filepath.Join(base, "a"), filepath.Join(base, "b")
	if err := os.Symlink(b, a); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(a, b); err != nil {
		t.Fatal(err)
	}
	_, err = existingAncestor(filepath.Join(a, "sessions"))
	if err == nil || !strings.Contains(err.Error(), base) || !strings.Contains(err.Error(), "too many links") {
		t.Errorf("through a symlink cycle: error = %v; want too many links, naming a path under %s", err, base)
	}

	if got, err := existingAncestor(filepath.Join(base, "new", "x")); err != nil || got != base {
		t.Errorf("control: existingAncestor under an existing folder = %q, %v; want %q, nil", got, err, base)
	}

	if os.Geteuid() == 0 {
		t.Skip("root can search a folder with mode 0")
	}
	locked := filepath.Join(base, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	_, err = existingAncestor(filepath.Join(locked, "sub", "x"))
	if err == nil || !errors.Is(err, fs.ErrPermission) || strings.Count(err.Error(), locked) != 1 {
		t.Errorf("under a folder that cannot be searched: error = %v; want a permission error naming %s once", err, locked)
	}
}

// TestStartupRefusesTrustRecordInsideWorkspace drives loadStartConfig and
// buildApp (via startup). A trust record that holds the project file's hash for
// the workspace is honoured when the data root is outside the workspace (the
// control) and is not honoured when the data root is the workspace or lies
// inside it, including through a symlink. The refusal notice comes first, then
// the not-trusted notice, and a run_command for the project's entry asks.
func TestStartupRefusesTrustRecordInsideWorkspace(t *testing.T) {
	const inside = "project policy trust record is inside the workspace, nothing is trusted"
	const notTrusted = "project files not trusted: run kirsch trust to use 1 allow entry from .kirsch"

	seed := func(t *testing.T, e trustEnv, root string) {
		t.Helper()
		ws, err := workspace.Detect(e.dir)
		if err != nil {
			t.Fatal(err)
		}
		cfg, _, err := loadStartConfig(ws, "")
		if err != nil {
			t.Fatal(err)
		}
		set, _ := projectfiles.Enumerate(ws.Root, cfg.ProjectConfigData)
		if err := session.RecordTrust(root, ws.CanonicalRoot, set.Manifest()); err != nil {
			t.Fatal(err)
		}
	}

	// Control: the record is outside the workspace and is honoured.
	e := newTrustEnv(t, projectAllowTrue)
	seed(t, e, e.dataRoot)
	a, notices, cfg := startup(t, e)
	if !cfg.Policy.ProjectAllowTrusted || len(notices) != 0 {
		t.Fatalf("control: trusted=%v notices=%q, want trusted with none", cfg.Policy.ProjectAllowTrusted, notices)
	}
	if asked, res := runCommandAsks(t, a, "true"); asked || !res.OK {
		t.Fatalf("control: true asked=%v ok=%v, want allowed without asking", asked, res.OK)
	}

	cases := []struct {
		name string
		// dir returns the storage_dir to configure; t is the subtest's.
		dir func(t *testing.T, e trustEnv, linkDir string) string
	}{
		{"inside the workspace", func(_ *testing.T, e trustEnv, _ string) string {
			return filepath.Join(e.dir, "state", "sessions")
		}},
		{"the workspace itself", func(_ *testing.T, e trustEnv, _ string) string { return e.dir }},
		{"through a symlink that resolves inside", func(t *testing.T, e trustEnv, linkDir string) string {
			if err := os.MkdirAll(filepath.Join(e.dir, "real"), 0o755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(linkDir, "link")
			if err := os.Symlink(filepath.Join(e.dir, "real"), link); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(link, "sessions")
		}},
		// The workspace path spelled in upper case. Only on a case-insensitive
		// filesystem is that the same folder; elsewhere the row is skipped.
		{"the workspace spelled in another case", func(t *testing.T, e trustEnv, _ string) string {
			skipUnlessCaseInsensitive(t)
			return filepath.Join(strings.ToUpper(e.dir), "state", "sessions")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newTrustEnv(t, projectAllowTrue)
			root := setStorageDir(t, e, tc.dir(t, e, t.TempDir()))
			seed(t, e, root)
			if _, err := os.Stat(session.TrustPath(root)); err != nil {
				t.Fatalf("setup: the record was not written: %v", err)
			}
			a, notices, cfg := startup(t, e)
			if cfg.Policy.ProjectAllowTrusted {
				t.Error("a trust record inside the workspace was honoured")
			}
			if len(notices) != 2 || notices[0] != inside || notices[1] != notTrusted {
				t.Errorf("notices = %q, want [%q %q]", notices, inside, notTrusted)
			}
			if asked, _ := runCommandAsks(t, a, "true"); !asked {
				t.Error("the project's allow entry ran without asking")
			}
		})
	}
}

// TestTrustRefusesRecordInsideWorkspace drives `kirsch trust --yes` through
// run(). With the data root inside the workspace it exits with an error saying
// the record would be inside the workspace, nothing was recorded, and to set
// [session] storage_dir outside the workspace, and no trust.json exists; with
// the data root outside (the control) the same command records.
func TestTrustRefusesRecordInsideWorkspace(t *testing.T) {
	e := newTrustEnv(t, projectAllowTrue)
	root := setStorageDir(t, e, filepath.Join(e.dir, "state", "sessions"))
	// stdin must not be read: the refusal comes before the question.
	_, _, err := runTrustWith(t, e, failingReader{t}, "--yes")
	if err == nil || !strings.Contains(err.Error(), "trust record would be inside the workspace") ||
		!strings.Contains(err.Error(), "nothing was recorded") ||
		!strings.HasSuffix(err.Error(), ": set [session] storage_dir in the global config to a folder outside the workspace") {
		t.Errorf("error = %v, want one saying the record would be inside the workspace, nothing was recorded, and how to fix it", err)
	}
	if _, statErr := os.Stat(session.TrustPath(root)); statErr == nil {
		t.Error("trust.json was written inside the workspace")
	}

	// Without --yes the question is not asked either.
	if _, _, err := runTrustWith(t, e, failingReader{t}); err == nil {
		t.Error("kirsch trust without --yes did not refuse")
	}

	ctl := newTrustEnv(t, projectAllowTrue)
	if _, _, err := runTrustCmd(t, ctl, "", "--yes"); err != nil {
		t.Fatalf("control: trust outside the workspace failed: %v", err)
	}
	if _, statErr := os.Stat(ctl.trustFile()); statErr != nil {
		t.Errorf("control: no trust.json recorded: %v", statErr)
	}
}

// TestRunWiresStartThroughSharedFunctions reads main.go's syntax tree; it does
// not run run(), which would start the TUI, so it checks the shape of the wiring
// and not its behaviour. It asserts that run() calls loadStartConfig, buildApp
// and announcePolicyNotices (and, for the custom commands, commandDirs,
// commandLoader and announceCommandWarnings), and that app.New is called nowhere
// in main.go except inside buildApp, so run() cannot build the App without the
// trust decision the other tests drive through startup. A function that calls
// something else with the same selector would pass this; that is the gap.
func TestRunWiresStartThroughSharedFunctions(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// calls[fn] holds each callee name used inside function fn: "name" for a
	// plain call and "pkg.name" for a selector on a plain identifier.
	calls := map[string]map[string]bool{}
	for _, decl := range file.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		set := map[string]bool{}
		calls[fd.Name.Name] = set
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				set[fn.Name] = true
			case *ast.SelectorExpr:
				if id, ok := fn.X.(*ast.Ident); ok {
					set[id.Name+"."+fn.Sel.Name] = true
				}
			}
			return true
		})
	}
	for _, want := range []string{"loadStartConfig", "buildApp", "announcePolicyNotices", "commandDirs", "commandLoader", "startupWarnings", "announceCommandWarnings"} {
		if !calls["run"][want] {
			t.Errorf("run() does not call %s", want)
		}
	}
	if !calls["buildApp"]["app.New"] {
		t.Error("control: buildApp does not call app.New, so the check below proves nothing")
	}
	for fn, set := range calls {
		if fn != "buildApp" && set["app.New"] {
			t.Errorf("%s calls app.New; the App must be built through buildApp", fn)
		}
	}
}

// skipUnlessCaseInsensitive skips t unless the filesystem under the test's temp
// folder resolves a path spelled in another case to the same file. It creates a
// file and stats its whole path in upper case.
//
// CI runs on Linux only, whose filesystems are case-sensitive, so every test
// that calls this skips there. A regression in dataRootInsideWorkspace from
// file identity to comparing path bytes would therefore not fail CI; it fails
// only where these tests run on a case-insensitive volume such as APFS.
func skipUnlessCaseInsensitive(t *testing.T) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "caseprobe")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.Stat(strings.ToUpper(p)); err != nil || !os.SameFile(a, b) {
		t.Skip("the filesystem is case-sensitive: another case is another folder")
	}
}

// TestDataRootInsideWorkspaceByIdentity calls dataRootInsideWorkspace directly
// with data roots that name the workspace, or a folder in it, by a spelling the
// filesystem treats as the same folder but whose bytes differ: another case, and
// another Unicode normalisation (é as one code point or as e plus a combining
// accent). Each subtest is skipped where the filesystem does not treat its
// spelling as the same folder. The false rows are controls of the same shape: a
// folder that differs by a letter, and the workspace's parent.
func TestDataRootInsideWorkspaceByIdentity(t *testing.T) {
	t.Run("case", func(t *testing.T) {
		skipUnlessCaseInsensitive(t)
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ws := filepath.Join(base, "proj")
		if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		rows := []struct {
			name, root, ws string
			want           bool
		}{
			{"folder not made yet under the upper-case workspace", filepath.Join(base, "PROJ", "state"), ws, true},
			{"existing folder under the upper-case workspace", filepath.Join(base, "PROJ", "SUB"), ws, true},
			{"the workspace in upper case", filepath.Join(base, "PROJ"), ws, true},
			{"workspace given in upper case", filepath.Join(ws, "sub"), filepath.Join(base, "PROJ"), true},
			{"control: a different folder", filepath.Join(base, "PROJX", "state"), ws, false},
			{"control: the parent", strings.ToUpper(base), ws, false},
		}
		for _, r := range rows {
			got, err := dataRootInsideWorkspace(r.root, r.ws)
			if err != nil || got != r.want {
				t.Errorf("%s: dataRootInsideWorkspace(%q, %q) = %v, %v; want %v, nil", r.name, r.root, r.ws, got, err, r.want)
			}
		}
	})

	t.Run("normalisation", func(t *testing.T) {
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		const nfc, nfd = "café", "café"
		ws := filepath.Join(base, nfc)
		if err := os.Mkdir(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		a, err := os.Stat(ws)
		if err != nil {
			t.Fatal(err)
		}
		if b, err := os.Stat(filepath.Join(base, nfd)); err != nil || !os.SameFile(a, b) {
			// CI runs on Linux only, which tells them apart, so this skips
			// there: a regression to comparing path bytes would not fail CI.
			t.Skip("the filesystem tells NFC and NFD spellings apart")
		}
		rows := []struct {
			name, root string
			want       bool
		}{
			{"folder not made yet under the NFD spelling", filepath.Join(base, nfd, "state"), true},
			{"the workspace in NFD", filepath.Join(base, nfd), true},
			{"control: the name without the accent", filepath.Join(base, "cafe", "state"), false},
		}
		for _, r := range rows {
			got, err := dataRootInsideWorkspace(r.root, ws)
			if err != nil || got != r.want {
				t.Errorf("%s: dataRootInsideWorkspace(%q, %q) = %v, %v; want %v, nil", r.name, r.root, ws, got, err, r.want)
			}
		}
	})
}

// TestDataRootInsideWorkspaceErrors calls dataRootInsideWorkspace directly. A
// data root under a regular file (ENOTDIR from existingAncestor), a data root
// under a folder that cannot be searched, and a workspace that does not exist
// each return an error, never false with no error. Each has a control of the
// same shape that returns false with no error.
func TestDataRootInsideWorkspaceErrors(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := dataRootInsideWorkspace(filepath.Join(file, "sub"), ws)
	if err == nil || !strings.HasSuffix(err.Error(), ": not a directory") || got {
		t.Errorf("data root under a file: = %v, %v; want false and a not-a-directory error", got, err)
	}
	if got, err := dataRootInsideWorkspace(filepath.Join(base, "dir", "sub"), ws); err != nil || got {
		t.Errorf("control: data root under a folder not made yet = %v, %v; want false, nil", got, err)
	}

	if got, err := dataRootInsideWorkspace(filepath.Join(base, "other"), filepath.Join(base, "gone")); err == nil || !errors.Is(err, fs.ErrNotExist) || got {
		t.Errorf("missing workspace: = %v, %v; want false and a not-exist error", got, err)
	}

	if os.Geteuid() == 0 {
		t.Skip("root can search a folder with mode 0")
	}
	locked := filepath.Join(base, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := dataRootInsideWorkspace(filepath.Join(locked, "sub", "x"), ws); err != nil || got {
		t.Errorf("control: under a searchable folder = %v, %v; want false, nil", got, err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	got, err = dataRootInsideWorkspace(filepath.Join(locked, "sub", "x"), ws)
	if err == nil || !errors.Is(err, fs.ErrPermission) || got {
		t.Errorf("data root under a folder that cannot be searched: = %v, %v; want false and a permission error", got, err)
	}
}

// storageUnderFile returns a [session] storage_dir whose data root lies under a
// regular file, outside e's workspace, so resolving the data root fails with
// ENOTDIR.
func storageUnderFile(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(file, "sub", "sessions")
}

// TestStartupTrustRecordUnavailableTrustsNothing drives loadStartConfig and
// buildApp (via startup) with [session] storage_dir under a regular file, so
// dataRootInsideWorkspace fails. The notices are the unavailable notice, carrying
// the not-a-directory reason, then the not-trusted notice; nothing is trusted and
// the project's entry asks. The control is the same project with a valid storage
// dir and a record for its hash, which is trusted and runs the entry unasked.
func TestStartupTrustRecordUnavailableTrustsNothing(t *testing.T) {
	const notTrusted = "project files not trusted: run kirsch trust to use 1 allow entry from .kirsch"
	e := newTrustEnv(t, projectAllowTrue)
	setStorageDir(t, e, storageUnderFile(t))
	a, notices, cfg := startup(t, e)
	if cfg.Policy.ProjectAllowTrusted {
		t.Error("an unavailable trust record trusted the project file")
	}
	if len(notices) != 2 ||
		!strings.HasPrefix(notices[0], "project policy trust record unavailable, nothing is trusted: ") ||
		!strings.HasSuffix(notices[0], ": not a directory") ||
		notices[1] != notTrusted {
		t.Errorf("notices = %q, want the unavailable notice (not a directory) then %q", notices, notTrusted)
	}
	if asked, _ := runCommandAsks(t, a, "true"); !asked {
		t.Error("the project's allow entry ran without asking")
	}

	ctl := newTrustEnv(t, projectAllowTrue)
	if _, _, err := runTrustCmd(t, ctl, "y\n"); err != nil {
		t.Fatal(err)
	}
	a, notices, cfg = startup(t, ctl)
	if !cfg.Policy.ProjectAllowTrusted || len(notices) != 0 {
		t.Fatalf("control: trusted=%v notices=%q, want trusted with none", cfg.Policy.ProjectAllowTrusted, notices)
	}
	if asked, res := runCommandAsks(t, a, "true"); asked || !res.OK {
		t.Errorf("control: true asked=%v ok=%v, want allowed without asking", asked, res.OK)
	}
}

// TestResolveProjectPolicyStateRootError calls resolveProject directly
// (not through startup, because loadStartConfig needs HOME) with HOME empty and
// a storage_dir set, so session.StateRoot fails. ProjectAllowTrusted, set true
// beforehand, comes back false, and the notices are the unavailable notice with
// StateRoot's reason, then the not-trusted notice. The control is the same call
// with HOME set, which reaches the trust record and gives only the not-trusted
// notice.
func TestResolveProjectPolicyStateRootError(t *testing.T) {
	const notTrusted = "project files not trusted: run kirsch trust to use 1 allow entry from .kirsch"
	ws := t.TempDir()
	cfg := config.Config{}
	cfg.Policy.ProjectAllow = []string{"true"}
	cfg.Policy.ProjectAllowTrusted = true
	cfg.ProjectConfigData = []byte(projectAllowTrue)
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "data", "sessions")

	t.Setenv("HOME", "")
	notices := resolveProject(&cfg, ws, ws).Notices
	if cfg.Policy.ProjectAllowTrusted {
		t.Error("ProjectAllowTrusted is still true after StateRoot failed")
	}
	if len(notices) != 2 ||
		!strings.HasPrefix(notices[0], "project policy trust record unavailable, nothing is trusted: resolve home directory: ") ||
		notices[1] != notTrusted {
		t.Errorf("notices = %q, want the unavailable notice (resolve home directory) then %q", notices, notTrusted)
	}

	t.Setenv("HOME", t.TempDir())
	cfg.Policy.ProjectAllowTrusted = true
	if notices := resolveProject(&cfg, ws, ws).Notices; cfg.Policy.ProjectAllowTrusted || len(notices) != 1 || notices[0] != notTrusted {
		t.Errorf("control: trusted=%v notices=%q, want untrusted with only %q", cfg.Policy.ProjectAllowTrusted, notices, notTrusted)
	}
}

// TestTrustRecordUnavailableRecordsNothing covers the two error returns in
// runTrust before anything is printed. Through run() with `--yes` and storage_dir
// under a regular file, dataRootInsideWorkspace fails; calling runTrust directly
// with HOME empty, session.StateRoot fails (run() itself needs HOME, so it cannot
// reach that branch). Each returns an error saying the trust record is
// unavailable and nothing was recorded, with the cause, prints nothing, and does
// not read stdin. The control is the same project with a valid storage dir,
// which records.
func TestTrustRecordUnavailableRecordsNothing(t *testing.T) {
	e := newTrustEnv(t, projectAllowTrue)
	setStorageDir(t, e, storageUnderFile(t))
	stdout, _, err := runTrustWith(t, e, failingReader{t}, "--yes")
	if err == nil || !strings.HasPrefix(err.Error(), "trust record unavailable, nothing was recorded: ") ||
		!strings.HasSuffix(err.Error(), ": not a directory") {
		t.Errorf("under a file: error = %v, want the unavailable error with the not-a-directory cause", err)
	}
	if stdout != "" {
		t.Errorf("under a file: stdout = %q, want nothing printed", stdout)
	}

	// Direct call: yes is false, so a regression that went on past the error
	// would ask, read the failing reader and record nothing.
	cfg := config.Config{}
	cfg.Policy.ProjectAllow = []string{"true"}
	cfg.ProjectConfigData = []byte(projectAllowTrue)
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "data", "sessions")
	var out, errOut bytes.Buffer
	t.Setenv("HOME", "")
	err = runTrust(failingReader{t}, &out, &errOut, cfg, nil, e.dir, e.dir, false)
	if err == nil || !strings.HasPrefix(err.Error(), "trust record unavailable, nothing was recorded: resolve home directory: ") {
		t.Errorf("HOME empty: error = %v, want the unavailable error with the home-directory cause", err)
	}
	if out.Len() != 0 {
		t.Errorf("HOME empty: stdout = %q, want nothing printed", out.String())
	}

	ctl := newTrustEnv(t, projectAllowTrue)
	if _, _, err := runTrustCmd(t, ctl, "", "--yes"); err != nil {
		t.Fatalf("control: %v", err)
	}
	if _, err := os.Stat(ctl.trustFile()); err != nil {
		t.Errorf("control: no trust.json recorded: %v", err)
	}
}
