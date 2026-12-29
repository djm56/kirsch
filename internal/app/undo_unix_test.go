//go:build unix

package app

import (
	"os"
	"strings"
	"testing"
)

// TestUndoRefusesReplacedBySymlink: entry point App.UndoPlan. A file the patch
// left, then replaced by a symlink to a file with the same content, is a change:
// the plan reads the entry itself, never what it points to, and nothing is
// written through the link.
func TestUndoRefusesReplacedBySymlink(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"a.txt": "a\n", "target.txt": "A\n"})
	e.mustApply(modifyDiff("a.txt", "a\n", "A\n"))
	if err := os.Remove(e.path("a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.txt", e.path("a.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	before := treeSnapshot(t, e)
	// The workspace's path check refuses a path that is a link before the
	// comparison of content is reached; either refusal is right.
	got := undoRefused(t, e.a, "a.txt")
	if !strings.Contains(got, "no longer resolves") && !strings.Contains(got, "changed after the patch") {
		t.Errorf("refusal %q", got)
	}
	sameTree(t, "after the refusal", before, treeSnapshot(t, e))
	if e.read("target.txt") != "A\n" {
		t.Error("the link target was written")
	}
}

// TestUndoRefusesParentBecameSymlink: entry point App.UndoPlan. A folder of a
// patched file that was replaced by a symlink to another folder is refused, and
// nothing is written through it.
func TestUndoRefusesParentBecameSymlink(t *testing.T) {
	e := newCPEnv(t, false, map[string]string{"sub/a.txt": "a\n"})
	e.mustApply(modifyDiff("sub/a.txt", "a\n", "A\n"))
	if err := os.Rename(e.path("sub"), e.path("moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("moved", e.path("sub")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	before := treeSnapshot(t, e)
	got := undoRefused(t, e.a, "sub/a.txt")
	if !strings.Contains(got, "no longer resolves") && !strings.Contains(got, "changed after the patch") {
		t.Errorf("refusal %q", got)
	}
	sameTree(t, "after the refusal", before, treeSnapshot(t, e))
}
