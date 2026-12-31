package session

// Tests for the reading half of the session export (m8-d10 design section 7,
// tests 1 to 8, 10 and 11, and the agreement controls of section 1.4). The scan
// re-implements the rules of the readers it does not call, so most tests here
// run the real reader on the same file and require the two to agree. The real
// readers are called only in these tests.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// exID returns a well-formed session id for the n-th session of a test: a UTC
// timestamp n seconds after a fixed start, and a ULID made of digits.
func exID(n int) string {
	ts := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Second)
	return fmt.Sprintf("%s-%026d", ts.Format(timestampLayout), n)
}

// exRec returns one session-log line of the given type with the given fields
// (key, value pairs), v:1 and a newline.
func exRec(t *testing.T, typ string, kv ...any) string {
	t.Helper()
	m := map[string]any{"v": 1, "type": typ}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return logLine(t, m)
}

// exTurn returns the lines of one finished turn: turn.started, the prompt, a
// text reply and turn.completed (success).
func exTurn(t *testing.T, n int, prompt string) []string {
	t.Helper()
	return []string{
		exRec(t, "turn.started", "turn", n),
		exRec(t, "user.message", "content", prompt),
		exRec(t, "assistant.message", "content", "done"),
		exRec(t, "turn.completed", "status", "success"),
	}
}

// exCall returns an assistant.message line that makes one tool call.
func exCall(t *testing.T, id, tool string, input map[string]any) string {
	t.Helper()
	return exRec(t, "assistant.message", "tool_calls", []map[string]any{{"id": id, "tool": tool, "input": input}})
}

// exResult returns a tool.completed line.
func exResult(t *testing.T, id string, ok bool, content string) string {
	t.Helper()
	return exRec(t, "tool.completed", "id", id, "ok", ok, "content", content, "truncated", false)
}

// exWrite writes content to <dir>/<id>.jsonl with mode 0600, makes its
// modification time an hour old (so the quiet period is not what a test is
// about) and returns the path.
func exWrite(t *testing.T, dir, id, content string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, id+sessionFileExt)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	return p
}

// exScan scans the lines through scanSession with no gate.
func exScan(t *testing.T, lines ...string) (*sessionScan, error) {
	t.Helper()
	return scanSession(exWrite(t, t.TempDir(), exID(1), strings.Join(lines, "")), ExportOptions{})
}

// exLineErr returns the *LineError inside err, failing the test when there is
// none.
func exLineErr(t *testing.T, err error) *LineError {
	t.Helper()
	var le *LineError
	if !errors.As(err, &le) {
		t.Fatalf("error %v is not a *LineError", err)
	}
	return le
}

// TestExportRefusesMidFileInvalidLine (test 1): valid lines, one invalid line,
// valid lines is refused with ErrMalformedSession and a message that names the
// line, and returns nothing. Control: the same bad line last is a torn final
// line and the file is scanned up to it.
func TestExportRefusesMidFileInvalidLine(t *testing.T) {
	good := exTurn(t, 1, "hello")
	bad := `{"v":1,"type":"user.mess` + "\n"
	mid := append(append(append([]string{}, good...), bad), exTurn(t, 2, "again")...)
	sc, err := exScan(t, mid...)
	if !errors.Is(err, ErrMalformedSession) || sc != nil {
		t.Fatalf("scan = %v, %v; want ErrMalformedSession and no scan", sc, err)
	}
	wantLine := len(good) + 1
	if le := exLineErr(t, err); le.Line != wantLine || !strings.Contains(err.Error(), fmt.Sprintf("line %d", wantLine)) {
		t.Errorf("error %q (line %d), want it to name line %d", err, le.Line, wantLine)
	}

	last := append(append([]string{}, good...), bad)
	sc, err = exScan(t, last...)
	if err != nil || !sc.Torn || len(sc.Turns) != 1 {
		t.Errorf("control (bad line last) = %+v, %v; want a scan with a torn final line and one turn", sc, err)
	}
}

// TestExportTornFinalLine (test 2): a final line cut mid-token with no newline
// is scanned up to the last valid line, TornBytes is the cut line's length and
// the earlier content is whole. Control: the same file with every line whole is
// not torn.
func TestExportTornFinalLine(t *testing.T) {
	good := exTurn(t, 1, "hello")
	cut := `{"v":1,"type":"user.message","content":"par`
	sc, err := exScan(t, append(append([]string{}, good...), cut)...)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if !sc.Torn || sc.TornBytes != len(cut) {
		t.Errorf("Torn = %v, TornBytes = %d; want true and %d", sc.Torn, sc.TornBytes, len(cut))
	}
	if sc.FirstPrompt != "hello" || len(sc.Turns) != 1 || !sc.Turns[0].Done || sc.Prompts != 1 {
		t.Errorf("earlier content not whole: prompt %q, turns %+v, prompts %d", sc.FirstPrompt, sc.Turns, sc.Prompts)
	}

	// Blank lines after the cut line do not make it a middle line; they are
	// counted in the bytes ignored.
	blank := cut + "\n\n"
	sc, err = exScan(t, append(append([]string{}, good...), blank)...)
	if err != nil || !sc.Torn || sc.TornBytes != len(blank) {
		t.Errorf("torn line then blank lines = %+v, %v; want torn with %d bytes", sc, err, len(blank))
	}

	sc, err = exScan(t, good...)
	if err != nil || sc.Torn || sc.TornBytes != 0 {
		t.Errorf("control (every line whole) = %+v, %v; want no torn line", sc, err)
	}
}

// TestExportRefusesUnsupportedVersion (test 3): "v":2, a line with no v and a
// line whose v is not a number are refused with the line number. Control: v:1
// is scanned.
func TestExportRefusesUnsupportedVersion(t *testing.T) {
	good := exTurn(t, 1, "hello")
	for name, bad := range map[string]string{
		"v 2":      `{"v":2,"type":"user.message","content":"x"}` + "\n",
		"no v":     `{"type":"user.message","content":"x"}` + "\n",
		"v string": `{"v":"1","type":"user.message","content":"x"}` + "\n",
		"array":    `[1,2]` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			sc, err := exScan(t, append(append([]string{}, good...), bad)...)
			if !errors.Is(err, ErrMalformedSession) || sc != nil {
				t.Fatalf("scan = %v, %v; want ErrMalformedSession", sc, err)
			}
			if le := exLineErr(t, err); le.Line != len(good)+1 {
				t.Errorf("line = %d, want %d", le.Line, len(good)+1)
			}
		})
	}
	if _, err := exScan(t, append(append([]string{}, good...), exRec(t, "user.message", "content", "x"))...); err != nil {
		t.Errorf("control (v 1) = %v, want a scan", err)
	}
}

