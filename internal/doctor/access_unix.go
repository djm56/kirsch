//go:build unix

package doctor

import (
	"io/fs"
	"syscall"
)

// accessROK, accessWOK and accessXOK are the access(2) mode bits for read,
// write and search permission. syscall does not export them under these names;
// the values are the same on every Unix.
const (
	accessROK = 0x4
	accessWOK = 0x2
	accessXOK = 0x1
)

// writableDir reports whether the calling user may create entries in dir, using
// access(2) with W_OK|X_OK. That is a permission query: it writes nothing, so
// doctor leaves no temporary file behind. checked is always true on Unix.
// access(2) checks against the real user and group IDs.
func writableDir(dir string) (writable, checked bool) {
	return syscall.Access(dir, accessWOK|accessXOK) == nil, true
}

// writableFile reports whether the calling user may open path for writing, using
// access(2) with W_OK. Like writableDir it writes nothing. checked is always
// true on Unix.
func writableFile(path string) (writable, checked bool) {
	return syscall.Access(path, accessWOK) == nil, true
}

// readableFile reports whether the calling user may open path for reading,
// using access(2) with R_OK. Like writableDir it writes nothing. checked is
// always true on Unix.
func readableFile(path string) (readable, checked bool) {
	return syscall.Access(path, accessROK) == nil, true
}

// executableFile reports whether the calling user may execute the file at path,
// whose Stat result is info, using access(2) with X_OK, so a file that has an
// execute bit for some other user does not count. It is the question os/exec's
// findExecutable (lp_unix.go) asks, which calls eaccess(2); access(2) differs only
// in using the real IDs, and kirsch does not run setuid. Like findExecutable it
// falls back to "any execute bit is set" when access(2) answers ENOSYS (not
// implemented) or EPERM (a seccomp filter in a container). It writes nothing.
func executableFile(path string, info fs.FileInfo) bool {
	err := syscall.Access(path, accessXOK)
	if err == syscall.ENOSYS || err == syscall.EPERM {
		return info.Mode()&0o111 != 0
	}
	return err == nil
}
