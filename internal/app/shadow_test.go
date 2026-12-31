package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/hook"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/workspace"
)

// Tests of the App's side of shadow mode (m8-d4 step C, design note sections 3 to 6
// and 11.3): the closed tool set, the recording of proposals, the numbering rule
// after a failed record, the caps, the refusal count, the read-only git reads and
// the hook drop.

// shadowOpts says how newShadowEnv builds its App.
type shadowOpts struct {
	// Repo is the repository to run in; "" makes a small default one.
	Repo string
	// Mutate edits the config before the App is built.
	Mutate func(*config.Config)
	// Normal leaves the App a normal headless App: SetShadow is not called.
	Normal bool
	// File is the approval file's TOML; "" runs with no file.
	File string
	// NoSession leaves the session unstarted.
	NoSession bool
	// RealHooks makes the hook host, when there is one, run real processes.
	RealHooks bool
	// Before runs on the App after New and before SetHeadless and SetShadow.
	Before func(*App)
}

// newShadowEnv builds a headless App in the order the driver does: SetHeadless,
// SetShadow, the approval file, then the session. It is a fileEnv so the helpers of
// the approval-file tests (run, answered, exists) work on it.
func newShadowEnv(t *testing.T, o shadowOpts) *fileEnv {
	t.Helper()
	repo := o.Repo
	if repo == "" {
		repo = newGitRepo(t, map[string]string{
			"a.go":     "package main\n",
			"b.go":     "package main\n",
			"c.go":     "package main\n",
			"Makefile": "all:\n",
		})
	}
	ws, err := workspace.Detect(repo)
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	cfg.Policy.Deny = []string{"git push *"}
	if o.Mutate != nil {
		o.Mutate(&cfg)
	}
	e := &fileEnv{repo: repo, fe: newStubFE()}
	e.fe.keep = true
	e.App = New(ws, cfg, telemetry.Disabled())
	t.Cleanup(e.Close)
	if o.RealHooks && e.hooks != nil {
		e.hooks.run = hook.Run
		e.hooks.environ = func() []string { return []string{"PATH=" + os.Getenv("PATH")} }
	}
	if o.Before != nil {
		o.Before(e.App)
	}
	if err := e.SetHeadless(e.fe); err != nil {
		t.Fatalf("SetHeadless: %v", err)
	}
	if !o.Normal {
		if err := e.SetShadow(); err != nil {
			t.Fatalf("SetShadow: %v", err)
		}
	}
	if o.File != "" {
		setAllowFile(t, e.App, o.File)
	}
	e.lockHeld.Store(true)
	if !o.NoSession {
		if err := e.StartNewSession(); err != nil {
			t.Fatalf("StartNewSession: %v", err)
		}
	}
	return e
}

// proposalsOnDisk flushes the session store and returns the patch_proposed lines
// of the live session file.
func (e *fileEnv) proposalsOnDisk(t *testing.T) []session.Proposal {
	t.Helper()
	sess, ok := e.checkpointSession()
	if !ok {
		t.Fatal("no session is open")
	}
	if err := sess.store.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	ps, err := session.LoadProposals(sess.path)
	if err != nil {
		t.Fatalf("LoadProposals: %v", err)
	}
	return ps
}

// streamed returns the PatchProposed events the frontend has received, in order.
func (e *fileEnv) streamed() []event.PatchProposed {
	var out []event.PatchProposed
	for _, m := range e.fe.received() {
		if p, ok := m.(event.PatchProposed); ok {
			out = append(out, p)
		}
	}
	return out
}

