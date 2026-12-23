package anthropic

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/djm56/kirsch/internal/provider"
)

func asJSON(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, b)
	}
	return v
}

func fixtureRequest(t *testing.T, rel string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, rel))
	if err != nil {
		t.Fatal(err)
	}
	return asJSON(t, b)
}

func readFileTool() provider.ToolDef {
	return provider.ToolDef{
		Name: "read_file", Description: "Read a file from the repository",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
	}
}

func encode(t *testing.T, req provider.Request, opts EncodeOptions) map[string]any {
	t.Helper()
	b, err := EncodeRequest(req, opts)
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	return asJSON(t, b)
}

func userText(s string) provider.Message {
	return provider.Message{Role: provider.RoleUser, Content: []provider.Block{{Kind: provider.BlockText, Text: s}}}
}

const readPrompt = "Use the read_file tool to read README.md. You must call the tool before answering."

// TestEncodeMatchesProbeToolResult: the minimax-m3 S3 request, which the live
// endpoint accepted. The encoding matches the probe fixture once thinking and
// output_config are removed from the fixture expectation.
func TestEncodeMatchesProbeToolResult(t *testing.T) {
	req := provider.Request{
		Model: "minimax-m3", MaxTokens: 512, Tools: []provider.ToolDef{readFileTool()},
		Messages: []provider.Message{
			userText(readPrompt),
			{Role: provider.RoleAssistant, Content: []provider.Block{{
				Kind:     provider.BlockToolCall,
				ToolCall: &provider.ToolCall{ID: "call_01a0fcfdd40d71f2b8525abb", Name: "read_file", Input: json.RawMessage(`{"path":"README.md"}`)},
			}}},
			{Role: provider.RoleUser, Content: []provider.Block{{
				Kind:       provider.BlockToolResult,
				ToolResult: &provider.ToolResult{CallID: "call_01a0fcfdd40d71f2b8525abb", Content: "# Kirsch\nA terminal coding agent."},
			}}},
		},
	}
	got := encode(t, req, EncodeOptions{})
	want := fixtureRequest(t, "minimax-m3/S3-tool-result.request.json")
	// The request carries no compat, so there is no thinking and no output_config at off.
	delete(want, "thinking")
	delete(want, "output_config")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("encoded\n%v\nwant\n%v", got, want)
	}
}

// TestEncodeMatchesProbeThinkingEcho: the minimax-m2.7 S3 request, which
// echoed a signed thinking block and was accepted. The encoding matches the
// probe fixture once thinking and output_config are removed from the fixture
// expectation.
func TestEncodeMatchesProbeThinkingEcho(t *testing.T) {
	want := fixtureRequest(t, "minimax-m2.7/S3-tool-result.request.json")
	req := provider.Request{
		Model: "minimax-m2.7", MaxTokens: 512, Tools: []provider.ToolDef{readFileTool()},
		Messages: []provider.Message{
			userText(readPrompt),
			{Role: provider.RoleAssistant, Content: []provider.Block{
				{Kind: provider.BlockThinking, Thinking: &provider.Thinking{
					Text:      "The user wants me to read the README.md file using the read_file tool. Let me do that first.",
					Signature: "efdda6f44a7ebf04ccaa7b8fec455a0ab4bab8841e5d52a62c1eab82a4aafe1b",
				}},
				{Kind: provider.BlockToolCall, ToolCall: &provider.ToolCall{ID: "call_function_ui3e9pj8nr99_1", Name: "read_file", Input: json.RawMessage(`{"path":"README.md"}`)}},
			}},
			{Role: provider.RoleUser, Content: []provider.Block{{
				Kind:       provider.BlockToolResult,
				ToolResult: &provider.ToolResult{CallID: "call_function_ui3e9pj8nr99_1", Content: "# Kirsch\nA terminal coding agent."},
			}}},
		},
	}
	got := encode(t, req, EncodeOptions{})
	// The request carries no compat, so there is no thinking and no output_config at off.
	delete(want, "thinking")
	delete(want, "output_config")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("encoded\n%v\nwant\n%v", got, want)
	}
}

