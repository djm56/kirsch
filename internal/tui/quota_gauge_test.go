package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// Tests for the m7-d9 quota gauge in the status bar and the quota part of /status.
//
// Entry points: Model.statusRow for the drawn text and styles, Model.Update for
// QuotaGaugeMsg and ModelChangedMsg, and Model.runSlash("status") for /status.

// gaugeModel is a model on the anthropic endpoint with gauge g and colour as given.
// With colour on, ASCII is not used, so the styles are real SGR sequences.
func gaugeModel(colour bool, g QuotaGauge) Model {
	return New(Options{
		Version: fixtureVersion,
		Caps:    Caps{Colour: colour, Unicode: true},
		Status:  Status{Endpoint: "anthropic", Model: "claude-sonnet-5-5", Quota: g},
	})
}

// TestStatusBarQuotaGaugeHiddenWithoutQuota: entry point Model.statusRow. A zero
// gauge, and a gauge with Show false but a figure set, draw nothing: the row is
// the same as one built with no Quota field.
func TestStatusBarQuotaGaugeHiddenWithoutQuota(t *testing.T) {
	lay := Layout{TermW: 120, ContentW: 116, Pad: 2}
	base := gaugeModel(false, QuotaGauge{}).statusRow(lay)
	for _, g := range []QuotaGauge{{}, {Window: "7d", Percent: 90}} {
		row := gaugeModel(false, g).statusRow(lay)
		if row != base || strings.Contains(row, "quota") {
			t.Errorf("gauge %+v: row = %q, want the unchanged %q", g, row, base)
		}
	}
}

// TestStatusBarQuotaGaugeText: entry point Model.statusRow with colour off. The
// gauge reads "quota <window> <percent>%" below 100% and "over quota <window>
// <percent>%" from 100%, so the state is in the text and not only the colour. It
// sits on the right of the row.
func TestStatusBarQuotaGaugeText(t *testing.T) {
	lay := Layout{TermW: 120, ContentW: 116, Pad: 2}
	for _, tc := range []struct {
		g    QuotaGauge
		want string
	}{
		{QuotaGauge{Show: true, Window: "7d", Percent: 0}, "quota 7d 0%"},
		{QuotaGauge{Show: true, Window: "7d", Percent: 82}, "quota 7d 82%"},
		{QuotaGauge{Show: true, Window: "5h", Percent: 99}, "quota 5h 99%"},
		{QuotaGauge{Show: true, Window: "month", Percent: 100}, "over quota month 100%"},
		{QuotaGauge{Show: true, Window: "7d", Percent: 112}, "over quota 7d 112%"},
		{QuotaGauge{Show: true, Window: "7d", Percent: 5000}, "over quota 7d 999%+"},
	} {
		row := gaugeModel(false, tc.g).statusRow(lay)
		if !strings.HasSuffix(row, tc.want) {
			t.Errorf("gauge %+v: row = %q, want it to end with %q", tc.g, row, tc.want)
		}
		if cellWidth(row) != lay.ContentW {
			t.Errorf("gauge %+v: row is %d cells, want %d", tc.g, cellWidth(row), lay.ContentW)
		}
	}
}

// TestStatusBarQuotaGaugeStyles: entry point Model.statusRow with colour on. The
// gauge is muted below 80%, the warning style at 80 and up to 99, and the error
// style from 100. The boundary values are the point: 79, 80, 99 and 100.
func TestStatusBarQuotaGaugeStyles(t *testing.T) {
	const (
		muted   = "\x1b[38;5;248m"
		warning = "\x1b[38;5;215m"
		errorSt = "\x1b[38;5;203m"
	)
	lay := Layout{TermW: 120, ContentW: 116, Pad: 2}
	for _, tc := range []struct {
		pct  int
		text string
		want string
	}{
		{0, "quota 7d 0%", muted},
		{79, "quota 7d 79%", muted},
		{80, "quota 7d 80%", warning},
		{99, "quota 7d 99%", warning},
		{100, "over quota 7d 100%", errorSt},
		{150, "over quota 7d 150%", errorSt},
	} {
		row := gaugeModel(true, QuotaGauge{Show: true, Window: "7d", Percent: tc.pct}).statusRow(lay)
		if !strings.Contains(row, tc.want+tc.text) {
			t.Errorf("percent %d: row = %q, want %q styled with %q", tc.pct, row, tc.text, tc.want)
		}
	}
}

