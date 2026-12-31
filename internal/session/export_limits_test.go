package session

// Tests 31, 32, 39 and 42 of the session export design: the whole document read by
// the Markdown checker, the size limits, determinism, and the fuzz target.

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
)

// mdFixedHeadings are the headings the writer produces.
var mdFixedHeadings = map[string]bool{
	"# Kirsch session export": true, "## Commits": true,
}

// mdFixedWords is what a bullet's remainder may hold outside a code span: letters,
// digits, spaces and the punctuation the writer's own words use. A "|", ">", "<",
// "*", "!", "\\", "~", "{" or a backtick is not on the list, so data that got out of
// its span or fence shows up here.
var mdFixedWords = regexp.MustCompile(`^[A-Za-z0-9 .,:;()/#$%'+=_\-\[\]]*$`)

// docSkeleton reports whether a line, with its code spans masked, is one of the real
// document's fixed lines: blank, the note, a fixed heading, a "None." or "No final
// report" line, or a bullet whose words are fixed words and masked spans.
func docSkeleton(masked string) bool {
	switch {
	case masked == "", masked == exportNote, masked == "None.", mdFixedHeadings[masked]:
		return true
	case strings.HasPrefix(masked, "No final report: the log ends "):
		return mdFixedWords.MatchString(masked)
	case strings.HasPrefix(masked, "## "), strings.HasPrefix(masked, "### "):
		for _, h := range wantHeadings {
			if masked == h {
				return true
			}
		}
		return false
	case strings.HasPrefix(masked, "- "):
		return mdFixedWords.MatchString(masked[2:])
	}
	return false
}

// TestExportWholeDocumentMarkdown (test 31, on the whole document): the checker reads
// every golden document and the hostile one, and finds nothing. Control: the same
// documents with a line a naive writer would produce (a raw value in a bullet, a raw
// heading, a link, an unclosed fence) fail the checker.
func TestExportWholeDocumentMarkdown(t *testing.T) {
	for _, f := range exFixtures() {
		t.Run(f.name, func(t *testing.T) {
			doc, err := exportFixture(t, f)
			if err != nil {
				t.Fatal(err)
			}
			if bad := checkMarkdownWith(doc, -1, docSkeleton); len(bad) > 0 {
				t.Fatalf("the checker found %d problems; first: %s", len(bad), bad[0])
			}
			for name, mut := range map[string]string{
				"a raw value in a bullet": doc + "- Final report: > quote | pipe from data\n",
				"a raw heading":           doc + "\n## Injected\n",
				"a link":                  doc + "- see [here](http://example.invalid)\n",
				"an unclosed fence":       doc + "```text\nstill open\n",
				"a table row":             doc + "| a | b |\n",
				"html in a bullet":        doc + "- <b>bold</b>\n",
			} {
				if len(checkMarkdownWith(mut, -1, docSkeleton)) == 0 {
					t.Errorf("control: the checker passed a document with %s", name)
				}
			}
		})
	}
}

// exCapLog returns a log with n entries of one kind, for the cap tests.
func exCapLog(t *testing.T, kind string, n int) string {
	t.Helper()
	return exStoreDoc(t, nil, func(s *Store) {
		s.RecordTurnStarted(1)
		s.Record(agent.RecordAppend, userText("go"))
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("c%d", i)
			switch kind {
			case "searches":
				fxCall(s, id, "search_code", fmt.Sprintf(`{"query":"q%d"}`, i))
				fxResult(s, id, true, "x")
			case "commands":
				fxCall(s, id, "run_command", fmt.Sprintf(`{"argv":["echo","%d"],"cwd":"."}`, i))
				fxResult(s, id, true, "x")
			case "patches":
				fxCall(s, id, "apply_patch", fmt.Sprintf(`{"diff":%q,"description":"d"}`, exPatchDiff(fmt.Sprintf("l%d", i))))
				fxResult(s, id, true, "patch applied")
			case "events":
				s.RecordHookRan(fmt.Sprintf("h%d", i), "post_tool", "project", 0, 1, "")
			}
		}
		s.RecordTurnCompleted("success")
	})
}

