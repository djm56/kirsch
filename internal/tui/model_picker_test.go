package tui

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// appBusyText is the text of app.ErrModelSwitchBusy. internal/tui may not import
// internal/app, so it is repeated here; the picker must show an error's text as
// it is, whatever the text.
const appBusyText = "cannot switch model while a turn or session operation is running"

// dataFlowHead is the opening words of DataFlowNotice, short enough to sit on
// the first row when the notice wraps.
const dataFlowHead = "Using opencode sends prompts"

// pickChoices is what the stubbed ModelChoices callback returns in most tests:
// anthropic, which is the current main, and opencode.
var pickChoices = []ModelChoice{
	{Endpoint: "anthropic", Model: "claude-sonnet-5-5", Current: true},
	{Endpoint: "opencode", Model: "minimax-m3"},
}

// pickerModel is an 80x24 model with ModelChoices returning choices and
// SetMainEndpoint recording every endpoint it is called with into *applied and
// answering err. choicesCalls counts the ModelChoices calls.
func pickerModel(choices []ModelChoice, applied *[]string, err error, choicesCalls *int) Model {
	m := newTestModel()
	m.ModelChoices = func() []ModelChoice {
		if choicesCalls != nil {
			*choicesCalls++
		}
		return choices
	}
	m.SetMainEndpoint = func(name string) error {
		*applied = append(*applied, name)
		return err
	}
	return m
}

// slashModel types "/model" and presses Enter in the composer, the entry point
// of the command.
func slashModel(t *testing.T, m Model) Model {
	t.Helper()
	m, _ = submitSlash(t, m, "/model")
	return m
}

// openedPicker is slashModel for a test that needs the picker open: it stops the
// test when /model leaves no picker, rather than letting the test dereference a
// missing modal.
func openedPicker(t *testing.T, m Model) Model {
	t.Helper()
	m = slashModel(t, m)
	if m.modal == nil || m.modal.Kind != ModalPicker {
		t.Fatalf("/model did not open the picker: modal = %+v, notices = %q", m.modal, noticeTexts(m))
	}
	return m
}

// noticeTexts returns the text of every notice in the transcript, in order.
func noticeTexts(m Model) []string {
	var out []string
	for _, it := range m.tr.Items() {
		if it.Kind == KindNotice {
			out = append(out, it.Notice.Text)
		}
	}
	return out
}

// TestModelCommandOpensPickerOfChoices: entry point /model typed into the
// composer. The picker lists exactly what ModelChoices returned, as
// endpoint/model, marks the current one with "(current)", and selects it.
// The control is the second endpoint, which is listed and not marked.
func TestModelCommandOpensPickerOfChoices(t *testing.T) {
	var applied []string
	m := slashModel(t, pickerModel(pickChoices, &applied, nil, nil))
	if m.mode() != ModeModal || m.modal == nil || m.modal.Kind != ModalPicker {
		t.Fatalf("mode = %v, modal = %+v, want the picker open", m.mode(), m.modal)
	}
	if want := []string{"anthropic/claude-sonnet-5-5", "opencode/minimax-m3"}; !reflect.DeepEqual(m.modal.Lines, want) {
		t.Errorf("picker lines = %q, want %q", m.modal.Lines, want)
	}
	if m.modal.Sel != 0 {
		t.Errorf("selection = %d, want 0 (the current endpoint)", m.modal.Sel)
	}
	view := m.View()
	if got := headLine(view, "anthropic/claude-sonnet-5-5 (current)"); got == "" || !strings.Contains(got, "> anthropic") {
		t.Errorf("current row is not selected and marked: %q", got)
	}
	other := headLine(view, "opencode/minimax-m3")
	if other == "" || strings.Contains(other, "(current)") || strings.Contains(other, "> opencode") {
		t.Errorf("other row = %q, want listed, unmarked and unselected", other)
	}
	if len(applied) != 0 {
		t.Errorf("opening the picker called SetMainEndpoint with %q", applied)
	}
}

