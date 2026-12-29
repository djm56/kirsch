package session

// Checkpoint and undo events (m8-d6), and the copy store that sits beside the
// session file. This file holds the event types, their validation, the writers
// on Store, LoadCheckpoints, and the helpers for the folders of saved copies.
// It decides nothing about when a checkpoint is taken: the caller does.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Limits on a checkpoint. They are constants, not configuration (design note
// 2.6, 3). A patch over one of them is refused by the caller, not clipped.
const (
	// MaxCheckpointFiles is the most files one checkpoint may list.
	MaxCheckpointFiles = 100
	// MaxCheckpointFileBytes is the largest file copied into the copy store.
	MaxCheckpointFileBytes int64 = 8 << 20
	// MaxCheckpointCopyBytes is the most bytes copied for one patch.
	MaxCheckpointCopyBytes int64 = 32 << 20
	// MaxSessionCopyBytes is the most bytes of copies one session may hold, as
	// CheckpointCopyBytes counts them.
	MaxSessionCopyBytes int64 = 256 << 20
	// MaxCheckpointEventBytes is the longest checkpoint line, newline included,
	// the Record methods write. It is a sanity bound, and it also keeps the line
	// well under the 64 KiB that Resume's reader accepts, which protects an older
	// reader with that limit. LoadCheckpoints has no limit of its own.
	MaxCheckpointEventBytes = 48 << 10
)

// CheckpointTmpSweepAge is how old a tmp-* folder must be before
// SweepCheckpointTmp removes it. A folder's modification time moves whenever git
// adds or removes an entry in it, and one Begin's git calls are bounded by a
// 20 second budget plus a 5 second WaitDelay, so a live folder is never this
// old. The age is that 25 seconds with a wide margin, so that an orphaned git
// child, or a second process working on the same session, is not cut off.
const CheckpointTmpSweepAge = 2 * time.Minute

// Values of FileState.Src, and of Checkpoint.Base on a "before" event.
const (
	// CheckpointSrcGit says the old content is a git blob (FileState.Blob).
	CheckpointSrcGit = "git"
	// CheckpointSrcCopy says the old content is a file in the copy store.
	CheckpointSrcCopy = "copy"
	// CheckpointBaseStash says the checkpoint's commit is a `git stash create`.
	CheckpointBaseStash = "stash"
	// CheckpointBaseHead says the checkpoint's commit is HEAD (a clean tree).
	CheckpointBaseHead = "head"
)

// The phases of a checkpoint event, and the values CheckpointLineBytes accepts.
const (
	// CheckpointPhaseBefore is the phase written before a patch is committed.
	CheckpointPhaseBefore = "before"
	// CheckpointPhaseApplied is the phase written after a patch was committed.
	CheckpointPhaseApplied = "applied"
)

const (
	// checkpointPhaseBefore and checkpointPhaseApplied are the package's own
	// spellings of the exported phases.
	checkpointPhaseBefore  = CheckpointPhaseBefore
	checkpointPhaseApplied = CheckpointPhaseApplied
	// checkpointsDirSuffix is appended to the session file name, without its
	// extension, to name the folder of saved copies.
	checkpointsDirSuffix = ".checkpoints"
	// checkpointTmpPrefix starts the name of every per-Begin private folder.
	checkpointTmpPrefix = "tmp-"
)

var (
	// ErrInvalidCheckpoint is returned by the Record methods for input that
	// breaks the rules of validateCheckpointFiles or the event header.
	ErrInvalidCheckpoint = errors.New("session: invalid checkpoint")
	// ErrCheckpointEventTooLarge is returned by the Record methods when the line
	// would be longer than MaxCheckpointEventBytes. Nothing is written.
	ErrCheckpointEventTooLarge = errors.New("session: checkpoint event is too large")
	// ErrCheckpointCopyTooLarge is returned by SaveCheckpointCopy when the source
	// holds more than the limit it was given.
	ErrCheckpointCopyTooLarge = errors.New("session: file is too large to copy into a checkpoint")
)

