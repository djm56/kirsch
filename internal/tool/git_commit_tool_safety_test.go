package tool

// Tests for the m8-d9 commit tool that pin what git is and is not allowed to do
// (design note section 8: tests 8, 14, the commit half of 19, and the source scan of
// S-a). Every repository is a temp folder under an isolated git environment
// (newRepo). No test prints the process environment: the variables they set are
// fixed literals, every failure message names a variable and never a value, and a
// variable a test poisons is unset again before any other git call is made.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// ── helpers ─────────────────────────────────────────────────────────────────

// writeHook writes an executable shell script at path (making its folders) that
// appends tag to the marker file, so a test can tell which hooks ran.
func writeHook(t *testing.T, path, marker, tag string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "#!/bin/sh\necho " + tag + " >> '" + marker + "'\n"
	if err := os.WriteFile(path, []byte(src), 0o755); err != nil { // #nosec G306 -- a test hook must be executable
		t.Fatal(err)
	}
}

// readMarker returns the tags written to the marker file, sorted, and removes the
// file so one marker serves a control and the case it controls. A missing file is no
// tags.
func readMarker(t *testing.T, marker string) []string {
	t.Helper()
	data, err := os.ReadFile(marker) // #nosec G304 -- a marker in a test's temp folder
	if err != nil {
		return nil
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	tags := strings.Fields(string(data))
	slices.Sort(tags)
	return tags
}

// dropConfig removes every `-c key=value` pair of args whose key=value starts with
// one of prefixes. It is how a control takes one flag layer out through the argv seam.
func dropConfig(args []string, prefixes ...string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" && i+1 < len(args) {
			drop := false
			for _, p := range prefixes {
				drop = drop || strings.HasPrefix(args[i+1], p)
			}
			if drop {
				i++
				continue
			}
		}
		out = append(out, args[i])
	}
	return out
}

// commitHookTags are the four file hooks a plain `git commit` runs, in the order it runs them.
var commitHookTags = []string{"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit"}

// installHooks writes the four commit hooks into dir, each tagging marker with its own name.
func installHooks(t *testing.T, dir, marker string) {
	t.Helper()
	for _, e := range commitHookTags {
		writeHook(t, filepath.Join(dir, e), marker, e)
	}
}

// ── test 8 ──────────────────────────────────────────────────────────────────

