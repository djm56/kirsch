package openaichat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/djm56/kirsch/internal/provider"
)

// textJoiner separates several text blocks that are sent as one string: system
// blocks, the text blocks of one user message, and the text blocks of one
// assistant message. Plain strings are used, not content parts, because every
// server the adapter targets accepts a string and some chat templates reject
// the parts form.
const textJoiner = "\n\n"

// errorPrefix is put in front of the content of a tool result with IsError set.
// Chat Completions has no error flag on a tool message, so the model is told in
// the text itself.
const errorPrefix = "Error: "

// reqBody is the Chat Completions request body.
type reqBody struct {
	Model    string       `json:"model"`
	Messages []reqMessage `json:"messages"`
	Tools    []reqTool    `json:"tools,omitempty"`
	// MaxTokens is the classic field name for the output limit. It is used
	// unless the compat flag max_tokens_field selects max_completion_tokens, in
	// which case MaxCompletionTokens carries the limit instead. Never both.
	MaxTokens int `json:"max_tokens,omitempty"`
	// MaxCompletionTokens is the newer field name some servers want instead of
	// max_tokens (compat max_tokens_field = "max_completion_tokens").
	MaxCompletionTokens int `json:"max_completion_tokens,omitempty"`
	// ParallelToolCalls is a pointer so that false is written and nil is not:
	// omitempty would drop a plain false. Set to false only by the compat flag
	// no_parallel_tools, and only when the request has tools.
	ParallelToolCalls *bool            `json:"parallel_tool_calls,omitempty"`
	Stream            bool             `json:"stream"`
	StreamOptions     reqStreamOptions `json:"stream_options"`
}

// reqStreamOptions asks for usage in a final chunk, which Decode reads.
type reqStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// reqMessage is one entry of messages. Content is always written, as a string
// (possibly empty), because some chat templates fail on a missing or null one.
type reqMessage struct {
	Role       string        `json:"role"`
	Content    string        `json:"content"`
	ToolCalls  []reqToolCall `json:"tool_calls,omitempty"`
	ToolCallID string        `json:"tool_call_id,omitempty"`
}

// reqToolCall is a tool call in an assistant message.
type reqToolCall struct {
	ID       string      `json:"id"`
	Type     string      `json:"type"`
	Function reqFunction `json:"function"`
}

// reqFunction is the function of a tool call. Arguments is a JSON document
// carried as a string, as the wire format wants.
type reqFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// reqTool is one entry of tools.
type reqTool struct {
	Type     string     `json:"type"`
	Function reqToolDef `json:"function"`
}

// reqToolDef is the function definition of a tool.
type reqToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
	// Strict is written as true only by the compat flag strict_tools, and is
	// omitted otherwise. WARNING: on a server that applies OpenAI's strict
	// rules, every property must be listed in "required", and Kirsch's built-in
	// tools (for example read_file) have optional properties, so such a server
	// may refuse requests that carry tools. Kirsch sends the schemas unchanged.
	Strict bool `json:"strict,omitempty"`
}

