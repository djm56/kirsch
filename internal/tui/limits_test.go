package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestPreviewLinesOptionChangesThePreview builds a Model with Options.PreviewLines
// 3 (config key ui.preview_lines) and shows a 25-line tool result. The card
// previews three lines and its marker says "3 of 25". A Model built without the
// option keeps 10, which TestToolCardMarkerFormat pins.
func TestPreviewLinesOptionChangesThePreview(t *testing.T) {
	lines := make([]string, 25)
	for i := range lines {
		lines[i] = "line " + itoa(i+1)
	}
	m := New(Options{Version: "0.1.0", Caps: Caps{Colour: false, Unicode: true}, PreviewLines: 3})
	m = drive(m,
		tea.WindowSizeMsg{Width: 80, Height: 30},
		ToolStartedMsg{ID: 6, Name: "test_tool", Target: "test"},
		ToolCompletedMsg{ID: 6, Name: "test_tool", Target: "test", OK: true, Content: strings.Join(lines, "\n")},
	)
	view := m.View()
	if !strings.Contains(view, "‹3 of 25 lines — d full output · Enter collapse›") {
		t.Errorf("marker should say 3 of 25; view:\n%s", view)
	}
	if !strings.Contains(view, "line 3") || strings.Contains(view, "line 4 ") || strings.Contains(view, "line 4\n") {
		t.Errorf("preview should show exactly three lines; view:\n%s", view)
	}
}

// TestPasteWarnBytesOptionChangesThePrompt builds a Model with
// Options.PasteWarnBytes 1024 (ui.paste_warn_kib 1). A 2 KB paste, which the
// default 8 KB threshold lets through, raises the confirm prompt; the default
// Model inserts it straight away.
func TestPasteWarnBytesOptionChangesThePrompt(t *testing.T) {
	payload := strings.Repeat("  abcdef\n", 2048/9+1) // a little over 2 KB
	caps := Caps{Colour: false, Unicode: true}

	low := NewWithFixture(Options{Version: fixtureVersion, Caps: caps, PasteWarnBytes: 1024})
	low = drive(low, tea.WindowSizeMsg{Width: 80, Height: 24}, key('y'), pasteMsg(payload))
	if low.mode() != ModeConfirm {
		t.Fatalf("configured 1 KB: mode after a 2 KB paste = %v, want Confirm", low.mode())
	}

	def := NewWithFixture(Options{Version: fixtureVersion, Caps: caps})
	def = drive(def, tea.WindowSizeMsg{Width: 80, Height: 24}, key('y'), pasteMsg(payload))
	if def.mode() != ModeComposing || def.comp.Value() != payload {
		t.Fatalf("default: mode after a 2 KB paste = %v, want Composing with the text inserted", def.mode())
	}
}
