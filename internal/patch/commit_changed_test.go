package patch

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// appendLine is a modify change that adds a line "d" after "a\nb\nc\n".
func appendLine(path string) FileChange {
	return FileChange{Op: OpModify, Path: path, Hunks: []Hunk{{
		OldStart: 1, OldLines: 3, NewStart: 1, NewLines: 4,
		Lines: []HunkLine{
			{Prefix: ' ', Content: "a"},
			{Prefix: ' ', Content: "b"},
			{Prefix: ' ', Content: "c"},
			{Prefix: '+', Content: "d"},
		},
	}}}
}

// mustWrite writes content to path or fails the test.
func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// mustRead returns the content of path or fails the test.
func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// requireRefused checks that Commit returned an ErrTargetChanged error that names
// every path in want, and that the directory holds exactly the files in keep (so
// no temp or backup file is left).
func requireRefused(t *testing.T, err error, dir string, want []string, keep ...string) {
	t.Helper()
	applyErr, ok := err.(*ApplyError)
	if !ok || applyErr.Kind != ErrTargetChanged {
		t.Fatalf("Commit error = %v, want an ApplyError of kind %s", err, ErrTargetChanged)
	}
	for _, p := range want {
		if !strings.Contains(applyErr.Message, p) {
			t.Errorf("message %q does not name %s", applyErr.Message, p)
		}
	}
	if !strings.Contains(applyErr.Message, "changed since the patch was prepared") ||
		!strings.Contains(applyErr.Message, "nothing was applied") {
		t.Errorf("message %q does not say the file changed and nothing was applied", applyErr.Message)
	}
	entries, rerr := os.ReadDir(dir)
	if rerr != nil {
		t.Fatal(rerr)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	wantNames := append([]string(nil), keep...)
	sort.Strings(names)
	sort.Strings(wantNames)
	if !slices.Equal(names, wantNames) {
		t.Errorf("directory holds %v, want only %v (a temp file was left)", names, wantNames)
	}
}

// bigFile creates a sparse file one byte over maxHashedSnapshotBytes at path, so
// the test stays fast: no 8 MiB of data is written.
func bigFile(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxHashedSnapshotBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestSnapshotFileHashesUpToCap: entry point snapshotFile. A file at the cap is
// hashed, one byte over is not unless the patch reads it in full.
func TestSnapshotFileHashesUpToCap(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.bin")
	bigFile(t, p)
	if st := snapshotFile(p, false); st.hashed {
		t.Error("file over the cap was hashed, want size/mtime/identity only")
	}
	if st := snapshotFile(p, true); !st.hashed {
		t.Error("file read in full was not hashed")
	}
	if err := os.Truncate(p, maxHashedSnapshotBytes); err != nil {
		t.Fatal(err)
	}
	if st := snapshotFile(p, false); !st.hashed {
		t.Error("file at the cap was not hashed")
	}
}

// TestCommitLargeFileDeleteAndRename: entry points Stage and Commit. A file over
// the hash cap is judged by size, mtime and identity: an unchanged one still
// deletes and renames, one whose mtime or size changed is refused and kept.
func TestCommitLargeFileDeleteAndRename(t *testing.T) {
	ops := map[string]func(src, dst string) FileChange{
		"delete": func(src, _ string) FileChange { return FileChange{Op: OpDelete, Path: src} },
		"rename": func(src, dst string) FileChange { return FileChange{Op: OpRename, OldPath: src, Path: dst} },
	}
	touches := map[string]func(t *testing.T, p string){
		"mtime": func(t *testing.T, p string) {
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(p, later, later); err != nil {
				t.Fatal(err)
			}
		},
		"size": func(t *testing.T, p string) {
			if err := os.Truncate(p, maxHashedSnapshotBytes+2); err != nil {
				t.Fatal(err)
			}
		},
	}
	for opName, mk := range ops {
		t.Run(opName+" unchanged", func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "big.bin"), filepath.Join(dir, "moved.bin")
			bigFile(t, src)
			h, err := Stage([]FileChange{mk(src, dst)})
			if err != nil {
				t.Fatalf("Stage: %v", err)
			}
			if err := h.Commit(); err != nil {
				t.Fatalf("Commit: %v", err)
			}
			if _, err := os.Stat(src); err == nil {
				t.Error("source still exists")
			}
		})
		for touchName, touch := range touches {
			t.Run(opName+" "+touchName+" changed", func(t *testing.T) {
				dir := t.TempDir()
				src, dst := filepath.Join(dir, "big.bin"), filepath.Join(dir, "moved.bin")
				bigFile(t, src)
				h, err := Stage([]FileChange{mk(src, dst)})
				if err != nil {
					t.Fatalf("Stage: %v", err)
				}
				touch(t, src)
				requireRefused(t, h.Commit(), dir, []string{src}, "big.bin")
			})
		}
	}
}

