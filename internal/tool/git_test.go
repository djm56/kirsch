package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/workspace"
)

// These tests drive the git_diff tool on real repositories whose tracked files
// include ones the path denylist refuses. Every repository also holds a control
// file that is allowed and modified, and each test asserts the control is shown
// and the denied content is not, so a diff that shows nothing at all cannot
// pass.

const (
	// diffSecret is the line added to every denied file; it must never reach the
	// tool's output.
	diffSecret = "secret-added-line-5b1e"
	// diffControl is the line added to every allowed file.
	diffControl = "control-added-line-5b1e"
)

// gitIn runs git in dir for test setup and fails the test on error.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- literal binary, test arguments
	cmd.Env = gitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// diffRepo creates a repository in a temp dir that tracks every name in names
// with the content "base", commits it, then appends diffSecret to each name
// that the denylist refuses and diffControl to each that it allows. With staged
// set, the changes are added to the index. It returns the workspace on the
// repository root. Parent folders are created as needed.
func diffRepo(t *testing.T, names []string, staged bool) *workspace.Workspace {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "config", "user.email", "t@e.com")
	gitIn(t, dir, "config", "user.name", "T")
	// A deny-by-default check: the denylist itself decides which lines to add,
	// so the test and the tool agree on what "denied" means.
	probe, err := workspace.Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		abs := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(abs, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- test temp dir
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(body); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range names {
		write(name, "base\n")
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "init")
	for _, name := range names {
		if _, err := probe.Resolve(name); err != nil {
			write(name, diffSecret+"\n")
		} else {
			write(name, diffControl+"\n")
		}
	}
	if staged {
		gitIn(t, dir, "add", "-A")
	}
	return probe
}

// diffTool invokes git_diff on ws with the given input.
func diffTool(t *testing.T, ws *workspace.Workspace, in map[string]any) Result {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return (&GitDiff{WS: ws}).Invoke(context.Background(), json.RawMessage(raw))
}

// assertNoSecret fails when the result's content or summary holds diffSecret.
func assertNoSecret(t *testing.T, res Result) {
	t.Helper()
	if strings.Contains(res.Content, diffSecret) || strings.Contains(res.DisplaySummary, diffSecret) {
		t.Errorf("git_diff showed a denied file's content:\n%s", res.Content)
	}
}

// TestGitDiffKeepsDeniedFilesOut runs git_diff over repositories that track
// denied files next to an allowed, modified control, with and without a path,
// staged or not. In every case the denied content is absent and the control's is
// present.
func TestGitDiffKeepsDeniedFilesOut(t *testing.T) {
	cases := []struct {
		name   string
		names  []string
		input  map[string]any
		wantIn []string // paths whose diff must appear
	}{
		{"no path", []string{"a.txt", ".env", "x.pem"}, map[string]any{}, []string{"a.txt"}},
		{"dot", []string{"a.txt", ".env"}, map[string]any{"path": "."}, []string{"a.txt"}},
		{"directory holding denied files", []string{"sub/ok.txt", "sub/.env", "sub/server.key", "other.txt"}, map[string]any{"path": "sub"}, []string{"sub/ok.txt"}},
		{"directory with trailing slash", []string{"sub/ok.txt", "sub/.env"}, map[string]any{"path": "sub/"}, []string{"sub/ok.txt"}},
		{"nested denied files, no path", []string{"a.txt", "sub/.env", "sub/server.key", "deep/er/.env.local"}, map[string]any{}, []string{"a.txt"}},
		{"git and kirsch content", []string{"a.txt", ".kirsch/config.toml", "sub/.kirsch/x"}, map[string]any{}, []string{"a.txt"}},
		{"ssh material", []string{"a.txt", ".ssh/config", "sub/.ssh/known_hosts", "id_rsa", "keys/id_ed25519", "id_ecdsa", "id_dsa"}, map[string]any{}, []string{"a.txt"}},
		{"public keys are shown", []string{"id_rsa", "id_rsa.pub", "keys/id_ed25519.pub"}, map[string]any{}, []string{"id_rsa.pub", "keys/id_ed25519.pub"}},
		{"folded upper case", []string{"a.txt", ".ENV"}, map[string]any{}, []string{"a.txt"}},
		{"folded long s in a hidden folder", []string{"a.txt", ".kirſch/config.toml"}, map[string]any{}, []string{"a.txt"}},
		{"folded Kelvin sign", []string{"a.txt", "server.Key"}, map[string]any{}, []string{"a.txt"}},
		{"star is a literal name", []string{"*", ".env"}, map[string]any{"path": "*"}, []string{"*"}},
		{"top magic is a literal name", []string{":(top).env", ".env"}, map[string]any{"path": ":(top).env"}, []string{":(top).env"}},
		{"glob in a path is a literal name", []string{"a.txt", "docs/.env", "docs/note.txt"}, map[string]any{"path": "docs/*"}, nil},
	}
	for _, tc := range cases {
		for _, staged := range []bool{false, true} {
			name := tc.name
			if staged {
				name += " staged"
			}
			t.Run(name, func(t *testing.T) {
				ws := diffRepo(t, tc.names, staged)
				in := map[string]any{"staged": staged}
				for k, v := range tc.input {
					in[k] = v
				}
				res := diffTool(t, ws, in)
				if !res.OK {
					t.Fatalf("git_diff: %v", res.Error)
				}
				assertNoSecret(t, res)
				for _, p := range tc.wantIn {
					if !strings.Contains(res.Content, "+++ b/"+p) || !strings.Contains(res.Content, "+"+diffControl) {
						t.Errorf("control %q is not shown:\n%s", p, res.Content)
					}
				}
				if len(tc.wantIn) == 0 && strings.Contains(res.Content, "+++ ") {
					t.Errorf("a glob path matched files, so it was not read literally:\n%s", res.Content)
				}
			})
		}
	}
}

