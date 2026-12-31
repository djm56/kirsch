package tool

// The git runner of m8-d9 (design note section 3): one place that every git call
// of the commit tool and of TouchSet.Begin goes through, so no call can miss a
// flag, a variable of the environment, a limit or a cap. This file holds only the
// runner and the configuration check; the tool itself (GitCommit) is added by a
// later build step and nothing registers it yet.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/djm56/kirsch/internal/pathkey"
	"github.com/djm56/kirsch/internal/policy"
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
	// commitBeginWaitDelay is how long a git call of Begin may run on after its
	// budget ends and it has been interrupted, before it is killed. With it the
	// budget is a hard limit: Begin returns within commitBeginTotalLimit plus this
	// (21 seconds), the fingerprint reads and every git call included.
	commitBeginWaitDelay = 1 * time.Second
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

// String implements fmt.Stringer. It names the directory, the argument list and the
// context error and never the environment, which is the whole process environment minus
// the GIT_ variables (tokens, keys, paths). A %v or %+v of a commitCall, or of a slice
// of them, in a test failure message therefore cannot put a variable in a log.
func (c commitCall) String() string {
	return fmt.Sprintf("git call{dir: %q, args: %q, ctxErr: %v, env: %d variables, not shown}", c.Dir, c.Args, c.CtxErr, len(c.Env))
}

// GoString implements fmt.GoStringer, so %#v is as safe as %v (see String).
func (c commitCall) GoString() string { return c.String() }

