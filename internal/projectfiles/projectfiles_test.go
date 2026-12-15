package projectfiles

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/command"
)

// write creates dir/rel with body, making parent folders.
func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// paths returns the set's paths in order.
func paths(s Set) []string {
	var out []string
	for _, f := range s {
		out = append(out, f.Path)
	}
	return out
}

func sameList(a, b []string) bool {
	return strings.Join(a, "|") == strings.Join(b, "|")
}

// TestEnumerateKindsBytesAndHashes: every kind is listed with its exact bytes and
// the SHA-256 of them, sorted by path, and the config is covered from the bytes
// passed in even when it holds no allow entries.
func TestEnumerateKindsBytesAndHashes(t *testing.T) {
	root := t.TempDir()
	write(t, root, ".kirsch/commands/Review.md", "---\ndescription: r\n---\nReview $ARGUMENTS\n")
	write(t, root, ".kirsch/agents/helper.md", "---\nrole: quick\n---\nBe brief.\n")
	cfg := []byte("[context]\nproject_files = [\"A.md\"]\n")

	set, warns := Enumerate(root, cfg)
	if len(warns) != 0 {
		t.Fatalf("warnings = %q", warns)
	}
	want := []string{".kirsch/agents/helper.md", ".kirsch/commands/Review.md", ".kirsch/config.toml"}
	if !sameList(paths(set), want) {
		t.Fatalf("paths = %q, want %q", paths(set), want)
	}
	kinds := map[string]Kind{
		".kirsch/agents/helper.md":   KindProfile,
		".kirsch/commands/Review.md": KindCommand,
		".kirsch/config.toml":        KindConfig,
	}
	for _, f := range set {
		if f.Kind != kinds[f.Path] {
			t.Errorf("%s kind = %q, want %q", f.Path, f.Kind, kinds[f.Path])
		}
		sum := sha256.Sum256(f.Data)
		if f.SHA256 != hex.EncodeToString(sum[:]) {
			t.Errorf("%s hash does not match its bytes", f.Path)
		}
	}
	disk, err := os.ReadFile(filepath.Join(root, ".kirsch", "commands", "Review.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range set {
		if f.Path == ".kirsch/commands/Review.md" && string(f.Data) != string(disk) {
			t.Errorf("Data = %q, want the file's exact bytes %q", f.Data, disk)
		}
	}
	if got := set.ByKind(KindCommand); len(got) != 1 || got[0].Path != ".kirsch/commands/Review.md" {
		t.Errorf("ByKind(commands) = %v", got)
	}
}

// TestEnumerateEmpty: no config bytes and no directories is an empty set; an
// empty but present config is covered (nil and empty differ).
func TestEnumerateEmpty(t *testing.T) {
	root := t.TempDir()
	if set, warns := Enumerate(root, nil); len(set) != 0 || len(warns) != 0 {
		t.Errorf("Enumerate of an empty workspace = %v, %q; want nothing", paths(set), warns)
	}
	if set, _ := Enumerate(root, []byte{}); len(set) != 1 || set[0].Path != ConfigPath {
		t.Errorf("an empty present config is not covered: %v", paths(set))
	}
	if len(Set(nil).Manifest()) != 0 {
		t.Error("the manifest of an empty set is not empty")
	}
}

// TestEnumerateRefusesSymlinksAndNonRegular: a symlinked file, a symlinked
// directory, a FIFO-free stand-in (a subdirectory named like a command), an
// oversize file and a name the loaders refuse are not covered; the loaders'
// warnings come back. A regular file beside them is the control.
func TestEnumerateRefusesSymlinksAndNonRegular(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	write(t, outside, "secret.md", "outside\n")
	write(t, root, ".kirsch/commands/ok.md", "ok\n")
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(root, ".kirsch", "commands", "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".kirsch", "commands", "dir.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, root, ".kirsch/commands/big.md", strings.Repeat("x", command.MaxFileBytes+1))
	write(t, root, ".kirsch/commands/bad_name.md", "x\n")
	write(t, root, ".kirsch/commands/notmd.txt", "x\n")

	set, warns := Enumerate(root, nil)
	if want := []string{".kirsch/commands/ok.md"}; !sameList(paths(set), want) {
		t.Errorf("paths = %q, want only %q", paths(set), want)
	}
	for _, w := range []string{"link.md", "dir.md", "big.md", "bad_name.md"} {
		found := false
		for _, got := range warns {
			if strings.Contains(got, w) {
				found = true
			}
		}
		if !found {
			t.Errorf("no warning names %s: %q", w, warns)
		}
	}

	// A symlinked .kirsch/agents directory is skipped whole, with a warning.
	write(t, outside, "agents/evil.md", "---\nrole: main\n---\nx\n")
	if err := os.Symlink(filepath.Join(outside, "agents"), filepath.Join(root, ".kirsch", "agents")); err != nil {
		t.Fatal(err)
	}
	set, warns = Enumerate(root, nil)
	if want := []string{".kirsch/commands/ok.md"}; !sameList(paths(set), want) {
		t.Errorf("with a symlinked agents directory paths = %q, want only %q", paths(set), want)
	}
	found := false
	for _, w := range warns {
		if strings.Contains(w, "agents directory") && strings.Contains(w, "symlink") {
			found = true
		}
	}
	if !found {
		t.Errorf("no warning for the symlinked agents directory: %q", warns)
	}

	// A symlinked .kirsch skips both directories.
	root2 := t.TempDir()
	write(t, outside, "kirsch/commands/x.md", "x\n")
	if err := os.Symlink(filepath.Join(outside, "kirsch"), filepath.Join(root2, ".kirsch")); err != nil {
		t.Fatal(err)
	}
	if set, _ := Enumerate(root2, nil); len(set) != 0 {
		t.Errorf("a symlinked .kirsch was followed: %v", paths(set))
	}
}

// TestEnumerateMatchesLoaders: the files command.Load and agent.LoadProfiles load
// from a project are all in the covered set, and a loader-refused file is covered
// too (the set is a superset). The loaded names are read back through the
// loaders, so a change to ReadDir's rules moves both together.
func TestEnumerateMatchesLoaders(t *testing.T) {
	root := t.TempDir()
	write(t, root, ".kirsch/commands/alpha.md", "---\ndescription: a\n---\nAlpha\n")
	write(t, root, ".kirsch/commands/Beta.md", "Beta\n")
	write(t, root, ".kirsch/commands/help.md", "shadows a built-in\n")
	write(t, root, ".kirsch/commands/non-ascii.md", "café\n")
	write(t, root, ".kirsch/agents/scout.md", "---\ntools: read_file\n---\nScout.\n")
	write(t, root, ".kirsch/agents/review.md", "shadows the built-in profile\n")

	set, _ := Enumerate(root, nil)
	covered := map[string]bool{}
	for _, f := range set {
		covered[f.Path] = true
	}

	cmds, _ := command.Load("", filepath.Join(root, ".kirsch", "commands"), root, []string{"help"})
	if len(cmds) == 0 {
		t.Fatal("setup: no commands loaded")
	}
	for _, c := range cmds {
		found := false
		for p := range covered {
			if strings.EqualFold(p, ".kirsch/commands/"+c.Name+".md") {
				found = true
			}
		}
		if !found {
			t.Errorf("loaded command %q is not covered: %v", c.Name, covered)
		}
	}
	profiles, _ := agent.LoadProfiles("", filepath.Join(root, ".kirsch", "agents"), root, []string{"read_file"})
	loadedProject := 0
	for _, p := range profiles {
		if p.Source != agent.SourceProject {
			continue
		}
		loadedProject++
		if !covered[".kirsch/agents/"+p.Name+".md"] {
			t.Errorf("loaded profile %q is not covered: %v", p.Name, covered)
		}
	}
	if loadedProject == 0 {
		t.Fatal("setup: no project profile loaded")
	}
	// Superset: refused by a loader, covered here.
	for _, p := range []string{".kirsch/commands/help.md", ".kirsch/commands/non-ascii.md", ".kirsch/agents/review.md"} {
		if !covered[p] {
			t.Errorf("%s (refused by a loader) is not covered", p)
		}
	}
	if len(covered) != 6 {
		t.Errorf("covered %d files, want all 6 .md files: %v", len(covered), covered)
	}
}

// TestEnumerateFileCap: only the first command.MaxCommandFiles .md files of a
// directory are covered, as only they are read by the loaders.
func TestEnumerateFileCap(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < command.MaxCommandFiles+3; i++ {
		write(t, root, ".kirsch/commands/c"+string(rune('a'+i/26))+string(rune('a'+i%26))+".md", "x\n")
	}
	set, warns := Enumerate(root, nil)
	if len(set) != command.MaxCommandFiles {
		t.Errorf("covered %d files, want the cap %d", len(set), command.MaxCommandFiles)
	}
	if len(warns) == 0 {
		t.Error("no warning for the files past the cap")
	}
}

// TestManifestEqualAndCompare: equality is exact on paths and hashes whatever
// the order, and Compare names added, removed and changed files.
func TestManifestEqualAndCompare(t *testing.T) {
	a := Manifest{{"b", "1"}, {"a", "2"}}
	if !a.Equal(Manifest{{"a", "2"}, {"b", "1"}}) {
		t.Error("the same entries in another order are not equal")
	}
	if a.Normalized()[0].Path != "a" {
		t.Error("Normalized does not sort")
	}
	if a[0].Path != "b" {
		t.Error("Normalized changed the original")
	}
	for name, o := range map[string]Manifest{
		"changed": {{"a", "2"}, {"b", "9"}},
		"added":   {{"a", "2"}, {"b", "1"}, {"c", "3"}},
		"removed": {{"a", "2"}},
		"renamed": {{"a", "2"}, {"c", "1"}},
		"empty":   nil,
	} {
		if a.Equal(o) {
			t.Errorf("%s: equal", name)
		}
	}
	d := Compare(Manifest{{"keep", "1"}, {"gone", "2"}, {"edit", "3"}}, Manifest{{"keep", "1"}, {"edit", "4"}, {"new2", "5"}, {"new1", "6"}})
	if !sameList(d.Added, []string{"new1", "new2"}) || !sameList(d.Removed, []string{"gone"}) || !sameList(d.Changed, []string{"edit"}) {
		t.Errorf("Compare = %+v", d)
	}
	if d.Empty() {
		t.Error("a diff with changes is Empty")
	}
	if got, want := d.String(), "added new1, new2; removed gone; changed edit"; got != want {
		t.Errorf("String = %q, want %q", got, want)
	}
	if !Compare(a, a).Empty() || Compare(a, a).String() != "no change" {
		t.Error("an identical pair is not an empty diff")
	}
	if got := d.Render(func(s string) string { return "<" + s + ">" }); !strings.Contains(got, "<gone>") {
		t.Errorf("Render ignored the quote function: %q", got)
	}
}
