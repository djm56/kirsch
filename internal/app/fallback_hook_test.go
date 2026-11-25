package app

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/provider/anthropic"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
)

// seqProvider is a provider.Provider that plays one scripted step per Stream
// call, in order, and fails a call past the last step.
type seqProvider struct {
	mu    sync.Mutex
	steps []*scriptProvider
	n     int
}

// Stream plays the next step.
func (s *seqProvider) Stream(ctx context.Context, req provider.Request, onEvent func(provider.StreamEvent)) error {
	s.mu.Lock()
	i := s.n
	s.n++
	s.mu.Unlock()
	if i >= len(s.steps) {
		return errors.New("seqProvider: no step left")
	}
	return s.steps[i].Stream(ctx, req, onEvent)
}

// calls returns how many times Stream has been called.
func (s *seqProvider) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

// usageDone is a MessageDone event carrying u.
func usageDone(u provider.Usage) provider.StreamEvent {
	return provider.StreamEvent{Type: provider.EventMessageDone, StopReason: provider.StopEndTurn, Usage: &u}
}

// failStep is a step whose request fails with a rate-limit error before any event.
func failStep() *scriptProvider {
	err := kindErr(anthropic.KindRateLimited)
	return &scriptProvider{events: []provider.StreamEvent{evErr(err)}, err: err}
}

// answerStep is a step that sends text and then MessageDone carrying u.
func answerStep(text string, u provider.Usage) *scriptProvider {
	return &scriptProvider{events: []provider.StreamEvent{evText(text), usageDone(u)}}
}

// hookEnv is a compactionEnv whose main endpoint ("main", model main-model) and
// fallback endpoint ("fb", model fb-model) are served by the seqProviders
// passed in. The catalog is fbCatalogTOML. debugLog is the path of the App's
// debug log.
type hookEnv struct {
	*compactionEnv
	main, fb *seqProvider
	debugLog string
}

