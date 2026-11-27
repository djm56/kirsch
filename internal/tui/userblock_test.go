package tui

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/command"
)

// injectiveAlphabet, injectiveMaxLen and injectiveTextWidths bound the
// exhaustive part of TestUserBlockDrawingIsInjective: every string over the
// alphabet up to injectiveMaxLen characters, at each text width (the width
// wrapUser gets, the card width less the gutter). The alphabet holds two
// letters, so a cut inside a word is seen, the space and the newline.
const (
	injectiveAlphabet = "ab \n"
	injectiveMaxLen   = 9
)

var injectiveTextWidths = []int{1, 2, 3, 4, 5, 6, 8}

// injectiveRandomCardWidths are the card widths (renderCtx.W) of the random
// part: 36 is a 40-column terminal, the smallest that shows the transcript,
// with the selection gutter drawn; 78 is an 80-column terminal; 118 is a wide
// one. injectiveRandomSeed fixes the strings, and injectiveRandomCount is how
// many are drawn at each width.
var injectiveRandomCardWidths = []int{36, 58, 78, 118}

const (
	injectiveRandomSeed  = 20261127
	injectiveRandomCount = 3000
)

// plainASCIIContext is a renderCtx with colour off and the ASCII glyph table,
// the case in which the gutter markers have the fewest shapes to differ by.
func plainASCIIContext(w int) renderCtx {
	return renderCtx{W: w, Sty: NewStyles(NewRenderer(false), false), G: NewGlyphs(false)}
}

// screenOf draws one transcript item through renderItem and returns its rows
// as a terminal shows them: each row with its trailing spaces removed, since
// a terminal draws nothing for them, joined with newlines.
func screenOf(it Item, ctx renderCtx) string {
	rows := renderItem(it, ctx)
	for i, r := range rows {
		rows[i] = strings.TrimRight(r, " ")
	}
	return strings.Join(rows, "\n")
}

// userItem is a user block holding s as the transcript stores sent text.
func userItem(s string) Item {
	return Item{Kind: KindUser, Text: &TextBlock{Lines: SanitizeLines(s)}}
}

// readUserBlock reads the sent text back from a user block's screen (as
// screenOf returns it), drawn with the ASCII glyphs at text width tw. It uses
// nothing but the screen and its width. Each text row is a marker, then a
// space, then the row's text. A "|" row starts a new line; a ":" row joins the
// row above with one space; a "+" row joins it directly, the row above being
// padded to tw with spaces when it shows only spaces (its trailing spaces are
// not drawn, and such a row is the full width). It returns an error for a row
// it cannot parse.
func readUserBlock(screen string, tw int) (string, error) {
	g := NewGlyphs(false)
	rows := strings.Split(screen, "\n")
	if len(rows) < 2 || !strings.HasPrefix(rows[0], g.Sep+g.Sep+" you") {
		return "", fmt.Errorf("no user rule and text rows in %q", screen)
	}
	var lines []string
	var cur strings.Builder
	prev := ""
	for i, r := range rows[1:] {
		if r == "" {
			return "", fmt.Errorf("row %d has no marker", i+1)
		}
		mark, text := r[:1], ""
		if len(r) > 1 {
			if r[1] != ' ' {
				return "", fmt.Errorf("row %d: no space after the marker: %q", i+1, r)
			}
			text = r[2:]
		}
		switch mark {
		case g.UserLine:
			if i > 0 {
				lines = append(lines, cur.String())
			}
			cur.Reset()
		case g.UserWrap:
			cur.WriteString(" ")
		case g.UserBreak:
			if strings.Trim(prev, " ") == "" {
				cur.WriteString(strings.Repeat(" ", tw-len(prev)))
			}
		default:
			return "", fmt.Errorf("row %d: unknown marker %q", i+1, mark)
		}
		cur.WriteString(text)
		prev = text
	}
	return strings.Join(append(lines, cur.String()), "\n"), nil
}

// projectSendable reports whether s is in the set the claim covers: no line
// ends in a space. Expand removes trailing spaces from every line and expands
// tabs, so every text a project command sends is in it (and is printable
// ASCII and newlines besides).
func projectSendable(s string) bool {
	return !strings.Contains(s+"\n", " \n")
}

// allStrings returns every string over alphabet of length 0 to n.
func allStrings(alphabet string, n int) []string {
	out := []string{""}
	level := []string{""}
	for range n {
		var next []string
		for _, p := range level {
			for _, c := range alphabet {
				next = append(next, p+string(c))
			}
		}
		out = append(out, next...)
		level = next
	}
	return out
}

// collisions draws each string with draw and returns, for each screen drawn by
// more than one string, a line naming two of them; at most limit lines. Each
// string and its screen are also passed to each, when it is not nil, so a
// caller can check the screen without drawing it again.
func collisions(strs []string, draw func(string) string, limit int, each func(s, screen string)) []string {
	seen := make(map[string]string, len(strs))
	var out []string
	for _, s := range strs {
		scr := draw(s)
		if each != nil {
			each(s, scr)
		}
		if other, ok := seen[scr]; ok {
			if len(out) < limit {
				out = append(out, fmt.Sprintf("%q and %q both draw\n%s", other, s, scr))
			}
			continue
		}
		seen[scr] = s
	}
	return out
}

