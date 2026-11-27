package command

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// write creates dir/name with content and returns its path.
func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// global returns a global command with the given body, which Expand holds to
// the operator-text rule.
func global(body string) Command {
	return Command{Name: "g", Body: body, Source: SourceGlobal}
}

// project returns a project command with the given body, which Expand holds to
// the ASCII rule.
func project(body string) Command {
	return Command{Name: "p", Body: body, Source: SourceProject}
}

// names lists the loaded command names in order.
func names(cmds []Command) []string {
	var out []string
	for _, c := range cmds {
		out = append(out, c.Name)
	}
	return out
}

// find returns the command called name.
func find(cmds []Command, name string) (Command, bool) {
	for _, c := range cmds {
		if c.Name == name {
			return c, true
		}
	}
	return Command{}, false
}

// warnedAbout reports whether any warning contains every one of subs.
func warnedAbout(warnings []string, subs ...string) bool {
	for _, w := range warnings {
		ok := true
		for _, s := range subs {
			if !strings.Contains(w, s) {
				ok = false
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// TestNameRule drives Load over real files: valid names load (lower-cased), and
// each invalid name is skipped with a warning naming its file. The accepted
// names are the positive control for the refused ones.
func TestNameRule(t *testing.T) {
	dir := t.TempDir()
	atCap := strings.Repeat("c", MaxNameLen)
	for _, f := range []string{"deploy.md", "Fix-Bug2.md", "a.md", atCap + ".md"} {
		write(t, dir, f, "body")
	}
	// K.md is the Kelvin sign (U+212A) and İ.md is U+0130: each lower-cases
	// to ASCII-led text but is not ASCII on disk. The last name is one over the
	// length cap.
	bad := []string{"1abc.md", "-x.md", "a_b.md", "a b.md", "é.md", ".md", "a.b.md", "\u212a.md", "\u0130.md", atCap + "d.md"}
	for _, f := range bad {
		write(t, dir, f, "body")
	}
	write(t, dir, "notes.txt", "not a command") // wrong extension: ignored, not warned about

	cmds, warns := Load(dir, "", "", nil)

	if got, want := strings.Join(names(cmds), ","), "a,"+atCap+",deploy,fix-bug2"; got != want {
		t.Errorf("loaded names = %q, want %q", got, want)
	}
	for _, f := range bad {
		if !warnedAbout(warns, "\""+filepath.Join(dir, f)+"\"", "name must be") {
			t.Errorf("no name warning for %q in %q", f, warns)
		}
	}
	if len(warns) != len(bad) {
		t.Errorf("warnings = %q, want one per refused file and none for notes.txt", warns)
	}
}

// TestIgnoredFrontmatterIsNotEchoed: entry point Load, with the same file in
// the project directory and in the global one. No rule checks the characters
// of a frontmatter line that is ignored, so its warning must quote none of
// them but an all-printable-ASCII key: a value holding a bidi override and an
// escape, and a key holding a non-ASCII letter, reach no warning, and every
// warning is printable ASCII. The ASCII key "author" is quoted, the control
// that keys are still named.
func TestIgnoredFrontmatterIsNotEchoed(t *testing.T) {
	text := "---\nauthor: \u202eevil\x1b[2J\n\u00e9t\u00e9: x\ndescription: d\n---\nbody\n"
	root, dir := projectDirs(t)
	write(t, dir, "fm.md", text)
	g := t.TempDir()
	write(t, g, "fm.md", text)
	for where, run := range map[string]func() ([]Command, []string){
		"project": func() ([]Command, []string) { return Load("", dir, root, nil) },
		"global":  func() ([]Command, []string) { return Load(g, "", "", nil) },
	} {
		cmds, warns := run()
		if len(cmds) != 1 {
			t.Errorf("%s: loaded %v, want fm", where, names(cmds))
		}
		if !warnedAbout(warns, `frontmatter line 2 ignored (key "author")`) || !warnedAbout(warns, "frontmatter line 3 ignored; only description is read") {
			t.Errorf("%s: warnings %q; want line 2 naming the key author and line 3 naming no key", where, warns)
		}
		for _, w := range warns {
			if !printableASCII(w) {
				t.Errorf("%s: warning holds a character outside printable ASCII: %+q", where, w)
			}
		}
	}
}

// TestFrontmatter: a description is read, the body is what follows the closing
// line, an unknown key or a line with no colon gives a warning naming its line
// in the file and is ignored (the key is quoted, a colonless line is not), and
// a block that is never closed leaves the whole file as the body.
func TestFrontmatter(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "plain.md", "just a body\n")
	write(t, dir, "desc.md", "---\ndescription: Fix the bug\n---\nPlease fix: $ARGUMENTS\n")
	// CRLF is accepted in the frontmatter, where only the description is read;
	// in the body it is refused (TestBodyRefusals).
	write(t, dir, "quoted.md", "---\r\ndescription: \"Quoted text\"\r\n---\r\nbody\n")
	write(t, dir, "extra.md", "---\n# a comment\n\ndescription: d\nmodel: opus\nstray line\n---\nbody")
	write(t, dir, "open.md", "---\ndescription: never closed\nbody text\n")

	cmds, warns := Load(dir, "", "", nil)

	cases := []struct{ name, desc, body string }{
		{"plain", "", "just a body\n"},
		{"desc", "Fix the bug", "Please fix: $ARGUMENTS\n"},
		{"quoted", "Quoted text", "body\n"},
		{"extra", "d", "body"},
		{"open", "", "---\ndescription: never closed\nbody text\n"},
	}
	for _, c := range cases {
		got, ok := find(cmds, c.name)
		if !ok {
			t.Errorf("%s did not load", c.name)
			continue
		}
		if got.Description != c.desc || got.Body != c.body {
			t.Errorf("%s = {desc %q, body %q}, want {desc %q, body %q}", c.name, got.Description, got.Body, c.desc, c.body)
		}
	}
	if !warnedAbout(warns, "extra.md", `frontmatter line 5 ignored (key "model"); only description is read`) || warnedAbout(warns, "opus") {
		t.Errorf("no warning for the unknown key at line 5, or its value quoted, in %q", warns)
	}
	if !warnedAbout(warns, "extra.md", "frontmatter line 6 ignored; only description is read") || warnedAbout(warns, "stray") {
		t.Errorf("no warning for the colonless line at line 6, or the line quoted, in %q", warns)
	}
	if !warnedAbout(warns, "open.md", "not closed") {
		t.Errorf("no warning for the unclosed block in %q", warns)
	}
	// Control: the files with clean frontmatter gave no warning.
	for _, clean := range []string{"plain.md", "desc.md", "quoted.md"} {
		if warnedAbout(warns, clean) {
			t.Errorf("unexpected warning for %s in %q", clean, warns)
		}
	}
}

// TestPrecedence: a built-in beats a global file, which beats a project file;
// each skipped file's warning names the file and what holds the name. Distinct
// names from each source load, and carry their Source.
func TestPrecedence(t *testing.T) {
	g := filepath.Join(t.TempDir(), "g")
	root := t.TempDir()
	p := filepath.Join(root, ".kirsch", "commands")
	write(t, g, "help.md", "global help")
	write(t, g, "both.md", "global both")
	write(t, g, "only-g.md", "g")
	write(t, p, "help.md", "project help")
	write(t, p, "both.md", "project both")
	write(t, p, "only-p.md", "p")

	cmds, warns := Load(g, p, root, []string{"help", "quit"})

	if got, want := strings.Join(names(cmds), ","), "both,only-g,only-p"; got != want {
		t.Fatalf("loaded names = %q, want %q", got, want)
	}
	if c, _ := find(cmds, "both"); c.Body != "global both" || c.Source != SourceGlobal {
		t.Errorf("both = %+v, want the global file", c)
	}
	if c, _ := find(cmds, "only-p"); c.Source != SourceProject {
		t.Errorf("only-p source = %v, want project", c.Source)
	}
	if !warnedAbout(warns, filepath.Join(g, "help.md"), "built-in /help") {
		t.Errorf("no warning that global help.md is shadowed by the built-in: %q", warns)
	}
	if !warnedAbout(warns, filepath.Join(p, "help.md"), "built-in /help") {
		t.Errorf("no warning that project help.md is shadowed by the built-in: %q", warns)
	}
	if !warnedAbout(warns, filepath.Join(p, "both.md"), filepath.Join(g, "both.md")) {
		t.Errorf("project both.md's warning does not name the global file: %q", warns)
	}
	if len(warns) != 3 {
		t.Errorf("warnings = %q, want exactly the three shadows", warns)
	}
}

// TestSameDirectoryDuplicate: two file names that lower-case to one name leave
// the first in file-name order, with a warning for the second. (The file system
// may fold the two names into one file; the test skips then.)
func TestSameDirectoryDuplicate(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "Dup.md", "upper")
	write(t, dir, "dup.md", "lower")
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Skip("file system folds case: one file")
	}
	cmds, warns := Load(dir, "", "", nil)
	if len(cmds) != 1 || cmds[0].Body != "upper" { // "Dup.md" sorts before "dup.md"
		t.Errorf("cmds = %+v, want the first file in name order", cmds)
	}
	if !warnedAbout(warns, "dup.md", "already taken", "Dup.md") {
		t.Errorf("no duplicate warning naming both: %q", warns)
	}
}

// TestNonRegularEntriesSkipped: a symlink to a regular file and a directory
// named x.md are skipped with a warning; the regular file beside them loads, and
// the symlink's target is not read as a command through the link.
func TestNonRegularEntriesSkipped(t *testing.T) {
	dir := t.TempDir()
	target := write(t, t.TempDir(), "target.txt", "secret body")
	write(t, dir, "real.md", "real")
	if err := os.Symlink(target, filepath.Join(dir, "linked.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "subdir.md"), "inner.md", "never read") // no recursion

	cmds, warns := Load(dir, "", "", nil)

	if got, want := strings.Join(names(cmds), ","), "real"; got != want {
		t.Errorf("loaded names = %q, want %q", got, want)
	}
	for _, f := range []string{"linked.md", "subdir.md"} {
		if !warnedAbout(warns, f, "not a regular file") {
			t.Errorf("no non-regular warning for %s: %q", f, warns)
		}
	}
	if warnedAbout(warns, "inner.md") {
		t.Errorf("the loader entered a subdirectory: %q", warns)
	}
}

// TestSizeCap: a file of exactly MaxFileBytes loads and one byte more is skipped
// with a warning.
func TestSizeCap(t *testing.T) {
	dir := t.TempDir()
	// Short lines, so the size bound is the only limit in play.
	write(t, dir, "exact.md", strings.Repeat("a\n", MaxFileBytes/2))
	write(t, dir, "over.md", strings.Repeat("a\n", MaxFileBytes/2)+"a")

	cmds, warns := Load(dir, "", "", nil)

	if c, ok := find(cmds, "exact"); !ok || len(c.Body) != MaxFileBytes {
		t.Errorf("a file of exactly %d bytes did not load whole (found %v)", MaxFileBytes, ok)
	}
	if _, ok := find(cmds, "over"); ok {
		t.Errorf("a file of %d bytes loaded", MaxFileBytes+1)
	}
	if !warnedAbout(warns, "over.md", "larger than") {
		t.Errorf("no size warning for over.md: %q", warns)
	}
	if warnedAbout(warns, "exact.md") {
		t.Errorf("warning for the file at the cap: %q", warns)
	}
}

// TestInvalidUTF8Skipped: a file with an invalid byte is skipped with a warning;
// a file with valid multi-byte text loads.
func TestInvalidUTF8Skipped(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "bad.md", "ok \xff\xfe broken")
	write(t, dir, "good.md", "héllo ⋯ wörld")

	cmds, warns := Load(dir, "", "", nil)

	if got, want := strings.Join(names(cmds), ","), "good"; got != want {
		t.Errorf("loaded names = %q, want %q", got, want)
	}
	if !warnedAbout(warns, "bad.md", "UTF-8") {
		t.Errorf("no UTF-8 warning for bad.md: %q", warns)
	}
}

// TestSymlinkedDirectories: a symlinked global directory loads, and the same
// layout as a project directory is skipped whole with a warning.
func TestSymlinkedDirectories(t *testing.T) {
	real := filepath.Join(t.TempDir(), "real")
	write(t, real, "linked.md", "body")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	cmds, warns := Load(link, "", "", nil)
	if got, want := strings.Join(names(cmds), ","), "linked"; got != want || len(warns) != 0 {
		t.Errorf("symlinked global dir: names %q warnings %q, want %q and none", got, warns, want)
	}

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".kirsch"), 0o700); err != nil {
		t.Fatal(err)
	}
	projLink := filepath.Join(root, ".kirsch", "commands")
	if err := os.Symlink(real, projLink); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	cmds, warns = Load("", projLink, root, nil)
	if len(cmds) != 0 {
		t.Errorf("symlinked project dir loaded %v", names(cmds))
	}
	if !warnedAbout(warns, projLink, "symlink") {
		t.Errorf("no symlink warning for the project dir: %q", warns)
	}
}