// EncodeRequest renders req as a streaming Chat Completions request body. It
// validates the request first and encodes nothing when it is refused.
//
// The body always has model, messages, stream:true and
// stream_options:{"include_usage":true} (Decode reads usage from the final
// chunk). tools is written only when req.Tools is not empty, and the output
// limit only when req.MaxTokens is greater than 0.
//
// Compat flags (req.Compat; the zero value changes nothing, so a model with no
// catalog entry gets the body described above):
//   - NoParallelTools: writes "parallel_tool_calls": false. Only when there are
//     tools.
//   - StrictTools: writes "strict": true inside the function object of each
//     tool. Only when there are tools. WARNING: on a server that applies
//     OpenAI's strict rules, every property must be listed in "required", and
//     Kirsch's built-in tools (for example read_file) have optional properties,
//     so the flag can make such a server refuse requests that carry tools.
//     Kirsch sends the schemas unchanged. The flag is for servers that accept
//     "strict" without that rule; how LM Studio, Ollama and OpenCode Go treat
//     it is not recorded.
//   - MaxTokensField: "max_completion_tokens" writes the limit under that name
//     instead of max_tokens, never both. "" and "max_tokens" both mean
//     max_tokens. The field is still written only when MaxTokens is greater
//     than 0.
//   - BetweenTools is read by the anthropic-messages encoder only.
//
// Message mapping:
//   - System: the non-empty SystemBlock texts are joined with a blank line into
//     ONE leading {"role":"system"} message, because some chat templates take
//     only one system message, or only the first. Cache has no equivalent in
//     Chat Completions and is ignored. With no non-empty block no system
//     message is written.
//   - User: the text blocks of a message are joined with a blank line into one
//     {"role":"user"} message. Each tool result becomes its own
//     {"role":"tool","tool_call_id":CallID} message. Order is kept: text before
//     a result is flushed as a user message first, text after one follows it.
//     A result with IsError set has "Error: " put in front of its content, since
//     the wire has no error flag.
//   - Assistant: text blocks are joined with a blank line into content, and tool
//     call blocks become tool_calls (Input as a JSON string), whatever their
//     position among the text. A message with calls and no text has content "".
//     Thinking blocks are dropped whole, never sent (O33): Text, Signature and
//     Data alike. An assistant message left with nothing else is omitted; this
//     can leave two messages of the same role next to each other, and they are
//     not merged, as withoutThinking (internal/app/provider_model.go) does.
//
// Req.Thinking is not sent: no field is honoured by every server the adapter
// targets, and none is invented.
//
// Refusals (each returns an error prefixed "EncodeRequest:"):
//   - model is empty
//   - there are no messages, or none is left once thinking-only assistant
//     messages are omitted
//   - a message role is neither user nor assistant
//   - a message has no content blocks
//   - a text block is empty
//   - a block kind not allowed for its role (user: text and tool result;
//     assistant: text, thinking and tool call), or an unknown kind
//   - a thinking, tool call or tool result block has no payload
//   - a tool call has no ID or no Name, or a non-empty Input that is not a JSON
//     object (an empty Input is sent as "{}")
//   - a tool result has no CallID
//   - a tool definition has no name, or no input schema that is a JSON object
func EncodeRequest(req provider.Request) ([]byte, error) {
	if err := validateRequest(req); err != nil {
		return nil, err
	}
	body := reqBody{
		Model:         req.Model,
		Messages:      encodeMessages(req),
		Stream:        true,
		StreamOptions: reqStreamOptions{IncludeUsage: true},
	}
	if req.MaxTokens > 0 {
		if req.Compat.MaxTokensField == "max_completion_tokens" {
			body.MaxCompletionTokens = req.MaxTokens
		} else {
			body.MaxTokens = req.MaxTokens
		}
	}
	if len(body.Messages) == 0 || (len(body.Messages) == 1 && body.Messages[0].Role == "system") {
		return nil, fmt.Errorf("EncodeRequest: no messages left to send (thinking-only messages are omitted)")
	}
	for _, t := range req.Tools {
		body.Tools = append(body.Tools, reqTool{
			Type: "function",
			Function: reqToolDef{
				Name: t.Name, Description: t.Description, Parameters: t.InputSchema,
				Strict: req.Compat.StrictTools,
			},
		})
	}
	if len(body.Tools) > 0 && req.Compat.NoParallelTools {
		noParallel := false
		body.ParallelToolCalls = &noParallel
	}

	// HTML escaping is off so that "<", ">" and "&" are sent as they are.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		return nil, fmt.Errorf("EncodeRequest: %w", err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// validateRequest checks required fields and structure.
func validateRequest(req provider.Request) error {
	if req.Model == "" {
		return fmt.Errorf("EncodeRequest: model is required")
	}
	if len(req.Messages) == 0 {
		return fmt.Errorf("EncodeRequest: messages is required")
	}
	for _, msg := range req.Messages {
		if msg.Role != provider.RoleUser && msg.Role != provider.RoleAssistant {
			return fmt.Errorf("EncodeRequest: invalid role %q", msg.Role)
		}
		if len(msg.Content) == 0 {
			return fmt.Errorf("EncodeRequest: message content cannot be empty")
		}
		for _, block := range msg.Content {
			if err := validateBlock(msg.Role, block); err != nil {
				return err
			}
		}
	}
	for _, tool := range req.Tools {
		if tool.Name == "" {
			return fmt.Errorf("EncodeRequest: tool name is required")
		}
		var obj map[string]json.RawMessage
		if len(tool.InputSchema) == 0 {
			return fmt.Errorf("EncodeRequest: tool %q input schema is required", tool.Name)
		}
		// Unmarshal into a map refuses invalid JSON, null, arrays and scalars.
		if err := json.Unmarshal(tool.InputSchema, &obj); err != nil || obj == nil {
			return fmt.Errorf("EncodeRequest: tool %q input schema must be a JSON object", tool.Name)
		}
	}
	return nil
}

// validateBlock checks that a block is allowed for its role and has its payload.
func validateBlock(role provider.Role, block provider.Block) error {
	switch block.Kind {
	case provider.BlockText:
		if block.Text == "" {
			return fmt.Errorf("EncodeRequest: BlockText cannot be empty")
		}
	case provider.BlockThinking:
		if role != provider.RoleAssistant {
			return fmt.Errorf("EncodeRequest: BlockThinking is not allowed in %s messages", role)
		}
		if block.Thinking == nil {
			return fmt.Errorf("EncodeRequest: BlockThinking requires Thinking payload")
		}
	case provider.BlockToolCall:
		if role != provider.RoleAssistant {
			return fmt.Errorf("EncodeRequest: BlockToolCall is not allowed in %s messages", role)
		}
		tc := block.ToolCall
		if tc == nil {
			return fmt.Errorf("EncodeRequest: BlockToolCall requires ToolCall payload")
		}
		if tc.ID == "" {
			return fmt.Errorf("EncodeRequest: tool call %q has no ID", tc.Name)
		}
		if tc.Name == "" {
			return fmt.Errorf("EncodeRequest: tool call %q has no Name", tc.ID)
		}
		if len(tc.Input) > 0 {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(tc.Input, &obj); err != nil || obj == nil {
				return fmt.Errorf("EncodeRequest: tool call %q input must be a JSON object", tc.ID)
			}
		}
	case provider.BlockToolResult:
		if role != provider.RoleUser {
			return fmt.Errorf("EncodeRequest: BlockToolResult is not allowed in %s messages", role)
		}
		if block.ToolResult == nil {
			return fmt.Errorf("EncodeRequest: BlockToolResult requires ToolResult payload")
		}
		if block.ToolResult.CallID == "" {
			return fmt.Errorf("EncodeRequest: tool result has no CallID")
		}
	default:
		return fmt.Errorf("EncodeRequest: unknown block kind %d", block.Kind)
	}
	return nil
}

// encodeMessages maps the system blocks and the conversation to wire messages,
// in the order the agent produced them. The request has been validated.
func encodeMessages(req provider.Request) []reqMessage {
	var out []reqMessage

	var system []string
	for _, b := range req.System {
		if b.Text != "" { // Cache is ignored: Chat Completions has no cache marker
			system = append(system, b.Text)
		}
	}
	if len(system) > 0 {
		out = append(out, reqMessage{Role: "system", Content: strings.Join(system, textJoiner)})
	}

	for _, msg := range req.Messages {
		if msg.Role == provider.RoleAssistant {
			// A thinking-only message is omitted and nothing around it is merged.
			if am, ok := encodeAssistant(msg); ok {
				out = append(out, am)
			}
			continue
		}

		var texts []string
		flush := func() {
			if len(texts) > 0 {
				out = append(out, reqMessage{Role: "user", Content: strings.Join(texts, textJoiner)})
				texts = nil
			}
		}
		for _, b := range msg.Content {
			switch b.Kind {
			case provider.BlockText:
				texts = append(texts, b.Text)
			case provider.BlockToolResult:
				flush()
				content := b.ToolResult.Content
				if b.ToolResult.IsError {
					content = errorPrefix + content
				}
				out = append(out, reqMessage{Role: "tool", ToolCallID: b.ToolResult.CallID, Content: content})
			case provider.BlockThinking, provider.BlockToolCall:
				// Refused by validateRequest in a user message; never reached.
			}
		}
		flush()
	}
	return out
}

// encodeAssistant builds the wire form of an assistant message. ok is false
// when nothing is left to send because the message held only thinking.
func encodeAssistant(msg provider.Message) (m reqMessage, ok bool) {
	var texts []string
	var calls []reqToolCall
	for _, b := range msg.Content {
		switch b.Kind {
		case provider.BlockText:
			texts = append(texts, b.Text)
		case provider.BlockToolCall:
			args := "{}"
			if len(b.ToolCall.Input) > 0 {
				args = string(b.ToolCall.Input)
			}
			calls = append(calls, reqToolCall{
				ID:       b.ToolCall.ID,
				Type:     "function",
				Function: reqFunction{Name: b.ToolCall.Name, Arguments: args},
			})
		case provider.BlockThinking:
			// Dropped, whatever it holds (O33): reasoning is never sent back.
		case provider.BlockToolResult:
			// Refused by validateRequest in an assistant message; never reached.
		}
	}
	if len(texts) == 0 && len(calls) == 0 {
		return reqMessage{}, false
	}
	return reqMessage{Role: "assistant", Content: strings.Join(texts, textJoiner), ToolCalls: calls}, true
}
