package session

import (
	"bufio"
	"encoding/json"
	"fmt"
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

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Bytes()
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
	if err := scanner.Err(); err != nil {
		return ModelChoice{}, false, fmt.Errorf("read session log: %w", err)
	}
	return choice, ok, nil
}

// HoldsOnlyChoices reports whether the JSONL session log at path holds no
// event other than model_changed and agent_changed, the two lines a session
// writes to say which endpoint and which agent profile it opened under: true for
// a file with no lines or with only those lines, false as soon as a line has any
// other type. A line that is not valid JSON counts as another event, so a torn or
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

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var base struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &base); err != nil {
			return false, nil
		}
		if base.Type != eventTypeModelChanged && base.Type != eventTypeAgentChanged {
			return false, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return false, fmt.Errorf("read session log: %w", err)
	}
	return true, nil
}
