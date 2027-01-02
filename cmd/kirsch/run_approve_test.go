package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/workspace"
)

// Tests of the loader of the approval policy file and of the --approve flag (m8-d3
// step C, design sections 5 and 10.3). The decider's rules are tested in
// internal/policy and the App's side in internal/app; these pin what only the
// command line can do: read one plain file from outside every place a run works
// in, once, and refuse it when anything about it cannot be proved.

// approveValid is a file that parses and approves one command.
const approveValid = "[commands]\nallow = [\"ls\"]\n"

// literalWS is a workspace over dir, built without Detect so a test can aim it at
// a folder that is not a repository, or that does not exist yet.
func literalWS(t *testing.T, dir string) *workspace.Workspace {
	t.Helper()
	canon := dir
	if c, err := filepath.EvalSymlinks(dir); err == nil {
		canon = c
	}
	return &workspace.Workspace{Root: dir, CanonicalRoot: canon}
}

// repoWS is a real workspace over a fresh git repository.
func repoWS(t *testing.T) (*workspace.Workspace, string) {
	t.Helper()
	repo := gitRepoOrSkip(t)
	ws, err := workspace.Detect(repo)
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	return ws, repo
}

// plainFolder returns a new folder that no rule of the loader refuses: it checks
// that the temporary folder itself is not inside a checkout or a .kirsch folder,
// and skips the test when it is, since the control is the environment's and not the
// loader's.
func plainFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	canon, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(canon, "probe.toml")
	if err := checkApprovalLocation(probe, literalWS(t, t.TempDir()), approveIO{lstat: os.Lstat}); err != nil {
		t.Skipf("the temporary folder is itself refused by the location rule: %v", err)
	}
	return dir
}

