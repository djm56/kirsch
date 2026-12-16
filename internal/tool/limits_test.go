package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/workspace"
)

// limitsWS returns a temp workspace holding the named files, each with the given body.
func limitsWS(t *testing.T, files map[string]string) *workspace.Workspace {
	t.Helper()
	ws := newTestWorkspace(t)
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(ws.Root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return ws
}

// numberedLines returns n lines of the form "<prefix> i".
func numberedLines(prefix string, n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "%s %d\n", prefix, i)
	}
	return b.String()
}

// TestReadFileDefaultLinesFollowsConfig reads a 100-line file with no end_line.
// With tools.read_file_default_lines 50 the read stops at line 50 and is marked
// truncated; the default (500) returns all 100 lines.
func TestReadFileDefaultLinesFollowsConfig(t *testing.T) {
	ws := limitsWS(t, map[string]string{"f.txt": numberedLines("line", 100)})
	raw := json.RawMessage(`{"path":"f.txt"}`)

	conf := config.Defaults()
	conf.Tools.ReadFileDefaultLines = 50
	res := (&ReadFile{WS: ws, Config: &conf}).Invoke(context.Background(), raw)
	if !res.OK || !res.Truncated || !strings.Contains(res.Content, "50\tline 50\n") || strings.Contains(res.Content, "51\tline 51") {
		t.Fatalf("configured 50: ok=%v truncated=%v content ends %q", res.OK, res.Truncated, tail(res.Content))
	}

	res = (&ReadFile{WS: ws}).Invoke(context.Background(), raw)
	if !res.OK || res.Truncated || !strings.Contains(res.Content, "100\tline 100\n") {
		t.Fatalf("default: ok=%v truncated=%v content ends %q", res.OK, res.Truncated, tail(res.Content))
	}

	// An explicit end_line is not subject to the default.
	res = (&ReadFile{WS: ws, Config: &conf}).Invoke(context.Background(), json.RawMessage(`{"path":"f.txt","end_line":80}`))
	if !res.OK || !strings.Contains(res.Content, "80\tline 80\n") {
		t.Fatalf("explicit end_line 80 with limit 50: ok=%v content ends %q", res.OK, tail(res.Content))
	}
}

// tail returns the last 40 bytes of s, for a failure message.
func tail(s string) string {
	if len(s) > 40 {
		return s[len(s)-40:]
	}
	return s
}

// TestListMaxEntriesFollowsConfig lists a directory of 150 files. With
// tools.list_max_entries 100 the result is capped at 100 and says so; the
// default (1000) lists all 150.
func TestListMaxEntriesFollowsConfig(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < 150; i++ {
		files[fmt.Sprintf("f%03d.txt", i)] = "x"
	}
	ws := limitsWS(t, files)
	raw := json.RawMessage(`{}`)

	conf := config.Defaults()
	conf.Tools.ListMaxEntries = 100
	res := (&ListFiles{WS: ws, Config: &conf}).Invoke(context.Background(), raw)
	if !res.OK || !res.Truncated || !strings.Contains(res.DisplaySummary, "capped at 100") {
		t.Fatalf("configured 100: ok=%v truncated=%v summary=%q", res.OK, res.Truncated, res.DisplaySummary)
	}
	if n := strings.Count(res.Content, "\n"); n != 100 {
		t.Fatalf("configured 100: %d entries listed, want 100", n)
	}

	res = (&ListFiles{WS: ws}).Invoke(context.Background(), raw)
	if !res.OK || res.Truncated || strings.Count(res.Content, "\n") != 150 {
		t.Fatalf("default: ok=%v truncated=%v entries=%d, want all 150", res.OK, res.Truncated, strings.Count(res.Content, "\n"))
	}
}

