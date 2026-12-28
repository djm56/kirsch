package tui

import (
	"strings"
	"unicode"

	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"

	"github.com/djm56/kirsch/internal/textsafe"
)

// userRowKind says how a text row of a user block joins the row above it. It
// is drawn as a marker in the block's gutter column (Glyphs.UserLine,
// UserWrap, UserBreak), which lies outside the text area, so no character of
// the text can draw it.
type userRowKind int

const (
	// userRowLine is the first row of a stored line.
	userRowLine userRowKind = iota
	// userRowWrap continues the line after exactly one space, which is not
	// drawn. The row above it ends in a character other than a space.
	userRowWrap
	// userRowBreak continues the line with nothing dropped. For text whose
	// characters are each one cell wide, the row above it is exactly the text
	// width: it is either all spaces or ends in a character other than a space.
	userRowBreak
)

// userRow is one text row of a user block before its marker is drawn.
type userRow struct {
	kind userRowKind
	text string
}

// userGutterW is the cells a user block's gutter takes from the left of each
// text row: the marker, then one space.
func userGutterW(g Glyphs) int {
	return max(cellWidth(g.UserLine), cellWidth(g.UserWrap), cellWidth(g.UserBreak)) + 1
}

// userMark returns the gutter glyph for a row kind.
func userMark(g Glyphs, k userRowKind) string {
	switch k {
	case userRowLine:
		return g.UserLine
	case userRowWrap:
		return g.UserWrap
	case userRowBreak:
		return g.UserBreak
	}
	return g.UserLine
}

// userCluster is one grapheme cluster of a line being wrapped.
type userCluster struct {
	s     string
	w     int
	space bool
}

// wrapUser splits one stored line of a user block into rows of at most w
// cells, for renderUser. It is wrap's counterpart for user text, and differs
// from it so that the line can be read back from the rows and their kinds:
//
//   - Spaces are content. Leading spaces are kept in full, however wide, and
//     a run of spaces is never consumed except for its first space at a soft
//     break.
//   - A soft break is taken only at the first space of a run, after a
//     character other than a space. That one space is dropped; the rest of
//     the run starts the next row, which is a userRowWrap row.
//   - Where no soft break fits, the row takes as many clusters as fit in w
//     cells, nothing is dropped, and the next row is a userRowBreak row. A row
//     cut this way ends in
//     a space only when it is all spaces, because a row holding a character
//     other than a space before its trailing spaces had a soft break
//     available.
//
// The first row of the line is userRowLine; the last row ends where the line
// does. An empty line is one empty row. A line whose last character is a
// space dropped at a soft break ends with an empty userRowWrap row; Expand
// sends no line ending in a space. Before splitting, tabs are expanded and
// every other character unicode.IsSpace accepts becomes a space, as in wrap.
// A cluster wider than w (w=1 and a two-cell character) is emitted alone on a
// row of its own. w is clamped to at least 1.
//
// The line equals its rows joined, with one space before each userRowWrap row
// and nothing before each userRowBreak row. A screen does not draw a row's
// trailing spaces, but for one-cell characters a row above a userRowBreak row
// is exactly w cells, so one that shows only spaces is w spaces, and any
// other row above a break or a wrap ends in a character other than a space. TestUserBlockDrawingIsInjective reads lines back from the screen that
// way.
func wrapUser(s string, w int) []userRow {
	if w < 1 {
		w = 1
	}
	s = strings.Map(func(r rune) rune {
		if r != ' ' && unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, textsafe.ExpandTabs(s))
	var cls []userCluster
	state := -1
	for rest := s; rest != ""; {
		var c string
		c, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
		cls = append(cls, userCluster{s: c, w: runewidth.StringWidth(c), space: c == " "})
	}
	if len(cls) == 0 {
		return []userRow{{kind: userRowLine}}
	}
	join := func(part []userCluster) string {
		var b strings.Builder
		for _, c := range part {
			b.WriteString(c.s)
		}
		return b.String()
	}
	softAt := func(k, start int) bool {
		return k > start && k < len(cls) && cls[k].space && !cls[k-1].space
	}
	var out []userRow
	kind := userRowLine
	for i := 0; ; {
		j, width, soft := i, 0, -1
		for j < len(cls) && width+cls[j].w <= w {
			if softAt(j, i) {
				soft = j
			}
			width += cls[j].w
			j++
		}
		if j == len(cls) {
			out = append(out, userRow{kind: kind, text: join(cls[i:j])})
			return out
		}
		if softAt(j, i) {
			soft = j
		}
		if soft >= 0 {
			out = append(out, userRow{kind: kind, text: join(cls[i:soft])})
			i, kind = soft+1, userRowWrap
			if i == len(cls) { // the dropped space was the line's last character
				out = append(out, userRow{kind: kind})
				return out
			}
			continue
		}
		if j == i {
			j = i + 1 // one cluster wider than w
		}
		out = append(out, userRow{kind: kind, text: join(cls[i:j])})
		i, kind = j, userRowBreak
	}
}
