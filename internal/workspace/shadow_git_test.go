package workspace

import (
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Tests of the git reads a shadow run needs (m8-d4 step C, design note sections
// 2.1, 5 and 11.3): the read-only latch SetMetaReadOnly and the GitDirs accessor.

// stubGit puts a fake git first on PATH. The stub appends its arguments, one call
// per line, to the returned log file, and prints the contents of out on standard
// output. It is for tests of which flags a call passes, which a real git cannot
// show, and of how its output is read. Skipped on Windows (a shell script).
func stubGit(t *testing.T, out string) (log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("stub git is a shell script")
	}
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	outFile := filepath.Join(dir, "out.txt")
	if err := os.WriteFile(outFile, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\ncat '" + outFile + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil { // #nosec G306 -- a test stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// loggedCalls returns the stub's log, one entry per git call.
func loggedCalls(t *testing.T, log string) []string {
	t.Helper()
	b, err := os.ReadFile(log) // #nosec G304 -- a path under a test temp dir
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// TestShadowWorkspaceGitReadsUseReadOnlyFlags: after SetMetaReadOnly every status
// call, from Branch, IsDirty and DirtyCount alike, carries --no-optional-locks and
// core.fsmonitor=false before the subcommand; without the latch none does, which
// is the control that shows the flags come from the latch.
func TestShadowWorkspaceGitReadsUseReadOnlyFlags(t *testing.T) {
	const readOnly = "--no-optional-locks -c core.fsmonitor=false"
	cases := map[string]func(*Workspace){
		"Branch":     func(w *Workspace) { _ = w.Branch() },
		"IsDirty":    func(w *Workspace) { _ = w.IsDirty() },
		"DirtyCount": func(w *Workspace) { _, _ = w.DirtyCount() },
	}
	for name, call := range cases {
		for _, latched := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "/plain", true: "/latched"}[latched], func(t *testing.T) {
				log := stubGit(t, "")
				ws := &Workspace{Root: t.TempDir(), IsGit: true}
				if latched {
					ws.SetMetaReadOnly()
				}
				call(ws)
				calls := loggedCalls(t, log)
				if len(calls) == 0 {
					t.Fatal("git was not called")
				}
				for _, c := range calls {
					if got := strings.Contains(c, readOnly); got != latched {
						t.Errorf("call %q: read-only flags present = %v, want %v", c, got, latched)
					}
					if latched && !strings.Contains(c, "-C "+ws.Root+" "+readOnly) {
						t.Errorf("call %q: the flags must come right after -C <root>, before the subcommand", c)
					}
				}
			})
		}
	}
}

// staleIndexRepo makes a repository with one tracked file whose stat data no
// longer matches the index (same bytes, new modification time), so a plain git
// status refreshes and rewrites the index. It returns the workspace.
func staleIndexRepo(t *testing.T) *Workspace {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- literal binary, test arguments
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "t@e.com")
	run("config", "user.name", "T")
	file := filepath.Join(dir, "tracked.txt")
	if err := os.WriteFile(file, []byte("same bytes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-qm", "init")
	later := time.Now().Add(-time.Hour).Add(7 * time.Second)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	ws, err := newWorkspace(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// TestShadowWorkspaceGitReadsAreReadOnly: after SetMetaReadOnly, Branch, IsDirty and
// DirtyCount each leave the index file's bytes unchanged in the stale-stat setup,
// and DirtyCount returns the same count as before the latch.
func TestShadowWorkspaceGitReadsAreReadOnly(t *testing.T) {
	ws := staleIndexRepo(t)
	index := filepath.Join(ws.Root, ".git", "index")
	hash := func() [32]byte {
		b, err := os.ReadFile(index) // #nosec G304 -- a path under a test temp dir
		if err != nil {
			t.Fatal(err)
		}
		return sha256.Sum256(b)
	}
	before := hash()

	ws.SetMetaReadOnly()
	// Branch and IsDirty share one refresh; force a re-read for each call so each
	// goes to git, whatever the cache holds.
	for name, call := range map[string]func(){
		"Branch":     func() { _ = ws.Branch() },
		"IsDirty":    func() { _ = ws.IsDirty() },
		"DirtyCount": func() { n, err := ws.DirtyCount(); _, _ = n, err },
	} {
		ws.metaValid = false
		call()
		if hash() != before {
			t.Errorf("%s changed the index file", name)
		}
	}
	if n, err := ws.DirtyCount(); err != nil || n != 0 {
		t.Errorf("DirtyCount = %d, %v, want 0, nil for a clean tree", n, err)
	}
}

// TestGitDirsOfARepository: a plain repository has one directory, which git prints
// as ".git" (relative) for the common directory and as an absolute path for the
// other; both come back absolute, cleaned and equal.
func TestGitDirsOfARepository(t *testing.T) {
	ws := staleIndexRepo(t)
	gitDir, common, err := ws.GitDirs()
	if err != nil {
		t.Fatalf("GitDirs: %v", err)
	}
	want, _ := filepath.EvalSymlinks(filepath.Join(ws.Root, ".git"))
	for name, got := range map[string]string{"git dir": gitDir, "common dir": common} {
		if !filepath.IsAbs(got) || got != filepath.Clean(got) {
			t.Errorf("%s = %q, want an absolute, cleaned path", name, got)
		}
		if real, _ := filepath.EvalSymlinks(got); real != want {
			t.Errorf("%s = %q, want %q", name, real, want)
		}
	}
}

// TestGitDirsOfALinkedWorktree: in a linked worktree the git directory is under
// the main repository's .git/worktrees and the common directory is the main .git;
// both are returned, and both lie outside the workspace root.
func TestGitDirsOfALinkedWorktree(t *testing.T) {
	main := staleIndexRepo(t)
	wtRoot := filepath.Join(t.TempDir(), "wt")
	cmd := exec.Command("git", "-C", main.Root, "worktree", "add", "-q", wtRoot, "-b", "wt-branch") // #nosec G204 -- literal binary, test arguments
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	ws, err := newWorkspace(wtRoot, true)
	if err != nil {
		t.Fatal(err)
	}
	gitDir, common, err := ws.GitDirs()
	if err != nil {
		t.Fatalf("GitDirs: %v", err)
	}
	realMain, _ := filepath.EvalSymlinks(filepath.Join(main.Root, ".git"))
	realCommon, _ := filepath.EvalSymlinks(common)
	realGit, _ := filepath.EvalSymlinks(gitDir)
	if realCommon != realMain {
		t.Errorf("common dir = %q, want %q", realCommon, realMain)
	}
	if !strings.HasPrefix(realGit, filepath.Join(realMain, "worktrees")+string(os.PathSeparator)) {
		t.Errorf("git dir = %q, want one under %q", realGit, filepath.Join(realMain, "worktrees"))
	}
}

// TestGitDirsOfANonRepository: a workspace that is not a repository has none, and
// runs no git.
func TestGitDirsOfANonRepository(t *testing.T) {
	log := stubGit(t, "")
	ws := &Workspace{Root: t.TempDir(), IsGit: false}
	gitDir, common, err := ws.GitDirs()
	if gitDir != "" || common != "" || err != nil {
		t.Errorf("GitDirs = %q, %q, %v, want empty and nil", gitDir, common, err)
	}
	if calls := loggedCalls(t, log); len(calls) != 0 {
		t.Errorf("git was called: %v", calls)
	}
}

// TestGitDirsResolvesAndFailsClosed uses a fake git to feed GitDirs each shape of
// output: a relative path is joined to the root; anything that is not exactly two
// non-empty lines is an error; so is a git that fails.
func TestGitDirsResolvesAndFailsClosed(t *testing.T) {
	root := t.TempDir()
	t.Run("relative paths are joined to the root", func(t *testing.T) {
		log := stubGit(t, "sub/.git\n../common/./.git\n")
		ws := &Workspace{Root: root, IsGit: true}
		gitDir, common, err := ws.GitDirs()
		if err != nil {
			t.Fatalf("GitDirs: %v", err)
		}
		if want := filepath.Join(root, "sub", ".git"); gitDir != want {
			t.Errorf("git dir = %q, want %q", gitDir, want)
		}
		if want := filepath.Join(filepath.Dir(root), "common", ".git"); common != want {
			t.Errorf("common dir = %q, want %q", common, want)
		}
		calls := loggedCalls(t, log)
		if len(calls) != 1 || !strings.Contains(calls[0], "rev-parse --absolute-git-dir --git-common-dir") || !strings.HasPrefix(calls[0], "-C "+root+" ") {
			t.Errorf("git call = %v, want one rev-parse of both directories in the root", calls)
		}
	})
	t.Run("absolute paths are cleaned", func(t *testing.T) {
		stubGit(t, "/a/b/../c/.git\n/a/c/.git\n")
		gitDir, common, err := (&Workspace{Root: root, IsGit: true}).GitDirs()
		if err != nil || gitDir != "/a/c/.git" || common != "/a/c/.git" {
			t.Errorf("GitDirs = %q, %q, %v", gitDir, common, err)
		}
	})
	for name, out := range map[string]string{
		"no output":      "",
		"one line":       "/a/.git\n",
		"three lines":    "/a/.git\n/a/.git\n/b\n",
		"blank first":    "\n/a/.git\n",
		"blank second":   "/a/.git\n\n",
		"spaces only":    "/a/.git\n   \n",
		"no second line": "/a/.git",
	} {
		t.Run("error: "+name, func(t *testing.T) {
			stubGit(t, out)
			if _, _, err := (&Workspace{Root: root, IsGit: true}).GitDirs(); err == nil {
				t.Errorf("GitDirs accepted output %q", out)
			}
		})
	}
	t.Run("error: relative root leaves a relative path", func(t *testing.T) {
		stubGit(t, "x/.git\ny/.git\n")
		if _, _, err := (&Workspace{Root: "relative/root", IsGit: true}).GitDirs(); err == nil {
			t.Error("GitDirs accepted a path that is still relative")
		}
	})
	t.Run("error: git fails", func(t *testing.T) {
		ws := &Workspace{IsGit: true, Root: filepath.Join(t.TempDir(), "does-not-exist")}
		if _, _, err := ws.GitDirs(); err == nil {
			t.Error("GitDirs returned no error for a root git cannot read")
		}
	})
}

// TestGitDirsIgnoresRepositoryEnvironment (review 5c, S1): with the repository
// variables of the caller's environment pointing at another repository, GitDirs
// still answers for the workspace's own. Without the filter the answer would be the
// other repository's, and a data root inside the workspace's real git directory
// could pass the shadow start check.
func TestGitDirsIgnoresRepositoryEnvironment(t *testing.T) {
	own := staleIndexRepo(t)
	other := staleIndexRepo(t)
	otherGit := filepath.Join(other.Root, ".git")
	wantOwn, _ := filepath.EvalSymlinks(filepath.Join(own.Root, ".git"))

	for _, name := range RepoEnvVars() {
		t.Run(name, func(t *testing.T) {
			switch name {
			case "GIT_DIR", "GIT_COMMON_DIR":
				t.Setenv(name, otherGit)
			case "GIT_WORK_TREE":
				t.Setenv(name, other.Root)
			case "GIT_INDEX_FILE":
				t.Setenv(name, filepath.Join(otherGit, "index"))
			case "GIT_OBJECT_DIRECTORY":
				t.Setenv(name, filepath.Join(otherGit, "objects"))
			default:
				t.Setenv(name, "x")
			}
			gitDir, common, err := own.GitDirs()
			if err != nil {
				t.Fatalf("GitDirs: %v", err)
			}
			for label, got := range map[string]string{"git dir": gitDir, "common dir": common} {
				if real, _ := filepath.EvalSymlinks(got); real != wantOwn {
					t.Errorf("with %s set, %s = %q, want the workspace's own %q", name, label, real, wantOwn)
				}
			}
		})
	}
}

// TestRepoEnvVarsAreDropped pins the helper that GitDirs uses: the repository
// variables go, every other variable stays, in order.
func TestRepoEnvVarsAreDropped(t *testing.T) {
	in := []string{"A=1", "GIT_DIR=/x", "PATH=/bin", "GIT_COMMON_DIR=/y", "GIT_CONFIG_COUNT=0", "GIT_NAMESPACE=n"}
	got := envWithoutRepoVars(in)
	want := []string{"A=1", "PATH=/bin", "GIT_CONFIG_COUNT=0"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("envWithoutRepoVars = %v, want %v", got, want)
	}
}
