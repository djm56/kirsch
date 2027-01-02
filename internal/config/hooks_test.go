package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// hooksLoad loads a global and a project body (an empty body means no file) and
// returns the config, the Load warnings, the global path and the Load error.
func hooksLoad(t *testing.T, global, project string) (Config, []Warning, string, error) {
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
	return cfg, warns, o.GlobalPath, err
}

// hooksMustLoad is hooksLoad for a load that must succeed.
func hooksMustLoad(t *testing.T, global, project string) (Config, []Warning) {
	t.Helper()
	cfg, warns, _, err := hooksLoad(t, global, project)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg, warns
}

// hookWarns returns the warnings of kind WarnHookIgnored.
func hookWarns(warns []Warning) []Warning {
	var out []Warning
	for _, w := range warns {
		if w.Kind == WarnHookIgnored {
			out = append(out, w)
		}
	}
	return out
}

// hookTable returns one [[hooks]] table holding the given lines, with a valid
// event and run unless the lines replace them (a line for a key is used instead
// of the default one).
func hookTable(lines ...string) string {
	have := map[string]bool{}
	for _, l := range lines {
		if k, _, ok := strings.Cut(l, "="); ok {
			have[strings.TrimSpace(k)] = true
		}
	}
	body := "[[hooks]]\n"
	if !have["event"] {
		body += "event = \"patch_applied\"\n"
	}
	if !have["run"] {
		body += "run = [\"some-binary\", \"arg\"]\n"
	}
	return body + strings.Join(lines, "\n") + "\n"
}

