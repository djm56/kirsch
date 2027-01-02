package tui

// Tests for /undo in the TUI (m8-d6 step 3c, design note 4.1 and 12): the slash
// command, its confirm, the notices, and the guard that keeps /new out while an
// undo is open. The callbacks are stubs; the app side is tested in internal/app.

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/command"
)

// undoStub records the calls of the UndoPlan and Undo callbacks.
type undoStub struct {
	plan        UndoPlanMsg
	result      UndoResultMsg
	planCalls   atomic.Int32
	undoCalls   atomic.Int32
	gotSeq      atomic.Int32
	gotSession  atomic.Value // string
	planRelease chan struct{}
}

// wire sets the model's two callbacks to the stub.
func (s *undoStub) wire(m *Model) {
	m.UndoPlan = func() UndoPlanMsg {
		s.planCalls.Add(1)
		if s.planRelease != nil {
			<-s.planRelease
		}
		return s.plan
	}
	m.Undo = func(seq int, session string) UndoResultMsg {
		s.undoCalls.Add(1)
		s.gotSeq.Store(int32(seq))
		s.gotSession.Store(session)
		return s.result
	}
}

// planOf returns the one UndoPlanMsg the command produced.
func planOf(t *testing.T, cmd tea.Cmd) UndoPlanMsg {
	t.Helper()
	var plans []UndoPlanMsg
	for _, msg := range runCmd(cmd) {
		if p, ok := msg.(UndoPlanMsg); ok {
			plans = append(plans, p)
		}
	}
	if len(plans) != 1 {
		t.Fatalf("the command produced %d UndoPlanMsg, want 1", len(plans))
	}
	return plans[0]
}

// resultOf returns the one UndoResultMsg the command produced.
func resultOf(t *testing.T, cmd tea.Cmd) UndoResultMsg {
	t.Helper()
	var results []UndoResultMsg
	for _, msg := range runCmd(cmd) {
		if r, ok := msg.(UndoResultMsg); ok {
			results = append(results, r)
		}
	}
	if len(results) != 1 {
		t.Fatalf("the command produced %d UndoResultMsg, want 1", len(results))
	}
	return results[0]
}

// threeFilePlan is a plan of checkpoint 2 in session "s-1".
func threeFilePlan() UndoPlanMsg {
	return UndoPlanMsg{Seq: 2, Session: "s-1", Files: []string{"a.txt", "dir/b.txt", "c.txt"}}
}

// TestUndoCommandConfirmFlow: entry point /undo typed into the composer. The plan
// runs in a Cmd and not on the Update goroutine, its answer becomes a notice
// listing the files and a confirm, `y` runs Undo(seq, session) in a Cmd with the
// seq and session the plan named, and the result is the notice.
func TestUndoCommandConfirmFlow(t *testing.T) {
	m := readyModel(t)
	stub := &undoStub{plan: threeFilePlan(), result: UndoResultMsg{Restored: 3, Files: []string{"a.txt", "dir/b.txt", "c.txt"}}}
	stub.wire(&m)

	m, cmd := submitSlash(t, m, "/undo")
	if stub.planCalls.Load() != 0 {
		t.Fatal("UndoPlan ran on the Update goroutine")
	}
	if !m.busy.Active || m.busy.Verb != "undoing" || !m.undoPending {
		t.Errorf("after /undo: busy = %+v, undoPending = %v, want busy undoing", m.busy, m.undoPending)
	}
	if !m.spinnerAlive {
		t.Error("/undo scheduled no spinner tick")
	}

	plan := planOf(t, cmd)
	if stub.planCalls.Load() != 1 {
		t.Fatalf("UndoPlan calls = %d, want 1", stub.planCalls.Load())
	}
	m = drive(m, plan)
	if m.mode() != ModeConfirm || m.confirm == nil || m.confirm.Action != ConfirmUndo {
		t.Fatalf("mode = %v, confirm = %+v, want the undo confirm", m.mode(), m.confirm)
	}
	if m.confirm.Prompt != "Undo the last patch (3 files)?" || m.confirm.Payload != "2" || m.confirm.Session != "s-1" {
		t.Errorf("confirm = %+v", m.confirm)
	}
	if got := lastNotice(t, m); got != "the last patch changed 3 files: a.txt, dir/b.txt, c.txt" {
		t.Errorf("notice = %q", got)
	}
	if !m.busy.Active {
		t.Error("busy cleared while the confirm is open")
	}
	if stub.undoCalls.Load() != 0 {
		t.Fatal("Undo ran before the user pressed y")
	}

	next, cmd := m.Update(key('y'))
	m = next.(Model)
	if stub.undoCalls.Load() != 0 {
		t.Fatal("Undo ran on the Update goroutine")
	}
	if m.confirm != nil || !m.busy.Active || m.busy.Verb != "undoing" || !m.undoPending {
		t.Errorf("after y: confirm = %+v, busy = %+v, undoPending = %v", m.confirm, m.busy, m.undoPending)
	}
	res := resultOf(t, cmd)
	if stub.undoCalls.Load() != 1 || stub.gotSeq.Load() != 2 || stub.gotSession.Load() != "s-1" {
		t.Errorf("Undo called %d times with seq %d and session %v, want once with 2 and s-1",
			stub.undoCalls.Load(), stub.gotSeq.Load(), stub.gotSession.Load())
	}
	m = drive(m, res)
	if m.busy.Active || m.undoPending {
		t.Errorf("after the result: busy = %+v, undoPending = %v", m.busy, m.undoPending)
	}
	want := "undid the last patch: restored 3 files: a.txt, dir/b.txt, c.txt; the model has not been told"
	if got := lastNotice(t, m); got != want {
		t.Errorf("notice = %q, want %q", got, want)
	}
}

