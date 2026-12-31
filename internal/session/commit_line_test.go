package session

// Test of m8-d9 step 4d: the commit line, Store.RecordCommit, and the rule that
// resume and repair ignore it (design note section 5.6, test 39).

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
)

// lineCommit is a fixed commit line for the HoldsNoTurns and HoldsOnlyChoices checks.
const lineCommit = `{"v":1,"type":"commit","turn":1,"id":"` + commitTestID + `","subject":"s","files":["a.go"]}` + "\n"

// commitTestID is a full SHA-1 object id.
const commitTestID = "0123456789abcdef0123456789abcdef01234567"

// TestCommitSessionLine (test 39, the store half): entry points Store.RecordCommit,
// Resume, a reopen of a torn file through New, HoldsNoTurns and HoldsOnlyChoices.
// RecordCommit writes one line with the turn, the full id, the subject and the
// files, at the place in the file where its caller called it (the store keeps call
// order, so a line recorded after a tool result is after that result's
// tool.completed line); the subject is cut at its first line, cleaned and held to
// 200 runes, also when it holds invalid UTF-8, and names are cleaned and held to 200
// names of 512 bytes; the line has no field for a body, a trailer or an author.
// Resume and repair ignore the line, and a file that holds a turn and a commit line
// holds turns. Control: a line of an unknown type, zzz, is treated the same way.
//
// Which calls get a line, and that the App records it after its call's result, are
// the App's rules, not the store's: TestGitCommitWritesItsSessionLine (a refused
// commit writes none, the line follows its tool.completed) and the cancel tests in
// internal/app/commit_record_test.go cover them.
func TestCommitSessionLine(t *testing.T) {
	// Two bytes each: the subject cut is in runes, not bytes.
	longSubject := strings.Repeat("\u00e9", 250)
	// The two-byte character spans bytes 511 and 512 of the name.
	longName := strings.Repeat("d/", 255) + "a\u00e9tail"
	many := make([]string, 250)
	for i := range many {
		many[i] = "f.go"
	}
	body := "subject line\n\nbody text\n\nKirsch-Session: abc\nKirsch-Model: m/x\nAuthor: someone"

	path := writeHookLog(t, func(s *Store) {
		s.RecordTurnStarted(4)
		s.Record(agent.RecordAppend, assistantToolCall("call-1", "git_commit", `{"message":"x"}`))
		s.Record(agent.RecordAppend, userToolResult("call-1", "git_commit", true, "committed"))
		s.RecordCommit(4, commitTestID, "fix the \x1b[31mparser\nsecond line", []string{"a.go", "b/c d.go\n\x1b[31m"})
		s.RecordTurnCompleted("success")
		s.RecordCommit(5, commitTestID, longSubject, []string{longName})
		s.RecordCommit(6, commitTestID, body, many)
		s.RecordCommit(7, commitTestID, "no files", nil)
		// Two invalid bytes: each becomes U+FFFD, three bytes, so the cleaned
		// subject is longer than the raw one and must not be cut by bytes.
		s.RecordCommit(8, commitTestID, "ab\xff\xfe", nil)
	})
	lines := readLines(t, path)
	var gotTypes []string
	for _, m := range lines {
		gotTypes = append(gotTypes, m["type"].(string))
	}
	wantTypes := []string{"turn.started", "assistant.message", "tool.completed", "commit", "turn.completed", "commit", "commit", "commit", "commit"}
	if !reflect.DeepEqual(gotTypes, wantTypes) {
		t.Fatalf("line types = %v, want %v (each line where it was recorded, in call order)", gotTypes, wantTypes)
	}
	if got := lines[8]["subject"].(string); got != "ab\ufffd\ufffd" {
		t.Errorf("subject with invalid UTF-8 = %q, want %q (nothing cut)", got, "ab\ufffd\ufffd")
	}

	wantFirst := map[string]any{
		"v": float64(1), "type": "commit", "turn": float64(4), "id": commitTestID,
		"subject": "fix the  [31mparser", "files": []any{"a.go", "b/c d.go  [31m"},
	}
	if !reflect.DeepEqual(lines[3], wantFirst) {
		t.Errorf("commit line = %v, want %v", lines[3], wantFirst)
	}

	if got := lines[5]["subject"].(string); got != strings.Repeat("\u00e9", 200) {
		t.Errorf("long subject has %d runes, want it cut to 200 with no split character", len([]rune(got)))
	}
	names, _ := lines[5]["files"].([]any)
	if len(names) != 1 {
		t.Fatalf("files = %v, want one name", lines[5]["files"])
	}
	if got := names[0].(string); len(got) != 511 || strings.Contains(got, "\u00e9") {
		t.Errorf("long name is %d bytes, want it cut to the 511 bytes before the two-byte character that crosses the 512 limit", len(got))
	}

	if got := lines[6]["subject"].(string); got != "subject line" {
		t.Errorf("subject = %q, want the first message line only", got)
	}
	if got := lines[6]["files"].([]any); len(got) != maxCommitFiles {
		t.Errorf("250 names gave %d, want %d", len(got), maxCommitFiles)
	}

	// No files is an empty list, not null: the shape export reads is always a list.
	if got, ok := lines[7]["files"].([]any); !ok || len(got) != 0 {
		t.Errorf("a commit with no files wrote files = %v, want an empty list", lines[7]["files"])
	}

	// The key set is the design's set, so no body, trailer or author can be there.
	allowed := map[string]bool{"v": true, "type": true, "turn": true, "id": true, "subject": true, "files": true}
	for _, m := range lines {
		if m["type"] != "commit" {
			continue
		}
		for k := range m {
			if !allowed[k] {
				t.Errorf("commit line has field %q, not in the design set", k)
			}
		}
		if s := m["subject"].(string); strings.Contains(s, "Kirsch-") || strings.Contains(s, "Author") {
			t.Errorf("subject %q holds a trailer or an author", s)
		}
	}

	// Resume and repair ignore the line.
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
	s.RecordCommit(1, commitTestID, "s", []string{"a.go"})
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
		t.Fatalf("Resume(with a commit line): %v", err)
	}
	if !reflect.DeepEqual(gotConv, wantConv) || !reflect.DeepEqual(gotTr, wantTr) {
		t.Errorf("resume differs with a commit line present:\n got %+v / %+v\nwant %+v / %+v", gotConv, gotTr, wantConv, wantTr)
	}

	// Repair: half a line after the commit is cut away, the three good lines stay.
	appendRaw(t, with, `{"v":1,"type":"commit","tu`)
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
	if want := []string{"user.message", "assistant.message", "commit"}; !reflect.DeepEqual(types, want) {
		t.Errorf("types after repair = %v, want %v", types, want)
	}

	// The two predicates: a file with a turn and a commit line holds turns, and so
	// does a file with a turn and an unknown type (the control).
	const lineZzz = `{"v":1,"type":"zzz"}` + "\n"
	for _, tc := range []struct{ name, content string }{
		{"user and commit", lineUser + lineCommit},
		{"commit alone", lineCommit},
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
