// Package app wires the pieces together and routes between them.
//
// It exists because it is the only place that knows about both sides, which
// makes it the only place adapters can live. It holds no business logic: if a
// rule about what Kirsch may do ends up here, it is in the wrong package.
// architecture.md §3.
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/agent/prompt"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/textsafe"
	"github.com/djm56/kirsch/internal/tool"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// toolCallsKey is the context key for carrying the provider-call-id → app-side
// tool ID map from RunTurn into the toolExecutor that completes agent-driven
// tool calls. architecture.md §4.
type toolCallsKey struct{}

// turnGenKey is the context key for the session generation a turn (or a manual
// tool run) started under, so the tool executor and the approval request, which
// receive only a context, send their messages fenced to that generation.
type turnGenKey struct{}

// compactionParams holds the information needed to decide whether compaction
// should run before the turn. It is computed in Submit and passed to RunTurn.
type compactionParams struct {
	estimatedTokens int    // estimated token count for the pending request
	contextWindow   int    // model's context window in tokens
	modelID         string // the main model's ID, for cost computation and for pricing a compaction that runs on main
	// getenv is the lookup Submit resolved the main key through; the compact
	// endpoint's key resolves through it too. Nil means the App's own lookup.
	getenv func(string) string
}

// ApprovalRequest describes what is being asked for approval.
//
// There is deliberately no Kind field here. An earlier revision carried an
// independent Kind string next to Operation: policy enforcement read
// Operation, the TUI's rendering read Kind, and nothing reconciled the two,
// so a caller could describe a patch as a command (or the reverse) and the
// disagreement was never caught. The string the TUI needs is derived from
// Operation inside Request (see kindString) instead of accepted from the
// caller, so the two can no longer disagree — the same principle
// internal/tui applies to ApprovalCard.OffersSessionGrant: a value that
// exists only to be derived is not stored, so the invalid combination has
// nowhere to live.
type ApprovalRequest struct {
	ID          int64                // Approval ID; non-zero when mapped from a tool invocation, zero to let App allocate
	Description string               // Human-readable text for the approval card
	Operation   policy.Operation     // The operation type; drives both policy enforcement and the TUI's rendering kind
	Argv        []string             // Command argv for session grant; nil if not applicable
	Changes     []patch.FileChange   // File changes for patch operations; nil for commands
	Cwd         string               // Cleaned working folder of a command, relative to the workspace root; empty for a patch
	Commit      *tool.CommitProposal // The commit git_commit asks to make; nil for a command and a patch
}

// kindString derives the "command"/"patch"/"commit" string that
// tui.ApprovalRequestedMsg.Kind expects, from the policy Operation that
// governs the same request. It exists so that string is computed, never
// supplied — see the ApprovalRequest doc comment. OperationCommit renders as
// "commit"; anything other than OperationCommand and OperationCommit renders as
// "patch", the more restrictive kind, matching Policy.CanApproveForSession, which
// also refuses everything but OperationCommand.
//
// The string is for display and is not a key: it is "patch" for
// policy.OperationUnspecified too, so a request that is neither a command nor a
// patch reads as one. The approval policy file therefore decides on the typed
// operation (fileAnswer), never on this string.
func kindString(op policy.Operation) string {
	switch op {
	case policy.OperationCommand:
		return "command"
	case policy.OperationCommit:
		return event.ApprovalKindCommit
	case policy.OperationPatch, policy.OperationUnspecified:
		return "patch"
	}
	return "patch"
}

// formatCommitDisplay computes the card title, the Subject and the Detail lines
// of a commit approval (design m8-d9, 5.2). The title is "Commit N files to
// <branch>" and the Subject the same without the verb, which the resolved line
// shows after the tool name. The detail is, in order: the message with its
// trailers, each line indented; the files with their statuses; the files left out
// with the reason, when there are any; and the proposal's fixed notes ("git hooks:
// not run", "signing: not configured"). Every piece of text goes through
// textsafe.SanitizeSingleLine, so an escape sequence or a newline in the model's
// message, a path or a branch name cannot reach a frontend. A nil proposal gives
// a card that says so.
func formatCommitDisplay(c *tool.CommitProposal) (title, subject string, detail []string) {
	if c == nil {
		return "Commit 0 files", "0 files", nil
	}
	noun := "files"
	if len(c.Files) == 1 {
		noun = "file"
	}
	subject = fmt.Sprintf("%d %s to %s", len(c.Files), noun, textsafe.SanitizeSingleLine(c.Branch))
	title = "Commit " + subject

	detail = append(detail, "message:")
	// The message ends with a newline (the trailers' last line), which is not a line of its own.
	// Each line carries the prefix "  | ", which a file row ("  M path") never has, so a
	// message line such as "M secrets.env" cannot pass for a row of the files list.
	for _, line := range strings.Split(strings.TrimSuffix(c.Message, "\n"), "\n") {
		if clean := textsafe.SanitizeSingleLine(line); clean != "" {
			detail = append(detail, "  | "+clean)
		} else {
			detail = append(detail, "")
		}
	}
	detail = append(detail, "files:")
	for _, f := range c.Files {
		detail = append(detail, "  "+textsafe.SanitizeSingleLine(f.Status)+" "+textsafe.SanitizeSingleLine(f.Path))
	}
	if len(c.LeftOut) > 0 {
		detail = append(detail, "not committed:")
		for _, l := range c.LeftOut {
			detail = append(detail, "  "+textsafe.SanitizeSingleLine(l.Path)+": "+textsafe.SanitizeSingleLine(l.Reason))
		}
	}
	for _, n := range c.Notes {
		detail = append(detail, textsafe.SanitizeSingleLine(n))
	}
	return title, subject, detail
}

// formatPatchDisplay computes the Subject and Detail lines for a patch approval.
func formatPatchDisplay(changes []patch.FileChange) (subject string, detail []string) {
	if len(changes) == 0 {
		return "0 files changed", nil
	}

	if len(changes) == 1 {
		subject = "1 file changed"
	} else {
		subject = fmt.Sprintf("%d files changed", len(changes))
	}

	// Build the file list, wrapped to multiple lines if needed.
	// For renames, show both the source (OldPath) and destination (Path).
	var files []string
	for _, c := range changes {
		if c.Op == patch.OpRename {
			files = append(files, c.OldPath+" → "+c.Path)
		} else {
			files = append(files, c.Path)
		}
	}

	// Format as "files: N changed (file1,\n       file2, ...)". Every name but the
	// last ends in a comma and the last ends in the closing parenthesis; a single
	// file is both the first name and the last, so its one line ends in the
	// parenthesis.
	if len(files) > 0 {
		first := fmt.Sprintf("files: %d changed (%s", len(files), files[0])
		if len(files) == 1 {
			first += ")"
		} else {
			first += ","
		}
		detail = []string{first}
		for i := 1; i < len(files); i++ {
			if i == len(files)-1 {
				detail = append(detail, fmt.Sprintf("       %s)", files[i]))
			} else {
				detail = append(detail, fmt.Sprintf("       %s,", files[i]))
			}
		}
	}

	return subject, detail
}

// formatCommandDisplay computes the Subject and GrantScope for a command approval.
func formatCommandDisplay(argv []string) (subject, grantScope string) {
	if len(argv) == 0 {
		return "", ""
	}

	// Subject is the full command as a string
	subject = argv[0]
	if len(argv) > 1 {
		subject += " " + argv[1]
	}

	// GrantScope is the full argv formatted as a space-separated string,
	// matching what policy.Grant records and policy.Grants() returns.
	grantScope = strings.Join(argv, " ")

	return subject, grantScope
}

// formatCommandDetail computes detail lines for a command approval.
// It provides the full command with arguments when expanded.
func formatCommandDetail(description string, argv []string) []string {
	if len(argv) == 0 {
		return []string{}
	}

	detail := []string{description}
	if len(argv) > 0 {
		detail = append(detail, "command: "+strings.Join(argv, " "))
	}
	return detail
}

// computeDiffDisplay extracts diff data from the first file in a patch.
// For a patch touching multiple files, it returns data for the first file only.
// It returns the filename, the diff lines (starting from "@@ " hunks), and counts
// of added and removed lines.
// For renames, filename is formatted as "old → new" to match formatPatchDisplay.
func computeDiffDisplay(changes []patch.FileChange) (filename string, diffLines []string, added int, removed int) {
	if len(changes) == 0 {
		return "", nil, 0, 0
	}

	file := changes[0]
	if file.Op == patch.OpRename {
		filename = file.OldPath + " → " + file.Path
	} else {
		filename = file.Path
	}

	// Build diff lines from hunks.
	// Each hunk is formatted as:
	//   @@ -oldStart,oldLines +newStart,newLines @@ optional context
	//   <lines with prefix: space, '+', '-', or '\'>
	for _, hunk := range file.Hunks {
		// Write the hunk header line.
		hunkLine := fmt.Sprintf("@@ -%d,%d +%d,%d @@", hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines)
		diffLines = append(diffLines, hunkLine)

		// Write each line in the hunk with its prefix.
		// Special case: backslash prefix (\ ) is followed by a space before content.
		for _, line := range hunk.Lines {
			var prefixedLine string
			switch line.Prefix {
			case '\\':
				prefixedLine = `\ ` + line.Content
			default:
				prefixedLine = string(line.Prefix) + line.Content
			}
			diffLines = append(diffLines, prefixedLine)

			// Count added and removed lines.
			switch line.Prefix {
			case '+':
				added++
			case '-':
				removed++
			}
		}
	}

	// If there are no hunks but the file was changed (binary, mode change, pure rename,
	// or zero-byte create/delete), provide a descriptive body.
	if len(diffLines) == 0 {
		switch file.Op {
		case patch.OpRename:
			// Pure rename: no hunks, just a path change
			diffLines = append(diffLines, "File renamed")
		case patch.OpCreate:
			// Zero-byte create: uses CreateMode, not NewMode
			diffLines = append(diffLines, "Empty file created")
		case patch.OpDelete:
			// Zero-byte delete: uses CreateMode, not NewMode
			diffLines = append(diffLines, "Empty file deleted")
		default:
			// Binary or mode change
			if file.IsBinary {
				diffLines = append(diffLines, "Binary file changed")
			} else if file.NewMode != 0 {
				diffLines = append(diffLines, fmt.Sprintf("Mode changed: %o", file.NewMode))
			}
		}
	}

	return filename, diffLines, added, removed
}

// ApprovalOutcome represents a user's decision on an approval.
type ApprovalOutcome uint8

const (
	ApprovalOutcomeOnce ApprovalOutcome = iota
	ApprovalOutcomeSession
	ApprovalOutcomeDeny
	ApprovalOutcomeCancelled
)

// approvalAdapter adapts App's approval methods to the tool.Approver interface.
// The tool layer expects methods named Request and Resolve with specific signatures,
// while App provides RequestToolApproval and ResolveToolApproval. The adapter bridges
// these by forwarding to the app's methods with the request and the decision
// unchanged; Request also times the call when its context asks for that (see
// approvalWait).
//
// Compile-time assertion: if this ever stops satisfying tool.Approver, the build fails.
var _ tool.Approver = (*approvalAdapter)(nil)

type approvalAdapter struct {
	app *App
}

// approvalWaitKey is the context key under which toolExecutor.Invoke hands the
// approval adapter the approvalWait that collects the time the user spends
// answering this call's approval requests.
type approvalWaitKey struct{}

// approvalWait accumulates the time spent inside approvalAdapter.Request for one
// tool call. It is atomic so that a tool which asks for approval from a goroutine
// other than the one running Invoke stays safe; each tool that calls Request
// today does so on the goroutine running Invoke (internal/tool/apply_patch.go,
// internal/tool/run_command.go).
type approvalWait struct {
	ns atomic.Int64
	// autoLevel holds the name (a string) of the patch level that approved this
	// call's patch without asking, or nothing when the patch asked. Invoke reads it
	// after the tool returns to say so on the result.
	autoLevel atomic.Value
	// origin holds the origin (a string) a headless approver reported for this
	// call's approval, `policy-file` or `decider`, or nothing (reportApprovalOrigin).
	// Invoke reads it after the tool returns, for the patch_applied payload.
	origin atomic.Value
}

// Request implements tool.Approver. When ctx carries an approvalWait, the time
// the request takes to be answered is added to it; a ctx without one (a caller
// that reaches the registry without going through toolExecutor.Invoke) is
// forwarded untimed.
func (aa *approvalAdapter) Request(ctx context.Context, req tool.ApprovalRequest) policy.Decision {
	w, ok := ctx.Value(approvalWaitKey{}).(*approvalWait)
	if !ok {
		return aa.app.RequestToolApproval(ctx, req)
	}
	asked := time.Now()
	defer func() { w.ns.Add(int64(time.Since(asked))) }()
	return aa.app.RequestToolApproval(ctx, req)
}

// Resolve implements tool.Approver.
func (aa *approvalAdapter) Resolve(id int64, decision policy.Decision) {
	aa.app.ResolveToolApproval(id, decision)
}

// Refused implements tool.Approver. A tool says it refused something by policy
// before asking for an approval; the App counts it when an approval file is set
// (RefusedApproval) and otherwise ignores it.
func (aa *approvalAdapter) Refused(kind, reason string) {
	aa.app.RefusedApproval(kind, reason)
}

// toolExecutor adapts App's tool registry to the agent.Tools interface. It is
// responsible for sending ToolStartedMsg and ToolCompletedMsg for tool calls
// driven by the agent, keeping the TUI-implementation boundary intact.
// architecture.md §4.
type toolExecutor struct {
	app *App
}

// Describe implements agent.Tools.
//
// The list is the registry's, less what the active agent profile withholds: it
// holds exactly the names Profile.AllowedTools returns for the registry's names,
// in the registry's order, and every name when no profile is active.
func (te *toolExecutor) Describe() []agent.ToolSpec {
	tools := te.app.reg.List()
	offered := te.app.offeredTools()
	out := make([]agent.ToolSpec, 0, len(tools))
	for _, t := range tools {
		if offered != nil && !offered[t.Name()] {
			continue
		}
		out = append(out, agent.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.Schema(),
		})
	}
	return out
}

var _ agent.LoopApprover = (*toolExecutor)(nil)

var _ agent.ToolRefuser = (*toolExecutor)(nil)

// Refuses implements agent.ToolRefuser: it is true for a tool the registry holds
// and the active agent profile withholds. A name the registry does not hold is
// false whatever the profile says, so the agent loop answers it as an unknown
// tool.
func (te *toolExecutor) Refuses(name string) bool {
	_, refused := te.app.refusal(name)
	return refused
}

// loopRejectedNotice is the text of the notice card RunTurn sends when a turn
// ends with agent.ErrLoopRejected.
const loopRejectedNotice = "turn stopped — a repeated tool call was not run"

// loopCardTitle is the title of the card ApproveLoop puts to the user.
const loopCardTitle = "repeated tool call"

// ApproveLoop implements agent.LoopApprover. It puts a loop card (kind
// tui.ApprovalKindLoop) to the user through askApproval, the machinery
// Request uses, so the card is registered with Resolve and sent fenced to the
// turn generation ctx carries. The card is not linked to a tool card and never
// offers a session grant: CanApproveForSession is false, and the approval is
// recorded with policy.OperationUnspecified, which policy.Grant refuses.
//
// It returns true for ApprovalOutcomeOnce, and for ApprovalOutcomeSession,
// which no key on a loop card gives: Resolve's grant attempt fails, because
// policy.Grant refuses policy.OperationUnspecified, so Resolve tells the TUI
// the card was approved once, and returning true makes the call run as the
// card says. It returns false and no error for ApprovalOutcomeDeny. When the
// wait ends because ctx is done it returns ctx.Err(); because the root context
// is done, that error; and when the wait ended with a cancelled answer from
// Resolve while neither is done, context.Canceled.
func (te *toolExecutor) ApproveLoop(ctx context.Context, c agent.ToolCall, repeats int) (bool, error) {
	a := te.app
	app := &approval{
		id:        a.approveID.Add(1),
		decision:  make(chan ApprovalOutcome, 1), // buffered: capacity 1
		operation: policy.OperationUnspecified,
		loop:      true, // the approval policy file never approves a loop (fileAnswer)
	}
	outcome, _ := a.askApproval(ctx, app, tui.ApprovalRequestedMsg{
		Description: loopCardTitle,
		Kind:        tui.ApprovalKindLoop,
		Subject:     c.Name,
		Detail:      []string{fmt.Sprintf("%s requested %d times in a row with the same input", c.Name, repeats)},
	})
	switch outcome {
	case ApprovalOutcomeOnce, ApprovalOutcomeSession:
		return true, nil
	case ApprovalOutcomeCancelled:
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := a.rootCtx.Err(); err != nil {
			return false, err
		}
		return false, context.Canceled
	default:
		return false, nil
	}
}

// Invoke implements agent.Tools. It sends ToolStartedMsg and ToolCompletedMsg
// for the call, reusing the app-side tool ID allocated by adaptTurnEvent when
// EventToolCallStart was seen, or allocating a new one when it was not.
func (te *toolExecutor) Invoke(ctx context.Context, c agent.ToolCall) agent.ToolResult {
	// Once the app has refused a new session every call is refused, read tools
	// included, before anything is registered, run or sent (D7). The text names the
	// hook, so the model is told too.
	if r := te.app.Refused(); r != nil {
		return agent.ToolResult{
			OK:        false,
			Content:   r.Error(),
			ErrorKind: string(tool.KindPolicyDenied),
		}
	}
	// Register with the hook session this call's turn started in (D3a), before
	// anything else, so a call that begins after its session started ending is
	// refused instead of running. The agent has already answered a cancelled call as
	// cancelled, so nothing is lost. With no hook configured this does nothing.
	hs, hookRun, hookOK := te.app.hookBegin(ctx, c.Name)
	if !hookOK {
		return agent.ToolResult{
			OK:        false,
			Content:   "cancelled: the session is ending",
			ErrorKind: string(tool.KindCancelled),
		}
	}
	if hs != nil {
		defer hs.finish(hookRun)
	}
	// A git_commit call registers with its turn before anything runs, so the turn's
	// end waits for its outcome and writes its session line in the turn even when the
	// turn was cancelled while it ran (commit_record.go, design 5.6). A call reached
	// after its turn ended is refused here and runs nothing: the agent has already
	// answered it as cancelled. Nothing between this and commits.end below returns.
	var commits *turnCommits
	if c.Name == "git_commit" {
		commits = turnCommitsFrom(ctx)
		if !commits.begin() {
			return agent.ToolResult{
				OK:        false,
				Content:   "cancelled: the turn has ended",
				ErrorKind: string(tool.KindCancelled),
			}
		}
	}

	target := describeToolCallInput(c.Input)

	var id int64
	if m, ok := ctx.Value(toolCallsKey{}).(map[string]int64); ok {
		id = m[c.ID]
	}
	if id == 0 {
		id = te.app.nextID.Add(1)
		te.app.send(te.app.turnGen(ctx), tui.ToolStartedMsg{ID: id, Name: c.Name, Target: target})
	}

	// Tag the context with the card's ID so that an approval the tool asks for
	// carries it and the tui links the approval to the card
	// (ui-spec §3.4 and §3.8: an approved approval folds into its tool card).
	ctx = tool.WithToolID(ctx, id)
	// A shadow run records the provider's call id with each proposal (App.Propose).
	if te.app.shadow.on.Load() {
		ctx = context.WithValue(ctx, callIDKey{}, c.ID)
	}
	// Wire a progress sink so a streaming tool (run_command) sends its output
	// chunks to this card through the same turn-generation path as the other
	// messages here. A tool that streams nothing never calls it.
	ctx = tool.WithProgressSink(ctx, func(chunk string) {
		te.app.send(te.app.turnGen(ctx), tui.CommandOutputChunkMsg{ID: id, Chunk: chunk})
	})
	// The card's duration is the tool's own run. The approval adapter adds the
	// time the user takes to answer to wait, and it is taken off the registry
	// call's total below. The result is never negative.
	wait := &approvalWait{}
	ctx = context.WithValue(ctx, approvalWaitKey{}, wait)
	// run_command reports its exit code, duration and approval here: command_finished
	// (D3) reads it when hooks are configured, and the verify nudge reads it always,
	// to tell a command that ran to an exit from one that never started or was
	// cancelled or timed out (m8-d8 section 1.3). The holder is a small struct per
	// command; the hook code below still runs only when hs is set.
	var outcome *tool.CommandOutcome
	if c.Name == "run_command" {
		outcome = &tool.CommandOutcome{}
		ctx = tool.WithCommandOutcome(ctx, outcome)
	}
	// git_commit reports the commit it made here (m8-d9 design 5.6); the session line
	// is built from it below, once the call has returned OK.
	var commitOut *tool.CommitOutcome
	if c.Name == "git_commit" {
		commitOut = &tool.CommitOutcome{}
		ctx = tool.WithCommitOutcome(ctx, commitOut)
	}
	start := time.Now()
	var res tool.Result
	if text, refused := te.app.refusal(c.Name); refused {
		// A registered tool the active profile withholds: nothing runs, and the
		// model is told why in the profile's own words.
		res = tool.Fail(tool.KindPolicyDenied, "%s", text)
	} else if te.app.shadow.on.Load() {
		// A shadow run runs only the six shadow forms, over this App's own workspace.
		// SetShadow already replaced every tool registered by then; this catches one
		// registered afterwards, so the closed set holds whenever a tool is added
		// (m8-d4, review 5c W2). The registry looks the name up once and hands that
		// tool to the gate, then runs that same value, so a tool registered between
		// the check and the call cannot be run unchecked (review 5c-p W-a). A refused
		// tool does not run, and the refusal is counted like any other shadow refusal.
		res = te.app.reg.InvokeIf(ctx, c.Name, c.Input, te.app.shadowAllow(c.Name))
	} else if text, refused := te.app.hooks.readOnlyRefusal(c.Name); refused {
		// The read-only latch is set (D7): only the read tools run. Nothing runs and
		// no hook fires, since a refused call neither succeeded nor started. The
		// text names the hook and the reason.
		res = tool.Fail(tool.KindPolicyDenied, "%s", text)
	} else {
		res = te.app.reg.Invoke(ctx, c.Name, c.Input)
	}
	elapsed := max(time.Since(start)-time.Duration(wait.ns.Load()), 0)

	// Track touched files when apply_patch succeeds. A shadow run's apply_patch only
	// records a proposal and changes nothing, so it touches no file (m8-d4).
	if res.OK && c.Name == "apply_patch" && !te.app.shadow.on.Load() {
		te.app.recordTouchedFilesFromDiff(c.Input)
		// The same condition counts the patch for the verify nudge: an applied patch
		// is apply_patch OK outside a shadow run, by whichever route it was approved
		// (m8-d8 section 1.2). A hook neither counts nor clears it.
		te.app.verify.PatchApplied()
	}
	// A command counts only when its process ran to an exit: the outcome is filled
	// after the process was waited for, and its exit code is -1 for a timeout, a
	// cancel or a signal. A command that was refused or never started leaves the
	// outcome empty. The outcome alone decides, not the result's error kind
	// (m8-d8 section 1.3).
	if outcome != nil && len(outcome.Argv) > 0 && outcome.ExitCode >= 0 {
		te.app.verify.CommandRan()
	}
	// The call is settled with its turn. A commit that returned OK queues its session
	// line, also when the turn was cancelled meanwhile and the commit still counts as
	// made (design 3.6). A failed or rejected call leaves the outcome empty (and is not
	// OK), so it queues none, and a shadow run never reaches the real tool. The line
	// is written on the turn's goroutine after this call's tool.completed line, not
	// here: the agent records the round's results only after every call has returned,
	// or at once when the turn is cancelled (commit_record.go).
	if c.Name == "git_commit" {
		var made *tool.CommitOutcome
		if res.OK && commitOut.ID != "" && !te.app.shadow.on.Load() {
			made = commitOut
		}
		commits.end(made)
	}
	// The tool-side hooks run here, on this goroutine, under the hook session the
	// turn started in and never under the turn's own context, so the result goes
	// back after them and a turn cancel cannot reach them (D3a, D6). The card's
	// elapsed time above does not include them.
	if hs != nil {
		failures := te.app.hooks.fireToolEnd(hs, hookRun, toolCallView{name: c.Name, input: c.Input}, res.OK, outcome, wait)
		// A `block` hook of this call failed: the session is now read-only, and the
		// model reads why in this call's own result, so it is not surprised by the
		// refusal of its next patch (D7).
		res.Content += te.app.hooks.readOnlyNote(failures)
	}
	// A patch a level approved without a card says so on its card and in the
	// session log (the tool.completed content), so an auto-approved change is
	// never silent. The note is added whether the apply then succeeded or failed:
	// a patch that failed after the level approved it may have left files half
	// changed, and the record must say no person approved it.
	if c.Name == "apply_patch" {
		if level, _ := wait.autoLevel.Load().(string); level != "" {
			note := fmt.Sprintf(autoApprovalNote, level)
			res.Content += note
			res.DisplaySummary += note
		}
	}

	msg := tui.ToolCompletedMsg{
		ID: id, Name: c.Name, Target: target,
		OK:        res.OK,
		Summary:   res.DisplaySummary,
		Content:   res.Content,
		Truncated: res.Truncated,
		Elapsed:   elapsed,
	}
	if res.Error != nil {
		msg.ErrorKind = string(res.Error.Kind)
		msg.ErrorMsg = res.Error.Message
	}
	te.app.send(te.app.turnGen(ctx), msg)

	return agent.ToolResult{
		OK:        res.OK,
		Content:   modelToolContent(res),
		Truncated: res.Truncated,
		ErrorKind: msg.ErrorKind,
	}
}

// Unrun implements agent.UnrunReporter. It finishes the card of a call the agent
// answered without invoking it (a call of a reply cut off at the output limit):
// the card is shown as failed with the result's content as its summary. It
// reuses the app-side tool ID allocated for the call's EventToolCallStart, or
// makes a card when there was none, as Invoke does.
func (te *toolExecutor) Unrun(ctx context.Context, c agent.ToolCall, r agent.ResultBlock) {
	target := describeToolCallInput(c.Input)

	var id int64
	if m, ok := ctx.Value(toolCallsKey{}).(map[string]int64); ok {
		id = m[c.ID]
	}
	if id == 0 {
		id = te.app.nextID.Add(1)
		te.app.send(te.app.turnGen(ctx), tui.ToolStartedMsg{ID: id, Name: c.Name, Target: target})
	}
	te.app.send(te.app.turnGen(ctx), tui.ToolCompletedMsg{
		ID: id, Name: c.Name, Target: target,
		OK:        false,
		ErrorKind: r.ErrorKind,
		ErrorMsg:  r.Content,
	})
}

// modelToolContent returns the text the model receives for a tool result. A
// failed result leads with its "kind: message" error line, followed by any
// Content the tool produced. The envelope keeps the error apart from Content,
// so without this line a failed call with no output reaches the model as an
// empty tool_result and the model cannot see why it failed.
func modelToolContent(res tool.Result) string {
	if res.OK || res.Error == nil {
		return res.Content
	}
	if res.Content == "" {
		return res.Error.Error()
	}
	return res.Error.Error() + "\n\n" + res.Content
}

// ModelToolContent returns modelToolContent: the text the model receives for a
// tool result. It exists for one caller, the session export's text test in
// cmd/kirsch (TestExportToolTextsMatchTheTools), so that test reads the model-facing
// shape from this one function instead of a copy that could drift. It changes
// nothing and holds no state; production code calls modelToolContent.
func ModelToolContent(res tool.Result) string {
	return modelToolContent(res)
}

// approval tracks a pending approval request.
type approval struct {
	id         int64
	decision   chan ApprovalOutcome // capacity 1; Resolve drops writes after first
	argv       []string             // Command argv for session grant; nil if not applicable
	operation  policy.Operation     // The operation type for this approval
	grantError error                // Set by Resolve if Grant fails; nil if grant not attempted or succeeded

	// What the approval policy file decides from (fileAnswer). Request fills
	// them; ApproveLoop sets loop and leaves the rest empty, so a request that
	// carries no data is denied, not approved.
	cwd     string               // working folder of a command, cleaned, relative to the root
	changes []patch.FileChange   // every file change of a patch
	loop    bool                 // a repeated-call request (ApproveLoop)
	commit  *tool.CommitProposal // the commit git_commit asks to make
}

