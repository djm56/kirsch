//go:build !windows

package main

// End-to-end tests of the hook forms of `kirsch run` (m85-d9 step A): the real
// App, the real JSON frontend, the real driver and the real hook runner, against a
// scripted model on a loopback port. Hooks are small sh scripts written into the
// test's own temp folders. A signal goes only to a process the test started, by its
// pid, and the binary under test is built into a temp folder (builtKirsch).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/jsonfe"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/workspace"
)

// hookCfg is one [[hooks]] table: its name, event, script path, the folder the
// script gets as $1 and its on_error.
func hookCfg(name, event, script, dir, onError string) string {
	return fmt.Sprintf("[[hooks]]\nname = %q\nevent = %q\nrun = [\"sh\", %q, %q]\ntimeout = \"60s\"\non_error = %q\n\n",
		name, event, script, dir, onError)
}

// hookDir makes a folder for the markers, pids and scripts of one test.
func hookDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

// storageConfig points the session store at dir, so a test can read the session
// files (dir/sessions/<workspace>/<id>.jsonl) and the index (dir/index.json) the
// run leaves.
func storageConfig(dir string) string {
	return fmt.Sprintf("[session]\nstorage_dir = %q\n\n", dir)
}

// sessionLines reads every line of every session file under storage whose type is
// typ.
func sessionLines(t *testing.T, storage, typ string) []map[string]any {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(storage, "sessions", "*", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(string(b), "\n") {
			if strings.TrimSpace(l) == "" {
				continue
			}
			var v map[string]any
			if err := json.Unmarshal([]byte(l), &v); err != nil {
				t.Fatalf("session file %s holds a bad line %q: %v", f, l, err)
			}
			if v["type"] == typ {
				out = append(out, v)
			}
		}
	}
	return out
}

// exists reports whether path is there.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// lineTypeList is the type of each line of a run's stdout, in order.
func (r runResult) lineTypeList() []string {
	var out []string
	for _, l := range r.lines {
		out = append(out, l.Type)
	}
	return out
}

// startBlockScript is a session_start hook that fails with exit 3.
const startBlockScript = "#!/bin/sh\ncat > /dev/null\necho refused >&2\nexit 3\n"

// markerScript returns a hook script that writes the file name into its folder ($1).
func markerScript(name string) string {
	return "#!/bin/sh\ncat > /dev/null\n: > \"$1/" + name + "\"\n"
}

// TestRunSessionStartBlockExits4NoModelCall (m85-d9 step A): a `block` session_start
// hook that fails ends the run with exit 4 before any model call. Stdout holds
// session_started, the hook's activity pair, one notice, one error line and
// session_ended (status denied) last; the session file holds the hook_ran line with
// the failure; no session_end ran; index.json is as it was before the run; and the
// lock is released (the next run is not told another Kirsch is running). The control
// is the same script with on_error warn: exit 0, the model is called, a notice shows.
func TestRunSessionStartBlockExits4NoModelCall(t *testing.T) {
	dir, storage := hookDir(t), t.TempDir()
	script := writeHookScript(t, dir, "start.sh", startBlockScript)
	end := writeHookScript(t, dir, "end.sh", markerScript("end-marker"))
	config := func(onError string) string {
		return storageConfig(storage) + hookCfg("gate", "session_start", script, dir, onError) +
			hookCfg("closer", "session_end", end, dir, "warn")
	}
	e := newE2E(t, config("block"))

	// A first run with no failing hook leaves a real session and an index to compare
	// against.
	cfgHome := os.Getenv("XDG_CONFIG_HOME")
	writeUserConfig(t, cfgHome, e.model.config(storageConfig(storage)))
	if res := e.run(); res.code != exitDone {
		t.Fatalf("setup run: code %d\nstderr:\n%s", res.code, res.stderr)
	}
	indexPath := filepath.Join(storage, "index.json")
	before, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("setup run left no index.json: %v", err)
	}
	_ = os.Remove(filepath.Join(dir, "end-marker"))
	e.model.requests.Store(0)

	writeUserConfig(t, cfgHome, e.model.config(config("block")))
	res := e.run()
	if res.code != exitDenied {
		t.Fatalf("code = %d, want 4\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	if n := e.model.requests.Load(); n != 0 {
		t.Errorf("the model received %d requests, want none", n)
	}
	want := []string{"session_started", "activity", "activity", "notice", "error", "session_ended"}
	if got := res.lineTypeList(); !slices.Equal(got, want) {
		t.Errorf("stdout lines = %v, want %v\n%s", got, want, res.stdout)
	}
	acts := res.ofType("activity")
	if len(acts) == 2 && (acts[0].Data["active"] != true || acts[1].Data["active"] != false) {
		t.Errorf("activity lines = %+v, want active then not", acts)
	}
	if errs := res.ofType("error"); len(errs) == 1 && errs[0].Data["kind"] != "hook_blocked" {
		t.Errorf("error line = %+v, want kind hook_blocked", errs[0].Data)
	}
	if end := res.lines[len(res.lines)-1]; end.Type != "session_ended" || end.Data["status"] != "denied" {
		t.Errorf("last line = %+v, want session_ended denied", end)
	}
	if !strings.Contains(res.stderr, `kirsch run: session_start hook "gate" failed`) {
		t.Errorf("stderr = %q, want the start error", res.stderr)
	}
	ran := sessionLines(t, storage, "hook_ran")
	found := false
	for _, l := range ran {
		if l["name"] == "gate" && l["event"] == "session_start" && l["exit_code"] == float64(3) {
			found = true
		}
	}
	if !found {
		t.Errorf("no hook_ran line for the failed gate hook in %v", ran)
	}
	if exists(filepath.Join(dir, "end-marker")) {
		t.Error("session_end ran for a session that never started")
	}
	after, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("the blocked run removed index.json: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("index.json changed across a blocked start:\n before %s\n after  %s", before, after)
	}

	// The same blocked run in plain mode (no --json): the error reaches stderr once,
	// from the progress line of the error event, not twice (review 5a S2). The --json
	// run above has no progress writer, so the driver's own line is its one.
	if n := strings.Count(res.stderr, `session_start hook "gate" failed`); n != 1 {
		t.Errorf("--json run: stderr holds the start error %d times, want once:\n%s", n, res.stderr)
	}
	var plainOut, plainErr bytes.Buffer
	plainArgs := []string{"--workspace", e.repo, "do the task"}
	if code := runCommand(plainArgs, strings.NewReader(""), &plainOut, &plainErr); code != exitDenied {
		t.Fatalf("plain run: code = %d, want 4\nstderr:\n%s", code, plainErr.String())
	}
	if n := strings.Count(plainErr.String(), `session_start hook "gate" failed`); n != 1 {
		t.Errorf("plain run: stderr holds the start error %d times, want once:\n%s", n, plainErr.String())
	}
	if !strings.Contains(plainErr.String(), "kirsch: error (hook_blocked): ") {
		t.Errorf("plain run: stderr = %q, want the progress line of the error event", plainErr.String())
	}

	// Control: the same hook with on_error warn goes on. It also shows the lock was
	// released by the blocked run: the lock warning is the only status warning a run
	// can send for it, so there is no warning line at all in this run.
	writeUserConfig(t, cfgHome, e.model.config(config("warn")))
	ctl := e.run()
	if ctl.code != exitDone {
		t.Fatalf("warn control: code = %d, want 0\nstderr:\n%s\nstdout:\n%s", ctl.code, ctl.stderr, ctl.stdout)
	}
	if n := e.model.requests.Load(); n == 0 {
		t.Error("warn control: the model was not called")
	}
	if len(ctl.ofType("notice")) == 0 {
		t.Error("warn control: no notice for the failed hook")
	}
	if w := ctl.ofType("warning"); len(w) != 0 {
		t.Errorf("warning lines = %+v, want none: the lock of the blocked run was not released", w)
	}
	if !exists(filepath.Join(dir, "end-marker")) {
		t.Error("warn control: session_end did not run")
	}
}

