package openaichat

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/provider"
)

// parseJSON decodes a JSON document into generic values.
func parseJSON(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, b)
	}
	return v
}

// mustEncode encodes req and fails the test on an error.
func mustEncode(t *testing.T, req provider.Request) []byte {
	t.Helper()
	b, err := EncodeRequest(req)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	return b
}

// wantBody asserts that the encoding of req is structurally equal to want.
func wantBody(t *testing.T, req provider.Request, want string) {
	t.Helper()
	got := mustEncode(t, req)
	if g, w := parseJSON(t, got), parseJSON(t, []byte(want)); !reflect.DeepEqual(g, w) {
		t.Fatalf("body mismatch\n got: %s\nwant: %s", got, want)
	}
}

// bodyMap encodes req and returns the body as a map.
func bodyMap(t *testing.T, req provider.Request) map[string]any {
	t.Helper()
	return parseJSON(t, mustEncode(t, req)).(map[string]any)
}

func uText(s string) provider.Message {
	return provider.Message{Role: provider.RoleUser, Content: []provider.Block{{Kind: provider.BlockText, Text: s}}}
}

func blkText(s string) provider.Block { return provider.Block{Kind: provider.BlockText, Text: s} }

func blkCall(id, name, input string) provider.Block {
	return provider.Block{Kind: provider.BlockToolCall, ToolCall: &provider.ToolCall{ID: id, Name: name, Input: json.RawMessage(input)}}
}

func blkResult(id, content string, isErr bool) provider.Block {
	return provider.Block{Kind: provider.BlockToolResult, ToolResult: &provider.ToolResult{CallID: id, Content: content, IsError: isErr}}
}

func blkThink(th provider.Thinking) provider.Block {
	return provider.Block{Kind: provider.BlockThinking, Thinking: &th}
}

func msg(role provider.Role, blocks ...provider.Block) provider.Message {
	return provider.Message{Role: role, Content: blocks}
}

const (
	userRole = provider.RoleUser
	asstRole = provider.RoleAssistant
)

// readTool is the tool the probe's C2 request carries.
func readTool() provider.ToolDef {
	return provider.ToolDef{
		Name: "read_file", Description: "Read a file from the repository",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
	}
}

// Items 1, 2: model, stream, stream_options and the system message; Cache is ignored.
func TestEncodeSystemAndUser(t *testing.T) {
	wantBody(t, provider.Request{
		Model: "m",
		System: []provider.SystemBlock{
			{Text: "You are kirsch."},
			{Text: "Be brief.", Cache: true},
		},
		Messages: []provider.Message{uText("hi")},
	}, `{
		"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[
			{"role":"system","content":"You are kirsch.\n\nBe brief."},
			{"role":"user","content":"hi"}
		]}`)
}

func TestEncodeSystemEdgeCases(t *testing.T) {
	// No system blocks, and only empty ones: no system message.
	for _, sys := range [][]provider.SystemBlock{nil, {{Text: ""}}, {{Text: "", Cache: true}}} {
		wantBody(t, provider.Request{Model: "m", System: sys, Messages: []provider.Message{uText("hi")}},
			`{"model":"m","stream":true,"stream_options":{"include_usage":true},
			  "messages":[{"role":"user","content":"hi"}]}`)
	}
	// An empty block between two others is skipped, not joined as an empty line.
	wantBody(t, provider.Request{
		Model: "m", System: []provider.SystemBlock{{Text: "A"}, {Text: ""}, {Text: "B"}},
		Messages: []provider.Message{uText("hi")},
	}, `{"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[{"role":"system","content":"A\n\nB"},{"role":"user","content":"hi"}]}`)
	// Cache never reaches the wire.
	b := mustEncode(t, provider.Request{
		Model: "m", System: []provider.SystemBlock{{Text: "A", Cache: true}},
		Messages: []provider.Message{uText("hi")},
	})
	if bytes.Contains(b, []byte("cache")) {
		t.Fatalf("cache marker on the wire: %s", b)
	}
}