// TestGitCommitRunsNoHook (design test 8): with skipConfigCheck set, so the flag
// layers are what is tested (test 22 covers the refusal), a commit through the tool
// runs no hook: the four files in .git/hooks, the same four in a tracked folder named
// by core.hooksPath, and configured hooks whose friendly name differs from their event
// (hook.lint.event = pre-commit, hook.notify.event = post-commit; a friendly name equal
// to the event is not a configuration git runs). Controls, each proving the hook is
// armed: a plain `git commit` in a copy of the same state runs every hook; and the argv
// seam taking the overrides out lets them run. The two file-hook cases never skip; the
// configured-hook case needs a git with the hook.* keys (requireGitHooksKeys).
func TestGitCommitRunsNoHook(t *testing.T) {
	want := slices.Clone(commitHookTags)
	slices.Sort(want)

	// run applies a patch, copies the repository, commits through the tool and then
	// commits plainly in the copy. It returns the tags of the tool's run and of the copy.
	run := func(t *testing.T, fx *cfx, marker string) (tool, plain []string) {
		t.Helper()
		fx.seam.skipConfigCheck = true
		fx.apply(diffModify("a.txt", "one", "two"))
		cp := copyRepo(t, fx.root)
		fx.mustCommit("m")
		tool = readMarker(t, marker)
		gitIn(t, cp, "commit", "-q", "-a", "-m", "plain")
		return tool, readMarker(t, marker)
	}

	t.Run(".git/hooks files", func(t *testing.T) {
		fx := newCfx(t)
		marker := filepath.Join(t.TempDir(), "marker")
		installHooks(t, filepath.Join(fx.root, ".git", "hooks"), marker)
		tool, plain := run(t, fx, marker)
		if len(tool) != 0 {
			t.Errorf("the tool's commit ran hooks %v, want none", tool)
		}
		if !slices.Equal(plain, want) {
			t.Errorf("control: a plain git commit ran hooks %v, want all of %v", plain, want)
		}
	})

	t.Run("a tracked folder named by core.hooksPath", func(t *testing.T) {
		fx := newCfx(t)
		marker := filepath.Join(t.TempDir(), "marker")
		installHooks(t, filepath.Join(fx.root, "githooks"), marker)
		gitIn(t, fx.root, "add", "githooks")
		gitIn(t, fx.root, "commit", "-q", "-m", "hooks")
		gitIn(t, fx.root, "config", "core.hooksPath", "githooks")
		tool, plain := run(t, fx, marker)
		if len(tool) != 0 {
			t.Errorf("the tool's commit ran hooks %v, want none", tool)
		}
		if !slices.Equal(plain, want) {
			t.Errorf("control: a plain git commit ran hooks %v, want all of %v", plain, want)
		}
	})

	t.Run("control: with the hooks path override taken out the hooks run", func(t *testing.T) {
		fx := newCfx(t)
		marker := filepath.Join(t.TempDir(), "marker")
		installHooks(t, filepath.Join(fx.root, ".git", "hooks"), marker)
		fx.seam.skipConfigCheck = true
		fx.seam.argv = func(sub string, args []string) []string {
			if sub == "commit" {
				return dropConfig(args, "core.hooksPath=", "hook.")
			}
			return args
		}
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.mustCommit("m")
		// --no-verify still skips pre-commit and commit-msg; the other two are what show
		// the override is the layer that stopped them.
		if got := readMarker(t, marker); !slices.Equal(got, []string{"post-commit", "prepare-commit-msg"}) {
			t.Errorf("control: hooks that ran = %v, want post-commit and prepare-commit-msg", got)
		}
	})

	t.Run("configured hooks with a friendly name unlike the event", func(t *testing.T) {
		requireGitHooksKeys(t)
		setup := func(t *testing.T) (*cfx, string) {
			fx := newCfx(t)
			dir, marker := t.TempDir(), filepath.Join(t.TempDir(), "marker")
			writeHook(t, filepath.Join(dir, "lint.sh"), marker, "lint")
			writeHook(t, filepath.Join(dir, "notify.sh"), marker, "notify")
			gitIn(t, fx.root, "config", "hook.lint.event", "pre-commit")
			gitIn(t, fx.root, "config", "hook.lint.command", filepath.Join(dir, "lint.sh"))
			gitIn(t, fx.root, "config", "hook.notify.event", "post-commit")
			gitIn(t, fx.root, "config", "hook.notify.command", filepath.Join(dir, "notify.sh"))
			return fx, marker
		}

		fx, marker := setup(t)
		tool, plain := run(t, fx, marker)
		if len(tool) != 0 {
			t.Errorf("the tool's commit ran configured hooks %v, want none", tool)
		}
		if !slices.Equal(plain, []string{"lint", "notify"}) {
			t.Errorf("control: a plain git commit ran %v, want lint and notify: a configured hook is not armed on this git", plain)
		}

		// Control: the per-event switches and --no-verify taken out let both run.
		fx, marker = setup(t)
		fx.seam.skipConfigCheck = true
		fx.seam.argv = func(sub string, args []string) []string {
			if sub != "commit" {
				return args
			}
			args = dropConfig(args, "hook.pre-commit.enabled=", "hook.post-commit.enabled=")
			return slices.DeleteFunc(args, func(a string) bool { return a == "--no-verify" })
		}
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.mustCommit("m")
		if got := readMarker(t, marker); !slices.Equal(got, []string{"lint", "notify"}) {
			t.Errorf("control: with the switches taken out the hooks that ran = %v, want lint and notify", got)
		}
	})
}

