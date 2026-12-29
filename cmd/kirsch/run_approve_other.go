//go:build !unix

package main

import "os"

// openApprovalFile opens the approval file read only. This platform has no
// O_NOFOLLOW, so a link put in place after the caller's Lstat is caught by the
// caller's comparison of the open handle with the Lstat result (os.SameFile), not
// by the open itself.
func openApprovalFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY, 0) // #nosec G304 -- the operator's --approve path, checked with Lstat by the caller
}

// linkCount cannot read a link count on this platform; known is false, and the
// caller does not apply the hard-link rule.
func linkCount(os.FileInfo) (n uint64, known bool) { return 0, false }
