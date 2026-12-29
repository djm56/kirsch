// Package workspace is the security boundary: it decides which paths Kirsch
// may touch, and nothing else in the codebase is allowed to decide otherwise.
//
// Every filesystem path a tool uses crosses Resolve. That is architecture.md
// §3 rule 5, and it exists so that "can this tool read .env?" has exactly one
// answer in exactly one place rather than one answer per tool.
package workspace

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"

	"github.com/djm56/kirsch/internal/pathkey"
)

// Violation is returned when a path escapes the workspace or hits the
// denylist. Callers map it to the workspace_violation tool error kind.
type Violation struct {
	Path   string
	Reason string
}

func (v *Violation) Error() string {
	return fmt.Sprintf("path %q is outside the workspace or denied: %s", v.Path, v.Reason)
}

// InvalidPath is returned for input that is malformed rather than forbidden —
// an empty path, or an absolute one. Callers map it to tool_input_invalid.
type InvalidPath struct {
	Path   string
	Reason string
}

func (e *InvalidPath) Error() string {
	return fmt.Sprintf("invalid path %q: %s", e.Path, e.Reason)
}

// Workspace is a resolved repository root.
//
// Root and CanonicalRoot are both kept deliberately. On macOS /tmp is a
// symlink to /private/tmp, so a containment check against a non-canonical root
// rejects every path under t.TempDir() — which is every test in this package.
type Workspace struct {
	Root          string
	CanonicalRoot string
	IsGit         bool

	mu        sync.Mutex
	branch    string
	dirty     bool
	metaAt    time.Time
	metaValid bool

	// metaReadOnly, once set by SetMetaReadOnly, makes every git status call of
	// this workspace (refreshMeta and DirtyCount) the read-only form.
	metaReadOnly atomic.Bool

	ignore      gitignore.Matcher
	ignoreValid bool
}

// ErrNoWorkspace is returned when neither --workspace nor a Git root is found.
//
// Capitalised and punctuated on purpose: this string is printed to the user as
// onboarding text, not wrapped into another error. ui-spec §7.5.
//
//nolint:staticcheck // ST1005: user-facing message, not an error fragment
var ErrNoWorkspace = errors.New(
	"Kirsch runs inside a Git repository.\n\n" +
		"Either cd into a repository, or point Kirsch at a directory explicitly:\n" +
		"    kirsch --workspace /path/to/project")

// Detect resolves the workspace root: an explicit --workspace if given,
// otherwise the enclosing Git repository.
func Detect(flagWorkspace string) (*Workspace, error) {
	if flagWorkspace != "" {
		st, err := os.Stat(flagWorkspace)
		if err != nil {
			return nil, fmt.Errorf("--workspace %s: %w", flagWorkspace, err)
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("--workspace %s is not a directory", flagWorkspace)
		}
		abs, err := filepath.Abs(flagWorkspace)
		if err != nil {
			return nil, err
		}
		return newWorkspace(abs, isGitRepo(abs))
	}

	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return nil, ErrNoWorkspace
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return nil, ErrNoWorkspace
	}
	return newWorkspace(root, true)
}

func newWorkspace(root string, isGit bool) (*Workspace, error) {
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace root %s: %w", root, err)
	}
	return &Workspace{Root: root, CanonicalRoot: canonical, IsGit: isGit}, nil
}

func isGitRepo(dir string) bool {
	// Literal binary and literal subcommand; dir is the workspace root.
	// gosec G204.
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--git-dir") // #nosec G204 -- literal binary
	return cmd.Run() == nil
}

// denyPatterns are paths no tool may touch, whatever it is asked.
//
// Matched against the cleaned workspace-relative path, so ./foo/../.env is
// caught. A denylist checked before normalisation is not a denylist. Each
// pattern is matched against the base name at any depth, so sub/.env is caught
// like .env. The id_ names are the default private-key file names of ssh-keygen;
// their .pub files are public and are not denied.
var denyPatterns = []string{
	".env",
	".env.*",
	"*.pem",
	"*.key",
	"id_rsa",
	"id_dsa",
	"id_ecdsa",
	"id_ed25519",
}

// denyPrefixes are directory subtrees excluded entirely. Each is matched
// against every segment of the path, so sub/.ssh/config is caught like
// .ssh/config.
var denyPrefixes = []string{
	".git",
	".kirsch",
	".ssh",
}

