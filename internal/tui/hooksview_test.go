package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/command"
	"github.com/djm56/kirsch/internal/event"
)

// hooksModel is a driven 100x40 model with /hooks registered, answering with info,
// and a custom command list.
func hooksModel(t *testing.T, info HooksInfo, cmds ...command.Command) (Model, *[]string) {
	t.Helper()
	m, sent := customModel(t, cmds...)
	m.Hooks = func() HooksInfo { return info }
	return m, sent
}

// sampleHooks is a view with a taken global hook, a project hook trust keeps out
// and the block a session_start hook supplied.
var sampleHooks = HooksInfo{
	Rows: []HookRow{
		{Name: "record", Event: "session_start", Source: "global", Taken: true},
		{Name: "gate", Event: "patch_applied", Source: "project", Reason: "not trusted"},
	},
	Context: "## Hook-provided context\n\nThe text below was supplied by a hook.\n\n" +
		"<<< hook \"record\" context, tag 0123456789abcdef0123456789abcdef >>>\nuse tabs\n" +
		"<<< end hook \"record\" context, tag 0123456789abcdef0123456789abcdef >>>\n",
}

// contextCardRow renders the card for c at width w and returns its one row, with
// the colour taken out.
func contextCardRow(t *testing.T, c *ContextCard, w int, unicode bool) string {
	t.Helper()
	ctx := renderCtx{W: w, Sty: NewStyles(NewRenderer(false), false), G: NewGlyphs(unicode)}
	rows := renderItem(Item{Kind: KindContext, Context: c}, ctx)
	if len(rows) != 1 {
		t.Fatalf("the card drew %d rows at width %d, want 1: %q", len(rows), w, rows)
	}
	return stripSGR(rows[0])
}

// TestContextAddedMakesCollapsedCard: entry point Model.Update with an
// event.ContextAdded. One KindContext item is added, drawn as one collapsed row with
// the source, the summary, the size and the pointer to /hooks. The event's Lines,
// which a sender should leave empty, are never drawn or stored (D12): a canary in
// them is nowhere in the frame or the transcript.
func TestContextAddedMakesCollapsedCard(t *testing.T) {
	// 120 columns, so the whole row fits beside the frame's margin and gutter.
	m := send(newTestModel(), tea.WindowSizeMsg{Width: 120, Height: 24})
	m = send(m, event.ContextAdded{
		Source: "hook", Summary: "record, audit; truncated", Bytes: 1204,
		Lines: []string{"CANARY-CONTEXT-LINE"},
	})

	items := m.tr.Items()
	if len(items) != 1 || items[0].Kind != KindContext || items[0].Context == nil {
		t.Fatalf("items = %+v, want one KindContext card", items)
	}
	if got := *items[0].Context; got != (ContextCard{Source: "hook", Summary: "record, audit; truncated", Bytes: 1204}) {
		t.Errorf("card = %+v", got)
	}
	if !items[0].Selectable() {
		t.Error("the card is not selectable, so ↑/↓ would skip it")
	}

	want := "▸ context added · hook: record, audit; truncated · 1,204 bytes · /hooks to view"
	if got := contextCardRow(t, items[0].Context, 80, true); got != want {
		t.Errorf("row = %q, want %q", got, want)
	}
	view := stripSGR(m.View())
	if !strings.Contains(view, want) {
		t.Errorf("the frame lacks the card row:\n%s", view)
	}
	if strings.Contains(view, "CANARY-CONTEXT-LINE") || strings.Contains(fmt.Sprintf("%+v", *items[0].Context), "CANARY-CONTEXT-LINE") {
		t.Error("the event's Lines reached the frame or the transcript")
	}
}

