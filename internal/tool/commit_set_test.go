package tool

// Tests for the m8-d9 touched set (design note section 8, test 18 and the Begin
// half of test 19). Repositories are temp folders under an isolated git
// environment (newRepo). No test prints the process environment: the variables they
// set are fixed literals and failure messages name variables.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/workspace"
)

// beginApply runs Begin and Applied for changes with the files as they are on
// disk, and returns the PendingTouch's set for reading entries. Tests that need the
// files to change between the two call Begin and Applied themselves.
func beginApply(t *testing.T, set *TouchSet, ws *workspace.Workspace, changes ...string) {
	t.Helper()
	ctx := context.Background()
	set.Begin(ctx, ws, modifies(changes...)).Applied(ctx)
}

// warmUpStub runs the stub git once while the flag file exists (the stub's script exits
// at once for it), then removes the flag, so the timed run that follows does not pay the
// cost of the first run of a fresh script. The stub is the git first on PATH.
func warmUpStub(t *testing.T, flag string) {
	t.Helper()
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "status").Run(); err != nil { // #nosec G204 -- the stub git of this test
		t.Fatalf("the warm-up run of the stub failed: %v", err)
	}
	if err := os.Remove(flag); err != nil {
		t.Fatal(err)
	}
}

// TestTouchSetBeginHungGit: entry point TouchSet.Begin (design 2.2, review 5a-2 W3).
// A git that ignores the interrupt and never ends (a stub that traps SIGINT and
// sleeps) is stopped by the kill after Begin's short wait delay, so Begin returns
// within its total budget plus that delay, far inside the 5 second default delay,
// and leaves the path unknown. Control: the same shortened budget with the real git
// gives clean (with a generous call limit), so the bound is about the hang.
func TestTouchSetBeginHungGit(t *testing.T) {
	// The call limit leaves the stub time to start and install its trap (a first run
	// of a fresh script can be slow), so the interrupt finds it ignoring SIGINT. The
	// limits are the stub's start allowance: the bound below is derived from the budget
	// and the kill delay, so a longer call limit moves it with them and it still
	// says "a hung git ends within the budget plus the kill delay plus slack".
	const call, budget, wait = 1500 * time.Millisecond, 2500 * time.Millisecond, 300 * time.Millisecond
	_, ws := newRepo(t)

	// The control gives the real git a generous budget, so a slow start cannot fail it.
	set := newTouchSetForTest(&commitSeam{beginCallLimit: 5 * time.Second, beginWaitDelay: wait})
	beginApply(t, set, ws, "top.txt")
	if got := entryOf(t, set, "top.txt").Before; got != baseClean {
		t.Fatalf("control: Before with the real git = %v, want clean", got)
	}

	// The script ignores SIGINT, which is all the cancel sends, so only the kill
	// after the wait delay ends it. Its loop makes one sleep of a second at a time, so
	// when the kill takes the shell the one orphaned sleep is gone within a second and
	// none is left behind.
	// The trap is installed before the marker is written, so a marker that exists means
	// the interrupt is already ignored (review 5a-3, W4: with the marker first, an
	// interrupt between the two lines killed the shell). A warm-up run, which exits at
	// once while the flag file exists, absorbs the first-run cost of a fresh script.
	marker := filepath.Join(t.TempDir(), "marker")
	warm := filepath.Join(t.TempDir(), "warm")
	stubGit(t, "trap '' INT\nif [ -e '"+warm+"' ]; then exit 0; fi\necho started >> '"+marker+"'\ni=0\nwhile [ $i -lt 30 ]; do sleep 1; i=$((i+1)); done\necho ended >> '"+marker+"'\n")
	warmUpStub(t, warm)
	hung := newTouchSetForTest(&commitSeam{beginCallLimit: call, beginTotalLimit: budget, beginWaitDelay: wait})
	start := time.Now()
	beginApply(t, hung, ws, "top.txt")
	elapsed := time.Since(start)
	if got, _ := os.ReadFile(marker); string(got) != "started\n" {
		t.Fatalf("the stub's marker = %q, want it started and not ended: the stub did not hang as the test needs", got)
	}
	if elapsed < call+wait {
		t.Errorf("Begin returned after %v, before the call limit and the kill delay (%v): the stub did not outlive the interrupt, so the kill is not what this test shows", elapsed, call+wait)
	}
	if bound := budget + wait + 2*time.Second; elapsed > bound {
		t.Errorf("Begin with a hung git took %v, want at most %v (the budget, the kill delay and slack)", elapsed, bound)
	}
	if got := entryOf(t, hung, "top.txt").Before; got != baseUnknown {
		t.Errorf("Before after a hung git = %v, want unknown", got)
	}
}

// subStubGit returns a stub git script that answers by subcommand: config exits 1 (no
// key set), rev-parse prints an empty line (the top level), ls-files prints nothing,
// and status runs statusBody. It finds the subcommand by skipping `-C <dir>`, `-c <kv>`
// and every other option, as subOf does.
func subStubGit(statusBody string) string {
	return "sub=\"\"\nskip=0\n" +
		"for a in \"$@\"; do\n" +
		"  if [ \"$skip\" = 1 ]; then skip=0; continue; fi\n" +
		"  case \"$a\" in\n" +
		"    -C|-c) skip=1 ;;\n" +
		"    -*) ;;\n" +
		"    *) sub=\"$a\"; break ;;\n" +
		"  esac\n" +
		"done\n" +
		"case \"$sub\" in\n" +
		"  config) exit 1 ;;\n" +
		"  rev-parse) echo; exit 0 ;;\n" +
		"  ls-files) exit 0 ;;\n" +
		"  status)\n" + statusBody + "\n  ;;\n" +
		"esac\nexit 0\n"
}

