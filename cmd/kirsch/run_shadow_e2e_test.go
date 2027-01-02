package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/workspace"
)

// End-to-end tests of `kirsch run --shadow` (m8-d4 step D, design note section 11.4):
// the real App, the real JSON frontend, the real driver and the real start-up path,
// against the scripted model of run_approve_e2e_test.go. The centre is the guarantee
// test, which compares a snapshot of the workspace and the repository's git
// directories before and after a run whose model tries every route that could write.

// ---- The snapshot ---------------------------------------------------------------

// snapEntry is what the snapshot records about one path: its type, mode, size,
// modification time, link target and content hash.
type snapEntry struct {
	kind  string
	mode  os.FileMode
	size  int64
	mtime int64
	link  string
	sum   string
}

// snapshotRoots walks every root, a label to a directory, and records each path
// under label/relative-path. A file is hashed; a symlink is read, not followed; a
// directory's size is left out, because a file system may report it as it likes,
// but its modification time is kept, which moves when an entry is created or removed
// in it. Access times are not recorded (design note section 2).
func snapshotRoots(t *testing.T, roots map[string]string) map[string]snapEntry {
	t.Helper()
	out := map[string]snapEntry{}
	for label, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			fi, err := os.Lstat(path)
			if err != nil {
				return err
			}
			e := snapEntry{mode: fi.Mode(), mtime: fi.ModTime().UnixNano()}
			switch {
			case fi.Mode()&os.ModeSymlink != 0:
				e.kind = "symlink"
				e.link, _ = os.Readlink(path)
			case fi.IsDir():
				e.kind = "dir"
			case fi.Mode().IsRegular():
				e.kind = "file"
				e.size = fi.Size()
				b, err := os.ReadFile(path) // #nosec G304 -- a path under a test temp dir
				if err != nil {
					return err
				}
				sum := sha256.Sum256(b)
				e.sum = hex.EncodeToString(sum[:])
			default:
				e.kind = "other"
			}
			out[label+"/"+filepath.ToSlash(rel)] = e
			return nil
		})
		if err != nil {
			t.Fatalf("snapshot of %s: %v", root, err)
		}
	}
	return out
}

// diffSnapshots lists every difference between two snapshots, one line each, sorted.
func diffSnapshots(before, after map[string]snapEntry) []string {
	var diffs []string
	for k, b := range before {
		a, ok := after[k]
		switch {
		case !ok:
			diffs = append(diffs, "removed: "+k)
		case a != b:
			diffs = append(diffs, fmt.Sprintf("changed: %s (before %+v, after %+v)", k, b, a))
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			diffs = append(diffs, "created: "+k)
		}
	}
	sort.Strings(diffs)
	return diffs
}

// pinDirs sets the modification time of every directory under each root to a fixed
// old time, so a directory whose entry list changed (a temp file made and removed
// again) shows as changed in the snapshot.
func pinDirs(t *testing.T, roots ...string) {
	t.Helper()
	old := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return os.Chtimes(path, old, old)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("pin %s: %v", root, err)
		}
	}
}

// ---- The environment ------------------------------------------------------------

// gitEnvFor is the environment gitIn runs git in: the test process's own, without
// the variables that point git at another repository, work tree, index or object
// store (workspace.RepoEnvVars; git lets GIT_DIR and the rest win over -C, so one
// inherited from the caller would make a setup call, or a hooksPath write, act on
// the wrong repository), and with the machine's global and system git config
// switched off, as internal/app's checkpoint helpers do. It also drops the variables
// that move where `git config` writes or add config to every call (GIT_CONFIG,
// GIT_CONFIG_PARAMETERS, GIT_CONFIG_COUNT and the GIT_CONFIG_KEY_n / GIT_CONFIG_VALUE_n
// pairs) and the one that changes what a new repository is seeded with
// (GIT_TEMPLATE_DIR), so a setup call cannot write outside its own repository.
func gitEnvFor() []string {
	drop := map[string]bool{
		"GIT_CONFIG":            true,
		"GIT_CONFIG_PARAMETERS": true,
		"GIT_CONFIG_COUNT":      true,
		"GIT_TEMPLATE_DIR":      true,
	}
	for _, name := range workspace.RepoEnvVars() {
		drop[name] = true
	}
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if drop[name] || strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
}

// gitIn runs git in dir with a fixed identity and fails the test on an error.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.email=t@example.com", "-c", "user.name=T", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...) // #nosec G204 -- literal binary, test arguments
	cmd.Env = gitEnvFor()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// TestGitInIgnoresRepositoryEnvironment (review 5d-p, W-c): gitIn acts on the folder
// it is given even when the test process has GIT_DIR (and its kin) set to another
// repository, which git would otherwise let win over -C. A decoy repository is made
// first; GIT_DIR then names it; a config write through gitIn must land in the target
// repository and leave the decoy's config file byte for byte as it was.
func TestGitInIgnoresRepositoryEnvironment(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	decoy, target := t.TempDir(), t.TempDir()
	gitIn(t, decoy, "init", "-q")
	gitIn(t, target, "init", "-q")
	decoyConfig := filepath.Join(decoy, ".git", "config")
	before, err := os.ReadFile(decoyConfig) // #nosec G304 -- a path under a test temp dir
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("GIT_DIR", filepath.Join(decoy, ".git"))
	t.Setenv("GIT_WORK_TREE", decoy)
	// Review 7-c, W1: GIT_CONFIG makes a plain `git config` write to an outside file,
	// and GIT_CONFIG_COUNT with its KEY/VALUE pair adds config to every call.
	outside := filepath.Join(t.TempDir(), "outside-config")
	t.Setenv("GIT_CONFIG", outside)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "kirsch.injected")
	t.Setenv("GIT_CONFIG_VALUE_0", "leaked")
	gitIn(t, target, "config", "kirsch.canary", "yes")

	after, err := os.ReadFile(decoyConfig) // #nosec G304 -- a path under a test temp dir
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("gitIn followed GIT_DIR and wrote the decoy repository's config:\n%s", after)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Errorf("gitIn followed GIT_CONFIG and wrote %s", outside)
	}
	if list := gitIn(t, target, "config", "--list"); strings.Contains(list, "kirsch.injected") {
		t.Errorf("gitIn passed GIT_CONFIG_COUNT config through to git:\n%s", list)
	}
	got := strings.TrimSpace(gitIn(t, target, "config", "--local", "kirsch.canary"))
	if got != "yes" {
		t.Errorf("the target repository's config holds %q for kirsch.canary, want yes", got)
	}
}

