package command

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"
)

// MaxLineWidth is the widest line, in terminal cells, that a command body or an
// expansion may have. It is the transcript's own limit (tui.MaxRenderedLineWidth)
// restated here because this package may not import the tui; a test in the tui
// package pins this value to be no greater than that one. A line of exactly this
// width is accepted.
const MaxLineWidth = 2000

// tabStop is the column interval the transcript expands a tab to. The checks
// measure a line as the transcript will draw it, and Expand replaces each tab
// with the spaces the transcript would draw for it, so both expand tabs the same
// way as textsafe.ExpandTabs; TestExpandTabsMatchTranscript, in the tui package,
// compares Expand's output with the transcript's tab expansion on lines holding
// tabs.
const tabStop = 4

// MaxClusterRunes is the most code points one grapheme cluster may hold under
// FirstUndisplayable, the rule for operator-authored text. A cluster is what
// github.com/rivo/uniseg segments as one user-perceived character: a base and
// the marks, selectors and conjoining parts that draw with it, in one or two
// cells. Four is the smallest cap that accepts each sample in
// TestClusterCapSamples, the longest of which is a Devanagari consonant with
// nukta, vowel sign and anusvara; more code points than that would be stacked
// into one character on screen.
//
// The cap also refuses ordinary text in some scripts, whose real syllables can
// segment into clusters of five or more code points: TestClusterCapRefusesSomeText
// pins a Burmese syllable with two medials, a vowel sign and a tone mark, a
// Tibetan stack with a vowel and anusvara, and an Arabic letter carrying
// Quranic annotation marks. Such text has to be written without the command,
// or in a form that segments into shorter clusters.
const MaxClusterRunes = 4

// MaxBlankLines is the most blank lines in a row that a body or an expansion
// may hold. A blank line is empty or holds only spaces and tabs.
const MaxBlankLines = 2

// cond measures width in this package. It is pinned to EastAsianWidth false,
// the setting the tui applies to runewidth.DefaultCondition at start
// (internal/tui/styles.go), so that ambiguous-width characters are one cell
// here as there. It is not DefaultCondition: that is set from the locale by
// the runewidth package, and by the tui only once the tui package is linked,
// which this package may not rely on.
var cond = newCond()

// newCond returns the pinned width condition.
func newCond() *runewidth.Condition {
	c := runewidth.NewCondition()
	c.EastAsianWidth = false
	return c
}

// ErrUndisplayable is wrapped by the error Expand returns when a project body
// fails FirstNonASCII or the expansion fails FirstUndisplayable.
var ErrUndisplayable = errors.New("text holds a character that cannot be shown")

// FirstUndisplayable applies the rule for operator-authored text: the body of a
// global command, and every expansion, which holds the operator's typed
// arguments. It returns the 1-based number of the first line that fails it and
// a short reason, or 0 and "" when there is none. Lines are separated by "\n".
// A project command's body is held to FirstNonASCII instead.
//
// A rune is accepted only when it is a tab, or all of these hold for it:
//   - unicode.IsGraphic is true for it and it is not in category Cf, which
//     refuses carriage return and every other control, the format characters,
//     unassigned and private-use code points and the line and paragraph
//     separators;
//   - it is not U+FFFD, which the transcript replaces with a bullet;
//   - it is not in unicode.Other_Default_Ignorable_Code_Point;
//   - it is not in unicode.Zs unless it is U+0020;
//   - it is not in isCombiningLatin, isBlankDrawing or isNonDrawingMark; and
//   - it is not in unicode.Variation_Selector, unless selectorAllowed accepts
//     it where it stands.
//
// A line is also refused when one of its grapheme clusters holds more than
// MaxClusterRunes code points, when a cluster other than a tab has no width
// (a mark with nothing before it to draw on, at the start of a line or after a
// tab), when it is wider than MaxLineWidth cells with tabs expanded, or when it
// is the blank line after MaxBlankLines blank lines in a row. A final empty
// string after a trailing "\n" is not a line.
//
// Width is measured with cond. What this check does not establish: that a
// terminal draws each accepted rune distinctly, or that two accepted strings
// never draw alike. It is a rule over Unicode properties. Accepted text can
// still carry what the operator may not see: invisible stackers and viramas
// within MaxClusterRunes, the choice of U+FE0E or U+FE0F after a base with
// width, composed against decomposed forms, the order of marks on a base, and
// homoglyphs. These are accepted because the text is the operator's own.
// TestEveryCodePoint is a regression net over this rule, not a proof: it lists
// each accepted rune that has no width, is a space, is a spacing mark (Mc), has
// canonical combining class 9 (virama) or has a name suggesting it draws
// nothing, stacks or joins, with a reason it
// stays or as a stated residual, and pins the size of the classes it accepts
// without a per-rune reason.
func FirstUndisplayable(s string) (line int, reason string) {
	return firstProblem(s, lineProblem)
}