// TestTouchSetBeginHungStatus: entry point TouchSet.Begin (design 2.2, review 5a-2
// W3), the second hung-git case. The earlier calls get through (the configuration
// read exits 1, the prefix read prints an empty line, the index read prints nothing)
// and the status call ignores the interrupt and never ends; the kill after Begin's wait
// delay stops it, Begin returns within its budget plus that delay, and the path is
// unknown. Control: the same stub with a status that answers at once gives clean, so
// the stub gets as far as status and the bound is about the hang.
func TestTouchSetBeginHungStatus(t *testing.T) {
	// A longer call limit and budget than the kill delay needs give the stub time to
	// start; the bound below is derived from them (see TestTouchSetBeginHungGit).
	const call, budget, wait = 1500 * time.Millisecond, 2500 * time.Millisecond, 300 * time.Millisecond

	t.Run("control: a status that answers gives clean", func(t *testing.T) {
		_, ws := newRepo(t)
		stubGit(t, subStubGit("    exit 0"))
		set := newTouchSetForTest(&commitSeam{beginCallLimit: 5 * time.Second, beginWaitDelay: wait})
		beginApply(t, set, ws, "top.txt")
		if got := entryOf(t, set, "top.txt").Before; got != baseClean {
			t.Fatalf("control: Before = %v, want clean", got)
		}
	})

	t.Run("a status that never ends", func(t *testing.T) {
		_, ws := newRepo(t)
		// The trap comes before the marker, and a warm-up run absorbs the first-run cost
		// (see TestTouchSetBeginHungGit).
		marker := filepath.Join(t.TempDir(), "marker")
		warm := filepath.Join(t.TempDir(), "warm")
		stubGit(t, subStubGit("    trap '' INT\n    if [ -e '"+warm+"' ]; then exit 0; fi\n    echo started >> '"+marker+"'\n    i=0\n    while [ $i -lt 30 ]; do sleep 1; i=$((i+1)); done\n    echo ended >> '"+marker+"'"))
		warmUpStub(t, warm)
		hung := newTouchSetForTest(&commitSeam{beginCallLimit: call, beginTotalLimit: budget, beginWaitDelay: wait})
		start := time.Now()
		beginApply(t, hung, ws, "top.txt")
		elapsed := time.Since(start)
		if got, _ := os.ReadFile(marker); string(got) != "started\n" {
			t.Fatalf("the stub's marker = %q, want it started and not ended: the status call did not hang as the test needs", got)
		}
		if elapsed < call {
			t.Errorf("Begin returned after %v, before the call limit (%v): the status call did not outlive its limit", elapsed, call)
		}
		if bound := budget + wait + 2*time.Second; elapsed > bound {
			t.Errorf("Begin with a hung status took %v, want at most %v", elapsed, bound)
		}
		if got := entryOf(t, hung, "top.txt").Before; got != baseUnknown {
			t.Errorf("Before after a hung status = %v, want unknown", got)
		}
	})
}

// TestTouchSetBeginFingerprintBudget: entry point TouchSet.Begin (design 2.2,
// review 5a-2 W3). The fingerprint reads of paths already in the set run under
// Begin's total budget: when it is spent they give unknown, so the entry is left
// out, and that holds for a path that is absent too, which needs no read. The
// budget is spent by the begin-fingerprint step sleeping past it. Control: with no
// delay the same two entries, unchanged, keep no Left.
func TestTouchSetBeginFingerprintBudget(t *testing.T) {
	setup := func(t *testing.T, seam *commitSeam) (*TouchSet, *workspace.Workspace) {
		t.Helper()
		root, ws := newRepo(t)
		ctx := context.Background()
		set := newTouchSetForTest(seam)
		pt := set.Begin(ctx, ws, modifies("a.txt", "b.txt"))
		if err := os.Remove(filepath.Join(root, "a.txt")); err != nil { // After: absent
			t.Fatal(err)
		}
		writeRel(t, root, "b.txt", "new\n") // After: a regular file
		pt.Applied(ctx)
		return set, ws
	}

	t.Run("spent budget gives unknown", func(t *testing.T) {
		seam := &commitSeam{beginTotalLimit: 100 * time.Millisecond}
		seam.step = func(name string) error {
			if name == "begin-fingerprint" {
				time.Sleep(400 * time.Millisecond)
			}
			return nil
		}
		set, ws := setup(t, seam)
		set.Begin(context.Background(), ws, modifies("a.txt", "b.txt"))
		for _, p := range []string{"a.txt", "b.txt"} {
			// Not "changed between two patches": the budget ran out, so nothing is
			// known to have changed (review 5a-2p S4).
			if got := entryOf(t, set, p).Left; got != leftNotCheckedInTime {
				t.Errorf("Left of %s after fingerprint reads past the budget = %q, want %q", p, got, leftNotCheckedInTime)
			}
		}
	})

	t.Run("control: within the budget nothing is left out", func(t *testing.T) {
		set, ws := setup(t, &commitSeam{})
		set.Begin(context.Background(), ws, modifies("a.txt", "b.txt"))
		for _, p := range []string{"a.txt", "b.txt"} {
			if got := entryOf(t, set, p).Left; got != "" {
				t.Errorf("Left of %s with the budget unspent = %q, want none", p, got)
			}
		}
	})
}

// TestTouchSetLifecycle: entry point TouchSet.Begin, PendingTouch.Applied, Forget
// and Reset on a real repository. Patch 1 changes a.txt and creates b.txt; patch 2
// changes a.txt again with no edit between (control: no Left, Before kept, After
// changed). A PendingTouch that is dropped records no entry. An edit between two
// patches, made after patch 1 and seen by the next Begin, sets Left (C1 of review
// 3), which survives the patch that follows and the user reverting the edit
// (sticky). Forget folds case; Reset empties.
func TestTouchSetLifecycle(t *testing.T) {
	root, ws := newRepo(t)
	ctx := context.Background()
	set := NewTouchSet()

	// Patch 1: Begin sees both before the write; Applied records after it.
	pt := set.Begin(ctx, ws, modifies("a.txt", "b.txt"))
	if hasEntry(set, "a.txt") || hasEntry(set, "b.txt") {
		t.Fatalf("Begin recorded an entry before the patch was applied")
	}
	writeRel(t, root, "a.txt", "two\n")
	writeRel(t, root, "b.txt", "new\n")
	pt.Applied(ctx)
	a1, b1 := entryOf(t, set, "a.txt"), entryOf(t, set, "b.txt")
	if a1.Before != baseClean || b1.Before != baseClean {
		t.Errorf("Before = %v and %v, want clean for a tracked unmodified file and an absent one", a1.Before, b1.Before)
	}
	if !strings.HasPrefix(a1.After, "f:") || !strings.HasPrefix(b1.After, "f:") || a1.Left != "" {
		t.Errorf("After = %q and %q, Left = %q after one patch", a1.After, b1.After, a1.Left)
	}

	// Patch 2 to a.txt, no edit between: Before is kept although git now sees the
	// file as modified, After changes, nothing is left out (the control of C1).
	pt = set.Begin(ctx, ws, modifies("a.txt"))
	writeRel(t, root, "a.txt", "three\n")
	pt.Applied(ctx)
	a2 := entryOf(t, set, "a.txt")
	if a2.Before != baseClean {
		t.Errorf("a second patch changed Before to %v", a2.Before)
	}
	if a2.After == a1.After || a2.Left != "" {
		t.Errorf("a second patch: After changed = %v, Left = %q, want After changed and no Left", a2.After != a1.After, a2.Left)
	}

	// A dropped PendingTouch (a patch that failed) records no entry.
	set.Begin(ctx, ws, modifies("c.txt"))
	if hasEntry(set, "c.txt") {
		t.Errorf("a dropped PendingTouch recorded an entry")
	}

	// C1: the user edits b.txt after patch 1; the next Begin sees it. The patch then
	// fails (its PendingTouch is dropped), and the mark stays.
	writeRel(t, root, "b.txt", "edited by the user\n")
	set.Begin(ctx, ws, modifies("b.txt"))
	if got := entryOf(t, set, "b.txt").Left; got != leftBetweenPatches {
		t.Fatalf("Left after an edit between two patches = %q, want %q", got, leftBetweenPatches)
	}
	// The user reverts the edit and a second patch succeeds: the mark is sticky.
	writeRel(t, root, "b.txt", "new\n")
	pt = set.Begin(ctx, ws, modifies("b.txt"))
	writeRel(t, root, "b.txt", "newer\n")
	pt.Applied(ctx)
	b2 := entryOf(t, set, "b.txt")
	if b2.Left != leftBetweenPatches {
		t.Errorf("Left after the edit was reverted and a patch succeeded = %q, want it to stay", b2.Left)
	}
	if b2.After == b1.After {
		t.Errorf("After did not change after the later patch")
	}

	// Forget folds case, so a spelling that differs from the patch's still forgets.
	set.Forget([]string{"B.TXT"})
	if hasEntry(set, "b.txt") || !hasEntry(set, "a.txt") {
		t.Errorf("Forget(B.TXT) left b.txt = %v, a.txt = %v", hasEntry(set, "b.txt"), hasEntry(set, "a.txt"))
	}
	set.Reset()
	if n := len(set.snapshot()); n != 0 {
		t.Errorf("Reset left %d entries", n)
	}
}