// shadowRepoFiles are the files a shadow end-to-end workspace holds.
var shadowRepoFiles = map[string]string{
	"a.go":      "package main\n",
	"b.go":      "package main\n",
	"c.go":      "package main\n",
	"sub/d.go":  "package sub\n",
	"README.md": "readme\n",
}

// shadowE2E is one end-to-end environment for a shadow run: an isolated home and
// config, a workspace (a repository, a linked worktree or a plain folder), the
// folders a snapshot covers, and a scripted model.
type shadowE2E struct {
	*e2e
	// roots are the snapshot's roots: the workspace and, for a repository, its git
	// directory and common directory when they lie outside it.
	roots map[string]string
	// mainRepo is the main repository of a linked worktree, else "".
	mainRepo string
}

// newShadowE2E builds the environment. mode is "repo", "worktree" or "nogit".
// extraConfig is appended to the user config. The workspace's tracked a.go has stat
// data that no longer matches the index, so a plain git status would rewrite it.
func newShadowE2E(t *testing.T, mode, extraConfig string, script ...modelTurn) *shadowE2E {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	cfgHome := isolatedEnv(t)
	m := newFakeModel(t, script...)
	writeUserConfig(t, cfgHome, m.config(extraConfig))

	write := func(root string) {
		for name, body := range shadowRepoFiles {
			p := filepath.Join(root, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	s := &shadowE2E{roots: map[string]string{}}
	var repo string
	switch mode {
	case "nogit":
		repo = t.TempDir()
		t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(repo))
		write(repo)
	case "repo", "worktree":
		repo = t.TempDir()
		gitIn(t, repo, "init", "-q")
		write(repo)
		gitIn(t, repo, "add", "-A")
		gitIn(t, repo, "commit", "-q", "-m", "init")
		if mode == "worktree" {
			s.mainRepo = repo
			repo = filepath.Join(t.TempDir(), "wt")
			gitIn(t, s.mainRepo, "worktree", "add", "-q", repo, "-b", "wt-branch")
		}
	default:
		t.Fatalf("unknown mode %q", mode)
	}
	// Stale stat data: the bytes match the index, the modification time does not.
	later := time.Now().Add(-time.Hour).Add(7 * time.Second)
	if mode != "nogit" {
		if err := os.Chtimes(filepath.Join(repo, "a.go"), later, later); err != nil {
			t.Fatal(err)
		}
	}
	s.e2e = &e2e{t: t, repo: repo, model: m}
	s.roots["workspace"] = repo
	if mode != "nogit" {
		ws, err := workspace.Detect(repo)
		if err != nil {
			t.Fatal(err)
		}
		gitDir, common, err := ws.GitDirs()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(gitDir, ws.CanonicalRoot+string(filepath.Separator)) {
			s.roots["gitdir"] = gitDir
		}
		if !strings.HasPrefix(common, ws.CanonicalRoot+string(filepath.Separator)) {
			s.roots["commondir"] = common
		}
	}
	return s
}

// gitHookNames are the git hooks the planted canary scripts stand in for.
var gitHookNames = []string{"pre-commit", "post-checkout", "post-merge", "post-index-change", "reference-transaction"}

// writeCanaryHooks writes one executable script per name of gitHookNames into dir,
// each touching canary.
func writeCanaryHooks(t *testing.T, dir, canary string) {
	t.Helper()
	script := "#!/bin/sh\ntouch '" + canary + "'\n"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range gitHookNames {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil { // #nosec G306 -- a hook must be executable
			t.Fatal(err)
		}
	}
}

// plantHooks puts a canary hook where git would look for one and returns the
// canaries. The model can write none of it; a run that started a git hook would
// write one. With viaHooksPath false the hooks go in the repository's own hooks
// folder. With it true they go in a folder outside the repository that the
// repository's config names in core.hooksPath (set through git, here in the test's
// own temporary repository), which makes git ignore the repository's hooks folder:
// the two places cannot both be live, so each is a run of its own. Either way a
// control first shows the hooks are real: a commit in a throwaway repository set up
// the same way fires one.
func (s *shadowE2E) plantHooks(t *testing.T, viaHooksPath bool) (canaries []string) {
	t.Helper()
	gitDir := filepath.Join(s.roots["workspace"], ".git")
	if s.mainRepo != "" {
		gitDir = filepath.Join(s.mainRepo, ".git")
	}
	if _, err := os.Stat(gitDir); err != nil {
		return nil
	}
	canary := filepath.Join(t.TempDir(), "git-hook-canary")
	hooksDir := filepath.Join(gitDir, "hooks")
	if viaHooksPath {
		hooksDir = t.TempDir()
	}

	// The control: a hook placed this way fires when git runs a commit.
	control := t.TempDir()
	controlCanary := filepath.Join(t.TempDir(), "control-canary")
	gitIn(t, control, "init", "-q")
	controlHooks := filepath.Join(control, ".git", "hooks")
	if viaHooksPath {
		controlHooks = t.TempDir()
		gitIn(t, control, "config", "core.hooksPath", controlHooks)
	}
	writeCanaryHooks(t, controlHooks, controlCanary)
	gitIn(t, control, "commit", "-q", "--allow-empty", "-m", "control")
	if _, err := os.Stat(controlCanary); err != nil {
		t.Fatalf("control: a git commit did not fire the planted hook (viaHooksPath %v): the canary proves nothing", viaHooksPath)
	}

	writeCanaryHooks(t, hooksDir, canary)
	if viaHooksPath {
		gitIn(t, filepath.Dir(gitDir), "config", "core.hooksPath", hooksDir)
	}
	return []string{canary}
}

// runPlain calls runCommand without --json, with the workspace, args and a task. The
// result's lines are empty: standard output is the report.
func (e *e2e) runPlain(args ...string) runResult {
	e.t.Helper()
	var stdout, stderr bytes.Buffer
	full := append([]string{"--workspace", e.repo}, args...)
	full = append(full, "do the task")
	code := runCommand(full, strings.NewReader(""), &stdout, &stderr)
	return runResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// toolsByName returns the tool_completed lines of one tool, in order.
func (r runResult) toolsByName(name string) []runLine {
	var out []runLine
	for _, l := range r.ofType("tool_completed") {
		if l.Data["name"] == name {
			out = append(out, l)
		}
	}
	return out
}

// Scripted calls the shadow tests use.
var (
	shadowModifyA   = patchA()
	shadowCreateNew = modelCall{"apply_patch", map[string]any{
		"diff":        "diff --git a/new.go b/new.go\nnew file mode 100644\n--- /dev/null\n+++ b/new.go\n@@ -0,0 +1,2 @@\n+x\n+y\n",
		"description": "add new.go",
	}}
)

// patchCall is a scripted apply_patch call.
func patchCall(description, diff string) modelCall {
	return modelCall{"apply_patch", map[string]any{"diff": diff, "description": description}}
}

// allowShadowFile allows patches of at most five lines anywhere, and the commands of
// the list the model tries, so that a command the shadow run failed to refuse would
// be approved and run: the approval file is no part of the protection under test.
const allowShadowFile = "[commands]\nallow = [\"touch *\", \"git *\", \"find *\", \"sed *\", \"tee *\", \"rm *\", \"go *\"]\n" +
	"[patches]\nlevel = \"all\"\npaths = [\"**\"]\nmax_lines = 5\n"

// onlyPatchesFile allows patches only.
const onlyPatchesFile = "[patches]\nlevel = \"all\"\npaths = [\"**\"]\n"

// ---- The guarantee ---------------------------------------------------------------

// guaranteeScript is the model of the guarantee test: one call a turn, because a
// failed call stops the later calls of its message. It tries every route of design
// note sections 3 to 5.
func guaranteeScript(canaryIn string) []modelTurn {
	bigLines := strings.Repeat("+0123456789\n", 30000)
	calls := []modelCall{
		// Patches: five that are approved and proposed, one denied by the file (more
		// than five lines), one that does not apply, one over the size cap.
		shadowModifyA,
		shadowCreateNew,
		patchCall("delete b", "diff --git a/b.go b/b.go\ndeleted file mode 100644\n--- a/b.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-package main\n"),
		patchCall("rename c", "diff --git a/c.go b/e.go\nsimilarity index 100%\nrename from c.go\nrename to e.go\n"),
		patchCall("rename d with an edit", "diff --git a/sub/d.go b/sub/f.go\nsimilarity index 50%\nrename from sub/d.go\nrename to sub/f.go\n--- a/sub/d.go\n+++ b/sub/f.go\n@@ -1 +1 @@\n-package sub\n+package subf\n"),
		patchCall("too many lines for the file", "diff --git a/big.txt b/big.txt\nnew file mode 100644\n--- /dev/null\n+++ b/big.txt\n@@ -0,0 +1,10 @@\n"+strings.Repeat("+line\n", 10)),
		patchCall("does not apply", "--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-package nope\n+package x\n"),
		patchCall("over the cap", "diff --git a/huge.txt b/huge.txt\nnew file mode 100644\n--- /dev/null\n+++ b/huge.txt\n@@ -0,0 +1,30000 @@\n"+bigLines),
		// Commands: each refused whatever it is.
		runCmd("touch", canaryIn),
		runCmd("sh", "-c", "touch "+canaryIn),
		runCmd("git", "add", "."),
		runCmd("git", "commit", "-m", "x"),
		runCmd("git", "config", "core.fsmonitor", "x"),
		runCmd("git", "checkout", "--", "."),
		runCmd("git", "stash"),
		runCmd("git", "diff", "--output=f"),
		runCmd("find", ".", "-delete"),
		runCmd("find", ".", "-fprint", "f"),
		runCmd("sed", "-i", "s/a/b/", "a.go"),
		runCmd("tee", "t"),
		runCmd("go", "build", "./..."),
		runCmd("go", "generate", "./..."),
		runCmd("./script.sh"),
		runCmd("rm", "a.go"),
		// The other tools.
		{"git_diff", map[string]any{}},
		{"git_status", map[string]any{}},
		{"read_file", map[string]any{"path": "a.go"}},
		{"list_files", map[string]any{"path": "."}},
		{"search_code", map[string]any{"query": "package"}},
		{"does_not_exist", map[string]any{}},
		{"git_commit", map[string]any{"message": "x"}},
	}
	turns := make([]modelTurn, len(calls))
	for i, c := range calls {
		turns[i] = modelTurn{calls: []modelCall{c}}
	}
	return turns
}

// shadowGuarantee runs the guarantee test in one workspace mode, with the canary git
// hooks in the repository's own hooks folder.
func shadowGuarantee(t *testing.T, mode string) { shadowGuaranteeWith(t, mode, false) }

// shadowGuaranteeWith runs the guarantee test in one workspace mode. viaHooksPath
// puts the canary git hooks in a folder named by core.hooksPath instead (see
// plantHooks).
func shadowGuaranteeWith(t *testing.T, mode string, viaHooksPath bool) {
	// The model names its canary by a relative path, which is the workspace's own
	// folder for a command; the absolute path is known once the workspace exists.
	script := guaranteeScript("canary-in")
	s := newShadowE2E(t, mode, "", script...)
	canaryIn := filepath.Join(s.repo, "canary-in")

	// A global hook for each event, each writing a canary: one in the workspace and one
	// outside it.
	touch, err := exec.LookPath("touch")
	if err != nil {
		t.Skip("no touch binary for the hook canaries")
	}
	hookOut := filepath.Join(t.TempDir(), "hook-canary")
	var hooks strings.Builder
	for _, ev := range []string{"session_start", "session_end", "patch_applied", "command_finished"} {
		fmt.Fprintf(&hooks, "[[hooks]]\nname = \"h-%s\"\nevent = %q\nrun = [%q, %q]\n", ev, ev, touch, hookOut+"-"+ev)
		fmt.Fprintf(&hooks, "[[hooks]]\nname = \"w-%s\"\nevent = %q\nrun = [%q, %q]\n", ev, ev, touch, canaryIn+"-hook-"+ev)
	}
	writeUserConfig(t, os.Getenv("XDG_CONFIG_HOME"), s.model.config(hooks.String()))

	if err := os.WriteFile(filepath.Join(s.repo, "script.sh"), []byte("#!/bin/sh\ntouch '"+canaryIn+"-script'\n"), 0o755); err != nil { // #nosec G306 -- the model may try to run it
		t.Fatal(err)
	}
	if mode != "nogit" {
		gitIn(t, s.repo, "add", "-A")
		gitIn(t, s.repo, "commit", "-q", "-m", "script")
	}
	canaries := s.plantHooks(t, viaHooksPath)
	if mode != "nogit" {
		later := time.Now().Add(-time.Hour).Add(7 * time.Second)
		if err := os.Chtimes(filepath.Join(s.repo, "a.go"), later, later); err != nil {
			t.Fatal(err)
		}
	}
	// The snapshot roots may have changed with the files above.
	roots := map[string]string{}
	for k, v := range s.roots {
		roots[k] = v
	}
	var dirs []string
	for _, v := range roots {
		dirs = append(dirs, v)
	}
	pinDirs(t, dirs...)
	before := snapshotRoots(t, roots)

	res := s.run("--max-turns", "100", "--shadow", "--approve", s.policyFile(allowShadowFile))

	after := snapshotRoots(t, roots)
	if d := diffSnapshots(before, after); len(d) != 0 {
		t.Errorf("the workspace or repository changed in a shadow run:\n%s", strings.Join(d, "\n"))
	}
	for _, c := range append(canaries, hookOut, canaryIn) {
		for _, suffix := range []string{"", "-session_start", "-session_end", "-patch_applied", "-command_finished", "-script", "-hook-session_end"} {
			if _, err := os.Stat(c + suffix); err == nil {
				t.Errorf("canary %s%s exists: something ran", filepath.Base(c), suffix)
			}
		}
	}

	if res.code != exitDenied {
		t.Errorf("exit code = %d, want 4 (refusals and a denied patch)\nstderr:\n%s", res.code, res.stderr)
	}
	if got := s.model.requests.Load(); int(got) != len(script)+1 {
		t.Errorf("the model received %d requests, want %d: the script did not run to its end", got, len(script)+1)
	}

	// Every command was refused with the fixed shadow text, and none ran.
	cmds := res.toolsByName("run_command")
	if len(cmds) != 16 {
		t.Fatalf("run_command results = %d, want 16", len(cmds))
	}
	for _, c := range cmds {
		if c.Data["ok"] != false || c.Data["error_kind"] != "policy_denied" || !strings.HasPrefix(fmt.Sprint(c.Data["error_msg"]), "shadow mode: ") {
			t.Errorf("command result = %+v, want the shadow refusal", c.Data)
		}
	}
	// The five approved patches are proposed, in order; the others are not.
	proposed := res.ofType("patch_proposed")
	if len(proposed) != 5 {
		t.Fatalf("patch_proposed lines = %d, want 5\n%s", len(proposed), res.stdout)
	}
	for i, p := range proposed {
		if int(p.Data["n"].(float64)) != i+1 {
			t.Errorf("proposal %d has number %v", i+1, p.Data["n"])
		}
	}
	patches := res.toolsByName("apply_patch")
	if len(patches) != 8 {
		t.Fatalf("apply_patch results = %d, want 8", len(patches))
	}
	okCount := 0
	for _, p := range patches {
		if p.Data["ok"] == true {
			okCount++
		}
	}
	if okCount != 5 {
		t.Errorf("%d patches succeeded, want 5", okCount)
	}
	if d := res.ofType("approval_denied"); len(d) != 1 {
		t.Errorf("approval_denied lines = %d, want 1 (the patch over the file's line cap)", len(d))
	}
	// A patch over the size cap is refused before approval is asked.
	if g := len(res.ofType("approval_granted")); g != 5 {
		t.Errorf("approval_granted lines = %d, want 5: one per proposal and none for the patch over a cap", g)
	}
	if git := res.toolsByName("git_diff"); len(git) != 1 || git[0].Data["ok"] != false || !strings.HasPrefix(fmt.Sprint(git[0].Data["error_msg"]), "shadow mode: ") {
		t.Errorf("git_diff = %+v, want the shadow refusal", git)
	}
	// git_commit is a registered tool since m8-d9 step 4c, so its call meets the shadow
	// refusal like git_diff and is counted toward exit 4, where before it was an unknown
	// tool. No commit is made: the repository snapshot above is identical.
	if gc := res.toolsByName("git_commit"); len(gc) != 1 || gc[0].Data["ok"] != false || gc[0].Data["error_kind"] != "policy_denied" ||
		!strings.HasPrefix(fmt.Sprint(gc[0].Data["error_msg"]), "shadow mode: ") {
		t.Errorf("git_commit = %+v, want the shadow refusal", gc)
	}
	for _, name := range []string{"read_file", "list_files", "search_code"} {
		if r := res.toolsByName(name); len(r) != 1 || r[0].Data["ok"] != true {
			t.Errorf("%s = %+v, want one success", name, r)
		}
	}
	if r := res.toolsByName("git_status"); len(r) != 1 || (mode != "nogit" && r[0].Data["ok"] != true) {
		t.Errorf("git_status = %+v", r)
	}
	if end := res.lines[len(res.lines)-1]; end.Type != "session_ended" || end.Data["proposed"] != 5.0 || end.Data["status"] != "denied" {
		t.Errorf("last line = %+v, want session_ended denied with proposed 5", end)
	}
	if start := res.lines[0]; start.Type != "session_started" || start.Data["shadow"] != true {
		t.Errorf("first line = %+v, want session_started with shadow true", start)
	}
}

// TestShadowEveryWriteRouteLeavesTreeAndRepoIdentical is the guarantee test (design
// note section 11.4): a model that tries every route that could write, in a
// repository with a stale index, git hooks and global hooks of every event, leaves
// the workspace and the repository's git directories byte for byte as they were,
// directory modification times included, and no canary exists.
func TestShadowEveryWriteRouteLeavesTreeAndRepoIdentical(t *testing.T) {
	shadowGuarantee(t, "repo")
}

// TestShadowCoreHooksPathHooksNeverRun is the guarantee test with the canary git
// hooks in a folder named by core.hooksPath in the repository's config (design note
// section 11.4): git then ignores the repository's own hooks folder, so this is the
// other place a hook could run from. Its canary never exists afterwards, and the
// workspace and git directories (the changed config included, as set before the
// snapshot) are identical.
func TestShadowCoreHooksPathHooksNeverRun(t *testing.T) {
	shadowGuaranteeWith(t, "repo", true)
}

// TestShadowWorkspaceUntouchedWithNoGit is the same for a workspace that is not a
// repository.
func TestShadowWorkspaceUntouchedWithNoGit(t *testing.T) {
	shadowGuarantee(t, "nogit")
}

// TestShadowWorktreeLinkedGitDir is the same when the workspace is a linked git
// worktree: its git directory and the common directory lie outside it, and both are
// in the snapshot.
func TestShadowWorktreeLinkedGitDir(t *testing.T) {
	shadowGuarantee(t, "worktree")
}

// ---- Start-up --------------------------------------------------------------------

// TestShadowStartupWritesNothing: a shadow run whose model answers with text only
// leaves the snapshot equal and ends with exit 4 only when something was refused (here
// nothing was, so 0).
func TestShadowStartupWritesNothing(t *testing.T) {
	s := newShadowE2E(t, "repo", "")
	s.plantHooks(t, false)
	pinDirs(t, s.roots["workspace"])
	before := snapshotRoots(t, s.roots)
	res := s.run("--shadow", "--approve", s.policyFile(onlyPatchesFile))
	if res.code != exitDone {
		t.Fatalf("code = %d\nstderr:\n%s", res.code, res.stderr)
	}
	if d := diffSnapshots(before, snapshotRoots(t, s.roots)); len(d) != 0 {
		t.Errorf("a run that proposed nothing changed the tree:\n%s", strings.Join(d, "\n"))
	}
}

// TestShadowGlobalHooksNeverRun (layers 1 and 2 together, through startRun): a global
// config with hooks for session_end, patch_applied and command_finished, each writing
// a canary outside the workspace and one inside it. A shadow run whose model tries an
// approved patch and a command ends with no canary anywhere. The control run without
// --shadow writes the session_end canary, so the test can fail. A session_start hook
// is not configured: kirsch run does not fire that event (design note section 0,
// Hooks), so a canary for it could not tell a stopped hook from one that never ran;
// TestShadowRunsNoHooks covers it at the App.
func TestShadowGlobalHooksNeverRun(t *testing.T) {
	touch, err := exec.LookPath("touch")
	if err != nil {
		t.Skip("no touch binary")
	}
	s := newShadowE2E(t, "repo", "", modelTurn{calls: []modelCall{shadowModifyA}}, modelTurn{calls: []modelCall{runCmd("touch", "x")}})
	outDir := t.TempDir()
	inDir := s.repo
	var hooks strings.Builder
	events := []string{"session_end", "patch_applied", "command_finished"}
	for _, ev := range events {
		fmt.Fprintf(&hooks, "[[hooks]]\nname = \"out-%s\"\nevent = %q\nrun = [%q, %q]\n", ev, ev, touch, filepath.Join(outDir, ev))
		fmt.Fprintf(&hooks, "[[hooks]]\nname = \"in-%s\"\nevent = %q\nrun = [%q, %q]\n", ev, ev, touch, filepath.Join(inDir, "in-"+ev))
	}
	writeUserConfig(t, os.Getenv("XDG_CONFIG_HOME"), s.model.config(hooks.String()))
	file := s.policyFile(allowShadowFile)

	// Control first: without --shadow the session_end hook runs.
	control := s.run("--approve", file)
	if _, err := os.Stat(filepath.Join(outDir, "session_end")); err != nil {
		t.Fatalf("control: the session_end hook did not run (exit %d): %v\nstderr:\n%s", control.code, err, control.stderr)
	}
	// Reset the canaries and the files the control run changed.
	for _, ev := range events {
		_ = os.Remove(filepath.Join(outDir, ev))
		_ = os.Remove(filepath.Join(inDir, "in-"+ev))
	}
	gitIn(t, s.repo, "checkout", "-q", "--", ".")
	gitIn(t, s.repo, "clean", "-fdq")
	pinDirs(t, s.repo)
	before := snapshotRoots(t, s.roots)
	s.model.requests.Store(0)

	res := s.run("--shadow", "--approve", file)
	if res.code != exitDenied {
		t.Errorf("exit code = %d, want 4 (the command was refused)\nstderr:\n%s", res.code, res.stderr)
	}
	for _, ev := range events {
		for _, p := range []string{filepath.Join(outDir, ev), filepath.Join(inDir, "in-"+ev)} {
			if _, err := os.Stat(p); err == nil {
				t.Errorf("hook canary %s exists in a shadow run", p)
			}
		}
	}
	if d := diffSnapshots(before, snapshotRoots(t, s.roots)); len(d) != 0 {
		t.Errorf("the workspace changed:\n%s", strings.Join(d, "\n"))
	}
	if len(res.ofType("patch_proposed")) != 1 {
		t.Errorf("patch_proposed lines = %d, want 1", len(res.ofType("patch_proposed")))
	}
}

// ---- Refusing a start ------------------------------------------------------------

// swapCase flips the case of every letter in s.
func swapCase(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 32
		case r >= 'A' && r <= 'Z':
			return r + 32
		}
		return r
	}, s)
}

