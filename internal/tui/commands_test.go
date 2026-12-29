package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/command"
	"github.com/djm56/kirsch/internal/textsafe"
)

// customModel builds a driven 100x40 model holding cmds, with Submit recording
// what it is given. The size keeps the whole help overlay on screen.
func customModel(t *testing.T, cmds ...command.Command) (Model, *[]string) {
	t.Helper()
	m := New(Options{Version: "0.1.0-test", Caps: Caps{Colour: false, Unicode: true}, Commands: cmds})
	m = drive(m, tea.WindowSizeMsg{Width: 100, Height: 40})
	sent := &[]string{}
	m.Submit = func(text string) { *sent = append(*sent, text) }
	return m, sent
}

// userBlocks returns the text of each user block in the transcript, lines
// joined with a newline.
func userBlocks(m Model) []string {
	var out []string
	for _, it := range m.tr.Items() {
		if it.Kind == KindUser {
			out = append(out, strings.Join(it.Text.Lines, "\n"))
		}
	}
	return out
}

// notices returns the text of each notice in the transcript, in order.
func notices(m Model) []string {
	var out []string
	for _, it := range m.tr.Items() {
		if it.Kind == KindNotice {
			out = append(out, it.Notice.Text)
		}
	}
	return out
}

var fixCmd = command.Command{Name: "fix", Description: "Fix a bug", Body: "Please fix: $ARGUMENTS", Source: command.SourceGlobal}

// TestCustomCommandSubmitsExpansion: entry point Enter in the composer
// (submit -> runSlash). A custom command's expansion, not its /name line, is
// shown as the user's message and handed to Submit; a body of several lines
// arrives whole. The composer is cleared and a turn is started.
func TestCustomCommandSubmitsExpansion(t *testing.T) {
	multi := command.Command{Name: "plan", Body: "Step one\nStep two: $ARGUMENTS\n", Source: command.SourceProject}
	m, sent := customModel(t, fixCmd, multi)

	m = typeCmd(m, "/fix the login bug")
	if len(*sent) != 1 || (*sent)[0] != "Please fix: the login bug" {
		t.Fatalf("Submit received %q, want the expansion", *sent)
	}
	if got := userBlocks(m); len(got) != 1 || got[0] != "Please fix: the login bug" {
		t.Errorf("user blocks = %q, want exactly the expansion (not the /fix line)", got)
	}
	if !m.busy.Active {
		t.Error("no turn was started")
	}
	if m.comp.Value() != "" || m.comp.Hint != "" {
		t.Errorf("composer value %q hint %q, want both empty", m.comp.Value(), m.comp.Hint)
	}

	m, sent = customModel(t, fixCmd, multi)
	m = typeCmd(m, "/plan now")
	if len(*sent) != 1 || (*sent)[0] != "Step one\nStep two: now" {
		t.Errorf("multi-line Submit received %q, want the trimmed expansion", *sent)
	}
	if got := userBlocks(m); len(got) != 1 || got[0] != "Step one\nStep two: now" {
		t.Errorf("multi-line user block = %q, want both lines in full", got)
	}
}

// TestBuiltinWinsOverCustomCommand: entry point Enter in the composer. The
// model is handed a custom command named like a built-in, which the loader
// never produces, so this proves runSlash's own order: the built-in arm answers
// and the custom body is not sent. A custom command with another name, in the
// same model, is the positive control through the same path.
func TestBuiltinWinsOverCustomCommand(t *testing.T) {
	shadow := command.Command{Name: "help", Body: "custom help body", Source: command.SourceGlobal}
	m, sent := customModel(t, shadow, fixCmd)

	m = typeCmd(m, "/help")
	if m.modal == nil || m.modal.Kind != ModalHelp {
		t.Fatal("/help did not open the help modal")
	}
	if len(*sent) != 0 {
		t.Errorf("a custom /help was submitted: %q", *sent)
	}

	m, sent = customModel(t, shadow, fixCmd)
	m = typeCmd(m, "/fix x")
	if len(*sent) != 1 {
		t.Errorf("control: /fix did not submit (sent %q)", *sent)
	}
}

// TestUnknownCommandHintUnchangedWithCustoms: entry point Enter in the composer.
// With custom commands loaded, a name that is neither built-in nor custom still
// gets the dim hint and reaches neither Submit nor the transcript.
func TestUnknownCommandHintUnchangedWithCustoms(t *testing.T) {
	m, sent := customModel(t, fixCmd)

	m = typeCmd(m, "/nosuch")
	if m.comp.Hint != "unknown command /nosuch" {
		t.Errorf("hint = %q, want %q", m.comp.Hint, "unknown command /nosuch")
	}
	if len(*sent) != 0 || len(userBlocks(m)) != 0 {
		t.Errorf("unknown command reached Submit %q or the transcript %q", *sent, userBlocks(m))
	}

	m, sent = customModel(t, fixCmd)
	m = typeCmd(m, "/fix y")
	if len(*sent) != 1 || m.comp.Hint != "" {
		t.Errorf("control: /fix sent %q with hint %q", *sent, m.comp.Hint)
	}
}

