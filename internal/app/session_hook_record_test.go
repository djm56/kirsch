package app

// Tests for m85-d3: a session file that holds hook lines and no turn is kept,
// index.json is still put back to the last session that holds turns, and
// restorePoint steps over a kept file (plan D9, H21).
//
// Entry points: NewSession, StartNewSession and Close, as the /new callback and
// the quit path call them. The hook lines are written with Store.RecordHookRan
// and Store.RecordReadOnly directly, since nothing in the App calls them yet
// (m85-d4 does).

import (
	"errors"
	"os"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/session"
)

// recordHookLines writes a hook_ran line and a read_only line on a's live store
// and flushes them, so the file holds hook lines and no turn.
func recordHookLines(t *testing.T, a *App) {
	t.Helper()
	a.storeMu.Lock()
	store := a.store
	a.storeMu.Unlock()
	store.RecordHookRan("gate", "session_start", "project", 3, 40, "exit status 3")
	store.RecordReadOnly("gate", "session_start", "exit status 3")
	if err := store.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
}

// liveSessionPath returns the path of a's open session file.
func liveSessionPath(a *App) string {
	return session.SessionPath(a.layout.Root, a.layout.Workspace, a.currentSessionID)
}

// requireOnDisk fails the test unless the file at path exists.
func requireOnDisk(t *testing.T, path, what string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("%s was lost: %v", what, err)
	}
}

// requireGone fails the test unless the file at path does not exist.
func requireGone(t *testing.T, path, what string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s should be gone, stat err = %v", what, err)
	}
}

// requireResumeOpens starts a second App on the same state root and checks that
// ResumeLastSession opens the session wantID, the one `kirsch resume` would
// open.
func requireResumeOpens(t *testing.T, e *compactionEnv, wantID string) {
	t.Helper()
	b := clearGrantsApp(t, e.dir)
	defer b.Close()
	if err := b.ResumeLastSession(); err != nil {
		t.Fatalf("ResumeLastSession: %v", err)
	}
	if b.currentSessionID != wantID {
		t.Errorf("resume opened session %q, want the last session with turns %q", b.currentSessionID, wantID)
	}
}

// The resume after a blocked start and after a refused /new is covered by
// TestResumeAfterBlockedStartOpensLastRealSession (hooks_failure_test.go) and
// TestResumeAfterRefusedNewSessionOpensLastRealSession (hooks_new_test.go); the
// plan's Test plan row "Session file kept (C2, N4)" names them. The resume half is
// covered here by requireResumeOpens in the tests below.

// TestAbandonKeepsFileWithHookRanAndRestoresIndex: a /new session that holds
// hook lines and no turn is kept on quit while index.json goes back to the
// seeded session, and a fresh App resumes the seeded session. Controls: a /new
// session with only a model_changed line is removed (the v0.3.0 behaviour), and
// one with a hook line and a user message keeps the index on itself.
func TestAbandonKeepsFileWithHookRanAndRestoresIndex(t *testing.T) {
	t.Run("hook_ran and read_only only", func(t *testing.T) {
		e := newCompactionEnv(t, 8192)
		e.seed(2, manualSeedTokens)
		oldID, oldPath := e.a.currentSessionID, e.logPath()
		workspace := e.a.layout.Workspace

		if err := e.a.NewSession(getenvKey); err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		keptPath := liveSessionPath(e.a)
		recordHookLines(t, e.a)
		e.a.Close()

		requireOnDisk(t, keptPath, "the hook-only session file")
		requireOnDisk(t, oldPath, "the seeded session file")
		if got := e.indexLast(workspace); got != oldID {
			t.Errorf("index.json points at %q, want the seeded session %q", got, oldID)
		}
		requireResumeOpens(t, e, oldID)
	})

	t.Run("hook_ran alone", func(t *testing.T) {
		e := newCompactionEnv(t, 8192)
		e.seed(2, manualSeedTokens)
		oldID := e.a.currentSessionID
		workspace := e.a.layout.Workspace

		if err := e.a.NewSession(getenvKey); err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		keptPath := liveSessionPath(e.a)
		e.a.storeMu.Lock()
		store := e.a.store
		e.a.storeMu.Unlock()
		store.RecordHookRan("record", "session_start", "global", 0, 5, "")
		e.a.Close()

		requireOnDisk(t, keptPath, "the hook-only session file")
		if got := e.indexLast(workspace); got != oldID {
			t.Errorf("index.json points at %q, want the seeded session %q", got, oldID)
		}
	})

	t.Run("hook line after a model_changed line", func(t *testing.T) {
		e := newCompactionEnv(t, 8192)
		e.seed(2, manualSeedTokens)
		oldID := e.a.currentSessionID
		workspace := e.a.layout.Workspace

		if err := e.a.NewSession(getenvKey); err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		keptPath := liveSessionPath(e.a)
		e.a.storeMu.Lock()
		store := e.a.store
		e.a.storeMu.Unlock()
		store.RecordModelChanged("default", "m", false)
		store.RecordHookRan("record", "session_start", "global", 0, 5, "")
		e.a.Close()

		requireOnDisk(t, keptPath, "the session file with a choice and a hook line")
		if got := e.indexLast(workspace); got != oldID {
			t.Errorf("index.json points at %q, want the seeded session %q", got, oldID)
		}
	})

	t.Run("model_changed only is still removed (control)", func(t *testing.T) {
		e := newCompactionEnv(t, 8192)
		e.seed(2, manualSeedTokens)
		oldID := e.a.currentSessionID
		workspace := e.a.layout.Workspace

		if err := e.a.NewSession(getenvKey); err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		gonePath := liveSessionPath(e.a)
		e.a.storeMu.Lock()
		store := e.a.store
		e.a.storeMu.Unlock()
		store.RecordModelChanged("default", "m", false)
		if err := store.Flush(); err != nil {
			t.Fatalf("Flush: %v", err)
		}
		e.a.Close()

		requireGone(t, gonePath, "the choices-only session file")
		if got := e.indexLast(workspace); got != oldID {
			t.Errorf("index.json points at %q, want the seeded session %q", got, oldID)
		}
	})

	t.Run("hook line and a user message keeps the index on it (control)", func(t *testing.T) {
		e := newCompactionEnv(t, 8192)
		e.seed(2, manualSeedTokens)
		workspace := e.a.layout.Workspace

		if err := e.a.NewSession(getenvKey); err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		newID := e.a.currentSessionID
		turnPath := liveSessionPath(e.a)
		recordHookLines(t, e.a)
		recordOne(t, e.a)
		e.a.Close()

		requireOnDisk(t, turnPath, "the session file that holds a turn")
		if got := e.indexLast(workspace); got != newID {
			t.Errorf("index.json points at %q, want the session that holds a turn %q", got, newID)
		}
	})
}

