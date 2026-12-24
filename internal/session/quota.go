package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"
)

// The quota ledger (m7-d9).
//
// Session usage events carry no endpoint name, so what an endpoint's plan has
// consumed cannot be rebuilt from the session logs. The ledger is a separate file
// at the state root, quota.jsonl, with one line per model call: when it was made,
// the endpoint that served it, and its four token counts. Every kirsch process on
// the machine appends to it, so the totals cover all sessions and workspaces.
//
// It is advisory data for a gauge. A write that fails is dropped by the caller,
// and a line that cannot be read is skipped.

// The values of a quota window, the same strings as provider.<name>.quota.window.
const (
	QuotaWindow5h    = "5h"    // rolling five hours
	QuotaWindow7d    = "7d"    // rolling seven days
	QuotaWindowMonth = "month" // the calendar month, from midnight on the 1st
)

// quotaKeep is how far back the ledger is kept: a calendar month is at most 31
// days, and one more day is margin for the clock's zone.
const quotaKeep = 32 * 24 * time.Hour

// quotaPruneSlack is how much older than quotaKeep the file's first line must be
// before a rewrite starts. Without it, a busy ledger would be rewritten on every
// append, because the oldest line would cross the cutoff again straight after
// each rewrite. With it, the file is rewritten at most about once a day.
const quotaPruneSlack = 24 * time.Hour

// QuotaEntry is one ledger line: one model call.
type QuotaEntry struct {
	// Time is when the call's usage was recorded, in UTC (RFC 3339 in the file).
	Time time.Time `json:"time"`
	// Endpoint is the name of the endpoint that served the call: main, the
	// fallback when main failed, or the compact endpoint for a summary.
	Endpoint string `json:"endpoint"`
	// Input, Output, CacheRead and CacheWrite are the call's token counts as the
	// API reported them.
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

// Tokens is the quota token count of the call: input, output, cache read and
// cache write added together.
func (e QuotaEntry) Tokens() int64 {
	return e.Input + e.Output + e.CacheRead + e.CacheWrite
}

// acquireQuotaLock takes an exclusive advisory lock on quota.jsonl.lock at the
// state root. It is its own lock file, so a ledger append never waits for
// usage.json. The policy is the same as acquireUsageLock's: up to 20 tries at
// 50ms intervals (about 1s), then ErrLockHeld, and the caller drops the entry. The
// lock file is never removed, for the reason given on usageLock.
func acquireQuotaLock(root string) (*Lock, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create state root: %w", err)
	}
	file, err := os.OpenFile(filepath.Join(root, "quota.jsonl.lock"), os.O_WRONLY|os.O_CREATE, 0o600) // #nosec G304 -- fixed basename under the operator-configured state root, created 0700
	if err != nil {
		return nil, fmt.Errorf("open quota lock file: %w", err)
	}
	const maxRetries = 20
	const retryDelay = 50 * time.Millisecond
	for attempt := 0; attempt < maxRetries; attempt++ {
		err := tryLock(file)
		if err == nil {
			return &Lock{file: file}, nil
		}
		if !errors.Is(err, ErrLockHeld) {
			_ = file.Close()
			return nil, err
		}
		time.Sleep(retryDelay)
	}
	_ = file.Close()
	return nil, ErrLockHeld
}

