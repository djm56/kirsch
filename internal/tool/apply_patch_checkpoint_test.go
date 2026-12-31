package tool

// Tests for m8-d6 step 3b in this package: where ApplyPatch.Invoke takes its
// checkpoint, and RunGitWith. No test here runs the real git: RunGitWith is
// driven through a stub "git" script earlier on PATH, so no repository is
// touched.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
)

// cpDiff changes file.txt by one line.
const cpDiff = "--- a/file.txt\n+++ b/file.txt\n@@ -1,3 +1,3 @@\n line1\n-line2\n+new line2\n line3\n"

const (
	cpOld = "line1\nline2\nline3\n"
	cpNew = "line1\nnew line2\nline3\n"
)

// fakeCheckpointer records what the files held when Begin, Applied and Failed
// ran, and the order of every event of a patch (the approver logs into the same
// list).
type fakeCheckpointer struct {
	path string // the file to watch

	mu      sync.Mutex
	log     []string
	begins  int
	applied int
	failed  int

	beginSaw, appliedSaw string
	beginErr             error
	beginHook            func() // runs inside Begin, before it returns
	failedCause          error
	appliedNote          string
	failedNote           string
	panicInApplied       bool
}

// read returns the watched file's content, or "missing".
func (f *fakeCheckpointer) read() string {
	b, err := os.ReadFile(f.path)
	if err != nil {
		return "missing"
	}
	return string(b)
}

// note appends one event to the log.
func (f *fakeCheckpointer) note(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, s)
}

// Begin implements Checkpointer.
func (f *fakeCheckpointer) Begin(_ context.Context, _ []patch.FileChange) (PatchCheckpoint, error) {
	f.mu.Lock()
	f.begins++
	f.mu.Unlock()
	f.note("begin")
	f.beginSaw = f.read()
	if f.beginHook != nil {
		f.beginHook()
	}
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return &fakeOpen{f: f}, nil
}

// fakeOpen is the open checkpoint of a fakeCheckpointer.
type fakeOpen struct{ f *fakeCheckpointer }

// Applied implements PatchCheckpoint.
func (o *fakeOpen) Applied(context.Context) string {
	o.f.mu.Lock()
	o.f.applied++
	o.f.mu.Unlock()
	o.f.note("applied")
	o.f.appliedSaw = o.f.read()
	if o.f.panicInApplied {
		panic("applied panics")
	}
	return o.f.appliedNote
}

// Failed implements PatchCheckpoint.
func (o *fakeOpen) Failed(_ context.Context, cause error) string {
	o.f.mu.Lock()
	o.f.failed++
	o.f.failedCause = cause
	o.f.mu.Unlock()
	o.f.note("failed")
	return o.f.failedNote
}

// loggingApprover logs "approval" into the checkpointer's log and answers.
type loggingApprover struct {
	f        *fakeCheckpointer
	decision policy.Decision
	during   func() // runs inside Request, before it answers
}

func (a loggingApprover) Request(context.Context, ApprovalRequest) policy.Decision {
	a.f.note("approval")
	if a.during != nil {
		a.during()
	}
	return a.decision
}

func (loggingApprover) Resolve(int64, policy.Decision) {}

func (loggingApprover) Refused(string, string) {}