// TestRunSessionStartContextOneLineNoText (m85-d9 step A, the canary): a session_start
// hook that returns a context gives exactly one context_added line with the keys
// source, summary and bytes and no lines key; the hook's text is in no stdout or
// stderr, in a --json run or a plain run. The control is the request body the model
// received, which does hold the text, so the absence is not a context that never
// arrived. It fails if the text leaks into the line or a progress line, or if the
// context stops reaching the prompt.
func TestRunSessionStartContextOneLineNoText(t *testing.T) {
	const canary = "CANARY-7f3a9c-context-text"
	dir := hookDir(t)
	script := writeHookScript(t, dir, "ctx.sh", "#!/bin/sh\ncat > /dev/null\nprintf '{\"context\": \"%s\"}' \""+canary+"\"\n")
	e := newE2E(t, hookCfg("ctxhook", "session_start", script, dir, "warn"))

	res := e.run()
	if res.code != exitDone {
		t.Fatalf("code = %d\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	added := res.ofType("context_added")
	if len(added) != 1 {
		t.Fatalf("context_added lines = %d, want 1\n%s", len(added), res.stdout)
	}
	keys := make([]string, 0, 3)
	for k := range added[0].Data {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"bytes", "source", "summary"}) {
		t.Errorf("context_added keys = %v, want [bytes source summary] and no lines", keys)
	}
	if added[0].Data["source"] != "hook" || added[0].Data["bytes"] == float64(0) {
		t.Errorf("context_added = %+v, want source hook and a byte count", added[0].Data)
	}
	if strings.Contains(res.stdout, canary) || strings.Contains(res.stderr, canary) {
		t.Errorf("the hook's context text is on the output of a --json run\nstdout:\n%s\nstderr:\n%s", res.stdout, res.stderr)
	}

	// Plain mode: progress lines on stderr, the report on stdout.
	var stdout, stderr bytes.Buffer
	args := []string{"--workspace", e.repo, "do the task"}
	if code := runCommand(args, strings.NewReader(""), &stdout, &stderr); code != exitDone {
		t.Fatalf("plain run: code = %d\nstderr:\n%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), canary) || strings.Contains(stderr.String(), canary) {
		t.Errorf("the hook's context text is on the output of a plain run\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "kirsch: context added: ") {
		t.Errorf("plain stderr = %q, want a context added progress line", stderr.String())
	}

	// Control: the model did receive the text.
	bodies := e.model.requestBodies()
	if len(bodies) == 0 {
		t.Fatal("the model received no request")
	}
	for i, b := range bodies {
		if !strings.Contains(b, canary) {
			t.Errorf("request %d did not carry the hook's context: the canary control fails", i+1)
		}
	}
}

// TestRunSessionStartDenyReachesApprovalFile (m85-d9 step A): a session_start hook's
// deny entry reaches the run's approval file decider. The hook denies `ls *`, the
// approval file allows it, and the model's `ls -a` is refused (the tool result is
// not ok) and the run exits 4. The control is the same run without the hook: the
// command runs and the run exits 0.
func TestRunSessionStartDenyReachesApprovalFile(t *testing.T) {
	const policy = "[commands]\nallow = [\"ls *\"]\n"
	dir := hookDir(t)
	script := writeHookScript(t, dir, "deny.sh", "#!/bin/sh\ncat > /dev/null\necho '{\"deny\": [\"ls *\"]}'\n")
	turn := modelTurn{calls: []modelCall{runCmd("ls", "-a")}}

	e := newE2E(t, hookCfg("denier", "session_start", script, dir, "warn"), turn)
	res := e.run("--approve", e.policyFile(policy))
	if res.code != exitDenied {
		t.Fatalf("with the hook: code = %d, want 4\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	done := res.ofType("tool_completed")
	if len(done) != 1 || done[0].Data["ok"] != false {
		t.Errorf("tool_completed = %+v, want the one refused command to fail", done)
	} else if msg := fmt.Sprint(done[0].Data["error_msg"], " ", done[0].Data["content"]); !strings.Contains(msg, "denied by policy") {
		// The refusal names the policy: it is the deny entry that stopped the command,
		// not some other failure of `ls -a` (review 5a S6).
		t.Errorf("the refused result = %q, want it to name the policy (denied by policy)", msg)
	}
	if g := res.ofType("approval_granted"); len(g) != 0 {
		t.Errorf("approval_granted lines = %d, want none", len(g))
	}

	ctl := newE2E(t, "", turn)
	cres := ctl.run("--approve", ctl.policyFile(policy))
	if cres.code != exitDone {
		t.Fatalf("control without the hook: code = %d, want 0\nstderr:\n%s\nstdout:\n%s", cres.code, cres.stderr, cres.stdout)
	}
	if done := cres.ofType("tool_completed"); len(done) != 1 || done[0].Data["ok"] != true {
		t.Errorf("control tool_completed = %+v, want the command to run", done)
	}
}

// TestRunShadowRunsNoHook (m85-d9 step A): a shadow run starts no hook, whatever
// the config lists. A session_start, a patch_applied and a session_end hook each
// write a marker: none appears, no activity line is on stdout and the session file
// holds no hook_ran line. The control is the same config without --shadow, with an
// approval file that lets the patch apply: all three markers are there.
func TestRunShadowRunsNoHook(t *testing.T) {
	dir, storage := hookDir(t), t.TempDir()
	cfg := storageConfig(storage) +
		hookCfg("s", "session_start", writeHookScript(t, dir, "s.sh", markerScript("start-marker")), dir, "warn") +
		hookCfg("p", "patch_applied", writeHookScript(t, dir, "p.sh", markerScript("patch-marker")), dir, "warn") +
		hookCfg("e", "session_end", writeHookScript(t, dir, "e.sh", markerScript("end-marker")), dir, "warn")
	policy := "[patches]\nlevel = \"edits\"\npaths = [\"**\"]\n"
	markers := []string{"start-marker", "patch-marker", "end-marker"}

	e := newE2E(t, cfg, modelTurn{calls: []modelCall{patchA()}})
	res := e.run("--shadow", "--approve", e.policyFile(policy))
	if res.code != exitDone && res.code != exitDenied {
		t.Fatalf("shadow run: code = %d\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	for _, m := range markers {
		if exists(filepath.Join(dir, m)) {
			t.Errorf("shadow run: %s exists, a hook ran", m)
		}
	}
	if a := res.ofType("activity"); len(a) != 0 {
		t.Errorf("shadow run: %d activity lines, want none", len(a))
	}
	if r := sessionLines(t, storage, "hook_ran"); len(r) != 0 {
		t.Errorf("shadow run: hook_ran lines = %v, want none", r)
	}

	ctl := newE2E(t, cfg, modelTurn{calls: []modelCall{patchA()}})
	cres := ctl.run("--approve", ctl.policyFile(policy))
	if cres.code != exitDone {
		t.Fatalf("control: code = %d\nstderr:\n%s\nstdout:\n%s", cres.code, cres.stderr, cres.stdout)
	}
	for _, m := range markers {
		if !exists(filepath.Join(dir, m)) {
			t.Errorf("control: %s is missing, so a hook did not run", m)
		}
	}
}

// TestRunNoHooksUnchanged (m85-d9 step A): with no [[hooks]] a scripted run writes
// the lines of a one-turn run: session_started, the model's lines and session_ended,
// and no activity, context_added, error or read_only line. The expected list is the
// one this tree's driver is known to write for such a run; it was not compared with
// the output of the tree before m85-d9, so it pins the shape and does not prove that
// nothing moved. It is the control for the other tests of this file.
func TestRunNoHooksUnchanged(t *testing.T) {
	e := newE2E(t, "")
	res := e.run()
	if res.code != exitDone {
		t.Fatalf("code = %d\nstderr:\n%s", res.code, res.stderr)
	}
	types := res.lineTypeList()
	if types[0] != "session_started" || types[len(types)-1] != "session_ended" {
		t.Errorf("lines = %v, want session_started first and session_ended last", types)
	}
	for _, banned := range []string{"activity", "context_added", "error", "read_only"} {
		if slices.Contains(types, banned) {
			t.Errorf("lines = %v holds a %s line in a run with no hooks", types, banned)
		}
	}
	if !slices.Equal(types, oneTurnRunTypes) {
		t.Errorf("lines = %v, want %v (the lines of a one-turn run before m85-d9)", types, oneTurnRunTypes)
	}
}

// oneTurnRunTypes is the stream types of a one-turn run with no hooks and no patch.
// TestRunNoHooksUnchanged and TestNoNudgeNoChange (m8-d8) both check against it, so a
// nudge line in a run with no patch fails both.
var oneTurnRunTypes = []string{"session_started", "text", "usage", "session_usage", "turn_complete", "session_ended"}

// newSessionPattern finds a use of the /new path or the refused latch in Go source.
// \b is not a boundary inside StartNewSession, and RefusedApprovals has no "(" right
// after Refused, so neither of those matches.
var newSessionPattern = regexp.MustCompile(`\bNewSession\b|\bRefused\(`)

// codeLines is src without its comment lines.
func codeLines(src string) []string {
	var out []string
	for _, l := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "//") {
			continue
		}
		out = append(out, l)
	}
	return out
}

// TestRunHasNoNewSessionPath (m85-d9 step A, design 2.7): `kirsch run` has no /new
// and no refused latch (D3): run_driver.go and run.go never name NewSession or call
// Refused. The control: the pattern matches a source with a.NewSession() and does
// not match a.StartNewSession().
func TestRunHasNoNewSessionPath(t *testing.T) {
	for _, name := range []string{"run_driver.go", "run.go"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, l := range codeLines(string(b)) {
			if newSessionPattern.MatchString(l) {
				t.Errorf("%s: code line %d names the /new path or the latch: %s", name, i+1, l)
			}
		}
	}
	if !newSessionPattern.MatchString("a.NewSession()") {
		t.Error("control: the pattern misses a.NewSession()")
	}
	if newSessionPattern.MatchString("a.StartNewSession()") || newSessionPattern.MatchString("a.RefusedApprovals()") {
		t.Error("control: the pattern matches StartNewSession or RefusedApprovals")
	}
}

// signalRun is one run of the built binary, started in a session of its own so no
// terminal is involved.
type signalRun struct {
	cmd *exec.Cmd
	out bytes.Buffer
	err bytes.Buffer
}

// startKirschRun starts `kirsch run --json` from bin against e's workspace and
// config (the test process environment points at them).
func startKirschRun(t *testing.T, bin string, e *e2e) *signalRun {
	t.Helper()
	r := &signalRun{}
	r.cmd = exec.Command(bin, "run", "--json", "--workspace", e.repo, "do the task") // #nosec G204 -- the binary this test built
	r.cmd.Env = os.Environ()
	r.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	r.cmd.Stdout, r.cmd.Stderr = &r.out, &r.err
	if err := r.cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", bin, err)
	}
	t.Cleanup(func() {
		// Only the process this test started, by its pid, and only if still running.
		if r.cmd.ProcessState == nil {
			_ = r.cmd.Process.Kill()
			_ = r.cmd.Wait()
		}
	})
	return r
}

// waitFile polls for path for up to 20 s.
func (r *signalRun) waitFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if exists(path) {
			return
		}
	}
	t.Fatalf("timed out waiting for %s\nstdout:\n%s\nstderr:\n%s", path, r.out.String(), r.err.String())
}

// waitExit waits at most bound for the process and returns its exit code.
func (r *signalRun) waitExit(t *testing.T, bound time.Duration) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- r.cmd.Wait() }()
	select {
	case <-done:
		return r.cmd.ProcessState.ExitCode()
	case <-time.After(bound):
		t.Fatalf("still running %v after the signal\nstdout:\n%s\nstderr:\n%s", bound, r.out.String(), r.err.String())
		return 0
	}
}

