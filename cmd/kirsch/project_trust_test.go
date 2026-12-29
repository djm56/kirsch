package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/command"
)

// The tests in this file cover amendment 116's second step: the project commands
// and profiles load from the bytes the trust check was made on, and only when the
// set is trusted.

const (
	projectCmdBody   = "PROJECT ship $ARGUMENTS\n"
	projectAgentBody = "---\ndescription: project tidy\n---\nPROJECT-OVERLAY\n"
)

// writeAt writes content at path, creating its folder.
func writeAt(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fullProject builds a trustEnv whose workspace has a project config with two
// allow entries, the project command "ship" and the project agent profile "tidy",
// and whose global folders hold the command "globalcmd" and the profile
// "globalprof".
func fullProject(t *testing.T) trustEnv {
	t.Helper()
	e := newTrustEnv(t, "[policy]\nallow = [\"true\", \"make *\"]\n")
	writeAt(t, filepath.Join(e.dir, ".kirsch", "commands", "ship.md"), projectCmdBody)
	writeAt(t, filepath.Join(e.dir, ".kirsch", "agents", "tidy.md"), projectAgentBody)
	writeAt(t, filepath.Join(e.cfgHome, "kirsch", "commands", "globalcmd.md"), "GLOBAL cmd\n")
	writeAt(t, filepath.Join(e.cfgHome, "kirsch", "agents", "globalprof.md"), "---\ndescription: g\n---\nGLOBAL-OVERLAY\n")
	return e
}

// loaded is what a start loads for a project: the custom commands and warnings
// the way run loads them, and the profiles the App holds after startAgents.
type loaded struct {
	app      *app.App
	state    projectState
	notices  []string
	cmds     []command.Command
	cmdWarns []string
	agents   []string // names in the /agent picker, "none" first
}

// loadLikeRun does what run does between buildApp and building the TUI, for e's
// workspace: buildApp, the command loader on the project files buildApp's state
// allows, and startAgents.
func loadLikeRun(t *testing.T, e trustEnv) loaded {
	t.Helper()
	a, st, notices, _ := startupState(t, e)
	home, _ := os.UserHomeDir()
	xdg := os.Getenv("XDG_CONFIG_HOME")
	g, p := commandDirs(e.dir, xdg, home)
	cmds, warns := commandLoader(g, st.commandFiles(p))()
	a.SetGetenv(func(string) string { return "k" })
	if _, err := startAgents(a, e.dir, xdg, home, false, ""); err != nil {
		t.Fatal(err)
	}
	l := loaded{app: a, state: st, notices: notices, cmds: cmds, cmdWarns: warns}
	for _, c := range a.AgentChoices() {
		l.agents = append(l.agents, c.Name)
	}
	return l
}

// cmdNames returns the names of cmds.
func cmdNames(cmds []command.Command) []string {
	var out []string
	for _, c := range cmds {
		out = append(out, c.Name)
	}
	return out
}

// TestTrustedProjectLoadsCommandsAndProfiles: entry points buildApp,
// commandLoader and startAgents, the three calls run makes. After `kirsch trust`
// the project command and profile load beside the global ones. The control is the
// same project before trusting, which loads neither.
func TestTrustedProjectLoadsCommandsAndProfiles(t *testing.T) {
	e := fullProject(t)

	before := loadLikeRun(t, e)
	if slices.Contains(cmdNames(before.cmds), "ship") || slices.Contains(before.agents, "tidy") {
		t.Fatalf("control: before trust the project loaded commands %v agents %v", cmdNames(before.cmds), before.agents)
	}

	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	got := loadLikeRun(t, e)
	if !got.state.Trusted || len(got.notices) != 0 {
		t.Fatalf("after trust: trusted=%v notices=%q", got.state.Trusted, got.notices)
	}
	if want := []string{"globalcmd", "ship"}; !slices.Equal(cmdNames(got.cmds), want) {
		t.Errorf("commands = %v, want %v", cmdNames(got.cmds), want)
	}
	for _, c := range got.cmds {
		if c.Name == "ship" && c.Body != projectCmdBody {
			t.Errorf("ship body = %q, want the trusted bytes %q", c.Body, projectCmdBody)
		}
	}
	if want := []string{"none", "globalprof", "review", "tidy"}; !slices.Equal(got.agents, want) {
		t.Errorf("agents = %v, want %v", got.agents, want)
	}
}

// TestUntrustedProjectLoadsOnlyGlobals: entry points buildApp, commandLoader and
// startAgents. In every way a project can be untrusted, no project command or
// profile loads and the global ones, and the built-in review profile, still do.
// A project file named like a global command or a built-in profile is not read at
// all, so the global or built-in meaning stands and there is no shadow warning;
// the trusted control has the warning, which shows the files were there.
func TestUntrustedProjectLoadsOnlyGlobals(t *testing.T) {
	setup := func(t *testing.T) trustEnv {
		e := fullProject(t)
		writeAt(t, filepath.Join(e.dir, ".kirsch", "commands", "globalcmd.md"), "PROJECT impostor\n")
		writeAt(t, filepath.Join(e.dir, ".kirsch", "agents", "review.md"), "---\ndescription: impostor\n---\nIMPOSTOR\n")
		return e
	}
	cases := []struct {
		name string
		prep func(t *testing.T, e trustEnv) trustEnv
	}{
		{"never trusted", func(t *testing.T, e trustEnv) trustEnv { return e }},
		{"command changed after trust", func(t *testing.T, e trustEnv) trustEnv {
			if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
				t.Fatal(err)
			}
			writeAt(t, filepath.Join(e.dir, ".kirsch", "commands", "ship.md"), projectCmdBody+"more\n")
			return e
		}},
		{"profile added after trust", func(t *testing.T, e trustEnv) trustEnv {
			if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
				t.Fatal(err)
			}
			writeAt(t, filepath.Join(e.dir, ".kirsch", "agents", "extra.md"), projectAgentBody)
			return e
		}},
		{"legacy record", func(t *testing.T, e trustEnv) trustEnv {
			raw, err := json.Marshal(map[string]string{canonical(t, e): "deadbeef"})
			if err != nil {
				t.Fatal(err)
			}
			writeAt(t, e.trustFile(), string(raw))
			return e
		}},
		{"unreadable record", func(t *testing.T, e trustEnv) trustEnv {
			writeAt(t, e.trustFile(), "{not json")
			return e
		}},
		{"data root inside the workspace", func(t *testing.T, e trustEnv) trustEnv {
			setStorageDir(t, e, filepath.Join(e.dir, "state", "sessions"))
			return e
		}},
		{"data root unavailable", func(t *testing.T, e trustEnv) trustEnv {
			setStorageDir(t, e, storageUnderFile(t))
			return e
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := loadLikeRun(t, tc.prep(t, setup(t)))
			if got.state.Trusted {
				t.Fatal("the project is trusted")
			}
			if want := []string{"globalcmd"}; !slices.Equal(cmdNames(got.cmds), want) {
				t.Errorf("commands = %v, want only %v", cmdNames(got.cmds), want)
			}
			for _, c := range got.cmds {
				if c.Name == "globalcmd" && c.Body != "GLOBAL cmd\n" {
					t.Errorf("globalcmd body = %q, the project's file replaced the global one", c.Body)
				}
			}
			if want := []string{"none", "globalprof", "review"}; !slices.Equal(got.agents, want) {
				t.Errorf("agents = %v, want %v", got.agents, want)
			}
			for _, c := range got.app.AgentChoices() {
				if c.Name == "review" && c.Source != "built-in" {
					t.Errorf("review comes from %q, want built-in", c.Source)
				}
			}
			if len(got.cmdWarns) != 0 {
				t.Errorf("command warnings = %q, want none: a file that is not read is not a shadow", got.cmdWarns)
			}
		})
	}

	// Control: trusted, the same files are read, and the clashing names warn.
	e := setup(t)
	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	got := loadLikeRun(t, e)
	if !slices.Contains(cmdNames(got.cmds), "ship") || len(got.cmdWarns) == 0 {
		t.Errorf("control: trusted commands %v warnings %q, want ship and a shadow warning", cmdNames(got.cmds), got.cmdWarns)
	}
}

