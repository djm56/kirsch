package session

// Tests for m85-d3: the hook_ran and read_only events, session.HoldsNoTurns, and
// the rule that resume and repair ignore both events (plan D9).

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
)

// Fixed lines for the HoldsNoTurns and HoldsOnlyChoices tables.
const (
	lineHookRan  = `{"v":1,"type":"hook_ran","name":"gate","event":"patch_applied","source":"project","exit_code":0,"duration_ms":3}` + "\n"
	lineReadOnly = `{"v":1,"type":"read_only","hook":"gate","event":"patch_applied","reason":"exit status 3"}` + "\n"
	lineModel    = `{"v":1,"type":"model_changed","endpoint":"a","model":"m"}` + "\n"
	lineAgent    = `{"v":1,"type":"agent_changed","name":"review","source":"built-in"}` + "\n"
	lineUser     = `{"v":1,"type":"user.message","content":"hi"}` + "\n"
)

// writeHookLog opens a store on a new file, runs fill on it, flushes, closes
// and returns the file's path.
func writeHookLog(t *testing.T, fill func(s *Store)) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	s, err := New(path, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	fill(s)
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return path
}

// TestRecordHookRanAndReadOnlyWriteTheEvents: entry points Store.RecordHookRan
// and Store.RecordReadOnly. Each writes one line with exactly the fields D9
// lists: error is absent when empty and present when set, and exit_code is
// written when zero.
func TestRecordHookRanAndReadOnlyWriteTheEvents(t *testing.T) {
	path := writeHookLog(t, func(s *Store) {
		s.RecordHookRan("record", "patch_applied", "global", 0, 12, "")
		s.RecordHookRan("gate", "patch_applied", "project", 3, 40, "exit status 3: refused")
		s.RecordReadOnly("gate", "patch_applied", "exit status 3")
	})
	got := readLines(t, path)
	want := []map[string]any{
		{"v": float64(1), "type": "hook_ran", "name": "record", "event": "patch_applied", "source": "global", "exit_code": float64(0), "duration_ms": float64(12)},
		{"v": float64(1), "type": "hook_ran", "name": "gate", "event": "patch_applied", "source": "project", "exit_code": float64(3), "duration_ms": float64(40), "error": "exit status 3: refused"},
		{"v": float64(1), "type": "read_only", "hook": "gate", "event": "patch_applied", "reason": "exit status 3"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lines = %v, want %v", got, want)
	}
}

// TestHookLinesCarryNoPayloadFields: entry points Store.RecordHookRan and
// Store.RecordReadOnly. The keys of every written line are a subset of D9's
// field sets, so no payload, stdin, stdout or stderr field exists; and the text
// fields are one line, cut to 200 bytes on a character boundary, however long or
// multi-line the text passed in.
func TestHookLinesCarryNoPayloadFields(t *testing.T) {
	long := "boom\nsecond line with a payload " + strings.Repeat("\u00e9", 300) + "\x1b[31m"
	path := writeHookLog(t, func(s *Store) {
		s.RecordHookRan("h", "session_start", "global", -1, 1, long)
		s.RecordReadOnly("h", "session_start", long)
	})
	allowed := map[string]map[string]bool{
		"hook_ran":  {"v": true, "type": true, "name": true, "event": true, "source": true, "exit_code": true, "duration_ms": true, "error": true},
		"read_only": {"v": true, "type": true, "hook": true, "event": true, "reason": true},
	}
	lines := readLines(t, path)
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2", len(lines))
	}
	for _, m := range lines {
		typ, _ := m["type"].(string)
		for k := range m {
			if !allowed[typ][k] {
				var keys []string
				for k := range m {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				t.Errorf("%s line has field %q (fields %v), not in the D9 set", typ, k, keys)
			}
		}
		text, _ := m["error"].(string)
		if typ == "read_only" {
			text, _ = m["reason"].(string)
		}
		if len(text) == 0 || len(text) > maxHookTextBytes {
			t.Errorf("%s text is %d bytes, want 1 to %d", typ, len(text), maxHookTextBytes)
		}
		if strings.ContainsAny(text, "\n\r\x1b") {
			t.Errorf("%s text %q holds a control character", typ, text)
		}
		if !strings.HasPrefix(text, "boom second line") {
			t.Errorf("%s text %q does not start with the cleaned input", typ, text)
		}
	}
}

// TestCleanHookTextKeepsCharactersWhole: the 200-byte cut never splits a UTF-8
// character, and short clean text is returned unchanged.
func TestCleanHookTextKeepsCharactersWhole(t *testing.T) {
	if got := cleanHookText("exit status 3"); got != "exit status 3" {
		t.Errorf("short text = %q, want unchanged", got)
	}
	// A format character (U+202E, a right-to-left override) becomes a space, as a
	// control character does; ordinary non-ASCII letters stay.
	if got := cleanHookText("a\u202eb\u00e9"); got != "a b\u00e9" {
		t.Errorf("format character text = %q, want %q", got, "a b\u00e9")
	}
	// U+2028 (Zl) and U+2029 (Zp) are line breaks when the text is shown, though
	// they are neither control nor format characters (m85-d3 debrief S2).
	if got := cleanHookText("one\u2028two\u2029three"); got != "one two three" {
		t.Errorf("line separator text = %q, want %q", got, "one two three")
	}
	// 199 ASCII bytes then a two-byte character: the cut at 200 lands inside it.
	got := cleanHookText(strings.Repeat("a", 199) + "\u00e9")
	if got != strings.Repeat("a", 199) {
		t.Errorf("cut = %d bytes %q, want the 199 ASCII bytes", len(got), got)
	}
}

// TestResumeAndRepairIgnoreHookEvents: entry points Resume and a reopen of a
// torn file through New. Resume of a log with hook_ran and read_only lines
// between messages equals Resume of the same log without them. A torn final line
// after a hook line is repaired away and the hook lines before it stay.
func TestResumeAndRepairIgnoreHookEvents(t *testing.T) {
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
	s.RecordHookRan("h", "session_start", "global", 0, 1, "")
	s.Record(agent.RecordAppend, userText("one"))
	s.RecordReadOnly("h", "patch_applied", "exit status 3")
	s.Record(agent.RecordAppend, assistantText("two"))
	s.RecordHookRan("h", "session_end", "project", 1, 2, "exit status 1")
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
		t.Fatalf("Resume(with hook lines): %v", err)
	}
	if !reflect.DeepEqual(gotConv, wantConv) || !reflect.DeepEqual(gotTr, wantTr) {
		t.Errorf("resume differs with hook lines present:\n got %+v / %+v\nwant %+v / %+v", gotConv, gotTr, wantConv, wantTr)
	}

	// Repair: append half a line, reopen, and the five good lines remain.
	f, err := os.OpenFile(with, os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G302 G304 -- test file
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"v":1,"type":"hook_ran","name":"to`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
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
	lines := readLines(t, with)
	if len(lines) != 5 {
		t.Fatalf("after repair the file holds %d lines, want 5", len(lines))
	}
	var types []string
	for _, m := range lines {
		types = append(types, m["type"].(string))
	}
	wantTypes := []string{"hook_ran", "user.message", "read_only", "assistant.message", "hook_ran"}
	if !reflect.DeepEqual(types, wantTypes) {
		t.Errorf("types after repair = %v, want %v", types, wantTypes)
	}
}

// holdsCases is the table both TestHoldsNoTurns and
// TestHoldsOnlyChoicesFalseWithHookLines walk: a file's lines and the answer each
// predicate must give for them.
var holdsCases = []struct {
	name        string
	content     string
	noTurns     bool
	onlyChoices bool
}{
	{"no lines", "", true, true},
	{"model_changed", lineModel, true, true},
	{"agent_changed", lineAgent, true, true},
	{"hook_ran", lineHookRan, true, false},
	{"read_only", lineReadOnly, true, false},
	{"hook_ran and read_only", lineHookRan + lineReadOnly, true, false},
	{"every type", lineModel + lineAgent + lineHookRan + lineReadOnly, true, false},
	{"hook_ran after choices", lineModel + lineAgent + lineHookRan, true, false},
	{"read_only before choices", lineReadOnly + lineModel, true, false},
	{"user.message after hook_ran (control)", lineHookRan + lineUser, false, false},
	{"user.message before read_only (control)", lineUser + lineReadOnly, false, false},
	{"user.message between hook lines (control)", lineHookRan + lineUser + lineReadOnly, false, false},
	{"damaged line after hook_ran (control)", lineHookRan + `{"v":1,"type":"hook_ra`, false, false},
	{"unknown type (control)", lineHookRan + `{"v":1,"type":"fallback_used"}` + "\n", false, false},
}

// writeHoldsCase writes content to a file named after the case under dir and
// returns its path.
func writeHoldsCase(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".jsonl")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestHoldsNoTurns: entry point HoldsNoTurns. It is true for no lines and for
// any mix of the four listed types (model_changed, agent_changed, hook_ran,
// read_only), false for any other type in any position and for a damaged line,
// and it returns an error for a missing file.
func TestHoldsNoTurns(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range holdsCases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeHoldsCase(t, dir, tc.name, tc.content)
			got, err := HoldsNoTurns(p)
			if err != nil || got != tc.noTurns {
				t.Errorf("HoldsNoTurns = %v, %v; want %v, nil", got, err, tc.noTurns)
			}
		})
	}
	if _, err := HoldsNoTurns(filepath.Join(dir, "missing.jsonl")); err == nil {
		t.Error("a missing file returned no error")
	}
}

