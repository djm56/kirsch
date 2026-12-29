package app

// Shared fixtures for the m8-d6 checkpoint and undo tests (step 3b).
//
// Every test that runs git does it in a repository made by newTempRepo, and every
// git command of a test, the checkpointer's own calls included, goes through
// guardGitDir, which refuses any directory that is not under os.TempDir() or that
// is inside the module root: a test can never run `git stash create` or any other
// ref-writing command in the kirsch checkout or one of its worktrees. The
// checkpointer's calls are guarded by default, package-wide, because TestMain sets
// defaultGitRunner to guardedRunner.
//
// What the guard does not cover: git run by code other than the checkpointer
// (the workspace's footer reads, tool.RunGit in the diff capture, and the tests'
// own tool.RunGit calls on a temporary repository).

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// moduleRoot returns the folder holding go.mod above this source file.
func moduleRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("cannot find the source file of the test helpers")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			panic("no go.mod above " + file)
		}
		dir = parent
	}
}

// within reports whether p is root or inside it.
func within(p, root string) bool {
	return p == root || strings.HasPrefix(p, root+string(os.PathSeparator))
}

// guardGitDir returns an error for any directory a test may not run git in: one
// outside os.TempDir(), or inside the module root.
func guardGitDir(dir string) error {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("cannot resolve %s: %w", dir, err)
	}
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return err
	}
	mod, err := filepath.EvalSymlinks(moduleRoot())
	if err != nil {
		return err
	}
	if !within(resolved, tmp) {
		return fmt.Errorf("%s is not under the temp folder %s", resolved, tmp)
	}
	if within(resolved, mod) {
		return fmt.Errorf("%s is inside the module root %s", resolved, mod)
	}
	return nil
}

// TestMain makes guardedRunner the default git runner of every checkpointer in
// this package's tests, so a test that takes a real checkpoint without setting
// the seam, the older app tests that open a session first included, still cannot
// run git outside a temporary folder. It does not make git's configuration
// hermetic package-wide: a test of the diff capture depends on a HOME of its own
// (TestCaptureGitIsolationIgnoresUserConfig), and a repository from newGitRepo
// still sees the machine's git config. Only newTempRepo does that, per test.
func TestMain(m *testing.M) {
	defaultGitRunner = guardedRunner
	os.Exit(m.Run())
}

// guardedRunner is the checkpointer's git runner in every test: it refuses, with
// a panic, to run git anywhere guardGitDir refuses, then runs the real thing.
func guardedRunner(ctx context.Context, dir string, opts tool.GitOptions, args ...string) (string, error) {
	if err := guardGitDir(dir); err != nil {
		panic("a test tried to run git outside a temporary repository: " + err.Error())
	}
	return tool.RunGitWith(ctx, dir, opts, args...)
}

// needGit skips the test when git is not installed.
func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
}

