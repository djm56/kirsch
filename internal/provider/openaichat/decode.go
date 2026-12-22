package openaichat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/djm56/kirsch/internal/provider"
)

// StreamError is an error object received inside the stream.
type StreamError struct {
	// Type is the type field of the error object, or "error" when it has none.
	Type string
	// Message is the server-supplied message, clipped to 512 bytes. For an error
	// field that is not a usable object or string it is the fixed text
	// "malformed error event".
	Message string

	// rawType and rawMessage hold the server's text before clipping, bounded by
	// the SSE event size (maxEventBytes). They are unexported so only this
	// package reads them: the client checks them for its key before it clips, so
	// a key hidden behind padding past the clip cannot leave a prefix in the
	// displayed text. Empty for the fixed "malformed error event".
	rawType    string
	rawMessage string
}

// Error returns "provider stream error: <Type>: <Message>".
func (e *StreamError) Error() string {
	return fmt.Sprintf("provider stream error: %s: %s", e.Type, e.Message)
}

const (
	// openTag and closeTag delimit reasoning that a model writes into its text.
	// They match exactly: case-sensitive, no attributes, no inner spaces.
	openTag  = "<think>"
	closeTag = "</think>"

	// maxLineBytes is the longest single SSE line the scanner accepts.
	maxLineBytes = 8 << 20

	// maxToolIndex is the highest tool call index accepted.
	maxToolIndex = 1023
)

// maxEventBytes caps the pending (not yet dispatched) SSE event.
var maxEventBytes = 16 << 20

// maxRetainedBytes caps all content the decoder retains over one stream:
// thinking text, tool call ids, names and arguments, and the lead buffer.
var maxRetainedBytes = 64 << 20

// maxLeadWhitespace caps the leading whitespace held while waiting to see
// whether the content opens with <think>. Past it the whitespace is released as
// text, which bounds both the hold and the rescanning of it.
const maxLeadWhitespace = 256

// clip returns s if len(s) <= n, otherwise backs up to preserve UTF-8 validity
// and returns s[:k] + "…" where k <= n.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	k := n
	for k > 0 && !utf8.RuneStart(s[k]) {
		k--
	}
	return s[:k] + "…"
}

// wireChunk is one decoded chat.completion.chunk object. Fields the decoder
// does not use (id, model, cost, opencode, ...) are ignored.
type wireChunk struct {
	Choices []wireChoice    `json:"choices"`
	Usage   *wireUsage      `json:"usage"`
	Error   json.RawMessage `json:"error"`
}

// wireChoice is one entry of choices. Only choices[0] is read.
type wireChoice struct {
	Delta        *wireDelta `json:"delta"`
	FinishReason *string    `json:"finish_reason"`
}

// wireDelta is the delta of a choice.
type wireDelta struct {
	Content          string `json:"content"`
	ReasoningContent string `json:"reasoning_content"`
	// Reasoning is the field vLLM documents for reasoning text. No recording in
	// testdata shows it; it is read from that documentation alone.
	Reasoning string         `json:"reasoning"`
	ToolCalls []wireToolCall `json:"tool_calls"`
}

// wireToolCall is one tool call fragment. A nil Index means the server sent none.
type wireToolCall struct {
	Index    *int          `json:"index"`
	ID       string        `json:"id"`
	Function *wireFunction `json:"function"`
}

