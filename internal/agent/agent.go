// Package agent implements the turn state machine for multi-turn conversations with tools.
//
// The agent coordinates between a Model (provider interface), Tools (execution interface),
// and a Recorder (session log interface). It is testable in isolation with fakes.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// ErrStreamProtocol indicates a violation of the model stream protocol.
var ErrStreamProtocol = errors.New("agent: model stream protocol violation")

// ErrStreamFailed indicates the model stream emitted an EventError whose Err was
// nil. Turn returns it as is, not wrapped.
var ErrStreamFailed = errors.New("agent: model stream error event without an error")

// ErrMaxTurnsExceeded indicates the turn reached the maximum number of tool
// rounds without the model producing a final answer.
var ErrMaxTurnsExceeded = errors.New("agent: max turns exceeded")

// ErrContextOverflow indicates a turn could not be sent because the assembled
// request exceeded the model's context window. ui-spec §6.3.
var ErrContextOverflow = errors.New("agent: context overflow")

// ErrToolNameHallucination indicates the model exhausted the allowed retries for
// hallucinated tool names.
var ErrToolNameHallucination = errors.New("agent: tool name hallucination retries exhausted")

// Tool error kinds returned to the model in result blocks. They mirror the
// plan §3.3 vocabulary without importing the implementation tool package.
const (
	toolErrPolicyDenied = "policy_denied"
	toolErrCancelled    = "cancelled"
	toolErrInputInvalid = "tool_input_invalid"
	toolErrReplyCutOff  = "reply_cut_off"
)

// StopMaxTokens is the StopReason value of a message that stopped at the output
// limit. It is the same string the provider package carries as
// provider.StopMaxTokens: this package may not import provider, so the value is
// repeated here as a plain string, and a test in the app package, which sees both,
// pins the two equal.
const StopMaxTokens = "max_tokens"

// The exported texts below are the starts of the results this package makes
// itself for a tool call, as opposed to results a tool made. The session export's
// document step reads a patch's or a command's fate from the start of such a
// result (internal/session/export_texts.go holds only the tools' texts, not
// these), so the starts are exported constants that the export and the agent
// share; the rest of each text stays private. A test in this package pins that
// every agent-made result begins with them.
const (
	// NotRunPrefix begins the content of every result for a call that was not run
	// (cut-off reply, repeated call stopped by the user, earlier call failed).
	NotRunPrefix = "not run: "

	// CancelledContent is the whole content of the result for a call that was
	// cancelled.
	CancelledContent = "cancelled"

	// UnknownToolPrefix begins the content of the result for a call to a tool
	// name that is not in the registry; the quoted name follows.
	UnknownToolPrefix = "unknown tool "

	// NotRunCutOffReason is the reason stem that follows NotRunPrefix when the
	// reply was cut off at the output limit.
	NotRunCutOffReason = "the reply was cut off"

	// NotRunRepeatedReason is the reason stem that follows NotRunPrefix when the
	// user stopped the turn after the same call was repeated.
	NotRunRepeatedReason = "the user stopped this turn after the same call was repeated"

	// NotRunEarlierFailedReason is the reason stem that follows NotRunPrefix when
	// an earlier call in the same message failed.
	NotRunEarlierFailedReason = "an earlier call in this message failed"
)

// cutOffResultContent is the content of the error result given to every tool
// call of a message that stopped at the output limit. It is fixed text so the
// session log and the model both see the same words.
const cutOffResultContent = NotRunPrefix + NotRunCutOffReason + " at the output limit before this call was complete; send it again with smaller input, or split the work into smaller steps"

// defaultMaxToolRounds is the default number of tool rounds a Turn is allowed
// before the max-turn guard trips (config key agent.max_tool_rounds).
const defaultMaxToolRounds = 25

// maxHallucinationRetries is the default number of retries the model gets for
// hallucinated tool names before Turn returns ErrToolNameHallucination (config
// key agent.unknown_tool_retries).
const maxHallucinationRetries = 2

// Role is the role of a message sender.
type Role string

const (
	// RoleUser is a user message.
	RoleUser Role = "user"
	// RoleAssistant is an assistant message.
	RoleAssistant Role = "assistant"
)

// BlockKind identifies the kind of block in a message.
type BlockKind int

const (
	// BlockText is a text block.
	BlockText BlockKind = iota
	// BlockThinking is a thinking block.
	BlockThinking
	// BlockToolCall is a tool call block.
	BlockToolCall
	// BlockToolResult is a tool result block.
	BlockToolResult
)

// String returns the string representation of a BlockKind.
func (b BlockKind) String() string {
	switch b {
	case BlockText:
		return "BlockText"
	case BlockThinking:
		return "BlockThinking"
	case BlockToolCall:
		return "BlockToolCall"
	case BlockToolResult:
		return "BlockToolResult"
	default:
		return "BlockUnknown"
	}
}

// Thinking is a reasoning block. Signature and Data are opaque, provider-issued
// continuation tokens. They must be echoed back byte-identical within a turn,
// at every thinking level.
type Thinking struct {
	// Text is the thinking text.
	Text string
	// Signature is an opaque provider-issued token for continuation.
	Signature string
	// Redacted is true if Text is empty and Data carries the opaque content.
	Redacted bool
	// Data is the opaque content of a redacted block, echoed back unchanged.
	Data string
	// DropOnSummary is the M4-compaction marker. When true, compactors must
	// drop this block rather than summarise it. It is set by the agent on every
	// assembled thinking block and preserved by the deep-copy helpers.
	DropOnSummary bool
	// Origin names the wire format that produced the block, so a later request
	// to an endpoint of another format can tell whether to send it. It holds the
	// name of any api other than anthropic-messages; "openai-chat" is the one in
	// use: thinking an openai-chat endpoint made from reasoning text, which
	// carries no signature and is not meant to be sent to a Messages endpoint. A
	// Messages endpoint drops every block with a non-empty Origin. Empty means
	// anthropic-messages or unknown, and is what every block made before the
	// field existed holds. It is a plain string
	// because internal/agent does not import internal/provider.
	Origin string
}

