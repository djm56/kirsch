package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// Tests of the App's side of the approval policy file (m8-d3 step B, design
// sections 8.1 to 8.4). The decider's own rules are tested in internal/policy;
// these pin what only the App can do: build the environment, hold every frontend
// to the answer, count refusals and keep the TUI away from the file.

// parseFile parses an approval file for a test.
func parseFile(t *testing.T, toml string) *policy.File {
	t.Helper()
	f, err := policy.ParseFile([]byte(toml))
	if err != nil {
		t.Fatalf("ParseFile: %v\n%s", err, toml)
	}
	return f
}

// setAllowFile gives the headless App a the parsed toml as its approval file and
// marks the workspace lock held, the way a started run is by the time a request
// arrives. It fails the test if SetApprovalFile refuses.
func setAllowFile(t *testing.T, a *App, toml string) {
	t.Helper()
	a.lockHeld.Store(true)
	if err := a.SetApprovalFile(parseFile(t, toml)); err != nil {
		t.Fatalf("SetApprovalFile: %v", err)
	}
}

// fileEnv is a headless App over a throwaway git repository holding a.go, b.go,
// c.go, a Makefile and a sub folder, with the lock held and a frontend that keeps
// the App's answer, as jsonfe does.
type fileEnv struct {
	*App
	repo string
	fe   *stubFE
}

// newFileEnv builds a fileEnv. mutate edits the config before the App is built.
// No approval file is set: a test calls setAllowFile, or leaves the run without.
func newFileEnv(t *testing.T, mutate func(*config.Config)) *fileEnv {
	t.Helper()
	repo := newGitRepo(t, map[string]string{
		"a.go":     "package main\n",
		"b.go":     "package main\n",
		"c.go":     "package main\n",
		"Makefile": "all:\n",
	})
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(repo)
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	cfg.Policy.Deny = []string{"git push *"}
	if mutate != nil {
		mutate(&cfg)
	}
	e := &fileEnv{repo: repo, fe: newStubFE()}
	e.fe.keep = true
	e.App = New(ws, cfg, telemetry.Disabled())
	t.Cleanup(e.Close)
	if err := e.SetHeadless(e.fe); err != nil {
		t.Fatalf("SetHeadless: %v", err)
	}
	e.lockHeld.Store(true)
	if err := e.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}
	return e
}

// run calls run_command through the registered tool with argv in cwd.
func (e *fileEnv) run(argv []string, cwd string) agent.ToolResult {
	in := map[string]any{"argv": argv}
	if cwd != "" {
		in["cwd"] = cwd
	}
	return invokeTool(context.Background(), e.App, "run_command", in)
}

// answered returns the answers the App handed the frontend, in order.
func (e *fileEnv) answered() []event.ApprovalDecision {
	e.fe.mu.Lock()
	defer e.fe.mu.Unlock()
	return append([]event.ApprovalDecision(nil), e.fe.answers...)
}

// exists reports whether name exists under the repository.
func (e *fileEnv) exists(name string) bool {
	_, err := os.Stat(filepath.Join(e.repo, name))
	return err == nil
}

// allowAll is a file that allows the commands "touch" and "ls" with anything
// after them and every patch at level all, so only a rule outside the file's
// entries can deny.
const allowAll = "[commands]\nallow = [\"touch *\", \"ls *\", \"ls\"]\n[patches]\nlevel = \"all\"\npaths = [\"**\"]\n"

// TestAskApprovalOverrulesALoosenFrontend (10.2): a frontend that returns allow
// once for a denying answer, and one that returns session for an allowing answer,
// are both overruled. The tool is told the request was rejected, no process starts
// and no file changes.
func TestAskApprovalOverrulesALoosenFrontend(t *testing.T) {
	for _, tc := range []struct {
		name   string
		file   string // "" is a run with no file: the answer is a denial
		answer event.ApprovalVerdict
		given  event.ApprovalVerdict // what the frontend returns
	}{
		{"once for a denying answer (no file)", "", event.ApprovalDeny, event.ApprovalOnce},
		{"once for a denying file answer", "[commands]\nallow = [\"ls\"]\n", event.ApprovalDeny, event.ApprovalOnce},
		{"session for an allowing answer", "[commands]\nallow = [\"touch *\"]\n[patches]\nlevel = \"all\"\npaths = [\"**\"]\n", event.ApprovalOnce, event.ApprovalSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newFileEnv(t, nil)
			e.fe.keep = false
			e.fe.decide = func(event.ApprovalRequested) event.ApprovalDecision {
				return event.ApprovalDecision{Verdict: tc.given, Source: event.ApprovalSourceDecider}
			}
			if tc.file != "" {
				setAllowFile(t, e.App, tc.file)
			}
			res := e.run([]string{"touch", "ran.txt"}, "")
			if res.OK || !strings.Contains(res.Content, "rejected") {
				t.Errorf("command result = %+v, want a rejection", res)
			}
			if e.exists("ran.txt") {
				t.Error("a process ran for a request that was denied")
			}
			before, _ := os.ReadFile(filepath.Join(e.repo, "a.go"))
			if res := applyPatchCall(t, e.App, modifyA); res.OK {
				t.Errorf("patch result = %+v, want a rejection", res)
			}
			after, _ := os.ReadFile(filepath.Join(e.repo, "a.go"))
			if string(before) != string(after) {
				t.Error("a file changed for a patch that was denied")
			}
			for _, ans := range e.answered() {
				if got := ans.Verdict; got == event.ApprovalSession {
					t.Error("the App handed the frontend a session answer")
				}
			}
			if g := e.Grants(); len(g) != 0 {
				t.Errorf("Grants = %v, want none", g)
			}
		})
	}
}

