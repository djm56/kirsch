package app

import (
	"context"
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
	// A patch is checkpointed before it is applied (m8-d6), and the checkpoint
	// needs an open session file: a real run always has one by the time a tool
	// runs. Opened before sendFn is set, so no message of it is recorded.
	if err := e.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}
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

// holdLock makes e hold the workspace lock through the real AcquireLock, on the
// env's own temporary storage directory. A level above ask applies only to an
// instance that holds the lock, so a test that expects auto-approval opts in here
// (or through newHeldPatchEnv). The level message AcquireLock sends is dropped, so
// a test that counts PatchLevelChangedMsg sees only its own.
func (e *patchEnv) holdLock(t *testing.T) {
	t.Helper()
	if err := e.AcquireLock(); err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	if e.lock == nil {
		t.Fatal("setup: AcquireLock left no lock held")
	}
	if e.patchLevel.Load() != policy.PatchAsk {
		e.waitOutbox()
		e.mu.Lock()
		e.msgs = nil
		e.mu.Unlock()
	}
}

// newHeldPatchEnv is newPatchEnv for an instance that holds the workspace lock.
func newHeldPatchEnv(t *testing.T, level string) *patchEnv {
	t.Helper()
	e := newPatchEnv(t, level)
	e.holdLock(t)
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
	e := newHeldPatchEnv(t, "edits")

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
	e := newHeldPatchEnv(t, "edits")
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
	// The restarted App has not taken the lock (e still holds it), so what it
	// shows in force is ask; its session level is the configured one.
	if got := restarted.PatchLevelInfo().Session; got != "edits" {
		t.Errorf("session level after a restart = %q, want the configured edits", got)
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
			e := newHeldPatchEnv(t, tc.level)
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
	e := newHeldPatchEnv(t, "all")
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
			e := newHeldPatchEnv(t, level)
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
			e := newHeldPatchEnv(t, "all")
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
	e := newHeldPatchEnv(t, "all")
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
	e := newHeldPatchEnv(t, "all")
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
	e := newHeldPatchEnv(t, "edits")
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
	e := newHeldPatchEnv(t, "edits")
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
	e := newHeldPatchEnv(t, "all")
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
	e := newHeldPatchEnv(t, "files")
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
	e := newHeldPatchEnv(t, "all")
	auto, _ := e.decidePatch(context.Background(), patchRequestFor("a.go"))
	if !auto {
		t.Fatal("a plain modify at all was not auto-approved (control)")
	}
	auto, _ = e.decidePatch(context.Background(), patchRequestFor("../outside.go"))
	if auto {
		t.Error("a path outside the workspace was auto-approved")
	}
}

// writeLines writes name in the repository with n lines.
func (e *patchEnv) writeLines(t *testing.T, name string, n int) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.repo, name), []byte(strings.Repeat("x := 1\n", n)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// changeRequest is an approval request for one parsed change.
func changeRequest(c patch.FileChange) tool.ApprovalRequest {
	return tool.ApprovalRequest{Operation: policy.OperationPatch, Changes: []patch.FileChange{c}}
}

// TestPatchDeleteCountsTheWholeFileAgainstTheLineCap is the reader for C1. Entry
// point toolExecutor.Invoke at level all, whose default cap is 200 lines. A delete
// removes the whole file whatever its hunks say, so a 500-line file asks whether
// the patch carries no hunk or one `-` line, while a 3-line file is auto-approved
// (the control, so the asks are the cap and not the delete).
func TestPatchDeleteCountsTheWholeFileAgainstTheLineCap(t *testing.T) {
	cases := []struct {
		name  string
		lines int
		diff  string
		asks  bool
	}{
		{"500 lines, no hunk", 500, "diff --git a/big.go b/big.go\ndeleted file mode 100644\n", true},
		{"500 lines, one-line hunk", 500, "--- a/big.go\n+++ /dev/null\n@@ -1 +0,0 @@\n-x := 1\n", true},
		{"3 lines, full hunk", 3, "--- a/big.go\n+++ /dev/null\n@@ -1,3 +0,0 @@\n-x := 1\n-x := 1\n-x := 1\n", false},
		{"3 lines, no hunk", 3, "diff --git a/big.go b/big.go\ndeleted file mode 100644\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newHeldPatchEnv(t, "all")
			e.writeLines(t, "big.go", tc.lines)
			res := applyPatchCall(t, e.App, tc.diff)
			if !res.OK {
				t.Fatalf("delete failed: %s", res.Content)
			}
			if asked := e.cardCount() == 1; asked != tc.asks {
				t.Errorf("card shown = %v, want %v", asked, tc.asks)
			}
			if e.exists("big.go") {
				t.Error("big.go still exists after the delete was answered")
			}
		})
	}
}