// ToolCall is a tool call in an assistant message.
type ToolCall struct {
	// ID is the provider's own id; requests, approvals and results correlate on it.
	ID string
	// Name is the name of the tool being called.
	Name string
	// Input is the tool input as complete, valid JSON.
	Input json.RawMessage
}

// ToolResult is the result of a tool invocation, returned by Tools.Invoke.
type ToolResult struct {
	// OK is true if the tool execution succeeded.
	OK bool
	// Content is the tool output or error message.
	Content string
	// Truncated is true if the output was truncated.
	Truncated bool
	// ErrorKind is the error kind, for structured error handling.
	ErrorKind string
}

// ResultBlock is a tool result in a message sent back to the model.
type ResultBlock struct {
	// CallID is the ID of the tool call this result answers.
	CallID string
	// Content is the result content.
	Content string
	// IsError is true if this is an error result.
	IsError bool
	// Truncated is true if the tool truncated its output. It is carried from
	// ToolResult so a recorded session can tell a truncated result from a
	// complete one; whether the provider adapter shows it to the model is the
	// adapter's decision, not the agent's.
	Truncated bool
	// ErrorKind is the error kind for structured error handling.
	ErrorKind string
}

// Block is a block of content in a message.
type Block struct {
	// Kind identifies the kind of block.
	Kind BlockKind
	// Text is the content for BlockText.
	Text string
	// Thinking is the reasoning block for BlockThinking.
	Thinking *Thinking
	// ToolCall is the tool call for BlockToolCall.
	ToolCall *ToolCall
	// Result is the tool result for BlockToolResult.
	Result *ResultBlock
}

// Message is a message in the conversation.
type Message struct {
	// Role is the sender's role.
	Role Role
	// Content is the message content blocks.
	Content []Block
	// StopReason is the provider's stop reason for an assistant message built
	// from a stream, or read back from a session log. It is empty on every other
	// message. It is metadata for the Recorder and the transcript: the model
	// adapter encodes Role and Content only, so it never reaches a request.
	StopReason string
	// MaxTokens is the output limit sent with the request that produced an
	// assistant message built from a stream, or read back from a session log;
	// zero when none was recorded. Like StopReason it is never sent back.
	MaxTokens int
}

// ToolSpec is a tool specification sent to the model.
type ToolSpec struct {
	// Name is the tool name.
	Name string
	// Description is the tool description.
	Description string
	// InputSchema is the tool input schema as JSON.
	InputSchema json.RawMessage
}

// Request is a request to the model.
type Request struct {
	// Messages is the conversation history.
	Messages []Message
	// Tools is the available tool specifications.
	Tools []ToolSpec
	// MaxTokens is the maximum output tokens.
	MaxTokens int
	// System is the first system block: the static part of the system prompt.
	// The agent package does not import provider, so this is a plain string; the
	// app adapter maps it to provider.SystemBlock slices.
	System string
	// SystemDynamic is the second system block: the per-repository and
	// per-profile part of the system prompt. Empty means no second block.
	SystemDynamic string
}

// EventType identifies the type of stream event.
type EventType int

const (
	// EventTextDelta is a text delta event.
	EventTextDelta EventType = iota
	// EventThinkingDelta is a thinking delta event.
	EventThinkingDelta
	// EventThinkingDone is a thinking done event.
	EventThinkingDone
	// EventToolCallStart is a tool call start event.
	EventToolCallStart
	// EventToolCallDelta is a tool call delta event.
	EventToolCallDelta
	// EventToolCallEnd is a tool call end event.
	EventToolCallEnd
	// EventMessageDone is a message done event.
	EventMessageDone
	// EventError is an error event.
	EventError
	// EventUsage reports token consumption for the turn. It is emitted by the
	// agent after EventMessageDone when the model supplied usage data.
	EventUsage
	// EventNudge says the turn is ending with text only while applied patches have
	// had no command run after them. The agent emits it from Turn itself, never
	// from the model's stream, once per stretch of patches, after the final
	// message's events and before Turn returns. Event.Patches carries the count.
	// It is a message to the user: it is not added to the conversation, the
	// request or any tool result, so the model is not told it was sent. See
	// VerifyTracker.
	EventNudge
)

// String returns the string representation of an EventType.
func (e EventType) String() string {
	switch e {
	case EventTextDelta:
		return "EventTextDelta"
	case EventThinkingDelta:
		return "EventThinkingDelta"
	case EventThinkingDone:
		return "EventThinkingDone"
	case EventToolCallStart:
		return "EventToolCallStart"
	case EventToolCallDelta:
		return "EventToolCallDelta"
	case EventToolCallEnd:
		return "EventToolCallEnd"
	case EventMessageDone:
		return "EventMessageDone"
	case EventError:
		return "EventError"
	case EventUsage:
		return "EventUsage"
	case EventNudge:
		return "EventNudge"
	default:
		return "EventUnknown"
	}
}

// Usage tracks token usage.
type Usage struct {
	// InputTokens is the number of input tokens used.
	InputTokens int
	// OutputTokens is the number of output tokens used.
	OutputTokens int
	// CacheReadTokens is the number of tokens read from cache.
	CacheReadTokens int
	// CacheWriteTokens is the number of tokens written to cache.
	CacheWriteTokens int
}

// Nonzero reports whether any of the four token counts is above zero. A Usage
// that is all zero carries nothing worth recording.
func (u Usage) Nonzero() bool {
	return u.InputTokens > 0 || u.OutputTokens > 0 ||
		u.CacheReadTokens > 0 || u.CacheWriteTokens > 0
}

