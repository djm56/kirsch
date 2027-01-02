package session

// Tests for the document half of the session export (m8-d10 design section 7,
// tests 14 to 27 and 32). They build a session log from lines (the helpers of
// export_test.go), run Export on it and look at the Markdown. Secrets in these
// tests are built in code from fragments, never written as one literal.

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/djm56/kirsch/internal/agent"
)

// exDoc exports the lines as one session file and returns the document, failing
// the test on an error. A zero ExportOptions is used when opts is nil.
func exDoc(t *testing.T, opts *ExportOptions, lines ...string) string {
	t.Helper()
	doc, err := exDocErr(t, opts, lines...)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	return doc
}

// exDocErr is exDoc returning the error.
func exDocErr(t *testing.T, opts *ExportOptions, lines ...string) (string, error) {
	t.Helper()
	o := ExportOptions{Version: "0.0.0-test"}
	if opts != nil {
		o = *opts
	}
	return Export(exWrite(t, t.TempDir(), exID(1), strings.Join(lines, "")), o)
}

// exApplyPatchCall returns an assistant.message line with one apply_patch call.
func exApplyPatchCall(t *testing.T, id, diff, description string) string {
	t.Helper()
	return exCall(t, id, "apply_patch", map[string]any{"diff": diff, "description": description})
}

// exCommandCall returns an assistant.message line with one run_command call.
func exCommandCall(t *testing.T, id string, argv []string, extra map[string]any) string {
	t.Helper()
	in := map[string]any{"argv": argv, "cwd": "."}
	for k, v := range extra {
		in[k] = v
	}
	return exCall(t, id, "run_command", in)
}

// exSection returns the text of one "## name" section of a document, up to the
// next "## " heading, or fails the test when there is none.
func exSection(t *testing.T, doc, name string) string {
	t.Helper()
	head := "## " + name + "\n"
	i := strings.Index(doc, "\n"+head)
	if i < 0 {
		t.Fatalf("no section %q in:\n%s", name, doc)
	}
	rest := doc[i+1+len(head):]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		rest = rest[:j+1]
	}
	return rest
}

// exHeadings returns the "## " and "### " headings of a document in order, skipping
// the inside of fences.
func exHeadings(doc string) []string {
	var out []string
	inFence := false
	for _, l := range strings.Split(doc, "\n") {
		if strings.HasPrefix(l, "```") {
			inFence = !inFence
			continue
		}
		if !inFence && (strings.HasPrefix(l, "## ") || strings.HasPrefix(l, "### ")) {
			out = append(out, l)
		}
	}
	return out
}

// wantHeadings is the section list of design section 2, with its subsections,
// without the optional Commits section.
var wantHeadings = []string{
	"## Summary", "## Task", "## Models", "## Files read", "## Searches", "## Patches",
	"### Applied", "### Rejected", "### Failed", "### Proposed (not applied)", "### Outcome unknown",
	"## Commands", "## Session events", "## Cost", "## Final report", "## Export notes",
}

// exTurnWith returns the lines of one turn whose body (the lines between the
// prompt and turn.completed) the caller gives.
func exTurnWith(t *testing.T, n int, prompt string, body ...string) []string {
	t.Helper()
	lines := []string{
		exRec(t, "turn.started", "turn", n),
		exRec(t, "user.message", "content", prompt),
	}
	lines = append(lines, body...)
	return append(lines, exRec(t, "turn.completed", "status", "success"))
}

