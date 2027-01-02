package workspace

// The git side of --worktree (m8-d5, step A; design note
// plan/milestones/m8-d5-worktree-design.md). This file makes or reuses a linked
// worktree at <main root>/.kirsch/worktrees/<name> on the branch kirsch/<name>
// and returns a Workspace rooted in it. It writes to the repository, so every
// git call here goes through one helper (worktreeRunner.run) that filters the
// environment and carries one fixed flag list; none uses IsGit, GitDirs, git or
// DirtyCount, whose environment is not filtered that way and which stay as they
// are for every run without --worktree.
//
// Nothing here ever removes, prunes, unlocks or forces: a half-made worktree is
// reported and refused on the next start, never deleted.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/djm56/kirsch/internal/pathkey"
	"github.com/djm56/kirsch/internal/textsafe"
)

// WorktreeMode says what OpenWorktree may do when nothing is at the worktree path.
type WorktreeMode int

const (
	// ModeCreateOrReuse is a start: an existing worktree is reused, and a missing
	// one is created.
	ModeCreateOrReuse WorktreeMode = iota
	// ModeReuseOnly is a resume: an existing worktree is reused and a missing one
	// is refused before anything is written (design note, review 3-f W-3). A typo
	// in the name then makes no branch and no worktree.
	ModeReuseOnly
)

// Refusal checks, the Check field of a WorktreeError. A test or a caller can
// match on these instead of on message text.
const (
	CheckName           = "name"            // the name breaks the rules of 2.1 or 2.2
	CheckNotRepository  = "not-repository"  // 3.1 rule 1: not inside a repository work tree
	CheckNotTopLevel    = "not-top-level"   // 3.1 rule 2: the root is not the repository top level
	CheckLinkedWorktree = "linked-worktree" // 3.1 rule 3: the root is itself a linked worktree
	CheckNoCommit       = "no-commit"       // 3.1 rule 4: HEAD does not resolve to a commit
	CheckKirschFolder   = "kirsch-folder"   // 3.1 rule 5 and 3.3 rule 1: a link or a file where a folder belongs
	CheckNotIgnored     = "not-ignored"     // 3.1 rule 6: the worktree path is not ignored by git
	CheckPartialClone   = "partial-clone"   // 3.1 rule 7: a partial clone
	CheckBranchExists   = "branch-exists"   // 3.2: kirsch/<name> already exists
	CheckPathExists     = "path-exists"     // 2.3: a generated name met an existing path
	CheckFilter         = "filter"          // 3.4: a smudge or process filter is configured
	CheckHookCommand    = "hook-command"    // 3.4: a hook.<name>.command is configured
	CheckIdentity       = "identity"        // 3.2 step 3: the new folder is not what git was asked for
	CheckMissing        = "missing"         // reuse-only mode and nothing at the path
	CheckNotRegistered  = "not-registered"  // 3.3 rule 2: git does not list the folder as a worktree
	CheckState          = "state"           // 3.3 rule 3: bare, detached, locked, prunable or on another branch
	CheckPointer        = "pointer"         // 3.3 rule 4: the .git file names another repository
	CheckIncomplete     = "incomplete"      // 3.3 rule 5: creation stopped before the files were filled in
	CheckSameAsMain     = "same-as-main"    // 3.3 rule 6: the path is the main root
	CheckGit            = "git"             // a git call failed; Msg holds git's cleaned message
	CheckSeam           = "seam"            // an error injected by a test
)

// WorktreeError is a refusal of --worktree. Msg is the reason, safe to print
// after "kirsch run: worktree: ". Check names the failed check (the Check
// constants), and Err, when set, is the underlying error (a cancelled context,
// for one).
type WorktreeError struct {
	Check string
	Msg   string
	Err   error
}

// Error returns the reason.
func (e *WorktreeError) Error() string { return e.Msg }

// Unwrap returns the underlying error, or nil.
func (e *WorktreeError) Unwrap() error { return e.Err }

// refuse makes a WorktreeError with a formatted reason.
func refuse(check, format string, a ...any) *WorktreeError {
	return &WorktreeError{Check: check, Msg: fmt.Sprintf(format, a...)}
}

// WorktreeResult is what OpenWorktree hands back on success.
type WorktreeResult struct {
	// Name is the worktree name, the generated one when "auto" was asked for.
	Name string
	// Branch is "kirsch/<name>".
	Branch string
	// RelPath is ".kirsch/worktrees/<name>", slash-separated, the form the
	// session record and the notices carry. The absolute path is never recorded.
	RelPath string
	// Path is the absolute path of the worktree, symlinks resolved.
	Path string
	// Base is the full commit id: the commit the branch was made at when Created,
	// or the worktree's current HEAD when it was reused.
	Base string
	// Created is true when this call made the worktree.
	Created bool
	// MainDirty is the number of uncommitted entries in the main checkout, read
	// after the filter checks (design note section 4), for the "not carried"
	// notice. It is -1 when it was not read: a reuse, or a status that failed.
	MainDirty int
	// Workspace is the worktree as a workspace: Root and CanonicalRoot are the
	// worktree's. Everything after the start uses it, not the main workspace.
	Workspace *Workspace
}

// Name rules, design note section 2.
const (
	maxWorktreeNameLen = 40
	// AutoWorktreeName is the reserved word that asks for a generated name.
	AutoWorktreeName = "auto"
	worktreeBranchNS = "kirsch/"
	worktreeRelDir   = ".kirsch/worktrees"
)

// reservedWorktreeNames are refused as real names (2.2). Compared after pathkey.Key.
var reservedWorktreeNames = []string{
	AutoWorktreeName, "head", "main", "master", "develop", "development", "staging", "true", "false",
}

