package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/djm56/kirsch/internal/agent"
)

// Sentinel errors for compaction.
var (
	ErrNothingToCompact = errors.New("nothing to compact")
	ErrCompactionFailed = errors.New("compaction failed")
)

// compactionSystemPrompt is the system prompt for the compaction model call.
// It asks for a structured summary with specific sections.
const compactionSystemPrompt = `You are summarizing a conversation for context compression. Produce a structured summary of the messages provided, covering:

**Objective**: The primary task or question being worked on.

**Files inspected**: Any files that were read or examined during the work.

**Key findings**: Important discoveries, patterns, or results from analysis or tool execution.

**Files changed**: Any files that were modified or created.

**Commands run**: Commands executed with their purposes and outcomes, including PASS or FAIL result for each.

**Limitations**: Any constraints, deferred work, or unresolved issues.

**Open questions**: Any unresolved issues or next steps needed.

Be concise but complete. Format each section as a heading followed by bullet points or short paragraphs.

If a final report already appears in the summarized messages, preserve the most recent final report verbatim. Never omit or paraphrase an existing final report.`

// OriginalTaskLabel is the line that introduces the original task text at the
// end of a compaction summary: Compact appends "\n\n", this label, "\n\n" and the
// text blocks of message 0 (or OriginalTaskTooLong in their place), so the
// summary the store records, and Resume replays, carries the task.
const OriginalTaskLabel = "Original task (verbatim):"

// OriginalTaskTooLong replaces the text of message 0 after the label when that
// text is longer than originalTaskMaxChars.
const OriginalTaskTooLong = "too long to repeat here; it is the first message of this conversation, unchanged"

// originalTaskMaxChars is the longest message 0 text, in characters (Unicode
// code points, as utf8.RuneCountInString counts them, not bytes), that a
// summary repeats verbatim. A longer one would be carried in every compaction
// and could push the compaction request over its budget.
const originalTaskMaxChars = 8000

// Compaction represents the result of a compaction operation.
type Compaction struct {
	From int
	To   int
	// Summary is the model's summary followed by the original task text under
	// OriginalTaskLabel; it is what the replacement message and the recorded
	// compaction.applied event hold.
	Summary  string
	Messages []agent.Message
	Usage    agent.Usage // Token usage for the summary model call
}

// CompactionLimits are the two turn counts that shape a compaction (config keys
// compaction.keep_recent_turns and compaction.min_turns).
type CompactionLimits struct {
	// KeepRecentTurns is the number of most recent turns kept verbatim.
	KeepRecentTurns int
	// MinTurns is the fewest turns a conversation needs before it is compacted.
	MinTurns int
}

// DefaultCompactionLimits returns the built-in limits: keep the last 4 turns,
// compact from 6 turns up.
func DefaultCompactionLimits() CompactionLimits {
	return CompactionLimits{KeepRecentTurns: 4, MinTurns: 6}
}

// safe returns l with a value below 1 replaced by its default, so the planner
// never indexes out of range. It does not enforce keep < min: PlanCompactionLimits
// checks the range it computes instead, and the config layer guarantees the pair.
func (l CompactionLimits) safe() CompactionLimits {
	d := DefaultCompactionLimits()
	if l.KeepRecentTurns < 1 {
		l.KeepRecentTurns = d.KeepRecentTurns
	}
	if l.MinTurns < 1 {
		l.MinTurns = d.MinTurns
	}
	return l
}

// PlanCompaction returns the inclusive message-index range to replace for compaction,
// with the built-in limits (keep the last 4 turns, compact from 6 turns up). See
// PlanCompactionLimits.
func PlanCompaction(msgs []agent.Message) (from, to int, ok bool) {
	return PlanCompactionLimits(msgs, DefaultCompactionLimits())
}

// PlanCompactionLimits returns the inclusive message-index range to replace for
// compaction, under the given limits.
//
// A "turn" starts at a user message containing a BlockText block (a user prompt).
// A user message containing only tool results continues the current turn.
//
// The function returns:
//   - from: index 1 (keeps index 0 verbatim, compaction starts from index 1)
//   - to: the index just before the first message of the lim.KeepRecentTurns-th-from-last turn
//   - ok: false when there is nothing to compact (fewer than lim.MinTurns turns,
//     or an empty range)
//
// A limit below 1 is read as its default. Values that leave no valid range (for
// example more turns to keep than there are turns) give ok false, never a panic.
func PlanCompactionLimits(msgs []agent.Message, lim CompactionLimits) (from, to int, ok bool) {
	lim = lim.safe()
	if len(msgs) == 0 {
		return 0, 0, false
	}

	// Identify turn boundaries: a turn starts with a user message containing text.
	// Count turns and record their starting indices.
	var turnStarts []int
	for i, m := range msgs {
		if m.Role == agent.RoleUser {
			// Check if this user message has a text block (starts a new turn).
			hasText := false
			for _, b := range m.Content {
				if b.Kind == agent.BlockText {
					hasText = true
					break
				}
			}
			if hasText {
				turnStarts = append(turnStarts, i)
			}
		}
	}

	// Fewer than MinTurns turns (6 by default): report not ok. From MinTurns up,
	// message 0 and the last KeepRecentTurns turns (4 by default) are kept and
	// everything between them is compacted.
	if len(turnStarts) < lim.MinTurns {
		return 0, 0, false
	}

	// from = 1: message 0 is outside the compacted range; compaction starts at index 1.
	from = 1

	// to: index just before the first message of the KeepRecentTurns-th-from-last
	// turn, which starts at turnStarts[len(turnStarts)-KeepRecentTurns]. The index
	// is checked because a caller may pass keep above the turn count.
	toTurnIdx := len(turnStarts) - lim.KeepRecentTurns
	if toTurnIdx < 0 {
		return 0, 0, false
	}
	to = turnStarts[toTurnIdx] - 1

	// Ensure the range is valid (from <= to).
	if from > to {
		return 0, 0, false
	}

	return from, to, true
}