// TestDecidePatchCountsDeleteAndRenameLinesFromDisk: entry point decidePatch at
// level all. The lines of a delete are the file's own; a rename counts its hunk
// lines and the lines of a file it replaces; and a target that cannot be counted
// (missing, a directory, binary, over the size bound, unreadable) asks. A 3-line
// delete is the control.
func TestDecidePatchCountsDeleteAndRenameLinesFromDisk(t *testing.T) {
	e := newHeldPatchEnv(t, "all")
	e.writeLines(t, "big.go", 500)
	e.writeLines(t, "small.go", 3)
	if err := os.WriteFile(filepath.Join(e.repo, "blob.bin"), []byte("a\x00b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	huge := make([]byte, maxCountedFileBytes+1)
	for i := range huge {
		huge[i] = '\n'
	}
	if err := os.WriteFile(filepath.Join(e.repo, "huge.txt"), huge, 0o644); err != nil {
		t.Fatal(err)
	}
	var plus201 []patch.HunkLine
	for range 201 {
		plus201 = append(plus201, patch.HunkLine{Prefix: '+', Content: "x"})
	}

	cases := []struct {
		name string
		c    patch.FileChange
		auto bool
	}{
		{"delete 3-line file", patch.FileChange{Op: patch.OpDelete, Path: "small.go"}, true},
		{"delete 500-line file, no hunk", patch.FileChange{Op: patch.OpDelete, Path: "big.go"}, false},
		{"delete 500-line file, one-line hunk", patch.FileChange{
			Op: patch.OpDelete, Path: "big.go",
			Hunks: []patch.Hunk{{Lines: []patch.HunkLine{{Prefix: '-', Content: "x"}}}},
		}, false},
		{"delete a missing file", patch.FileChange{Op: patch.OpDelete, Path: "nope.go"}, false},
		{"delete a directory", patch.FileChange{Op: patch.OpDelete, Path: "sub"}, false},
		{"delete a binary file", patch.FileChange{Op: patch.OpDelete, Path: "blob.bin"}, false},
		{"delete a file over the size bound", patch.FileChange{Op: patch.OpDelete, Path: "huge.txt"}, false},
		{"pure rename to a free path", patch.FileChange{Op: patch.OpRename, OldPath: "c.go", Path: "free.go"}, true},
		{"rename onto a 500-line file", patch.FileChange{Op: patch.OpRename, OldPath: "c.go", Path: "big.go"}, false},
		{"rename onto a 3-line file", patch.FileChange{Op: patch.OpRename, OldPath: "c.go", Path: "small.go"}, true},
		{"rename onto a binary file", patch.FileChange{Op: patch.OpRename, OldPath: "c.go", Path: "blob.bin"}, false},
		{"rename with edits past the cap", patch.FileChange{
			Op: patch.OpRename, OldPath: "c.go", Path: "free.go",
			Hunks: []patch.Hunk{{Lines: plus201}},
		}, false},
		{"rename with a small edit", patch.FileChange{
			Op: patch.OpRename, OldPath: "c.go", Path: "free.go",
			Hunks: []patch.Hunk{{Lines: plus201[:5]}},
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if auto, _ := e.decidePatch(context.Background(), changeRequest(tc.c)); auto != tc.auto {
				t.Errorf("auto-approved = %v, want %v", auto, tc.auto)
			}
		})
	}
}

// TestDecidePatchAsksForAnUnreadableDeleteTarget: entry point decidePatch. A file
// the process cannot read cannot be counted, so deleting it asks. Skipped when the
// process can read it anyway (running as root).
func TestDecidePatchAsksForAnUnreadableDeleteTarget(t *testing.T) {
	e := newHeldPatchEnv(t, "all")
	e.writeLines(t, "secret.go", 3)
	p := filepath.Join(e.repo, "secret.go")
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
	if f, err := os.Open(p); err == nil {
		_ = f.Close()
		t.Skip("the file is readable despite mode 000 (running as root?)")
	}
	if auto, _ := e.decidePatch(context.Background(), changeRequest(patch.FileChange{Op: patch.OpDelete, Path: "secret.go"})); auto {
		t.Error("a delete of an unreadable file was auto-approved")
	}
}

// TestPatchModeChangesAlwaysAsk is the reader for W1. Entry point
// toolExecutor.Invoke. A mode-only patch asks at edits and at all; a new file
// with mode 100755 asks at files and at all; a new file with mode 100644 at files
// is the control and is auto-approved.
func TestPatchModeChangesAlwaysAsk(t *testing.T) {
	const (
		modeOnly   = "diff --git a/a.go b/a.go\nold mode 100644\nnew mode 100755\n"
		newExec    = "diff --git a/run.sh b/run.sh\nnew file mode 100755\n--- /dev/null\n+++ b/run.sh\n@@ -0,0 +1 @@\n+echo hi\n"
		newPlain   = "diff --git a/plain.txt b/plain.txt\nnew file mode 100644\n--- /dev/null\n+++ b/plain.txt\n@@ -0,0 +1 @@\n+hi\n"
		modeAndLoc = "diff --git a/a.go b/a.go\nold mode 100644\nnew mode 100755\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n package main\n+// one\n"
	)
	cases := []struct {
		level, name, diff string
		asks              bool
	}{
		{"edits", "mode-only modify", modeOnly, true},
		{"files", "mode-only modify", modeOnly, true},
		{"all", "mode-only modify", modeOnly, true},
		{"edits", "mode change with an edit", modeAndLoc, true},
		{"files", "new executable file", newExec, true},
		{"all", "new executable file", newExec, true},
		{"files", "new plain file (control)", newPlain, false},
		{"all", "new plain file (control)", newPlain, false},
	}
	for _, tc := range cases {
		t.Run(tc.level+"/"+tc.name, func(t *testing.T) {
			e := newHeldPatchEnv(t, tc.level)
			res := applyPatchCall(t, e.App, tc.diff)
			if !res.OK {
				t.Fatalf("patch failed: %s", res.Content)
			}
			if asked := e.cardCount() == 1; asked != tc.asks {
				t.Errorf("card shown = %v, want %v", asked, tc.asks)
			}
		})
	}
}

// sharedPathEnv is a held patchEnv at level all for the CR-1 tests: big.go has
// 5,000 lines, small.go has 3, and link.go is a symlink to small.go. It skips the
// test when symlinks are not available.
func sharedPathEnv(t *testing.T) *patchEnv {
	t.Helper()
	e := newHeldPatchEnv(t, "all")
	e.writeLines(t, "big.go", 5000)
	e.writeLines(t, "small.go", 3)
	if err := os.Symlink("small.go", filepath.Join(e.repo, "link.go")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	return e
}

// read returns the content of name in the repository.
func (e *patchEnv) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.repo, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestPatchSharedPathIsRefusedAtAll is the reader for CR-1. Entry point
// toolExecutor.Invoke at level all, cap 200, with a 5,000-line big.go and a
// 3-line small.go. A patch in which two changes resolve to one path (the second
// acting on what the first leaves) is refused before any card, and no file changes.
func TestPatchSharedPathIsRefusedAtAll(t *testing.T) {
	const (
		renameBigToSmall = "diff --git a/big.go b/small.go\nrename from big.go\nrename to small.go\n"
		deleteSmall      = "diff --git a/small.go b/small.go\ndeleted file mode 100644\n"
		modifySmall      = "--- a/small.go\n+++ b/small.go\n@@ -1,3 +1,4 @@\n x := 1\n x := 1\n x := 1\n+x := 2\n"
		modifyLink       = "--- a/link.go\n+++ b/link.go\n@@ -1,3 +1,4 @@\n x := 1\n x := 1\n x := 1\n+x := 2\n"
	)
	cases := []struct{ name, diff string }{
		{"rename onto small.go, then delete it", renameBigToSmall + deleteSmall},
		// The modify needs its own header: without one the parser reads its hunk as
		// part of the rename.
		{"rename onto small.go, then modify it", renameBigToSmall + "diff --git a/small.go b/small.go\n" + modifySmall},
		{"two modifies of one path", modifySmall + modifySmall},
		{"a modify through a symlink alias of the same file", modifySmall + modifyLink},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := sharedPathEnv(t)
			big, small := e.read(t, "big.go"), e.read(t, "small.go")
			res := applyPatchCall(t, e.App, tc.diff)
			if res.OK {
				t.Fatalf("the patch was applied: %s", res.Content)
			}
			if !strings.Contains(res.Content, "both touch") {
				t.Errorf("result %q does not say two changes touch one path", res.Content)
			}
			if n := e.cardCount(); n != 0 {
				t.Errorf("a refused patch showed %d cards, want none", n)
			}
			if e.read(t, "big.go") != big || e.read(t, "small.go") != small {
				t.Error("a file changed although the patch was refused")
			}
		})
	}
}

// TestDecidePatchAsksWhenTwoChangesShareAPath is the reader for CR-1 at the
// policy layer, so it holds even for a patch apply_patch would not refuse. Entry
// point decidePatch at level all. Each request has two changes on one path, in
// the cleaned, case-folded or symlink-resolved spelling, and asks; two changes on
// different paths are the control and are auto-approved.
func TestDecidePatchAsksWhenTwoChangesShareAPath(t *testing.T) {
	e := sharedPathEnv(t)
	modify := func(p string) patch.FileChange {
		return patch.FileChange{Op: patch.OpModify, Path: p, Hunks: []patch.Hunk{{Lines: []patch.HunkLine{{Prefix: '+', Content: "x"}}}}}
	}
	cases := []struct {
		name    string
		changes []patch.FileChange
		auto    bool
	}{
		{"rename onto small.go, then delete it", []patch.FileChange{
			{Op: patch.OpRename, OldPath: "big.go", Path: "small.go"},
			{Op: patch.OpDelete, Path: "small.go"},
		}, false},
		{"rename onto small.go, then modify it", []patch.FileChange{
			{Op: patch.OpRename, OldPath: "big.go", Path: "small.go"},
			modify("small.go"),
		}, false},
		{"two modifies of one path", []patch.FileChange{modify("a.go"), modify("a.go")}, false},
		{"one path in two spellings", []patch.FileChange{modify("a.go"), modify("./sub/../a.go")}, false},
		{"paths that differ only in case", []patch.FileChange{modify("a.go"), modify("A.go")}, false},
		{"a symlink and its target", []patch.FileChange{modify("small.go"), modify("link.go")}, false},
		{"a rename source reused", []patch.FileChange{
			{Op: patch.OpRename, OldPath: "c.go", Path: "free.go"},
			modify("c.go"),
		}, false},
		// C-1 of the step 2d review, by the key: a modify reads nothing from the
		// disk here, so this row asks through pathkey.Key on every filesystem.
		{"one new name in NFC and in NFD", []patch.FileChange{modify("café.go"), modify("café.go")}, false},
		{"two files on different paths (control)", []patch.FileChange{modify("a.go"), modify("b.go")}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := tool.ApprovalRequest{Operation: policy.OperationPatch, Changes: tc.changes}
			if auto, _ := e.decidePatch(context.Background(), req); auto != tc.auto {
				t.Errorf("auto-approved = %v, want %v", auto, tc.auto)
			}
		})
	}
}

