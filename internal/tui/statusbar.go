package tui

import (
	"fmt"
	"strings"
	"time"
)

// Status is the status bar's data. ui-spec §2.3.
type Status struct {
	Endpoint        string     // endpoint name, e.g. "anthropic"; the status bar shows "Endpoint/Model" when it is set
	Agent           string     // active agent profile's name; empty for none, and then the status bar shows no agent
	Patches         string     // patch level in force: "ask", "edits", "files" or "all"; the status bar shows it only when it is not "ask"
	Model           string     // e.g. "claude-sonnet-5-5"
	Family          string     // precomputed for the truncation ladder; derived from Model if empty
	Tokens          int        // last call's total tokens; shown only while no session totals exist (SessionTokens* all zero)
	EstimatedTokens int        // chars/4 estimate for the pending request; 0 when no turn is active
	ContextWindow   int        // model max context in tokens; 0 means unknown
	Warnings        []string   // persistent conditions, never transient errors
	Offline         bool       // offline mode is on; the status bar shows the word "offline" on every rung, after the patches
	Quota           QuotaGauge // the main endpoint's fullest quota; drawn on the right, after the warnings, whole, at every supported width (m7-d9)

	// Session totals from the status bar's perspective (wide layout).
	SessionTokensIn     int
	SessionTokensOut    int
	SessionTokensCacheR int // cache read
	SessionTokensCacheW int // cache write
	SessionCostUSD      float64
	SessionCostState    string // "unknown", "flat", "per_token"
}

// outputReserve is the headroom reserved for the model's response.
// plan §6.3.
const outputReserve = 4096