// parseLines reads the JSON event lines of out.
func parseLines(t *testing.T, out string) []runLine {
	t.Helper()
	var ls []runLine
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l == "" {
			continue
		}
		var v runLine
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Fatalf("stdout holds a line that is not an event: %q", l)
		}
		ls = append(ls, v)
	}
	return ls
}

// sleeperStart is a session_start hook that records its pid ($$, the leader of the
// group the runner gave it), reports `started` and sleeps 30 s. $1 is the folder.
const sleeperStart = "#!/bin/sh\ncat > /dev/null\necho $$ > \"$1/pid\"\necho started > \"$1/started\"\nsleep 30\n"

// TestRunSignalDuringSessionStartRunsNoSessionEnd (m85-d9 step A, Q9; the binary,
// the real App): SIGINT while a session_start hook sleeps. For a `warn` hook and for
// a `block` hook, each beside a session_end hook that writes a marker: exit 130, the
// marker is absent, the last line is session_ended (interrupted), there is no error
// line, stdout holds the cut hook's activity pair, the hook's hook_ran line is in
// the session file and reads cancelled, the hook's process group is gone when the
// binary has exited, and the model saw no request. The control is the same config
// without the signal, where the start hook finishes at once: the marker is there and
// the exit is 0.
//
// Timing: the binary must exit within 10 s of the signal; the hook sleeps 30 s, so a
// kill that was missed fails the bound and cannot pass by luck.
func TestRunSignalDuringSessionStartRunsNoSessionEnd(t *testing.T) {
	bin := builtKirsch(t)
	for _, onError := range []string{"warn", "block"} {
		t.Run(onError, func(t *testing.T) {
			dir, storage := hookDir(t), t.TempDir()
			start := writeHookScript(t, dir, "start.sh", sleeperStart)
			end := writeHookScript(t, dir, "end.sh", markerScript("end-marker"))
			e := newE2E(t, storageConfig(storage)+
				hookCfg("starter", "session_start", start, dir, onError)+
				hookCfg("closer", "session_end", end, dir, "warn"))

			r := startKirschRun(t, bin, e)
			r.waitFile(t, filepath.Join(dir, "started"))
			if err := r.cmd.Process.Signal(syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			if code := r.waitExit(t, 10*time.Second); code != exitInterrupted {
				t.Fatalf("exit code = %d, want 130\nstdout:\n%s\nstderr:\n%s", code, r.out.String(), r.err.String())
			}
			if exists(filepath.Join(dir, "end-marker")) {
				t.Error("session_end ran after a signal during session_start")
			}
			ls := parseLines(t, r.out.String())
			var types []string
			for _, l := range ls {
				types = append(types, l.Type)
			}
			if last := ls[len(ls)-1]; last.Type != "session_ended" || last.Data["status"] != "interrupted" {
				t.Errorf("last line = %+v, want session_ended interrupted\n%v", last, types)
			}
			if slices.Contains(types, "error") {
				t.Errorf("lines = %v, want no error line for a signal", types)
			}
			var active, inactive int
			for _, l := range ls {
				if l.Type == "activity" {
					if l.Data["active"] == true {
						active++
					} else {
						inactive++
					}
				}
			}
			if active != 1 || inactive != 1 {
				t.Errorf("activity lines: %d active, %d inactive, want the pair\n%v", active, inactive, types)
			}
			cancelled := false
			for _, l := range sessionLines(t, storage, "hook_ran") {
				if l["name"] == "starter" && strings.Contains(fmt.Sprint(l["error"]), "cancel") {
					cancelled = true
				}
			}
			if !cancelled {
				t.Errorf("no hook_ran line with a cancelled starter in the session file; lines %v", types)
			}
			if n := e.model.requests.Load(); n != 0 {
				t.Errorf("the model received %d requests, want none", n)
			}
			pidText, err := os.ReadFile(filepath.Join(dir, "pid"))
			if err != nil {
				t.Fatal(err)
			}
			pgid, err := strconv.Atoi(strings.TrimSpace(string(pidText)))
			if err != nil {
				t.Fatal(err)
			}
			// A killed process lingers in the table until init reaps it, a moment after
			// its parent has gone, so the check polls for 2 s. The hook sleeps 30 s, so a
			// group nobody killed still shows.
			dead := false
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
				if !groupAlive(t, pgid) {
					dead = true
					break
				}
			}
			if !dead {
				t.Errorf("the hook's process group %d is alive after the binary exited", pgid)
			}
		})
	}

	t.Run("no signal (control)", func(t *testing.T) {
		dir, storage := hookDir(t), t.TempDir()
		start := writeHookScript(t, dir, "start.sh", markerScript("start-marker"))
		end := writeHookScript(t, dir, "end.sh", markerScript("end-marker"))
		e := newE2E(t, storageConfig(storage)+
			hookCfg("starter", "session_start", start, dir, "warn")+
			hookCfg("closer", "session_end", end, dir, "warn"))
		r := startKirschRun(t, bin, e)
		if code := r.waitExit(t, 30*time.Second); code != exitDone {
			t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, r.out.String(), r.err.String())
		}
		if !exists(filepath.Join(dir, "end-marker")) {
			t.Error("control: session_end did not run")
		}
		if e.model.requests.Load() == 0 {
			t.Error("control: the model was not called")
		}
	})
}

