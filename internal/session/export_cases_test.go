package session

// More tests for the document half of the session export (design section 7, tests
// 22 to 27, the deferred items WD, W3 and S3, and the scan's UserAfterReply flag).
// Secret-looking text is built in code from fragments, never written as one literal.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
)

// exStoreDoc records a session with the real Store and exports it, so a test about
// the document does not depend on a hand-written line format.
func exStoreDoc(t *testing.T, opts *ExportOptions, build func(s *Store)) string {
	t.Helper()
	path := exWrite(t, t.TempDir(), exID(1), "")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	build(s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	o := ExportOptions{Version: "0.0.0-test"}
	if opts != nil {
		o = *opts
	}
	doc, err := Export(path, o)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	return doc
}

// exSecretAssignment returns a line that rule 3 redacts, built from fragments.
func exSecretAssignment() string {
	return "pass" + "word=" + "Zq9xL4" + "mNpR7vT2"
}

// TestExportFilesAndSearches (test 22): reads are listed once with a count, a failed
// read is counted and not listed, searches show the query, glob and regex flag, a
// tool with no section of its own is counted, and the 500-file cap acts with its
// marker. Control: 500 files give no cap marker.
func TestExportFilesAndSearches(t *testing.T) {
	doc := exStoreDoc(t, nil, func(s *Store) {
		s.RecordTurnStarted(1)
		s.Record(agent.RecordAppend, userText("look around"))
		for i, p := range []string{"a.go", "a.go", "b.go"} {
			id := fmt.Sprintf("r%d", i)
			fxCall(s, id, "read_file", fmt.Sprintf(`{"path":%q}`, p))
			fxResult(s, id, true, "FILE-CONTENT-CANARY")
		}
		fxCall(s, "r9", "read_file", `{"path":"gone.go"}`)
		fxResult(s, "r9", false, "file_not_found: gone.go")
		fxCall(s, "s1", "search_code", `{"query":"Foo","glob":"*.go","regex":true}`)
		fxResult(s, "s1", true, "SEARCH-HIT-CANARY")
		fxCall(s, "x1", "list_files", `{"path":"."}`)
		fxResult(s, "x1", true, "LISTING-CANARY")
		s.RecordTurnCompleted("success")
	})
	exMustContain(t, doc,
		"- `a.go` (read 2 times)", "- `b.go`\n", "- 1 read_file calls failed (not listed)",
		"query `Foo`, regex, glob `*.go`, ok", "- Other tool `list_files`: ok 1, failed 0")
	exMustNotContain(t, doc, "FILE-CONTENT-CANARY", "SEARCH-HIT-CANARY", "LISTING-CANARY", "gone.go")

	many := func(n int) string {
		return exStoreDoc(t, nil, func(s *Store) {
			s.RecordTurnStarted(1)
			s.Record(agent.RecordAppend, userText("read"))
			for i := 0; i < n; i++ {
				id := fmt.Sprintf("r%d", i)
				fxCall(s, id, "read_file", fmt.Sprintf(`{"path":"f%04d.go"}`, i))
				fxResult(s, id, true, "x")
			}
			s.RecordTurnCompleted("success")
		})
	}
	exMustNotContain(t, many(maxFilesRead), "Cap reached", "more not shown")
	capped := many(maxFilesRead + 3)
	exMustContain(t, capped, "- 3 more not shown", "Cap reached, Files read: 500 of 503 shown")
	exMustNotContain(t, capped, "f0500.go")
}

// TestExportNeverShown (test 23): text the design says is never shown does not
// reach the document: thinking, a compaction's summary, tool results of reads and
// searches, and the user's later prompts. Control: the first prompt and the final
// report are shown.
func TestExportNeverShown(t *testing.T) {
	doc := exStoreDoc(t, nil, func(s *Store) {
		s.RecordTurnStarted(1)
		s.Record(agent.RecordAppend, userText("FIRST-PROMPT-VISIBLE"))
		s.Record(agent.RecordAppend, assistantThinking("THINKING-CANARY"))
		fxCall(s, "r1", "read_file", `{"path":"a.go"}`)
		fxResult(s, "r1", true, "READ-RESULT-CANARY")
		s.RecordCompaction(0, 1, "COMPACTION-SUMMARY-CANARY")
		s.Record(agent.RecordAppend, assistantText("an interim reply"))
		s.RecordTurnCompleted("success")
		s.RecordTurnStarted(2)
		s.Record(agent.RecordAppend, userText("LATER-PROMPT-CANARY"))
		s.Record(agent.RecordAppend, assistantText("FINAL-REPORT-VISIBLE"))
		s.RecordTurnCompleted("success")
	})
	exMustContain(t, doc, "FIRST-PROMPT-VISIBLE", "FINAL-REPORT-VISIBLE", "- Later prompts: 1")
	exMustNotContain(t, doc, "THINKING-CANARY", "READ-RESULT-CANARY", "COMPACTION-SUMMARY-CANARY", "LATER-PROMPT-CANARY")
}

// TestExportModelsAndCost (test 24): the Models list, the fallback bullet, and each
// reason money is not computed, in the order of design 2.6; a priced session gives
// exact decimals. Control: the priced session has a Total line, the others none.
func TestExportModelsAndCost(t *testing.T) {
	usage := agent.Usage{InputTokens: 1000, OutputTokens: 200}
	model := func(s *Store, name string) { s.RecordModelChanged("main", name, false) }
	turn := func(s *Store) {
		s.RecordTurnStarted(1)
		s.Record(agent.RecordAppend, userText("go"))
		s.RecordUsage(usage)
		s.RecordTurnCompleted("success")
	}
	priced := fixtureOptions()
	cases := []struct {
		name  string
		opts  ExportOptions
		build func(s *Store)
		want  string
	}{
		{"priced", priced, func(s *Store) { model(s, "model-a"); turn(s) }, "Total: $0.9000"},
		{"no model calls", priced, func(s *Store) {
			model(s, "model-a")
			s.RecordTurnStarted(1)
			s.Record(agent.RecordAppend, userText("go"))
			s.RecordCompactionUsage(usage)
			s.RecordTurnCompleted("success")
		}, "Cost: not computed (the log holds no model calls)"},
		{"catalog failed", ExportOptions{CatalogFailed: true}, func(s *Store) { model(s, "model-a"); turn(s) }, "Cost: not computed (the model catalog did not load)"},
		{"no price list", ExportOptions{}, func(s *Store) { model(s, "model-a"); turn(s) }, "Cost: not computed (no price list was given)"},
		{"no model named", priced, turn, "Cost: not computed (the log names no model)"},
		{"unpriced model", priced, func(s *Store) { model(s, "model-z"); turn(s) }, "`model-z` has no per-token price"},
		{"fallback answered", priced, func(s *Store) {
			model(s, "model-a")
			s.RecordFallbackUsed("main", "backup", "model-c", "rate_limited", true)
			turn(s)
		}, "Cost: not computed (a fallback endpoint answered some calls)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := tc.opts
			opts.Version = "0.0.0-test"
			doc := exStoreDoc(t, &opts, tc.build)
			cost := exSection(t, doc, "Cost")
			exMustContain(t, cost, tc.want)
			if tc.name != "priced" && strings.Contains(cost, "Total:") {
				t.Errorf("a Total line with no price: %s", cost)
			}
		})
	}
	// The segments split at a model change.
	doc := exStoreDoc(t, &priced, func(s *Store) {
		model(s, "model-a")
		turn(s)
		model(s, "model-b")
		s.RecordUsage(usage)
	})
	exMustContain(t, doc, "`main` / `model-a`: 1 calls, input 1000, output 200, cache read 0, cache write 0, $0.9000",
		"`main` / `model-b`: 1 calls, input 1000, output 200, cache read 0, cache write 0, $1.8000", "Total: $2.7000")
}

