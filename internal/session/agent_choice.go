package session

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
)

// AgentChoice is the agent profile a session log last recorded.
type AgentChoice struct {
	// Name is the profile's name, or "none" when the session ran with no
	// profile. Source is where the profile came from when it was recorded
	// ("built-in", "global" or "project"); it is empty for none.
	Name   string
	Source string
}

// LoadAgentChoice reads agent_changed events from the JSONL session log at path
// and returns the last one, with ok false when the log holds none.
//
// A torn or invalid JSON line is treated as the end of the log, as
// LoadModelChoice does.
func LoadAgentChoice(path string) (choice AgentChoice, ok bool, err error) {
	// #nosec G304 -- path is caller-supplied; containment is the caller's
	// responsibility, matching LoadModelChoice.
	f, err := os.Open(path)
	if err != nil {
		return AgentChoice{}, false, err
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
		if base.Type != eventTypeAgentChanged {
			continue
		}
		var ev agentChangedEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			break
		}
		choice, ok = AgentChoice{Name: ev.Name, Source: ev.Source}, true
	}
	if err := scanner.Err(); err != nil {
		return AgentChoice{}, false, fmt.Errorf("read session log: %w", err)
	}
	return choice, ok, nil
}
