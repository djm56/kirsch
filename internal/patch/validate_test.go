package patch

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"
)

// sha256Hex returns the hex SHA-256 of data, the form Validation reports.
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// validateFixture writes files (relative name -> content) into a fresh folder,
// parses diff, and points every change's Path and OldPath into that folder, as
// apply_patch's workspace resolution does. It returns the folder and the changes.
func validateFixture(t *testing.T, files map[string]string, diff string) (string, []FileChange) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	changes, err := Parse([]byte(diff))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	for i := range changes {
		changes[i].Path = filepath.Join(dir, filepath.FromSlash(changes[i].Path))
		if changes[i].OldPath != "" {
			changes[i].OldPath = filepath.Join(dir, filepath.FromSlash(changes[i].OldPath))
		}
	}
	return dir, changes
}

// readTestdata returns a file of the repository's testdata folder as a string.
func readTestdata(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read testdata %s: %v", rel, err)
	}
	return string(data)
}

// agreementCase is one input run through both Validate and Stage.
type agreementCase struct {
	name  string
	files map[string]string
	diff  string
}

// divideFiles is the one-file tree most of the divide cases patch.
func divideFiles(content string) map[string]string {
	return map[string]string{"calc/divide_test.go": content}
}

// agreementCases are the inputs of the existing apply tests (the offset cases,
// the move cases, the line-ending cases, rename, create, delete) plus the refusals
// Stage makes, so a drift between Validate and Stage in any of them shows.
func agreementCases(t *testing.T) []agreementCase {
	t.Helper()
	crlfFixture := readTestdata(t, "repo-patch/crlf.txt")
	return []agreementCase{
		{"call 2: two hunks, the second early", divideFiles(divideBase), divideCall2},
		{"call 4: one hunk one line early", divideFiles(divideBase), divideCall4},
		{"call 5: one hunk three lines early", divideFiles(divideBase), divideCall5},
		{"call 6: two context lines", divideFiles(divideBase), divideCall6},
		{"insert at start of file", divideFiles(divideBase), divideDiffHeader + "@@ -0,0 +1,1 @@\n+// Code generated for tests.\n"},
		{"insert at end of file", divideFiles(divideBase), divideDiffHeader + "@@ -13,0 +14,20 @@\n" + divideAddedDiff},
		{"insert past end of file", divideFiles(divideBase), divideDiffHeader + "@@ -14,0 +14,20 @@\n" + divideAddedDiff},
		{"removes last line", divideFiles(divideBase), divideDiffHeader + "@@ -12,2 +12,1 @@\n \t}\n-}\n"},
		{"context mismatch", divideFiles(divideBase), divideDiffHeader + "@@ -5,2 +5,2 @@\n func TestDividX(t *testing.T) {\n-\tgot, err := Divide(9, 9)\n+\tgot, err := Divide(7, 7)\n"},
		{"no fuzz on trailing space", divideFiles("a\nb \nc\n"), divideDiffHeader + "@@ -2,1 +2,1 @@\n-b\n+B\n"},
		{"hunk later than declared", divideFiles("x0\nx1\nx2\nx3\nx4\nx5\nx6\nK\n"), divideDiffHeader + "@@ -2,1 +2,1 @@\n-K\n+K2\n"},
		{"ambiguous at equal distance", divideFiles("a\nb\nb\nc\n"), divideDiffHeader + "@@ -2,1 +2,1 @@\n-x\n+y\n"},
		{
			"a shift carries into the hunk after it",
			divideFiles("h1\nh2\nP\nm\nY\nn\nY\no\nY\np\n"),
			divideDiffHeader + "@@ -1,1 +1,1 @@\n-P\n+P2\n@@ -5,1 +5,1 @@\n-Y\n+Y2\n",
		},
		{
			"an insertion after a relocated hunk that grew the file",
			divideFiles("l0\nl1\nP\nl3\nl4\nl5\nl6\n"),
			divideDiffHeader + "@@ -1,1 +1,2 @@\n-P\n+P2\n+P3\n@@ -4,0 +5,1 @@\n+X\n",
		},
		{
			"two hunks at their declared lines after a hunk that shrank the file",
			divideFiles("a\nb\nc\nd\ne\n"),
			divideDiffHeader + "@@ -1,2 +1,1 @@\n-a\n-b\n+ab\n@@ -4,1 +3,1 @@\n-d\n+D\n",
		},
		{"CRLF file, LF patch", map[string]string{"test.txt": "Line1\r\nLine2\r\n"}, "--- a/test.txt\n+++ b/test.txt\n@@ -1,2 +1,2 @@\n Line1\n-Line2\n+Modified\n"},
		{"git-style CRLF diff", map[string]string{"crlf.txt": crlfFixture}, readTestdata(t, "patches/crlf-preserving.diff")},
		{"CRLF-converting patch", map[string]string{"crlf.txt": crlfFixture}, readTestdata(t, "patches/crlf-converting.diff")},
		{"LF file, CRLF added line", map[string]string{"lf.txt": "a\nb\nc\n"}, "--- a/lf.txt\n+++ b/lf.txt\n@@ -1,3 +1,3 @@\n a\n-b\n+b\r\n c\n"},
		{"no newline at end, removal", map[string]string{"f.txt": "a\nb"}, "--- a/f.txt\n+++ b/f.txt\n@@ -1,2 +1,1 @@\n a\n-b\n\\ No newline at end of file\n"},
		{"no newline at end, addition", map[string]string{"f.txt": "a\n"}, "--- a/f.txt\n+++ b/f.txt\n@@ -1,1 +1,2 @@\n a\n+b\n\\ No newline at end of file\n"},
		{"create", nil, "--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1,2 @@\n+one\n+two\n"},
		{"create with no newline at end", nil, "--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1,1 @@\n+one\n\\ No newline at end of file\n"},
		{"create over an existing file", map[string]string{"new.txt": "x\n"}, "--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1,1 @@\n+one\n"},
		{"modify of a missing file", nil, "--- a/gone.txt\n+++ b/gone.txt\n@@ -1,1 +1,1 @@\n-a\n+b\n"},
		{"delete", map[string]string{"old.txt": "a\nb\n"}, "--- a/old.txt\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-a\n-b\n"},
		{"delete of a missing file", nil, "--- a/old.txt\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-a\n-b\n"},
		{"pure rename", map[string]string{"src.txt": "a\nb\n"}, "diff --git a/src.txt b/dst.txt\nrename from src.txt\nrename to dst.txt\n"},
		{"pure rename of a missing file", nil, "diff --git a/src.txt b/dst.txt\nrename from src.txt\nrename to dst.txt\n"},
		{
			"rename with edits",
			map[string]string{"src.txt": "a\nb\nc\nd\n"},
			"diff --git a/src.txt b/dst.txt\nrename from src.txt\nrename to dst.txt\n--- a/src.txt\n+++ b/dst.txt\n@@ -3,1 +3,1 @@\n-b\n+B\n",
		},
		{
			"git-style CRLF rename with edit",
			map[string]string{"src.txt": "Keep this line\r\nOld content\r\n"},
			"diff --git a/src.txt b/dst.txt\nrename from src.txt\nrename to dst.txt\n--- a/src.txt\n+++ b/dst.txt\n@@ -1,2 +1,2 @@\n Keep this line\r\n-Old content\r\n+New content\r\n",
		},
		{
			"rename with edits that conflict",
			map[string]string{"src.txt": "a\nb\nc\nd\n"},
			"diff --git a/src.txt b/dst.txt\nrename from src.txt\nrename to dst.txt\n--- a/src.txt\n+++ b/dst.txt\n@@ -3,1 +3,1 @@\n-zzz\n+B\n",
		},
		{
			"multi-file: modify, create, delete",
			map[string]string{"a.txt": "a1\na2\n", "gone.txt": "x\n"},
			"--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n a1\n-a2\n+A2\n" +
				"--- /dev/null\n+++ b/n.txt\n@@ -0,0 +1,1 @@\n+new\n" +
				"--- a/gone.txt\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-x\n",
		},
		{
			"multi-file: the second conflicts",
			map[string]string{"file1.txt": "File 1 line 1\nFile 1 line 2\n", "file2.txt": "File 2 line 1\nFile 2 line 2\n"},
			"--- a/file1.txt\n+++ b/file1.txt\n@@ -1,2 +1,2 @@\n File 1 line 1\n-File 1 line 2\n+Modified 1\n" +
				"--- a/file2.txt\n+++ b/file2.txt\n@@ -1,2 +1,2 @@\n Wrong context that won't match\n-File 2 line 2\n+Modified 2\n",
		},
		{"binary", map[string]string{"x.bin": "\x00\x01"}, "diff --git a/x.bin b/x.bin\nBinary files a/x.bin and b/x.bin differ\n"},
		{
			"duplicate path, exact",
			nil,
			"--- /dev/null\n+++ b/dup.txt\n@@ -0,0 +1,1 @@\n+one\n--- /dev/null\n+++ b/dup.txt\n@@ -0,0 +1,1 @@\n+two\n",
		},
		{
			"duplicate path, by case",
			nil,
			"--- /dev/null\n+++ b/dup.txt\n@@ -0,0 +1,1 @@\n+one\n--- /dev/null\n+++ b/DUP.txt\n@@ -0,0 +1,1 @@\n+two\n",
		},
		{
			"duplicate path, by NFD",
			nil,
			"--- /dev/null\n+++ b/caf\u00e9.txt\n@@ -0,0 +1,1 @@\n+one\n--- /dev/null\n+++ b/cafe\u0301.txt\n@@ -0,0 +1,1 @@\n+two\n",
		},
		{
			"duplicate path, rename source also a target",
			map[string]string{"a.txt": "x\n"},
			"diff --git a/a.txt b/b.txt\nrename from a.txt\nrename to b.txt\n" +
				"diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,1 +1,1 @@\n-x\n+X\n",
		},
	}
}

