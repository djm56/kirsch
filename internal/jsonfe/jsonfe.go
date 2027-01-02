// Package jsonfe is the headless frontend: it writes each event the app sends as
// one JSON line, {"type":...,"seq":...,"data":{...}}, to an io.Writer, and reads
// nothing. It is how `kirsch run` shows a session to a program.
//
// It imports internal/event and internal/textsafe and no other package of ours,
// so it cannot reach the TUI or Bubble Tea. It does not import os or bufio: its
// only input is the io.Writer given to New, and a test fails if either import is
// added.
//
// The contract, in short (design: plan/milestones/m8-d1-headless-driver-design.md):
//
//   - Order and seq. One writer goroutine calls Write, one line at a time, in seq
//     order; seq starts at 1 and rises by one per line, so a consumer sees a lost
//     line as a gap.
//   - Never hang, never drop silently. A write error, or a consumer that completes
//     no line for a whole write timeout, latches an error: the frontend then writes
//     nothing more, Failed closes, and Close returns the error. Lines it gave up on
//     are counted in ErrLinesLost.
//   - Text is coalesced. Assistant text deltas are joined per block and written as
//     one "text" line; the last "text" line of a run holds the model's closing reply.
//   - Text is cleaned. Every string field goes through textsafe.Scrub: terminal
//     escapes removed, other control characters replaced by "·", tabs and newlines
//     kept, no width limit. Nil slices are written as [], never null.
//   - session_ended is the last line. Whatever reaches the frontend after it is
//     counted as lost, not written.
package jsonfe

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/textsafe"
)

// Compile-time check: *Frontend is what App.SetHeadless accepts.
var _ event.HeadlessFrontend = (*Frontend)(nil)

// ErrWriterStalled means the consumer stopped reading: no line completed for a
// whole write timeout (or, during Close, for the close timeout), or a lane that
// must never wait had no room.
var ErrWriterStalled = errors.New("jsonfe: the output writer stalled")

// ErrLinesLost means lines (or events) the frontend accepted, or was handed while
// closing, were not delivered. The message carries the count.
var ErrLinesLost = errors.New("jsonfe: lines were not written")

const (
	// dataCap is the data lane's capacity in lines.
	dataCap = 256
	// ctrlCap is the control lane's capacity in lines, far above the number of
	// approvals a run can have waiting at once.
	ctrlCap = 1024

	// denyReason is the reason written in an approval_denied line when the App
	// computed no answer, which is every request of a run without an approval
	// policy file.
	denyReason = "no approval policy (headless default)"
	// fileDenyReason is the reason written when an answer from the approval
	// policy file denies and carries no reason of its own.
	fileDenyReason = "not approved by the approval file"
	// notRecordedPrefix starts the reason of an approval that was refused because
	// its approval_granted line could not be queued; the cause follows it.
	notRecordedPrefix = "approval not recorded: "
)

// TypeEntry names one event the frontend writes as a line: the value of the
// line's "type" field, a zero value of the event's Go type, and the names of the
// struct fields the line leaves out.
type TypeEntry struct {
	// Type is the line's "type" value.
	Type string
	// Event is a zero value of the event type.
	Event any
	// Omit lists Go field names of Event that the line never carries.
	Omit []string
}

