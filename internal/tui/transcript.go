package tui

import (
	"strings"
	"time"

	"github.com/mattn/go-runewidth"

	"github.com/djm56/kirsch/internal/clipboard"
)

// ItemID identifies a transcript item. Zero is the none sentinel.
//
// Selection is held as an ID rather than an index because §3.9 requires it to
// survive new content arriving, and because from M4 the transcript is rebuilt
// by replaying a log — where indices mean nothing.
type ItemID uint64

// ItemKind tags the union below.
type ItemKind uint8

const (
	KindUser ItemKind = iota + 1
	KindAssistant
	KindTool
	KindApproval
	KindError
	KindNotice
	KindThinking
)

// Item is a closed tagged union: exactly one payload pointer is non-nil,
// selected by Kind.
//
// A tag rather than an interface, for three reasons. Fixtures read like the
// reference grids instead of like constructor calls; rendering has exactly one
// switch, so the rule that line counts must not change with colour has one
// place to be audited rather than one per kind; and the "never rewritten once
// terminal" guard has one place to live rather than one per payload type —
// see MutateTool, which is also where its limits are written down.
type Item struct {
	ID   ItemID
	Kind ItemKind

	Text     *TextBlock
	Tool     *ToolCard
	Approval *ApprovalCard
	Err      *ErrorCard
	Notice   *NoticeCard
	Thinking *ThinkingCard
}

// Selectable reports whether ↑/↓ stop on this item. Cards are selectable, and so
// is an assistant reply whose text block has at least one line. A reply with no
// lines is skipped, and so is a user message, because nothing can be done with
// either. ui-spec §3.9.
func (i Item) Selectable() bool {
	switch i.Kind {
	case KindTool, KindApproval, KindError, KindNotice, KindThinking:
		return true
	case KindAssistant:
		return i.Text != nil && len(i.Text.Lines) > 0
	default:
		return false
	}
}

// CardState is a card's lifecycle position. ui-spec §3.8.
type CardState uint8

const (
	StatePending   CardState = iota // ◌ awaiting approval or queued
	StateRunning                    // ◐ executing
	StateOK                         // ✓
	StateError                      // ✗
	StateCancelled                  // ⊘ turn cancelled mid-tool
)

// Terminal reports whether the card has reached a final state. A terminal card
// is frozen: it is never rewritten in place. ui-spec §3.8.
func (s CardState) Terminal() bool { return s >= StateOK }

// TextBlock is a user or assistant message. Lines are stored unwrapped —
// wrapping is a function of the current width, and the width changes on resize.
//
// Raw and Source both hold the text as the model sent it, unsanitised; they
// differ in when. Raw is the text accumulated by streaming deltas. It is empty
// for a block built from Lines directly, until its first delta seeds it with
// those already-sanitised Lines (see AppendText). While streaming, Lines is
// always recomputed from the whole of Raw, never per delta, because an escape
// sequence, a CRLF or a multi-byte rune can be split across two deltas.
//
// When a stream ends — the TurnCompleteMsg and TurnErrorMsg handlers and
// cancelTurn — Streaming is cleared, Raw is copied into Source and Raw is
// emptied, so only Lines and Source outlive the stream. (The test-only fake
// stream driver clears Streaming and leaves Raw; outside tests only AppendText
// reads Raw, and it refuses a block once Streaming is false.) A reply rebuilt
// on resume has Source set from the stored message and no Raw. Source is what
// the copy path reads once the stream has ended; see SourceText.
type TextBlock struct {
	Raw       string
	Source    string // the unsanitised text as the model sent it, kept after the stream ends
	Lines     []string
	Streaming bool // assistant only: render a trailing caret
	Cancelled bool // partial text from a cancelled turn stays, marked
}

// SourceText returns the text the copy path starts from: Source when the block
// has one, else Raw (a block still streaming), else its Lines joined with
// newlines. The Lines fallback is not reached in production, where every
// assistant block has Raw or Source; it exists for blocks that tests build from
// Lines alone. ui-spec §6, "Source text and payload".
func (t *TextBlock) SourceText() string {
	switch {
	case t.Source != "":
		return t.Source
	case t.Raw != "":
		return t.Raw
	}
	return strings.Join(t.Lines, "\n")
}

