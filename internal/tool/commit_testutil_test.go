package tool

// Test helpers for the m8-d9 commit runner and touched set (design note section 8):
// a repository that no developer configuration can leak into, the two git version
// gates, the one wrapper around t.Skip that KIRSCH_TEST_NO_SKIP turns into a
// failure, and a recording seam.
//
// Secrets: nothing here prints, logs or stores the process environment or any
// value of it other than one a test set itself. Failure messages name variables.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/workspace"
)

// minGitConfigHooks is the first git version that has both the hook.<name>.command
// key and the hook.<event>.enabled key (design 8, skip rule 1; Q28, a v0.4.0 release
// blocker). Source, read from git's own files on 2026-12-30:
//   - hook.<name>.command, .event and .enabled are new in 2.54.0:
//     Documentation/RelNotes/2.54.0.adoc, "Hook commands are now allowed to be defined
//     (possibly centrally) in the configuration files".
//   - hook.<event>.enabled is not in Documentation/config/hook.adoc at v2.54.0 and is
//     in it at v2.55.0 ("Switch to enable or disable all hooks for the <event> hook
//     event"), together with "Using a known event name as a friendly-name is a fatal
//     error". The 2.55.0 release notes do not list it, so the tag's documentation is
//     the source.
//
// The constant is the later of the two: a control that arms a configured hook and
// the per-event switch together needs 2.55.0. On a git below it the controls skip,
// and under KIRSCH_TEST_NO_SKIP=1 they fail, which says nothing exercised them.
const minGitConfigHooks = "2.55.0"

// skipTest is the one place a test skips for a reason of the environment. With
// KIRSCH_TEST_NO_SKIP=1 it fails instead, so a run that must exercise every control
// says so when one was not exercised (design 8, skip rule 4).
func skipTest(t *testing.T, format string, args ...any) {
	t.Helper()
	msg := fmt.Sprintf(format, args...)
	if os.Getenv("KIRSCH_TEST_NO_SKIP") == "1" {
		t.Fatalf("KIRSCH_TEST_NO_SKIP=1 and the test would skip: %s", msg)
	}
	t.Skip(msg)
}

// parseVersion reads the leading numbers of a version such as "2.48.0" or
// "2.39.5" into up to three numbers; a missing or non-numeric part is 0.
func parseVersion(s string) [3]int {
	var v [3]int
	for i, part := range strings.SplitN(s, ".", 3) {
		digits := part
		for j, r := range part {
			if r < '0' || r > '9' {
				digits = part[:j]
				break
			}
		}
		v[i], _ = strconv.Atoi(digits)
	}
	return v
}

// versionBelow reports whether a is a lower version than b.
func versionBelow(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// gitVersion returns the version of the git on PATH, or fails the test.
func gitVersion(t *testing.T) [3]int {
	t.Helper()
	out, err := exec.Command("git", "--version").Output()
	if err != nil {
		t.Fatalf("git --version: %v", err)
	}
	// "git version 2.48.0" or "git version 2.39.5 (Apple Git-154)".
	fields := strings.Fields(string(out))
	if len(fields) < 3 {
		t.Fatalf("git --version printed %d fields, want at least 3", len(fields))
	}
	return parseVersion(fields[2])
}

// requireGitAtLeast skips the test when the git on PATH is older than lowest,
// naming both versions and why the feature is needed. It is a gate for a git
// feature that an old git lacks (design 8, skip rule 2).
func requireGitAtLeast(t *testing.T, lowest, why string) {
	t.Helper()
	if have := gitVersion(t); versionBelow(have, parseVersion(lowest)) {
		skipTest(t, "git %d.%d.%d is older than %s, which %s", have[0], have[1], have[2], lowest, why)
	}
}

// requireGitHooksKeys gates a test that arms hook.<event>.enabled or
// hook.<name>.command on minGitConfigHooks (design 8, skip rule 1).
func requireGitHooksKeys(t *testing.T) {
	t.Helper()
	requireGitAtLeast(t, minGitConfigHooks, "has the hook.<event>.enabled and hook.<name>.command keys")
}

// isolateGitEnv gives the test a git that no developer configuration reaches: every
// GIT_* variable of the process except the three config selectors is unset for the
// test, HOME and XDG_CONFIG_HOME are empty folders, the system config is off and
// GIT_CONFIG_GLOBAL is an empty file (design 8). It only names variables, never
// prints one.
func isolateGitEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(strings.ToUpper(name), "GIT_") {
			t.Setenv(name, "") // registers the restore of the original value
			if err := os.Unsetenv(name); err != nil {
				t.Fatalf("unset %s: %v", name, err)
			}
		}
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
}

