package session

// The fixtures and goldens of the session export (m8-d10 design sections 5 and 7,
// tests 38 and 40). Each scenario is a session log under the repository-root
// testdata/session-export/ (the root testdata/ is outside the secret scan) and
// the Markdown it exports to. The logs are built with the real Store, so a
// fixture cannot drift from what Kirsch writes (test 38); the two that the Store
// cannot write are named handWritten, each with its reason. No fixture holds a
// secret, a local path or a personal name: those are built in code in the tests
// that need them.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
)

// fixtureDir is the folder of the fixtures, from this package's folder.
// It is made absolute when the package starts, so a test that changes the working
// directory still finds it.
var fixtureDir = func() string {
	d, err := filepath.Abs(filepath.Join("..", "..", "testdata", "session-export"))
	if err != nil {
		panic(err)
	}
	return d
}()

// fixtureID returns the id-shaped name of scenario n.
func fixtureID(n int) string { return fmt.Sprintf("20261231T101500-%026d", n) }

// exFixture is one scenario.
type exFixture struct {
	name string
	id   string
	// build records the session with the real Store. For a handWritten fixture it
	// records the prefix the Store can write.
	build func(t *testing.T, s *Store)
	// handWritten, when not empty, is the reason the file cannot be built by the
	// Store alone; tail then adds the hand-written bytes after what build wrote,
	// or raw, when not nil, replaces the whole file.
	handWritten string
	tail        string
	raw         func(t *testing.T) string
	// options are the export options of the golden.
	options func() ExportOptions
}

// fixtureOptions is the option set of every golden: the version of the golden
// test, the gate not run, and a price list whose rates give exact decimals.
func fixtureOptions() ExportOptions {
	return ExportOptions{
		Version: "0.0.0-test",
		Price: func(model string, in, out, cacheRead, cacheWrite int64) (float64, bool) {
			switch model {
			case "model-a":
				return float64(in)*0.0005 + float64(out)*0.002 + float64(cacheRead)*0.0001 + float64(cacheWrite)*0.0006, true
			case "model-b":
				return float64(in)*0.001 + float64(out)*0.004, true
			}
			return 0, false
		},
	}
}

// exFixtures lists the scenarios in a fixed order.
func exFixtures() []exFixture {
	return []exFixture{
		{name: "full", id: fixtureID(1), build: buildFullFixture, options: fixtureOptions},
		{name: "shadow", id: fixtureID(2), build: buildShadowFixture, options: fixtureOptions},
		{
			name: "torn", id: fixtureID(3), build: buildTornPrefixFixture,
			handWritten: "the Store repairs a torn tail when it opens a file (repair.go), so it never writes one; the whole-line prefix is Store-built and the cut tail is hand-written",
			tail:        `{"v":1,"type":"assistant.message","content":"the reply was cut mid`,
			options:     fixtureOptions,
		},
		{name: "minimal", id: fixtureID(4), build: buildMinimalFixture, options: fixtureOptions},
		{
			name: "hostile", id: fixtureID(5),
			handWritten: "raw bytes the writers clean or refuse (an escape, a NUL, a bidi override, invalid UTF-8) cannot be written by the Store",
			raw:         hostileFixtureBytes, options: fixtureOptions,
		},
		{name: "commit", id: fixtureID(6), build: buildCommitFixture, options: fixtureOptions},
	}
}

// buildCommitFixture records a turn that commits through git_commit, with the
// commit line written by the real Store.RecordCommit after the call's result, as
// the App writes it (internal/app/commit_record.go): the fixture that sends a real
// m8-d9 commit line through the export (step 5e, review 6 W1). A second commit
// line in a later turn has no file. One name holds a backslash, which the section
// shows as data. There is no secret in it; test 28 builds its secrets in code.
func buildCommitFixture(t *testing.T, s *Store) {
	s.RecordModelChanged("main", "model-a", false)
	s.RecordTurnStarted(1)
	s.Record(agent.RecordAppend, fxUser("Commit the greeting change."))
	fxCall(s, "g1", "git_commit", fxJSON(t, map[string]any{"message": "add Greet to a.go\n\nThe body is not recorded."}))
	fxResult(s, "g1", true, "committed 0123456 on main: add Greet to a.go\n")
	s.RecordCommit(1, "0123456789abcdef0123456789abcdef01234567", "add Greet to a.go\n\nThe body is not recorded.", []string{"a.go", `docs\notes.txt`})
	s.RecordUsage(agent.Usage{InputTokens: 1000, OutputTokens: 100})
	s.Record(agent.RecordAppend, fxAssistant("Committed a.go."))
	s.RecordTurnCompleted("success")

	s.RecordTurnStarted(2)
	s.Record(agent.RecordAppend, fxUser("Make an empty commit."))
	fxCall(s, "g2", "git_commit", fxJSON(t, map[string]any{"message": "mark the release"}))
	fxResult(s, "g2", true, "committed 89abcde on main: mark the release\n")
	s.RecordCommit(2, strings.Repeat("89abcdef", 8), "mark the release", nil)
	s.Record(agent.RecordAppend, fxAssistant("Done."))
	s.RecordTurnCompleted("success")
}

