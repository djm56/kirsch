package session

// The patch_proposed event (m8-d4, shadow mode): one line per patch a shadow run
// validated and had approved, carrying the diff the model sent in full. This file
// holds the event type, its validation, the caps, the writer on Store and
// LoadProposals. It decides nothing about when a patch is proposed: the caller
// does (design note m8-d4, sections 3.3, 3.6 and 9).

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"unicode/utf8"
)

// Limits on proposals. They are constants, not configuration (design note 3.6).
// A patch over one of them is refused, never clipped: "full diff" must never mean
// "most of the diff".
const (
	// MaxProposedDiffBytes is the longest diff one proposal may hold, 256 KiB.
	MaxProposedDiffBytes = 256 << 10
	// MaxProposals is the most proposals one Store records.
	MaxProposals = 256
	// MaxProposedTotalBytes is the most diff bytes one Store records in all, 8 MiB.
	MaxProposedTotalBytes = 8 << 20
	// MaxProposalMetaBytes is the most the line may hold besides the diff text:
	// the JSON of every other field (the keys, paths, ops, old paths, digests,
	// description, call id, moves and overlaps, and the empty "diff":"" itself),
	// newline included. 64 KiB. For the largest change list, 100 changes, the
	// fixed parts (a 64-digit digest, an op name, an empty old path and the
	// punctuation) take about 100 * 90 = 9 KiB, which leaves some 55 KiB for the
	// paths, the description and the moves.
	MaxProposalMetaBytes = 64 << 10
	// MaxProposalLineBytes is the longest patch_proposed line, newline included. It
	// is the worst case, not a guess: a diff of MaxProposedDiffBytes in which every
	// byte is escaped is at most maxJSONEscape (6) times as long in JSON, because
	// the longest escape, \u00XX for a control byte, is six bytes for one (a quote
	// or a backslash is two for one, and a character that is not escaped is
	// never longer than itself). So the diff takes at most 6 * 262144 =
	// 1572864 bytes, the other fields at most MaxProposalMetaBytes = 65536, and the
	// line at most 1638400 bytes (1.5625 MiB). Any diff the cap allows therefore
	// fits, whatever it holds, so long as the other fields are within
	// MaxProposalMetaBytes; RecordPatchProposed enforces that bound.
	MaxProposalLineBytes = maxJSONEscape*MaxProposedDiffBytes + MaxProposalMetaBytes
	// MaxProposalFiles is the most changes one proposal may list.
	MaxProposalFiles = 100

	// maxJSONEscape is the most bytes one byte of a valid UTF-8 string takes in
	// JSON as encoding/json writes it with HTML escaping off.
	maxJSONEscape = 6
)

var (
	// ErrInvalidProposal is returned by RecordPatchProposed for input that breaks
	// a rule of validateProposal, or a rule across lines (a number that does not
	// follow the last one). Nothing is written.
	ErrInvalidProposal = errors.New("session: invalid patch proposal")
	// ErrProposalTooLarge is returned, together with ErrInvalidProposal for a
	// diff over MaxProposedDiffBytes and alone for other fields over
	// MaxProposalMetaBytes, when one proposal is too large to record in full.
	// Nothing is written.
	ErrProposalTooLarge = errors.New("session: patch proposal is too large")
	// ErrProposalFileUsed is returned by RecordPatchProposed when the Store was
	// opened on a session file that already held lines. The Store counts only what
	// it wrote itself, so on such a file its proposal numbers and caps could be
	// wrong; it refuses instead (fails closed). Nothing is written.
	ErrProposalFileUsed = errors.New("session: patch proposals need a session file that was empty when it was opened")
	// ErrProposalLimit is returned by RecordPatchProposed when the Store already
	// holds MaxProposals proposals, or this one would take its diffs past
	// MaxProposedTotalBytes. Nothing is written.
	ErrProposalLimit = errors.New("session: proposal limit for this run reached")
)