// m7-d7: the static and the dynamic system block, both marked for caching, are
// joined in order into the one leading system message, and no cache marker is
// sent.
func TestEncodeTwoCachedSystemBlocksJoinInOrder(t *testing.T) {
	req := provider.Request{
		Model: "m",
		System: []provider.SystemBlock{
			{Text: "STATIC", Cache: true},
			{Text: "DYNAMIC", Cache: true},
		},
		Messages: []provider.Message{uText("hi")},
	}
	wantBody(t, req, `{
		"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[
			{"role":"system","content":"STATIC\n\nDYNAMIC"},
			{"role":"user","content":"hi"}
		]}`)
	if b := mustEncode(t, req); bytes.Contains(b, []byte("cache")) {
		t.Fatalf("cache marker on the wire: %s", b)
	}
}

// Item 3: several text blocks in one user message are joined into one string.
func TestEncodeUserMultipleTexts(t *testing.T) {
	wantBody(t, provider.Request{
		Model:    "m",
		Messages: []provider.Message{msg(userRole, blkText("one"), blkText("two"))},
	}, `{"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[{"role":"user","content":"one\n\ntwo"}]}`)
}

// Items 3, 4: a tool call, then its result in a tool message, in order.
func TestEncodeToolRoundTripConversation(t *testing.T) {
	req := provider.Request{
		Model: "m", Tools: []provider.ToolDef{readTool()},
		Messages: []provider.Message{
			uText("read the readme"),
			msg(asstRole, blkText("Reading."), blkCall("call_1", "read_file", `{"path":"README.md"}`)),
			msg(userRole, blkResult("call_1", "# Title", false)),
			msg(asstRole, blkText("It is titled Title.")),
			uText("thanks"),
		},
	}
	wantBody(t, req, `{
		"model":"m","stream":true,"stream_options":{"include_usage":true},
		"tools":[{"type":"function","function":{"name":"read_file","description":"Read a file from the repository",
			"parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}}],
		"messages":[
			{"role":"user","content":"read the readme"},
			{"role":"assistant","content":"Reading.","tool_calls":[
				{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"README.md\"}"}}]},
			{"role":"tool","tool_call_id":"call_1","content":"# Title"},
			{"role":"assistant","content":"It is titled Title."},
			{"role":"user","content":"thanks"}
		]}`)

	// The tool message's id is the id of the call before it.
	msgs := bodyMap(t, req)["messages"].([]any)
	callID := msgs[1].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)["id"]
	if got := msgs[2].(map[string]any)["tool_call_id"]; got != callID {
		t.Fatalf("tool_call_id %v does not match call id %v", got, callID)
	}
}

// Item 4: an assistant message with calls and no text has content "", and an
// empty tool call input is sent as "{}".
func TestEncodeToolCallOnlyAndEmptyInput(t *testing.T) {
	wantBody(t, provider.Request{
		Model: "m",
		Messages: []provider.Message{
			uText("go"),
			msg(asstRole, provider.Block{Kind: provider.BlockToolCall, ToolCall: &provider.ToolCall{ID: "c", Name: "noargs"}}),
		},
	}, `{"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[
			{"role":"user","content":"go"},
			{"role":"assistant","content":"","tool_calls":[
				{"id":"c","type":"function","function":{"name":"noargs","arguments":"{}"}}]}
		]}`)
}

// Items 3, 4: parallel calls, their results in separate tool messages in order,
// and user text before and after a result keeps its place.
func TestEncodeParallelToolCalls(t *testing.T) {
	wantBody(t, provider.Request{
		Model: "m",
		Messages: []provider.Message{
			uText("read both"),
			msg(asstRole,
				blkCall("a", "read_file", `{"path":"A"}`),
				blkCall("b", "read_file", `{"path":"B"}`)),
			msg(userRole, blkResult("a", "AAA", false), blkResult("b", "BBB", false), blkText("now compare")),
		},
	}, `{"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[
			{"role":"user","content":"read both"},
			{"role":"assistant","content":"","tool_calls":[
				{"id":"a","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"A\"}"}},
				{"id":"b","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"B\"}"}}]},
			{"role":"tool","tool_call_id":"a","content":"AAA"},
			{"role":"tool","tool_call_id":"b","content":"BBB"},
			{"role":"user","content":"now compare"}
		]}`)
}

