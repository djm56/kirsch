package tui

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/command"
)

// agentChoices is what the stubbed AgentChoices callback returns in most tests:
// "none", then the built-in review profile and a global one, with none current.
var agentChoices = []AgentChoice{
	{Name: "none", Description: "no profile", Current: true},
	{Name: "review", Source: "built-in", Description: "Read-only review"},
	{Name: "tidy", Source: "global", Description: "Tidy up"},
}

// agentModel is an 80x24 model whose AgentChoices returns choices and whose
// SetAgent records every name it is called with into *applied and answers err.
func agentModel(choices []AgentChoice, applied *[]string, err error) Model {
	m := newTestModel()
	m.AgentChoices = func() []AgentChoice { return choices }
	m.SetAgent = func(name string) error {
		*applied = append(*applied, name)
		return err
	}
	return m
}

// openedAgentPicker types /agent and stops the test when no picker opens.
func openedAgentPicker(t *testing.T, m Model) Model {
	t.Helper()
	m, _ = submitSlash(t, m, "/agent")
	if m.modal == nil || m.modal.Kind != ModalPicker || len(m.modal.Agents) == 0 {
		t.Fatalf("/agent did not open the agent picker: modal = %+v, notices = %q", m.modal, noticeTexts(m))
	}
	return m
}

// TestAgentPickerListsNoneAndProfiles (T9): entry point /agent typed into the
// composer. The picker lists "none" first and then each profile with its name,
// source and description, marks the current one and selects it. The other rows
// are listed, unmarked and unselected (the control for the marks).
func TestAgentPickerListsNoneAndProfiles(t *testing.T) {
	var applied []string
	m := openedAgentPicker(t, agentModel(agentChoices, &applied, nil))
	want := []string{"none  no profile", "review  built-in  Read-only review", "tidy  global  Tidy up"}
	if !reflect.DeepEqual(m.modal.Lines, want) {
		t.Errorf("picker lines = %q, want %q", m.modal.Lines, want)
	}
	if m.modal.Title != "agent" || m.modal.Sel != 0 {
		t.Errorf("title %q selection %d, want agent and 0 (the current row)", m.modal.Title, m.modal.Sel)
	}
	view := m.View()
	if got := headLine(view, "none  no profile"); !strings.Contains(got, "> none") || !strings.Contains(got, "(current)") {
		t.Errorf("current row = %q, want selected and marked", got)
	}
	other := headLine(view, "review  built-in")
	if other == "" || strings.Contains(other, "(current)") || strings.Contains(other, "> review") {
		t.Errorf("other row = %q, want listed, unmarked and unselected", other)
	}
	if len(applied) != 0 {
		t.Errorf("opening the picker called SetAgent with %q", applied)
	}
}

// TestAgentPickerEnterSwitchesAndEscCancels (T9): entry point /agent, then keys.
// Down then Enter calls SetAgent with the second row's name and closes the
// picker; Esc closes it and calls nothing; Up from the first row stays on it;
// selecting "none" calls SetAgent("none").
func TestAgentPickerEnterSwitchesAndEscCancels(t *testing.T) {
	var applied []string
	m := openedAgentPicker(t, agentModel(agentChoices, &applied, nil))
	m = drive(m, keyType(tea.KeyDown), keyType(tea.KeyEnter))
	if !reflect.DeepEqual(applied, []string{"review"}) || m.modal != nil {
		t.Errorf("Down, Enter: applied %q, modal %+v; want [review] and no modal", applied, m.modal)
	}

	applied = nil
	m = openedAgentPicker(t, agentModel(agentChoices, &applied, nil))
	m = drive(m, keyType(tea.KeyDown), keyType(tea.KeyEsc))
	if len(applied) != 0 || m.modal != nil {
		t.Errorf("Down, Esc: applied %q, modal %+v; want nothing and no modal", applied, m.modal)
	}

	applied = nil
	m = openedAgentPicker(t, agentModel(agentChoices, &applied, nil))
	m = drive(m, keyType(tea.KeyUp), keyType(tea.KeyEnter))
	if !reflect.DeepEqual(applied, []string{"none"}) {
		t.Errorf("Up, Enter on the first row: applied %q, want [none]", applied)
	}
}

