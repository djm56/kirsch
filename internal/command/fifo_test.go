//go:build unix

package command

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestFIFOSkippedWithoutBlocking: a FIFO named x.md is skipped with a warning
// and Load returns; opening a FIFO for reading would block until a writer
// appears, so a Load that reached the open would hang, and the deadline fails
// the test instead. The regular file beside it is the positive control.
func TestFIFOSkippedWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "real.md", "real")
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.md"), 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}

	type result struct {
		cmds  []Command
		warns []string
	}
	done := make(chan result, 1)
	go func() {
		c, w := Load(dir, "", "", nil)
		done <- result{c, w}
	}()
	select {
	case r := <-done:
		if got, want := strings.Join(names(r.cmds), ","), "real"; got != want {
			t.Errorf("loaded names = %q, want %q", got, want)
		}
		if !warnedAbout(r.warns, "pipe.md", "not a regular file") {
			t.Errorf("no warning for the FIFO: %q", r.warns)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load blocked on a FIFO")
	}
}
