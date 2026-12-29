package app

// Git-backed checkpoint tests for m8-d6 step 3b (design note 2.4, 2.5, 12). Every
// repository here comes from newTempRepo and every git call goes through
// guardedRunner, so no test can run git in the kirsch checkout.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tool"
)

// gitCheckpointOf applies diff and returns the one sealed checkpoint.
func gitCheckpointOf(t *testing.T, e *cpEnv, diff string) session.Checkpoint {
	t.Helper()
	e.mustApply(diff)
	cps := e.cps()
	if len(cps) != 1 || !cps[0].Sealed {
		t.Fatalf("checkpoints = %+v, want one sealed", cps)
	}
	return cps[0]
}

// TestCheckpointGit: entry point apply_patch through the app, in a git tree. A
// file git holds byte for byte is saved as a blob of the commit `stash create`
// made, which covers a dirty tracked file and a staged new file; a file git does
// not hold (untracked, ignored) or holds in another form (a clean-filtered or
// end-of-line converted file) is copied instead.
func TestCheckpointGit(t *testing.T) {
	base := map[string]string{"a.txt": "one\n", ".gitignore": "ignored.txt\n"}

	t.Run("CleanTree", func(t *testing.T) {
		e := newCPEnv(t, true, base)
		head := strings.TrimSpace(repoGit(t, e.repo, "rev-parse", "HEAD"))
		cp := gitCheckpointOf(t, e, modifyDiff("a.txt", "one\n", "two\n"))
		if cp.Commit != head || cp.Base != session.CheckpointBaseHead {
			t.Errorf("commit %q base %q, want HEAD %q and base head", cp.Commit, cp.Base, head)
		}
		f := fileByPath(t, cp, "a.txt")
		if f.Pre.Src != session.CheckpointSrcGit || f.Pre.Blob == "" {
			t.Errorf("pre = %+v, want a git blob", f.Pre)
		}
		if len(e.copyFolders()) != 0 {
			t.Error("a copy was saved for a file git holds")
		}
	})

	t.Run("DirtyTrackedFile", func(t *testing.T) {
		e := newCPEnv(t, true, base)
		e.write("a.txt", "dirty\n") // not committed, not staged
		cp := gitCheckpointOf(t, e, modifyDiff("a.txt", "dirty\n", "two\n"))
		if cp.Base != session.CheckpointBaseStash {
			t.Errorf("base %q, want stash", cp.Base)
		}
		f := fileByPath(t, cp, "a.txt")
		if f.Pre.Src != session.CheckpointSrcGit {
			t.Fatalf("pre = %+v, want a git blob", f.Pre)
		}
		if got := repoGit(t, e.repo, "cat-file", "blob", f.Pre.Blob); got != "dirty\n" {
			t.Errorf("blob holds %q, want the uncommitted content", got)
		}
		if got := repoGit(t, e.repo, "cat-file", "-t", cp.Commit); strings.TrimSpace(got) != "commit" {
			t.Errorf("the recorded commit is a %q", got)
		}
	})

	t.Run("StagedNewFile", func(t *testing.T) {
		e := newCPEnv(t, true, base)
		e.write("new.txt", "staged\n")
		repoGit(t, e.repo, "add", "new.txt")
		cp := gitCheckpointOf(t, e, modifyDiff("new.txt", "staged\n", "later\n"))
		f := fileByPath(t, cp, "new.txt")
		if f.Pre.Src != session.CheckpointSrcGit {
			t.Fatalf("pre = %+v, want a git blob", f.Pre)
		}
		if got := repoGit(t, e.repo, "cat-file", "blob", f.Pre.Blob); got != "staged\n" {
			t.Errorf("blob holds %q", got)
		}
	})

	t.Run("UntrackedFileIsCopied", func(t *testing.T) {
		e := newCPEnv(t, true, base)
		e.write("untracked.txt", "u\n")
		cp := gitCheckpointOf(t, e, modifyDiff("untracked.txt", "u\n", "v\n"))
		if f := fileByPath(t, cp, "untracked.txt"); f.Pre.Src != session.CheckpointSrcCopy || f.Pre.SHA256 != sumOf("u\n") {
			t.Errorf("pre = %+v, want a copy", f.Pre)
		}
		if cp.Commit == "" {
			t.Error("no commit recorded for a git tree")
		}
	})

	t.Run("IgnoredFileIsCopied", func(t *testing.T) {
		e := newCPEnv(t, true, base)
		e.write("ignored.txt", "i\n")
		cp := gitCheckpointOf(t, e, modifyDiff("ignored.txt", "i\n", "j\n"))
		if f := fileByPath(t, cp, "ignored.txt"); f.Pre.Src != session.CheckpointSrcCopy {
			t.Errorf("pre = %+v, want a copy", f.Pre)
		}
	})

	t.Run("FilteredFileIsCopied", func(t *testing.T) {
		// The attribute `text` makes git store the file with LF endings, so a file
		// with CRLF on disk has a different blob id than its content hashes to with
		// --no-filters. The checkpoint must copy it: restoring the blob would write
		// a converted file back.
		e := newCPEnv(t, true, map[string]string{".gitattributes": "crlf.txt text\n", "a.txt": "one\n"})
		e.write("crlf.txt", "x\r\ny\r\n")
		repoGit(t, e.repo, "add", "crlf.txt")
		repoGit(t, e.repo, "commit", "-q", "-m", "crlf")
		cp := gitCheckpointOf(t, e, modifyDiff("crlf.txt", "x\r\ny\r\n", "z\r\n"))
		if f := fileByPath(t, cp, "crlf.txt"); f.Pre.Src != session.CheckpointSrcCopy || f.Pre.SHA256 != sumOf("x\r\ny\r\n") {
			t.Errorf("pre = %+v, want a copy of the bytes on disk", f.Pre)
		}
	})
}