// Proposal is one patch_proposed record: a patch that validated and was
// approved in a shadow run, and was not applied. It is the line's JSON shape
// and the value LoadProposals returns. Optional fields are omitted when empty.
type Proposal struct {
	// N is the proposal number in this session file, from 1, strictly increasing.
	N int `json:"n"`
	// Call is the provider's tool-call id of the apply_patch call, when known.
	Call string `json:"call,omitempty"`
	// Description is the model's description of the patch; it may be empty.
	Description string `json:"description,omitempty"`
	// Paths, Ops, OldPaths and AfterSHA256 hold one entry per change, in patch
	// order, and have one length. Paths are workspace-relative slash paths. Ops are
	// "create", "modify", "delete" or "rename". OldPaths holds the rename source,
	// and "" for any other op. AfterSHA256 is the SHA-256 (lowercase hex) of the
	// content the change would leave, and "" for a delete.
	Paths       []string `json:"paths"`
	Ops         []string `json:"ops"`
	OldPaths    []string `json:"old_paths"`
	AfterSHA256 []string `json:"after_sha256"`
	// Added and Removed count the lines the diff adds and removes.
	Added   int `json:"added"`
	Removed int `json:"removed"`
	// Moves has one text per hunk applied away from its declared position.
	Moves []string `json:"moves,omitempty"`
	// Overlaps names the earlier proposals that touch a file this one touches.
	Overlaps []int `json:"overlaps,omitempty"`
	// Diff is the diff the model sent, byte for byte.
	Diff string `json:"diff"`
	// DiffBytes is len(Diff) and DiffSHA256 the SHA-256 (lowercase hex) of Diff;
	// LoadProposals re-checks both.
	DiffBytes  int    `json:"diff_bytes"`
	DiffSHA256 string `json:"diff_sha256"`
}

// patchProposedEvent is the JSONL shape of a patch_proposed line: the base fields
// and the Proposal's, flattened.
type patchProposedEvent struct {
	baseEvent
	Proposal
}

// proposalState is what a Store keeps across RecordPatchProposed calls, to
// enforce the rules that span lines. It counts only what this Store wrote, so the
// counts are the file's only when the file was empty at New (a shadow run opens
// a new session file) and this Store is the only writer of it. New records
// whether the file was empty, and RecordPatchProposed refuses with
// ErrProposalFileUsed when it was not; the counts are not read from the file.
//
// The single-writer assumption is not enforced here: nothing in this type stops a
// second Store, or another process, appending to the same file, and then the
// counts would be too low. What keeps it true is the layer above. One App holds
// one Store per session file, and session.Acquire's per-workspace lock keeps a
// second Kirsch process from writing the same workspace's session folder.
type proposalState struct {
	// usedFile is true when the session file held lines after New repaired it. It
	// is set once, in New, before any other goroutine can see the Store.
	usedFile bool

	mu sync.Mutex
	// lastN is the number of the last proposal posted, 0 for none.
	lastN int
	// count is how many proposals were posted.
	count int
	// diffBytes is the total length of their diffs.
	diffBytes int64
}