// ToolCard is one tool invocation. Out holds the full output: the preview is
// capped at ui.preview_lines (10 lines by default) at render time, never to the stored data,
// because the transcript is "what the user saw" and the user can always open
// the modal to see the full output.
type ToolCard struct {
	Name         string // rendered bold, as is an approval card's tool name
	Target       string
	Summary      string
	State        CardState
	Elapsed      time.Duration // zero when not applicable (a running card has none)
	Trunc        string        // upstream cap note, e.g. "truncated — 200KB cap"
	Out          []string
	Note         string // e.g. "session grant: go test"
	ApprovalItem ItemID // linked approval card; zero if unlinked
}

// ApprovalKind distinguishes the approval variants, which differ in whether
// they may offer a session grant and in the actions they show.
type ApprovalKind uint8

const (
	ApprovalPatch ApprovalKind = iota + 1
	ApprovalCommand
	// ApprovalLoop asks whether a repeated tool call may run again. It has no
	// session grant and no detail view.
	ApprovalLoop
)

// ApprovalOutcome is how the user resolved an approval.
type ApprovalOutcome uint8

const (
	Unresolved ApprovalOutcome = iota
	Approved
	ApprovedSession
	Rejected
	Cancelled
)

// ToAppOutcome converts a TUI ApprovalOutcome to an app-side ApprovalOutcome.
// It uses an exhaustive switch to ensure all values are handled and prevents
// silent casting errors between the two inverted enums. The app enum values are:
//   - 0: ApprovalOutcomeOnce
//   - 1: ApprovalOutcomeSession
//   - 2: ApprovalOutcomeDeny
//   - 3: ApprovalOutcomeCancelled
func ToAppOutcome(o ApprovalOutcome) int {
	switch o {
	case Approved:
		// User pressed 'y': approve once
		return 0 // ApprovalOutcomeOnce
	case ApprovedSession:
		// User pressed 'a': approve for session
		return 1 // ApprovalOutcomeSession
	case Rejected:
		// User pressed 'n': explicitly reject
		return 2 // ApprovalOutcomeDeny
	case Cancelled:
		// User pressed Esc: turn cancelled, approval denied
		return 3 // ApprovalOutcomeCancelled
	case Unresolved:
		// Unresolved should never be sent to the app, but handle it for safety
		return 3 // ApprovalOutcomeCancelled
	}
	// This line is unreachable if the switch is exhaustive, but the compiler
	// requires it for functions that don't always return explicitly.
	return 3 // ApprovalOutcomeCancelled
}

// FromAppOutcome converts an app approval outcome to a TUI approval outcome.
// It is the inverse of ToAppOutcome.
func FromAppOutcome(appOutcome int) ApprovalOutcome {
	switch appOutcome {
	case 0: // ApprovalOutcomeOnce
		return Approved
	case 1: // ApprovalOutcomeSession
		return ApprovedSession
	case 2: // ApprovalOutcomeDeny
		return Rejected
	case 3: // ApprovalOutcomeCancelled
		return Cancelled
	default:
		return Cancelled
	}
}

// ApprovalCard is a pending or resolved approval. ui-spec §3.4.
type ApprovalCard struct {
	Kind         ApprovalKind
	Title        string
	Subject      string // the collapsed form's summary, e.g. "2 files changed"
	Detail       []string
	GrantScope   string // argv prefix; must be empty for ApprovalPatch
	Outcome      ApprovalOutcome
	Elapsed      time.Duration
	RequestedAt  time.Time // timestamp when approval was requested; zero if not yet set
	DiffFilename string    // the filename shown in the diff modal (for patches only)
	Diff         []string
	Added        int
	Removed      int
	ToolItem     ItemID // linked tool card; zero if unlinked
}

// OffersSessionGrant reports whether [a] appears on this card.
//
// Derived, never stored. ADR 0006 is emphatic that `a` is offered for
// run_command only and never for apply_patch; a stored bool invites a fixture
// that sets it on a patch card, which is precisely the bug. A patch card has no
// scope to name, so the wrong state is unrepresentable.
func (a ApprovalCard) OffersSessionGrant() bool {
	return a.Kind == ApprovalCommand && a.GrantScope != ""
}

// ErrorCard is an infrastructure failure — not a tool error the model could
// handle, which stays a tool card with an ✗ badge. architecture.md §8.
type ErrorCard struct {
	Kind    string
	Message string
	Hint    string
	Detail  []string
}

// NoticeCard is a single dim line, no border. ui-spec §3.7.
type NoticeCard struct{ Text string }

