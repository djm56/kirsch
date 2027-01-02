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
// note; the sum of the caps, the Commits section's included (step 5e), leaves at
// least 1 MiB under the limit; a hostile log that reaches every cap, the Final
// report's and the Commits section's included, exports under 16 MiB with no
// refusal; and a second log that passes 16 MiB only because the diff budget was
// removed through its seam is refused with no text (design 2.3, test 32). Controls:
// a small document is refused when the limit is lowered and not at the default;
// the second log exports at the default caps; with the budget removed and the
// limit raised too, the second log exports and its document is over 16 MiB, so the
// refusal was the document limit's; the diff budget at its default gives no spent
// note for a small diff.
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
		"commits": {maxCommits, 100}, "commit files each": {maxCommitFilesEach, 200}, "commit file names": {maxCommitFileNames, 500},
		"commit subject runes": {maxCommitSubjectShownRunes, 200},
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

	// The sum of the caps, with each entry's worst case, leaves 1 MiB of the 16. A
	// span is at most maxSpanBytes plus its cut marker and delimiters, which the
	// 200 bytes of fixed words per entry cover. Review 4c-2 W4 corrected the count of
	// spans: a fallback group writes four (from, to, model, reason), and the Summary
	// and the Models section each write the agent profile (two spans), the worktree
	// (three spans and a cut base) and the unknown record types (32 of 64 bytes).
	// Step 5e added the Commits section: per commit a bullet with the id span and a
	// subject of 200 runes (at most 800 bytes, its "..." and delimiters, inside one
	// maxSpanBytes) and the files bullet's own words, and per listed name one span
	// of maxSpanBytes with its cut marker, delimiters and separator.
	sum := maxFilesRead*(maxSpanBytes+200) +
		maxCommits*(maxSpanBytes+400) + maxCommitFileNames*(maxSpanBytes+64) +
		maxSearches*(2*maxSpanBytes+200) +
		maxPatches*(maxPatchPaths*(2*maxPatchPathBytes+64)+maxSpanBytes+400) +
		maxCommands*(3*maxSpanBytes+8<<10+1000) +
		maxEvents*(4*maxSpanBytes+300) +
		maxModelBullets*(2*maxSpanBytes+300) +
		maxFallbackGroups*(4*maxSpanBytes+300) +
		maxCostSegments*(2*maxSpanBytes+300) +
		maxOtherTools*(maxSpanBytes+200) +
		2*(2*maxSpanBytes+100) + (3*maxSpanBytes + 300) + maxUnknownTypesListed*(maxUnknownTypeNameBytes+100) +
		diffBudgetBytes + maxTaskBytes + maxReportBytes
	if limit := 16<<20 - 1<<20; sum > limit {
		t.Errorf("the sum of the caps is %d bytes, over %d (16 MiB less 1 MiB)", sum, limit)
	}
	t.Logf("sum of the caps: %d bytes, %d under 16 MiB", sum, 16<<20-sum)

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
		// Six diffs: a cut that falls inside the first line takes the last of the
		// budget, so the one after it finds the budget spent.
		for i := 1; i <= 6; i++ {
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
	// The later diffs find the budget spent and show the replacement line, which says
	// so, and Export notes counts them (review 4c-2 W4).
	exMustContain(t, spent, "[diff not shown: the 6 MiB diff budget of this export is spent;",
		"Proposal diffs not shown because the diff budget was spent: ")
	whole, err := Export(p, ExportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	exMustNotContain(t, whole, "the first line was cut", "diff budget of this export is spent", "diff budget was spent")

	// The hostile log that reaches every cap.
	hostileLog := func() string {
		var lines []string
		lines = append(lines, exRec(t, "turn.started", "turn", 1), exRec(t, "user.message", "content", strings.Repeat("task ", 4000)))
		var calls []map[string]any
		add := func(i int, tool string, in map[string]any) {
			calls = append(calls, map[string]any{"id": fmt.Sprintf("h%d", len(calls)), "tool": tool, "input": in})
		}
		// kib is a distinct untrusted field made of the longest backtick runs the
		// cleaning leaves: runs of 12 (shortened to 8) a letter apart, so the cleaned
		// text is 9 bytes for each 13 it came from and the span cap of 1 KiB acts on
		// it (review 4c-2 W4: every untrusted field, not plain letters).
		kib := func(tag string, i int) string {
			return fmt.Sprintf("%s%d-", tag, i) + strings.Repeat(strings.Repeat("`", 12)+"x", 200)
		}
		for i := 0; i < maxFilesRead+5; i++ {
			add(i, "read_file", map[string]any{"path": kib("f", i)})
		}
		for i := 0; i < maxSearches+5; i++ {
			add(i, "search_code", map[string]any{"query": kib("q", i), "glob": kib("g", i)})
		}
		// 100 distinct unlisted tool names of 1 KiB and more (maxOtherTools).
		for i := 0; i < maxOtherTools+5; i++ {
			add(i, kib("tool", i), map[string]any{})
		}
		// The proposals come first among the patches: a Proposed entry is written
		// before an Outcome unknown one, and the cap of 200 patches would otherwise
		// leave them out. Their diffs of about 250 KiB spend the 6 MiB budget.
		proposals := 30
		proposalBody := func(i int) string {
			var b strings.Builder
			b.WriteString("diff --git a/p b/p\n--- a/p\n+++ b/p\n@@ -1 +1,9999 @@\n one\n")
			for j := 0; b.Len() < 250<<10; j++ {
				fmt.Fprintf(&b, "+%d %d %s%s\n", i, j, strings.Repeat("`", 12), strings.Repeat("p", 200))
			}
			return b.String()
		}
		var proposalLines []string
		proposalResults := make(map[string]string)
		for i := 0; i < proposals; i++ {
			id := fmt.Sprintf("h%d", len(calls))
			proposalResults[id] = fmt.Sprintf("patch proposed (#%d, not applied): %d files", i+1, maxPatchPaths+1)
			add(i, "apply_patch", map[string]any{"diff": "diff --git a/a b/a\n", "description": kib("d", i)})
			p := Proposal{N: i + 1, Call: id, Description: kib("d", i), Added: 1, Removed: 0, Diff: proposalBody(i)}
			for r := 0; r < maxPatchPaths+1; r++ {
				p.Paths = append(p.Paths, fmt.Sprintf("new%d-%d-", i, r)+strings.Repeat("d", 520))
				p.Ops = append(p.Ops, "rename")
				p.OldPaths = append(p.OldPaths, fmt.Sprintf("old%d-%d-", i, r)+strings.Repeat("d", 520))
				p.AfterSHA256 = append(p.AfterSHA256, sumHex(fmt.Sprintf("after %d %d", i, r)))
			}
			p.DiffBytes, p.DiffSHA256 = len(p.Diff), sumHex(p.Diff)
			line, err := marshalProposalLine(p)
			if err != nil {
				t.Fatal(err)
			}
			proposalLines = append(proposalLines, string(line))
		}
		for i := 0; i < maxPatches+5-proposals; i++ {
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
			content := out + fmt.Sprint(i)
			if r, ok := proposalResults[c["id"].(string)]; ok {
				content = r // the result that makes a patch Proposed
			}
			lines = append(lines, exRec(t, "tool.completed", "id", c["id"], "ok", true, "content", content, "truncated", false))
		}
		// The last assistant message has text and no tool call, and no user message
		// follows it, so the Final report is written: made of the longest backtick
		// runs the cleaning leaves, and over its 32 KiB cap once cleaned (review
		// 4c-2f W-b).
		lines = append(lines, exRec(t, "assistant.message", "content", strings.Repeat(strings.Repeat("`", 12)+"r", 6000)))
		lines = append(lines, proposalLines...)
		for i := 0; i < maxEvents+5; i++ {
			lines = append(lines, exRec(t, "hook_ran", "name", kib("n", i), "event", kib("e", i), "source", kib("s", i), "exit_code", 1, "duration_ms", 1, "error", kib("x", i)))
		}
		// 100 distinct model_changed lines (each followed by a usage line, so each
		// opens a Cost segment) and 100 distinct fallback groups, all of 1 KiB names.
		for i := 0; i < maxModelBullets+5; i++ {
			lines = append(lines, exRec(t, "model_changed", "endpoint", kib("ep", i), "model", kib("m", i)),
				exRec(t, "usage", "input_tokens", 1, "output_tokens", 1, "cache_read", 0, "cache_write", 0, "compaction", false))
		}
		for i := 0; i < maxFallbackGroups+5; i++ {
			lines = append(lines, exRec(t, "fallback_used", "from", kib("from", i), "to", kib("to", i), "model", kib("fm", i), "reason", kib("r", i), "ok", true))
		}
		// The agent profile and the worktree, which the Summary and Models write, and
		// unknown record types with long names.
		lines = append(lines, exRec(t, "agent_changed", "name", kib("agent", 0), "source", kib("src", 0)),
			exRec(t, "worktree", "name", kib("wt", 0), "path", worktreePathPrefix+strings.Repeat("w", 1500),
				"branch", kib("br", 0), "base", strings.Repeat("a", 40)))
		for i := 0; i < maxUnknownTypesListed+8; i++ {
			lines = append(lines, exRec(t, kib("type", i)))
		}
		// Commit lines past the commit cap, with subjects and names made of the longest
		// backtick runs; the first three hold more names than one commit lists, so both
		// the per-commit cap and the section's name budget act (step 5e).
		for i := 0; i < maxCommits+5; i++ {
			files := []string{kib("cf", i)}
			if i < 3 {
				files = nil
				for r := 0; r < maxCommitFilesEach+1; r++ {
					files = append(files, kib(fmt.Sprintf("cf%d-", i), r))
				}
			}
			lines = append(lines, exRec(t, "commit", "turn", 1, "id", exCommitID40, "subject", kib("cs", i), "files", files))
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
	for _, label := range []string{"Files read", "Searches", "Patches", "Commands", "Session events", "Models", "Fallback groups", "Other tools", "Commits", "Commit file names"} {
		exMustContain(t, hdoc, "Cap reached, "+label+":")
	}
	// The proposals spent the diff budget, so the document says so; and the unknown
	// record types, the worktree and the agent profile are in it.
	exMustContain(t, hdoc, "[diff not shown: the 6 MiB diff budget of this export is spent;",
		"Proposal diffs not shown because the diff budget was spent: ", "- Unknown record type `", "- Worktree: `")
	// The Final report is written and cut, and so is the Task.
	exMustContain(t, hdoc, "- Final report: [longer fence: 9 backticks]", "- Final report cut to 32 KiB: 1\n", "- Task cut to 8 KiB: 1\n")
	exMustNotContain(t, hdoc, "No final report:")
	t.Logf("worst-case document: %d bytes", len(hdoc))

	// The refusal itself, on a log that passes 16 MiB only because a cap was changed
	// through a seam (design 2.3, test 32): proposals of 255 KiB each, enough to pass
	// the limit by at least 3% (below). At the default caps the diff budget holds the
	// shown diffs to 6 MiB; with the budget removed every diff is shown in full.
	//
	// Every export redacts each whole diff before the budget cuts it (design 3.3),
	// so each export of this log costs the same whatever the budget is, and under
	// -race that is tens of seconds for 67 diffs. The refusal at the real 16 MiB limit
	// therefore runs once at full size; the default-caps run and the control run
	// use the same log scaled down, with the budget and the document limit
	// lowered through the same seams, so the three checks keep their shape at a
	// fraction of the cost (CI's `go test -race -timeout 5m` was at its limit).
	seamLog := func(proposals, diffBytes int) string {
		lines := []string{exRec(t, "turn.started", "turn", 1), exRec(t, "user.message", "content", "go")}
		for i := 1; i <= proposals; i++ {
			var b strings.Builder
			b.WriteString("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,999 @@\n one\n")
			for j := 0; b.Len() < diffBytes; j++ {
				fmt.Fprintf(&b, "+line %d of proposal %d padded %s\n", j, i, strings.Repeat("p", 250))
			}
			id := fmt.Sprintf("s%d", i)
			lines = append(lines, exApplyPatchCall(t, id, exPatchDiff("x"), "d"), exProposalLine(t, i, id, "d", b.String(), "a.go"),
				exResult(t, id, true, fmt.Sprintf("patch proposed (#%d, not applied): 1 file", i)))
		}
		lines = append(lines, exRec(t, "turn.completed", "status", "success"))
		return strings.Join(lines, "")
	}
	// exportWith exports the log at path with the diff budget and the document limit
	// set through their seams, and puts both back before it returns.
	exportWith := func(path string, budget, limit int) (string, error) {
		oldBudget, oldLimit := diffBudgetLimit, maxDocumentBytes
		diffBudgetLimit, maxDocumentBytes = budget, limit
		defer func() { diffBudgetLimit, maxDocumentBytes = oldBudget, oldLimit }()
		return Export(path, ExportOptions{})
	}
	const noBudget = 1 << 40

	// Full size, once: with the budget removed, the diffs are shown in full and pass
	// the real 16 MiB limit, so the export is refused with no text.
	//
	// Two things make the document as big as the raw diffs: each diff must stay under
	// maxDiffBytes, or the per-diff cap cuts it and the shown text shrinks; and
	// redaction must not shorten the padding (these lines hold nothing a rule
	// matches). So each diff is sized a fixed 1 KiB under maxDiffBytes (the padded
	// lines overshoot the size by under 300 bytes), and the count is the smallest
	// that puts the raw total at least 3% over the limit. The check below fails
	// loudly if that margin is not there, rather than leaving the refusal to
	// depend on luck.
	const (
		fullLimit     = 16 << 20
		fullMarginPct = 3
		fullDiffBytes = maxDiffBytes - 1<<10
		fullProposals = (fullLimit*(100+fullMarginPct)/100 + fullDiffBytes - 1) / fullDiffBytes
	)
	// A variable, so the comparison is a real check and not a constant condition.
	rawTotal, wantTotal := fullProposals*fullDiffBytes, fullLimit/100*(100+fullMarginPct)
	if rawTotal < wantTotal {
		t.Fatalf("the full-size log holds %d bytes of raw diff, under the %d needed (%d%% over the %d byte limit); maxDiffBytes (%d) or redaction shortening the padding would leave the refusal unproven", rawTotal, wantTotal, fullMarginPct, fullLimit, maxDiffBytes)
	}
	t.Logf("full-size log: %d proposals of %d bytes, %d bytes of raw diff, %.1f%% over the limit", fullProposals, fullDiffBytes, rawTotal, float64(rawTotal-fullLimit)*100/fullLimit)
	fp := exWrite(t, t.TempDir(), exID(1), seamLog(fullProposals, fullDiffBytes))
	if doc, err := exportWith(fp, noBudget, fullLimit); !errors.Is(err, ErrDocumentTooLarge) || doc != "" {
		t.Errorf("with the diff budget removed, the second log gave %d bytes and error %v, want ErrDocumentTooLarge and no text", len(doc), err)
	}

	// The same three checks on a log of 6 diffs of about 64 KiB (about 384 KiB), with
	// the budget lowered to 1 KiB (the first diff's first lines use it, the next
	// diffs' first lines use up the remainder, and the last ones carry the marker)
	// and the document limit to 256 KiB, so the control and the default-caps run
	// need not redact 18 MiB twice more, nor 3 MiB as they did before.
	const (
		scaledBudget = 1 << 10
		scaledLimit  = 256 << 10
	)
	sp := exWrite(t, t.TempDir(), exID(1), seamLog(6, 64<<10))
	// At the (scaled) default caps the log exports under the limit, with the budget
	// marker on the later diffs.
	sdoc, err := exportWith(sp, scaledBudget, scaledLimit)
	if err != nil {
		t.Fatalf("the scaled second log was refused at the default caps: %v", err)
	}
	if len(sdoc) >= scaledLimit {
		t.Errorf("the scaled second log's document is %d bytes at the default caps, want under %d", len(sdoc), scaledLimit)
	}
	exMustContain(t, sdoc, "diff budget of this export is spent;")
	// With the budget removed, the document would pass the limit: refused, no text.
	if doc, err := exportWith(sp, noBudget, scaledLimit); !errors.Is(err, ErrDocumentTooLarge) || doc != "" {
		t.Errorf("with the diff budget removed, the scaled second log gave %d bytes and error %v, want ErrDocumentTooLarge and no text", len(doc), err)
	}
	// Control: with the budget removed and the limit raised, the same log exports, and
	// its document is over the scaled limit with no budget marker, so it was the
	// document limit that refused it above.
	odoc, err := exportWith(sp, noBudget, 64<<20)
	if err != nil {
		t.Fatalf("with the budget removed and the limit raised, the scaled second log was refused: %v", err)
	}
	if len(odoc) <= scaledLimit {
		t.Errorf("with the budget removed, the scaled second log's document is %d bytes, want over %d", len(odoc), scaledLimit)
	}
	exMustNotContain(t, odoc, "diff budget of this export is spent")
	t.Logf("scaled second log: %d bytes at the default caps, %d with the diff budget removed", len(sdoc), len(odoc))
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
		sc, err := scanBytes(data, redactOptions{})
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
