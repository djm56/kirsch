package app

// Tests of the App's wiring of git_commit (m8-d9 step 4c, design note section 8,
// tests 33 to 37): the touched set (created in New, recorded by apply_patch, reset
// by /new, trimmed by /undo), the registration and the read-only allowlist, the
// shadow refusal, a linked worktree and the Kirsch hooks. The tool's own rules are
// tested in internal/tool; the prompt text (test 38) in internal/agent/prompt.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/hook"
	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
)

// wiringWait bounds the wait for a hook run to end.
const wiringWait = 10 * time.Second

// nothingToCommit is the start of the refusal git_commit gives when its set holds
// no file at all.
const nothingToCommit = "nothing to commit: no files have been changed by approved patches in this session"

// newCommitEnv is a cpEnv over a git repository that holds files, with a repository
// identity (so git can commit), hooks as given, an open session and every approval
// answered "once". A commit asks under every preset, so the answer is the user's.
func newCommitEnv(t *testing.T, files map[string]string, hooks ...config.HookConfig) *cpEnv {
	t.Helper()
	e := newCPEnv(t, true, files)
	setCommitIdentity(t, e.repo)
	if len(hooks) > 0 {
		e.cfg.Hooks = config.HookList(hooks)
		e.a = e.newApp()
		if err := e.a.StartNewSession(); err != nil {
			t.Fatalf("StartNewSession: %v", err)
		}
	}
	return e
}

// setCommitIdentity gives the repository its own author, so a commit does not
// depend on the machine's git configuration (newTempRepo points the global one at
// the null device).
func setCommitIdentity(t *testing.T, repo string) {
	t.Helper()
	repoGit(t, repo, "config", "user.name", "Test")
	repoGit(t, repo, "config", "user.email", "test@example.com")
	repoGit(t, repo, "config", "commit.gpgsign", "false")
}

// commitCall runs git_commit through the tool executor, the entry point the agent
// loop uses.
func commitCall(a *App, message string) agent.ToolResult {
	return invokeTool(context.Background(), a, "git_commit", map[string]any{"message": message})
}

// mustCommit commits and fails the test unless the call succeeds.
func mustCommit(t *testing.T, a *App, message string) agent.ToolResult {
	t.Helper()
	res := commitCall(a, message)
	if !res.OK {
		t.Fatalf("git_commit failed: kind=%s content=%q", res.ErrorKind, res.Content)
	}
	return res
}

// committedFiles lists the paths of the commit at HEAD, sorted.
func committedFiles(t *testing.T, repo string) []string {
	t.Helper()
	out := strings.Fields(repoGit(t, repo, "show", "--name-only", "--format=", "HEAD"))
	slices.Sort(out)
	return out
}

// answerPatches makes every approval request of the env's App end with outcome,
// running before first when it is not nil, so a test can act while a card is open.
func (e *cpEnv) answerPatches(outcome ApprovalOutcome, before func()) {
	a := e.a
	a.sendFn = func(msg any) {
		if m, ok := msg.(tui.ApprovalRequestedMsg); ok {
			if before != nil {
				before()
			}
			a.Resolve(m.ID, outcome)
		}
	}
}

