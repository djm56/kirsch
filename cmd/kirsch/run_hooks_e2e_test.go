//go:build !windows

package main

// End-to-end tests of the hook forms of `kirsch run` (m85-d9 step A): the real
// App, the real JSON frontend, the real driver and the real hook runner, against a
// scripted model on a loopback port. Hooks are small sh scripts written into the
// test's own temp folders. A signal goes only to a process the test started, by its
// pid, and the binary under test is built into a temp folder (builtKirsch).

import (
	"bytes"
	"encoding/json"
	"fmt"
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

	// Control: the same hook with on_error warn goes on. It also shows the lock was
	// released by the blocked run: no "another Kirsch is running" warning.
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
	if strings.Contains(ctl.stdout, "another Kirsch is running") {
		t.Error("the lock of the blocked run was not released")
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
// the same lines it did before this step: session_started, the model's lines and
// session_ended, and no activity, context_added or error line. It is the control for
// the other tests of this file.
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
	if want := []string{"session_started", "text", "usage", "session_usage", "turn_complete", "session_ended"}; !slices.Equal(types, want) {
		t.Errorf("lines = %v, want %v (the lines of a one-turn run before m85-d9)", types, want)
	}
}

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