// TestHooksLoadGlobalWithDefaults: a global file with a full hook and a minimal
// one loads with the keys as written, the defaults applied (name hook-<n>, timeout
// 5s, on_error warn), the source and file set, and no warning.
func TestHooksLoadGlobalWithDefaults(t *testing.T) {
	body := hookTable(`name = "record"`, `event = "session_end"`, `run = ["a", "b"]`, `timeout = "1m"`, `on_error = "block"`) +
		"\n[[hooks]]\nevent = \"session_start\"\nrun = [\"x\"]\n"
	cfg, warns, path, err := hooksLoad(t, body, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(warns) != 0 {
		t.Fatalf("warnings: %v", warns)
	}
	want := HookList{
		{Name: "record", Event: HookEventSessionEnd, Run: []string{"a", "b"}, Timeout: time.Minute, OnError: HookOnErrorBlock, Source: HookSourceGlobal, File: path},
		{Name: "hook-2", Event: HookEventSessionStart, Run: []string{"x"}, Timeout: 5 * time.Second, OnError: HookOnErrorWarn, Source: HookSourceGlobal, File: path},
	}
	if !reflect.DeepEqual(cfg.Hooks, want) {
		t.Fatalf("Hooks = %+v\nwant   %+v", cfg.Hooks, want)
	}
}

// TestHooksAllEvents: each of the four events loads, and duplicate names are kept.
func TestHooksAllEvents(t *testing.T) {
	var body string
	for _, ev := range hookEvents {
		body += hookTable(`name = "same"`, `event = "`+ev+`"`)
	}
	cfg, _ := hooksMustLoad(t, body, "")
	if len(cfg.Hooks) != 4 {
		t.Fatalf("got %d hooks", len(cfg.Hooks))
	}
	for i, ev := range hookEvents {
		if cfg.Hooks[i].Event != ev || cfg.Hooks[i].Name != "same" {
			t.Errorf("hook %d = %+v", i, cfg.Hooks[i])
		}
	}
}

// TestHooksInlineArray: `hooks = [ {...} ]` is an array of tables as well.
func TestHooksInlineArray(t *testing.T) {
	cfg, warns := hooksMustLoad(t, `hooks = [{event = "session_end", run = ["x"]}]`+"\n", "")
	if len(warns) != 0 || len(cfg.Hooks) != 1 || cfg.Hooks[0].Name != "hook-1" {
		t.Fatalf("hooks %+v, warnings %v", cfg.Hooks, warns)
	}
}

// TestHooksErrorTexts: each error line of milestone 8.5 D2 and the other texts
// the loader gives. A bad global file stops Load with an error that names the
// file, the entry and the key.
func TestHooksErrorTexts(t *testing.T) {
	tooMany := strings.Repeat("\"a\", ", 64) + "\"a\""
	long := strings.Repeat("a", 4097)
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			"unknown key", hookTable() + hookTable() + hookTable(`runs = ["x"]`),
			`hooks[2]: unknown key "runs" (allowed: name, event, run, timeout, on_error)`,
		},
		{
			"bad event", hookTable() + hookTable(`event = "patch_apply"`),
			`hooks[1].event = "patch_apply": want one of session_start, patch_applied, command_finished, session_end`,
		},
		{
			"missing event", "[[hooks]]\nrun = [\"x\"]\n",
			`hooks[0].event is required: want one of session_start, patch_applied, command_finished, session_end`,
		},
		{
			"event not a string", hookTable(`event = 3`),
			`hooks[0].event must be a string`,
		},
		{
			"missing run", "[[hooks]]\nevent = \"session_end\"\n",
			`hooks[0].run is required and must be a non-empty list of strings`,
		},
		{
			"empty run", hookTable(`run = []`),
			`hooks[0].run is required and must be a non-empty list of strings`,
		},
		{
			"run is a string", hookTable(`run = "some-binary arg"`),
			`hooks[0].run is required and must be a non-empty list of strings`,
		},
		{
			"run element not a string", hookTable(`run = ["x", 3]`),
			`hooks[0].run is required and must be a non-empty list of strings`,
		},
		{
			"first element empty", hookTable(`run = ["", "x"]`),
			`hooks[0].run[0] must not be empty`,
		},
		{
			"too many elements", hookTable(`run = [` + tooMany + `]`),
			`hooks[0].run has 65 elements; at most 64 are allowed`,
		},
		{
			"element too long", hookTable(`run = ["x", "` + long + `"]`),
			`hooks[0].run[1] is 4097 bytes; at most 4096 are allowed`,
		},
		{
			"NUL in element", hookTable(`run = ["x", "a\u0000b"]`),
			`hooks[0].run[1] must not contain a NUL byte`,
		},
		{
			"timeout above max", hookTable(`timeout = "90s"`),
			`hooks[0].timeout = "90s": must be above 0 and at most 60s`,
		},
		{
			"timeout zero", hookTable(`timeout = "0s"`),
			`hooks[0].timeout = "0s": must be above 0 and at most 60s`,
		},
		{
			"timeout negative", hookTable(`timeout = "-5s"`),
			`hooks[0].timeout = "-5s": must be above 0 and at most 60s`,
		},
		{
			"timeout is a number", hookTable(`timeout = 5`),
			`hooks[0].timeout must be a string such as "5s"; a number is not accepted`,
		},
		{
			"timeout is a float", hookTable(`timeout = 5.5`),
			`hooks[0].timeout must be a string such as "5s"; a number is not accepted`,
		},
		{
			"timeout has no unit", hookTable(`timeout = "5"`),
			`hooks[0].timeout = "5": not a duration`,
		},
		{
			"timeout is text", hookTable(`timeout = "soon"`),
			`hooks[0].timeout = "soon": not a duration`,
		},
		{
			"bad on_error", hookTable(`on_error = "ignore"`),
			`hooks[0].on_error = "ignore": want warn or block`,
		},
		{
			"on_error not a string", hookTable(`on_error = true`),
			`hooks[0].on_error must be a string`,
		},
		{
			"name not a string", hookTable(`name = 4`),
			`hooks[0].name must be a string`,
		},
		{
			"name too long", hookTable(`name = "` + strings.Repeat("n", 65) + `"`),
			`hooks[0].name is 65 bytes; at most 64 are allowed`,
		},
		{
			"name with a control character", hookTable(`name = "a\u001b[31mb"`),
			`hooks[0].name must be printable text with no control characters`,
		},
		{
			"name with a tab", hookTable(`name = "a\tb"`),
			`hooks[0].name must be printable text with no control characters`,
		},
		{
			"name with a newline", hookTable(`name = "a\nb"`),
			`hooks[0].name must be printable text with no control characters`,
		},
		{
			"old single table", "[hooks]\npost_patch = \"fmt\"\nstop = \"done\"\n",
			`hooks: want an array of tables ([[hooks]]), not a single table`,
		},
		{
			"hooks is a string", "hooks = \"x\"\n",
			`hooks: want an array of tables ([[hooks]])`,
		},
		{
			"array of non-tables", "hooks = [1, 2]\n",
			`hooks[0]: want a table ([[hooks]])`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, path, err := hooksLoad(t, tc.body, "")
			if err == nil {
				t.Fatalf("Load succeeded for:\n%s", tc.body)
			}
			msg := err.Error()
			if !strings.Contains(msg, "parse "+path) {
				t.Errorf("error does not name the file %s: %v", path, err)
			}
			if !strings.Contains(msg, tc.want) {
				t.Errorf("error = %v\nwant it to contain %q", err, tc.want)
			}
		})
	}
}

