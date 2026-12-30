package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/workspace"
)

// TestExitCodeMapping checks each exit code of the milestone's list against the
// outcome that produces it, and the precedence between them: 5, 3 and 2 win over
// 4, and 4 wins over 0 (hooks design D13). It fails if any row of exitCodeFor is
// removed or reordered.
func TestExitCodeMapping(t *testing.T) {
	done := runOutcome{Completed: true}
	cases := []struct {
		name string
		o    runOutcome
		cap  float64
		want int
	}{
		{"done", done, 0, exitDone},
		{"max turns", runOutcome{TurnErrKind: "max_turns_exceeded"}, 0, exitMaxTurns},
		{"budget refused", runOutcome{Completed: true, BudgetRefused: true}, 5, exitBudget},
		{"budget overrun", runOutcome{Completed: true, CostUSD: 2, PerToken: true}, 1, exitBudget},
		{"cost above a cap on a flat model is not a budget stop", runOutcome{Completed: true, CostUSD: 2}, 1, exitDone},
		{"cost with no cap", runOutcome{Completed: true, CostUSD: 2, PerToken: true}, 0, exitDone},
		{"denied", runOutcome{Completed: true, Denied: 1}, 0, exitDenied},
		{"provider in turn", runOutcome{TurnErrKind: "turn_error"}, 0, exitProvider},
		{"provider auth", runOutcome{TurnErrKind: "auth"}, 0, exitProvider},
		{"provider client", runOutcome{TurnErrKind: "provider"}, 0, exitProvider},
		{"provider beats budget", runOutcome{TurnErrKind: "turn_error", BudgetRefused: true}, 5, exitProvider},
		{"budget beats max turns", runOutcome{TurnErrKind: "max_turns_exceeded", BudgetRefused: true}, 5, exitBudget},
		{"max turns beats denied", runOutcome{TurnErrKind: "max_turns_exceeded", Denied: 2}, 0, exitMaxTurns},
		{"denied beats other failure", runOutcome{Denied: 1, Cancelled: true}, 0, exitDenied},
		{"config error", runOutcome{TurnErrKind: "config"}, 0, exitFailure},
		{"context overflow", runOutcome{TurnErrKind: "context_overflow"}, 0, exitFailure},
		{"infrastructure error after a complete turn", runOutcome{Completed: true, Errored: true}, 0, exitFailure},
		{"cancelled with no signal", runOutcome{Cancelled: true}, 0, exitFailure},
		{"no turn end seen", runOutcome{}, 0, exitFailure},
	}
	for _, tc := range cases {
		if got := exitCodeFor(tc.o, tc.cap); got != tc.want {
			t.Errorf("%s: exitCodeFor = %d, want %d", tc.name, got, tc.want)
		}
	}
	// The listed codes, spelled out, so a renumbered constant fails here.
	for got, want := range map[int]int{exitDone: 0, exitFailure: 1, exitMaxTurns: 2, exitBudget: 3, exitDenied: 4, exitProvider: 5, exitInterrupted: 130, exitSIGHUP: 129, exitSIGTERM: 143} {
		if got != want {
			t.Errorf("exit constant = %d, want %d", got, want)
		}
	}
	if signalExitCode(syscall.SIGINT) != 130 || signalExitCode(syscall.SIGTERM) != 143 || signalExitCode(syscall.SIGHUP) != 129 {
		t.Error("signalExitCode: want 130, 143, 129 for SIGINT, SIGTERM, SIGHUP")
	}
}

// TestExitCodeForReadOnly (m85-d9 step B, H4): a run that entered read-only state is
// 4 over 0 and over 1, as a denial is, while 5, 3 and 2 still win. The control column
// is the same outcome with ReadOnly false. It fails if the ReadOnly case leaves
// exitCodeFor, or sits above the 5, 3 and 2 cases.
func TestExitCodeForReadOnly(t *testing.T) {
	cases := []struct {
		name string
		o    runOutcome
		cap  float64
		want int // with ReadOnly set
		ctl  int // with ReadOnly cleared
	}{
		{"complete turn", runOutcome{Completed: true}, 0, exitDenied, exitDone},
		{"turn that did not complete", runOutcome{}, 0, exitDenied, exitFailure},
		{"infrastructure error", runOutcome{Completed: true, Errored: true}, 0, exitDenied, exitFailure},
		{"provider error", runOutcome{TurnErrKind: "turn_error"}, 0, exitProvider, exitProvider},
		{"budget", runOutcome{Completed: true, BudgetRefused: true}, 5, exitBudget, exitBudget},
		{"max turns", runOutcome{TurnErrKind: "max_turns_exceeded"}, 0, exitMaxTurns, exitMaxTurns},
		{"denial", runOutcome{Completed: true, Denied: 1}, 0, exitDenied, exitDenied},
	}
	for _, tc := range cases {
		ro := tc.o
		ro.ReadOnly = true
		if got := exitCodeFor(ro, tc.cap); got != tc.want {
			t.Errorf("%s, read-only: exitCodeFor = %d, want %d", tc.name, got, tc.want)
		}
		if got := exitCodeFor(tc.o, tc.cap); got != tc.ctl {
			t.Errorf("%s, not read-only (control): exitCodeFor = %d, want %d", tc.name, got, tc.ctl)
		}
	}
}

