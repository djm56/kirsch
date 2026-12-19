package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestApprovalCardHasNoAlwaysKey: the approval card offers y, a (this session),
// n and d, and nothing that approves for good. Permanent approvals stay
// hand-edited in config.toml (plan amendment 115 (5), ADR 0006). The help
// overlay's approval group is the table the keys are documented from, so a row
// naming "always", or one that is not exactly y, a, n, d, fails here.
// TestApprovalCardKeysResolveOnlyYAN checks the key handling itself.
func TestApprovalCardHasNoAlwaysKey(t *testing.T) {
	var keys []string
	for _, g := range bindingGroups {
		if g.Mode != "approval" {
			continue
		}
		for _, b := range g.Bindings {
			keys = append(keys, b.Key)
			text := strings.ToLower(b.Desc)
			for _, bad := range []string{"always", "forever", "permanent", "persist", "config"} {
				if strings.Contains(text, bad) {
					t.Errorf("approval binding %q says %q", b.Key, b.Desc)
				}
			}
		}
	}
	if want := []string{"y", "a", "n", "d"}; !reflect.DeepEqual(keys, want) {
		t.Errorf("approval keys = %q, want exactly %q", keys, want)
	}
}

// TestApprovalCardKeysResolveOnlyYAN drives the approval card's key handling: on
// a fresh model holding an armed card that offers a session grant, every
// printable ASCII key other than y, a and n leaves the approval unresolved and
// never calls the resolve callback, so a key added to keyApproval that approves
// anything (an "always" key, say) fails here whether or not the help table lists
// it. The special keys (Enter, arrows, Tab and the rest) resolve nothing either,
// and Esc and Ctrl+C never approve. y, a and n resolve it as Approved,
// ApprovedSession and Rejected.
func TestApprovalCardKeysResolveOnlyYAN(t *testing.T) {
	type resolved struct {
		id      int64
		outcome ApprovalOutcome
	}
	// armed returns a model with one pending approval card and the calls the card's
	// resolve callback receives.
	armed := func() (Model, *[]resolved) {
		m := New(Options{})
		var calls []resolved
		m.ResolveApproval = func(id int64, o ApprovalOutcome) { calls = append(calls, resolved{id, o}) }
		updated, _ := m.Update(ApprovalRequestedMsg{
			ID:                   7,
			Description:          "run a command",
			Kind:                 "command",
			CanApproveForSession: true,
			Subject:              "go test",
			GrantScope:           "go test ./...",
			Argv:                 []string{"go", "test", "./..."},
		})
		return updated.(Model), &calls
	}
	press := func(m Model, r rune) Model {
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		return updated.(Model)
	}

	for r := rune(0x20); r <= 0x7e; r++ {
		if r == 'y' || r == 'a' || r == 'n' {
			continue
		}
		m, calls := armed()
		press(m, r)
		if len(*calls) != 0 {
			t.Errorf("key %q resolved the approval: %+v", r, *calls)
		}
	}

	// Enter and the other special keys carry no rune, so the loop above never sent
	// them. None of them approves: Enter, Space, Tab, Backspace, Delete and the
	// arrows and paging keys resolve nothing, and Esc and Ctrl+C cancel the turn
	// (Cancelled), which is not an approval.
	pressType := func(m Model, kt tea.KeyType) Model {
		updated, _ := m.Update(tea.KeyMsg{Type: kt})
		return updated.(Model)
	}
	for _, kt := range []tea.KeyType{
		tea.KeyEnter, tea.KeySpace, tea.KeyTab, tea.KeyShiftTab, tea.KeyBackspace, tea.KeyDelete,
		tea.KeyUp, tea.KeyDown, tea.KeyLeft, tea.KeyRight, tea.KeyShiftUp, tea.KeyShiftDown,
		tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd, tea.KeyInsert,
		tea.KeyCtrlA, tea.KeyCtrlD, tea.KeyCtrlJ, tea.KeyCtrlM, tea.KeyCtrlY, tea.KeyF1,
	} {
		m, calls := armed()
		pressType(m, kt)
		if len(*calls) != 0 {
			t.Errorf("key %v resolved the approval: %+v", kt, *calls)
		}
	}
	for _, kt := range []tea.KeyType{tea.KeyEsc, tea.KeyCtrlC} {
		m, calls := armed()
		pressType(m, kt)
		for _, c := range *calls {
			if c.outcome == Approved || c.outcome == ApprovedSession {
				t.Errorf("key %v approved the approval: %+v", kt, c)
			}
		}
	}

	for r, want := range map[rune]ApprovalOutcome{'y': Approved, 'a': ApprovedSession, 'n': Rejected} {
		m, calls := armed()
		press(m, r)
		if len(*calls) != 1 || (*calls)[0] != (resolved{7, want}) {
			t.Errorf("key %q gave %+v, want one call resolving 7 as %v", r, *calls, want)
		}
	}
}
