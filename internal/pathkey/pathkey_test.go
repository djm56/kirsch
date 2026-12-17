package pathkey

import (
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

// TestKeyMergesSpellingsOfOneFile is filesystem-independent: each pair is two
// spellings that a supported filesystem may resolve to one file, and Key gives
// both the same key. The NFC and NFD pair is the C-1 case of plan amendment 119
// (15); the input strings are checked to really be in the two forms, so a test
// file saved in one form by an editor cannot make the pair vacuous.
func TestKeyMergesSpellingsOfOneFile(t *testing.T) {
	const nfc, nfd = "café.go", "café.go"
	if !norm.NFC.IsNormalString(nfc) || norm.NFD.IsNormalString(nfc) || !norm.NFD.IsNormalString(nfd) || nfc == nfd {
		t.Fatalf("setup: %q and %q are not an NFC and NFD pair", nfc, nfd)
	}
	pairs := []struct{ name, a, b string }{
		{"NFC and NFD", nfc, nfd},
		{"NFC and NFD in a folder", "sub/" + nfc, "sub/" + nfd},
		{"NFD upper case and NFC lower case", "CAFÉ.GO", nfc},
		{"ASCII case", "Small.go", "small.go"},
		{"long s", "ſmall.go", "small.go"},
		{"Kelvin sign", "Key", "key"},
		{"dotless i, which an upper-case table makes I", "ı.go", "i.go"},
		{"a ligature, by full folding", "ﬁle", "file"},
		{"marks in two canonical orders", "ạ́", "ạ́"},
	}
	for _, p := range pairs {
		if ka, kb := Key(p.a), Key(p.b); ka != kb {
			t.Errorf("%s: Key(%q) = %q, Key(%q) = %q, want one key", p.name, p.a, ka, p.b, kb)
		}
	}
}

// TestKeyKeepsDifferentNamesApart is the control: names that are different
// files everywhere get different keys, so a Key that merged everything would
// fail. A fullwidth letter, a compatibility form no supported filesystem merges
// with its ASCII letter, is kept apart on purpose (see Key).
func TestKeyKeepsDifferentNamesApart(t *testing.T) {
	pairs := []struct{ a, b string }{
		{"a.go", "b.go"},
		{"café.go", "cafe.go"},
		{"sub/a.go", "a.go"},
		{"ａ.go", "a.go"},
	}
	for _, p := range pairs {
		if Key(p.a) == Key(p.b) {
			t.Errorf("Key(%q) == Key(%q) = %q, want different keys", p.a, p.b, Key(p.a))
		}
	}
}

// TestKeyWorksSegmentBySegment pins what Key's docblock says: the key of a path
// is the keys of its segments joined by the separator, so a caller may key a
// whole path or one segment and compare the two.
func TestKeyWorksSegmentBySegment(t *testing.T) {
	for _, p := range []string{"Café/SUB/x.go", "café/ı/K.go", "a/b/c"} {
		segs := strings.Split(p, "/")
		for i, s := range segs {
			segs[i] = Key(s)
		}
		if got, want := Key(p), strings.Join(segs, "/"); got != want {
			t.Errorf("Key(%q) = %q, joined segment keys = %q", p, got, want)
		}
	}
}
