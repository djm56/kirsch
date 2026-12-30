package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/projectfiles"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// Tests of --worktree in cmd/kirsch (m8-d5 step C, design note section 9, tests 19
// to 25): the flag, the root switch in both frontends, the approval-file pre-check,
// the notices and the stream. The git side has its own tests in internal/workspace;
// these run it through the real frontends.

// newWorktreeE2E is a shadow-style end-to-end environment (a committed repository, an
// isolated home and config, a scripted model) made ready for --worktree: git reads
// no global or system config, so a developer's own filters or hooks cannot refuse a
// create, and the worktree folder is ignored by the repository, as the design
// requires (3.1, rule 6).
func newWorktreeE2E(t *testing.T, script ...modelTurn) *shadowE2E {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	s := newShadowE2E(t, "repo", "", script...)
	writeIn(t, s.repo, ".gitignore", "/.kirsch/worktrees/\n")
	gitIn(t, s.repo, "add", ".gitignore")
	gitIn(t, s.repo, "commit", "-q", "-m", "ignore worktrees")
	return s
}

// worktreePath is where the worktree name of repo lives.
func worktreePath(repo, name string) string {
	return filepath.Join(repo, ".kirsch", "worktrees", name)
}

// pathExists reports whether anything is at p.
func pathExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// kirschBranches returns the branches of repo under kirsch/, one per line.
func kirschBranches(t *testing.T, repo string) string {
	t.Helper()
	return strings.TrimSpace(gitIn(t, repo, "branch", "--list", "--format=%(refname:short)", "kirsch/*"))
}

// registeredWorktrees counts the worktrees git lists for repo, the main one included.
func registeredWorktrees(t *testing.T, repo string) int {
	t.Helper()
	return strings.Count(gitIn(t, repo, "worktree", "list", "--porcelain"), "worktree ")
}

// lastSession returns the id and the file of the last session recorded for the
// workspace at root, read the way the App finds it.
func lastSession(t *testing.T, root string) (id, path string) {
	t.Helper()
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	dataRoot, err := session.StateRoot("")
	if err != nil {
		t.Fatal(err)
	}
	layout, err := session.NewLayout(dataRoot, ws.CanonicalRoot)
	if err != nil {
		t.Fatal(err)
	}
	id, _, ok, err := layout.LastSession()
	if err != nil || !ok {
		t.Fatalf("no session recorded for %s (ok %v, err %v)", root, ok, err)
	}
	return id, session.SessionPath(layout.Root, layout.Workspace, id)
}

// appOn builds an App on ws the way a start does, closed with the test.
func appOn(t *testing.T, ws *workspace.Workspace) (*app.App, []string) {
	t.Helper()
	home, _ := os.UserHomeDir()
	cfg, warnings, err := loadStartConfig(ws, home)
	if err != nil {
		t.Fatal(err)
	}
	a, _, notices := buildApp(ws, &cfg, warnings, telemetry.Disabled())
	t.Cleanup(a.Close)
	return a, notices
}

// ---- Test 19: the flag ----------------------------------------------------------

// TestRunFlagsWorktree (test 19): the forms that parse, the refusals, the help text
// and the control that a command line without the flag leaves runFlags as it was.
func TestRunFlagsWorktree(t *testing.T) {
	parse := func(args ...string) (runFlags, string, error) {
		var out, errb bytes.Buffer
		f, _, err := parseRunFlags(args, &out, &errb)
		return f, errb.String(), err
	}

	accepted := []struct {
		name     string
		args     []string
		wantName string
		wantArgs []string
	}{
		{"name then task", []string{"--worktree", "t1", "fix it"}, "t1", []string{"fix it"}},
		{"equals form", []string{"--worktree=t1", "fix it"}, "t1", []string{"fix it"}},
		{"auto", []string{"--worktree", "auto", "fix it"}, "auto", []string{"fix it"}},
		{"a one-word argument after the name is the task", []string{"--worktree", "t1", "fix"}, "t1", []string{"fix"}},
		{"shadow set to false", []string{"--shadow=false", "--worktree", "t1", "x"}, "t1", []string{"x"}},
		{"after other flags", []string{"--json", "--max-turns", "3", "--worktree", "t1", "x"}, "t1", []string{"x"}},
	}
	for _, tc := range accepted {
		t.Run("accepts "+tc.name, func(t *testing.T) {
			f, _, err := parse(tc.args...)
			if err != nil {
				t.Fatalf("parseRunFlags(%q) = %v", tc.args, err)
			}
			if f.worktree.calls != 1 || f.worktree.name != tc.wantName {
				t.Errorf("worktree = %+v, want name %q given once", f.worktree, tc.wantName)
			}
			if strings.Join(f.args, "|") != strings.Join(tc.wantArgs, "|") {
				t.Errorf("args = %q, want %q", f.args, tc.wantArgs)
			}
		})
	}

	refused := []struct {
		name string
		args []string
		want string
	}{
		{"repeated", []string{"--worktree", "a", "--worktree", "b", "x"}, "given more than once"},
		{"repeated with the same name", []string{"--worktree", "a", "--worktree=a", "x"}, "given more than once"},
		{"empty, equals form", []string{"--worktree=", "x"}, "needs a name"},
		{"empty, separate value", []string{"--worktree", "", "x"}, "needs a name"},
		{"shadow after", []string{"--worktree", "t1", "--shadow", "x"}, shadowWorktreeRefusal},
		{"shadow before", []string{"--shadow", "--worktree", "t1", "x"}, shadowWorktreeRefusal},
		{"shadow set to true", []string{"--shadow=true", "--worktree=auto", "x"}, shadowWorktreeRefusal},
		{"no value at the end", []string{"--worktree"}, "needs an argument"},
	}
	for _, tc := range refused {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			_, _, err := parse(tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("parseRunFlags(%q) error = %v, want one naming %q", tc.args, err, tc.want)
			}
		})
	}

	t.Run("the help text says a one-word task is read as the name", func(t *testing.T) {
		var out, errb bytes.Buffer
		_, done, err := parseRunFlags([]string{"-h"}, &out, &errb)
		if err != nil || !done {
			t.Fatalf("-h: done %v, err %v", done, err)
		}
		for _, want := range []string{
			"--worktree <name>",
			"a one-word task after --worktree is read as the name and creates a branch and a worktree",
		} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("the help text lacks %q:\n%s", want, out.String())
			}
		}
	})

	t.Run("control: no flag leaves runFlags as it was", func(t *testing.T) {
		f, _, err := parse("--json", "do it")
		if err != nil {
			t.Fatal(err)
		}
		if f.worktree != (worktreeFlag{}) {
			t.Errorf("worktree = %+v without the flag, want the zero value", f.worktree)
		}
		if f.worktree.given() {
			t.Error("given() is true without the flag")
		}
		// And a plain shadow flag is still accepted: the refusal needs the pair.
		if _, _, err := parse("--shadow", "do it"); err != nil {
			t.Errorf("--shadow alone is refused: %v", err)
		}
	})
}

