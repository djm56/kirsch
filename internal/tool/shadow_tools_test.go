package tool

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/workspace"
)

// Tests of the refusing tools and of git_status's read-only form (m8-d4 step C,
// design note sections 4, 5 and 11.3).

// TestRefusingRunCommandNeverRuns: whatever run_command is asked, including input
// that does not decode, it returns the fixed refusal, starts nothing, creates no
// file and tells the approver. A tool built the other way, without an approver,
// still refuses.
func TestRefusingRunCommandNeverRuns(t *testing.T) {
	dir := t.TempDir()
	inputs := []string{
		`{"argv":["touch","canary"]}`,
		`{"argv":["sh","-c","touch canary"]}`,
		`{"argv":["git","config","core.fsmonitor","x"]}`,
		`{"argv":["git","diff","--output=canary"]}`,
		`{"argv":["find",".","-fprint","canary"]}`,
		`{"argv":["sed","-i","s/a/b/","canary"]}`,
		`{"argv":["go","generate"]}`,
		`{"argv":"not an array"}`,
		`not json at all`,
		``,
	}
	for _, in := range inputs {
		ap := newFakeApprover(policy.DecisionAllow)
		tl := NewRefusingTool("run_command", nil, ap)
		res := tl.Invoke(context.Background(), json.RawMessage(in))
		if res.OK || res.Error == nil || res.Error.Kind != KindPolicyDenied || res.Error.Message != ShadowRunCommandMessage {
			t.Errorf("input %q: result = %+v, want the fixed refusal", in, res)
		}
		if len(ap.refusals) != 1 || !strings.HasPrefix(ap.refusals[0], "command: shadow mode:") {
			t.Errorf("input %q: refusals = %v, want one command refusal", in, ap.refusals)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a refused command left files: %v", entries)
	}
	if res := NewRefusingTool("run_command", nil, nil).Invoke(context.Background(), nil); res.OK {
		t.Error("a refusing tool with no approver let a call through")
	}
}

// TestRefusingToolsCarryTheShadowPrefix: every refusal starts "shadow mode: ", the
// fixed prefix a program can match; git_diff and run_command have their own texts
// and any other name gets the generic one, which names it.
func TestRefusingToolsCarryTheShadowPrefix(t *testing.T) {
	for _, name := range []string{"git_diff", "run_command", "git_commit", "anything_else"} {
		ap := newFakeApprover(policy.DecisionAllow)
		tl := NewRefusingTool(name, json.RawMessage(`{"type":"object"}`), ap)
		if tl.Name() != name {
			t.Errorf("Name() = %q, want %q", tl.Name(), name)
		}
		res := tl.Invoke(context.Background(), json.RawMessage(`{}`))
		if res.OK || res.Error == nil || res.Error.Kind != KindPolicyDenied || !strings.HasPrefix(res.Error.Message, "shadow mode: ") {
			t.Errorf("%s: result = %+v", name, res)
		}
		if name == "git_commit" && !strings.Contains(res.Error.Message, "git_commit") {
			t.Errorf("generic refusal does not name the tool: %q", res.Error.Message)
		}
		if !strings.HasPrefix(tl.Description(), "Refused in this shadow run") {
			t.Errorf("%s: description = %q", name, tl.Description())
		}
		wantKind := "tool: "
		if name == "run_command" {
			wantKind = "command: "
		}
		if len(ap.refusals) != 1 || !strings.HasPrefix(ap.refusals[0], wantKind) {
			t.Errorf("%s: refusals = %v, want one starting %q", name, ap.refusals, wantKind)
		}
	}
	if ShadowRefusalMessage("git_diff") == ShadowRefusalMessage("other") {
		t.Error("git_diff has no text of its own")
	}
}

// TestRefusingToolKeepsSchema: the model sees the schema of the tool it replaces,
// and an open object when none was given.
func TestRefusingToolKeepsSchema(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"x":{"type":"string"}}}`)
	if got := NewRefusingTool("t", schema, nil).Schema(); string(got) != string(schema) {
		t.Errorf("Schema() = %s, want %s", got, schema)
	}
	if got := NewRefusingTool("t", nil, nil).Schema(); !json.Valid(got) {
		t.Errorf("default schema is not JSON: %s", got)
	}
}

// staleIndexRepo makes a repository with one tracked file whose stat data no longer
// matches the index (same bytes, new modification time), so a plain git status
// refreshes the index and rewrites it. It returns the workspace and the index
// file's path.
func staleIndexRepo(t *testing.T) (*workspace.Workspace, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "config", "user.email", "t@e.com")
	gitIn(t, dir, "config", "user.name", "T")
	file := filepath.Join(dir, "tracked.txt")
	if err := os.WriteFile(file, []byte("same bytes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "init")
	later := time.Now().Add(-time.Hour).Add(7 * time.Second)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	return ws, filepath.Join(dir, ".git", "index")
}

// indexHash returns the SHA-256 of the file at path.
func indexHash(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- a path under a test temp dir
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

// TestShadowGitStatusLeavesIndexBytes: with a tracked file whose stat data is stale,
// the read-only git_status returns its normal output and leaves the index file's
// bytes unchanged. The plain form is not asserted: whether it rewrites the index
// depends on the git version.
func TestShadowGitStatusLeavesIndexBytes(t *testing.T) {
	ws, index := staleIndexRepo(t)
	before := indexHash(t, index)
	tl := &GitStatus{WS: ws, ReadOnly: true}
	res := tl.Invoke(context.Background(), json.RawMessage(`{}`))
	if !res.OK || !strings.Contains(res.Content, "working tree clean") {
		t.Fatalf("read-only git_status result = %+v, want a clean tree", res)
	}
	if indexHash(t, index) != before {
		t.Error("the read-only git_status changed the index file")
	}
}

// TestShadowGitStatusStillReportsChanges: the read-only form is a status, not a
// no-op: a modified tracked file is listed.
func TestShadowGitStatusStillReportsChanges(t *testing.T) {
	ws, _ := staleIndexRepo(t)
	if err := os.WriteFile(filepath.Join(ws.Root, "tracked.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := (&GitStatus{WS: ws, ReadOnly: true}).Invoke(context.Background(), json.RawMessage(`{}`))
	if !res.OK || !strings.Contains(res.Content, "tracked.txt") {
		t.Errorf("result = %+v, want tracked.txt listed", res)
	}
}
