package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/workspace"
)

const (
	// writerSafetyMultiple sets capWriter's own buffering bound, in multiples of
	// the output cap, so a pathological command (e.g. `yes`) can't make Invoke
	// hold unbounded memory. The bound (writerSafetyCap) is deliberately larger
	// than the cap: whenever real output exceeds the cap, it still exceeds it
	// after passing through capWriter, so Truncate always sees over-cap input
	// and always sets the marker and Truncated correctly. capWriter's own
	// head/tail cut in Write is therefore a last-resort memory bound, not a
	// second truncation decision — collapsing what used to be two competing cap
	// points (capWriter's exact cut with no marker, and Truncate's cut with
	// one) into a single reporting authority.
	writerSafetyMultiple = 4
)

// commandLimits are the two run_command limits taken from the config for one
// call. Their defaults, 200 KiB and 300 s, are those of config.Defaults.
type commandLimits struct {
	// outputBytes is the reported output cap in bytes (tools.command_output_kib):
	// the size Content is cut to, and the threshold against which Truncated and the
	// elision marker are decided. Truncate (tool.go) is the single truncation
	// mechanism in this path — it owns the marker, the rune/line-boundary safety,
	// and the head/tail split that the model-facing output actually shows.
	outputBytes int
	// maxTimeoutSeconds is the ceiling for timeout_seconds
	// (tools.max_command_timeout_seconds).
	maxTimeoutSeconds int
}

// writerSafetyCap returns the capWriter memory bound for the output cap.
func (l commandLimits) writerSafetyCap() int { return l.outputBytes * writerSafetyMultiple }

// commandLimits reads tools.command_output_kib and
// tools.max_command_timeout_seconds from t.Config at call time. With no Config,
// or values not set (a hand-built Config), they are the defaults.
func (t *RunCommand) commandLimits() commandLimits {
	l := config.Limits{}
	if t.Config != nil {
		l = t.Config.Limits()
	}
	l = l.WithDefaults()
	return commandLimits{outputBytes: l.CommandOutputKiB << 10, maxTimeoutSeconds: l.MaxCommandTimeoutSeconds}
}

// CommandPolicy is what RunCommand asks before it runs a command. *policy.Policy
// is one; the app passes an adapter that reads its current policy on every call,
// so a policy that changes during a session (an agent profile's) takes effect
// without rebuilding the tool.
type CommandPolicy interface {
	// ForCommand decides whether argv is allowed, needs approval, or is denied,
	// as if the command ran at the workspace root.
	ForCommand(argv []string) (policy.Decision, string)
	// ForCommandIn is ForCommand for a command that runs in cwd, a folder
	// relative to the workspace root, so relative path words are read from there.
	ForCommandIn(cwd string, argv []string) (policy.Decision, string)
}

// RunCommand runs a shell command with policy approval.
// Commands must be provided as explicit argv (no shell), environment is filtered
// to remove secrets, and output is capped at tools.command_output_kib (200 KiB by
// default).
type RunCommand struct {
	WS           *workspace.Workspace
	Config       *config.Config
	Policy       CommandPolicy
	Approver     Approver
	ProgressSink func(chunk string) // Optional: receives output chunks as they arrive
}

type runCommandInput struct {
	Argv           []string `json:"argv"`
	Cwd            string   `json:"cwd"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
}

// Name implements Tool.
func (t *RunCommand) Name() string { return "run_command" }

// Description implements Tool.
func (t *RunCommand) Description() string {
	return "Run a command in the workspace. Commands must be provided as explicit argv, " +
		"not a single string. The environment is filtered to remove secrets."
}

// Schema implements Tool. The timeout_seconds text states the configured
// ceiling (tools.max_command_timeout_seconds).
func (t *RunCommand) Schema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "properties": {
    "argv": {
      "type": "array",
      "items": {"type": "string"},
      "description": "Command to run as an array, e.g. [\"go\", \"test\", \"./...\"]"
    },
    "cwd": {
      "type": "string",
      "description": "Workspace-relative working directory. Defaults to \".\"."
    },
    "timeout_seconds": {
      "type": "integer",
      "description": "Command timeout in seconds. Maximum %d."
    }
  },
  "required": ["argv"],
  "additionalProperties": false
}`, t.commandLimits().maxTimeoutSeconds))
}