// Resolve turns a workspace-relative path into an absolute one, or refuses.
//
// The order matters: input validity, then the denylist on the *cleaned*
// relative path, then canonical containment. Checking containment first would
// let a symlinked .env inside the workspace through, because it is,
// technically, contained.
func (w *Workspace) Resolve(rel string) (string, error) {
	if rel == "" {
		return "", &InvalidPath{Path: rel, Reason: "path is empty"}
	}
	if filepath.IsAbs(rel) {
		return "", &InvalidPath{
			Path:   rel,
			Reason: "absolute paths are not accepted; give a path relative to the workspace root",
		}
	}

	clean := filepath.Clean(rel)
	if err := checkDenylist(clean); err != nil {
		return "", err
	}

	resolved, err := w.resolveWithin(clean)
	if err != nil {
		var v *Violation
		if errors.As(err, &v) {
			v.Path = rel
			return "", v
		}
		return "", err
	}

	if !contained(resolved, w.CanonicalRoot) {
		return "", &Violation{Path: rel, Reason: "resolves outside the workspace root"}
	}
	// Re-checked on the resolved path, so a symlink aimed at a denied file
	// inside the workspace cannot launder it past the first check.
	if inside, relErr := filepath.Rel(w.CanonicalRoot, resolved); relErr == nil {
		if err := checkDenylist(inside); err != nil {
			return "", err
		}
	}
	return resolved, nil
}

// maxSymlinkHops bounds link following. EvalSymlinks would return ELOOP for a
// cycle, but this resolver follows links itself, so it needs its own budget.
const maxSymlinkHops = 40

// resolveWithin walks rel one component at a time from root, following
// symlinks by hand and checking containment at every hop.
//
// The obvious implementation — EvalSymlinks the whole path, then check the
// result — has a hole that is both serious and machine-dependent. A symlink
// pointing outside the workspace at a target that happens not to exist makes
// EvalSymlinks return ErrNotExist, which is indistinguishable from an ordinary
// missing file; the path is then treated as an in-workspace file that simply
// is not there, and the escape is never noticed. On a machine where the same
// target does exist, the identical link is correctly refused. A containment
// check whose answer depends on whether the attacker's target is present is
// not a containment check.
//
// Resolving stepwise closes that: every symlink's target is checked for
// containment when the link is read, whether or not the target exists.
func (w *Workspace) resolveWithin(rel string) (string, error) {
	cur := w.CanonicalRoot
	todo := strings.Split(filepath.ToSlash(rel), "/")
	hops := 0

	deny := func(reason string) (string, error) {
		return "", &Violation{Path: rel, Reason: reason}
	}

	for len(todo) > 0 {
		seg := todo[0]
		todo = todo[1:]

		switch seg {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			if !contained(cur, w.CanonicalRoot) {
				return deny("path traverses above the workspace root")
			}
			continue
		}

		next := filepath.Join(cur, seg)
		info, err := os.Lstat(next)
		if err != nil {
			if os.IsNotExist(err) {
				// A non-existent tail cannot hide a symlink — nothing exists to
				// be one — so it is safe to append, and the caller reports
				// file_not_found rather than a violation.
				out := filepath.Join(append([]string{next}, todo...)...)
				if !contained(out, w.CanonicalRoot) {
					return deny("resolves outside the workspace root")
				}
				return out, nil
			}
			return deny("path could not be inspected: " + err.Error())
		}

		if info.Mode()&os.ModeSymlink == 0 {
			cur = next
			if !contained(cur, w.CanonicalRoot) {
				return deny("resolves outside the workspace root")
			}
			continue
		}

		// A symlink: replace it with its target's components and keep walking,
		// so a link to a link to a link is followed the same way — and a link
		// to itself burns the hop budget instead of spinning.
		hops++
		if hops > maxSymlinkHops {
			return deny("symlink chain is too deep or cyclic")
		}
		target, err := os.Readlink(next)
		if err != nil {
			return deny("unreadable symlink: " + err.Error())
		}
		parts := strings.Split(filepath.ToSlash(target), "/")
		if filepath.IsAbs(target) {
			// Restart from the filesystem root and walk the target one component
			// at a time, so the per-step containment check above decides. With a
			// canonical root two or more levels deep (/home/me/ws) the first
			// component is a folder above the root, so every absolute target is
			// refused, even one that names a place inside the workspace. With a
			// one-component root (/workspace, common in containers) the first
			// component is the root itself and passes, so an absolute target
			// that names a place inside it is followed and accepted. A canonical
			// root of "/" contains everything.
			cur = string(filepath.Separator)
		}
		todo = append(parts, todo...)
	}

	if !contained(cur, w.CanonicalRoot) {
		return deny("resolves outside the workspace root")
	}
	return cur, nil
}