// TestCommitSetLifecycle (test 33): entry points toolExecutor.Invoke for apply_patch
// and git_commit, App.NewSession, App.Undo and App.ResumeLastSession. A path is in
// the commit set when an approved patch wrote it and only then; /new and a resume
// empty it; a successful /undo forgets the undone paths and a refused one keeps
// them; a hook that rewrites a patched file leaves it out; a commit drops what it
// committed and keeps what it left out. The set has no accessor, so each case reads
// it through what git_commit says and commits.
func TestCommitSetLifecycle(t *testing.T) {
	files := map[string]string{"a.txt": "a\n", "b.txt": "b\n"}

	t.Run("an applied patch enters; two patches both do", func(t *testing.T) {
		e := newCommitEnv(t, files)
		e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
		res := mustCommit(t, e.a, "change a")
		if got := committedFiles(t, e.repo); !slices.Equal(got, []string{"a.txt"}) {
			t.Errorf("committed %v, want [a.txt] (b.txt was not patched)", got)
		}
		if !strings.Contains(res.Content, "not pushed") {
			t.Errorf("result does not say nothing was pushed: %q", res.Content)
		}
		// Control: with both files patched both are offered.
		e.mustApply(modifyDiff("a.txt", "A\n", "AA\n"))
		e.mustApply(modifyDiff("b.txt", "b\n", "B\n"))
		mustCommit(t, e.a, "change both")
		if got := committedFiles(t, e.repo); !slices.Equal(got, []string{"a.txt", "b.txt"}) {
			t.Errorf("committed %v, want both files", got)
		}
	})

	// Each of these patches leaves the set empty. The control after it is a good patch
	// to b.txt: the commit holds b.txt alone.
	notEntered := []struct {
		name  string
		apply func(t *testing.T, e *cpEnv)
	}{
		{"a rejected patch", func(t *testing.T, e *cpEnv) {
			e.answerPatches(ApprovalOutcomeDeny, nil)
			if res := e.apply(modifyDiff("a.txt", "a\n", "A\n")); res.OK {
				t.Fatal("a rejected patch was applied")
			}
		}},
		{"a patch that fails to stage", func(t *testing.T, e *cpEnv) {
			if res := e.apply(modifyDiff("missing.txt", "x\n", "y\n")); res.OK {
				t.Fatal("a patch against a missing file was applied")
			}
		}},
		{"a patch denied for its path", func(t *testing.T, e *cpEnv) {
			if res := e.apply(createDiff(".git/planted", "x\n")); res.OK {
				t.Fatal("a patch into .git was applied")
			}
		}},
		{"a patch that fails after approval", func(t *testing.T, e *cpEnv) {
			// The user edits the file while the card is open, so the write is refused
			// (the target changed after the patch was staged) and nothing is written.
			e.answerPatches(ApprovalOutcomeOnce, func() { e.write("a.txt", "edited by the user while the card was open\n") })
			if res := e.apply(modifyDiff("a.txt", "a\n", "A\n")); res.OK {
				t.Fatal("a patch over a file edited during approval was applied")
			}
		}},
	}
	for _, tc := range notEntered {
		t.Run(tc.name+" does not enter", func(t *testing.T) {
			e := newCommitEnv(t, files)
			tc.apply(t, e)
			e.answerPatches(ApprovalOutcomeOnce, nil)
			res := commitCall(e.a, "nothing")
			if res.OK || !strings.Contains(res.Content, nothingToCommit) {
				t.Fatalf("git_commit = %+v, want the empty-set refusal", res)
			}
			// Control: a good patch is offered, and only it.
			e.mustApply(modifyDiff("b.txt", "b\n", "B\n"))
			mustCommit(t, e.a, "change b")
			if got := committedFiles(t, e.repo); !slices.Equal(got, []string{"b.txt"}) {
				t.Errorf("committed %v, want [b.txt]", got)
			}
		})
	}

	t.Run("/new clears the set", func(t *testing.T) {
		e := newCommitEnv(t, files)
		e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
		if err := e.a.NewSession(os.Getenv); err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		if res := commitCall(e.a, "after new"); res.OK || !strings.Contains(res.Content, nothingToCommit) {
			t.Fatalf("git_commit after /new = %+v, want the empty-set refusal", res)
		}
		// Control: the new session records its own patches.
		e.mustApply(modifyDiff("b.txt", "b\n", "B\n"))
		mustCommit(t, e.a, "change b")
		if got := committedFiles(t, e.repo); !slices.Equal(got, []string{"b.txt"}) {
			t.Errorf("committed %v, want [b.txt] (a.txt belonged to the old session)", got)
		}
	})

	t.Run("a resumed session starts empty", func(t *testing.T) {
		e := newCommitEnv(t, files)
		e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
		e.flush()
		resumed := e.newApp()
		// apply_patch refuses with no session open, so an entry is put in the new App's
		// set the way the tool does it (Begin, then Applied) after b.txt is written. The
		// set holds b.txt when the resume runs, so the resume itself must empty it: the
		// set does not start empty by luck of the call order.
		e.write("b.txt", "B\n")
		pending := resumed.touches.Begin(context.Background(), resumed.ws, []patch.FileChange{{Op: patch.OpModify, Path: "b.txt"}})
		pending.Applied(context.Background())
		if err := resumed.ResumeLastSession(); err != nil {
			t.Fatalf("ResumeLastSession: %v", err)
		}
		if res := commitCall(resumed, "after resume"); res.OK || !strings.Contains(res.Content, nothingToCommit) {
			t.Fatalf("git_commit after a resume = %+v, want the empty-set refusal", res)
		}
	})

	t.Run("/undo forgets the undone paths", func(t *testing.T) {
		e := newCommitEnv(t, files)
		e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
		e.mustApply(modifyDiff("b.txt", "b\n", "B\n"))
		undoOKOn(t, e.a) // undoes the last patch, b.txt
		if got := e.read("b.txt"); got != "b\n" {
			t.Fatalf("b.txt = %q after the undo, want its earlier content", got)
		}
		res := mustCommit(t, e.a, "change a")
		if got := committedFiles(t, e.repo); !slices.Equal(got, []string{"a.txt"}) {
			t.Errorf("committed %v, want [a.txt]: the undone b.txt must not be offered", got)
		}
		// b.txt now equals HEAD, so it would never be committed either way; what shows
		// that it was forgotten is that the result does not list it as left out.
		if strings.Contains(res.Content, "b.txt") {
			t.Errorf("the result names the undone b.txt, so it is still in the set:\n%s", res.Content)
		}
	})

	t.Run("/undo forgets a path although an earlier patch to it stands", func(t *testing.T) {
		e := newCommitEnv(t, files)
		e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
		e.mustApply(modifyDiff("a.txt", "A\n", "AA\n"))
		undoOKOn(t, e.a)
		if got := e.read("a.txt"); got != "A\n" {
			t.Fatalf("a.txt = %q after the undo, want the first patch's content", got)
		}
		if res := commitCall(e.a, "after undo"); res.OK || !strings.Contains(res.Content, nothingToCommit) {
			t.Fatalf("git_commit = %+v, want the empty-set refusal (a.txt is forgotten)", res)
		}
	})

	// The three cases below are refused undos, each with a real seq and session, so
	// the refusal comes from buildUndoPlan or restorePlan and not from the session
	// check. Two of them exercise the Forget guard in App.Undo (it runs only when the
	// restore returned no Refusal): the restore-refused case and the part-failed case,
	// which fail inside restorePlan. The plan-refused case returns earlier, at
	// buildUndoPlan, before restorePlan and before the guard, so it is a regression
	// check on that path and not a test of the guard. After the failed undo each case
	// commits: a path still in the set is offered (or named as left out), an empty set
	// refuses with nothingToCommit. The swapHook seam is the one the undo tests use to
	// make the swap fail at a chosen step.
	twoFiles := modifyDiff("a.txt", "a\n", "A\n") + modifyDiff("b.txt", "b\n", "B\n")

	t.Run("an /undo refused by its plan keeps the paths", func(t *testing.T) {
		e := newCommitEnv(t, files)
		e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
		plan := e.a.UndoPlan()
		if plan.Refusal != "" {
			t.Fatalf("UndoPlan refused before the edit: %s", plan.Refusal)
		}
		// The user edits the file after the list was shown: Undo's own buildUndoPlan
		// refuses, with the seq and session the user confirmed.
		e.write("a.txt", "edited by the user after the patch\n")
		out := e.a.Undo(plan.Seq, plan.Session)
		if !strings.Contains(out.Refusal, "changed after the patch") {
			t.Fatalf("Undo refusal = %q, want the plan's changed-after-the-patch refusal", out.Refusal)
		}
		// The set still holds a.txt, so the refusal names it and its reason; had Forget
		// run, the text would be the empty-set one.
		res := commitCall(e.a, "after refused undo")
		if res.OK || strings.Contains(res.Content, nothingToCommit) || !strings.Contains(res.Content, "a.txt (changed after the last patch") {
			t.Fatalf("git_commit = %+v, want a.txt left out as changed after the last patch", res)
		}
	})

	t.Run("an /undo refused by its restore keeps the paths", func(t *testing.T) {
		e := newCommitEnv(t, files)
		e.mustApply(twoFiles)
		// The user edits b.txt between the plan's check and its swap: restorePlan
		// refuses and rolls a.txt back to what the patch wrote.
		e.a.checkpoints.swapHook = func(step int, rollback bool) error {
			if step == 1 && !rollback {
				e.write("b.txt", "edited just now\n")
			}
			return nil
		}
		out := e.a.Undo(1, liveSession(e.a))
		if !strings.Contains(out.Refusal, "every file is as it was") {
			t.Fatalf("Undo refusal = %q, want the restore's every-file-is-as-it-was refusal", out.Refusal)
		}
		e.a.checkpoints.swapHook = nil
		// Both paths are still in the set: a.txt is offered, b.txt is left out because
		// the user changed it. Had Forget run, git_commit would refuse with nothingToCommit.
		res := mustCommit(t, e.a, "after refused restore")
		if got := committedFiles(t, e.repo); !slices.Equal(got, []string{"a.txt"}) {
			t.Errorf("committed %v, want [a.txt]", got)
		}
		if !strings.Contains(res.Content, "b.txt: changed after the last patch") {
			t.Errorf("result does not name b.txt as left out: %q", res.Content)
		}

		// Control: the same patch and undo with no failure forgets both paths.
		c := newCommitEnv(t, files)
		c.mustApply(twoFiles)
		undoOKOn(t, c.a)
		if res := commitCall(c.a, "after undo"); res.OK || !strings.Contains(res.Content, nothingToCommit) {
			t.Fatalf("control: git_commit = %+v, want the empty-set refusal", res)
		}
	})

	t.Run("a part-failed /undo keeps the paths", func(t *testing.T) {
		e := newCommitEnv(t, files)
		e.mustApply(twoFiles)
		// Step 1 of the swap fails and so does the rollback of step 0: the undo ends
		// "failed part way", with a.txt restored and b.txt as the patch left it.
		e.a.checkpoints.swapHook = func(step int, rollback bool) error {
			if step == 1 && !rollback || step == 0 && rollback {
				return errors.New("disk on fire")
			}
			return nil
		}
		out := e.a.Undo(1, liveSession(e.a))
		if !strings.Contains(out.Refusal, "undo failed part way") {
			t.Fatalf("Undo refusal = %q, want the part-failed refusal", out.Refusal)
		}
		e.a.checkpoints.swapHook = nil
		// b.txt is still in the set and unchanged since its patch, so it is committed;
		// a.txt is in the set too (it is left out, as it changed). Had Forget run,
		// git_commit would refuse with nothingToCommit.
		res := mustCommit(t, e.a, "after part-failed undo")
		if got := committedFiles(t, e.repo); !slices.Equal(got, []string{"b.txt"}) {
			t.Errorf("committed %v, want [b.txt]", got)
		}
		if !strings.Contains(res.Content, "a.txt: changed after the last patch") {
			t.Errorf("result does not name a.txt as left out: %q", res.Content)
		}
	})

	t.Run("a hook that rewrites a patched file leaves it out", func(t *testing.T) {
		e := newCommitEnv(t, files, hkHook("fmt", hook.EventPatchApplied))
		e.a.hooks.run = func(_ context.Context, _ hook.Spec, in hook.Input) hook.Result {
			if in.Event == hook.EventPatchApplied {
				e.write("a.txt", "rewritten by the hook\n")
			}
			return hkOK()
		}
		e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
		if !e.a.WaitHookRuns(wiringWait) {
			t.Fatal("the hook run did not end")
		}
		res := commitCall(e.a, "after hook")
		if res.OK || !strings.Contains(res.Content, "a.txt (changed after the last patch") {
			t.Fatalf("git_commit = %+v, want a.txt left out as changed after the last patch", res)
		}
	})

	t.Run("a commit drops what it committed and keeps what it left out", func(t *testing.T) {
		e := newCommitEnv(t, files)
		e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
		e.mustApply(modifyDiff("b.txt", "b\n", "B\n"))
		e.write("b.txt", "edited by the user after the patch\n")
		res := mustCommit(t, e.a, "change a")
		if got := committedFiles(t, e.repo); !slices.Equal(got, []string{"a.txt"}) {
			t.Fatalf("committed %v, want [a.txt]", got)
		}
		if !strings.Contains(res.Content, "b.txt: changed after the last patch") {
			t.Errorf("result does not name the left-out file: %q", res.Content)
		}
		// a.txt was dropped; b.txt is still in the set, still left out.
		again := commitCall(e.a, "again")
		if again.OK || !strings.Contains(again.Content, "b.txt (changed after the last patch") || strings.Contains(again.Content, "a.txt") {
			t.Fatalf("second git_commit = %+v, want only b.txt left out", again)
		}
	})
}