// TestCheckpointGitFailureFallsBackToCopies: entry point apply_patch through the
// app. A git problem never fails the patch: the files are copied and the patch is
// applied, whether the repository has no commit, git fails, or the index is
// unmerged.
func TestCheckpointGitFailureFallsBackToCopies(t *testing.T) {
	check := func(t *testing.T, e *cpEnv, name string) {
		t.Helper()
		cp := gitCheckpointOf(t, e, modifyDiff(name, "one\n", "two\n"))
		if cp.Commit != "" {
			t.Errorf("commit %q recorded though git capture failed", cp.Commit)
		}
		if f := fileByPath(t, cp, name); f.Pre.Src != session.CheckpointSrcCopy {
			t.Errorf("pre = %+v, want a copy", f.Pre)
		}
		if e.read(name) != "two\n" {
			t.Errorf("%s = %q, want the patch applied", name, e.read(name))
		}
	}

	t.Run("no commits", func(t *testing.T) {
		e := newCPEnv(t, true, nil)
		e.write("a.txt", "one\n")
		check(t, e, "a.txt")
	})
	t.Run("failing git", func(t *testing.T) {
		e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
		e.a.checkpoints.gitRunner = func(context.Context, string, tool.GitOptions, ...string) (string, error) {
			return "", errors.New("boom")
		}
		check(t, e, "a.txt")
	})
	t.Run("unmerged index", func(t *testing.T) {
		e := newCPEnv(t, true, map[string]string{"a.txt": "base\n"})
		repoGit(t, e.repo, "checkout", "-q", "-b", "side")
		e.write("a.txt", "side\n")
		repoGit(t, e.repo, "commit", "-q", "-a", "-m", "side")
		repoGit(t, e.repo, "checkout", "-q", "main")
		e.write("a.txt", "main\n")
		repoGit(t, e.repo, "commit", "-q", "-a", "-m", "main")
		if _, err := repoGitErr(e.repo, "merge", "side"); err == nil {
			t.Skip("the merge did not conflict")
		}
		// The conflicted file is the one to patch; it holds conflict markers, so
		// replace its whole content with a known one first.
		e.write("a.txt", "one\n")
		check(t, e, "a.txt")
	})
}