// commitSeam lets a test watch and steer the commit runner (design 3.1). A nil
// seam, which is every production call, does nothing. Nothing outside a test
// builds one: the field that holds it is set only by test helpers.
type commitSeam struct {
	// record is called with every call before it runs.
	record func(commitCall)
	// argv, when set, rewrites the argument list actually run, after record saw the
	// original. It is how a test takes one flag out to show the control fires.
	argv func(sub string, args []string) []string
	// step is called at the named points of a run: "begin-fingerprint" (TouchSet.Begin,
	// after its budget started and before its fingerprint reads; an error counts as a
	// spent budget), "begin-status" (TouchSet.Begin,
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
	// beginWaitDelay replaces commitBeginWaitDelay when non-zero.
	beginWaitDelay time.Duration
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

// beginLimits returns Begin's per-call and total budgets and the delay between the
// interrupt and the kill of a git call that runs past its budget.
func (r *commitRunner) beginLimits() (call, total, wait time.Duration) {
	call, total, wait = commitBeginCallLimit, commitBeginTotalLimit, commitBeginWaitDelay
	if r != nil && r.seam != nil {
		if r.seam.beginWaitDelay > 0 {
			wait = r.seam.beginWaitDelay
		}
		if r.seam.beginCallLimit > 0 {
			call = r.seam.beginCallLimit
		}
		if r.seam.beginTotalLimit > 0 {
			total = r.seam.beginTotalLimit
		}
	}
	return call, total, wait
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
// sub must be in the closed set of design 3.9, and args must be exactly one of the
// forms checkCommitForm lists for it: every subcommand of the set has an allow
// list, so a caller can pass only the forms sections 3.1 to 3.9 name, with data
// (the message, the paths after "--") and picked values (an object id, a state
// name) checked by kind. Anything else returns errCommitSubcommand without running
// git. Every call carries commitFlags and the environment workspace.GitCallEnv
// builds from the process environment, so an inherited GIT_* variable cannot
// change it. A status call also gets --ignore-submodules=all, added here so no
// caller can miss it. The call has a 2 minute limit (the caller's context may be
// shorter), standard output is capped at 8 MiB (a call that passes the cap has
// failed, whatever git reported) and standard error at 64 KiB (the text is cut).
// After the context is done git is interrupted and killed DefaultGitWaitDelay (5
// seconds) later, so a call can outlive its limit by that much.
//
// The error of a call git ran to a non-zero exit wraps the *exec.ExitError, so a
// caller can read the exit status with errors.As, and carries git's standard error
// text. It is raw text: the caller cleans it before it is shown.
func (r *commitRunner) commitGit(ctx context.Context, root, sub string, args ...string) (string, error) {
	return r.commitGitWait(ctx, root, 0, sub, args...)
}

// commitGitWait is commitGit with the time git may run on after its context is
// done and it has been interrupted, before it is killed. A zero wait means
// DefaultGitWaitDelay. TouchSet.Begin passes commitBeginWaitDelay so its budget is a
// hard limit (design 2.2).
func (r *commitRunner) commitGitWait(ctx context.Context, root string, wait time.Duration, sub string, args ...string) (string, error) {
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
	_, err := RunGitWith(ctx, root, GitOptions{Stdout: stdout, Stderr: stderr, Env: env, WaitDelay: wait}, full...)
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

// commitStateNames are the only names `rev-parse --git-path` is asked about: the
// marker files and folders of an operation in progress (design 3.4 step 4).
var commitStateNames = []string{
	"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG",
	"rebase-merge", "rebase-apply", "sequencer",
}

// commitIdentVars are the only variables `git var` is asked for (design 3.4 step 6).
var commitIdentVars = []string{"GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"}

// commitStatusPrefix is the fixed part of the one status form; the paths follow.
// commitGit adds --ignore-submodules=all after the subcommand, so no caller passes it.
var commitStatusPrefix = []string{"--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--"}

// commitCommitPrefix is the fixed part of the one commit form: after it come the
// message (the value of -m, any text) and "--" and the paths (design 3.6).
var commitCommitPrefix = []string{"--only", "--no-verify", "--quiet", "--cleanup=whitespace", "-m"}

// commitDiffTreeForm is the fixed part of the one diff-tree form (design 3.6); the
// full object id follows. It prints names and statuses only, so no external diff or
// textconv driver is ever asked for.
var commitDiffTreeForm = []string{"--no-commit-id", "--name-status", "-r", "-z", "--no-renames"}

// pathsAfter reports whether args is exactly prefix followed by one or more
// paths, each of the shape commitPathOK accepts. The prefix ends in "--", so each
// path is a literal name.
func pathsAfter(args []string, prefix ...string) bool {
	if len(args) <= len(prefix) || !slices.Equal(args[:len(prefix)], prefix) {
		return false
	}
	for _, p := range args[len(prefix):] {
		if !commitPathOK(p) {
			return false
		}
	}
	return true
}

// commitPathOK reports whether p has the shape of a path the tool passes after
// "--": a non-empty, relative, cleaned slash-form path of the workspace. It refuses
// ".", "..", an absolute path, a folder with a trailing slash and any path with an
// empty, "." or ".." component, none of which a patch path (path.Clean'd, resolved
// inside the workspace) ever has. Under --literal-pathspecs these would still be
// accepted by git, and "." names the whole work tree, so refusing them here is
// cheap insurance against a caller bug (review 5a-2p S1).
func commitPathOK(p string) bool {
	if runtime.GOOS == "windows" {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	if p == "" || strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// checkCommitForm is the allow list of design 3.9: every subcommand of the closed
// set is accepted in the exact forms sections 3.1 to 3.9 name and in no other, so a
// caller cannot reach an option the design never uses. A value that is data (the
// commit message, a path after "--") is accepted as any text; a value that picks
// something (an object id, a config key, a state name, an identity variable) is
// checked by kind. It returns errCommitSubcommand wrapped, without running git,
// for anything else.
func checkCommitForm(sub string, args []string) error {
	bad := func(why string) error {
		return fmt.Errorf("%w: %s %s", errCommitSubcommand, sub, why)
	}
	switch sub {
	case "rev-parse":
		ok := slices.Equal(args, []string{"--show-prefix"}) ||
			slices.Equal(args, []string{"HEAD"}) ||
			slices.Equal(args, []string{"--verify", "--quiet", "HEAD"}) ||
			len(args) == 2 && args[0] == "--git-path" && slices.Contains(commitStateNames, args[1])
		if !ok {
			return bad("is only allowed as --show-prefix, HEAD, --verify --quiet HEAD or --git-path <state name>")
		}
	case "symbolic-ref":
		if !slices.Equal(args, []string{"-q", "HEAD"}) {
			return bad("is only allowed as -q HEAD")
		}
	case "var":
		if len(args) != 1 || !slices.Contains(commitIdentVars, args[0]) {
			return bad("is only allowed for GIT_AUTHOR_IDENT and GIT_COMMITTER_IDENT")
		}
	case "config":
		readIgnoring := len(args) == 4 && args[0] == "--no-includes" && args[1] == "--name-only" && args[2] == "--get-regexp" && args[3] == commitConfigPattern
		readSigning := slices.Equal(args, []string{"--type=bool", "--get", "commit.gpgsign"})
		if !readIgnoring && !readSigning {
			return bad("is only allowed as one of the two read forms")
		}
	case "status":
		if !pathsAfter(args, commitStatusPrefix...) {
			return bad("is only allowed as --porcelain=v1 -z --no-renames --untracked-files=all -- <paths>")
		}
	case "ls-files":
		if !pathsAfter(args, "--stage", "-z", "--") {
			return bad("is only allowed as --stage -z -- <paths>")
		}
	case "add":
		if !pathsAfter(args, "--intent-to-add", "--") {
			return bad("is only allowed as --intent-to-add -- <paths>")
		}
	case "reset":
		if !pathsAfter(args, "-q", "--") {
			return bad("is only allowed as -q -- <paths>")
		}
	case "commit":
		n := len(commitCommitPrefix)
		// prefix, the message, "--", then the paths.
		if len(args) < n+3 || !slices.Equal(args[:n], commitCommitPrefix) || !pathsAfter(args[n+1:], "--") {
			return bad("is only allowed as --only --no-verify --quiet --cleanup=whitespace -m <message> -- <paths>")
		}
	case "diff-tree":
		n := len(commitDiffTreeForm)
		if len(args) != n+1 || !slices.Equal(args[:n], commitDiffTreeForm) || !isFullOID(args[n]) {
			return bad("is only allowed as --no-commit-id --name-status -r -z --no-renames <full object id>, never HEAD")
		}
	case "cat-file":
		if len(args) != 2 || args[0] != "commit" || !isFullOID(args[1]) {
			return bad("is only allowed as commit <full object id>")
		}
	default:
		return bad("has no allowed form")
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
	return r.checkConfigWait(ctx, root, 0)
}

// checkConfigWait is checkConfig with the kill delay of commitGitWait.
func (r *commitRunner) checkConfigWait(ctx context.Context, root string, wait time.Duration) error {
	if r != nil && r.seam != nil && r.seam.skipConfigCheck {
		return nil
	}
	out, err := r.commitGitWait(ctx, root, wait, "config", "--no-includes", "--name-only", "--get-regexp", commitConfigPattern)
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

// ── The tool (design note sections 1, 3.3 to 3.6 and 4) ─────────────────────

// Limits of the commit tool.
const (
	// commitSubjectMaxRunes, commitMessageMaxBytes and commitMessageMaxLines bound
	// the message the model writes (design 4). The byte limit counts the message
	// without the trailers Kirsch adds.
	commitSubjectMaxRunes = 100
	commitMessageMaxBytes = 4096
	commitMessageMaxLines = 100
	// commitMaxFiles and commitMaxPathBytes bound one commit's pathspecs (design 3.2).
	commitMaxFiles     = 200
	commitMaxPathBytes = 64 << 10
	// commitListCap is the longest path list the result shows; more is "and K more".
	commitListCap = 50
	// commitGitLineRunes is the longest line of git's own text the model sees.
	commitGitLineRunes = 200
	// commitCleanupTimeout is the budget of the rollback, and the one shared budget of
	// the four reads of the post-check. Both run on a context a cancelled turn does
	// not stop, so a hung git still ends (design 3.6).
	commitCleanupTimeout = 10 * time.Second
)

// Why a path is left out of the offer (design 3.3). The reasons for a sticky Left
// (changed between two patches and the others) come from commit_set.go.
const (
	leftDirtyBefore      = "had uncommitted changes before the first patch"
	leftUnknownBefore    = "could not tell whether it had uncommitted changes before the first patch"
	leftChangedAfter     = "changed after the last patch (not by Kirsch)"
	leftNotFingerprinted = "could not be fingerprinted after the last patch (a symbolic link, a folder, a device or a file over 32 MiB)"
	leftUnderLink        = "under a symbolic link"
	leftIsSubmodule      = "is a submodule"
	leftInSubmodule      = "inside a submodule"
	leftNoChange         = "no change to commit (unchanged or ignored)"
	leftIntentToAdd      = "already has an intent-to-add entry"
	leftStagedDiffers    = "staged and unstaged changes differ"
	leftManyEntries      = "more than one status entry"
)

// commitSessionIDPattern is the form of a session id Kirsch writes in a trailer.
var commitSessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// CommitFile is one file of a commit: its path as the patch wrote it (slash form,
// cleaned) and its status, "M", "A" or "D".
type CommitFile struct {
	Path   string
	Status string
}

// CommitLeftOut is a touched file the commit does not include, and why.
type CommitLeftOut struct {
	Path   string
	Reason string
}

// CommitProposal is what the user is asked to approve: the exact commit the tool
// will make. It rides on ApprovalRequest.Commit with Operation OperationCommit.
// Every string is raw (not cleaned for display): a frontend cleans what it shows,
// and a policy that matches paths reads them as they are.
type CommitProposal struct {
	// Message is the full commit message, trailers included, byte for byte what git
	// will record.
	Message string
	// Branch is the branch the commit lands on.
	Branch string
	// Files are the files the commit holds, sorted by path.
	Files []CommitFile
	// LeftOut are the touched files not in the commit, with the reason, sorted by path.
	LeftOut []CommitLeftOut
	// Notes are fixed lines the card shows: git hooks are not run and signing is not
	// configured.
	Notes []string
}

// CommitOutcome is what GitCommit reports about a commit it made, for a caller that
// wants more than the Result carries. The caller puts a pointer to one in the context
// with WithCommitOutcome and reads it after Invoke returns. GitCommit fills it once,
// when the post-check has shown the commit is the one it made; a call that made no
// commit leaves it untouched, so an empty ID means "no commit".
type CommitOutcome struct {
	// ID is the full object id of the commit.
	ID string
	// Subject is the first line of the approved message. It is raw: the caller cleans
	// and cuts it before storing it.
	Subject string
	// Files are the committed paths, in the order of the commit's file list.
	Files []string
}

// commitOutcomeKey is the context key for a CommitOutcome holder.
type commitOutcomeKey struct{}

// WithCommitOutcome attaches out to ctx. GitCommit.Invoke fills it after a commit;
// with no holder in the context it behaves as it always did.
func WithCommitOutcome(ctx context.Context, out *CommitOutcome) context.Context {
	return context.WithValue(ctx, commitOutcomeKey{}, out)
}

// commitOutcomeFrom returns the holder in ctx, or nil.
func commitOutcomeFrom(ctx context.Context) *CommitOutcome {
	out, _ := ctx.Value(commitOutcomeKey{}).(*CommitOutcome)
	return out
}

// GitCommit commits the files that approved patches changed in this session, with a
// message the model writes and the user approves. It is the only git write the model
// has: it cannot name a path, stage, amend, push or run a hook. Section 3 of the
// design note says how it is done; the shape is
//
//	message rules -> preflight and offer -> card -> second look -> commit --only -> post-check
//
// WS is the workspace, which must be the top level of a repository. Approver asks the
// user (the same narrow interface apply_patch takes). Set is the touched set, which
// also carries the git runner every call goes through; it is the one ApplyPatch.Touches
// writes. Identity returns the session id and the "endpoint/model" string for the
// trailers, and ok false when either is unknown, which refuses the call.
//
// Invoke never changes the user's index or tree outside the commit itself, except for
// the intent-to-add entries of new files, which it removes again if no commit follows.
type GitCommit struct {
	WS       *workspace.Workspace
	Approver Approver
	Set      *TouchSet
	Identity func() (sessionID, model string, ok bool)
}

// commitInput is the tool's one input field.
type commitInput struct {
	Message string `json:"message"`
}

// Name implements Tool.
func (t *GitCommit) Name() string { return "git_commit" }

// Description implements Tool.
func (t *GitCommit) Description() string {
	return "Commit the files changed by patches the user approved in this session, with the message you give. " +
		"Kirsch adds the Kirsch-Session and Kirsch-Model trailers. The user approves the message and the file list first. " +
		"This tool never stages other files, never pushes, and cannot amend or create an empty commit. " +
		"Use it only when the user asked you to commit."
}

// Schema implements Tool.
func (t *GitCommit) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "message": {
      "type": "string",
      "description": "The commit message: a subject line of at most 100 characters, then optionally a blank line and a body. Do not add Kirsch-Session or Kirsch-Model lines; Kirsch adds them."
    }
  },
  "required": ["message"],
  "additionalProperties": false
}`)
}

// commitRefusal is a reason to refuse before anything is committed. It becomes a
// tool_input_invalid result the model can act on.
type commitRefusal struct {
	reason string
}

// Error implements error.
func (e *commitRefusal) Error() string { return e.reason }

// refuse builds a commitRefusal.
func refuse(format string, args ...any) error {
	return &commitRefusal{reason: fmt.Sprintf(format, args...)}
}

// refusalResult is the result of a refusal made before anything was committed.
func refusalResult(reason string) Result {
	return Fail(KindToolInputInvalid, "git_commit: %s; nothing was committed", reason)
}

// cutRunes cuts s to at most n runes, ending in an ellipsis when it was cut.
func cutRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// cleanGitText turns an error from a git call into one line the model may read: the
// repository root is replaced by ".", the text is cleaned for display and cut to
// commitGitLineRunes runes (design 1.1).
func cleanGitText(err error, root string) string {
	s := err.Error()
	if len(root) > 1 {
		s = strings.ReplaceAll(s, root, ".")
	}
	return cutRunes(textsafe.SanitizeSingleLine(s), commitGitLineRunes)
}

// normaliseCommitMessage checks the message the model sent against the rules of
// design 4 and returns the text git will record: CRLF read as LF, trailing spaces and
// tabs removed from each line, leading and trailing blank lines removed, each run of
// blank lines collapsed to one, one newline at the end. It is the same change
// `--cleanup=whitespace` makes, so the text the user approves is the text git records
// and the post-check can compare them byte for byte. The error text names the rule
// that failed and its limit.
func normaliseCommitMessage(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errors.New("the message is not valid UTF-8")
	}
	if strings.ContainsRune(raw, 0) {
		return "", errors.New("the message holds a NUL byte")
	}
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
		case r == '\r':
			return "", errors.New("the message holds a carriage return that is not part of a line ending")
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Zl, r), unicode.Is(unicode.Zp, r):
			// Control and format characters (escape sequences, bidi overrides) and the
			// Unicode line separators: a log line must read as the user approved it.
			return "", fmt.Errorf("the message holds a control, format or line-separator character (U+%04X)", r)
		}
	}
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimRight(l, " \t")
		if l == "" && (len(lines) == 0 || lines[len(lines)-1] == "") {
			continue // leading blank lines, and the second of a run
		}
		lines = append(lines, l)
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return "", errors.New("the message is empty")
	}
	if n := utf8.RuneCountInString(lines[0]); n > commitSubjectMaxRunes {
		return "", fmt.Errorf("the subject line is %d characters; at most %d are allowed", n, commitSubjectMaxRunes)
	}
	if len(lines) > commitMessageMaxLines {
		return "", fmt.Errorf("the message has %d lines; at most %d are allowed", len(lines), commitMessageMaxLines)
	}
	msg := strings.Join(lines, "\n") + "\n"
	if len(msg) > commitMessageMaxBytes {
		return "", fmt.Errorf("the message is %d bytes; at most %d are allowed", len(msg), commitMessageMaxBytes)
	}
	for _, l := range lines {
		low := strings.ToLower(strings.TrimLeft(l, " \t"))
		for _, key := range []string{"kirsch-session:", "kirsch-model:"} {
			if strings.HasPrefix(low, key) {
				return "", fmt.Errorf("a line starts with %s; Kirsch adds the Kirsch-Session and Kirsch-Model lines itself, so remove it", key)
			}
		}
	}
	return msg, nil
}

// commitTrailers returns the two trailer lines Kirsch appends in their own final
// paragraph (design 4), written directly and never through git interpret-trailers,
// which honours trailer.* configuration. The session id must be in Kirsch's own form;
// the model string keeps [A-Za-z0-9._:/@+-], every other rune becomes "_", and it is
// cut to 200 bytes (every kept rune is one byte, so the cut cannot split a rune).
// ok false, or an empty value, is an error: a trailer is never blank.
func commitTrailers(sessionID, model string, ok bool) (string, error) {
	if !ok || sessionID == "" || model == "" {
		return "", errors.New("the session or the model is not known, so the trailers cannot be written")
	}
	if !commitSessionIDPattern.MatchString(sessionID) {
		return "", errors.New("the session id is not in the form Kirsch writes in a trailer")
	}
	var b strings.Builder
	for _, r := range model {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("._:/@+-", r):
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	clean := b.String()
	if len(clean) > 200 {
		clean = clean[:200]
	}
	return "Kirsch-Session: " + sessionID + "\nKirsch-Model: " + clean + "\n", nil
}

// commitOffer is what a commit would hold now: the eligible files, the touched files
// left out with their reasons, and which eligible files are new to git and need an
// intent-to-add entry before commit --only will name them.
type commitOffer struct {
	Files   []CommitFile
	Left    []CommitLeftOut
	Untrack []string
}

// commitLook is one pass of the preflight (design 3.4) and the eligibility read
// (design 3.3): the state of the repository the card is built from, or checked against.
type commitLook struct {
	head0 string
	// ref is the full symbolic ref HEAD names (refs/heads/x), as git printed it. The
	// approved branch is part of the proposal, so the second look and the post-check
	// compare this, not the shortened name.
	ref    string
	branch string
	offer  commitOffer
}

// Invoke implements Tool. It follows design 3: message rules, preflight, the offer, the
// card, a second look after the approval, the intent-to-add of new files, `commit
// --only`, the post-check that decides whether the commit counts as made, and the
// rollback of the intent-to-add entries when it does not.
func (t *GitCommit) Invoke(ctx context.Context, raw json.RawMessage) Result {
	var in commitInput
	if e := DecodeInput(raw, &in); e != nil {
		return Result{OK: false, Error: e, DisplaySummary: e.Message}
	}
	msg, err := normaliseCommitMessage(in.Message)
	if err != nil {
		return refusalResult(err.Error())
	}
	if t.WS == nil || t.Set == nil || t.Set.runner == nil || t.Approver == nil || t.Identity == nil {
		return Fail(KindInternal, "git_commit is not set up: it needs a workspace, an approver, a touched set and an identity")
	}
	sessionID, model, ok := t.Identity()
	trailers, err := commitTrailers(sessionID, model, ok)
	if err != nil {
		return refusalResult(err.Error())
	}
	final := msg + "\n" + trailers
	if !t.WS.IsGit {
		return refusalResult("this workspace is not a git repository")
	}
	root := t.WS.Root

	first, err := t.look(ctx, root)
	if err != nil {
		return lookResult(ctx, root, err, false)
	}
	if len(first.offer.Files) == 0 {
		return refusalResult("nothing to commit: " + leftSummary(first.offer.Left))
	}

	prop := &CommitProposal{
		Message: final,
		Branch:  first.branch,
		Files:   slices.Clone(first.offer.Files),
		LeftOut: slices.Clone(first.offer.Left),
		Notes:   []string{"git hooks: not run", "signing: not configured"},
	}
	noun := "files"
	if len(prop.Files) == 1 {
		noun = "file"
	}
	decision := t.Approver.Request(ctx, ApprovalRequest{
		ID:          ToolIDFrom(ctx),
		Operation:   policy.OperationCommit,
		Description: fmt.Sprintf("commit %d %s to %s", len(prop.Files), noun, textsafe.SanitizeSingleLine(prop.Branch)),
		Commit:      prop,
	})
	// A commit asks every time and is never granted for a session, so only a plain
	// allow commits; a session verdict reaching here would mean something upstream broke
	// that rule, and is refused.
	if decision != policy.DecisionAllow {
		return Fail(KindPolicyDenied, "commit rejected")
	}
	if ctx.Err() != nil {
		return Fail(KindCancelled, "cancelled during git commit: the turn was cancelled before the commit was made")
	}

	// The second look: the approval wait has no limit, so everything is checked again
	// and anything that differs from the card refuses the call (design 3.5). It runs
	// before the intent-to-add below, so it sees new files as the card did.
	second, err := t.look(ctx, root)
	if err != nil {
		return lookResult(ctx, root, err, true)
	}
	if second.head0 != first.head0 {
		return refusalResult("HEAD moved while the approval was open")
	}
	// The branch is part of what the user approved: a switch to another branch at the
	// same commit leaves head0 equal, so it is compared on its own.
	if second.ref != first.ref {
		from, to := branchNames(first.ref, second.ref)
		return refusalResult("the branch changed from " + from + " to " + to + " while the approval was open")
	}
	if d := offerDifference(first.offer, second.offer); d != "" {
		return refusalResult(d + " while the approval was open")
	}
	return t.commit(ctx, root, second, final)
}

// commit makes the commit the user approved (design 3.6) from the second look: the
// intent-to-add of new files, `commit --only`, the post-check and the rollback.
func (t *GitCommit) commit(ctx context.Context, root string, look *commitLook, final string) Result {
	r := t.Set.runner
	files := look.offer.Files
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}

	// commit --only refuses a path git does not know, so a new file first gets an
	// intent-to-add entry, which records only its name. A failed add may still have
	// written some entries (a cancel or an output cap can land after git wrote the
	// index), so the rollback runs for an add that failed too; resetting a path that
	// has no entry changes nothing.
	var added []string
	if len(look.offer.Untrack) > 0 {
		added = look.offer.Untrack
		if _, err := r.commitGit(ctx, root, "add", append([]string{"--intent-to-add", "--"}, added...)...); err != nil {
			return t.abort(ctx, root, added, gitFailed(ctx, root, err))
		}
	}

	// An error from a step ends the run there. The commit is attempted only when the
	// steps before it passed.
	var commitErr error
	ranCommit := false
	if err := r.stepErr("after-add"); err != nil {
		commitErr = err
	} else if err := r.stepErr("before-commit"); err != nil {
		commitErr = err
	} else {
		ranCommit = true
		args := append(slices.Clone(commitCommitPrefix), final, "--")
		_, commitErr = r.commitGit(ctx, root, "commit", append(args, paths...)...)
		if err := r.stepErr("after-commit"); err != nil && commitErr == nil {
			commitErr = err
		}
	}
	if !ranCommit {
		return t.abort(ctx, root, added, gitFailed(ctx, root, commitErr))
	}

	check, err := t.postCheck(ctx, root, look.head0, look.ref, final, files)
	switch {
	case err != nil:
		return t.abort(ctx, root, added, Fail(KindInternal,
			"git commit may have been made but this tool could not verify it (%s); look at the history with git log; the tool changed nothing after that",
			cleanGitText(err, root)))
	case check.branchChanged:
		// HEAD names another branch (or none), so what it points at says nothing about the
		// approved branch. The call cannot say whether it made a commit or where, so it
		// states only what it read. The commit is counted as not made: the set keeps its
		// entries. When git itself failed (commitErr), the result keeps that: a cancelled
		// turn reads as a cancel, and git's own error line is in the message, because it
		// may show that no commit was made at all (review 5a-3p, W1).
		now, was := branchNames(check.branchNow, look.ref)
		named := "HEAD is now detached"
		if check.branchNow != "" {
			named = "HEAD now names " + now
		}
		var res Result
		switch {
		case commitErr != nil && ctx.Err() != nil:
			res = Fail(KindCancelled,
				"cancelled during git commit, and %s and not the approved branch %s, so this tool cannot say whether a commit was made or where; look with git log and git reflog on both branches; the tool did not change them",
				named, was)
		case commitErr != nil:
			res = Fail(KindInternal,
				"git commit failed (%s), and %s and not the approved branch %s; if it made a commit, this tool cannot confirm where it landed; look with git log and git reflog on both branches; the tool did not change them",
				cleanGitText(commitErr, root), named, was)
		default:
			res = Fail(KindInternal,
				"git commit ran, but %s and not the approved branch %s, so this tool cannot confirm where its commit landed; look with git log and git reflog on both branches; the tool did not change them",
				named, was)
		}
		return t.abort(ctx, root, added, res)
	case check.made:
		// Made by this call, even if git returned an error: a cancel can land after the
		// commit completed (design 3.6).
		return t.succeeded(ctx, look, check.oid, final)
	case !check.moved:
		if commitErr == nil {
			commitErr = errors.New("git reported success but HEAD did not move")
		}
		return t.abort(ctx, root, added, gitFailed(ctx, root, commitErr))
	default:
		return t.abort(ctx, root, added, Fail(KindInternal,
			"a commit %s exists on HEAD but it is not the commit this call made, or its file list or message differs from the approved one: %s. Review it with git show; the tool did not change it",
			shortOID(check.oid), strings.Join(check.problems, "; ")))
	}
}

// gitFailed is the result for a git call that failed with err, or a step that failed:
// cancelled when the turn's context is done, internal_error otherwise.
func gitFailed(ctx context.Context, root string, err error) Result {
	if ctx.Err() != nil {
		return Fail(KindCancelled, "cancelled during git commit")
	}
	return Fail(KindInternal, "git commit failed: %s", cleanGitText(err, root))
}

// lookResult maps an error of look to the tool's result. A done context is a cancel,
// a refusal is tool_input_invalid, anything else is internal. secondLook words the
// refusal as a change during the approval.
func lookResult(ctx context.Context, root string, err error, secondLook bool) Result {
	if ctx.Err() != nil {
		return Fail(KindCancelled, "cancelled during git commit")
	}
	var ref *commitRefusal
	if errors.As(err, &ref) {
		if secondLook {
			return refusalResult(ref.reason + " while the approval was open")
		}
		return refusalResult(ref.reason)
	}
	return Fail(KindInternal, "git commit failed: %s", cleanGitText(err, root))
}

// branchNames words two full refs for a message, each as the branch name without
// "refs/heads/" and cleaned for one line. When the short names are equal (two refs that
// differ only in their prefix) the full refs are given instead, so the message never
// says that a name changed to itself.
func branchNames(a, b string) (string, string) {
	sa, sb := strings.TrimPrefix(a, "refs/heads/"), strings.TrimPrefix(b, "refs/heads/")
	if sa == sb {
		sa, sb = a, b
	}
	return textsafe.SanitizeSingleLine(sa), textsafe.SanitizeSingleLine(sb)
}

// shortOID is the first 12 characters of an object id.
func shortOID(oid string) string {
	if len(oid) > 12 {
		return oid[:12]
	}
	return oid
}

// abort removes the intent-to-add entries the call added, on a context a cancel does not
// stop, and returns res. If the removal fails it says so in the result and names the
// command that clears the entries; the set keeps its paths, and a later call leaves a
// path with such an entry out (design 3.6).
func (t *GitCommit) abort(ctx context.Context, root string, added []string, res Result) Result {
	if len(added) == 0 {
		return res
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitCleanupTimeout)
	defer cancel()
	_, err := t.Set.runner.commitGit(rctx, root, "reset", append([]string{"-q", "--"}, added...)...)
	if err == nil {
		return res
	}
	quoted := make([]string, len(added))
	for i, p := range added {
		quoted[i] = shellQuote(textsafe.SanitizeSingleLine(p))
	}
	note := fmt.Sprintf("; these paths still carry an intent-to-add entry (%s): run git reset -q -- %s",
		cleanGitText(err, root), strings.Join(quoted, " "))
	return Fail(KindInternal, "%s%s", messageOf(res), note)
}

// messageOf returns a failed result's message.
func messageOf(res Result) string {
	if res.Error != nil {
		return res.Error.Message
	}
	return res.DisplaySummary
}

// shellQuote quotes s for a POSIX shell, so the command in a failure message can be
// pasted.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// commitCheck is what the post-check found: the id HEAD now names, whether it is the
// commit this call made, whether HEAD moved at all, and what differed when it did not
// count. When branchChanged is set HEAD no longer names the approved branch, branchNow
// is the full ref it names ("" when detached), and nothing else was read: the call
// cannot tell where its commit landed.
type commitCheck struct {
	oid           string
	made          bool
	moved         bool
	problems      []string
	branchChanged bool
	branchNow     string
}

// postCheck decides whether the commit counts as made by this call (design 3.6): HEAD
// still names the approved branch (ref, the full symbolic ref), read first; the commit
// at HEAD has exactly one parent, head0; its message is byte-equal to the approved final
// message; and its file list is exactly the approved one. All four
// reads run on a context a cancel does not stop, under one shared 10 second budget,
// and cat-file and diff-tree name the id rev-parse printed, never the word HEAD, so a
// commit another process lands between the reads cannot make them describe different
// commits. An error means the check could not be made.
func (t *GitCommit) postCheck(ctx context.Context, root, head0, ref, final string, files []CommitFile) (commitCheck, error) {
	r := t.Set.runner
	bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitCleanupTimeout)
	defer cancel()

	// HEAD must still name the approved branch: the commit counts as made on the
	// branch the card showed. A detached HEAD (exit status 1) is a difference too. This
	// is read before rev-parse, so a switch made after the commit is seen before HEAD's
	// id is read through the new branch: once HEAD names another branch the id says
	// nothing about the approved one, and the call cannot know where its commit landed.
	// (A switch in the instant between the two reads is not covered: reading the
	// approved ref by name would need another allow-list form.)
	now, err := r.commitGit(bctx, root, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		var exit *exec.ExitError
		if bctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return commitCheck{}, err
		}
		now = "" // detached: it names no branch
	}
	if now = strings.TrimSpace(now); now != ref {
		return commitCheck{branchChanged: true, branchNow: now}, nil
	}

	out, err := r.commitGit(bctx, root, "rev-parse", "HEAD")
	if err != nil {
		return commitCheck{}, err
	}
	oid := strings.TrimSpace(out)
	if !isFullOID(oid) {
		return commitCheck{}, errors.New("rev-parse HEAD did not print an object id")
	}
	if oid == head0 {
		return commitCheck{oid: oid}, nil
	}
	check := commitCheck{oid: oid, moved: true}

	obj, err := r.commitGit(bctx, root, "cat-file", "commit", oid)
	if err != nil {
		return commitCheck{}, err
	}
	header, body, _ := strings.Cut(obj, "\n\n")
	var parents []string
	for _, line := range strings.Split(header, "\n") {
		if p, ok := strings.CutPrefix(line, "parent "); ok {
			parents = append(parents, p)
		}
	}
	if len(parents) != 1 || parents[0] != head0 {
		check.problems = append(check.problems, fmt.Sprintf("it has %d parent(s) and is not directly on the commit HEAD was at when the card was shown", len(parents)))
	}
	if body != final {
		check.problems = append(check.problems, "its message differs from the approved one")
	}

	listing, err := r.commitGit(bctx, root, "diff-tree", append(slices.Clone(commitDiffTreeForm), oid)...)
	if err != nil {
		return commitCheck{}, err
	}
	check.problems = append(check.problems, fileListProblems(listing, files)...)
	check.made = len(check.problems) == 0
	return check, nil
}

// fileListProblems compares the `diff-tree -z --name-status` listing with the approved
// files and describes each difference, at most five. A type change counts as a
// modification, as it does in the offer.
func fileListProblems(listing string, approved []CommitFile) []string {
	got := make(map[string]string)
	tokens := strings.Split(strings.TrimSuffix(listing, "\x00"), "\x00")
	if listing == "" {
		tokens = nil
	}
	if len(tokens)%2 != 0 {
		return []string{"git printed a file list this tool cannot read"}
	}
	for i := 0; i+1 < len(tokens); i += 2 {
		status := tokens[i]
		if status == "T" {
			status = "M"
		}
		got[tokens[i+1]] = status
	}
	var problems []string
	for _, f := range approved {
		switch s, ok := got[f.Path]; {
		case !ok:
			problems = append(problems, "approved file "+textsafe.SanitizeSingleLine(f.Path)+" is not in it")
		case s != f.Status:
			problems = append(problems, fmt.Sprintf("%s has status %s, approved as %s", textsafe.SanitizeSingleLine(f.Path), s, f.Status))
		}
		delete(got, f.Path)
	}
	extra := make([]string, 0, len(got))
	for p := range got {
		extra = append(extra, p)
	}
	sort.Strings(extra)
	for _, p := range extra {
		problems = append(problems, "unapproved file "+textsafe.SanitizeSingleLine(p)+" is in it")
	}
	if len(problems) > 5 {
		problems = append(problems[:5], fmt.Sprintf("and %d more differences", len(problems)-5))
	}
	return problems
}

// succeeded forgets the committed paths, fills the CommitOutcome and builds the
// result text (design 1.1).
func (t *GitCommit) succeeded(ctx context.Context, look *commitLook, oid, final string) Result {
	paths := make([]string, len(look.offer.Files))
	for i, f := range look.offer.Files {
		paths[i] = f.Path
	}
	t.Set.Forget(paths)
	subject, _, _ := strings.Cut(final, "\n")
	if out := commitOutcomeFrom(ctx); out != nil {
		*out = CommitOutcome{ID: oid, Subject: subject, Files: slices.Clone(paths)}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "committed %s on %s: %s\n", shortOID(oid), textsafe.SanitizeSingleLine(look.branch), textsafe.SanitizeSingleLine(subject))
	fmt.Fprintf(&b, "files (%d):\n", len(look.offer.Files))
	lines := make([]string, len(look.offer.Files))
	for i, f := range look.offer.Files {
		lines[i] = fmt.Sprintf("  %s %s", f.Status, textsafe.SanitizeSingleLine(f.Path))
	}
	writeCapped(&b, lines)
	if len(look.offer.Left) > 0 {
		fmt.Fprintf(&b, "not committed (%d):\n", len(look.offer.Left))
		lines = make([]string, len(look.offer.Left))
		for i, l := range look.offer.Left {
			lines[i] = fmt.Sprintf("  %s: %s", textsafe.SanitizeSingleLine(l.Path), l.Reason)
		}
		writeCapped(&b, lines)
	}
	b.WriteString("not pushed: git_commit never pushes\n")
	return OKResult(b.String(), fmt.Sprintf("committed %s · %d files", shortOID(oid), len(look.offer.Files)), false)
}

// writeCapped writes lines, at most commitListCap of them and then a line saying how
// many more there were.
func writeCapped(b *strings.Builder, lines []string) {
	for i, l := range lines {
		if i == commitListCap {
			fmt.Fprintf(b, "  … and %d more\n", len(lines)-commitListCap)
			return
		}
		b.WriteString(l)
		b.WriteByte('\n')
	}
}

// leftSummary words the left-out list for the refusal of an empty offer, naming at most
// five paths.
func leftSummary(left []CommitLeftOut) string {
	if len(left) == 0 {
		return "no files have been changed by approved patches in this session"
	}
	var parts []string
	for i, l := range left {
		if i == 5 {
			parts = append(parts, fmt.Sprintf("and %d more", len(left)-5))
			break
		}
		parts = append(parts, textsafe.SanitizeSingleLine(l.Path)+" ("+l.Reason+")")
	}
	return "every touched file is left out: " + strings.Join(parts, ", ")
}

// offerDifference describes how the offer of the second look differs from the one the
// card showed, or returns "" when it is the same in every path, status and reason.
func offerDifference(was, now commitOffer) string {
	if slices.Equal(was.Files, now.Files) && slices.Equal(was.Left, now.Left) {
		return ""
	}
	state := func(o commitOffer) map[string]string {
		m := make(map[string]string)
		for _, f := range o.Files {
			m[f.Path] = "commit " + f.Status
		}
		for _, l := range o.Left {
			m[l.Path] = "left out: " + l.Reason
		}
		return m
	}
	a, b := state(was), state(now)
	var changed []string
	for p, s := range a {
		if b[p] != s {
			changed = append(changed, p)
		}
	}
	for p := range b {
		if _, ok := a[p]; !ok {
			changed = append(changed, p)
		}
	}
	sort.Strings(changed)
	for i, p := range changed {
		changed[i] = textsafe.SanitizeSingleLine(p)
	}
	if len(changed) > 3 {
		changed = append(changed[:3], "…")
	}
	return "the file list changed (" + strings.Join(changed, ", ") + ")"
}

// look runs the preflight of design 3.4 in its order, all read-only, then reads the
// eligibility of design 3.3. It returns a *commitRefusal for a reason to refuse, the
// context's error when the turn was cancelled, and another error for a call that
// could not be made as designed. The first look builds the card from it and the second
// look repeats it after the approval, so both read the same things.
func (t *GitCommit) look(ctx context.Context, root string) (*commitLook, error) {
	r := t.Set.runner
	git := func(sub string, args ...string) (string, error) {
		return r.commitGit(ctx, root, sub, args...)
	}
	// readFail is the error for a read that could not be made: a check that cannot be
	// made refuses (the m8-d5 rule), and a done context is a cancel.
	readFail := func(what string, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errCommitSubcommand) {
			return err
		}
		return refuse("could not read %s: %s", what, cleanGitText(err, root))
	}
	exitCode := func(err error) int {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode()
		}
		return -1
	}

	// 1. The top level of the repository: pathspecs, status paths and the commit's own
	// paths would each need translating below it (Q12).
	prefix, err := git("rev-parse", "--show-prefix")
	if err != nil {
		return nil, readFail("the repository", err)
	}
	if strings.TrimSpace(prefix) != "" {
		return nil, refuse("the workspace is below the top level of its repository; this tool commits only from the top level")
	}
	// 2. Not detached (Q19).
	ref, err := git("symbolic-ref", "-q", "HEAD")
	if err != nil {
		if ctx.Err() == nil && exitCode(err) == 1 {
			return nil, refuse("HEAD is detached; check out a branch first")
		}
		return nil, readFail("HEAD", err)
	}
	branch := strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/")
	// 3. Not unborn (Q13).
	if _, err := git("rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		if ctx.Err() == nil && exitCode(err) == 1 {
			return nil, refuse("the repository has no commits yet; make the first commit by hand")
		}
		return nil, readFail("HEAD", err)
	}
	// 4. No operation in progress.
	for _, name := range commitStateNames {
		out, err := git("rev-parse", "--git-path", name)
		if err != nil {
			return nil, readFail("the repository state", err)
		}
		p := strings.TrimSpace(out)
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		if _, err := os.Lstat(p); err == nil {
			return nil, refuse("a merge, rebase, cherry-pick, revert or bisect is in progress (%s exists)", name)
		}
	}
	// 5. No configuration that runs code or reaches a remote.
	if err := r.checkConfig(ctx, root); err != nil {
		var refusal *commitConfigRefusal
		if errors.As(err, &refusal) {
			return nil, refuse("%s", refusal.Error())
		}
		return nil, readFail("the git configuration", err)
	}
	// 6. An identity git did not have to guess.
	for _, v := range commitIdentVars {
		if _, err := git("var", v); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, refuse("git has no user.name and user.email for this repository; set them and ask again")
		}
	}
	// 7. Signing is not configured: Kirsch neither signs nor overrides it. Any outcome
	// other than unset or a valid false refuses, an invalid value included (S4).
	out, err := git("config", "--type=bool", "--get", "commit.gpgsign")
	switch {
	case err == nil && strings.TrimSpace(out) == "false":
	case err != nil && ctx.Err() == nil && exitCode(err) == 1:
	default:
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, refuse("commit signing is configured or could not be read; commit by hand, or turn it off for this repository")
	}
	// 8. Something was touched.
	snap := t.Set.snapshot()
	if len(snap) == 0 {
		return nil, refuse("nothing to commit: no files have been changed by approved patches in this session")
	}
	// 9. The eligibility read, with HEAD read once for the post-check.
	headOut, err := git("rev-parse", "HEAD")
	if err != nil {
		return nil, readFail("HEAD", err)
	}
	head0 := strings.TrimSpace(headOut)
	if !isFullOID(head0) {
		return nil, refuse("could not read the commit HEAD names")
	}
	offer, err := t.buildOffer(ctx, root, snap, readFail)
	if err != nil {
		return nil, err
	}
	return &commitLook{head0: head0, ref: strings.TrimSpace(ref), branch: branch, offer: offer}, nil
}