// ValidateWorktreeName is the name rule (2.1 and 2.2), a function of the string
// alone that runs before any file or git call. A name is 1 to 40 characters from
// a-z, 0-9, "-" and "_", starting with a letter or digit, and is not one of the
// reserved words (auto, head, main, master, develop, development, staging, true,
// false). Nothing else passes: no dot, so no "..", no leading dot and no ".lock"
// ending; no slash or backslash; no space; no upper case; no non-ASCII. A leading
// dash is refused by the first-character rule, so a name is never read as a git
// option. It returns a *WorktreeError with Check CheckName, or nil. "auto" is
// refused here: it is a word for OpenWorktree to turn into a generated name, not
// a name.
func ValidateWorktreeName(name string) error {
	if name == "" {
		return refuse(CheckName, "the worktree name is empty; give a name, or auto for a generated one")
	}
	if len(name) > maxWorktreeNameLen {
		return refuse(CheckName, "the worktree name is longer than %d characters", maxWorktreeNameLen)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		letterOrDigit := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if letterOrDigit || (i > 0 && (c == '-' || c == '_')) {
			continue
		}
		return refuse(CheckName, "the worktree name %s is not allowed: use 1 to %d characters from a-z, 0-9, - and _, starting with a letter or digit; "+
			"if you meant a task, the flag takes a name (--worktree auto asks for a generated one)", quoteName(name), maxWorktreeNameLen)
	}
	key := pathkey.Key(name)
	for _, r := range reservedWorktreeNames {
		if key == r {
			return refuse(CheckName, "the worktree name %s is reserved", quoteName(name))
		}
	}
	return nil
}

// quoteName shows a refused name without letting a control character reach a
// terminal, cut to a length that keeps the message to one line.
func quoteName(name string) string {
	s := textsafe.SanitizeSingleLine(name)
	if utf8.RuneCountInString(s) > 60 {
		s = string([]rune(s)[:60]) + "..."
	}
	return `"` + s + `"`
}

// GenerateWorktreeName makes the name "auto" stands for: wt-<yyyymmdd>-<hhmmss>-<4
// hex>, the UTC time of now and two random bytes, 23 characters, valid by
// ValidateWorktreeName. It returns an error only when the system's random source
// fails.
func GenerateWorktreeName(now time.Time) (string, error) {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate a worktree name: %w", err)
	}
	return "wt-" + now.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:]), nil
}

// worktreeFlags is the one flag list every git call of this file carries (design
// note 5.1), built in one place so no call can miss a flag: no optional index
// refresh and no fsmonitor; the null device as core.hooksPath, which stops the
// traditional hook files and a hooksPath that points at a tracked folder; and the
// per-event switch of the three events a create can fire, which also stops a
// hook configured with hook.<name>.command on a git that has the switch.
func worktreeFlags() []string {
	return GitCallFlags("post-checkout", "reference-transaction", "post-index-change")
}

// GitCallFlags is the shared flag list of every git call that must run no hook
// (m8-d5 and m8-d9): no optional index refresh and no fsmonitor; the null device as
// core.hooksPath, which stops the traditional hook files and a hooksPath that
// points at a tracked folder; and one hook.<event>.enabled=false switch for each
// event given, which also stops a hook configured with hook.<name>.command on a
// git that has the switch. The list is built fresh on each call, so a caller may
// append to it.
func GitCallFlags(events ...string) []string {
	flags := []string{
		"--no-optional-locks",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
	}
	for _, event := range events {
		flags = append(flags, "-c", "hook."+event+".enabled=false")
	}
	return flags
}

// worktreeKeptEnv are the only GIT_ variables worktreeEnv keeps (5.2): they choose
// which config files git reads and carry no value into the command line.
var worktreeKeptEnv = map[string]bool{
	"GIT_CONFIG_GLOBAL":   true,
	"GIT_CONFIG_SYSTEM":   true,
	"GIT_CONFIG_NOSYSTEM": true,
}

// worktreeEnv is the environment of every m8-d5 git call: GitCallEnv, kept under
// its m8-d5 name because the m8-d5 tests call it.
func worktreeEnv(env []string) []string { return GitCallEnv(env) }

// GitCallEnv returns env with every variable whose name starts with GIT_ removed,
// except GIT_CONFIG_GLOBAL, GIT_CONFIG_SYSTEM and GIT_CONFIG_NOSYSTEM, and then
// GIT_TERMINAL_PROMPT=0 (git never waits on a prompt) and GIT_NO_LAZY_FETCH=1 (no
// call fetches a missing object from a promisor remote, on a git that honours it)
// set. It is the shared environment policy of every git call that must run no
// hook and take no configuration passed in through the environment (m8-d5 and
// m8-d9). Removing by prefix
// is the restrictive reading: a variable git adds later is gone too. The names
// are compared in upper case so a platform that folds case cannot slip a spelling
// through. env is not changed.
func GitCallEnv(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, "GIT_") && !worktreeKeptEnv[upper] {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
}

// Limits of one git call.
const (
	worktreeGitTimeout = 2 * time.Minute
	worktreeGitWait    = 5 * time.Second
	worktreeOutCap     = 8 << 20
	worktreeErrCap     = 64 << 10
	maxGitNoteRunes    = 200
)

// worktreeCall is one recorded git call, for the test seam.
type worktreeCall struct {
	// Dir is the directory given to -C.
	Dir string
	// Args is everything after "-C <Dir>": the flag list, any pins, then the
	// subcommand and its arguments, before argv could change it.
	Args []string
	// Env is the environment the child got.
	Env []string
}

