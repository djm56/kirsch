package tui

import (
	"strings"
	"testing"
)

// statusEndpointModel builds a model whose status names an endpoint.
func statusEndpointModel() Model {
	return New(Options{
		Version: fixtureVersion,
		Caps:    Caps{Colour: false, Unicode: true},
		Status:  Status{Endpoint: "anthropic", Model: "claude-sonnet-5-5"},
	})
}

// TestStatusRowShowsEndpointAndModel: entry point Model.statusRow. The wide row
// reads "anthropic/claude-sonnet-5-5"; with no endpoint in Status the same row
// holds the bare model and no "/" (control: the model is drawn either way).
func TestStatusRowShowsEndpointAndModel(t *testing.T) {
	lay := Layout{TermW: 120, ContentW: 116, Pad: 2}

	row := statusEndpointModel().statusRow(lay)
	if !strings.Contains(row, "anthropic/claude-sonnet-5-5") {
		t.Errorf("status row lacks endpoint/model: %q", row)
	}

	bare := New(Options{Version: fixtureVersion, Caps: Caps{Colour: false, Unicode: true}, Status: Status{Model: "claude-sonnet-5-5"}})
	row = bare.statusRow(lay)
	if !strings.Contains(row, "claude-sonnet-5-5") || strings.Contains(row, "/") {
		t.Errorf("status row with no endpoint should hold the bare model: %q", row)
	}
}

// TestStatusRowLadderKeepsFamilyAtNarrowWidth: entry point Model.statusRow. At
// ContentW 20 the family rung, the family plus the state ("sonnet-5-5 ·
// idle"), fits and every rung that carries the endpoint/model label is wider,
// so the row is the family rung chosen by the width check, not the ladder's
// last-candidate fallback. The assertions are that the endpoint and the full
// model are absent, the family is present, and the row is no wider than
// ContentW. A wide row on the same model holds the full label (control).
func TestStatusRowLadderKeepsFamilyAtNarrowWidth(t *testing.T) {
	m := statusEndpointModel()
	lay := Layout{TermW: 24, ContentW: 20, Pad: 2}
	row := m.statusRow(lay)
	if strings.Contains(row, "anthropic") || strings.Contains(row, "claude-sonnet") {
		t.Errorf("narrow row should be on the family rung: %q", row)
	}
	if !strings.Contains(row, "sonnet-5-5") {
		t.Errorf("narrow row lacks the family: %q", row)
	}
	if w := cellWidth(row); w > lay.ContentW {
		t.Errorf("row is %d cells wide in ContentW %d: it fell back instead of fitting: %q", w, lay.ContentW, row)
	}
	wide := m.statusRow(Layout{TermW: 120, ContentW: 116, Pad: 2})
	if !strings.Contains(wide, "anthropic/claude-sonnet-5-5") {
		t.Errorf("control: wide row lacks the full label: %q", wide)
	}
}

// TestModelChangedMsgUpdatesTheStatusBar: entry point Model.Update with a
// ModelChangedMsg. Endpoint, model, family and window follow the message, and
// a pending estimate is cleared.
func TestModelChangedMsgUpdatesTheStatusBar(t *testing.T) {
	m := statusEndpointModel()
	m.status.EstimatedTokens = 500
	next, _ := m.Update(ModelChangedMsg{Endpoint: "opencode", Model: "minimax-m3", ContextWindow: 200000})
	got := next.(Model).status
	if got.Endpoint != "opencode" || got.Model != "minimax-m3" || got.Family != "m3" ||
		got.ContextWindow != 200000 || got.EstimatedTokens != 0 {
		t.Errorf("status after ModelChangedMsg = %+v", got)
	}
	row := next.(Model).statusRow(Layout{TermW: 120, ContentW: 116, Pad: 2})
	if !strings.Contains(row, "opencode/minimax-m3") {
		t.Errorf("status row after ModelChangedMsg: %q", row)
	}
}