// Compact makes one model call that summarizes the messages in the range
// PlanCompaction selects. It returns a Compaction carrying that range, the
// summary text, and the conversation with the range replaced by one assistant
// message holding the summary. The summary is the model's text, then
// OriginalTaskLabel and the text blocks of message 0 verbatim, or
// OriginalTaskTooLong when that text is over originalTaskMaxChars characters;
// message 0 itself is left as it is. When message 0 holds no text block nothing
// is appended.
//
// Usage is read from the EventMessageDone the model emits. On every error
// return after the model call began, the returned Compaction is non-nil and
// carries only that Usage, so a caller can record billable tokens for a
// compaction it does not apply; its From, To, Summary and Messages are zero.
// ErrNothingToCompact returns a nil Compaction because no call was made.
//
// It returns ErrNothingToCompact, without calling the model, when
// PlanCompaction finds fewer than 6 turns. Every other failure (model error,
// EventError, cancelled context, empty or whitespace-only summary) wraps
// ErrCompactionFailed. msgs is never modified, and the returned Messages share
// no slices or pointers with it.
//
// maxTokens is the output cap on the summary request only. Compact does not
// measure the compacted result against any budget. All thinking blocks are
// dropped from the summary request.
func Compact(ctx context.Context, m agent.Model, msgs []agent.Message, maxTokens int) (*Compaction, error) {
	return CompactLimits(ctx, m, msgs, maxTokens, DefaultCompactionLimits())
}

// CompactLimits is Compact under the given limits: the range comes from
// PlanCompactionLimits, and "fewer than 6 turns" above reads "fewer than
// lim.MinTurns turns".
func CompactLimits(ctx context.Context, m agent.Model, msgs []agent.Message, maxTokens int, lim CompactionLimits) (*Compaction, error) {
	req, ok := SummaryRequestLimits(msgs, maxTokens, lim)
	if !ok {
		return nil, ErrNothingToCompact
	}
	from, to, _ := PlanCompactionLimits(msgs, lim)

	// Collect the summary text from the model's response.
	// Usage is captured even if later errors occur (stream, cancellation, or validation).
	var summaryBuf strings.Builder
	var streamErr error
	var usage agent.Usage

	onEvent := func(ev agent.Event) {
		switch ev.Type {
		case agent.EventTextDelta:
			summaryBuf.WriteString(ev.Text)
		case agent.EventError:
			streamErr = ev.Err
		case agent.EventMessageDone:
			// The model adapter attaches token counts to EventMessageDone;
			// it never emits agent.EventUsage (the agent does, after the
			// stream), so this is the only place usage can arrive from.
			if ev.Usage != nil {
				usage = *ev.Usage
			}
		default:
			// Other event types (thinking, tool calls, etc.) are not relevant
			// for the summary request and are ignored.
		}
	}

	err := m.Stream(ctx, req, onEvent)
	if err != nil {
		return &Compaction{Usage: usage}, fmt.Errorf("%w: %w", ErrCompactionFailed, err)
	}

	// Check for cancellation after Stream returns, even if it returned nil error.
	if ctx.Err() != nil {
		return &Compaction{Usage: usage}, fmt.Errorf("%w: %w", ErrCompactionFailed, ctx.Err())
	}

	if streamErr != nil {
		return &Compaction{Usage: usage}, fmt.Errorf("%w: %w", ErrCompactionFailed, streamErr)
	}

	// Reject whitespace-only summaries.
	summary := summaryBuf.String()
	if strings.TrimSpace(summary) == "" {
		return &Compaction{Usage: usage}, fmt.Errorf("%w: empty or whitespace-only summary", ErrCompactionFailed)
	}

	// The model's summary is followed by the original task text (or the fixed
	// line for a long one), so the task survives as written whatever the model
	// kept of it. The empty check above ran on the model's text alone.
	summary += originalTaskSuffix(msgs)

	// Apply the compaction to create the new message slice.
	// Deep-copy only the messages outside [from, to]: applyCompaction replaces
	// that range, so the entries there stay zero-valued and are never read.
	msgsCopy := make([]agent.Message, len(msgs))
	for i := range msgs {
		if i >= from && i <= to {
			continue
		}
		// Copy the whole message, so StopReason and MaxTokens survive too:
		// Resume rebuilds them from the log, and the live conversation must
		// match what Resume would give.
		msgsCopy[i] = msgs[i]
		msgsCopy[i].Content = cloneBlocks(msgs[i].Content)
	}

	newMsgs, err := applyCompaction(msgsCopy, from, to, summary)
	if err != nil {
		return &Compaction{Usage: usage}, fmt.Errorf("%w: %w", ErrCompactionFailed, err)
	}

	return &Compaction{
		From:     from,
		To:       to,
		Summary:  summary,
		Messages: newMsgs,
		Usage:    usage,
	}, nil
}

