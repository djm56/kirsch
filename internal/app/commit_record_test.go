package app

// Tests of the commit session line's two drain points (m8-d9 design 5.6, step 4d-f,
// review 5d C1): a git_commit call that returns OK after its turn was cancelled, the
// case design 3.6 counts as made, is written once, in its own turn and session,
// after its call's tool.completed and before turn.completed, whether the session
// then goes on, is replaced by /new or is closed.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tool"
)

// lateCommitTool stands in for git_commit to put a cancel after the commit. It runs
// the real tool on a context the turn's cancel does not reach (the values, the
// CommitOutcome holder among them, are kept), so the commit is made and the real
// post-check finds it. It then waits for the turn's context to be done and for hold,
// and only then returns the real result: the order of design 3.6's "a cancel that
// landed after the commit completed", in which the tool returns success after the
// agent has already answered the call as cancelled.
type lateCommitTool struct {
	real      tool.Tool
	committed chan struct{}
	hold      func()
}

// Name, Description and Schema are the real tool's.
func (l *lateCommitTool) Name() string            { return l.real.Name() }
func (l *lateCommitTool) Description() string     { return l.real.Description() }
func (l *lateCommitTool) Schema() json.RawMessage { return l.real.Schema() }

// Invoke runs the real git_commit, closes committed, waits for ctx and hold, and
// returns the real result.
func (l *lateCommitTool) Invoke(ctx context.Context, raw json.RawMessage) tool.Result {
	res := l.real.Invoke(context.WithoutCancel(ctx), raw)
	close(l.committed)
	<-ctx.Done()
	if l.hold != nil {
		l.hold()
	}
	return res
}

// installLateCommit replaces e's git_commit with a lateCommitTool over the real one.
func installLateCommit(t *testing.T, e *hkEnv, hold func()) *lateCommitTool {
	t.Helper()
	real, ok := e.reg.Get("git_commit")
	if !ok {
		t.Fatal("git_commit is not registered")
	}
	l := &lateCommitTool{real: real, committed: make(chan struct{}), hold: hold}
	e.reg.Register(l)
	return l
}

// waitClosed fails the test unless ch is closed within thirty seconds.
func waitClosed(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// heldRelease returns the channel a lateCommitTool's hold waits on and a release
// that closes it once. The release is registered with t.Cleanup too, so a test that
// fails before it releases does not strand the tool's goroutine (review 5d-f S2); it
// is registered after the env's own cleanups, so it runs before them.
func heldRelease(t *testing.T) (<-chan struct{}, func()) {
	t.Helper()
	held := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(held) }) }
	t.Cleanup(release)
	return held, release
}

// turnMarks lists the turn.started and turn.completed lines of lines in order, as
// "started N" and "completed <status>".
func turnMarks(lines []map[string]any) []string {
	var out []string
	for _, l := range lines {
		switch l["type"] {
		case "turn.started":
			out = append(out, fmt.Sprintf("started %v", l["turn"]))
		case "turn.completed":
			out = append(out, fmt.Sprintf("completed %v", l["status"]))
		}
	}
	return out
}

// busyRefusals returns the messages of the "busy" turn errors e has received.
func busyRefusals(e *hkEnv) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, m := range e.msgs {
		if te, ok := m.(event.TurnError); ok && te.Kind == "busy" {
			out = append(out, te.Message)
		}
	}
	return out
}

// liveStore returns e's live session store.
func liveStore(e *hkEnv) *session.Store {
	e.storeMu.Lock()
	defer e.storeMu.Unlock()
	return e.store
}