// App owns the root context and the wiring between the TUI and the tools.
type App struct {
	ws  *workspace.Workspace
	cfg config.Config
	log *telemetry.Logger
	reg *tool.Registry
	// pol is the policy every approval and command decision reads. It is replaced
	// when the active agent profile changes the effective policy, so no reader may
	// hold it: each reads it through policy(). polFlags are the flags it was built
	// from. Both are protected by polMu. Tests that set pol directly do so before
	// the App is used.
	pol      *policy.Policy
	polFlags agent.PolicyFlags
	polMu    sync.RWMutex
	// hookDeny holds the deny entries session_start hooks returned, parsed by
	// policy.ParseDeny. buildPolicy adds them to every policy it builds, so an agent
	// switch or a headless rebuild keeps them; addHookDeny appends to it. Append-only:
	// nothing removes an entry. Protected by polMu, like pol.
	hookDeny []policy.DenyEntry
	// patchLevel is the session's patch level: the configured
	// level at start, and what /patches last set. It is held here and not only in
	// pol because a switch of agent profile replaces pol; buildPolicy gives the new
	// one this level. It is never written to the session file, so a resumed
	// session starts at the configured level (patch_level.go).
	patchLevel policy.AtomicPatchLevel

	// fe is where the outbox delivers: the TUI's frontend (Attach) or a headless
	// one (SetHeadless). It is set once before the first turn, as the program was.
	fe event.Frontend
	// hfe is the headless frontend, when fe is one. SetHeadless stores it here so
	// askApproval and the outbox need no type assertion on fe, which a wrapper
	// frontend could defeat. It is nil on the TUI path.
	hfe event.HeadlessFrontend
	// headless is set by SetHeadless. It switches the policy to the strict flags
	// (configPolicyFlags), blocks patch auto-approval (patchAutoBlocked), refuses
	// NewSession and makes App.Close check that CloseFrontend ran first.
	headless atomic.Bool
	// approvalFile is the approval policy file that answers every request of a
	// headless run, set once by SetApprovalFile and never read from disk again.
	// Nil is a run with no file: every request is denied by the frontend's own
	// default. refusedApprovals counts the refusals tools made before they asked
	// (RefusedApproval); it stays zero while approvalFile is nil.
	approvalFile     atomic.Pointer[policy.File]
	refusedApprovals atomic.Int64
	// shadow is the state of shadow mode (m8-d4): set once by SetShadow on a
	// headless App, and never set on the TUI path. See shadow.go.
	shadow shadowState
	// cfStarted is set when CloseFrontend begins. cfOnce and cfErr make the whole
	// of CloseFrontend run once and give every caller its result.
	cfStarted atomic.Bool
	cfOnce    sync.Once
	cfErr     error
	// waitTurnsHook, when set, is called by WaitTurns after its wait goroutine has
	// started and before it blocks. afterClosingHook, when set, is called by
	// CloseFrontend between setting the outbox's closing flag and waiting for the
	// drain. Tests set them to force an interleaving; production leaves them nil.
	waitTurnsHook    func()
	afterClosingHook func()
	// describePatchHook, when set, is called by filePatch immediately before it
	// describes a patch, the step that reads the disk. A test counts the calls to
	// prove a capped patch never reaches it; production leaves it nil.
	describePatchHook func()
	// sendFn overrides delivery. Tests set it; production leaves it nil and
	// goes through fe.Send.
	sendFn func(any)
	// quotaReadHook, when set, is called by mainQuotaUse just before it reads the
	// quota ledger. Tests set it to hold a read where it is, to show which goroutine
	// made it; production leaves it nil. A test sets it before the read it means to
	// hold starts, and does not change it while a read is running: it is read
	// without a lock.
	quotaReadHook func()
	// quotaQueueHook, when set, is called by sendQuotaGaugeAsync's goroutine after
	// it has checked that main is still the endpoint and before it queues the gauge,
	// with gaugeMu held. Tests set it to hold that step open; production leaves it
	// nil. The same rule as quotaReadHook applies to setting it.
	quotaQueueHook func()
	// gaugeMu makes "main moved, and its clear was queued" one step against "main is
	// still this endpoint, and its gauge was queued" (sendQuotaGaugeAsync). The three
	// places that move main while the TUI is running (setMain, SetAgent and the
	// profile reload, LoadProfiles) hold it from the change to the queueing of their
	// ModelChangedMsg. It is not opMu: a switch only tries opMu, so a goroutine
	// holding it would make /model answer "busy", and compaction and NewSession hold
	// it for long.
	//
	// What runs while it is held is not all in-memory work, and some of it can wait:
	//   - the session-store writes RecordModelChanged (setMain) and recordAgentChange
	//     (SetAgent, LoadProfiles), which post a line on the store's channel, a send
	//     that can block when the writer is behind (session.Store.postLine);
	//   - clearGrantsIfAny -> ClearGrants -> flushStore (SetAgent, LoadProfiles),
	//     which is an fsync;
	//   - the append to the outbox, which does not block.
	// A switch is rare and on the user's say-so, so a wait there delays only another
	// switch and the one gauge goroutine, which take gaugeMu too. Nothing that a turn
	// or the TUI's drawing needs waits on it.
	//
	// Three paths move main without it: ResumeLastSession (restoreMainChoice,
	// restoreAgentChoice), SetStartupAgent and SetStartupMainEndpoint (--model, called
	// at cmd/kirsch/main.go:350). All are called from start-up (cmd/kirsch/main.go,
	// before p.Run()), before the TUI takes input, when no switch has run and so
	// no gauge goroutine exists. The resume reads its own gauge in line, not on a
	// goroutine, and queues it after its own ModelChangedMsg, so there is no stale
	// read for it to race.
	//
	// Lock order: opMu (a switch only tries it) before gaugeMu, and gaugeMu before mu
	// and storeMu. No path takes gaugeMu while holding mu or storeMu, so there is no
	// cycle.
	gaugeMu sync.Mutex
	// out is the queue every message for the TUI goes through, in the order it
	// was enqueued (see outbox).
	out outbox

	rootCtx    context.Context
	rootCancel context.CancelFunc

	// hooks is the hook host (hooks.go), built by New only when at least one hook
	// is configured. Nil means no hooks: every path that reaches it is a no-op on a
	// nil host, and nothing is marshalled or run.
	hooks *hookHost

	mu       sync.Mutex
	turnCtx  context.Context
	turnStop context.CancelFunc
	nextID   atomic.Int64
	inFlight sync.WaitGroup

	// opMu serialises the operations that start or replace session work:
	// Submit (through its inFlight.Add in RunTurn), ManualCompact (through
	// its own inFlight.Add) and NewSession (cancel, inFlight.Wait, swap).
	// ResumeLastSession holds it for its whole run, and SetMainEndpoint only
	// tries it, returning ErrModelSwitchBusy when it is held.
	// Holding it across a Submit means NewSession's Wait either sees that
	// turn's Add or runs entirely before the Submit starts, so an Add can
	// never race a Wait at zero. It is never held by a turn goroutine.
	opMu sync.Mutex
	// undoMu guards undoDone and undoClosing. undoDone is the channel an /undo
	// restore (App.Undo) holds open while it runs, nil otherwise. Close waits on it
	// before cancelling the root context, so a quit never cuts a restore partway
	// (UndoRunning, waitUndo). undoClosing is set once the quit begins (BeginEnd or
	// Close, sealUndo); after it, beginUndo refuses, so no restore starts that the
	// wait did not see. It is a leaf lock: nothing is taken while it is held.
	undoMu      sync.Mutex
	undoDone    chan struct{}
	undoClosing bool
	// sessionGen counts the sessions NewSession has installed (installSession
	// bumps it). The fenced senders, send and sendAsyncSequenceFenced, deliver a
	// message only if the generation they were given is still current; both go
	// through deliverIfCurrent, which holds genMu for reading across the check
	// and the delivery, and bumpGeneration takes genMu for writing to advance
	// sessionGen. The functions TestTurnPathsUseOnlyFencedSenders lists send
	// their messages only through the fenced senders, and that test pins it.
	//
	// Invariant: no goroutine that Bubble Tea's Update runs on may take genMu.
	// A reader can sit in genMu across a program.Send that waits for the loop,
	// and Go's RWMutex holds back new readers once a writer (bumpGeneration, in
	// NewSession) is waiting, so an Update that took genMu could freeze the
	// loop. sessionGen is therefore atomic and currentGen reads it without
	// genMu. Code on the Update goroutine reads the generation only through
	// currentGen: ClearGrants and Submit are TUI callbacks, and Submit calls
	// RunTurn. Outside tests, only deliverIfCurrent and bumpGeneration take
	// genMu.
	genMu      sync.RWMutex
	sessionGen atomic.Uint64
	// turnsLive counts RunTurn goroutines that have not yet returned, and
	// compacting reports a ManualCompact in progress. Both are protected by mu.
	// ManualCompact refuses while either is set; Submit refuses while
	// compacting is set, so conv has one writer at a time.
	turnsLive  int
	compacting bool
	// turnOpen is set by RunTurn when it starts a turn and cleared by the turn's
	// goroutine once it has recorded turn.completed (or, on an early return of the
	// compaction block, decided its end) and before it queues its ending messages.
	// RunTurn and Submit refuse a new turn while it is set, so a turn can neither
	// start while the previous one still settles a git_commit call nor interleave
	// its session lines with that turn's (m8-d9 step 4d-fp, review 5d-f W1). It is
	// cleared before the ending messages are queued, so a frontend that submits on
	// receiving one is never refused by it. Under mu.
	turnOpen bool
	// mainOverride names the main endpoint this run uses in place of
	// cfg.MainEndpoint(), or is empty for none. SetStartupMainEndpoint (--model),
	// SetMainEndpoint and ResumeLastSession (from a model_changed event) set it;
	// the config is never written. It is protected by mu, a leaf lock: nothing
	// takes another lock while holding mu, so mainEndpoint can be called with
	// storeMu or opMu held. mainFromFlag reports that --model set it, which
	// makes ResumeLastSession ignore the log's model_changed event. Also under
	// mu.
	mainOverride string
	mainFromFlag bool
	// mainModel is the model id the session runs the main role with in place of
	// the configured model of mainOverride's endpoint, or empty for the configured
	// one. It is a model that discovery found (SetMainModel) and is meaningful
	// only while mainOverride is set: every write to mainOverride writes it too
	// (SetStartupMainEndpoint, setMain, restoreMainChoice), so it always belongs
	// to that endpoint. Every reader of the main endpoint's model goes through
	// mainEndpointConfig or endpointConfigFor, which apply it. Under mu, like
	// mainOverride.
	mainModel string
	// profiles are the agent profiles LoadProfiles last read, sorted by name,
	// and profile is the one in use, or nil for none. profileFromFlag reports
	// that --agent chose it (SetStartupAgent), which makes ResumeLastSession
	// ignore the log's agent_changed event, as mainFromFlag does for
	// model_changed. All three are protected by mu, and profile is a copy, so a
	// reload that replaces profiles does not change the one in use until
	// LoadProfiles says so. agentGlobalDir and agentProjectDir are the
	// directories LoadProfiles reads (the project one only names files in
	// warnings); SetAgentDirs sets them before the App is used. projectAgents
	// is where LoadProfiles gets the project profiles, from SetProjectAgents; nil
	// means none are trusted and none load. withheldAgents are the names of the
	// project profile files the last LoadProfiles did not load because they are
	// not trusted. All of these are under mu.
	profiles        []agent.Profile
	profile         *agent.Profile
	profileFromFlag bool
	agentGlobalDir  string
	agentProjectDir string
	projectAgents   func() ProjectAgents
	withheldAgents  map[string]bool
	// projectFiles is what SetProjectTrust set: how many project files one
	// `kirsch trust` covers and whether they are trusted. It feeds /status. Under
	// mu.
	projectFiles   int
	projectTrusted bool
	// getenv is the environment lookup SetGetenv sets. Key checks that take no
	// getenv argument read it through envLookup. Nil means no key resolves.
	getenv func(string) string

	// Approval state: tracks pending approvals.
	approveMu sync.Mutex
	approvals map[int64]*approval
	approveID atomic.Int64

	// providerBuilder constructs the live provider client from the active
	// endpoint. Production uses the Anthropic adapter; tests swap it for a fake.
	providerBuilder providerBuilder

	// catalog is the model table the App's lookups read. New sets the embedded
	// catalog; SetCatalog replaces it.
	catalog *model.Catalog

	// discovery is the process's one cache of GET /v1/models answers, for /model.
	// It is keyed by endpoint name only (model.DiscoveryCache), which is safe
	// because the endpoint table, a.cfg.Provider.Endpoints, is loaded once per
	// process and never reloaded: nothing assigns a.cfg after New, and /reload
	// re-reads custom commands and agent profiles, not the config. A change of an
	// endpoint's base_url or key therefore needs a restart, which empties the cache
	// with the process. If a config reload is ever added, it must replace this
	// cache. New sets it; tests swap it for one with a fake fetch.
	discovery *model.DiscoveryCache

	// guardedClient is the one HTTP client every provider build and the discovery
	// cache send with when offline is on (newGuardedClient); nil with offline off.
	// New sets it and nothing assigns it after, so one connection pool serves the
	// whole run and Close can drop its idle connections.
	guardedClient *http.Client

	// modelInfo resolves the capability figures Submit budgets against.
	// Production uses a closure over a.catalog that reads it at call time, so
	// SetCatalog changes what it returns. Tests replace it so a model with a
	// small context window can drive the compaction thresholds without
	// building hundreds of kilobytes of conversation.
	modelInfo func(id string) model.ModelInfo

	// afterCompactHook, when non-nil, runs inside runCompaction after the
	// summary call has succeeded and before the pre-swap cancellation
	// re-check. It exists only so a test can cancel the turn inside that
	// window deterministically; production leaves it nil.
	afterCompactHook func()

	// sessionID is required for the opencode endpoint. main.go sets the first
	// one; NewSession rotates it (C52) so a provider that groups requests by
	// this id sees /new as a new conversation.
	sessionID string
	// version is the Kirsch version, passed to the provider for the User-Agent.
	version string

	// Session-scoped prompt state. Assembled once at session start and reused
	// for every turn; the chosen context file and size are kept for /status.
	// architecture.md §5 and kirsch-plan.md §6.2.
	//
	// promptMu protects systemStatic, systemDynamic, contextFile, contextSize and
	// promptLoaded. StartSession and NewSession write them under it;
	// production reads go through promptBlocks, promptState and contextState.
	//
	// The system prompt is two blocks (m7-d7): systemStatic holds nothing per
	// repository, systemDynamic holds the environment and the project context.
	promptMu         sync.Mutex
	promptLoaded     bool
	systemStatic     string
	systemDynamic    string
	contextFile      string
	contextSize      int
	loadProjectCtxFn func(candidates []string, maxBytes int, engine prompt.Engine) (string, string, int, []string, error)

	// conv holds the multi-turn conversation. It is mutated by agent.Turn on a
	// background goroutine and passed to every RunTurn call.
	conv *agent.Conversation

	// store persists the JSONL event log. It is lazily opened in Submit and
	// reused across turns so that every event for this session lands in one file.
	store *session.Store
	// layout computes session paths under the configured state root.
	layout *session.Layout
	// storeMu protects store and layout and the other fields marked below.
	// Session files are created under it (ensureStore, NewSession), and Close
	// takes it to set closed and abandon sessions that hold no content (see
	// abandonEmpty), so a session file is never created while Close is between
	// those steps and the lock release.
	storeMu sync.Mutex
	// worktree is the linked worktree SetWorktree stored, or nil for a run with
	// none. Protected by storeMu.
	worktree *worktreeState

	// lock guards against concurrent instances in the same workspace. Acquired
	// at startup before session initialization. If ErrLockHeld is returned, the
	// app marks itself as running-concurrently and disables session grants.
	lock *session.Lock
	// lockHeld is true from a successful AcquireLock until Close begins. It is
	// what the patch level reads (lockForcesAsk), from tool goroutines that may
	// outlive Close's grace period, so it is an atomic and is cleared before Close
	// cancels anything; lock itself is touched only by AcquireLock and Close.
	lockHeld              atomic.Bool
	concurrentInstance    bool // true if another instance holds the lock
	lockUnavailable       bool // true if AcquireLock failed for a reason other than ErrLockHeld
	sessionGrantsDisabled bool // true if session grants should be disabled

	// turnCount numbers turns for turn.started/completed events.
	turnCount atomic.Int64

	// Session token tracking. These accumulate across all turns in the session.
	// Protected by storeMu.
	sessionTokensIn    int64
	sessionTokensOut   int64
	sessionTokensRead  int64
	sessionTokensWrite int64
	// sessionCostUSD is the sum of each call's cost priced at that call's own
	// model, the same per-call figure usage.json accumulates. A flat or unknown
	// model adds nothing. Protected by storeMu.
	sessionCostUSD float64
	// Cache waste (m7-d8): cached-prefix tokens written again on a turn call after
	// the session's first. sessionTurnCalls counts the turn calls so far (a
	// compaction summary's call is not one), sessionWasteTokens and
	// sessionWasteCalls sum the later calls that wrote cache, and sessionWasteUSD
	// prices each at its own model's write-minus-read rate; a flat or unknown
	// model adds tokens but no dollars. sessionTurnCacheTokens is the cache read
	// plus write of the turn calls only; /status shows the line only when it is
	// above zero, so a compaction summary's cache tokens alone do not show it
	// (D-m7-d8-main-only-hide). Protected by storeMu.
	sessionTurnCalls       int64
	sessionTurnCacheTokens int64
	sessionWasteTokens     int64
	sessionWasteCalls      int64
	sessionWasteUSD        float64
	// currentSessionID tracks the ID of the current session for /status display.
	// Protected by storeMu.
	currentSessionID string
	// resumed is true once ResumeLastSession has opened the last session, the value of
	// the session_start payload's `resumed` field and of Resumed. It is set once, at
	// start, and never cleared (a /new session is not resumed, and Resumed is read
	// only for the start session). Protected by storeMu.
	resumed bool
	// origin records how the live session was created (by ensureStore or
	// NewSession), so a session that holds no content (zero bytes, or only
	// model_changed and agent_changed lines) can be abandoned cleanly (see
	// abandonEmpty). Nil for a resumed session, which is never abandoned.
	// Protected by storeMu.
	origin *sessionOrigin
	// abandonMu serialises the session-file removals and index.json restores
	// (abandonEmpty, abandonEmptyLocked, discardFailedCreate), so two of them
	// cannot interleave. Lock order is storeMu, then abandonMu: Close, and
	// createSessionStore when the store open fails, take it while holding
	// storeMu, and installSession takes it before it releases storeMu and holds
	// it until the replaced session is closed and abandoned. Nothing that holds
	// abandonMu takes storeMu. Because installSession has released storeMu by
	// then, readers of the store do not wait on the old store's fsync; only a
	// Close that runs at that moment does, holding storeMu, and so do readers
	// queued behind that Close.
	abandonMu sync.Mutex
	// afterAbandonRemoveHook, when set, is called by abandonEmpty right after
	// it removes a session file, before the index restore. Tests use it to
	// observe what Close still holds at that moment; production leaves it nil.
	// It runs with abandonMu held, and also with storeMu held when Close is the
	// caller (installSession has released storeMu by then), so it must not call
	// App methods: one that takes either lock would deadlock.
	afterAbandonRemoveHook func()
	// beforeCreateSessionHook, when set, is called by createSessionStore after
	// its closed check and before it creates anything. Tests use it to start
	// Close inside that interval; production leaves it nil. It runs with
	// storeMu held, so it must not call App methods and wait for them on the
	// same goroutine: one that takes storeMu would deadlock.
	beforeCreateSessionHook func()
	// afterCreateSessionHook, when set, is called by createSessionStore after
	// the session file is created and index.json names it, before the store
	// is returned. Tests use it to start Close at that moment; production
	// leaves it nil. It runs with storeMu held. opMu is held as well when the
	// caller is NewSession, or Submit through ensureStore; StartNewSession's
	// call to ensureStore holds no opMu. So it must not call App methods and
	// wait for them on the same goroutine: one that takes either lock would
	// deadlock.
	afterCreateSessionHook func()
	// openSessionStore, when set, replaces session.New in createSessionStore.
	// Tests use it to make the open fail after CreateSession has written
	// index.json; production leaves it nil.
	openSessionStore func(path string, opts ...session.Option) (*session.Store, error)
	// afterInstallUnlockHook, when set, is called by installSession right after
	// it releases storeMu and before it closes and abandons the replaced
	// session. It runs with abandonMu and opMu held. Tests use it to start
	// Close at that moment; production leaves it nil.
	afterInstallUnlockHook func()
	// beforeInstallHook, when set, is called by NewSession after the old turn
	// has stopped and before installSession. Tests use it to hold NewSession
	// at that point so Close provably runs first; production leaves it nil.
	beforeInstallHook func()
	// beforeSubmitLockHook, when set, is called by Submit after its first refused
	// check and before it takes opMu. Tests use it to set the refused latch in that
	// window, which is how a /new that finishes between the two refuses a prompt
	// that already passed the first check; production leaves it nil.
	beforeSubmitLockHook func()
	// pending is the session NewSession has created but not yet installed
	// because it is still waiting for the old turn to stop. It lives on the
	// App, not in NewSession's locals, so Close can find and abandon it.
	// Protected by storeMu.
	pending *pendingSession
	// closed is set by Close. Once it is true createSessionStore (and so
	// ensureStore and NewSession) and ResumeLastSession open or create nothing,
	// and installSession installs nothing, so no store is opened that nobody
	// closes. Protected by storeMu.
	closed bool
	// lastEstimatedTokens and lastContextWindow track the most recent budget
	// estimates for compaction % display. Protected by storeMu.
	lastEstimatedTokens int
	lastContextWindow   int

	// touchedFiles tracks workspace-relative paths changed by successful apply_patch
	// calls in this process, in first-touched order, cleaned with path.Clean and
	// de-duplicated. It is in memory only: a resumed session starts empty, because
	// nothing here is read from or written to the session store. Protected by mu.
	touchedFiles []string
	// touchedFilesSeen maps each touched file to true for fast duplicate detection.
	// Protected by mu.
	touchedFilesSeen map[string]bool
	// diffTimeout bounds one /diff git run; zero means defaultDiffTimeout. Set
	// only before the App is used.
	diffTimeout time.Duration

	// checkpoints saves the state of the files of each patch before it is applied
	// and backs /undo (m8-d6). It is set once, by New, and the registered
	// apply_patch tool holds the same value.
	checkpoints *checkpointer

	// verify holds the state behind the verify-before-done nudge (m8-d8): how many
	// patches were applied with no command run after them, and whether the nudge
	// for that stretch was already given. It lives here, not on the Agent, because
	// an Agent is built for each prompt and this must outlive one. It is set once,
	// by New. Submit gives it to each Agent, toolExecutor.Invoke writes it, and
	// installSession, ResumeLastSession and a successful Undo reset it. It has its
	// own lock.
	verify *agent.VerifyTracker

	// touches records the files approved patches wrote in this session, for
	// git_commit (m8-d9). It is set once, by New; the registered apply_patch and
	// git_commit tools hold the same value. installSession (/new) and
	// ResumeLastSession empty it, and a successful Undo forgets the undone paths. It
	// has its own lock.
	touches *tool.TouchSet

	// commitsLive counts the git_commit calls, over every turn, whose session line
	// may still have to be written: a turn's calls are counted from the moment each
	// starts until its turn's end has queued their lines (turnCommits, m8-d9 step
	// 4d-f). Close reads it to wait longer for a turn that is still settling a
	// commit.
	commitsLive atomic.Int64
	// commitsRunning counts the git_commit calls that have begun and not yet ended
	// (turnCommits.begin and end). CommitSettling reads it: a cancel pressed while it
	// is above zero makes the turn's end wait for the call.
	commitsRunning atomic.Int64
}

// providerBuilder constructs a provider.Provider from an endpoint configuration.
type providerBuilder func(endpoint string, ep config.EndpointConfig, key, version, sessionID string, log *telemetry.Logger) (provider.Provider, error)

// New builds an App. The context hierarchy is rooted here: rootCtx outlives
// everything, a turn context is derived per turn, and cancelling a turn never
// touches the root.
func New(ws *workspace.Workspace, cfg config.Config, log *telemetry.Logger) *App {
	ctx, cancel := context.WithCancel(context.Background())
	guarded := newGuardedClient(cfg.Provider.Offline)
	a := &App{
		ws:               ws,
		cfg:              cfg,
		log:              log,
		reg:              tool.NewRegistry(),
		rootCtx:          ctx,
		rootCancel:       cancel,
		approvals:        make(map[int64]*approval),
		catalog:          model.Embedded(),
		guardedClient:    guarded,
		discovery:        model.NewDiscoveryCache(discoveryFetch(guarded)),
		loadProjectCtxFn: prompt.LoadProjectContext,
		conv:             &agent.Conversation{},
		touchedFilesSeen: make(map[string]bool),
		verify:           &agent.VerifyTracker{},
		touches:          tool.NewTouchSet(),
	}
	a.providerBuilder = a.defaultProviderBuilder
	a.patchLevel.Store(a.configuredPatchLevel())
	a.polFlags = a.configPolicyFlags()
	a.pol = a.buildPolicy(a.polFlags)
	a.modelInfo = a.lookupModel
	a.reg.Register(&tool.ReadFile{WS: ws, Config: &a.cfg})
	a.reg.Register(&tool.ListFiles{WS: ws, Config: &a.cfg})
	a.reg.Register(&tool.SearchCode{WS: ws, Config: &a.cfg})
	a.reg.Register(&tool.GitStatus{WS: ws})
	a.reg.Register(&tool.GitDiff{WS: ws})
	a.checkpoints = newCheckpointer(a)
	a.reg.Register(&tool.ApplyPatch{WS: ws, Approver: &approvalAdapter{app: a}, Checkpoints: a.checkpoints, Touches: a.touches})
	a.reg.Register(&tool.RunCommand{WS: ws, Config: &a.cfg, Policy: appCommandPolicy{app: a}, Approver: &approvalAdapter{app: a}, ProgressSink: nil})
	// git_commit is registered whether or not the workspace is a repository, like
	// git_status: a non-repository gets the tool's own refusal. It never appears in a
	// read-only profile (agent.readOnlyAllows) and a shadow run refuses it.
	a.reg.Register(&tool.GitCommit{WS: ws, Approver: &approvalAdapter{app: a}, Set: a.touches, Identity: a.commitIdentity})
	// The hook host exists only when a hook is configured; the list is the one the
	// loader resolved (config.ResolveHooks), fixed for the run.
	if len(cfg.Hooks) > 0 {
		a.hooks = newHookHost(a, cfg.Hooks)
	}
	return a
}

// commitIdentity is GitCommit.Identity: the current session's id and the main
// model as "endpoint/model", for the two trailers of a commit. ok is false when
// either is empty, so the tool refuses and a trailer is never blank. The session id
// and the endpoint are read under separate holds of their locks, never nested.
func (a *App) commitIdentity() (sessionID, model string, ok bool) {
	a.storeMu.Lock()
	sessionID = a.currentSessionID
	a.storeMu.Unlock()
	epName, ep, found := a.mainEndpointConfig()
	if !found || sessionID == "" || epName == "" || ep.Model == "" {
		return "", "", false
	}
	return sessionID, epName + "/" + ep.Model, true
}

// limits returns the fifteen effective limits from the App's config, with any
// unset value (a Config not built by config.Load or config.Defaults) read as its
// built-in default. It reads a.cfg, which is never written after New, except that
// SetShadow clears cfg.Hooks before the first turn.
func (a *App) limits() config.Limits { return a.cfg.Limits().WithDefaults() }

// compactionLimits returns the two compaction turn counts the session package
// plans with, from the compaction.* keys.
func (a *App) compactionLimits() session.CompactionLimits {
	l := a.limits()
	return session.CompactionLimits{KeepRecentTurns: l.CompactionKeepRecentTurns, MinTurns: l.CompactionMinTurns}
}

// turnLimits returns the agent.* keys as the agent package's TurnLimits.
func (a *App) turnLimits() *agent.TurnLimits {
	l := a.limits()
	return &agent.TurnLimits{
		MaxToolRounds:      l.MaxToolRounds,
		UnknownToolRetries: l.UnknownToolRetries,
		LoopThreshold:      l.LoopThreshold,
	}
}

// SetCatalog replaces the model catalog the App reads. A nil catalog is ignored
// and the current one stays, so a caller that failed to build one cannot leave
// the App without a table.
//
// The write to a.catalog takes no lock. The caller must not call SetCatalog
// after any goroutine that reads the catalog has started. App methods read it
// through a.catalog, and newProviderModel passes it to each providerModel it
// builds. main calls SetCatalog straight after New, before p.Run.
func (a *App) SetCatalog(c *model.Catalog) {
	if c == nil {
		return
	}
	a.catalog = c
}

// Registry exposes the tool registry. Used by main's start-up log (the tool
// names) and by tests; the TUI never sees it. `kirsch doctor` does not use it:
// it builds a zero-value tool.SearchCode for its backend line (internal/doctor,
// backendResult).
func (a *App) Registry() *tool.Registry { return a.reg }

// Grants returns the list of active session-scoped command grants.
// Each grant is a space-separated command prefix.
func (a *App) Grants() []string { return a.policy().Grants() }

// ClearGrants removes all active session-scoped command grants and records the
// clear in the session log so a resumed session does not restore them.
func (a *App) ClearGrants() {
	a.policy().ClearGrants()

	a.storeMu.Lock()
	store := a.store
	a.storeMu.Unlock()
	// A nil store means no session file is open, so no grant has been recorded
	// in this session and there is nothing to revoke on disk. ensureStore is
	// deliberately not called: a clear must not create a session file.
	if store != nil {
		store.RecordScopesCleared()
		// RecordScopesCleared only queues the line. Flush it now so a kill
		// before the next ticker flush cannot lose the clear, which would let
		// a resumed session restore the grants the user revoked. A failure is
		// reported to the TUI the way turn completion reports one.
		a.flushStore(a.currentGen(), store)
	}
}

// GetTouchedFiles returns the list of workspace-relative paths changed by
// successful apply_patch calls in this session. The list is ordered and
// de-duplicated.
func (a *App) GetTouchedFiles() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Return a copy to prevent external mutation.
	result := make([]string, len(a.touchedFiles))
	copy(result, a.touchedFiles)
	return result
}

// addTouchedFile records a path as touched by apply_patch. The path is
// normalised with path.Clean first, so "./a.go", "a.go" and "sub/../a.go" are
// one entry. An empty path is ignored. A path already recorded is not added
// again. The caller must hold mu.
func (a *App) addTouchedFile(p string) {
	if p == "" {
		return
	}
	p = path.Clean(p)
	if !a.touchedFilesSeen[p] {
		a.touchedFilesSeen[p] = true
		a.touchedFiles = append(a.touchedFiles, p)
	}
}