// TestExportSectionOrder (test 14): the headings of a full session are exactly the
// list of section 2, in that order; an empty subsection reads "None."; Commits is
// absent with no commit line. Control: a document with two headings swapped fails
// the comparison helper.
func TestExportSectionOrder(t *testing.T) {
	doc := exDoc(t, nil, strings.Join(exTurn(t, 1, "do the thing"), ""))
	if got := exHeadings(doc); !equalStrings(got, wantHeadings) {
		t.Fatalf("headings:\n got  %q\n want %q", got, wantHeadings)
	}
	for _, h := range []string{"Files read", "Commands", "Session events"} {
		if s := exSection(t, doc, h); !strings.Contains(s, "None.\n") {
			t.Errorf("%s of an empty session does not read None.:\n%s", h, s)
		}
	}
	if !strings.Contains(doc, "### Applied\n\nNone.\n") {
		t.Errorf("an empty Applied subsection does not read None.")
	}
	if strings.Contains(doc, "## Commits") {
		t.Errorf("a Commits section with no commit line")
	}
	if !strings.HasSuffix(doc, "\n") || strings.HasSuffix(doc, "\n\n") {
		t.Errorf("the document does not end in exactly one newline")
	}

	// Control: two headings swapped are caught by the same comparison.
	swapped := append([]string(nil), wantHeadings...)
	swapped[1], swapped[2] = swapped[2], swapped[1]
	if equalStrings(exHeadings(doc), swapped) {
		t.Fatal("the comparison helper accepted swapped headings")
	}
}

// equalStrings reports whether a and b are equal.
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// exShort returns doc, or its first and last 1500 bytes when it is longer than 3000,
// so a failure message stays readable for a document of thousands of lines.
func exShort(doc string) string {
	if len(doc) <= 3000 {
		return doc
	}
	return doc[:1500] + fmt.Sprintf("\n[... %d bytes not shown ...]\n", len(doc)-3000) + doc[len(doc)-1500:]
}

// exMustContain fails the test for each want that doc does not contain.
func exMustContain(t *testing.T, doc string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(doc, want) {
			t.Errorf("the document does not contain %q:\n%s", want, exShort(doc))
		}
	}
}

// exMustNotContain fails the test for each unwanted text that doc contains.
func exMustNotContain(t *testing.T, doc string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(doc, u) {
			t.Errorf("the document contains %q:\n%s", u, exShort(doc))
		}
	}
}

// exPatchDiff returns a one-file diff for a.go whose added line is the canary, so a
// test can look for it in the document.
func exPatchDiff(canary string) string {
	return "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n one\n+" + canary + "\n"
}

