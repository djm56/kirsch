package tool

// The git runner of m8-d9 (design note section 3): one place that every git call
// of the commit tool and of TouchSet.Begin goes through, so no call can miss a
// flag, a variable of the environment, a limit or a cap. This file holds only the
// runner and the configuration check; the tool itself (GitCommit) is added by a
// later build step and nothing registers it yet.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/djm56/kirsch/internal/textsafe"
	"github.com/djm56/kirsch/internal/workspace"
)

// Limits of the commit runner (design note 3.1 and 2.2).
const (
	// commitGitTimeout is the limit of one git call, the figure of m8-d5's
	// worktreeGitTimeout. A caller's context may be shorter, never longer.
	commitGitTimeout = 2 * time.Minute
	// commitOutCap is the most standard output a call may produce, the figure of
	// m8-d5's worktreeOutCap. A call that passes it has failed.
	commitOutCap = 8 << 20
	// commitErrCap is the most standard error kept, the figure of m8-d5's
	// worktreeErrCap. Past it the text is cut, and the call is not failed for it.
	commitErrCap = 64 << 10
	// commitBeginCallLimit and commitBeginTotalLimit are Begin's own budget: per git
	// call and in all. A patch waits on Begin, so it does not get the 2 minute limit.
	commitBeginCallLimit  = 10 * time.Second
	commitBeginTotalLimit = 20 * time.Second
)

// commitHookEvents are the hook events whose per-event switch every call turns off
// (design 3.1 item 1): each event a commit can fire, and the ones git runs around
// its work.
var commitHookEvents = []string{
	"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit",
	"reference-transaction", "post-index-change", "pre-auto-gc",
}

// commitSubcommands is the closed set of git subcommands commitGit runs (design
// 3.9). None of them reaches a network or pushes, and log is deliberately absent.
var commitSubcommands = map[string]bool{
	"rev-parse":    true,
	"symbolic-ref": true,
	"config":       true,
	"var":          true,
	"status":       true,
	"ls-files":     true,
	"add":          true,
	"reset":        true,
	"commit":       true,
	"diff-tree":    true,
	"cat-file":     true,
}

// commitConfigPattern is the regular expression of the configuration check (design
// 3.4 step 5): a clean, smudge or process filter, a hook defined in config, an
// include directive, and the two keys of a partial clone. It is a superset of what
// m8-d5's checkFilters refuses, because it adds clean and the include directives.
// git lower-cases the section and the variable name, so the pattern is lower case
// except where a subsection (the filter or hook name) is arbitrary.
const commitConfigPattern = `^(filter[.].*[.](clean|smudge|process)|hook[.].*[.]command|include(if[.].*)?[.]path|extensions[.]partialclone|remote[.].*[.]promisor)$`

var (
	// errCommitSubcommand is returned, without running git, for a subcommand or a
	// form of one that the closed set does not allow.
	errCommitSubcommand = errors.New("git_commit: that git call is not in the closed set of calls this tool makes")
	// errCommitOutputCap is returned for a call whose standard output passed
	// commitOutCap, even when git itself reported success.
	errCommitOutputCap = errors.New("git_commit: git produced more output than this tool reads")
)

// commitCall is one git call as the seam's record hook sees it.
type commitCall struct {
	// Dir is the directory given to -C.
	Dir string
	// Args is everything after "-C <Dir>": the flag list, the subcommand and its
	// arguments, as built and before the argv hook could change them.
	Args []string
	// Env is the environment the child gets.
	Env []string
	// CtxErr is ctx.Err() of the context the call runs under, read before it runs.
	CtxErr error
}

// commitSeam lets a test watch and steer the commit runner (design 3.1). A nil
// seam, which is every production call, does nothing. Nothing outside a test
// builds one: the field that holds it is set only by test helpers.
type commitSeam struct {
	// record is called with every call before it runs.
	record func(commitCall)
	// argv, when set, rewrites the argument list actually run, after record saw the
	// original. It is how a test takes one flag out to show the control fires.
	argv func(sub string, args []string) []string
	// step is called at the named points of a run: "begin-status" (TouchSet.Begin,
	// immediately before its status call) and, in the commit tool, "after-add",
	// "before-commit" and "after-commit". An error ends the run there. A test can
	// also cancel a context or sleep from it.
	step func(name string) error
	// output, when set, rewrites a call's standard output after it ran, so a test can
	// show a parser an entry git would not print here.
	output func(sub, out string) string
	// skipConfigCheck makes the configuration check pass without running git. It is
	// read in one place, checkConfig, which the commit's preflight and Begin both
	// call, so it skips Begin's read too. It exists so a test can show that the
	// flag layers alone stop a hook.
	skipConfigCheck bool
	// beginCallLimit and beginTotalLimit replace Begin's 10 and 20 second budgets
	// when non-zero, so a test can shorten them.
	beginCallLimit, beginTotalLimit time.Duration
}