// AppendQuota adds one call to the ledger. now is the current time, used only to
// decide whether the ledger needs pruning; the entry keeps its own Time (zero
// means now), written in UTC.
//
// The append and any prune happen under the ledger's lock. When the lock is still
// held after the retries (see acquireQuotaLock) it returns ErrLockHeld and the
// entry is dropped; it logs nothing, the caller reports. The file is created 0600
// and the state root 0700.
//
// Pruning. Appended lines are in time order, so the first line is the oldest. Each
// append reads only that line; when it is older than quotaKeep plus quotaPruneSlack
// (or cannot be parsed) the file is rewritten without the lines older than
// quotaKeep and without any line that cannot be parsed, through a temporary file
// and a rename so a reader never sees half a file. That is one short read per
// append and at most about one rewrite a day. A line stamped in the future is
// never removed; a first line stamped more than a day ahead does start a rewrite,
// which then removes nothing for it, so such a file is rewritten on every append
// until the clock catches up (see quotaNeedsPrune).
func AppendQuota(root string, e QuotaEntry, now time.Time) error {
	lock, err := acquireQuotaLock(root)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()

	if e.Time.IsZero() {
		e.Time = now
	}
	e.Time = e.Time.UTC()
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode quota entry: %w", err)
	}

	path := QuotaPath(root)
	if quotaNeedsPrune(path, now) {
		// A prune failure must not lose the entry: the file stays as it was and the
		// append below still happens. The next append tries again.
		_ = pruneQuota(path, now)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) // #nosec G304 -- fixed basename under the operator-configured state root
	if err != nil {
		return fmt.Errorf("open quota ledger: %w", err)
	}
	// One Write call per line, so the line goes down whole (O_APPEND).
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("write quota ledger: %w", err)
	}
	return f.Close()
}

// quotaNeedsPrune reports whether the ledger at path should be rewritten: its
// first line is older than quotaKeep+quotaPruneSlack before now, is stamped more
// than quotaPruneSlack after now (a clock that was ahead when it was written, or
// is behind now), or is not a parseable entry. A missing or empty file needs none.
//
// The future-first-line trigger has a cost: pruneQuota never deletes a line for
// being in the future, so a file whose first line is stamped ahead is rewritten, to
// the same lines, on every append until the clock reaches that line. The rewrite is
// one small file and the append is already under the lock; the price of this is
// that a wrong clock cannot wipe the log.
func quotaNeedsPrune(path string, now time.Time) bool {
	f, err := os.Open(path) // #nosec G304 -- fixed basename under the state root
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if len(line) == 0 {
		return false
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	var e QuotaEntry
	if json.Unmarshal(line, &e) != nil || e.Time.IsZero() {
		return true
	}
	return e.Time.Before(now.Add(-(quotaKeep + quotaPruneSlack))) ||
		e.Time.After(now.Add(quotaPruneSlack))
}

// pruneQuota rewrites the ledger at path keeping the parseable entries not older
// than quotaKeep before now. It removes nothing for being in the future: a line
// stamped after now is a clock that was ahead when it was written, or is behind
// now, and either way deleting it could wipe real entries (a clock that runs more
// than a day slow would put every line in the future). The sums already leave a
// line stamped after now out of every window. The price is that while the first
// line is stamped ahead (see quotaNeedsPrune) each append rewrites the file, to
// the same lines, until the clock reaches it. The caller holds the ledger lock.
func pruneQuota(path string, now time.Time) error {
	entries, err := readQuotaFile(path, now.Add(-quotaKeep))
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "quota.jsonl.tmp-*") // 0600
	if err != nil {
		return err
	}
	w := bufio.NewWriter(tmp)
	for _, e := range entries {
		b, err := json.Marshal(e)
		if err != nil {
			continue
		}
		_, _ = w.Write(append(b, '\n'))
	}
	if err := w.Flush(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

// readQuotaFile reads the ledger at path and returns the entries with Time not
// before since, in file order. A line that is not valid JSON, or has no time or no
// endpoint, is skipped: it is a torn write or damage, and the rest is still good. A
// missing file is no entries and no error.
//
// Every line is still read, because lines are not guaranteed to be in time order (a
// clock that was wrong when a line was written leaves it out of place), so the
// read cannot stop at the first line that is new enough. What it saves is decoding:
// a line is first decoded for its time field alone, and one that is older than
// since is skipped there, without building values for its other fields (the
// decoder still scans the line). The result is the same as decoding every line. The cost is still proportional to the size of the file,
// which is bounded by the prune (about a month of calls).
func readQuotaFile(path string, since time.Time) ([]QuotaEntry, error) {
	f, err := os.Open(path) // #nosec G304 -- fixed basename under the state root
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("open quota ledger: %w", err)
	}
	defer func() { _ = f.Close() }()

	var out []QuotaEntry
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && !quotaLineTooOld(line, since) {
			var e QuotaEntry
			if json.Unmarshal(line, &e) == nil && !e.Time.IsZero() && e.Endpoint != "" && !e.Time.Before(since) {
				out = append(out, e)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return out, fmt.Errorf("read quota ledger: %w", err)
		}
	}
}

// quotaLineTooOld reports whether line is a ledger line whose time is before
// since, decoding only its time field. It is true only for a line that the full
// decode would also have dropped for its time; a line that does not parse, or has
// no time, is left to the full decode and its rules (false here).
func quotaLineTooOld(line []byte, since time.Time) bool {
	var t struct {
		Time time.Time `json:"time"`
	}
	return json.Unmarshal(line, &t) == nil && !t.Time.IsZero() && t.Time.Before(since)
}

// ReadQuota returns the ledger's entries from since on, in file order. It takes no
// lock: appends are single writes and a prune is a rename, so a reader sees either
// the old file or the new one, and a half-written last line is skipped. A missing
// ledger is no entries and no error.
func ReadQuota(root string, since time.Time) ([]QuotaEntry, error) {
	return readQuotaFile(QuotaPath(root), since)
}

// QuotaWindowStart returns the start of window as seen at now. The window is the
// span from the start to now.
//
//   - "5h" and "7d" are rolling: now minus 5 or 168 absolute hours, whatever the
//     zone's clock did in between (a daylight saving change does not stretch them).
//   - "month" is the calendar month: midnight on the 1st of now's month in loc,
//     the time a user reads their bill. loc is time.Local in production; tests pass
//     a fixed zone. A nil loc means time.Local.
//
// An unknown window is an error.
func QuotaWindowStart(window string, now time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.Local
	}
	switch window {
	case QuotaWindow5h:
		return now.Add(-5 * time.Hour), nil
	case QuotaWindow7d:
		return now.Add(-7 * 24 * time.Hour), nil
	case QuotaWindowMonth:
		local := now.In(loc)
		return time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc), nil
	}
	return time.Time{}, fmt.Errorf("unknown quota window %q", window)
}