// FileState is the state of one file at one moment: whether it exists, its
// permission bits, and how its content is found or recognised. It never holds
// content. Exists is always written; the other fields are omitted when empty.
type FileState struct {
	// Exists is false for a path with no file. No other field is set then.
	Exists bool `json:"exists"`
	// Mode is the permission bits as a four-digit octal string such as "0644".
	Mode string `json:"mode,omitempty"`
	// Src, on a pre state, is CheckpointSrcGit or CheckpointSrcCopy.
	Src string `json:"src,omitempty"`
	// Blob is the git blob id (40 or 64 lowercase hex digits) of a git source.
	Blob string `json:"blob,omitempty"`
	// SHA256 is the content digest (64 lowercase hex digits): of a copy on a pre
	// state, and of the file on a post state.
	SHA256 string `json:"sha256,omitempty"`
}

// CheckpointFile is one touched path. A "before" event carries Pre, an "applied"
// event carries Post; LoadCheckpoints returns both merged.
type CheckpointFile struct {
	// Path is workspace-relative, in slash form.
	Path string `json:"path"`
	// Pre is the state before the patch.
	Pre *FileState `json:"pre,omitempty"`
	// Post is the state the patch left.
	Post *FileState `json:"post,omitempty"`
}

// Checkpoint is one checkpoint as read back from a session log.
type Checkpoint struct {
	// Seq is the checkpoint's position in the file, from 1.
	Seq int
	// Commit and Base are from the "before" event; both are empty when git gave
	// no commit. They are for a person and are not read by /undo.
	Commit, Base string
	// Files lists the touched paths with Pre and, once sealed, Post.
	Files []CheckpointFile
	// Sealed is true when an "applied" event exists.
	Sealed bool
	// Undone is true when an undo event with ok:true exists.
	Undone bool
	// UndoFailed is true when an undo event with ok:false exists.
	UndoFailed bool
}

// checkpointEvent is the JSONL shape of a checkpoint line, in both phases.
type checkpointEvent struct {
	baseEvent
	Seq    int              `json:"seq"`
	Phase  string           `json:"phase"`
	Commit string           `json:"commit,omitempty"`
	Base   string           `json:"base,omitempty"`
	Files  []CheckpointFile `json:"files"`
}

// undoEvent is the JSONL shape of an undo line. OK is always written.
type undoEvent struct {
	baseEvent
	Seq int  `json:"seq"`
	OK  bool `json:"ok"`
}

// RecordCheckpointBefore writes a checkpoint event of phase "before" and flushes
// it to disk before it returns.
//
// seq is the checkpoint's number (1 or more). commit and base come from git and
// are both empty when git gave no commit; otherwise commit is an object id and
// base is CheckpointBaseStash or CheckpointBaseHead. Every entry of files must
// carry Pre and no Post. Unlike the other Record methods it returns an error,
// because the caller must not commit a patch whose "before" line is not on disk.
// It returns ErrInvalidCheckpoint for input that breaks the rules,
// ErrCheckpointEventTooLarge when the line would pass MaxCheckpointEventBytes,
// ErrClosed for a closed store, and the flush error otherwise. On an error
// before the flush nothing was written; after ErrClosed or a flush error the
// line may still be on disk.
//
// Rules that span lines are the caller's to keep, because only LoadCheckpoints
// checks them, and a break makes every later LoadCheckpoints of the session
// return ErrMalformedSession (so /undo refuses for the rest of the session):
// seq must be above every earlier "before" seq; an "applied" needs an earlier
// "before" of its seq, is written once, and repeats its paths in its order; an
// undo needs a sealed (applied) seq.
func (s *Store) RecordCheckpointBefore(seq int, commit, base string, files []CheckpointFile) error {
	if err := validateCheckpointHeader(seq, commit, base); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidCheckpoint, err)
	}
	if err := validateCheckpointFiles(files, checkpointPhaseBefore); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidCheckpoint, err)
	}
	return s.recordDurable(checkpointEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeCheckpoint},
		Seq:       seq,
		Phase:     checkpointPhaseBefore,
		Commit:    commit,
		Base:      base,
		Files:     files,
	})
}