// linesOfSession returns the lines of session id in file order, flushing st first
// when it is not nil (pass nil once the store is closed).
func linesOfSession(t *testing.T, e *hkEnv, id string, st *session.Store) []map[string]any {
	t.Helper()
	if st != nil {
		if err := st.Flush(); err != nil {
			t.Fatalf("Flush: %v", err)
		}
	}
	matches, err := filepath.Glob(filepath.Join(e.storage, "*", id+".jsonl"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("session file of %s: %v, %v", id, matches, err)
	}
	lines, err := readSessionLines(matches[0])
	if err != nil {
		t.Fatalf("read session file: %v", err)
	}
	return lines
}

// cancelledAt is the index of the tool.completed line of call that says it was
// cancelled, or -1.
func cancelledAt(lines []map[string]any, call string) int {
	return slices.IndexFunc(lines, func(l map[string]any) bool {
		return l["type"] == "tool.completed" && l["id"] == call && l["ok"] == false && l["content"] == "cancelled"
	})
}

// lateCommitScript is the fake model of the cancel tests: a patch, the commit call
// c1 and, for a second prompt, a git_status round and a reply.
func lateCommitScript(t *testing.T, e *hkEnv) {
	t.Helper()
	useFake(e,
		provider.Turn{ToolCalls: []provider.ToolCall{patchCall(t, "p1", modifyA)}},
		provider.Turn{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "git_commit", Input: []byte(`{"message":"change a"}`)}}},
		provider.Turn{ToolCalls: []provider.ToolCall{{ID: "g1", Name: "git_status", Input: []byte(`{}`)}}},
		provider.Turn{Text: "done"},
	)
}

// checkLateLine checks that lines hold exactly one commit line, that it names HEAD
// of repo with turn 1, the subject and a.go, and that it lies after the cancelled
// tool.completed of c1 and before the first turn.completed. It returns the line's
// index.
func checkLateLine(t *testing.T, lines []map[string]any, repo string) int {
	t.Helper()
	commitAt := -1
	for i, l := range lines {
		if l["type"] != "commit" {
			continue
		}
		if commitAt >= 0 {
			t.Fatalf("a second commit line at %d: %v", i, l)
		}
		commitAt = i
	}
	completedAt := cancelledAt(lines, "c1")
	endAt := slices.IndexFunc(lines, func(l map[string]any) bool { return l["type"] == "turn.completed" })
	if commitAt < 0 || completedAt < 0 || endAt < 0 || commitAt < completedAt || commitAt > endAt {
		t.Fatalf("cancelled tool.completed of c1 at %d, commit line at %d, first turn.completed at %d; want one commit line between them", completedAt, commitAt, endAt)
	}
	if lines[endAt]["status"] != "cancelled" {
		t.Errorf("the first turn ended %v, want cancelled (the commit came after the cancel)", lines[endAt]["status"])
	}
	head := strings.TrimSpace(repoGit(t, repo, "rev-parse", "HEAD"))
	l := lines[commitAt]
	files, _ := l["files"].([]any)
	if l["turn"] != float64(1) || l["id"] != head || l["subject"] != "change a" || len(files) != 1 || files[0] != "a.go" {
		t.Errorf("commit line = %v, want turn 1, id %s, subject %q and files [a.go]", l, head, "change a")
	}
	return commitAt
}

// TestGitCommitCancelledAfterItsCommitWritesItsLine (review 5d C1): entry points
// App.Submit, App.CancelTurn and toolExecutor.Invoke. The turn is cancelled after
// git_commit made its commit and before the tool returned; the agent records the
// call as cancelled first, and only then does the tool return OK. The session file
// holds exactly one commit line, after that cancelled tool.completed and before the
// turn's turn.completed, with turn 1. A second prompt that runs a tool round does not
// write it again or move it (the old queue drained it there, with turn 2).
func TestGitCommitCancelledAfterItsCommitWritesItsLine(t *testing.T) {
	e := newNudgeEnv(t)
	setCommitIdentity(t, e.repo)
	lateCommitScript(t, e)
	held, release := heldRelease(t)
	late := installLateCommit(t, e, func() { <-held })
	id, st := e.sessionID(), liveStore(e)

	e.Submit("fix it and commit", getenvKey)
	waitClosed(t, "the commit", late.committed)
	e.CancelTurn()
	// The round is recorded, with c1 cancelled, while the tool is still held: the
	// commit is queued only after its round's record, the case C1 names.
	hkUntil(t, "the cancelled result of c1", func() bool { return cancelledAt(linesOfSession(t, e, id, st), "c1") >= 0 })
	if got := len(sessionLinesOfType(linesOfSession(t, e, id, st), "commit")); got != 0 {
		t.Fatalf("%d commit lines before the tool returned, want none", got)
	}
	release()
	hkUntil(t, "the cancelled turn to end", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return slices.ContainsFunc(e.msgs, func(m any) bool { _, ok := m.(event.TurnCancelled); return ok })
	})
	e.inFlight.Wait()
	checkLateLine(t, linesOfSession(t, e, id, st), e.repo)

	// A second prompt with a tool round: the line stays where it is, alone.
	nudgeTurn(t, e, "status")
	lines := linesOfSession(t, e, id, st)
	commitAt := checkLateLine(t, lines, e.repo)
	secondAt := slices.IndexFunc(lines, func(l map[string]any) bool { return l["type"] == "turn.started" && l["turn"] == float64(2) })
	if secondAt < 0 || secondAt < commitAt {
		t.Errorf("turn 2 starts at %d, commit line at %d; want the line in turn 1", secondAt, commitAt)
	}
	if slices.IndexFunc(lines, func(l map[string]any) bool { return l["type"] == "tool.completed" && l["id"] == "g1" }) < 0 {
		t.Fatal("the second prompt ran no tool round, so it could not show the line is not carried into one")
	}
}

