package tool

// Tests for the m8-d9 commit runner and its configuration check (design note
// sections 3.1, 3.4 step 5, 3.9 and 8, tests 19 and 22). Every repository is a
// temp folder under an isolated git environment (newRepo). No test prints the
// process environment: the variables they set are fixed literals and failure
// messages name variables.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/workspace"
)

// markerScript writes an executable script that appends a line to a marker file
// and then runs body, both in a temp folder outside any repository, and returns
// their paths. A clean filter passes body "cat"; a hook passes "".
func markerScript(t *testing.T, body string) (script, marker string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		skipTest(t, "the marker scripts are shell scripts")
	}
	dir := t.TempDir()
	marker = filepath.Join(dir, "marker")
	script = filepath.Join(dir, "script.sh")
	src := "#!/bin/sh\necho ran >> '" + marker + "'\n" + body + "\n"
	if err := os.WriteFile(script, []byte(src), 0o755); err != nil { // #nosec G306 -- a test script must be executable
		t.Fatal(err)
	}
	return script, marker
}

// exists reports whether path exists.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// ranAndReset reports whether the marker exists and removes it, so one marker file
// serves a control and the case it controls.
func ranAndReset(t *testing.T, marker string) bool {
	t.Helper()
	if !exists(marker) {
		return false
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	return true
}

// armFilter sets filter.x.clean to script and routes every .txt file to it, then
// moves a.txt's mtime back so a plain `git status` must read the content to decide
// it is unchanged, which runs the clean filter.
func armFilter(t *testing.T, root, script string) {
	t.Helper()
	gitIn(t, root, "config", "filter.x.clean", script)
	writeRel(t, root, ".gitattributes", "*.txt filter=x\n")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, "a.txt"), old, old); err != nil {
		t.Fatal(err)
	}
}

// assertGitCallEnv fails when env is not what workspace.GitCallEnv makes of the
// process environment, naming the variables at fault and never printing a value.
func assertGitCallEnv(t *testing.T, env []string) {
	t.Helper()
	kept := map[string]bool{"GIT_CONFIG_GLOBAL": true, "GIT_CONFIG_SYSTEM": true, "GIT_CONFIG_NOSYSTEM": true}
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, "GIT_") && !kept[upper] && kv != "GIT_TERMINAL_PROMPT=0" && kv != "GIT_NO_LAZY_FETCH=1" {
			t.Errorf("%s reached git", name)
		}
	}
	for _, want := range []string{"GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1"} {
		if !slices.Contains(env, want) {
			t.Errorf("%s is missing from the environment", strings.SplitN(want, "=", 2)[0])
		}
	}
	if !slices.Equal(env, workspace.GitCallEnv(os.Environ())) {
		t.Errorf("the environment is not workspace.GitCallEnv of the process environment")
	}
}