// Types is every event the frontend writes as a line, with its type name. It is
// also the schema generator's input (m8-d11). An event type in internal/event is
// either here, in NotEmitted, or in Consumed.
var Types = []TypeEntry{
	{Type: "session_started", Event: event.SessionStarted{}},
	{Type: "session_ended", Event: event.SessionEnded{}},
	{Type: "text", Event: event.AssistantText{}},
	{Type: "tool_started", Event: event.ToolStarted{}},
	{Type: "tool_target", Event: event.ToolTarget{}},
	{Type: "tool_output", Event: event.CommandOutputChunk{}},
	{Type: "tool_completed", Event: event.ToolCompleted{}},
	{Type: "approval_requested", Event: event.ApprovalRequested{}},
	{Type: "approval_denied", Event: event.ApprovalDenied{}},
	{Type: "approval_granted", Event: event.ApprovalGranted{}},
	{Type: "notice", Event: event.Notice{}},
	{Type: "warning", Event: event.StatusWarning{}},
	{Type: "error", Event: event.Error{}},
	{Type: "turn_error", Event: event.TurnError{}},
	{Type: "turn_complete", Event: event.TurnComplete{}},
	{Type: "turn_cancelled", Event: event.TurnCancelled{}},
	{Type: "usage", Event: event.Usage{}},
	{Type: "session_usage", Event: event.SessionUsage{}},
	{Type: "model_changed", Event: event.ModelChanged{}},
	{Type: "compacting", Event: event.Compacting{}},
	{Type: "compacted", Event: event.SessionCompacted{}},
	{Type: "activity", Event: event.Activity{}},
	// The added text itself is never written: a consumer gets the source, the
	// summary and the size, and the lines stay in the TUI's view action.
	{Type: "context_added", Event: event.ContextAdded{}, Omit: []string{"Lines"}},
	{Type: "read_only", Event: event.ReadOnly{}},
	{Type: "patch_proposed", Event: event.PatchProposed{}},
	// A turn ended with text after patches with no command since (m8-d8). It takes
	// the default branch of planLocked: buffered text is flushed first, then the
	// line is written, so it follows the final text and the usage lines.
	{Type: "nudge", Event: event.Nudge{}},
}

// NotEmitted lists zero values of the internal/event types the frontend
// deliberately never writes, so that being absent from Types is always a decision
// on record. Send drops them without error.
var NotEmitted = []any{
	event.ThinkingDelta{}, // reasoning text is not part of the contract
	event.Budget{},
	event.AgentChanged{},
}

// Consumed lists zero values of the internal/event types that are input to the
// frontend and never a line themselves: AssistantTextDelta feeds the text
// coalescer. Emits is true for them.
var Consumed = []any{
	event.AssistantTextDelta{},
}

// typeInfo is how one event type becomes a line: its "type" value, and the
// struct the line's data is encoded from.
type typeInfo struct {
	name string
	wire reflect.Type // the struct encoded: the event type, or it minus Omit
	src  []int        // for each wire field, its index in the event type
}

var (
	// byType maps an event's Go type to how it is written.
	byType = map[reflect.Type]*typeInfo{}
	// emitted is the set of types Emits reports true for. It is built once at
	// init and never written again, so Emits takes no lock.
	emitted = map[reflect.Type]bool{}
)

func init() {
	for _, e := range Types {
		rt := reflect.TypeOf(e.Event)
		omit := map[string]bool{}
		for _, n := range e.Omit {
			omit[n] = true
		}
		var fields []reflect.StructField
		var src []int
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			if omit[f.Name] {
				continue
			}
			fields = append(fields, reflect.StructField{Name: f.Name, Type: f.Type, Tag: f.Tag})
			src = append(src, i)
		}
		wire := rt
		if len(src) != rt.NumField() {
			wire = reflect.StructOf(fields)
		}
		byType[rt] = &typeInfo{name: e.Type, wire: wire, src: src}
		emitted[rt] = true
	}
	for _, e := range Consumed {
		emitted[reflect.TypeOf(e)] = true
	}
}

// scrubValue returns v with every string cleaned by textsafe.Scrub: a string
// field, and each element of a []string. A nil []string comes back as an empty,
// non-nil one, so it encodes as [] and never null. A non-nil pointer to a struct
// (event.SessionStarted.Worktree) comes back as a pointer to a copy whose fields
// are scrubbed the same way; a nil one is returned as it is, so an omitempty key
// stays omitted. Any other kind is returned as it is; the event types hold
// nothing else (a test fails on a new kind).
func scrubValue(v reflect.Value) reflect.Value {
	if v.Kind() == reflect.Pointer && v.Type().Elem().Kind() == reflect.Struct {
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(v.Elem())
		for i := 0; i < out.Elem().NumField(); i++ {
			f := out.Elem().Field(i)
			f.Set(scrubValue(f))
		}
		return out
	}
	if v.Kind() == reflect.String {
		return reflect.ValueOf(textsafe.Scrub(v.String())).Convert(v.Type())
	}
	if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.String {
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(scrubValue(v.Index(i)))
		}
		return out
	}
	return v
}

