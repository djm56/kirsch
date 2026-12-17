package patch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStageRefusesTwoChangesToOnePath: entry point Stage. A patch in which two
// changes resolve to the same path, as target or as a rename source, is refused
// with ErrDuplicatePath before any file is touched, and nothing on disk changes.
// A patch on two different paths stages (the control).
func TestStageRefusesTwoChangesToOnePath(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.go")
	small := filepath.Join(dir, "small.go")
	other := filepath.Join(dir, "other.go")
	for _, p := range []string{big, small, other} {
		if err := os.WriteFile(p, []byte("a\nb\nc\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	modify := func(p string) FileChange {
		return FileChange{Op: OpModify, Path: p, Hunks: []Hunk{{
			OldStart: 1, OldLines: 3, NewStart: 1, NewLines: 4,
			Lines: []HunkLine{
				{Prefix: ' ', Content: "a"},
				{Prefix: ' ', Content: "b"},
				{Prefix: ' ', Content: "c"},
				{Prefix: '+', Content: "d"},
			},
		}}}
	}
	cases := []struct {
		name    string
		changes []FileChange
		wantErr bool
	}{
		{"rename onto a path, then delete it", []FileChange{
			{Op: OpRename, OldPath: big, Path: small},
			{Op: OpDelete, Path: small},
		}, true},
		{"rename onto a path, then modify it", []FileChange{
			{Op: OpRename, OldPath: big, Path: small},
			modify(small),
		}, true},
		{"two modifies of one path", []FileChange{modify(small), modify(small)}, true},
		{"a path that differs only in case", []FileChange{modify(small), modify(filepath.Join(dir, "SMALL.go"))}, true},
		// Lexical: the key merges NFC and NFD whether or not either exists, so a
		// rename onto one spelling and a rename onto the other are refused even
		// before the first has created the file.
		{"two renames onto the NFC and NFD spellings of a new name", []FileChange{
			{Op: OpRename, OldPath: big, Path: filepath.Join(dir, "café.go")},
			{Op: OpRename, OldPath: other, Path: filepath.Join(dir, "café.go")},
		}, true},
		{"a rename source used again", []FileChange{
			{Op: OpRename, OldPath: big, Path: filepath.Join(dir, "x.go")},
			modify(big),
		}, true},
		{"two different paths", []FileChange{modify(small), modify(other)}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, err := Stage(tc.changes)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("Stage: %v", err)
				}
				if err := h.Discard(); err != nil {
					t.Fatalf("Discard: %v", err)
				}
				return
			}
			applyErr, ok := err.(*ApplyError)
			if !ok || applyErr.Kind != ErrDuplicatePath {
				t.Fatalf("Stage error = %v, want an ApplyError of kind %s", err, ErrDuplicatePath)
			}
			if !strings.Contains(applyErr.Message, "both touch") {
				t.Errorf("message %q does not say which changes collide", applyErr.Message)
			}
			for _, p := range []string{big, small, other} {
				if got, _ := os.ReadFile(p); string(got) != "a\nb\nc\n" {
					t.Errorf("%s = %q, want it unchanged", filepath.Base(p), got)
				}
			}
			entries, _ := os.ReadDir(dir)
			if len(entries) != 3 {
				t.Errorf("the folder holds %d entries after a refused patch, want 3 (no temp files)", len(entries))
			}
		})
	}
}

// writeLines writes n lines to p and returns the bytes written.
func writeLines(t *testing.T, p string, n int) []byte {
	t.Helper()
	b := []byte(strings.Repeat("x := 1\n", n))
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return b
}

// requireDuplicate fails the test unless err is an ErrDuplicatePath refusal.
func requireDuplicate(t *testing.T, err error) {
	t.Helper()
	applyErr, ok := err.(*ApplyError)
	if !ok || applyErr.Kind != ErrDuplicatePath {
		t.Fatalf("error = %v, want an ApplyError of kind %s", err, ErrDuplicatePath)
	}
}