// TestUndoConfirmDeclineChangesNothing: `n` and Esc at the confirm run no Undo,
// clear busy and say the undo was cancelled.
func TestUndoConfirmDeclineChangesNothing(t *testing.T) {
	for name, decline := range map[string]tea.KeyMsg{"n": key('n'), "esc": keyType(tea.KeyEsc)} {
		t.Run(name, func(t *testing.T) {
			m := readyModel(t)
			stub := &undoStub{plan: threeFilePlan()}
			stub.wire(&m)
			m, cmd := submitSlash(t, m, "/undo")
			m = drive(m, planOf(t, cmd))
			if m.confirm == nil {
				t.Fatal("no confirm")
			}
			m = drive(m, decline)
			if m.confirm != nil || m.busy.Active || m.undoPending {
				t.Errorf("after %s: confirm = %+v, busy = %+v, undoPending = %v", name, m.confirm, m.busy, m.undoPending)
			}
			if stub.undoCalls.Load() != 0 {
				t.Errorf("Undo ran after %s", name)
			}
			if got := lastNotice(t, m); got != "undo cancelled" {
				t.Errorf("notice = %q, want \"undo cancelled\"", got)
			}
			// The composer takes input again.
			m = drive(m, key('h'))
			if m.comp.Value() != "h" {
				t.Errorf("composer = %q, want it to take input after the decline", m.comp.Value())
			}
		})
	}
}

// TestUndoConfirmListsAtMostEightFiles: a plan of ten files lists eight and says
// "and 2 more", with each name cleaned as a single line.
func TestUndoConfirmListsAtMostEightFiles(t *testing.T) {
	m := readyModel(t)
	var files []string
	for _, n := range []string{"f0", "f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9\x1b[31m"} {
		files = append(files, n+".txt")
	}
	stub := &undoStub{plan: UndoPlanMsg{Seq: 1, Session: "s", Files: files}}
	stub.wire(&m)
	m, cmd := submitSlash(t, m, "/undo")
	m = drive(m, planOf(t, cmd))
	got := lastNotice(t, m)
	if !strings.Contains(got, "10 files: f0.txt, f1.txt") || !strings.Contains(got, "f7.txt and 2 more") {
		t.Errorf("notice = %q", got)
	}
	if strings.Contains(got, "f8") || strings.Contains(got, "\x1b") {
		t.Errorf("notice %q lists past eight or carries an escape byte", got)
	}
	if m.confirm == nil || m.confirm.Prompt != "Undo the last patch (10 files)?" {
		t.Errorf("confirm = %+v", m.confirm)
	}
}