// TestStatusMatchesCode: every exit code has a session_ended status.
func TestStatusMatchesCode(t *testing.T) {
	for code, want := range map[int]string{
		0: "done", 1: "error", 2: "max_turns", 3: "budget", 4: "denied", 5: "provider_error",
		129: "interrupted", 130: "interrupted", 143: "interrupted",
	} {
		if got := statusFor(code); got != want {
			t.Errorf("statusFor(%d) = %q, want %q", code, got, want)
		}
	}
}

// TestObserverCountsOnlySeenDenials: the count follows jsonfe's rule for writing
// an approval_denied line. A request Send saw and Decide denied counts once; an
// unseen ID and a repeated ID do not.
func TestObserverCountsOnlySeenDenials(t *testing.T) {
	h := newHarness(t, 0)
	o := h.obs
	o.Send(event.ApprovalRequested{ID: 1})
	o.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{})
	o.Decide(event.ApprovalRequested{ID: 1}, event.ApprovalDecision{}) // repeated: an orphan now
	o.Decide(event.ApprovalRequested{ID: 2}, event.ApprovalDecision{}) // never seen
	if got := o.Outcome().Denied; got != 1 {
		t.Errorf("Denied = %d, want 1", got)
	}
}

// TestObserverRace drives Send from one goroutine and Decide and Outcome from
// others, as the outbox and the tool goroutines do. Run under -race.
func TestObserverRace(t *testing.T) {
	h := newHarness(t, 0)
	o := h.obs
	var wg sync.WaitGroup
	for id := int64(1); id <= 50; id++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o.Send(event.ApprovalRequested{ID: id})
			o.Decide(event.ApprovalRequested{ID: id}, event.ApprovalDecision{})
			_ = o.Outcome()
		}()
	}
	wg.Wait()
	if got := o.Outcome().Denied; got != 50 {
		t.Errorf("Denied = %d, want 50", got)
	}
}

// TestObserverBarrierIsNotEmitted: the driver's barrier is observed in order and
// never written as a line.
func TestObserverBarrierIsNotEmitted(t *testing.T) {
	h := newHarness(t, 0)
	if h.obs.Emits(barrierMsg{}) {
		t.Error("Emits(barrierMsg) = true, want false")
	}
	if !h.obs.Emits(event.TurnComplete{}) {
		t.Error("Emits(TurnComplete) = false, want the inner frontend's answer")
	}
	h.obs.Send(barrierMsg{})
	select {
	case <-h.obs.barrier:
	default:
		t.Error("barrier not closed after Send(barrierMsg)")
	}
	h.obs.Send(barrierMsg{}) // a second one must not panic on the closed channel
}

// TestObserverProgressIsCleaned: progress lines are one line each, with control
// characters in model text neutralised.
func TestObserverProgressIsCleaned(t *testing.T) {
	var buf bytes.Buffer
	o := newObserver(newHarness(t, 0).obs.inner, 0, &buf)
	o.Send(event.Notice{Text: "a\nb\x1b[31mred"})
	if !o.stopProgress(5 * time.Second) { // the writer goroutine owns buf until it is done
		t.Fatal("the progress writer did not finish")
	}
	got := buf.String()
	if strings.Count(got, "\n") != 1 || strings.Contains(got, "\x1b") || !strings.HasPrefix(got, "kirsch: notice: a b") {
		t.Errorf("progress = %q", got)
	}
}

// failingWriter is an output stream that refuses every write.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