// ---- Test 20: a run, end to end -------------------------------------------------

// TestRunWorktreeEndToEnd (test 20): a scripted model patches a.go in a worktree.
// The file changes in the worktree and not in the main checkout, session_started
// carries the worktree object (and no absolute path), the session file holds the
// worktree line, and a second run reuses the worktree. Two names hold their locks
// at once. The control is the same run without the flag.
func TestRunWorktreeEndToEnd(t *testing.T) {
	t.Run("a patch lands in the worktree and the stream says so", func(t *testing.T) {
		s := newWorktreeE2E(t, modelTurn{calls: []modelCall{patchA()}})
		// An uncommitted file in the main checkout: not carried, and said so.
		writeIn(t, s.repo, "scratch.txt", "not committed\n")
		base := strings.TrimSpace(gitIn(t, s.repo, "rev-parse", "HEAD"))

		res := s.run("--approve", s.policyFile(onlyPatchesFile), "--worktree", "t1")
		if res.code != exitDone {
			t.Fatalf("code = %d, want 0\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
		}
		wt := worktreePath(s.repo, "t1")
		if b, _ := os.ReadFile(filepath.Join(wt, "a.go")); string(b) != "package other\n" {
			t.Errorf("a.go in the worktree = %q, want the patch applied", b)
		}
		if b, _ := os.ReadFile(filepath.Join(s.repo, "a.go")); string(b) != "package main\n" {
			t.Errorf("a.go in the main checkout = %q, want it unchanged", b)
		}
		if pathExists(filepath.Join(wt, "scratch.txt")) {
			t.Error("an uncommitted file of the main checkout is in the worktree")
		}

		start := res.lines[0]
		if start.Type != "session_started" {
			t.Fatalf("first line = %+v, want session_started", start)
		}
		w, _ := start.Data["worktree"].(map[string]any)
		want := map[string]any{"name": "t1", "path": ".kirsch/worktrees/t1", "branch": "kirsch/t1", "base": base[:12], "created": true}
		if len(w) != len(want) {
			t.Errorf("session_started worktree = %v, want %v", w, want)
		}
		for k, v := range want {
			if w[k] != v {
				t.Errorf("session_started worktree[%s] = %v, want %v", k, w[k], v)
			}
		}
		for _, root := range []string{s.repo, wt} {
			if canon, err := filepath.EvalSymlinks(root); err == nil && strings.Contains(res.stdout, canon) {
				t.Errorf("the stream holds the absolute path %s", canon)
			}
			if strings.Contains(res.stdout, root) {
				t.Errorf("the stream holds the absolute path %s", root)
			}
		}
		if strings.Contains(res.stderr, "kirsch: worktree ") {
			t.Errorf("--json run wrote the absolute path line to stderr:\n%s", res.stderr)
		}

		var notices []string
		for _, n := range res.ofType("notice") {
			if txt := fmt.Sprint(n.Data["text"]); strings.HasPrefix(txt, "worktree: ") {
				notices = append(notices, txt)
			}
		}
		wantNotices := []string{
			"worktree: created t1 (branch kirsch/t1, base " + base[:12] + ")",
			"worktree: created from " + base[:12] + "; uncommitted changes in the main checkout are not carried",
		}
		if strings.Join(notices, "\n") != strings.Join(wantNotices, "\n") {
			t.Errorf("worktree notices = %q, want %q", notices, wantNotices)
		}

		// The session file made by this start holds the worktree line.
		_, file := lastSession(t, wt)
		rec, ok, err := session.LoadWorktree(file)
		if err != nil || !ok {
			t.Fatalf("LoadWorktree(%s) = ok %v, err %v", file, ok, err)
		}
		wantRec := session.WorktreeRecord{Name: "t1", Path: ".kirsch/worktrees/t1", Branch: "kirsch/t1", Base: base, Created: true}
		if rec != wantRec {
			t.Errorf("session worktree line = %+v, want %+v", rec, wantRec)
		}
		// The main checkout's own session index has nothing: the worktree is its own root.
		ws, err := workspace.Detect(s.repo)
		if err != nil {
			t.Fatal(err)
		}
		dataRoot, _ := session.StateRoot("")
		layout, err := session.NewLayout(dataRoot, ws.CanonicalRoot)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, found, _ := layout.LastSession(); found {
			t.Error("the main checkout has a session after a run in the worktree")
		}

		// A second run reuses the worktree: the notice and the created flag say so.
		s.model.requests.Store(0)
		again := s.run("--worktree", "t1")
		if again.code != exitDone {
			t.Fatalf("second run: code = %d\nstderr:\n%s", again.code, again.stderr)
		}
		w2, _ := again.lines[0].Data["worktree"].(map[string]any)
		if w2["created"] != false || w2["name"] != "t1" {
			t.Errorf("second run's worktree = %v, want t1 with created false", w2)
		}
		var reused bool
		for _, n := range again.ofType("notice") {
			if strings.HasPrefix(fmt.Sprint(n.Data["text"]), "worktree: reused t1 (branch kirsch/t1, head ") {
				reused = true
			}
		}
		if !reused {
			t.Errorf("the second run has no reused notice:\n%s", again.stdout)
		}
	})

	t.Run("plain mode writes the absolute path once, to stderr", func(t *testing.T) {
		s := newWorktreeE2E(t)
		res := s.runPlain("--worktree", "t1")
		if res.code != exitDone {
			t.Fatalf("code = %d\nstderr:\n%s", res.code, res.stderr)
		}
		ws, err := workspace.Detect(worktreePath(s.repo, "t1"))
		if err != nil {
			t.Fatal(err)
		}
		want := "kirsch: worktree " + ws.CanonicalRoot + "\n"
		if n := strings.Count(res.stderr, want); n != 1 {
			t.Errorf("stderr holds the path line %d times, want 1:\n%s", n, res.stderr)
		}
		if strings.Contains(res.stdout, ws.CanonicalRoot) {
			t.Errorf("the report holds the absolute path:\n%s", res.stdout)
		}
	})

	t.Run("two names hold their locks at once", func(t *testing.T) {
		s := newWorktreeE2E(t)
		main, err := workspace.Detect(s.repo)
		if err != nil {
			t.Fatal(err)
		}
		w1, err := startWorktree(main, "t1", workspace.ModeCreateOrReuse)
		if err != nil {
			t.Fatal(err)
		}
		w2, err := startWorktree(main, "t2", workspace.ModeCreateOrReuse)
		if err != nil {
			t.Fatal(err)
		}
		a1, _ := appOn(t, w1.ws)
		a2, _ := appOn(t, w2.ws)
		for i, a := range []*app.App{a1, a2} {
			if err := a.AcquireLock(); err != nil {
				t.Fatalf("app %d: AcquireLock: %v", i+1, err)
			}
			if a.ConcurrentInstance() {
				t.Errorf("app %d on its own worktree reports another instance", i+1)
			}
		}
		// Control: a second App on the same worktree contends, and one on the main
		// checkout does not.
		again, _ := appOn(t, w1.ws)
		if err := again.AcquireLock(); err != nil {
			t.Fatal(err)
		}
		if !again.ConcurrentInstance() {
			t.Error("control: a second App on worktree t1 did not see the first's lock")
		}
		onMain, _ := appOn(t, main)
		if err := onMain.AcquireLock(); err != nil {
			t.Fatal(err)
		}
		if onMain.ConcurrentInstance() {
			t.Error("control: an App on the main checkout contends with a worktree's lock")
		}
	})

	t.Run("a task read as the name is refused before anything is made", func(t *testing.T) {
		s := newWorktreeE2E(t)
		res := s.run("--worktree", "fix the tests")
		if res.code != exitFailure || !strings.HasPrefix(res.stderr, "kirsch run: worktree: ") || !strings.Contains(res.stderr, "--worktree auto") {
			t.Errorf("code %d, stderr %q, want exit 1 and a worktree refusal that shows --worktree auto", res.code, res.stderr)
		}
		if pathExists(filepath.Join(s.repo, ".kirsch")) || kirschBranches(t, s.repo) != "" {
			t.Error("a refused name made a folder or a branch")
		}
		if n := s.model.requests.Load(); n != 0 {
			t.Errorf("the model received %d requests, want none", n)
		}
	})

	t.Run("control: the same run without the flag changes the main checkout", func(t *testing.T) {
		s := newWorktreeE2E(t, modelTurn{calls: []modelCall{patchA()}})
		res := s.run("--approve", s.policyFile(onlyPatchesFile))
		if res.code != exitDone {
			t.Fatalf("code = %d\nstderr:\n%s", res.code, res.stderr)
		}
		if b, _ := os.ReadFile(filepath.Join(s.repo, "a.go")); string(b) != "package other\n" {
			t.Errorf("a.go in the main checkout = %q, want the patch applied", b)
		}
		if _, has := res.lines[0].Data["worktree"]; has || strings.Contains(strings.SplitN(res.stdout, "\n", 2)[0], "worktree") {
			t.Errorf("session_started has a worktree key without the flag: %v", res.lines[0].Data)
		}
		if pathExists(filepath.Join(s.repo, ".kirsch")) {
			t.Error("a run without the flag made .kirsch")
		}
		for _, n := range res.ofType("notice") {
			if strings.HasPrefix(fmt.Sprint(n.Data["text"]), "worktree: ") {
				t.Errorf("a worktree notice without the flag: %v", n.Data)
			}
		}
	})
}

// ---- Test 21: the approval file ------------------------------------------------

// TestRunWorktreeApprovalFileRefusals (test 21): a file the pre-check can see is
// refused before anything is made, however often it is tried; a refusal only the full
// loader can see leaves the worktree, and says so; a good file outside every
// checkout and .kirsch is accepted. The seam is the loader's own open: it records
// whether the worktree existed when the loader ran.
func TestRunWorktreeApprovalFileRefusals(t *testing.T) {
	t.Run("a file under the main checkout's .kirsch is refused before create", func(t *testing.T) {
		s := newWorktreeE2E(t)
		bad := writeIn(t, s.repo, ".kirsch/policy.toml", approveValid)
		for i := 0; i < 3; i++ {
			res := s.run("--worktree", "auto", "--approve", bad)
			if res.code != exitFailure || res.stdout != "" {
				t.Fatalf("attempt %d: code %d, stdout %q, want exit 1 and no event", i+1, res.code, res.stdout)
			}
			if !strings.HasPrefix(res.stderr, "kirsch run: approval file: ") || !strings.Contains(res.stderr, "lies inside") {
				t.Errorf("attempt %d: stderr = %q, want the location refusal", i+1, res.stderr)
			}
			if strings.Contains(res.stderr, "left in place") {
				t.Errorf("attempt %d: the refusal claims a worktree was left: %q", i+1, res.stderr)
			}
		}
		if pathExists(filepath.Join(s.repo, ".kirsch", "worktrees")) {
			t.Error(".kirsch/worktrees exists after the refused runs")
		}
		if b := kirschBranches(t, s.repo); b != "" {
			t.Errorf("branches left behind: %q", b)
		}
		if n := registeredWorktrees(t, s.repo); n != 1 {
			t.Errorf("git lists %d worktrees, want only the main one", n)
		}
		if n := s.model.requests.Load(); n != 0 {
			t.Errorf("the model received %d requests, want none", n)
		}
	})

	t.Run("a refusal only the full loader sees leaves the worktree and says so", func(t *testing.T) {
		s := newWorktreeE2E(t)
		plain := plainFolder(t)
		notTOML := writeIn(t, plain, "syntax.toml", "= = =\n")

		old := openApprovalFile
		t.Cleanup(func() { openApprovalFile = old })
		existedAtOpen := false
		openApprovalFile = func(p string) (*os.File, error) {
			existedAtOpen = pathExists(worktreePath(s.repo, "t1"))
			return old(p)
		}

		res := s.run("--worktree", "t1", "--approve", notTOML)
		if res.code != exitFailure || res.stdout != "" {
			t.Fatalf("code %d, stdout %q, want exit 1 and no event", res.code, res.stdout)
		}
		want := "the worktree .kirsch/worktrees/t1 was created and left in place (remove it with git worktree remove)"
		if !strings.HasPrefix(res.stderr, "kirsch run: approval file: ") || !strings.Contains(res.stderr, want) {
			t.Errorf("stderr = %q, want the loader's reason and %q", res.stderr, want)
		}
		if !existedAtOpen {
			t.Error("the worktree did not exist when the loader opened the file: the loader ran before the create")
		}
		if !pathExists(worktreePath(s.repo, "t1")) || kirschBranches(t, s.repo) != "kirsch/t1" {
			t.Error("the worktree or its branch was removed")
		}
		if n := s.model.requests.Load(); n != 0 {
			t.Errorf("the model received %d requests, want none", n)
		}

		// A missing file is the same: the pre-check passes it (its folder is fine).
		missing := filepath.Join(plain, "missing.toml")
		res = s.run("--worktree", "t2", "--approve", missing)
		if res.code != exitFailure || !strings.Contains(res.stderr, "cannot be read") || !strings.Contains(res.stderr, "worktree .kirsch/worktrees/t2 was created and left in place") {
			t.Errorf("missing file: code %d, stderr %q", res.code, res.stderr)
		}
		if !pathExists(worktreePath(s.repo, "t2")) {
			t.Error("missing file: the worktree was not left in place")
		}

		// An existing worktree is not created, so the pre-check does not run, and the
		// loader's refusal says it already existed.
		bad := writeIn(t, s.repo, ".kirsch/policy.toml", approveValid)
		res = s.run("--worktree", "t1", "--approve", bad)
		if res.code != exitFailure || !strings.Contains(res.stderr, "worktree .kirsch/worktrees/t1 already existed and was left in place") {
			t.Errorf("reused worktree: code %d, stderr %q", res.code, res.stderr)
		}
	})

	t.Run("a file outside every checkout is accepted", func(t *testing.T) {
		s := newWorktreeE2E(t)
		res := s.run("--worktree", "t1", "--approve", s.policyFile(onlyPatchesFile))
		if res.code != exitDone {
			t.Fatalf("code = %d\nstderr:\n%s", res.code, res.stderr)
		}
		if !pathExists(worktreePath(s.repo, "t1")) {
			t.Error("no worktree was made")
		}
		var loaded bool
		for _, n := range res.ofType("notice") {
			if strings.HasPrefix(fmt.Sprint(n.Data["text"]), "approval file loaded") {
				loaded = true
			}
		}
		if !loaded {
			t.Error("the approval file notice is missing: the loader did not run after the create")
		}
	})

	t.Run("control: a file the loader accepts passes the pre-check, one it refuses does not", func(t *testing.T) {
		s := newWorktreeE2E(t)
		main, err := workspace.Detect(s.repo)
		if err != nil {
			t.Fatal(err)
		}
		good := writeIn(t, plainFolder(t), "p.toml", approveValid)
		if err := approvalPreCheck(good, main); err != nil {
			t.Errorf("the pre-check refuses a good file: %v", err)
		}
		if _, err := loadApprovalFile(good, main); err != nil {
			t.Errorf("the loader refuses the same good file: %v", err)
		}
		for _, bad := range []string{
			writeIn(t, s.repo, ".kirsch/policy.toml", approveValid),
			writeIn(t, s.repo, "policy.toml", approveValid),
			writeIn(t, plainFolder(t), ".kirsch/policy.toml", approveValid),
		} {
			if err := approvalPreCheck(bad, main); err == nil {
				t.Errorf("the pre-check accepts %s", bad)
			}
		}
	})
}

// ---- Test 22: the main checkout cannot see worktrees -----------------------------

// TestMainCheckoutDoesNotSeeWorktrees (test 22): in a main-checkout App the tools
// refuse or skip a file under .kirsch/worktrees, though it is on disk. The control
// is the same file at the root.
func TestMainCheckoutDoesNotSeeWorktrees(t *testing.T) {
	s := newWorktreeE2E(t)
	main, err := workspace.Detect(s.repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := startWorktree(main, "t1", workspace.ModeCreateOrReuse); err != nil {
		t.Fatal(err)
	}
	inside := ".kirsch/worktrees/t1/a.go"
	if !pathExists(filepath.Join(s.repo, inside)) {
		t.Fatalf("control: %s does not exist on disk", inside)
	}

	if _, err := main.Resolve(inside); err == nil {
		t.Errorf("Resolve(%q) succeeded", inside)
	}
	if _, err := main.Resolve("a.go"); err != nil {
		t.Errorf("control: Resolve(a.go) = %v", err)
	}

	a, _ := appOn(t, main)
	invoke := func(name, args string) (bool, string) {
		res := a.Registry().Invoke(t.Context(), name, []byte(args))
		return res.OK, res.Content
	}
	if ok, _ := invoke("read_file", `{"path": "`+inside+`"}`); ok {
		t.Errorf("read_file read %s", inside)
	}
	if ok, content := invoke("read_file", `{"path": "a.go"}`); !ok || !strings.Contains(content, "package main") {
		t.Errorf("control: read_file a.go = %v %q", ok, content)
	}
	if ok, content := invoke("list_files", `{"path": "."}`); !ok || !strings.Contains(content, "a.go") || strings.Contains(content, "worktrees") || strings.Contains(content, ".kirsch") {
		t.Errorf("list_files . = %v:\n%s\nwant a.go listed and nothing under .kirsch", ok, content)
	}
	if ok, content := invoke("list_files", `{"path": ".kirsch/worktrees"}`); ok && strings.Contains(content, "t1") {
		t.Errorf("list_files listed the worktree:\n%s", content)
	}
	if ok, content := invoke("search_code", `{"query": "package"}`); !ok || !strings.Contains(content, "a.go") || strings.Contains(content, ".kirsch") {
		t.Errorf("search_code = %v:\n%s\nwant a.go found and nothing under .kirsch", ok, content)
	}
}

// ---- Test 23: trust --------------------------------------------------------------

// TestWorktreeProjectNotTrusted (test 23): the main checkout's project config is
// trusted and allows a command; a worktree of the same commit starts untrusted, with
// the notice and no allow entry applied, and the entry applies once the worktree's
// own root is trusted.
func TestWorktreeProjectNotTrusted(t *testing.T) {
	s := newWorktreeE2E(t)
	writeIn(t, s.repo, ".kirsch/config.toml", projectAllowTrue)
	gitIn(t, s.repo, "add", "-A")
	gitIn(t, s.repo, "commit", "-q", "-m", "project config")

	home, _ := os.UserHomeDir()
	dataRoot, err := session.StateRoot("")
	if err != nil {
		t.Fatal(err)
	}
	trust := func(ws *workspace.Workspace) {
		t.Helper()
		cfg, _, err := loadStartConfig(ws, home)
		if err != nil {
			t.Fatal(err)
		}
		set, _ := projectfiles.Enumerate(ws.Root, cfg.ProjectConfigData)
		if err := session.RecordTrust(dataRoot, ws.CanonicalRoot, set.Manifest()); err != nil {
			t.Fatal(err)
		}
	}

	main, err := workspace.Detect(s.repo)
	if err != nil {
		t.Fatal(err)
	}
	trust(main)
	am, notices := appOn(t, main)
	if len(notices) != 0 {
		t.Fatalf("control: the trusted main checkout has notices %q", notices)
	}
	if asked, res := runCommandAsks(t, am, "true"); asked || !res.OK {
		t.Fatalf("control: the trusted main checkout asked for `true` (asked %v, ok %v)", asked, res.OK)
	}

	wt, err := startWorktree(main, "t1", workspace.ModeCreateOrReuse)
	if err != nil {
		t.Fatal(err)
	}
	aw, notices := appOn(t, wt.ws)
	if len(notices) != 1 || !strings.HasPrefix(notices[0], "project files not trusted") {
		t.Errorf("worktree notices = %q, want the not-trusted notice", notices)
	}
	if asked, _ := runCommandAsks(t, aw, "true"); !asked {
		t.Error("the main checkout's project allow entry applied in the new worktree")
	}

	trust(wt.ws)
	aw2, notices := appOn(t, wt.ws)
	if len(notices) != 0 {
		t.Errorf("after trusting the worktree, notices = %q, want none", notices)
	}
	if asked, res := runCommandAsks(t, aw2, "true"); asked || !res.OK {
		t.Errorf("after trusting the worktree the entry did not apply (asked %v, ok %v)", asked, res.OK)
	}
}

// ---- Test 24: the TUI --------------------------------------------------------------

// TestTUIWorktreeStart (test 24): the flag's refusals through run(); the start
// (create) builds the App on the worktree root and takes that root's lock; and
// `resume --worktree t1` resumes t1's last session and not the main checkout's.
// run() itself starts the program, so the start is driven through the functions it
// calls, in its order: startTUIWorktree, buildApp, SetWorktree, startupPostAttach.
func TestTUIWorktreeStart(t *testing.T) {
	t.Run("the flag is refused where it has no meaning", func(t *testing.T) {
		isolatedEnv(t)
		repo := gitRepoOrSkip(t)
		for _, args := range [][]string{
			{"doctor", "--worktree", "t1"},
			{"models", "--worktree", "t1"},
			{"usage", "--worktree", "t1"},
			{"trust", "--worktree", "t1", "--yes"},
			{"trust", "--worktree=auto", "--workspace", repo},
		} {
			var out, errb bytes.Buffer
			err := run(args, &out, &errb)
			if err == nil || !strings.Contains(err.Error(), "--worktree is only valid with kirsch and kirsch resume") {
				t.Errorf("run(%v) = %v, want the only-valid-with refusal", args, err)
			}
			if out.Len() != 0 {
				t.Errorf("run(%v) wrote to stdout: %q", args, out.String())
			}
		}
		if _, err := os.Stat(filepath.Join(repo, ".kirsch")); err == nil {
			t.Error("a refused flag made .kirsch")
		}
	})

	t.Run("resume with auto is refused, with a name it gets past the flag check", func(t *testing.T) {
		isolatedEnv(t)
		var out, errb bytes.Buffer
		err := run([]string{"resume", "--worktree", "auto"}, &out, &errb)
		if err == nil || !strings.HasPrefix(err.Error(), "worktree: ") || !strings.Contains(err.Error(), "cannot resume") {
			t.Errorf("resume --worktree auto = %v, want the worktree refusal", err)
		}
		// Control: the same command with a name is not refused by the flag layer. A
		// folder that is not a repository stops it later, in the worktree code.
		plain := t.TempDir()
		t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(plain))
		err = run([]string{"resume", "--worktree", "t1", "--workspace", plain}, &out, &errb)
		if err == nil || !strings.HasPrefix(err.Error(), "worktree: ") || strings.Contains(err.Error(), "cannot resume") {
			t.Errorf("resume --worktree t1 outside a repository = %v, want a worktree refusal from the git side", err)
		}
		// The pure rule, both ways.
		one := worktreeFlag{name: "t1", calls: 1}
		for _, sub := range []string{"", "resume"} {
			if err := checkTUIWorktreeFlag(sub, one); err != nil {
				t.Errorf("control: checkTUIWorktreeFlag(%q, t1) = %v", sub, err)
			}
		}
		if err := checkTUIWorktreeFlag("", worktreeFlag{name: "auto", calls: 1}); err != nil {
			t.Errorf("control: a start with auto is refused: %v", err)
		}
		if err := checkTUIWorktreeFlag("", worktreeFlag{}); err != nil {
			t.Errorf("control: no flag is refused: %v", err)
		}
	})

	t.Run("a resume only reuses: a missing name makes nothing", func(t *testing.T) {
		s := newWorktreeE2E(t)
		main, err := workspace.Detect(s.repo)
		if err != nil {
			t.Fatal(err)
		}
		_, err = startTUIWorktree(main, worktreeFlag{name: "nosuch", calls: 1}, "resume")
		if err == nil || !strings.HasPrefix(err.Error(), "worktree: ") || !strings.Contains(err.Error(), "does not exist") {
			t.Errorf("resume of a missing worktree = %v, want it refused as not existing", err)
		}
		if pathExists(filepath.Join(s.repo, ".kirsch")) || kirschBranches(t, s.repo) != "" || registeredWorktrees(t, s.repo) != 1 {
			t.Error("a refused resume made a folder, a branch or a worktree")
		}
		// Control: the same name on a start is created.
		wt, err := startTUIWorktree(main, worktreeFlag{name: "nosuch", calls: 1}, "")
		if err != nil || !wt.res.Created {
			t.Fatalf("control: a start of the same name = %v", err)
		}
		// And no flag is no worktree.
		if none, err := startTUIWorktree(main, worktreeFlag{}, ""); none != nil || err != nil {
			t.Errorf("control: no flag = %v, %v", none, err)
		}
	})

	t.Run("a start builds the App on the worktree and takes its lock; resume finds its session", func(t *testing.T) {
		s := newWorktreeE2E(t)
		// One session in the worktree and one in the main checkout, each with a turn.
		if res := s.run("--worktree", "t1"); res.code != exitDone {
			t.Fatalf("worktree run: code %d\n%s", res.code, res.stderr)
		}
		s.model.requests.Store(0)
		if res := s.run(); res.code != exitDone {
			t.Fatalf("main run: code %d\n%s", res.code, res.stderr)
		}
		wtID, _ := lastSession(t, worktreePath(s.repo, "t1"))
		mainID, _ := lastSession(t, s.repo)
		if wtID == mainID {
			t.Fatalf("control: both roots hold the session %s", wtID)
		}

		oldSession, oldOnboarding := startSessionCheck, onboardingCheck
		startSessionCheck = func(*app.App) {}
		onboardingCheck = func(*app.App) {}
		t.Cleanup(func() { startSessionCheck, onboardingCheck = oldSession, oldOnboarding })
		attached := func() *tea.Program {
			return tea.NewProgram(tui.New(tui.Options{
				Version: "0.1.0-test",
				Caps:    tui.Caps{Colour: false, Unicode: false},
				Session: tui.SessionInfo{Project: "test-project", Branch: "main"},
			}), tea.WithOutput(io.Discard), tea.WithInput(nil))
		}
		sessionOf := func(a *app.App) string {
			return a.StatusInfo(func(string) string { return "" }).SessionID
		}

		main, err := workspace.Detect(s.repo)
		if err != nil {
			t.Fatal(err)
		}

		// resume --worktree t1: reuse only, the worktree's own last session.
		wt, err := startTUIWorktree(main, worktreeFlag{name: "t1", calls: 1}, "resume")
		if err != nil {
			t.Fatal(err)
		}
		a, _ := appOn(t, wt.rootOr(main))
		if err := wt.attach(a); err != nil {
			t.Fatal(err)
		}
		if err := startupPostAttach(a, attached(), "0.1.0-test", chooseSessionInit("resume", false, true)); err != nil {
			t.Fatalf("startupPostAttach: %v", err)
		}
		if got := sessionOf(a); got != wtID {
			t.Errorf("resume --worktree t1 resumed session %s, want t1's %s", got, wtID)
		}
		if got := a.WorkspaceInfo().Branch; got != "kirsch/t1" {
			t.Errorf("the App's branch = %q, want kirsch/t1: it is not on the worktree root", got)
		}
		if a.ConcurrentInstance() {
			t.Error("the first App on the worktree reports another instance")
		}

		// The lock is the worktree's: a second App on the same root contends.
		second, _ := appOn(t, wt.rootOr(main))
		if err := second.AcquireLock(); err != nil {
			t.Fatal(err)
		}
		if !second.ConcurrentInstance() {
			t.Error("a second App on worktree t1 did not see the lock the TUI start took")
		}

		// Control: resume without the flag, on the main checkout, finds the main
		// checkout's session and does not contend with the worktree's lock.
		plain, _ := appOn(t, main)
		if err := startupPostAttach(plain, attached(), "0.1.0-test", chooseSessionInit("resume", false, true)); err != nil {
			t.Fatal(err)
		}
		if plain.ConcurrentInstance() {
			t.Error("control: an App on the main checkout contends with the worktree's lock")
		}
		if got := sessionOf(plain); got != mainID {
			t.Errorf("resume without the flag resumed %s, want the main checkout's %s", got, mainID)
		}

		// A start (the default command) creates t3, records it in its session file, and
		// the first record says created.
		fresh, err := startTUIWorktree(main, worktreeFlag{name: "t3", calls: 1}, "")
		if err != nil || !fresh.res.Created {
			t.Fatalf("start of t3 = %v", err)
		}
		b, _ := appOn(t, fresh.rootOr(main))
		if err := fresh.attach(b); err != nil {
			t.Fatal(err)
		}
		if err := startupPostAttach(b, attached(), "0.1.0-test", chooseSessionInit("", true, false)); err != nil {
			t.Fatal(err)
		}
		// The store writes on its own goroutine, so the line is waited for.
		_, file := lastSession(t, worktreePath(s.repo, "t3"))
		var rec session.WorktreeRecord
		var ok bool
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if rec, ok, err = session.LoadWorktree(file); err == nil && ok {
				break
			}
		}
		if err != nil || !ok || rec.Name != "t3" || !rec.Created {
			t.Errorf("t3's session worktree line = %+v ok %v err %v, want t3 created", rec, ok, err)
		}
	})
}

