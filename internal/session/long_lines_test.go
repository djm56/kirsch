package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
)

// longLineSize is well past bufio.Scanner's 64 KiB default limit, the size a
// read_file of a large file puts in one tool.completed line.
const longLineSize = 200 * 1024

// logLine returns v marshalled as one session-log line, newline included.
func logLine(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

// longToolCompleted returns a tool.completed line for id whose content is
// longLineSize bytes.
func longToolCompleted(t *testing.T, id string) string {
	t.Helper()
	return logLine(t, map[string]any{
		"v": 1, "type": "tool.completed", "id": id, "tool": "read_file", "ok": true,
		"content": strings.Repeat("x", longLineSize),
	})
}

// writeLog writes the lines to a new session file in a temp dir and returns its path.
func writeLog(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestResumeReadsLineOver64KiB: entry point Resume. A session whose
// tool.completed line is 200 KiB, with turns before and after it, resumes with
// the whole conversation. Before the fix Resume failed with bufio.ErrTooLong.
func TestResumeReadsLineOver64KiB(t *testing.T) {
	p := writeLog(t,
		logLine(t, map[string]any{"v": 1, "type": "user.message", "content": "read the big file"}),
		logLine(t, map[string]any{
			"v": 1, "type": "assistant.message", "content": "reading",
			"tool_calls": []map[string]any{{"id": "c1", "tool": "read_file", "input": map[string]any{}}},
		}),
		longToolCompleted(t, "c1"),
		logLine(t, map[string]any{"v": 1, "type": "assistant.message", "content": "done"}),
		logLine(t, map[string]any{"v": 1, "type": "user.message", "content": "thanks"}),
	)
	conv, trans, err := Resume(p)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	// user, assistant (tool call), user (tool result), assistant, user.
	if len(conv.Messages) != 5 || len(trans.Messages) != 5 {
		t.Fatalf("conversation has %d messages and transcript %d, want 5 each", len(conv.Messages), len(trans.Messages))
	}
	res := conv.Messages[2].Content[0].Result
	if res == nil || len(res.Content) != longLineSize {
		t.Fatalf("tool result not kept whole: %+v", res)
	}
	last := conv.Messages[4]
	if last.Role != agent.RoleUser || last.Content[0].Text != "thanks" {
		t.Errorf("last message = %+v, want the user's thanks after the long line", last)
	}
}

// TestResumeLongLineKeepsTornLineRule: entry point Resume. A torn final line
// after a long line still ends the log without an error.
func TestResumeLongLineKeepsTornLineRule(t *testing.T) {
	p := writeLog(t,
		logLine(t, map[string]any{"v": 1, "type": "user.message", "content": "hi"}),
		logLine(t, map[string]any{
			"v": 1, "type": "assistant.message", "content": "reading",
			"tool_calls": []map[string]any{{"id": "c1", "tool": "read_file", "input": map[string]any{}}},
		}),
		longToolCompleted(t, "c1"),
		`{"v":1,"type":"user.message","content":"torn`,
	)
	conv, _, err := Resume(p)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if len(conv.Messages) != 3 {
		t.Errorf("conversation has %d messages, want 3 (the torn line ends the log)", len(conv.Messages))
	}
}

// TestLoadGrantsReadsLineOver64KiB: entry point LoadGrants. A grant before and a
// grant after a 200 KiB line are both returned.
func TestLoadGrantsReadsLineOver64KiB(t *testing.T) {
	grant := func(pattern string) string {
		return logLine(t, map[string]any{"v": 1, "type": "approval.scope_granted", "action": "run_command", "pattern": pattern})
	}
	p := writeLog(t, grant("go test"), longToolCompleted(t, "c1"), grant("git status"))
	got, err := LoadGrants(p)
	if err != nil {
		t.Fatalf("LoadGrants: %v", err)
	}
	if len(got) != 2 || got[0].Pattern != "go test" || got[1].Pattern != "git status" {
		t.Errorf("grants = %+v, want go test then git status", got)
	}
}

// TestLoadModelChoiceReadsLineOver64KiB: entry point LoadModelChoice. The model
// choice recorded after a 200 KiB line is the one returned.
func TestLoadModelChoiceReadsLineOver64KiB(t *testing.T) {
	choice := func(ep string) string {
		return logLine(t, map[string]any{"v": 1, "type": "model_changed", "endpoint": ep, "model": "m"})
	}
	p := writeLog(t, choice("first"), longToolCompleted(t, "c1"), choice("second"))
	got, ok, err := LoadModelChoice(p)
	if err != nil || !ok || got.Endpoint != "second" {
		t.Errorf("LoadModelChoice = %+v, %v, %v; want the second endpoint", got, ok, err)
	}
}

// TestLoadAgentChoiceReadsLineOver64KiB: entry point LoadAgentChoice. The agent
// choice recorded after a 200 KiB line is the one returned.
func TestLoadAgentChoiceReadsLineOver64KiB(t *testing.T) {
	choice := func(name string) string {
		return logLine(t, map[string]any{"v": 1, "type": "agent_changed", "name": name, "source": "built-in"})
	}
	p := writeLog(t, choice("first"), longToolCompleted(t, "c1"), choice("second"))
	got, ok, err := LoadAgentChoice(p)
	if err != nil || !ok || got.Name != "second" {
		t.Errorf("LoadAgentChoice = %+v, %v, %v; want the second agent", got, ok, err)
	}
}

// TestLoadUsageTotalsReadsLineOver64KiB: entry point LoadUsageTotals. Usage
// events before and after a 200 KiB line are both summed.
func TestLoadUsageTotalsReadsLineOver64KiB(t *testing.T) {
	usage := func() string {
		return logLine(t, map[string]any{"v": 1, "type": "usage", "input_tokens": 10, "output_tokens": 5})
	}
	p := writeLog(t, usage(), longToolCompleted(t, "c1"), usage())
	got, err := LoadUsageTotals(p)
	if err != nil {
		t.Fatalf("LoadUsageTotals: %v", err)
	}
	if got.InputTokens != 20 || got.OutputTokens != 10 || got.TurnCalls != 2 {
		t.Errorf("totals = %+v, want both usage events summed", got)
	}
}

// TestHoldsReadersWithLineOver64KiB: entry points HoldsNoTurns and
// HoldsOnlyChoices. A long turn line makes the file hold turns, with no error
// (it used to be a scan error); a long choice line is still a choice line.
func TestHoldsReadersWithLineOver64KiB(t *testing.T) {
	choice := logLine(t, map[string]any{"v": 1, "type": "model_changed", "endpoint": "e", "model": "m"})
	longChoice := logLine(t, map[string]any{
		"v": 1, "type": "model_changed", "endpoint": "e",
		"model": strings.Repeat("m", longLineSize),
	})
	cases := []struct {
		name       string
		lines      []string
		noTurns    bool
		onlyChoice bool
	}{
		{"long turn line", []string{choice, longToolCompleted(t, "c1")}, false, false},
		{"long choice line", []string{choice, longChoice}, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeLog(t, tc.lines...)
			if got, err := HoldsNoTurns(p); err != nil || got != tc.noTurns {
				t.Errorf("HoldsNoTurns = %v, %v; want %v, nil", got, err, tc.noTurns)
			}
			if got, err := HoldsOnlyChoices(p); err != nil || got != tc.onlyChoice {
				t.Errorf("HoldsOnlyChoices = %v, %v; want %v, nil", got, err, tc.onlyChoice)
			}
		})
	}
}

// TestExportReadsLineOver64KiB: entry point scanSession (the session export's
// scan, which splits its own lines and has no line limit). A session whose
// run_command result line is 200 KiB, with turns before and after it, is scanned
// whole: both turns, the call paired with its result, and the result's content
// kept in full. The fuzz target for this reader (FuzzExport, design test 42) is
// added with the document in step 5c, next to the session fuzz target in
// fuzz_test.go.
func TestExportReadsLineOver64KiB(t *testing.T) {
	p := writeLog(t,
		logLine(t, map[string]any{"v": 1, "type": "turn.started", "turn": 1}),
		logLine(t, map[string]any{"v": 1, "type": "user.message", "content": "run the big command"}),
		logLine(t, map[string]any{
			"v": 1, "type": "assistant.message", "content": "running",
			"tool_calls": []map[string]any{{"id": "c1", "tool": "run_command", "input": map[string]any{}}},
		}),
		longToolCompleted(t, "c1"),
		logLine(t, map[string]any{"v": 1, "type": "turn.completed", "status": "success"}),
		logLine(t, map[string]any{"v": 1, "type": "turn.started", "turn": 2}),
		logLine(t, map[string]any{"v": 1, "type": "user.message", "content": "thanks"}),
		logLine(t, map[string]any{"v": 1, "type": "turn.completed", "status": "success"}),
	)
	sc, err := scanSession(p, ExportOptions{})
	if err != nil {
		t.Fatalf("scanSession: %v", err)
	}
	if len(sc.Turns) != 2 || !sc.Turns[1].Done || sc.Prompts != 2 {
		t.Fatalf("turns = %+v, prompts = %d; want both turns and prompts after the long line", sc.Turns, sc.Prompts)
	}
	if len(sc.Calls) != 1 || sc.Calls[0].Result == nil || !sc.Calls[0].Result.ContentKept || len(sc.Calls[0].Result.Content) != longLineSize {
		t.Errorf("call = %+v, want its 200 KiB result kept whole", sc.Calls)
	}
}

// TestLineReaderShapes: entry point lineReader.Next. It returns lines without
// their terminator (LF or CRLF), an unterminated last line, an empty line as an
// empty slice, and io.EOF after the last.
func TestLineReaderShapes(t *testing.T) {
	lr := newLineReader(strings.NewReader("a\r\n\nb\nc"))
	var got []string
	for {
		line, err := lr.Next()
		if err != nil {
			break
		}
		got = append(got, string(line))
	}
	want := []string{"a", "", "b", "c"}
	if len(got) != len(want) {
		t.Fatalf("lines = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("lines = %q, want %q", got, want)
		}
	}
}