// TestExportRefusesOrphanToolResult (test 4): a tool.completed whose id is not in
// the pending set of the most recent assistant.message is refused, including a
// result for a call of an earlier message and a second result for one id.
// Agreement control: Resume refuses the same files; a result that matches a call
// of the most recent message is accepted by both.
func TestExportRefusesOrphanToolResult(t *testing.T) {
	user := exRec(t, "user.message", "content", "go")
	cases := []struct {
		name  string
		lines []string
		bad   bool
	}{
		{"no call holds the id", []string{user, exCall(t, "c1", "read_file", nil), exResult(t, "zz", true, "x")}, true},
		{"call of an earlier message", []string{user, exCall(t, "c1", "read_file", nil), exCall(t, "c2", "read_file", nil), exResult(t, "c1", true, "x")}, true},
		{"second result for one id", []string{user, exCall(t, "c1", "read_file", nil), exResult(t, "c1", true, "x"), exResult(t, "c1", true, "y")}, true},
		{"empty id", []string{user, exCall(t, "c1", "read_file", nil), exResult(t, "", true, "x")}, true},
		{"result before any call", []string{user, exResult(t, "c1", true, "x")}, true},
		{"id of the immediately preceding message", []string{user, exCall(t, "c1", "read_file", nil), exCall(t, "c2", "read_file", nil), exResult(t, "c2", true, "x")}, false},
		{"two calls both answered", []string{
			user, exRec(t, "assistant.message", "tool_calls", []map[string]any{
				{"id": "a", "tool": "read_file", "input": map[string]any{}}, {"id": "b", "tool": "read_file", "input": map[string]any{}},
			}),
			exResult(t, "b", true, "x"), exResult(t, "a", true, "y"),
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := exWrite(t, t.TempDir(), exID(1), strings.Join(tc.lines, ""))
			sc, err := scanSession(path, ExportOptions{})
			_, _, resumeErr := Resume(path)
			if tc.bad {
				if !errors.Is(err, ErrMalformedSession) || sc != nil {
					t.Errorf("scan = %v, %v; want ErrMalformedSession", sc, err)
				}
				if !errors.Is(resumeErr, ErrMalformedSession) {
					t.Errorf("agreement: Resume = %v, want ErrMalformedSession", resumeErr)
				}
				return
			}
			if err != nil || resumeErr != nil {
				t.Errorf("scan = %v, Resume = %v; want both to accept", err, resumeErr)
			}
		})
	}
}

// TestExportRefusesUndecodableRecognisedLine: a recognised type whose line does
// not decode (a field of the wrong kind), and an assistant.message with neither
// text nor calls (Resume's rule), is refused with the line number and
// ErrMalformedSession (design 1.4). Control: the same lines with the field right
// are scanned.
func TestExportRefusesUndecodableRecognisedLine(t *testing.T) {
	good := exTurn(t, 1, "hello")
	bad := map[string]string{
		"user.message":             `{"v":1,"type":"user.message","content":5}`,
		"assistant.message":        `{"v":1,"type":"assistant.message","content":5}`,
		"assistant.thinking":       `{"v":1,"type":"assistant.thinking","content":5}`,
		"tool.completed":           `{"v":1,"type":"tool.completed","id":5}`,
		"compaction.applied":       `{"v":1,"type":"compaction.applied","summary":5}`,
		"turn.started":             `{"v":1,"type":"turn.started","turn":"x"}`,
		"turn.completed":           `{"v":1,"type":"turn.completed","status":5}`,
		"usage":                    `{"v":1,"type":"usage","input_tokens":"x"}`,
		"model_changed":            `{"v":1,"type":"model_changed","model":5}`,
		"fallback_used":            `{"v":1,"type":"fallback_used","ok":"x"}`,
		"agent_changed":            `{"v":1,"type":"agent_changed","name":5}`,
		"worktree":                 `{"v":1,"type":"worktree","name":5}`,
		"hook_ran":                 `{"v":1,"type":"hook_ran","exit_code":"x"}`,
		"read_only":                `{"v":1,"type":"read_only","hook":5}`,
		"nudge":                    `{"v":1,"type":"nudge","turn":"x"}`,
		"approval.scope_granted":   `{"v":1,"type":"approval.scope_granted","action":5}`,
		"checkpoint":               `{"v":1,"type":"checkpoint","seq":"x"}`,
		"undo":                     `{"v":1,"type":"undo","seq":"x"}`,
		"patch_proposed":           `{"v":1,"type":"patch_proposed","n":"x"}`,
		"assistant.message, empty": `{"v":1,"type":"assistant.message","content":""}`,
		"no type":                  `{"v":1}`,
	}
	for name, line := range bad {
		t.Run(name, func(t *testing.T) {
			sc, err := exScan(t, append(append([]string{}, good...), line+"\n", exRec(t, "turn.started", "turn", 2))...)
			if name == "no type" {
				// A line with no type is an unknown type, counted; it is not refused.
				if err != nil || sc.Unknown[newUnknownKey("")] == nil || sc.Unknown[newUnknownKey("")].Count != 1 {
					t.Errorf("no type = %+v, %v; want it counted as an unknown type", sc, err)
				}
				return
			}
			if !errors.Is(err, ErrMalformedSession) || sc != nil {
				t.Fatalf("scan = %v, %v; want ErrMalformedSession", sc, err)
			}
			if le := exLineErr(t, err); le.Line != len(good)+1 {
				t.Errorf("line = %d, want %d", le.Line, len(good)+1)
			}
		})
	}
	if _, err := exScan(t, append(append([]string{}, good...), exRec(t, "assistant.message", "content", "x"), exRec(t, "usage", "input_tokens", 5))...); err != nil {
		t.Errorf("control = %v, want a scan", err)
	}
}