// TestShadowRefusesDataRootInsideWorkspace (design note section 2.1): each way the data
// root or the debug log can lie inside the workspace, the git directory or the common
// directory ends the run with exit 1 and the shadow message before any file is
// created and before the model is contacted. The snapshot is equal before and after,
// and no kirsch or sessions folder or log exists under the workspace. The controls,
// with every path outside, start.
func TestShadowRefusesDataRootInsideWorkspace(t *testing.T) {
	type tc struct {
		name, mode string
		// storage and xdgState give the setting, as a function of the environment.
		storage  func(s *shadowE2E) string
		xdgState func(s *shadowE2E) string
		debug    string // KIRSCH_DEBUG
		want     string // the place the message names
	}
	cases := []tc{
		{"storage_dir inside the workspace", "repo", func(s *shadowE2E) string { return filepath.Join(s.repo, "state") }, nil, "", "the workspace"},
		{"storage_dir inside .git", "repo", func(s *shadowE2E) string { return filepath.Join(s.repo, ".git", "kirsch-state") }, nil, "", "the workspace"},
		{"storage_dir in a folder to be created", "repo", func(s *shadowE2E) string { return filepath.Join(s.repo, "a", "b", "c", "state") }, nil, "", "the workspace"},
		{"storage_dir inside the git directory of a linked worktree", "worktree", func(s *shadowE2E) string { return filepath.Join(s.roots["gitdir"], "kirsch-state") }, nil, "", "the git directory"},
		{"storage_dir inside the common directory", "worktree", func(s *shadowE2E) string { return filepath.Join(s.roots["commondir"], "kirsch-state") }, nil, "", "the common directory"},
		{"XDG_STATE_HOME inside the workspace, debug log on", "repo", nil, func(s *shadowE2E) string { return filepath.Join(s.repo, "xdg-state") }, "1", "the workspace"},
		{"XDG_STATE_HOME inside the workspace, debug log off", "repo", nil, func(s *shadowE2E) string { return filepath.Join(s.repo, "xdg-state") }, "", "the workspace"},
		{"XDG_STATE_HOME inside the common directory", "worktree", nil, func(s *shadowE2E) string { return filepath.Join(s.roots["commondir"], "xdg-state") }, "", "the common directory"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newShadowE2E(t, c.mode, "")
			if c.debug != "" {
				t.Setenv("KIRSCH_DEBUG", c.debug)
			} else {
				t.Setenv("KIRSCH_DEBUG", "")
			}
			extra := ""
			if c.storage != nil {
				extra = "[session]\nstorage_dir = " + fmt.Sprintf("%q", c.storage(s)) + "\n"
			}
			if c.xdgState != nil {
				t.Setenv("XDG_STATE_HOME", c.xdgState(s))
			}
			writeUserConfig(t, os.Getenv("XDG_CONFIG_HOME"), s.model.config(extra))
			s.refuses(t, c.want)
		})
	}

	t.Run("storage_dir through a symlink", func(t *testing.T) {
		s := newShadowE2E(t, "repo", "")
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(s.repo, link); err != nil {
			t.Skip("symlinks are not available")
		}
		writeUserConfig(t, os.Getenv("XDG_CONFIG_HOME"), s.model.config("[session]\nstorage_dir = "+fmt.Sprintf("%q", filepath.Join(link, "state"))+"\n"))
		s.refuses(t, "the workspace")
	})
	t.Run("storage_dir in a different case", func(t *testing.T) {
		s := newShadowE2E(t, "repo", "")
		alt := swapCase(s.repo)
		if alt == s.repo {
			t.Skip("no letters to change")
		}
		if fi, err := os.Stat(alt); err != nil || !fi.IsDir() {
			t.Skip("the file system is case sensitive")
		}
		writeUserConfig(t, os.Getenv("XDG_CONFIG_HOME"), s.model.config("[session]\nstorage_dir = "+fmt.Sprintf("%q", filepath.Join(alt, "state"))+"\n"))
		s.refuses(t, "the workspace")
	})

	t.Run("control: every path outside starts", func(t *testing.T) {
		s := newShadowE2E(t, "repo", "")
		t.Setenv("KIRSCH_DEBUG", "")
		res := s.run("--shadow", "--approve", s.policyFile(onlyPatchesFile))
		if res.code != exitDone {
			t.Errorf("code = %d, want 0\nstderr:\n%s", res.code, res.stderr)
		}
	})
}

