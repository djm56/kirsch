package app

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// The diffs the patch-level tests apply. Each is a unified diff as a model would
// send it to apply_patch.
const (
	// modifyA changes a.go by one added line.
	modifyA = "--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n package main\n+// one\n"
	// createNew creates new.go.
	createNew = "--- /dev/null\n+++ b/new.go\n@@ -0,0 +1 @@\n+package main\n"
	// deleteB deletes b.go.
	deleteB = "--- a/b.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-package main\n"
	// renameC renames c.go to e.go.
	renameC = "diff --git a/c.go b/e.go\nrename from c.go\nrename to e.go\n"
	// modifyMakefile changes the Makefile, which is on the built-in ask list.
	modifyMakefile = "--- a/Makefile\n+++ b/Makefile\n@@ -1 +1,2 @@\n all:\n+\techo hi\n"
)

// patchEnv is an App over a throwaway git repository, with every approval
// card it is sent recorded and answered "once", the way a user pressing y would.
type patchEnv struct {
	*App
	repo string

	mu    sync.Mutex
	cards []tui.ApprovalRequestedMsg
	msgs  []any
}

// newPatchEnv builds a patchEnv whose configured level is level. The repository
// holds a.go, b.go, c.go, a Makefile and sub/x.go.
func newPatchEnv(t *testing.T, level string) *patchEnv {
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
	cfg.Policy.PatchApproval = level
	e := &patchEnv{repo: repo}
	e.App = New(ws, cfg, telemetry.Disabled())
	t.Cleanup(e.Close)
	e.sendFn = func(msg any) {
		e.mu.Lock()
		e.msgs = append(e.msgs, msg)
		e.mu.Unlock()
		if req, ok := msg.(tui.ApprovalRequestedMsg); ok {
			e.mu.Lock()
			e.cards = append(e.cards, req)
			e.mu.Unlock()
			e.Resolve(req.ID, ApprovalOutcomeOnce)
		}
	}
	return e
}

// cardCount is how many approval cards have been shown so far.
func (e *patchEnv) cardCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.cards)
}

// lastCard returns the newest approval card, failing the test when none was shown.
func (e *patchEnv) lastCard(t *testing.T) tui.ApprovalRequestedMsg {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.cards) == 0 {
		t.Fatal("no approval card was shown")
	}
	return e.cards[len(e.cards)-1]
}

// patchLevelMsgs returns the PatchLevelChangedMsg levels sent so far.
func (e *patchEnv) patchLevelMsgs() []string {
	e.waitOutbox()
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, m := range e.msgs {
		if p, ok := m.(tui.PatchLevelChangedMsg); ok {
			out = append(out, p.Level)
		}
	}
	return out
}

// waitOutbox lets the outbox goroutine deliver what has been queued. There is no
// call that flushes it, so it polls, for up to two seconds, until a
// PatchLevelChangedMsg has arrived. A test that expects none waits the whole time.
func (e *patchEnv) waitOutbox() {
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		e.mu.Lock()
		for _, m := range e.msgs {
			if _, ok := m.(tui.PatchLevelChangedMsg); ok {
				e.mu.Unlock()
				return
			}
		}
		e.mu.Unlock()
	}
}

// patchRequestFor is the approval request for a one-line modify of rel, the shape
// apply_patch hands RequestToolApproval after it has parsed and dry-run a patch.
func patchRequestFor(rel string) tool.ApprovalRequest {
	return tool.ApprovalRequest{
		Operation: policy.OperationPatch,
		Changes: []patch.FileChange{{
			Op:   patch.OpModify,
			Path: rel,
			Hunks: []patch.Hunk{{Lines: []patch.HunkLine{
				{Prefix: '+', Content: "// x"},
			}}},
		}},
	}
}

// exists reports whether name is in the repository.
func (e *patchEnv) exists(name string) bool {
	_, err := os.Lstat(filepath.Join(e.repo, name))
	return err == nil
}