// TestEmitReportWriteFailureIsExitOne: in plain mode a report that cannot be
// written to stdout is an output failure, exit 1, whatever code the run had
// (m8-d2 review W3); a good write keeps the run's code, and an interrupted run
// writes no report so its signal code stands.
func TestEmitReportWriteFailureIsExitOne(t *testing.T) {
	var stderr bytes.Buffer
	if got := emitReport(driveResult{Code: exitDone, Status: statusDone}, "report", failingWriter{}, &stderr); got != exitFailure {
		t.Errorf("failed write: code = %d, want 1", got)
	}
	if !strings.Contains(stderr.String(), "writing the report") || !strings.Contains(stderr.String(), "(exit 1)") {
		t.Errorf("stderr = %q, want the write error and exit 1", stderr.String())
	}
	if got := emitReport(driveResult{Code: exitMaxTurns, Status: statusMaxTurns}, "report", failingWriter{}, io.Discard); got != exitFailure {
		t.Errorf("failed write after a max-turns run: code = %d, want 1", got)
	}

	var stdout bytes.Buffer
	if got := emitReport(driveResult{Code: exitDenied, Status: statusDenied}, "report", &stdout, io.Discard); got != exitDenied || stdout.String() != "report\n" {
		t.Errorf("good write: code = %d, stdout %q, want 4 and the report", got, stdout.String())
	}
	if got := emitReport(driveResult{Code: exitInterrupted, Status: statusInterrupted}, "partial", failingWriter{}, io.Discard); got != exitInterrupted {
		t.Errorf("interrupted: code = %d, want 130", got)
	}
}

