package workspace

// Tests of the git side of --worktree (m8-d5 step A, design note section 9, tests
// 1 to 13). Every repository lives in t.TempDir with a hermetic git environment
// (global and system config at files in a temp folder, HOME in another), the way
// internal/app's checkpoint helpers do it. Hooks planted here write marker files
// under t.TempDir. The note marks git behaviour as documented, not run; these tests
// turn it into observed behaviour, and a test that finds git doing something else
// says so in its failure message.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var errWtStop = errors.New("stop here")

// wtEvents are the three hook events a create can fire (design note 5.1).
var wtEvents = []string{"post-checkout", "reference-transaction", "post-index-change"}

// wtExpectedFlags is the flag list of 5.1, written out in full and independently of
// worktreeFlags, so removing a layer from the code fails the tests that compare
// against it.
func wtExpectedFlags() []string {
	return []string{
		"--no-optional-locks",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "hook.post-checkout.enabled=false",
		"-c", "hook.reference-transaction.enabled=false",
		"-c", "hook.post-index-change.enabled=false",
	}
}

// wtUnsetenv unsets name for the test and restores it afterwards.
func wtUnsetenv(t *testing.T, name string) {
	t.Helper()
	if old, ok := os.LookupEnv(name); ok {
		t.Cleanup(func() { _ = os.Setenv(name, old) })
	}
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
}

// wtHermetic makes git's configuration hermetic for the test: global and system
// config are files in a temp folder, HOME and XDG_CONFIG_HOME are temp folders, and
// no GIT_ variable of the machine reaches the process (so the plain Workspace
// helpers, which do not filter the environment, see a clean one). The test is
// skipped when git is not installed.
func wtHermetic(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(strings.ToUpper(name), "GIT_") {
			wtUnsetenv(t, name)
		}
	}
	cfg := t.TempDir()
	global := filepath.Join(cfg, "global.gitconfig")
	system := filepath.Join(cfg, "system.gitconfig")
	for _, f := range []string{global, system} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_SYSTEM", system)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

// wtGuard panics when dir is not inside the temp folder, so a test can never run
// git against the real repository.
func wtGuard(dir string) {
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		panic(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || !strings.HasPrefix(real+string(os.PathSeparator), tmp+string(os.PathSeparator)) {
		panic("a test tried to run git outside a temporary folder: " + dir)
	}
}

// wtGitRaw runs plain git in dir (not through the worktree helper) with an
// identity, and returns its combined output and error. The environment is
// worktreeEnv's, so a polluted test environment cannot steer the setup calls.
func wtGitRaw(dir string, args ...string) (string, error) {
	wtGuard(dir)
	full := append([]string{
		"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com",
		"-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always",
	}, args...)
	cmd := exec.Command("git", full...) // #nosec G204 -- a test, literal binary
	cmd.Env = worktreeEnv(os.Environ())
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// wtGit is wtGitRaw failing the test on an error, returning trimmed output.
func wtGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := wtGitRaw(dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(out)
}

// wtGitCode runs git and returns its output and exit code (-1 when it did not run).
func wtGitCode(dir string, args ...string) (string, int) {
	out, err := wtGitRaw(dir, args...)
	if err == nil {
		return strings.TrimSpace(out), 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return strings.TrimSpace(out), exit.ExitCode()
	}
	return err.Error(), -1
}

// wtReal resolves symlinks, so a temp folder under a linked path is the path git
// and the workspace will report.
func wtReal(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// wtWrite writes a file, making its folder.
func wtWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

type wtOpts struct {
	noIgnore bool // leave out the .gitignore line for .kirsch/worktrees
	noCommit bool // an empty repository
	spaced   bool // the root's folder name holds a space
}

// wtNewRepo makes a repository on branch main with a.go, sub/b.txt and, unless
// asked not to, a .gitignore holding /.kirsch/worktrees/. It returns the resolved
// root (a folder named "dir with space" inside the temp folder when asked).
func wtNewRepo(t *testing.T, o wtOpts) string {
	t.Helper()
	wtHermetic(t)
	root := wtReal(t, t.TempDir())
	if o.spaced {
		root = filepath.Join(root, "dir with space")
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wtGit(t, root, "init", "-q", "-b", "main")
	if o.noCommit {
		return root
	}
	wtWrite(t, filepath.Join(root, "a.go"), "package a\n")
	wtWrite(t, filepath.Join(root, "sub", "b.txt"), "b\n")
	if !o.noIgnore {
		wtWrite(t, filepath.Join(root, ".gitignore"), "/.kirsch/worktrees/\n")
	}
	wtGit(t, root, "add", "-A")
	wtGit(t, root, "commit", "-q", "-m", "init")
	return root
}

// wtOpen runs openWorktree for the repository at root.
func wtOpen(t *testing.T, root, name string, mode WorktreeMode, seam *worktreeSeam) (*WorktreeResult, error) {
	t.Helper()
	ws, err := newWorkspace(root, true)
	if err != nil {
		t.Fatal(err)
	}
	return openWorktree(context.Background(), ws, name, mode, seam)
}

// wtMustOpen is wtOpen failing the test on an error.
func wtMustOpen(t *testing.T, root, name string) *WorktreeResult {
	t.Helper()
	res, err := wtOpen(t, root, name, ModeCreateOrReuse, nil)
	if err != nil {
		t.Fatalf("OpenWorktree %s: %v", name, err)
	}
	return res
}

// wtCheck asserts err is a *WorktreeError with the check, and returns it.
func wtCheck(t *testing.T, err error, check string) *WorktreeError {
	t.Helper()
	var we *WorktreeError
	if !errors.As(err, &we) {
		t.Fatalf("error = %v, want a *WorktreeError with check %q", err, check)
	}
	if we.Check != check {
		t.Fatalf("check = %q (%s), want %q", we.Check, we.Msg, check)
	}
	return we
}

// wtRecorder collects every git call of an OpenWorktree.
type wtRecorder struct{ calls []worktreeCall }

func (r *wtRecorder) seam() *worktreeSeam {
	return &worktreeSeam{record: func(c worktreeCall) { r.calls = append(r.calls, c) }}
}

// wtCmd returns a recorded call's git command: its arguments after the flag list
// and any --git-dir or --work-tree pin.
func wtCmd(c worktreeCall) []string {
	args := c.Args
	if n := len(worktreeFlags()); len(args) >= n {
		args = args[n:]
	}
	for len(args) > 0 && (strings.HasPrefix(args[0], "--git-dir=") || strings.HasPrefix(args[0], "--work-tree=")) {
		args = args[1:]
	}
	return args
}

// wtIsRead reports whether a command is one of the reads the design allows before
// the writes of create: none of them writes a ref, the index or the tree.
func wtIsRead(cmd []string) bool {
	if len(cmd) == 0 {
		return false
	}
	switch cmd[0] {
	case "rev-parse", "config", "check-ignore", "ls-tree", "ls-files", "status", "symbolic-ref":
		return true
	case "worktree":
		return len(cmd) > 1 && cmd[1] == "list"
	}
	return false
}

// wtWrites counts the recorded calls that are not reads.
func wtWrites(calls []worktreeCall) int {
	n := 0
	for _, c := range calls {
		if !wtIsRead(wtCmd(c)) {
			n++
		}
	}
	return n
}

// wtAssertNothingCreated checks that a refused start left no folder, branch or
// registration behind.
func wtAssertNothingCreated(t *testing.T, root string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(root, ".kirsch")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(".kirsch exists after a refusal (err %v)", err)
	}
	if out := wtGit(t, root, "branch", "--list", "kirsch/*"); out != "" {
		t.Errorf("a kirsch branch exists after a refusal: %q", out)
	}
	if out := wtGit(t, root, "worktree", "list", "--porcelain"); strings.Count(out, "worktree ") != 1 {
		t.Errorf("a worktree is registered after a refusal:\n%s", out)
	}
}

// wtGitDirOf reads the git directory a linked worktree's .git file names.
func wtGitDirOf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(path, ".git")) // #nosec G304 -- a path under a test temp dir
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(b))
	dir, ok := strings.CutPrefix(line, "gitdir: ")
	if !ok {
		t.Fatalf(".git file = %q, want a gitdir pointer", line)
	}
	return dir
}

// wtPlantHooks writes a hook of each event into hooksDir; each appends a line to
// its own marker file in markerDir when it runs.
func wtPlantHooks(t *testing.T, hooksDir, markerDir string) {
	t.Helper()
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, e := range wtEvents {
		script := "#!/bin/sh\necho fired >> '" + filepath.Join(markerDir, e) + "'\nexit 0\n"
		if err := os.WriteFile(filepath.Join(hooksDir, e), []byte(script), 0o755); err != nil { // #nosec G306 -- a test hook must be executable
			t.Fatal(err)
		}
	}
}

// wtMarker reports whether the hook of event ran.
func wtMarker(markerDir, event string) bool {
	_, err := os.Stat(filepath.Join(markerDir, event))
	return err == nil
}

// wtArmedEvents runs a plain git call for each event with its hook planted, and
// reports which events fire a hook on this git. A create that "runs no hook" for an
// event that does not fire here would prove nothing, so the test counts only these.
func wtArmedEvents(t *testing.T) map[string]bool {
	t.Helper()
	armed := map[string]bool{}

	// post-checkout: a plain worktree add checks out.
	root := wtNewRepo(t, wtOpts{})
	marks := t.TempDir()
	wtPlantHooks(t, filepath.Join(root, ".git", "hooks"), marks)
	wtGit(t, root, "worktree", "add", "-q", filepath.Join(wtReal(t, t.TempDir()), "plain"), "-b", "plain")
	armed["post-checkout"] = wtMarker(marks, "post-checkout")

	// reference-transaction: a plain branch is a ref update.
	root = wtNewRepo(t, wtOpts{})
	marks = t.TempDir()
	wtPlantHooks(t, filepath.Join(root, ".git", "hooks"), marks)
	wtGit(t, root, "branch", "x")
	armed["reference-transaction"] = wtMarker(marks, "reference-transaction")

	// post-index-change: a plain read-tree -u in a --no-checkout worktree writes the index.
	root = wtNewRepo(t, wtOpts{})
	marks = t.TempDir()
	wt := filepath.Join(wtReal(t, t.TempDir()), "bare")
	wtGit(t, root, "worktree", "add", "-q", "--no-checkout", wt, "-b", "y")
	wtPlantHooks(t, filepath.Join(root, ".git", "hooks"), marks)
	wtGit(t, wt, "read-tree", "-m", "-u", "HEAD")
	armed["post-index-change"] = wtMarker(marks, "post-index-change")
	return armed
}

