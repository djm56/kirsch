package app

import (
	"errors"

	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/session"
)

// shortBaseLen is how many hex digits of the base commit id the stream carries
// (event.WorktreeInfo.Base). The session line carries the full id.
const shortBaseLen = 12

// ErrWorktreeLate is returned by SetWorktree when a session store is already
// open: the worktree line is written when a session file is made, so a record
// set after that would miss the file that is already there.
var ErrWorktreeLate = errors.New("the worktree must be set before a session starts")

// worktreeState is what SetWorktree stores. It is guarded by App.storeMu, the
// lock both places that write the line already hold.
type worktreeState struct {
	// rec is the record as SetWorktree was given it. It is never changed, so the
	// stream still reports the created flag the start was given.
	rec session.WorktreeRecord
	// createdSpent is true once a session file has been given the record, or a
	// session has been resumed. Every file after that writes created as false:
	// only the start that made the worktree made it, and neither a /new session in
	// the same process nor one after a resume did.
	createdSpent bool
}

// SetWorktree stores the linked worktree this run uses, so the session file
// records it and the stream's session_started can carry it (m8-d5). Call it
// once, before the session store is made and before AcquireLock and the session
// start; with no worktree it is never called, and nothing is written and nothing
// changes.
//
// rec.Path and rec.Base must pass session.ValidateWorktree (a relative path of
// the form ".kirsch/worktrees/<name>" and a full lower-case hex commit id), and
// rec.Name and rec.Branch must be set; the absolute path is never stored. rec.Created is true when this start made the worktree: it is written
// into the first session file only (see recordWorktree).
//
// It returns an error, changing nothing, for an invalid record or ErrWorktreeLate
// when a session store is already open. A second call replaces the first while
// no store is open.
func (a *App) SetWorktree(rec session.WorktreeRecord) error {
	if rec.Name == "" || rec.Branch == "" || rec.Base == "" {
		return errors.New("worktree record needs a name, a branch and a base commit")
	}
	if err := session.ValidateWorktree(rec); err != nil {
		return err
	}
	a.storeMu.Lock()
	defer a.storeMu.Unlock()
	if a.store != nil {
		return ErrWorktreeLate
	}
	a.worktree = &worktreeState{rec: rec}
	return nil
}

// WorktreeInfo returns the stream's view of the worktree SetWorktree stored, and
// false when none was set. The path is relative and the base is the first 12 hex
// digits of the base commit id; the created flag is the one SetWorktree was given.
func (a *App) WorktreeInfo() (event.WorktreeInfo, bool) {
	a.storeMu.Lock()
	defer a.storeMu.Unlock()
	if a.worktree == nil {
		return event.WorktreeInfo{}, false
	}
	rec := a.worktree.rec
	base := rec.Base
	if len(base) > shortBaseLen {
		base = base[:shortBaseLen]
	}
	return event.WorktreeInfo{Name: rec.Name, Path: rec.Path, Branch: rec.Branch, Base: base, Created: rec.Created}, true
}

// recordWorktree writes the worktree line to store when SetWorktree stored a
// record, and nothing otherwise, which keeps a session with no worktree exactly
// as it was. It is called once per new session file, beside recordMainChoice and
// recordAgentChoice: from ensureStore for the first store of a start, and from
// installSession for a session made by NewSession. ResumeLastSession does not
// call it, because the resumed file already holds the line from its first start.
//
// The first file gets created as SetWorktree was given it; every later file in
// this process gets false. A resumed session spends the flag too (see
// ResumeLastSession): created belongs to the first new file of a start, so a /new
// after a resume writes false. The caller must hold storeMu.
func (a *App) recordWorktree(store *session.Store) {
	if a.worktree == nil {
		return
	}
	rec := a.worktree.rec
	if a.worktree.createdSpent {
		rec.Created = false
	}
	a.worktree.createdSpent = true
	store.RecordWorktree(rec)
}