// TestSearchMaxResultsFollowsConfig searches a file with 60 matching lines. With
// tools.search_max_results 10, an absent max_results gives 10 (the default
// role) and max_results 25 is capped to 10 (the cap role). With the built-in 50
// the same two calls give 50 and 25.
func TestSearchMaxResultsFollowsConfig(t *testing.T) {
	ws := limitsWS(t, map[string]string{"m.txt": numberedLines("needle", 60)})
	count := func(cfg *config.Config, input string) int {
		t.Helper()
		res := (&SearchCode{WS: ws, Config: cfg}).Invoke(context.Background(), json.RawMessage(input))
		if !res.OK {
			t.Fatalf("search %s: %+v", input, res.Error)
		}
		return strings.Count(res.Content, "needle")
	}

	conf := config.Defaults()
	conf.Tools.SearchMaxResults = 10
	if got := count(&conf, `{"query":"needle"}`); got != 10 {
		t.Errorf("configured 10, no max_results: %d matches, want 10", got)
	}
	if got := count(&conf, `{"query":"needle","max_results":25}`); got != 10 {
		t.Errorf("configured 10, max_results 25: %d matches, want 10 (capped)", got)
	}
	if got := count(&conf, `{"query":"needle","max_results":5}`); got != 5 {
		t.Errorf("configured 10, max_results 5: %d matches, want 5", got)
	}
	if got := count(nil, `{"query":"needle"}`); got != 50 {
		t.Errorf("default, no max_results: %d matches, want 50", got)
	}
	if got := count(nil, `{"query":"needle","max_results":25}`); got != 25 {
		t.Errorf("default, max_results 25: %d matches, want 25", got)
	}
	if got := count(nil, `{"query":"needle","max_results":500}`); got != 50 {
		t.Errorf("default, max_results 500: %d matches, want 50 (capped)", got)
	}

	// The schema text quotes the configured number.
	if s := string((&SearchCode{WS: ws, Config: &conf}).Schema()); !strings.Contains(s, "Defaults to 10; a larger value is capped at 10.") {
		t.Errorf("schema does not state the configured limit: %s", s)
	}
}

// runLimitsCommand runs argv through RunCommand under conf, with every command
// approved.
func runLimitsCommand(t *testing.T, conf *config.Config, in string) (Result, *RunCommand) {
	t.Helper()
	rc := &RunCommand{
		WS: newTestWorkspace(t), Config: conf,
		Policy: policy.New(true, true, true), Approver: newFakeApprover(policy.DecisionAllow),
	}
	return rc.Invoke(context.Background(), json.RawMessage(in)), rc
}

// TestCommandOutputKiBFollowsConfig runs a command that prints 40000 bytes. With
// tools.command_output_kib 16 the result is cut and marked truncated; the default
// (200) leaves it whole.
func TestCommandOutputKiBFollowsConfig(t *testing.T) {
	const in = `{"argv":["sh","-c","head -c 40000 /dev/zero | tr '\\0' a"]}`

	conf := config.Defaults()
	conf.Tools.CommandOutputKiB = 16
	res, _ := runLimitsCommand(t, &conf, in)
	if !res.OK || !res.Truncated || len(res.Content) > 17<<10 {
		t.Fatalf("configured 16: ok=%v truncated=%v len=%d, want truncated and about 16 KiB", res.OK, res.Truncated, len(res.Content))
	}

	def := config.Defaults()
	res, _ = runLimitsCommand(t, &def, in)
	if !res.OK || res.Truncated || len(res.Content) != 40000 {
		t.Fatalf("default: ok=%v truncated=%v len=%d, want whole 40000", res.OK, res.Truncated, len(res.Content))
	}
}

// TestMaxCommandTimeoutFollowsConfig sets tools.max_command_timeout_seconds to
// 10. A timeout_seconds of 11 is refused naming 10 and the schema text says
// Maximum 10; under the default the same request is not refused for its size.
func TestMaxCommandTimeoutFollowsConfig(t *testing.T) {
	const in = `{"argv":["true"],"timeout_seconds":11}`

	conf := config.Defaults()
	conf.Tools.MaxCommandTimeoutSeconds = 10
	res, rc := runLimitsCommand(t, &conf, in)
	if res.OK || res.Error.Kind != KindToolInputInvalid || !strings.Contains(res.Error.Message, "maximum of 10") {
		t.Fatalf("configured 10: %+v, want tool_input_invalid naming 10", res)
	}
	if s := string(rc.Schema()); !strings.Contains(s, "Maximum 10.") || !json.Valid([]byte(s)) {
		t.Fatalf("schema does not state the configured ceiling, or is invalid JSON: %s", s)
	}

	def := config.Defaults()
	res, rc = runLimitsCommand(t, &def, in)
	if !res.OK {
		t.Fatalf("default: %+v, want the call to run", res)
	}
	if s := string(rc.Schema()); !strings.Contains(s, "Maximum 300.") {
		t.Fatalf("default schema does not say Maximum 300: %s", s)
	}
}

// TestGitDiffCapIgnoresCommandOutputKiB pins amendment 115 (3): git_diff keeps its
// own fixed cap, so tools.command_output_kib must not reach it. GitDiff takes no
// config at all, and MaxDiffBytes stays the 200 KB it was.
func TestGitDiffCapIgnoresCommandOutputKiB(t *testing.T) {
	if MaxDiffBytes != 200<<10 {
		t.Fatalf("MaxDiffBytes = %d, want 200 KiB", MaxDiffBytes)
	}
}