// wtDropFlag returns an argv rewriter that removes every occurrence of arg.
func wtDropFlag(arg string) func([]string) []string {
	return func(args []string) []string {
		out := make([]string, 0, len(args))
		for _, a := range args {
			if a != arg {
				out = append(out, a)
			}
		}
		return out
	}
}

// wtDropConfig returns an argv rewriter that removes the pair "-c <key>=..." for
// the given key.
func wtDropConfig(key string) func([]string) []string {
	return func(args []string) []string {
		out := make([]string, 0, len(args))
		for i := 0; i < len(args); i++ {
			if args[i] == "-c" && i+1 < len(args) && strings.HasPrefix(args[i+1], key+"=") {
				i++
				continue
			}
			out = append(out, args[i])
		}
		return out
	}
}

// TestWorktreeNameRules is design test 1: the allowlist of 2.1 and the reserved
// words of 2.2, each refusal next to the near miss that passes.
func TestWorktreeNameRules(t *testing.T) {
	long40 := strings.Repeat("a", 40)
	cases := []struct {
		name string
		ok   bool
	}{
		// controls and near misses that pass
		{"t1", true},
		{"a-b_c", true},
		{long40, true},
		{"a", true},
		{"0", true},
		{"9a", true},
		{"t-1", true},
		{"mainx", true},
		{"headx", true},
		{"autos", true},
		{"a_", true},
		{"a-", true},
		{"wt-20261230-153045-ab12", true},
		// refusals
		{"", false},
		{"..", false},
		{".", false},
		{"a/b", false},
		{`a\b`, false},
		{".a", false},
		{"-a", false},
		{"_a", false},
		{"a.b", false},
		{"a b", false},
		{"A", false},
		{"Ab", false},
		{long40 + "a", false},
		{"é", false},
		{"tést", false},
		{"a\x00b", false},
		{"a\nb", false},
		{"t1\n", false},
		{"foo.lock", false},
		{"a:b", false},
		{"a~b", false},
		{"a^b", false},
		{"a*b", false},
		{"a@{b", false},
		{"HEAD", false},
		{"Main", false},
		// the reserved words
		{"auto", false},
		{"head", false},
		{"main", false},
		{"master", false},
		{"develop", false},
		{"development", false},
		{"staging", false},
		{"true", false},
		{"false", false},
	}
	if len(cases) < 30 {
		t.Fatalf("the table has %d names, want 30 or more", len(cases))
	}
	for _, c := range cases {
		err := ValidateWorktreeName(c.name)
		if c.ok && err != nil {
			t.Errorf("ValidateWorktreeName(%q) = %v, want ok", c.name, err)
		}
		if !c.ok {
			if err == nil {
				t.Errorf("ValidateWorktreeName(%q) passed, want a refusal", c.name)
				continue
			}
			var we *WorktreeError
			if !errors.As(err, &we) || we.Check != CheckName {
				t.Errorf("ValidateWorktreeName(%q) = %v, want a CheckName refusal", c.name, err)
			}
			if strings.ContainsAny(err.Error(), "\x00\n\x1b") {
				t.Errorf("the refusal for %q carries a control character: %q", c.name, err.Error())
			}
		}
	}

	// The name rule runs before any file or git call: no workspace is needed to refuse.
	if _, err := OpenWorktree(context.Background(), nil, "Bad Name", ModeCreateOrReuse); err == nil {
		t.Error("OpenWorktree accepted a bad name")
	} else {
		wtCheck(t, err, CheckName)
	}

	// A generated name is valid and has the documented shape.
	n, err := GenerateWorktreeName(time.Date(2026, 12, 30, 15, 30, 45, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if verr := ValidateWorktreeName(n); verr != nil {
		t.Errorf("generated name %q is not valid: %v", n, verr)
	}
	if !strings.HasPrefix(n, "wt-20261230-153045-") || len(n) != 23 {
		t.Errorf("generated name = %q, want wt-20261230-153045-<4 hex>", n)
	}
}

// TestWorktreeCleanGitMessage: git's text is cut to one line, stripped of control
// characters, and never names an absolute path.
func TestWorktreeCleanGitMessage(t *testing.T) {
	got := cleanGitMessage("fatal: not a git repository: '/srv/other/repo/.git'\nhint: second line\n")
	if strings.Contains(got, "/srv") || !strings.Contains(got, "<path>") || strings.Contains(got, "hint") {
		t.Errorf("cleanGitMessage = %q, want one line with the path replaced", got)
	}
	if got := cleanGitMessage("\x1b[31mred\x1b[0m text\x07"); strings.ContainsAny(got, "\x1b\x07") {
		t.Errorf("cleanGitMessage kept a control character: %q", got)
	}
	long := cleanGitMessage(strings.Repeat("word ", 200))
	if n := utf8.RuneCountInString(long); n > maxGitNoteRunes+3 {
		t.Errorf("cleanGitMessage is %d runes, want at most %d", n, maxGitNoteRunes+3)
	}
	if cleanGitMessage("") != "" {
		t.Error("cleanGitMessage of nothing should be empty")
	}
}

// TestWorktreeCleanGitMessageKnownPaths: a path this start knows is replaced whole,
// so a folder name with a space in it leaves nothing behind.
func TestWorktreeCleanGitMessageKnownPaths(t *testing.T) {
	raw := "fatal: '/srv/a b/repo/.git' is not what was asked for"
	// Control: the field-by-field pass alone cannot see where a spaced path ends.
	if got := cleanGitMessage(raw); !strings.Contains(got, "b/repo") {
		t.Fatalf("control: without known paths the message is %q; the leak this test guards against did not show", got)
	}
	got := cleanGitMessage(raw, "/srv/a b/repo", "/srv/a b/repo/.git")
	if strings.Contains(got, "srv") || strings.Contains(got, "b/repo") || !strings.Contains(got, "<path>") {
		t.Errorf("cleanGitMessage with known paths = %q, want the whole path replaced", got)
	}
	// Order does not matter: the longer path goes first, so no tail of it is left.
	if got := cleanGitMessage(raw, "/srv/a b/repo/.git", "/srv/a b/repo"); strings.Contains(got, ".git") {
		t.Errorf("a known path was replaced short: %q", got)
	}
	// A bare separator is never taken as a path: it would shred the message.
	if got := cleanGitMessage("fatal: a/b is odd", "/", ""); got != "fatal: a/b is odd" {
		t.Errorf("a bare separator changed the message: %q", got)
	}
}

// TestWorktreeRefusalHidesSpacedRoot: a failed git call whose message names the
// main root, in a root whose folder name holds a space, reaches the refusal with
// none of the path. The seam points the worktree add at the existing main root, so
// git says "'<root>' already exists".
func TestWorktreeRefusalHidesSpacedRoot(t *testing.T) {
	root := wtNewRepo(t, wtOpts{spaced: true})
	target := filepath.Join(root, ".kirsch", "worktrees", "t1")
	seam := &worktreeSeam{argv: func(args []string) []string {
		out := slices.Clone(args)
		for i, a := range out {
			if a == target {
				out[i] = root
			}
		}
		return out
	}}
	_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, seam)
	we := wtCheck(t, err, CheckGit)
	if !strings.Contains(we.Msg, "already exists") {
		t.Fatalf("message = %q, want git's \"already exists\" (the seam did not steer the call)", we.Msg)
	}
	if strings.Contains(we.Msg, "space") || strings.Contains(we.Msg, "dir with") || strings.Contains(we.Msg, root) {
		t.Errorf("the refusal leaks part of the root: %q", we.Msg)
	}
	if !strings.Contains(we.Msg, "<path>") {
		t.Errorf("the refusal does not show the path replaced: %q", we.Msg)
	}
}

// TestWorktreeAddFailureNamesTheBranch: when the worktree add call itself fails,
// the refusal says the branch (and perhaps a registration) may remain, and nothing
// is cleaned up. The seam adds an option git does not know, so the call fails.
func TestWorktreeAddFailureNamesTheBranch(t *testing.T) {
	root := wtNewRepo(t, wtOpts{})
	rec := &wtRecorder{}
	seam := rec.seam()
	seam.argv = func(args []string) []string {
		if slices.Contains(args, "worktree") && slices.Contains(args, "add") {
			return append(args, "--no-such-option")
		}
		return args
	}
	_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, seam)
	we := wtCheck(t, err, CheckGit)
	for _, want := range []string{"git worktree failed", "may have made the branch kirsch/t1", ".kirsch/worktrees/t1", "removed nothing"} {
		if !strings.Contains(we.Msg, want) {
			t.Errorf("message %q lacks %q", we.Msg, want)
		}
	}
	// No clean-up ran: the last call is the failed add, and nothing removes or prunes.
	for _, c := range rec.calls {
		cmd := wtCmd(c)
		if cmd[0] == "branch" || cmd[0] == "update-ref" || (cmd[0] == "worktree" && len(cmd) > 1 && (cmd[1] == "remove" || cmd[1] == "prune")) {
			t.Errorf("a clean-up call ran: %v", cmd)
		}
	}
	if last := wtCmd(rec.calls[len(rec.calls)-1]); len(last) < 2 || last[0] != "worktree" || last[1] != "add" {
		t.Errorf("the last call was %v, want the failed worktree add", last)
	}
	// Control: a failure of an earlier read does not carry the sentence.
	root2 := wtNewRepo(t, wtOpts{})
	wtGit(t, root2, "branch", "kirsch/t1")
	_, err = wtOpen(t, root2, "t1", ModeCreateOrReuse, nil)
	we2 := wtCheck(t, err, CheckBranchExists)
	if strings.Contains(we2.Msg, "may have made") {
		t.Errorf("a refusal before the add carries the add-failure sentence: %q", we2.Msg)
	}
}