// TestAgentPickerShowsAppErrorAndMissingRoute: entry point /agent, then Enter. An
// error from SetAgent is shown as a notice with its own text; with no SetAgent
// wired the notice is noAgentSwitchNotice. With no AgentChoices, or an empty list,
// /agent opens nothing and shows noAgentsNotice.
func TestAgentPickerShowsAppErrorAndMissingRoute(t *testing.T) {
	var applied []string
	m := openedAgentPicker(t, agentModel(agentChoices, &applied, errors.New("cannot switch agent while a turn or session operation is running")))
	m = drive(m, keyType(tea.KeyDown), keyType(tea.KeyEnter))
	if got := noticeTexts(m); !reflect.DeepEqual(got, []string{"cannot switch agent while a turn or session operation is running"}) {
		t.Errorf("notices = %q", got)
	}

	m = agentModel(agentChoices, &applied, nil)
	m.SetAgent = nil
	m = drive(openedAgentPicker(t, m), keyType(tea.KeyEnter))
	if got := noticeTexts(m); !reflect.DeepEqual(got, []string{noAgentSwitchNotice}) {
		t.Errorf("notices with no SetAgent = %q, want %q", got, noAgentSwitchNotice)
	}

	for name, choices := range map[string][]AgentChoice{"nil callback": nil, "empty list": {}} {
		m = newTestModel()
		if name == "empty list" {
			m.AgentChoices = func() []AgentChoice { return choices }
		}
		m, _ = submitSlash(t, m, "/agent")
		if m.modal != nil || !reflect.DeepEqual(noticeTexts(m), []string{noAgentsNotice}) {
			t.Errorf("%s: modal %+v, notices %q; want no picker and %q", name, m.modal, noticeTexts(m), noAgentsNotice)
		}
	}
}

// TestAgentCommandRefusedWhileBusy: entry point Model.runSlash("agent"), which is
// what Enter in the composer reaches. While a turn or a compaction is running
// the command shows agentBusyNotice and opens nothing, and never asks for the
// choices; idle, the same call opens the picker (the control).
func TestAgentCommandRefusedWhileBusy(t *testing.T) {
	for name, busy := range map[string]Busy{
		"turn":       {Active: true, Verb: "thinking"},
		"compaction": {Active: true, Verb: "compacting"},
	} {
		var applied []string
		calls := 0
		m := agentModel(agentChoices, &applied, nil)
		m.AgentChoices = func() []AgentChoice { calls++; return agentChoices }
		m.busy = busy
		out, _ := m.runSlash("agent", "", m.layout())
		got := out.(Model)
		if got.modal != nil || !reflect.DeepEqual(noticeTexts(got), []string{agentBusyNotice}) || calls != 0 {
			t.Errorf("%s: modal %+v, notices %q, choices calls %d", name, got.modal, noticeTexts(got), calls)
		}
	}
	m := agentModel(agentChoices, new([]string), nil)
	out, _ := m.runSlash("agent", "", m.layout())
	if got := out.(Model); got.modal == nil || got.modal.Kind != ModalPicker {
		t.Errorf("idle: modal %+v, want the picker (control)", got.modal)
	}
}