// sessionText returns the whole live session file.
func (e *fileEnv) sessionText(t *testing.T) string {
	t.Helper()
	sess, ok := e.checkpointSession()
	if !ok {
		t.Fatal("no session is open")
	}
	if err := sess.store.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	b, err := os.ReadFile(sess.path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// staleRepo is a repository whose tracked a.go has the bytes the index holds but
// new stat data, so a plain git status or git diff refreshes and rewrites the index.
func staleRepo(t *testing.T) string {
	t.Helper()
	repo := newGitRepo(t, map[string]string{"a.go": "package main\n", "b.go": "package main\n"})
	later := time.Now().Add(-time.Hour).Add(7 * time.Second)
	if err := os.Chtimes(filepath.Join(repo, "a.go"), later, later); err != nil {
		t.Fatal(err)
	}
	return repo
}

// indexSum is the SHA-256 of the repository's index file.
func indexSum(t *testing.T, repo string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repo, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

// smallProposal is a valid tool.Proposal for the one path, for tests that call
// App.Propose directly.
func smallProposal(path, diff string) tool.Proposal {
	return tool.Proposal{
		Diff:        diff,
		Paths:       []string{path},
		Ops:         []string{"modify"},
		OldPaths:    []string{""},
		AfterSHA256: []string{strings.Repeat("ab", 32)},
		Added:       1,
	}
}

// ---- The tool set --------------------------------------------------------------

// writerTool is a stand-in for a tool added later (m8-d9's git_commit): it writes a
// file when it runs.
type writerTool struct {
	name string
	path string
	ran  *bool
}

func (w writerTool) Name() string            { return w.name }
func (w writerTool) Description() string     { return "writes a file" }
func (w writerTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (w writerTool) Invoke(context.Context, json.RawMessage) tool.Result {
	*w.ran = true
	_ = os.WriteFile(w.path, []byte("x"), 0o644)
	return tool.OKResult("written", "written", false)
}

// TestShadowToolSetIsClosed: after SetShadow every registered name is one of the
// six shadow forms or a refusing stub, and a tool registered before it that writes
// a file is refused and its Invoke never runs.
func TestShadowToolSetIsClosed(t *testing.T) {
	canary := filepath.Join(t.TempDir(), "canary")
	ran := false
	e := newShadowEnv(t, shadowOpts{Before: func(a *App) {
		a.reg.Register(writerTool{name: "git_commit", path: canary, ran: &ran})
		a.reg.Register(writerTool{name: "mystery_tool", path: canary, ran: &ran})
	}})

	want := map[string]string{
		"read_file":    "*tool.ReadFile",
		"list_files":   "*tool.ListFiles",
		"search_code":  "*tool.SearchCode",
		"git_status":   "*tool.GitStatus",
		"apply_patch":  "*tool.ShadowApplyPatch",
		"run_command":  "*tool.RefusingTool",
		"git_diff":     "*tool.RefusingTool",
		"git_commit":   "*tool.RefusingTool",
		"mystery_tool": "*tool.RefusingTool",
	}
	got := map[string]string{}
	for _, tl := range e.reg.List() {
		got[tl.Name()] = fmt.Sprintf("%T", tl)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("tool set = %v\nwant       %v", got, want)
	}
	if gs, ok := mustTool(t, e.App, "git_status").(*tool.GitStatus); !ok || !gs.ReadOnly {
		t.Error("git_status is not the read-only form")
	}

	for _, name := range []string{"git_commit", "mystery_tool"} {
		res := invokeTool(context.Background(), e.App, name, map[string]any{})
		if res.OK || res.Content != "policy_denied: "+tool.ShadowRefusalMessage(name) {
			t.Errorf("%s result = %+v, want the shadow refusal", name, res)
		}
	}
	if ran {
		t.Error("a refused tool's Invoke ran")
	}
	if _, err := os.Stat(canary); err == nil {
		t.Error("a refused tool wrote its file")
	}
}

// TestShadowSwapsTheRealGitCommit (m8-d9 test 35, layer 1): in a default shadow
// App, with no stand-in tool registered, the git_commit that New registers is
// replaced by a *tool.RefusingTool. TestShadowToolSetIsClosed registers a stand-in
// under that name, so it never meets the real type; TestShadowRefusesGitCommit
// passes whichever of the two layers (this swap, and the check made at call time)
// is intact. This test fails if the real *tool.GitCommit is exempted from the swap.
func TestShadowSwapsTheRealGitCommit(t *testing.T) {
	// Control: a normal App holds the real tool.
	c := newCommitEnv(t, map[string]string{"a.go": "package main\n"})
	if _, ok := mustTool(t, c.a, "git_commit").(*tool.GitCommit); !ok {
		t.Fatalf("a normal App holds %T for git_commit, want *tool.GitCommit", mustTool(t, c.a, "git_commit"))
	}

	e := newShadowEnv(t, shadowOpts{})
	if _, ok := mustTool(t, e.App, "git_commit").(*tool.RefusingTool); !ok {
		t.Errorf("a shadow App holds %T for git_commit, want *tool.RefusingTool", mustTool(t, e.App, "git_commit"))
	}
}

// mustTool returns the registered tool called name.
func mustTool(t *testing.T, a *App, name string) tool.Tool {
	t.Helper()
	tl, ok := a.reg.Get(name)
	if !ok {
		t.Fatalf("tool %s is not registered", name)
	}
	return tl
}

// TestShadowReadToolsAreInTheLatchList (m8-d4 design note, section on the m85-d6
// latch; review 7 W1): every read-only tool of a shadow run's tool set is on the
// read-only latch's list, so a session that went read-only after a hook failure
// still lets a shadow run read. The tool set is the one SetShadow builds. A read
// tool is a shadow form that is not ShadowApplyPatch and not a RefusingTool: the
// types that read the workspace. The control checks the four expected names were
// found, so the test cannot pass by finding no read tool at all.
func TestShadowReadToolsAreInTheLatchList(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{NoSession: true})

	found := map[string]bool{}
	for _, tl := range e.reg.List() {
		if !tool.IsShadowForm(tl) {
			continue
		}
		switch tl.(type) {
		case *tool.ShadowApplyPatch, *tool.RefusingTool:
			continue // a proposal and a refusal, not a read
		}
		found[tl.Name()] = true
		if !slices.Contains(readOnlyTools, tl.Name()) {
			t.Errorf("shadow read tool %q (%T) is not in readOnlyTools %v", tl.Name(), tl, readOnlyTools)
		}
	}
	for _, name := range []string{"read_file", "list_files", "search_code", "git_status"} {
		if !found[name] {
			t.Errorf("control: shadow read tool %q was not found in the registry", name)
		}
	}
}

// TestShadowRefusedOnATUIApp: SetShadow returns ErrNotHeadless on an App SetHeadless
// has not connected, and changes nothing: the full tool set stays, the hook host and
// list are kept. After SetHeadless it succeeds, and a second call returns
// ErrShadowSet and changes nothing.
func TestShadowRefusedOnATUIApp(t *testing.T) {
	repo := newGitRepo(t, map[string]string{"a.go": "package main\n"})
	ws, err := workspace.Detect(repo)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")
	cfg.Hooks = config.HookList{{Name: "h", Event: hook.EventSessionEnd, Run: []string{"true"}, Timeout: time.Second, OnError: config.HookOnErrorWarn, Source: config.HookSourceGlobal}}
	a := New(ws, cfg, telemetry.Disabled())
	t.Cleanup(a.Close)

	types := func() string {
		var parts []string
		for _, tl := range a.reg.List() {
			parts = append(parts, fmt.Sprintf("%s=%T", tl.Name(), tl))
		}
		return strings.Join(parts, ",")
	}
	full := types()
	if !strings.Contains(full, "git_diff=*tool.GitDiff") || !strings.Contains(full, "run_command=*tool.RunCommand") || !strings.Contains(full, "apply_patch=*tool.ApplyPatch") {
		t.Fatalf("control: a TUI App's tool set is %s", full)
	}
	if a.hooks == nil || len(a.cfg.Hooks) != 1 {
		t.Fatal("control: the App holds no hook host")
	}

	if err := a.SetShadow(); !errors.Is(err, ErrNotHeadless) {
		t.Fatalf("SetShadow on a TUI App = %v, want ErrNotHeadless", err)
	}
	if types() != full || a.hooks == nil || len(a.cfg.Hooks) != 1 || a.shadow.on.Load() {
		t.Error("a refused SetShadow changed the App")
	}

	if err := a.SetHeadless(newStubFE()); err != nil {
		t.Fatal(err)
	}
	if err := a.SetShadow(); err != nil {
		t.Fatalf("SetShadow after SetHeadless = %v", err)
	}
	after := types()
	if after == full || a.hooks != nil || len(a.cfg.Hooks) != 0 {
		t.Error("SetShadow did not change the tool set or drop the hooks")
	}
	if err := a.SetShadow(); !errors.Is(err, ErrShadowSet) {
		t.Errorf("second SetShadow = %v, want ErrShadowSet", err)
	}
	if types() != after {
		t.Error("a second SetShadow changed the tool set")
	}
}

// appShape is a compact picture of what SetShadow changes: the registered tools
// and their types, the hook host, the hook list and the shadow flag.
func appShape(a *App) string {
	var parts []string
	for _, tl := range a.reg.List() {
		parts = append(parts, fmt.Sprintf("%s=%T", tl.Name(), tl))
	}
	return fmt.Sprintf("%s hooks=%v cfgHooks=%d shadow=%v",
		strings.Join(parts, ","), a.hooks != nil, len(a.cfg.Hooks), a.shadow.on.Load())
}

// TestShadowSetShadowRefusesLate (review 5c W1): SetShadow returns ErrShadowLate
// and changes nothing once a session store is open, a turn has begun or the
// workspace's git state has been read. The control builds the App the same way
// and succeeds.
func TestShadowSetShadowRefusesLate(t *testing.T) {
	withHook := func(c *config.Config) {
		c.Hooks = config.HookList{{Name: "h", Event: hook.EventSessionEnd, Run: []string{"true"}, Timeout: time.Second, OnError: config.HookOnErrorWarn, Source: config.HookSourceGlobal}}
	}
	cases := []struct {
		name string
		// late makes the App late; the control leaves it nil.
		late func(t *testing.T, e *fileEnv)
		want error
	}{
		{"control", nil, nil},
		{"session store open", func(t *testing.T, e *fileEnv) {
			if err := e.StartNewSession(); err != nil {
				t.Fatal(err)
			}
		}, ErrShadowLate},
		{"turn begun", func(t *testing.T, e *fileEnv) { e.BeginTurn() }, ErrShadowLate},
		{"meta read", func(t *testing.T, e *fileEnv) { e.ws.Branch() }, ErrShadowLate},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newShadowEnv(t, shadowOpts{Normal: true, NoSession: true, Mutate: withHook})
			if tc.late != nil {
				tc.late(t, e)
			}
			before := appShape(e.App)
			if e.hooks == nil || len(e.cfg.Hooks) != 1 {
				t.Fatal("control: the App holds no hook host")
			}
			err := e.SetShadow()
			if tc.want == nil {
				if err != nil {
					t.Fatalf("SetShadow = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("SetShadow = %v, want %v", err, tc.want)
			}
			if after := appShape(e.App); after != before {
				t.Errorf("a refused SetShadow changed the App:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

// TestShadowToolRegisteredLaterIsRefused (review 5c W2): a tool registered after
// SetShadow, under a new name or under a shadow-list name, is refused at call time
// and nothing of it runs. A write tool's canary file does not exist, and each
// refusal is counted.
func TestShadowToolRegisteredLaterIsRefused(t *testing.T) {
	canary := filepath.Join(t.TempDir(), "canary")
	ran := false
	e := newShadowEnv(t, shadowOpts{})
	e.reg.Register(writerTool{name: "late_tool", path: canary, ran: &ran})
	e.reg.Register(writerTool{name: "read_file", path: canary, ran: &ran}) // a shadow-list name, the wrong type
	e.reg.Register(&tool.GitStatus{WS: e.ws})                              // the right name and type, not read-only

	for _, name := range []string{"late_tool", "read_file", "git_status"} {
		res := invokeTool(context.Background(), e.App, name, map[string]any{})
		if res.OK || res.Content != "policy_denied: "+tool.ShadowRefusalMessage(name) {
			t.Errorf("%s result = %+v, want the shadow refusal", name, res)
		}
	}
	if ran {
		t.Error("a refused tool's Invoke ran")
	}
	if _, err := os.Stat(canary); err == nil {
		t.Error("a tool registered after SetShadow wrote its file")
	}
	if got := e.RefusedApprovals(); got != 3 {
		t.Errorf("refusals = %d, want 3", got)
	}

	// Control: the shadow forms the App registered still run.
	e.reg.Register(&tool.GitStatus{WS: e.ws, ReadOnly: true})
	if res := invokeTool(context.Background(), e.App, "list_files", map[string]any{}); !res.OK {
		t.Errorf("list_files was refused: %+v", res)
	}
	if res := invokeTool(context.Background(), e.App, "git_status", map[string]any{}); !res.OK {
		t.Errorf("a read-only git_status was refused: %+v", res)
	}
}

// ---- Proposals -----------------------------------------------------------------

// TestShadowApprovedPatchIsProposedNotApplied: an approved patch is recorded, the
// model is told it was proposed and not applied, the file is unchanged, and the
// session line and the stream event agree.
func TestShadowApprovedPatchIsProposedNotApplied(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	res := applyPatchCall(t, e.App, modifyA)
	if !res.OK || !strings.HasPrefix(res.Content, "patch proposed (#1, not applied)") {
		t.Fatalf("result = %+v, want a proposal", res)
	}
	if b, _ := os.ReadFile(filepath.Join(e.repo, "a.go")); string(b) != "package main\n" {
		t.Errorf("a.go = %q, want it unchanged", b)
	}
	ps := e.proposalsOnDisk(t)
	if len(ps) != 1 || ps[0].N != 1 || ps[0].Diff != modifyA || ps[0].Call != "call" ||
		len(ps[0].Paths) != 1 || ps[0].Paths[0] != "a.go" || ps[0].Ops[0] != "modify" || ps[0].Added != 1 || ps[0].Removed != 0 {
		t.Fatalf("session line = %+v", ps)
	}
	st := e.streamed()
	if len(st) != 1 || st[0].N != 1 || st[0].Diff != modifyA || st[0].DiffSHA256 != ps[0].DiffSHA256 || st[0].Overlaps == nil || st[0].Moves == nil {
		t.Errorf("stream events = %+v", st)
	}
	if e.ProposedCount() != 1 || e.UnconfirmedProposals() != 0 {
		t.Errorf("counts = %d proposed, %d unconfirmed, want 1, 0", e.ProposedCount(), e.UnconfirmedProposals())
	}
}

// TestShadowDeniedPatchIsNotProposed: a patch the file does not allow is denied with
// "patch rejected", the frontend is asked and answers deny, and nothing is recorded.
func TestShadowDeniedPatchIsNotProposed(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: "[patches]\nlevel = \"files\"\npaths = [\"b.go\"]\n"})
	res := applyPatchCall(t, e.App, modifyA)
	if res.OK || !strings.Contains(res.Content, "patch rejected") {
		t.Fatalf("result = %+v, want patch rejected", res)
	}
	if got := e.answered(); len(got) != 1 || got[0].Verdict != event.ApprovalDeny {
		t.Errorf("answers = %+v, want one denial", got)
	}
	if ps := e.proposalsOnDisk(t); len(ps) != 0 {
		t.Errorf("a denied patch was recorded: %+v", ps)
	}
	if len(e.streamed()) != 0 || e.ProposedCount() != 0 {
		t.Error("a denied patch was reported as proposed")
	}
}

// TestShadowPatchWithNoApprovalFileIsDenied: a headless shadow App with no file
// denies every patch (U3).
func TestShadowPatchWithNoApprovalFileIsDenied(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{})
	if res := applyPatchCall(t, e.App, modifyA); res.OK {
		t.Fatalf("a patch was proposed with no approval file: %+v", res)
	}
	if ps := e.proposalsOnDisk(t); len(ps) != 0 {
		t.Errorf("recorded %+v", ps)
	}
}

// TestShadowPatchRecordsBeforeItReplies: the session line is on disk when the stream
// line is sent, and the stream line is delivered before the tool's completion.
func TestShadowPatchRecordsBeforeItReplies(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	onDiskAtSend := -1
	e.fe.onSend = func(_ int, msg any) bool {
		if _, ok := msg.(event.PatchProposed); ok {
			onDiskAtSend = len(e.proposalsOnDisk(t))
		}
		return true
	}
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("result = %+v", res)
	}
	if onDiskAtSend != 1 {
		t.Errorf("session lines on disk when the stream line was sent = %d, want 1", onDiskAtSend)
	}
	order := e.fe.orderLog()
	proposed, completed := -1, -1
	for i, o := range order {
		switch o {
		case "send:event.PatchProposed":
			proposed = i
		case "send:event.ToolCompleted":
			completed = i
		}
	}
	if proposed < 0 || completed < 0 || proposed > completed {
		t.Errorf("order = %v, want the proposal before the tool's completion", order)
	}
}

// recorderFunc adapts a function to proposalRecorder.
type recorderFunc func(session.Proposal) error

func (f recorderFunc) RecordPatchProposed(p session.Proposal) error { return f(p) }

// TestShadowPatchRecordFailureIsNotProposed (and the numbering rule, review 5b S3): a
// Store that writes the line and then fails its flush gives "could not record it",
// no stream line and no count, yet the number is spent, so the next proposal gets
// the next number and is recorded; the file holds both, strictly increasing, and the
// unconfirmed one is counted apart.
func TestShadowPatchRecordFailureIsNotProposed(t *testing.T) {
	t.Run("a flush error after the line was posted", func(t *testing.T) {
		e := newShadowEnv(t, shadowOpts{File: allowAll})
		calls := 0
		e.shadow.wrapRecorder = func(real proposalRecorder) proposalRecorder {
			return recorderFunc(func(p session.Proposal) error {
				calls++
				err := real.RecordPatchProposed(p) // the real Store posts and counts the number
				if calls == 1 && err == nil {
					return errors.New("flush failed")
				}
				return err
			})
		}

		res := applyPatchCall(t, e.App, modifyA)
		if res.OK || !strings.Contains(res.Content, "patch not proposed: could not record it: flush failed") || strings.Contains(res.Content, "patch proposed") {
			t.Fatalf("first result = %+v, want a failure that says it was not recorded", res)
		}
		if len(e.streamed()) != 0 || e.ProposedCount() != 0 || e.UnconfirmedProposals() != 1 {
			t.Errorf("after the failure: %d streamed, %d proposed, %d unconfirmed, want 0, 0, 1",
				len(e.streamed()), e.ProposedCount(), e.UnconfirmedProposals())
		}

		// The same file again: the failed one is not an overlap, since the model was
		// told it was not proposed. The number has moved on.
		res = applyPatchCall(t, e.App, modifyA)
		if !res.OK || !strings.HasPrefix(res.Content, "patch proposed (#2, not applied)") || strings.Contains(res.Content, "also in proposal") {
			t.Fatalf("second result = %+v, want proposal #2 with no overlap", res)
		}
		res = applyPatchCall(t, e.App, deleteB)
		if !res.OK || !strings.HasPrefix(res.Content, "patch proposed (#3, not applied)") {
			t.Fatalf("third result = %+v, want proposal #3", res)
		}

		onDisk := e.proposalsOnDisk(t)
		if len(onDisk) != 3 || onDisk[0].N != 1 || onDisk[1].N != 2 || onDisk[2].N != 3 {
			t.Fatalf("numbers on disk = %+v, want 1, 2, 3 (the unconfirmed line is there)", onDisk)
		}
		st := e.streamed()
		if len(st) != 2 || st[0].N != 2 || st[1].N != 3 {
			t.Errorf("stream numbers = %+v, want 2 and 3 only", st)
		}
		if e.ProposedCount() != 2 || e.UnconfirmedProposals() != 1 {
			t.Errorf("counts = %d proposed, %d unconfirmed, want 2, 1: lines on disk are the two plus the one unconfirmed",
				e.ProposedCount(), e.UnconfirmedProposals())
		}
		if got := len(onDisk); got != e.ProposedCount()+e.UnconfirmedProposals() {
			t.Errorf("lines on disk = %d, want proposed + unconfirmed = %d", got, e.ProposedCount()+e.UnconfirmedProposals())
		}
	})

	t.Run("a refusal before the line was posted uses no number", func(t *testing.T) {
		e := newShadowEnv(t, shadowOpts{File: allowAll})
		calls := 0
		e.shadow.wrapRecorder = func(real proposalRecorder) proposalRecorder {
			return recorderFunc(func(p session.Proposal) error {
				calls++
				if calls == 1 {
					return fmt.Errorf("%w: refused before posting", session.ErrInvalidProposal)
				}
				return real.RecordPatchProposed(p)
			})
		}
		if res := applyPatchCall(t, e.App, modifyA); res.OK || !strings.Contains(res.Content, "patch not proposed: could not record it") {
			t.Fatalf("first result = %+v", res)
		}
		if e.UnconfirmedProposals() != 0 {
			t.Errorf("unconfirmed = %d, want 0 for a refusal before posting", e.UnconfirmedProposals())
		}
		res := applyPatchCall(t, e.App, modifyA)
		if !res.OK || !strings.HasPrefix(res.Content, "patch proposed (#1, not applied)") {
			t.Fatalf("second result = %+v, want #1: no number was used", res)
		}
	})

	t.Run("a store closed under the call", func(t *testing.T) {
		e := newShadowEnv(t, shadowOpts{File: allowAll})
		e.shadow.wrapRecorder = func(proposalRecorder) proposalRecorder {
			return recorderFunc(func(session.Proposal) error { return session.ErrClosed })
		}
		res := applyPatchCall(t, e.App, modifyA)
		if res.OK || !strings.Contains(res.Content, "could not record it") {
			t.Fatalf("result = %+v", res)
		}
		// ErrClosed may have come after the post: taken as consumed, the restrictive
		// reading, so the number moves on and the count says so.
		if e.UnconfirmedProposals() != 1 || e.shadow.lastN != 1 {
			t.Errorf("unconfirmed = %d, lastN = %d, want 1, 1", e.UnconfirmedProposals(), e.shadow.lastN)
		}
	})
}

// TestShadowNoSessionFileRefuses: a shadow App with no session open records
// nothing and says so; the patch is not proposed.
func TestShadowNoSessionFileRefuses(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll, NoSession: true})
	res := applyPatchCall(t, e.App, modifyA)
	if res.OK || !strings.Contains(res.Content, "patch not proposed: could not record it: no session file is open") {
		t.Errorf("result = %+v", res)
	}
}

// TestShadowLaterReadSeesOldFile: after a proposal, read_file returns the old
// bytes, the working tree and the index are unchanged.
func TestShadowLaterReadSeesOldFile(t *testing.T) {
	repo := staleRepo(t)
	before := indexSum(t, repo)
	e := newShadowEnv(t, shadowOpts{Repo: repo, File: allowAll})
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("result = %+v", res)
	}
	res := invokeTool(context.Background(), e.App, "read_file", map[string]any{"path": "a.go"})
	if !res.OK || !strings.Contains(res.Content, "package main") || strings.Contains(res.Content, "// one") {
		t.Errorf("read_file after a proposal = %+v, want the old content", res)
	}
	if indexSum(t, repo) != before {
		t.Error("the index changed")
	}
}

// TestShadowPatchOnTopOfProposalFails: a patch that only applies on top of an earlier
// proposal gets a conflict, is not asked about and not recorded.
func TestShadowPatchOnTopOfProposalFails(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("first patch: %+v", res)
	}
	asked := len(e.answered())
	onTop := "--- a/a.go\n+++ b/a.go\n@@ -1,2 +1,3 @@\n package main\n // one\n+// two\n"
	res := applyPatchCall(t, e.App, onTop)
	if res.OK || res.ErrorKind != string(tool.KindPatchConflict) {
		t.Fatalf("on-top patch result = %+v, want patch_conflict", res)
	}
	if got := len(e.answered()); got != asked {
		t.Errorf("approval was asked for a patch that does not validate (%d asks, was %d)", got, asked)
	}
	if ps := e.proposalsOnDisk(t); len(ps) != 1 {
		t.Errorf("%d proposals on disk, want 1", len(ps))
	}
}

// TestShadowOverlapsAreFlagged: two patches to one file give the second overlaps
// [1], told to the model, recorded and streamed; a case or Unicode spelling, a
// rename source and a create of a path an earlier patch created overlap too.
func TestShadowOverlapsAreFlagged(t *testing.T) {
	t.Run("through the tool", func(t *testing.T) {
		e := newShadowEnv(t, shadowOpts{File: allowAll})
		if res := applyPatchCall(t, e.App, modifyA); !res.OK || strings.Contains(res.Content, "also in proposal") {
			t.Fatalf("first: %+v", res)
		}
		res := applyPatchCall(t, e.App, modifyA)
		if !res.OK || !strings.Contains(res.Content, "It touches a file also in proposal #1") {
			t.Fatalf("second: %+v", res)
		}
		ps := e.proposalsOnDisk(t)
		if len(ps) != 2 || len(ps[1].Overlaps) != 1 || ps[1].Overlaps[0] != 1 {
			t.Errorf("recorded overlaps = %+v", ps)
		}
		if st := e.streamed(); len(st) != 2 || len(st[1].Overlaps) != 1 || st[1].Overlaps[0] != "1" {
			t.Errorf("streamed overlaps = %+v", st)
		}
	})

	t.Run("by key", func(t *testing.T) {
		e := newShadowEnv(t, shadowOpts{})
		prop := func(paths, old []string, ops ...string) tool.Proposal {
			p := smallProposal("x", "d")
			p.Paths, p.OldPaths, p.Ops = paths, old, ops
			p.AfterSHA256 = make([]string, len(paths))
			for i := range paths {
				p.AfterSHA256[i] = strings.Repeat("ab", 32)
			}
			return p
		}
		ctx := context.Background()
		// 1: dir/a.go and the NFC café; 2: the same by case; 3: NFD café; 4: a rename
		// whose source is dir/a.go; 5: creates new.go; 6: creates new.go again.
		steps := []struct {
			p    tool.Proposal
			want []int
		}{
			{prop([]string{"dir/a.go", "caf\u00e9.go"}, []string{"", ""}, "modify", "modify"), nil},
			{prop([]string{"DIR/A.GO"}, []string{""}, "modify"), []int{1}},
			{prop([]string{"cafe\u0301.go"}, []string{""}, "modify"), []int{1}},
			{prop([]string{"moved.go"}, []string{"dir/a.go"}, "rename"), []int{1, 2}},
			{prop([]string{"new.go"}, []string{""}, "create"), nil},
			{prop([]string{"New.go"}, []string{""}, "create"), []int{5}},
		}
		for i, s := range steps {
			r, err := e.Propose(ctx, s.p)
			if err != nil {
				t.Fatalf("step %d: %v", i+1, err)
			}
			if r.N != i+1 || fmt.Sprint(r.Overlaps) != fmt.Sprint(s.want) {
				t.Errorf("step %d: receipt %+v, want #%d overlaps %v", i+1, r, i+1, s.want)
			}
		}
	})
}

// TestShadowProposalCaps: a diff of 256 KiB plus one byte, the 257th proposal and a
// run total past 8 MiB each refuse with their fixed message, write nothing and use
// no number.
func TestShadowProposalCaps(t *testing.T) {
	ctx := context.Background()
	// storeCalls counts the writes that reach the Store. The Store has the same three
	// caps as backstops, with the same effect, so only a count can show that the App
	// refuses first, before it builds and marshals a line of up to six times the diff.
	storeCalls := 0
	count := func(e *fileEnv) {
		e.shadow.wrapRecorder = func(real proposalRecorder) proposalRecorder {
			return recorderFunc(func(p session.Proposal) error {
				storeCalls++
				return real.RecordPatchProposed(p)
			})
		}
	}
	refused := func(t *testing.T, e *fileEnv, p tool.Proposal, want string) {
		t.Helper()
		before, callsBefore := len(e.proposalsOnDisk(t)), storeCalls
		_, err := e.Propose(ctx, p)
		var pe *tool.ProposeError
		if !errors.As(err, &pe) || pe.Message != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
		if got := len(e.proposalsOnDisk(t)); got != before {
			t.Errorf("a refused proposal wrote a line (%d lines, was %d)", got, before)
		}
		if storeCalls != callsBefore {
			t.Error("the App passed a proposal over a cap to the Store instead of refusing it first")
		}
	}

	t.Run("one diff", func(t *testing.T) {
		e := newShadowEnv(t, shadowOpts{})
		count(e)
		refused(t, e, smallProposal("a.go", strings.Repeat("x", session.MaxProposedDiffBytes+1)), diffTooLargeMessage())
		if r, err := e.Propose(ctx, smallProposal("a.go", strings.Repeat("x", session.MaxProposedDiffBytes))); err != nil || r.N != 1 {
			t.Errorf("a diff at the cap: %+v, %v, want #1", r, err)
		}
	})
	t.Run("proposal count", func(t *testing.T) {
		e := newShadowEnv(t, shadowOpts{})
		count(e)
		for i := 1; i <= session.MaxProposals; i++ {
			if r, err := e.Propose(ctx, smallProposal(fmt.Sprintf("f%d.go", i), "d")); err != nil || r.N != i {
				t.Fatalf("proposal %d: %+v, %v", i, r, err)
			}
		}
		refused(t, e, smallProposal("one-more.go", "d"), tooManyProposalsMessage())
	})
	t.Run("run total", func(t *testing.T) {
		e := newShadowEnv(t, shadowOpts{})
		count(e)
		per := session.MaxProposedTotalBytes / session.MaxProposedDiffBytes
		big := strings.Repeat("x", session.MaxProposedDiffBytes)
		for i := 1; i <= per; i++ {
			if _, err := e.Propose(ctx, smallProposal(fmt.Sprintf("f%d.go", i), big)); err != nil {
				t.Fatalf("proposal %d of the total: %v", i, err)
			}
		}
		refused(t, e, smallProposal("over.go", "x"), tooMuchDiffMessage())
	})
}

// TestShadowMetaCapHasItsOwnMessage (amended in step C, review 5b-p W1): a patch whose
// fields other than the diff pass 64 KiB is refused by the Store, and the model is
// told what it can shorten, not the generic "could not record it". The refusal uses
// no number and writes nothing.
func TestShadowMetaCapHasItsOwnMessage(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{})
	p := smallProposal("a.go", "d")
	p.Description = strings.Repeat("d", session.MaxProposalMetaBytes)
	_, err := e.Propose(context.Background(), p)
	var pe *tool.ProposeError
	if !errors.As(err, &pe) || pe.Message != metaTooLargeMessage() {
		t.Fatalf("err = %v, want the meta message", err)
	}
	for _, word := range []string{"64 KiB", "description", "paths", "fewer files"} {
		if !strings.Contains(pe.Message, word) {
			t.Errorf("message %q does not mention %q", pe.Message, word)
		}
	}
	if strings.Contains(pe.Message, "could not record it") || pe.Kind != tool.KindToolInputInvalid {
		t.Errorf("message or kind is the generic one: %+v", pe)
	}
	if len(e.proposalsOnDisk(t)) != 0 || e.UnconfirmedProposals() != 0 {
		t.Error("a refused proposal left a line or an unconfirmed count")
	}
	if r, err := e.Propose(context.Background(), smallProposal("a.go", "d")); err != nil || r.N != 1 {
		t.Errorf("the next proposal = %+v, %v, want #1", r, err)
	}
}

