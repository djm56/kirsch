package tui

// The TUI's side of what a session_start hook adds (milestone 8.5, D5, D9, D12):
// the collapsed card that says context was added, and the /hooks view that shows
// the configured hooks and the context in full.
//
// The read-only line of /hooks (D9) is here (m85-d6); the event.ReadOnly arm and
// the read-only status segment are hookstatus.go, with the status segment that names
// a running hook (m85-d4).
//
// The context text never arrives in an event: event.ContextAdded.Lines is not read
// here, whatever a sender puts in it (D12). The text is pulled, by the Hooks
// callback, when the user opens /hooks. With no hook configured Model.Hooks is nil,
// no event.ContextAdded is sent, and none of this runs.

import (
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/event"
)

// HooksCommand is the name of the /hooks command. It is a built-in only while a
// hook is configured (Model.Hooks is set), so it is not in SlashCommands: a custom
// command may carry the name when no hook is configured, and cmd/kirsch reserves it
// (BuiltinCommands) when one is.
const HooksCommand = "hooks"

// BuiltinCommands returns the names a custom command may not take: SlashCommands,
// and HooksCommand when hooks is true. The slice is a copy.
func BuiltinCommands(hooks bool) []string {
	out := slices.Clone(SlashCommands)
	if hooks {
		out = append(out, HooksCommand)
	}
	return out
}

// builtinNames is BuiltinCommands for this model: HooksCommand is there exactly
// when /hooks is registered.
func (m Model) builtinNames() []string { return BuiltinCommands(m.Hooks != nil) }

// ContextAddedMsg is an event.ContextAdded: extra context was put in front of the
// model by something other than the user. The TUI draws it as a collapsed card of
// one row, from Source, Summary and Bytes. Lines is ignored, so no frontend event
// carries the text to the screen; /hooks pulls it (Model.Hooks).
type ContextAddedMsg = event.ContextAdded

// ContextCard is the collapsed card of an event.ContextAdded. Both strings are
// cleaned as single lines when the card is stored, since they come from config.
type ContextCard struct {
	// Source says where the context came from, `hook`.
	Source string
	// Summary is the one line the sender gave: the hook names, then `; truncated`
	// when the 16 KiB cap cut a text.
	Summary string
	// Bytes is the size of the context the model was given, never below zero.
	Bytes int
}

// applyContextAdded appends the card for a context-added event. It reads no text
// from the event (see ContextAddedMsg), and clamps a negative size to zero.
func (m Model) applyContextAdded(c ContextAddedMsg) (tea.Model, tea.Cmd) {
	m.appendBlock(Item{Kind: KindContext, Context: &ContextCard{
		Source:  SanitizeSingleLine(c.Source),
		Summary: SanitizeSingleLine(c.Summary),
		Bytes:   max(c.Bytes, 0),
	}})
	m.relayout(m.layout())
	return m, nil
}

// contextCardMinWhat is the fewest cells the card keeps for its source and summary
// before it gives up part of its tail instead.
const contextCardMinWhat = 8

// renderContext draws the collapsed card on one row, `▸ context added · hook: a, b ·
// 1,204 bytes · /hooks to view`. The tail is what gives way when the row is too
// narrow: first the pointer to /hooks, then the size, and only then is the source and
// summary cut with the truncation glyph, so the row never runs past ctx.W. Below the
// width of the glyph and label alone, the end of the row is cut. The card is always
// collapsed: it has nothing to expand, since the text is shown by /hooks.
func renderContext(c *ContextCard, ctx renderCtx) []string {
	dot := " " + ctx.G.Bullet + " "
	label := "context added"
	what := ctx.G.Fold(c.Source)
	if s := ctx.G.Fold(c.Summary); s != "" {
		if what != "" {
			what += ": "
		}
		what += s
	}
	size := comma(c.Bytes) + " bytes"
	tails := []string{dot + size + dot + "/hooks to view", dot + size, ""}

	// The fullest tail that still leaves the source and summary their minimum.
	head := cellWidth(ctx.G.Collapsed) + 1 + cellWidth(label)
	tail := ""
	for _, t := range tails {
		used := head + cellWidth(t)
		if what != "" {
			used += cellWidth(dot) + contextCardMinWhat
		}
		if used <= ctx.W {
			tail = t
			break
		}
	}

	row := ctx.Sty.Accent(ctx.G.Collapsed) + " " + ctx.Sty.Text(label)
	if what != "" {
		room := max(ctx.W-head-cellWidth(tail)-cellWidth(dot), 1)
		row += ctx.Sty.Muted(dot + truncEnd(what, room, ctx.G.Trunc))
	}
	row += ctx.Sty.Muted(tail)
	// Narrower than the fixed head (glyph and "context added"), nothing above can
	// make the row fit, so the end of the row is cut, glyph and all. Rows already
	// within ctx.W come back from truncEnd untouched.
	if ctx.W < 1 {
		return []string{""}
	}
	// The ASCII marker is three cells; where even it does not fit, cut with none.
	marker := ctx.G.Trunc
	if cellWidth(marker) > ctx.W {
		marker = ""
	}
	return []string{truncEnd(row, ctx.W, marker)}
}