// TestAgentPickerDrawsDescriptionSafely (T9): entry point /agent. A description
// holding a tab, an escape sequence and a very long tail is drawn with the tab
// expanded to spaces, the escape sequence gone, and the row cut to the modal's
// text width with the truncation glyph, so no row is wider than the box. The
// control row, a short description, is drawn whole.
func TestAgentPickerDrawsDescriptionSafely(t *testing.T) {
	long := "tab\there \x1b[31mred\x1b[0m " + strings.Repeat("long ", 60)
	choices := []AgentChoice{
		{Name: "none", Description: "no profile", Current: true},
		{Name: "hostile", Source: "global", Description: long},
	}
	m := openedAgentPicker(t, agentModel(choices, new([]string), nil))
	for _, line := range m.modal.Lines {
		if strings.ContainsAny(line, "\t\x1b") {
			t.Errorf("picker line %q holds a tab or an escape", line)
		}
	}
	// The tab sits at column 3 of the description, so it draws as one space.
	if !strings.Contains(m.modal.Lines[1], "tab here red long") {
		t.Errorf("tab not expanded, or escape kept, in %q", m.modal.Lines[1])
	}
	view := m.View()
	if strings.ContainsAny(view, "\t\x1b") {
		t.Error("the drawn view holds a tab or an escape")
	}
	row := headLine(view, "hostile")
	if row == "" {
		t.Fatalf("no row for the hostile profile in:\n%s", view)
	}
	if !strings.Contains(row, m.gly.Trunc) {
		t.Errorf("row %q is not cut with %q", row, m.gly.Trunc)
	}
	frame := headLine(view, "none  no profile")
	if cellWidth(row) != cellWidth(frame) {
		t.Errorf("clipped row is %d cells wide and the control row %d; the box is the same width for both", cellWidth(row), cellWidth(frame))
	}
	if !strings.Contains(frame, "no profile") {
		t.Errorf("control row %q lost its description", frame)
	}
}

