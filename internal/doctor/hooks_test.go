//go:build unix

package doctor

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/workspace"
)

// hookBlock is one [[hooks]] table.
func hookBlock(name, event, runWord, onError string) string {
	s := "[[hooks]]\n"
	if name != "" {
		s += "name = \"" + name + "\"\n"
	}
	s += "event = \"" + event + "\"\nrun = [\"" + runWord + "\", \"arg\"]\n"
	if onError != "" {
		s += "on_error = \"" + onError + "\"\n"
	}
	return s
}

// writeExec writes an executable file, creating its folder.
func writeExec(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil { // #nosec G306 -- a test fixture that is never run
		t.Fatal(err)
	}
}

// setGlobal appends extra (hook tables) to the fixture's global config.
func (f trustFix) setGlobal(t *testing.T, extra string) {
	t.Helper()
	writeFile(t, f.cfg, "[session]\nstorage_dir = \""+f.storage+"\"\n"+extra)
}

// hookRun runs doctor on the fixture with the given LookPath and
// DataRootInsideWorkspace, and returns the outcome.
func (f trustFix) hookRun(t *testing.T, look func(string) (string, error), inside func(string, string) (bool, error)) Outcome {
	t.Helper()
	return Run(Options{
		LookPath:                look,
		WorkspaceFlag:           f.ws,
		GlobalConfigPath:        f.cfg,
		HomeDir:                 f.home,
		DataRootInsideWorkspace: inside,
	})
}

// hookLines returns the "hook" lines of out, in report order.
func hookLines(out Outcome) []Result { return find(out.Results, checkHook) }

// names lists the check names of results, in order.
func names(results []Result) []string {
	var out []string
	for _, r := range results {
		out = append(out, r.Name)
	}
	return out
}

// TestHookLinesAbsentWithNoHooks: with no hook configured the report has no hooks
// or hook line, and the lines are exactly the ones doctor printed before hooks
// existed, in the same order, with the trust line last. Both a trusted and an
// untrusted project are checked, since the trust state must not make a line appear.
func TestHookLinesAbsentWithNoHooks(t *testing.T) {
	want := []string{"git", "rg", "repository", "config", "offline", "key", "backend", "model", "context", "state", "lock", "trust"}
	for _, trusted := range []bool{false, true} {
		f := newTrustFix(t, map[string]string{trustCfg: "[policy]\nallow = [\"true\"]\n"})
		if trusted {
			f.trust(t)
		}
		out := f.hookRun(t, lookWithout(), outside)
		if got := names(out.Results); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("trusted=%v: lines = %v, want %v", trusted, got, want)
		}
		var buf bytes.Buffer
		if err := Report(&buf, "test", out.Results); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(buf.String(), "hook") {
			t.Errorf("trusted=%v: a report with no hooks mentions one:\n%s", trusted, buf.String())
		}
	}
}

// TestHookLinesSitBeforeTrust: with hooks configured the summary and the hook
// lines come after the lock line and before the trust line, which stays last (the
// order TestStateAndLockLinesFollowContext pins without hooks).
func TestHookLinesSitBeforeTrust(t *testing.T) {
	f := newTrustFix(t, map[string]string{trustCfg: hookBlock("gate", "patch_applied", "p-bin", "")})
	f.setGlobal(t, hookBlock("rec", "session_end", "g-bin", ""))
	out := f.hookRun(t, lookWithout(), outside)
	n := names(out.Results)
	tail := strings.Join(n[len(n)-5:], ",")
	if tail != "lock,hooks,hook,hook,trust" {
		t.Fatalf("last lines = %s, want lock,hooks,hook,hook,trust (all: %v)", tail, n)
	}
	if got := find(out.Results, "hooks")[0]; got.Status != StatusOK || !strings.HasPrefix(got.Detail, "2 hooks: 1 global, 1 project; 1 taken, 1 not taken") {
		t.Errorf("summary = %+v", got)
	}
}