// worktreeSeam lets a test watch and steer the create path. A nil seam (every
// production call) does nothing. It exists because several claims of the design
// (every call uses the helper, the order of the writes, the states a failed
// create leaves) cannot be shown from outside.
type worktreeSeam struct {
	// record is called with every git call before it runs.
	record func(worktreeCall)
	// argv, when set, rewrites the argument list actually run (after -C <dir>),
	// after record saw the original. It is how a test takes one layer out.
	argv func([]string) []string
	// step is called after the named step of 3.2: "registered" (after
	// worktree add), "identity" (the identity reads passed, the second filter
	// check not yet run) and "before-fill" (just before read-tree). An error ends
	// the create there, with the worktree left as it is.
	step func(name, path string) error
	// autoName replaces the generated name.
	autoName func() (string, error)
}

// worktreeRunner runs the git calls of one OpenWorktree.
type worktreeRunner struct {
	ctx  context.Context
	seam *worktreeSeam
	// known are the paths of this repository that cleanGitMessage replaces as
	// whole strings: filled in as the start learns them (learn).
	known []string
}

// learn records paths for cleanGitMessage, each as given and, when it resolves,
// in its symlink-resolved form, since git may print either.
func (r *worktreeRunner) learn(paths ...string) {
	for _, p := range paths {
		if p == "" {
			continue
		}
		r.known = append(r.known, p)
		if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != p {
			r.known = append(r.known, resolved)
		}
	}
}

// clean is cleanGitMessage with the paths this start knows.
func (r *worktreeRunner) clean(s string) string { return cleanGitMessage(s, r.known...) }

// gitOut is the result of a git call that ran to an exit status.
type gitOut struct {
	stdout string
	stderr string
	code   int
}

// cappedBuffer keeps the first limit bytes written to it and drops the rest, so a
// runaway output cannot fill memory. Every parser here reads a short output, or
// only asks whether there is any; a cut output errs toward a refusal.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

// Write implements io.Writer; it always reports the whole write as taken.
func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := c.limit - c.buf.Len(); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		c.buf.Write(p[:room])
	}
	return len(p), nil
}

// run runs `git -C dir <worktreeFlags> <pins> <args>` with the filtered
// environment of worktreeEnv and a 2 minute limit, and returns its output and exit
// status. pins are extra global options for the one pinned call of 3.2 step 4
// (--git-dir and --work-tree). The error is non-nil only when git did not run to
// an exit status: it could not start, the context ended (git gets an interrupt
// first, then a kill after worktreeGitWait), or the time limit passed. A non-zero
// exit status is not an error here; each caller reads it, since exit 1 means
// "not set" or "no" for config, check-ignore and rev-parse --verify.
func (r *worktreeRunner) run(dir string, pins []string, args ...string) (gitOut, error) {
	full := append(append(worktreeFlags(), pins...), args...)
	env := worktreeEnv(os.Environ())
	if r.seam != nil {
		if r.seam.record != nil {
			r.seam.record(worktreeCall{Dir: dir, Args: append([]string(nil), full...), Env: append([]string(nil), env...)})
		}
		if r.seam.argv != nil {
			full = r.seam.argv(append([]string(nil), full...))
		}
	}
	ctx, cancel := context.WithTimeout(r.ctx, worktreeGitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, full...)...) // #nosec G204 -- literal binary; the arguments are built here from validated names and git's own output
	cmd.Env = env
	cmd.Cancel = func() error {
		// SIGINT first so git removes its lock files; Windows cannot send it.
		if runtime.GOOS == "windows" {
			return cmd.Process.Kill()
		}
		return cmd.Process.Signal(os.Interrupt)
	}
	cmd.WaitDelay = worktreeGitWait
	stdout := &cappedBuffer{limit: worktreeOutCap}
	stderr := &cappedBuffer{limit: worktreeErrCap}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	out := gitOut{stdout: stdout.buf.String(), stderr: stderr.buf.String()}
	if ctx.Err() != nil {
		return out, &WorktreeError{Check: CheckGit, Msg: "git " + subcommandOf(args) + " was stopped: " + ctx.Err().Error(), Err: ctx.Err()}
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out, nil
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		out.code = exit.ExitCode()
		return out, nil
	default:
		return out, &WorktreeError{Check: CheckGit, Msg: "could not run git " + subcommandOf(args) + ": " + r.clean(err.Error()), Err: err}
	}
}

// subcommandOf returns the git subcommand of args, for messages: the first
// argument that is not an option.
func subcommandOf(args []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return "command"
}

// cleanGitMessage makes git's own error text fit for one line of a refusal: the
// first non-empty line, control characters and escapes removed (textsafe), paths
// replaced by "<path>", and at most maxGitNoteRunes runes.
//
// Paths go in two passes. First each string of known (the paths this call knows
// about: the main root, the worktree, the git directories, in any spelling) is
// replaced as a whole, longest first, so a folder name with a space in it goes
// whole and nothing of it reaches the message. Then every whitespace-separated
// field that is an absolute path is replaced; that pass cannot see where a path
// that holds a space ends, so such a path that is not in known can leak its later
// part (design note section 8 states this limit).
func cleanGitMessage(s string, known ...string) string {
	paths := make([]string, 0, len(known))
	for _, p := range known {
		// A bare separator or a single character would shred every message.
		if len(p) > 1 && p != string(filepath.Separator) {
			paths = append(paths, p)
		}
	}
	sort.SliceStable(paths, func(i, j int) bool { return len(paths[i]) > len(paths[j]) })
	for _, p := range paths {
		s = strings.ReplaceAll(s, p, "<path>")
	}
	line := ""
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			line = l
			break
		}
	}
	fields := strings.Fields(textsafe.SanitizeSingleLine(line))
	for i, f := range fields {
		if filepath.IsAbs(strings.Trim(f, `'"():,`)) {
			fields[i] = "<path>"
		}
	}
	line = strings.Join(fields, " ")
	if utf8.RuneCountInString(line) > maxGitNoteRunes {
		line = string([]rune(line)[:maxGitNoteRunes]) + "..."
	}
	return line
}

