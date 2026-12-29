package app

import (
	"context"
	"testing"

	"github.com/djm56/kirsch/internal/event"
)

// TestCancelRootCancelsOnlyTheRoot: entry point CancelRoot. Work derived from the
// root context stops, and nothing else of Close happens: the store is not closed,
// the outbox is not marked closing (so SendEvent is still accepted, which the
// session_ended line after the cancel depends on) and the frontend is not closed.
// A second call is harmless. It fails if CancelRoot grows any of Close's effects.
func TestCancelRootCancelsOnlyTheRoot(t *testing.T) {
	fe := newStubFE()
	a := newHeadlessApp(t, fe)
	derived, cancel := context.WithCancel(a.rootCtx)
	defer cancel()

	a.CancelRoot()
	a.CancelRoot()

	if derived.Err() == nil {
		t.Error("a context derived from the root is still live after CancelRoot")
	}
	a.storeMu.Lock()
	closed := a.closed
	a.storeMu.Unlock()
	if closed {
		t.Error("CancelRoot closed the session store")
	}
	a.out.mu.Lock()
	closing := a.out.closing
	a.out.mu.Unlock()
	if closing {
		t.Error("CancelRoot set the outbox's closing flag")
	}
	if n := fe.closeCount(); n != 0 {
		t.Errorf("CancelRoot closed the frontend %d times", n)
	}
	if err := a.SendEvent(event.SessionEnded{Status: "interrupted"}); err != nil {
		t.Errorf("SendEvent after CancelRoot = %v, want it accepted", err)
	}
}
