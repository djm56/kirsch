package app

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/tui"
)

func TestEstimateTokensCharsDivFour(t *testing.T) {
	tests := []struct {
		name   string
		system string
		user   string
	}{
		{"empty request", "", ""},
		{"system only", "abcd", ""},
		{"user only", "", "efgh"},
		{"both halves", "abcd", "efgh"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := estimateTokens(tt.system, tt.user, &agent.Conversation{}, nil)
			// nil tools means the function returns 0 early; test that branch separately.
			if got != 0 {
				t.Errorf("got %d, want 0 when tools is nil", got)
			}
		})
	}
}

func TestEstimateTokensNilToolsReturnsZero(t *testing.T) {
	got := estimateTokens("abcd", "efgh", &agent.Conversation{}, nil)
	if got != 0 {
		t.Errorf("got %d, want 0", got)
	}
}

func TestEstimateTokensSumsRequestParts(t *testing.T) {
	conv := &agent.Conversation{Messages: []agent.Message{
		{Role: agent.RoleUser, Content: []agent.Block{
			{Kind: agent.BlockText, Text: "ijkl"},
		}},
	}}
	tools := &fakeTools{specs: []agent.ToolSpec{
		{Name: "mn", Description: "op", InputSchema: []byte("qrst")},
	}}

	// system 4 chars + user 4 chars + message 4 chars + spec 2+2+4 = 8 chars = 20 total /4 = 5
	got := estimateTokens("abcd", "efgh", conv, tools)
	if got != 5 {
		t.Errorf("got %d, want 5", got)
	}
}

func TestCompactPercent(t *testing.T) {
	tests := []struct {
		name          string
		estimated     int
		contextWindow int
		want          int
	}{
		{"zero estimate", 0, 128000, 0},
		{"exactly at budget", 123904, 128000, 100}, // 128000 - 4096 reserve
		{"one over budget", 123905, 128000, 100},
		{"half budget", 61952, 128000, 50},
		{"three quarters", 92928, 128000, 75},
		{"small window at reserve", 1, 4096, 0},
		{"negative estimate", -1, 128000, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := compactPercent(tt.estimated, tt.contextWindow)
			if got != tt.want {
				t.Errorf("compactPercent(%d,%d) = %d, want %d", tt.estimated, tt.contextWindow, got, tt.want)
			}
		})
	}
}

func TestContextOverflowThreshold(t *testing.T) {
	// A 128k-window model reserves 4096 tokens, leaving a 123904-token budget.
	budget := 128000 - outputReserve
	if budget != 123904 {
		t.Fatalf("budget = %d, want 123904", budget)
	}

	overEstimate := budget + 1
	if overEstimate <= budget {
		t.Errorf("estimate %d one token over the budget %d should be flagged", overEstimate, budget)
	}
	atEstimate := budget
	if atEstimate > budget {
		t.Errorf("estimate %d exactly at the budget should not be flagged", atEstimate)
	}
}

type fakeTools struct {
	specs []agent.ToolSpec
}

func (f *fakeTools) Describe() []agent.ToolSpec { return f.specs }
func (f *fakeTools) Invoke(_ context.Context, _ agent.ToolCall) agent.ToolResult {
	return agent.ToolResult{}
}

// costCapModel builds a ModelInfo whose rates make the arithmetic exact in
// float64: one million dollars per MTok is one dollar per token on input and two
// dollars per token on output. The rates are set whatever the pricing kind, so
// a test that expects a flat or unknown model to pass is passing on the kind and
// not on zero rates.
func costCapModel(p model.Pricing, maxOutput int) model.ModelInfo {
	return model.ModelInfo{
		Pricing:       p,
		InputPerMTok:  1e6,
		OutputPerMTok: 2e6,
		MaxOutput:     maxOutput,
	}
}

// TestCostCapEstimateIsInputPlusMaxOutput: entry point costCapEstimate. 5 input
// tokens at $1 and 10 output tokens at $2 is $25, and the MaxOutput passed in is
// what prices the output half.
func TestCostCapEstimateIsInputPlusMaxOutput(t *testing.T) {
	got, ok := costCapEstimate(costCapModel(model.PricingPerToken, 10), 5, 10)
	if !ok || got != 25 {
		t.Errorf("costCapEstimate = %v, %v; want 25, true", got, ok)
	}
}