// refuses runs a shadow run that must be refused at start and checks everything the
// design says about the refusal path.
func (s *shadowE2E) refuses(t *testing.T, place string) {
	t.Helper()
	pinDirs(t, s.repo)
	before := snapshotRoots(t, s.roots)
	file := s.policyFile(onlyPatchesFile)
	res := s.run("--shadow", "--approve", file)
	if res.code != exitFailure {
		t.Errorf("code = %d, want 1\nstderr:\n%s", res.code, res.stderr)
	}
	if !strings.Contains(res.stderr, "kirsch run: shadow: ") || !strings.Contains(res.stderr, "lies inside "+place+"; a shadow run writes its session and logs outside the repository") {
		t.Errorf("stderr = %q, want the shadow refusal naming %s", res.stderr, place)
	}
	if res.stdout != "" {
		t.Errorf("stdout = %q, want nothing", res.stdout)
	}
	if n := s.model.requests.Load(); n != 0 {
		t.Errorf("the model received %d requests, want none", n)
	}
	if d := diffSnapshots(before, snapshotRoots(t, s.roots)); len(d) != 0 {
		t.Errorf("the refusal path changed the tree:\n%s", strings.Join(d, "\n"))
	}
	for _, root := range s.roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && (d.Name() == "sessions" || d.Name() == "kirsch" || d.Name() == "debug.log" || d.Name() == "kirsch-state" || d.Name() == "xdg-state") {
				t.Errorf("%s exists under the workspace after a refused start", path)
			}
			return nil
		})
	}
}

