package openaichat

import (
	"reflect"
	"testing"

	"github.com/djm56/kirsch/internal/provider"
)

// compatBaseBody is the whole body expected for compatRequest with zero compat:
// today's request, which every compat case below is compared against.
const compatBaseBody = `{
	"model":"m","max_tokens":100,"stream":true,"stream_options":{"include_usage":true},
	"messages":[{"role":"system","content":"be brief"},{"role":"user","content":"hi"}],
	"tools":[{"type":"function","function":{"name":"read_file","description":"Read a file from the repository",
		"parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}}]
}`

// compatRequest is one request with tools, a system block and MaxTokens > 0.
// withTools false drops the tools.
func compatRequest(c provider.Compat, withTools bool) provider.Request {
	req := provider.Request{
		Model: "m", MaxTokens: 100, Compat: c,
		System:   []provider.SystemBlock{{Text: "be brief"}},
		Messages: []provider.Message{uText("hi")},
	}
	if withTools {
		req.Tools = []provider.ToolDef{readTool()}
	}
	return req
}

// compatWant decodes compatBaseBody and applies edit, so each case states only
// its difference from today's body.
func compatWant(t *testing.T, edit func(map[string]any)) map[string]any {
	t.Helper()
	want := parseJSON(t, []byte(compatBaseBody)).(map[string]any)
	if edit != nil {
		edit(want)
	}
	return want
}

// TestEncodeCompatFlagsWholeBody compares the WHOLE decoded body with an expected
// map for zero compat, each flag alone, and all flags.
func TestEncodeCompatFlagsWholeBody(t *testing.T) {
	noParallel := func(m map[string]any) { m["parallel_tool_calls"] = false }
	strict := func(m map[string]any) {
		fn := m["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)
		fn["strict"] = true
	}
	// The limit moves to max_completion_tokens; max_tokens must be gone.
	completion := func(m map[string]any) {
		delete(m, "max_tokens")
		m["max_completion_tokens"] = float64(100)
	}
	cases := []struct {
		name   string
		compat provider.Compat
		edit   func(map[string]any)
	}{
		{"zero compat", provider.Compat{}, nil},
		{"no_parallel_tools", provider.Compat{NoParallelTools: true}, noParallel},
		{"strict_tools", provider.Compat{StrictTools: true}, strict},
		{"max_completion_tokens", provider.Compat{MaxTokensField: "max_completion_tokens"}, completion},
		{"max_tokens_field max_tokens", provider.Compat{MaxTokensField: "max_tokens"}, nil},
		{"between_tools is not read here", provider.Compat{BetweenTools: true}, nil},
		{
			"all flags",
			provider.Compat{NoParallelTools: true, StrictTools: true, MaxTokensField: "max_completion_tokens"},
			func(m map[string]any) { noParallel(m); strict(m); completion(m) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := bodyMap(t, compatRequest(tc.compat, true))
			if want := compatWant(t, tc.edit); !reflect.DeepEqual(got, want) {
				t.Fatalf("body mismatch\n got: %v\nwant: %v", got, want)
			}
		})
	}
}

// TestEncodeCompatNoToolsChangesNothing: with no tools, no_parallel_tools and
// strict_tools leave the body as zero compat builds it.
func TestEncodeCompatNoToolsChangesNothing(t *testing.T) {
	zero := bodyMap(t, compatRequest(provider.Compat{}, false))
	if _, ok := zero["tools"]; ok {
		t.Fatalf("positive control: tools present in a no-tools request: %v", zero)
	}
	for name, c := range map[string]provider.Compat{
		"no_parallel_tools": {NoParallelTools: true},
		"strict_tools":      {StrictTools: true},
		"both":              {NoParallelTools: true, StrictTools: true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := bodyMap(t, compatRequest(c, false)); !reflect.DeepEqual(got, zero) {
				t.Fatalf("body differs from zero compat\n got: %v\nwant: %v", got, zero)
			}
		})
	}
}

// TestEncodeCompatMaxTokensNotWrittenAtZero: max_tokens_field changes the name
// of the limit, not whether it is written, so MaxTokens 0 writes neither field.
func TestEncodeCompatMaxTokensNotWrittenAtZero(t *testing.T) {
	req := compatRequest(provider.Compat{MaxTokensField: "max_completion_tokens"}, false)
	req.MaxTokens = 0
	got := bodyMap(t, req)
	for _, key := range []string{"max_tokens", "max_completion_tokens"} {
		if v, ok := got[key]; ok {
			t.Fatalf("%s present with MaxTokens 0: %v", key, v)
		}
	}
}