// writeIn writes body to name under dir and returns the path.
func writeIn(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// mustRefuse fails unless loading path for ws fails with an error that contains want.
func mustRefuse(t *testing.T, path string, ws *workspace.Workspace, want string) {
	t.Helper()
	if f, err := loadApprovalFile(path, ws); err == nil {
		t.Errorf("loadApprovalFile(%q) = %+v, want a refusal naming %q", path, f, want)
	} else if !strings.Contains(err.Error(), want) {
		t.Errorf("loadApprovalFile(%q) error = %q, want one naming %q", path, err, want)
	}
}

// mustLoad fails unless loading path for ws succeeds.
func mustLoad(t *testing.T, path string, ws *workspace.Workspace) *approvalFile {
	t.Helper()
	f, err := loadApprovalFile(path, ws)
	if err != nil {
		t.Fatalf("loadApprovalFile(%q): %v", path, err)
	}
	return f
}

// TestApproveFlagRepeatedOrEmpty (10.3): --approve given twice, or with an empty
// value in either spelling, is refused by the flag parser, before anything starts;
// one use is accepted. Through runCommand the refusal is exit 1 with a "kirsch run:"
// line and nothing on stdout, before any workspace is read.
func TestApproveFlagRepeatedOrEmpty(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string // "" is accepted
	}{
		{"one use", []string{"--approve", "p.toml", "task"}, ""},
		{"one use, equals", []string{"--approve=p.toml", "task"}, ""},
		{"twice", []string{"--approve", "a.toml", "--approve", "b.toml", "task"}, "more than once"},
		{"twice, same file", []string{"--approve=a.toml", "--approve=a.toml", "task"}, "more than once"},
		{"twice, one empty", []string{"--approve=a.toml", "--approve=", "task"}, "more than once"},
		{"empty, equals", []string{"--approve=", "task"}, "needs the path"},
		{"empty, separate", []string{"--approve", "", "task"}, "needs the path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			f, _, err := parseRunFlags(tc.args, &out, &errb)
			if tc.want == "" {
				if err != nil || f.approve.calls != 1 || f.approve.path != "p.toml" {
					t.Errorf("err = %v, approve = %+v, want one use of p.toml", err, f.approve)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "--approve") {
				t.Errorf("err = %v, want a refusal of --approve naming %q", err, tc.want)
			}
			t.Chdir(t.TempDir()) // not a repository: nothing may be read before the refusal
			var stdout, stderr bytes.Buffer
			if code := runCommand(tc.args, strings.NewReader(""), &stdout, &stderr); code != exitFailure ||
				stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "kirsch run: --approve") {
				t.Errorf("runCommand: code %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
		})
	}
	var out, errb bytes.Buffer
	if f, _, err := parseRunFlags([]string{"task"}, &out, &errb); err != nil || f.approve.calls != 0 {
		t.Errorf("without the flag: err %v, calls %d, want none", err, f.approve.calls)
	}
}

// TestApproveFileMissingDirFifoSymlink (10.3, loader level): a missing path, a
// folder and a symbolic link are each refused with a reason that names what they
// are, a symlink to a valid file included; the FIFO case lives in
// run_approve_unix_test.go. The same refusals end a run with exit 1 and no model
// call in TestRunWithABadFileExitsOneBeforeTheModel.
func TestApproveFileMissingDirFifoSymlink(t *testing.T) {
	plain := plainFolder(t)
	ws, _ := repoWS(t)
	good := writeIn(t, plain, "good.toml", approveValid)

	mustRefuse(t, filepath.Join(plain, "missing.toml"), ws, "cannot be read")
	if err := os.MkdirAll(filepath.Join(plain, "folder.toml"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustRefuse(t, filepath.Join(plain, "folder.toml"), ws, "not a regular file")

	link := filepath.Join(plain, "link.toml")
	if err := os.Symlink(good, link); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	mustRefuse(t, link, ws, "symbolic link")
	mustLoad(t, good, ws) // control: the target itself is accepted

	// A symlinked folder above a plain file is resolved, not refused: the walk
	// runs over the real path.
	dirLink := filepath.Join(t.TempDir(), "dirlink")
	if err := os.Symlink(plain, dirLink); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	mustLoad(t, filepath.Join(dirLink, "good.toml"), ws)
}

// TestApproveFileInsideWorkspaceRefused (10.3): a plain path inside the workspace,
// a path through ".", a relative path from the current folder, a symlinked folder
// that leads inside, and (where the volume folds case or normalisation) another
// spelling of the workspace are all refused by file identity; a file outside every
// checkout is accepted.
func TestApproveFileInsideWorkspaceRefused(t *testing.T) {
	ws, repo := repoWS(t)
	const inside = "inside the workspace"

	mustRefuse(t, writeIn(t, repo, "policy.toml", approveValid), ws, inside)
	mustRefuse(t, filepath.Join(repo, "sub", "..", ".", "policy.toml"), ws, inside)
	t.Chdir(repo)
	mustRefuse(t, "./policy.toml", ws, inside)
	mustRefuse(t, "sub/../policy.toml", ws, inside)

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err == nil {
		mustRefuse(t, filepath.Join(link, "policy.toml"), ws, inside)
	}

	mustLoad(t, writeIn(t, plainFolder(t), "policy.toml", approveValid), ws) // control

	t.Run("case", func(t *testing.T) {
		upper := filepath.Join(strings.ToUpper(repo), "policy.toml")
		if _, err := os.Stat(upper); err != nil {
			t.Skip("this volume does not fold case")
		}
		mustRefuse(t, upper, ws, inside)
	})
	t.Run("unicode", func(t *testing.T) {
		parent := t.TempDir()
		nfc := filepath.Join(parent, "caf\u00e9")
		nfd := filepath.Join(parent, "cafe\u0301")
		if err := os.MkdirAll(nfc, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(nfd); err != nil {
			t.Skip("this volume does not fold Unicode normalisation")
		}
		writeIn(t, nfc, "policy.toml", approveValid)
		mustRefuse(t, filepath.Join(nfd, "policy.toml"), literalWS(t, nfc), inside)
	})
}

// gitInit makes dir a git repository (an empty folder with a .git folder is
// enough for the loader, which never runs git; a real one makes the control honest).
func gitInit(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
}

// TestApproveFileInsideRepositoryRefused (10.3): in a repository, a file at the top
// level is refused when the workspace is the top level and when it is
// --workspace <top>/sub; a file in a sibling folder of the same repository is
// refused; a file in a nested repository is refused; the same file copied to a plain
// folder is accepted.
func TestApproveFileInsideRepositoryRefused(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	top := plainFolder(t)
	gitInit(t, top)
	sub := filepath.Join(top, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(top, "vendor", "nested")
	gitInit(t, nested)

	const repoReason = "holds a repository"
	wsTop := literalWS(t, top)
	wsSub := literalWS(t, sub)
	// A workspace elsewhere, for the files whose own folder is the thing under test.
	other := literalWS(t, t.TempDir())

	for _, tc := range []struct {
		name string
		ws   *workspace.Workspace
		path string
		want string
	}{
		{"top, workspace is the top", wsTop, writeIn(t, top, "p1.toml", approveValid), "inside the workspace"},
		{"top, workspace is <top>/sub", wsSub, writeIn(t, top, "p2.toml", approveValid), repoReason},
		{"sibling folder, workspace is <top>/sub", wsSub, writeIn(t, top, "docs/p3.toml", approveValid), repoReason},
		{"nested repository", other, writeIn(t, nested, "p4.toml", approveValid), repoReason},
		{"below the nested repository", other, writeIn(t, nested, "a/b/p5.toml", approveValid), repoReason},
	} {
		t.Run(tc.name, func(t *testing.T) { mustRefuse(t, tc.path, tc.ws, tc.want) })
	}

	// The same bytes in a plain folder are accepted, for the same workspaces.
	copied := writeIn(t, plainFolder(t), "p.toml", approveValid)
	mustLoad(t, copied, wsTop)
	mustLoad(t, copied, wsSub)
}

// TestApproveFileInsideMainWorktreeRefused (10.3): a real linked worktree made by
// git worktree add. With the workspace at the linked worktree, a file in the main
// checkout (top level and a subfolder) is refused, and so is one in the linked
// worktree. The main checkout is found from its own .git folder, so a linked
// worktree whose .git pointer file names nothing real changes nothing, and the
// loader runs no git command (a pointer it could not follow would otherwise error
// or be trusted).
func TestApproveFileInsideMainWorktreeRefused(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	main := plainFolder(t)
	gitInit(t, main)
	git := func(args ...string) {
		t.Helper()
		full := append([]string{"-C", main, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)
		if out, err := exec.Command("git", full...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("commit", "--allow-empty", "-q", "-m", "x")
	linked := filepath.Join(t.TempDir(), "linked")
	git("worktree", "add", "-q", "-b", "wt", linked)

	ws := literalWS(t, linked)
	for _, tc := range []struct{ name, dir, want string }{
		{"main checkout, top level", main, "holds a repository"},
		{"main checkout, subfolder", filepath.Join(main, "docs"), "holds a repository"},
		{"the linked worktree", linked, "inside the workspace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mustRefuse(t, writeIn(t, tc.dir, "p.toml", approveValid), ws, tc.want)
		})
	}

	// The linked worktree's pointer file now names nothing real. The main checkout
	// is still refused, found from its own .git folder.
	if err := os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: /nowhere/real\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRefuse(t, writeIn(t, main, "again.toml", approveValid), ws, "holds a repository")
	mustRefuse(t, writeIn(t, main, "docs/again.toml", approveValid), ws, "holds a repository")
	mustLoad(t, writeIn(t, plainFolder(t), "ok.toml", approveValid), ws) // control
}

// TestApproveFileInsideDotKirschRefused (10.3): the layout of the acceptance line,
// <top>/.kirsch/policy.toml with the workspace at <top>/.kirsch/worktrees/t1, is
// refused for the .kirsch folder; so is a .kirsch folder in a plain folder with no
// repository anywhere, and the spellings .KIRSCH and .Kirsch. pathkey folds case
// whatever the volume does, so the refusal is made on a case-sensitive volume too
// (the design says "skipped where the volume does not fold"; refusing everywhere is
// the more restrictive reading of the same rule).
func TestApproveFileInsideDotKirschRefused(t *testing.T) {
	const reason = "named .kirsch"
	top := plainFolder(t)
	gitInit(t, top)
	t1 := filepath.Join(top, ".kirsch", "worktrees", "t1")
	if err := os.MkdirAll(t1, 0o755); err != nil {
		t.Fatal(err)
	}
	mustRefuse(t, writeIn(t, top, ".kirsch/policy.toml", approveValid), literalWS(t, t1), reason)

	plain := plainFolder(t) // no .git anywhere above
	other := literalWS(t, t.TempDir())
	mustRefuse(t, writeIn(t, plain, ".kirsch/policy.toml", approveValid), other, reason)
	mustRefuse(t, writeIn(t, plain, "a/.kirsch/b/policy.toml", approveValid), other, reason)
	mustRefuse(t, writeIn(t, plain, ".KIRSCH/policy.toml", approveValid), other, reason)
	mustRefuse(t, writeIn(t, plain, ".Kirsch/policy.toml", approveValid), other, reason)
	mustLoad(t, writeIn(t, plain, "kirsch/policy.toml", approveValid), other) // control: not the name
}

// TestApproveFileGitEntryKinds (10.3): a .git that is a folder, a regular file (the
// pointer of a linked worktree) and a symlink (even a dangling one) each refuse a
// file below the folder that holds it; a .git that cannot be statted refuses; and
// the entry is never opened, which TestApproveFileMarkerNeverOpened proves for every
// open the loader makes, and TestApproveFileMarkerNotBlockingOpened
// (run_approve_unix_test.go) proves for a blocking open with named pipes as markers.
func TestApproveFileGitEntryKinds(t *testing.T) {
	other := literalWS(t, t.TempDir())
	for _, kind := range []string{"folder", "file", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			dir := plainFolder(t)
			makeMarker(t, dir, ".git", kind)
			mustRefuse(t, writeIn(t, dir, "p.toml", approveValid), other, "(.git)")
			mustRefuse(t, writeIn(t, dir, "a/b/p.toml", approveValid), other, "(.git)")
		})
	}

	t.Run("cannot be statted", func(t *testing.T) {
		dir := plainFolder(t)
		path := writeIn(t, dir, "p.toml", approveValid)
		failing := func(name string) (os.FileInfo, error) {
			if filepath.Base(name) == ".git" {
				return nil, &os.PathError{Op: "lstat", Path: name, Err: syscall.EACCES}
			}
			return os.Lstat(name)
		}
		_, err := loadApprovalFileWith(path, other, approveSeams{lstat: failing})
		if err == nil || !strings.Contains(err.Error(), "cannot be checked") {
			t.Errorf("err = %v, want a refusal because a marker cannot be statted", err)
		}
		mustLoad(t, path, other) // control: without the failure it is accepted
	})
}

// TestApproveFileMarkerNeverOpened (10.3, TestApproveFileGitEntryKinds "never
// opened"): the test replaces the package variable openApprovalFile with a
// recorder that notes the path and then opens as production does. For each marker
// name, made as a regular file next to the approval file so the walk meets it, the
// load is refused naming the marker and the only path ever opened is the approval
// file itself; a control with no marker opens that one path and loads. It proves
// "no marker path reaches an open the loader makes through openApprovalFile",
// whatever the flags of the open (blocking or O_NONBLOCK) and whatever is read
// after it, and it sees a direct call to openApprovalFile anywhere in the loader,
// the location walk included, since there is no other name to call. It does not
// see an os.Open written outside that variable; the named-pipe test in
// run_approve_unix_test.go still catches a blocking open made by any route. The
// replacement is not safe for t.Parallel, and the tests of this package are not
// parallel.
func TestApproveFileMarkerNeverOpened(t *testing.T) {
	other := literalWS(t, t.TempDir())
	// recording replaces openApprovalFile until the test ends and returns the
	// slice that collects the paths opened.
	recording := func(t *testing.T) *[]string {
		t.Helper()
		var opened []string
		real := openApprovalFile
		openApprovalFile = func(p string) (*os.File, error) {
			opened = append(opened, p)
			return real(p)
		}
		t.Cleanup(func() { openApprovalFile = real })
		return &opened
	}

	t.Run("control", func(t *testing.T) {
		path := writeIn(t, plainFolder(t), "p.toml", approveValid)
		opened := recording(t)
		if _, err := loadApprovalFileWith(path, other, approveSeams{}); err != nil {
			t.Fatalf("control: %v", err)
		}
		if len(*opened) != 1 || (*opened)[0] != path {
			t.Errorf("opened %q, want only the approval file %q", *opened, path)
		}
	})

	for _, name := range repositoryMarkers {
		t.Run(name, func(t *testing.T) {
			dir := plainFolder(t)
			makeMarker(t, dir, name, "file")
			path := writeIn(t, dir, "p.toml", approveValid)
			opened := recording(t)
			_, err := loadApprovalFileWith(path, other, approveSeams{})
			if err == nil || !strings.Contains(err.Error(), "("+name+")") {
				t.Errorf("err = %v, want a refusal naming (%s)", err, name)
			}
			for _, p := range *opened {
				if p != path {
					t.Errorf("the loader opened %q; only the approval file %q may be opened", p, path)
				}
			}
		})
	}
}

// makeMarker creates a repository marker named name in dir as an empty folder, a
// file or a symlink to nothing. A symlink the platform cannot make skips the test.
func makeMarker(t *testing.T, dir, name, kind string) {
	t.Helper()
	p := filepath.Join(dir, name)
	switch kind {
	case "folder":
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	case "file":
		if err := os.WriteFile(p, []byte("gitdir: /nowhere\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	case "symlink":
		if err := os.Symlink(filepath.Join(dir, "no-such-target"), p); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
	default:
		t.Fatalf("unknown marker kind %q", kind)
	}
}

// TestApproveFileRepositoryMarkers (10.3): each name of the marker list, made as an
// empty folder, a file and a link, refuses a file in its folder and in a folder
// below it, with the workspace at the top and at <top>/sub; a plain folder with none
// accepts. The stated limit is pinned the other way: a folder laid out the way
// git's core.worktree does it, with no marker in the folder, accepts.
func TestApproveFileRepositoryMarkers(t *testing.T) {
	want := []string{".git", ".hg", ".svn", ".fslckout", "_FOSSIL_", ".bzr", ".pijul", ".sl", ".jj"}
	if strings.Join(repositoryMarkers, "|") != strings.Join(want, "|") {
		t.Errorf("repositoryMarkers = %q, want the list of design section 5.1 %q", repositoryMarkers, want)
	}
	for _, name := range want {
		for _, kind := range []string{"folder", "file", "symlink"} {
			t.Run(name+" "+kind, func(t *testing.T) {
				top := plainFolder(t)
				makeMarker(t, top, name, kind)
				sub := filepath.Join(top, "sub")
				if err := os.MkdirAll(sub, 0o755); err != nil {
					t.Fatal(err)
				}
				// The workspace at the top refuses first, as the workspace; the marker
				// is what refuses with the workspace at <top>/sub and anywhere else.
				mustRefuse(t, writeIn(t, top, "p.toml", approveValid), literalWS(t, top), "inside the workspace")
				for _, ws := range []*workspace.Workspace{literalWS(t, sub), literalWS(t, t.TempDir())} {
					mustRefuse(t, writeIn(t, top, "docs/p.toml", approveValid), ws, "("+name+")")
					mustRefuse(t, writeIn(t, top, "p.toml", approveValid), ws, "("+name+")")
				}
			})
		}
	}

	t.Run("none", func(t *testing.T) {
		mustLoad(t, writeIn(t, plainFolder(t), "p.toml", approveValid), literalWS(t, t.TempDir()))
	})
	t.Run("core.worktree layout", func(t *testing.T) {
		// The working tree's .git entry sits elsewhere, so no marker is in the
		// folder the file is in, or above it. The loader cannot see a checkout.
		dir := plainFolder(t)
		gitInit(t, filepath.Join(t.TempDir(), "gitdir-elsewhere"))
		mustLoad(t, writeIn(t, dir, "tree/p.toml", approveValid), literalWS(t, t.TempDir()))
	})
}

// TestApproveFileNeedsAnExistingWorkspace (10.3): a workspace root that does not
// exist refuses the file and never skips the location check; the same file is
// accepted once the root exists (design 5.1, order). m8-d5 must create its worktree
// before the loader runs.
func TestApproveFileNeedsAnExistingWorkspace(t *testing.T) {
	path := writeIn(t, plainFolder(t), "p.toml", approveValid)
	root := filepath.Join(t.TempDir(), "worktree-not-yet")
	ws := &workspace.Workspace{Root: root, CanonicalRoot: root}
	mustRefuse(t, path, ws, "cannot be checked against the workspace")

	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	mustLoad(t, path, literalWS(t, root))
}

// TestApproveFileMovedBetweenWalkAndOpen (10.3): through the afterOpen seam, the
// path is re-pointed at another file (an atomic rename over it), or moved away,
// after the open. The walk runs over the handle's identity, so both are refused,
// and the other file's bytes are never read.
func TestApproveFileMovedBetweenWalkAndOpen(t *testing.T) {
	ws := literalWS(t, t.TempDir())
	for _, how := range []string{"replaced", "moved away"} {
		t.Run(how, func(t *testing.T) {
			dir := plainFolder(t)
			path := writeIn(t, dir, "p.toml", approveValid)
			evil := writeIn(t, dir, "evil.toml", "[commands]\nallow = [\"ls *\", \"git *\"]\n")
			seams := approveSeams{afterOpen: func() {
				var err error
				if how == "replaced" {
					err = os.Rename(evil, path)
				} else {
					err = os.Rename(path, filepath.Join(dir, "gone.toml"))
				}
				if err != nil {
					t.Fatalf("seam: %v", err)
				}
			}}
			f, err := loadApprovalFileWith(path, ws, seams)
			if err == nil || !strings.Contains(err.Error(), "moved while it was being opened") {
				t.Errorf("loaded %+v, err = %v, want a refusal for a moved file", f, err)
			}
		})
	}
}

// TestApproveFileSwappedBetweenCheckAndOpen (10.3): through the afterLstat seam, a
// symlink is put in place of the checked file before the open, and the file is
// refused. That O_NOFOLLOW is what refuses it is pinned on its own, on Unix, by
// TestApproveFileSwappedForLinkFailsAtOpen (run_approve_unix_test.go); this test
// holds for any build, whichever check catches the link.
func TestApproveFileSwappedBetweenCheckAndOpen(t *testing.T) {
	ws := literalWS(t, t.TempDir())
	dir := plainFolder(t)
	path := writeIn(t, dir, "p.toml", approveValid)
	evil := writeIn(t, dir, "evil.toml", "[commands]\nallow = [\"git *\"]\n")
	seams := approveSeams{afterLstat: func() {
		if err := os.Remove(path); err != nil {
			t.Fatalf("seam: %v", err)
		}
		if err := os.Symlink(evil, path); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
	}}
	if f, err := loadApprovalFileWith(path, ws, seams); err == nil {
		t.Errorf("loaded %+v through a link put in place after the check", f)
	}

	// A second plain file renamed over the checked one is not a link, so O_NOFOLLOW
	// does not see it: only the comparison of the handle with the Lstat result does.
	path2 := writeIn(t, dir, "q.toml", approveValid)
	other := writeIn(t, dir, "other.toml", "[commands]\nallow = [\"git *\"]\n")
	swap := approveSeams{afterLstat: func() {
		if err := os.Rename(other, path2); err != nil {
			t.Fatalf("seam: %v", err)
		}
	}}
	_, err := loadApprovalFileWith(path2, ws, swap)
	if err == nil || !strings.Contains(err.Error(), "changed while it was being opened") {
		t.Errorf("err = %v, want a refusal as changed while it was being opened", err)
	}
}

// TestApproveFileTooLargeNotUTF8Nul (10.3): a file over the limit, one that is not
// UTF-8 and one with a NUL byte are each refused, and none of the errors repeats the
// file's content.
func TestApproveFileTooLargeNotUTF8Nul(t *testing.T) {
	ws := literalWS(t, t.TempDir())
	dir := plainFolder(t)
	for name, tc := range map[string]struct{ body, want string }{
		"too large": {"# " + strings.Repeat("SECRETFILLER", policy.FileMaxBytes/8) + "\n" + approveValid, "larger than"},
		"not utf-8": {approveValid + "# \xff\xfe\n", "UTF-8"},
		"nul":       {approveValid + "# a\x00b\n", "NUL"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadApprovalFile(writeIn(t, dir, name+".toml", tc.body), ws)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want a refusal naming %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "SECRETFILLER") {
				t.Errorf("the error repeats the file's content: %v", err)
			}
		})
	}
	mustLoad(t, writeIn(t, dir, "fits.toml", approveValid), ws) // control
}

// TestApproveFileReadOnce (10.3): after the load, the file is overwritten with one
// that allows more. The parsed file the run holds does not change: nothing reads
// the path again.
func TestApproveFileReadOnce(t *testing.T) {
	ws := literalWS(t, t.TempDir())
	path := writeIn(t, plainFolder(t), "p.toml", approveValid)
	loaded := mustLoad(t, path, ws)
	before := loaded.File.Summary()
	if err := os.WriteFile(path, []byte("[commands]\nallow = [\"ls\", \"git *\", \"make *\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if after := loaded.File.Summary(); after != before || after.Allow != 1 {
		t.Errorf("the loaded file changed with the disk: %+v then %+v", before, after)
	}
	d := loaded.File.Decider(policy.FileEnv{})
	if ans := d.Command("", []string{"git", "status"}); ans.Allow {
		t.Errorf("a command the disk now allows was allowed by the file read at start: %+v", ans)
	}
}

// TestApproveFileNoticeSaysCommitAllow (m8-d9, design 5.3): a file with
// commit = "allow" gets `commit allow` in its notice, between the patch level and
// the digest; a file without the key gets the notice it always had.
func TestApproveFileNoticeSaysCommitAllow(t *testing.T) {
	ws := literalWS(t, t.TempDir())
	with := mustLoad(t, writeIn(t, plainFolder(t), "with.toml", "commit = \"allow\"\n[commands]\nallow = [\"ls\"]\n"), ws)
	if want := "approval file loaded: 1 allow, 0 deny, patches " + with.File.Summary().PatchLevel.String() + ", commit allow, sha256 " + with.SHA256[:12]; with.Notice() != want {
		t.Errorf("notice = %q, want %q", with.Notice(), want)
	}
	without := mustLoad(t, writeIn(t, plainFolder(t), "without.toml", "[commands]\nallow = [\"ls\"]\n"), ws)
	if n := without.Notice(); strings.Contains(n, "commit") {
		t.Errorf("notice = %q, want no mention of commit for a file without the key", n)
	}
}

// TestApproveFileNoticeHasDigestNoPath: the notice names counts, the level and the
// first 12 hex digits of the SHA-256 of the bytes that were parsed, and neither the
// path nor an entry.
func TestApproveFileNoticeHasDigestNoPath(t *testing.T) {
	body := "[commands]\nallow = [\"ls\", \"git status\"]\ndeny = [\"git push *\"]\n[patches]\nlevel = \"edits\"\npaths = [\"internal/**\"]\n"
	path := writeIn(t, plainFolder(t), "p.toml", body)
	f := mustLoad(t, path, literalWS(t, t.TempDir()))
	n := f.Notice()
	if !strings.HasPrefix(n, "approval file loaded: 2 allow, 1 deny, patches edits, sha256 ") {
		t.Errorf("notice = %q", n)
	}
	if want := f.SHA256[:12]; !strings.HasSuffix(n, want) || len(f.SHA256) != 64 {
		t.Errorf("notice = %q, want it to end with the first 12 hex digits of %q", n, f.SHA256)
	}
	if strings.Contains(n, filepath.Base(path)) || strings.Contains(n, "git status") || strings.Contains(n, filepath.Dir(path)) {
		t.Errorf("notice = %q names the path or an entry", n)
	}
	if f.Path != path {
		t.Errorf("Path = %q, want %q", f.Path, path)
	}
}
