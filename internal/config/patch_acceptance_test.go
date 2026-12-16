package config

import (
	"strings"
	"testing"
)

// The operator-acceptance tests of milestone 6 for m6-d19 (plan/milestones/
// milestone-6.md, the unchecked boxes under m6-d19). Their names state the
// criterion; the criterion that needs a running App (the first box) is in
// internal/app/patch_level_test.go, as TestM6D19AcceptanceEditsAskAndAllRefusals.

// TestM6D19AcceptanceGlobalAllAppliesProjectAllWaitsForTrust is the second box:
// a global file with patch_approval = "all" applies at start; a project file with
// "all" is ignored until trusted, with a warning naming the key; with "ask" it
// applies at once. Entry points are Load and ResolveLimits, the two calls
// cmd/kirsch makes.
func TestM6D19AcceptanceGlobalAllAppliesProjectAllWaitsForTrust(t *testing.T) {
	// A global "all", read at start.
	cfg, warns, resolve := loadLayers(t, "[policy]\npatch_approval = \"all\"\n", "")
	if w := resolve(false); len(w) != 0 || len(warns) != 0 || cfg.Policy.PatchApproval != "all" {
		t.Errorf("global all: level %q, load warnings %v, resolve warnings %v", cfg.Policy.PatchApproval, warns, w)
	}

	// A project "all" over the built-in ask: untrusted it is ignored with a warning
	// that names the key; trusted it applies.
	cfg, _, resolve = loadLayers(t, "", "[policy]\npatch_approval = \"all\"\n")
	w := resolve(false)
	if cfg.Policy.PatchApproval != "ask" {
		t.Errorf("project all, untrusted: level %q, want ask", cfg.Policy.PatchApproval)
	}
	if len(w) != 1 || w[0].Key != "policy.patch_approval" || !strings.Contains(w[0].String(), "policy.patch_approval") {
		t.Errorf("project all, untrusted: warnings %v, want one naming policy.patch_approval", w)
	}
	if w := resolve(true); cfg.Policy.PatchApproval != "all" || len(w) != 0 {
		t.Errorf("project all, trusted: level %q, warnings %v", cfg.Policy.PatchApproval, w)
	}

	// A project "ask" over a global "all" applies at once, untrusted, with no warning.
	cfg, _, resolve = loadLayers(t, "[policy]\npatch_approval = \"all\"\n", "[policy]\npatch_approval = \"ask\"\n")
	if w := resolve(false); cfg.Policy.PatchApproval != "ask" || len(w) != 0 {
		t.Errorf("project ask, untrusted: level %q, warnings %v, want ask and none", cfg.Policy.PatchApproval, w)
	}
}

// TestM6D19AcceptanceOldKeyActsAsAskAndWarns is the third box:
// require_approval_for_patches = true or false acts as ask and prints a warning
// naming policy.patch_approval. Entry point Load with a global file. The box says
// "true or false" and warns for both; amendment 115 (6) and the operator's answer
// to Q1 (2026-12-16) attach the warning to false only, because true is the value
// that behaves as ask already and nothing changes for it. The test pins that
// reading: true is ask with no warning, false is ask with the warning. The
// difference from the box's wording is recorded in amendment 119.
func TestM6D19AcceptanceOldKeyActsAsAskAndWarns(t *testing.T) {
	for _, tc := range []struct {
		value string
		warns bool
	}{{"true", false}, {"false", true}} {
		cfg, warns, resolve := loadLayers(t, "[policy]\nrequire_approval_for_patches = "+tc.value+"\n", "")
		resolve(false)
		if cfg.Policy.PatchApproval != "ask" {
			t.Errorf("require_approval_for_patches = %s: level %q, want ask", tc.value, cfg.Policy.PatchApproval)
		}
		pw := patchWarns(warns)
		if tc.warns != (len(pw) == 1) {
			t.Errorf("require_approval_for_patches = %s: warnings %v, want warning %v", tc.value, warns, tc.warns)
			continue
		}
		if tc.warns && !strings.Contains(pw[0].String(), "policy.patch_approval") {
			t.Errorf("require_approval_for_patches = %s: warning %q does not name policy.patch_approval", tc.value, pw[0].String())
		}
	}
}