// TestHeadlessWithoutAFileDeniesEverything (10.2): with no file set a command, a
// patch and a loop are all denied, and the answer handed to the frontend is the
// zero decision, so the frontend records its own default.
func TestHeadlessWithoutAFileDeniesEverything(t *testing.T) {
	e := newFileEnv(t, nil)
	if res := e.run([]string{"ls"}, ""); res.OK {
		t.Errorf("command ran with no file: %+v", res)
	}
	if res := applyPatchCall(t, e.App, modifyA); res.OK {
		t.Errorf("patch applied with no file: %+v", res)
	}
	te := &toolExecutor{app: e.App}
	if ok, err := te.ApproveLoop(context.Background(), agent.ToolCall{Name: "read_file"}, 3); ok || err != nil {
		t.Errorf("ApproveLoop = %v, %v, want false, nil", ok, err)
	}
	answers := e.answered()
	if len(answers) != 3 {
		t.Fatalf("frontend asked %d times, want 3", len(answers))
	}
	for i, ans := range answers {
		if ans != (event.ApprovalDecision{}) {
			t.Errorf("answer %d = %+v, want the zero decision", i, ans)
		}
	}
}

// TestFileCommandThroughTheRegisteredTool (10.2): through run_command, an allowed
// command runs, an unlisted one is rejected and starts no process, and a command a
// config deny entry matches never reaches approval.
func TestFileCommandThroughTheRegisteredTool(t *testing.T) {
	e := newFileEnv(t, nil)
	setAllowFile(t, e.App, "[commands]\nallow = [\"touch ok.txt\"]\n")

	if res := e.run([]string{"touch", "ok.txt"}, ""); !res.OK {
		t.Fatalf("allowed command failed: %+v", res)
	}
	if !e.exists("ok.txt") {
		t.Error("the allowed command did not run")
	}
	if res := e.run([]string{"touch", "no.txt"}, ""); res.OK || !strings.Contains(res.Content, "rejected") {
		t.Errorf("unlisted command result = %+v, want a rejection", res)
	}
	if e.exists("no.txt") {
		t.Error("a process started for an unlisted command")
	}
	asked := len(e.answered())
	if res := e.run([]string{"git", "push", "origin"}, ""); res.OK || !strings.Contains(res.Content, "denied by policy") {
		t.Errorf("command a deny entry matches = %+v, want a policy denial", res)
	}
	if got := len(e.answered()); got != asked {
		t.Errorf("a deny entry's command reached approval (%d asks, was %d)", got, asked)
	}
}

// TestFilePatchThroughTheRegisteredTool (10.2): an approved patch changes the
// file on disk, a denied one leaves it, and a Makefile patch at level all is
// denied by the built-in ask list.
func TestFilePatchThroughTheRegisteredTool(t *testing.T) {
	e := newFileEnv(t, nil)
	setAllowFile(t, e.App, "[patches]\nlevel = \"files\"\npaths = [\"a.go\", \"Makefile\"]\n")

	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("approved patch failed: %+v", res)
	}
	if got, _ := os.ReadFile(filepath.Join(e.repo, "a.go")); !strings.Contains(string(got), "// one") {
		t.Errorf("a.go = %q, want the patch applied", got)
	}
	if res := applyPatchCall(t, e.App, deleteB); res.OK {
		t.Errorf("a patch outside patches.paths was applied: %+v", res)
	}
	if !e.exists("b.go") {
		t.Error("b.go was deleted by a denied patch")
	}
	if res := applyPatchCall(t, e.App, modifyMakefile); res.OK {
		t.Errorf("a Makefile patch was applied: %+v", res)
	}
	if got, _ := os.ReadFile(filepath.Join(e.repo, "Makefile")); string(got) != "all:\n" {
		t.Errorf("Makefile = %q, want it untouched", got)
	}
}

// TestFileIgnoresInteractiveAutoSettings (10.2): a config that auto-approves
// patches and commands for a person (patch level all with auto paths, an allow
// entry, both require_approval flags off) does not approve anything for a file
// that allows nothing at that request.
func TestFileIgnoresInteractiveAutoSettings(t *testing.T) {
	e := newFileEnv(t, func(c *config.Config) {
		c.Policy.PatchApproval = "all"
		c.Policy.PatchAutoPaths = []string{"**"}
		c.Policy.Allow = []string{"touch *"}
		c.Policy.RequireApprovalForCommands = false
		c.Policy.RequireApprovalForPatches = false
	})
	setAllowFile(t, e.App, "[commands]\nallow = [\"ls\"]\n[patches]\nlevel = \"ask\"\n")

	if res := e.run([]string{"touch", "x.txt"}, ""); res.OK || e.exists("x.txt") {
		t.Errorf("config allow entry approved a command under a file: %+v", res)
	}
	if res := applyPatchCall(t, e.App, modifyA); res.OK {
		t.Errorf("config patch level approved a patch under a file at level ask: %+v", res)
	}
}