// TestCommitGitClosedSet: entry point commitGit and checkCommitForm. A subcommand
// outside the closed set of design 3.9, and a restricted subcommand in a form
// outside its allowed one, is refused with errCommitSubcommand and git is never
// run (the root is a folder that does not exist, so a call that reached git would
// fail differently). Control: every subcommand and form the tool needs passes
// the check, and a real allowed call in a repository runs.
func TestCommitGitClosedSet(t *testing.T) {
	type formCase struct {
		name string
		sub  string
		args []string
	}
	oid := strings.Repeat("a", 40)
	refused := []formCase{
		{"log", "log", []string{"-1"}},
		{"push", "push", nil},
		{"fetch", "fetch", nil},
		{"remote", "remote", []string{"-v"}},
		{"amend", "commit", []string{"--amend", "-m", "x"}},
		{"allow-empty", "commit", []string{"--allow-empty", "-m", "x"}},
		{"all", "commit", []string{"-a", "-m", "x"}},
		{"author", "commit", []string{"--author=x <x@y>", "-m", "x"}},
		{"signoff", "commit", []string{"--signoff", "-m", "x"}},
		{"no-gpg-sign", "commit", []string{"--no-gpg-sign", "-m", "x"}},
		{"config other key", "config", []string{"--get", "user.name"}},
		{"config write", "config", []string{"core.hooksPath", "x"}},
		{"ls-files without stage", "ls-files", []string{"-z", "--", "a"}},
		{"add without intent", "add", []string{"--", "a"}},
		{"add all", "add", []string{"-A"}},
		{"reset hard", "reset", []string{"--hard"}},
		{"reset without paths", "reset", []string{"-q", "--"}},
		{"cat-file blob", "cat-file", []string{"blob", oid}},
		{"cat-file HEAD", "cat-file", []string{"commit", "HEAD"}},
		{"cat-file short id", "cat-file", []string{"commit", "abc123"}},
		{"diff-tree HEAD", "diff-tree", []string{"--name-status", "HEAD"}},
		{"ls-files without paths", "ls-files", []string{"--stage", "-z", "--"}},
		{"add with an empty path", "add", []string{"--intent-to-add", "--", ""}},
		{"commit without paths", "commit", commitForm("x")[:7]},
		{"commit with an empty path", "commit", append(commitForm("x"), "")},
		{"commit without the terminator", "commit", []string{"--only", "--no-verify", "--quiet", "--cleanup=whitespace", "-m", "x", "a"}},
		{"commit without --no-verify", "commit", []string{"--only", "--quiet", "--cleanup=whitespace", "-m", "x", "--", "a"}},
		{"commit without --only", "commit", []string{"--no-verify", "--quiet", "--cleanup=whitespace", "-m", "x", "--", "a"}},
		{"commit another cleanup", "commit", []string{"--only", "--no-verify", "--quiet", "--cleanup=verbatim", "-m", "x", "--", "a"}},
		{"status without paths", "status", append([]string(nil), commitStatusPrefix...)},
		{"status without the porcelain form", "status", []string{"--short", "--", "a"}},
		{"status with another ignore-submodules", "status", append(append([]string(nil), commitStatusPrefix[:4]...), "--ignore-submodules=none", "--", "a")},
		{"config read of another key", "config", []string{"--no-includes", "--name-only", "--get-regexp", "user.name"}},
		{"config read with a value", "config", []string{"--type=bool", "--get", "commit.gpgsign", "extra"}},
		{"rev-parse git-dir", "rev-parse", []string{"--git-dir"}},
		{"rev-parse show-toplevel", "rev-parse", []string{"--show-toplevel"}},
		{"rev-parse a ref", "rev-parse", []string{"refs/heads/main"}},
		{"rev-parse show-prefix extra", "rev-parse", []string{"--show-prefix", "--git-dir"}},
		{"rev-parse git-path hooks", "rev-parse", []string{"--git-path", "hooks"}},
		{"rev-parse git-path config", "rev-parse", []string{"--git-path", "config"}},
		{"rev-parse git-path an option", "rev-parse", []string{"--git-path", "--git-dir"}},
		{"rev-parse bare", "rev-parse", nil},
		{"symbolic-ref write", "symbolic-ref", []string{"HEAD", "refs/heads/x"}},
		{"symbolic-ref short", "symbolic-ref", []string{"-q", "--short", "HEAD"}},
		{"symbolic-ref delete", "symbolic-ref", []string{"-d", "HEAD"}},
		{"var other", "var", []string{"GIT_EDITOR"}},
		{"var list", "var", []string{"-l"}},
		{"var two", "var", []string{"GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"}},
	}
	// Every spelling of an option the commit tool never carries, in each place one
	// could go: alone in front of the message, after the fixed flags, and in front of
	// the paths. The deny list this replaced let the bundled and shortened ones pass.
	for _, opt := range []string{
		"-am", "-as", "-a", "--all", "--amend", "--amen", "--am", "--allow-empty", "--allow-empty-message",
		"--author=x <y>", "--auth=x <y>", "--signoff", "--sign", "-s", "--no-gpg-sign", "--no-gpg", "-S", "--gpg-sign",
		"--date=2020-01-01", "-e", "--edit", "-F", "-C", "-c", "--reuse-message", "--reedit-message", "--fixup", "--squash",
		"-p", "--patch", "--interactive", "--include", "-i", "--pathspec-from-file=x", "--no-edit", "--template=x", "-t",
		"--trailer=x", "--no-verify=x", "-n", "-q", "--dry-run", "--status", "-v", "--untracked-files=all",
	} {
		refused = append(refused,
			formCase{"commit " + opt + " alone", "commit", []string{opt, "-m", "x", "--", "a"}},
			formCase{"commit " + opt + " after the flags", "commit", []string{"--only", "--no-verify", "--quiet", "--cleanup=whitespace", opt, "-m", "x", "--", "a"}},
			formCase{"commit " + opt + " before the paths", "commit", []string{"--only", "--no-verify", "--quiet", "--cleanup=whitespace", "-m", "x", opt, "--", "a"}},
		)
	}
	// diff-tree: the options that write a file or run a driver, in front of the id
	// and in place of the fixed ones.
	oidDiffTree := []string{"--no-commit-id", "--name-status", "-r", "-z", "--no-renames"}
	for _, opt := range []string{"--output=/x", "--ext-diff", "--textconv", "-p", "--patch", "--stat", "-c", "--cc", "-m", "--root", "--no-ext-diff"} {
		refused = append(refused,
			formCase{"diff-tree " + opt + " with the form", "diff-tree", append(append(append([]string(nil), oidDiffTree...), opt), oid)},
			formCase{"diff-tree " + opt + " alone", "diff-tree", []string{opt, oid}},
		)
	}
	// Path shapes (review 5a-2p S1): in every form that takes paths, a path that is
	// empty, ".", "..", absolute, has a trailing slash or holds an empty, "." or ".."
	// component is refused, alone and among good paths. Under --literal-pathspecs git
	// would accept them, and "." names the whole work tree.
	pathForms := map[string]func(paths ...string) []string{
		"status":   func(p ...string) []string { return append(slices.Clone(commitStatusPrefix), p...) },
		"ls-files": func(p ...string) []string { return append([]string{"--stage", "-z", "--"}, p...) },
		"add":      func(p ...string) []string { return append([]string{"--intent-to-add", "--"}, p...) },
		"reset":    func(p ...string) []string { return append([]string{"-q", "--"}, p...) },
		"commit":   func(p ...string) []string { return append(slices.Clone(commitForm("x")[:7]), p...) },
	}
	badPaths := []string{"", ".", "..", "/abs/x", "/", "dir/", "a//b", "./a", "a/./b", "a/../b", "../a", "a/..", "a/."}
	for sub, form := range pathForms {
		for _, p := range badPaths {
			refused = append(refused,
				formCase{fmt.Sprintf("%s with the path %q", sub, p), sub, form(p)},
				formCase{fmt.Sprintf("%s with the path %q after a good one", sub, p), sub, form("good.txt", p)},
			)
		}
		// Control: a nested path, a leading dash and a dot inside a name pass the same form.
		for _, p := range []string{"dir/sub/a.txt", "-n", "a.b/.hidden", "a b.txt", "..x", "x.."} {
			if err := checkCommitForm(sub, form(p)); err != nil {
				t.Errorf("control: %s with the path %q was refused: %v", sub, p, err)
			}
		}
	}
	for _, c := range refused {
		t.Run("refuses "+c.name, func(t *testing.T) {
			var r commitRunner
			_, err := r.commitGit(context.Background(), "/nonexistent-root-for-test", c.sub, c.args...)
			if !errors.Is(err, errCommitSubcommand) {
				t.Errorf("git %s %v: err = %v, want errCommitSubcommand", c.sub, c.args, err)
			}
		})
	}

	allowed := []struct {
		sub  string
		args []string
	}{
		{"rev-parse", []string{"--show-prefix"}},
		{"rev-parse", []string{"HEAD"}},
		{"rev-parse", []string{"--verify", "--quiet", "HEAD"}},
		{"rev-parse", []string{"--git-path", "MERGE_HEAD"}},
		{"rev-parse", []string{"--git-path", "rebase-merge"}},
		{"symbolic-ref", []string{"-q", "HEAD"}},
		{"config", []string{"--no-includes", "--name-only", "--get-regexp", commitConfigPattern}},
		{"config", []string{"--type=bool", "--get", "commit.gpgsign"}},
		{"var", []string{"GIT_AUTHOR_IDENT"}},
		{"var", []string{"GIT_COMMITTER_IDENT"}},
		{"status", append(append([]string(nil), commitStatusPrefix...), "a", "-n")}, // a path that reads like an option
		{"ls-files", []string{"--stage", "-z", "--", "a"}},
		{"add", []string{"--intent-to-add", "--", "a"}},
		{"reset", []string{"-q", "--", "a"}},
		{"commit", commitForm("--amend")}, // a message that reads like an option
		{"commit", append(commitForm("x"), "-a", "--amend")},
		{"diff-tree", []string{"--no-commit-id", "--name-status", "-r", "-z", "--no-renames", oid}},
		{"cat-file", []string{"commit", oid}},
		{"cat-file", []string{"commit", strings.Repeat("b", 64)}},
	}
	for _, c := range allowed {
		if err := checkCommitForm(c.sub, c.args); err != nil {
			t.Errorf("git %s %v was refused: %v", c.sub, c.args, err)
		}
	}

	root, _ := newRepo(t)
	var r commitRunner
	out, err := r.commitGit(context.Background(), root, "rev-parse", "--show-prefix")
	if err != nil || out != "\n" {
		t.Errorf("control: rev-parse --show-prefix at the top level = %q, %v, want an empty line", out, err)
	}
}