// commitRunner runs every git call of the commit tool and of TouchSet.Begin. It is
// shared by both through one TouchSet, so the seam sees all of them in one list.
type commitRunner struct {
	seam *commitSeam
}

// stepErr calls the seam's step hook, when there is one, and returns its error.
func (r *commitRunner) stepErr(name string) error {
	if r == nil || r.seam == nil || r.seam.step == nil {
		return nil
	}
	return r.seam.step(name)
}

// beginLimits returns Begin's per-call and total budgets.
func (r *commitRunner) beginLimits() (call, total time.Duration) {
	call, total = commitBeginCallLimit, commitBeginTotalLimit
	if r != nil && r.seam != nil {
		if r.seam.beginCallLimit > 0 {
			call = r.seam.beginCallLimit
		}
		if r.seam.beginTotalLimit > 0 {
			total = r.seam.beginTotalLimit
		}
	}
	return call, total
}

// commitFlags is the flag list every call carries, in the order of design 3.1:
// m8-d5's shared list for the commit's hook events, literal pathspecs, no
// automatic maintenance, and no look inside a submodule. It is built fresh on
// each call. It never holds commit.gpgsign or a user name, which the m8-d6
// checkpoint sets for objects the user never sees.
func commitFlags() []string {
	flags := workspace.GitCallFlags(commitHookEvents...)
	return append(flags,
		"--literal-pathspecs",
		"-c", "gc.auto=0",
		"-c", "maintenance.auto=false",
		"-c", "diff.ignoreSubmodules=all",
	)
}

// commitGit runs `git -C root <flags> sub [--ignore-submodules=all] args...` and
// returns its standard output.
//
// sub must be in the closed set of design 3.9, and for the subcommands that have a
// restricted form (config, ls-files, add, reset, commit, diff-tree, cat-file) args
// must be that form; anything else returns errCommitSubcommand without running
// git. Every call carries commitFlags and the environment workspace.GitCallEnv
// builds from the process environment, so an inherited GIT_* variable cannot
// change it. A status call also gets --ignore-submodules=all, added here so no
// caller can miss it. The call has a 2 minute limit (the caller's context may be
// shorter), standard output is capped at 8 MiB (a call that passes the cap has
// failed, whatever git reported) and standard error at 64 KiB (the text is cut).
//
// The error of a call git ran to a non-zero exit wraps the *exec.ExitError, so a
// caller can read the exit status with errors.As, and carries git's standard error
// text. It is raw text: the caller cleans it before it is shown.
func (r *commitRunner) commitGit(ctx context.Context, root, sub string, args ...string) (string, error) {
	if !commitSubcommands[sub] {
		return "", fmt.Errorf("%w: %q", errCommitSubcommand, sub)
	}
	if err := checkCommitForm(sub, args); err != nil {
		return "", err
	}
	full := commitFlags()
	full = append(full, sub)
	if sub == "status" {
		full = append(full, "--ignore-submodules=all")
	}
	full = append(full, args...)
	env := workspace.GitCallEnv(os.Environ())

	ctx, cancel := context.WithTimeout(ctx, commitGitTimeout)
	defer cancel()
	if r != nil && r.seam != nil {
		if r.seam.record != nil {
			r.seam.record(commitCall{
				Dir:    root,
				Args:   append([]string(nil), full...),
				Env:    append([]string(nil), env...),
				CtxErr: ctx.Err(),
			})
		}
		if r.seam.argv != nil {
			full = r.seam.argv(sub, append([]string(nil), full...))
		}
	}

	stdout := &cappedWriter{limit: commitOutCap, failPast: true}
	stderr := &cappedWriter{limit: commitErrCap}
	_, err := RunGitWith(ctx, root, GitOptions{Stdout: stdout, Stderr: stderr, Env: env}, full...)
	out := stdout.String()
	if r != nil && r.seam != nil && r.seam.output != nil {
		out = r.seam.output(sub, out)
	}
	// The flag, not err, is what is trusted: git may swallow the write error. The
	// length check also covers output a test seam rewrote to stand in for a huge one.
	if stdout.capHit || len(out) > commitOutCap {
		return "", errCommitOutputCap
	}
	if err != nil {
		if text := strings.TrimSpace(stderr.String()); text != "" {
			return out, fmt.Errorf("%w: %s", err, text)
		}
		return out, err
	}
	return out, nil
}

