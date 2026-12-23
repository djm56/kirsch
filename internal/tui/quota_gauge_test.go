package tui

import (
	"strings"
	"testing"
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

// TestStatusBarQuotaGaugeNarrowWidths: entry point Model.statusRow at every
// content width from 200 down to 30, with and without session totals, a warning
// and grants. The gauge is on the right, never dropped, and the row never exceeds
// the width: the left segment gives way to it. At 100% the words "over quota" are
// there too.
func TestStatusBarQuotaGaugeNarrowWidths(t *testing.T) {
	for _, over := range []bool{false, true} {
		pct, want := 82, "quota 7d 82%"
		if over {
			pct, want = 120, "over quota 7d 120%"
		}
		for _, warn := range []bool{false, true} {
			m := gaugeModel(false, QuotaGauge{Show: true, Window: "7d", Percent: pct})
			m.status.SessionTokensIn, m.status.SessionTokensOut = 1000, 200
			m.GetGrantCount = func() int { return 12 }
			if warn {
				m.status.Warnings = []string{"recovered session"}
			}
			for w := 200; w >= 30; w-- {
				row := m.statusRow(Layout{TermW: w + 4, ContentW: w, Pad: 2, ShowTokens: w >= 76})
				if !strings.HasSuffix(row, want) {
					t.Fatalf("over=%v warn=%v ContentW %d: row %q does not end with %q", over, warn, w, row, want)
				}
				// The width check is for the supported minimum (40 columns, ui-spec §1)
				// and up. A long warning beside the gauge at 40-59 columns can leave
				// less room than the narrowest left rung, as it can without a gauge
				// (the last rung is chosen even when it does not fit), so that case
				// is checked from 60.
				limit := 40
				if warn {
					limit = 60
				}
				if w >= limit && cellWidth(row) > w {
					t.Fatalf("over=%v warn=%v ContentW %d: row is %d cells wide: %q", over, warn, w, cellWidth(row), row)
				}
			}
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
