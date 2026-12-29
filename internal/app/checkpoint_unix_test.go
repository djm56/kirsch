//go:build unix

package app

import (
	"context"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestCheckpointRefusesNonRegularFile: entry point checkpointer.Begin, called
// directly because apply_patch itself refuses a special file earlier. A named
// pipe is refused without being opened (an open would wait for a writer), the
// slot is given back, and nothing is left behind.
func TestCheckpointRefusesNonRegularFile(t *testing.T) {
	e := newCPEnv(t, false, nil)
	if err := syscall.Mkfifo(e.path("pipe"), 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	type result struct{ err error }
	done := make(chan result, 1)
	go func() {
		_, err := e.begin(context.Background(), "pipe")
		done <- result{err}
	}()
	select {
	case r := <-done:
		if r.err == nil || !strings.Contains(r.err.Error(), "regular") {
			t.Errorf("Begin = %v, want a refusal that says the file is not a regular file", r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Begin hung on a named pipe")
	}
	if got := e.copyFolders(); len(got) != 0 {
		t.Errorf("copy folders %v left", got)
	}
	select {
	case e.a.checkpoints.slot <- struct{}{}:
		<-e.a.checkpoints.slot
	default:
		t.Error("the slot is still held")
	}
}