// stagedContent returns the bytes Stage left in pending[i]'s temp file, and
// whether it has one (a delete and a pure rename stage none).
func stagedContent(t *testing.T, h *StageHandle, i int) ([]byte, bool) {
	t.Helper()
	temp := h.pending[i].tempPath
	if temp == "" {
		return nil, false
	}
	data, err := os.ReadFile(temp)
	if err != nil {
		t.Fatalf("read staged temp file: %v", err)
	}
	return data, true
}

// TestValidateAgreesWithStage runs every case through Validate and through Stage
// on one tree, and requires the same error (kind, message, hunk, content), the
// same moves and the same resulting bytes, read from the staged temp file before
// Discard. AfterBytes and AfterSHA256 must describe those bytes.
func TestValidateAgreesWithStage(t *testing.T) {
	for _, tc := range agreementCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			_, changes := validateFixture(t, tc.files, tc.diff)

			v, vErr := Validate(changes)
			h, sErr := Stage(changes)

			if (vErr == nil) != (sErr == nil) {
				if h != nil {
					_ = h.Discard()
				}
				t.Fatalf("Validate error = %v, Stage error = %v; they must agree", vErr, sErr)
			}
			if sErr != nil {
				if !reflect.DeepEqual(vErr, sErr) {
					t.Errorf("errors differ\n Validate: %#v\n    Stage: %#v", vErr, sErr)
				}
				if v != nil {
					t.Errorf("Validate returned a result with its error: %+v", v)
				}
				return
			}
			defer func() { _ = h.Discard() }()

			if len(v.Moves) != len(h.Moves()) || (len(v.Moves) > 0 && !reflect.DeepEqual(v.Moves, h.Moves())) {
				t.Errorf("moves differ\n Validate: %+v\n    Stage: %+v", v.Moves, h.Moves())
			}
			if len(v.Files) != len(changes) {
				t.Fatalf("Validate reported %d files for %d changes", len(v.Files), len(changes))
			}
			for i, f := range v.Files {
				c := changes[i]
				if f.Path != c.Path || f.OldPath != c.OldPath || f.Op != c.Op {
					t.Errorf("file %d identity = %+v, want path %q old %q op %v", i, f, c.Path, c.OldPath, c.Op)
				}
				want, staged := stagedContent(t, h, i)
				switch {
				case c.Op == OpDelete:
					if f.AfterBytes != 0 || f.AfterSHA256 != "" {
						t.Errorf("delete %d reports content: %+v", i, f)
					}
					continue
				case !staged:
					// A pure rename stages nothing: the new path holds the source's bytes.
					var err error
					want, err = os.ReadFile(c.OldPath)
					if err != nil {
						t.Fatalf("read rename source: %v", err)
					}
				}
				if f.AfterBytes != int64(len(want)) || f.AfterSHA256 != sha256Hex(want) {
					t.Errorf("file %d reports %d bytes %s, staged content is %d bytes %s",
						i, f.AfterBytes, f.AfterSHA256, len(want), sha256Hex(want))
				}
			}
		})
	}
}

