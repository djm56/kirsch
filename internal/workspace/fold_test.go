package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/cases"
)

// The denylist compares names after full Unicode case folding. These tests
// derive the spellings from the Unicode tables (golang.org/x/text/cases) rather
// than listing a few by hand, so a code point the tables fold to a letter of a
// denied name is covered without anyone having to know about it.
//
// CI runs on Linux, whose filesystems are case-sensitive: there a folded
// spelling is a different file, so the subtests that show the filesystem
// resolving it to the denied file skip. The refusal assertions do not depend on
// the filesystem and run everywhere, so a regression from full folding to
// strings.ToLower or to byte comparison still fails CI through them.

// foldedSpellings maps each lower-case ASCII string of one to three bytes to
// every other string that case-folds to it: the upper-case ASCII letter and
// each single code point whose full case folding is that string (U+017F, long
// s, folds to s; U+212A, Kelvin sign, folds to k; U+FB06, the st ligature,
// folds to st). Built once from the tables over every code point.
var foldedSpellings = func() map[string][]string {
	m := map[string][]string{}
	fold := cases.Fold()
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		s := string(r)
		f := fold.String(s)
		if f == s || len(f) > 3 {
			continue
		}
		ascii := true
		for i := 0; i < len(f); i++ {
			if f[i] >= utf8.RuneSelf {
				ascii = false
			}
		}
		if ascii {
			m[f] = append(m[f], s)
		}
	}
	return m
}()

// spellings returns every spelling of the ASCII string name that folds to it:
// name itself, and every way of replacing a one- to three-byte run of it by a
// string in foldedSpellings.
func spellings(name string) []string {
	if name == "" {
		return []string{""}
	}
	var out []string
	for k := 1; k <= 3 && k <= len(name); k++ {
		heads := []string{}
		if k == 1 {
			heads = append(heads, name[:1])
		}
		heads = append(heads, foldedSpellings[name[:k]]...)
		for _, h := range heads {
			for _, tail := range spellings(name[k:]) {
				out = append(out, h+tail)
			}
		}
	}
	return out
}

// TestFoldedSpellingsGeneratorIsNotVacuous is the control for the property test
// below: the generator must produce the spellings the APFS probe found to open
// the real file (long s, Kelvin sign) and the ASCII upper case, or the property
// proves nothing.
func TestFoldedSpellingsGeneratorIsNotVacuous(t *testing.T) {
	for name, wants := range map[string][]string{
		".kirsch": {".kirsch", ".kir\u017fch", ".KIRSCH", ".\u212aIR\u017fCH"},
		"key":     {"key", "\u212aey", "KEY"},
		"st":      {"st", "\ufb06"}, // a ligature: one code point for two letters
	} {
		got := map[string]bool{}
		for _, s := range spellings(name) {
			got[s] = true
		}
		for _, w := range wants {
			if !got[w] {
				t.Errorf("spellings(%q) lacks %q (has %d)", name, w, len(got))
			}
		}
	}
}

// TestDenyEntriesAreFoldedASCII pins what foldName's docblock relies on: every
// denylist entry is ASCII and already in folded form, so comparing a folded
// name against the entry as written is comparing folded forms on both sides.
func TestDenyEntriesAreFoldedASCII(t *testing.T) {
	for _, e := range append(append([]string{}, denyPrefixes...), denyPatterns...) {
		for i := 0; i < len(e); i++ {
			if e[i] >= utf8.RuneSelf {
				t.Errorf("deny entry %q is not ASCII", e)
			}
		}
		if f := cases.Fold().String(e); f != e {
			t.Errorf("deny entry %q folds to %q; write it folded", e, f)
		}
	}
}

// TestCheckDenylistRefusesEveryFoldedSpelling calls checkDenylist directly. Its
// property: any path whose segment, or whose base name, folds to a denied name
// is refused. The spellings are generated (see spellings), every one of each
// name. The controls are the same names with a letter added, generated the same
// way, which must be allowed, so a check that refused everything would fail.
func TestCheckDenylistRefusesEveryFoldedSpelling(t *testing.T) {
	type row struct {
		name   string // the ASCII name whose spellings are generated
		path   func(spelling string) string
		denied bool
	}
	rows := []row{
		{".kirsch", func(s string) string { return s + "/config.toml" }, true},
		{".kirsch", func(s string) string { return "sub/" + s + "/x" }, true},
		{".git", func(s string) string { return s + "/config" }, true},
		{".env", func(s string) string { return s }, true},
		{".env", func(s string) string { return "sub/" + s + ".local" }, true},
		{"key", func(s string) string { return "server." + s }, true},
		{"pem", func(s string) string { return "certs/server." + s }, true},
		{"id_rsa.key", func(s string) string { return s }, true},
		{".ssh", func(s string) string { return s + "/config" }, true},
		{".ssh", func(s string) string { return "sub/" + s + "/known_hosts" }, true},
		{"id_rsa", func(s string) string { return s }, true},
		{"id_ed25519", func(s string) string { return "sub/" + s }, true},
		// Controls: one letter more, so no spelling folds to a denied name.
		{".sshx", func(s string) string { return s + "/config" }, false},
		{"id_rsax", func(s string) string { return s }, false},
		{".kirschx", func(s string) string { return s + "/config.toml" }, false},
		{".gitx", func(s string) string { return s + "/config" }, false},
		{".envx", func(s string) string { return s }, false},
		{"keyx", func(s string) string { return "server." + s }, false},
	}
	for _, r := range rows {
		all := spellings(r.name)
		if len(all) < 2 {
			t.Fatalf("spellings(%q) = %q: nothing to test", r.name, all)
		}
		bad := 0
		for _, s := range all {
			p := r.path(s)
			err := checkDenylist(p)
			if r.denied && !IsViolation(err) {
				bad++
				if bad <= 5 {
					t.Errorf("checkDenylist(%q) = %v, want a violation: it folds to %q", p, err, r.path(r.name))
				}
			}
			if !r.denied && err != nil {
				bad++
				if bad <= 5 {
					t.Errorf("control: checkDenylist(%q) = %v, want nil", p, err)
				}
			}
		}
		if bad > 5 {
			t.Errorf("%s: %d of %d spellings wrong (first five shown)", r.name, bad, len(all))
		}
	}
}