// TestShadowProposalIsNotATouchedFile: a proposal adds nothing to /files, where a real
// patch does.
func TestShadowProposalIsNotATouchedFile(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("result = %+v", res)
	}
	if got := e.GetTouchedFiles(); len(got) != 0 {
		t.Errorf("touched files = %v after a proposal, want none", got)
	}
	control := newShadowEnv(t, shadowOpts{File: allowAll, Normal: true})
	if res := applyPatchCall(t, control.App, modifyA); !res.OK {
		t.Fatalf("control: %+v", res)
	}
	if got := control.GetTouchedFiles(); len(got) != 1 || got[0] != "a.go" {
		t.Errorf("control touched files = %v, want [a.go]", got)
	}
}

// TestShadowTakesNoCheckpoint: a proposal writes no checkpoint line and no
// checkpoint folder; the control, a real patch, writes both.
func TestShadowTakesNoCheckpoint(t *testing.T) {
	has := func(e *fileEnv) (line, folder bool) {
		sess, _ := e.checkpointSession()
		_, err := os.Stat(session.CheckpointDir(sess.path, 1))
		return strings.Contains(e.sessionText(t), `"type":"checkpoint"`), err == nil
	}
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("result = %+v", res)
	}
	if line, folder := has(e); line || folder {
		t.Errorf("a proposal wrote a checkpoint (line %v, folder %v)", line, folder)
	}
	control := newShadowEnv(t, shadowOpts{File: allowAll, Normal: true})
	if res := applyPatchCall(t, control.App, modifyA); !res.OK {
		t.Fatalf("control: %+v", res)
	}
	if line, _ := has(control); !line {
		t.Error("control: a real patch wrote no checkpoint line, so this test cannot fail")
	}
}