// TestConfigAskPathsHoldTheFilesPatches (10.2): a config ask path denies a patch
// the file would allow.
func TestConfigAskPathsHoldTheFilesPatches(t *testing.T) {
	e := newFileEnv(t, func(c *config.Config) { c.Policy.PatchAskPaths = []string{"b.go"} })
	setAllowFile(t, e.App, allowAll)
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("control: a patch no ask path holds failed: %+v", res)
	}
	if res := applyPatchCall(t, e.App, deleteB); res.OK {
		t.Errorf("a patch to a config ask path was applied: %+v", res)
	}
	if !e.exists("b.go") {
		t.Error("b.go was deleted")
	}
}

// TestLoopIsDeniedWithAFile (10.2): ApproveLoop returns false with a file loaded.
func TestLoopIsDeniedWithAFile(t *testing.T) {
	e := newFileEnv(t, nil)
	setAllowFile(t, e.App, allowAll)
	te := &toolExecutor{app: e.App}
	if ok, err := te.ApproveLoop(context.Background(), agent.ToolCall{Name: "read_file"}, 3); ok || err != nil {
		t.Errorf("ApproveLoop = %v, %v, want false, nil", ok, err)
	}
}

// TestLoopUnderAFileIsRecordedAsPolicyFile (10.2, the App's half): with a file,
// the answer handed to the frontend for a loop has the source policy-file and the
// reason "not answered by the approval file: repeated call", never the zero
// decision a run with no file hands over.
func TestLoopUnderAFileIsRecordedAsPolicyFile(t *testing.T) {
	e := newFileEnv(t, nil)
	setAllowFile(t, e.App, allowAll)
	te := &toolExecutor{app: e.App}
	te.ApproveLoop(context.Background(), agent.ToolCall{Name: "read_file"}, 3)
	answers := e.answered()
	if len(answers) != 1 {
		t.Fatalf("frontend asked %d times, want 1", len(answers))
	}
	want := event.ApprovalDecision{
		Verdict: event.ApprovalDeny,
		Source:  event.ApprovalSourcePolicyFile,
		Reason:  "not answered by the approval file: repeated call",
	}
	if answers[0] != want {
		t.Errorf("answer = %+v, want %+v", answers[0], want)
	}
}

// TestEveryOperationHasAnAnswer (10.2; m8-d9 test 30, the first half): every
// Operation value from 0 to 255 other than command, patch and commit is denied by
// the file, with the policy-file source, including OperationUnspecified, whose kind
// string reads "patch". OperationCommit has its own answer (the commit branch of
// fileAnswer, tested by TestFileAnswerCommit), so it is skipped here and its own
// rows are the control that the loop skips only what is answered.
func TestEveryOperationHasAnAnswer(t *testing.T) {
	e := newFileEnv(t, nil)
	setAllowFile(t, e.App, allowAll)
	if got := kindString(policy.OperationUnspecified); got != "patch" {
		t.Fatalf("kindString(OperationUnspecified) = %q; the test assumes it reads patch", got)
	}
	for op := 0; op < 256; op++ {
		o := policy.Operation(op)
		if o == policy.OperationCommand || o == policy.OperationPatch || o == policy.OperationCommit {
			continue
		}
		ans := e.fileAnswer(context.Background(), &approval{
			operation: o,
			argv:      []string{"ls"},
			changes:   []patch.FileChange{{Op: patch.OpModify, Path: "a.go"}},
		})
		if ans.Verdict != event.ApprovalDeny || ans.Source != event.ApprovalSourcePolicyFile || ans.Reason == "" {
			t.Fatalf("operation %d: answer = %+v, want a policy-file denial with a reason", op, ans)
		}
	}
	// The control: a command, one of the operations the loop skipped, is answered by
	// the file with an approval, so the loop's denials are not a blanket denial.
	if ans := e.fileAnswer(context.Background(), &approval{operation: policy.OperationCommand, argv: []string{"ls"}, cwd: "."}); ans.Verdict != event.ApprovalOnce {
		t.Errorf("control command answer = %+v, want an approval", ans)
	}
}

// TestFileDeniedWhenTheLockIsNotHeld (10.2): with the lock not held, a command and
// a patch the file allows are denied with the lock's reason.
func TestFileDeniedWhenTheLockIsNotHeld(t *testing.T) {
	e := newFileEnv(t, nil)
	setAllowFile(t, e.App, allowAll)
	e.lockHeld.Store(false)
	reason, forced := e.lockForcesAsk()
	if !forced {
		t.Fatal("the lock is not held but lockForcesAsk is false")
	}
	cmd := e.fileAnswer(context.Background(), &approval{operation: policy.OperationCommand, argv: []string{"ls"}, cwd: "."})
	pat := e.fileAnswer(context.Background(), &approval{operation: policy.OperationPatch, changes: []patch.FileChange{{Op: patch.OpModify, Path: "a.go"}}})
	for name, ans := range map[string]event.ApprovalDecision{"command": cmd, "patch": pat} {
		if ans.Verdict != event.ApprovalDeny || !strings.Contains(ans.Reason, reason) {
			t.Errorf("%s answer = %+v, want a denial carrying %q", name, ans, reason)
		}
	}
	// And the same requests are approved with the lock held.
	e.lockHeld.Store(true)
	if ans := e.fileAnswer(context.Background(), &approval{operation: policy.OperationCommand, argv: []string{"ls"}, cwd: "."}); ans.Verdict != event.ApprovalOnce {
		t.Errorf("control: command answer with the lock held = %+v", ans)
	}
}

