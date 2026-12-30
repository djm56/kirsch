package app

// Tests for m8-d5 step B: App.SetWorktree and the worktree session line (test
// 17), and checkpoint and /undo in a linked worktree (test 18).

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/workspace"
)

// worktreeRec is the record the tests give SetWorktree.
var worktreeRec = session.WorktreeRecord{
	Name:    "t1",
	Path:    ".kirsch/worktrees/t1",
	Branch:  "kirsch/t1",
	Base:    "0123456789abcdef0123456789abcdef01234567",
	Created: true,
}

// worktreeLines returns the worktree lines of lines.
func worktreeLines(lines []map[string]any) []map[string]any {
	return linesOf(lines, "type", "worktree")
}

// TestAppRecordsWorktreeOnce: entry points App.SetWorktree, ensureStore (through
// StartNewSession), installSession (through NewSession), App.ResumeLastSession and
// App.WorktreeInfo. With SetWorktree, a new session file holds one worktree line
// with created as given; a file made by NewSession holds one with created false,
// every time; a resumed file gets none, and a /new file after a resume gets
// created false. Controls: without SetWorktree no line is
// written anywhere, and a file that holds only the worktree line is abandoned on
// Close, as a file with only a model_changed line is.
func TestAppRecordsWorktreeOnce(t *testing.T) {
	t.Run("a new session and a /new session", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		if err := s.SetWorktree(worktreeRec); err != nil {
			t.Fatal(err)
		}
		if err := s.StartNewSession(); err != nil {
			t.Fatal(err)
		}
		got := worktreeLines(liveLog(t, s.App))
		want := map[string]any{
			"v": float64(1), "type": "worktree", "name": "t1", "path": ".kirsch/worktrees/t1",
			"branch": "kirsch/t1", "base": worktreeRec.Base, "created": true,
		}
		if len(got) != 1 || !equalLine(got[0], want) {
			t.Fatalf("first file: worktree lines = %v, want [%v]", got, want)
		}

		for i := 1; i <= 2; i++ {
			if err := s.NewSession(switchKeys); err != nil {
				t.Fatal(err)
			}
			got = worktreeLines(liveLog(t, s.App))
			if len(got) != 1 || got[0]["created"] != false || got[0]["name"] != "t1" {
				t.Fatalf("/new session %d: worktree lines = %v, want one with created false", i, got)
			}
		}

		// The stream's view keeps the created flag the start was given, and carries
		// a short base and the relative path only.
		info, ok := s.WorktreeInfo()
		if !ok || info.Name != "t1" || !info.Created || info.Base != "0123456789ab" || info.Path != ".kirsch/worktrees/t1" || info.Branch != "kirsch/t1" {
			t.Errorf("WorktreeInfo = %+v, %v", info, ok)
		}
	})

	t.Run("a resumed session gets no line", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		if err := s.SetWorktree(worktreeRec); err != nil {
			t.Fatal(err)
		}
		writeModelLog(t, s.App, [2]string{"dflt", "m"})
		if err := s.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		if got := worktreeLines(liveLog(t, s.App)); len(got) != 0 {
			t.Errorf("a resumed file holds worktree lines %v, want none", got)
		}
		// Control: the log was resumed, not made new, so the app did read a file.
		if len(liveLog(t, s.App)) == 0 {
			t.Error("control: the resumed file is empty")
		}
	})

	t.Run("a /new session after a resume gets created false", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		if err := s.SetWorktree(worktreeRec); err != nil {
			t.Fatal(err)
		}
		writeModelLog(t, s.App, [2]string{"dflt", "m"})
		if err := s.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		// The resume spent the flag: created belongs to the first new file of a
		// start, and the resumed file already holds its own line.
		if err := s.NewSession(switchKeys); err != nil {
			t.Fatal(err)
		}
		got := worktreeLines(liveLog(t, s.App))
		if len(got) != 1 || got[0]["created"] != false || got[0]["name"] != "t1" {
			t.Fatalf("/new after a resume: worktree lines = %v, want one with created false", got)
		}
		// The stream's view still carries the flag the start was given.
		if info, ok := s.WorktreeInfo(); !ok || !info.Created {
			t.Errorf("WorktreeInfo = %+v, %v; want created kept", info, ok)
		}
	})

	t.Run("no SetWorktree writes nothing", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		if err := s.StartNewSession(); err != nil {
			t.Fatal(err)
		}
		if got := worktreeLines(liveLog(t, s.App)); len(got) != 0 {
			t.Errorf("first file holds worktree lines %v, want none", got)
		}
		if err := s.NewSession(switchKeys); err != nil {
			t.Fatal(err)
		}
		if got := worktreeLines(liveLog(t, s.App)); len(got) != 0 {
			t.Errorf("/new file holds worktree lines %v, want none", got)
		}
		if _, ok := s.WorktreeInfo(); ok {
			t.Error("WorktreeInfo reports a worktree that was never set")
		}
	})

	t.Run("the line alone does not keep a session", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		if err := s.SetWorktree(worktreeRec); err != nil {
			t.Fatal(err)
		}
		if err := s.StartNewSession(); err != nil {
			t.Fatal(err)
		}
		liveLog(t, s.App) // flushes the line to disk
		s.storeMu.Lock()
		path := session.SessionPath(s.layout.Root, s.layout.Workspace, s.currentSessionID)
		s.storeMu.Unlock()
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			t.Fatalf("control: the file holds no line before Close: %v", err)
		}
		s.Close()
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a file with only the worktree line survived Close: %v", err)
		}
	})

	t.Run("SetWorktree refuses a late or a bad record", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		base := worktreeRec.Base
		for _, bad := range []session.WorktreeRecord{
			{},
			{Name: "t1", Branch: "kirsch/t1", Base: base, Path: "/srv/repo/.kirsch/worktrees/t1"},
			{Name: "t1", Branch: "kirsch/t1", Base: base, Path: `.kirsch\worktrees\t1`},
			{Name: "t1", Branch: "kirsch/t1", Base: base, Path: ""},
			{Name: "t1", Branch: "kirsch/t1", Base: base, Path: "C:/repo/wt"},
			{Name: "t1", Branch: "kirsch/t1", Base: base, Path: ".kirsch/worktrees/../../x"},
			{Name: "t1", Branch: "kirsch/t1", Base: "abc", Path: ".kirsch/worktrees/t1"},
		} {
			if err := s.SetWorktree(bad); err == nil {
				t.Errorf("SetWorktree accepted %+v", bad)
			}
		}
		if _, ok := s.WorktreeInfo(); ok {
			t.Error("a refused record was stored")
		}
		if err := s.StartNewSession(); err != nil {
			t.Fatal(err)
		}
		if err := s.SetWorktree(worktreeRec); !errors.Is(err, ErrWorktreeLate) {
			t.Errorf("SetWorktree after the store opened = %v, want ErrWorktreeLate", err)
		}
		if got := worktreeLines(liveLog(t, s.App)); len(got) != 0 {
			t.Errorf("a late SetWorktree wrote %v", got)
		}
	})
}