// ── test 14 ─────────────────────────────────────────────────────────────────

// argvProblems checks the recorded calls of one run against design 3.9 and section 6
// and returns a line for each fault: a subcommand outside the closed set (or push), a
// banned option before the paths, an ls-files that is not `--stage -z`, a cat-file
// that is not `commit <full id>`, a diff-tree that does not name the id cat-file read
// or that names HEAD.
func argvProblems(calls []commitCall) []string {
	banned := []string{"--amend", "--allow-empty", "-a", "--all", "--author", "--signoff", "--no-gpg-sign"}
	var problems []string
	catOID := ""
	for _, c := range calls {
		sub, rest := splitCall(c.Args)
		if sub == "push" || !commitSubcommands[sub] {
			problems = append(problems, fmt.Sprintf("subcommand %q is outside the closed set", sub))
			continue
		}
		// Options come before "--"; the value after -m is the message, and the paths
		// after "--" are data.
		for i := 0; i < len(rest) && rest[i] != "--"; i++ {
			if rest[i] == "-m" {
				i++
				continue
			}
			for _, b := range banned {
				if rest[i] == b || strings.HasPrefix(rest[i], b+"=") {
					problems = append(problems, fmt.Sprintf("%s carries %s", sub, b))
				}
			}
		}
		switch sub {
		case "ls-files":
			if len(rest) < 3 || !slices.Equal(rest[:3], []string{"--stage", "-z", "--"}) {
				problems = append(problems, "ls-files is not --stage -z --")
			}
		case "cat-file":
			if len(rest) != 2 || rest[0] != "commit" || !isFullOID(rest[1]) {
				problems = append(problems, "cat-file is not commit <full id>")
			} else {
				catOID = rest[1]
			}
		case "diff-tree":
			last := rest[len(rest)-1]
			if last == "HEAD" || !isFullOID(last) {
				problems = append(problems, "diff-tree does not name a full id")
			} else if catOID != "" && last != catOID {
				problems = append(problems, "diff-tree names another id than cat-file")
			}
		}
	}
	return problems
}

// splitCall finds the subcommand in a call's argument list and returns it with the
// arguments after it.
func splitCall(args []string) (sub string, rest []string) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-c":
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return a, args[i+1:]
		}
	}
	return "", nil
}

// hasPushLiteral reports whether Go source holds the literal "push".
func hasPushLiteral(src string) bool {
	return strings.Contains(src, `"push"`)
}

// pushRepo makes a repository whose every push route is set: a bare origin, push.default,
// branch.<name>.pushRemote and remote.origin.pushurl. It returns the fixture and the bare
// remote. With fileHook, a post-commit file runs `git push`; with configured, a
// hook.pusher.event = post-commit with hook.pusher.command = `git push` is set (a name
// that differs from its event). The remote is given the current branch before the
// hooks exist, so a later push has something to change.
func pushRepo(t *testing.T, fileHook, configured bool) (*cfx, string) {
	t.Helper()
	fx := newCfx(t)
	bare := t.TempDir()
	gitIn(t, bare, "init", "-q", "--bare")
	gitIn(t, fx.root, "remote", "add", "origin", bare)
	gitIn(t, fx.root, "push", "-q", "origin", "HEAD:refs/heads/trunk")
	branch := fx.branch()
	gitIn(t, fx.root, "config", "push.default", "current")
	gitIn(t, fx.root, "config", "branch."+branch+".pushRemote", "origin")
	gitIn(t, fx.root, "config", "remote.origin.pushurl", bare)
	push := "git push -q origin HEAD:refs/heads/trunk"
	if fileHook {
		path := filepath.Join(fx.root, ".git", "hooks", "post-commit")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+push+"\n"), 0o755); err != nil { // #nosec G306 -- a test hook must be executable
			t.Fatal(err)
		}
	}
	if configured {
		gitIn(t, fx.root, "config", "hook.pusher.event", "post-commit")
		gitIn(t, fx.root, "config", "hook.pusher.command", push)
	}
	return fx, bare
}

