package app

// Tests for the m7-d9 quota gauge and the quota part of /status.
//
// Entry points, so each name can be read against what it really calls:
//   - The turn tests call App.Submit (through hookEnv.submit) and read what the
//     turn sent: a QuotaGaugeMsg after the call was recorded in the ledger.
//   - The /model test calls App.SetMainEndpoint and feeds everything the app sent
//     into a real tui.Model, so the status bar's text is what is checked.
//   - The resume test calls App.ResumeLastSession, as cmd/kirsch/main.go does.
//   - The start-up test calls App.ActiveModelInfo, the value tui.New is given.
//   - The /status tests call App.StatusInfo, what the /status command reads.

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tui"
)

// gaugeQuotas is two quotas on one endpoint: the first, a 5-hour token cap, is
// the emptier after a hookUsage1 call (1800 of 10000 tokens, 18%); the second, a
// weekly cap of 4 requests, is the fuller (1 of 4, 25%). The gauge must show the
// second, which is not the first in config order.
var gaugeQuotas = []config.Quota{
	{Window: config.QuotaWindow5h, Unit: config.QuotaUnitTokens, Limit: 10000},
	{Window: config.QuotaWindow7d, Unit: config.QuotaUnitRequests, Limit: 4},
}

// quotaGauges returns every QuotaGaugeMsg among msgs, in order.
func quotaGauges(msgs []any) []tui.QuotaGaugeMsg {
	var out []tui.QuotaGaugeMsg
	for _, m := range msgs {
		if g, ok := m.(tui.QuotaGaugeMsg); ok {
			out = append(out, g)
		}
	}
	return out
}

// seedLedger appends n calls for endpoint, each of tokens tokens (all input), made
// just now, to the quota ledger under the state root of a's config.
func seedLedger(t *testing.T, a *App, endpoint string, n int, tokens int64) {
	t.Helper()
	root, err := a.stateRoot()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 0; i < n; i++ {
		if err := session.AppendQuota(root, session.QuotaEntry{Time: now, Endpoint: endpoint, Input: tokens}, now); err != nil {
			t.Fatal(err)
		}
	}
}

// TestQuotaGaugeAfterRecordedCall: entry point App.Submit. With two quotas on
// main, the gauge sent after the call is the fullest one (the 7-day request cap at
// 25%), not the first in config order (the 5-hour token cap at 18%).
func TestQuotaGaugeAfterRecordedCall(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": gaugeQuotas}

	msgs := h.submit()

	gs := quotaGauges(msgs)
	if len(gs) != 1 {
		t.Fatalf("QuotaGaugeMsg count = %d, want 1: %#v", len(gs), msgs)
	}
	if want := (tui.QuotaGauge{Show: true, Window: "7d", Percent: 25}); gs[0].Gauge != want {
		t.Errorf("gauge = %+v, want %+v", gs[0].Gauge, want)
	}
	// The gauge is sent after the call's own usage messages.
	gi := firstMsgIndex(msgs, func(m any) bool { _, ok := m.(tui.QuotaGaugeMsg); return ok })
	si := firstMsgIndex(msgs, func(m any) bool { _, ok := m.(tui.SessionUsageMsg); return ok })
	if si < 0 || gi < si {
		t.Errorf("QuotaGaugeMsg at %d, SessionUsageMsg at %d; want the gauge after the usage", gi, si)
	}
}

// TestQuotaGaugeTokenUnitAndOver: entry point App.Submit. A token quota counts
// input + output + cache read + cache write (1800 for hookUsage1) over earlier
// calls in the ledger, and passes 100%.
func TestQuotaGaugeTokenUnitAndOver(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": {{Window: config.QuotaWindow5h, Unit: config.QuotaUnitTokens, Limit: 2000}}}
	seedLedger(t, h.a, "main", 1, 400) // 400 + 1800 = 2200 of 2000

	msgs := h.submit()

	gs := quotaGauges(msgs)
	if len(gs) != 1 {
		t.Fatalf("QuotaGaugeMsg count = %d, want 1: %#v", len(gs), msgs)
	}
	if want := (tui.QuotaGauge{Show: true, Window: "5h", Percent: 110}); gs[0].Gauge != want {
		t.Errorf("gauge = %+v, want %+v", gs[0].Gauge, want)
	}
}