// ---- Step B: read_only, session_end block, approval -------------------------------

// failScript is a hook script that saves its stdin payload in $1/<name>, then fails
// with exit 1 and a reason on stderr.
func failScript(name string) string {
	return "#!/bin/sh\ncat > \"$1/" + name + "\"\necho bad >&2\nexit 1\n"
}

// recordScript is a hook script that saves its stdin payload in $1/<name> and
// succeeds.
func recordScript(name string) string {
	return "#!/bin/sh\ncat > \"$1/" + name + "\"\n"
}

// patchB is a second scripted apply_patch call. It edits the line patchA wrote, so it
// applies only after patchA did, and a refusal of it is not a mismatch of the diff.
func patchB() modelCall {
	return modelCall{"apply_patch", map[string]any{
		"diff":        "--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-package other\n+package third\n",
		"description": "rename the package again",
	}}
}

// readA is a scripted read_file call, a tool that still runs in read-only state.
func readA() modelCall {
	return modelCall{"read_file", map[string]any{"path": "a.go"}}
}

// toolResults returns the tool_completed lines of the tool called name, in order.
func (r runResult) toolResults(name string) []runLine {
	var out []runLine
	for _, l := range r.ofType("tool_completed") {
		if l.Data["name"] == name {
			out = append(out, l)
		}
	}
	return out
}

// readPayload reads the JSON payload a hook script saved at path.
func readPayload(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the hook saved no payload: %v", err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("the payload %s is not JSON: %v", b, err)
	}
	return v
}