// TestPickerOpensOnTheCurrentRow: entry point /model. When the current
// endpoint is not the first choice, the selection starts on it, and Enter with
// no key pressed applies it. The control is Up from that row, after which Enter
// applies the first row.
func TestPickerOpensOnTheCurrentRow(t *testing.T) {
	var applied []string
	choices := []ModelChoice{
		{Endpoint: "anthropic", Model: "claude-sonnet-5-5"},
		{Endpoint: "opencode", Model: "minimax-m3", Current: true},
	}
	m := openedPicker(t, pickerModel(choices, &applied, nil, nil))
	if m.modal.Sel != 1 {
		t.Fatalf("selection = %d, want 1 (opencode, the current endpoint)", m.modal.Sel)
	}
	drive(m, keyType(tea.KeyEnter))
	if !reflect.DeepEqual(applied, []string{"opencode"}) {
		t.Errorf("Enter applied %q, want [opencode]", applied)
	}

	var upApplied []string
	m = openedPicker(t, pickerModel(choices, &upApplied, nil, nil))
	drive(m, keyType(tea.KeyUp), keyType(tea.KeyEnter))
	if !reflect.DeepEqual(upApplied, []string{"anthropic"}) {
		t.Errorf("control: Up then Enter applied %q, want [anthropic]", upApplied)
	}
}

// TestPickerKeysMoveSelectionAndEnterApplies: entry point the picker's keys
// through Update. Down moves to the second row and stops there on a second
// Down; Up and k and j move the same way; Enter then calls SetMainEndpoint with
// the selected endpoint, closes the picker, and shows no notice on success.
func TestPickerKeysMoveSelectionAndEnterApplies(t *testing.T) {
	var applied []string
	m := openedPicker(t, pickerModel(pickChoices, &applied, nil, nil))

	m = drive(m, keyType(tea.KeyDown))
	if m.modal.Sel != 1 {
		t.Fatalf("after Down, selection = %d, want 1", m.modal.Sel)
	}
	m = drive(m, keyType(tea.KeyDown))
	if m.modal.Sel != 1 {
		t.Errorf("Down past the last row moved the selection to %d", m.modal.Sel)
	}
	m = drive(m, key('k'))
	if m.modal.Sel != 0 {
		t.Errorf("after k, selection = %d, want 0", m.modal.Sel)
	}
	m = drive(m, keyType(tea.KeyUp))
	if m.modal.Sel != 0 {
		t.Errorf("Up past the first row moved the selection to %d", m.modal.Sel)
	}
	m = drive(m, key('j'))
	if m.modal.Sel != 1 {
		t.Errorf("after j, selection = %d, want 1", m.modal.Sel)
	}

	m = drive(m, keyType(tea.KeyEnter))
	if !reflect.DeepEqual(applied, []string{"opencode"}) {
		t.Errorf("Enter applied %q, want [opencode]", applied)
	}
	if m.modal != nil || m.mode() != ModeComposing {
		t.Errorf("after Enter: modal = %+v, mode = %v, want the picker closed", m.modal, m.mode())
	}
	if n := noticeTexts(m); len(n) != 0 {
		t.Errorf("a successful switch showed notices %q, want none", n)
	}
}

// TestPickerEscClosesWithoutApplying: entry point the picker's Esc and Ctrl+C
// through Update, after moving the selection to the second row. Neither calls
// SetMainEndpoint. The control is Enter on the same state, which does.
func TestPickerEscClosesWithoutApplying(t *testing.T) {
	for _, tc := range []struct {
		name string
		k    tea.KeyType
	}{{"Esc", tea.KeyEsc}, {"Ctrl+C", tea.KeyCtrlC}} {
		t.Run(tc.name, func(t *testing.T) {
			var applied []string
			m := openedPicker(t, pickerModel(pickChoices, &applied, nil, nil))
			m = drive(m, keyType(tea.KeyDown), keyType(tc.k))
			if m.modal != nil {
				t.Errorf("%s left the picker open", tc.name)
			}
			if len(applied) != 0 {
				t.Errorf("%s applied %q, want no call", tc.name, applied)
			}
			if n := noticeTexts(m); len(n) != 0 {
				t.Errorf("%s showed notices %q, want none", tc.name, n)
			}
		})
	}

	var applied []string
	m := openedPicker(t, pickerModel(pickChoices, &applied, nil, nil))
	drive(m, keyType(tea.KeyDown), keyType(tea.KeyEnter))
	if !reflect.DeepEqual(applied, []string{"opencode"}) {
		t.Errorf("control: Enter applied %q, want [opencode]", applied)
	}
}