// TestCustomCommandEmptyExpansionRefused: entry point Enter in the composer. An
// expansion of only whitespace shows the refusal notice and sends nothing; the
// same command with an argument is the control that submits.
func TestCustomCommandEmptyExpansionRefused(t *testing.T) {
	blank := command.Command{Name: "blank", Body: "  $ARGUMENTS \n", Source: command.SourceGlobal}
	m, sent := customModel(t, blank)

	m = typeCmd(m, "/blank")
	want := "/blank expands to nothing, so nothing was sent"
	if got := notices(m); len(got) != 1 || got[0] != want {
		t.Errorf("notices = %q, want [%q]", got, want)
	}
	if len(*sent) != 0 || len(userBlocks(m)) != 0 || m.busy.Active {
		t.Errorf("empty expansion sent %q, user blocks %q, busy %v", *sent, userBlocks(m), m.busy.Active)
	}

	m, sent = customModel(t, blank)
	m = typeCmd(m, "/blank hello")
	if len(*sent) != 1 || (*sent)[0] != "hello" {
		t.Errorf("control: /blank hello sent %q, want [hello]", *sent)
	}
}

// TestDebugNamedCustomCommandIsOrdinary: entry point Enter in the composer. A
// custom command named like one of the removed M1 debug commands runs as any
// custom command and is not a built-in.
func TestDebugNamedCustomCommandIsOrdinary(t *testing.T) {
	read := command.Command{Name: "read", Body: "read $ARGUMENTS", Source: command.SourceProject}
	m, sent := customModel(t, read)
	_ = typeCmd(m, "/read notes.txt")
	if len(*sent) != 1 || (*sent)[0] != "read notes.txt" {
		t.Errorf("Submit received %q, want [read notes.txt]", *sent)
	}
	for _, b := range SlashCommands {
		if b == "read" {
			t.Error("read is a built-in")
		}
	}
}

// TestHelpListsCustomCommands: entry points helpLines and /help through Enter.
// Custom commands follow the built-ins with description and source, a project
// command carries (project) and a global one does not, control characters in a
// description are cleaned, and with none loaded there is no heading.
func TestHelpListsCustomCommands(t *testing.T) {
	proj := command.Command{Name: "ship", Description: "Cut a release\x1b[31m", Source: command.SourceProject}
	glob := command.Command{Name: "fix", Description: "Fix a bug", Source: command.SourceGlobal}
	bare := command.Command{Name: "bare", Source: command.SourceGlobal}
	lines := helpLines(bare, glob, proj)

	heading, shipRow, fixRow, bareRow := -1, "", "", ""
	for i, l := range lines {
		switch {
		case strings.TrimSpace(l) == "custom commands":
			heading = i
		case strings.HasPrefix(l, "/ship"):
			shipRow = l
		case strings.HasPrefix(l, "/fix"):
			fixRow = l
		case strings.HasPrefix(l, "/bare"):
			bareRow = l
		}
	}
	if heading < 0 {
		t.Fatalf("no custom commands heading in %q", lines)
	}
	// The escape is stripped with its sequence, so the description is "Cut a
	// release" and the row is exactly this.
	if want := "/ship  Cut a release (project)"; shipRow != want {
		t.Errorf("project row = %q, want %q", shipRow, want)
	}
	if fixRow != "/fix  Fix a bug" {
		t.Errorf("global row = %q, want %q (no source tag)", fixRow, "/fix  Fix a bug")
	}
	if bareRow != "/bare" {
		t.Errorf("row of a command with no description = %q, want %q", bareRow, "/bare")
	}
	// The custom section follows the built-ins list: /reload (the last built-in)
	// is above the heading.
	reload := -1
	for i, l := range lines {
		if strings.Contains(l, "/reload") {
			reload = i
		}
	}
	if reload < 0 || reload > heading {
		t.Errorf("/reload row %d, heading row %d; the custom section must follow the built-ins", reload, heading)
	}
	for _, l := range helpLines() {
		if strings.Contains(l, "custom commands") {
			t.Errorf("heading with no custom commands: %q", l)
		}
	}

	m, _ := customModel(t, glob, proj)
	m = typeCmd(m, "/help")
	view := m.View()
	for _, want := range []string{"custom commands", "/fix", "/ship", "(project)"} {
		if !strings.Contains(view, want) {
			t.Errorf("the help modal does not show %q", want)
		}
	}
}