// checkReadOnlyRun asserts what a run shows for a `block` hook of event that failed
// on the first tool call (readOnly true), or for the same hook set to warn (false).
// The script of the model: a first turn that makes the hook fail, then one turn each
// for apply_patch, run_command and read_file (one of the first two repeats the first
// turn's tool). With read-only state: exactly one read_only line (source the hook,
// event as given, active), a read_only line in the session file, the later
// apply_patch and run_command refused with a result that names the hook, read_file
// working, no approval_denied line (a refusal is not an approval event), and the run
// complete with exit-4 status. Without it: none of that, and every call works.
//
// Each of the model's turns holds one call: the agent does not run the rest of a
// message once one call failed ("not run: an earlier call in this message failed"),
// so a refused call would hide the results of the calls behind it.
func checkReadOnlyRun(t *testing.T, res runResult, storage, hookName, ev string, readOnly bool) {
	t.Helper()
	ro := res.ofType("read_only")
	file := sessionLines(t, storage, "read_only")
	if readOnly {
		if len(ro) != 1 {
			t.Fatalf("read_only lines = %d, want 1\n%s", len(ro), res.stdout)
		}
		d := ro[0].Data
		if d["active"] != true || d["source"] != hookName || d["event"] != ev || d["reason"] == "" {
			t.Errorf("read_only line = %+v, want active, source %s, event %s and a reason", d, hookName, ev)
		}
		if len(file) != 1 {
			t.Errorf("the session file holds %d read_only lines, want 1", len(file))
		}
	} else if len(ro) != 0 || len(file) != 0 {
		t.Errorf("read_only lines: stream %d, session file %d, want none", len(ro), len(file))
	}
	// The last call of each mutating tool is the second turn's: it is refused in
	// read-only state and runs otherwise.
	for _, name := range []string{"apply_patch", "run_command", "read_file"} {
		calls := res.toolResults(name)
		if len(calls) == 0 {
			t.Fatalf("no %s call in the stream\n%s", name, res.stdout)
		}
		last := calls[len(calls)-1].Data
		wantOK := !readOnly || name == "read_file"
		if last["ok"] != wantOK {
			t.Errorf("the last %s: ok = %v, want %v (%v)", name, last["ok"], wantOK, last["error_msg"])
		}
		if !wantOK {
			msg := fmt.Sprint(last["error_msg"], " ", last["content"])
			if !strings.Contains(msg, `hook "`+hookName+`"`) || !strings.Contains(msg, "read-only") {
				t.Errorf("the refused %s says %q, want it to name hook %q and the read-only state", name, msg, hookName)
			}
		}
	}
	if d := res.ofType("approval_denied"); len(d) != 0 {
		t.Errorf("approval_denied lines = %d, want none: a read-only refusal is not a denial", len(d))
	}
	wantStatus := "done"
	if readOnly {
		wantStatus = "denied"
	}
	types := res.lineTypeList()
	if end := res.lines[len(res.lines)-1]; end.Type != "session_ended" || end.Data["status"] != wantStatus {
		t.Errorf("last line = %+v, want session_ended %s", end, wantStatus)
	}
	if !slices.Contains(types, "turn_complete") {
		t.Errorf("lines = %v, want the run to complete", types)
	}
}

// TestRunBlockPatchHookEntersReadOnly (m85-d9 step B, row 39 clauses 6 and 7): a
// `block` patch_applied hook that fails puts the run in read-only state: one
// read_only line with the hook as source and patch_applied as event, the model's next
// apply_patch and run_command refused with a result that names the hook, read_file
// still working, no approval_denied line, a read_only line in the session file, and
// exit 4 with the run complete. The control is the same hook with on_error warn: no
// read_only line, the second patch applies, the command runs, exit 0. It fails if the
// observer stops counting read-only (exit 0), or if the refusals count as denials.
func TestRunBlockPatchHookEntersReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name, onError string
		code          int
		readOnly      bool
	}{{"block", "block", exitDenied, true}, {"warn (control)", "warn", exitDone, false}} {
		t.Run(tc.name, func(t *testing.T) {
			dir, storage := hookDir(t), t.TempDir()
			script := writeHookScript(t, dir, "p.sh", failScript("p.json"))
			e := newE2E(t, storageConfig(storage)+hookCfg("gate", "patch_applied", script, dir, tc.onError),
				modelTurn{calls: []modelCall{patchA()}},
				modelTurn{calls: []modelCall{patchB()}},
				modelTurn{calls: []modelCall{runCmd("ls")}},
				modelTurn{calls: []modelCall{readA()}})
			res := e.run("--approve", e.policyFile(allowLsAndPatches))
			if res.code != tc.code {
				t.Fatalf("code = %d, want %d\nstderr:\n%s\nstdout:\n%s", res.code, tc.code, res.stderr, res.stdout)
			}
			checkReadOnlyRun(t, res, storage, "gate", "patch_applied", tc.readOnly)
		})
	}
}

// TestRunBlockCommandFinishedEntersReadOnly (m85-d9 step B): the same for a `block`
// command_finished hook that fails after an approved run_command: read-only state, the
// second command and a patch refused, exit 4. The control is warn: exit 0 and every
// call runs.
func TestRunBlockCommandFinishedEntersReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name, onError string
		code          int
		readOnly      bool
	}{{"block", "block", exitDenied, true}, {"warn (control)", "warn", exitDone, false}} {
		t.Run(tc.name, func(t *testing.T) {
			dir, storage := hookDir(t), t.TempDir()
			script := writeHookScript(t, dir, "c.sh", failScript("c.json"))
			e := newE2E(t, storageConfig(storage)+hookCfg("gate", "command_finished", script, dir, tc.onError),
				modelTurn{calls: []modelCall{runCmd("ls")}},
				modelTurn{calls: []modelCall{runCmd("ls")}},
				modelTurn{calls: []modelCall{patchA()}},
				modelTurn{calls: []modelCall{readA()}})
			res := e.run("--approve", e.policyFile(allowLsAndPatches))
			if res.code != tc.code {
				t.Fatalf("code = %d, want %d\nstderr:\n%s\nstdout:\n%s", res.code, tc.code, res.stderr, res.stdout)
			}
			checkReadOnlyRun(t, res, storage, "gate", "command_finished", tc.readOnly)
		})
	}
}