// TestPatchLevelEditsAppliesAModifyWithNoCardAndAsksForACreate is the end-to-end
// test, through toolExecutor.Invoke, the agent loop's entry point. At edits a
// modify of an existing file applies with no card, and the result says which level
// approved it; a create shows a card, and applies once it is answered.
func TestPatchLevelEditsAppliesAModifyWithNoCardAndAsksForACreate(t *testing.T) {
	e := newPatchEnv(t, "edits")

	res := applyPatchCall(t, e.App, modifyA)
	if !res.OK {
		t.Fatalf("modify failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 0 {
		t.Fatalf("a modify at edits showed %d cards, want none", n)
	}
	if want := "auto-approved by patch level edits"; !strings.Contains(res.Content, want) {
		t.Errorf("result %q does not say %q", res.Content, want)
	}
	if got, _ := os.ReadFile(filepath.Join(e.repo, "a.go")); !strings.Contains(string(got), "// one") {
		t.Errorf("a.go = %q, the modify was not applied", got)
	}

	res = applyPatchCall(t, e.App, createNew)
	if !res.OK {
		t.Fatalf("create failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 1 {
		t.Fatalf("a create at edits showed %d cards, want 1", n)
	}
	if strings.Contains(res.Content, "auto-approved") {
		t.Errorf("a create answered by the user says %q", res.Content)
	}
	if !e.exists("new.go") {
		t.Error("new.go was not created after the card was answered")
	}
}

// TestM6D19AcceptanceEditsAskAndAllRefusals is the first box of m6-d19 in
// milestone-6.md. patch_approval = "edits" applies a patch to an existing file
// without asking and asks for a new file, a delete and a rename; a patch to
// .kirsch/ or a denylisted path is refused at all; /patches all shows in the
// status bar and /status and is gone after a restart. The entry points are
// toolExecutor.Invoke for the patches and SetPatchLevel, ActiveModelInfo and
// StatusInfo for the level; the restart is a fresh App over the same config.
func TestM6D19AcceptanceEditsAskAndAllRefusals(t *testing.T) {
	e := newPatchEnv(t, "edits")
	for _, tc := range []struct {
		name, diff string
		asks       bool
	}{
		{"existing file", modifyA, false},
		{"new file", createNew, true},
		{"delete", deleteB, true},
		{"rename", renameC, true},
	} {
		before := e.cardCount()
		if res := applyPatchCall(t, e.App, tc.diff); !res.OK {
			t.Fatalf("%s: patch failed: %s", tc.name, res.Content)
		}
		if asked := e.cardCount() == before+1; asked != tc.asks {
			t.Errorf("%s at edits: card shown = %v, want %v", tc.name, asked, tc.asks)
		}
	}

	if err := e.SetPatchLevel("all"); err != nil {
		t.Fatalf("SetPatchLevel(all): %v", err)
	}
	for name, diff := range map[string]string{
		".kirsch":  "--- /dev/null\n+++ b/.kirsch/config.toml\n@@ -0,0 +1 @@\n+x\n",
		"denylist": "--- /dev/null\n+++ b/.env\n@@ -0,0 +1 @@\n+K=1\n",
	} {
		before := e.cardCount()
		if res := applyPatchCall(t, e.App, diff); res.OK {
			t.Errorf("%s at all: the patch was applied", name)
		}
		if e.cardCount() != before {
			t.Errorf("%s at all: a card was shown for a refused patch", name)
		}
	}
	if got := e.ActiveModelInfo().Patches; got != "all" {
		t.Errorf("status bar level after /patches all = %q, want all", got)
	}
	if got := e.StatusInfo(func(string) string { return "" }).Patches; !strings.Contains(got, "patches all") {
		t.Errorf("/status part after /patches all = %q, want it to name all", got)
	}

	ws, err := workspace.Detect(e.repo)
	if err != nil {
		t.Fatal(err)
	}
	restarted := New(ws, e.cfg, telemetry.Disabled())
	t.Cleanup(restarted.Close)
	if got := restarted.ActiveModelInfo().Patches; got != "edits" {
		t.Errorf("status bar level after a restart = %q, want the configured edits", got)
	}
}

// TestPatchLevelAskShowsACardForEveryPatch: ask behaves as it did before levels.
func TestPatchLevelAskShowsACardForEveryPatch(t *testing.T) {
	e := newPatchEnv(t, "ask")
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("modify failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 1 {
		t.Errorf("cards at ask = %d, want 1", n)
	}
}

// TestPatchLevelsByOperation applies one patch of each kind at each level and
// checks whether a card was shown: the table of amendment 119 (1).
func TestPatchLevelsByOperation(t *testing.T) {
	cases := []struct {
		level string
		diff  string
		name  string
		asks  bool
	}{
		{"ask", modifyA, "modify", true},
		{"edits", modifyA, "modify", false},
		{"edits", createNew, "create", true},
		{"edits", deleteB, "delete", true},
		{"edits", renameC, "rename", true},
		{"files", modifyA, "modify", false},
		{"files", createNew, "create", false},
		{"files", deleteB, "delete", true},
		{"files", renameC, "rename", true},
		{"all", modifyA, "modify", false},
		{"all", createNew, "create", false},
		{"all", deleteB, "delete", false},
		{"all", renameC, "rename", false},
	}
	for _, tc := range cases {
		t.Run(tc.level+"/"+tc.name, func(t *testing.T) {
			e := newPatchEnv(t, tc.level)
			if res := applyPatchCall(t, e.App, tc.diff); !res.OK {
				t.Fatalf("patch failed: %s", res.Content)
			}
			if asked := e.cardCount() == 1; asked != tc.asks {
				t.Errorf("card shown = %v, want %v", asked, tc.asks)
			}
		})
	}
}

// TestPatchBuildFilesAskAtEveryLevel: the built-in ask list holds at all.
func TestPatchBuildFilesAskAtEveryLevel(t *testing.T) {
	e := newPatchEnv(t, "all")
	if res := applyPatchCall(t, e.App, modifyMakefile); !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 1 {
		t.Errorf("cards for a Makefile at all = %d, want 1", n)
	}
}

// TestApplyPatchNeverOffersSessionApproval: the card for a patch never shows the
// a key, at any level and for any kind of patch. Each case is one that asks.
func TestApplyPatchNeverOffersSessionApproval(t *testing.T) {
	for _, level := range []string{"ask", "edits", "files", "all"} {
		t.Run(level, func(t *testing.T) {
			e := newPatchEnv(t, level)
			// The Makefile asks at every level, so a card is always shown.
			if res := applyPatchCall(t, e.App, modifyMakefile); !res.OK {
				t.Fatalf("patch failed: %s", res.Content)
			}
			if card := e.lastCard(t); card.CanApproveForSession {
				t.Errorf("the card offers a session approval at %s: %+v", level, card)
			}
		})
	}
}

// TestPatchLevelAllRefusesDenylistAndKirschPathsWithNoCard: at all, a patch to a
// denylisted path or to .kirsch/ is refused before approval, so no card is shown
// and nothing is written.
func TestPatchLevelAllRefusesDenylistAndKirschPathsWithNoCard(t *testing.T) {
	cases := map[string]string{
		"env file":    "--- /dev/null\n+++ b/.env\n@@ -0,0 +1 @@\n+KEY=1\n",
		"pem file":    "--- /dev/null\n+++ b/server.pem\n@@ -0,0 +1 @@\n+x\n",
		".kirsch dir": "--- /dev/null\n+++ b/.kirsch/config.toml\n@@ -0,0 +1 @@\n+x\n",
		".git dir":    "--- /dev/null\n+++ b/.git/hooks/pre-commit\n@@ -0,0 +1 @@\n+x\n",
	}
	for name, diff := range cases {
		t.Run(name, func(t *testing.T) {
			e := newPatchEnv(t, "all")
			res := applyPatchCall(t, e.App, diff)
			if res.OK {
				t.Fatalf("the patch was applied at all: %s", res.Content)
			}
			if n := e.cardCount(); n != 0 {
				t.Errorf("a refused patch showed %d cards, want none", n)
			}
			if strings.Contains(res.Content, "auto-approved") {
				t.Errorf("a refused patch says it was auto-approved: %q", res.Content)
			}
		})
	}
}

// TestPatchSecondInstanceAsksAtEveryLevel: with the lock held elsewhere every
// patch asks whatever the configured level or /patches says, and /patches reports
// why.
func TestPatchSecondInstanceAsksAtEveryLevel(t *testing.T) {
	e := newPatchEnv(t, "all")
	e.SetConcurrentInstance(true)
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 1 {
		t.Errorf("cards at all in a second instance = %d, want 1", n)
	}
	if err := e.SetPatchLevel("files"); err != nil {
		t.Fatalf("SetPatchLevel: %v", err)
	}
	if res := applyPatchCall(t, e.App, createNew); !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 2 {
		t.Errorf("cards after /patches files in a second instance = %d, want 2", n)
	}
	info := e.PatchLevelInfo()
	if info.Session != "files" || info.Effective != "ask" || info.Reason == "" {
		t.Errorf("PatchLevelInfo = %+v, want session files, effective ask and a reason", info)
	}
}

// strictProfile puts a careful agent profile in force on e, the way SetAgent
// does after its checks: the profile is stored and the policy rebuilt for it.
func (e *patchEnv) strictProfile() {
	p := &agent.Profile{Name: "careful", Policy: agent.PolicyCareful}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.App.mu.Lock()
	e.profile = p
	e.App.mu.Unlock()
	e.applyPolicyFor(p)
}

// TestPatchStricterProfileAlwaysAsksAndRefusesPatchesCommand: under a careful
// profile every patch asks, though the configured level is all, and /patches is
// refused with an error naming the profile.
func TestPatchStricterProfileAlwaysAsksAndRefusesPatchesCommand(t *testing.T) {
	e := newPatchEnv(t, "all")
	e.strictProfile()
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 1 {
		t.Errorf("cards under a careful profile at all = %d, want 1", n)
	}
	err := e.SetPatchLevel("all")
	if err == nil || !strings.Contains(err.Error(), "careful") {
		t.Errorf("SetPatchLevel under a careful profile = %v, want an error naming the profile", err)
	}
	if info := e.PatchLevelInfo(); info.Effective != "ask" || info.Reason == "" {
		t.Errorf("PatchLevelInfo under a careful profile = %+v, want ask with a reason", info)
	}
}

// TestSetPatchLevelRefusedWhileBusy: a running turn or a held session operation
// refuses the change, and the level stays.
func TestSetPatchLevelRefusedWhileBusy(t *testing.T) {
	e := newPatchEnv(t, "ask")

	e.opMu.Lock()
	err := e.SetPatchLevel("all")
	e.opMu.Unlock()
	if err != ErrPatchLevelBusy {
		t.Errorf("SetPatchLevel with opMu held = %v, want ErrPatchLevelBusy", err)
	}

	e.App.mu.Lock()
	e.turnsLive = 1
	e.App.mu.Unlock()
	err = e.SetPatchLevel("all")
	e.App.mu.Lock()
	e.turnsLive = 0
	e.App.mu.Unlock()
	if err != ErrPatchLevelBusy {
		t.Errorf("SetPatchLevel with a turn live = %v, want ErrPatchLevelBusy", err)
	}
	if got := e.PatchLevelInfo().Session; got != "ask" {
		t.Errorf("level after refused changes = %q, want ask", got)
	}

	e.App.mu.Lock()
	e.compacting = true
	e.App.mu.Unlock()
	err = e.SetPatchLevel("all")
	e.App.mu.Lock()
	e.compacting = false
	e.App.mu.Unlock()
	if err != ErrPatchLevelBusy {
		t.Errorf("SetPatchLevel while compacting = %v, want ErrPatchLevelBusy", err)
	}

	if err := e.SetPatchLevel("all"); err != nil {
		t.Errorf("SetPatchLevel when idle = %v, want nil (control)", err)
	}
}

// TestSetPatchLevelRejectsUnknownNames: a value that is not one of the four names
// is an error that lists them, and changes nothing.
func TestSetPatchLevelRejectsUnknownNames(t *testing.T) {
	e := newPatchEnv(t, "edits")
	for _, name := range []string{"", "ALL", "everything", "edits "} {
		err := e.SetPatchLevel(name)
		if err == nil || !strings.Contains(err.Error(), "ask, edits, files and all") {
			t.Errorf("SetPatchLevel(%q) = %v, want an error listing the levels", name, err)
		}
	}
	if got := e.PatchLevelInfo().Session; got != "edits" {
		t.Errorf("level after bad names = %q, want edits", got)
	}
}

// TestSetPatchLevelIsSessionOnly: /patches changes the session's level, can raise
// it above the configured one, tells the status bar, and never touches the config.
func TestSetPatchLevelIsSessionOnly(t *testing.T) {
	e := newPatchEnv(t, "edits")
	before := e.cfg.Policy

	if err := e.SetPatchLevel("all"); err != nil {
		t.Fatalf("SetPatchLevel: %v", err)
	}
	info := e.PatchLevelInfo()
	if info.Session != "all" || info.Configured != "edits" || info.Effective != "all" {
		t.Errorf("PatchLevelInfo = %+v, want session all, configured edits, effective all", info)
	}
	if got := e.cfg.Policy.PatchApproval; got != before.PatchApproval {
		t.Errorf("config PatchApproval = %q after /patches, want %q", got, before.PatchApproval)
	}
	if got := e.StatusInfo(func(string) string { return "" }).Patches; !strings.Contains(got, "patches all") || !strings.Contains(got, "configured edits") {
		t.Errorf("/status part = %q, want the level and the configured one", got)
	}
	if got := e.ActiveModelInfo().Patches; got != "all" {
		t.Errorf("status bar level = %q, want all", got)
	}
	if got := e.patchLevelMsgs(); len(got) != 1 || got[0] != "all" {
		t.Errorf("PatchLevelChangedMsg levels = %q, want [all]", got)
	}
}

// TestPatchLevelIsNotPersistedAcrossNewSessionsOrRestarts: /new goes back to the
// configured level, and so does a fresh App over the same config (a restart, or a
// resume: both start at the configured level, since the session file never holds
// the level).
func TestPatchLevelIsNotPersistedAcrossNewSessionsOrRestarts(t *testing.T) {
	e := newPatchEnv(t, "edits")
	if err := e.SetPatchLevel("all"); err != nil {
		t.Fatalf("SetPatchLevel: %v", err)
	}
	if err := e.NewSession(func(string) string { return "" }); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if got := e.PatchLevelInfo().Session; got != "edits" {
		t.Errorf("level after /new = %q, want the configured edits", got)
	}
	if res := applyPatchCall(t, e.App, createNew); !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 1 {
		t.Errorf("a create after /new asked %d times, want 1 (the level is back at edits)", n)
	}

	ws, err := workspace.Detect(e.repo)
	if err != nil {
		t.Fatal(err)
	}
	restarted := New(ws, e.cfg, telemetry.Disabled())
	t.Cleanup(restarted.Close)
	if got := restarted.PatchLevelInfo().Session; got != "edits" {
		t.Errorf("level of a fresh App = %q, want edits", got)
	}
}

// TestPatchThroughASymlinkIsDecidedByTheTarget: a symlink inside the workspace
// that points at a file on the ask list does not carry a patch past the list. The
// patch names link.txt, and the canonical path is Makefile.
func TestPatchThroughASymlinkIsDecidedByTheTarget(t *testing.T) {
	e := newPatchEnv(t, "all")
	if err := os.Symlink("Makefile", filepath.Join(e.repo, "link.txt")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	diff := "--- a/link.txt\n+++ b/link.txt\n@@ -1 +1,2 @@\n all:\n+\techo hi\n"
	res := applyPatchCall(t, e.App, diff)
	if !res.OK {
		t.Fatalf("patch through the symlink failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 1 {
		t.Errorf("cards for a patch through a symlink to the Makefile = %d, want 1", n)
	}
}

// TestPatchAutoApprovalIsLogged: the auto-approval note is in the tool result the
// session log records, and only there for a patch the level approved.
func TestPatchAutoApprovalIsLogged(t *testing.T) {
	e := newPatchEnv(t, "files")
	res := applyPatchCall(t, e.App, createNew)
	if !res.OK {
		t.Fatalf("create failed: %s", res.Content)
	}
	if !strings.HasSuffix(res.Content, "(auto-approved by patch level files)") {
		t.Errorf("result %q does not end with the auto-approval note", res.Content)
	}
}

// TestDecidePatchAsksWhenAPathCannotBeResolved: a request whose path cannot be
// resolved is never auto-approved. The control is the same request with a path
// that resolves.
func TestDecidePatchAsksWhenAPathCannotBeResolved(t *testing.T) {
	e := newPatchEnv(t, "all")
	auto, _ := e.decidePatch(patchRequestFor("a.go"))
	if !auto {
		t.Fatal("a plain modify at all was not auto-approved (control)")
	}
	auto, _ = e.decidePatch(patchRequestFor("../outside.go"))
	if auto {
		t.Error("a path outside the workspace was auto-approved")
	}
}