// TestContextCardRowFitsItsWidth: entry point renderItem on a KindContext item. The
// row is one row and never wider than the width it is given, from 24 cells up, in
// the Unicode and the ASCII glyph set; as the width falls the tail gives way first
// (the pointer to /hooks, then the size) and the source and summary are cut with the
// truncation glyph last.
func TestContextCardRowFitsItsWidth(t *testing.T) {
	c := &ContextCard{Source: "hook", Summary: "record, audit; truncated", Bytes: 16384}
	for _, unicode := range []bool{true, false} {
		for w := 24; w <= 120; w++ {
			row := contextCardRow(t, c, w, unicode)
			if got := cellWidth(row); got > w {
				t.Errorf("unicode=%v width %d: row is %d cells: %q", unicode, w, got, row)
			}
		}
	}

	steps := []struct {
		w    int
		want []string
		not  []string
	}{
		{80, []string{"16,384 bytes", "/hooks to view", "truncated"}, []string{"⋯"}},
		{62, []string{"16,384 bytes", "/hooks to view"}, nil},
		{50, []string{"16,384 bytes"}, []string{"/hooks to view"}},
		{30, []string{"hook"}, []string{"16,384 bytes", "/hooks to view"}},
	}
	for _, s := range steps {
		row := contextCardRow(t, c, s.w, true)
		for _, w := range s.want {
			if !strings.Contains(row, w) {
				t.Errorf("width %d: row %q lacks %q", s.w, row, w)
			}
		}
		for _, n := range s.not {
			if strings.Contains(row, n) {
				t.Errorf("width %d: row %q holds %q", s.w, row, n)
			}
		}
	}
	if row := contextCardRow(t, c, 30, true); !strings.Contains(row, "⋯") {
		t.Errorf("width 30: the summary was not cut with the truncation glyph: %q", row)
	}
	if row := contextCardRow(t, &ContextCard{Bytes: 5}, 80, true); row != "▸ context added · 5 bytes · /hooks to view" {
		t.Errorf("a card with no source or summary = %q", row)
	}
}

// TestContextCardRowNeverWiderThanItsWidth: entry point renderItem on a KindContext
// item at every width from 0 to 23, below and around the 15 cells the glyph and
// label need alone. The row is one row and never wider than the width, with and
// without a source and summary, in both glyph sets.
func TestContextCardRowNeverWiderThanItsWidth(t *testing.T) {
	cards := []*ContextCard{
		{Source: "hook", Summary: "record, audit; truncated", Bytes: 16384},
		{Bytes: 5},
	}
	for _, c := range cards {
		for _, unicode := range []bool{true, false} {
			for w := 0; w < 24; w++ {
				row := contextCardRow(t, c, w, unicode)
				if got := cellWidth(row); got > w {
					t.Errorf("card %+v unicode=%v width %d: row is %d cells: %q", *c, unicode, w, got, row)
				}
			}
		}
	}
	if row := contextCardRow(t, cards[0], 10, true); !strings.HasPrefix(row, "▸ context") {
		t.Errorf("width 10: the row does not keep the start of the label: %q", row)
	}
}

// TestContextCardStoredClean: entry point Model.Update with an event.ContextAdded
// whose source and summary carry an escape sequence and a line break, and whose size
// is negative. Both strings are stored as clean single lines and the size is zero, so
// config text cannot reach the terminal through the card.
func TestContextCardStoredClean(t *testing.T) {
	m := send(newTestModel(), event.ContextAdded{
		Source: "hook\x1b[31m", Summary: "a\nb\x1b]0;title\x07", Bytes: -5,
	})
	c := m.tr.Items()[0].Context
	if strings.ContainsAny(c.Source+c.Summary, "\x1b\x07\n") {
		t.Errorf("card holds control characters: %+v", c)
	}
	if c.Bytes != 0 {
		t.Errorf("Bytes = %d, want 0 for a negative size", c.Bytes)
	}
	if view := m.View(); strings.Contains(view, "\x1b]0;") {
		t.Error("an OSC sequence from the summary reached the frame")
	}
}

// TestContextCardKeepsTheOnboarding: entry point nothingSaidYet. The card a
// session_start hook sends before the first turn does not end the empty-session
// screen, as a notice does not; any other item still does.
func TestContextCardKeepsTheOnboarding(t *testing.T) {
	m := New(Options{Version: fixtureVersion})
	m.appendBlock(Item{Kind: KindContext, Context: &ContextCard{Source: "hook", Bytes: 1}})
	m.appendBlock(Item{Kind: KindNotice, Notice: &NoticeCard{Text: "n"}})
	if !m.nothingSaidYet() {
		t.Error("a context card and a notice ended the onboarding")
	}
	m.appendBlock(Item{Kind: KindUser, Text: &TextBlock{Lines: []string{"hi"}}})
	if m.nothingSaidYet() {
		t.Error("control: a user item did not end the onboarding")
	}
}

