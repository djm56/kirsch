package jsonfe

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/event"
)

var errBoom = errors.New("boom")

// syncBuf is a bytes.Buffer safe for the writer goroutine and the test to use at
// once.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// testWriter records what it is given. gate, when set, runs at the start of each
// Write with the 1-based count of Writes begun; it may block. failAt, when not
// zero, makes that Write return errBoom without recording the line.
type testWriter struct {
	out    syncBuf
	mu     sync.Mutex
	n      int
	gate   func(n int)
	failAt int
}

func (w *testWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.n++
	n := w.n
	w.mu.Unlock()
	if w.gate != nil {
		w.gate(n)
	}
	if w.failAt == n {
		return 0, errBoom
	}
	return w.out.Write(p)
}

// outLine is one parsed output line.
type outLine struct {
	Type string         `json:"type"`
	Seq  int64          `json:"seq"`
	Data map[string]any `json:"data"`
	raw  string
}

// parseLines parses every line of s, failing the test on one that is not a
// complete JSON object with type, seq and data.
func parseLines(t *testing.T, s string) []outLine {
	t.Helper()
	if s == "" {
		return nil
	}
	if !strings.HasSuffix(s, "\n") {
		t.Fatalf("output does not end in a newline: %q", s)
	}
	var out []outLine
	for _, raw := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		var l outLine
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			t.Fatalf("line %q is not JSON: %v", raw, err)
		}
		if l.Type == "" || l.Seq == 0 || l.Data == nil {
			t.Fatalf("line %q lacks type, seq or data", raw)
		}
		l.raw = raw
		out = append(out, l)
	}
	return out
}

// requireSeqRun fails unless the lines' seq run 1, 2, 3, ... with no gap.
func requireSeqRun(t *testing.T, lines []outLine) {
	t.Helper()
	for i, l := range lines {
		if l.Seq != int64(i+1) {
			t.Fatalf("line %d has seq %d, want %d (a gap or a reorder)", i, l.Seq, i+1)
		}
	}
}

// types returns the lines' type names in order.
func types(lines []outLine) []string {
	var out []string
	for _, l := range lines {
		out = append(out, l.Type)
	}
	return out
}

// waitFor polls cond until it holds, failing the test after five seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// state reads fields under the frontend's mutex.
func (f *Frontend) state(read func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	read()
}

// lostCount reads the count out of an ErrLinesLost in err, or -1 if there is none.
func lostCount(err error) int {
	if err == nil || !errors.Is(err, ErrLinesLost) {
		return -1
	}
	key := ErrLinesLost.Error() + ": "
	s := err.Error()
	i := strings.Index(s, key)
	if i < 0 {
		return -1
	}
	rest := s[i+len(key):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	n, _ := strconv.Atoi(rest[:end])
	return n
}

// notice is a one-line event for filling the queue.
func notice(i int) event.Notice { return event.Notice{Text: fmt.Sprintf("n%d", i)} }

// closeWithin runs f.Close and fails if it takes longer than d.
func closeWithin(t *testing.T, f *Frontend, d time.Duration) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f.Close() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		t.Fatalf("Close did not return within %v", d)
		return nil
	}
}

// ---- line shape ------------------------------------------------------------

// TestLineShape: one line per event, with the expected type, seq and data, in
// the order sent, ending in a newline.
func TestLineShape(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.SessionStarted{SessionID: "s1", Endpoint: "e", Model: "m", Version: "v"})
	f.Send(event.Notice{Text: "hi <b>", BeforeTool: 2})
	f.Send(event.ToolCompleted{ID: 3, Name: "run", OK: true, Elapsed: 1500 * time.Nanosecond})
	f.Send(event.TurnComplete{})
	f.Send(event.Usage{InputTokens: 5})
	if err := f.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	want := []string{
		`{"type":"session_started","seq":1,"data":{"session_id":"s1","endpoint":"e","model":"m","version":"v","shadow":false}}`,
		`{"type":"notice","seq":2,"data":{"text":"hi <b>","before_tool":2}}`,
		`{"type":"tool_completed","seq":3,"data":{"id":3,"name":"run","target":"","ok":true,"summary":"","content":"","truncated":false,"error_kind":"","error_msg":"","elapsed_ns":1500}}`,
		`{"type":"turn_complete","seq":4,"data":{}}`,
		`{"type":"usage","seq":5,"data":{"input_tokens":5,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0}}`,
	}
	got := strings.Split(strings.TrimSuffix(w.out.String(), "\n"), "\n")
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d:\n%s", len(got), len(want), w.out.String())
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d:\n got %s\nwant %s", i+1, got[i], want[i])
		}
	}
}

// TestNilSlicesEncodeAsEmptyArrays: a nil slice field is written as [], never
// null, for every slice field of every event.
func TestNilSlicesEncodeAsEmptyArrays(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.ApprovalRequested{ID: 1})
	f.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{}) // decided, so Close has no lost request to count
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	s := w.out.String()
	if strings.Contains(s, "null") {
		t.Errorf("a field was written as null: %s", s)
	}
	for _, key := range []string{`"detail":[]`, `"argv":[]`, `"diff_lines":[]`} {
		if !strings.Contains(s, key) {
			t.Errorf("output lacks %s: %s", key, s)
		}
	}
	// Every slice field of every event type gets the same treatment, so a type
	// added later cannot write null.
	for _, e := range Types {
		rt := reflect.TypeOf(e.Event)
		for i := 0; i < rt.NumField(); i++ {
			if rt.Field(i).Type.Kind() != reflect.Slice {
				continue
			}
			p, err := encodeEvent(e.Event)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(p.data, []byte("null")) {
				t.Errorf("%s encodes a nil slice as null: %s", e.Type, p.data)
			}
		}
	}
}

// TestContextAddedWritesNoLines: context_added carries source, summary and bytes
// and never the added text (A1).
func TestContextAddedWritesNoLines(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.ContextAdded{Source: "hook:a", Summary: "added", Bytes: 9, Lines: []string{"secret line"}})
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	want := `{"type":"context_added","seq":1,"data":{"source":"hook:a","summary":"added","bytes":9}}` + "\n"
	if got := w.out.String(); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestSessionStartedWithoutWorktreeIsUnchanged (m8-d5, test 16): the
