package tui

import (
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"

	"github.com/djm56/kirsch/internal/textsafe"
)

// This file is the only place in the package that may name a colour. Every
// other file reaches colour through a semantic Style. ui-spec §10.1.

// Timing constants. ui-spec §11.
const (
	SpinnerFrame    = 100 * time.Millisecond // 10fps reads as smooth, costs little
	StreamCoalesce  = 50 * time.Millisecond  // or on newline, whichever comes first
	CmdOutCoalesce  = 100 * time.Millisecond // output is chunkier than tokens
	DoubleInterrupt = time.Second            // double Ctrl+C window
)

// PasteWarnBytes is the default paste size above which the user is asked first
// (config key ui.paste_warn_kib, 8). §7.2. Options.PasteWarnBytes sets the size
// in force for a Model.
const PasteWarnBytes = 8 << 10

// PreviewLines is the default number of lines shown in a tool card preview
// (config key ui.preview_lines, 10). When a tool card has more output, a marker
// shows the hidden count. ui-spec §3.3. Options.PreviewLines sets the number in
// force for a Model.
const PreviewLines = 10

// MaxRenderedLineWidth caps a single rendered line. ui-spec §7.1. The value
// lives in textsafe, where Sanitize applies it.
const MaxRenderedLineWidth = textsafe.MaxRenderedLineWidth

// Caps is what the terminal can do. It is resolved once, at construction, and
// injected — nothing in the render path reads the environment, so the fallback
// states are reachable in a test without touching process-global state.
type Caps struct {
	Colour  bool
	Unicode bool
}

// DetectCaps resolves terminal capabilities from the environment. It is called
// once, from main, and never from inside the package. ui-spec §7.3.
//
// Colour is off when NO_COLOR is set to a non-empty value, when TERM is "dumb"
// or empty, or when out is not a character device (a nil out or a failed Stat
// skips this check and leaves colour as the other two conditions set it). An
// empty NO_COLOR is treated as unset, the no-color.org convention (operator
// decision O18).
func DetectCaps(out *os.File) Caps {
	colour := os.Getenv("NO_COLOR") == ""
	if os.Getenv("TERM") == "dumb" || os.Getenv("TERM") == "" {
		colour = false
	}
	if out != nil {
		if fi, err := out.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
			colour = false // not a TTY: piped or redirected
		}
	}
	return Caps{Colour: colour, Unicode: unicodeLocale()}
}

func unicodeLocale() bool {
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return strings.Contains(strings.ToUpper(v), "UTF-8") ||
				strings.Contains(strings.ToUpper(v), "UTF8")
		}
	}
	return false
}

// Style paints one fragment. Every caller passes it text containing no newline,
// and a Style adds only escape sequences, so it cannot change the line count or
// the cell width of what it paints — which is what makes "layout is identical
// with and without colour" (§12) a structural property rather than a
// convention. The markdown renderer (markdown.go) relies on the same split: it
// lays rows out on unstyled runs and calls Styles only when it draws them.
type Style func(string) string

func identity(s string) string { return s }

// Styles is the semantic palette. ui-spec §10.1.
type Styles struct {
	Text        Style // 253 — body text, tool output, action labels
	Muted       Style // 248 — metadata between · delimiters
	Dim         Style // 245 — placeholders, suggestions, backgrounded cells
	Accent      Style // 117 — header title, tool glyphs, selection gutter
	Success     Style // 120 — ✓, [y], [a], diff additions
	Error       Style // 203 — ✗, [n], diff deletions, error card
	Warning     Style // 215 — dirty marker, approval required, cap marker
	Hunk        Style // 123 — diff @@ headers
	Border      Style // 244 — separators and unfocused borders
	BorderFocus Style // 117 — focused modal border
	Bold        Style // tool names; headings and bold text in a rendered reply
	Italic      Style // italic text in a rendered reply
	Strike      Style // struck-through text in a rendered reply
	CodeBg      Style // 235 — fenced tool-output panels
	SelectionBg Style // 236 — selected card interior

	// Syntax roles. §10.1.
	SynKeyword Style // 141 — keywords
	SynString  Style // 180 — strings; inline code in a rendered reply
	SynNumber  Style // 216 — numbers and other literals
	SynType    Style // 152 — type, class and keyword-type names
}

// PaletteSGR lists every SGR parameter string the package is allowed to emit.
// The golden tests assert that nothing outside this set reaches View(), which
// is the automated form of "no raw colour numbers outside styles.go".
//
// The check is per parameter group: the text between "\x1b[" and "m". lipgloss
// writes one attribute or one colour per group, and Kirsch nests styles rather
// than combining them in one lipgloss style, so a group such as "1;38;5;117"
// is not emitted and is not listed. The attribute codes are 1 (bold), 3
// (italic) and 9 (strikethrough). Entries 22, 23, 29 and 39 are the codes that
// close bold, italic, strikethrough and the foreground; lipgloss closes with
// "0" and does not emit them, and they are listed because ui-spec §13
// property 3 allows them. Of these only 29 is emitted: Strike closes with it.
var PaletteSGR = map[string]bool{
	"0": true, "": true, "1": true, "3": true, "9": true,
	"22": true, "23": true, "29": true, "39": true,
	"38;5;253": true, "38;5;248": true, "38;5;245": true, "38;5;117": true,
	"38;5;120": true, "38;5;203": true, "38;5;215": true, "38;5;123": true,
	"38;5;244": true, "48;5;235": true, "48;5;236": true,
	"38;5;141": true, "38;5;180": true, "38;5;216": true, "38;5;152": true,
}