// TestGitCommitLineStaysInItsSessionOnNew (review 5d C1 and W3): entry points
// App.Submit, App.NewSession and toolExecutor.Invoke. /new cancels the turn while
// git_commit is held after its commit. NewSession waits for the turn, and the turn
// waits for the call, so the line is written into the session the commit was made
// in, after the cancelled tool.completed and before turn.completed, with turn 1. The
// new session's file holds none. This replaces the drop rule of step 4d: a turn now
// owns its queue and its store, so no line can reach another session.
func TestGitCommitLineStaysInItsSessionOnNew(t *testing.T) {
	e := newNudgeEnv(t)
	setCommitIdentity(t, e.repo)
	lateCommitScript(t, e)
	held, release := heldRelease(t)
	late := installLateCommit(t, e, func() { <-held })
	oldID, oldStore := e.sessionID(), liveStore(e)

	e.Submit("fix it and commit", getenvKey)
	waitClosed(t, "the commit", late.committed)
	done := make(chan error, 1)
	go func() { done <- e.NewSession(getenvKey) }()
	hkUntil(t, "the cancelled result of c1", func() bool { return cancelledAt(linesOfSession(t, e, oldID, oldStore), "c1") >= 0 })
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("NewSession: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("NewSession did not return")
	}

	newID := e.sessionID()
	if newID == oldID {
		t.Fatal("NewSession kept the session id")
	}
	checkLateLine(t, linesOfSession(t, e, oldID, nil), e.repo)
	if got := len(sessionLinesOfType(linesOfSession(t, e, newID, liveStore(e)), "commit")); got != 0 {
		t.Errorf("the new session holds %d commit lines, want none", got)
	}
}

// TestCloseWaitsForASettlingCommit (review 5d C1, quit): entry points App.Submit,
// App.Close and toolExecutor.Invoke. Close cancels the turn while git_commit is held
// after its commit for longer than closeGrace. Close waits the extra
// commitCloseGrace for the turn, so the line is in the closed session's file, after
// the cancelled tool.completed and before turn.completed, with turn 1.
func TestCloseWaitsForASettlingCommit(t *testing.T) {
	e := newNudgeEnv(t)
	setCommitIdentity(t, e.repo)
	lateCommitScript(t, e)
	late := installLateCommit(t, e, func() { <-time.After(closeGrace + 500*time.Millisecond) })
	id := e.sessionID()

	e.Submit("fix it and commit", getenvKey)
	waitClosed(t, "the commit", late.committed)
	e.Close()
	checkLateLine(t, linesOfSession(t, e, id, nil), e.repo)
	if got := e.commitsLive.Load(); got != 0 {
		t.Errorf("live commit calls after Close = %d, want 0", got)
	}
}