// RecordPatchProposed writes a patch_proposed event and flushes it to disk before
// it returns.
//
// Like RecordCheckpointBefore it returns an error, because a proposal that is
// not on disk must not be reported as proposed. It returns ErrInvalidProposal for
// input that breaks a rule of validateProposal, or whose number is not above the
// last one this Store wrote (ErrProposalTooLarge too, when the diff is over
// MaxProposedDiffBytes), and for a proposal whose fields other than the diff cannot
// be measured (ProposalMetaBytes fails to marshal them: the "cannot measure" case);
// ErrProposalTooLarge for other fields over
// MaxProposalMetaBytes; ErrProposalLimit when MaxProposals or MaxProposedTotalBytes is reached;
// ErrClosed for a closed store; the error of marshalling the line, returned as it
// is and not wrapped in ErrInvalidProposal (not possible for this struct, as
// ProposalMetaBytes says); and the flush error otherwise. On an error before the
// line is posted nothing was written, and the Store does not count the number:
// that includes ErrClosed when the store was already closed. After a flush error,
// or an ErrClosed that Flush returns once the line was posted, the line may still
// be on disk, so the Store counts it and has used that number: a caller that
// numbers the proposals must move on to the next number after such an error, or
// its next call gets ErrInvalidProposal (App.Propose does).
//
// Precondition: the session file was empty when New opened it (after New's
// repair). The cross-line rules (the number, MaxProposals, MaxProposedTotalBytes)
// are counted from what this Store wrote, so on a file that already held lines,
// such as a resumed session, the counts could be wrong. The Store fails closed:
// it returns ErrProposalFileUsed for every proposal and writes nothing.
//
// Besides the diff, the line may hold MaxProposalMetaBytes of other fields;
// beyond that it returns ErrProposalTooLarge alone. A diff within
// MaxProposedDiffBytes always fits the line (see MaxProposalLineBytes).
//
// Rules that span lines but need no state, such as an overlap naming a number
// above the proposal's own, are in validateProposal. The caller numbers the
// proposals; the Store only refuses a number that does not go up.
func (s *Store) RecordPatchProposed(p Proposal) error {
	if s.proposals.usedFile {
		return ErrProposalFileUsed
	}
	if err := validateProposal(p); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidProposal, err)
	}
	// Measure everything but the diff on its own: the line cap is the worst case
	// for the diff plus MaxProposalMetaBytes, so bounding the rest here is what
	// makes any in-cap diff fit. The line then cannot pass MaxProposalLineBytes.
	// ProposalMetaBytes is the measure the App's check before approval uses too, so
	// one rule decides both.
	n, err := ProposalMetaBytes(p)
	if err != nil {
		return err
	}
	if n > MaxProposalMetaBytes {
		return fmt.Errorf("%w: fields other than the diff take %d bytes, limit %d", ErrProposalTooLarge, n, MaxProposalMetaBytes)
	}
	line, err := marshalProposalLine(p)
	if err != nil {
		return err
	}

	// The lock is held across the flush so two proposals cannot interleave their
	// checks and their writes.
	st := &s.proposals
	st.mu.Lock()
	defer st.mu.Unlock()
	if p.N <= st.lastN {
		return fmt.Errorf("%w: number %d does not follow %d", ErrInvalidProposal, p.N, st.lastN)
	}
	if st.count >= MaxProposals {
		return fmt.Errorf("%w: %d proposals recorded, limit %d", ErrProposalLimit, st.count, MaxProposals)
	}
	if st.diffBytes+int64(len(p.Diff)) > MaxProposedTotalBytes {
		return fmt.Errorf("%w: diffs would pass %d bytes", ErrProposalLimit, int64(MaxProposedTotalBytes))
	}

	posted, err := s.postAndFlush(line)
	if posted {
		st.lastN = p.N
		st.count++
		st.diffBytes += int64(len(p.Diff))
	}
	return err
}

// ProposalMetaBytes is the length of p's patch_proposed line with the diff text
// left out, newline included: the number RecordPatchProposed holds to
// MaxProposalMetaBytes. It is exported so the App can refuse a patch that would
// pass that cap before it asks for approval, with the Store's own measure, and not
// a copy of it.
//
// It writes nothing. A proposal that cannot be marshalled (not possible for this
// struct, whose fields are strings, ints and slices of them) gives a non-nil error
// that wraps ErrInvalidProposal and no size, so the caller refuses it as a failure
// to measure and not as a patch over the cap.
func ProposalMetaBytes(p Proposal) (int, error) {
	rest := p
	rest.Diff = ""
	line, err := marshalProposalLine(rest)
	if err != nil {
		return 0, fmt.Errorf("%w: cannot measure the fields other than the diff: %w", ErrInvalidProposal, err)
	}
	return len(line), nil
}

