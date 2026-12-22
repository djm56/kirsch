package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// hostileID is a model id a hostile server could send: a clear-screen escape
// sequence, a newline and a tab around printable text.
const hostileID = "\x1b[2Jevil\nrow\tend"

// hasControl reports whether s holds a C0 control character or DEL.
func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// discoveringModel is pickerModel with DiscoverModels returning result and
// SetMainModel recording each (endpoint, model) pair into *models. discoverCalls
// counts the DiscoverModels calls.
func discoveringModel(choices []ModelChoice, result ModelDiscovery, applied *[]string, models *[][2]string, discoverCalls *int) Model {
	m := pickerModel(choices, applied, nil, nil)
	m.DiscoverModels = func() ModelDiscovery {
		*discoverCalls++
		return result
	}
	m.SetMainModel = func(endpoint, model string) error {
		*models = append(*models, [2]string{endpoint, model})
		return nil
	}
	return m
}

// runDiscovery runs the Cmd /model returned, flattening a batch, and returns the
// ModelDiscoveredMsg it produced. It fails the test when there is none.
func runDiscovery(t *testing.T, cmd tea.Cmd) ModelDiscoveredMsg {
	t.Helper()
	if cmd == nil {
		t.Fatal("/model returned no tea.Cmd; discovery has no way back into Update")
	}
	var walk func(msg tea.Msg) (ModelDiscoveredMsg, bool)
	walk = func(msg tea.Msg) (ModelDiscoveredMsg, bool) {
		switch v := msg.(type) {
		case ModelDiscoveredMsg:
			return v, true
		case tea.BatchMsg:
			for _, c := range v {
				if c == nil {
					continue
				}
				if got, ok := walk(c()); ok {
					return got, true
				}
			}
		}
		return ModelDiscoveredMsg{}, false
	}
	got, ok := walk(cmd())
	if !ok {
		t.Fatal("the /model command produced no ModelDiscoveredMsg")
	}
	return got
}

// TestModelCommandDoesNotBlockOnDiscovery: entry point /model typed into the
// composer. Update opens the picker with the configured choices and returns a
// Cmd; DiscoverModels (the network call) has not run when Update returns, and
// runs only when the Cmd does.
func TestModelCommandDoesNotBlockOnDiscovery(t *testing.T) {
	var applied []string
	var models [][2]string
	calls := 0
	m := discoveringModel(pickChoices, ModelDiscovery{}, &applied, &models, &calls)

	m, cmd := submitSlash(t, m, "/model")

	if calls != 0 {
		t.Fatalf("DiscoverModels ran %d times inside Update, want 0 (it blocks for up to 2 s)", calls)
	}
	if m.modal == nil || m.modal.Kind != ModalPicker || len(m.modal.Picks) != 2 {
		t.Fatalf("picker = %+v, want it open at once with the two configured rows", m.modal)
	}
	runDiscovery(t, cmd)
	if calls != 1 {
		t.Errorf("DiscoverModels ran %d times when the Cmd ran, want 1", calls)
	}
}