// equalLine reports whether two decoded JSON objects hold the same keys and values.
func equalLine(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// ── test 18: checkpoint and /undo in a linked worktree ─────────────────────

// patchAndUndo applies a modify of a.txt through apply_patch in e's workspace,
// checks the file changed and one checkpoint was written, then runs /undo as the
// UI does and checks the file is back. It is the one scenario run in a linked
// worktree and, as the control, in a main checkout.
func patchAndUndo(t *testing.T, e *cpEnv) {
	t.Helper()
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	if got := e.read("a.txt"); got != "A\n" {
		t.Fatalf("after the patch a.txt = %q, want %q", got, "A\n")
	}
	if cps := e.cps(); len(cps) == 0 {
		t.Fatal("the patch wrote no checkpoint line")
	}
	undoOK(t, e)
	if got := e.read("a.txt"); got != "a\n" {
		t.Errorf("after /undo a.txt = %q, want %q", got, "a\n")
	}
	if out := repoGit(t, e.repo, "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Errorf("after /undo git status in %s is not clean:\n%s", filepath.Base(e.repo), out)
	}
}

// TestCheckpointAndUndoInLinkedWorktree: entry points apply_patch, the
// checkpointer, App.UndoPlan and App.Undo, with the workspace made by
// workspace.OpenWorktree. A patch in the worktree is checkpointed and /undo puts
// the file back, and the main checkout is untouched: its file, its status and its
// HEAD are what they were, even when the main checkout has an uncommitted edit of
// its own (so the "tree changed outside Kirsch" check is judged on the worktree).
// Control: the same scenario in the main checkout itself.
func TestCheckpointAndUndoInLinkedWorktree(t *testing.T) {
	t.Run("control: the main checkout", func(t *testing.T) {
		e := newCPEnv(t, true, map[string]string{"a.txt": "a\n"})
		patchAndUndo(t, e)
	})

	t.Run("a linked worktree", func(t *testing.T) {
		repo := newTempRepo(t)
		writeTestFile(t, repo, "a.txt", "a\n", 0o644)
		writeTestFile(t, repo, ".gitignore", "/.kirsch/worktrees/\n", 0o644)
		repoGit(t, repo, "add", "-A")
		repoGit(t, repo, "commit", "-q", "-m", "init")
		head := strings.TrimSpace(repoGit(t, repo, "rev-parse", "HEAD"))

		main, err := workspace.Detect(repo)
		if err != nil {
			t.Fatalf("Detect: %v", err)
		}
		res, err := workspace.OpenWorktree(context.Background(), main, "t1", workspace.ModeCreateOrReuse)
		if err != nil {
			t.Fatalf("OpenWorktree: %v", err)
		}
		if res.Path == repo || !strings.HasPrefix(res.Path, repo) {
			t.Fatalf("the worktree %s is not under the main checkout %s", res.Path, repo)
		}
		// The worktree's .git is a file: this is a linked worktree, not a clone.
		if info, err := os.Lstat(filepath.Join(res.Path, ".git")); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("control: %s/.git is not a regular file: %v", res.Path, err)
		}

		e := &cpEnv{t: t, repo: res.Path, storage: filepath.Join(t.TempDir(), "sessions")}
		e.cfg = config.Defaults()
		e.cfg.Session.StorageDir = e.storage
		e.a = e.newApp()
		if err := e.a.SetWorktree(session.WorktreeRecord{
			Name: res.Name, Path: res.RelPath, Branch: res.Branch, Base: res.Base, Created: res.Created,
		}); err != nil {
			t.Fatalf("SetWorktree: %v", err)
		}
		if err := e.a.StartNewSession(); err != nil {
			t.Fatalf("StartNewSession: %v", err)
		}

		e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
		if got := e.read("a.txt"); got != "A\n" {
			t.Fatalf("after the patch the worktree's a.txt = %q", got)
		}
		if got, _ := os.ReadFile(filepath.Join(repo, "a.txt")); string(got) != "a\n" {
			t.Errorf("the patch reached the main checkout: a.txt = %q", got)
		}
		if cps := e.cps(); len(cps) == 0 {
			t.Fatal("the patch in the worktree wrote no checkpoint line")
		}

		// An edit made in the main checkout is not a change "outside Kirsch" for the
		// worktree: /undo still works, and leaves that edit alone.
		writeTestFile(t, repo, "a.txt", "main edit\n", 0o644)
		undoOK(t, e)
		if got := e.read("a.txt"); got != "a\n" {
			t.Errorf("after /undo the worktree's a.txt = %q, want %q", got, "a\n")
		}
		if got, _ := os.ReadFile(filepath.Join(repo, "a.txt")); string(got) != "main edit\n" {
			t.Errorf("/undo in the worktree touched the main checkout: a.txt = %q", got)
		}
		if out := repoGit(t, res.Path, "status", "--porcelain"); strings.TrimSpace(out) != "" {
			t.Errorf("the worktree is not clean after /undo:\n%s", out)
		}
		if got := strings.TrimSpace(repoGit(t, repo, "rev-parse", "HEAD")); got != head {
			t.Errorf("the main checkout's HEAD moved: %s, want %s", got, head)
		}
		if got := strings.TrimSpace(repoGit(t, res.Path, "rev-parse", "HEAD")); got != head {
			t.Errorf("the worktree's HEAD moved: %s, want %s", got, head)
		}
		// Only the edit the test made itself shows in the main checkout.
		if out := strings.TrimSpace(repoGit(t, repo, "status", "--porcelain")); out != "M a.txt" {
			t.Errorf("main checkout status = %q, want only the test's own edit", out)
		}
	})
}