// ThinkingCard is collapsed and dimmed throughout. Default off in v0.1.
//
// Raw is the unsanitised text accumulated by streaming deltas; Body is the
// sanitised text of a card built directly (the resume path), empty for a
// streamed card. Read the text through BodyLines, which picks whichever is set.
// renderThinking shows only Tokens; the text itself is never drawn.
type ThinkingCard struct {
	Tokens int
	Raw    string
	Body   []string
}

// BodyLines returns the card's text as sanitised lines. A streamed card keeps
// only Raw, so the sanitising happens here, per call, over all of Raw — not per
// delta. A card built from Body returns Body unchanged.
func (c *ThinkingCard) BodyLines() []string {
	if c.Raw != "" {
		return SanitizeLines(c.Raw)
	}
	return c.Body
}

// Transcript is the ordered list of items, plus an ID allocator and a revision
// counter the layout cache uses for invalidation.
type Transcript struct {
	items  []Item
	nextID ItemID
	rev    uint64
}

// Append adds an item and returns its assigned ID.
//
// Model code reaches this through Model.appendBlock, never directly: the
// transcript does not know where the viewport is, so the "↓ n new" count has to
// be taken one level up.
//
// TestAppendBlockIsTheOnlyAppendPath checks that mechanically by rejecting any
// `.Append(` call in a non-test file in this package outside appendBlock. It
// keys on the method name only, so it does not catch an append spelled some
// other way or one that writes t.items directly; that test's docblock lists
// what falls outside it.
func (t *Transcript) Append(it Item) ItemID {
	t.nextID++
	it.ID = t.nextID
	t.items = append(t.items, it)
	t.rev++
	return it.ID
}

// InsertBefore inserts it directly before the item with ID before and returns
// its assigned ID. It returns 0 and false, inserting nothing, when no item has
// that ID. It never calls Append, so Model.appendBlock stays the only append
// path; Model.insertBlockBefore is the caller and does the "↓ n new" count.
func (t *Transcript) InsertBefore(before ItemID, it Item) (ItemID, bool) {
	_, idx, ok := t.Find(before)
	if !ok {
		return 0, false
	}
	t.nextID++
	it.ID = t.nextID
	t.items = append(t.items, Item{})
	copy(t.items[idx+1:], t.items[idx:])
	t.items[idx] = it
	t.rev++
	return it.ID, true
}

// Items returns the underlying slice. Callers must not mutate it; use the
// Mutate* methods, which enforce the terminal-state guard.
func (t *Transcript) Items() []Item { return t.items }

// Len returns the item count.
func (t *Transcript) Len() int { return len(t.items) }

// Find returns the item with the given ID.
func (t *Transcript) Find(id ItemID) (Item, int, bool) {
	for i, it := range t.items {
		if it.ID == id {
			return it, i, true
		}
	}
	return Item{}, -1, false
}

// MutateTool applies fn to a tool card, refusing if the card has already
// reached a terminal state, so a late-arriving message cannot rewrite a card
// the user has already read. ui-spec §3.8.
//
// Not a seam the type system closes. Item.Tool and Item.Text are pointers, so
// any holder of an Item — from Find, or from ranging Items() — shares the
// payload and can write it directly, past whatever the method would have
// checked. cancelTurn sets it.Tool.State without coming through here, and is
// correct only because it tests for StateRunning itself. Route a new tool
// mutation through this method: writing the field is a decision to re-derive
// the guard by hand, and it skips t.rev — which costs nothing today only
// because nothing reads t.rev.
//
// Text has the same shape and one less method. cancelTurn, the TurnComplete
// and TurnError handlers and the scripted turn helper all clear
// it.Text.Streaming in the open, and the first three also move it.Text.Raw into
// it.Text.Source; AppendText only appends, so there is no guarded way to end a
// stream and that flag has no seam at all.
func (t *Transcript) MutateTool(id ItemID, fn func(*ToolCard)) bool {
	it, _, ok := t.Find(id)
	if !ok || it.Kind != KindTool || it.Tool.State.Terminal() {
		return false
	}
	fn(it.Tool)
	t.rev++
	return true
}

