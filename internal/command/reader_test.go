package command

import (
	"reflect"
	"testing"
)

// TestReadDirPairsAndLines calls ReadDir directly on a global directory and
// checks what it hands a caller: the name, the frontmatter pairs with their file
// lines, the body, and FileLine's mapping of a body line to a file line. A
// comment line and a blank line in the block give no pair, and a line with no
// colon gives a pair with Colon false.
func TestReadDirPairsAndLines(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "Mixed.md", "---\n# note\nkey: \"v\"\n\nnocolon\n---\nbody one\nbody two\n")
	write(t, dir, "open.md", "---\nkey: v\nbody\n")
	write(t, dir, "skip.txt", "not markdown")
	files, warns := ReadDir(DirSpec{Dir: dir, Noun: "thing", Label: "global"})
	if len(warns) != 0 || len(files) != 2 {
		t.Fatalf("files %d, warnings %q", len(files), warns)
	}
	m := files[0] // "Mixed.md" sorts before "open.md"
	if m.Name != "mixed" {
		t.Errorf("name = %q, want it lower-cased", m.Name)
	}
	wantPairs := []Pair{{Key: "key", Value: "v", Line: 3, Colon: true}, {Key: "nocolon", Line: 5}}
	if !reflect.DeepEqual(m.Pairs, wantPairs) {
		t.Errorf("pairs = %+v, want %+v", m.Pairs, wantPairs)
	}
	if m.Body != "body one\nbody two\n" || m.FileLine(2) != 8 {
		t.Errorf("body %q, FileLine(2) = %d, want 8", m.Body, m.FileLine(2))
	}
	o := files[1]
	if !o.Unclosed || len(o.Pairs) != 0 || o.Body != o.Text {
		t.Errorf("open.md = %+v, want unclosed with the whole file as body", o)
	}
}

// TestReadDirClaimAndAccept checks the two caller hooks: a claimed name is
// skipped with the claim's text, an Accept refusal skips the file, and an
// accepted file's notes become warnings, each naming the file. The accepted
// file is the positive control.
func TestReadDirClaimAndAccept(t *testing.T) {
	dir := t.TempDir()
	claimed := write(t, dir, "claimed.md", "x")
	refused := write(t, dir, "refused.md", "x")
	fine := write(t, dir, "fine.md", "x")
	files, warns := ReadDir(DirSpec{
		Dir: dir, Noun: "thing", Label: "global",
		Claim: func(n string) string {
			if n == "claimed" {
				return "taken"
			}
			return ""
		},
		Accept: func(f File) (string, []string) {
			if f.Name == "refused" {
				return "no thanks", nil
			}
			return "", []string{"a note"}
		},
	})
	want := []string{
		`global thing file "` + claimed + `" skipped: taken`,
		`global thing file "` + fine + `": a note`,
		`global thing file "` + refused + `" skipped: no thanks`,
	}
	if !reflect.DeepEqual(warns, want) {
		t.Errorf("warnings = %q, want %q", warns, want)
	}
	if len(files) != 1 || files[0].Name != "fine" {
		t.Errorf("files = %+v, want only fine", files)
	}
}