// Invoke implements Tool. When ctx carries a CommandOutcome (WithCommandOutcome),
// it is filled once cmd.Wait has returned, whatever the Result; a command that
// never started leaves it untouched. Without one, Invoke behaves as before.
func (t *RunCommand) Invoke(ctx context.Context, raw json.RawMessage) Result {
	var in runCommandInput
	if e := DecodeInput(raw, &in); e != nil {
		return Result{OK: false, Error: e, DisplaySummary: e.Message}
	}

	// Validate argv is not a single string (common mistake).
	if len(in.Argv) == 0 {
		return Fail(KindToolInputInvalid,
			"argv is required and cannot be empty. Pass the command as an array, e.g. [\"go\", \"test\", \"./...\"]")
	}

	// Reject single-string commands that look like someone passed "go test ..." as one string.
	if len(in.Argv) == 1 && strings.ContainsAny(in.Argv[0], " \t") {
		return Fail(KindToolInputInvalid,
			"command appears to be a single string: %q. Pass each argument separately as an array: [\"%s\"]",
			in.Argv[0], strings.Join(strings.Fields(in.Argv[0]), "\", \""))
	}

	// Resolve the working directory.
	if in.Cwd == "" {
		in.Cwd = "."
	}
	absDir, res, bad := resolve(t.WS, in.Cwd)
	if bad {
		refusedByWorkspace(t.Approver, "command", in.Cwd, res)
		return res
	}

	// Consult policy. The cwd goes with the argv because the allow-wildcard path
	// check reads a relative word from where the command runs. It is cleaned the
	// way Resolve cleans it, so it names the folder absDir was resolved from. The
	// same cleaned folder goes to the approver with the request, because the
	// approval policy file decides on it.
	cwd := filepath.Clean(in.Cwd)
	decision, reason := t.Policy.ForCommandIn(cwd, in.Argv)
	if decision == policy.DecisionDeny {
		refused(t.Approver, "command", "command denied by policy: "+reason)
		return Fail(KindPolicyDenied, "command denied by policy: %s", reason)
	}

	// Request approval if needed.
	// The approval ID is the app-side tool invocation ID carried in ctx.
	// approval says how the command got here, for the outcome holder: the policy
	// let it through unless the approver was asked.
	outcome := commandOutcomeFrom(ctx)
	approval := ApprovalPolicy
	if decision == policy.DecisionAskUser {
		if outcome != nil {
			// An origin left by an earlier call that used the same holder must not
			// be taken for this approver's.
			outcome.origin = ""
		}
		appDecision := t.Approver.Request(ctx, ApprovalRequest{
			ID:          ToolIDFrom(ctx),
			Operation:   policy.OperationCommand,
			Description: fmt.Sprintf("Run: %s", strings.Join(in.Argv, " ")),
			Argv:        in.Argv,
			Cwd:         cwd,
		})
		if appDecision != policy.DecisionAllow && appDecision != policy.DecisionSession {
			return Fail(KindPolicyDenied, "command rejected")
		}
		approval = ApprovalManual
		if appDecision == policy.DecisionSession {
			approval = ApprovalSession
		}
		if outcome != nil && outcome.origin != "" {
			approval = outcome.origin
		}
	}

	// Build the environment: start with PATH, HOME, LANG.
	env := t.buildEnvironment()

	// Resolve timeout. A missing or non-positive value falls back to the
	// configured default_command_timeout_seconds, with a final hard fallback of
	// 60s. Values above the configured ceiling (tools.max_command_timeout_seconds)
	// are refused so the schema, code ceiling, and plan §3 all agree.
	lim := t.commandLimits()
	timeoutSeconds := in.TimeoutSeconds
	if timeoutSeconds <= 0 {
		if t.Config != nil {
			timeoutSeconds = t.Config.Policy.DefaultCommandTimeoutSeconds
		}
		if timeoutSeconds <= 0 {
			timeoutSeconds = 60
		}
	}
	if timeoutSeconds > lim.maxTimeoutSeconds {
		return Fail(KindToolInputInvalid,
			"timeout_seconds exceeds maximum of %d", lim.maxTimeoutSeconds)
	}
	timeout := time.Duration(timeoutSeconds) * time.Second

	// Create a context with timeout for the command.
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Create the command with explicit argv (no shell).
	cmd := exec.CommandContext(cmdCtx, in.Argv[0], in.Argv[1:]...) // #nosec G204 -- argv[0] gated by policy.ForCommand (internal/policy/policy.go): allowlist match (exact, or prefix for extendable entries), session grant, or explicit user approval; shells always ask; no shell is used; cmd.Dir resolved within the workspace
	cmd.Dir = absDir
	cmd.Env = env

	// stdin is /dev/null: a command that prompts must fail immediately, not hang.
	devNull, devNullErr := os.Open(os.DevNull)
	if devNullErr != nil {
		return Fail(KindInternal, "failed to open /dev/null: %v", devNullErr)
	}
	// The file is /dev/null opened read-only, so a close error carries no information.
	defer func() { _ = devNull.Close() }()
	cmd.Stdin = devNull

	// Set up process group for cancellation: Setpgid makes the process a leader,
	// so we can kill the group (including children) later.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}

	// Install custom cancellation handler. When the context is done, cancel
	// will be called to kill the process group (SIGTERM, grace period, SIGKILL).
	// This ensures the group kill runs against a live process, not after Wait returns.
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		t.killProcessGroup(cmd)
		return nil
	}

	// Create a writer that collects output and forwards chunks to ProgressSink.
	// This avoids pipe-based I/O, which can hang if detached descendant processes
	// survive the group kill and hold the write end open. Its cap is a memory
	// safety bound, not the reported truncation point — see writerSafetyMultiple.
	// Prefer a sink injected for this invocation (used by the app to route chunks
	// to the correct tool card); fall back to the struct-level sink for tests.
	progressSink := progressSinkFrom(ctx)
	if progressSink == nil {
		progressSink = t.ProgressSink
	}
	outputWriter := &capWriter{cap: lim.writerSafetyCap(), progressSink: progressSink}
	cmd.Stdout = outputWriter
	cmd.Stderr = outputWriter

	// Set WaitDelay to bound the time spent waiting on unexpected delays:
	// both a child that refuses to exit after context cancellation, and a child
	// that exits but leaves I/O pipes unclosed (e.g., a detached descendant).
	// 500ms is long enough for healthy commands' final output flushes, short
	// enough to prevent indefinite hangs from detached descendants.
	cmd.WaitDelay = 500 * time.Millisecond

	// Start the command. The clock starts here, after the approval wait above, so
	// the outcome's Duration is the process's own time.
	began := time.Now()
	startErr := cmd.Start()
	if startErr != nil {
		return Fail(KindCommandFailed, "failed to start command: %v", startErr)
	}

	// Wait for the command to finish, handling cancellation and timeout.
	// cmd.WaitDelay ensures this returns within a bounded time even if detached
	// descendants still hold output pipes open. os/exec copies Stdout/Stderr
	// to our outputWriter during Wait(), so we must call Wait() before reading output.
	waitErr := cmd.Wait()
	elapsed := time.Since(began)

	// Report the outcome now that the process has been waited for, whichever way
	// the checks below grade it. A timeout or a cancel reads as -1 even if the
	// process managed to exit with a status of its own while it was being killed.
	// The rule is keyed to the contexts, as the Result's grade below is, so the two
	// agree. hook.Run's is not: it reads -1 only when its group kill was really
	// sent, since a hook that exited on its own as the deadline passed is graded by
	// its own exit. A command whose deadline passed is a timeout here either way.
	if outcome != nil {
		exitCode := -1
		if cmdCtx.Err() == nil && ctx.Err() == nil && cmd.ProcessState != nil {
			exitCode = cmd.ProcessState.ExitCode() // -1 when ended by a signal
		}
		outcome.Argv = append([]string(nil), in.Argv...)
		outcome.ExitCode = exitCode
		outcome.Duration = elapsed
		outcome.Approval = approval
	}

	// Now safe to read the accumulated output from our writer.
	output := outputWriter.String()

	// Check for cancellation or timeout.
	if cmdCtx.Err() != nil {
		if cmdCtx.Err() == context.DeadlineExceeded {
			// Timeout occurred. cmd.Cancel has already been called to kill the group.
			return Fail(KindCommandTimeout, "command timeout after %d seconds", timeoutSeconds)
		}
		if cmdCtx.Err() == context.Canceled {
			// Timeout context was cancelled. cmd.Cancel has already been called to kill the group.
			return Fail(KindCancelled, "cancelled during command execution")
		}
	}

	// Check if the outer context was cancelled while we were running.
	if ctx.Err() != nil {
		// Outer context (not the timeout context) was cancelled.
		// cmd.Cancel has already been called, but make an extra call here for safety
		// in case there was an issue with the cancellation handler.
		t.killProcessGroup(cmd)
		return Fail(KindCancelled, "cancelled during command execution")
	}

	// Handle execution errors.
	if waitErr != nil {
		// Command failed with non-zero exit.
		if _, ok := waitErr.(*exec.ExitError); ok {
			// The command ran but exited with an error; include its output.
			content, truncated := Truncate(output, lim.outputBytes)
			return Result{
				OK:             false,
				Content:        content,
				DisplaySummary: "command failed",
				Truncated:      truncated,
				Error:          &Error{Kind: KindCommandFailed, Message: waitErr.Error()},
			}
		}
		// Some other execution error (e.g., command not found).
		return Fail(KindCommandFailed, "failed to run command: %v", waitErr)
	}

	// Success: return the output, capped at tools.command_output_kib.
	content, truncated := Truncate(output, lim.outputBytes)
	summary := "completed"
	if truncated {
		summary += " (output capped)"
	}
	return OKResult(content, summary, truncated)
}