// TestEncodeMatchesProbeCache: the minimax-m3 S4 request, with a cache
// breakpoint on the system prompt; none is sent with prompt caching off. The
// encoding matches the probe fixture once thinking and output_config are
// removed from the fixture expectation.
func TestEncodeMatchesProbeCache(t *testing.T) {
	want := fixtureRequest(t, "minimax-m3/S4-cache-1.request.json")
	sys := want["system"].([]any)[0].(map[string]any)["text"].(string)
	req := provider.Request{
		Model: "minimax-m3", MaxTokens: 256,
		System:   []provider.SystemBlock{{Text: sys, Cache: true}},
		Messages: []provider.Message{userText("Hello, world.")},
	}
	got := encode(t, req, EncodeOptions{PromptCaching: true})
	// The request carries no compat, so there is no thinking and no output_config at off.
	delete(want, "thinking")
	delete(want, "output_config")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("encoded\n%v\nwant\n%v", got, want)
	}
	off := encode(t, req, EncodeOptions{PromptCaching: false})
	if _, ok := off["system"].([]any)[0].(map[string]any)["cache_control"]; ok {
		t.Fatal("cache_control sent with prompt_caching off")
	}
}

// TestEncodeTwoSystemBlocksCacheBreakpoints (m7-d7): the static and the dynamic
// system block are two "system" entries in order. With prompt caching on, each
// carries cache_control and the request holds exactly two breakpoints, within the
// API's limit of four; with it off, the request holds none.
func TestEncodeTwoSystemBlocksCacheBreakpoints(t *testing.T) {
	req := provider.Request{
		Model: "minimax-m3", MaxTokens: 256,
		System: []provider.SystemBlock{
			{Text: "STATIC", Cache: true},
			{Text: "DYNAMIC", Cache: true},
		},
		Messages: []provider.Message{userText("Hello, world.")},
	}

	// breakpoints counts the cache_control keys anywhere in the encoded request:
	// the encoder is the only place that writes them, so the raw count is the
	// number the API sees.
	breakpoints := func(opts EncodeOptions) int {
		body, err := EncodeRequest(req, opts)
		if err != nil {
			t.Fatalf("EncodeRequest: %v", err)
		}
		return bytes.Count(body, []byte(`"cache_control"`))
	}

	on := encode(t, req, EncodeOptions{PromptCaching: true})
	system, ok := on["system"].([]any)
	if !ok || len(system) != 2 {
		t.Fatalf("system = %v, want two entries", on["system"])
	}
	for i, want := range []string{"STATIC", "DYNAMIC"} {
		entry := system[i].(map[string]any)
		if entry["text"] != want {
			t.Errorf("system[%d].text = %v, want %q", i, entry["text"], want)
		}
		cc, _ := entry["cache_control"].(map[string]any)
		if cc["type"] != "ephemeral" {
			t.Errorf("system[%d] cache_control = %v, want ephemeral", i, entry["cache_control"])
		}
	}
	const apiLimit = 4
	if n := breakpoints(EncodeOptions{PromptCaching: true}); n != 2 || n > apiLimit {
		t.Errorf("%d cache breakpoints with caching on, want 2 (API limit %d)", n, apiLimit)
	}

	off := encode(t, req, EncodeOptions{PromptCaching: false})
	offSystem, ok := off["system"].([]any)
	if !ok || len(offSystem) != 2 {
		t.Fatalf("caching off: system = %v, want two entries", off["system"])
	}
	if n := breakpoints(EncodeOptions{PromptCaching: false}); n != 0 {
		t.Errorf("%d cache breakpoints with caching off, want 0", n)
	}
}