// TestPatchOfTwoDifferentFilesStillAutoApproves: entry point
// toolExecutor.Invoke at level all. A normal patch of two files on different
// paths applies with no card, and the result says which level approved it.
func TestPatchOfTwoDifferentFilesStillAutoApproves(t *testing.T) {
	e := newHeldPatchEnv(t, "all")
	diff := modifyA + "--- a/b.go\n+++ b/b.go\n@@ -1 +1,2 @@\n package main\n+// two\n"
	res := applyPatchCall(t, e.App, diff)
	if !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 0 {
		t.Errorf("a two-file patch showed %d cards, want none", n)
	}
	if !strings.Contains(res.Content, "auto-approved by patch level all") {
		t.Errorf("result %q does not say the level approved it", res.Content)
	}
	if !strings.Contains(e.read(t, "a.go"), "// one") || !strings.Contains(e.read(t, "b.go"), "// two") {
		t.Error("a file of the patch was not changed")
	}
}

// TestPatchAskedWhenTheLockWasNeverTaken is the reader for W-a. Entry points
// toolExecutor.Invoke, PatchLevelInfo and StatusInfo. An App on which AcquireLock
// never ran, configured at all, asks for every patch, says why, and the patch a
// user answers carries no auto-approval note (S-d).
func TestPatchAskedWhenTheLockWasNeverTaken(t *testing.T) {
	e := newPatchEnv(t, "all")
	res := applyPatchCall(t, e.App, modifyA)
	if !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 1 {
		t.Errorf("cards at all with no lock taken = %d, want 1", n)
	}
	if strings.Contains(res.Content, "auto-approved") {
		t.Errorf("a patch answered by the user says %q", res.Content)
	}
	info := e.PatchLevelInfo()
	if info.Session != "all" || info.Effective != "ask" || !strings.Contains(info.Reason, "lock") {
		t.Errorf("PatchLevelInfo = %+v, want session all, effective ask and a reason naming the lock", info)
	}
	if got := e.ActiveModelInfo().Patches; got != "ask" {
		t.Errorf("status bar level = %q, want ask", got)
	}
	if auto, _ := e.decidePatch(context.Background(), patchRequestFor("a.go")); auto {
		t.Error("decidePatch auto-approved with no lock taken")
	}

	// Once this instance holds the lock the same App applies the level (control).
	if err := e.AcquireLock(); err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	if got := e.PatchLevelInfo().Effective; got != "all" {
		t.Errorf("effective level after AcquireLock = %q, want all", got)
	}
}