// TestQuotaGaugeAbsentWithoutQuota: entry point App.Submit. With no quota on main
// a turn sends no QuotaGaugeMsg, and a quota on another endpoint does not count.
func TestQuotaGaugeAbsentWithoutQuota(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"fb": gaugeQuotas}

	msgs := h.submit()

	if gs := quotaGauges(msgs); len(gs) != 0 {
		t.Errorf("QuotaGaugeMsg sent with no quota on main: %#v", gs)
	}
	if got := h.a.quotaStatusLine(); got != "" {
		t.Errorf("quotaStatusLine = %q, want empty", got)
	}
}

// TestQuotaGaugeCompaction: entry point App.Submit with a compaction. The summary
// call is recorded in the ledger and refreshes the gauge too: two gauges arrive,
// one after the summary call and one after the turn, and the second counts both.
func TestQuotaGaugeCompaction(t *testing.T) {
	r := newRoleEnv(t, "", map[string]*seqProvider{"main": summaryThenTurn(), "cmp": idleProvider(), "alt": idleProvider()})
	r.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": {{Window: config.QuotaWindow7d, Unit: config.QuotaUnitRequests, Limit: 4}}}
	r.seed(8, compactionThreshold+2500)

	msgs := r.submit()

	gs := quotaGauges(msgs)
	if len(gs) != 2 {
		t.Fatalf("QuotaGaugeMsg count = %d, want 2 (summary, then turn): %#v", len(gs), gs)
	}
	if gs[0].Gauge.Percent != 25 || gs[1].Gauge.Percent != 50 {
		t.Errorf("gauge percents = %d then %d, want 25 then 50", gs[0].Gauge.Percent, gs[1].Gauge.Percent)
	}
}

// TestQuotaGaugeFollowsModelChange: entry point App.SetMainEndpoint, with the
// messages fed into a real tui.Model. The gauge shows on main, goes with a switch
// to fb (no quota), and is back from the ledger on a switch to main.
func TestQuotaGaugeFollowsModelChange(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": gaugeQuotas}
	h.a.SetGetenv(getenvKey)
	h.submit()

	m, n := frameWith(newFrameModel(), h.c.snapshot(), 0)
	if !strings.Contains(m.View(), "quota 7d 25%") {
		t.Fatalf("no gauge on main after the call:\n%s", m.View())
	}

	if err := h.a.SetMainEndpoint("fb"); err != nil {
		t.Fatalf("SetMainEndpoint(fb): %v", err)
	}
	waitForMsgAfter[tui.ModelChangedMsg](t, h.c, n-1, 2*time.Second)
	after := h.c.snapshot()[n:]
	if gs := quotaGauges(after); len(gs) != 0 {
		t.Errorf("QuotaGaugeMsg sent for fb, which has no quota: %#v", gs)
	}
	m, n = frameWith(m, h.c.snapshot(), n)
	if strings.Contains(m.View(), "quota") {
		t.Errorf("gauge still shown on fb:\n%s", m.View())
	}

	if err := h.a.SetMainEndpoint("main"); err != nil {
		t.Fatalf("SetMainEndpoint(main): %v", err)
	}
	waitForMsgAfter[tui.QuotaGaugeMsg](t, h.c, n-1, 2*time.Second)
	m, _ = frameWith(m, h.c.snapshot(), n)
	if !strings.Contains(m.View(), "quota 7d 25%") {
		t.Errorf("gauge not back on main:\n%s", m.View())
	}
}

