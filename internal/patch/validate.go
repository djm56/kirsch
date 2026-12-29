package patch

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"syscall"
)

// Validation is what Validate reports for a patch that would apply.
type Validation struct {
	// Moves lists the hunks applied away from their declared position, as
	// StageHandle.Moves reports them. Move.Change indexes the changes passed in.
	Moves []HunkMove
	// Files holds one entry per change, in the order the changes were given.
	Files []ValidatedFile
}

// ValidatedFile describes the content one change would leave behind.
type ValidatedFile struct {
	Path    string // the target path, as the change gave it
	OldPath string // the rename source, else ""
	Op      Op
	// AfterBytes is the size of the content the change would leave at Path; 0 for
	// a delete.
	AfterBytes int64
	// AfterSHA256 is the hex SHA-256 of that content; "" for a delete.
	AfterSHA256 string
}

// Validate checks that changes would apply to the files as they are now, and
// reports what they would produce. It runs the same checks and the same hunk
// placement as Stage and returns the same errors for the same input (except as
// set out below, and except the write errors only Stage can hit, such as an
// unwritable folder), but it writes nothing: no temp file, no backup, no
// directory. It only reads (stat, open, read), so it works in a read-only tree.
//
// Paths must be resolved exactly as Stage requires: absolute, cleaned, symlinks
// followed.
//
// What it does not simulate: Commit's own failures (a backup that cannot be made,
// a rename that fails, a target that changed after staging) and file modes. The
// result is true of the tree as it stood when Validate read it.
//
// A pure rename leaves its source's bytes at the new path, so its AfterSHA256 is
// the hash of the source file, read in a stream. An unreadable source, or one
// that is not a regular file (a named pipe, a directory, a device, a socket), is
// reported as an io_error, where Stage (which only stats it) would stage the
// rename; the report cannot name its content without reading it. The source is
// statted before it is opened, so a pipe with no writer cannot hang Validate.
func Validate(changes []FileChange) (*Validation, error) {
	v := &Validation{}
	if len(changes) == 0 {
		return v, nil
	}
	if err := CheckDistinctPaths(changes); err != nil {
		return nil, err
	}

	for i := range changes {
		change := changes[i]
		if change.IsBinary {
			return nil, &ApplyError{
				Kind:    ErrBinaryNotSupported,
				Message: fmt.Sprintf("binary files cannot be patched: %s", change.Path),
			}
		}

		file := ValidatedFile{Path: change.Path, OldPath: change.OldPath, Op: change.Op}
		// content is the computed new content; hasContent is set for the operations
		// that compute one (an empty create is still content). A delete has none,
		// and a pure rename sets its own fields from the source file.
		var content []byte
		var hasContent bool
		var changeMoves []HunkMove
		var err error

		switch change.Op {
		case OpCreate:
			hasContent = true
			content, err = createContent(&change)
		case OpModify:
			hasContent = true
			var original []byte
			original, err = os.ReadFile(change.Path)
			if err != nil {
				err = &ApplyError{
					Kind:    "file_not_found",
					Message: fmt.Sprintf("cannot read file: %v", err),
				}
				break
			}
			content, changeMoves, err = modifyContent(&change, original)
		case OpDelete:
			_, err = applyDelete(&change)
		case OpRename:
			if len(change.Hunks) == 0 {
				if err = checkRenameSource(&change); err == nil {
					file.AfterBytes, file.AfterSHA256, err = hashRenameSource(change.OldPath)
				}
			} else {
				hasContent = true
				content, changeMoves, err = renameContent(&change)
			}
		default:
			return nil, &ApplyError{
				Kind:    "invalid_op",
				Message: fmt.Sprintf("unsupported operation: %v", change.Op),
			}
		}
		if err != nil {
			return nil, err
		}

		if hasContent {
			sum := sha256.Sum256(content)
			file.AfterBytes = int64(len(content))
			file.AfterSHA256 = hex.EncodeToString(sum[:])
		}

		for _, m := range changeMoves {
			m.Change = i
			v.Moves = append(v.Moves, m)
		}
		v.Files = append(v.Files, file)
	}
	return v, nil
}

// hashRenameSource returns the size and hex SHA-256 of the file at path, read in
// a stream so a large file is never held in memory. It writes nothing.
//
// Only a regular file is read. Stage only stats a pure rename's source, so it
// would stage a rename of a named pipe, a directory, a device or a socket; there
// is no content to report for those, and opening a pipe with no writer would block
// for ever. So the source is statted first and anything that is not a regular
// file is refused with io_error before any open (the same guard snapshotFile
// makes). The open then uses O_NONBLOCK, which returns at once for a pipe and
// changes nothing for a regular file, and the opened file is checked again with
// Stat: a source swapped for a pipe between the first stat and the open cannot
// hang Validate either.
func hashRenameSource(path string) (int64, string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, "", renameSourceUnreadable(err)
	}
	if !info.Mode().IsRegular() {
		return 0, "", renameSourceUnreadable(fmt.Errorf("not a regular file (%s)", info.Mode().Type()))
	}
	// #nosec G304 -- path is workspace-resolved by resolve(t.WS, …) in internal/tool/apply_patch.go before Validate, as for every other read in this package.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, "", renameSourceUnreadable(err)
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return 0, "", renameSourceUnreadable(err)
	}
	if !opened.Mode().IsRegular() {
		return 0, "", renameSourceUnreadable(fmt.Errorf("not a regular file (%s)", opened.Mode().Type()))
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", renameSourceUnreadable(err)
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// renameSourceUnreadable wraps cause as the io_error Validate reports when it
// cannot read a pure rename's source to hash it.
func renameSourceUnreadable(cause error) error {
	return &ApplyError{
		Kind:    "io_error",
		Message: fmt.Sprintf("cannot read renamed file to report its content: %v", cause),
	}
}