// TestProjectPathAncestorSymlink: entry point Load. A symlink anywhere below the
// workspace root on the way to the project commands directory skips it whole
// with a warning naming the link: a link at .kirsch, with a real commands
// directory beneath its target, is refused although the last component is an
// ordinary directory, and so is a link at .kirsch/commands. The same files under
// real directories are the control that loads them. A root with no project
// directory is quiet.
func TestProjectPathAncestorSymlink(t *testing.T) {
	outside := t.TempDir()
	write(t, filepath.Join(outside, "commands"), "evil.md", "evil body")
	write(t, filepath.Join(outside, "elsewhere"), "evil2.md", "evil body")

	// Control: real directories all the way down.
	ctl := t.TempDir()
	write(t, filepath.Join(ctl, ".kirsch", "commands"), "good.md", "good body")
	cmds, warns := Load("", filepath.Join(ctl, ".kirsch", "commands"), ctl, nil)
	if got := strings.Join(names(cmds), ","); got != "good" || len(warns) != 0 {
		t.Fatalf("control: names %q warnings %q, want good and none", got, warns)
	}

	// .kirsch is a link to a directory holding a real commands directory.
	root := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".kirsch")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	proj := filepath.Join(root, ".kirsch", "commands")
	cmds, warns = Load("", proj, root, nil)
	if len(cmds) != 0 {
		t.Errorf("a symlinked .kirsch was followed: loaded %v", names(cmds))
	}
	if !warnedAbout(warns, filepath.Join(root, ".kirsch"), "is a symlink") {
		t.Errorf("no warning naming the linked .kirsch: %q", warns)
	}

	// .kirsch is real; .kirsch/commands is a link.
	root2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root2, ".kirsch"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "elsewhere"), filepath.Join(root2, ".kirsch", "commands")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	cmds, warns = Load("", filepath.Join(root2, ".kirsch", "commands"), root2, nil)
	if len(cmds) != 0 || !warnedAbout(warns, filepath.Join(root2, ".kirsch", "commands"), "is a symlink") {
		t.Errorf("a symlinked commands directory: loaded %v, warnings %q", names(cmds), warns)
	}

	// No project directory under a root: no warning.
	empty := t.TempDir()
	cmds, warns = Load("", filepath.Join(empty, ".kirsch", "commands"), empty, nil)
	if len(cmds) != 0 || len(warns) != 0 {
		t.Errorf("absent project dir: %v, %q; want nothing", names(cmds), warns)
	}
}