// HookRow is one configured hook in the /hooks view.
type HookRow struct {
	// Name, Event and Source are the hook's name, its event and where it came from
	// (`global` or `project`). Name and Event are empty for a project hook list that
	// was refused whole, whose Reason is the problem.
	Name   string
	Event  string
	Source string
	// Taken is true when the hook runs; Reason says why it does not when it is not.
	Taken  bool
	Reason string
}

// HooksInfo is what /hooks shows.
type HooksInfo struct {
	// Rows are the configured hooks in effective order, taken or not.
	Rows []HookRow
	// Context is the hook-provided context exactly as the model reads it, label,
	// delimiters and nonce included, or "" when no hook supplied any.
	Context string
	// ReadOnly is the read-only line, or "" when the process is not read-only. The
	// model sets it from Model.ReadOnlyState when /hooks opens, so the view shows the
	// state the status segment shows (D9).
	ReadOnly string
}

// openHooksView opens the /hooks modal over the transcript. It is called only when
// Model.Hooks is set. The modal is a content modal, so it scrolls and wraps like
// any other, with a line-number column; its lines are built by hooksViewLines. They
// are read from the App when the command runs, so the view is as current as the
// command, and a /new cannot change them under an open modal, which takes every key.
func (m *Model) openHooksView() {
	info := m.Hooks()
	if m.ReadOnlyState != nil {
		if hook, ev, reason, ok := m.ReadOnlyState(); ok {
			info.ReadOnly = "read-only: hook " + strconv.Quote(hook) + " (" + ev + ") failed: " + reason
		}
	}
	m.openModal(ModalState{Kind: ModalContent, Title: "hooks", Lines: hooksViewLines(info)})
}

// hooksRowGap separates the columns of a hook's row. Two spaces and not the bullet
// of the status line: the longest ordinary row, `gate  patch_applied  project  not
// taken: not trusted`, is 52 cells, which is what the 80-column modal holds beside
// its line number (53), and a row cut across two display rows reads badly.
const hooksRowGap = "  "

// hooksViewLines builds the body of the /hooks modal: a heading and one row per
// hook (`name  event  source  taken`, or `  not taken: <reason>`), a blank row, then
// the heading of the context and its text in full. Every string that came from
// config or from a hook is cleaned: names, events and reasons as single lines, the
// context line by line, so an escape sequence in a hook's text cannot reach the
// terminal. With no hook configured at all the first heading says so; the command
// is not registered then, so that is only reachable from a test.
func hooksViewLines(info HooksInfo) []string {
	var out []string
	if len(info.Rows) == 0 {
		out = append(out, "hooks: none configured")
	} else {
		out = append(out, "hooks ("+itoa(len(info.Rows))+")")
	}
	for _, r := range info.Rows {
		var parts []string
		name := SanitizeSingleLine(r.Name)
		if name == "" {
			// A project list refused whole has no hooks to name, only a file.
			name = "(" + SanitizeSingleLine(r.Source) + " hooks)"
		}
		parts = append(parts, name)
		if ev := SanitizeSingleLine(r.Event); ev != "" {
			parts = append(parts, ev)
		}
		parts = append(parts, SanitizeSingleLine(r.Source))
		switch {
		case r.Taken:
			parts = append(parts, "taken")
		case r.Reason != "":
			parts = append(parts, "not taken: "+SanitizeSingleLine(r.Reason))
		default:
			parts = append(parts, "not taken")
		}
		out = append(out, strings.Join(parts, hooksRowGap))
	}
	// The read-only state, when it is set, is a row of its own under the hooks: it
	// is why a patch or command was refused, and it lasts until Kirsch exits.
	if info.ReadOnly != "" {
		out = append(out, SanitizeSingleLine(info.ReadOnly))
	}
	out = append(out, "")
	if info.Context == "" {
		return append(out, "hook-provided context: none")
	}
	out = append(out, "hook-provided context, as the model reads it:", "")
	return append(out, SanitizeLines(info.Context)...)
}