// TestCheckpointGitTimeoutDisablesGitForSession: entry points checkpointer.Begin
// and gitBudget. A git call that runs out the budget makes Begin copy, and the
// session makes no git call again, though the patch still applies both times.
func TestCheckpointGitTimeoutDisablesGitForSession(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
	var mu sync.Mutex
	calls := 0
	c := e.a.checkpoints
	c.gitTimeout = 50 * time.Millisecond
	c.waitDelay = 50 * time.Millisecond
	c.gitRunner = func(ctx context.Context, _ string, _ tool.GitOptions, _ ...string) (string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		<-ctx.Done()
		return "", ctx.Err()
	}
	cp := gitCheckpointOf(t, e, modifyDiff("a.txt", "one\n", "two\n"))
	if cp.Commit != "" || fileByPath(t, cp, "a.txt").Pre.Src != session.CheckpointSrcCopy {
		t.Errorf("checkpoint %+v, want a copy and no commit after a timeout", cp)
	}
	mu.Lock()
	first := calls
	mu.Unlock()
	if first == 0 {
		t.Fatal("git was never asked")
	}

	e.mustApply(modifyDiff("a.txt", "two\n", "three\n"))
	mu.Lock()
	defer mu.Unlock()
	if calls != first {
		t.Errorf("git was called %d more times after a timeout, want none for the rest of the session", calls-first)
	}
}

// TestCheckpointGitTimeoutLeavesNoPrivateFolder: entry point Begin. When
// `stash create` times out, the private folder with its index copy is gone by the
// time Begin returns.
func TestCheckpointGitTimeoutLeavesNoPrivateFolder(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
	c := e.a.checkpoints
	c.gitTimeout = 500 * time.Millisecond
	c.waitDelay = 50 * time.Millisecond
	sawPrivate := false
	c.gitRunner = func(ctx context.Context, dir string, opts tool.GitOptions, args ...string) (string, error) {
		if opts.IndexFile != "" {
			if _, err := os.Stat(opts.IndexFile); err == nil {
				sawPrivate = true
			}
			<-ctx.Done()
			return "", ctx.Err()
		}
		return guardedRunner(ctx, dir, opts, args...)
	}
	e.mustApply(modifyDiff("a.txt", "one\n", "two\n"))
	if !sawPrivate {
		t.Error("stash create never saw its private index")
	}
	if got := e.tmpFolders(); len(got) != 0 {
		t.Errorf("private folders %v left after a timeout", got)
	}
}

// TestCheckpointStashCreateUsesPrivateIndex: entry point Begin. `stash create`
// runs with GIT_INDEX_FILE naming a copy inside the session's checkpoint folder,
// never the repository's own index, and that copy has the same content as the
// index it was taken from.
func TestCheckpointStashCreateUsesPrivateIndex(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
	userIndex := filepath.Join(e.repo, ".git", "index")
	want, err := os.ReadFile(userIndex)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	var sameContent bool
	e.a.checkpoints.gitRunner = func(ctx context.Context, dir string, opts tool.GitOptions, args ...string) (string, error) {
		for _, a := range args {
			if a == "stash" {
				seen = append(seen, opts.IndexFile)
				got, err := os.ReadFile(opts.IndexFile)
				sameContent = err == nil && string(got) == string(want)
			}
		}
		if opts.IndexFile != "" && opts.IndexFile == userIndex {
			t.Error("git was given the repository's own index")
		}
		return guardedRunner(ctx, dir, opts, args...)
	}
	e.mustApply(modifyDiff("a.txt", "one\n", "two\n"))
	if len(seen) != 1 {
		t.Fatalf("stash create ran %d times", len(seen))
	}
	if !strings.HasPrefix(seen[0], e.checkpointsRootDir()+string(os.PathSeparator)+"tmp-") {
		t.Errorf("private index %q is not in a tmp folder of the checkpoint folder", seen[0])
	}
	if !sameContent {
		t.Error("the private index was not a copy of the index")
	}
}

