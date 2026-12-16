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