// TestCommitRefusesEditedTarget: entry points Stage and Commit. A file edited
// between Stage and Commit is refused: the user's edit stays, no temp file is
// left, and the message names the file.
func TestCommitRefusesEditedTarget(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	mustWrite(t, p, "a\nb\nc\n")
	h, err := Stage([]FileChange{appendLine(p)})
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	mustWrite(t, p, "a\nb\nc\nuser edit\n")
	requireRefused(t, h.Commit(), dir, []string{p}, "f.txt")
	if got := mustRead(t, p); got != "a\nb\nc\nuser edit\n" {
		t.Errorf("file = %q, want the user's edit kept", got)
	}
}

// TestCommitRefusesSameSizeEdit: entry points Stage and Commit. An edit that
// keeps the file's size (and, here, restores its mode) is still caught, since the
// check compares content, not size.
func TestCommitRefusesSameSizeEdit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	mustWrite(t, p, "a\nb\nc\n")
	h, err := Stage([]FileChange{appendLine(p)})
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	mustWrite(t, p, "a\nX\nc\n")
	requireRefused(t, h.Commit(), dir, []string{p}, "f.txt")
	if got := mustRead(t, p); got != "a\nX\nc\n" {
		t.Errorf("file = %q, want the user's edit kept", got)
	}
}

// TestCommitRefusesFileCreatedWhereNoneWas: entry points Stage and Commit. A
// create whose target appeared after Stage is refused and the new file kept.
func TestCommitRefusesFileCreatedWhereNoneWas(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "new.txt")
	create := FileChange{Op: OpCreate, Path: p, Hunks: []Hunk{{
		OldStart: 0, OldLines: 0, NewStart: 1, NewLines: 1,
		Lines: []HunkLine{{Prefix: '+', Content: "from the patch"}},
	}}}
	h, err := Stage([]FileChange{create})
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	mustWrite(t, p, "from the user\n")
	requireRefused(t, h.Commit(), dir, []string{p}, "new.txt")
	if got := mustRead(t, p); got != "from the user\n" {
		t.Errorf("file = %q, want the user's file kept", got)
	}
}

// TestCommitRefusesChangedDeleteTarget: entry points Stage and Commit. A delete
// of a file the user edited, or already removed, is refused. Stage only stats a
// delete target, so this covers the content snapshot taken for it.
func TestCommitRefusesChangedDeleteTarget(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(t *testing.T, p string)
		want string // content left, "" for the file gone
	}{
		{"edited", func(t *testing.T, p string) { mustWrite(t, p, "edited\n") }, "edited\n"},
		{"removed", func(t *testing.T, p string) {
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "gone.txt")
			mustWrite(t, p, "a\nb\nc\n")
			h, err := Stage([]FileChange{{Op: OpDelete, Path: p}})
			if err != nil {
				t.Fatalf("Stage: %v", err)
			}
			tc.do(t, p)
			keep := []string{"gone.txt"}
			if tc.want == "" {
				keep = nil
			}
			requireRefused(t, h.Commit(), dir, []string{p}, keep...)
			if tc.want != "" {
				if got := mustRead(t, p); got != tc.want {
					t.Errorf("file = %q, want %q", got, tc.want)
				}
			}
		})
	}
}