// brokenLockEnv is a patchEnv at level all whose workspace lock cannot be taken:
// the session storage directory sits under a regular file, so session.Acquire
// fails with an error that is not ErrLockHeld. AcquireLock has been run.
func brokenLockEnv(t *testing.T) *patchEnv {
	t.Helper()
	e := newPatchEnv(t, "all")
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.cfg.Session.StorageDir = filepath.Join(blocker, "sessions")
	if err := e.AcquireLock(); err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	return e
}

// TestPatchFailedLockCheckAsksAtEveryLevel is the reader for W2. Entry points
// AcquireLock, toolExecutor.Invoke, PatchLevelInfo and StatusInfo. A lock that
// fails for a reason other than ErrLockHeld makes every patch ask, whatever the
// level, and /patches and /status say why.
func TestPatchFailedLockCheckAsksAtEveryLevel(t *testing.T) {
	e := brokenLockEnv(t)
	if e.ConcurrentInstance() {
		t.Fatal("a failed lock check set concurrentInstance; the test needs the other error path")
	}
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("patch failed: %s", res.Content)
	}
	if n := e.cardCount(); n != 1 {
		t.Errorf("cards at all with a failed lock check = %d, want 1", n)
	}
	info := e.PatchLevelInfo()
	if info.Session != "all" || info.Effective != "ask" || !strings.Contains(info.Reason, "lock") {
		t.Errorf("PatchLevelInfo = %+v, want session all, effective ask and a reason naming the lock", info)
	}
	if got := e.StatusInfo(func(string) string { return "" }).Patches; !strings.Contains(got, "patches ask") || !strings.Contains(got, "lock") {
		t.Errorf("/status part = %q, want it to say ask and name the lock", got)
	}
	if got := e.ActiveModelInfo().Patches; got != "ask" {
		t.Errorf("status bar level = %q, want ask", got)
	}
	if got := e.patchLevelMsgs(); len(got) == 0 || got[len(got)-1] != "ask" {
		t.Errorf("PatchLevelChangedMsg levels = %q, want the last to be ask", got)
	}
}

