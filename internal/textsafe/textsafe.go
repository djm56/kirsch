// Package textsafe makes text from a model or a tool safe to show or to write
// out. It is a leaf: it imports internal/clipboard for the ANSI stripper and
// nothing else of ours, so both the TUI and the headless JSON frontend can use
// it without either reaching the other.
//
// It holds two families of function. The TUI's: Sanitize, SanitizeLines and
// SanitizeSingleLine (ui-spec §7.1), with the helpers they share, IsControl,
// ReplaceControls and ExpandTabs. And the headless path's: Scrub, which cleans
// control characters but keeps the text whole, and CarryLen, which says how much
// of the end of a streamed chunk must wait for the next one. And the quoting
// helpers of quote.go, Visible and QuoteUnprintable, which write text read from
// a repository or a hook so that no control character can rewrite a terminal line.
//
// clipboard.Clean is a different operation with a different character set and is
// deliberately not built on this package.
package textsafe

import (
	"strings"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"

	"github.com/djm56/kirsch/internal/clipboard"
)

// MaxRenderedLineWidth caps a single rendered line, in display columns.
// ui-spec §7.1. Sanitize applies it; Scrub does not.
const MaxRenderedLineWidth = 2000

// maxEscapeCarry is the longest unfinished escape sequence CarryLen holds back.
// A longer one is not carried: its ESC is replaced by "·" as usual, so nothing
// executable survives.
const maxEscapeCarry = 256

// bullet is what a replaced control character becomes.
const bullet = '·'

// Sanitize makes captured output safe to render. ui-spec §7.1, applied in this
// order: ANSI escape sequences are removed, CRLF becomes LF, and then each line
// keeps only the last non-empty segment of a carriage-return run, has its tabs
// expanded, has its remaining control characters replaced, and is cut at
// MaxRenderedLineWidth columns.
//
// Callers run this when text is stored, never at render time. Output stored
// clean means a renderer cannot leak an escape, which makes the property
// provable rather than merely tested.
func Sanitize(s string) string {
	s = clipboard.StripANSI(s)

	// Normalise CRLF to LF before collapsing \r runs. Order matters: collapsing
	// first would reduce a whole CRLF file to its last line.
	s = strings.ReplaceAll(s, "\r\n", "\n")

	out := make([]string, 0, 8)
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, "\r") {
			line = lastNonEmptySegment(line)
		}
		line = ExpandTabs(line)
		line = ReplaceControls(line)
		line = capWidth(line, MaxRenderedLineWidth)
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// SanitizeLines is Sanitize, split into one element per line, ready for
// storage. The result always has at least one element.
func SanitizeLines(s string) []string {
	return strings.Split(Sanitize(s), "\n")
}

// SanitizeSingleLine sanitises text for a single-row field, removing any
// embedded newlines and carriage returns. Each newline and each \r in a
// single-row field becomes a space, preserving the text content while
// preventing the line from breaking the box rendering. A \r is not collapsed to
// the last segment of its run as Sanitize does for multi-line output: on one row
// that rule would hide every character before the \r. A CRLF pair is one space,
// as Sanitize reads it as one line break.
func SanitizeSingleLine(s string) string {
	// Turn \r into a space before Sanitize can collapse a \r run to its last
	// segment. CRLF goes first so the pair makes one space, not two.
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", " ")
	s = Sanitize(s)
	// Remove any embedded newlines that Sanitize preserved
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

// lastNonEmptySegment keeps only the final segment of a \r-separated run, which
// is how a progress bar renders as its finished state. §7.1.
func lastNonEmptySegment(line string) string {
	parts := strings.Split(line, "\r")
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] != "" {
			return parts[i]
		}
	}
	return ""
}

// ExpandTabs expands each tab in s to spaces up to the next 4-column tab stop,
// counting each rune at its display width, consistently everywhere. §7.1. A
// string with no tab is returned as it came.
func ExpandTabs(s string) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := 4 - col%4
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(r)
		col += runewidth.RuneWidth(r)
	}
	return b.String()
}

