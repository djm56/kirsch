package session

// Tests for m8-d5 step B: the worktree line, LoadWorktree, and the rule that
// the line is a choice line (HoldsNoTurns, HoldsOnlyChoices, Resume, repair).

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
)

// sampleWorktree is the record the tests write.
var sampleWorktree = WorktreeRecord{
	Name:    "t1",
	Path:    ".kirsch/worktrees/t1",
	Branch:  "kirsch/t1",
	Base:    "0123456789abcdef0123456789abcdef01234567",
	Created: true,
}

// lineWorktree is sampleWorktree as the file holds it.
const lineWorktree = `{"v":1,"type":"worktree","name":"t1","path":".kirsch/worktrees/t1","branch":"kirsch/t1","base":"0123456789abcdef0123456789abcdef01234567","created":true}` + "\n"

// TestWorktreeLineRoundTrip: entry points Store.RecordWorktree and LoadWorktree.
// The line has the exact shape the design gives, the fields come back, a torn
// line reads as the end of the log, and no line reads as ok false. Control: an
// agent_changed line next to it is not confused with it, and a path that is
// absolute is refused, so no absolute path can reach the file.
func TestWorktreeLineRoundTrip(t *testing.T) {
	s, path := openTestStore(t)
	s.RecordAgentChanged("review", "built-in")
	s.RecordWorktree(sampleWorktree)
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	got, ok, err := LoadWorktree(path)
	if err != nil || !ok {
		t.Fatalf("LoadWorktree = %v, %v, %v; want the record", got, ok, err)
	}
	if got != sampleWorktree {
		t.Errorf("LoadWorktree = %+v, want %+v", got, sampleWorktree)
	}
	lines := readLines(t, path)
	want := []map[string]any{
		{"v": float64(1), "type": "agent_changed", "name": "review", "source": "built-in"},
		{"v": float64(1), "type": "worktree", "name": "t1", "path": ".kirsch/worktrees/t1", "branch": "kirsch/t1", "base": sampleWorktree.Base, "created": true},
	}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("lines = %v, want %v", lines, want)
	}
	// The key order of the line is the design's, byte for byte.
	if b, err := marshalWorktree(sampleWorktree); err != nil || string(b) != lineWorktree {
		t.Errorf("marshalWorktree = %q, %v; want %q", b, err, lineWorktree)
	}

	// created false is written, not left out.
	notCreated := sampleWorktree
	notCreated.Created = false
	if b, err := marshalWorktree(notCreated); err != nil || !strings.Contains(string(b), `"created":false`) {
		t.Errorf("marshalWorktree with created false = %q, %v; want the key written", b, err)
	}

	// A torn last line is the end of the log: the record before it is kept.
	torn := writeLog(t, lineWorktree, `{"v":1,"type":"worktree","name":"t2","pa`)
	if rec, ok, err := LoadWorktree(torn); err != nil || !ok || rec != sampleWorktree {
		t.Errorf("torn tail: LoadWorktree = %+v, %v, %v; want the record before it", rec, ok, err)
	}
	// A torn line before the record hides it, as for LoadAgentChoice.
	hidden := writeLog(t, `{"v":1,"type":"worktr`+"\n", lineWorktree)
	if rec, ok, err := LoadWorktree(hidden); err != nil || ok {
		t.Errorf("torn head: LoadWorktree = %+v, %v, %v; want ok false", rec, ok, err)
	}

	// No line, and only other lines, read as ok false.
	for name, content := range map[string]string{"empty": "", "agent only": lineAgent, "model only": lineModel} {
		p := writeLog(t, content)
		if rec, ok, err := LoadWorktree(p); err != nil || ok {
			t.Errorf("%s: LoadWorktree = %+v, %v, %v; want ok false", name, rec, ok, err)
		}
	}
	// Control: the agent line is still read by its own loader with the worktree
	// line beside it.
	if c, ok, err := LoadAgentChoice(path); err != nil || !ok || c.Name != "review" {
		t.Errorf("control: LoadAgentChoice = %+v, %v, %v", c, ok, err)
	}
	if _, _, err := LoadWorktree(filepath.Join(t.TempDir(), "missing.jsonl")); err == nil {
		t.Error("a missing file returned no error")
	}

	// An absolute, backslashed or empty path is refused and nothing is written.
	for _, bad := range []string{"/srv/repo/.kirsch/worktrees/t1", `.kirsch\worktrees\t1`, `C:\repo\wt`, ""} {
		rec := sampleWorktree
		rec.Path = bad
		if b, err := marshalWorktree(rec); err == nil {
			t.Errorf("marshalWorktree accepted path %q: %s", bad, b)
		}
	}
}

