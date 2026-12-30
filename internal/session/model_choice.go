package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

// ModelChoice is the main endpoint a session log last recorded.
type ModelChoice struct {
	// Endpoint is the endpoint's name; Model is its model id when it was
	// recorded.
	Endpoint string
	Model    string
	// Discovered is true when Model was a session override picked from the
	// endpoint's served models. It is false for a configured model and for a
	// line written before the flag existed, so only a line that says so is ever
	// restored as an override.
	Discovered bool
}

// LoadModelChoice reads model_changed events from the JSONL session log at path
// and returns the last one, with ok false when the log holds none.
//
// A torn or invalid JSON line is treated as the end of the log, matching
// LoadGrants and the repair-on-load behaviour of Store.New.
func LoadModelChoice(path string) (choice ModelChoice, ok bool, err error) {
	// #nosec G304 -- path is caller-supplied; containment is the caller's
	// responsibility, matching Store.New, Resume and LoadGrants.
	f, err := os.Open(path)
	if err != nil {
		return ModelChoice{}, false, err
	}
	defer func() { _ = f.Close() }()

	lines := newLineReader(f)
	for {
		line, readErr := lines.Next()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return ModelChoice{}, false, fmt.Errorf("read session log: %w", readErr)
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
		if base.Type != eventTypeModelChanged {
			continue
		}
		var ev modelChangedEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			break
		}
		choice, ok = ModelChoice{Endpoint: ev.Endpoint, Model: ev.Model, Discovered: ev.Discovered}, true
	}
	return choice, ok, nil
}

// HoldsNoTurns reports whether the JSONL session log at path holds no turn:
// true for a file with no lines or with only model_changed, agent_changed,
// worktree, hook_ran and read_only lines, false as soon as a line has any other
// type. A
// line that is not valid JSON counts as another type, so a torn or damaged file
// is reported as holding turns and is never skipped. It is wider than
// HoldsOnlyChoices, which a file with a hook_ran or read_only line fails: the
// caller removes a choices-only file, but keeps a file that holds hook lines
// and points resume away from it (plan D9).
func HoldsNoTurns(path string) (bool, error) {
	// #nosec G304 -- path is caller-supplied; containment is the caller's
	// responsibility, matching HoldsOnlyChoices.
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	// Lines have no length limit. A long line (a turn record such as a large
	// tool.completed, never a choice or hook line, which are short) is read whole,
	// fails the type check below and so reports that the file holds turns.
	lines := newLineReader(f)
	for {
		line, readErr := lines.Next()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return false, fmt.Errorf("read session log: %w", readErr)
		}
		if len(line) == 0 {
			continue
		}
		var base struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &base); err != nil {
			return false, nil
		}
		switch base.Type {
		case eventTypeModelChanged, eventTypeAgentChanged, eventTypeWorktree, eventTypeHookRan, eventTypeReadOnly:
		default:
			return false, nil
		}
	}
	return true, nil
}

// HoldsOnlyChoices reports whether the JSONL session log at path holds no
// event other than model_changed, agent_changed and worktree, the lines a session
// writes to say which endpoint, which agent profile and which worktree it opened
// under: true for a file with no lines or with only those lines, false as soon as
// a line has any other type. A line that is not valid JSON counts as another event, so a torn or
// damaged file is reported as holding content and is kept by the caller. It reads
// each line's type the way LoadModelChoice does.
func HoldsOnlyChoices(path string) (bool, error) {
	// #nosec G304 -- path is caller-supplied; containment is the caller's
	// responsibility, matching LoadModelChoice.
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	lines := newLineReader(f)
	for {
		line, readErr := lines.Next()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return false, fmt.Errorf("read session log: %w", readErr)
		}
		if len(line) == 0 {
			continue
		}
		var base struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &base); err != nil {
			return false, nil
		}
		switch base.Type {
		case eventTypeModelChanged, eventTypeAgentChanged, eventTypeWorktree:
		default:
			return false, nil
		}
	}
	return true, nil
}