// TestTouchSetKeysAreExact: entry point TouchSet.snapshot and Forget. Entries are
// keyed by the exact path, so A.go and a.go are two entries; snapshot marks both
// with the collision reason (neither would be offered), and Forget("a.go") removes
// both. Control: two paths with different keys are not marked.
func TestTouchSetKeysAreExact(t *testing.T) {
	ws := newTestWorkspace(t) // not a repository: Before is unknown, which is not what is tested
	set := NewTouchSet()
	beginApply(t, set, ws, "A.go", "a.go", "x.go", "y.go")
	snap := set.snapshot()
	if len(snap) != 4 {
		t.Fatalf("the set holds %d entries, want 4 (A.go and a.go are two)", len(snap))
	}
	for _, e := range snap {
		collides := e.Collision != ""
		switch e.Path {
		case "A.go":
			if !collides || !strings.Contains(e.Collision, "shares a name with a.go") {
				t.Errorf("A.go collision = %q", e.Collision)
			}
		case "a.go":
			if !collides || !strings.Contains(e.Collision, "shares a name with A.go") {
				t.Errorf("a.go collision = %q", e.Collision)
			}
		default:
			if collides {
				t.Errorf("%s is marked as colliding: %q", e.Path, e.Collision)
			}
		}
	}
	// A stored entry carries no collision: it is computed per snapshot.
	set.mu.Lock()
	for _, e := range set.entries {
		if e.Collision != "" {
			t.Errorf("an entry stores a collision reason")
		}
	}
	set.mu.Unlock()

	set.Forget([]string{"a.go"})
	if hasEntry(set, "A.go") || hasEntry(set, "a.go") || !hasEntry(set, "x.go") {
		t.Errorf("Forget(a.go) left A.go = %v, a.go = %v, x.go = %v", hasEntry(set, "A.go"), hasEntry(set, "a.go"), hasEntry(set, "x.go"))
	}
}

// TestTouchSetConcurrent: entry point TouchSet. Begin, Applied, Forget, snapshot
// and Reset from several goroutines at once, for the race detector.
func TestTouchSetConcurrent(t *testing.T) {
	ws := newTestWorkspace(t)
	set := NewTouchSet()
	ctx := context.Background()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				name := string(rune('a'+g)) + ".txt"
				set.Begin(ctx, ws, modifies(name)).Applied(ctx)
				set.snapshot()
				switch i % 10 {
				case 3:
					set.Forget([]string{name})
				case 7:
					set.Reset()
				}
			}
		}()
	}
	wg.Wait()
}

// TestTouchFingerprint: entry point touchFingerprint. A regular file is its content
// and executable bit; a missing path is absent; a symbolic link, a directory, a file
// over the cap, an unreadable file and a read under a cancelled context are unknown.
// Control: the same file twice gives the same fingerprint, and any change in content
// or mode gives another.
func TestTouchFingerprint(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	write := func(name, content string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), mode); err != nil { // #nosec G306 -- test file in a temp folder
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}

	plain := write("plain", "hello\n", 0o644)
	fp := touchFingerprint(ctx, plain)
	if !strings.HasPrefix(fp, "f:") || !strings.HasSuffix(fp, ":-") {
		t.Fatalf("a plain file = %q, want f:<hash>:-", fp)
	}
	if again := touchFingerprint(ctx, plain); again != fp {
		t.Errorf("the same file gave two fingerprints")
	}
	if other := touchFingerprint(ctx, write("other", "hello!\n", 0o644)); other == fp {
		t.Errorf("different content gave the same fingerprint")
	}
	exe := touchFingerprint(ctx, write("exe", "hello\n", 0o755))
	if !strings.HasSuffix(exe, ":x") || exe == fp {
		t.Errorf("an executable file = %q, want the same hash with :x", exe)
	}
	if got := touchFingerprint(ctx, filepath.Join(dir, "missing")); got != fpAbsent {
		t.Errorf("a missing path = %q, want %q", got, fpAbsent)
	}
	if got := touchFingerprint(ctx, dir); got != fpUnknown {
		t.Errorf("a directory = %q, want unknown", got)
	}
	if err := os.Symlink(plain, filepath.Join(dir, "link")); err != nil {
		skipTest(t, "symbolic links cannot be made here: %v", err)
	}
	if got := touchFingerprint(ctx, filepath.Join(dir, "link")); got != fpUnknown {
		t.Errorf("a symbolic link = %q, want unknown", got)
	}

	// The cap: a sparse file one byte over it is unknown without being read; one at
	// the cap is hashed (the boundary control).
	atCap, over := filepath.Join(dir, "atcap"), filepath.Join(dir, "over")
	for p, size := range map[string]int64{atCap: maxFingerprintBytes, over: maxFingerprintBytes + 1} {
		f, err := os.Create(p) // #nosec G304 -- test file in a temp folder
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	if got := touchFingerprint(ctx, over); got != fpUnknown {
		t.Errorf("a file over the cap = %q, want unknown", got)
	}
	if got := touchFingerprint(ctx, atCap); !strings.HasPrefix(got, "f:") {
		t.Errorf("a file at the cap = %q, want a hash", got)
	}

	// A read that fails: an unreadable file (not as root, which reads anything) and a
	// context that is already done.
	if os.Geteuid() != 0 {
		locked := write("locked", "x", 0o644)
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o600) })
		if got := touchFingerprint(ctx, locked); got != fpUnknown {
			t.Errorf("an unreadable file = %q, want unknown", got)
		}
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if got := touchFingerprint(done, plain); got != fpUnknown {
		t.Errorf("a read under a done context = %q, want unknown", got)
	}
}