// TestStageRefusesNFCAndNFDSpellingsOfOneFile is C-1 of the step 2d review at
// the patch layer. Entry point Stage. On a filesystem that resolves the NFC and
// NFD spellings of café.go to one file (APFS, HFS+), a rename of a 5,000-line
// big.go onto café.go in NFC, then a delete of café.go in NFD, would lose both
// files. Stage refuses it before writing anything, and both files are
// byte-identical afterwards; so is the rename-then-modify variant. Skipped where
// the filesystem tells the spellings apart (Linux CI), as in
// cmd/kirsch/trust_test.go; TestStageRefusesTwoChangesToOnePath and
// TestKeyMergesSpellingsOfOneFile cover the key there.
func TestStageRefusesNFCAndNFDSpellingsOfOneFile(t *testing.T) {
	const nfc, nfd = "café.go", "café.go"
	for _, tc := range []struct {
		name   string
		second func(dir string) FileChange
	}{
		{"rename onto NFC, then delete NFD", func(dir string) FileChange {
			return FileChange{Op: OpDelete, Path: filepath.Join(dir, nfd)}
		}},
		{"rename onto NFC, then modify NFD", func(dir string) FileChange {
			return FileChange{Op: OpModify, Path: filepath.Join(dir, nfd), Hunks: []Hunk{{
				OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 2,
				Lines: []HunkLine{{Prefix: ' ', Content: "x := 1"}, {Prefix: '+', Content: "y := 2"}},
			}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			bigPath, cafePath := filepath.Join(dir, "big.go"), filepath.Join(dir, nfc)
			big, cafe := writeLines(t, bigPath, 5000), writeLines(t, cafePath, 3)
			a, err := os.Stat(cafePath)
			if err != nil {
				t.Fatal(err)
			}
			if b, err := os.Stat(filepath.Join(dir, nfd)); err != nil || !os.SameFile(a, b) {
				t.Skip("the filesystem tells NFC and NFD spellings apart")
			}

			_, err = Stage([]FileChange{{Op: OpRename, OldPath: bigPath, Path: cafePath}, tc.second(dir)})
			requireDuplicate(t, err)
			if got, _ := os.ReadFile(bigPath); string(got) != string(big) {
				t.Error("big.go changed although the patch was refused")
			}
			if got, _ := os.ReadFile(cafePath); string(got) != string(cafe) {
				t.Error("café.go changed although the patch was refused")
			}
		})
	}
}

// TestCheckDistinctPathsAsksTheFilesystem covers the second test of
// CheckDistinctPaths, the one that does not rely on the key, on any POSIX
// filesystem. Entry point CheckDistinctPaths. Two names whose keys differ but
// which the filesystem resolves to one file are refused: two hard links of one
// file (refused conservatively, see CheckDistinctPaths), and two new names below
// one folder reached through a symlink and through its real path. The controls,
// two different existing files and two different new names in one folder, pass.
func TestCheckDistinctPathsAsksTheFilesystem(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	one, two := filepath.Join(dir, "one.go"), filepath.Join(dir, "two.go")
	writeLines(t, one, 3)
	writeLines(t, two, 3)
	link := filepath.Join(dir, "hard.go")
	if err := os.Link(one, link); err != nil {
		t.Skipf("hard links are not available: %v", err)
	}
	realDir := filepath.Join(dir, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(dir, "alias")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	mod := func(p string) FileChange { return FileChange{Op: OpModify, Path: p} }
	ren := func(from, to string) FileChange { return FileChange{Op: OpRename, OldPath: from, Path: to} }

	requireDuplicate(t, CheckDistinctPaths([]FileChange{mod(one), mod(link)}))
	requireDuplicate(t, CheckDistinctPaths([]FileChange{
		ren(one, filepath.Join(realDir, "new.go")),
		ren(two, filepath.Join(dir, "alias", "new.go")),
	}))

	if err := CheckDistinctPaths([]FileChange{mod(one), mod(two)}); err != nil {
		t.Errorf("control, two different files: %v", err)
	}
	if err := CheckDistinctPaths([]FileChange{
		ren(one, filepath.Join(realDir, "a.go")),
		ren(two, filepath.Join(realDir, "b.go")),
	}); err != nil {
		t.Errorf("control, two different new names: %v", err)
	}
}