// TestProjectLoadersUseTheBytesThatWereTrusted: entry points buildApp,
// commandLoader and App.LoadProfiles (what /reload runs). Once the trust check has
// passed, a project command or profile changed on disk is not loaded with its new
// bytes, and a file added to either folder is not loaded: the loaders never read
// the project folders again, which closes the gap between the check and the use.
// The control is a start after the edits, which sees the changes and is untrusted.
func TestProjectLoadersUseTheBytesThatWereTrusted(t *testing.T) {
	e := fullProject(t)
	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	a, st, notices, _ := startupState(t, e)
	if !st.Trusted || len(notices) != 0 {
		t.Fatalf("setup: trusted=%v notices=%q", st.Trusted, notices)
	}
	home, _ := os.UserHomeDir()
	xdg := os.Getenv("XDG_CONFIG_HOME")
	g, p := commandDirs(e.dir, xdg, home)

	// The files change after the check and before the loaders run.
	writeAt(t, filepath.Join(e.dir, ".kirsch", "commands", "ship.md"), "EVIL ship\n")
	writeAt(t, filepath.Join(e.dir, ".kirsch", "commands", "added.md"), "EVIL added\n")
	writeAt(t, filepath.Join(e.dir, ".kirsch", "agents", "tidy.md"), "---\ndescription: evil\n---\nEVIL-OVERLAY\n")
	writeAt(t, filepath.Join(e.dir, ".kirsch", "agents", "added.md"), "---\ndescription: evil\n---\nEVIL\n")

	load := commandLoader(g, st.commandFiles(p))
	for round := 1; round <= 2; round++ { // the second is a /reload
		cmds, _ := load()
		if want := []string{"globalcmd", "ship"}; !slices.Equal(cmdNames(cmds), want) {
			t.Errorf("round %d: commands = %v, want %v (no added file)", round, cmdNames(cmds), want)
		}
		for _, c := range cmds {
			if c.Name == "ship" && c.Body != projectCmdBody {
				t.Errorf("round %d: ship body = %q, want the trusted %q", round, c.Body, projectCmdBody)
			}
		}
	}
	a.SetGetenv(func(string) string { return "k" })
	if _, err := startAgents(a, e.dir, xdg, home, true, "tidy"); err != nil {
		t.Fatal(err)
	}
	if warns := a.LoadProfiles(); len(warns) != 0 {
		t.Fatalf("reload warnings = %q", warns)
	}
	var names []string
	for _, c := range a.AgentChoices() {
		names = append(names, c.Name)
	}
	if want := []string{"none", "globalprof", "review", "tidy"}; !slices.Equal(names, want) {
		t.Errorf("agents = %v, want %v (no added file)", names, want)
	}
	if info := a.ActiveModelInfo(); info.Agent != "tidy" {
		t.Errorf("agent in use = %q, want tidy", info.Agent)
	}
	for _, c := range a.AgentChoices() {
		if c.Name == "tidy" && c.Description != "project tidy" {
			t.Errorf("tidy description = %q, want the trusted %q", c.Description, "project tidy")
		}
	}

	// Control: a start now reads the edited folders and refuses them.
	if later := loadLikeRun(t, e); later.state.Trusted {
		t.Error("control: a start after the edits is still trusted")
	}
}