// TestStatusBarQuotaGaugeNarrowWidths: entry point Model.View, the drawn frame
// after every row has been cut to the width, at every terminal width from 200 down
// to 30, with and without a 32-cell warning, session totals and grants, and with
// offline mode on and off. At 40 columns (the supported minimum, ui-spec §1) and
// up, the status row holds "idle", and with no warning it ends with the gauge
// whole, in its full text or its short form ("q 82%", "over 120%"). With a warning
// it always holds the warning glyph, and the gauge is whole or absent: the warning
// outranks the gauge. Below 40 the gauge is whole or absent, never cut. The row from
// statusRow is never wider than the bar from 40 columns up, which is what stops View
// cutting it. At 100% the words "over" are there too, so the state reads with colour
// off.
func TestStatusBarQuotaGaugeNarrowWidths(t *testing.T) {
	const warning = "wwwwwwwwwwwwwwwwwwwwwwwwwwwwwwww" // 32 cells
	for _, over := range []bool{false, true} {
		pct, full, short := 82, "quota 7d 82%", "q 82%"
		if over {
			pct, full, short = 120, "over quota 7d 120%", "over 120%"
		}
		for _, warn := range []bool{false, true} {
			for _, offline := range []bool{false, true} {
				for tw := 200; tw >= 30; tw-- {
					m := gaugeModel(false, QuotaGauge{Show: true, Window: "7d", Percent: pct})
					m.status.SessionTokensIn, m.status.SessionTokensOut = 1000, 200
					m.status.Offline = offline
					m.GetGrantCount = func() int { return 12 }
					if warn {
						m.status.Warnings = []string{warning}
					}
					m = drive(m, tea.WindowSizeMsg{Width: tw, Height: 24})
					name := fmt.Sprintf("over=%v warn=%v offline=%v TermW %d", over, warn, offline, tw)

					// The drawn status row: the last line of the frame with the state word.
					var row string
					for _, ln := range strings.Split(stripEscapes(m.View()), "\n") {
						if strings.Contains(ln, " idle") {
							row = strings.TrimRight(ln, " ")
						}
					}
					if row == "" {
						if tw >= 40 {
							t.Fatalf("%s: no status row in the frame", name)
						}
						continue
					}
					whole := strings.HasSuffix(row, full) || strings.HasSuffix(row, short)
					cutGauge := strings.Contains(row, "quota") || strings.Contains(row, "q ") || strings.Contains(row, "over")
					switch {
					case tw >= 40 && !warn && !whole:
						t.Fatalf("%s: drawn row %q does not end with %q or %q", name, row, full, short)
					case !whole && cutGauge:
						t.Fatalf("%s: drawn row %q has a cut gauge", name, row)
					}
					// A warning outranks the gauge: from 40 columns it is on the bar,
					// cut with the truncation mark when it must be, and the gauge is
					// whole or absent (the case above).
					if tw >= 40 && warn && !strings.Contains(row, m.gly.Warn) {
						t.Fatalf("%s: drawn row %q has lost the warning", name, row)
					}
					if tw >= 40 {
						lay := m.layout()
						if got := cellWidth(m.statusRow(lay)); got > lay.ContentW {
							t.Fatalf("%s: statusRow is %d cells, the bar is %d", name, got, lay.ContentW)
						}
					}
				}
			}
		}
	}
}

