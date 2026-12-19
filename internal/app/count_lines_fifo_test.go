//go:build unix

package app

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestCountFileLinesNamedPipeDoesNotBlock: a named pipe with no writer makes
// countFileLines return an error. A plain read-only open of such a pipe waits
// for a writer, which would hang describePatch and so the turn; the deadline
// fails the test instead of hanging it. The regular file beside it is the
// positive control.
func TestCountFileLinesNamedPipeDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe.txt")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}

	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	go func() {
		n, err := countFileLines(pipe)
		done <- result{n, err}
	}()
	select {
	case r := <-done:
		if r.err == nil {
			t.Errorf("countFileLines(named pipe) = %d, nil; want an error", r.n)
		}
	case <-time.After(5 * time.Second):
		// The goroutine is stuck in open(2); it is released when the test process
		// exits, so there is nothing to clean up here.
		t.Fatal("countFileLines blocked on a named pipe with no writer")
	}

	regular := filepath.Join(dir, "regular.txt")
	if err := os.WriteFile(regular, []byte("a\nb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := countFileLines(regular); err != nil || n != 2 {
		t.Errorf("countFileLines(regular) = %d, %v; want 2, nil", n, err)
	}
}