// treeEntry is what the no-write test records about one path.
type treeEntry struct {
	mode  fs.FileMode
	size  int64
	mtime int64
}

// treeSnapshot records the name, mode, size and modification time of every path
// under root, directories included. A directory's mtime moves when a name is
// created or removed in it, so a temp file made and removed again shows.
func treeSnapshot(t *testing.T, root string) map[string]treeEntry {
	t.Helper()
	out := map[string]treeEntry{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		out[rel] = treeEntry{mode: info.Mode(), size: info.Size(), mtime: info.ModTime().UnixNano()}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return out
}

// lockTree sets every directory under root to mode 0555, deepest first, and
// registers a cleanup that restores 0755 so the test's temp folder can be removed.
func lockTree(t *testing.T, root string) {
	t.Helper()
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, path)
		}
		return nil
	})
	t.Cleanup(func() {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if d != nil && d.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, d := range dirs {
		if err := os.Chmod(d, 0o555); err != nil {
			t.Fatalf("lock %s: %v", d, err)
		}
	}
}

// TestValidateWritesNothing runs Validate over a tree whose every directory is
// mode 0555. Validate must succeed for create, modify, delete, rename and rename
// with edits, and leave names, sizes and mtimes (directories included) unchanged.
// Stage, given the same input, fails on CreateTemp for every operation that
// stages a temp file, which is the control that makes the test able to fail.
func TestValidateWritesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	for _, tc := range []struct {
		name       string
		diff       string
		stageFails bool // Stage writes a temp file for this operation
	}{
		{"create", "--- /dev/null\n+++ b/sub/new.txt\n@@ -0,0 +1,1 @@\n+one\n", true},
		{"modify", "--- a/sub/m.txt\n+++ b/sub/m.txt\n@@ -1,2 +1,2 @@\n m1\n-m2\n+M2\n", true},
		{"delete", "--- a/sub/del.txt\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-d\n", false},
		{"pure rename", "diff --git a/sub/r.txt b/sub/r2.txt\nrename from sub/r.txt\nrename to sub/r2.txt\n", false},
		{
			"rename with edits",
			"diff --git a/sub/e.txt b/sub/e2.txt\nrename from sub/e.txt\nrename to sub/e2.txt\n--- a/sub/e.txt\n+++ b/sub/e2.txt\n@@ -1,2 +1,2 @@\n e1\n-e2\n+E2\n",
			true,
		},
		{
			"all five in one patch",
			"--- /dev/null\n+++ b/sub/new.txt\n@@ -0,0 +1,1 @@\n+one\n" +
				"--- a/sub/m.txt\n+++ b/sub/m.txt\n@@ -1,2 +1,2 @@\n m1\n-m2\n+M2\n" +
				"--- a/sub/del.txt\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-d\n" +
				"diff --git a/sub/r.txt b/sub/r2.txt\nrename from sub/r.txt\nrename to sub/r2.txt\n" +
				"diff --git a/sub/e.txt b/sub/e2.txt\nrename from sub/e.txt\nrename to sub/e2.txt\n--- a/sub/e.txt\n+++ b/sub/e2.txt\n@@ -1,2 +1,2 @@\n e1\n-e2\n+E2\n",
			true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, changes := validateFixture(t, map[string]string{
				"sub/m.txt":   "m1\nm2\n",
				"sub/del.txt": "d\n",
				"sub/r.txt":   "r\n",
				"sub/e.txt":   "e1\ne2\n",
			}, tc.diff)

			// First in a writable tree, where a Validate that wrote a temp file and
			// removed it again would succeed: pin every directory's mtime to an old
			// time, so a name created and removed in one shows as a changed mtime.
			old := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
			_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err == nil && d.IsDir() {
					if e := os.Chtimes(path, old, old); e != nil {
						t.Fatalf("pin mtime of %s: %v", path, e)
					}
				}
				return nil
			})
			writableBefore := treeSnapshot(t, dir)
			if _, err := Validate(changes); err != nil {
				t.Fatalf("Validate failed in a writable tree: %v", err)
			}
			if after := treeSnapshot(t, dir); !reflect.DeepEqual(writableBefore, after) {
				t.Errorf("Validate changed a writable tree\n before: %v\n  after: %v", writableBefore, after)
			}

			lockTree(t, dir)
			before := treeSnapshot(t, dir)

			if _, err := Validate(changes); err != nil {
				t.Fatalf("Validate failed in a read-only tree: %v", err)
			}
			if after := treeSnapshot(t, dir); !reflect.DeepEqual(before, after) {
				t.Errorf("Validate changed the tree\n before: %v\n  after: %v", before, after)
			}

			h, err := Stage(changes)
			if tc.stageFails {
				if err == nil {
					_ = h.Discard()
					t.Fatal("Stage succeeded in a read-only tree; the control cannot fail")
				}
				if ae, ok := err.(*ApplyError); !ok || ae.Kind != "io_error" {
					t.Errorf("Stage error = %v, want an io_error from CreateTemp", err)
				}
			} else if err == nil {
				_ = h.Discard()
			}
		})
	}
}

