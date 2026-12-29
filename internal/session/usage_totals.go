package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

// UsageTotals is the sum of the usage events in one session log. It is
// per-session, unlike Usage, which is the figure in usage.json, which holds the totals of every
// session that uses the same data root.
type UsageTotals struct {
	// InputTokens is the sum of every usage event's input_tokens.
	InputTokens int64
	// OutputTokens is the sum of every usage event's output_tokens.
	OutputTokens int64
	// CacheReadTokens is the sum of every usage event's cache_read.
	CacheReadTokens int64
	// CacheWriteTokens is the sum of every usage event's cache_write.
	CacheWriteTokens int64
	// TurnCalls is the number of usage events that are a turn's model call, not a
	// compaction summary's. The first of them is the session's first call.
	TurnCalls int64
	// CacheWasteTokens is the sum of cache_write over the turn calls after the
	// first: cached-prefix tokens written again, whatever the cause (a model
	// switch, a fallback endpoint, an expired cache, a changed prompt block).
	// A compaction summary's cache write is never in it.
	CacheWasteTokens int64
	// CacheWasteCalls is the number of turn calls after the first whose
	// cache_write is above zero.
	CacheWasteCalls int64
	// TurnCacheTokens is the sum of cache_read and cache_write over the turn
	// calls only. A compaction summary's cache tokens are in CacheReadTokens and
	// CacheWriteTokens but never in it. /status shows the cache-waste line only
	// when it is above zero (D-m7-d8-main-only-hide).
	TurnCacheTokens int64
}

// LoadUsageTotals reads the JSONL session log at path and returns the sum of
// its usage events. A log with no usage event returns the zero value and a nil
// error.
//
// A usage event records the tokens of one model call, a turn or a compaction
// summary, and carries no model id or price, so the sum is tokens only; the
// caller prices it. Events a compaction summary wrote carry a "compaction" mark
// and are in the four token sums but not in TurnCalls or the cache-waste
// figures or in TurnCacheTokens. A log written before the mark existed has none,
// so its compaction calls count as turn calls.
//
// A torn or invalid JSON line, or a usage event whose fields do not decode, is
// treated as the end of the log, matching LoadGrants and the repair-on-load
// behaviour of Store.New. Events before it still count; nothing after it does.
func LoadUsageTotals(path string) (UsageTotals, error) {
	// #nosec G304 -- path is caller-supplied; containment is the caller's
	// responsibility, matching LoadGrants, Store.New and Resume.
	f, err := os.Open(path)
	if err != nil {
		return UsageTotals{}, err
	}
	defer func() { _ = f.Close() }()

	var total UsageTotals
	lines := newLineReader(f)
	for {
		line, readErr := lines.Next()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return UsageTotals{}, fmt.Errorf("read session log: %w", readErr)
		}
		if len(line) == 0 {
			continue
		}

		var base struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &base); err != nil {
			// Torn or invalid line marks the end of the durable log.
			break
		}
		if base.Type != eventTypeUsage {
			continue
		}

		var ev usageEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			break
		}
		total.InputTokens += int64(ev.InputTokens)
		total.OutputTokens += int64(ev.OutputTokens)
		total.CacheReadTokens += int64(ev.CacheRead)
		total.CacheWriteTokens += int64(ev.CacheWrite)

		if ev.Compaction {
			continue
		}
		total.TurnCacheTokens += int64(ev.CacheRead) + int64(ev.CacheWrite)
		// The session's first turn call writes the cache for the first time;
		// that is not waste. Every later turn call that writes is.
		if total.TurnCalls > 0 && ev.CacheWrite > 0 {
			total.CacheWasteTokens += int64(ev.CacheWrite)
			total.CacheWasteCalls++
		}
		total.TurnCalls++
	}
	return total, nil
}