// exProposalLine returns a valid patch_proposed line for call, with the diff given
// and a modify of path.
func exProposalLine(t *testing.T, n int, call, desc, diff, path string) string {
	t.Helper()
	p := Proposal{
		N: n, Call: call, Description: desc,
		Paths: []string{path}, Ops: []string{"modify"}, OldPaths: []string{""}, AfterSHA256: []string{sumHex("after " + diff)},
		Added: 1, Diff: diff, DiffBytes: len(diff), DiffSHA256: sumHex(diff),
	}
	line, err := marshalProposalLine(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(line)
}

// exPatchStates returns, for each "- Patch N" bullet of the document, the
// subsection it stands in and the bullet's text.
func exPatchStates(doc string) map[int][2]string {
	out := make(map[int][2]string)
	state := ""
	inFence := false
	for _, l := range strings.Split(doc, "\n") {
		if strings.HasPrefix(l, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(l, "### ") {
			state = strings.TrimPrefix(l, "### ")
			continue
		}
		if strings.HasPrefix(l, "## ") {
			state = ""
			continue
		}
		var n int
		if state != "" && strings.HasPrefix(l, "- Patch ") {
			if _, err := fmt.Sscanf(l, "- Patch %d", &n); err == nil {
				out[n] = [2]string{state, l}
			}
		}
	}
	return out
}

// TestExportPatchStates (test 15): a table of results, each its state, by the
// start of the result's text; no diff appears in the document except a
// proposal's, and the digest does. Control: an ok:false result that mentions
// "patch applied" later is failed, not applied.
func TestExportPatchStates(t *testing.T) {
	const (
		applied  = "Applied"
		rejected = "Rejected"
		failed   = "Failed"
		proposed = "Proposed (not applied)"
		unknown  = "Outcome unknown"
	)
	cases := []struct {
		name    string
		ok      bool
		content string
		noReply bool
		want    string
		reason  string
	}{
		{"applied", true, "patch applied", false, applied, ""},
		{"applied after a hook note", true, "patch applied\n\nhook note: lint warned", false, applied, ""},
		{"applied with moves", true, "patch applied; a.go hunk 1 applied at old line 4 (declared 1, offset +3)", false, applied, ""},
		{"applied by a patch level", true, "patch applied (auto-approved by patch level files)", false, applied, "Approved by patch level `files`"},
		{"rejected", false, "policy_denied: patch rejected", false, rejected, ""},
		{"rejected text with more words is a policy refusal", false, "policy_denied: patch rejected by the profile", false, failed, "Reason: policy_denied"},
		{"policy_denied with a profile text", false, "policy_denied: the active profile is read-only", false, failed, "Reason: policy_denied"},
		{"patch_conflict", false, "patch_conflict: hunk 1 failed", false, failed, "Reason: patch_conflict"},
		{"tool_input_invalid", false, "tool_input_invalid: no diff", false, failed, "Reason: tool_input_invalid"},
		{"cancelled by the tool", false, "cancelled: patch not applied: the turn was cancelled while its checkpoint was being saved", false, failed, "Reason: cancelled"},
		{"internal_error", false, "internal_error: patch not applied: could not save a checkpoint: disk full", false, failed, "Reason: internal_error"},
		{"unrecognised kind", false, "weird_kind: something", false, failed, "Reason: unrecognised"},
		{"cut off", false, agent.NotRunPrefix + agent.NotRunCutOffReason + " at the output limit before this call was complete", false, failed, "Reason: not run (the reply was cut off)"},
		{"repeated call", false, agent.NotRunPrefix + agent.NotRunRepeatedReason + " with the same input", false, failed, "Reason: not run (stopped by the user after a repeated call)"},
		{"an earlier call failed", false, agent.NotRunPrefix + agent.NotRunEarlierFailedReason + " (patch_conflict)", false, failed, "Reason: not run (an earlier call in the message failed)"},
		{"another not run", false, agent.NotRunPrefix + "for some new reason", false, failed, "Reason: not run."},
		{"agent cancelled", false, agent.CancelledContent, false, failed, "Reason: cancelled."},
		{"unknown tool", false, agent.UnknownToolPrefix + `"apply_patchh"; available tools are: apply_patch`, false, failed, "Reason: refused (unknown tool)"},
		{"unclassified success", true, "something the export has never seen", false, unknown, "not one the export knows"},
		// Control: the applied words later in a successful result are not the start.
		{"success that says patch applied later", true, "note: the earlier patch applied, this text is new", false, unknown, "not one the export knows"},
		{"no result", false, "", true, unknown, ""},
		// Control: the words "patch applied" later in a failed result do not make it applied.
		{"failed result that says patch applied later", false, "patch_conflict: the previous patch applied but this one did not", false, failed, "Reason: patch_conflict"},
		{"failed result that starts with the applied words", false, "patch applied but then: error", false, failed, "Reason: unrecognised"},
	}
	var body []string
	for i, tc := range cases {
		id := fmt.Sprintf("p%d", i+1)
		diff := exPatchDiff(fmt.Sprintf("CANARY-DIFF-%d", i+1))
		body = append(body, exApplyPatchCall(t, id, diff, "case "+tc.name))
		if !tc.noReply {
			body = append(body, exResult(t, id, tc.ok, tc.content))
		}
	}
	doc := exDoc(t, nil, strings.Join(exTurnWith(t, 1, "patch things", body...), ""))
	states := exPatchStates(doc)
	for i, tc := range cases {
		got, ok := states[i+1]
		if !ok {
			t.Errorf("%s: patch %d is in no subsection", tc.name, i+1)
			continue
		}
		if got[0] != tc.want {
			t.Errorf("%s: state %q, want %q (%s)", tc.name, got[0], tc.want, got[1])
		}
		if tc.reason != "" && !strings.Contains(got[1], tc.reason) {
			t.Errorf("%s: the entry does not say %q: %s", tc.name, tc.reason, got[1])
		}
		if !strings.Contains(got[1], "Diff sha256: `") {
			t.Errorf("%s: the entry has no digest: %s", tc.name, got[1])
		}
		if !strings.Contains(got[1], "Diff not shown (shown for proposals only)") {
			t.Errorf("%s: the entry does not say the diff is not shown: %s", tc.name, got[1])
		}
	}
	if strings.Contains(doc, "CANARY-DIFF") {
		t.Errorf("a diff of a patch that is not a proposal is in the document")
	}
	if strings.Contains(exSection(t, doc, "Export notes"), "Patches whose result text the export did not recognise: 2") == false {
		t.Errorf("the unclassified patch is not counted in the Export notes")
	}

	// A proposal is its own state, and its diff is the one thing shown.
	pdiff := exPatchDiff("CANARY-PROPOSED")
	doc = exDoc(t, nil, strings.Join(exTurnWith(t, 1, "propose",
		exApplyPatchCall(t, "q1", pdiff, "propose it"),
		exProposalLine(t, 1, "q1", "propose it", pdiff, "a.go"),
		exResult(t, "q1", true, "patch proposed (#1, not applied): 1 file"),
	), ""))
	if st := exPatchStates(doc)[1]; st[0] != proposed || !strings.Contains(st[1], "proposal 1") {
		t.Errorf("a proposal is %v", st)
	}
	exMustContain(t, doc, "+CANARY-PROPOSED")

	// A proposed text with no patch_proposed line is not a proposal.
	doc = exDoc(t, nil, strings.Join(exTurnWith(t, 1, "propose",
		exApplyPatchCall(t, "q1", pdiff, "propose it"),
		exResult(t, "q1", true, "patch proposed (#1, not applied): 1 file"),
	), ""))
	if st := exPatchStates(doc)[1]; st[0] != unknown {
		t.Errorf("a proposed text with no proposal line is %v, want %q", st, unknown)
	}
}

// TestExportProposedUsesRecordedDiff (test 16): the diff shown is the patch_proposed
// one, Export notes says when the call's input differs, and a proposal with a wrong
// digest or an out-of-order number refuses the export, where LoadProposals (called
// only here) refuses the same file. Control: a matching input gives no note.
func TestExportProposedUsesRecordedDiff(t *testing.T) {
	recorded := exPatchDiff("RECORDED-LINE")
	sent := exPatchDiff("SENT-LINE")
	build := func(input, rec string) string {
		return strings.Join(exTurnWith(t, 1, "propose",
			exApplyPatchCall(t, "q1", input, "d"),
			exProposalLine(t, 1, "q1", "d", rec, "a.go"),
			exResult(t, "q1", true, "patch proposed (#1, not applied): 1 file"),
		), "")
	}
	doc := exDoc(t, nil, build(sent, recorded))
	exMustContain(t, doc, "+RECORDED-LINE", "Proposals whose recorded diff differs from the call's input: 1")
	exMustNotContain(t, doc, "SENT-LINE")

	// Control: the same diff in both places gives neither the note nor a refusal.
	doc = exDoc(t, nil, build(recorded, recorded))
	exMustNotContain(t, doc, "Proposals whose recorded diff differs")

	// A wrong digest refuses, as LoadProposals does.
	bad := strings.Replace(exProposalLine(t, 1, "q1", "d", recorded, "a.go"), sumHex(recorded), sumHex("something else"), 1)
	badLog := strings.Join(exTurnWith(t, 1, "propose", exApplyPatchCall(t, "q1", recorded, "d"), bad, exResult(t, "q1", true, "patch proposed (#1, not applied)")), "")
	// An out-of-order number refuses too.
	second := exProposalLine(t, 2, "q2", "d", recorded, "a.go")
	first := exProposalLine(t, 1, "q1", "d", recorded, "a.go")
	orderLog := strings.Join(exTurnWith(t, 1, "propose",
		exApplyPatchCall(t, "q1", recorded, "d"), second, exResult(t, "q1", true, "patch proposed (#2, not applied)"),
		exApplyPatchCall(t, "q2", recorded, "d"), first, exResult(t, "q2", true, "patch proposed (#1, not applied)"),
	), "")
	for name, log := range map[string]string{"wrong digest": badLog, "out of order": orderLog} {
		t.Run(name, func(t *testing.T) {
			p := exWrite(t, t.TempDir(), exID(1), log)
			if _, err := Export(p, ExportOptions{}); !errors.Is(err, ErrMalformedSession) {
				t.Fatalf("Export error = %v, want ErrMalformedSession", err)
			}
			if _, err := LoadProposals(p); !errors.Is(err, ErrMalformedSession) {
				t.Fatalf("LoadProposals error = %v, want ErrMalformedSession (the agreement control)", err)
			}
		})
	}
}

// exCheckpointLines returns the before and applied lines of checkpoint seq over
// path, for a log written by hand.
func exCheckpointBefore(t *testing.T, seq int, path string) string {
	t.Helper()
	return exRec(t, "checkpoint", "seq", seq, "phase", "before", "files", []map[string]any{
		{"path": path, "pre": map[string]any{"exists": true, "mode": "0644", "src": "copy", "sha256": sumHex("pre")}},
	})
}

// exCheckpointApplied returns the applied line of checkpoint seq over path.
func exCheckpointApplied(t *testing.T, seq int, path string) string {
	t.Helper()
	return exRec(t, "checkpoint", "seq", seq, "phase", "applied", "files", []map[string]any{
		{"path": path, "post": map[string]any{"exists": true, "mode": "0644", "sha256": sumHex("post")}},
	})
}

// TestExportCheckpointCrossCheck (test 17): equal counts give no note; one fewer
// sealed checkpoint than applied patches gives the note; applied patches and no
// checkpoint line gives the other; LoadCheckpoints (called only here) returns the
// same sealed count. Each cross-line rule is an agreement row: the export refuses
// and LoadCheckpoints returns ErrMalformedSession on the same file. Control: the
// note never changes a patch's state.
func TestExportCheckpointCrossCheck(t *testing.T) {
	applied := func(id string) []string {
		return []string{
			exApplyPatchCall(t, id, exPatchDiff("X"+id), "d"+id),
			exResult(t, id, true, "patch applied"),
		}
	}
	two := append(applied("p1"), applied("p2")...)

	cp1 := []string{exCheckpointBefore(t, 1, "a.go"), exCheckpointApplied(t, 1, "a.go")}
	cp2 := []string{exCheckpointBefore(t, 2, "a.go"), exCheckpointApplied(t, 2, "a.go")}
	cases := []struct {
		name     string
		body     []string
		sealed   int
		wantNote string
	}{
		{"equal counts", append(append(append([]string{}, applied("p1")...), cp1...), append(applied("p2"), cp2...)...), 2, ""},
		{"one fewer sealed checkpoint", append(append([]string{}, two...), cp1...), 1, "Checkpoint cross-check: 2 patches read as applied, 1 sealed checkpoints"},
		{"an unsealed checkpoint is not sealed", append(append([]string{}, applied("p1")...), exCheckpointBefore(t, 1, "a.go")), 0, "Checkpoint cross-check: 1 patches read as applied, 0 sealed checkpoints"},
		{"an old session has no checkpoint line", two, 0, "Checkpoint cross-check: 2 patches read as applied and no checkpoint line in the log"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			log := strings.Join(exTurnWith(t, 1, "patch", tc.body...), "")
			doc := exDoc(t, nil, log)
			if tc.wantNote == "" {
				exMustNotContain(t, doc, "Checkpoint cross-check")
			} else {
				exMustContain(t, doc, tc.wantNote)
			}
			// The note changes no state.
			for n, st := range exPatchStates(doc) {
				if st[0] != "Applied" {
					t.Errorf("patch %d is %q, the cross-check must not change a state", n, st[0])
				}
			}
			cps, err := LoadCheckpoints(exWrite(t, t.TempDir(), exID(1), log))
			if err != nil {
				t.Fatalf("LoadCheckpoints: %v", err)
			}
			sealed := 0
			for _, cp := range cps {
				if cp.Sealed {
					sealed++
				}
			}
			if sealed != tc.sealed {
				t.Fatalf("LoadCheckpoints sealed = %d, want %d (the agreement control)", sealed, tc.sealed)
			}
		})
	}

	// Cross-line rules, each an agreement row.
	refused := []struct {
		name string
		body []string
	}{
		{"applied for an unknown seq", []string{exCheckpointApplied(t, 1, "a.go")}},
		{"a second applied for one seq", append(append([]string{}, cp1...), exCheckpointApplied(t, 1, "a.go"))},
		{"applied paths differ from before", []string{exCheckpointBefore(t, 1, "a.go"), exCheckpointApplied(t, 1, "b.go")}},
		{"a before whose seq does not follow", []string{exCheckpointBefore(t, 2, "a.go"), exCheckpointBefore(t, 1, "a.go")}},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			p := exWrite(t, t.TempDir(), exID(1), strings.Join(exTurnWith(t, 1, "x", tc.body...), ""))
			if _, err := Export(p, ExportOptions{}); !errors.Is(err, ErrMalformedSession) {
				t.Fatalf("Export error = %v, want ErrMalformedSession", err)
			}
			if _, err := LoadCheckpoints(p); !errors.Is(err, ErrMalformedSession) {
				t.Fatalf("LoadCheckpoints error = %v, want ErrMalformedSession (the agreement control)", err)
			}
		})
	}
}