// TestExportTurnsAndSummary (test 25): the status counts, an incomplete turn, and a
// stray turn.completed.
func TestExportTurnsAndSummary(t *testing.T) {
	doc := exStoreDoc(t, nil, func(s *Store) {
		s.RecordTurnStarted(1)
		s.Record(agent.RecordAppend, userText("one"))
		s.RecordTurnCompleted("success")
		s.RecordTurnStarted(2)
		s.Record(agent.RecordAppend, userText("two"))
		s.RecordTurnCompleted("cancelled")
		s.RecordTurnStarted(3)
		s.Record(agent.RecordAppend, userText("three"))
		s.RecordTurnCompleted("error")
		s.RecordTurnStarted(4)
		s.Record(agent.RecordAppend, userText("four"))
	})
	exMustContain(t, doc, "- Turns: 4 (success 1, cancelled 1, error 1, incomplete 1)", "- Prompts: 4")
}

// TestExportFinalReport (test 26): the last assistant message is the report when it
// has text and no call; a log that ends in a call, before a reply, or with a user
// message after the last reply says so (UserAfterReply). Control: a reply after the
// prompt is shown.
func TestExportFinalReport(t *testing.T) {
	cases := []struct {
		name  string
		build func(s *Store)
		want  string
	}{
		{"reply", func(s *Store) {
			s.RecordTurnStarted(1)
			s.Record(agent.RecordAppend, userText("q"))
			s.Record(agent.RecordAppend, assistantText("THE-ANSWER"))
			s.RecordTurnCompleted("success")
		}, "THE-ANSWER"},
		{"ends in a call", func(s *Store) {
			s.RecordTurnStarted(1)
			s.Record(agent.RecordAppend, userText("q"))
			fxCall(s, "c1", "list_files", `{"path":"."}`)
		}, "No final report: the log ends in a tool call."},
		{"no reply", func(s *Store) {
			s.RecordTurnStarted(1)
			s.Record(agent.RecordAppend, userText("q"))
		}, "No final report: the log ends before a reply."},
		{"user message after the last reply", func(s *Store) {
			s.RecordTurnStarted(1)
			s.Record(agent.RecordAppend, userText("q"))
			s.Record(agent.RecordAppend, assistantText("OLD-ANSWER"))
			s.RecordTurnCompleted("success")
			s.RecordTurnStarted(2)
			s.Record(agent.RecordAppend, userText("next"))
		}, "No final report: the log ends before a reply."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			section := exSection(t, exStoreDoc(t, nil, tc.build), "Final report")
			exMustContain(t, section, tc.want)
			if tc.name == "user message after the last reply" {
				exMustNotContain(t, section, "OLD-ANSWER")
			}
		})
	}
}

