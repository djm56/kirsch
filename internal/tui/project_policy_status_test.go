package tui

import (
	"strings"
	"testing"
)

// TestStatusCommandRendersProjectTrust: entry point Model.runSlash("status").
// The project files trust part is drawn as the app worded it, for each wording the
// app produces, and is left out when the field is empty. The endpoint segment
// is the control that the line itself was rendered.
func TestStatusCommandRendersProjectTrust(t *testing.T) {
	for _, tc := range []struct {
		name string
		part string
		want string // "" means the part must be absent
	}{
		{"trusted", "project files trusted (3 files)", "project files trusted (3 files)"},
		{"not trusted", "project files not trusted", "project files not trusted"},
		{"none", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(Options{Version: "0.1.0", Caps: Caps{Colour: false, Unicode: true}, Status: Status{Model: "claude-sonnet-5-5"}})
			part := tc.part
			m.StatusInfo = func() StatusInfoMsg {
				return StatusInfoMsg{Endpoint: "anthropic", ProjectTrust: part, CompactionPercent: -1}
			}
			out, _ := m.runSlash("status", "", Layout{TermW: 160, ContentW: 156, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
			text := flatten(strings.Join(out.(Model).plainLines, "\n"))
			if !strings.Contains(text, "endpoint anthropic") {
				t.Fatalf("/status output lacks the endpoint segment, so nothing below proves anything:\n%s", text)
			}
			if tc.want != "" && !strings.Contains(text, tc.want) {
				t.Errorf("/status output lacks %q:\n%s", tc.want, text)
			}
			if tc.want == "" && strings.Contains(text, "project files") {
				t.Errorf("/status output has a project files part for an empty field:\n%s", text)
			}
		})
	}
}
