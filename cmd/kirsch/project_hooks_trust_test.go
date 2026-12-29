package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/projectfiles"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// projectHookBody is a project config with one session_start hook. session_start is
// the event whose presence the App reports (HasSessionStartHook), so a test can tell
// whether the host holds the hook without running it.
const projectHookBody = "[[hooks]]\nname = \"gate\"\nevent = \"session_start\"\nrun = [\"./tools/notify\", \"a b\"]\n"

// globalAuditHook is a global-file hook on another event, so a user hook and a
// project hook can be told apart in the App.
const globalAuditHook = "\n[[hooks]]\nname = \"audit\"\nevent = \"session_end\"\nrun = [\"audit\"]\n"

// notTrustedOneHook is the start notice of a project that holds one hook and
// nothing else a trust covers.
const notTrustedOneHook = "project files not trusted: run kirsch trust to use 1 hook from .kirsch"

// appendGlobal adds text to the end of e's global config.
func appendGlobal(t *testing.T, e trustEnv, text string) {
	t.Helper()
	path := filepath.Join(e.cfgHome, "kirsch", "config.toml")
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(old, text...), 0o600); err != nil {
		t.Fatal(err)
	}
}

// hookNames returns the names and sources of the hooks in cfg, as "name/source".
func hookNames(cfg config.Config) []string {
	var out []string
	for _, h := range cfg.Hooks {
		out = append(out, h.Name+"/"+h.Source)
	}
	return out
}

// sameStrings reports whether a and b hold the same strings in the same order.
func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// recordTrustAt records e's current covered set as trusted in the data root root.
func recordTrustAt(t *testing.T, e trustEnv, root string) {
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

// TestProjectHooksNeedTrust: entry point buildApp. An untrusted project hook is not
// in Config.Hooks, the App does not hold it, the /hooks view lists it as not taken,
// and the start notice names it; the global hook is there either way. After `kirsch
// trust` the project hook is in the list after the global one, the App holds it, the
// view says it is taken, and there is no notice.
func TestProjectHooksNeedTrust(t *testing.T) {
	e := newTrustEnv(t, projectHookBody)
	appendGlobal(t, e, globalAuditHook)

	a, notices, cfg := startup(t, e)
	if got := hookNames(cfg); !sameStrings(got, []string{"audit/global"}) {
		t.Errorf("untrusted: hooks = %v, want only the global one", got)
	}
	if a.HasSessionStartHook() {
		t.Error("untrusted: the App holds the project's session_start hook")
	}
	if len(notices) != 1 || notices[0] != notTrustedOneHook {
		t.Errorf("untrusted: notices = %q, want [%q]", notices, notTrustedOneHook)
	}
	want := []app.HookView{
		{Name: "audit", Event: "session_end", Source: "global", Taken: true},
		{Name: "gate", Event: "session_start", Source: "project", Taken: false, Reason: "not trusted"},
	}
	if got := a.HookViews(); !sameViews(got, want) {
		t.Errorf("untrusted: views = %+v, want %+v", got, want)
	}

	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	a, notices, cfg = startup(t, e)
	if got := hookNames(cfg); !sameStrings(got, []string{"audit/global", "gate/project"}) {
		t.Errorf("trusted: hooks = %v, want the global hook then the project's", got)
	}
	if !a.HasSessionStartHook() {
		t.Error("trusted: the App does not hold the project's session_start hook")
	}
	if len(notices) != 0 {
		t.Errorf("trusted: notices = %q, want none", notices)
	}
	want[1].Taken, want[1].Reason = true, ""
	if got := a.HookViews(); !sameViews(got, want) {
		t.Errorf("trusted: views = %+v, want %+v", got, want)
	}
}

// TestHookViewsFollowTheHostList: entry point buildApp with an adjust function. A
// row is taken only when the hook is in the list the host was given. A trusted
// project whose list an adjust function then clears shows every row as not taken
// (not "taken" because the project is trusted), the project row with the reason
// "not loaded at start" since the project is trusted; and an untrusted project that is the
// only source of hooks (no global hook, so no host) shows its one row as not taken
// and not trusted.
func TestHookViewsFollowTheHostList(t *testing.T) {
	build := func(t *testing.T, e trustEnv, adjust ...func(*config.Config)) *app.App {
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
		a, _, _ := buildApp(ws, &cfg, warnings, log, adjust...)
		t.Cleanup(a.Close)
		return a
	}

	t.Run("trusted, list cleared by adjust", func(t *testing.T) {
		e := newTrustEnv(t, projectHookBody)
		appendGlobal(t, e, globalAuditHook)
		if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
			t.Fatal(err)
		}
		a := build(t, e, func(c *config.Config) { c.Hooks = nil })
		want := []app.HookView{
			{Name: "audit", Event: "session_end", Source: "global", Reason: "not loaded at start"},
			{Name: "gate", Event: "session_start", Source: "project", Reason: "not loaded at start"},
		}
		if got := a.HookViews(); !sameViews(got, want) {
			t.Errorf("views = %+v, want %+v", got, want)
		}
		if a.HasSessionStartHook() {
			t.Error("the App holds a hook the adjust function removed")
		}
	})

	t.Run("untrusted project hook only, no host", func(t *testing.T) {
		e := newTrustEnv(t, projectHookBody)
		a := build(t, e)
		want := []app.HookView{
			{Name: "gate", Event: "session_start", Source: "project", Reason: "not trusted"},
		}
		if got := a.HookViews(); !sameViews(got, want) {
			t.Errorf("views = %+v, want %+v", got, want)
		}
		if a.HasSessionStartHook() {
			t.Error("the App holds the untrusted project's hook")
		}
	})
}