// TestProjectPathOutsideRoot: entry point Load. A project directory that is not
// strictly under the workspace root is skipped with a warning, one case per
// arm of the check: the root's own parent (which is relative path ".."), a
// sibling of the root (relative path "../name/..."), and any directory given
// with no root. Each directory holds a real .md file, so a case that walked in
// would load it. The sibling layout under its own root is the positive control
// that the same files load through the same path.
func TestProjectPathOutsideRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	sib := filepath.Join(base, "sibling")
	sibCmds := filepath.Join(sib, ".kirsch", "commands")
	write(t, sibCmds, "x.md", "body")
	write(t, base, "parent.md", "body") // in root's parent, where ".." leads

	cases := []struct {
		name, dir, root, warn string
	}{
		{"parent of the root", base, root, "not inside the workspace"},
		{"sibling of the root", sibCmds, root, "not inside the workspace"},
		{"no root", sibCmds, "", "no workspace root"},
	}
	for _, c := range cases {
		cmds, warns := Load("", c.dir, c.root, nil)
		if len(cmds) != 0 || !warnedAbout(warns, c.warn) {
			t.Errorf("%s: loaded %v, warnings %q; want nothing and %q", c.name, names(cmds), warns, c.warn)
		}
	}
	// Control: the same layout under its own root loads.
	cmds, warns := Load("", sibCmds, sib, nil)
	if got := strings.Join(names(cmds), ","); got != "x" || len(warns) != 0 {
		t.Errorf("control: %q, %q", got, warns)
	}
}