// TestValidateRefusesWhatStageRefuses names the refusals one by one and checks
// the kind Validate reports, and that Stage reports the same error.
func TestValidateRefusesWhatStageRefuses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		diff  string
		kind  ApplyErrorKind
	}{
		{"binary", map[string]string{"x.bin": "\x00"}, "diff --git a/x.bin b/x.bin\nBinary files a/x.bin and b/x.bin differ\n", ErrBinaryNotSupported},
		{
			"duplicate path",
			nil,
			"--- /dev/null\n+++ b/dup.txt\n@@ -0,0 +1,1 @@\n+one\n--- /dev/null\n+++ b/dup.txt\n@@ -0,0 +1,1 @@\n+two\n",
			ErrDuplicatePath,
		},
		{
			"duplicate path by case",
			nil,
			"--- /dev/null\n+++ b/dup.txt\n@@ -0,0 +1,1 @@\n+one\n--- /dev/null\n+++ b/DUP.txt\n@@ -0,0 +1,1 @@\n+two\n",
			ErrDuplicatePath,
		},
		{
			"duplicate path by NFD",
			nil,
			"--- /dev/null\n+++ b/caf\u00e9.txt\n@@ -0,0 +1,1 @@\n+one\n--- /dev/null\n+++ b/cafe\u0301.txt\n@@ -0,0 +1,1 @@\n+two\n",
			ErrDuplicatePath,
		},
		{
			"a rename source that another change edits",
			map[string]string{"a.txt": "x\n", "c.txt": "y\n"},
			"diff --git a/a.txt b/b.txt\nrename from a.txt\nrename to b.txt\n" +
				"diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1,1 +1,1 @@\n-x\n+X\n",
			ErrDuplicatePath,
		},
		{"create over an existing file", map[string]string{"n.txt": "x\n"}, "--- /dev/null\n+++ b/n.txt\n@@ -0,0 +1,1 @@\n+one\n", "file_exists"},
		{"modify of a missing file", nil, "--- a/gone.txt\n+++ b/gone.txt\n@@ -1,1 +1,1 @@\n-a\n+b\n", "file_not_found"},
		{"delete of a missing file", nil, "--- a/gone.txt\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-a\n", "file_not_found"},
		{"rename of a missing file", nil, "diff --git a/s.txt b/d.txt\nrename from s.txt\nrename to d.txt\n", "file_not_found"},
		{
			"rename with edits of a missing file",
			nil,
			"diff --git a/s.txt b/d.txt\nrename from s.txt\nrename to d.txt\n--- a/s.txt\n+++ b/d.txt\n@@ -1,1 +1,1 @@\n-a\n+b\n",
			"file_not_found",
		},
		{"a hunk that does not match", map[string]string{"f.txt": "a\nb\n"}, "--- a/f.txt\n+++ b/f.txt\n@@ -1,1 +1,1 @@\n-zzz\n+y\n", ErrPatchConflict},
		{"a line-ending change", map[string]string{"lf.txt": "a\nb\nc\n"}, "--- a/lf.txt\n+++ b/lf.txt\n@@ -1,3 +1,3 @@\n a\n-b\n+b\r\n c\n", ErrLineEnding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, changes := validateFixture(t, tc.files, tc.diff)
			v, vErr := Validate(changes)
			ae, ok := vErr.(*ApplyError)
			if !ok {
				t.Fatalf("Validate error = %v (%T), want *ApplyError", vErr, vErr)
			}
			if ae.Kind != tc.kind {
				t.Errorf("Validate kind = %q, want %q", ae.Kind, tc.kind)
			}
			if v != nil {
				t.Errorf("Validate returned a result with its error: %+v", v)
			}
			h, sErr := Stage(changes)
			if sErr == nil {
				_ = h.Discard()
				t.Fatal("Stage accepted what Validate refused")
			}
			if !reflect.DeepEqual(vErr, sErr) {
				t.Errorf("errors differ\n Validate: %#v\n    Stage: %#v", vErr, sErr)
			}
		})
	}

	t.Run("unsupported operation", func(t *testing.T) {
		changes := []FileChange{{Op: Op(99), Path: filepath.Join(t.TempDir(), "x.txt")}}
		_, vErr := Validate(changes)
		ae, ok := vErr.(*ApplyError)
		if !ok || ae.Kind != "invalid_op" {
			t.Fatalf("Validate error = %v, want invalid_op", vErr)
		}
		_, sErr := Stage(changes)
		if !reflect.DeepEqual(vErr, sErr) {
			t.Errorf("errors differ\n Validate: %#v\n    Stage: %#v", vErr, sErr)
		}
	})
}

