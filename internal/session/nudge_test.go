package session

// Tests for m8-d8 step 4c: the nudge line, Store.RecordNudge, and the rule that
// resume and repair ignore it (design note sections 4 and 8, tests 13 and 14).

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
)

// lineNudge is a fixed nudge line for the HoldsNoTurns and HoldsOnlyChoices
// checks.
const lineNudge = `{"v":1,"type":"nudge","turn":1,"patches":2,"command":["go","test"]}` + "\n"

// TestRecordNudgeWritesTheLine: entry point Store.RecordNudge. The line has the
// fields of section 4 and no others, command is omitted when none is given,
// every element is one line cut to 256 bytes on a character boundary, at most 32
// elements are kept, and the line is written before the turn.completed line of
// the same turn because both go through the one queue in call order. Control: a
// turn with no nudge has no such line.
func TestRecordNudgeWritesTheLine(t *testing.T) {
	long := strings.Repeat("a", 255) + "\u00e9" // the cut at 256 lands inside the two-byte character
	many := make([]string, 40)
	for i := range many {
		many[i] = "x"
	}
	path := writeHookLog(t, func(s *Store) {
		s.RecordTurnStarted(3)
		s.RecordNudge(3, 2, []string{"go", "test", "./..."})
		s.RecordTurnCompleted("success")
		s.RecordNudge(4, 1, nil)
		s.RecordNudge(5, 1, []string{"a\nb\x1b[31m", long})
		s.RecordNudge(6, 1, many)
	})
	lines := readLines(t, path)
	var gotTypes []string
	for _, m := range lines {
		gotTypes = append(gotTypes, m["type"].(string))
	}
	wantTypes := []string{"turn.started", "nudge", "turn.completed", "nudge", "nudge", "nudge"}
	if !reflect.DeepEqual(gotTypes, wantTypes) {
		t.Fatalf("line types = %v, want %v", gotTypes, wantTypes)
	}

	wantFirst := map[string]any{"v": float64(1), "type": "nudge", "turn": float64(3), "patches": float64(2), "command": []any{"go", "test", "./..."}}
	if !reflect.DeepEqual(lines[1], wantFirst) {
		t.Errorf("nudge line = %v, want %v", lines[1], wantFirst)
	}
	wantNone := map[string]any{"v": float64(1), "type": "nudge", "turn": float64(4), "patches": float64(1)}
	if !reflect.DeepEqual(lines[3], wantNone) {
		t.Errorf("nudge line with no command = %v, want %v (no command key)", lines[3], wantNone)
	}

	cmd, _ := lines[4]["command"].([]any)
	if len(cmd) != 2 {
		t.Fatalf("command = %v, want two elements", lines[4]["command"])
	}
	if got := cmd[0].(string); got != "a b [31m" {
		t.Errorf("element 0 = %q, want the control characters made spaces", got)
	}
	if got := cmd[1].(string); got != strings.Repeat("a", 255) {
		t.Errorf("element 1 is %d bytes, want the 255 ASCII bytes with no split character", len(got))
	}

	if cmd := lines[5]["command"].([]any); len(cmd) != maxNudgeElements {
		t.Errorf("40 elements gave %d, want %d", len(cmd), maxNudgeElements)
	}

	// The key set is the section 4 set, so no model text, path or time can be there.
	allowed := map[string]bool{"v": true, "type": true, "turn": true, "patches": true, "command": true}
	for _, m := range lines {
		if m["type"] != "nudge" {
			continue
		}
		for k := range m {
			if !allowed[k] {
				t.Errorf("nudge line has field %q, not in the section 4 set", k)
			}
		}
	}

	// Control: a turn with no nudge writes no nudge line.
	plain := writeHookLog(t, func(s *Store) {
		s.RecordTurnStarted(1)
		s.RecordTurnCompleted("success")
	})
	for _, m := range readLines(t, plain) {
		if m["type"] == "nudge" {
			t.Errorf("a turn with no nudge wrote a nudge line: %v", m)
		}
	}
}

// TestNudgeLineIgnoredByResumeAndRepair: entry points Resume, a reopen of a torn
// file through New, HoldsNoTurns and HoldsOnlyChoices. A file with a nudge line
// resumes to the same conversation as the same file without it, a torn final
// line after it is repaired away and the nudge stays, and a file that holds a
// turn and a nudge is reported as holding turns. Control: a line of an unknown
// type, zzz, is treated the same way.
func TestNudgeLineIgnoredByResumeAndRepair(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.jsonl")
	writeSession(t, plain,
		record{Kind: agent.RecordAppend, Message: userText("one")},
		record{Kind: agent.RecordAppend, Message: assistantText("two")},
	)

	with := filepath.Join(dir, "with.jsonl")
	s, err := New(with, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.Record(agent.RecordAppend, userText("one"))
	s.Record(agent.RecordAppend, assistantText("two"))
	s.RecordNudge(1, 1, []string{"go", "test"})
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	wantConv, wantTr, err := Resume(plain)
	if err != nil {
		t.Fatalf("Resume(plain): %v", err)
	}
	gotConv, gotTr, err := Resume(with)
	if err != nil {
		t.Fatalf("Resume(with a nudge line): %v", err)
	}
	if !reflect.DeepEqual(gotConv, wantConv) || !reflect.DeepEqual(gotTr, wantTr) {
		t.Errorf("resume differs with a nudge line present:\n got %+v / %+v\nwant %+v / %+v", gotConv, gotTr, wantConv, wantTr)
	}

	// Repair: half a line after the nudge is cut away, the three good lines stay.
	appendRaw(t, with, `{"v":1,"type":"nudge","tu`)
	s, err = New(with, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New on torn file: %v", err)
	}
	if !s.Recovered() {
		t.Error("store did not report recovery of the torn line")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, m := range readLines(t, with) {
		types = append(types, m["type"].(string))
	}
	if want := []string{"user.message", "assistant.message", "nudge"}; !reflect.DeepEqual(types, want) {
		t.Errorf("types after repair = %v, want %v", types, want)
	}

	// The two predicates: a file with a turn and a nudge holds turns, and so does
	// a file with a turn and an unknown type (the control).
	const lineZzz = `{"v":1,"type":"zzz"}` + "\n"
	for _, tc := range []struct{ name, content string }{
		{"user and nudge", lineUser + lineNudge},
		{"nudge alone", lineNudge},
		{"user and zzz (control)", lineUser + lineZzz},
	} {
		p := writeHoldsCase(t, dir, tc.name, tc.content)
		if got, err := HoldsNoTurns(p); err != nil || got {
			t.Errorf("%s: HoldsNoTurns = %v, %v; want false, nil", tc.name, got, err)
		}
		if got, err := HoldsOnlyChoices(p); err != nil || got {
			t.Errorf("%s: HoldsOnlyChoices = %v, %v; want false, nil", tc.name, got, err)
		}
	}
}