// TestExportSessionEvents (test 27): each event kind has its line, in file order,
// with its turn.
func TestExportSessionEvents(t *testing.T) {
	doc := exStoreDoc(t, nil, func(s *Store) {
		s.RecordTurnStarted(1)
		s.Record(agent.RecordAppend, userText("q"))
		s.RecordHookRan("h1", "post_tool", "project", 2, 5, "bad")
		s.RecordScopeGranted("run_command", "go test")
		s.RecordScopesCleared()
		s.Record(agent.RecordAppend, assistantText("a"))
		s.Record(agent.RecordAppend, assistantText("b"))
		s.Record(agent.RecordAppend, assistantText("c"))
		s.RecordCompaction(0, 3, "summary")
		s.RecordNudge(1, 2, []string{"go", "test"})
		s.RecordReadOnly("h1", "post_tool", "why")
		s.RecordTurnCompleted("success")
	})
	events := exSection(t, doc, "Session events")
	want := []string{
		"- Turn 1: hook `h1` for event `post_tool`, source `project`, exit code 2, error `bad`",
		"- Turn 1: session grant for action `run_command` with pattern `go test`",
		"- Turn 1: all session grants cleared",
		"- Turn 1: compaction of messages 0 to 3",
		"- Turn 1: nudge for turn 1: 2 applied patches had no command run after them, configured command `go test`",
		"- Turn 1: session made read-only by hook `h1` for event `post_tool`, reason `why`",
	}
	last := -1
	for _, w := range want {
		i := strings.Index(events, w)
		if i < 0 {
			t.Errorf("no event line %q in:\n%s", w, events)
		}
		if i < last {
			t.Errorf("event line %q is out of file order", w)
		}
		last = i
	}
}