// NewRenderer builds a renderer with an explicit colour profile.
//
// This must never fall back to lipgloss's package-level default: that renderer
// is built from os.Stdout, which is not a TTY under `go test`, so termenv
// resolves it to Ascii and silently strips every colour. A "coloured" golden
// captured that way is byte-identical to the plain one and the test passes
// forever while proving nothing.
func NewRenderer(colour bool) *lipgloss.Renderer {
	profile := termenv.Ascii
	if colour {
		profile = termenv.ANSI256
	}
	r := lipgloss.NewRenderer(io.Discard, termenv.WithProfile(profile))
	// SetColorProfile is required, not belt-and-braces: without it lipgloss
	// ignores the termenv option and falls back to EnvColorProfile(), which
	// inspects the writer — and the writer here is io.Discard, which is not a
	// TTY, so every style would silently resolve to Ascii and emit nothing.
	r.SetColorProfile(profile)
	r.SetHasDarkBackground(true) // never probe: HasDarkBackground writes OSC 11 and waits
	return r
}

// NewStyles resolves the palette. With colour off every Style is the identity
// function, so not a single escape byte is emitted.
func NewStyles(r *lipgloss.Renderer, colour bool) *Styles {
	if !colour {
		return &Styles{
			Text: identity, Muted: identity, Dim: identity, Accent: identity,
			Success: identity, Error: identity, Warning: identity, Hunk: identity,
			Border: identity, BorderFocus: identity, Bold: identity,
			Italic: identity, Strike: identity,
			CodeBg: identity, SelectionBg: identity,
			SynKeyword: identity, SynString: identity,
			SynNumber: identity, SynType: identity,
		}
	}
	fg := func(n string) Style {
		st := r.NewStyle().Foreground(lipgloss.Color(n))
		return func(x string) string { return st.Render(x) }
	}
	bg := func(n string) Style {
		st := r.NewStyle().Background(lipgloss.Color(n))
		return func(x string) string { return st.Render(x) }
	}
	bold := r.NewStyle().Bold(true)
	italic := r.NewStyle().Italic(true)
	// lipgloss draws strikethrough one rune at a time, closing each rune with a
	// full reset, which would end the colour, bold and italic around the run
	// after its first rune. Strike is therefore Kirsch's own pair of codes: set
	// strikethrough (9) and clear it (29), both in PaletteSGR, with nothing else
	// reset in between.
	strike := func(x string) string { return "\x1b[9m" + x + "\x1b[29m" }
	// Every foreground token clears 3:1 against a dark ground, and every token
	// carrying words clears 4.5:1. The first palette did not: dim at 240 was
	// 2.3:1 and border at 238 was 1.7:1, which made placeholders, the
	// onboarding suggestions and every separator rule read as washed-out grey
	// on a real dark terminal. ui-spec §10.1.
	return &Styles{
		Text:        fg("253"),
		Muted:       fg("248"),
		Dim:         fg("245"),
		Accent:      fg("117"),
		Success:     fg("120"),
		Error:       fg("203"),
		Warning:     fg("215"),
		Hunk:        fg("123"),
		Border:      fg("244"),
		BorderFocus: fg("117"),
		Bold:        func(x string) string { return bold.Render(x) },
		Italic:      func(x string) string { return italic.Render(x) },
		Strike:      strike,
		CodeBg:      bg("235"),
		SelectionBg: bg("236"),
		SynKeyword:  fg("141"),
		SynString:   fg("180"),
		SynNumber:   fg("216"),
		SynType:     fg("152"),
	}
}

// Flat collapses every role to dim. Used for the transcript behind an open
// modal (screens 05 and 06): a different style set over the same structure, so
// the line count is untouched.
func (s *Styles) Flat() *Styles {
	d := s.Dim
	return &Styles{
		Text: d, Muted: d, Dim: d, Accent: d, Success: d, Error: d,
		Warning: d, Hunk: d, Border: d, BorderFocus: d, Bold: d,
		Italic: d, Strike: d,
		CodeBg: identity, SelectionBg: identity,
		SynKeyword: d, SynString: d, SynNumber: d, SynType: d,
	}
}

