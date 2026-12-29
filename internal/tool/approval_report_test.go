package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
)

// This file tests what the two approving tools tell their Approver besides the
// request itself (m8-d3 step B): the working folder of a command, and every
// refusal made by policy before an approval was asked.

// TestRunCommandApprovalCarriesCleanCwd: the Cwd of the request is the cleaned,
// workspace-relative folder run_command passes to the policy: "." for none, and
// "sub/deeper" for "./sub//deeper/".
func TestRunCommandApprovalCarriesCleanCwd(t *testing.T) {
	ws := newTestWorkspace(t)
	if err := os.MkdirAll(filepath.Join(ws.Root, "sub", "deeper"), 0o755); err != nil {
		t.Fatal(err)
	}
	conf := config.Defaults()
	for _, tc := range []struct{ cwd, want string }{
		{"", "."},
		{".", "."},
		{"sub", "sub"},
		{"./sub//deeper/", "sub/deeper"},
	} {
		approver := newFakeApprover(policy.DecisionDeny)
		// "true" is in no allowlist, so the policy asks and the approver is called.
		rc := &RunCommand{WS: ws, Config: &conf, Policy: policy.New(false, true, true), Approver: approver}
		raw, _ := json.Marshal(runCommandInput{Argv: []string{"true"}, Cwd: tc.cwd})
		rc.Invoke(context.Background(), raw)
		if !approver.called {
			t.Fatalf("cwd %q: the approver was not asked", tc.cwd)
		}
		if approver.lastReq.Cwd != tc.want {
			t.Errorf("cwd %q: ApprovalRequest.Cwd = %q, want %q", tc.cwd, approver.lastReq.Cwd, tc.want)
		}
	}
}