// realPath resolves symlinks, so a temp folder under /var on macOS is the path
// the workspace will report.
func realPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// newTempRepo makes an empty git repository under t.TempDir() with a git
// environment that cannot see the machine's own: GIT_CONFIG_GLOBAL and
// GIT_CONFIG_SYSTEM at the null device and HOME at another temporary folder. The
// environment variables stay set for the test, so the checkpointer's own git
// calls see the same hermetic config. The test is skipped without git.
func newTempRepo(t *testing.T) string {
	t.Helper()
	needGit(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HOME", t.TempDir())
	repo := realPath(t, t.TempDir())
	repoGit(t, repo, "init", "-q", "-b", "main")
	return repo
}

// repoGit runs git in dir (which guardGitDir must accept) with an identity
// given through -c, and returns its output. It fails the test on an error.
func repoGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := repoGitErr(dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// repoGitErr is repoGit returning the error instead of failing the test.
func repoGitErr(dir string, args ...string) (string, error) {
	if err := guardGitDir(dir); err != nil {
		panic("a test tried to run git outside a temporary repository: " + err.Error())
	}
	full := append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...) // #nosec G204 -- a test, literal binary
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// TestHelperRefusesNonTempDirectory: the guard refuses the module root, a folder
// inside it, and a folder outside the temp folder, and accepts a temp folder.
func TestHelperRefusesNonTempDirectory(t *testing.T) {
	mod := moduleRoot()
	for _, dir := range []string{mod, filepath.Join(mod, "internal", "app")} {
		if err := guardGitDir(dir); err == nil {
			t.Errorf("guardGitDir(%s) accepted a folder of the module", dir)
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if resolved, err := filepath.EvalSymlinks(home); err == nil && !within(resolved, realPath(t, os.TempDir())) {
			if err := guardGitDir(home); err == nil {
				t.Errorf("guardGitDir(%s) accepted a folder outside the temp folder", home)
			}
		}
	}
	if err := guardGitDir(t.TempDir()); err != nil {
		t.Errorf("guardGitDir refused a temp folder: %v", err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("repoGitErr ran in the module root")
			}
		}()
		_, _ = repoGitErr(mod, "status")
	}()
}

// TestNewCheckpointerRefusesGitOutsideTemp: entry point New. A checkpointer built
// by New in a test, with no seam set, runs git through the package default, which
// refuses the module root, a folder inside it and a folder outside the temp
// folder. This is what keeps the older app tests that open a session, and so take
// real checkpoints, away from a real checkout.
func TestNewCheckpointerRefusesGitOutsideTemp(t *testing.T) {
	mod := moduleRoot()
	dirs := []string{mod, filepath.Join(mod, "internal", "app")}
	if home, err := os.UserHomeDir(); err == nil {
		if resolved, err := filepath.EvalSymlinks(home); err == nil && !within(resolved, realPath(t, os.TempDir())) {
			dirs = append(dirs, home)
		}
	}
	for _, dir := range dirs {
		a := New(&workspace.Workspace{Root: dir}, config.Defaults(), telemetry.Disabled())
		t.Cleanup(a.Close)
		if a.checkpoints.gitRunner != nil {
			t.Fatal("New set a git seam, so this test would not show the package default")
		}
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("a checkpointer built by New ran git in %s", dir)
				}
			}()
			// A read-only call, in case the guard is ever missing.
			_, _ = a.checkpoints.git(context.Background(), tool.GitOptions{}, gitArgs("status")...)
		}()
	}
}

// ── the environment of a checkpoint test ───────────────────────────────────

// cpEnv is an App over a workspace folder (a temporary git repository or a plain
// folder) with an open session, a workspace lock marked held, every approval
// answered "once" and every notice recorded.
type cpEnv struct {
	t       *testing.T
	a       *App
	repo    string
	storage string
	cfg     config.Config

	mu      sync.Mutex
	notices []string
}

// newCPEnv makes the workspace folder with files (name to content, mode 0644),
// and, when useGit, commits them. It then builds the App.
func newCPEnv(t *testing.T, useGit bool, files map[string]string) *cpEnv {
	t.Helper()
	var repo string
	if useGit {
		repo = newTempRepo(t)
	} else {
		repo = realPath(t, t.TempDir())
	}
	for name, content := range files {
		writeTestFile(t, repo, name, content, 0o644)
	}
	if useGit && len(files) > 0 {
		repoGit(t, repo, "add", "-A")
		repoGit(t, repo, "commit", "-q", "-m", "init")
	}
	e := &cpEnv{t: t, repo: repo, storage: filepath.Join(t.TempDir(), "sessions")}
	e.cfg = config.Defaults()
	e.cfg.Session.StorageDir = e.storage
	e.a = e.newApp()
	if err := e.a.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}
	return e
}

// newApp builds an App over the env's folder and storage. It is also how a test
// stands for a second Kirsch process opening the same session file.
func (e *cpEnv) newApp() *App {
	e.t.Helper()
	ws, err := workspace.Detect(e.repo)
	if err != nil {
		e.t.Fatalf("workspace.Detect: %v", err)
	}
	a := New(ws, e.cfg, telemetry.Disabled())
	e.t.Cleanup(a.Close)
	a.lockHeld.Store(true)
	a.sendFn = func(msg any) {
		switch m := msg.(type) {
		case tui.ApprovalRequestedMsg:
			a.Resolve(m.ID, ApprovalOutcomeOnce)
		case tui.NoticeMsg:
			e.mu.Lock()
			e.notices = append(e.notices, m.Text)
			e.mu.Unlock()
		}
	}
	return a
}