// TestPromptWhileACancelledTurnSettlesIsRefused (review 5d-f W1): entry points
// App.Submit, App.CancelTurn, App.CommitSettling and RunTurn. A turn is cancelled
// while git_commit is held after its commit, so the turn waits in finish. A second
// prompt sent then, without waiting for TurnCancelled or inFlight (as the TUI let a
// user do before step 4d-fp), is refused as busy, says it waits on git_commit, and
// starts no turn: no turn.started 2 appears and the held turn is not cut off.
// Control: once the cancelled turn has ended, the same prompt runs as turn 2, and the
// session lines pair each turn.completed with its own turn.
func TestPromptWhileACancelledTurnSettlesIsRefused(t *testing.T) {
	e := newNudgeEnv(t)
	setCommitIdentity(t, e.repo)
	lateCommitScript(t, e)
	held, release := heldRelease(t)
	late := installLateCommit(t, e, func() { <-held })
	id, st := e.sessionID(), liveStore(e)

	e.Submit("fix it and commit", getenvKey)
	waitClosed(t, "the commit", late.committed)
	e.CancelTurn()
	hkUntil(t, "the cancelled result of c1", func() bool { return cancelledAt(linesOfSession(t, e, id, st), "c1") >= 0 })
	if !e.CommitSettling() {
		t.Fatal("CommitSettling is false while git_commit is held")
	}

	e.Submit("status", getenvKey)
	hkUntil(t, "the refusal of the second prompt", func() bool { return len(busyRefusals(e)) > 0 })
	if got := busyRefusals(e)[0]; !strings.Contains(got, "git_commit") {
		t.Errorf("refusal = %q, want it to say it waits on git_commit", got)
	}
	if marks := turnMarks(linesOfSession(t, e, id, st)); !slices.Equal(marks, []string{"started 1"}) {
		t.Fatalf("turn lines while the commit settles = %v, want only [started 1]", marks)
	}

	release()
	hkUntil(t, "the cancelled turn to end", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return slices.ContainsFunc(e.msgs, func(m any) bool { _, ok := m.(event.TurnCancelled); return ok })
	})
	e.inFlight.Wait()
	if e.CommitSettling() {
		t.Error("CommitSettling is still true after the turn ended")
	}

	nudgeTurn(t, e, "status")
	lines := linesOfSession(t, e, id, st)
	checkLateLine(t, lines, e.repo)
	want := []string{"started 1", "completed cancelled", "started 2", "completed success"}
	if marks := turnMarks(lines); !slices.Equal(marks, want) {
		t.Errorf("turn lines = %v, want %v", marks, want)
	}
	if n := len(busyRefusals(e)); n != 1 {
		t.Errorf("%d busy refusals, want 1 (the control prompt must run)", n)
	}
}

// TestCloseHurryEndsTheCommitWait (review 5d-f W2): entry points App.Submit,
// App.CloseHurry and toolExecutor.Invoke. With git_commit held after its commit, a
// CloseHurry given a context that is already done returns while the call is still
// held, within closeGrace plus half of commitCloseGrace: it does not wait out
// commitCloseGrace. Control: CloseHurry with a context that is
// not done does not return within closeGrace and a second while the call is held,
// and writes the commit line once it is released.
func TestCloseHurryEndsTheCommitWait(t *testing.T) {
	t.Run("hurried", func(t *testing.T) {
		e := newNudgeEnv(t)
		setCommitIdentity(t, e.repo)
		lateCommitScript(t, e)
		held, release := heldRelease(t)
		late := installLateCommit(t, e, func() { <-held })

		e.Submit("fix it and commit", getenvKey)
		waitClosed(t, "the commit", late.committed)
		hurry, cancel := context.WithCancel(context.Background())
		cancel()
		closed := make(chan struct{})
		go func() {
			e.CloseHurry(hurry)
			close(closed)
		}()
		// Close's own grace is closeGrace; the commit wait would add commitCloseGrace.
		// Half of that is the bound: far above closeGrace, far below the full wait.
		select {
		case <-closed:
		case <-time.After(closeGrace + commitCloseGrace/2):
			t.Fatal("a hurried CloseHurry still waited for the settling git_commit call")
		}
		release()
		e.inFlight.Wait()
	})

	t.Run("control", func(t *testing.T) {
		e := newNudgeEnv(t)
		setCommitIdentity(t, e.repo)
		lateCommitScript(t, e)
		held, release := heldRelease(t)
		late := installLateCommit(t, e, func() { <-held })
		id := e.sessionID()

		e.Submit("fix it and commit", getenvKey)
		waitClosed(t, "the commit", late.committed)
		closed := make(chan struct{})
		go func() {
			e.CloseHurry(context.Background())
			close(closed)
		}()
		select {
		case <-closed:
			t.Fatal("CloseHurry with no hurry returned while git_commit was held")
		case <-time.After(closeGrace + time.Second):
		}
		release()
		waitClosed(t, "CloseHurry", closed)
		checkLateLine(t, linesOfSession(t, e, id, nil), e.repo)
	})
}