// TestExportCommands (test 18): each row of the 2.5 table, the argv quoting rule,
// cwd and timeout shown only when set, and no duration anywhere. Control: a command
// whose output holds the text "exit status 9" is exit 0.
func TestExportCommands(t *testing.T) {
	cases := []struct {
		name     string
		ok       bool
		content  string
		noResult bool
		want     string
	}{
		{"exit 0", true, "fine", false, "result: exit 0"},
		{"exit 0 whose output says exit status 9", true, "the child said exit status 9", false, "result: exit 0"},
		{"exit 1", false, "command_failed: exit status 1\n\nboom", false, "result: exit 1"},
		{"exit 12", false, "command_failed: exit status 12", false, "result: exit 12"},
		{"signal", false, "command_failed: signal: killed", false, "result: ended by signal `killed`"},
		{"did not start", false, "command_failed: failed to start command: exec: not found", false, "result: did not start"},
		{"failed to run", false, "command_failed: failed to run command: pipe", false, "result: did not start"},
		{"timeout", false, "command_timeout: command timeout after 3 seconds", false, "result: timed out"},
		{"timeout with nothing after the colon", false, TextCommandTimeoutPrefix, false, "result: timed out"},
		{"cancelled by the tool", false, TextCommandCancelled, false, "result: cancelled"},
		{"cancelled by the agent", false, agent.CancelledContent, false, "result: cancelled"},
		{"rejected", false, TextCommandRejected, false, "result: rejected by the user or the approval policy"},
		{"denied by policy", false, TextCommandDeniedPrefix + ": matches deny entry x", false, "result: denied by policy"},
		{"profile policy_denied", false, "policy_denied: the profile forbids commands", false, "result: refused (policy_denied)"},
		{"cut off", false, agent.NotRunPrefix + agent.NotRunCutOffReason + " at the output limit", false, "result: not run (the reply was cut off)"},
		{"repeated", false, agent.NotRunPrefix + agent.NotRunRepeatedReason + " with the same input", false, "result: not run (stopped by the user after a repeated call)"},
		{"earlier failed", false, agent.NotRunPrefix + agent.NotRunEarlierFailedReason + " (x)", false, "result: not run (an earlier call in the message failed)"},
		{"another not run", false, agent.NotRunPrefix + "other", false, "result: not run\n"},
		{"unknown tool", false, agent.UnknownToolPrefix + `"x"; available tools are: a`, false, "result: refused (unknown tool)"},
		{"tool_input_invalid", false, "tool_input_invalid: argv is empty", false, "result: refused (tool_input_invalid)"},
		{"unrecognised kind", false, "mystery: x", false, "result: refused (unrecognised)"},
		{"no result", false, "", true, "result: no result recorded"},
	}
	var body []string
	for i, tc := range cases {
		id := fmt.Sprintf("c%d", i+1)
		body = append(body, exCommandCall(t, id, []string{"cmd", fmt.Sprintf("case%d", i+1)}, nil))
		if !tc.noResult {
			body = append(body, exResult(t, id, tc.ok, tc.content))
		}
	}
	doc := exDoc(t, nil, strings.Join(exTurnWith(t, 1, "run things", body...), ""))
	commands := exSection(t, doc, "Commands")
	for i, tc := range cases {
		line := ""
		for _, l := range strings.Split(commands, "\n") {
			if strings.HasPrefix(l, fmt.Sprintf("- Command %d (", i+1)) {
				line = l
			}
		}
		// A want that ends in a newline must end the entry, so the generic reading
		// "not run" is told from the readings that add a reason in brackets.
		matched := strings.Contains(line, tc.want)
		if strings.HasSuffix(tc.want, "\n") {
			matched = strings.HasSuffix(line, strings.TrimSuffix(tc.want, "\n"))
		}
		if line == "" {
			t.Errorf("%s: no entry", tc.name)
		} else if !matched {
			t.Errorf("%s: entry %q does not match %q", tc.name, line, tc.want)
		}
	}
	exMustNotContain(t, commands, "text of the policy", "matches deny entry", "forbids commands")

	// The argv quoting rule, cwd and timeout.
	doc = exDoc(t, nil, strings.Join(exTurnWith(t, 1, "run",
		exCommandCall(t, "a1", []string{"echo", "two words", "tab\there", `quo"te`, `back\slash`, "", "plain"}, nil),
		exResult(t, "a1", true, "x"),
		exCommandCall(t, "a2", []string{"ls"}, map[string]any{"cwd": "sub/dir", "timeout_seconds": 30}),
		exResult(t, "a2", true, "x"),
		exCommandCall(t, "a3", []string{"ls"}, nil),
		exResult(t, "a3", true, "x"),
	), ""))
	exMustContain(t, doc,
		"- Command 1 (turn 1): argv `echo \"two words\" \"tab\\there\" \"quo\\\"te\" \"back\\\\slash\" \"\" plain`, result: exit 0",
		"- Command 2 (turn 1): argv `ls`, cwd `sub/dir`, timeout 30 seconds, result: exit 0",
		"- Command 3 (turn 1): argv `ls`, result: exit 0")
	exMustNotContain(t, doc, "duration", "took ", " ms")
}