// TestCommitIdentity: entry point App.commitIdentity, the function GitCommit calls
// for its two trailers. With a session and a main model it returns the session id
// and "endpoint/model"; with no session it is not ok, so the tool refuses and a
// trailer is never blank. The trailers of a real commit carry the same values.
func TestCommitIdentity(t *testing.T) {
	e := newCommitEnv(t, map[string]string{"a.txt": "a\n"})
	id, model, ok := e.a.commitIdentity()
	if !ok || id == "" || !strings.Contains(model, "/") || strings.HasSuffix(model, "/") || strings.HasPrefix(model, "/") {
		t.Fatalf("commitIdentity = %q, %q, %v", id, model, ok)
	}
	epName, ep, _ := e.a.mainEndpointConfig()
	if want := epName + "/" + ep.Model; model != want {
		t.Errorf("model = %q, want %q", model, want)
	}
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	mustCommit(t, e.a, "change a")
	body := repoGit(t, e.repo, "log", "-1", "--format=%B")
	for _, want := range []string{"Kirsch-Session: " + id, "Kirsch-Model: " + model} {
		if !strings.Contains(body, want) {
			t.Errorf("the commit message lacks %q:\n%s", want, body)
		}
	}

	// Control: an App with no session has no id to put in a trailer.
	fresh := newCPEnv(t, true, map[string]string{"a.txt": "a\n"}).newApp()
	if _, _, ok := fresh.commitIdentity(); ok {
		t.Error("commitIdentity is ok on an App with no session")
	}
}