// TestCheckpointIgnoresHeldIndexLock: entry point apply_patch through the app. A
// stale .git/index.lock (another git running, or one that died) neither blocks
// the checkpoint nor is touched by it: the private index has its own lock.
func TestCheckpointIgnoresHeldIndexLock(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
	lock := filepath.Join(e.repo, ".git", "index.lock")
	if err := os.WriteFile(lock, []byte("held"), 0o600); err != nil {
		t.Fatal(err)
	}
	cp := gitCheckpointOf(t, e, modifyDiff("a.txt", "one\n", "two\n"))
	if cp.Commit == "" || fileByPath(t, cp, "a.txt").Pre.Src != session.CheckpointSrcGit {
		t.Errorf("checkpoint %+v, want git capture to work beside a held lock", cp)
	}
	if got, err := os.ReadFile(lock); err != nil || string(got) != "held" {
		t.Errorf("index.lock = %q, %v, want it untouched", got, err)
	}
}

// TestCheckpointEscDuringGitIsNotSignalled: entry point Begin. Cancelling the
// turn while `stash create` runs does not cancel the context the git call has, so
// git is never sent a signal by Esc; Begin then notices the cancellation between
// stages, refuses, and cleans up.
func TestCheckpointEscDuringGitIsNotSignalled(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
	turn, esc := context.WithCancel(context.Background())
	defer esc()
	var gitCtxErr error
	e.a.checkpoints.gitRunner = func(ctx context.Context, dir string, opts tool.GitOptions, args ...string) (string, error) {
		if opts.IndexFile != "" {
			esc()
			time.Sleep(100 * time.Millisecond)
			gitCtxErr = ctx.Err()
		}
		return guardedRunner(ctx, dir, opts, args...)
	}
	_, err := e.begin(turn, "a.txt")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Begin = %v, want context.Canceled", err)
	}
	if gitCtxErr != nil {
		t.Errorf("git's context was cancelled by Esc: %v", gitCtxErr)
	}
	if got := e.tmpFolders(); len(got) != 0 {
		t.Errorf("private folders %v left", got)
	}
	if got := e.copyFolders(); len(got) != 0 {
		t.Errorf("copy folders %v left", got)
	}
	select {
	case e.a.checkpoints.slot <- struct{}{}:
		<-e.a.checkpoints.slot
	default:
		t.Error("the slot is still held")
	}
}

// TestCheckpointHardKillLeftoverDoesNotBlockNextBegin: entry points Begin and
// SweepCheckpointTmp. A kill -9 in the middle of `stash create` leaves a private
// folder with a lock and a temporary index in it. The next Begin, on a fresh
// checkpointer as after a restart, is not blocked by it, and sweeps it once it is
// old enough. A young one is left alone.
//
// The git process cannot be hard-killed from inside a test, so the leftover is
// made by hand. It stands for what the design note says a killed git leaves:
// that git puts its lock and its index.stash.<pid> beside GIT_INDEX_FILE is
// documented, not proven here (see the file comment in checkpoint.go); what the
// test does prove is that whatever is in such a folder cannot block anything.
func TestCheckpointHardKillLeftoverDoesNotBlockNextBegin(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
	root := e.checkpointsRootDir()
	make1 := func(name string, age time.Duration) string {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"index", "index.lock", "index.stash.4242"} {
			if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		when := time.Now().Add(-age)
		if err := os.Chtimes(dir, when, when); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	aged := make1("tmp-aged", time.Hour)
	young := make1("tmp-young", 0)

	fresh := newCheckpointer(e.a)
	fresh.gitRunner = guardedRunner
	cp, err := fresh.Begin(context.Background(), changesFor(e.repo, "a.txt"))
	if err != nil {
		t.Fatalf("Begin after a hard kill: %v", err)
	}
	cp.Failed(context.Background(), &patch.ApplyError{Kind: "rename_failed"})

	if _, err := os.Lstat(aged); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the aged leftover was not swept: %v", err)
	}
	if _, err := os.Lstat(young); err != nil {
		t.Errorf("a young folder was swept: %v", err)
	}
	cps := e.cps()
	if len(cps) != 1 || cps[0].Commit == "" {
		t.Errorf("checkpoints = %+v, want git capture to have worked", cps)
	}
}