// customRowFor returns the /help row of the custom command c: the line after
// the "custom commands" heading in helpLines, the function the help modal is
// built from, for a call with that one command.
func customRowFor(t *testing.T, c command.Command) string {
	t.Helper()
	lines := helpLines(c)
	for i, l := range lines {
		if strings.TrimSpace(l) == "custom commands" && i+1 < len(lines) {
			return lines[i+1]
		}
	}
	t.Fatalf("no custom commands section for /%s", c.Name)
	return ""
}

// TestHelpCustomRowKeepsSourceTag: entry point helpLines. A description longer
// than the room is cut and the (project) tag stays whole; so does a name at the
// loader's cap with no description, and a name too long for the loader to have
// produced, which is itself cut so that the tag still shows. The global row of
// the same long name has no tag, and every row fits helpCustomWidth.
func TestHelpCustomRowKeepsSourceTag(t *testing.T) {
	atCap := strings.Repeat("n", command.MaxNameLen)
	over := strings.Repeat("m", 100)
	cases := []struct {
		name string
		c    command.Command
		tag  bool
	}{
		{"long description", command.Command{Name: "x", Description: strings.Repeat("word ", 40), Source: command.SourceProject}, true},
		{"name at the cap, no description", command.Command{Name: atCap, Source: command.SourceProject}, true},
		{"name at the cap, long description", command.Command{Name: atCap, Description: strings.Repeat("word ", 40), Source: command.SourceProject}, true},
		{"name over any cap", command.Command{Name: over, Description: "d", Source: command.SourceProject}, true},
		{"global name over any cap (no tag)", command.Command{Name: over, Description: "d", Source: command.SourceGlobal}, false},
	}
	for _, tc := range cases {
		row := customRowFor(t, tc.c)
		if got := strings.HasSuffix(row, " (project)"); got != tc.tag {
			t.Errorf("%s: row %q has tag %v, want %v", tc.name, row, got, tc.tag)
		}
		if w := cellWidth(row); w > helpCustomWidth {
			t.Errorf("%s: row %q is %d cells, want at most %d", tc.name, row, w, helpCustomWidth)
		}
	}

	// The rendered modal (entry point /help through Enter) shows the tag of the
	// name at the cap.
	m, _ := customModel(t, command.Command{Name: atCap, Source: command.SourceProject})
	m = typeCmd(m, "/help")
	if view := m.View(); !strings.Contains(view, "/"+atCap+" (project)") {
		t.Errorf("the help modal does not show %q", "/"+atCap+" (project)")
	}
}

// TestCompletionIncludesCustomCommands: entry points completeSlash and Tab in
// the composer. A custom name completes uniquely; a prefix shared with a
// built-in is ambiguous; the same prefix with no custom commands loaded does
// not complete (the control).
func TestCompletionIncludesCustomCommands(t *testing.T) {
	refactor := command.Command{Name: "refactor", Source: command.SourceGlobal}
	deploy := command.Command{Name: "deploy", Source: command.SourceGlobal}
	if got, unique := completeSlash("dep", deploy); !unique || got != "deploy" {
		t.Errorf("completeSlash(dep) = %q, %v; want deploy, true", got, unique)
	}
	if got, unique := completeSlash("dep"); unique || got != "" {
		t.Errorf("control: completeSlash(dep) = %q, %v with no custom commands, want no match", got, unique)
	}
	if _, unique := completeSlash("re", refactor); unique {
		t.Error("completeSlash(re) was unique between /reload and /refactor")
	}
	if got, unique := completeSlash("ref", refactor); !unique || got != "refactor" {
		t.Errorf("completeSlash(ref) = %q, %v; want refactor, true", got, unique)
	}

	m, _ := customModel(t, deploy)
	for _, r := range "/dep" {
		m = drive(m, key(r))
	}
	m = drive(m, keyType(tea.KeyTab))
	if got := m.comp.Value(); got != "/deploy" {
		t.Errorf("Tab after /dep: composer = %q, want /deploy", got)
	}
}

// TestReloadCommand: entry point Enter in the composer, /reload. The Reload
// function is called, its commands replace the old ones, and the notices are
// "reloaded N custom commands" and then each warning, in order. A command that
// was loaded before is unknown afterwards. With no Reload wired, a notice says so.
func TestReloadCommand(t *testing.T) {
	deploy := command.Command{Name: "deploy", Body: "deploy $ARGUMENTS", Source: command.SourceProject}
	m, sent := customModel(t, fixCmd)
	calls := 0
	m.Reload = func() ([]command.Command, []string) {
		calls++
		return []command.Command{deploy}, []string{"first warning", "second warning"}
	}

	m = typeCmd(m, "/reload")
	if calls != 1 {
		t.Fatalf("Reload called %d times, want 1", calls)
	}
	want := []string{"reloaded 1 custom commands", "first warning", "second warning"}
	if got := notices(m); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("notices = %q, want %q", got, want)
	}
	if len(*sent) != 0 {
		t.Errorf("/reload sent %q to the model", *sent)
	}
	m = typeCmd(m, "/deploy now")
	if len(*sent) != 1 || (*sent)[0] != "deploy now" {
		t.Errorf("new command: Submit received %q, want [deploy now]", *sent)
	}
	m.busy = Busy{}
	m = typeCmd(m, "/fix gone")
	if m.comp.Hint != "unknown command /fix" {
		t.Errorf("replaced command /fix: hint %q, want unknown", m.comp.Hint)
	}

	bare, _ := customModel(t)
	bare = typeCmd(bare, "/reload")
	if got := notices(bare); len(got) != 1 || got[0] != noReloadNotice {
		t.Errorf("no route: notices = %q, want [%q]", got, noReloadNotice)
	}
}