// cpFixture builds a workspace with file.txt holding cpOld and a fake
// checkpointer watching it.
func cpFixture(t *testing.T) (*ApplyPatch, *fakeCheckpointer, string) {
	t.Helper()
	ws := newTestWorkspace(t)
	path := filepath.Join(ws.Root, "file.txt")
	if err := os.WriteFile(path, []byte(cpOld), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeCheckpointer{path: path}
	tl := &ApplyPatch{WS: ws, Approver: loggingApprover{f: f, decision: policy.DecisionAllow}, Checkpoints: f}
	return tl, f, path
}

// invoke runs the tool on diff.
func invoke(ctx context.Context, tl *ApplyPatch, diff string) Result {
	raw, _ := json.Marshal(applyPatchInput{Diff: diff})
	return tl.Invoke(ctx, raw)
}

// TestCheckpointBeforeCommitSeesPreState: entry point ApplyPatch.Invoke. Begin
// runs after the approval and while file.txt still holds the old content;
// Applied runs after Commit, while it holds the new; Applied's note is appended
// to the result the model reads.
func TestCheckpointBeforeCommitSeesPreState(t *testing.T) {
	tl, f, _ := cpFixture(t)
	f.appliedNote = " (note from Applied)"

	res := invoke(context.Background(), tl, cpDiff)
	if !res.OK {
		t.Fatalf("result = %+v", res)
	}
	if got, want := strings.Join(f.log, ","), "approval,begin,applied"; got != want {
		t.Errorf("event order = %s, want %s", got, want)
	}
	if f.beginSaw != cpOld {
		t.Errorf("Begin saw %q, want the old content", f.beginSaw)
	}
	if f.appliedSaw != cpNew {
		t.Errorf("Applied saw %q, want the new content", f.appliedSaw)
	}
	if !strings.HasSuffix(res.Content, " (note from Applied)") {
		t.Errorf("content %q lacks the note of Applied", res.Content)
	}
}

// TestCheckpointNotTakenWhenNotCommitted: entry point ApplyPatch.Invoke. A patch
// that is denied, cancelled before the write, malformed, aimed outside the
// workspace or unable to apply never reaches Commit, so Begin is never called.
func TestCheckpointNotTakenWhenNotCommitted(t *testing.T) {
	t.Run("denied", func(t *testing.T) {
		tl, f, _ := cpFixture(t)
		tl.Approver = loggingApprover{f: f, decision: policy.DecisionDeny}
		if res := invoke(context.Background(), tl, cpDiff); res.OK {
			t.Fatal("a denied patch applied")
		}
		if f.begins != 0 {
			t.Errorf("Begin ran %d times", f.begins)
		}
	})
	t.Run("cancelled during approval", func(t *testing.T) {
		tl, f, path := cpFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		tl.Approver = loggingApprover{f: f, decision: policy.DecisionAllow, during: cancel}
		res := invoke(ctx, tl, cpDiff)
		if res.OK || res.Error == nil || res.Error.Kind != KindCancelled {
			t.Fatalf("result = %+v, want a cancelled failure", res)
		}
		if f.begins != 0 {
			t.Errorf("Begin ran %d times", f.begins)
		}
		if got, _ := os.ReadFile(path); string(got) != cpOld {
			t.Errorf("file = %q, want it untouched", got)
		}
	})
	t.Run("parse failure", func(t *testing.T) {
		tl, f, _ := cpFixture(t)
		if res := invoke(context.Background(), tl, "not a diff"); res.OK {
			t.Fatal("a malformed diff applied")
		}
		if f.begins != 0 {
			t.Errorf("Begin ran %d times", f.begins)
		}
	})
	t.Run("resolve failure", func(t *testing.T) {
		tl, f, _ := cpFixture(t)
		diff := "--- a/.env\n+++ b/.env\n@@ -1 +1,2 @@\n a\n+b\n"
		if res := invoke(context.Background(), tl, diff); res.OK {
			t.Fatal("a patch to a denied path applied")
		}
		if f.begins != 0 {
			t.Errorf("Begin ran %d times", f.begins)
		}
	})
	t.Run("stage failure", func(t *testing.T) {
		tl, f, _ := cpFixture(t)
		diff := "--- a/file.txt\n+++ b/file.txt\n@@ -1,3 +1,3 @@\n other\n-nothing\n+x\n lines\n"
		if res := invoke(context.Background(), tl, diff); res.OK {
			t.Fatal("a patch that does not fit applied")
		}
		if f.begins != 0 {
			t.Errorf("Begin ran %d times", f.begins)
		}
	})
}

// TestCheckpointFailureRefusesPatch: entry point ApplyPatch.Invoke. A Begin error
// applies nothing: the result is an internal failure carrying the fixed prefix,
// file.txt is as it was, no temp file is left, and neither Applied nor Failed is
// called (nothing is open). A Begin that fails because the turn was cancelled is
// reported as cancelled.
func TestCheckpointFailureRefusesPatch(t *testing.T) {
	tl, f, path := cpFixture(t)
	f.beginErr = errors.New("disk is full")
	before := countFilesInDir(t, filepath.Dir(path))

	res := invoke(context.Background(), tl, cpDiff)
	if res.OK || res.Error == nil || res.Error.Kind != KindInternal {
		t.Fatalf("result = %+v, want an internal failure", res)
	}
	const prefix = "patch not applied: could not save a checkpoint: "
	if !strings.HasPrefix(res.Error.Message, prefix) || !strings.Contains(res.Error.Message, "disk is full") {
		t.Errorf("message = %q, want the fixed prefix and the reason", res.Error.Message)
	}
	if got, _ := os.ReadFile(path); string(got) != cpOld {
		t.Errorf("file = %q, want it untouched", got)
	}
	if after := countFilesInDir(t, filepath.Dir(path)); after != before {
		t.Errorf("files: %d before, %d after; the staged handle was not discarded", before, after)
	}
	if f.applied != 0 || f.failed != 0 {
		t.Errorf("Applied ran %d times and Failed %d after a failed Begin, want neither", f.applied, f.failed)
	}

	// A cancelled turn is not an internal error.
	tl2, f2, _ := cpFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f2.beginHook = cancel
	f2.beginErr = context.Canceled
	res = invoke(ctx, tl2, cpDiff)
	if res.OK || res.Error == nil || res.Error.Kind != KindCancelled {
		t.Errorf("a Begin cancelled with its turn gave %+v, want a cancelled failure", res)
	}
}

// TestCheckpointReleasedOnEveryExit: entry point ApplyPatch.Invoke. Exactly one
// of Applied or Failed runs for every Begin that returned: Applied after a
// commit, Failed after a commit error (its note is added to the failure), and
// not both when Applied itself panics (Begin's lock is released once).
func TestCheckpointReleasedOnEveryExit(t *testing.T) {
	t.Run("commit succeeds", func(t *testing.T) {
		tl, f, _ := cpFixture(t)
		if res := invoke(context.Background(), tl, cpDiff); !res.OK {
			t.Fatalf("result = %+v", res)
		}
		if f.applied != 1 || f.failed != 0 {
			t.Errorf("Applied %d, Failed %d, want 1 and 0", f.applied, f.failed)
		}
	})
	t.Run("commit fails", func(t *testing.T) {
		tl, f, path := cpFixture(t)
		// The user edits the file during the approval wait, so Commit refuses the
		// patch (ErrTargetChanged) with nothing written.
		tl.Approver = loggingApprover{f: f, decision: policy.DecisionAllow, during: func() {
			if err := os.WriteFile(path, []byte(cpOld+"edit\n"), 0o644); err != nil {
				t.Error(err)
			}
		}}
		f.failedNote = " (note from Failed)"
		res := invoke(context.Background(), tl, cpDiff)
		if res.OK || res.Error == nil {
			t.Fatalf("result = %+v, want a failure", res)
		}
		if f.applied != 0 || f.failed != 1 {
			t.Fatalf("Applied %d, Failed %d, want 0 and 1", f.applied, f.failed)
		}
		var ae *patch.ApplyError
		if !errors.As(f.failedCause, &ae) || ae.Kind != patch.ErrTargetChanged {
			t.Errorf("Failed got cause %v, want the ErrTargetChanged apply error", f.failedCause)
		}
		if !strings.HasSuffix(res.Error.Message, " (note from Failed)") || !strings.HasSuffix(res.DisplaySummary, " (note from Failed)") {
			t.Errorf("failure %q / %q lacks the note of Failed", res.Error.Message, res.DisplaySummary)
		}
	})
	t.Run("Applied panics", func(t *testing.T) {
		tl, f, _ := cpFixture(t)
		f.panicInApplied = true
		func() {
			defer func() {
				if recover() == nil {
					t.Error("the panic did not reach the caller")
				}
			}()
			invoke(context.Background(), tl, cpDiff)
		}()
		if f.applied != 1 || f.failed != 0 {
			t.Errorf("Applied %d, Failed %d after a panic in Applied, want 1 and 0 (one release only)", f.applied, f.failed)
		}
	})
}

// TestApplyPatchWithoutCheckpointerStillApplies: entry point ApplyPatch.Invoke. A
// nil Checkpoints field means no checkpoint, which the tool's other tests rely on.
func TestApplyPatchWithoutCheckpointerStillApplies(t *testing.T) {
	tl, _, path := cpFixture(t)
	tl.Checkpoints = nil
	if res := invoke(context.Background(), tl, cpDiff); !res.OK {
		t.Fatalf("result = %+v", res)
	}
	if got, _ := os.ReadFile(path); string(got) != cpNew {
		t.Errorf("file = %q, want the patch applied", got)
	}
}

// ── RunGitWith ──────────────────────────────────────────────────────────────

// stubGit puts an executable shell script named git first on PATH and returns
// the folder. The real git is never run by these tests.
func stubGit(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stub git is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\n"+script), 0o755); err != nil { // #nosec G306 -- a test stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// TestRunGitWithStreamsAndScrubsEnv: entry point RunGitWith. Stdout goes to the
// writer and the returned string is empty; GIT_DIR and the other repository
// variables are dropped like RunGit drops them; GIT_INDEX_FILE is passed only
// when IndexFile is set, and a relative IndexFile is refused without running git.
func TestRunGitWithStreamsAndScrubsEnv(t *testing.T) {
	// The stub prints only the four variables this test set itself, by exact name,
	// so a failure message never holds any other value of the environment.
	stubGit(t, "echo \"ARGS:$*\"\nenv | grep -e '^GIT_DIR=' -e '^GIT_WORK_TREE=' -e '^GIT_INDEX_FILE=' -e '^GIT_LITERAL_PATHSPECS=' | sort\n")
	t.Setenv("GIT_DIR", "/nonexistent/dir")
	t.Setenv("GIT_WORK_TREE", "/nonexistent/tree")
	t.Setenv("GIT_INDEX_FILE", "/nonexistent/index")
	t.Setenv("GIT_LITERAL_PATHSPECS", "1")

	var buf bytes.Buffer
	out, err := RunGitWith(context.Background(), "/work", GitOptions{Stdout: &buf}, "status")
	if err != nil {
		t.Fatalf("RunGitWith: %v", err)
	}
	if out != "" {
		t.Errorf("returned %d bytes with Stdout set, want none", len(out))
	}
	got := buf.String()
	if !strings.HasPrefix(got, "ARGS:-C /work status\n") {
		t.Errorf("output does not start with the -C form")
	}
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_LITERAL_PATHSPECS"} {
		if strings.Contains(got, name+"=") {
			t.Errorf("%s reached git", name)
		}
	}

	idx := filepath.Join(t.TempDir(), "index")
	out, err = RunGitWith(context.Background(), "/work", GitOptions{IndexFile: idx}, "status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "GIT_INDEX_FILE="+idx+"\n") {
		t.Errorf("the requested GIT_INDEX_FILE did not reach git")
	}
	if strings.Contains(out, "GIT_DIR=") {
		t.Errorf("GIT_DIR reached git with IndexFile set")
	}

	if _, err := RunGitWith(context.Background(), "/work", GitOptions{IndexFile: "relative/index"}, "status"); err == nil {
		t.Error("a relative IndexFile was accepted")
	}
}

// TestRunGitWithEnv (m8-d9 test 27): entry point RunGitWith. With GitOptions.Env
// set, the child sees exactly that environment: a GIT_ variable gitEnv would
// keep or drop is there because the caller put it there, and no variable of the
// parent process leaks in. IndexFile is still appended, and the caller's slice is
// not changed. With Env nil, gitEnv() applies as before (the control): it keeps
// the parent's other variables and a GIT_ variable like GIT_CONFIG_COUNT, and
// removes GIT_DIR.
func TestRunGitWithEnv(t *testing.T) {
	// The stub prints only four variables by exact name, and the test sets every
	// one of them to a fixed literal in the parent, so a value that shows up is
	// never one the developer's environment holds. Failure messages name
	// variables and print no output. The closing true keeps the stub's exit status
	// 0 when grep finds nothing, as it does for an empty Env. The first line is a
	// fixed marker, so a test that expects "no variable leaked" can first check that
	// the stub ran at all: an empty output must not pass for a stub that never ran.
	stubGit(t, "echo STUB_RAN\nenv | grep -e '^GIT_DIR=' -e '^GIT_CONFIG_COUNT=' -e '^GIT_INDEX_FILE=' -e '^KIRSCH_PARENT_ONLY='\ntrue\n")
	t.Setenv("GIT_DIR", "/nonexistent/dir")
	t.Setenv("GIT_CONFIG_COUNT", "7")
	t.Setenv("GIT_INDEX_FILE", "/nonexistent/parent-index")
	t.Setenv("KIRSCH_PARENT_ONLY", "1")

	lines := func(out string) map[string]bool {
		set := make(map[string]bool)
		for _, l := range strings.Split(out, "\n") {
			set[l] = true
		}
		return set
	}

	// Control: Env nil keeps today's behaviour.
	out, err := RunGitWith(context.Background(), "/work", GitOptions{}, "status")
	if err != nil {
		t.Fatalf("RunGitWith with nil Env: %v", err)
	}
	got := lines(out)
	if !got["KIRSCH_PARENT_ONLY=1"] || !got["GIT_CONFIG_COUNT=7"] {
		t.Errorf("nil Env: gitEnv dropped KIRSCH_PARENT_ONLY or GIT_CONFIG_COUNT, which it keeps")
	}
	if got["GIT_DIR=/nonexistent/dir"] {
		t.Errorf("nil Env: GIT_DIR reached git")
	}

	// Env set: exactly that environment.
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_COUNT=1",
		"GIT_DIR=/caller/dir",
	}
	idx := filepath.Join(t.TempDir(), "index")
	out, err = RunGitWith(context.Background(), "/work", GitOptions{Env: env, IndexFile: idx}, "status")
	if err != nil {
		t.Fatalf("RunGitWith with Env: %v", err)
	}
	got = lines(out)
	for _, want := range []string{"GIT_CONFIG_COUNT=1", "GIT_DIR=/caller/dir", "GIT_INDEX_FILE=" + idx} {
		if !got[want] {
			t.Errorf("Env set: %q missing from the child's environment", want)
		}
	}
	if got["KIRSCH_PARENT_ONLY=1"] || got["GIT_CONFIG_COUNT=7"] {
		t.Errorf("Env set: KIRSCH_PARENT_ONLY or GIT_CONFIG_COUNT of the parent process leaked in")
	}
	if len(env) != 3 {
		t.Errorf("RunGitWith changed the caller's Env slice: it has %d entries, want 3", len(env))
	}

	// Env empty but non-nil: the child gets no variable of the parent, not the
	// parent's whole environment (an append-based copy turns this into nil).
	out, err = RunGitWith(context.Background(), "/work", GitOptions{Env: []string{}}, "status")
	if err != nil {
		t.Fatalf("RunGitWith with an empty Env: %v", err)
	}
	got = lines(out)
	if !got["STUB_RAN"] {
		t.Fatalf("empty Env: the stub did not run (no STUB_RAN marker), so the absence of leaked variables proves nothing")
	}
	for _, leaked := range []string{"KIRSCH_PARENT_ONLY=1", "GIT_CONFIG_COUNT=7", "GIT_DIR=/nonexistent/dir", "GIT_INDEX_FILE=/nonexistent/parent-index"} {
		if got[leaked] {
			t.Errorf("empty Env: %s of the parent process leaked in", strings.SplitN(leaked, "=", 2)[0])
		}
	}
}