// TestCheckDenylistRefusesUpperCaseTableSpellings calls checkDenylist directly.
// The denylist compares names by pathkey.Key, whose upper-case pass makes the
// dotless ı (U+0131) one with i, as an upper-case-table filesystem (exFAT, FAT,
// NTFS) may; full folding alone keeps them apart. Each denied name holding an i
// is refused in that spelling. The control is an allowed name with a dotless ı.
func TestCheckDenylistRefusesUpperCaseTableSpellings(t *testing.T) {
	for _, p := range []string{".gıt/config", ".kırsch/config.toml", "ıd_rsa", "sub/ıd_ed25519", ".GıT/hooks/pre-commit"} {
		if err := checkDenylist(p); !IsViolation(err) {
			t.Errorf("checkDenylist(%q) = %v, want a violation", p, err)
		}
	}
	if err := checkDenylist("dır/a.go"); err != nil {
		t.Errorf("control: checkDenylist(dır/a.go) = %v, want nil", err)
	}
}

// TestResolveRefusesFoldedSpellingsOfRealFiles drives Resolve, the entry point
// every tool calls, against a workspace holding a real .kirsch/config.toml and a
// real server.key. Each folded spelling is refused. Where the filesystem folds
// names (APFS, the macOS default), a subtest first shows that the spelling opens
// the denied file through the os package, so the refusal is what stands between
// the spelling and the secret; on a case-sensitive filesystem that subtest
// skips. The control is an allowed file beside them, which Resolve accepts.
func TestResolveRefusesFoldedSpellingsOfRealFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".kirsch"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		".kirsch/config.toml": "secret-config",
		"server.key":          "secret-key",
		".env":                "secret-env",
		"server.txt":          "public",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := newWorkspace(root, false)
	if err != nil {
		t.Fatal(err)
	}

	rows := []struct{ spelling, real string }{
		{".kir\u017fch/config.toml", ".kirsch/config.toml"}, // long s
		{".KIR\u017fCH/config.toml", ".kirsch/config.toml"},
		{"server.\u212aey", "server.key"}, // Kelvin sign
		{"server.\u212aEY", "server.key"},
		{".ENV", ".env"},
	}
	for _, r := range rows {
		t.Run(r.spelling, func(t *testing.T) {
			t.Run("the filesystem opens the denied file", func(t *testing.T) {
				body, err := os.ReadFile(filepath.Join(root, r.spelling))
				if err != nil {
					// CI is Linux-only: this skips there, and the refusal below
					// is what still runs.
					t.Skipf("this filesystem does not resolve %q to %q: %v", r.spelling, r.real, err)
				}
				if string(body) != files[r.real] {
					t.Fatalf("%q read %q, want the content of %q", r.spelling, body, r.real)
				}
			})
			if _, err := ws.Resolve(r.spelling); !IsViolation(err) {
				t.Errorf("Resolve(%q) = %v, want a violation: it folds to %q", r.spelling, err, r.real)
			}
		})
	}
	if _, err := ws.Resolve("server.txt"); err != nil {
		t.Errorf("control: Resolve(server.txt) = %v, want it allowed", err)
	}
}

// TestWalkHidesFoldedSpellingsOnDisk calls Walk with IncludeHidden on a tree
// whose entries are named with folded spellings on disk: a folder .kirſch
// holding config.toml, a file server.Key (Kelvin sign) and a file .ENV. None is
// listed, and nothing under the folder is listed. walkDir's built-in ignore
// compares names byte for byte, so it is checkDenylist that removes them. The
// controls, server.txt and .hidden, are listed by the same walk.
func TestWalkHidesFoldedSpellingsOnDisk(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".kir\u017fch")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".kir\u017fch/config.toml", "server.\u212aey", ".ENV", "server.txt", ".hidden"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := newWorkspace(root, false)
	if err != nil {
		t.Fatal(err)
	}
	got := walkAll(t, ws, ".", WalkOptions{MaxDepth: -1, IncludeHidden: true})
	joined := strings.Join(got, "\n")
	for _, bad := range []string{"\u017f", "\u212a", ".ENV", "config.toml"} {
		if strings.Contains(joined, bad) {
			t.Errorf("walk listed a denied entry (%q):\n%s", bad, joined)
		}
	}
	for _, want := range []string{"server.txt", ".hidden"} {
		if !strings.Contains(joined, want) {
			t.Errorf("control: walk did not list %s:\n%s", want, joined)
		}
	}
}
