package session

// Tests for m8-d6 step 3a: the checkpoint and undo events, their validation,
// LoadCheckpoints, and the copy-store helpers. Nothing here runs git; every
// fixture lives in t.TempDir().

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
)

const (
	// testBlob and testBlob64 are well-formed git object ids (SHA-1 and SHA-256).
	testBlob   = "0123456789abcdef0123456789abcdef01234567"
	testBlob64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	// testSum is a well-formed SHA-256 digest.
	testSum = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	// testCommit is a well-formed commit id.
	testCommit = "89abcdef0123456789abcdef0123456789abcdef"
)

// sampleBefore returns a valid "before" file list: a git source, a copy source
// and a path that did not exist.
func sampleBefore() []CheckpointFile {
	return []CheckpointFile{
		{Path: "a.go", Pre: &FileState{Exists: true, Mode: "0644", Src: CheckpointSrcGit, Blob: testBlob}},
		{Path: "dir/b.go", Pre: &FileState{Exists: true, Mode: "0755", Src: CheckpointSrcCopy, SHA256: testSum}},
		{Path: "c.go", Pre: &FileState{Exists: false}},
	}
}

// sampleApplied returns the valid "applied" file list that matches sampleBefore.
func sampleApplied() []CheckpointFile {
	return []CheckpointFile{
		{Path: "a.go", Post: &FileState{Exists: true, Mode: "0644", SHA256: testSum}},
		{Path: "dir/b.go", Post: &FileState{Exists: true, Mode: "0755", SHA256: testSum}},
		{Path: "c.go", Post: &FileState{Exists: true, Mode: "0644", SHA256: testSum}},
	}
}

// openTestStore opens a store on a new session file with no background fsync, so
// a test sees only what an explicit flush wrote.
func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	s, err := New(path, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

// eventJSONLine marshals ev as one JSONL line, for tests that write a log by hand so
// they can break the rules the Record methods enforce.
func eventJSONLine(t *testing.T, ev any) string {
	t.Helper()
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b) + "\n"
}

// beforeLine builds a hand-written "before" checkpoint line, with no validation.
func beforeLine(t *testing.T, seq int, files []CheckpointFile) string {
	t.Helper()
	return eventJSONLine(t, checkpointEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeCheckpoint},
		Seq:       seq, Phase: checkpointPhaseBefore, Commit: testCommit, Base: CheckpointBaseStash, Files: files,
	})
}

// appliedLine builds a hand-written "applied" checkpoint line, with no validation.
func appliedLine(t *testing.T, seq int, files []CheckpointFile) string {
	t.Helper()
	return eventJSONLine(t, checkpointEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeCheckpoint},
		Seq:       seq, Phase: checkpointPhaseApplied, Files: files,
	})
}

// undoLine builds a hand-written undo line, with no validation.
func undoLine(t *testing.T, seq int, ok bool) string {
	t.Helper()
	return eventJSONLine(t, undoEvent{baseEvent: baseEvent{Version: eventVersion, Type: eventTypeUndo}, Seq: seq, OK: ok})
}

// writeLog, which writes the given lines to a new session file and returns its
// path, is in long_lines_test.go; the two copies of it collided when the
// session-reader fixes were merged in.