// TestUndoPlanRefusalIsANotice: a refusal from the plan is shown as it is, no
// confirm opens, and busy clears.
func TestUndoPlanRefusalIsANotice(t *testing.T) {
	m := readyModel(t)
	stub := &undoStub{plan: UndoPlanMsg{Refusal: "nothing to undo: no patch has been applied in this session"}}
	stub.wire(&m)
	m, cmd := submitSlash(t, m, "/undo")
	m = drive(m, planOf(t, cmd))
	if m.confirm != nil || m.busy.Active || m.undoPending {
		t.Errorf("confirm = %+v, busy = %+v, undoPending = %v after a refusal", m.confirm, m.busy, m.undoPending)
	}
	if got := lastNotice(t, m); got != stub.plan.Refusal {
		t.Errorf("notice = %q, want the refusal", got)
	}
}

// TestUndoResultRefusalIsANotice: a refusal from Undo (the session changed, a file
// changed) is shown as it is and busy clears.
func TestUndoResultRefusalIsANotice(t *testing.T) {
	m := readyModel(t)
	stub := &undoStub{
		plan:   threeFilePlan(),
		result: UndoResultMsg{Refusal: "cannot undo: the session changed since the list was shown; run /undo again. Nothing was changed."},
	}
	stub.wire(&m)
	m, cmd := submitSlash(t, m, "/undo")
	m = drive(m, planOf(t, cmd))
	next, cmd := m.Update(key('y'))
	m = drive(next.(Model), resultOf(t, cmd))
	if m.busy.Active || m.undoPending {
		t.Errorf("busy = %+v, undoPending = %v after the result", m.busy, m.undoPending)
	}
	if got := lastNotice(t, m); got != stub.result.Refusal {
		t.Errorf("notice = %q, want the refusal", got)
	}
}

// TestUndoBusyRefused: while a turn runs /undo is refused, and no callback runs.
func TestUndoBusyRefused(t *testing.T) {
	m := readyModel(t)
	stub := &undoStub{plan: threeFilePlan()}
	stub.wire(&m)
	m.busy = Busy{Active: true, Verb: "thinking"}
	// The composer is closed while busy, so the command is run as submit would.
	next, cmd := m.runSlash("undo", "", m.layout())
	m = next.(Model)
	if got := lastNotice(t, m); got != "cannot undo while a turn is running" {
		t.Errorf("notice = %q", got)
	}
	if cmd != nil || stub.planCalls.Load() != 0 || m.undoPending {
		t.Errorf("a refused /undo ran something: cmd %v, plan calls %d, undoPending %v", cmd != nil, stub.planCalls.Load(), m.undoPending)
	}
}

// TestUndoNotAvailable: with no route wired /undo says so and starts nothing.
func TestUndoNotAvailable(t *testing.T) {
	m := readyModel(t)
	m, cmd := submitSlash(t, m, "/undo")
	if got := lastNotice(t, m); got != "undo not available" {
		t.Errorf("notice = %q", got)
	}
	if cmd != nil && len(runCmd(cmd)) != 0 {
		t.Error("/undo with no route returned a command that produced a message")
	}
	if m.busy.Active || m.undoPending {
		t.Errorf("busy = %+v, undoPending = %v", m.busy, m.undoPending)
	}
}

// TestUndoTakesNoArguments: `/undo x` shows the usage hint, adds nothing to the
// transcript and does not run the plan.
func TestUndoTakesNoArguments(t *testing.T) {
	m := readyModel(t)
	stub := &undoStub{plan: threeFilePlan()}
	stub.wire(&m)
	before := len(m.tr.Items())
	m, cmd := submitSlash(t, m, "/undo x")
	if m.comp.Hint != "/undo takes no arguments" {
		t.Errorf("hint = %q", m.comp.Hint)
	}
	if len(m.tr.Items()) != before || cmd != nil || stub.planCalls.Load() != 0 || m.busy.Active || m.undoPending {
		t.Errorf("/undo x changed state: items %d (was %d), cmd %v, plan calls %d, busy %+v", len(m.tr.Items()), before, cmd != nil, stub.planCalls.Load(), m.busy)
	}
}