// TestWorktreeCreateNew is design test 2.
func TestWorktreeCreateNew(t *testing.T) {
	root := wtNewRepo(t, wtOpts{})
	mainHead := wtGit(t, root, "rev-parse", "HEAD")
	wtWrite(t, filepath.Join(root, "dirty.txt"), "uncommitted\n")
	statusBefore := wtGit(t, root, "status", "--porcelain")
	branchBefore := wtGit(t, root, "rev-parse", "--abbrev-ref", "HEAD")

	res := wtMustOpen(t, root, "t1")
	if !res.Created || res.Name != "t1" || res.Branch != "kirsch/t1" || res.RelPath != ".kirsch/worktrees/t1" {
		t.Errorf("result = %+v", res)
	}
	if want := filepath.Join(root, ".kirsch", "worktrees", "t1"); res.Path != want {
		t.Errorf("Path = %q, want %q", res.Path, want)
	}
	if res.Base != mainHead {
		t.Errorf("Base = %q, want the main HEAD %q", res.Base, mainHead)
	}
	if res.MainDirty != 1 {
		t.Errorf("MainDirty = %d, want 1 (the untracked file)", res.MainDirty)
	}

	// Registered, on the branch, at the base.
	list := wtGit(t, root, "worktree", "list", "--porcelain")
	if !strings.Contains(list, "worktree "+res.Path) || !strings.Contains(list, "branch refs/heads/kirsch/t1") {
		t.Errorf("worktree list does not show the worktree on kirsch/t1:\n%s", list)
	}
	if got := wtGit(t, root, "rev-parse", "refs/heads/kirsch/t1"); got != mainHead {
		t.Errorf("kirsch/t1 = %s, want the base %s", got, mainHead)
	}
	if got := wtGit(t, res.Path, "rev-parse", "HEAD"); got != mainHead {
		t.Errorf("worktree HEAD = %s, want %s", got, mainHead)
	}
	if got := wtGit(t, res.Path, "rev-parse", "--abbrev-ref", "HEAD"); got != "kirsch/t1" {
		t.Errorf("worktree branch = %q", got)
	}

	// Observed: read-tree -m -u fills the empty index and the tree (design note 3.2, U14).
	for rel, want := range map[string]string{"a.go": "package a\n", "sub/b.txt": "b\n"} {
		b, err := os.ReadFile(filepath.Join(res.Path, filepath.FromSlash(rel))) // #nosec G304 -- a path under a test temp dir
		if err != nil || string(b) != want {
			t.Fatalf("file %s in the worktree = %q, %v, want %q: read-tree -m -u did not fill the tree, "+
				"which contradicts the design note (U14: stop and report)", rel, b, err, want)
		}
	}
	if got := wtGit(t, res.Path, "status", "--porcelain"); got != "" {
		t.Errorf("worktree status = %q, want empty", got)
	}
	if _, err := os.Stat(filepath.Join(res.Path, "dirty.txt")); err == nil {
		t.Error("the uncommitted file of the main checkout is in the worktree")
	}

	// Control: the main checkout is as it was.
	if got := wtGit(t, root, "rev-parse", "HEAD"); got != mainHead {
		t.Errorf("main HEAD moved to %s", got)
	}
	if got := wtGit(t, root, "rev-parse", "--abbrev-ref", "HEAD"); got != branchBefore {
		t.Errorf("main branch changed to %q", got)
	}
	if got := wtGit(t, root, "status", "--porcelain"); got != statusBefore {
		t.Errorf("main status changed:\n%s\nwas:\n%s", got, statusBefore)
	}

	// OBSERVED (design note section 4): on this git, core.sparseCheckout in the
	// shared config plus the main checkout's info/sparse-checkout file makes the new
	// worktree sparse too, with the same patterns, so the model sees a partial tree.
	// The test pins what is observed so a git that changes it fails here.
	t.Run("a sparse main checkout gives a sparse worktree with the same patterns", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		wtGit(t, root, "config", "core.sparseCheckout", "true")
		wtWrite(t, filepath.Join(root, ".git", "info", "sparse-checkout"), "/a.go\n")
		res := wtMustOpen(t, root, "t1")
		_, aErr := os.Stat(filepath.Join(res.Path, "a.go"))
		_, bErr := os.Stat(filepath.Join(res.Path, "sub", "b.txt"))
		t.Logf("OBSERVED: sparse main checkout (pattern /a.go): worktree holds a.go = %v, sub/b.txt = %v; worktree status = %q",
			aErr == nil, bErr == nil, wtGit(t, res.Path, "status", "--porcelain"))
		if aErr != nil || !errors.Is(bErr, fs.ErrNotExist) {
			t.Errorf("a.go present = %v, sub/b.txt error = %v: the worktree no longer inherits the sparse patterns on this git", aErr == nil, bErr)
		}
		if got := wtGit(t, res.Path, "status", "--porcelain"); got != "" {
			t.Errorf("status of the sparse worktree = %q, want empty", got)
		}
		// The worktree is complete for reuse: its index lists every tracked file.
		if again, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil); err != nil || again.Created {
			t.Errorf("a sparse worktree was refused on reuse: %v", err)
		}
	})

	t.Run("submodule.recurse does not start a submodule update", func(t *testing.T) {
		// A repository to be the submodule, then the main repository with it added.
		subRepo := wtNewRepo(t, wtOpts{noIgnore: true})
		build := func(t *testing.T) string {
			t.Helper()
			root := wtNewRepo(t, wtOpts{})
			wtGit(t, root, "submodule", "add", "-q", subRepo, "libsub")
			wtGit(t, root, "commit", "-q", "-m", "add submodule")
			wtGit(t, root, "config", "submodule.recurse", "true")
			return root
		}
		root := build(t)
		rec := &wtRecorder{}
		res, err := wtOpen(t, root, "t1", ModeCreateOrReuse, rec.seam())
		if err != nil {
			t.Fatalf("create with submodule.recurse=true and a submodule: %v", err)
		}
		entries, rerr := os.ReadDir(filepath.Join(res.Path, "libsub"))
		if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			t.Fatal(rerr)
		}
		if len(entries) != 0 {
			t.Errorf("the submodule folder in the worktree holds %d entries, want none", len(entries))
		}
		if _, err := os.Stat(filepath.Join(wtGitDirOf(t, res.Path), "modules")); err == nil {
			t.Error("a modules folder exists under the worktree's git directory: a submodule was set up")
		}
		var readTree []string
		for _, c := range rec.calls {
			if cmd := wtCmd(c); len(cmd) > 0 && cmd[0] == "read-tree" {
				readTree = cmd
			}
		}
		if !slices.Contains(readTree, "--no-recurse-submodules") {
			t.Errorf("the read-tree call %v lacks --no-recurse-submodules", readTree)
		}

		// Recorded, not asserted: what the same call does without the flag.
		root2 := build(t)
		res2, err2 := wtOpen(t, root2, "t1", ModeCreateOrReuse, &worktreeSeam{argv: wtDropFlag("--no-recurse-submodules")})
		if err2 != nil {
			t.Logf("OBSERVED without --no-recurse-submodules: create failed: %v", err2)
		} else {
			entries2, _ := os.ReadDir(filepath.Join(res2.Path, "libsub"))
			_, modErr := os.Stat(filepath.Join(wtGitDirOf(t, res2.Path), "modules"))
			t.Logf("OBSERVED without --no-recurse-submodules: create worked; libsub holds %d entries; modules folder present: %v",
				len(entries2), modErr == nil)
		}
	})
}

// TestWorktreeCreateRunsNoHook is design test 3: no hook of the three events runs
// during create, with hooks in the hooks folder and with core.hooksPath at a tracked
// folder; each event's hook is shown armed by a plain git call first.
func TestWorktreeCreateRunsNoHook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the planted hooks are shell scripts")
	}
	armed := wtArmedEvents(t)
	for _, e := range wtEvents {
		if !armed[e] {
			t.Logf("NOT ARMED: the %s hook does not fire for a plain git call on this git, so it is not counted as covered", e)
		} else {
			t.Logf("armed: the %s hook fires for a plain git call", e)
		}
	}
	assertNone := func(t *testing.T, marks string) {
		t.Helper()
		for _, e := range wtEvents {
			if armed[e] && wtMarker(marks, e) {
				t.Errorf("the %s hook ran during create", e)
			}
		}
	}

	t.Run("hooks in the hooks folder", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		marks := t.TempDir()
		wtPlantHooks(t, filepath.Join(root, ".git", "hooks"), marks)
		res := wtMustOpen(t, root, "t1")
		assertNone(t, marks)
		if _, err := os.Stat(filepath.Join(res.Path, "a.go")); err != nil {
			t.Errorf("the worktree was not filled: %v", err)
		}
	})

	t.Run("core.hooksPath at a tracked folder", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		marks := t.TempDir()
		tracked := filepath.Join(root, "tracked-hooks")
		wtPlantHooks(t, tracked, marks)
		wtGit(t, root, "add", "-A")
		wtGit(t, root, "commit", "-q", "-m", "hooks") // before hooksPath is set, so no hook fires for it
		for _, e := range wtEvents {
			_ = os.Remove(filepath.Join(marks, e))
		}
		wtGit(t, root, "config", "core.hooksPath", tracked)
		res := wtMustOpen(t, root, "t1")
		assertNone(t, marks)
		if _, err := os.Stat(filepath.Join(res.Path, "tracked-hooks")); err != nil {
			t.Errorf("the worktree was not filled: %v", err)
		}
	})

	t.Run("layer: --no-checkout removed, the null hooksPath alone stops post-checkout", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		marks := t.TempDir()
		wtPlantHooks(t, filepath.Join(root, ".git", "hooks"), marks)
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, &worktreeSeam{argv: wtDropFlag("--no-checkout")})
		if err != nil {
			t.Fatalf("create without --no-checkout: %v", err)
		}
		assertNone(t, marks)
	})

	t.Run("layer: null hooksPath removed, --no-checkout alone stops post-checkout", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		marks := t.TempDir()
		wtPlantHooks(t, filepath.Join(root, ".git", "hooks"), marks)
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, &worktreeSeam{argv: wtDropConfig("core.hooksPath")})
		if err != nil {
			t.Fatalf("create without the null hooksPath: %v", err)
		}
		if armed["post-checkout"] && wtMarker(marks, "post-checkout") {
			t.Error("the post-checkout hook ran although --no-checkout was in place")
		}
		// For the other two events the null path is the only layer a test can reach on
		// this git, so with it out their hooks must run: that shows the layer is the
		// thing holding them.
		for _, e := range []string{"reference-transaction", "post-index-change"} {
			if armed[e] && !wtMarker(marks, e) {
				t.Errorf("with the null hooksPath removed the %s hook did not run: the control is not armed", e)
			}
		}
	})

	t.Run("control: both layers removed lets post-checkout run", func(t *testing.T) {
		if !armed["post-checkout"] {
			t.Skip("post-checkout is not armed on this git")
		}
		root := wtNewRepo(t, wtOpts{})
		marks := t.TempDir()
		wtPlantHooks(t, filepath.Join(root, ".git", "hooks"), marks)
		seam := &worktreeSeam{argv: func(args []string) []string {
			return wtDropConfig("core.hooksPath")(wtDropFlag("--no-checkout")(args))
		}}
		if _, err := wtOpen(t, root, "t1", ModeCreateOrReuse, seam); err != nil {
			t.Fatalf("create: %v", err)
		}
		if !wtMarker(marks, "post-checkout") {
			t.Error("with both layers removed the post-checkout hook still did not run: the layer controls prove nothing")
		}
	})

	// This tests the U15 refusal (3.4), not the per-event switches: with a hook
	// command configured, create is refused before any write, so no hook can run
	// through OpenWorktree. The switches are tested directly, in
	// TestWorktreeFlagsSwitchOffConfiguredHooks.
	t.Run("a configured hook command is refused (U15) before any write", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		mark := filepath.Join(t.TempDir(), "probe")
		wtGit(t, root, "config", "hook.probe.command", "touch '"+mark+"'")
		wtGit(t, root, "config", "hook.probe.event", "reference-transaction")
		rec := &wtRecorder{}
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, rec.seam())
		wtCheck(t, err, CheckHookCommand)
		wtAssertNothingCreated(t, root)
		if n := wtWrites(rec.calls); n != 0 {
			t.Errorf("%d write call(s) ran before the refusal", n)
		}
		if _, serr := os.Stat(mark); serr == nil {
			t.Error("a configured hook command ran during a refused create")
		}
	})
}