// validateWithin runs Validate and fails the test if it does not return within
// the limit, so a Validate that blocks in open(2) shows as a failure and not as a
// hung test run. A blocked goroutine is leaked, which is acceptable in a failing
// test.
func validateWithin(t *testing.T, limit time.Duration, changes []FileChange) error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := Validate(changes)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		t.Fatalf("Validate did not return within %v (blocked on the rename source?)", limit)
		return nil
	}
}

// pureRenameDiff renames src.txt to dst.txt with no edits.
const pureRenameDiff = "diff --git a/src.txt b/dst.txt\nrename from src.txt\nrename to dst.txt\n"

// requireNonRegularSourceRefused checks, for a pure rename whose source is not a
// regular file, that Validate returns an io_error within a time limit and that
// Stage, which only stats the source, stages the rename.
func requireNonRegularSourceRefused(t *testing.T, changes []FileChange) {
	t.Helper()
	err := validateWithin(t, 10*time.Second, changes)
	ae, ok := err.(*ApplyError)
	if !ok || ae.Kind != "io_error" {
		t.Fatalf("Validate error = %v, want an io_error", err)
	}

	// The documented difference: Stage only stats the source and stages it.
	h, sErr := Stage(changes)
	if sErr != nil {
		t.Fatalf("Stage refused the rename (%v); the documented difference no longer holds", sErr)
	}
	_ = h.Discard()
}