// gitFailed is the refusal for a git call that exited with a status the caller did
// not expect.
func (r *worktreeRunner) gitFailed(args []string, out gitOut) *WorktreeError {
	msg := r.clean(out.stderr)
	if msg == "" {
		msg = fmt.Sprintf("exit status %d", out.code)
	}
	return &WorktreeError{Check: CheckGit, Msg: "git " + subcommandOf(args) + " failed: " + msg}
}

// ok runs a git call that must exit 0 and returns its standard output.
func (r *worktreeRunner) ok(dir string, pins []string, args ...string) (string, error) {
	out, err := r.run(dir, pins, args...)
	if err != nil {
		return "", err
	}
	if out.code != 0 {
		return "", r.gitFailed(args, out)
	}
	return out.stdout, nil
}

// firstLine returns the first line of git output, trimmed.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(strings.TrimRight(line, "\r"))
}

// sameFile reports whether a and b are the same file or folder by identity, which
// follows links, so two spellings of one place compare equal.
func sameFile(a, b string) (bool, error) {
	sa, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	sb, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(sa, sb), nil
}

// gitPaths reads two absolute-or-relative paths git printed for dir (one per
// line) and returns them absolute and cleaned; a relative one is taken from dir.
func gitPaths(out, dir string) (first, second string, err error) {
	lines := strings.Split(strings.TrimRight(out, "\r\n"), "\n")
	if len(lines) != 2 || strings.TrimSpace(lines[0]) == "" || strings.TrimSpace(lines[1]) == "" {
		return "", "", errors.New("unexpected git output")
	}
	abs := func(p string) string {
		p = strings.TrimRight(p, "\r")
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		return filepath.Clean(p)
	}
	return abs(lines[0]), abs(lines[1]), nil
}

// worktreeMain is what the checks of 3.1 learn about the main checkout.
type worktreeMain struct {
	root   string // ws.Root
	canon  string // the symlink-resolved root
	common string // the absolute common git directory
}

// OpenWorktree makes or reuses the worktree .kirsch/worktrees/<name> of the main
// checkout main, and returns a result whose Workspace is rooted in it. name is a
// name that passes ValidateWorktreeName, or "auto" for a generated one ("auto"
// always creates and never reuses, and is refused in ModeReuseOnly).
//
// Order (design note section 3): the name rule; the main-checkout checks of 3.1;
// then, with nothing at the path, create (3.2) in ModeCreateOrReuse or a refusal
// in ModeReuseOnly, and with something there, the reuse checks of 3.3. Every git
// call goes through the filtered helper. Create refuses a repository with a
// configured smudge or process filter, a configured hook command, or a partial
// clone; refuses a path git does not ignore; and never uses -B, reset --hard,
// remove, prune, unlock or --force. When a create fails after git registered the
// worktree, the half-made worktree is left in place and the error says so; the
// next start refuses it as incomplete. When the worktree add call itself fails,
// the error says the branch (and perhaps a registration) may remain, since git
// makes the branch first; nothing is removed.
//
// It writes: the folders .kirsch and .kirsch/worktrees (mode 0755) when absent,
// the branch, the worktree registration, and the worktree's files and index. It
// returns a *WorktreeError for every refusal and for a failed git call. ctx ends
// the git call in progress (interrupt, then kill).
func OpenWorktree(ctx context.Context, main *Workspace, name string, mode WorktreeMode) (*WorktreeResult, error) {
	return openWorktree(ctx, main, name, mode, nil)
}

// openWorktree is OpenWorktree with a test seam.
func openWorktree(ctx context.Context, main *Workspace, name string, mode WorktreeMode, seam *worktreeSeam) (*WorktreeResult, error) {
	r := &worktreeRunner{ctx: ctx, seam: seam}

	// The name rule comes first: a function of the string, before any file or git call.
	generated := false
	if name == AutoWorktreeName {
		if mode == ModeReuseOnly {
			return nil, refuse(CheckName, "--worktree auto makes a new worktree, so it cannot resume one; give the name of an existing worktree")
		}
		var err error
		if seam != nil && seam.autoName != nil {
			name, err = seam.autoName()
		} else {
			name, err = GenerateWorktreeName(time.Now())
		}
		if err != nil {
			return nil, err
		}
		generated = true
	}
	if err := ValidateWorktreeName(name); err != nil {
		return nil, err
	}

	if main == nil || !main.IsGit {
		return nil, refuse(CheckNotRepository, "the folder is not inside a git repository work tree")
	}
	r.learn(main.Root, main.CanonicalRoot)
	m, err := r.checkMain(main)
	if err != nil {
		return nil, err
	}
	if err := checkKirschFolders(m.canon); err != nil {
		return nil, err
	}

	path := filepath.Join(m.canon, ".kirsch", "worktrees", name)
	rel := worktreeRelDir + "/" + name
	info := worktreeInfo{name: name, branch: worktreeBranchNS + name, path: path, rel: rel}
	r.learn(m.canon, path)

	_, statErr := os.Lstat(path)
	switch {
	case statErr == nil && generated:
		return nil, refuse(CheckPathExists, "the generated worktree name %s is already taken; run it again", name)
	case statErr == nil:
		return r.reuse(m, info)
	case !errors.Is(statErr, os.ErrNotExist):
		return nil, refuse(CheckKirschFolder, "cannot read %s: %s", rel, r.clean(statErr.Error()))
	case mode == ModeReuseOnly:
		return nil, refuse(CheckMissing, "worktree %s does not exist; create it with kirsch --worktree %s", name, name)
	}
	return r.create(m, info)
}

// worktreeInfo names one worktree: its name, branch, absolute path and the
// slash-separated path relative to the main root.
type worktreeInfo struct {
	name, branch, path, rel string
}