// TestExportSizeLimits (test 32): each cap acts with its marker and is quiet one
// under; the document limit refuses with no text; the diff budget is spent with a
// note; the sum of the caps leaves at least 1 MiB under the limit; and a hostile log
// that reaches every cap exports under 16 MiB with no refusal. Controls: the same
// hostile log is refused when the limit is lowered; the diff budget at its default
// gives no spent note for a small diff.
func TestExportSizeLimits(t *testing.T) {
	// The caps of design 2.3, pinned as numbers: the tests below read the constants,
	// so a changed cap must be a changed number here too.
	for name, c := range map[string][2]int{
		"files read": {maxFilesRead, 500}, "searches": {maxSearches, 200}, "patches": {maxPatches, 200},
		"commands": {maxCommands, 200}, "events": {maxEvents, 200}, "models": {maxModelBullets, 100},
		"fallback groups": {maxFallbackGroups, 100}, "cost segments": {maxCostSegments, 100},
		"other tools": {maxOtherTools, 100}, "patch paths": {maxPatchPaths, 10}, "patch path bytes": {maxPatchPathBytes, 512},
		"span": {maxSpanBytes, 1 << 10}, "task": {maxTaskBytes, 8 << 10}, "report": {maxReportBytes, 32 << 10},
		"diff budget": {diffBudgetBytes, 6 << 20}, "diff bytes": {maxDiffBytes, 256 << 10}, "read cap": {maxRedactBytes, 1 << 20},
	} {
		if c[0] != c[1] {
			t.Errorf("cap %s is %d, the design says %d", name, c[0], c[1])
		}
	}
	for _, tc := range []struct {
		kind  string
		limit int
		label string
	}{
		{"searches", maxSearches, "Searches"},
		{"commands", maxCommands, "Commands"},
		{"patches", maxPatches, "Patches"},
		{"events", maxEvents, "Session events"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			exMustNotContain(t, exCapLog(t, tc.kind, tc.limit), "Cap reached")
			doc := exCapLog(t, tc.kind, tc.limit+3)
			exMustContain(t, doc, fmt.Sprintf("Cap reached, %s: %d of %d shown", tc.label, tc.limit, tc.limit+3))
		})
	}

	// The sum of the caps, with each entry's worst case, leaves 1 MiB of the 16.
	sum := maxFilesRead*(maxSpanBytes+200) +
		maxSearches*(2*maxSpanBytes+200) +
		maxPatches*(maxPatchPaths*(2*maxPatchPathBytes+64)+maxSpanBytes+400) +
		maxCommands*(3*maxSpanBytes+8<<10+1000) +
		maxEvents*(4*maxSpanBytes+300) +
		maxModelBullets*(2*maxSpanBytes+300) +
		maxFallbackGroups*(3*maxSpanBytes+300) +
		maxCostSegments*(2*maxSpanBytes+300) +
		maxOtherTools*(maxSpanBytes+200) +
		diffBudgetBytes + maxTaskBytes + maxReportBytes
	if limit := 16<<20 - 1<<20; sum > limit {
		t.Errorf("the sum of the caps is %d bytes, over %d (16 MiB less 1 MiB)", sum, limit)
	}

	// A lowered document limit refuses with no text; the default does not.
	small := strings.Join(exTurn(t, 1, "go"), "")
	path := exWrite(t, t.TempDir(), exID(1), small)
	old := maxDocumentBytes
	maxDocumentBytes = 100
	doc, err := Export(path, ExportOptions{})
	maxDocumentBytes = old
	if !errors.Is(err, ErrDocumentTooLarge) || doc != "" {
		t.Errorf("a lowered limit gave %d bytes and error %v, want ErrDocumentTooLarge and no text", len(doc), err)
	}
	if _, err := Export(path, ExportOptions{}); err != nil {
		t.Errorf("the default limit refused a small document: %v", err)
	}

	// The diff budget: proposals whose diffs are over the (lowered) budget are not
	// shown, with a note. Control: at the default budget the same log shows them all.
	big := func() string {
		var lines []string
		lines = append(lines, exRec(t, "turn.started", "turn", 1), exRec(t, "user.message", "content", "go"))
		for i := 1; i <= 5; i++ {
			var b strings.Builder
			b.WriteString("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,100 @@\n one\n")
			for j := 0; j < 100; j++ {
				fmt.Fprintf(&b, "+line %d of proposal %d padded %s\n", j, i, strings.Repeat("p", 250))
			}
			id := fmt.Sprintf("q%d", i)
			lines = append(lines, exApplyPatchCall(t, id, b.String(), "d"), exProposalLine(t, i, id, "d", b.String(), "a.go"),
				exResult(t, id, true, fmt.Sprintf("patch proposed (#%d, not applied): 1 file", i)))
		}
		return strings.Join(lines, "")
	}()
	p := exWrite(t, t.TempDir(), exID(1), big)
	oldBudget := diffBudgetLimit
	diffBudgetLimit = 20 << 10
	spent, err := Export(p, ExportOptions{})
	diffBudgetLimit = oldBudget
	if err != nil {
		t.Fatal(err)
	}
	// A diff is cut to what is left of the budget, down to its first line.
	exMustContain(t, spent, "the first line was cut")
	whole, err := Export(p, ExportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	exMustNotContain(t, whole, "the first line was cut")

	// The hostile log that reaches every cap.
	hostileLog := func() string {
		var lines []string
		lines = append(lines, exRec(t, "turn.started", "turn", 1), exRec(t, "user.message", "content", strings.Repeat("task ", 4000)))
		var calls []map[string]any
		add := func(i int, tool string, in map[string]any) {
			calls = append(calls, map[string]any{"id": fmt.Sprintf("h%d", len(calls)), "tool": tool, "input": in})
		}
		kib := func(tag string, i int) string { return fmt.Sprintf("%s%d-", tag, i) + strings.Repeat("d", 1000) }
		for i := 0; i < maxFilesRead+5; i++ {
			add(i, "read_file", map[string]any{"path": kib("f", i)})
		}
		for i := 0; i < maxSearches+5; i++ {
			add(i, "search_code", map[string]any{"query": kib("q", i), "glob": kib("g", i)})
		}
		for i := 0; i < maxPatches+5; i++ {
			var d strings.Builder
			// 11 renames (one over maxPatchPaths) with paths a little over the 512-byte
			// path cut: the longest entry the document can be made to write.
			for r := 0; r < maxPatchPaths+1; r++ {
				old := fmt.Sprintf("old%d-%d-", i, r) + strings.Repeat("d", 520)
				nw := fmt.Sprintf("new%d-%d-", i, r) + strings.Repeat("d", 520)
				fmt.Fprintf(&d, "diff --git a/%s b/%s\nsimilarity index 100%%\nrename from %s\nrename to %s\n", old, nw, old, nw)
			}
			add(i, "apply_patch", map[string]any{"diff": d.String(), "description": kib("d", i)})
		}
		for i := 0; i < maxCommands+5; i++ {
			add(i, "run_command", map[string]any{"argv": []string{"echo", kib("a", i)}, "cwd": kib("w", i)})
		}
		lines = append(lines, exRec(t, "assistant.message", "tool_calls", calls))
		for i, c := range calls {
			out := ""
			if c["tool"] == "run_command" {
				out = strings.Repeat(strings.Repeat("世", 240)+"\n", 60)
			}
			lines = append(lines, exRec(t, "tool.completed", "id", c["id"], "ok", true, "content", out+fmt.Sprint(i), "truncated", false))
		}
		for i := 0; i < maxEvents+5; i++ {
			lines = append(lines, exRec(t, "hook_ran", "name", kib("n", i), "event", kib("e", i), "source", kib("s", i), "exit_code", 1, "duration_ms", 1, "error", kib("x", i)))
		}
		lines = append(lines, exRec(t, "turn.completed", "status", "success"))
		return strings.Join(lines, "")
	}()
	hp := exWrite(t, t.TempDir(), exID(1), hostileLog)
	hdoc, err := Export(hp, ExportOptions{})
	if err != nil {
		t.Fatalf("the hostile log that hits every cap was refused: %v", err)
	}
	if len(hdoc) > 15<<20 {
		t.Errorf("the worst-case document is %d bytes, over 15 MiB", len(hdoc))
	}
	for _, label := range []string{"Files read", "Searches", "Patches", "Commands", "Session events"} {
		exMustContain(t, hdoc, "Cap reached, "+label+":")
	}
	// The control for the document limit is the lowered-limit refusal above: the
	// same check that let this document through refuses a small one at 100 bytes.
	t.Logf("worst-case document: %d bytes", len(hdoc))
}