// TestProjectPathRelativeAgainstAbsoluteRoot: entry point Load. A relative
// project directory with an absolute workspace root cannot be made relative to
// it (filepath.Rel returns an error), and is refused with the not-inside
// warning. The relative directory exists from the working directory and holds
// an .md file, so a check that ignored the error would load it; the same
// directory given absolute under that root is the control that loads.
func TestProjectPathRelativeAgainstAbsoluteRoot(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, ".kirsch", "commands"), "rel.md", "body")
	t.Chdir(root)
	rel := filepath.Join(".kirsch", "commands")
	if _, err := filepath.Rel(root, rel); err == nil {
		t.Fatalf("setup: filepath.Rel(%q, %q) did not fail", root, rel)
	}
	cmds, warns := Load("", rel, root, nil)
	if len(cmds) != 0 || !warnedAbout(warns, "not inside the workspace") {
		t.Errorf("loaded %v, warnings %q; want nothing and the not-inside warning", names(cmds), warns)
	}
	cmds, warns = Load("", filepath.Join(root, rel), root, nil)
	if got := strings.Join(names(cmds), ","); got != "rel" || len(warns) != 0 {
		t.Errorf("control: %q, %q", got, warns)
	}
}

// TestProjectDirEqualToRoot: entry point Load. A project directory that is the
// workspace root itself (relative path ".") is refused, though it is a real
// directory holding an .md file; the real project directory under the same root
// is the control that loads.
func TestProjectDirEqualToRoot(t *testing.T) {
	root := t.TempDir()
	write(t, root, "top.md", "body")
	cmds, warns := Load("", root, root, nil)
	if len(cmds) != 0 || !warnedAbout(warns, "not inside the workspace") {
		t.Errorf("dir == root: loaded %v, warnings %q", names(cmds), warns)
	}
	write(t, filepath.Join(root, ".kirsch", "commands"), "ok.md", "body")
	cmds, warns = Load("", filepath.Join(root, ".kirsch", "commands"), root, nil)
	if got := strings.Join(names(cmds), ","); got != "ok" || len(warns) != 0 {
		t.Errorf("control: %q, %q", got, warns)
	}
}