// QuotaSum is what one endpoint used in one window.
type QuotaSum struct {
	// Tokens is input + output + cache read + cache write, as the API reported.
	Tokens int64
	// Requests is the number of model calls that completed and reported usage,
	// compaction summaries included.
	Requests int64
}

// Of returns the figure a quota of the given unit counts: Tokens for "tokens",
// Requests for "requests", and 0 for any other unit.
func (s QuotaSum) Of(unit string) int64 {
	switch unit {
	case "tokens":
		return s.Tokens
	case "requests":
		return s.Requests
	}
	return 0
}

// QuotaPercent returns used as a whole percent of limit, rounded down, so 79.9%
// reads 79 and a 80% warning threshold is reached only at 80. It is 0 when limit
// is not above zero. It can exceed 100.
func QuotaPercent(used, limit int64) int {
	if limit <= 0 || used <= 0 {
		return 0
	}
	if used > math.MaxInt64/100 {
		return int(float64(used) * 100 / float64(limit))
	}
	return int(used * 100 / limit)
}

// SumQuota adds up the entries of endpoint that fall in window at now: those with
// Time after the window's start (strictly, for the rolling windows, so a call
// exactly five hours old is out) and not after now. For the month window the start
// itself is in. A call stamped after now (a clock that moved back) is left out. It
// returns an error only for an unknown window.
func SumQuota(entries []QuotaEntry, endpoint, window string, now time.Time, loc *time.Location) (QuotaSum, error) {
	start, err := QuotaWindowStart(window, now, loc)
	if err != nil {
		return QuotaSum{}, err
	}
	var s QuotaSum
	for _, e := range entries {
		if e.Endpoint != endpoint || e.Time.After(now) {
			continue
		}
		in := e.Time.After(start)
		if window == QuotaWindowMonth {
			in = !e.Time.Before(start)
		}
		if !in {
			continue
		}
		s.Tokens += e.Tokens()
		s.Requests++
	}
	return s, nil
}
