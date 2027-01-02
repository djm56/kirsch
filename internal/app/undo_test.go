package app

// Tests for /undo (m8-d6 step 3b, design note 4, 5, 12): App.UndoPlan and
// App.Undo over real session files, in git trees and in plain folders.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/session"
)

// treeSnapshot lists every entry of the workspace outside .git as
// "mode:content" (or "-> target" for a symlink), keyed by slash path. A folder is
// "dir".
func treeSnapshot(t *testing.T, e *cpEnv) map[string]string {
	t.Helper()
	out := make(map[string]string)
	err := filepath.WalkDir(e.repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(e.repo, p)
		if err != nil || rel == "." {
			return err
		}
		if rel == ".git" {
			return fs.SkipDir
		}
		rel = filepath.ToSlash(rel)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			out[rel] = "-> " + target
		case info.IsDir():
			out[rel] = "dir"
		default:
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[rel] = modeString(info.Mode()) + ":" + string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// sameTree fails the test with the differing paths when two snapshots differ.
func sameTree(t *testing.T, what string, want, got map[string]string) {
	t.Helper()
	var diffs []string
	for k, w := range want {
		if g, ok := got[k]; !ok {
			diffs = append(diffs, "missing "+k)
		} else if g != w {
			diffs = append(diffs, "changed "+k+": want "+w+", got "+g)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			diffs = append(diffs, "extra "+k)
		}
	}
	sort.Strings(diffs)
	if len(diffs) > 0 {
		t.Errorf("%s: the tree differs: %v", what, diffs)
	}
}

// liveSession returns the id of the session a is in now, as UndoPlan would
// report it. A test that calls Undo without a plan uses it to pass the session
// check.
func liveSession(a *App) string {
	ref, _ := a.checkpointSession()
	return ref.id
}

// undoOK runs /undo as the UI does (plan, then Undo of that checkpoint) and fails
// the test unless it restores files.
func undoOK(t *testing.T, e *cpEnv) UndoOutcome {
	t.Helper()
	return undoOKOn(t, e.a)
}

// undoOKOn is undoOK on a given App.
func undoOKOn(t *testing.T, a *App) UndoOutcome {
	t.Helper()
	plan := a.UndoPlan()
	if plan.Refusal != "" {
		t.Fatalf("UndoPlan refused: %s", plan.Refusal)
	}
	out := a.Undo(plan.Seq, plan.Session)
	if out.Refusal != "" {
		t.Fatalf("Undo refused: %s", out.Refusal)
	}
	if out.Note != "" {
		t.Fatalf("Undo carries a note: %s", out.Note)
	}
	return out
}

// undoRefused asserts that /undo refuses with a text holding want, and that the
// text starts "cannot undo:" and says nothing was changed (unless want says the
// undo failed part way). It returns the text.
func undoRefused(t *testing.T, a *App, want string) string {
	t.Helper()
	plan := a.UndoPlan()
	if plan.Refusal == "" {
		out := a.Undo(plan.Seq, plan.Session)
		if out.Refusal == "" {
			t.Fatalf("/undo was not refused (want %q); restored %v", want, out.Files)
		}
		return checkRefusal(t, out.Refusal, want)
	}
	// Undo rebuilds the plan and must refuse too, with the same text.
	out := a.Undo(1, liveSession(a))
	if out.Refusal == "" {
		t.Fatalf("Undo accepted what UndoPlan refused: %s", plan.Refusal)
	}
	return checkRefusal(t, plan.Refusal, want)
}

// checkRefusal checks the shape of a refusal text.
func checkRefusal(t *testing.T, got, want string) string {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("refusal %q does not contain %q", got, want)
	}
	if strings.HasPrefix(got, "cannot undo:") && !strings.HasSuffix(got, "Nothing was changed.") && !strings.Contains(got, "every file is as it was") && !strings.Contains(got, "nothing was changed") {
		t.Errorf("refusal %q does not say nothing was changed", got)
	}
	return got
}

// noUndoLeftovers fails the test if an undo left a temp or backup file.
func noUndoLeftovers(t *testing.T, e *cpEnv) {
	t.Helper()
	for p := range treeSnapshot(t, e) {
		if strings.Contains(filepath.Base(p), ".kirsch-undo") {
			t.Errorf("undo left %s behind", p)
		}
	}
}

// ── what undo restores ─────────────────────────────────────────────────────

// TestUndoRestores: entry point App.Undo after apply_patch, in a git tree and in
// a plain folder. After the undo the tree equals what it was before the patch:
// content and mode, files created are gone, files deleted or moved are back, a
// file a rename replaced has its old content.
func TestUndoRestores(t *testing.T) {
	files := map[string]string{"a.txt": "a\n", "b.txt": "b\n", "c.txt": "c\n", "d.txt": "d\n"}
	cases := []struct {
		name  string
		diff  string
		files []string // what UndoPlan lists
		unix  bool
	}{
		{"modify", modifyDiff("a.txt", "a\n", "A\n"), []string{"a.txt"}, false},
		{"create", createDiff("new.txt", "n\n"), []string{"new.txt"}, false},
		{"delete", deleteDiff("a.txt", "a\n"), []string{"a.txt"}, false},
		{"rename", renameDiff("b.txt", "e.txt"), []string{"e.txt", "b.txt"}, false},
		{"rename over an existing file", renameDiff("c.txt", "d.txt"), []string{"d.txt", "c.txt"}, false},
		{"mode change", modeDiff("a.txt"), []string{"a.txt"}, true},
		{"several files", modifyDiff("a.txt", "a\n", "A\n") + createDiff("n.txt", "n\n") + deleteDiff("c.txt", "c\n"), []string{"a.txt", "n.txt", "c.txt"}, false},
	}
	for _, useGit := range []bool{false, true} {
		kind := map[bool]string{false: "copy", true: "git"}[useGit]
		for _, tc := range cases {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				if tc.unix && runtime.GOOS == "windows" {
					t.Skip("file modes")
				}
				e := newCPEnv(t, useGit, files)
				before := treeSnapshot(t, e)
				e.mustApply(tc.diff)
				if got := treeSnapshot(t, e); len(got) == len(before) {
					same := true
					for k, v := range before {
						same = same && got[k] == v
					}
					if same {
						t.Fatal("the patch changed nothing")
					}
				}
				plan := e.a.UndoPlan()
				if plan.Refusal != "" || plan.Seq != 1 || strings.Join(plan.Files, ",") != strings.Join(tc.files, ",") {
					t.Fatalf("UndoPlan = %+v, want seq 1 and files %v", plan, tc.files)
				}
				out := e.a.Undo(plan.Seq, plan.Session)
				if out.Refusal != "" || out.Note != "" || out.Restored != len(tc.files) {
					t.Fatalf("Undo = %+v, want %d files restored", out, len(tc.files))
				}
				sameTree(t, "after undo", before, treeSnapshot(t, e))
				noUndoLeftovers(t, e)
				if cps := e.cps(); len(cps) != 1 || !cps[0].Undone {
					t.Errorf("checkpoints = %+v, want the undo recorded", cps)
				}
			})
		}
	}
}

