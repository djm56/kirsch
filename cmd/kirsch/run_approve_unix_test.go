//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestApproveFileFifoDoesNotHang (10.3, the FIFO part of
// TestApproveFileMissingDirFifoSymlink): a named pipe is refused as not a regular
// file, from the Lstat, before any open. An open of a FIFO with no writer would
// block forever, so the call runs in a goroutine with a deadline and the test
// fails, instead of hanging, if the loader makes a blocking open of it. It proves
// that the final component's Lstat refuses the pipe before the open; it does not
// prove that no non-blocking open is made (the open flags are O_NONBLOCK, which
// would return at once). Where named pipes do not exist it skips.
func TestApproveFileFifoDoesNotHang(t *testing.T) {
	ws, _ := repoWS(t)
	fifo := filepath.Join(plainFolder(t), "pipe.toml")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("named pipes are not available: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := loadApprovalFile(fifo, ws)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("err = %v, want a refusal as not a regular file", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the loader blocked on a named pipe")
	}
}

// TestRunWithAFifoExitsOneBeforeTheModel (10.3): through runCommand, a named pipe
// as the approval file ends the run with exit 1 and no model call, and does not
// hang: the run is bounded by a deadline.
func TestRunWithAFifoExitsOneBeforeTheModel(t *testing.T) {
	e := newE2E(t, "")
	fifo := filepath.Join(plainFolder(t), "pipe.toml")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("named pipes are not available: %v", err)
	}
	done := make(chan runResult, 1)
	go func() { done <- e.run("--approve", fifo) }()
	select {
	case res := <-done:
		if res.code != exitFailure || res.stdout != "" || !strings.Contains(res.stderr, "kirsch run: approval file: is not a regular file") {
			t.Errorf("code %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the run blocked on a named pipe")
	}
	if n := e.model.requests.Load(); n != 0 {
		t.Errorf("the model received %d requests, want none", n)
	}
}

// TestApproveFileMarkerNotBlockingOpened (10.3): what this test proves is narrow: no
// BLOCKING open of a repository marker is made on any route, including one that
// bypasses the open seam. Each marker name is made a named pipe with no writer: a
// blocking open of it for reading never returns, so a loader that made one would
// hang, and the call runs in a goroutine with a deadline so the test fails instead.
// It does NOT catch an O_NONBLOCK open of a marker (that returns at once on a pipe
// and the walk goes on), nor any read after such an open; those are
// TestApproveFileMarkerNeverOpened's (run_approve_test.go), which records every open
// made through the seam. Unlike a permission bit, this holds when the tests run as
// root, and an open that failed would not be told apart from the refusal itself. The
// pipe is still a marker for the walk (Lstat succeeds), so the expected result is
// the refusal naming it. Where named pipes do not exist the subtests skip and this
// property goes untested; --approve is refused on such a build anyway
// (approveSupported).
func TestApproveFileMarkerNotBlockingOpened(t *testing.T) {
	other := literalWS(t, t.TempDir())
	for _, name := range repositoryMarkers {
		t.Run(name, func(t *testing.T) {
			dir := plainFolder(t)
			pipe := filepath.Join(dir, name)
			if err := syscall.Mkfifo(pipe, 0o600); err != nil {
				t.Skipf("named pipes are not available: %v", err)
			}
			path := writeIn(t, dir, "p.toml", approveValid)
			// Release a loader stuck in an open, so a failing run leaks no goroutine.
			t.Cleanup(func() {
				if f, err := os.OpenFile(pipe, os.O_RDWR, 0); err == nil {
					_ = f.Close()
				}
			})
			done := make(chan error, 1)
			go func() {
				_, err := loadApprovalFile(path, other)
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), "("+name+")") {
					t.Errorf("err = %v, want a refusal naming (%s)", err, name)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("the loader blocked on the marker %s: it opened it", name)
			}
		})
	}
}

// TestApproveFileHardLinkRefused (10.3): a file hard-linked into a repository (link
// count 2) is refused where the platform reports counts: the folder walk cannot see
// the second name, so the count is the only evidence of it. The control is the same
// file with one name, which loads.
func TestApproveFileHardLinkRefused(t *testing.T) {
	ws, repo := repoWS(t)
	dir := plainFolder(t)
	path := writeIn(t, dir, "p.toml", approveValid)
	if _, known := linkCount(mustStat(t, path)); !known {
		t.Skip("this platform does not report a link count")
	}
	mustLoad(t, path, ws) // control: one name
	if err := os.Link(path, filepath.Join(repo, "alias.toml")); err != nil {
		t.Skipf("hard links are not available: %v", err)
	}
	mustRefuse(t, path, ws, "more than one hard link")
}

// TestApproveFileSwappedForLinkFailsAtOpen (10.3): through the afterLstat seam, a
// symlink is put in place of the checked file. O_NOFOLLOW makes the open itself
// fail, so the refusal is "cannot be opened", not the later "changed while it was
// being opened" that the comparison of the handle with the Lstat result would give:
// that pins the flag on its own.
func TestApproveFileSwappedForLinkFailsAtOpen(t *testing.T) {
	ws := literalWS(t, t.TempDir())
	dir := plainFolder(t)
	path := writeIn(t, dir, "p.toml", approveValid)
	evil := writeIn(t, dir, "evil.toml", "[commands]\nallow = [\"git *\"]\n")
	seams := approveSeams{afterLstat: func() {
		if err := os.Remove(path); err != nil {
			t.Fatalf("seam: %v", err)
		}
		if err := os.Symlink(evil, path); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
	}}
	_, err := loadApprovalFileWith(path, ws, seams)
	if err == nil || !strings.Contains(err.Error(), "cannot be opened") || strings.Contains(err.Error(), "changed while it was being opened") {
		t.Errorf("err = %v, want a refusal at the open (cannot be opened)", err)
	}
}

// mustStat stats path or fails the test.
func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}