// sameViews reports whether two hook views are equal row by row.
func sameViews(a, b []app.HookView) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestProjectHooksUserHooksRunEitherWay: a project with only a global hook set
// runs it with or without a project config, trusted or not (the controls of the
// gate: the gate must not be a switch for hooks in general).
func TestProjectHooksUserHooksRunEitherWay(t *testing.T) {
	for name, body := range map[string]string{
		"no project file":          "",
		"project file, no hooks":   projectAllowTrue,
		"project file with a hook": projectHookBody,
	} {
		t.Run(name, func(t *testing.T) {
			e := newTrustEnv(t, body)
			appendGlobal(t, e, globalAuditHook)
			_, _, cfg := startup(t, e)
			if len(cfg.Hooks) == 0 || cfg.Hooks[0].Name != "audit" || cfg.Hooks[0].Source != "global" {
				t.Errorf("hooks = %v, want the global hook first", hookNames(cfg))
			}
		})
	}
}

// TestProjectHookEditUntrusts: an edit to the covered bytes takes the hook away
// again, by the existing byte record. Each row trusts first, then changes the
// covered set: one byte of the config (a comment), the hook's own argv, a command
// file added, and a command file that was covered and removed. The control row
// changes nothing and stays trusted.
func TestProjectHookEditUntrusts(t *testing.T) {
	const cmdFile = ".kirsch/commands/hi.md"
	cases := []struct {
		name   string
		before func(t *testing.T, e trustEnv)
		change func(t *testing.T, e trustEnv)
		want   bool // still trusted after the change
	}{
		{"control: no change", nil, func(*testing.T, trustEnv) {}, true},
		{"one byte added", nil, func(t *testing.T, e trustEnv) { e.writeProject(t, projectHookBody+"#\n") }, false},
		{"argv changed", nil, func(t *testing.T, e trustEnv) {
			e.writeProject(t, strings.Replace(projectHookBody, "./tools/notify", "./tools/other", 1))
		}, false},
		{"command added", nil, func(t *testing.T, e trustEnv) { e.writeFile(t, cmdFile, cmdBody) }, false},
		{"command removed", func(t *testing.T, e trustEnv) { e.writeFile(t, cmdFile, cmdBody) }, func(t *testing.T, e trustEnv) {
			if err := os.Remove(filepath.Join(e.dir, cmdFile)); err != nil {
				t.Fatal(err)
			}
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newTrustEnv(t, projectHookBody)
			if tc.before != nil {
				tc.before(t, e)
			}
			if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
				t.Fatal(err)
			}
			if _, notices, cfg := startup(t, e); len(cfg.Hooks) != 1 || len(notices) != 0 {
				t.Fatalf("setup: hooks %v notices %q, want the trusted hook and no notice", hookNames(cfg), notices)
			}
			tc.change(t, e)
			a, notices, cfg := startup(t, e)
			if got := len(cfg.Hooks) == 1; got != tc.want {
				t.Errorf("hook present after the change = %v, want %v", got, tc.want)
			}
			if a.HasSessionStartHook() != tc.want {
				t.Errorf("App holds the hook = %v, want %v", a.HasSessionStartHook(), tc.want)
			}
			if tc.want {
				return
			}
			if len(notices) != 1 || !strings.Contains(notices[0], "run kirsch trust to use 1 hook") {
				t.Errorf("notices = %q, want one naming the hook", notices)
			}
		})
	}
}