// wtSwitchCase is a write that fires one hook event, for the per-event switch test.
type wtSwitchCase struct {
	event string
	// setup makes a repository and returns the folder and arguments of a write that
	// fires the event, with nothing yet configured.
	setup func(t *testing.T) (dir string, args []string)
}

// TestWorktreeFlagsSwitchOffConfiguredHooks is the per-event half of design test 3:
// git is run with worktreeFlags() on a write that fires each event, with a
// hook.<name>.command configured for that event, and the command must not run. It
// cannot go through OpenWorktree, which refuses a configured hook command first
// (U15). Each event has a control: the same write with that event's switch taken
// out of the flag list must run the command, which shows the probe fires. A git
// that does not run configured hooks skips each event, so on it the switches are
// unobserved.
func TestWorktreeFlagsSwitchOffConfiguredHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the configured hooks are shell commands")
	}
	cases := []wtSwitchCase{
		{"reference-transaction", func(t *testing.T) (string, []string) {
			return wtNewRepo(t, wtOpts{}), []string{"branch", "x"}
		}},
		{"post-index-change", func(t *testing.T) (string, []string) {
			root := wtNewRepo(t, wtOpts{})
			wt := filepath.Join(wtReal(t, t.TempDir()), "nocheckout")
			wtGit(t, root, "worktree", "add", "-q", "--no-checkout", wt, "-b", "y")
			return wt, []string{"read-tree", "-m", "-u", "HEAD"}
		}},
		{"post-checkout", func(t *testing.T) (string, []string) {
			return wtNewRepo(t, wtOpts{}), []string{"checkout", "-q", "-b", "z"}
		}},
	}
	// fires runs the case's write with the given flag list in a fresh repository and
	// reports whether the hook command configured for its event ran.
	fires := func(t *testing.T, c wtSwitchCase, flags []string) bool {
		t.Helper()
		dir, args := c.setup(t)
		mark := filepath.Join(t.TempDir(), "ran")
		wtGit(t, dir, "config", "hook.wt-"+c.event+".command", "touch '"+mark+"'")
		wtGit(t, dir, "config", "hook.wt-"+c.event+".event", c.event)
		_ = os.Remove(mark) // a git that runs configured hooks may have fired one for the lines above
		wtGuard(dir)
		full := append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, flags...)
		cmd := exec.Command("git", append(full, args...)...) // #nosec G204 -- a test, literal binary
		cmd.Env = worktreeEnv(os.Environ())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		_, err := os.Stat(mark)
		return err == nil
	}
	for _, c := range cases {
		t.Run(c.event, func(t *testing.T) {
			without := wtDropConfig("hook." + c.event + ".enabled")(worktreeFlags())
			if !fires(t, c, without) {
				t.Skipf("this git (%s) does not run a configured %s hook even without its switch: the switch cannot be observed here",
					wtGit(t, wtNewRepo(t, wtOpts{}), "version"), c.event)
			}
			if fires(t, c, worktreeFlags()) {
				t.Errorf("a configured %s hook ran although worktreeFlags() switches the event off", c.event)
			}
		})
	}
}

// TestWorktreeCreateIgnoresGitEnvironment is design test 4: a hostile GIT_
// environment changes nothing, while the three kept variables reach git.
func TestWorktreeCreateIgnoresGitEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the planted hooks are shell scripts")
	}
	root := wtNewRepo(t, wtOpts{})
	other := wtNewRepo(t, wtOpts{})
	marks := t.TempDir()
	hooks := filepath.Join(t.TempDir(), "hooks")
	wtPlantHooks(t, hooks, marks)
	trace := filepath.Join(t.TempDir(), "trace.log")

	otherHead := wtGit(t, other, "rev-parse", "HEAD")
	otherIndex, err := os.ReadFile(filepath.Join(other, ".git", "index")) // #nosec G304 -- a path under a test temp dir
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(t.TempDir(), "index"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_0", hooks)
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.hooksPath="+hooks+"'")
	t.Setenv("GIT_TEMPLATE_DIR", t.TempDir())
	t.Setenv("GIT_EXEC_PATH", t.TempDir())
	t.Setenv("GIT_TRACE", trace)

	res := wtMustOpen(t, root, "t1")
	if _, err := os.Stat(filepath.Join(res.Path, "a.go")); err != nil {
		t.Errorf("the worktree was not filled in the right repository: %v", err)
	}
	if got := wtGit(t, root, "rev-parse", "refs/heads/kirsch/t1"); got != res.Base {
		t.Errorf("kirsch/t1 in the main repository = %s, want %s", got, res.Base)
	}
	// The other repository is untouched.
	if got := wtGit(t, other, "rev-parse", "HEAD"); got != otherHead {
		t.Errorf("the other repository's HEAD moved to %s", got)
	}
	if out := wtGit(t, other, "branch", "--list"); strings.Contains(out, "kirsch") {
		t.Errorf("the other repository got a kirsch branch: %s", out)
	}
	if out := wtGit(t, other, "worktree", "list", "--porcelain"); strings.Count(out, "worktree ") != 1 {
		t.Errorf("the other repository got a worktree:\n%s", out)
	}
	if idx, rerr := os.ReadFile(filepath.Join(other, ".git", "index")); rerr != nil || !bytes.Equal(idx, otherIndex) { // #nosec G304 -- a path under a test temp dir
		t.Errorf("the other repository's index changed (err %v)", rerr)
	}
	if _, err := os.Stat(trace); err == nil {
		t.Error("GIT_TRACE reached git: a trace file was written")
	}
	for _, e := range wtEvents {
		if wtMarker(marks, e) {
			t.Errorf("the %s hook of the environment's core.hooksPath ran", e)
		}
	}

	// Control: the same environment makes a plain git -C call act on the other repository.
	plain := exec.Command("git", "-C", root, "rev-parse", "--absolute-git-dir") // #nosec G204 -- a test, literal binary
	out, perr := plain.Output()
	if perr != nil {
		t.Fatalf("control call: %v", perr)
	}
	if got, want := wtReal(t, strings.TrimSpace(string(out))), wtReal(t, filepath.Join(other, ".git")); got != want {
		t.Errorf("control: a plain git -C call with GIT_DIR set read %s, want the other repository %s: the environment is not hostile", got, want)
	}

	t.Run("GIT_CONFIG_GLOBAL and GIT_CONFIG_NOSYSTEM are kept", func(t *testing.T) {
		repo := wtNewRepo(t, wtOpts{})
		r := &worktreeRunner{ctx: context.Background()}
		get := func(key string) (string, int) {
			out, err := r.run(repo, nil, "config", "--get", key)
			if err != nil {
				t.Fatal(err)
			}
			return strings.TrimSpace(out.stdout), out.code
		}
		cfgDir := t.TempDir()
		withKey := filepath.Join(cfgDir, "with.gitconfig")
		without := filepath.Join(cfgDir, "without.gitconfig")
		wtWrite(t, withKey, "[kirsch]\n\tprobe = from-global\n")
		wtWrite(t, without, "")
		t.Setenv("GIT_CONFIG_GLOBAL", withKey)
		if v, code := get("kirsch.probe"); code != 0 || v != "from-global" {
			t.Errorf("GIT_CONFIG_GLOBAL did not reach git: %q, exit %d", v, code)
		}
		t.Setenv("GIT_CONFIG_GLOBAL", without) // control: the key is not seen when the file is not named
		if _, code := get("kirsch.probe"); code != 1 {
			t.Errorf("control: the key was seen without the file being named (exit %d)", code)
		}

		sys := filepath.Join(cfgDir, "sys.gitconfig")
		wtWrite(t, sys, "[kirsch]\n\tsys = yes\n")
		t.Setenv("GIT_CONFIG_SYSTEM", sys)
		wtUnsetenv(t, "GIT_CONFIG_NOSYSTEM")
		if v, code := get("kirsch.sys"); code != 0 || v != "yes" {
			t.Errorf("GIT_CONFIG_SYSTEM did not reach git: %q, exit %d", v, code)
		}
		t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		if _, code := get("kirsch.sys"); code != 1 {
			t.Errorf("GIT_CONFIG_NOSYSTEM did not reach git: the system key was still seen (exit %d)", code)
		}
	})
}

// TestWorktreeEnvDropsEveryGitVariable is design test 5: a pure test of worktreeEnv.
func TestWorktreeEnvDropsEveryGitVariable(t *testing.T) {
	in := []string{
		"PATH=/usr/bin", "HOME=/home/x", "LANG=C", "GITHUB_TOKEN=keep-not-a-git-variable",
		"GIT_CONFIG_GLOBAL=/g", "GIT_CONFIG_SYSTEM=/s", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=/h", "GIT_CONFIG_PARAMETERS='a=b'",
		"GIT_TERMINAL_PROMPT=1", "GIT_NO_LAZY_FETCH=0", "GIT_TEMPLATE_DIR=/t", "GIT_EXEC_PATH=/e", "GIT_TRACE=/x",
		"GIT_TRACE2=/x", "GIT_EXTERNAL_DIFF=/d", "GIT_SSH=/ssh", "GIT_SSH_COMMAND=ssh", "GIT_ASKPASS=/a",
		"GIT_PAGER=less", "GIT_EDITOR=vi", "GIT_SOMETHING_NEW=1", "git_dir=/lower",
		"GIT_PATHSPEC_LITERAL=1", "GIT_LITERAL_PATHSPECS=1", "GIT_GLOB_PATHSPECS=1", "GIT_NOGLOB_PATHSPECS=1", "GIT_ICASE_PATHSPECS=1",
	}
	for _, v := range RepoEnvVars() {
		in = append(in, v+"=/repo")
	}
	got := map[string][]string{}
	for _, kv := range worktreeEnv(in) {
		name, val, _ := strings.Cut(kv, "=")
		got[name] = append(got[name], val)
	}

	keepers := map[string]string{
		"PATH": "/usr/bin", "HOME": "/home/x", "LANG": "C", "GITHUB_TOKEN": "keep-not-a-git-variable",
		"GIT_CONFIG_GLOBAL": "/g", "GIT_CONFIG_SYSTEM": "/s", "GIT_CONFIG_NOSYSTEM": "1",
	}
	for name, want := range keepers {
		if v := got[name]; len(v) != 1 || v[0] != want {
			t.Errorf("%s = %v, want it kept as %q", name, v, want)
		}
	}
	for name, v := range got {
		if _, kept := keepers[name]; kept {
			continue
		}
		if name == "GIT_TERMINAL_PROMPT" || name == "GIT_NO_LAZY_FETCH" {
			continue
		}
		t.Errorf("%s=%v survived the filter", name, v)
	}
	if v := got["GIT_TERMINAL_PROMPT"]; len(v) != 1 || v[0] != "0" {
		t.Errorf("GIT_TERMINAL_PROMPT = %v, want exactly 0", v)
	}
	if v := got["GIT_NO_LAZY_FETCH"]; len(v) != 1 || v[0] != "1" {
		t.Errorf("GIT_NO_LAZY_FETCH = %v, want exactly 1", v)
	}
	// The dropped set is a superset of the list the git tools drop.
	for _, v := range RepoEnvVars() {
		if _, ok := got[v]; ok {
			t.Errorf("repository variable %s survived", v)
		}
	}
	// Control: the input was not changed.
	if in[0] != "PATH=/usr/bin" || len(in) < 20 {
		t.Error("worktreeEnv changed its input")
	}
}

