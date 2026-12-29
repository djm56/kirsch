package textsafe

import (
	"strconv"
	"strings"
	"unicode"
)

// Visible returns s unchanged when every rune is printable, and as a Go quoted
// string otherwise, so a control character or escape sequence in a path or an
// entry read from a repository file cannot rewrite what the terminal shows. It is
// the whole-string rule: one unprintable rune quotes everything. QuoteUnprintable
// is the per-character form.
func Visible(s string) string {
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return strconv.Quote(s)
		}
	}
	return s
}

// QuoteUnprintable returns s with each character that is not printable written as
// its Go escape (\n, \x1b, \u2028): control characters, format characters such as
// a bidirectional override, and the Unicode line and paragraph separators U+2028
// and U+2029, which end a displayed line though they are not control characters.
// It applies the rule of Visible to each character, so one odd character does not
// quote the whole line; the hook warning line uses it, where the text around the
// odd character should stay readable (milestone 8.5, D7).
func QuoteUnprintable(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		q := strconv.QuoteRune(r)
		b.WriteString(q[1 : len(q)-1])
	}
	return b.String()
}
