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
	// MaxProposalLineBytes is the longest patch_proposed line, newline included:
	// the diff cap plus room for the other fields.
	MaxProposalLineBytes = MaxProposedDiffBytes + 16<<10
	// MaxProposalFiles is the most changes one proposal may list.
	MaxProposalFiles = 100
)

var (
	// ErrInvalidProposal is returned by RecordPatchProposed for input that breaks
	// a rule of validateProposal, or a rule across lines (a number that does not
	// follow the last one). Nothing is written.
	ErrInvalidProposal = errors.New("session: invalid patch proposal")
	// ErrProposalTooLarge is returned, together with ErrInvalidProposal for a
	// diff over MaxProposedDiffBytes and alone for a line over
	// MaxProposalLineBytes, when one proposal is too large to record in full.
	// Nothing is written.
	ErrProposalTooLarge = errors.New("session: patch proposal is too large")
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
// enforce the rules that span lines. It counts only what this Store wrote: a
// shadow run always opens a new, empty session file, so the counts start at zero
// for the file as well.
type proposalState struct {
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
// MaxProposedDiffBytes); ErrProposalTooLarge for a line over MaxProposalLineBytes;
// ErrProposalLimit when MaxProposals or MaxProposedTotalBytes is reached;
// ErrClosed for a closed store; and the flush error otherwise. On an error before
// the flush nothing was written; after ErrClosed or a flush error the line may
// still be on disk, so the Store counts it.
//
// Rules that span lines but need no state, such as an overlap naming a number
// above the proposal's own, are in validateProposal. The caller numbers the
// proposals; the Store only refuses a number that does not go up.
func (s *Store) RecordPatchProposed(p Proposal) error {
	if err := validateProposal(p); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidProposal, err)
	}
	line, err := marshalProposalLine(p)
	if err != nil {
		return err
	}
	if len(line) > MaxProposalLineBytes {
		return fmt.Errorf("%w: line is %d bytes, limit %d", ErrProposalTooLarge, len(line), MaxProposalLineBytes)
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
//   - each overlap is an earlier number: 1 or more and below n.
//
// Both RecordPatchProposed and LoadProposals call it, so the rules about one line
// are the same for writer and reader. A diff over the cap also wraps
// ErrProposalTooLarge.
func validateProposal(p Proposal) error {
	if p.N < 1 {
		return fmt.Errorf("n %d is not 1 or more", p.N)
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