// TestUserBlockDrawingIsInjective: entry point renderItem with a KindUser item
// holding SanitizeLines(s), which is what sendUser stores, drawn with colour
// off and the ASCII glyphs (plainASCIIContext); rows are compared as a terminal
// shows them (screenOf). It is the falsifier for amendment 111 (3)'s claim
// that a user block draws project command text one-to-one.
//
// Exhaustive part: every string over injectiveAlphabet up to injectiveMaxLen
// characters with no line ending in a space (projectSendable), at each of
// injectiveTextWidths. Two strings that draw the same screen fail the test,
// naming both. Each string must also be read back from its screen by
// readUserBlock, which shows the drawing loses nothing.
//
// Random part: injectiveRandomCount strings per width from injectiveRandomSeed,
// made of printable ASCII words, runs of spaces from one up to twice the text
// width, indents and empty lines, at each of injectiveRandomCardWidths; each
// must be read back from its screen.
//
// Outside the claim, and so not tested: characters wider than one cell, and
// characters a font draws alike (l, I and 1; O and 0).
func TestUserBlockDrawingIsInjective(t *testing.T) {
	g := NewGlyphs(false)
	gw := userGutterW(g)
	var domain []string
	for _, s := range allStrings(injectiveAlphabet, injectiveMaxLen) {
		if projectSendable(s) {
			domain = append(domain, s)
		}
	}
	for _, s := range domain {
		if got := strings.Join(SanitizeLines(s), "\n"); got != s {
			t.Fatalf("setup: SanitizeLines changed %q to %q; the stored text is not the sent text", s, got)
		}
	}
	for _, tw := range injectiveTextWidths {
		ctx := plainASCIIContext(tw + gw)
		draw := func(s string) string { return screenOf(userItem(s), ctx) }
		bad := 0
		readBack := func(s, scr string) {
			if got, err := readUserBlock(scr, tw); (err != nil || got != s) && bad < 5 {
				bad++
				t.Errorf("text width %d: %q read back as %q (%v) from\n%s", tw, s, got, err, scr)
			}
		}
		for _, c := range collisions(domain, draw, 5, readBack) {
			t.Errorf("text width %d: %s", tw, c)
		}
	}
	t.Logf("exhaustive: %d strings at %d text widths (informational)", len(domain), len(injectiveTextWidths))

	rng := rand.New(rand.NewPCG(injectiveRandomSeed, 0))
	for _, w := range injectiveRandomCardWidths {
		tw := w - gw
		ctx := plainASCIIContext(w)
		for range injectiveRandomCount {
			s := randomSendable(rng, tw)
			if line, why := command.FirstNonASCII(s); !projectSendable(s) || line != 0 || strings.Join(SanitizeLines(s), "\n") != s {
				t.Fatalf("setup: generated text is not one a project command sends (%d %s): %q", line, why, s)
			}
			scr := screenOf(userItem(s), ctx)
			if got, err := readUserBlock(scr, tw); err != nil || got != s {
				t.Errorf("card width %d: %q read back as %q (%v)", w, s, got, err)
				break
			}
		}
	}
}

// randomSendable returns a random text in projectSendable's set: one to six
// lines, each empty or an optional indent then printable ASCII words joined by
// runs of one to 2*tw spaces, weighted towards single spaces. No line is wider
// than command.MaxLineWidth, and no more than command.MaxBlankLines empty lines
// stand in a row, the limits on what a command may send.
func randomSendable(rng *rand.Rand, tw int) string {
	space := func() string {
		if rng.IntN(3) > 0 {
			return " "
		}
		return strings.Repeat(" ", 1+rng.IntN(2*tw))
	}
	lines := make([]string, 1+rng.IntN(6))
	blank := 0
	for i := range lines {
		if blank < command.MaxBlankLines && rng.IntN(6) == 0 {
			blank++
			continue
		}
		blank = 0
		var b strings.Builder
		if rng.IntN(4) == 0 {
			b.WriteString(space())
		}
		var word strings.Builder
		for w := range 1 + rng.IntN(40) {
			word.Reset()
			if w > 0 {
				word.WriteString(space())
			}
			for range 1 + rng.IntN(min(2*tw, 30)) {
				word.WriteByte(byte('!' + rng.IntN('~'-'!'+1)))
			}
			if b.Len()+word.Len() > command.MaxLineWidth {
				break
			}
			b.WriteString(word.String())
		}
		lines[i] = strings.TrimRight(b.String(), " ")
	}
	return strings.Join(lines, "\n")
}