// capWriter is an io.Writer that accumulates output up to a cap, keeping the
// first and last portions (head+tail) once it overflows, and forwards chunks
// to a ProgressSink. It is thread-safe and used to replace pipe-based I/O,
// which could hang if detached descendant processes survive cancellation.
//
// capWriter's cap is a memory safety bound, not the truncation callers see:
// Invoke constructs it with a bound larger than the output cap
// (commandLimits.writerSafetyCap) and applies Truncate to its output afterwards.
// Truncate is what decides Content, Truncated, and the elision marker. See
// writerSafetyMultiple for
// why that ordering guarantees Truncate always fires correctly.
type capWriter struct {
	mu           sync.Mutex
	cap          int          // Maximum accumulated bytes
	buf          []byte       // Buffered output
	progressSink func(string) // Optional callback for output chunks
}

// Write implements io.Writer for capWriter.
func (w *capWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	n := len(p)

	// Forward chunk to ProgressSink immediately if set.
	if w.progressSink != nil {
		w.progressSink(string(p))
	}

	// Append to buffer.
	w.buf = append(w.buf, p...)

	// If buffer exceeds cap, truncate to head+tail.
	if len(w.buf) > w.cap {
		half := w.cap / 2
		// Keep first half and last half.
		head := w.buf[:half]
		tail := w.buf[len(w.buf)-(w.cap-half):]
		w.buf = append(head, tail...)
	}

	return n, nil
}

