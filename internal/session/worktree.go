package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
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

// worktreePathPrefix is the folder every linked worktree lives under, relative
// to the main checkout's root.
const worktreePathPrefix = ".kirsch/worktrees/"

// ValidateWorktree reports whether rec's Path and Base are fit to be written to a
// session file. It is the one check behind Store.RecordWorktree and
// App.SetWorktree, so the two cannot drift apart. It does not look at Name or
// Branch.
//
// Path must be ".kirsch/worktrees/" followed by exactly one segment: relative,
// slash-separated, clean, and free of backslashes, colons, "." and ".." segments
// and empty segments. The test is textual, so it gives the same answer on every
// OS; in particular a Windows volume such as "C:/x" is refused on unix too. Base
// must be a full commit id: 40 (SHA-1) or 64 (SHA-256) lower-case hex digits,
// which also keeps the stream's 12-digit cut of it in range.
//
// It returns nil when both are valid, and an error naming the first problem
// otherwise.
func ValidateWorktree(rec WorktreeRecord) error {
	p := rec.Path
	switch {
	case !strings.HasPrefix(p, worktreePathPrefix):
		return fmt.Errorf("session: worktree path %q must start with %q", p, worktreePathPrefix)
	case strings.ContainsAny(p, `\:`):
		return fmt.Errorf("session: worktree path %q must not hold a backslash or a colon", p)
	case path.Clean(p) != p:
		return fmt.Errorf("session: worktree path %q is not clean", p)
	}
	// The path is clean and starts with the prefix, so the rest is a single
	// non-empty segment unless it holds a further slash.
	if rest := p[len(worktreePathPrefix):]; rest == "" || rest == "." || rest == ".." || strings.Contains(rest, "/") {
		return fmt.Errorf("session: worktree path %q must name one folder under %q", p, worktreePathPrefix)
	}
	if n := len(rec.Base); n != 40 && n != 64 {
		return fmt.Errorf("session: worktree base must be 40 or 64 hex digits, got %d characters", n)
	}
	for _, c := range rec.Base {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return errors.New("session: worktree base must be lower-case hex digits")
		}
	}
	return nil
}

// marshalWorktree returns a JSONL line for a worktree event. It refuses a record
// ValidateWorktree refuses, so no absolute path can reach the session file
// whatever the caller passes.
func marshalWorktree(rec WorktreeRecord) ([]byte, error) {
	if err := ValidateWorktree(rec); err != nil {
		return nil, err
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
// rec names the linked worktree the session runs in. A record ValidateWorktree
// refuses is not written; the error goes to the store's error report, as for the
// other Record methods. This package decides nothing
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
