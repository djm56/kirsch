package tui

import (
	"strings"
	"testing"
)

// flatten collapses whitespace and line breaks so tests can assert on phrases
// that may have been wrapped across rows.
func flatten(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// TestStatusCommandRendersAllFields verifies /status builds a notice containing
// endpoint, base_url host, key source, proxy host, context file/size, branch,
// and the shared ADR 0008 data-flow notice, which /status shows because
// ShowDataFlowNotice is set (it is the positive control for the omission test).
func TestStatusCommandRendersAllFields(t *testing.T) {
	m := New(Options{
		Version: "0.1.0",
		Caps:    Caps{Colour: false, Unicode: true},
		Status:  Status{Model: "claude-sonnet-5-5", Tokens: 42},
	})
	m.StatusInfo = func() StatusInfoMsg {
		return StatusInfoMsg{
			Endpoint:           "opencode",
			BaseURLHost:        "opencode.ai",
			KeySource:          "KIRSCH_OPENCODE_API_KEY",
			ProxyHost:          "proxy.example",
			ContextFile:        "ctx.md",
			ContextSize:        123,
			ShowDataFlowNotice: true,
		}
	}

	out, _ := m.runSlash("status", "", Layout{TermW: 120, ContentW: 116, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
	mm := out.(Model)
	text := flatten(strings.Join(mm.plainLines, "\n"))

	want := []string{
		"model claude-sonnet-5-5",
		"endpoint opencode",
		"base_url opencode.ai",
		"key source KIRSCH_OPENCODE_API_KEY",
		"proxy proxy.example",
		"context ctx.md 123 bytes",
		"branch main",
		DataFlowNotice,
	}
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("/status output missing %q\n%s", w, text)
		}
	}
}

// TestStatusCommandOmitsProxyWhenAbsent verifies /status does not mention a
// proxy when no proxy host is reported.
func TestStatusCommandOmitsProxyWhenAbsent(t *testing.T) {
	m := New(Options{
		Version: "0.1.0",
		Caps:    Caps{Colour: false, Unicode: true},
		Status:  Status{Model: "claude-sonnet-5-5"},
	})
	m.StatusInfo = func() StatusInfoMsg {
		return StatusInfoMsg{
			Endpoint:    "anthropic",
			BaseURLHost: "api.anthropic.com",
			KeySource:   "ANTHROPIC_API_KEY",
		}
	}

	out, _ := m.runSlash("status", "", Layout{TermW: 120, ContentW: 116, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
	mm := out.(Model)
	text := flatten(strings.Join(mm.plainLines, "\n"))

	if strings.Contains(text, "proxy") {
		t.Errorf("/status output mentions proxy when none is configured\n%s", text)
	}
}

// TestStatusCommandOmitsDataFlowNoticeWhenFlagClear: entry point runSlash
// "status" over a stubbed StatusInfo. /status omits the ADR 0008 notice when
// ShowDataFlowNotice is clear; the endpoint name is not what decides it, since
// internal/app sets the flag for a usable opencode compact endpoint under any
// main. TestStatusCommandRendersAllFields is the positive control: the same
// path with the flag set shows the notice.
func TestStatusCommandOmitsDataFlowNoticeWhenFlagClear(t *testing.T) {
	m := New(Options{
		Version: "0.1.0",
		Caps:    Caps{Colour: false, Unicode: true},
		Status:  Status{Model: "claude-sonnet-5-5"},
	})
	m.StatusInfo = func() StatusInfoMsg {
		return StatusInfoMsg{
			Endpoint:    "anthropic",
			BaseURLHost: "api.anthropic.com",
			KeySource:   "ANTHROPIC_API_KEY",
		}
	}

	out, _ := m.runSlash("status", "", Layout{TermW: 120, ContentW: 116, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
	mm := out.(Model)
	text := flatten(strings.Join(mm.plainLines, "\n"))

	if strings.Contains(text, DataFlowNotice) {
		t.Errorf("/status output contains data-flow notice with ShowDataFlowNotice clear\n%s", text)
	}
}

// TestStatusCommandShowsCleanContextWhenNoneLoaded verifies /status renders the
// "context none" state when no project context file was chosen.
func TestStatusCommandShowsCleanContextWhenNoneLoaded(t *testing.T) {
	m := New(Options{
		Version: "0.1.0",
		Caps:    Caps{Colour: false, Unicode: true},
		Status:  Status{Model: "claude-sonnet-5-5"},
	})
	m.StatusInfo = func() StatusInfoMsg {
		return StatusInfoMsg{
			Endpoint:    "opencode",
			BaseURLHost: "opencode.ai",
			KeySource:   "KIRSCH_OPENCODE_API_KEY",
		}
	}

	out, _ := m.runSlash("status", "", Layout{TermW: 120, ContentW: 116, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
	mm := out.(Model)
	text := flatten(strings.Join(mm.plainLines, "\n"))

	if !strings.Contains(text, "context none") {
		t.Errorf("/status output missing 'context none'\n%s", text)
	}
}

// TestStatusWarningRendersWithGlyph verifies that StatusWarningMsg places a
// warning in the status bar and renders it with the warning glyph.
func TestStatusWarningRendersWithGlyph(t *testing.T) {
	m := New(Options{
		Version: "0.1.0",
		Caps:    Caps{Colour: false, Unicode: true},
		Status:  Status{Model: "claude-sonnet-5-5"},
	})

	// Send a StatusWarningMsg.
	result, _ := m.Update(StatusWarningMsg{Text: "another Kirsch is running here"})
	m = result.(Model)

	// Verify the warning is in the status.Warnings list.
	if len(m.status.Warnings) != 1 {
		t.Fatalf("expected 1 warning, got %d", len(m.status.Warnings))
	}
	if m.status.Warnings[0] != "another Kirsch is running here" {
		t.Errorf("warning text mismatch: got %q", m.status.Warnings[0])
	}

	// Render the status row and verify it contains the warning with the glyph.
	statusRow := m.statusRow(Layout{TermW: 120, ContentW: 116, Pad: 2})

	// The glyph.Warn should be rendered before the warning text.
	// In Unicode mode, the warn glyph is "⚠".
	warnGlyph := "⚠"
	expectedText := warnGlyph + " another Kirsch is running here"

	if !strings.Contains(statusRow, expectedText) {
		t.Errorf("status row missing expected text %q.\nGot: %q", expectedText, statusRow)
	}
}

// TestStatusCommandRendersBudgetLine: entry point runSlash("status"). The budget
// line is drawn as "budget <text>" with the app's wording unchanged, for each
// wording the app produces, and is left out when the field is empty.
func TestStatusCommandRendersBudgetLine(t *testing.T) {
	for _, tc := range []struct {
		budget string
		want   string
	}{
		{"$1.20 of $5.00", "budget $1.20 of $5.00"},
		{"$5.00 cap not applied — flat-rate endpoint", "budget $5.00 cap not applied — flat-rate endpoint"},
		{"$5.00 cap not applied — cost unknown", "budget $5.00 cap not applied — cost unknown"},
		{"none", "budget none"},
	} {
		m := New(Options{
			Version: "0.1.0",
			Caps:    Caps{Colour: false, Unicode: true},
			Status:  Status{Model: "claude-sonnet-5-5"},
		})
		budget := tc.budget
		m.StatusInfo = func() StatusInfoMsg {
			return StatusInfoMsg{Endpoint: "anthropic", Budget: budget, CompactionPercent: -1}
		}
		out, _ := m.runSlash("status", "", Layout{TermW: 160, ContentW: 156, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
		text := flatten(strings.Join(out.(Model).plainLines, "\n"))
		if !strings.Contains(text, tc.want) {
			t.Errorf("/status output lacks %q:\n%s", tc.want, text)
		}
	}

	// Omission check: with the field empty no budget segment appears. The rows
	// above show the segment when the field is set, and the endpoint check below
	// shows the line itself was rendered.
	m := New(Options{Version: "0.1.0", Caps: Caps{Colour: false, Unicode: true}, Status: Status{Model: "claude-sonnet-5-5"}})
	m.StatusInfo = func() StatusInfoMsg { return StatusInfoMsg{Endpoint: "anthropic", CompactionPercent: -1} }
	out, _ := m.runSlash("status", "", Layout{TermW: 160, ContentW: 156, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
	text := flatten(strings.Join(out.(Model).plainLines, "\n"))
	if strings.Contains(text, "budget") {
		t.Errorf("/status output has a budget segment for an empty field:\n%s", text)
	}
	if !strings.Contains(text, "endpoint anthropic") {
		t.Errorf("/status output lacks the endpoint segment, so the omission check proves nothing:\n%s", text)
	}
}

// TestStatusCommandRendersCacheWasteLine (m7-d8): entry point runSlash("status").
// The cache waste part is drawn as "cache waste <text>" with the app's wording
// unchanged, in dollars and in tokens, and is left out when the field is empty.
func TestStatusCommandRendersCacheWasteLine(t *testing.T) {
	render := func(waste string) string {
		m := New(Options{Version: "0.1.0", Caps: Caps{Colour: false, Unicode: true}, Status: Status{Model: "claude-sonnet-5-5"}})
		m.StatusInfo = func() StatusInfoMsg {
			return StatusInfoMsg{Endpoint: "anthropic", CacheWaste: waste, CompactionPercent: -1}
		}
		out, _ := m.runSlash("status", "", Layout{TermW: 160, ContentW: 156, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
		return flatten(strings.Join(out.(Model).plainLines, "\n"))
	}
	for _, tc := range []struct{ waste, want string }{
		{"$1.80 (2 turns)", "cache waste $1.80 (2 turns)"},
		{"400 tokens (1 turn)", "cache waste 400 tokens (1 turn)"},
	} {
		if text := render(tc.waste); !strings.Contains(text, tc.want) {
			t.Errorf("/status output lacks %q:\n%s", tc.want, text)
		}
	}

	// Omission check: the rows above show the part when the field is set, and
	// the endpoint check shows the line itself was rendered.
	text := render("")
	if strings.Contains(text, "cache waste") {
		t.Errorf("/status output has a cache waste part for an empty field:\n%s", text)
	}
	if !strings.Contains(text, "endpoint anthropic") {
		t.Errorf("/status output lacks the endpoint segment, so the omission check proves nothing:\n%s", text)
	}
}

// TestStatusCommandNamesCompactEndpoint (amendment 109 (8)): entry point
// Model.runSlash("status"). The compact part reads "compact <endpoint>/<model>"
// when the endpoint is usable and "compact <name> not usable; main used" when
// it is not. The controls are the part's absence when the app names no compact
// endpoint, and the other form's text absent from each case.
func TestStatusCommandNamesCompactEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name    string
		info    StatusInfoMsg
		want    string
		notWant string
	}{
		{
			"usable",
			StatusInfoMsg{Endpoint: "anthropic", CompactEndpoint: "opencode", CompactModel: "minimax-m3"},
			"compact opencode/minimax-m3", "not usable",
		},
		{
			"not usable",
			StatusInfoMsg{Endpoint: "anthropic", CompactEndpoint: "cmp", CompactUnusable: true},
			"compact cmp not usable; main used", "compact cmp/",
		},
		{"no compact endpoint named", StatusInfoMsg{Endpoint: "anthropic"}, "endpoint anthropic", "compact "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(Options{
				Version: "0.1.0",
				Caps:    Caps{Colour: false, Unicode: true},
				Status:  Status{Model: "claude-sonnet-5-5"},
			})
			info := tc.info
			m.StatusInfo = func() StatusInfoMsg { return info }

			out, _ := m.runSlash("status", "", Layout{TermW: 160, ContentW: 156, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
			text := flatten(strings.Join(out.(Model).plainLines, "\n"))

			if !strings.Contains(text, tc.want) {
				t.Errorf("/status output lacks %q:\n%s", tc.want, text)
			}
			if strings.Contains(text, tc.notWant) {
				t.Errorf("/status output contains %q:\n%s", tc.notWant, text)
			}
		})
	}
}
