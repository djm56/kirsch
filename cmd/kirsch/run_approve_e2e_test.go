package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// End-to-end tests of `kirsch run --approve` (m8-d3 step C, design 10.3): the real
// App, the real JSON frontend, the real driver and loader, against a scripted
// model on a loopback port. Nothing is stubbed but the model.

// modelCall is one tool call a scripted turn makes.
type modelCall struct {
	name string
	args map[string]any
}

// modelTurn is one answer of the scripted model: its tool calls, or, with none, a
// closing text.
type modelTurn struct {
	calls []modelCall
}

// fakeModel is an openai-chat endpoint on loopback that answers request n with
// turn n of its script, and with a closing text after the script is spent. It
// counts the requests it receives.
type fakeModel struct {
	srv      *httptest.Server
	requests atomic.Int32

	mu     sync.Mutex
	bodies []string // the body of each request, in order (m85-d9: the canary control)
	// onRequest, when set, runs with the request's number (from 1) before the
	// answer is written, so a test can change the disk between two model calls
	// (m8-d9 step 4e). Set it through setOnRequest, never directly.
	onRequest func(n int)
}

// setOnRequest installs fn as the hook the endpoint runs before it answers each
// request. It takes the mutex, so the server goroutine's read is ordered after it.
func (m *fakeModel) setOnRequest(fn func(n int)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onRequest = fn
}

// requestBodies returns a copy of the bodies of the requests received so far.
func (m *fakeModel) requestBodies() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.bodies...)
}

// sseChunk renders one chat-completions stream chunk.
func sseChunk(delta map[string]any, finish string) string {
	choice := map[string]any{"index": 0, "delta": delta}
	if finish != "" {
		choice["finish_reason"] = finish
	}
	b, _ := json.Marshal(map[string]any{"choices": []any{choice}})
	return "data: " + string(b) + "\n\n"
}

