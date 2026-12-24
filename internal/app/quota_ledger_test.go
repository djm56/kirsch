package app

import (
	"os"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tui"
)

// ledgerOf returns every entry of the quota ledger under root, in order.
func ledgerOf(t *testing.T, root string) []session.QuotaEntry {
	t.Helper()
	got, err := session.ReadQuota(root, time.Time{})
	if err != nil {
		t.Fatalf("ReadQuota: %v", err)
	}
	return got
}

// wantEntry checks one ledger entry: the endpoint that served the call and the
// four token counts the provider reported.
func wantEntry(t *testing.T, what string, got session.QuotaEntry, endpoint string, u provider.Usage) {
	t.Helper()
	if got.Endpoint != endpoint {
		t.Errorf("%s: endpoint = %q, want %q", what, got.Endpoint, endpoint)
	}
	if got.Input != int64(u.InputTokens) || got.Output != int64(u.OutputTokens) ||
		got.CacheRead != int64(u.CacheReadTokens) || got.CacheWrite != int64(u.CacheWriteTokens) {
		t.Errorf("%s: tokens = %d/%d/%d/%d, want %+v", what, got.Input, got.Output, got.CacheRead, got.CacheWrite, u)
	}
	if got.Time.IsZero() || time.Since(got.Time) > time.Minute {
		t.Errorf("%s: time = %v, want about now", what, got.Time)
	}
}

// TestQuotaLedgerMainTurn: a turn answered by main appends one entry under main's
// name, with no quota configured, and the entry matches usage.json's totals.
func TestQuotaLedgerMainTurn(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})

	msgs := h.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Fatalf("turn did not complete: %#v", msgs)
	}
	got := ledgerOf(t, h.a.layout.Root)
	if len(got) != 1 {
		t.Fatalf("ledger = %+v, want one entry", got)
	}
	wantEntry(t, "main turn", got[0], "main", hookUsage1)
	u, _ := session.ReadUsage(h.a.layout.Root)
	if got[0].Tokens() != u.TotalTokens {
		t.Errorf("ledger tokens %d != usage.json total %d", got[0].Tokens(), u.TotalTokens)
	}
}

// TestQuotaLedgerFallbackTurn: when main fails and the fallback answers, the call
// is counted under the fallback, and the failed attempt on main adds nothing.
func TestQuotaLedgerFallbackTurn(t *testing.T) {
	h := newHookEnv(t,
		&seqProvider{steps: []*scriptProvider{failStep()}},
		&seqProvider{steps: []*scriptProvider{answerStep("fb reply", hookUsage1)}})

	msgs := h.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Fatalf("turn did not complete: %#v", msgs)
	}
	got := ledgerOf(t, h.a.layout.Root)
	if len(got) != 1 {
		t.Fatalf("ledger = %+v, want one entry", got)
	}
	wantEntry(t, "fallback turn", got[0], "fb", hookUsage1)
}

// TestQuotaLedgerFallbackThenMain: after a call went to the fallback, the next
// call (main answers again) is counted under main. The answered endpoint does not
// stick.
func TestQuotaLedgerFallbackThenMain(t *testing.T) {
	h := newHookEnv(t,
		&seqProvider{steps: []*scriptProvider{failStep(), answerStep("done", hookUsage2)}},
		&seqProvider{steps: []*scriptProvider{answerStep(compactionSummary, hookUsage1)}})
	h.seed(8, compactionThreshold+2500)

	msgs := h.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Fatalf("turn did not complete: %#v", msgs)
	}
	got := ledgerOf(t, h.a.layout.Root)
	if len(got) != 2 {
		t.Fatalf("ledger = %+v, want the summary (fb) then the turn (main)", got)
	}
	wantEntry(t, "summary on the fallback", got[0], "fb", hookUsage1)
	wantEntry(t, "turn on main", got[1], "main", hookUsage2)
}

