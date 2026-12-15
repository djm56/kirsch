package tool

import (
	"context"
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