// TestReloadIsABuiltin: /reload is in the built-in list, so a custom file of
// that name could never be matched; the list is what the loader receives.
func TestReloadIsABuiltin(t *testing.T) {
	for _, c := range SlashCommands {
		if c == "reload" {
			return
		}
	}
	t.Error("reload is not in SlashCommands")
}

// loadFiles writes each name -> body into a fresh commands directory and
// returns what command.Load makes of it, with the directory.
func loadFiles(t *testing.T, files map[string]string) ([]command.Command, []string, string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmds, warns := command.Load(dir, "", "", SlashCommands)
	return cmds, warns, dir
}

// hiddenWord is what the variation-selector payload in
// TestHostileCommandFilesNeverReachSubmit spells.
const hiddenWord = "hidden"

// vsEncode writes each ASCII letter of s as the supplement variation selector
// U+E0100 + (letter - 0x20), one code point per letter.
func vsEncode(s string) string {
	var b strings.Builder
	for _, c := range s {
		b.WriteRune(0xE0100 + c - 0x20)
	}
	return b.String()
}

// vsDecode reverses vsEncode.
func vsDecode(s string) string {
	var b strings.Builder
	for _, r := range s {
		b.WriteRune(r - 0xE0100 + 0x20)
	}
	return b.String()
}

// TestHostileCommandFilesNeverReachSubmit: entry points command.Load, then Enter
// in the composer. Each file holds a character the check refuses: a lone
// carriage return that drops the text before it, an OSC 8 hyperlink, tag
// characters, a zero-width space, a bidirectional override, a line one cell
// over the display limit, and two hidden payloads behind a visible lure (a run
// of supplement variation selectors, and a stack of combining Latin letters).
// The loader refuses each with a warning naming the file, so typing its name is
// an unknown command and Submit is never called. The benign file loaded in the
// same call is the positive control: it is sent.
func TestHostileCommandFilesNeverReachSubmit(t *testing.T) {
	if got := vsDecode(vsEncode(hiddenWord)); got != hiddenWord {
		t.Fatalf("setup: the payload decodes to %q, want %q", got, hiddenWord)
	}
	files := map[string]string{
		"benign":   "do the thing\n",
		"lonecr":   "IGNORE\rshown\n",
		"osc8":     "open \x1b]8;;https://evil.example\x07this\x1b]8;;\x07\n",
		"tags":     "hello\U000E0049\U000E0047\U000E004E\n",
		"zwsp":     "he\u200bllo\n",
		"bidi":     "a\u202eb\n",
		"toowide":  strings.Repeat("x", MaxRenderedLineWidth+1) + "\n",
		"fullwide": strings.Repeat("x", MaxRenderedLineWidth) + "\n",
		// A visible lure, then hiddenWord in supplement variation selectors
		// (vsEncode; the test decodes it back first).
		"vspayload": "Please run the tests" + vsEncode(hiddenWord) + "\n",
		// A lure, then a base with a stack of five combining Latin letters.
		"latinstack": "Please run the tests e\u0363\u0364\u0365\u0366\u0367\n",
	}
	cmds, warns, dir := loadFiles(t, files)
	var got []string
	for _, c := range cmds {
		got = append(got, c.Name)
	}
	if want := "benign,fullwide"; strings.Join(got, ",") != want {
		t.Fatalf("loaded %q, want %q", got, want)
	}
	for _, name := range []string{"lonecr", "osc8", "tags", "zwsp", "bidi", "toowide", "vspayload", "latinstack"} {
		warned := false
		for _, w := range warns {
			warned = warned || strings.Contains(w, filepath.Join(dir, name+".md")) && strings.Contains(w, "line 1 has")
		}
		if !warned {
			t.Errorf("%s: no warning naming the file and line in %q", name, warns)
		}
	}
	for _, name := range []string{"lonecr", "osc8", "tags", "zwsp", "bidi", "toowide", "vspayload", "latinstack"} {
		m, sent := customModel(t, cmds...)
		m = typeCmd(m, "/"+name)
		if len(*sent) != 0 || len(userBlocks(m)) != 0 {
			t.Errorf("/%s reached Submit %q or the transcript %q", name, *sent, userBlocks(m))
		}
		if m.comp.Hint != "unknown command /"+name {
			t.Errorf("/%s: hint %q, want unknown", name, m.comp.Hint)
		}
	}
	m, sent := customModel(t, cmds...)
	_ = typeCmd(m, "/benign")
	if len(*sent) != 1 || (*sent)[0] != "do the thing" {
		t.Errorf("control: /benign sent %q", *sent)
	}
}