// TestRecordCheckpointBeforeIsDurable: entry point Store.RecordCheckpointBefore.
// The line is on disk when the call returns, with no Flush or Close by the test,
// because the caller commits the patch right after.
func TestRecordCheckpointBeforeIsDurable(t *testing.T) {
	s, path := openTestStore(t)
	if err := s.RecordCheckpointBefore(1, testCommit, CheckpointBaseStash, sampleBefore()); err != nil {
		t.Fatalf("RecordCheckpointBefore: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	cps, err := LoadCheckpoints(path)
	if err != nil {
		t.Fatalf("LoadCheckpoints: %v (file %q)", err, raw)
	}
	if len(cps) != 1 || cps[0].Seq != 1 || cps[0].Sealed {
		t.Fatalf("checkpoints = %+v, want one unsealed checkpoint 1 (file %q)", cps, raw)
	}

	if err := s.RecordCheckpointApplied(1, sampleApplied()); err != nil {
		t.Fatalf("RecordCheckpointApplied: %v", err)
	}
	if err := s.RecordUndo(1, true); err != nil {
		t.Fatalf("RecordUndo: %v", err)
	}
	cps, err = LoadCheckpoints(path)
	if err != nil {
		t.Fatalf("LoadCheckpoints: %v", err)
	}
	if len(cps) != 1 || !cps[0].Sealed || !cps[0].Undone {
		t.Fatalf("checkpoints = %+v, want sealed and undone with no Flush by the test", cps)
	}
}

// TestRecordCheckpointOnClosedStore: the Record methods return ErrClosed rather
// than dropping the line silently.
func TestRecordCheckpointOnClosedStore(t *testing.T) {
	s, _ := openTestStore(t)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := s.RecordCheckpointBefore(1, "", "", sampleBefore()); !errors.Is(err, ErrClosed) {
		t.Errorf("RecordCheckpointBefore = %v, want ErrClosed", err)
	}
	if err := s.RecordCheckpointApplied(1, sampleApplied()); !errors.Is(err, ErrClosed) {
		t.Errorf("RecordCheckpointApplied = %v, want ErrClosed", err)
	}
	if err := s.RecordUndo(1, true); !errors.Is(err, ErrClosed) {
		t.Errorf("RecordUndo = %v, want ErrClosed", err)
	}
}

// TestCheckpointEventsHaveNoContent: entry points of the three Record methods.
// Every key of every line they write belongs to the documented shape, so no
// field exists that could carry file content, a diff or a patch description.
func TestCheckpointEventsHaveNoContent(t *testing.T) {
	s, path := openTestStore(t)
	if err := s.RecordCheckpointBefore(1, testCommit, CheckpointBaseHead, sampleBefore()); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordCheckpointApplied(1, sampleApplied()); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordUndo(1, false); err != nil {
		t.Fatal(err)
	}

	top := map[string]bool{"v": true, "type": true, "seq": true, "phase": true, "commit": true, "base": true, "files": true, "ok": true}
	file := map[string]bool{"path": true, "pre": true, "post": true}
	state := map[string]bool{"exists": true, "mode": true, "src": true, "blob": true, "sha256": true}
	checkKeys := func(where string, m map[string]any, allowed map[string]bool) {
		for k := range m {
			if !allowed[k] {
				t.Errorf("%s has key %q, which is not part of the event shape", where, k)
			}
		}
	}

	lines := readLines(t, path)
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3", len(lines))
	}
	for _, line := range lines {
		checkKeys("line", line, top)
		files, _ := line["files"].([]any)
		for _, f := range files {
			fm := f.(map[string]any)
			checkKeys("file", fm, file)
			for _, key := range []string{"pre", "post"} {
				if st, ok := fm[key].(map[string]any); ok {
					checkKeys(key, st, state)
				}
			}
		}
	}
	// Optional fields are omitted when empty, and exists and ok are always there.
	if _, has := lines[1]["commit"]; has {
		t.Error("applied line carries commit")
	}
	if v, has := lines[2]["ok"]; !has || v != false {
		t.Errorf("undo line ok = %v (present %v), want false written", v, has)
	}
	files := lines[0]["files"].([]any)
	missing := files[2].(map[string]any)["pre"].(map[string]any)
	if len(missing) != 1 || missing["exists"] != false {
		t.Errorf("a missing file's pre = %v, want only exists:false", missing)
	}
}

// TestCheckpointEventLineCapped: the Record methods refuse a line over
// MaxCheckpointEventBytes and write nothing; a line under it is written.
func TestCheckpointEventLineCapped(t *testing.T) {
	s, path := openTestStore(t)

	var big []CheckpointFile
	for i := 0; i < MaxCheckpointFiles; i++ {
		big = append(big, CheckpointFile{
			Path: strings.Repeat("d", 590) + strconv.Itoa(i) + ".go",
			Pre:  &FileState{Exists: false},
		})
	}
	err := s.RecordCheckpointBefore(1, "", "", big)
	if !errors.Is(err, ErrCheckpointEventTooLarge) {
		t.Fatalf("over the cap: err = %v, want ErrCheckpointEventTooLarge", err)
	}
	if info, statErr := os.Stat(path); statErr != nil || info.Size() != 0 {
		t.Errorf("session file after a refused line: %v, %v; want empty", info, statErr)
	}

	var bigApplied []CheckpointFile
	for _, f := range big {
		bigApplied = append(bigApplied, CheckpointFile{Path: f.Path, Post: &FileState{Exists: false}})
	}
	if err := s.RecordCheckpointApplied(1, bigApplied); !errors.Is(err, ErrCheckpointEventTooLarge) {
		t.Errorf("applied over the cap: err = %v, want ErrCheckpointEventTooLarge", err)
	}

	if err := s.RecordCheckpointBefore(1, "", "", big[:10]); err != nil {
		t.Errorf("ten long paths (under the cap): %v", err)
	}
}

// TestCheckpointValidation: a table over each rule of design note section 3 for
// validateCheckpointFiles, and through the Record methods for the header rules.
func TestCheckpointValidation(t *testing.T) {
	gitPre := func(mut func(*FileState)) []CheckpointFile {
		st := &FileState{Exists: true, Mode: "0644", Src: CheckpointSrcGit, Blob: testBlob}
		mut(st)
		return []CheckpointFile{{Path: "a.go", Pre: st}}
	}
	copyPre := func(mut func(*FileState)) []CheckpointFile {
		st := &FileState{Exists: true, Mode: "0644", Src: CheckpointSrcCopy, SHA256: testSum}
		mut(st)
		return []CheckpointFile{{Path: "a.go", Pre: st}}
	}
	post := func(mut func(*FileState)) []CheckpointFile {
		st := &FileState{Exists: true, Mode: "0644", SHA256: testSum}
		mut(st)
		return []CheckpointFile{{Path: "a.go", Post: st}}
	}
	pathPre := func(p string) []CheckpointFile {
		return []CheckpointFile{{Path: p, Pre: &FileState{Exists: false}}}
	}
	many := func(n int) []CheckpointFile {
		var files []CheckpointFile
		for i := 0; i < n; i++ {
			files = append(files, CheckpointFile{Path: "f" + strconv.Itoa(i), Pre: &FileState{Exists: false}})
		}
		return files
	}
	noop := func(*FileState) {}

	tests := []struct {
		name    string
		phase   string
		files   []CheckpointFile
		wantErr bool
	}{
		{"sample before", checkpointPhaseBefore, sampleBefore(), false},
		{"sample applied", checkpointPhaseApplied, sampleApplied(), false},
		{"git source with 64-digit blob", checkpointPhaseBefore, gitPre(func(s *FileState) { s.Blob = testBlob64 }), false},
		{"nested clean path", checkpointPhaseBefore, pathPre("a/b/c.go"), false},
		{"count zero", checkpointPhaseBefore, nil, true},
		{"count 100", checkpointPhaseBefore, many(100), false},
		{"count 101", checkpointPhaseBefore, many(101), true},
		{"empty path", checkpointPhaseBefore, pathPre(""), true},
		{"dot path", checkpointPhaseBefore, pathPre("."), true},
		{"absolute path", checkpointPhaseBefore, pathPre("/etc/passwd"), true},
		{"parent element", checkpointPhaseBefore, pathPre("../x"), true},
		{"embedded parent element", checkpointPhaseBefore, pathPre("a/../../x"), true},
		{"unclean path", checkpointPhaseBefore, pathPre("a//b"), true},
		{"dot element", checkpointPhaseBefore, pathPre("./a"), true},
		{"trailing slash", checkpointPhaseBefore, pathPre("a/"), true},
		{"backslash", checkpointPhaseBefore, pathPre(`a\b`), true},
		{"newline in path", checkpointPhaseBefore, pathPre("a\nb"), true},
		{"tab in path", checkpointPhaseBefore, pathPre("a\tb"), true},
		{"escape in path", checkpointPhaseBefore, pathPre("a\x1bb"), true},
		{"backslash in applied path", checkpointPhaseApplied, []CheckpointFile{{Path: `a\b`, Post: &FileState{Exists: false}}}, true},
		{"duplicate paths", checkpointPhaseBefore, append(pathPre("a"), pathPre("a")...), true},
		{"before without pre", checkpointPhaseBefore, []CheckpointFile{{Path: "a"}}, true},
		{"before with post", checkpointPhaseBefore, []CheckpointFile{{Path: "a", Pre: &FileState{}, Post: &FileState{}}}, true},
		{"applied without post", checkpointPhaseApplied, []CheckpointFile{{Path: "a"}}, true},
		{"applied with pre", checkpointPhaseApplied, []CheckpointFile{{Path: "a", Pre: &FileState{}, Post: &FileState{}}}, true},
		{"unknown phase", "later", sampleBefore(), true},
		{"mode not octal", checkpointPhaseBefore, gitPre(func(s *FileState) { s.Mode = "0689" }), true},
		{"mode too short", checkpointPhaseBefore, gitPre(func(s *FileState) { s.Mode = "644" }), true},
		{"mode over 0777", checkpointPhaseBefore, gitPre(func(s *FileState) { s.Mode = "4755" }), true},
		{"mode missing", checkpointPhaseBefore, gitPre(func(s *FileState) { s.Mode = "" }), true},
		{"src unknown", checkpointPhaseBefore, gitPre(func(s *FileState) { s.Src = "net" }), true},
		{"src missing", checkpointPhaseBefore, gitPre(func(s *FileState) { s.Src = "" }), true},
		{"blob uppercase", checkpointPhaseBefore, gitPre(func(s *FileState) { s.Blob = strings.ToUpper(testBlob) }), true},
		{"blob like a flag", checkpointPhaseBefore, gitPre(func(s *FileState) { s.Blob = "--output=" + testBlob[:31] }), true},
		{"blob wrong length", checkpointPhaseBefore, gitPre(func(s *FileState) { s.Blob = testBlob[:39] }), true},
		{"git source without blob", checkpointPhaseBefore, gitPre(func(s *FileState) { s.Blob = "" }), true},
		{"git source with sha256", checkpointPhaseBefore, gitPre(func(s *FileState) { s.SHA256 = testSum }), true},
		{"copy source ok", checkpointPhaseBefore, copyPre(noop), false},
		{"copy source without sha256", checkpointPhaseBefore, copyPre(func(s *FileState) { s.SHA256 = "" }), true},
		{"copy source short sha256", checkpointPhaseBefore, copyPre(func(s *FileState) { s.SHA256 = testSum[:63] }), true},
		{"copy source uppercase sha256", checkpointPhaseBefore, copyPre(func(s *FileState) { s.SHA256 = strings.ToUpper(testSum) }), true},
		{"copy source with blob", checkpointPhaseBefore, copyPre(func(s *FileState) { s.Blob = testBlob }), true},
		{"missing file with mode", checkpointPhaseBefore, []CheckpointFile{{Path: "a", Pre: &FileState{Mode: "0644"}}}, true},
		{"missing file with src", checkpointPhaseBefore, []CheckpointFile{{Path: "a", Pre: &FileState{Src: CheckpointSrcGit}}}, true},
		{"post ok", checkpointPhaseApplied, post(noop), false},
		{"post without sha256", checkpointPhaseApplied, post(func(s *FileState) { s.SHA256 = "" }), true},
		{"post with src", checkpointPhaseApplied, post(func(s *FileState) { s.Src = CheckpointSrcCopy }), true},
		{"post with blob", checkpointPhaseApplied, post(func(s *FileState) { s.Blob = testBlob }), true},
		{"post bad mode", checkpointPhaseApplied, post(func(s *FileState) { s.Mode = "0999" }), true},
		{"post missing file with sha256", checkpointPhaseApplied, []CheckpointFile{{Path: "a", Post: &FileState{SHA256: testSum}}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateCheckpointFiles(tt.files, tt.phase)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateCheckpointFiles error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}

	// The header rules, through the Record methods; each refusal writes nothing.
	s, path := openTestStore(t)
	headers := []struct {
		name         string
		seq          int
		commit, base string
	}{
		{"seq zero", 0, "", ""},
		{"seq negative", -1, "", ""},
		{"commit without base", 1, testCommit, ""},
		{"base without commit", 1, "", CheckpointBaseStash},
		{"unknown base", 1, testCommit, "tag"},
		{"commit not an id", 1, "main", CheckpointBaseHead},
	}
	for _, h := range headers {
		if err := s.RecordCheckpointBefore(h.seq, h.commit, h.base, sampleBefore()); !errors.Is(err, ErrInvalidCheckpoint) {
			t.Errorf("%s: err = %v, want ErrInvalidCheckpoint", h.name, err)
		}
	}
	if err := s.RecordCheckpointApplied(1, sampleBefore()); !errors.Is(err, ErrInvalidCheckpoint) {
		t.Errorf("applied with before-shaped files: err = %v, want ErrInvalidCheckpoint", err)
	}
	if err := s.RecordUndo(0, true); !errors.Is(err, ErrInvalidCheckpoint) {
		t.Errorf("RecordUndo(0): err = %v, want ErrInvalidCheckpoint", err)
	}
	for _, p := range []string{`a\b`, "a\nb", "a\x00b"} {
		files := []CheckpointFile{{Path: p, Pre: &FileState{Exists: false}}}
		if err := s.RecordCheckpointBefore(1, "", "", files); !errors.Is(err, ErrInvalidCheckpoint) {
			t.Errorf("path %q: err = %v, want ErrInvalidCheckpoint", p, err)
		}
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Errorf("session file after refusals: %v, %v; want empty", info, err)
	}
}

// TestCheckpointLineBytes: entry point CheckpointLineBytes. For a before and an
// applied event the measure equals the length of the line actually written, and
// a line of exactly MaxCheckpointEventBytes is written while one byte more is
// refused.
func TestCheckpointLineBytes(t *testing.T) {
	s, path := openTestStore(t)
	if err := s.RecordCheckpointBefore(1, testCommit, CheckpointBaseStash, sampleBefore()); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordCheckpointApplied(1, sampleApplied()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(raw), "\n")
	gotBefore, err := CheckpointLineBytes(checkpointPhaseBefore, 1, testCommit, CheckpointBaseStash, sampleBefore())
	if err != nil || gotBefore != len(lines[0]) {
		t.Errorf("before: CheckpointLineBytes = %d, %v; written %d", gotBefore, err, len(lines[0]))
	}
	gotApplied, err := CheckpointLineBytes(checkpointPhaseApplied, 1, "", "", sampleApplied())
	if err != nil || gotApplied != len(lines[1]) {
		t.Errorf("applied: CheckpointLineBytes = %d, %v; written %d", gotApplied, err, len(lines[1]))
	}
	if _, err := CheckpointLineBytes("later", 1, "", "", sampleBefore()); err == nil {
		t.Error("an unknown phase was measured")
	}

	// The exact boundary. One path grows a byte at a time, so pad it until the
	// measured line is exactly the cap.
	build := func(pad int) []CheckpointFile {
		files := make([]CheckpointFile, 0, 10)
		for i := 0; i < 9; i++ {
			files = append(files, CheckpointFile{Path: strings.Repeat("d", 500) + strconv.Itoa(i), Pre: &FileState{Exists: false}})
		}
		return append(files, CheckpointFile{Path: strings.Repeat("e", pad), Pre: &FileState{Exists: false}})
	}
	base, err := CheckpointLineBytes(checkpointPhaseBefore, 2, "", "", build(1))
	if err != nil {
		t.Fatal(err)
	}
	pad := 1 + MaxCheckpointEventBytes - base // 'e' needs no JSON escaping: one byte each
	if got, _ := CheckpointLineBytes(checkpointPhaseBefore, 2, "", "", build(pad)); got != MaxCheckpointEventBytes {
		t.Fatalf("padded line = %d bytes, want exactly %d", got, MaxCheckpointEventBytes)
	}
	if err := s.RecordCheckpointBefore(2, "", "", build(pad)); err != nil {
		t.Errorf("a line of exactly the cap was refused: %v", err)
	}
	if err := s.RecordCheckpointBefore(3, "", "", build(pad+1)); !errors.Is(err, ErrCheckpointEventTooLarge) {
		t.Errorf("a line one byte over the cap: err = %v, want ErrCheckpointEventTooLarge", err)
	}
}

// TestLoadCheckpointsStack: entry point LoadCheckpoints. A before and applied
// pair, an undone one, one whose undo failed, and one left unsealed load with
// the right flags, pre and post merged, and the commit and base kept.
func TestLoadCheckpointsStack(t *testing.T) {
	s, path := openTestStore(t)
	rec := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	rec(s.RecordCheckpointBefore(1, testCommit, CheckpointBaseStash, sampleBefore()))
	rec(s.RecordCheckpointApplied(1, sampleApplied()))
	rec(s.RecordUndo(1, true))
	rec(s.RecordCheckpointBefore(2, testCommit, CheckpointBaseHead, sampleBefore()))
	rec(s.RecordCheckpointApplied(2, sampleApplied()))
	rec(s.RecordUndo(2, false))
	rec(s.RecordCheckpointBefore(3, "", "", sampleBefore()))

	cps, err := LoadCheckpoints(path)
	if err != nil {
		t.Fatalf("LoadCheckpoints: %v", err)
	}
	if len(cps) != 3 {
		t.Fatalf("got %d checkpoints, want 3", len(cps))
	}

	want := []struct {
		seq                      int
		base                     string
		sealed, undone, undoFail bool
	}{
		{1, CheckpointBaseStash, true, true, false},
		{2, CheckpointBaseHead, true, false, true},
		{3, "", false, false, false},
	}
	for i, w := range want {
		cp := cps[i]
		if cp.Seq != w.seq || cp.Base != w.base || cp.Sealed != w.sealed || cp.Undone != w.undone || cp.UndoFailed != w.undoFail {
			t.Errorf("checkpoint %d = %+v, want %+v", i, cp, w)
		}
		if w.base != "" && cp.Commit != testCommit {
			t.Errorf("checkpoint %d commit = %q, want %q", w.seq, cp.Commit, testCommit)
		}
		if len(cp.Files) != 3 {
			t.Fatalf("checkpoint %d has %d files, want 3", w.seq, len(cp.Files))
		}
		for _, f := range cp.Files {
			if f.Pre == nil {
				t.Errorf("checkpoint %d file %s lost its pre state", w.seq, f.Path)
			}
			if (f.Post != nil) != w.sealed {
				t.Errorf("checkpoint %d file %s post = %v, sealed %v", w.seq, f.Path, f.Post, w.sealed)
			}
		}
	}
	if got := cps[0].Files[2].Post; got == nil || !got.Exists || got.Mode != "0644" || got.SHA256 != testSum {
		t.Errorf("merged post of c.go = %+v", got)
	}
	if got := cps[0].Files[1].Pre; got == nil || got.Src != CheckpointSrcCopy || got.SHA256 != testSum {
		t.Errorf("merged pre of dir/b.go = %+v", got)
	}

	// A failed undo followed by a good one leaves the checkpoint undone.
	rec(s.RecordUndo(2, true))
	cps, err = LoadCheckpoints(path)
	if err != nil {
		t.Fatalf("LoadCheckpoints: %v", err)
	}
	if !cps[1].Undone || !cps[1].UndoFailed {
		t.Errorf("checkpoint 2 after a retried undo = %+v, want undone and UndoFailed", cps[1])
	}
}

// TestLoadCheckpointsEmpty: a log with no checkpoint events loads as none, and a
// missing file is an error.
func TestLoadCheckpointsEmpty(t *testing.T) {
	path := writeLog(t, lineUser, lineModel)
	cps, err := LoadCheckpoints(path)
	if err != nil || len(cps) != 0 {
		t.Errorf("LoadCheckpoints = %v, %v; want none", cps, err)
	}
	if _, err := LoadCheckpoints(filepath.Join(t.TempDir(), "absent.jsonl")); err == nil {
		t.Error("a missing file loaded without an error")
	}
}

// TestLoadCheckpointsMalformed: each inconsistency of design note section 3
// returns an error wrapping ErrMalformedSession.
func TestLoadCheckpointsMalformed(t *testing.T) {
	otherPaths := []CheckpointFile{
		{Path: "a.go", Post: &FileState{Exists: true, Mode: "0644", SHA256: testSum}},
		{Path: "dir/b.go", Post: &FileState{Exists: true, Mode: "0755", SHA256: testSum}},
		{Path: "z.go", Post: &FileState{Exists: false}},
	}
	swapped := sampleApplied()
	swapped[0], swapped[1] = swapped[1], swapped[0]
	badMode := sampleBefore()
	badMode[0].Pre.Mode = "0999"

	tests := []struct {
		name  string
		lines func(t *testing.T) []string
	}{
		{"seq repeats", func(t *testing.T) []string {
			return []string{beforeLine(t, 2, sampleBefore()), beforeLine(t, 2, sampleBefore())}
		}},
		{"seq goes down", func(t *testing.T) []string {
			return []string{beforeLine(t, 2, sampleBefore()), beforeLine(t, 1, sampleBefore())}
		}},
		{"applied for unknown seq", func(t *testing.T) []string {
			return []string{beforeLine(t, 1, sampleBefore()), appliedLine(t, 2, sampleApplied())}
		}},
		{"second applied", func(t *testing.T) []string {
			return []string{beforeLine(t, 1, sampleBefore()), appliedLine(t, 1, sampleApplied()), appliedLine(t, 1, sampleApplied())}
		}},
		{"applied paths differ", func(t *testing.T) []string {
			return []string{beforeLine(t, 1, sampleBefore()), appliedLine(t, 1, otherPaths)}
		}},
		{"applied paths reordered", func(t *testing.T) []string {
			return []string{beforeLine(t, 1, sampleBefore()), appliedLine(t, 1, swapped)}
		}},
		{"applied has fewer paths", func(t *testing.T) []string {
			return []string{beforeLine(t, 1, sampleBefore()), appliedLine(t, 1, sampleApplied()[:2])}
		}},
		{"undo for unknown seq", func(t *testing.T) []string {
			return []string{beforeLine(t, 1, sampleBefore()), appliedLine(t, 1, sampleApplied()), undoLine(t, 5, true)}
		}},
		{"undo for unsealed seq", func(t *testing.T) []string {
			return []string{beforeLine(t, 1, sampleBefore()), undoLine(t, 1, true)}
		}},
		{"entry fails validation", func(t *testing.T) []string {
			return []string{beforeLine(t, 1, badMode)}
		}},
		{"seq zero", func(t *testing.T) []string {
			return []string{beforeLine(t, 0, sampleBefore())}
		}},
		{"unknown phase", func(t *testing.T) []string {
			return []string{`{"v":1,"type":"checkpoint","seq":1,"phase":"during","files":[{"path":"a","pre":{"exists":false}}]}` + "\n"}
		}},
		{"wrong field type", func(t *testing.T) []string {
			return []string{`{"v":1,"type":"checkpoint","seq":"one","phase":"before"}` + "\n"}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeLog(t, tt.lines(t)...)
			cps, err := LoadCheckpoints(path)
			if !errors.Is(err, ErrMalformedSession) {
				t.Errorf("LoadCheckpoints = %v, %v; want an error wrapping ErrMalformedSession", cps, err)
			}
		})
	}
}

// TestLoadCheckpointsTornLine: a line that is not valid JSON ends the log, with
// no error, whether it is the last line or sits in the middle.
func TestLoadCheckpointsTornLine(t *testing.T) {
	good := beforeLine(t, 1, sampleBefore()) + appliedLine(t, 1, sampleApplied())
	torn := appliedLine(t, 1, sampleApplied())
	torn = torn[:len(torn)/2]

	t.Run("last line torn", func(t *testing.T) {
		path := writeLog(t, beforeLine(t, 1, sampleBefore()), torn)
		cps, err := LoadCheckpoints(path)
		if err != nil || len(cps) != 1 || cps[0].Sealed {
			t.Errorf("LoadCheckpoints = %+v, %v; want one unsealed checkpoint", cps, err)
		}
	})
	t.Run("middle line torn", func(t *testing.T) {
		path := writeLog(t, beforeLine(t, 1, sampleBefore()), "{\"v\":1,\"type\":\"che\n", appliedLine(t, 1, sampleApplied()))
		cps, err := LoadCheckpoints(path)
		if err != nil || len(cps) != 1 || cps[0].Sealed {
			t.Errorf("LoadCheckpoints = %+v, %v; want the log to end at the torn line", cps, err)
		}
	})
	t.Run("last line valid without newline", func(t *testing.T) {
		path := writeLog(t, strings.TrimSuffix(good, "\n"))
		cps, err := LoadCheckpoints(path)
		if err != nil || len(cps) != 1 || !cps[0].Sealed {
			t.Errorf("LoadCheckpoints = %+v, %v; want a sealed checkpoint", cps, err)
		}
	})
}

// TestLoadCheckpointsLongLines: entry point LoadCheckpoints. A tool.completed
// line of over 64 KiB, and one of over 2 MiB, ahead of, between and after the
// checkpoint events do not stop the load (a bufio.Scanner would fail on them).
func TestLoadCheckpointsLongLines(t *testing.T) {
	long := func(n int) string {
		return eventJSONLine(t, toolCompletedEvent{
			baseEvent: baseEvent{Version: eventVersion, Type: eventTypeToolCompleted},
			ID:        "c1", OK: true, Content: strings.Repeat("x", n),
		})
	}
	path := writeLog(t,
		long(70<<10), long(2<<20+1),
		beforeLine(t, 1, sampleBefore()),
		long(70<<10),
		appliedLine(t, 1, sampleApplied()),
		long(2<<20+1),
		undoLine(t, 1, true),
		long(70<<10),
	)
	cps, err := LoadCheckpoints(path)
	if err != nil {
		t.Fatalf("LoadCheckpoints: %v", err)
	}
	if len(cps) != 1 || !cps[0].Sealed || !cps[0].Undone {
		t.Errorf("checkpoints = %+v, want one sealed and undone", cps)
	}
}

// TestResumeIgnoresCheckpointEvents: entry point Resume. Checkpoint and undo
// lines between conversation lines change neither the conversation nor the
// transcript.
func TestResumeIgnoresCheckpointEvents(t *testing.T) {
	s, path := openTestStore(t)
	s.Record(agent.RecordAppend, userText("hello"))
	if err := s.RecordCheckpointBefore(1, testCommit, CheckpointBaseStash, sampleBefore()); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordCheckpointApplied(1, sampleApplied()); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordUndo(1, true); err != nil {
		t.Fatal(err)
	}
	s.Record(agent.RecordAppend, assistantText("done"))
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	conv, trans, err := Resume(path)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if conv == nil || len(trans.Messages) != 2 {
		t.Errorf("transcript has %d messages, want 2", len(trans.Messages))
	}
}

// TestHoldsOnlyChoicesFalseWithCheckpoint: a file with a checkpoint or undo line
// is not a choices-only file, so the caller keeps it; HoldsNoTurns agrees.
func TestHoldsOnlyChoicesFalseWithCheckpoint(t *testing.T) {
	for name, line := range map[string]string{
		"checkpoint": beforeLine(t, 1, sampleBefore()),
		"undo":       undoLine(t, 1, true),
	} {
		t.Run(name, func(t *testing.T) {
			path := writeLog(t, lineModel, lineAgent, line)
			if only, err := HoldsOnlyChoices(path); err != nil || only {
				t.Errorf("HoldsOnlyChoices = %v, %v; want false", only, err)
			}
			if none, err := HoldsNoTurns(path); err != nil || none {
				t.Errorf("HoldsNoTurns = %v, %v; want false", none, err)
			}
		})
	}
	path := writeLog(t, lineModel, lineAgent)
	if only, err := HoldsOnlyChoices(path); err != nil || !only {
		t.Errorf("control: HoldsOnlyChoices = %v, %v; want true", only, err)
	}
}

// TestSaveCheckpointCopyLimitsAndModes: entry point SaveCheckpointCopy. It
// returns the digest and size, creates folders 0700 and files 0600, refuses to
// overwrite, accepts exactly the limit, and removes a partial file on error.
func TestSaveCheckpointCopyLimitsAndModes(t *testing.T) {
	sessionPath := filepath.Join(t.TempDir(), "s.jsonl")
	dir := CheckpointDir(sessionPath, 1)
	content := "hello, checkpoint"
	wantSum := sha256.Sum256([]byte(content))

	sum, n, err := SaveCheckpointCopy(dir, 0, strings.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatalf("SaveCheckpointCopy at exactly the limit: %v", err)
	}
	if sum != hex.EncodeToString(wantSum[:]) || n != int64(len(content)) {
		t.Errorf("sum, n = %s, %d; want %x, %d", sum, n, wantSum, len(content))
	}
	got, err := os.ReadFile(filepath.Join(dir, "0"))
	if err != nil || string(got) != content {
		t.Errorf("copy holds %q, %v; want %q", got, err, content)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{
			dir:                     0o700,
			filepath.Join(dir, "0"): 0o600,
			filepath.Dir(dir):       0o700,
		} {
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != want {
				t.Errorf("mode of %s = %v, %v; want %v", filepath.Base(path), info.Mode().Perm(), err, want)
			}
		}
	}

	// The same index twice: O_EXCL refuses, and the first copy is untouched.
	if _, _, err := SaveCheckpointCopy(dir, 0, strings.NewReader("other"), 100); err == nil {
		t.Error("a second copy at the same index was accepted")
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "0")); string(got) != content {
		t.Errorf("first copy overwritten: %q", got)
	}

	// Over the limit: the sentinel error, and no partial file.
	_, _, err = SaveCheckpointCopy(dir, 1, strings.NewReader(content), int64(len(content))-1)
	if !errors.Is(err, ErrCheckpointCopyTooLarge) {
		t.Errorf("over the limit: err = %v, want ErrCheckpointCopyTooLarge", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "1")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("partial copy left behind: %v", err)
	}

	// A reader that fails part way leaves no partial file either.
	_, _, err = SaveCheckpointCopy(dir, 2, &failingReader{data: "abc"}, 100)
	if err == nil {
		t.Error("a failing reader was accepted")
	}
	if _, err := os.Lstat(filepath.Join(dir, "2")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("partial copy left behind after a read error: %v", err)
	}

	if _, _, err := SaveCheckpointCopy(dir, -1, strings.NewReader("x"), 1); err == nil {
		t.Error("a negative index was accepted")
	}
}

// TestSaveCheckpointCopySyncsFolders: entry point SaveCheckpointCopy. After the
// copy file it syncs the copy folder, and also the folder holding it and the
// session's checkpoint folder when the call created them; a later copy in an
// existing folder syncs only the copy folder; a failed sync is an error and
// leaves no copy.
func TestSaveCheckpointCopySyncsFolders(t *testing.T) {
	var synced []string
	failOn := ""
	old := syncDirFunc
	syncDirFunc = func(d string) error {
		synced = append(synced, d)
		if d == failOn {
			return errors.New("sync failed")
		}
		return nil
	}
	t.Cleanup(func() { syncDirFunc = old })

	base := t.TempDir()
	dir := CheckpointDir(filepath.Join(base, "s.jsonl"), 1)
	if _, _, err := SaveCheckpointCopy(dir, 0, strings.NewReader("x"), 10); err != nil {
		t.Fatalf("SaveCheckpointCopy: %v", err)
	}
	want := []string{dir, filepath.Dir(dir), base}
	if strings.Join(synced, "|") != strings.Join(want, "|") {
		t.Errorf("synced %v, want %v", synced, want)
	}

	synced = nil
	if _, _, err := SaveCheckpointCopy(dir, 1, strings.NewReader("y"), 10); err != nil {
		t.Fatal(err)
	}
	if len(synced) != 1 || synced[0] != dir {
		t.Errorf("second copy synced %v, want only %v", synced, dir)
	}

	failOn = dir
	if _, _, err := SaveCheckpointCopy(dir, 2, strings.NewReader("z"), 10); err == nil {
		t.Error("a failed folder sync was not reported")
	}
	if _, err := os.Lstat(filepath.Join(dir, "2")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("copy left behind after a failed sync: %v", err)
	}
}

// TestSyncDirectory: the real folder sync succeeds on a folder and fails on a
// missing one.
func TestSyncDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a folder cannot be opened for sync on windows")
	}
	if err := syncDirectory(t.TempDir()); err != nil {
		t.Errorf("syncDirectory: %v", err)
	}
	if err := syncDirectory(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing folder was synced")
	}
}