// TestCheckpointGitFailureNamedInLimitRefusal: entry point Begin. When git capture
// failed and a copy is over the limit, the refusal names the git failure as well
// as the size, so a git problem is not shown as only a size problem.
func TestCheckpointGitFailureNamedInLimitRefusal(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
	e.a.checkpoints.gitRunner = func(context.Context, string, tool.GitOptions, ...string) (string, error) {
		return "", errors.New("boom")
	}
	f, err := os.Create(e.path("big.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(9 << 20); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	_, err = e.begin(context.Background(), "big.bin")
	if err == nil {
		t.Fatal("Begin accepted a file over the limit")
	}
	if !strings.Contains(err.Error(), "over the 8 MiB") || !strings.Contains(err.Error(), "git capture failed: boom") {
		t.Errorf("error %q must name the size and the git failure", err)
	}
}

// TestCheckpointIndexPathForms: entry point checkpointer.indexPath through the
// gitRunner seam. It accepts the single absolute line from --path-format=absolute
// and, on an older git that echoes the option or does not know it, asks
// `--git-path index` alone and joins a relative answer with the root.
func TestCheckpointIndexPathForms(t *testing.T) {
	e := newCPEnv(t, false, nil)
	c := e.a.checkpoints
	root := c.root()
	abs := filepath.Join(root, "gitdir", "index")
	cases := []struct {
		name     string
		first    string // output of the --path-format=absolute form
		firstErr error
		second   string // output of the plain form
		want     string
	}{
		{"absolute", abs + "\n", nil, "", abs},
		{"relative from the first form", "gitdir/index\n", nil, "gitdir/index\n", abs},
		{"echoed option", "--path-format=absolute\ngitdir/index\n", nil, "gitdir/index\n", abs},
		{"unknown option", "", errors.New("exit status 129"), "gitdir/index\n", abs},
		{"plain form absolute", "", errors.New("exit status 129"), abs + "\n", abs},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var asked [][]string
			c.gitRunner = func(_ context.Context, _ string, _ tool.GitOptions, args ...string) (string, error) {
				asked = append(asked, args)
				if strings.Contains(strings.Join(args, " "), "--path-format=absolute") {
					return tc.first, tc.firstErr
				}
				return tc.second, nil
			}
			gc := &gitCapture{ctx: context.Background(), bud: &gitBudget{total: time.Minute}}
			got, err := c.indexPath(gc)
			if err != nil || got != tc.want {
				t.Errorf("indexPath = %q, %v, want %q", got, err, tc.want)
			}
			if tc.name == "absolute" && len(asked) != 1 {
				t.Errorf("asked git %d times for an answer that was usable", len(asked))
			}
		})
	}
	t.Run("a timeout is not retried", func(t *testing.T) {
		n := 0
		c.gitRunner = func(ctx context.Context, _ string, _ tool.GitOptions, _ ...string) (string, error) {
			n++
			<-ctx.Done()
			return "", ctx.Err()
		}
		gc := &gitCapture{ctx: context.Background(), bud: &gitBudget{total: 30 * time.Millisecond}}
		if _, err := c.indexPath(gc); !errors.Is(err, errGitTimedOut) || n != 1 {
			t.Errorf("indexPath = %v after %d calls, want one call and errGitTimedOut", err, n)
		}
	})
}

