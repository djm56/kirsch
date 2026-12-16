package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
)

// loopThreshold is the default run length (config key agent.loop_threshold) at
// which a tool call is put to the user instead of being run: the call that would
// be the loopThreshold-th identical call in a row is held until it is approved.
const loopThreshold = 3

// toolErrLoopRejected is the ErrorKind of the result given to a call the user
// refused to let a repeated call through.
const toolErrLoopRejected = "loop_rejected"

// loopRejectedContent is the content of the loop_rejected result. It is fixed
// text so the session log and the model both see the same words.
const loopRejectedContent = "not run: the user stopped this turn after the same call was repeated with the same input"

// ErrLoopRejected is returned by Turn when the user refused to let a repeated
// tool call run, or when Tools cannot ask (it does not implement LoopApprover).
var ErrLoopRejected = errors.New("agent: the user stopped the turn after a repeated tool call")

// errLoopApproval marks an error that came from asking LoopApprover. Turn uses
// it to know that every tool_use id has been answered and the result message
// is to be appended before the error is returned.
var errLoopApproval = errors.New("agent: loop approval failed")

// LoopApprover is an optional interface a Tools implementation may also
// implement. Turn calls ApproveLoop, before invoking the call, when c would be
// the repeats-th identical call in a row, repeats being at least loopThreshold.
// A true answer lets the call run; false stops the turn with ErrLoopRejected.
// An error ends the turn: the held call gets the bare cancelled result, each
// later call of its message the skipped-call text naming cancelled
// (shortCircuitResult), or the bare cancelled result when ctx is done by then,
// and Turn returns the error wrapped around errLoopApproval, so errors.Is still
// finds the approver's error.
// ApproveLoop should return when ctx is done; Turn stops waiting for it then
// in any case.
type LoopApprover interface {
	// ApproveLoop reports whether c may run. repeats is the length of the run
	// of identical calls, c included.
	ApproveLoop(ctx context.Context, c ToolCall, repeats int) (bool, error)
}

// loopGuard counts consecutive identical tool calls within one Turn. A call is
// identical to the one before it when callKey gives the same key. The zero value
// is an empty guard; Turn makes a new one at its start and nothing is shared
// between turns.
type loopGuard struct {
	// key is the key of the last call noted. It is meaningful when run > 0.
	key [sha256.Size]byte
	// run is the number of consecutive calls noted with key.
	run int
	// threshold is the run length at which admit asks the user. Zero, the zero
	// value, means the default, loopThreshold.
	threshold int
}

// limit returns the run length at which admit asks the user.
func (g *loopGuard) limit() int {
	if g.threshold < 1 {
		return loopThreshold
	}
	return g.threshold
}

// note counts c as the next call of the turn and returns the length of the run
// it is now part of. The turn does not note every call it reaches. admit notes
// the call it is given before it decides, so that call is noted whether it is
// then allowed, guard-rejected or its approval fails, and it stays noted when
// ctx finishes while it is in flight. Turn passes some calls to note without
// running them: an unknown tool and each call after it in its message, every
// call of a cut-off message, and each call skipped after a sibling failed. A
// call that follows a guard-rejected call, a call whose approval failed or a
// call that was in flight when ctx finished is not noted, and neither is a call
// reached after ctx is done. A call with a different key starts a new run of 1.
func (g *loopGuard) note(c ToolCall) int {
	k := callKey(c)
	if g.run > 0 && k == g.key {
		g.run++
	} else {
		g.key = k
		g.run = 1
	}
	return g.run
}

// admit notes c and decides whether it may run. Below loopThreshold it returns
// true without asking. At or above it, it asks tools, when tools implements
// LoopApprover, and returns the answer; without an approver the answer is false.
// An approved call restarts the run at 0, so the next question comes after
// loopThreshold more identical calls. An error from the approver, or ctx
// finishing first, is returned wrapped around errLoopApproval and ctx.Err()
// respectively.
//
// admit is for a known call that Turn is about to run. It notes the call
// before it decides, so the call is noted whether it is then allowed,
// guard-rejected or its approval fails. An unknown tool and each call after it
// in its message, a call of a cut-off message and a call skipped after a sibling
// failed are passed to note instead and are never put to the user.
func (g *loopGuard) admit(ctx context.Context, tools Tools, c ToolCall) (bool, error) {
	repeats := g.note(c)
	if repeats < g.limit() {
		return true, nil
	}
	ap, ok := tools.(LoopApprover)
	if !ok {
		return false, nil
	}

	type answer struct {
		ok  bool
		err error
	}
	out := make(chan answer, 1)
	go func(call ToolCall) {
		ok, err := ap.ApproveLoop(ctx, call, repeats)
		out <- answer{ok, err}
	}(copyToolCall(c))

	select {
	case <-ctx.Done():
		return false, joinApproval(ctx.Err())
	case a := <-out:
		if a.err != nil {
			return false, joinApproval(a.err)
		}
		if a.ok {
			g.run = 0
		}
		return a.ok, nil
	}
}

// joinApproval wraps err so that errors.Is finds both errLoopApproval and err.
// The message adds no line break of its own.
func joinApproval(err error) error {
	return fmt.Errorf("%w: %w", errLoopApproval, err)
}

// loopRejectedResult returns the result block for the call the user refused.
func loopRejectedResult(callID string) ResultBlock {
	return ResultBlock{
		CallID:    callID,
		Content:   loopRejectedContent,
		IsError:   true,
		ErrorKind: toolErrLoopRejected,
	}
}

// callKey returns the SHA-256 of c's tool name, a 0x00 byte, then the canonical
// form of c's input (see canonicalJSON). Input that is not a single valid JSON
// value is hashed as its raw bytes.
func callKey(c ToolCall) [sha256.Size]byte {
	h := sha256.New()
	h.Write([]byte(c.Name))
	h.Write([]byte{0})
	if canon, ok := canonicalJSON(c.Input); ok {
		h.Write(canon)
	} else {
		h.Write(c.Input)
	}
	var k [sha256.Size]byte
	copy(k[:], h.Sum(nil))
	return k
}

// canonicalJSON returns raw rewritten with object keys sorted at every depth
// and no whitespace between tokens. Numbers keep the spelling they have in raw
// (they are never passed through float64) and strings are compared by their
// decoded value. When an object repeats a key, the last value is kept. ok is
// false when raw is not exactly one valid JSON value.
func canonicalJSON(raw []byte) (out []byte, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	var buf bytes.Buffer
	writeCanonical(&buf, v)
	return buf.Bytes(), true
}

// writeCanonical writes v, a value decoded by encoding/json with UseNumber, to
// buf in the form canonicalJSON returns.
func writeCanonical(buf *bytes.Buffer, v any) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeCanonicalString(buf, k)
			buf.WriteByte(':')
			writeCanonical(buf, x[k])
		}
		buf.WriteByte('}')
	case []any:
		buf.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeCanonical(buf, e)
		}
		buf.WriteByte(']')
	case string:
		writeCanonicalString(buf, x)
	case json.Number:
		buf.WriteString(x.String())
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	default: // nil: JSON null
		buf.WriteString("null")
	}
}

// writeCanonicalString writes s as a JSON string.
func writeCanonicalString(buf *bytes.Buffer, s string) {
	b, _ := json.Marshal(s) // a string always marshals
	buf.Write(b)
}