// TestGitDiffRefusesADeniedPath covers the check that was already there: a path
// that is itself denied is refused before git runs, whether it names the file or
// a spelling of it.
func TestGitDiffRefusesADeniedPath(t *testing.T) {
	ws := diffRepo(t, []string{"a.txt", ".env", "sub/.env", ".ssh/config"}, false)
	for _, p := range []string{".env", "sub/.env", ".ENV", ".ssh/config", ".ssh", "id_rsa"} {
		res := diffTool(t, ws, map[string]any{"path": p})
		if res.OK {
			t.Errorf("path %q was not refused:\n%s", p, res.Content)
		}
		assertNoSecret(t, res)
	}
}

// TestGitDiffReportsWhatItWithheld checks the summary and content when denied
// files were left out: the count of files shown stays the count of files shown,
// the withheld count is stated without naming a file, and a diff with nothing
// but denied files says so rather than "no changes".
func TestGitDiffReportsWhatItWithheld(t *testing.T) {
	t.Run("some shown, one withheld", func(t *testing.T) {
		res := diffTool(t, diffRepo(t, []string{"a.txt", ".env"}, false), map[string]any{})
		if res.DisplaySummary != "1 files changed · 1 withheld" {
			t.Errorf("summary = %q", res.DisplaySummary)
		}
		if !strings.HasSuffix(res.Content, "\n1 file withheld by the denylist\n") {
			t.Errorf("content does not end with the withheld note:\n%s", res.Content)
		}
		if strings.Contains(res.Content, ".env") {
			t.Errorf("content names the withheld file:\n%s", res.Content)
		}
	})
	t.Run("two withheld, staged", func(t *testing.T) {
		res := diffTool(t, diffRepo(t, []string{"a.txt", ".env", "sub/server.key"}, true), map[string]any{"staged": true})
		if res.DisplaySummary != "staged · 1 files changed · 2 withheld" {
			t.Errorf("summary = %q", res.DisplaySummary)
		}
		if !strings.HasSuffix(res.Content, "\n2 files withheld by the denylist\n") {
			t.Errorf("content does not end with the withheld note:\n%s", res.Content)
		}
	})
	t.Run("only denied files changed", func(t *testing.T) {
		res := diffTool(t, diffRepo(t, []string{".env"}, false), map[string]any{})
		if res.DisplaySummary != "no changes shown · 1 withheld" || res.Content != "1 file withheld by the denylist\n" {
			t.Errorf("summary = %q, content = %q", res.DisplaySummary, res.Content)
		}
	})
	t.Run("control: nothing withheld", func(t *testing.T) {
		res := diffTool(t, diffRepo(t, []string{"a.txt"}, false), map[string]any{})
		if res.DisplaySummary != "1 files changed" || strings.Contains(res.Content, "withheld") {
			t.Errorf("summary = %q, content:\n%s", res.DisplaySummary, res.Content)
		}
	})
	t.Run("control: no changes", func(t *testing.T) {
		ws := diffRepo(t, []string{"a.txt"}, false)
		gitIn(t, ws.Root, "checkout", "--", "a.txt")
		res := diffTool(t, ws, map[string]any{})
		if res.DisplaySummary != "no changes" || res.Content != "no changes\n" {
			t.Errorf("summary = %q, content = %q", res.DisplaySummary, res.Content)
		}
	})
}