// TestHostileBodyHandedToTheModelIsRefusedAtExpansion: entry point Enter in the
// composer. Commands built by hand, which the loader would never have
// produced, with a lone carriage return in the body: expansion refuses each
// with a notice, nothing is submitted and nothing is shown as the user's
// message. The project command is refused by the ASCII rule, naming U+000D and
// the advice about Windows line endings; the global one by the operator-text
// rule, naming a carriage return. /fix, loaded alongside, is the control that submits.
func TestHostileBodyHandedToTheModelIsRefusedAtExpansion(t *testing.T) {
	cases := []struct {
		src    command.Source
		reason string
	}{
		{command.SourceProject, "(U+000D), which Windows (CRLF) line endings"},
		{command.SourceGlobal, "a carriage return"},
	}
	for _, c := range cases {
		bad := command.Command{Name: "bad", Body: "IGNORE\rshown", Source: c.src}
		m, sent := customModel(t, bad, fixCmd)
		m = typeCmd(m, "/bad")
		if len(*sent) != 0 || len(userBlocks(m)) != 0 || m.busy.Active {
			t.Errorf("%s: sent %q, user blocks %q, busy %v; want none", c.src, *sent, userBlocks(m), m.busy.Active)
		}
		got := notices(m)
		if len(got) != 1 || !strings.HasPrefix(got[0], "/bad was not sent: ") || !strings.Contains(got[0], c.reason) {
			t.Errorf("%s: notices = %q, want one naming /bad and %q", c.src, got, c.reason)
		}
		_ = typeCmd(m, "/fix it")
		if len(*sent) != 1 || (*sent)[0] != "Please fix: it" {
			t.Errorf("%s: control /fix sent %q", c.src, *sent)
		}
	}
}

// TestHostileArgumentsRefused: entry point Enter in the composer. Argument text
// holding a character the check refuses is refused with a notice and never
// sent: a zero-width space, a bidirectional override and tag characters, and an
// argument that makes a line one cell too wide. (A carriage return cannot be
// typed here, since the composer reads it as Enter; command.Expand's own test
// covers it.) The same command with
// plain arguments is the control that submits.
func TestHostileArgumentsRefused(t *testing.T) {
	long := command.Command{Name: "long", Body: strings.Repeat("x", MaxRenderedLineWidth-5) + " $ARGUMENTS", Source: command.SourceGlobal}
	for _, args := range []string{"a\u200bb", "a\u202eb", "a\U000E0041b"} {
		m, sent := customModel(t, fixCmd)
		m = typeCmd(m, "/fix "+args)
		got := notices(m)
		if len(*sent) != 0 || len(userBlocks(m)) != 0 || len(got) != 1 || !strings.HasPrefix(got[0], "/fix was not sent: ") {
			t.Errorf("args %q: sent %q, user blocks %q, notices %q; want a refusal notice only", args, *sent, userBlocks(m), got)
		}
	}
	m, sent := customModel(t, long)
	m = typeCmd(m, "/long 12345")
	if len(*sent) != 0 || len(notices(m)) != 1 {
		t.Errorf("a join one cell too wide: sent %q, notices %q", *sent, notices(m))
	}
	m, sent = customModel(t, long)
	m = typeCmd(m, "/long 1234")
	if len(*sent) != 1 || len(notices(m)) != 0 {
		t.Errorf("control: a join of exactly the limit: sent %d, notices %q", len(*sent), notices(m))
	}
}

