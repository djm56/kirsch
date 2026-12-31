//go:build unix

package session

import (
	"os"
	"syscall"
)

// exportOpenFlags are the flags of the one open of a session file for export
// (openRegular): read only; O_NONBLOCK, so a FIFO swapped in after the Lstat
// cannot block the open; and O_NOFOLLOW, so a symlink swapped in after the Lstat
// is refused by the open itself, whatever it points at (design 1.4).
const exportOpenFlags = os.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW
