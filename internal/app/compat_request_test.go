package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/provider/anthropic"
	"github.com/djm56/kirsch/internal/provider/openaichat"
)

// compatRows is a user catalog with two rows that carry different compat, for
// the main and the fallback model, so a request that took the wrong row's flags
// would differ from the right one.
const compatRows = `
[[model]]
id = "main-model"
context_window = 100000
max_output = 4096
pricing = "unknown"
[model.compat]
between_tools = true
no_parallel_tools = true

[[model]]
id = "fb-model"
context_window = 100000
max_output = 4096
pricing = "unknown"
[model.compat]
strict_tools = true
max_tokens_field = "max_completion_tokens"
`

// oneTurn is the smallest request the encoder accepts.
func oneTurn() agent.Request {
	return agent.Request{
		MaxTokens: 100,
		Messages:  []agent.Message{{Role: agent.RoleUser, Content: []agent.Block{{Kind: agent.BlockText, Text: "hi"}}}},
	}
}

// TestBuildRequestCarriesCompat checks buildRequest copies every compat field
// onto the neutral request, and that the zero value stays zero.
func TestBuildRequestCarriesCompat(t *testing.T) {
	c := model.Compat{BetweenTools: true, NoParallelTools: true, StrictTools: true, MaxTokensField: "max_completion_tokens"}
	got := buildRequest(oneTurn(), "m", c, false, provider.ThinkingOff).Compat
	want := provider.Compat{BetweenTools: true, NoParallelTools: true, StrictTools: true, MaxTokensField: "max_completion_tokens"}
	if got != want {
		t.Errorf("Compat = %+v, want %+v", got, want)
	}
	if z := buildRequest(oneTurn(), "m", model.Compat{}, false, provider.ThinkingOff).Compat; z != (provider.Compat{}) {
		t.Errorf("zero compat became %+v", z)
	}
}

// TestStreamCarriesCatalogCompat sends one request to the main endpoint and,
// after main fails, one to the fallback, and checks each carries the compat of
// the catalog row for the model it was sent to.
func TestStreamCarriesCatalogCompat(t *testing.T) {
	main := &scriptProvider{err: errors.New("boom")}
	fb := &scriptProvider{events: []provider.StreamEvent{evText("ok"), evDone()}}
	pm := &providerModel{
		p: main, endpoint: "main", model: "main-model", catalog: userCatalog(t, compatRows),
		fallback: &fallbackTarget{endpoint: "fb", p: fb, model: "fb-model"},
	}
	if err := pm.Stream(context.Background(), oneTurn(), func(agent.Event) {}); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if len(main.reqs) != 1 || len(fb.reqs) != 1 {
		t.Fatalf("main got %d requests, fallback %d, want 1 and 1", len(main.reqs), len(fb.reqs))
	}
	if want := (provider.Compat{BetweenTools: true, NoParallelTools: true}); main.reqs[0].Compat != want {
		t.Errorf("main Compat = %+v, want %+v", main.reqs[0].Compat, want)
	}
	if want := (provider.Compat{StrictTools: true, MaxTokensField: "max_completion_tokens"}); fb.reqs[0].Compat != want {
		t.Errorf("fallback Compat = %+v, want %+v", fb.reqs[0].Compat, want)
	}
}

// TestStreamUnknownModelCarriesZeroCompat checks a model the catalog does not
// know, on the main and the fallback path, gets the zero Compat.
func TestStreamUnknownModelCarriesZeroCompat(t *testing.T) {
	main := &scriptProvider{err: errors.New("boom")}
	fb := &scriptProvider{events: []provider.StreamEvent{evText("ok"), evDone()}}
	pm := &providerModel{
		p: main, endpoint: "main", model: "not-in-catalog", catalog: userCatalog(t, compatRows),
		fallback: &fallbackTarget{endpoint: "fb", p: fb, model: "also-not-in-catalog"},
	}
	if err := pm.Stream(context.Background(), oneTurn(), func(agent.Event) {}); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if len(main.reqs) != 1 || len(fb.reqs) != 1 {
		t.Fatalf("main got %d requests, fallback %d, want 1 and 1", len(main.reqs), len(fb.reqs))
	}
	if main.reqs[0].Compat != (provider.Compat{}) || fb.reqs[0].Compat != (provider.Compat{}) {
		t.Errorf("Compat = %+v (main), %+v (fallback), want zero", main.reqs[0].Compat, fb.reqs[0].Compat)
	}
}

// encodedThinking returns the thinking and output_config fields, as compact JSON
// ("" when absent), of the body the anthropic encoder makes for the request pm
// sends with an agent request at pm's thinking level.
func encodedThinking(t *testing.T, pm *providerModel) (thinking, outputConfig string) {
	t.Helper()
	sp := &scriptProvider{events: []provider.StreamEvent{evDone()}}
	pm.p = sp
	if err := pm.Stream(context.Background(), oneTurn(), func(agent.Event) {}); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if len(sp.reqs) != 1 {
		t.Fatalf("provider got %d requests, want 1", len(sp.reqs))
	}
	body, err := anthropic.EncodeRequest(sp.reqs[0], anthropic.EncodeOptions{})
	if err != nil {
		t.Fatalf("EncodeRequest: %v", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	return string(top["thinking"]), string(top["output_config"])
}

// TestAppRequestBytesUnchanged is the key compat test. For the three catalog ids
// and for one id outside them, at every thinking level, the thinking and
// output_config fields of the anthropic body, made through the app path (catalog
// lookup, buildRequest, EncodeRequest), are exactly what the hard-coded
// allow-list produced before compat existed. The three ids are written out, so
// the test fails if a catalog row loses between_tools = true.
func TestAppRequestBytesUnchanged(t *testing.T) {
	const (
		btT  = `{"type":"between_tools"}`
		btOC = `{"effort":"high"}`
	)
	adaptive := func(effort string) (string, string) {
		return `{"type":"adaptive"}`, `{"effort":"` + effort + `"}`
	}
	type want struct{ thinking, outputConfig string }
	levels := []struct {
		lvl    provider.ThinkingLevel
		effort string // low, medium and high are the same for every model
	}{
		{provider.ThinkingLow, "low"},
		{provider.ThinkingMedium, "medium"},
		{provider.ThinkingHigh, "high"},
	}
	models := []struct {
		id    string
		atOff want // "" fields mean absent
	}{
		{"claude-sonnet-5-5", want{btT, btOC}},
		{"claude-opus-5-5", want{btT, btOC}},
		{"claude-fable-5-1", want{btT, btOC}},
		{"claude-haiku-5-5", want{"", ""}}, // not in the catalog; opencode answers between_tools with a 400
	}
	for _, m := range models {
		t.Run(m.id+"/off", func(t *testing.T) {
			pm := &providerModel{model: m.id, thinking: provider.ThinkingOff}
			th, oc := encodedThinking(t, pm)
			if th != m.atOff.thinking || oc != m.atOff.outputConfig {
				t.Errorf("off: thinking = %q, output_config = %q, want %q and %q", th, oc, m.atOff.thinking, m.atOff.outputConfig)
			}
		})
		for _, l := range levels {
			t.Run(m.id+"/"+l.lvl.String(), func(t *testing.T) {
				wantT, wantOC := adaptive(l.effort)
				pm := &providerModel{model: m.id, thinking: l.lvl}
				th, oc := encodedThinking(t, pm)
				if th != wantT || oc != wantOC {
					t.Errorf("%s: thinking = %q, output_config = %q, want %q and %q", l.lvl, th, oc, wantT, wantOC)
				}
			})
		}
	}

	// A user row for claude-sonnet-5-5 without compat replaces the embedded row,
	// so at off it sends neither field: the opt-in is per row, not per id.
	t.Run("claude-sonnet-5-5/off/user row without compat", func(t *testing.T) {
		pm := &providerModel{model: "claude-sonnet-5-5", thinking: provider.ThinkingOff, catalog: userCatalog(t, overrideSonnet)}
		if th, oc := encodedThinking(t, pm); th != "" || oc != "" {
			t.Errorf("thinking = %q, output_config = %q, want both absent", th, oc)
		}
	})

	// A catalog-known row with no compat flag must give the bytes a request built
	// by hand with zero compat gives, in both encoders, with tools and a system
	// block, at every thinking level. This is the cross-check that the flags
	// added in m7-d5 (no_parallel_tools, strict_tools, max_tokens_field) leave
	// such a row alone.
	schema := json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)
	withTools := oneTurn()
	withTools.System = "be brief"
	withTools.Tools = []agent.ToolSpec{{Name: "read_file", Description: "Read a file", InputSchema: schema}}
	for _, id := range []string{"claude-haiku-4-5-20251001", "minimax-m3"} {
		if !model.Embedded().Lookup(id).Known {
			t.Fatalf("%s is not a catalog row; the subtest needs a known row", id)
		}
		if c := model.Embedded().Lookup(id).Compat; c != (model.Compat{}) {
			t.Fatalf("%s carries compat %+v; the subtest needs a row without any flag", id, c)
		}
		for _, lvl := range []provider.ThinkingLevel{provider.ThinkingOff, provider.ThinkingLow, provider.ThinkingMedium, provider.ThinkingHigh} {
			t.Run(id+"/"+lvl.String()+"/known row without flags", func(t *testing.T) {
				sp := &scriptProvider{events: []provider.StreamEvent{evDone()}}
				pm := &providerModel{p: sp, model: id, thinking: lvl}
				if err := pm.Stream(context.Background(), withTools, func(agent.Event) {}); err != nil {
					t.Fatalf("Stream: %v", err)
				}
				if len(sp.reqs) != 1 {
					t.Fatalf("provider got %d requests, want 1", len(sp.reqs))
				}
				// By hand: no catalog lookup, no Compat.
				hand := provider.Request{
					Model: id, MaxTokens: 100, Thinking: lvl,
					System:   []provider.SystemBlock{{Text: "be brief"}},
					Tools:    []provider.ToolDef{{Name: "read_file", Description: "Read a file", InputSchema: schema}},
					Messages: sp.reqs[0].Messages,
				}
				gotA, err := anthropic.EncodeRequest(sp.reqs[0], anthropic.EncodeOptions{})
				if err != nil {
					t.Fatalf("anthropic EncodeRequest: %v", err)
				}
				wantA, err := anthropic.EncodeRequest(hand, anthropic.EncodeOptions{})
				if err != nil {
					t.Fatalf("anthropic EncodeRequest (by hand): %v", err)
				}
				if !bytes.Equal(gotA, wantA) {
					t.Errorf("anthropic body differs\n got: %s\nwant: %s", gotA, wantA)
				}
				gotC, err := openaichat.EncodeRequest(sp.reqs[0])
				if err != nil {
					t.Fatalf("openaichat EncodeRequest: %v", err)
				}
				wantC, err := openaichat.EncodeRequest(hand)
				if err != nil {
					t.Fatalf("openaichat EncodeRequest (by hand): %v", err)
				}
				if !bytes.Equal(gotC, wantC) {
					t.Errorf("openai-chat body differs\n got: %s\nwant: %s", gotC, wantC)
				}
			})
		}
	}
}