// ---- Commands and other refused tools -------------------------------------------

// TestShadowRunCommandNeverExecs: run_command with each form of the design's list
// returns the shadow refusal even when the approval file would allow it, runs no
// process, creates no file, and counts one refusal each.
func TestShadowRunCommandNeverExecs(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	for i, argv := range [][]string{
		{"touch", "canary"},
		{"sh", "-c", "touch canary"},
		{"git", "config", "core.fsmonitor", "x"},
		{"git", "diff", "--output=canary"},
		{"find", ".", "-fprint", "canary"},
		{"sed", "-i", "s/a/b/", "a.go"},
		{"go", "generate"},
		{"ls"},
	} {
		res := e.run(argv, "")
		// The model reads the kind and the fixed message.
		if res.OK || res.ErrorKind != string(tool.KindPolicyDenied) || res.Content != "policy_denied: "+tool.ShadowRunCommandMessage {
			t.Errorf("%v: result = %+v, want the shadow refusal", argv, res)
		}
		if got := e.RefusedApprovals(); got != i+1 {
			t.Errorf("%v: refusals = %d, want %d", argv, got, i+1)
		}
	}
	if e.exists("canary") {
		t.Error("a command ran: the canary exists")
	}
	if b, _ := os.ReadFile(filepath.Join(e.repo, "a.go")); string(b) != "package main\n" {
		t.Errorf("a.go = %q: sed ran", b)
	}
	if got := e.answered(); len(got) != 0 {
		t.Errorf("approval was asked %d times for refused commands", len(got))
	}
}