// TestValidateRefusesNonRegularRenameSource pins that a pure rename whose source
// is a directory is an io_error from Validate, returned promptly and without
// opening the source, where Stage (which only stats it) stages the rename. The
// named-pipe case is in validate_unix_test.go, because a pipe is made with
// syscall.Mkfifo.
//
// What this does not pin: each of the three guards in hashRenameSource (the
// regular-file check before the open, O_NONBLOCK on the open, and the check of the
// opened file) alone. The first stops every case here, so a test passes whichever
// of the other two is removed; they matter only for a source swapped for a pipe
// between the stat and the open, which no test can set up deterministically.
func TestValidateRefusesNonRegularRenameSource(t *testing.T) {
	_, changes := validateFixture(t, nil, pureRenameDiff)
	if err := os.Mkdir(changes[0].OldPath, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	requireNonRegularSourceRefused(t, changes)
}

// TestValidateRefusesUnreadableRenameSource pins the deliberate refusal of a
// pure rename whose source cannot be read (mode 000): Validate cannot hash it and
// reports io_error, where Stage (which only stats it) stages the rename.
func TestValidateRefusesUnreadableRenameSource(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads files whatever their mode")
	}
	_, changes := validateFixture(t, map[string]string{"src.txt": "a\nb\n"}, pureRenameDiff)
	src := changes[0].OldPath
	if err := os.Chmod(src, 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(src, 0o644) })

	_, err := Validate(changes)
	ae, ok := err.(*ApplyError)
	if !ok || ae.Kind != "io_error" {
		t.Fatalf("Validate error = %v, want an io_error", err)
	}

	h, sErr := Stage(changes)
	if sErr != nil {
		t.Fatalf("Stage refused the rename (%v); the documented difference no longer holds", sErr)
	}
	_ = h.Discard()
}