// TestPickerShowsTheErrorFromSetMainEndpoint: entry point Enter in the picker.
// An error from SetMainEndpoint closes the picker and its text becomes a
// notice, unchanged. The text is app.ErrModelSwitchBusy's, which the App
// returns while a turn, a compaction or a session operation is running, as when
// one starts after the picker opened; any other error is shown the same way
// (second subtest). Control: a nil error shows no notice
// (TestPickerKeysMoveSelectionAndEnterApplies).
func TestPickerShowsTheErrorFromSetMainEndpoint(t *testing.T) {
	for _, text := range []string{appBusyText, `no API key for endpoint "opencode" (set KIRSCH_OC_KEY or OC_KEY)`} {
		t.Run(text, func(t *testing.T) {
			var applied []string
			m := openedPicker(t, pickerModel(pickChoices, &applied, errors.New(text), nil))
			m = drive(m, keyType(tea.KeyDown), keyType(tea.KeyEnter))
			if m.modal != nil {
				t.Error("the picker stayed open after an error")
			}
			if got := noticeTexts(m); !reflect.DeepEqual(got, []string{text}) {
				t.Errorf("notices = %q, want [%q]", got, text)
			}
		})
	}
}

// TestPickerEnterWithNoRouteShowsNotice: entry point Enter in the picker with
// SetMainEndpoint nil. The picker closes and the notice says switching is not
// available; nothing panics.
func TestPickerEnterWithNoRouteShowsNotice(t *testing.T) {
	var applied []string
	m := pickerModel(pickChoices, &applied, nil, nil)
	m.SetMainEndpoint = nil
	m = drive(openedPicker(t, m), keyType(tea.KeyEnter))
	if m.modal != nil {
		t.Error("the picker stayed open")
	}
	if got := noticeTexts(m); !reflect.DeepEqual(got, []string{noModelSwitchNotice}) {
		t.Errorf("notices = %q, want [%q]", got, noModelSwitchNotice)
	}
}

// TestModelCommandRefusedWhileBusy: entry point Model.runSlash("model"), called
// directly. The composer's Enter key does nothing while a turn is live
// (keyComposing returns before submit), so a typed /model cannot reach runSlash
// busy: the guard is reachable only by calling runSlash directly, which this
// test does, as /compact's busy guard would be driven. What a user can reach is
// the App's ErrModelSwitchBusy text, shown when a turn or compaction starts
// after the picker opened (TestPickerShowsTheErrorFromSetMainEndpoint). The TUI
// is busy on a turn, and then busy on a compaction (busy and compacting both
// set, as the /compact arm sets them). Each shows the busy notice, opens no
// picker and does not ask ModelChoices. The control is the same model idle,
// through the same call, which opens the picker.
func TestModelCommandRefusedWhileBusy(t *testing.T) {
	cases := []struct {
		name string
		set  func(*Model)
	}{
		{"turn", func(m *Model) { m.busy = Busy{Active: true, Verb: "thinking"} }},
		{"compaction", func(m *Model) {
			m.busy = Busy{Active: true, Verb: "compacting"}
			m.compacting = true
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var applied []string
			calls := 0
			m := pickerModel(pickChoices, &applied, nil, &calls)
			tc.set(&m)
			next, _ := m.runSlash("model", "", m.layout())
			m = next.(Model)
			if m.modal != nil {
				t.Error("the picker opened while busy")
			}
			if got := noticeTexts(m); !reflect.DeepEqual(got, []string{modelBusyNotice}) {
				t.Errorf("notices = %q, want [%q]", got, modelBusyNotice)
			}
			if calls != 0 {
				t.Errorf("ModelChoices was called %d times while busy", calls)
			}
		})
	}

	var applied []string
	idle := pickerModel(pickChoices, &applied, nil, nil)
	next, _ := idle.runSlash("model", "", idle.layout())
	if next.(Model).modal == nil {
		t.Error("control: the idle model did not open the picker")
	}
}