// checkMain is 3.1 rules 1 to 3: the folder is inside a repository work tree, it
// is the repository's top level, and it is not itself a linked worktree. It reads
// only, through the helper, and returns the main root's canonical form and the
// common git directory.
func (r *worktreeRunner) checkMain(main *Workspace) (*worktreeMain, error) {
	root := main.Root
	out, err := r.run(root, nil, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return nil, err
	}
	if out.code != 0 || firstLine(out.stdout) != "true" {
		return nil, refuse(CheckNotRepository, "the folder is not inside a git repository work tree")
	}

	top, err := r.ok(root, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	if same, serr := sameFile(firstLine(top), root); serr != nil || !same {
		return nil, refuse(CheckNotTopLevel, "the workspace is not the top level of its repository; run it from the repository's top level")
	}

	dirs, err := r.ok(root, nil, "rev-parse", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	gitDir, common, perr := gitPaths(dirs, root)
	if perr != nil {
		return nil, refuse(CheckGit, "git rev-parse printed an unexpected answer for the git directories")
	}
	r.learn(gitDir, common)
	if same, serr := sameFile(gitDir, common); serr != nil || !same {
		return nil, refuse(CheckLinkedWorktree, "this is a linked worktree; run it from the main checkout")
	}

	canon, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, refuse(CheckNotTopLevel, "cannot resolve the workspace root: %s", r.clean(err.Error()))
	}
	return &worktreeMain{root: root, canon: canon, common: common}, nil
}

// checkKirschFolders is 3.1 rule 5, and 3.3 rule 1 for the two parents: .kirsch and
// .kirsch/worktrees, when they exist, are real folders by Lstat. A link or a file
// at either is refused, never followed.
func checkKirschFolders(canon string) error {
	for _, p := range []string{filepath.Join(canon, ".kirsch"), filepath.Join(canon, ".kirsch", "worktrees")} {
		fi, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return nil // the second cannot exist when the first does not
		}
		if err != nil {
			return refuse(CheckKirschFolder, "cannot read %s: %s", relTo(canon, p), cleanGitMessage(err.Error(), canon))
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return refuse(CheckKirschFolder, "%s is not a real folder (a link or a file); Kirsch does not follow it; remove or rename it", relTo(canon, p))
		}
	}
	return nil
}

// relTo returns p relative to base, slash-separated, for messages.
func relTo(base, p string) string {
	if r, err := filepath.Rel(base, p); err == nil {
		return filepath.ToSlash(r)
	}
	return filepath.Base(p)
}

// ensureRealDir makes the folder p with Mkdir (mode 0755) when absent, never a
// path that follows a link, and checks by Lstat that what is there is a real
// folder.
func ensureRealDir(canon, p string) error {
	fi, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		if merr := os.Mkdir(p, 0o755); merr != nil && !errors.Is(merr, os.ErrExist) { // #nosec G301 -- project folders are 0755 by design
			return refuse(CheckKirschFolder, "cannot create %s: %s", relTo(canon, p), cleanGitMessage(merr.Error(), canon))
		}
		fi, err = os.Lstat(p)
	}
	if err != nil {
		return refuse(CheckKirschFolder, "cannot read %s: %s", relTo(canon, p), cleanGitMessage(err.Error(), canon))
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return refuse(CheckKirschFolder, "%s is not a real folder (a link or a file); Kirsch does not follow it", relTo(canon, p))
	}
	return nil
}

// configEntries runs `git config --name-only --get-regexp <pattern>` in dir and
// returns the matching key names. Exit 1 from config means none are set. Any other
// failure is returned, so a check that cannot be made refuses.
func (r *worktreeRunner) configEntries(dir, pattern string) ([]string, error) {
	args := []string{"config", "--name-only", "--get-regexp", pattern}
	out, err := r.run(dir, nil, args...)
	if err != nil {
		return nil, err
	}
	switch out.code {
	case 0:
		var keys []string
		for _, l := range strings.Split(out.stdout, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				keys = append(keys, l)
			}
		}
		return keys, nil
	case 1:
		return nil, nil
	}
	return nil, r.gitFailed(args, out)
}

// checkFilters is 3.4, run with -C dir: create refuses when a smudge or process
// filter is configured (the program would run while files are checked out), and
// when any hook.<name>.command is configured (the per-event switches of 5.1 do
// not cover every git or every event). It runs in the main checkout before the
// worktree exists and again in the new folder, whose own context can add a
// config the main checkout does not see. Reuse does not call it.
func (r *worktreeRunner) checkFilters(dir string) error {
	filters, err := r.configEntries(dir, `^filter[.].*[.](smudge|process)$`)
	if err != nil {
		return err
	}
	if len(filters) > 0 {
		return refuse(CheckFilter, "the git configuration sets %s, a filter that would run while files are checked out (git-lfs does this in the global config); "+
			"make the worktree with git by hand, then run --worktree again to reuse it", quoteName(filters[0]))
	}
	hooks, err := r.configEntries(dir, `^hook[.].*[.]command$`)
	if err != nil {
		return err
	}
	if len(hooks) > 0 {
		return refuse(CheckHookCommand, "the git configuration sets %s, a hook command that would run during checkout; "+
			"make the worktree with git by hand, then run --worktree again to reuse it", quoteName(hooks[0]))
	}
	return nil
}