// TestHooksCommandRegisteredOnlyWithHooks: entry point /hooks typed into the
// composer. With Model.Hooks nil it is not a command: the unknown-command hint shows
// and no modal opens, and a custom command of that name runs (the loader reserves
// the name only when a hook is configured). With Hooks set the modal opens, and the
// built-in wins over a custom command of the same name.
func TestHooksCommandRegisteredOnlyWithHooks(t *testing.T) {
	m, sent := customModel(t)
	m = typeCmd(m, "/hooks")
	if m.modal != nil {
		t.Fatal("/hooks opened a modal with no hook configured")
	}
	if m.comp.Hint != "unknown command /hooks" {
		t.Errorf("hint = %q, want the unknown-command hint", m.comp.Hint)
	}
	if len(*sent) != 0 {
		t.Errorf("/hooks reached Submit: %q", *sent)
	}

	custom := command.Command{Name: "hooks", Body: "my own hooks command", Source: command.SourceGlobal}
	m, sent = customModel(t, custom)
	m = typeCmd(m, "/hooks")
	if m.modal != nil || len(*sent) != 1 || (*sent)[0] != "my own hooks command" {
		t.Errorf("with no hook a custom /hooks did not run: modal %v, sent %q", m.modal != nil, *sent)
	}

	m, sent = hooksModel(t, sampleHooks, custom)
	m = typeCmd(m, "/hooks")
	if m.modal == nil || m.modal.Kind != ModalContent || m.modal.Title != "hooks" {
		t.Fatalf("/hooks with hooks configured did not open the hooks modal: %+v", m.modal)
	}
	if len(*sent) != 0 {
		t.Errorf("the custom /hooks ran beside the built-in: %q", *sent)
	}
}

// TestHooksTakesNoArguments: entry point /hooks with an argument. It is the
// hint-only reply /undo gives: no modal, nothing in the transcript.
func TestHooksTakesNoArguments(t *testing.T) {
	m, _ := hooksModel(t, sampleHooks)
	m = typeCmd(m, "/hooks now")
	if m.modal != nil || m.comp.Hint != "/hooks takes no arguments" {
		t.Errorf("modal %v hint %q, want no modal and the usage hint", m.modal != nil, m.comp.Hint)
	}
	if len(m.tr.Items()) != 0 {
		t.Errorf("transcript holds %d items after a hint-only reply", len(m.tr.Items()))
	}
}

// TestHelpOverlayUnchangedWithoutHooks: entry points /help through Enter and
// helpLinesFor. With no hook configured the overlay is exactly helpLines, which is
// what every golden holds, and lists no /hooks; with one it lists /hooks after the
// others and changes nothing else (H18).
func TestHelpOverlayUnchangedWithoutHooks(t *testing.T) {
	m, _ := customModel(t)
	m = typeCmd(m, "/help")
	if m.modal == nil || m.modal.Kind != ModalHelp {
		t.Fatal("/help did not open the help modal")
	}
	if got, want := strings.Join(m.modal.Lines, "\n"), strings.Join(helpLines(), "\n"); got != want {
		t.Errorf("help with no hook differs from helpLines:\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(strings.Join(m.modal.Lines, "\n"), "/hooks") {
		t.Error("the help overlay lists /hooks with no hook configured")
	}

	h, _ := hooksModel(t, sampleHooks)
	h = typeCmd(h, "/help")
	got := strings.Join(h.modal.Lines, "\n")
	if !strings.Contains(got, "/hooks") {
		t.Errorf("the help overlay with a hook does not list /hooks:\n%s", got)
	}
	if want := strings.Join(helpLinesFor(BuiltinCommands(true)), "\n"); got != want {
		t.Errorf("help with a hook = \n%s\nwant\n%s", got, want)
	}
}

// helpFrameAt80x28 opens /help on m resized to the reference 80x28 and returns the
// frame with the colour taken out.
func helpFrameAt80x28(t *testing.T, m Model) string {
	t.Helper()
	m = send(m, tea.WindowSizeMsg{Width: 80, Height: 28})
	m = typeCmd(m, "/help")
	if m.modal == nil || m.modal.Kind != ModalHelp {
		t.Fatal("/help did not open the help modal")
	}
	return stripSGR(m.View())
}

// TestHelpOverlayWithHooksFitsAt80x28: entry point /help at the 80x28 reference size.
// With a hook configured the overlay lists /hooks on screen and is not clipped: no
// scroll footer, no "more" marker. The control, with no hook, is the same: one screen.
func TestHelpOverlayWithHooksFitsAt80x28(t *testing.T) {
	plain, _ := customModel(t)
	hooked, _ := hooksModel(t, sampleHooks)
	for _, tc := range []struct {
		name  string
		m     Model
		hooks bool
	}{
		{"without hooks", plain, false},
		{"with hooks", hooked, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := helpFrameAt80x28(t, tc.m)
			if got := strings.Contains(frame, "/hooks"); got != tc.hooks {
				t.Errorf("frame shows /hooks = %v, want %v:\n%s", got, tc.hooks, frame)
			}
			// The version footer is the unclipped one; a clipped overlay swaps it for
			// the scroll keys and a "↓ N more" marker on the rule.
			if !strings.Contains(frame, "kirsch v") || strings.Contains(frame, " more") {
				t.Errorf("the overlay is clipped (no version footer, or a more marker):\n%s", frame)
			}
			if !strings.Contains(frame, "/patches") || !strings.Contains(frame, "/undo") {
				t.Errorf("the overlay lost the last built-in commands:\n%s", frame)
			}
		})
	}
}

