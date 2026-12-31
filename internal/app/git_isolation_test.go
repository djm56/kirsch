package app

// Tests that newGitRepo keeps the machine's git configuration out of the App's git
// calls (step 9 of the m8-d9 mission, CI run 52982669689). GitHub's Ubuntu runners
// install git-lfs from its Debian package, whose postinst runs
// `git lfs install --skip-repo --system`, so /etc/gitconfig carries filter.lfs.clean,
// .smudge and .process, and git_commit's configuration check (design 3.4 step 5)
// refused every commit of a test built on newGitRepo. internal/tool and cmd/kirsch
// already point GIT_CONFIG_GLOBAL and the system file away from the machine; these
// tests pin that internal/app's shared repository helper does the same.

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/workspace"
)

// lfsGitConfig is the configuration `git lfs install` writes: the three filter keys
// git_commit refuses, and required.
const lfsGitConfig = "[filter \"lfs\"]\n" +
	"\tclean = git-lfs clean -- %f\n" +
	"\tsmudge = git-lfs smudge -- %f\n" +
	"\tprocess = git-lfs filter-process\n" +
	"\trequired = true\n"

// writeGitConfigFile writes content to a new file under t.TempDir() and returns its
// path.
func writeGitConfigFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// lfsCleanSeen reports whether git, run in dir under the environment git_commit
// gives its own calls (workspace.GitCallEnv), reads filter.lfs.clean from any
// scope. Exit 1 is "not set"; any other failure fails the test.
func lfsCleanSeen(t *testing.T, dir string) bool {
	t.Helper()
	cmd := exec.Command("git", "config", "--get", "filter.lfs.clean") // #nosec G204 -- a test, literal arguments
	cmd.Dir = dir
	cmd.Env = workspace.GitCallEnv(os.Environ())
	out, err := cmd.CombinedOutput()
	if err == nil {
		return strings.TrimSpace(string(out)) != ""
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false
	}
	t.Fatalf("git config --get filter.lfs.clean: %v\n%s", err, out)
	return false
}

// TestNewGitRepoIgnoresTheMachinesGitConfig: entry points newGitRepo (through
// newNudgeEnv) and toolExecutor.Invoke for apply_patch and git_commit. With the
// git-lfs filters planted in the global file, and separately in the system file,
// as a runner or a developer machine has them, an App built on newGitRepo commits
// an approved patch, and git under git_commit's own environment no longer sees the
// filter in the repository. Control: before newGitRepo, the same git call in a
// plain folder sees the planted key, so the test would fail if the helper read it.
func TestNewGitRepoIgnoresTheMachinesGitConfig(t *testing.T) {
	needGit(t)
	rows := []struct {
		name  string
		plant func(t *testing.T, lfs string)
	}{
		{"global", func(t *testing.T, lfs string) {
			t.Setenv("GIT_CONFIG_GLOBAL", lfs)
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
		}},
		{"system", func(t *testing.T, lfs string) {
			t.Setenv("GIT_CONFIG_GLOBAL", writeGitConfigFile(t, ""))
			t.Setenv("GIT_CONFIG_SYSTEM", lfs)
			t.Setenv("GIT_CONFIG_NOSYSTEM", "") // registers the restore of the original value
			if err := os.Unsetenv("GIT_CONFIG_NOSYSTEM"); err != nil {
				t.Fatalf("unset GIT_CONFIG_NOSYSTEM: %v", err)
			}
		}},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			r.plant(t, writeGitConfigFile(t, lfsGitConfig))
			if !lfsCleanSeen(t, t.TempDir()) {
				t.Fatal("control: git does not read the planted filter.lfs.clean, so the test shows nothing")
			}

			e := newNudgeEnv(t)
			if lfsCleanSeen(t, e.repo) {
				t.Error("git still reads the planted filter.lfs.clean in the repository newGitRepo made")
			}
			setCommitIdentity(t, e.repo)
			if res := applyPatchCall(t, e.App, modifyA); !res.OK {
				t.Fatalf("apply_patch failed: %s", res.Content)
			}
			res := invokeTool(context.Background(), e.App, "git_commit", map[string]any{"message": "change a"})
			if !res.OK {
				t.Fatalf("git_commit = kind %s, %q; want a commit", res.ErrorKind, res.Content)
			}
		})
	}
}
