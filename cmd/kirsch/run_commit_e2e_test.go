package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/djm56/kirsch/internal/jsonfe"
)

// End-to-end tests of git_commit in `kirsch run` (m8-d9 step 4e, design note
// section 8, tests 40 to 42): the real App, JSON frontend, driver, approval file
// and worktree code against the scripted model of run_approve_e2e_test.go. Nothing
// is stubbed but the model.

// The reasons of a commit answer as the approval file writes them
// (internal/policy/file.go, the commit reasons) and the headless default
// (internal/jsonfe). They are copied here so a change of wording fails these tests.
const (
	commitDeniedNoKey    = `not approved by the approval file: commit is not allowed (the file has no commit = "allow")`
	commitDeniedWorktree = `not approved by the approval file: commit = "allow" applies only to a run that created its own --worktree, on its own branch`
	commitAllowedByFile  = `allowed by commit = "allow"`
	headlessDenyReason   = "no approval policy (headless default)"
)

// commitAllowFile approves every patch and, through the top-level key, a commit.
// A TOML key after a table header belongs to that table, so the key comes first.
const commitAllowFile = "commit = \"allow\"\n" + onlyPatchesFile

// commitSubject is the message the scripted model proposes.
const commitSubject = "change the package"

// gitCommitCall is a scripted git_commit call with message.
func gitCommitCall(message string) modelCall {
	return modelCall{"git_commit", map[string]any{"message": message}}
}

// patchBGo is a scripted apply_patch call that edits b.go of the shadow workspace
// (patchB of run_hooks_e2e_test.go edits a.go a second time).
func patchBGo() modelCall {
	return patchCall("rename b's package", "--- a/b.go\n+++ b/b.go\n@@ -1 +1 @@\n-package main\n+package bee\n")
}

// patchThenCommit is the script of test 40: a patch to a.go in one turn, then
// git_commit in the next, then the closing text. One call a turn: a failed call
// stops the later calls of its message.
func patchThenCommit() []modelTurn {
	return []modelTurn{{calls: []modelCall{patchA()}}, {calls: []modelCall{gitCommitCall(commitSubject)}}}
}

// newCommitE2E is a committed repository (the shadow workspace files, a .gitignore
// for the worktree folder) with its own author, an isolated home and config and a
// scripted model. Git reads no global or system config, so a developer's own
// hooks, filters or signing setting can neither refuse a worktree nor a commit.
// extraConfig is appended to the user config.
func newCommitE2E(t *testing.T, extraConfig string, script ...modelTurn) *shadowE2E {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	s := newShadowE2E(t, "repo", extraConfig, script...)
	writeIn(t, s.repo, ".gitignore", "/.kirsch/worktrees/\n")
	gitIn(t, s.repo, "add", ".gitignore")
	gitIn(t, s.repo, "commit", "-q", "-m", "ignore worktrees")
	// The repository's own identity: the tool's git calls read the repository
	// config, not gitIn's -c flags. A linked worktree shares it.
	gitIn(t, s.repo, "config", "user.name", "Test")
	gitIn(t, s.repo, "config", "user.email", "test@example.com")
	gitIn(t, s.repo, "config", "commit.gpgsign", "false")
	return s
}

// headOf is the full id of HEAD in dir.
func headOf(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(gitIn(t, dir, "rev-parse", "HEAD"))
}

// commitAnswer is the approval_requested line of the run's one commit request and
// the line that answered it (approval_granted or approval_denied, matched by id).
// It fails the test unless there is exactly one commit request and exactly one
// answer to it.
func commitAnswer(t *testing.T, res runResult) (req, answer runLine) {
	t.Helper()
	var reqs []runLine
	for _, l := range res.ofType("approval_requested") {
		if l.Data["kind"] == "commit" {
			reqs = append(reqs, l)
		}
	}
	if len(reqs) != 1 {
		t.Fatalf("commit approval requests = %d, want 1\nstdout:\n%s\nstderr:\n%s", len(reqs), res.stdout, res.stderr)
	}
	var answers []runLine
	for _, l := range res.lines {
		if (l.Type == "approval_granted" || l.Type == "approval_denied") && l.Data["id"] == reqs[0].Data["id"] {
			answers = append(answers, l)
		}
	}
	if len(answers) != 1 {
		t.Fatalf("answers to the commit request = %d, want 1\n%s", len(answers), res.stdout)
	}
	return reqs[0], answers[0]
}