// TestHoldsOnlyChoicesFalseWithHookLines: entry point HoldsOnlyChoices. It is
// unchanged by m85-d3: true for no lines and for model_changed and agent_changed
// lines only, false for a file with a hook_ran or read_only line, whatever else
// is in it.
func TestHoldsOnlyChoicesFalseWithHookLines(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range holdsCases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeHoldsCase(t, dir, tc.name, tc.content)
			got, err := HoldsOnlyChoices(p)
			if err != nil || got != tc.onlyChoices {
				t.Errorf("HoldsOnlyChoices = %v, %v; want %v, nil", got, err, tc.onlyChoices)
			}
		})
	}
}

// TestHoldsNoTurnsOnStoreWrittenFiles: entry points Store.RecordHookRan,
// Store.RecordReadOnly and HoldsNoTurns. A file the Store wrote with only hook
// lines holds no turns and is not choices-only; adding one user message flips
// the first answer (the control).
func TestHoldsNoTurnsOnStoreWrittenFiles(t *testing.T) {
	hookOnly := writeHookLog(t, func(s *Store) {
		s.RecordHookRan("h", "session_start", "global", 0, 1, "")
		s.RecordReadOnly("h", "session_start", "exit status 3")
	})
	withTurn := writeHookLog(t, func(s *Store) {
		s.RecordHookRan("h", "session_start", "global", 0, 1, "")
		s.Record(agent.RecordAppend, userText("hello"))
	})
	for _, tc := range []struct {
		name        string
		path        string
		noTurns     bool
		onlyChoices bool
	}{
		{"hook lines only", hookOnly, true, false},
		{"hook line and a turn (control)", withTurn, false, false},
	} {
		if got, err := HoldsNoTurns(tc.path); err != nil || got != tc.noTurns {
			t.Errorf("%s: HoldsNoTurns = %v, %v; want %v, nil", tc.name, got, err, tc.noTurns)
		}
		if got, err := HoldsOnlyChoices(tc.path); err != nil || got != tc.onlyChoices {
			t.Errorf("%s: HoldsOnlyChoices = %v, %v; want %v, nil", tc.name, got, err, tc.onlyChoices)
		}
	}
}