// TestExportCommandOutputTrim (test 19): 40 lines exactly give no marker, 41 give
// the marker with the count, a long line is cut at 240 runes with "...", the 8 KiB
// cap acts and says so, a multi-byte character at a cut is not split, the tool's own
// truncation is reported, and the command_failed header is removed from the fence.
// Control: a 20-line output is shown whole.
func TestExportCommandOutputTrim(t *testing.T) {
	run := func(ok bool, content string, truncated bool) string {
		body := []string{
			exCommandCall(t, "c1", []string{"go", "test"}, nil),
			exRec(t, "tool.completed", "id", "c1", "ok", ok, "content", content, "truncated", truncated),
		}
		return exSection(t, exDoc(t, nil, strings.Join(exTurnWith(t, 1, "run", body...), "")), "Commands")
	}
	numbered := func(n int) string {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "line %d\n", i)
		}
		return b.String()
	}
	if got := run(true, numbered(20), false); !strings.Contains(got, "line 20\n```") || strings.Contains(got, "omitted") {
		t.Errorf("a 20-line output is not shown whole:\n%s", got)
	}
	if got := run(true, numbered(40), false); strings.Contains(got, "omitted") || !strings.Contains(got, "line 40") {
		t.Errorf("40 lines must have no marker:\n%s", got)
	}
	got := run(true, numbered(41), false)
	exMustContain(t, got, "[... 1 lines omitted ...]", "line 20\n", "line 22\n")
	exMustNotContain(t, got, "line 21\n")

	long := run(true, strings.Repeat("é", 300)+"\n", false)
	if !strings.Contains(long, strings.Repeat("é", 240)+"...\n") || strings.Contains(long, strings.Repeat("é", 241)) {
		t.Errorf("a 300-rune line is not cut at 240 runes with '...':\n%.200s", long)
	}

	// The 8 KiB cap: 40 lines of 240 runes of a 3-byte character is far over it, so
	// the cap cuts, on a rune boundary, and says so.
	wide := strings.Repeat(strings.Repeat("世", 240)+"\n", 40)
	capped := run(true, wide, false)
	exMustContain(t, capped, "[... output cut to 8 KiB ...]")
	for _, l := range strings.Split(capped, "\n") {
		if strings.ContainsRune(l, utf8.RuneError) {
			t.Fatalf("a multi-byte character was split: %q", l)
		}
	}

	exMustContain(t, run(true, "x\n", true), "output capped by the tool")
	exMustNotContain(t, run(true, "x\n", false), "output capped by the tool")

	failedOut := run(false, "command_failed: exit status 3\n\nthe real output\n", false)
	exMustContain(t, failedOut, "```console\nthe real output\n```")
	exMustNotContain(t, failedOut, "command_failed")
}