// asciiAdvice ends every refusal of a non-ASCII rune in project command text,
// except a carriage return, which has crlfAdvice instead.
const asciiAdvice = "project commands must be ASCII; put it in your global commands folder to use other characters"

// crlfAdvice is the reason FirstNonASCII gives for a carriage return. A file
// saved with Windows line endings has one at the end of every line, and the
// fix is to save it with Unix ones, not to move it.
const crlfAdvice = "a carriage return (U+000D), which Windows (CRLF) line endings put at the end of every line; save the file with Unix (LF) line endings"

// FirstNonASCII applies the rule for a project command's text, its body and its
// description, which are repository content. It returns the 1-based number of
// the first line that fails it and a short reason, or 0 and "" when there is
// none. Lines are separated by "\n".
//
// A rune is accepted only when it is U+0020 to U+007E or a tab; a newline
// separates lines. A carriage return is refused with crlfAdvice, and any other
// rune with a reason naming it as U+XXXX and ending in asciiAdvice. A line is
// also refused when it is wider than MaxLineWidth cells with tabs expanded, or
// when it is the blank line after MaxBlankLines blank lines in a row, as under
// FirstUndisplayable. This rule replaces FirstUndisplayable for that text; it
// is not applied on top of it.
//
// TestEveryCodePointProjectRule walks every code point at the start of a line,
// after a tab and after a letter, and asserts that the accepted set is exactly
// U+0020 to U+007E, tab and newline in each place.
func FirstNonASCII(s string) (line int, reason string) {
	return FirstNonASCIIAdvised(s, asciiAdvice)
}

// FirstNonASCIIAdvised is FirstNonASCII for a caller whose text is not a
// command: the reason it gives for a rune outside printable ASCII ends in advice
// where FirstNonASCII's ends in asciiAdvice. Every other reason, the carriage
// return, width and blank-line ones included, is the same as FirstNonASCII's, and
// the accepted set is the same. The agent profile loader passes advice that names
// the global agents folder, so a refused profile is not told to move to the
// commands one.
func FirstNonASCIIAdvised(s, advice string) (line int, reason string) {
	return firstProblem(s, func(l string) string { return asciiLineProblem(l, advice) })
}

// firstProblem splits s into lines, counts blank lines in a row against
// MaxBlankLines, and applies lineCheck to each line. A blank line is one that
// is empty or holds only spaces and tabs. A final empty string after a trailing
// "\n" is not a line. It returns the first failing line, 1-based, and its
// reason, or 0 and "".
func firstProblem(s string, lineCheck func(string) string) (line int, reason string) {
	lines := strings.Split(s, "\n")
	if len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	blank := 0
	for i, l := range lines {
		if strings.Trim(l, " \t") == "" {
			if blank++; blank > MaxBlankLines {
				return i + 1, fmt.Sprintf("more than %d blank lines in a row", MaxBlankLines)
			}
		} else {
			blank = 0
		}
		if why := lineCheck(l); why != "" {
			return i + 1, why
		}
	}
	return 0, ""
}

// asciiLineProblem returns the reason a single line fails FirstNonASCII, or ""
// when it passes. A refused rune's reason ends in advice.
func asciiLineProblem(l, advice string) string {
	for _, r := range l {
		if r == '\r' {
			return crlfAdvice
		}
		if r != '\t' && (r < 0x20 || r > 0x7E) {
			return fmt.Sprintf("a character outside printable ASCII (U+%04X); %s", r, advice)
		}
	}
	return widthProblem(l)
}

// widthProblem returns the reason a line is too wide, measured with tabs
// expanded, or "" when it is at most MaxLineWidth cells.
func widthProblem(l string) string {
	if w := cond.StringWidth(expandTabs(l)); w > MaxLineWidth {
		return fmt.Sprintf("a width of %d columns, over the limit of %d", w, MaxLineWidth)
	}
	return ""
}

// lineProblem returns the reason a single line fails the check, or "" when it
// passes. Each reason about a rune names it as U+XXXX and its class.
func lineProblem(l string) string {
	state := -1
	for rest := l; rest != ""; {
		var cluster string
		cluster, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
		if why := clusterProblem(cluster); why != "" {
			return why
		}
	}
	return widthProblem(l)
}

// clusterProblem checks one grapheme cluster: each rune's class, then where a
// variation selector stands, then the number of code points, then the width.
func clusterProblem(c string) string {
	if c == "\t" {
		return ""
	}
	runes := []rune(c)
	for i, r := range runes {
		if why := runeProblem(r); why != "" {
			return why
		}
		if unicode.Is(unicode.Variation_Selector, r) && !selectorAllowed(runes, i) {
			if r == 0xFE0E || r == 0xFE0F {
				return fmt.Sprintf("a text or emoji selector (U+%04X) that does not directly follow a character it may modify", r)
			}
			return fmt.Sprintf("a variation selector (U+%04X) other than the text and emoji selectors", r)
		}
	}
	if len(runes) > MaxClusterRunes {
		return fmt.Sprintf("a character of %d code points, over the limit of %d (U+%04X starts it)", len(runes), MaxClusterRunes, runes[0])
	}
	if cond.StringWidth(c) == 0 {
		return fmt.Sprintf("a combining character (U+%04X) with no visible character to draw on", runes[0])
	}
	return ""
}

