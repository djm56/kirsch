package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/workspace"
)

// Unit tests of `kirsch run --shadow` (m8-d4 step D, design note section 11.4): the
// flag, the usage text, the start notices, the driver's call order and events, the
// hook layer in buildApp, the report writer and the report's exit handling. The
// end-to-end tests, with the real App and a scripted model, are in
// run_shadow_e2e_test.go.

// TestShadowFlagOnlyOnRun: parseRunFlags accepts --shadow once, in either dash form,
// and as --shadow=false; a repeated --shadow is refused as a repeated --approve is.
func TestShadowFlagOnlyOnRun(t *testing.T) {
	var out, errb bytes.Buffer
	for args, want := range map[string]bool{
		"--shadow":       true,
		"-shadow":        true,
		"--shadow=true":  true,
		"--shadow=false": false,
	} {
		f, done, err := parseRunFlags([]string{args, "task"}, &out, &errb)
		if err != nil || done || f.shadow.on != want || f.shadow.calls != 1 {
			t.Errorf("%s: on %v calls %d done %v err %v, want on %v and one call", args, f.shadow.on, f.shadow.calls, done, err, want)
		}
	}
	f, _, err := parseRunFlags([]string{"task"}, &out, &errb)
	if err != nil || f.shadow.on || f.shadow.calls != 0 {
		t.Errorf("no flag: on %v calls %d err %v, want off", f.shadow.on, f.shadow.calls, err)
	}
	for _, args := range [][]string{{"--shadow", "--shadow", "t"}, {"--shadow", "--shadow=false", "t"}} {
		errb.Reset()
		if _, _, err := parseRunFlags(args, &out, &errb); err == nil || !strings.Contains(err.Error(), "--shadow: given more than once") {
			t.Errorf("%v: err = %v, want a repeated-flag refusal", args, err)
		}
	}
	if _, _, err := parseRunFlags([]string{"--shadow=maybe", "t"}, &out, &errb); err == nil {
		t.Error("--shadow=maybe was accepted")
	}
}

// TestTUIDoesNotKnowShadow: the TUI's own flag set has no --shadow, so `kirsch
// --shadow` and `kirsch resume --shadow` are flag errors and no program starts. The
// flag exists only in parseRunFlags (design note section 7, The TUI).
func TestTUIDoesNotKnowShadow(t *testing.T) {
	for _, args := range [][]string{
		{"--shadow"},
		{"--shadow=true"},
		{"resume", "--shadow"},
		{"--workspace", t.TempDir(), "--shadow"},
	} {
		var stdout, stderr bytes.Buffer
		err := run(args, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error()+stderr.String(), "shadow") {
			t.Errorf("run(%v) = %v, want a flag error naming shadow", args, err)
		}
		if stdout.Len() != 0 {
			t.Errorf("run(%v) wrote to stdout: %q", args, stdout.String())
		}
	}
}

// TestShadowRunUsageListsShadow (and the usage part of TestShadowNoFileNotice): the
// help holds the flag line of design note section 7.1 exactly, including what to pass
// without a file, and -h prints it.
func TestShadowRunUsageListsShadow(t *testing.T) {
	const line = `  --shadow            propose patches and apply none: every command is refused, hooks do not run,
                      and the report lists the proposed patches. Without --approve every patch is
                      denied, so none is proposed and the run exits 4; pass --approve with a
                      file that answers patches.
`
	if !strings.Contains(runUsageText, line) {
		t.Errorf("runUsageText does not hold the --shadow flag line:\n%s", runUsageText)
	}
	var out, errb bytes.Buffer
	if _, done, err := parseRunFlags([]string{"-h"}, &out, &errb); err != nil || !done || !strings.Contains(out.String(), line) {
		t.Errorf("-h: err %v, done %v, holds the line %v", err, done, strings.Contains(out.String(), line))
	}
}

// TestShadowStartNotices: the first notice is always sent and the second only without
// an approval file; both keep the fixed prefix.
func TestShadowStartNotices(t *testing.T) {
	without := shadowStartNotices(false)
	with := shadowStartNotices(true)
	if len(without) != 2 || len(with) != 1 || without[0] != with[0] {
		t.Fatalf("notices = %q and %q, want two without a file and the first alone with one", without, with)
	}
	for _, n := range without {
		if !strings.HasPrefix(n, "shadow run: ") {
			t.Errorf("notice %q lacks the fixed prefix", n)
		}
	}
	if !strings.Contains(with[0], "patches are proposed and not applied, commands are refused, hooks are not run") {
		t.Errorf("first notice = %q", with[0])
	}
	if !strings.Contains(without[1], "no approval file") || !strings.Contains(without[1], "--approve <file>") || !strings.Contains(without[1], "kirsch run -h") {
		t.Errorf("second notice = %q, want the hint on what to pass", without[1])
	}
}