// TestCommitRefusesChangedRenameSourceOrTarget: entry points Stage and Commit.
// A rename (pure, and with edits) is refused when its source was edited, and when
// a file appeared at its target, which Commit would otherwise move aside.
func TestCommitRefusesChangedRenameSourceOrTarget(t *testing.T) {
	edit := func(c FileChange) FileChange {
		c.Hunks = appendLine("").Hunks
		return c
	}
	for _, withEdits := range []bool{false, true} {
		for _, touch := range []string{"source", "target"} {
			name := touch + " pure"
			if withEdits {
				name = touch + " with edits"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				src, dst := filepath.Join(dir, "old.txt"), filepath.Join(dir, "new.txt")
				mustWrite(t, src, "a\nb\nc\n")
				change := FileChange{Op: OpRename, OldPath: src, Path: dst}
				if withEdits {
					change = edit(change)
				}
				h, err := Stage([]FileChange{change})
				if err != nil {
					t.Fatalf("Stage: %v", err)
				}
				changed := src
				if touch == "source" {
					mustWrite(t, src, "a\nb\nc\nuser edit\n")
				} else {
					changed = dst
					mustWrite(t, dst, "user file\n")
				}
				// The source always stays; the target stays only when the user made it.
				keep := []string{"old.txt"}
				if touch == "target" {
					keep = append(keep, "new.txt")
				}
				requireRefused(t, h.Commit(), dir, []string{changed}, keep...)
				if got := mustRead(t, src); touch == "source" && got != "a\nb\nc\nuser edit\n" {
					t.Errorf("source = %q, want the user's edit kept", got)
				}
				if touch == "target" {
					if got := mustRead(t, dst); got != "user file\n" {
						t.Errorf("target = %q, want the user's file kept", got)
					}
				} else if _, err := os.Stat(dst); err == nil {
					t.Error("the target exists, want nothing written")
				}
			})
		}
	}
}

// TestCommitRefusesWholePatchWhenOneFileChanged: entry points Stage and Commit.
// Of two files in one patch, one edited since Stage refuses both: the unedited
// one is not written either, and only the edited one is named.
func TestCommitRefusesWholePatchWhenOneFileChanged(t *testing.T) {
	dir := t.TempDir()
	one, two := filepath.Join(dir, "one.txt"), filepath.Join(dir, "two.txt")
	mustWrite(t, one, "a\nb\nc\n")
	mustWrite(t, two, "a\nb\nc\n")
	h, err := Stage([]FileChange{appendLine(one), appendLine(two)})
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	mustWrite(t, two, "a\nb\nc\nuser edit\n")
	err = h.Commit()
	requireRefused(t, err, dir, []string{two}, "one.txt", "two.txt")
	if strings.Contains(err.Error(), one) {
		t.Errorf("message %q names the unchanged %s", err, one)
	}
	if got := mustRead(t, one); got != "a\nb\nc\n" {
		t.Errorf("one.txt = %q, want it untouched", got)
	}
}

// TestCommitUnchangedTreeStillApplies: entry points Stage and Commit. The
// control: with nothing changed since Stage, a modify, a create, a delete and a
// rename all commit.
func TestCommitUnchangedTreeStillApplies(t *testing.T) {
	dir := t.TempDir()
	mod, del := filepath.Join(dir, "mod.txt"), filepath.Join(dir, "del.txt")
	src, dst := filepath.Join(dir, "src.txt"), filepath.Join(dir, "dst.txt")
	made := filepath.Join(dir, "made.txt")
	for _, p := range []string{mod, del, src} {
		mustWrite(t, p, "a\nb\nc\n")
	}
	h, err := Stage([]FileChange{
		appendLine(mod),
		{Op: OpDelete, Path: del},
		{Op: OpRename, OldPath: src, Path: dst},
		{Op: OpCreate, Path: made, Hunks: []Hunk{{
			NewStart: 1, NewLines: 1,
			Lines: []HunkLine{{Prefix: '+', Content: "new"}},
		}}},
	})
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if err := h.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if got := mustRead(t, mod); got != "a\nb\nc\nd\n" {
		t.Errorf("mod.txt = %q", got)
	}
	if _, err := os.Stat(del); err == nil {
		t.Error("del.txt still exists")
	}
	if got := mustRead(t, dst); got != "a\nb\nc\n" {
		t.Errorf("dst.txt = %q", got)
	}
	if got := mustRead(t, made); got != "new\n" {
		t.Errorf("made.txt = %q", got)
	}
}