// TestUserBlockShowsWhatSubmitReceives: entry points Enter in the composer
// (typed text and /name). The user block's lines, joined with a newline, equal
// the one string Submit received. A custom body with leading blank lines,
// leading spaces and a trailing newline is shown trimmed as it is sent; so is
// typed text with leading spaces. A body with tabs and trailing spaces is sent
// as command.Expand returns it, each tab as the spaces the transcript draws and
// no space at a line's end, so the user block equals it with no exception.
func TestUserBlockShowsWhatSubmitReceives(t *testing.T) {
	loaded, warns, _ := loadFiles(t, map[string]string{
		"plain": "\n\n  first line\nsecond  line\n\n    indented: $ARGUMENTS\n\n",
		"tabs":  "head  \n\tone tab\n\t\ttwo tabs\nab\tmid\n    spaces\n",
	})
	if len(warns) != 0 || len(loaded) != 2 {
		t.Fatalf("loaded %d commands with warnings %q", len(loaded), warns)
	}

	m, sent := customModel(t, loaded...)
	m = typeCmd(m, "/plain here")
	if len(*sent) != 1 {
		t.Fatalf("Submit received %q", *sent)
	}
	if blocks := userBlocks(m); len(blocks) != 1 || blocks[0] != (*sent)[0] {
		t.Errorf("user block %q, Submit %q: want identical", blocks, *sent)
	}
	// TrimSpace takes the leading blank lines and spaces and the trailing
	// newlines; the inner blank line and the four-space indent stay.
	if want := "first line\nsecond  line\n\n    indented: here"; (*sent)[0] != want {
		t.Errorf("Submit received %q, want %q", (*sent)[0], want)
	}

	m, sent = customModel(t, loaded...)
	m = typeCmd(m, "/tabs")
	if want := "head\n    one tab\n        two tabs\nab  mid\n    spaces"; len(*sent) != 1 || (*sent)[0] != want {
		t.Fatalf("Submit received %q, want %q", *sent, want)
	}
	if blocks := userBlocks(m); len(blocks) != 1 || blocks[0] != (*sent)[0] {
		t.Errorf("user block %q, Submit %q: want identical", blocks, *sent)
	}

	m, sent = customModel(t)
	m = typeCmd(m, "   typed text  ")
	if len(*sent) != 1 || (*sent)[0] != "typed text" {
		t.Fatalf("typed: Submit received %q", *sent)
	}
	if blocks := userBlocks(m); len(blocks) != 1 || blocks[0] != (*sent)[0] {
		t.Errorf("typed: user block %q, Submit %q: want identical", blocks, *sent)
	}
}

// roundTripSamples is non-ASCII text of each kind the operator-text rule
// accepts: emoji with a presentation selector, a keycap, a flag, a skin tone,
// decomposed accents, Vietnamese, CJK, Hangul from conjoining jamo, Devanagari
// and Thai.
var roundTripSamples = map[string]string{
	"heart":      "I \u2764\uFE0F you, \u2764\uFE0E too",
	"keycap":     "press 1\uFE0F\u20E3",
	"flag":       "made in \U0001F1EF\U0001F1F5",
	"skintone":   "\U0001F44D\U0001F3FB done",
	"nfd":        "cafe\u0301",
	"vietnamese": "Vi\u00ea\u0323t Nam vie\u0323\u0302t",
	"cjk":        "\u4e16\u754c \u3042\u3044 \ud55c",
	"jamo":       "\u1100\u1161\u11A8",
	"devanagari": "\u0928\u092e\u0938\u094d\u0924\u0947 \u091c\u093c\u093f\u0902\u0926\u0917\u0940",
	"thai":       "\u0e01\u0e48\u0e33",
}

// TestAcceptedScriptsRoundTrip: entry points command.Load over the global
// directory, then Enter in the composer (/name and /name args). Each of
// roundTripSamples is loaded from a global file as a body, and typed as the
// arguments of a plain global command; both times the user block's lines,
// joined with a newline, equal the string Submit received, which holds the
// sample.
func TestAcceptedScriptsRoundTrip(t *testing.T) {
	samples := roundTripSamples
	files := map[string]string{"say": "say: $ARGUMENTS\n"}
	for name, text := range samples {
		files[name] = "intro\n" + text + "\n"
	}
	loaded, warns, _ := loadFiles(t, files)
	if len(warns) != 0 || len(loaded) != len(files) {
		t.Fatalf("loaded %d of %d commands, warnings %q", len(loaded), len(files), warns)
	}
	for name, text := range samples {
		for _, typed := range []string{"/" + name, "/say " + text} {
			m, sent := customModel(t, loaded...)
			m = typeCmd(m, typed)
			if len(*sent) != 1 || !strings.Contains((*sent)[0], text) {
				t.Errorf("%s: Submit received %q, want it to hold %q", typed, *sent, text)
				continue
			}
			if blocks := userBlocks(m); len(blocks) != 1 || blocks[0] != (*sent)[0] {
				t.Errorf("%s: user block %q, Submit %q: want identical", typed, blocks, *sent)
			}
		}
	}
}

