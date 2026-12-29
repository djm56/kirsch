package config

import (
	"testing"

	"github.com/djm56/kirsch/internal/policy"
)

// TestPolicyFileMaxLinesRangeMatchesConfig ties the range and the default of
// patches.max_lines in the approval file (internal/policy/file.go) to those of
// policy.patch_auto_max_lines (patch.go). The file has no wider range than the
// interactive key, and the two cannot drift apart unnoticed.
func TestPolicyFileMaxLinesRangeMatchesConfig(t *testing.T) {
	if patchMaxLines.min != policy.FileMaxLinesMin || patchMaxLines.max != policy.FileMaxLinesMax {
		t.Errorf("patch_auto_max_lines range is %d to %d, the approval file's is %d to %d",
			patchMaxLines.min, patchMaxLines.max, policy.FileMaxLinesMin, policy.FileMaxLinesMax)
	}
	if patchMaxLines.def != policy.DefaultPatchAutoMaxLines {
		t.Errorf("patch_auto_max_lines default is %d, the approval file's is %d",
			patchMaxLines.def, policy.DefaultPatchAutoMaxLines)
	}
}