// RecordCheckpointApplied writes a checkpoint event of phase "applied" and
// flushes it to disk before it returns. Every entry of files must carry Post and
// no Pre, and the paths must repeat the "before" event's, in its order. The
// caller keeps that rule, and the other rules that span lines, as set out for
// RecordCheckpointBefore: only LoadCheckpoints checks them. Errors are as for
// RecordCheckpointBefore.
func (s *Store) RecordCheckpointApplied(seq int, files []CheckpointFile) error {
	if err := validateCheckpointHeader(seq, "", ""); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidCheckpoint, err)
	}
	if err := validateCheckpointFiles(files, checkpointPhaseApplied); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidCheckpoint, err)
	}
	return s.recordDurable(checkpointEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeCheckpoint},
		Seq:       seq,
		Phase:     checkpointPhaseApplied,
		Files:     files,
	})
}

// RecordUndo writes an undo event for checkpoint seq and flushes it to disk
// before it returns. ok is true once every file has been restored, and false
// only when a restore failed and its own rollback did not finish. seq must name
// a sealed checkpoint; the caller keeps that rule (see RecordCheckpointBefore).
// Errors are as for RecordCheckpointBefore.
func (s *Store) RecordUndo(seq int, ok bool) error {
	if err := validateCheckpointHeader(seq, "", ""); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidCheckpoint, err)
	}
	return s.recordDurable(undoEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypeUndo},
		Seq:       seq,
		OK:        ok,
	})
}

// CheckpointLineBytes returns the length, newline included, of the line the
// Record method for phase would write for these arguments, so a caller can test
// a patch against MaxCheckpointEventBytes before it copies anything. It uses the
// same marshalling as recordDurable, so the measure is the written length.
//
// phase is CheckpointPhaseBefore or CheckpointPhaseApplied; commit and base are
// used by CheckpointPhaseBefore only, as for RecordCheckpointBefore. It does no
// validation: a line that would be refused as invalid is measured all the same.
// It returns an error only when the event cannot be marshalled or phase is
// unknown.
func CheckpointLineBytes(phase string, seq int, commit, base string, files []CheckpointFile) (int, error) {
	var ev checkpointEvent
	switch phase {
	case checkpointPhaseBefore:
		ev = checkpointEvent{Seq: seq, Phase: phase, Commit: commit, Base: base, Files: files}
	case checkpointPhaseApplied:
		ev = checkpointEvent{Seq: seq, Phase: phase, Files: files}
	default:
		return 0, fmt.Errorf("unknown phase %q", phase)
	}
	ev.baseEvent = baseEvent{Version: eventVersion, Type: eventTypeCheckpoint}
	line, err := marshalLine(ev)
	if err != nil {
		return 0, err
	}
	return len(line), nil
}

// recordDurable marshals ev, refuses a line over MaxCheckpointEventBytes, posts
// it to the writer and waits for the flush. The line may still be on disk when
// it returns ErrClosed or a flush error.
func (s *Store) recordDurable(ev any) error {
	line, err := marshalLine(ev)
	if err != nil {
		return err
	}
	if len(line) > MaxCheckpointEventBytes {
		return fmt.Errorf("%w: %d bytes, limit %d", ErrCheckpointEventTooLarge, len(line), MaxCheckpointEventBytes)
	}

	select {
	case <-s.closed:
		return ErrClosed
	default:
	}
	select {
	case s.events <- [][]byte{line}:
	case <-s.closed:
		return ErrClosed
	}
	return s.Flush()
}