// remoteRefs lists the refs of a bare repository, with the ids.
func remoteRefs(t *testing.T, bare string) string {
	t.Helper()
	return gitRead(t, bare, "for-each-ref")
}

// TestGitCommitNeverPushes (design test 14, section 6): three parts. (1) The argv set:
// across a success, two refusals and a rollback, every recorded call is in the closed
// set, none is push, ls-files is only `--stage -z`, cat-file only `commit <id>`,
// diff-tree names the id cat-file read, and no call carries a banned option; a call to
// log or push is refused without running git. (2) A source scan: git_commit.go and
// commit_set.go hold no "push" literal. (3) An observation: a repository with a bare
// origin and every push route configured, a post-commit file hook running `git push` and
// a configured hook of that kind, commits through the tool and the remote's refs do
// not change; with the config check on, the configured hook is refused. Controls: the
// checks flag bad calls and a "push" literal, and the harness's own plain `git commit`
// runs the hooks and moves the remote's refs.
func TestGitCommitNeverPushes(t *testing.T) {
	t.Run("the argv set", func(t *testing.T) {
		var runs [][]commitCall

		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.apply(diffCreate("b.txt", "bee"))
		fx.mustCommit("success")
		runs = append(runs, fx.log.all())

		fx = newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		gitIn(t, fx.root, "commit", "-q", "-a", "-m", "by hand")
		fx.wantRefusal(fx.commit("empty offer"), "a.txt")
		runs = append(runs, fx.log.all())

		fx = newCfx(t)
		gitIn(t, fx.root, "config", "hook.x.command", "true")
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.wantRefusal(fx.commit("configured hook"), "hook.x.command")
		runs = append(runs, fx.log.all())

		fx = newCfx(t)
		fx.apply(diffCreate("b.txt", "bee"))
		fx.seam.step = func(name string) error {
			if name == "before-commit" {
				return fmt.Errorf("step failed on purpose")
			}
			return nil
		}
		if res := fx.commit("rollback"); res.OK {
			t.Fatalf("the rollback run succeeded")
		}
		runs = append(runs, fx.log.all())

		seen := map[string]bool{}
		for i, calls := range runs {
			for _, p := range argvProblems(calls) {
				t.Errorf("run %d: %s", i, p)
			}
			for _, c := range calls {
				sub, _ := splitCall(c.Args)
				seen[sub] = true
			}
		}
		for _, want := range []string{"commit", "add", "reset", "status", "ls-files", "cat-file", "diff-tree", "config", "rev-parse", "symbolic-ref", "var"} {
			if !seen[want] {
				t.Errorf("no run recorded a %s call, so the check did not look at one", want)
			}
		}

		// log and push are refused without running git: the root is a folder that does not exist.
		var log callLog
		r := &commitRunner{seam: log.seam()}
		for _, sub := range []string{"log", "push", "fetch"} {
			if _, err := r.commitGit(context.Background(), "/nonexistent-root-for-test", sub, "-1"); err == nil {
				t.Errorf("%s was not refused", sub)
			}
		}
		if n := len(log.all()); n != 0 {
			t.Errorf("a refused call was recorded as run (%d calls)", n)
		}
	})

	t.Run("control: argvProblems flags a bad call", func(t *testing.T) {
		oid := strings.Repeat("a", 40)
		other := strings.Repeat("b", 40)
		call := func(sub string, args ...string) commitCall {
			return commitCall{Args: append(append(commitFlags(), sub), args...)}
		}
		good := []commitCall{
			call("commit", commitForm("x")...),
			call("ls-files", "--stage", "-z", "--", "a.txt"),
			call("cat-file", "commit", oid),
			call("diff-tree", "--no-commit-id", "--name-status", "-r", "-z", "--no-renames", oid),
		}
		if got := argvProblems(good); len(got) != 0 {
			t.Fatalf("control: a good list has problems %v", got)
		}
		for name, bad := range map[string]commitCall{
			"push":              call("push", "origin"),
			"log":               call("log", "-1"),
			"amend":             call("commit", "--amend", "--only", "-m", "x", "--", "a.txt"),
			"all":               call("commit", "-a", "-m", "x", "--", "a.txt"),
			"allow-empty":       call("commit", "--allow-empty", "-m", "x", "--", "a.txt"),
			"author":            call("commit", "--author=x <x@y>", "-m", "x", "--", "a.txt"),
			"signoff":           call("commit", "--signoff", "-m", "x", "--", "a.txt"),
			"no-gpg-sign":       call("commit", "--no-gpg-sign", "-m", "x", "--", "a.txt"),
			"ls-files plain":    call("ls-files", "-z", "--", "a.txt"),
			"cat-file short":    call("cat-file", "commit", "abc123"),
			"diff-tree HEAD":    call("diff-tree", "--name-status", "HEAD"),
			"diff-tree another": call("diff-tree", "--name-status", other),
		} {
			list := []commitCall{call("cat-file", "commit", oid), bad}
			if got := argvProblems(list); len(got) == 0 {
				t.Errorf("control: %s was not flagged", name)
			}
		}
	})

	t.Run("source scan: no push literal", func(t *testing.T) {
		for _, f := range []string{"git_commit.go", "commit_set.go"} {
			src, err := os.ReadFile(f) // #nosec G304 -- a source file of this package
			if err != nil {
				t.Fatal(err)
			}
			if hasPushLiteral(string(src)) {
				t.Errorf("%s holds a \"push\" literal", f)
			}
		}
		if !hasPushLiteral("x := \"push\"") {
			t.Errorf("control: the scan did not flag a source with a push literal")
		}
		if hasPushLiteral("// never pushes") {
			t.Errorf("control: the scan flagged a comment that names no literal")
		}
	})

	// observe commits through the tool in a repository where every push route is set
	// and returns whether the remote's refs are unchanged. It runs the control last, in
	// a copy: a plain git commit there must run the hook and change the remote.
	observe := func(t *testing.T, fileHook, configured bool) {
		fx, bare := pushRepo(t, fileHook, configured)
		fx.seam.skipConfigCheck = true // the flag layers alone must hold
		before := remoteRefs(t, bare)
		fx.apply(diffModify("a.txt", "one", "two"))
		cp := copyRepo(t, fx.root)
		fx.mustCommit("m")
		if got := remoteRefs(t, bare); got != before {
			t.Errorf("the remote's refs changed through the tool:\n%s\nwas\n%s", got, before)
		}
		gitIn(t, cp, "commit", "-q", "-a", "-m", "plain")
		if got := remoteRefs(t, bare); got == before {
			t.Errorf("control: a plain git commit did not push, so the hook is not armed and the observation could not fail")
		}
	}
	t.Run("a post-commit file hook that pushes", func(t *testing.T) { observe(t, true, false) })
	t.Run("a configured post-commit hook that pushes", func(t *testing.T) {
		requireGitHooksKeys(t)
		observe(t, false, true)
	})

	t.Run("with the config check on a configured pushing hook is refused", func(t *testing.T) {
		fx, bare := pushRepo(t, false, true)
		before := remoteRefs(t, bare)
		fx.apply(diffModify("a.txt", "one", "two"))
		fx.wantRefusal(fx.commit("m"), "hook.pusher.command")
		if got := remoteRefs(t, bare); got != before {
			t.Errorf("the remote's refs changed")
		}
	})
}