// newHookEnv builds the env on top of newCompactionEnvOn, then replaces its
// endpoints, fallback list, catalog and provider builder, and gives the App a
// debug log.
func newHookEnv(t *testing.T, main, fb *seqProvider) *hookEnv {
	t.Helper()
	e := newCompactionEnvOn(t, "", 8192)
	e.a.cfg.Provider.Default = "main"
	e.a.cfg.Models.Main = ""
	e.a.cfg.Models.Fallback = []string{"fb"}
	e.a.cfg.Provider.Endpoints = map[string]config.EndpointConfig{
		"main": {APIKeyEnv: "MAIN_KEY", Model: "main-model"},
		"fb":   {APIKeyEnv: "FB_KEY", Model: "fb-model"},
	}
	e.a.SetCatalog(userCatalog(t, fbCatalogTOML))
	e.a.providerBuilder = func(endpoint string, _ config.EndpointConfig, _, _, _ string, _ *telemetry.Logger) (provider.Provider, error) {
		if endpoint == "fb" {
			return fb, nil
		}
		return main, nil
	}
	h := &hookEnv{compactionEnv: e, main: main, fb: fb, debugLog: filepath.Join(t.TempDir(), "debug.log")}
	log, err := telemetry.New(telemetry.Options{Path: h.debugLog, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	e.a.log = log
	return h
}

// mainCost and fbCost price u at main-model's and fb-model's rates in
// fbCatalogTOML.
func mainCost(u provider.Usage) float64 { return rateCost(u, 100, 200, 10, 20) }
func fbCost(u provider.Usage) float64   { return rateCost(u, 7, 9, 1, 3) }

// rateCost prices u at the given USD-per-MTok rates.
func rateCost(u provider.Usage, in, out, read, write float64) float64 {
	return (float64(u.InputTokens)*in + float64(u.OutputTokens)*out +
		float64(u.CacheReadTokens)*read + float64(u.CacheWriteTokens)*write) / 1e6
}

// readJSONLines returns the lines of path, each parsed as a JSON object.
func readJSONLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	start := 0
	for i := 0; i <= len(raw); i++ {
		if i < len(raw) && raw[i] != '\n' {
			continue
		}
		if i > start {
			var m map[string]any
			if err := json.Unmarshal(raw[start:i], &m); err != nil {
				t.Fatalf("%s: line %q: %v", path, raw[start:i], err)
			}
			out = append(out, m)
		}
		start = i + 1
	}
	return out
}

// linesOf returns the lines whose key is value.
func linesOf(lines []map[string]any, key, value string) []map[string]any {
	var out []map[string]any
	for _, m := range lines {
		if m[key] == value {
			out = append(out, m)
		}
	}
	return out
}

// firstMsgIndex returns the index of the first message in msgs for which match
// returns true, or -1.
func firstMsgIndex(msgs []any, match func(any) bool) int {
	for i, m := range msgs {
		if match(m) {
			return i
		}
	}
	return -1
}

// isNotice reports whether m is a NoticeMsg.
func isNotice(m any) bool { _, ok := m.(tui.NoticeMsg); return ok }

// TestSubmitFallbackNoticeSessionEventAndLog drives App.Submit with a main that
// fails with a rate-limit error before any event. In the "answers" case the
// fallback replies; in "fails too" it fails with an auth error. Checked, per
// case: exactly one NoticeMsg with the exact text; it is queued before the
// fallback's first text delta (answers) or before the turn's error (fails too),
// because the hook runs on the outbox's ordered path; exactly one fallback_used
// line in the session log with every field; exactly one "provider fallback"
// debug line with no field beyond time, level, msg, from, to, model, reason and
// ok. In the "answers" case the fallback request's MaxTokens is cut to
// fb-model's 2000 while main's stays 8192.
func TestSubmitFallbackNoticeSessionEventAndLog(t *testing.T) {
	authErr := kindErr(anthropic.KindAuth)
	tests := []struct {
		name       string
		fbStep     *scriptProvider
		wantNotice string
		wantOK     bool
		after      func(any) bool // the message the notice must precede
	}{
		{
			"answers", answerStep("fb reply", provider.Usage{InputTokens: 10, OutputTokens: 5}),
			"main failed (rate_limited); fb answered (fb-model)", true,
			func(m any) bool { _, ok := m.(tui.AssistantTextDeltaMsg); return ok },
		},
		{
			"fails too", &scriptProvider{events: []provider.StreamEvent{evErr(authErr)}, err: authErr},
			"main failed (rate_limited); fb failed too", false,
			func(m any) bool { _, ok := m.(tui.TurnErrorMsg); return ok },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{failStep()}}, &seqProvider{steps: []*scriptProvider{tc.fbStep}})

			msgs := h.submit()

			var notices []tui.NoticeMsg
			for _, m := range msgs {
				if n, ok := m.(tui.NoticeMsg); ok {
					notices = append(notices, n)
				}
			}
			if len(notices) != 1 || notices[0].Text != tc.wantNotice {
				t.Fatalf("notices = %+v, want exactly one with text %q", notices, tc.wantNotice)
			}
			ni := firstMsgIndex(msgs, isNotice)
			ai := firstMsgIndex(msgs, tc.after)
			if ai < 0 || ni > ai {
				t.Errorf("notice at %d, the message it must precede at %d; messages: %#v", ni, ai, msgs)
			}

			ev := linesOf(readJSONLines(t, h.logPath()), "type", "fallback_used")
			wantEv := map[string]any{"v": float64(1), "type": "fallback_used", "from": "main", "to": "fb", "model": "fb-model", "reason": "rate_limited", "ok": tc.wantOK}
			if len(ev) != 1 || !reflect.DeepEqual(ev[0], wantEv) {
				t.Errorf("fallback_used lines = %v, want exactly %v", ev, wantEv)
			}

			dbg := linesOf(readJSONLines(t, h.debugLog), "msg", "provider fallback")
			if len(dbg) != 1 {
				t.Fatalf("provider fallback debug lines = %d, want 1", len(dbg))
			}
			var keys []string
			for k := range dbg[0] {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			wantKeys := []string{"from", "level", "model", "msg", "ok", "reason", "time", "to"}
			if !reflect.DeepEqual(keys, wantKeys) {
				t.Errorf("debug line fields = %v, want %v", keys, wantKeys)
			}
			if dbg[0]["from"] != "main" || dbg[0]["to"] != "fb" || dbg[0]["model"] != "fb-model" || dbg[0]["reason"] != "rate_limited" || dbg[0]["ok"] != tc.wantOK {
				t.Errorf("debug line = %v, want from main, to fb, model fb-model, reason rate_limited, ok %v", dbg[0], tc.wantOK)
			}

			if tc.wantOK {
				if got := h.fb.steps[0].reqs[0].MaxTokens; got != 2000 {
					t.Errorf("fallback request MaxTokens = %d, want 2000", got)
				}
				if got := h.main.steps[0].reqs[0].MaxTokens; got != 8192 {
					t.Errorf("main request MaxTokens = %d, want 8192", got)
				}
			}
		})
	}
}