// checkNotPartialClone is 3.1 rule 7: a partial clone would make git fetch
// missing files from the remote while it fills the tree. Any entry refuses, set
// to true or not.
func (r *worktreeRunner) checkNotPartialClone(dir string) error {
	args := []string{"config", "--get", "extensions.partialclone"}
	out, err := r.run(dir, nil, args...)
	if err != nil {
		return err
	}
	switch out.code {
	case 0:
		return refuse(CheckPartialClone, "the repository is a partial clone (extensions.partialclone is set); creating a worktree would fetch missing files; make it by hand")
	case 1:
	default:
		return r.gitFailed(args, out)
	}
	promisors, err := r.configEntries(dir, `^remote[.].*[.]promisor$`)
	if err != nil {
		return err
	}
	if len(promisors) > 0 {
		return refuse(CheckPartialClone, "the repository is a partial clone (%s is set); creating a worktree would fetch missing files; make it by hand", quoteName(promisors[0]))
	}
	return nil
}

// checkIgnored is 3.1 rule 6: git ignores the worktree path. A worktree has a .git
// file, so git lists it as a nested repository and a "git add ." in the main
// checkout would stage it. Kirsch writes neither .gitignore nor info/exclude, so a
// path that is not ignored is a refusal that gives the line to add.
func (r *worktreeRunner) checkIgnored(root string, info worktreeInfo) error {
	args := []string{"check-ignore", "-q", "--", info.rel + "/x"}
	out, err := r.run(root, nil, args...)
	if err != nil {
		return err
	}
	switch out.code {
	case 0:
		return nil
	case 1:
		return refuse(CheckNotIgnored, "git does not ignore %s, so the main checkout would list the worktree as a nested repository; "+
			"add the line /.kirsch/worktrees/ to .gitignore or to the repository's info/exclude, then run it again", info.rel)
	}
	return r.gitFailed(args, out)
}

// countDirty reads `status --porcelain` in the main checkout through the helper
// and counts entries the way DirtyCount does. It is -1 when the read fails, which
// only drops a sentence from a notice.
func (r *worktreeRunner) countDirty(root string) int {
	out, err := r.run(root, nil, "status", "--porcelain")
	if err != nil || out.code != 0 {
		return -1
	}
	trimmed := strings.TrimSpace(out.stdout)
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

// stepSeam calls the test seam's step hook, if any.
func (r *worktreeRunner) stepSeam(name, path string) error {
	if r.seam == nil || r.seam.step == nil {
		return nil
	}
	if err := r.seam.step(name, path); err != nil {
		return &WorktreeError{Check: CheckSeam, Msg: "stopped after step " + name + ": " + err.Error(), Err: err}
	}
	return nil
}

// leftBehind appends to a refusal that came after git registered the worktree what
// state it leaves, and how the operator removes it. Kirsch removes nothing.
func leftBehind(err error, info worktreeInfo) error {
	var we *WorktreeError
	if !errors.As(err, &we) {
		return err
	}
	copied := *we
	copied.Msg += fmt.Sprintf("; the worktree %s was registered and left in place (the next start refuses it as incomplete; "+
		"remove it with git worktree remove %s and delete the branch %s)", info.rel, info.rel, info.branch)
	return &copied
}

// addMayHaveLeft appends to a refusal of the worktree add call itself what that
// failure may leave. The call makes the branch before it builds the worktree, and
// a kill after the wait delay can stop it with a registration written, so it is
// not known which of the two exist. The message names both as possible, and says
// Kirsch removed nothing, so the next start's "branch already exists" has a cause
// the operator was told about. It runs no clean-up and no check of its own.
func addMayHaveLeft(err error, info worktreeInfo) error {
	var we *WorktreeError
	if !errors.As(err, &we) {
		return err
	}
	copied := *we
	copied.Msg += fmt.Sprintf("; git may have made the branch %s (and a registration for %s) before it failed, and Kirsch removed nothing: "+
		"check git branch --list %s and git worktree list, and remove what is left by hand before starting again",
		info.branch, info.rel, info.branch)
	return &copied
}

// create is 3.2. Every check a later write depends on runs before that write: the
// main-checkout reads (the branch, the ignore line, the partial clone, the filters
// and hook commands, the dirty count), then the folders and worktree add, then the
// read-only identity checks of the new folder, then the one write that fills it.
func (r *worktreeRunner) create(m *worktreeMain, info worktreeInfo) (*WorktreeResult, error) {
	root := m.root

	// 3.1 rule 4 and step 1: the base is the commit HEAD has now.
	baseOut, err := r.run(root, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return nil, err
	}
	if baseOut.code != 0 {
		return nil, refuse(CheckNoCommit, "the repository has no commit yet; make one before using --worktree")
	}
	base := firstLine(baseOut.stdout)

	// Nothing may be registered at the path, which can be so when its folder was
	// removed by hand (prunable); and the branch must not exist (never -B).
	if err := r.checkNotRegistered(root, info); err != nil {
		return nil, err
	}
	branchOut, err := r.run(root, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+info.branch)
	if err != nil {
		return nil, err
	}
	if branchOut.code == 0 {
		return nil, refuse(CheckBranchExists, "the branch %s already exists; Kirsch will not move or reuse it", info.branch)
	}

	if err := r.checkIgnored(root, info); err != nil {
		return nil, err
	}
	if err := r.checkNotPartialClone(root); err != nil {
		return nil, err
	}
	if err := r.checkFilters(root); err != nil {
		return nil, err
	}
	// Read after the filter checks, so a refused create never runs status, which
	// can run the operator's own clean filter (design note section 4).
	dirty := r.countDirty(root)

	for _, p := range []string{filepath.Join(m.canon, ".kirsch"), filepath.Join(m.canon, ".kirsch", "worktrees")} {
		if err := ensureRealDir(m.canon, p); err != nil {
			return nil, err
		}
	}

	// Step 2: the call that registers the worktree. From here a half-made
	// worktree is possible, so every later failure says what it leaves.
	if _, err := r.ok(root, nil, "worktree", "add", "--quiet", "--no-checkout", "-b", info.branch, info.path, base); err != nil {
		return nil, addMayHaveLeft(err, info)
	}
	if err := r.stepSeam("registered", info.path); err != nil {
		return nil, leftBehind(err, info)
	}

	// Step 3: read-only identity checks of the new folder.
	gitDir, err := r.checkIdentity(m, info, base)
	if err != nil {
		return nil, leftBehind(err, info)
	}
	if err := r.stepSeam("identity", info.path); err != nil {
		return nil, leftBehind(err, info)
	}
	// The new folder has its own context (includeIf onbranch, config.worktree).
	if err := r.checkFilters(info.path); err != nil {
		return nil, leftBehind(err, info)
	}
	if err := r.stepSeam("before-fill", info.path); err != nil {
		return nil, leftBehind(err, info)
	}

	// Step 4, the last write. Still a real folder; then the call is pinned with
	// --git-dir and --work-tree so git does not search for a repository and cannot
	// land in the main checkout whatever the folder is by now. read-tree -m -u
	// keeps local changes, so it refuses to overwrite a file that is not in the
	// index. --no-recurse-submodules because read-tree reads submodule.recurse and
	// would otherwise run child git processes outside this helper's flags.
	if err := lstatRealDir(info.path); err != nil {
		return nil, leftBehind(refuse(CheckIdentity, "%s is not a real folder any more", info.rel), info)
	}
	pins := []string{"--git-dir=" + gitDir, "--work-tree=" + info.path}
	if _, err := r.ok(info.path, pins, "read-tree", "-m", "-u", "--no-recurse-submodules", "HEAD"); err != nil {
		return nil, leftBehind(err, info)
	}

	ws, err := newWorkspace(info.path, true)
	if err != nil {
		return nil, leftBehind(refuse(CheckIdentity, "%s", r.clean(err.Error())), info)
	}
	return &WorktreeResult{
		Name: info.name, Branch: info.branch, RelPath: info.rel, Path: info.path,
		Base: base, Created: true, MainDirty: dirty, Workspace: ws,
	}, nil
}

// lstatRealDir checks that p is a real folder by Lstat, not a link or a file.
func lstatRealDir(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return errors.New("not a real folder")
	}
	return nil
}