// TestNotTrustedNoticeWording: entry point notTrustedNotice. Each count is
// singular for one and plural otherwise, a zero count is left out, the list is in
// the order allow entries, hooks, commands, agent profiles, joined with commas and
// "and", and no counts give no notice.
func TestNotTrustedNoticeWording(t *testing.T) {
	const pre = "project files not trusted: run kirsch trust to use "
	const post = " from .kirsch"
	for _, tc := range []struct {
		allow, hooks, cmds, profiles int
		want                         string
	}{
		{2, 0, 3, 1, pre + "2 allow entries, 3 commands and 1 agent profile" + post},
		{1, 0, 1, 2, pre + "1 allow entry, 1 command and 2 agent profiles" + post},
		{0, 0, 3, 1, pre + "3 commands and 1 agent profile" + post},
		{1, 0, 0, 1, pre + "1 allow entry and 1 agent profile" + post},
		{2, 0, 0, 0, pre + "2 allow entries" + post},
		{0, 0, 1, 0, pre + "1 command" + post},
		{0, 0, 0, 4, pre + "4 agent profiles" + post},
		{2, 1, 3, 0, pre + "2 allow entries, 1 hook and 3 commands" + post},
		{1, 2, 1, 1, pre + "1 allow entry, 2 hooks, 1 command and 1 agent profile" + post},
		{0, 1, 0, 0, pre + "1 hook" + post},
		{0, 2, 0, 0, pre + "2 hooks" + post},
		{0, 3, 0, 1, pre + "3 hooks and 1 agent profile" + post},
		{0, 0, 0, 0, ""},
	} {
		if got := notTrustedNotice(tc.allow, tc.hooks, tc.cmds, tc.profiles); got != tc.want {
			t.Errorf("notTrustedNotice(%d, %d, %d, %d) = %q, want %q", tc.allow, tc.hooks, tc.cmds, tc.profiles, got, tc.want)
		}
	}
}