// SummaryRequest builds the request Compact sends to summarise msgs: the
// compaction system prompt, one user message holding the rendered range
// PlanCompaction selects, and maxTokens as the output cap. ok is false, with a
// zero request, when PlanCompaction finds nothing to compact. A caller that
// wants the size of the request before sending it, such as the app's check
// that it fits a model's context window, reads it from here.
func SummaryRequest(msgs []agent.Message, maxTokens int) (req agent.Request, ok bool) {
	return SummaryRequestLimits(msgs, maxTokens, DefaultCompactionLimits())
}

// SummaryRequestLimits is SummaryRequest under the given limits.
func SummaryRequestLimits(msgs []agent.Message, maxTokens int, lim CompactionLimits) (req agent.Request, ok bool) {
	from, to, ok := PlanCompactionLimits(msgs, lim)
	if !ok {
		return agent.Request{}, false
	}

	// Render the middle range to text. All thinking blocks are dropped.
	summaryText := renderMessagesForSummary(msgs[from:to+1], originalTaskSuffix(msgs))

	return agent.Request{
		System: compactionSystemPrompt,
		Messages: []agent.Message{
			{
				Role: agent.RoleUser,
				Content: []agent.Block{
					{
						Kind: agent.BlockText,
						Text: fmt.Sprintf("Summarize this work session:\n\n%s", summaryText),
					},
				},
			},
		},
		MaxTokens: maxTokens,
	}, true
}

// originalTaskText returns the text blocks of message 0 joined with "\n", or
// "" when there is no message 0 or it holds no text block.
func originalTaskText(msgs []agent.Message) string {
	if len(msgs) == 0 {
		return ""
	}
	var parts []string
	for _, b := range msgs[0].Content {
		if b.Kind == agent.BlockText {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// originalTaskSuffix returns what Compact appends to a summary: "\n\n",
// OriginalTaskLabel, "\n\n", then the text of message 0 (originalTaskText) when
// it is at most originalTaskMaxChars characters, and OriginalTaskTooLong when
// it is longer. It returns "" when message 0 holds no text.
func originalTaskSuffix(msgs []agent.Message) string {
	original := originalTaskText(msgs)
	if original == "" {
		return ""
	}
	if utf8.RuneCountInString(original) > originalTaskMaxChars {
		original = OriginalTaskTooLong
	}
	return "\n\n" + OriginalTaskLabel + "\n\n" + original
}

// renderMessagesForSummary renders the middle messages to text for the summary request.
// All thinking blocks are dropped from the summary input (spec 6.5).
//
// suffix is originalTaskSuffix of the whole conversation, in whichever of its
// two forms (verbatim text or the fixed line) applies to message 0. A text
// block that ends with suffix, which is what an earlier compaction's summary
// does, is rendered without it: the new summary gets the suffix appended once
// by Compact, so the request does not carry it a second time. A block that
// merely mentions the label is rendered whole. An empty suffix strips nothing.
func renderMessagesForSummary(msgs []agent.Message, suffix string) string {
	var sb strings.Builder

	for i, m := range msgs {
		fmt.Fprintf(&sb, "\n--- Message %d (%s) ---\n", i, m.Role)

		for _, b := range m.Content {
			switch b.Kind {
			case agent.BlockText:
				sb.WriteString(strings.TrimSuffix(b.Text, suffix))
				sb.WriteString("\n")

			case agent.BlockThinking:
				// Drop all thinking blocks from the summary input.
				continue

			case agent.BlockToolCall:
				if b.ToolCall != nil {
					fmt.Fprintf(&sb, "[Tool Call: %s]\nInput: %s\n", b.ToolCall.Name, string(b.ToolCall.Input))
				}

			case agent.BlockToolResult:
				if b.Result != nil {
					fmt.Fprintf(&sb, "[Tool Result for %s]\n", b.Result.CallID)
					if b.Result.IsError {
						sb.WriteString("Error: ")
					}
					sb.WriteString(b.Result.Content)
					sb.WriteString("\n")
				}
			}
		}
	}

	return sb.String()
}