// validateCheckpointHeader checks the fields of an event outside its file list:
// seq is 1 or more, and commit and base are both empty or both set, with base a
// known value and commit an object id.
func validateCheckpointHeader(seq int, commit, base string) error {
	if seq < 1 {
		return fmt.Errorf("seq %d is not 1 or more", seq)
	}
	if (commit == "") != (base == "") {
		return errors.New("commit and base must both be set or both be empty")
	}
	if commit == "" {
		return nil
	}
	if base != CheckpointBaseStash && base != CheckpointBaseHead {
		return fmt.Errorf("base %q is not %q or %q", base, CheckpointBaseStash, CheckpointBaseHead)
	}
	if !isObjectID(commit) {
		return errors.New("commit is not an object id")
	}
	return nil
}

// validateCheckpointFiles applies the rules of design note section 3 to the file
// list of an event of the given phase (checkpointPhaseBefore or
// checkpointPhaseApplied): 1 to MaxCheckpointFiles entries, each path non-empty,
// relative, in slash form, clean and free of ".." elements, no path twice, and
// each state well formed for its phase. Both the Record methods and
// LoadCheckpoints call it, so the rules about one line are the same for writer
// and reader. The rules that span lines are checked on load only (see the Record
// methods).
func validateCheckpointFiles(files []CheckpointFile, phase string) error {
	if len(files) < 1 || len(files) > MaxCheckpointFiles {
		return fmt.Errorf("%d files, want 1 to %d", len(files), MaxCheckpointFiles)
	}
	seen := make(map[string]struct{}, len(files))
	for i, f := range files {
		if !validCheckpointPath(f.Path) {
			return fmt.Errorf("file %d: path %q is not a clean relative slash path", i, f.Path)
		}
		if _, dup := seen[f.Path]; dup {
			return fmt.Errorf("file %d: path %q appears twice", i, f.Path)
		}
		seen[f.Path] = struct{}{}

		switch phase {
		case checkpointPhaseBefore:
			if f.Post != nil {
				return fmt.Errorf("file %d: a before event cannot carry post", i)
			}
			if f.Pre == nil {
				return fmt.Errorf("file %d: a before event needs pre", i)
			}
			if err := validatePreState(f.Pre); err != nil {
				return fmt.Errorf("file %d: pre: %w", i, err)
			}
		case checkpointPhaseApplied:
			if f.Pre != nil {
				return fmt.Errorf("file %d: an applied event cannot carry pre", i)
			}
			if f.Post == nil {
				return fmt.Errorf("file %d: an applied event needs post", i)
			}
			if err := validatePostState(f.Post); err != nil {
				return fmt.Errorf("file %d: post: %w", i, err)
			}
		default:
			return fmt.Errorf("unknown phase %q", phase)
		}
	}
	return nil
}

