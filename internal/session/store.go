package session

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/djm56/kirsch/internal/agent"
)

// ErrClosed is returned by Flush when the store has already been closed.
var ErrClosed = errors.New("session store closed")

// Option configures a Store.
type Option func(*Store)

// WithCadence sets the background fsync interval. The default is 500ms.
func WithCadence(d time.Duration) Option {
	return func(s *Store) {
		s.cadence = d
	}
}

// WithOnError sets the callback used for non-fatal write/fsync errors.
//
// Mid-turn write and fsync failures are reported here; they do not surface to
// the caller of Record because the Recorder seam is intentionally no-error.
// The consumer is expected to wire this to the telemetry debug log. A nil
// callback is treated as a no-op.
func WithOnError(fn func(error)) Option {
	return func(s *Store) {
		if fn != nil {
			s.onError = fn
		}
	}
}

// Store implements agent.Recorder by appending JSONL events to a file.
//
// A single writer goroutine owns all file writes and fsyncs. Record is safe
// for concurrent callers; it serialises the message immediately and posts the
// resulting lines to the writer's queue. Buffered output is flushed and
// fsynced on a ticker and on explicit Flush calls.
type Store struct {
	// path is the caller-supplied file path. Path containment is not this
	// layer's responsibility; the caller (m4-d2 layout) decides where the
	// file lives.
	path string

	// file is the open session file.
	file *os.File

	// buf batches writes to file.
	buf *bufio.Writer

	// events carries batches of JSONL lines waiting to be written.
	// Each batch belongs to one Record call and is written contiguously.
	events chan [][]byte

	// flushReq carries response channels for explicit Flush calls.
	flushReq chan chan error

	// closed is closed when Close is called.
	closed chan struct{}

	// closeOnce ensures closed is closed exactly once.
	closeOnce sync.Once

	// cadence is the background fsync interval.
	cadence time.Duration

	// onError reports non-fatal write/fsync errors.
	onError func(error)

	// recovered is true if the session file was repaired when it was opened.
	recovered bool

	// wg waits for the writer goroutine.
	wg sync.WaitGroup

	// proposals is what RecordPatchProposed keeps across calls (proposal.go).
	proposals proposalState
}

// New opens or creates a session store at path.
//
// The caller owns path selection; this function does not validate containment.
// The returned Store starts its writer goroutine immediately and must be
// closed with Close to release the file and goroutine.
func New(path string, opts ...Option) (*Store, error) {
	s := &Store{
		path:     path,
		events:   make(chan [][]byte, 256),
		flushReq: make(chan chan error),
		closed:   make(chan struct{}),
		cadence:  500 * time.Millisecond,
		onError:  func(error) {},
	}
	for _, opt := range opts {
		opt(s)
	}

	f, recovered, size, err := openAndRepair(path, s.report)
	if err != nil {
		return nil, err
	}
	s.file = f
	s.recovered = recovered
	// A file that already holds lines is a resumed or reopened session. The
	// proposal counts are per Store, so RecordPatchProposed refuses on it
	// (proposal.go, proposalState).
	s.proposals.usedFile = size > 0
	s.buf = bufio.NewWriter(f)

	s.wg.Add(1)
	go s.writer()

	return s, nil
}

// Recovered reports whether the session file was repaired when it was opened.
//
// A recovered session had a corrupt or torn final line that was truncated to
// the last good line.
func (s *Store) Recovered() bool {
	return s.recovered
}

