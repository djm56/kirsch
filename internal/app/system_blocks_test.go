package app

import (
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/provider"
)

// TestBuildRequestSendsTwoSystemBlocks (m7-d7): buildRequest turns the static
// text and the dynamic text of an agent.Request into two provider system blocks,
// static first. With prompt caching on both carry Cache; with it off neither
// does. An empty text is never sent as a block.
func TestBuildRequestSendsTwoSystemBlocks(t *testing.T) {
	req := oneTurn()
	req.System = "STATIC"
	req.SystemDynamic = "DYNAMIC"

	for _, caching := range []bool{true, false} {
		got := buildRequest(req, "m", model.Compat{}, caching, provider.ThinkingOff).System
		want := []provider.SystemBlock{
			{Text: "STATIC", Cache: caching},
			{Text: "DYNAMIC", Cache: caching},
		}
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
			t.Errorf("caching=%v: System = %+v, want %+v", caching, got, want)
		}
	}

	// An empty block is dropped, whichever one it is, and never sent empty.
	for name, tc := range map[string]struct{ static, dynamic, want string }{
		"no dynamic": {"STATIC", "", "STATIC"},
		"no static":  {"", "DYNAMIC", "DYNAMIC"},
	} {
		r := oneTurn()
		r.System, r.SystemDynamic = tc.static, tc.dynamic
		got := buildRequest(r, "m", model.Compat{}, true, provider.ThinkingOff).System
		if len(got) != 1 || got[0].Text != tc.want || !got[0].Cache {
			t.Errorf("%s: System = %+v, want one cached block %q", name, got, tc.want)
		}
	}
	none := buildRequest(oneTurn(), "m", model.Compat{}, true, provider.ThinkingOff).System
	if len(none) != 0 {
		t.Errorf("no system text: System = %+v, want no blocks", none)
	}
}

// TestProfileSwitchChangesOnlyTheDynamicBlock (m7-d7): the agent profile's
// section is part of the dynamic block, so a switch of profile leaves the static
// block byte-identical and changes only the dynamic one.
func TestProfileSwitchChangesOnlyTheDynamicBlock(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 3, map[string]string{
		"alpha": profileFile("ALPHA-OVERLAY", "description: a"),
	})
	e.StartSession(agentKeys)

	e.ask("one")
	before := e.lastRequest().System
	if len(before) != 2 {
		t.Fatalf("before the switch: %d system blocks, want 2", len(before))
	}

	agentMustSet(t, e.App, "alpha")
	e.ask("two")
	after := e.lastRequest().System
	if len(after) != 2 {
		t.Fatalf("after the switch: %d system blocks, want 2", len(after))
	}

	if before[0] != after[0] {
		t.Errorf("static block changed on a profile switch:\nbefore: %+v\nafter:  %+v", before[0], after[0])
	}
	if before[1].Text == after[1].Text {
		t.Error("dynamic block did not change on a profile switch")
	}
	if !strings.Contains(after[1].Text, "ALPHA-OVERLAY") || strings.Contains(after[0].Text, "ALPHA-OVERLAY") {
		t.Errorf("the overlay is not only in the dynamic block: static %q, dynamic tail %q", after[0].Text, tail(after[1].Text, 80))
	}
}

// TestEstimateRequestCountsBothBlocks (m7-d7): the token estimate of a request
// reads the static and the dynamic block, so it is larger than the estimate of
// either alone.
func TestEstimateRequestCountsBothBlocks(t *testing.T) {
	e, _ := newAgentEnv(t, agentConfig(), 1, nil)
	e.StartSession(agentKeys)

	static, dynamic := e.promptBlocks()
	if static == "" || dynamic == "" {
		t.Fatalf("control: a block is empty (static %d bytes, dynamic %d bytes)", len(static), len(dynamic))
	}
	conv := &agent.Conversation{}
	both := e.estimateRequest("", conv, emptyTools{})
	if only := estimateTokens(static, "", conv, emptyTools{}); both <= only {
		t.Errorf("estimate %d does not exceed the static block's alone, %d", both, only)
	}
	if only := estimateTokens(dynamic, "", conv, emptyTools{}); both <= only {
		t.Errorf("estimate %d does not exceed the dynamic block's alone, %d", both, only)
	}
	if want := estimateTokens(static+"\n\n"+dynamic, "", conv, emptyTools{}); both != want {
		t.Errorf("estimate = %d, want %d (both blocks)", both, want)
	}
}
