package main

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/workspace"
)

// This file is test 37 (a) of the session export design (m8-d10, sections 2.4 and
// 8, step 5c). internal/session may not import internal/tool, so it holds the
// tool's result texts as constants (internal/session/export_texts.go). This
// package is the one that sees both, so here the real tools run and their real
// results are compared with those constants. The agent's own texts are pinned in
// internal/agent (TestAgentResultTextsUseTheExportedConstants).

// exportTextsApprover is a tool.Approver that answers every request with one
// decision, so a test chooses between "approved" and "rejected".
type exportTextsApprover struct{ decision policy.Decision }

// Request returns the fixed decision at once.
func (a exportTextsApprover) Request(context.Context, tool.ApprovalRequest) policy.Decision {
	return a.decision
}

// Resolve does nothing: Request never waits.
func (exportTextsApprover) Resolve(int64, policy.Decision) {}

// Refused does nothing: the test reads the tool's result, not the refusal log.
func (exportTextsApprover) Refused(string, string) {}

// exportTextsProposer is a tool.Proposer that records nothing and numbers every
// proposal 7.
type exportTextsProposer struct{}

// CheckProposal accepts every proposal.
func (exportTextsProposer) CheckProposal(context.Context, tool.Proposal) error { return nil }

// Propose answers with proposal number 7.
func (exportTextsProposer) Propose(context.Context, tool.Proposal) (tool.Receipt, error) {
	return tool.Receipt{N: 7}, nil
}

// exportTextsCommandPolicy is a tool.CommandPolicy with one fixed answer for every
// command.
type exportTextsCommandPolicy struct{ decision policy.Decision }

// ForCommand returns the fixed decision with a reason for a deny.
func (p exportTextsCommandPolicy) ForCommand([]string) (policy.Decision, string) {
	return p.decision, "matches deny entry \"x\""
}

// ForCommandIn returns the fixed decision, whatever the folder.
func (p exportTextsCommandPolicy) ForCommandIn(string, []string) (policy.Decision, string) {
	return p.decision, "matches deny entry \"x\""
}

// exportTextsModelContent is what the model reads for res: the content of a
// success, else the "kind: message" line, then any content. It calls the real
// function of internal/app (through its seam, app.ModelToolContent), not a copy,
// so a change to that shape reaches this test.
func exportTextsModelContent(res tool.Result) string {
	return app.ModelToolContent(res)
}

// exportTextsWorkspace returns a workspace in a new temporary folder holding
// a.go.
func exportTextsWorkspace(t *testing.T) *workspace.Workspace {
	t.Helper()
	ws, err := workspace.Detect(t.TempDir())
	if err != nil {
		t.Fatalf("workspace: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws.Root, "a.go"), []byte("one\ntwo\nthree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return ws
}

// exportTextsToolKinds returns the values of the Kind constants declared in
// internal/tool/tool.go, in declaration order, read from the source with go/parser.
// Go runs a test with the package folder (cmd/kirsch) as its working directory, so
// the file is two folders up. Reading the source is what lets a kind added to
// tool.go reach this test: a hand-written list would only check itself.
func exportTextsToolKinds(t *testing.T) []string {
	t.Helper()
	path := filepath.Join("..", "..", "internal", "tool", "tool.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var kinds []string
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			// Only constants declared with the type Kind: "KindX Kind = "...".
			if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "Kind" {
				continue
			}
			for _, v := range vs.Values {
				lit, ok := v.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("a Kind constant in %s is not a string literal", path)
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("Kind constant %s: %v", lit.Value, err)
				}
				kinds = append(kinds, s)
			}
		}
	}
	return kinds
}