// pending is a line that has been encoded and scrubbed but has no seq yet. It is
// built only by encodeEvent, so every line that reaches a lane has been through
// the scrub.
type pending struct {
	typ  string
	data []byte
}

// encodeEvent is the only path from an event to a line. It copies ev's fields
// into its wire struct, scrubbing every string (reflection over the fields, so a
// field added later is cleaned without anyone remembering it), and encodes the
// result with encoding/json without HTML escaping. It fails for a type that is not
// in Types, or a value json cannot encode (a NaN).
func encodeEvent(ev any) (pending, error) {
	info := byType[reflect.TypeOf(ev)]
	if info == nil {
		return pending{}, fmt.Errorf("jsonfe: %T is not a line type", ev)
	}
	src := reflect.ValueOf(ev)
	dst := reflect.New(info.wire).Elem()
	for i, si := range info.src {
		dst.Field(i).Set(scrubValue(src.Field(si)))
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(dst.Interface()); err != nil {
		return pending{}, fmt.Errorf("jsonfe: encode %s: %w", info.name, err)
	}
	return pending{typ: info.name, data: bytes.TrimRight(buf.Bytes(), "\n")}, nil
}

// frame builds the bytes of one line from an encoded event and its seq.
func frame(p pending, seq int64) []byte {
	b := make([]byte, 0, len(p.data)+len(p.typ)+40)
	b = append(b, `{"type":"`...)
	b = append(b, p.typ...)
	b = append(b, `","seq":`...)
	b = strconv.AppendInt(b, seq, 10)
	b = append(b, `,"data":`...)
	b = append(b, p.data...)
	b = append(b, '}', '\n')
	return b
}

// line is a framed line waiting for the writer.
type line struct {
	seq int64
	b   []byte
}

// Option configures New.
type Option func(*Frontend)

// WithWriteTimeout sets how long the data lane may stay full with no line
// completing before the frontend latches ErrWriterStalled. The default is 30s.
func WithWriteTimeout(d time.Duration) Option { return func(f *Frontend) { f.writeTimeout = d } }

// WithCloseTimeout sets how long Close waits with no line completing before it
// gives up (ErrWriterStalled). The default is 5s.
func WithCloseTimeout(d time.Duration) Option { return func(f *Frontend) { f.closeTimeout = d } }

// WithCloseLimit sets the most Close waits in total, though lines are still
// completing. The default is 15s.
func WithCloseLimit(d time.Duration) Option { return func(f *Frontend) { f.closeLimit = d } }

// Frontend is the JSON frontend. Build one with New. It is safe for use by Send
// (one caller, the app's outbox goroutine), Decide, Close and Failed together.
//
// Lines go through two lanes that share one seq: the data lane, a bounded queue
// that Send waits on, and the control lane, for callers that must never wait
// (Decide, and Close's final flush). The writer goroutine takes whichever head has
// the lower seq, so the stream is in seq order whichever lane a line came from.
type Frontend struct {
	w            io.Writer
	writeTimeout time.Duration
	closeTimeout time.Duration
	closeLimit   time.Duration

	// mu guards every field below it. The writer calls w.Write without it.
	mu   sync.Mutex
	cond *sync.Cond // wakes the writer: a line was queued, or closed or abandoned was set

	data, ctrl []line
	// issued is the highest seq handed out (taken when a line is put on a lane).
	// written is the number of lines whose Write returned with no error; because
	// the writer stops at the first failed Write it is also the highest seq
	// delivered. inWrite is set while the writer is inside Write. The lines given a
	// seq and not delivered are exactly issued - written.
	issued, written int64
	inWrite         bool
	waiting         int // Sends waiting for room on the data lane
	closed          bool
	ended           bool  // session_ended has been queued: nothing may follow it
	abandoned       bool  // Close gave up: the writer takes no further line
	latched         error // the first failure
	// dropped counts events the frontend turned away or could not write, outside
	// issued - written: after a latch, after session_ended, a flush it could not
	// queue. An event that would have made several lines counts once.
	dropped int64

	// space is closed and replaced after every completed line, on a latch and on
	// Close, so a goroutine waiting for room or for progress can select on it.
	space chan struct{}

	// failed is closed when an error is latched.
	failed chan struct{}

	// seen holds the ID of each approval_requested written and not yet decided.
	seen map[int64]struct{}
	// held holds, per tool ID, the end of a tool_output chunk that cannot be
	// judged yet (textsafe.CarryLen).
	held map[int64]string
	// The text coalescer: the raw deltas of block bufBlock, scrubbed whole when
	// they are written.
	bufHas   bool
	bufBlock int64
	buf      bytes.Buffer

	closeOnce sync.Once
	closeErr  error
}

// New returns a Frontend that writes lines to w and starts its writer goroutine.
// The goroutine ends when Close has seen every line written, or after Close gave
// up and its current Write returns; it is not waited for. If the consumer has
// stopped, that Write may never return, and the goroutine is then left behind:
// the process is about to exit, so the leak is accepted.
func New(w io.Writer, opts ...Option) *Frontend {
	f := &Frontend{
		w:            w,
		writeTimeout: 30 * time.Second,
		closeTimeout: 5 * time.Second,
		closeLimit:   15 * time.Second,
		space:        make(chan struct{}),
		failed:       make(chan struct{}),
		seen:         map[int64]struct{}{},
		held:         map[int64]string{},
	}
	f.cond = sync.NewCond(&f.mu)
	for _, o := range opts {
		o(f)
	}
	go f.run()
	return f
}

// Failed returns a channel that is closed when the frontend latches an error: a
// failed Write, or a stall. The headless driver watches it, cancels the root
// context and exits with an output-error code.
func (f *Frontend) Failed() <-chan struct{} { return f.failed }

// Emits reports whether Send would write msg as a line, or use it toward one (a
// text delta): msg's type is in Types or Consumed. It is a pure function of the
// type: it reads a map built at init, takes no lock and writes nothing.
func (f *Frontend) Emits(msg any) bool {
	if msg == nil {
		return false
	}
	return emitted[reflect.TypeOf(msg)]
}

// rotateLocked wakes everything waiting on space. mu is held.
func (f *Frontend) rotateLocked() {
	close(f.space)
	f.space = make(chan struct{})
}

// latchLocked records err as the frontend's failure if none is recorded yet, and
// wakes the writer, every waiting Send and Failed's readers. mu is held.
func (f *Frontend) latchLocked(err error) {
	if f.latched != nil {
		return
	}
	f.latched = err
	close(f.failed)
	f.rotateLocked()
	f.cond.Broadcast()
}

// takeLocked removes and returns the head with the lower seq. mu is held.
func (f *Frontend) takeLocked() (line, bool) {
	switch {
	case len(f.data) == 0 && len(f.ctrl) == 0:
		return line{}, false
	case len(f.ctrl) == 0 || (len(f.data) > 0 && f.data[0].seq < f.ctrl[0].seq):
		ln := f.data[0]
		f.data[0] = line{}
		f.data = f.data[1:]
		return ln, true
	default:
		ln := f.ctrl[0]
		f.ctrl[0] = line{}
		f.ctrl = f.ctrl[1:]
		return ln, true
	}
}

// run is the writer goroutine: the only caller of w.Write. It takes a line under
// the mutex and writes it without, so a line can be on no lane and not yet
// written; issued, written and inWrite say where every line is. It stops at the
// first failed Write, when a latch or Close's abandon says to, or when Close has
// set closed and the lanes are empty.
func (f *Frontend) run() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for {
		if f.abandoned || f.latched != nil {
			return
		}
		ln, ok := f.takeLocked()
		if !ok {
			if f.closed {
				return
			}
			f.cond.Wait()
			continue
		}
		f.inWrite = true
		f.mu.Unlock()
		_, err := f.w.Write(ln.b)
		f.mu.Lock()
		f.inWrite = false
		if err != nil {
			f.latchLocked(fmt.Errorf("jsonfe: write: %w", err))
		} else {
			f.written++
		}
		f.rotateLocked()
	}
}