// TestShadowCallOrder (design note section 7, Call order): with a file the driver
// calls SetHeadless, SetShadow, SetApprovalFile, then the ids, session_started, the
// lock and the session start, then Submit. Without the flag SetShadow is never
// called. A SetShadow error closes the frontend and then the App, writes `kirsch
// run: shadow: ...`, exits 1, and sends nothing: no session_started, no lock, no
// Submit.
func TestShadowCallOrder(t *testing.T) {
	t.Run("with a file", func(t *testing.T) {
		h := newHarness(t, 0)
		h.cfg.Shadow = true
		h.cfg.ApprovalFile = testFile(t)
		h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
		h.run(t)
		want := []string{
			"SetHeadless", "SetShadow", "SetApprovalFile", "SetSessionID", "SetVersion", "SendEvent:session_started",
			"AcquireLock", "StartNewSession", "StartSession",
			"Submit", "WaitTurns", "SendEvent:barrier",
			"SendEvent:session_ended", "CloseFrontend", "Close",
		}
		if got := h.spy.Calls(); !slices.Equal(got, want) {
			t.Errorf("calls:\n got %v\nwant %v", got, want)
		}
	})
	t.Run("without a file", func(t *testing.T) {
		h := newHarness(t, 0)
		h.cfg.Shadow = true
		h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
		h.run(t)
		got := h.spy.Calls()
		if len(got) < 3 || got[0] != "SetHeadless" || got[1] != "SetShadow" || got[2] != "SetSessionID" || slices.Contains(got, "SetApprovalFile") {
			t.Errorf("calls = %v, want SetHeadless, SetShadow, SetSessionID and no SetApprovalFile", got)
		}
	})
	t.Run("not a shadow run", func(t *testing.T) {
		h := newHarness(t, 0)
		h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
		h.run(t)
		if slices.Contains(h.spy.Calls(), "SetShadow") {
			t.Errorf("calls = %v, want no SetShadow in a normal run", h.spy.Calls())
		}
	})
	for name, cause := range map[string]error{
		"not headless": app.ErrNotHeadless,
		"already set":  app.ErrShadowSet,
		"late":         app.ErrShadowLate,
	} {
		t.Run("SetShadow refused: "+name, func(t *testing.T) {
			h := newHarness(t, 0)
			var stderr syncBuf
			h.cfg.Stderr = &stderr
			h.cfg.Shadow = true
			h.cfg.ApprovalFile = testFile(t)
			h.spy.setShadowErr = cause
			res := h.run(t)
			want := []string{"SetHeadless", "SetShadow", "CloseFrontend", "Close"}
			if got := h.spy.Calls(); !slices.Equal(got, want) {
				t.Errorf("calls:\n got %v\nwant %v", got, want)
			}
			if res.Code != exitFailure || res.Status != statusError {
				t.Errorf("result = %+v, want exit 1 error", res)
			}
			if got := stderr.String(); !strings.HasPrefix(got, "kirsch run: shadow: ") || !strings.Contains(got, cause.Error()) {
				t.Errorf("stderr = %q, want a kirsch run: shadow: line naming the cause", got)
			}
			if out := h.out.String(); out != "" {
				t.Errorf("the stream holds %q, want nothing sent", out)
			}
		})
	}
	if errors.Is(app.ErrNotHeadless, app.ErrShadowSet) || errors.Is(app.ErrShadowSet, app.ErrShadowLate) || errors.Is(app.ErrShadowLate, app.ErrNotHeadless) {
		t.Error("the SetShadow sentinels are not distinct")
	}
}