// TestExportUnfinishedCall (test 5): an apply_patch call and a run_command call
// with no result at the end of the log have no result in the scan. Control: with
// the results present they have them.
func TestExportUnfinishedCall(t *testing.T) {
	calls := exRec(t, "assistant.message", "tool_calls", []map[string]any{
		{"id": "p1", "tool": "apply_patch", "input": map[string]any{"diff": "d"}},
		{"id": "r1", "tool": "run_command", "input": map[string]any{"argv": []string{"go", "test"}}},
	})
	head := exTurn(t, 1, "go")[:2]
	sc, err := exScan(t, append(append([]string{}, head...), calls)...)
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Calls) != 2 || sc.Calls[0].Result != nil || sc.Calls[1].Result != nil {
		t.Errorf("calls = %+v, want two calls with no result", sc.Calls)
	}

	sc, err = exScan(t, append(append([]string{}, head...), calls, exResult(t, "p1", true, "patch applied"), exResult(t, "r1", true, "ok"))...)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Calls[0].Result == nil || !sc.Calls[0].Result.OK || sc.Calls[0].Result.Content != "patch applied" || sc.Calls[1].Result == nil {
		t.Errorf("control calls = %+v, want both answered with their content kept", sc.Calls)
	}
}

// TestExportUnknownTypesCounted (test 6): lines of types zzz, patch_queued, fork,
// a 40-character name with an escape in it and 40 distinct names are counted by
// cleaned name, sorted, the first 32 listed and the rest counted; none is shown
// as anything else. Control: a known type is not in the list.
func TestExportUnknownTypesCounted(t *testing.T) {
	lines := exTurn(t, 1, "hello")
	escName := "\x1b[31m" + strings.Repeat("e", 32) // 40 characters with an escape sequence
	names := []string{"zzz", "patch_queued", "fork", escName}
	for i := 0; i < 40; i++ {
		names = append(names, fmt.Sprintf("unk%02d", i))
	}
	for _, n := range names {
		lines = append(lines, exRec(t, n))
	}
	lines = append(lines, exRec(t, "zzz")) // a second line of one type
	sc, err := exScan(t, lines...)
	if err != nil {
		t.Fatal(err)
	}
	listed, moreNames, moreLines := sc.unknownTypes()
	if len(listed) != 32 || moreNames != 12 || moreLines != 12+1 {
		t.Fatalf("listed %d, more names %d, more lines %d; want 32, 12, 13", len(listed), moreNames, moreLines)
	}
	got := make([]string, len(listed))
	for i, u := range listed {
		got[i] = u.Name
		if strings.ContainsRune(u.Name, 0x1b) {
			t.Errorf("name %q holds an escape", u.Name)
		}
	}
	if !sort.StringsAreSorted(got) || got[0] != strings.Repeat("e", 32) || got[1] != "fork" || got[2] != "patch_queued" {
		t.Errorf("names = %q, want them sorted, the cleaned escape name first", got)
	}
	for _, name := range got {
		for _, known := range []string{"turn.started", "user.message", "assistant.message", "turn.completed"} {
			if name == known {
				t.Errorf("control: known type %q is in the unknown list", known)
			}
		}
	}

	// A name over the tracking bound is counted in the overflow, not dropped.
	var many []string
	many = append(many, exTurn(t, 1, "x")...)
	for i := 0; i < maxTrackedTypeNames+5; i++ {
		many = append(many, exRec(t, fmt.Sprintf("t%04d", i)))
	}
	sc, err = exScan(t, many...)
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Unknown) != maxTrackedTypeNames || sc.UnknownOverflow != 5 {
		t.Errorf("tracked %d names, overflow %d; want %d and 5", len(sc.Unknown), sc.UnknownOverflow, maxTrackedTypeNames)
	}
}

// TestExportNoTurnsRefused (test 7): an empty file, and one with only
// model_changed and hook_ran lines, are refused with ErrNoTurns. A file of
// choice lines and a torn tail is refused too: HoldsNoTurns calls it a file that
// holds turns, but no valid line is a turn (review 2-f S3). Control: a file with
// one turn is scanned. Agreement: the scan's HoldsTurn equals HoldsNoTurns
// negated on each file, a user.message only, an unknown type, a torn line and a
// whitespace-only line included.
func TestExportNoTurnsRefused(t *testing.T) {
	choice := exRec(t, "model_changed", "endpoint", "e", "model", "m")
	hook := exRec(t, "hook_ran", "name", "h", "event", "session_start", "source", "project", "exit_code", 0, "duration_ms", 1)
	agentLine := exRec(t, "agent_changed", "name", "none", "source", "")
	readOnly := exRec(t, "read_only", "hook", "h", "event", "e", "reason", "r")
	torn := `{"v":1,"type":"user.mess`
	cases := []struct {
		name      string
		content   string
		refused   bool
		holdsTurn bool
	}{
		{"empty file", "", true, false},
		{"choice and hook lines only", choice + hook, true, false},
		{"all five no-turn types", choice + hook + agentLine + readOnly, true, false},
		{"choice lines and a torn tail", choice + torn, true, true},
		{"a user.message only", exRec(t, "user.message", "content", "hi"), false, true},
		{"an unknown type", choice + exRec(t, "zzz"), false, true},
		{"a whitespace-only line", "   \n" + choice, true, true},
		{"one turn", strings.Join(exTurn(t, 1, "hi"), ""), false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := exWrite(t, t.TempDir(), exID(1), tc.content)
			sc, err := scanSession(path, ExportOptions{})
			if tc.refused != errors.Is(err, ErrNoTurns) || (err != nil && !tc.refused) {
				t.Errorf("scan = %v, %v; want refused=%v with ErrNoTurns", sc, err, tc.refused)
			}
			scanned, serr := scanBytes([]byte(tc.content), redactOptions{})
			if serr != nil {
				t.Fatalf("scanBytes: %v", serr)
			}
			noTurns, herr := HoldsNoTurns(path)
			if herr != nil {
				t.Fatalf("HoldsNoTurns: %v", herr)
			}
			if scanned.HoldsTurn != !noTurns || scanned.HoldsTurn != tc.holdsTurn {
				t.Errorf("HoldsTurn = %v, HoldsNoTurns = %v, want %v (agreement)", scanned.HoldsTurn, noTurns, tc.holdsTurn)
			}
		})
	}
}