// Event is an event emitted during model streaming.
type Event struct {
	// Type is the event type.
	Type EventType
	// Text is the text fragment for TextDelta, ThinkingDelta, or ToolCallDelta.
	Text string
	// Thinking is the complete thinking block for ThinkingDone.
	Thinking *Thinking
	// ToolCall is the complete tool call for ToolCallEnd, or partial for ToolCallStart.
	ToolCall *ToolCall
	// Usage is the token usage for MessageDone.
	Usage *Usage
	// StopReason is the stop reason for MessageDone.
	StopReason string
	// Err is the error for EventError.
	Err error
	// Patches is the number of applied patches with no command run after them, for
	// EventNudge: 1 or more. It is zero on every other event.
	Patches int
}

// ModelInfo holds model capability information.
type ModelInfo struct {
	// ContextWindow is the model's context window size in tokens.
	ContextWindow int
	// MaxOutput is the maximum output tokens.
	MaxOutput int
}

// Model is the interface for a model provider.
type Model interface {
	// Stream sends a request to the model and streams events through the callback.
	// It is cancelled when ctx is cancelled.
	Stream(ctx context.Context, req Request, onEvent func(Event)) error
	// Info returns the model's capability information.
	Info() ModelInfo
}

// Tools is the interface for tool execution.
type Tools interface {
	// Describe returns the list of available tools.
	Describe() []ToolSpec
	// Invoke executes a tool call and returns the result.
	Invoke(ctx context.Context, c ToolCall) ToolResult
}

// UnrunReporter is an optional interface a Tools implementation may also
// implement. Turn calls Unrun for each call of a message that stopped at the
// output limit, which Turn answers without invoking it, so that whatever shows
// the call can show it as failed. Unrun gets the result block Turn appends to
// the conversation for that call.
type UnrunReporter interface {
	// Unrun reports that call c was not invoked and was answered with r.
	Unrun(ctx context.Context, c ToolCall, r ResultBlock)
}

// ToolRefuser is an optional interface a Tools implementation may also
// implement. Describe lists the tools offered to the model; a tool that is
// registered but withheld, as an agent profile withholds it, is not in that list.
// Refuses reports that name is such a tool. Turn still invokes a call to a name
// that Refuses accepts, so the implementation's Invoke can refuse it with a
// result that says why; a call to a name that is neither in Describe nor
// accepted by Refuses is answered as an unknown tool and not invoked.
type ToolRefuser interface {
	// Refuses reports that name is a tool the implementation holds and withholds
	// from Describe.
	Refuses(name string) bool
}

// RecordKind says how a recorded message relates to the conversation.
type RecordKind int

const (
	// RecordAppend means the message is a new message appended to the end of the
	// conversation. It is the zero value.
	RecordAppend RecordKind = iota
	// RecordMerge means the message is not a new message: its Content blocks are
	// appended to the Content of the conversation's last message, which has the
	// same Role as the recorded message.
	RecordMerge
)

// Recorder receives every change Turn makes to a Conversation, in the order Turn
// makes it.
//
// Contract. Replaying the records in order onto the conversation as Turn found it
// rebuilds the conversation exactly: RecordAppend appends the message as a new
// message, RecordMerge appends the message's Content blocks to the Content of the
// last message. Nothing else changes the conversation, and nothing is recorded
// that is not in it: the partial assistant message of a failed stream is never
// appended to the conversation and so is never recorded. Turn hands Record a deep
// copy that the Recorder owns; it may keep or modify the copy, and nothing it does
// can reach the conversation or a later request. Record is called synchronously
// from Turn and must not call back into the Agent.
type Recorder interface {
	// Record records one change to the conversation.
	Record(kind RecordKind, m Message)
}

// Conversation holds the message history for a multi-turn conversation.
type Conversation struct {
	// Messages is the conversation history.
	Messages []Message
}

// TurnLimits are the three configurable limits of a Turn (config keys
// agent.max_tool_rounds, agent.unknown_tool_retries and agent.loop_threshold).
// They are plain values passed in at construction, never package variables, so
// turns with different limits can run side by side.
type TurnLimits struct {
	// MaxToolRounds is the number of tool rounds a Turn may use before it returns
	// ErrMaxTurnsExceeded. A value below 1 means the default, defaultMaxToolRounds.
	MaxToolRounds int
	// UnknownToolRetries is the number of retries the model gets for unknown tool
	// names. Zero is a real value (no retry); a negative value means the default,
	// maxHallucinationRetries.
	UnknownToolRetries int
	// LoopThreshold is the run length at which a repeated call is put to the
	// user. A value below 1 means the default, loopThreshold.
	LoopThreshold int
}

// DefaultTurnLimits returns the built-in limits, the values the agent used
// before the keys existed.
func DefaultTurnLimits() TurnLimits {
	return TurnLimits{
		MaxToolRounds:      defaultMaxToolRounds,
		UnknownToolRetries: maxHallucinationRetries,
		LoopThreshold:      loopThreshold,
	}
}

// effective returns l with every unset value replaced by its default.
func (l TurnLimits) effective() TurnLimits {
	d := DefaultTurnLimits()
	if l.MaxToolRounds < 1 {
		l.MaxToolRounds = d.MaxToolRounds
	}
	if l.UnknownToolRetries < 0 {
		l.UnknownToolRetries = d.UnknownToolRetries
	}
	if l.LoopThreshold < 1 {
		l.LoopThreshold = d.LoopThreshold
	}
	return l
}

