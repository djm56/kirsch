//go:build !unix

package hook

import (
	"context"
	"testing"
	"time"
)

// TestRunRefusesOnOtherOS pins the stricter choice for an OS without process
// groups: Run refuses with FailStart and the reason, and starts nothing. It only
// builds off unix, so on the usual unix machine it is checked for compiling with
// `GOOS=windows go vet ./internal/hook/`.
func TestRunRefusesOnOtherOS(t *testing.T) {
	res := Run(context.Background(), Spec{
		Argv: []string{"hook"}, Dir: t.TempDir(), Timeout: time.Second,
	}, Input{})

	if res.Failure != FailStart || res.ExitCode != -1 || res.Err != errUnsupported {
		t.Fatalf("run = %+v, want FailStart with errUnsupported", res)
	}
}
