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

// TestCarryLenTwoByteClass ties the second byte after ESC to ansiRe: for every
// byte x, "ESC x" is carried exactly when it begins a longer form (OSC, CSI,
// charset) and is not carried when StripANSI removes it as a two-byte escape or
// matches nothing. A change to ansiRe's two-byte class fails here.
func TestCarryLenTwoByteClass(t *testing.T) {
	for x := 0; x < 0x80; x++ {
		s := "\x1b" + string(rune(x))
		stripped := clipboard.StripANSI(s) == ""
		opens := x == '[' || x == '(' || x == ']'
		want := 0
		if opens {
			want = 2
		}
		if x == 0x1b {
			want = 1 // "ESC ESC": the first is a stray, the second starts a form
		}
		if x == '\r' {
			want = 1 // rule (b): a final CR waits for a possible LF
		}
		if x == ']' && !stripped {
			t.Errorf("ESC ] is no longer removed as a two-byte escape: revisit CarryLen")
		}
		if !opens && stripped && CarryLen(s) != 0 {
			t.Errorf("CarryLen(ESC %#x) = %d, but StripANSI removes it whole", x, CarryLen(s))
		}
		if got := CarryLen(s); got != want {
			t.Errorf("CarryLen(ESC %#x) = %d, want %d", x, got, want)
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