// TestEncodeThinkingLevelMapping checks the top-level thinking/output_config
// fields for every ThinkingLevel, with and without Compat.BetweenTools. At off,
// without the flag, neither key is sent, whatever the model id (claude-sonnet-5-5
// included); the other levels are the same with or without the flag.
func TestEncodeThinkingLevelMapping(t *testing.T) {
	adaptive := func(effort string) (map[string]any, map[string]any) {
		return map[string]any{"type": "adaptive"}, map[string]any{"effort": effort}
	}
	lowT, lowOC := adaptive("low")
	medT, medOC := adaptive("medium")
	highT, highOC := adaptive("high")
	btT, btOC := map[string]any{"type": "between_tools"}, map[string]any{"effort": "high"}
	flag := provider.Compat{BetweenTools: true}
	cases := []struct {
		model  string
		compat provider.Compat
		lvl    provider.ThinkingLevel
		wantT  map[string]any // nil means the key must be absent
		wantOC map[string]any
	}{
		// (a) the flag at off: between_tools plus effort high.
		{"claude-sonnet-5-5", flag, provider.ThinkingOff, btT, btOC},
		{"claude-haiku-5-5", flag, provider.ThinkingOff, btT, btOC}, // the flag, not the id, decides
		// (b) no flag at off: neither field, for any id.
		{"claude-sonnet-5-5", provider.Compat{}, provider.ThinkingOff, nil, nil},
		{"claude-haiku-5-5", provider.Compat{}, provider.ThinkingOff, nil, nil},
		// (c) low, medium and high are the same with and without the flag.
		{"claude-sonnet-5-5", flag, provider.ThinkingLow, lowT, lowOC},
		{"claude-sonnet-5-5", provider.Compat{}, provider.ThinkingLow, lowT, lowOC},
		{"claude-sonnet-5-5", flag, provider.ThinkingMedium, medT, medOC},
		{"claude-sonnet-5-5", provider.Compat{}, provider.ThinkingMedium, medT, medOC},
		{"claude-sonnet-5-5", flag, provider.ThinkingHigh, highT, highOC},
		{"claude-sonnet-5-5", provider.Compat{}, provider.ThinkingHigh, highT, highOC},
		{"claude-haiku-5-5", provider.Compat{}, provider.ThinkingLow, lowT, lowOC},
		{"claude-haiku-5-5", provider.Compat{}, provider.ThinkingMedium, medT, medOC},
		{"claude-haiku-5-5", provider.Compat{}, provider.ThinkingHigh, highT, highOC},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s/%s/flag=%v", c.model, c.lvl, c.compat.BetweenTools), func(t *testing.T) {
			got := encode(t, provider.Request{Model: c.model, MaxTokens: 1, Thinking: c.lvl, Compat: c.compat, Messages: []provider.Message{userText("x")}}, EncodeOptions{})
			checkKey := func(key string, want map[string]any) {
				v, present := got[key]
				if want == nil {
					if present {
						t.Fatalf("%s present at %s/%v: %v, want absent", key, c.model, c.lvl, v)
					}
					return
				}
				if !reflect.DeepEqual(v, want) {
					t.Fatalf("%s at %s/%v: got %v, want %v", key, c.model, c.lvl, v, want)
				}
			}
			checkKey("thinking", c.wantT)
			checkKey("output_config", c.wantOC)
			if got["stream"] != true {
				t.Fatalf("stream = %v", got["stream"])
			}
		})
	}
}

// TestEncodeThinkingOffEverySetMember: a request with Compat.BetweenTools set
// gets between_tools plus effort high at off, for each of the three ids the
// catalog opts in (and for any other id: the encoder reads the flag, not the id).
// TestAppRequestBytesUnchanged, in internal/app, proves the catalog rows set the
// flag.
func TestEncodeThinkingOffEverySetMember(t *testing.T) {
	for _, model := range []string{"claude-sonnet-5-5", "claude-opus-5-5", "claude-fable-5-1", "any-other-id"} {
		t.Run(model, func(t *testing.T) {
			got := encode(t, provider.Request{Model: model, MaxTokens: 1, Thinking: provider.ThinkingOff, Compat: provider.Compat{BetweenTools: true}, Messages: []provider.Message{userText("x")}}, EncodeOptions{})
			if want := (map[string]any{"type": "between_tools"}); !reflect.DeepEqual(got["thinking"], want) {
				t.Fatalf("thinking for %s: got %v, want %v", model, got["thinking"], want)
			}
			if want := (map[string]any{"effort": "high"}); !reflect.DeepEqual(got["output_config"], want) {
				t.Fatalf("output_config for %s: got %v, want %v", model, got["output_config"], want)
			}
		})
	}
}

// TestEncodeThinkingOffNoCompatSendsNeither: with no Compat on the request, no
// id sends either key at off: not the three catalog ids, and not a dated,
// re-cased, vendor-prefixed or dotted variant of one. Each subtest first checks
// the request was encoded for that model (model and stream present), so an absent
// key means "not sent" rather than "nothing was encoded".
func TestEncodeThinkingOffNoCompatSendsNeither(t *testing.T) {
	for _, model := range []string{"claude-sonnet-5-5", "claude-opus-5-5", "claude-fable-5-1", "claude-sonnet-5-5-20261001", "Claude-Sonnet-5-5", "claude-sonnet-5", "claude-sonnet-5-5 ", "anthropic/claude-sonnet-5-5", "claude-sonnet-5.5"} {
		t.Run(model, func(t *testing.T) {
			got := encode(t, provider.Request{Model: model, MaxTokens: 1, Thinking: provider.ThinkingOff, Messages: []provider.Message{userText("x")}}, EncodeOptions{})
			if got["model"] != model || got["stream"] != true {
				t.Fatalf("positive control: model = %v, stream = %v, want %q and true", got["model"], got["stream"], model)
			}
			for _, key := range []string{"thinking", "output_config"} {
				if v, present := got[key]; present {
					t.Fatalf("%s present for %q with no compat: %v, want absent", key, model, v)
				}
			}
		})
	}
	// Control through the same path: the same id with the flag does carry the keys.
	t.Run("flag control", func(t *testing.T) {
		got := encode(t, provider.Request{Model: "claude-sonnet-5-5", MaxTokens: 1, Thinking: provider.ThinkingOff, Compat: provider.Compat{BetweenTools: true}, Messages: []provider.Message{userText("x")}}, EncodeOptions{})
		if _, ok := got["thinking"]; !ok {
			t.Fatal("thinking absent with the flag")
		}
		if _, ok := got["output_config"]; !ok {
			t.Fatal("output_config absent with the flag")
		}
	})
}