// TestUndoDoesNotRunPlanOnUpdateGoroutine: the plan blocks until released, and
// Update returns first with a command; the plan runs only when the command does.
func TestUndoDoesNotRunPlanOnUpdateGoroutine(t *testing.T) {
	m := readyModel(t)
	stub := &undoStub{plan: threeFilePlan(), planRelease: make(chan struct{})}
	stub.wire(&m)
	m, cmd := submitSlash(t, m, "/undo") // would hang here if it ran the plan inline
	if cmd == nil {
		t.Fatal("/undo returned no command")
	}
	if stub.planCalls.Load() != 0 {
		t.Fatal("the plan ran before its command did")
	}
	close(stub.planRelease)
	planOf(t, cmd)
	if stub.planCalls.Load() != 1 {
		t.Errorf("plan calls = %d, want 1", stub.planCalls.Load())
	}
	_ = m
}

// TestUndoOpenConfirmBlocksNewSession (review 4b, W-6): while the confirm is open
// /new typed into the composer does nothing, and NewSession is never called, so
// the session cannot change under the plan on screen.
func TestUndoOpenConfirmBlocksNewSession(t *testing.T) {
	m := readyModel(t)
	stub := &undoStub{plan: threeFilePlan()}
	stub.wire(&m)
	ns := &newSessionStub{}
	m.NewSession = ns.fn

	m, cmd := submitSlash(t, m, "/undo")
	m = drive(m, planOf(t, cmd))
	if m.mode() != ModeConfirm {
		t.Fatalf("mode = %v, want the confirm", m.mode())
	}
	// "/new" and Enter. The confirm takes only y, n and Esc: '/', 'e' and 'w' do
	// nothing, and Enter does nothing, so the line never reaches the composer.
	for _, k := range []tea.KeyMsg{key('/'), key('e'), key('w'), keyType(tea.KeyEnter)} {
		next, c := m.Update(k)
		m = next.(Model)
		if c != nil {
			t.Errorf("key %v at the confirm returned a command", k)
		}
		if m.confirm == nil || m.mode() != ModeConfirm {
			t.Fatalf("key %v closed the confirm", k)
		}
	}
	if m.comp.Value() != "" {
		t.Errorf("composer = %q, want the confirm to take no text", m.comp.Value())
	}
	if ns.calls.Load() != 0 {
		t.Errorf("NewSession ran %d time(s) while the undo confirm was open", ns.calls.Load())
	}
	if stub.undoCalls.Load() != 0 {
		t.Error("Undo ran")
	}
}

// TestUndoPendingRefusesNewSession: with the undo in flight (plan running) and
// busy cleared by some stray message, /new is still refused and NewSession is not
// called; the undo's result then ends it.
func TestUndoPendingRefusesNewSession(t *testing.T) {
	m := readyModel(t)
	stub := &undoStub{plan: threeFilePlan()}
	stub.wire(&m)
	ns := &newSessionStub{}
	m.NewSession = ns.fn

	m, cmd := submitSlash(t, m, "/undo")
	m.busy = Busy{} // a late message cleared busy; the composer is open again
	m, ncmd := submitSlash(t, m, "/new")
	if ns.calls.Load() != 0 || len(runCmd(ncmd)) != 0 {
		t.Errorf("/new ran during an undo: NewSession calls %d", ns.calls.Load())
	}
	if got := lastNotice(t, m); got != "cannot start a new session while /undo is running" {
		t.Errorf("notice = %q", got)
	}
	if m.confirm != nil {
		t.Error("/new opened a confirm during an undo")
	}
	m = drive(m, planOf(t, cmd))
	if m.confirm == nil {
		t.Error("the plan's confirm did not open after the refused /new")
	}
}

// TestUndoEscDuringUndoKeepsBusy: Esc while the undo runs does not reach Cancel
// and does not clear busy; the result message ends it.
func TestUndoEscDuringUndoKeepsBusy(t *testing.T) {
	m := readyModel(t)
	stub := &undoStub{plan: threeFilePlan(), result: UndoResultMsg{Restored: 1, Files: []string{"a.txt"}}}
	stub.wire(&m)
	var cancelled atomic.Int32
	m.Cancel = func() { cancelled.Add(1) }

	m, cmd := submitSlash(t, m, "/undo")
	m = drive(m, keyType(tea.KeyEsc))
	if cancelled.Load() != 0 || !m.busy.Active || !m.undoPending {
		t.Errorf("Esc during the plan: Cancel calls %d, busy %+v, undoPending %v", cancelled.Load(), m.busy, m.undoPending)
	}
	m = drive(m, planOf(t, cmd))
	next, cmd := m.Update(key('y'))
	m = drive(next.(Model), keyType(tea.KeyEsc))
	if cancelled.Load() != 0 || !m.busy.Active || !m.undoPending {
		t.Errorf("Esc during the restore: Cancel calls %d, busy %+v, undoPending %v", cancelled.Load(), m.busy, m.undoPending)
	}
	m = drive(m, resultOf(t, cmd))
	if m.busy.Active || m.undoPending {
		t.Errorf("busy %+v, undoPending %v after the result", m.busy, m.undoPending)
	}
}