// commitForm returns the one allowed commit form with message and the path a.txt.
func commitForm(message string) []string {
	return []string{"--only", "--no-verify", "--quiet", "--cleanup=whitespace", "-m", message, "--", "a.txt"}
}

// TestCommitGitEveryFormRuns: entry point commitGit. Each exact form of the
// allow list runs on a real repository and succeeds, so the list refuses nothing
// the tool needs: the reads of the preflight and the post-check, the intent-to-add
// and the reset that undoes it, the commit itself and the three reads that follow
// it. The commit is made with a message that reads like an option.
func TestCommitGitEveryFormRuns(t *testing.T) {
	root, _ := newRepo(t)
	ctx := context.Background()
	var r commitRunner
	run := func(sub string, args ...string) string {
		t.Helper()
		out, err := r.commitGit(ctx, root, sub, args...)
		if err != nil {
			t.Fatalf("git %s %v: %v", sub, args, err)
		}
		return out
	}

	run("rev-parse", "--show-prefix")
	run("symbolic-ref", "-q", "HEAD")
	run("var", "GIT_AUTHOR_IDENT")
	run("var", "GIT_COMMITTER_IDENT")
	run("rev-parse", "--verify", "--quiet", "HEAD")
	run("rev-parse", "--git-path", "MERGE_HEAD")
	head0 := strings.TrimSpace(run("rev-parse", "HEAD"))
	run("ls-files", "--stage", "-z", "--", "a.txt")
	if err := r.checkConfig(ctx, root); err != nil { // the pattern read, exit 1: none set
		t.Fatalf("checkConfig: %v", err)
	}
	// signing is unset in the fixture's isolated config, which is exit status 1
	if _, err := r.commitGit(ctx, root, "config", "--type=bool", "--get", "commit.gpgsign"); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("config --get commit.gpgsign: %v", err)
		}
	}

	writeRel(t, root, "a.txt", "two\n")
	writeRel(t, root, "new.txt", "new\n")
	status := run("status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--", "a.txt", "new.txt")
	if !strings.Contains(status, "a.txt") || !strings.Contains(status, "new.txt") {
		t.Errorf("status = %q, want both paths", status)
	}
	run("add", "--intent-to-add", "--", "new.txt")
	run("reset", "-q", "--", "new.txt")
	run("add", "--intent-to-add", "--", "new.txt")
	run("commit", "--only", "--no-verify", "--quiet", "--cleanup=whitespace", "-m", "--amend", "--", "a.txt", "new.txt")
	oid := strings.TrimSpace(run("rev-parse", "HEAD"))
	if oid == head0 {
		t.Fatalf("HEAD did not move: the commit form did not commit")
	}
	if obj := run("cat-file", "commit", oid); !strings.Contains(obj, "parent "+head0) || !strings.Contains(obj, "\n\n--amend") {
		t.Errorf("cat-file commit = %q, want the parent and the message", obj)
	}
	list := run("diff-tree", "--no-commit-id", "--name-status", "-r", "-z", "--no-renames", oid)
	if list != "M\x00a.txt\x00A\x00new.txt\x00" {
		t.Errorf("diff-tree = %q, want M a.txt and A new.txt", list)
	}
}