// newFakeModel starts the scripted endpoint and closes it with the test.
func newFakeModel(t *testing.T, script ...modelTurn) *fakeModel {
	t.Helper()
	m := &fakeModel{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.bodies = append(m.bodies, string(body))
		hook := m.onRequest
		m.mu.Unlock()
		n := int(m.requests.Add(1))
		if hook != nil {
			hook(n)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if n > len(script) || len(script[n-1].calls) == 0 {
			_, _ = io.WriteString(w, sseChunk(map[string]any{"content": "All done."}, ""))
			_, _ = io.WriteString(w, sseChunk(map[string]any{}, "stop"))
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		for i, c := range script[n-1].calls {
			args, _ := json.Marshal(c.args)
			_, _ = io.WriteString(w, sseChunk(map[string]any{"tool_calls": []any{map[string]any{
				"index": i, "id": fmt.Sprintf("call_%d_%d", n, i), "type": "function",
				"function": map[string]any{"name": c.name, "arguments": string(args)},
			}}}, ""))
		}
		_, _ = io.WriteString(w, sseChunk(map[string]any{}, "tool_calls"))
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(m.srv.Close)
	return m
}

// config is a user config that makes the scripted endpoint the main one, followed
// by extra.
func (m *fakeModel) config(extra string) string {
	return "[provider]\ndefault = \"lm\"\n\n[provider.lm]\napi = \"openai-chat\"\nbase_url = \"" +
		m.srv.URL + "/v1\"\nauth = \"none\"\nmodel = \"m\"\n\n" + extra
}

// runLine is one line of the event stream.
type runLine struct {
	Type string         `json:"type"`
	Seq  int64          `json:"seq"`
	Data map[string]any `json:"data"`
}

// runResult is what one runCommand call produced.
type runResult struct {
	code           int
	stdout, stderr string
	lines          []runLine
}

// ofType returns the lines of one type, in order.
func (r runResult) ofType(typ string) []runLine {
	var out []runLine
	for _, l := range r.lines {
		if l.Type == typ {
			out = append(out, l)
		}
	}
	return out
}

// e2e is the environment of one end-to-end run: an isolated home and config, a
// workspace repository holding a.go, and a scripted model.
type e2e struct {
	t     *testing.T
	repo  string
	model *fakeModel
}

// newE2E builds the environment. extraConfig is appended to the user config.
func newE2E(t *testing.T, extraConfig string, script ...modelTurn) *e2e {
	t.Helper()
	repo := gitRepoOrSkip(t)
	cfgHome := isolatedEnv(t)
	m := newFakeModel(t, script...)
	writeUserConfig(t, cfgHome, m.config(extraConfig))
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &e2e{t: t, repo: repo, model: m}
}

// run calls runCommand with --json, the workspace, args and a task.
func (e *e2e) run(args ...string) runResult {
	e.t.Helper()
	var stdout, stderr bytes.Buffer
	full := append([]string{"--json", "--workspace", e.repo}, args...)
	full = append(full, "do the task")
	code := runCommand(full, strings.NewReader(""), &stdout, &stderr)
	res := runResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
	for _, l := range strings.Split(strings.TrimSpace(res.stdout), "\n") {
		if l == "" {
			continue
		}
		var v runLine
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			e.t.Fatalf("stdout holds a line that is not an event: %q\nstderr:\n%s", l, res.stderr)
		}
		res.lines = append(res.lines, v)
	}
	return res
}

// policyFile writes body to a file outside every place the run works in.
func (e *e2e) policyFile(body string) string {
	e.t.Helper()
	return writeIn(e.t, plainFolder(e.t), "policy.toml", body)
}

// runCmd is a scripted run_command call.
func runCmd(argv ...string) modelCall {
	return modelCall{"run_command", map[string]any{"argv": argv}}
}

// patchA is a scripted apply_patch call that edits a.go.
func patchA() modelCall {
	return modelCall{"apply_patch", map[string]any{
		"diff":        "--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-package main\n+package other\n",
		"description": "rename the package",
	}}
}

// patchDotGit is a scripted apply_patch call to a path the workspace refuses.
func patchDotGit() modelCall {
	return modelCall{"apply_patch", map[string]any{
		"diff":        "--- a/.git/config\n+++ b/.git/config\n@@ -1 +1 @@\n-a\n+b\n",
		"description": "edit the repository's config",
	}}
}

// allowLsAndPatches allows `ls` and any patch to an existing file at level edits.
const allowLsAndPatches = "[commands]\nallow = [\"ls\"]\n[patches]\nlevel = \"edits\"\npaths = [\"**\"]\n"

// TestRunWithABadFileExitsOneBeforeTheModel (10.3): each file the loader refuses
// ends the run with exit 1 before any model call: the scripted endpoint sees no
// request, stdout holds no event, and stderr starts "kirsch run: approval file:". A
// file with a bad entry does not repeat its content: a marker word placed in an
// unknown key, an allow entry and a path glob is absent from stderr.
func TestRunWithABadFileExitsOneBeforeTheModel(t *testing.T) {
	e := newE2E(t, "")
	plain := plainFolder(t)
	if err := os.MkdirAll(filepath.Join(plain, "folder.toml"), 0o755); err != nil {
		t.Fatal(err)
	}
	good := writeIn(t, plain, "good.toml", approveValid)
	link := filepath.Join(plain, "link.toml")
	linked := os.Symlink(good, link) == nil

	for _, tc := range []struct {
		name string
		path string
		skip bool
		want string
	}{
		{"missing", filepath.Join(plain, "missing.toml"), false, "cannot be read"},
		{"a folder", filepath.Join(plain, "folder.toml"), false, "not a regular file"},
		{"a symlink", link, !linked, "symbolic link"},
		{"inside the workspace", writeIn(t, e.repo, "policy.toml", approveValid), false, "inside the workspace"},
		{"an unknown key", writeIn(t, plain, "unknown.toml", "SECRETWORD_KEY = 1\n"+approveValid), false, "unknown key"},
		{"a refused entry", writeIn(t, plain, "entry.toml", "[commands]\nallow = [\"ls\", \"sh -c SECRETWORD\"]\n"), false, "commands.allow"},
		{"a refused glob", writeIn(t, plain, "glob.toml", "paths_deny = [\"../SECRETWORD_GLOB\"]\n"+approveValid), false, "paths_deny"},
		{"approves nothing", writeIn(t, plain, "nothing.toml", "# only a comment\n"), false, "approves nothing"},
		{"not TOML", writeIn(t, plain, "syntax.toml", "SECRETWORD = = =\n"), false, "TOML"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skip {
				t.Skip("symlinks are not available")
			}
			before := e.model.requests.Load()
			res := e.run("--approve", tc.path)
			if res.code != exitFailure || res.stdout != "" {
				t.Errorf("code %d, stdout %q, want exit 1 and no event", res.code, res.stdout)
			}
			if !strings.HasPrefix(res.stderr, "kirsch run: approval file: ") || !strings.Contains(res.stderr, tc.want) {
				t.Errorf("stderr = %q, want kirsch run: approval file: naming %q", res.stderr, tc.want)
			}
			if strings.Contains(res.stderr, "SECRETWORD") {
				t.Errorf("stderr repeats the file's content: %q", res.stderr)
			}
			if n := e.model.requests.Load() - before; n != 0 {
				t.Errorf("the model received %d requests, want none", n)
			}
		})
	}
}

// TestRunDenialExitsFour (10.3): a file that allows nothing the model asks for. The
// command is denied with an approval_denied line whose source is policy-file, the
// patch likewise, no approval_granted line is written, the tool results say the
// request was rejected, and the run ends with exit 4 and the status denied. The two
// requests are in separate turns: when a call fails, the agent loop does not run the
// later calls of the same message ("not run: an earlier call in this message
// failed"), so a second call in the same round would never be asked.
func TestRunDenialExitsFour(t *testing.T) {
	e := newE2E(t, "", modelTurn{calls: []modelCall{runCmd("git", "status")}}, modelTurn{calls: []modelCall{patchA()}})
	res := e.run("--approve", e.policyFile("[commands]\nallow = [\"ls\"]\n"))
	if res.code != exitDenied {
		t.Fatalf("code = %d, want 4\nstderr:\n%s", res.code, res.stderr)
	}
	denied := res.ofType("approval_denied")
	if len(denied) != 2 {
		t.Fatalf("approval_denied lines = %d, want 2 (the command and the patch)\n%s", len(denied), res.stdout)
	}
	for _, d := range denied {
		if d.Data["source"] != "policy-file" || !strings.Contains(fmt.Sprint(d.Data["reason"]), "approval file") {
			t.Errorf("denied line = %+v, want source policy-file and a reason from the file", d.Data)
		}
	}
	if g := res.ofType("approval_granted"); len(g) != 0 {
		t.Errorf("approval_granted lines = %d, want none", len(g))
	}
	for _, c := range res.ofType("tool_completed") {
		if c.Data["ok"] != false {
			t.Errorf("a denied request completed ok: %+v", c.Data)
		}
	}
	if end := res.lines[len(res.lines)-1]; end.Type != "session_ended" || end.Data["status"] != "denied" {
		t.Errorf("last line = %+v, want session_ended denied", end)
	}
	if b, _ := os.ReadFile(filepath.Join(e.repo, "a.go")); string(b) != "package main\n" {
		t.Errorf("a.go = %q, a denied patch changed it", b)
	}
}

// TestRunApprovalExitsZero (10.3): an allowed command and an allowed patch run. An
// approval_granted line with source policy-file follows each request, tool_completed
// follows each grant with ok true, the patch is on disk and the run ends with exit 0.
func TestRunApprovalExitsZero(t *testing.T) {
	e := newE2E(t, "", modelTurn{calls: []modelCall{runCmd("ls"), patchA()}})
	res := e.run("--approve", e.policyFile(allowLsAndPatches))
	if res.code != exitDone {
		t.Fatalf("code = %d, want 0\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	granted := res.ofType("approval_granted")
	if len(granted) != 2 {
		t.Fatalf("approval_granted lines = %d, want 2\n%s", len(granted), res.stdout)
	}
	for _, g := range granted {
		if g.Data["source"] != "policy-file" {
			t.Errorf("granted line = %+v, want source policy-file", g.Data)
		}
	}
	if d := res.ofType("approval_denied"); len(d) != 0 {
		t.Errorf("approval_denied lines = %d, want none", len(d))
	}
	done := res.ofType("tool_completed")
	if len(done) != 2 {
		t.Fatalf("tool_completed lines = %d, want 2", len(done))
	}
	for _, c := range done {
		if c.Data["ok"] != true {
			t.Errorf("tool_completed = %+v, want ok", c.Data)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(e.repo, "a.go")); string(b) != "package other\n" {
		t.Errorf("a.go = %q, want the patch applied", b)
	}
}

// TestRunMixedAllowAndDeny (10.3): one request allowed and one denied. The run
// completes, the allowed command ran, the denied patch did not apply, and the exit
// is 4.
func TestRunMixedAllowAndDeny(t *testing.T) {
	e := newE2E(t, "", modelTurn{calls: []modelCall{runCmd("ls"), runCmd("git", "status")}})
	res := e.run("--approve", e.policyFile("[commands]\nallow = [\"ls\"]\n"))
	if res.code != exitDenied {
		t.Fatalf("code = %d, want 4\nstderr:\n%s", res.code, res.stderr)
	}
	if g, d := len(res.ofType("approval_granted")), len(res.ofType("approval_denied")); g != 1 || d != 1 {
		t.Errorf("granted %d, denied %d, want one of each", g, d)
	}
	var ok, failed int
	for _, c := range res.ofType("tool_completed") {
		if c.Data["ok"] == true {
			ok++
		} else {
			failed++
		}
	}
	if ok != 1 || failed != 1 {
		t.Errorf("tool_completed: %d ok, %d failed, want one of each", ok, failed)
	}
	if len(res.ofType("text")) == 0 {
		t.Error("the run did not complete: no closing text")
	}
}

// TestRunRefusedByConfigDenyExitsFour (10.3, U14): with a file loaded, the model
// asks for a command a config deny entry matches and for a patch to a path the
// workspace refuses, both refused before any approval is asked. No approval line is
// written for either, and the run still ends with exit 4. The same run without
// --approve ends with exit 0: a run with no file keeps m8-d2's behaviour.
func TestRunRefusedByConfigDenyExitsFour(t *testing.T) {
	// One request a turn: a failed call stops the later calls of its message.
	e := newE2E(t, "[policy]\ndeny = [\"git push *\"]\n",
		modelTurn{calls: []modelCall{runCmd("git", "push", "origin")}}, modelTurn{calls: []modelCall{patchDotGit()}})
	file := e.policyFile(allowLsAndPatches)

	res := e.run("--approve", file)
	if res.code != exitDenied {
		t.Fatalf("with a file: code = %d, want 4\nstderr:\n%s\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	for _, typ := range []string{"approval_requested", "approval_denied", "approval_granted"} {
		if n := len(res.ofType(typ)); n != 0 {
			t.Errorf("%s lines = %d, want none: both refusals come before an approval is asked", typ, n)
		}
	}
	if end := res.lines[len(res.lines)-1]; end.Type != "session_ended" || end.Data["status"] != "denied" {
		t.Errorf("last line = %+v, want session_ended denied", end)
	}

	// In plain mode the two refusals show as progress lines on standard error.
	e.model.requests.Store(0)
	var stdout, stderr bytes.Buffer
	args := []string{"--workspace", e.repo, "--approve", file, "do the task"}
	if code := runCommand(args, strings.NewReader(""), &stdout, &stderr); code != exitDenied {
		t.Errorf("plain, with a file: code = %d, want 4", code)
	}
	if n := strings.Count(stderr.String(), "kirsch: approval refused (policy): "); n != 2 {
		t.Errorf("refusal progress lines = %d, want 2\n%s", n, stderr.String())
	}

	// The same script again, without --approve: m8-d2's behaviour, nothing counted.
	e.model.requests.Store(0)
	res = e.run()
	if res.code != exitDone {
		t.Errorf("without a file: code = %d, want 0\nstderr:\n%s", res.code, res.stderr)
	}
}

// TestRunStartNoticeHasDigestAndNoPath (TestStartNoticeHasHashAndNoPath, 10.3): the
// event stream carries one notice with the counts, the level and the first 12 hex
// digits of the file's SHA-256; neither the path nor any folder of it appears
// anywhere in the stream; the path goes to standard error.
func TestRunStartNoticeHasDigestAndNoPath(t *testing.T) {
	e := newE2E(t, "")
	body := "[commands]\nallow = [\"ls\", \"git status\"]\ndeny = [\"git push *\"]\n[patches]\nlevel = \"edits\"\npaths = [\"internal/**\"]\n"
	path := e.policyFile(body)
	res := e.run("--approve", path)
	if res.code != exitDone {
		t.Fatalf("code = %d\nstderr:\n%s", res.code, res.stderr)
	}
	var notices []string
	for _, n := range res.ofType("notice") {
		if s := fmt.Sprint(n.Data["text"]); strings.HasPrefix(s, "approval file loaded") {
			notices = append(notices, s)
		}
	}
	if len(notices) != 1 {
		t.Fatalf("approval file notices = %q, want exactly one", notices)
	}
	loaded, err := loadApprovalFile(path, literalWS(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if want := "approval file loaded: 2 allow, 1 deny, patches edits, sha256 " + loaded.SHA256[:12]; notices[0] != want {
		t.Errorf("notice = %q, want %q", notices[0], want)
	}
	for _, leak := range []string{path, filepath.Dir(path), filepath.Base(filepath.Dir(path))} {
		if strings.Contains(res.stdout, leak) {
			t.Errorf("the event stream names %q", leak)
		}
	}
	if !strings.Contains(res.stderr, "kirsch: approval file "+path) {
		t.Errorf("stderr = %q, want the path on standard error", res.stderr)
	}
}

// TestApproveWithStrictAgentExitsOne (10.3): --agent with a profile whose preset
// asks for every approval, together with --approve, ends the run with exit 1 before
// any model call, naming the agent; a profile with the default preset is accepted.
func TestApproveWithStrictAgentExitsOne(t *testing.T) {
	e := newE2E(t, "")
	agents := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "kirsch", "agents")
	for name, preset := range map[string]string{"careful": "careful", "readonly": "read-only", "plain": "default"} {
		writeIn(t, agents, name+".md", "---\ndescription: d\npolicy: "+preset+"\n---\nbody\n")
	}
	path := e.policyFile(approveValid)
	for _, name := range []string{"careful", "readonly"} {
		t.Run(name, func(t *testing.T) {
			before := e.model.requests.Load()
			res := e.run("--agent", name, "--approve", path)
			if res.code != exitFailure {
				t.Errorf("code = %d, want 1\nstderr:\n%s", res.code, res.stderr)
			}
			if !strings.Contains(res.stderr, "kirsch run: approval file: ") || !strings.Contains(res.stderr, name) {
				t.Errorf("stderr = %q, want a refusal naming the agent %q", res.stderr, name)
			}
			if n := e.model.requests.Load() - before; n != 0 {
				t.Errorf("the model received %d requests, want none", n)
			}
		})
	}
	if res := e.run("--agent", "plain", "--approve", path); res.code != exitDone {
		t.Errorf("a default-preset agent: code = %d, want 0\nstderr:\n%s", res.code, res.stderr)
	}
}

// TestRunUsageListsApprove (10.3): the help names --approve, and the sentence that
// said a policy file does not exist is gone. It also pins that the usage text and
// the flag set agree.
func TestRunUsageListsApprove(t *testing.T) {
	if !strings.Contains(runUsageText, "--approve <path>") {
		t.Error("runUsageText does not list --approve")
	}
	for _, stale := range []string{"until a policy file exists", "denied until"} {
		if strings.Contains(runUsageText, stale) {
			t.Errorf("runUsageText still holds the stale text %q", stale)
		}
	}
	var out, errb bytes.Buffer
	if _, done, err := parseRunFlags([]string{"-h"}, &out, &errb); err != nil || !done || !strings.Contains(out.String(), "--approve") {
		t.Errorf("-h: err %v, done %v, mentions --approve %v", err, done, strings.Contains(out.String(), "--approve"))
	}
}

// TestTUIDoesNotKnowApprove (10.3, layer 1 of design 8.3): the TUI's own flag set
// has no --approve, so `kirsch --approve x` and `kirsch resume --approve x` are flag
// errors and no program starts. The flag exists only in parseRunFlags.
func TestTUIDoesNotKnowApprove(t *testing.T) {
	for _, args := range [][]string{
		{"--approve", "x"},
		{"--approve=x"},
		{"resume", "--approve", "x"},
		{"--workspace", t.TempDir(), "--approve", "x"},
	} {
		var stdout, stderr bytes.Buffer
		err := run(args, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error()+stderr.String(), "approve") {
			t.Errorf("run(%v) = %v, want a flag error naming approve", args, err)
		}
		if stdout.Len() != 0 {
			t.Errorf("run(%v) wrote to stdout: %q", args, stdout.String())
		}
	}
	// The control: the flag is known to `run`.
	var out, errb bytes.Buffer
	if _, _, err := parseRunFlags([]string{"--approve", "x", "t"}, &out, &errb); err != nil {
		t.Errorf("parseRunFlags rejects --approve: %v", err)
	}
}

// TestLoaderHasOneCaller (10.3, layer 4 of design 8.3): the loader's name appears in
// the non-test Go files of cmd/kirsch only in its own file and in run.go, where
// startRun calls it, so the TUI's start path in main.go cannot grow a second caller
// unnoticed. The policy package's File type likewise appears nowhere else in main.go.
func TestLoaderHasOneCaller(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		src := string(b)
		if name == "run_approve.go" {
			continue // the loader's own file
		}
		if strings.Contains(src, "loadApprovalFile") && name != "run.go" {
			t.Errorf("%s names loadApprovalFile; only run.go (startRun) may call the loader", name)
		}
		if name == "main.go" && (strings.Contains(src, "run_approve") || strings.Contains(src, "approvalFile") ||
			strings.Contains(src, "policy.ParseFile")) {
			t.Errorf("main.go, the TUI's start path, reaches the approval file")
		}
	}
	if checked < 5 {
		t.Fatalf("read %d Go files; the working folder is probably wrong", checked)
	}
	// The one caller is the one the design names: run.go calls it, once.
	b, err := os.ReadFile("run.go")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "loadApprovalFile("); n != 1 {
		t.Errorf("run.go calls loadApprovalFile %d times, want exactly 1", n)
	}
}