// TestShadowSessionStartedAndEnded: in a shadow run session_started carries shadow
// true and session_ended carries the App's proposal count; without the flag they are
// false and 0 whatever the App reports, and both are always written.
func TestShadowSessionStartedAndEnded(t *testing.T) {
	for _, shadow := range []bool{true, false} {
		h := newHarness(t, 0)
		h.cfg.Shadow = shadow
		h.spy.proposed = 3
		h.spy.onSubmit = func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }
		h.run(t)
		ls := h.lines(t)
		first, last := ls[0], ls[len(ls)-1]
		wantProposed := 0.0
		if shadow {
			wantProposed = 3
		}
		if first.Type != "session_started" || first.Data["shadow"] != shadow {
			t.Errorf("shadow=%v: session_started data = %v", shadow, first.Data)
		}
		if last.Type != "session_ended" || last.Data["proposed"] != wantProposed {
			t.Errorf("shadow=%v: session_ended data = %v, want proposed %v", shadow, last.Data, wantProposed)
		}
	}
}

// TestShadowExitPrecedenceUnchanged: in a shadow run a refusal alone is 4 and 5, 3
// and 2 outrank it; a run with proposals and no refusal is 0; a signal outranks all.
func TestShadowExitPrecedenceUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name     string
		capUSD   float64
		refused  int
		submit   func(*spyApp)
		wantCode int
	}{
		{"proposals and no refusal", 0, 0, func(s *spyApp) { s.proposed = 2; s.obs.Send(event.TurnComplete{}) }, 0},
		{"a refusal alone", 0, 1, func(s *spyApp) { s.obs.Send(event.TurnComplete{}) }, 4},
		{"a refusal, then a provider error", 0, 1, func(s *spyApp) { s.obs.Send(event.TurnError{Kind: "turn_error", Message: "x"}) }, 5},
		{"a refusal, then max turns", 0, 1, func(s *spyApp) { s.obs.Send(event.TurnError{Kind: "max_turns_exceeded", Message: "x"}) }, 2},
		{"a refusal, then a budget overrun", 1, 1, func(s *spyApp) {
			s.obs.Send(event.SessionUsage{CostUSD: 1.5, CostState: "per_token"})
			s.obs.Send(event.TurnComplete{})
		}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.capUSD)
			h.cfg.Shadow = true
			h.spy.refused = tc.refused
			h.spy.onSubmit = tc.submit
			if res := h.run(t); res.Code != tc.wantCode {
				t.Errorf("code = %d, want %d", res.Code, tc.wantCode)
			}
		})
	}
	t.Run("a signal outranks a refusal", func(t *testing.T) {
		h := newHarness(t, 0)
		h.cfg.Shadow = true
		h.spy.refused = 1
		h.spy.waitEntered = make(chan struct{})
		h.spy.waitTurns = func(call int, ctx context.Context) error {
			if call == 1 {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		done := make(chan driveResult, 1)
		go func() { done <- drive(h.cfg) }()
		<-h.spy.waitEntered
		h.sigs <- syscall.SIGTERM
		if res := <-done; res.Code != exitSIGTERM {
			t.Errorf("code = %d, want %d", res.Code, exitSIGTERM)
		}
	})
}

// proposalOf builds the patch_proposed event of proposal n for report tests: one
// file, one added line, the given description and diff.
func proposalOf(n int, path, op, description, diff string) event.PatchProposed {
	return event.PatchProposed{
		N: n, Description: description,
		Paths: []string{path}, Ops: []string{op}, OldPaths: []string{""}, AfterSHA256: []string{"ab"},
		Added: 1, Removed: 0, Moves: []string{}, Overlaps: []string{},
		Diff: diff, DiffBytes: len(diff),
	}
}

// TestShadowPlainReport: the report's shape for two patches (a golden), with the
// header counts, the order, the paths with their operations, the line counts, a
// description, a move note, an overlap line and the fenced diffs.
func TestShadowPlainReport(t *testing.T) {
	first := event.PatchProposed{
		N: 1, Description: "Add a test for X",
		Paths: []string{"a.go", "a_test.go"}, Ops: []string{"modify", "create"}, OldPaths: []string{"", ""},
		Added: 12, Removed: 3,
		Moves: []string{"a.go hunk 2 applied at old line 40 (declared 38, offset +2)"}, Overlaps: []string{},
		Diff: "--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n+y\n", DiffBytes: 40,
	}
	second := event.PatchProposed{
		N: 2, Paths: []string{"b.go"}, Ops: []string{"rename"}, OldPaths: []string{"old.go"},
		Added: 2, Removed: 1, Overlaps: []string{"1"}, Moves: []string{},
		Diff: "rename from old.go\nrename to b.go\n", DiffBytes: 33,
	}
	f := shadowFacts{proposals: []event.PatchProposed{first, second}, refusedCommands: 1, refusedOther: 1}
	got := shadowReport(f, true, 2, 0)
	const want = "== kirsch shadow report ==\n" +
		"Shadow run: 2 patches proposed, none applied. Refused: 1 command, 0 patches, 1 other tool call.\n" +
		"Each patch was checked against the tree as it stood when it was proposed. The working tree and repository were not changed.\n" +
		"\n" +
		"[1] a.go (modify), a_test.go (create)  +12 -3\n" +
		"    Add a test for X\n" +
		"    a.go hunk 2 applied at old line 40 (declared 38, offset +2)\n" +
		"    ```diff\n" +
		"    --- a/a.go\n" +
		"    +++ b/a.go\n" +
		"    @@ -1 +1 @@\n" +
		"    -x\n" +
		"    +y\n" +
		"    ```\n" +
		"\n" +
		"[2] old.go -> b.go (rename)  +2 -1  overlaps [1]\n" +
		"    checked against the unchanged tree; it may not apply after [1]\n" +
		"    ```diff\n" +
		"    rename from old.go\n" +
		"    rename to b.go\n" +
		"    ```\n" +
		"== end of shadow report ==\n"
	if got != want {
		t.Errorf("report:\n%s\nwant:\n%s", got, want)
	}
}

// TestShadowReportWithNoProposals: the section says no patch was proposed, counts the
// patches the policy denied, and with no approval file repeats the hint; with a file
// the hint is absent. One proposal reads "1 patch", and an unconfirmed record is
// stated.
func TestShadowReportWithNoProposals(t *testing.T) {
	f := shadowFacts{denied: 2, refusedPatches: 1}
	got := shadowReport(f, false, 0, 0)
	for _, want := range []string{
		"Shadow run: 0 patches proposed, none applied. Refused: 0 commands, 3 patches, 0 other tool calls.", "no patch was proposed",
		"no approval file: every patch is denied and none is proposed; pass --approve with a patches answer",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
	if with := shadowReport(f, true, 0, 0); !strings.Contains(with, "no patch was proposed") || strings.Contains(with, "no approval file") {
		t.Errorf("with a file the hint must be absent:\n%s", with)
	}
	one := shadowReport(shadowFacts{proposals: []event.PatchProposed{proposalOf(1, "a.go", "modify", "", "d\n")}}, true, 1, 1)
	if !strings.Contains(one, "1 patch proposed") || !strings.Contains(one, "may hold up to 1 patch_proposed line more than are listed here") {
		t.Errorf("report:\n%s", one)
	}
}

// TestShadowReportCountsEveryRecordedProposal (review 5d, W1): the App counts a
// proposal before it queues the stream line, and a signal that reaches the
// root-cancel fallback makes the outbox discard queued lines, so the observer can
// see fewer proposals than the run recorded. The test runs drive with a spy App that
// recorded three proposals and delivers two of them (the second line is dropped), as
// the outbox does, then builds the report from the observer and the App's count the
// way startRun does and writes it through emitReportWith. The header gives the
// App's three, the report says one is recorded and not listed, and the list holds
// the two the stream carried. The control, where all three arrive, has no such line.
func TestShadowReportCountsEveryRecordedProposal(t *testing.T) {
	run := func(t *testing.T, deliver []int) string {
		t.Helper()
		h := newHarness(t, 0)
		h.cfg.Shadow = true
		h.cfg.ApprovalFile = testFile(t)
		h.spy.proposed = 3
		h.spy.onSubmit = func(s *spyApp) {
			for _, n := range deliver {
				s.obs.Send(proposalOf(n, "f"+string(rune('0'+n))+".go", "modify", "", "d\n"))
			}
			s.obs.Send(event.TurnComplete{})
		}
		res := h.run(t)
		list := shadowReport(h.obs.ShadowFacts(), true, h.spy.ProposedCount(), 0)
		var stdout bytes.Buffer
		emitReportWith(res, h.sink.Report(), list, &stdout, io.Discard)
		return stdout.String()
	}

	got := run(t, []int{1, 3})
	for _, want := range []string{
		"Shadow run: 3 patches proposed, none applied.",
		"1 patch recorded in the session file but not listed here: the output stream did not carry them to the end of the run.",
		"[1] f1.go (modify)", "[3] f3.go (modify)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
	// The root-cancel fallback also runs when the output stream fails, so the line
	// names no single cause (review 5d-p, W-a).
	if strings.Contains(got, "signal") {
		t.Errorf("the report names a signal as the one cause:\n%s", got)
	}
	if strings.Contains(got, "[2] f2.go") {
		t.Errorf("report lists the proposal whose line was dropped:\n%s", got)
	}

	control := run(t, []int{1, 2, 3})
	if !strings.Contains(control, "Shadow run: 3 patches proposed") || strings.Contains(control, "not listed here") {
		t.Errorf("control: every line arrived, but the report says one is missing:\n%s", control)
	}

	// Nothing arrived at all: the header still gives the count and the report does
	// not claim that no patch was proposed.
	none := run(t, nil)
	if !strings.Contains(none, "Shadow run: 3 patches proposed") || !strings.Contains(none, "3 patches recorded in the session file but not listed here") || strings.Contains(none, "no patch was proposed") {
		t.Errorf("no lines arrived:\n%s", none)
	}
}

// TestShadowReportScrubsTheDiff: an escape sequence and a carriage return in a diff,
// a description and a path do not reach the report as they are.
func TestShadowReportScrubsTheDiff(t *testing.T) {
	p := proposalOf(1, "a\x1b[31m.go", "modify", "desc\x1b[2Jtext\r\nline", "-a\r\n+b\x1b]0;title\x07\n\x01end\n")
	got := shadowReport(shadowFacts{proposals: []event.PatchProposed{p}}, true, 1, 0)
	if strings.ContainsAny(got, "\x1b\r\x07\x01") {
		t.Errorf("the report holds a control character: %q", got)
	}
	if !strings.Contains(got, "desctext") || !strings.Contains(got, "+b") {
		t.Errorf("the report lost the text around the escapes:\n%s", got)
	}
}

// TestShadowReportFenceBeatsBackticks: a diff holding a run of four backticks is
// fenced with five or more; a diff with none is fenced with three.
func TestShadowReportFenceBeatsBackticks(t *testing.T) {
	if got := fenceFor("plain\n"); got != "```" {
		t.Errorf("fence for a plain diff = %q, want three", got)
	}
	diff := "+````\n+```\n+`\n"
	if got := fenceFor(diff); got != "`````" {
		t.Errorf("fence for a diff with four backticks = %q, want five", got)
	}
	report := shadowReport(shadowFacts{proposals: []event.PatchProposed{proposalOf(1, "a.go", "modify", "", diff)}}, true, 1, 0)
	if !strings.Contains(report, "    `````diff\n") || !strings.Contains(report, "\n    `````\n") {
		t.Errorf("the block is not fenced with five backticks:\n%s", report)
	}
}

// TestShadowReportCap: past 256 KiB of diff text in all, a patch keeps its header and
// says its diff is not shown, and the heading says how many; a patch that fits after
// a hidden one is still shown.
func TestShadowReportCap(t *testing.T) {
	big := strings.Repeat("x", 200<<10)
	huge := strings.Repeat("y", 100<<10)
	small := "tiny\n"
	f := shadowFacts{proposals: []event.PatchProposed{
		proposalOf(1, "a.go", "modify", "", big),
		proposalOf(2, "b.go", "modify", "", huge),
		proposalOf(3, "c.go", "modify", "", small),
	}}
	got := shadowReport(f, true, 3, 0)
	if !strings.Contains(got, "diffs of 1 patch not shown (report cap 256 KiB)") {
		t.Errorf("heading lacks the cap line:\n%.400s", got)
	}
	if !strings.Contains(got, "[2] b.go (modify)  +1 -0\n    (diff not shown here: 102400 bytes; the full diff is in the session file)\n") {
		t.Errorf("patch 2 does not say its diff is not shown")
	}
	if strings.Contains(got, huge) || !strings.Contains(got, big) || !strings.Contains(got, small) {
		t.Error("the shown and hidden diffs are not the ones the cap rule says")
	}
	if n := strings.Count(got, "(diff not shown here"); n != 1 {
		t.Errorf("%d diffs hidden, want 1", n)
	}
}

// TestShadowReportCapMeasuresScrubbedText (review 5d, S2): the cap is on what is
// printed. A diff of control characters is 100 KiB in the session file and takes two
// bytes a character (a bullet) once scrubbed, so with the plain diff before it the
// printed text passes the 256 KiB cap though the raw sizes (200 KiB in all) do not;
// the report hides it whole. The plain diff of the same raw size is shown.
func TestShadowReportCapMeasuresScrubbedText(t *testing.T) {
	controls := strings.Repeat("\x01", 100<<10)
	plain := strings.Repeat("x", 100<<10)
	f := shadowFacts{proposals: []event.PatchProposed{
		proposalOf(1, "a.go", "modify", "", plain),
		proposalOf(2, "b.go", "modify", "", controls),
	}}
	got := shadowReport(f, true, 2, 0)
	if !strings.Contains(got, "diffs of 1 patch not shown (report cap 256 KiB)") {
		t.Errorf("the scrubbed diff was measured by its raw size:\n%.400s", got)
	}
	if !strings.Contains(got, "[2] b.go (modify)  +1 -0\n    (diff not shown here: 102400 bytes;") || !strings.Contains(got, plain) {
		t.Errorf("the control-character diff is not the one hidden")
	}
	if len(got) > reportDiffCap+10<<10 {
		t.Errorf("the report is %d bytes, over the cap plus its headers", len(got))
	}
}

// failAfter is a writer that fails every write.
type failAfter struct{}

func (failAfter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// TestShadowReportOnInterruptedRun (design note section 8): after a signal the
// proposals are still listed on standard output and the model's text is not, and the
// exit code stays the signal's, even when the write of the list fails. For a run that
// ended otherwise, a failed write is an output failure.
func TestShadowReportOnInterruptedRun(t *testing.T) {
	list := "== kirsch shadow report ==\nbody\n== end of shadow report ==\n"
	var stdout, stderr bytes.Buffer
	res := driveResult{Code: exitInterrupted, Status: statusInterrupted}
	if got := emitReportWith(res, "partial text", list, &stdout, &stderr); got != exitInterrupted {
		t.Errorf("code = %d, want 130", got)
	}
	if stdout.String() != list {
		t.Errorf("stdout = %q, want the list only", stdout.String())
	}
	if got := emitReportWith(res, "partial text", list, failAfter{}, io.Discard); got != exitInterrupted {
		t.Errorf("a failed write after a signal: code = %d, want the signal's 130", got)
	}
	done := driveResult{Code: exitDone, Status: statusDone}
	if got := emitReportWith(done, "text", list, failAfter{}, io.Discard); got != exitFailure {
		t.Errorf("a failed write after a normal end: code = %d, want 1", got)
	}
	stdout.Reset()
	if got := emitReportWith(done, "text", list, &stdout, io.Discard); got != exitDone || stdout.String() != "text\n"+list {
		t.Errorf("a normal end: code %d, stdout %q, want the text and then the list", got, stdout.String())
	}
}

// TestShadowObserverCollectsProposalsAndRefusals: the observer keeps each
// patch_proposed event in order, counts refusals by the kind the App reports, and
// says a progress line for a proposal.
func TestShadowObserverCollectsProposalsAndRefusals(t *testing.T) {
	var progress syncBuf
	h := newHarness(t, 0)
	o := newObserver(h.obs.inner, 0, &progress)
	o.Send(proposalOf(1, "a.go", "modify", "", "d\n"))
	o.Send(proposalOf(2, "b.go", "create", "", "d\n"))
	o.Refused("policy", "command: shadow mode: run_command is refused")
	o.Refused("policy", "command: shadow mode: run_command is refused")
	o.Refused("policy", "patch: path is outside the workspace")
	o.Refused("policy", "tool: shadow mode: git_diff is refused")
	o.stopProgress(1e9)
	f := o.ShadowFacts()
	if len(f.proposals) != 2 || f.proposals[0].N != 1 || f.proposals[1].N != 2 {
		t.Errorf("proposals = %+v", f.proposals)
	}
	if f.refusedCommands != 2 || f.refusedPatches != 1 || f.refusedOther != 1 {
		t.Errorf("refusals = %d commands, %d patches, %d other; want 2, 1, 1", f.refusedCommands, f.refusedPatches, f.refusedOther)
	}
	if !strings.Contains(progress.String(), "kirsch: patch proposed #1: a.go\n") || !strings.Contains(progress.String(), "kirsch: patch proposed #2: b.go\n") {
		t.Errorf("progress = %q", progress.String())
	}
}

// TestShadowStartCheckEmptyWorkspaceRoot (review 7-c, S2) pins the split in
// shadowStartCheck between the workspace, which is always checked, and the two git
// directories, which are skipped when "" (not a repository). A workspace with an empty
// canonical root is an error that refuses the start, not a skip; a folder that is not
// a repository, with a real root and every path outside it, starts.
func TestShadowStartCheckEmptyWorkspaceRoot(t *testing.T) {
	cases := []struct {
		name    string
		root    func(t *testing.T) string
		wantErr bool
	}{
		{"empty root", func(*testing.T) string { return "" }, true},
		{"root that does not exist", func(t *testing.T) string { return filepath.Join(t.TempDir(), "gone") }, true},
		{"control: a real root, not a repository", func(t *testing.T) string { return t.TempDir() }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolatedEnv(t)
			home, err := os.UserHomeDir()
			if err != nil {
				t.Fatal(err)
			}
			cfg := config.Defaults()
			cfg.Session.StorageDir = filepath.Join(t.TempDir(), "state")
			root := tc.root(t)
			ws := &workspace.Workspace{Root: root, CanonicalRoot: root, IsGit: false}
			err = shadowStartCheck(ws, cfg, home)
			switch {
			case tc.wantErr && err == nil:
				t.Error("shadowStartCheck passed, want a refusal")
			case tc.wantErr && !strings.Contains(err.Error(), "lies inside the workspace: stat "):
				// The message names the workspace as the place it could not judge.
				t.Errorf("error = %v, want one saying it cannot tell whether the path lies inside the workspace", err)
			case !tc.wantErr && err != nil:
				t.Errorf("shadowStartCheck = %v, want nil", err)
			}
		})
	}
}

// TestShadowBuildAppHooksClearedAfterResolve (layer 2 alone, design note section 6): a
// session_start hook in the global config reaches the App through buildApp, and the
// shadow adjust function, which runs after ResolveHooks, leaves cfg.Hooks empty and
// the App with no session_start hook. Two controls pin the finding of review 3:
// buildApp with no adjust keeps the hook, and clearing cfg.Hooks before buildApp
// still leaves it, because ResolveHooks rebuilds the list from the config's layers.
func TestShadowBuildAppHooksClearedAfterResolve(t *testing.T) {
	ws, _ := repoWS(t)
	cfgHome := isolatedEnv(t)
	writeUserConfig(t, cfgHome, "[[hooks]]\nname = \"start\"\nevent = \"session_start\"\nrun = [\"true\"]\n")
	home, _ := os.UserHomeDir()

	build := func(t *testing.T, before func(*config.Config), adjust ...func(*config.Config)) (hooks int, hasStart bool) {
		t.Helper()
		cfg, warnings, err := loadStartConfig(ws, home)
		if err != nil {
			t.Fatal(err)
		}
		if before != nil {
			before(&cfg)
		}
		a, _, _ := buildApp(ws, &cfg, warnings, telemetry.Disabled(), adjust...)
		t.Cleanup(a.Close)
		return len(cfg.Hooks), a.HasSessionStartHook()
	}

	if n, has := build(t, nil); n != 1 || !has {
		t.Fatalf("control: buildApp with no adjust: %d hooks, session_start hook %v, want 1 and true", n, has)
	}
	if n, has := build(t, func(c *config.Config) { c.Hooks = nil }); n != 1 || !has {
		t.Errorf("control: clearing before buildApp: %d hooks, session_start hook %v, want 1 and true (ResolveHooks rebuilds)", n, has)
	}
	// What startRun passes to buildApp: runAdjusts. A shadow run's list empties the
	// hooks; a run that is not shadow keeps them, so the test can fail either way.
	shadow := runFlags{shadow: shadowFlag{on: true, calls: 1}, maxTurns: 3, maxTurnsSet: true}
	if n, has := build(t, nil, runAdjusts(shadow)...); n != 0 || has {
		t.Errorf("with the adjust functions of a shadow run: %d hooks, session_start hook %v, want 0 and false", n, has)
	}
	if n, has := build(t, nil, runAdjusts(runFlags{maxTurns: 3, maxTurnsSet: true})...); n != 1 || !has {
		t.Errorf("control: the adjust functions of a run that is not shadow: %d hooks, session_start hook %v, want 1 and true", n, has)
	}
}
