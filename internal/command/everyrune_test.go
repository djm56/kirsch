package command

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"

	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/unicode/runenames"
)

// suspectName matches a Unicode character name that suggests the character
// draws as a blank, draws nothing, only joins or selects, or stacks the next
// consonant under the one before it. It is one of the tests TestEveryCodePoint
// uses to pick out the accepted runes that need a reason to stay. A name can
// miss a stacker (TIBETAN MARK HALANTA does not match HALANT), so the test also
// picks out every rune whose canonical combining class is 9 (isViramaClass).
var suspectName = regexp.MustCompile(`\b(SPACE|BLANK|INVISIBLE|FILLER|EMPTY|NULL|ZERO WIDTH|SELECTOR|JOINER|IGNORABLE|NOTHING|HIDDEN|VIRAMA|COENG|SAKOT|PANGKON|STACKER|HALANT|CONJOINER)\b`)

// isViramaClass reports whether r has canonical combining class 9, the class
// Unicode gives viramas, killers and the other marks that join or silence a
// consonant, read from golang.org/x/text/unicode/norm.
func isViramaClass(r rune) bool {
	return norm.NFD.PropertiesString(string(r)).CCC() == 9
}

// drawsVisibly is every suspect rune (see TestEveryCodePoint) the check accepts
// outside the classes of plain combining marks and spacing marks, each with the
// reason it is read on screen. TestEveryCodePoint asserts that the suspects it
// finds, less statedResidual and the two classes, are exactly these. A reason
// is read from the character's name and properties; no rendering is checked.
var drawsVisibly = map[rune]string{
	'\t':    "a tab: Expand sends it as the spaces the transcript draws for it",
	'\n':    "a newline: it ends a line, and the next line starts below it",
	' ':     "the space: one blank cell, and the only space character accepted",
	0x06EA:  "Arabic empty centre low stop: a small circle drawn below the base",
	0x06EB:  "Arabic empty centre high stop: a small circle drawn above the base",
	0x0CF3:  "Kannada combining anusvara above right: a circle drawn on the base",
	0x2205:  "empty set: drawn as a slashed circle",
	0x2400:  "symbol for null: a drawn NUL picture",
	0x2420:  "symbol for space: a drawn SP picture",
	0x2422:  "blank symbol: a drawn b with a stroke",
	0x29B0:  "reversed empty set: a drawn slashed circle",
	0x29B1:  "empty set with overbar: a drawn slashed circle",
	0x29B2:  "empty set with small circle above: a drawn slashed circle",
	0x29B3:  "empty set with right arrow above: a drawn slashed circle",
	0x29B4:  "empty set with left arrow above: a drawn slashed circle",
	0x303F:  "ideographic half fill space: a drawn half-filled square",
	0xA8F9:  "Devanagari gap filler: a drawn filler mark",
	0x10AF6: "Manichaean punctuation line filler: a drawn filler mark",
	0x1144E: "Newa gap filler: a drawn filler mark",
	0x11945: "Dives Akuru gap filler: a drawn filler mark",
	0x11C44: "Bhaiksuki gap filler-1: a drawn filler mark",
	0x11C45: "Bhaiksuki gap filler-2: a drawn filler mark",
	0x11F48: "Kawi punctuation space filler: a drawn filler mark",
	0x1D165: "musical combining stem: a stem drawn on the note",
	0x1D166: "musical combining sprechgesang stem: a stem drawn on the note",
	0x1D16D: "musical combining augmentation dot: a dot drawn by the note",
	0x1D16E: "musical combining flag-1: a flag drawn on the stem",
	0x1D16F: "musical combining flag-2: a flag drawn on the stem",
	0x1D170: "musical combining flag-3: a flag drawn on the stem",
	0x1D171: "musical combining flag-4: a flag drawn on the stem",
	0x1D172: "musical combining flag-5: a flag drawn on the stem",
	0x1DA7F: "SignWriting location wallplane space: a drawn location symbol",
	0x1DA80: "SignWriting location floorplane space: a drawn location symbol",
	0x1F5C5: "empty note: a drawn pictograph",
	0x1F5C6: "empty note page: a drawn pictograph",
	0x1F5C7: "empty note pad: a drawn pictograph",
	0x1F5CB: "empty document: a drawn pictograph",
	0x1F5CC: "empty page: a drawn pictograph",
	0x1F5CD: "empty pages: a drawn pictograph",
	0x1FAB9: "empty nest: a drawn pictograph",
	0xA8F3:  "Devanagari sign candrabindu virama: a letter (Lo) with width, drawn in its own cell",
	0xA8F4:  "Devanagari sign double candrabindu virama: a letter (Lo) with width, drawn in its own cell",
	0xA953:  "Rejang virama: a spacing mark (Mc) drawn in its own cell",
	0xA9C0:  "Javanese pangkon: a spacing mark (Mc) drawn in its own cell",
	0x111C0: "Sharada sign virama: a spacing mark (Mc) drawn in its own cell",
	0x11235: "Khojki sign virama: a spacing mark (Mc) drawn in its own cell",
	0x1134D: "Grantha sign virama: a spacing mark (Mc) drawn in its own cell",
	0x116B6: "Takri sign virama: a spacing mark (Mc) drawn in its own cell",
	0x1715:  "Tagalog sign pamudpod: a spacing mark (Mc) drawn in its own cell",
	0x1734:  "Hanunoo sign pamudpod: a spacing mark (Mc) drawn in its own cell",
	0x1B44:  "Balinese adeg adeg: a spacing mark (Mc) drawn in its own cell",
	0x1BAA:  "Sundanese sign pamaaeh: a spacing mark (Mc) drawn in its own cell",
	0x1BF2:  "Batak pangolat: a spacing mark (Mc) drawn in its own cell",
	0x1BF3:  "Batak panongonan: a spacing mark (Mc) drawn in its own cell",
	0x1193D: "Dives Akuru sign halanta: a spacing mark (Mc) drawn in its own cell",
	0x11F41: "Kawi sign killer: a spacing mark (Mc) drawn in its own cell",
}

