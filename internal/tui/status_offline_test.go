package tui

import (
	"strings"
	"testing"
)

// offlineStatusModel is statusEndpointModel with offline mode on and, when ascii
// is true, Caps that select the ASCII glyph set.
func offlineStatusModel(ascii, offline bool) Model {
	m := New(Options{
		Version: fixtureVersion,
		Caps:    Caps{Colour: false, Unicode: !ascii},
		Status:  Status{Endpoint: "anthropic", Model: "claude-sonnet-5-5", Offline: offline},
	})
	return m
}

// TestStatusBarShowsOffline: entry point Model.statusRow. With Status.Offline set
// the bar reads "offline" after the model, joined by the glyph set's bullet, in
// UTF-8 and in ASCII; with it unset the word is absent (the control, and the
// regression check that the bar is unchanged when offline mode is off). It also
// comes after the agent and the patches when those are set.
func TestStatusBarShowsOffline(t *testing.T) {
	lay := Layout{TermW: 120, ContentW: 116, Pad: 2}
	for _, tc := range []struct {
		name  string
		ascii bool
	}{{"utf-8", false}, {"ascii", true}} {
		t.Run(tc.name, func(t *testing.T) {
			on := offlineStatusModel(tc.ascii, true)
			dot := " " + on.gly.Bullet + " "
			if tc.ascii && on.gly.Bullet == "·" {
				t.Fatal("test setup: ASCII mode still uses the UTF-8 bullet")
			}
			label := "anthropic/claude-sonnet-5-5"

			if got, want := on.statusRow(lay), label+dot+"offline"+dot+"idle"; got != want {
				t.Errorf("row = %q, want %q", got, want)
			}
			off := offlineStatusModel(tc.ascii, false)
			if got := off.statusRow(lay); strings.Contains(got, "offline") || got != label+dot+"idle" {
				t.Errorf("offline off: row = %q, want %q", got, label+dot+"idle")
			}

			on.status.Agent = "review"
			on.status.Patches = "all"
			want := label + dot + "agent review" + dot + "patches all" + dot + "offline" + dot + "idle"
			if got := on.statusRow(lay); got != want {
				t.Errorf("with agent and patches: row = %q, want %q", got, want)
			}
		})
	}
}

// TestStatusBarOfflineIsNeverDropped: entry point Model.statusRow. The word is a
// persistent condition: at every ContentW from wide down to 1 the row holds
// "offline", so it is never dropped before the model is. Where the model has
// already narrowed to the family, or to the bare spinner, the word is still there.
// Checked idle and awaiting an approval (which draws the spinner), with an agent,
// patches, grants and session tokens set so every rung of the ladder is reached,
// in UTF-8 and ASCII.
func TestStatusBarOfflineIsNeverDropped(t *testing.T) {
	for _, ascii := range []bool{false, true} {
		for _, approval := range []bool{false, true} {
			m := offlineStatusModel(ascii, true)
			m.status.Agent = "review"
			m.status.Patches = "all"
			m.status.SessionTokensIn, m.status.SessionTokensOut = 1000, 200
			m.GetGrantCount = func() int { return 12 }
			if approval {
				m.pendingApproval = 1
			}
			sawFamily, sawSpinner := false, false
			for w := 200; w >= 1; w-- {
				row := m.statusRow(Layout{TermW: w + 4, ContentW: w, Pad: 2, ShowTokens: true})
				if !strings.Contains(row, "offline") {
					t.Fatalf("ascii=%v approval=%v ContentW %d: row %q has no offline", ascii, approval, w, row)
				}
				if !strings.Contains(row, "anthropic/") && strings.Contains(row, m.status.Family) {
					sawFamily = true
				}
				if approval && !strings.Contains(row, m.status.Family) {
					sawSpinner = true
				}
			}
			if !sawFamily {
				t.Errorf("ascii=%v approval=%v: setup never reached the family-only rung", ascii, approval)
			}
			if approval && !sawSpinner {
				t.Errorf("ascii=%v approval=%v: setup never reached the bare-spinner rung", ascii, approval)
			}
		}
	}
}

// TestStatusBarOfflineNarrowRungs: entry point Model.statusRow at the exact width
// of the two narrowest rungs. The family-only rung is "family · offline · idle";
// awaiting an approval the last rung is the spinner and the word, with no verb.
func TestStatusBarOfflineNarrowRungs(t *testing.T) {
	m := offlineStatusModel(false, true)
	dot := " " + m.gly.Bullet + " "
	family := m.status.Family

	famRow := family + dot + "offline" + dot + "idle"
	if got := m.statusRow(Layout{TermW: 60, ContentW: cellWidth(famRow), Pad: 2}); got != famRow {
		t.Errorf("family rung = %q, want %q", got, famRow)
	}

	m.pendingApproval = 1
	spinner := m.gly.Spinner[m.frame%len(m.gly.Spinner)]
	bare := spinner + dot + "offline"
	if got := m.statusRow(Layout{TermW: 60, ContentW: cellWidth(bare), Pad: 2}); got != bare {
		t.Errorf("bare-spinner rung = %q, want %q", got, bare)
	}
}

// TestStatusBarOfflineWithWarning: entry point Model.statusRow. A warning on the
// right and the word on the left both show; the word does not displace the
// warning.
func TestStatusBarOfflineWithWarning(t *testing.T) {
	m := offlineStatusModel(false, true)
	m.status.Warnings = []string{"disk nearly full"}
	row := m.statusRow(Layout{TermW: 120, ContentW: 116, Pad: 2})
	for _, want := range []string{"offline", "disk nearly full"} {
		if !strings.Contains(row, want) {
			t.Errorf("row %q lacks %q", row, want)
		}
	}
}