// TestHooksErrorEchoIsQuoted: a value echoed in an error is quoted, so a control
// character in it cannot reach the terminal raw.
func TestHooksErrorEchoIsQuoted(t *testing.T) {
	_, _, _, err := hooksLoad(t, hookTable(`event = "a\u001bb"`), "")
	if err == nil {
		t.Fatal("Load succeeded")
	}
	if strings.ContainsRune(err.Error(), 0x1b) {
		t.Fatalf("error holds a raw ESC: %q", err.Error())
	}
	// An unknown key is echoed too.
	_, _, _, err = hooksLoad(t, hookTable(`"a\u001bb" = 1`), "")
	if err == nil || strings.ContainsRune(err.Error(), 0x1b) || !strings.Contains(err.Error(), "unknown key") {
		t.Fatalf("error = %q", err)
	}
}

// TestHooksLimitsAtTheEdge: the values on the right side of each cap load.
func TestHooksLimitsAtTheEdge(t *testing.T) {
	run64 := strings.Repeat("\"a\", ", 63) + "\"a\""
	body := hookTable(`name = "`+strings.Repeat("n", 64)+`"`) +
		hookTable(`run = [`+run64+`]`) +
		hookTable(`run = ["x", "`+strings.Repeat("a", 4096)+`"]`) +
		hookTable(`run = ["x", "", "y"]`) + // only the first element may not be empty
		hookTable(`timeout = "60s"`) +
		hookTable(`timeout = "1m"`) +
		hookTable(`timeout = "1ms"`) +
		hookTable(`name = "naïve — ok"`) +
		hookTable(`name = ""`)
	cfg, _ := hooksMustLoad(t, body, "")
	if len(cfg.Hooks) != 9 {
		t.Fatalf("got %d hooks", len(cfg.Hooks))
	}
	if cfg.Hooks[4].Timeout != MaxHookTimeout || cfg.Hooks[5].Timeout != MaxHookTimeout || cfg.Hooks[6].Timeout != time.Millisecond {
		t.Errorf("timeouts: %v %v %v", cfg.Hooks[4].Timeout, cfg.Hooks[5].Timeout, cfg.Hooks[6].Timeout)
	}
	if cfg.Hooks[8].Name != "hook-9" {
		t.Errorf("an empty name should take the default: %q", cfg.Hooks[8].Name)
	}
}

// TestHooksPerFileCap: 32 hooks load, 33 stop the start (H15).
func TestHooksPerFileCap(t *testing.T) {
	cfg, _ := hooksMustLoad(t, strings.Repeat(hookTable(), 32), "")
	if len(cfg.Hooks) != 32 {
		t.Fatalf("got %d hooks", len(cfg.Hooks))
	}
	_, _, _, err := hooksLoad(t, strings.Repeat(hookTable(), 33), "")
	if err == nil || !strings.Contains(err.Error(), "hooks: 33 entries; at most 32 are allowed in one file") {
		t.Fatalf("error = %v", err)
	}
}

// TestHooksOldTableRefusedInProject: the old [hooks] table in a project file is
// ignored whole with a WarnHookIgnored warning and no other warning about hooks.
func TestHooksOldTableRefusedInProject(t *testing.T) {
	cfg, warns := hooksMustLoad(t, "", "[hooks]\npost_patch = \"fmt\"\n")
	hw := hookWarns(warns)
	if len(hw) != 1 || !strings.Contains(hw[0].Msg, "hooks: want an array of tables ([[hooks]]), not a single table") {
		t.Fatalf("hook warnings: %v", hw)
	}
	for _, w := range warns {
		if w.Kind == WarnProjectIgnored {
			t.Errorf("extra project warning: %v", w)
		}
	}
	if len(cfg.Hooks) != 0 {
		t.Fatalf("Hooks = %+v", cfg.Hooks)
	}
}