// TestStatusBarContextFigureYieldsWholeOrAbsent: entry point Model.View, the drawn
// frame, at every terminal width from 200 down to 40, with a context figure
// ("context 42% full") and the gauge, with and without a 32-cell warning. The
// context figure is not a warning: it is drawn whole or not at all, never cut, and
// it is the first thing to go when the row does not fit. The warning (when there is
// one) is always on the bar and the gauge is whole or absent, as in
// TestStatusBarQuotaGaugeNarrowWidths. At 200 columns everything fits, so the
// context figure is there, which shows the drop is not unconditional.
func TestStatusBarContextFigureYieldsWholeOrAbsent(t *testing.T) {
	const (
		warning = "wwwwwwwwwwwwwwwwwwwwwwwwwwwwwwww" // 32 cells
		context = "context 42% full"
		full    = "quota 7d 82%"
		short   = "q 82%"
	)
	for _, warn := range []bool{false, true} {
		for tw := 200; tw >= 40; tw-- {
			m := gaugeModel(false, QuotaGauge{Show: true, Window: "7d", Percent: 82})
			m.status.ContextWindow = outputReserve + 1000
			m.status.EstimatedTokens = 420
			if warn {
				m.status.Warnings = []string{warning}
			}
			m = drive(m, tea.WindowSizeMsg{Width: tw, Height: 24})
			name := fmt.Sprintf("warn=%v TermW %d", warn, tw)

			var row string
			for _, ln := range strings.Split(stripEscapes(m.View()), "\n") {
				if strings.Contains(ln, " idle") {
					row = strings.TrimRight(ln, " ")
				}
			}
			if row == "" {
				t.Fatalf("%s: no status row in the frame", name)
			}
			if strings.Contains(row, "context") && !strings.Contains(row, context) {
				t.Fatalf("%s: drawn row %q has a cut context figure", name, row)
			}
			if tw == 200 && !strings.Contains(row, context) {
				t.Fatalf("%s: drawn row %q lacks the context figure although everything fits", name, row)
			}
			whole := strings.HasSuffix(row, full) || strings.HasSuffix(row, short)
			if !whole && (strings.Contains(row, "quota") || strings.Contains(row, "q ")) {
				t.Fatalf("%s: drawn row %q has a cut gauge", name, row)
			}
			if warn && !strings.Contains(row, m.gly.Warn) {
				t.Fatalf("%s: drawn row %q has lost the warning", name, row)
			}
			if !warn && !whole {
				t.Fatalf("%s: drawn row %q does not end with the gauge, whole", name, row)
			}
			if lay := m.layout(); cellWidth(m.statusRow(lay)) > lay.ContentW {
				t.Fatalf("%s: statusRow is %d cells, the bar is %d", name, cellWidth(m.statusRow(lay)), lay.ContentW)
			}
		}
	}
}

// TestStatusBarContextFigureYieldsWholeOrAbsentWithoutQuota: entry point
// Model.View, the drawn frame, at every terminal width from 200 down to 40, with a
// context figure and NO quota gauge, with and without a 32-cell warning. The drop
// of the context figure applies to every narrow bar, not only one that shows a
// gauge (an operator decision; see ui-spec §2.3), so here too the figure is whole or
// absent, never cut, and the warning is on the bar when there is one. At 200 columns
// everything fits, so the figure is there.
func TestStatusBarContextFigureYieldsWholeOrAbsentWithoutQuota(t *testing.T) {
	const (
		warning = "wwwwwwwwwwwwwwwwwwwwwwwwwwwwwwww" // 32 cells
		context = "context 42% full"
	)
	for _, warn := range []bool{false, true} {
		for tw := 200; tw >= 40; tw-- {
			m := gaugeModel(false, QuotaGauge{})
			m.status.ContextWindow = outputReserve + 1000
			m.status.EstimatedTokens = 420
			if warn {
				m.status.Warnings = []string{warning}
			}
			m = drive(m, tea.WindowSizeMsg{Width: tw, Height: 24})
			name := fmt.Sprintf("warn=%v TermW %d", warn, tw)

			var row string
			for _, ln := range strings.Split(stripEscapes(m.View()), "\n") {
				if strings.Contains(ln, " idle") {
					row = strings.TrimRight(ln, " ")
				}
			}
			if row == "" {
				t.Fatalf("%s: no status row in the frame", name)
			}
			if strings.Contains(row, "context") && !strings.Contains(row, context) {
				t.Fatalf("%s: drawn row %q has a cut context figure", name, row)
			}
			if tw == 200 && !strings.Contains(row, context) {
				t.Fatalf("%s: drawn row %q lacks the context figure although everything fits", name, row)
			}
			if strings.Contains(row, "quota") {
				t.Fatalf("%s: drawn row %q has a gauge, want none", name, row)
			}
			if warn && !strings.Contains(row, m.gly.Warn) {
				t.Fatalf("%s: drawn row %q has lost the warning", name, row)
			}
		}
	}
}