// checkNotRegistered refuses a path that git already lists as a worktree while no
// folder is there (the folder was removed by hand, so the registration is
// prunable); worktree add would refuse it anyway, with a message of git's own.
func (r *worktreeRunner) checkNotRegistered(root string, info worktreeInfo) error {
	entries, err := r.listWorktrees(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if samePath(e.path, info.path) {
			return refuse(CheckState, "git still lists a worktree at %s whose folder is gone; run git worktree prune, then try again", info.rel)
		}
	}
	return nil
}

// checkIdentity is 3.2 step 3: reads in the new folder that show it is the
// worktree git was asked to make, in the right repository, on the right commit
// and branch. Any mismatch is a refusal, with nothing yet written into the folder.
// It returns the worktree's absolute git directory, which step 4 pins.
func (r *worktreeRunner) checkIdentity(m *worktreeMain, info worktreeInfo, base string) (gitDir string, err error) {
	bad := func(what string) error {
		return refuse(CheckIdentity, "the new worktree %s is not what git was asked to make (%s)", info.rel, what)
	}
	// A regular .git file, so a search from the folder cannot walk up to the main checkout.
	fi, serr := os.Lstat(filepath.Join(info.path, ".git"))
	if serr != nil || !fi.Mode().IsRegular() {
		return "", bad(".git is not a regular file")
	}
	if want, rerr := filepath.EvalSymlinks(info.path); rerr != nil || want != info.path {
		return "", bad("its resolved path differs")
	}
	gitDir, err = r.checkPointer(m, info.path, bad)
	if err != nil {
		return "", err
	}

	top, err := r.ok(info.path, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	if same, serr := sameFile(firstLine(top), info.path); serr != nil || !same {
		return "", bad("its top level is another folder")
	}
	head, err := r.ok(info.path, nil, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	if firstLine(head) != base {
		return "", bad("HEAD is not the base commit")
	}
	sym, err := r.ok(info.path, nil, "symbolic-ref", "HEAD")
	if err != nil {
		return "", err
	}
	if firstLine(sym) != "refs/heads/"+info.branch {
		return "", bad("HEAD is on another branch")
	}
	return gitDir, nil
}

// checkPointer reads, with -C path, the worktree's git directory and common
// directory: the common directory must be the main checkout's, and the git
// directory must sit directly under its worktrees folder. It catches a .git
// pointer retargeted to another repository (3.2 step 3, 3.3 rule 4). bad makes the
// refusal for a mismatch. It returns the worktree's absolute git directory.
func (r *worktreeRunner) checkPointer(m *worktreeMain, path string, bad func(string) error) (string, error) {
	out, err := r.ok(path, nil, "rev-parse", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		return "", err
	}
	gitDir, common, perr := gitPaths(out, path)
	if perr != nil {
		return "", bad("git printed an unexpected answer for its directories")
	}
	r.learn(gitDir, common)
	if same, serr := sameFile(common, m.common); serr != nil || !same {
		return "", bad("its common git directory is another repository's")
	}
	if same, serr := sameFile(filepath.Dir(gitDir), filepath.Join(m.common, "worktrees")); serr != nil || !same {
		return "", bad("its git directory is not under the repository's worktrees folder")
	}
	return gitDir, nil
}

// worktreeEntry is one entry of `git worktree list --porcelain -z`.
type worktreeEntry struct {
	path     string
	branch   string // the full ref, "" when none
	bare     bool
	detached bool
	locked   bool
	prunable bool
}

// listWorktrees runs `worktree list --porcelain -z` in dir and parses it. -z makes
// every attribute NUL-terminated and ends an entry with an empty one, so a path
// holding a newline cannot forge an entry.
func (r *worktreeRunner) listWorktrees(dir string) ([]worktreeEntry, error) {
	out, err := r.ok(dir, nil, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var entries []worktreeEntry
	var cur *worktreeEntry
	for _, field := range strings.Split(out, "\x00") {
		if field == "" {
			cur = nil
			continue
		}
		key, val, _ := strings.Cut(field, " ")
		if key == "worktree" {
			entries = append(entries, worktreeEntry{path: val})
			cur = &entries[len(entries)-1]
			continue
		}
		if cur == nil {
			continue
		}
		switch key {
		case "branch":
			cur.branch = val
		case "bare":
			cur.bare = true
		case "detached":
			cur.detached = true
		case "locked":
			cur.locked = true
		case "prunable":
			cur.prunable = true
		}
	}
	return entries, nil
}

// samePath reports whether git's spelling a and our path b name one place. Both
// are resolved through links when they exist; when one does not, the cleaned
// strings are compared.
func samePath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA == nil && errB == nil {
		return ra == rb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// reuse is 3.3: an existing path is reused only when every check holds, and any
// failure is a refusal that names the check and the manual fix. Nothing is reset,
// cleaned, moved, removed, pruned or unlocked.
func (r *worktreeRunner) reuse(m *worktreeMain, info worktreeInfo) (*WorktreeResult, error) {
	// 1. A real folder by Lstat (its two parents were checked by the caller).
	if err := lstatRealDir(info.path); err != nil {
		return nil, refuse(CheckKirschFolder, "%s is not a real folder (a link or a file); Kirsch does not follow it; remove or rename it", info.rel)
	}
	// 2. Listed by git, in this repository.
	entries, err := r.listWorktrees(m.root)
	if err != nil {
		return nil, err
	}
	var entry *worktreeEntry
	for i := range entries {
		if samePath(entries[i].path, info.path) {
			entry = &entries[i]
			break
		}
	}
	if entry == nil {
		return nil, refuse(CheckNotRegistered, "%s exists but git does not list it as a worktree of this repository; "+
			"move it away, or make the worktree with git worktree add", info.rel)
	}
	// 3. Not bare, detached, locked or prunable, and on exactly kirsch/<name>.
	switch {
	case entry.bare:
		return nil, refuse(CheckState, "%s is a bare entry", info.rel)
	case entry.locked:
		return nil, refuse(CheckState, "%s is locked; unlock it with git worktree unlock %s if that is right", info.rel, info.rel)
	case entry.prunable:
		return nil, refuse(CheckState, "%s is stale (git marks it prunable); repair it or run git worktree prune", info.rel)
	case entry.detached:
		return nil, refuse(CheckState, "%s has a detached HEAD; check out %s there first", info.rel, info.branch)
	case entry.branch != "refs/heads/"+info.branch:
		return nil, refuse(CheckState, "%s is on another branch; check out %s there first", info.rel, info.branch)
	}
	// 4. A regular .git file, pointing at this repository.
	bad := func(what string) error {
		return refuse(CheckPointer, "%s: %s; its .git file may have been changed", info.rel, what)
	}
	if fi, serr := os.Lstat(filepath.Join(info.path, ".git")); serr != nil || !fi.Mode().IsRegular() {
		return nil, bad(".git is not a regular file")
	}
	if _, err := r.checkPointer(m, info.path, bad); err != nil {
		return nil, err
	}
	// 5. Complete: an index file, and entries in it whenever HEAD's tree has files.
	if err := r.checkComplete(info); err != nil {
		return nil, err
	}
	// 6. Not the main checkout itself.
	if same, serr := sameFile(info.path, m.root); serr == nil && same {
		return nil, refuse(CheckSameAsMain, "%s is the main checkout", info.rel)
	}

	head, err := r.ok(info.path, nil, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	ws, werr := newWorkspace(info.path, true)
	if werr != nil {
		return nil, refuse(CheckIdentity, "%s", r.clean(werr.Error()))
	}
	return &WorktreeResult{
		Name: info.name, Branch: info.branch, RelPath: info.rel, Path: info.path,
		Base: firstLine(head), Created: false, MainDirty: -1, Workspace: ws,
	}, nil
}

// checkComplete is 3.3 rule 5. A worktree whose creation stopped anywhere before
// read-tree finished has no index, or an empty one while HEAD's tree is not, and
// is refused as incomplete: treating its empty tree as the operator's work would
// hide the failure. The cost, stated in the design note: a worktree in which the
// operator staged the deletion of every file reads the same and is refused too.
func (r *worktreeRunner) checkComplete(info worktreeInfo) error {
	incomplete := func(why string) error {
		return refuse(CheckIncomplete, "%s is incomplete (%s): its creation stopped before the files were filled in, "+
			"or every file was removed from its index; remove it with git worktree remove %s and delete the branch %s, or restore a file there",
			info.rel, why, info.rel, info.branch)
	}
	idxOut, err := r.ok(info.path, nil, "rev-parse", "--git-path", "index")
	if err != nil {
		return err
	}
	idx := firstLine(idxOut)
	if idx == "" {
		return incomplete("git names no index")
	}
	if !filepath.IsAbs(idx) {
		idx = filepath.Join(info.path, idx)
	}
	if fi, serr := os.Lstat(idx); serr != nil || !fi.Mode().IsRegular() {
		return incomplete("no index file")
	}
	tree, err := r.ok(info.path, nil, "ls-tree", "-z", "--name-only", "HEAD")
	if err != nil {
		return err
	}
	if tree == "" {
		return nil // HEAD's tree is empty: an empty index is right
	}
	cached, err := r.ok(info.path, nil, "ls-files", "--cached", "-z")
	if err != nil {
		return err
	}
	if cached == "" {
		return incomplete("the index holds no files")
	}
	return nil
}