// newRepo creates a git repository in a temp folder with one commit holding a.txt
// ("one\n"), under an isolated git environment (isolateGitEnv), and returns the
// root and a workspace on it. Tests that use it must not run in parallel: the
// environment is the process's.
func newRepo(t *testing.T) (string, *workspace.Workspace) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		skipTest(t, "git not on PATH")
	}
	isolateGitEnv(t)
	root := t.TempDir()
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "config", "user.name", "Test User")
	gitIn(t, root, "config", "user.email", "test@example.invalid")
	gitIn(t, root, "config", "commit.gpgsign", "false")
	writeRel(t, root, "a.txt", "one\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", "init")
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, ws
}

// writeRel writes content to root/rel, creating folders, and fails the test on error.
func writeRel(t *testing.T, root, rel, content string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil { // #nosec G306 -- a test file in a temp folder
		t.Fatal(err)
	}
}

// newTouchSetForTest is the one way a test gets a TouchSet whose runner has a seam
// (design 1.4): nothing outside a test file calls it.
func newTouchSetForTest(seam *commitSeam) *TouchSet {
	s := NewTouchSet()
	s.runner.seam = seam
	return s
}

// callLog records every git call of a runner, safe for concurrent use.
//
// Calls is exported on purpose (review 5a-3f, W-B): fmt calls a String method only on a
// value it can reach through exported fields, so with an unexported field a %v of a
// callLog held by value, or inside a struct, would print each commitCall raw, Env
// included. Through an exported field it reaches commitCall.String, which never shows
// Env. The String and GoString below cover a *callLog as well.
type callLog struct {
	mu    sync.Mutex
	Calls []commitCall
}

// String implements fmt.Stringer for a *callLog: the number of calls and each call as
// commitCall.String words it, never the environment. It takes the lock.
func (l *callLog) String() string {
	return fmt.Sprintf("callLog%v", l.all())
}

// GoString implements fmt.GoStringer, so %#v of a *callLog is as safe as %v.
func (l *callLog) GoString() string { return l.String() }

// seam returns a commitSeam that records into the log.
func (l *callLog) seam() *commitSeam {
	return &commitSeam{record: func(c commitCall) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.Calls = append(l.Calls, c)
	}}
}

// all returns a copy of the recorded calls.
func (l *callLog) all() []commitCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]commitCall(nil), l.Calls...)
}

// subs returns the subcommand of each recorded call: the first argument after the
// flag list that is not an option or the value of -c.
func (l *callLog) subs() []string {
	var out []string
	for _, c := range l.all() {
		out = append(out, subOf(c.Args))
	}
	return out
}

// subOf finds the git subcommand in an argument list: it skips "-c <kv>" pairs and
// every other option.
func subOf(args []string) string {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-c":
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return a
		}
	}
	return ""
}

// has reports whether the argument list holds arg exactly.
func has(args []string, arg string) bool {
	for _, a := range args {
		if a == arg {
			return true
		}
	}
	return false
}

// allowApprover approves every request and refuses nothing.
type allowApprover struct{}

func (allowApprover) Request(context.Context, ApprovalRequest) policy.Decision {
	return policy.DecisionAllow
}
func (allowApprover) Resolve(int64, policy.Decision) {}
func (allowApprover) Refused(string, string)         {}

// modifies builds the FileChange list Begin takes for a modify of each path.
func modifies(paths ...string) []patch.FileChange {
	out := make([]patch.FileChange, len(paths))
	for i, p := range paths {
		out[i] = patch.FileChange{Op: patch.OpModify, Path: p}
	}
	return out
}

// renameChange builds one rename change: with no hunks (a pure rename) unless
// withEdit is set.
func renameChange(oldPath, newPath string, withEdit bool) patch.FileChange {
	c := patch.FileChange{Op: patch.OpRename, OldPath: oldPath, Path: newPath}
	if withEdit {
		c.Hunks = []patch.Hunk{{}}
	}
	return c
}

// entryOf returns the snapshot entry for path, or fails the test.
func entryOf(t *testing.T, s *TouchSet, path string) touchEntry {
	t.Helper()
	for _, e := range s.snapshot() {
		if e.Path == path {
			return e
		}
	}
	t.Fatalf("no entry for %q in the set", path)
	return touchEntry{}
}

// hasEntry reports whether the set holds path.
func hasEntry(s *TouchSet, path string) bool {
	for _, e := range s.snapshot() {
		if e.Path == path {
			return true
		}
	}
	return false
}