// TestStatusBarQuotaGaugeWarningOutranksGauge: entry point Model.statusRow. At a
// width where the narrowest left rung plus a long warning plus the full gauge would
// be wider than the bar, the warning outranks the gauge: first the gauge takes its
// short form beside the whole warning, then the warning is cut with the truncation
// glyph beside the short gauge, and last, where even that leaves the warning under
// the glyph plus one cell, the gauge goes and the warning is cut to all the room.
// The warning is on the bar in every case, and the row is never wider than the bar.
func TestStatusBarQuotaGaugeWarningOutranksGauge(t *testing.T) {
	const warning = "wwwwwwwwwwwwwwwwwwwwwwwwwwwwwwww" // 32 cells
	for _, tc := range []struct {
		name          string
		contentW      int
		offline       bool
		wantGauge     string // "" for no gauge
		wantWholeWarn bool   // the warning is whole, with no truncation glyph
	}{
		{"short gauge, whole warning", 62, false, "q 82%", true},
		{"short gauge, cut warning", 50, false, "q 82%", false},
		{"no gauge, cut warning", 36, true, "", false},
	} {
		m := gaugeModel(false, QuotaGauge{Show: true, Window: "7d", Percent: 82})
		m.status.Warnings = []string{warning}
		m.status.Offline = tc.offline
		lay := Layout{TermW: tc.contentW + 4, ContentW: tc.contentW, Pad: 2}
		row := m.statusRow(lay)
		if cellWidth(row) > lay.ContentW {
			t.Errorf("%s: row is %d cells, the bar is %d: %q", tc.name, cellWidth(row), lay.ContentW, row)
		}
		if !strings.Contains(row, m.gly.Warn) {
			t.Errorf("%s: row %q has lost the warning", tc.name, row)
		}
		if tc.wantGauge != "" && !strings.HasSuffix(row, tc.wantGauge) {
			t.Errorf("%s: row %q does not end with %q", tc.name, row, tc.wantGauge)
		}
		if tc.wantGauge == "" && (strings.Contains(row, "q 8") || strings.Contains(row, "quota")) {
			t.Errorf("%s: row %q has a gauge, want none", tc.name, row)
		}
		if got := strings.Contains(row, m.gly.Trunc); got == tc.wantWholeWarn {
			t.Errorf("%s: row %q: truncation glyph present = %v, whole warning wanted = %v", tc.name, row, got, tc.wantWholeWarn)
		}
		if tc.wantWholeWarn && !strings.Contains(row, warning) {
			t.Errorf("%s: row %q lacks the whole warning", tc.name, row)
		}
	}
}

// TestStatusBarQuotaGaugeWithWarning: entry point Model.statusRow. A warning and
// the gauge both show, the warning first, and the gauge does not displace it.
func TestStatusBarQuotaGaugeWithWarning(t *testing.T) {
	m := gaugeModel(false, QuotaGauge{Show: true, Window: "5h", Percent: 85})
	m.status.Warnings = []string{"disk nearly full"}
	row := m.statusRow(Layout{TermW: 120, ContentW: 116, Pad: 2})
	wi, gi := strings.Index(row, "disk nearly full"), strings.Index(row, "quota 5h 85%")
	if wi < 0 || gi < 0 || wi > gi {
		t.Errorf("row %q: warning at %d, gauge at %d; want both, the warning first", row, wi, gi)
	}
}