// TestTouchSetBeginStates: entry point TouchSet.Begin on a repository. What git says
// about a path before the first patch: a tracked unmodified file and an absent one
// (also in a folder that does not exist) are clean; a modified tracked file, an
// untracked one and one staged as new are dirty. Control: the clean ones in the same
// call as the dirty ones come out clean.
func TestTouchSetBeginStates(t *testing.T) {
	root, ws := newRepo(t)
	writeRel(t, root, "mod.txt", "base\n")
	gitIn(t, root, "add", "mod.txt")
	gitIn(t, root, "commit", "-q", "-m", "add mod")
	writeRel(t, root, "mod.txt", "changed\n") // tracked, modified
	writeRel(t, root, "untracked.txt", "u\n") // untracked
	writeRel(t, root, "staged.txt", "s\n")    // staged as new
	gitIn(t, root, "add", "staged.txt")

	set := NewTouchSet()
	beginApply(t, set, ws, "a.txt", "mod.txt", "untracked.txt", "staged.txt", "absent.txt", "d/new.txt")
	want := map[string]baseState{
		"a.txt":         baseClean,
		"absent.txt":    baseClean,
		"d/new.txt":     baseClean,
		"mod.txt":       baseDirty,
		"untracked.txt": baseDirty,
		"staged.txt":    baseDirty,
	}
	for path, state := range want {
		if got := entryOf(t, set, path).Before; got != state {
			t.Errorf("Before of %s = %v, want %v", path, got, state)
		}
	}
}

// TestTouchSetBeginRunsNoCode: entry point TouchSet.Begin (design 2.4 step 1, test 22's
// Begin row). With a filter configured, and a .gitattributes that routes the files to
// it, every new path is unknown, no status call is recorded and the marker does not
// exist. Controls: (i) a plain `git status` in the same repository does write the
// marker, so the filter is armed; (ii) the same attributes naming a filter with no
// configuration give clean and a status call.
func TestTouchSetBeginRunsNoCode(t *testing.T) {
	root, ws := newRepo(t)
	script, marker := markerScript(t, "cat")
	armFilter(t, root, script)
	gitIn(t, root, "status", "--porcelain")
	if !ranAndReset(t, marker) {
		t.Fatalf("control: a plain git status did not run the clean filter, so it is not armed")
	}

	var log callLog
	set := newTouchSetForTest(log.seam())
	beginApply(t, set, ws, "a.txt", "b.txt")
	for _, p := range []string{"a.txt", "b.txt"} {
		if got := entryOf(t, set, p).Before; got != baseUnknown {
			t.Errorf("Before of %s = %v with a filter configured, want unknown", p, got)
		}
	}
	if has(log.subs(), "status") {
		t.Errorf("a status call was made with a filter configured: %v", log.subs())
	}
	if exists(marker) {
		t.Errorf("the filter ran: the marker exists")
	}

	root2, ws2 := newRepo(t)
	writeRel(t, root2, ".gitattributes", "*.txt filter=y\n")
	var log2 callLog
	set2 := newTouchSetForTest(log2.seam())
	beginApply(t, set2, ws2, "a.txt")
	if got := entryOf(t, set2, "a.txt").Before; got != baseClean || !has(log2.subs(), "status") {
		t.Errorf("control: an unconfigured filter name: Before = %v, calls = %v, want clean and a status call", got, log2.subs())
	}
}

