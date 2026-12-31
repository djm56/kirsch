// Package session writes Kirsch's durable JSONL session log.
//
// It implements agent.Recorder with a single writer goroutine so every line
// written to the session file is owned by one goroutine. The store serialises
// each Record call into a JSONL event and queues it for the writer; the writer
// batches output with bufio and fsyncs on a ticker and on explicit Flush.
package session

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/djm56/kirsch/internal/agent"
)

const (
	// eventVersion is the JSONL schema version required by ADR 0002.
	eventVersion = 1

	// eventTypeUserMessage is the JSONL type for a user text message.
	eventTypeUserMessage = "user.message"
	// eventTypeAssistantMessage is the JSONL type for an assistant message.
	eventTypeAssistantMessage = "assistant.message"
	// eventTypeAssistantThinking is the JSONL type for an assistant thinking block.
	eventTypeAssistantThinking = "assistant.thinking"
	// eventTypeToolCompleted is the JSONL type for a completed tool call.
	eventTypeToolCompleted = "tool.completed"
	// eventTypeTurnStarted is the JSONL type for the start of a turn.
	eventTypeTurnStarted = "turn.started"
	// eventTypeTurnCompleted is the JSONL type for the end of a turn.
	eventTypeTurnCompleted = "turn.completed"
	// eventTypeUsage is the JSONL type for a usage event.
	eventTypeUsage = "usage"
	// eventTypeApprovalScopeGranted is the JSONL type for a session-scope grant.
	eventTypeApprovalScopeGranted = "approval.scope_granted"
	// eventTypeApprovalScopesCleared is the JSONL type recording that every
	// session-scope grant recorded before it was revoked (the /approvals clear).
	eventTypeApprovalScopesCleared = "approval.scopes_cleared"
	// eventTypeAssistantDelta is the JSONL type for a UI replay delta.
	// It is never a source of truth for reconstruction; see plan §7.
	eventTypeAssistantDelta = "assistant.delta"
	// eventTypeCompactionApplied is the JSONL type for a compaction summary.
	eventTypeCompactionApplied = "compaction.applied"
	// eventTypeFallbackUsed is the JSONL type recording one attempt to answer a
	// request from the fallback endpoint. Resume ignores it.
	eventTypeFallbackUsed = "fallback_used"
	// eventTypeModelChanged is the JSONL type recording the main endpoint
	// the session is using. The functions in model_choice.go read it; Resume
	// ignores it.
	eventTypeModelChanged = "model_changed"
	// eventTypeAgentChanged is the JSONL type recording the agent profile the
	// session is using, or "none". LoadAgentChoice in agent_choice.go reads it;
	// Resume ignores it.
	eventTypeAgentChanged = "agent_changed"
	// eventTypeWorktree is the JSONL type recording the linked worktree a session
	// runs in (m8-d5). It is written once per new session file, and only when the
	// session runs in a worktree. LoadWorktree in worktree.go reads it; Resume and
	// repair ignore it, and HoldsNoTurns and HoldsOnlyChoices count it as a line
	// that is not a turn, as for model_changed.
	eventTypeWorktree = "worktree"
	// eventTypeHookRan is the JSONL type recording one run of a lifecycle hook.
	// It carries no payload and no output of the hook. Resume and repair
	// ignore it; HoldsNoTurns counts it as a line that is not a turn.
	eventTypeHookRan = "hook_ran"
	// eventTypeReadOnly is the JSONL type recording that a failed hook put the
	// session in the read-only state. Resume and repair ignore it; HoldsNoTurns
	// counts it as a line that is not a turn.
	eventTypeReadOnly = "read_only"
	// eventTypeCheckpoint is the JSONL type recording the state of the files a
	// patch touches, before the patch is committed and again once it has been.
	// The functions in checkpoint.go read and write it; Resume and repair ignore
	// it, and HoldsNoTurns and HoldsOnlyChoices count it as a turn.
	eventTypeCheckpoint = "checkpoint"
	// eventTypeUndo is the JSONL type recording an /undo of a checkpoint. The
	// functions in checkpoint.go read and write it; Resume and repair ignore it,
	// and HoldsNoTurns and HoldsOnlyChoices count it as a turn, as for a
	// checkpoint.
	eventTypeUndo = "undo"
	// eventTypePatchProposed is the JSONL type recording a patch a shadow run
	// validated and had approved, and did not apply. The functions in proposal.go
	// read and write it; Resume and repair ignore it, and HoldsNoTurns and
	// HoldsOnlyChoices count it as a turn, as for a checkpoint.
	eventTypePatchProposed = "patch_proposed"
	// eventTypeNudge is the JSONL type recording that a turn ended with text only
	// while applied patches had no command run after them (m8-d8). It is written
	// once per nudge, after the turn's last assistant line and before its
	// turn.completed line. Resume and repair ignore it. It can follow only a turn,
	// so the default branch of HoldsNoTurns and HoldsOnlyChoices counts it as a
	// turn, as for any type they do not list.
	eventTypeNudge = "nudge"
	// eventTypeCommit is the JSONL type recording one commit the git_commit tool made
	// (m8-d9). It is written once per commit, in the turn of the call, after the
	// call's tool.completed line and before the turn's turn.completed line, a
	// cancelled turn included. It carries the full object id, the subject and the
	// committed paths, and no body, trailer or author. Resume and repair ignore it.
	// It can follow only a turn, so the default branch of HoldsNoTurns and
	// HoldsOnlyChoices counts it as a turn, as for any type they do not list.
	eventTypeCommit = "commit"
)