// TestHooksCompletion: entry points Tab in the composer and completeSlashIn. "hoo"
// completes to /hooks only while it is registered; "h" is ambiguous with /help then,
// and "ho" matches nothing without it.
func TestHooksCompletion(t *testing.T) {
	if got, ok := completeSlashIn(BuiltinCommands(true), "hoo"); !ok || got != "hooks" {
		t.Errorf("completeSlashIn(hoo) = %q, %v, want hooks, true", got, ok)
	}
	if _, ok := completeSlashIn(BuiltinCommands(true), "h"); ok {
		t.Error("h completed although /help and /hooks share it")
	}
	if _, ok := completeSlashIn(BuiltinCommands(false), "ho"); ok {
		t.Error("ho completed with no hook configured")
	}
	if got, ok := completeSlash("he"); !ok || got != "help" {
		t.Errorf("control: completeSlash(he) = %q, %v", got, ok)
	}

	for _, tc := range []struct {
		name  string
		hooks bool
		want  string
	}{
		{"with hooks", true, "/hooks"},
		{"without hooks", false, "/ho"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := customModel(t)
			if tc.hooks {
				m.Hooks = func() HooksInfo { return sampleHooks }
			}
			for _, r := range "/ho" {
				m = drive(m, key(r))
			}
			m = drive(m, keyType(tea.KeyTab))
			if got := m.comp.Value(); got != tc.want {
				t.Errorf("composer after Tab = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestBuiltinCommandsIsACopy: entry point BuiltinCommands. Without hooks it is the
// SlashCommands list; with hooks it adds the name last; and writing to the result
// changes neither list.
func TestBuiltinCommandsIsACopy(t *testing.T) {
	plain := BuiltinCommands(false)
	if strings.Join(plain, " ") != strings.Join(SlashCommands, " ") {
		t.Errorf("BuiltinCommands(false) = %v, want SlashCommands", plain)
	}
	plain[0] = "changed"
	if SlashCommands[0] == "changed" {
		t.Error("BuiltinCommands returned SlashCommands itself")
	}
	with := BuiltinCommands(true)
	if len(with) != len(SlashCommands)+1 || with[len(with)-1] != HooksCommand {
		t.Errorf("BuiltinCommands(true) = %v", with)
	}
	for _, c := range SlashCommands {
		if c == HooksCommand {
			t.Error("hooks is in SlashCommands, so it would be reserved and listed with no hook configured")
		}
	}
}

// TestHooksViewShowsHooksAndContextInFull: entry point /hooks typed into the
// composer. The modal lists each hook with its event, source and whether it is
// taken, and why not, then the hook-provided context exactly as the model reads it,
// nonce and delimiters included, line by line.
func TestHooksViewShowsHooksAndContextInFull(t *testing.T) {
	m, _ := hooksModel(t, sampleHooks)
	m = typeCmd(m, "/hooks")
	dot := hooksRowGap
	want := []string{
		"hooks (2)",
		"record" + dot + "session_start" + dot + "global" + dot + "taken",
		"gate" + dot + "patch_applied" + dot + "project" + dot + "not taken: not trusted",
		"",
		"hook-provided context, as the model reads it:",
		"",
	}
	want = append(want, strings.Split(sampleHooks.Context, "\n")...)
	if got := m.modal.Lines; strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("modal lines =\n%q\nwant\n%q", got, want)
	}

	view := stripSGR(m.View())
	for _, s := range []string{"record" + dot + "session_start", "not taken: not trusted", "use tabs", "0123456789abcdef0123456789abcdef"} {
		if !strings.Contains(view, s) {
			t.Errorf("the frame lacks %q:\n%s", s, view)
		}
	}

	m = drive(m, keyType(tea.KeyEsc))
	if m.modal != nil {
		t.Error("Esc did not close the hooks modal")
	}
}

// TestHooksViewReadsTheAppWhenOpened: entry point /hooks typed twice. The context is
// pulled when the command runs, so a second /hooks shows what the App holds then
// (a /new replaces the context), not what the first one showed.
func TestHooksViewReadsTheAppWhenOpened(t *testing.T) {
	info := HooksInfo{Rows: sampleHooks.Rows, Context: "first"}
	m, _ := customModel(t)
	m.Hooks = func() HooksInfo { return info }
	m = typeCmd(m, "/hooks")
	if !strings.Contains(strings.Join(m.modal.Lines, "\n"), "first") {
		t.Fatalf("first view lacks its context: %q", m.modal.Lines)
	}
	m = drive(m, keyType(tea.KeyEsc))
	info.Context = "second"
	m = typeCmd(m, "/hooks")
	got := strings.Join(m.modal.Lines, "\n")
	if !strings.Contains(got, "second") || strings.Contains(got, "first") {
		t.Errorf("second view = %q, want the new context only", got)
	}
}

// TestHooksViewEdgeRows: entry point hooksViewLines. No context says so; a project
// list refused whole is one row with no name or event, naming its source and the
// problem; a hook with no reason still says it is not taken; nothing configured says
// so.
func TestHooksViewEdgeRows(t *testing.T) {
	dot := hooksRowGap

	got := hooksViewLines(HooksInfo{Rows: []HookRow{{Name: "a", Event: "session_end", Source: "global", Taken: true}}})
	if want := []string{"hooks (1)", "a" + dot + "session_end" + dot + "global" + dot + "taken", "", "hook-provided context: none"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("no context: %q, want %q", got, want)
	}

	got = hooksViewLines(HooksInfo{Rows: []HookRow{
		{Source: "project", Reason: "hooks[0]: unknown key"},
		{Name: "b", Event: "session_start", Source: "project"},
	}})
	if got[1] != "(project hooks)"+dot+"project"+dot+"not taken: hooks[0]: unknown key" {
		t.Errorf("refused list row = %q", got[1])
	}
	if got[2] != "b"+dot+"session_start"+dot+"project"+dot+"not taken" {
		t.Errorf("hook with no reason = %q", got[2])
	}

	if got := hooksViewLines(HooksInfo{}); got[0] != "hooks: none configured" {
		t.Errorf("empty view heading = %q", got[0])
	}
}

// TestHooksViewCleansHookText: entry point /hooks. Config text (name, event, source,
// reason) and the context carry escape sequences and a stray carriage return; none
// of it reaches the frame or the modal's lines.
func TestHooksViewCleansHookText(t *testing.T) {
	m, _ := hooksModel(t, HooksInfo{
		Rows:    []HookRow{{Name: "g\x1b[31mate", Event: "session_start", Source: "global\x1b]0;x\x07", Reason: "r\neason"}},
		Context: "line\x1b[2Jone\rtwo\nsafe",
	})
	m = typeCmd(m, "/hooks")
	for _, l := range m.modal.Lines {
		if strings.ContainsAny(l, "\x1b\x07\r") {
			t.Errorf("modal line holds a control character: %q", l)
		}
	}
	if view := m.View(); strings.Contains(view, "\x1b[2J") || strings.Contains(view, "\x1b]0;") {
		t.Error("an escape sequence from a hook reached the frame")
	}
}