// TestModelDiscoveryAddsRowsToTheOpenPicker: entry point ModelDiscoveredMsg
// through Update, after /model. Each discovered row is put straight after the last
// row of its endpoint, carries the discovered marker, and the selection stays on
// the row it was on. A row the picker already holds (the model in use) is not
// added again.
func TestModelDiscoveryAddsRowsToTheOpenPicker(t *testing.T) {
	var applied []string
	var models [][2]string
	calls := 0
	choices := []ModelChoice{
		{Endpoint: "anthropic", Model: "claude-sonnet-5-5"},
		{Endpoint: "local", Model: "loc-model"},
		{Endpoint: "local", Model: "qwen-x", Current: true, Discovered: true},
		{Endpoint: "opencode", Model: "minimax-m3"},
	}
	result := ModelDiscovery{Choices: []ModelChoice{
		{Endpoint: "local", Model: "qwen-x", Current: true, Discovered: true},
		{Endpoint: "local", Model: "qwen-y", Discovered: true},
		{Endpoint: "opencode", Model: "other", Discovered: true},
	}}
	m := discoveringModel(choices, result, &applied, &models, &calls)
	m, cmd := submitSlash(t, m, "/model")
	if m.modal.Sel != 2 {
		t.Fatalf("selection before discovery = %d, want 2 (qwen-x, current)", m.modal.Sel)
	}
	m = drive(m, keyType(tea.KeyUp)) // the user moves while the request runs
	if m.modal.Sel != 1 {
		t.Fatalf("selection after Up = %d, want 1", m.modal.Sel)
	}

	m = drive(m, runDiscovery(t, cmd))

	want := []string{
		"anthropic/claude-sonnet-5-5",
		"local/loc-model",
		"local/qwen-x",
		"local/qwen-y",
		"opencode/minimax-m3",
		"opencode/other",
	}
	if !reflect.DeepEqual(m.modal.Lines, want) {
		t.Errorf("picker lines = %q, want %q", m.modal.Lines, want)
	}
	if m.modal.Sel != 1 {
		t.Errorf("selection = %d, want 1 (still local/loc-model)", m.modal.Sel)
	}
	view := m.View()
	if got := headLine(view, "local/qwen-x"+discoveredMarker+" (current)"); got == "" {
		t.Errorf("current discovered row is not marked (current) in the view:\n%s", view)
	}
	if got := headLine(view, "local/qwen-y"+discoveredMarker); got == "" || strings.Contains(got, "(current)") {
		t.Errorf("other discovered row = %q, want listed with the marker and not current", got)
	}
}

// TestModelDiscoveryNeutralisesServerText: entry points ModelDiscoveredMsg and
// ModelChangedMsg through Update. A model id and a failure reason holding an
// escape sequence, a newline and a tab reach the picker lines, the notices and
// the status bar with no control character, while the id handed to SetMainModel
// on Enter is the one the server sent.
func TestModelDiscoveryNeutralisesServerText(t *testing.T) {
	var applied []string
	var models [][2]string
	calls := 0
	result := ModelDiscovery{
		Choices:  []ModelChoice{{Endpoint: "local", Model: hostileID, Discovered: true}},
		Failures: []ModelDiscoveryFailure{{Endpoint: "re\x1b[31mmote", Reason: "HTTP 500: " + hostileID}},
	}
	choices := []ModelChoice{{Endpoint: "local", Model: "loc-model", Current: true}}
	m := discoveringModel(choices, result, &applied, &models, &calls)
	m, cmd := submitSlash(t, m, "/model")
	m = drive(m, runDiscovery(t, cmd))

	if len(m.modal.Lines) != 2 {
		t.Fatalf("picker lines = %q, want the configured row and one discovered row", m.modal.Lines)
	}
	for _, line := range m.modal.Lines {
		if hasControl(line) {
			t.Errorf("picker line %q holds a control character", line)
		}
	}
	if !strings.Contains(m.modal.Lines[1], "evil") {
		t.Errorf("discovered line %q lost the printable part of the id", m.modal.Lines[1])
	}
	notices := noticeTexts(m)
	if len(notices) != 1 || !strings.HasPrefix(notices[0], "model discovery failed for ") || !strings.Contains(notices[0], "remote") || !strings.Contains(notices[0], "HTTP 500") {
		t.Fatalf("notices = %q, want one failure line naming the endpoint and the reason", notices)
	}
	if hasControl(notices[0]) {
		t.Errorf("failure notice %q holds a control character", notices[0])
	}
	if view := m.View(); strings.Contains(view, "\x1b[2J") {
		t.Errorf("the view carries the server's clear-screen sequence")
	}

	// Enter on the discovered row passes the id on unchanged.
	m = drive(m, keyType(tea.KeyDown), keyType(tea.KeyEnter))
	if want := [][2]string{{"local", hostileID}}; !reflect.DeepEqual(models, want) {
		t.Errorf("SetMainModel calls = %q, want %q", models, want)
	}
	if len(applied) != 0 {
		t.Errorf("SetMainEndpoint was called with %q for a discovered row", applied)
	}

	// The App's ModelChangedMsg carries the id too; the status bar cleans it.
	m = drive(m, ModelChangedMsg{Endpoint: "local", Model: hostileID, ContextWindow: 8000})
	if hasControl(m.status.Model) || !strings.Contains(m.status.Model, "evil") {
		t.Errorf("status model = %q, want the id with no control character", m.status.Model)
	}
}