// TestPatchAutoApprovalNoteSurvivesAFailedApply is the reader for W4. Entry point
// toolExecutor.Invoke at level all. A delete of a small file is auto-approved, and
// then fails at commit because its folder is read-only. The result still says the
// level approved it. Skipped when the process can write to a read-only folder.
func TestPatchAutoApprovalNoteSurvivesAFailedApply(t *testing.T) {
	e := newHeldPatchEnv(t, "all")
	dir := filepath.Join(e.repo, "ro")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.writeLines(t, "ro/x.go", 3)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if f, err := os.Create(filepath.Join(dir, "probe")); err == nil {
		_ = f.Close()
		t.Skip("a read-only folder is writable (running as root?)")
	}

	res := applyPatchCall(t, e.App, "diff --git a/ro/x.go b/ro/x.go\ndeleted file mode 100644\n")
	if res.OK {
		t.Fatalf("the delete succeeded in a read-only folder: %s", res.Content)
	}
	if n := e.cardCount(); n != 0 {
		t.Fatalf("cards = %d, want 0: the level should have approved it", n)
	}
	if want := "auto-approved by patch level all"; !strings.Contains(res.Content, want) {
		t.Errorf("failed result %q does not say %q", res.Content, want)
	}
}

// The NFC and NFD spellings of one name, as Go string escapes so an editor that
// normalises this file cannot make them equal.
const (
	cafeNFC = "café.go"
	cafeNFD = "café.go"
)