// statedResidual is every suspect rune the operator-text rule accepts that has
// no width and joins the consonant after it into a stack or conjunct, or
// silences the vowel of the one before it: the viramas, halantas, hasantas
// and killers, the Khmer coeng, the Tai Tham sakot, the Myanmar sign virama
// and asat, the subjoiners and the Kawi conjoiner. Whether one draws a visible mark, or only changes how
// the next letter is drawn, depends on the script, the font and what follows,
// so a run of them on a base, within MaxClusterRunes, can carry text the
// operator does not see. They are not refused, because global command text and
// typed arguments are the operator's own; the project rule (FirstNonASCII)
// refuses them all. TestEveryCodePoint asserts that the suspects it finds that
// match none of the other lists are exactly these.
var statedResidual = map[rune]string{
	0x094D:  "DEVANAGARI SIGN VIRAMA",
	0x09CD:  "BENGALI SIGN VIRAMA",
	0x0A4D:  "GURMUKHI SIGN VIRAMA",
	0x0ACD:  "GUJARATI SIGN VIRAMA",
	0x0B4D:  "ORIYA SIGN VIRAMA",
	0x0BCD:  "TAMIL SIGN VIRAMA",
	0x0C4D:  "TELUGU SIGN VIRAMA",
	0x0CCD:  "KANNADA SIGN VIRAMA",
	0x0D3B:  "MALAYALAM SIGN VERTICAL BAR VIRAMA",
	0x0D3C:  "MALAYALAM SIGN CIRCULAR VIRAMA",
	0x0D4D:  "MALAYALAM SIGN VIRAMA",
	0x0DCA:  "SINHALA SIGN AL-LAKUNA",
	0x0E3A:  "THAI CHARACTER PHINTHU",
	0x0EBA:  "LAO SIGN PALI VIRAMA",
	0x0F84:  "TIBETAN MARK HALANTA",
	0x1039:  "MYANMAR SIGN VIRAMA",
	0x103A:  "MYANMAR SIGN ASAT",
	0x1714:  "TAGALOG SIGN VIRAMA",
	0x17D2:  "KHMER SIGN COENG",
	0x1A60:  "TAI THAM SIGN SAKOT",
	0x1BAB:  "SUNDANESE SIGN VIRAMA",
	0xA806:  "SYLOTI NAGRI SIGN HASANTA",
	0xA82C:  "SYLOTI NAGRI SIGN ALTERNATE HASANTA",
	0xA8C4:  "SAURASHTRA SIGN VIRAMA",
	0xAAF6:  "MEETEI MAYEK VIRAMA",
	0xABED:  "MEETEI MAYEK APUN IYEK",
	0x10A3F: "KHAROSHTHI VIRAMA",
	0x11046: "BRAHMI VIRAMA",
	0x11070: "BRAHMI SIGN OLD TAMIL VIRAMA",
	0x110B9: "KAITHI SIGN VIRAMA",
	0x11133: "CHAKMA VIRAMA",
	0x11134: "CHAKMA MAAYYAA",
	0x112EA: "KHUDAWADI SIGN VIRAMA",
	0x11442: "NEWA SIGN VIRAMA",
	0x114C2: "TIRHUTA SIGN VIRAMA",
	0x115BF: "SIDDHAM SIGN VIRAMA",
	0x1163F: "MODI SIGN VIRAMA",
	0x1172B: "AHOM SIGN KILLER",
	0x11839: "DOGRA SIGN VIRAMA",
	0x1193E: "DIVES AKURU VIRAMA",
	0x119E0: "NANDINAGARI SIGN VIRAMA",
	0x11A34: "ZANABAZAR SQUARE SIGN VIRAMA",
	0x11A47: "ZANABAZAR SQUARE SUBJOINER",
	0x11A99: "SOYOMBO SUBJOINER",
	0x11C3F: "BHAIKSUKI SIGN VIRAMA",
	0x11D44: "MASARAM GONDI SIGN HALANTA",
	0x11D45: "MASARAM GONDI VIRAMA",
	0x11D97: "GUNJALA GONDI VIRAMA",
	0x11F42: "KAWI CONJOINER",
}