// TestExportScanUserAfterReply pins the scan flag directly: set by a user message,
// cleared by an assistant message.
func TestExportScanUserAfterReply(t *testing.T) {
	user := exRec(t, "user.message", "content", "q")
	reply := exRec(t, "assistant.message", "content", "a")
	for name, tc := range map[string]struct {
		lines []string
		want  bool
	}{
		"reply last":  {[]string{user, reply}, false},
		"user last":   {[]string{user, reply, user}, true},
		"only a user": {[]string{user}, true},
	} {
		sc, err := exScan(t, tc.lines...)
		if err != nil {
			t.Fatal(err)
		}
		if sc.UserAfterReply != tc.want {
			t.Errorf("%s: UserAfterReply = %v, want %v", name, sc.UserAfterReply, tc.want)
		}
	}
}

// TestExportHiddenDigestsWD (review deferred item WD): no digest of unredacted bytes
// is printed. A diff the document does not show, and a proposal's after_sha256
// prefix, are printed only for a diff no redaction rule changes and that touches no
// credential file. Controls: a clean diff shows both digests.
func TestExportHiddenDigestsWD(t *testing.T) {
	secretDiff := exPatchDiff(exSecretAssignment())
	cleanDiff := exPatchDiff("clean line")

	hidden := func(diff string) string {
		return exDoc(t, nil, strings.Join(exTurnWith(t, 1, "patch",
			exApplyPatchCall(t, "p1", diff, "d"), exResult(t, "p1", true, "patch applied")), ""))
	}
	doc := hidden(secretDiff)
	exMustContain(t, doc, "Diff sha256: "+noDigestHiddenNote)
	exMustNotContain(t, doc, sumHex(secretDiff), exSecretAssignment())
	// Control: a clean hidden diff shows its digest.
	exMustContain(t, hidden(cleanDiff), "Diff sha256: `"+sumHex(cleanDiff)+"`")

	proposal := func(diff, path string) string {
		return exDoc(t, nil, strings.Join(exTurnWith(t, 1, "patch",
			exApplyPatchCall(t, "p1", diff, "d"),
			exProposalLine(t, 1, "p1", "d", diff, path),
			exResult(t, "p1", true, "patch proposed (#1, not applied): 1 file")), ""))
	}
	doc = proposal(secretDiff, "a.go")
	exMustNotContain(t, doc, sumHex(secretDiff), sumHex("after " + secretDiff)[:12], exSecretAssignment())
	exMustContain(t, doc, "Diff sha256: "+noDigestNote)
	// Control.
	doc = proposal(cleanDiff, "a.go")
	exMustContain(t, doc, sumHex(cleanDiff), "after `"+sumHex("after " + cleanDiff)[:12]+"`")

	// A credential file's patch shows no digest and no after digest, secret or not.
	cred := exPatchDiff("clean line")
	doc = proposal(cred, ".env")
	exMustContain(t, doc, "Diff sha256: "+noDigestCredentialNote)
	exMustNotContain(t, doc, sumHex(cred), sumHex("after " + cred)[:12])

	// A rename away from a credential file touches one too (review 4c-2 W1): the
	// old path counts, in a hidden diff and in a proposal, whatever the new name.
	renameDiff := func(from, to string) string {
		return "diff --git a/" + from + " b/" + to + "\nsimilarity index 90%\nrename from " + from +
			"\nrename to " + to + "\n--- a/" + from + "\n+++ b/" + to + "\n@@ -1 +1 @@\n-one\n+two\n"
	}
	renamed := renameDiff(".env", "env.txt")
	doc = hidden(renamed)
	exMustContain(t, doc, "Diff sha256: "+noDigestCredentialNote)
	exMustNotContain(t, doc, sumHex(renamed))
	// Control: the same rename between two ordinary names shows its digest.
	plainRename := renameDiff("old.txt", "env.txt")
	exMustContain(t, hidden(plainRename), "Diff sha256: `"+sumHex(plainRename)+"`")

	renameProposal := func(diff, from, to string) string {
		p := Proposal{
			N: 1, Call: "p1", Description: "d",
			Paths: []string{to}, Ops: []string{"rename"}, OldPaths: []string{from}, AfterSHA256: []string{sumHex("after " + diff)},
			Added: 1, Removed: 1, Diff: diff, DiffBytes: len(diff), DiffSHA256: sumHex(diff),
		}
		line, err := marshalProposalLine(p)
		if err != nil {
			t.Fatal(err)
		}
		return exDoc(t, nil, strings.Join(exTurnWith(t, 1, "patch",
			exApplyPatchCall(t, "p1", diff, "d"), string(line),
			exResult(t, "p1", true, "patch proposed (#1, not applied): 1 file")), ""))
	}
	doc = renameProposal(renamed, ".env", "env.txt")
	exMustContain(t, doc, "Diff sha256: "+noDigestCredentialNote)
	exMustNotContain(t, doc, sumHex(renamed), sumHex("after " + renamed)[:12])
	doc = renameProposal(plainRename, "old.txt", "env.txt")
	exMustContain(t, doc, sumHex(plainRename), "after `"+sumHex("after " + plainRename)[:12]+"`")

	// A hidden diff over 1 MiB is not checked, so no digest is printed; a diff just
	// under it is, and its digest is shown.
	huge := exPatchDiff(strings.Repeat("x", maxRedactBytes))
	doc = hidden(huge)
	exMustContain(t, doc, "Diff sha256: "+noDigestTooLargeNote)
	exMustNotContain(t, doc, sumHex(huge))
	big := exPatchDiff(strings.Repeat("x", maxRedactBytes/2))
	exMustContain(t, hidden(big), "Diff sha256: `"+sumHex(big)+"`")
}