func TestEncodeUserTextBeforeResult(t *testing.T) {
	wantBody(t, provider.Request{
		Model: "m",
		Messages: []provider.Message{
			uText("go"),
			msg(asstRole, blkCall("a", "t", `{}`)),
			msg(userRole, blkText("note"), blkResult("a", "R", false), blkText("x"), blkText("y")),
		},
	}, `{"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[
			{"role":"user","content":"go"},
			{"role":"assistant","content":"","tool_calls":[{"id":"a","type":"function","function":{"name":"t","arguments":"{}"}}]},
			{"role":"user","content":"note"},
			{"role":"tool","tool_call_id":"a","content":"R"},
			{"role":"user","content":"x\n\ny"}
		]}`)
}

// Item 3: IsError has no wire field, so the content carries a prefix.
func TestEncodeErrorResult(t *testing.T) {
	req := provider.Request{
		Model: "m",
		Messages: []provider.Message{
			uText("go"),
			msg(asstRole, blkCall("a", "read_file", `{"path":"nope"}`)),
			msg(userRole, blkResult("a", "no such file", true)),
		},
	}
	msgs := bodyMap(t, req)["messages"].([]any)
	got := msgs[2].(map[string]any)
	want := map[string]any{"role": "tool", "tool_call_id": "a", "content": "Error: no such file"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	// A successful result is not prefixed.
	req.Messages[2] = msg(userRole, blkResult("a", "no such file", false))
	if c := bodyMap(t, req)["messages"].([]any)[2].(map[string]any)["content"]; c != "no such file" {
		t.Fatalf("content = %v", c)
	}
}

// Item 5: tools present, and absent.
func TestEncodeTools(t *testing.T) {
	req := provider.Request{
		Model: "m", Messages: []provider.Message{uText("hi")},
		Tools: []provider.ToolDef{
			readTool(),
			{Name: "bare", InputSchema: json.RawMessage(`{"type":"object"}`)},
		},
	}
	tools := bodyMap(t, req)["tools"]
	want := parseJSON(t, []byte(`[
		{"type":"function","function":{"name":"read_file","description":"Read a file from the repository",
			"parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}},
		{"type":"function","function":{"name":"bare","parameters":{"type":"object"}}}
	]`))
	if !reflect.DeepEqual(tools, want) {
		t.Fatalf("tools = %v\nwant %v", tools, want)
	}

	// No tools: the key is absent, not an empty list.
	req.Tools = nil
	if _, ok := bodyMap(t, req)["tools"]; ok {
		t.Fatal("tools present with no tool definitions")
	}
}

// Items 1, 5, 6: the request the probe sent to LM Studio for C2, rebuilt from
// neutral types, encodes to the same structure. That request was accepted.
func TestEncodeMatchesProbeC2Request(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(lmstudio, "C2-tool-call.request.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := bodyMap(t, provider.Request{
		Model: "qwen/qwen3.5-9b", MaxTokens: 512, Tools: []provider.ToolDef{readTool()},
		Messages: []provider.Message{uText("Use the read_file tool to read README.md. You must call the tool before answering.")},
	})
	if want := parseJSON(t, raw); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

// Item 6: max_tokens is written when greater than 0, and absent otherwise.
func TestEncodeMaxTokens(t *testing.T) {
	req := provider.Request{Model: "m", Messages: []provider.Message{uText("hi")}}
	if v, ok := bodyMap(t, req)["max_tokens"]; ok {
		t.Fatalf("max_tokens = %v with MaxTokens unset", v)
	}
	req.MaxTokens = -5
	if v, ok := bodyMap(t, req)["max_tokens"]; ok {
		t.Fatalf("max_tokens = %v with MaxTokens negative", v)
	}
	req.MaxTokens = 4096
	b := bodyMap(t, req)
	if b["max_tokens"] != float64(4096) {
		t.Fatalf("max_tokens = %v", b["max_tokens"])
	}
	if _, ok := b["max_completion_tokens"]; ok {
		t.Fatal("max_completion_tokens must not be written (m7-d5)")
	}
}

// Item 1: streaming with usage in the final chunk is always requested.
func TestEncodeStreamOptions(t *testing.T) {
	b := bodyMap(t, provider.Request{Model: "m", Messages: []provider.Message{uText("hi")}})
	if b["stream"] != true {
		t.Fatalf("stream = %v", b["stream"])
	}
	if !reflect.DeepEqual(b["stream_options"], map[string]any{"include_usage": true}) {
		t.Fatalf("stream_options = %v", b["stream_options"])
	}
}

// Item 7: the thinking level changes nothing in the body.
func TestEncodeThinkingLevelNotSent(t *testing.T) {
	req := provider.Request{Model: "m", Messages: []provider.Message{uText("hi")}}
	base := mustEncode(t, req)
	for _, lvl := range []provider.ThinkingLevel{provider.ThinkingLow, provider.ThinkingMedium, provider.ThinkingHigh} {
		req.Thinking = lvl
		if got := mustEncode(t, req); !bytes.Equal(got, base) {
			t.Fatalf("level %s changed the body:\n%s\n%s", lvl, got, base)
		}
	}
}

// Item 4 (O33): a thinking block's Text, Signature and Data appear nowhere in
// the bytes, whether the block is plain or redacted, and the rest of the
// message is sent.
func TestEncodeThinkingNeverEchoed(t *testing.T) {
	const (
		text = "PRIVATE-REASONING-TEXT"
		sig  = "SIGNATURE-TOKEN-9f8e7d"
		data = "OPAQUE-REDACTED-DATA-5c4b"
	)
	req := provider.Request{
		Model: "m",
		Messages: []provider.Message{
			uText("go"),
			msg(asstRole,
				blkThink(provider.Thinking{Text: text, Signature: sig}),
				blkThink(provider.Thinking{Redacted: true, Data: data}),
				blkThink(provider.Thinking{Text: text, Signature: sig, Data: data}),
				blkText("visible answer"),
				blkCall("c1", "read_file", `{"path":"x"}`)),
			msg(userRole, blkResult("c1", "ok", false)),
		},
	}
	b := mustEncode(t, req)
	for _, s := range []string{text, sig, data, "thinking", "reasoning", "signature"} {
		if bytes.Contains(b, []byte(s)) {
			t.Fatalf("%q found in the encoded request: %s", s, b)
		}
	}
	asst := bodyMap(t, req)["messages"].([]any)[1].(map[string]any)
	if asst["content"] != "visible answer" || len(asst["tool_calls"].([]any)) != 1 {
		t.Fatalf("rest of the assistant message lost: %v", asst)
	}
}

// Item 4: an assistant message with only thinking is omitted.
func TestEncodeThinkingOnlyAssistantOmitted(t *testing.T) {
	thinkOnly := msg(asstRole, blkThink(provider.Thinking{Text: "SECRET", Signature: "SIG", Data: "DATA"}))

	// Between two user messages: omitted, and the two user messages stay
	// separate (not merged), as withoutThinking does.
	req := provider.Request{Model: "m", Messages: []provider.Message{uText("first"), thinkOnly, uText("second")}}
	wantBody(t, req, `{"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[{"role":"user","content":"first"},{"role":"user","content":"second"}]}`)

	// After a tool result the neighbours are tool and user: nothing to merge.
	req = provider.Request{Model: "m", Messages: []provider.Message{
		uText("go"),
		msg(asstRole, blkCall("a", "t", `{}`)),
		msg(userRole, blkResult("a", "R", false)),
		thinkOnly,
		uText("next"),
	}}
	wantBody(t, req, `{"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[
			{"role":"user","content":"go"},
			{"role":"assistant","content":"","tool_calls":[{"id":"a","type":"function","function":{"name":"t","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"a","content":"R"},
			{"role":"user","content":"next"}
		]}`)

	// As the last message: omitted.
	req = provider.Request{Model: "m", Messages: []provider.Message{uText("hi"), thinkOnly}}
	wantBody(t, req, `{"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[{"role":"user","content":"hi"}]}`)

	// Two user messages that the caller put side by side are not joined either.
	req = provider.Request{Model: "m", Messages: []provider.Message{uText("a"), uText("b")}}
	wantBody(t, req, `{"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[{"role":"user","content":"a"},{"role":"user","content":"b"}]}`)

	// Nothing left to send is refused.
	for _, r := range []provider.Request{
		{Model: "m", Messages: []provider.Message{thinkOnly}},
		{Model: "m", System: []provider.SystemBlock{{Text: "S"}}, Messages: []provider.Message{thinkOnly}},
	} {
		if _, err := EncodeRequest(r); err == nil || !strings.Contains(err.Error(), "no messages left") {
			t.Fatalf("err = %v", err)
		}
	}
}

// Special characters are sent as they are, not HTML-escaped.
func TestEncodeNoHTMLEscaping(t *testing.T) {
	b := mustEncode(t, provider.Request{Model: "m", Messages: []provider.Message{uText("a <b> & c")}})
	if !bytes.Contains(b, []byte(`a <b> & c`)) {
		t.Fatalf("text was escaped: %s", b)
	}
}

// Item 8: every refusal, and that a refusal encodes nothing.
func TestEncodeRejects(t *testing.T) {
	asst := func(b ...provider.Block) provider.Message { return msg(asstRole, b...) }
	cases := []struct {
		name string
		req  provider.Request
		want string
	}{
		{"empty model", provider.Request{Messages: []provider.Message{uText("hi")}}, "model is required"},
		{"no messages", provider.Request{Model: "m"}, "messages is required"},
		{"unknown role", provider.Request{Model: "m", Messages: []provider.Message{{Role: "system", Content: []provider.Block{blkText("x")}}}}, `invalid role "system"`},
		{"empty role", provider.Request{Model: "m", Messages: []provider.Message{{Content: []provider.Block{blkText("x")}}}}, "invalid role"},
		{"no blocks", provider.Request{Model: "m", Messages: []provider.Message{{Role: userRole}}}, "content cannot be empty"},
		{"empty text", provider.Request{Model: "m", Messages: []provider.Message{uText("")}}, "BlockText cannot be empty"},
		{"unknown block kind", provider.Request{Model: "m", Messages: []provider.Message{msg(userRole, provider.Block{Kind: 99})}}, "unknown block kind 99"},
		{"tool call in user", provider.Request{Model: "m", Messages: []provider.Message{msg(userRole, blkCall("a", "t", `{}`))}}, "BlockToolCall is not allowed in user messages"},
		{"thinking in user", provider.Request{Model: "m", Messages: []provider.Message{msg(userRole, blkThink(provider.Thinking{}))}}, "BlockThinking is not allowed in user messages"},
		{"result in assistant", provider.Request{Model: "m", Messages: []provider.Message{uText("x"), asst(blkResult("a", "r", false))}}, "BlockToolResult is not allowed in assistant messages"},
		{"thinking nil payload", provider.Request{Model: "m", Messages: []provider.Message{uText("x"), asst(provider.Block{Kind: provider.BlockThinking})}}, "requires Thinking payload"},
		{"tool call nil payload", provider.Request{Model: "m", Messages: []provider.Message{uText("x"), asst(provider.Block{Kind: provider.BlockToolCall})}}, "requires ToolCall payload"},
		{"tool call no id", provider.Request{Model: "m", Messages: []provider.Message{uText("x"), asst(blkCall("", "t", `{}`))}}, "has no ID"},
		{"tool call no name", provider.Request{Model: "m", Messages: []provider.Message{uText("x"), asst(blkCall("a", "", `{}`))}}, "has no Name"},
		{"tool call bad json", provider.Request{Model: "m", Messages: []provider.Message{uText("x"), asst(blkCall("a", "t", `{"p":`))}}, "input must be a JSON object"},
		{"tool call null input", provider.Request{Model: "m", Messages: []provider.Message{uText("x"), asst(blkCall("a", "t", `null`))}}, "input must be a JSON object"},
		{"tool call array input", provider.Request{Model: "m", Messages: []provider.Message{uText("x"), asst(blkCall("a", "t", `[1]`))}}, "input must be a JSON object"},
		{"tool call string input", provider.Request{Model: "m", Messages: []provider.Message{uText("x"), asst(blkCall("a", "t", `"s"`))}}, "input must be a JSON object"},
		{"result nil payload", provider.Request{Model: "m", Messages: []provider.Message{msg(userRole, provider.Block{Kind: provider.BlockToolResult})}}, "requires ToolResult payload"},
		{"result no call id", provider.Request{Model: "m", Messages: []provider.Message{msg(userRole, blkResult("", "r", false))}}, "no CallID"},
		{"tool no name", provider.Request{Model: "m", Messages: []provider.Message{uText("x")}, Tools: []provider.ToolDef{{InputSchema: json.RawMessage(`{}`)}}}, "tool name is required"},
		{"tool no schema", provider.Request{Model: "m", Messages: []provider.Message{uText("x")}, Tools: []provider.ToolDef{{Name: "t"}}}, "input schema is required"},
		{"tool bad schema", provider.Request{Model: "m", Messages: []provider.Message{uText("x")}, Tools: []provider.ToolDef{{Name: "t", InputSchema: json.RawMessage(`{`)}}}, "must be a JSON object"},
		{"tool null schema", provider.Request{Model: "m", Messages: []provider.Message{uText("x")}, Tools: []provider.ToolDef{{Name: "t", InputSchema: json.RawMessage(`null`)}}}, "must be a JSON object"},
		{"tool array schema", provider.Request{Model: "m", Messages: []provider.Message{uText("x")}, Tools: []provider.ToolDef{{Name: "t", InputSchema: json.RawMessage(`[]`)}}}, "must be a JSON object"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := EncodeRequest(c.req)
			if err == nil {
				t.Fatalf("no error; body %s", b)
			}
			if b != nil {
				t.Fatalf("body returned with an error: %s", b)
			}
			if !strings.HasPrefix(err.Error(), "EncodeRequest: ") || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %q, want it to contain %q", err, c.want)
			}
		})
	}
}