// maxHookTextBytes is the longest error or reason text a hook line carries,
// in bytes (plan D9).
const maxHookTextBytes = 200

// maxNudgeElements and maxNudgeElementBytes bound the configured test command a
// nudge line carries: at most 32 elements, each cut to 256 bytes. They are the
// config layer's own limits for a test command, so a valid configured command is
// written whole.
const (
	maxNudgeElements     = 32
	maxNudgeElementBytes = 256
)

// maxCommitSubjectRunes, maxCommitFiles and maxCommitFileBytes bound a commit line
// (m8-d9 design 5.6): the subject is cut to 200 runes, at most 200 file names are
// kept, and each name is cut to 512 bytes.
const (
	maxCommitSubjectRunes = 200
	maxCommitFiles        = 200
	maxCommitFileBytes    = 512
)

// baseEvent carries fields present on every JSONL line.
type baseEvent struct {
	// Version is the JSONL schema version, always eventVersion.
	Version int `json:"v"`
	// Type names the event type per plan §7.
	Type string `json:"type"`
}

// userMessageEvent records a block of user text.
//
// Consecutive user.message events emitted for the same user turn are merged
// by the loader so that a RecordMerge delta does not require a separate event
type userMessageEvent struct {
	baseEvent
	Content string `json:"content"`
}

// toolCallEvent is the shape of a tool call inside assistant.message.
type toolCallEvent struct {
	ID    string          `json:"id"`
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
}

// assistantMessageEvent records an assistant turn.
type assistantMessageEvent struct {
	baseEvent
	Content   string          `json:"content"`
	ToolCalls []toolCallEvent `json:"tool_calls,omitempty"`
	// StopReason is the provider's stop reason, copied from agent.Message.
	// encodeAssistantAppend writes it whenever it is non-empty; a line written
	// before v0.1.2 has none.
	StopReason string `json:"stop_reason,omitempty"`
	// MaxTokens is the output limit sent with the request, copied from
	// agent.Message.MaxTokens. It is omitted when zero.
	MaxTokens int `json:"max_tokens,omitempty"`
}

// assistantThinkingEvent records an assistant thinking block.
type assistantThinkingEvent struct {
	baseEvent
	Content   string `json:"content"`
	Signature string `json:"signature,omitempty"`
	// Origin is agent.Thinking.Origin. It is omitted when empty, so a line
	// written before the field existed reads as empty and a block that never came
	// from openai-chat is written as it always was.
	Origin string `json:"origin,omitempty"`
}

// compactionAppliedEvent records a compaction that replaced a range of events
// with a summary message.
type compactionAppliedEvent struct {
	baseEvent
	ReplacedFrom int    `json:"replaced_from"`
	ReplacedTo   int    `json:"replaced_to"`
	Summary      string `json:"summary"`
}