// ── test 19, the commit half ────────────────────────────────────────────────

// envVar is one variable a test sets.
type envVar struct{ name, value string }

// setEnv sets each variable for the test and returns a function that unsets them
// again at once, so no other git call of the test runs under them. The harness
// restores the original values at the end of the test either way.
func setEnv(t *testing.T, vars []envVar) (unset func()) {
	t.Helper()
	for _, v := range vars {
		t.Setenv(v.name, v.value)
	}
	return func() {
		for _, v := range vars {
			if err := os.Unsetenv(v.name); err != nil {
				t.Fatalf("unset %s: %v", v.name, err)
			}
		}
	}
}

// TestGitCommitFlagListAndEnv (design test 19, the commit half): one TouchSet with a
// seam is shared by an ApplyPatch and a GitCommit, so the one record list holds Begin's
// calls and the commit's, and the test asserts it holds both kinds. Every call carries
// exactly the flag list of 3.1 and an environment equal to workspace.GitCallEnv of the
// process environment, and the commit call is the one allowed form. A poisoned parent
// environment (a core.hooksPath through GIT_CONFIG_PARAMETERS or through
// GIT_CONFIG_COUNT with KEY_0 and VALUE_0, GIT_EXEC_PATH an empty folder, GIT_TRACE a
// file, GIT_AUTHOR_NAME) leaves no hook marker, no trace and the configured author.
// Controls: a plain git commit under the same environment writes the marker, the
// intruder as author and the trace, so each variable is armed; commit and status are
// allowed subcommands. The GIT_CONFIG_COUNT part is gated at git 2.31.
func TestGitCommitFlagListAndEnv(t *testing.T) {
	t.Run("every call carries the flag list and the environment", func(t *testing.T) {
		fx := newCfx(t)
		fx.apply(diffModify("a.txt", "one", "two"))
		beginCalls := len(fx.log.all())
		fx.mustCommit("m")
		calls := fx.log.all()
		if beginCalls == 0 {
			t.Fatalf("the record list holds no Begin call")
		}
		var begin, commit []string
		for i, c := range calls {
			sub, _ := splitCall(c.Args)
			if i < beginCalls {
				begin = append(begin, sub)
			} else {
				commit = append(commit, sub)
			}
		}
		for _, want := range []string{"config", "rev-parse", "ls-files", "status"} {
			if !slices.Contains(begin, want) {
				t.Errorf("Begin's calls %v hold no %s", begin, want)
			}
		}
		for _, want := range []string{"commit", "cat-file", "diff-tree", "config", "status"} {
			if !slices.Contains(commit, want) {
				t.Errorf("the commit's calls %v hold no %s", commit, want)
			}
		}

		flags := commitFlags()
		for _, c := range calls {
			if len(c.Args) < len(flags) || !slices.Equal(c.Args[:len(flags)], flags) {
				t.Errorf("a call does not start with the flag list of design 3.1")
			}
			assertGitCallEnv(t, c.Env)
			if c.Dir != fx.root {
				t.Errorf("a call ran in the wrong directory")
			}
			sub, rest := splitCall(c.Args)
			if !commitSubcommands[sub] {
				t.Errorf("subcommand %q is outside the closed set", sub)
			}
			if sub == "status" && !has(rest, "--ignore-submodules=all") {
				t.Errorf("a status call lacks --ignore-submodules=all")
			}
			if sub == "commit" {
				if err := checkCommitForm(sub, rest); err != nil {
					t.Errorf("the commit call is not the allowed form: %v", err)
				}
				if got := rest[len(rest)-2:]; !slices.Equal(got, []string{"--", "a.txt"}) {
					t.Errorf("the commit's paths = %v, want only a.txt after --", got)
				}
			}
		}
		if got := argvProblems(calls); len(got) != 0 {
			t.Errorf("argv problems: %v", got)
		}
		// Control: commit and status are allowed subcommands, and one outside the set is refused.
		if err := checkCommitForm("commit", commitForm("x")); err != nil {
			t.Errorf("control: commit was refused: %v", err)
		}
		if err := checkCommitForm("status", append(slices.Clone(commitStatusPrefix), "a.txt")); err != nil {
			t.Errorf("control: status was refused: %v", err)
		}
		if err := checkCommitForm("log", []string{"-1"}); err == nil {
			t.Errorf("control: log was accepted")
		}
	})

	// poisoned commits through the tool under the variables vars makes, then plainly
	// under them again as the control.
	//
	// The tool's own -c core.hooksPath and hook.<event>.enabled flags win over a
	// poisoned hooks path in the environment, so with them in place a test of the hooks
	// path cannot fail for the reason it exists (review 5a-3, W2). With dropHookFlags
	// the product run has them taken out through the argv seam, so only GitCallEnv's
	// removal of the variables stands between the hook and git. The author check is the
	// same idea for a key the flags never set (user.name).
	poisoned := func(t *testing.T, vars func(hooks, trace string) []envVar, checkTrace, checkAuthor, dropHookFlags bool) {
		root, ws := newRepo(t)
		fx := newCfxOn(t, root, ws)
		hooks, marker := t.TempDir(), filepath.Join(t.TempDir(), "marker")
		writeHook(t, filepath.Join(hooks, "post-commit"), marker, "post-commit")
		trace := filepath.Join(t.TempDir(), "trace")
		poison := vars(hooks, trace)

		dropped := 0
		if dropHookFlags {
			fx.seam.argv = func(sub string, args []string) []string {
				var out []string
				for i := 0; i < len(args); i++ {
					if args[i] == "-c" && i+1 < len(args) &&
						(strings.HasPrefix(args[i+1], "core.hooksPath=") || strings.HasPrefix(args[i+1], "hook.")) {
						dropped++
						i++
						continue
					}
					out = append(out, args[i])
				}
				return out
			}
		}

		unset := setEnv(t, poison)
		fx.apply(diffModify("a.txt", "one", "two"))
		res := fx.commit("m")
		unset()
		if !res.OK {
			t.Fatalf("the commit under the poisoned environment failed: %+v", res.Error)
		}
		if dropHookFlags && dropped == 0 {
			t.Fatalf("the argv seam took no hook flag out, so the hooks-path check is not isolated")
		}
		if got := readMarker(t, marker); len(got) != 0 {
			t.Errorf("a poisoned hooks path ran %v", got)
		}
		if info, err := os.Stat(trace); err == nil && info.Size() > 0 {
			t.Errorf("GIT_TRACE reached git: the trace file was written")
		}
		if got := strings.TrimSpace(gitRead(t, root, "log", "-1", "--format=%an")); got != "Test User" {
			t.Errorf("the commit's author is not the configured one (a poisoned author, by GIT_AUTHOR_NAME or by a config variable, reached git)")
		}

		// Control: the same environment, a plain git commit.
		writeRel(t, root, "a.txt", "three\n")
		unset = setEnv(t, poison)
		gitIn(t, root, "commit", "-q", "-a", "-m", "plain")
		unset()
		if got := readMarker(t, marker); !slices.Equal(got, []string{"post-commit"}) {
			t.Errorf("control: a plain git commit under the poisoned hooks path ran %v, want post-commit: the variable is not armed", got)
		}
		if checkAuthor {
			if got := strings.TrimSpace(gitRead(t, root, "log", "-1", "--format=%an")); got != "intruder" {
				t.Errorf("control: the plain commit's author is not the poisoned one: GIT_AUTHOR_NAME is not armed")
			}
		}
		if checkTrace {
			if info, err := os.Stat(trace); err != nil || info.Size() == 0 {
				t.Errorf("control: a plain git commit wrote no trace: GIT_TRACE is not armed")
			}
		}
	}

	t.Run("a poisoned environment: parameters, exec path, trace and author", func(t *testing.T) {
		poisoned(t, func(hooks, trace string) []envVar {
			return []envVar{
				{"GIT_CONFIG_PARAMETERS", "'core.hooksPath=" + hooks + "'"},
				{"GIT_EXEC_PATH", t.TempDir()},
				{"GIT_TRACE", trace},
				{"GIT_AUTHOR_NAME", "intruder"},
			}
		}, true, true, true)
	})

	t.Run("a poisoned environment: GIT_CONFIG_PARAMETERS carrying a key the flags do not set", func(t *testing.T) {
		poisoned(t, func(hooks, trace string) []envVar {
			return []envVar{
				{"GIT_CONFIG_PARAMETERS", "'core.hooksPath=" + hooks + "' 'user.name=intruder'"},
			}
		}, false, true, false)
	})

	t.Run("a poisoned environment: GIT_CONFIG_COUNT", func(t *testing.T) {
		requireGitAtLeast(t, "2.31", "reads GIT_CONFIG_COUNT, GIT_CONFIG_KEY_<n> and GIT_CONFIG_VALUE_<n>")
		poisoned(t, func(hooks, trace string) []envVar {
			return []envVar{
				{"GIT_CONFIG_COUNT", "2"},
				{"GIT_CONFIG_KEY_0", "core.hooksPath"},
				{"GIT_CONFIG_VALUE_0", hooks},
				{"GIT_CONFIG_KEY_1", "user.name"},
				{"GIT_CONFIG_VALUE_1", "intruder"},
			}
		}, false, true, true)
	})
}