// TestReportSinkSplitWrites: the sink finds a text line however the writes cut
// it, ignores other lines, and keeps the last text line.
func TestReportSinkSplitWrites(t *testing.T) {
	s := &reportSink{}
	stream := `{"type":"text","seq":1,"data":{"block_id":1,"text":"first"}}` + "\n" +
		`{"type":"notice","seq":2,"data":{"text":"x"}}` + "\n" +
		`{"type":"text","seq":3,"data":{"block_id":2,"text":"last \"one\"\nsecond line"}}` + "\n" +
		`{"type":"turn_complete","seq":4,"data":{}}` + "\n"
	for i := 0; i < len(stream); i += 7 {
		end := min(i+7, len(stream))
		if _, err := s.Write([]byte(stream[i:end])); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := s.Report(), "last \"one\"\nsecond line"; got != want {
		t.Errorf("Report = %q, want %q", got, want)
	}
	if (&reportSink{}).Report() != "" {
		t.Error("an empty sink must report nothing")
	}
}

// TestParseRunFlags covers every flag, the help route and the bad-value errors.
func TestParseRunFlags(t *testing.T) {
	var out, errb bytes.Buffer
	f, done, err := parseRunFlags([]string{
		"--json", "--max-turns", "7", "--budget-usd", "1.5", "--agent", "p", "--model", "e/m",
		"--task-file", "t.txt", "--workspace", "w", "--offline", "the task",
	}, &out, &errb)
	if err != nil || done {
		t.Fatalf("err = %v, done = %v", err, done)
	}
	if !f.json || f.maxTurns != 7 || !f.maxTurnsSet || f.budget != "1.5" || !f.budgetSet || f.agent != "p" || !f.agentSet ||
		f.model != "e/m" || !f.modelSet || f.taskFile != "t.txt" || f.workspace != "w" || !f.offline ||
		len(f.args) != 1 || f.args[0] != "the task" {
		t.Errorf("flags = %+v", f)
	}

	for _, bad := range [][]string{
		{"--max-turns", "0", "x"},
		{"--max-turns", "201", "x"},
		{"--max-turns", "-1", "x"},
		{"--max-turns", "many", "x"},
		{"--nope"},
	} {
		out.Reset()
		errb.Reset()
		if _, _, err := parseRunFlags(bad, &out, &errb); err == nil {
			t.Errorf("%v: no error", bad)
		}
		if out.Len() != 0 {
			t.Errorf("%v: wrote to stdout: %q", bad, out.String())
		}
	}
	if _, _, err := parseRunFlags([]string{"--max-turns", "200", "x"}, &out, &errb); err != nil {
		t.Errorf("--max-turns 200: %v", err)
	}

	out.Reset()
	if _, done, err := parseRunFlags([]string{"-h"}, &out, &errb); err != nil || !done || out.String() != runUsageText {
		t.Errorf("-h: err %v, done %v, stdout matches usage %v", err, done, out.String() == runUsageText)
	}
}

// TestRunUsageNamesEveryExitCode: the help lists each code, so a code added to
// the driver without the text fails here.
func TestRunUsageNamesEveryExitCode(t *testing.T) {
	for _, code := range []string{"0 ", "1 ", "2 ", "3 ", "4 ", "5 ", "129", "130", "143"} {
		if !strings.Contains(runUsageText, "\n  "+code) {
			t.Errorf("runUsageText lacks exit code %q", code)
		}
	}
	// Exit 4 has two kinds of cause since m85-d9: a policy denial and a `block`
	// hook. The line says both, and names the three hook cases.
	i := strings.Index(runUsageText, "\n  4 ")
	j := strings.Index(runUsageText, "\n  5 ")
	if i < 0 || j < i {
		t.Fatal("runUsageText: the exit 4 and exit 5 lines are not in order")
	}
	for _, want := range []string{"denied by policy", "block", "session_start", "read-only", "session_end"} {
		if !strings.Contains(runUsageText[i:j], want) {
			t.Errorf("the exit 4 text lacks %q:\n%s", want, runUsageText[i:j])
		}
	}
	for _, flag := range []string{"--json", "--max-turns", "--budget-usd", "--agent", "--model", "--task-file", "--approve", "--shadow"} {
		if !strings.Contains(runUsageText, flag) {
			t.Errorf("runUsageText lacks %s", flag)
		}
	}
	if !strings.Contains(usageText, "kirsch run") {
		t.Error("the main usage text does not mention kirsch run")
	}
}

// TestReadTask covers the three sources, their exclusivity and the refusals.
func TestReadTask(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "task.txt")
	if err := os.WriteFile(file, []byte("  from file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(big, bytes.Repeat([]byte("a"), maxTaskBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		f       runFlags
		stdin   string
		want    string
		wantErr string
	}{
		{"argument", runFlags{args: []string{" the task "}}, "ignored", "the task", ""},
		{"file", runFlags{taskFile: file}, "ignored", "from file", ""},
		{"stdin", runFlags{}, "from stdin\n", "from stdin", ""},
		{"stdin by dash", runFlags{taskFile: "-"}, "dash\n", "dash", ""},
		{"two arguments", runFlags{args: []string{"a", "b"}}, "", "", "expected one task"},
		{"argument and file", runFlags{args: []string{"a"}, taskFile: file}, "", "", "not both"},
		{"missing file", runFlags{taskFile: filepath.Join(dir, "none")}, "", "", "--task-file"},
		{"empty stdin", runFlags{}, "  \n", "", "empty"},
		{"empty argument", runFlags{args: []string{" "}}, "", "", "empty"},
		{"file over the cap", runFlags{taskFile: big}, "", "", "over"},
		{"stdin over the cap", runFlags{}, strings.Repeat("a", maxTaskBytes+1), "", "over"},
		{"argument over the cap", runFlags{args: []string{strings.Repeat("a", maxTaskBytes+1)}}, "", "", "over"},
	}
	for _, tc := range cases {
		got, err := readTask(tc.f, strings.NewReader(tc.stdin))
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s: err = %v, want one naming %q", tc.name, err, tc.wantErr)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
}

// TestRunCommandUsageErrors: every start that cannot read a task or parse its
// flags returns 1, writes "kirsch run:" to stderr and nothing to stdout, before
// any workspace or config is read (the working directory here is not a repository).
func TestRunCommandUsageErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{
		{"--max-turns", "0", "x"},
		{"--bogus"},
		{"a", "b"},
		{"--task-file", filepath.Join(t.TempDir(), "missing")},
		{},
	} {
		var stdout, stderr bytes.Buffer
		code := runCommand(args, strings.NewReader(""), &stdout, &stderr)
		if code != exitFailure || stdout.Len() != 0 || !strings.Contains(stderr.String(), "kirsch run:") {
			t.Errorf("%v: code %d, stdout %q, stderr %q", args, code, stdout.String(), stderr.String())
		}
	}
	var stdout, stderr bytes.Buffer
	if code := runCommand([]string{"-h"}, strings.NewReader(""), &stdout, &stderr); code != 0 || stdout.String() != runUsageText {
		t.Errorf("-h: code %d, stdout matches %v", code, stdout.String() == runUsageText)
	}
}

// TestRunCommandBadStartValues: the start-time flags that fail before a session
// begins return 1 naming the flag, as the TUI start does. Entry point is
// runCommand, against a real repository; nothing is stubbed.
func TestRunCommandBadStartValues(t *testing.T) {
	repo := gitRepoOrSkip(t)
	isolatedEnv(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--budget-usd=-1"}, "--budget-usd"},
		{[]string{"--model=nope"}, "--model"},
		{[]string{"--agent=nope"}, "nope"},
	} {
		var stdout, stderr bytes.Buffer
		args := append([]string{"--workspace", repo}, tc.args...)
		args = append(args, "task")
		code := runCommand(args, strings.NewReader(""), &stdout, &stderr)
		if code != exitFailure || stdout.Len() != 0 || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("%v: code %d, stdout %q, stderr %q", tc.args, code, stdout.String(), stderr.String())
		}
	}
}