// TestModelCommandWithNoChoicesShowsNotice: entry point /model typed into the
// composer. ModelChoices returning nothing, and ModelChoices being nil, each
// show the no-choices notice and open no picker. The control is one choice,
// which opens the picker.
func TestModelCommandWithNoChoicesShowsNotice(t *testing.T) {
	var applied []string
	for name, m := range map[string]Model{
		"empty list": pickerModel(nil, &applied, nil, nil),
		"nil func": func() Model {
			m := pickerModel(nil, &applied, nil, nil)
			m.ModelChoices = nil
			return m
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			m = slashModel(t, m)
			if m.modal != nil {
				t.Error("an empty picker was opened")
			}
			if got := noticeTexts(m); !reflect.DeepEqual(got, []string{noModelChoicesNotice}) {
				t.Errorf("notices = %q, want [%q]", got, noModelChoicesNotice)
			}
		})
	}

	one := []ModelChoice{{Endpoint: "anthropic", Model: "claude-sonnet-5-5", Current: true}}
	m := slashModel(t, pickerModel(one, &applied, nil, nil))
	if m.modal == nil || m.modal.Kind != ModalPicker || len(m.modal.Lines) != len(one) {
		t.Errorf("control: one choice gave modal %+v, want the picker with that row", m.modal)
	}
}

// TestPickerScrollsToKeepSelectionVisible: entry point the picker's Down key
// through Update, on a terminal 80x12 with choices ep-a to ep-l, more rows than
// the picker's body can show. After Down is pressed to the last row the frame
// shows that row; the first row has scrolled off. The control is the opening
// frame, which shows the first row and not the last.
func TestPickerScrollsToKeepSelectionVisible(t *testing.T) {
	var choices []ModelChoice
	for _, n := range strings.Split("a b c d e f g h i j k l", " ") {
		choices = append(choices, ModelChoice{Endpoint: "ep-" + n, Model: "model"})
	}
	var applied []string
	m := newTestModel()
	m = drive(m, tea.WindowSizeMsg{Width: 80, Height: 12})
	m.ModelChoices = func() []ModelChoice { return choices }
	m.SetMainEndpoint = func(name string) error { applied = append(applied, name); return nil }
	m = openedPicker(t, m)

	open := m.View()
	if headLine(open, "ep-a/model") == "" || headLine(open, "ep-l/model") != "" {
		t.Fatalf("opening frame should show the first row and not the last:\n%s", open)
	}
	for range choices {
		m = drive(m, keyType(tea.KeyDown))
	}
	end := m.View()
	if got := headLine(end, "> ep-l/model"); got == "" {
		t.Errorf("the selected last row is not on screen:\n%s", end)
	}
	if headLine(end, "ep-a/model") != "" {
		t.Errorf("the first row is still on screen after scrolling to the last:\n%s", end)
	}
	drive(m, keyType(tea.KeyEnter))
	if !reflect.DeepEqual(applied, []string{"ep-l"}) {
		t.Errorf("Enter applied %q, want [ep-l]", applied)
	}
}

// TestModelIsInHelpAndCompletion: entry points helpLines and completeSlash. The
// help overlay's commands list names /model and Tab completes "mod" to it
// uniquely. The control is /new, which both already do.
func TestModelIsInHelpAndCompletion(t *testing.T) {
	has := func(cmd string) bool {
		for _, l := range helpLines() {
			for _, f := range strings.Fields(l) {
				if f == "/"+cmd {
					return true
				}
			}
		}
		return false
	}
	if !has("model") {
		t.Error("helpLines does not list /model")
	}
	if !has("new") {
		t.Error("control: helpLines does not list /new")
	}
	if got, unique := completeSlash("mod"); !unique || got != "model" {
		t.Errorf("completeSlash(mod) = %q, %v; want model, true", got, unique)
	}
}