// checkCommitForm refuses a form of sub that the closed set does not allow (design
// 3.9). Subcommands without a restricted form pass.
func checkCommitForm(sub string, args []string) error {
	bad := func(why string) error {
		return fmt.Errorf("%w: %s %s", errCommitSubcommand, sub, why)
	}
	switch sub {
	case "config":
		readIgnoring := len(args) == 4 && args[0] == "--no-includes" && args[1] == "--name-only" && args[2] == "--get-regexp"
		readSigning := len(args) == 3 && args[0] == "--type=bool" && args[1] == "--get" && args[2] == "commit.gpgsign"
		if !readIgnoring && !readSigning {
			return bad("is only allowed as one of the two read forms")
		}
	case "ls-files":
		if len(args) < 3 || args[0] != "--stage" || args[1] != "-z" || args[2] != "--" {
			return bad("is only allowed as --stage -z -- <paths>")
		}
	case "add":
		if len(args) < 3 || args[0] != "--intent-to-add" || args[1] != "--" {
			return bad("is only allowed as --intent-to-add -- <paths>")
		}
	case "reset":
		if len(args) < 3 || args[0] != "-q" || args[1] != "--" {
			return bad("is only allowed as -q -- <paths>")
		}
	case "cat-file":
		if len(args) != 2 || args[0] != "commit" || !isFullOID(args[1]) {
			return bad("is only allowed as commit <full object id>")
		}
	case "diff-tree":
		if len(args) == 0 || !isFullOID(args[len(args)-1]) {
			return bad("must name a full object id and never HEAD")
		}
	case "commit":
		return checkCommitArgs(args)
	}
	return nil
}

// forbiddenCommitFlags are the options a commit made by this tool never carries.
var forbiddenCommitFlags = map[string]bool{
	"--amend": true, "--allow-empty": true, "-a": true, "--all": true,
	"--author": true, "--signoff": true, "-s": true, "--no-gpg-sign": true,
	"--date": true,
}

// checkCommitArgs refuses a commit argument list that holds a forbidden option. It
// reads up to the "--" terminator and skips the value of -m, so a message that
// itself reads like an option is never mistaken for one.
func checkCommitArgs(args []string) error {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--":
			return nil
		case a == "-m":
			i++ // the message is the next element, never an option
		case forbiddenCommitFlags[a], strings.HasPrefix(a, "--author="), strings.HasPrefix(a, "--date="):
			return fmt.Errorf("%w: commit %s", errCommitSubcommand, a)
		}
	}
	return nil
}

// isFullOID reports whether s is a full object id: 40 or 64 lower-case hex digits,
// which is what rev-parse prints.
func isFullOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// cappedWriter keeps the first limit bytes written to it. With failPast set it
// also refuses the write that crosses the limit and every later one, recording
// capHit, so git is stopped by a broken pipe instead of running on; without it
// the excess is dropped and the writes report success (standard error, whose loss
// the result does not depend on).
type cappedWriter struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	limit    int
	failPast bool
	capHit   bool
}

// Write implements io.Writer.
func (c *cappedWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	room := c.limit - c.buf.Len()
	if room >= len(p) {
		c.buf.Write(p)
		return len(p), nil
	}
	if room > 0 {
		c.buf.Write(p[:room])
	}
	if c.failPast {
		c.capHit = true
		return max(room, 0), errCommitOutputCap
	}
	return len(p), nil
}

// String returns what was kept.
func (c *cappedWriter) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

// commitConfigRefusal is the error of a configuration check that found a key
// which runs code or reaches a remote. Keys holds the key names git printed.
type commitConfigRefusal struct {
	Keys []string
}

// Error implements error. Key names are repository content, so they are cleaned
// and at most five are named.
func (e *commitConfigRefusal) Error() string {
	shown := e.Keys
	more := ""
	if len(shown) > 5 {
		more = fmt.Sprintf(" and %d more", len(shown)-5)
		shown = shown[:5]
	}
	clean := make([]string, len(shown))
	for i, k := range shown {
		clean[i] = textsafe.SanitizeSingleLine(k)
	}
	return "git configuration runs code or reaches a remote: " + strings.Join(clean, ", ") + more
}

// checkConfig is the guard against code the flag list cannot reach (design 3.4
// step 5): it asks git which keys the whole configuration holds from
// commitConfigPattern, with include directives listed and not expanded, so a
// configured filter, a hook command, an include and a partial clone are all seen.
//
// It returns nil when none is set, a *commitConfigRefusal naming them when any
// is, and another error when the read could not be made: a check that cannot be
// made refuses, as m8-d5's does. Exit status 1 of `git config --get-regexp`
// means no key matched; any other failure is an error. With the seam's
// skipConfigCheck set it returns nil without running git (tests only).
func (r *commitRunner) checkConfig(ctx context.Context, root string) error {
	if r != nil && r.seam != nil && r.seam.skipConfigCheck {
		return nil
	}
	out, err := r.commitGit(ctx, root, "config", "--no-includes", "--name-only", "--get-regexp", commitConfigPattern)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return nil
		}
		return fmt.Errorf("could not read the git configuration: %w", err)
	}
	var keys []string
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			keys = append(keys, line)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return &commitConfigRefusal{Keys: keys}
}