// session_started line of a run with no worktree is byte-for-byte the golden line
// of before the field existed, with no "worktree" key. With a worktree the data
// holds a worktree object of name, relative path, branch, short base and created,
// and no absolute path. Control: a Shadow change shows the golden comparison can
// fail.
func TestSessionStartedWithoutWorktreeIsUnchanged(t *testing.T) {
	send := func(ev event.SessionStarted) string {
		t.Helper()
		w := &testWriter{}
		f := New(w)
		f.Send(ev)
		if err := f.Close(); err != nil {
			t.Fatalf("Close = %v", err)
		}
		return strings.TrimSuffix(w.out.String(), "\n")
	}
	const golden = `{"type":"session_started","seq":1,"data":{"session_id":"s1","endpoint":"e","model":"m","version":"v","shadow":false}}`

	base := event.SessionStarted{SessionID: "s1", Endpoint: "e", Model: "m", Version: "v"}
	if got := send(base); got != golden {
		t.Errorf("no worktree:\n got %s\nwant %s", got, golden)
	}

	// Control: the comparison above can fail.
	shadow := base
	shadow.Shadow = true
	if got := send(shadow); got == golden {
		t.Error("control: a Shadow change left the line equal to the golden bytes")
	}

	withWT := base
	withWT.Worktree = &event.WorktreeInfo{Name: "t1", Path: ".kirsch/worktrees/t1", Branch: "kirsch/t1", Base: "0123456789ab", Created: true}
	got := send(withWT)
	const want = `{"type":"session_started","seq":1,"data":{"session_id":"s1","endpoint":"e","model":"m","version":"v","shadow":false,"worktree":{"name":"t1","path":".kirsch/worktrees/t1","branch":"kirsch/t1","base":"0123456789ab","created":true}}}`
	if got != want {
		t.Errorf("with worktree:\n got %s\nwant %s", got, want)
	}
	var line struct {
		Data struct {
			Worktree map[string]any `json:"worktree"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(got), &line); err != nil {
		t.Fatal(err)
	}
	for k, v := range line.Data.Worktree {
		if s, ok := v.(string); ok && strings.HasPrefix(s, "/") {
			t.Errorf("worktree.%s = %q looks like an absolute path", k, s)
		}
	}
}

// TestPatchProposedIsAListedLine(design note 11.2; named TestPatchProposedLineShape
// before step C): patch_proposed is a listed line type, and it, session_started
// and session_ended write every field of the m8-d4 shape, `shadow` and `proposed`
// included when false and zero. A nil slice is [], never null. The golden lines
// are the contract for a harness reading the stream.
func TestPatchProposedIsAListedLine(t *testing.T) {
	listed := false
	for _, e := range Types {
		if e.Type == "patch_proposed" && reflect.TypeOf(e.Event) == reflect.TypeOf(event.PatchProposed{}) {
			listed = true
		}
	}
	if !listed {
		t.Fatal(`Types has no "patch_proposed" entry for event.PatchProposed`)
	}

	w := &testWriter{}
	f := New(w)
	f.Send(event.SessionStarted{SessionID: "s1", Endpoint: "e", Model: "m", Version: "v", Shadow: true})
	f.Send(event.PatchProposed{
		N: 2, Call: "toolu_1", Description: "d",
		Paths: []string{"a.go", "b.go"}, Ops: []string{"modify", "rename"},
		OldPaths: []string{"", "old.go"}, AfterSHA256: []string{"h1", "h2"},
		Added: 3, Removed: 1, Overlaps: []string{"1"},
		Diff: "diff --git", DiffBytes: 10, DiffSHA256: "x",
	})
	f.Send(event.SessionEnded{Status: "done", Turns: 1, Proposed: 1})
	if err := f.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	want := []string{
		`{"type":"session_started","seq":1,"data":{"session_id":"s1","endpoint":"e","model":"m","version":"v","shadow":true}}`,
		`{"type":"patch_proposed","seq":2,"data":{"n":2,"call":"toolu_1","description":"d","paths":["a.go","b.go"],"ops":["modify","rename"],"old_paths":["","old.go"],"after_sha256":["h1","h2"],"added":3,"removed":1,"moves":[],"overlaps":["1"],"diff":"diff --git","diff_bytes":10,"diff_sha256":"x"}}`,
		`{"type":"session_ended","seq":3,"data":{"status":"done","turns":1,"proposed":1}}`,
	}
	got := strings.Split(strings.TrimSuffix(w.out.String(), "\n"), "\n")
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d:\n%s", len(got), len(want), w.out.String())
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d:\n got %s\nwant %s", i+1, got[i], want[i])
		}
	}

	// The zero values are written too, not omitted.
	p, err := encodeEvent(event.SessionEnded{Status: "done"})
	if err != nil || string(p.data) != `{"status":"done","turns":0,"proposed":0}` {
		t.Errorf("zero session_ended = %s, %v; want proposed written as 0", p.data, err)
	}
}

// TestPatchProposedStreamDiffIsScrubbed: a diff with CRLF and a terminal escape
// comes out of the stream scrubbed, and diff_sha256 is still the hash of the
// exact bytes the event carried in, so a consumer can tell the stream text is not
// the exact diff.
func TestPatchProposedStreamDiffIsScrubbed(t *testing.T) {
	exact := "--- a\r\n+++ b\r\n+x\x1b[31mred\x1b[0m\x07\n"
	sum := sha256.Sum256([]byte(exact))
	wantHash := hex.EncodeToString(sum[:])

	w := &testWriter{}
	f := New(w)
	f.Send(event.PatchProposed{N: 1, Diff: exact, DiffBytes: len(exact), DiffSHA256: wantHash})
	if err := f.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	lines := parseLines(t, w.out.String())
	if len(lines) != 1 || lines[0].Type != "patch_proposed" {
		t.Fatalf("lines = %v, want one patch_proposed", types(lines))
	}
	streamDiff, _ := lines[0].Data["diff"].(string)
	requireClean(t, "diff", streamDiff)
	if strings.Contains(streamDiff, "\x07") {
		t.Errorf("the stream diff still holds a BEL: %q", streamDiff)
	}
	if streamDiff == exact {
		t.Error("the stream diff equals the exact diff, so nothing was scrubbed")
	}
	if got := lines[0].Data["diff_sha256"]; got != wantHash {
		t.Errorf("diff_sha256 = %v, want the hash of the exact diff %s", got, wantHash)
	}
	streamSum := sha256.Sum256([]byte(streamDiff))
	if hex.EncodeToString(streamSum[:]) == wantHash {
		t.Error("the hash of the stream diff equals diff_sha256, so a consumer cannot tell the text was changed")
	}
}

// TestReadOnlyLineCarriesSourceAndEvent: the read_only line of m85-d6 holds the
// hook's name as source and the event it was handling, beside active and reason
// (D12). This is the golden for that line.
func TestReadOnlyLineCarriesSourceAndEvent(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.ReadOnly{Active: true, Reason: "exit status 3", Source: "gate", Event: "patch_applied"})
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	want := `{"type":"read_only","seq":1,"data":{"active":true,"reason":"exit status 3","source":"gate","event":"patch_applied"}}` + "\n"
	if got := w.out.String(); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestNudgeIsAListedLine (m8-d8, test 22): nudge is a listed line type for
// event.Nudge, it writes every field, a nil command is [] and never null, and it
// is written after the reply's text and usage lines and before turn_complete.
// Control: a command with a terminal escape comes out scrubbed.
func TestNudgeIsAListedLine(t *testing.T) {
	listed := false
	for _, e := range Types {
		if e.Type == "nudge" && reflect.TypeOf(e.Event) == reflect.TypeOf(event.Nudge{}) {
			listed = true
		}
	}
	if !listed {
		t.Fatal(`Types has no "nudge" entry for event.Nudge`)
	}

	w := &testWriter{}
	f := New(w)
	f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "done"})
	f.Send(event.Usage{InputTokens: 1})
	f.Send(event.SessionUsage{})
	f.Send(event.Nudge{Reason: "unverified_patches", Patches: 2, Command: []string{"go", "test", "./..."}})
	f.Send(event.Nudge{Reason: "unverified_patches", Patches: 1})
	f.Send(event.Nudge{Reason: "unverified_patches", Patches: 1, Command: []string{"x\x1b[31my"}})
	f.Send(event.TurnComplete{})
	if err := f.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	lines := parseLines(t, w.out.String())
	requireSeqRun(t, lines)
	want := []string{"text", "usage", "session_usage", "nudge", "nudge", "nudge", "turn_complete"}
	if got := types(lines); !reflect.DeepEqual(got, want) {
		t.Fatalf("types = %v, want %v", got, want)
	}
	if got, want := lines[3].raw, `{"type":"nudge","seq":4,"data":{"reason":"unverified_patches","patches":2,"command":["go","test","./..."]}}`; got != want {
		t.Errorf("nudge line:\n got %s\nwant %s", got, want)
	}
	if got, want := lines[4].raw, `{"type":"nudge","seq":5,"data":{"reason":"unverified_patches","patches":1,"command":[]}}`; got != want {
		t.Errorf("nudge line with no command:\n got %s\nwant %s", got, want)
	}
	cmd, _ := lines[5].Data["command"].([]any)
	if len(cmd) != 1 {
		t.Fatalf("command = %v, want one element", lines[5].Data["command"])
	}
	s, _ := cmd[0].(string)
	requireClean(t, "command[0]", s)
	if s == "x\x1b[31my" {
		t.Error("the escape sequence in the command reached the stream unscrubbed")
	}
}

// ---- text ------------------------------------------------------------------

// TestTextCoalescing: deltas of two blocks and then Close give two text lines,
// the last whole, and a dropped type between two deltas does not split a block.
func TestTextCoalescing(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "Hel"})
	f.Send(event.ThinkingDelta{BlockID: 9, Delta: "hmm"}) // dropped: no flush
	f.Send(event.Budget{EstimatedTokens: 5})              // dropped: no flush
	f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "lo "})
	f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "world"})
	f.Send(event.AssistantTextDelta{BlockID: 2, Delta: "second"})
	f.Send(event.AssistantTextDelta{BlockID: 2, Delta: " block"})
	if err := f.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	lines := parseLines(t, w.out.String())
	requireSeqRun(t, lines)
	if got := types(lines); !reflect.DeepEqual(got, []string{"text", "text"}) {
		t.Fatalf("types = %v, want two text lines", got)
	}
	if lines[0].Data["text"] != "Hello world" || lines[0].Data["block_id"] != float64(1) {
		t.Errorf("first text = %v", lines[0].Data)
	}
	if lines[1].Data["text"] != "second block" || lines[1].Data["block_id"] != float64(2) {
		t.Errorf("last text = %v", lines[1].Data)
	}
}

// TestTextBlockSplitByToolEventIsJoinedByBlockID: an emitted event between two
// deltas of one block ends the first text line; the rest is a new line with the
// same block_id, and joining them in seq order gives the block.
func TestTextBlockSplitByToolEventIsJoinedByBlockID(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.AssistantTextDelta{BlockID: 4, Delta: "before "})
	f.Send(event.ToolStarted{ID: 1, Name: "x"})
	f.Send(event.AssistantTextDelta{BlockID: 4, Delta: "after"})
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	lines := parseLines(t, w.out.String())
	requireSeqRun(t, lines)
	if got := types(lines); !reflect.DeepEqual(got, []string{"text", "tool_started", "text"}) {
		t.Fatalf("types = %v", got)
	}
	joined := ""
	for _, l := range lines {
		if l.Type == "text" && l.Data["block_id"] == float64(4) {
			joined += l.Data["text"].(string)
		}
	}
	if joined != "before after" {
		t.Errorf("joined = %q", joined)
	}
}

// TestFlushAndEventAreEnqueuedTogether: the text line and the event that caused
// the flush get consecutive seq even while another goroutine writes control-lane
// lines.
func TestFlushAndEventAreEnqueuedTogether(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "t"})
	f.Send(event.ToolCompleted{ID: 1, Name: "n"})
	f.Send(event.ToolStarted{ID: 2})
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	lines := parseLines(t, w.out.String())
	requireSeqRun(t, lines)
	if got := types(lines); !reflect.DeepEqual(got, []string{"text", "tool_completed", "tool_started"}) {
		t.Fatalf("types = %v", got)
	}
}

// ---- tool output ------------------------------------------------------------

// TestToolOutputCarriesSplitSequences: incomplete tails are held per tool ID and
// put in front of that tool's next chunk, so a split character, escape or CRLF
// scrubs as it would whole.
func TestToolOutputCarriesSplitSequences(t *testing.T) {
	chunks := func(lines []outLine, id float64) []string {
		var out []string
		for _, l := range lines {
			if l.Type == "tool_output" && l.Data["id"] == id {
				out = append(out, l.Data["chunk"].(string))
			}
		}
		return out
	}

	t.Run("split rune with another tool in between", func(t *testing.T) {
		w := &testWriter{}
		f := New(w)
		f.Send(event.CommandOutputChunk{ID: 1, Chunk: "caf\xc3"})
		f.Send(event.CommandOutputChunk{ID: 2, Chunk: "other"})
		f.Send(event.CommandOutputChunk{ID: 1, Chunk: "\xa9 ok"})
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		lines := parseLines(t, w.out.String())
		requireSeqRun(t, lines)
		var got []string
		for _, l := range lines {
			got = append(got, l.Data["chunk"].(string))
		}
		if want := []string{"caf", "other", "é ok"}; !reflect.DeepEqual(got, want) {
			t.Errorf("chunks = %q, want %q", got, want)
		}
	})
	t.Run("split escape", func(t *testing.T) {
		w := &testWriter{}
		f := New(w)
		f.Send(event.CommandOutputChunk{ID: 1, Chunk: "a\x1b[3"})
		f.Send(event.CommandOutputChunk{ID: 1, Chunk: "1mb"})
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		got := chunks(parseLines(t, w.out.String()), 1)
		if want := []string{"a", "b"}; !reflect.DeepEqual(got, want) {
			t.Errorf("chunks = %q, want %q", got, want)
		}
	})
	t.Run("split CRLF", func(t *testing.T) {
		w := &testWriter{}
		f := New(w)
		f.Send(event.CommandOutputChunk{ID: 1, Chunk: "a\r"})
		f.Send(event.CommandOutputChunk{ID: 1, Chunk: "\nb"})
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		got := chunks(parseLines(t, w.out.String()), 1)
		if want := []string{"a", "\nb"}; !reflect.DeepEqual(got, want) {
			t.Errorf("chunks = %q, want %q", got, want)
		}
	})
	t.Run("held tail is flushed before tool_completed", func(t *testing.T) {
		w := &testWriter{}
		f := New(w)
		f.Send(event.CommandOutputChunk{ID: 1, Chunk: "x\xc3"})
		f.Send(event.ToolCompleted{ID: 1, Name: "run"})
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		lines := parseLines(t, w.out.String())
		requireSeqRun(t, lines)
		if got := types(lines); !reflect.DeepEqual(got, []string{"tool_output", "tool_output", "tool_completed"}) {
			t.Fatalf("types = %v", got)
		}
		if lines[0].Data["chunk"] != "x" || lines[1].Data["chunk"] != "·" {
			t.Errorf("chunks = %v, %v; want x then ·", lines[0].Data["chunk"], lines[1].Data["chunk"])
		}
	})
	t.Run("held tail with no completion is written by Close before the final text", func(t *testing.T) {
		w := &testWriter{}
		f := New(w)
		f.Send(event.CommandOutputChunk{ID: 7, Chunk: "y\xc3"})
		f.Send(event.CommandOutputChunk{ID: 3, Chunk: "z\xc3"})
		f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "final"})
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		lines := parseLines(t, w.out.String())
		requireSeqRun(t, lines)
		if got := types(lines); !reflect.DeepEqual(got, []string{"tool_output", "tool_output", "tool_output", "tool_output", "text"}) {
			t.Fatalf("types = %v", got)
		}
		// y and z first (their complete parts), then the held tails by ascending ID.
		if lines[2].Data["id"] != float64(3) || lines[3].Data["id"] != float64(7) {
			t.Errorf("held tails not in ascending ID order: %v, %v", lines[2].Data, lines[3].Data)
		}
	})
	t.Run("held tail is flushed before session_ended, nothing follows it", func(t *testing.T) {
		w := &testWriter{}
		f := New(w)
		f.Send(event.CommandOutputChunk{ID: 1, Chunk: "x\xc3"})
		f.Send(event.SessionEnded{Status: "done", Turns: 1})
		// A straggler after session_ended: counted, not written, and not held.
		f.Send(event.CommandOutputChunk{ID: 1, Chunk: "late\xc3"})
		err := f.Close()
		lines := parseLines(t, w.out.String())
		requireSeqRun(t, lines)
		if got := types(lines); !reflect.DeepEqual(got, []string{"tool_output", "tool_output", "session_ended"}) {
			t.Fatalf("types = %v, want session_ended last", got)
		}
		if n := lostCount(err); n != 1 {
			t.Errorf("Close = %v, want ErrLinesLost counting the one straggler", err)
		}
	})
}

// ---- scrubbing and coverage --------------------------------------------------

// hostile holds an ESC sequence, a bare CR, a C1 character and a bidi override,
// and ends in a plain letter so no tail of it is held back.
const hostile = "a\x1b[31mb\rc\u0085d\u202ee"

// requireClean fails if s still holds one of the hostile characters.
func requireClean(t *testing.T, where, s string) {
	t.Helper()
	for _, bad := range []string{"\x1b", "\r", "\u0085", "\u202e"} {
		if strings.Contains(s, bad) {
			t.Errorf("%s still holds %q: %q", where, bad, s)
		}
	}
}

// walkStrings calls fn for every string in v, a decoded JSON value.
func walkStrings(v any, fn func(string)) {
	switch x := v.(type) {
	case string:
		fn(x)
	case []any:
		for _, e := range x {
			walkStrings(e, fn)
		}
	case map[string]any:
		for _, e := range x {
			walkStrings(e, fn)
		}
	}
}

// hostileValue returns a zero value of ev's type with every string field set to
// hostile and every []string field holding one hostile element. It fails the test
// on a field kind it does not know, so a new kind of field needs a decision.
func hostileValue(t *testing.T, ev any) any {
	t.Helper()
	rt := reflect.TypeOf(ev)
	v := reflect.New(rt).Elem()
	fillHostile(t, v)
	return v.Interface()
}

// fillHostile sets every field of the struct v as hostileValue describes. A
// pointer to a struct (SessionStarted.Worktree) is set to a new struct filled the
// same way, so the nested strings are tested too.
func fillHostile(t *testing.T, v reflect.Value) {
	t.Helper()
	rt := v.Type()
	for i := 0; i < rt.NumField(); i++ {
		f := v.Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString(hostile)
		case reflect.Slice:
			if rt.Field(i).Type.Elem().Kind() != reflect.String {
				t.Fatalf("%s.%s: slice of %s is not handled", rt.Name(), rt.Field(i).Name, rt.Field(i).Type.Elem())
			}
			f.Set(reflect.ValueOf([]string{hostile}))
		case reflect.Pointer:
			if rt.Field(i).Type.Elem().Kind() != reflect.Struct {
				t.Fatalf("%s.%s: pointer to %s is not handled", rt.Name(), rt.Field(i).Name, rt.Field(i).Type.Elem())
			}
			p := reflect.New(rt.Field(i).Type.Elem())
			fillHostile(t, p.Elem())
			f.Set(p)
		case reflect.Int, reflect.Int64, reflect.Bool, reflect.Float64:
		default:
			t.Fatalf("%s.%s has kind %s, which the scrub does not handle", rt.Name(), rt.Field(i).Name, f.Kind())
		}
	}
}

// TestEveryStringFieldIsScrubbed fills every string of every event with hostile
// text, sends it, decodes the line and fails if any string in data still holds
// one of the hostile characters. AssistantText and ApprovalDenied are never
// handed to Send as themselves, so each takes its own path; the walk fails if it
// meets either without taking it.
func TestEveryStringFieldIsScrubbed(t *testing.T) {
	took := map[string]int{}
	for _, e := range Types {
		e := e
		t.Run(e.Type, func(t *testing.T) {
			w := &testWriter{}
			f := New(w)
			var wantType string
			switch e.Event.(type) {
			case event.AssistantText:
				took["text"]++
				wantType = "text"
				// Hostile text split across deltas: an ESC sequence and a CRLF each
				// cut in two, then the plain hostile value.
				f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "x\x1b[3"})
				f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "1my\r"})
				f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "\nz" + hostile})
			case event.ApprovalDenied:
				took["denied"]++
				p, err := encodeEvent(hostileValue(t, e.Event))
				if err != nil {
					t.Fatal(err)
				}
				var data map[string]any
				if err := json.Unmarshal(p.data, &data); err != nil {
					t.Fatal(err)
				}
				walkStrings(data, func(s string) { requireClean(t, "approval_denied", s) })
				return
			default:
				wantType = e.Type
				ev := hostileValue(t, e.Event)
				f.Send(ev)
				if req, ok := ev.(event.ApprovalRequested); ok {
					f.Decide(req, event.ApprovalDecision{}) // decided, so Close has no lost request to count
				}
				// Scrubbing must work on a copy: the caller's event, including a
				// nested struct reached through a pointer (SessionStarted.Worktree),
				// still holds its original hostile text once the line is written.
				defer func() {
					if want := hostileValue(t, e.Event); !reflect.DeepEqual(ev, want) {
						t.Errorf("%s: the caller's event was changed by scrubbing:\n got  %+v\n want %+v", e.Type, ev, want)
					}
				}()
			}
			if err := f.Close(); err != nil {
				t.Fatalf("Close = %v", err)
			}
			var found bool
			for _, l := range parseLines(t, w.out.String()) {
				if l.Type != wantType {
					continue
				}
				found = true
				walkStrings(l.Data, func(s string) { requireClean(t, l.Type, s) })
				for _, omitted := range e.Omit {
					for k := range l.Data {
						if strings.EqualFold(k, omitted) {
							t.Errorf("%s carries omitted field %s", l.Type, k)
						}
					}
				}
			}
			if !found {
				t.Errorf("no %s line was written", wantType)
			}
		})
	}
	if took["text"] != 1 || took["denied"] != 1 {
		t.Errorf("the walk did not take both special paths: %v", took)
	}
}

// TestEncodeEventScrubsHostileApprovalDenied: the one function that builds every
// line scrubs a hostile ApprovalDenied, so Decide's line is covered by reading
// that nothing else reaches a lane.
func TestEncodeEventScrubsHostileApprovalDenied(t *testing.T) {
	p, err := encodeEvent(event.ApprovalDenied{ID: 1, Reason: hostile})
	if err != nil {
		t.Fatal(err)
	}
	requireClean(t, "approval_denied", string(p.data))
	if !strings.Contains(string(p.data), "·") {
		t.Errorf("hostile characters were not replaced: %s", p.data)
	}
	if _, err := encodeEvent(struct{}{}); err == nil {
		t.Error("encodeEvent accepted a type that is not in Types")
	}
}

// seamTypes are the exported struct types of internal/event that are not events
// of their own: ApprovalDecision belongs to the Frontend seam, not to the stream,
// and WorktreeInfo is the object nested in session_started's worktree key.
var seamTypes = map[string]bool{"ApprovalDecision": true, "WorktreeInfo": true}

// eventStructNames lists the exported struct types internal/event declares as
// events, by parsing its non-test files.
func eventStructNames(t *testing.T) []string {
	t.Helper()
	dir := "../event"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), dir+"/"+n, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, s := range gd.Specs {
				ts := s.(*ast.TypeSpec)
				if _, isStruct := ts.Type.(*ast.StructType); isStruct && ts.Name.IsExported() && !seamTypes[ts.Name.Name] {
					names = append(names, ts.Name.Name)
				}
			}
		}
	}
	return names
}

// tuiOnly stands for a message only the TUI knows: jsonfe cannot import tui.
type tuiOnly struct{ X string }

// TestEveryEventIsInTypes fails when an exported struct in internal/event is in
// none of Types, NotEmitted and Consumed, or is in two, or when a list names a type
// that does not exist; when a NotEmitted value is still written; and when Emits
// disagrees with the lists.
func TestEveryEventIsInTypes(t *testing.T) {
	declared := map[string]bool{}
	for _, n := range eventStructNames(t) {
		declared[n] = true
	}
	where := map[string][]string{}
	note := func(list string, ev any) {
		n := reflect.TypeOf(ev).Name()
		where[n] = append(where[n], list)
		if !declared[n] {
			t.Errorf("%s names %s, which internal/event does not declare", list, n)
		}
	}
	for _, e := range Types {
		note("Types", e.Event)
	}
	for _, e := range NotEmitted {
		note("NotEmitted", e)
	}
	for _, e := range Consumed {
		note("Consumed", e)
	}
	for n := range declared {
		switch lists := where[n]; len(lists) {
		case 0:
			t.Errorf("event.%s is in none of Types, NotEmitted and Consumed", n)
		case 1:
		default:
			t.Errorf("event.%s is in more than one list: %v", n, lists)
		}
	}

	seen := map[string]bool{}
	for _, e := range Types {
		if seen[e.Type] {
			t.Errorf("type name %q is used twice", e.Type)
		}
		seen[e.Type] = true
	}

	f := New(&testWriter{})
	for _, e := range Types {
		if !f.Emits(e.Event) {
			t.Errorf("Emits(%T) = false, want true", e.Event)
		}
	}
	for _, e := range Consumed {
		if !f.Emits(e) {
			t.Errorf("Emits(%T) = false, want true", e)
		}
	}
	for _, e := range append(append([]any{}, NotEmitted...), tuiOnly{}, nil, 5, "text") {
		if f.Emits(e) {
			t.Errorf("Emits(%T) = true, want false", e)
		}
	}

	// A NotEmitted value is dropped without a line, and does not flush text.
	w := &testWriter{}
	g := New(w)
	g.Send(event.AssistantTextDelta{BlockID: 1, Delta: "keep"})
	for _, e := range NotEmitted {
		g.Send(e)
	}
	g.Send(tuiOnly{X: "y"})
	if w.out.String() != "" {
		t.Errorf("a dropped value wrote output: %q", w.out.String())
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	if got := types(parseLines(t, w.out.String())); !reflect.DeepEqual(got, []string{"text"}) {
		t.Errorf("types = %v, want the one text line", got)
	}
}

// TestNoOSOrBufioImport: the package reads nothing, so a read from stdin cannot be
// added without failing here.
func TestNoOSOrBufioImport(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), n, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, imp := range f.Imports {
			switch p, _ := strconv.Unquote(imp.Path.Value); p {
			case "os", "bufio", "os/exec", "syscall":
				t.Errorf("%s imports %s: the JSON frontend reads nothing", n, p)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no source files checked")
	}
}

// ---- approvals ---------------------------------------------------------------

// TestDecideWithoutAnAnswerDenies: the zero answer, what a run without an
// approval file hands Decide for every request, is a denial with the old reason
// and the source "decider". A seen ID writes one approval_denied line after the
// request; an unseen ID is denied and writes nothing; a repeated ID writes one
// line only.
func TestDecideWithoutAnAnswerDenies(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.ApprovalRequested{ID: 5, Kind: "command"})
	d := f.Decide(event.ApprovalRequested{ID: 5}, event.ApprovalDecision{})
	if d.Verdict != event.ApprovalDeny || d.Source != event.ApprovalSourceDecider || d.Reason != denyReason {
		t.Errorf("decision = %+v", d)
	}
	if d := f.Decide(event.ApprovalRequested{ID: 5}, event.ApprovalDecision{}); d.Verdict != event.ApprovalDeny {
		t.Errorf("repeated ID: decision = %+v", d)
	}
	if d := f.Decide(event.ApprovalRequested{ID: 99}, event.ApprovalDecision{}); d.Verdict != event.ApprovalDeny {
		t.Errorf("unseen ID: decision = %+v", d)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	lines := parseLines(t, w.out.String())
	requireSeqRun(t, lines)
	if got := types(lines); !reflect.DeepEqual(got, []string{"approval_requested", "approval_denied"}) {
		t.Fatalf("types = %v, want a request then one denial", got)
	}
	if lines[1].Data["id"] != float64(5) || lines[1].Data["reason"] != denyReason || lines[1].Data["source"] != "decider" {
		t.Errorf("denial = %v", lines[1].Data)
	}
}

// TestDecideKeepsOnlyOnce: the frontend keeps ApprovalOnce and turns every other
// verdict into a denial, ApprovalSession and values this package does not know
// among them, so a frontend never loosens the App's answer.
func TestDecideKeepsOnlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name    string
		verdict event.ApprovalVerdict
		want    event.ApprovalVerdict
		line    string
	}{
		{"once", event.ApprovalOnce, event.ApprovalOnce, "approval_granted"},
		{"deny", event.ApprovalDeny, event.ApprovalDeny, "approval_denied"},
		{"session", event.ApprovalSession, event.ApprovalDeny, "approval_denied"},
		{"3", event.ApprovalVerdict(3), event.ApprovalDeny, "approval_denied"},
		{"0xff", event.ApprovalVerdict(0xff), event.ApprovalDeny, "approval_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &testWriter{}
			f := New(w)
			f.Send(event.ApprovalRequested{ID: 1})
			d := f.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{
				Verdict: tc.verdict, Source: event.ApprovalSourcePolicyFile, Reason: "because",
			})
			if d.Verdict != tc.want {
				t.Errorf("Verdict = %d, want %d", d.Verdict, tc.want)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			lines := parseLines(t, w.out.String())
			if got := types(lines); !reflect.DeepEqual(got, []string{"approval_requested", tc.line}) {
				t.Fatalf("types = %v, want a request then %s", got, tc.line)
			}
			if lines[1].Data["source"] != "policy-file" || lines[1].Data["reason"] != "because" {
				t.Errorf("answer line = %v", lines[1].Data)
			}
		})
	}
}

// TestDecideWritesGrantedAndDeniedLines: an approval writes approval_granted and
// a denial approval_denied, each with the ID, source and reason, after the
// approval_requested line, on the control lane (it is queued while the writer is
// held in Write, so no lane but the control lane can hold it).
func TestDecideWritesGrantedAndDeniedLines(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer event.ApprovalDecision
		typ    string
	}{
		{"granted", event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourcePolicyFile, Reason: "allowed by commands.allow"}, "approval_granted"},
		{"denied by the file", event.ApprovalDecision{Verdict: event.ApprovalDeny, Source: event.ApprovalSourcePolicyFile, Reason: "denied by the approval file: x"}, "approval_denied"},
		{"denied by the decider", event.ApprovalDecision{Verdict: event.ApprovalDeny, Source: event.ApprovalSourceDecider, Reason: "r"}, "approval_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, release := holdWriter(t)
			f := New(w)
			f.Send(event.ApprovalRequested{ID: 9, Kind: "command"})
			waitFor(t, "the writer to block in Write", func() bool {
				var in bool
				f.state(func() { in = f.inWrite })
				return in
			})
			f.Decide(event.ApprovalRequested{ID: 9}, tc.answer)
			var ctrl, data int
			f.state(func() { ctrl, data = len(f.ctrl), len(f.data) })
			if ctrl != 1 || data != 0 {
				t.Errorf("control lane holds %d and data lane %d lines, want 1 and 0", ctrl, data)
			}
			release()
			if err := closeWithin(t, f, 5*time.Second); err != nil {
				t.Fatalf("Close = %v", err)
			}
			lines := parseLines(t, w.out.String())
			requireSeqRun(t, lines)
			if got := types(lines); !reflect.DeepEqual(got, []string{"approval_requested", tc.typ}) {
				t.Fatalf("types = %v, want a request then %s", got, tc.typ)
			}
			if lines[1].Data["id"] != float64(9) || lines[1].Data["source"] != string(tc.answer.Source) || lines[1].Data["reason"] != tc.answer.Reason {
				t.Errorf("%s line = %v", tc.typ, lines[1].Data)
			}
		})
	}
}

// TestDecideOrphanWithAnAllowAnswerDenies: an allow answer for an ID Send never
// wrote is denied and writes nothing, as is a repeated ID and an ID decided after
// Close. The denial says the approval was not recorded and names the cause.
func TestDecideOrphanWithAnAllowAnswerDenies(t *testing.T) {
	allow := event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourcePolicyFile, Reason: "allowed by commands.allow"}
	check := func(t *testing.T, d event.ApprovalDecision, cause string) {
		t.Helper()
		if d.Verdict != event.ApprovalDeny || d.Source != event.ApprovalSourceDecider || d.Reason != notRecordedPrefix+cause {
			t.Errorf("decision = %+v, want a denial from the decider: %s%s", d, notRecordedPrefix, cause)
		}
	}
	w := &testWriter{}
	f := New(w)
	f.Send(event.ApprovalRequested{ID: 1})
	check(t, f.Decide(event.ApprovalRequested{ID: 99}, allow), "orphan")
	if d := f.Decide(event.ApprovalRequested{ID: 1}, allow); d.Verdict != event.ApprovalOnce {
		t.Fatalf("a seen ID: decision = %+v, want the approval", d)
	}
	check(t, f.Decide(event.ApprovalRequested{ID: 1}, allow), "orphan") // repeated
	f.Send(event.ApprovalRequested{ID: 2})
	if err := f.Close(); !errors.Is(err, ErrLinesLost) { // request 2 was never decided
		t.Fatalf("Close = %v, want ErrLinesLost for the undecided request", err)
	}
	check(t, f.Decide(event.ApprovalRequested{ID: 2}, allow), "closed")
	lines := parseLines(t, w.out.String())
	if got := types(lines); !reflect.DeepEqual(got, []string{"approval_requested", "approval_granted", "approval_requested"}) {
		t.Errorf("types = %v, want the one granted line and nothing for the refused ones", got)
	}
}

// TestDecideGrantedNotQueuedDenies: an allow answer is returned as a denial,
// with the reason "approval not recorded: <cause>" and the source "decider", in
// each case where the line cannot be queued: orphan, closed, a latched writer,
// session_ended queued, an encode failure and a full control lane. No
// approval_granted line is written in any of them, and the last three latch the
// frontend and count the line as lost.
func TestDecideGrantedNotQueuedDenies(t *testing.T) {
	allow := event.ApprovalDecision{Verdict: event.ApprovalOnce, Source: event.ApprovalSourcePolicyFile, Reason: "allowed by commands.allow"}
	for _, tc := range []struct {
		name  string
		cause string
		latch bool // the frontend is latched afterwards
		lost  bool // Close counts at least one line as lost
		setup func(t *testing.T) (*Frontend, *testWriter)
	}{
		{"orphan", "orphan", false, false, func(t *testing.T) (*Frontend, *testWriter) {
			w := &testWriter{}
			return New(w), w
		}},
		{"closed", "closed", false, false, func(t *testing.T) (*Frontend, *testWriter) {
			w := &testWriter{}
			f := New(w)
			f.Send(event.ApprovalRequested{ID: 1})
			_ = f.Close()
			return f, w
		}},
		{"latched writer", "writer stopped", true, true, func(t *testing.T) (*Frontend, *testWriter) {
			w := &testWriter{failAt: 1}
			f := New(w)
			f.Send(event.ApprovalRequested{ID: 1})
			select {
			case <-f.Failed():
			case <-time.After(2 * time.Second):
				t.Fatal("the failed Write did not latch")
			}
			return f, w
		}},
		{"session_ended queued", "writer stopped", false, true, func(t *testing.T) (*Frontend, *testWriter) {
			w := &testWriter{}
			f := New(w)
			f.Send(event.ApprovalRequested{ID: 1})
			f.Send(event.SessionEnded{Status: "done", Turns: 1})
			return f, w
		}},
		{"encode failure", "encode failed", true, true, func(t *testing.T) (*Frontend, *testWriter) {
			w := &testWriter{}
			f := New(w)
			f.Send(event.ApprovalRequested{ID: 1})
			// The line type is taken out of the table, so encodeEvent refuses it as
			// it would refuse a value json cannot encode.
			rt := reflect.TypeOf(event.ApprovalGranted{})
			saved := byType[rt]
			delete(byType, rt)
			t.Cleanup(func() { byType[rt] = saved })
			return f, w
		}},
		{"full control lane", "lane full", true, true, func(t *testing.T) (*Frontend, *testWriter) {
			w, _ := holdWriter(t)
			f := New(w)
			f.Send(event.ApprovalRequested{ID: 1})
			waitFor(t, "the writer to block in Write", func() bool {
				var in bool
				f.state(func() { in = f.inWrite })
				return in
			})
			f.state(func() { f.ctrl = make([]line, ctrlCap) })
			return f, w
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, w := tc.setup(t)
			d := f.Decide(event.ApprovalRequested{ID: 1}, allow)
			if d.Verdict != event.ApprovalDeny || d.Source != event.ApprovalSourceDecider || d.Reason != notRecordedPrefix+tc.cause {
				t.Errorf("decision = %+v, want a denial from the decider: %s%s", d, notRecordedPrefix, tc.cause)
			}
			var latched bool
			f.state(func() { latched = f.latched != nil })
			if tc.latch && !latched {
				t.Error("the frontend was not latched")
			}
			err := closeWithin(t, f, 2*time.Second)
			if tc.lost && lostCount(err) < 1 {
				t.Errorf("Close = %v, want it to count the lost line", err)
			}
			if strings.Contains(w.out.String(), "approval_granted") {
				t.Errorf("an approval_granted line was written: %q", w.out.String())
			}
		})
	}
}

// TestDecideUnknownSourceBecomesDecider: a source other than "policy-file" is
// written as "decider", in the line and in the decision, so no caller can invent
// an origin; "policy-file" is kept.
func TestDecideUnknownSourceBecomesDecider(t *testing.T) {
	for _, tc := range []struct {
		source event.ApprovalSource
		want   string
	}{
		{"", "decider"},
		{"decider", "decider"},
		{"something-else", "decider"},
		{"POLICY-FILE", "decider"},
		{"policy-file", "policy-file"},
	} {
		for _, v := range []event.ApprovalVerdict{event.ApprovalOnce, event.ApprovalDeny} {
			w := &testWriter{}
			f := New(w)
			f.Send(event.ApprovalRequested{ID: 1})
			d := f.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{Verdict: v, Source: tc.source, Reason: "r"})
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			lines := parseLines(t, w.out.String())
			if string(d.Source) != tc.want || lines[1].Data["source"] != tc.want {
				t.Errorf("source %q, verdict %d: decision %q, line %v, want %q", tc.source, v, d.Source, lines[1].Data["source"], tc.want)
			}
		}
	}
}

// TestDecideCleansTheReason: a reason with control characters is cleaned in the
// line, for an approval and for a denial, like every string of a line.
func TestDecideCleansTheReason(t *testing.T) {
	for _, v := range []event.ApprovalVerdict{event.ApprovalOnce, event.ApprovalDeny} {
		w := &testWriter{}
		f := New(w)
		f.Send(event.ApprovalRequested{ID: 1})
		f.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{Verdict: v, Source: event.ApprovalSourcePolicyFile, Reason: hostile})
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		lines := parseLines(t, w.out.String())
		if len(lines) != 2 {
			t.Fatalf("%d lines, want 2", len(lines))
		}
		requireClean(t, lines[1].Type, lines[1].Data["reason"].(string))
		requireClean(t, lines[1].Type, lines[1].raw)
	}
}

// TestDecideFileDenialWithNoReasonIsNotTheHeadlessDefault: a denial from the
// policy file that carries no reason of its own must not say that no approval
// policy exists.
func TestDecideFileDenialWithNoReasonIsNotTheHeadlessDefault(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.ApprovalRequested{ID: 1})
	d := f.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{Source: event.ApprovalSourcePolicyFile})
	if d.Reason == denyReason || d.Reason == "" || d.Source != event.ApprovalSourcePolicyFile {
		t.Errorf("decision = %+v", d)
	}
	_ = f.Close()
}

// TestDecideFlushesTextBeforeTheDenial: text buffered when Decide runs is written
// first, on the control lane, with the denial right after.
func TestDecideFlushesTextBeforeTheDenial(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.ApprovalRequested{ID: 1})
	f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "pending text"})
	f.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{})
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	lines := parseLines(t, w.out.String())
	requireSeqRun(t, lines)
	if got := types(lines); !reflect.DeepEqual(got, []string{"approval_requested", "text", "approval_denied"}) {
		t.Fatalf("types = %v", got)
	}
}

// ---- the queue: stall, waiting, closing --------------------------------------

// holdWriter returns a writer whose every Write blocks until release is called;
// test cleanup calls it too, so a failed test leaves no goroutine held.
func holdWriter(t *testing.T) (*testWriter, func()) {
	t.Helper()
	release := make(chan struct{})
	var once sync.Once
	rel := func() { once.Do(func() { close(release) }) }
	t.Cleanup(rel)
	w := &testWriter{gate: func(int) { <-release }}
	return w, rel
}

// TestStalledWriterEndsTheRun (queue test 1): a writer that blocks for ever makes
// Failed close within the write timeout, Close returns ErrWriterStalled within the
// close timeout, a later Send returns at once, and Decide answers while the writer
// is blocked.
func TestStalledWriterEndsTheRun(t *testing.T) {
	w, _ := holdWriter(t)
	f := New(w, WithWriteTimeout(50*time.Millisecond), WithCloseTimeout(50*time.Millisecond))
	f.Send(event.ApprovalRequested{ID: 7}) // taken by the writer, which blocks in Write
	waitFor(t, "the writer to block in Write", func() bool {
		var in bool
		f.state(func() { in = f.inWrite })
		return in
	})
	go func() {
		for i := 0; i < dataCap+2; i++ { // one more than the lane holds
			f.Send(notice(i))
		}
	}()
	select {
	case <-f.Failed():
	case <-time.After(2 * time.Second):
		t.Fatal("Failed did not close within the write timeout")
	}
	start := time.Now()
	f.Send(notice(0))
	if time.Since(start) > 100*time.Millisecond {
		t.Error("Send after the latch did not return at once")
	}
	if d := f.Decide(event.ApprovalRequested{ID: 7}, event.ApprovalDecision{}); d.Verdict != event.ApprovalDeny {
		t.Errorf("Decide = %+v, want a denial", d)
	}
	err := closeWithin(t, f, 2*time.Second)
	if !errors.Is(err, ErrWriterStalled) {
		t.Errorf("Close = %v, want ErrWriterStalled", err)
	}
}

// TestWriteErrorIsReturnedByClose (queue test 2): a writer that fails on its second
// line makes Close return that error, with the first line intact, and every event
// sent is either written or counted.
func TestWriteErrorIsReturnedByClose(t *testing.T) {
	w := &testWriter{failAt: 2}
	f := New(w)
	const sent = 5
	for i := 0; i < sent; i++ {
		f.Send(notice(i))
	}
	err := closeWithin(t, f, 2*time.Second)
	if !errors.Is(err, errBoom) {
		t.Fatalf("Close = %v, want the write error", err)
	}
	select {
	case <-f.Failed():
	default:
		t.Error("Failed is not closed after a write error")
	}
	lines := parseLines(t, w.out.String())
	if len(lines) != 1 || lines[0].Seq != 1 {
		t.Fatalf("output = %q, want exactly seq 1", w.out.String())
	}
	// W-1 of review 2d: every event is written or counted, never lost outside the
	// count, however the Sends interleaved with the latch.
	if n := lostCount(err); n+len(lines) != sent {
		t.Errorf("written %d + lost %d != sent %d (Close = %v)", len(lines), n, sent, err)
	}
}

// TestDecideDoesNotWaitForASendWaitingForRoom (queue test 3): with the data lane
// full and a Send waiting, Decide answers within 100ms, nothing is latched, and
// when the writer is released the waiting Send finishes and every seq is in order.
func TestDecideDoesNotWaitForASendWaitingForRoom(t *testing.T) {
	w, release := holdWriter(t)
	f := New(w, WithWriteTimeout(30*time.Second))
	f.Send(event.ApprovalRequested{ID: 1})
	waitFor(t, "the writer to block in Write", func() bool {
		var in bool
		f.state(func() { in = f.inWrite })
		return in
	})
	for i := 0; i < dataCap; i++ {
		f.Send(notice(i))
	}
	sent := make(chan struct{})
	go func() { f.Send(notice(999)); close(sent) }()
	waitFor(t, "a Send to wait for room", func() bool {
		var n int
		f.state(func() { n = f.waiting })
		return n == 1
	})

	decided := make(chan event.ApprovalDecision, 1)
	go func() { decided <- f.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{}) }()
	select {
	case d := <-decided:
		if d.Verdict != event.ApprovalDeny {
			t.Errorf("Decide = %+v", d)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Decide waited for the Send that is waiting for room")
	}
	select {
	case <-f.Failed():
		t.Fatal("a latch was set while the consumer was merely held")
	default:
	}

	release()
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting Send never finished")
	}
	if err := closeWithin(t, f, 5*time.Second); err != nil {
		t.Fatalf("Close = %v", err)
	}
	lines := parseLines(t, w.out.String())
	requireSeqRun(t, lines)
	var denied int
	for _, l := range lines {
		if l.Type == "approval_denied" {
			denied++
		}
	}
	if denied != 1 {
		t.Errorf("%d approval_denied lines, want 1", denied)
	}
}

// TestLiveConsumerBehindControlLinesDoesNotLatch (queue test 4, W-C): control-lane
// lines with a lower seq than the data head are written first, so a Send waiting
// for room sees none for a long while, though the writer completes a line every
// 20ms. A per-Send timer of 100ms would latch; the progress-based one does not.
func TestLiveConsumerBehindControlLinesDoesNotLatch(t *testing.T) {
	tokens := make(chan struct{})
	w := &testWriter{gate: func(int) { <-tokens }}
	f := New(w, WithWriteTimeout(100*time.Millisecond))
	var closeTokens sync.Once
	t.Cleanup(func() { closeTokens.Do(func() { close(tokens) }) })

	for id := int64(1); id <= 40; id++ {
		f.Send(event.ApprovalRequested{ID: id}) // data lane, seq 1-40
	}
	for id := int64(1); id <= 40; id++ {
		f.Decide(event.ApprovalRequested{ID: id}, event.ApprovalDecision{}) // control lane, seq 41-80
	}
	for i := 0; i < 40; i++ {
		tokens <- struct{}{} // the writer writes seq 1-40
	}
	waitFor(t, "seq 1-40 to be written and the data lane to empty", func() bool {
		var ok bool
		f.state(func() { ok = f.written == 40 && len(f.data) == 0 })
		return ok
	})
	for i := 0; i < dataCap; i++ {
		f.Send(notice(i)) // seq 81-336: the data lane is full
	}

	// Start the feed first, so every progress window already has tokens in it.
	stop := make(chan struct{})
	feedDone := make(chan struct{})
	go func() {
		defer close(feedDone)
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				select {
				case tokens <- struct{}{}:
				case <-stop:
					return
				}
			}
		}
	}()
	sent := make(chan struct{})
	go func() { f.Send(notice(1000)); close(sent) }()
	waitFor(t, "a Send to wait for room", func() bool {
		var n int
		f.state(func() { n = f.waiting })
		return n == 1
	})
	var writtenWhenWaiting int64
	f.state(func() { writtenWhenWaiting = f.written })
	if writtenWhenWaiting >= 80 {
		t.Fatalf("inconclusive: %d lines were written before the Send was seen waiting", writtenWhenWaiting)
	}
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting Send never finished")
	}
	select {
	case <-f.Failed():
		t.Fatal("a live consumer was latched as stalled")
	default:
	}
	close(stop)
	<-feedDone
	closeTokens.Do(func() { close(tokens) }) // every Write now returns at once
	if err := closeWithin(t, f, 5*time.Second); err != nil {
		t.Fatalf("Close = %v", err)
	}
	requireSeqRun(t, parseLines(t, w.out.String()))
}

// TestCloseWakesAWaitingSend (queue test 5): Close with a Send waiting for room
// makes that Send return within 100ms, well before the 10s write timeout, and
// counts it in ErrLinesLost.
func TestCloseWakesAWaitingSend(t *testing.T) {
	w, _ := holdWriter(t)
	f := New(w, WithWriteTimeout(10*time.Second), WithCloseTimeout(50*time.Millisecond))
	f.Send(notice(0))
	waitFor(t, "the writer to block in Write", func() bool {
		var in bool
		f.state(func() { in = f.inWrite })
		return in
	})
	for i := 0; i < dataCap; i++ {
		f.Send(notice(i))
	}
	sent := make(chan struct{})
	go func() { f.Send(notice(9999)); close(sent) }()
	waitFor(t, "a Send to wait for room", func() bool {
		var n int
		f.state(func() { n = f.waiting })
		return n == 1
	})

	err := closeWithin(t, f, 2*time.Second)
	select {
	case <-sent:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("the waiting Send did not return after Close")
	}
	if !errors.Is(err, ErrLinesLost) {
		t.Fatalf("Close = %v, want ErrLinesLost", err)
	}
	// 1 in Write + 256 on the lane were issued and not written, and 1 woken Send.
	if n := lostCount(err); n != dataCap+2 {
		t.Errorf("lost count = %d, want %d", n, dataCap+2)
	}
}

// TestSendAndDecideAfterClose (queue test 6): after Close both return at once and
// write nothing; 200 goroutines calling them while Close runs end with no panic
// and no race.
func TestSendAndDecideAfterClose(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.ApprovalRequested{ID: 1})
	f.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{}) // decided before Close, so Close reports no loss
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	before := w.out.String()
	f.Send(notice(1))
	if d := f.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{}); d.Verdict != event.ApprovalDeny {
		t.Errorf("Decide after Close = %+v", d)
	}
	time.Sleep(20 * time.Millisecond)
	if after := w.out.String(); after != before {
		t.Errorf("output changed after Close: %q -> %q", before, after)
	}

	g := New(&testWriter{})
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				g.Send(notice(i))
			} else {
				g.Decide(event.ApprovalRequested{ID: int64(i)}, event.ApprovalDecision{})
			}
		}(i)
	}
	_ = g.Close()
	wg.Wait()
}

// TestCloseWaitsForASlowButLiveConsumer (queue test 7): a consumer that is slow
// but keeps completing lines gets every line, though the close timeout is shorter
// than the whole write.
func TestCloseWaitsForASlowButLiveConsumer(t *testing.T) {
	w := &testWriter{gate: func(int) { time.Sleep(10 * time.Millisecond) }}
	f := New(w, WithCloseTimeout(40*time.Millisecond), WithCloseLimit(10*time.Second))
	const n = 100
	for i := 0; i < n; i++ {
		f.Send(notice(i))
	}
	if err := closeWithin(t, f, 10*time.Second); err != nil {
		t.Fatalf("Close = %v, want nil", err)
	}
	lines := parseLines(t, w.out.String())
	requireSeqRun(t, lines)
	if len(lines) != n {
		t.Errorf("%d lines written, want %d", len(lines), n)
	}
}

// TestCloseLimitReportsWhatItLeaves (queue test 8): the same consumer with a close
// limit shorter than the write: Close returns near the limit with ErrLinesLost
// counting exactly what was not written, and the written lines are a prefix.
func TestCloseLimitReportsWhatItLeaves(t *testing.T) {
	w := &testWriter{gate: func(int) { time.Sleep(10 * time.Millisecond) }}
	f := New(w, WithCloseTimeout(40*time.Millisecond), WithCloseLimit(300*time.Millisecond))
	const n = 200
	for i := 0; i < n; i++ {
		f.Send(notice(i))
	}
	start := time.Now()
	err := closeWithin(t, f, 2*time.Second)
	if took := time.Since(start); took > 700*time.Millisecond {
		t.Errorf("Close took %v with a 300ms limit", took)
	}
	if !errors.Is(err, ErrLinesLost) {
		t.Fatalf("Close = %v, want ErrLinesLost", err)
	}
	time.Sleep(60 * time.Millisecond) // the line inside Write may still complete
	lines := parseLines(t, w.out.String())
	requireSeqRun(t, lines)
	if got, lost := len(lines), lostCount(err); got != n-lost && got != n-lost+1 {
		t.Errorf("written %d, lost %d, sent %d", got, lost, n)
	}
	// After Close the writer takes no further line: the count settles.
	settled := len(lines)
	time.Sleep(80 * time.Millisecond)
	if got := len(parseLines(t, w.out.String())); got != settled {
		t.Errorf("lines kept arriving after Close: %d then %d", settled, got)
	}
}

// TestStoppedConsumerDuringClose (queue test 9): a writer that blocks for ever
// after its first line makes Close return near the close timeout with both
// ErrWriterStalled and ErrLinesLost.
func TestStoppedConsumerDuringClose(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	w := &testWriter{gate: func(n int) {
		if n > 1 {
			<-release
		}
	}}
	f := New(w, WithCloseTimeout(50*time.Millisecond), WithCloseLimit(10*time.Second))
	for i := 0; i < 5; i++ {
		f.Send(notice(i))
	}
	start := time.Now()
	err := closeWithin(t, f, 2*time.Second)
	if took := time.Since(start); took > 400*time.Millisecond {
		t.Errorf("Close took %v against a stopped consumer", took)
	}
	if !errors.Is(err, ErrWriterStalled) || !errors.Is(err, ErrLinesLost) {
		t.Errorf("Close = %v, want ErrWriterStalled and ErrLinesLost", err)
	}
}

// TestCloseWaitsForTheLineInsideWrite (queue test 10, W1 of review 2c): the lanes
// are empty while the third line is inside Write; Close must not read that as done.
func TestCloseWaitsForTheLineInsideWrite(t *testing.T) {
	setup := func(t *testing.T) (*Frontend, *testWriter, chan struct{}) {
		gate := make(chan struct{})
		w := &testWriter{gate: func(n int) {
			if n == 3 {
				<-gate
			}
		}}
		f := New(w, WithCloseTimeout(50*time.Millisecond), WithCloseLimit(10*time.Second))
		for i := 0; i < 3; i++ {
			f.Send(notice(i))
		}
		waitFor(t, "the third Write to begin with empty lanes", func() bool {
			var ok bool
			f.state(func() { ok = f.inWrite && f.written == 2 && len(f.data) == 0 && len(f.ctrl) == 0 })
			return ok
		})
		return f, w, gate
	}

	t.Run("gate never released", func(t *testing.T) {
		f, w, gate := setup(t)
		t.Cleanup(func() { close(gate) })
		start := time.Now()
		err := closeWithin(t, f, 2*time.Second)
		if took := time.Since(start); took > 400*time.Millisecond {
			t.Errorf("Close took %v", took)
		}
		if !errors.Is(err, ErrWriterStalled) || lostCount(err) != 1 {
			t.Errorf("Close = %v, want ErrWriterStalled and ErrLinesLost counting 1", err)
		}
		lines := parseLines(t, w.out.String())
		if len(lines) != 2 || lines[1].Seq != 2 {
			t.Errorf("output holds %d lines, want seq 1 and 2", len(lines))
		}
	})
	t.Run("gate released during Close", func(t *testing.T) {
		f, w, gate := setup(t)
		time.AfterFunc(20*time.Millisecond, func() { close(gate) })
		if err := closeWithin(t, f, 2*time.Second); err != nil {
			t.Fatalf("Close = %v, want nil", err)
		}
		lines := parseLines(t, w.out.String())
		requireSeqRun(t, lines)
		if len(lines) != 3 {
			t.Errorf("output holds %d lines, want 3", len(lines))
		}
	})
}

// ---- the loss count and the end of the stream -------------------------------

// TestNothingFollowsSessionEnded: session_ended is the last line. Events that
// arrive after it, text deltas, Decide's denial and tool output included, are not
// written, and Close counts each in ErrLinesLost (W-2 of review 2d).
func TestNothingFollowsSessionEnded(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	f.Send(event.ApprovalRequested{ID: 1})
	f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "closing reply"})
	f.Send(event.SessionEnded{Status: "done", Turns: 1})
	f.Send(event.AssistantTextDelta{BlockID: 2, Delta: "too late"})
	f.Send(event.Notice{Text: "too late"})
	f.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{})
	err := f.Close()
	lines := parseLines(t, w.out.String())
	requireSeqRun(t, lines)
	if got := types(lines); !reflect.DeepEqual(got, []string{"approval_requested", "text", "session_ended"}) {
		t.Fatalf("types = %v, want session_ended last", got)
	}
	if n := lostCount(err); n != 3 {
		t.Errorf("Close = %v, want ErrLinesLost counting the 3 late events", err)
	}
}

// TestLossCountCoversEverythingSent (W-1 of review 2d): after a latch, every event
// is either written or counted by Close, whatever the interleaving: a Send after
// the latch, the held tails and text flush Close finds latched, and a Decide.
func TestLossCountCoversEverythingSent(t *testing.T) {
	w := &testWriter{failAt: 1}
	f := New(w)
	sent := 0
	send := func(m any) { f.Send(m); sent++ }
	send(notice(0))
	waitFor(t, "the failed Write to latch", func() bool {
		select {
		case <-f.Failed():
			return true
		default:
			return false
		}
	})
	send(notice(1))
	send(event.CommandOutputChunk{ID: 1, Chunk: "x\xc3"}) // refused: counted once
	send(event.AssistantTextDelta{BlockID: 1, Delta: "t"})
	err := closeWithin(t, f, 2*time.Second)
	if !errors.Is(err, errBoom) {
		t.Fatalf("Close = %v, want the write error", err)
	}
	if n := lostCount(err); n != sent {
		t.Errorf("lost %d, sent %d (Close = %v)", n, sent, err)
	}
	if got := w.out.String(); got != "" {
		t.Errorf("a latched frontend wrote %q", got)
	}
}

// TestHeldBytesAndTextAreCountedWhenLatchedBeforeClose: bytes held for a tool and
// text buffered when the latch happens, and so never flushed, are counted.
func TestHeldBytesAndTextAreCountedWhenLatchedBeforeClose(t *testing.T) {
	// The third Write fails, but only after the test has queued everything below,
	// so the tails and the text are held when the latch happens.
	proceed := make(chan struct{})
	w := &testWriter{failAt: 3, gate: func(n int) {
		if n == 3 {
			<-proceed
		}
	}}
	f := New(w)
	f.Send(event.CommandOutputChunk{ID: 1, Chunk: "a\xc3"})    // line 1 ("a"); a tail is held
	f.Send(event.AssistantTextDelta{BlockID: 1, Delta: "buf"}) // buffered
	f.Send(notice(0))                                          // line 2 (text) and line 3 (notice)
	f.Send(event.CommandOutputChunk{ID: 2, Chunk: "b\xc3"})    // line 4 ("b"); a second tail is held
	f.Send(event.AssistantTextDelta{BlockID: 2, Delta: "more"})
	close(proceed)
	waitFor(t, "the latch", func() bool {
		select {
		case <-f.Failed():
			return true
		default:
			return false
		}
	})
	err := closeWithin(t, f, 2*time.Second)
	if !errors.Is(err, errBoom) || !errors.Is(err, ErrLinesLost) {
		t.Fatalf("Close = %v", err)
	}
	// Issued 4, written 2: two lines. Two held tails and one buffered block: three
	// more, counted, not dropped silently.
	if n := lostCount(err); n != 5 {
		t.Errorf("lost count = %d, want 5 (Close = %v)", n, err)
	}
	var held, buffered int
	f.state(func() { held, buffered = len(f.held), b2i(f.bufHas) })
	if held != 0 || buffered != 0 {
		t.Errorf("state after Close: %d held, %d buffered", held, buffered)
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// TestConcurrentSendDecideAndClose runs Send and Decide at once under the race
// detector, then Close once both have finished: the stream stays a gapless seq
// run. (Queue test 6 covers calls made while Close runs.)
func TestConcurrentSendDecideAndClose(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 300; i++ {
			f.Send(event.ApprovalRequested{ID: int64(i)})
			f.Send(event.AssistantTextDelta{BlockID: int64(i), Delta: "x"})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 300; i++ {
			f.Decide(event.ApprovalRequested{ID: int64(i)}, event.ApprovalDecision{})
		}
	}()
	wg.Wait()
	// A Decide that ran before its Send wrote the request was an orphan, so the
	// request is still undecided. Answer every ID again so Close has nothing to count.
	for i := 0; i < 300; i++ {
		f.Decide(event.ApprovalRequested{ID: int64(i)}, event.ApprovalDecision{})
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	requireSeqRun(t, parseLines(t, w.out.String()))
}

// TestDecideAfterCloseCountsUndecidedRequest (W1): a request is written, Close
// runs, and Decide comes after. The answer is still a denial and nothing more is
// written, but Close reports the request as lost, so the consumer's request with
// no denial after it is not silent.
func TestDecideAfterCloseCountsUndecidedRequest(t *testing.T) {
	w := &testWriter{}
	f := New(w)
	req := event.ApprovalRequested{ID: 7}
	f.Send(req)
	err := closeWithin(t, f, 2*time.Second)
	if !errors.Is(err, ErrLinesLost) {
		t.Fatalf("Close = %v, want ErrLinesLost", err)
	}
	if n := lostCount(err); n != 1 {
		t.Errorf("lost count = %d, want 1", n)
	}
	before := w.out.String()
	if d := f.Decide(req, event.ApprovalDecision{}); d.Verdict != event.ApprovalDeny {
		t.Errorf("Decide after Close = %+v, want a denial", d)
	}
	if after := w.out.String(); after != before {
		t.Errorf("Decide after Close wrote: %q -> %q", before, after)
	}
}