// String returns the accumulated output (head + tail, truncated if necessary).
func (w *capWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.buf)
}

// killProcessGroup kills the process group of the command.
// It sends SIGTERM first, waits 2 seconds for graceful shutdown,
// then sends SIGKILL to ensure the process is dead.
// Note: the grace-period poll uses signal 0 (no-op), which succeeds for
// both live processes and zombies. Thus even a promptly-dying child will
// not cause the poll to exit early; every cancellation waits the full
// 2-second grace window. This is acceptable because cancellation is rare
// and 2 seconds is a bounded cost. Proper detection would require checking
// /proc on Linux or equivalent, which is fragile across OSes.
func (t *RunCommand) killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}

	pid := cmd.Process.Pid
	if pid <= 0 {
		return
	}

	// Send SIGTERM to the process group (-pid signals the group).
	_ = syscall.Kill(-pid, syscall.SIGTERM)

	// Wait up to 2 seconds, polling for process death.
	// Note: signal 0 (no-op) succeeds for both live and zombie processes,
	// so this poll does not exit early; it always waits the full 2 seconds.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		// Attempt signal 0 (no-op); succeeds for live processes and zombies.
		if err := syscall.Kill(pid, 0); err != nil {
			// Process is completely gone (unlikely to reach here).
			return
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Still alive after 2 seconds; send SIGKILL to the group.
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

// buildEnvironment constructs the environment for the command.
// It includes PATH, HOME, LANG, plus any vars in config.Policy.EnvPassthrough,
// then strips anything matching *_TOKEN, *_KEY, *_SECRET, or AWS_*.
func (t *RunCommand) buildEnvironment() []string {
	// Start with the pass-through set.
	passthrough := map[string]string{}

	// Always include these.
	for _, key := range []string{"PATH", "HOME", "LANG"} {
		if val := os.Getenv(key); val != "" {
			passthrough[key] = val
		}
	}

	// Add config-specified pass-through variables.
	if t.Config != nil {
		for _, key := range t.Config.Policy.EnvPassthrough {
			if val := os.Getenv(key); val != "" {
				passthrough[key] = val
			}
		}
	}

	// Strip secret patterns: *_TOKEN, *_KEY, *_SECRET, AWS_*.
	// These are stripped even if allowlisted, which is the test case.
	stripPatterns := func(key string) bool {
		return strings.HasSuffix(key, "_TOKEN") ||
			strings.HasSuffix(key, "_KEY") ||
			strings.HasSuffix(key, "_SECRET") ||
			strings.HasPrefix(key, "AWS_")
	}

	for key := range passthrough {
		if stripPatterns(key) {
			delete(passthrough, key)
		}
	}

	// Convert to []string.
	var env []string
	for key, val := range passthrough {
		env = append(env, key+"="+val)
	}
	return env
}
