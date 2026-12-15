package tool

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
