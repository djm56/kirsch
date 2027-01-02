//go:build !windows

package main

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// End-to-end tests of the verify-before-done nudge in `kirsch run` (m8-d8 step 4e,
// design tests 18 to 21): the real App, the real JSON frontend and the real driver,
// against a scripted model on a loopback port. Nothing is stubbed but the model.

// nudgeTail is what the stream ends with after the model's last reply when a nudge
// is due: the reply's text and usage lines, the nudge, then the end of the turn and
// of the session (design 3.2: after usage and session_usage, before turn_complete).
var nudgeTail = []string{"text", "usage", "session_usage", "nudge", "turn_complete", "session_ended"}

// sessionEnd returns the data of the run's last line, which must be session_ended.
func sessionEnd(t *testing.T, res runResult) map[string]any {
	t.Helper()
	end := res.lines[len(res.lines)-1]
	if end.Type != "session_ended" {
		t.Fatalf("last line = %+v, want session_ended\n%s", end, res.stdout)
	}
	return end.Data
}

// lastText returns the text of the run's last "text" line, the plain-mode report.
func lastText(t *testing.T, res runResult) string {
	t.Helper()
	texts := res.ofType("text")
	if len(texts) == 0 {
		t.Fatalf("no text line\n%s", res.stdout)
	}
	return fmt.Sprint(texts[len(texts)-1].Data["text"])
}

// outcomeOf is the part of a run that a nudge must never change: its exit code, the
// status and turn count of session_ended, and the model's final report.
type outcomeOf struct {
	code   int
	status string
	turns  float64
	report string
}

// outcome reads outcomeOf from a finished --json run.
func outcome(t *testing.T, res runResult) outcomeOf {
	t.Helper()
	end := sessionEnd(t, res)
	turns, _ := end["turns"].(float64)
	return outcomeOf{res.code, fmt.Sprint(end["status"]), turns, lastText(t, res)}
}

// TestRunNudgeEventOnly (m8-d8 test 18): a run that applies one approved patch and
// ends with text writes exactly one nudge line, after the reply's text, usage and
// session_usage lines and before turn_complete, with the three fields of design 3.2
// (reason unverified_patches, patches 1, command [] as none is configured), exit 0,
// status done and one turn; the session file holds one nudge line. The same run with
// an approved run_command after the patch has no nudge, and its exit code, status,
// turns and final report equal the first run's: the nudge changes none of them.
// Controls: a denied patch exits 4 with no nudge; an applied patch and then a denied
// run_command has a nudge (a denied command did not run) and still exits 4, so a
// nudge neither makes nor hides a failure code. The session file's nudge line is
// checked for its turn (1) and for having no command key when none is configured.
//
// What the comparison proves: the final report is the same text in both runs because
// the fake model's last reply is fixed, so the report cannot differ and is not
// evidence. The comparison rests on the exit code, the status and the turn count,
// which come from the product.
func TestRunNudgeEventOnly(t *testing.T) {
	deniedPatchPolicy := "[commands]\nallow = [\"ls\"]\n"
	rows := []struct {
		name   string
		policy string
		script []modelTurn
		nudge  bool
		code   int
		status string
	}{
		{"patch then text", allowLsAndPatches, []modelTurn{{calls: []modelCall{patchA()}}}, true, exitDone, "done"},
		{"patch then command", allowLsAndPatches, []modelTurn{{calls: []modelCall{patchA()}}, {calls: []modelCall{runCmd("ls")}}}, false, exitDone, "done"},
		{"denied patch (control)", deniedPatchPolicy, []modelTurn{{calls: []modelCall{patchA()}}}, false, exitDenied, "denied"},
		{"patch then denied command (control)", allowLsAndPatches, []modelTurn{{calls: []modelCall{patchA()}}, {calls: []modelCall{runCmd("git", "status")}}}, true, exitDenied, "denied"},
	}
	got := map[string]outcomeOf{}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			storage := t.TempDir()
			e := newE2E(t, storageConfig(storage), tc.script...)
			res := e.run("--approve", e.policyFile(tc.policy))
			if res.code != tc.code {
				t.Fatalf("code = %d, want %d\nstderr:\n%s\nstdout:\n%s", res.code, tc.code, res.stderr, res.stdout)
			}
			out := outcome(t, res)
			if out.status != tc.status || out.turns != 1 {
				t.Errorf("session_ended: status %q turns %v, want %q and 1", out.status, out.turns, tc.status)
			}
			got[tc.name] = out

			types := res.lineTypeList()
			nudges := res.ofType("nudge")
			file := sessionLines(t, storage, "nudge")
			if !tc.nudge {
				if len(nudges) != 0 || len(file) != 0 {
					t.Errorf("nudge lines: stream %d, session file %d, want none\n%v", len(nudges), len(file), types)
				}
				return
			}
			if len(nudges) != 1 || len(file) != 1 {
				t.Fatalf("nudge lines: stream %d, session file %d, want one each\n%v", len(nudges), len(file), types)
			}
			// The order of design 3.2: the reply's own lines, then the nudge, then the
			// end of the turn and of the session.
			if len(types) < len(nudgeTail) || !slices.Equal(types[len(types)-len(nudgeTail):], nudgeTail) {
				t.Errorf("the stream ends %v, want it to end %v", types, nudgeTail)
			}
			d := nudges[0].Data
			if d["reason"] != "unverified_patches" || d["patches"] != float64(1) {
				t.Errorf("nudge data = %+v, want reason unverified_patches and patches 1", d)
			}
			if cmd, ok := d["command"].([]any); !ok || len(cmd) != 0 {
				t.Errorf("nudge command = %#v, want [] (none configured)", d["command"])
			}
			if len(d) != 3 {
				t.Errorf("nudge data = %+v, want exactly reason, patches and command", d)
			}
			if file[0]["patches"] != float64(1) || file[0]["turn"] != float64(1) {
				t.Errorf("session nudge line = %+v, want patches 1 and turn 1", file[0])
			}
			// No command is configured, so the line leaves the key out (omitempty).
			if _, has := file[0]["command"]; has {
				t.Errorf("session nudge line = %+v, want no command key when none is configured", file[0])
			}
		})
	}
	// The same task with and without the nudge: nothing a consumer reads differs.
	if a, b := got["patch then text"], got["patch then command"]; a != b {
		t.Errorf("with a nudge %+v, without %+v: code, status, turns and report must be equal", a, b)
	}
}