// TestAbandonKeepsFileWithReadOnlyAndRestoresIndex: as the hook_ran test above,
// for a /new session whose only lines are model_changed and read_only (no
// hook_ran line). The file is kept on quit, index.json goes back to the seeded
// session, and a fresh App resumes the seeded session.
func TestAbandonKeepsFileWithReadOnlyAndRestoresIndex(t *testing.T) {
	e := newCompactionEnv(t, 8192)
	e.seed(2, manualSeedTokens)
	oldID := e.a.currentSessionID
	workspace := e.a.layout.Workspace

	if err := e.a.NewSession(getenvKey); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	keptPath := liveSessionPath(e.a)
	e.a.storeMu.Lock()
	store := e.a.store
	e.a.storeMu.Unlock()
	store.RecordModelChanged("default", "m", false)
	store.RecordReadOnly("gate", "session_start", "exit status 3")
	e.a.Close()

	requireOnDisk(t, keptPath, "the session file with a choice and a read_only line")
	if got := e.indexLast(workspace); got != oldID {
		t.Errorf("index.json points at %q, want the seeded session %q", got, oldID)
	}
	requireResumeOpens(t, e, oldID)
}

// TestRestorePointSkipsKeptNoTurnsFile: the chain real session, /new (kept,
// hook lines only), /new (empty), quit. The second /new removes nothing it should
// not, quit removes the empty file, and restorePoint walks past the kept file
// that is still on disk, so index.json lands on the real session and a fresh App
// resumes it. The control chain has no hook lines: the first /new session is
// removed and the result is the same.
func TestRestorePointSkipsKeptNoTurnsFile(t *testing.T) {
	for _, withHook := range []bool{true, false} {
		name := "control without hook lines"
		if withHook {
			name = "kept hook-only file in the chain"
		}
		t.Run(name, func(t *testing.T) {
			e := newCompactionEnv(t, 8192)
			e.seed(2, manualSeedTokens)
			oldID, oldPath := e.a.currentSessionID, e.logPath()
			workspace := e.a.layout.Workspace

			if err := e.a.NewSession(getenvKey); err != nil {
				t.Fatalf("NewSession 1: %v", err)
			}
			midPath := liveSessionPath(e.a)
			if withHook {
				recordHookLines(t, e.a)
			}
			if err := e.a.NewSession(getenvKey); err != nil {
				t.Fatalf("NewSession 2: %v", err)
			}
			lastPath := liveSessionPath(e.a)
			e.a.Close()

			requireOnDisk(t, oldPath, "the seeded session file")
			requireGone(t, lastPath, "the empty last session file")
			if withHook {
				requireOnDisk(t, midPath, "the kept hook-only session file")
			} else {
				requireGone(t, midPath, "the empty middle session file")
			}
			if got := e.indexLast(workspace); got != oldID {
				t.Errorf("index.json points at %q, want the seeded session %q", got, oldID)
			}
			requireResumeOpens(t, e, oldID)
		})
	}
}