// lastSessionUsage returns the last SessionUsageMsg in msgs.
func lastSessionUsage(t *testing.T, msgs []any) tui.SessionUsageMsg {
	t.Helper()
	var last *tui.SessionUsageMsg
	for _, m := range msgs {
		if s, ok := m.(tui.SessionUsageMsg); ok {
			last = &s
		}
	}
	if last == nil {
		t.Fatal("no SessionUsageMsg among the messages")
	}
	return *last
}

// checkCost asserts that usage.json's cost, the session cost and the cost in the
// last SessionUsageMsg of msgs all equal want.
func (h *hookEnv) checkCost(msgs []any, what string, want float64) {
	h.t.Helper()
	u, err := session.ReadUsage(h.a.layout.Root)
	if err != nil {
		h.t.Fatalf("%s: ReadUsage: %v", what, err)
	}
	if math.Abs(u.CostUSD-want) > 1e-12 {
		h.t.Errorf("%s: usage.json cost_usd = %v, want %v", what, u.CostUSD, want)
	}
	h.a.storeMu.Lock()
	sess := h.a.sessionCostUSD
	h.a.storeMu.Unlock()
	if math.Abs(sess-want) > 1e-12 {
		h.t.Errorf("%s: session cost = %v, want %v", what, sess, want)
	}
	if got := lastSessionUsage(h.t, msgs).CostUSD; math.Abs(got-want) > 1e-12 {
		h.t.Errorf("%s: last SessionUsageMsg cost = %v, want %v", what, got, want)
	}
}

var (
	hookUsage1 = provider.Usage{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200, CacheWriteTokens: 100}
	hookUsage2 = provider.Usage{InputTokens: 400, OutputTokens: 300}
)

// TestSubmitFallbackTurnUsagePricedAtFallback drives App.Submit with a main that
// fails and a fallback that answers the turn with usage. The cost in usage.json,
// the session cost and the SessionUsageMsg are the usage priced at fb-model's
// rates. The control checks that main-model's rates would give another figure.
func TestSubmitFallbackTurnUsagePricedAtFallback(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{failStep()}}, &seqProvider{steps: []*scriptProvider{answerStep("fb reply", hookUsage1)}})

	msgs := h.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Fatalf("turn did not complete: %#v", msgs)
	}
	if fbCost(hookUsage1) == mainCost(hookUsage1) {
		t.Fatal("control: the two rows price the usage alike")
	}
	h.checkCost(msgs, "turn answered by the fallback", fbCost(hookUsage1))
}

// TestSubmitFallbackCompactionUsagePricedAtFallback drives App.Submit over a
// history above the compaction threshold. The summary call fails on main and the
// fallback answers it with usage U1; the turn call then goes to main, which
// answers with usage U2. The cost is U1 at fb-model's rates plus U2 at
// main-model's: the compaction call is priced at the fallback, and the turn
// after it is priced at main again.
func TestSubmitFallbackCompactionUsagePricedAtFallback(t *testing.T) {
	h := newHookEnv(t,
		&seqProvider{steps: []*scriptProvider{failStep(), answerStep("done", hookUsage2)}},
		&seqProvider{steps: []*scriptProvider{answerStep(compactionSummary, hookUsage1)}})
	h.seed(8, compactionThreshold+2500)

	msgs := h.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Fatalf("turn did not complete: %#v", msgs)
	}
	if h.main.calls() != 2 || h.fb.calls() != 1 {
		t.Fatalf("calls main/fb = %d/%d, want 2/1 (summary fell back, turn on main)", h.main.calls(), h.fb.calls())
	}
	h.checkCost(msgs, "auto-compaction on the fallback, turn on main", fbCost(hookUsage1)+mainCost(hookUsage2))
}

