//go:build unix

package patch

import (
	"syscall"
	"testing"
)

// TestValidateRefusesNamedPipeRenameSource pins that a pure rename whose source is
// a named pipe with no writer is an io_error from Validate, returned promptly, where
// Stage stages the rename. A plain open of that pipe would block for ever, so
// validateWithin fails the test at its limit instead of hanging it. It sits in a
// Unix-only file because syscall.Mkfifo does not exist elsewhere; the directory
// case is in validate_test.go, and the guards left unpinned are listed on it.
func TestValidateRefusesNamedPipeRenameSource(t *testing.T) {
	_, changes := validateFixture(t, nil, pureRenameDiff)
	if err := syscall.Mkfifo(changes[0].OldPath, 0o600); err != nil {
		t.Skipf("cannot make a named pipe here: %v", err)
	}
	requireNonRegularSourceRefused(t, changes)
}