// TestCommitGitFlagsAndEnv: entry point commitGit. Every call carries exactly the
// flag list of design 3.1 in its order, a status call also carries
// --ignore-submodules=all, and the child gets workspace.GitCallEnv of the process
// environment: a poisoned parent environment (GIT_CONFIG_PARAMETERS, GIT_EXEC_PATH,
// GIT_TRACE, GIT_AUTHOR_NAME, all fixed literals) does not reach it. Control:
// the recorded calls exist, so the assertions ran, and commit and status are
// allowed subcommands.
func TestCommitGitFlagsAndEnv(t *testing.T) {
	root, _ := newRepo(t)
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.hooksPath=/nonexistent-poison'")
	t.Setenv("GIT_EXEC_PATH", t.TempDir())
	t.Setenv("GIT_TRACE", filepath.Join(t.TempDir(), "trace"))
	t.Setenv("GIT_AUTHOR_NAME", "intruder")

	var log callLog
	r := &commitRunner{seam: log.seam()}
	ctx := context.Background()
	if _, err := r.commitGit(ctx, root, "rev-parse", "--show-prefix"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.commitGit(ctx, root, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--", "a.txt"); err != nil {
		t.Fatal(err)
	}

	calls := log.all()
	if len(calls) != 2 {
		t.Fatalf("recorded %d calls, want 2", len(calls))
	}
	flags := commitFlags()
	for _, c := range calls {
		if !slices.Equal(c.Args[:len(flags)], flags) {
			t.Errorf("a call does not start with the flag list of design 3.1")
		}
		assertGitCallEnv(t, c.Env)
		if c.Dir != root {
			t.Errorf("a call ran in the wrong directory")
		}
	}
	if !has(calls[1].Args, "--ignore-submodules=all") {
		t.Errorf("the status call lacks --ignore-submodules=all")
	}
	if has(calls[0].Args, "--ignore-submodules=all") {
		t.Errorf("a non-status call carries --ignore-submodules=all")
	}
	// The flag list itself, spelled out, so a change to it is a visible one.
	want := []string{
		"--no-optional-locks",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
	}
	for _, e := range commitHookEvents {
		want = append(want, "-c", "hook."+e+".enabled=false")
	}
	want = append(want, "--literal-pathspecs", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "diff.ignoreSubmodules=all")
	if !slices.Equal(flags, want) {
		t.Errorf("commitFlags() = %d arguments, want the list of design 3.1 (%d arguments)", len(flags), len(want))
	}
	for _, banned := range []string{"commit.gpgsign=false", "user.name=Kirsch"} {
		for _, f := range flags {
			if strings.Contains(f, banned) {
				t.Errorf("the flag list holds %s, which a commit must never inherit", banned)
			}
		}
	}
	// The trace file was not written: GIT_TRACE never reached git.
	if info, err := os.Stat(os.Getenv("GIT_TRACE")); err == nil && info.Size() > 0 {
		t.Errorf("GIT_TRACE reached git: the trace file was written")
	}
}

// TestCommitGitSeam: entry point commitGit. The seam's argv hook rewrites what is
// run after record saw the original, output rewrites standard output, and an
// output over the cap, whether git wrote it or a seam stands in for it, fails the
// call. Control: with no hook the call runs as built.
func TestCommitGitSeam(t *testing.T) {
	root, _ := newRepo(t)
	ctx := context.Background()

	var log callLog
	seam := log.seam()
	seam.argv = func(sub string, args []string) []string {
		return slices.DeleteFunc(args, func(a string) bool { return a == "--literal-pathspecs" })
	}
	r := &commitRunner{seam: seam}
	if _, err := r.commitGit(ctx, root, "rev-parse", "--show-prefix"); err != nil {
		t.Fatal(err)
	}
	if !has(log.all()[0].Args, "--literal-pathspecs") {
		t.Errorf("record saw the rewritten list, not the original")
	}

	seam.output = func(sub, out string) string { return strings.Repeat("x", commitOutCap+1) }
	if _, err := r.commitGit(ctx, root, "rev-parse", "--show-prefix"); !errors.Is(err, errCommitOutputCap) {
		t.Errorf("an output over the cap: err = %v, want errCommitOutputCap", err)
	}
	seam.output = func(sub, out string) string { return strings.Repeat("x", commitOutCap) }
	if _, err := r.commitGit(ctx, root, "rev-parse", "--show-prefix"); err != nil {
		t.Errorf("an output at the cap failed: %v", err)
	}

	// An expired context fails the call without hanging.
	expired, cancel := context.WithCancel(ctx)
	cancel()
	plain := &commitRunner{}
	if _, err := plain.commitGit(expired, root, "rev-parse", "--show-prefix"); err == nil {
		t.Errorf("a call under a cancelled context succeeded")
	}
	if _, err := plain.commitGit(ctx, root, "rev-parse", "--show-prefix"); err != nil {
		t.Errorf("control: the same call under a live context failed: %v", err)
	}
}

// TestRunGitWithStderr: entry point RunGitWith. With GitOptions.Stderr set, git's
// standard error goes to the writer and the returned error carries none of it; with
// it nil the error carries the text, as before (the control). The stub's text is a
// fixed literal.
func TestRunGitWithStderr(t *testing.T) {
	stubGit(t, "echo stub-complaint >&2\nexit 3\n")
	var buf cappedWriter
	buf.limit = 1 << 10
	_, err := RunGitWith(context.Background(), "/work", GitOptions{Stderr: &buf}, "status")
	if err == nil {
		t.Fatal("the stub's failure was not reported")
	}
	if strings.Contains(err.Error(), "stub-complaint") {
		t.Errorf("the error carries stderr text although the caller took it")
	}
	if !strings.Contains(buf.String(), "stub-complaint") {
		t.Errorf("the caller's writer did not receive standard error")
	}
	_, err = RunGitWith(context.Background(), "/work", GitOptions{}, "status")
	if err == nil || !strings.Contains(err.Error(), "stub-complaint") {
		t.Errorf("control: with no Stderr writer the error does not carry the text")
	}
}

// TestCappedWriter: entry point cappedWriter. With failPast the write that crosses
// the limit keeps what fits, reports the error and sets capHit, and every later
// write fails; without it the excess is dropped and every write reports success.
// Control: writes under the limit are kept whole.
func TestCappedWriter(t *testing.T) {
	under := &cappedWriter{limit: 10, failPast: true}
	if n, err := under.Write([]byte("12345")); n != 5 || err != nil || under.capHit || under.String() != "12345" {
		t.Errorf("control: write under the limit = %d, %v, capHit %v, kept %q", n, err, under.capHit, under.String())
	}

	strict := &cappedWriter{limit: 8, failPast: true}
	_, _ = strict.Write([]byte("12345"))
	n, err := strict.Write([]byte("67890"))
	if !errors.Is(err, errCommitOutputCap) || n != 3 || !strict.capHit || strict.String() != "12345678" {
		t.Errorf("crossing write = %d, %v, capHit %v, kept %q", n, err, strict.capHit, strict.String())
	}
	if _, err := strict.Write([]byte("x")); err == nil {
		t.Errorf("a write after the cap succeeded")
	}

	lenient := &cappedWriter{limit: 4}
	n, err = lenient.Write([]byte("123456"))
	if n != 6 || err != nil || lenient.capHit || lenient.String() != "1234" {
		t.Errorf("stderr-style write = %d, %v, capHit %v, kept %q", n, err, lenient.capHit, lenient.String())
	}
}

// TestCommitConfigCheck: entry point commitRunner.checkConfig (design test 22, the
// configuration rows). Each key that runs code or reaches a remote refuses, naming
// the key, and no marker is written; the keys m8-d5's checkFilters refuses are all
// among them. Controls: a key of the same section that does not run code
// (filter.x.required, hook.x.enabled), commit.gpgsign=false and a repository with
// none of the keys pass, and the check's own command exits exactly 1 in a
// repository with none (S-c), so "exit 1 means none are set" is what this build's
// git does.
func TestCommitConfigCheck(t *testing.T) {
	ctx := context.Background()
	refusing := []struct{ key, value string }{
		{"hook.x.command", "true"},
		{"filter.x.clean", "cat"},
		{"filter.x.process", "cat"},
		{"filter.x.smudge", "cat"},
		{"include.path", "/nonexistent/included"},
		{"includeIf.gitdir:/x/.path", "/nonexistent/included"},
		{"extensions.partialclone", "origin"},
		{"remote.origin.promisor", "true"},
		// the parity pin: what m8-d5's checkFilters refuses
		{"filter.lfs.smudge", "git-lfs smudge -- %f"},
		{"filter.lfs.process", "git-lfs filter-process"},
	}
	for _, c := range refusing {
		t.Run("refuses "+c.key, func(t *testing.T) {
			root, _ := newRepo(t)
			script, marker := markerScript(t, "")
			value := c.value
			if strings.HasPrefix(c.key, "hook.") || strings.HasPrefix(c.key, "filter.x.") {
				value = script
			}
			gitIn(t, root, "config", c.key, value)
			var r commitRunner
			err := r.checkConfig(ctx, root)
			var refusal *commitConfigRefusal
			if !errors.As(err, &refusal) {
				t.Fatalf("checkConfig = %v, want a *commitConfigRefusal", err)
			}
			if len(refusal.Keys) != 1 || !strings.EqualFold(refusal.Keys[0], c.key) {
				t.Errorf("refusal names %d keys, first %q, want %q", len(refusal.Keys), refusal.Keys[0], c.key)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(c.key)) {
				t.Errorf("the message does not name the key")
			}
			if exists(marker) {
				t.Errorf("a marker was written: the check ran code")
			}
		})
	}

	t.Run("controls pass", func(t *testing.T) {
		for _, c := range []struct{ key, value string }{
			{"filter.x.required", "true"},
			{"hook.x.enabled", "false"},
			{"commit.gpgsign", "false"},
			{"filter.x.somethingelse", "1"},
			{"extensions.worktreeconfig", "false"},
		} {
			root, _ := newRepo(t)
			gitIn(t, root, "config", c.key, c.value)
			var r commitRunner
			if err := r.checkConfig(ctx, root); err != nil {
				t.Errorf("%s alone refused: %v", c.key, err)
			}
		}
	})

	t.Run("no keys exits 1", func(t *testing.T) {
		root, _ := newRepo(t)
		var r commitRunner
		if err := r.checkConfig(ctx, root); err != nil {
			t.Fatalf("a repository with none of the keys refused: %v", err)
		}
		// The check's own command, run directly: exactly status 1 means none set.
		cmd := exec.Command("git", "-C", root, "config", "--no-includes", "--name-only", "--get-regexp", commitConfigPattern) // #nosec G204 -- literal binary, constant arguments
		cmd.Env = workspace.GitCallEnv(os.Environ())
		err := cmd.Run()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			t.Errorf("the check's command in a repository with none of the keys: %v, want exit status 1", err)
		}
	})

	t.Run("a config read that fails refuses", func(t *testing.T) {
		root, _ := newRepo(t)
		seam := &commitSeam{argv: func(sub string, args []string) []string {
			// Same flags, an option git does not have: git exits with a usage error.
			return append(commitFlags(), "config", "--no-such-option-for-test")
		}}
		r := &commitRunner{seam: seam}
		err := r.checkConfig(ctx, root)
		var refusal *commitConfigRefusal
		if err == nil || errors.As(err, &refusal) {
			t.Fatalf("checkConfig = %v, want an error that is not a key refusal", err)
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			t.Errorf("the failing read exited 1, which would read as no keys set")
		}
		// Control: without the seam the same repository passes.
		var plain commitRunner
		if err := plain.checkConfig(ctx, root); err != nil {
			t.Errorf("control: %v", err)
		}
	})

	t.Run("skipConfigCheck skips without running git", func(t *testing.T) {
		root, _ := newRepo(t)
		gitIn(t, root, "config", "filter.x.clean", "cat")
		var log callLog
		seam := log.seam()
		seam.skipConfigCheck = true
		r := &commitRunner{seam: seam}
		if err := r.checkConfig(ctx, root); err != nil {
			t.Errorf("with the switch set: %v", err)
		}
		if n := len(log.all()); n != 0 {
			t.Errorf("the switch still ran %d git calls", n)
		}
		off := &commitRunner{seam: log.seam()}
		if err := off.checkConfig(ctx, root); err == nil {
			t.Errorf("control: without the switch the configured filter passed")
		}
	})
}