// TestRunGitWithCancelsGracefully: entry point RunGitWith. When the context is
// done git gets SIGINT, not SIGKILL: a stub that traps SIGINT, records it and
// exits 0 is not killed. A stub that ignores SIGINT is killed, but only after
// WaitDelay.
func TestRunGitWithCancelsGracefully(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	ready := filepath.Join(dir, "ready")
	t.Setenv("STUB_MARKER", marker)
	t.Setenv("STUB_READY", ready)

	// cancelWhenReady cancels once the stub says it has set up its signal
	// handling, so the signal cannot arrive before the trap exists.
	cancelWhenReady := func(t *testing.T, cancel context.CancelFunc) {
		t.Helper()
		go func() {
			deadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(ready); err == nil {
					cancel()
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
		}()
	}

	t.Run("interrupt is honoured", func(t *testing.T) {
		// The loop of short sleeps lets the shell run its trap between them.
		stubGit(t, "trap 'echo interrupted >> \"$STUB_MARKER\"; exit 0' INT\n"+
			": > \"$STUB_READY\"\ni=0\nwhile [ $i -lt 300 ]; do sleep 0.1; i=$((i+1)); done\n")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cancelWhenReady(t, cancel)
		start := time.Now()
		_, err := RunGitWith(ctx, "/work", GitOptions{WaitDelay: 10 * time.Second}, "status")
		if err == nil {
			t.Error("a cancelled call returned no error")
		}
		if took := time.Since(start); took > 8*time.Second {
			t.Errorf("the call took %v: git was killed after WaitDelay, not interrupted", took)
		}
		b, _ := os.ReadFile(marker)
		if !strings.Contains(string(b), "interrupted") {
			t.Errorf("the stub never saw SIGINT (marker %q)", b)
		}
	})

	t.Run("a git that ignores the interrupt is killed after WaitDelay", func(t *testing.T) {
		_ = os.Remove(ready)
		stubGit(t, "trap '' INT\n: > \"$STUB_READY\"\nexec sleep 30\n")
		const waitDelay = 800 * time.Millisecond
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cancelledAt := make(chan time.Time, 1)
		go func() {
			deadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			cancelledAt <- time.Now()
			cancel()
		}()
		_, err := RunGitWith(ctx, "/work", GitOptions{WaitDelay: waitDelay}, "status")
		took := time.Since(<-cancelledAt)
		if err == nil {
			t.Error("a killed call returned no error")
		}
		if took < waitDelay-100*time.Millisecond {
			t.Errorf("killed %v after the cancel, before the %v WaitDelay was up", took, waitDelay)
		}
		if took > 10*time.Second {
			t.Errorf("took %v: git was never killed", took)
		}
	})
}