// ---- Test 25: shadow ---------------------------------------------------------------

// TestShadowWithWorktreeRefused (test 25, from m8-d4's note): --shadow with
// --worktree ends with exit 1 and the design's wording, before any model call, and
// nothing is made: no folder under .kirsch, no branch, no worktree. The control is
// --shadow=false, which is not a shadow run and makes the worktree.
func TestShadowWithWorktreeRefused(t *testing.T) {
	s := newWorktreeE2E(t)
	for _, args := range [][]string{
		{"--shadow", "--worktree", "t1"},
		{"--worktree", "t1", "--shadow"},
		{"--shadow", "--worktree", "auto"},
		{"--shadow", "--worktree", "t1", "--approve", s.policyFile(onlyPatchesFile)},
	} {
		res := s.run(args...)
		if res.code != exitFailure || res.stdout != "" {
			t.Errorf("%v: code %d, stdout %q, want exit 1 and no event", args, res.code, res.stdout)
		}
		if want := "kirsch run: " + shadowWorktreeRefusal + "\n"; !strings.Contains(res.stderr, want) {
			t.Errorf("%v: stderr = %q, want %q", args, res.stderr, want)
		}
	}
	if n := s.model.requests.Load(); n != 0 {
		t.Errorf("the model received %d requests, want none", n)
	}
	if pathExists(filepath.Join(s.repo, ".kirsch")) || kirschBranches(t, s.repo) != "" || registeredWorktrees(t, s.repo) != 1 {
		t.Error("a refused start made a folder, a branch or a worktree")
	}

	res := s.run("--shadow=false", "--worktree", "t1")
	if res.code != exitDone {
		t.Fatalf("control: --shadow=false --worktree t1: code %d\nstderr:\n%s", res.code, res.stderr)
	}
	if !pathExists(worktreePath(s.repo, "t1")) {
		t.Error("control: no worktree was made")
	}
	if got := res.lines[0].Data["shadow"]; got != false {
		t.Errorf("control: session_started shadow = %v, want false", got)
	}
}