// contained reports whether p is the root or lives beneath it.
//
// The trailing separator is load-bearing: without it, /home/me/project-evil
// passes a prefix check against /home/me/project.
func contained(p, root string) bool {
	return p == root || strings.HasPrefix(p, root+string(filepath.Separator))
}

// checkDenylist refuses paths that no tool may touch.
//
// Each segment, and the base name, is compared after full Unicode case folding
// and the rest of pathkey.Key (foldName), and that is a correctness requirement
// rather than leniency. A
// case-insensitive filesystem resolves a name by case folding, so on it `.ENV`
// and `.env` name the same bytes on disk, and a denylist that compares bytes, or
// folds less than the filesystem does, is bypassable there by changing the
// spelling. macOS is a supported platform (plan §1). Found by
// FuzzResolveNeverEscapes; see plan §11 amendment 51.
//
// ASCII-only or strings.ToLower folding is not enough. Probed on APFS
// (2026-11-27): `.kirſch/config.toml` (U+017F, long s) and `server.Key`
// (U+212A, Kelvin sign) each opened the same file as `.kirsch/config.toml` and
// `server.key`. strings.ToLower maps the Kelvin sign to k but leaves the long s
// as it is; ASCII-only folding misses both. The same probe stat'ed the name
// q<c>q for every code point c from U+0080 to U+10FFFF, against files named
// q<s>q for the empty s and every one- to three-byte substring s of the denied
// names, and matched those two code points and no others; foldName maps each to
// the ASCII letter APFS matched.
//
// foldName now also normalises (it is pathkey.Key, shared with the patch
// layers), but no normalisation can alias a denied name on its own: they are all
// ASCII, and the only code points whose canonical decomposition is ASCII
// (golang.org/x/text/unicode/norm NFD, checked over every code point) are U+212A
// (to K, which folding already handles), U+037E (to ;) and U+1FEF (to `), and
// neither ; nor ` appears in a denied name. The APFS probe above agrees: no other
// code point matched. What Key adds for the denylist is the dotless ı (see
// foldName).
//
// On a case-sensitive filesystem this refuses a file genuinely named `.ENV`
// that is distinct from `.env`. That is the right trade: declining to read an
// oddly-named file costs nothing, while a security boundary whose behaviour
// depends on the filesystem is not a boundary.
func checkDenylist(rel string) error {
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == "." {
		return nil
	}
	if strings.HasPrefix(rel, "../") || rel == ".." {
		return &Violation{Path: rel, Reason: "path traverses above the workspace root"}
	}

	segments := strings.Split(rel, "/")
	for _, seg := range segments {
		folded := foldName(seg)
		for _, prefix := range denyPrefixes {
			if folded == prefix {
				return &Violation{Path: rel, Reason: prefix + "/ is never readable"}
			}
		}
	}

	base := foldName(segments[len(segments)-1])
	for _, pattern := range denyPatterns {
		if ok, _ := path.Match(pattern, base); ok {
			return &Violation{Path: rel, Reason: "matches the denied pattern " + pattern}
		}
	}
	return nil
}

// foldName returns name as pathkey.Key gives it, the form checkDenylist
// compares: NFD, full Unicode case folding, a simple upper-case pass and a second
// fold, then NFC. Every entry in denyPrefixes and denyPatterns is ASCII and lower
// case, which Key leaves unchanged, so the entries are compared as written;
// TestDenyEntriesAreFoldedASCII pins that.
//
// Key does everything full folding did (the long s and Kelvin sign spellings
// above) and more, so the denylist only grows. The one addition that reaches a
// denied name is the upper-case pass: the dotless ı upper-cases to I, so .gıt,
// .kırsch and ıd_rsa are refused. A filesystem that compares names through an
// upper-case table (exFAT, FAT, NTFS) can treat them as .git, .kirsch and id_rsa;
// APFS does not (the probe above), and on it refusing them only declines oddly
// named files. The normalisation steps reach no denied name, for the reason the
// checkDenylist docblock gives.
//
// internal/patch and internal/policy compare patch paths through the same Key,
// so the three cannot drift. internal/policy's shellKey is a separate rule for
// command names and still folds only.
func foldName(name string) string {
	return pathkey.Key(name)
}

// IsViolation reports whether err is a containment or denylist refusal.
func IsViolation(err error) bool {
	var v *Violation
	return errors.As(err, &v)
}

// IsInvalidPath reports whether err is malformed input rather than a refusal.
func IsInvalidPath(err error) bool {
	var e *InvalidPath
	return errors.As(err, &e)
}

