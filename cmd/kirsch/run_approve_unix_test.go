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
// fails, instead of hanging, if the loader ever opens it.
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

// mustStat stats path or fails the test.
func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}