// walkCounts pins the size of each class TestEveryCodePoint sees. They hold for
// the Unicode tables of the Go release in go.mod, github.com/mattn/go-runewidth
// and github.com/rivo/uniseg at the versions in go.mod, and
// golang.org/x/text/unicode/runenames and norm. An upgrade of any of them may move them;
// the test then fails, and the runes that moved have to be looked at before the
// numbers are changed.
var walkCounts = map[string]int{
	"accepted after a letter":      148647,
	"accepted at line start":       146985,
	"range-named ideograph":        114363,
	"plain combining mark (class)": 1602,
	"spacing mark (class)":         429,
	"drawsVisibly":                 len(drawsVisibly),
	"statedResidual":               len(statedResidual),
}

// TestEveryCodePoint: entry point FirstUndisplayable, over every code point
// from U+0000 to U+10FFFF except the surrogates. It is a regression net over
// the operator-text rule, not a proof that every accepted rune draws visibly:
// what it checks is read from Unicode properties and names, not from a
// terminal.
//
// Each rune is placed after the letter "a", the most permissive place a rune
// can stand, and at the start of a line. A rune accepted at the start of a
// line must also be accepted after "a" and must have width (a tab and a
// newline excepted).
//
// An accepted rune is a suspect when any of these holds: it has no width under
// cond; it is in unicode.Zs or unicode.White_Space; it is a spacing mark
// (category Mc); its name matches suspectName; or its canonical combining class
// is 9 (isViramaClass). Every accepted rune must have
// a name; one named only by its range (a CJK, Tangut or other ideograph, or a
// Hangul syllable, such as "<CJK Ideograph>") must be a letter (Lo) with width,
// and is counted. A suspect that is in category Mn or Me, has no width and
// whose name does not match is a plain combining mark: it draws on the "a"
// before it, and the cluster cap bounds how many can stand on one base. A
// suspect in Mc with width whose name does not match is a spacing mark, which
// takes a cell of its own. A rune of combining class 9 is in neither class,
// whatever its name, so each one accepted is listed. Those two are counted as classes. Every other
// suspect must be a key of drawsVisibly or of statedResidual, and every key of
// both must be found. The counts are compared with walkCounts.
//
// Beyond the suspects, the property arms are checked directly over the same
// walk: no rune in unicode.Other_Default_Ignorable_Code_Point, in
// unicode.Variation_Selector, or in unicode.Zs other than U+0020 is accepted
// after "a". After U+2764 (a symbol a selector may modify) the accepted set
// differs only by U+FE0E and U+FE0F, which is the one selector exception.
func TestEveryCodePoint(t *testing.T) {
	counts := map[string]int{}
	found := map[rune]bool{}
	var unexpected, refusedProps, badNames, badLineStart []string
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		afterA, _ := FirstUndisplayable("a" + string(r))
		afterHeart, _ := FirstUndisplayable("\u2764" + string(r))
		atStart, _ := FirstUndisplayable(string(r))
		if (afterA == 0) != (afterHeart == 0) && r != 0xFE0E && r != 0xFE0F {
			refusedProps = append(refusedProps, fmt.Sprintf("U+%04X differs after a and after U+2764", r))
		}
		if atStart == 0 {
			counts["accepted at line start"]++
			if afterA != 0 || cond.RuneWidth(r) == 0 && r != '\t' && r != '\n' {
				badLineStart = append(badLineStart, fmt.Sprintf("U+%04X accepted at line start (after a: %v, width %d)", r, afterA == 0, cond.RuneWidth(r)))
			}
		}
		if afterA != 0 {
			continue
		}
		counts["accepted after a letter"]++
		if unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || unicode.Is(unicode.Variation_Selector, r) ||
			unicode.Is(unicode.Zs, r) && r != ' ' {
			refusedProps = append(refusedProps, fmt.Sprintf("U+%04X accepted although in a refused property set", r))
		}
		name := runenames.Name(r)
		switch {
		case name == "":
			badNames = append(badNames, fmt.Sprintf("U+%04X has no name", r))
		case strings.HasPrefix(name, "<") && r != '\t' && r != '\n':
			counts["range-named ideograph"]++
			if !unicode.Is(unicode.Lo, r) || cond.RuneWidth(r) == 0 {
				badNames = append(badNames, fmt.Sprintf("U+%04X %s is not a letter with width", r, name))
			}
		}
		zeroWidth := cond.RuneWidth(r) == 0
		zs := unicode.Is(unicode.Zs, r)
		space := unicode.In(r, unicode.White_Space)
		named := suspectName.MatchString(name) || isViramaClass(r)
		mc := unicode.Is(unicode.Mc, r)
		if !zeroWidth && !zs && !space && !named && !mc {
			continue
		}
		switch _, vis := drawsVisibly[r]; {
		case zeroWidth && !named && unicode.In(r, unicode.Mn, unicode.Me):
			counts["plain combining mark (class)"]++
		case mc && !zeroWidth && !named:
			counts["spacing mark (class)"]++
		case vis:
			counts["drawsVisibly"]++
			found[r] = true
		case statedResidual[r] != "":
			counts["statedResidual"]++
			found[r] = true
			if statedResidual[r] != name {
				badNames = append(badNames, fmt.Sprintf("statedResidual U+%04X says %q, name is %q", r, statedResidual[r], name))
			}
		default:
			unexpected = append(unexpected, fmt.Sprintf("U+%04X %s (width %d)", r, name, cond.RuneWidth(r)))
		}
	}
	var missing []string
	for _, list := range []map[rune]string{drawsVisibly, statedResidual} {
		for r := range list {
			if !found[r] {
				missing = append(missing, fmt.Sprintf("U+%04X", r))
			}
		}
	}
	sort.Strings(missing)
	keys := make([]string, 0, len(walkCounts))
	for k := range walkCounts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if counts[k] != walkCounts[k] {
			t.Errorf("%s: %d, walkCounts says %d", k, counts[k], walkCounts[k])
		}
	}
	for name, list := range map[string][]string{
		"accepted suspects in no list or class":   unexpected,
		"list entries not found accepted suspect": missing,
		"property arms": refusedProps,
		"names":         badNames,
		"line start":    badLineStart,
	} {
		if len(list) > 0 {
			t.Errorf("%s:\n%s", name, strings.Join(list, "\n"))
		}
	}
}