// putLocked gives each pending line the next seq and appends it to lane. mu is
// held. It is the only place a line enters a lane.
func (f *Frontend) putLocked(lane *[]line, group []pending) {
	for _, p := range group {
		f.issued++
		*lane = append(*lane, line{seq: f.issued, b: frame(p, f.issued)})
	}
	f.cond.Signal()
}

// dataRoomLocked reports whether n lines fit on the data lane. An empty lane
// always has room, so a group longer than the lane (many held tails) cannot wait
// for ever.
func (f *Frontend) dataRoomLocked(n int) bool {
	return len(f.data)+n <= dataCap || len(f.data) == 0
}

// textLineLocked returns the pending text line for the buffered block, or false
// if nothing is buffered. It does not clear the buffer: the caller does that once
// the whole group has been encoded.
func (f *Frontend) textLineLocked() (pending, bool, error) {
	if !f.bufHas {
		return pending{}, false, nil
	}
	p, err := encodeEvent(event.AssistantText{BlockID: f.bufBlock, Text: f.buf.String()})
	return p, true, err
}

// clearTextLocked empties the text buffer.
func (f *Frontend) clearTextLocked() {
	f.bufHas = false
	f.buf.Reset()
}

// heldIDsLocked returns the IDs with held bytes, ascending.
func (f *Frontend) heldIDsLocked() []int64 {
	ids := make([]int64, 0, len(f.held))
	for id := range f.held {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// plan says what Send will do with a message: how many lines it needs, and what
// it changes once they are queued. Computed under mu, and recomputed after every
// wait, since the buffer and the held bytes can change while Send is waiting.
type plan struct {
	group  []pending
	commit func() // applied under the same hold of mu as the put
	err    error
}

// planLocked works out msg's lines without changing any state. mu is held.
func (f *Frontend) planLocked(msg any) plan {
	var pl plan
	// flush adds the buffered text's line to the group, if any text is buffered.
	// It is called only by the cases that write something, so a delta does not
	// re-encode the whole buffer. It reports false if encoding failed (pl.err).
	flushed := false
	flush := func() bool {
		text, has, err := f.textLineLocked()
		if err != nil {
			pl.err = err
			return false
		}
		if has {
			pl.group = append(pl.group, text)
			flushed = true
		}
		return true
	}
	commitText := func() {
		if flushed {
			f.clearTextLocked()
		}
	}
	add := func(ev any) bool {
		p, err := encodeEvent(ev)
		if err != nil {
			pl.err = err
			return false
		}
		pl.group = append(pl.group, p)
		return true
	}

	switch m := msg.(type) {
	case event.AssistantTextDelta:
		if m.Delta == "" {
			pl.commit = func() {}
			return pl
		}
		if f.bufHas && f.bufBlock != m.BlockID && !flush() {
			return pl
		}
		pl.commit = func() {
			commitText()
			f.bufHas, f.bufBlock = true, m.BlockID
			f.buf.WriteString(m.Delta)
		}
	case event.CommandOutputChunk:
		joined := f.held[m.ID] + m.Chunk
		n := textsafe.CarryLen(joined)
		rest, tail := joined[:len(joined)-n], joined[len(joined)-n:]
		if rest == "" {
			// Nothing to write yet: the chunk was only an incomplete tail.
			pl.commit = func() { f.setHeldLocked(m.ID, tail) }
			return pl
		}
		if !flush() || !add(event.CommandOutputChunk{ID: m.ID, Chunk: rest}) {
			return pl
		}
		pl.commit = func() {
			commitText()
			f.setHeldLocked(m.ID, tail)
		}
	case event.ToolCompleted:
		if !flush() {
			return pl
		}
		if tail, has := f.held[m.ID]; has && !add(event.CommandOutputChunk{ID: m.ID, Chunk: tail}) {
			return pl
		}
		if !add(m) {
			return pl
		}
		pl.commit = func() {
			commitText()
			delete(f.held, m.ID)
		}
	case event.SessionEnded:
		if !flush() {
			return pl
		}
		for _, id := range f.heldIDsLocked() {
			if !add(event.CommandOutputChunk{ID: id, Chunk: f.held[id]}) {
				return pl
			}
		}
		if !add(m) {
			return pl
		}
		pl.commit = func() {
			commitText()
			clear(f.held)
			f.ended = true
		}
	case event.ApprovalRequested:
		if !flush() || !add(m) {
			return pl
		}
		pl.commit = func() {
			commitText()
			f.seen[m.ID] = struct{}{}
		}
	default:
		if !flush() || !add(msg) {
			return pl
		}
		pl.commit = commitText
	}
	return pl
}

// setHeldLocked records the bytes held back for tool id, or forgets the entry
// when there are none. mu is held.
func (f *Frontend) setHeldLocked(id int64, tail string) {
	if tail == "" {
		delete(f.held, id)
		return
	}
	f.held[id] = tail
}

// Send writes msg as a line, if the frontend writes its type, and ignores it
// otherwise (without flushing buffered text: a value the consumer will never see
// must not split a block). Called from the app's outbox goroutine only.
//
// An AssistantTextDelta is buffered, not written. An emitted event is written with
// anything that must come before it in the same hold of the mutex and with
// consecutive seq: the buffered text, then (for a ToolCompleted) the bytes held
// for its tool, or (for a SessionEnded) the bytes held for every tool, then the
// event's own line.
//
// When the data lane is full, Send waits without holding the mutex, so Decide and
// Close are never blocked by it. The wait is progress-based: each time a write
// timeout passes it compares the writer's count of completed lines with the count
// at the start of that window, and latches ErrWriterStalled only if the writer
// completed none. The baseline is taken again at the start of each window, so a
// consumer that completes one line per window is slow but alive and is never
// latched.
//
// After a latch, or after session_ended, Send writes nothing and counts the event
// as lost (reported by Close). After Close it returns at once, delivering nothing;
// Close counted the Send it woke, and the app calls no Send after Close except the
// one item already in delivery, which Close's count covers.
func (f *Frontend) Send(msg any) {
	if msg == nil || !f.Emits(msg) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	var timer *time.Timer
	var base int64
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		if f.closed {
			return // Close counted this Send if it was waiting
		}
		if f.latched != nil || f.ended {
			f.dropped++
			return
		}
		pl := f.planLocked(msg)
		if pl.err != nil {
			f.latchLocked(pl.err)
			f.dropped++
			return
		}
		if len(pl.group) == 0 || f.dataRoomLocked(len(pl.group)) {
			f.putLocked(&f.data, pl.group)
			pl.commit()
			return
		}

		// The lane is full: wait for the writer, with the mutex released.
		if timer == nil {
			timer = time.NewTimer(f.writeTimeout)
			base = f.written
		}
		ch := f.space
		f.waiting++
		f.mu.Unlock()
		fired := false
		select {
		case <-ch:
		case <-timer.C:
			fired = true
		}
		f.mu.Lock()
		f.waiting--
		if fired {
			if f.written == base && !f.closed && f.latched == nil {
				f.latchLocked(fmt.Errorf("%w: no line completed in %v", ErrWriterStalled, f.writeTimeout))
			}
			base = f.written
			timer.Reset(f.writeTimeout)
		}
	}
}

// answerOrigin reads the source and the reason a line carries from the App's
// answer. A source other than "policy-file" is "decider", so a caller cannot
// invent an origin. A denial that carries no reason gets the text that fits its
// source: the headless default for the decider, a plain "not approved" for the
// file. An approval with no reason keeps none.
func answerOrigin(answer event.ApprovalDecision) (event.ApprovalSource, string) {
	src := event.ApprovalSourceDecider
	if answer.Source == event.ApprovalSourcePolicyFile {
		src = event.ApprovalSourcePolicyFile
	}
	reason := answer.Reason
	if reason == "" && answer.Verdict != event.ApprovalOnce {
		reason = denyReason
		if src == event.ApprovalSourcePolicyFile {
			reason = fileDenyReason
		}
	}
	return src, reason
}

// Decide answers an approval request from answer, the App's own answer (the
// approval policy file's, when one is loaded). It keeps the answer or tightens
// it, never loosens it: ApprovalOnce comes back only when answer.Verdict is
// ApprovalOnce, and every other value, ApprovalSession and any value this
// package does not know included, is a denial. The zero answer is a denial with
// the source "decider" and the reason "no approval policy (headless default)",
// which is what a run without a file writes for every request.
//
// It writes an approval_granted line for an approval and an approval_denied line
// for a denial, each with the source ("policy-file" or "decider") and the
// reason, after any buffered text, on the control lane, so it never waits for the
// writer or for a Send waiting for room. The line follows the approval_requested
// line, which was queued before Decide runs. The reason goes through the same
// cleaning as every other string of a line.
//
// An approval is returned only after its line is queued. Where it cannot be, the
// answer is a denial with the source "decider" and the reason "approval not
// recorded: <cause>", and no approval_granted line is written, so no approval is
// ever unrecorded. The causes are "orphan" (Send did not write the request, or
// the ID was already decided), "closed" (after Close), "writer stopped" (a latch,
// or session_ended already queued), "encode failed" and "lane full" (no room on
// the control lane). The last three latch the frontend or count the line as lost.
//
// A request whose ID Send did not write (an orphan: the request was dropped
// during shutdown) is denied and writes nothing, so a consumer never reads an
// answer for a request it never saw. The ID is forgotten whichever branch runs,
// so a second Decide for it is an orphan too. After Close it returns the denial
// and touches nothing: a request still undecided when Close ran was already
// counted as lost by Close, which wrote no line for it. If a denial's line
// cannot be written (a latch, session_ended already queued, or no room on the
// control lane, which latches) the answer is still that denial, and the line is
// counted as lost.
func (f *Frontend) Decide(req event.ApprovalRequested, answer event.ApprovalDecision) event.ApprovalDecision {
	approve := answer.Verdict == event.ApprovalOnce
	src, reason := answerOrigin(answer)
	// refused is the answer when the line cannot be written. An approval becomes
	// a denial the consumer can read about; a denial stays the denial it was.
	refused := func(cause string) event.ApprovalDecision {
		if approve {
			return event.ApprovalDecision{
				Verdict: event.ApprovalDeny,
				Source:  event.ApprovalSourceDecider,
				Reason:  notRecordedPrefix + cause,
			}
		}
		return event.ApprovalDecision{Verdict: event.ApprovalDeny, Source: src, Reason: reason}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, seen := f.seen[req.ID]
	delete(f.seen, req.ID)
	if f.closed {
		return refused("closed")
	}
	if !seen {
		return refused("orphan")
	}
	if f.latched != nil || f.ended {
		f.dropped++
		return refused("writer stopped")
	}
	var group []pending
	text, hasText, err := f.textLineLocked()
	if err == nil && hasText {
		group = append(group, text)
	}
	var answerLine pending
	if err == nil {
		if approve {
			answerLine, err = encodeEvent(event.ApprovalGranted{ID: req.ID, Source: string(src), Reason: reason})
		} else {
			answerLine, err = encodeEvent(event.ApprovalDenied{ID: req.ID, Source: string(src), Reason: reason})
		}
	}
	if err != nil {
		f.latchLocked(err)
		f.dropped++
		return refused("encode failed")
	}
	group = append(group, answerLine)
	if len(f.ctrl)+len(group) > ctrlCap {
		f.latchLocked(fmt.Errorf("%w: the control lane is full", ErrWriterStalled))
		f.dropped++
		return refused("lane full")
	}
	f.putLocked(&f.ctrl, group)
	if hasText {
		f.clearTextLocked()
	}
	verdict := event.ApprovalDeny
	if approve {
		verdict = event.ApprovalOnce
	}
	return event.ApprovalDecision{Verdict: verdict, Source: src, Reason: reason}
}

// Close flushes what is held and waits for the writer, then reports. It is safe
// to call while a Send is in progress, and more than once: later calls return the
// first call's result.
//
// It sets closed, which turns every later Send and Decide into a no-op, and wakes
// each Send waiting for room: those return without delivering, and Close counts
// them. Unless a failure is latched or session_ended was queued, it then queues,
// on the control lane (so it never waits for room), the bytes held for each tool,
// by ascending ID, and the buffered text last. A latched failure or session_ended
// leaves nothing to flush: what was held is counted as lost.
//
// The wait is progress-based within an overall bound. It ends when every seq
// handed out has had its Write return (written equals issued and the writer is not
// inside Write; empty lanes are not enough, the last line can still be in Write);
// when no line completed for the close timeout (ErrWriterStalled is latched); or
// when the close limit has passed though lines were still completing. If a
// failure is latched, it does not wait. In the last two cases and a latch it
// abandons the writer goroutine, which may be stuck in Write: it takes no further
// line, so at most the one already in Write can still reach the consumer. That
// line was counted as lost, so the count can be one too high, never one too low
// for what Close gave up on.
//
// It returns the first latched error joined with ErrLinesLost, or nil. The count
// in ErrLinesLost is issued - written (the lines still on a lane, the one inside
// Write, and one whose Write failed), plus each Send Close woke, plus each event
// turned away or unwritable before Close returned (after a latch, after
// session_ended, a flush that found no room), plus each approval_requested
// written whose Decide had not yet run (its denial can no longer be written). An event that would have made
// several lines counts once. A Send after Close returns is not counted: nothing
// can return it, and the app calls none.
func (f *Frontend) Close() error {
	f.closeOnce.Do(func() { f.closeErr = f.doClose() })
	return f.closeErr
}

// doClose is Close's body, run once.
func (f *Frontend) doClose() error {
	f.mu.Lock()
	f.closed = true
	woken := int64(f.waiting)
	f.rotateLocked() // wake the Sends waiting for room
	f.cond.Broadcast()

	f.flushOnCloseLocked()
	f.held = map[int64]string{}
	// A request written and not yet decided has no denial line, and Decide after
	// Close writes nothing, so the consumer would read a request with no answer.
	// Count each as lost, so the gap is reported and not silent.
	f.dropped += int64(len(f.seen))
	f.seen = map[int64]struct{}{}

	idle := time.NewTimer(f.closeTimeout)
	limit := time.NewTimer(f.closeLimit)
	defer idle.Stop()
	defer limit.Stop()
	progress := f.written
wait:
	for f.latched == nil && (f.written != f.issued || f.inWrite) {
		ch := f.space
		f.mu.Unlock()
		var idleFired, limitFired bool
		select {
		case <-ch:
		case <-idle.C:
			idleFired = true
		case <-limit.C:
			limitFired = true
		}
		f.mu.Lock()
		switch {
		case limitFired:
			// The overall limit: a slow but live consumer with a deep queue.
			f.abandoned = true
			f.cond.Broadcast()
			break wait
		case f.written != progress:
			progress = f.written
			idle.Reset(f.closeTimeout)
		case idleFired:
			f.latchLocked(fmt.Errorf("%w: no line completed in %v while closing", ErrWriterStalled, f.closeTimeout))
		}
	}
	if f.latched != nil {
		f.abandoned = true
		f.cond.Broadcast()
	}
	lost := f.issued - f.written + woken + f.dropped
	latched := f.latched
	f.mu.Unlock()

	var errs []error
	if latched != nil {
		errs = append(errs, latched)
	}
	if lost > 0 {
		errs = append(errs, fmt.Errorf("%w: %d", ErrLinesLost, lost))
	}
	return errors.Join(errs...)
}

// flushOnCloseLocked queues what is held, on the control lane, tails first and
// the buffered text last; or, when nothing may be written, counts it as lost. mu
// is held.
func (f *Frontend) flushOnCloseLocked() {
	n := int64(len(f.held))
	if f.bufHas {
		n++
	}
	if n == 0 {
		return
	}
	if f.latched != nil || f.ended {
		f.dropped += n
		f.clearTextLocked()
		return
	}
	var group []pending
	for _, id := range f.heldIDsLocked() {
		p, err := encodeEvent(event.CommandOutputChunk{ID: id, Chunk: f.held[id]})
		if err != nil {
			f.latchLocked(err)
			f.dropped += n
			f.clearTextLocked()
			return
		}
		group = append(group, p)
	}
	if text, has, err := f.textLineLocked(); err != nil {
		f.latchLocked(err)
		f.dropped += n
		f.clearTextLocked()
		return
	} else if has {
		group = append(group, text)
	}
	if len(f.ctrl)+len(group) > ctrlCap {
		f.latchLocked(fmt.Errorf("%w: the control lane is full", ErrWriterStalled))
		f.dropped += n
		f.clearTextLocked()
		return
	}
	f.putLocked(&f.ctrl, group)
	f.clearTextLocked()
}
