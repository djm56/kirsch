package session

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// at parses an RFC 3339 time or fails the test.
func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestQuotaAppendAndRead: entries come back in order, with their fields, in UTC;
// the file is 0600 and the state root 0700; a missing ledger reads as empty.
func TestQuotaAppendAndRead(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	if got, err := ReadQuota(root, time.Time{}); err != nil || len(got) != 0 {
		t.Fatalf("missing ledger: %v %v, want empty", got, err)
	}
	now := at(t, "2026-12-23T12:00:00Z")
	in := []QuotaEntry{
		{Time: now.Add(-time.Hour), Endpoint: "a", Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4},
		{Time: now, Endpoint: "b", Input: 10},
	}
	for _, e := range in {
		if err := AppendQuota(root, e, now); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	got, err := ReadQuota(root, time.Time{})
	if err != nil || len(got) != 2 {
		t.Fatalf("read = %v, %v", got, err)
	}
	for i := range in {
		if !got[i].Time.Equal(in[i].Time) || got[i].Time.Location() != time.UTC ||
			got[i].Endpoint != in[i].Endpoint || got[i].Tokens() != in[i].Tokens() {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], in[i])
		}
	}
	if got[0].Tokens() != 10 {
		t.Errorf("Tokens = %d, want 1+2+3+4", got[0].Tokens())
	}

	if runtime.GOOS != "windows" {
		fi, err := os.Stat(QuotaPath(root))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("ledger mode = %v, %v; want 0600", fi.Mode().Perm(), err)
		}
		di, err := os.Stat(root)
		if err != nil || di.Mode().Perm() != 0o700 {
			t.Errorf("state root mode = %v, %v; want 0700", di.Mode().Perm(), err)
		}
	}

	// since filters.
	late, _ := ReadQuota(root, now.Add(-time.Minute))
	if len(late) != 1 || late[0].Endpoint != "b" {
		t.Errorf("since filter = %+v", late)
	}
}

// TestQuotaZeroTimeIsNow: an entry with no time is stamped with now.
func TestQuotaZeroTimeIsNow(t *testing.T) {
	root := t.TempDir()
	now := at(t, "2026-12-23T12:00:00Z")
	if err := AppendQuota(root, QuotaEntry{Endpoint: "a", Input: 1}, now); err != nil {
		t.Fatal(err)
	}
	got, _ := ReadQuota(root, time.Time{})
	if len(got) != 1 || !got[0].Time.Equal(now) {
		t.Fatalf("got %+v", got)
	}
}