// failingReader yields data and then an error.
type failingReader struct {
	data string
	done bool
}

// Read returns the data on the first call and an error on the next.
func (r *failingReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, errors.New("read failed")
	}
	r.done = true
	return copy(p, r.data), nil
}

// TestOpenCheckpointCopyRefusesSymlink: entry point OpenCheckpointCopy. A
// regular copy opens; a symlink, a folder and a missing file do not.
func TestOpenCheckpointCopyRefusesSymlink(t *testing.T) {
	dir := CheckpointDir(filepath.Join(t.TempDir(), "s.jsonl"), 1)
	if _, _, err := SaveCheckpointCopy(dir, 0, strings.NewReader("copy"), 10); err != nil {
		t.Fatal(err)
	}
	f, err := OpenCheckpointCopy(dir, 0)
	if err != nil {
		t.Fatalf("OpenCheckpointCopy of a regular copy: %v", err)
	}
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(f)
	_ = f.Close()
	if buf.String() != "copy" {
		t.Errorf("read %q, want %q", buf.String(), "copy")
	}

	target := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "1")); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	if f, err := OpenCheckpointCopy(dir, 1); err == nil {
		_ = f.Close()
		t.Error("a symlink was opened")
	}

	if err := os.Mkdir(filepath.Join(dir, "2"), 0o700); err != nil {
		t.Fatal(err)
	}
	if f, err := OpenCheckpointCopy(dir, 2); err == nil {
		_ = f.Close()
		t.Error("a folder was opened")
	}
	if f, err := OpenCheckpointCopy(dir, 9); err == nil {
		_ = f.Close()
		t.Error("a missing copy was opened")
	}
	if f, err := OpenCheckpointCopy(dir, -1); err == nil {
		_ = f.Close()
		t.Error("a negative index was opened")
	}
}