// TestWorktreeRefusesExistingBranch is design test 6.
func TestWorktreeRefusesExistingBranch(t *testing.T) {
	root := wtNewRepo(t, wtOpts{})
	wtGit(t, root, "branch", "kirsch/t1")
	before := wtGit(t, root, "rev-parse", "refs/heads/kirsch/t1")
	wtWrite(t, filepath.Join(root, "later.txt"), "x\n")
	wtGit(t, root, "add", "-A")
	wtGit(t, root, "commit", "-q", "-m", "move main on")

	_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
	wtCheck(t, err, CheckBranchExists)
	if got := wtGit(t, root, "rev-parse", "refs/heads/kirsch/t1"); got != before {
		t.Errorf("the existing branch moved from %s to %s", before, got)
	}
	if _, err := os.Lstat(filepath.Join(root, ".kirsch")); err == nil {
		t.Error(".kirsch was created for a refused start")
	}

	// Control: another name works.
	res := wtMustOpen(t, root, "t2")
	if !res.Created {
		t.Error("control: t2 was not created")
	}
}

// wtCopyTree copies the folder src to dst, files and folders only.
func wtCopyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, rerr := os.ReadFile(p) // #nosec G304 -- a path under a test temp dir
		if rerr != nil {
			return rerr
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestWorktreeReuseRefusals is design test 7: a path that is not a git-registered
// worktree of this repository is refused with no git write; the control is a real
// worktree, which is reused.
func TestWorktreeReuseRefusals(t *testing.T) {
	mk := func(t *testing.T) (root, wtDir string) {
		root = wtNewRepo(t, wtOpts{})
		wtDir = filepath.Join(root, ".kirsch", "worktrees")
		return root, wtDir
	}
	refused := func(t *testing.T, root, check string) {
		t.Helper()
		rec := &wtRecorder{}
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, rec.seam())
		wtCheck(t, err, check)
		if n := wtWrites(rec.calls); n != 0 {
			t.Errorf("%d git write call(s) ran for a refused reuse", n)
		}
		if out := wtGit(t, root, "branch", "--list", "kirsch/*"); out != "" {
			t.Errorf("a branch was made: %q", out)
		}
	}

	t.Run("a plain folder", func(t *testing.T) {
		root, wtDir := mk(t)
		if err := os.MkdirAll(filepath.Join(wtDir, "t1"), 0o755); err != nil {
			t.Fatal(err)
		}
		refused(t, root, CheckNotRegistered)
	})
	t.Run("a symlink at the path", func(t *testing.T) {
		root, wtDir := mk(t)
		if err := os.MkdirAll(wtDir, 0o755); err != nil {
			t.Fatal(err)
		}
		target := t.TempDir()
		if err := os.Symlink(target, filepath.Join(wtDir, "t1")); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
		refused(t, root, CheckKirschFolder)
		if entries, _ := os.ReadDir(target); len(entries) != 0 {
			t.Errorf("the link's target was written to: %v", entries)
		}
	})
	t.Run(".kirsch is a symlink", func(t *testing.T) {
		root, _ := mk(t)
		target := t.TempDir()
		if err := os.MkdirAll(filepath.Join(target, "worktrees", "t1"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, ".kirsch")); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
		refused(t, root, CheckKirschFolder)
	})
	t.Run(".kirsch/worktrees is a symlink", func(t *testing.T) {
		root, wtDir := mk(t)
		target := t.TempDir()
		if err := os.MkdirAll(filepath.Dir(wtDir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, wtDir); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
		refused(t, root, CheckKirschFolder)
		if entries, _ := os.ReadDir(target); len(entries) != 0 {
			t.Errorf("the link's target was written to: %v", entries)
		}
	})
	t.Run(".kirsch is a file", func(t *testing.T) {
		root, _ := mk(t)
		wtWrite(t, filepath.Join(root, ".kirsch"), "not a folder\n")
		refused(t, root, CheckKirschFolder)
	})
	t.Run("the path is a file", func(t *testing.T) {
		root, wtDir := mk(t)
		wtWrite(t, filepath.Join(wtDir, "t1"), "not a folder\n")
		refused(t, root, CheckKirschFolder)
	})
	t.Run("a worktree of another repository, copied in", func(t *testing.T) {
		root, wtDir := mk(t)
		other := wtNewRepo(t, wtOpts{})
		ow := filepath.Join(wtReal(t, t.TempDir()), "ow")
		wtGit(t, other, "worktree", "add", "-q", ow, "-b", "ob")
		wtCopyTree(t, ow, filepath.Join(wtDir, "t1"))
		refused(t, root, CheckNotRegistered)
	})
	t.Run("a worktree of another repository, linked in", func(t *testing.T) {
		root, wtDir := mk(t)
		other := wtNewRepo(t, wtOpts{})
		ow := filepath.Join(wtReal(t, t.TempDir()), "ow")
		wtGit(t, other, "worktree", "add", "-q", ow, "-b", "ob")
		if err := os.MkdirAll(wtDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(ow, filepath.Join(wtDir, "t1")); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
		refused(t, root, CheckKirschFolder)
	})

	t.Run("control: a worktree made by create is reused", func(t *testing.T) {
		root, _ := mk(t)
		first := wtMustOpen(t, root, "t1")
		wtWrite(t, filepath.Join(first.Path, "a.go"), "package a // edited\n")
		rec := &wtRecorder{}
		again, err := wtOpen(t, root, "t1", ModeCreateOrReuse, rec.seam())
		if err != nil {
			t.Fatalf("reuse: %v", err)
		}
		if again.Created || again.Branch != "kirsch/t1" || again.Path != first.Path || again.Base != first.Base {
			t.Errorf("reuse result = %+v, first = %+v", again, first)
		}
		if b, _ := os.ReadFile(filepath.Join(again.Path, "a.go")); string(b) != "package a // edited\n" { // #nosec G304 -- a path under a test temp dir
			t.Errorf("a reused worktree was reset: a.go = %q", b)
		}
		if n := wtWrites(rec.calls); n != 0 {
			t.Errorf("a reuse ran %d git write call(s)", n)
		}
	})
}

// TestWorktreeReuseOtherRepositoryPointer is design test 8.
func TestWorktreeReuseOtherRepositoryPointer(t *testing.T) {
	root := wtNewRepo(t, wtOpts{})
	other := wtNewRepo(t, wtOpts{})
	ow := filepath.Join(wtReal(t, t.TempDir()), "ow")
	wtGit(t, other, "worktree", "add", "-q", ow, "-b", "ob")
	res := wtMustOpen(t, root, "t1")

	gitFile := filepath.Join(res.Path, ".git")
	original, err := os.ReadFile(gitFile) // #nosec G304 -- a path under a test temp dir
	if err != nil {
		t.Fatal(err)
	}
	otherGit := wtGitDirOf(t, ow)
	if err := os.WriteFile(gitFile, []byte("gitdir: "+otherGit+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
	wtCheck(t, err, CheckPointer)

	// Control: the unmodified file passes.
	if err := os.WriteFile(gitFile, original, 0o644); err != nil {
		t.Fatal(err)
	}
	if again, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil); err != nil || again.Created {
		t.Errorf("control: the original .git file was refused: %v", err)
	}
}

// TestWorktreeReuseStateRefusals is design test 9: states git knows are refused;
// the half-made states are made by really stopping create.
func TestWorktreeReuseStateRefusals(t *testing.T) {
	t.Run("locked", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		res := wtMustOpen(t, root, "t1")
		wtGit(t, root, "worktree", "lock", res.Path)
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		we := wtCheck(t, err, CheckState)
		if !strings.Contains(we.Msg, "locked") {
			t.Errorf("message = %q, want it to say locked", we.Msg)
		}
		wtGit(t, root, "worktree", "unlock", res.Path) // control: unlocked, it is reused
		if _, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil); err != nil {
			t.Errorf("control: reuse after unlock: %v", err)
		}
	})
	t.Run("prunable: the .git file is gone", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		res := wtMustOpen(t, root, "t1")
		if err := os.Remove(filepath.Join(res.Path, ".git")); err != nil {
			t.Fatal(err)
		}
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		we := wtCheck(t, err, CheckState)
		t.Logf("OBSERVED: git marks a worktree whose .git file is gone as prunable; the refusal reads %q", we.Msg)
	})
	t.Run("prunable: the folder is gone", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		res := wtMustOpen(t, root, "t1")
		if err := os.RemoveAll(res.Path); err != nil {
			t.Fatal(err)
		}
		// A start would have to make a worktree at a path git still lists: refused.
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		we := wtCheck(t, err, CheckState)
		if !strings.Contains(we.Msg, "prune") {
			t.Errorf("message = %q, want the prune advice", we.Msg)
		}
		// Resume only reuses: nothing there is a refusal that makes nothing.
		_, err = wtOpen(t, root, "t1", ModeReuseOnly, nil)
		wtCheck(t, err, CheckMissing)
	})
	t.Run("detached HEAD", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		res := wtMustOpen(t, root, "t1")
		wtGit(t, res.Path, "checkout", "-q", "--detach")
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		wtCheck(t, err, CheckState)
		wtGit(t, res.Path, "checkout", "-q", "kirsch/t1") // control
		if _, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil); err != nil {
			t.Errorf("control: reuse back on the branch: %v", err)
		}
	})
	t.Run("a different branch", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		res := wtMustOpen(t, root, "t1")
		wtGit(t, res.Path, "checkout", "-q", "-b", "other")
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		wtCheck(t, err, CheckState)
	})

	// The incomplete cases: create is really stopped, not simulated by deleting an index.
	incomplete := []struct {
		name string
		seam func(t *testing.T) *worktreeSeam
		want string // the Check of the first (stopped) create
	}{
		{"(a) after step 2: registered, nothing filled", func(t *testing.T) *worktreeSeam {
			return &worktreeSeam{step: func(name, _ string) error {
				if name == "registered" {
					return errWtStop
				}
				return nil
			}}
		}, CheckSeam},
		{"(b) after a failed step 3: an identity check fails", func(t *testing.T) *worktreeSeam {
			return &worktreeSeam{step: func(name, _ string) error {
				if name == "identity" {
					return errWtStop
				}
				return nil
			}}
		}, CheckSeam},
		{"(c) a step 4 that fails part way: the folder is unwritable", func(t *testing.T) *worktreeSeam {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				t.Skip("file modes are not enforced here (root or Windows)")
			}
			return &worktreeSeam{step: func(name, path string) error {
				if name == "before-fill" {
					t.Cleanup(func() { _ = os.Chmod(path, 0o755) }) // #nosec G302 -- restoring a test folder so it can be removed
					return os.Chmod(path, 0o500)                    // #nosec G302 -- the point of the test
				}
				return nil
			}}
		}, CheckGit},
	}
	for _, c := range incomplete {
		t.Run(c.name, func(t *testing.T) {
			root := wtNewRepo(t, wtOpts{})
			seam := c.seam(t)
			_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, seam)
			we := wtCheck(t, err, c.want)
			if !strings.Contains(we.Msg, "left in place") {
				t.Errorf("the failed create does not say it left the worktree in place: %q", we.Msg)
			}
			path := filepath.Join(root, ".kirsch", "worktrees", "t1")
			// Record the real state, which decides whether the ls-files half of 3.3 check 5 is what refuses it.
			idxOut, _ := wtGitCode(path, "rev-parse", "--git-path", "index")
			idx := idxOut
			if !filepath.IsAbs(idx) {
				idx = filepath.Join(path, idx)
			}
			_, statErr := os.Stat(idx)
			cached, _ := wtGitCode(path, "ls-files", "--cached")
			t.Logf("OBSERVED state: index file exists = %v; ls-files --cached lists %d entries", statErr == nil, len(strings.Fields(cached)))

			for _, mode := range []WorktreeMode{ModeCreateOrReuse, ModeReuseOnly} {
				_, err := wtOpen(t, root, "t1", mode, nil)
				we := wtCheck(t, err, CheckIncomplete)
				if !strings.Contains(we.Msg, "incomplete") || !strings.Contains(we.Msg, "git worktree remove") {
					t.Errorf("the refusal does not name the state and the fix: %q", we.Msg)
				}
			}
		})
	}

	t.Run("control: staged model-made changes are reused", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		res := wtMustOpen(t, root, "t1")
		wtWrite(t, filepath.Join(res.Path, "a.go"), "package a // staged\n")
		wtWrite(t, filepath.Join(res.Path, "new.go"), "package a\n")
		wtGit(t, res.Path, "add", "a.go", "new.go")
		wtGit(t, res.Path, "rm", "-q", "sub/b.txt")
		again, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		if err != nil || again.Created {
			t.Fatalf("a worktree with staged changes was refused: %v", err)
		}
	})
	t.Run("the cost: every file staged for deletion reads as incomplete", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		res := wtMustOpen(t, root, "t1")
		wtGit(t, res.Path, "rm", "-rq", ".")
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		wtCheck(t, err, CheckIncomplete)
	})
}