// recordTouchedFilesFromDiff parses the apply_patch input and records the
// target path of every file change, plus the source path of a rename (which no
// longer exists in the tree but was touched). Both parses repeat what the tool
// already did, so a failure here means the input shape and the tool's parse
// have diverged; it is logged and nothing is recorded.
func (a *App) recordTouchedFilesFromDiff(raw json.RawMessage) {
	var in struct {
		Diff string `json:"diff"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		a.log.Warn("touched files: apply_patch input not decodable", "err", err.Error())
		return
	}

	changes, err := patch.Parse([]byte(in.Diff))
	if err != nil {
		a.log.Warn("touched files: apply_patch diff not parseable", "err", err.Error())
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	for _, change := range changes {
		a.addTouchedFile(change.Path)
		if change.OldPath != "" {
			a.addTouchedFile(change.OldPath)
		}
	}
}

// defaultDiffTimeout bounds the /diff git invocation when a.diffTimeout is unset.
const defaultDiffTimeout = 10 * time.Second

// GetDiff returns the unstaged working tree diff for /diff. It runs git with
// the same arguments as the git_diff tool (tool.DiffArgs), bounded by a
// timeout, and applies the tool's MaxDiffBytes cap before sanitising.
//
// A clean tree returns no Lines and no Err; the TUI turns that into a notice.
// Added and Removed count the whole git output, not the capped part, so the
// modal header reflects the real change size.
//
// The call blocks for as long as git runs; callers on the Bubble Tea Update
// goroutine must run it inside a tea.Cmd.
func (a *App) GetDiff() tui.DiffResult {
	if !a.ws.IsGit {
		return tui.DiffResult{Err: "not a Git repository"}
	}

	timeout := a.diffTimeout
	if timeout <= 0 {
		timeout = defaultDiffTimeout
	}
	ctx, cancel := context.WithTimeout(a.rootCtx, timeout)
	defer cancel()

	out, err := tool.RunGit(ctx, a.ws.Root, tool.DiffArgs(false, "")...)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return tui.DiffResult{Err: fmt.Sprintf("git diff timed out after %s", timeout)}
		}
		return tui.DiffResult{Err: fmt.Sprintf("git diff failed: %v", err)}
	}
	if out == "" {
		return tui.DiffResult{}
	}

	added, removed := countDiffLines(out)
	content, truncated := tool.Truncate(out, tool.MaxDiffBytes)
	// Sanitise for safe rendering (ui-spec §7.1); drop the final newline so the
	// modal has no blank last row.
	lines := tui.SanitizeLines(strings.TrimSuffix(content, "\n"))

	return tui.DiffResult{
		Lines:     lines,
		Added:     added,
		Removed:   removed,
		Truncated: truncated,
		CapBytes:  tool.MaxDiffBytes,
	}
}

// countDiffLines counts added and removed lines in unified git diff output. A
// file section starts at a "diff --git " line; everything up to its first "@@"
// is header (including the "--- " and "+++ " file lines) and is not counted.
// After the first "@@" every line starting "+" or "-" is content, so an added
// line whose text starts with "++" ("+++x") is counted as one addition.
func countDiffLines(out string) (added, removed int) {
	inHeader := true
	for len(out) > 0 {
		line := out
		if i := strings.IndexByte(out, '\n'); i >= 0 {
			line, out = out[:i], out[i+1:]
		} else {
			out = ""
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			inHeader = true
		case inHeader:
			if strings.HasPrefix(line, "@@") {
				inHeader = false
			}
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}
	return added, removed
}

// Attach connects the Bubble Tea program. Results reach the TUI only through
// program.Send — architecture.md §3 rule 4, since TUI state may be mutated
// only inside Update. It does so through the TUI's event.Frontend
// (tui.NewFrontend).
//
// A nil p leaves the App with no frontend, as before: messages are dropped.
// Attach panics after SetHeadless: it has no error return, and replacing the
// headless frontend would leave the approval decider and the strict policy set
// against a TUI, so approvals would be answered with no card shown.
func (a *App) Attach(p *tea.Program) {
	if a.hfe != nil {
		panic("app: Attach called after SetHeadless: a headless App has no TUI to attach")
	}
	if p == nil {
		a.fe = nil
		return
	}
	a.fe = tui.NewFrontend(p)
}

// SetSessionID sets the per-invocation session identifier required by the
// opencode endpoint. Called once from cmd/kirsch/main.go before the first turn.
func (a *App) SetSessionID(id string) { a.sessionID = id }

// SetVersion sets the Kirsch version used in the provider User-Agent.
func (a *App) SetVersion(v string) { a.version = v }

// ConcurrentInstance reports whether another instance holds the workspace lock.
func (a *App) ConcurrentInstance() bool {
	return a.concurrentInstance
}

// SetConcurrentInstance sets the concurrent instance flag and disables session grants.
// This is provided for tests in packages that cannot access unexported fields and must
// not be used from production code.
func (a *App) SetConcurrentInstance(concurrent bool) {
	a.concurrentInstance = concurrent
	a.sessionGrantsDisabled = concurrent
}

// StartSession assembles the system prompt once per session and stores the
// chosen project-context file and size for /status. It is called from
// cmd/kirsch/main.go after the TUI is attached; subsequent turns reuse the
// cached prompt rather than re-reading the project context. kirsch-plan.md §6.2.
func (a *App) StartSession(getenv func(string) string) {
	a.promptMu.Lock()
	defer a.promptMu.Unlock()
	if a.promptLoaded {
		return
	}
	a.loadAndStoreSessionPrompt(getenv)
}

// promptBlocks returns the two system blocks under promptMu: the static block,
// and the dynamic block followed by the active agent profile's section when
// there is one. The section is added here, on every read, and never stored in
// systemDynamic, so a switch of profile replaces it instead of adding a second
// and none leaves only the base prompt. It goes in the dynamic block because it
// differs per profile: in the static block a switch would change the static
// block's bytes, which are otherwise identical in every repository. This keeps
// the system bytes stable; it does not by itself keep the whole cache prefix
// stable, because the tool definitions (the profile's tool list and
// tools.max_command_timeout_seconds) come before the system text in the prefix.
//
// The hook-provided context block (milestone 8.5, D5) is added the same way, on
// every read, from the host's state and not stored in systemDynamic, so a /new
// that re-runs loadAndStoreSessionPrompt neither drops nor duplicates it. It goes
// after the project context (which is part of systemDynamic) and before the agent
// profile's section, in the dynamic block only: the static block's bytes are the
// same with and without hooks. With no hook context nothing is added.
func (a *App) promptBlocks() (static, dynamic string) {
	a.promptMu.Lock()
	static, dynamic = a.systemStatic, a.systemDynamic
	a.promptMu.Unlock()
	if block := a.hooks.contextBlock(); block != "" {
		dynamic = strings.TrimRight(dynamic, "\n") + "\n\n" + block
	}
	if p, ok := a.activeProfile(); ok {
		dynamic = strings.TrimRight(dynamic, "\n") + "\n\n" + p.PromptSection()
	}
	return static, dynamic
}

// promptState returns the whole session system prompt as one string, the two
// blocks of promptBlocks joined by a blank line. The token estimate reads it so
// that both blocks count.
func (a *App) promptState() string {
	static, dynamic := a.promptBlocks()
	if dynamic == "" {
		return static
	}
	return static + "\n\n" + dynamic
}

// contextState returns the loaded project-context file and its size under
// promptMu, for /status.
func (a *App) contextState() (string, int) {
	a.promptMu.Lock()
	defer a.promptMu.Unlock()
	return a.contextFile, a.contextSize
}

// loadAndStoreSessionPrompt reads the project context, assembles the system
// prompt and marks it loaded. The caller must hold promptMu.
func (a *App) loadAndStoreSessionPrompt(getenv func(string) string) {
	content, chosen, size, warnings, err := a.loadProjectCtxFn(
		a.cfg.Context.ProjectFiles,
		a.cfg.Context.MaxProjectContextBytes,
		a.ws,
	)
	for _, w := range warnings {
		a.log.Warn("project context", "warning", w)
	}
	if err != nil {
		a.log.Error("project context", "error", err)
	}

	env := prompt.Env{
		WorkspaceRoot: a.ws.Root,
		ProjectType:   projectTypeName(a.ws.Types()),
		Branch:        a.ws.Branch(),
		Dirty:         a.ws.IsDirty(),
		OS:            runtime.GOOS,
		HasRG:         a.hasRG(),
	}

	a.systemStatic = prompt.Static()
	a.systemDynamic = prompt.Dynamic(env, content)
	a.contextFile = chosen
	a.contextSize = size
	a.promptLoaded = true
}

// AcquireLock attempts to acquire an advisory flock on the workspace's session
// directory. If another instance holds the lock, it sets concurrentInstance to true
// (which skips resume and disables session grants), sends a status warning, and logs
// the event. Other errors are logged but do not block startup: the lock is advisory
// and a real error should not prevent the instance from running.
//
// Every patch asks, whatever the patch level, until this instance holds the lock
// (patch_level.go, effectivePatchLevel): before AcquireLock has run, when the lock
// is held elsewhere and when it could not be taken at all. The status bar is
// sent the level now in force, since it was first built before the lock was tried.
func (a *App) AcquireLock() error {
	root, err := a.stateRoot()
	if err != nil {
		// Log but do not block on state root errors. The lock is best-effort.
		a.log.Debug("lock state root error", "error", err)
		a.lockUnavailable = true
		a.sendPatchLevelChanged()
		return nil
	}

	lock, err := session.Acquire(root, a.ws.CanonicalRoot)
	if err == nil {
		a.lock = lock
		a.lockHeld.Store(true)
		// The status bar was built at ask, the level in force before the lock was
		// held; tell it the level now in force. At ask nothing changes.
		if a.patchLevel.Load() != policy.PatchAsk {
			a.sendPatchLevelChanged()
		}
		return nil
	}

	// Check if the lock is held by another instance.
	if errors.Is(err, session.ErrLockHeld) {
		a.log.Debug("lock held by another instance")
		a.concurrentInstance = true
		a.sessionGrantsDisabled = true
		a.SendStatusWarning("another Kirsch is running here")
		a.sendPatchLevelChanged()
		return nil
	}

	// Real error: log at Warn level and send a status warning so the user knows
	// the single-instance guard is off. The lock is advisory and best-effort, but
	// without it nothing says no other Kirsch is writing here, so patches ask.
	a.log.Warn("lock unavailable — single-instance guard off", "error", err)
	a.lockUnavailable = true
	a.SendStatusWarning("lock unavailable — single-instance guard off")
	a.sendPatchLevelChanged()
	return nil
}

// Close cancels everything and waits, briefly, for in-flight tools. It then
// closes the session store and abandons (see abandonEmpty) a session created
// by this process that holds no content (a zero-byte file, or one holding only
// model_changed and agent_changed lines), and a /new session still waiting to be installed. It
// releases the workspace lock after those files are gone. Setting closed and
// the abandon steps run under storeMu, which
// NewSession and ensureStore also hold while they create a session file, so no
// file they create can appear between those steps and the lock release. If
// installSession is still closing and abandoning the session that /new
// replaced, Close's abandonEmpty waits on abandonMu until that file is gone,
// so the lock release comes after that removal too.
//
// The wait is bounded on purpose. The agent answers a cancelled tool call and
// returns without waiting for the call's goroutine, so a tool that is slow to
// stop (a command in its group-kill grace, a hook in its own) must not be able
// to hold the quit. Shutdown paths must not be able to hang: a straggler
// goroutine is a smaller problem than a program that will not exit. It would
// not block in program.Send: once p.Run has returned, Program.Send returns at
// once (it selects on the program's context). The one exception is a git_commit
// call still settling when the 2 second grace runs out: Close then waits up to
// commitCloseGrace more for the turns, so the session line of a commit that was
// made is written before the store closes (m8-d9 step 4d-f). That wait is bounded
// by the tool's own limits.
//
// After the wait Close calls WaitHookRuns(hookKillGrace), so a hook a straggler
// goroutine started, which inFlight does not count, is dead and its record queued
// before the store closes below.
//
// Before anything else Close clears lockHeld, so from that moment no patch is
// auto-approved by the patch level (lockForcesAsk), even by a straggler still
// running when the lock is released below; such a straggler falls through to an
// approval card, which the cancelled root context answers as cancelled.
//
// On a headless App, CloseFrontend must run first: the root context's
// cancellation makes the outbox discard what is still queued. If it has not run,
// Close logs a warning and sets the outbox's closing flag itself, so nothing
// enqueued after the cancel is left blocked or added to the drain's WaitGroup. It
// does not close the frontend: the flush would be of discarded lines.
//
// Close is CloseHurry with a context that is never done: the commit wait always
// runs its course. The TUI's quit uses it.
func (a *App) Close() {
	a.CloseHurry(context.Background())
}

// CloseHurry is Close, with one difference: the extra wait for a settling git_commit
// call (commitCloseGrace) ends as soon as hurry is done, and is skipped when hurry is
// done already. The 2 second grace, the hook wait and every later step run as in
// Close. `kirsch run` passes its second-signal context, so a second signal still cuts
// the shutdown short (review 5d-f W2). What that costs: a commit made by the call
// that was cut off is in the history, but its session line is not written. hurry
// must not be nil.
func (a *App) CloseHurry(hurry context.Context) {
	// A restore under way finishes first: a restore cut partway leaves the tree
	// half undone, which is worse than a wait bounded by undoTimeout. Done before
	// anything below changes, so the restore still holds the workspace lock.
	a.waitUndo()
	a.lockHeld.Store(false)
	if a.headless.Load() && !a.cfStarted.Load() {
		a.log.Warn("App.Close before CloseFrontend: queued events are discarded")
		a.out.mu.Lock()
		a.out.closing = true
		a.out.mu.Unlock()
	}
	a.rootCancel()

	done := make(chan struct{})
	go func() {
		a.inFlight.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(closeGrace):
		// A git_commit call that may have made a commit is still settling, and its
		// session line is written by its turn's end (commit_record.go). Closing the
		// store now would lose the record of a commit that is in the history, so wait
		// for the turn a while longer; with no such call the grace stays 2 seconds.
		// A hurry (a second signal in `kirsch run`) ends or skips that wait.
		if a.commitsLive.Load() > 0 && hurry.Err() == nil {
			select {
			case <-done:
			case <-time.After(commitCloseGrace):
			case <-hurry.Done():
			}
		}
	}
	// The root is cancelled, so every hook is being killed. Wait for the runs and
	// their records to be handed to the store before it is closed (a no-op with no
	// hook configured).
	a.hooks.waitRuns(hookKillGrace)

	a.storeMu.Lock()
	a.closed = true
	// C51: a /new session still waiting to be installed, then the live one,
	// are abandoned if they hold no content (zero bytes, or only model_changed
	// and agent_changed lines; see abandonEmpty). The pending one goes first so index.json is
	// walked back through the chain in order. A session without an origin (a
	// resumed one) is never abandoned.
	if p := a.pending; p != nil {
		a.pending = nil
		_ = p.store.Close()
		a.abandonEmpty(p.layout, p.origin)
	}
	if a.store != nil {
		_ = a.store.Close()
		a.abandonEmpty(a.layout, a.origin)
		a.store = nil
		a.origin = nil
	}
	a.storeMu.Unlock()

	// The lock is released only now, after the abandon steps above. While it
	// is held no other Kirsch can start in this workspace, resume the session
	// being deleted and then lose its events to an unlinked file.
	if a.lock != nil {
		_ = a.lock.Release()
		a.lock = nil
	}

	// Drop the keep-alive connections of the offline client's pool (nil with
	// offline off, where the adapters' own clients are not ours to close).
	if a.guardedClient != nil {
		a.guardedClient.CloseIdleConnections()
	}

	_ = a.log.Close()
}

// CancelRoot cancels the root context and does nothing else: it does not close
// the session store, release the workspace lock, set the outbox's closing flag or
// touch the frontend. It is the cancel-only seam that milestone-8.5-hooks.md D12
// request A4 asks for, so the headless driver can cut off a turn that ignored
// CancelTurn and still send the session_end hook's record and session_ended
// before CloseFrontend and Close. Work derived from the root context stops; lines
// still queued in a headless outbox are discarded and counted, as Close's cancel
// does. It is idempotent and safe from any goroutine. Close must still be called.
func (a *App) CancelRoot() {
	a.rootCancel()
}

// RootContext returns the app's root context. It is never nil, it outlives every
// turn, and Close (or CancelRoot) cancels it. The start and exit code in
// cmd/kirsch derives from it the context its signal handling wraps around a hook
// call (milestone 8.5, D6).
func (a *App) RootContext() context.Context {
	return a.rootCtx
}

// closeGrace bounds how long Close waits for in-flight tools.
const closeGrace = 2 * time.Second

// commitCloseGrace is how much longer Close waits, after closeGrace, while a
// git_commit call is still settling (m8-d9 step 4d-f). It covers a cancelled git
// commit's kill delay (5 seconds), the post-check's shared budget (10 seconds) and
// one more kill delay for a post-check read cut off at that budget. A call that
// takes longer, which needs a git that hangs, loses its session line.
const commitCloseGrace = 20 * time.Second

// stateRoot returns the session layout root derived from cfg.Session.StorageDir
// by session.StateRoot. The default StorageDir is ~/.local/share/kirsch/sessions
// and Layout expects the parent of the sessions directory, which StateRoot
// gives. A leading "~" is expanded with os.UserHomeDir there, so tests that
// pass config.Defaults() unexpanded still get a usable path.
func (a *App) stateRoot() (string, error) {
	return session.StateRoot(a.cfg.Session.StorageDir)
}

// ensureStore lazily creates the session store and layout for this App.
//
// The store is reused across turns and closed in App.Close. Errors opening or
// creating the session file are returned to the caller so Submit can surface
// them as a turn error.
func (a *App) ensureStore() (*session.Store, *session.Layout, error) {
	a.storeMu.Lock()
	defer a.storeMu.Unlock()

	if a.store != nil {
		return a.store, a.layout, nil
	}

	// createSessionStore returns errAppClosing once Close has run.
	store, layout, sessionID, origin, err := a.createSessionStore()
	if err != nil {
		return nil, nil, err
	}

	a.store = store
	a.layout = layout
	a.origin = origin
	a.currentSessionID = sessionID
	a.recordMainChoice(store)
	a.recordAgentChoice(store)
	a.recordWorktree(store)
	// Reset token totals for the new session
	a.sessionTokensIn = 0
	a.sessionTokensOut = 0
	a.sessionTokensRead = 0
	a.sessionTokensWrite = 0
	a.sessionCostUSD = 0
	a.resetCacheWasteLocked()
	return store, layout, nil
}

// StartNewSession creates a fresh session store for the current workspace.
// It is safe to call before the first turn; subsequent calls are no-ops.
func (a *App) StartNewSession() error {
	_, _, err := a.ensureStore()
	return err
}

// sessionOrigin records what index.json held for the workspace just before a
// session was created, so abandoning that session can put it back.
type sessionOrigin struct {
	// id and path name the session file the origin belongs to.
	id, path string
	// prevID and prevAt are the workspace's index entry before the session was
	// created; hadPrev is false when the workspace had none.
	prevID  string
	prevAt  time.Time
	hadPrev bool
	// supersedes is the origin of the session this one replaced via /new, or
	// nil. It lets restorePoint walk past a superseded session whose file has
	// been removed, or is kept but holds no turn, to the entry before it.
	supersedes *sessionOrigin
}

// pendingSession is a session store NewSession has created and is holding
// while it waits for the old turn to stop.
type pendingSession struct {
	store  *session.Store
	layout *session.Layout
	origin *sessionOrigin
}

// errAppClosing is returned by NewSession, ensureStore (and so StartNewSession)
// and ResumeLastSession once Close has run, and by NewSession when Close runs
// while its new session waits to be installed.
var errAppClosing = errors.New("app is closing")

// randomSessionID returns the provider session id: 16 random bytes as 32 hex
// characters, the same format cmd/kirsch/main.go's newSessionID produces. If
// the random source fails it falls back to the pid, as that function does.
func randomSessionID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", os.Getpid())
	}
	return hex.EncodeToString(b)
}

// abandonEmpty removes a session file that holds no content and, when
// index.json still points at it, puts the workspace's index entry back to what
// it was before the session was created (see restorePoint). When the workspace
// had no entry before, the entry is deleted. A file holds no content when it is
// zero bytes or when every line in it is a model_changed, an agent_changed or a
// worktree event (session.HoldsOnlyChoices): a session opened under a
// main-endpoint override, an agent profile or a worktree writes those lines
// first, and with nothing after them there is nothing to resume. A file that
// holds hook_ran or read_only lines and no turn (session.HoldsNoTurns) is kept, as the audit record of what
// a hook did, but index.json is still put back as for a removed file, so resume
// opens the last session that holds turns. The store must already be closed so
// its buffer is flushed. A nil origin (a resumed session), a missing file, an
// unreadable file or a file with any other event is left alone. Errors are
// ignored: this is best-effort tidying on a path (quit, /new) that must not
// fail or hang.
func (a *App) abandonEmpty(layout *session.Layout, origin *sessionOrigin) {
	a.abandonMu.Lock()
	defer a.abandonMu.Unlock()
	a.abandonEmptyLocked(layout, origin)
}

// abandonEmptyLocked is abandonEmpty for a caller that already holds
// abandonMu (installSession, which takes it before releasing storeMu).
func (a *App) abandonEmptyLocked(layout *session.Layout, origin *sessionOrigin) {
	if origin == nil || layout == nil {
		return
	}
	info, err := os.Stat(origin.path)
	if err != nil {
		return
	}
	if info.Size() != 0 {
		onlyChoices, err := session.HoldsOnlyChoices(origin.path)
		if err != nil {
			return
		}
		if !onlyChoices {
			// A file with hook lines and no turns is the audit record of what a
			// hook did, so it stays on disk; index.json still goes back to the
			// last session that holds turns (plan D9, H21). Any other file holds
			// a turn and both are left alone.
			noTurns, err := session.HoldsNoTurns(origin.path)
			if err == nil && noTurns {
				restoreIndexLocked(layout, origin)
			}
			return
		}
	}
	if err := os.Remove(origin.path); err != nil {
		return
	}
	if h := a.afterAbandonRemoveHook; h != nil {
		h()
	}
	restoreIndexLocked(layout, origin)
}

// restoreIndexLocked puts the workspace's index.json entry back to what it was
// before origin's session was created (see restorePoint), or deletes it when
// there is nothing valid to restore. It does nothing when the entry no longer
// names origin's session. Errors are ignored, as in abandonEmpty. The caller
// holds abandonMu.
func restoreIndexLocked(layout *session.Layout, origin *sessionOrigin) {
	idx, err := session.ReadIndex(layout.Root)
	if err != nil {
		return
	}
	entry, ok := idx.Sessions[layout.Workspace]
	if !ok || entry.LastSessionID != origin.id {
		return // index already moved on (a later session replaced this one)
	}
	prevID, prevAt, hadPrev := restorePoint(layout, origin)
	if hadPrev {
		idx.Set(layout.Workspace, prevID, prevAt)
	} else {
		delete(idx.Sessions, layout.Workspace)
	}
	_ = session.WriteIndex(layout.Root, idx)
}

// restorePoint returns the index entry to put back when origin's session is
// abandoned: origin's own previous entry, unless that entry names a session
// that held no content, which /new replaced and abandonEmpty has since
// removed, in which case the entry before that one, and so on. A superseded
// session whose file is kept but holds no turn (session.HoldsNoTurns, a file
// with only hook lines) is stepped over the same way, so resume never opens it.
// If the entry that results names a session file that no longer exists (another
// instance abandoned it), there is nothing valid to restore and had is false, so
// the caller deletes the entry rather than leave index.json pointing at a
// missing file. The caller holds abandonMu, so a removal is not half done while
// this looks at the files.
func restorePoint(layout *session.Layout, origin *sessionOrigin) (id string, at time.Time, had bool) {
	id, at, had = origin.prevID, origin.prevAt, origin.hadPrev
	for s := origin.supersedes; s != nil && had && id == s.id; s = s.supersedes {
		if _, err := os.Stat(s.path); !errors.Is(err, fs.ErrNotExist) {
			// On disk. It is a valid restore point unless it holds no turn (a
			// kept hook-only file); an unreadable file is treated as valid.
			if noTurns, err := session.HoldsNoTurns(s.path); err != nil || !noTurns {
				break
			}
		}
		id, at, had = s.prevID, s.prevAt, s.hadPrev
	}
	if had {
		target := session.SessionPath(layout.Root, layout.Workspace, id)
		if _, err := os.Stat(target); errors.Is(err, fs.ErrNotExist) {
			return "", time.Time{}, false
		}
	}
	return id, at, had
}

// createSessionStore creates a session file under the state root and opens a
// store on it. It touches no App state, so a failure leaves the App as it
// was. The returned origin records the workspace's previous index entry for
// abandonEmpty. Both callers, ensureStore and NewSession, hold storeMu while
// it runs.
//
// It returns errAppClosing, creating nothing, once Close has run. The check
// sits here, in the same storeMu hold as the creation, so that both callers
// get it and Close (which sets closed under storeMu) cannot run between the
// check and the creation and release the workspace lock first.
//
// If opening the store fails after CreateSession has pointed index.json at the
// new id, the half-made session is discarded (see discardFailedCreate), so the
// next start does not resume a session that was never opened.
func (a *App) createSessionStore() (*session.Store, *session.Layout, string, *sessionOrigin, error) {
	// Close has already run: a store created now would never be closed.
	if a.closed {
		return nil, nil, "", nil, errAppClosing
	}
	if h := a.beforeCreateSessionHook; h != nil {
		h()
	}

	root, err := a.stateRoot()
	if err != nil {
		return nil, nil, "", nil, err
	}

	layout, err := session.NewLayout(root, a.ws.CanonicalRoot)
	if err != nil {
		return nil, nil, "", nil, fmt.Errorf("create session layout: %w", err)
	}

	// Read the entry CreateSession is about to overwrite. A read failure just
	// means a later abandon cannot restore it.
	prevID, prevAt, hadPrev, _ := layout.LastSession()

	path, sessionID, err := layout.CreateSession(time.Now().UTC())
	if err != nil {
		return nil, nil, "", nil, fmt.Errorf("create session file: %w", err)
	}

	origin := &sessionOrigin{id: sessionID, path: path, prevID: prevID, prevAt: prevAt, hadPrev: hadPrev}
	open := session.New
	if a.openSessionStore != nil {
		open = a.openSessionStore
	}
	store, err := open(
		path,
		session.WithOnError(func(err error) {
			a.log.Debug("session store error", "error", err)
		}),
	)
	if err != nil {
		a.discardFailedCreate(layout, origin)
		return nil, nil, "", nil, fmt.Errorf("open session store: %w", err)
	}
	if h := a.afterCreateSessionHook; h != nil {
		h()
	}
	return store, layout, sessionID, origin, nil
}

// discardFailedCreate undoes a CreateSession whose store could not be opened:
// it removes the session file if it exists and is empty, then puts index.json
// back as restoreIndexLocked does. The index is restored even when there is no
// file, because CreateSession writes index.json before any file exists and an
// entry naming a missing file makes the next start fail. A non-empty file is
// left on disk. The caller holds storeMu; this takes abandonMu (storeMu, then
// abandonMu, as everywhere).
func (a *App) discardFailedCreate(layout *session.Layout, origin *sessionOrigin) {
	a.abandonMu.Lock()
	defer a.abandonMu.Unlock()
	if info, err := os.Stat(origin.path); err == nil && info.Size() == 0 {
		_ = os.Remove(origin.path)
	}
	restoreIndexLocked(layout, origin)
}

// NewSession abandons the current session and starts a fresh one. It blocks
// until the in-flight turn has stopped, so the TUI calls it from a tea.Cmd and
// never from Update.
//
// The new session store is created first. If that fails, NewSession returns
// the error and the App is unchanged: the running turn is not cancelled and
// the conversation, store, totals, grants and prompt are as they were. Once
// the store exists, NewSession:
//   - cancels the in-flight turn and waits for its goroutines to finish;
//   - installs the new store, session ID and an empty conversation, zeroes the
//     token totals and budget estimates, and closes the old store (see
//     installSession);
//   - clears touched files and session grants and resets the turn counter;
//   - rotates the provider session id to a fresh one;
//   - re-reads the project context and rebuilds the system prompt.
//
// The new session file and its index.json entry are written up front. If the
// process quits while the file holds no content (during the wait, or after /new
// with nothing sent; a file with only model_changed and agent_changed lines holds none), Close
// removes the file and puts index.json back to the entry it replaced
// (abandonEmpty). A session holding no content that /new replaces is removed
// the same way. A resumed session is never removed. If Close has already run,
// NewSession returns errAppClosing (from createSessionStore) before creating
// anything. If Close runs while NewSession waits for the old turn, it abandons
// the parked session and NewSession returns errAppClosing, installing nothing.
//
// With hooks configured it also, in this order (milestone 8.5, D3): refuses with
// errAppClosing, before creating anything, once a quit has begun, and with the
// *RefusedError once the refused-session latch is set (no hook runs and no file is
// made either way); opens the message window, so what hooks say while it runs
// reaches the TUI with TakeNewSessionMessages, after the TUI's reset; after the old
// turn has stopped, ends the old session's tool-side hooks (bounded) and fires its
// session_end with reason `new`; returns errAppClosing, installing nothing, if a
// quit arrived meanwhile; gives the new session its own hook record once it is
// installed, with a `read_only` line and the read-only notice when the read-only
// latch is set; and fires its session_start hooks (resumed false), whose context
// replaces the old session's and whose deny entries add to the process's. If a
// `block` session_start hook fails and no quit has begun, the app refuses the new
// session by itself: NewSession returns the *RefusedError (errors.Is
// ErrSessionRefused) and from then on Submit, RunTurn, ManualCompact and every tool
// call are refused (D7). The new session is installed by then, so the returned
// error is not "nothing changed": the caller is to end the process.
//
// The advisory lock is not released; this process keeps holding it.
// NewSession holds opMu throughout, so Submit and ManualCompact cannot start
// work between the Wait and the swap. It holds storeMu from the closed check
// (in createSessionStore) until the new session is parked; Close takes storeMu
// too, so it cannot run in between and release the lock while the new file
// exists unparked.
func (a *App) NewSession(getenv func(string) string) error {
	// A headless App never starts a new session. NewSession is the only caller of
	// bumpGeneration, which takes genMu for writing, and a headless Send that waits
	// on a slow consumer holds genMu for reading: allowing it would make every
	// later delivery wait behind the writer for as long as the consumer stalls. It
	// is the first statement, so it takes no lock and creates no file.
	if a.headless.Load() {
		return ErrHeadlessNewSession
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()

	// Hooks, step 1 (D3, /new): once a quit has begun, refuse before anything is
	// created or run; otherwise open the window that buffers the hook messages this
	// call produces, which endNew closes on every path out (nil host: no-ops).
	if err := a.hooks.beginNew(); err != nil {
		return err
	}
	defer a.hooks.endNew()

	// The closed check and the file creation (both in createSessionStore) and
	// the parking below run under one storeMu hold. Close sets closed, abandons
	// pending and live sessions under storeMu, and releases the workspace lock
	// only after that. So Close either runs that section wholly before this one
	// (closed is seen, no file is made) or wholly after it (Close finds the new
	// session, parked or by then installed, and abandons it if it still holds
	// no content, while it still holds the lock). So a file this creates that
	// holds no content (zero bytes, or only model_changed and agent_changed
	// lines) is never on disk once Close has released the lock. storeMu is held only for the file
	// I/O here, as ensureStore holds it, never across the turn wait below.
	a.storeMu.Lock()
	store, layout, sessionID, origin, err := a.createSessionStore()
	if err != nil {
		// errAppClosing (Close has run) or a create failure; either way
		// nothing was parked and storeMu must not stay held.
		a.storeMu.Unlock()
		return err
	}
	// Park the new session where Close can see it: if the process quits while
	// we wait below, Close abandons it instead of leaving a file that holds no
	// content (zero bytes, or only model_changed and agent_changed lines) with
	// index.json pointing at it (C51).
	a.pending = &pendingSession{store: store, layout: layout, origin: origin}
	a.storeMu.Unlock()

	// Cancel any in-flight turn and wait for its goroutines to finish. The
	// turn goroutines hold the old store; after Wait none of them can write.
	a.CancelTurn()
	a.inFlight.Wait()

	// Hooks, steps 3 to 5 (D3, /new): end the old session's tool-side hooks, give up
	// if a quit arrived meanwhile (the parked file is Close's to abandon), and fire
	// the old session's session_end with reason `new`, reading its turn count and
	// cost now, before installSession resets them. The old session's lines are all
	// written, and it is sealed, before its store is closed below.
	if err := a.hooks.endOldSession(a.currentHookSession()); err != nil {
		return err
	}
	if h := a.beforeInstallHook; h != nil {
		h()
	}

	levelBefore := a.patchLevel.Load()
	if err := a.installSession(store, layout, sessionID, origin); err != nil {
		return err
	}
	// Step 6: the new session gets its own hook record and its session_start hooks
	// run, under newCtx and with resumed false, before anything else runs in it. The
	// context and deny entries they return replace the old session's context and add
	// to its deny entries. When the read-only latch is set a `read_only` line goes
	// into the new file first; a `block` hook that fails refuses the session
	// (*RefusedError), a `warn` one is one warning line. A quit that cancelled the
	// hooks gives errAppClosing and the quit goes on as a quit (D3, H36).
	if err := a.hooks.adoptNewSession(sessionID, store); err != nil {
		return err
	}
	// installSession put the patch level back to the configured one. Tell the
	// status bar when that moved it; installSession bumped the generation, so this
	// message is fenced to the new session.
	if a.patchLevel.Load() != levelBefore {
		a.sendAsyncSequenceFenced(a.currentGen(), []tea.Msg{a.patchLevelChangedMsg()})
	}
	// A gauge read for the old session and still in flight is dropped by the fence
	// above, and a ModelChangedMsg that was delivered before it may have cleared the
	// bar. The ledger is shared by every session, so the main endpoint's gauge is
	// the same in the new one: send it again, fenced to the new generation. It is
	// read on its own goroutine, so /new does not wait on the ledger, and nothing is
	// sent when main has no quota.
	a.sendQuotaGaugeAsync(a.currentGen(), a.mainEndpoint())

	// C52: a fresh provider session id, so the provider sees a new conversation.
	// No race with a turn reading it: opMu is held and the old turn has finished.
	a.sessionID = randomSessionID()

	a.promptMu.Lock()
	a.loadAndStoreSessionPrompt(getenv)
	a.promptMu.Unlock()
	return nil
}

// installSession makes store the live session and resets every piece of
// session-scoped state in one place: conversation, token totals, budget
// estimates, turn counter, touched files and grants. The previous store is
// closed and abandoned after storeMu is released, so the fsync and file I/O do
// not stall readers of the store. abandonMu is taken before storeMu is
// released and held until that is done: a Close that gets storeMu in between
// waits in abandonEmpty for the replaced file to be gone before it abandons
// the new session, and so releases the workspace lock only after both. The
// caller must have waited for in-flight work to finish.
//
// It returns errAppClosing, installing nothing, if Close has already run;
// Close has then dealt with the pending store itself. The old session is
// abandoned (see abandonEmpty) if it was created by this process and holds no
// content (zero bytes, or only model_changed, agent_changed and worktree lines), or kept
// with index.json put back if it holds hook lines and no turn; a resumed
// session has no origin and is left alone.
func (a *App) installSession(store *session.Store, layout *session.Layout, sessionID string, origin *sessionOrigin) error {
	a.storeMu.Lock()
	if a.closed {
		a.storeMu.Unlock()
		return errAppClosing
	}
	a.pending = nil
	old, oldOrigin, oldLayout := a.store, a.origin, a.layout
	// Record the replaced session on the new origin before anyone else can
	// see it as live, so restorePoint can step over it if it is removed.
	origin.supersedes = oldOrigin
	a.store = store
	a.layout = layout
	a.origin = origin
	a.currentSessionID = sessionID
	a.recordMainChoice(store)
	a.recordAgentChoice(store)
	a.recordWorktree(store)
	a.conv = &agent.Conversation{}
	// A new session has no patch pending for the verify nudge (m8-d8).
	a.verify.Reset()
	// A new session has no patched files to commit (m8-d9); the old session's set
	// belonged to it.
	if a.touches != nil {
		a.touches.Reset()
	}
	a.sessionTokensIn = 0
	a.sessionTokensOut = 0
	a.sessionTokensRead = 0
	a.sessionTokensWrite = 0
	a.sessionCostUSD = 0
	a.resetCacheWasteLocked()
	a.lastEstimatedTokens = 0
	a.lastContextWindow = 0
	// Lock order storeMu, then abandonMu. Taking abandonMu before letting go of
	// storeMu leaves no moment where Close can take storeMu and finish its
	// abandon steps while the replaced session's file is still on disk.
	a.abandonMu.Lock()
	a.storeMu.Unlock()
	if h := a.afterInstallUnlockHook; h != nil {
		h()
	}
	if old != nil {
		_ = old.Close()
		a.abandonEmptyLocked(oldLayout, oldOrigin)
	}
	a.abandonMu.Unlock()

	a.turnCount.Store(0)

	a.mu.Lock()
	a.touchedFiles = nil
	a.touchedFilesSeen = make(map[string]bool)
	a.mu.Unlock()

	a.policy().ClearGrants()
	// A new session starts at the configured patch level, as it starts with no
	// grants; what /patches set belonged to the session it replaced.
	a.resetPatchLevel() // NewSession tells the TUI, after the generation is bumped

	// Last, so a late message from the old session is fenced out from here on.
	// bumpGeneration also waits for any delivery of the old generation that is
	// already handing a message to the TUI.
	a.bumpGeneration()
	return nil
}

// ResumeLastSession loads the workspace's last session from index.json,
// reconstructs the conversation and transcript, reopens the session store for
// append, restores session-scoped grants, and sends the recovered transcript
// into the TUI.
//
// It also seeds the session totals from the log's usage events
// (session.LoadUsageTotals), prices the summed tokens at the current model, and
// sends a SessionUsageMsg after the transcript. On a load error the totals stay
// zero and the zero-total message is still sent. When the main endpoint has a
// quota, a QuotaGaugeMsg follows, read from the quota ledger.
//
// It resets the state a resumed log cannot rebuild: the verify nudge's tracker
// (m8-d8) and the commit set of git_commit (m8-d9) both start empty.
//
// If the workspace has no recorded session, it returns session.ErrNoSession so
// the caller can fall back to a fresh session. After Close it returns
// errAppClosing and opens nothing.
//
// It holds opMu for its whole run, taken before storeMu as NewSession does, so
// SetMainEndpoint (which only tries opMu) returns ErrModelSwitchBusy while the
// session is being restored instead of setting an override the restore then
// replaces. None of the functions it calls takes opMu.
func (a *App) ResumeLastSession() error {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	a.storeMu.Lock()
	defer a.storeMu.Unlock()

	if a.store != nil {
		return nil
	}

	// Close has already run: a store opened now would never be closed.
	if a.closed {
		return errAppClosing
	}

	root, err := a.stateRoot()
	if err != nil {
		return err
	}

	layout, err := session.NewLayout(root, a.ws.CanonicalRoot)
	if err != nil {
		return fmt.Errorf("create session layout: %w", err)
	}

	id, _, ok, err := layout.LastSession()
	if err != nil {
		return fmt.Errorf("read session index: %w", err)
	}
	if !ok {
		return session.ErrNoSession
	}

	path := session.SessionPath(layout.Root, layout.Workspace, id)
	conv, transcript, err := session.Resume(path)
	if err != nil {
		return fmt.Errorf("resume session: %w", err)
	}

	store, err := session.New(
		path,
		session.WithOnError(func(err error) {
			a.log.Debug("session store error", "error", err)
		}),
	)
	if err != nil {
		return fmt.Errorf("open session store: %w", err)
	}

	if err := layout.RecordSession(id, time.Now().UTC()); err != nil {
		a.log.Debug("failed to update session index", "error", err)
	}

	// The agent profile is restored before the grants are replayed, so they meet
	// the policy that will decide: a careful or read-only profile's policy refuses
	// a replayed grant, which restoreGrants logs and skips.
	endpointBefore := a.mainEndpoint()
	agentChanged, agentNotice := a.restoreAgentChoice(path, store)
	a.restoreGrants(path)
	restored, choiceNotice := a.restoreMainChoice(path, store)

	a.conv = conv
	// A resumed session starts with no patch pending for the verify nudge: the log
	// cannot say whether a command ran after the last patch, so the state is reset,
	// not rebuilt (m8-d8 section 1.6).
	a.verify.Reset()
	// The resumed session starts with no patched files to commit (m8-d9): the log does
	// not say which files its patches wrote and which are still as they left them.
	// Reset here, not left to the App being new, so the empty set does not depend on
	// the order of calls.
	if a.touches != nil {
		a.touches.Reset()
	}
	a.store = store
	a.layout = layout
	a.currentSessionID = id
	a.resumed = true // the session_start payload says so (hooks.go, RunSessionStart)
	// The resumed file already holds its own worktree line, so no file of this
	// start is its first new one: a /new later writes created false.
	if a.worktree != nil {
		a.worktree.createdSpent = true
	}
	// Seed the totals from this session's own log. usage.json holds the totals of
	// every session that uses the same data root, so it is not read here. A load
	// error leaves the totals at zero.
	a.sessionTokensIn = 0
	a.sessionTokensOut = 0
	a.sessionTokensRead = 0
	a.sessionTokensWrite = 0
	a.sessionCostUSD = 0
	a.resetCacheWasteLocked()
	_, mainEP, _ := a.mainEndpointConfig() // its Model is the session's model override when one is set
	modelID := mainEP.Model
	if totals, err := session.LoadUsageTotals(path); err != nil {
		a.log.Debug("failed to load session usage", "error", err)
	} else {
		a.sessionTokensIn = totals.InputTokens
		a.sessionTokensOut = totals.OutputTokens
		a.sessionTokensRead = totals.CacheReadTokens
		a.sessionTokensWrite = totals.CacheWriteTokens
		// The log's usage events carry no model id, so the summed tokens are
		// priced once at the current model's rates, the same Cost call
		// recordUsage makes per call. A model without per-token pricing adds
		// nothing, as in recordUsage.
		if cost, ok := a.lookupModel(modelID).Cost(
			totals.InputTokens, totals.OutputTokens,
			totals.CacheReadTokens, totals.CacheWriteTokens,
		); ok {
			a.sessionCostUSD = cost
		}
		// Cache waste is rebuilt the same way: the log's waste tokens priced once
		// at the current model (write minus read rate, floored at zero), and the live count carries
		// on from the log's turn calls, so the next call is not taken for the
		// session's first.
		a.sessionTurnCalls = totals.TurnCalls
		a.sessionTurnCacheTokens = totals.TurnCacheTokens
		a.sessionWasteTokens = totals.CacheWasteTokens
		a.sessionWasteCalls = totals.CacheWasteCalls
		a.sessionWasteUSD = cacheWasteCost(a.lookupModel(modelID), totals.CacheWasteTokens)
	}

	items := a.transcriptToItems(transcript)
	msgs := []tea.Msg{
		tui.NoticeMsg{Text: "session resumed"},
		tui.TranscriptLoadedMsg{Items: items, Recovered: store.Recovered()},
	}
	if choiceNotice != "" {
		msgs = append(msgs, tui.NoticeMsg{Text: choiceNotice})
	}
	if agentNotice != "" {
		msgs = append(msgs, tui.NoticeMsg{Text: agentNotice})
	}
	if agentChanged {
		msgs = append(msgs, a.agentChangedMsg())
	}
	if restored || a.mainEndpoint() != endpointBefore {
		msgs = append(msgs, a.modelChangedMsg(a.mainEndpoint()))
	}
	msgs = append(msgs, sessionUsageMsgFor(
		a.sessionTokensIn, a.sessionTokensOut,
		a.sessionTokensRead, a.sessionTokensWrite,
		a.sessionCostUSD, a.lookupModel(modelID),
	))
	// The quota gauge for the endpoint now in use, after any ModelChangedMsg above
	// (which clears it). storeMu is held, so the layout's root is passed in.
	msgs = append(msgs, a.quotaGaugeMsgs(layout.Root)...)
	a.sendAsyncSequence(msgs)
	return nil
}

// restoreGrants replays approval.scope_granted events from the session log
// through policy.Grant. Invalid or refused grants are logged and skipped.
// If session grants are disabled (e.g., because another instance is running),
// this method returns early without restoring any grants.
func (a *App) restoreGrants(path string) {
	if a.sessionGrantsDisabled {
		return
	}
	grants, err := session.LoadGrants(path)
	if err != nil {
		a.log.Debug("failed to load session grants", "error", err)
		return
	}
	for _, g := range grants {
		op, argv, ok := parseGrantAction(g.Action, g.Pattern)
		if !ok {
			a.log.Debug("skipping unknown grant action", "action", g.Action)
			continue
		}
		if err := a.policy().Grant(op, argv); err != nil {
			a.log.Debug("restored grant rejected by policy", "action", g.Action, "pattern", g.Pattern, "error", err)
		}
	}
}

// parseGrantAction converts the action/pattern stored in a session log back
// into a policy operation and argv. Only run_command grants are restorable;
// apply_patch is refused by policy.Grant, so it is skipped here.
func parseGrantAction(action, pattern string) (policy.Operation, []string, bool) {
	switch action {
	case "run_command":
		return policy.OperationCommand, strings.Fields(pattern), true
	case "apply_patch":
		// OperationPatch is never grantable, so there is nothing to restore.
		return 0, nil, false
	default:
		return 0, nil, false
	}
}

// transcriptToItems maps the session package's plain transcript to TUI items.
// Tool results are correlated to their calls by ID so completed cards render
// with their output.
func (a *App) transcriptToItems(trans session.Transcript) []tui.Item {
	results := make(map[string]agent.ResultBlock)
	for _, tm := range trans.Messages {
		if tm.Role != agent.RoleUser {
			continue
		}
		for _, b := range tm.Content {
			if b.Kind == agent.BlockToolResult && b.Result != nil {
				results[b.Result.CallID] = *b.Result
			}
		}
	}

	var items []tui.Item
	for _, tm := range trans.Messages {
		switch tm.Role {
		case agent.RoleUser:
			for _, b := range tm.Content {
				if b.Kind == agent.BlockText && b.Text != "" {
					items = append(items, tui.Item{
						Kind: tui.KindUser,
						Text: &tui.TextBlock{Lines: tui.SanitizeLines(b.Text)},
					})
				}
				// Tool results are rendered as part of the assistant's tool-call card.
			}

		case agent.RoleAssistant:
			// The cut-off notice goes after the message's text and before its
			// first tool card, or at the end when it has no tool call.
			// buildAssistantMessage puts the text blocks first, so "before the
			// first tool call block" is "after the text".
			noticePending := tm.StopReason == string(provider.StopMaxTokens)
			cutOffItem := tui.Item{Kind: tui.KindNotice, Notice: &tui.NoticeCard{Text: cutOffNoticeText(tm.MaxTokens)}}
			for _, b := range tm.Content {
				if noticePending && b.Kind == agent.BlockToolCall {
					items = append(items, cutOffItem)
					noticePending = false
				}
				switch b.Kind {
				case agent.BlockText:
					if b.Text != "" {
						items = append(items, tui.Item{
							Kind: tui.KindAssistant,
							Text: &tui.TextBlock{Lines: tui.SanitizeLines(b.Text), Source: b.Text},
						})
					}
				case agent.BlockThinking:
					if b.Thinking != nil {
						text := b.Thinking.Text
						items = append(items, tui.Item{
							Kind: tui.KindThinking,
							Thinking: &tui.ThinkingCard{
								Tokens: len(strings.Fields(text)),
								Body:   tui.SanitizeLines(text),
							},
						})
					}
				case agent.BlockToolCall:
					if b.ToolCall != nil {
						tc := b.ToolCall
						state := tui.StateRunning
						out := ""
						if res, ok := results[tc.ID]; ok {
							state = tui.StateOK
							if res.IsError {
								state = tui.StateError
							}
							out = res.Content
						}
						items = append(items, tui.Item{
							Kind: tui.KindTool,
							Tool: &tui.ToolCard{
								Name:   tc.Name,
								Target: describeToolCallInput(tc.Input),
								State:  state,
								Out:    tui.SanitizeLines(out),
							},
						})
					}
				case agent.BlockToolResult:
					// Tool results are rendered as part of the assistant's tool-call card.
				}
			}
			if noticePending {
				items = append(items, cutOffItem)
			}
		}
	}
	return items
}

// mainEndpoint returns the endpoint that plays the main role for this run, in
// this order: the session override when one is set; the quick role's endpoint
// when the active agent profile names the quick role, which is [models].quick,
// or the configured main when that is unset (model.Roles.Endpoint); otherwise
// cfg.MainEndpoint(). Every reader of the main role on the request path, in
// /status, in onboarding, in usage pricing and in fallback resolution goes
// through it, so inside the App cfg.MainEndpoint is called only here.
func (a *App) mainEndpoint() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.endpointFor(a.mainOverride, a.profile)
}

// endpointConfigLocked returns the configuration of the endpoint called name as
// the session uses it: the configured entry, with Model replaced by the session's
// model override (mainModel) when name is the overridden main endpoint. ok is
// false when the config has no such endpoint. The caller holds mu.
func (a *App) endpointConfigLocked(name string) (config.EndpointConfig, bool) {
	ep, ok := a.cfg.Provider.Endpoints[name]
	if ok && a.mainModel != "" && a.mainOverride == name {
		ep.Model = a.mainModel
	}
	return ep, ok
}

// endpointConfigFor is endpointConfigLocked for a caller that does not hold mu.
// It is what every reader of the main endpoint's configuration goes through when
// it already has the endpoint's name, so a model chosen with SetMainModel reaches
// it; the returned Model is the one requests use.
func (a *App) endpointConfigFor(name string) (config.EndpointConfig, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.endpointConfigLocked(name)
}

// mainEndpointConfig returns the main endpoint's name (mainEndpoint) and its
// configuration with the session's model override applied, from one hold of mu,
// so the name and the model cannot come from different moments. ok is false when
// the config has no such endpoint. It is the single route to "the main role's
// model": Submit, activeModel, ManualCompact, ActiveModelInfo, StatusInfo and
// ResumeLastSession read it from here and never read an endpoint's Model
// directly.
func (a *App) mainEndpointConfig() (name string, ep config.EndpointConfig, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	name = a.endpointFor(a.mainOverride, a.profile)
	ep, ok = a.endpointConfigLocked(name)
	return name, ep, ok
}

// lookupModel resolves the capability figures and pricing of model id. It is the
// catalog's Lookup, except that the session's model override, which discovery
// found, is priced as a discovered model (Catalog.DiscoveredInfo: a catalog row
// when the catalog knows the id, otherwise flat pricing on a loopback base_url and
// unknown pricing elsewhere, O34). The override is recognised by its id alone, so
// a fallback or compact model that has the same id as the override is priced the
// same way; the figures differ from Lookup's only in the pricing of an id the
// catalog does not hold. It takes mu, so a caller must not hold it.
func (a *App) lookupModel(id string) model.ModelInfo {
	a.mu.Lock()
	endpoint, override := a.mainOverride, a.mainModel
	a.mu.Unlock()
	if override != "" && id == override {
		if ep, ok := a.cfg.Provider.Endpoints[endpoint]; ok {
			return a.catalog.DiscoveredInfo(id, config.IsLoopbackBaseURL(ep.BaseURL))
		}
	}
	return a.catalog.Lookup(id)
}

// SetGetenv sets the environment lookup that envLookup returns. Called once from
// cmd/kirsch/main.go before the session starts; with none set, no key resolves.
func (a *App) SetGetenv(getenv func(string) string) { a.getenv = getenv }

// envLookup returns the lookup SetGetenv set, or one that finds nothing.
func (a *App) envLookup() func(string) string {
	if a.getenv == nil {
		return func(string) string { return "" }
	}
	return a.getenv
}

// SetStartupMainEndpoint makes name the main endpoint for this run, as --model
// does. It checks only that the endpoint exists: a missing key is reported by
// the first Submit, as for a configured main. Because the flag was given, a
// resumed session's model_changed event does not override it. The choice is
// written to the session log as model_changed when the session store opens, for
// a new session and a resumed one. Call it before the TUI reads
// ActiveModelInfo.
func (a *App) SetStartupMainEndpoint(name string) error {
	if _, ok := a.cfg.Provider.Endpoints[name]; !ok {
		return fmt.Errorf("--model: unknown endpoint %q", name)
	}
	if ep := a.cfg.Provider.Endpoints[name]; !a.mayCall(ep) {
		return fmt.Errorf("--model: %w", OfflineRefusal("--model", name))
	}
	a.mu.Lock()
	a.mainOverride = name
	a.mainModel = "" // --model names an endpoint, so its configured model
	a.mainFromFlag = true
	a.mu.Unlock()
	return nil
}

// ErrModelSwitchBusy is returned by SetMainEndpoint while a turn, a compaction
// or another session operation that holds opMu is running.
var ErrModelSwitchBusy = errors.New("cannot switch model while a turn or session operation is running")

// Choice is one row /model offers: an endpoint name, a model id, whether the
// row is the one the session uses as main, and whether the model id came from
// discovery (GET /v1/models) and not from the endpoint's configured model.
type Choice struct {
	Endpoint   string
	Model      string
	Current    bool
	Discovered bool
}

// DiscoveryFailure is one endpoint whose discovery request failed: its name and
// the reason. Reason can hold text a server sent, so a caller that shows it must
// neutralise control characters.
type DiscoveryFailure struct {
	Endpoint string
	Reason   string
}

// DiscoverySkip is one endpoint some of whose discovered ids were left out
// (model.FilterDiscoveredIDs): its name and how many.
type DiscoverySkip struct {
	Endpoint string
	Count    int
}

// usableOnKeyGrounds reports whether the endpoint ep is one /model may offer and
// SetMainEndpoint accepts on key grounds: it needs no key (auth none), or its key
// resolves through getenv.
func usableOnKeyGrounds(ep config.EndpointConfig, getenv func(string) string) bool {
	if !ep.NeedsKey() {
		return true
	}
	key, _ := ep.ResolveKey(getenv)
	return key != ""
}

// ModelChoices lists every endpoint that needs no key (auth none) and every
// endpoint whose API key resolves through the lookup SetGetenv set (the one
// SetMainEndpoint checks, so a listed endpoint is one SetMainEndpoint accepts
// on key grounds), sorted by endpoint name. Each is its configured row. The
// current main endpoint's configured row is marked current, unless the session
// runs a model discovery found (SetMainModel): then that model is listed as a
// Discovered row straight after its endpoint's configured row and is the one
// marked current, so the picker shows what is in use without asking the network.
func (a *App) ModelChoices() []Choice {
	getenv := a.envLookup()
	current := a.mainEndpoint()
	a.mu.Lock()
	override := a.mainModel
	if a.mainOverride != current {
		override = ""
	}
	a.mu.Unlock()
	names := make([]string, 0, len(a.cfg.Provider.Endpoints))
	for name := range a.cfg.Provider.Endpoints {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []Choice
	for _, name := range names {
		ep := a.cfg.Provider.Endpoints[name]
		if !usableOnKeyGrounds(ep, getenv) || !a.mayCall(ep) {
			continue
		}
		onOverride := name == current && override != ""
		out = append(out, Choice{Endpoint: name, Model: ep.Model, Current: name == current && !onOverride})
		if onOverride {
			out = append(out, Choice{Endpoint: name, Model: override, Current: true, Discovered: true})
		}
	}
	return out
}

// DiscoverChoices asks every endpoint with discover = true that is usable on key
// grounds (usableOnKeyGrounds, as ModelChoices) for the models it serves, and
// returns them as Discovered rows, grouped by endpoint in name order, one
// failure per endpoint whose request failed, and one skip per endpoint that sent
// ids it left out. An id is offered only if model.ValidDiscoveredID accepts it
// (not over model.MaxDiscoveredIDBytes, no space or control character), the same
// rule `kirsch models` applies, so the two list the same ids; the cache holds the
// ids as the server sent them and the rule is applied on every call. The endpoints are asked at the same
// time, so the call takes about as long as the slowest one (model.DiscoverTimeout,
// 2 s, at most) and never the sum. It blocks, so the caller runs it off the
// Bubble Tea event loop (the TUI calls it only from a tea.Cmd).
//
// Answers come from the process's DiscoveryCache: an endpoint that answered once
// is not asked again, and a failure is not stored, so the next call retries it.
// An endpoint's configured model is not repeated (ModelChoices lists it). The row
// for the model in use (SetMainModel) is marked current. The requests end when the
// App's root context does. An endpoint that needs a key and has none is not asked
// and gives no failure, as ModelChoices leaves it out.
func (a *App) DiscoverChoices() ([]Choice, []DiscoveryFailure, []DiscoverySkip) {
	getenv := a.envLookup()
	current := a.mainEndpoint()
	a.mu.Lock()
	override := a.mainModel
	if a.mainOverride != current {
		override = ""
	}
	a.mu.Unlock()

	var names []string
	for name, ep := range a.cfg.Provider.Endpoints {
		// Offline mode never asks a remote endpoint for its models.
		if ep.Discover && usableOnKeyGrounds(ep, getenv) && a.mayCall(ep) {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	type answer struct {
		ids []string
		err error
	}
	answers := make([]answer, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		ep := a.cfg.Provider.Endpoints[name]
		key, _ := ep.ResolveKey(getenv)
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i].ids, answers[i].err = a.discovery.Models(a.rootCtx, name, ep.BaseURL, key)
		}()
	}
	wg.Wait()

	var choices []Choice
	var failures []DiscoveryFailure
	var skips []DiscoverySkip
	for i, name := range names {
		if answers[i].err != nil {
			failures = append(failures, DiscoveryFailure{Endpoint: name, Reason: answers[i].err.Error()})
			continue
		}
		configured := a.cfg.Provider.Endpoints[name].Model
		ids, skipped := model.FilterDiscoveredIDs(answers[i].ids)
		if skipped > 0 {
			skips = append(skips, DiscoverySkip{Endpoint: name, Count: skipped})
		}
		for _, id := range ids {
			if id == "" || id == configured {
				continue
			}
			choices = append(choices, Choice{
				Endpoint:   name,
				Model:      id,
				Current:    name == current && id == override,
				Discovered: true,
			})
		}
	}
	return choices, failures, skips
}

// SetMainEndpoint makes name the main endpoint for the rest of this run; the
// config file is not written. It returns ErrModelSwitchBusy while a turn, a
// compaction or another session operation is running (opMu is held by it or by
// a Submit being started, turnsLive is above zero, or compacting is set), an
// error naming the endpoint when it does not exist, and an error naming its key
// variables when it needs a key (NeedsKey: any auth but none) and the key does
// not resolve through the lookup SetGetenv set (nil means none resolves). An
// auth none endpoint is never refused on key grounds. Naming the endpoint already in use returns nil and does
// nothing else (no event, no message); that test runs after the opMu try, the
// existence check and the key check, and before the turn and compaction check.
// The exception is an endpoint that only the active agent profile's quick role
// puts in use, with no override set: naming it is a choice that beats the
// profile, so it is made like any other (profileChoosesMain).
// Otherwise it sets the override under mu, in the same hold as the busy check
// so a turn cannot start between them (a turn starts only under opMu), records
// model_changed when a session store is open, and sends the TUI a
// ModelChangedMsg followed by the onboarding refresh for the new endpoint
// (onboardingRefreshMsg). With no store open, ensureStore records the choice
// when it opens one.
//
// Choosing an endpoint is choosing its configured model: it clears any model
// SetMainModel set, so naming the endpoint that is in use while a discovered
// model runs on it is a change (back to the configured model), not a no-op.
func (a *App) SetMainEndpoint(name string) error {
	return a.setMain(name, "")
}

// SetMainModel makes the main role run on endpoint with model id modelID, for the
// rest of this run; the config file is not written. modelID is meant to be one
// that discovery found (DiscoverChoices) and is sent to the endpoint as given;
// nothing here checks that the server still serves it, so a stale id fails on the
// first request as any wrong model id does.
//
// It refuses an empty id and an endpoint that does not set discover = true (the
// only endpoints /model lists discovered models for), and otherwise behaves as
// SetMainEndpoint does: the same busy, unknown endpoint and key refusals, the
// same no-op when the endpoint and model are already in use, the same
// model_changed record (carrying modelID) and the same ModelChangedMsg and
// onboarding refresh. An id equal to the endpoint's configured model is the
// configured choice, and clears the model override as SetMainEndpoint does.
func (a *App) SetMainModel(endpoint, modelID string) error {
	if modelID == "" {
		return errors.New("no model named")
	}
	ep, ok := a.cfg.Provider.Endpoints[endpoint]
	if !ok {
		return fmt.Errorf("unknown endpoint %q", endpoint)
	}
	if !a.mayCall(ep) {
		return OfflineRefusal("/model", endpoint)
	}
	if !ep.Discover {
		return fmt.Errorf("endpoint %q does not discover models (discover = true)", endpoint)
	}
	if modelID == ep.Model {
		modelID = ""
	}
	return a.setMain(endpoint, modelID)
}

// setMain is the body of SetMainEndpoint and SetMainModel: it makes name the main
// endpoint, running model id modelID, or the endpoint's configured model when
// modelID is empty. The checks, the override write, the record and the messages
// are those SetMainEndpoint's docblock lists, with "the endpoint already in use"
// read as the endpoint and the model both already in use.
func (a *App) setMain(name, modelID string) error {
	if !a.opMu.TryLock() {
		return ErrModelSwitchBusy
	}
	defer a.opMu.Unlock()

	ep, ok := a.cfg.Provider.Endpoints[name]
	if !ok {
		return fmt.Errorf("unknown endpoint %q", name)
	}
	if !a.mayCall(ep) {
		return OfflineRefusal("/model", name)
	}
	if ep.NeedsKey() {
		if key, _ := ep.ResolveKey(a.envLookup()); key == "" {
			return fmt.Errorf("no API key for endpoint %q (set %s or %s)", name, "KIRSCH_"+ep.APIKeyEnv, ep.APIKeyEnv)
		}
	}

	// Switching to the endpoint and model already in use changes nothing, so it
	// writes no event and sends no message, unless an agent profile is what puts
	// the endpoint in use (see the doc comment). opMu is held, and every write to
	// the override outside this function is made before the TUI starts or under
	// opMu, so the answer cannot go stale before the set below.
	a.mu.Lock()
	sameModel := a.mainModel == modelID
	a.mu.Unlock()
	if name == a.mainEndpoint() && sameModel && !a.profileChoosesMain() {
		return nil
	}

	// gaugeMu is held from the change of main to the queueing of the clear below, so
	// a quota read still in flight for the old endpoint (sendQuotaGaugeAsync) either
	// queues its gauge before the clear, which then wipes it, or sees the new main
	// and drops it. Nothing between the two can queue a stale gauge after the clear.
	a.gaugeMu.Lock()
	defer a.gaugeMu.Unlock()

	a.mu.Lock()
	if a.compacting || a.turnsLive > 0 {
		a.mu.Unlock()
		return ErrModelSwitchBusy
	}
	a.mainOverride = name
	a.mainModel = modelID
	a.mu.Unlock()

	a.storeMu.Lock()
	store := a.store
	a.storeMu.Unlock()
	if store != nil {
		recorded := ep.Model
		if modelID != "" {
			recorded = modelID
		}
		store.RecordModelChanged(name, recorded, modelID != "")
	}
	// opMu is held, so NewSession cannot bump the generation under us: the
	// message is fenced to the generation read here.
	// The quota gauge follows the model change: the TUI clears the old endpoint's
	// on ModelChangedMsg, and the new endpoint's is sent when it has a quota. The
	// ledger is read on a goroutine of its own, not here: this runs on the TUI's
	// update loop, and the read scans the whole file. The gauge is queued behind
	// the messages below, so it arrives after the clear.
	gen := a.currentGen()
	a.sendAsyncSequenceFenced(gen, []tea.Msg{a.modelChangedMsg(name), a.onboardingRefreshMsg(name)})
	a.sendQuotaGaugeAsync(gen, name)
	return nil
}

// sendQuotaGaugeAsync reads the quota ledger on a new goroutine and queues the
// resulting gauge, fenced to gen, for the status bar. It returns at once and never
// blocks on the ledger, so a caller on the TUI's update loop (/model, an agent
// switch) may call it. The caller queues its ModelChangedMsg first: the outbox is
// in order, so the gauge, queued after the read, arrives after the clear.
//
// endpoint is the main endpoint the caller switched to, or is on. The quotas and
// the use are read for endpoint itself, never for whatever main is when the read
// starts, so the figures in the gauge always belong to endpoint (main may have gone
// B, C, B again before the goroutine ran). If main has
// changed by the time the read is done, the gauge is dropped: the later switch
// queues its own clear, and this one would show the wrong endpoint's figure after
// it. The check and the queueing are made under gaugeMu, which every switch holds
// from the change of main to the queueing of its clear, so no switch falls between
// them: the gauge is queued either before that switch's clear (which wipes it) or
// not at all. The later switch's own call to this function then sends the right
// gauge, or nothing when that endpoint has no quota, and then the clear leaves the
// bar with no gauge, which is right.
//
// A main endpoint with no quota sends nothing (see quotaGaugeMsgs).
func (a *App) sendQuotaGaugeAsync(gen uint64, endpoint string) {
	go func() {
		msgs := a.quotaGaugeMsgsNow(endpoint)
		if len(msgs) == 0 {
			return
		}
		a.gaugeMu.Lock()
		defer a.gaugeMu.Unlock()
		if a.mainEndpoint() != endpoint {
			return
		}
		if a.quotaQueueHook != nil {
			a.quotaQueueHook()
		}
		a.sendAsyncSequenceFenced(gen, msgs)
	}()
}

// modelChangedMsg builds the status-bar update for endpoint name: the model it
// runs (the session's model override when name is the overridden main endpoint),
// as its catalog id and context window.
func (a *App) modelChangedMsg(name string) tui.ModelChangedMsg {
	ep, _ := a.endpointConfigFor(name)
	info := a.lookupModel(ep.Model)
	return tui.ModelChangedMsg{Endpoint: name, Model: info.ID, ContextWindow: info.ContextWindow}
}

// recordMainChoice writes model_changed to store when a session override is
// set, so a session opened under an override says so and resume can restore it.
// With no override nothing is written, which keeps an empty session a
// zero-byte file. A session whose only content is this line is still abandoned
// (see abandonEmpty). The model written is the one in use: the model override
// (SetMainModel) when there is one, the endpoint's configured model otherwise. The
// event carries the discovered flag exactly when the model override is set, so
// resume can tell a discovered choice from a configured one. It takes mu, so a
// caller may hold storeMu.
func (a *App) recordMainChoice(store *session.Store) {
	a.mu.Lock()
	name := a.mainOverride
	ep, _ := a.endpointConfigLocked(name)
	discovered := a.mainModel != ""
	a.mu.Unlock()
	if name == "" {
		return
	}
	store.RecordModelChanged(name, ep.Model, discovered)
}

// restoreMainChoice sets the override from the last model_changed event of the
// session log at path. It returns whether it applied the event, and a notice
// for the transcript when it could not.
//
// With --model given, the flag wins: the event is not read, and the flag's
// endpoint is written to store as a new model_changed line (recordMainChoice).
// This is the only path that writes to store. Otherwise the event is applied
// only if its endpoint still exists and either needs no key (auth none) or has
// a key that resolves through the lookup SetGetenv set; applying it sets the
// override and writes nothing, since the log already holds the event. If the
// endpoint is gone, or needs a key and has none, the override
// stays as it was ([models].main when nothing set it), nothing is written and
// the notice is returned. A log with no event, or one that cannot be read,
// changes nothing, writes nothing and returns no notice. The event's model is
// restored as the session's model override (SetMainModel) only when the event
// says it was discovered, the endpoint still sets discover = true and the model
// is not the endpoint's configured one now; otherwise the model override is
// cleared, so the endpoint runs its configured model. A log from before the flag
// existed, and an event for a configured choice, therefore resume on the
// configured model, so an edit of the endpoint's model in the config always wins.
// The restored model is not checked against the server: one it no longer serves
// fails on the first request.
func (a *App) restoreMainChoice(path string, store *session.Store) (applied bool, notice string) {
	a.mu.Lock()
	fromFlag := a.mainFromFlag
	a.mu.Unlock()
	if fromFlag {
		a.recordMainChoice(store)
		return false, ""
	}
	choice, ok, err := session.LoadModelChoice(path)
	if err != nil {
		a.log.Debug("failed to load session model choice", "error", err)
		return false, ""
	}
	if !ok {
		return false, ""
	}
	ep, exists := a.cfg.Provider.Endpoints[choice.Endpoint]
	if !exists {
		return false, fmt.Sprintf(resumeModelNotice, choice.Endpoint, "no such endpoint", a.mainEndpoint())
	}
	if !a.mayCall(ep) {
		// A session saved with offline off can name a remote endpoint.
		return false, fmt.Sprintf(resumeModelNotice, choice.Endpoint, "offline: "+offlineWhy, a.mainEndpoint())
	}
	if ep.NeedsKey() {
		if key, _ := ep.ResolveKey(a.envLookup()); key == "" {
			return false, fmt.Sprintf(resumeModelNotice, choice.Endpoint, "no API key", a.mainEndpoint())
		}
	}
	// The event's model is a model override only when it was recorded as one
	// (choice.Discovered) and still can be: the endpoint asks discovery
	// (SetMainModel's rule) and the model is not its configured one. A configured
	// choice, or an event an older Kirsch wrote (no flag), restores the endpoint
	// with its configured model, so a later edit of that model in the config is
	// never undone by resume.
	modelID := ""
	if choice.Discovered && ep.Discover && choice.Model != "" && choice.Model != ep.Model {
		modelID = choice.Model
	}
	a.mu.Lock()
	a.mainOverride = choice.Endpoint
	a.mainModel = modelID
	a.mu.Unlock()
	return true, ""
}

// resumeModelNotice is the transcript notice for a resumed session whose last
// model_changed endpoint cannot be used. The arguments are the endpoint the log
// named, the reason, and the endpoint that stays in use.
const resumeModelNotice = "this session last used %s, which is unavailable (%s); using %s"

// ActiveModelInfo returns the model name and context window for the active
// endpoint as plain TUI status fields (tui.Status), so the catalog lookup runs
// here. The forbidden map in internal/arch/imports_test.go bars internal/tui
// from importing internal/model and internal/provider. Agent is the active agent
// profile's name, and empty for none; the name is all of the profile the TUI is
// given.
func (a *App) ActiveModelInfo() tui.Status {
	epName, ep, ok := a.mainEndpointConfig()
	if !ok {
		return tui.Status{Offline: a.cfg.Provider.Offline}
	}
	info := a.lookupModel(ep.Model)
	st := tui.Status{Endpoint: epName, Model: info.ID, ContextWindow: info.ContextWindow, Agent: a.agentName(), Patches: a.patchLevelStatus(), Offline: a.cfg.Provider.Offline}
	// The quota gauge at start, from the ledger (one read, only when the endpoint
	// has a quota); later changes arrive as QuotaGaugeMsg.
	if root, ok := a.quotaRoot(); ok {
		if g, relevant := a.quotaGaugeFor(root); relevant {
			st.Quota = g
		}
	}
	return st
}

// StatusInfo returns the plain facts the /status command needs. It never
// exposes the API key value, only the name of the variable that supplied it,
// and it reports only the proxy hostname, stripping any userinfo. ui-spec §6.
func (a *App) StatusInfo(getenv func(string) string) tui.StatusInfoMsg {
	epName, ep, ok := a.mainEndpointConfig()
	if !ok {
		return tui.StatusInfoMsg{}
	}

	_, keySource := ep.ResolveKey(getenv)
	if !ep.NeedsKey() {
		// An empty source would read as a missing key in /status.
		keySource = "none (auth = none)"
	}

	// Get the dirty count from the workspace
	dirtyCount := 0
	if a.ws != nil {
		count, err := a.ws.DirtyCount()
		if err != nil {
			dirtyCount = -1
		} else {
			dirtyCount = count
		}
	}

	// Get grants count
	grants := a.Grants()
	grantsCount := len(grants)

	// Get session ID, token totals, and compaction percent under lock
	a.storeMu.Lock()
	sessionID := a.currentSessionID
	if sessionID == "" {
		sessionID = "none"
	}
	tokensIn := int(a.sessionTokensIn)
	tokensOut := int(a.sessionTokensOut)
	tokensCache := int(a.sessionTokensRead + a.sessionTokensWrite)
	spentUSD := a.sessionCostUSD
	// Priced as recordUsage and the resume price (lookupModel), not as the budget
	// line's modelInfo, so the dollars and the pricing kind agree.
	cacheWaste := cacheWasteStatusLine(a.lookupModel(ep.Model).Pricing,
		a.sessionTurnCacheTokens,
		a.sessionWasteTokens, a.sessionWasteCalls, a.sessionWasteUSD)
	compactionPct := -1
	// A window no larger than outputReserve has no budget to measure against;
	// compactPercent would report 0%, which reads as "nothing used".
	if a.lastEstimatedTokens >= 0 && a.lastContextWindow-outputReserve > 0 {
		compactionPct = compactPercent(a.lastEstimatedTokens, a.lastContextWindow)
	}
	a.storeMu.Unlock()
	contextFile, contextSize := a.contextState()
	budget := costCapStatusLine(a.cfg.Session.MaxCostUSD, spentUSD, a.modelInfo(ep.Model).Pricing)

	// The compact role as the endpoint table and the keys show it: the endpoint
	// and model a summary request goes to, or that the endpoint cannot be used
	// and main is. This cannot see the size check of amendment 109 (5), which
	// needs a conversation, so a summary that does not fit still shows the
	// compact endpoint here. The data-flow notice follows this same view.
	compactEndpoint, compactModel, compactUnusable := a.compactRoleFor(getenv, epName, ep.Model)

	return tui.StatusInfoMsg{
		Endpoint:           epName,
		BaseURLHost:        hostOnly(ep.BaseURL),
		KeySource:          keySource,
		ProxyHost:          proxyHost(getenv),
		ContextFile:        contextFile,
		ContextSize:        contextSize,
		CompactEndpoint:    compactEndpoint,
		CompactModel:       compactModel,
		CompactUnusable:    compactUnusable,
		ShowDataFlowNotice: a.dataFlowNotice(epName, compactEndpoint, compactUnusable),
		DirtyCount:         dirtyCount,
		SessionID:          sessionID,
		TokensIn:           tokensIn,
		TokensOut:          tokensOut,
		TokensCache:        tokensCache,
		CacheWaste:         cacheWaste,
		Quota:              a.quotaStatusLine(),
		CompactionPercent:  compactionPct,
		ActiveGrants:       grantsCount,
		Budget:             budget,
		ProjectTrust:       a.projectTrustPart(),
		Agent:              a.agentName(),
		Patches:            a.patchStatusPart(),
	}
}

// projectTrustPart returns the /status part for the project files, read under mu.
func (a *App) projectTrustPart() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return projectTrustStatus(a.projectFiles, a.projectTrusted)
}

// SetProjectTrust records how many project files one `kirsch trust` covers (the
// project config, commands and agent profiles) and whether they are trusted, for
// /status. main calls it once at start, from the same check that gates the
// loaders. Zero files means there is nothing to report.
func (a *App) SetProjectTrust(files int, trusted bool) {
	a.mu.Lock()
	a.projectFiles, a.projectTrusted = files, trusted
	a.mu.Unlock()
}

// projectTrustStatus words the /status part for the project's covered files:
// "project files trusted (1 file)" or "project files trusted (<N> files)" when
// they are trusted, "project files not trusted" when there are some and they are
// not, and "" when there are none.
func projectTrustStatus(files int, trusted bool) string {
	switch {
	case files == 0:
		return ""
	case trusted && files == 1:
		return "project files trusted (1 file)"
	case trusted:
		return fmt.Sprintf("project files trusted (%d files)", files)
	default:
		return "project files not trusted"
	}
}

// hostOnly returns the hostname from a URL string, or the original string if it
// cannot be parsed. The configured base_url is already validated, so the parse
// should not fail in practice.
func hostOnly(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Hostname()
}

// proxyHost returns the hostname of the active proxy, checking HTTPS_PROXY and
// then HTTP_PROXY. It deliberately discards scheme, port, userinfo, and path so
// that /status never leaks credentials. ADR 0008, /status box :313.
func proxyHost(getenv func(string) string) string {
	for _, key := range []string{"HTTPS_PROXY", "HTTP_PROXY"} {
		if raw := getenv(key); raw != "" {
			return hostOnly(raw)
		}
	}
	return ""
}

// CheckOnboarding inspects the active endpoint and sends an OnboardingStateMsg
// to the TUI when the user needs to see something before starting: a missing
// API key, an unknown model, or the ADR 0008 data-flow notice (see
// dataFlowNotice for when it applies).
// It is safe to call from outside the Bubble Tea event loop.
func (a *App) CheckOnboarding(getenv func(string) string) {
	msg, say, ok := a.onboardingFor(a.mainEndpoint(), getenv)
	if !ok || !say {
		return
	}
	a.sendAsyncSequence([]tea.Msg{msg})
}

// onboardingFor works out the onboarding state for endpoint epName, with the
// key resolved through getenv. ok is false when the endpoint is not in the
// config. say is false for a fully configured endpoint (a key, a known model)
// when the data-flow notice does not apply either: the notice follows
// amendment 109 (8), through compactRoleFor and dataFlowNotice, as /status does.
func (a *App) onboardingFor(epName string, getenv func(string) string) (msg tui.OnboardingStateMsg, say, ok bool) {
	ep, ok := a.endpointConfigFor(epName) // Model is the session's override when epName is the overridden main
	if !ok {
		return tui.OnboardingStateMsg{}, false, false
	}

	key, _ := ep.ResolveKey(getenv)
	info := a.lookupModel(ep.Model)
	if !info.Known {
		a.log.Warn("unknown model, using conservative fallback", "model", ep.Model, "endpoint", epName)
	}

	msg = tui.OnboardingStateMsg{
		NoAPIKey:     ep.NeedsKey() && key == "",
		KeyVars:      [2]string{"KIRSCH_" + ep.APIKeyEnv, ep.APIKeyEnv},
		UnknownModel: !info.Known,
		Endpoint:     epName,
	}
	compactEndpoint, _, compactUnusable := a.compactRoleFor(getenv, epName, ep.Model)
	msg.ShowDataFlowNotice = a.dataFlowNotice(epName, compactEndpoint, compactUnusable)
	say = msg.NoAPIKey || msg.UnknownModel || msg.ShowDataFlowNotice
	return msg, say, true
}

// onboardingRefreshMsg is the message SetMainEndpoint sends so the empty-session
// onboarding follows the new main endpoint: the state onboardingFor works out
// when it has something to say, and tui.OnboardingClearMsg when it does not, so
// a hint left over from the previous main is removed. The key is resolved
// through the lookup SetGetenv set.
func (a *App) onboardingRefreshMsg(epName string) tea.Msg {
	msg, say, ok := a.onboardingFor(epName, a.envLookup())
	if !ok || !say {
		return tui.OnboardingClearMsg{}
	}
	return msg
}

// Submit starts a real model-driven turn from the user's composer text.
//
// It resolves the active endpoint, builds a provider client, adapts it to
// agent.Model, assembles the system prompt, and hands everything to RunTurn.
// The conversation is preserved across calls so later turns retain context.
func (a *App) Submit(userText string, getenv func(string) string) {
	// Once the app has refused a new session it takes no prompt (D7): refuse before
	// any lock, model call or store is touched. The TUI has marked itself busy, and
	// a TurnErrorMsg is what makes it idle again.
	if r := a.Refused(); r != nil {
		a.sendRefusedTurn(r)
		return
	}
	if h := a.beforeSubmitLockHook; h != nil {
		h()
	}
	// opMu is held until RunTurn has registered its goroutine with inFlight,
	// so NewSession cannot Wait between the two. TryLock keeps a caller on the
	// Bubble Tea goroutine from freezing behind a NewSession that is waiting
	// for a turn to stop.
	//
	// The refusal below is sent without opMu, fenced to the generation read
	// after TryLock failed. If the holder is NewSession and has not bumped the
	// generation yet, the refusal is dropped if its delivery starts after the
	// bump; a delivery that starts before it is delivered, and the bump waits
	// for it. If the bump has already happened (NewSession holds opMu until it
	// returns), the refusal reads the new generation and is delivered into the
	// new session.
	if !a.opMu.TryLock() {
		a.sendAsyncSequenceFenced(a.currentGen(), []tea.Msg{tui.TurnErrorMsg{
			Kind:    "busy",
			Message: "A session operation is in progress. Try again in a moment.",
		}})
		return
	}
	defer a.opMu.Unlock()
	// The check above ran before the lock, and a /new that held opMu until just now
	// may have set the refused latch in between: check again, under the lock, so a
	// prompt that raced a refusal cannot reach the refused session (D7).
	if r := a.Refused(); r != nil {
		a.sendRefusedTurn(r)
		return
	}
	// Every message Submit sends from here on is fenced to this generation.
	// NewSession holds opMu across its bump, so it cannot change under us.
	gen := a.currentGen()

	// A manual compaction owns conv until it returns; a turn started now would
	// write the same Conversation.
	if a.isCompacting() {
		a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.TurnErrorMsg{
			Kind:    "busy",
			Message: "Compaction is running. Wait for it to finish, or press Esc to cancel it.",
		}})
		return
	}
	// The previous turn has not ended yet (a cancelled turn waiting for its git_commit
	// call, say). Refused here, before the store, the provider and the budget message,
	// so a refused prompt changes nothing; RunTurn checks again under its own lock and
	// that check is the guarantee.
	if a.turnIsOpen() {
		a.sendTurnOpenRefusal(gen)
		return
	}

	// ep.Model is the session's model override when one is set (mainEndpointConfig),
	// and every later read of the model in this turn uses it.
	epName, ep, ok := a.mainEndpointConfig()
	if !ok {
		a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.TurnErrorMsg{
			Kind:    "config",
			Message: fmt.Sprintf("unknown endpoint %q", epName),
		}})
		return
	}

	key, _ := ep.ResolveKey(getenv)
	if ep.NeedsKey() && key == "" {
		a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.TurnErrorMsg{
			Kind:    "auth",
			Message: fmt.Sprintf("no API key for endpoint %q (set %s or %s)", epName, "KIRSCH_"+ep.APIKeyEnv, ep.APIKeyEnv),
		}})
		return
	}

	// Ensure the session prompt is assembled exactly once. In production this is
	// already done in startupPostAttach; the guard lets tests call Submit without
	// first calling StartSession while still reading the context only once.
	a.StartSession(getenv)

	store, _, err := a.ensureStore()
	if err != nil {
		a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.TurnErrorMsg{
			Kind:    "session_store",
			Message: fmt.Sprintf("failed to open session store: %v", err),
		}})
		return
	}

	prov, err := a.buildProvider(epName, ep, key)
	if err != nil {
		a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.TurnErrorMsg{
			Kind:    "provider",
			Message: fmt.Sprintf("failed to build provider client: %v", err),
		}})
		return
	}

	pm := a.newProviderModel(epName, prov, ep)
	// getenv is the lookup that resolved main's key above; the fallback's key
	// resolves through it too.
	a.attachFallback(pm, getenv, epName, gen)

	info := a.modelInfo(ep.Model)

	sysStatic, sysDynamic := a.promptBlocks()
	ag := &agent.Agent{
		Model:         pm,
		MaxTokens:     info.MaxOutput,
		System:        sysStatic,
		SystemDynamic: sysDynamic,
		Recorder:      store, // RunTurn wraps it in the turn's commitRecorder
		Limits:        a.turnLimits(),
		Verify:        a.verify,
	}

	// The tool specs are part of the request size, so attach the executor before
	// estimating the budget. RunTurn will set the same field again.
	ag.Tools = &toolExecutor{app: a}

	// There is deliberately no overflow gate here. A request over budget may
	// still fit once compacted, so RunTurn owns the overflow decision: it
	// compacts first and refuses only when compaction cannot help.
	estimated := a.estimateRequest(userText, a.conv, ag.Tools)

	// Store the estimated and context window for /status display
	a.storeMu.Lock()
	a.lastEstimatedTokens = estimated
	a.lastContextWindow = info.ContextWindow
	a.storeMu.Unlock()

	// The session cost cap is checked here, once, before the turn starts: the
	// spent figure is read under storeMu, and a refused turn returns before
	// RunTurn, so nothing reaches the provider and the session file gets neither
	// a user.message nor a turn.started. Later rounds of a running turn are not
	// checked. The TUI has already marked itself busy and cleared the composer,
	// so the refusal ends with a TurnCompleteMsg, which is what makes it idle.
	a.storeMu.Lock()
	spent := a.sessionCostUSD
	a.storeMu.Unlock()
	if refused, estimate := costCapCheck(a.cfg.Session.MaxCostUSD, spent, info, estimated); refused {
		a.sendAsyncSequenceFenced(gen, []tea.Msg{
			tui.NoticeMsg{Text: costCapNotice(spent, a.cfg.Session.MaxCostUSD, estimate)},
			tui.TurnCompleteMsg{},
		})
		return
	}

	a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.BudgetMsg{
		EstimatedTokens: estimated,
		ContextWindow:   info.ContextWindow,
	}})

	compParams := compactionParams{
		estimatedTokens: estimated,
		contextWindow:   info.ContextWindow,
		modelID:         ep.Model,
		getenv:          getenv,
	}
	a.RunTurn(ag, a.conv, userText, compParams)
}

// sendRefusedTurn tells the frontend a prompt was refused because the app has
// refused a new session (D7), with the RefusedError's text, which names the hook.
// It is a turn error, so the TUI becomes idle again. It is fenced to the current
// generation and takes no lock, so it is safe from Submit before opMu is taken.
func (a *App) sendRefusedTurn(r *RefusedError) {
	a.sendAsyncSequenceFenced(a.currentGen(), []tea.Msg{tui.TurnErrorMsg{
		Kind:    "refused",
		Message: r.Error(),
	}})
}

// estimateRequest estimates the tokens of the request that would be built from
// the session system prompt, userText, conv and the tool definitions. Submit
// and RunTurn both go through it so the pre-turn and post-compaction figures
// cannot drift apart.
func (a *App) estimateRequest(userText string, conv *agent.Conversation, tools agent.Tools) int {
	return estimateTokens(a.promptState(), userText, conv, tools)
}

func (a *App) hasRG() bool {
	_, err := exec.LookPath("rg")
	return err == nil
}

func projectTypeName(types []workspace.ProjectType) string {
	if len(types) == 0 {
		return "unknown"
	}
	return string(types[0])
}

// defaultProviderBuilder constructs the real HTTP client for the endpoint's
// `api` (ep.APIName, through the adapter registry). It is a method so the
// client gets provider.retry_attempts and provider.request_timeout_seconds (an
// idle timeout) from the App's config.
func (a *App) defaultProviderBuilder(endpoint string, ep config.EndpointConfig, key, version, sessionID string, log *telemetry.Logger) (provider.Provider, error) {
	l := a.limits()
	// An auth none endpoint ignores api_key_env, so the adapters must not
	// advise setting it in a 401/403 message.
	keyEnv := ep.APIKeyEnv
	if !ep.NeedsKey() {
		keyEnv = ""
	}
	return providerRegistry().Build(ep.APIName(), provider.BuildOptions{
		Endpoint:      endpoint,
		BaseURL:       ep.BaseURL,
		Auth:          ep.Auth,
		APIKey:        key,
		KeyEnv:        keyEnv,
		PromptCaching: ep.PromptCaching,
		Version:       version,
		SessionID:     sessionID,
		MaxAttempts:   l.ProviderRetryAttempts,
		IdleTimeout:   time.Duration(l.ProviderRequestTimeoutSeconds) * time.Second,
		Logger:        log,
		HTTPClient:    a.offlineHTTPClient(), // nil with offline off: the adapters' own client
	})
}

// WorkspaceInfo returns the header data for the TUI.
func (a *App) WorkspaceInfo() tui.WorkspaceInfoMsg {
	types := a.ws.Types()
	names := make([]string, len(types))
	for i, t := range types {
		names[i] = string(t)
	}
	return tui.WorkspaceInfoMsg{
		Project: a.ws.Name(),
		Branch:  a.ws.Branch(),
		Dirty:   a.ws.IsDirty(),
		Types:   names,
	}
}

// currentGen returns the session generation messages are being fenced against.
// It does not take genMu (see the invariant on genMu), so it never blocks and
// is safe to call from the Update goroutine.
func (a *App) currentGen() uint64 {
	return a.sessionGen.Load()
}

// turnGen returns the generation carried by ctx (set by RunTurn),
// or the current generation when ctx carries none (a direct caller of Request
// or of the tool executor, as the tests are).
func (a *App) turnGen(ctx context.Context) uint64 {
	if g, ok := ctx.Value(turnGenKey{}).(uint64); ok {
		return g
	}
	return a.currentGen()
}

// bumpGeneration starts a new generation. It takes genMu for writing, so it
// waits for every delivery that passed its check under the old generation to
// be accepted by the TUI first; a delivery that starts afterwards fails its
// check and is dropped. For a sender that goes through deliverIfCurrent (send,
// sendAsyncSequenceFenced), messages from the old generation are therefore all
// either already queued ahead of anything NewSession's caller sends next, or
// never sent. Unfenced senders (sendAsyncSequence) get no such guarantee.
func (a *App) bumpGeneration() {
	a.genMu.Lock()
	a.sessionGen.Add(1)
	a.genMu.Unlock()
}

// deliverIfCurrent runs deliver only if gen is still the current generation.
// It holds genMu for reading across deliver, which is what lets bumpGeneration
// wait for a delivery that has passed the check: the check and the hand-over to
// the TUI are one step, so there is no window between them for the bump to fall
// into.
func (a *App) deliverIfCurrent(gen uint64, deliver func()) {
	a.genMu.RLock()
	defer a.genMu.RUnlock()
	if gen != a.sessionGen.Load() {
		return
	}
	deliver()
}

// outboxItem is one message waiting in the outbox. fenced items are delivered
// only while gen is still the current session generation; unfenced items belong
// to no session. done, when not nil, is closed once the item has been delivered,
// dropped by the fence, or abandoned because the root context was cancelled.
type outboxItem struct {
	msg    tea.Msg
	gen    uint64
	fenced bool
	done   chan struct{}
}

// outbox is the one FIFO queue every message for the TUI goes through, and so
// the thing that fixes the order the TUI sees them in: the order they were
// enqueued. One goroutine at a time drains it (drainOutbox), started by the
// enqueue that finds the queue idle and exiting when it finds the queue empty,
// so there is no resident goroutine and nothing to stop at shutdown. The zero
// value is ready to use.
type outbox struct {
	mu      sync.Mutex
	queue   []outboxItem
	running bool
	// wg counts the drain goroutine (zero or one). Tests wait on it to see that
	// the goroutine has exited, and CloseFrontend waits on it.
	wg sync.WaitGroup

	// The fields below serve headless shutdown (CloseFrontend); the TUI path never
	// sets them. closing, abandon, delivering and deliveringMsg are protected by mu.
	//
	// closing is set once, under mu, by CloseFrontend (or by App.Close on a
	// headless App that skipped it). From then on enqueue appends nothing and
	// starts no drain goroutine, so every wg.Add that will ever happen has happened
	// before a Wait begins.
	closing bool
	// abandon is set by CloseFrontend when its context ends with the drain still
	// running: drainOutbox then takes the rest of the queue without delivering it.
	abandon bool
	// delivering is true while the drain goroutine is inside deliverItem, and
	// deliveringMsg is the message it is delivering.
	delivering    bool
	deliveringMsg tea.Msg
	// lost counts items the headless frontend emits (HeadlessFrontend.Emits) that
	// were refused by enqueue after closing was set, or discarded by drainOutbox
	// because the root context was cancelled. CloseFrontend reports it.
	lost atomic.Int64
}

// rootDone returns the root context's Done channel, or nil (never ready) when
// the App has no root context.
func (a *App) rootDone() <-chan struct{} {
	if a.rootCtx == nil {
		return nil
	}
	return a.rootCtx.Done()
}

// enqueue appends items to the outbox, contiguously and in order, and starts
// the drain goroutine if none is running. It takes only the outbox's own mutex,
// for the length of an append, and never waits for delivery, so it is safe to
// call from the Bubble Tea event loop.
//
// It returns false when the outbox is closing (headless shutdown) and the items
// were refused: nothing is appended, no goroutine starts, nothing is added to the
// WaitGroup, and the done channel of each item that has one is closed, so a send
// that races the shutdown returns at once and its tool goroutine does not stay
// blocked. The items the headless frontend emits are counted in out.lost and
// logged at Warn, outside the mutex: a drop after CloseFrontend has returned is
// at least on record.
func (a *App) enqueue(items []outboxItem) bool {
	if a.tryEnqueue(items) {
		return true
	}
	a.refuse(items)
	return false
}

// tryEnqueue is enqueue's append. It returns false, doing nothing else, when the
// outbox is closing; the check and the append are one hold of out.mu. SendEvent
// calls it directly: it reports a refusal to its caller, so the item is not also
// counted in out.lost.
func (a *App) tryEnqueue(items []outboxItem) bool {
	a.out.mu.Lock()
	if a.out.closing {
		a.out.mu.Unlock()
		return false
	}
	a.out.queue = append(a.out.queue, items...)
	start := !a.out.running
	if start {
		a.out.running = true
		a.out.wg.Add(1)
	}
	a.out.mu.Unlock()
	if start {
		go a.drainOutbox()
	}
	return true
}

// refuse accounts for items that tryEnqueue turned away: it releases each
// waiting sender, and counts and logs those the headless frontend emits. It
// calls the frontend's Emits, which takes no lock, and holds no mutex of ours.
func (a *App) refuse(items []outboxItem) {
	for _, it := range items {
		if it.done != nil {
			close(it.done)
		}
	}
	h := a.hfe
	if h == nil {
		return
	}
	for _, it := range items {
		if h.Emits(it.msg) {
			a.out.lost.Add(1)
			a.log.Warn("event refused: the frontend is closing", "type", fmt.Sprintf("%T", it.msg))
		}
	}
}

// drainOutbox delivers the outbox's items one at a time, in order. It exits
// only when it finds the queue empty. Delivery stops once the root context is
// cancelled, but the goroutine keeps looping: it discards each remaining item,
// closing its done channel so a blocked send returns, and exits once the queue
// is empty. Checking for empty and clearing running happen under the same
// mutex that enqueue appends under, so an item enqueued after the last check
// starts a new drain goroutine instead of being stranded.
//
// For a headless App it also keeps the books CloseFrontend reads. It sets
// delivering under the mutex when it takes an item and clears it when the item's
// delivery has returned. A discarded item (root context cancelled) that the
// headless frontend emits is added to out.lost. When abandon is set it takes the
// rest of the queue, closes each item's done and exits without delivering them
// (CloseFrontend has counted them in ErrDrainIncomplete).
func (a *App) drainOutbox() {
	defer a.out.wg.Done()
	for {
		a.out.mu.Lock()
		if a.out.abandon {
			rest := a.out.queue
			a.out.queue = nil
			a.out.running = false
			a.out.mu.Unlock()
			for _, it := range rest {
				if it.done != nil {
					close(it.done)
				}
			}
			return
		}
		if len(a.out.queue) == 0 {
			a.out.queue = nil
			a.out.running = false
			a.out.mu.Unlock()
			return
		}
		it := a.out.queue[0]
		a.out.queue[0] = outboxItem{}
		a.out.queue = a.out.queue[1:]
		a.out.delivering = true
		a.out.deliveringMsg = it.msg
		a.out.mu.Unlock()

		select {
		case <-a.rootDone():
			if h := a.hfe; h != nil && h.Emits(it.msg) {
				a.out.lost.Add(1)
			}
		default:
			a.deliverItem(it)
		}

		a.out.mu.Lock()
		a.out.delivering = false
		a.out.deliveringMsg = nil
		a.out.mu.Unlock()
		if it.done != nil {
			close(it.done)
		}
	}
}

// deliverItem hands one item to the TUI: through deliverIfCurrent for a fenced
// item, directly for an unfenced one.
func (a *App) deliverItem(it outboxItem) {
	if !it.fenced {
		a.deliverOne(it.msg)
		return
	}
	gen := it.gen
	a.deliverIfCurrent(gen, func() { a.deliverOne(it.msg) })
}

// send delivers a message to the TUI, or drops it if there is nowhere to put
// it or if gen is no longer the current session generation (a /new has
// replaced the session the sender belongs to).
//
// The message goes through the outbox, so every message enqueued before it
// (sendAsyncSequenceFenced, sendAsyncSequence or another send) is delivered
// first, and send returns only once its own message has been accepted by the
// TUI, dropped by the generation check, or abandoned. That order is what keeps
// a tool card from overtaking the reply text that came before it.
//
// Delivery is abandoned once the root context is cancelled. Without that, a
// tool that finishes just as the user quits blocks forever handing its result
// to a program that has stopped reading.
//
// send is called by the tool executor's Invoke and by Request, never from the
// event loop.
func (a *App) send(gen uint64, msg tea.Msg) {
	if a.sendFn == nil && a.fe == nil {
		return
	}
	done := make(chan struct{})
	a.enqueue([]outboxItem{{msg: msg, gen: gen, fenced: true, done: done}})
	select {
	case <-done:
	case <-a.rootDone():
	}
}

// sendAsyncSequence queues multiple messages for the TUI, in order, without
// blocking the caller.
//
// It is called from Resolve, which runs on the event loop goroutine and
// must never block. A blocking send from Update would deadlock Bubble Tea:
// Update cannot return until send returns, but send waits for the event loop
// to read from an unbuffered channel, and the event loop cannot run until
// Update returns.
//
// The messages go into the outbox contiguously, so they arrive in the order
// given and in order relative to every other message queued before or after
// this call, whichever sender queued it. Giving each message (or each call) its
// own goroutine would let them race and arrive out of order.
//
// The non-blocking guarantee holds unconditionally, including when sendFn is
// set: sendAsyncSequence only appends to the outbox and returns, whether
// delivery goes through sendFn (tests) or the frontend's Send (production); the
// outbox's own goroutine does the delivering. An earlier version called sendFn
// synchronously on the caller's goroutine when set, which was safe for the
// mutex-and-append collector in app_test.go but not in general —
// internal/app/integration_test.go's driveTUI wires sendFn to an unbuffered
// channel read from the same goroutine that calls Resolve synchronously from
// Update, deliberately, to catch this class of deadlock (see its comment). A
// synchronous sendFn call from inside that call chain would deadlock the
// harness built to catch the bug this mission exists to fix.
//
// If the program is shutting down or no program is attached, messages are
// abandoned silently.
//
// NOTE: The outbox goroutine is not tracked by a.inFlight. Delivery stops at
// root-context cancel; the goroutine then discards what is queued and exits once
// the queue is empty (see drainOutbox).
func (a *App) sendAsyncSequence(msgs []tea.Msg) {
	a.sendSequence(msgs, 0, false)
}

// sendAsyncSequenceFenced is sendAsyncSequence with each message fenced to gen:
// a message is delivered only if gen is still the current session generation
// when its turn comes (see deliverIfCurrent), so what a cancelled turn still
// has queued never reaches the TUI's new session. A message that belongs to one
// session generation, so that it must be dropped when the session is replaced
// before it is delivered, goes through it with that generation; this includes a
// notice raised by a turn or a compaction. send is the fenced sender for callers
// that wait for delivery. sendAsyncSequence stays for messages that are not tied
// to a generation, for example the restore of a resumed session, approval
// resolutions, SendNotice and the startup onboarding.
func (a *App) sendAsyncSequenceFenced(gen uint64, msgs []tea.Msg) {
	a.sendSequence(msgs, gen, true)
}

// sendSequence is the body shared by sendAsyncSequence and
// sendAsyncSequenceFenced: it appends msgs to the outbox in order, fenced to
// gen when fenced is set, and returns without waiting for delivery.
func (a *App) sendSequence(msgs []tea.Msg, gen uint64, fenced bool) {
	if len(msgs) == 0 {
		return
	}
	if a.sendFn == nil && a.fe == nil {
		return
	}
	items := make([]outboxItem, len(msgs))
	for i, msg := range msgs {
		items[i] = outboxItem{msg: msg, gen: gen, fenced: fenced}
	}
	a.enqueue(items)
}

// deliverOne sends a single message via sendFn when a test has set one, or
// via the frontend's Send otherwise. It exists so deliverItem can call it
// uniformly from the outbox goroutine without branching on the delivery path at
// the call site, which is what let a synchronous sendFn branch creep in
// previously (see sendAsyncSequence's docblock).
func (a *App) deliverOne(msg tea.Msg) {
	if a.sendFn != nil {
		a.sendFn(msg)
		return
	}
	if a.fe != nil {
		a.fe.Send(msg)
	}
}

// SendNotice queues a non-blocking informational notice to the TUI. It is used
// for best-effort messages that do not require user action, such as explaining
// that a session resume fallback is happening.
func (a *App) SendNotice(text string) {
	a.sendAsyncSequence([]tea.Msg{tui.NoticeMsg{Text: text}})
}

// SendActivity queues a running-status event (a hook started or stopped) to the
// frontend, unfenced: it is status, not transcript content, and it must show
// while /new waits for a hook (milestone 8.5, D6, D12). It is safe to call from
// any goroutine and does not block.
func (a *App) SendActivity(act event.Activity) {
	a.sendAsyncSequence([]tea.Msg{act})
}

// sendFencedMsg queues one message fenced to gen, as sendAsyncSequenceFenced does
// for a sequence. It takes any message, so the hook host can send an event type
// without importing Bubble Tea (milestone 8.5, D12).
func (a *App) sendFencedMsg(gen uint64, msg any) {
	a.sendAsyncSequenceFenced(gen, []tea.Msg{msg})
}

// SendStatusWarning queues a persistent warning to the status bar. It is safe
// to call from outside the Bubble Tea event loop.
func (a *App) SendStatusWarning(text string) {
	a.sendAsyncSequence([]tea.Msg{tui.StatusWarningMsg{Text: text}})
}

// SetSendFn installs the function used to deliver messages to the TUI. It is
// provided for tests in packages that cannot access unexported fields and must
// not be used from production code.
func (a *App) SetSendFn(fn func(any)) {
	a.sendFn = fn
}

// BeginTurn starts a new turn context, cancelling any previous one.
func (a *App) BeginTurn() context.Context {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.turnStop != nil {
		a.turnStop()
	}
	ctx, cancel := context.WithCancel(a.rootCtx)
	a.turnCtx, a.turnStop = ctx, cancel
	return ctx
}

// CancelTurn cancels the in-flight turn. Safe to call when none is running.
//
// Wired now, with no model call to cancel, because cancellation retrofitted
// later is cancellation that does not work — the seams have to exist before
// anything long-running is threaded through them.
func (a *App) CancelTurn() {
	a.mu.Lock()
	stop := a.turnStop
	a.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// CommitSettling reports whether a git_commit call is running now. A turn cancelled
// while it is true does not end until the call has settled (turnCommits.finish), up
// to about 35 seconds, so the TUI reads it when Esc cancels a turn and, if it is
// true, stays busy and says why until the turn's ending message arrives. It reads an
// atomic, takes no lock and is safe on the Bubble Tea goroutine.
func (a *App) CommitSettling() bool {
	return a.commitsRunning.Load() > 0
}

// openTurn marks a turn open and reports true, or reports false, changing nothing,
// when one is open already. RunTurn calls it before BeginTurn; the turn's goroutine
// clears the mark with closeTurn. See turnOpen.
func (a *App) openTurn() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.turnOpen {
		return false
	}
	a.turnOpen = true
	return true
}

// closeTurn clears the mark openTurn set, so the next turn may start.
func (a *App) closeTurn() {
	a.mu.Lock()
	a.turnOpen = false
	a.mu.Unlock()
}

// turnIsOpen reports whether a turn is open (see turnOpen). Submit reads it to refuse
// early; RunTurn's openTurn is the check that holds.
func (a *App) turnIsOpen() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.turnOpen
}

// sendTurnOpenRefusal tells the frontend a prompt was refused because the previous
// turn has not ended, fenced to gen. It is a turn error of kind "busy", which makes
// the TUI idle again, and it says when the wait is for a git_commit call, so the user
// knows why. It takes no lock, so it is safe with or without opMu or mu held.
func (a *App) sendTurnOpenRefusal(gen uint64) {
	text := "The previous turn is still ending. Try again in a moment."
	if a.CommitSettling() {
		text = "The previous turn is still ending: it is waiting for its git_commit call to finish, which can take up to about 35 seconds. Try again then."
	}
	a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.TurnErrorMsg{Kind: "busy", Message: text}})
}

// RunTurn starts a real agent turn and streams the events it emits into TUI
// messages. It returns immediately; the turn runs on a background goroutine.
//
// The adapter keeps the TUI-implementation boundary: every agent.Event is
// translated into one of the plain-field messages in internal/tui/messages.go
// before it crosses into the Bubble Tea program. architecture.md §3.
//
// compParams carries the estimated token count and context window of the main
// model, which decide whether compaction runs before the turn, the main model's
// id, and the key lookup. The summary request goes where resolveCompaction
// sends it, which need not be the main model. Compaction runs on the turn's
// goroutine, after BeginTurn, so CancelTurn/Esc cancels it.
//
// After the Agent's turn returns, the goroutine waits for every git_commit call of
// the turn to settle and writes their session lines before turn.completed
// (turnCommits.finish, m8-d9 step 4d-f). A turn cancelled while a commit runs
// therefore sends its ending messages, and lets NewSession and WaitTurns go on,
// only once the commit's outcome is known; the wait is bounded by the tool.
//
// While that turn, or any turn, has not yet recorded turn.completed, RunTurn starts
// nothing: it sends a "busy" TurnErrorMsg (sendTurnOpenRefusal) and returns, without
// cancelling the open turn (step 4d-fp, review 5d-f W1). Before this rule a second
// RunTurn cancelled the running turn's context and started at once.
func (a *App) RunTurn(ag *agent.Agent, conv *agent.Conversation, userText string, compParams compactionParams) {
	// A refused app starts no turn, whoever calls this: before a turn context, a
	// goroutine or a model call exists (D7).
	if r := a.Refused(); r != nil {
		a.sendRefusedTurn(r)
		return
	}
	// One turn at a time, whoever calls this: a turn still ending (a cancelled turn
	// waiting in turnCommits.finish for its git_commit call) is neither overlapped nor
	// cancelled by a new one, and BeginTurn below is not reached. The check and the
	// set are one step under mu.
	if !a.openTurn() {
		a.sendTurnOpenRefusal(a.currentGen())
		return
	}
	ctx := a.BeginTurn()
	// Submit holds opMu here and NewSession holds it across its generation
	// bump, so this is the generation the turn really starts under.
	gen := a.currentGen()
	// The hook session is captured here too, beside the generation, while the
	// caller holds opMu and before the go statement: it is the session that was
	// live when the turn started, which the turn's tool-side hooks carry (D3a). Nil
	// when no hook is configured.
	hookSess := a.currentHookSession()

	a.mu.Lock()
	a.turnsLive++
	a.mu.Unlock()
	a.inFlight.Add(1)
	go func() {
		defer a.inFlight.Done()
		defer func() {
			a.mu.Lock()
			a.turnsLive--
			a.mu.Unlock()
		}()
		// endTurn clears turnOpen once. Every exit calls it after the turn's last
		// session line and before the ending messages are queued; the deferred call
		// covers a path that forgot to.
		turnEnded := false
		endTurn := func() {
			if !turnEnded {
				turnEnded = true
				a.closeTurn()
			}
		}
		defer endTurn()

		var textBlock, thinkingBlock int64
		callIDs := make(map[string]int64)
		ctx = context.WithValue(ctx, toolCallsKey{}, callIDs)
		ctx = context.WithValue(ctx, turnGenKey{}, gen)
		if hookSess != nil {
			ctx = withHookSession(ctx, hookSess)
		}

		// The agent must use the app-side tool executor so that tool calls
		// driven by the model send ToolStartedMsg / ToolCompletedMsg and are
		// correlated with the IDs allocated for EventToolCallStart.
		ag.Tools = &toolExecutor{app: a}

		a.storeMu.Lock()
		store := a.store
		a.storeMu.Unlock()

		// Compaction runs here, on the turn goroutine after BeginTurn, so a
		// cancel reaches it, and before RecordTurnStarted, so the log reads
		// compaction.applied then turn.started. RunTurn owns the overflow
		// decision: Submit does not gate on the budget.
		//
		// Threshold is 75% of (contextWindow - outputReserve).
		budget := compParams.contextWindow - outputReserve
		if budget < 0 {
			budget = 0
		}
		threshold := budget * a.limits().CompactionTriggerPercent / 100

		if compParams.estimatedTokens > threshold {
			// The trigger above is measured against the main model's window.
			// The summary goes to the compact role's endpoint, or to the main
			// model when that endpoint cannot take it (amendment 109 (2), (5)).
			getenv := compParams.getenv
			if getenv == nil {
				getenv = a.envLookup()
			}
			target := a.resolveCompaction(getenv, ag.Model, compParams.modelID, conv)
			// Announce compaction only when there is something to compact, so
			// the nothing-to-compact path does not flash the status.
			// resolveCompaction sets a notice only when there is something to
			// compact, and it is handed to the outbox here, before the summary
			// request is sent.
			if _, _, ok := session.PlanCompactionLimits(conv.Messages, a.compactionLimits()); ok {
				announce := []tea.Msg{tui.CompactingMsg{}}
				if target.notice != "" {
					announce = []tea.Msg{tui.NoticeMsg{Text: target.notice}, tui.CompactingMsg{}}
				}
				a.sendAsyncSequenceFenced(gen, announce)
			}
			comp, err := a.runCompaction(ctx, target.model, conv, target.maxTokens)
			// Record before the switch: the summary call is billed whether or
			// not the compaction was applied.
			a.recordCompactionUsage(gen, comp, answeredModel(target.model, target.modelID))
			a.recordCompactionQuota(gen, comp, target)
			switch {
			case errors.Is(err, context.Canceled):
				// Cancelled: runCompaction returned before touching conv or
				// the store. The turn is not started.
				endTurn()
				a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.TurnCancelledMsg{}})
				a.flushStore(gen, store)
				return
			case errors.Is(err, session.ErrNothingToCompact):
				if compParams.estimatedTokens <= budget {
					// Above the threshold but within budget: proceed.
					break
				}
				endTurn()
				a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.TurnErrorMsg{
					Kind:    "context_overflow",
					Message: "The request exceeds the model's context window.",
					Detail: fmt.Sprintf(
						"Estimated %d tokens against a budget of %d after the %d-token output reserve, and there is nothing to compact. Start a new session with /new.",
						compParams.estimatedTokens, budget, outputReserve),
				}})
				a.flushStore(gen, store)
				return
			case err != nil:
				endTurn()
				a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.TurnErrorMsg{
					Kind:    "context_overflow",
					Message: "Compaction failed. The request exceeds the model's context window.",
					Detail: fmt.Sprintf(
						"Compaction failed: %v. Start a new session with /new.", err),
				}})
				a.flushStore(gen, store)
				return
			default:
				// runCompaction replaced conv.Messages and recorded
				// compaction.applied. Tell the header now, so it is right
				// even if the compacted request is still too large.
				a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.SessionCompactedMsg{}})
				newEstimated := a.estimateRequest(userText, conv, ag.Tools)
				if newEstimated > budget {
					endTurn()
					a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.TurnErrorMsg{
						Kind:    "context_overflow",
						Message: "The compacted request still exceeds the model's context window.",
						Detail: fmt.Sprintf(
							"Estimated %d tokens after compaction against a budget of %d. Start a new session with /new.",
							newEstimated, budget),
					}})
					a.flushStore(gen, store)
					return
				}
				// Update the stored estimate for /status display
				a.storeMu.Lock()
				a.lastEstimatedTokens = newEstimated
				a.lastContextWindow = compParams.contextWindow
				a.storeMu.Unlock()
				a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.BudgetMsg{
					EstimatedTokens: newEstimated,
					ContextWindow:   compParams.contextWindow,
				}})
			}
		}

		turn := int(a.turnCount.Add(1))
		if store != nil {
			store.RecordTurnStarted(turn)
		}
		// The turn's git_commit calls and their session lines (commit_record.go):
		// Invoke finds the turnCommits in ctx, the wrapped Recorder writes the lines
		// of each round after its tool results, and finish below writes the rest
		// once every call has settled. The turn number and the store are this turn's,
		// fixed here, so a line can carry no other.
		commits := newTurnCommits(store, turn, &a.commitsLive, &a.commitsRunning)
		ctx = withTurnCommits(ctx, commits)
		if ag.Recorder != nil {
			ag.Recorder = &commitRecorder{next: ag.Recorder, commits: commits}
		}

		var cutOff cutOffTracker
		mainName := a.mainEndpoint()
		emit := func(ev agent.Event) {
			// The nudge's session line is queued first, then its message, so the
			// line comes before the turn.completed line that RecordTurnCompleted
			// queues after Turn returns. It is queued, not flushed, and returns no
			// error (m8-d8 section 4).
			if ev.Type == agent.EventNudge && store != nil {
				store.RecordNudge(turn, ev.Patches, a.verifyCommand())
			}
			// One call per event: the event's messages enter the outbox
			// together and in order, behind everything sent before them.
			a.sendAsyncSequenceFenced(gen, a.turnEventMsgs(ev, &textBlock, &thinkingBlock, callIDs, answeredModel(ag.Model, compParams.modelID), &cutOff, ag.MaxTokens))
			// The quota ledger comes after the event is queued, so the append
			// does not hold up the usage display. It does run on this turn
			// goroutine, after the call's stream has ended: under lock contention
			// it can delay the turn's next step (a tool run, the next model
			// request or the turn's end) by up to about 1s. The call is counted
			// against the endpoint that served it: main, or the fallback when
			// main failed.
			if ev.Type == agent.EventUsage && ev.Usage != nil {
				a.recordQuotaCall(gen, *ev.Usage, answeredEndpoint(ag.Model, mainName))
			}
		}

		err := ag.Turn(ctx, conv, userText, emit)
		// On every return of Turn, a cancel, a loop stop or any error included: wait
		// for the turn's git_commit calls to settle and write the lines still queued,
		// before turn.completed. A cancelled turn's commit can still be made (design
		// 3.6), and the agent does not wait for the tool's goroutine, so this wait is
		// what puts its line in this turn. It delays the turn's ending messages only
		// while a git_commit call is still running.
		commits.finish()

		var status string
		var final []tea.Msg
		switch {
		case err == nil:
			status = "success"
			final = []tea.Msg{tui.TurnCompleteMsg{}}
		case errors.Is(err, context.Canceled):
			status = "cancelled"
			final = []tea.Msg{tui.TurnCancelledMsg{}}
		case errors.Is(err, agent.ErrLoopRejected):
			// The user rejected a loop card, so a repeated call did not run.
			// That is a stop, not a failure: a notice card, then the
			// cancelled ending, and no error card.
			status = "cancelled"
			final = []tea.Msg{tui.NoticeMsg{Text: loopRejectedNotice}, tui.TurnCancelledMsg{}}
		default:
			status = "error"
			final = []tea.Msg{tui.TurnErrorMsg{
				Kind:    turnErrorKind(err),
				Message: err.Error(),
				Detail:  turnErrorDetail(err),
			}}
		}
		if store != nil {
			store.RecordTurnCompleted(status)
		}
		// After turn.completed, so the next turn's turn.started follows it, and before
		// the ending message, so a frontend that submits on it is not refused.
		endTurn()

		a.sendAsyncSequenceFenced(gen, final)
		a.flushStore(gen, store)
	}()
}

// flushStore flushes store, if there is one, and reports a failure to the TUI
// as an ErrorMsg fenced to gen. RunTurn calls it on every exit, including the
// early returns of the compaction block, so a compaction.applied event is
// never left unflushed; ManualCompact and ClearGrants call it too.
func (a *App) flushStore(gen uint64, store *session.Store) {
	if store == nil {
		return
	}
	if flushErr := store.Flush(); flushErr != nil {
		a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.ErrorMsg{
			Kind:    "session_store",
			Message: fmt.Sprintf("Failed to flush session log: %v", flushErr),
		}})
	}
}

// recordCompactionUsage records the usage a compaction's summary call reported
// and sends the new session totals to the status bar (m4-d9), so the automatic
// and the manual compaction paths both update it. comp is what runCompaction
// returned alongside its error: non-nil on every failure after the model call
// began, carrying Usage only (or, on a cancel after the summary arrived, Usage
// plus an unapplied Messages). A nil comp or an all-zero Usage records and sends
// nothing. The SessionUsageMsg it sends is fenced to gen.
func (a *App) recordCompactionUsage(gen uint64, comp *session.Compaction, modelID string) {
	if comp == nil || !comp.Usage.Nonzero() {
		return
	}
	a.recordUsageCall(comp.Usage, modelID, true)
	a.sendAsyncSequenceFenced(gen, []tea.Msg{a.buildSessionUsageMsg(modelID)})
}

// recordCompactionQuota appends a compaction's summary call to the quota ledger,
// under the endpoint that served it: target.endpoint, the compact endpoint or main,
// or main's fallback when main failed and the fallback answered. Like
// recordCompactionUsage it records whenever the call reported usage, whether or not
// the compaction was applied, and records nothing for a nil comp or an all-zero
// Usage. The status bar's quota gauge is refreshed after it, as recordQuotaCall
// does, fenced to gen.
func (a *App) recordCompactionQuota(gen uint64, comp *session.Compaction, target compactTarget) {
	if comp == nil || !comp.Usage.Nonzero() {
		return
	}
	a.recordQuotaCall(gen, comp.Usage, answeredEndpoint(target.model, target.endpoint))
}

// buildSessionUsageMsg builds a SessionUsageMsg from the current session totals.
// Used after both turn and compaction usage events to update the status bar (m4-d9).
//
// The cost is the running session cost, not the cumulative tokens priced at
// modelID's rates. In a session started in this process it is the sum of the
// per-call costs; recordUsage adds each of those same figures to usage.json as
// well, which also holds other sessions' totals. After ResumeLastSession it
// starts from the log's summed tokens priced once at the model in use at
// resume, with per-call costs added after; for a session that switched models
// before the resume that base differs from the sum of its per-call costs.
// CostState and ModelKnown describe modelID, the model that answered the call
// just recorded: the configured model, or the fallback's when it answered.
func (a *App) buildSessionUsageMsg(modelID string) tui.SessionUsageMsg {
	a.storeMu.Lock()
	in, out := a.sessionTokensIn, a.sessionTokensOut
	read, write := a.sessionTokensRead, a.sessionTokensWrite
	cost := a.sessionCostUSD
	a.storeMu.Unlock()

	return sessionUsageMsgFor(in, out, read, write, cost, a.lookupModel(modelID))
}

// sessionUsageMsgFor builds a SessionUsageMsg from the given totals. CostState
// and ModelKnown describe modelInfo, the catalog's row for the active model. It
// takes no lock, so ResumeLastSession, which already holds storeMu, can use it
// where buildSessionUsageMsg would deadlock.
func sessionUsageMsgFor(in, out, read, write int64, cost float64, modelInfo model.ModelInfo) tui.SessionUsageMsg {
	return tui.SessionUsageMsg{
		TokensIn:   int(in),
		TokensOut:  int(out),
		CacheRead:  int(read),
		CacheWrite: int(write),
		CostUSD:    cost,
		CostState:  model.CostState(modelInfo.Pricing),
		ModelKnown: modelInfo.Known,
	}
}

// recordUsage records one model call's usage in three places: the session store
// (a usage event), the TUI session totals that /status reads, and, when a
// layout is present, usage.json with the cost for modelID. The same per-call
// cost is added to the running session cost that buildSessionUsageMsg reports,
// on top of whatever base the session started with: zero, or the priced log
// totals ResumeLastSession seeded.
//
// Turn calls and compaction calls both come through here, so the totals count
// every billed call. The header's per-call token figure is a separate message
// (tui.UsageMsg) that only turns send.
//
// A failed usage.json update is logged at Warn and dropped. So is the move of a
// corrupt usage.json: session.AddUsage reports it through its first return
// value, because that package must not write to the terminal.
//
// This is the turn-call form: the call also feeds the cache-waste figure.
// recordCompactionUsage records a summary call with recordUsageCall instead.
func (a *App) recordUsage(usage agent.Usage, modelID string) {
	a.recordUsageCall(usage, modelID, false)
}

// cacheWasteCost prices tokens of re-written cache at modelInfo: tokens × (cache
// write price − cache read price) / 1e6, never below zero. A flat or unknown
// model has no price, so it returns 0.
//
// The floor is for a model whose write price is at or below its read price
// (minimax-m3 writes at 0): the rewrite still counts in the token and call
// figures, but it costs nothing extra, so it adds $0.00 and never subtracts. The
// live path calls this per call, so a cheap rewrite adds 0; the resume path
// calls it once on the summed tokens, which has the same sign as each call's
// price because the rate is one number for all of them.
func cacheWasteCost(modelInfo model.ModelInfo, tokens int64) float64 {
	if modelInfo.Pricing != model.PricingPerToken {
		return 0
	}
	cost := float64(tokens) * (modelInfo.CacheWritePerMTok - modelInfo.CacheReadPerMTok) / 1e6
	if cost < 0 {
		return 0
	}
	return cost
}

// cacheWasteStatusLine is the cache-waste part of /status, worded for the TUI as
// "$0.03 (3 calls)", or for a flat or unknown model, which has no price, as
// "1200 tokens (3 calls)". n counts the model calls that wrote cache after the
// session's first; a tool loop's calls each count. cacheTokens is the cache read
// plus write of the main role's turn calls only, not of compaction summaries:
// with none, the endpoint caches nothing for the turns (openai-chat,
// prompt_caching off, no turn call yet, or only a compaction cached) and the
// part is empty, which omits it.
func cacheWasteStatusLine(pricing model.Pricing, cacheTokens, wasteTokens, wasteCalls int64, wasteUSD float64) string {
	if cacheTokens <= 0 && wasteTokens <= 0 {
		return ""
	}
	calls := fmt.Sprintf("(%d calls)", wasteCalls)
	if wasteCalls == 1 {
		calls = "(1 call)"
	}
	if pricing == model.PricingPerToken {
		return fmt.Sprintf("$%.2f %s", wasteUSD, calls)
	}
	return fmt.Sprintf("%d tokens %s", wasteTokens, calls)
}

// resetCacheWasteLocked zeroes the session's cache-waste figures, for a new
// session or the start of a resume. The caller holds storeMu.
func (a *App) resetCacheWasteLocked() {
	a.sessionTurnCalls = 0
	a.sessionTurnCacheTokens = 0
	a.sessionWasteTokens = 0
	a.sessionWasteCalls = 0
	a.sessionWasteUSD = 0
}

// recordUsageCall is recordUsage with compaction saying whether the call was a
// compaction summary. A summary's usage event is marked in the session log, and
// the call is neither the session's first call nor cache waste: it sends a
// different system prompt, so the cache it writes is not a rewrite of the turns'.
//
// A turn call after the session's first that writes cache (cache_write above
// zero) is counted as waste: those tokens were written again, whatever the cause
// (a model switch, a fallback endpoint's first write, an expired cache, a change
// to the dynamic block), and not every cause is one that a read could have
// avoided. The first turn call's write is the cache's first write, never waste.
func (a *App) recordUsageCall(usage agent.Usage, modelID string, compaction bool) {
	modelInfo := a.lookupModel(modelID)
	costUSD, costOK := modelInfo.Cost(
		int64(usage.InputTokens),
		int64(usage.OutputTokens),
		int64(usage.CacheReadTokens),
		int64(usage.CacheWriteTokens),
	)

	a.storeMu.Lock()
	store := a.store
	layout := a.layout
	a.sessionTokensIn += int64(usage.InputTokens)
	a.sessionTokensOut += int64(usage.OutputTokens)
	a.sessionTokensRead += int64(usage.CacheReadTokens)
	a.sessionTokensWrite += int64(usage.CacheWriteTokens)
	if costOK {
		a.sessionCostUSD += costUSD
	}
	if !compaction {
		if a.sessionTurnCalls > 0 && usage.CacheWriteTokens > 0 {
			a.sessionWasteTokens += int64(usage.CacheWriteTokens)
			a.sessionWasteCalls++
			a.sessionWasteUSD += cacheWasteCost(modelInfo, int64(usage.CacheWriteTokens))
		}
		a.sessionTurnCalls++
		a.sessionTurnCacheTokens += int64(usage.CacheReadTokens) + int64(usage.CacheWriteTokens)
	}
	a.storeMu.Unlock()

	if store != nil {
		if compaction {
			store.RecordCompactionUsage(usage)
		} else {
			store.RecordUsage(usage)
		}
	}
	if layout != nil {
		recovered, err := session.AddUsage(
			layout.Root,
			int64(usage.InputTokens),
			int64(usage.OutputTokens),
			int64(usage.CacheReadTokens),
			int64(usage.CacheWriteTokens),
			costUSD,
			costOK,
			time.Now().UTC(),
		)
		if recovered != "" {
			a.log.Warn("recovered from corrupt usage.json", "moved_to", recovered)
		}
		if err != nil {
			a.log.Warn("usage update failed", "error", err)
		}
	}
}

// adaptTurnEvent translates a single agent.Event into TUI messages. It mutates
// the adapter state (text/thinking block IDs and the provider-call-id map) so
// deltas for the same block reuse the transcript item they created.
func (a *App) adaptTurnEvent(ev agent.Event, textBlock, thinkingBlock *int64, callIDs map[string]int64, modelID string) []tea.Msg {
	switch ev.Type {
	case agent.EventTextDelta:
		if *textBlock == 0 {
			*textBlock = a.nextID.Add(1)
		}
		return []tea.Msg{tui.AssistantTextDeltaMsg{BlockID: *textBlock, Delta: ev.Text}}

	case agent.EventThinkingDelta:
		if *thinkingBlock == 0 {
			*thinkingBlock = a.nextID.Add(1)
		}
		return []tea.Msg{tui.ThinkingDeltaMsg{BlockID: *thinkingBlock, Delta: ev.Text}}

	case agent.EventThinkingDone:
		// The TUI card already shows the streamed deltas; the conversation stores the
		// authoritative final block because assembly.accept replaces the delta-built
		// block with the EventThinkingDone payload. Display fidelity and conversation
		// fidelity are deliberately separate, so no display message is needed.
		return nil

	case agent.EventToolCallStart:
		if ev.ToolCall == nil {
			return nil
		}
		id := a.nextID.Add(1)
		callIDs[ev.ToolCall.ID] = id
		return []tea.Msg{tui.ToolStartedMsg{
			ID:     id,
			Name:   ev.ToolCall.Name,
			Target: describeToolCallInput(ev.ToolCall.Input),
		}}

	case agent.EventToolCallDelta:
		// The agent forwards partial tool-call input, but the complete call
		// and its result are handled by EventToolCallEnd and the agent's
		// Tools implementation. No TUI update for a partial input fragment.
		return nil

	case agent.EventToolCallEnd:
		// The complete call has arrived, with its full input. The start event
		// did not carry the input (the Anthropic decoder's startTool sends the
		// call's ID and name only), so the card was made with no target; this
		// gives it one before the tool runs. describeToolCallInput decodes the
		// input for describeInput, the one function that turns a call's input
		// into a target, sanitised. The tool's execution and its
		// ToolCompletedMsg are produced by the agent.Tools adapter (toolExecutor),
		// which owns the result. A call with no start event, or whose input
		// names no target (apply_patch's does not), sends nothing.
		if ev.ToolCall == nil {
			return nil
		}
		id, ok := callIDs[ev.ToolCall.ID]
		target := describeToolCallInput(ev.ToolCall.Input)
		if !ok || target == "" {
			return nil
		}
		return []tea.Msg{tui.ToolTargetMsg{ID: id, Target: target}}

	case agent.EventMessageDone:
		// A block boundary: the next assistant text or thinking stream starts
		// a new transcript item.
		*textBlock, *thinkingBlock = 0, 0
		return nil

	case agent.EventUsage:
		if ev.Usage == nil {
			return nil
		}

		// recordUsage also adds the call to the session totals.
		a.recordUsage(*ev.Usage, modelID)

		return []tea.Msg{
			tui.UsageMsg{
				InputTokens:      ev.Usage.InputTokens,
				OutputTokens:     ev.Usage.OutputTokens,
				CacheReadTokens:  ev.Usage.CacheReadTokens,
				CacheWriteTokens: ev.Usage.CacheWriteTokens,
			},
			a.buildSessionUsageMsg(modelID),
		}

	case agent.EventError:
		// Turn returns the same error after the stream ends, so we surface it as
		// TurnErrorMsg from the final return path rather than duplicating it here.
		return nil

	case agent.EventNudge:
		// The verify-before-done nudge (m8-d8). The message is event.Nudge itself,
		// which both frontends receive: the headless frontend writes it as a nudge
		// line, and the TUI draws it as a notice card (NudgeMsg, nudgeText). The
		// command is a copy of the operator's global
		// [verify] test_command, never nil, so the stream line holds [] when none is
		// set. Nothing the model wrote reaches the message.
		return []tea.Msg{event.Nudge{
			Reason:  nudgeReasonUnverifiedPatches,
			Patches: ev.Patches,
			Command: a.verifyCommand(),
		}}
	}

	return nil
}

// nudgeReasonUnverifiedPatches is the Reason of an event.Nudge: patches were
// applied and no command ran to an exit after them. It is the only reason today.
const nudgeReasonUnverifiedPatches = "unverified_patches"

// verifyCommand returns a copy of the configured verify test command (the global
// [verify] test_command), as a non-nil slice: empty when none is configured. The
// copy keeps a message or a session line from sharing the config's backing array.
func (a *App) verifyCommand() []string {
	return append([]string{}, a.cfg.Verify.TestCommand...)
}

// turnEventMsgs returns the TUI messages for one agent event of a turn, in the
// order RunTurn queues them (and the outbox delivers them): first what
// adaptTurnEvent makes, then the cut-off notice when the event ends a message
// that stopped at the output limit. The notice comes second so that the tool id
// adaptTurnEvent allocates for a ToolCallStart is in callIDs when the tracker
// reads it. maxTokens is the limit sent with the turn's requests
// (agent.Agent.MaxTokens).
func (a *App) turnEventMsgs(ev agent.Event, textBlock, thinkingBlock *int64, callIDs map[string]int64, modelID string, cutOff *cutOffTracker, maxTokens int) []tea.Msg {
	msgs := a.adaptTurnEvent(ev, textBlock, thinkingBlock, callIDs, modelID)
	return append(msgs, cutOff.observe(ev, callIDs, maxTokens)...)
}

// cutOffNoticeText is the transcript notice for a reply that stopped at the
// output limit (ui-spec §3.7). The notice card draws the leading bullet itself.
// maxTokens is the limit sent with the request; zero means none was recorded,
// and the count is left out.
func cutOffNoticeText(maxTokens int) string {
	if maxTokens <= 0 {
		return "reply cut off — output limit reached"
	}
	return fmt.Sprintf("reply cut off — output limit reached (%d tokens)", maxTokens)
}

// cutOffTracker turns the end of a model message that stopped at the output
// limit into a notice for the TUI. It exists because of event order: a
// message's ToolCallStart events, and so its tool cards, come before its
// MessageDone, which is the first event to carry the stop reason. The notice
// therefore has to be placed before the message's first tool card rather than
// appended. The zero value is ready; one tracker serves one turn.
type cutOffTracker struct {
	// firstTool is the app-side id of the first tool started by the message
	// in progress, or zero when it has started none.
	firstTool int64
}

// observe is called with every agent event of a turn, after adaptTurnEvent has
// handled it. callIDs maps provider call ids to the app-side tool ids that
// adaptTurnEvent allocated; maxTokens is the limit sent with the turn's
// requests. It returns the notice for a MessageDone whose stop reason is
// max_tokens and nothing for any other event.
func (c *cutOffTracker) observe(ev agent.Event, callIDs map[string]int64, maxTokens int) []tea.Msg {
	switch ev.Type {
	case agent.EventToolCallStart:
		if ev.ToolCall != nil && c.firstTool == 0 {
			c.firstTool = callIDs[ev.ToolCall.ID]
		}
	case agent.EventMessageDone:
		first := c.firstTool
		c.firstTool = 0
		if ev.StopReason == string(provider.StopMaxTokens) {
			return []tea.Msg{tui.NoticeMsg{Text: cutOffNoticeText(maxTokens), BeforeTool: first}}
		}
	case agent.EventTextDelta, agent.EventThinkingDelta, agent.EventThinkingDone,
		agent.EventToolCallDelta, agent.EventToolCallEnd, agent.EventUsage, agent.EventError,
		agent.EventNudge:
		// Nothing to track: only the start of a tool call and the end of the
		// message matter to the notice.
	}
	return nil
}

// describeToolCallInput extracts a one-line target from a tool call's JSON input.
func describeToolCallInput(input json.RawMessage) string {
	var decoded map[string]any
	if err := json.Unmarshal(input, &decoded); err != nil {
		return ""
	}
	return describeInput(decoded)
}

// turnErrorKind maps agent sentinel errors to the plain strings the TUI renders.
func turnErrorKind(err error) string {
	switch {
	case errors.Is(err, agent.ErrMaxTurnsExceeded):
		return "max_turns_exceeded"
	case errors.Is(err, agent.ErrContextOverflow):
		return "context_overflow"
	default:
		return "turn_error"
	}
}

// turnErrorDetail returns a human-readable detail line for a turn error.
func turnErrorDetail(err error) string {
	switch {
	case errors.Is(err, agent.ErrMaxTurnsExceeded):
		return "The model kept requesting tools without producing a final answer."
	case errors.Is(err, agent.ErrContextOverflow):
		return "The assembled request exceeded the model's context window."
	default:
		return ""
	}
}

// canApproveForSession determines whether a session-scope grant is possible
// by consulting policy and the sessionGrantsDisabled flag. Both the operation
// type AND the specific argv must be acceptable, and session grants must not
// be disabled (e.g. by concurrent instance contention).
func (a *App) canApproveForSession(op policy.Operation, argv []string) bool {
	pol := a.policy() // read once, so both answers come from one policy
	return !a.sessionGrantsDisabled &&
		pol.CanApproveForSession(op) &&
		pol.CanGrant(op, argv)
}

// Request asks the user for approval, blocking until the user responds or a
// context is cancelled. It is called only from tool goroutines, never from
// Update or View. It sends ApprovalRequestedMsg to the TUI and waits for
// Resolve to be called. It returns the approval outcome and any grant error
// that occurred (nil if the approval was not for a session grant, or if the
// grant succeeded).
func (a *App) Request(ctx context.Context, req ApprovalRequest) (ApprovalOutcome, error) {
	// If the caller supplied an ID (e.g. mapped from a tool invocation), use it;
	// otherwise allocate a fresh approval ID. This keeps direct callers and the
	// tool adapter in the same ID space while preserving test callers that pass 0.
	id := req.ID
	if id == 0 {
		id = a.approveID.Add(1)
	}

	app := &approval{
		id:        id,
		decision:  make(chan ApprovalOutcome, 1), // buffered: capacity 1
		argv:      req.Argv,
		operation: req.Operation,
		cwd:       req.Cwd,
		changes:   req.Changes,
		commit:    req.Commit,
	}

	// Calculate whether session approval is possible by consulting policy.
	// Both the operation type AND the specific argv must be acceptable.
	// If session grants are disabled (e.g. because another instance is running),
	// session approval is never offered.
	canApproveForSession := a.canApproveForSession(req.Operation, req.Argv)

	// Compute display strings for the card
	var subject, grantScope string
	description := req.Description
	var detail []string
	var diffFilename string
	var diffLines []string
	var diffAdded, diffRemoved int

	switch req.Operation {
	case policy.OperationPatch:
		subject, detail = formatPatchDisplay(req.Changes)
		diffFilename, diffLines, diffAdded, diffRemoved = computeDiffDisplay(req.Changes)
	case policy.OperationCommand:
		subject, grantScope = formatCommandDisplay(req.Argv)
		detail = formatCommandDetail(req.Description, req.Argv)
	case policy.OperationCommit:
		// The card's title is the commit's own ("Commit N files to <branch>"); no grant
		// scope and no diff, and canApproveForSession is false (policy refuses it).
		description, subject, detail = formatCommitDisplay(req.Commit)
	case policy.OperationUnspecified:
		// Unspecified operation should not occur in practice.
	}

	return a.askApproval(ctx, app, tui.ApprovalRequestedMsg{
		ToolID:               tool.ToolIDFrom(ctx),
		Description:          description,
		Kind:                 kindString(req.Operation),
		CanApproveForSession: canApproveForSession,
		Subject:              subject,
		Detail:               detail,
		GrantScope:           grantScope,
		Argv:                 req.Argv,
		DiffFilename:         diffFilename,
		DiffLines:            diffLines,
		DiffAdded:            diffAdded,
		DiffRemoved:          diffRemoved,
	})
}

// askApproval is the machinery Request and ApproveLoop share. It records app
// in the approvals map under app.id, so that Resolve finds it, sets msg.ID to
// app.id, so the TUI keys the card by the same ID, and sends msg to the TUI,
// fenced to the turn generation ctx carries. It then blocks until the
// user's decision arrives on app.decision, ctx finishes (the user pressed Esc)
// or the root context finishes (the process is shutting down). The approvals
// entry is removed on every return. A finished ctx or root context
// gives ApprovalOutcomeCancelled and a nil error; the decision case returns the
// outcome Resolve sent and the grant error it recorded, if any.
func (a *App) askApproval(ctx context.Context, app *approval, msg tui.ApprovalRequestedMsg) (ApprovalOutcome, error) {
	id := app.id
	msg.ID = id

	a.approveMu.Lock()
	a.approvals[id] = app
	a.approveMu.Unlock()

	a.send(a.turnGen(ctx), msg)

	// A headless frontend answers for itself: there is no card. send has returned,
	// so the request has been delivered (or dropped), and Decide, which never
	// blocks on output, answers through Resolve. Resolve is non-blocking and
	// idempotent, and app.decision is registered above, so the select below
	// returns at once. The TUI path leaves hfe nil and is unchanged: fileAnswer is
	// reached here and nowhere else, so the TUI never consults the approval file.
	//
	// The App computes the answer (the file's, or the zero denial when no file is
	// set) and hands it to Decide with the request. The frontend records it and may
	// only keep it or tighten it; approvalOutcomeFor holds every frontend to that,
	// whatever it returns.
	if h := a.hfe; h != nil {
		answer := a.fileAnswer(ctx, app)
		d := h.Decide(msg, answer)
		outcome := approvalOutcomeFor(answer, d)
		if answer.Verdict != event.ApprovalOnce && d.Verdict != event.ApprovalDeny {
			// A frontend that returns more than the answer allowed breaks the seam's
			// contract. The request is denied whatever it returned; say so in the log.
			a.log.Warn("approval: the frontend loosened a denial; it is denied", "id", id)
		}
		if outcome == ApprovalOutcomeOnce {
			// Say where an approval came from before it is acted on, so the
			// command's or the patch's hook payload reads policy-file or decider,
			// never manual or session (D4, D12 A2). An empty Source reads as decider.
			// Only an approval is reported, and only one that stands. The origin is
			// the App's own answer's, not the frontend's returned decision: the
			// answer is what approved the request (approvalOutcomeFor needs it to
			// allow), so what the hook payload says cannot depend on what a frontend
			// chose to write in its Source (review 7b, S4).
			reportApprovalOrigin(ctx, answer)
		}
		a.Resolve(id, outcome)
	}

	select {
	case outcome := <-app.decision:
		a.approveMu.Lock()
		grantErr := app.grantError
		delete(a.approvals, id)
		a.approveMu.Unlock()
		return outcome, grantErr
	case <-ctx.Done():
		a.approveMu.Lock()
		delete(a.approvals, id)
		a.approveMu.Unlock()
		return ApprovalOutcomeCancelled, nil
	case <-a.rootCtx.Done():
		a.approveMu.Lock()
		delete(a.approvals, id)
		a.approveMu.Unlock()
		return ApprovalOutcomeCancelled, nil
	}
}

// Resolve records a user's decision on an approval. It must never block.
// It is called from Update when the user presses y/a/n or when the turn
// is cancelled. It is safe to call for an approval that has already been
// resolved or does not exist.
func (a *App) Resolve(id int64, outcome ApprovalOutcome) {
	a.approveMu.Lock()
	app, exists := a.approvals[id]
	a.approveMu.Unlock()

	if !exists {
		return
	}

	// If approving for session, try to record a grant. Route all approvals through
	// Grant so every validation failure is handled the same way (no bypass checks here).
	// Use the real operation from the request, not a bare literal.
	// If the grant fails, the actual outcome is Approved (allow-once), not the user's choice.
	confirmedOutcome := outcome
	grantAttempted := false
	var grantErr error
	if outcome == ApprovalOutcomeSession {
		grantAttempted = true
		if err := a.policy().Grant(app.operation, app.argv); err != nil {
			// Record the grant error in the approval struct so Request can return it
			// before the approval is deleted from the map.
			a.approveMu.Lock()
			app.grantError = err
			a.approveMu.Unlock()
			a.log.Debug("grant rejected", "argv", app.argv, "err", err)
			// Grant failed: the command runs allow-once, not for session.
			confirmedOutcome = ApprovalOutcomeOnce
			grantErr = err
		} else {
			// Record a successful session-scope grant in the durable log.
			a.storeMu.Lock()
			store := a.store
			a.storeMu.Unlock()
			if store != nil {
				action := "run_command"
				if app.operation == policy.OperationPatch {
					action = "apply_patch"
				}
				store.RecordScopeGranted(action, strings.Join(app.argv, " "))
			}
		}
	}

	// Send confirmation of the actual outcome to the TUI so it can update the card.
	// This is only necessary when the outcome might differ from what the user chose,
	// which happens when a session grant is attempted (and might fail).
	// Use sendAsyncSequence: it appends the messages to the outbox together, so
	// they reach the TUI in the order given and behind everything already queued.
	if grantAttempted {
		var msgs []tea.Msg
		// If the grant failed, queue a notice first.
		if grantErr != nil {
			msgs = append(msgs, tui.NoticeMsg{
				Text: fmt.Sprintf("Session grant denied: %s", grantErr.Error()),
			})
		}
		// Convert from app.ApprovalOutcome to tui.ApprovalOutcome. The numeric values
		// don't match: app uses 0-3 but tui has an extra Unresolved(0) at the start,
		// so we must use FromAppOutcome to map correctly.
		msgs = append(msgs, tui.ApprovalResolvedMsg{
			ID:      id,
			Outcome: tui.FromAppOutcome(int(confirmedOutcome)),
		})
		// Queue all messages together; the outbox delivers them in order.
		a.sendAsyncSequence(msgs)
	}

	// Send on the buffered channel. If it already has a value, this is a
	// no-op (the select will have taken the first one).
	select {
	case app.decision <- outcome:
	default:
		// Already resolved; drop the duplicate silently.
	}
}

// RequestToolApproval implements tool.Approver.Request for adapting between
// the internal ApprovalOutcome type and the public policy.Decision return type.
// The tool's apply_patch calls this method expecting policy.Decision back.
// This method converts the internal ApprovalOutcome to the decision the tool expects:
//   - ApprovalOutcomeOnce → DecisionAllow (allow this operation once)
//   - ApprovalOutcomeSession → DecisionSession (allow and record a grant, or
//     DecisionAllow if grant failed)
//   - ApprovalOutcomeDeny or ApprovalOutcomeCancelled → DecisionDeny (deny the operation)
func (a *App) RequestToolApproval(ctx context.Context, req tool.ApprovalRequest) policy.Decision {
	// A patch the patch level approves is answered here, with no card: this is the
	// one place the level is read (decidePatch). Every other case, including every
	// patch at the default level ask, falls through to the card below, as before.
	if req.Operation == policy.OperationPatch {
		if auto, level := a.decidePatch(ctx, req); auto {
			a.log.Info("patch auto-approved", "level", level, "files", len(req.Changes))
			if w, ok := ctx.Value(approvalWaitKey{}).(*approvalWait); ok {
				w.autoLevel.Store(level)
			}
			return policy.DecisionAllow
		}
	}

	// Convert tool.ApprovalRequest to app.ApprovalRequest, carrying over the
	// invocation-mapped ID and the operation payload.
	appReq := ApprovalRequest{
		ID:          req.ID,
		Description: req.Description,
		Operation:   req.Operation,
		Argv:        req.Argv,
		Changes:     req.Changes,
		Cwd:         req.Cwd,
		Commit:      req.Commit,
	}

	// Get the approval outcome and any grant error (blocks until user responds or
	// context is cancelled).
	outcome, grantErr := a.Request(ctx, appReq)

	// If session approval was chosen, check if the grant actually succeeded.
	// If the grant failed, downgrade to allow-once (DecisionAllow) so the tool
	// still runs but doesn't get a session grant.
	if outcome == ApprovalOutcomeSession {
		if grantErr != nil {
			a.log.Debug("grant failed for session approval", "err", grantErr)
			return policy.DecisionAllow // Downgrade to allow-once
		}
		return policy.DecisionSession
	}

	// Convert the outcome to a policy.Decision for the tool
	switch outcome {
	case ApprovalOutcomeOnce:
		return policy.DecisionAllow
	case ApprovalOutcomeDeny:
		return policy.DecisionDeny
	case ApprovalOutcomeCancelled:
		return policy.DecisionDeny // Cancellation is treated as denial to the tool
	default:
		return policy.DecisionDeny // Safeguard for unknown outcomes
	}
}

// ResolveToolApproval implements tool.Approver.Resolve for the tool layer.
// It's called when the TUI resolves an approval and records the decision.
func (a *App) ResolveToolApproval(id int64, decision policy.Decision) {
	// Convert policy.Decision back to ApprovalOutcome for internal handling
	outcome := ApprovalOutcomeDeny // default
	switch decision {
	case policy.DecisionAllow:
		outcome = ApprovalOutcomeOnce
	case policy.DecisionSession:
		outcome = ApprovalOutcomeSession
	case policy.DecisionDeny:
		outcome = ApprovalOutcomeDeny
	case policy.DecisionAskUser:
		// AskUser is not a resolution, so it resolves as deny.
		outcome = ApprovalOutcomeDeny
	}

	a.Resolve(id, outcome)
}

// compactTarget is where one compaction's summary request goes.
type compactTarget struct {
	model     agent.Model // the model that takes the summary request
	modelID   string      // its configured model id, for the catalog and pricing
	endpoint  string      // the endpoint model was built for, for the quota ledger; main's name when it is main
	maxTokens int         // the output cap of the summary request
	// notice is the transcript notice to send before the summary request, or
	// empty. It is set only when the compact endpoint was passed over for main.
	notice string
}

// emptyTools is a tool set with no definitions, for sizing a request that carries
// none: the summary request has no tools.
type emptyTools struct{}

// Describe returns no tool definitions.
func (emptyTools) Describe() []agent.ToolSpec { return nil }

// Invoke returns the zero result; the size estimator calls Describe only.
func (emptyTools) Invoke(context.Context, agent.ToolCall) agent.ToolResult { return agent.ToolResult{} }

// compactEndpointOf returns the endpoint that plays the compact role when main
// is the endpoint in effect for main: [models].compact when it is set, and main
// otherwise (model.Roles.Endpoint).
func (a *App) compactEndpointOf(main string) string {
	compact, err := model.Roles{Main: main, Compact: a.cfg.Models.Compact}.Endpoint(model.RoleCompact)
	if err != nil {
		return main
	}
	return compact
}

// compactEndpoint returns the endpoint that plays the compact role and the
// endpoint that plays main. main is mainEndpoint, the session's effective main
// with the m6-d9 override included, and not the configured main
// (cfg.MainEndpoint, which is [models].main or [provider].default) that
// cfg.Roles carries; the compact role is placed against that effective main.
func (a *App) compactEndpoint() (compact, main string) {
	main = a.mainEndpoint()
	return a.compactEndpointOf(main), main
}

// compactRoleFor reports the compact role as the endpoint table and the keys
// show it, for main endpoint mainName whose model is mainModel: the endpoint
// the role names, its model, and whether it cannot be used. When the role names
// mainName, that is mainName and mainModel, usable. When the endpoint is a
// separate one that buildCompactModel cannot build, unusable is true and model
// is empty, and the summary goes to mainName. It does not look at a
// conversation, so it cannot see the size check of amendment 109 (5).
func (a *App) compactRoleFor(getenv func(string) string, mainName, mainModel string) (endpoint, modelID string, unusable bool) {
	name := a.compactEndpointOf(mainName)
	if name == mainName {
		return mainName, mainModel, false
	}
	pm, cep, _ := a.buildCompactModel(getenv, name)
	if pm == nil {
		return name, "", true
	}
	return name, cep.Model, false
}

// dataFlowNotice reports whether the ADR 0008 notice shows: when the main
// endpoint is opencode, or when the compact endpoint is opencode and usable,
// so the summary request goes there. An unusable compact endpoint is not the
// one the summary goes to (main is). An endpoint is opencode when it is named
// "opencode" or its base_url is on an opencode.ai host. Every surface that
// shows the notice, /status and the onboarding screen, decides through this one
// rule (amendment 109 (8)).
func (a *App) dataFlowNotice(mainName, compactName string, compactUnusable bool) bool {
	serving := compactName
	if compactUnusable {
		serving = mainName
	}
	return a.isOpenCodeEndpoint(mainName) || a.isOpenCodeEndpoint(serving)
}

// isOpenCodeEndpoint reports whether the endpoint called name is named
// "opencode" or has a base_url on an opencode.ai host. A name missing from the
// config is opencode by name only.
func (a *App) isOpenCodeEndpoint(name string) bool {
	if name == "opencode" {
		return true
	}
	ep, ok := a.cfg.Provider.Endpoints[name]
	return ok && config.IsOpenCodeHost(ep.BaseURL)
}

// buildCompactModel builds the model for the separate compact endpoint named
// name, with no fallback and no fallback hook: a summary request sent to a
// separate compact endpoint has none (amendment 109 (3)). The model a
// compaction uses when it runs on the effective main is the main model the
// caller holds, which keeps its fallback, not the one built here. It returns a
// nil model and a short reason when the endpoint is unknown, it needs a key
// (NeedsKey: any auth but none) and the key does not resolve through getenv,
// or its provider does not build. An auth none endpoint needs no key and is
// built with an empty one. The reason never
// contains the key: a build error's text has a non-empty key text replaced by [key],
// and SanitizeSingleLine then strips escape sequences, caps each line's width
// and turns newlines into spaces. It has no cap on the total length.
func (a *App) buildCompactModel(getenv func(string) string, name string) (*providerModel, config.EndpointConfig, string) {
	ep, ok := a.cfg.Provider.Endpoints[name]
	if !ok {
		return nil, ep, "unknown endpoint"
	}
	key, _ := ep.ResolveKey(getenv)
	if ep.NeedsKey() && key == "" {
		return nil, ep, "no API key"
	}
	// Offline mode never builds a client for a remote endpoint. CheckOffline
	// already refuses a configured remote compact role; this covers any other way
	// one could reach here, and the caller then summarises on main.
	if !a.mayCall(ep) {
		return nil, ep, "offline"
	}
	prov, err := a.buildProvider(name, ep, key)
	if err != nil {
		text := err.Error()
		// An auth none endpoint has no key; ReplaceAll with an empty old
		// string would insert [key] between every character.
		if key != "" {
			text = strings.ReplaceAll(text, key, "[key]")
		}
		return nil, ep, tui.SanitizeSingleLine(text)
	}
	return a.newProviderModel(name, prov, ep), ep, ""
}

// resolveCompaction picks the model a compaction's summary request goes to.
// mainModel is the model main turns use, with its fallback, and mainID its
// configured model id.
//
// The request goes to the compact role's endpoint (compactEndpoint) unless:
//   - that endpoint is the main endpoint, in which case it is mainModel and no
//     notice is set;
//   - conv has nothing to compact, in which case no call will be made and it is
//     mainModel, with nothing built and no notice;
//   - the endpoint is not usable (buildCompactModel), in which case it is
//     mainModel and the notice says why; or
//   - the summary request's estimate, from estimateTokens, exceeds the compact
//     model's context window less the summary cap, in which case it is
//     mainModel and the notice says it does not fit.
//
// The summary cap is min(model MaxOutput, outputReserve) for whichever model
// takes the request. A compact model built here has no fallback; mainModel keeps
// the fallback it carries (amendment 109 (3)).
func (a *App) resolveCompaction(getenv func(string) string, mainModel agent.Model, mainID string, conv *agent.Conversation) compactTarget {
	onMain := compactTarget{
		model:     mainModel,
		modelID:   mainID,
		maxTokens: min(a.modelInfo(mainID).MaxOutput, outputReserve),
	}
	name, main := a.compactEndpoint()
	onMain.endpoint = main
	if name == main {
		return onMain
	}
	if _, _, ok := session.PlanCompactionLimits(conv.Messages, a.compactionLimits()); !ok {
		return onMain
	}

	pm, ep, reason := a.buildCompactModel(getenv, name)
	if pm == nil {
		onMain.notice = fmt.Sprintf("compact endpoint %s is not usable (%s); compacting on %s", name, reason, main)
		return onMain
	}

	info := a.modelInfo(ep.Model)
	maxTokens := min(info.MaxOutput, outputReserve)
	req, _ := session.SummaryRequestLimits(conv.Messages, maxTokens, a.compactionLimits())
	estimated := estimateTokens(req.System, "", &agent.Conversation{Messages: req.Messages}, emptyTools{})
	if estimated > info.ContextWindow-maxTokens {
		onMain.notice = fmt.Sprintf("compaction does not fit %s; compacting on %s", name, main)
		return onMain
	}
	return compactTarget{model: pm, modelID: ep.Model, endpoint: name, maxTokens: maxTokens}
}

// runCompaction summarises the middle of conv.Messages with one model call,
// replaces conv.Messages with the compacted result, and records
// compaction.applied. maxTokens caps the summary request's output.
//
// It returns the applied Compaction (including its Usage) on success. It returns
// session.ErrNothingToCompact, with a nil Compaction, when there are fewer than
// compaction.min_turns turns (6 by default), an error wrapping context.Canceled
// when the turn was cancelled, and another error on model or provider failure. On any error conv and the store are untouched.
// On every error after the model call began the Compaction is still non-nil, so the
// caller can record its Usage; it was not applied and must not be used for anything
// else. A cancel after the summary arrived returns a Compaction that also carries
// the unapplied Messages.
//
// The cancellation check immediately before the swap is what keeps a cancel
// that lands after session.Compact's own last check from half-applying: the
// swap and the store write both follow it with no further wait.
//
// conv is not guarded by a lock. Its single-writer guarantee comes from two
// callers: RunTurn's goroutine, which Submit starts only when no manual
// compaction is running, and ManualCompact, which starts only when no turn
// goroutine is live. NewSession waits for both before it replaces a.conv.
// Callers that bypass Submit and ManualCompact, as tests do, must keep to the
// same rule themselves.
func (a *App) runCompaction(ctx context.Context, am agent.Model, conv *agent.Conversation, maxTokens int) (*session.Compaction, error) {
	comp, err := session.CompactLimits(ctx, am, conv.Messages, maxTokens, a.compactionLimits())
	// comp may be non-nil even on error, carrying usage from the stream.
	// Return early on error, but allow callers to record usage from comp before
	// they switch on the error type.
	if err != nil {
		return comp, err
	}

	if a.afterCompactHook != nil {
		a.afterCompactHook()
	}
	if err := ctx.Err(); err != nil {
		return comp, fmt.Errorf("compaction cancelled before it was applied: %w", err)
	}

	conv.Messages = comp.Messages

	// compaction.applied is recorded here, before the caller records
	// turn.started, so the log reads: compaction.applied, turn.started, ...
	a.storeMu.Lock()
	store := a.store
	a.storeMu.Unlock()
	if store != nil {
		store.RecordCompaction(comp.From, comp.To, comp.Summary)
	}

	return comp, nil
}

// GetActiveModel builds the active model from the current endpoint configuration,
// with the first usable [models].fallback entry attached as its fallback and a
// hook that reports each fallback attempt, fenced to the generation current when
// it is called. It returns nil if the endpoint does not exist, or it needs a
// key (NeedsKey: any auth but none) and the key is not available.
//
// It reads a.currentGen() without opMu. Tests call it; Submit and ManualCompact
// build their models with the generation they hold. A caller that holds the
// returned model across NewSession gets no notice for the old generation: its
// hook stays fenced to the generation read here. The fallback_used event is not
// fenced: the hook writes it to whichever store is current when it runs, so a
// model held across NewSession writes the event into the new session's store.
// Submit and ManualCompact cannot do this, because NewSession waits on inFlight.
func (a *App) GetActiveModel(getenv func(string) string) agent.Model {
	return a.activeModel(getenv, a.currentGen())
}

// activeModel is GetActiveModel for a caller that holds the generation its
// messages are fenced to.
func (a *App) activeModel(getenv func(string) string, gen uint64) agent.Model {
	// ep.Model is the session's model override when one is set, so the model
	// built below, and the one ManualCompact summarises with, run it.
	epName, ep, ok := a.mainEndpointConfig()
	if !ok {
		return nil
	}

	key, _ := ep.ResolveKey(getenv)
	if ep.NeedsKey() && key == "" {
		return nil
	}

	prov, err := a.buildProvider(epName, ep, key)
	if err != nil {
		return nil
	}

	pm := a.newProviderModel(epName, prov, ep)
	a.attachFallback(pm, getenv, epName, gen)
	return pm
}

// answeredModel returns the model id to price the usage of m's latest call at:
// m's AnsweredModel when it has one, so a call the fallback answered is priced
// at the fallback's rates, and configured otherwise.
func answeredModel(m agent.Model, configured string) string {
	if am, ok := m.(interface{ AnsweredModel() string }); ok {
		return am.AnsweredModel()
	}
	return configured
}

// answeredEndpoint returns the name of the endpoint that served m's latest call,
// for the quota ledger: m's AnsweredEndpoint when it has one and it is not empty,
// so a call the fallback answered counts against the fallback, and configured
// otherwise (a model that is not a providerModel, such as a test double).
func answeredEndpoint(m agent.Model, configured string) string {
	if am, ok := m.(interface{ AnsweredEndpoint() string }); ok {
		if name := am.AnsweredEndpoint(); name != "" {
			return name
		}
	}
	return configured
}

// recordQuotaCall appends one model call to the quota ledger under endpoint, the
// endpoint that actually served it. It runs on the turn goroutine after the call's
// stream has ended and its usage event is queued. It never refuses or cancels a
// request, but under lock contention the lock wait of session.AppendQuota (about
// 1s, beside the same wait for usage.json) can delay the turn's next step: a tool
// run, the next model request, or the turn's end.
//
// Every call that completed and reported usage is recorded whether or not a quota
// is configured, so `kirsch usage` shows history from the first call. A call that
// failed or was cancelled, or whose stream sent no usage event, is not recorded.
// A usage event whose payload is all zeros is still recorded for a turn call (as
// one request with no tokens); a compaction summary with all-zero usage is not
// (see recordCompactionQuota). A write that fails is logged at Warn and dropped;
// the turn is not affected. With no layout (no state root) or no endpoint name
// nothing is written: an entry that no endpoint owns counts toward no quota.
//
// After the append it refreshes the status bar's quota gauge (see quotaGaugeMsgs),
// as a message fenced to gen. That is one read of the ledger per recorded call, on
// the same goroutine and only when the main endpoint has a quota; the render path
// never reads the ledger.
func (a *App) recordQuotaCall(gen uint64, usage agent.Usage, endpoint string) {
	if endpoint == "" {
		return
	}
	a.storeMu.Lock()
	layout := a.layout
	a.storeMu.Unlock()
	if layout == nil {
		return
	}
	now := time.Now().UTC()
	err := session.AppendQuota(layout.Root, session.QuotaEntry{
		Time:       now,
		Endpoint:   endpoint,
		Input:      int64(usage.InputTokens),
		Output:     int64(usage.OutputTokens),
		CacheRead:  int64(usage.CacheReadTokens),
		CacheWrite: int64(usage.CacheWriteTokens),
	}, now)
	if err != nil {
		a.log.Warn("quota ledger update failed", "error", err)
	}
	if msgs := a.quotaGaugeMsgs(layout.Root); len(msgs) > 0 {
		a.sendAsyncSequenceFenced(gen, msgs)
	}
}

// quotaUse is one quota of the main endpoint with what the endpoint has used in
// its window.
type quotaUse struct {
	quota config.Quota
	used  int64 // in the quota's unit
	pct   int   // session.QuotaPercent(used, quota.Limit)
}

// mainQuotaUse reads the quota ledger under root once and returns the main
// endpoint's quotas, in config order, each with its use now. It returns nil and no
// error, without reading the file, when the main endpoint has no quota. A ledger
// read error is returned as it is. It takes no storeMu, so ResumeLastSession can
// call it.
func (a *App) mainQuotaUse(root string) ([]quotaUse, error) {
	return a.quotaUseFor(root, a.mainEndpoint())
}

// quotaUseFor is mainQuotaUse for a named endpoint: the quotas configured for
// endpoint, in config order, each with that endpoint's use now. It does not look at
// which endpoint is main, so a caller that read main earlier gets the figures for
// the endpoint it meant, not for whatever main is by the time the read starts.
func (a *App) quotaUseFor(root, endpoint string) ([]quotaUse, error) {
	qs := a.cfg.Provider.QuotasFor(endpoint)
	if len(qs) == 0 {
		return nil, nil
	}
	now := time.Now()
	// Entries older than the earliest window start are skipped without being fully
	// decoded; every line of the file is still scanned (see session.readQuotaFile),
	// so the cost grows with the size of the ledger, which the prune bounds to about
	// a month of calls, not with the calls inside the windows.
	since := now
	for _, q := range qs {
		start, err := session.QuotaWindowStart(q.Window, now, time.Local)
		if err != nil {
			return nil, err
		}
		if start.Before(since) {
			since = start
		}
	}
	if a.quotaReadHook != nil {
		a.quotaReadHook()
	}
	entries, err := session.ReadQuota(root, since)
	if err != nil {
		return nil, err
	}
	uses := make([]quotaUse, 0, len(qs))
	for _, q := range qs {
		sum, err := session.SumQuota(entries, endpoint, q.Window, now, time.Local)
		if err != nil {
			return nil, err
		}
		used := sum.Of(q.Unit)
		uses = append(uses, quotaUse{quota: q, used: used, pct: session.QuotaPercent(used, q.Limit)})
	}
	return uses, nil
}

// quotaGaugeFor builds the status bar's quota gauge for the main endpoint: the
// fullest of its quotas (the highest percent; the first in config order on a tie).
// relevant is false when the main endpoint has no quota, in which case nothing need
// be sent. A ledger read error is logged at Warn and gives a hidden gauge with
// relevant true, so a stale figure is replaced rather than left up. It never
// blocks a request.
func (a *App) quotaGaugeFor(root string) (g tui.QuotaGauge, relevant bool) {
	return a.quotaGaugeForEndpoint(root, a.mainEndpoint())
}

// quotaGaugeForEndpoint is quotaGaugeFor for a named endpoint, with the same
// results. It reads the quotas and the use of endpoint, whatever main is.
func (a *App) quotaGaugeForEndpoint(root, endpoint string) (g tui.QuotaGauge, relevant bool) {
	uses, err := a.quotaUseFor(root, endpoint)
	if err != nil {
		a.log.Warn("quota gauge: cannot read the quota ledger", "error", err)
		return tui.QuotaGauge{}, true
	}
	if len(uses) == 0 {
		return tui.QuotaGauge{}, false
	}
	best := uses[0]
	for _, u := range uses[1:] {
		if u.pct > best.pct {
			best = u
		}
	}
	return tui.QuotaGauge{Show: true, Window: best.quota.Window, Percent: best.pct}, true
}

// quotaGaugeMsgs is the QuotaGaugeMsg to send for the main endpoint, as a slice:
// empty when the main endpoint has no quota, so a session with no quota sends
// nothing. root is the state root the ledger is under.
func (a *App) quotaGaugeMsgs(root string) []tea.Msg {
	return a.quotaGaugeMsgsForEndpoint(root, a.mainEndpoint())
}

// quotaGaugeMsgsForEndpoint is quotaGaugeMsgs for a named endpoint: empty when
// endpoint has no quota.
func (a *App) quotaGaugeMsgsForEndpoint(root, endpoint string) []tea.Msg {
	g, relevant := a.quotaGaugeForEndpoint(root, endpoint)
	if !relevant {
		return nil
	}
	return []tea.Msg{tui.QuotaGaugeMsg{Gauge: g}}
}

// quotaRoot returns the state root the quota ledger is under: the session layout's
// root once a session exists, otherwise the one derived from the config. ok is
// false when neither can be found. It takes storeMu, so a caller that holds it
// passes its own layout's root to quotaGaugeMsgs instead.
func (a *App) quotaRoot() (root string, ok bool) {
	a.storeMu.Lock()
	layout := a.layout
	a.storeMu.Unlock()
	if layout != nil {
		return layout.Root, true
	}
	root, err := a.stateRoot()
	if err != nil {
		return "", false
	}
	return root, true
}

// quotaGaugeMsgsNow is quotaGaugeMsgsForEndpoint for the state root quotaRoot
// finds.
func (a *App) quotaGaugeMsgsNow(endpoint string) []tea.Msg {
	root, ok := a.quotaRoot()
	if !ok {
		return nil
	}
	return a.quotaGaugeMsgsForEndpoint(root, endpoint)
}

// quotaStatusLine is the quota part of /status: for each quota of the main
// endpoint, in config order, "<window> <used> of <limit> <unit> (<percent>%)", with
// " over quota" added at 100% or more, joined by "; ". It is empty when the main
// endpoint has no quota, or when the ledger cannot be read (logged at Warn), which
// omits the part. It reads the ledger once.
func (a *App) quotaStatusLine() string {
	root, ok := a.quotaRoot()
	if !ok {
		return ""
	}
	uses, err := a.mainQuotaUse(root)
	if err != nil {
		a.log.Warn("/status: cannot read the quota ledger", "error", err)
		return ""
	}
	parts := make([]string, 0, len(uses))
	for _, u := range uses {
		p := fmt.Sprintf("%s %d of %d %s (%d%%)", u.quota.Window, u.used, u.quota.Limit, u.quota.Unit, u.pct)
		if u.pct >= 100 {
			p += " over quota"
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "; ")
}

// attachFallback sets pm's fallback to the first usable [models].fallback entry
// (see resolveFallback) and its onFallback hook to fallbackHook(gen).
func (a *App) attachFallback(pm *providerModel, getenv func(string) string, mainName string, gen uint64) {
	pm.fallback = a.resolveFallback(getenv, mainName)
	pm.onFallback = a.fallbackHook(gen)
}

// fallbackNoticeText is the transcript notice for one fallback attempt. The
// notice card draws the leading bullet itself.
func fallbackNoticeText(info FallbackInfo) string {
	if info.OK {
		return fmt.Sprintf("%s failed (%s); %s answered (%s)", info.From, info.Reason, info.To, info.Model)
	}
	return fmt.Sprintf("%s failed (%s); %s failed too", info.From, info.Reason, info.To)
}

// fallbackHook returns the onFallback hook for a model whose messages are fenced
// to gen. For each attempt it writes one "provider fallback" debug line, records
// a fallback_used event in the session store when there is one, and queues the
// notice on the same fenced, ordered path as a turn's events. The hook runs
// before the fallback's first event is passed on, so the notice is queued ahead
// of that reply. The debug line carries endpoint names, the model id and the
// reason, never a key.
func (a *App) fallbackHook(gen uint64) func(FallbackInfo) {
	return func(info FallbackInfo) {
		a.log.Debug("provider fallback",
			"from", info.From, "to", info.To, "model", info.Model,
			"reason", info.Reason, "ok", info.OK)

		a.storeMu.Lock()
		store := a.store
		a.storeMu.Unlock()
		if store != nil {
			store.RecordFallbackUsed(info.From, info.To, info.Model, info.Reason, info.OK)
		}

		a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.NoticeMsg{Text: fallbackNoticeText(info)}})
	}
}

// resolveFallback returns the first [models].fallback entry whose endpoint
// exists, that either needs no key (auth none) or has a key that resolves
// through getenv, and whose provider builds, or nil when none does. Each entry skipped is logged at debug level with the endpoint
// name and the reason; the key is never logged. mainName is the main endpoint:
// an entry equal to it is skipped, since a request failed on it must not be
// re-sent to it.
func (a *App) resolveFallback(getenv func(string) string, mainName string) *fallbackTarget {
	for _, name := range a.cfg.Models.Fallback {
		if name == mainName {
			a.log.Debug("fallback skipped", "endpoint", name, "reason", "is the main endpoint")
			continue
		}
		ep, ok := a.cfg.Provider.Endpoints[name]
		if !ok {
			a.log.Debug("fallback skipped", "endpoint", name, "reason", "unknown endpoint")
			continue
		}
		// Belt and braces: CheckOffline refuses a remote fallback entry at start,
		// but a runtime switch of main could still change what is reachable.
		if !a.mayCall(ep) {
			a.log.Debug("fallback skipped", "endpoint", name, "reason", "offline")
			continue
		}
		key, _ := ep.ResolveKey(getenv)
		if ep.NeedsKey() && key == "" {
			a.log.Debug("fallback skipped", "endpoint", name, "reason", "no API key")
			continue
		}
		prov, err := a.buildProvider(name, ep, key)
		if err != nil {
			a.log.Debug("fallback skipped", "endpoint", name, "reason", "provider did not build")
			continue
		}
		return &fallbackTarget{endpoint: name, p: prov, api: ep.APIName(), model: ep.Model, promptCaching: ep.PromptCaching}
	}
	return nil
}

// newProviderModel wraps prov as the agent.Model for the endpoint named
// epName, whose configuration is ep, carrying the App's catalog so the model's
// Info reads the same table as the App. A providerModel built without it has a
// nil catalog, and its Info then reads the embedded catalog instead. The model
// has no fallback and no onFallback hook; attachFallback sets them.
func (a *App) newProviderModel(epName string, prov provider.Provider, ep config.EndpointConfig) *providerModel {
	return &providerModel{
		p:             prov,
		endpoint:      epName,
		api:           ep.APIName(),
		catalog:       a.catalog,
		model:         ep.Model,
		promptCaching: ep.PromptCaching,
		thinking:      parseThinkingLevel(ep.Thinking),
	}
}

// isCompacting reports whether a ManualCompact is running.
func (a *App) isCompacting() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.compacting
}

// beginManualCompact claims the right to compact. It returns ok=false, with
// nothing claimed, when another session operation holds opMu, a turn goroutine
// is live, or a compaction is already running. On success it has started the
// turn context, marked compacting and registered with inFlight, so
// NewSession's Wait covers the compaction; the caller must call the returned
// done exactly once.
func (a *App) beginManualCompact() (ctx context.Context, conv *agent.Conversation, done func(), ok bool) {
	if !a.opMu.TryLock() {
		return nil, nil, nil, false
	}
	defer a.opMu.Unlock()

	a.mu.Lock()
	if a.compacting || a.turnsLive > 0 {
		a.mu.Unlock()
		return nil, nil, nil, false
	}
	a.compacting = true
	a.mu.Unlock()

	ctx = a.BeginTurn()
	a.inFlight.Add(1)
	return ctx, a.conv, func() {
		a.mu.Lock()
		a.compacting = false
		a.mu.Unlock()
		a.inFlight.Done()
	}, true
}

// ManualCompact compacts the current conversation without starting a turn and
// returns the real outcome as the one ManualCompactMsg the TUI will see. It
// blocks for the whole summary call, so the TUI runs it inside a tea.Cmd and
// keeps its busy state until the returned message arrives. The outcome is the
// return value. Messages also go out through recordCompactionUsage and
// flushStore, through a notice when resolveCompaction passed the compact
// endpoint over for main, and through fallbackHook when a summary call on main
// falls back, each fenced to the generation it started under. A summary call on
// a separate compact endpoint has no fallback.
//
// It gets its own turn context from BeginTurn, so CancelTurn (Esc) cancels
// it, and it goes through runCompaction, the path RunTurn uses, so the
// afterCompactHook seam, the cancellation re-check before the swap and the
// compaction.applied record are shared. Outcomes are classified with
// errors.Is. The store is flushed on every exit, as RunTurn does.
//
// Ordering: the fallback notice and the compaction notice (resolveCompaction's
// notice) go through the async outbox, while the outcome returns as the tea.Cmd
// result, so they reach the TUI by different routes. For any outcome that
// raises either notice, the notice can reach the TUI after the ManualCompactMsg.
// This is the same race internal/tui/update.go records for flushStore's
// ErrorMsg.
func (a *App) ManualCompact(getenv func(string) string) tui.ManualCompactMsg {
	// A refused app compacts nothing: no summary call, no turn context (D7).
	if r := a.Refused(); r != nil {
		return tui.ManualCompactMsg{Outcome: tui.ManualCompactFailed, Detail: r.Error()}
	}
	ctx, conv, done, ok := a.beginManualCompact()
	if !ok {
		return tui.ManualCompactMsg{Outcome: tui.ManualCompactBusy}
	}
	defer done()
	// NewSession waits for this compaction (beginManualCompact registered it
	// with inFlight) before it bumps the generation, so this is stable here.
	gen := a.currentGen()

	active := a.activeModel(getenv, gen)
	if active == nil {
		return tui.ManualCompactMsg{
			Outcome: tui.ManualCompactFailed,
			Detail:  "no active model available",
		}
	}
	_, ep, _ := a.mainEndpointConfig() // Model: the override when set; the same model active was built with
	target := a.resolveCompaction(getenv, active, ep.Model, conv)

	a.storeMu.Lock()
	store := a.store
	a.storeMu.Unlock()

	if target.notice != "" {
		a.sendAsyncSequenceFenced(gen, []tea.Msg{tui.NoticeMsg{Text: target.notice}})
	}
	comp, err := a.runCompaction(ctx, target.model, conv, target.maxTokens)
	// Record before classifying the outcome: the summary call is billed whether
	// or not the compaction was applied.
	a.recordCompactionUsage(gen, comp, answeredModel(target.model, target.modelID))
	a.recordCompactionQuota(gen, comp, target)
	a.flushStore(gen, store)

	switch {
	case err == nil:
		// conv now holds the compacted messages, so the estimate /status
		// reads is stale. No user text is pending. The window comes from
		// a.modelInfo, as Submit's estimate does. This stores the estimate
		// for StatusInfo and sends no message.
		window := a.modelInfo(ep.Model).ContextWindow
		estimated := a.estimateRequest("", conv, &toolExecutor{app: a})
		a.storeMu.Lock()
		a.lastEstimatedTokens = estimated
		a.lastContextWindow = window
		a.storeMu.Unlock()
		return tui.ManualCompactMsg{Outcome: tui.ManualCompactApplied}
	case errors.Is(err, session.ErrNothingToCompact):
		return tui.ManualCompactMsg{Outcome: tui.ManualCompactNothing}
	case errors.Is(err, context.Canceled):
		return tui.ManualCompactMsg{Outcome: tui.ManualCompactCancelled}
	default:
		return tui.ManualCompactMsg{Outcome: tui.ManualCompactFailed, Detail: err.Error()}
	}
}

// describeInput picks the field worth showing on a tool card and returns it as
// single-line text, sanitised with tui.SanitizeSingleLine: escape sequences are
// removed, a run split by carriage returns keeps its last segment, other control
// characters are drawn as ·, and newlines become spaces. A model-driven call's
// input is written by the model, so every field returned is sanitised, and a
// field that sanitises to nothing is passed over. It is the one function that
// turns a call's input into a target: toolExecutor.Invoke, adaptTurnEvent and
// transcriptToItems reach it through describeToolCallInput.
// The tui sanitises a target again where it stores one, so a sender that
// bypasses this function still cannot put raw text on the screen.
func describeInput(input map[string]any) string {
	// Check string fields first: path and query.
	for _, key := range []string{"path", "query"} {
		if v, ok := input[key]; ok {
			if s, ok := v.(string); ok {
				if clean := tui.SanitizeSingleLine(s); clean != "" {
					return clean
				}
			}
		}
	}

	// For run_command, show argv as a space-separated string, sanitised to prevent
	// terminal escape injection (internal/tui matches this approach for approval cards).
	// argv comes from the model/tool input as []string.
	if v, ok := input["argv"]; ok {
		// Handle both []string (production) and []any (JSON decoding).
		if strSlice, ok := v.([]string); ok && len(strSlice) > 0 {
			cmdStr := strings.Join(strSlice, " ")
			// Sanitise using the same function approval cards use (internal/tui/transcript.go).
			return tui.SanitizeSingleLine(cmdStr)
		}
		if anySlice, ok := v.([]any); ok && len(anySlice) > 0 {
			// Build a space-separated command string from argv.
			var parts []string
			for _, arg := range anySlice {
				if s, ok := arg.(string); ok {
					parts = append(parts, s)
				}
			}
			if len(parts) > 0 {
				cmdStr := strings.Join(parts, " ")
				// Sanitise using the same function approval cards use (internal/tui/transcript.go).
				return tui.SanitizeSingleLine(cmdStr)
			}
		}
	}
	return ""
}