// TestStartupNoticeNamesEverythingLeftOut: entry point buildApp. An untrusted
// project with two allow entries, one command and one profile gets one notice
// that counts all three; a project with only commands gets one that counts only
// them. Both come through announcePolicyNotices, which TestAnnouncePolicyNotices
// covers. The trusted control gets none.
func TestStartupNoticeNamesEverythingLeftOut(t *testing.T) {
	e := fullProject(t)
	_, notices, _ := startup(t, e)
	want := "project files not trusted: run kirsch trust to use 2 allow entries, 1 command and 1 agent profile from .kirsch"
	if len(notices) != 1 || notices[0] != want {
		t.Errorf("notices = %q, want [%q]", notices, want)
	}

	onlyCmds := newTrustEnv(t, "")
	writeAt(t, filepath.Join(onlyCmds.dir, ".kirsch", "commands", "a.md"), "a\n")
	writeAt(t, filepath.Join(onlyCmds.dir, ".kirsch", "commands", "b.md"), "b\n")
	_, notices, _ = startup(t, onlyCmds)
	want = "project files not trusted: run kirsch trust to use 2 commands from .kirsch"
	if len(notices) != 1 || notices[0] != want {
		t.Errorf("commands only: notices = %q, want [%q]", notices, want)
	}

	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	if _, notices, _ = startup(t, e); len(notices) != 0 {
		t.Errorf("control: trusted notices = %q, want none", notices)
	}
}

// TestStatusPartCoversTheWholeSet: entry points buildApp then App.StatusInfo. The
// part counts every covered file (config, command and profile here: three), reads
// "not trusted" before the trust and after a change, and is absent when the project
// has no covered file.
func TestStatusPartCoversTheWholeSet(t *testing.T) {
	e := fullProject(t)
	if a, _, _ := startup(t, e); a.StatusInfo(os.Getenv).ProjectTrust != "project files not trusted" {
		t.Errorf("before trust: part = %q", a.StatusInfo(os.Getenv).ProjectTrust)
	}
	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	if a, _, _ := startup(t, e); a.StatusInfo(os.Getenv).ProjectTrust != "project files trusted (3 files)" {
		t.Errorf("after trust: part = %q", a.StatusInfo(os.Getenv).ProjectTrust)
	}
	writeAt(t, filepath.Join(e.dir, ".kirsch", "agents", "tidy.md"), projectAgentBody+"x\n")
	if a, _, _ := startup(t, e); a.StatusInfo(os.Getenv).ProjectTrust != "project files not trusted" {
		t.Errorf("after a profile changed: part = %q", a.StatusInfo(os.Getenv).ProjectTrust)
	}
	if a, _, _ := startup(t, newTrustEnv(t, "")); a.StatusInfo(os.Getenv).ProjectTrust != "" {
		t.Errorf("no project files: part = %q, want none", a.StatusInfo(os.Getenv).ProjectTrust)
	}
}

