//go:build !unix

package hook

import (
	"errors"
	"os/exec"
)

// errUnsupported is why Run refuses on an OS without process groups. Windows is
// out of scope for hooks (milestone 8.5, "Not in this milestone"); the design
// names no behaviour for it, so the stricter choice is taken: refuse, rather
// than run a hook whose descendants a timeout could not kill.
var errUnsupported = errors.New("hook: hooks are not supported on this operating system (no process groups)")

// configureGroup refuses to run a hook on this OS.
func configureGroup(*exec.Cmd) error {
	return errUnsupported
}

// killGroup is never reached, because configureGroup refuses first.
func killGroup(*exec.Cmd) error {
	return errUnsupported
}