// TestExportDeterministic (test 39): the document is a function of the file and the
// options. 50 runs are byte-equal; so are runs under two time zones, two GOMAXPROCS
// values and two working directories; it ends in exactly one newline and has no CR.
// Control: a different option (OmitOutput) gives a different document.
func TestExportDeterministic(t *testing.T) {
	f := exFixtures()[0]
	first, err := exportFixture(t, f)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		got, err := exportFixture(t, f)
		if err != nil || got != first {
			t.Fatalf("run %d differs (error %v)", i, err)
		}
	}
	for _, tz := range []string{"UTC", "Pacific/Auckland"} {
		t.Setenv("TZ", tz)
		if got, _ := exportFixture(t, f); got != first {
			t.Errorf("the document differs under TZ=%s", tz)
		}
	}
	prev := runtime.GOMAXPROCS(1)
	for _, n := range []int{1, 8} {
		runtime.GOMAXPROCS(n)
		if got, _ := exportFixture(t, f); got != first {
			t.Errorf("the document differs under GOMAXPROCS=%d", n)
		}
	}
	runtime.GOMAXPROCS(prev)
	t.Run("two working directories", func(t *testing.T) {
		t.Chdir(t.TempDir())
		a, _ := exportFixture(t, f)
		t.Chdir(os.TempDir())
		b, _ := exportFixture(t, f)
		if a != first || b != first {
			t.Error("the document differs by working directory")
		}
	})
	if !strings.HasSuffix(first, "\n") || strings.HasSuffix(first, "\n\n") || strings.Contains(first, "\r") {
		t.Error("the document must end in exactly one newline and hold no CR")
	}
	o := f.options()
	o.OmitOutput = true
	data, _ := os.ReadFile(fixturePath(f.id, sessionFileExt))
	other, err := Export(exWrite(t, t.TempDir(), f.id, string(data)), o)
	if err != nil || other == first {
		t.Error("control: a different option gave the same document")
	}
}