// TestGitCommitOutsideARepository: entry point toolExecutor.Invoke for git_commit.
// An App over a folder that is not a git repository, with an open session (so the
// identity is there), refuses git_commit with "not a git repository". The control
// is the same call over a repository after a patch, which commits.
func TestGitCommitOutsideARepository(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	res := commitCall(e.a, "no repository")
	if res.OK || !strings.Contains(res.Content, "this workspace is not a git repository") {
		t.Fatalf("git_commit = %+v, want the not-a-repository refusal", res)
	}

	c := newCommitEnv(t, map[string]string{"a.txt": "a\n"})
	c.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	mustCommit(t, c.a, "in a repository")
}

// TestGitCommitProfilesAndLatch (test 34): entry points App.Submit (the tools a
// profile is offered) and toolExecutor.Invoke (the refusal). git_commit is
// registered and a profile with no tools line is offered it, except under the
// read-only policy, whose allowlist names the five read tools only; a profile's
// tools line may name it, and a read-only one that does is still refused. The
// exact lists are over the real registry. The latch's refusal of the tool is
// TestReadOnlyRefusesNonReadToolsAndKeepsReadToolsWorking, which now meets the
// registered tool.
func TestGitCommitProfilesAndLatch(t *testing.T) {
	read := []string{"git_diff", "git_status", "list_files", "read_file", "search_code"}
	all := []string{"apply_patch", "git_commit", "git_diff", "git_status", "list_files", "read_file", "run_command", "search_code"}
	files := profileSet()
	files["ro-commit"] = profileFile("RO with commit.", "policy: read-only", "tools: git_commit, read_file")
	files["lc"] = profileFile("Listed commit.", "policy: default", "tools: read_file, git_commit")

	for _, tc := range []struct {
		name string
		want []string
	}{
		{"ro", read},                                // read-only, no tools line: the allowlist
		{"review", read},                            // built-in, unchanged
		{"ro-commit", []string{"read_file"}},        // read-only and naming git_commit: still refused
		{"lc", []string{"git_commit", "read_file"}}, // a tools line may name it
		{"careful", all},                            // careful offers everything and asks for each
		{"plain", all},                              // control: the default profile offers it
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, warns := newAgentEnv(t, agentConfig(), 1, files)
			if len(warns) != 0 {
				t.Fatalf("profile warnings: %q", warns)
			}
			agentMustSet(t, e.App, tc.name)
			e.ask("hi")
			if got := toolNames(e.lastRequest()); !slices.Equal(got, tc.want) {
				t.Errorf("tools offered = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("the real registry and the allowlist", func(t *testing.T) {
		e, _ := newAgentEnv(t, agentConfig(), 1, files)
		names := e.reg.Names()
		if !slices.Equal(names, all) {
			t.Fatalf("registry = %v, want %v", names, all)
		}
		ro := agent.Profile{Name: "ro", Policy: agent.PolicyReadOnly}
		if got := ro.AllowedTools(names); !slices.Equal(got, read) {
			t.Errorf("a read-only profile with no tools line is offered %v, want %v", got, read)
		}
		// A stand-in tool the allowlist does not name is withheld from a read-only
		// profile and offered to a default one.
		e.reg.Register(writerTool{name: "future_tool", path: filepath.Join(t.TempDir(), "x"), ran: new(bool)})
		names = e.reg.Names()
		def := agent.Profile{Name: "def", Policy: agent.PolicyDefault}
		if slices.Contains(ro.AllowedTools(names), "future_tool") || !slices.Contains(def.AllowedTools(names), "future_tool") {
			t.Errorf("read-only offers %v, default offers %v: want future_tool in the default list only", ro.AllowedTools(names), def.AllowedTools(names))
		}
	})

	t.Run("a read-only profile's call is refused with the reason read-only", func(t *testing.T) {
		e, _ := newAgentEnv(t, agentConfig(), 1, files)
		agentMustSet(t, e.App, "ro-commit")
		res := invokeTool(context.Background(), e.App, "git_commit", map[string]any{"message": "x"})
		want := "git_commit is not available in agent ro-commit (read-only)"
		if res.OK || !strings.Contains(res.Content, want) {
			t.Errorf("result = %+v, want a refusal containing %q", res, want)
		}
	})
}

// TestShadowRefusesGitCommit (test 35): a shadow run proposes approved patches and
// then meets git_commit, which is the shadow refusal, counted, with the repository
// as it was and the commit set empty. The control is the same session without
// shadow mode, which commits.
func TestShadowRefusesGitCommit(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: "[patches]\nlevel = \"all\"\npaths = [\"**\"]\n"})
	head := repoGit(t, e.repo, "rev-parse", "HEAD")
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("the shadow proposal failed: %s", res.Content)
	}
	refusedBefore := e.RefusedApprovals()
	res := invokeTool(context.Background(), e.App, "git_commit", map[string]any{"message": "try"})
	if res.OK || res.Content != "policy_denied: "+tool.ShadowRefusalMessage("git_commit") {
		t.Fatalf("git_commit = %+v, want the shadow refusal", res)
	}
	if got := e.RefusedApprovals(); got != refusedBefore+1 {
		t.Errorf("refusals = %d, want %d", got, refusedBefore+1)
	}
	if got := repoGit(t, e.repo, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved from %s to %s in a shadow run", strings.TrimSpace(head), strings.TrimSpace(got))
	}
	if got := repoGit(t, e.repo, "status", "--porcelain"); got != "" {
		t.Errorf("the shadow run changed the work tree:\n%s", got)
	}
	// The set is empty by construction: a shadow patch never touches it. Putting the
	// real tool back would show it, so ask the set through a tool of the same wiring.
	live := &tool.GitCommit{WS: e.ws, Approver: &approvalAdapter{app: e.App}, Set: e.touches, Identity: e.commitIdentity}
	if res := live.Invoke(context.Background(), []byte(`{"message":"x"}`)); res.OK || !strings.Contains(res.DisplaySummary, nothingToCommit) {
		t.Errorf("the real tool over the shadow App's set = %+v, want the empty-set refusal", res)
	}

	// Control: the same patch in a normal session is committed.
	c := newCommitEnv(t, map[string]string{"a.go": "package main\n"})
	c.mustApply(modifyA)
	mustCommit(t, c.a, "change a.go")
	if got := committedFiles(t, c.repo); !slices.Equal(got, []string{"a.go"}) {
		t.Errorf("control committed %v, want [a.go]", got)
	}
}