// TestHooksProjectRecordedNotApplied: a project file's valid [[hooks]] is
// recorded, appears in HookEntries, and is applied by nothing until ResolveHooks
// is given the trust state. Load returns no warning for it: the old "recorded and
// not applied" text became false once a trusted project's hooks run, so what the
// operator is told is the start notice's, and the WarnHookNotTrusted warning of
// ResolveHooks(false) (TestHooksResolve).
func TestHooksProjectRecordedNotApplied(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "p.toml", hookTable(`name = "p"`, `event = "session_end"`))
	g := write(t, dir, "g.toml", hookTable(`name = "g"`))
	cfg, warns, err := Load(Options{GlobalPath: g, ProjectPath: p})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(warns) != 0 {
		t.Fatalf("warnings: %v; a valid project list gives none at Load", warns)
	}
	if len(cfg.Hooks) != 1 || cfg.Hooks[0].Name != "g" {
		t.Fatalf("Hooks = %+v; want the global hook only", cfg.Hooks)
	}
	if len(cfg.hooks.project) != 1 || cfg.hooks.project[0].Name != "p" || cfg.hooks.project[0].Source != HookSourceProject {
		t.Fatalf("project layer = %+v", cfg.hooks.project)
	}
}

// TestHooksProjectOnly: with no global hook, an untrusted project hook leaves
// Config.Hooks empty.
func TestHooksProjectOnly(t *testing.T) {
	cfg, _ := hooksMustLoad(t, "", hookTable())
	if len(cfg.Hooks) != 0 {
		t.Fatalf("Hooks = %+v", cfg.Hooks)
	}
	if got := len(cfg.HookEntries(false)); got != 1 {
		t.Fatalf("HookEntries = %d entries", got)
	}
}

// TestHooksProjectInvalidIgnored: an invalid project list is ignored whole with a
// WarnHookIgnored warning that names the problem and the file; the start goes on,
// the global hooks stand, and none of the project's valid entries is kept.
func TestHooksProjectInvalidIgnored(t *testing.T) {
	project := hookTable(`name = "ok"`) + hookTable(`event = "nope"`)
	dir := t.TempDir()
	g := write(t, dir, "g.toml", hookTable(`name = "g"`))
	p := write(t, dir, "p.toml", project)
	cfg, warns, err := Load(Options{GlobalPath: g, ProjectPath: p})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	hw := hookWarns(warns)
	if len(hw) != 1 {
		t.Fatalf("hook warnings: %v", hw)
	}
	if hw[0].File != p || hw[0].Key != "hooks" || !strings.Contains(hw[0].Msg, `hooks[1].event = "nope"`) {
		t.Errorf("warning = %+v", hw[0])
	}
	if s := hw[0].String(); !strings.HasPrefix(s, p+": ") || !strings.Contains(s, "ignored") {
		t.Errorf("String() = %q", s)
	}
	if len(cfg.Hooks) != 1 || cfg.Hooks[0].Name != "g" {
		t.Fatalf("Hooks = %+v", cfg.Hooks)
	}
	// Even trusted, nothing of the refused list is applied.
	cfg.ResolveHooks(true)
	if len(cfg.Hooks) != 1 {
		t.Fatalf("Hooks after trust = %+v", cfg.Hooks)
	}
	// The refusal is visible to doctor through HookEntries.
	es := cfg.HookEntries(true)
	if len(es) != 2 {
		t.Fatalf("entries = %+v", es)
	}
	r := es[1]
	if r.Taken || r.Hook.Source != HookSourceProject || r.Hook.File != p || !strings.Contains(r.Reason, `hooks[1].event = "nope"`) {
		t.Errorf("refused entry = %+v", r)
	}
}

// TestHooksProjectPerFileCap: the 32-hook cap holds for a project file too, and
// the over-long list is ignored with a warning instead of stopping the start.
func TestHooksProjectPerFileCap(t *testing.T) {
	cfg, warns := hooksMustLoad(t, "", strings.Repeat(hookTable(), 33))
	hw := hookWarns(warns)
	if len(hw) != 1 || !strings.Contains(hw[0].Msg, "33 entries") {
		t.Fatalf("warnings: %v", warns)
	}
	cfg.ResolveHooks(true)
	if len(cfg.Hooks) != 0 {
		t.Fatalf("Hooks = %+v", cfg.Hooks)
	}
}