// TestTouchSetBeginBelowTopLevel: entry point TouchSet.Begin (S-e). A workspace
// that is a subfolder of the repository marks every path unknown, and the calls
// stop after rev-parse: no ls-files and no status. Control: the repository's top
// level gives clean, with a status call.
func TestTouchSetBeginBelowTopLevel(t *testing.T) {
	root, ws := newRepo(t)
	writeRel(t, root, "sub/f.txt", "f\n")
	gitIn(t, root, "add", "sub/f.txt")
	gitIn(t, root, "commit", "-q", "-m", "sub")
	subWS, err := workspace.Detect(filepath.Join(root, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	if !subWS.IsGit {
		t.Fatalf("the subfolder is not detected as a git workspace, so the test would not reach rev-parse")
	}

	var log callLog
	set := newTouchSetForTest(log.seam())
	beginApply(t, set, subWS, "f.txt", "g/new.txt")
	for _, p := range []string{"f.txt", "g/new.txt"} {
		if got := entryOf(t, set, p).Before; got != baseUnknown {
			t.Errorf("Before of %s below the top level = %v, want unknown", p, got)
		}
	}
	if subs := log.subs(); has(subs, "status") || has(subs, "ls-files") {
		t.Errorf("calls below the top level = %v, want none of status or ls-files", subs)
	}

	var topLog callLog
	top := newTouchSetForTest(topLog.seam())
	beginApply(t, top, ws, "sub/f.txt")
	if got := entryOf(t, top, "sub/f.txt").Before; got != baseClean || !has(topLog.subs(), "status") {
		t.Errorf("control: at the top level Before = %v, calls = %v, want clean and a status call", got, topLog.subs())
	}
}

// TestTouchSetBeginSubmodule: entry point TouchSet.Begin (W-1, design 2.4 step 3). A
// path below a gitlink is unknown and no status call is made for it, so a filter in
// the submodule's own configuration, assigned by its own .gitattributes, never runs;
// every status call carries --ignore-submodules=all. Controls: (i) a plain
// `git status` inside the submodule does write the marker, so that filter is armed;
// (ii) a top-level path in the same Begin is clean and does get a status call.
func TestTouchSetBeginSubmodule(t *testing.T) {
	root, ws := newRepo(t)
	src := t.TempDir()
	gitIn(t, src, "init", "-q")
	gitIn(t, src, "config", "user.name", "Test User")
	gitIn(t, src, "config", "user.email", "test@example.invalid")
	gitIn(t, src, "config", "commit.gpgsign", "false")
	writeRel(t, src, "f.txt", "sub\n")
	gitIn(t, src, "add", "-A")
	gitIn(t, src, "commit", "-q", "-m", "sub init")
	gitIn(t, root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", src, "sub")
	gitIn(t, root, "commit", "-q", "-m", "add the submodule")

	script, marker := markerScript(t, "cat")
	subDir := filepath.Join(root, "sub")
	gitIn(t, subDir, "config", "filter.x.clean", script)
	writeRel(t, root, "sub/.gitattributes", "*.txt filter=x\n")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(subDir, "f.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	gitIn(t, subDir, "status", "--porcelain")
	if !ranAndReset(t, marker) {
		t.Fatalf("control: a plain git status inside the submodule did not run its filter, so it is not armed")
	}

	var log callLog
	set := newTouchSetForTest(log.seam())
	beginApply(t, set, ws, "sub/f.txt", "sub/deeper/new.txt", "top.txt")
	for _, p := range []string{"sub/f.txt", "sub/deeper/new.txt"} {
		if got := entryOf(t, set, p).Before; got != baseUnknown {
			t.Errorf("Before of %s below a gitlink = %v, want unknown", p, got)
		}
	}
	if got := entryOf(t, set, "top.txt").Before; got != baseClean {
		t.Errorf("control: Before of top.txt = %v, want clean", got)
	}
	statuses := 0
	for _, c := range log.all() {
		if subOf(c.Args) != "status" {
			continue
		}
		statuses++
		if !has(c.Args, "--ignore-submodules=all") {
			t.Errorf("a status call lacks --ignore-submodules=all")
		}
		for _, a := range c.Args {
			if strings.HasPrefix(a, "sub/") {
				t.Errorf("a status call was made for a path below the gitlink")
			}
		}
	}
	if statuses != 1 {
		t.Errorf("%d status calls, want 1 (for top.txt only)", statuses)
	}
	if exists(marker) {
		t.Errorf("the submodule's filter ran: the marker exists")
	}
}

// TestTouchSetBeginBudgets: entry point TouchSet.Begin (design 2.2). An ls-files
// listing that hits the cap (the output seam stands in for 8 MiB) marks every path
// unknown and no status call follows; a status call that runs past a shortened budget
// (the begin-status step delays it) marks its paths unknown; more than 200 paths run
// no git call at all; a workspace that is not a repository runs none. Controls: with
// no seam output and no delay the same patch is clean, with a status call.
func TestTouchSetBeginBudgets(t *testing.T) {
	root, ws := newRepo(t)
	_ = root

	t.Run("ls-files cap", func(t *testing.T) {
		var log callLog
		seam := log.seam()
		seam.output = func(sub, out string) string {
			if sub == "ls-files" {
				return strings.Repeat("x", commitOutCap+1)
			}
			return out
		}
		set := newTouchSetForTest(seam)
		beginApply(t, set, ws, "d/x.txt", "top.txt")
		for _, p := range []string{"d/x.txt", "top.txt"} {
			if got := entryOf(t, set, p).Before; got != baseUnknown {
				t.Errorf("Before of %s after a capped listing = %v, want unknown", p, got)
			}
		}
		if has(log.subs(), "status") {
			t.Errorf("a status call followed a capped listing")
		}
		plain := newTouchSetForTest(nil)
		beginApply(t, plain, ws, "d/x.txt", "top.txt")
		if got := entryOf(t, plain, "d/x.txt").Before; got != baseClean {
			t.Errorf("control: Before without the cap = %v, want clean", got)
		}
	})

	t.Run("status past the budget", func(t *testing.T) {
		var log callLog
		seam := log.seam()
		seam.beginCallLimit = 150 * time.Millisecond
		seam.step = func(name string) error {
			if name == "begin-status" {
				time.Sleep(600 * time.Millisecond)
			}
			return nil
		}
		set := newTouchSetForTest(seam)
		beginApply(t, set, ws, "top.txt")
		if got := entryOf(t, set, "top.txt").Before; got != baseUnknown {
			t.Errorf("Before after a status that ran out of time = %v, want unknown", got)
		}
		// The control's budget is generous: three git calls each get it, and a slow
		// git start under -race or a loaded runner must not turn clean into unknown.
		// The failing half above keeps its delay (600 ms) four times past its short
		// budget (150 ms), so it fails on a loaded machine too.
		fast := &commitSeam{beginCallLimit: 2 * time.Second}
		set2 := newTouchSetForTest(fast)
		beginApply(t, set2, ws, "top.txt")
		if got := entryOf(t, set2, "top.txt").Before; got != baseClean {
			t.Errorf("control: Before with the same budget and no delay = %v, want clean", got)
		}
	})

	t.Run("a step that fails", func(t *testing.T) {
		seam := &commitSeam{step: func(name string) error {
			if name == "begin-status" {
				return context.Canceled
			}
			return nil
		}}
		set := newTouchSetForTest(seam)
		beginApply(t, set, ws, "top.txt")
		if got := entryOf(t, set, "top.txt").Before; got != baseUnknown {
			t.Errorf("Before after a failed step = %v, want unknown", got)
		}
	})

	t.Run("too many paths", func(t *testing.T) {
		var log callLog
		set := newTouchSetForTest(log.seam())
		names := make([]string, touchMaxPathspecs+1)
		for i := range names {
			names[i] = "many/f" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".txt"
		}
		beginApply(t, set, ws, names...)
		if n := len(log.all()); n != 0 {
			t.Errorf("%d git calls for %d paths, want none", n, len(names))
		}
		if got := entryOf(t, set, names[0]).Before; got != baseUnknown {
			t.Errorf("Before with too many paths = %v, want unknown", got)
		}
	})

	t.Run("not a repository", func(t *testing.T) {
		var log callLog
		set := newTouchSetForTest(log.seam())
		beginApply(t, set, newTestWorkspace(t), "x.txt")
		if n := len(log.all()); n != 0 {
			t.Errorf("%d git calls in a folder that is not a repository, want none", n)
		}
		if got := entryOf(t, set, "x.txt").Before; got != baseUnknown {
			t.Errorf("Before outside a repository = %v, want unknown", got)
		}
	})
}

// TestTouchSetBeginFlagsAndEnv: entry point TouchSet.Begin (the Begin half of design
// test 19). Every call Begin makes (the configuration read, rev-parse, ls-files and
// status) carries the flag list of design 3.1 and an environment equal to
// workspace.GitCallEnv; the status call carries --ignore-submodules=all and the
// paths after a "--". A path that is a glob is read literally: with a bystander
// modified, a patch path "*.txt" is clean, and with --literal-pathspecs taken out
// through the argv seam the bystander's entry shows and the path is unknown (the
// control that the flag is what makes the difference).
func TestTouchSetBeginFlagsAndEnv(t *testing.T) {
	root, ws := newRepo(t)
	writeRel(t, root, "bystander.txt", "base\n")
	gitIn(t, root, "add", "bystander.txt")
	gitIn(t, root, "commit", "-q", "-m", "bystander")
	writeRel(t, root, "bystander.txt", "modified by the user\n")

	var log callLog
	set := newTouchSetForTest(log.seam())
	beginApply(t, set, ws, "d/*.txt")
	if got := entryOf(t, set, "d/*.txt").Before; got != baseClean {
		t.Errorf("Before of a glob path = %v, want clean (read literally)", got)
	}
	if got, want := strings.Join(log.subs(), ","), "config,rev-parse,ls-files,status"; got != want {
		t.Errorf("Begin's calls = %s, want %s", got, want)
	}
	flags := commitFlags()
	for _, c := range log.all() {
		if len(c.Args) < len(flags) || strings.Join(c.Args[:len(flags)], "\x00") != strings.Join(flags, "\x00") {
			t.Errorf("a %s call does not start with the flag list of design 3.1", subOf(c.Args))
		}
		assertGitCallEnv(t, c.Env)
	}
	last := log.all()[3]
	if !has(last.Args, "--ignore-submodules=all") || last.Args[len(last.Args)-2] != "--" || last.Args[len(last.Args)-1] != "d/*.txt" {
		t.Errorf("the status call is not --ignore-submodules=all ... -- <path>")
	}

	// Control: without --literal-pathspecs the glob reaches the bystander.
	seam := &commitSeam{argv: func(sub string, args []string) []string {
		out := args[:0:0]
		for _, a := range args {
			if a != "--literal-pathspecs" {
				out = append(out, a)
			}
		}
		return out
	}}
	broken := newTouchSetForTest(seam)
	beginApply(t, broken, ws, "*.txt")
	if got := entryOf(t, broken, "*.txt").Before; got == baseClean {
		t.Errorf("control: with --literal-pathspecs removed the glob path still read as clean, so the flag is not what protects it")
	}
	literal := newTouchSetForTest(nil)
	beginApply(t, literal, ws, "*.txt")
	if got := entryOf(t, literal, "*.txt").Before; got != baseClean {
		t.Errorf("Before of a glob path with the flag = %v, want clean", got)
	}
}

// TestTouchSetBeginPoisonedEnv: entry point TouchSet.Begin (the Begin half of design
// test 19). A parent environment that sets a clean filter through GIT_CONFIG_PARAMETERS
// (and, on a git that reads them, GIT_CONFIG_COUNT with its key and value), points
// GIT_EXEC_PATH at an empty folder and GIT_TRACE at a file: Begin's calls neither run
// the filter, write the trace, nor fail. Controls: a plain `git status` under the same
// environment writes the marker and the trace, so each variable is armed.
func TestTouchSetBeginPoisonedEnv(t *testing.T) {
	cases := []struct {
		name  string
		gate  func(*testing.T)
		setup func(t *testing.T, script string)
	}{
		{"GIT_CONFIG_PARAMETERS", func(*testing.T) {}, func(t *testing.T, script string) {
			t.Setenv("GIT_CONFIG_PARAMETERS", "'filter.x.clean="+script+"'")
		}},
		{"GIT_CONFIG_COUNT", func(t *testing.T) {
			requireGitAtLeast(t, "2.31", "reads GIT_CONFIG_COUNT, GIT_CONFIG_KEY_<n> and GIT_CONFIG_VALUE_<n>")
		}, func(t *testing.T, script string) {
			t.Setenv("GIT_CONFIG_COUNT", "1")
			t.Setenv("GIT_CONFIG_KEY_0", "filter.x.clean")
			t.Setenv("GIT_CONFIG_VALUE_0", script)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.gate(t)
			root, ws := newRepo(t)
			script, marker := markerScript(t, "cat")
			// Attributes route the file to filter x; the filter itself is defined only
			// through the poisoned environment, never in the repository.
			writeRel(t, root, ".gitattributes", "*.txt filter=x\n")
			old := time.Now().Add(-2 * time.Hour)
			if err := os.Chtimes(filepath.Join(root, "a.txt"), old, old); err != nil {
				t.Fatal(err)
			}
			trace := filepath.Join(t.TempDir(), "trace")
			t.Setenv("GIT_TRACE", trace)
			t.Setenv("GIT_EXEC_PATH", t.TempDir())
			t.Setenv("GIT_AUTHOR_NAME", "intruder")
			c.setup(t, script)

			// Control: a plain git call under this environment is poisoned. The output is
			// not printed: with a trace variable set it could hold anything.
			cmd := exec.Command("git", "-C", root, "status", "--porcelain") // #nosec G204 -- literal binary, constant arguments
			cmd.Env = gitEnv()
			if err := cmd.Run(); err != nil {
				t.Fatalf("control: git status under the poisoned environment failed: %v", err)
			}
			if !ranAndReset(t, marker) {
				t.Fatalf("control: a plain git status under %s did not run the filter, so the variable is not armed here", c.name)
			}
			if info, err := os.Stat(trace); err != nil || info.Size() == 0 {
				t.Fatalf("control: a plain git status did not write the GIT_TRACE file, so it is not armed")
			}
			if err := os.Remove(trace); err != nil {
				t.Fatal(err)
			}

			set := NewTouchSet()
			beginApply(t, set, ws, "a.txt")
			if got := entryOf(t, set, "a.txt").Before; got != baseClean {
				t.Errorf("Before under the poisoned environment = %v, want clean (Begin's calls ran and are unaffected)", got)
			}
			if exists(marker) {
				t.Errorf("a poisoned %s ran the filter through Begin", c.name)
			}
			if exists(trace) {
				t.Errorf("GIT_TRACE reached Begin's git: the trace file was written")
			}
		})
	}
}

// TestTouchSetRenames: entry point TouchSet.Begin and Applied for renames (design
// 2.4, review 5a-p W-p1 and its inheritance rule). (a) A pure rename whose source is
// edited between Begin and the move: the target is left out, changed while the patch
// was applied. (b) The target of a rename inherits a source that was dirty before the
// patch, or left out between two patches, for a pure rename and for one with edits.
// Controls: the same renames with no edit and a clean source leave the target with no
// Left; and the source entry itself shows its own state.
func TestTouchSetRenames(t *testing.T) {
	ctx := context.Background()

	t.Run("pure rename, source edited in the window", func(t *testing.T) {
		root, ws := newRepo(t)
		set := NewTouchSet()
		pt := set.Begin(ctx, ws, []patchChange{renameChange("a.txt", "moved.txt", false)})
		writeRel(t, root, "a.txt", "edited in the window\n") // after Begin, before the move
		if err := os.Rename(filepath.Join(root, "a.txt"), filepath.Join(root, "moved.txt")); err != nil {
			t.Fatal(err)
		}
		pt.Applied(ctx)
		if got := entryOf(t, set, "moved.txt").Left; got != leftWhileApplied {
			t.Errorf("Left of the target = %q, want %q", got, leftWhileApplied)
		}
	})

	t.Run("pure rename, no edit", func(t *testing.T) {
		root, ws := newRepo(t)
		set := NewTouchSet()
		pt := set.Begin(ctx, ws, []patchChange{renameChange("a.txt", "moved.txt", false)})
		if err := os.Rename(filepath.Join(root, "a.txt"), filepath.Join(root, "moved.txt")); err != nil {
			t.Fatal(err)
		}
		pt.Applied(ctx)
		moved := entryOf(t, set, "moved.txt")
		if moved.Left != "" || moved.Before != baseClean || !strings.HasPrefix(moved.After, "f:") {
			t.Errorf("the target of a clean pure rename: Left %q, Before %v, After %q", moved.Left, moved.Before, moved.After)
		}
		src := entryOf(t, set, "a.txt")
		if src.After != fpAbsent || src.Left != "" {
			t.Errorf("the source after the move: After %q, Left %q, want absent and no Left", src.After, src.Left)
		}
	})

	for _, withEdit := range []bool{false, true} {
		kind := "pure rename"
		if withEdit {
			kind = "rename with edits"
		}
		move := func(t *testing.T, root string, pt *PendingTouch) {
			t.Helper()
			if err := os.Rename(filepath.Join(root, "a.txt"), filepath.Join(root, "moved.txt")); err != nil {
				t.Fatal(err)
			}
			if withEdit {
				writeRel(t, root, "moved.txt", "patched\n")
			}
			pt.Applied(ctx)
		}

		t.Run(kind+", source dirty before the patch", func(t *testing.T) {
			root, ws := newRepo(t)
			writeRel(t, root, "a.txt", "the user's uncommitted change\n")
			set := NewTouchSet()
			pt := set.Begin(ctx, ws, []patchChange{renameChange("a.txt", "moved.txt", withEdit)})
			move(t, root, pt)
			if got := entryOf(t, set, "a.txt").Before; got != baseDirty {
				t.Fatalf("Before of the source = %v, want dirty", got)
			}
			if got := entryOf(t, set, "moved.txt").Left; !strings.HasPrefix(got, "renamed from a.txt") {
				t.Errorf("Left of the target = %q, want it to start with \"renamed from a.txt\"", got)
			}
		})

		t.Run(kind+", source left out between two patches", func(t *testing.T) {
			root, ws := newRepo(t)
			set := NewTouchSet()
			pt1 := set.Begin(ctx, ws, modifies("a.txt"))
			writeRel(t, root, "a.txt", "patch one\n")
			pt1.Applied(ctx)
			writeRel(t, root, "a.txt", "patch one, then the user\n")
			pt2 := set.Begin(ctx, ws, []patchChange{renameChange("a.txt", "moved.txt", withEdit)})
			if got := entryOf(t, set, "a.txt").Left; got != leftBetweenPatches {
				t.Fatalf("Left of the source = %q, want %q", got, leftBetweenPatches)
			}
			move(t, root, pt2)
			if got := entryOf(t, set, "moved.txt").Left; !strings.HasPrefix(got, "renamed from a.txt") {
				t.Errorf("Left of the target = %q, want it to start with \"renamed from a.txt\"", got)
			}
		})

		t.Run(kind+", clean source", func(t *testing.T) {
			root, ws := newRepo(t)
			set := NewTouchSet()
			pt := set.Begin(ctx, ws, []patchChange{renameChange("a.txt", "moved.txt", withEdit)})
			move(t, root, pt)
			if got := entryOf(t, set, "moved.txt").Left; got != "" {
				t.Errorf("control: Left of the target of a clean %s = %q, want none", kind, got)
			}
		})
	}
}

// TestApplyPatchTouches: entry point ApplyPatch.Invoke with a TouchSet (design 2.2).
// A patch that applies is recorded; a denied one, one that cannot be staged, one that
// Commit refuses, and one cancelled while Begin ran record nothing, and the
// cancelled one writes nothing. Begin runs after the approval and before the
// checkpoint, and Applied after Commit and before the checkpoint seals. A status call
// that runs out of its budget leaves the path unknown and the patch still applies.
// Control: the success case records. (An ApplyPatch with no Touches is the case of
// every existing apply_patch test, which pass unchanged.)
func TestApplyPatchTouches(t *testing.T) {
	const diff = "--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-one\n+two\n"

	t.Run("applied is recorded", func(t *testing.T) {
		root, ws := newRepo(t)
		set := NewTouchSet()
		tl := &ApplyPatch{WS: ws, Approver: allowApprover{}, Touches: set}
		if res := invoke(context.Background(), tl, diff); !res.OK {
			t.Fatalf("result = %+v", res)
		}
		e := entryOf(t, set, "a.txt")
		if e.Before != baseClean || !strings.HasPrefix(e.After, "f:") {
			t.Errorf("entry = Before %v, After %q", e.Before, e.After)
		}
		if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "two\n" {
			t.Errorf("a.txt = %q, want the patch applied", got)
		}
	})

	t.Run("denied, unstageable and refused patches record nothing", func(t *testing.T) {
		root, ws := newRepo(t)
		var log callLog
		set := newTouchSetForTest(log.seam())

		denied := &ApplyPatch{WS: ws, Approver: denyApprover{}, Touches: set}
		if res := invoke(context.Background(), denied, diff); res.OK {
			t.Fatal("a denied patch applied")
		}
		tl := &ApplyPatch{WS: ws, Approver: allowApprover{}, Touches: set}
		conflict := "--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-not the content\n+two\n"
		if res := invoke(context.Background(), tl, conflict); res.OK {
			t.Fatal("a conflicting patch applied")
		}
		if n := len(log.all()); n != 0 || len(set.snapshot()) != 0 {
			t.Errorf("after a denied and an unstageable patch: %d git calls, %d entries, want none", n, len(set.snapshot()))
		}

		// Commit refuses: the file changes after Begin and before Commit.
		f := &fakeCheckpointer{path: filepath.Join(root, "a.txt")}
		f.beginHook = func() { writeRel(t, root, "a.txt", "changed behind the patch\n") }
		refused := &ApplyPatch{WS: ws, Approver: allowApprover{}, Touches: set, Checkpoints: f}
		if res := invoke(context.Background(), refused, diff); res.OK {
			t.Fatal("a patch applied over a file that changed")
		}
		if hasEntry(set, "a.txt") {
			t.Errorf("a patch that Commit refused recorded an entry")
		}
		if n := len(log.all()); n == 0 {
			t.Errorf("control: Begin made no git call for the patch that reached Commit")
		}
	})

	t.Run("cancelled while Begin runs writes nothing", func(t *testing.T) {
		root, ws := newRepo(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		seam := &commitSeam{step: func(name string) error {
			if name == "begin-status" {
				cancel()
			}
			return nil
		}}
		set := newTouchSetForTest(seam)
		tl := &ApplyPatch{WS: ws, Approver: allowApprover{}, Touches: set}
		res := invoke(ctx, tl, diff)
		if res.OK || res.Error == nil || res.Error.Kind != KindCancelled {
			t.Fatalf("result = %+v, want a cancelled failure", res)
		}
		if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "one\n" {
			t.Errorf("a.txt = %q, want it untouched", got)
		}
		if hasEntry(set, "a.txt") {
			t.Errorf("a cancelled patch recorded an entry")
		}
	})

	t.Run("Begin before the checkpoint, Applied before it seals", func(t *testing.T) {
		_, ws := newRepo(t)
		var log callLog
		set := newTouchSetForTest(log.seam())
		cp := &orderCheckpointer{set: set, log: &log}
		tl := &ApplyPatch{WS: ws, Approver: allowApprover{}, Touches: set, Checkpoints: cp}
		if res := invoke(context.Background(), tl, diff); !res.OK {
			t.Fatalf("result = %+v", res)
		}
		if cp.callsAtBegin == 0 || cp.entriesAtBegin != 0 {
			t.Errorf("at the checkpoint's Begin: %d git calls and %d entries, want Begin's calls made and no entry yet", cp.callsAtBegin, cp.entriesAtBegin)
		}
		if cp.entriesAtApplied != 1 {
			t.Errorf("at the checkpoint's Applied the set held %d entries, want the patch recorded", cp.entriesAtApplied)
		}
	})

	t.Run("a status that runs out of time leaves the path unknown and the patch applies", func(t *testing.T) {
		root, ws := newRepo(t)
		seam := &commitSeam{
			beginCallLimit: 150 * time.Millisecond,
			step: func(name string) error {
				if name == "begin-status" {
					time.Sleep(600 * time.Millisecond)
				}
				return nil
			},
		}
		set := newTouchSetForTest(seam)
		tl := &ApplyPatch{WS: ws, Approver: allowApprover{}, Touches: set}
		if res := invoke(context.Background(), tl, diff); !res.OK {
			t.Fatalf("result = %+v", res)
		}
		if got := entryOf(t, set, "a.txt").Before; got != baseUnknown {
			t.Errorf("Before = %v, want unknown", got)
		}
		if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "two\n" {
			t.Errorf("a.txt = %q, want the patch applied", got)
		}
	})
}

// TestApplyPatchPureRenameEditedInTheGap: entry point ApplyPatch.Invoke (review 5a-p
// W-p1, end to end). A pure rename of a source above 8 MiB, which the patch's own
// check judges by size, mode, mtime and inode alone: the checkpointer stand-in edits
// one byte in place and restores the mtime, so Commit does not see it and moves the
// edited file to the new path. Applied sees the target differ from the source as
// Begin fingerprinted it, and leaves the target out. Control: the same rename with no
// edit leaves the target with no Left.
func TestApplyPatchPureRenameEditedInTheGap(t *testing.T) {
	const diff = "diff --git a/big.dat b/moved.dat\nsimilarity index 100%\nrename from big.dat\nrename to moved.dat\n"
	big := strings.Repeat("x", 9<<20)

	run := func(t *testing.T, edit bool) *TouchSet {
		root, ws := newRepo(t)
		writeRel(t, root, "big.dat", big)
		gitIn(t, root, "add", "big.dat")
		gitIn(t, root, "commit", "-q", "-m", "big")
		path := filepath.Join(root, "big.dat")
		f := &fakeCheckpointer{path: filepath.Join(root, "a.txt")}
		if edit {
			f.beginHook = func() {
				info, err := os.Stat(path)
				if err != nil {
					t.Error(err)
					return
				}
				h, err := os.OpenFile(path, os.O_WRONLY, 0) // #nosec G304 -- test file in a temp folder
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := h.WriteAt([]byte("Y"), 0); err != nil {
					t.Error(err)
				}
				_ = h.Close()
				if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
					t.Error(err)
				}
			}
		}
		set := NewTouchSet()
		tl := &ApplyPatch{WS: ws, Approver: allowApprover{}, Touches: set, Checkpoints: f}
		if res := invoke(context.Background(), tl, diff); !res.OK {
			t.Fatalf("the rename did not apply: %+v", res)
		}
		if _, err := os.Stat(filepath.Join(root, "moved.dat")); err != nil {
			t.Fatalf("the target does not exist: %v", err)
		}
		return set
	}

	edited := run(t, true)
	if got := entryOf(t, edited, "moved.dat").Left; got != leftWhileApplied {
		t.Errorf("Left of the target of an edited pure rename = %q, want %q", got, leftWhileApplied)
	}
	clean := run(t, false)
	if got := entryOf(t, clean, "moved.dat").Left; got != "" {
		t.Errorf("control: Left of the target of an unedited pure rename = %q, want none", got)
	}
}

// patchChange is patch.FileChange, so the rename tables above read short.
type patchChange = patch.FileChange

// denyApprover refuses every request.
type denyApprover struct{}

func (denyApprover) Request(context.Context, ApprovalRequest) policy.Decision {
	return policy.DecisionDeny
}
func (denyApprover) Resolve(int64, policy.Decision) {}
func (denyApprover) Refused(string, string)         {}

// orderCheckpointer records, at its Begin and its Applied, how many git calls Begin
// had made and how many entries the set held, to pin where the set's calls sit.
type orderCheckpointer struct {
	set                          *TouchSet
	log                          *callLog
	callsAtBegin, entriesAtBegin int
	entriesAtApplied             int
}

// Begin implements Checkpointer.
func (o *orderCheckpointer) Begin(_ context.Context, _ []patch.FileChange) (PatchCheckpoint, error) {
	o.callsAtBegin = len(o.log.all())
	o.entriesAtBegin = len(o.set.snapshot())
	return orderOpen{o}, nil
}

// orderOpen is the open checkpoint of an orderCheckpointer.
type orderOpen struct{ o *orderCheckpointer }

// Applied implements PatchCheckpoint.
func (p orderOpen) Applied(context.Context) string {
	p.o.entriesAtApplied = len(p.o.set.snapshot())
	return ""
}

// Failed implements PatchCheckpoint.
func (orderOpen) Failed(context.Context, error) string { return "" }