// statusRow renders exactly one line.
//
// The truncation ladder follows ui-spec §2.3: token count → grants → model
// family → bare spinner. The token count itself narrows before it goes:
//
//	wide layout, session totals present:
//	  1. model, state, "in X out Y cache R/W", cost, grants
//	  2. model, state, "in X out Y cache R/W", grants
//	  3. model, state, session total "N tok", grants
//	wide layout, no session totals: model, state, last call's "N tok", grants
//	then, at every width:
//	  no tokens, grants → no tokens, no grants → family only → bare spinner
//
// "model" in every rung above is "endpoint/model" when Status.Endpoint is set,
// and the bare model otherwise; the family-only rung is always the bare family.
// With Status.Agent set, "model" is that followed by " · agent NAME" on every rung
// that has a model, and one more rung, the model without the agent, comes before
// the family-only rung. A Status.Patches other than "ask" adds " · patches LEVEL"
// after the agent in the same way, and is dropped with it. Status.Offline adds
// " · offline" after those, and is never dropped: it stays on every rung, the
// family-only and bare-spinner ones included, because a bar that stopped saying
// the run is offline would hide a mode the operator chose for a safety reason.
// While Model.ReadOnlyState reports the read-only latch of a failed `block` hook
// (m85-d6), " · read-only" follows " · offline" the same way and is never dropped,
// for the same reason: a bar that stopped saying changes are refused would hide it.
//
// While a hook runs (m85-d4), `hook "NAME": Ns left` follows the state on every rung
// that has a state, and is gone when the hook ends; with no hook running the row is
// as described here. Only the bare-spinner rung drops it.
//
// Narrower than the wide layout no token figure is shown. The per-call figure
// (Status.Tokens) is never a fallback once session totals exist.
//
// From 40 columns up a warning is always on the bar: at narrow widths it is the
// entire reason the bar exists. ui-spec §2.3.
//
// Status.Quota, the quota gauge (m7-d9), is the last item of the right segment,
// after the warnings and the context figure. The left ladder gives way to it first.
// The context figure is not a warning: when no left rung fits beside the right
// segment it is dropped whole first, and never drawn cut, and the rung is picked
// again without it. Then, when even the narrowest left rung does not fit beside the
// rest, the warnings outrank
// the gauge: the full gauge and the whole warnings part, else the short gauge
// ("q 82%") and the whole warnings part, else the short gauge and the warnings part
// cut with the truncation glyph, else no gauge and the warnings part cut with the
// glyph. So the gauge is never the end of a row that View cuts, and never drawn
// cut. The rung, which holds "offline", is always kept. See quotaGauge for the
// text and styles.
func (m Model) statusRow(lay Layout) string {
	dot := " " + m.gly.Bullet + " "

	state, stateHasSpinner := m.stateVerb()
	spinner := ""
	if stateHasSpinner {
		spinner = m.gly.Spinner[m.frame%len(m.gly.Spinner)]
	}

	warn := ""
	warnPlain := ""
	if len(m.status.Warnings) > 0 {
		w := m.gly.Warn + " " + strings.Join(m.status.Warnings, "  "+m.gly.Warn+" ")
		warn, warnPlain = m.sty.Warning(w), w
	}

	budgetPlain := ""
	if m.status.EstimatedTokens > 0 && m.status.ContextWindow > outputReserve {
		pct := m.status.EstimatedTokens * 100 / (m.status.ContextWindow - outputReserve)
		budgetPlain = fmt.Sprintf("context %d%% full", pct)
	}

	// restPlain and restStyled are the warnings and the context figure: the part of
	// the right segment before the quota gauge, and the part that gives way to it.
	restPlain := warnPlain
	restStyled := warn
	if budgetPlain != "" {
		if restPlain != "" {
			restPlain += "  " + budgetPlain
			restStyled += "  " + m.sty.Warning(budgetPlain)
		} else {
			restPlain = budgetPlain
			restStyled = m.sty.Warning(budgetPlain)
		}
	}
	// The quota gauge is last on the right. The left segment gives way to it as it
	// does for a warning, and when even the narrowest left rung leaves too little
	// room, the warnings part gives way to it too (see the fit step below).
	gaugePlain, gaugeStyled := m.quotaGauge(false)
	rightPlain, rightStyled := joinRight(restPlain, restStyled, gaugePlain, gaugeStyled)

	type variant struct{ plain, styled string }

	// Session totals exist once any usage has been reported for this session.
	hasSessionTokens := m.status.SessionTokensIn > 0 || m.status.SessionTokensOut > 0 ||
		m.status.SessionTokensCacheR > 0 || m.status.SessionTokensCacheW > 0

	// tokenForm selects which token figure a variant carries.
	type tokenForm int
	const (
		tokensNone       tokenForm = iota
		tokensLastCall             // Status.Tokens, the pre-totals figure
		tokensSessionSum           // session total, "N tok"
		tokensDetail               // "in X out Y cache R/W"
		tokensDetailCost           // tokensDetail plus the cost
	)

	// A running hook is named after the state, with the time it has left (m85-d4,
	// D6). It is empty when no hook runs, which is always so with none configured,
	// and then the row is exactly what it was.
	hookText := m.hookStatus()

	build := func(model string, form tokenForm, grants bool) variant {
		p := model
		s := m.sty.Muted(model)
		if spinner != "" {
			p += dot + spinner + " " + state
			s += m.sty.Muted(dot) + m.sty.Accent(spinner) + m.sty.Muted(" "+state)
		} else {
			p += dot + state
			s += m.sty.Muted(dot + state)
		}
		if hookText != "" {
			p += dot + hookText
			s += m.sty.Muted(dot + hookText)
		}
		var t string
		switch form {
		case tokensNone:
			// No token figure on this rung.
		case tokensLastCall:
			t = formatTokens(m.status.Tokens)
		case tokensSessionSum:
			t = formatTokens(m.status.SessionTokensIn + m.status.SessionTokensOut +
				m.status.SessionTokensCacheR + m.status.SessionTokensCacheW)
		case tokensDetail, tokensDetailCost:
			t = m.formatSessionTokens()
		}
		if t != "" {
			p += dot + t
			s += m.sty.Muted(dot + t)
		}
		if form == tokensDetailCost {
			if cost := m.formatCost(); cost != "" {
				p += dot + cost
				s += m.sty.Muted(dot) + cost
			}
		}
		if grants && m.GetGrantCount != nil {
			count := m.GetGrantCount()
			if count > 0 {
				g := fmt.Sprintf("%d grant%s", count, plural(count))
				p += dot + g
				s += m.sty.Muted(dot + g)
			}
		}
		return variant{p, s}
	}

	// The model segment names the endpoint as well when the status carries
	// one. The family-only rung below keeps the bare family.
	label := m.status.Model
	if m.status.Endpoint != "" {
		label = m.status.Endpoint + "/" + m.status.Model
	}
	// An active agent profile follows the model as "agent NAME" on every rung that
	// shows the model; the last rung with the model drops it, then the family-only
	// rung drops the model too.
	shown := label
	if m.status.Agent != "" {
		shown = label + dot + "agent " + m.status.Agent
	}
	// A patch level above the default follows the agent as "patches LEVEL", so an
	// operator never has automatic approval on without the bar saying so. At "ask",
	// the default, nothing is drawn: the bar is unchanged for everyone who has not
	// raised it. It is dropped with the agent on the rung that keeps the model alone.
	if p := m.status.Patches; p != "" && p != "ask" {
		shown += dot + "patches " + SanitizeSingleLine(p)
	}

	// Offline mode follows the patches as the word "offline" (m7-d6). It is a
	// persistent condition, like a warning: it is on every rung below, including
	// the family-only and bare-spinner ones, so no width drops it, and so it is
	// never dropped before the model is. withOff adds it to a rung's model segment.
	offWord := ""
	if m.status.Offline {
		offWord = dot + "offline"
	}
	// The read-only state of a failed `block` hook follows "offline" the same way
	// (m85-d6, D7): a persistent condition on every rung, computed from App state on
	// every render, so nothing that happens to the transcript can hide it.
	if ro := m.readOnlySegment(); ro != "" {
		offWord += dot + ro
	}
	withOff := func(s string) string { return s + offWord }

	candidates := []variant{}
	if lay.ShowTokens {
		if hasSessionTokens {
			candidates = append(candidates,
				build(withOff(shown), tokensDetailCost, true),
				build(withOff(shown), tokensDetail, true),
				build(withOff(shown), tokensSessionSum, true),
			)
		} else {
			candidates = append(candidates, build(withOff(shown), tokensLastCall, true))
		}
	}
	candidates = append(candidates,
		build(withOff(shown), tokensNone, true),
		build(withOff(shown), tokensNone, false),
	)
	if shown != label {
		candidates = append(candidates, build(withOff(label), tokensNone, false))
	}
	candidates = append(candidates, build(withOff(m.status.Family), tokensNone, false))

	if spinner != "" {
		// Last resort: the bare spinner, no verb. It keeps "offline".
		candidates = append(candidates, variant{
			plain:  spinner + offWord,
			styled: m.sty.Accent(spinner) + m.sty.Muted(offWord),
		})
	}

	// pick returns the first left rung that fits beside the whole right segment, and
	// whether one does; with none, the narrowest rung.
	pick := func() (variant, bool) {
		leftBudget := lay.ContentW - cellWidth(rightPlain)
		if rightPlain != "" {
			leftBudget-- // at least one space between segments
		}
		for _, c := range candidates {
			if cellWidth(c.plain) <= leftBudget {
				return c, true
			}
		}
		return candidates[len(candidates)-1], false
	}
	chosen, fits := pick()

	// The context figure is not a warning and is never drawn cut. When no rung fits
	// beside the right segment it is dropped whole, before anything else gives way,
	// and the rung is picked again without it: a wider rung may now fit. This holds on
	// every narrow bar, with a quota gauge or without one: it is the one change to a
	// bar with no gauge (the figure was once cut at the row's end by View).
	if !fits && budgetPlain != "" {
		restPlain, restStyled = warnPlain, warn
		rightPlain, rightStyled = joinRight(restPlain, restStyled, gaugePlain, gaugeStyled)
		chosen, fits = pick()
	}

	// Still no rung fits beside the right segment, so the narrowest one is used, and the
	// row would be wider than the bar. View cuts every row from its end, and the
	// gauge is the end of the row, so a cut would take the gauge or part of its
	// number. So the right segment is made to fit the narrowest rung instead, and
	// only when a gauge is shown (apart from the context figure above, a row with no
	// gauge is as it was). The warnings
	// part outranks the gauge: from 40 columns it is never removed, only cut with
	// the truncation glyph. The first of these that fits is used:
	//   1. the full gauge and the whole warnings part;
	//   2. the short gauge ("q 82%", "over 112%") and the whole warnings part;
	//   3. the short gauge and the warnings part cut with the glyph, which needs the
	//      glyph plus one cell;
	//   4. no gauge, and the warnings part takes all the room, cut with the glyph.
	// The rung, which holds the state and "offline", is never given up. The gauge is
	// never drawn cut.
	if !fits && gaugePlain != "" {
		avail := lay.ContentW - cellWidth(chosen.plain) - 1 // the whole right segment
		shortPlain, shortStyled := m.quotaGauge(true)
		restW := cellWidth(restPlain)
		// need is the width of a gauge beside the whole warnings part; the two
		// spaces between them are there only when the warnings part is.
		need := func(gauge string) int {
			if restW == 0 {
				return cellWidth(gauge)
			}
			return restW + 2 + cellWidth(gauge)
		}
		cut := func(room int) {
			if restPlain != "" && restW > room && room >= cellWidth(m.gly.Trunc)+1 {
				restPlain = truncEnd(restPlain, room, m.gly.Trunc)
				restStyled = truncEnd(restStyled, room, m.gly.Trunc)
			}
		}
		switch {
		case need(gaugePlain) <= avail: // 1: as it is
		case need(shortPlain) <= avail:
			gaugePlain, gaugeStyled = shortPlain, shortStyled // 2
		case restW > 0 && avail-cellWidth(shortPlain)-2 >= cellWidth(m.gly.Trunc)+1:
			gaugePlain, gaugeStyled = shortPlain, shortStyled // 3
			cut(avail - cellWidth(shortPlain) - 2)
		default: // 4
			gaugePlain, gaugeStyled = "", ""
			cut(avail)
		}
		rightPlain, rightStyled = joinRight(restPlain, restStyled, gaugePlain, gaugeStyled)
	}
	if rightStyled == "" {
		return chosen.styled
	}
	gap := lay.ContentW - cellWidth(chosen.plain) - cellWidth(rightPlain)
	if gap < 1 {
		gap = 1
	}
	return chosen.styled + strings.Repeat(" ", gap) + rightStyled
}