// writeTestFile writes name under dir with the given mode, making folders.
func writeTestFile(t *testing.T, dir, name, content string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

// waitNotice waits up to two seconds for a notice containing substr and returns
// it. The outbox has no flush, so it polls. It fails the test when none arrives.
func (e *cpEnv) waitNotice(substr string) string {
	e.t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		e.mu.Lock()
		for _, n := range e.notices {
			if strings.Contains(n, substr) {
				e.mu.Unlock()
				return n
			}
		}
		e.mu.Unlock()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.t.Fatalf("no notice containing %q arrived; got %q", substr, e.notices)
	return ""
}

// noNotice waits a short while and fails the test if a notice containing substr
// arrives.
func (e *cpEnv) noNotice(substr string) {
	e.t.Helper()
	time.Sleep(100 * time.Millisecond)
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, n := range e.notices {
		if strings.Contains(n, substr) {
			e.t.Fatalf("unexpected notice %q", n)
		}
	}
}

// changesFor returns a modify change for each named file under root, with the
// absolute path as apply_patch hands them to the checkpointer.
func changesFor(root string, names ...string) []patch.FileChange {
	var out []patch.FileChange
	for _, n := range names {
		out = append(out, patch.FileChange{Op: patch.OpModify, Path: filepath.Join(root, filepath.FromSlash(n))})
	}
	return out
}

// path returns the absolute path of name in the workspace.
func (e *cpEnv) path(name string) string { return filepath.Join(e.repo, filepath.FromSlash(name)) }

// read returns the content of name, or "<missing>".
func (e *cpEnv) read(name string) string {
	e.t.Helper()
	b, err := os.ReadFile(e.path(name))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

// exists reports whether anything is at name.
func (e *cpEnv) exists(name string) bool {
	_, err := os.Lstat(e.path(name))
	return err == nil
}

// write replaces the content of name, keeping its mode when it exists.
func (e *cpEnv) write(name, content string) {
	e.t.Helper()
	mode := os.FileMode(0o644)
	if info, err := os.Stat(e.path(name)); err == nil {
		mode = info.Mode().Perm()
	}
	writeTestFile(e.t, e.repo, name, content, mode)
}

// apply runs one apply_patch call through the app's tool executor, the entry
// point the agent loop uses.
func (e *cpEnv) apply(diff string) agent.ToolResult {
	e.t.Helper()
	return e.applyOn(e.a, diff)
}

// applyOn is apply on a given App.
func (e *cpEnv) applyOn(a *App, diff string) agent.ToolResult {
	e.t.Helper()
	return applyPatchCall(e.t, a, diff)
}

// mustApply applies diff and fails the test unless it succeeds.
func (e *cpEnv) mustApply(diff string) agent.ToolResult {
	e.t.Helper()
	res := e.apply(diff)
	if !res.OK {
		e.t.Fatalf("apply_patch failed: %s", res.Content)
	}
	return res
}

// sessionPath returns the session file of the env's App.
func (e *cpEnv) sessionPath() string {
	e.t.Helper()
	sess, ok := e.a.checkpointSession()
	if !ok {
		e.t.Fatal("no session is open")
	}
	return sess.path
}

// checkpointsRootDir returns the <id>.checkpoints folder of the session.
func (e *cpEnv) checkpointsRootDir() string {
	return strings.TrimSuffix(e.sessionPath(), ".jsonl") + ".checkpoints"
}

// flush writes the store's buffered events to the file.
func (e *cpEnv) flush() {
	e.t.Helper()
	sess, ok := e.a.checkpointSession()
	if !ok {
		e.t.Fatal("no session is open")
	}
	if err := sess.store.Flush(); err != nil {
		e.t.Fatalf("Flush: %v", err)
	}
}

// cps flushes and loads the checkpoints of the session file.
func (e *cpEnv) cps() []session.Checkpoint {
	e.t.Helper()
	e.flush()
	cps, err := session.LoadCheckpoints(e.sessionPath())
	if err != nil {
		e.t.Fatalf("LoadCheckpoints: %v", err)
	}
	return cps
}

// sessionBytes returns the session file as written so far.
func (e *cpEnv) sessionBytes() []byte {
	e.t.Helper()
	e.flush()
	b, err := os.ReadFile(e.sessionPath())
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

// sessionLines returns the lines of the session file.
func (e *cpEnv) sessionLines() []string {
	e.t.Helper()
	return strings.Split(strings.TrimRight(string(e.sessionBytes()), "\n"), "\n")
}

// tmpFolders lists the tmp-* folders in the session's checkpoint folder.
func (e *cpEnv) tmpFolders() []string {
	e.t.Helper()
	entries, err := os.ReadDir(e.checkpointsRootDir())
	if err != nil {
		return nil
	}
	var out []string
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), "tmp-") {
			out = append(out, ent.Name())
		}
	}
	return out
}