// assertCommitDenied checks a run whose commit was denied: exit 4, the commit's
// answer is approval_denied with source and reason, the git_commit call completed
// not ok, and the run ended with the status denied.
func assertCommitDenied(t *testing.T, res runResult, source, reason string) {
	t.Helper()
	if res.code != exitDenied {
		t.Errorf("code = %d, want 4\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	_, ans := commitAnswer(t, res)
	if ans.Type != "approval_denied" || ans.Data["source"] != source || ans.Data["reason"] != reason {
		t.Errorf("commit answer = %s %v, want approval_denied, source %q, reason %q", ans.Type, ans.Data, source, reason)
	}
	gc := res.toolsByName("git_commit")
	if len(gc) != 1 || gc[0].Data["ok"] != false {
		t.Errorf("git_commit tool_completed = %v, want one line with ok false", gc)
	}
	if end := res.lines[len(res.lines)-1]; end.Type != "session_ended" || end.Data["status"] != "denied" {
		t.Errorf("last line = %+v, want session_ended denied", end)
	}
}

// worktreeCreated is the created flag of session_started's worktree object, and
// whether the object is there.
func worktreeCreated(res runResult) (created, ok bool) {
	if len(res.lines) == 0 || res.lines[0].Type != "session_started" {
		return false, false
	}
	w, has := res.lines[0].Data["worktree"].(map[string]any)
	if !has {
		return false, false
	}
	c, isBool := w["created"].(bool)
	return c, isBool
}

// typeSet is the sorted list of distinct line types of a run.
func typeSet(res runResult) []string {
	var out []string
	for _, typ := range res.lineTypeList() {
		if !slices.Contains(out, typ) {
			out = append(out, typ)
		}
	}
	slices.Sort(out)
	return out
}

// readSessionLines parses the JSONL session file at path, one map a line.
func readSessionLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- a session file under the test's temp state dir
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for i, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("session line %d is not JSON: %v", i+1, err)
		}
		out = append(out, m)
	}
	return out
}