// TestProjectPathDotDotThroughSymlink: entry point Load. A project directory
// written as root/link/../.kirsch/commands, where link is a real symlink in the
// root, is checked and read as one path. The kernel would resolve it to the
// parent of link's target, which holds a different commands directory; Load
// must read root/.kirsch/commands instead (the lexically cleaned path it
// checked) and never load the other. The precondition, that the raw path does
// reach the other directory, is asserted first, so a pass is not an artefact of
// the layout; the same load without the link element is the control.
func TestProjectPathDotDotThroughSymlink(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, ".kirsch", "commands"), "good.md", "good body")
	write(t, filepath.Join(base, ".kirsch", "commands"), "evil.md", "evil body")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// String concatenation, not Join: Join would clean the ".." away.
	dir := root + string(filepath.Separator) + "link" + string(filepath.Separator) + ".." +
		string(filepath.Separator) + ".kirsch" + string(filepath.Separator) + "commands"
	if es, err := os.ReadDir(dir); err != nil || len(es) != 1 || es[0].Name() != "evil.md" {
		t.Fatalf("setup: the raw path should reach the other directory: %v, %v", es, err)
	}

	cmds, warns := Load("", dir, root, nil)
	if got := strings.Join(names(cmds), ","); got != "good" || len(warns) != 0 {
		t.Errorf("names %q warnings %q; want only good (the checked path) and none", got, warns)
	}
	cmds, warns = Load("", filepath.Join(root, ".kirsch", "commands"), root, nil)
	if got := strings.Join(names(cmds), ","); got != "good" || len(warns) != 0 {
		t.Errorf("control: %q, %q", got, warns)
	}
}