// strict puts an agent profile with the given preset in force on a, the way
// SetAgent does after its checks.
func strict(a *App, preset string) {
	p := &agent.Profile{Name: preset, Policy: preset}
	a.mu.Lock()
	a.profile = p
	a.mu.Unlock()
	a.applyPolicyFor(p)
}

// TestFileRefusedUnderAStrictProfile (10.2): SetApprovalFile errors under careful
// and read-only, and not under default or none; a profile that becomes strict
// after the file was set denies at decision time.
func TestFileRefusedUnderAStrictProfile(t *testing.T) {
	for _, tc := range []struct {
		name   string
		preset string
		ok     bool
	}{
		{"none", "", true},
		{"default", agent.PolicyDefault, true},
		{"careful", agent.PolicyCareful, false},
		{"read-only", agent.PolicyReadOnly, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newFileEnv(t, nil)
			e.lockHeld.Store(true)
			if tc.preset != "" {
				strict(e.App, tc.preset)
			}
			err := e.SetApprovalFile(parseFile(t, allowAll))
			if tc.ok && err != nil {
				t.Errorf("SetApprovalFile = %v, want nil", err)
			}
			if !tc.ok {
				if !errors.Is(err, ErrApprovalFileStrictAgent) {
					t.Errorf("SetApprovalFile = %v, want ErrApprovalFileStrictAgent", err)
				}
				if e.approvalFile.Load() != nil {
					t.Error("a refused call left a file set")
				}
			}
		})
	}
	t.Run("decision time", func(t *testing.T) {
		e := newFileEnv(t, nil)
		setAllowFile(t, e.App, allowAll)
		strict(e.App, agent.PolicyCareful)
		ans := e.fileAnswer(context.Background(), &approval{operation: policy.OperationCommand, argv: []string{"ls"}, cwd: "."})
		if ans.Verdict != event.ApprovalDeny || !strings.Contains(ans.Reason, "careful") {
			t.Errorf("answer = %+v, want a denial naming the profile", ans)
		}
	})
}

// TestSetApprovalFileNeedsHeadlessAndOnce (10.2): ErrNotHeadless before
// SetHeadless, an error for nil, and an error for a second call that leaves the
// first file in place.
func TestSetApprovalFileNeedsHeadlessAndOnce(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "repo-small"))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	a := New(ws, cfg, telemetry.Disabled())
	t.Cleanup(a.Close)
	f := parseFile(t, allowAll)
	if err := a.SetApprovalFile(f); !errors.Is(err, ErrNotHeadless) {
		t.Errorf("before SetHeadless = %v, want ErrNotHeadless", err)
	}
	if a.approvalFile.Load() != nil {
		t.Error("a refused call set the file")
	}
	if err := a.SetHeadless(newStubFE()); err != nil {
		t.Fatal(err)
	}
	if err := a.SetApprovalFile(nil); err == nil {
		t.Error("SetApprovalFile(nil) = nil, want an error")
	}
	if err := a.SetApprovalFile(f); err != nil {
		t.Fatalf("first call = %v", err)
	}
	second := parseFile(t, "[commands]\nallow = [\"pwd\"]\n")
	if err := a.SetApprovalFile(second); !errors.Is(err, ErrApprovalFileSet) {
		t.Errorf("second call = %v, want ErrApprovalFileSet", err)
	}
	if a.approvalFile.Load() != f {
		t.Error("the second call replaced the first file")
	}
}

// TestTUIPathNeverConsultsTheFile (10.2): an App with no headless frontend sends
// the card and takes the user's answer, with a file forced into it that would
// deny: fileAnswer is reached only from the headless branch.
func TestTUIPathNeverConsultsTheFile(t *testing.T) {
	e := buildHKEnv(t, "ask", false, nil)
	e.approvalFile.Store(parseFile(t, "[commands]\nallow = [\"ls\"]\n")) // allows no patch
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("the user's approval was overruled by the file: %+v", res)
	}
	cards := 0
	e.mu.Lock()
	for _, m := range e.msgs {
		if _, ok := m.(tui.ApprovalRequestedMsg); ok {
			cards++
		}
	}
	e.mu.Unlock()
	if cards != 1 {
		t.Errorf("cards = %d, want the one the TUI path sends", cards)
	}
}

// TestAnswerPanicDenies (10.2): a panic inside the answer is a denial and the
// App goes on. A nil request record stands for the failure: reading it panics.
func TestAnswerPanicDenies(t *testing.T) {
	e := newFileEnv(t, nil)
	setAllowFile(t, e.App, allowAll)
	ans := e.fileAnswer(context.Background(), nil)
	if ans.Verdict != event.ApprovalDeny || ans.Source != event.ApprovalSourcePolicyFile || ans.Reason == "" {
		t.Errorf("answer after a panic = %+v, want a policy-file denial", ans)
	}
	if res := e.run([]string{"touch", "after.txt"}, ""); !res.OK {
		t.Errorf("the App did not go on after the panic: %+v", res)
	}
}