// TestRestorePointDirect: entry point restorePoint. With a superseded session
// whose file is on disk and holds hook lines only, the point returned is the one
// before it; with the same file holding a turn, it is the superseded session
// itself (the control, v0.3.0 behaviour).
func TestRestorePointDirect(t *testing.T) {
	e := newCompactionEnv(t, 8192)
	e.seed(2, manualSeedTokens)
	oldID := e.a.currentSessionID
	if err := e.a.NewSession(getenvKey); err != nil {
		t.Fatalf("NewSession 1: %v", err)
	}
	midID := e.a.currentSessionID
	recordHookLines(t, e.a)
	if err := e.a.NewSession(getenvKey); err != nil {
		t.Fatalf("NewSession 2: %v", err)
	}
	e.a.abandonMu.Lock()
	id, _, had := restorePoint(e.a.layout, e.a.origin)
	e.a.abandonMu.Unlock()
	if !had || id != oldID {
		t.Errorf("restorePoint over a hook-only file = %q, %v; want the seeded session %q", id, had, oldID)
	}

	// Control: give the middle session's file a turn and the point is that session.
	midStore, err := session.New(session.SessionPath(e.a.layout.Root, e.a.layout.Workspace, midID))
	if err != nil {
		t.Fatalf("reopen middle session: %v", err)
	}
	recordOneOn(t, midStore)
	e.a.abandonMu.Lock()
	id, _, had = restorePoint(e.a.layout, e.a.origin)
	e.a.abandonMu.Unlock()
	if !had || id != midID {
		t.Errorf("restorePoint over a file with a turn = %q, %v; want that session %q", id, had, midID)
	}
}

// recordOneOn records one user message on store, flushes it and closes it.
func recordOneOn(t *testing.T, store *session.Store) {
	t.Helper()
	store.Record(agent.RecordAppend, userTextMessage("kept"))
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestHookOnlyStartupSessionWithPriorIsKept: entry points StartNewSession and
// Close, on a second App over a state root that already holds a session with
// turns (the start `kirsch` makes, no /new). A startup session whose only lines
// are hook lines is kept, index.json goes back to the prior session, and a fresh
// App resumes the prior session.
func TestHookOnlyStartupSessionWithPriorIsKept(t *testing.T) {
	e := newCompactionEnv(t, 8192)
	e.seed(2, manualSeedTokens)
	priorID := e.a.currentSessionID
	workspace := e.a.layout.Workspace
	e.a.Close() // flushes the seeded session

	b := clearGrantsApp(t, e.dir)
	if err := b.StartNewSession(); err != nil {
		t.Fatalf("StartNewSession: %v", err)
	}
	keptPath := liveSessionPath(b)
	recordHookLines(t, b)
	b.Close()

	requireOnDisk(t, keptPath, "the hook-only startup session file")
	if got := e.indexLast(workspace); got != priorID {
		t.Errorf("index.json points at %q, want the prior session %q", got, priorID)
	}
	requireResumeOpens(t, e, priorID)
}

// TestHookOnlyStartupSessionWithNoPriorIsKept: entry points StartNewSession and
// Close. A startup session whose only lines are hook lines is kept, and with no
// earlier session index.json has no entry for the workspace, as for a removed
// file. The control, an empty startup session, is removed.
func TestHookOnlyStartupSessionWithNoPriorIsKept(t *testing.T) {
	t.Run("hook lines", func(t *testing.T) {
		e := newCompactionEnv(t, 8192)
		if err := e.a.StartNewSession(); err != nil {
			t.Fatalf("StartNewSession: %v", err)
		}
		workspace := e.a.layout.Workspace
		keptPath := liveSessionPath(e.a)
		recordHookLines(t, e.a)
		e.a.Close()

		requireOnDisk(t, keptPath, "the hook-only startup session file")
		if e.indexHas(workspace) {
			t.Errorf("index.json still has an entry for the workspace (id %q), want it deleted", e.indexLast(workspace))
		}
	})
	t.Run("no lines (control)", func(t *testing.T) {
		e := newCompactionEnv(t, 8192)
		if err := e.a.StartNewSession(); err != nil {
			t.Fatalf("StartNewSession: %v", err)
		}
		workspace := e.a.layout.Workspace
		gonePath := liveSessionPath(e.a)
		e.a.Close()

		requireGone(t, gonePath, "the empty startup session file")
		if e.indexHas(workspace) {
			t.Errorf("index.json still has an entry for the workspace, want it deleted")
		}
	})
}