// TestExportRedactBeforeCutC1 (review 4c-2 C1): every cut falls on text that has
// already been redacted. A token that straddles a cut, with the cut leaving fewer
// than the 20 characters rule 4 needs, must not print its head: the description
// (cut at 200 runes), an unlisted tool's name (1 KiB) and an unknown record type's
// name (64 bytes). The worktree's base (12 bytes) is validated hex, so it cannot
// hold a token. Controls: the same token well
// inside the cap is redacted, and an ordinary long value is cut as before.
func TestExportRedactBeforeCutC1(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36) // built in code, never a literal
	const diff = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n one\n+two\n"

	desc := func(d string) string {
		return exDoc(t, nil, strings.Join(exTurnWith(t, 1, "patch",
			exApplyPatchCall(t, "p1", diff, d), exResult(t, "p1", true, "patch applied")), ""))
	}
	// The token starts at rune 190: a cut at 200 runes would leave "ghp_" and six
	// characters.
	doc := desc(strings.Repeat("a ", 95) + token)
	exMustNotContain(t, doc, "ghp_")
	exMustContain(t, doc, "[redacted]")
	// Controls: a token well inside the cap is redacted; a long plain description is
	// cut at 200 runes with "...".
	doc = desc("fix " + token + " now")
	exMustNotContain(t, doc, "ghp_")
	exMustContain(t, doc, "description `fix [redacted] now`")
	doc = desc(strings.Repeat("b", 300))
	exMustContain(t, doc, "description `"+strings.Repeat("b", 200)+"...`")

	// A tool name of 1 KiB with the token across byte 1024 (ten characters of it
	// would be left).
	tool := func(name string) string {
		return exDoc(t, nil, strings.Join(exTurnWith(t, 1, "go",
			exCall(t, "x1", name, map[string]any{}), exResult(t, "x1", true, "ok")), ""))
	}
	doc = tool(strings.Repeat("t", 1009) + "-" + token)
	exMustNotContain(t, doc, "ghp_")
	exMustContain(t, doc, "Other tool `"+strings.Repeat("t", 1009)+"-[redacted]`")
	doc = tool("tool-" + token)
	exMustNotContain(t, doc, "ghp_")
	exMustContain(t, doc, "Other tool `tool-[redacted]`")

	// An unknown record type's name, with the token across byte 64.
	unknown := func(name string) string {
		return exDoc(t, nil, strings.Join(exTurnWith(t, 1, "go", exRec(t, name)), ""))
	}
	doc = unknown(strings.Repeat("u", 51) + "-" + token)
	exMustNotContain(t, doc, "ghp_")
	exMustContain(t, doc, "Unknown record type `"+strings.Repeat("u", 51)+"-[redacted]` skipped: 1 lines")
	doc = unknown("unk-" + token)
	exMustNotContain(t, doc, "ghp_")
	exMustContain(t, doc, "Unknown record type `unk-[redacted]` skipped: 1 lines")
	// Control: a long plain name is still cut at 64 bytes.
	doc = unknown(strings.Repeat("v", 100))
	exMustContain(t, doc, "Unknown record type `"+strings.Repeat("v", 64)+"` skipped")
}