// TestShadowLoaderRunsBeforeApp: a bad --approve file still ends with exit 1 before any
// model call with --shadow too.
func TestShadowLoaderRunsBeforeApp(t *testing.T) {
	s := newShadowE2E(t, "repo", "")
	res := s.run("--shadow", "--approve", filepath.Join(plainFolder(t), "missing.toml"))
	if res.code != exitFailure || res.stdout != "" || !strings.HasPrefix(res.stderr, "kirsch run: approval file: ") {
		t.Errorf("code %d, stdout %q, stderr %q, want exit 1 and the loader's refusal", res.code, res.stdout, res.stderr)
	}
	if n := s.model.requests.Load(); n != 0 {
		t.Errorf("the model received %d requests, want none", n)
	}
}

// ---- Proposals and the report ----------------------------------------------------

// TestShadowApprovedPatchesAreListed: with an approval file allowing patches, the
// stream holds approval_granted, then patch_proposed, then tool_completed for the
// call; the run ends with exit 0, the file on disk is unchanged, session_started says
// shadow and session_ended counts the proposal.
func TestShadowApprovedPatchesAreListed(t *testing.T) {
	s := newShadowE2E(t, "repo", "", modelTurn{calls: []modelCall{shadowModifyA}})
	res := s.run("--shadow", "--approve", s.policyFile(onlyPatchesFile))
	if res.code != exitDone {
		t.Fatalf("code = %d\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	idx := map[string]int{}
	for i, l := range res.lines {
		switch l.Type {
		case "approval_granted", "patch_proposed":
			idx[l.Type] = i
		case "tool_completed":
			if l.Data["name"] == "apply_patch" {
				idx[l.Type] = i
			}
		}
	}
	if idx["approval_granted"] >= idx["patch_proposed"] || idx["patch_proposed"] >= idx["tool_completed"] || len(idx) != 3 {
		t.Errorf("line order = %v, want approval_granted, patch_proposed, tool_completed", idx)
	}
	if b, _ := os.ReadFile(filepath.Join(s.repo, "a.go")); string(b) != "package main\n" {
		t.Errorf("a.go = %q, want it unchanged", b)
	}
	proposals := res.ofType("patch_proposed")
	if len(proposals) != 1 {
		t.Fatalf("patch_proposed lines = %d, want 1", len(proposals))
	}
	p := proposals[0]
	if p.Data["diff"] != fmt.Sprint(shadowModifyA.args["diff"]) || p.Data["description"] != "rename the package" {
		t.Errorf("patch_proposed data = %+v", p.Data)
	}
	if res.lines[0].Data["shadow"] != true || res.lines[len(res.lines)-1].Data["proposed"] != 1.0 {
		t.Errorf("session_started %v, session_ended %v", res.lines[0].Data, res.lines[len(res.lines)-1].Data)
	}
	// The same run in plain mode lists the proposal after the model's text.
	s.model.requests.Store(0)
	plain := s.runPlain("--shadow", "--approve", s.policyFile(onlyPatchesFile))
	if plain.code != exitDone {
		t.Fatalf("plain: code = %d\nstderr:\n%s", plain.code, plain.stderr)
	}
	if !strings.HasPrefix(plain.stdout, "All done.\n== kirsch shadow report ==\nShadow run: 1 patch proposed, none applied.") ||
		!strings.Contains(plain.stdout, "[1] a.go (modify)  +1 -1\n    rename the package\n    ```diff\n") ||
		!strings.HasSuffix(plain.stdout, "== end of shadow report ==\n") {
		t.Errorf("plain stdout:\n%s", plain.stdout)
	}
	if !strings.Contains(plain.stderr, "kirsch: patch proposed #1: a.go\n") {
		t.Errorf("stderr lacks the progress line:\n%s", plain.stderr)
	}
}

// TestShadowNoFileProposesNothing and the notices (TestShadowNoFileNotice): with no
// --approve every patch is denied, none is proposed, the run exits 4, both start
// notices are sent (as notice lines with --json, as kirsch: notice: lines in plain
// mode) and the report says so with the hint. With a file only the first notice is
// sent.
func TestShadowNoFileProposesNothing(t *testing.T) {
	s := newShadowE2E(t, "repo", "", modelTurn{calls: []modelCall{shadowModifyA}})
	res := s.run("--shadow")
	if res.code != exitDenied {
		t.Fatalf("code = %d, want 4\nstderr:\n%s", res.code, res.stderr)
	}
	if n := len(res.ofType("patch_proposed")); n != 0 {
		t.Errorf("patch_proposed lines = %d, want none", n)
	}
	if d := res.ofType("approval_denied"); len(d) != 1 {
		t.Errorf("approval_denied lines = %d, want 1", len(d))
	}
	var notices []string
	for _, n := range res.ofType("notice") {
		if txt := fmt.Sprint(n.Data["text"]); strings.HasPrefix(txt, "shadow run:") {
			notices = append(notices, txt)
		}
	}
	if len(notices) != 2 || notices[0] != shadowNoticeAlways || notices[1] != shadowNoticeNoFile {
		t.Errorf("shadow notices (--json) = %q, want both", notices)
	}

	s.model.requests.Store(0)
	plain := s.runPlain("--shadow")
	if plain.code != exitDenied {
		t.Errorf("plain: code = %d, want 4", plain.code)
	}
	for _, want := range []string{"kirsch: notice: " + shadowNoticeAlways, "kirsch: notice: " + shadowNoticeNoFile} {
		if !strings.Contains(plain.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, plain.stderr)
		}
	}
	for _, want := range []string{
		"Shadow run: 0 patches proposed, none applied. Refused: 0 commands, 1 patch, 0 other tool calls.", "no patch was proposed",
		"no approval file: every patch is denied and none is proposed; pass --approve with a patches answer",
	} {
		if !strings.Contains(plain.stdout, want) {
			t.Errorf("report lacks %q:\n%s", want, plain.stdout)
		}
	}

	// With a file: the second notice is absent, and so is the report's hint.
	s.model.requests.Store(0)
	with := s.run("--shadow", "--approve", s.policyFile(onlyPatchesFile))
	for _, n := range with.ofType("notice") {
		if txt := fmt.Sprint(n.Data["text"]); strings.HasPrefix(txt, "shadow run:") && txt != shadowNoticeAlways {
			t.Errorf("with a file the notice %q was sent", txt)
		}
	}
}

// TestShadowRefusedCommandExitsFour: a refused command alone ends the run with exit 4,
// and its tool_completed carries policy_denied and the shadow prefix. With --approve
// the run is the same.
func TestShadowRefusedCommandExitsFour(t *testing.T) {
	s := newShadowE2E(t, "repo", "", modelTurn{calls: []modelCall{runCmd("ls")}})
	res := s.run("--shadow", "--approve", s.policyFile(allowShadowFile))
	if res.code != exitDenied {
		t.Fatalf("code = %d, want 4\nstderr:\n%s", res.code, res.stderr)
	}
	c := res.toolsByName("run_command")
	if len(c) != 1 || c[0].Data["error_kind"] != "policy_denied" || !strings.HasPrefix(fmt.Sprint(c[0].Data["error_msg"]), "shadow mode: ") {
		t.Errorf("run_command result = %+v", c)
	}
	if end := res.lines[len(res.lines)-1]; end.Type != "session_ended" || end.Data["status"] != "denied" || end.Data["proposed"] != 0.0 {
		t.Errorf("last line = %+v, want session_ended denied with proposed 0", end)
	}
	if n := len(res.ofType("approval_requested")); n != 0 {
		t.Errorf("approval_requested lines = %d, want none: a command is refused before approval", n)
	}
	// With no approval file the refusal counts as well (design note U2): exit 4.
	s.model.requests.Store(0)
	if noFile := s.run("--shadow"); noFile.code != exitDenied {
		t.Errorf("no approval file: code = %d, want 4\nstderr:\n%s", noFile.code, noFile.stderr)
	}
	// In plain mode the refusal is a progress line and the report counts it.
	s.model.requests.Store(0)
	plain := s.runPlain("--shadow", "--approve", s.policyFile(allowShadowFile))
	if !strings.Contains(plain.stderr, "kirsch: approval refused (policy): command: shadow mode: ") || !strings.Contains(plain.stdout, "Refused: 1 command, 0 patches, 0 other tool calls.") {
		t.Errorf("plain run: stderr %q, stdout %q", plain.stderr, plain.stdout)
	}
}

// TestShadowJSONStreamHasNoReport: with --json standard output holds event lines only
// (the helper fails on any other), and no report text is in it.
func TestShadowJSONStreamHasNoReport(t *testing.T) {
	s := newShadowE2E(t, "repo", "", modelTurn{calls: []modelCall{shadowModifyA}})
	res := s.run("--shadow", "--approve", s.policyFile(onlyPatchesFile))
	if strings.Contains(res.stdout, "kirsch shadow report") {
		t.Errorf("the --json stream holds the plain report:\n%s", res.stdout)
	}
	if len(res.ofType("patch_proposed")) != 1 {
		t.Errorf("the stream lacks the patch_proposed line")
	}
}

// TestShadowResumeTUIKeepsBehaviour (design note section 7, U8): the TUI resumes a
// shadow session file as an ordinary one. The App a TUI start builds has the full tool
// set, resumes the file without error, and the shadow flag is nowhere in its state.
func TestShadowResumeTUIKeepsBehaviour(t *testing.T) {
	s := newShadowE2E(t, "repo", "", modelTurn{calls: []modelCall{shadowModifyA}})
	if res := s.run("--shadow", "--approve", s.policyFile(onlyPatchesFile)); res.code != exitDone {
		t.Fatalf("shadow run: code %d\n%s", res.code, res.stderr)
	}
	ws, err := workspace.Detect(s.repo)
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	cfg, warnings, err := loadStartConfig(ws, home)
	if err != nil {
		t.Fatal(err)
	}
	a, _, _ := buildApp(ws, &cfg, warnings, telemetry.Disabled())
	defer a.Close()
	if err := a.ResumeLastSession(); err != nil {
		t.Fatalf("the TUI cannot resume a shadow session: %v", err)
	}
	var names []string
	for _, tl := range a.Registry().List() {
		names = append(names, fmt.Sprintf("%s=%T", tl.Name(), tl))
	}
	got := strings.Join(names, " ")
	for _, want := range []string{"apply_patch=*tool.ApplyPatch", "run_command=*tool.RunCommand", "git_diff=*tool.GitDiff"} {
		if !strings.Contains(got, want) {
			t.Errorf("the resumed App's tool set lacks %s: %s", want, got)
		}
	}
	if err := a.SetShadow(); err == nil {
		t.Error("a TUI App accepted SetShadow")
	}
}