// Glyphs is the glyph table with its ASCII fallback. ui-spec §10.2.
//
// Several fallbacks are multi-cell strings ("[ok]" is four), so every width
// calculation must go through cellWidth and never assume 1.
type Glyphs struct {
	Collapsed string // ▸ / >
	Expanded  string // ▾ / v
	Running   string // ◐ / *  — the card badge, not the status-bar spinner
	Pending   string // ◌ / .
	OK        string // ✓ / [ok]
	Err       string // ✗ / [err]
	Cancelled string // ⊘ / [canc]
	Trunc     string // ⋯ / ...
	Dirty     string // ● / *
	Warn      string // ⚠ / !
	New       string // ↓ / v
	Caret     string // ▌ / _
	CaretAlt  string // ▐ / #  — the caret's stand-in, see caretFor in composer.go
	Gutter    string // ┃ / |
	// UserLine, UserWrap and UserBreak mark each text row of a user block in
	// its own column, left of the text (renderUser, userblock.go): the first
	// row of a stored line, a row that continues it after a dropped space, and
	// a row that continues it with nothing dropped. The three differ in the
	// ASCII table as in the Unicode one.
	UserLine  string // │ / |
	UserWrap  string // ┆ / :
	UserBreak string // ┼ / +
	Bullet    string // · / .
	MdBullet  string // • / -  (list bullet in a rendered reply)
	Sep       string // ─ / -  (header fill and separator rules)
	BarTrack  string // │ / |  (scrollbar track, ui-spec §2.4)
	BarThumb  string // ┃ / #  (scrollbar thumb, ui-spec §2.4)

	BoxTL, BoxTR, BoxBL, BoxBR string
	BoxH, BoxV, BoxLT, BoxRT   string
	UpArrow, DownArrow         string // ↑ / ^ and ↓ / v  for modal clipping markers

	Unicode bool     // true for Unicode glyphs, false for ASCII fallback
	Spinner []string // status-bar animation frames
}

var (
	spinnerUTF8  = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	spinnerASCII = []string{"-", "\\", "|", "/"}
)

// NewGlyphs returns the Unicode table, or the ASCII fallback when the locale is
// not UTF-8.
//
// CaretAlt is drawn only where the text under the cursor is already the caret
// glyph, so the two only have to differ from one another — nothing else about
// the pair is load-bearing. Both are one cell, which is what lets either of
// them be padded to the width of what it covers by the same rule.
func NewGlyphs(unicode bool) Glyphs {
	if !unicode {
		return Glyphs{
			Collapsed: ">", Expanded: "v", Running: "*", Pending: ".",
			OK: "[ok]", Err: "[err]", Cancelled: "[canc]", Trunc: "...",
			Dirty: "*", Warn: "!", New: "v", Caret: "_", CaretAlt: "#",
			Gutter:   "|",
			UserLine: "|", UserWrap: ":", UserBreak: "+",
			Bullet: ".", MdBullet: "-", Sep: "-",
			BarTrack: "|", BarThumb: "#",
			BoxTL: "+", BoxTR: "+", BoxBL: "+", BoxBR: "+",
			BoxH: "-", BoxV: "|", BoxLT: "+", BoxRT: "+",
			UpArrow: "^", DownArrow: "v",
			Unicode: false,
			Spinner: spinnerASCII,
		}
	}
	return Glyphs{
		Collapsed: "▸", Expanded: "▾", Running: "◐", Pending: "◌",
		OK: "✓", Err: "✗", Cancelled: "⊘", Trunc: "⋯",
		Dirty: "●", Warn: "⚠", New: "↓", Caret: "▌", CaretAlt: "▐",
		Gutter:   "┃",
		UserLine: "│", UserWrap: "┆", UserBreak: "┼",
		Bullet: "·", MdBullet: "•", Sep: "─",
		BarTrack: "│", BarThumb: "┃",
		BoxTL: "┌", BoxTR: "┐", BoxBL: "└", BoxBR: "┘",
		BoxH: "─", BoxV: "│", BoxLT: "├", BoxRT: "┤",
		UpArrow: "↑", DownArrow: "↓",
		Unicode: true,
		Spinner: spinnerUTF8,
	}
}

// okLabel is "✓ ok" in Unicode and "[ok]" in ASCII — four cells either way,
// which is what lets screen 11 be a width-preserving twin of screen 03.
func (g Glyphs) okLabel() string {
	if g.OK == "[ok]" {
		return g.OK
	}
	return g.OK + " ok"
}

// asciiFold downgrades typographic characters that a non-UTF-8 terminal cannot
// display. The §10.2 table covers Kirsch's own glyphs; this covers characters
// that arrive inside content — an em dash in a card title, smart quotes in a
// commit message — which would otherwise render as mojibake on exactly the
// terminals the fallback exists to serve.
var asciiFold = strings.NewReplacer(
	"—", "-", "–", "-", "‘", "'", "’", "'", "“", `"`, "”", `"`,
	"…", "...", "·", ".", "‹", "<", "›", ">", "−", "-",
)

// Fold returns s with non-ASCII typography downgraded when the terminal cannot
// render it, and unchanged otherwise.
func (g Glyphs) Fold(s string) string {
	if g.BoxH != "-" { // unicode table in use
		return s
	}
	return asciiFold.Replace(s)
}

func init() {
	// East Asian ambiguous-width characters must measure as 1, matching what
	// the reference grids assume. Set once, package-wide.
	runewidth.DefaultCondition.EastAsianWidth = false
}