// TestProjectHookUntrustedRecordStates: every untrusted state of amendment 116
// (10) that has not got a test of its own above takes the hook away and says so: an
// old-format record, an unreadable record, and a data root inside the workspace
// whose record is otherwise correct. The control is the same record, correct and
// outside the workspace, which trusts.
func TestProjectHookUntrustedRecordStates(t *testing.T) {
	const inside = "project policy trust record is inside the workspace, nothing is trusted"

	e := newTrustEnv(t, projectHookBody)
	recordTrustAt(t, e, e.dataRoot)
	if _, notices, cfg := startup(t, e); len(cfg.Hooks) != 1 || len(notices) != 0 {
		t.Fatalf("control: hooks %v notices %q, want trusted", hookNames(cfg), notices)
	}

	t.Run("old-format record", func(t *testing.T) {
		e := newTrustEnv(t, projectHookBody)
		if err := os.MkdirAll(e.dataRoot, 0o700); err != nil {
			t.Fatal(err)
		}
		legacy := `{"` + canonical(t, e) + `": "` + strings.Repeat("a", 64) + `"}`
		if err := os.WriteFile(e.trustFile(), []byte(legacy), 0o600); err != nil {
			t.Fatal(err)
		}
		_, notices, cfg := startup(t, e)
		if len(cfg.Hooks) != 0 || len(notices) != 1 || notices[0] != notTrustedOneHook {
			t.Errorf("hooks %v notices %q, want no hook and the one notice", hookNames(cfg), notices)
		}
	})

	t.Run("unreadable record", func(t *testing.T) {
		e := newTrustEnv(t, projectHookBody)
		if err := os.MkdirAll(e.dataRoot, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.trustFile(), []byte("this is not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, notices, cfg := startup(t, e)
		if len(cfg.Hooks) != 0 || len(notices) != 2 || !strings.HasPrefix(notices[0], "project policy trust record unreadable, nothing is trusted") || notices[1] != notTrustedOneHook {
			t.Errorf("hooks %v notices %q, want no hook, the record notice, then the hook notice", hookNames(cfg), notices)
		}
	})

	t.Run("data root inside the workspace", func(t *testing.T) {
		e := newTrustEnv(t, projectHookBody)
		root := setStorageDir(t, e, filepath.Join(e.dir, "state", "sessions"))
		recordTrustAt(t, e, root)
		_, notices, cfg := startup(t, e)
		if len(cfg.Hooks) != 0 || len(notices) != 2 || notices[0] != inside || notices[1] != notTrustedOneHook {
			t.Errorf("hooks %v notices %q, want no hook, %q, then the hook notice", hookNames(cfg), notices, inside)
		}
	})
}

// TestProjectHooksOnlyConfigGetsNotice: a project whose only covered content is a
// config with hooks is no longer one that "leaves nothing out": it gets the notice.
// A config with neither allow entries nor hooks still gets none (the control, kept
// from amendment 116 (11)).
func TestProjectHooksOnlyConfigGetsNotice(t *testing.T) {
	_, notices, _ := startup(t, newTrustEnv(t, projectHookBody))
	if len(notices) != 1 || notices[0] != notTrustedOneHook {
		t.Errorf("hooks only: notices = %q, want [%q]", notices, notTrustedOneHook)
	}
	_, notices, _ = startup(t, newTrustEnv(t, "[policy]\nallow_session_scoped_grants = false\n"))
	if len(notices) != 0 {
		t.Errorf("control, no allow and no hook: notices = %q, want none", notices)
	}
	// The order in a real project: allow entries, hooks, commands, agent profiles.
	e := newTrustEnv(t, projectAllowTrue+projectHookBody)
	e.writeFile(t, ".kirsch/commands/hi.md", cmdBody)
	_, notices, _ = startup(t, e)
	const want = "project files not trusted: run kirsch trust to use 1 allow entry, 1 hook and 1 command from .kirsch"
	if len(notices) != 1 || notices[0] != want {
		t.Errorf("notices = %q, want [%q]", notices, want)
	}
}

// TestProjectHookNoticeReachesTheTUI: the hook notice goes out through
// announcePolicyNotices, the call run() and `kirsch run` make, so it is a transcript
// notice.
func TestProjectHookNoticeReachesTheTUI(t *testing.T) {
	a, notices, _ := startup(t, newTrustEnv(t, projectHookBody))
	got := make(chan string, 4)
	a.SetSendFn(func(m any) {
		if n, ok := m.(tui.NoticeMsg); ok {
			got <- n.Text
		}
	})
	announcePolicyNotices(a, telemetry.Disabled(), notices)
	select {
	case n := <-got:
		if n != notTrustedOneHook {
			t.Errorf("notice = %q, want %q", n, notTrustedOneHook)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no notice reached the TUI")
	}
}

// TestRunPathGatesProjectHooks: `kirsch run` builds its App through buildApp with an
// adjust function (--max-turns), so it takes the same trust gate. The test calls
// buildApp as run does; the source-level check that run calls buildApp is
// TestRunWiresStartThroughSharedFunctions.
func TestRunPathGatesProjectHooks(t *testing.T) {
	e := newTrustEnv(t, projectHookBody)
	build := func() (config.Config, []string) {
		ws, err := workspace.Detect(e.dir)
		if err != nil {
			t.Fatal(err)
		}
		home, _ := os.UserHomeDir()
		cfg, warnings, err := loadStartConfig(ws, home)
		if err != nil {
			t.Fatal(err)
		}
		a, _, notices := buildApp(ws, &cfg, warnings, telemetry.Disabled(), func(c *config.Config) { c.Agent.MaxToolRounds = 7 })
		t.Cleanup(a.Close)
		return cfg, notices
	}
	cfg, notices := build()
	if len(cfg.Hooks) != 0 || len(notices) != 1 || notices[0] != notTrustedOneHook {
		t.Errorf("untrusted: hooks %v notices %q", hookNames(cfg), notices)
	}
	if _, _, err := runTrustCmd(t, e, "y\n"); err != nil {
		t.Fatal(err)
	}
	cfg, notices = build()
	if len(cfg.Hooks) != 1 || len(notices) != 0 || cfg.Agent.MaxToolRounds != 7 {
		t.Errorf("trusted: hooks %v notices %q rounds %d", hookNames(cfg), notices, cfg.Agent.MaxToolRounds)
	}
}

// TestTrustListsProjectHooks: `kirsch trust` lists each project hook under the
// config, after the allow entries and before the question, as `hook: <name> on
// <event> (on_error <policy>, timeout <duration>): <argv>`, each argv element
// quoted. A hook that sets neither shows the defaults (warn, 5s); one that sets them
// shows what it set. A hook with no name shows the name the host gives it, counting
// the global hooks first. Trust records the manifest, and the hook then runs.
func TestTrustListsProjectHooks(t *testing.T) {
	body := projectAllowTrue +
		projectHookBody +
		"[[hooks]]\nevent = \"patch_applied\"\nrun = [\"fmt\", \"-w\"]\non_error = \"block\"\ntimeout = \"10s\"\n"
	e := newTrustEnv(t, body)
	appendGlobal(t, e, globalAuditHook)
	stdout, stderr, err := runTrustCmd(t, e, "y\n")
	if err != nil || stderr != "" {
		t.Fatalf("run = %v, stderr %q", err, stderr)
	}
	want := "workspace: " + canonical(t, e) + "\n" +
		"config:\n  .kirsch/config.toml\n" +
		"    allow: true\n" +
		"    hook: gate on session_start (on_error warn, timeout 5s): \"./tools/notify\" \"a b\"\n" +
		"    hook: hook-3 on patch_applied (on_error block, timeout 10s): \"fmt\" \"-w\"\n" +
		"trust these files? [y/N] trusted 1 files in " + canonical(t, e) + "\n"
	if stdout != want {
		t.Errorf("stdout = %q\nwant     %q", stdout, want)
	}
	if _, _, cfg := startup(t, e); len(cfg.Hooks) != 3 {
		t.Errorf("after trust: hooks = %v, want 3", hookNames(cfg))
	}
}

// TestTrustHookListingIsSanitised: a hostile argv, with an escape sequence, a
// newline, a carriage return, a bidi override and bytes that are not UTF-8, is shown
// quoted on one line: no raw control byte reaches stdout, and the listing keeps one
// line per hook.
func TestTrustHookListingIsSanitised(t *testing.T) {
	body := "[[hooks]]\nname = \"gate\"\nevent = \"session_end\"\n" +
		"run = [\"tool\", \"a\\u001b[2Jb\", \"x\\ny\", \"r\\rs\", \"\\u202eevil\", \"bel\\u0007\"]\n"
	e := newTrustEnv(t, body)
	stdout, _, err := runTrustCmd(t, e, "n\n")
	if err != nil {
		t.Fatal(err)
	}
	line := `    hook: gate on session_end (on_error warn, timeout 5s): "tool" "a\x1b[2Jb" "x\ny" "r\rs" "\u202eevil" "bel\a"` + "\n"
	if !strings.Contains(stdout, line) {
		t.Errorf("stdout = %q, want it to hold %q", stdout, line)
	}
	for _, r := range strings.TrimSuffix(stdout, "\n") {
		if r != '\n' && (r < 0x20 || r == 0x7f || r == 0x202e) {
			t.Errorf("stdout holds the raw control rune %U: %q", r, stdout)
		}
	}
	if n := strings.Count(stdout, "hook: "); n != 1 {
		t.Errorf("%d hook lines, want 1: %q", n, stdout)
	}
}

// TestTrustNamesARefusedHookList: a project hooks list that did not validate is
// dropped whole; `kirsch trust` says so on stderr and lists no hook, and the start
// shows the same text as a notice (W2 of the m85-d1 review).
func TestTrustNamesARefusedHookList(t *testing.T) {
	body := projectAllowTrue + "[[hooks]]\nname = \"ok\"\nevent = \"session_end\"\nrun = [\"x\"]\n[[hooks]]\nevent = \"nope\"\nrun = [\"y\"]\n"
	e := newTrustEnv(t, body)
	stdout, stderr, err := runTrustCmd(t, e, "n\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout, "hook:") {
		t.Errorf("stdout lists a hook of a refused list: %q", stdout)
	}
	const wantPart = `hooks[1].event = "nope"`
	if !strings.Contains(stderr, "warning: ") || !strings.Contains(stderr, wantPart) || !strings.Contains(stderr, "none of this project file's hooks will run") {
		t.Errorf("stderr = %q, want a warning naming the problem and the cost", stderr)
	}
	_, notices, cfg := startup(t, e)
	if len(cfg.Hooks) != 0 {
		t.Errorf("hooks %v of a refused list are in the config", hookNames(cfg))
	}
	var got []string
	for _, n := range notices {
		if strings.Contains(n, wantPart) {
			got = append(got, n)
		}
	}
	if len(got) != 1 || !strings.HasSuffix(got[0], "none of this project file's hooks will run, trusted or not") {
		t.Errorf("notices = %q, want one start notice for the refused list", notices)
	}
}

// TestHookListIgnoredNotices: entry point hookListIgnoredNotices. Only a
// WarnHookIgnored warning gives a notice; the untrusted-pass kind, which has its own
// meaning, and every other kind give none. Control bytes in a message are shown quoted.
func TestHookListIgnoredNotices(t *testing.T) {
	ws := []config.Warning{
		{File: "/p/.kirsch/config.toml", Key: "hooks", Kind: config.WarnHookNotTrusted, Msg: "1 [[hooks]] entry is not applied"},
		{File: "/p/.kirsch/config.toml", Key: "x", Kind: config.WarnProjectIgnored, Msg: "other"},
		{File: "/p/.kirsch/config.toml", Key: "hooks", Kind: config.WarnHookIgnored, Msg: "every [[hooks]] entry in this file is ignored: bad\x1b[2J"},
	}
	got := hookListIgnoredNotices(ws)
	if len(got) != 1 || strings.ContainsRune(got[0], 0x1b) || !strings.Contains(got[0], "every [[hooks]] entry in this file is ignored") {
		t.Errorf("notices = %q, want one, with the escape quoted", got)
	}
	if got := hookListIgnoredNotices(nil); len(got) != 0 {
		t.Errorf("no warnings gave %q", got)
	}
}