// Thresholds of the quota gauge's styles, in whole percent: the warning style
// from quotaWarnPercent and the error style from quotaOverPercent.
const (
	quotaWarnPercent = 80
	quotaOverPercent = 100
	// quotaShownMax caps the percent drawn, so a runaway figure cannot widen the
	// gauge past the few cells the narrow-width fit step budgets for it.
	quotaShownMax = 999
)

// joinRight joins the right segment's two parts, the warnings part and the quota
// gauge, with two spaces between them when both are there. Either may be empty.
func joinRight(restPlain, restStyled, gaugePlain, gaugeStyled string) (plain, styled string) {
	switch {
	case restPlain == "":
		return gaugePlain, gaugeStyled
	case gaugePlain == "":
		return restPlain, restStyled
	}
	return restPlain + "  " + gaugePlain, restStyled + "  " + gaugeStyled
}

// quotaGauge returns the gauge's plain and styled text, or two empty strings when
// no gauge is shown. The text is "quota 7d 82%"; at 100% or more it is "over quota
// 7d 112%", so the state reads with colour off as well. The style is muted below
// 80%, the warning style from 80% and the error style from 100%. A percent above
// 999 is drawn "999%+". The width is the same in every style (ui-spec §12).
//
// With short set it is the short form, used only when the full text cannot fit
// beside the narrowest left rung: "q 82%", and "over 112%" from 100%. It drops the
// window and keeps the percent whole, and the state still reads in the words.
func (m Model) quotaGauge(short bool) (plain, styled string) {
	q := m.status.Quota
	if !q.Show {
		return "", ""
	}
	pct := q.Percent
	if pct < 0 {
		pct = 0
	}
	shown := fmt.Sprintf("%d%%", pct)
	if pct > quotaShownMax {
		shown = fmt.Sprintf("%d%%+", quotaShownMax)
	}
	label, overLabel := "quota "+q.Window, "over quota "+q.Window
	if short {
		label, overLabel = "q", "over"
	}
	switch {
	case pct >= quotaOverPercent:
		plain = overLabel + " " + shown
		return plain, m.sty.Error(plain)
	case pct >= quotaWarnPercent:
		plain = label + " " + shown
		return plain, m.sty.Warning(plain)
	}
	plain = label + " " + shown
	return plain, m.sty.Muted(plain)
}