// ── .git is untouched ──────────────────────────────────────────────────────

// gitEntry is one file or folder of .git outside objects/.
type gitEntry struct {
	dir   bool
	sum   string
	mtime time.Time
}

// snapshotGitDir records every entry of .git outside objects/, with a digest of
// each file's content and its mtime.
func snapshotGitDir(t *testing.T, repo string) map[string]gitEntry {
	t.Helper()
	gitDir := filepath.Join(repo, ".git")
	out := make(map[string]gitEntry)
	err := filepath.WalkDir(gitDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(gitDir, p)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "objects" {
			return fs.SkipDir
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			out[rel] = gitEntry{dir: true}
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[rel] = gitEntry{sum: sumOf(string(b)), mtime: info.ModTime()}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// diffGitDir lists what differs between two snapshots: an entry created, removed
// or whose content changed. An mtime change is reported only for a file that is
// not a shared index (sharedindex.*), which git may refresh when it only reads a
// split index.
func diffGitDir(before, after map[string]gitEntry) []string {
	var out []string
	for name, b := range before {
		a, ok := after[name]
		switch {
		case !ok:
			out = append(out, "removed "+name)
		case a.dir != b.dir || a.sum != b.sum:
			out = append(out, "content changed "+name)
		case !a.mtime.Equal(b.mtime) && !strings.HasPrefix(filepath.Base(name), "sharedindex."):
			out = append(out, "mtime changed "+name)
		}
	}
	for name := range after {
		if _, ok := before[name]; !ok {
			out = append(out, "created "+name)
		}
	}
	sort.Strings(out)
	return out
}

// TestCheckpointDoesNotTouchGitState: entry point apply_patch through the app. A
// checkpoint in a repository with a dirty, partly staged tree leaves HEAD, the
// refs, the stash list, the status and the user's index exactly as they were.
func TestCheckpointDoesNotTouchGitState(t *testing.T) {
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n", "b.txt": "b\n"})
	e.write("a.txt", "dirty\n")
	e.write("staged.txt", "s\n")
	repoGit(t, e.repo, "add", "staged.txt")
	e.write("untracked.txt", "u\n")

	state := func() []string {
		return []string{
			repoGit(t, e.repo, "rev-parse", "HEAD"),
			repoGit(t, e.repo, "for-each-ref"),
			repoGit(t, e.repo, "stash", "list"),
			repoGit(t, e.repo, "diff", "--cached", "--raw"),
		}
	}
	before := state()
	snap := snapshotGitDir(t, e.repo)
	e.mustApply(modifyDiff("a.txt", "dirty\n", "two\n") + modifyDiff("staged.txt", "s\n", "t\n"))
	after := state()
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("git state %d changed:\n--- before\n%s\n--- after\n%s", i, before[i], after[i])
		}
	}
	// The working tree changed (the patch), so `status` is not compared; HEAD,
	// the refs, the stash list and the staged side are, and the .git comparison
	// below is the strict one.
	if d := diffGitDir(snap, snapshotGitDir(t, e.repo)); len(d) != 0 {
		t.Errorf(".git changed: %v", d)
	}
}

// TestCheckpointWritesOnlyObjects: entry point apply_patch through the app. The
// only thing a checkpoint writes under .git is loose objects under objects/: no
// file outside objects/ is created, removed or changed, in a plain repository
// and in one with a split index, where git may refresh the mtime of a shared
// index file it only reads (that mtime is the one thing allowed to change). The
// control proves the detector sees a stray file.
func TestCheckpointWritesOnlyObjects(t *testing.T) {
	run := func(t *testing.T, e *cpEnv) {
		t.Helper()
		snap := snapshotGitDir(t, e.repo)
		cp := gitCheckpointOf(t, e, modifyDiff("a.txt", "dirty\n", "two\n"))
		if cp.Commit == "" {
			t.Fatal("git capture was not used, so the test proved nothing")
		}
		if d := diffGitDir(snap, snapshotGitDir(t, e.repo)); len(d) != 0 {
			t.Errorf("files outside objects/ changed: %v", d)
		}
		if got := e.tmpFolders(); len(got) != 0 {
			t.Errorf("private folders %v left", got)
		}
	}

	t.Run("plain", func(t *testing.T) {
		e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
		e.write("a.txt", "dirty\n")
		run(t, e)
	})
	t.Run("split index", func(t *testing.T) {
		e := newCPEnv(t, true, map[string]string{"a.txt": "one\n", "b.txt": "b\n"})
		repoGit(t, e.repo, "config", "core.splitIndex", "true")
		repoGit(t, e.repo, "update-index", "--split-index")
		e.write("a.txt", "dirty\n")
		repoGit(t, e.repo, "add", "a.txt")
		e.write("a.txt", "dirty\n")
		shared, _ := filepath.Glob(filepath.Join(e.repo, ".git", "sharedindex.*"))
		if len(shared) == 0 {
			t.Skip("this git wrote no shared index")
		}
		run(t, e)
	})
	t.Run("control", func(t *testing.T) {
		e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
		snap := snapshotGitDir(t, e.repo)
		if err := os.WriteFile(filepath.Join(e.repo, ".git", "stray"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if d := diffGitDir(snap, snapshotGitDir(t, e.repo)); len(d) != 1 || d[0] != "created stray" {
			t.Errorf("detector = %v, want it to see the stray file", d)
		}
		snap = snapshotGitDir(t, e.repo)
		if err := os.WriteFile(filepath.Join(e.repo, ".git", "HEAD"), []byte("ref: refs/heads/other\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if d := diffGitDir(snap, snapshotGitDir(t, e.repo)); len(d) == 0 {
			t.Error("detector missed a changed file")
		}
	})
}

// TestCheckpointRunsNoHooks: entry point apply_patch through the app. Hook
// scripts in the repository's hooks folder are not run by the checkpoint's git
// calls. The control then runs the same `stash create` on a private index copy
// with the identity flags and without the hooksPath override, and its markers
// show the scripts do run and the setup could have caught one. Hooks defined in
// config are covered by TestCheckpointRunsNoConfigHooks instead; the file comment
// in checkpoint.go says why they are a separate case.
func TestCheckpointRunsNoHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hook scripts are shell scripts")
	}
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
	markers := t.TempDir()
	hooks := filepath.Join(e.repo, ".git", "hooks")
	names := []string{"post-index-change", "reference-transaction", "pre-commit", "post-commit", "post-checkout", "pre-auto-gc", "fsmonitor-watchman"}
	for _, h := range names {
		script := "#!/bin/sh\necho " + h + " >> '" + filepath.Join(markers, h) + "'\nexit 0\n"
		if err := os.WriteFile(filepath.Join(hooks, h), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ran := func() []string {
		entries, err := os.ReadDir(markers)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, ent := range entries {
			out = append(out, ent.Name())
		}
		return out
	}

	// A dirty tracked file makes stash create refresh and write its index, which
	// is what runs post-index-change.
	e.write("a.txt", "dirty\n")
	cp := gitCheckpointOf(t, e, modifyDiff("a.txt", "dirty\n", "two\n"))
	if cp.Commit == "" {
		t.Fatal("git capture was not used, so the test proved nothing")
	}
	if got := ran(); len(got) != 0 {
		t.Fatalf("hooks ran during the checkpoint: %v", got)
	}

	// Control, after the real run. The repository config sets no hooksPath, so
	// nothing shadows the scripts above.
	// (--get-all exits 1 when the key is unset, which is the answer wanted.)
	if out, _ := repoGitErr(e.repo, "config", "--get-all", "core.hooksPath"); strings.TrimSpace(out) != "" {
		t.Fatalf("the repository config sets core.hooksPath: %q", out)
	}
	private := filepath.Join(t.TempDir(), "index")
	b, err := os.ReadFile(filepath.Join(e.repo, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(private, b, 0o600); err != nil {
		t.Fatal(err)
	}
	e.write("a.txt", "dirtier\n")
	_, err = guardedRunner(context.Background(), e.repo, tool.GitOptions{IndexFile: private},
		"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "commit.gpgsign=false",
		"-c", "user.name=Kirsch", "-c", "user.email=kirsch@localhost",
		"-c", "core.splitIndex=false", "stash", "create")
	if err != nil {
		t.Fatalf("the control git call failed: %v", err)
	}
	if len(ran()) == 0 {
		t.Skip("this git runs none of the probe hooks in `stash create` even without the override, so the test cannot show the override at work")
	}
}

// TestCheckpointRunsNoConfigHooks: entry point apply_patch through the app. A hook
// defined in config for post-index-change (hook.<name>.event and .command) is not
// run by the checkpoint's `stash create`, which passes
// hook.post-index-change.enabled=false. Only a git that has config hooks can show
// this, so the control runs the same call without the switch and the test is
// skipped when the control shows the hook does not run either (git 2.48 has no
// hook.* variables).
func TestCheckpointRunsNoConfigHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hook command is a shell command")
	}
	e := newCPEnv(t, true, map[string]string{"a.txt": "one\n"})
	marker := filepath.Join(t.TempDir(), "config-hook")
	repoGit(t, e.repo, "config", "hook.probe.event", "post-index-change")
	repoGit(t, e.repo, "config", "hook.probe.command", "echo ran >> '"+marker+"'")

	e.write("a.txt", "dirty\n")
	cp := gitCheckpointOf(t, e, modifyDiff("a.txt", "dirty\n", "two\n"))
	if cp.Commit == "" {
		t.Fatal("git capture was not used, so the test proved nothing")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a config hook ran during the checkpoint")
	}

	// Control: the same call on a private index copy, without the switch.
	private := filepath.Join(t.TempDir(), "index")
	b, err := os.ReadFile(filepath.Join(e.repo, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(private, b, 0o600); err != nil {
		t.Fatal(err)
	}
	e.write("a.txt", "dirtier\n")
	if _, err := guardedRunner(context.Background(), e.repo, tool.GitOptions{IndexFile: private},
		"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.hooksPath="+os.DevNull,
		"-c", "commit.gpgsign=false", "-c", "user.name=Kirsch", "-c", "user.email=kirsch@localhost",
		"-c", "core.splitIndex=false", "stash", "create"); err != nil {
		t.Fatalf("the control git call failed: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Skip("the installed git does not run config-defined hooks (git 2.48 has no hook.* variables), so there is nothing for the switch to turn off")
	}
}

// TestCheckpointUnknownConfigKeyIsHarmless: entry point git itself, in a
// repository from newTempRepo. A `-c` key the installed git does not know
// (hook.post-index-change.enabled on a git without hook.* variables) is ignored:
// the call succeeds and prints what it would without the key.
func TestCheckpointUnknownConfigKeyIsHarmless(t *testing.T) {
	repo := newTempRepo(t)
	writeTestFile(t, repo, "a.txt", "one\n", 0o644)
	repoGit(t, repo, "add", "-A")
	repoGit(t, repo, "commit", "-q", "-m", "init")
	writeTestFile(t, repo, "a.txt", "dirty\n", 0o644)
	plain := repoGit(t, repo, "--no-optional-locks", "status", "--porcelain")
	with, err := repoGitErr(repo, "--no-optional-locks", "-c", "hook.post-index-change.enabled=false", "status", "--porcelain")
	if err != nil || with != plain {
		t.Fatalf("with the key: %q, %v; without: %q", with, err, plain)
	}
}