// TestCommitConfigGitattributesFilter: entry point commitRunner.checkConfig. A
// tracked .gitattributes assigning a configured filter to the files: the check
// refuses and the marker does not exist. Controls: (i) a plain `git status` in the
// same repository does write the marker, so the filter is armed; (ii) a
// .gitattributes naming a filter y that has no configuration passes.
func TestCommitConfigGitattributesFilter(t *testing.T) {
	ctx := context.Background()
	root, _ := newRepo(t)
	script, marker := markerScript(t, "cat")
	armFilter(t, root, script)

	// Control (i): the filter is armed on this git.
	gitIn(t, root, "status", "--porcelain")
	if !ranAndReset(t, marker) {
		t.Fatalf("control: a plain git status did not run the clean filter, so the filter is not armed")
	}

	var r commitRunner
	err := r.checkConfig(ctx, root)
	var refusal *commitConfigRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("checkConfig = %v, want a refusal", err)
	}
	if exists(marker) {
		t.Errorf("the check ran the filter")
	}

	// Control (ii): attributes that name an unconfigured filter commit fine.
	root2, _ := newRepo(t)
	writeRel(t, root2, ".gitattributes", "*.txt filter=y\n")
	if err := r.checkConfig(ctx, root2); err != nil {
		t.Errorf("control: a .gitattributes naming an unconfigured filter refused: %v", err)
	}
}

// TestCommitConfigHookArmed: the hook half of control (i) of test 22. A plain git
// commit with a configured hook (hook.x.event and hook.x.command) writes the
// marker, so the key is armed on this git; it needs a git that has the hook keys and
// skips below minGitConfigHooks (design 8, skip rule 1). The refusal itself, in
// TestCommitConfigCheck, needs no such git.
func TestCommitConfigHookArmed(t *testing.T) {
	requireGitHooksKeys(t)
	root, _ := newRepo(t)
	script, marker := markerScript(t, "")
	gitIn(t, root, "config", "hook.x.event", "pre-commit")
	gitIn(t, root, "config", "hook.x.command", script)
	gitIn(t, root, "commit", "--allow-empty", "-q", "-m", "x")
	if !ranAndReset(t, marker) {
		t.Fatalf("a plain git commit did not run the configured hook, which this git should support: the control is not armed")
	}
	var r commitRunner
	if err := r.checkConfig(context.Background(), root); err == nil {
		t.Errorf("the configured hook was not refused")
	}
}