// Round trip: decode LM Studio's recorded C2 stream, build the assistant
// message from its events as the agent would, answer the call, and encode. The
// call id and arguments survive, and the reasoning does not.
func TestEncodeRoundTripRecordedC2(t *testing.T) {
	evs, err := decodeFile(t, filepath.Join(lmstudio, "C2-tool-call.sse"))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	var blocks []provider.Block
	var text strings.Builder
	flushText := func() {
		if text.Len() > 0 {
			blocks = append(blocks, blkText(text.String()))
			text.Reset()
		}
	}
	var thinking string
	for _, e := range evs {
		// Only the events that make up an assistant message are used.
		if e.Type == provider.EventTextDelta {
			text.WriteString(e.Text)
		}
		if e.Type == provider.EventThinkingDone {
			flushText()
			thinking = e.Thinking.Text
			blocks = append(blocks, provider.Block{Kind: provider.BlockThinking, Thinking: e.Thinking})
		}
		if e.Type == provider.EventToolCallEnd {
			flushText()
			blocks = append(blocks, provider.Block{Kind: provider.BlockToolCall, ToolCall: e.ToolCall})
		}
	}
	// Guard against a vacuous pass: the recording does carry reasoning and a call.
	if len(thinking) < 20 || len(ofType(evs, provider.EventToolCallEnd)) != 1 {
		t.Fatalf("unexpected recording: thinking %q, events %s", thinking, types(evs))
	}
	callID := ofType(evs, provider.EventToolCallEnd)[0].ToolCall.ID

	req := provider.Request{
		Model: "qwen/qwen3.5-9b", MaxTokens: 512, Tools: []provider.ToolDef{readTool()},
		Messages: []provider.Message{
			uText("Use the read_file tool to read README.md. You must call the tool before answering."),
			msg(asstRole, blocks...),
			msg(userRole, blkResult(callID, "# kirsch", false)),
		},
	}
	b := mustEncode(t, req)

	if bytes.Contains(b, []byte(thinking)) || bytes.Contains(b, []byte(thinking[:20])) {
		t.Fatalf("thinking text found in the encoded request: %s", b)
	}
	msgs := parseJSON(t, b).(map[string]any)["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("%d messages, want 3: %s", len(msgs), b)
	}
	wantAsst := map[string]any{
		"role": "assistant", "content": "\n\n",
		"tool_calls": []any{map[string]any{
			"id": "806930231", "type": "function",
			"function": map[string]any{"name": "read_file", "arguments": `{"path":"README.md"}`},
		}},
	}
	if !reflect.DeepEqual(msgs[1], wantAsst) {
		t.Fatalf("assistant = %v\nwant %v", msgs[1], wantAsst)
	}
	wantTool := map[string]any{"role": "tool", "tool_call_id": "806930231", "content": "# kirsch"}
	if !reflect.DeepEqual(msgs[2], wantTool) {
		t.Fatalf("tool = %v\nwant %v", msgs[2], wantTool)
	}
}