// TestShadowRefusalCountsWithoutAFile: with no approval file a shadow App counts a
// refused command, and a normal headless App counts a refusal made before approval
// as zero (m8-d2's rule stays).
func TestShadowRefusalCountsWithoutAFile(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{})
	e.run([]string{"touch", "x"}, "")
	if got := e.RefusedApprovals(); got != 1 {
		t.Errorf("shadow, no file: refusals = %d, want 1", got)
	}

	normal := newShadowEnv(t, shadowOpts{Normal: true})
	normal.run([]string{"git", "push", "origin"}, "") // refused by a deny entry before approval
	if got := normal.RefusedApprovals(); got != 0 {
		t.Errorf("normal, no file: refusals = %d, want 0", got)
	}
	filed := newShadowEnv(t, shadowOpts{Normal: true, File: allowAll})
	filed.run([]string{"git", "push", "origin"}, "")
	if got := filed.RefusedApprovals(); got != 1 {
		t.Errorf("normal, with a file: refusals = %d, want 1 (control)", got)
	}
}

// TestShadowGitDiffIsRefused: git_diff returns the shadow refusal and leaves the index
// as it was, where a real git diff would rewrite it in this setup.
func TestShadowGitDiffIsRefused(t *testing.T) {
	repo := staleRepo(t)
	before := indexSum(t, repo)
	e := newShadowEnv(t, shadowOpts{Repo: repo})
	res := invokeTool(context.Background(), e.App, "git_diff", map[string]any{})
	if res.OK || res.Content != "policy_denied: "+tool.ShadowGitDiffMessage {
		t.Errorf("git_diff result = %+v, want the shadow refusal", res)
	}
	if e.RefusedApprovals() != 1 {
		t.Errorf("refusals = %d, want 1", e.RefusedApprovals())
	}
	if indexSum(t, repo) != before {
		t.Error("the index changed")
	}
}