// TestUndoConfirmBadPayloadIsCancelled: a confirm whose payload is not a checkpoint
// number is never run; the undo is cancelled.
func TestUndoConfirmBadPayloadIsCancelled(t *testing.T) {
	for _, payload := range []string{"", "x", "-1", "0", "1.5"} {
		m := readyModel(t)
		stub := &undoStub{plan: threeFilePlan()}
		stub.wire(&m)
		m.undoPending = true
		m.busy = Busy{Active: true, Verb: "undoing"}
		m.askConfirm(ConfirmState{Prompt: "Undo?", Action: ConfirmUndo, Payload: payload, Session: "s-1"})
		next, cmd := m.Update(key('y'))
		m = next.(Model)
		if cmd != nil && len(runCmd(cmd)) != 0 {
			t.Errorf("payload %q: a command ran", payload)
		}
		if stub.undoCalls.Load() != 0 || m.busy.Active || m.undoPending {
			t.Errorf("payload %q: Undo calls %d, busy %+v, undoPending %v", payload, stub.undoCalls.Load(), m.busy, m.undoPending)
		}
		if got := lastNotice(t, m); got != "undo cancelled" {
			t.Errorf("payload %q: notice = %q", payload, got)
		}
	}
}

// TestUndoInCommandListAndHelp: /undo completes from a prefix, is in the built-in
// list the loader receives, and is on the help overlay.
func TestUndoInCommandListAndHelp(t *testing.T) {
	if got, ok := completeSlash("und"); !ok || got != "undo" {
		t.Errorf("completeSlash(und) = %q, %v, want undo, true", got, ok)
	}
	found := false
	for _, c := range SlashCommands {
		found = found || c == "undo"
	}
	if !found {
		t.Error("undo is not in SlashCommands")
	}
	if !strings.Contains(strings.Join(helpLines(), "\n"), "/undo") {
		t.Error("the help overlay does not list /undo")
	}
	m := readyModel(t)
	m, _ = submitSlash(t, m, "/help")
	if m.modal == nil || !strings.Contains(strings.Join(m.modal.Lines, "\n"), "/undo") {
		t.Error("/help opens no overlay that lists /undo")
	}
}

// TestCustomCommandNamedUndoIsShadowed: a custom undo.md is skipped with the
// built-in warning, because /undo is a built-in now; the other file loads.
func TestCustomCommandNamedUndoIsShadowed(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"undo.md", "other.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("body"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmds, warns := command.Load(dir, "", "", SlashCommands)
	if len(cmds) != 1 || cmds[0].Name != "other" {
		t.Errorf("commands = %+v, want only other", cmds)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "/undo is already taken by built-in /undo") {
		t.Errorf("warnings = %q, want undo.md refused as taken by the built-in", warns)
	}
	// Typed into a model that somehow holds a custom "undo", the built-in wins.
	m := readyModel(t)
	m.custom = []command.Command{{Name: "undo", Body: "custom body", Source: command.SourceGlobal}}
	var sent []string
	m.Submit = func(text string) { sent = append(sent, text) }
	m, _ = submitSlash(t, m, "/undo")
	if len(sent) != 0 {
		t.Errorf("the custom undo was sent to the model: %q", sent)
	}
	if got := lastNotice(t, m); got != "undo not available" {
		t.Errorf("notice = %q, want the built-in's", got)
	}
}