// TestWorktreeCreateOrderBeforeWrites is design test 9a: the recorded call list
// shows the order of 3.2, and the one write that fills the tree is pinned.
func TestWorktreeCreateOrderBeforeWrites(t *testing.T) {
	root := wtNewRepo(t, wtOpts{})
	rec := &wtRecorder{}
	res, err := wtOpen(t, root, "t1", ModeCreateOrReuse, rec.seam())
	if err != nil {
		t.Fatal(err)
	}

	addAt, readAt := -1, -1
	for i, c := range rec.calls {
		cmd := wtCmd(c)
		switch {
		case len(cmd) > 1 && cmd[0] == "worktree" && cmd[1] == "add":
			if addAt >= 0 {
				t.Error("worktree add ran twice")
			}
			addAt = i
		case len(cmd) > 0 && cmd[0] == "read-tree":
			if readAt >= 0 {
				t.Error("read-tree ran twice")
			}
			readAt = i
		}
	}
	if addAt < 0 || readAt < 0 || addAt > readAt {
		t.Fatalf("worktree add at %d, read-tree at %d, want add then read-tree", addAt, readAt)
	}
	if n := wtWrites(rec.calls); n != 2 {
		t.Errorf("%d write calls ran, want exactly 2 (worktree add and read-tree)", n)
	}
	// Everything before read-tree, bar the worktree add, is a read; and the checks of
	// the new folder (identity, then the second filter check) all came before it.
	sawSymbolicRef, sawConfigInNew := false, false
	for i, c := range rec.calls[:readAt] {
		cmd := wtCmd(c)
		if i != addAt && !wtIsRead(cmd) {
			t.Errorf("call %d %v is not a read but ran before read-tree", i, cmd)
		}
		if i > addAt && c.Dir != res.Path {
			t.Errorf("call %d %v ran in %s between the add and the fill, want the new folder", i, cmd, c.Dir)
		}
		if i > addAt && cmd[0] == "symbolic-ref" {
			sawSymbolicRef = true
		}
		if i > addAt && cmd[0] == "config" {
			sawConfigInNew = true
		}
	}
	if !sawSymbolicRef || !sawConfigInNew {
		t.Errorf("the identity check (%v) or the second filter check (%v) did not run before read-tree", sawSymbolicRef, sawConfigInNew)
	}
	read := rec.calls[readAt]
	gitDir := wtGitDirOf(t, res.Path)
	if !slices.Contains(read.Args, "--git-dir="+gitDir) || !slices.Contains(read.Args, "--work-tree="+res.Path) {
		t.Errorf("read-tree is not pinned: %v", read.Args)
	}
	add := wtCmd(rec.calls[addAt])
	for _, want := range []string{"--no-checkout", "-b", "kirsch/t1"} {
		if !slices.Contains(add, want) {
			t.Errorf("worktree add %v lacks %s", add, want)
		}
	}
	for _, c := range rec.calls {
		for _, bad := range []string{"-B", "--force", "-f"} {
			if slices.Contains(wtCmd(c), bad) {
				t.Errorf("call %v carries %s", wtCmd(c), bad)
			}
		}
	}

	// Control: the pinned call on a folder whose .git pointer now names another
	// repository acts on the worktree's own git directory, not on that repository.
	other := wtNewRepo(t, wtOpts{})
	otherHead := wtGit(t, other, "rev-parse", "HEAD")
	otherStatus := wtGit(t, other, "status", "--porcelain")
	otherIndex, _ := os.ReadFile(filepath.Join(other, ".git", "index")) // #nosec G304 -- a path under a test temp dir
	mainHead := wtGit(t, root, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(res.Path, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtWrite(t, filepath.Join(res.Path, "extra.txt"), "untracked\n")
	if got := wtGit(t, res.Path, "rev-parse", "--absolute-git-dir"); wtReal(t, got) != wtReal(t, filepath.Join(other, ".git")) {
		t.Fatalf("control: the retargeted pointer does not steer a plain call (%s)", got)
	}
	r := &worktreeRunner{ctx: context.Background()}
	out, err := r.run(res.Path, []string{"--git-dir=" + gitDir, "--work-tree=" + res.Path}, "read-tree", "-m", "-u", "--no-recurse-submodules", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("OBSERVED: the pinned read-tree on a retargeted folder exited %d (%s)", out.code, cleanGitMessage(out.stderr))
	if got := wtGit(t, other, "rev-parse", "HEAD"); got != otherHead {
		t.Errorf("the other repository's HEAD changed")
	}
	if got := wtGit(t, other, "status", "--porcelain"); got != otherStatus {
		t.Errorf("the other repository's status changed:\n%s", got)
	}
	if idx, _ := os.ReadFile(filepath.Join(other, ".git", "index")); !bytes.Equal(idx, otherIndex) { // #nosec G304 -- a path under a test temp dir
		t.Error("the other repository's index changed")
	}
	if got := wtGit(t, root, "rev-parse", "HEAD"); got != mainHead {
		t.Error("the main checkout's HEAD changed")
	}
	if _, err := os.Stat(filepath.Join(res.Path, "extra.txt")); err != nil {
		t.Errorf("the untracked file was removed by the pinned call: %v", err)
	}
}

// TestWorktreeRefusesNotIgnored is design test 10.
func TestWorktreeRefusesNotIgnored(t *testing.T) {
	root := wtNewRepo(t, wtOpts{noIgnore: true})
	_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
	we := wtCheck(t, err, CheckNotIgnored)
	if !strings.Contains(we.Msg, "/.kirsch/worktrees/") {
		t.Errorf("the refusal does not give the line to add: %q", we.Msg)
	}
	wtAssertNothingCreated(t, root)

	// Control: the line in .gitignore.
	wtWrite(t, filepath.Join(root, ".gitignore"), "/.kirsch/worktrees/\n")
	if res, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil); err != nil || !res.Created {
		t.Errorf("control: with the line in .gitignore: %v", err)
	}
	// ... and in info/exclude.
	root2 := wtNewRepo(t, wtOpts{noIgnore: true})
	wtWrite(t, filepath.Join(root2, ".git", "info", "exclude"), "/.kirsch/worktrees/\n")
	if res, err := wtOpen(t, root2, "t1", ModeCreateOrReuse, nil); err != nil || !res.Created {
		t.Errorf("control: with the line in info/exclude: %v", err)
	}
}

// TestWorktreeRefusesBadMain is design test 11.
func TestWorktreeRefusesBadMain(t *testing.T) {
	open := func(t *testing.T, root string, isGit bool) (*wtRecorder, error) {
		t.Helper()
		rec := &wtRecorder{}
		ws := &Workspace{Root: root, CanonicalRoot: root, IsGit: isGit}
		_, err := openWorktree(context.Background(), ws, "t1", ModeCreateOrReuse, rec.seam())
		return rec, err
	}
	noWrite := func(t *testing.T, rec *wtRecorder) {
		t.Helper()
		if n := wtWrites(rec.calls); n != 0 {
			t.Errorf("%d write call(s) ran before the refusal", n)
		}
	}

	t.Run("not a repository", func(t *testing.T) {
		wtHermetic(t)
		dir := wtReal(t, t.TempDir())
		rec, err := open(t, dir, false)
		wtCheck(t, err, CheckNotRepository)
		noWrite(t, rec)
		rec, err = open(t, dir, true) // a workspace that says it is a repository and is not
		wtCheck(t, err, CheckNotRepository)
		noWrite(t, rec)
		if _, serr := os.Lstat(filepath.Join(dir, ".kirsch")); serr == nil {
			t.Error(".kirsch was made in a non-repository")
		}
	})
	t.Run("a subfolder of the repository", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		rec, err := open(t, filepath.Join(root, "sub"), true)
		wtCheck(t, err, CheckNotTopLevel)
		noWrite(t, rec)
		if _, serr := os.Lstat(filepath.Join(root, "sub", ".kirsch")); serr == nil {
			t.Error(".kirsch was made in the subfolder")
		}
		wtAssertNothingCreated(t, root)
	})
	t.Run("a linked worktree as the main", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		res := wtMustOpen(t, root, "t1")
		rec, err := open(t, res.Path, true)
		we := wtCheck(t, err, CheckLinkedWorktree)
		if !strings.Contains(we.Msg, "main checkout") {
			t.Errorf("message = %q, want it to say run it from the main checkout", we.Msg)
		}
		noWrite(t, rec)
		if _, serr := os.Lstat(filepath.Join(res.Path, ".kirsch")); serr == nil {
			t.Error(".kirsch was made inside the worktree")
		}
	})
	t.Run("a repository with no commit", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{noCommit: true})
		rec, err := open(t, root, true)
		wtCheck(t, err, CheckNoCommit)
		noWrite(t, rec)
		if _, serr := os.Lstat(filepath.Join(root, ".kirsch")); serr == nil {
			t.Error(".kirsch was made in a repository with no commit")
		}
	})
	t.Run("control: a plain top level works", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		if res, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil); err != nil || !res.Created {
			t.Errorf("control: %v", err)
		}
	})
}

