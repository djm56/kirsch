//go:build unix

package session

// Tests of the export's file-kind checks and of the liveness gate (m8-d10 design
// section 7, tests 9 and 13). They need unix: FIFOs, symlinks and the flock the
// workspace lock is built on. Sessions are written by the real Store and the lock
// is the real Acquire, as lockprobe_test.go does; the clock, quietPeriod and file
// times are the seams.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
)

// TestExportRefusesNonRegularFile (test 9): a symlink to a good session, a FIFO
// and a directory named like a session are each refused with ErrNotSessionFile,
// and the FIFO does not block the scan. Control: the regular file is scanned.
func TestExportRefusesNonRegularFile(t *testing.T) {
	dir := t.TempDir()
	good := exWrite(t, dir, exID(1), strings.Join(exTurn(t, 1, "hello"), ""))
	link := filepath.Join(dir, exID(2)+sessionFileExt)
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, exID(3)+sessionFileExt)
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(dir, exID(4)+sessionFileExt)
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}

	for name, p := range map[string]string{"symlink": link, "FIFO": fifo, "directory": folder} {
		done := make(chan error, 1)
		go func() {
			_, err := scanSession(p, ExportOptions{})
			done <- err
		}()
		select {
		case err := <-done:
			if !errors.Is(err, ErrNotSessionFile) {
				t.Errorf("%s: scan = %v, want ErrNotSessionFile", name, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the scan blocked", name)
		}
	}
	if sc, err := scanSession(good, ExportOptions{}); err != nil || sc.FirstPrompt != "hello" {
		t.Errorf("control: regular file = %+v, %v; want a scan", sc, err)
	}
}

// TestListDoesNotBlockOnAFifo: entry point describeSession. A FIFO at a listed
// name (the file a swap after the folder listing would leave) is not opened for a
// read that would block: the Lstat refuses it first, and the open is O_NONBLOCK
// for the swap between the Lstat and the open. It is skipped, not described.
func TestListDoesNotBlockOnAFifo(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, exID(1)+sessionFileExt)
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan describeState, 1)
	go func() {
		_, state := describeSession(fifo, exID(1), redactOptions{})
		done <- state
	}()
	select {
	case state := <-done:
		if state != describeSkipped {
			t.Errorf("state = %v, want describeSkipped", state)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("describeSession blocked on a FIFO")
	}
}