// Rel returns the workspace-relative form of an absolute path.
func (w *Workspace) Rel(abs string) string {
	if r, err := filepath.Rel(w.CanonicalRoot, abs); err == nil {
		return filepath.ToSlash(r)
	}
	return abs
}

// Name is the workspace directory's base name, shown in the TUI header.
func (w *Workspace) Name() string { return filepath.Base(w.CanonicalRoot) }

// metaTTL bounds how stale branch and dirty state may be. The TUI header reads
// them on every render; shelling out to git that often would be absurd.
const metaTTL = 2 * time.Second

// Branch returns the current branch, or "" outside a Git repository.
func (w *Workspace) Branch() string {
	w.refreshMeta(false, false)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.branch
}

// IsDirty reports uncommitted changes.
func (w *Workspace) IsDirty() bool {
	w.refreshMeta(false, false)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dirty
}

// RefreshMetaReadOnly forces a re-read of branch and dirty state, ignoring the
// metaTTL cache. It runs git with --no-optional-locks and core.fsmonitor=false, so
// git does not take the index lock to write refreshed stat data back and starts
// no file system monitor. The footer comes out the same as the periodic read
// (Branch and IsDirty), which may refresh and rewrite the user's index like any
// `git status`. /undo uses this forced read so that it causes no index write
// (m8-d6 design note 4.4). A clean filter of the user's may still run while status
// hashes a file, and may write under .git, as in any status. There is no forcing
// variant that can write the index: none is needed, and it could be called by
// mistake.
func (w *Workspace) RefreshMetaReadOnly() { w.refreshMeta(true, true) }

// SetMetaReadOnly makes every later git status read of this workspace the
// read-only form (gitReadOnly: --no-optional-locks and core.fsmonitor=false), for
// the life of the workspace value. Branch, IsDirty (through refreshMeta) and
// DirtyCount all honour it, so no code path of a workspace with the flag set runs
// a plain `git status`, which may rewrite the index. It is a one-way latch with
// no way back, set by a shadow run before any session read (m8-d4, design note
// section 5). It is safe to call at any time and from any goroutine.
func (w *Workspace) SetMetaReadOnly() { w.metaReadOnly.Store(true) }

// MetaRead reports whether the branch and dirty state have been read at least
// once, by Branch, IsDirty or a refresh. SetShadow uses it to refuse a late call:
// a read made before the read-only latch was set may already have run a plain
// `git status`. It is false for a workspace outside a repository, which never
// runs one.
func (w *Workspace) MetaRead() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.metaValid
}

// DirtyCount returns the number of uncommitted changes in the workspace.
// It counts the entries in git status --porcelain. Returns 0 outside a repo.
// On git error, returns -1 and the error. After SetMetaReadOnly the status call
// is the read-only form.
func (w *Workspace) DirtyCount() (int, error) {
	if !w.IsGit {
		return 0, nil
	}
	run := w.git
	if w.metaReadOnly.Load() {
		run = w.gitReadOnly
	}
	out, err := run("status", "--porcelain")
	if err != nil {
		return -1, err
	}
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		return 0, nil
	}
	// One line per entry in the porcelain output.
	return len(strings.Split(trimmed, "\n")), nil
}

// git runs a read-only git subcommand in the workspace.
//
// One helper rather than three call sites, so the security argument is made
// once: the executable is a literal, every argument here is a literal, and
// nothing model- or repository-controlled reaches it. gosec G204.
func (w *Workspace) git(args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", w.Root}, args...)...).Output() // #nosec G204 -- literal binary, literal subcommands
	return string(out), err
}

// gitReadOnly is git for a read that must not write the index: the same literal
// binary and subcommand rules as git, plus --no-optional-locks (no opportunistic
// index refresh) and core.fsmonitor=false (no monitor is asked or started).
func (w *Workspace) gitReadOnly(args ...string) (string, error) {
	full := append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false"}, args...)
	return w.git(full...)
}

// repoEnvVars are the environment variables that change which repository, work
// tree, index or object store git reads. It is the list the git tools remove from
// every call (internal/tool, repoEnv, which this package cannot import);
// TestRepoEnvVarsMatchTheGitTools in that package keeps the two equal.
var repoEnvVars = []string{
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_COMMON_DIR",
	"GIT_NAMESPACE",
}

// RepoEnvVars returns a copy of the names of the environment variables that point
// git at another repository, work tree, index or object store.
func RepoEnvVars() []string { return append([]string(nil), repoEnvVars...) }

// envWithoutRepoVars returns env without the variables of repoEnvVars.
func envWithoutRepoVars(env []string) []string {
	kept := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, v := range repoEnvVars {
			if name == v {
				drop = true
				break
			}
		}
		if !drop {
			kept = append(kept, kv)
		}
	}
	return kept
}

