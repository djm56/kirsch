//go:build unix

package tool

import (
	"context"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestTouchFingerprintNamedPipe: entry point touchFingerprint. A named pipe is
// unknown and the call returns: it is never opened for a writer to appear (the open
// is non-blocking and checked, as m8-d6's is). Control: a regular file next to it is
// hashed.
func TestTouchFingerprintNamedPipe(t *testing.T) {
	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		skipTest(t, "mkfifo is unavailable here: %v", err)
	}
	got := make(chan string, 1)
	go func() { got <- touchFingerprint(context.Background(), pipe) }()
	select {
	case fp := <-got:
		if fp != fpUnknown {
			t.Errorf("a named pipe = %q, want unknown", fp)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("touchFingerprint blocked on a named pipe")
	}

	writeRel(t, dir, "regular", "x\n")
	if fp := touchFingerprint(context.Background(), filepath.Join(dir, "regular")); !strings.HasPrefix(fp, "f:") {
		t.Errorf("control: a regular file = %q, want a hash", fp)
	}
}