// TestManualCompactFallbackNoticeAndPricing calls App.ManualCompact with a main
// that fails and a fallback that answers the summary call with usage. The
// outcome is applied; the cost is the usage at fb-model's rates; the fallback
// notice is among the messages, queued before the SessionUsageMsg that
// recordCompactionUsage sends afterwards.
func TestManualCompactFallbackNoticeAndPricing(t *testing.T) {
	h := newHookEnv(t,
		&seqProvider{steps: []*scriptProvider{failStep()}},
		&seqProvider{steps: []*scriptProvider{answerStep(compactionSummary, hookUsage1)}})
	h.seed(6, 15000)

	msg := h.a.ManualCompact(getenvKey)
	if msg.Outcome != tui.ManualCompactApplied {
		t.Fatalf("ManualCompact outcome = %#v, want applied", msg)
	}
	waitForMsgAfter[tui.SessionUsageMsg](t, h.c, -1, 2*time.Second)
	msgs := h.c.snapshot()

	ni := firstMsgIndex(msgs, func(m any) bool {
		n, ok := m.(tui.NoticeMsg)
		return ok && n.Text == "main failed (rate_limited); fb answered (fb-model)"
	})
	si := firstMsgIndex(msgs, func(m any) bool { _, ok := m.(tui.SessionUsageMsg); return ok })
	if ni < 0 || ni > si {
		t.Errorf("notice at %d, SessionUsageMsg at %d; want the notice first; messages: %#v", ni, si, msgs)
	}
	h.checkCost(msgs, "manual compaction answered by the fallback", fbCost(hookUsage1))
}

// TestManualCompactFallbackFailedTooQueuesNoticeAndReturnsError calls
// App.ManualCompact with a main that fails and a fallback that fails too. It
// asserts what is guaranteed: the outcome is Failed with the error as Detail,
// and exactly one "failed too" notice is queued. A sentinel sent through the
// same outbox after ManualCompact returns marks the point by which that notice
// would have been delivered, so a second one would show up before it. The test
// does not assert the order of the notice and the outcome, which is not
// guaranteed: the notice goes through the outbox and the outcome is the return
// value (see the ManualCompact docblock).
func TestManualCompactFallbackFailedTooQueuesNoticeAndReturnsError(t *testing.T) {
	authErr := kindErr(anthropic.KindAuth)
	h := newHookEnv(t,
		&seqProvider{steps: []*scriptProvider{failStep()}},
		&seqProvider{steps: []*scriptProvider{{events: []provider.StreamEvent{evErr(authErr)}, err: authErr}}})
	h.seed(6, 15000)

	msg := h.a.ManualCompact(getenvKey)

	if want := "compaction failed: provider_error: auth: boom"; msg.Outcome != tui.ManualCompactFailed || msg.Detail != want {
		t.Fatalf("ManualCompact = %#v, want a failed outcome with Detail %q", msg, want)
	}
	// The sentinel goes through the same outbox after ManualCompact returned, so
	// every notice queued before it has been delivered by the time it arrives.
	h.a.sendAsyncSequenceFenced(h.a.currentGen(), []tea.Msg{tui.CompactingMsg{}})
	waitForMsgAfter[tui.CompactingMsg](t, h.c, -1, 2*time.Second)
	var texts []string
	for _, m := range h.c.snapshot() {
		if n, ok := m.(tui.NoticeMsg); ok {
			texts = append(texts, n.Text)
		}
	}
	if want := []string{"main failed (rate_limited); fb failed too"}; !reflect.DeepEqual(texts, want) {
		t.Errorf("notices = %q, want %q", texts, want)
	}
}

// TestFallbackHookDropsAnOldGeneration calls App.fallbackHook directly: a hook
// made for the current generation delivers its notice; one made for a generation
// that NewSession has since moved past does not. The marker sent on the new
// generation after the old hook ran is the positive control that the outbox was
// delivering when the old notice would have arrived.
func TestFallbackHookDropsAnOldGeneration(t *testing.T) {
	h := newHookEnv(t, &seqProvider{}, &seqProvider{})
	info := FallbackInfo{From: "main", To: "fb", Model: "fb-model", Reason: "rate_limited", OK: true}

	h.a.fallbackHook(h.a.currentGen())(info)
	waitForMsgAfter[tui.NoticeMsg](t, h.c, -1, 2*time.Second)

	old := h.a.currentGen()
	if err := h.a.NewSession(getenvKey); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	before := h.c.count()
	h.a.fallbackHook(old)(info)
	h.a.sendAsyncSequenceFenced(h.a.currentGen(), []tea.Msg{tui.CompactingMsg{}})
	waitForMsgAfter[tui.CompactingMsg](t, h.c, before-1, 2*time.Second)

	if firstMsgIndex(h.c.snapshot()[before:], isNotice) >= 0 {
		t.Errorf("a notice from the old generation was delivered")
	}
}