// TestAgentChangedMsgShowsInStatusBarAndStatus: entry points Model.Update with an
// AgentChangedMsg, Model.statusRow and /status. A name shows as "agent NAME" in
// the status bar and in /status; an empty name shows neither (the control, the
// same bar before the message and after one that clears the name).
func TestAgentChangedMsgShowsInStatusBarAndStatus(t *testing.T) {
	lay := Layout{TermW: 120, ContentW: 116, Pad: 2}
	m := statusEndpointModel()
	m.StatusInfo = func() StatusInfoMsg {
		return StatusInfoMsg{Endpoint: "anthropic", Agent: m.status.Agent, CompactionPercent: -1}
	}
	if row := m.statusRow(lay); strings.Contains(row, "agent") {
		t.Fatalf("control: the bar names an agent before one is set: %q", row)
	}
	m = send(m, AgentChangedMsg{Name: "review"})
	if m.status.Agent != "review" {
		t.Fatalf("status.Agent = %q", m.status.Agent)
	}
	if row := m.statusRow(lay); !strings.Contains(row, "anthropic/claude-sonnet-5-5 \u00b7 agent review \u00b7 idle") {
		t.Errorf("status bar = %q, want the agent after the model", row)
	}
	info := StatusInfoMsg{Endpoint: "anthropic", Agent: "review", CompactionPercent: -1}
	m.StatusInfo = func() StatusInfoMsg { return info }
	out, _ := m.runSlash("status", "", Layout{TermW: 120, ContentW: 116, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
	text := flatten(strings.Join(out.(Model).plainLines, "\n"))
	if !strings.Contains(text, "endpoint anthropic \u00b7 agent review \u00b7 base_url") {
		t.Errorf("/status = %q, want the agent after the endpoint", text)
	}
	info.Agent = ""
	out, _ = m.runSlash("status", "", Layout{TermW: 120, ContentW: 116, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
	if text := flatten(strings.Join(out.(Model).plainLines, "\n")); strings.Contains(text, "agent") {
		t.Errorf("/status with no agent mentions one: %q", text)
	}

	m = send(m, AgentChangedMsg{})
	if row := m.statusRow(lay); strings.Contains(row, "agent") {
		t.Errorf("status bar after clearing the agent: %q", row)
	}
}

// TestStatusBarLadderKeepsModelWhenAgentDoesNotFit: entry point
// Model.statusRow. With an agent set and a width where the left segment
// "endpoint/model, agent NAME, idle" does not fit but "endpoint/model, idle"
// does (the segments joined by the bullet glyph), the bar drops the agent and
// keeps the model; narrower still it falls to the family as it always did. The
// row is never wider than ContentW.
func TestStatusBarLadderKeepsModelWhenAgentDoesNotFit(t *testing.T) {
	m := statusEndpointModel()
	m.status.Agent = "review"
	full := "anthropic/claude-sonnet-5-5 \u00b7 agent review \u00b7 idle"
	noAgent := "anthropic/claude-sonnet-5-5 \u00b7 idle"
	if w := cellWidth(m.statusRow(Layout{TermW: 120, ContentW: 116, Pad: 2})); w < cellWidth(full) {
		t.Fatalf("control: the wide row is %d cells, less than the full left %d", w, cellWidth(full))
	}
	mid := Layout{TermW: 60, ContentW: cellWidth(noAgent) + 2, Pad: 2}
	if cellWidth(full) <= mid.ContentW {
		t.Fatalf("test setup: %d cells fit the full left in %d", cellWidth(full), mid.ContentW)
	}
	row := m.statusRow(mid)
	if !strings.Contains(row, noAgent) || strings.Contains(row, "agent review") || cellWidth(row) > mid.ContentW {
		t.Errorf("mid-width row = %q, want the model with no agent", row)
	}
	narrow := m.statusRow(Layout{TermW: 24, ContentW: 20, Pad: 2})
	if strings.Contains(narrow, "anthropic") || strings.Contains(narrow, "agent") || cellWidth(narrow) > 20 {
		t.Errorf("narrow row = %q, want the family rung", narrow)
	}
}

// TestStatusBarLadderPlacesAgentBetweenGrantsAndModel: entry point
// Model.statusRow with an agent set, a grant count of 12 (GetGrantCount) and a
// token figure on a Layout that shows tokens, once idle and once awaiting an
// approval, which draws the spinner. For each rung below the widest, the
// ContentW is exactly that rung's width, so the ladder's first candidate that
// fits must be that rung: the token figure goes first, then the grants, then
// the agent, then the model shortens to its family, and, awaiting the approval,
// the verb goes last and leaves the bare spinner.
//
// Each step is checked by a width condition that the setup asserts: the part a
// step keeps is no wider than the part it drops in its place, so a ladder that
// took the two steps the other way round would draw a row that also fits at
// that rung's width, and is not the row wanted. The token figures are no wider
// than "12 grants"; "12 grants" is no wider than "agent review"; the family
// with the agent is no wider than the endpoint/model label; and the label with
// the bare spinner is no wider than the family with "awaiting approval". The
// token figure is covered in its two forms, the last-call figure
// (Status.Tokens) and session totals, whose narrowest rung is the session sum
// ("N tok"); the wider token rungs of session totals are not checked here. The
// widest row holds every part (control: the parts are drawn when there is
// room).
func TestStatusBarLadderPlacesAgentBetweenGrantsAndModel(t *testing.T) {
	const (
		dot    = " \u00b7 "
		label  = "anthropic/claude-sonnet-5-5"
		agent  = "agent review"
		grants = "12 grants"
	)
	for _, tc := range []struct {
		name     string
		approval bool
		tokens   func(*Model)
		wideTok  string // the token figure on the widest rung
		tok      string // the token figure on the narrowest rung that has one
	}{
		{"idle, last-call tokens", false, func(m *Model) { m.status.Tokens = 12400 }, "12.4k tok", "12.4k tok"},
		{"idle, session tokens", false, func(m *Model) { m.status.SessionTokensIn, m.status.SessionTokensOut = 1000, 200 }, "in 1.0k out 200", "1.2k tok"},
		{"awaiting approval, last-call tokens", true, func(m *Model) { m.status.Tokens = 12400 }, "12.4k tok", "12.4k tok"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := statusEndpointModel()
			m.status.Agent = "review"
			m.GetGrantCount = func() int { return 12 }
			tc.tokens(&m)
			state := "idle"
			spinner := ""
			if tc.approval {
				m.pendingApproval = 1
				spinner = m.gly.Spinner[m.frame%len(m.gly.Spinner)]
				state = spinner + " awaiting approval"
			}
			family := m.status.Family
			lay := func(w int) Layout { return Layout{TermW: w + 4, ContentW: w, Pad: 2, ShowTokens: true} }

			// The width conditions above; each is what lets a swap of its step fail.
			setup := []struct {
				keep, drop string
			}{
				{tc.tok, grants},
				{grants, agent},
				{family + dot + agent, label},
			}
			if tc.approval {
				setup = append(setup, struct{ keep, drop string }{label + dot + spinner, family + dot + state})
			}
			for _, s := range setup {
				if cellWidth(s.keep) > cellWidth(s.drop) {
					t.Fatalf("test setup: %q (%d) is wider than %q (%d)", s.keep, cellWidth(s.keep), s.drop, cellWidth(s.drop))
				}
			}

			wide := m.statusRow(lay(200))
			for _, part := range []string{label, agent, state, tc.wideTok, grants} {
				if !strings.Contains(wide, part) {
					t.Fatalf("control: the wide row %q lacks %q", wide, part)
				}
			}
			rungs := []struct{ name, want string }{
				{"tokens dropped", label + dot + agent + dot + state + dot + grants},
				{"grants dropped", label + dot + agent + dot + state},
				{"agent dropped", label + dot + state},
				{"family", family + dot + state},
			}
			if tc.approval {
				rungs = append(rungs, struct{ name, want string }{"bare spinner", spinner})
			}
			// A rung that drops the token figure must be narrower than the one with
			// it, so the first rung is checked against the narrowest token rung.
			above := label + dot + agent + dot + state + dot + tc.tok + dot + grants
			for _, r := range rungs {
				w := cellWidth(r.want)
				if cellWidth(above) <= w {
					t.Fatalf("test setup: %q (%d) is not wider than %q (%d)", above, cellWidth(above), r.want, w)
				}
				if got := m.statusRow(lay(w)); got != r.want {
					t.Errorf("%s: at ContentW %d the row = %q, want %q", r.name, w, got, r.want)
				}
				above = r.want
			}
		})
	}
}

// TestAgentIsABuiltInCommand: entry points SlashCommands, completeSlash, helpLines
// and command.Load with SlashCommands as the built-in names. /agent is listed, is
// completed from "ag", is in the help overlay, and a custom command file named
// agent.md is skipped as taken by the built-in, so it cannot shadow the picker.
// "a" no longer completes, since /approvals and /agent share it (the control that
// the completion test can say no).
func TestAgentIsABuiltInCommand(t *testing.T) {
	found := false
	for _, c := range SlashCommands {
		if c == "agent" {
			found = true
		}
	}
	if !found {
		t.Fatalf("SlashCommands lacks agent: %v", SlashCommands)
	}
	if got, ok := completeSlash("ag"); !ok || got != "agent" {
		t.Errorf("completeSlash(ag) = %q, %v, want agent, true", got, ok)
	}
	if _, ok := completeSlash("a"); ok {
		t.Error("completeSlash(a) completed although /approvals and /agent share it")
	}
	if got, ok := completeSlash("ap"); !ok || got != "approvals" {
		t.Errorf("completeSlash(ap) = %q, %v, want approvals, true (control)", got, ok)
	}
	if !strings.Contains(strings.Join(helpLines(), "\n"), "/agent") {
		t.Error("the help overlay does not list /agent")
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agent.md"), []byte("body"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.md"), []byte("body"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmds, warns := command.Load(dir, "", "", SlashCommands)
	if len(cmds) != 1 || cmds[0].Name != "other" {
		t.Errorf("commands = %+v, want only other", cmds)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "/agent is already taken by built-in /agent") {
		t.Errorf("warnings = %q, want agent.md refused as taken by the built-in", warns)
	}
}