// TestGitCommitInWorktree (test 36): an App over a linked worktree commits on the
// worktree's branch and leaves the main checkout's HEAD, branch, index and status
// byte for byte as they were. The control is that the worktree's own HEAD moved.
func TestGitCommitInWorktree(t *testing.T) {
	needGit(t)
	main := newTempRepo(t)
	writeTestFile(t, main, "a.txt", "a\n", 0o644)
	repoGit(t, main, "add", "-A")
	repoGit(t, main, "commit", "-q", "-m", "init")
	setCommitIdentity(t, main)
	wt := filepath.Join(realPath(t, t.TempDir()), "wt")
	repoGit(t, main, "worktree", "add", "-q", "-b", "kirsch/t1", wt)

	e := &cpEnv{t: t, repo: wt, storage: filepath.Join(t.TempDir(), "sessions"), cfg: config.Defaults()}
	e.cfg.Session.StorageDir = e.storage
	e.a = e.newApp()
	if err := e.a.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}

	// Status first (it may refresh the index), then the bytes the test compares.
	statusBefore := repoGit(t, main, "status", "--porcelain")
	snap := func() (head, index []byte, branch string) {
		var err error
		if head, err = os.ReadFile(filepath.Join(main, ".git", "HEAD")); err != nil {
			t.Fatal(err)
		}
		if index, err = os.ReadFile(filepath.Join(main, ".git", "index")); err != nil {
			t.Fatal(err)
		}
		return head, index, repoGit(t, main, "rev-parse", "main")
	}
	headBefore, indexBefore, mainTip := snap()
	wtHeadBefore := repoGit(t, wt, "rev-parse", "HEAD")

	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	mustCommit(t, e.a, "change a in the worktree")

	if got := repoGit(t, wt, "branch", "--show-current"); strings.TrimSpace(got) != "kirsch/t1" {
		t.Errorf("worktree branch = %q, want kirsch/t1", got)
	}
	headAfter, indexAfter, mainTipAfter := snap()
	if !bytes.Equal(headBefore, headAfter) {
		t.Errorf("the main checkout's HEAD file changed: %q -> %q", headBefore, headAfter)
	}
	if !bytes.Equal(indexBefore, indexAfter) {
		t.Error("the main checkout's index changed")
	}
	if mainTip != mainTipAfter {
		t.Errorf("the main branch moved from %s to %s", strings.TrimSpace(mainTip), strings.TrimSpace(mainTipAfter))
	}
	if got := repoGit(t, main, "status", "--porcelain"); got != statusBefore {
		t.Errorf("the main checkout's status changed: %q -> %q", statusBefore, got)
	}
	// Control: the worktree's own HEAD moved, onto a commit that holds the file.
	if got := repoGit(t, wt, "rev-parse", "HEAD"); got == wtHeadBefore {
		t.Error("the worktree's HEAD did not move")
	}
	if got := committedFiles(t, wt); !slices.Equal(got, []string{"a.txt"}) {
		t.Errorf("the worktree commit holds %v, want [a.txt]", got)
	}
}