// TestExportLongUnknownNameRedactedWholeC1 (review 4c-2f C-1): an unknown record
// type's name over 1 KiB, the most the scan keeps of a name, is redacted whole
// before anything is cut. In each row a long rule-3 value collapses to
// "[redacted]", so whatever stood after byte 1024 would land inside the 64 listed
// bytes. Rule 4: a token that crosses byte 1024 (a cut there leaves fewer than the
// 20 characters the rule needs). Rule 5: a URL credential whose "@" falls past
// byte 1024 (a cut there leaves the start of the password and no "@"). Controls:
// the same names with a short filler, under every cut, list the same text; one
// long name on two lines is one entry of two lines whose redactions count once; a
// long plain name is listed cut at 64 bytes.
func TestExportLongUnknownNameRedactedWholeC1(t *testing.T) {
	unknown := func(names ...string) string {
		var recs []string
		for _, n := range names {
			recs = append(recs, exRec(t, n))
		}
		return exDoc(t, nil, strings.Join(exTurnWith(t, 1, "go", recs...), ""))
	}
	// Built in code, never a literal: a rule-3 name, a token and a password.
	assign := "pass" + "word="
	token := "ghp_" + strings.Repeat("b", 36)
	password := "zq" + strings.Repeat("7", 30)
	for _, tc := range []struct {
		name, tail, gone, listed, counts string
	}{
		{"rule 4", " " + token, "ghp_", assign + "[redacted] [redacted]", "Values redacted: 2 (secret assignment 1, token shape 1)"},
		{"rule 5", " db://u:" + password + "@h", "zq7", assign + "[redacted] db://u:[redacted]@h", "Values redacted: 2 (secret assignment 1, URL credential 1)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 9 + 1000 bytes before the tail: the token starts at byte 1010 and the
			// password at byte 1017, so each crosses byte 1024.
			long := assign + strings.Repeat("a", 1000) + tc.tail
			if len(long) <= maxTypeNameKeyBytes || strings.Index(long, tc.gone) >= maxTypeNameKeyBytes {
				t.Fatalf("the row does not place its secret across byte %d", maxTypeNameKeyBytes)
			}
			doc := unknown(long)
			exMustNotContain(t, doc, tc.gone)
			exMustContain(t, doc, "Unknown record type `"+tc.listed+"` skipped: 1 lines", tc.counts)
			// Control: the same name with a short filler lists the same text.
			doc = unknown(assign + strings.Repeat("a", 10) + tc.tail)
			exMustNotContain(t, doc, tc.gone)
			exMustContain(t, doc, "Unknown record type `"+tc.listed+"` skipped: 1 lines", tc.counts)
			// Control: one long name on two lines is one entry of two lines, prepared
			// once, so its redactions are counted once.
			doc = unknown(long, long)
			exMustContain(t, doc, "Unknown record type `"+tc.listed+"` skipped: 2 lines", tc.counts)
		})
	}
	// Control: a long plain name is listed cut at 64 bytes, and two long names that
	// differ only past byte 1024 are told apart and then merge into one listed name.
	plain := strings.Repeat("v", 2000)
	doc := unknown(plain, plain+"w")
	exMustContain(t, doc, "Unknown record type `"+strings.Repeat("v", 64)+"` skipped: 2 lines")
}