// TestUndoHoldsBusyAgainstLateMessages: a message from the cancelled turn that
// arrives while an undo is pending cannot clear busy, so Enter still cannot reach
// Submit. The hold covers the plan, the open confirm and the restore.
func TestUndoHoldsBusyAgainstLateMessages(t *testing.T) {
	m := readyModel(t)
	stub := &undoStub{plan: threeFilePlan()}
	stub.wire(&m)
	m, _ = submitSlash(t, m, "/undo")
	m = drive(m, TurnCompleteMsg{})
	if !m.busy.Active || m.busy.Verb != "undoing" || !m.undoPending {
		t.Fatalf("a late TurnCompleteMsg during the plan: busy = %+v, undoPending = %v", m.busy, m.undoPending)
	}
	m = drive(m, threeFilePlan())
	m = drive(m, TurnCompleteMsg{})
	if m.confirm == nil || !m.busy.Active || m.busy.Verb != "undoing" || !m.undoPending {
		t.Errorf("a late TurnCompleteMsg with the confirm open: confirm = %+v, busy = %+v, undoPending = %v", m.confirm, m.busy, m.undoPending)
	}
	// A late message during the restore (after y, before the result) is held too.
	next, _ := m.Update(key('y'))
	m = next.(Model)
	m = drive(m, TurnCompleteMsg{})
	if !m.busy.Active || m.busy.Verb != "undoing" || !m.undoPending {
		t.Errorf("a late TurnCompleteMsg during the restore: busy = %+v, undoPending = %v", m.busy, m.undoPending)
	}
	// The result is not held: it ends the undo.
	m = drive(m, UndoResultMsg{Restored: 3, Files: []string{"a.txt"}})
	if m.busy.Active || m.undoPending {
		t.Errorf("after the result: busy = %+v, undoPending = %v", m.busy, m.undoPending)
	}
}

// TestStaleUndoResultKeepsOtherBusy: an UndoResultMsg that arrives with no undo
// pending (a stale one) goes through Update and leaves a "thinking" busy alone.
func TestStaleUndoResultKeepsOtherBusy(t *testing.T) {
	m := readyModel(t)
	m.busy = Busy{Active: true, Verb: "thinking"}
	m = drive(m, UndoResultMsg{Restored: 3, Files: []string{"a.txt"}})
	if !m.busy.Active || m.busy.Verb != "thinking" || m.undoPending {
		t.Errorf("a stale result: busy = %+v, undoPending = %v, want busy thinking kept", m.busy, m.undoPending)
	}
}

// TestUndoRefusedWhileUndoPending: a second /undo while one is open is refused,
// starts no plan, and leaves the first undo's state as it was.
func TestUndoRefusedWhileUndoPending(t *testing.T) {
	m := readyModel(t)
	stub := &undoStub{plan: threeFilePlan()}
	stub.wire(&m)
	m, _ = submitSlash(t, m, "/undo")
	next, cmd := m.runSlash("undo", "", m.layout())
	m = next.(Model)
	if got := lastNotice(t, m); got != "an undo is already in progress" {
		t.Errorf("notice = %q", got)
	}
	if cmd != nil || stub.planCalls.Load() != 0 {
		t.Errorf("a second /undo ran something: cmd %v, plan calls %d", cmd != nil, stub.planCalls.Load())
	}
	if !m.busy.Active || m.busy.Verb != "undoing" || !m.undoPending {
		t.Errorf("the first undo's state changed: busy = %+v, undoPending = %v", m.busy, m.undoPending)
	}
}

// TestEndUndoClearsOnlyItsOwnBusy: ending an undo clears the "undoing" busy it
// set, and leaves any other busy state alone.
func TestEndUndoClearsOnlyItsOwnBusy(t *testing.T) {
	m := readyModel(t)
	m.undoPending = true
	m.busy = Busy{Active: true, Verb: "thinking"}
	m.endUndo()
	if m.undoPending || !m.busy.Active || m.busy.Verb != "thinking" {
		t.Errorf("endUndo over another busy: busy = %+v, undoPending = %v, want busy thinking kept", m.busy, m.undoPending)
	}
	m.undoPending = true
	m.busy = Busy{Active: true, Verb: "undoing"}
	m.endUndo()
	if m.undoPending || m.busy.Active {
		t.Errorf("endUndo over its own busy: busy = %+v, undoPending = %v", m.busy, m.undoPending)
	}
}