// TestRenameWithEditsReportsContentErrorBeforeWriteError pins the order of
// faults in one rename with edits: the content is computed before the temp file
// is written, so each content fault is reported even when the target folder is
// unwritable. Before the split of Stage's apply functions the temp file was made
// first, so every one of these gave io_error: a missing source (file_not_found),
// a conflicting hunk (patch_conflict) and a line-ending change
// (line_ending_mismatch). Validate and Stage report the same error for each. The
// control (a hunk that applies) shows the folder really is unwritable: Stage then
// gives io_error.
func TestRenameWithEditsReportsContentErrorBeforeWriteError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	const header = "diff --git a/src.txt b/sub/dst.txt\nrename from src.txt\nrename to sub/dst.txt\n--- a/src.txt\n+++ b/sub/dst.txt\n"
	withSource := map[string]string{"src.txt": "a\nb\nc\n", "sub/keep.txt": "k\n"}
	for _, tc := range []struct {
		name  string
		files map[string]string
		diff  string
		kind  ApplyErrorKind
	}{
		{"conflicting hunk", withSource, header + "@@ -1,1 +1,1 @@\n-zzz\n+B\n", ErrPatchConflict},
		{"missing source", map[string]string{"sub/keep.txt": "k\n"}, header + "@@ -1,1 +1,1 @@\n-a\n+B\n", "file_not_found"},
		{"line-ending change", withSource, header + "@@ -1,3 +1,3 @@\n a\n-b\n+b\r\n c\n", ErrLineEnding},
		{"control: hunk applies", withSource, header + "@@ -1,1 +1,1 @@\n-a\n+B\n", "io_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, changes := validateFixture(t, tc.files, tc.diff)
			sub := filepath.Join(dir, "sub")
			if err := os.Chmod(sub, 0o555); err != nil {
				t.Fatalf("lock %s: %v", sub, err)
			}
			t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })

			h, err := Stage(changes)
			if err == nil {
				_ = h.Discard()
				t.Fatal("Stage succeeded; the target folder is not unwritable")
			}
			ae, ok := err.(*ApplyError)
			if !ok || ae.Kind != tc.kind {
				t.Fatalf("Stage error = %v, want kind %q", err, tc.kind)
			}
			if tc.kind != "io_error" {
				if _, vErr := Validate(changes); !reflect.DeepEqual(vErr, err) {
					t.Errorf("errors differ\n Validate: %#v\n    Stage: %#v", vErr, err)
				}
			}
		})
	}
}