// exStoreSession writes session number n of the workspace with the real Store: one
// turn with the given prompt, flushed. The store is closed when the test ends. It
// returns the session's path.
func exStoreSession(t *testing.T, root, ws string, n int, prompt string) string {
	t.Helper()
	if err := os.MkdirAll(SessionDir(root, ws), 0o700); err != nil {
		t.Fatal(err)
	}
	path := SessionPath(root, ws, exID(n))
	st, err := New(path, WithCadence(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	st.RecordTurnStarted(1)
	st.Record(agent.RecordAppend, userText(prompt))
	st.RecordTurnCompleted("success")
	if err := st.Flush(); err != nil {
		t.Fatal(err)
	}
	return path
}

// exAge sets path's modification time to age before now.
func exAge(t *testing.T, path string, age time.Duration) {
	t.Helper()
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// exLive returns a LiveCheck that probes the workspace's real lock and reads the
// real clock.
func exLive(root, ws string) *LiveCheck {
	return &LiveCheck{Probe: func() (LockState, error) { return ProbeLock(root, ws) }, Now: time.Now}
}

// TestExportLivenessGate (test 13): each row of design 1.5 is a refusal or a
// scan, against real Stores and the real lock. The scan's Summary sentence for a
// passed gate is the document's, and is pinned where the document is built.
func TestExportLivenessGate(t *testing.T) {
	const tenMinutes = 10 * time.Minute

	t.Run("lock held, one instance", func(t *testing.T) {
		root, ws := t.TempDir(), t.TempDir()
		a, err := Acquire(root, ws)
		if err != nil {
			t.Fatal(err)
		}
		s1 := exStoreSession(t, root, ws, 1, "one")
		exAge(t, s1, tenMinutes)
		if sc, err := scanSession(s1, ExportOptions{LiveCheck: exLive(root, ws)}); !errors.Is(err, ErrExportLockHeld) || sc != nil {
			t.Errorf("lock held = %v, %v; want ErrExportLockHeld", sc, err)
		}
		if err := a.Release(); err != nil {
			t.Fatal(err)
		}
		if sc, err := scanSession(s1, ExportOptions{LiveCheck: exLive(root, ws)}); err != nil || sc.FirstPrompt != "one" {
			t.Errorf("control: lock free = %+v, %v; want a scan", sc, err)
		}
	})

	t.Run("concurrent instance, case 1: the holder's older session and the newer one are both refused", func(t *testing.T) {
		root, ws := t.TempDir(), t.TempDir()
		a, err := Acquire(root, ws) // instance A holds the lock and writes S1
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = a.Release() }()
		s1 := exStoreSession(t, root, ws, 1, "one")
		// Instance B did not get the lock, ran on, and writes the newer S2.
		s2 := exStoreSession(t, root, ws, 2, "two")
		exAge(t, s1, tenMinutes)
		exAge(t, s2, tenMinutes)
		for name, p := range map[string]string{"S1": s1, "S2": s2} {
			if sc, err := scanSession(p, ExportOptions{LiveCheck: exLive(root, ws)}); !errors.Is(err, ErrExportLockHeld) || sc != nil {
				t.Errorf("%s = %v, %v; want ErrExportLockHeld", name, sc, err)
			}
		}
	})

	t.Run("concurrent instance, case 2: A exited, B still writes S2", func(t *testing.T) {
		root, ws := t.TempDir(), t.TempDir()
		a, err := Acquire(root, ws)
		if err != nil {
			t.Fatal(err)
		}
		s1 := exStoreSession(t, root, ws, 1, "one")
		s2 := exStoreSession(t, root, ws, 2, "two") // B's file, just flushed
		if err := a.Release(); err != nil {
			t.Fatal(err)
		}
		exAge(t, s1, tenMinutes)
		sc, err := scanSession(s2, ExportOptions{LiveCheck: exLive(root, ws)})
		if !errors.Is(err, ErrExportRecentWrite) || sc != nil || !strings.Contains(err.Error(), "less than 2 minutes ago") || !strings.Contains(err.Error(), exID(2)) {
			t.Errorf("S2 = %v, %v; want ErrExportRecentWrite naming the session and 2 minutes", sc, err)
		}
		if sc, err := scanSession(s1, ExportOptions{LiveCheck: exLive(root, ws)}); err != nil || sc.FirstPrompt != "one" {
			t.Errorf("S1 = %+v, %v; want a scan", sc, err)
		}
	})

	t.Run("concurrent instance, case 3: B idle for ten minutes passes the gate", func(t *testing.T) {
		root, ws := t.TempDir(), t.TempDir()
		s2 := exStoreSession(t, root, ws, 2, "two")
		exAge(t, s2, tenMinutes)
		if sc, err := scanSession(s2, ExportOptions{LiveCheck: exLive(root, ws)}); err != nil || sc.FirstPrompt != "two" {
			t.Errorf("S2 = %+v, %v; want a scan (the gate cannot see an idle Kirsch that holds no lock)", sc, err)
		}
	})

	t.Run("lock unreadable", func(t *testing.T) {
		root, ws := t.TempDir(), t.TempDir()
		l, err := Acquire(root, ws) // creates the .lock file the probe opens
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Release(); err != nil {
			t.Fatal(err)
		}
		s1 := exStoreSession(t, root, ws, 1, "one")
		exAge(t, s1, tenMinutes)

		orig := flockFn
		t.Cleanup(func() { flockFn = orig })
		flockFn = func(int, int) error { return syscall.EACCES }
		if sc, err := scanSession(s1, ExportOptions{LiveCheck: exLive(root, ws)}); !errors.Is(err, ErrExportLockUnknown) || sc != nil {
			t.Errorf("flock failing = %v, %v; want ErrExportLockUnknown", sc, err)
		}
		flockFn = orig

		// The platform stub, and any probe that cannot tell: the seam returns
		// LockUnknown with no error, or an error.
		for name, probe := range map[string]func() (LockState, error){
			"unknown":      func() (LockState, error) { return LockUnknown, nil },
			"error":        func() (LockState, error) { return LockFree, errors.New("boom") },
			"bad state":    func() (LockState, error) { return LockState(99), nil },
			"nil probe":    nil,
			"error + held": func() (LockState, error) { return LockHeld, errors.New("boom") },
		} {
			lc := &LiveCheck{Probe: probe, Now: time.Now}
			if sc, err := scanSession(s1, ExportOptions{LiveCheck: lc}); !errors.Is(err, ErrExportLockUnknown) || sc != nil {
				t.Errorf("%s = %v, %v; want ErrExportLockUnknown", name, sc, err)
			}
		}
		lc := &LiveCheck{Probe: func() (LockState, error) { return LockFree, nil }}
		if sc, err := scanSession(s1, ExportOptions{LiveCheck: lc}); !errors.Is(err, ErrExportLockUnknown) || sc != nil {
			t.Errorf("nil clock = %v, %v; want a refusal", sc, err)
		}
	})

	t.Run("lock taken during the read", func(t *testing.T) {
		root, ws := t.TempDir(), t.TempDir()
		s1 := exStoreSession(t, root, ws, 1, "one")
		exAge(t, s1, tenMinutes)
		probeSeq := func(states ...LockState) (*LiveCheck, *int) {
			calls := new(int)
			return &LiveCheck{
				Probe: func() (LockState, error) {
					s := states[min(*calls, len(states)-1)]
					*calls++
					return s, nil
				},
				Now: time.Now,
			}, calls
		}
		lc, calls := probeSeq(LockFree, LockHeld)
		if sc, err := scanSession(s1, ExportOptions{LiveCheck: lc}); !errors.Is(err, ErrExportLockHeld) || sc != nil || *calls != 2 {
			t.Errorf("free then held = %v, %v after %d probes; want ErrExportLockHeld after 2", sc, err, *calls)
		}
		lc, calls = probeSeq(LockFree, LockFree)
		if sc, err := scanSession(s1, ExportOptions{LiveCheck: lc}); err != nil || sc == nil || *calls != 2 {
			t.Errorf("control: free both times = %v, %d probes; want a scan after exactly 2 probes", err, *calls)
		}
		lc, calls = probeSeq(LockHeld)
		if _, err := scanSession(s1, ExportOptions{LiveCheck: lc}); !errors.Is(err, ErrExportLockHeld) || *calls != 1 {
			t.Errorf("held first = %v after %d probes; want it refused before the open, after 1 probe", err, *calls)
		}
	})

	t.Run("modified during the read", func(t *testing.T) {
		root, ws := t.TempDir(), t.TempDir()
		s1 := exStoreSession(t, root, ws, 1, "one")
		exAge(t, s1, tenMinutes)
		appendLine := func() {
			f, err := os.OpenFile(s1, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = f.WriteString(exRec(t, "turn.started", "turn", 2))
			_ = f.Close()
		}
		touch := func() { exAge(t, s1, time.Minute) }
		// The size changes and the modification time is put back, so only the size
		// comparison can see it.
		appendKeepTime := func() {
			info, err := os.Stat(s1)
			if err != nil {
				t.Error(err)
				return
			}
			appendLine()
			if err := os.Chtimes(s1, info.ModTime(), info.ModTime()); err != nil {
				t.Error(err)
			}
		}
		// Without a gate, the comparison still runs: it protects the one open.
		for name, opts := range map[string]ExportOptions{
			"append, no gate":     {afterScan: appendLine},
			"touch, no gate":      {afterScan: touch},
			"size only, no gate":  {afterScan: appendKeepTime},
			"append, gate":        {afterScan: appendLine, LiveCheck: exLive(root, ws)},
			"a late clock + gate": {afterScan: appendLine, LiveCheck: &LiveCheck{Probe: func() (LockState, error) { return LockFree, nil }, Now: func() time.Time { return time.Now().Add(time.Hour) }}},
		} {
			exAge(t, s1, tenMinutes)
			if sc, err := scanSession(s1, opts); !errors.Is(err, ErrExportChanged) || sc != nil {
				t.Errorf("%s = %v, %v; want ErrExportChanged", name, sc, err)
			}
			// Put the file back as it was for the next row: drop the appended turn.
			resetSession(t, s1, "one")
		}
		exAge(t, s1, tenMinutes)
		if sc, err := scanSession(s1, ExportOptions{LiveCheck: exLive(root, ws)}); err != nil || sc == nil {
			t.Errorf("control: no change during the read = %v; want a scan", err)
		}
	})

	t.Run("controls: the gate can pass and can fail", func(t *testing.T) {
		root, ws := t.TempDir(), t.TempDir()
		s1 := exStoreSession(t, root, ws, 1, "one")

		exAge(t, s1, tenMinutes)
		if _, err := scanSession(s1, ExportOptions{LiveCheck: exLive(root, ws)}); err != nil {
			t.Errorf("lock free, ten minutes old = %v, want a scan", err)
		}
		exAge(t, s1, 0)
		if _, err := scanSession(s1, ExportOptions{LiveCheck: exLive(root, ws)}); !errors.Is(err, ErrExportRecentWrite) {
			t.Errorf("lock free, modified now = %v, want ErrExportRecentWrite", err)
		}
		exAge(t, s1, -time.Hour) // a modification time in the future is recent too
		if _, err := scanSession(s1, ExportOptions{LiveCheck: exLive(root, ws)}); !errors.Is(err, ErrExportRecentWrite) {
			t.Errorf("modification time in the future = %v, want ErrExportRecentWrite", err)
		}
		exAge(t, s1, tenMinutes)
		l, err := Acquire(root, ws)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Release() }()
		if _, err := scanSession(s1, ExportOptions{LiveCheck: exLive(root, ws)}); !errors.Is(err, ErrExportLockHeld) {
			t.Errorf("lock held, ten minutes old = %v, want ErrExportLockHeld", err)
		}
		// A nil LiveCheck runs no probe and reads no clock: the same file, with the
		// lock held and a fresh modification time, is scanned.
		exAge(t, s1, 0)
		if sc, err := scanSession(s1, ExportOptions{}); err != nil || sc == nil {
			t.Errorf("nil LiveCheck = %v, want a scan whatever the lock and the file time", err)
		}
	})

	t.Run("quietPeriod is the seam of the window", func(t *testing.T) {
		root, ws := t.TempDir(), t.TempDir()
		s1 := exStoreSession(t, root, ws, 1, "one")
		exAge(t, s1, tenMinutes)
		orig := quietPeriod
		t.Cleanup(func() { quietPeriod = orig })
		quietPeriod = time.Hour
		_, err := scanSession(s1, ExportOptions{LiveCheck: exLive(root, ws)})
		if !errors.Is(err, ErrExportRecentWrite) || !strings.Contains(err.Error(), "less than 60 minutes ago") {
			t.Errorf("quietPeriod an hour, file ten minutes old = %v; want the recent-write refusal naming 60 minutes", err)
		}
		quietPeriod = time.Minute
		if _, err := scanSession(s1, ExportOptions{LiveCheck: exLive(root, ws)}); err != nil {
			t.Errorf("quietPeriod a minute, file ten minutes old = %v; want a scan", err)
		}
	})

	t.Run("the second Stat is on the scan's own descriptor", func(t *testing.T) {
		root, ws := t.TempDir(), t.TempDir()
		s1 := exStoreSession(t, root, ws, 1, "original")
		exAge(t, s1, tenMinutes)
		other := exWrite(t, filepath.Dir(s1), "swap", strings.Join(exTurn(t, 1, "intruder"), ""))
		// After the open, the path is replaced by another file (a different size and
		// time). The scan judges the file it opened, so the two Stats agree, and the
		// document is the opened file's.
		opts := ExportOptions{
			LiveCheck: exLive(root, ws),
			afterOpen: func() {
				if err := os.Rename(other, s1); err != nil {
					t.Error(err)
				}
			},
		}
		sc, err := scanSession(s1, opts)
		if err != nil || sc.FirstPrompt != "original" {
			t.Errorf("scan after a swap of the path = %+v, %v; want the opened file's content", sc, err)
		}
		if b, _ := os.ReadFile(s1); !strings.Contains(string(b), "intruder") {
			t.Errorf("control: the path was not swapped")
		}
	})
}

// resetSession rewrites path as one finished turn with the given prompt.
func resetSession(t *testing.T, path, prompt string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(exTurn(t, 1, prompt), "")), 0o600); err != nil {
		t.Fatal(err)
	}
}