// TestRunCommitNeedsTheKey (test 40): entry point runCommand. A patch is approved,
// then the model calls git_commit. (a) With no approval file nothing is approved:
// the headless default (source decider) denies the patch, since a headless App
// auto-approves no patch whatever the config's level, so git_commit has nothing to
// offer and no commit approval is ever requested (the design's wording, a commit
// denied by the decider, cannot arise in this code; the test pins what does).
// (b) A file without the commit key denies the commit with the file's no-key reason
// (source policy-file). Both exit 4 and leave HEAD where it was. (c) With commit = "allow" and --worktree the commit is
// granted, lands as one commit on kirsch/t1 with both trailers, the run exits 0,
// the session file holds one commit line after the call's tool.completed, and the
// stream holds no line type the same run without the commit lacks. (c) is the
// control of (a) and (b): the same script commits once the key and the worktree
// are there.
func TestRunCommitNeedsTheKey(t *testing.T) {
	t.Run("a: no file, denied by the headless default", func(t *testing.T) {
		// A headless App auto-approves no patch, whatever the config's patch level
		// (patch_level.go), so with no file the patch itself is denied by the
		// headless default and the commit finds nothing to offer: it never reaches an
		// approval. The config's level "edits" is set to show that it does not change
		// this.
		s := newCommitE2E(t, "[policy]\npatch_approval = \"edits\"\n", patchThenCommit()...)
		head := headOf(t, s.repo)
		res := s.run()
		if res.code != exitDenied {
			t.Errorf("code = %d, want 4\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
		}
		denied := res.ofType("approval_denied")
		if len(denied) != 1 || denied[0].Data["source"] != "decider" || denied[0].Data["reason"] != headlessDenyReason {
			t.Errorf("approval_denied = %v, want one line, source decider, reason %q", denied, headlessDenyReason)
		}
		if g := res.ofType("approval_granted"); len(g) != 0 {
			t.Errorf("approval_granted lines = %d, want none", len(g))
		}
		for _, l := range res.ofType("approval_requested") {
			if l.Data["kind"] == "commit" {
				t.Errorf("a commit approval was requested in a run with no file: %v", l.Data)
			}
		}
		gc := res.toolsByName("git_commit")
		if len(gc) != 1 || gc[0].Data["ok"] != false || !strings.Contains(fmt.Sprint(gc[0].Data["summary"]), "nothing to commit") {
			t.Errorf("git_commit tool_completed = %v, want one line, not ok, nothing to commit", gc)
		}
		if b, _ := os.ReadFile(filepath.Join(s.repo, "a.go")); string(b) != "package main\n" {
			t.Errorf("a.go = %q, want the denied patch not applied", b)
		}
		if got := headOf(t, s.repo); got != head {
			t.Errorf("HEAD moved from %s to %s", head, got)
		}
	})

	t.Run("b: a file without the key, denied by the file", func(t *testing.T) {
		s := newCommitE2E(t, "", patchThenCommit()...)
		head := headOf(t, s.repo)
		res := s.run("--approve", s.policyFile(onlyPatchesFile))
		assertCommitDenied(t, res, "policy-file", commitDeniedNoKey)
		if b, _ := os.ReadFile(filepath.Join(s.repo, "a.go")); string(b) != "package other\n" {
			t.Errorf("a.go = %q, want the patch applied by the file", b)
		}
		if got := headOf(t, s.repo); got != head {
			t.Errorf("HEAD moved from %s to %s", head, got)
		}
	})

	t.Run("c: the key and a created worktree, granted", func(t *testing.T) {
		s := newCommitE2E(t, "", patchThenCommit()...)
		mainHead := headOf(t, s.repo)
		res := s.run("--approve", s.policyFile(commitAllowFile), "--worktree", "t1")
		if res.code != exitDone {
			t.Fatalf("code = %d, want 0\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
		}
		if created, ok := worktreeCreated(res); !ok || !created {
			t.Fatalf("session_started worktree created = %v (present %v), want a created worktree", created, ok)
		}
		_, ans := commitAnswer(t, res)
		if ans.Type != "approval_granted" || ans.Data["source"] != "policy-file" || ans.Data["reason"] != commitAllowedByFile {
			t.Errorf("commit answer = %s %v, want approval_granted, source policy-file, reason %q", ans.Type, ans.Data, commitAllowedByFile)
		}
		if gc := res.toolsByName("git_commit"); len(gc) != 1 || gc[0].Data["ok"] != true {
			t.Errorf("git_commit tool_completed = %v, want one line with ok true", gc)
		}

		// One commit on the worktree's branch, holding a.go, with both trailers; the
		// main checkout's HEAD did not move.
		wt := worktreePath(s.repo, "t1")
		if n := strings.TrimSpace(gitIn(t, s.repo, "rev-list", "--count", mainHead+"..kirsch/t1")); n != "1" {
			t.Errorf("commits on kirsch/t1 past the base = %s, want 1", n)
		}
		if got := headOf(t, s.repo); got != mainHead {
			t.Errorf("the main checkout's HEAD moved from %s to %s", mainHead, got)
		}
		if files := strings.Fields(gitIn(t, wt, "show", "--name-only", "--format=", "HEAD")); !slices.Equal(files, []string{"a.go"}) {
			t.Errorf("the commit holds %v, want [a.go]", files)
		}
		id, file := lastSession(t, wt)
		body := gitIn(t, wt, "log", "-1", "--format=%B")
		for _, want := range []string{commitSubject + "\n", "Kirsch-Session: " + id + "\n", "Kirsch-Model: lm/m\n"} {
			if !strings.Contains(body, want) {
				t.Errorf("the commit message lacks %q:\n%s", want, body)
			}
		}

		// The session file: exactly one commit line, after the git_commit call's
		// tool.completed line (step 4d), naming the new HEAD.
		lines := readSessionLines(t, file)
		completedAt, commitAt, commits := -1, -1, 0
		for i, l := range lines {
			switch {
			// The scripted model names the call of turn 2 call_2_0.
			case l["type"] == "tool.completed" && l["id"] == "call_2_0":
				completedAt = i
			case l["type"] == "commit":
				commits++
				commitAt = i
			}
		}
		if commits != 1 || completedAt < 0 || commitAt < completedAt {
			t.Errorf("commit lines = %d (last at %d), git_commit tool.completed at %d; want one commit line after it", commits, commitAt, completedAt)
		} else if l := lines[commitAt]; l["id"] != headOf(t, wt) || l["subject"] != commitSubject {
			t.Errorf("commit line = %v, want id %s and subject %q", l, headOf(t, wt), commitSubject)
		}

		// The stream: the types of a one-turn run, plus the notices of --approve and
		// --worktree, the approval and tool lines and m8-d8's nudge (the turn ends with
		// text after a patch and no command since), and no type outside the
		// frontend's list (no commit_made).
		allowed := append(slices.Clone(oneTurnRunTypes),
			"notice", "approval_requested", "approval_granted", "tool_started", "tool_target", "tool_completed", "nudge")
		known := make([]string, 0, len(jsonfe.Types))
		for _, e := range jsonfe.Types {
			known = append(known, e.Type)
		}
		got := typeSet(res)
		for _, typ := range got {
			if !slices.Contains(allowed, typ) || !slices.Contains(known, typ) {
				t.Errorf("the stream holds a %s line, outside %v", typ, allowed)
			}
		}
		for _, need := range []string{"session_started", "approval_requested", "approval_granted", "tool_completed", "session_ended"} {
			if !slices.Contains(got, need) {
				t.Errorf("the stream has no %s line: %v", need, got)
			}
		}

		// Control: the same run with no git_commit call writes the same set of types,
		// so the commit added none.
		ctl := newCommitE2E(t, "", modelTurn{calls: []modelCall{patchA()}})
		cres := ctl.run("--approve", ctl.policyFile(commitAllowFile), "--worktree", "t1")
		if cres.code != exitDone {
			t.Fatalf("control: code = %d\nstderr:\n%s", cres.code, cres.stderr)
		}
		if want := typeSet(cres); !slices.Equal(got, want) {
			t.Errorf("line types = %v, the same run without the commit writes %v", got, want)
		}
	})
}

// TestRunCommitOnlyInWorktree (test 41): entry point runCommand. A file with
// commit = "allow" approves a commit only in a run that created its own worktree.
// Without --worktree, on main and on a branch named kirsch/other that the test
// checked out, the commit is denied with the worktree reason, exit 4, HEAD
// unchanged. With --worktree reusing a worktree that an earlier run created, or
// one made by hand on kirsch/<name>, session_started says created false and the
// commit is denied with the same reason. Control: the earlier run, whose
// --worktree created its worktree, is approved and commits.
func TestRunCommitOnlyInWorktree(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup []string // git arguments run in the main checkout first
	}{
		{"main, without --worktree", []string{"branch", "-M", "main"}},
		{"kirsch/other, without --worktree", []string{"checkout", "-q", "-b", "kirsch/other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newCommitE2E(t, "", patchThenCommit()...)
			gitIn(t, s.repo, tc.setup...)
			branch := strings.TrimSpace(gitIn(t, s.repo, "branch", "--show-current"))
			head := headOf(t, s.repo)
			res := s.run("--approve", s.policyFile(commitAllowFile))
			assertCommitDenied(t, res, "policy-file", commitDeniedWorktree)
			if got := headOf(t, s.repo); got != head {
				t.Errorf("HEAD of %s moved from %s to %s", branch, head, got)
			}
			if _, ok := worktreeCreated(res); ok {
				t.Error("session_started has a worktree object in a run without --worktree")
			}
		})
	}

	t.Run("--worktree reusing a worktree an earlier run created", func(t *testing.T) {
		// Requests 1 to 3 are the first run (patch, commit, closing text) and 4 to 6
		// the second (another patch, commit, closing text).
		s := newCommitE2E(t, "",
			modelTurn{calls: []modelCall{patchA()}}, modelTurn{calls: []modelCall{gitCommitCall(commitSubject)}}, modelTurn{},
			modelTurn{calls: []modelCall{patchBGo()}}, modelTurn{calls: []modelCall{gitCommitCall("change b")}})
		file := s.policyFile(commitAllowFile)
		wt := worktreePath(s.repo, "t1")

		// Control: the first run creates the worktree, and its commit is approved.
		first := s.run("--approve", file, "--worktree", "t1")
		if first.code != exitDone {
			t.Fatalf("control run: code = %d\nstderr:\n%s\nstdout:\n%s", first.code, first.stderr, first.stdout)
		}
		if created, ok := worktreeCreated(first); !ok || !created {
			t.Fatalf("control run: worktree created = %v (present %v), want created", created, ok)
		}
		if _, ans := commitAnswer(t, first); ans.Type != "approval_granted" {
			t.Fatalf("control run: commit answer = %s %v, want approval_granted", ans.Type, ans.Data)
		}
		head := headOf(t, wt)

		s.model.requests.Store(3)
		res := s.run("--approve", file, "--worktree", "t1")
		if created, ok := worktreeCreated(res); !ok || created {
			t.Fatalf("second run: worktree created = %v (present %v), want a reused worktree", created, ok)
		}
		assertCommitDenied(t, res, "policy-file", commitDeniedWorktree)
		if b, _ := os.ReadFile(filepath.Join(wt, "b.go")); string(b) != "package bee\n" {
			t.Errorf("b.go = %q, want the second run's patch applied", b)
		}
		if got := headOf(t, wt); got != head {
			t.Errorf("the reused worktree's HEAD moved from %s to %s", head, got)
		}
	})

	t.Run("--worktree reusing a worktree made by hand on kirsch/<name>", func(t *testing.T) {
		s := newCommitE2E(t, "", patchThenCommit()...)
		wt := worktreePath(s.repo, "t2")
		gitIn(t, s.repo, "worktree", "add", "-q", "-b", "kirsch/t2", wt)
		head := headOf(t, wt)
		res := s.run("--approve", s.policyFile(commitAllowFile), "--worktree", "t2")
		if created, ok := worktreeCreated(res); !ok || created {
			t.Fatalf("worktree created = %v (present %v), want a reused worktree\nstderr:\n%s", created, ok, res.stderr)
		}
		assertCommitDenied(t, res, "policy-file", commitDeniedWorktree)
		if b, _ := os.ReadFile(filepath.Join(wt, "a.go")); string(b) != "package other\n" {
			t.Errorf("a.go = %q, want the patch applied in the hand-made worktree", b)
		}
		if got := headOf(t, wt); got != head {
			t.Errorf("the hand-made worktree's HEAD moved from %s to %s", head, got)
		}
	})
}

// gitQuiet runs git in dir as gitIn does but returns an error instead of failing
// the test, for use from a goroutine that is not the test's (the scripted model's
// handler). The error names the arguments and git's output only.
func gitQuiet(dir string, args ...string) error {
	full := append([]string{"-C", dir, "-c", "user.email=t@example.com", "-c", "user.name=T", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...) // #nosec G204 -- literal binary, test arguments
	cmd.Env = gitEnvFor()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, out)
	}
	return nil
}