// wireFunction is the function part of a tool call fragment.
type wireFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// wireUsage is token usage; a nil field means the chunk did not carry it.
type wireUsage struct {
	PromptTokens        *int64 `json:"prompt_tokens"`
	CompletionTokens    *int64 `json:"completion_tokens"`
	PromptTokensDetails *struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

// toolState is one tool call being accumulated, keyed by its wire index.
type toolState struct {
	index   int
	id      string
	name    string
	args    strings.Builder
	started bool // ToolCallStart has been emitted
}

// decoder holds the state of one stream decode.
type decoder struct {
	ctx     context.Context
	onEvent func(provider.StreamEvent)

	// Reasoning written into the text. leading is true until the start of the
	// content is settled (see settleLead); lead holds only leading whitespace and
	// a possible start of <think>. inTag is true inside a <think> block, and held
	// is the tail of the content that might be the start of </think>.
	leading bool
	lead    strings.Builder
	inTag   bool
	held    string

	// think accumulates the current thinking block; thinkOpen is true once a
	// ThinkingDelta has been emitted for it and ThinkingDone is still owed.
	think     strings.Builder
	thinkOpen bool

	tools []*toolState // in order of first appearance
	byIdx map[int]*toolState

	finished     bool   // a finish_reason arrived
	finishReason string // its raw value

	// Last usage figures seen. cached is part of prompt (see messageDone).
	prompt, completion, cached int64

	retained int // content bytes retained, checked against maxRetainedBytes
}

// Decode reads a Chat Completions SSE stream from r and reports it through
// onEvent.
//
// Contract:
//   - Events arrive in stream order.
//   - MessageDone is the last event on success and always carries a non-nil Usage.
//     It is emitted at "data: [DONE]", or at a clean EOF after a finish_reason,
//     not at the finish_reason chunk: usage often arrives in a chunk after it.
//   - Every non-cancellation failure emits exactly one EventError carrying the
//     returned error; nothing follows it.
//   - Cancellation returns ctx.Err() with no event.
//   - Decode cannot interrupt a blocked Read, so the caller closes the body on
//     cancellation.
//   - Only choices[0] is read. A chunk with an empty choices list is ignored,
//     apart from its usage. After a finish_reason, only usage is read.
//
// Text: delta.content is a TextDelta. Reasoning: delta.reasoning_content (or
// delta.reasoning, vLLM's documented field; reasoning_content wins when a delta
// carries both), and the content of a <think>...</think> block written into
// delta.content, are ThinkingDeltas. ThinkingDone, carrying the whole text and
// no Signature or Data, is emitted when the thinking ends: at the first text,
// tool call, finish_reason or end of stream that follows it. The tag text is
// never emitted.
//
// A think tag is recognised only at the start of the content: a <think> after
// optional whitespace opens a block, closed by </think>. Any other <think> or
// </think>, including a </think> with no opening tag, is plain text. Content is
// held back only while it could still turn out to be the start of <think> split
// across chunks (leading whitespace plus at most len("<think>") bytes), and is
// released the moment it cannot; see settleLead.
//
// Tool calls: fragments accumulate per index. ToolCallStart (ID and Name) is
// emitted when both are known, which is normally the first fragment, followed by
// a ToolCallDelta (Text is the argument fragment) for each non-empty argument
// fragment, as the anthropic adapter does. The arguments are parsed only at
// finish_reason, or at the end of the stream when none came: the call then
// closes with a ToolCallEnd whose Input is a valid JSON object, "{}" if there
// were no arguments. Arguments that are not a JSON object fail the stream,
// except at a finish_reason that maps to StopMaxTokens: a call cut off by the
// output limit is closed with Input "{}" and the stream finishes normally, as in
// the anthropic adapter (the agent never runs the calls of a StopMaxTokens
// message). A call that never had an id or a name, and an index outside
// [0, 1023], fail the stream whatever the finish_reason.
//
// Usage: the last non-null usage object seen. InputTokens is prompt_tokens less
// prompt_tokens_details.cached_tokens, as in the anthropic adapter, where
// input_tokens excludes the cache read; CacheReadTokens is cached_tokens.
//
// A stream that ends with no finish_reason and no [DONE] closes any open
// thinking and tool calls, then fails with "stream ended early".
func Decode(ctx context.Context, r io.Reader, onEvent func(provider.StreamEvent)) error {
	d := &decoder{ctx: ctx, onEvent: onEvent, leading: true, byIdx: make(map[int]*toolState)}
	if err := d.run(r); err != nil {
		return d.fail(err)
	}
	return nil
}

// fail is the only place an EventError is emitted. A cancelled context wins
// over any error: it returns ctx.Err() and emits nothing.
func (d *decoder) fail(err error) error {
	if cerr := d.ctx.Err(); cerr != nil {
		return cerr
	}
	d.onEvent(provider.StreamEvent{Type: provider.EventError, Err: err})
	return err
}

// run reads SSE lines from r and dispatches each complete event. It returns nil
// only after MessageDone; any other return is a failure for fail to report.
func (d *decoder) run(r io.Reader) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), maxLineBytes)
	var buf strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if buf.Len() == 0 {
				continue
			}
			stopped, err := d.processEvent(buf.String())
			if err != nil {
				return err
			}
			if stopped {
				return nil
			}
			buf.Reset()
			continue
		}
		// Comments (":"), event:, id:, retry: and unknown fields are ignored.
		if rest, ok := strings.CutPrefix(line, "data:"); ok {
			if err := appendData(&buf, rest); err != nil {
				return err
			}
		}
	}
	if err := d.ctx.Err(); err != nil {
		return err
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("provider stream read: %w", err)
	}
	// An event with no blank line after it, such as a final "data: [DONE]".
	if buf.Len() > 0 {
		if stopped, err := d.processEvent(buf.String()); err != nil || stopped {
			return err
		}
	}
	return d.endOfStream()
}

