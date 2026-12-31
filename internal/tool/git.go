package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/djm56/kirsch/internal/workspace"
)

// MaxDiffBytes caps git_diff output. plan §3.
const MaxDiffBytes = 200 << 10

// ── git_status ──────────────────────────────────────────────────────────────

// GitStatus reports the working tree state.
//
// ReadOnly selects the read-only form used by a shadow run (m8-d4): git runs with
// --no-optional-locks and core.fsmonitor=false, so it does not rewrite the index
// with refreshed stat data and starts no file system monitor. The default form is
// a plain `git status`, which may do both.
type GitStatus struct {
	WS       *workspace.Workspace
	ReadOnly bool
}

// Name implements Tool.
func (t *GitStatus) Name() string { return "git_status" }

// Description implements Tool.
func (t *GitStatus) Description() string {
	return "Show the working tree status (git status --porcelain)."
}

// Schema implements Tool.
func (t *GitStatus) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
}

// Invoke implements Tool.
func (t *GitStatus) Invoke(ctx context.Context, raw json.RawMessage) Result {
	var in struct{}
	if e := DecodeInput(raw, &in); e != nil {
		return Result{OK: false, Error: e, DisplaySummary: e.Message}
	}
	if !t.WS.IsGit {
		// Not a crash and not a violation: the workspace is simply not a
		// repository, which is a supported way to run.
		return Fail(KindToolInputInvalid,
			"this workspace is not a Git repository, so there is no status to report")
	}
	args := []string{"status", "--porcelain"}
	if t.ReadOnly {
		// Global options come before the subcommand. The same two flags as
		// workspace.gitReadOnly.
		args = append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false"}, args...)
	}
	out, err := RunGit(ctx, t.WS.Root, args...)
	if err != nil {
		return gitFailure(ctx, "git status", err, out)
	}
	n := 0
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	summary := fmt.Sprintf("%d changed", n)
	if n == 0 {
		summary = "clean"
		out = "working tree clean\n"
	}
	content, truncated := Truncate(out, MaxDiffBytes)
	return OKResult(content, summary, truncated)
}

// ── git_diff ────────────────────────────────────────────────────────────────

// GitDiff shows changes in the working tree or the index.
type GitDiff struct{ WS *workspace.Workspace }

type gitDiffInput struct {
	Staged bool   `json:"staged,omitempty"`
	Path   string `json:"path,omitempty"`
}

// Name implements Tool.
func (t *GitDiff) Name() string { return "git_diff" }

// Description implements Tool.
func (t *GitDiff) Description() string {
	return "Show a unified diff of uncommitted changes, optionally staged only " +
		"or limited to one path. Files the path denylist covers are left out."
}