// TestRunCommandJSONEndToEnd runs the real App, the real jsonfe and the real
// driver with no API key set, so Submit refuses the turn with an auth error
// before any network call. The stream must open with session_started, carry the
// turn_error, and end with session_ended (status provider_error, turns 0) with
// contiguous seq; stdout holds nothing but those lines; the exit is 5.
func TestRunCommandJSONEndToEnd(t *testing.T) {
	repo := gitRepoOrSkip(t)
	isolatedEnv(t)
	var stdout, stderr bytes.Buffer
	code := runCommand([]string{"--json", "--workspace", repo, "say hi"}, strings.NewReader(""), &stdout, &stderr)
	if code != exitProvider {
		t.Fatalf("code = %d, want 5\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	var types []string
	var seq int64
	var last map[string]any
	for _, l := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		var v struct {
			Type string         `json:"type"`
			Seq  int64          `json:"seq"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Fatalf("stdout holds a line that is not an event: %q", l)
		}
		seq++
		if v.Seq != seq {
			t.Errorf("seq = %d, want %d", v.Seq, seq)
		}
		types = append(types, v.Type)
		last = v.Data
	}
	if types[0] != "session_started" || types[len(types)-1] != "session_ended" {
		t.Errorf("types = %v", types)
	}
	if !containsStr(types, "turn_error") {
		t.Errorf("types = %v, want a turn_error", types)
	}
	if last["status"] != "provider_error" || last["turns"] != float64(0) {
		t.Errorf("session_ended = %v", last)
	}
}

// TestRunCommandPlainEndToEnd is the same run without --json: stdout is empty
// (the model said nothing, so there is no report), and stderr carries the
// progress lines and the closing status.
func TestRunCommandPlainEndToEnd(t *testing.T) {
	repo := gitRepoOrSkip(t)
	isolatedEnv(t)
	var stdout, stderr bytes.Buffer
	code := runCommand([]string{"--workspace", repo, "say hi"}, strings.NewReader(""), &stdout, &stderr)
	if code != exitProvider || stdout.Len() != 0 {
		t.Fatalf("code = %d, stdout %q", code, stdout.String())
	}
	for _, want := range []string{"kirsch: turn error (auth)", "kirsch: provider_error (exit 5)"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
		}
	}
}

// TestRunCommandTaskFromStdin: the task comes from standard input when none is
// given; the same run reaches the auth refusal, so the task was accepted.
func TestRunCommandTaskFromStdin(t *testing.T) {
	repo := gitRepoOrSkip(t)
	isolatedEnv(t)
	var stdout, stderr bytes.Buffer
	code := runCommand([]string{"--json", "--workspace", repo}, strings.NewReader("task from stdin\n"), &stdout, &stderr)
	if code != exitProvider {
		t.Errorf("code = %d, want 5\n%s", code, stderr.String())
	}
}

// TestBuildAppWithAdjustRunsAfterLimits: a value set by adjust survives the limit
// resolution that buildApp does, which would otherwise rebuild it from the config
// layers. It fails if adjust is moved before ResolveLimits.
func TestBuildAppWithAdjustRunsAfterLimits(t *testing.T) {
	repo := gitRepoOrSkip(t)
	cfgHome := isolatedEnv(t)
	path := filepath.Join(cfgHome, "kirsch", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[agent]\nmax_tool_rounds = 10\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(repo)
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	cfg, warnings, err := loadStartConfig(ws, home)
	if err != nil {
		t.Fatal(err)
	}
	a, _, _ := buildApp(ws, &cfg, warnings, telemetry.Disabled(), func(c *config.Config) { c.Agent.MaxToolRounds = 7 })
	defer a.Close()
	if got := cfg.Limits().MaxToolRounds; got != 7 {
		t.Errorf("MaxToolRounds = %d, want 7", got)
	}

	cfg2, warnings2, err := loadStartConfig(ws, home)
	if err != nil {
		t.Fatal(err)
	}
	a2, _, _ := buildApp(ws, &cfg2, warnings2, telemetry.Disabled())
	defer a2.Close()
	if got := cfg2.Limits().MaxToolRounds; got != 10 {
		t.Errorf("without adjust MaxToolRounds = %d, want the config's 10", got)
	}
}

func containsStr(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