// TestPickerRowCutKeepsTheDiscoveredMarker: entry point /model typed into the
// composer on a 40-column terminal. A discovered row whose id is too long is cut
// in the label and keeps " (discovered)" whole, and keeps both markers whole when
// it is also the current row. The control is a short discovered row, which is not
// cut and carries its marker. An id cannot push a marker off the row.
func TestPickerRowCutKeepsTheDiscoveredMarker(t *testing.T) {
	var applied []string
	long := strings.Repeat("x", 60)
	choices := []ModelChoice{
		{Endpoint: "local", Model: "loc-model"},
		{Endpoint: "local", Model: "cur" + long, Current: true, Discovered: true},
		{Endpoint: "local", Model: "oth" + long, Discovered: true},
		{Endpoint: "local", Model: "short", Discovered: true},
	}
	m := pickerModel(choices, &applied, nil, nil)
	m = drive(m, tea.WindowSizeMsg{Width: 40, Height: 24})
	m = openedPicker(t, m)
	view := m.View()

	// The modal is narrower than the terminal, so the label's visible part is
	// short; the rows are found by their markers, not by their text.
	if got := headLine(view, discoveredMarker+" (current)"); !strings.Contains(got, m.gly.Trunc+discoveredMarker+" (current)") {
		t.Errorf("current discovered row = %q, want the label cut and both markers whole after %q\n%s", got, m.gly.Trunc, view)
	}
	var marked []string
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, discoveredMarker) && !strings.Contains(line, "(current)") {
			marked = append(marked, line)
		}
	}
	if len(marked) != 2 {
		t.Fatalf("discovered rows that are not current = %q, want two\n%s", marked, view)
	}
	if !strings.Contains(marked[0], m.gly.Trunc+discoveredMarker) {
		t.Errorf("long discovered row = %q, want the label cut and the marker whole", marked[0])
	}
	if !strings.Contains(marked[1], "local/short"+discoveredMarker) || strings.Contains(marked[1], m.gly.Trunc) {
		t.Errorf("control: short discovered row = %q, want it whole with its marker", marked[1])
	}
	if got := headLine(view, "local/loc-model"); got == "" || strings.Contains(got, "(discovered)") {
		t.Errorf("control: configured row = %q, want it listed with no discovered marker", got)
	}
}

// TestModelDiscoverySkipNotice: entry point ModelDiscoveredMsg through Update. An
// endpoint that had ids skipped gets one notice naming it and the count, with the
// reason; the endpoint name is cleaned of control characters; an answer with no
// skip adds none.
func TestModelDiscoverySkipNotice(t *testing.T) {
	var applied []string
	var models [][2]string
	calls := 0
	result := ModelDiscovery{Skipped: []ModelDiscoverySkip{{Endpoint: "local", Count: 3}, {Endpoint: "re\x1b[31mmote", Count: 1}}}
	m := discoveringModel(pickChoices, result, &applied, &models, &calls)
	m, cmd := submitSlash(t, m, "/model")
	m = drive(m, runDiscovery(t, cmd))

	got := noticeTexts(m)
	if len(got) != 2 || got[0] != "skipped 3 model ids from local: too long or containing spaces or control characters" ||
		!strings.HasPrefix(got[1], "skipped 1 model ids from ") || !strings.HasSuffix(got[1], ": "+skippedIDsReason) {
		t.Fatalf("notices = %q, want one skip line per endpoint", got)
	}
	for _, n := range got {
		if hasControl(n) {
			t.Errorf("skip notice %q holds a control character", n)
		}
	}

	m2 := discoveringModel(pickChoices, ModelDiscovery{}, &applied, &models, &calls)
	m2, cmd2 := submitSlash(t, m2, "/model")
	m2 = drive(m2, runDiscovery(t, cmd2))
	if got := noticeTexts(m2); len(got) != 0 {
		t.Errorf("control: an answer with no skip shows notices %q", got)
	}
}