// TestRunPatchApprovalValue (m85-d9 step B, D4, row 39 clause 14): with an approval
// file that answers the patch and the command, the patch_applied and command_finished
// hooks get "approval": "policy-file" in their payloads. The other fields are the
// golden shape (the exact key set of each event, and the values the run fixes), which
// is the control: a payload that gained or lost a field fails, and the test does not
// pass by finding the one word in a wrong payload. The `decider` value is not
// reachable in `kirsch run` (no other non-interactive decider), so it stays pinned by
// the App tests TestReportApprovalOriginReadsTheDecisionItIsGiven and
// TestHeadlessApprovalOriginIsTheAnswersNeverTheFrontends (internal/app/hooks_test.go).
func TestRunPatchApprovalValue(t *testing.T) {
	dir := hookDir(t)
	patchHook := writeHookScript(t, dir, "p.sh", recordScript("patch.json"))
	cmdHook := writeHookScript(t, dir, "c.sh", recordScript("cmd.json"))
	e := newE2E(t, hookCfg("p", "patch_applied", patchHook, dir, "warn")+
		hookCfg("c", "command_finished", cmdHook, dir, "warn"),
		modelTurn{calls: []modelCall{patchA(), runCmd("ls")}})
	res := e.run("--approve", e.policyFile(allowLsAndPatches))
	if res.code != exitDone {
		t.Fatalf("code = %d\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	common := []string{"event", "host", "kirsch_version", "repo_root", "session_id", "time", "user", "version"}
	keys := func(m map[string]any) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	patch := readPayload(t, filepath.Join(dir, "patch.json"))
	if want := append(slices.Clone(common), "approval", "diff", "files"); !slices.Equal(keys(patch), sortedCopy(want)) {
		t.Errorf("patch_applied payload keys = %v, want %v", keys(patch), sortedCopy(want))
	}
	if patch["event"] != "patch_applied" || patch["approval"] != "policy-file" || fmt.Sprint(patch["files"]) != "[a.go]" {
		t.Errorf("patch_applied payload = %+v, want event patch_applied, approval policy-file, files [a.go]", patch)
	}
	cmd := readPayload(t, filepath.Join(dir, "cmd.json"))
	if want := append(slices.Clone(common), "approval", "argv", "duration_ms", "exit_code"); !slices.Equal(keys(cmd), sortedCopy(want)) {
		t.Errorf("command_finished payload keys = %v, want %v", keys(cmd), sortedCopy(want))
	}
	if cmd["event"] != "command_finished" || cmd["approval"] != "policy-file" || fmt.Sprint(cmd["argv"]) != "[ls]" || cmd["exit_code"] != float64(0) {
		t.Errorf("command_finished payload = %+v, want approval policy-file, argv [ls], exit_code 0", cmd)
	}
}

// sortedCopy returns a sorted copy of s.
func sortedCopy(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}

// endHookLines counts the activity and notice lines of a normal run with a
// session_end hook, and fails the test if one is outside the end sequence: they must
// come after the turn ended and before session_ended, which is last.
func endHookLines(t *testing.T, res runResult) (activities, notices int) {
	t.Helper()
	types := res.lineTypeList()
	end, turn := len(types)-1, slices.Index(types, "turn_complete")
	if types[end] != "session_ended" || turn < 0 {
		t.Fatalf("lines = %v, want turn_complete and session_ended last", types)
	}
	for i, ty := range types {
		switch ty {
		case "activity":
			activities++
		case "notice":
			notices++
		default:
			continue
		}
		if i < turn || i > end {
			t.Errorf("a %s line at %d is outside the end sequence (turn_complete at %d, session_ended at %d): %v", ty, i, turn, end, types)
		}
	}
	return activities, notices
}

// TestRunSessionEndBlockNoticeExit4 (m85-d9 step B, row 39 clause 11): a `block`
// session_end hook that records its payload and exits 1 gives: payload reason "exit"
// (chosen before the hook), the hook's activity pair and one notice between the end
// of the turn and session_ended (last, status denied), no read_only line, nothing
// reported by the close (no "closing the output" line on stderr), and exit 4. The
// control is the same hook exiting 0: the activity pair is there, no notice, no
// failure, exit 0, status done.
func TestRunSessionEndBlockNoticeExit4(t *testing.T) {
	for _, tc := range []struct {
		name    string
		script  string
		code    int
		status  string
		notices int
	}{
		{"hook fails", failScript("end.json"), exitDenied, "denied", 1},
		{"hook passes (control)", recordScript("end.json"), exitDone, "done", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, storage := hookDir(t), t.TempDir()
			script := writeHookScript(t, dir, "end.sh", tc.script)
			e := newE2E(t, storageConfig(storage)+hookCfg("closer", "session_end", script, dir, "block"))
			res := e.run()
			if res.code != tc.code {
				t.Fatalf("code = %d, want %d\nstderr:\n%s\nstdout:\n%s", res.code, tc.code, res.stderr, res.stdout)
			}
			if p := readPayload(t, filepath.Join(dir, "end.json")); p["reason"] != "exit" || p["event"] != "session_end" {
				t.Errorf("payload = %+v, want event session_end and reason exit", p)
			}
			if a, n := endHookLines(t, res); a != 2 || n != tc.notices {
				t.Errorf("activity lines %d, notices %d; want 2 and %d\n%s", a, n, tc.notices, res.stdout)
			}
			if ro := res.ofType("read_only"); len(ro) != 0 {
				t.Errorf("read_only lines = %+v: a session_end failure restricts nothing", ro)
			}
			if end := res.lines[len(res.lines)-1]; end.Data["status"] != tc.status {
				t.Errorf("session_ended = %+v, want status %s", end.Data, tc.status)
			}
			if strings.Contains(res.stderr, "closing the output") {
				t.Errorf("the close reported a problem:\n%s", res.stderr)
			}
		})
	}
}

// TestRunSessionEndWarnLinesPrecedeSessionEnded (m85-d9 step B, row 39 clause 9): a
// failing `warn` session_end hook writes its activity pair and its notice before
// session_ended, which is the last line, and the close does not fail on them: exit 0,
// status done, nothing from the close on stderr.
func TestRunSessionEndWarnLinesPrecedeSessionEnded(t *testing.T) {
	dir, storage := hookDir(t), t.TempDir()
	script := writeHookScript(t, dir, "end.sh", failScript("end.json"))
	e := newE2E(t, storageConfig(storage)+hookCfg("closer", "session_end", script, dir, "warn"))
	res := e.run()
	if res.code != exitDone {
		t.Fatalf("code = %d\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	if a, n := endHookLines(t, res); a != 2 || n != 1 {
		t.Errorf("activity lines %d, notices %d; want 2 and 1\n%s", a, n, res.stdout)
	}
	if end := res.lines[len(res.lines)-1]; end.Data["status"] != "done" {
		t.Errorf("session_ended = %+v, want status done", end.Data)
	}
	if strings.Contains(res.stderr, "closing the output") {
		t.Errorf("the close reported a problem:\n%s", res.stderr)
	}
}

// TestRunSessionEndBlockKeepsMoreSpecificCode (m85-d9 step B, H4, D13): a `block`
// session_end failure leaves 2 (max turns) and 5 (provider error) as they are. The
// control is the same run with a passing hook, which gives the same code, and each
// run checks the hook did run (it saved its payload), so the test cannot pass by the
// hook never starting. The 3 (budget) case is pinned with a spy in
// TestDriveEndSessionBlockedGivesExit4, since a cost cap needs a per-token model
// catalog, which these runs do not have; so is a run that ends 1 (a barrier that never
// came, a plain start error), which a scripted run cannot reach without one of them.
func TestRunSessionEndBlockKeepsMoreSpecificCode(t *testing.T) {
	cases := []struct {
		name string
		code int
		run  func(t *testing.T, config string) int
	}{
		{"max turns", exitMaxTurns, func(t *testing.T, config string) int {
			e := newE2E(t, config,
				modelTurn{calls: []modelCall{readA()}}, modelTurn{calls: []modelCall{readA()}}, modelTurn{calls: []modelCall{readA()}})
			return e.run("--max-turns", "1").code
		}},
		{"provider error", exitProvider, func(t *testing.T, config string) int {
			// No provider is configured, so the turn is refused for want of a key.
			repo := gitRepoOrSkip(t)
			writeUserConfig(t, isolatedEnv(t), config)
			var stdout, stderr bytes.Buffer
			return runCommand([]string{"--json", "--workspace", repo, "say hi"}, strings.NewReader(""), &stdout, &stderr)
		}},
	}
	for _, tc := range cases {
		for _, fails := range []bool{true, false} {
			name := tc.name + ", hook fails"
			body := failScript("end.json")
			if !fails {
				name, body = tc.name+", hook passes (control)", recordScript("end.json")
			}
			t.Run(name, func(t *testing.T) {
				dir, storage := hookDir(t), t.TempDir()
				script := writeHookScript(t, dir, "end.sh", body)
				code := tc.run(t, storageConfig(storage)+hookCfg("closer", "session_end", script, dir, "block"))
				if code != tc.code {
					t.Errorf("code = %d, want %d", code, tc.code)
				}
				if !exists(filepath.Join(dir, "end.json")) {
					t.Error("the session_end hook did not run")
				}
			})
		}
	}
}

// TestRunSessionEndBlockCutBySignalKeeps130 (m85-d9 step B; the binary, the real App):
// a `block` session_end hook that sleeps is running when a first SIGINT arrives and a
// second one kills it: the exit is 130 and not 4 (the host keeps the cut `block`
// failure, which the seam reports as blocked, and the signal outranks it), the hook's
// activity pair is in the stream and no notice (the host warns nothing for a hook a
// signal cut), session_ended is the last line, and the hook's process group is gone.
// The control is a `block` hook that fails by itself (exit 1) with no signal: exit 4.
//
// session_ended.status is "interrupted" for the signalled run (review 5b W2): the
// signal came during the normal end, and the line agrees with the exit code of 130
// and not with the run's own result ("denied"). The control's line says "denied",
// with its exit 4. The unit-level pin is TestDriveSignalDuringNormalEndSessionStatus.
//
// Timing: the hook sleeps 30 s and the binary must exit within 10 s of the second
// signal, so a kill that never came fails the bound.
func TestRunSessionEndBlockCutBySignalKeeps130(t *testing.T) {
	bin := builtKirsch(t)

	t.Run("two signals", func(t *testing.T) {
		dir, storage := hookDir(t), t.TempDir()
		end := writeHookScript(t, dir, "end.sh", sleeperStart)
		e := newE2E(t, storageConfig(storage)+hookCfg("closer", "session_end", end, dir, "block"))
		r := startKirschRun(t, bin, e)
		r.waitFile(t, filepath.Join(dir, "started"))
		if err := r.cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond) // the first signal is handled before the second arrives
		if err := r.cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		if code := r.waitExit(t, 10*time.Second); code != exitInterrupted {
			t.Fatalf("exit code = %d, want 130\nstdout:\n%s\nstderr:\n%s", code, r.out.String(), r.err.String())
		}
		ls := parseLines(t, r.out.String())
		var activities, notices int
		for _, l := range ls {
			switch l.Type {
			case "activity":
				activities++
			case "notice":
				notices++
			}
		}
		// The host sends no warning for a hook a signal cut ("a hook a quit cut off
		// warns nothing", EndSession), so the stream has the activity pair and no
		// notice; the failure still counts for the exit code and loses to the signal.
		if activities != 2 || notices != 0 {
			t.Errorf("activity lines %d, notice lines %d; want 2 and 0 for the cut hook\n%s", activities, notices, r.out.String())
		}
		if last := ls[len(ls)-1]; last.Type != "session_ended" || last.Data["status"] != "interrupted" {
			t.Errorf("last line = %+v, want session_ended with status interrupted", last)
		}
		pidText, err := os.ReadFile(filepath.Join(dir, "pid"))
		if err != nil {
			t.Fatal(err)
		}
		pgid, err := strconv.Atoi(strings.TrimSpace(string(pidText)))
		if err != nil {
			t.Fatal(err)
		}
		dead := false
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if !groupAlive(t, pgid) {
				dead = true
				break
			}
		}
		if !dead {
			t.Errorf("the hook's process group %d is alive after the binary exited", pgid)
		}
	})

	t.Run("failing hook, no signal (control)", func(t *testing.T) {
		dir, storage := hookDir(t), t.TempDir()
		end := writeHookScript(t, dir, "end.sh", failScript("end.json"))
		e := newE2E(t, storageConfig(storage)+hookCfg("closer", "session_end", end, dir, "block"))
		r := startKirschRun(t, bin, e)
		if code := r.waitExit(t, 30*time.Second); code != exitDenied {
			t.Fatalf("exit code = %d, want 4\nstdout:\n%s\nstderr:\n%s", code, r.out.String(), r.err.String())
		}
		ls := parseLines(t, r.out.String())
		if last := ls[len(ls)-1]; last.Type != "session_ended" || last.Data["status"] != "denied" {
			t.Errorf("last line = %+v, want session_ended with status denied", last)
		}
	})
}