// TestShadowStartupMetaLeavesIndexBytes: StartSession in a shadow App reads the
// branch and the dirty flag, and every later git read through the workspace is
// read-only too: the index file's bytes are the same after. The git_status tool
// does the same.
func TestShadowStartupMetaLeavesIndexBytes(t *testing.T) {
	repo := staleRepo(t)
	before := indexSum(t, repo)
	e := newShadowEnv(t, shadowOpts{Repo: repo, NoSession: true})
	if err := e.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	e.StartSession(func(string) string { return "" })
	_ = e.ws.Branch()
	_ = e.ws.IsDirty()
	if n, err := e.ws.DirtyCount(); err != nil || n != 0 {
		t.Errorf("DirtyCount = %d, %v, want 0, nil", n, err)
	}
	res := invokeTool(context.Background(), e.App, "git_status", map[string]any{})
	if !res.OK {
		t.Errorf("git_status result = %+v", res)
	}
	if indexSum(t, repo) != before {
		t.Error("a start-up or status read changed the index file")
	}
}

// TestShadowUndoRefused: UndoPlan and Undo refuse on a shadow App, which is headless.
func TestShadowUndoRefused(t *testing.T) {
	e := newShadowEnv(t, shadowOpts{File: allowAll})
	if res := applyPatchCall(t, e.App, modifyA); !res.OK {
		t.Fatalf("result = %+v", res)
	}
	if p := e.UndoPlan(); p.Refusal == "" || !strings.Contains(p.Refusal, "Nothing was changed") {
		t.Errorf("UndoPlan = %+v, want a refusal", p)
	}
	if o := e.Undo(1, "x"); o.Refusal == "" {
		t.Errorf("Undo = %+v, want a refusal", o)
	}
}