// TestEncodeBlocks: multi-block text, redacted thinking, an empty tool input
// and error results.
func TestEncodeBlocks(t *testing.T) {
	got := encode(t, provider.Request{Model: "m", MaxTokens: 1, Messages: []provider.Message{
		{Role: provider.RoleUser, Content: []provider.Block{{Kind: provider.BlockText, Text: "a"}, {Kind: provider.BlockText, Text: "b"}}},
		{Role: provider.RoleAssistant, Content: []provider.Block{
			{Kind: provider.BlockThinking, Thinking: &provider.Thinking{Redacted: true, Data: "OPAQUE=="}},
			{Kind: provider.BlockToolCall, ToolCall: &provider.ToolCall{ID: "t1", Name: "x"}},
		}},
		{Role: provider.RoleUser, Content: []provider.Block{
			{Kind: provider.BlockToolResult, ToolResult: &provider.ToolResult{CallID: "t1", Content: "boom", IsError: true}},
			{Kind: provider.BlockToolResult, ToolResult: &provider.ToolResult{CallID: "t1", Content: "ok"}},
		}},
	}}, EncodeOptions{})
	b, err := json.Marshal(got["messages"])
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"content":[{"text":"a","type":"text"},{"text":"b","type":"text"}],"role":"user"},` +
		`{"content":[{"data":"OPAQUE==","type":"redacted_thinking"},{"id":"t1","input":{},"name":"x","type":"tool_use"}],"role":"assistant"},` +
		`{"content":[{"content":"boom","is_error":true,"tool_use_id":"t1","type":"tool_result"},{"content":"ok","tool_use_id":"t1","type":"tool_result"}],"role":"user"}]`
	if string(b) != want {
		t.Fatalf("messages\n%s\nwant\n%s", b, want)
	}
}

// TestEncodeRejects: malformed neutral requests are refused, not sent.
func TestEncodeRejects(t *testing.T) {
	one := func(b provider.Block) []provider.Message {
		return []provider.Message{{Role: provider.RoleUser, Content: []provider.Block{b}}}
	}
	text := provider.Block{Kind: provider.BlockText, Text: "x"}
	cases := map[string]provider.Request{
		"no model":        {MaxTokens: 1, Messages: one(text)},
		"no max_tokens":   {Model: "m", Messages: one(text)},
		"bad tool input":  {Model: "m", MaxTokens: 1, Messages: one(provider.Block{Kind: provider.BlockToolCall, ToolCall: &provider.ToolCall{ID: "t", Name: "x", Input: json.RawMessage(`{"a":`)}})},
		"nil tool call":   {Model: "m", MaxTokens: 1, Messages: one(provider.Block{Kind: provider.BlockToolCall})},
		"nil thinking":    {Model: "m", MaxTokens: 1, Messages: one(provider.Block{Kind: provider.BlockThinking})},
		"nil tool result": {Model: "m", MaxTokens: 1, Messages: one(provider.Block{Kind: provider.BlockToolResult})},
		"unknown kind":    {Model: "m", MaxTokens: 1, Messages: one(provider.Block{Kind: provider.BlockKind(99)})},
		"bad schema":      {Model: "m", MaxTokens: 1, Messages: one(text), Tools: []provider.ToolDef{{Name: "x", InputSchema: json.RawMessage(`{`)}}},
		"no schema":       {Model: "m", MaxTokens: 1, Messages: one(text), Tools: []provider.ToolDef{{Name: "x"}}},
	}
	for name, req := range cases {
		if _, err := EncodeRequest(req, EncodeOptions{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
