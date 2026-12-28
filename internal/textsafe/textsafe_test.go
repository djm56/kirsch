package textsafe

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/djm56/kirsch/internal/clipboard"
)

// TestIsControlSet pins the predicate: each member of the TUI's set, and the
// neighbours just outside each range, so a range edge cannot move unnoticed.
func TestIsControlSet(t *testing.T) {
	in := []rune{
		0x00, 0x09, 0x0a, 0x0d, 0x1b, 0x1f, 0x7f, 0x80, 0x9b, 0x9f, 0xfffd,
		0x061c, 0x200e, 0x200f, 0x202a, 0x202e, 0x2066, 0x2069,
	}
	out := []rune{
		0x20, 'a', 0x7e, 0xa0, 0x061b, 0x061d, 0x200d, 0x2010, 0x2029, 0x202f,
		0x2065, 0x206a, 0xe0000, 0xe0001, 0xe007f, '·', 'é',
	}
	for _, r := range in {
		if !IsControl(r) {
			t.Errorf("IsControl(%U) = false, want true", r)
		}
	}
	for _, r := range out {
		if IsControl(r) {
			t.Errorf("IsControl(%U) = true, want false", r)
		}
	}
}

// TestSanitizeTable covers the TUI's sanitiser as it was before the move: the
// result of each case is the one the old tui.Sanitize gave.
func TestSanitizeTable(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "hello", "hello"},
		{"empty", "", ""},
		{"csi stripped", "a\x1b[31mred\x1b[0mb", "aredb"},
		{"osc stripped", "a\x1b]0;title\x07b", "ab"},
		{"crlf is one break", "a\r\nb", "a\nb"},
		{"cr run keeps last segment", "10%\r50%\r100%", "100%"},
		{"cr run trailing empty segment", "abc\r", "abc"},
		{"tab to stop", "a\tb", "a   b"},
		{"tab after wide rune", "世\tb", "世  b"},
		{"c0 replaced", "a\x01b", "a·b"},
		{"del replaced", "a\x7fb", "a·b"},
		{"invalid byte replaced", "a\xffb", "a·b"},
		{"bidi replaced", "a\u202eb", "a·b"},
		{"newline kept", "a\nb", "a\nb"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Sanitize(c.in); got != c.want {
				t.Errorf("Sanitize(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestSanitizeCapsEachLine shows the width cap: a line over the limit ends in a
// marker at exactly the limit, a line at the limit is kept whole, and the cap is
// per line.
func TestSanitizeCapsEachLine(t *testing.T) {
	long := strings.Repeat("x", MaxRenderedLineWidth+200)
	want := strings.Repeat("x", MaxRenderedLineWidth-1) + "⋯"
	if got := Sanitize(long); got != want {
		t.Errorf("over-long line: got %d bytes ending %q", len(got), got[max(0, len(got)-6):])
	}
	exact := strings.Repeat("x", MaxRenderedLineWidth)
	if got := Sanitize(exact); got != exact {
		t.Errorf("line at the limit was cut")
	}
	if got := Sanitize(long + "\nshort"); !strings.HasSuffix(got, "\nshort") {
		t.Errorf("a short line after a long one was changed: %q", got[max(0, len(got)-12):])
	}
}

// TestSanitizeLinesAndSingleLine covers the two wrappers.
func TestSanitizeLinesAndSingleLine(t *testing.T) {
	if got := SanitizeLines("a\r\nb\r\n"); len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "" {
		t.Errorf("SanitizeLines = %q", got)
	}
	if got := SanitizeLines(""); len(got) != 1 || got[0] != "" {
		t.Errorf("SanitizeLines(\"\") = %q, want one empty line", got)
	}
	single := []struct{ in, want string }{
		{"a\nb", "a b"},
		{"a\r\nb", "a b"},
		{"a\rb", "a b"},
		{"a\x1b[1mb", "ab"},
		{"x\ty", "x   y"},
	}
	for _, c := range single {
		if got := SanitizeSingleLine(c.in); got != c.want {
			t.Errorf("SanitizeSingleLine(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestExpandTabsAndReplaceControls covers the two helpers the TUI calls directly.
func TestExpandTabsAndReplaceControls(t *testing.T) {
	if got := ExpandTabs("no tab"); got != "no tab" {
		t.Errorf("ExpandTabs without a tab = %q", got)
	}
	if got := ExpandTabs("\t"); got != "    " {
		t.Errorf("ExpandTabs(tab) = %q, want four spaces", got)
	}
	if got := ExpandTabs("ab\tc"); got != "ab  c" {
		t.Errorf("ExpandTabs(ab tab c) = %q", got)
	}
	// ReplaceControls replaces newline and tab too: it is the last step of
	// Sanitize, which has split and expanded before it.
	if got := ReplaceControls("a\nb\tc\x00"); got != "a·b·c·" {
		t.Errorf("ReplaceControls = %q", got)
	}
	if got := ReplaceControls("plain é 世"); got != "plain é 世" {
		t.Errorf("ReplaceControls changed plain text: %q", got)
	}
}

// TestScrubHostileInput runs hostile text through Scrub. A test that expected
// the TUI's rendering would fail here: nothing is expanded, collapsed or capped.
func TestScrubHostileInput(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "hello", "hello"},
		{"esc csi", "a\x1b[31mred\x1b[0m", "ared"},
		{"esc osc bel", "a\x1b]0;t\x07b", "ab"},
		{"esc osc st", "a\x1b]0;t\x1b\\b", "ab"},
		{"lone esc", "a\x1bb", "a·b"},
		{"bare cr", "a\rb", "a·b"},
		{"crlf to lf", "a\r\nb", "a\nb"},
		{"c1 code point", "a\u0085b", "a·b"},
		{"bidi override", "a\u202eb\u2066", "a·b·"},
		{"directional mark", "a\u200eb", "a·b"},
		{"tag character", "a\U000e0041b", "a·b"},
		{"tag range ends", "\U000e0000\U000e007f\U000e0080", "··\U000e0080"},
		{"invalid byte", "a\xffb", "a·b"},
		{"replacement rune", "a\ufffdb", "a·b"},
		{"newline and tab kept", "a\n\tb", "a\n\tb"},
		{"tab not expanded", "a\tb", "a\tb"},
		{"cr run not collapsed", "50%\r100%", "50%·100%"},
		{"no width cap", strings.Repeat("x", MaxRenderedLineWidth+50), strings.Repeat("x", MaxRenderedLineWidth+50)},
		{"nul", "a\x00b", "a·b"},
		{"del", "a\x7fb", "a·b"},
		{"non-ascii kept", "caf\u00e9 \u4e16\u754c", "caf\u00e9 \u4e16\u754c"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Scrub(c.in); got != c.want {
				t.Errorf("Scrub(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestScrubLeavesNoControl checks the property directly, over every code point
// of the control ranges and the tag range: nothing but newline and tab survives
// from them, and the output is valid UTF-8.
func TestScrubLeavesNoControl(t *testing.T) {
	var b strings.Builder
	for r := rune(0); r < 0xa0; r++ {
		b.WriteRune(r)
	}
	for r := rune(0xe0000); r <= 0xe007f; r++ {
		b.WriteRune(r)
	}
	b.WriteString("\xff\xfe")
	got := Scrub(b.String())
	if !utf8.ValidString(got) {
		t.Fatal("Scrub output is not valid UTF-8")
	}
	for _, r := range got {
		if r == '\n' || r == '\t' {
			continue
		}
		if IsControl(r) || (r >= 0xe0000 && r <= 0xe007f) {
			t.Fatalf("Scrub left %U", r)
		}
	}
}

// TestScrubAndCleanDiffer pins the set differences between Scrub (and IsControl)
// and clipboard.Clean, so neither can drift toward the other unnoticed. The
// "Two predicates, on purpose" table of the design is this table.
func TestScrubAndCleanDiffer(t *testing.T) {
	cases := []struct {
		name       string
		r          rune
		scrubKeeps bool // Scrub leaves it as itself
		cleanKeeps bool // clipboard.Clean leaves it as itself
	}{
		{"LRM", 0x200e, false, true},
		{"RLM", 0x200f, false, true},
		{"ALM", 0x061c, false, true},
		{"replacement rune", 0xfffd, false, true},
		{"tag A", 0xe0041, false, false},
		{"tag start", 0xe0000, false, false},
		{"tag end", 0xe007f, false, false},
		{"bidi override", 0x202e, false, false},
		{"c1", 0x85, false, false},
		{"del", 0x7f, false, false},
		{"newline", '\n', true, true},
		{"tab", '\t', true, true},
		{"zero width space", 0x200b, true, true},
		{"letter", 'a', true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := "a" + string(c.r) + "b"
			if got := Scrub(in) == in; got != c.scrubKeeps {
				t.Errorf("Scrub keeps %U = %v, want %v", c.r, got, c.scrubKeeps)
			}
			if got := clipboard.Clean(in) == in; got != c.cleanKeeps {
				t.Errorf("clipboard.Clean keeps %U = %v, want %v", c.r, got, c.cleanKeeps)
			}
		})
	}
	// IsControl itself leaves the tag range alone: only Scrub adds it, so the TUI
	// output does not change.
	if IsControl(0xe0041) {
		t.Error("IsControl must not include the tag characters; Scrub adds them")
	}
}

// escSamples are one whole sequence of each form clipboard.StripANSI removes.
var escSamples = []struct{ name, seq string }{
	{"osc bel", "\x1b]0;title\x07"},
	{"osc st", "\x1b]0;title\x1b\\"},
	{"csi", "\x1b[1;31m"},
	{"csi with intermediate", "\x1b[ q"},
	{"csi no params", "\x1b[m"},
	{"8-bit csi", "\u009b31m"},
	{"two-byte", "\x1bM"},
	{"charset", "\x1b(B"},
}

// TestCarryLenEscapePrefixes is the table that ties CarryLen to
// clipboard.StripANSI. For each form, every proper prefix is carried whole, and
// the whole sequence is not carried and is removed by StripANSI.
func TestCarryLenEscapePrefixes(t *testing.T) {
	for _, c := range escSamples {
		t.Run(c.name, func(t *testing.T) {
			if got := clipboard.StripANSI(c.seq); got != "" {
				t.Fatalf("sample %q is not removed by StripANSI: left %q", c.seq, got)
			}
			if got := CarryLen(c.seq); got != 0 {
				t.Errorf("CarryLen(whole %q) = %d, want 0", c.seq, got)
			}
			for n := 1; n < len(c.seq); n++ {
				// A two-byte escape's only proper prefix is its ESC.
				p := c.seq[:n]
				if got := CarryLen(p); got != len(p) {
					t.Errorf("CarryLen(prefix %q) = %d, want %d", p, got, len(p))
				}
			}
			// Text before the sequence is not carried with it.
			for n := 1; n < len(c.seq); n++ {
				p := "text " + c.seq[:n]
				if got := CarryLen(p); got != n {
					t.Errorf("CarryLen(%q) = %d, want %d", p, got, n)
				}
			}
		})
	}
}

// TestCarryLenSTEndedOSC is review item W-3: an OSC that ends in ST has an ESC
// inside its terminator, and the whole OSC must be carried while that ESC is the
// last byte. A rule that measured from the last ESC would carry one byte here.
func TestCarryLenSTEndedOSC(t *testing.T) {
	s := "ab\x1b]0;title\x1b"
	if got, want := CarryLen(s), len(s)-2; got != want {
		t.Errorf("CarryLen(%q) = %d, want %d", s, got, want)
	}
	// After its backslash the sequence is whole.
	if got := CarryLen(s + "\\"); got != 0 {
		t.Errorf("CarryLen of a finished ST-ended OSC = %d, want 0", got)
	}
	// An ESC inside an OSC body that is not the start of ST ends the OSC: the
	// earlier start is no longer a prefix, and the later ESC is its own start.
	if got := CarryLen("\x1b]0;a\x1bx\x1b"); got != 1 {
		t.Errorf("CarryLen after a broken OSC = %d, want 1", got)
	}
}

// openerProbe derives, from clipboard.StripANSI alone, the set of bytes x for
// which "ESC x" begins a form longer than two bytes. For several continuations
// c it strips "ESC x c" and compares with the strip of c alone: a two-byte
// escape removes exactly "ESC x" and leaves the same as c; a byte that matches
// nothing leaves "ESC x" in place; a longer form consumes part of c, so it does
// neither. The continuations avoid ESC except as the end of ST, and ST only
// follows a body, so a later escape in c cannot pose as the one under test.
func openerProbe() map[byte]bool {
	conts := []string{"0;t\x07", "0;t\x1b\\", "1;2m", "B", "0;1 q"}
	set := map[byte]bool{}
	for x := byte(0x20); x <= 0x7e; x++ {
		for _, c := range conts {
			got := clipboard.StripANSI("\x1b" + string(rune(x)) + c)
			if got != clipboard.StripANSI(c) && !strings.HasPrefix(got, "\x1b"+string(rune(x))) {
				set[x] = true
			}
		}
	}
	return set
}

// TestCarryLenTwoByteClass ties the second byte after ESC to ansiRe. The set of
// bytes that open a longer form is derived from StripANSI by openerProbe;
// CarryLen("ESC x") must be 2 for exactly those x in 0x20-0x7e and 0 for the
// rest. A longer form added to ansiRe under a byte now in its two-byte class
// makes the derived set larger than CarryLen's and fails here, if one of
// openerProbe's continuations completes the form. A byte removed from the
// two-byte class is not caught, because StripANSI then leaves "ESC x" whole and
// nothing would be left to carry. Outside that range, "ESC ESC" is carried by
// one byte, the second ESC (rule (c)), "ESC CR" by one byte, the CR (rule (b)),
// and every other control byte is not carried.
func TestCarryLenTwoByteClass(t *testing.T) {
	derived := openerProbe()
	for _, x := range []byte{'[', '(', ']'} {
		if !derived[x] {
			t.Errorf("probe did not find %q as an opener: the probe is broken or ansiRe changed", x)
		}
	}
	for x := byte(0x20); x <= 0x7e; x++ {
		if derived[x] {
			t.Logf("opener derived from StripANSI: %q", x)
		}
		s := "\x1b" + string(rune(x))
		want := 0
		if derived[x] {
			want = 2
		}
		if got := CarryLen(s); got != want {
			t.Errorf("CarryLen(ESC %#x) = %d, want %d (StripANSI opener: %v)", x, got, want, derived[x])
		}
	}
	for x := 0; x < 0x20; x++ {
		s := "\x1b" + string(rune(x))
		want := 0
		if x == 0x1b || x == '\r' {
			want = 1
		}
		if got := CarryLen(s); got != want {
			t.Errorf("CarryLen(ESC %#x) = %d, want %d", x, got, want)
		}
	}
}

// TestCarryLenCRThenEscape covers rule (b) with escapes behind the CR.
func TestCarryLenCRThenEscape(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"a\r\x1b[K", 4},                           // CR then a whole CSI
		{"a\r\x1b[K\x1b[0m", 8},                    // two whole escapes
		{"a\r\x1b[K\x1b[", 6},                      // a whole escape, then an unfinished one
		{"a\r\x1b]0;t\x07", 7},                     // OSC
		{"a\r\x1b[Kb", 0},                          // text behind the escape: the CR is not before an LF
		{"a\r\x1b[K\r", 1},                         // a second CR takes over
		{"a\r\x1b[K\n", 0},                         // already joined
		{"a\r" + strings.Repeat("\x1b[K", 100), 0}, // past the 256-byte window
		// A lone 0xC2 behind the CR may become U+009B (W-B of review 4a-p).
		{"a\r\xc2", 2},
		{"a\r\x1b[K\xc2", 5},
		{"a\r\xc2\xa9", 0}, // a whole rune after the CR: text, not an escape
		// A CR inside a complete OSC body is not a candidate (W-A of review 4a-p).
		{"x\x1b]0;\r\x1b\\", 0},
		{"x\x1b]0;\r\x07", 0},
		{"x\x1b]0;a\rb\x07", 0},
		// An unfinished OSC is carried whole by rule (c), which is longer.
		{"x\x1b]0;\r", 5},
	}
	for _, c := range cases {
		if got := CarryLen(c.in); got != c.want {
			t.Errorf("CarryLen(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

// TestCarryLenCSIEdges covers where a CSI starts to be whole or broken.
func TestCarryLenCSIEdges(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"x\x1b[12;3", 6},  // parameters so far
		{"x\x1b[12 ", 5},   // an intermediate byte so far
		{"x\x1b[ 1", 0},    // a parameter after an intermediate is not CSI
		{"x\x1b[12;3m", 0}, // whole
		{"x\x1b[\x01", 0},  // a control byte breaks it
		{"x\u009b1;", 4},   // 8-bit, in progress
		{"x\x1b(", 2},
		{"x\x1b(B", 0},
		{"x\x1b(\x01", 0},
		{"x\x1b]abc", 5},
		{"x\x1b]abc\x07", 0},
	}
	for _, c := range cases {
		if got := CarryLen(c.in); got != c.want {
			t.Errorf("CarryLen(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

// TestCarryLenUTF8 cuts a two-, three- and four-byte character at each byte.
func TestCarryLenUTF8(t *testing.T) {
	for _, ch := range []string{"é", "€", "😀"} {
		for n := 1; n < len(ch); n++ {
			s := "ab" + ch[:n]
			if got := CarryLen(s); got != n {
				t.Errorf("CarryLen(%q cut to %d bytes) = %d, want %d", ch, n, got, n)
			}
		}
		if got := CarryLen("ab" + ch); got != 0 {
			t.Errorf("CarryLen(whole %q) = %d, want 0", ch, got)
		}
	}
}

// TestCarryLenOthers covers a final carriage return, invalid bytes, an empty
// string and an unterminated OSC past the carry limit.
func TestCarryLenOthers(t *testing.T) {
	if got := CarryLen("abc\r"); got != 1 {
		t.Errorf("final CR: got %d, want 1", got)
	}
	if got := CarryLen("abc\r\n"); got != 0 {
		t.Errorf("CRLF: got %d, want 0", got)
	}
	if got := CarryLen("abc\r\r"); got != 1 {
		t.Errorf("two final CRs: got %d, want 1", got)
	}
	for _, s := range []string{"abc\xff", "abc\x80", "abc\xc3\x28", "abc\xf0\x28"} {
		if got := CarryLen(s); got != 0 {
			t.Errorf("CarryLen(%q) = %d, want 0 (an invalid byte is not carried)", s, got)
		}
	}
	if got := CarryLen(""); got != 0 {
		t.Errorf("CarryLen(\"\") = %d", got)
	}
	// An OSC whose ESC is 300 bytes from the end is past the limit.
	long := "\x1b]" + strings.Repeat("a", 298)
	if got := CarryLen(long); got != 0 {
		t.Errorf("300-byte unterminated OSC: got %d, want 0", got)
	}
	// At exactly 256 bytes it is carried; at 257 it is not.
	for _, c := range []struct{ n, want int }{{256, 256}, {257, 0}} {
		s := "\x1b]" + strings.Repeat("a", c.n-2)
		if got := CarryLen(s); got != c.want {
			t.Errorf("%d-byte unterminated OSC: got %d, want %d", c.n, got, c.want)
		}
	}
	// An incomplete rune inside an unfinished OSC is carried with it.
	if got := CarryLen("\x1b]caf\xc3"); got != 6 {
		t.Errorf("OSC ending in half a rune: got %d, want 6", got)
	}
}

// TestCarryThenScrubEqualsWholeScrub is the property CarryLen exists for: cut a
// text anywhere, scrub the first part without its carried tail, and scrub the
// tail with the second part, and the two outputs joined equal scrubbing the text
// whole. It fails if any rule of CarryLen is removed, for the sample that needs it.
func TestCarryThenScrubEqualsWholeScrub(t *testing.T) {
	texts := []string{
		"caf\u00e9 \u20ac \U0001f600 end",
		"line one\r\nline two\r\n",
		"a\x1b[31mred\x1b[0mb",
		"a\x1b]0;title\x07b",
		"a\x1b]0;title\x1b\\b",
		"a\x1b(Bb\x1bMc",
		"a\u009b31mb",
		"mixed \u00e9\x1b[1;2mx\r\ny\x1b]8;;http://e.example\x1b\\link\x1b]8;;\x1b\\",
		"stray \x1b not a sequence",
		"a\r\x1b[K\nb",
		"a\r\x1b[K\x1b[0m\nb",
		"a\r\x1b]0;t\x07\nb",
		"a\r\x1b[K\r\x1b[K\nb",
		// W-A of review 4a-p: a CR inside a complete OSC that ends in ST or BEL.
		"x\x1b]0;\r\x1b\\y",
		"x\x1b]0;a\rb\x1b\\y",
		"x\x1b]0;\r\x07y",
		"a\x1b]0;t\r\x1b\\\nb",
		// W-B: a CR followed by half of U+009B, the 8-bit CSI introducer.
		"a\r\xc2\x9bm\nb",
		"a\r\x1b[K\xc2\x9bm\nb",
		"a\r\xc2\x9b0;x\nb",
		"a\r\xc2\xa9b",
	}
	for _, text := range texts {
		for cut := 0; cut <= len(text); cut++ {
			first, second := text[:cut], text[cut:]
			carry := CarryLen(first)
			got := Scrub(first[:len(first)-carry]) + Scrub(first[len(first)-carry:]+second)
			if want := Scrub(text); got != want {
				t.Errorf("text %q cut at %d: got %q, want %q", text, cut, got, want)
			}
		}
	}
}

// TestCarryLenCRWindowBoundary is the rule (b) boundary (S-b of review 4a-p): a
// CR and the complete escapes behind it are carried when together they are 256
// bytes, and not at 257.
func TestCarryLenCRWindowBoundary(t *testing.T) {
	// esc builds exactly n bytes of complete escapes from three-byte CSIs and,
	// when the remainder needs it, two-byte ones.
	esc := func(n int) string {
		var b strings.Builder
		for b.Len() < n {
			if n-b.Len() == 2 || n-b.Len() == 4 {
				b.WriteString("\x1bM")
			} else {
				b.WriteString("\x1b[K")
			}
		}
		return b.String()
	}
	for _, c := range []struct{ escBytes, want int }{
		{255, 256}, // CR + 255 = 256 bytes: carried
		{254, 255},
		{256, 0}, // CR + 256 = 257 bytes: past the window
	} {
		body := esc(c.escBytes)
		if len(body) != c.escBytes {
			t.Fatalf("test bug: built %d escape bytes, want %d", len(body), c.escBytes)
		}
		s := "a\r" + body
		if got := CarryLen(s); got != c.want {
			t.Errorf("CR + %d escape bytes: CarryLen = %d, want %d", c.escBytes, got, c.want)
		}
	}
}

// hostileCarryInput is the worst case CarryLen is built for: a long chunk with a
// complete OSC that holds carriage returns, then a full window of carriage
// returns each followed by a complete escape, so the 256-byte scan finds many
// candidates and crOutsideEscape has real work to do.
func hostileCarryInput() string {
	prefix := strings.Repeat("plain text line\n", 2048)
	osc := "\x1b]0;" + strings.Repeat("\r", 10) + "\x1b\\"
	tail := strings.Repeat("\r\x1b[K", 64)
	return prefix + osc + tail
}

// BenchmarkCarryLenHostile measures CarryLen on hostileCarryInput.
func BenchmarkCarryLenHostile(b *testing.B) {
	s := hostileCarryInput()
	b.SetBytes(int64(len(s)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = CarryLen(s)
	}
}

// BenchmarkCarryLenPlain is the common case: a chunk of ordinary text with no
// escape and no CR.
func BenchmarkCarryLenPlain(b *testing.B) {
	s := strings.Repeat("plain text line\n", 2048)
	b.SetBytes(int64(len(s)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = CarryLen(s)
	}
}