// appendData adds one data line to the pending event, stripping one leading
// space and joining lines with "\n". It fails once the event exceeds
// maxEventBytes, so a stream without blank lines cannot grow it unbounded.
func appendData(buf *strings.Builder, data string) error {
	data = strings.TrimPrefix(data, " ")
	if buf.Len() > 0 {
		buf.WriteByte('\n')
	}
	buf.WriteString(data)
	if buf.Len() > maxEventBytes {
		return fmt.Errorf("sse event exceeds %d bytes", maxEventBytes)
	}
	return nil
}

// endOfStream handles EOF with no [DONE]. After a finish_reason it is a clean
// end. Without one the stream was cut off: the open thinking and tool calls are
// closed first, so what arrived is not lost, and then the stream fails.
func (d *decoder) endOfStream() error {
	if !d.finished {
		if err := d.closeMessage(); err != nil {
			return err
		}
		return errors.New("stream ended early")
	}
	d.messageDone()
	return nil
}

// processEvent decodes and dispatches one event, then checks for cancellation.
// It reports whether the event was [DONE], which succeeds even when the
// callback cancelled while receiving MessageDone.
func (d *decoder) processEvent(data string) (bool, error) {
	if err := d.ctx.Err(); err != nil {
		return false, err
	}
	if strings.TrimSpace(data) == "[DONE]" {
		// [DONE] with no finish_reason: close the message as StopOther.
		if !d.finished {
			if err := d.closeMessage(); err != nil {
				return false, err
			}
		}
		d.messageDone()
		return true, nil
	}
	var wc wireChunk
	if err := json.Unmarshal([]byte(data), &wc); err != nil {
		return false, fmt.Errorf("invalid sse data: %w", err)
	}
	if err := d.dispatch(&wc); err != nil {
		return false, err
	}
	return false, d.ctx.Err()
}

// dispatch applies one chunk: an error object fails the stream, usage is
// recorded, and choices[0] is applied.
func (d *decoder) dispatch(wc *wireChunk) error {
	if len(wc.Error) > 0 && string(wc.Error) != "null" {
		return streamError(wc.Error)
	}
	d.overlayUsage(wc.Usage)
	if len(wc.Choices) == 0 || d.finished {
		return nil
	}
	c := wc.Choices[0]
	if c.Delta != nil {
		if err := d.applyDelta(c.Delta); err != nil {
			return err
		}
	}
	if c.FinishReason != nil && *c.FinishReason != "" {
		d.finishReason = *c.FinishReason
		d.finished = true
		return d.closeMessage()
	}
	return nil
}

// applyDelta handles the reasoning, content and tool call parts of a delta, in
// that order.
func (d *decoder) applyDelta(dl *wireDelta) error {
	// reasoning_content wins when both are present, so the text is not doubled.
	reasoning := dl.ReasoningContent
	if reasoning == "" {
		reasoning = dl.Reasoning
	}
	if reasoning != "" {
		// The server separates reasoning itself, so the lead needs no watching.
		if d.leading {
			if err := d.releaseLead(); err != nil {
				return err
			}
		}
		if err := d.thinking(reasoning); err != nil {
			return err
		}
	}
	if err := d.content(dl.Content); err != nil {
		return err
	}
	for i := range dl.ToolCalls {
		if err := d.toolFragment(&dl.ToolCalls[i]); err != nil {
			return err
		}
	}
	return nil
}