// bytesOfPaths is the length of the paths as arguments, one separator each.
func bytesOfPaths(paths []string) int {
	n := 0
	for _, p := range paths {
		n += len(p) + 1
	}
	return n
}

// linkInPath reports whether any component of rel below root is a symbolic link,
// the leaf included. A missing component ends the walk: nothing below it can be a link.
func linkInPath(root, rel string) bool {
	cur := root
	for _, part := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// entryReason is the first reason the set itself gives for leaving e out of a commit
// (design 3.3 layer 1): a name collision, a sticky Left, a Before that was not clean,
// or a fingerprint that is unknown or differs from the one taken after the last patch.
// It returns "" when the entry stays in.
func entryReason(ctx context.Context, root string, e touchEntry) string {
	switch {
	case e.Collision != "":
		return e.Collision
	case e.Left != "":
		return e.Left
	case e.Before == baseDirty:
		return leftDirtyBefore
	case e.Before == baseUnknown:
		return leftUnknownBefore
	case e.After == fpUnknown:
		return leftNotFingerprinted
	}
	if touchFingerprint(ctx, filepath.Join(root, filepath.FromSlash(e.Path))) != e.After {
		return leftChangedAfter
	}
	return ""
}

// buildOffer builds the offer in the four layers of design 3.3, each only shrinking it:
// the set's own reasons, a symbolic link in the path, a gitlink, and one status read.
// readFail words an error of a git read as the look does.
func (t *GitCommit) buildOffer(ctx context.Context, root string, snap []touchEntry, readFail func(string, error) error) (commitOffer, error) {
	r := t.Set.runner
	var left []CommitLeftOut
	leave := func(path, reason string) { left = append(left, CommitLeftOut{Path: path, Reason: reason}) }

	// Layers 1 and 2.
	var cand []string
	for _, e := range snap {
		if reason := entryReason(ctx, root, e); reason != "" {
			leave(e.Path, reason)
			continue
		}
		if linkInPath(root, e.Path) {
			leave(e.Path, leftUnderLink)
			continue
		}
		cand = append(cand, e.Path)
	}
	if ctx.Err() != nil {
		return commitOffer{}, ctx.Err()
	}
	if len(cand) > commitMaxFiles {
		return commitOffer{}, refuse("%d files is more than the %d this tool commits at once", len(cand), commitMaxFiles)
	}
	if bytesOfPaths(cand) > commitMaxPathBytes {
		return commitOffer{}, refuse("the file names are longer than the %d bytes this tool commits at once", commitMaxPathBytes)
	}

	var files []CommitFile
	var untracked []string
	if len(cand) > 0 {
		// Layer 3: a gitlink. `git commit -- sub/file` is an error in git, so the path is
		// filtered here and not left to fail the whole commit. The read is the one Begin
		// makes; a cap hit refuses, since a gitlink could be in the part not read.
		specs := gitlinkSpecs(cand)
		if bytesOfPaths(specs) > 3*commitMaxPathBytes {
			return commitOffer{}, refuse("the index listing is too large to read safely")
		}
		out, err := r.commitGit(ctx, root, "ls-files", append([]string{"--stage", "-z", "--"}, specs...)...)
		if err != nil {
			if errors.Is(err, errCommitOutputCap) {
				return commitOffer{}, refuse("the index listing is too large to read safely")
			}
			return commitOffer{}, readFail("the index", err)
		}
		links := gitlinksIn(out)
		var rest []string
		for _, q := range cand {
			switch {
			case slices.Contains(links, q):
				leave(q, leftIsSubmodule)
			case insideAny(q, links):
				leave(q, leftInSubmodule)
			default:
				rest = append(rest, q)
			}
		}
		cand = rest
	}
	if len(cand) > 0 {
		// Layer 4: one status read.
		out, err := r.commitGit(ctx, root, "status", append(slices.Clone(commitStatusPrefix), cand...)...)
		if err != nil {
			if errors.Is(err, errCommitOutputCap) {
				return commitOffer{}, refuse("the status listing is too large to read safely")
			}
			return commitOffer{}, readFail("the status of the files", err)
		}
		f, l, u, err := judgeStatus(out, cand)
		if err != nil {
			return commitOffer{}, err
		}
		files, left, untracked = f, append(left, l...), u
	}

	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	sort.Slice(left, func(i, j int) bool { return left[i].Path < left[j].Path })
	sort.Strings(untracked)
	return commitOffer{Files: files, Left: left, Untrack: untracked}, nil
}

// judgeStatus reads the output of the one status call over cand and decides each path by
// the table of design 3.3, comparing names exactly: a status entry that differs from a
// set path only by pathkey.Key is left out and never swapped in. It returns the eligible
// files, the left-out ones and, of the eligible, those that are untracked (need an
// intent-to-add entry). An entry that is a folder or a nested repository, or an unmerged
// one, refuses the whole call.
func judgeStatus(out string, cand []string) (files []CommitFile, left []CommitLeftOut, untracked []string, err error) {
	groups := make(map[string][]string)
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		if len(rec) < 4 || rec[2] != ' ' {
			return nil, nil, nil, refuse("git printed a status line this tool cannot read")
		}
		groups[rec[3:]] = append(groups[rec[3:]], rec[:2])
	}
	byKey := make(map[string]string, len(cand))
	inCand := make(map[string]bool, len(cand))
	for _, q := range cand {
		inCand[q] = true
		byKey[pathkey.Key(q)] = q
	}
	spelled := make(map[string]string) // set path -> the spelling git printed
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if inCand[name] {
			continue
		}
		q, ok := byKey[pathkey.Key(name)]
		if !ok {
			return nil, nil, nil, refuse("%s is now a folder or a nested repository", textsafe.SanitizeSingleLine(name))
		}
		spelled[q] = name
	}

	for _, q := range cand {
		if name, ok := spelled[q]; ok {
			left = append(left, CommitLeftOut{Path: q, Reason: "git lists it as " + textsafe.SanitizeSingleLine(name)})
			continue
		}
		xys := groups[q]
		switch len(xys) {
		case 0:
			left = append(left, CommitLeftOut{Path: q, Reason: leftNoChange})
			continue
		case 1:
		default:
			left = append(left, CommitLeftOut{Path: q, Reason: leftManyEntries})
			continue
		}
		xy := xys[0]
		if strings.Contains(xy, "U") || xy == "AA" || xy == "DD" {
			return nil, nil, nil, refuse("%s has an unmerged entry", textsafe.SanitizeSingleLine(q))
		}
		status, reason := statusDecision(xy)
		if reason != "" {
			left = append(left, CommitLeftOut{Path: q, Reason: reason})
			continue
		}
		files = append(files, CommitFile{Path: q, Status: status})
		if xy == "??" {
			untracked = append(untracked, q)
		}
	}
	return files, left, untracked, nil
}

// statusDecision judges one status entry XY of one path by the table of design 3.3. It
// returns the commit status ("M", "A" or "D") when the path is eligible, or the reason
// it is left out. Only an entry with exactly one non-blank column of M, T, D or A, or
// "??", is eligible; an intent-to-add entry (" A"), staged and unstaged changes that
// differ, and anything else are left out.
func statusDecision(xy string) (status, reason string) {
	isCol := func(c byte) bool { return strings.IndexByte("MTDA", c) >= 0 }
	letter := func(c byte) string {
		switch c {
		case 'T':
			return "M"
		default:
			return string(c)
		}
	}
	x, y := xy[0], xy[1]
	switch {
	case xy == "??":
		return "A", ""
	case xy == " A":
		return "", leftIntentToAdd
	case x == ' ' && isCol(y):
		return letter(y), ""
	case y == ' ' && isCol(x):
		return letter(x), ""
	case isCol(x) && isCol(y):
		return "", leftStagedDiffers
	default:
		return "", "unexpected status " + textsafe.SanitizeSingleLine(xy)
	}
}