// ---- The notices and the stream field ----------------------------------------------

// TestWorktreeNotices pins the notice text (design note 8 and 4) for a created
// worktree, a created one from a dirty main checkout and a reused one, and that a nil
// start (no flag) has none.
func TestWorktreeNotices(t *testing.T) {
	base := strings.Repeat("ab", 20)
	mk := func(created bool, dirty int) *worktreeStart {
		return &worktreeStart{res: &workspace.WorktreeResult{Name: "t1", Branch: "kirsch/t1", Base: base, Created: created, MainDirty: dirty}}
	}
	cases := []struct {
		name string
		s    *worktreeStart
		want []string
	}{
		{"created, clean main", mk(true, 0), []string{"worktree: created t1 (branch kirsch/t1, base abababababab)"}},
		{"created, dirty main", mk(true, 3), []string{
			"worktree: created t1 (branch kirsch/t1, base abababababab)",
			"worktree: created from abababababab; uncommitted changes in the main checkout are not carried",
		}},
		{"created, status unread", mk(true, -1), []string{"worktree: created t1 (branch kirsch/t1, base abababababab)"}},
		{"reused", mk(false, -1), []string{"worktree: reused t1 (branch kirsch/t1, head abababababab)"}},
		{"no worktree", nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.s.notices(); strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("notices = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestDriverSendsTheWorktreeInSessionStarted: the driver builds the worktree object
// for session_started from the App on each send, and leaves the key out when the App
// has none. The App is the spy of the ordering tests.
func TestDriverSendsTheWorktreeInSessionStarted(t *testing.T) {
	with := newSpy(nil)
	with.worktree = &event.WorktreeInfo{Name: "t1", Path: ".kirsch/worktrees/t1", Branch: "kirsch/t1", Base: "abababababab", Created: true}
	first, second := sessionWorktree(with), sessionWorktree(with)
	if first == nil || *first != *with.worktree {
		t.Fatalf("sessionWorktree = %+v, want %+v", first, with.worktree)
	}
	if first == second {
		t.Error("two sends share one pointer: each must get a fresh value")
	}
	if got := sessionWorktree(newSpy(nil)); got != nil {
		t.Errorf("sessionWorktree with no worktree = %+v, want nil", got)
	}
}
