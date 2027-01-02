//go:build !unix

package session

import (
	"os"
	"syscall"
)

// exportOpenFlags are the flags of the one open of a session file for export
// (openRegular) where there is no O_NOFOLLOW: read only and O_NONBLOCK. The
// Lstat before the open and the SameFile check after it are the guard against a
// swapped link on these platforms.
const exportOpenFlags = os.O_RDONLY | syscall.O_NONBLOCK