// gitOwnRepo is git for a read of this workspace's own repository layout: the same
// literal binary and `-C w.Root` as git, with the repository variables removed from
// the environment, as the git tools do (tool.RunGit). A GIT_DIR or GIT_COMMON_DIR
// inherited from the caller therefore cannot point the read at another repository.
func (w *Workspace) gitOwnRepo(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", w.Root}, args...)...) // #nosec G204 -- literal binary, literal subcommands
	cmd.Env = envWithoutRepoVars(os.Environ())
	out, err := cmd.Output()
	return string(out), err
}

// GitDirs returns the repository's git directory and its common directory, both
// absolute and cleaned, read with `git rev-parse --absolute-git-dir
// --git-common-dir` in the workspace root. The two differ in a linked worktree.
// Either may lie outside the workspace root. For a workspace that is not a
// repository there are none: it returns "", "" and a nil error. It is a read of
// the repository's layout and writes nothing (rev-parse does not touch the
// index).
//
// --absolute-git-dir always prints an absolute path, but --git-common-dir can
// print one relative to the directory git ran in, so each printed path is joined
// to w.Root when it is relative (git ran with -C w.Root), then cleaned. That does
// not depend on a git version: --path-format=absolute needs git 2.31. The
// function fails closed. It returns an error when git fails, when the output is
// not exactly two non-empty lines, or when a path is still not absolute after the
// join, and the caller must then refuse to go on. Used by the shadow run's start
// check (m8-d4, design note section 2.1).
//
// Unlike Branch, IsDirty and DirtyCount, which read through w.git with the caller's
// environment as the TUI always has, GitDirs removes the repository variables
// (GIT_DIR, GIT_COMMON_DIR and the rest, see RepoEnvVars) before it runs git, as the
// git tools do. Otherwise a GIT_DIR pointing at another repository would make the
// start check measure that repository's directories, and a data root inside the
// workspace's real git directory could pass (review 5c, S1). It is not done in w.git
// itself because w.git feeds the TUI's header and /status, whose behaviour this
// mission does not change.
func (w *Workspace) GitDirs() (gitDir, commonDir string, err error) {
	if !w.IsGit {
		return "", "", nil
	}
	out, err := w.gitOwnRepo("rev-parse", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		return "", "", fmt.Errorf("read git directories: %w", err)
	}
	lines := strings.Split(strings.TrimRight(out, "\r\n"), "\n")
	if len(lines) != 2 || strings.TrimSpace(lines[0]) == "" || strings.TrimSpace(lines[1]) == "" {
		return "", "", fmt.Errorf("read git directories: unexpected git output %q", out)
	}
	resolved := make([]string, 2)
	for i, p := range lines {
		p = strings.TrimRight(p, "\r")
		if !filepath.IsAbs(p) {
			p = filepath.Join(w.Root, p)
		}
		p = filepath.Clean(p)
		if !filepath.IsAbs(p) {
			return "", "", fmt.Errorf("read git directories: %q is not an absolute path", p)
		}
		resolved[i] = p
	}
	return resolved[0], resolved[1], nil
}

// refreshMeta re-reads the branch and the dirty flag unless they are fresh and
// force is false. readOnly makes every git call a gitReadOnly one, and so does
// the workspace's own SetMetaReadOnly latch, whatever the caller passed.
func (w *Workspace) refreshMeta(force, readOnly bool) {
	if !w.IsGit {
		return
	}
	readOnly = readOnly || w.metaReadOnly.Load()
	w.mu.Lock()
	fresh := w.metaValid && time.Since(w.metaAt) < metaTTL
	w.mu.Unlock()
	if fresh && !force {
		return
	}
	run := w.git
	if readOnly {
		run = w.gitReadOnly
	}

	// rev-parse --abbrev-ref HEAD fails in a repository with no commits, which
	// is a normal state (git init, then start work). symbolic-ref still knows
	// the branch name, so fall back rather than reporting none.
	branch := ""
	if out, err := run("rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		branch = strings.TrimSpace(out)
	}
	if branch == "" || branch == "HEAD" {
		if out, err := run("symbolic-ref", "--short", "HEAD"); err == nil {
			branch = strings.TrimSpace(out)
		}
	}
	dirty := false
	if out, err := run("status", "--porcelain"); err == nil {
		dirty = len(strings.TrimSpace(out)) > 0
	}

	w.mu.Lock()
	w.branch, w.dirty, w.metaAt, w.metaValid = branch, dirty, time.Now(), true
	w.mu.Unlock()
}