// TestExportOmitsEnvAndCredentialOutput (test 20): env, printenv, cat .env, cat
// key.pem and a .npmrc in the home folder are omitted with the right reason.
// Control: go test shows its output.
func TestExportOmitsEnvAndCredentialOutput(t *testing.T) {
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"env"}, "[output omitted: the command prints environment values]"},
		{[]string{"/usr/bin/printenv", "HOME"}, "[output omitted: the command prints environment values]"},
		{[]string{"set"}, "[output omitted: the command prints environment values]"},
		{[]string{"cat", ".env"}, "[output omitted: the command names a credential file]"},
		{[]string{"cat", "config/.env.production"}, "[output omitted: the command names a credential file]"},
		{[]string{"cat", "key.pem"}, "[output omitted: the command names a credential file]"},
		{[]string{"head", "-n", "3", "~/.npmrc"}, "[output omitted: the command names a credential file]"},
		{[]string{"cat", "~/.ssh/id_ed25519"}, "[output omitted: the command names a credential file]"},
		{[]string{"cat", "credentials"}, "[output omitted: the command names a credential file]"},
		{[]string{"sh", "-c", "cat .env"}, "[output omitted: the command names a credential file]"},
		{[]string{"go", "test", "./..."}, "SECRETLOOKING-OUTPUT"},
		{[]string{"cat", "environment.md"}, "SECRETLOOKING-OUTPUT"},
	}
	for _, tc := range cases {
		doc := exDoc(t, nil, strings.Join(exTurnWith(t, 1, "run",
			exCommandCall(t, "c1", tc.argv, nil), exResult(t, "c1", true, "SECRETLOOKING-OUTPUT\n")), ""))
		omitted := strings.HasPrefix(tc.want, "[output omitted")
		if got := strings.Contains(doc, tc.want); !got {
			t.Errorf("%q: the document does not contain %q:\n%s", tc.argv, tc.want, exSection(t, doc, "Commands"))
		}
		if omitted && strings.Contains(doc, "SECRETLOOKING-OUTPUT") {
			t.Errorf("%q: the omitted output is in the document", tc.argv)
		}
	}
}

