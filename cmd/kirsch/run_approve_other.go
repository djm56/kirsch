//go:build !unix

package main

import (
	"errors"
	"os"
)

// approveSupported refuses --approve on this platform. The loader's checks lean on
// O_NOFOLLOW (no link followed at the open), O_NONBLOCK (a pipe cannot hang the
// open) and a hard-link count, and none of the three is available here; os.SameFile
// alone does not give them back. The restrictive choice is to refuse the flag, with
// exit 1 before any model call, and not to read the file with weaker checks.
func approveSupported() error {
	return errors.New("--approve is not supported on this platform: the checks that keep a repository from approving its own commands need a Unix system")
}

// openApprovalFileOS is this platform's openApprovalFile (run_approve.go): it opens
// the approval file read only. It is never reached in practice, since
// approveSupported refuses first; it exists so the package builds.
func openApprovalFileOS(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY, 0) // #nosec G304 -- unreachable: approveSupported refuses every file on this platform
}

// linkCount cannot read a link count on this platform; known is false.
func linkCount(os.FileInfo) (n uint64, known bool) { return 0, false }