// retain charges n bytes against the stream cap.
func (d *decoder) retain(n int) error {
	d.retained += n
	if d.retained > maxRetainedBytes {
		return fmt.Errorf("stream exceeds %d retained bytes", maxRetainedBytes)
	}
	return nil
}

// emit delivers one event unless the context is cancelled, in which case it
// returns ctx.Err() and delivers nothing.
func (d *decoder) emit(ev provider.StreamEvent) error {
	if err := d.ctx.Err(); err != nil {
		return err
	}
	d.onEvent(ev)
	return nil
}

// content routes a piece of delta.content: into the lead buffer while the start
// of the message is unsettled, into the think block while one is open, and
// otherwise out as text.
func (d *decoder) content(s string) error {
	switch {
	case s == "":
		return nil
	case d.leading:
		if err := d.retain(len(s)); err != nil {
			return err
		}
		d.lead.WriteString(s)
		return d.settleLead()
	case d.inTag:
		return d.tagContent(s)
	}
	return d.text(s)
}

// settleLead decides what the start of the content is. A tag is recognised only
// here, so text that merely mentions a tag later in a message stays text.
//
//   - After optional leading whitespace the content starts with "<think>": a
//     think block opens, and the tag and the whitespace before it are dropped.
//   - The content is only whitespace, or whitespace and a proper prefix of
//     "<think>" (the tag may be split across chunks): it is held, which is at
//     most maxLeadWhitespace plus len("<think>")-1 bytes.
//   - Anything else cannot become the tag: it is released as text at once. This
//     includes a "</think>" with no opening tag, and more than maxLeadWhitespace
//     bytes of leading whitespace.
//
// Each call rescans the whole held buffer, which the cap above bounds to a small
// constant. Every held chunk adds at least one byte, so at most that many chunks
// are ever rescanned, and the work is linear over the stream.
func (d *decoder) settleLead() error {
	buf := d.lead.String()
	trimmed := strings.TrimLeft(buf, " \t\r\n")
	if len(buf)-len(trimmed) > maxLeadWhitespace {
		return d.releaseLead()
	}
	if rest, ok := strings.CutPrefix(trimmed, openTag); ok {
		d.leading, d.inTag = false, true
		d.lead.Reset()
		return d.tagContent(rest)
	}
	if trimmed == "" || strings.HasPrefix(openTag, trimmed) {
		return nil
	}
	return d.releaseLead()
}

// releaseLead ends the lead phase and emits whatever was held as text. It runs
// when the held content cannot become <think>, and when something other than
// content (reasoning, a tool call, the end of the message) arrives first.
func (d *decoder) releaseLead() error {
	d.leading = false
	buf := d.lead.String()
	d.lead.Reset()
	return d.text(buf)
}

// tagContent handles content inside a <think> block. It looks for </think> in
// the held tail plus s, emits the thinking before it, and holds back the longest
// tail of the rest that could still become </think>, so a tag split across
// chunks is found and its text is never emitted.
func (d *decoder) tagContent(s string) error {
	buf := d.held + s
	d.held = ""
	if i := strings.Index(buf, closeTag); i >= 0 {
		d.inTag = false
		if err := d.thinking(buf[:i]); err != nil {
			return err
		}
		if err := d.endThinking(); err != nil {
			return err
		}
		return d.text(buf[i+len(closeTag):])
	}
	k := partialSuffix(buf, closeTag)
	d.held = buf[len(buf)-k:]
	return d.thinking(buf[:len(buf)-k])
}

// partialSuffix returns the length of the longest proper prefix of tag that s
// ends with. The tags are ASCII, so the cut is always on a rune boundary.
func partialSuffix(s, tag string) int {
	n := len(tag) - 1
	if len(s) < n {
		n = len(s)
	}
	for ; n > 0; n-- {
		if strings.HasSuffix(s, tag[:n]) {
			return n
		}
	}
	return 0
}

// text emits non-empty text, ending any open thinking first. Text is streamed,
// not retained.
func (d *decoder) text(s string) error {
	if s == "" {
		return nil
	}
	if err := d.endThinking(); err != nil {
		return err
	}
	return d.emit(provider.StreamEvent{Type: provider.EventTextDelta, Text: s})
}

