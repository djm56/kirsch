package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
)

// writeUsageEvents writes a session log through Store holding two grant events
// (non-usage events the sum must skip), one before and one after the given
// usage events, and returns its path.
func writeUsageEvents(t *testing.T, usages ...agent.Usage) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	s, err := New(path, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.RecordScopeGranted("run_command", "go test ./...")
	for _, u := range usages {
		s.RecordUsage(u)
	}
	s.RecordScopeGranted("run_command", "git status")
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return path
}

// appendRaw appends s to the file at path.
func appendRaw(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

// TestLoadUsageTotalsSumsUsageEvents writes three usage events through
// Store.RecordUsage and checks each of the four fields of the sum. Every field
// gets a distinct value, so a crossed field fails.
func TestLoadUsageTotalsSumsUsageEvents(t *testing.T) {
	path := writeUsageEvents(t,
		agent.Usage{InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 30, CacheWriteTokens: 7},
		agent.Usage{InputTokens: 2000, OutputTokens: 300},
		agent.Usage{InputTokens: 500, OutputTokens: 50, CacheReadTokens: 10, CacheWriteTokens: 5},
	)

	got, err := LoadUsageTotals(path)
	if err != nil {
		t.Fatalf("LoadUsageTotals: %v", err)
	}
	// The third event is the only waste: the first call's write (7) is the first
	// write, and the second writes nothing.
	want := UsageTotals{
		InputTokens: 3500, OutputTokens: 550, CacheReadTokens: 40, CacheWriteTokens: 12,
		TurnCalls: 3, CacheWasteTokens: 5, CacheWasteCalls: 1, TurnCacheTokens: 52,
	}
	if got != want {
		t.Errorf("totals = %+v, want %+v", got, want)
	}
}

// TestLoadUsageTotalsCacheWaste covers the waste rule on the log: the first turn
// call's write is not waste, later writes are, a call that only reads does not
// grow it, and a compaction summary's write is in the token sums but neither in
// the waste nor in the turn-call count, wherever it falls (before the first turn
// call, after it).
func TestLoadUsageTotalsCacheWaste(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	s, err := New(path, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.RecordCompactionUsage(agent.Usage{CacheWriteTokens: 1000}) // before any turn call: not the first call
	s.RecordUsage(agent.Usage{CacheWriteTokens: 100})            // first turn call: not waste
	s.RecordUsage(agent.Usage{CacheReadTokens: 100})             // read only
	s.RecordUsage(agent.Usage{CacheReadTokens: 100, CacheWriteTokens: 20})
	s.RecordCompactionUsage(agent.Usage{CacheWriteTokens: 500}) // summary: not waste
	s.RecordUsage(agent.Usage{CacheReadTokens: 120})            // unchanged turn: no growth
	s.RecordUsage(agent.Usage{CacheReadTokens: 120, CacheWriteTokens: 3})
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got, err := LoadUsageTotals(path)
	if err != nil {
		t.Fatalf("LoadUsageTotals: %v", err)
	}
	if got.TurnCalls != 5 || got.CacheWasteTokens != 23 || got.CacheWasteCalls != 2 {
		t.Errorf("turn calls %d, waste tokens %d, waste calls %d; want 5, 23, 2",
			got.TurnCalls, got.CacheWasteTokens, got.CacheWasteCalls)
	}
	// Turn cache tokens: 100 + 100 + (100+20) + 120 + (120+3) = 563; the two
	// compaction writes (1500) are not in it.
	if got.TurnCacheTokens != 563 {
		t.Errorf("TurnCacheTokens = %d, want 563 (compaction cache tokens excluded)", got.TurnCacheTokens)
	}
	if got.CacheWriteTokens != 1623 {
		t.Errorf("CacheWriteTokens = %d, want 1623 (compaction writes stay in the sum)", got.CacheWriteTokens)
	}
}

// TestLoadUsageTotalsOldLogWithoutCompactionMark reads usage events as a
// pre-m7-d8 Kirsch wrote them, with no "compaction" field. They load, and every
// call counts as a turn call.
func TestLoadUsageTotalsOldLogWithoutCompactionMark(t *testing.T) {
	path := writeUsageEvents(t)
	appendRaw(t, path,
		`{"v":1,"type":"usage","input_tokens":10,"output_tokens":5,"cache_read":0,"cache_write":40}`+"\n"+
			`{"v":1,"type":"usage","input_tokens":10,"output_tokens":5,"cache_read":0,"cache_write":8}`+"\n")

	got, err := LoadUsageTotals(path)
	if err != nil {
		t.Fatalf("LoadUsageTotals: %v", err)
	}
	want := UsageTotals{
		InputTokens: 20, OutputTokens: 10, CacheWriteTokens: 48,
		TurnCalls: 2, CacheWasteTokens: 8, CacheWasteCalls: 1, TurnCacheTokens: 48,
	}
	if got != want {
		t.Errorf("totals = %+v, want %+v", got, want)
	}
}

// TestLoadUsageTotalsNoUsageEvents reads a log with other events and no usage
// event. The zero sum, with the log holding two grant events, is the control
// that the loader skips events that are not usage.
func TestLoadUsageTotalsNoUsageEvents(t *testing.T) {
	path := writeUsageEvents(t)

	got, err := LoadUsageTotals(path)
	if err != nil {
		t.Fatalf("LoadUsageTotals: %v", err)
	}
	if got != (UsageTotals{}) {
		t.Errorf("totals = %+v, want zero", got)
	}
}

// TestLoadUsageTotalsStopsAtTornLine appends a torn line and then a whole usage
// event. The event before the tear counts; the one after does not.
func TestLoadUsageTotalsStopsAtTornLine(t *testing.T) {
	path := writeUsageEvents(t, agent.Usage{InputTokens: 10, OutputTokens: 5})
	appendRaw(t, path, "{\"v\":1,\"type\":\"usage\",\"input_to\n"+
		`{"v":1,"type":"usage","input_tokens":900,"output_tokens":900,"cache_read":0,"cache_write":0}`+"\n")

	got, err := LoadUsageTotals(path)
	if err != nil {
		t.Fatalf("LoadUsageTotals: %v", err)
	}
	want := UsageTotals{InputTokens: 10, OutputTokens: 5, TurnCalls: 1}
	if got != want {
		t.Errorf("totals = %+v, want %+v", got, want)
	}
}

// TestLoadUsageTotalsStopsAtUndecodableUsageEvent appends a usage event whose
// input_tokens is a string, which is valid JSON but does not decode, then a
// whole usage event. The event before counts; the malformed one and the one
// after do not.
func TestLoadUsageTotalsStopsAtUndecodableUsageEvent(t *testing.T) {
	path := writeUsageEvents(t, agent.Usage{InputTokens: 10, OutputTokens: 5})
	appendRaw(t, path, `{"v":1,"type":"usage","input_tokens":"many","output_tokens":900}`+"\n"+
		`{"v":1,"type":"usage","input_tokens":900,"output_tokens":900,"cache_read":0,"cache_write":0}`+"\n")

	got, err := LoadUsageTotals(path)
	if err != nil {
		t.Fatalf("LoadUsageTotals: %v", err)
	}
	want := UsageTotals{InputTokens: 10, OutputTokens: 5, TurnCalls: 1}
	if got != want {
		t.Errorf("totals = %+v, want %+v", got, want)
	}
}

// TestLoadUsageTotalsMissingFile checks that a missing log is an error, not a
// silent zero.
func TestLoadUsageTotalsMissingFile(t *testing.T) {
	if _, err := LoadUsageTotals(filepath.Join(t.TempDir(), "nope.jsonl")); err == nil {
		t.Fatal("LoadUsageTotals on a missing file returned nil error")
	}
}
