//go:build unix

package hook

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// configureGroup makes the hook the leader of its own process group, so a kill
// reaches every descendant that stayed in the group. It cannot fail on a unix
// OS; the error return is shared with the other-OS file.
func configureGroup(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

// killGroup sends SIGKILL to the hook's process group (D6, H14: no
// terminate-first grace). It is the cmd.Cancel function. os/exec normally calls
// it while the leader is still unreaped, but does not promise that: if the
// context ends just as the leader is reaped, Cancel can run a moment after it.
// The window is tiny, and the group id stays reserved while any member of the
// group is alive, so a kill then either reaches a survivor of our own group or
// finds nothing. A group that is already gone is os.ErrProcessDone, which Wait
// ignores.
func killGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return os.ErrProcessDone
	}
	// A negative pid signals the whole group; Setpgid made the group id the pid.
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}