// TestUndoRestoresOnlyPatchFiles: entry point App.Undo. A file the patch did not
// touch keeps whatever it holds, even if the user edited it after the patch.
func TestUndoRestoresOnlyPatchFiles(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	e.write("b.txt", "edited by the user\n")
	e.write("later.txt", "new\n")
	undoOK(t, e)
	if e.read("a.txt") != "a\n" || e.read("b.txt") != "edited by the user\n" || e.read("later.txt") != "new\n" {
		t.Errorf("a=%q b=%q later=%q", e.read("a.txt"), e.read("b.txt"), e.read("later.txt"))
	}
}

// TestUndoLeavesGitAsBefore: entry point App.Undo in a repository with a dirty,
// partly staged tree. Apply and undo leave the working tree as it was and HEAD,
// the refs, the stash list, the staged side and every file under .git outside
// objects/ unchanged, the index file included. This is the production path:
// the workspace is a git tree, so the footer refresh after the undo runs, with
// git calls that cannot write the index (Workspace.RefreshMetaReadOnly).
func TestUndoLeavesGitAsBefore(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n", "b.txt": "b\n"})
	e.write("a.txt", "dirty\n")
	e.write("staged.txt", "s\n")
	repoGit(t, e.repo, "add", "staged.txt")
	e.write("untracked.txt", "u\n")

	tree := treeSnapshot(t, e)
	status := repoGit(t, e.repo, "--no-optional-locks", "status", "--porcelain=v2")
	refs := repoGit(t, e.repo, "for-each-ref")
	snap := snapshotGitDir(t, e.repo)

	e.mustApply(modifyDiff("a.txt", "dirty\n", "two\n") + modifyDiff("staged.txt", "s\n", "t\n") + modifyDiff("untracked.txt", "u\n", "v\n"))
	if !e.a.ws.IsGit {
		t.Fatal("the workspace is not a git tree, so the footer refresh would not run")
	}
	undoOK(t, e)

	sameTree(t, "after undo", tree, treeSnapshot(t, e))
	// The .git comparison comes before the test's own git calls below.
	if d := diffGitDir(snap, snapshotGitDir(t, e.repo)); len(d) != 0 {
		t.Errorf(".git changed: %v", d)
	}
	if got := repoGit(t, e.repo, "--no-optional-locks", "status", "--porcelain=v2"); got != status {
		t.Errorf("status changed:\n%s\nwas:\n%s", got, status)
	}
	if got := repoGit(t, e.repo, "for-each-ref"); got != refs {
		t.Errorf("refs changed:\n%s\nwas:\n%s", got, refs)
	}
	if got := repoGit(t, e.repo, "stash", "list"); got != "" {
		t.Errorf("stash list = %q", got)
	}
}