// TestPickerEnterRoutesByRowKind: entry point Enter in the /model picker. A
// configured row calls SetMainEndpoint with its endpoint; a discovered row calls
// SetMainModel with its endpoint and model; with no SetMainModel wired, Enter on
// a discovered row shows noModelSwitchNotice and calls nothing.
func TestPickerEnterRoutesByRowKind(t *testing.T) {
	choices := []ModelChoice{
		{Endpoint: "local", Model: "loc-model", Current: true},
		{Endpoint: "local", Model: "qwen-x", Discovered: true},
	}
	t.Run("configured row", func(t *testing.T) {
		var applied []string
		var models [][2]string
		calls := 0
		m := discoveringModel(choices, ModelDiscovery{}, &applied, &models, &calls)
		m = openedPicker(t, m)
		drive(m, keyType(tea.KeyEnter))
		if !reflect.DeepEqual(applied, []string{"local"}) || len(models) != 0 {
			t.Errorf("SetMainEndpoint %q, SetMainModel %q; want [local] and none", applied, models)
		}
	})
	t.Run("discovered row", func(t *testing.T) {
		var applied []string
		var models [][2]string
		calls := 0
		m := discoveringModel(choices, ModelDiscovery{}, &applied, &models, &calls)
		m = openedPicker(t, m)
		drive(m, keyType(tea.KeyDown), keyType(tea.KeyEnter))
		if want := [][2]string{{"local", "qwen-x"}}; !reflect.DeepEqual(models, want) || len(applied) != 0 {
			t.Errorf("SetMainModel %q, SetMainEndpoint %q; want %q and none", models, applied, want)
		}
	})
	t.Run("discovered row, no route", func(t *testing.T) {
		var applied []string
		var models [][2]string
		calls := 0
		m := discoveringModel(choices, ModelDiscovery{}, &applied, &models, &calls)
		m.SetMainModel = nil
		m = openedPicker(t, m)
		m = drive(m, keyType(tea.KeyDown), keyType(tea.KeyEnter))
		if got := noticeTexts(m); !reflect.DeepEqual(got, []string{noModelSwitchNotice}) || len(applied) != 0 {
			t.Errorf("notices %q, SetMainEndpoint %q; want [%q] and none", got, applied, noModelSwitchNotice)
		}
	})
}

// TestModelDiscoveryIgnoredWhenStale: entry point ModelDiscoveredMsg through
// Update. The answer to an earlier /model is dropped (no rows, no notice); the
// answer to the latest one is applied. After the picker is closed the rows are not
// added, though the failure notice still is.
func TestModelDiscoveryIgnoredWhenStale(t *testing.T) {
	var applied []string
	var models [][2]string
	calls := 0
	result := ModelDiscovery{
		Choices:  []ModelChoice{{Endpoint: "anthropic", Model: "disc", Discovered: true}},
		Failures: []ModelDiscoveryFailure{{Endpoint: "remote", Reason: "down"}},
	}
	m := discoveringModel(pickChoices, result, &applied, &models, &calls)
	m, first := submitSlash(t, m, "/model")
	m = drive(m, keyType(tea.KeyEsc))
	m, second := submitSlash(t, m, "/model")

	m = drive(m, runDiscovery(t, first))
	if len(m.modal.Picks) != 2 || len(noticeTexts(m)) != 0 {
		t.Fatalf("a stale answer changed the picker (%d rows) or showed notices %q", len(m.modal.Picks), noticeTexts(m))
	}

	m = drive(m, keyType(tea.KeyEsc))
	m = drive(m, runDiscovery(t, second))
	if m.modal != nil {
		t.Errorf("a late answer reopened a modal: %+v", m.modal)
	}
	if got := noticeTexts(m); len(got) != 1 || got[0] != "model discovery failed for remote: down" {
		t.Errorf("notices after a late answer = %q, want the one failure line", got)
	}
}

// TestModelDiscoveryNotWired: entry point /model with DiscoverModels nil. The
// picker opens as before and no Cmd is returned.
func TestModelDiscoveryNotWired(t *testing.T) {
	var applied []string
	m := pickerModel(pickChoices, &applied, nil, nil)
	m, cmd := submitSlash(t, m, "/model")
	if m.modal == nil || cmd != nil {
		t.Errorf("modal = %+v, cmd = %v; want an open picker and no Cmd", m.modal, cmd != nil)
	}
}