// wtAppendFile appends text to a file, which must exist.
func wtAppendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- a path under a test temp dir
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// TestWorktreeRefusesConfiguredFilter is design test 12 (with the hook-command
// refusal of 3.4): a configured smudge or process filter, or hook command, refuses
// create before any write; one that only the new folder's context sees refuses it
// after step 2, and the next run refuses the empty worktree as incomplete.
func TestWorktreeRefusesConfiguredFilter(t *testing.T) {
	t.Run("filter.lfs.smudge in the repository config", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		wtGit(t, root, "config", "filter.lfs.smudge", "git-lfs smudge -- %f")
		rec := &wtRecorder{}
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, rec.seam())
		we := wtCheck(t, err, CheckFilter)
		if !strings.Contains(we.Msg, "filter.lfs.smudge") {
			t.Errorf("the refusal does not name the filter: %q", we.Msg)
		}
		wtAssertNothingCreated(t, root)
		for _, c := range rec.calls {
			if cmd := wtCmd(c); len(cmd) > 0 && (cmd[0] == "status" || cmd[0] == "read-tree") {
				t.Errorf("%v ran for a refused create", cmd)
			}
		}
	})
	t.Run("filter.x.process", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		wtGit(t, root, "config", "filter.x.process", "cat")
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		wtCheck(t, err, CheckFilter)
		wtAssertNothingCreated(t, root)
	})
	t.Run("a clean-only filter is not a smudge filter", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		wtGit(t, root, "config", "filter.x.clean", "cat")
		if _, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil); err != nil {
			t.Errorf("a clean filter alone refused create: %v", err)
		}
	})
	t.Run("hook.x.command in the repository config", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		wtGit(t, root, "config", "hook.x.command", "echo hi")
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		we := wtCheck(t, err, CheckHookCommand)
		if !strings.Contains(we.Msg, "hook.x.command") {
			t.Errorf("the refusal does not name the key: %q", we.Msg)
		}
		wtAssertNothingCreated(t, root)
	})

	// The second-context cases: seen only in the new folder.
	secondContext := func(t *testing.T, key, content string) {
		t.Helper()
		root := wtNewRepo(t, wtOpts{})
		incl := filepath.Join(t.TempDir(), "incl.gitconfig")
		wtWrite(t, incl, content)
		wtAppendFile(t, filepath.Join(root, ".git", "config"), "[includeIf \"onbranch:kirsch/**\"]\n\tpath = "+incl+"\n")
		if _, code := wtGitCode(root, "config", "--get", key); code != 1 {
			t.Fatalf("control: the main checkout sees %s (exit %d): the second-context case is not a second context", key, code)
		}
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		if err == nil {
			path := filepath.Join(root, ".kirsch", "worktrees", "t1")
			_, code := wtGitCode(path, "config", "--get", key)
			t.Fatalf("create succeeded; the new folder sees %s: exit %d (includeIf onbranch is not matched in a new worktree on this git: "+
				"the second-context claim of 3.4 is contradicted)", key, code)
		}
		we := wtCheck(t, err, map[bool]string{true: CheckFilter, false: CheckHookCommand}[strings.HasPrefix(key, "filter")])
		if !strings.Contains(we.Msg, "left in place") {
			t.Errorf("the refusal does not say the worktree was left: %q", we.Msg)
		}
		_, err = wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		wtCheck(t, err, CheckIncomplete)
	}
	t.Run("a filter set by includeIf onbranch is seen in the new folder", func(t *testing.T) {
		secondContext(t, "filter.x.smudge", "[filter \"x\"]\n\tsmudge = cat\n")
	})
	t.Run("a hook command set by includeIf onbranch is seen in the new folder", func(t *testing.T) {
		secondContext(t, "hook.y.command", "[hook \"y\"]\n\tcommand = echo hi\n")
	})
	// A filter in the main checkout's own config.worktree is copied to the new
	// worktree at add time, but it is also read by the first check in the main
	// checkout, so create is refused there, before any write (design note 3.4).
	t.Run("a filter in the main checkout's config.worktree is refused before any write", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		wtGit(t, root, "config", "extensions.worktreeConfig", "true")
		wtWrite(t, filepath.Join(root, ".git", "config.worktree"), "[filter \"y\"]\n\tsmudge = cat\n")
		if _, code := wtGitCode(root, "config", "--get", "filter.y.smudge"); code != 0 {
			t.Fatalf("control: the main checkout does not see filter.y.smudge (exit %d): config.worktree is not read here", code)
		}
		rec := &wtRecorder{}
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, rec.seam())
		wtCheck(t, err, CheckFilter)
		wtAssertNothingCreated(t, root)
		if n := wtWrites(rec.calls); n != 0 {
			t.Errorf("%d write call(s) ran before the refusal", n)
		}
	})
	t.Run("a filter set by config.worktree is seen in the new folder", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		wtGit(t, root, "config", "extensions.worktreeConfig", "true")
		seam := &worktreeSeam{step: func(name, path string) error {
			if name == "registered" {
				b := []byte("[filter \"y\"]\n\tsmudge = cat\n")
				return os.WriteFile(filepath.Join(wtGitDirOf(t, path), "config.worktree"), b, 0o644)
			}
			return nil
		}}
		_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, seam)
		we := wtCheck(t, err, CheckFilter)
		if !strings.Contains(we.Msg, "left in place") {
			t.Errorf("the refusal does not say the worktree was left: %q", we.Msg)
		}
		_, err = wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		wtCheck(t, err, CheckIncomplete)
	})

	t.Run("control: none set creates; with a filter or hook command set, reuse works", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		if _, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil); err != nil {
			t.Fatalf("create with nothing configured: %v", err)
		}
		wtGit(t, root, "config", "filter.x.smudge", "cat")
		wtGit(t, root, "config", "hook.x.command", "echo hi")
		again, err := wtOpen(t, root, "t1", ModeCreateOrReuse, nil)
		if err != nil || again.Created {
			t.Errorf("reuse with a filter and a hook command configured: %v", err)
		}
	})
}

// TestWorktreeRefusesPartialClone is design test 12a.
func TestWorktreeRefusesPartialClone(t *testing.T) {
	for _, c := range []struct{ name, key, value string }{
		{"extensions.partialclone", "extensions.partialclone", "origin"},
		{"remote.origin.promisor", "remote.origin.promisor", "true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := wtNewRepo(t, wtOpts{})
			wtGit(t, root, "config", c.key, c.value)
			rec := &wtRecorder{}
			_, err := wtOpen(t, root, "t1", ModeCreateOrReuse, rec.seam())
			we := wtCheck(t, err, CheckPartialClone)
			if !strings.Contains(we.Msg, "partial clone") {
				t.Errorf("message = %q", we.Msg)
			}
			wtAssertNothingCreated(t, root)
			if n := wtWrites(rec.calls); n != 0 {
				t.Errorf("%d write call(s) ran", n)
			}
		})
	}
	t.Run("control: neither set creates, and every call carries GIT_NO_LAZY_FETCH=1", func(t *testing.T) {
		root := wtNewRepo(t, wtOpts{})
		rec := &wtRecorder{}
		if _, err := wtOpen(t, root, "t1", ModeCreateOrReuse, rec.seam()); err != nil {
			t.Fatal(err)
		}
		if len(rec.calls) == 0 {
			t.Fatal("no call was recorded")
		}
		for _, c := range rec.calls {
			if !slices.Contains(c.Env, "GIT_NO_LAZY_FETCH=1") {
				t.Errorf("call %v lacks GIT_NO_LAZY_FETCH=1", wtCmd(c))
			}
		}
	})
}

// wtCheckHelperCall returns an error when a recorded call does not carry the full
// flag list of 5.1 first, or its environment is not the filtered one.
func wtCheckHelperCall(c worktreeCall) error {
	want := wtExpectedFlags()
	if len(c.Args) < len(want) || !slices.Equal(c.Args[:len(want)], want) {
		return errors.New("the call does not start with the full flag list: " + strings.Join(c.Args, " "))
	}
	prompt, lazy := 0, 0
	for _, kv := range c.Env {
		name, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(name)
		switch {
		case kv == "GIT_TERMINAL_PROMPT=0":
			prompt++
		case kv == "GIT_NO_LAZY_FETCH=1":
			lazy++
		case upper == "GIT_CONFIG_GLOBAL" || upper == "GIT_CONFIG_SYSTEM" || upper == "GIT_CONFIG_NOSYSTEM":
		case strings.HasPrefix(upper, "GIT_"):
			return errors.New("the environment carries " + name)
		}
	}
	if prompt != 1 || lazy != 1 {
		return errors.New("the environment lacks GIT_TERMINAL_PROMPT=0 or GIT_NO_LAZY_FETCH=1")
	}
	return nil
}