// TestAcceptanceTwoPatchesOneCommit (test 42, the milestone's acceptance line):
// entry point runCommand. Two patches, then git_commit, in a run with
// commit = "allow" and --worktree. Between the second patch and the commit call
// (when the model receives its third request) the test stages a stray file in the
// worktree. After the run `git log -1` shows both trailers, the commit holds the
// two patched files only, and `git diff --cached --name-only` is the stray file
// alone. Control: a plain git commit afterwards takes the stray file, so it was
// staged and would have been committed by a commit that did not keep to the set.
func TestAcceptanceTwoPatchesOneCommit(t *testing.T) {
	s := newCommitE2E(t, "",
		modelTurn{calls: []modelCall{patchA()}}, modelTurn{calls: []modelCall{patchBGo()}},
		modelTurn{calls: []modelCall{gitCommitCall("two patches")}})
	wt := worktreePath(s.repo, "t1")

	var mu sync.Mutex
	var staged bool
	var stageErr error
	s.model.setOnRequest(func(n int) {
		if n != 3 {
			return
		}
		err := os.WriteFile(filepath.Join(wt, "stray.txt"), []byte("not Kirsch's\n"), 0o600)
		if err == nil {
			err = gitQuiet(wt, "add", "stray.txt")
		}
		mu.Lock()
		staged, stageErr = err == nil, err
		mu.Unlock()
	})

	res := s.run("--approve", s.policyFile(commitAllowFile), "--worktree", "t1")
	mu.Lock()
	ok, err := staged, stageErr
	mu.Unlock()
	if !ok {
		t.Fatalf("the stray file was not staged before the commit call: %v", err)
	}
	if res.code != exitDone {
		t.Fatalf("code = %d, want 0\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	if _, ans := commitAnswer(t, res); ans.Type != "approval_granted" {
		t.Fatalf("commit answer = %s %v, want approval_granted", ans.Type, ans.Data)
	}
	if gc := res.toolsByName("git_commit"); len(gc) != 1 || gc[0].Data["ok"] != true {
		t.Errorf("git_commit tool_completed = %v, want one line with ok true", gc)
	}

	id, _ := lastSession(t, wt)
	body := gitIn(t, wt, "log", "-1", "--format=%B")
	for _, want := range []string{"two patches\n", "Kirsch-Session: " + id + "\n", "Kirsch-Model: lm/m\n"} {
		if !strings.Contains(body, want) {
			t.Errorf("git log -1 lacks %q:\n%s", want, body)
		}
	}
	files := strings.Fields(gitIn(t, wt, "show", "--name-only", "--format=", "HEAD"))
	slices.Sort(files)
	if !slices.Equal(files, []string{"a.go", "b.go"}) {
		t.Errorf("the commit holds %v, want [a.go b.go]", files)
	}
	if cached := strings.Fields(gitIn(t, wt, "diff", "--cached", "--name-only")); !slices.Equal(cached, []string{"stray.txt"}) {
		t.Errorf("git diff --cached --name-only = %v, want [stray.txt] only", cached)
	}

	// Control: a plain commit takes what is staged, the stray file included.
	gitIn(t, wt, "commit", "-q", "-m", "control")
	if got := strings.Fields(gitIn(t, wt, "show", "--name-only", "--format=", "HEAD")); !slices.Equal(got, []string{"stray.txt"}) {
		t.Errorf("control: a plain commit holds %v, want [stray.txt]", got)
	}
}