// openAndRepair opens path for append and repairs any torn trailing line.
//
// The file is opened read-write so repairSession can read and truncate it.
// Repair errors are reported through the supplied hook but do not prevent the
// store from opening, satisfying the requirement that loading never fails
// startup on one bad file.
//
// It returns the file, whether it was repaired, and the file's size in bytes
// after the repair (0 for a new or empty file).
func openAndRepair(path string, report func(error)) (*os.File, bool, int64, error) {
	// #nosec G304 -- path is caller-supplied; containment is the caller's
	// responsibility, matching internal/workspace/detect.go,
	// internal/tool/readfile.go and internal/agent/prompt/loader.go.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, false, 0, err
	}

	recovered, repairErr := repairSession(f)
	if repairErr != nil {
		report(fmt.Errorf("repair session %s: %w", path, repairErr))
		// Continue anyway; a bad session file must not block startup.
	}

	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		_ = f.Close()
		return nil, false, 0, err
	}
	return f, recovered, size, nil
}

// Record implements agent.Recorder.
//
// It serialises the message to one or more JSONL lines and posts them to the
// writer goroutine. Record blocks until the batch is accepted by the queue;
// it does not return errors because the Recorder seam keeps durability
// concerns in the store layer. Encoding errors and mid-turn write failures
// are reported through the OnError hook instead.
func (s *Store) Record(kind agent.RecordKind, m agent.Message) {
	lines, err := encode(kind, m)
	if err != nil {
		s.report(err)
		return
	}
	if len(lines) == 0 {
		return
	}

	select {
	case <-s.closed:
		s.report(ErrClosed)
		return
	default:
	}

	select {
	case s.events <- lines:
	case <-s.closed:
		s.report(ErrClosed)
	}
}