// TestQuotaGaugeMsgAndModelChange: entry point Model.Update. A QuotaGaugeMsg sets
// the gauge, a second one replaces it, and a ModelChangedMsg clears it (the gauge
// is the old endpoint's); a QuotaGaugeMsg after that sets the new endpoint's.
func TestQuotaGaugeMsgAndModelChange(t *testing.T) {
	m := sizedModel(t, 120, 24, false)
	m.status.Model = "claude-sonnet-5-5"
	row := func() string { return stripEscapes(m.statusRow(m.layout())) }

	m = drive(m, QuotaGaugeMsg{Gauge: QuotaGauge{Show: true, Window: "7d", Percent: 40}})
	if got := row(); !strings.Contains(got, "quota 7d 40%") {
		t.Fatalf("after the first gauge: row = %q", got)
	}
	m = drive(m, QuotaGaugeMsg{Gauge: QuotaGauge{Show: true, Window: "5h", Percent: 85}})
	if got := row(); !strings.Contains(got, "quota 5h 85%") || strings.Contains(got, "7d") {
		t.Errorf("after the second gauge: row = %q, want it replaced", got)
	}
	m = drive(m, ModelChangedMsg{Endpoint: "other", Model: "other-model", ContextWindow: 1000})
	if got := row(); strings.Contains(got, "quota") {
		t.Errorf("after ModelChangedMsg: row = %q, want no gauge", got)
	}
	m = drive(m, QuotaGaugeMsg{Gauge: QuotaGauge{Show: true, Window: "month", Percent: 100}})
	if got := row(); !strings.Contains(got, "over quota month 100%") {
		t.Errorf("after the new endpoint's gauge: row = %q", got)
	}
	m = drive(m, QuotaGaugeMsg{})
	if got := row(); strings.Contains(got, "quota") {
		t.Errorf("after a hidden gauge: row = %q, want none", got)
	}
}

// TestQuotaGaugeSanitisesWindow: entry point Model.Update. The window is app text,
// so a control character in it is neutralised before it is drawn.
func TestQuotaGaugeSanitisesWindow(t *testing.T) {
	m := sizedModel(t, 120, 24, false)
	m = drive(m, QuotaGaugeMsg{Gauge: QuotaGauge{Show: true, Window: "7d\x1b[2J", Percent: 10}})
	if row := m.statusRow(m.layout()); strings.Contains(row, "\x1b") {
		t.Errorf("row carries an escape byte: %q", row)
	}
}

// TestStatusCommandRendersQuotaPart (m7-d9): entry point runSlash("status"). The
// quota part is drawn as "quota <text>" with the app's wording unchanged, "over
// quota" included, and is left out when the field is empty.
func TestStatusCommandRendersQuotaPart(t *testing.T) {
	render := func(quota string) string {
		m := New(Options{Version: "0.1.0", Caps: Caps{Colour: false, Unicode: true}, Status: Status{Model: "claude-sonnet-5-5"}})
		m.StatusInfo = func() StatusInfoMsg {
			return StatusInfoMsg{Endpoint: "anthropic", Quota: quota, CompactionPercent: -1}
		}
		out, _ := m.runSlash("status", "", Layout{TermW: 160, ContentW: 156, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
		return flatten(strings.Join(out.(Model).plainLines, "\n"))
	}
	for _, tc := range []struct{ quota, want string }{
		{"7d 2400 of 10000 tokens (24%)", "quota 7d 2400 of 10000 tokens (24%)"},
		{"5h 5 of 4 requests (125%) over quota; 7d 5 of 40 requests (12%)", "quota 5h 5 of 4 requests (125%) over quota; 7d 5 of 40 requests (12%)"},
	} {
		if text := render(tc.quota); !strings.Contains(text, tc.want) {
			t.Errorf("/status output lacks %q:\n%s", tc.want, text)
		}
	}

	// Omission check: the rows above show the part when the field is set, and the
	// endpoint check shows the line itself was rendered.
	text := render("")
	if strings.Contains(text, "quota") {
		t.Errorf("/status output has a quota part for an empty field:\n%s", text)
	}
	if !strings.Contains(text, "endpoint anthropic") {
		t.Errorf("/status output lacks the endpoint segment, so the omission check proves nothing:\n%s", text)
	}
}