// TestGitCommitWritesItsSessionLine (m8-d9 step 4d, the App half of test 39): a real
// Submit whose model applies a patch, commits, and ends with text. The session file
// holds one commit line with the full id of the new HEAD, the subject and the
// committed file, and it comes after the tool.completed line of the git_commit call
// (the agent records the result after Invoke returns, so a line written from Invoke
// would come before it). Control: a call that commits nothing (no patch in the
// session, so the tool refuses) leaves no commit line.
func TestGitCommitWritesItsSessionLine(t *testing.T) {
	commitInput := []byte(`{"message":"change a\n\nbody text"}`)

	e := newNudgeEnv(t)
	setCommitIdentity(t, e.repo)
	useFake(e,
		provider.Turn{ToolCalls: []provider.ToolCall{patchCall(t, "p1", modifyA)}},
		provider.Turn{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "git_commit", Input: commitInput}}},
		provider.Turn{Text: "committed"},
	)
	nudgeTurn(t, e, "fix it and commit")

	lines := sessionLinesOf(t, e)
	completedAt, commitAt := -1, -1
	for i, l := range lines {
		switch {
		case l["type"] == "tool.completed" && l["id"] == "c1":
			completedAt = i
		case l["type"] == "commit":
			if commitAt >= 0 {
				t.Fatalf("a second commit line at %d: %v", i, l)
			}
			commitAt = i
		}
	}
	if completedAt < 0 || commitAt < 0 || commitAt < completedAt {
		t.Fatalf("tool.completed of the commit call at %d, commit line at %d; want the commit line after it", completedAt, commitAt)
	}
	head := strings.TrimSpace(repoGit(t, e.repo, "rev-parse", "HEAD"))
	l := lines[commitAt]
	files, _ := l["files"].([]any)
	if l["turn"] != float64(1) || l["id"] != head || l["subject"] != "change a" || len(files) != 1 || files[0] != "a.go" {
		t.Errorf("commit line = %v, want turn 1, id %s, subject %q and files [a.go]", l, head, "change a")
	}
	if body := strings.TrimSpace(repoGit(t, e.repo, "log", "-1", "--format=%B")); !strings.Contains(body, "body text") {
		t.Fatalf("the commit has no body, so the test would not show the line leaves it out:\n%s", body)
	}
	for _, v := range l {
		if s, ok := v.(string); ok && (strings.Contains(s, "body text") || strings.Contains(s, "Kirsch-")) {
			t.Errorf("the commit line carries message text beyond the subject: %v", l)
		}
	}

	// Control: git_commit with nothing patched is refused and writes no line.
	c := newNudgeEnv(t)
	setCommitIdentity(t, c.repo)
	useFake(c,
		provider.Turn{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "git_commit", Input: commitInput}}},
		provider.Turn{Text: "nothing to commit"},
	)
	nudgeTurn(t, c, "commit")
	if got := len(sessionLinesOfType(sessionLinesOf(t, c), "commit")); got != 0 {
		t.Errorf("control: %d commit lines for a refused commit, want none", got)
	}
}