// fallbackUsedEvent records one attempt to answer a request from the fallback
// endpoint after the main endpoint failed. OK is always written, false
// included.
type fallbackUsedEvent struct {
	baseEvent
	From   string `json:"from"`
	To     string `json:"to"`
	Model  string `json:"model"`
	Reason string `json:"reason"`
	OK     bool   `json:"ok"`
}

// modelChangedEvent records the main endpoint a session is using and that
// endpoint's model id at the time. Discovered is true when that model is a
// session override picked from a discover = true endpoint's served models, not
// the endpoint's configured model; it is omitted when false, so a line for a
// configured model reads as it did before the field existed.
type modelChangedEvent struct {
	baseEvent
	Endpoint   string `json:"endpoint"`
	Model      string `json:"model"`
	Discovered bool   `json:"discovered,omitempty"`
}

// agentChangedEvent records the agent profile a session is using: its name, or
// "none" for no profile, and where the profile came from ("built-in", "global"
// or "project"; empty for none).
type agentChangedEvent struct {
	baseEvent
	Name   string `json:"name"`
	Source string `json:"source"`
}

// hookRanEvent records one run of a hook: which hook, for which event, where
// its entry came from, how it ended and for how long. It has no field for the
// hook's payload, stdin, stdout or stderr, so none can be written. Error is
// omitted when empty.
type hookRanEvent struct {
	baseEvent
	Name       string `json:"name"`
	Event      string `json:"event"`
	Source     string `json:"source"`
	ExitCode   int    `json:"exit_code"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

// readOnlyEvent records that a failed hook put the session in the read-only
// state: the hook, the event it ran for and the reason. Like hookRanEvent it
// has no field for a payload or for hook output.
type readOnlyEvent struct {
	baseEvent
	Hook   string `json:"hook"`
	Event  string `json:"event"`
	Reason string `json:"reason"`
}

// nudgeEvent records one verify-before-done nudge: the turn it ended, how many
// applied patches had no command run after them, and the operator's configured
// test command. It has no field for model text, a path, a diff or a time, so none
// can be written. Command is omitted when none is configured.
type nudgeEvent struct {
	baseEvent
	Turn    int      `json:"turn"`
	Patches int      `json:"patches"`
	Command []string `json:"command,omitempty"`
}

// commitEvent records one commit made by git_commit: the turn, the full object id,
// the subject and the committed paths. It has no field for the message body, the
// trailers, the author or a diff, so none can be written. Files is always a list,
// empty rather than null.
type commitEvent struct {
	baseEvent
	Turn    int      `json:"turn"`
	ID      string   `json:"id"`
	Subject string   `json:"subject"`
	Files   []string `json:"files"`
}

// toolCompletedEvent records the result of a tool call.
type toolCompletedEvent struct {
	baseEvent
	ID        string `json:"id"`
	Tool      string `json:"tool,omitempty"`
	OK        bool   `json:"ok"`
	Content   string `json:"content,omitempty"`
	Truncated bool   `json:"truncated"`
	// DurationMS is not populated in m4-d1; the agent layer does not yet
	// surface timing. The field is reserved for m4-d3 end-to-end verification.
	DurationMS int `json:"duration_ms,omitempty"`
}

// turnStartedEvent records the beginning of a turn.
type turnStartedEvent struct {
	baseEvent
	Turn int `json:"turn"`
}

// turnCompletedEvent records the end of a turn.
type turnCompletedEvent struct {
	baseEvent
	Status string `json:"status"`
}

// usageEvent records token usage for one model call.
type usageEvent struct {
	baseEvent
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	CacheRead    int `json:"cache_read"`
	CacheWrite   int `json:"cache_write"`
	// Compaction is true when the call was a compaction summary, not a turn's
	// model call. A summary call sends a different system prompt, so the cache it
	// writes is not a rewrite of the turns' cache; LoadUsageTotals keeps it out of
	// the cache-waste count. Absent (false) in a log written before m7-d8, so an
	// old log loads with every call counted as a turn's.
	Compaction bool `json:"compaction,omitempty"`
}

// approvalScopeGrantedEvent records a session-scope approval grant.
type approvalScopeGrantedEvent struct {
	baseEvent
	Action  string `json:"action"`
	Pattern string `json:"pattern"`
}

// approvalScopesClearedEvent records that all session-scope grants were revoked.
// It carries no fields beyond the base event: it applies to every grant before it.
type approvalScopesClearedEvent struct {
	baseEvent
}

// encode turns a RecordKind and Message into one or more JSONL lines.
//
// It owns the RecordKind to plan-§7 event-type mapping. An error means the
// message cannot be represented in the current schema and is reported through
// the store's error hook; no line is queued.
func encode(kind agent.RecordKind, m agent.Message) ([][]byte, error) {
	switch kind {
	case agent.RecordAppend:
		return encodeAppend(m)
	case agent.RecordMerge:
		return encodeMerge(m)
	default:
		return nil, fmt.Errorf("unknown RecordKind %d", kind)
	}
}

// encodeAppend handles RecordAppend events.
func encodeAppend(m agent.Message) ([][]byte, error) {
	switch m.Role {
	case agent.RoleUser:
		return encodeUserAppend(m)
	case agent.RoleAssistant:
		return encodeAssistantAppend(m)
	default:
		return nil, fmt.Errorf("unknown message role %q for RecordAppend", m.Role)
	}
}

// encodeMerge handles RecordMerge events. In the current agent this is only
// used to append text to the last user message, so it emits a user.message.
func encodeMerge(m agent.Message) ([][]byte, error) {
	if m.Role != agent.RoleUser {
		return nil, fmt.Errorf("RecordMerge for role %q is not supported", m.Role)
	}
	if len(m.Content) != 1 || m.Content[0].Kind != agent.BlockText {
		return nil, fmt.Errorf("RecordMerge user message must contain exactly one text block, got %d block(s)", len(m.Content))
	}
	line, err := marshalLine(userMessageEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeUserMessage},
		Content:   m.Content[0].Text,
	})
	if err != nil {
		return nil, err
	}
	return [][]byte{line}, nil
}

// encodeUserAppend encodes a user RecordAppend.
//
// A user append is either a text message or one or more tool results, never a
// mixture in the current agent.
func encodeUserAppend(m agent.Message) ([][]byte, error) {
	if len(m.Content) == 0 {
		return nil, nil
	}
	kind := m.Content[0].Kind
	for _, b := range m.Content[1:] {
		if b.Kind != kind {
			return nil, fmt.Errorf("mixed block kinds in user RecordAppend: %v", blockKinds(m.Content))
		}
	}
	switch kind {
	case agent.BlockText:
		var text string
		for _, b := range m.Content {
			text += b.Text
		}
		line, err := marshalLine(userMessageEvent{
			baseEvent: baseEvent{Version: eventVersion, Type: eventTypeUserMessage},
			Content:   text,
		})
		if err != nil {
			return nil, err
		}
		return [][]byte{line}, nil
	case agent.BlockToolResult:
		var lines [][]byte
		for _, b := range m.Content {
			if b.Result == nil {
				return nil, fmt.Errorf("BlockToolResult with nil Result")
			}
			line, err := marshalLine(toolCompletedEvent{
				baseEvent: baseEvent{Version: eventVersion, Type: eventTypeToolCompleted},
				ID:        b.Result.CallID,
				OK:        !b.Result.IsError,
				Content:   b.Result.Content,
				Truncated: b.Result.Truncated,
			})
			if err != nil {
				return nil, err
			}
			lines = append(lines, line)
		}
		return lines, nil
	default:
		return nil, fmt.Errorf("unsupported block kind in user RecordAppend: %v", kind)
	}
}

// encodeAssistantAppend encodes an assistant RecordAppend.
//
// Thinking blocks are emitted as separate assistant.thinking events. Text and
// tool-call blocks are emitted as a single assistant.message event; the plan §7
// representation places text in content and tool calls in tool_calls, so the
// original interleaving of text and tool calls within one message is flattened.
//
// m.StopReason and m.MaxTokens are written on the assistant.message line, each
// omitted when empty or zero. A message of thinking blocks only writes no
// assistant.message line, so its stop reason and limit are not recorded.
func encodeAssistantAppend(m agent.Message) ([][]byte, error) {
	var lines [][]byte
	var text string
	var calls []toolCallEvent
	for _, b := range m.Content {
		switch b.Kind {
		case agent.BlockText:
			text += b.Text
		case agent.BlockThinking:
			if b.Thinking == nil {
				return nil, fmt.Errorf("BlockThinking with nil Thinking")
			}
			line, err := marshalLine(assistantThinkingEvent{
				baseEvent: baseEvent{Version: eventVersion, Type: eventTypeAssistantThinking},
				Content:   b.Thinking.Text,
				Signature: b.Thinking.Signature,
				Origin:    b.Thinking.Origin,
			})
			if err != nil {
				return nil, err
			}
			lines = append(lines, line)
		case agent.BlockToolCall:
			if b.ToolCall == nil {
				return nil, fmt.Errorf("BlockToolCall with nil ToolCall")
			}
			calls = append(calls, toolCallEvent{
				ID:    b.ToolCall.ID,
				Tool:  b.ToolCall.Name,
				Input: b.ToolCall.Input,
			})
		default:
			return nil, fmt.Errorf("unsupported block kind in assistant RecordAppend: %v", b.Kind)
		}
	}
	if text != "" || len(calls) > 0 {
		line, err := marshalLine(assistantMessageEvent{
			baseEvent:  baseEvent{Version: eventVersion, Type: eventTypeAssistantMessage},
			Content:    text,
			ToolCalls:  calls,
			StopReason: m.StopReason,
			MaxTokens:  m.MaxTokens,
		})
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// marshalLine marshals v to a single JSONL line terminated by a newline.
func marshalLine(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// marshalTurnStarted returns a JSONL line for a turn.started event.
func marshalTurnStarted(turn int) ([]byte, error) {
	return marshalLine(turnStartedEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeTurnStarted},
		Turn:      turn,
	})
}

// marshalTurnCompleted returns a JSONL line for a turn.completed event.
func marshalTurnCompleted(status string) ([]byte, error) {
	return marshalLine(turnCompletedEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeTurnCompleted},
		Status:    status,
	})
}

// marshalUsage returns a JSONL line for a usage event. compaction marks the
// call as a compaction summary's.
func marshalUsage(u agent.Usage, compaction bool) ([]byte, error) {
	return marshalLine(usageEvent{
		baseEvent:    baseEvent{Version: eventVersion, Type: eventTypeUsage},
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		CacheRead:    u.CacheReadTokens,
		CacheWrite:   u.CacheWriteTokens,
		Compaction:   compaction,
	})
}

// marshalApprovalScopeGranted returns a JSONL line for an approval.scope_granted event.
func marshalApprovalScopeGranted(action, pattern string) ([]byte, error) {
	return marshalLine(approvalScopeGrantedEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeApprovalScopeGranted},
		Action:    action,
		Pattern:   pattern,
	})
}

// marshalApprovalScopesCleared returns a JSONL line for an approval.scopes_cleared event.
func marshalApprovalScopesCleared() ([]byte, error) {
	return marshalLine(approvalScopesClearedEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeApprovalScopesCleared},
	})
}

// marshalCompactionApplied returns a JSONL line for a compaction.applied event.
func marshalCompactionApplied(from, to int, summary string) ([]byte, error) {
	return marshalLine(compactionAppliedEvent{
		baseEvent:    baseEvent{Version: eventVersion, Type: eventTypeCompactionApplied},
		ReplacedFrom: from,
		ReplacedTo:   to,
		Summary:      summary,
	})
}

// marshalFallbackUsed returns a JSONL line for a fallback_used event.
func marshalFallbackUsed(from, to, model, reason string, ok bool) ([]byte, error) {
	return marshalLine(fallbackUsedEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeFallbackUsed},
		From:      from,
		To:        to,
		Model:     model,
		Reason:    reason,
		OK:        ok,
	})
}

// marshalModelChanged returns a JSONL line for a model_changed event. discovered
// is written only when true.
func marshalModelChanged(endpoint, model string, discovered bool) ([]byte, error) {
	return marshalLine(modelChangedEvent{
		baseEvent:  baseEvent{Version: eventVersion, Type: eventTypeModelChanged},
		Endpoint:   endpoint,
		Model:      model,
		Discovered: discovered,
	})
}

// marshalAgentChanged returns a JSONL line for an agent_changed event.
func marshalAgentChanged(name, source string) ([]byte, error) {
	return marshalLine(agentChangedEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeAgentChanged},
		Name:      name,
		Source:    source,
	})
}

// marshalHookRan returns a JSONL line for a hook_ran event. errText is passed
// through cleanHookText, so it is one line of at most maxHookTextBytes bytes.
func marshalHookRan(name, event, source string, exitCode int, durationMS int64, errText string) ([]byte, error) {
	return marshalLine(hookRanEvent{
		baseEvent:  baseEvent{Version: eventVersion, Type: eventTypeHookRan},
		Name:       name,
		Event:      event,
		Source:     source,
		ExitCode:   exitCode,
		DurationMS: durationMS,
		Error:      cleanHookText(errText),
	})
}

// marshalReadOnly returns a JSONL line for a read_only event. reason is passed
// through cleanHookText.
func marshalReadOnly(hook, event, reason string) ([]byte, error) {
	return marshalLine(readOnlyEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeReadOnly},
		Hook:      hook,
		Event:     event,
		Reason:    cleanHookText(reason),
	})
}

// marshalNudge returns a JSONL line for a nudge event. Each element of command
// is made one line and cut to maxNudgeElementBytes bytes, and only the first
// maxNudgeElements elements are kept; an empty command is left out of the line.
func marshalNudge(turn, patches int, command []string) ([]byte, error) {
	var cleaned []string
	for i, el := range command {
		if i >= maxNudgeElements {
			break
		}
		cleaned = append(cleaned, cleanText(el, maxNudgeElementBytes))
	}
	return marshalLine(nudgeEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeNudge},
		Turn:      turn,
		Patches:   patches,
		Command:   cleaned,
	})
}

// marshalCommit returns a JSONL line for a commit event. The subject is cut at its
// first newline, cleaned with cleanText (so a control, format or line-separator
// character becomes a space) and cut to maxCommitSubjectRunes runes. Only the first
// maxCommitFiles names are kept, each cleaned with cleanText and cut to
// maxCommitFileBytes bytes on a character boundary. id is written as given.
func marshalCommit(turn int, id, subject string, files []string) ([]byte, error) {
	first, _, _ := strings.Cut(subject, "\n")
	// No byte cut here: the rune cut below is the subject's limit. cleanText turns
	// each invalid byte into U+FFFD, three bytes, so the cap is set past anything
	// the mapping can produce rather than at len(first).
	first = cleanText(first, utf8.UTFMax*len(first))
	if r := []rune(first); len(r) > maxCommitSubjectRunes {
		first = string(r[:maxCommitSubjectRunes])
	}
	cleaned := make([]string, 0, min(len(files), maxCommitFiles))
	for i, f := range files {
		if i >= maxCommitFiles {
			break
		}
		cleaned = append(cleaned, cleanText(f, maxCommitFileBytes))
	}
	return marshalLine(commitEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeCommit},
		Turn:      turn,
		ID:        id,
		Subject:   first,
		Files:     cleaned,
	})
}

// cleanHookText makes text safe to keep in a hook line: every control character
// (a newline, a tab, an escape), every format character (unicode.Cf, such as a
// zero-width joiner or a bidirectional override) and the two Unicode line
// separators (U+2028, category Zl, and U+2029, category Zp) becomes a space, and
// the result is cut to maxHookTextBytes bytes without splitting a UTF-8
// character. The separators are not control characters, and json.Marshal writes
// them as escapes, but a viewer that shows the decoded text breaks the line at
// them, so they go too. The caller owns what the text says; this only bounds its
// shape, so a hook's output cannot put a long or multi-line string into the
// session file.
func cleanHookText(text string) string {
	return cleanText(text, maxHookTextBytes)
}

// cleanText is cleanHookText with the cut length as a parameter: it replaces
// every control, format and line-separator character with a space and cuts the
// result to max bytes without splitting a UTF-8 character. A nudge line's command
// elements use it with their own, longer cap.
func cleanText(text string, max int) string {
	out := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return ' '
		}
		return r
	}, text)
	if len(out) <= max {
		return out
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(out[cut]) {
		cut--
	}
	return out[:cut]
}

// blockKinds returns the kinds of blocks for error messages.
func blockKinds(blocks []agent.Block) []agent.BlockKind {
	kinds := make([]agent.BlockKind, len(blocks))
	for i, b := range blocks {
		kinds[i] = b.Kind
	}
	return kinds
}