// TestCheckpointDirNameFromIntegers: entry point CheckpointDir. The folder is
// next to the session file, named from the session file and one integer only.
func TestCheckpointDirNameFromIntegers(t *testing.T) {
	base := t.TempDir()
	sessionPath := filepath.Join(base, "20260101T000000-ABC.jsonl")
	got := CheckpointDir(sessionPath, 4)
	want := filepath.Join(base, "20260101T000000-ABC.checkpoints", "4")
	if got != want {
		t.Errorf("CheckpointDir = %q, want %q", got, want)
	}
	if _, err := strconv.Atoi(filepath.Base(got)); err != nil {
		t.Errorf("last element %q is not an integer", filepath.Base(got))
	}
	// Nothing is created by asking.
	if _, err := os.Lstat(filepath.Dir(got)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("CheckpointDir created a folder: %v", err)
	}
}

// TestRemoveCheckpointCopies: entry point RemoveCheckpointCopies. It removes the
// one checkpoint's folder, leaves the others, and an absent folder is not an
// error.
func TestRemoveCheckpointCopies(t *testing.T) {
	sessionPath := filepath.Join(t.TempDir(), "s.jsonl")
	for _, seq := range []int{1, 2} {
		if _, _, err := SaveCheckpointCopy(CheckpointDir(sessionPath, seq), 0, strings.NewReader("x"), 10); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveCheckpointCopies(sessionPath, 1); err != nil {
		t.Fatalf("RemoveCheckpointCopies: %v", err)
	}
	if _, err := os.Lstat(CheckpointDir(sessionPath, 1)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("checkpoint 1 folder remains: %v", err)
	}
	if _, err := os.Lstat(CheckpointDir(sessionPath, 2)); err != nil {
		t.Errorf("checkpoint 2 folder was removed: %v", err)
	}
	if err := RemoveCheckpointCopies(sessionPath, 7); err != nil {
		t.Errorf("removing an absent folder: %v", err)
	}
}

// TestCheckpointCopyBytesIgnoresTmpFolders: entry point CheckpointCopyBytes. It
// sums the numbered folders only: a tmp-* folder and a folder with any other
// name are not copies.
func TestCheckpointCopyBytesIgnoresTmpFolders(t *testing.T) {
	sessionPath := filepath.Join(t.TempDir(), "s.jsonl")
	if n, err := CheckpointCopyBytes(sessionPath); err != nil || n != 0 {
		t.Fatalf("no folder: %d, %v; want 0", n, err)
	}
	save := func(seq, idx int, size int) {
		t.Helper()
		if _, _, err := SaveCheckpointCopy(CheckpointDir(sessionPath, seq), idx, strings.NewReader(strings.Repeat("a", size)), 1<<20); err != nil {
			t.Fatal(err)
		}
	}
	save(1, 0, 5)
	save(1, 1, 7)
	save(2, 0, 3)

	tmp, err := NewCheckpointTmpDir(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "index"), bytes.Repeat([]byte("i"), 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(CheckpointDir(sessionPath, 1)), "notes")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "n"), bytes.Repeat([]byte("n"), 500), 0o600); err != nil {
		t.Fatal(err)
	}

	n, err := CheckpointCopyBytes(sessionPath)
	if err != nil || n != 15 {
		t.Errorf("CheckpointCopyBytes = %d, %v; want 15", n, err)
	}
}

