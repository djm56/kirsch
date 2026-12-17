package policy

import "testing"

// TestForPatchAsksWhenTwoFilesShareAPath: entry point ForPatch at level all. Two
// files of one patch that share a path, in any spelling (path, rename source,
// alias, or a different case), ask whatever the level; two files on different
// paths are the control and are allowed.
func TestForPatchAsksWhenTwoFilesShareAPath(t *testing.T) {
	mod := func(p string, aliases ...string) PatchFile {
		return PatchFile{Op: PatchModify, Path: p, Aliases: aliases}
	}
	cases := []struct {
		name  string
		files []PatchFile
		want  Decision
	}{
		{"same path twice", []PatchFile{mod("a.go"), mod("a.go")}, DecisionAskUser},
		{"different case", []PatchFile{mod("a.go"), mod("A.GO")}, DecisionAskUser},
		{"rename source reused", []PatchFile{
			{Op: PatchRename, OldPath: "a.go", Path: "b.go"},
			mod("a.go"),
		}, DecisionAskUser},
		{"rename target reused", []PatchFile{
			{Op: PatchRename, OldPath: "a.go", Path: "b.go"},
			{Op: PatchDelete, Path: "b.go"},
		}, DecisionAskUser},
		{"alias of the other file", []PatchFile{mod("link.go", "real.go"), mod("real.go")}, DecisionAskUser},
		// C-1 of the step 2d review: café.go in NFC and in NFD is one file on APFS
		// and HFS+, and the worked shape renames a big file onto one spelling and
		// deletes the other.
		{"NFC rename target, NFD delete", []PatchFile{
			{Op: PatchRename, OldPath: "big.go", Path: "café.go"},
			{Op: PatchDelete, Path: "café.go"},
		}, DecisionAskUser},
		{"NFC and NFD folder spellings", []PatchFile{mod("café/a.go"), mod("CAFÉ/A.go")}, DecisionAskUser},
		{"dotless i and i", []PatchFile{mod("ı.go"), mod("i.go")}, DecisionAskUser},
		{"a rename onto itself is one file", []PatchFile{{Op: PatchRename, OldPath: "a.go", Path: "a.go"}}, DecisionAllow},
		{"different paths", []PatchFile{mod("a.go"), mod("b.go")}, DecisionAllow},
	}
	p := patchPolicy(PatchAll, nil, nil, 0)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, reason := p.ForPatch(PatchDescription{Files: tc.files, ChangedLines: 1}); got != tc.want {
				t.Errorf("ForPatch = %v (%s), want %v", got, reason, tc.want)
			}
		})
	}
}
