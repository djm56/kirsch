package clipboard

import "testing"

// TestStripANSIMatchesRegexp holds StripANSI's no-escape fast path to the
// regexp it skips: every case must give what ansiRe.ReplaceAllString gives, and
// the stated want as well, so the reference and the expectation cannot drift
// together. The cases sit either side of the fast path's test — a string with an
// ESC, a string with U+009B, a bare 0x9B byte (not that code point, so kept),
// and text with neither.
func TestStripANSIMatchesRegexp(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"plain text", "plain text, tabs\tand\nnewlines", "plain text, tabs\tand\nnewlines"},
		{"plain non-ASCII", "héllo ✓ wörld", "héllo ✓ wörld"},
		{"ESC CSI", "a\x1b[31mb\x1b[0m", "ab"},
		{"ESC OSC", "a\x1b]0;title\x07b", "ab"},
		{"ESC charset", "a\x1b(Bb", "ab"},
		{"lone ESC kept", "a\x1bb", "a\x1bb"},
		{"U+009B CSI", "a\u009b31mb", "ab"},
		{"U+009B with no final byte kept", "a\u009b", "a\u009b"},
		{"bare 0x9B byte kept", "a\x9b31mb", "a\x9b31mb"},
		{"bare 0x9B byte beside a real ESC", "\x9b1m\x1b[0m", "\x9b1m"},
		{"other C1 code point kept", "a\u0085b", "a\u0085b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := StripANSI(c.in)
			if ref := ansiRe.ReplaceAllString(c.in, ""); got != ref {
				t.Errorf("StripANSI(%q) = %q, the regexp alone gives %q", c.in, got, ref)
			}
			if got != c.want {
				t.Errorf("StripANSI(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