// TestPatchNFCAndNFDSpellingsAreRefusedAtAll is the reader for C-1 of the step
// 2d review. Entry point toolExecutor.Invoke at level all, cap 200, with a
// 5,000-line big.go and a 3-line café.go written in NFC. The worked shape: rename
// big.go onto café.go in NFC, then delete (or modify) café.go in NFD. On APFS and
// HFS+ both spellings are one file, the counts would be 0 and 3, and the patch
// would auto-approve and lose both files. It is refused before any card, and
// both files are byte-identical. Skipped where the filesystem tells the
// spellings apart (Linux CI), as in cmd/kirsch/trust_test.go; there
// TestDecidePatchAsksWhenTwoChangesShareAPath and the key tests still run.
func TestPatchNFCAndNFDSpellingsAreRefusedAtAll(t *testing.T) {
	renameOnto := "diff --git a/big.go b/" + cafeNFC + "\nrename from big.go\nrename to " + cafeNFC + "\n"
	cases := []struct{ name, second string }{
		{"rename onto NFC, then delete NFD", "diff --git a/" + cafeNFD + " b/" + cafeNFD + "\ndeleted file mode 100644\n"},
		{"rename onto NFC, then modify NFD", "diff --git a/" + cafeNFD + " b/" + cafeNFD + "\n--- a/" + cafeNFD + "\n+++ b/" + cafeNFD +
			"\n@@ -1,3 +1,4 @@\n x := 1\n x := 1\n x := 1\n+x := 2\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newHeldPatchEnv(t, "all")
			e.writeLines(t, "big.go", 5000)
			e.writeLines(t, cafeNFC, 3)
			a, err := os.Stat(filepath.Join(e.repo, cafeNFC))
			if err != nil {
				t.Fatal(err)
			}
			if b, err := os.Stat(filepath.Join(e.repo, cafeNFD)); err != nil || !os.SameFile(a, b) {
				t.Skip("the filesystem tells NFC and NFD spellings apart")
			}
			big, cafe := e.read(t, "big.go"), e.read(t, cafeNFC)

			res := applyPatchCall(t, e.App, renameOnto+tc.second)
			if res.OK {
				t.Fatalf("the patch was applied: %s", res.Content)
			}
			if !strings.Contains(res.Content, "both touch") || !strings.Contains(res.Content, "one change per file") {
				t.Errorf("result %q does not say two changes touch one file and to send one change per file", res.Content)
			}
			if n := e.cardCount(); n != 0 {
				t.Errorf("a refused patch showed %d cards, want none", n)
			}
			if e.read(t, "big.go") != big {
				t.Error("big.go changed although the patch was refused")
			}
			if e.read(t, cafeNFC) != cafe {
				t.Error("café.go changed although the patch was refused")
			}
		})
	}
}