// AppendText appends to a streaming text block and refuses any other. Used by
// the fake stream driver and by the real assistant text delta path. The delta
// is added to the block's Raw text and Lines is recomputed with SanitizeLines
// over all of Raw, so the result equals sanitising the whole text at once,
// however the deltas split it. A streaming block that has Lines but no Raw
// (built directly with Lines, as the fake stream driver does) is seeded from
// its Lines. A finished block never reaches the seeding: every path that
// empties Raw also clears Streaming, and the Streaming check refuses it first.
// The recompute is linear in the text so far, per delta.
func (t *Transcript) AppendText(id ItemID, s string) bool {
	it, _, ok := t.Find(id)
	if !ok || it.Text == nil || !it.Text.Streaming {
		return false
	}
	raw := it.Text.Raw
	if raw == "" {
		raw = strings.Join(it.Text.Lines, "\n")
	}
	it.Text.Raw = raw + s
	it.Text.Lines = SanitizeLines(it.Text.Raw)
	t.rev++
	return true
}

// AppendThinking appends a fragment to an open thinking card. The fragment is
// added to Raw and nothing is sanitised here: BodyLines sanitises all of Raw
// when something reads it, for the same split-sequence reason as AppendText. A
// card that has Body but no Raw is seeded from Body, which is then cleared so
// Raw is the single source. The card's token count is approximated from the
// fragment so the collapsed card can show a plausible total; the exact usage
// arrives separately via UsageMsg.
func (t *Transcript) AppendThinking(id ItemID, s string) bool {
	it, _, ok := t.Find(id)
	if !ok || it.Thinking == nil {
		return false
	}
	raw := it.Thinking.Raw
	if raw == "" {
		raw = strings.Join(it.Thinking.Body, "\n")
		it.Thinking.Body = nil
	}
	it.Thinking.Raw = raw + s
	it.Thinking.Tokens += len(strings.Fields(s))
	t.rev++
	return true
}

// AppendCommandOutput appends one output chunk to a running tool card. The
// chunk is sanitised before storage so malicious tool output cannot inject
// ANSI escapes into the transcript. ui-spec §7.1.
func (t *Transcript) AppendCommandOutput(id ItemID, chunk string) bool {
	lines := trimTrailingEmpty(SanitizeLines(chunk), chunk)
	return t.MutateTool(id, func(c *ToolCard) {
		c.Out = append(c.Out, lines...)
	})
}

// nextSelectable walks to the next selectable item in the given direction,
// reporting false at the ends so the caller can transfer focus.
// It skips folded approval cards (those linked to an approved tool).
func (t *Transcript) nextSelectable(from ItemID, dir int) (ItemID, bool) {
	// isFolded checks if an item is a folded approval card.
	isFolded := func(it Item) bool {
		return it.Kind == KindApproval && it.Approval != nil && it.Approval.Folded()
	}

	start := -1
	for i, it := range t.items {
		if it.ID == from {
			start = i
			break
		}
	}
	if start < 0 {
		// No current selection: enter from the appropriate end.
		if dir < 0 {
			for i := len(t.items) - 1; i >= 0; i-- {
				if t.items[i].Selectable() && !isFolded(t.items[i]) {
					return t.items[i].ID, true
				}
			}
		}
		for _, it := range t.items {
			if it.Selectable() && !isFolded(it) {
				return it.ID, true
			}
		}
		return 0, false
	}
	for i := start + dir; i >= 0 && i < len(t.items); i += dir {
		if t.items[i].Selectable() && !isFolded(t.items[i]) {
			return t.items[i].ID, true
		}
	}
	return 0, false
}

// Folded reports whether an approval card is folded (linked to a tool and
// resolved as approved or approved for session). Folded cards render zero rows
// and are skipped by navigation.
func (a *ApprovalCard) Folded() bool {
	return (a.Outcome == Approved || a.Outcome == ApprovedSession) && a.ToolItem != 0
}

// lastSelectable returns the final selectable item, or zero, skipping folded
// approval cards.
func (t *Transcript) lastSelectable() ItemID {
	for i := len(t.items) - 1; i >= 0; i-- {
		it := t.items[i]
		if it.Selectable() {
			// Skip folded approval cards.
			if it.Kind == KindApproval && it.Approval != nil && it.Approval.Folded() {
				continue
			}
			return it.ID
		}
	}
	return 0
}

// ── Scroll ──────────────────────────────────────────────────────────────────

// Scroll is the transcript's viewport position.
//
// Pinned is authoritative; while pinned, Offset is derived on every relayout
// and never trusted. That makes "new content while pinned keeps it pinned" and
// "resize while pinned stays at the bottom" free rather than code.
type Scroll struct {
	Offset   int
	Pinned   bool
	NewSince int // blocks arrived since unpinning — the "↓ n new" count
}