// TestPatchApprovalHasNoCwd: a patch request carries no working folder.
func TestPatchApprovalHasNoCwd(t *testing.T) {
	ws := newTestWorkspace(t)
	if err := os.WriteFile(filepath.Join(ws.Root, "f.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	approver := newFakeApprover(policy.DecisionDeny)
	raw, _ := json.Marshal(applyPatchInput{Diff: "--- a/f.txt\n+++ b/f.txt\n@@ -1 +1 @@\n-a\n+b\n", Description: "t"})
	(&ApplyPatch{WS: ws, Approver: approver}).Invoke(context.Background(), raw)
	if !approver.called || approver.lastReq.Cwd != "" {
		t.Errorf("called %v, Cwd %q; want the approver asked, with no Cwd", approver.called, approver.lastReq.Cwd)
	}
}

// denyingCommandPolicy refuses every command, as a deny entry does.
type denyingCommandPolicy struct{}

func (denyingCommandPolicy) ForCommand([]string) (policy.Decision, string) {
	return policy.DecisionDeny, `matches deny entry "x"`
}

func (denyingCommandPolicy) ForCommandIn(string, []string) (policy.Decision, string) {
	return policy.DecisionDeny, `matches deny entry "x"`
}

// TestRefusedBeforeApprovalIsReported: a refusal made by policy before an
// approval was asked reaches Approver.Refused, once, with the kind: a command a
// deny entry matches, a working folder the workspace refuses (escape, denylist
// and an absolute path), and a patch path the workspace refuses (target, and a
// rename's source, absolute paths included). The tool's own result is unchanged.
func TestRefusedBeforeApprovalIsReported(t *testing.T) {
	ctx := context.Background()
	conf := config.Defaults()

	command := func(t *testing.T, pol CommandPolicy, cwd string) (*fakeApprover, Result) {
		t.Helper()
		approver := newFakeApprover(policy.DecisionAllow)
		rc := &RunCommand{WS: newTestWorkspace(t), Config: &conf, Policy: pol, Approver: approver}
		raw, _ := json.Marshal(runCommandInput{Argv: []string{"git", "push"}, Cwd: cwd})
		return approver, rc.Invoke(ctx, raw)
	}
	t.Run("deny entry", func(t *testing.T) {
		approver, res := command(t, denyingCommandPolicy{}, ".")
		if res.OK || res.Error.Kind != KindPolicyDenied || !strings.Contains(res.Error.Message, "command denied by policy") {
			t.Fatalf("result = %+v", res)
		}
		if len(approver.refusals) != 1 || !strings.HasPrefix(approver.refusals[0], "command: command denied by policy") {
			t.Errorf("refusals = %q, want one command refusal", approver.refusals)
		}
		if approver.called {
			t.Error("the approver was asked for a refused command")
		}
	})
	for _, cwd := range []string{"../../../etc", ".git", ".kirsch", "a/../../b"} {
		t.Run("workspace refuses cwd "+cwd, func(t *testing.T) {
			approver, res := command(t, policy.New(false, true, true), cwd)
			if res.OK || res.Error.Kind != KindWorkspaceViolation {
				t.Fatalf("result = %+v", res)
			}
			if len(approver.refusals) != 1 || !strings.HasPrefix(approver.refusals[0], "command: ") {
				t.Errorf("refusals = %q, want one command refusal", approver.refusals)
			}
		})
	}

	// An absolute working folder is refused as malformed input by the workspace
	// (KindToolInputInvalid), but it names a folder outside the workspace and is
	// reported like one that climbs out (m8-d3 review 7b, W2).
	for _, cwd := range []string{"/etc", "/"} {
		t.Run("workspace refuses absolute cwd "+cwd, func(t *testing.T) {
			approver, res := command(t, policy.New(false, true, true), cwd)
			if res.OK || res.Error.Kind != KindToolInputInvalid {
				t.Fatalf("result = %+v", res)
			}
			if len(approver.refusals) != 1 || !strings.HasPrefix(approver.refusals[0], "command: ") {
				t.Errorf("refusals = %q, want one command refusal", approver.refusals)
			}
		})
	}

	patchOf := func(path, oldPath string) string {
		if oldPath == "" {
			oldPath = path
		}
		return "--- a/" + oldPath + "\n+++ b/" + path + "\n@@ -1 +1 @@\n-a\n+b\n"
	}
	for name, diff := range map[string]string{
		"outside the root":         patchOf("../../x", ""),
		"denylisted file":          patchOf(".env", ""),
		"denylisted folder":        patchOf(".git/config", ""),
		"denylisted rename source": "diff --git a/.env b/ok.txt\nsimilarity index 100%\nrename from .env\nrename to ok.txt\n",
		"absolute path":            "--- /etc/hosts\n+++ /etc/hosts\n@@ -1 +1 @@\n-a\n+b\n",
		"absolute rename source":   "diff --git a/x b/y\nrename from /etc/hosts\nrename to y\n",
	} {
		t.Run("workspace refuses patch "+name, func(t *testing.T) {
			approver := newFakeApprover(policy.DecisionAllow)
			raw, _ := json.Marshal(applyPatchInput{Diff: diff, Description: "t"})
			res := (&ApplyPatch{WS: newTestWorkspace(t), Approver: approver}).Invoke(ctx, raw)
			if res.OK || (res.Error.Kind != KindWorkspaceViolation && res.Error.Kind != KindToolInputInvalid) {
				t.Fatalf("result = %+v", res)
			}
			if len(approver.refusals) != 1 || !strings.HasPrefix(approver.refusals[0], "patch: ") {
				t.Errorf("refusals = %q, want one patch refusal", approver.refusals)
			}
			if approver.called {
				t.Error("the approver was asked for a refused patch")
			}
		})
	}
}

// TestMalformedAndMissingAreNotRefusals: a malformed input and a path that merely
// does not exist are not policy refusals and report nothing: a working folder
// holding a NUL byte, a missing working folder, a patch that does not parse, and
// a patch to a file that is not there. An absolute path is not in this list: it
// names a place outside the workspace and is reported (m8-d3 review 7b, W2;
// TestRefusedBeforeApprovalIsReported). An empty path cannot be built here: an
// empty cwd becomes ".", and the patch parser rejects an empty path.
func TestMalformedAndMissingAreNotRefusals(t *testing.T) {
	ctx := context.Background()
	conf := config.Defaults()
	ws := newTestWorkspace(t)

	for _, cwd := range []string{"a\x00b", "no/such/folder"} {
		approver := newFakeApprover(policy.DecisionDeny)
		rc := &RunCommand{WS: ws, Config: &conf, Policy: policy.New(false, true, true), Approver: approver}
		raw, _ := json.Marshal(runCommandInput{Argv: []string{"true"}, Cwd: cwd})
		rc.Invoke(ctx, raw)
		if len(approver.refusals) != 0 {
			t.Errorf("cwd %q reported %q", cwd, approver.refusals)
		}
	}
	// An empty argv and a single-string argv fail before any policy question.
	approver := newFakeApprover(policy.DecisionDeny)
	rc := &RunCommand{WS: ws, Config: &conf, Policy: policy.New(false, true, true), Approver: approver}
	for _, argv := range [][]string{nil, {"go test ./..."}} {
		raw, _ := json.Marshal(runCommandInput{Argv: argv})
		rc.Invoke(ctx, raw)
	}
	for name, diff := range map[string]string{
		"does not parse":    "diff --git a/file.txt b/file.txt\n--- a/file.txt\n+++ b/file.txt\n@@ -1,3 +1,3 @@\n",
		"file is not there": "--- a/missing.txt\n+++ b/missing.txt\n@@ -1 +1 @@\n-a\n+b\n",
	} {
		raw, _ := json.Marshal(applyPatchInput{Diff: diff, Description: "t"})
		(&ApplyPatch{WS: ws, Approver: approver}).Invoke(ctx, raw)
		if len(approver.refusals) != 0 {
			t.Errorf("patch %s reported %q", name, approver.refusals)
		}
	}
}

// TestRefusedWithNoApproverDoesNotPanic: a tool built with no approver still
// refuses, and reports to nobody.
func TestRefusedWithNoApproverDoesNotPanic(t *testing.T) {
	conf := config.Defaults()
	rc := &RunCommand{WS: newTestWorkspace(t), Config: &conf, Policy: denyingCommandPolicy{}}
	raw, _ := json.Marshal(runCommandInput{Argv: []string{"git", "push"}})
	if res := rc.Invoke(context.Background(), raw); res.OK || res.Error.Kind != KindPolicyDenied {
		t.Errorf("result = %+v", res)
	}
	raw, _ = json.Marshal(runCommandInput{Argv: []string{"ls"}, Cwd: "../x"})
	if res := rc.Invoke(context.Background(), raw); res.OK || res.Error.Kind != KindWorkspaceViolation {
		t.Errorf("result = %+v", res)
	}
}