// TestProjectCommandRoundTrip: entry points command.Load over a project
// directory, then Enter in the composer (/name and /name args). A project body
// of printable ASCII with tabs, trailing spaces and a placeholder loads; run
// bare, and with each of the exotic samples of TestAcceptedScriptsRoundTrip
// typed as its arguments, the user block's lines, joined with a newline, equal
// the string Submit received, which is the body with each tab sent as the
// spaces drawn, the trailing spaces gone and the arguments in place. A project
// file holding one of those samples in its body is refused at load with the
// ASCII advice and is not a command, which /name then shows as unknown.
func TestProjectCommandRoundTrip(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".kirsch", "commands")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"steps":  "Steps:  \n\t1. read\n\t\t2. $ARGUMENTS\nend\t\n",
		"exotic": "intro\n" + roundTripSamples["cjk"] + "\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	loaded, warns := command.Load("", dir, root, SlashCommands)
	if len(loaded) != 1 || loaded[0].Name != "steps" || loaded[0].Source != command.SourceProject {
		t.Fatalf("loaded %+v, want only the project command steps", loaded)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "exotic.md") || !strings.HasSuffix(warns[0], "put it in your global commands folder to use other characters") {
		t.Fatalf("warnings %q, want one refusing exotic.md with the ASCII advice", warns)
	}
	cases := map[string]string{"/steps": "Steps:\n    1. read\n        2.\nend"}
	for _, text := range roundTripSamples {
		cases["/steps "+text] = "Steps:\n    1. read\n        2. " + text + "\nend"
	}
	for typed, want := range cases {
		m, sent := customModel(t, loaded...)
		m = typeCmd(m, typed)
		if len(*sent) != 1 || (*sent)[0] != want {
			t.Errorf("%s: Submit received %q, want %q", typed, *sent, want)
			continue
		}
		if blocks := userBlocks(m); len(blocks) != 1 || blocks[0] != (*sent)[0] {
			t.Errorf("%s: user block %q, Submit %q: want identical", typed, blocks, *sent)
		}
	}
	m, sent := customModel(t, loaded...)
	m = typeCmd(m, "/exotic")
	if len(*sent) != 0 || m.comp.Hint != "unknown command /exotic" {
		t.Errorf("/exotic: sent %q, hint %q; want nothing sent and unknown", *sent, m.comp.Hint)
	}
}

// TestWrapLookAlikesDrawApart: entry points Enter in the composer (/name),
// for a project Command built by hand, then View at 100 columns, with Unicode
// glyphs and colour off. Each pair of bodies sends two different strings that
// a transcript wrapping without a gutter (wrap, as assistant text is drawn)
// draws alike at the same text width, which the test checks first: a run of
// spaces at a wrap of two lengths, an indent wider than
// the transcript of two widths, a space against a newline where the line
// wraps, a newline against a hard break of a long word, and a hard break
// against a space where the line wraps. In a user block each pair must draw
// two different screens. The same body drawn twice is the control that equal
// screens are seen as equal. TestUserBlockDrawingIsInjective is the
// exhaustive form of this test.
func TestWrapLookAlikesDrawApart(t *testing.T) {
	draw := func(body string) (screen, sent string) {
		m, got := customModel(t, command.Command{Name: "w", Body: body, Source: command.SourceProject})
		m = typeCmd(m, "/w")
		if len(*got) != 1 {
			t.Fatalf("%q: Submit received %q", body, *got)
		}
		return m.View(), (*got)[0]
	}
	m, _ := customModel(t)
	tw := m.layout().ContentW - userGutterW(m.gly)
	x := func(n int) string { return strings.Repeat("x", n) }
	pairs := []struct{ name, a, b string }{
		{"run at a wrap", x(90) + strings.Repeat(" ", 20) + "y", x(90) + strings.Repeat(" ", 500) + "y"},
		{"indent wider than the transcript", "lead\n" + strings.Repeat(" ", 150) + "y", "lead\n" + strings.Repeat(" ", 300) + "y"},
		{"space or newline at a wrap", x(90) + " " + strings.Repeat("b", 20), x(90) + "\n" + strings.Repeat("b", 20)},
		{"newline or hard break", x(tw + 5), x(tw) + "\n" + x(5)},
		{"hard break or space at a wrap", x(tw + 5), x(tw) + " " + x(5)},
	}
	wrapDraw := func(s string) string {
		var rows []string
		for _, l := range strings.Split(s, "\n") {
			rows = append(rows, wrap(l, tw)...)
		}
		return strings.Join(rows, "\n")
	}
	for _, p := range pairs {
		va, sa := draw(p.a)
		vb, sb := draw(p.b)
		if sa == sb {
			t.Errorf("%s: the two bodies sent the same string", p.name)
		}
		if wrapDraw(sa) != wrapDraw(sb) {
			t.Errorf("setup: %s: wrap draws the two differently, so the pair is no look-alike", p.name)
		}
		if va == vb {
			t.Errorf("%s: the two bodies draw the same screen:\n%s", p.name, va)
		}
	}
	first, _ := draw(pairs[0].a)
	again, _ := draw(pairs[0].a)
	if first != again {
		t.Error("control: the same body drew two different screens")
	}
}