// copyFolders lists the numbered copy folders of the session.
func (e *cpEnv) copyFolders() []string {
	e.t.Helper()
	entries, err := os.ReadDir(e.checkpointsRootDir())
	if err != nil {
		return nil
	}
	var out []string
	for _, ent := range entries {
		if ent.IsDir() && allDigits(ent.Name()) {
			out = append(out, ent.Name())
		}
	}
	return out
}

// allDigits reports whether s is non-empty and holds only ASCII digits.
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// begin calls Begin directly on a modify of each named file, as apply_patch would
// after approval. The caller must call Applied or Failed on the result.
func (e *cpEnv) begin(ctx context.Context, names ...string) (*patchCheckpoint, error) {
	e.t.Helper()
	return e.beginOn(e.a, ctx, names...)
}

// beginOn is begin on a given App.
func (e *cpEnv) beginOn(a *App, ctx context.Context, names ...string) (*patchCheckpoint, error) {
	e.t.Helper()
	cp, err := a.checkpoints.Begin(ctx, changesFor(e.repo, names...))
	if err != nil {
		return nil, err
	}
	return cp.(*patchCheckpoint), nil
}

// timeLongAgo is a time older than session.CheckpointTmpSweepAge, for a folder
// the sweep should take.
func timeLongAgo() time.Time { return time.Now().Add(-time.Hour) }

// ── diffs ──────────────────────────────────────────────────────────────────

// bodyLines splits text that ends in a newline into its lines.
func bodyLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// modifyDiff replaces the whole content of name, which held old, with next.
func modifyDiff(name, old, next string) string {
	var b strings.Builder
	oldLines, newLines := bodyLines(old), bodyLines(next)
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n@@ -1,%d +1,%d @@\n", name, name, len(oldLines), len(newLines))
	for _, l := range oldLines {
		b.WriteString("-" + l + "\n")
	}
	for _, l := range newLines {
		b.WriteString("+" + l + "\n")
	}
	return b.String()
}

// createDiff creates name with content.
func createDiff(name, content string) string {
	var b strings.Builder
	lines := bodyLines(content)
	fmt.Fprintf(&b, "--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", name, len(lines))
	for _, l := range lines {
		b.WriteString("+" + l + "\n")
	}
	return b.String()
}

// deleteDiff deletes name, which held content.
func deleteDiff(name, content string) string {
	var b strings.Builder
	lines := bodyLines(content)
	fmt.Fprintf(&b, "--- a/%s\n+++ /dev/null\n@@ -1,%d +0,0 @@\n", name, len(lines))
	for _, l := range lines {
		b.WriteString("-" + l + "\n")
	}
	return b.String()
}

// renameDiff renames from to to with no edit.
func renameDiff(from, to string) string {
	return fmt.Sprintf("diff --git a/%s b/%s\nrename from %s\nrename to %s\n", from, to, from, to)
}

// modeDiff changes the mode of name from 100644 to 100755.
func modeDiff(name string) string {
	return fmt.Sprintf("diff --git a/%s b/%s\nold mode 100644\nnew mode 100755\n", name, name)
}