// TestPackHelpCommandsKeepsOrderAndFitsWidth: entry point packHelpCommands over
// SlashCommands. Joining the rows' words gives the commands in their order, no
// row is wider than helpCmdsWidth, and a row is broken only where the next
// command would not have fit (checked by trying to add it). A command wider than
// the width stands alone.
func TestPackHelpCommandsKeepsOrderAndFitsWidth(t *testing.T) {
	var cmds []string
	for _, c := range SlashCommands {
		cmds = append(cmds, "/"+c)
	}
	rows := packHelpCommands(cmds, helpCmdsWidth)
	var flat []string
	for i, r := range rows {
		if cellWidth(r) > helpCmdsWidth {
			t.Errorf("row %q is %d cells, over %d", r, cellWidth(r), helpCmdsWidth)
		}
		flat = append(flat, strings.Fields(r)...)
		if i+1 < len(rows) {
			next := strings.Fields(rows[i+1])[0]
			if cellWidth(r)+2+cellWidth(next) <= helpCmdsWidth {
				t.Errorf("row %q was broken before %q although it fits", r, next)
			}
		}
	}
	if !reflect.DeepEqual(flat, cmds) {
		t.Errorf("packed commands = %q, want %q", flat, cmds)
	}
	if got := packHelpCommands([]string{"/a", "/very-long-command", "/b"}, 5); !reflect.DeepEqual(got, []string{"/a", "/very-long-command", "/b"}) {
		t.Errorf("over-wide command: rows = %q, want each on its own row", got)
	}
}

// TestOnboardingFollowsAModelSwitch: entry point Update with the two messages
// the App sends after a switch, ModelChangedMsg then the onboarding refresh,
// over a model that starts on the empty-session onboarding.
//
//   - keyless main: the no-API-key hint is shown; ModelChangedMsg then
//     OnboardingClearMsg leaves a frame without it (the hint is gone);
//   - switch to opencode: OnboardingStateMsg for opencode shows the data-flow
//     notice, and the frame before it did not (control for the next step);
//   - switch away from opencode: OnboardingClearMsg removes the notice.
func TestOnboardingFollowsAModelSwitch(t *testing.T) {
	m := newTestModel()
	m = drive(m, OnboardingStateMsg{
		NoAPIKey: true, KeyVars: [2]string{"KIRSCH_DFLT_KEY", "DFLT_KEY"}, Endpoint: "dflt",
	})
	if !strings.Contains(m.View(), "No API key") {
		t.Fatalf("setup: the keyless onboarding hint is not shown:\n%s", m.View())
	}

	m = drive(m, ModelChangedMsg{Endpoint: "chosen", Model: "claude-sonnet-5-5"}, OnboardingClearMsg{})
	if v := m.View(); strings.Contains(v, "No API key") {
		t.Errorf("the no-key hint is still shown after the switch to a keyed main:\n%s", v)
	}
	if strings.Contains(m.View(), dataFlowHead) {
		t.Fatalf("setup: the data-flow notice is shown before the switch to opencode")
	}

	m = drive(m, ModelChangedMsg{Endpoint: "opencode", Model: "minimax-m3"}, OnboardingStateMsg{Endpoint: "opencode", ShowDataFlowNotice: true})
	if !strings.Contains(m.View(), dataFlowHead) {
		t.Errorf("the data-flow notice is not shown after the switch to opencode:\n%s", m.View())
	}

	m = drive(m, ModelChangedMsg{Endpoint: "chosen", Model: "claude-sonnet-5-5"}, OnboardingClearMsg{})
	if strings.Contains(m.View(), dataFlowHead) {
		t.Errorf("the data-flow notice is still shown after the switch away from opencode:\n%s", m.View())
	}
}