// TestExportOtherToolNameCutWa (review 4c-2f W-a): an unlisted tool's name is
// prepared once (cleaned, redacted whole, then cut at 1 KiB) and written as it is.
// A name whose redacted form is over 1 KiB carries the span cut marker and is
// counted under Spans cut; a cut that falls inside a placeholder ("[re") is not
// read as a new value, so the redaction counts once; and raw names that redact to
// the same text share an entry whose redactions are summed. Controls: a name of
// exactly 1 KiB, and a plain name, carry no marker and no count.
func TestExportOtherToolNameCutWa(t *testing.T) {
	tools := func(names ...string) string {
		var body []string
		for i, n := range names {
			id := fmt.Sprintf("x%d", i)
			body = append(body, exCall(t, id, n, map[string]any{}), exResult(t, id, true, "ok"))
		}
		return exDoc(t, nil, strings.Join(exTurnWith(t, 1, "go", body...), ""))
	}
	token := func(c string) string { return "ghp_" + strings.Repeat(c, 36) } // built in code

	// The redacted form is 1030 + 11 bytes: cut at 1024, marked and counted.
	doc := tools(strings.Repeat("t", 1030) + "-" + token("a"))
	exMustNotContain(t, doc, "ghp_")
	exMustContain(t, doc, "Other tool `"+strings.Repeat("t", 1024)+" [... cut ...]`: ok 1",
		"- Spans cut at their size limit: 1\n", "Values redacted: 1 (token shape 1)")

	// The cut falls three bytes into "[redacted]": 1011 + 1 + 9 + 3 = 1024.
	doc = tools(strings.Repeat("t", 1011) + " " + exSecretAssignment())
	exMustContain(t, doc, "Other tool `"+strings.Repeat("t", 1011)+" pass"+"word=[re [... cut ...]`: ok 1",
		"- Spans cut at their size limit: 1\n", "Values redacted: 1 (secret assignment 1)")
	exMustNotContain(t, doc, "Zq9")

	// Two raw names that redact to the same text: one entry, both redactions.
	doc = tools("tool-"+token("a"), "tool-"+token("b"))
	exMustNotContain(t, doc, "ghp_")
	exMustContain(t, doc, "Other tool `tool-[redacted]`: ok 2", "Values redacted: 2 (token shape 2)")

	// Controls: exactly 1 KiB is not cut; a plain name has no marker and no count.
	doc = tools(strings.Repeat("t", maxSpanBytes))
	exMustContain(t, doc, "Other tool `"+strings.Repeat("t", maxSpanBytes)+"`: ok 1")
	exMustNotContain(t, doc, "[... cut ...]", "Spans cut at their size limit")
	doc = tools("plain_tool")
	exMustContain(t, doc, "Other tool `plain_tool`: ok 1", "Values redacted: none")
	exMustNotContain(t, doc, "[... cut ...]", "Spans cut at their size limit")
}

// TestExportPreparedNameMarkersW3 (review 4c-2 W3): an unlisted tool's name and an
// unknown record type's name carry the per-entry backtick marker, and their runs
// and redactions are in Export notes. Control: a plain name carries neither.
func TestExportPreparedNameMarkersW3(t *testing.T) {
	long := strings.Repeat("`", 12)
	token := "ghp_" + strings.Repeat("a", 36)
	doc := exDoc(t, nil, strings.Join(exTurnWith(t, 1, "go",
		exCall(t, "x1", "odd"+long+"tool", map[string]any{}), exResult(t, "x1", true, "ok"),
		exCall(t, "x2", "plain_tool", map[string]any{}), exResult(t, "x2", true, "ok"),
		exRec(t, "weird"+long+"type"), exRec(t, "plain_type"),
		exCall(t, "x3", "secret-"+token, map[string]any{}), exResult(t, "x3", true, "ok")), ""))
	seen := 0
	for _, l := range strings.Split(doc, "\n") {
		switch {
		// The span of a name with backtick runs is wrapped in a longer delimiter, so
		// the lines are told apart by the name they hold.
		case strings.HasPrefix(l, "- Other tool ") && strings.Contains(l, "odd"),
			strings.HasPrefix(l, "- Unknown record type ") && strings.Contains(l, "weird"):
			seen++
			if !strings.HasSuffix(l, "[backtick runs shortened in this entry: 1]") {
				t.Errorf("entry has no marker: %s", l)
			}
		case strings.HasPrefix(l, "- Other tool ") && strings.Contains(l, "plain_tool"),
			strings.HasPrefix(l, "- Unknown record type ") && strings.Contains(l, "plain_type"):
			seen++
			if strings.Contains(l, "backtick runs") {
				t.Errorf("control entry has a marker: %s", l)
			}
		}
	}
	if seen != 4 {
		t.Errorf("the check read %d of the 4 entries", seen)
	}
	exMustContain(t, doc, "- Backtick runs shortened: 2\n", "Values redacted: 1 ")
}

