package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/djm56/kirsch/internal/workspace"
)

// MaxDiffBytes caps git_diff output. plan §3.
const MaxDiffBytes = 200 << 10

// GitStatus reports the working tree state.
type GitStatus struct{ WS *workspace.Workspace }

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
	out, err := RunGit(ctx, t.WS.Root, "status", "--porcelain")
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
	var kept []string
	for _, name := range names {
		if _, err := t.WS.Resolve(name); err == nil {
			kept = append(kept, name)
		}
	}
	withheld := len(names) - len(kept)

	out := ""
	if len(kept) > 0 {
		pathBytes := 0
		for _, name := range kept {
			pathBytes += len(name) + 1
		}
		if pathBytes > maxDiffPathBytes {
			return Fail(KindToolInputInvalid,
				"too many changed files for one git_diff; pass a path to narrow it")
		}
		out, err = RunGit(ctx, t.WS.Root, diffFileArgs(in.Staged, kept)...)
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

// maxDiffPathBytes bounds the file names handed to the second git call as
// arguments, well under the operating system's argument limit.
const maxDiffPathBytes = 64 << 10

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
// path goes through changedFiles and diffFileArgs, which keep denied files out.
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
// Workspace.Resolve and to the pathspecs diffFileArgs builds.
func changedFiles(ctx context.Context, dir string, staged bool, path string) ([]string, error) {
	args := []string{"--literal-pathspecs", "diff", "--name-only", "-z", "--no-renames", "--relative"}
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

// diffFileArgs builds the argument list for the diff of exactly the named
// files, each a literal pathspec after the `--` terminator. --relative matches
// changedFiles, which produced the names.
func diffFileArgs(staged bool, names []string) []string {
	args := append([]string{"--literal-pathspecs"}, diffBaseArgs(staged)...)
	args = append(args, "--relative", "--")
	return append(args, names...)
}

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

// gitEnv returns the process environment without the pathspec variables, so a
// git call here means the same whatever the caller's environment holds.
func gitEnv() []string {
	env := os.Environ()
	kept := make([]string, 0, len(env))
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); pathspecEnv[name] {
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
// literal pathspec (the caller passes --literal-pathspecs). The pathspec
// environment variables are removed from the child's environment (gitEnv).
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

func gitFailure(ctx context.Context, what string, err error, out string) Result {
	if ctx.Err() != nil {
		return Fail(KindCancelled, "cancelled during %s", what)
	}
	return Fail(KindInternal, "%s failed: %v", what, err)
}