// validCheckpointPath reports whether p is a non-empty, relative path in slash
// form that equals its own path.Clean and has no ".." element, no backslash, no
// volume name and no control character.
//
// The backslash and control-character rules go beyond the plain "clean slash
// path" rule. Both are legal in a Unix file name, so a patch to such a file is
// refused (the caller reports it with the checkpoint prefix). The rules are a
// deliberate defence against planted events: a backslash reads as a separator on
// Windows, and a control character can forge or hide text where a path is shown.
func validCheckpointPath(p string) bool {
	if p == "" || p == "." || path.IsAbs(p) || path.Clean(p) != p {
		return false
	}
	if strings.Contains(p, `\`) || filepath.VolumeName(p) != "" {
		return false
	}
	for _, r := range p {
		if unicode.IsControl(r) {
			return false
		}
	}
	for _, el := range strings.Split(p, "/") {
		if el == ".." {
			return false
		}
	}
	return true
}

// validatePreState checks a "before" state: a missing file carries nothing else;
// an existing one has a mode and a source, git with a blob and no digest, copy
// with a digest and no blob.
func validatePreState(st *FileState) error {
	if !st.Exists {
		if st.Mode != "" || st.Src != "" || st.Blob != "" || st.SHA256 != "" {
			return errors.New("a file that does not exist carries no other field")
		}
		return nil
	}
	if !validMode(st.Mode) {
		return fmt.Errorf("mode %q is not a four-digit octal at most 0777", st.Mode)
	}
	switch st.Src {
	case CheckpointSrcGit:
		if !isObjectID(st.Blob) {
			return errors.New("a git source needs a blob id of 40 or 64 lowercase hex digits")
		}
		if st.SHA256 != "" {
			return errors.New("a git source carries no sha256")
		}
	case CheckpointSrcCopy:
		if !isSHA256(st.SHA256) {
			return errors.New("a copy source needs a sha256 of 64 lowercase hex digits")
		}
		if st.Blob != "" {
			return errors.New("a copy source carries no blob")
		}
	default:
		return fmt.Errorf("src %q is not %q or %q", st.Src, CheckpointSrcGit, CheckpointSrcCopy)
	}
	return nil
}

// validatePostState checks an "applied" state: a missing file carries nothing
// else; an existing one has a mode and a sha256, and no source or blob.
func validatePostState(st *FileState) error {
	if !st.Exists {
		if st.Mode != "" || st.Src != "" || st.Blob != "" || st.SHA256 != "" {
			return errors.New("a file that does not exist carries no other field")
		}
		return nil
	}
	if !validMode(st.Mode) {
		return fmt.Errorf("mode %q is not a four-digit octal at most 0777", st.Mode)
	}
	if !isSHA256(st.SHA256) {
		return errors.New("an existing file needs a sha256 of 64 lowercase hex digits")
	}
	if st.Src != "" || st.Blob != "" {
		return errors.New("a post state carries no src or blob")
	}
	return nil
}

// validMode reports whether m is four octal digits with a value of at most 0777.
func validMode(m string) bool {
	if len(m) != 4 {
		return false
	}
	v, err := strconv.ParseUint(m, 8, 32)
	return err == nil && v <= 0o777
}

// isObjectID reports whether s is a git object id: 40 or 64 lowercase hex
// digits.
func isObjectID(s string) bool {
	return (len(s) == 40 || len(s) == 64) && isLowerHex(s)
}

// isSHA256 reports whether s is 64 lowercase hex digits.
func isSHA256(s string) bool {
	return len(s) == 64 && isLowerHex(s)
}

// isLowerHex reports whether s is non-empty and holds only 0-9 and a-f.
func isLowerHex(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// LoadCheckpoints reads the checkpoint and undo events of the session log at
// path and returns one Checkpoint per seq, in file order.
//
// A line that is not valid JSON ends the log, as in LoadGrants. Unlike
// LoadGrants it reads with bufio.Reader.ReadBytes and has no line-length limit:
// a tool.completed line is not capped, so a scanner would fail on any session
// that read one large file. Lines of any other type are skipped whatever their
// size.
//
// Inconsistent records return an error wrapping ErrMalformedSession: a "before"
// whose seq is not above every earlier one, an "applied" or undo for an unknown
// seq, a second "applied" for one seq, an "applied" whose paths differ from its
// "before", an undo for an unsealed seq, an unknown phase, or an entry that
// fails validateCheckpointFiles. It is read-only. The caller flushes the Store
// first when it needs events that are still buffered.
func LoadCheckpoints(path string) ([]Checkpoint, error) {
	// #nosec G304 -- path is caller-supplied; containment is the caller's
	// responsibility, matching Store.New, Resume and LoadGrants.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var (
		out   []Checkpoint
		index = make(map[int]int) // seq -> position in out
		r     = bufio.NewReader(f)
	)
	for {
		line, readErr := r.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			stop, err := applyCheckpointLine(trimmed, &out, index)
			if err != nil {
				return nil, err
			}
			if stop {
				break
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("read session log: %w", readErr)
		}
	}
	return out, nil
}

// applyCheckpointLine folds one non-empty line into out. It returns stop true
// for a line that is not valid JSON (the end of the durable log) and an error
// wrapping ErrMalformedSession for a recognised line that breaks a rule.
func applyCheckpointLine(line []byte, out *[]Checkpoint, index map[int]int) (stop bool, err error) {
	var base struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(line, &base) != nil {
		return true, nil
	}

	switch base.Type {
	case eventTypeCheckpoint:
		var ev checkpointEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return false, fmt.Errorf("%w: invalid checkpoint: %w", ErrMalformedSession, err)
		}
		return false, applyCheckpointEvent(ev, out, index)

	case eventTypeUndo:
		var ev undoEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return false, fmt.Errorf("%w: invalid undo: %w", ErrMalformedSession, err)
		}
		pos, ok := index[ev.Seq]
		if !ok {
			return false, fmt.Errorf("%w: undo for unknown checkpoint %d", ErrMalformedSession, ev.Seq)
		}
		cp := &(*out)[pos]
		if !cp.Sealed {
			return false, fmt.Errorf("%w: undo for unsealed checkpoint %d", ErrMalformedSession, ev.Seq)
		}
		if ev.OK {
			cp.Undone = true
		} else {
			cp.UndoFailed = true
		}
	}
	return false, nil
}

// applyCheckpointEvent folds one checkpoint event into out, enforcing the
// ordering rules of LoadCheckpoints.
func applyCheckpointEvent(ev checkpointEvent, out *[]Checkpoint, index map[int]int) error {
	if err := validateCheckpointHeader(ev.Seq, ev.Commit, ev.Base); err != nil {
		return fmt.Errorf("%w: checkpoint %d: %w", ErrMalformedSession, ev.Seq, err)
	}
	if err := validateCheckpointFiles(ev.Files, ev.Phase); err != nil {
		return fmt.Errorf("%w: checkpoint %d: %w", ErrMalformedSession, ev.Seq, err)
	}

	switch ev.Phase {
	case checkpointPhaseBefore:
		if n := len(*out); n > 0 && ev.Seq <= (*out)[n-1].Seq {
			return fmt.Errorf("%w: checkpoint %d does not follow checkpoint %d", ErrMalformedSession, ev.Seq, (*out)[n-1].Seq)
		}
		index[ev.Seq] = len(*out)
		*out = append(*out, Checkpoint{Seq: ev.Seq, Commit: ev.Commit, Base: ev.Base, Files: ev.Files})

	case checkpointPhaseApplied:
		if ev.Commit != "" || ev.Base != "" {
			return fmt.Errorf("%w: applied checkpoint %d carries commit or base", ErrMalformedSession, ev.Seq)
		}
		pos, ok := index[ev.Seq]
		if !ok {
			return fmt.Errorf("%w: applied for unknown checkpoint %d", ErrMalformedSession, ev.Seq)
		}
		cp := &(*out)[pos]
		if cp.Sealed {
			return fmt.Errorf("%w: checkpoint %d applied twice", ErrMalformedSession, ev.Seq)
		}
		if len(ev.Files) != len(cp.Files) {
			return fmt.Errorf("%w: applied paths of checkpoint %d differ from its before event", ErrMalformedSession, ev.Seq)
		}
		for i := range ev.Files {
			if ev.Files[i].Path != cp.Files[i].Path {
				return fmt.Errorf("%w: applied paths of checkpoint %d differ from its before event", ErrMalformedSession, ev.Seq)
			}
		}
		for i := range ev.Files {
			cp.Files[i].Post = ev.Files[i].Post
		}
		cp.Sealed = true
	}
	return nil
}

// checkpointsRoot returns the folder that holds a session's copy folders and
// tmp-* folders: the session file's path without its extension, plus
// ".checkpoints".
func checkpointsRoot(sessionPath string) string {
	return strings.TrimSuffix(sessionPath, sessionFileExt) + checkpointsDirSuffix
}

// CheckpointDir returns the folder of saved copies for checkpoint seq of the
// session file at sessionPath: <session file without .jsonl>.checkpoints/<seq>.
// The name is built from the seq integer alone; no path from an event is ever
// joined into it. It creates nothing.
func CheckpointDir(sessionPath string, seq int) string {
	return filepath.Join(checkpointsRoot(sessionPath), strconv.Itoa(seq))
}

// SaveCheckpointCopy streams r into file number idx of the copy folder dir and
// returns the SHA-256 (lowercase hex) and the byte count of what it wrote.
//
// dir is created with mode 0700 if missing and the file is created with O_EXCL
// and mode 0600, so a copy is never overwritten. The file is fsynced before the
// call returns. A source longer than limit bytes returns
// ErrCheckpointCopyTooLarge; any error removes the partial file. The folder is
// fsynced after the file, and so is its parent (and the session's checkpoint
// folder) when this call created it, so that the name of a copy an event claims
// survives a crash. dir is a CheckpointDir result and idx the 0-based position of the file in the event's
// list, so the name is only ever an integer.
func SaveCheckpointCopy(dir string, idx int, r io.Reader, limit int64) (sum string, n int64, err error) {
	if idx < 0 {
		return "", 0, fmt.Errorf("checkpoint copy index %d is negative", idx)
	}
	if limit < 0 {
		return "", 0, fmt.Errorf("checkpoint copy limit %d is negative", limit)
	}
	// Note which folders MkdirAll is about to create: each new name must be
	// fsynced in its parent, or a crash can lose the name of a copy that is
	// itself on disk.
	dirMissing := !pathExists(dir)
	rootMissing := dirMissing && !pathExists(filepath.Dir(dir))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", 0, fmt.Errorf("create checkpoint copy folder: %w", err)
	}

	name := filepath.Join(dir, strconv.Itoa(idx))
	// #nosec G304 -- name is dir plus an integer; dir is built by CheckpointDir.
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", 0, fmt.Errorf("create checkpoint copy: %w", err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(name)
		}
	}()

	h := sha256.New()
	// One byte past the limit tells "exactly the limit" from "over it".
	n, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(r, limit+1))
	if err != nil {
		return "", 0, fmt.Errorf("write checkpoint copy: %w", err)
	}
	if n > limit {
		return "", 0, ErrCheckpointCopyTooLarge
	}
	if err = f.Sync(); err != nil {
		return "", 0, fmt.Errorf("sync checkpoint copy: %w", err)
	}
	if err = f.Close(); err != nil {
		return "", 0, fmt.Errorf("close checkpoint copy: %w", err)
	}
	// Make the names durable too: the copy's name in dir, then dir's name in its
	// parent, then the parent's in the session folder, for each one just created.
	// An event may only claim a copy whose name survives a crash (design 2.6).
	toSync := []string{dir}
	if dirMissing {
		toSync = append(toSync, filepath.Dir(dir))
	}
	if rootMissing {
		toSync = append(toSync, filepath.Dir(filepath.Dir(dir)))
	}
	for _, d := range toSync {
		if err = syncDirFunc(d); err != nil {
			return "", 0, fmt.Errorf("sync checkpoint copy folder: %w", err)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// syncDirFunc is the folder fsync SaveCheckpointCopy uses. It is a variable so a
// test can observe which folders are synced.
var syncDirFunc = syncDirectory

// syncDirectory fsyncs the folder at dir, as writeFileAtomic does after its
// rename (persist.go), so that a name created in it is durable.
func syncDirectory(dir string) error {
	d, err := os.Open(dir) // #nosec G304 -- dir is a CheckpointDir result or one of its parents
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		_ = d.Close()
		return err
	}
	return d.Close()
}

// pathExists reports whether anything, a dangling link included, is at p.
func pathExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// OpenCheckpointCopy opens file number idx of the copy folder dir for reading.
//
// It refuses anything that is not a regular file, a symlink included. The check
// is Lstat before the open and a comparison of the opened file with that Lstat
// result after it, so a link swapped in between is also refused. The caller
// closes the file and compares its SHA-256 with the event's.
func OpenCheckpointCopy(dir string, idx int) (*os.File, error) {
	if idx < 0 {
		return nil, fmt.Errorf("checkpoint copy index %d is negative", idx)
	}
	name := filepath.Join(dir, strconv.Itoa(idx))
	before, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("checkpoint copy %s is not a regular file", filepath.Base(name))
	}
	// #nosec G304 -- name is dir plus an integer; dir is built by CheckpointDir.
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		_ = f.Close()
		return nil, fmt.Errorf("checkpoint copy %s is not a regular file", filepath.Base(name))
	}
	return f, nil
}

// RemoveCheckpointCopies removes the copy folder of checkpoint seq of the
// session at sessionPath. A folder that does not exist is not an error.
func RemoveCheckpointCopies(sessionPath string, seq int) error {
	return os.RemoveAll(CheckpointDir(sessionPath, seq))
}

// CheckpointCopyBytes returns the total size of the regular files in the
// numbered copy folders of the session at sessionPath. Folders whose names are
// not all digits, the tmp-* folders among them, are not copies and are not
// counted. A session with no copy folder counts zero.
func CheckpointCopyBytes(sessionPath string) (int64, error) {
	root := checkpointsRoot(sessionPath)
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}

	var total int64
	for _, e := range entries {
		if !e.IsDir() || !allDigits(e.Name()) {
			continue
		}
		err := filepath.WalkDir(filepath.Join(root, e.Name()), func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type().IsRegular() {
				info, err := d.Info()
				if err != nil {
					return err
				}
				total += info.Size()
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

// allDigits reports whether s is non-empty and holds only ASCII digits.
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// NewCheckpointTmpDir makes a fresh private folder, tmp-<random>, with mode
// 0700 under the session's checkpoint folder, creating that folder if needed,
// and returns its path. Each Begin uses its own, so a lock a killed git left in
// one can never block a later Begin. The caller removes it whole when done.
//
// When this call creates the checkpoint folder itself it fsyncs the session
// folder, so the folder's name is durable. In the usual order, with git capture,
// this call creates the folder before SaveCheckpointCopy does, and a "before"
// event names copies inside it: without this sync a crash could lose the folder's
// name and every copy in it.
func NewCheckpointTmpDir(sessionPath string) (string, error) {
	root := checkpointsRoot(sessionPath)
	rootMissing := !pathExists(root)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("create checkpoint folder: %w", err)
	}
	if rootMissing {
		if err := syncDirFunc(filepath.Dir(root)); err != nil {
			return "", fmt.Errorf("sync session folder: %w", err)
		}
	}
	dir, err := os.MkdirTemp(root, checkpointTmpPrefix)
	if err != nil {
		return "", fmt.Errorf("create checkpoint tmp folder: %w", err)
	}
	return dir, nil
}

// SweepCheckpointTmp removes the tmp-* folders left in the session's checkpoint
// folder by an earlier Begin that was killed or could not clean up.
//
// It removes only folders whose modification time is older than
// CheckpointTmpSweepAge: a younger one may belong to a live Begin or to an
// orphaned git child, and is kept. Numbered copy folders and anything not named
// tmp-* are never touched.
//
// The sweep is best effort. It removes what it can and returns the failures
// joined, so one folder that cannot be removed does not stop the others. The
// caller must not fail a patch on its error: log it or note it and go on, since
// a leftover folder blocks nothing. A session with no checkpoint folder returns
// nil.
func SweepCheckpointTmp(sessionPath string) error {
	root := checkpointsRoot(sessionPath)
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	var errs []error
	now := time.Now()
	for _, e := range entries {
		// IsDir is false for a symlink, so a link is never followed or removed
		// as if it were a folder.
		if !e.IsDir() || !strings.HasPrefix(e.Name(), checkpointTmpPrefix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if now.Sub(info.ModTime()) < CheckpointTmpSweepAge {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