// TestValidateReportsMoves checks that a hunk placed away from its declared line
// (within the relocation window) is in Validation.Moves exactly as Stage reports
// it, with Change naming the right change of a multi-file patch.
func TestValidateReportsMoves(t *testing.T) {
	_, changes := validateFixture(t,
		map[string]string{"first.txt": "a\nb\nc\n", "second.txt": "a\nb\nc\nd\n"},
		"--- a/first.txt\n+++ b/first.txt\n@@ -2,1 +2,1 @@\n-b\n+B\n"+
			"--- a/second.txt\n+++ b/second.txt\n@@ -4,1 +4,1 @@\n-c\n+C\n")
	v, err := Validate(changes)
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	want := []HunkMove{{Change: 1, Hunk: 1, Declared: 4, Applied: 3}}
	if !reflect.DeepEqual(v.Moves, want) {
		t.Errorf("moves mismatch\n got: %+v\nwant: %+v", v.Moves, want)
	}
	h, err := Stage(changes)
	if err != nil {
		t.Fatalf("Stage failed: %v", err)
	}
	defer func() { _ = h.Discard() }()
	if !reflect.DeepEqual(v.Moves, h.Moves()) {
		t.Errorf("Validate moves %+v differ from Stage moves %+v", v.Moves, h.Moves())
	}

	t.Run("rename with edits", func(t *testing.T) {
		_, changes := validateFixture(t, map[string]string{"src.txt": "a\nb\nc\nd\n"},
			"diff --git a/src.txt b/dst.txt\nrename from src.txt\nrename to dst.txt\n--- a/src.txt\n+++ b/dst.txt\n@@ -3,1 +3,1 @@\n-b\n+B\n")
		v, err := Validate(changes)
		if err != nil {
			t.Fatalf("Validate failed: %v", err)
		}
		want := []HunkMove{{Hunk: 1, Declared: 3, Applied: 2}}
		if !reflect.DeepEqual(v.Moves, want) {
			t.Errorf("moves mismatch\n got: %+v\nwant: %+v", v.Moves, want)
		}
	})
}

// TestValidateEmptyAndReportShape pins what Validate returns for no changes and
// the per-file fields for each operation, with the expected hash computed here.
func TestValidateEmptyAndReportShape(t *testing.T) {
	v, err := Validate(nil)
	if err != nil || v == nil || len(v.Files) != 0 || len(v.Moves) != 0 {
		t.Fatalf("Validate(nil) = %+v, %v; want an empty result and no error", v, err)
	}

	_, changes := validateFixture(t,
		map[string]string{"old.txt": "gone\n", "src.txt": "kept\n"},
		"--- /dev/null\n+++ b/empty.txt\n"+
			"--- a/old.txt\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-gone\n"+
			"diff --git a/src.txt b/dst.txt\nrename from src.txt\nrename to dst.txt\n")
	v, err = Validate(changes)
	if err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if len(v.Files) != 3 {
		t.Fatalf("got %d files, want 3: %+v", len(v.Files), v.Files)
	}
	if f := v.Files[0]; f.Op != OpCreate || f.AfterBytes != 0 || f.AfterSHA256 != sha256Hex(nil) {
		t.Errorf("empty create = %+v, want 0 bytes and the hash of nothing", f)
	}
	if f := v.Files[1]; f.Op != OpDelete || f.AfterBytes != 0 || f.AfterSHA256 != "" {
		t.Errorf("delete = %+v, want 0 bytes and no hash", f)
	}
	if f := v.Files[2]; f.Op != OpRename || f.OldPath == "" || f.AfterBytes != int64(len("kept\n")) || f.AfterSHA256 != sha256Hex([]byte("kept\n")) {
		t.Errorf("pure rename = %+v, want the source's bytes", f)
	}
}
