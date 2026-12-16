package tui

import (
	"reflect"
	"strings"
	"testing"
)

// TestApprovalCardHasNoAlwaysKey: the approval card offers y, a (this session),
// n and d, and nothing that approves for good. Permanent approvals stay
// hand-edited in config.toml (plan amendment 115 (5), ADR 0006). The help
// overlay's approval group is the table the keys are documented from, so a key
// added to the card without a row, or a row naming "always", fails here.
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