// TestHookLineStatuses: the status table of D9, one case per row, and the
// listing of an untrusted project hook.
func TestHookLineStatuses(t *testing.T) {
	cases := []struct {
		name    string
		global  string // hook tables of the global config
		project string // hook tables of the project config, "" for none
		trusted bool
		missing string // a run[0] word LookPath cannot find
		status  Status
		want    []string // texts the hook line must hold
		notWant []string
	}{
		{
			"global resolves", hookBlock("rec", "patch_applied", "g-bin", ""), "", false, "", StatusOK,
			[]string{"rec on patch_applied", "source global", "trust not needed (global)", `run[0] "g-bin" found at /fake/bin/g-bin`},
			nil,
		},
		{
			"global missing block session_start", hookBlock("gate", "session_start", "g-bin", "block"), "", false, "g-bin", StatusFail,
			[]string{"gate on session_start", `run[0] "g-bin" not found on PATH`, "the start would stop"},
			nil,
		},
		{
			"global missing block other event", hookBlock("gate", "patch_applied", "g-bin", "block"), "", false, "g-bin", StatusWarn,
			[]string{`not found on PATH`},
			[]string{"would stop"},
		},
		{
			"global missing warn session_start", hookBlock("gate", "session_start", "g-bin", "warn"), "", false, "g-bin", StatusWarn,
			[]string{`not found on PATH`},
			[]string{"would stop"},
		},
		{
			"project trusted resolves", "", hookBlock("p", "patch_applied", "p-bin", ""), true, "", StatusOK,
			[]string{"p on patch_applied", "source project .kirsch/config.toml", "trust trusted", "found at /fake/bin/p-bin"},
			[]string{"ignored", "does not cover"},
		},
		{
			"project trusted missing block session_start", "", hookBlock("p", "session_start", "p-bin", "block"), true, "p-bin", StatusFail,
			[]string{"the start would stop"},
			nil,
		},
		{
			"project untrusted is listed and warns", "", hookBlock("p", "patch_applied", "p-bin", ""), false, "", StatusWarn,
			[]string{"p on patch_applied", "source project", "trust not trusted", "ignored until kirsch trust"},
			nil,
		},
		{
			"project untrusted missing block session_start is not a fail", "", hookBlock("p", "session_start", "p-bin", "block"), false, "p-bin", StatusWarn,
			[]string{"ignored until kirsch trust", "not found on PATH"},
			[]string{"would stop"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{}
			if tc.project != "" {
				files[trustCfg] = tc.project
			}
			f := newTrustFix(t, files)
			f.setGlobal(t, tc.global)
			if tc.trusted {
				f.trust(t)
			}
			out := f.hookRun(t, lookWithout(tc.missing), outside)
			lines := hookLines(out)
			if len(lines) != 1 {
				t.Fatalf("hook lines = %+v, want one", lines)
			}
			if lines[0].Status != tc.status {
				t.Errorf("status = %v, want %v: %+v", lines[0].Status, tc.status, lines[0])
			}
			for _, w := range tc.want {
				if !strings.Contains(lines[0].Detail, w) {
					t.Errorf("detail %q lacks %q", lines[0].Detail, w)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(lines[0].Detail, w) {
					t.Errorf("detail %q holds %q", lines[0].Detail, w)
				}
			}
			if tc.status == StatusFail != Failed(out.Results) {
				t.Errorf("Failed(results) = %v for a %v hook line", Failed(out.Results), tc.status)
			}
		})
	}
}

// TestUntrustedProjectHookGivesWarnAndNoFail: an untrusted project hook is
// listed (it is not in Config.Hooks, so a listing built from that would drop it)
// and the report carries a warn for it, replacing the m85-d7 note on the trust
// line, which is now the plain trust result again.
func TestUntrustedProjectHookGivesWarnAndNoFail(t *testing.T) {
	f := newTrustFix(t, map[string]string{trustCfg: hookBlock("p", "patch_applied", "p-bin", "") + hookBlock("q", "session_end", "p-bin", "")})
	out, trust := f.run(t, outside)
	if len(out.Config.Hooks) != 0 {
		t.Fatalf("control: Config.Hooks = %+v, want none while untrusted", out.Config.Hooks)
	}
	lines := hookLines(out)
	if len(lines) != 2 {
		t.Fatalf("hook lines = %+v, want both untrusted hooks", lines)
	}
	for _, l := range lines {
		if l.Status != StatusWarn || !strings.Contains(l.Detail, "ignored until kirsch trust") {
			t.Errorf("hook line = %+v, want a warn ignored until kirsch trust", l)
		}
	}
	if Failed(out.Results) {
		t.Errorf("an untrusted project hook must not fail doctor: %+v", out.Results)
	}
	if strings.Contains(trust.Detail, "hook") {
		t.Errorf("trust line %+v still carries the m85-d7 hook notice", trust)
	}
	if want := "not trusted: run kirsch trust; 1 config"; trust.Detail != want {
		t.Errorf("trust line detail = %q, want the plain %q", trust.Detail, want)
	}
}

// TestHookTrustNotChecked: when the trust check was not made (no
// DataRootInsideWorkspace) doctor cannot say a project hook runs, so it lists it as
// not taken and says why, a warn.
func TestHookTrustNotChecked(t *testing.T) {
	f := newTrustFix(t, map[string]string{trustCfg: hookBlock("p", "patch_applied", "p-bin", "")})
	out := f.hookRun(t, lookWithout(), nil)
	lines := hookLines(out)
	if len(lines) != 1 || lines[0].Status != StatusWarn ||
		!strings.Contains(lines[0].Detail, "trust not checked") || !strings.Contains(lines[0].Detail, "not taken: trust was not checked") {
		t.Errorf("hook lines = %+v", lines)
	}
}

// TestHookRunPathResolution: a word with a path separator is stat-ed, a relative
// one against the workspace root (where the host starts the hook), not against the
// folder doctor runs in; a folder and a file with no execute bit are not found; a
// bare name goes through LookPath only. A project hook that runs a file inside the
// workspace is a warn that says trust does not cover the file, and a global hook
// that does is not. The fixture files are never run: doctor only stats them.
func TestHookRunPathResolution(t *testing.T) {
	f := newTrustFix(t, nil)
	// Work from a temp folder, so the same-named file below lands there and not in the
	// source tree; t.Chdir puts the old folder back when the test ends.
	cwd := t.TempDir()
	t.Chdir(cwd)
	writeExec(t, filepath.Join(f.ws, "tools", "notify"))
	writeFile(t, filepath.Join(f.ws, "tools", "plain"), "x\n")
	if err := os.MkdirAll(filepath.Join(f.ws, "tools", "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	outsideBin := filepath.Join(t.TempDir(), "elsewhere")
	writeExec(t, outsideBin)
	// Links: one outside the workspace that leads in, one inside that leads out, and a
	// third spelling of the workspace root (a link to it).
	linkDir := t.TempDir()
	outLinkIn := filepath.Join(linkDir, "to-notify")
	if err := os.Symlink(filepath.Join(f.ws, "tools", "notify"), outLinkIn); err != nil {
		t.Fatal(err)
	}
	inLinkOut := filepath.Join(f.ws, "tools", "to-elsewhere")
	if err := os.Symlink(outsideBin, inLinkOut); err != nil {
		t.Fatal(err)
	}
	wsSpelling := filepath.Join(linkDir, "ws-spelling")
	if err := os.Symlink(f.ws, wsSpelling); err != nil {
		t.Fatal(err)
	}
	// A file with the same relative name in the folder doctor runs in: it must not be
	// the one that is checked.
	writeExec(t, filepath.Join(cwd, "tools", "cwdonly"))

	// In want, <ws> stands for the workspace root doctor detected.
	cases := []struct {
		name    string
		global  bool
		word    string
		status  Status
		want    string
		notWant string
	}{
		{"relative path found against the workspace", false, "./tools/notify", StatusWarn, "found at <ws>/tools/notify", ""},
		{"relative path note", false, "tools/notify", StatusWarn, "trust does not cover that file", ""},
		{"global hook in the workspace has no note", true, "./tools/notify", StatusOK, "found at <ws>/tools/notify", "does not cover"},
		{"relative path in the working folder only", true, "./tools/cwdonly", StatusWarn, "not found at <ws>/tools/cwdonly", ""},
		{"no execute bit", true, "./tools/plain", StatusWarn, "is not executable", ""},
		{"a folder", true, "./tools/dir", StatusWarn, "is a folder", ""},
		{"absolute path outside the workspace", false, outsideBin, StatusOK, "found at " + outsideBin, "does not cover"},
		{"outside path that is a link into the workspace", false, outLinkIn, StatusWarn, "trust does not cover that file", ""},
		{"link in the workspace that leads out", false, inLinkOut, StatusWarn, "trust does not cover that file", ""},
		{"a link to the workspace root as the spelling", false, filepath.Join(wsSpelling, "tools", "notify"), StatusWarn, "trust does not cover that file", ""},
		{"control: outside path, no link, has no note", false, outsideBin, StatusOK, "found at " + outsideBin, "does not cover"},
		{"absolute path missing", true, filepath.Join(f.ws, "nope"), StatusWarn, "not found at ", ""},
		{"bare name is not a path", true, "notify", StatusOK, "found at /fake/bin/notify", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			block := hookBlock("h", "patch_applied", tc.word, "")
			projectCfg := filepath.Join(f.ws, trustCfg)
			if tc.global {
				f.setGlobal(t, block)
				_ = os.Remove(projectCfg)
			} else {
				f.setGlobal(t, "")
				writeFile(t, projectCfg, block)
				f.trust(t)
			}
			out := f.hookRun(t, lookWithout(), outside)
			lines := hookLines(out)
			if len(lines) != 1 {
				t.Fatalf("hook lines = %+v", lines)
			}
			want := strings.ReplaceAll(tc.want, "<ws>", out.Workspace.Root)
			if lines[0].Status != tc.status || !strings.Contains(lines[0].Detail, want) {
				t.Errorf("line = %+v, want status %v holding %q", lines[0], tc.status, want)
			}
			if tc.notWant != "" && strings.Contains(lines[0].Detail, tc.notWant) {
				t.Errorf("line = %+v holds %q", lines[0], tc.notWant)
			}
		})
	}
}

// TestHookNotCheckedRun0IsNeverMissing: when doctor cannot tell whether run[0] is
// there (a stat that fails for a reason other than "not found", or a lookup that
// fails for a reason other than "not found"), a taken block hook on session_start is
// a warn with its own wording: not a fail, and never "the start would stop".
func TestHookNotCheckedRun0IsNeverMissing(t *testing.T) {
	f := newTrustFix(t, nil)
	plain := filepath.Join(f.ws, "plain")
	writeFile(t, plain, "x\n")
	cases := []struct {
		name string
		word string
		look func(string) (string, error)
		want string
	}{
		// A path below a regular file fails with "not a directory", not "not found".
		{"stat fails", filepath.Join(plain, "sub"), lookWithout(), "cannot be checked at"},
		{"lookup fails", "some-bin", func(string) (string, error) { return "", errors.New("lookup broke") }, "cannot be looked up on PATH"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f.setGlobal(t, hookBlock("gate", "session_start", tc.word, "block"))
			out := f.hookRun(t, tc.look, outside)
			lines := hookLines(out)
			if len(lines) != 1 || lines[0].Status != StatusWarn || !strings.Contains(lines[0].Detail, tc.want) ||
				!strings.Contains(lines[0].Detail, "could not be checked") || strings.Contains(lines[0].Detail, "would stop") {
				t.Fatalf("hook lines = %+v", lines)
			}
			if Failed(out.Results) {
				t.Errorf("a not-checked run[0] must not fail doctor: %+v", out.Results)
			}
		})
	}
}

// TestHookRefusedProjectList: a project [[hooks]] list Load refused whole is one
// warn line naming the file and the problem, and the summary says so; no hook of it
// is listed as running.
func TestHookRefusedProjectList(t *testing.T) {
	f := newTrustFix(t, map[string]string{trustCfg: "[[hooks]]\nevent = \"nope\"\nrun = [\"x\"]\n"})
	out := f.hookRun(t, lookWithout(), outside)
	lines := hookLines(out)
	if len(lines) != 1 || lines[0].Status != StatusWarn ||
		!strings.Contains(lines[0].Detail, ".kirsch/config.toml") || !strings.Contains(lines[0].Detail, "refused whole") {
		t.Fatalf("hook lines = %+v", lines)
	}
	if s := find(out.Results, "hooks"); len(s) != 1 || !strings.Contains(s[0].Detail, "refused whole") || !strings.Contains(s[0].Detail, "0 hooks") {
		t.Errorf("summary = %+v", s)
	}
	if Failed(out.Results) {
		t.Errorf("a refused list must not fail doctor: %+v", out.Results)
	}
}

// TestHookLineIsSanitised: a name, an argv word or a path with a control
// character (an escape, a line break) cannot rewrite the report: it is quoted, and
// the report keeps one line per result.
func TestHookLineIsSanitised(t *testing.T) {
	f := newTrustFix(t, nil)
	f.setGlobal(t, "[[hooks]]\nevent = \"patch_applied\"\nrun = [\"bad\\u001b[31m\\nword\"]\n")
	out := f.hookRun(t, lookWithout(), outside)
	var buf bytes.Buffer
	if err := Report(&buf, "test", out.Results); err != nil {
		t.Fatal(err)
	}
	report := buf.String()
	if strings.ContainsRune(report, 0x1b) {
		t.Errorf("the report holds a raw escape:\n%q", report)
	}
	if !strings.Contains(report, `run[0] "bad\x1b[31m\nword"`) {
		t.Errorf("run[0] not quoted:\n%s", report)
	}
	for _, line := range strings.Split(strings.TrimSuffix(report, "\n"), "\n")[1:] {
		if !strings.HasPrefix(line, "doctor: ") && !lineGrammar.MatchString(line) {
			t.Errorf("line %q breaks the report grammar", line)
		}
	}
}

// TestInsideWorkspace: the containment test is on path segments: a sibling folder
// that shares the workspace's name as a prefix is outside, a ".." escape is outside,
// the root and a file below it are inside, and no workspace is never inside.
func TestInsideWorkspace(t *testing.T) {
	ws := &workspace.Workspace{Root: "/w/ws", CanonicalRoot: "/real/ws"}
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/w/ws/tools/x", true},
		{"/real/ws/tools/x", true},
		{"/w/ws", true},
		{"/w/ws2/tools/x", false},
		{"/w/ws/../other/x", false},
		{"/w/ws/..x/y", true}, // a folder named "..x" is below the root
		{"/usr/bin/x", false},
		{"tools/x", false}, // not absolute
	} {
		if got := insideWorkspace(tc.path, ws); got != tc.want {
			t.Errorf("insideWorkspace(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
	if insideWorkspace("/w/ws/x", nil) {
		t.Error("insideWorkspace with no workspace = true")
	}
}

// TestHooksGoStartsNoProcess: hooks.go, which holds the hook listing, calls nothing
// that starts a process. It scans the parsed source, so comments that name those
// calls do not count, and a control source with a call proves the scan sees one.
func TestHooksGoStartsNoProcess(t *testing.T) {
	src, err := os.ReadFile("hooks.go")
	if err != nil {
		t.Fatal(err)
	}
	if got := processCalls(t, string(src)); len(got) != 0 {
		t.Errorf("hooks.go starts a process: %v", got)
	}
	control := "package x\nimport (\"os\"\n\"os/exec\")\nfunc f() { exec.Command(\"a\"); os.StartProcess(\"a\", nil, nil) }\n"
	if got := processCalls(t, control); len(got) != 2 {
		t.Errorf("control: scan found %v, want exec.Command and os.StartProcess", got)
	}
}

// processCalls returns the selector names in src (pkg.Name) that start a process.
func processCalls(t *testing.T, src string) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	banned := map[string]bool{
		"exec.Command": true, "exec.CommandContext": true, "os.StartProcess": true,
		"syscall.Exec": true, "syscall.ForkExec": true, "syscall.StartProcess": true,
	}
	var found []string
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && banned[id.Name+"."+sel.Sel.Name] {
				found = append(found, id.Name+"."+sel.Sel.Name)
			}
		}
		return true
	})
	return found
}

// TestHookLookPathIsTheInjectedOne: a bare run[0] is resolved through
// Options.LookPath, never a LookPath of the real PATH.
func TestHookLookPathIsTheInjectedOne(t *testing.T) {
	f := newTrustFix(t, nil)
	f.setGlobal(t, hookBlock("h", "patch_applied", "only-in-the-fake", ""))
	var asked []string
	out := f.hookRun(t, func(file string) (string, error) {
		asked = append(asked, file)
		if file == "only-in-the-fake" {
			return "/fake/found", nil
		}
		return "", exec.ErrNotFound
	}, outside)
	lines := hookLines(out)
	if len(lines) != 1 || lines[0].Status != StatusOK || !strings.Contains(lines[0].Detail, "found at /fake/found") {
		t.Errorf("hook lines = %+v (asked %v)", lines, asked)
	}
}