// TestGitDiffIgnoresPathspecEnvironment sets each variable that changes how git
// reads a pathspec and asserts the output is the same as with none set: the
// denied files stay out, the control stays in, and a path of "sub" still means
// the folder and a path of "sub/*" is still a literal name.
func TestGitDiffIgnoresPathspecEnvironment(t *testing.T) {
	names := []string{"a.txt", ".env", "sub/ok.txt", "sub/.env", "sub/server.key"}
	inputs := []map[string]any{{}, {"path": "."}, {"path": "sub"}, {"path": "sub/*"}}
	baseline := make([]Result, len(inputs))
	ws := diffRepo(t, names, false)
	for i, in := range inputs {
		baseline[i] = diffTool(t, ws, in)
	}
	for _, v := range []string{"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS"} {
		t.Run(v, func(t *testing.T) {
			t.Setenv(v, "1")
			for i, in := range inputs {
				res := diffTool(t, ws, in)
				if !res.OK {
					t.Fatalf("input %v: %v", in, res.Error)
				}
				assertNoSecret(t, res)
				if res.Content != baseline[i].Content || res.DisplaySummary != baseline[i].DisplaySummary {
					t.Errorf("input %v: output changed with %s set:\n%s\nwant\n%s", in, v, res.Content, baseline[i].Content)
				}
			}
			if !strings.Contains(baseline[0].Content, "+"+diffControl) {
				t.Errorf("control: no control line in the baseline:\n%s", baseline[0].Content)
			}
		})
	}
}

// TestGitDiffInASubdirectoryWorkspace roots the workspace in a folder of the
// repository. Only that folder's changes are shown, named relative to it, and a
// denied file in the folder, and a changed file above it, are not.
func TestGitDiffInASubdirectoryWorkspace(t *testing.T) {
	root := diffRepo(t, []string{"top.txt", ".env", "app/ok.txt", "app/.env"}, false)
	ws, err := workspace.Detect(filepath.Join(root.Root, "app"))
	if err != nil {
		t.Fatal(err)
	}
	res := diffTool(t, ws, map[string]any{})
	if !res.OK {
		t.Fatalf("git_diff: %v", res.Error)
	}
	assertNoSecret(t, res)
	if !strings.Contains(res.Content, "+++ b/ok.txt") || !strings.Contains(res.Content, "+"+diffControl) {
		t.Errorf("control ok.txt is not shown, named relative to the workspace:\n%s", res.Content)
	}
	if strings.Contains(res.Content, "top.txt") {
		t.Errorf("a file above the workspace root was shown:\n%s", res.Content)
	}
}

// TestRunGitDropsPathspecEnvironment checks RunGit itself: a variable that
// would make git read every pathspec as a literal is not passed to the child,
// so a glob pathspec still matches, and without the variable set the same call
// gives the same answer (the control).
func TestRunGitDropsPathspecEnvironment(t *testing.T) {
	ws := diffRepo(t, []string{"a.txt", "b.txt"}, false)
	list := func() string {
		out, err := RunGit(context.Background(), ws.Root, "diff", "--name-only", "--", "*.txt")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	want := list()
	if !strings.Contains(want, "a.txt") || !strings.Contains(want, "b.txt") {
		t.Fatalf("control: the glob did not match both files: %q", want)
	}
	t.Setenv("GIT_LITERAL_PATHSPECS", "1")
	if got := list(); got != want {
		t.Errorf("RunGit with GIT_LITERAL_PATHSPECS set = %q, want %q", got, want)
	}
}

// TestGitEnvDropsRepositoryVariables sets each variable that can point git at
// another repository, work tree, index or object store, and asserts gitEnv
// does not pass it on.
func TestGitEnvDropsRepositoryVariables(t *testing.T) {
	for name := range repoEnv {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, t.TempDir())
			for _, kv := range gitEnv() {
				if got, _, _ := strings.Cut(kv, "="); got == name {
					t.Errorf("gitEnv still holds %s", kv)
				}
			}
		})
	}
	t.Run("GIT_CONFIG_COUNT is kept", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_COUNT", "0")
		if !slices.Contains(gitEnv(), "GIT_CONFIG_COUNT=0") {
			t.Error("gitEnv dropped GIT_CONFIG_COUNT, which is not a repository variable")
		}
	})
}