// TestQuotaLedgerCompactEndpoint: a summary call on a separate compact endpoint is
// counted under that endpoint, and the turn after it under main. Both count as a
// request, so the compaction counts in requests as well as tokens.
func TestQuotaLedgerCompactEndpoint(t *testing.T) {
	r := newRoleEnv(t, "cmp", map[string]*seqProvider{
		"main": {steps: []*scriptProvider{answerStep("done", hookUsage2)}},
		"cmp":  summaryProvider(hookUsage1), "alt": idleProvider(),
	})
	r.seed(8, compactionThreshold+2500)

	msgs := r.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) {
		t.Fatalf("turn did not complete: %#v", msgs)
	}
	got := ledgerOf(t, r.a.layout.Root)
	if len(got) != 2 {
		t.Fatalf("ledger = %+v, want two entries", got)
	}
	wantEntry(t, "summary on cmp", got[0], "cmp", hookUsage1)
	wantEntry(t, "turn on main", got[1], "main", hookUsage2)
	now := time.Now()
	for ep, want := range map[string]int64{"cmp": 1, "main": 1} {
		s, err := session.SumQuota(got, ep, session.QuotaWindow5h, now, time.Local)
		if err != nil || s.Requests != want {
			t.Errorf("%s requests = %+v, %v; want %d", ep, s, err, want)
		}
	}
}

// TestQuotaLedgerCompactOnMain: with no separate compact endpoint the summary is
// counted under main.
func TestQuotaLedgerCompactOnMain(t *testing.T) {
	r := newRoleEnv(t, "", map[string]*seqProvider{"main": summaryThenTurn(), "cmp": idleProvider(), "alt": idleProvider()})
	r.seed(8, compactionThreshold+2500)

	r.submit()

	got := ledgerOf(t, r.a.layout.Root)
	if len(got) != 2 {
		t.Fatalf("ledger = %+v, want two entries", got)
	}
	wantEntry(t, "summary on main", got[0], "main", hookUsage1)
	wantEntry(t, "turn on main", got[1], "main", hookUsage2)
}

// TestQuotaLedgerManualCompactEndpoint: /compact on a separate compact endpoint is
// counted under it.
func TestQuotaLedgerManualCompactEndpoint(t *testing.T) {
	r := newRoleEnv(t, "cmp", map[string]*seqProvider{
		"main": idleProvider(), "cmp": summaryProvider(hookUsage1), "alt": idleProvider(),
	})
	r.seed(6, 15000)

	msg := r.a.ManualCompact(getenvKey)

	if msg.Outcome != tui.ManualCompactApplied {
		t.Fatalf("ManualCompact outcome = %#v, want applied", msg)
	}
	got := ledgerOf(t, r.a.layout.Root)
	if len(got) != 1 {
		t.Fatalf("ledger = %+v, want one entry", got)
	}
	wantEntry(t, "manual compaction on cmp", got[0], "cmp", hookUsage1)
}

// TestQuotaLedgerWriteFailureDoesNotFailTheTurn: a ledger that cannot be written
// (its path is a directory) is logged and dropped; the turn completes and
// usage.json is still updated.
func TestQuotaLedgerWriteFailureDoesNotFailTheTurn(t *testing.T) {
	h := newHookEnv(t, &seqProvider{steps: []*scriptProvider{answerStep("ok", hookUsage1)}}, &seqProvider{})
	// The layout is made on the first Submit; the state root it will use is known.
	root, err := session.StateRoot(h.a.cfg.Session.StorageDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(session.QuotaPath(root), 0o700); err != nil {
		t.Fatal(err)
	}

	msgs := h.submit()

	if !findMsgType[tui.TurnCompleteMsg](msgs) || findMsgType[tui.TurnErrorMsg](msgs) {
		t.Fatalf("turn did not complete cleanly: %#v", msgs)
	}
	u, err := session.ReadUsage(h.a.layout.Root)
	if err != nil {
		t.Fatalf("ReadUsage: %v", err)
	}
	if u.TotalTokens == 0 {
		t.Error("usage.json was not updated")
	}
	dbg := linesOf(readJSONLines(t, h.debugLog), "msg", "quota ledger update failed")
	if len(dbg) != 1 {
		t.Errorf("quota ledger update failed log lines = %d, want 1", len(dbg))
	}
}
