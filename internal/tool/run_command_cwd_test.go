package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/policy"
)

// cwdRecorder is a CommandPolicy that records the cwd it is asked about and
// allows the command. ForCommand records "<none>" so a call that skips
// ForCommandIn shows in the result.
type cwdRecorder struct{ cwds []string }

func (r *cwdRecorder) ForCommand(argv []string) (policy.Decision, string) {
	r.cwds = append(r.cwds, "<none>")
	return policy.DecisionAllow, "recorded"
}

func (r *cwdRecorder) ForCommandIn(cwd string, argv []string) (policy.Decision, string) {
	r.cwds = append(r.cwds, cwd)
	return policy.DecisionAllow, "recorded"
}

// TestRunCommandAsksPolicyWithItsCwd: run_command hands the policy the folder the
// command will run in, workspace-relative and cleaned, so the path check reads
// relative words from there (m6-d18 W2). No cwd means the root, ".".
func TestRunCommandAsksPolicyWithItsCwd(t *testing.T) {
	ws := newTestWorkspace(t)
	if err := os.MkdirAll(filepath.Join(ws.Root, "sub", "deeper"), 0o755); err != nil {
		t.Fatal(err)
	}
	conf := config.Defaults()

	for _, tc := range []struct{ cwd, want string }{
		{"", "."},
		{".", "."},
		{"sub", "sub"},
		{"./sub//deeper/", "sub/deeper"},
	} {
		rec := &cwdRecorder{}
		rc := &RunCommand{WS: ws, Config: &conf, Policy: rec, Approver: newFakeApprover(policy.DecisionAllow)}
		raw, _ := json.Marshal(runCommandInput{Argv: []string{"true"}, Cwd: tc.cwd})
		rc.Invoke(context.Background(), raw)
		if len(rec.cwds) != 1 || rec.cwds[0] != tc.want {
			t.Errorf("cwd %q: policy was asked with %q, want exactly [%q]", tc.cwd, rec.cwds, tc.want)
		}
	}
}