// TestQuotaTornAndInvalidLinesSkipped: a half-written last line, garbage in the
// middle, and lines with no time or endpoint are skipped and the rest is read.
func TestQuotaTornAndInvalidLinesSkipped(t *testing.T) {
	root := t.TempDir()
	body := strings.Join([]string{
		`{"time":"2026-12-23T10:00:00Z","endpoint":"a","input":5,"output":0,"cache_read":0,"cache_write":0}`,
		`not json at all`,
		`{"time":"2026-12-23T10:01:00Z","input":5}`,
		`{"endpoint":"a","input":5}`,
		`{"time":"2026-12-23T10:02:00Z","endpoint":"a","input":7,"output":0,"cache_read":0,"cache_write":0}`,
		`{"time":"2026-12-23T10:03:00Z","endpoint":"a","inp`, // torn, no newline
	}, "\n")
	if err := os.WriteFile(QuotaPath(root), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadQuota(root, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Input != 5 || got[1].Input != 7 {
		t.Fatalf("got %+v, want the two valid lines", got)
	}
	// An append after a torn tail still works and is read: the new line starts
	// after the torn text, which has no newline, so the torn text and the new line
	// are one bad line and the entry is lost. That is the cost of a torn write; it
	// must not be fatal, and the next append is whole again.
	now := at(t, "2026-12-23T11:00:00Z")
	if err := AppendQuota(root, QuotaEntry{Endpoint: "a", Input: 1}, now); err != nil {
		t.Fatalf("append after torn tail: %v", err)
	}
	if err := AppendQuota(root, QuotaEntry{Endpoint: "a", Input: 2}, now); err != nil {
		t.Fatal(err)
	}
	got, _ = ReadQuota(root, time.Time{})
	if last := got[len(got)-1]; last.Input != 2 {
		t.Errorf("last entry = %+v, want the whole append", last)
	}
}

// TestQuotaReadOutOfOrderLines: lines out of time order (a wrong clock wrote
// them) are all considered. An old line before, between and after new ones is
// skipped on its own and never ends the read, and the result is exactly what a
// full decode of every line, filtered by since, gives, in file order.
func TestQuotaReadOutOfOrderLines(t *testing.T) {
	root := t.TempDir()
	line := func(ts, ep string, in int) string {
		return `{"time":"` + ts + `","endpoint":"` + ep + `","input":` + string(rune('0'+in)) + `,"output":0,"cache_read":0,"cache_write":0}`
	}
	body := strings.Join([]string{
		line("2026-12-20T10:00:00Z", "a", 1), // old
		line("2026-12-23T10:00:00Z", "a", 2), // new
		line("2026-12-01T10:00:00Z", "a", 3), // old, after a new one
		line("2027-01-05T10:00:00Z", "a", 4), // in the future: kept, the sums leave it out
		`not json at all`,
		line("2026-12-22T10:00:00Z", "a", 5),        // exactly the cut-off
		line("2026-12-21T23:59:59Z", "a", 6),        // just before it
		`{"time":"2026-12-23T09:00:00Z","input":7}`, // new, but no endpoint
		line("2026-12-23T08:00:00Z", "b", 8),        // new, earlier than line 2
	}, "\n") + "\n"
	if err := os.WriteFile(QuotaPath(root), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	since := at(t, "2026-12-22T10:00:00Z")
	got, err := ReadQuota(root, since)
	if err != nil {
		t.Fatal(err)
	}
	// The reference: decode every line in full, then filter.
	var want []QuotaEntry
	for _, l := range strings.Split(strings.TrimSpace(body), "\n") {
		var e QuotaEntry
		if json.Unmarshal([]byte(l), &e) == nil && !e.Time.IsZero() && e.Endpoint != "" && !e.Time.Before(since) {
			want = append(want, e)
		}
	}
	if len(want) != 4 {
		t.Fatalf("fixture: reference has %d entries, want 4", len(want))
	}
	if len(got) != len(want) {
		t.Fatalf("got %d entries %+v, want %d %+v", len(got), got, len(want), want)
	}
	for i := range want {
		if !got[i].Time.Equal(want[i].Time) || got[i].Endpoint != want[i].Endpoint || got[i].Tokens() != want[i].Tokens() {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestQuotaPrune: an old first line triggers a rewrite that drops entries older
// than 32 days and unparseable lines, keeps the rest in order, and keeps the new
// entry. A first line only a little past 32 days does not trigger one.
func TestQuotaPrune(t *testing.T) {
	now := at(t, "2026-12-23T12:00:00Z")
	line := func(ts time.Time, ep string) string {
		b := QuotaEntry{Time: ts, Endpoint: ep, Input: 1}
		out, _ := jsonLine(b)
		return out
	}

	t.Run("rewrites", func(t *testing.T) {
		root := t.TempDir()
		body := line(now.Add(-40*24*time.Hour), "old") + "garbage\n" +
			line(now.Add(-31*24*time.Hour), "keep1") + line(now.Add(-time.Hour), "keep2")
		if err := os.WriteFile(QuotaPath(root), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := AppendQuota(root, QuotaEntry{Time: now, Endpoint: "new", Input: 1}, now); err != nil {
			t.Fatal(err)
		}
		got, _ := ReadQuota(root, time.Time{})
		var names []string
		for _, e := range got {
			names = append(names, e.Endpoint)
		}
		if strings.Join(names, ",") != "keep1,keep2,new" {
			t.Errorf("after prune = %v, want keep1,keep2,new", names)
		}
		raw, _ := os.ReadFile(QuotaPath(root))
		if strings.Contains(string(raw), "garbage") {
			t.Error("unparseable line survived the prune")
		}
		if fi, _ := os.Stat(QuotaPath(root)); fi != nil && runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Errorf("pruned ledger mode = %v, want 0600", fi.Mode().Perm())
		}
		left, _ := filepath.Glob(filepath.Join(root, "quota.jsonl.tmp-*"))
		if len(left) != 0 {
			t.Errorf("temporary files left: %v", left)
		}
	})

	t.Run("slack: no rewrite for a first line just past the keep", func(t *testing.T) {
		root := t.TempDir()
		// 32d12h old: past quotaKeep but inside the slack. It stays on disk even
		// though it is outside the longest window; reads still filter by window.
		body := line(now.Add(-32*24*time.Hour-12*time.Hour), "stale") + line(now.Add(-time.Hour), "keep")
		if err := os.WriteFile(QuotaPath(root), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := AppendQuota(root, QuotaEntry{Time: now, Endpoint: "new", Input: 1}, now); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(QuotaPath(root))
		if !strings.Contains(string(raw), "stale") {
			t.Error("ledger was rewritten inside the slack")
		}
	})

	t.Run("future first line triggers a rewrite that keeps future lines", func(t *testing.T) {
		root := t.TempDir()
		// Stamped 3 days ahead (a wrong clock): past the one-day slack, so the
		// file is rewritten, but no line is removed for being in the future. The
		// old line is the only one dropped.
		body := line(now.Add(3*24*time.Hour), "future") + line(now.Add(-40*24*time.Hour), "old") +
			line(now.Add(-time.Hour), "keep") + line(now.Add(12*time.Hour), "near")
		if err := os.WriteFile(QuotaPath(root), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if !quotaNeedsPrune(QuotaPath(root), now) {
			t.Fatal("quotaNeedsPrune = false for a first line 3 days ahead")
		}
		if err := AppendQuota(root, QuotaEntry{Time: now, Endpoint: "new", Input: 1}, now); err != nil {
			t.Fatal(err)
		}
		got, _ := ReadQuota(root, time.Time{})
		var names []string
		for _, e := range got {
			names = append(names, e.Endpoint)
		}
		if strings.Join(names, ",") != "future,keep,near,new" {
			t.Errorf("after prune = %v, want future,keep,near,new", names)
		}
		// The first line is still in the future, so the next append rewrites again,
		// to the same lines: the cost named in quotaNeedsPrune.
		if !quotaNeedsPrune(QuotaPath(root), now) {
			t.Error("quotaNeedsPrune = false after the rewrite; the first line is still ahead")
		}
	})

	t.Run("clock behind every line: the prune keeps every line", func(t *testing.T) {
		root := t.TempDir()
		// A clock running more than a day slow: now is behind all three lines. Every
		// line is in the future, and none may be deleted.
		slow := now.Add(-3 * 24 * time.Hour)
		body := line(now.Add(-time.Hour), "a") + line(now.Add(-30*time.Minute), "b") +
			line(now, "c")
		if err := os.WriteFile(QuotaPath(root), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if !quotaNeedsPrune(QuotaPath(root), slow) {
			t.Fatal("quotaNeedsPrune = false when now is 3 days behind the first line")
		}
		if err := AppendQuota(root, QuotaEntry{Time: slow, Endpoint: "d", Input: 1}, slow); err != nil {
			t.Fatal(err)
		}
		got, _ := ReadQuota(root, time.Time{})
		var names []string
		for _, e := range got {
			names = append(names, e.Endpoint)
		}
		if strings.Join(names, ",") != "a,b,c,d" {
			t.Errorf("after prune = %v, want a,b,c,d (nothing deleted)", names)
		}
		// pruneQuota directly: the same result with no append.
		if err := pruneQuota(QuotaPath(root), slow); err != nil {
			t.Fatal(err)
		}
		got, _ = ReadQuota(root, time.Time{})
		if len(got) != 4 {
			t.Errorf("pruneQuota left %d lines, want 4", len(got))
		}
	})

	t.Run("first line slightly in the future: no rewrite", func(t *testing.T) {
		root := t.TempDir()
		body := line(now.Add(12*time.Hour), "ahead") + line(now.Add(-time.Hour), "keep")
		if err := os.WriteFile(QuotaPath(root), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if quotaNeedsPrune(QuotaPath(root), now) {
			t.Error("quotaNeedsPrune = true for a first line 12h ahead")
		}
		if err := AppendQuota(root, QuotaEntry{Time: now, Endpoint: "new", Input: 1}, now); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(QuotaPath(root))
		if !strings.HasPrefix(string(raw), body) {
			t.Error("ledger was rewritten for a first line under a day ahead")
		}
	})
}

// jsonLine is one ledger line for a test fixture.
func jsonLine(e QuotaEntry) (string, error) {
	e.Time = e.Time.UTC()
	b, err := json.Marshal(e)
	return string(b) + "\n", err
}

// TestQuotaLockHeld: with the lock held for the whole retry window the append
// gives up with ErrLockHeld and writes nothing.
func TestQuotaLockHeld(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("advisory locks are not enforced on this platform")
	}
	root := t.TempDir()
	lock, err := acquireQuotaLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()
	err = AppendQuota(root, QuotaEntry{Endpoint: "a", Input: 1}, time.Now())
	if !errors.Is(err, ErrLockHeld) {
		t.Fatalf("err = %v, want ErrLockHeld", err)
	}
	if _, statErr := os.Stat(QuotaPath(root)); !os.IsNotExist(statErr) {
		t.Errorf("a dropped entry still created the ledger: %v", statErr)
	}
	// Its own lock file: usage.json's lock is a different file.
	if _, err := os.Stat(filepath.Join(root, "quota.jsonl.lock")); err != nil {
		t.Errorf("quota lock file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "usage.json.lock")); err == nil {
		t.Error("the quota lock touched usage.json.lock")
	}
}

// TestQuotaWindowStart covers the rolling windows and the local-month window,
// including a daylight saving change and a month boundary that differs between
// UTC and local time.
func TestQuotaWindowStart(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("America/New_York not available: %v", err)
	}

	now := at(t, "2026-03-09T15:00:00Z") // the day after the US spring-forward (2026-03-08)
	got, _ := QuotaWindowStart(QuotaWindow5h, now, ny)
	if want := now.Add(-5 * time.Hour); !got.Equal(want) {
		t.Errorf("5h = %v, want %v", got, want)
	}
	got, _ = QuotaWindowStart(QuotaWindow7d, now, ny)
	// 7d is 168 absolute hours, so across the spring-forward it is 23:00 local a
	// week ago, not midnight: the window is not stretched to match the wall clock.
	if want := now.Add(-168 * time.Hour); !got.Equal(want) {
		t.Errorf("7d = %v, want %v", got, want)
	}
	if h := got.In(ny).Hour(); h != 10 {
		t.Errorf("7d start local hour = %d, want 10 (EST a week ago, EDT now)", h)
	}

	// Month starts: local midnight on the 1st, EST in March's start (05:00Z) and
	// EDT in April's (04:00Z).
	got, _ = QuotaWindowStart(QuotaWindowMonth, now, ny)
	if want := at(t, "2026-03-01T05:00:00Z"); !got.Equal(want) {
		t.Errorf("month (March) = %v, want %v", got.UTC(), want)
	}
	got, _ = QuotaWindowStart(QuotaWindowMonth, at(t, "2026-04-15T12:00:00Z"), ny)
	if want := at(t, "2026-04-01T04:00:00Z"); !got.Equal(want) {
		t.Errorf("month (April) = %v, want %v", got.UTC(), want)
	}
	// now itself just after local midnight on the 1st but still the previous day in
	// UTC cannot happen for New York (behind UTC); try a zone ahead of UTC.
	if tokyo, err := time.LoadLocation("Asia/Tokyo"); err == nil {
		// 2026-03-31T16:00Z is 2026-04-01 01:00 in Tokyo: April locally, March in UTC.
		got, _ = QuotaWindowStart(QuotaWindowMonth, at(t, "2026-03-31T16:00:00Z"), tokyo)
		if want := at(t, "2026-03-31T15:00:00Z"); !got.Equal(want) {
			t.Errorf("month (Tokyo) = %v, want %v", got.UTC(), want)
		}
	}

	if _, err := QuotaWindowStart("1h", now, ny); err == nil {
		t.Error("an unknown window was accepted")
	}
}

// TestQuotaPercent: the percent rounds down, so 79.9% is 79, and a bad limit is 0.
func TestQuotaPercent(t *testing.T) {
	tests := []struct {
		used, limit int64
		want        int
	}{
		{0, 100, 0},
		{79, 100, 79},
		{799, 1000, 79},
		{80, 100, 80},
		{100, 100, 100},
		{150, 100, 150},
		{5, 0, 0},
		{5, -1, 0},
		{-5, 100, 0},
		{math.MaxInt64, math.MaxInt64, 100},
	}
	for _, tc := range tests {
		if got := QuotaPercent(tc.used, tc.limit); got != tc.want {
			t.Errorf("QuotaPercent(%d, %d) = %d, want %d", tc.used, tc.limit, got, tc.want)
		}
	}
	s := QuotaSum{Tokens: 7, Requests: 3}
	if s.Of("tokens") != 7 || s.Of("requests") != 3 || s.Of("x") != 0 {
		t.Errorf("Of = %d %d %d", s.Of("tokens"), s.Of("requests"), s.Of("x"))
	}
}

// TestSumQuota: tokens add all four counts, requests count entries, endpoints are
// kept apart, the rolling edge is exclusive, the month window is local, and a call
// stamped in the future is left out.
func TestSumQuota(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("America/New_York not available: %v", err)
	}
	now := at(t, "2026-04-02T12:00:00Z")
	entries := []QuotaEntry{
		// 2026-04-01T03:30Z is 23:30 on 31 March in New York: March locally, April in UTC.
		{Time: at(t, "2026-04-01T03:30:00Z"), Endpoint: "go", Input: 100},
		// 2026-04-01T04:00Z is exactly local midnight on 1 April (EDT): in the month.
		{Time: at(t, "2026-04-01T04:00:00Z"), Endpoint: "go", Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4},
		{Time: now.Add(-5 * time.Hour), Endpoint: "go", Input: 1000},          // exactly 5h old: out of 5h
		{Time: now.Add(-5*time.Hour + time.Second), Endpoint: "go", Input: 7}, // just inside
		{Time: now.Add(-time.Minute), Endpoint: "other", Input: 50},
		{Time: now.Add(time.Hour), Endpoint: "go", Input: 9999}, // future
	}

	sum := func(ep, w string) QuotaSum {
		s, err := SumQuota(entries, ep, w, now, ny)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := sum("go", QuotaWindow5h); s.Tokens != 7 || s.Requests != 1 {
		t.Errorf("go 5h = %+v, want 7 tokens, 1 request", s)
	}
	if s := sum("go", QuotaWindow7d); s.Tokens != 100+10+1000+7 || s.Requests != 4 {
		t.Errorf("go 7d = %+v", s)
	}
	// The month window: the 23:30 March call is out, the midnight one is in.
	if s := sum("go", QuotaWindowMonth); s.Tokens != 10+1000+7 || s.Requests != 3 {
		t.Errorf("go month = %+v, want 1017 tokens, 3 requests", s)
	}
	if s := sum("other", QuotaWindow5h); s.Tokens != 50 || s.Requests != 1 {
		t.Errorf("other 5h = %+v", s)
	}
	if s := sum("none", QuotaWindowMonth); s != (QuotaSum{}) {
		t.Errorf("unknown endpoint = %+v, want zero", s)
	}
	if _, err := SumQuota(entries, "go", "1h", now, ny); err == nil {
		t.Error("an unknown window was accepted")
	}
}