// ---- Hooks ---------------------------------------------------------------------

// canaryHook is a hook for event that creates the file path when it runs. It reads
// its payload first so the runner's write to its standard input cannot fail.
func canaryHook(event, path string) config.HookConfig {
	return config.HookConfig{
		Name:    "canary-" + event,
		Event:   event,
		Run:     []string{"sh", "-c", `cat >/dev/null; : > "$1"`, "sh", path},
		Timeout: 20 * time.Second,
		OnError: config.HookOnErrorWarn,
		Source:  config.HookSourceGlobal,
	}
}

// TestShadowRunsNoHooks (layer 1 of design note section 6): an App built by New with
// cfg.Hooks set directly, so no caller clears anything, holding a session_start, a
// patch_applied, a command_finished and a session_end hook, each writing a canary
// file. The patch and the command are both approved by the file. After SetShadow no
// hook starts and no canary exists; the control, the same App and turn without
// SetShadow, writes all four, so the test can fail.
func TestShadowRunsNoHooks(t *testing.T) {
	const file = "[commands]\nallow = [\"touch *\"]\n[patches]\nlevel = \"all\"\npaths = [\"**\"]\n"
	events := []string{hook.EventSessionStart, hook.EventPatchApplied, hook.EventCommandFinished, hook.EventSessionEnd}

	// turn drives one session on an env: session start, an approved patch, an approved
	// command, session end. It returns the canary files that exist afterwards.
	turn := func(t *testing.T, shadow bool) (map[string]bool, *fileEnv) {
		dir := t.TempDir()
		canary := func(ev string) string { return filepath.Join(dir, ev) }
		var hooks config.HookList
		for _, ev := range events {
			hooks = append(hooks, canaryHook(ev, canary(ev)))
		}
		e := newShadowEnv(t, shadowOpts{
			File:      file,
			Normal:    !shadow,
			RealHooks: true,
			Mutate:    func(c *config.Config) { c.Hooks = hooks },
		})
		ctx := context.Background()

		if err := e.RunSessionStart(ctx, io.Discard); err != nil {
			t.Fatalf("RunSessionStart: %v", err)
		}
		if res := applyPatchCall(t, e.App, modifyA); !res.OK {
			t.Fatalf("approved patch: %+v", res)
		}
		e.run([]string{"touch", "ran.txt"}, "")
		if warnings := e.EndSession(ctx, EndReasonExit); len(warnings) != 0 {
			t.Errorf("EndSession warnings = %v", warnings)
		}

		found := map[string]bool{}
		for _, ev := range events {
			if _, err := os.Stat(canary(ev)); err == nil {
				found[ev] = true
			}
		}
		return found, e
	}

	// The control writes all four, so the shadow assertions below can fail.
	control, ce := turn(t, false)
	if len(control) != 4 {
		t.Fatalf("control canaries = %v, want all four of %v", control, events)
	}
	if !ce.HasSessionStartHook() {
		t.Fatal("control: the App reports no session_start hook")
	}

	found, e := turn(t, true)
	if len(found) != 0 {
		t.Errorf("hooks ran in a shadow run: canaries %v", found)
	}
	if e.HasSessionStartHook() {
		t.Error("HasSessionStartHook is true in a shadow App")
	}
	if e.hooks != nil || len(e.cfg.Hooks) != 0 {
		t.Errorf("hook host %v and list %d entries remain, want none", e.hooks != nil, len(e.cfg.Hooks))
	}
	// The turn did what the control's did, up to the hooks: the patch was proposed,
	// and the command that the file approved was refused.
	if e.ProposedCount() != 1 {
		t.Errorf("proposed = %d, want 1: the patch_applied canary would have been written", e.ProposedCount())
	}
	if e.RefusedApprovals() != 1 {
		t.Errorf("refusals = %d, want 1: the command_finished canary would have been written", e.RefusedApprovals())
	}
	if e.exists("ran.txt") {
		t.Error("the approved command ran")
	}
}