// TestCollisionCheckFindsAssistantLookAlikes is the positive control for the
// collision check in TestUserBlockDrawingIsInjective, through the same
// function (collisions) over the same alphabet up to five characters, at card
// width 1. An assistant
// reply drawn plain (renderItem, KindAssistant, markdown off) goes through
// wrap, which drops the space at a wrap and draws a newline the same way, so
// the check must find look-alikes there: "a b" and "a\nb" both draw "a" over
// "b" at width 1, which is also asserted directly.
func TestCollisionCheckFindsAssistantLookAlikes(t *testing.T) {
	var domain []string
	for _, s := range allStrings(injectiveAlphabet, 5) {
		if projectSendable(s) {
			domain = append(domain, s)
		}
	}
	ctx := plainASCIIContext(1)
	draw := func(s string) string {
		return screenOf(Item{Kind: KindAssistant, Text: &TextBlock{Lines: SanitizeLines(s)}}, ctx)
	}
	if len(collisions(domain, draw, 1, nil)) == 0 {
		t.Fatal("no look-alikes found among assistant replies: the collision check cannot fail")
	}
	if draw("a b") != draw("a\nb") {
		t.Errorf("assistant %q and %q draw differently; wrap changed", "a b", "a\nb")
	}
}

// TestNonUserWrapUnchanged: entry point renderItem, for an assistant reply
// drawn plain (markdown off) and a notice, with colour off and ASCII glyphs.
// Their rows are exactly what wrap returns for the same text at the same
// width, with no gutter, for lines that wrap at a run of spaces, hard-break
// a long word and carry an indent wider than the width. The user block of the
// same text is drawn differently: the control that the samples reach the
// gutter's cases.
func TestNonUserWrapUnchanged(t *testing.T) {
	samples := []string{
		strings.Repeat("x", 20) + strings.Repeat(" ", 7) + "y",
		strings.Repeat("z", 50),
		strings.Repeat(" ", 30) + "indented",
		"two words",
	}
	ctx := plainASCIIContext(24)
	for _, s := range samples {
		got := renderItem(Item{Kind: KindAssistant, Text: &TextBlock{Lines: []string{s}}}, ctx)
		want := wrap(s, ctx.W)
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("assistant %q: rows %q, wrap gives %q", s, got, want)
		}
		got = renderItem(Item{Kind: KindNotice, Notice: &NoticeCard{Text: s}}, ctx)
		want = wrap(ctx.G.Bullet+" "+s, ctx.W)
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("notice %q: rows %q, wrap gives %q", s, got, want)
		}
		if user := renderItem(userItem(s), ctx); strings.Join(user[1:], "\n") == strings.Join(wrap(s, ctx.W), "\n") {
			t.Errorf("control: the user block of %q is drawn as wrap draws it", s)
		}
	}
}

// TestUserBlockRowKinds: entry point renderItem with a KindUser item, colour
// off and ASCII glyphs, at a card width of 12 (text width 10). One case per
// way a row is made: a soft wrap at a single space, a soft wrap keeping the
// rest of a run, an indent wider than the text width, a hard break inside a
// word, a row of spaces cut at the full width, and an empty line.
func TestUserBlockRowKinds(t *testing.T) {
	ctx := plainASCIIContext(12)
	cases := []struct {
		text string
		rows []string
	}{
		{"aaaa bbbb cccc", []string{"| aaaa bbbb", ": cccc"}},
		{"aaaaaaaa    bb", []string{"| aaaaaaaa", ":    bb"}},
		{strings.Repeat(" ", 12) + "ab", []string{"|", "+   ab"}},
		{strings.Repeat("x", 13), []string{"| xxxxxxxxxx", "+ xxx"}},
		{"a" + strings.Repeat(" ", 15) + "b", []string{"| a", ":", "+     b"}},
		{"a\n\nb", []string{"| a", "|", "| b"}},
	}
	for _, c := range cases {
		got := strings.Split(screenOf(userItem(c.text), ctx), "\n")[1:]
		if strings.Join(got, "\n") != strings.Join(c.rows, "\n") {
			t.Errorf("%q: rows %q, want %q", c.text, got, c.rows)
		}
	}
}

// TestUserBlockSpecExample: entry point renderItem with a KindUser item,
// colour off and the Unicode glyphs, at the 32-cell width of the example in
// ui-spec §3.1. The rows are the ones that example draws.
func TestUserBlockSpecExample(t *testing.T) {
	ctx := renderCtx{W: 32, Sty: NewStyles(NewRenderer(false), false), G: NewGlyphs(true)}
	got := screenOf(userItem("Fix the Divide validation, and add a test for b == 0\n\nThen run go test."), ctx)
	want := strings.Join([]string{
		"\u2500\u2500 you " + strings.Repeat("\u2500", 25),
		"\u2502 Fix the Divide validation, and",
		"\u2506 add a test for b == 0",
		"\u2502",
		"\u2502 Then run go test.",
	}, "\n")
	if got != want {
		t.Errorf("rows:\n%s\nwant:\n%s", got, want)
	}
}