// setOffset moves the viewport and maintains every pin invariant.
//
// The "scrolling back to the bottom" re-pin lives here, so it cannot be
// forgotten at a call site.
func (s *Scroll) setOffset(off, total, viewH int) {
	max := total - viewH
	if max < 0 {
		max = 0
	}
	if off < 0 {
		off = 0
	}
	if off > max {
		off = max
	}
	s.Offset = off
	if off >= max {
		s.Pinned, s.NewSince = true, 0
	} else {
		s.Pinned = false
	}
}

// repin returns the transcript to the bottom.
//
// What matters is where it is *not* called: nowhere in the typing path,
// nowhere in the append path, nowhere in View. That absence is the entire
// content of ui-spec §2.4's "typing does not re-pin". Every call site states
// its own reason in a trailing comment, so grep for it rather than keeping a
// list here that goes stale on the next one.
func (s *Scroll) repin() {
	s.Pinned, s.NewSince = true, 0
}

// ── Sanitisation ────────────────────────────────────────────────────────────

// Sanitize makes captured output safe to render. ui-spec §7.1, applied in this
// order.
//
// Callers run this when text is stored, never at render time. Most items are
// sanitised once, when created; streamed assistant text is re-sanitised over
// all of its Raw on every delta (AppendText), and streamed thinking text over
// all of its Raw each time BodyLines is called. View() runs on every keystroke
// and every stream tick, so re-stripping a 4,000-line output each time would
// be pure waste; more importantly, output stored clean means the renderer
// *cannot* leak an escape, which makes the property provable rather than
// merely tested.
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
		line = expandTabs(line)
		line = replaceControls(line)
		line = capWidth(line, MaxRenderedLineWidth)
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// SanitizeLines is Sanitize, split ready for storage.
func SanitizeLines(s string) []string {
	return strings.Split(Sanitize(s), "\n")
}

// trimTrailingEmpty drops exactly one trailing empty element when the original
// content ended with a newline. This mirrors the line-writing contract in
// internal/tool: each line is written with fmt.Fprintf("%d\t%s\n"), so content
// always ends in \n, and Split keeps a trailing "" that should not render as a
// blank row at the bottom of the box.
func trimTrailingEmpty(lines []string, original string) []string {
	if len(lines) > 0 && strings.HasSuffix(original, "\n") && lines[len(lines)-1] == "" {
		return lines[:len(lines)-1]
	}
	return lines
}

// sanitizeAndSplitLines sanitises text and splits it into one element per line.
// Used for slice fields that should preserve line structure (Detail, Diff).
func sanitizeAndSplitLines(s string) []string {
	return strings.Split(Sanitize(s), "\n")
}

// SanitizeSingleLine sanitises text for a single-row field, removing any
// embedded newlines and carriage returns. Each newline and each \r in a
// single-row field becomes a space, preserving the text content while
// preventing the line from breaking the box rendering. A \r is not collapsed to
// the last segment of its run as Sanitize does for multi-line output: on one row
// that rule would hide every character before the \r. A CRLF pair is one space,
// as Sanitize reads it as one line break.
// This is exported so that tool cards can sanitise targets without exposing
// ANSI escape sequences to the transcript.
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

// expandTabs expands to a 4-column tab stop, consistently everywhere. §7.1.
func expandTabs(s string) string {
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

// replaceControls swaps remaining control characters for a visible bullet.
//
// Covers C0 (0x00–0x1f), DEL, the C1 range (0x80–0x9f) left over after
// clipboard.StripANSI, the replacement rune that invalid UTF-8 decodes to, and the
// Unicode bidi format controls (U+061C, U+200E, U+200F, U+202A–U+202E,
// U+2066–U+2069). The first group have no sensible width and any can move a
// terminal's cursor; the bidi controls have no width but reorder the text drawn
// around them, so they are shown as a bullet rather than deleted. §7.1.
func replaceControls(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0xfffd {
			return '·'
		}
		if r == 0x061c || r == 0x200e || r == 0x200f ||
			(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return '·'
		}
		return r
	}, s)
}

// capWidth truncates to n display columns, marker included, so the cap is a
// hard guarantee. A minified bundle on one line must not hang the wrapper.
func capWidth(s string, n int) string {
	if cellWidth(s) <= n {
		return s
	}
	return runewidth.Truncate(s, n, "⋯")
}
