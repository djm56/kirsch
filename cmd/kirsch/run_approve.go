package main

// The loader of the approval policy file of `kirsch run --approve <path>` (m8-d3,
// design section 5, plan/milestones/m8-d3-policy-file-design.md). internal/policy
// parses the bytes and decides requests; this file is the one place that reads the
// file from disk, and it reads it once.
//
// The rule it enforces is that a repository the run is pointed at must not be able
// to approve its own commands. The file is therefore refused when it lies inside
// the workspace, inside any folder that holds a repository marker (a checkout of
// any system on repositoryMarkers, the main checkout of a linked worktree
// included) or inside any folder named .kirsch, which holds content the repository
// supplies. Everything that can go wrong errs toward refusing: a stat error on the
// way refuses the file. startRun is the only caller (TestLoaderHasOneCaller), and
// the TUI never reaches this code.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/djm56/kirsch/internal/pathkey"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/workspace"
)

// repositoryMarkers are the names whose presence in a folder marks it as the top
// of a repository checkout: .git (a folder, or the pointer file of a linked git
// worktree), Mercurial's .hg, Subversion's .svn, Fossil's .fslckout and _FOSSIL_,
// Bazaar's .bzr, Pijul's .pijul, Sapling's .sl and Jujutsu's .jj. The names are
// taken from each tool's documentation and were not run. A marker is tested by
// Lstat and is never opened, read or parsed, and no version-control command is
// run: git would read the repository's own configuration, which can name programs
// to run, and a pointer file is text the repository controls.
var repositoryMarkers = []string{".git", ".hg", ".svn", ".fslckout", "_FOSSIL_", ".bzr", ".pijul", ".sl", ".jj"}

// projectStateFolder is the name of the folder that holds content a repository
// supplies (project config, commands and agents, worktrees). A file under a folder
// of this name, wherever it sits, is refused.
const projectStateFolder = ".kirsch"

// approvalFile is a loaded approval policy file.
type approvalFile struct {
	// File is the parsed file, held in memory from the one read.
	File *policy.File
	// Path is the absolute path the file was read from, as the operator gave it
	// once made absolute. It is written to standard error only.
	Path string
	// SHA256 is the hex digest of the bytes that were parsed, so a harness log
	// records what governed the run.
	SHA256 string
}

// Notice is the one start notice a loaded file produces: counts, the patch level,
// `commit allow` when the file carries commit = "allow" (m8-d9, design 5.3; the
// text is absent otherwise, so a file without the key reads as before) and the
// first 12 hex digits of the digest. It names no entry and no path.
func (a *approvalFile) Notice() string {
	s := a.File.Summary()
	commit := ""
	if s.Commit {
		commit = ", commit allow"
	}
	return fmt.Sprintf("approval file loaded: %d allow, %d deny, patches %s%s, sha256 %s", s.Allow, s.Deny, s.PatchLevel, commit, a.SHA256[:12])
}

// approveSeams are the test seams of the loader: each runs at one point between
// two of its steps, so a test can change the disk there. Production passes the
// zero value, and a nil seam does nothing.
type approveSeams struct {
	// afterLstat runs after the path was checked with Lstat and before it is opened.
	afterLstat func()
	// afterOpen runs after the file was opened and checked, before the location
	// walk, which runs over the path the open handle is proved to be.
	afterOpen func()
	// lstat, when set, replaces os.Lstat for the repository-marker tests of the
	// location walk, so a test can make one fail the way a permission error does.
	lstat func(name string) (os.FileInfo, error)
}

// openApprovalFile is how the loader opens a file: the platform's open
// (openApprovalFileOS, in run_approve_unix.go or run_approve_other.go). It is a
// variable so that a test can replace it and record every path the loader opens,
// and so that a call to it written anywhere in the loader, in the location walk
// included, is seen by that test. The loader opens nothing except through it.
var openApprovalFile = openApprovalFileOS

// approveIO is what checkApprovalLocation uses to touch the disk: lstat, for the
// checks that only look at a name. The walk opens nothing (design 5.1: a marker is
// never opened); TestApproveFileMarkerNeverOpened proves it by replacing
// openApprovalFile.
type approveIO struct {
	lstat func(name string) (os.FileInfo, error)
}

// loadApprovalFile reads and parses the approval file at path for a run in ws. It
// is the whole of section 5 of the design:
//
//   - the path is relative to the current folder of the process (as --task-file is),
//     not to the workspace;
//   - the final component is checked with Lstat: a symlink, a folder, a pipe, a
//     device or a socket is refused;
//   - the file is opened read only, without following a link and without blocking,
//     and the open handle must be a regular file and the same file as the Lstat
//     result, so a swap between the two is refused; where the platform reports a
//     link count it must be 1, so a hard link that gives the file a second name in a
//     checkout is refused;
//   - only then does the location walk run, over the resolved path of the file just
//     opened, which must be the same file as the handle: it refuses a file inside the
//     workspace (by file identity, as dataRootInsideWorkspace decides it, so another
//     case or Unicode spelling and a link count), inside any folder holding a
//     repository marker, and inside any folder named .kirsch;
//   - the handle is read through a limit of policy.FileMaxBytes plus one byte, hashed
//     and parsed, and never read again.
//
// A build for a platform that is not Unix refuses every file before reading anything
// (approveSupported). An error is always a refusal, and it never repeats the file's content: it names a
// fixed reason, or the operating system's own message for the path. The workspace
// root must exist when this runs: the walk stats it first and refuses the file when
// it cannot.
func loadApprovalFile(path string, ws *workspace.Workspace) (*approvalFile, error) {
	return loadApprovalFileWith(path, ws, approveSeams{})
}