// TestExportPerEntryMarkersW3 (review deferred item W3): an entry whose text had
// backtick runs shortened says so, and an entry that needed a longer fence says so.
// Controls: an entry with neither carries no marker.
func TestExportPerEntryMarkersW3(t *testing.T) {
	long := strings.Repeat("`", 12)
	doc := exStoreDoc(t, nil, func(s *Store) {
		s.RecordTurnStarted(1)
		s.Record(agent.RecordAppend, userText("go"))
		fxCall(s, "r1", "read_file", fmt.Sprintf(`{"path":%q}`, "a"+long+"b.go"))
		fxResult(s, "r1", true, "x")
		fxCall(s, "r2", "read_file", `{"path":"plain.go"}`)
		fxResult(s, "r2", true, "x")
		fxCall(s, "c1", "run_command", `{"argv":["echo","hi"],"cwd":"."}`)
		fxResult(s, "c1", true, "```\nfence in output\n```\n")
		fxCall(s, "c2", "run_command", `{"argv":["echo","plain"],"cwd":"."}`)
		fxResult(s, "c2", true, "plain output\n")
		s.RecordTurnCompleted("success")
	})
	for _, l := range strings.Split(exSection(t, doc, "Files read"), "\n") {
		switch {
		case strings.Contains(l, "plain.go"):
			if strings.Contains(l, "[") {
				t.Errorf("a plain entry carries a marker: %s", l)
			}
		case strings.HasPrefix(l, "- ") && strings.Contains(l, "b.go"):
			if !strings.Contains(l, "[backtick runs shortened in this entry: 1]") {
				t.Errorf("a shortened entry has no marker: %s", l)
			}
		}
	}
	exMustContain(t, doc, "- Output of command 1: [longer fence: 4 backticks]\n````console")
	exMustContain(t, doc, "- Output of command 2:\n```console")
}

// TestExportTimeoutClassS3 (review deferred item S3): TextCommandTimeoutPrefix has
// no trailing space, and the classifier does not assume one. A text with the
// prefix and no space, one space, or nothing after it reads timed out. Control: a
// text that only contains the words later does not.
func TestExportTimeoutClassS3(t *testing.T) {
	if strings.HasSuffix(TextCommandTimeoutPrefix, " ") {
		t.Fatal("the timeout prefix now ends in a space; the classifier test must change with it")
	}
	for _, content := range []string{
		TextCommandTimeoutPrefix + "command timeout after 3 seconds",
		TextCommandTimeoutPrefix + " command timeout after 3 seconds",
		TextCommandTimeoutPrefix,
	} {
		doc := exDoc(t, nil, strings.Join(exTurnWith(t, 1, "run",
			exCommandCall(t, "c1", []string{"x"}, nil), exResult(t, "c1", false, content)), ""))
		exMustContain(t, doc, "result: timed out")
	}
	doc := exDoc(t, nil, strings.Join(exTurnWith(t, 1, "run",
		exCommandCall(t, "c1", []string{"x"}, nil), exResult(t, "c1", false, "mystery: the command_timeout: word later")), ""))
	exMustNotContain(t, doc, "result: timed out")
}