// TestPickerKeysDoNothingWhileTheBodyIsHidden: entry point the picker's keys
// through Update, on a terminal 40x7, where the height ladder draws no body (the
// frame is borders and a footer reading "Esc cancel"). Down, j, k, Up and Enter
// leave the selection where it was, the picker open and SetMainEndpoint
// uncalled; Esc and Ctrl+C close it. The control is the same choices at 40x24,
// where Down moves the selection and Enter applies it.
func TestPickerKeysDoNothingWhileTheBodyIsHidden(t *testing.T) {
	sized := func(t *testing.T, h int, applied *[]string) Model {
		m := pickerModel(pickChoices, applied, nil, nil)
		m = drive(m, tea.WindowSizeMsg{Width: 40, Height: h})
		return openedPicker(t, m)
	}

	var applied []string
	m := sized(t, 7, &applied)
	if _, bodyH := m.modalExtent(m.layout()); bodyH != 0 {
		t.Fatalf("body height at 40x7 = %d, want 0 (the rung under test)", bodyH)
	}
	if headLine(m.View(), "opencode/minimax-m3") != "" {
		t.Fatalf("a row is on screen at 40x7:\n%s", m.View())
	}
	m = drive(m, keyType(tea.KeyDown), key('j'), key('k'), keyType(tea.KeyUp), keyType(tea.KeyDown), keyType(tea.KeyEnter))
	if m.modal == nil {
		t.Error("a key closed the picker; only Esc and Ctrl+C may")
	}
	if m.modal != nil && m.modal.Sel != 0 {
		t.Errorf("selection = %d, want 0: no key may move it while no row is shown", m.modal.Sel)
	}
	if len(applied) != 0 {
		t.Errorf("SetMainEndpoint was called with %q while the body was hidden", applied)
	}

	for _, tc := range []struct {
		name string
		k    tea.KeyType
	}{{"Esc", tea.KeyEsc}, {"Ctrl+C", tea.KeyCtrlC}} {
		t.Run(tc.name, func(t *testing.T) {
			var a []string
			if got := drive(sized(t, 7, &a), keyType(tc.k)); got.modal != nil {
				t.Errorf("%s left the picker open", tc.name)
			}
		})
	}

	var tall []string
	m = sized(t, 24, &tall)
	m = drive(m, keyType(tea.KeyDown))
	if m.modal.Sel != 1 {
		t.Errorf("control: Down at 40x24 left the selection at %d, want 1", m.modal.Sel)
	}
	drive(m, keyType(tea.KeyEnter))
	if !reflect.DeepEqual(tall, []string{"opencode"}) {
		t.Errorf("control: Enter at 40x24 applied %q, want [opencode]", tall)
	}
}

// TestPickerResizeKeepsTheSelectionInView: entry point a tea.WindowSizeMsg
// through Update while the picker is open, with no key pressed after it. The
// picker has choices ep-a to ep-l with the last selected, on 80x24, where every
// row shows. After the terminal shrinks to 80x12 the frame shows the selected
// last row and not the first. The control is the frame before the resize,
// which shows both.
func TestPickerResizeKeepsTheSelectionInView(t *testing.T) {
	var choices []ModelChoice
	for _, n := range strings.Split("a b c d e f g h i j k l", " ") {
		choices = append(choices, ModelChoice{Endpoint: "ep-" + n, Model: "model"})
	}
	choices[len(choices)-1].Current = true // the picker opens on it
	var applied []string
	m := pickerModel(choices, &applied, nil, nil)
	m = openedPicker(t, m)
	before := m.View()
	if headLine(before, "> ep-l/model") == "" || headLine(before, "ep-a/model") == "" {
		t.Fatalf("control: at 80x24 the selected last row and the first row should both show:\n%s", before)
	}
	m = drive(m, tea.WindowSizeMsg{Width: 80, Height: 12})
	after := m.View()
	if headLine(after, "> ep-l/model") == "" {
		t.Errorf("after the resize the selected row is not on screen:\n%s", after)
	}
	if headLine(after, "ep-a/model") != "" {
		t.Errorf("after the resize the first row is still on screen, so the body did not shrink:\n%s", after)
	}
}

// TestPickerRowCutKeepsTheCurrentMarker: entry point /model typed into the
// composer on a 40-column terminal without colour (newTestModel's capabilities,
// the NO_COLOR state), where the current row is too long for the box. The label
// is cut, shown ending in the truncation glyph, and " (current)" follows it
// whole. The control is the other row, which is not cut and has no marker.
func TestPickerRowCutKeepsTheCurrentMarker(t *testing.T) {
	var applied []string
	m := pickerModel(pickChoices, &applied, nil, nil)
	m = drive(m, tea.WindowSizeMsg{Width: 40, Height: 24})
	m = openedPicker(t, m)
	view := m.View()
	if got := headLine(view, "(current)"); !strings.Contains(got, m.gly.Trunc+" (current)") {
		t.Errorf("the current row = %q, want the label cut with %q and (current) whole after it", got, m.gly.Trunc)
	}
	if got := headLine(view, "opencode/minimax-m3"); got == "" || strings.Contains(got, m.gly.Trunc) || strings.Contains(got, "(current)") {
		t.Errorf("control: the other row = %q, want it listed whole and unmarked", got)
	}
}