// IsControl reports whether r is a character the TUI will not draw as itself:
// C0 (0x00-0x1f, so "\n" and "\t" too), DEL, the C1 range (0x80-0x9f), the
// replacement rune U+FFFD that invalid UTF-8 decodes to, and the Unicode bidi
// format controls (U+061C, U+200E, U+200F, U+202A-U+202E, U+2066-U+2069).
//
// The first group have no sensible width and any can move a terminal's cursor;
// the bidi controls have no width but reorder the text drawn around them. The
// Unicode tag characters U+E0000-U+E007F are not in this set: Scrub adds them
// for itself, so the TUI's output stays what it was.
func IsControl(r rune) bool {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0xfffd {
		return true
	}
	return r == 0x061c || r == 0x200e || r == 0x200f ||
		(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

// ReplaceControls swaps every rune IsControl reports for a visible bullet and
// leaves the rest alone. It also replaces "\n" and "\t", so callers split and
// expand first, as Sanitize does. §7.1.
func ReplaceControls(s string) string {
	return strings.Map(func(r rune) rune {
		if IsControl(r) {
			return bullet
		}
		return r
	}, s)
}

// capWidth truncates to n display columns, marker included, so the cap is a
// hard guarantee. A minified bundle on one line must not hang the wrapper.
//
// It measures with runewidth.StringWidth directly. The TUI's own cellWidth strips
// SGR sequences first, but Sanitize has already run clipboard.StripANSI over the
// same text, so that strip would remove nothing.
func capWidth(s string, n int) string {
	if runewidth.StringWidth(s) <= n {
		return s
	}
	return runewidth.Truncate(s, n, "⋯")
}

// Scrub cleans text for a program to read, as the JSON frontend writes it. In
// order it removes ANSI escape sequences (clipboard.StripANSI), turns CRLF into
// LF, and replaces every control character with "·": IsControl, plus the
// Unicode tag characters U+E0000-U+E007F, which are invisible and so a
// hidden-text risk. A newline and a tab are kept. Nothing else changes: no
// tab expansion, no carriage-return collapse and no width limit, unlike
// Sanitize, which is the TUI's lossy view of the same text.
//
// A lone "\r" is replaced, and so is each invalid UTF-8 byte (it decodes to
// U+FFFD). Scrub is applied to a whole value, since an escape sequence or CRLF
// pair split across two calls would not be seen whole; for streamed chunks, see
// CarryLen.
func Scrub(s string) string {
	s = clipboard.StripANSI(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if IsControl(r) || (r >= 0xe0000 && r <= 0xe007f) {
			return bullet
		}
		return r
	}, s)
}

// CarryLen returns how many bytes at the end of a streamed chunk s cannot be
// judged yet and must be put in front of the next chunk before Scrub runs on
// either. It is the longest of three tails:
//
//	(a) an incomplete UTF-8 sequence of one to three bytes, that is, bytes
//	    utf8.FullRune reports as not yet a whole rune. An invalid byte is a whole
//	    rune by that test and is never carried, so garbage does not wait.
//	(b) a "\r" that may be the first half of a CRLF pair: the longest suffix of
//	    at most 256 bytes that is a "\r", outside any escape, followed by nothing
//	    but complete escape sequences, and then optionally one unfinished escape
//	    (a lone 0xC2 at the end counts: it may become U+009B). Scrub strips
//	    escapes before it joins CRLF, so "\r", an escape and "\n" become one LF
//	    when scrubbed whole; the "\r" must wait with the escapes behind it. A "\r"
//	    inside a complete OSC body is no candidate: the OSC is removed whole.
//	(c) an escape sequence that has started and not ended: the longest suffix of
//	    at most 256 bytes that is a proper prefix of one of the forms
//	    clipboard.StripANSI removes (OSC, CSI, 8-bit CSI, two-byte escape,
//	    charset selection), starting at any ESC or any U+009B in that window. A
//	    form that ends in ST (ESC then a backslash) counts as unfinished while its
//	    final ESC is the last byte, so the tail is carried whole.
//
// An unterminated escape longer than 256 bytes is not carried; Scrub replaces its
// ESC with "·" and nothing executable survives.
//
// Rule (c) restates, as a prefix test, the forms in clipboard's ansiRe, which
// this package cannot share. A test derives from clipboard.StripANSI which
// bytes after ESC begin a form longer than two bytes and requires CarryLen to
// treat exactly those as openers, so a new longer form that starts with a byte
// now in the two-byte class fails it if one of openerProbe's continuations
// completes the form. The prefix tests for the forms themselves are covered by
// the escape-prefix tables, not tied to ansiRe beyond that.
func CarryLen(s string) int {
	n := carryRune(s)
	if c := carryCR(s); c > n {
		n = c
	}
	if e := carryEscape(s); e > n {
		n = e
	}
	return n
}

// carryCR is rule (b): the length of the longest suffix of s, at most
// maxEscapeCarry bytes, that starts with a "\r" outside any escape sequence and
// whose rest is complete escape sequences only, optionally followed by one
// unfinished escape that runs to the end of s. The earliest such "\r" wins,
// because it gives the longest suffix.
//
// The unfinished escape is tested on the raw tail, not on a stripped copy:
// StripANSI would remove the "ESC ]" that opens an unfinished OSC as a two-byte
// escape and hide it. A lone 0xC2 at the very end counts as an unfinished escape:
// it is the first half of U+009B, and the next chunk's 0x9B would make it the
// 8-bit CSI introducer.
//
// A "\r" inside a complete OSC (its body may hold one) is not a candidate: Scrub
// removes the whole OSC, so cutting it at the "\r" would leave "0;" behind and
// a stray "·".
func carryCR(s string) int {
	from := len(s) - maxEscapeCarry
	if from < 0 {
		from = 0
	}
	for p := from; p < len(s); p++ {
		if s[p] != '\r' {
			continue
		}
		// q is where an unfinished escape would start, or the end of s.
		for q := p + 1; q <= len(s); q++ {
			if q < len(s) && !startsEscape(s, q) {
				continue
			}
			if clipboard.StripANSI(s[p+1:q]) != "" {
				break // text before q: no later q can make the rest escapes only
			}
			if q == len(s) || carryEscape(s[q:]) == len(s)-q || loneC2(s, q) {
				if crOutsideEscape(s, p) {
					return len(s) - p
				}
				break // this "\r" is inside a complete escape; try the next one
			}
		}
	}
	return 0
}

// loneC2 reports whether s[i:] is the single byte 0xC2: half of U+009B, the
// 8-bit CSI introducer, waiting for its second byte.
func loneC2(s string, i int) bool {
	return i == len(s)-1 && s[i] == 0xc2
}

// crOutsideEscape reports whether the "\r" at s[p] survives StripANSI, that is,
// is not part of a complete escape sequence in s (an OSC body can hold one). It
// swaps the "\r" for a control byte that no ansiRe class matches any more than
// it matches "\r", strips, and sees whether that byte is still there.
//
// Only an OSC body can hold a "\r", and a body has no ESC in it, so an escape
// that covers s[p] starts at the last ESC before p. The strip therefore runs on
// s from there, not on all of s: a long chunk costs no more than the stretch
// after its last ESC.
func crOutsideEscape(s string, p int) bool {
	lo := strings.LastIndexByte(s[:p], 0x1b)
	if lo < 0 {
		return true
	}
	const marker = "\x01"
	seg := s[lo:]
	t := seg[:p-lo] + marker + seg[p-lo+1:]
	return strings.Count(clipboard.StripANSI(t), marker) > strings.Count(clipboard.StripANSI(seg), marker)
}

// startsEscape reports whether an escape sequence can start at s[i]: an ESC, the
// two bytes of U+009B, or a 0xC2 that is the last byte of s and so may become
// them.
func startsEscape(s string, i int) bool {
	return s[i] == 0x1b || (s[i] == 0xc2 && (i+1 == len(s) || s[i+1] == 0x9b))
}

// carryRune is rule (a): the length of a trailing incomplete UTF-8 sequence.
func carryRune(s string) int {
	best := 0
	for k := 1; k <= 3 && k <= len(s); k++ {
		if !utf8.FullRuneInString(s[len(s)-k:]) {
			best = k
		}
	}
	return best
}

// carryEscape is rule (c): the length of the longest suffix of s, at most
// maxEscapeCarry bytes, that is a proper prefix of an escape form. The earliest
// valid start wins, because it gives the longest suffix.
func carryEscape(s string) int {
	from := len(s) - maxEscapeCarry
	if from < 0 {
		from = 0
	}
	for p := from; p < len(s); p++ {
		tail := s[p:]
		switch {
		case s[p] == 0x1b:
			if isEscPrefix(tail) {
				return len(tail)
			}
		case s[p] == 0xc2 && p+1 < len(s) && s[p+1] == 0x9b:
			if isCSIPrefix(tail, 2) {
				return len(tail)
			}
		}
	}
	return 0
}

// isEscPrefix reports whether t, which starts with ESC, is a proper prefix of
// one form that starts with ESC: not yet a whole sequence, and still able to
// become one.
func isEscPrefix(t string) bool {
	if len(t) == 1 {
		return true // a lone ESC begins every form
	}
	switch t[1] {
	case ']': // OSC: body of anything but BEL and ESC, then BEL or ESC backslash
		for i := 2; i < len(t); i++ {
			switch t[i] {
			case 0x07:
				return false // terminated by BEL: whole
			case 0x1b:
				// ESC ends the body only as the start of ST. At the end of
				// the tail it waits for its backslash; anything else after
				// it, or the backslash itself, ends the OSC.
				return i == len(t)-1
			}
		}
		return true
	case '[': // CSI
		return isCSIPrefix(t, 2)
	case '(': // charset selection: one more byte completes it
		return len(t) == 2
	}
	return false // every other second byte makes a whole two-byte escape or none
}

// isCSIPrefix reports whether t[i:] consists only of parameter bytes (0x30-0x3f)
// then intermediate bytes (0x20-0x2f), with the final byte (0x40-0x7e) not yet
// seen. i is the length of the introducer: ESC [ or the two bytes of U+009B.
func isCSIPrefix(t string, i int) bool {
	for i < len(t) && t[i] >= 0x30 && t[i] <= 0x3f {
		i++
	}
	for i < len(t) && t[i] >= 0x20 && t[i] <= 0x2f {
		i++
	}
	return i == len(t)
}