// TestDecidePatchAsksForTwoHardLinksOfOneFile: entry point decidePatch at level
// all. Two modifies of hard.go and one.go, two hard links of one file, have
// different keys, so only the filesystem's answer (patch.CheckDistinctPaths,
// os.SameFile) joins them; decidePatch asks. Refusing two links is conservative
// (see CheckDistinctPaths). The control, two different files, auto-approves.
func TestDecidePatchAsksForTwoHardLinksOfOneFile(t *testing.T) {
	e := newHeldPatchEnv(t, "all")
	e.writeLines(t, "one.go", 3)
	if err := os.Link(filepath.Join(e.repo, "one.go"), filepath.Join(e.repo, "hard.go")); err != nil {
		t.Skipf("hard links are not available: %v", err)
	}
	modify := func(p string) patch.FileChange {
		return patch.FileChange{Op: patch.OpModify, Path: p, Hunks: []patch.Hunk{{Lines: []patch.HunkLine{{Prefix: '+', Content: "x"}}}}}
	}
	req := tool.ApprovalRequest{Operation: policy.OperationPatch, Changes: []patch.FileChange{modify("one.go"), modify("hard.go")}}
	if auto, _ := e.decidePatch(context.Background(), req); auto {
		t.Error("two hard links of one file were auto-approved")
	}
	req.Changes = []patch.FileChange{modify("one.go"), modify("a.go")}
	if auto, _ := e.decidePatch(context.Background(), req); !auto {
		t.Error("control: two different files were not auto-approved")
	}
}

// TestDecidePatchAsksOnceCancelledOrClosed is the reader for W-2 of the step 2d
// review. Entry points decidePatch, RequestToolApproval and Close at level all.
// A done context is never auto-approved, and RequestToolApproval with one gives
// no allow without a card; once Close has begun nothing is auto-approved and PatchLevelInfo says
// the lock is not held. The control, a live context before Close, auto-approves.
func TestDecidePatchAsksOnceCancelledOrClosed(t *testing.T) {
	e := newHeldPatchEnv(t, "all")
	req := patchRequestFor("a.go")
	if auto, _ := e.decidePatch(context.Background(), req); !auto {
		t.Fatal("control: a plain modify at all was not auto-approved")
	}

	done, cancel := context.WithCancel(context.Background())
	cancel()
	if auto, _ := e.decidePatch(done, req); auto {
		t.Error("a cancelled context was auto-approved")
	}
	// The env answers every card "once", like a user pressing y, so the card path
	// may still return allow; what must not happen is an allow with no card.
	before := e.cardCount()
	if got := e.RequestToolApproval(done, req); (got == policy.DecisionAllow || got == policy.DecisionSession) && e.cardCount() == before {
		t.Errorf("RequestToolApproval with a cancelled context = %v with no card: it was auto-approved", got)
	}

	e.Close()
	if auto, _ := e.decidePatch(context.Background(), req); auto {
		t.Error("a patch was auto-approved after Close began")
	}
	if info := e.PatchLevelInfo(); info.Effective != "ask" || !strings.Contains(info.Reason, "lock") {
		t.Errorf("PatchLevelInfo after Close = %+v, want effective ask and a reason naming the lock", info)
	}
}

// TestCloseWhileAPatchIsDecidedIsRaceFree is the -race reader for W-2. Entry
// points decidePatch and Close at level all. Goroutines decide patches in a loop,
// the way a tool goroutine that outlived Close's grace period does, while Close
// runs and releases the lock. The race detector fails the test if the lock state
// is read unsynchronised (the old a.lock read); after Close has returned, no
// decision auto-approves. Which decisions before that approve is timing and is
// not asserted: no deterministic interleaving exists without a hook inside Close,
// and the property that matters (no approval once Close has begun) is pinned by
// TestDecidePatchAsksOnceCancelledOrClosed.
func TestCloseWhileAPatchIsDecidedIsRaceFree(t *testing.T) {
	e := newHeldPatchEnv(t, "all")
	req := patchRequestFor("a.go")
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				e.decidePatch(context.Background(), req)
				e.PatchLevelInfo()
			}
		}()
	}
	time.Sleep(10 * time.Millisecond)
	e.Close()
	if auto, _ := e.decidePatch(context.Background(), req); auto {
		t.Error("a patch was auto-approved after Close returned")
	}
	close(stop)
	wg.Wait()
}