// VerifyTracker holds the state behind the verify-before-done nudge: how many
// patches have been applied since the last command that ran to an exit, and
// whether the nudge for that stretch has been taken. It exists because that state
// must outlive a prompt, and an Agent is built anew for each prompt; the caller
// (the App) holds one tracker and hands it to every Agent as Agent.Verify.
//
// The caller writes it (PatchApplied, CommandRan, Reset) and the Agent reads it
// (Take). Deciding what counts as an applied patch or as a command that ran is the
// caller's: this package knows neither tool names nor results of that kind. The
// methods are safe for concurrent use, because tool execution runs on the turn's
// goroutine while a reset can come from another. The zero value is ready to use
// and holds no pending patches. Every method is a no-op on a nil *VerifyTracker
// (Take returns 0, false), as a nil hook host is elsewhere in the module, so a
// caller built without one (a test App, say) cannot panic; leave Agent.Verify nil
// to switch the feature off.
type VerifyTracker struct {
	mu sync.Mutex
	// patches is the number of applied patches since the last command that ran.
	patches int
	// nudged is true once Take has returned ok for the current stretch. A new
	// applied patch clears it.
	nudged bool
}

// PatchApplied records one applied patch: it adds to the count and re-arms the
// nudge, so a new stretch can nudge again after an earlier one was taken. It does
// nothing on a nil receiver.
func (v *VerifyTracker) PatchApplied() {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.patches++
	v.nudged = false
}

// CommandRan records a command that ran to an exit: no patch is pending any more.
// The caller decides which commands qualify; a command that was refused, never
// started, was cancelled or timed out must not be reported here. It does nothing
// on a nil receiver.
func (v *VerifyTracker) CommandRan() {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.patches = 0
	v.nudged = false
}

// Reset clears the pending state, as CommandRan does. It is for the points where
// nothing can be pending any more: a successful undo, a new session, a resume. It
// does nothing on a nil receiver.
func (v *VerifyTracker) Reset() {
	v.CommandRan()
}