// postAndFlush posts one line to the writer and waits for the flush. posted is
// true once the line is queued, whatever the flush then returned. It is the tail
// of recordDurable for a line with its own size limit, so recordDurable and its
// MaxCheckpointEventBytes check are left as they are.
func (s *Store) postAndFlush(line []byte) (posted bool, err error) {
	select {
	case <-s.closed:
		return false, ErrClosed
	default:
	}
	select {
	case s.events <- [][]byte{line}:
	case <-s.closed:
		return false, ErrClosed
	}
	return true, s.Flush()
}

// marshalProposalLine marshals p as one JSONL line. It does not escape <, > and &
// as \u003c, \u003e and \u0026, as marshalLine does: a diff is full of them, each
// would take six bytes in the line, and the line has a size limit. The line reads
// back to the same value either way.
func marshalProposalLine(p Proposal) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(patchProposedEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypePatchProposed},
		Proposal:  p,
	})
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil // Encode ends the line with a newline
}

// validateProposal applies the rules about one line (design note section 9):
//   - n is 1 or more;
//   - paths, ops, old_paths and after_sha256 have one length, 1 to MaxProposalFiles;
//   - each path is a clean relative slash path (the checkpoint rule,
//     validCheckpointPath);
//   - each op is create, modify, delete or rename, and old_paths[i] is a clean
//     relative slash path exactly for a rename and empty otherwise;
//   - after_sha256[i] is 64 lowercase hex digits, except for a delete, where it is
//     empty;
//   - added and removed are not negative;
//   - diff_bytes equals len(diff) and is at most MaxProposedDiffBytes, and
//     diff_sha256 is the digest of diff;
//   - each overlap is an earlier number: 1 or more and below n;
//   - every string (diff, description, call, paths, old paths and moves) is valid
//     UTF-8: JSON cannot carry anything else byte for byte, so the reader would
//     see other bytes than the writer was given and the digest would not match.
//
// Both RecordPatchProposed and LoadProposals call it, so the rules about what one
// line may contain are the same for writer and reader. They differ in two things
// it does not cover. Only the writer holds the fields other than the diff to
// MaxProposalMetaBytes (a size rule, checked in RecordPatchProposed), and counts
// the rules across lines itself (the number, MaxProposals, MaxProposedTotalBytes);
// the reader puts no limit on a line's length and checks across lines only that
// the numbers rise. A diff over the cap also wraps ErrProposalTooLarge.
func validateProposal(p Proposal) error {
	if p.N < 1 {
		return fmt.Errorf("n %d is not 1 or more", p.N)
	}
	if err := validateProposalUTF8(p); err != nil {
		return err
	}
	n := len(p.Paths)
	if n < 1 || n > MaxProposalFiles {
		return fmt.Errorf("%d paths, want 1 to %d", n, MaxProposalFiles)
	}
	if len(p.Ops) != n || len(p.OldPaths) != n || len(p.AfterSHA256) != n {
		return fmt.Errorf("paths, ops, old_paths and after_sha256 have lengths %d, %d, %d and %d, want one length",
			n, len(p.Ops), len(p.OldPaths), len(p.AfterSHA256))
	}
	for i := range p.Paths {
		if !validCheckpointPath(p.Paths[i]) {
			return fmt.Errorf("change %d: path %q is not a clean relative slash path", i, p.Paths[i])
		}
		switch p.Ops[i] {
		case "create", "modify", "delete", "rename":
		default:
			return fmt.Errorf("change %d: op %q is not create, modify, delete or rename", i, p.Ops[i])
		}
		if isRename := p.Ops[i] == "rename"; isRename != (p.OldPaths[i] != "") {
			return fmt.Errorf("change %d: old_path must be set for a rename and empty otherwise", i)
		}
		if p.OldPaths[i] != "" && !validCheckpointPath(p.OldPaths[i]) {
			return fmt.Errorf("change %d: old_path %q is not a clean relative slash path", i, p.OldPaths[i])
		}
		if p.Ops[i] == "delete" {
			if p.AfterSHA256[i] != "" {
				return fmt.Errorf("change %d: a delete leaves no content, so after_sha256 must be empty", i)
			}
		} else if !isSHA256(p.AfterSHA256[i]) {
			return fmt.Errorf("change %d: after_sha256 must be 64 lowercase hex digits", i)
		}
	}
	if p.Added < 0 || p.Removed < 0 {
		return fmt.Errorf("added %d and removed %d must not be negative", p.Added, p.Removed)
	}
	if p.DiffBytes != len(p.Diff) {
		return fmt.Errorf("diff_bytes %d is not len(diff) %d", p.DiffBytes, len(p.Diff))
	}
	if len(p.Diff) > MaxProposedDiffBytes {
		return fmt.Errorf("%w: diff is %d bytes, limit %d", ErrProposalTooLarge, len(p.Diff), MaxProposedDiffBytes)
	}
	sum := sha256.Sum256([]byte(p.Diff))
	if p.DiffSHA256 != hex.EncodeToString(sum[:]) {
		return errors.New("diff_sha256 is not the digest of diff")
	}
	for _, o := range p.Overlaps {
		if o < 1 || o >= p.N {
			return fmt.Errorf("overlap %d is not an earlier proposal than %d", o, p.N)
		}
	}
	return nil
}