// ── S-a ─────────────────────────────────────────────────────────────────────

// seamPatterns are what nothing outside a test may contain: a built seam, the test
// constructor of a TouchSet, an assignment to the runner's seam, and an assignment to
// skipConfigCheck (design 3.1, S-a).
var seamPatterns = []*regexp.Regexp{
	regexp.MustCompile(`commitSeam\{`),
	regexp.MustCompile(`&commitSeam`),
	regexp.MustCompile(`newTouchSetForTest`),
	regexp.MustCompile(`\.seam\s*=[^=]`),
	regexp.MustCompile(`skipConfigCheck\s*[:=][^=]`),
}

// seamViolations reads every non-test .go file of dir and returns one line for each
// code line (a line that is not a comment) that matches a seamPatterns entry.
func seamViolations(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- a source folder of this repository
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			for _, p := range seamPatterns {
				if p.MatchString(line) {
					found = append(found, fmt.Sprintf("%s:%d matches %s", name, i+1, p))
				}
			}
		}
	}
	return found
}

// TestNoSeamOutsideTests (S-a, design 3.1 and test 14): no non-test file of
// internal/tool or internal/app builds a commitSeam, calls newTouchSetForTest, assigns
// the runner's seam or assigns skipConfigCheck. Control: the same scan over a temporary
// folder holding a file that does each of those flags every one, and does not flag a
// _test.go file or a comment.
func TestNoSeamOutsideTests(t *testing.T) {
	for _, dir := range []string{".", filepath.Join("..", "app")} {
		for _, v := range seamViolations(t, dir) {
			t.Errorf("%s: %s", dir, v)
		}
	}

	tmp := t.TempDir()
	bad := "package x\n" +
		"var a = commitSeam{}\n" +
		"var b = &commitSeam{}\n" +
		"var c = newTouchSetForTest(nil)\n" +
		"func f(r *R) { r.seam = nil }\n" +
		"func g(s *S) { s.skipConfigCheck = true }\n" +
		"// var ignored = commitSeam{}\n"
	if err := os.WriteFile(filepath.Join(tmp, "bad.go"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "bad_test.go"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	got := seamViolations(t, tmp)
	for _, p := range seamPatterns {
		hit := false
		for _, v := range got {
			hit = hit || strings.HasSuffix(v, "matches "+p.String())
		}
		if !hit {
			t.Errorf("control: the scan did not flag %s", p)
		}
	}
	for _, v := range got {
		if strings.HasPrefix(v, "bad_test.go") {
			t.Errorf("control: the scan flagged a test file: %s", v)
		}
		if strings.HasPrefix(v, "bad.go:7") {
			t.Errorf("control: the scan flagged a comment: %s", v)
		}
	}
}