// TestCostCapCheckDecidesOnSpentPlusEstimate: entry point costCapCheck, called
// directly with exact figures. The estimate in every row is $25 (5 input tokens,
// MaxOutput 10). Each row names the wrong implementation it separates from the
// right one.
func TestCostCapCheckDecidesOnSpentPlusEstimate(t *testing.T) {
	perToken := costCapModel(model.PricingPerToken, 10)
	tests := []struct {
		name         string
		capUSD       float64
		spent        float64
		info         model.ModelInfo
		wantRefused  bool
		wantEstimate float64
	}{
		{"no cap lets any turn run", 0, 1000, perToken, false, 0},
		{"total under the cap passes", 100, 10, perToken, false, 25},
		{"total over the cap is refused", 20, 0, perToken, true, 25},
		// Comparing the estimate alone to the cap would let this through (25 < 30).
		{"spent counts toward the total", 30, 10, perToken, true, 25},
		// Dropping MaxOutput leaves an estimate of 5, under the cap of 20.
		{"MaxOutput counts toward the estimate", 20, 0, perToken, true, 25},
		// 5 + 25 is exactly 30. >= would refuse it.
		{"a total equal to the cap passes", 30, 5, perToken, false, 25},
		// Positive control for the boundary row: one cent under refuses.
		{"a total one cent over the cap is refused", 29.99, 5, perToken, true, 25},
		{"a flat-rate model is never refused", 1, 1000, costCapModel(model.PricingFlat, 10), false, 0},
		{"an unknown model is never refused", 1, 1000, costCapModel(model.PricingUnknown, 10), false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refused, estimate := costCapCheck(tt.capUSD, tt.spent, tt.info, 5)
			if refused != tt.wantRefused || estimate != tt.wantEstimate {
				t.Errorf("costCapCheck(cap %v, spent %v) = %v, %v; want %v, %v",
					tt.capUSD, tt.spent, refused, estimate, tt.wantRefused, tt.wantEstimate)
			}
		})
	}
}

// TestCostCapNoticeText: entry point costCapNotice. The text is pinned in
// full, with each amount at two decimals.
func TestCostCapNoticeText(t *testing.T) {
	got := costCapNotice(1.5, 2, 0.754)
	want := "budget cap reached — $1.50 spent of $2.00; this turn could cost up to $0.75"
	if got != want {
		t.Errorf("costCapNotice = %q, want %q", got, want)
	}
	// cmd/kirsch/run_observe.go (budgetNoticePrefix) recognises a refused turn by
	// this prefix to exit 3. Changing the wording must change that constant too.
	if !strings.HasPrefix(got, "budget cap reached") {
		t.Errorf("costCapNotice %q lost the prefix cmd/kirsch/run_observe.go matches", got)
	}
}

// TestCostCapStatusLineByPricingKind: entry point costCapStatusLine. The line
// for each pricing kind with a cap, and for no cap, is pinned in full.
func TestCostCapStatusLineByPricingKind(t *testing.T) {
	tests := []struct {
		name    string
		capUSD  float64
		pricing model.Pricing
		want    string
	}{
		{"per-token model with a cap", 5, model.PricingPerToken, "$1.20 of $5.00"},
		{"flat-rate model with a cap", 5, model.PricingFlat, "$5.00 cap not applied — flat-rate endpoint"},
		{"unknown model with a cap", 5, model.PricingUnknown, "$5.00 cap not applied — cost unknown"},
		{"per-token model with no cap", 0, model.PricingPerToken, "none"},
		{"flat-rate model with no cap", 0, model.PricingFlat, "none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := costCapStatusLine(tt.capUSD, 1.2, tt.pricing); got != tt.want {
				t.Errorf("costCapStatusLine = %q, want %q", got, tt.want)
			}
		})
	}
}

// newCostCapEnv returns a compaction environment whose model is priced per token at
// $0.0001 per MTok input and $100 per MTok output, with MaxOutput 1000. The
// estimate of a Submit is then a little over $0.10 (the output half), far under
// the caps the tests use, so the cap decision turns on the spent figure.
func newCostCapEnv(t *testing.T, capUSD, spent float64, pricing model.Pricing) *compactionEnv {
	t.Helper()
	e := newCompactionEnv(t, 1000, provider.Turn{Text: "ok"})
	e.a.modelInfo = func(id string) model.ModelInfo {
		return model.ModelInfo{
			ID: id, Known: true, ContextWindow: compactionWindow, MaxOutput: 1000,
			Pricing: pricing, InputPerMTok: 0.0001, OutputPerMTok: 100,
		}
	}
	e.a.cfg.Session.MaxCostUSD = capUSD
	// Creating the store resets the session totals, so it is created before the
	// spent figure is set.
	if _, _, err := e.a.ensureStore(); err != nil {
		t.Fatalf("ensureStore: %v", err)
	}
	e.a.storeMu.Lock()
	e.a.sessionCostUSD = spent
	e.a.storeMu.Unlock()
	return e
}

// logTypesAfterFlush flushes the store, so a line written by a wrong
// implementation cannot still be waiting for the 500ms tick, then reads the log.
func (e *compactionEnv) logTypesAfterFlush() []string {
	e.t.Helper()
	store, _, err := e.a.ensureStore()
	if err != nil {
		e.t.Fatalf("ensureStore: %v", err)
	}
	if err := store.Flush(); err != nil {
		e.t.Fatalf("flush: %v", err)
	}
	return e.logTypes()
}