// TestExportNoOutputFlag (test 21): with OmitOutput no output appears and every
// marker says "omitted by --no-output". Control: without it the output is there.
func TestExportNoOutputFlag(t *testing.T) {
	log := strings.Join(exTurnWith(t, 1, "run",
		exCommandCall(t, "c1", []string{"go", "test"}, nil), exResult(t, "c1", true, "OUTPUT-ONE\n"),
		exCommandCall(t, "c2", []string{"env"}, nil), exResult(t, "c2", true, "OUTPUT-TWO\n"),
		exCommandCall(t, "c3", []string{"cat", ".env"}, nil), exResult(t, "c3", true, "OUTPUT-THREE\n"),
	), "")
	doc := exDoc(t, &ExportOptions{OmitOutput: true}, log)
	exMustNotContain(t, doc, "OUTPUT-ONE", "OUTPUT-TWO", "OUTPUT-THREE")
	if n := strings.Count(doc, "[output omitted: omitted by --no-output]"); n != 3 {
		t.Errorf("%d markers say omitted by --no-output, want 3:\n%s", n, exSection(t, doc, "Commands"))
	}
	doc = exDoc(t, nil, log)
	exMustContain(t, doc, "OUTPUT-ONE")
	exMustNotContain(t, doc, "OUTPUT-TWO", "OUTPUT-THREE", "omitted by --no-output")
}