// TestWorktreeEveryCallUsesTheHelper is design test 12b: over create, reuse and the
// refusal paths, every recorded call starts with the full flag list and carries the
// filtered environment; none of the forbidden forms appears; and the source holds one
// place that starts git.
func TestWorktreeEveryCallUsesTheHelper(t *testing.T) {
	// A hostile environment: if a call went round the helper, git would see it.
	// wtNewRepo calls wtHermetic, which unsets every GIT_ variable, so the hostile
	// ones are set again right before each OpenWorktree, after every setup call.
	// The hermetic config files (GIT_CONFIG_GLOBAL and GIT_CONFIG_SYSTEM) stay as
	// wtHermetic set them, and the hostile set does not touch them.
	trace := filepath.Join(t.TempDir(), "trace.log")
	nowhere := filepath.Join(t.TempDir(), "nowhere")
	hooks := t.TempDir()
	hostile := func() {
		t.Helper()
		t.Setenv("GIT_TRACE", trace)
		t.Setenv("GIT_DIR", nowhere)
		t.Setenv("GIT_CONFIG_COUNT", "1")
		t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
		t.Setenv("GIT_CONFIG_VALUE_0", hooks)
		t.Setenv("GIT_ASKPASS", "/bin/false")
		for _, name := range []string{"GIT_DIR", "GIT_TRACE", "GIT_CONFIG_COUNT", "GIT_ASKPASS", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM"} {
			if os.Getenv(name) == "" {
				t.Fatalf("%s is not set at the call: the hostile environment is not in force", name)
			}
		}
	}

	rec := &wtRecorder{}
	// open runs OpenWorktree with the hostile environment in force and the call recorded.
	open := func(root, name string, mode WorktreeMode) error {
		t.Helper()
		hostile()
		_, err := wtOpen(t, root, name, mode, rec.seam())
		return err
	}
	root := wtNewRepo(t, wtOpts{})
	// create, then reuse
	if err := open(root, "t1", ModeCreateOrReuse); err != nil {
		t.Fatal(err)
	}
	if err := open(root, "t1", ModeCreateOrReuse); err != nil {
		t.Fatal(err)
	}
	// refusal paths
	wtGit(t, root, "branch", "kirsch/t3")
	_ = open(root, "t3", ModeCreateOrReuse)
	_ = open(root, "t4", ModeReuseOnly)
	wtGit(t, root, "config", "filter.x.smudge", "cat")
	_ = open(root, "t5", ModeCreateOrReuse)
	wtGit(t, root, "config", "--unset", "filter.x.smudge")
	wtGit(t, root, "config", "remote.o.promisor", "true")
	_ = open(root, "t6", ModeCreateOrReuse)
	wtGit(t, root, "config", "--unset", "remote.o.promisor")
	notIgnoredRepo := wtNewRepo(t, wtOpts{noIgnore: true})
	_ = open(notIgnoredRepo, "t1", ModeCreateOrReuse)
	emptyRepo := wtNewRepo(t, wtOpts{noCommit: true})
	_ = open(emptyRepo, "t1", ModeCreateOrReuse)
	_ = open(filepath.Join(root, "sub"), "t1", ModeCreateOrReuse)
	if _, err := os.Stat(trace); err == nil {
		t.Error("GIT_TRACE wrote its file: a call went round the helper's environment filter")
	}

	if len(rec.calls) < 40 {
		t.Fatalf("only %d calls were recorded; the scenarios did not run", len(rec.calls))
	}
	forbidden := map[string]bool{"remove": true, "prune": true, "unlock": true, "reset": true, "clean": true, "checkout": true, "switch": true, "stash": true}
	failed := 0
	for _, c := range rec.calls {
		if err := wtCheckHelperCall(c); err != nil {
			if failed == 0 {
				t.Errorf("first failing call %v: %v", wtCmd(c), err)
			}
			failed++
		}
		cmd := wtCmd(c)
		if len(cmd) == 0 {
			t.Errorf("an empty command was recorded: %v", c.Args)
			continue
		}
		if forbidden[cmd[0]] || (cmd[0] == "worktree" && len(cmd) > 1 && forbidden[cmd[1]]) {
			t.Errorf("a forbidden command ran: %v", cmd)
		}
		for _, bad := range []string{"-B", "--force", "-f"} {
			if slices.Contains(cmd, bad) {
				t.Errorf("a call carries %s: %v", bad, cmd)
			}
		}
	}

	if failed > 1 {
		t.Errorf("%d recorded calls in all failed the helper assertion", failed)
	}

	// Control: a call made by hand without the flags fails the assertion.
	byHand := worktreeCall{Dir: root, Args: []string{"status", "--porcelain"}, Env: append(os.Environ(), "GIT_DIR=/elsewhere")}
	if wtCheckHelperCall(byHand) == nil {
		t.Error("control: a hand-made call without the flags passed the helper assertion")
	}
	noEnv := worktreeCall{Dir: root, Args: append(wtExpectedFlags(), "status"), Env: []string{"PATH=/bin"}}
	if wtCheckHelperCall(noEnv) == nil {
		t.Error("control: a call without the environment variables passed the helper assertion")
	}

	// The source starts git in one place only.
	src, err := os.ReadFile("worktree.go")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(src), "exec.Command"); n != 1 {
		t.Errorf("worktree.go has %d exec.Command calls, want exactly 1 (the helper)", n)
	}
}

// TestWorktreeWorkspace is design test 13.
func TestWorktreeWorkspace(t *testing.T) {
	root := wtNewRepo(t, wtOpts{})
	mainWS, err := newWorkspace(root, true)
	if err != nil {
		t.Fatal(err)
	}
	beforeRoot, beforeCanon := mainWS.Root, mainWS.CanonicalRoot
	res, err := openWorktree(context.Background(), mainWS, "t1", ModeCreateOrReuse, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws := res.Workspace
	if ws.Root != res.Path || ws.CanonicalRoot != res.Path || !ws.IsGit {
		t.Errorf("worktree workspace = Root %q, Canonical %q, IsGit %v, want %q, %q, true", ws.Root, ws.CanonicalRoot, ws.IsGit, res.Path, res.Path)
	}
	if got := ws.Branch(); got != "kirsch/t1" {
		t.Errorf("Branch() = %q, want kirsch/t1", got)
	}
	if got := ws.Name(); got != "t1" {
		t.Errorf("Name() = %q", got)
	}
	abs, err := ws.Resolve("a.go")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if want := filepath.Join(res.Path, "a.go"); wtReal(t, abs) != wtReal(t, want) {
		t.Errorf("Resolve(a.go) = %q, want %q", abs, want)
	}
	// A path of the main checkout is not reachable through the worktree's workspace.
	if _, err := ws.Resolve("../../../a.go"); err == nil {
		t.Error("Resolve went above the worktree root")
	}

	// Control: the main workspace is not changed.
	if mainWS.Root != beforeRoot || mainWS.CanonicalRoot != beforeCanon || !mainWS.IsGit {
		t.Errorf("the main workspace changed: %+v", mainWS)
	}
	if got := mainWS.Branch(); got != "main" {
		t.Errorf("main Branch() = %q, want main", got)
	}
}

// TestWorktreeReuseOnlyMode is design test 13a (review 3-f, W-3): resume only
// reuses, and a missing worktree makes nothing.
func TestWorktreeReuseOnlyMode(t *testing.T) {
	root := wtNewRepo(t, wtOpts{})
	rec := &wtRecorder{}
	_, err := wtOpen(t, root, "t11", ModeReuseOnly, rec.seam())
	we := wtCheck(t, err, CheckMissing)
	if !strings.Contains(we.Msg, "does not exist") {
		t.Errorf("message = %q, want it to say the worktree does not exist", we.Msg)
	}
	wtAssertNothingCreated(t, root)
	if n := wtWrites(rec.calls); n != 0 {
		t.Errorf("%d write call(s) ran for a refused resume", n)
	}

	// auto cannot resume.
	_, err = wtOpen(t, root, "auto", ModeReuseOnly, nil)
	wtCheck(t, err, CheckName)
	wtAssertNothingCreated(t, root)

	// Control: an existing complete worktree is reused in reuse-only mode ...
	first := wtMustOpen(t, root, "t1")
	again, err := wtOpen(t, root, "t1", ModeReuseOnly, nil)
	if err != nil || again.Created || again.Path != first.Path {
		t.Fatalf("reuse-only of an existing worktree: %+v, %v", again, err)
	}
	// ... and in create-or-reuse mode the same missing name is created.
	if res, err := wtOpen(t, root, "t11", ModeCreateOrReuse, nil); err != nil || !res.Created {
		t.Errorf("control: create-or-reuse of a missing name: %v", err)
	}

	// auto in a start always creates and never reuses: the same generated name met
	// again is refused, not reused.
	seam := &worktreeSeam{autoName: func() (string, error) { return "wt-20261230-000000-abcd", nil }}
	res, err := wtOpen(t, root, "auto", ModeCreateOrReuse, seam)
	if err != nil || !res.Created || res.Name != "wt-20261230-000000-abcd" || res.Branch != "kirsch/wt-20261230-000000-abcd" {
		t.Fatalf("auto create: %+v, %v", res, err)
	}
	_, err = wtOpen(t, root, "auto", ModeCreateOrReuse, seam)
	wtCheck(t, err, CheckPathExists)
}

// TestWorktreeStopsOnCancelledContext: a cancelled context ends the start at the
// first git call with an error that wraps it, and nothing is made.
func TestWorktreeStopsOnCancelledContext(t *testing.T) {
	root := wtNewRepo(t, wtOpts{})
	ws, err := newWorkspace(root, true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = openWorktree(ctx, ws, "t1", ModeCreateOrReuse, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want it to wrap context.Canceled", err)
	}
	wtAssertNothingCreated(t, root)
}

// TestWorktreeMainIndexIsNotRewritten: the main checkout's index file is not
// touched by a create, which --no-optional-locks promises for every read made
// against it.
func TestWorktreeMainIndexIsNotRewritten(t *testing.T) {
	root := wtNewRepo(t, wtOpts{})
	idxPath := filepath.Join(root, ".git", "index")
	before, err := os.ReadFile(idxPath) // #nosec G304 -- a path under a test temp dir
	if err != nil {
		t.Fatal(err)
	}
	wtMustOpen(t, root, "t1")
	after, err := os.ReadFile(idxPath) // #nosec G304 -- a path under a test temp dir
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(before) != sha256.Sum256(after) {
		t.Error("the main checkout's index file changed during create")
	}
}