// thinking retains non-empty thinking text and emits it as a ThinkingDelta.
func (d *decoder) thinking(s string) error {
	if s == "" {
		return nil
	}
	if err := d.retain(len(s)); err != nil {
		return err
	}
	d.think.WriteString(s)
	d.thinkOpen = true
	return d.emit(provider.StreamEvent{Type: provider.EventThinkingDelta, Text: s})
}

// endThinking emits ThinkingDone for the open thinking block, if there is one.
// The block carries the text only: no Signature, no Data. Chat Completions has
// no continuation token, and reasoning is never echoed back (O33).
func (d *decoder) endThinking() error {
	if !d.thinkOpen {
		return nil
	}
	th := &provider.Thinking{Text: d.think.String()}
	d.think.Reset()
	d.thinkOpen = false
	return d.emit(provider.StreamEvent{Type: provider.EventThinkingDone, Thinking: th})
}

// endContent closes everything that precedes a tool call or the end of the
// message: it releases the lead, flushes an unterminated think block's held
// tail as thinking, and ends the thinking.
func (d *decoder) endContent() error {
	if d.leading {
		if err := d.releaseLead(); err != nil {
			return err
		}
	}
	if d.inTag {
		held := d.held
		d.held, d.inTag = "", false
		if err := d.thinking(held); err != nil {
			return err
		}
	}
	return d.endThinking()
}

// toolFragment applies one tool call fragment. The call is keyed by index. A
// fragment with no index goes to a new call when it carries an id, otherwise to
// the latest call. ToolCallStart is emitted once both id and name are known.
func (d *decoder) toolFragment(tc *wireToolCall) error {
	if err := d.endContent(); err != nil {
		return err
	}
	var idx int
	switch {
	case tc.Index != nil:
		idx = *tc.Index
		if idx < 0 || idx > maxToolIndex {
			return fmt.Errorf("tool call index %d out of range", idx)
		}
	case tc.ID != "" || len(d.tools) == 0:
		idx = len(d.tools)
	default:
		idx = d.tools[len(d.tools)-1].index
	}
	ts := d.byIdx[idx]
	if ts == nil {
		ts = &toolState{index: idx}
		d.byIdx[idx] = ts
		d.tools = append(d.tools, ts)
	}
	if tc.ID != "" && ts.id == "" {
		if err := d.retain(len(tc.ID)); err != nil {
			return err
		}
		ts.id = tc.ID
	}
	var args string
	if f := tc.Function; f != nil {
		if f.Name != "" && ts.name == "" {
			if err := d.retain(len(f.Name)); err != nil {
				return err
			}
			ts.name = f.Name
		}
		args = f.Arguments
	}
	if err := d.retain(len(args)); err != nil {
		return err
	}
	ts.args.WriteString(args)
	if !ts.started {
		if ts.id == "" || ts.name == "" {
			// The rest of the call may still come; closeTools judges it.
			return nil
		}
		ts.started = true
		if err := d.emit(provider.StreamEvent{
			Type:     provider.EventToolCallStart,
			ToolCall: &provider.ToolCall{ID: ts.id, Name: ts.name},
		}); err != nil {
			return err
		}
		// Arguments that arrived before the id or name are delivered now.
		args = ts.args.String()
	}
	if args == "" {
		return nil
	}
	return d.emit(provider.StreamEvent{Type: provider.EventToolCallDelta, Text: args})
}

// closeMessage ends the message's content: it closes the thinking, then closes
// every tool call. It runs at finish_reason, at [DONE] and at EOF, never earlier,
// so tool arguments are parsed only once they are complete.
func (d *decoder) closeMessage() error {
	if err := d.endContent(); err != nil {
		return err
	}
	tools := d.tools
	d.tools, d.byIdx = nil, make(map[int]*toolState)
	for _, ts := range tools {
		if err := d.closeTool(ts); err != nil {
			return err
		}
	}
	return nil
}

