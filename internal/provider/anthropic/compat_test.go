package anthropic

import (
	"reflect"
	"testing"

	"github.com/djm56/kirsch/internal/provider"
)

// compatBaseBody is the whole body expected for compatRequest with zero compat:
// today's request, which every compat case below is compared against.
const compatBaseBody = `{
	"model":"m","max_tokens":100,"stream":true,
	"system":[{"type":"text","text":"be brief"}],
	"messages":[{"role":"user","content":"hi"}],
	"tools":[{"name":"read_file","description":"Read a file from the repository",
		"input_schema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}]
}`

// compatRequest is one request with tools, a system block and MaxTokens > 0.
// withTools false drops the tools.
func compatRequest(c provider.Compat, withTools bool) provider.Request {
	req := provider.Request{
		Model: "m", MaxTokens: 100, Compat: c,
		System:   []provider.SystemBlock{{Text: "be brief"}},
		Messages: []provider.Message{userText("hi")},
	}
	if withTools {
		req.Tools = []provider.ToolDef{readFileTool()}
	}
	return req
}

// compatWant decodes compatBaseBody and applies edit, so each case states only
// its difference from today's body.
func compatWant(t *testing.T, edit func(map[string]any)) map[string]any {
	t.Helper()
	want := asJSON(t, []byte(compatBaseBody))
	if edit != nil {
		edit(want)
	}
	return want
}

// TestEncodeCompatFlagsWholeBody compares the WHOLE decoded body with an expected
// map for zero compat, each flag alone, and all flags. Only no_parallel_tools
// changes this wire's body (a tool_choice); strict_tools and max_tokens_field are
// documented no-ops here, so those cases equal zero compat.
func TestEncodeCompatFlagsWholeBody(t *testing.T) {
	noParallel := func(m map[string]any) {
		m["tool_choice"] = map[string]any{"type": "auto", "disable_parallel_tool_use": true}
	}
	cases := []struct {
		name   string
		compat provider.Compat
		edit   func(map[string]any)
	}{
		{"zero compat", provider.Compat{}, nil},
		{"no_parallel_tools", provider.Compat{NoParallelTools: true}, noParallel},
		{"strict_tools is a no-op", provider.Compat{StrictTools: true}, nil},
		{"max_tokens_field is a no-op", provider.Compat{MaxTokensField: "max_completion_tokens"}, nil},
		{"max_tokens_field max_tokens", provider.Compat{MaxTokensField: "max_tokens"}, nil},
		{"all flags", provider.Compat{NoParallelTools: true, StrictTools: true, MaxTokensField: "max_completion_tokens"}, noParallel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := encode(t, compatRequest(tc.compat, true), EncodeOptions{})
			if want := compatWant(t, tc.edit); !reflect.DeepEqual(got, want) {
				t.Fatalf("body mismatch\n got: %v\nwant: %v", got, want)
			}
		})
	}
}

// TestEncodeCompatNoToolsChangesNothing: with no tools, no_parallel_tools and
// strict_tools leave the body as zero compat builds it (and no tool_choice is
// sent, which the API refuses without tools).
func TestEncodeCompatNoToolsChangesNothing(t *testing.T) {
	zero := encode(t, compatRequest(provider.Compat{}, false), EncodeOptions{})
	if _, ok := zero["tools"]; ok {
		t.Fatalf("positive control: tools present in a no-tools request: %v", zero)
	}
	for name, c := range map[string]provider.Compat{
		"no_parallel_tools": {NoParallelTools: true},
		"strict_tools":      {StrictTools: true},
		"all flags":         {NoParallelTools: true, StrictTools: true, MaxTokensField: "max_completion_tokens"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := encode(t, compatRequest(c, false), EncodeOptions{}); !reflect.DeepEqual(got, zero) {
				t.Fatalf("body differs from zero compat\n got: %v\nwant: %v", got, zero)
			}
		})
	}
}