// TestSetMainEndpointDoesNotReadLedgerOnCallerGoroutine: entry point
// App.SetMainEndpoint, which the TUI calls on its update loop. The ledger read is
// held by quotaReadHook. SetMainEndpoint must still return, the ModelChangedMsg
// must be delivered while the read is held, and the gauge must arrive only after
// the hook is released. A synchronous read would block SetMainEndpoint on the hook.
func TestSetMainEndpointDoesNotReadLedgerOnCallerGoroutine(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": gaugeQuotas}
	h.a.SetGetenv(getenvKey)
	h.submit()
	if err := h.a.SetMainEndpoint("fb"); err != nil {
		t.Fatalf("SetMainEndpoint(fb): %v", err)
	}
	n := len(h.c.snapshot())

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	releaseOnce := func() { once.Do(func() { close(release) }) }
	t.Cleanup(releaseOnce) // never leave the read goroutine held if the test fails
	h.a.quotaReadHook = func() {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-release
	}

	returned := make(chan error, 1)
	go func() { returned <- h.a.SetMainEndpoint("main") }()
	select {
	case err := <-returned:
		if err != nil {
			t.Fatalf("SetMainEndpoint(main): %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SetMainEndpoint did not return while the ledger read was held: it reads the ledger on its caller's goroutine")
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the ledger read never started")
	}
	waitForMsgAfter[tui.ModelChangedMsg](t, h.c, n-1, 2*time.Second)
	if gs := quotaGauges(h.c.snapshot()[n:]); len(gs) != 0 {
		t.Fatalf("gauge delivered while the read was held: %#v", gs)
	}

	releaseOnce()
	waitForMsgAfter[tui.QuotaGaugeMsg](t, h.c, n-1, 2*time.Second)
	after := h.c.snapshot()[n:]
	mi := firstMsgIndex(after, func(m any) bool { _, ok := m.(tui.ModelChangedMsg); return ok })
	gi := firstMsgIndex(after, func(m any) bool { _, ok := m.(tui.QuotaGaugeMsg); return ok })
	if mi < 0 || gi < mi {
		t.Errorf("ModelChangedMsg at %d, QuotaGaugeMsg at %d; want the gauge after the clear", mi, gi)
	}
}

// holdHook returns a hook that stops its caller until release is called, and a
// channel that is closed when the hook was first entered. release is safe to call
// more than once, and runs at test cleanup, so a failed test never leaves a
// goroutine held.
func holdHook(t *testing.T) (hook func(), entered <-chan struct{}, release func()) {
	t.Helper()
	in := make(chan struct{})
	rel := make(chan struct{})
	var enterOnce, relOnce sync.Once
	release = func() { relOnce.Do(func() { close(rel) }) }
	t.Cleanup(release)
	hook = func() {
		enterOnce.Do(func() { close(in) })
		<-rel
	}
	return hook, in, release
}

// TestQuotaGaugeStaleReadAfterSwitchToEndpointWithoutQuota: entry points
// App.SetMainEndpoint, with the messages fed into a real tui.Model. Main is "fb"
// (no quota) and is switched to "main" (a quota); that switch's read passes its
// "main is still this endpoint" check and is held just before it queues the gauge
// (quotaQueueHook). Main then moves back to "fb" while it is held. Released, the
// stale gauge must not land after fb's clear: fb has no quota, so nothing follows
// to correct it, and the bar must end with no gauge. The step between the check and
// the queueing is the window the old code left open.
func TestQuotaGaugeStaleReadAfterSwitchToEndpointWithoutQuota(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": gaugeQuotas}
	h.a.SetGetenv(getenvKey)
	h.submit()
	if err := h.a.SetMainEndpoint("fb"); err != nil {
		t.Fatalf("SetMainEndpoint(fb): %v", err)
	}
	m, n := frameWith(newFrameModel(), h.c.snapshot(), 0)

	hook, entered, release := holdHook(t)
	h.a.quotaQueueHook = hook
	if err := h.a.SetMainEndpoint("main"); err != nil {
		t.Fatalf("SetMainEndpoint(main): %v", err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the gauge goroutine never reached the queueing step")
	}

	// Back to fb while the gauge for main is held at the queueing step. With the
	// lock this call waits for the goroutine, so it may not return until release;
	// either way the outcome below must be the same.
	done := make(chan error, 1)
	go func() { done <- h.a.SetMainEndpoint("fb") }()
	var switchErr error
	returned := false
	select {
	case switchErr = <-done:
		returned = true
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if !returned {
		select {
		case switchErr = <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("SetMainEndpoint(fb) did not return after the hold was released")
		}
	}
	if switchErr != nil {
		t.Fatalf("SetMainEndpoint(fb): %v", switchErr)
	}
	// Both clears must have arrived (the one for main, the one for fb) before the
	// frame is judged, and a short settle lets a stale gauge, if the code queues
	// one, reach the collector.
	deadline := time.Now().Add(2 * time.Second)
	for {
		clears := 0
		for _, msg := range h.c.snapshot()[n:] {
			if _, ok := msg.(tui.ModelChangedMsg); ok {
				clears++
			}
		}
		if clears >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("want 2 ModelChangedMsgs after the first frame, got %d", clears)
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	m, _ = frameWith(m, h.c.snapshot(), n)
	if strings.Contains(m.View(), "quota") {
		t.Errorf("a gauge for main is on the bar after the switch back to fb, which has no quota:\n%s", m.View())
	}
}

// settleAfterClears waits until count ModelChangedMsgs have arrived after index n
// of c's messages, and then a short while more so that a stale gauge, if the code
// queues one, reaches the collector before the frame is judged.
func settleAfterClears(t *testing.T, c *collector, n, count int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		clears := 0
		for _, msg := range c.snapshot()[n:] {
			if _, ok := msg.(tui.ModelChangedMsg); ok {
				clears++
			}
		}
		if clears >= count {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("want %d ModelChangedMsgs after the first frame, got %d", count, clears)
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
}

// TestQuotaGaugeReadIsForItsEndpointNotForMain: entry points
// App.sendQuotaGaugeAsync (called directly, so the read can start while main is
// elsewhere) and App.SetMainEndpoint, with the messages fed into a real tui.Model.
// Main is "main" (a quota at 25%) and "fb" has none. A gauge read for "fb" starts
// while main is still "main", and is held there (quotaReadHook); main then moves to
// "fb"; released, the read passes the "main is still this endpoint" check. It must
// have read fb's quotas, which are none, and send nothing: the figure of "main"
// must not land on fb's bar after fb's clear. This is the B, C, B case: a read begun
// under another main that is main again by the time it queues.
func TestQuotaGaugeReadIsForItsEndpointNotForMain(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": gaugeQuotas}
	h.a.SetGetenv(getenvKey)
	h.submit()
	m, n := frameWith(newFrameModel(), h.c.snapshot(), 0)
	if !strings.Contains(m.View(), "quota 7d 25%") {
		t.Fatalf("setup: no gauge on main:\n%s", m.View())
	}
	if msgs := h.a.quotaGaugeMsgsNow("fb"); len(msgs) != 0 {
		t.Fatalf("quotaGaugeMsgsNow(fb) = %#v while main is main, want nothing: fb has no quota", msgs)
	}

	hook, entered, release := holdHook(t)
	h.a.quotaReadHook = hook
	h.a.sendQuotaGaugeAsync(h.a.currentGen(), "fb")
	// A read for fb that is for fb reaches no ledger and never calls the hook, so
	// this wait ends by timeout when the code is right; it only lets a read that
	// is for main (the old behaviour) get as far as the hook before main moves.
	select {
	case <-entered:
	case <-time.After(300 * time.Millisecond):
	}

	if err := h.a.SetMainEndpoint("fb"); err != nil {
		t.Fatalf("SetMainEndpoint(fb): %v", err)
	}
	release()
	settleAfterClears(t, h.c, n, 1)
	m, _ = frameWith(m, h.c.snapshot(), n)
	if strings.Contains(m.View(), "quota") {
		t.Errorf("the gauge of main is on the bar after the switch to fb, which has no quota:\n%s", m.View())
	}
}

// TestQuotaGaugeReadDoneAfterMainMovedIsDropped: entry points
// App.sendQuotaGaugeAsync (called directly) and App.SetMainEndpoint, with the
// messages fed into a real tui.Model. Main is "main" (a quota at 25%) and "fb" has
// none. A gauge read for "main", which is a read that finds a quota, is held in the
// ledger read (quotaReadHook); main then moves to "fb"; released, the read has a
// gauge in hand and only the "main is still this endpoint" check in the gauge
// goroutine stops it from landing on fb's bar after fb's clear. The bar must end
// with no gauge. The test above holds a read for "fb", which finds no quota and
// sends nothing with or without that check, so it cannot catch the check's removal.
func TestQuotaGaugeReadDoneAfterMainMovedIsDropped(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": gaugeQuotas}
	h.a.SetGetenv(getenvKey)
	h.submit()
	m, n := frameWith(newFrameModel(), h.c.snapshot(), 0)
	if !strings.Contains(m.View(), "quota 7d 25%") {
		t.Fatalf("setup: no gauge on main:\n%s", m.View())
	}

	hook, entered, release := holdHook(t)
	h.a.quotaReadHook = hook
	h.a.sendQuotaGaugeAsync(h.a.currentGen(), "main")
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the ledger read for main never started")
	}

	if err := h.a.SetMainEndpoint("fb"); err != nil {
		t.Fatalf("SetMainEndpoint(fb): %v", err)
	}
	release()
	settleAfterClears(t, h.c, n, 1)
	if gs := quotaGauges(h.c.snapshot()[n:]); len(gs) != 0 {
		t.Errorf("a gauge was queued after main moved to fb: %#v", gs)
	}
	m, _ = frameWith(m, h.c.snapshot(), n)
	if strings.Contains(m.View(), "quota") {
		t.Errorf("the gauge of main is on the bar after the switch to fb, which has no quota:\n%s", m.View())
	}
}

// staleGaugeEnv is an agentEnv with a quota on "quickep" (one ledger call, 25%) and
// the profile "r-quick" (role quick, [models].quick = quickep) in use, so main is
// "quickep". "dflt", the configured main, has no quota. The returned frame model has
// seen everything so far, n is the index of the first message it has not seen, and
// hold is the hook that stops the gauge goroutine at the queueing step (see
// quotaQueueHook), already installed. The gauge goroutine for quickep, started by
// the switch to r-quick, is held there with gaugeMu.
func staleGaugeEnv(t *testing.T) (e *agentEnv, m tui.Model, n int, release func()) {
	t.Helper()
	e, _ = newAgentEnv(t, quickConfig(), 0, map[string]string{
		"r-quick": profileFile("q.", "role: quick"),
	})
	e.cfg.Provider.Quotas = map[string][]config.Quota{"quickep": gaugeQuotas}
	seedLedger(t, e.App, "quickep", 1, 10)
	m, n = frameWith(newFrameModel(), e.c.snapshot(), 0)

	hook, entered, release := holdHook(t)
	e.quotaQueueHook = hook
	agentMustSet(t, e.App, "r-quick")
	if got := e.mainEndpoint(); got != "quickep" {
		t.Fatalf("setup: main is %q after the switch to r-quick, want quickep", got)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the gauge goroutine never reached the queueing step")
	}
	return e, m, n, release
}

// checkNoStaleGauge runs move (a change of main from quickep to dflt) while the
// gauge goroutine for quickep is held at its queueing step, releases it, and
// checks the bar ends with no gauge: dflt has no quota, so nothing follows to
// correct a stale quickep gauge queued after dflt's clear. With gaugeMu held by the
// switch the move waits for the goroutine, so it may not return until release;
// either way the outcome must be the same.
func checkNoStaleGauge(t *testing.T, e *agentEnv, m tui.Model, n int, release func(), move func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- move() }()
	var moveErr error
	returned := false
	select {
	case moveErr = <-done:
		returned = true
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if !returned {
		select {
		case moveErr = <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("the move did not return after the hold was released")
		}
	}
	if moveErr != nil {
		t.Fatalf("move: %v", moveErr)
	}
	if got := e.mainEndpoint(); got != "dflt" {
		t.Fatalf("main is %q after the move, want dflt", got)
	}
	// Two clears: the one for quickep (the switch to r-quick) and the one for dflt.
	settleAfterClears(t, e.c, n, 2)
	m, _ = frameWith(m, e.c.snapshot(), n)
	if strings.Contains(m.View(), "quota") {
		t.Errorf("a gauge for quickep is on the bar after main moved to dflt, which has no quota:\n%s", m.View())
	}
}

// TestQuotaGaugeStaleReadDuringSetAgent: entry points App.SetAgent, with the
// messages fed into a real tui.Model. A gauge for quickep, read while main was
// quickep, is held at its queueing step (quotaQueueHook) while SetAgent("none")
// moves main to dflt, which has no quota. Without the lock SetAgent holds across
// the change of profile and the queueing of its clear, the stale gauge would land
// after dflt's clear and stay.
func TestQuotaGaugeStaleReadDuringSetAgent(t *testing.T) {
	e, m, n, release := staleGaugeEnv(t)
	checkNoStaleGauge(t, e, m, n, release, func() error { return e.SetAgent(agent.NoneName) })
}

// TestQuotaGaugeStaleReadDuringLoadProfiles: entry point App.LoadProfiles, with the
// messages fed into a real tui.Model. The same as the SetAgent test, but main moves
// because the profile in use, r-quick, is edited to role main and the reload
// applies it: the main endpoint goes from quickep back to dflt.
func TestQuotaGaugeStaleReadDuringLoadProfiles(t *testing.T) {
	e, m, n, release := staleGaugeEnv(t)
	e.put("r-quick", profileFile("q.", "role: main"))
	checkNoStaleGauge(t, e, m, n, release, func() error {
		if warns := e.LoadProfiles(); len(warns) != 0 {
			return fmt.Errorf("LoadProfiles warnings: %q", warns)
		}
		return nil
	})
}

// TestQuotaGaugeAfterNewSessionDuringRead: entry points App.SetMainEndpoint and
// App.NewSession, with the messages fed into a real tui.Model. Main has a quota.
// After a /model that cleared the bar, the read for the new gauge is held, /new
// bumps the generation, and the read is released. The held read's gauge is dropped
// by the fence (it was queued for the old session), so the new session's own gauge,
// which NewSession sends, must be the one that ends up on the bar.
func TestQuotaGaugeAfterNewSessionDuringRead(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": gaugeQuotas}
	h.a.SetGetenv(getenvKey)
	h.submit()
	if err := h.a.SetMainEndpoint("fb"); err != nil {
		t.Fatalf("SetMainEndpoint(fb): %v", err)
	}
	m, n := frameWith(newFrameModel(), h.c.snapshot(), 0)

	hook, entered, release := holdHook(t)
	h.a.quotaReadHook = hook
	if err := h.a.SetMainEndpoint("main"); err != nil {
		t.Fatalf("SetMainEndpoint(main): %v", err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the ledger read never started")
	}
	// The clear for main is delivered; the bar has no gauge and the read is held.
	waitForMsgAfter[tui.ModelChangedMsg](t, h.c, n-1, 2*time.Second)

	if err := h.a.NewSession(getenvKey); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	release()
	waitForMsgAfter[tui.QuotaGaugeMsg](t, h.c, n-1, 2*time.Second)
	m, _ = frameWith(m, h.c.snapshot(), n)
	if !strings.Contains(m.View(), "quota 7d 25%") {
		t.Errorf("no gauge on the bar for the new session:\n%s", m.View())
	}
}

// TestQuotaGaugeAtStart: entry point App.ActiveModelInfo, the Status the TUI is
// built with. The ledger holds one call, so a quota of 4 requests reads 25%; with
// no quota the field is the zero value.
func TestQuotaGaugeAtStart(t *testing.T) {
	cfg := config.Defaults()
	cfg.Provider.Default = "anthropic"
	cfg.Session.StorageDir = t.TempDir() + "/sessions"
	cfg.Provider.Quotas = map[string][]config.Quota{"anthropic": {{Window: config.QuotaWindow7d, Unit: config.QuotaUnitRequests, Limit: 4}}}
	a := testAppWithConfig(t, cfg, newCollector(-1))
	t.Cleanup(a.Close)
	seedLedger(t, a, "anthropic", 1, 10)

	if got, want := a.ActiveModelInfo().Quota, (tui.QuotaGauge{Show: true, Window: "7d", Percent: 25}); got != want {
		t.Errorf("Status.Quota = %+v, want %+v", got, want)
	}

	a.cfg.Provider.Quotas = nil
	if got := a.ActiveModelInfo().Quota; got != (tui.QuotaGauge{}) {
		t.Errorf("Status.Quota with no quota = %+v, want the zero value", got)
	}
}

// TestQuotaGaugeOnResume: entry point App.ResumeLastSession. After the session
// is restored a QuotaGaugeMsg follows the totals, read from the ledger; with no
// quota none is sent.
func TestQuotaGaugeOnResume(t *testing.T) {
	for _, tc := range []struct {
		name   string
		quotas map[string][]config.Quota
		want   int // QuotaGaugeMsg count
	}{
		{"quota", map[string][]config.Quota{"anthropic": {{Window: config.QuotaWindow7d, Unit: config.QuotaUnitRequests, Limit: 4}}}, 1},
		{"no quota", nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, c := resumeApp(t, t.TempDir())
			a.cfg.Provider.Quotas = tc.quotas
			writeUsageLog(t, a, resumeUsageEvents, nil)
			seedLedger(t, a, "anthropic", 3, 10)

			if err := a.ResumeLastSession(); err != nil {
				t.Fatalf("ResumeLastSession: %v", err)
			}

			// The messages arrive through the outbox; the usage message is the last
			// one the resume sends before the gauge, so wait for it first.
			sessionUsage(t, c, 1)
			if tc.want == 1 {
				waitForMsgAfter[tui.QuotaGaugeMsg](t, c, -1, 2*time.Second)
			}
			gs := quotaGauges(c.snapshot())
			if len(gs) != tc.want {
				t.Fatalf("QuotaGaugeMsg count = %d, want %d: %#v", len(gs), tc.want, c.snapshot())
			}
			if tc.want == 1 {
				if want := (tui.QuotaGauge{Show: true, Window: "7d", Percent: 75}); gs[0].Gauge != want {
					t.Errorf("gauge = %+v, want %+v", gs[0].Gauge, want)
				}
			}
		})
	}
}

// TestQuotaGaugeLedgerReadError: entry point App.quotaGaugeFor. A ledger that
// cannot be read (its path is a directory) hides the gauge, still reports the
// endpoint as one with a quota so a stale figure is replaced, and logs at Warn.
func TestQuotaGaugeLedgerReadError(t *testing.T) {
	h := newHookEnv(t, &seqProvider{}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": gaugeQuotas}
	root, err := h.a.stateRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(session.QuotaPath(root), 0o700); err != nil {
		t.Fatal(err)
	}

	g, relevant := h.a.quotaGaugeFor(root)

	if g.Show || !relevant {
		t.Errorf("quotaGaugeFor = %+v, relevant %v; want hidden and relevant", g, relevant)
	}
	if lines := linesOf(readJSONLines(t, h.debugLog), "level", "WARN"); len(lines) != 1 {
		t.Errorf("Warn log lines = %d, want 1", len(lines))
	}
	if got := h.a.quotaStatusLine(); got != "" {
		t.Errorf("quotaStatusLine on a read error = %q, want empty", got)
	}
}

// TestStatusInfoQuotaPart: entry point App.StatusInfo. Each quota of the main
// endpoint is worded as window, used of limit, unit and percent, in config order,
// with "over quota" at 100% or more; the part is empty with no quota.
func TestStatusInfoQuotaPart(t *testing.T) {
	h := newHookEnv(t, &seqProvider{}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": {
		{Window: config.QuotaWindow5h, Unit: config.QuotaUnitTokens, Limit: 1000},
		{Window: config.QuotaWindowMonth, Unit: config.QuotaUnitRequests, Limit: 10},
		{Window: config.QuotaWindow7d, Unit: config.QuotaUnitRequests, Limit: 2},
	}}
	seedLedger(t, h.a, "main", 2, 600) // 1200 tokens, 2 requests
	seedLedger(t, h.a, "fb", 5, 600)   // another endpoint's calls are not counted

	got := h.a.StatusInfo(getenvKey).Quota

	want := "5h 1200 of 1000 tokens (120%) over quota; month 2 of 10 requests (20%); 7d 2 of 2 requests (100%) over quota"
	if got != want {
		t.Errorf("StatusInfo.Quota =\n %q\nwant\n %q", got, want)
	}

	h.a.cfg.Provider.Quotas = nil
	if got := h.a.StatusInfo(getenvKey).Quota; got != "" {
		t.Errorf("StatusInfo.Quota with no quota = %q, want empty", got)
	}
}

// TestRecordQuotaCallNeverBlocksOnQuota: entry point App.recordQuotaCall. A quota
// that is already passed changes nothing about the call: it is recorded, and the
// turn completes with no error and no refusal.
func TestRecordQuotaCallNeverBlocksOnQuota(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})
	h.a.cfg.Provider.Quotas = map[string][]config.Quota{"main": {{Window: config.QuotaWindow5h, Unit: config.QuotaUnitRequests, Limit: 1}}}
	seedLedger(t, h.a, "main", 5, 1)

	msgs := h.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) || findMsgType[tui.TurnErrorMsg](msgs) {
		t.Fatalf("turn did not complete cleanly over quota: %#v", msgs)
	}
	if got := len(ledgerOf(t, h.a.layout.Root)); got != 6 {
		t.Errorf("ledger entries = %d, want 6 (5 seeded and the call)", got)
	}
	if gs := quotaGauges(msgs); len(gs) != 1 || gs[0].Gauge.Percent != 600 {
		t.Errorf("gauge = %#v, want one at 600%%", gs)
	}
}