// TestValidateWorktree: entry point ValidateWorktree, the one check behind
// Store.RecordWorktree and App.SetWorktree. It is textual, so every row gives the
// same answer on every OS. Accepted: the one shape section 6 allows with a
// SHA-1 or SHA-256 lower-case hex base. Refused: each way a path can be absolute,
// carry a volume, climb out, be unclean, or be the wrong shape, and each bad base.
func TestValidateWorktree(t *testing.T) {
	sha1 := strings.Repeat("a1", 20)
	sha256 := strings.Repeat("0f", 32)
	for _, tc := range []struct {
		name, path, base string
		ok               bool
	}{
		{"sha-1 base", ".kirsch/worktrees/t1", sha1, true},
		{"sha-256 base", ".kirsch/worktrees/feature-x_1.2", sha256, true},
		{"empty path", "", sha1, false},
		{"leading slash", "/.kirsch/worktrees/t1", sha1, false},
		{"absolute", "/srv/repo/.kirsch/worktrees/t1", sha1, false},
		{"backslash", `.kirsch\worktrees\t1`, sha1, false},
		{"windows volume", "C:/repo/wt", sha1, false},
		{"colon in the name", ".kirsch/worktrees/a:b", sha1, false},
		{"dot-dot segment", ".kirsch/worktrees/../../x", sha1, false},
		{"dot-dot name", ".kirsch/worktrees/..", sha1, false},
		{"dot name", ".kirsch/worktrees/.", sha1, false},
		{"dot segment", ".kirsch/./worktrees/t1", sha1, false},
		{"empty segment", ".kirsch/worktrees//t1", sha1, false},
		{"trailing slash", ".kirsch/worktrees/t1/", sha1, false},
		{"no name", ".kirsch/worktrees/", sha1, false},
		{"two segments", ".kirsch/worktrees/a/b", sha1, false},
		{"other folder", "wt/t1", sha1, false},
		{"parent first", "../.kirsch/worktrees/t1", sha1, false},
		{"base empty", ".kirsch/worktrees/t1", "", false},
		{"base too short", ".kirsch/worktrees/t1", "abc", false},
		{"base 12 digits", ".kirsch/worktrees/t1", sha1[:12], false},
		{"base upper case", ".kirsch/worktrees/t1", strings.ToUpper(sha1), false},
		{"base not hex", ".kirsch/worktrees/t1", strings.Repeat("g", 40), false},
		{"base 41 digits", ".kirsch/worktrees/t1", sha1 + "a", false},
	} {
		err := ValidateWorktree(WorktreeRecord{Name: "t1", Branch: "kirsch/t1", Path: tc.path, Base: tc.base})
		if (err == nil) != tc.ok {
			t.Errorf("%s: ValidateWorktree(%q, %q) = %v, want ok %v", tc.name, tc.path, tc.base, err, tc.ok)
		}
		// The store refuses what the validator refuses, and writes nothing.
		if _, mErr := marshalWorktree(WorktreeRecord{Name: "t1", Branch: "kirsch/t1", Path: tc.path, Base: tc.base}); (mErr == nil) != tc.ok {
			t.Errorf("%s: marshalWorktree error = %v, want ok %v", tc.name, mErr, tc.ok)
		}
	}
}

// TestWorktreeLineIsAChoiceLine: entry points HoldsNoTurns, HoldsOnlyChoices,
// Resume and New (repair). A file with only worktree and model_changed lines
// holds no turns and holds only choices, so a caller abandons it; one that also
// holds a user.message is neither. Resume and repair ignore the line, as for
// model_changed. Control: each table row also holds without the worktree line,
// and a user.message flips both answers.
func TestWorktreeLineIsAChoiceLine(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name        string
		content     string
		noTurns     bool
		onlyChoices bool
	}{
		{"worktree alone", lineWorktree, true, true},
		{"worktree and model_changed", lineModel + lineWorktree, true, true},
		{"worktree model_changed and agent_changed", lineModel + lineAgent + lineWorktree, true, true},
		{"worktree and hook_ran", lineWorktree + lineHookRan, true, false},
		{"worktree and user.message (control)", lineModel + lineWorktree + lineUser, false, false},
		{"user.message and worktree (control)", lineUser + lineWorktree, false, false},
		{"damaged line after worktree (control)", lineWorktree + `{"v":1,"type":"workt`, false, false},
	} {
		p := writeHoldsCase(t, dir, tc.name, tc.content)
		if got, err := HoldsNoTurns(p); err != nil || got != tc.noTurns {
			t.Errorf("%s: HoldsNoTurns = %v, %v; want %v, nil", tc.name, got, err, tc.noTurns)
		}
		if got, err := HoldsOnlyChoices(p); err != nil || got != tc.onlyChoices {
			t.Errorf("%s: HoldsOnlyChoices = %v, %v; want %v, nil", tc.name, got, err, tc.onlyChoices)
		}
	}

	// Resume reads the same conversation with or without the worktree line, and
	// repair keeps the line and cuts only the torn tail.
	write := func(withLine bool) string {
		s, path := openTestStore(t)
		if withLine {
			s.RecordWorktree(sampleWorktree)
		}
		s.Record(agent.RecordAppend, userText("hello"))
		s.Record(agent.RecordAppend, assistantText("done"))
		if err := s.Flush(); err != nil {
			t.Fatal(err)
		}
		return path
	}
	with, without := write(true), write(false)
	convWith, transWith, err := Resume(with)
	if err != nil {
		t.Fatalf("Resume with the worktree line: %v", err)
	}
	convWithout, transWithout, err := Resume(without)
	if err != nil {
		t.Fatalf("Resume without it: %v", err)
	}
	if len(transWith.Messages) != 2 || len(transWith.Messages) != len(transWithout.Messages) {
		t.Errorf("transcripts hold %d and %d messages, want 2 and 2", len(transWith.Messages), len(transWithout.Messages))
	}
	if !reflect.DeepEqual(convWith.Messages, convWithout.Messages) {
		t.Errorf("conversations differ:\n with    %+v\n without %+v", convWith.Messages, convWithout.Messages)
	}

	torn := writeLog(t, lineWorktree, lineUser, `{"v":1,"type":"assistant.mes`)
	st, err := New(torn, WithCadence(1<<40))
	if err != nil {
		t.Fatalf("New on a torn file: %v", err)
	}
	if !st.Recovered() {
		t.Error("the torn file was not reported as repaired")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if rec, ok, err := LoadWorktree(torn); err != nil || !ok || rec != sampleWorktree {
		t.Errorf("after repair LoadWorktree = %+v, %v, %v; want the record kept", rec, ok, err)
	}
}