// exportTextsKillBackground ends the background child of the "failed to run"
// subtest. It reads the pid the test's own shell wrote to pidFile and SIGKILLs
// that pid if it is still alive (the pattern of startGroupProbe in internal/tool).
// It does not check afterwards that the process is gone: the child is orphaned
// when its shell exits, and where no process reaps orphans (a container whose
// PID 1 does not) a killed child stays a zombie that kill(pid, 0) still finds, so
// such a check would fail with no leak behind it (review 4c-1p W-B). SIGKILL
// cannot be ignored, and the child is a plain sleep. It signals only that
// recorded pid, never a process found by name. The child sleeps 60 seconds and the
// kill runs as the test ends, so the pid cannot have been reused in between in
// practice.
func exportTextsKillBackground(t *testing.T, pidFile string) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return // the shell never recorded a pid, so there is nothing to kill
	}
	var pid int
	if _, err := fmt.Sscanf(string(data), "%d", &pid); err != nil || pid <= 1 {
		return
	}
	if syscall.Kill(pid, 0) != nil {
		return // already gone
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// exportTextsPatchInput is the input of an apply_patch call that changes a.go.
func exportTextsPatchInput(t *testing.T) json.RawMessage {
	t.Helper()
	diff := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,3 @@\n one\n-two\n+TWO\n three\n"
	raw, err := json.Marshal(map[string]string{"diff": diff, "description": "uppercase two"})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// exportTextsRunCommand invokes a run_command with the given policy decision for
// the command policy, the approver's decision, the argv and a timeout (0 for the
// default), in a fresh workspace, and returns the model-facing content and the
// result.
func exportTextsRunCommand(t *testing.T, cmdPolicy, approval policy.Decision, argv []string, timeout int) (string, tool.Result) {
	t.Helper()
	return exportTextsRunCommandIn(t, exportTextsWorkspace(t), cmdPolicy, approval, argv, timeout)
}

// exportTextsRunCommandIn is exportTextsRunCommand in a workspace the caller
// made, so a test can read or write files in the folder the command runs in.
func exportTextsRunCommandIn(t *testing.T, ws *workspace.Workspace, cmdPolicy, approval policy.Decision, argv []string, timeout int) (string, tool.Result) {
	t.Helper()
	conf := config.Defaults()
	rc := &tool.RunCommand{
		WS:       ws,
		Config:   &conf,
		Policy:   exportTextsCommandPolicy{decision: cmdPolicy},
		Approver: exportTextsApprover{decision: approval},
	}
	input := map[string]any{"argv": argv, "cwd": "."}
	if timeout > 0 {
		input["timeout_seconds"] = timeout
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	res := rc.Invoke(context.Background(), raw)
	return exportTextsModelContent(res), res
}

// TestExportToolTextsMatchTheTools runs the real tools and requires their results
// to match the texts the session export reads (design note m8-d10, test 37 (a)).
// A reword in internal/tool, or in the export's constants, fails here instead of
// making the export mislabel a patch or a command.
func TestExportToolTextsMatchTheTools(t *testing.T) {
	t.Run("apply_patch applied", func(t *testing.T) {
		ws := exportTextsWorkspace(t)
		ap := &tool.ApplyPatch{WS: ws, Approver: exportTextsApprover{decision: policy.DecisionAllow}}
		res := ap.Invoke(context.Background(), exportTextsPatchInput(t))
		if !res.OK {
			t.Fatalf("apply_patch result = %+v, want a success", res)
		}
		if got := exportTextsModelContent(res); !strings.HasPrefix(got, session.TextPatchApplied) {
			t.Errorf("applied content = %q, want it to begin %q", got, session.TextPatchApplied)
		}
	})

	t.Run("shadow apply_patch proposed", func(t *testing.T) {
		ws := exportTextsWorkspace(t)
		sp := &tool.ShadowApplyPatch{WS: ws, Approver: exportTextsApprover{decision: policy.DecisionAllow}, Proposer: exportTextsProposer{}}
		res := sp.Invoke(context.Background(), exportTextsPatchInput(t))
		if !res.OK {
			t.Fatalf("shadow apply_patch result = %+v, want a success", res)
		}
		if got := exportTextsModelContent(res); !strings.HasPrefix(got, session.TextPatchProposed+"7,") {
			t.Errorf("proposed content = %q, want it to begin %q", got, session.TextPatchProposed+"7,")
		}
	})

	t.Run("apply_patch rejected", func(t *testing.T) {
		// The real tool, with the approver saying no, fails with this text.
		ws := exportTextsWorkspace(t)
		ap := &tool.ApplyPatch{WS: ws, Approver: exportTextsApprover{decision: policy.DecisionDeny}}
		res := ap.Invoke(context.Background(), exportTextsPatchInput(t))
		if got := exportTextsModelContent(res); got != session.TextPatchRejected {
			t.Errorf("rejected content = %q, want exactly %q", got, session.TextPatchRejected)
		}
		// And the call the design names: the model-facing text of the failure.
		fail := tool.Fail(tool.KindPolicyDenied, "patch rejected")
		if got := exportTextsModelContent(fail); got != session.TextPatchRejected {
			t.Errorf("tool.Fail content = %q, want exactly %q", got, session.TextPatchRejected)
		}
	})

	t.Run("shadow apply_patch rejected", func(t *testing.T) {
		// The shadow tool's denial is its own call (shadow_apply_patch.go), so it is
		// pinned apart from the real tool's.
		ws := exportTextsWorkspace(t)
		sp := &tool.ShadowApplyPatch{WS: ws, Approver: exportTextsApprover{decision: policy.DecisionDeny}, Proposer: exportTextsProposer{}}
		res := sp.Invoke(context.Background(), exportTextsPatchInput(t))
		if res.OK {
			t.Fatalf("shadow apply_patch result = %+v, want a failure", res)
		}
		if got := exportTextsModelContent(res); got != session.TextPatchRejected {
			t.Errorf("shadow rejected content = %q, want exactly %q", got, session.TextPatchRejected)
		}
	})

	t.Run("error kinds", func(t *testing.T) {
		// The kinds come from tool.go's own source, so a new, renamed or removed
		// Kind constant there makes the export's list differ and fails here.
		want := exportTextsToolKinds(t)
		if len(want) == 0 {
			t.Fatal("no Kind constants found in internal/tool/tool.go, so the comparison would prove nothing")
		}
		if got := session.ToolErrorKinds(); !reflect.DeepEqual(got, want) {
			t.Errorf("session.ToolErrorKinds() = %q, want %q", got, want)
		}
		// Each kind leads its "kind: message" line, which is what the export reads.
		for _, k := range want {
			if got := tool.Fail(tool.Kind(k), "x").Error.Error(); got != k+": x" {
				t.Errorf("tool.Fail(%q) reads %q, want %q", k, got, k+": x")
			}
		}
	})

	t.Run("policy_denied prefix", func(t *testing.T) {
		for _, text := range []string{session.TextPatchRejected, session.TextCommandRejected, session.TextCommandDeniedPrefix} {
			if !strings.HasPrefix(text, session.TextPolicyDeniedPrefix) {
				t.Errorf("%q does not begin %q", text, session.TextPolicyDeniedPrefix)
			}
		}
		if got := tool.Fail(tool.KindPolicyDenied, "x").Error.Error(); !strings.HasPrefix(got, session.TextPolicyDeniedPrefix) {
			t.Errorf("a policy_denied failure reads %q, want it to begin %q", got, session.TextPolicyDeniedPrefix)
		}
	})

	t.Run("run_command exit 0", func(t *testing.T) {
		// A success has no prefix: the export reads ok:true as exit 0.
		got, res := exportTextsRunCommand(t, policy.DecisionAllow, policy.DecisionAllow, []string{"true"}, 0)
		if !res.OK {
			t.Errorf("exit 0 result = %q (%+v), want ok", got, res)
		}
	})

	t.Run("run_command exit 1", func(t *testing.T) {
		got, res := exportTextsRunCommand(t, policy.DecisionAllow, policy.DecisionAllow, []string{"false"}, 0)
		if res.OK || !strings.HasPrefix(got, session.TextCommandExitPrefix+"1") {
			t.Errorf("exit 1 content = %q, want it to begin %q", got, session.TextCommandExitPrefix+"1")
		}
	})

	t.Run("run_command signal", func(t *testing.T) {
		got, res := exportTextsRunCommand(t, policy.DecisionAllow, policy.DecisionAllow, []string{"sh", "-c", "kill -KILL $$"}, 0)
		if res.OK || !strings.HasPrefix(got, session.TextCommandSignalPrefix) {
			t.Errorf("signal content = %q, want it to begin %q", got, session.TextCommandSignalPrefix)
		}
	})

	t.Run("run_command did not start", func(t *testing.T) {
		got, res := exportTextsRunCommand(t, policy.DecisionAllow, policy.DecisionAllow, []string{"kirsch-no-such-program-37"}, 0)
		if res.OK || !strings.HasPrefix(got, session.TextCommandNotStartedPrefix) {
			t.Errorf("not-started content = %q, want it to begin %q", got, session.TextCommandNotStartedPrefix)
		}
	})

	t.Run("run_command failed to run", func(t *testing.T) {
		// The shell exits 0 at once but leaves a child holding the output pipe, so
		// the tool's WaitDelay (500 ms) expires and Wait returns an error that is
		// not an exit status: the "failed to run command" path. The child sleeps
		// far longer than WaitDelay, so the result does not depend on timing. The
		// shell records the child's pid in the workspace (by rename, so a reader
		// never sees a partial line), and the cleanup kills that one pid.
		ws := exportTextsWorkspace(t)
		pidFile := filepath.Join(ws.Root, "bgpid")
		t.Cleanup(func() { exportTextsKillBackground(t, pidFile) })
		script := `sleep 60 & echo $! > bgpid.tmp; mv bgpid.tmp bgpid; exit 0`
		got, res := exportTextsRunCommandIn(t, ws, policy.DecisionAllow, policy.DecisionAllow, []string{"sh", "-c", script}, 0)
		if res.OK || !strings.HasPrefix(got, session.TextCommandRunFailedPrefix) {
			t.Errorf("failed-to-run content = %q, want it to begin %q", got, session.TextCommandRunFailedPrefix)
		}
	})

	t.Run("run_command cancelled", func(t *testing.T) {
		// The call's context is cancelled once the command has produced output, so
		// the process is certainly running and the tool answers with its own cancel
		// text (run_command.go, "cancelled during command execution"). The sink
		// runs on the tool's output writer, so no timer is involved.
		ws := exportTextsWorkspace(t)
		conf := config.Defaults()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		rc := &tool.RunCommand{
			WS:           ws,
			Config:       &conf,
			Policy:       exportTextsCommandPolicy{decision: policy.DecisionAllow},
			Approver:     exportTextsApprover{decision: policy.DecisionAllow},
			ProgressSink: func(string) { cancel() },
		}
		raw, err := json.Marshal(map[string]any{"argv": []string{"sh", "-c", "echo ready; sleep 30"}, "cwd": "."})
		if err != nil {
			t.Fatal(err)
		}
		res := rc.Invoke(ctx, raw)
		got := exportTextsModelContent(res)
		if res.OK || got != session.TextCommandCancelled {
			t.Errorf("cancelled content = %q, want exactly %q", got, session.TextCommandCancelled)
		}
		if got := tool.Fail(tool.KindCancelled, "cancelled during command execution"); exportTextsModelContent(got) != session.TextCommandCancelled {
			t.Errorf("tool.Fail content = %q, want %q", exportTextsModelContent(got), session.TextCommandCancelled)
		}
	})

	t.Run("run_command timeout", func(t *testing.T) {
		got, res := exportTextsRunCommand(t, policy.DecisionAllow, policy.DecisionAllow, []string{"sleep", "30"}, 1)
		if res.OK || !strings.HasPrefix(got, session.TextCommandTimeoutPrefix) {
			t.Errorf("timeout content = %q, want it to begin %q", got, session.TextCommandTimeoutPrefix)
		}
	})

	t.Run("run_command rejected by the user", func(t *testing.T) {
		got, res := exportTextsRunCommand(t, policy.DecisionAskUser, policy.DecisionDeny, []string{"true"}, 0)
		if res.OK || got != session.TextCommandRejected {
			t.Errorf("rejected content = %q, want exactly %q", got, session.TextCommandRejected)
		}
	})

	t.Run("run_command denied by policy", func(t *testing.T) {
		got, res := exportTextsRunCommand(t, policy.DecisionDeny, policy.DecisionAllow, []string{"true"}, 0)
		if res.OK || !strings.HasPrefix(got, session.TextCommandDeniedPrefix) {
			t.Errorf("denied content = %q, want it to begin %q", got, session.TextCommandDeniedPrefix)
		}
	})
}