// TestUndoFooterStillRefreshes: entry point App.Undo. The refresh after an undo
// is read-only but still correct: a tree the patch made dirty reads clean once the
// undo has put the files back.
//
// The dirty flag alone cannot prove the undo refreshed it: IsDirty re-reads by
// itself once its cached value is older than the workspace's metaTTL, so on a slow
// run the check would pass with the undo's refresh removed. So the test also puts a
// logging stand-in for git first on PATH and requires that the undo itself ran the
// read-only status (--no-optional-locks, core.fsmonitor=false) that refreshes the
// footer, a fact that does not depend on the clock.
func TestUndoFooterStillRefreshes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the git stand-in is a shell script")
	}
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
	e.a.ws.RefreshMetaReadOnly()
	if e.a.ws.IsDirty() {
		t.Fatal("the fresh repository reads dirty")
	}
	e.mustApply(modifyDiff("a.txt", "one\n", "two\n"))
	e.a.ws.RefreshMetaReadOnly()
	if !e.a.ws.IsDirty() {
		t.Fatal("the patched tree reads clean")
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	bin := t.TempDir()
	logFile := filepath.Join(bin, "git-calls.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + logFile + "'\nexec '" + realGit + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { // #nosec G306 -- a test stand-in that must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	undoOK(t, e)

	calls, err := os.ReadFile(logFile) // #nosec G304 -- the test's own temp file
	if err != nil {
		t.Fatalf("the undo ran no git at all, so its footer refresh did not run: %v", err)
	}
	refreshed := false
	for _, line := range strings.Split(string(calls), "\n") {
		if strings.Contains(line, "--no-optional-locks") && strings.Contains(line, "core.fsmonitor=false") && strings.Contains(line, "status --porcelain") {
			refreshed = true
		}
	}
	if !refreshed {
		t.Errorf("the undo ran no read-only git status; git calls:\n%s", calls)
	}
	if e.a.ws.IsDirty() {
		t.Error("the footer still reads dirty after the undo restored the file")
	}
}

// TestUndoStack: entry point App.Undo. Three patches to one file are undone one
// at a time, newest first, each time to the content before that patch; then there
// is nothing left to undo.
func TestUndoStack(t *testing.T) {
	for _, useGit := range []bool{false, true} {
		t.Run(map[bool]string{false: "copy", true: "git"}[useGit], func(t *testing.T) {
			e := newCPEnv(t, useGit, map[string]string{"a.txt": "0\n"})
			e.mustApply(modifyDiff("a.txt", "0\n", "1\n"))
			e.mustApply(modifyDiff("a.txt", "1\n", "2\n"))
			e.mustApply(modifyDiff("a.txt", "2\n", "3\n"))
			for _, want := range []string{"2\n", "1\n", "0\n"} {
				undoOK(t, e)
				if got := e.read("a.txt"); got != want {
					t.Fatalf("a.txt = %q after an undo, want %q", got, want)
				}
			}
			plan := e.a.UndoPlan()
			if !strings.Contains(plan.Refusal, "every patch of this session has been undone") {
				t.Errorf("UndoPlan after the last undo = %+v", plan)
			}
		})
	}
}

// TestUndoSkipsAbandonedCheckpoint: entry point App.Undo. A later checkpoint
// whose patch failed cleanly (its copies removed, never sealed) and whose files
// are still as before is skipped, and /undo reaches the earlier sealed one.
func TestUndoSkipsAbandonedCheckpoint(t *testing.T) {
	for _, useGit := range []bool{false, true} {
		t.Run(map[bool]string{false: "copy", true: "git"}[useGit], func(t *testing.T) {
			e := newCPEnv(t, useGit, map[string]string{"a.txt": "0\n"})
			e.mustApply(modifyDiff("a.txt", "0\n", "1\n"))
			cp, err := e.begin(context.Background(), "a.txt")
			if err != nil {
				t.Fatal(err)
			}
			cp.Failed(context.Background(), &patch.ApplyError{Kind: "rename_failed"})
			plan := e.a.UndoPlan()
			if plan.Refusal != "" || plan.Seq != 1 {
				t.Fatalf("UndoPlan = %+v, want the sealed checkpoint 1", plan)
			}
			undoOK(t, e)
			if got := e.read("a.txt"); got != "0\n" {
				t.Errorf("a.txt = %q", got)
			}
		})
	}
}

// TestUndoUnsealedLastRefuses: entry point App.Undo. A last checkpoint that was
// never sealed and whose file no longer equals its "before" state (a failed
// rollback that left it half changed) is not skipped and not guessed at: /undo
// refuses and changes nothing, rather than restoring an older patch over it.
func TestUndoUnsealedLastRefuses(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "0\n"})
	e.mustApply(modifyDiff("a.txt", "0\n", "1\n"))
	cp, err := e.begin(context.Background(), "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	e.write("a.txt", "half\n")
	cp.Failed(context.Background(), &patch.ApplyError{Kind: "partial_rollback"})
	before := treeSnapshot(t, e)
	undoRefused(t, e.a, "no completion record")
	sameTree(t, "after the refusal", before, treeSnapshot(t, e))
}

// TestUndoNothingToUndo: entry point App.UndoPlan. A session with no patch says
// so, and Undo says the same.
func TestUndoNothingToUndo(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "0\n"})
	plan := e.a.UndoPlan()
	if !strings.Contains(plan.Refusal, "nothing to undo") || plan.Seq != 0 || len(plan.Files) != 0 {
		t.Errorf("UndoPlan = %+v", plan)
	}
	if out := e.a.Undo(1, liveSession(e.a)); !strings.Contains(out.Refusal, "nothing to undo") {
		t.Errorf("Undo = %+v", out)
	}
}