// stateVerb returns the status word and whether it animates.
//
// A pending approval is a waiting state, not an idle one: the turn is blocked
// on the user. Screens 03 and 04 both show the spinner running against
// "awaiting approval".
func (m Model) stateVerb() (string, bool) {
	if m.pendingApproval != 0 {
		return "awaiting approval", true
	}
	if !m.busy.Active {
		return "idle", false
	}
	return m.busy.Verb, true
}

// formatTokens renders a token count with one decimal and k/M units.
func formatTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM tok", float64(n)/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk tok", float64(n)/1000)
	default:
		return fmt.Sprintf("%d tok", n)
	}
}

// formatSessionTokens renders session token totals as "in X out Y cache Z/W" using k/M units.
func (m Model) formatSessionTokens() string {
	in := formatShortTokens(m.status.SessionTokensIn)
	out := formatShortTokens(m.status.SessionTokensOut)
	cacheR := formatShortTokens(m.status.SessionTokensCacheR)
	cacheW := formatShortTokens(m.status.SessionTokensCacheW)

	return fmt.Sprintf("in %s out %s cache %s/%s", in, out, cacheR, cacheW)
}

// formatShortTokens renders a token count with one decimal and k/M units, without "tok" suffix.
// Used for the detailed session token breakdown.
func formatShortTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// formatCost renders the cost component for the status bar.
// Returns empty string if cost should not be shown.
func (m Model) formatCost() string {
	switch m.status.SessionCostState {
	case "per_token":
		if m.status.SessionCostUSD < 0.01 {
			return fmt.Sprintf("$%.4f", m.status.SessionCostUSD)
		}
		return fmt.Sprintf("$%.2f", m.status.SessionCostUSD)
	case "flat":
		return "" // Don't show cost for flat-rate models
	case "unknown":
		return "$?"
	default:
		return ""
	}
}

// formatDuration renders a tool card's elapsed time. A duration above zero and
// under one millisecond reads "<1ms" rather than "0ms"; callers draw nothing for a
// zero duration, so zero is not a case here.
func formatDuration(d time.Duration) string {
	switch {
	case d >= time.Second:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d > 0 && d < time.Millisecond:
		return "<1ms"
	default:
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