// RecordTurnStarted writes a turn.started event for the given turn number.
//
// This is a non-conversation event; it does not flow through agent.Recorder.
func (s *Store) RecordTurnStarted(turn int) {
	line, err := marshalTurnStarted(turn)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordTurnCompleted writes a turn.completed event with the supplied status.
//
// Status values follow plan §7: "success", "cancelled", or "error".
func (s *Store) RecordTurnCompleted(status string) {
	line, err := marshalTurnCompleted(status)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordUsage writes a usage event carrying per-turn token counts.
//
// The JSONL event records input, output, cache read and cache write tokens.
// Aggregate usage is updated separately via AddUsage in the app wiring layer.
func (s *Store) RecordUsage(u agent.Usage) {
	s.recordUsage(u, false)
}

// RecordCompactionUsage writes a usage event for a compaction summary call. It
// is RecordUsage plus a "compaction" mark on the event, so LoadUsageTotals can
// keep the summary's cache write out of the cache-waste count.
func (s *Store) RecordCompactionUsage(u agent.Usage) {
	s.recordUsage(u, true)
}

// recordUsage writes one usage event; compaction marks it as a summary call's.
func (s *Store) recordUsage(u agent.Usage, compaction bool) {
	line, err := marshalUsage(u, compaction)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordScopeGranted writes an approval.scope_granted event.
//
// Action is the operation kind (e.g. "run_command") and pattern is the granted
// argument pattern. This is emitted only after a successful session-scope grant.
func (s *Store) RecordScopeGranted(action, pattern string) {
	line, err := marshalApprovalScopeGranted(action, pattern)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordScopesCleared writes an approval.scopes_cleared event.
//
// It is emitted when the user revokes every session-scope grant, so that
// LoadGrants discards the grants recorded before it and a resumed session does
// not restore them.
func (s *Store) RecordScopesCleared() {
	line, err := marshalApprovalScopesCleared()
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordCompaction writes a compaction.applied event.
//
// from and to are the inclusive message indices (conversation-message indices)
// of the range that was replaced. summary is the structured summary text.
func (s *Store) RecordCompaction(from, to int, summary string) {
	line, err := marshalCompactionApplied(from, to, summary)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordFallbackUsed writes a fallback_used event.
//
// from and to are the main and fallback endpoint names, model is the fallback's
// model id, reason is why the main endpoint failed, and ok reports whether the
// fallback began to answer. It is written for every attempt. Resume ignores it.
func (s *Store) RecordFallbackUsed(from, to, model, reason string, ok bool) {
	line, err := marshalFallbackUsed(from, to, model, reason, ok)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordModelChanged writes a model_changed event.
//
// endpoint is the main endpoint's name and model is the model id it runs.
// discovered is true only when model is a session override chosen from the
// models the endpoint serves (not the endpoint's configured model); the line
// then carries "discovered":true, and a configured choice carries no such key.
// This package decides nothing about when it is written: the caller records
// each choice, and LoadModelChoice returns the last one in the file.
func (s *Store) RecordModelChanged(endpoint, model string, discovered bool) {
	line, err := marshalModelChanged(endpoint, model, discovered)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordAgentChanged writes an agent_changed event.
//
// name is the agent profile's name, or "none" for no profile, and source is
// where the profile came from ("built-in", "global" or "project"; empty for
// none). This package decides nothing about when it is written: the caller
// records each choice, and LoadAgentChoice returns the last one in the file.
func (s *Store) RecordAgentChanged(name, source string) {
	line, err := marshalAgentChanged(name, source)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordHookRan writes a hook_ran event.
//
// name and event are the hook's name and the event it ran for, source is where
// its entry came from ("global" or "project"), exitCode is how the process
// ended, durationMS is how long it ran in milliseconds, and errText is the
// failure reason, empty on success. errText is made one line and cut to 200
// bytes. The hook's payload and its stdin, stdout and stderr are never
// parameters, so none is written. Resume and repair ignore the line, and it
// makes the file a no-turns file (HoldsNoTurns) that is kept, not removed.
//
// Only errText is cleaned and bounded here. The caller must bound and validate
// name, event and source before it calls: name is written as given, with no
// length cap and no cleaning, so a long or multi-line name makes a long or odd
// line; event must be one of the four hook events and source "global" or
// "project", and nothing here checks either. A caller that passes a hook's
// configured values (already validated by the config layer) still owes the
// check, because this line is the audit record and a bad value in it is not
// correctable afterwards. The app's hook host does this (internal/app, hooks.go,
// recordFields).
func (s *Store) RecordHookRan(name, event, source string, exitCode int, durationMS int64, errText string) {
	line, err := marshalHookRan(name, event, source, exitCode, durationMS, errText)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordReadOnly writes a read_only event.
//
// hook and event name the hook that failed and the event it ran for, and reason
// is why the session went read-only; reason is made one line and cut to 200
// bytes. Resume and repair ignore the line, and it makes the file a no-turns file
// (HoldsNoTurns) that is kept, not removed.
//
// Only reason is cleaned and bounded here. As for RecordHookRan, the caller must
// bound and validate hook and event before it calls: they are written as given.
func (s *Store) RecordReadOnly(hook, event, reason string) {
	line, err := marshalReadOnly(hook, event, reason)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordNudge writes a nudge event (m8-d8): the verify-before-done reminder that
// a turn ended with text only while applied patches had no command run after
// them.
//
// turn is the turn number, patches the count of applied patches since the last
// command that ran, and command the operator's configured test command, empty
// when none is set. Each element of command is made one line and cut to 256
// bytes, and at most 32 are kept; the line has no model text, path, diff or time.
//
// Like RecordHookRan the line is queued for the writer goroutine, not flushed,
// and nothing is returned: a marshal or queue failure goes to the report
// channel. It is written in call order with the other queued lines, so a caller
// that records it before the turn's turn.completed line gets it before that line
// in the file. A crash between the two can lose the line and nothing else.
// Resume and repair ignore the line.
func (s *Store) RecordNudge(turn, patches int, command []string) {
	line, err := marshalNudge(turn, patches, command)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// RecordCommit writes a commit event (m8-d9): one commit the git_commit tool made.
//
// turn is the turn number, id the full object id of the commit as the tool reports
// it (written as given), subject the first line of the commit message and files the
// committed paths. The subject is cut at its first newline, cleaned and cut to 200
// runes; at most 200 names are kept, each cleaned and cut to 512 bytes; both go
// through cleanText, the helper the nudge line's command elements use. The line has
// no body, trailer, author or diff.
//
// Like RecordNudge the line is queued for the writer goroutine, not flushed, and
// nothing is returned: a marshal or queue failure goes to the report channel. The
// line lands where it is called, in call order. The App calls it after the call's
// tool result is recorded, so the line follows that call's tool.completed line: right
// after the round's results in the normal case, and at the end of the turn, before
// turn.completed, when the turn was cancelled while the call ran and the commit
// still counted as made (internal/app/commit_record.go). Resume and repair ignore
// the line.
func (s *Store) RecordCommit(turn int, id string, subject string, files []string) {
	line, err := marshalCommit(turn, id, subject, files)
	if err != nil {
		s.report(err)
		return
	}
	s.postLine(line)
}

// postLine enqueues a single JSONL line for the writer goroutine.
func (s *Store) postLine(line []byte) {
	if len(line) == 0 {
		return
	}

	select {
	case <-s.closed:
		s.report(ErrClosed)
		return
	default:
	}

	select {
	case s.events <- [][]byte{line}:
	case <-s.closed:
		s.report(ErrClosed)
	}
}

// Flush flushes the buffered writer and fsyncs the file.
//
// It returns any write or fsync error so that turn completion can surface
// durability failures to the user. Flush returns ErrClosed if the store has
// already been closed.
func (s *Store) Flush() error {
	select {
	case <-s.closed:
		return ErrClosed
	default:
	}

	resp := make(chan error, 1)
	select {
	case s.flushReq <- resp:
	case <-s.closed:
		return ErrClosed
	}

	select {
	case err := <-resp:
		return err
	case <-s.closed:
		return ErrClosed
	}
}

// Close shuts down the store.
//
// It stops accepting new events, drains any queued events, flushes and fsyncs
// the file, stops the writer goroutine, and closes the file. Close is safe to
// call more than once; subsequent calls return nil.
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		close(s.closed)
		s.wg.Wait()
	})
	return nil
}

// writer is the single goroutine that owns all file writes.
func (s *Store) writer() {
	defer s.wg.Done()

	ticker := time.NewTicker(s.cadence)
	defer ticker.Stop()

	for {
		select {
		case lines := <-s.events:
			s.writeLines(lines)

		case resp := <-s.flushReq:
			// Include every event that was queued before this flush request.
			s.drainEvents()
			resp <- s.flush()

		case <-ticker.C:
			if err := s.flush(); err != nil {
				s.report(err)
			}

		case <-s.closed:
			s.drain()
			if err := s.flush(); err != nil {
				s.report(err)
			}
			_ = s.file.Close()
			return
		}
	}
}

// writeLines writes every line in the batch to the buffered writer.
// If any write fails the remaining lines are dropped and the error is
// reported; the caller (the writer loop) will continue running.
func (s *Store) writeLines(lines [][]byte) {
	for _, line := range lines {
		if _, err := s.buf.Write(line); err != nil {
			s.report(err)
			return
		}
	}
}

// flush flushes the buffered writer and fsyncs the underlying file.
func (s *Store) flush() error {
	if err := s.buf.Flush(); err != nil {
		return err
	}
	return s.file.Sync()
}

// drain empties the event and flush queues without blocking.
func (s *Store) drain() {
	for {
		select {
		case lines := <-s.events:
			s.writeLines(lines)
		case resp := <-s.flushReq:
			resp <- s.flush()
		default:
			return
		}
	}
}

// drainEvents empties queued events without blocking.
func (s *Store) drainEvents() {
	for {
		select {
		case lines := <-s.events:
			s.writeLines(lines)
		default:
			return
		}
	}
}

// report delivers a non-fatal error to the configured hook.
func (s *Store) report(err error) {
	if err == nil {
		return
	}
	s.onError(err)
}