// TestGitDiffIgnoresRepositoryEnvironment sets each repository-redirecting
// variable to a place that is not the workspace and asserts git_diff gives the
// same answer as with none set. A control runs plain git with
// GIT_WORK_TREE set to an empty folder and shows it changes the answer, so the
// setup does reach the leak the tool must not have.
func TestGitDiffIgnoresRepositoryEnvironment(t *testing.T) {
	ws := diffRepo(t, []string{"a.txt", ".env"}, false)
	baseline := diffTool(t, ws, map[string]any{})
	if !baseline.OK || !strings.Contains(baseline.Content, "+"+diffControl) {
		t.Fatalf("control: baseline is wrong: %v\n%s", baseline.Error, baseline.Content)
	}

	// With GIT_WORK_TREE on an empty folder, plain git sees a.txt as deleted
	// from the tree it was told to read.
	cmd := exec.Command("git", "-C", ws.Root, "diff", "--no-color") // #nosec G204 -- literal binary, test arguments
	cmd.Env = append(os.Environ(), "GIT_WORK_TREE="+t.TempDir())
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("control: %v", err)
	}
	if !strings.Contains(string(raw), "deleted file mode") {
		t.Fatalf("control: GIT_WORK_TREE did not change what plain git shows:\n%s", raw)
	}

	for name := range repoEnv {
		t.Run(name, func(t *testing.T) {
			other := t.TempDir()
			value := other
			if name == "GIT_NAMESPACE" {
				value = "elsewhere"
			}
			t.Setenv(name, value)
			res := diffTool(t, ws, map[string]any{})
			if !res.OK {
				t.Fatalf("git_diff with %s set: %v", name, res.Error)
			}
			if res.Content != baseline.Content || res.DisplaySummary != baseline.DisplaySummary {
				t.Errorf("output changed with %s set:\n%s\nwant\n%s", name, res.Content, baseline.Content)
			}
			assertNoSecret(t, res)
		})
	}
}

// These tests cover the ways a kept name can still pull in a denied file or a
// denied file's content: a folder and a file swapping places under one name, a
// submodule printed inline, and the batching that keeps the second git call's
// arguments short.

const (
	// typeChangeOld is the content of the denied file that a type change deletes
	// or replaces; it must never reach the tool's output.
	typeChangeOld = "old-secret-line-7c2d"
	// typeChangeFile is the content of the allowed file that a type change
	// deletes, and must be shown.
	typeChangeFile = "control-old-line-7c2d"
)

// gitTry runs git in dir for setup that a git version may refuse, and returns
// the error instead of failing the test.
func gitTry(dir string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- literal binary, test arguments
	cmd.Env = gitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %v: %v\n%s", args, err, out)
	}
	return nil
}

