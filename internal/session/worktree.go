package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// WorktreeRecord is the linked worktree a session ran in, as its log recorded it
// (m8-d5). It holds no absolute path: the session file is a record that can be
// copied to another machine, and the worktree's place on this one is not part of
// it.
type WorktreeRecord struct {
	// Name is the worktree's name, as given to --worktree.
	Name string
	// Path is the worktree's folder relative to the main checkout's root,
	// slash-separated (for example ".kirsch/worktrees/t1"). It is never absolute.
	Path string
	// Branch is the branch checked out in the worktree ("kirsch/<name>").
	Branch string
	// Base is the full commit id the worktree's HEAD had when the session
	// started.
	Base string
	// Created is true in the session file made by the start that created the
	// worktree, and false in any other file (a start that reused it, or a /new
	// session in the same process).
	Created bool
}

// worktreeEvent is the JSONL shape of a WorktreeRecord. Created is always
// written, false included, so a reader never has to guess a missing key.
type worktreeEvent struct {
	baseEvent
	Name    string `json:"name"`
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	Base    string `json:"base"`
	Created bool   `json:"created"`
}

// errWorktreePath is returned by marshalWorktree for a path that is not a
// relative, slash-separated one.
var errWorktreePath = errors.New("session: worktree path must be relative and slash-separated")

// marshalWorktree returns a JSONL line for a worktree event. It refuses a path
// that is absolute, holds a backslash or names a volume, so no absolute path can
// reach the session file whatever the caller passes.
func marshalWorktree(rec WorktreeRecord) ([]byte, error) {
	if rec.Path == "" || strings.HasPrefix(rec.Path, "/") || strings.Contains(rec.Path, `\`) ||
		filepath.IsAbs(rec.Path) || filepath.VolumeName(rec.Path) != "" {
		return nil, errWorktreePath
	}
	return marshalLine(worktreeEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeWorktree},
		Name:      rec.Name,
		Path:      rec.Path,
		Branch:    rec.Branch,
		Base:      rec.Base,
		Created:   rec.Created,
	})
}

// RecordWorktree writes a worktree event.
//
// rec names the linked worktree the session runs in. A record whose Path is not
// relative and slash-separated is not written; the error goes to the store's
// error report, as for the other Record methods. This package decides nothing
// about when it is written: the caller writes it once per new session file, and
// LoadWorktree returns the last one in the file. Resume and repair ignore the
// line, and it makes a file that holds nothing else a no-turns, choices-only file.
func (s *Store) RecordWorktree(rec WorktreeRecord) {
	line, err := marshalWorktree(rec)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// LoadWorktree reads the worktree event from the JSONL session log at path and
// returns it, with ok false when the log holds none. A log holds at most one in
// normal use; if more than one is present the last wins, as for LoadAgentChoice.
//
// A torn or invalid JSON line is treated as the end of the log, as
// LoadAgentChoice does.
func LoadWorktree(path string) (rec WorktreeRecord, ok bool, err error) {
	// #nosec G304 -- path is caller-supplied; containment is the caller's
	// responsibility, matching LoadAgentChoice.
	f, err := os.Open(path)
	if err != nil {
		return WorktreeRecord{}, false, err
	}
	defer func() { _ = f.Close() }()

	lines := newLineReader(f)
	for {
		line, readErr := lines.Next()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return WorktreeRecord{}, false, fmt.Errorf("read session log: %w", readErr)
		}
		if len(line) == 0 {
			continue
		}
		var base struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &base); err != nil {
			break
		}
		if base.Type != eventTypeWorktree {
			continue
		}
		var ev worktreeEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			break
		}
		rec, ok = WorktreeRecord{Name: ev.Name, Path: ev.Path, Branch: ev.Branch, Base: ev.Base, Created: ev.Created}, true
	}
	return rec, ok, nil
}