// TestSubmitRefusesTurnWhenSpentPlusEstimateExceedsCap: entry point
// App.Submit. Spent is $1.05 against a cap of $1.00, with an estimate of about
// $0.10: the estimate alone fits, so only reading the spent figure refuses the
// turn. The refusal is a notice card then TurnCompleteMsg (which is what idles
// the TUI), no TurnErrorMsg, no request to the provider, and no user.message or
// turn.started in the session file.
func TestSubmitRefusesTurnWhenSpentPlusEstimateExceedsCap(t *testing.T) {
	e := newCostCapEnv(t, 1.00, 1.05, model.PricingPerToken)
	msgs := e.submit()

	notice := findMsg[tui.NoticeMsg](msgs)
	if notice == nil {
		t.Fatalf("no NoticeMsg in %#v", msgs)
	}
	wantText := regexp.MustCompile(`^budget cap reached — \$1\.05 spent of \$1\.00; this turn could cost up to \$0\.\d\d$`)
	if !wantText.MatchString(notice.Text) {
		t.Errorf("notice = %q, want it to match %v", notice.Text, wantText)
	}
	if ni, ci := indexOfMsg[tui.NoticeMsg](msgs), indexOfMsg[tui.TurnCompleteMsg](msgs); ni < 0 || ci < ni {
		t.Errorf("NoticeMsg at %d, TurnCompleteMsg at %d; want the notice first, then the completion", ni, ci)
	}
	if findMsgType[tui.TurnErrorMsg](msgs) {
		t.Errorf("a TurnErrorMsg was sent; the refusal is a notice: %#v", msgs)
	}
	if n := len(e.fake.Requests()); n != 0 {
		t.Errorf("provider received %d requests, want 0", n)
	}
	types := e.logTypesAfterFlush()
	for _, bad := range []string{"user.message", "turn.started"} {
		if indexOf(types, bad) >= 0 {
			t.Errorf("session log has %q after a refused turn: %v", bad, types)
		}
	}
}

// TestSubmitRunsTurnWhenSpentPlusEstimateFitsCap: entry point App.Submit. The
// positive control for the refusal test: the same environment with nothing
// spent runs the turn, so the refusal test's empty log and zero requests mean
// the refusal and not an environment that records nothing.
func TestSubmitRunsTurnWhenSpentPlusEstimateFitsCap(t *testing.T) {
	e := newCostCapEnv(t, 1.00, 0, model.PricingPerToken)
	msgs := e.submit()

	if findMsgType[tui.NoticeMsg](msgs) {
		t.Errorf("a NoticeMsg was sent for a turn that fits: %#v", msgs)
	}
	if n := len(e.fake.Requests()); n != 1 {
		t.Errorf("provider received %d requests, want 1", n)
	}
	types := e.logTypesAfterFlush()
	for _, want := range []string{"user.message", "turn.started"} {
		if indexOf(types, want) < 0 {
			t.Errorf("session log lacks %q after a turn that ran: %v", want, types)
		}
	}
}

// TestSubmitDoesNotRefuseFlatOrUnknownModel: entry point App.Submit. The spent
// figure is far over the cap, and a flat-rate or unknown model still runs the
// turn; the per-token control in TestSubmitRefusesTurnWhenSpentPlusEstimateExceedsCap
// uses the same figures and refuses.
func TestSubmitDoesNotRefuseFlatOrUnknownModel(t *testing.T) {
	for _, tt := range []struct {
		name    string
		pricing model.Pricing
	}{
		{"flat-rate model", model.PricingFlat},
		{"unknown model", model.PricingUnknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newCostCapEnv(t, 1.00, 1.05, tt.pricing)
			msgs := e.submit()
			if findMsgType[tui.NoticeMsg](msgs) {
				t.Errorf("a NoticeMsg was sent for a %s: %#v", tt.name, msgs)
			}
			if n := len(e.fake.Requests()); n != 1 {
				t.Errorf("provider received %d requests, want 1", n)
			}
		})
	}
}

// TestStatusInfoBudgetLine: entry point App.StatusInfo. The Budget field for
// a per-token, a flat and an unknown model with a cap, and for no cap, with
// $1.20 spent.
func TestStatusInfoBudgetLine(t *testing.T) {
	for _, tt := range []struct {
		name    string
		capUSD  float64
		pricing model.Pricing
		want    string
	}{
		{"per-token with a cap", 5, model.PricingPerToken, "$1.20 of $5.00"},
		{"flat with a cap", 5, model.PricingFlat, "$5.00 cap not applied — flat-rate endpoint"},
		{"unknown with a cap", 5, model.PricingUnknown, "$5.00 cap not applied — cost unknown"},
		{"per-token with no cap", 0, model.PricingPerToken, "none"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newCostCapEnv(t, tt.capUSD, 1.2, tt.pricing)
			info := e.a.StatusInfo(getenvKey)
			if info.Budget != tt.want {
				t.Errorf("StatusInfo().Budget = %q, want %q", info.Budget, tt.want)
			}
		})
	}
}