// putFile writes body to dir/name, creating parent folders.
func putFile(t *testing.T, dir, name, body string) {
	t.Helper()
	abs := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// plainRepo creates an empty repository with a committer and returns a
// workspace on it.
func plainRepo(t *testing.T) *workspace.Workspace {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "config", "user.email", "t@e.com")
	gitIn(t, dir, "config", "user.name", "T")
	ws, err := workspace.Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// folderToFileRepo commits foo/.env (typeChangeOld), then replaces the folder
// foo with a file foo holding diffControl, and stages it. HEAD holds a denied
// file under foo; the index holds an allowed file named foo.
func folderToFileRepo(t *testing.T) *workspace.Workspace {
	t.Helper()
	ws := plainRepo(t)
	putFile(t, ws.Root, "foo/.env", typeChangeOld+"\n")
	gitIn(t, ws.Root, "add", "-A")
	gitIn(t, ws.Root, "commit", "-qm", "init")
	gitIn(t, ws.Root, "rm", "-rq", "foo")
	putFile(t, ws.Root, "foo", diffControl+"\n")
	gitIn(t, ws.Root, "add", "foo")
	return ws
}

// fileToFolderRepo commits a file foo (typeChangeFile), then replaces it with
// the folder foo holding .env (diffSecret), and stages it. HEAD holds an allowed
// file named foo; the index holds a denied file under foo.
func fileToFolderRepo(t *testing.T) *workspace.Workspace {
	t.Helper()
	ws := plainRepo(t)
	putFile(t, ws.Root, "foo", typeChangeFile+"\n")
	gitIn(t, ws.Root, "add", "-A")
	gitIn(t, ws.Root, "commit", "-qm", "init")
	gitIn(t, ws.Root, "rm", "-q", "foo")
	putFile(t, ws.Root, "foo/.env", diffSecret+"\n")
	gitIn(t, ws.Root, "add", "foo/.env")
	return ws
}

// assertAbsent fails when the result's content holds s.
func assertAbsent(t *testing.T, res Result, s string) {
	t.Helper()
	if strings.Contains(res.Content, s) || strings.Contains(res.DisplaySummary, s) {
		t.Errorf("git_diff output holds %q:\n%s", s, res.Content)
	}
}

// TestGitDiffTypeChange covers a folder and a file swapping places under one
// name. A literal pathspec for the kept name also matches the denied file below
// it, so a diff of the kept name alone would print the denied file's old or new
// lines. Each case has a control (the kept name's own change is shown) and
// asserts the denied text is absent, with and without a path.
func TestGitDiffTypeChange(t *testing.T) {
	inputs := []map[string]any{{}, {"path": "foo"}, {"path": "."}}

	t.Run("folder replaced by file, staged", func(t *testing.T) {
		ws := folderToFileRepo(t)
		for _, in := range inputs {
			in["staged"] = true
			res := diffTool(t, ws, in)
			if !res.OK {
				t.Fatalf("input %v: %v", in, res.Error)
			}
			assertNoSecret(t, res)
			assertAbsent(t, res, typeChangeOld)
			if !strings.Contains(res.Content, "+++ b/foo") || !strings.Contains(res.Content, "+"+diffControl) {
				t.Errorf("input %v: control foo is not shown:\n%s", in, res.Content)
			}
			if !strings.Contains(res.DisplaySummary, "1 withheld") {
				t.Errorf("input %v: summary = %q, want a withheld count", in, res.DisplaySummary)
			}
		}
	})

	t.Run("file replaced by folder, staged", func(t *testing.T) {
		ws := fileToFolderRepo(t)
		for _, in := range inputs {
			in["staged"] = true
			res := diffTool(t, ws, in)
			if !res.OK {
				t.Fatalf("input %v: %v", in, res.Error)
			}
			assertNoSecret(t, res)
			if !strings.Contains(res.Content, "--- a/foo") || !strings.Contains(res.Content, "-"+typeChangeFile) {
				t.Errorf("input %v: control foo is not shown:\n%s", in, res.Content)
			}
			if !strings.Contains(res.DisplaySummary, "1 withheld") {
				t.Errorf("input %v: summary = %q, want a withheld count", in, res.DisplaySummary)
			}
		}
	})

	// Not staged: intent-to-add on foo makes git drop foo/.env from the index
	// (git 2.48), so the unstaged diff holds no name under foo and cannot reach
	// the gap; the case keeps that true. If a git refuses the setup it is
	// skipped, and the staged cases above hold the property.
	t.Run("folder replaced by file, not staged", func(t *testing.T) {
		ws := plainRepo(t)
		putFile(t, ws.Root, "foo/.env", typeChangeOld+"\n")
		gitIn(t, ws.Root, "add", "-A")
		gitIn(t, ws.Root, "commit", "-qm", "init")
		if err := os.RemoveAll(filepath.Join(ws.Root, "foo")); err != nil {
			t.Fatal(err)
		}
		putFile(t, ws.Root, "foo", diffControl+"\n")
		if err := gitTry(ws.Root, "add", "-N", "foo"); err != nil {
			t.Skipf("this git does not stage the type change as intent-to-add: %v", err)
		}
		res := diffTool(t, ws, map[string]any{})
		if !res.OK {
			t.Fatalf("git_diff: %v", res.Error)
		}
		assertAbsent(t, res, typeChangeOld)
		if !strings.Contains(res.Content, "+++ b/foo") {
			t.Errorf("control foo is not shown:\n%s", res.Content)
		}
	})
}

// TestGroupDiffNames pins how kept and withheld names become pathspec groups: a
// withheld name below a kept root is excluded from it, a kept name below another
// kept name is not a second root, and a withheld name below no root is dropped.
func TestGroupDiffNames(t *testing.T) {
	kept := []string{"foo", "foo/bar", "z", "foo-x"}
	withheld := []string{"foo/.env", "y/.env", "foo/bar/.env", "foo-x/.env"}
	got := groupDiffNames(kept, withheld)
	want := []diffGroup{
		{root: "foo", excludes: []string{"foo/.env", "foo/bar/.env"}},
		{root: "z"},
		// "foo-x" only shares a prefix with "foo", so it is its own root.
		{root: "foo-x", excludes: []string{"foo-x/.env"}},
	}
	if len(got) != len(want) {
		t.Fatalf("groups = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].root != want[i].root || !slices.Equal(got[i].excludes, want[i].excludes) {
			t.Errorf("group %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestDiffInBatchesRefusesADeniedSelection runs the second pass on a group that
// lacks the exclude, which is the gap the excludes close, and expects the
// per-batch check to refuse it. With the exclude the same call succeeds and
// shows the control, so the refusal is the check's and not a broken setup.
func TestDiffInBatchesRefusesADeniedSelection(t *testing.T) {
	ws := folderToFileRepo(t)
	ctx := context.Background()

	out, err := diffInBatches(ctx, ws, true, []diffGroup{{root: "foo"}}, diffArgBudget)
	if !errors.Is(err, errDeniedSelected) {
		t.Errorf("without the exclude: err = %v, want errDeniedSelected", err)
	}
	if strings.Contains(out, typeChangeOld) {
		t.Errorf("without the exclude, the denied content was returned:\n%s", out)
	}

	out, err = diffInBatches(ctx, ws, true, []diffGroup{{root: "foo", excludes: []string{"foo/.env"}}}, diffArgBudget)
	if err != nil {
		t.Fatalf("with the exclude: %v", err)
	}
	if strings.Contains(out, typeChangeOld) || !strings.Contains(out, "+"+diffControl) {
		t.Errorf("with the exclude, output is wrong:\n%s", out)
	}
}

// TestGitDiffBatches forces one pathspec group per second-pass call and expects
// the same output as a single call, each file once, with denied files still out.
func TestGitDiffBatches(t *testing.T) {
	names := []string{"a1.txt", "a2.txt", "a3.txt", "a4.txt", "a5.txt", "a6.txt", ".env", "sub/.env"}
	ws := diffRepo(t, names, false)
	whole := diffTool(t, ws, map[string]any{})
	if !whole.OK {
		t.Fatalf("git_diff: %v", whole.Error)
	}

	old := diffArgBudget
	diffArgBudget = 30 // a group of a six-byte name takes 17, so each call holds one
	t.Cleanup(func() { diffArgBudget = old })
	groups := groupDiffNames([]string{"a1.txt", "a2.txt", "a3.txt", "a4.txt", "a5.txt", "a6.txt"}, nil)
	if n := len(batchGroups(groups, diffArgBudget)); n != 6 {
		t.Fatalf("control: %d batches, want 6", n)
	}

	res := diffTool(t, ws, map[string]any{})
	if !res.OK {
		t.Fatalf("git_diff in batches: %v", res.Error)
	}
	assertNoSecret(t, res)
	if res.Content != whole.Content || res.DisplaySummary != whole.DisplaySummary {
		t.Errorf("batched output differs from one call:\n%s\nwant\n%s", res.Content, whole.Content)
	}
	for _, n := range names[:6] {
		if c := strings.Count(res.Content, "+++ b/"+n); c != 1 {
			t.Errorf("%s appears %d times, want 1", n, c)
		}
	}
}

// TestBatchGroups pins the split: groups stay whole, order is kept, and a group
// larger than the budget is a batch of its own.
func TestBatchGroups(t *testing.T) {
	g := func(root string, excludes ...string) diffGroup { return diffGroup{root: root, excludes: excludes} }
	groups := []diffGroup{g("a"), g("b"), g("c", "c/.env"), g("d")}
	one := g("a").size()
	got := batchGroups(groups, 2*one)
	var shape [][]string
	for _, b := range got {
		var roots []string
		for _, grp := range b {
			roots = append(roots, grp.root)
		}
		shape = append(shape, roots)
	}
	want := [][]string{{"a", "b"}, {"c"}, {"d"}}
	if fmt.Sprint(shape) != fmt.Sprint(want) {
		t.Errorf("batches = %v, want %v", shape, want)
	}
	if got := batchGroups(nil, 10); len(got) != 0 {
		t.Errorf("no groups gave %d batches", len(got))
	}
}

// submoduleRepo builds a repository whose submodule lib tracks an allowed file
// and a denied .env. The submodule's .env changes in a commit made inside lib,
// so the superproject's diff shows the submodule pointer moved, and a diff that
// prints the submodule's contents inline would show the new .env line
// (diffSecret).
func submoduleRepo(t *testing.T) *workspace.Workspace {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	src := t.TempDir()
	gitIn(t, src, "init", "-q")
	gitIn(t, src, "config", "user.email", "t@e.com")
	gitIn(t, src, "config", "user.name", "T")
	putFile(t, src, "ok.txt", "base\n")
	putFile(t, src, ".env", "base\n")
	gitIn(t, src, "add", "-A")
	gitIn(t, src, "commit", "-qm", "init")

	ws := plainRepo(t)
	putFile(t, ws.Root, "a.txt", "base\n")
	gitIn(t, ws.Root, "add", "-A")
	gitIn(t, ws.Root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", src, "lib")
	gitIn(t, ws.Root, "commit", "-qm", "add lib")

	lib := filepath.Join(ws.Root, "lib")
	gitIn(t, lib, "config", "user.email", "t@e.com")
	gitIn(t, lib, "config", "user.name", "T")
	putFile(t, lib, ".env", "base\n"+diffSecret+"\n")
	putFile(t, lib, "ok.txt", "base\n"+diffControl+"\n")
	gitIn(t, lib, "add", "-A")
	gitIn(t, lib, "commit", "-qm", "change")
	putFile(t, ws.Root, "a.txt", "base\n"+diffControl+"\n")
	return ws
}

// TestGitDiffSubmoduleStaysShort sets diff.submodule=diff, by repository config
// and by GIT_CONFIG_*, which makes git print the submodule's changed files
// inline. The tool must still show only the pointer change. A control run of
// the operator's diff arguments under the same setting shows the secret, so the
// setup is known to reach the leak.
func TestGitDiffSubmoduleStaysShort(t *testing.T) {
	check := func(t *testing.T, ws *workspace.Workspace) {
		t.Helper()
		raw, err := RunGit(context.Background(), ws.Root, DiffArgs(false, "")...)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(raw, diffSecret) {
			t.Fatalf("control: the setting did not make git print the submodule's .env:\n%s", raw)
		}
		res := diffTool(t, ws, map[string]any{})
		if !res.OK {
			t.Fatalf("git_diff: %v", res.Error)
		}
		assertNoSecret(t, res)
		if !strings.Contains(res.Content, "+++ b/a.txt") || !strings.Contains(res.Content, "Subproject commit") {
			t.Errorf("control a.txt and the submodule pointer are not both shown:\n%s", res.Content)
		}
	}

	t.Run("repository config", func(t *testing.T) {
		ws := submoduleRepo(t)
		gitIn(t, ws.Root, "config", "diff.submodule", "diff")
		check(t, ws)
	})
	t.Run("GIT_CONFIG_COUNT", func(t *testing.T) {
		ws := submoduleRepo(t)
		t.Setenv("GIT_CONFIG_COUNT", "1")
		t.Setenv("GIT_CONFIG_KEY_0", "diff.submodule")
		t.Setenv("GIT_CONFIG_VALUE_0", "diff")
		check(t, ws)
	})
	t.Run("staged, repository config", func(t *testing.T) {
		ws := submoduleRepo(t)
		gitIn(t, ws.Root, "config", "diff.submodule", "diff")
		gitIn(t, ws.Root, "add", "-A")
		raw, err := RunGit(context.Background(), ws.Root, DiffArgs(true, "")...)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(raw, diffSecret) {
			t.Fatalf("control: the setting did not make git print the submodule's .env:\n%s", raw)
		}
		res := diffTool(t, ws, map[string]any{"staged": true})
		if !res.OK {
			t.Fatalf("git_diff: %v", res.Error)
		}
		assertNoSecret(t, res)
		if !strings.Contains(res.Content, "Subproject commit") {
			t.Errorf("control: the submodule pointer is not shown:\n%s", res.Content)
		}
	})
}