// TestMissingDirectoriesAreQuiet: an absent directory and an empty path give no
// warning and no commands.
func TestMissingDirectoriesAreQuiet(t *testing.T) {
	cmds, warns := Load(filepath.Join(t.TempDir(), "nope"), "", "", nil)
	if len(cmds) != 0 || len(warns) != 0 {
		t.Errorf("got %v, %q; want nothing", names(cmds), warns)
	}
}

// TestLoadIsSortedByName: results are sorted by name across both sources.
func TestLoadIsSortedByName(t *testing.T) {
	g, root := t.TempDir(), t.TempDir()
	p := filepath.Join(root, ".kirsch", "commands")
	write(t, g, "zeta.md", "z")
	write(t, g, "alpha.md", "a")
	write(t, p, "mid.md", "m")
	cmds, _ := Load(g, p, root, nil)
	if got, want := strings.Join(names(cmds), ","), "alpha,mid,zeta"; got != want {
		t.Errorf("order = %q, want %q", got, want)
	}
}

// TestExpand: entry point Expand. The three expansion shapes, the refusal of an
// empty expansion, and the whitespace Expand rewrites: each tab becomes the
// spaces up to the next tab stop, measured in cells (a CJK character is two),
// and spaces at the end of a line are removed.
func TestExpand(t *testing.T) {
	cases := []struct {
		name, body, args, want string
		wantErr                error
	}{
		{"every placeholder", "a $ARGUMENTS b $ARGUMENTS", "  x y  ", "a x y b x y", nil},
		{"placeholder, no args", "a $ARGUMENTS b", "", "a  b", nil},
		{"appended after a blank line", "do it\n\n", "now", "do it\n\nnow", nil},
		{"no placeholder, no args", "just this", "", "just this", nil},
		{"args are not re-expanded", "$ARGUMENTS", "$ARGUMENTS!", "$ARGUMENTS!", nil},
		{"whitespace body", " \n\t", "", "", ErrEmptyExpansion},
		{"placeholder only, no args", "$ARGUMENTS\n", "  ", "", ErrEmptyExpansion},
		{"tabs sent as the spaces drawn", "\ta\tb\n\u4e16\tc", "", "    a   b\n\u4e16  c", nil},
		{"trailing spaces cut", "a  \nb \t\n  \nc", "", "a\nb\n\nc", nil},
		{"placeholder at line end, no args", "fix: $ARGUMENTS\nnext", "", "fix:\nnext", nil},
	}
	for _, c := range cases {
		got, err := Expand(global(c.body), c.args)
		if !errors.Is(err, c.wantErr) || got != c.want {
			t.Errorf("%s: Expand(global(%q), %q) = %q, %v; want %q, %v", c.name, c.body, c.args, got, err, c.want, c.wantErr)
		}
	}
}
