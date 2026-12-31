package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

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
// success, else the "kind: message" line, then any content. It repeats
// modelToolContent of internal/app, which this package cannot call.
func exportTextsModelContent(res tool.Result) string {
	if res.OK || res.Error == nil {
		return res.Content
	}
	if res.Content == "" {
		return res.Error.Error()
	}
	return res.Error.Error() + "\n\n" + res.Content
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
	conf := config.Defaults()
	rc := &tool.RunCommand{
		WS:       exportTextsWorkspace(t),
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

	t.Run("error kinds", func(t *testing.T) {
		want := []string{
			string(tool.KindWorkspaceViolation), string(tool.KindPolicyDenied), string(tool.KindToolInputInvalid),
			string(tool.KindFileNotFound), string(tool.KindFileTooLarge), string(tool.KindBinaryFile),
			string(tool.KindPatchConflict), string(tool.KindCommandTimeout), string(tool.KindCommandFailed),
			string(tool.KindCancelled), string(tool.KindProviderError), string(tool.KindContextOverflow),
			string(tool.KindMaxTurnsExceeded), string(tool.KindInternal),
		}
		if len(want) != 14 {
			t.Fatalf("the test lists %d kinds, want the fourteen of tool.go", len(want))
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
		// the tool's WaitDelay expires and Wait returns an error that is not an
		// exit status: the "failed to run command" path. The child ends by itself
		// after two seconds.
		got, res := exportTextsRunCommand(t, policy.DecisionAllow, policy.DecisionAllow, []string{"sh", "-c", "sleep 2 & exit 0"}, 0)
		if res.OK || !strings.HasPrefix(got, session.TextCommandRunFailedPrefix) {
			t.Errorf("failed-to-run content = %q, want it to begin %q", got, session.TextCommandRunFailedPrefix)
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
