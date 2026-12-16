package main

import (
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/tui"
)

// TestWithUILimitsCarriesTheUILimits checks that ui.paste_warn_kib (converted to
// bytes) and ui.preview_lines reach the tui.Options that run builds the TUI from,
// and that the other fields of the options are kept.
func TestWithUILimitsCarriesTheUILimits(t *testing.T) {
	o := withUILimits(tui.Options{Version: "v"}, config.UIConfig{RenderMarkdown: true, PasteWarnKiB: 3, PreviewLines: 7})
	if o.PasteWarnBytes != 3*1024 {
		t.Errorf("PasteWarnBytes = %d, want %d", o.PasteWarnBytes, 3*1024)
	}
	if o.PreviewLines != 7 {
		t.Errorf("PreviewLines = %d, want 7", o.PreviewLines)
	}
	if !o.RenderMarkdown {
		t.Errorf("RenderMarkdown = false, want true")
	}
	if o.Version != "v" {
		t.Errorf("Version = %q, want it kept", o.Version)
	}
}
