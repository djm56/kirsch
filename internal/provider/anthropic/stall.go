package anthropic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// defaultIdleTimeout is the stall timeout used when Options.IdleTimeout is not
// set: the built-in provider.request_timeout_seconds, 600.
const defaultIdleTimeout = 600 * time.Second

// errStalled is the sentinel every *stallError matches under errors.Is.
var errStalled = errors.New("no data from the provider")

// stallError is the failure of an attempt that received no bytes for the idle
// timeout. It reads as a timeout to net.Error callers, so isNetworkError treats
// a stall before the response headers as transient and Stream retries it; a stall
// after the 200 headers is not retried, because Stream never retries once a
// response has begun to stream.
type stallError struct{ timeout time.Duration }

// Error words the stall as "no data from the provider for N s".
func (e *stallError) Error() string {
	return "no data from the provider for " + durationText(e.timeout)
}

// Is reports a match with errStalled.
func (e *stallError) Is(target error) bool { return target == errStalled }

// Timeout implements net.Error: a stall is a timeout.
func (e *stallError) Timeout() bool { return true }

// Temporary implements net.Error.
func (e *stallError) Temporary() bool { return true }

// durationText words d as whole seconds ("40 s") when it is one, else with
// time.Duration's own form ("150ms"), which only tests reach.
func durationText(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%d s", int64(d/time.Second))
	}
	return d.String()
}

// idleWatch is the idle timer of one attempt (provider.request_timeout_seconds).
// It is an idle timeout, never a cap on the whole response: every read that
// returns bytes starts the wait again, so a response that keeps sending bytes is
// never cut, however long it runs in total. It is armed when the attempt starts,
// which covers the wait for the response headers, and touched when the headers
// arrive and on each read of the body. When it fires it cancels the attempt's
// context, which fails the pending Do or body Read.
type idleWatch struct {
	timeout time.Duration
	cancel  context.CancelFunc
	timer   *time.Timer
	stalled atomic.Bool
}

// newIdleWatch returns the context to send the attempt with, derived from parent,
// and the armed watch. The caller must call stop when the attempt is over.
func newIdleWatch(parent context.Context, timeout time.Duration) (context.Context, *idleWatch) {
	ctx, cancel := context.WithCancel(parent)
	w := &idleWatch{timeout: timeout, cancel: cancel}
	w.timer = time.AfterFunc(timeout, func() {
		w.stalled.Store(true)
		cancel()
	})
	return ctx, w
}

// touch starts the idle wait again, because bytes arrived.
func (w *idleWatch) touch() {
	if !w.stalled.Load() {
		w.timer.Reset(w.timeout)
	}
}

// stop disarms the timer and cancels the attempt's context, releasing it.
func (w *idleWatch) stop() {
	w.timer.Stop()
	w.cancel()
}

// err returns the stall error for this watch.
func (w *idleWatch) err() error { return &stallError{timeout: w.timeout} }

// idleReader reads from r and touches the watch on every read that returns
// bytes. When the watch has fired, a failed read returns the stall error in
// place of the context error the cancelled request produced.
type idleReader struct {
	r io.Reader
	w *idleWatch
}

// Read implements io.Reader.
func (ir idleReader) Read(p []byte) (int, error) {
	n, err := ir.r.Read(p)
	if n > 0 {
		ir.w.touch()
	}
	if err != nil && err != io.EOF && ir.w.stalled.Load() {
		return n, ir.w.err()
	}
	return n, err
}