// mustJSON marshals v, failing the test on an error.
func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fxAssistant returns an assistant text message.
func fxAssistant(text string) agent.Message { return assistantText(text) }

// fxUser returns a user message of text.
func fxUser(text string) agent.Message { return userText(text) }

// fxCall records an assistant message that makes one call, and returns nothing.
func fxCall(s *Store, id, tool string, input string) {
	s.Record(agent.RecordAppend, assistantToolCall(id, tool, input))
}

// fxResult records the result of the call id.
func fxResult(s *Store, id string, ok bool, content string) {
	s.Record(agent.RecordAppend, userToolResult(id, "", ok, content))
}

// fxJSON marshals v as a JSON string for a tool input.
func fxJSON(t *testing.T, v any) string {
	t.Helper()
	return mustJSON(t, v)
}

// sumHex returns the SHA-256 of s as 64 lowercase hex digits.
func sumHex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// fxLines returns n lines "<prefix> 1" ... "<prefix> n" joined by newlines.
func fxLines(prefix string, n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "%s %d\n", prefix, i)
	}
	return b.String()
}

// buildFullFixture records a session that uses every section: a task, two models, a
// fallback, reads, searches, an applied, a rejected and a failed patch, commands
// with a long output, a nudge, an undo, a hook, a grant, a compaction, usage and a
// final report.
func buildFullFixture(t *testing.T, s *Store) {
	s.RecordAgentChanged("build", "built-in")
	s.RecordModelChanged("main", "model-a", false)
	s.RecordWorktree(WorktreeRecord{
		Name: "feature-x", Path: ".kirsch/worktrees/feature-x", Branch: "kirsch/feature-x",
		Base: strings.Repeat("0123456789abcdef", 2) + "01234567", Created: true,
	})

	s.RecordTurnStarted(1)
	s.Record(agent.RecordAppend, fxUser("Add a greeting function to a.go and run the tests."))
	s.Record(agent.RecordAppend, assistantThinking("private reasoning that is never exported"))

	fxCall(s, "r1", "read_file", fxJSON(t, map[string]any{"path": "a.go"}))
	fxResult(s, "r1", true, "package a\n\nfunc One() {}\n")
	fxCall(s, "r2", "read_file", fxJSON(t, map[string]any{"path": "a.go"}))
	fxResult(s, "r2", true, "package a\n")
	fxCall(s, "r3", "read_file", fxJSON(t, map[string]any{"path": "internal/b/b.go"}))
	fxResult(s, "r3", true, "package b\n")
	fxCall(s, "r4", "read_file", fxJSON(t, map[string]any{"path": "missing.go"}))
	fxResult(s, "r4", false, "file_not_found: missing.go")
	fxCall(s, "s1", "search_code", fxJSON(t, map[string]any{"query": "func One", "glob": "**/*.go"}))
	fxResult(s, "s1", true, "a.go:3:func One() {}\n")
	fxCall(s, "s2", "search_code", fxJSON(t, map[string]any{"query": "Greet[A-Z]+", "regex": true}))
	fxResult(s, "s2", true, "no matches")
	fxCall(s, "l1", "list_files", fxJSON(t, map[string]any{"path": "."}))
	fxResult(s, "l1", true, "a.go\nb.go\n")

	appliedDiff := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,5 @@\n package a\n \n func One() {}\n+\n+func Greet() string { return \"hello\" }\n"
	fxCall(s, "p1", "apply_patch", fxJSON(t, map[string]any{"diff": appliedDiff, "description": "add Greet to a.go"}))
	pre := &FileState{Exists: true, Mode: "0644", Src: CheckpointSrcCopy, SHA256: sumHex("before")}
	if err := s.RecordCheckpointBefore(1, "", "", []CheckpointFile{{Path: "a.go", Pre: pre}}); err != nil {
		t.Fatalf("checkpoint before: %v", err)
	}
	if err := s.RecordCheckpointApplied(1, []CheckpointFile{{Path: "a.go", Post: &FileState{Exists: true, Mode: "0644", SHA256: sumHex("after")}}}); err != nil {
		t.Fatalf("checkpoint applied: %v", err)
	}
	fxResult(s, "p1", true, "patch applied (auto-approved by patch level files)")

	rejectedDiff := "diff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1 +1,2 @@\n package b\n+// rejected\n"
	fxCall(s, "p2", "apply_patch", fxJSON(t, map[string]any{"diff": rejectedDiff, "description": "comment in b.go"}))
	fxResult(s, "p2", false, "policy_denied: patch rejected")
	failedDiff := "diff --git a/c.go b/c.go\n--- a/c.go\n+++ b/c.go\n@@ -1 +1,2 @@\n package c\n+// failed\n"
	fxCall(s, "p3", "apply_patch", fxJSON(t, map[string]any{"diff": failedDiff, "description": "comment in c.go"}))
	fxResult(s, "p3", false, "patch_conflict: hunk 1 does not apply to c.go")

	fxCall(s, "c1", "run_command", fxJSON(t, map[string]any{"argv": []string{"go", "test", "./..."}, "cwd": "."}))
	var out strings.Builder
	out.WriteString(fxLines("ok line", 10))
	out.WriteString("a very long line " + strings.Repeat("x", 300) + "\n")
	out.WriteString("multi-byte: " + strings.Repeat("é", 300) + "\n")
	out.WriteString(fxLines("more output", 50))
	fxResult(s, "c1", true, out.String())
	fxCall(s, "c2", "run_command", fxJSON(t, map[string]any{"argv": []string{"go", "vet", "./pkg dir"}, "cwd": "sub", "timeout_seconds": 30}))
	fxResult(s, "c2", false, "command_failed: exit status 2\n\n# pkg\nvet: undefined: Greet\n")
	fxCall(s, "c3", "run_command", fxJSON(t, map[string]any{"argv": []string{"env"}, "cwd": "."}))
	fxResult(s, "c3", true, "ENVIRONMENT VALUES THAT MUST NOT APPEAR\n")
	fxCall(s, "c4", "run_command", fxJSON(t, map[string]any{"argv": []string{"sleep", "99"}, "cwd": ".", "timeout_seconds": 1}))
	fxResult(s, "c4", false, "command_timeout: command timeout after 1 seconds")

	s.RecordUsage(agent.Usage{InputTokens: 2000, OutputTokens: 500, CacheReadTokens: 1000, CacheWriteTokens: 1000})
	s.Record(agent.RecordAppend, fxAssistant("I added Greet; the vet check still fails."))
	s.RecordHookRan("fmt-check", "post_tool", "project", 0, 12, "")
	s.RecordHookRan("lint", "post_tool", "global", 1, 30, "lint failed: 2 findings")
	s.RecordScopeGranted("run_command", "go test")
	s.RecordScopesCleared()
	s.RecordCompaction(0, 1, "An earlier summary that is never exported.")
	s.RecordNudge(1, 1, []string{"go", "test", "./..."})
	s.RecordTurnCompleted("success")

	s.RecordModelChanged("main", "model-b", true)
	s.RecordFallbackUsed("main", "backup", "model-c", "rate_limited", false)
	s.RecordFallbackUsed("main", "backup", "model-c", "rate_limited", false)
	s.RecordTurnStarted(2)
	s.Record(agent.RecordAppend, fxUser("Now fix the vet error and undo nothing."))
	s.Record(agent.RecordAppend, fxAssistant("working"))
	if err := s.RecordUndo(1, true); err != nil {
		t.Fatalf("undo: %v", err)
	}
	s.RecordUsage(agent.Usage{InputTokens: 1000, OutputTokens: 250})
	s.RecordCompactionUsage(agent.Usage{InputTokens: 400, OutputTokens: 100})
	s.RecordReadOnly("lint", "post_tool", "hook lint failed")
	s.Record(agent.RecordAppend, fxAssistant("The vet error is fixed.\n\nSummary:\n- Greet added\n- vet clean"))
	s.RecordTurnCompleted("success")
}

// buildShadowFixture records a shadow run: patches proposed and never applied,
// and no command (a shadow run refuses every command).
func buildShadowFixture(t *testing.T, s *Store) {
	s.RecordModelChanged("main", "model-a", false)
	s.RecordTurnStarted(1)
	s.Record(agent.RecordAppend, fxUser("Rename old.go to new.go and add a README."))

	renameDiff := "diff --git a/old.go b/new.go\nsimilarity index 90%\nrename from old.go\nrename to new.go\n--- a/old.go\n+++ b/new.go\n@@ -1 +1 @@\n-package old\n+package new\n"
	fxProposal(t, s, 1, "p1", "rename old.go to new.go", renameDiff,
		Proposal{Paths: []string{"new.go"}, Ops: []string{"rename"}, OldPaths: []string{"old.go"}, AfterSHA256: []string{sumHex("package new\n")}, Added: 1, Removed: 1})
	fxResult(s, "p1", true, "patch proposed (#1, not applied): 1 file, +1 -1")

	readmeDiff := "diff --git a/README.md b/README.md\nnew file mode 100644\n--- /dev/null\n+++ b/README.md\n@@ -0,0 +1,2 @@\n+# Project\n+A short description.\n"
	fxProposal(t, s, 2, "p2", "add a README", readmeDiff,
		Proposal{Paths: []string{"README.md"}, Ops: []string{"create"}, OldPaths: []string{""}, AfterSHA256: []string{sumHex("# Project\nA short description.\n")}, Added: 2, Overlaps: nil})
	fxResult(s, "p2", true, "patch proposed (#2, not applied): 1 file, +2 -0")

	rejectedDiff := "diff --git a/c.go b/c.go\n--- a/c.go\n+++ b/c.go\n@@ -1 +1,2 @@\n package c\n+// rejected\n"
	fxCall(s, "p3", "apply_patch", fxJSON(t, map[string]any{"diff": rejectedDiff, "description": "comment in c.go"}))
	fxResult(s, "p3", false, "policy_denied: patch rejected")
	s.Record(agent.RecordAppend, fxAssistant("Two patches are proposed; none was applied."))
	s.RecordTurnCompleted("success")
}

// fxProposal records an assistant message with one apply_patch call and its
// patch_proposed line. p carries the paths, ops, old paths, after digests and
// counts; the rest (the number, call id, description, diff, byte count and
// digest) is filled in here.
func fxProposal(t *testing.T, s *Store, n int, call, description, diff string, p Proposal) {
	t.Helper()
	fxCall(s, call, "apply_patch", fxJSON(t, map[string]any{"diff": diff, "description": description}))
	p.N, p.Call, p.Description, p.Diff = n, call, description, diff
	p.DiffBytes, p.DiffSHA256 = len(diff), sumHex(diff)
	if err := s.RecordPatchProposed(p); err != nil {
		t.Fatalf("proposal %d: %v", n, err)
	}
}

// buildTornPrefixFixture records the whole lines of the torn scenario; the cut
// tail is added by hand (see exFixtures).
func buildTornPrefixFixture(t *testing.T, s *Store) {
	s.RecordModelChanged("main", "model-a", false)
	s.RecordTurnStarted(1)
	s.Record(agent.RecordAppend, fxUser("List the files."))
	fxCall(s, "l1", "list_files", fxJSON(t, map[string]any{"path": "."}))
	fxResult(s, "l1", true, "a.go\n")
	s.RecordUsage(agent.Usage{InputTokens: 1000, OutputTokens: 100})
}

// buildMinimalFixture records one turn with no tool.
func buildMinimalFixture(t *testing.T, s *Store) {
	s.RecordTurnStarted(1)
	s.Record(agent.RecordAppend, fxUser("Say hello."))
	s.Record(agent.RecordAppend, fxAssistant("Hello."))
	s.RecordTurnCompleted("success")
}

// hostileFixtureBytes returns the hostile scenario's file: injection strings in
// every field the document shows, written as the JSON a hostile writer would
// produce (an escape, a NUL, a bidi override and a zero-width space come through
// as JSON escapes the Store would have cleaned). There is no secret in it.
func hostileFixtureBytes(t *testing.T) string {
	t.Helper()
	attack := "# heading\n- item\n> quote\n| a | b |\n---\n```\nclosing fence\n```text\n![x](http://example.invalid/p.png)\n[a](javascript:alert(1))\n</details>\n<script>alert(1)</script>\n~~~\n" +
		strings.Repeat("`", 10) + "\x1b[31mred\x1b[0m a\u202eb a\u200bb a\u2028b a\x00b\r\n"
	span := "`ticks` " + strings.Repeat("`", 12) + " <b>x</b> ![i](u) # not a heading"
	lines := []string{
		exRaw(t, "model_changed", "endpoint", span, "model", span),
		exRaw(t, "agent_changed", "name", span, "source", span),
		exRaw(t, "turn.started", "turn", 1),
		exRaw(t, "user.message", "content", attack),
		exRaw(t, "assistant.message", "content", "thinking out loud", "tool_calls", []map[string]any{
			{"id": "h1", "tool": "read_file", "input": map[string]any{"path": span}},
			{"id": "h2", "tool": "search_code", "input": map[string]any{"query": span, "glob": span, "regex": true}},
			{"id": "h3", "tool": span, "input": map[string]any{}},
			{"id": "h4", "tool": "run_command", "input": map[string]any{"argv": []string{"echo", span, ""}, "cwd": span}},
		}),
		exRaw(t, "tool.completed", "id", "h1", "ok", true, "content", "file text", "truncated", false),
		exRaw(t, "tool.completed", "id", "h2", "ok", true, "content", "hit", "truncated", false),
		exRaw(t, "tool.completed", "id", "h3", "ok", false, "content", "internal_error: x", "truncated", false),
		exRaw(t, "tool.completed", "id", "h4", "ok", true, "content", attack, "truncated", false),
		exRaw(t, "assistant.message", "tool_calls", []map[string]any{
			{"id": "h5", "tool": "apply_patch", "input": map[string]any{"diff": attack, "description": span}},
		}),
		exRaw(t, "tool.completed", "id", "h5", "ok", false, "content", "patch_conflict: "+attack, "truncated", false),
		exRaw(t, "hook_ran", "name", span, "event", span, "source", span, "exit_code", 1, "duration_ms", 3, "error", attack),
		exRaw(t, "approval.scope_granted", "action", span, "pattern", attack),
		exRaw(t, "usage", "input_tokens", 10, "output_tokens", 5, "cache_read", 0, "cache_write", 0),
		exRaw(t, "assistant.message", "content", attack),
		exRaw(t, "turn.completed", "status", "success"),
		exRaw(t, "zzz"+span, "x", 1),
		// A line with a byte that is not UTF-8, which no writer could produce.
		"{\"v\":1,\"type\":\"zzz\xff\",\"x\":1}\n",
	}
	return strings.Join(lines, "")
}

// exRaw returns one log line of the given type and fields with v:1.
func exRaw(t *testing.T, typ string, kv ...any) string {
	t.Helper()
	return exRec(t, typ, kv...)
}

// fixturePath returns the path of a committed fixture file.
func fixturePath(id, ext string) string { return filepath.Join(fixtureDir, id+ext) }

// buildFixtureBytes returns the bytes of a fixture: what the real Store writes,
// plus the hand-written tail, or the hand-written whole.
func buildFixtureBytes(t *testing.T, f exFixture) []byte {
	t.Helper()
	if f.raw != nil {
		return []byte(f.raw(t))
	}
	path := filepath.Join(t.TempDir(), f.id+sessionFileExt)
	s, err := New(path)
	if err != nil {
		t.Fatalf("%s: New: %v", f.name, err)
	}
	f.build(t, s)
	if err := s.Close(); err != nil {
		t.Fatalf("%s: Close: %v", f.name, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return append(data, f.tail...)
}

// diffGolden returns "" when got equals want, and otherwise a message naming the
// first line that differs.
func diffGolden(got, want string) string {
	if got == want {
		return ""
	}
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(g) || i < len(w); i++ {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl != wl {
			return fmt.Sprintf("line %d differs:\n got  %q\n want %q", i+1, gl, wl)
		}
	}
	return "differs"
}

// exportFixture runs Export on the committed fixture file of f.
func exportFixture(t *testing.T, f exFixture) (string, error) {
	t.Helper()
	// A copy in a temp folder, with an old modification time, so the committed
	// file is never touched and the quiet period is not the point.
	data, err := os.ReadFile(fixturePath(f.id, sessionFileExt))
	if err != nil {
		t.Fatalf("%s: %v (regenerate with KIRSCH_REGEN=1 go test ./internal/session -run TestExportRegen)", f.name, err)
	}
	p := exWrite(t, t.TempDir(), f.id, string(data))
	return Export(p, f.options())
}

// TestExportFixturesMatchWriters (test 38): each fixture built with the real Store
// equals its committed .jsonl byte for byte; the two handWritten kinds are named
// and checked as far as they can be (the torn file's whole-line prefix against the
// Store); a fixture on neither list fails. Control: a fixture edited by one byte
// fails.
func TestExportFixturesMatchWriters(t *testing.T) {
	for _, f := range exFixtures() {
		t.Run(f.name, func(t *testing.T) {
			committed, err := os.ReadFile(fixturePath(f.id, sessionFileExt))
			if err != nil {
				t.Fatalf("%v (regenerate with KIRSCH_REGEN=1 go test ./internal/session -run TestExportRegen)", err)
			}
			switch {
			case f.raw != nil:
				if f.handWritten == "" {
					t.Fatal("a fixture built by hand must say why in handWritten")
				}
				if want := f.raw(t); string(committed) != want {
					t.Fatalf("the hand-written fixture differs from its builder:\n%s", diffGolden(string(committed), want))
				}
			case f.tail != "":
				if f.handWritten == "" {
					t.Fatal("a fixture with a hand-written tail must say why in handWritten")
				}
				built := buildFixtureBytes(t, f)
				if string(committed) != string(built) {
					t.Fatalf("the fixture differs from the Store's prefix plus its tail:\n%s", diffGolden(string(committed), string(built)))
				}
				if !strings.HasPrefix(string(committed), string(built[:len(built)-len(f.tail)])) {
					t.Fatal("the whole-line prefix does not match the Store")
				}
			default:
				if f.handWritten != "" {
					t.Fatal("a Store-built fixture must not claim to be handWritten")
				}
				if built := buildFixtureBytes(t, f); string(committed) != string(built) {
					t.Fatalf("the fixture differs from what the Store writes:\n%s", diffGolden(string(committed), string(built)))
				}
			}

			// Control: one byte changed is seen.
			if len(committed) == 0 {
				t.Fatal("empty fixture")
			}
			edited := append([]byte(nil), committed...)
			edited[len(edited)/2] ^= 0x01
			if string(edited) == string(committed) {
				t.Fatal("test setup: the edit changed nothing")
			}
			if f.raw == nil && f.tail == "" {
				if built := buildFixtureBytes(t, f); string(edited) == string(built) {
					t.Fatal("control: an edited fixture equals the Store's output")
				}
			}
		})
	}
}

// TestExportGolden (test 40): each scenario's committed .jsonl exports to its
// committed .md. The test only compares. Control: diffGolden on a golden with one
// byte changed reports a difference.
func TestExportGolden(t *testing.T) {
	for _, f := range exFixtures() {
		t.Run(f.name, func(t *testing.T) {
			got, err := exportFixture(t, f)
			if err != nil {
				t.Fatalf("Export: %v", err)
			}
			want, err := os.ReadFile(fixturePath(f.id, ".md"))
			if err != nil {
				t.Fatalf("%v (regenerate with KIRSCH_REGEN=1 go test ./internal/session -run TestExportRegen)", err)
			}
			if d := diffGolden(got, string(want)); d != "" {
				t.Fatalf("the export differs from its golden:\n%s", d)
			}
			// Control: a golden with one byte changed is reported.
			edited := []byte(got)
			edited[len(edited)/2] ^= 0x01
			if diffGolden(got, string(edited)) == "" {
				t.Fatal("control: diffGolden did not see a changed byte")
			}
		})
	}
}

// TestExportRegen rewrites the committed fixtures and goldens. It is skipped unless
// KIRSCH_REGEN is set, as internal/tui's regeneration test is; CI does not set it,
// and scripts/ci.sh fails when a golden moved or is untracked.
func TestExportRegen(t *testing.T) {
	if os.Getenv("KIRSCH_REGEN") == "" {
		t.Skip("set KIRSCH_REGEN=1 to rewrite testdata/session-export")
	}
	if err := os.MkdirAll(fixtureDir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, f := range exFixtures() {
		data := buildFixtureBytes(t, f)
		if err := os.WriteFile(fixturePath(f.id, sessionFileExt), data, 0o600); err != nil {
			t.Fatal(err)
		}
		doc, err := exportFixture(t, f)
		if err != nil {
			t.Fatalf("%s: Export: %v", f.name, err)
		}
		if err := os.WriteFile(fixturePath(f.id, ".md"), []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