// TestGitCommitFiresNoKirschHook (test 37): a configured patch_applied and
// command_finished hook does not run for a commit, because git_commit is neither
// apply_patch nor run_command. The control is that patch_applied runs for the
// apply_patch of the same session.
func TestGitCommitFiresNoKirschHook(t *testing.T) {
	e := newCommitEnv(t, map[string]string{"a.txt": "a\n"},
		hkHook("pa", hook.EventPatchApplied), hkHook("cf", hook.EventCommandFinished))
	var mu sync.Mutex
	runs := map[string]int{}
	e.a.hooks.run = func(_ context.Context, _ hook.Spec, in hook.Input) hook.Result {
		mu.Lock()
		runs[in.Event]++
		mu.Unlock()
		return hkOK()
	}
	count := func(ev string) int {
		mu.Lock()
		defer mu.Unlock()
		return runs[ev]
	}

	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	if !e.a.WaitHookRuns(wiringWait) {
		t.Fatal("the hook run did not end")
	}
	if count(hook.EventPatchApplied) != 1 {
		t.Fatalf("patch_applied ran %d times for the patch, want 1 (control)", count(hook.EventPatchApplied))
	}

	mustCommit(t, e.a, "change a")
	if !e.a.WaitHookRuns(wiringWait) {
		t.Fatal("the hook run did not end")
	}
	if got := count(hook.EventPatchApplied); got != 1 {
		t.Errorf("patch_applied ran %d times after the commit, want 1", got)
	}
	if got := count(hook.EventCommandFinished); got != 0 {
		t.Errorf("command_finished ran %d times for a commit, want 0", got)
	}
}