// TestNudgeStreamScrubbed (m8-d8 test 19): the configured test command reaches the
// stream as the operator wrote it, and a hostile one does not reach it at all. A
// command with a space and a quote in its elements comes through as the same argv, in
// a stream with no escape byte. A command holding an escape sequence and a newline
// is refused at load, because checkVerifyCommand rejects control, format and
// U+2028/U+2029 characters: the load gives a notice line that names
// verify.test_command (asserted here), no command is configured, the nudge line
// holds [], and the stream still holds no escape byte and no raw newline inside a
// line (the no-raw-newline check comes from e.run's JSON parse, which fails on a
// line that is split). The global config check and jsonfe's scrub are two layers, and the scrub
// itself is pinned for every string field of every type in internal/jsonfe
// (TestEveryStringFieldIsScrubbed). An escape in the command cannot be set through
// the file, so this end-to-end test cannot send one to the scrub directly. It can
// send U+FFFD, which the config check accepts (it is neither a control nor a format
// character) and textsafe.Scrub replaces with "·": the row with "a\uFFFDb" proves
// the stream scrub end to end, and fails if the Command field skips Scrub.
func TestNudgeStreamScrubbed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		toml   string
		want   []string
		notice bool // the load must give a notice that names verify.test_command
	}{
		{"plain command", `["go", "test", "-run", "A B", "say \"hi\""]`, []string{"go", "test", "-run", "A B", `say "hi"`}, false},
		{"hostile command refused (control for the layer)", `["go", "test\u001b[31m", "a\nb"]`, []string{}, true},
		{"replacement character scrubbed in the stream", `["go", "a\uFFFDb"]`, []string{"go", "a·b"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newE2E(t, "[verify]\ntest_command = "+tc.toml+"\n", modelTurn{calls: []modelCall{patchA()}})
			res := e.run("--approve", e.policyFile(allowLsAndPatches))
			if res.code != exitDone {
				t.Fatalf("code = %d\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
			}
			if strings.Contains(res.stdout, "\x1b") {
				t.Errorf("the stream holds an escape byte:\n%q", res.stdout)
			}
			named := 0
			for _, n := range res.ofType("notice") {
				if strings.Contains(fmt.Sprint(n.Data["text"]), "verify.test_command") {
					named++
				}
			}
			if tc.notice && named != 1 {
				t.Errorf("notice lines naming verify.test_command = %d, want 1\n%s", named, res.stdout)
			}
			if !tc.notice && named != 0 {
				t.Errorf("notice lines naming verify.test_command = %d, want none for a valid command\n%s", named, res.stdout)
			}
			nudges := res.ofType("nudge")
			if len(nudges) != 1 {
				t.Fatalf("nudge lines = %d, want 1\n%s", len(nudges), res.stdout)
			}
			var got []string
			cmd, _ := nudges[0].Data["command"].([]any)
			for _, c := range cmd {
				got = append(got, fmt.Sprint(c))
			}
			if got == nil {
				got = []string{}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("nudge command = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestNoNudgeNoChange (m8-d8 test 20): a run that applies no patch writes the stream
// types of TestRunNoHooksUnchanged (oneTurnRunTypes, the same list, so this check
// fails if a nudge line appears) and a session file with no nudge line; in plain mode
// standard output is the model's last text and standard error says nothing about a
// nudge. It pins the shape of a run with no patch. It does not prove nothing else
// moved: no golden file of the stream bytes exists (session_started carries values
// that change per run), and one recorded after the change would prove nothing.
// Control: the same run with an approved patch has a nudge line, and its plain-mode
// output is still the model's last text. Its standard error is exactly the progress
// lines of the patch, its approval and the end (unexpectedPatchedStderr), so a
// nudge line added there, in any wording, fails the test; the words of the card are
// also looked for (mentionsNudge).
func TestNoNudgeNoChange(t *testing.T) {
	storage := t.TempDir()
	e := newE2E(t, storageConfig(storage))
	res := e.run()
	if res.code != exitDone {
		t.Fatalf("code = %d\nstderr:\n%s", res.code, res.stderr)
	}
	if types := res.lineTypeList(); !slices.Equal(types, oneTurnRunTypes) {
		t.Errorf("lines = %v, want %v (the lines of a one-turn run with no patch)", types, oneTurnRunTypes)
	}
	if n := sessionLines(t, storage, "nudge"); len(n) != 0 {
		t.Errorf("the session file holds %d nudge lines, want none", len(n))
	}

	plainOut, plainErr := runPlain(t, e)
	if plainOut != "All done.\n" {
		t.Errorf("plain report = %q, want the model's last text", plainOut)
	}
	if mentionsNudge(plainErr) {
		t.Errorf("plain standard error mentions a nudge:\n%s", plainErr)
	}

	// Control: an applied patch writes the line, and plain mode still prints only the
	// report on standard output and no nudge line on standard error.
	ctlStorage := t.TempDir()
	ctl := newE2E(t, storageConfig(ctlStorage), modelTurn{calls: []modelCall{patchA()}})
	cres := ctl.run("--approve", ctl.policyFile(allowLsAndPatches))
	if cres.code != exitDone || len(cres.ofType("nudge")) != 1 {
		t.Fatalf("control: code %d, %d nudge lines, want 0 and 1\n%s", cres.code, len(cres.ofType("nudge")), cres.stdout)
	}
	if n := sessionLines(t, ctlStorage, "nudge"); len(n) != 1 {
		t.Errorf("control: the session file holds %d nudge lines, want 1", len(n))
	}
	pctl := newE2E(t, "", modelTurn{calls: []modelCall{patchA()}})
	pout, perr := runPlain(t, pctl, "--approve", pctl.policyFile(allowLsAndPatches))
	if pout != "All done.\n" {
		t.Errorf("control: plain report = %q, want the model's last text", pout)
	}
	if mentionsNudge(perr) {
		t.Errorf("control: plain standard error mentions a nudge:\n%s", perr)
	}
	// The stronger form: the patched run's standard error is exactly the progress
	// lines of the patch, its approval and the end, so a line the nudge added (with
	// any wording) would be an extra line and fail here. The model's script is fixed,
	// so this has no timing in it.
	if extra := unexpectedPatchedStderr(perr); len(extra) != 0 {
		t.Errorf("control: plain standard error of a patched run has lines no patched run should have: %q\nfull:\n%s", extra, perr)
	}
}

// patchedPlainStderrPrefixes are the progress lines of the plain run that applies
// one patch approved by the policy file and then ends with text, in order. A line
// must start with the prefix at the same position. The line that names the
// approval file is not listed: its path holds the test's own name, and
// unexpectedPatchedStderr skips it.
var patchedPlainStderrPrefixes = []string{
	"kirsch: notice: approval file loaded: ",
	"kirsch: tool apply_patch",
	"kirsch: approval requested: ",
	"kirsch: approval granted (policy-file)",
	"kirsch: done (exit 0)",
}

// unexpectedPatchedStderr returns the lines of a plain run's standard error, apart
// from the approval-file path line, that are not the expected progress lines of
// patchedPlainStderrPrefixes (same lines, same order). A missing line is reported
// too, so a change to the progress lines is seen and not hidden.
func unexpectedPatchedStderr(stderr string) []string {
	var lines []string
	for _, l := range strings.Split(stderr, "\n") {
		if l == "" || strings.HasPrefix(l, "kirsch: approval file ") {
			continue
		}
		lines = append(lines, l)
	}
	var bad []string
	for i, l := range lines {
		if i >= len(patchedPlainStderrPrefixes) || !strings.HasPrefix(l, patchedPlainStderrPrefixes[i]) {
			bad = append(bad, l)
		}
	}
	if len(lines) < len(patchedPlainStderrPrefixes) {
		bad = append(bad, fmt.Sprintf("only %d progress lines, want %d", len(lines), len(patchedPlainStderrPrefixes)))
	}
	return bad
}

// mentionsNudge reports whether a plain-mode standard error says "nudge", or holds
// words of the card's own text, in a progress line. The line that names the
// approval file is skipped: its path holds the test's own name.
func mentionsNudge(stderr string) bool {
	for _, l := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(l, "kirsch: approval file ") {
			continue
		}
		low := strings.ToLower(l)
		for _, w := range []string{"nudge", "no command has run since", "patches applied", "patch applied", "test command", "[verify]"} {
			if strings.Contains(low, w) {
				return true
			}
		}
	}
	return false
}

// runPlain runs e's task without --json and returns standard output and standard
// error. Extra args go before the task.
func runPlain(t *testing.T, e *e2e, args ...string) (stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	full := append([]string{"--workspace", e.repo}, args...)
	full = append(full, "do the task")
	if code := runCommand(full, strings.NewReader(""), &out, &errb); code != exitDone {
		t.Fatalf("plain run: code = %d\nstderr:\n%s", code, errb.String())
	}
	return out.String(), errb.String()
}

// TestShadowRunNoNudge (m8-d8 test 21): a --shadow run whose proposals the approval
// file approves applies nothing, so it writes no nudge line to the stream or the
// session file, which holds other lines (turn.completed), and the run exits done
// (the proposal was approved, so the test exercises what it is for). Control: the
// same task and file without --shadow applies the patch and writes one.
func TestShadowRunNoNudge(t *testing.T) {
	policy := "[patches]\nlevel = \"edits\"\npaths = [\"**\"]\n"

	storage := t.TempDir()
	e := newE2E(t, storageConfig(storage), modelTurn{calls: []modelCall{patchA()}})
	res := e.run("--shadow", "--approve", e.policyFile(policy))
	// The approval file approves the proposal, so the run is done. Accepting
	// exitDenied as well would let the test pass with the proposal refused, without
	// testing what it is for.
	if res.code != exitDone {
		t.Fatalf("shadow run: code = %d, want %d (the proposal approved)\nstderr:\n%s\nstdout:\n%s", res.code, exitDone, res.stderr, res.stdout)
	}
	if len(res.ofType("patch_proposed")) == 0 {
		t.Fatalf("shadow run: no patch_proposed line, so the test did not exercise a shadow patch\n%s", res.stdout)
	}
	if n := res.ofType("nudge"); len(n) != 0 {
		t.Errorf("shadow run: %d nudge lines, want none", len(n))
	}
	// The session file must hold other lines, or "no nudge line" would also be true
	// of a file that was never written.
	if other := sessionLines(t, storage, "turn.completed"); len(other) == 0 {
		t.Fatalf("shadow run: the session file holds no turn.completed line, so it was not read")
	}
	if n := sessionLines(t, storage, "nudge"); len(n) != 0 {
		t.Errorf("shadow run: the session file holds %d nudge lines, want none", len(n))
	}

	ctlStorage := t.TempDir()
	ctl := newE2E(t, storageConfig(ctlStorage), modelTurn{calls: []modelCall{patchA()}})
	cres := ctl.run("--approve", ctl.policyFile(policy))
	if cres.code != exitDone {
		t.Fatalf("control: code = %d\nstderr:\n%s\nstdout:\n%s", cres.code, cres.stderr, cres.stdout)
	}
	if n := cres.ofType("nudge"); len(n) != 1 {
		t.Errorf("control: %d nudge lines, want 1", len(n))
	}
	if n := sessionLines(t, ctlStorage, "nudge"); len(n) != 1 {
		t.Errorf("control: the session file holds %d nudge lines, want 1", len(n))
	}
}