// TestNoGrantFromAFile (10.2): after a run of approvals under a file, Grants is
// empty and an approved command asks again the next time.
func TestNoGrantFromAFile(t *testing.T) {
	e := newFileEnv(t, nil)
	setAllowFile(t, e.App, allowAll)
	for i := 0; i < 3; i++ {
		if res := e.run([]string{"touch", "g.txt"}, ""); !res.OK {
			t.Fatalf("run %d: %+v", i, res)
		}
	}
	if g := e.Grants(); len(g) != 0 {
		t.Errorf("Grants = %v, want none", g)
	}
	if got := len(e.answered()); got != 3 {
		t.Errorf("approvals asked = %d, want 3 (every run asks)", got)
	}
}

// TestFileCommandCwdReachesTheDecider: the working folder the tool passes is the
// folder the decider reads relative words from, so a paths_deny glob names a
// path from the root whichever folder the command runs in.
func TestFileCommandCwdReachesTheDecider(t *testing.T) {
	e := newFileEnv(t, nil)
	if err := os.WriteFile(filepath.Join(e.repo, "sub", "secret.txt"), []byte("s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	setAllowFile(t, e.App, "paths_deny = [\"sub/secret.txt\"]\n[commands]\nallow = [\"ls *\"]\n")
	if res := e.run([]string{"ls", "secret.txt"}, "sub"); res.OK {
		t.Errorf("ls of a denied path from its folder ran: %+v", res)
	}
	if res := e.run([]string{"ls", "sub/secret.txt"}, ""); res.OK {
		t.Errorf("ls of a denied path from the root ran: %+v", res)
	}
	if res := e.run([]string{"ls", "a.go"}, ""); !res.OK {
		t.Errorf("control: ls a.go = %+v", res)
	}
}

// TestFileDenyEntriesAreTheConfigs: the one helper that feeds FileEnv.ExtraDeny
// returns the config's deny entries followed by the deny entries session_start
// hooks returned (review 7b, W1), as a copy; and the file's own decider refuses a
// command only a hook entry names, whatever the file allows.
func TestFileDenyEntriesAreTheConfigs(t *testing.T) {
	e := newFileEnv(t, func(c *config.Config) { c.Policy.Deny = []string{"git push *", "rm -rf *"} })
	if got := len(e.fileDenyEntries()); got != 2 {
		t.Errorf("fileDenyEntries = %d entries, want the config's 2", got)
	}

	e.addHookDeny(hookDenyEntries(t, "touch *")...)
	got := e.fileDenyEntries()
	if len(got) != 3 {
		t.Fatalf("fileDenyEntries = %d entries after a hook entry, want 2 config + 1 hook", len(got))
	}
	if last := got[2].String(); !strings.Contains(last, "touch") {
		t.Errorf("last entry = %q, want the hook's touch entry after the config's", last)
	}

	// A copy: changing the result changes nothing in the App, and a later
	// addHookDeny does not change a slice already handed out.
	got[0] = got[2]
	e.addHookDeny(hookDenyEntries(t, "wget *")...)
	if len(got) != 3 {
		t.Errorf("a slice handed out grew to %d entries", len(got))
	}
	if first := e.fileDenyEntries()[0].String(); !strings.Contains(first, "git push") {
		t.Errorf("first entry = %q after the caller changed its copy, want the config's git push", first)
	}

	// The decider the App builds refuses a command only the hook entry names,
	// though the file allows it.
	file := parseFile(t, allowAll)
	if ans := e.fileDecider(file).Command("", []string{"touch", "x.txt"}); ans.Allow {
		t.Errorf("a command a hook deny entry names was allowed by the file: %+v", ans)
	}
	if ans := e.fileDecider(file).Command("", []string{"ls"}); !ans.Allow {
		t.Errorf("ls denied (%s): a hook entry reached too far", ans.Reason)
	}
}

// ---- Refusals that never reach Decide (design 8.4) ----------------------------

// refusalsWanted is how many calls refusalsOf makes that are refusals.
const refusalsWanted = 6

// refusalsOf runs the refusals of section 8.4 and the calls that are not
// refusals, and returns the count after each group. The refusals: a command a
// config deny entry matches; a command whose working folder the workspace refuses
// (one that climbs out of it, and an absolute one); and a patch to a path the
// workspace refuses (a denylisted one, an absolute one, and a rename from an
// absolute one: m8-d3 review 7b, W2, where an absolute path counts like
// "../etc/hosts"). Then what is not: a patch that does not parse, a patch to a file
// that is not there, and a working folder holding a NUL byte, which is malformed
// text and not a path outside the workspace.
func refusalsOf(t *testing.T, e *fileEnv) (refused, notRefused int) {
	t.Helper()
	e.run([]string{"git", "push", "origin"}, "")
	e.run([]string{"ls"}, "../../outside")
	e.run([]string{"ls"}, "/abs/path")
	applyPatchCall(t, e.App, "--- a/.git/config\n+++ b/.git/config\n@@ -1 +1 @@\n-a\n+b\n")
	applyPatchCall(t, e.App, "--- /etc/hosts\n+++ /etc/hosts\n@@ -1 +1 @@\n-a\n+b\n")
	applyPatchCall(t, e.App, "diff --git a/x b/y\nrename from /etc/hosts\nrename to y\n")
	refused = e.RefusedApprovals()

	applyPatchCall(t, e.App, "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,3 +1,3 @@\n")
	applyPatchCall(t, e.App, "--- a/missing.go\n+++ b/missing.go\n@@ -1 +1 @@\n-a\n+b\n")
	e.run([]string{"ls"}, "a\x00b")
	return refused, e.RefusedApprovals() - refused
}

// TestRefusedApprovalsCountWithAFile (10.2): with a file, each refusal adds one to
// the count, an absolute path or working folder among them (m8-d3 review 7b, W2);
// a patch that does not parse, a missing file and a malformed working folder add
// nothing. The frontend is told through its optional Refused method.
func TestRefusedApprovalsCountWithAFile(t *testing.T) {
	e := newFileEnv(t, nil)
	setAllowFile(t, e.App, allowAll)
	refused, notRefused := refusalsOf(t, e)
	if refused != refusalsWanted {
		t.Errorf("refusals counted = %d, want %d", refused, refusalsWanted)
	}
	if notRefused != 0 {
		t.Errorf("malformed and missing paths counted %d, want 0", notRefused)
	}
}

// TestRefusedApprovalsIgnoredWithoutAFile (10.2): the same refusals in a run with
// no file count nothing, so a run keeps m8-d2's behaviour.
func TestRefusedApprovalsIgnoredWithoutAFile(t *testing.T) {
	e := newFileEnv(t, nil)
	refused, notRefused := refusalsOf(t, e)
	if refused != 0 || notRefused != 0 {
		t.Errorf("counts without a file = %d, %d, want 0, 0", refused, notRefused)
	}
}

// refusingFE is a stubFE that also takes the optional Refused report.
type refusingFE struct {
	*stubFE
	got chan string
}

// Refused records what the App reported.
func (r refusingFE) Refused(source, reason string) { r.got <- source + "|" + reason }

// TestRefusedIsReportedToAFrontendThatTakesIt: with a file, the App passes a
// refusal on to a frontend that has a Refused method, with the source "policy"
// and the kind first in the reason; without a file it passes nothing.
func TestRefusedIsReportedToAFrontendThatTakesIt(t *testing.T) {
	for _, withFile := range []bool{true, false} {
		root, err := filepath.Abs(filepath.Join("..", "..", "testdata", "repo-small"))
		if err != nil {
			t.Fatal(err)
		}
		ws, err := workspace.Detect(root)
		if err != nil {
			t.Fatal(err)
		}
		cfg := config.Defaults()
		cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
		a := New(ws, cfg, telemetry.Disabled())
		t.Cleanup(a.Close)
		fe := refusingFE{stubFE: newStubFE(), got: make(chan string, 4)}
		if err := a.SetHeadless(fe); err != nil {
			t.Fatal(err)
		}
		if withFile {
			setAllowFile(t, a, allowAll)
		}
		a.RefusedApproval("command", "command denied by policy: x")
		select {
		case got := <-fe.got:
			if !withFile || got != "policy|command: command denied by policy: x" {
				t.Errorf("withFile %v: reported %q", withFile, got)
			}
		case <-time.After(50 * time.Millisecond):
			if withFile {
				t.Error("the refusal was not reported to the frontend")
			}
		}
	}
}

// ---- The resolver (design 2.6) -------------------------------------------------

// linkEnv builds a fileEnv whose repository holds links, for the resolver tests:
// in -> sub (inside), up -> . (the root by another spelling), out -> a folder
// outside, loop1 <-> loop2 (a cycle), abs -> an absolute path outside, inabs ->
// <canonical root>/sub (an absolute target that lies inside), climb -> ../x, and a
// plain file.
func linkEnv(t *testing.T) *fileEnv {
	t.Helper()
	e := newFileEnv(t, nil)
	outside := t.TempDir()
	for name, target := range map[string]string{
		"in":    "sub",
		"up":    ".",
		"out":   outside,
		"loop1": "loop2",
		"loop2": "loop1",
		"abs":   outside,
		"inabs": filepath.Join(e.ws.CanonicalRoot, "sub"),
		"climb": "../x",
	} {
		if err := os.Symlink(target, filepath.Join(e.repo, name)); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
	}
	return e
}

// TestFileSpellingsGuarantees (design 2.6, 10.2): the resolver keeps the three
// guarantees the decider relies on. Every error is ok false (a link cycle, a link
// out, a link whose target climbs, a path the denylist refuses, an empty word); a
// link that stays inside resolves to a workspace-relative path (`up -> .` gives
// "."); every spelling is relative and slash-separated; a word that does not exist
// is a plain "does not exist" and resolves.
func TestFileSpellingsGuarantees(t *testing.T) {
	e := linkEnv(t)

	for _, tc := range []struct {
		name, cwd, word string
		want            []string // nil with ok false
		ok              bool
	}{
		{"plain file", "", "a.go", []string{"a.go"}, true},
		{"missing file is a plain does-not-exist", "", "nothing/here.go", []string{"nothing/here.go"}, true},
		{"link inside", "", "in", []string{"sub"}, true},
		{"link inside, file below it", "", "in/x.txt", []string{"sub/x.txt"}, true},
		{"the root by another spelling stays inside", "", "up", []string{"."}, true},
		{"the root by another spelling, file below", "", "up/a.go", []string{"a.go"}, true},
		{"cwd joins the word", "sub", "f.txt", []string{"f.txt", "sub/f.txt"}, true},
		{"link cycle", "", "loop1", nil, false},
		{"link cycle, below", "", "loop1/x", nil, false},
		{"link to a folder outside", "", "out", nil, false},
		{"file below a link outside", "", "out/x", nil, false},
		{"link with an absolute target outside", "", "abs", nil, false},
		// Refused too, though the target lies inside: the walk restarts at "/" and,
		// with this root two or more levels deep, its containment check refuses the
		// first folder above the root. A one-component root differs; see
		// TestFileSpellingsAbsoluteLinkOneComponentRoot. Review 7b, W3, expected
		// "sub"; the row pins what Resolve does.
		{"link with an absolute target inside", "", "inabs", nil, false},
		{"file below a link with an absolute target inside", "", "inabs/x.txt", nil, false},
		{"link whose target climbs", "", "climb", nil, false},
		{"the denylist refuses it", "", ".git/config", nil, false},
		{"the state folder", "", ".kirsch/x", nil, false},
		{"climbs by dots", "", "../x", nil, false},
		{"empty word", "", "", nil, false},
		{"absolute word", "", e.repo + "/a.go", nil, false},
		{"absolute cwd", e.repo, "a.go", nil, false},
		{"the cwd's own link out", "out", "x", nil, false},
	} {
		got, ok := e.fileSpellings(tc.cwd, tc.word)
		if ok != tc.ok {
			t.Errorf("%s: ok = %v, want %v (spellings %q)", tc.name, ok, tc.ok, got)
			continue
		}
		if !ok {
			if len(got) != 0 {
				t.Errorf("%s: a refusal returned spellings %q", tc.name, got)
			}
			continue
		}
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%s: spellings = %q, want %q", tc.name, got, tc.want)
		}
		for _, s := range got {
			if filepath.IsAbs(s) || s == ".." || strings.HasPrefix(s, "../") || strings.Contains(s, `\`) {
				t.Errorf("%s: spelling %q is not relative and slash-separated", tc.name, s)
			}
		}
	}
	// A nil workspace passes nothing.
	if got, ok := (&App{}).fileSpellings("", "a.go"); ok || got != nil {
		t.Errorf("no workspace: %q, %v", got, ok)
	}
}

// TestFileSpellingsAbsoluteLinkOneComponentRoot pins the other half of the
// `inabs` guarantee (review 7 W-1). With a canonical root one component deep
// (/workspace in a container) the walk of an absolute link target starts with the
// root itself, which is contained, so a link to a place inside the root resolves,
// while a link to a place outside it is still refused. A real one-component folder
// cannot be made without privileges, so the test uses /tmp as the root where it is
// its own canonical path (Linux) and skips elsewhere (macOS, where /tmp is a link).
func TestFileSpellingsAbsoluteLinkOneComponentRoot(t *testing.T) {
	ws, err := workspace.Detect("/tmp")
	if err != nil || ws.CanonicalRoot != "/tmp" {
		t.Skipf("/tmp is not a one-component canonical root here (%v)", err)
	}
	dir, err := os.MkdirTemp("/tmp", "kirsch-onecomp-")
	if err != nil {
		t.Skipf("cannot write under /tmp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"inabs": filepath.Join(dir, "sub"),
		"abs":   "/usr", // a one-component folder that is not the root
	} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
	}
	base := filepath.Base(dir)
	a := &App{ws: ws}

	got, ok := a.fileSpellings("", base+"/inabs")
	if !ok || strings.Join(got, "|") != base+"/sub" {
		t.Errorf("absolute link inside a one-component root: %q, %v, want [%s/sub] true", got, ok, base)
	}
	if got, ok := a.fileSpellings("", base+"/abs"); ok {
		t.Errorf("absolute link outside a one-component root: %q, true, want false", got)
	}
}

// TestFileDeniesAPathReachedThroughALink: end to end, through the decider, a
// command whose word reaches a paths_deny path through a link that stays inside
// the workspace is denied, and one that reaches outside is denied as unplaceable.
func TestFileDeniesAPathReachedThroughALink(t *testing.T) {
	e := linkEnv(t)
	if err := os.WriteFile(filepath.Join(e.repo, "sub", "secret.txt"), []byte("s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	setAllowFile(t, e.App, "paths_deny = [\"sub/secret.txt\"]\n[commands]\nallow = [\"ls *\"]\n")
	for _, word := range []string{"in/secret.txt", "up/sub/secret.txt", "out/secret.txt", "loop1"} {
		ans := e.fileAnswer(context.Background(), &approval{operation: policy.OperationCommand, argv: []string{"ls", word}, cwd: "."})
		if ans.Verdict != event.ApprovalDeny {
			t.Errorf("ls %s: answer = %+v, want a denial", word, ans)
		}
	}
	if ans := e.fileAnswer(context.Background(), &approval{operation: policy.OperationCommand, argv: []string{"ls", "a.go"}, cwd: "."}); ans.Verdict != event.ApprovalOnce {
		t.Errorf("control: ls a.go = %+v", ans)
	}
}

// TestFilePatchBounds (S1 of review 5-s, design 2.6; S2 of review 7b): a patch
// past the file cap or the path-length cap is denied before any disk is read, and
// a patch at the caps is decided as usual. "Before any disk is read" is proved by
// a seam that counts the calls to describePatch, the step that reads the disk: a
// capped patch makes none, and the controls make one.
func TestFilePatchBounds(t *testing.T) {
	e := newFileEnv(t, nil)
	f := parseFile(t, allowAll)
	described := 0
	e.describePatchHook = func() { described++ }
	wantNoDisk := func(label string) {
		t.Helper()
		if described != 0 {
			t.Errorf("%s: describePatch was called %d times, want none for a capped patch", label, described)
		}
	}

	many := make([]patch.FileChange, filePatchMaxFiles+1)
	for i := range many {
		many[i] = patch.FileChange{Op: patch.OpModify, Path: "a.go"}
	}
	if ans := e.filePatch(f, many); ans.Allow || !strings.Contains(ans.Reason, "more than 256 files") {
		t.Errorf("a patch of %d files = %+v, want the file cap", len(many), ans)
	}
	wantNoDisk("too many files")
	long := strings.Repeat("a", filePatchMaxPathBytes+1)
	for name, c := range map[string]patch.FileChange{
		"path":     {Op: patch.OpModify, Path: long},
		"old path": {Op: patch.OpRename, Path: "x.go", OldPath: long},
	} {
		if ans := e.filePatch(f, []patch.FileChange{c}); ans.Allow || !strings.Contains(ans.Reason, "longer than 4096 bytes") {
			t.Errorf("a long %s = %+v, want the length cap", name, ans)
		}
		wantNoDisk("a long " + name)
	}
	// At the caps the patch is decided, not capped: one file is approved, and the
	// seam shows the disk step was reached.
	if ans := e.filePatch(f, []patch.FileChange{{Op: patch.OpModify, Path: "a.go"}}); !ans.Allow {
		t.Errorf("control: one file = %+v, want an approval", ans)
	}
	if described != 1 {
		t.Errorf("control: describePatch was called %d times for an uncapped patch, want 1 (the seam is not wired)", described)
	}
	atCap := make([]patch.FileChange, filePatchMaxFiles)
	for i := range atCap {
		atCap[i] = patch.FileChange{Op: patch.OpModify, Path: "a.go"}
	}
	if ans := e.filePatch(f, atCap); strings.Contains(ans.Reason, "more than") {
		t.Errorf("a patch of exactly %d files was capped: %+v", filePatchMaxFiles, ans)
	}
	if described != 2 {
		t.Errorf("a patch of exactly %d files: describePatch called %d times in all, want 2", filePatchMaxFiles, described)
	}
}

// TestFileCommitBounds (m8-d9 review 5b W2, design 5.3): a commit with a nil
// payload, with more files than filePatchMaxFiles, or with a path longer than
// filePatchMaxPathBytes is denied by fileCommit with its fixed reason, before the
// decider reads any of it; a commit exactly at both caps is not capped and reaches
// the decider (which denies it here for another reason, as this run made no
// worktree), so each cap is pinned at its edge.
func TestFileCommitBounds(t *testing.T) {
	e := newFileEnv(t, nil)
	f := parseFile(t, "commit = \"allow\"\n"+allowAll)
	proposal := func(paths ...string) *tool.CommitProposal {
		c := &tool.CommitProposal{Branch: "kirsch/x"}
		for _, p := range paths {
			c.Files = append(c.Files, tool.CommitFile{Path: p, Status: "M"})
		}
		return c
	}

	if ans := e.fileCommit(f, nil); ans.Allow || !strings.Contains(ans.Reason, "carries no commit") {
		t.Errorf("a nil payload = %+v, want the no-commit denial", ans)
	}
	many := make([]string, filePatchMaxFiles+1)
	for i := range many {
		many[i] = "a.go"
	}
	if ans := e.fileCommit(f, proposal(many...)); ans.Allow || !strings.Contains(ans.Reason, "more than 256 files") {
		t.Errorf("a commit of %d files = %+v, want the file cap", len(many), ans)
	}
	// At the cap the decider is reached, and it denies for the worktree reason, which
	// pins that the answer is the decider's and not a cap's (review 5b-p S-1).
	const worktreeReason = "applies only to a run that created its own --worktree"
	if ans := e.fileCommit(f, proposal(many[:filePatchMaxFiles]...)); ans.Allow || strings.Contains(ans.Reason, "more than") || !strings.Contains(ans.Reason, worktreeReason) {
		t.Errorf("a commit of exactly %d files = %+v, want the worktree denial and no cap", filePatchMaxFiles, ans)
	}
	long := strings.Repeat("a", filePatchMaxPathBytes+1)
	if ans := e.fileCommit(f, proposal("a.go", long)); ans.Allow || !strings.Contains(ans.Reason, "longer than 4096 bytes") {
		t.Errorf("a long path = %+v, want the length cap", ans)
	}
	if ans := e.fileCommit(f, proposal(long[:filePatchMaxPathBytes])); ans.Allow || strings.Contains(ans.Reason, "longer than") || !strings.Contains(ans.Reason, worktreeReason) {
		t.Errorf("a path of exactly %d bytes = %+v, want the worktree denial and no cap", filePatchMaxPathBytes, ans)
	}
}
