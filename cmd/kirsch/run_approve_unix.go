//go:build unix

package main

import (
	"os"
	"syscall"
)

// approveSupported reports whether this build can apply every check of the loader.
// A Unix build can (O_NOFOLLOW, O_NONBLOCK and a link count), so it never refuses.
func approveSupported() error { return nil }

// openApprovalFileOS is this platform's openApprovalFile (run_approve.go): it opens
// the approval file read only, without following a link (O_NOFOLLOW) and without
// blocking (O_NONBLOCK, which returns at once for a pipe and changes nothing for a
// regular file; the caller checks the open handle is a regular file). A final
// component that became a symlink since the Lstat is an error here.
func openApprovalFileOS(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0) // #nosec G304 -- the operator's --approve path, checked with Lstat by the caller
}

// linkCount reports the number of hard links to the file fi describes, and false
// when the platform does not report one.
func linkCount(fi os.FileInfo) (n uint64, known bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return widenUnsigned(st.Nlink), true
}

// widenUnsigned returns v as a uint64. Stat_t.Nlink is a uint64 on linux/amd64 and
// a uint16 on darwin, so a plain uint64(st.Nlink) is a needless conversion for the
// linter on one and required on the other. A conversion of a type parameter is
// neither: the one source line is accepted on every Unix. The set is unsigned, so
// the widening never changes the value.
func widenUnsigned[T ~uint16 | ~uint32 | ~uint64](v T) uint64 {
	return uint64(v)
}