// TestTurnCommitsSealsAndWaits: entry points turnCommits.begin, end and finish.
// finish does not return while a begun call has not ended; after it, begin refuses
// and the live count is back to zero. A nil turnCommits begins (a call outside a
// turn) and does nothing else. Control: before finish, begin admits a call.
func TestTurnCommitsSealsAndWaits(t *testing.T) {
	var nilTC *turnCommits
	if !nilTC.begin() {
		t.Error("a nil turnCommits refused a call")
	}
	nilTC.end(&tool.CommitOutcome{ID: "x"})
	nilTC.drain()
	nilTC.finish()

	var live, running atomic.Int64
	tc := newTurnCommits(nil, 1, &live, &running)
	if !tc.begin() {
		t.Fatal("control: begin refused before finish")
	}
	if got := live.Load(); got != 1 {
		t.Fatalf("live = %d after begin, want 1", got)
	}
	if got := running.Load(); got != 1 {
		t.Fatalf("running = %d after begin, want 1", got)
	}
	done := make(chan struct{})
	go func() {
		tc.finish()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("finish returned while a call was running")
	case <-time.After(50 * time.Millisecond):
	}
	tc.end(&tool.CommitOutcome{ID: "x"})
	if got := running.Load(); got != 0 {
		t.Errorf("running = %d after end, want 0", got)
	}
	waitClosed(t, "finish", done)
	if tc.begin() {
		t.Error("begin admitted a call after finish")
	}
	if got := live.Load(); got != 0 {
		t.Errorf("live = %d after finish, want 0", got)
	}
	// Review 5d-f S1: a second finish takes nothing off the live count again.
	tc.finish()
	if got := live.Load(); got != 0 {
		t.Errorf("live = %d after a second finish, want 0", got)
	}
}

// TestGitCommitAfterItsTurnEndedRunsNothing: entry point toolExecutor.Invoke with a
// context whose turn has finished. The call is refused as cancelled and git_commit
// does not run: HEAD stays. Control: the same call under a turn that has not
// finished commits.
func TestGitCommitAfterItsTurnEndedRunsNothing(t *testing.T) {
	e := newCommitEnv(t, map[string]string{"a.go": "package main\n"})
	e.mustApply(modifyA)
	head := repoGit(t, e.repo, "rev-parse", "HEAD")

	ended := newTurnCommits(nil, 1, &e.a.commitsLive, &e.a.commitsRunning)
	ended.finish()
	res := invokeTool(withTurnCommits(context.Background(), ended), e.a, "git_commit", map[string]any{"message": "late"})
	if res.OK || res.ErrorKind != string(tool.KindCancelled) || res.Content != "cancelled: the turn has ended" {
		t.Errorf("git_commit after its turn = %+v, want the turn-ended cancel", res)
	}
	if got := repoGit(t, e.repo, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved from %s to %s for a refused call", strings.TrimSpace(head), strings.TrimSpace(got))
	}

	open := newTurnCommits(nil, 1, &e.a.commitsLive, &e.a.commitsRunning)
	if res := invokeTool(withTurnCommits(context.Background(), open), e.a, "git_commit", map[string]any{"message": "on time"}); !res.OK {
		t.Fatalf("control: git_commit in an open turn failed: %+v", res)
	}
	open.finish()
	if got := repoGit(t, e.repo, "rev-parse", "HEAD"); got == head {
		t.Error("control: HEAD did not move")
	}
	if got := e.a.commitsLive.Load(); got != 0 {
		t.Errorf("live commit calls = %d, want 0", got)
	}
}