// Schema implements Tool.
func (t *GitDiff) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "staged": {"type": "boolean", "description": "Diff the index against HEAD instead of the working tree."},
    "path":   {"type": "string",  "description": "Workspace-relative path to limit the diff to."}
  },
  "additionalProperties": false
}`)
}

// Invoke implements Tool.
func (t *GitDiff) Invoke(ctx context.Context, raw json.RawMessage) Result {
	var in gitDiffInput
	if e := DecodeInput(raw, &in); e != nil {
		return Result{OK: false, Error: e, DisplaySummary: e.Message}
	}
	if !t.WS.IsGit {
		return Fail(KindToolInputInvalid,
			"this workspace is not a Git repository, so there is nothing to diff")
	}

	if in.Path != "" {
		// Even a path handed straight to git crosses Resolve first: "git will
		// handle it" is exactly the reasoning that lets ../../etc through.
		if _, res, bad := resolve(t.WS, in.Path); bad {
			return res
		}
	}

	// Two passes. Resolve above judges only the path the model typed; git
	// reads it as a pathspec and, with no path, diffs the whole repository, so
	// the files git would show are judged here, one by one, by the same
	// denylist. The diff itself then runs on exactly the files that passed, so
	// a denied file's content is never in the output the model sees.
	names, err := changedFiles(ctx, t.WS.Root, in.Staged, in.Path)
	if err != nil {
		return gitFailure(ctx, "git diff", err, "")
	}
	var kept, denied []string
	for _, name := range names {
		if _, err := t.WS.Resolve(name); err == nil {
			kept = append(kept, name)
		} else {
			denied = append(denied, name)
		}
	}
	withheld := len(denied)

	out := ""
	if len(kept) > 0 {
		out, err = diffInBatches(ctx, t.WS, in.Staged, groupDiffNames(kept, denied), diffArgBudget)
		if errors.Is(err, errDeniedSelected) {
			return Fail(KindInternal,
				"git_diff withheld its output: git selected a file the denylist refuses")
		}
		if err != nil {
			return gitFailure(ctx, "git diff", err, out)
		}
	}

	files := len(kept)
	content, truncated := Truncate(out, MaxDiffBytes)
	summary := fmt.Sprintf("%d files changed", files)
	if in.Staged {
		summary = "staged · " + summary
	}
	if files == 0 {
		summary = "no changes"
		content = "no changes\n"
	}
	if withheld > 0 {
		// Neutral on purpose: it says how many were left out, not which.
		note := fmt.Sprintf("%d file withheld by the denylist\n", withheld)
		if withheld > 1 {
			note = fmt.Sprintf("%d files withheld by the denylist\n", withheld)
		}
		summary += fmt.Sprintf(" · %d withheld", withheld)
		if files == 0 {
			summary = fmt.Sprintf("no changes shown · %d withheld", withheld)
			content = ""
		} else if !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		content += note
	}
	return OKResult(content, summary, truncated)
}

// ── Pathspec batching ───────────────────────────────────────────────────────

// diffArgBudget bounds the pathspec bytes handed to one second-pass git call as
// arguments, well under the operating system's argument limit. A variable so a
// test can force several batches with a handful of files.
var diffArgBudget = 64 << 10

// errDeniedSelected is returned when the check run on a batch's exact pathspecs
// lists a file the denylist refuses. The whole call is refused: Invoke returns a
// failure, and the output of earlier batches is dropped with it.
var errDeniedSelected = errors.New("git selected a file the denylist refuses")

// diffGroup is one pathspec root and the withheld files below it.
type diffGroup struct {
	// root is a kept name. As a literal pathspec it also matches every path
	// below it, which is why excludes exist.
	root string
	// excludes are withheld names that sit below root. Each is excluded, as a
	// literal, from the diff of root.
	excludes []string
}

// size is the argument bytes the group's pathspecs take, with separators.
func (g diffGroup) size() int {
	n := len(literalSpec) + len(g.root) + 1
	for _, e := range g.excludes {
		n += len(excludeSpec) + len(e) + 1
	}
	return n
}

const (
	// literalSpec makes the name that follows a literal path, per pathspec, so
	// one spec needs no global --literal-pathspecs (which would turn off the
	// :(exclude) magic below).
	literalSpec = ":(literal)"
	// excludeSpec removes the literal name that follows, and everything below it.
	excludeSpec = ":(exclude,literal)"
)

// groupDiffNames turns the kept and withheld file names into pathspec groups.
// A literal pathspec matches the folder below a name as well as the name, and
// one diff can hold both a name and paths below it (a folder replaced by a file
// or the reverse), so a kept name can match a withheld file under it. Each
// withheld name below a kept root is attached to that root as an exclude. A kept
// name that has a kept ancestor is dropped as a root: the ancestor's pathspec
// already covers it, and a second pathspec would print its diff twice.
func groupDiffNames(kept, withheld []string) []diffGroup {
	keptSet := make(map[string]bool, len(kept))
	for _, k := range kept {
		keptSet[k] = true
	}
	var groups []diffGroup
	index := make(map[string]int)
	for _, k := range kept {
		if hasAncestorIn(k, keptSet) {
			continue
		}
		index[k] = len(groups)
		groups = append(groups, diffGroup{root: k})
	}
	for _, w := range withheld {
		for i := 0; i < len(w); i++ {
			if w[i] != '/' {
				continue
			}
			if g, ok := index[w[:i]]; ok {
				groups[g].excludes = append(groups[g].excludes, w)
			}
		}
	}
	return groups
}

// hasAncestorIn reports whether a folder prefix of name is in set.
func hasAncestorIn(name string, set map[string]bool) bool {
	for i := 0; i < len(name); i++ {
		if name[i] == '/' && set[name[:i]] {
			return true
		}
	}
	return false
}

// batchGroups splits groups into runs whose pathspec bytes each stay within
// budget. A group is never split, so a single group over the budget is a batch
// of its own.
func batchGroups(groups []diffGroup, budget int) [][]diffGroup {
	var batches [][]diffGroup
	var cur []diffGroup
	size := 0
	for _, g := range groups {
		if len(cur) > 0 && size+g.size() > budget {
			batches = append(batches, cur)
			cur, size = nil, 0
		}
		cur = append(cur, g)
		size += g.size()
	}
	if len(cur) > 0 {
		batches = append(batches, cur)
	}
	return batches
}

// pathspecs builds the pathspec arguments for a batch.
func pathspecs(batch []diffGroup) []string {
	var specs []string
	for _, g := range batch {
		specs = append(specs, literalSpec+g.root)
		for _, e := range g.excludes {
			specs = append(specs, excludeSpec+e)
		}
	}
	return specs
}

// diffInBatches diffs the groups in batches whose pathspecs each stay within
// budget bytes, and joins the output in order. For each batch it first lists, by
// name, what the exact same arguments select, and refuses the whole call with
// errDeniedSelected if any listed name fails Resolve. That check is a second
// layer: the excludes in groupDiffNames should already keep denied files out, but
// the property that matters is that the diff never runs on a selection holding a
// denied file, so it does not rest on the excludes alone.
//
// Known limit: the listing and the diff are two git processes, and each reads the
// index (and, unstaged, the working tree) when it runs. The check therefore
// holds for a repository that does not change during the call. If another
// process (an editor, an operator's git command) stages a denied file under a
// kept root between the two runs, the diff can select and print it. The model
// cannot cause this itself: tool calls run in order, and a git command through
// run_command asks for approval.
func diffInBatches(ctx context.Context, ws *workspace.Workspace, staged bool, groups []diffGroup, budget int) (string, error) {
	var out strings.Builder
	for _, batch := range batchGroups(groups, budget) {
		specs := pathspecs(batch)
		listed, err := RunGit(ctx, ws.Root, diffFileArgs(staged, specs, "--name-only", "-z")...)
		if err != nil {
			return "", err
		}
		for _, name := range strings.Split(listed, "\x00") {
			if name == "" {
				continue
			}
			if _, err := ws.Resolve(name); err != nil {
				return "", errDeniedSelected
			}
		}
		part, err := RunGit(ctx, ws.Root, diffFileArgs(staged, specs)...)
		if err != nil {
			return part, err
		}
		out.WriteString(part)
	}
	return out.String(), nil
}

// ── Diff arguments ──────────────────────────────────────────────────────────

// diffBaseArgs are the arguments every git diff here starts with, shared by
// DiffArgs (the TUI's /diff) and the git_diff tool so the two cannot drift.
// --no-ext-diff and --no-textconv stop a diff driver named in repository
// config from running a command.
func diffBaseArgs(staged bool) []string {
	args := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv"}
	if staged {
		args = append(args, "--staged")
	}
	return args
}

// DiffArgs builds the argument list for the operator's /diff, which shows the
// whole working tree to the operator and not to the model. A non-empty path is
// appended after a `--` terminator. The git_diff tool does not use it: that
// path goes through changedFiles and diffInBatches, which keep denied files out.
func DiffArgs(staged bool, path string) []string {
	args := diffBaseArgs(staged)
	if path != "" {
		args = append(args, "--", path)
	}
	return args
}

// changedFiles lists the files git would diff, as paths relative to dir, with
// no quoting (-z) and no rename pairing, so each name is one real path a caller
// can check. A non-empty path limits the list; it is read as a literal path,
// never as a glob or as pathspec magic such as :(top). --relative keeps the
// names relative to dir and drops files outside it, so they mean the same to
// Workspace.Resolve and to the pathspecs diffFileArgs builds. This pass prints
// names only, never content; it still passes --submodule=short, so no setting
// can make it list files inside a submodule.
func changedFiles(ctx context.Context, dir string, staged bool, path string) ([]string, error) {
	args := []string{"--literal-pathspecs", "diff", "--name-only", "-z", "--no-renames", "--relative", "--submodule=short"}
	if staged {
		args = append(args, "--staged")
	}
	if path != "" {
		args = append(args, "--", path)
	}
	out, err := RunGit(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, name := range strings.Split(out, "\x00") {
		if name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

// diffFileArgs builds the argument list for the second pass: the diff of the
// given pathspecs (from pathspecs), after the `--` terminator, with extra flags
// such as --name-only added before it. --relative matches changedFiles, which
// produced the names. --submodule=short makes a submodule print as one
// "Subproject commit" line whatever diff.submodule or GIT_CONFIG_* say, so the
// diff of a kept submodule path never prints files inside it, which the
// denylist was never asked about. --no-renames matches changedFiles, so no
// header pairs a kept file with a withheld one. The pathspec magic in specs
// needs --literal-pathspecs off; the environment variable is removed by gitEnv.
func diffFileArgs(staged bool, specs []string, extra ...string) []string {
	args := append(diffBaseArgs(staged), "--relative", "--submodule=short", "--no-renames")
	args = append(args, extra...)
	args = append(args, "--")
	return append(args, specs...)
}

// ── Running git ─────────────────────────────────────────────────────────────

// pathspecEnv are the environment variables that change how git reads a
// pathspec: as a literal, as a glob, without globbing, or case-insensitively.
// A caller who can set them could make a literal name match other files, so
// RunGit removes them.
var pathspecEnv = map[string]bool{
	"GIT_LITERAL_PATHSPECS": true,
	"GIT_GLOB_PATHSPECS":    true,
	"GIT_NOGLOB_PATHSPECS":  true,
	"GIT_ICASE_PATHSPECS":   true,
}

// repoEnv are the environment variables that change which repository, work
// tree, index or object store git reads. Every caller runs git with its
// directory set to the workspace, so the workspace defines the repository, and
// RunGit removes these so an inherited value cannot point git elsewhere (for
// example GIT_WORK_TREE would make git_diff print files from outside the
// workspace). GIT_COMMON_DIR moves the shared refs and config, and
// GIT_NAMESPACE changes which refs HEAD and the branches resolve to, so both
// can change what a diff compares. GIT_ALTERNATE_OBJECT_DIRECTORIES only adds
// object stores, which cannot change what a hash means; it is removed so the
// object source is the repository's own, nothing more.
var repoEnv = map[string]bool{
	"GIT_DIR":                          true,
	"GIT_WORK_TREE":                    true,
	"GIT_INDEX_FILE":                   true,
	"GIT_OBJECT_DIRECTORY":             true,
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
	"GIT_COMMON_DIR":                   true,
	"GIT_NAMESPACE":                    true,
}

// gitEnv returns the process environment without the pathspec and repository
// variables, so a git call here means the same whatever the caller's
// environment holds. GIT_CONFIG_* is left alone: git settings are the
// repository owner's, and the diff flags above hold against them.
func gitEnv() []string {
	env := os.Environ()
	kept := make([]string, 0, len(env))
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); pathspecEnv[name] || repoEnv[name] {
			continue
		}
		kept = append(kept, kv)
	}
	return kept
}

// RunGit executes a git command in the given directory and returns its output.
// The executable is a literal, never a variable, so there is no command
// injection surface. Arguments must be pre-validated; git_diff's path argument
// is passed after a `--` terminator so it cannot be read as an option, and as a
// literal pathspec (the caller passes --literal-pathspecs or :(literal)). The
// pathspec and repository environment variables are removed from the child's
// environment (gitEnv), so dir alone decides which repository is read.
// gosec G204.
func RunGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- literal binary, resolved args
	cmd.Env = gitEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil && stderr.Len() > 0 {
		return stdout.String(), fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), err
}

// DefaultGitWaitDelay is how long RunGitWith lets git run on after its context
// is done and git has been sent an interrupt, before git is killed.
const DefaultGitWaitDelay = 5 * time.Second

// GitOptions changes how RunGitWith runs git.
type GitOptions struct {
	// IndexFile, when set, is an absolute path put in GIT_INDEX_FILE, so git
	// reads and writes that file as the index instead of the repository's own.
	// RunGit always removes GIT_INDEX_FILE, and gitEnv does the same for the nil-Env
	// path; this is the way to set it there. With Env set a caller may also put
	// GIT_INDEX_FILE in Env, and then IndexFile wins: it is appended last, and of
	// two duplicate variables the child reads the later one.
	IndexFile string
	// Stdout, when set, receives git's standard output as it is produced, and the
	// returned string is empty. Use it to stream a large blob to a file without
	// holding it in memory.
	Stdout io.Writer
	// WaitDelay is how long git may run on after the interrupt before it is
	// killed. Zero means DefaultGitWaitDelay. Tests shorten it.
	WaitDelay time.Duration
	// Env, when non-nil, is the child's whole environment and gitEnv is not
	// applied (IndexFile, when also set, is still appended after it, so a
	// GIT_INDEX_FILE in Env loses to IndexFile). git_commit passes
	// workspace.GitCallEnv here. Nil keeps the gitEnv behaviour of git_status and
	// git_diff.
	Env []string
	// Stderr, when set, receives git's standard error as it is produced, so a
	// caller can cap it. The returned error then carries no stderr text: the caller
	// owns it. Nil keeps the default, an unbounded buffer whose trimmed text is
	// appended to the error.
	Stderr io.Writer
}

// RunGitWith runs git like RunGit (same literal binary, same gitEnv unless
// opts.Env replaces it, `git -C dir` first) with the extras of opts, and
// returns its output, or "" when opts.Stdout took it. It differs from RunGit in how it is cancelled: when ctx
// is done git gets SIGINT (on Windows, where that cannot be sent, a kill), and
// is killed only after opts.WaitDelay. Git's lock-file handlers remove their
// locks and temporary files on SIGINT; a kill removes nothing. Process.Signal
// reaches only the parent git, not a child it started, so the graceful cancel is
// a courtesy and not what keeps a repository safe: a caller that must not leave
// files behind gives git a private folder it removes whole (internal/app,
// checkpoint.go). An error carries git's stderr, as RunGit's does, unless
// opts.Stderr took it.
//
// It returns an error for an IndexFile that is not an absolute path, without
// running git. gosec G204.
func RunGitWith(ctx context.Context, dir string, opts GitOptions, args ...string) (string, error) {
	if opts.IndexFile != "" && !filepath.IsAbs(opts.IndexFile) {
		return "", fmt.Errorf("git index file %q is not an absolute path", opts.IndexFile)
	}
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- literal binary, resolved args
	if opts.Env != nil {
		// make+copy, not append([]string(nil), ...): append of an empty slice
		// returns nil, and a nil cmd.Env makes os/exec pass the parent's whole
		// environment, which an empty non-nil Env must never do.
		cmd.Env = make([]string, len(opts.Env))
		copy(cmd.Env, opts.Env)
	} else {
		cmd.Env = gitEnv()
	}
	if opts.IndexFile != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+opts.IndexFile)
	}
	cmd.Cancel = func() error {
		if runtime.GOOS == "windows" {
			return cmd.Process.Kill()
		}
		return cmd.Process.Signal(os.Interrupt)
	}
	cmd.WaitDelay = opts.WaitDelay
	if cmd.WaitDelay <= 0 {
		cmd.WaitDelay = DefaultGitWaitDelay
	}
	var stdout, stderr bytes.Buffer
	if opts.Stdout != nil {
		cmd.Stdout = opts.Stdout
	} else {
		cmd.Stdout = &stdout
	}
	if opts.Stderr != nil {
		cmd.Stderr = opts.Stderr
	} else {
		cmd.Stderr = &stderr
	}
	err := cmd.Run()
	if err != nil && stderr.Len() > 0 {
		return stdout.String(), fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), err
}

func gitFailure(ctx context.Context, what string, err error, out string) Result {
	if ctx.Err() != nil {
		return Fail(KindCancelled, "cancelled during %s", what)
	}
	return Fail(KindInternal, "%s failed: %v", what, err)
}
