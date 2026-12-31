package session

// The texts below are the words of internal/tool that the session export reads a
// patch's or a command's fate from (design note m8-d10, sections 2.4 and 2.5). The
// export holds them here because internal/session may not import internal/tool
// (internal/arch/imports_test.go). TestExportToolTextsMatchTheTools in cmd/kirsch,
// the one package that sees both, runs the real tools and compares: a reword in the
// tool fails that test instead of making the export mislabel a patch or a command.
//
// The texts of results the agent makes itself (not run, cancelled, unknown tool)
// are not copied here: the export reads internal/agent's exported constants
// directly.

// TextPatchApplied is the start of the content of an apply_patch result that
// applied. Source: appliedMessage, internal/tool/apply_patch.go (the text is
// "patch applied", or "patch applied; " and the hunk moves).
const TextPatchApplied = "patch applied"

// TextPatchProposed is the start of the content of a shadow run's apply_patch
// result for a recorded proposal, up to the proposal number. Source:
// ShadowApplyPatch.Invoke, internal/tool/shadow_apply_patch.go ("patch proposed
// (#%d, not applied): ...").
const TextPatchProposed = "patch proposed (#"

// TextPatchRejected is the whole model-facing content of an apply_patch call the
// user (or the approval policy) rejected: the "kind: message" line of
// tool.Fail(tool.KindPolicyDenied, "patch rejected"). Source: ApplyPatch.Invoke,
// internal/tool/apply_patch.go; the line is Error.Error() of internal/tool/tool.go.
const TextPatchRejected = "policy_denied: patch rejected"

// TextPolicyDeniedPrefix begins every policy_denied result, whatever follows the
// colon. Source: Error.Error() of internal/tool/tool.go with KindPolicyDenied.
const TextPolicyDeniedPrefix = "policy_denied: "

// TextCommandExitPrefix begins the content of a run_command result for a process
// that exited with a non-zero status; the status follows. Source: RunCommand.Invoke,
// internal/tool/run_command.go (the Error message is os/exec's "exit status N").
const TextCommandExitPrefix = "command_failed: exit status "

// TextCommandSignalPrefix begins the content of a run_command result for a process
// ended by a signal; the signal's name follows. Source: RunCommand.Invoke,
// internal/tool/run_command.go (the Error message is os/exec's "signal: <name>").
const TextCommandSignalPrefix = "command_failed: signal: "

// TextCommandNotStartedPrefix begins the content of a run_command result for a
// process that could not be started. Source: RunCommand.Invoke,
// internal/tool/run_command.go ("failed to start command: %v").
const TextCommandNotStartedPrefix = "command_failed: failed to start command"

// TextCommandRunFailedPrefix begins the content of a run_command result for an
// execution error that was not a non-zero exit. Source: RunCommand.Invoke,
// internal/tool/run_command.go ("failed to run command: %v").
const TextCommandRunFailedPrefix = "command_failed: failed to run command"

// TextCommandTimeoutPrefix begins the content of a run_command result for a
// command that ran past its timeout. Source: RunCommand.Invoke,
// internal/tool/run_command.go (KindCommandTimeout, "command timeout after %d
// seconds"). Unlike the other prefixes it has no trailing space: a reader tests
// for exactly these characters and must not assume a space or any text follows
// the colon.
const TextCommandTimeoutPrefix = "command_timeout:"

// TextCommandRejected is the whole content of a run_command call the user (or the
// approval policy) rejected. Source: RunCommand.Invoke, internal/tool/run_command.go
// (tool.Fail(tool.KindPolicyDenied, "command rejected")).
const TextCommandRejected = "policy_denied: command rejected"

// TextCommandDeniedPrefix begins the content of a run_command call a deny entry
// refused; the reason follows. Source: RunCommand.Invoke,
// internal/tool/run_command.go ("command denied by policy: %s").
const TextCommandDeniedPrefix = "policy_denied: command denied by policy"

// TextCommandCancelled is the whole model-facing content of a run_command call
// that was cancelled while it ran (the turn was cancelled, or the command's own
// timeout context ended with the call's context). Source: RunCommand.Invoke,
// internal/tool/run_command.go (tool.Fail(tool.KindCancelled, "cancelled during
// command execution")). The export reads a command result that begins with it as
// cancelled; the agent's own result for a call it cancelled is the whole content
// agent.CancelledContent, read apart.
const TextCommandCancelled = "cancelled: cancelled during command execution"

// ToolErrorKinds returns the error kinds of internal/tool/tool.go (the Kind
// constants, plan section 3.3), in the order the file declares them. It returns a
// new slice on every call, so a caller cannot change the list for the next one.
// TestExportToolTextsMatchTheTools compares it with the source, so the list and
// the constants cannot differ unseen.
func ToolErrorKinds() []string {
	return []string{
		"workspace_violation",
		"policy_denied",
		"tool_input_invalid",
		"file_not_found",
		"file_too_large",
		"binary_file",
		"patch_conflict",
		"command_timeout",
		"command_failed",
		"cancelled",
		"provider_error",
		"context_overflow",
		"max_turns_exceeded",
		"internal_error",
	}
}