// TestUndoRemovesCopiesOnSuccess: entry point App.Undo in a plain folder. A
// successful undo removes the checkpoint's copy folder; a refused one keeps it.
func TestUndoRemovesCopiesOnSuccess(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "0\n"})
	e.mustApply(modifyDiff("a.txt", "0\n", "1\n"))
	if len(e.copyFolders()) != 1 {
		t.Fatalf("copy folders %v, want one", e.copyFolders())
	}
	e.write("a.txt", "edited\n")
	undoRefused(t, e.a, "changed after the patch")
	if len(e.copyFolders()) != 1 {
		t.Error("a refused undo removed the copies")
	}
	e.write("a.txt", "1\n")
	undoOK(t, e)
	if got := e.copyFolders(); len(got) != 0 {
		t.Errorf("copy folders %v left after a successful undo", got)
	}
}

// ── the swap ───────────────────────────────────────────────────────────────

// TestUndoSwapFailureRollsBack: entry point App.Undo with swapHook. A swap step
// that fails puts every earlier step back: the files are as the patch left them,
// nothing is left beside them, the undo is not recorded and can be run again.
func TestUndoSwapFailureRollsBack(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n", "b.txt": "b\n", "c.txt": "c\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n") + modifyDiff("b.txt", "b\n", "B\n") + deleteDiff("c.txt", "c\n"))
	after := treeSnapshot(t, e)

	for _, failAt := range []int{0, 1, 2} {
		e.a.checkpoints.swapHook = func(step int, rollback bool) error {
			if !rollback && step == failAt {
				return errors.New("disk on fire")
			}
			return nil
		}
		undoRefused(t, e.a, "every file is as it was")
		sameTree(t, "after a failed swap", after, treeSnapshot(t, e))
		noUndoLeftovers(t, e)
		if cps := e.cps(); cps[0].Undone {
			t.Error("a failed undo was recorded as done")
		}
	}

	e.a.checkpoints.swapHook = nil
	undoOK(t, e)
	if e.read("a.txt") != "a\n" || e.read("b.txt") != "b\n" || e.read("c.txt") != "c\n" {
		t.Error("the undo after a failed one did not restore")
	}
}

// TestUndoRollbackFailureListsFiles: entry point App.Undo with swapHook. When a
// rollback step fails too, the refusal names the files that may be inconsistent,
// and the failed undo is recorded.
func TestUndoRollbackFailureListsFiles(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n") + modifyDiff("b.txt", "b\n", "B\n"))
	e.a.checkpoints.swapHook = func(step int, rollback bool) error {
		if step == 1 && !rollback || step == 0 && rollback {
			return errors.New("disk on fire")
		}
		return nil
	}
	got := e.a.Undo(1, liveSession(e.a)).Refusal
	if !strings.Contains(got, "undo failed part way") || !strings.Contains(got, "a.txt") {
		t.Errorf("refusal %q must say the undo failed part way and name a.txt", got)
	}
}

// TestUndoRefusesEditBetweenCheckAndSwap: entry point App.Undo with swapHook. A
// file the user edits after the plan was checked but before its swap is noticed
// by the backup check, and the undo is rolled back, keeping the user's edit.
func TestUndoRefusesEditBetweenCheckAndSwap(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n") + modifyDiff("b.txt", "b\n", "B\n"))
	e.a.checkpoints.swapHook = func(step int, rollback bool) error {
		if step == 1 && !rollback {
			e.write("b.txt", "edited just now\n")
		}
		return nil
	}
	got := e.a.Undo(1, liveSession(e.a)).Refusal
	if !strings.Contains(got, "changed while it was being restored") || !strings.Contains(got, "every file is as it was") {
		t.Errorf("refusal %q", got)
	}
	if e.read("a.txt") != "A\n" || e.read("b.txt") != "edited just now\n" {
		t.Errorf("a=%q b=%q, want the patched a and the user's b", e.read("a.txt"), e.read("b.txt"))
	}
	noUndoLeftovers(t, e)
}

// TestUndoRecreateDoesNotOverwriteNewFile: entry point App.Undo with swapHook. A
// file the patch deleted is put back only if nothing is at its path: one made
// between the check and the swap is never overwritten.
func TestUndoRecreateDoesNotOverwriteNewFile(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(deleteDiff("a.txt", "a\n"))
	e.a.checkpoints.swapHook = func(step int, rollback bool) error {
		if step == 0 && !rollback {
			e.write("a.txt", "the user's new file\n")
		}
		return nil
	}
	got := e.a.Undo(1, liveSession(e.a)).Refusal
	if !strings.Contains(got, "changed while it was being restored") {
		t.Errorf("refusal %q", got)
	}
	if e.read("a.txt") != "the user's new file\n" {
		t.Errorf("a.txt = %q, the new file was overwritten", e.read("a.txt"))
	}
	noUndoLeftovers(t, e)
}