// TestNewCheckpointTmpDirIsFreshAndPrivate: entry point NewCheckpointTmpDir.
// Every call makes a new folder named tmp-*, mode 0700, under the session's
// checkpoint folder.
func TestNewCheckpointTmpDirIsFreshAndPrivate(t *testing.T) {
	sessionPath := filepath.Join(t.TempDir(), "s.jsonl")
	a, err := NewCheckpointTmpDir(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewCheckpointTmpDir(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatalf("two calls returned the same folder %s", a)
	}
	root := filepath.Join(filepath.Dir(sessionPath), "s.checkpoints")
	for _, d := range []string{a, b} {
		if filepath.Dir(d) != root || !strings.HasPrefix(filepath.Base(d), "tmp-") {
			t.Errorf("folder %s is not a tmp-* folder directly under %s", d, root)
		}
		info, err := os.Stat(d)
		if err != nil || !info.IsDir() {
			t.Errorf("stat %s: %v, %v", d, info, err)
			continue
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
			t.Errorf("mode of %s = %v, want 0700", filepath.Base(d), info.Mode().Perm())
		}
	}
}

// ageFolder sets a folder's modification time to the given age ago.
func ageFolder(t *testing.T, dir string, age time.Duration) {
	t.Helper()
	old := time.Now().Add(-age)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
}

// TestSweepCheckpointTmp: entry point SweepCheckpointTmp. A fresh tmp-* folder
// is kept (it may be live); an aged one holding a stale index.lock is removed;
// numbered copy folders, however old, and anything not named tmp-* are kept.
func TestSweepCheckpointTmp(t *testing.T) {
	sessionPath := filepath.Join(t.TempDir(), "s.jsonl")
	aged := CheckpointTmpSweepAge + time.Minute

	fresh, err := NewCheckpointTmpDir(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fresh, "index.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	stale, err := NewCheckpointTmpDir(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "index.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "index"), []byte("idx"), 0o600); err != nil {
		t.Fatal(err)
	}
	ageFolder(t, stale, aged)

	if _, _, err := SaveCheckpointCopy(CheckpointDir(sessionPath, 1), 0, strings.NewReader("keep"), 10); err != nil {
		t.Fatal(err)
	}
	ageFolder(t, CheckpointDir(sessionPath, 1), aged)

	root := filepath.Dir(CheckpointDir(sessionPath, 1))
	notTmp := filepath.Join(root, "other")
	if err := os.Mkdir(notTmp, 0o700); err != nil {
		t.Fatal(err)
	}
	ageFolder(t, notTmp, aged)

	if err := SweepCheckpointTmp(sessionPath); err != nil {
		t.Fatalf("SweepCheckpointTmp: %v", err)
	}
	exists := func(p string) bool {
		_, err := os.Lstat(p)
		return err == nil
	}
	if !exists(fresh) {
		t.Error("a fresh tmp-* folder was removed")
	}
	if exists(stale) {
		t.Error("an aged tmp-* folder holding a stale index.lock was kept")
	}
	if !exists(filepath.Join(CheckpointDir(sessionPath, 1), "0")) {
		t.Error("a numbered copy folder was removed")
	}
	if !exists(notTmp) {
		t.Error("a folder not named tmp-* was removed")
	}

	// Once the fresh folder ages, the next sweep takes it.
	ageFolder(t, fresh, aged)
	if err := SweepCheckpointTmp(sessionPath); err != nil {
		t.Fatalf("second sweep: %v", err)
	}
	if exists(fresh) {
		t.Error("the folder was kept after it aged")
	}
}