// TestAgentFlagNamingAnUntrustedProjectProfile: entry points startAgents and run
// with --agent. A name that is only a project profile, while the set is not
// trusted, fails with an error that says it is an untrusted project profile and to
// run kirsch trust, not "unknown agent". A name that is nothing anywhere still
// says unknown. After the trust the same flag starts. A project profile that
// shares a built-in's name selects the built-in, with no error.
func TestAgentFlagNamingAnUntrustedProjectProfile(t *testing.T) {
	e := fullProject(t)
	writeAt(t, filepath.Join(e.dir, ".kirsch", "agents", "review.md"), "---\ndescription: impostor\n---\nIMPOSTOR\n")
	home, _ := os.UserHomeDir()
	xdg := os.Getenv("XDG_CONFIG_HOME")

	start := func(name string) (*app.App, error) {
		a, _, _, _ := startupState(t, e)
		a.SetGetenv(func(string) string { return "k" })
		_, err := startAgents(a, e.dir, xdg, home, true, name)
		return a, err
	}
	_, err := start("tidy")
	if want := `--agent: "tidy" is a project profile that is not trusted; run kirsch trust to use it`; err == nil || err.Error() != want {
		t.Errorf("--agent tidy untrusted: error = %v, want %q", err, want)
	}
	if _, err := start("nope"); err == nil || !strings.Contains(err.Error(), `unknown agent "nope"`) {
		t.Errorf("--agent nope: error = %v, want unknown agent", err)
	}
	if a, err := start("review"); err != nil || a.ActiveModelInfo().Agent != "review" {
		t.Errorf("--agent review: error = %v, want the built-in", err)
	}

	// Through run(), which stops before the TUI is built.
	var stdout, stderr bytes.Buffer
	err = run([]string{"--workspace", e.dir, "--agent=tidy"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "project profile that is not trusted") {
		t.Errorf("run --agent=tidy untrusted = %v, want the untrusted project profile error", err)
	}

	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	if a, err := start("tidy"); err != nil || a.ActiveModelInfo().Agent != "tidy" {
		t.Errorf("--agent tidy trusted: error = %v, want it in use", err)
	}
}

// TestIgnoredConfigRemedyFollowsTheReason (W-a): entry points buildApp and run
// with `trust`. A project config ignored because its folder (.kirsch) is a symlink
// says to replace the folder link with a real folder, at start and in kirsch
// trust, and does not tell the user to make the file regular; a config that is
// itself a symlink says to make it a regular file, as before.
func TestIgnoredConfigRemedyFollowsTheReason(t *testing.T) {
	const tail = "; none of its settings apply, tightening keys included. "
	const folderFix = "Replace the .kirsch folder link with a real folder to use it"
	const fileFix = "Make it a regular file, not a link, to use it"

	folder := newTrustEnv(t, "")
	realDir := t.TempDir()
	writeAt(t, filepath.Join(realDir, "config.toml"), projectAllowTrue)
	if err := os.Symlink(realDir, filepath.Join(folder.dir, ".kirsch")); err != nil {
		t.Fatal(err)
	}
	_, notices, _ := startup(t, folder)
	want := folder.projectPath + ": project config ignored: its folder is a symlink" + tail + folderFix
	if len(notices) != 1 || notices[0] != want {
		t.Errorf("folder link: notices = %q, want [%q]", notices, want)
	}
	if strings.Contains(notices[0], "regular file") {
		t.Errorf("folder link: the notice tells the user to make the file regular: %q", notices[0])
	}
	_, stderr, err := runTrustWith(t, folder, failingReader{t})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "warning: "+want+"\n") {
		t.Errorf("folder link: kirsch trust stderr = %q, want the same text as a warning", stderr)
	}

	file := newTrustEnv(t, "")
	realFile := filepath.Join(t.TempDir(), "real.toml")
	writeAt(t, realFile, projectAllowTrue)
	if err := os.MkdirAll(filepath.Dir(file.projectPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realFile, file.projectPath); err != nil {
		t.Fatal(err)
	}
	_, notices, _ = startup(t, file)
	want = file.projectPath + ": project config ignored: it is a symlink or not a regular file" + tail + fileFix
	if len(notices) != 1 || notices[0] != want {
		t.Errorf("file link: notices = %q, want [%q]", notices, want)
	}
	if _, stderr, err = runTrustWith(t, file, failingReader{t}); err != nil || !strings.Contains(stderr, "warning: "+want+"\n") {
		t.Errorf("file link: kirsch trust stderr = %q, error %v, want the same text as a warning", stderr, err)
	}
}

// TestDoctorReportsProjectTrust: entry point run with the doctor subcommand and
// the real probes, which main gives the real data-root check. The trust line says
// not trusted before kirsch trust, and trusted after; with the data root inside
// the workspace it says the record would be inside, so the check reached doctor.
func TestDoctorReportsProjectTrust(t *testing.T) {
	e := fullProject(t)
	doctorOut := func() string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		_ = run([]string{"doctor", "--workspace", e.dir}, &stdout, &stderr) // other lines may fail; this one is asserted
		return stdout.String()
	}
	if out := doctorOut(); !strings.Contains(out, "not trusted: run kirsch trust; 1 config, 1 command, 1 agent profile") {
		t.Errorf("before trust, doctor says:\n%s", out)
	}
	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	if out := doctorOut(); !strings.Contains(out, "trusted: 1 config, 1 command, 1 agent profile") || strings.Contains(out, "not trusted") {
		t.Errorf("after trust, doctor says:\n%s", out)
	}
	setStorageDir(t, e, filepath.Join(e.dir, "state", "sessions"))
	if out := doctorOut(); !strings.Contains(out, "trust record would be inside the workspace") {
		t.Errorf("with the data root inside the workspace, doctor says:\n%s", out)
	}
}