// TestExportReadsOnly (test 8): scanning a torn file changes nothing: its bytes,
// size, modification time and the folder's entries are the same afterwards.
// Control: session.New on a copy of the same file truncates the copy, so the test
// can see a write.
func TestExportReadsOnly(t *testing.T) {
	dir := t.TempDir()
	content := strings.Join(exTurn(t, 1, "hello"), "") + `{"v":1,"type":"user.mess`
	path := exWrite(t, dir, exID(1), content)

	snapshot := func(p string) (data []byte, size int64, mtime time.Time, names []string) {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(filepath.Dir(p))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return data, info.Size(), info.ModTime(), names
	}
	d0, s0, m0, n0 := snapshot(path)
	sc, err := scanSession(path, ExportOptions{LiveCheck: &LiveCheck{
		Probe: func() (LockState, error) { return LockFree, nil },
		Now:   time.Now,
	}})
	if err != nil || !sc.Torn {
		t.Fatalf("scan = %+v, %v; want a torn scan", sc, err)
	}
	d1, s1, m1, n1 := snapshot(path)
	if !bytes.Equal(d0, d1) || s0 != s1 || !m0.Equal(m1) || !reflect.DeepEqual(n0, n1) {
		t.Errorf("the scan changed the file or its folder: size %d to %d, mtime %v to %v, entries %v to %v", s0, s1, m0, m1, n0, n1)
	}

	// Control: Store.New repairs, that is truncates, the torn tail of a copy.
	copyPath := exWrite(t, t.TempDir(), exID(1), content)
	st, err := New(copyPath, WithCadence(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(after, []byte(content)) {
		t.Errorf("control: session.New left the torn copy as it was; the test could not see a write")
	}
}

// TestExportRefusesOversizeFile (test 10): maxExportFileBytes is lowered; a file
// one byte over is refused with ErrExportTooLarge and one at the cap is scanned.
func TestExportRefusesOversizeFile(t *testing.T) {
	content := strings.Join(exTurn(t, 1, "hello"), "")
	dir := t.TempDir()
	path := exWrite(t, dir, exID(1), content)

	orig := maxExportFileBytes
	t.Cleanup(func() { maxExportFileBytes = orig })

	maxExportFileBytes = int64(len(content)) - 1
	if sc, err := scanSession(path, ExportOptions{}); !errors.Is(err, ErrExportTooLarge) || sc != nil {
		t.Errorf("one byte over the cap = %v, %v; want ErrExportTooLarge", sc, err)
	}
	maxExportFileBytes = int64(len(content))
	if _, err := scanSession(path, ExportOptions{}); err != nil {
		t.Errorf("a file exactly at the cap = %v, want a scan", err)
	}
}

// TestExportRefusesFileTruncatedAfterOpen: a file that is shorter after its first
// Stat than that Stat said (truncated between the Stat and the read) is
// ErrExportChanged, not a short scan taken for the whole file. Control: the same
// file untouched is scanned.
func TestExportRefusesFileTruncatedAfterOpen(t *testing.T) {
	path := exWrite(t, t.TempDir(), exID(1), strings.Join(exTurn(t, 1, "hello"), ""))
	opts := ExportOptions{afterOpen: func() {
		if err := os.Truncate(path, 10); err != nil {
			t.Error(err)
		}
	}}
	if sc, err := scanSession(path, opts); !errors.Is(err, ErrExportChanged) || sc != nil {
		t.Errorf("scan = %v, %v; want ErrExportChanged", sc, err)
	}
	path = exWrite(t, t.TempDir(), exID(1), strings.Join(exTurn(t, 1, "hello"), ""))
	if _, err := scanSession(path, ExportOptions{}); err != nil {
		t.Errorf("control = %v, want a scan", err)
	}
}

// exSessionFolder makes the session folder of a fresh data root and workspace and
// returns the root, the workspace and the folder.
func exSessionFolder(t *testing.T) (root, ws, dir string) {
	t.Helper()
	root, ws = t.TempDir(), "/work/proj"
	dir = SessionDir(root, ws)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return root, ws, dir
}

// TestSelectSession (test 11): a full id, a unique prefix of 8 characters and a
// lower-case one select the file; an ambiguous prefix is an error that names at
// most five ids; a prefix of 7 characters, "../x", an absolute path, "a/b",
// "x.jsonl" and an id with a NUL match nothing; no id is the usage error with
// nothing listed (no default session exists). The path returned is always a name
// from the folder's listing. Control: a missing and a garbage index.json change
// nothing. A file swapped for another between the selection and the scan is
// judged by the scan's own open alone, and a symlink put at the path is refused.
func TestSelectSession(t *testing.T) {
	root, ws, dir := exSessionFolder(t)
	want := exWrite(t, dir, exID(1), strings.Join(exTurn(t, 1, "first"), ""))
	for i := 2; i <= 7; i++ {
		exWrite(t, dir, exID(i), strings.Join(exTurn(t, 1, "n"), ""))
	}
	// Entries that are not sessions are never candidates.
	if err := os.MkdirAll(filepath.Join(dir, exID(1)+".checkpoints"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	listing := map[string]bool{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		listing[e.Name()] = true
	}

	// A session on another day, so that an 8-character prefix can be unique.
	otherDay := "20261230T090000-" + strings.Repeat("0", 25) + "9"
	otherPath := exWrite(t, dir, otherDay, strings.Join(exTurn(t, 1, "n"), ""))
	listing[otherDay+sessionFileExt] = true

	full := exID(1)
	for name, tc := range map[string]struct{ arg, id, path string }{
		"full id":       {full, full, want},
		"unique 15":     {full[:15], full, want},
		"lower case":    {strings.ToLower(full), full, want},
		"unique 20":     {full[:20], full, want},
		"with the dash": {full[:16], full, want},
		"unique 8":      {"20261230", otherDay, otherPath},
	} {
		ref, err := ResolveSession(root, ws, tc.arg)
		if err != nil {
			t.Errorf("%s: ResolveSession(%q) = %v", name, tc.arg, err)
			continue
		}
		if ref.ID != tc.id || ref.Path != tc.path || filepath.Dir(ref.Path) != dir || !listing[filepath.Base(ref.Path)] {
			t.Errorf("%s: ref = %+v, want %s from the listing", name, ref, tc.path)
		}
	}

	// Ambiguous: seven sessions share the prefix; five are named, two counted.
	_, err = ResolveSession(root, ws, "20261231T1000")
	if !errors.Is(err, ErrAmbiguousSession) || !strings.Contains(err.Error(), "and 2 more") {
		t.Fatalf("ambiguous prefix = %v, want ErrAmbiguousSession naming five and 2 more", err)
	}
	if got := strings.Count(err.Error(), "-0000000000000000000000000"); got != 5 {
		t.Errorf("error names %d ids, want 5: %v", got, err)
	}

	for _, arg := range []string{full[:7], "../x", "/abs/path", "a/b", "x.jsonl", full + "\x00", "..", "20261231T0000", "ILOU2026"} {
		if ref, err := ResolveSession(root, ws, arg); !errors.Is(err, ErrNoSuchSession) || ref != (SessionRef{}) {
			t.Errorf("ResolveSession(%q) = %+v, %v; want ErrNoSuchSession", arg, ref, err)
		}
	}

	// No id: the usage error, whatever the folder holds, even one that is not there.
	if _, err := ResolveSession(root, ws, ""); !errors.Is(err, ErrSessionNotNamed) {
		t.Errorf("no id = %v, want ErrSessionNotNamed", err)
	}
	if _, err := ResolveSession(filepath.Join(root, "missing"), ws, ""); !errors.Is(err, ErrSessionNotNamed) {
		t.Errorf("no id, missing folder = %v, want ErrSessionNotNamed", err)
	}
	if _, err := ResolveSession(filepath.Join(root, "missing"), ws, full); !errors.Is(err, ErrNoSuchSession) {
		t.Errorf("missing folder = %v, want ErrNoSuchSession", err)
	}

	// Control: index.json is not read, so a garbage one changes nothing.
	if err := os.WriteFile(filepath.Join(root, "index.json"), []byte("{garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ref, err := ResolveSession(root, ws, full[:20]); err != nil || ref.Path != want {
		t.Errorf("with a garbage index.json = %+v, %v; want the same file", ref, err)
	}

	// A swap between the selection and the scan: the scan judges the file at the
	// path when it opens it. The swap is a real one: another regular file is
	// renamed over the path, so the path names a different inode.
	before, err := os.Stat(want)
	if err != nil {
		t.Fatal(err)
	}
	swapped := exWrite(t, dir, exID(99), strings.Join(exTurn(t, 1, "swapped"), ""))
	if err := os.Rename(swapped, want); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(want); err != nil || os.SameFile(before, after) {
		t.Fatalf("control: the path still names the same file after the rename (%v)", err)
	}
	if sc, err := scanSession(want, ExportOptions{}); err != nil || sc.FirstPrompt != "swapped" {
		t.Errorf("scan after a swap = %v, %v; want the swapped file's content", sc, err)
	}
	other := filepath.Join(t.TempDir(), "other.jsonl")
	if err := os.WriteFile(other, []byte(strings.Join(exTurn(t, 1, "other"), "")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(want); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, want); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	if sc, err := scanSession(want, ExportOptions{}); !errors.Is(err, ErrNotSessionFile) || sc != nil {
		t.Errorf("scan of a symlink put at the path = %v, %v; want ErrNotSessionFile", sc, err)
	}
}

// exWorktreeLine returns a worktree line for rec, built without validation.
func exWorktreeLine(t *testing.T, rec WorktreeRecord) string {
	t.Helper()
	return eventJSONLine(t, worktreeEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeWorktree},
		Name:      rec.Name, Path: rec.Path, Branch: rec.Branch, Base: rec.Base, Created: rec.Created,
	})
}

// TestScanAgreesWithReaders pins, for the rules the scan takes from the readers
// it does not call, that the scan and the real reader agree on the same file
// (design 1.4): LoadWorktree, with the one deliberate difference that the scan
// refuses a record ValidateWorktree refuses; LoadProposals; LoadCheckpoints;
// LoadUsageTotals; and Resume's compaction range rule. The readers are called
// only here.
func TestScanAgreesWithReaders(t *testing.T) {
	user := exRec(t, "user.message", "content", "go")
	scanFile := func(t *testing.T, lines ...string) (*sessionScan, string, error) {
		t.Helper()
		sc, err := scanBytes([]byte(strings.Join(lines, "")), redactOptions{})
		return sc, writeLog(t, lines...), err
	}

	t.Run("worktree", func(t *testing.T) {
		valid := WorktreeRecord{Name: "t1", Path: ".kirsch/worktrees/t1", Branch: "kirsch/t1", Base: strings.Repeat("ab", 20), Created: true}
		second := WorktreeRecord{Name: "t2", Path: ".kirsch/worktrees/t2", Branch: "kirsch/t2", Base: strings.Repeat("cd", 20)}
		for name, lines := range map[string][]string{
			"one record":                {exWorktreeLine(t, valid), user},
			"two records, last wins":    {exWorktreeLine(t, valid), user, exWorktreeLine(t, second)},
			"empty name is not refused": {exWorktreeLine(t, WorktreeRecord{Path: valid.Path, Base: valid.Base}), user},
		} {
			sc, path, err := scanFile(t, lines...)
			rec, ok, lerr := LoadWorktree(path)
			if err != nil || lerr != nil || !ok || sc.Worktree == nil {
				t.Errorf("%s: scan = %v; LoadWorktree = %+v, %v, %v; want both to read a record", name, err, rec, ok, lerr)
				continue
			}
			if *sc.Worktree != rec {
				t.Errorf("%s: scan = %+v, LoadWorktree = %+v; want them equal", name, *sc.Worktree, rec)
			}
		}
		// The deliberate difference: ValidateWorktree refuses these on write, the
		// scan refuses them on read, and LoadWorktree returns them.
		for name, bad := range map[string]WorktreeRecord{
			"absolute path": {Name: "t", Path: "/home/alice/secret", Branch: "b", Base: valid.Base},
			"base not hex":  {Name: "t", Path: valid.Path, Branch: "b", Base: strings.Repeat("zz", 20)},
			"short base":    {Name: "t", Path: valid.Path, Branch: "b", Base: "abc"},
		} {
			sc, path, err := scanFile(t, exWorktreeLine(t, bad), user)
			if !errors.Is(err, ErrMalformedSession) || sc != nil {
				t.Errorf("%s: scan = %+v, %v; want a refusal", name, sc, err)
				continue
			}
			if strings.Contains(err.Error(), "alice") || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "invalid worktree record") {
				t.Errorf("%s: message %q must say the record is invalid and show nothing of it", name, err)
			}
			if rec, ok, lerr := LoadWorktree(path); lerr != nil || !ok || rec.Path != bad.Path {
				t.Errorf("%s: LoadWorktree = %+v, %v, %v; the test relies on it returning the record", name, rec, ok, lerr)
			}
		}
	})

	t.Run("proposals", func(t *testing.T) {
		p1, p2 := sampleProposal(1, "diff one\n"), sampleProposal(2, "diff two\n")
		badSum := sampleProposal(1, "diff one\n")
		badSum.DiffSHA256 = strings.Repeat("0", 64)
		for name, tc := range map[string]struct {
			lines []string
			bad   bool
		}{
			"two in order":    {[]string{proposalLine(t, p1), proposalLine(t, p2)}, false},
			"wrong digest":    {[]string{proposalLine(t, badSum)}, true},
			"out of order":    {[]string{proposalLine(t, p2), proposalLine(t, p1)}, true},
			"number repeated": {[]string{proposalLine(t, p1), proposalLine(t, p1)}, true},
		} {
			sc, path, err := scanFile(t, tc.lines...)
			got, lerr := LoadProposals(path)
			if tc.bad {
				if !errors.Is(err, ErrMalformedSession) || !errors.Is(lerr, ErrMalformedSession) {
					t.Errorf("%s: scan = %v, LoadProposals = %v; want both to refuse", name, err, lerr)
				}
				continue
			}
			if err != nil || lerr != nil || !reflect.DeepEqual(sc.Proposals, got) {
				t.Errorf("%s: scan = %v, LoadProposals = %v; want the same proposals", name, err, lerr)
			}
		}
	})

	t.Run("checkpoints", func(t *testing.T) {
		other := []CheckpointFile{
			{Path: "a.go", Post: &FileState{Exists: true, Mode: "0644", SHA256: testSum}},
			{Path: "dir/b.go", Post: &FileState{Exists: true, Mode: "0755", SHA256: testSum}},
			{Path: "z.go", Post: &FileState{Exists: false}},
		}
		for name, tc := range map[string]struct {
			lines []string
			bad   bool
		}{
			"a stack":                          {[]string{beforeLine(t, 1, sampleBefore()), appliedLine(t, 1, sampleApplied()), undoLine(t, 1, true), beforeLine(t, 2, sampleBefore())}, false},
			"applied for an unknown seq":       {[]string{beforeLine(t, 1, sampleBefore()), appliedLine(t, 2, sampleApplied())}, true},
			"a second applied for one seq":     {[]string{beforeLine(t, 1, sampleBefore()), appliedLine(t, 1, sampleApplied()), appliedLine(t, 1, sampleApplied())}, true},
			"applied paths differ from before": {[]string{beforeLine(t, 1, sampleBefore()), appliedLine(t, 1, other)}, true},
			"before seq does not follow":       {[]string{beforeLine(t, 2, sampleBefore()), beforeLine(t, 1, sampleBefore())}, true},
			"undo for an unsealed seq":         {[]string{beforeLine(t, 1, sampleBefore()), undoLine(t, 1, true)}, true},
			// The header rule (checkpoint.go:571-576) and the applied-carries-commit rule (:587-589).
			"before with a bad mode": {[]string{beforeLine(t, 1, []CheckpointFile{{Path: "a.go", Pre: &FileState{Exists: true, Mode: "0999", Src: CheckpointSrcGit, Blob: testBlob}}})}, true},
			"applied carries a commit": {[]string{beforeLine(t, 1, sampleBefore()), eventJSONLine(t, checkpointEvent{
				baseEvent: baseEvent{Version: eventVersion, Type: eventTypeCheckpoint},
				Seq:       1, Phase: checkpointPhaseApplied, Commit: testCommit, Base: CheckpointBaseStash, Files: sampleApplied(),
			})}, true},
		} {
			sc, path, err := scanFile(t, tc.lines...)
			got, lerr := LoadCheckpoints(path)
			if tc.bad {
				if !errors.Is(err, ErrMalformedSession) || !errors.Is(lerr, ErrMalformedSession) {
					t.Errorf("%s: scan = %v, LoadCheckpoints = %v; want both to refuse", name, err, lerr)
				}
				continue
			}
			if err != nil || lerr != nil {
				t.Errorf("%s: scan = %v, LoadCheckpoints = %v; want both to read the stack", name, err, lerr)
				continue
			}
			if !reflect.DeepEqual(sc.Checkpoints, got) {
				t.Errorf("%s: scan = %+v, LoadCheckpoints = %+v; want the same", name, sc.Checkpoints, got)
			}
		}
	})

	t.Run("usage", func(t *testing.T) {
		usage := func(in, out, cr, cw int, compaction bool) string {
			return exRec(t, "usage", "input_tokens", in, "output_tokens", out, "cache_read", cr, "cache_write", cw, "compaction", compaction)
		}
		lines := []string{
			usage(10, 5, 0, 100, false), usage(20, 6, 90, 0, false), usage(30, 7, 0, 40, false),
			usage(500, 50, 0, 70, true), exRec(t, "model_changed", "endpoint", "e", "model", "m"), usage(1, 2, 3, 4, false),
		}
		sc, path, err := scanFile(t, lines...)
		got, lerr := LoadUsageTotals(path)
		if err != nil || lerr != nil {
			t.Fatalf("scan = %v, LoadUsageTotals = %v; want both to read the file", err, lerr)
		}
		if sc.Usage != got {
			t.Errorf("scan = %+v; LoadUsageTotals = %+v; want equal", sc.Usage, got)
		}
		// Segments: before any model_changed, then after the one.
		if len(sc.Segments) != 2 || sc.Segments[0].Model != -1 || sc.Segments[0].TurnCalls != 3 || sc.Segments[0].CompactionCalls != 1 ||
			sc.Segments[1].Model != 0 || sc.Segments[1].TurnCalls != 1 || sc.Segments[1].Input != 1 {
			t.Errorf("segments = %+v, want [-1: 3 turn calls and 1 compaction call] [0: 1 call]", sc.Segments)
		}
	})

	t.Run("compaction range", func(t *testing.T) {
		comp := func(from, to int) string {
			return exRec(t, "compaction.applied", "replaced_from", from, "replaced_to", to, "summary", "s")
		}
		asst := exRec(t, "assistant.message", "content", "a")
		think := exRec(t, "assistant.thinking", "content", "hm")
		for name, tc := range map[string]struct {
			lines []string
			bad   bool
		}{
			"two messages replaced":                        {[]string{user, asst, comp(0, 1)}, false},
			"range past the end":                           {[]string{user, asst, comp(0, 2)}, true},
			"a second compaction past the end":             {[]string{user, asst, comp(0, 1), comp(0, 1)}, true},
			"a second compaction of one message":           {[]string{user, asst, comp(0, 1), comp(0, 0)}, false},
			"two user messages merge":                      {[]string{user, user, comp(0, 0)}, false},
			"two user messages are one message":            {[]string{user, user, comp(0, 1)}, true},
			"a tool result is a user message":              {[]string{user, exCall(t, "c1", "x", nil), exResult(t, "c1", true, "r"), comp(0, 2)}, false},
			"a tool result merges once":                    {[]string{user, exCall(t, "c1", "x", nil), exResult(t, "c1", true, "r"), comp(0, 3)}, true},
			"thinking is a message":                        {[]string{user, think, asst, comp(0, 2)}, false},
			"thinking is a message, one too many":          {[]string{user, think, asst, comp(0, 3)}, true},
			"a user message after a summary":               {[]string{user, asst, comp(0, 1), user, comp(0, 1)}, false},
			"a user message after a summary, one too many": {[]string{user, asst, comp(0, 1), user, comp(0, 2)}, true},
			"the last user message survives":               {[]string{user, asst, user, comp(0, 1), user, comp(0, 1)}, false},
			"the last user message survives, one too many": {[]string{user, asst, user, comp(0, 1), user, comp(0, 2)}, true},
			"a negative start":                             {[]string{user, comp(-1, 0)}, true},
			"to before from":                               {[]string{user, asst, comp(1, 0)}, true},
		} {
			sc, path, err := scanFile(t, tc.lines...)
			_, _, rerr := Resume(path)
			if tc.bad {
				if !errors.Is(err, ErrMalformedSession) || !errors.Is(rerr, ErrMalformedSession) {
					t.Errorf("%s: scan = %v, Resume = %v; want both to refuse", name, err, rerr)
				}
				continue
			}
			if err != nil || rerr != nil {
				t.Errorf("%s: scan = %v (%v), Resume = %v; want both to accept", name, err, sc, rerr)
			}
		}
	})
}

// TestScanFacts pins what the scan returns for a session that uses every kind of
// line the document reads: prompts merged per turn (later prompts counted, not
// kept), calls paired with their results, the last assistant message, the events
// in order with a compaction's summary dropped, models and the agent profile.
// Control: the content of a read_file result is not kept, a run_command's is.
func TestScanFacts(t *testing.T) {
	lines := []string{
		exRec(t, "model_changed", "endpoint", "main", "model", "m1"),
		exRec(t, "agent_changed", "name", "reviewer", "source", "built-in"),
		exRec(t, "turn.started", "turn", 1),
		exRec(t, "user.message", "content", "fix "),
		exRec(t, "user.message", "content", "the bug"), // the same turn: merged into one prompt
		exRec(t, "assistant.thinking", "content", "SECRET-THOUGHT", "signature", "sig"),
		exCall(t, "r1", "read_file", map[string]any{"path": "a.go"}),
		exResult(t, "r1", true, "FILE-CONTENT"),
		exCall(t, "c1", "run_command", map[string]any{"argv": []string{"go", "test"}}),
		exResult(t, "c1", false, "command_failed: exit status 1\n\nFAIL"),
		exRec(t, "nudge", "turn", 1, "patches", 1, "command", []string{"go", "test"}),
		exRec(t, "turn.completed", "status", "error"),
		exRec(t, "turn.started", "turn", 2),
		exRec(t, "user.message", "content", "second prompt"),
		exRec(t, "compaction.applied", "replaced_from", 0, "replaced_to", 3, "summary", "SUMMARY-TEXT"),
		exRec(t, "assistant.message", "content", "all done"),
		exRec(t, "turn.completed", "status", "success"),
		exRec(t, "assistant.delta", "content", "ignored"),
	}
	sc, err := exScan(t, lines...)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Prompts != 2 || sc.FirstPrompt != "fix the bug" {
		t.Errorf("prompts = %d, first = %q; want 2 and the merged first prompt", sc.Prompts, sc.FirstPrompt)
	}
	if len(sc.Turns) != 2 || sc.Turns[0].Status != "error" || sc.Turns[1].Status != "success" || !sc.Turns[1].Done || sc.StrayCompleted != 0 {
		t.Errorf("turns = %+v", sc.Turns)
	}
	if len(sc.Calls) != 2 || sc.Calls[0].Tool != "read_file" || sc.Calls[0].Turn != 1 || sc.Calls[0].Result == nil || sc.Calls[0].Result.ContentKept ||
		sc.Calls[0].Result.Content != "" || sc.Calls[0].Result.ContentBytes != len("FILE-CONTENT") ||
		sc.Calls[1].Result == nil || sc.Calls[1].Result.OK || !sc.Calls[1].Result.ContentKept || !strings.HasPrefix(sc.Calls[1].Result.Content, "command_failed: exit status 1") {
		t.Errorf("calls = %+v", sc.Calls)
	}
	if sc.LastAssistant == nil || sc.LastAssistant.Text != "all done" || sc.LastAssistant.Calls != 0 {
		t.Errorf("last assistant = %+v", sc.LastAssistant)
	}
	if len(sc.Events) != 2 || sc.Events[0].Type != "nudge" || sc.Events[0].Turn != 1 || sc.Events[1].Type != "compaction.applied" || sc.Events[1].Turn != 2 {
		t.Fatalf("events = %+v", sc.Events)
	}
	if c, ok := sc.Events[1].Data.(compactionAppliedEvent); !ok || c.Summary != "" || c.ReplacedTo != 3 {
		t.Errorf("compaction event = %+v, want the range and no summary", sc.Events[1].Data)
	}
	if len(sc.Models) != 1 || sc.Models[0].Model != "m1" || sc.Agent == nil || sc.Agent.Name != "reviewer" {
		t.Errorf("models = %+v, agent = %+v", sc.Models, sc.Agent)
	}
	if len(sc.Unknown) != 0 {
		t.Errorf("assistant.delta was counted as unknown: %v", sc.Unknown)
	}
	// The map of unknown names is not marshalled (it has struct keys and is tagged
	// out); it is empty here, as checked above. A failed marshal fails the test, so
	// the check cannot pass vacuously.
	b, err := json.Marshal(sc)
	if err != nil {
		t.Fatalf("marshal the scan: %v", err)
	}
	for _, s := range []string{"SECRET-THOUGHT", "SUMMARY-TEXT", "FILE-CONTENT"} {
		if strings.Contains(string(b), s) {
			t.Errorf("the scan kept %q, which the document never shows", s)
		}
	}
}

// TestExportFirstPromptIsBounded (W1 of review 4b): a first turn of very many
// short user messages is scanned in bounded time, the scan keeps no more than
// maxFirstPromptBytes of the prompt, and says the prompt was longer. The test
// needs no sleep: a scan that built the prompt by repeated string concatenation,
// or kept it whole, would need seconds to minutes for this log or fail the checks.
func TestExportFirstPromptIsBounded(t *testing.T) {
	const lines, each = 100_000, 40
	var b strings.Builder
	b.WriteString(exRec(t, "turn.started", "turn", 1))
	msg := exRec(t, "user.message", "content", strings.Repeat("p", each))
	for i := 0; i < lines; i++ {
		b.WriteString(msg)
	}
	b.WriteString(exRec(t, "turn.completed", "status", "success"))
	data := []byte(b.String())

	type result struct {
		sc  *sessionScan
		err error
	}
	done := make(chan result, 1)
	go func() {
		sc, err := scanBytes(data, redactOptions{})
		done <- result{sc, err}
	}()
	var sc *sessionScan
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
		sc = r.sc
	case <-time.After(30 * time.Second):
		t.Fatal("the scan of 100000 short user messages in one turn did not finish in 30 s")
	}

	total := lines * each
	if sc.Prompts != 1 || sc.FirstPromptBytes != total || !sc.FirstPromptCut {
		t.Errorf("prompts %d, first prompt bytes %d, cut %v; want 1, %d, true", sc.Prompts, sc.FirstPromptBytes, sc.FirstPromptCut, total)
	}
	if len(sc.FirstPrompt) != maxFirstPromptBytes || strings.Trim(sc.FirstPrompt, "p") != "" {
		t.Errorf("kept %d bytes of the prompt, want exactly %d bytes of it", len(sc.FirstPrompt), maxFirstPromptBytes)
	}
	// What the document and the list read: the notice with the true length, no text.
	text, info := sc.firstPromptText(redactOptions{}, nil)
	if want := fmt.Sprintf("[... value of %d bytes not shown ...]", total); text != want || !info.TooLarge {
		t.Errorf("firstPromptText = %q (too large %v), want %q", text, info.TooLarge, want)
	}

	// The boundary: a prompt of maxRedactBytes is shown, one byte more is not (the
	// scan keeps it whole and prepareText refuses it), and one byte more than that
	// is cut and flagged. The prompt is two messages, so the join is exercised too.
	for _, tc := range []struct {
		size    int
		cut     bool
		tooBig  bool
		wantLen int
	}{
		{maxRedactBytes, false, false, maxRedactBytes},
		{maxRedactBytes + 1, false, true, maxRedactBytes + 1},
		{maxRedactBytes + 2, true, true, maxRedactBytes + 1},
	} {
		log := exRec(t, "turn.started", "turn", 1) +
			exRec(t, "user.message", "content", "0123456789") +
			exRec(t, "user.message", "content", strings.Repeat("a", tc.size-10))
		sc, err := scanBytes([]byte(log), redactOptions{})
		if err != nil {
			t.Fatal(err)
		}
		text, info := sc.firstPromptText(redactOptions{}, nil)
		if sc.FirstPromptCut != tc.cut || len(sc.FirstPrompt) != tc.wantLen || sc.FirstPromptBytes != tc.size || info.TooLarge != tc.tooBig ||
			(tc.tooBig && text != fmt.Sprintf("[... value of %d bytes not shown ...]", tc.size)) || (!tc.tooBig && !strings.HasPrefix(text, "0123456789a")) {
			t.Errorf("size %d: cut %v, kept %d bytes, true length %d, too large %v, text of %d bytes; want cut %v, kept %d, too large %v",
				tc.size, sc.FirstPromptCut, len(sc.FirstPrompt), sc.FirstPromptBytes, info.TooLarge, len(text), tc.cut, tc.wantLen, tc.tooBig)
		}
	}
}

// TestListShowsACutPromptAsTooLarge (W1 of review 4b): a first prompt over the
// bound is listed as the notice of a value too large, with its true length, and
// none of its text.
func TestListShowsACutPromptAsTooLarge(t *testing.T) {
	root, ws, dir := exSessionFolder(t)
	var b strings.Builder
	b.WriteString(exRec(t, "turn.started", "turn", 1))
	msg := exRec(t, "user.message", "content", strings.Repeat("SECRETWORDS ", 5))
	const lines = 20_000 // 1.2 MB of prompt
	for i := 0; i < lines; i++ {
		b.WriteString(msg)
	}
	b.WriteString(exRec(t, "turn.completed", "status", "success"))
	exWrite(t, dir, exID(1), b.String())
	res, err := ListSessions(root, ws, ListOptions{})
	if err != nil || len(res.Rows) != 1 {
		t.Fatalf("list: %d rows, %v", len(res.Rows), err)
	}
	if want := fmt.Sprintf("[... value of %d bytes not shown ...]", lines*60); res.Rows[0].Task != want {
		t.Errorf("task = %q, want %q", res.Rows[0].Task, want)
	}
}