// rootCancelApp is the real App with one change: while RunSessionStart runs it
// cancels the App's root context (CancelRoot, the driver's own fallback) once the
// file `started` exists, so the start hook is killed by the root and not by a signal.
// Everything else, the host included, is the real App's.
type rootCancelApp struct {
	*app.App
	started string
}

// RunSessionStart runs the real call and cancels the root when the hook reports it
// started. The watcher gives up after 20 s and when the call returns.
func (r rootCancelApp) RunSessionStart(ctx context.Context, status io.Writer) error {
	done := make(chan struct{})
	defer close(done)
	go func() {
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			select {
			case <-done:
				return
			default:
			}
			if exists(r.started) {
				r.CancelRoot()
				return
			}
		}
	}()
	return r.App.RunSessionStart(ctx, status)
}

// TestRunRootCancelDuringSessionStartIsAPlainErrorRealApp (m85-d9 step B, review 5a
// W1; the real App, the real hook host and runner): the root is cancelled while a
// session_start hook sleeps. For a `block` hook the host returns a block failure
// (firstBlock selects what the root killed) and for a `warn` hook it returns nil, and
// the driver must end both the same way: exit 1, status error, no hook_blocked line,
// no model call, the driver's own stderr line, and the hook's process group gone. Each
// case runs twice, as a --json run and as a plain run (a progress writer on the same
// stderr), and the start error's own text is on stderr exactly once in both: the plain
// root-cancel run is the one where the outbox discards the error event, so the driver's
// line must stand in for the progress line (review 5b W1). The
// stream is not asserted to carry its error and session_ended lines: with the root
// cancelled the outbox discards them (W-a, design 2.8). The control is a `block` hook
// that fails by itself with the root alive: exit 4, one error line of kind
// hook_blocked, session_ended denied last.
func TestRunRootCancelDuringSessionStartIsAPlainErrorRealApp(t *testing.T) {
	cases := []struct {
		name, onError, script string
		cancelRoot            bool
		code                  int
		status, kind          string
	}{
		{"block hook, root cancelled", "block", sleeperStart, true, exitFailure, "error", ""},
		{"warn hook, root cancelled", "warn", sleeperStart, true, exitFailure, "error", ""},
		{"block hook fails, root alive (control)", "block", startBlockScript, false, exitDenied, "denied", "hook_blocked"},
	}
	for _, tc := range cases {
		for _, plain := range []bool{false, true} {
			name := tc.name
			if plain {
				name += ", plain run"
			}
			t.Run(name, func(t *testing.T) {
				dir, storage := hookDir(t), t.TempDir()
				start := writeHookScript(t, dir, "start.sh", tc.script)
				e := newE2E(t, storageConfig(storage)+hookCfg("starter", "session_start", start, dir, tc.onError))
				ws, err := workspace.Detect(e.repo)
				if err != nil {
					t.Fatal(err)
				}
				home, _ := os.UserHomeDir()
				cfg, warnings, err := loadStartConfig(ws, home)
				if err != nil {
					t.Fatal(err)
				}
				a, _, _ := buildApp(ws, &cfg, warnings, telemetry.Disabled())
				catalog, err := model.Load(config.ModelsPath(os.Getenv("XDG_CONFIG_HOME"), home))
				if err != nil {
					t.Fatal(err)
				}
				a.SetCatalog(catalog)
				a.SetGetenv(os.Getenv)

				out, stderr := &syncBuf{}, &syncBuf{}
				fe := jsonfe.New(out)
				// A plain run has a progress writer on the same stderr as the driver's own
				// lines; a --json run has none (run.go).
				var progress io.Writer
				if plain {
					progress = stderr
				}
				started := filepath.Join(dir, "never")
				if tc.cancelRoot {
					started = filepath.Join(dir, "started")
				}
				done := make(chan driveResult, 1)
				go func() {
					done <- drive(driveConfig{
						App: rootCancelApp{App: a, started: started}, Obs: newObserver(fe, 0, progress), Failed: fe.Failed(),
						Task: "do the task", Getenv: os.Getenv, Version: "test", SessionID: "sess",
						Endpoint: "lm", Model: "m", EndSession: headlessEndSession(a), Stderr: stderr,
					})
				}()
				var res driveResult
				select {
				case res = <-done:
				case <-time.After(30 * time.Second):
					t.Fatalf("drive did not return\nstdout:\n%s", out.String())
				}
				if res.Code != tc.code || res.Status != tc.status {
					t.Errorf("result = %+v, want code %d status %s\nstderr:\n%s\nstdout:\n%s", res, tc.code, tc.status, stderr.String(), out.String())
				}
				ls := parseLines(t, out.String())
				var kinds []any
				for _, l := range ls {
					if l.Type == "error" {
						kinds = append(kinds, l.Data["kind"])
					}
				}
				if n := e.model.requests.Load(); n != 0 {
					t.Errorf("the model received %d requests, want none", n)
				}
				// The start error's own text reaches stderr exactly once in either mode
				// (review 5b W1). The text is one of the host's two start errors (a block
				// failure, or the hooks cut off by the root), which neither the notice line
				// nor the "closing the output" line carries, so those cannot pass for it. In
				// a plain run with the root cancelled the outbox discards the error event,
				// so the progress writer has no line and the driver's is the one.
				text := stderr.String()
				if n := strings.Count(text, "so the session did not start") + strings.Count(text, "cancelled before the hooks finished"); n != 1 {
					t.Errorf("stderr holds the start error %d times, want once:\n%s", n, stderr.String())
				}
				if tc.cancelRoot {
					// With the root cancelled the App's outbox discards what it still holds,
					// the error line and session_ended among it (design 2.8, W-a of m8-d2,
					// recorded and not fixed in m85-d9), so the stream is not asserted to
					// end properly. What it must not say is that a hook blocked the start;
					// the exit code and the driver's own stderr line carry the failure.
					if slices.Contains(kinds, any("hook_blocked")) {
						t.Errorf("the stream says a hook blocked the start: %v", kinds)
					}
					if !strings.Contains(stderr.String(), "kirsch run: ") {
						t.Errorf("stderr = %q, want the driver's line for the failed start", stderr.String())
					}
				} else {
					if len(kinds) != 1 || kinds[0] != tc.kind {
						t.Errorf("error lines have kinds %v, want [%s]", kinds, tc.kind)
					}
					if last := ls[len(ls)-1]; last.Type != "session_ended" || last.Data["status"] != tc.status {
						t.Errorf("last line = %+v, want session_ended %s", last, tc.status)
					}
				}
				if tc.cancelRoot {
					pidText, err := os.ReadFile(filepath.Join(dir, "pid"))
					if err != nil {
						t.Fatal(err)
					}
					pgid, err := strconv.Atoi(strings.TrimSpace(string(pidText)))
					if err != nil {
						t.Fatal(err)
					}
					dead := false
					for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
						if !groupAlive(t, pgid) {
							dead = true
							break
						}
					}
					if !dead {
						t.Errorf("the hook's process group %d is alive after the run; ps rows (pid pgid stat command):\n%s", pgid, groupRows(pgid))
					}
				}
			})
		}
	}
}