// TestHooksProjectOtherKeysStillWarn: the hooks unit does not swallow the
// warnings for the other keys of a project file.
func TestHooksProjectOtherKeysStillWarn(t *testing.T) {
	_, warns := hooksMustLoad(t, "", hookTable()+"\n[telemetry]\ndebug_log = true\n")
	found := false
	for _, w := range warns {
		if w.Key == "telemetry.debug_log" && w.Kind == WarnProjectIgnored {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings: %v", warns)
	}
}

// TestHooksResolve: ResolveHooks(false) leaves the global list alone, and
// ResolveHooks(true) appends the project's after it; the names are numbered over
// the effective list; the state can be changed back and forth.
func TestHooksResolve(t *testing.T) {
	cfg, _ := hooksMustLoad(t, hookTable(`name = "g1"`)+hookTable(), hookTable(`event = "session_end"`)+hookTable(`name = "p2"`))
	names := func() []string {
		var out []string
		for _, h := range cfg.Hooks {
			out = append(out, h.Name)
		}
		return out
	}
	if got := names(); !reflect.DeepEqual(got, []string{"g1", "hook-2"}) {
		t.Fatalf("after Load: %v", got)
	}

	w := cfg.ResolveHooks(false)
	if got := names(); !reflect.DeepEqual(got, []string{"g1", "hook-2"}) {
		t.Fatalf("ResolveHooks(false): %v", got)
	}
	if len(w) != 1 || w[0].Kind != WarnHookNotTrusted || w[0].File == "" || !strings.Contains(w[0].Msg, "2 [[hooks]] entries are not applied") || !strings.Contains(w[0].Msg, "kirsch trust") {
		t.Fatalf("untrusted warning = %+v", w)
	}

	if w := cfg.ResolveHooks(true); len(w) != 0 {
		t.Fatalf("ResolveHooks(true) warnings: %v", w)
	}
	if got := names(); !reflect.DeepEqual(got, []string{"g1", "hook-2", "hook-3", "p2"}) {
		t.Fatalf("ResolveHooks(true): %v", got)
	}
	if cfg.Hooks[2].Source != HookSourceProject || cfg.Hooks[2].Event != HookEventSessionEnd || cfg.Hooks[0].Source != HookSourceGlobal {
		t.Fatalf("sources: %+v", cfg.Hooks)
	}

	cfg.ResolveHooks(false)
	if got := names(); !reflect.DeepEqual(got, []string{"g1", "hook-2"}) {
		t.Fatalf("back to false: %v", got)
	}
}

// TestHooksResolveOneProjectHookWarning: the singular noun.
func TestHooksResolveOneProjectHookWarning(t *testing.T) {
	cfg, _ := hooksMustLoad(t, "", hookTable())
	w := cfg.ResolveHooks(false)
	if len(w) != 1 || !strings.Contains(w[0].Msg, "1 [[hooks]] entry is not applied") {
		t.Fatalf("warning = %+v", w)
	}
}

// TestHooksWarningKinds: each meaning has its own Kind, so code that filters by kind
// can tell them apart (W-A of the m85-d1 review). A refused project list is
// WarnHookIgnored, from Load; a valid list gives no warning at Load; the untrusted
// pass of ResolveHooks is WarnHookNotTrusted; a trusted pass and a refused list
// under ResolveHooks give none.
func TestHooksWarningKinds(t *testing.T) {
	if WarnHookIgnored == WarnHookNotTrusted {
		t.Fatal("the two kinds are equal")
	}

	cfg, warns := hooksMustLoad(t, "", hookTable()+hookTable(`event = "nope"`))
	if len(warns) != 1 || warns[0].Kind != WarnHookIgnored {
		t.Fatalf("refused list: Load warnings %v, want one WarnHookIgnored", warns)
	}
	if w := cfg.ResolveHooks(false); len(w) != 0 {
		t.Errorf("refused list: ResolveHooks(false) = %v, want none (nothing was recorded)", w)
	}

	cfg, warns = hooksMustLoad(t, "", hookTable())
	if len(warns) != 0 {
		t.Fatalf("valid list: Load warnings %v, want none", warns)
	}
	w := cfg.ResolveHooks(false)
	if len(w) != 1 || w[0].Kind != WarnHookNotTrusted {
		t.Fatalf("valid list, untrusted: %v, want one WarnHookNotTrusted", w)
	}
	if s := w[0].String(); !strings.HasPrefix(s, w[0].File+": ") {
		t.Errorf("String() = %q", s)
	}
	if w := cfg.ResolveHooks(true); len(w) != 0 {
		t.Errorf("valid list, trusted: %v, want none", w)
	}
}

// TestHooksEntries: HookEntries lists the global hooks and then the project's, in
// file order, each with its source, whether it is taken and why not.
func TestHooksEntries(t *testing.T) {
	cfg, _ := hooksMustLoad(t, hookTable(`name = "g1"`)+hookTable(), hookTable()+hookTable(`name = "p2"`))
	for _, trusted := range []bool{false, true} {
		es := cfg.HookEntries(trusted)
		if len(es) != 4 {
			t.Fatalf("trusted=%v: %d entries", trusted, len(es))
		}
		wantNames := []string{"g1", "hook-2", "hook-3", "p2"}
		for i, e := range es {
			if e.Hook.Name != wantNames[i] {
				t.Errorf("trusted=%v entry %d name %q, want %q", trusted, i, e.Hook.Name, wantNames[i])
			}
			global := i < 2
			if (e.Hook.Source == HookSourceGlobal) != global {
				t.Errorf("trusted=%v entry %d source %q", trusted, i, e.Hook.Source)
			}
			wantTaken := global || trusted
			if e.Taken != wantTaken {
				t.Errorf("trusted=%v entry %d taken %v", trusted, i, e.Taken)
			}
			wantReason := ""
			if !wantTaken {
				wantReason = HookEntryNotTrusted
			}
			if e.Reason != wantReason {
				t.Errorf("trusted=%v entry %d reason %q, want %q", trusted, i, e.Reason, wantReason)
			}
			if e.Hook.File == "" {
				t.Errorf("trusted=%v entry %d has no file", trusted, i)
			}
		}
	}
	// HookEntries reads only: Config.Hooks is what Load left.
	if len(cfg.Hooks) != 2 {
		t.Fatalf("Hooks = %+v", cfg.Hooks)
	}
}

// TestHooksEntriesAreCopies: changing what HookEntries or Hooks hands out does
// not change the layers behind them.
func TestHooksEntriesAreCopies(t *testing.T) {
	cfg, _ := hooksMustLoad(t, hookTable(`run = ["a", "b"]`), hookTable(`run = ["c"]`))
	cfg.HookEntries(true)[0].Hook.Run[0] = "changed"
	cfg.Hooks[0].Run[0] = "changed too"
	cfg.ResolveHooks(true)
	cfg.Hooks[1].Run[0] = "changed project"
	if got := cfg.hooks.global[0].Run[0]; got != "a" {
		t.Errorf("global layer changed: %q", got)
	}
	if got := cfg.hooks.project[0].Run[0]; got != "c" {
		t.Errorf("project layer changed: %q", got)
	}
}

// TestHooksNoneConfigured: with no [[hooks]] anywhere, the loaded Config holds no
// hook state at all, ResolveHooks changes nothing and HookEntries is empty. A
// project file with other keys, and an empty `hooks` array, are the same.
func TestHooksNoneConfigured(t *testing.T) {
	bodies := []struct{ name, global, project string }{
		{"no files", "", ""},
		{"global without hooks", "[telemetry]\ndebug_log = true\n", ""},
		{"project without hooks", "", "[context]\nproject_files = [\"AGENTS.md\"]\n"},
		{"empty arrays", "hooks = []\n", "hooks = []\n"},
	}
	for _, b := range bodies {
		t.Run(b.name, func(t *testing.T) {
			cfg, warns := hooksMustLoad(t, b.global, b.project)
			if len(hookWarns(warns)) != 0 {
				t.Errorf("hook warnings: %v", warns)
			}
			if cfg.Hooks != nil {
				t.Errorf("Hooks = %#v, want nil", cfg.Hooks)
			}
			if !reflect.DeepEqual(cfg.hooks, hookLayers{}) {
				t.Errorf("hook layers = %+v, want the zero value", cfg.hooks)
			}
			before := cfg
			for _, trusted := range []bool{false, true} {
				if w := cfg.ResolveHooks(trusted); len(w) != 0 {
					t.Errorf("ResolveHooks(%v) warnings: %v", trusted, w)
				}
				if !reflect.DeepEqual(cfg, before) {
					t.Errorf("ResolveHooks(%v) changed the Config", trusted)
				}
				if es := cfg.HookEntries(trusted); len(es) != 0 {
					t.Errorf("HookEntries(%v) = %+v", trusted, es)
				}
			}
		})
	}
}

// TestHooksNoneConfiguredMatchesDefaultsLoad: a Config loaded from a file with no
// hook differs from one loaded with no file in no hook field.
func TestHooksNoneConfiguredMatchesDefaultsLoad(t *testing.T) {
	a, _ := hooksMustLoad(t, "", "")
	b, _ := hooksMustLoad(t, "[telemetry]\ndebug_log = false\n", "")
	if !reflect.DeepEqual(a.Hooks, b.Hooks) || !reflect.DeepEqual(a.hooks, b.hooks) {
		t.Fatalf("hook state differs: %+v %+v / %+v %+v", a.Hooks, a.hooks, b.Hooks, b.hooks)
	}
}

// TestHooksHandBuiltConfig: a Config that did not come from Load keeps the Hooks it
// was given through ResolveHooks, and HookEntries lists them as taken.
func TestHooksHandBuiltConfig(t *testing.T) {
	cfg := Defaults()
	cfg.Hooks = HookList{{Name: "x", Event: HookEventSessionEnd, Run: []string{"y"}, Timeout: time.Second, OnError: HookOnErrorWarn}}
	if w := cfg.ResolveHooks(true); len(w) != 0 || len(cfg.Hooks) != 1 {
		t.Fatalf("ResolveHooks changed a hand-built Config: %+v %v", cfg.Hooks, w)
	}
	es := cfg.HookEntries(false)
	if len(es) != 1 || !es[0].Taken || es[0].Hook.Name != "x" {
		t.Fatalf("entries = %+v", es)
	}
}

// TestHooksNoUnknownKeyWarnings: the five keys are not reported as undecoded.
func TestHooksNoUnknownKeyWarnings(t *testing.T) {
	_, warns := hooksMustLoad(t, hookTable(`name = "a"`, `timeout = "2s"`, `on_error = "block"`), "")
	if len(warns) != 0 {
		t.Fatalf("warnings: %v", warns)
	}
}

// TestHooksWarningString: the one-line form of a WarnHookIgnored warning.
func TestHooksWarningString(t *testing.T) {
	w := Warning{File: "/p/.kirsch/config.toml", Key: "hooks", Kind: WarnHookIgnored, Msg: "something"}
	if got, want := w.String(), "/p/.kirsch/config.toml: something"; got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}

// TestHooksDocExampleLoads: the TOML example under "### `[[hooks]]`" in
// doc/configuration.md loads through the real loader as written, in the layer
// its first line names, with no warning.
func TestHooksDocExampleLoads(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(moduleRoot(t), "doc", "configuration.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(data), "### `[[hooks]]`")
	if !ok {
		t.Fatal("doc/configuration.md has no [[hooks]] section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	bodies, _, err := extractTOMLBlocks(section)
	if err != nil || len(bodies) != 1 {
		t.Fatalf("blocks = %d, err = %v", len(bodies), err)
	}
	if !strings.HasPrefix(bodies[0], layerGlobal+"\n") {
		t.Fatalf("the example's first line is not %q", layerGlobal)
	}
	cfg, warns := hooksMustLoad(t, bodies[0], "")
	if len(warns) != 0 || len(cfg.Hooks) != 1 || cfg.Hooks[0].Name != "record" || cfg.Hooks[0].Event != HookEventPatchApplied {
		t.Fatalf("hooks %+v, warnings %v", cfg.Hooks, warns)
	}
}

// hooksPageBlocks returns every toml block of doc/hooks.md, with its layer and
// markers read by parseDocBlock. A block with no layer comment fails the test.
func hooksPageBlocks(t *testing.T) []docBlock {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(moduleRoot(t), "doc", "hooks.md"))
	if err != nil {
		t.Fatal(err)
	}
	bodies, lines, err := extractTOMLBlocks(string(data))
	if err != nil {
		t.Fatal(err)
	}
	var out []docBlock
	for i, body := range bodies {
		b, err := parseDocBlock("doc/hooks.md", lines[i], body)
		if err != nil {
			t.Fatalf("doc/hooks.md:%d: %v", lines[i], err)
		}
		out = append(out, b)
	}
	return out
}

// loadHooksBlock loads b through Load in the layer it names, with no other file.
func loadHooksBlock(t *testing.T, b docBlock) Config {
	t.Helper()
	global, project := b.body, ""
	if b.project {
		global, project = "", b.body
	}
	cfg, _ := hooksMustLoad(t, global, project)
	return cfg
}

// TestHooksPageExamplesYieldHooks: every toml block of doc/hooks.md, loaded through
// the real loader in its layer and resolved as trusted, holds at least one hook. A
// block that loads clean only because it is empty (the generic loader test would
// pass it) fails here.
func TestHooksPageExamplesYieldHooks(t *testing.T) {
	blocks := hooksPageBlocks(t)
	if len(blocks) < 2 {
		t.Fatalf("doc/hooks.md holds %d toml blocks, want at least 2 (the project snippet and the example)", len(blocks))
	}
	for _, b := range blocks {
		t.Run(fmt.Sprintf("line %d", b.line), func(t *testing.T) {
			cfg := loadHooksBlock(t, b)
			if w := cfg.ResolveHooks(true); len(w) != 0 {
				t.Errorf("ResolveHooks(true) warnings: %v", w)
			}
			if len(cfg.Hooks) == 0 {
				t.Error("the block applies no hook when trusted")
			}
			if len(cfg.HookEntries(true)) == 0 {
				t.Error("HookEntries(true) lists no hook")
			}
		})
	}
}

// TestHooksPageProjectBlockNeedsTrust: a block of doc/hooks.md marked "# needs trust"
// is a project-layer block whose hooks are applied only after trust. Resolved
// untrusted, it gives one WarnHookNotTrusted warning that tells the reader to run
// kirsch trust, and Config.Hooks, the list the host runs, holds none of its hooks.
// Resolved trusted, there is no such warning and Config.Hooks holds them. The
// assertions are on Config.Hooks, the list ResolveHooks sets: HookEntries sets Taken
// from its own argument, so a check on it could not fail when the gate broke. The
// trusted half is the control: a block that was not subject to trust would fail the
// untrusted half.
func TestHooksPageProjectBlockNeedsTrust(t *testing.T) {
	n := 0
	for _, b := range hooksPageBlocks(t) {
		if !b.trust {
			continue
		}
		n++
		t.Run(fmt.Sprintf("line %d", b.line), func(t *testing.T) {
			cfg := loadHooksBlock(t, b)

			warns := cfg.ResolveHooks(false)
			var notTrusted []Warning
			for _, w := range warns {
				if w.Kind == WarnHookNotTrusted {
					notTrusted = append(notTrusted, w)
				}
			}
			if len(notTrusted) != 1 || !strings.Contains(notTrusted[0].Msg, "kirsch trust") {
				t.Errorf("untrusted: want one WarnHookNotTrusted warning that names kirsch trust, got %v", warns)
			}
			if len(cfg.Hooks) != 0 {
				t.Errorf("untrusted: Config.Hooks holds %+v, want none", cfg.Hooks)
			}

			warns = cfg.ResolveHooks(true)
			for _, w := range warns {
				if w.Kind == WarnHookNotTrusted {
					t.Errorf("trusted: unexpected warning %v", w)
				}
			}
			if len(cfg.Hooks) == 0 {
				t.Fatal("trusted: Config.Hooks holds no hook")
			}
			for _, h := range cfg.Hooks {
				if h.Source != HookSourceProject {
					t.Errorf("trusted: hook %q has source %q, want %q", h.Name, h.Source, HookSourceProject)
				}
			}
		})
	}
	if n == 0 {
		t.Fatal("doc/hooks.md has no toml block marked \"# needs trust\"")
	}
}

// TestHooksNoServiceNames: the hook code and its page name no particular service.
// Hooks are a general feature (milestone 8.5, ground rules).
func TestHooksNoServiceNames(t *testing.T) {
	src, err := os.ReadFile("hooks.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"slack", "github", "discord", "jira", "pagerduty", "teams"} {
		if strings.Contains(strings.ToLower(string(src)), banned) {
			t.Errorf("hooks.go names a service: %q", banned)
		}
	}
}