// FuzzExport (test 42): for any bytes the scan accepts, the render does not panic,
// is deterministic, ends in one newline and passes the Markdown checker; a refusal
// is an ErrDocumentTooLarge or none.
func FuzzExport(f *testing.F) {
	for _, fx := range exFixtures() {
		if data, err := os.ReadFile(fixturePath(fx.id, sessionFileExt)); err == nil {
			f.Add(data)
		}
	}
	f.Add([]byte(""))
	f.Add([]byte("{\"v\":1,\"type\":\"user.message\",\"content\":\"x\"}\n"))
	f.Add([]byte("{\"v\":1,\"type\":\"user.message\",\"content\":\"q\"}\n{\"v\":1,\"type\":\"assistant.message\",\"content\":\"x\"}\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		sc, err := scanBytes(data)
		if err != nil {
			return
		}
		doc, err := renderExport(exID(1), sc, ExportOptions{Version: "0.0.0-fuzz"})
		if err != nil {
			if !errors.Is(err, ErrDocumentTooLarge) {
				t.Fatalf("render error: %v", err)
			}
			return
		}
		again, _ := renderExport(exID(1), sc, ExportOptions{Version: "0.0.0-fuzz"})
		if again != doc {
			t.Fatal("the render is not deterministic")
		}
		if !strings.HasSuffix(doc, "\n") || strings.HasSuffix(doc, "\n\n") || strings.Contains(doc, "\r") {
			t.Fatal("bad line endings")
		}
		if bad := checkMarkdownWith(doc, -1, docSkeleton); len(bad) > 0 {
			t.Fatalf("the checker found a problem: %s", bad[0])
		}
	})
}
