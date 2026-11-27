package tui

import (
	"strings"
	"testing"
)

// TestStatusCommandRendersProjectPolicy: entry point Model.runSlash("status").
// The project policy part is drawn as the app worded it, for each wording the
// app produces, and is left out when the field is empty. The endpoint segment
// is the control that the line itself was rendered.
func TestStatusCommandRendersProjectPolicy(t *testing.T) {
	for _, tc := range []struct {
		name string
		part string
		want string // "" means the part must be absent
	}{
		{"trusted", "project policy trusted (3 entries)", "project policy trusted (3 entries)"},
		{"not trusted", "project policy not trusted", "project policy not trusted"},
		{"none", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(Options{Version: "0.1.0", Caps: Caps{Colour: false, Unicode: true}, Status: Status{Model: "claude-sonnet-5-5"}})
			part := tc.part
			m.StatusInfo = func() StatusInfoMsg {
				return StatusInfoMsg{Endpoint: "anthropic", ProjectPolicy: part, CompactionPercent: -1}
			}
			out, _ := m.runSlash("status", "", Layout{TermW: 160, ContentW: 156, Pad: 2, H: 30, ShowTranscript: true, TranscriptH: 20})
			text := flatten(strings.Join(out.(Model).plainLines, "\n"))
			if !strings.Contains(text, "endpoint anthropic") {
				t.Fatalf("/status output lacks the endpoint segment, so nothing below proves anything:\n%s", text)
			}
			if tc.want != "" && !strings.Contains(text, tc.want) {
				t.Errorf("/status output lacks %q:\n%s", tc.want, text)
			}
			if tc.want == "" && strings.Contains(text, "project policy") {
				t.Errorf("/status output has a project policy part for an empty field:\n%s", text)
			}
		})
	}
}