// TestSweepCheckpointTmpNoFolder: a session with no checkpoint folder sweeps
// without error.
func TestSweepCheckpointTmpNoFolder(t *testing.T) {
	if err := SweepCheckpointTmp(filepath.Join(t.TempDir(), "s.jsonl")); err != nil {
		t.Errorf("SweepCheckpointTmp = %v, want nil", err)
	}
}

// TestSweepCheckpointTmpIsBestEffort: entry point SweepCheckpointTmp. One entry
// that cannot be removed does not stop the others being removed, and the error
// is returned. It needs a folder git-like permissions can make unremovable, so
// it skips on Windows and when run as root.
func TestSweepCheckpointTmpIsBestEffort(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("folder permissions do not stop a removal on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}

	sessionPath := filepath.Join(t.TempDir(), "s.jsonl")
	aged := CheckpointTmpSweepAge + time.Minute
	root := filepath.Join(filepath.Dir(sessionPath), "s.checkpoints")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}

	// Names sort tmp-a before tmp-b and tmp-c, so the failure comes first.
	stuck := filepath.Join(root, "tmp-a")
	locked := filepath.Join(stuck, "locked")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "index.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A read-only folder cannot lose its entries.
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	ageFolder(t, stuck, aged)

	var others []string
	for _, name := range []string{"tmp-b", "tmp-c"} {
		d := filepath.Join(root, name)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "index.lock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		ageFolder(t, d, aged)
		others = append(others, d)
	}

	err := SweepCheckpointTmp(sessionPath)
	if err == nil {
		t.Error("SweepCheckpointTmp returned nil though one folder could not be removed")
	}
	for _, d := range others {
		if _, statErr := os.Lstat(d); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("%s was not removed after an earlier failure: %v", filepath.Base(d), statErr)
		}
	}
	if _, statErr := os.Lstat(locked); statErr != nil {
		t.Errorf("the unremovable entry vanished: %v", statErr)
	}
}