// runeProblem classifies one rune by its properties alone. A variation selector
// passes here; where it stands is clusterProblem's to judge.
func runeProblem(r rune) string {
	switch {
	case r == '\t':
		return ""
	case r == '\r':
		return "a carriage return"
	case unicode.IsControl(r):
		return fmt.Sprintf("a control character (U+%04X)", r)
	case unicode.Is(unicode.Cf, r):
		return fmt.Sprintf("an invisible format character (U+%04X)", r)
	case r == unicode.ReplacementChar:
		return "an invalid or replacement character (U+FFFD)"
	case unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r):
		return fmt.Sprintf("a line or paragraph separator (U+%04X)", r)
	case unicode.Is(unicode.Co, r):
		return fmt.Sprintf("a private-use character (U+%04X)", r)
	case !unicode.IsGraphic(r):
		return fmt.Sprintf("an unassigned or non-graphic character (U+%04X)", r)
	case unicode.Is(unicode.Zs, r) && r != ' ':
		return fmt.Sprintf("a space other than U+0020 (U+%04X)", r)
	case unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r):
		return fmt.Sprintf("a default-ignorable character (U+%04X)", r)
	case isCombiningLatin(r):
		return fmt.Sprintf("a combining Latin letter (U+%04X)", r)
	case isBlankDrawing(r):
		return fmt.Sprintf("a blank-drawing character (U+%04X)", r)
	case isNonDrawingMark(r):
		return fmt.Sprintf("a mark that draws nothing of its own (U+%04X)", r)
	}
	return ""
}

// selectorAllowed reports whether the variation selector at cluster[i] may
// stand there. Only U+FE0E (text) and U+FE0F (emoji) are ever allowed, once per
// cluster and only as its second rune, directly after the base. An ASCII base
// must be in isKeycapBase and the selector must be followed by U+20E3, the
// keycap, since no other ASCII character has a text or emoji form for the
// selector to choose. A non-ASCII base is allowed when it has width under
// cond, whether or not it has a text or emoji form: TestSelectorAfterAnyWideBase
// pins that, and it is a stated residual of the rule (at most log2 3 bits per
// such base). A non-ASCII base with no width is refused here, whatever stands
// after the selector in the cluster: a spacing mark there would give the
// cluster width, so the cluster's own width is no test of the base
// (TestZeroWidthBaseWithSelector walks every such base, with and without a
// character of width after the selector).
func selectorAllowed(cluster []rune, i int) bool {
	r := cluster[i]
	if r != 0xFE0E && r != 0xFE0F || i != 1 {
		return false
	}
	base := cluster[0]
	if base < utf8.RuneSelf {
		return isKeycapBase(base) && len(cluster) > 2 && cluster[2] == 0x20E3
	}
	return cond.RuneWidth(base) > 0
}

// isKeycapBase reports whether r is an ASCII character that forms a keycap with
// U+FE0F and U+20E3: a digit, "#" or "*".
func isKeycapBase(r rune) bool {
	return r >= '0' && r <= '9' || r == '#' || r == '*'
}

// isCombiningLatin reports whether r is in the combining Latin letter blocks
// U+0363-036F and U+1DC0-1DFF, marks that spell letters in a stack.
func isCombiningLatin(r rune) bool {
	return r >= 0x0363 && r <= 0x036F || r >= 0x1DC0 && r <= 0x1DFF
}

// isBlankDrawing reports whether r is graphic by category, and in no refused
// property set, yet its glyph is an empty cell: the empty braille pattern
// U+2800, the Egyptian hieroglyph full and half blanks U+13441 and U+13442, and
// the musical null notehead U+1D159.
func isBlankDrawing(r rune) bool {
	switch r {
	case 0x2800, 0x13441, 0x13442, 0x1D159:
		return true
	}
	return false
}

// isNonDrawingMark reports whether r is a combining mark, in no refused
// property set, that joins, selects or fills and has no glyph of its own: the
// Tifinagh consonant joiner U+2D7F, the Khitan small script filler U+16FE4, the
// Brahmi number joiner U+1107F and the Duployan thick letter selector U+1BC9D.
func isNonDrawingMark(r rune) bool {
	switch r {
	case 0x2D7F, 0x16FE4, 0x1107F, 0x1BC9D:
		return true
	}
	return false
}

// expandTabs replaces each tab in s with spaces up to the next multiple of
// tabStop, counting each other rune by its display width under cond.
func expandTabs(s string) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := tabStop - col%tabStop
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(r)
		col += cond.RuneWidth(r)
	}
	return b.String()
}