// TestUndoHoldsCheckpointerLockThroughRecord: entry points App.Undo and
// checkpointer.Begin. A Begin that starts while an undo is swapping waits; it
// gets the slot only after the undo has recorded itself, so the "before" event of
// the new patch is written after the "undo" event in the session file.
func TestUndoHoldsCheckpointerLockThroughRecord(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))

	inSwap := make(chan struct{})
	release := make(chan struct{})
	e.a.checkpoints.swapHook = func(step int, rollback bool) error {
		if step == 0 && !rollback {
			close(inSwap)
			<-release
		}
		return nil
	}
	undone := make(chan UndoOutcome, 1)
	go func() { undone <- e.a.Undo(1, liveSession(e.a)) }()
	<-inSwap

	// Mid-swap: a Begin with a short deadline cannot get the slot.
	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	_, err := e.a.checkpoints.Begin(short, changesFor(e.repo, "a.txt"))
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Begin during an undo = %v, want it to wait out its deadline", err)
	}
	// So does a second undo, which says why.
	if got := e.a.UndoPlan().Refusal; !strings.Contains(got, "another operation is running") {
		t.Errorf("a second UndoPlan = %q", got)
	}

	// A Begin that waits without a deadline proceeds after the undo.
	type begun struct {
		cp  *patchCheckpoint
		err error
	}
	later := make(chan begun, 1)
	go func() {
		cp, err := e.a.checkpoints.Begin(context.Background(), changesFor(e.repo, "a.txt"))
		if err != nil {
			later <- begun{err: err}
			return
		}
		later <- begun{cp: cp.(*patchCheckpoint)}
	}()
	select {
	case <-later:
		t.Fatal("Begin got the slot while the undo was swapping")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if out := <-undone; out.Refusal != "" {
		t.Fatalf("Undo refused: %s", out.Refusal)
	}
	b := <-later
	if b.err != nil {
		t.Fatalf("Begin after the undo: %v", b.err)
	}
	b.cp.Failed(context.Background(), &patch.ApplyError{Kind: "rename_failed"})

	undoLine, beforeLine := -1, -1
	for i, l := range e.sessionLines() {
		switch {
		case strings.Contains(l, `"ok":true`):
			undoLine = i
		case strings.Contains(l, `"phase":"before"`) && strings.Contains(l, `"seq":2`):
			beforeLine = i
		}
	}
	if undoLine < 0 || beforeLine < 0 || beforeLine < undoLine {
		t.Errorf("undo event at line %d, the next before event at %d: want the undo first", undoLine, beforeLine)
	}
}

// ── resume ─────────────────────────────────────────────────────────────────

// resumed closes the env's App and returns a second one that resumed the session,
// as a new Kirsch process would.
func resumed(t *testing.T, e *cpEnv) *App {
	t.Helper()
	e.a.Close()
	a2 := e.newApp()
	if err := a2.ResumeLastSession(); err != nil {
		t.Fatalf("ResumeLastSession: %v", err)
	}
	return a2
}

// TestUndoAfterResume: entry point App.Undo on a resumed session. The checkpoint
// was written by an earlier process; its sources (a git blob, a copy) are found
// from the session file alone.
func TestUndoAfterResume(t *testing.T) {
	for _, useGit := range []bool{false, true} {
		t.Run(map[bool]string{false: "copy", true: "git"}[useGit], func(t *testing.T) {
			e := newCPEnv(t, useGit, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
			before := treeSnapshot(t, e)
			e.mustApply(modifyDiff("a.txt", "a\n", "A\n") + deleteDiff("b.txt", "b\n"))
			a2 := resumed(t, e)
			undoOKOn(t, a2)
			sameTree(t, "after the undo", before, treeSnapshot(t, e))
		})
	}
}

// TestUndoAfterResumeTwoPatches: entry point App.Undo on a resumed session. Two
// patches by the earlier process are undone in turn.
func TestUndoAfterResumeTwoPatches(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "0\n"})
	e.mustApply(modifyDiff("a.txt", "0\n", "1\n"))
	e.mustApply(modifyDiff("a.txt", "1\n", "2\n"))
	a2 := resumed(t, e)
	undoOKOn(t, a2)
	if got := e.read("a.txt"); got != "1\n" {
		t.Fatalf("a.txt = %q, want 1", got)
	}
	undoOKOn(t, a2)
	if got := e.read("a.txt"); got != "0\n" {
		t.Errorf("a.txt = %q, want 0", got)
	}
}

// TestUndoAfterResumeGitObjectPruned: entry point App.Undo on a resumed session.
// When git no longer holds the blob (it was pruned), /undo refuses before it
// changes anything, and says it is git that lacks the version.
func TestUndoAfterResumeGitObjectPruned(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
	e.write("a.txt", "dirty\n") // a blob only the stash commit holds
	cp := gitCheckpointOf(t, e, modifyDiff("a.txt", "dirty\n", "two\n"))
	blob := fileByPath(t, cp, "a.txt").Pre.Blob
	obj := filepath.Join(e.repo, ".git", "objects", blob[:2], blob[2:])
	if err := os.Remove(obj); err != nil {
		t.Skipf("the blob is not a loose object: %v", err)
	}
	a2 := resumed(t, e)
	before := treeSnapshot(t, e)
	undoRefused(t, a2, "git no longer holds the earlier version of a.txt")
	sameTree(t, "after the refusal", before, treeSnapshot(t, e))
}

// TestUndoAfterResumeCopyMissing: entry point App.Undo on a resumed session. A
// copy that is gone makes /undo refuse and change nothing.
func TestUndoAfterResumeCopyMissing(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n") + modifyDiff("b.txt", "b\n", "B\n"))
	if err := os.Remove(filepath.Join(session.CheckpointDir(e.sessionPath(), 1), "1")); err != nil {
		t.Fatal(err)
	}
	a2 := resumed(t, e)
	before := treeSnapshot(t, e)
	undoRefused(t, a2, "the saved copy of b.txt is missing or damaged")
	sameTree(t, "after the refusal", before, treeSnapshot(t, e))
}