// TestCheckpointRootNameSyncedInGitFlow: entry points NewCheckpointTmpDir and
// SaveCheckpointCopy, in the order the git flow runs them. NewCheckpointTmpDir
// creates the <id>.checkpoints folder first, so SaveCheckpointCopy finds it and
// would never sync its name; the session folder is therefore synced by
// NewCheckpointTmpDir, once, when it creates the folder. A second call, with the
// folder in place, syncs nothing. The earlier order, SaveCheckpointCopy alone,
// still syncs the session folder (TestSaveCheckpointCopySyncsFolders).
func TestCheckpointRootNameSyncedInGitFlow(t *testing.T) {
	var synced []string
	failOn := ""
	old := syncDirFunc
	syncDirFunc = func(d string) error {
		synced = append(synced, d)
		if d == failOn {
			return errors.New("sync failed")
		}
		return nil
	}
	t.Cleanup(func() { syncDirFunc = old })

	base := t.TempDir()
	sessionPath := filepath.Join(base, "s.jsonl")

	if _, err := NewCheckpointTmpDir(sessionPath); err != nil {
		t.Fatalf("NewCheckpointTmpDir: %v", err)
	}
	if len(synced) != 1 || synced[0] != base {
		t.Fatalf("NewCheckpointTmpDir synced %v, want only the session folder %v", synced, base)
	}

	// The copy now goes into a root that already exists: its own syncs are the
	// copy folder and that folder's name in the root, and never the session
	// folder again, which is why the first call had to do it.
	synced = nil
	dir := CheckpointDir(sessionPath, 1)
	if _, _, err := SaveCheckpointCopy(dir, 0, strings.NewReader("x"), 10); err != nil {
		t.Fatalf("SaveCheckpointCopy: %v", err)
	}
	want := []string{dir, filepath.Dir(dir)}
	if strings.Join(synced, "|") != strings.Join(want, "|") {
		t.Errorf("SaveCheckpointCopy synced %v, want %v", synced, want)
	}

	// A second tmp folder finds the root and syncs nothing.
	synced = nil
	if _, err := NewCheckpointTmpDir(sessionPath); err != nil {
		t.Fatal(err)
	}
	if len(synced) != 0 {
		t.Errorf("a second NewCheckpointTmpDir synced %v, want nothing", synced)
	}

	// A failed sync of the session folder is an error: Begin must not go on to
	// write an event that names copies in a folder whose name may be lost.
	other := filepath.Join(t.TempDir(), "t.jsonl")
	failOn = filepath.Dir(other)
	if _, err := NewCheckpointTmpDir(other); err == nil {
		t.Error("a failed session folder sync was not reported")
	}
}