// closeTool parses one call's accumulated arguments and emits ToolCallEnd. Empty
// arguments become "{}". Arguments must be a valid JSON object; anything else
// fails the stream, so a half call is never delivered. The one exception is a
// message that finished at the output limit (finish_reason mapping to
// StopMaxTokens): its calls were cut off, so bad arguments close the call with
// "{}" and the stream goes on. The agent never runs the calls of such a message.
// A call that never got an id or a name fails the stream in every case: it
// cannot be run, and its result could not be correlated.
func (d *decoder) closeTool(ts *toolState) error {
	if !ts.started {
		var missing string
		switch {
		case ts.id == "" && ts.name == "":
			missing = "id or name"
		case ts.id == "":
			missing = "id"
		default:
			missing = "name"
		}
		return fmt.Errorf("tool call at index %d has no %s", ts.index, missing)
	}
	args := strings.TrimSpace(ts.args.String())
	if args == "" {
		args = "{}"
	}
	cut := mapStopReason(d.finishReason) == provider.StopMaxTokens
	switch {
	case !json.Valid([]byte(args)):
		if !cut {
			return fmt.Errorf("tool call %q arguments are not valid JSON", clip(ts.id, 64))
		}
		args = "{}"
	case args[0] != '{':
		if !cut {
			return fmt.Errorf("tool call %q arguments are not a JSON object", clip(ts.id, 64))
		}
		args = "{}"
	}
	return d.emit(provider.StreamEvent{
		Type:     provider.EventToolCallEnd,
		ToolCall: &provider.ToolCall{ID: ts.id, Name: ts.name, Input: json.RawMessage(args)},
	})
}

// overlayUsage records the usage fields wu carries. Fields it omits keep their
// last value, so the last non-null usage wins field by field.
func (d *decoder) overlayUsage(wu *wireUsage) {
	if wu == nil {
		return
	}
	if wu.PromptTokens != nil {
		d.prompt = *wu.PromptTokens
	}
	if wu.CompletionTokens != nil {
		d.completion = *wu.CompletionTokens
	}
	if wu.PromptTokensDetails != nil && wu.PromptTokensDetails.CachedTokens != nil {
		d.cached = *wu.PromptTokensDetails.CachedTokens
	}
}

// messageDone emits MessageDone with a non-nil Usage. It bypasses the
// cancellation check: once the terminal event is dispatched the stream has
// succeeded, even if the callback cancels while receiving it.
//
// In Chat Completions prompt_tokens includes the cached tokens. The neutral
// InputTokens, as the anthropic adapter fills it, excludes them (input_tokens
// there is the uncached part), so InputTokens = prompt_tokens - cached_tokens,
// never below zero, and CacheReadTokens = cached_tokens. Chat Completions has no
// cache-write figure, so CacheWriteTokens stays 0.
func (d *decoder) messageDone() {
	input := d.prompt - d.cached
	if input < 0 {
		input = 0
	}
	d.onEvent(provider.StreamEvent{
		Type: provider.EventMessageDone,
		Usage: &provider.Usage{
			InputTokens:     clamp32(input),
			OutputTokens:    clamp32(d.completion),
			CacheReadTokens: clamp32(d.cached),
		},
		StopReason: mapStopReason(d.finishReason),
	})
}

// streamError converts the error field of a chunk to a *StreamError. It accepts
// an object with type and message, or a bare string; anything else, and an object
// with neither field, becomes "malformed error event".
func streamError(raw json.RawMessage) error {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return &StreamError{Type: "error", Message: clip(s, 512), rawMessage: s}
	}
	var obj struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &obj) != nil || (obj.Type == "" && obj.Message == "") {
		return &StreamError{Type: "error", Message: "malformed error event"}
	}
	if obj.Type == "" {
		obj.Type = "error"
	}
	return &StreamError{Type: clip(obj.Type, 512), Message: clip(obj.Message, 512), rawType: obj.Type, rawMessage: obj.Message}
}

// clamp32 converts a wire count to int, limiting it to [0, MaxInt32].
func clamp32(v int64) int {
	if v < 0 {
		return 0
	}
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int(v)
}

// mapStopReason maps a wire finish_reason to the neutral type; unknown values,
// and the empty value of a stream that sent none, become StopOther.
func mapStopReason(reason string) provider.StopReason {
	switch reason {
	case "stop":
		return provider.StopEndTurn
	case "tool_calls":
		return provider.StopToolUse
	case "length":
		return provider.StopMaxTokens
	}
	return provider.StopOther
}