// TestUndoAfterResumeCopyCorrupted: entry point App.Undo on a resumed session. A
// copy whose bytes no longer hash to the event's digest is never restored.
func TestUndoAfterResumeCopyCorrupted(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n") + modifyDiff("b.txt", "b\n", "B\n"))
	if err := os.WriteFile(filepath.Join(session.CheckpointDir(e.sessionPath(), 1), "0"), []byte("not a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a2 := resumed(t, e)
	before := treeSnapshot(t, e)
	undoRefused(t, a2, "the saved copy of a.txt is missing or damaged")
	sameTree(t, "after the refusal", before, treeSnapshot(t, e))
}

// TestUndoAfterNewSessionHasNothing: entry point App.UndoPlan after /new. The new
// session has no checkpoint of its own, and the old session's patches are not
// undone from it.
func TestUndoAfterNewSessionHasNothing(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	if err := e.a.NewSession(os.Getenv); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if got := e.a.UndoPlan().Refusal; !strings.Contains(got, "no patch has been applied in this session") {
		t.Errorf("UndoPlan after /new = %q", got)
	}
	if e.read("a.txt") != "A\n" {
		t.Errorf("a.txt = %q", e.read("a.txt"))
	}
}

// TestUndoRefusesWhenSessionChangedAfterPlan: entry points App.UndoPlan, App.NewSession
// and App.Undo (review 4b, W-6). The plan is made in one session, a /new follows,
// and the new session takes a checkpoint with the same number. Undo with the
// number and session the user confirmed refuses, and no file and no session file
// is changed; with the live session's own identity the same call restores.
func TestUndoRefusesWhenSessionChangedAfterPlan(t *testing.T) {
	for _, useGit := range []bool{false, true} {
		t.Run(map[bool]string{false: "copy", true: "git"}[useGit], func(t *testing.T) {
			e := newCPEnv(t, useGit, map[string]string{"a.txt": "a\n"})
			e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
			shown := e.a.UndoPlan()
			if shown.Refusal != "" || shown.Seq != 1 || shown.Session == "" {
				t.Fatalf("UndoPlan = %+v, want seq 1 and a session", shown)
			}
			if err := e.a.NewSession(os.Getenv); err != nil {
				t.Fatalf("NewSession: %v", err)
			}
			// The new session's first checkpoint is also number 1, for another file state.
			e.mustApply(modifyDiff("a.txt", "A\n", "B\n"))
			if got := e.a.UndoPlan(); got.Seq != shown.Seq || got.Session == shown.Session {
				t.Fatalf("the new session plan = %+v, want seq %d in another session than %q", got, shown.Seq, shown.Session)
			}
			tree := treeSnapshot(t, e)
			session2 := string(e.sessionBytes())
			copies := e.copyFolders()

			out := e.a.Undo(shown.Seq, shown.Session)
			if out.Restored != 0 || !strings.Contains(out.Refusal, "the session changed since the list was shown") ||
				!strings.Contains(out.Refusal, "Nothing was changed.") {
				t.Fatalf("Undo of the old session's plan = %+v, want the session refusal", out)
			}
			sameTree(t, "after the refusal", tree, treeSnapshot(t, e))
			noUndoLeftovers(t, e)
			if got := string(e.sessionBytes()); got != session2 {
				t.Errorf("the session file changed:\n%s", got)
			}
			if got := e.copyFolders(); strings.Join(got, ",") != strings.Join(copies, ",") {
				t.Errorf("copy folders %v, were %v", got, copies)
			}
			// An empty session never matches an open one.
			if out := e.a.Undo(shown.Seq, ""); out.Restored != 0 || out.Refusal == "" {
				t.Errorf("Undo with no session = %+v, want a refusal", out)
			}
			if e.read("a.txt") != "B\n" {
				t.Errorf("a.txt = %q, want the new session's B", e.read("a.txt"))
			}
			// The control: the live session's own identity restores.
			if out := e.a.Undo(shown.Seq, liveSession(e.a)); out.Refusal != "" || out.Restored != 1 {
				t.Errorf("control Undo = %+v, want one file restored", out)
			}
			if e.read("a.txt") != "A\n" {
				t.Errorf("a.txt = %q after the control undo, want A", e.read("a.txt"))
			}
		})
	}
}

// ── refusals ───────────────────────────────────────────────────────────────

// TestUndoRefusesEditedFile: entry point App.UndoPlan. A file edited after the
// patch is named in the refusal and nothing is changed, including the files of
// the patch that were not edited.
func TestUndoRefusesEditedFile(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n") + modifyDiff("b.txt", "b\n", "B\n"))
	e.write("b.txt", "mine\n")
	before := treeSnapshot(t, e)
	got := undoRefused(t, e.a, "b.txt changed after the patch")
	if strings.Contains(got, "a.txt") {
		t.Errorf("refusal %q names a file that did not change", got)
	}
	sameTree(t, "after the refusal", before, treeSnapshot(t, e))
}

// TestUndoRefusesEditedFileNamesAtMostThree: entry point App.UndoPlan. A refusal
// names up to three files, then "and N more".
func TestUndoRefusesEditedFileNamesAtMostThree(t *testing.T) {
	names := []string{"f1.txt", "f2.txt", "f3.txt", "f4.txt", "f5.txt"}
	files := map[string]string{}
	var diff string
	for _, n := range names {
		files[n] = "old\n"
		diff += modifyDiff(n, "old\n", "new\n")
	}
	e := newCPEnv(t, false, files)
	e.mustApply(diff)
	for _, n := range names {
		e.write(n, "mine\n")
	}
	got := undoRefused(t, e.a, "f1.txt, f2.txt, f3.txt and 2 more changed after the patch")
	if strings.Contains(got, "f4.txt") {
		t.Errorf("refusal %q names more than three", got)
	}
}

// TestUndoRefusesDeletedFile: entry point App.UndoPlan. A file the patch left
// that the user then deleted is a change.
func TestUndoRefusesDeletedFile(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	if err := os.Remove(e.path("a.txt")); err != nil {
		t.Fatal(err)
	}
	undoRefused(t, e.a, "a.txt changed after the patch")
}

// TestUndoRefusesModeChanged: entry point App.UndoPlan. A mode change after the
// patch is a change, though the content is the same.
func TestUndoRefusesModeChanged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes")
	}
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	if err := os.Chmod(e.path("a.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	undoRefused(t, e.a, "a.txt changed after the patch")
}

// TestUndoRefusesCreatedFileEdited: entry point App.UndoPlan. A file the patch
// created, then edited by the user, is not deleted by an undo.
func TestUndoRefusesCreatedFileEdited(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(createDiff("new.txt", "n\n"))
	e.write("new.txt", "n and more\n")
	undoRefused(t, e.a, "new.txt changed after the patch")
	if e.read("new.txt") != "n and more\n" {
		t.Error("the edited file was removed")
	}
}

// TestUndoRefusesRenamedTargetEdited: entry point App.UndoPlan. After a rename,
// an edit to the new name makes the undo refuse; it never moves the file back
// over the edit.
func TestUndoRefusesRenamedTargetEdited(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(renameDiff("a.txt", "b.txt"))
	e.write("b.txt", "edited\n")
	undoRefused(t, e.a, "b.txt changed after the patch")
	if e.exists("a.txt") || e.read("b.txt") != "edited\n" {
		t.Error("the tree changed")
	}
}

// TestUndoIgnoresTouchOnly: entry point App.Undo. Rewriting a file with the same
// bytes and mode (a new mtime, as a formatter or `touch` would) is not a change:
// the comparison is of content and mode, not of times.
func TestUndoIgnoresTouchOnly(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(e.path("a.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	e.write("a.txt", "A\n")
	undoOK(t, e)
	if e.read("a.txt") != "a\n" {
		t.Errorf("a.txt = %q", e.read("a.txt"))
	}
}

// TestUndoRefusesWhenParentMissing: entry point App.UndoPlan. A file the patch
// deleted is not put back into a folder that is gone.
func TestUndoRefusesWhenParentMissing(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"sub/a.txt": "a\n", "other.txt": "o\n"})
	e.mustApply(deleteDiff("sub/a.txt", "a\n"))
	if err := os.RemoveAll(e.path("sub")); err != nil {
		t.Fatal(err)
	}
	before := treeSnapshot(t, e)
	undoRefused(t, e.a, "sub/a.txt")
	sameTree(t, "after the refusal", before, treeSnapshot(t, e))
}

// TestUndoRefusesWhenAnotherKirschRuns: entry point App.UndoPlan. With another
// Kirsch in the workspace the undo is refused (its edits could be what the plan
// would overwrite).
func TestUndoRefusesWhenAnotherKirschRuns(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	e.a.concurrentInstance = true
	undoRefused(t, e.a, "another Kirsch is running in this workspace")
	if e.read("a.txt") != "A\n" {
		t.Error("the file changed")
	}
}

// TestUndoRefusesWithoutLock: entry point App.UndoPlan. A Kirsch that does not
// hold the workspace lock does not undo.
func TestUndoRefusesWithoutLock(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	e.a.lockHeld.Store(false)
	undoRefused(t, e.a, "does not hold the workspace lock")
	e.a.lockHeld.Store(true)
	undoOK(t, e)
}

// TestUndoRefusesWhileATurnIsLive: entry point App.UndoPlan. During a turn or
// compaction the undo is refused.
func TestUndoRefusesWhileATurnIsLive(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	e.a.mu.Lock()
	e.a.turnsLive++
	e.a.mu.Unlock()
	undoRefused(t, e.a, "a turn or another operation is running")
	e.a.mu.Lock()
	e.a.turnsLive--
	e.a.mu.Unlock()
	undoOK(t, e)
}

// TestUndoRefusesWhileAPatchIsOpen: entry point App.UndoPlan. A checkpoint that is
// open (Begin without Applied or Failed) means a patch is being applied.
func TestUndoRefusesWhileAPatchIsOpen(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	cp, err := e.begin(context.Background(), "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	undoRefused(t, e.a, "a patch is being applied")
	cp.Failed(context.Background(), &patch.ApplyError{Kind: "rename_failed"})
	undoOK(t, e)
}

// TestUndoHeadlessRefused: entry points App.UndoPlan and App.Undo on a headless
// App. Both refuse with ErrHeadlessUndo's text.
func TestUndoHeadlessRefused(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	a := e.newApp()
	if err := a.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	if err := a.SetHeadless(newStubFE()); err != nil {
		t.Fatal(err)
	}
	if got := a.UndoPlan().Refusal; !strings.Contains(got, ErrHeadlessUndo.Error()) {
		t.Errorf("UndoPlan = %q", got)
	}
	if got := a.Undo(1, liveSession(a)).Refusal; !strings.Contains(got, ErrHeadlessUndo.Error()) {
		t.Errorf("Undo = %q", got)
	}
}

// TestUndoRefusesPlantedEvents: entry point App.UndoPlan. A session file edited
// to point a checkpoint at another path (outside the workspace, or at a file the
// patch never touched) is refused, and the file it points at is not changed.
func TestUndoRefusesPlantedEvents(t *testing.T) {
	plant := func(t *testing.T, e *cpEnv, path string) {
		t.Helper()
		raw := string(e.sessionBytes())
		if !strings.Contains(raw, `"path":"a.txt"`) {
			t.Fatal("the session file has no event for a.txt")
		}
		raw = strings.ReplaceAll(raw, `"path":"a.txt"`, `"path":"`+path+`"`)
		if err := os.WriteFile(e.sessionPath(), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"../outside.txt", "victim.txt", "sub/../victim.txt", ".git/config", "/etc/passwd"} {
		t.Run(path, func(t *testing.T) {
			e := newCPEnv(t, true, map[string]string{"a.txt": "a\n", "victim.txt": "v\n"})
			e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
			plant(t, e, path)
			a2 := resumed(t, e)
			before := treeSnapshot(t, e)
			cfg, _ := os.ReadFile(filepath.Join(e.repo, ".git", "config"))
			plan := a2.UndoPlan()
			if plan.Refusal == "" {
				t.Fatalf("a planted path %q was accepted: %+v", path, plan)
			}
			if out := a2.Undo(1, liveSession(a2)); out.Refusal == "" || out.Restored != 0 {
				t.Errorf("Undo = %+v, want a refusal", out)
			}
			sameTree(t, "after the refusal", before, treeSnapshot(t, e))
			if after, _ := os.ReadFile(filepath.Join(e.repo, ".git", "config")); string(after) != string(cfg) {
				t.Error(".git/config changed")
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(e.repo), "outside.txt")); err == nil {
				t.Error("a file outside the workspace was made")
			}
		})
	}
}

// TestUndoRefusesCaseOnlyRename: entry point App.UndoPlan. A patch that renames a
// file only by case is not undone, and nothing changes. (On a case-insensitive
// file system the patch itself may be refused, which skips the test.)
func TestUndoRefusesCaseOnlyRename(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	if res := e.apply(renameDiff("a.txt", "A.txt")); !res.OK {
		t.Skipf("the patch is refused here: %s", res.Content)
	}
	before := treeSnapshot(t, e)
	undoRefused(t, e.a, "cannot undo:")
	sameTree(t, "after the refusal", before, treeSnapshot(t, e))
}

// TestUndoRefusalChangesNothing: entry points App.UndoPlan and App.Undo. Every
// refusal of the plan stage leaves the tree, the session file and the copy folder
// exactly as they were, and leaves no temp or backup file.
func TestUndoRefusalChangesNothing(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n", "b.txt": "b\n", "c.txt": "c\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n") + modifyDiff("b.txt", "b\n", "B\n") + deleteDiff("c.txt", "c\n"))
	e.write("b.txt", "mine\n")
	tree := treeSnapshot(t, e)
	session1 := string(e.sessionBytes())
	copies := e.copyFolders()

	for i := 0; i < 2; i++ {
		undoRefused(t, e.a, "b.txt changed after the patch")
		sameTree(t, "after a refusal", tree, treeSnapshot(t, e))
		noUndoLeftovers(t, e)
		if got := string(e.sessionBytes()); got != session1 {
			t.Errorf("the session file changed:\n%s", got)
		}
		if got := e.copyFolders(); strings.Join(got, ",") != strings.Join(copies, ",") {
			t.Errorf("copy folders %v, were %v", got, copies)
		}
	}
	if out := e.a.Undo(7, liveSession(e.a)); out.Restored != 0 || out.Refusal == "" {
		t.Errorf("Undo of the wrong seq = %+v", out)
	}
}

// TestUndoRefusesWrongSeq: entry point App.Undo. The UI passes the number it was
// shown; if the last patch changed since (a newer one was applied), Undo refuses
// and asks to run /undo again.
func TestUndoRefusesWrongSeq(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "0\n"})
	e.mustApply(modifyDiff("a.txt", "0\n", "1\n"))
	shown := e.a.UndoPlan()
	e.mustApply(modifyDiff("a.txt", "1\n", "2\n"))
	out := e.a.Undo(shown.Seq, shown.Session)
	if !strings.Contains(out.Refusal, "run /undo again") || e.read("a.txt") != "2\n" {
		t.Errorf("Undo(%d) = %+v, a.txt = %q", shown.Seq, out, e.read("a.txt"))
	}
}