// loadApprovalFileWith is loadApprovalFile with test seams.
func loadApprovalFileWith(path string, ws *workspace.Workspace, seams approveSeams) (*approvalFile, error) {
	// First of all: a build that cannot do the whole of the checks below refuses
	// --approve outright, so no weaker read is ever possible (run_approve_other.go).
	if err := approveSupported(); err != nil {
		return nil, err
	}
	if ws == nil {
		return nil, errors.New("there is no workspace to check the file against")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("cannot be made absolute: %w", err)
	}
	li, err := os.Lstat(abs)
	if err != nil {
		return nil, fmt.Errorf("cannot be read: %w", err)
	}
	switch mode := li.Mode(); {
	case mode&os.ModeSymlink != 0:
		return nil, errors.New("is a symbolic link, which is refused; give the path of the file itself")
	case !mode.IsRegular():
		return nil, errors.New("is not a regular file")
	}
	if seams.afterLstat != nil {
		seams.afterLstat()
	}

	f, err := openApprovalFile(abs)
	if err != nil {
		return nil, fmt.Errorf("cannot be opened: %w", err)
	}
	defer func() { _ = f.Close() }() // read only: a close error loses nothing
	hi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("cannot be read: %w", err)
	}
	if !hi.Mode().IsRegular() || !os.SameFile(li, hi) {
		return nil, errors.New("changed while it was being opened")
	}
	if n, known := linkCount(hi); known && n != 1 {
		return nil, errors.New("has more than one hard link, so it may have a second name inside a repository")
	}
	if seams.afterOpen != nil {
		seams.afterOpen()
	}

	// The walk runs on the file just opened, not on the path as given: the resolved
	// path must still be the same file as the handle, so the folders walked are the
	// folders of the file that is read, and a move since the open is refused.
	resolved, err := existingAncestor(abs)
	if err != nil {
		return nil, fmt.Errorf("cannot be resolved: %w", err)
	}
	ri, err := os.Lstat(resolved)
	if err != nil {
		return nil, fmt.Errorf("cannot be resolved: %w", err)
	}
	if !os.SameFile(ri, hi) {
		return nil, errors.New("moved while it was being opened")
	}
	lstat := seams.lstat
	if lstat == nil {
		lstat = os.Lstat
	}
	if err := checkApprovalLocation(resolved, ws, approveIO{lstat: lstat}); err != nil {
		return nil, err
	}

	data, err := io.ReadAll(io.LimitReader(f, policy.FileMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cannot be read: %w", err)
	}
	// This size check is deliberate and independent of ParseFile's own cap: the
	// loader reads at most FileMaxBytes+1 bytes, and refuses before hashing or parsing.
	if len(data) > policy.FileMaxBytes {
		return nil, fmt.Errorf("is larger than %d bytes", policy.FileMaxBytes)
	}
	sum := sha256.Sum256(data)
	parsed, err := policy.ParseFile(data)
	if err != nil {
		return nil, err
	}
	return &approvalFile{File: parsed, Path: abs, SHA256: hex.EncodeToString(sum[:])}, nil
}

// checkApprovalLocation applies the location rule to resolved, the absolute path of
// the file with every symlink resolved. It walks from the file's folder to the
// filesystem root and refuses when any folder on the way is the workspace root (by
// file identity), holds a repository marker, or is named .kirsch. Each test errs
// toward refusing: a stat error, other than a marker that does not exist, refuses
// the file. fsys.lstat is os.Lstat, or a test's stand-in for it. The walk opens
// nothing; a test proves that no open reaches a marker by replacing
// openApprovalFile.
func checkApprovalLocation(resolved string, ws *workspace.Workspace, fsys approveIO) error {
	lstat := fsys.lstat
	// By identity, not by text: dataRootInsideWorkspace stats the workspace and each
	// folder above the file and compares them with os.SameFile, so another case or
	// Unicode spelling on a case-insensitive volume, or a link, counts. It errors
	// when the workspace root cannot be statted, which refuses the file.
	inside, err := dataRootInsideWorkspace(resolved, ws.CanonicalRoot)
	if err != nil {
		return fmt.Errorf("cannot be checked against the workspace: %w", err)
	}
	if inside {
		return errors.New("lies inside the workspace; keep the approval file outside it, where the run cannot reach it")
	}
	dotKirsch := pathkey.Key(projectStateFolder)
	for dir := filepath.Dir(resolved); ; {
		if pathkey.Key(filepath.Base(dir)) == dotKirsch {
			return fmt.Errorf("lies inside a folder named %s, which holds content a repository supplies", projectStateFolder)
		}
		for _, marker := range repositoryMarkers {
			_, err := lstat(filepath.Join(dir, marker))
			switch {
			case err == nil:
				return fmt.Errorf("lies inside a folder that holds a repository (%s); keep the approval file outside every checkout", marker)
			case !errors.Is(err, fs.ErrNotExist):
				return fmt.Errorf("cannot be checked against a repository marker (%s): %w", marker, err)
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}