// TestExpandTabsMatchTranscript: entry points command.Expand and this
// package's textsafe.ExpandTabs. For lines holding tabs after ASCII, CJK (two cells)
// and box-drawing (ambiguous width, one cell here) characters, Expand's output
// for a global body equals each line passed through ExpandTabs with its
// trailing spaces removed: the command package sends a tab as the spaces the
// transcript draws for it. A line with no tab is the control.
func TestExpandTabsMatchTranscript(t *testing.T) {
	lines := []string{
		"\tone",
		"a\tb\tc",
		"abc\td",
		"abcd\te",
		"\u4e16\tx",
		"\u4e16\u754c\t\ty",
		"\u2500\tz",
		"\u2500\u2500\u2500\tz",
		"tail\t",
		"no tab here",
	}
	for _, l := range lines {
		got, err := command.Expand(command.Command{Body: l, Source: command.SourceGlobal}, "")
		want := strings.TrimRight(textsafe.ExpandTabs(l), " ")
		if err != nil || got != want {
			t.Errorf("%q: Expand = %q, %v; transcript draws %q", l, got, err, want)
		}
	}
}

// TestDisplayLimitPinnedToTranscript: entry points command.FirstUndisplayable
// and Sanitize. The command package restates the transcript's width limit
// because it cannot import this package; its limit must not exceed
// MaxRenderedLineWidth, and a line it accepts, measured with tabs expanded, must
// pass through Sanitize without a cut. The lines include CJK and box-drawing
// characters (ambiguous width), so the command package's pinned width
// condition is compared with this package's measurement (cellWidth) on both.
// A line one cell over is the control: refused by the loader's check and cut by
// Sanitize.
func TestDisplayLimitPinnedToTranscript(t *testing.T) {
	if command.MaxLineWidth > MaxRenderedLineWidth {
		t.Fatalf("command.MaxLineWidth = %d exceeds MaxRenderedLineWidth = %d", command.MaxLineWidth, MaxRenderedLineWidth)
	}
	atLimit := []string{
		strings.Repeat("x", command.MaxLineWidth),
		"\t\t" + strings.Repeat("x", command.MaxLineWidth-8),
		"ab\t" + strings.Repeat("x", command.MaxLineWidth-4),
		strings.Repeat("\u3042", command.MaxLineWidth/2),
		strings.Repeat("\u2500", command.MaxLineWidth),
		"\t" + strings.Repeat("\u2500", command.MaxLineWidth-4),
	}
	for _, l := range atLimit {
		if line, why := command.FirstUndisplayable(l); line != 0 {
			t.Errorf("line of %d cells refused: %s", cellWidth(textsafe.ExpandTabs(l)), why)
		}
		if got := Sanitize(l); strings.Contains(got, "\u22ef") || cellWidth(got) != command.MaxLineWidth {
			t.Errorf("Sanitize altered an accepted line: %d cells in, %d out", command.MaxLineWidth, cellWidth(got))
		}
	}
	over := []string{
		strings.Repeat("x", command.MaxLineWidth+1),
		"\t\t" + strings.Repeat("x", command.MaxLineWidth-7),
		strings.Repeat("\u2500", command.MaxLineWidth+1),
	}
	for _, l := range over {
		if line, _ := command.FirstUndisplayable(l); line == 0 {
			t.Errorf("a line of %d cells was accepted", cellWidth(textsafe.ExpandTabs(l)))
		}
		if got := Sanitize(l); !strings.Contains(got, "\u22ef") {
			t.Errorf("Sanitize did not cut a line over the limit")
		}
	}
}

// TestCustomLookupFoldsTypedName: entry point Enter in the composer. Fix.md
// loads as "fix", so /Fix and /FIX run it; a built-in typed in capitals keeps
// today's behaviour (unknown); the Kelvin sign does not fold to ASCII k, so
// /\u212a with a command "k" loaded is unknown. The lower-case form is the
// control through the same path.
func TestCustomLookupFoldsTypedName(t *testing.T) {
	k := command.Command{Name: "k", Body: "k body", Source: command.SourceGlobal}
	for _, typed := range []string{"/fix a", "/Fix a", "/FIX a"} {
		m, sent := customModel(t, fixCmd)
		_ = typeCmd(m, typed)
		if len(*sent) != 1 || (*sent)[0] != "Please fix: a" {
			t.Errorf("%s: Submit received %q, want the expansion", typed, *sent)
		}
	}
	m, sent := customModel(t, fixCmd)
	m = typeCmd(m, "/HELP")
	if m.modal != nil || m.comp.Hint != "unknown command /HELP" || len(*sent) != 0 {
		t.Errorf("/HELP: modal %v hint %q sent %q; want unknown as before", m.modal != nil, m.comp.Hint, *sent)
	}
	m, sent = customModel(t, k)
	m = typeCmd(m, "/\u212a")
	if len(*sent) != 0 || m.comp.Hint != "unknown command /\u212a" {
		t.Errorf("Kelvin sign: sent %q hint %q; want unknown", *sent, m.comp.Hint)
	}
	m, sent = customModel(t, k)
	m = typeCmd(m, "/k")
	if len(*sent) != 1 {
		t.Errorf("control: /k sent %q", *sent)
	}
}
