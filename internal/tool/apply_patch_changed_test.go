package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/policy"
)

// editingApprover approves, after running edit: the user changing a file while
// the approval card is open.
type editingApprover struct{ edit func() }

func (e editingApprover) Request(context.Context, ApprovalRequest) policy.Decision {
	e.edit()
	return policy.DecisionAllow
}

func (editingApprover) Resolve(int64, policy.Decision) {}

func (editingApprover) Refused(string, string) {}

// TestApplyPatchRefusesFileEditedDuringApproval: entry point ApplyPatch.Invoke.
// A file the user edits while the approval card is open is not overwritten by
// the approved patch: the result is a failure that names the file and says it
// changed since the patch was prepared, the edit stays, and no temp file is
// left. The control is the same patch with no edit, which applies.
func TestApplyPatchRefusesFileEditedDuringApproval(t *testing.T) {
	const diff = "--- a/file.txt\n+++ b/file.txt\n@@ -1,3 +1,3 @@\n line1\n-line2\n+new line2\n line3\n"
	raw, _ := json.Marshal(applyPatchInput{Diff: diff})

	ws := newTestWorkspace(t)
	testFile := filepath.Join(ws.Root, "file.txt")
	if err := os.WriteFile(testFile, []byte("line1\nline2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const userEdit = "line1\nline2\nline3\nthe user's line\n"
	before := countFilesInDir(t, ws.Root)
	approver := editingApprover{edit: func() {
		if err := os.WriteFile(testFile, []byte(userEdit), 0o644); err != nil {
			t.Error(err)
		}
	}}

	result := (&ApplyPatch{WS: ws, Approver: approver}).Invoke(context.Background(), raw)
	if result.OK || result.Error == nil || result.Error.Kind != KindPatchConflict {
		t.Fatalf("result = %+v, want a %s failure", result, KindPatchConflict)
	}
	if !strings.Contains(result.Error.Message, "file.txt") ||
		!strings.Contains(result.Error.Message, "changed since the patch was prepared") ||
		!strings.Contains(result.Error.Message, "nothing was applied") {
		t.Errorf("message %q must name the file and say it changed and nothing was applied", result.Error.Message)
	}
	if got, _ := os.ReadFile(testFile); string(got) != userEdit {
		t.Errorf("file.txt = %q, want the user's edit kept", got)
	}
	if after := countFilesInDir(t, ws.Root); after != before {
		t.Errorf("files in the workspace: %d before, %d after; a temp file was left", before, after)
	}

	// Control: with no edit during approval the same patch applies.
	if err := os.WriteFile(testFile, []byte("line1\nline2\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := (&ApplyPatch{WS: ws, Approver: newFakeApprover(policy.DecisionAllow)}).Invoke(context.Background(), raw); !res.OK {
		t.Fatalf("control: %+v", res)
	}
	if got, _ := os.ReadFile(testFile); string(got) != "line1\nnew line2\nline3\n" {
		t.Errorf("control: file.txt = %q, want the patch applied", got)
	}
}
