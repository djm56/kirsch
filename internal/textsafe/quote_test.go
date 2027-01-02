package textsafe

import "testing"

// TestVisibleQuotesWholeStringOnAnyUnprintable: the rule cmd/kirsch/trust.go had
// before it moved here. A printable string is returned as it came; one control
// character, format character or line separator quotes the whole string.
func TestVisibleQuotesWholeStringOnAnyUnprintable(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"plain text é 日本", "plain text é 日本"},
		{"a\x1b[2Jb", `"a\x1b[2Jb"`},
		{"line\nbreak", `"line\nbreak"`},
		{"bidi\u202eoverride", `"bidi\u202eoverride"`},
		{"sep\u2028arator", `"sep\u2028arator"`},
	} {
		if got := Visible(tc.in); got != tc.want {
			t.Errorf("Visible(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestQuoteUnprintableQuotesEachCharacter: the same rule, applied to each
// character, so the text around an odd character stays readable and a printable
// string is unchanged. Nothing but a Go escape replaces a character, so the
// result holds no control character, format character or line separator.
func TestQuoteUnprintableQuotesEachCharacter(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"plain text é 日本", "plain text é 日本"},
		{"a\x1b[2Jb", `a\x1b[2Jb`},
		{"line\nbreak", `line\nbreak`},
		{"bidi\u202eoverride", `bidi\u202eoverride`},
		{"sep\u2028arator", `sep\u2028arator`},
		{"tab\there", `tab\there`},
	} {
		got := QuoteUnprintable(tc.in)
		if got != tc.want {
			t.Errorf("QuoteUnprintable(%q) = %q, want %q", tc.in, got, tc.want)
		}
		for _, r := range got {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0x2028 || r == 0x2029 || (r >= 0x202a && r <= 0x202e) {
				t.Errorf("QuoteUnprintable(%q) = %q still holds %U", tc.in, got, r)
			}
		}
	}
}