// validateProposalUTF8 returns an error naming the first string field of p that is
// not valid UTF-8. encoding/json replaces each invalid byte with U+FFFD on
// write, so such a field would not read back as it was given.
func validateProposalUTF8(p Proposal) error {
	if !utf8.ValidString(p.Diff) {
		return errors.New("diff is not valid UTF-8")
	}
	if !utf8.ValidString(p.Description) {
		return errors.New("description is not valid UTF-8")
	}
	if !utf8.ValidString(p.Call) {
		return errors.New("call is not valid UTF-8")
	}
	for i := range p.Paths {
		if !utf8.ValidString(p.Paths[i]) {
			return fmt.Errorf("change %d: path is not valid UTF-8", i)
		}
	}
	for i := range p.OldPaths {
		if !utf8.ValidString(p.OldPaths[i]) {
			return fmt.Errorf("change %d: old_path is not valid UTF-8", i)
		}
	}
	for i := range p.Moves {
		if !utf8.ValidString(p.Moves[i]) {
			return fmt.Errorf("move %d is not valid UTF-8", i)
		}
	}
	return nil
}

// LoadProposals reads the patch_proposed events of the session log at path and
// returns them in file order.
//
// A line that is not valid JSON ends the log, as in LoadCheckpoints. Lines have
// no length limit (a tool.completed line is not capped, and a diff is large), and
// lines of any other type are skipped whatever their size. A recognised line that
// breaks a rule returns an error wrapping ErrMalformedSession: one that fails
// validateProposal, or whose number is not above the one before. It is read-only.
// The caller flushes the Store first when it needs events that are still
// buffered. Resume never calls it: this is for the session export and tests.
func LoadProposals(path string) ([]Proposal, error) {
	// #nosec G304 -- path is caller-supplied; containment is the caller's
	// responsibility, matching Store.New, Resume and LoadCheckpoints.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var out []Proposal
	lines := newLineReader(f)
	for {
		line, readErr := lines.Next()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, fmt.Errorf("read session log: %w", readErr)
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var base struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &base) != nil {
			break
		}
		if base.Type != eventTypePatchProposed {
			continue
		}
		var ev patchProposedEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, fmt.Errorf("%w: invalid patch_proposed: %w", ErrMalformedSession, err)
		}
		if err := validateProposal(ev.Proposal); err != nil {
			return nil, fmt.Errorf("%w: proposal %d: %w", ErrMalformedSession, ev.N, err)
		}
		if k := len(out); k > 0 && ev.N <= out[k-1].N {
			return nil, fmt.Errorf("%w: proposal %d does not follow proposal %d", ErrMalformedSession, ev.N, out[k-1].N)
		}
		out = append(out, ev.Proposal)
	}
	return out, nil
}