// Take reports whether a nudge is due, and if so spends it. It returns the number
// of applied patches and true when at least one patch is pending and the nudge for
// this stretch has not been taken, and then marks it taken, so a second call
// returns false until PatchApplied, CommandRan or Reset is called. Otherwise it
// returns 0 and false and changes nothing. On a nil receiver it returns 0, false.
func (v *VerifyTracker) Take() (patches int, ok bool) {
	if v == nil {
		return 0, false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.patches == 0 || v.nudged {
		return 0, false
	}
	v.nudged = true
	return v.patches, true
}

// Agent implements the turn state machine for multi-turn conversations.
type Agent struct {
	// Model is the provider interface.
	Model Model
	// Tools is the tool execution interface.
	Tools Tools
	// Recorder records changes to the conversation. May be nil.
	Recorder Recorder
	// MaxTokens is the maximum output tokens for requests.
	MaxTokens int
	// System is the static part of the system prompt sent with every model
	// request. It is set at construction and treated as stable for the life of the
	// session, which keeps the prompt cache friendly. The plan requires the prompt
	// on every request; storing it on the Agent is a spec-silent design choice.
	System string
	// SystemDynamic is the per-repository and per-profile part of the system
	// prompt, sent after System as a second block. Set at construction, stable
	// for the turn. Empty means no second block.
	SystemDynamic string
	// Limits are the turn limits. Nil means the built-in defaults; a non-nil value
	// is used as given, with TurnLimits' rules for unset fields.
	Limits *TurnLimits
	// Verify is the tracker behind the verify-before-done nudge. Nil switches the
	// feature off: Turn then behaves exactly as it does without the field. A
	// non-nil tracker is shared by the Agents of one App and is never copied.
	Verify *VerifyTracker
}

// Turn runs one user turn: it adds userText to conv, calls the model, invokes the
// tool calls the model returns, and calls the model again with the results, until
// a model message carries no tool calls.
//
// User text. If the last message of conv is a user message, userText is added to
// it as a further BlockText block (a merge, recorded as RecordMerge) and no second
// user message is created. That is the state a failed Turn leaves behind: the
// conversation keeps everything that happened, so it can end on the user message
// (an error before any assistant reply) or on a tool-results message (an error in
// a later round). Otherwise userText becomes a new user message (RecordAppend).
// A failed Turn never removes anything it added.
//
// Each round, in order:
//   - Model.Stream gets a deep copy of the conversation; the tool specs are
//     passed as Tools.Describe returns them, not copied.
//   - The streamed events are accumulated into an assistant message. The agent
//     enforces the stream protocol: EventMessageDone must arrive, and be the last
//     event; text, EventToolCallEnd and EventMessageDone are rejected while a
//     thinking block is open; the message must have at least one block; the
//     payloads of EventThinkingDone and EventToolCallEnd must be non-nil. Events
//     the agent does not accumulate (EventToolCallStart, EventToolCallDelta) are
//     only forwarded, even while a thinking block is open: the call they describe
//     is rejected at its EventToolCallEnd if the block is still open then. An
//     EventError is accepted before EventMessageDone, when it is the first error;
//     after EventMessageDone it is an event after MessageDone like any other.
//     A message made only of thinking blocks is valid: it has at least one block,
//     so it is appended, and with no tool calls it ends the Turn. Payloads are
//     copied; the model's own structs are never modified or stored.
//   - The assistant message is appended and recorded.
//   - Without tool calls, Turn returns nil, after the nudge check below. With
//     tool calls, they are invoked sequentially, in order, each with a copy of
//     its ToolCall, and every result goes into one user message that is appended
//     and recorded.
//   - Each known tool call that is to be invoked is put to a loop guard first;
//     the guard lives for this Turn only. See loopGuard, LoopApprover and
//     ErrLoopRejected. The guard notes the call it is given before it decides,
//     and Turn notes some calls it answers without running, among them the
//     calls of a StopMaxTokens message, below, none of which is invoked.
//     invokeTools says which calls are noted and which are not.
//   - Where the assistant message's StopReason is StopMaxTokens and it
//     has tool calls, none is invoked: each gets an error result of kind
//     reply_cut_off with fixed content, Tools is told through UnrunReporter when
//     it implements it, the results are appended and recorded as one user
//     message, and the loop goes on. The round counts toward the tool-round
//     limit and not toward the hallucination retries.
//
// Forwarding. emit gets each event the agent accepts, in arrival order, after the
// agent has taken its own copy of the payload. An event that violates the protocol
// is not forwarded, and neither is any event after the first error; an EventError
// is forwarded when it is the first error. emit may be nil. One event is not the
// model's: EventNudge, which Turn itself emits, see below. On each error path the
// events that reach emit are:
//   - EventError (with or without Err): the events before it, and the EventError.
//   - Protocol violation by an event, including an event after EventMessageDone:
//     the events before the violating event; not the violating event, not the rest.
//   - Model.Stream returning an error: every event the agent accepted before it.
//   - Stream ending without EventMessageDone, or with an empty message: every
//     event of the stream.
//
// Nudge. When Verify is non-nil and emit is not, a model message that ends the
// Turn (no tool calls) can be followed by one EventNudge, emitted after the
// message's own events, usage included, and before Turn returns. It is emitted
// only when all of these hold: the message's StopReason is not StopMaxTokens, it
// holds at least one text block that is not blank, and Verify.Take reports a
// nudge due. Take is called last, so a check that fails earlier does not spend the
// nudge. No error return, no cancel and no tool-round limit emits one, and it is
// never added to the conversation or the Recorder.
//
// Errors. The first error of a round wins. Errors found in events are kept in
// preference to the error Model.Stream returns afterwards: an earlier
// EventError or violation is the cause, a later Stream error a consequence. An
// EventError carrying Err returns that Err wrapped as "agent: model stream: ...";
// one without Err returns ErrStreamFailed as is; a violation wraps
// ErrStreamProtocol with its reason; a Stream error is wrapped as "agent: model
// stream: ...". Turn never returns nil on a failed round, and the partial
// assistant message of a failed round is not appended.
func (a *Agent) Turn(ctx context.Context, conv *Conversation, userText string, emit func(Event)) error {
	a.addUserText(conv, userText)

	toolRounds := 0
	hallucinationRetries := 0
	limits := DefaultTurnLimits()
	if a.Limits != nil {
		limits = a.Limits.effective()
	}
	guard := &loopGuard{threshold: limits.LoopThreshold}

	for {
		if toolRounds >= limits.MaxToolRounds {
			return fmt.Errorf("%w: %d tool rounds exceeded limit of %d", ErrMaxTurnsExceeded, toolRounds, limits.MaxToolRounds)
		}

		req := Request{
			Messages:      copyMessages(conv.Messages),
			Tools:         a.Tools.Describe(),
			MaxTokens:     a.MaxTokens,
			System:        a.System,
			SystemDynamic: a.SystemDynamic,
		}

		assistant, err := a.streamAssistant(ctx, req, emit)
		if err != nil {
			return err
		}

		calls := toolCalls(assistant)

		// validateCallIDs runs before appendMessage because a malformed
		// assistant message is not something that happened; the Recorder
		// contract keeps history only for turns that occurred.
		if err := validateCallIDs(calls); err != nil {
			return err
		}

		// The assistant message is committed only once its tool calls have
		// identifiers the agent can answer unambiguously.
		a.appendMessage(conv, assistant)

		if len(calls) == 0 {
			a.nudgeIfDue(assistant, emit)
			return nil
		}

		// A message whose StopReason is StopMaxTokens may hold a call whose
		// input was cut off, and the calls before it were written under the
		// same cut-off reply. None of them is invoked: each gets the fixed
		// error result and the loop goes on, so the model sees why next round.
		// The round counts toward toolRounds but is not a hallucination.
		if assistant.StopReason == StopMaxTokens {
			results := cutOffResults(calls)
			for _, tc := range calls {
				guard.note(tc)
			}
			if rep, ok := a.Tools.(UnrunReporter); ok {
				for i, tc := range calls {
					rep.Unrun(ctx, copyToolCall(tc), results[i])
				}
			}
			a.appendMessage(conv, resultMessage(results))
			toolRounds++
			continue
		}

		results, hasHallucination, err := a.invokeTools(ctx, guard, calls)
		if err != nil {
			// Cancellation, a rejected loop and a failed loop approval after the
			// assistant message was appended must leave a result block for every
			// tool_use id, with cancelled for the calls that did not finish.
			if errors.Is(err, context.Canceled) || errors.Is(err, ErrLoopRejected) || errors.Is(err, errLoopApproval) {
				a.appendMessage(conv, resultMessage(results))
			}
			return err
		}

		a.appendMessage(conv, resultMessage(results))
		toolRounds++
		if hasHallucination {
			hallucinationRetries++
			if hallucinationRetries > limits.UnknownToolRetries {
				return fmt.Errorf("%w: model produced unknown tool names %d times", ErrToolNameHallucination, hallucinationRetries)
			}
		}
	}
}

// nudgeIfDue emits EventNudge through emit when the verify-before-done check
// says so, and does nothing otherwise. It is called at the one clean end of a
// Turn, with the assistant message that has no tool calls.
//
// It does nothing when Verify is nil, when emit is nil (the nudge would have
// nowhere to go, and taking it would silence the next one; the App always passes
// an emit), when the message stopped at the output limit (it did not claim to be
// done), or when it holds no text block with a non-blank text (a thinking-only
// message is valid but says nothing to verify). Verify.Take is asked last, so a
// condition that fails earlier leaves the nudge unspent.
//
// Side effects: when a nudge is due, spends it in Verify and calls emit once.
func (a *Agent) nudgeIfDue(assistant Message, emit func(Event)) {
	if a.Verify == nil || emit == nil {
		return
	}
	if assistant.StopReason == StopMaxTokens || !hasNonBlankText(assistant) {
		return
	}
	if patches, ok := a.Verify.Take(); ok {
		emit(Event{Type: EventNudge, Patches: patches})
	}
}

// hasNonBlankText reports whether m has a text block that holds something other
// than white space.
func hasNonBlankText(m Message) bool {
	for _, b := range m.Content {
		if b.Kind == BlockText && strings.TrimSpace(b.Text) != "" {
			return true
		}
	}
	return false
}

// addUserText adds userText to conv: as a further text block of the last message
// when that is a user message, otherwise as a new user message. Both are recorded.
func (a *Agent) addUserText(conv *Conversation, userText string) {
	block := Block{Kind: BlockText, Text: userText}
	if n := len(conv.Messages); n > 0 && conv.Messages[n-1].Role == RoleUser {
		last := &conv.Messages[n-1]
		last.Content = append(last.Content, block)
		a.record(RecordMerge, Message{Role: RoleUser, Content: []Block{block}})
		return
	}
	a.appendMessage(conv, Message{Role: RoleUser, Content: []Block{block}})
}

// appendMessage appends m to conv and records it as RecordAppend.
func (a *Agent) appendMessage(conv *Conversation, m Message) {
	conv.Messages = append(conv.Messages, m)
	a.record(RecordAppend, m)
}

// record passes a deep copy of m to the Recorder, if there is one.
func (a *Agent) record(kind RecordKind, m Message) {
	if a.Recorder != nil {
		a.Recorder.Record(kind, copyMessage(m))
	}
}

// streamAssistant sends req to the model and returns the assistant message the
// stream built. It returns the first error of the round; see Turn.
func (a *Agent) streamAssistant(ctx context.Context, req Request, emit func(Event)) (Message, error) {
	asm := &assembly{msg: Message{Role: RoleAssistant}}
	streamErr := a.Model.Stream(ctx, req, func(ev Event) {
		// Events are forwarded as they are accepted, before asm.finish runs
		// below: a max_tokens MessageDone with no content blocks therefore
		// reaches emit (and the TUI's cut-off notice) before finish rejects the
		// message with a protocol error.
		if asm.accept(ev) && emit != nil {
			emit(ev)
		}
	})
	if asm.err != nil {
		return Message{}, asm.err
	}
	if streamErr != nil {
		return Message{}, fmt.Errorf("agent: model stream: %w", streamErr)
	}
	if err := asm.finish(); err != nil {
		return Message{}, err
	}
	// The stop reason and the limit sent are carried on the message for the
	// Recorder; see Message.StopReason. They are set here, after finish, so a
	// failed stream returns no message.
	asm.msg.StopReason = asm.stopReason
	asm.msg.MaxTokens = req.MaxTokens
	if asm.usage != nil && emit != nil {
		emit(Event{Type: EventUsage, Usage: asm.usage})
	}
	return asm.msg, nil
}

// invokeTools invokes calls sequentially, in order, and returns one result per
// call. It short-circuits on the first failing result: each remaining call is
// reported as cancelled, with content that says it was not run because an
// earlier call failed and names that call's error kind (shortCircuitResult). A
// call to an unknown tool name, one that is neither in Tools.Describe nor
// accepted by ToolRefuser, is reported as tool_input_invalid and is counted as a
// hallucination, but it is not invoked.
// guard sees the calls in the order they are reached; loopGuard.note says
// which are counted. admit notes the call it is given before it decides, so a
// known call is noted whether it is allowed, guard-rejected or its approval
// fails, and it stays noted when ctx finishes while it is in flight. An
// unknown-tool call is noted, and so is each call after it in the message,
// though those are answered as skipped (shortCircuitResult naming
// tool_input_invalid). When a call returns a failing result, each call after it
// is noted and answered as skipped. Not noted: the calls after a guard-rejected
// call, after a call whose approval failed and after a call that was in flight
// when ctx finished, and a call reached after ctx is done. A call the guard
// holds back and does not let through gets a loop_rejected result and the
// returned error is ErrLoopRejected; if the approval itself fails, the call gets
// a cancelled result and the error wraps what failed. Either way every later
// call is answered as skipped (shortCircuitResult naming loop_rejected or
// cancelled), unless ctx is done by then, when it is reported as cancelled.
//
// Cancellation is respected before each invocation, while an invocation is in
// flight and while a loop approval is asked: the current call and all remaining
// calls are reported as cancelled, with the bare content "cancelled". The
// returned error is the context error or, when an approval was being asked,
// the approval's error wrapped as above. One race is left to the runtime: when
// ctx finishes as a call's result or the approver's answer arrives, select may
// take either. A result taken that way is kept: when it failed, the calls after
// it are answered as skipped and no error is returned, and when it succeeded,
// the calls after it are reported as cancelled. A false answer taken that way
// gives the held call its loop_rejected result, and the calls after it are
// reported as cancelled.
func (a *Agent) invokeTools(ctx context.Context, guard *loopGuard, calls []ToolCall) ([]ResultBlock, bool, error) {
	results := make([]ResultBlock, len(calls))
	hasHallucination := false
	known := a.knownToolNames()

	for i, tc := range calls {
		select {
		case <-ctx.Done():
			results[i] = cancelledResult(tc.ID)
			for j := i + 1; j < len(calls); j++ {
				results[j] = cancelledResult(calls[j].ID)
			}
			return results, hasHallucination, ctx.Err()
		default:
		}

		if !known[tc.Name] && !a.refuses(tc.Name) {
			// Only unknown tool names consume the hallucination retry budget;
			// a known tool with invalid input does not. The spec addresses only
			// hallucinated names, so this is a chosen reading.
			hasHallucination = true
			results[i] = unknownToolResult(tc.ID, tc.Name, a.toolNamesList())
			guard.note(tc)
			for j := i + 1; j < len(calls); j++ {
				guard.note(calls[j])
				results[j] = shortCircuitResult(calls[j].ID, toolErrInputInvalid)
			}
			return results, hasHallucination, nil
		}

		// A known call is put to the loop guard before it runs. A rejection,
		// or an approval that failed, answers this call and every later one of
		// the message and ends the turn.
		allowed, gerr := guard.admit(ctx, a.Tools, tc)
		if gerr != nil || !allowed {
			results[i] = cancelledResult(tc.ID)
			if gerr == nil {
				results[i] = loopRejectedResult(tc.ID)
				gerr = ErrLoopRejected
			}
			// When ctx is done by now, the later calls are answered as the
			// ctx.Done branches answer them: a cancellation, not a skipped call.
			cancelled := ctx.Err() != nil
			for j := i + 1; j < len(calls); j++ {
				if cancelled {
					results[j] = cancelledResult(calls[j].ID)
				} else {
					results[j] = shortCircuitResult(calls[j].ID, results[i].ErrorKind)
				}
			}
			return results, hasHallucination, gerr
		}

		out := make(chan ToolResult, 1)
		go func(call ToolCall) {
			out <- a.Tools.Invoke(ctx, copyToolCall(call))
		}(tc)

		select {
		case <-ctx.Done():
			results[i] = cancelledResult(tc.ID)
			for j := i + 1; j < len(calls); j++ {
				results[j] = cancelledResult(calls[j].ID)
			}
			return results, hasHallucination, ctx.Err()
		case res := <-out:
			results[i] = ResultBlock{
				CallID:    tc.ID,
				Content:   res.Content,
				IsError:   !res.OK,
				ErrorKind: res.ErrorKind,
				Truncated: res.Truncated,
			}
			if !res.OK {
				for j := i + 1; j < len(calls); j++ {
					guard.note(calls[j])
					results[j] = shortCircuitResult(calls[j].ID, res.ErrorKind)
				}
				return results, hasHallucination, nil
			}
		}
	}

	return results, hasHallucination, nil
}

// validateCallIDs returns an error if any tool call has an empty id or if ids
// repeat within the message. Rejecting these cases makes "a result for every
// tool_use id" unambiguous.
func validateCallIDs(calls []ToolCall) error {
	seen := make(map[string]struct{}, len(calls))
	for _, tc := range calls {
		if tc.ID == "" {
			return fmt.Errorf("%w: tool call with empty id", ErrStreamProtocol)
		}
		if _, ok := seen[tc.ID]; ok {
			return fmt.Errorf("%w: duplicate tool call id %q", ErrStreamProtocol, tc.ID)
		}
		seen[tc.ID] = struct{}{}
	}
	return nil
}

// knownToolNames returns the set of tool names the agent considers valid, built
// from Tools.Describe.
func (a *Agent) knownToolNames() map[string]bool {
	specs := a.Tools.Describe()
	names := make(map[string]bool, len(specs))
	for _, s := range specs {
		names[s.Name] = true
	}
	return names
}

// refuses reports whether Tools implements ToolRefuser and accepts name.
func (a *Agent) refuses(name string) bool {
	r, ok := a.Tools.(ToolRefuser)
	return ok && r.Refuses(name)
}

// toolNamesList returns the sorted list of tool names from Tools.Describe.
func (a *Agent) toolNamesList() []string {
	specs := a.Tools.Describe()
	names := make([]string, len(specs))
	for i, s := range specs {
		names[i] = s.Name
	}
	return names
}

// cancelledResult returns a result block for a call that did not run.
func cancelledResult(callID string) ResultBlock {
	return ResultBlock{
		CallID:    callID,
		Content:   CancelledContent,
		IsError:   true,
		ErrorKind: toolErrCancelled,
	}
}

// cutOffResults returns one error result per call, each with the fixed
// reply_cut_off content, in call order.
func cutOffResults(calls []ToolCall) []ResultBlock {
	results := make([]ResultBlock, len(calls))
	for i, tc := range calls {
		results[i] = ResultBlock{
			CallID:    tc.ID,
			Content:   cutOffResultContent,
			IsError:   true,
			ErrorKind: toolErrReplyCutOff,
		}
	}
	return results
}

// shortCircuitResult returns the result block given to a call that was not run
// because an earlier call in the same message failed with failedKind. It is a
// cancelled error whose content says so and names that kind, whatever the kind
// is, so the model is not told that a call it made was itself denied, or
// failed, when it was only skipped. The spec requires a result for every skipped
// call (plan §3); the wording is a chosen one. An empty failedKind is named
// "unspecified".
func shortCircuitResult(callID string, failedKind string) ResultBlock {
	if failedKind == "" {
		failedKind = "unspecified"
	}
	return ResultBlock{
		CallID:    callID,
		Content:   fmt.Sprintf(NotRunPrefix+NotRunEarlierFailedReason+" (%s)", failedKind),
		IsError:   true,
		ErrorKind: toolErrCancelled,
	}
}

// unknownToolResult returns the result block for a call to a tool name that is
// not in the registry. The content lists the real tool names so the model can
// self-correct.
func unknownToolResult(callID, name string, available []string) ResultBlock {
	content := fmt.Sprintf(UnknownToolPrefix+"%q; available tools are: %s", name, joinToolNames(available))
	return ResultBlock{
		CallID:    callID,
		Content:   content,
		IsError:   true,
		ErrorKind: toolErrInputInvalid,
	}
}

// joinToolNames formats a list of tool names the same way the M1 registry does.
func joinToolNames(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// toolCalls returns the tool calls of an assistant message, in block order.
func toolCalls(m Message) []ToolCall {
	var calls []ToolCall
	for _, b := range m.Content {
		if b.Kind == BlockToolCall && b.ToolCall != nil {
			calls = append(calls, *b.ToolCall)
		}
	}
	return calls
}

// resultMessage returns the user message that carries results, one block each.
func resultMessage(results []ResultBlock) Message {
	m := Message{Role: RoleUser, Content: make([]Block, len(results))}
	for i := range results {
		m.Content[i] = Block{Kind: BlockToolResult, Result: &results[i]}
	}
	return m
}

// assembly accumulates the events of one model stream into an assistant message.
type assembly struct {
	// msg is the assistant message built so far.
	msg Message
	// open is the thinking block still waiting for its EventThinkingDone, or nil.
	open *Thinking
	// done is true once EventMessageDone has been accepted.
	done bool
	// usage holds the Usage payload from EventMessageDone, if any.
	usage *Usage
	// stopReason is the StopReason of the accepted EventMessageDone.
	stopReason string
	// err is the first error of the stream. Once set, accept ignores every event.
	err error
}

// fail records err as the stream's error and reports the event as not accepted.
// The caller has already checked that err is the first.
func (s *assembly) fail(err error) bool {
	s.err = err
	return false
}

// accept takes one event and reports whether it was accepted, that is whether the
// caller should forward it. An event that violates the protocol sets s.err and is
// not accepted; so is every event once s.err is set, and every event once
// EventMessageDone has been accepted, an EventError included. An EventError that
// arrives before EventMessageDone and is the first error is accepted and sets
// s.err.
func (s *assembly) accept(ev Event) bool {
	if s.err != nil {
		return false
	}
	if s.done {
		return s.fail(fmt.Errorf("%w: event received after MessageDone", ErrStreamProtocol))
	}

	switch ev.Type {
	case EventTextDelta:
		if s.open != nil {
			return s.fail(fmt.Errorf("%w: text delta while thinking block is open", ErrStreamProtocol))
		}
		if n := len(s.msg.Content); n > 0 && s.msg.Content[n-1].Kind == BlockText {
			s.msg.Content[n-1].Text += ev.Text
		} else {
			s.msg.Content = append(s.msg.Content, Block{Kind: BlockText, Text: ev.Text})
		}

	case EventThinkingDelta:
		if s.open == nil {
			s.open = &Thinking{}
			s.msg.Content = append(s.msg.Content, Block{Kind: BlockThinking, Thinking: s.open})
		}
		s.open.Text += ev.Text

	case EventThinkingDone:
		if ev.Thinking == nil {
			return s.fail(fmt.Errorf("%w: EventThinkingDone with nil Thinking", ErrStreamProtocol))
		}
		if s.open == nil {
			s.open = &Thinking{}
			s.msg.Content = append(s.msg.Content, Block{Kind: BlockThinking, Thinking: s.open})
		}
		// The Done event's payload replaces everything the deltas built, so Text,
		// Signature, Redacted and Data all come from it.
		*s.open = *ev.Thinking
		// Mark the block so M4 compaction drops it instead of summarising it.
		s.open.DropOnSummary = true
		s.open = nil

	case EventToolCallEnd:
		if s.open != nil {
			return s.fail(fmt.Errorf("%w: tool call end while thinking block is open", ErrStreamProtocol))
		}
		if ev.ToolCall == nil {
			return s.fail(fmt.Errorf("%w: EventToolCallEnd with nil ToolCall", ErrStreamProtocol))
		}
		tc := copyToolCall(*ev.ToolCall)
		s.msg.Content = append(s.msg.Content, Block{Kind: BlockToolCall, ToolCall: &tc})

	case EventToolCallStart, EventToolCallDelta:
		// Not accumulated: the complete call arrives with EventToolCallEnd. The
		// event is only forwarded.

	case EventMessageDone:
		if s.open != nil {
			return s.fail(fmt.Errorf("%w: thinking block not closed at MessageDone", ErrStreamProtocol))
		}
		s.done = true
		s.stopReason = ev.StopReason
		if ev.Usage != nil {
			u := *ev.Usage
			s.usage = &u
		}

	case EventUsage:
		// Usage events are emitted after MessageDone, not inside the stream.
		// If one arrives here it is ignored; the adapter receives it from
		// streamAssistant after the stream finishes.

	case EventNudge:
		// Turn emits this itself at the end of a turn (nudgeIfDue); a model stream
		// never carries it, so it adds nothing to the message.

	case EventError:
		if ev.Err != nil {
			s.err = fmt.Errorf("agent: model stream: %w", ev.Err)
		} else {
			s.err = ErrStreamFailed
		}
	}
	return true
}

// finish checks a stream that ended without an error: it must have delivered
// EventMessageDone and at least one block.
func (s *assembly) finish() error {
	if !s.done {
		return fmt.Errorf("%w: no MessageDone event received", ErrStreamProtocol)
	}
	if len(s.msg.Content) == 0 {
		return fmt.Errorf("%w: assistant message has no content blocks", ErrStreamProtocol)
	}
	return nil
}

// cloneRaw returns a copy of in. A nil input stays nil; an empty one stays empty.
func cloneRaw(in json.RawMessage) json.RawMessage {
	return json.RawMessage(bytes.Clone(in))
}

// copyToolCall returns a copy of tc that shares no memory with it.
func copyToolCall(tc ToolCall) ToolCall {
	tc.Input = cloneRaw(tc.Input)
	return tc
}

// copyBlock returns a copy of b that shares no memory with it.
func copyBlock(b Block) Block {
	if b.Thinking != nil {
		t := *b.Thinking
		b.Thinking = &t
	}
	if b.ToolCall != nil {
		tc := copyToolCall(*b.ToolCall)
		b.ToolCall = &tc
	}
	if b.Result != nil {
		r := *b.Result
		b.Result = &r
	}
	return b
}

// copyMessage returns a copy of m that shares no memory with it.
func copyMessage(m Message) Message {
	if m.Content != nil {
		content := make([]Block, len(m.Content))
		for i, b := range m.Content {
			content[i] = copyBlock(b)
		}
		m.Content = content
	}
	return m
}

// copyMessages returns a copy of msgs that shares no memory with it. A nil slice
// stays nil.
func copyMessages(msgs []Message) []Message {
	if msgs == nil {
		return nil
	}
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		out[i] = copyMessage(m)
	}
	return out
}
