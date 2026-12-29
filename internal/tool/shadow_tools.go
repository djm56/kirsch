package tool

import (
	"context"
	"encoding/json"

	"github.com/djm56/kirsch/internal/workspace"
)

// The refusing tools of a shadow run (m8-d4, design note sections 4 and 5). A
// shadow run offers a closed set of tools; the name of every other tool the App
// had registered when SetShadow ran is answered by a RefusingTool. A tool
// registered after SetShadow is caught at call time instead: the App's tool
// executor runs only a tool whose type IsShadowForm accepts, so the closed set
// does not depend on when a tool is registered. Nothing here starts a process or
// touches a file. TestShadowApplyPatchSourceWritesNothing reads this source and
// fails on any call that could.
//
// What this closed set does not cover (review 5c-p, S-3): the executor's check
// guards the calls the model makes, through toolExecutor.Invoke. App.Registry()
// hands out the registry itself, and a caller that invokes a tool through it
// skips that check. Within this process only the App's own wiring and tests do;
// the model never does. Code added later that calls through Registry() in a
// shadow run must not run a tool the executor would refuse.

// IsShadowForm reports whether t is one of the six forms a shadow run may run:
// ReadFile, ListFiles, SearchCode, a read-only GitStatus, ShadowApplyPatch and
// RefusingTool. It decides on the type, never the name, so a tool registered
// under a shadow-list name is not let through by its name. The App's tool
// executor asks it before every call of a shadow run. It looks at the type and,
// for GitStatus, the ReadOnly flag, and not at the workspace a tool holds: the
// executor adds that check with ShadowWorkspace.
func IsShadowForm(t Tool) bool {
	switch v := t.(type) {
	case *ReadFile, *ListFiles, *SearchCode, *ShadowApplyPatch, *RefusingTool:
		return true
	case *GitStatus:
		return v.ReadOnly
	}
	return false
}

// ShadowWorkspace returns the workspace a shadow-form tool holds, and carries is
// true when the type holds one at all (RefusingTool holds none, and any other type
// is not a shadow form). The App's executor requires a tool that carries a
// workspace to carry its own, so a read tool registered late over another
// repository is refused (m8-d4, review 5c-p S-2). A nil workspace in a tool that
// carries one is returned as nil, so it differs from an App's real workspace.
func ShadowWorkspace(t Tool) (ws *workspace.Workspace, carries bool) {
	switch v := t.(type) {
	case *ReadFile:
		return v.WS, true
	case *ListFiles:
		return v.WS, true
	case *SearchCode:
		return v.WS, true
	case *GitStatus:
		return v.WS, true
	case *ShadowApplyPatch:
		return v.WS, true
	}
	return nil, false
}

// RefuseShadow reports the refusal of a call of name to a, as RefusingTool does,
// and returns the failure the model is told. It is the refusal for a tool that
// failed IsShadowForm at call time. It runs nothing of the tool.
func RefuseShadow(a Approver, name string) Result {
	msg := ShadowRefusalMessage(name)
	kind := "tool"
	if name == "run_command" {
		kind = "command"
	}
	refused(a, kind, msg)
	return Fail(KindPolicyDenied, "%s", msg)
}

// shadowPrefix starts every refusal a shadow run gives, so a program that reads
// the stream can tell it from any other policy denial. A test pins it.
const shadowPrefix = "shadow mode: "

// ShadowRunCommandMessage is what the refusing run_command answers, whatever it
// is asked. No command can be proved read-only (design note section 4), so none
// runs.
const ShadowRunCommandMessage = shadowPrefix + "run_command is refused in a shadow run, because no command can be proved read-only. " +
	"Use read_file, list_files, search_code and git_status to look, and apply_patch to propose a change."

// ShadowGitDiffMessage is what the refusing git_diff answers: git diff rewrites
// the index even when told not to (design note section 0, observed).
const ShadowGitDiffMessage = shadowPrefix + "git_diff is refused in a shadow run, because git diff can rewrite the repository's index. " +
	"Use read_file, list_files and search_code to look at files."

// ShadowRefusalMessage is the text the refusing stub of the tool called name
// answers. git_diff and run_command have their own fixed texts; every other
// name gets the generic one.
func ShadowRefusalMessage(name string) string {
	switch name {
	case "run_command":
		return ShadowRunCommandMessage
	case "git_diff":
		return ShadowGitDiffMessage
	}
	return shadowPrefix + name + " is refused in a shadow run: only read_file, list_files, search_code, git_status and apply_patch " +
		"(which records a proposal) are available."
}

// RefusingTool is a tool that refuses every call. It holds only the name,
// description and schema it shows the model and the approver it reports to, never
// the tool it replaces, so no tool that could write is reachable through it. Its
// Invoke reads no input, so a malformed call is refused like any other.
//
// Each refusal is told to Approver.Refused with kind "tool", or "command" for
// run_command, so a headless App counts it toward exit 4 (m8-d4, U2). A nil
// Approver is allowed: the refusal is still returned.
type RefusingTool struct {
	name        string
	description string
	schema      json.RawMessage
	approver    Approver
}

// NewRefusingTool returns the refusing stand-in for the tool called name. schema
// is the replaced tool's schema, so the model sees the same shape; an empty one
// becomes an open object. approver may be nil.
func NewRefusingTool(name string, schema json.RawMessage, approver Approver) *RefusingTool {
	if len(schema) == 0 {
		schema = json.RawMessage(`{"type":"object"}`)
	}
	return &RefusingTool{
		name:        name,
		description: "Refused in this shadow run: calling it does nothing and counts as a refusal. " + ShadowRefusalMessage(name),
		schema:      schema,
		approver:    approver,
	}
}

// Name implements Tool.
func (t *RefusingTool) Name() string { return t.name }

// Description implements Tool.
func (t *RefusingTool) Description() string { return t.description }

// Schema implements Tool.
func (t *RefusingTool) Schema() json.RawMessage { return t.schema }

// Invoke implements Tool. It reports the refusal to the approver and returns a
// policy_denied failure with the fixed message. It never reads raw.
func (t *RefusingTool) Invoke(_ context.Context, _ json.RawMessage) Result {
	return RefuseShadow(t.approver, t.name)
}
