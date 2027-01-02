package session

// The reading half of the session export (m8-d10, design sections 1.1, 1.4 and
// 1.5): choosing a session, opening its file once, scanning its bytes once, and
// the liveness gate. It returns the facts of a log (sessionScan), not Markdown;
// the document is built from them in a later step.
//
// Nothing here writes. The one file opened is opened read-only, once, after an
// Lstat and checked with SameFile; the second Stat of the liveness gate is made
// on that same open descriptor, never on the path. No function of this file calls
// Resume, HoldsNoTurns, LoadWorktree, LoadProposals, LoadCheckpoints or
// LoadUsageTotals, because each reopens the file by its path and none checks that
// it is the same file (design section 0, "Reading"). The scan applies their
// rules to the bytes it already holds, and the tests run the real readers on the
// same files as agreement controls. Where a rule is a pure function of one line
// (validateProposal, ValidateWorktree, applyCheckpointLine) the scan calls that
// function itself, so the rule cannot drift; none of them opens a file.

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// maxExportFileBytes is the largest session file an export reads, 512 MiB. A
// file over it is refused before any byte is read: the scan holds the file in
// memory, and no single line can pass the cap (the lineReader has no limit of its
// own). It is a variable only so a test can lower it, as syncDirFunc is; no
// production code assigns it.
//
// Peak memory is more than the cap: the file's bytes (one buffer of at most 512
// MiB) plus what the scan decodes from them. A line is decoded into its own
// fields, so a file that is mostly one enormous line is held once as bytes and
// again, at least once, as that line's decoded text; a file that size can need
// about twice the cap or a little more, not the cap alone. A commit line can be
// held a third time while it is checked: applyCommit copies its fields raw and
// then decodes the subject and the kept file names from those copies, so a file
// that is one enormous commit line can need about three times the cap. What a
// commit line costs is linear in its bytes, not in how many file names it lists:
// the list is walked in place and only the names kept (maxCommitFilesEach) are
// decoded (review 4e W1). This bound does not cover assistant.message: every
// element of its tool_calls is decoded and kept as a call, so a line of many
// tiny elements costs well over a hundred bytes per element, many times the
// line's own size (known, not yet bounded; review 4e W1).
var maxExportFileBytes int64 = 512 << 20

// quietPeriod is how long a session file must have gone unmodified before the
// liveness gate lets it be exported (design 1.5). The store flushes on a 500 ms
// ticker, so 120 s is a wide margin on flush lag. It is a heuristic: it rules out
// a writer that wrote lately, not one that is idle. It is a variable only so a
// test can change it; no production code assigns it.
var quietPeriod = 120 * time.Second

// maxFirstPromptBytes is how much of the first prompt the scan keeps: one byte
// more than maxRedactBytes. A value over maxRedactBytes is replaced by a notice
// of its length and never shown (design 2.3), so nothing past this point can
// reach a document, and a hostile log of many short user messages cannot make the
// scan copy or hold more. One byte over, not exactly the cap, so that the text
// kept is itself refused if a reader forgets the FirstPromptCut flag.
const maxFirstPromptBytes = maxRedactBytes + 1

// maxTrackedTypeNames bounds how many distinct unknown line types the scan keeps
// a count for. A hostile file could hold a different type name on every line;
// past this many, further unknown lines are counted in one number
// (sessionScan.UnknownOverflow) and their names are dropped.
const maxTrackedTypeNames = 1024

// maxTypeNameKeyBytes is the longest unknown type name the scan keeps as its own
// map key. A longer name is told apart from others by its sha256 (unknownKey) and
// is not kept, so one enormous name cannot be held several times over. No name is
// ever cut before it is redacted: the scan prepares the whole name once, when it
// is first seen (scanState.countUnknown).
const maxTypeNameKeyBytes = 1 << 10

// maxUnknownTypesListed is how many distinct unknown type names the document
// lists (design 1.4); the rest are only counted.
const maxUnknownTypesListed = 32

// maxUnknownTypeNameBytes cuts a listed unknown type name (design 1.4).
const maxUnknownTypeNameBytes = 64

// sessionFileName is the shape of a session file's name: a UTC timestamp, a dash
// and a 26-character Crockford base32 ULID, then ".jsonl" (design 1.1). Crockford
// leaves out I, L, O and U. It is the only name pattern the export lists or
// opens.
var sessionFileName = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}-[0-9A-HJKMNP-TV-Z]{26}\.jsonl$`)

// minSessionPrefix is the shortest id prefix ResolveSession accepts.
const minSessionPrefix = 8

// reCommitID is the shape a commit line's id must have: a full SHA-1 or SHA-256
// object id in lowercase hex (design 6.1). It is a check of shape only; the export
// never asks git about the id. m8-d9's writer writes the id as given
// (marshalCommit), and git_commit reports a full id, so a line that fails this was
// not written by that pair.
var reCommitID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// Refusals of the export. Each is a reason to show nothing; errors.Is finds them
// through any wrapping. Their messages are the texts of design 1.4 and 1.5.
var (
	// ErrNotSessionFile is returned for an entry that is not a regular file (a
	// symlink, a directory, a FIFO, a device), or that is not the same file after
	// it was opened as before.
	ErrNotSessionFile = errors.New("not a session file")
	// ErrExportTooLarge is returned for a session file over maxExportFileBytes.
	ErrExportTooLarge = errors.New("session file is too large to export")
	// ErrNoTurns is returned for an empty file, and for one in which no valid line
	// is a turn line (design 1.1).
	ErrNoTurns = errors.New("holds no turns")
	// ErrExportChanged is returned when the file's size or modification time
	// differs between the first Stat and the Stat after the scan, or the file is
	// shorter than its first Stat said.
	ErrExportChanged = errors.New("the session file changed while it was read")
	// ErrExportLockHeld is returned when the workspace lock is held: some Kirsch
	// is running, and the lock cannot say which file it writes, so no session of
	// the workspace is shown to be closed.
	ErrExportLockHeld = errors.New("a Kirsch holds this workspace's lock, so no session here can be shown to be closed; end it and export again")
	// ErrExportLockUnknown is the kind of the refusal for a lock that could not be
	// read, a probe that failed, a probe that answered an unknown state, or a
	// platform with no probe. A LiveCheck with no probe or no clock is not this:
	// it is ErrLiveCheckIncomplete.
	ErrExportLockUnknown = errors.New("cannot tell whether a Kirsch is running in this workspace")
	// ErrLiveCheckIncomplete is returned, before the file is opened, for a
	// LiveCheck that lacks its probe or its clock. It is a mistake of the caller,
	// not a state of the lock, and the gate does not run: nothing is exported.
	ErrLiveCheckIncomplete = errors.New("the liveness check is incomplete")
	// ErrExportRecentWrite is the kind of the refusal for a file modified within
	// quietPeriod of the clock reading.
	ErrExportRecentWrite = errors.New("session was written to recently")
	// ErrSessionNotNamed is returned by ResolveSession for an empty argument: the
	// export never picks a session by a guess (design 1.1, Q2).
	ErrSessionNotNamed = errors.New("name a session to export; kirsch session list shows the ids")
	// ErrNoSuchSession is the kind of the error for an argument that is not an id
	// prefix, is too short, or matches no session.
	ErrNoSuchSession = errors.New("no such session")
	// ErrAmbiguousSession is the kind of the error for a prefix that fits more than
	// one session.
	ErrAmbiguousSession = errors.New("ambiguous session id")
)

// refusal is an error with its own message that errors.Is matches to a kind.
type refusal struct {
	kind error
	msg  string
}

// Error returns the refusal's message.
func (r *refusal) Error() string { return r.msg }

// Unwrap returns the kind, so errors.Is(err, kind) is true.
func (r *refusal) Unwrap() error { return r.kind }

// LineError is a refusal that names a line of the log. It wraps
// ErrMalformedSession, and the error of the line's own check when there is one.
// Its message is the text of the design's state table, "line N: ...".
type LineError struct {
	// Line is the 1-based number of the line, counting blank lines.
	Line int
	msg  string
	err  error
}

// Error returns the message, which starts with the line number.
func (e *LineError) Error() string { return e.msg }

// Unwrap returns ErrMalformedSession and the line's own error, when it has one.
func (e *LineError) Unwrap() []error {
	if e.err == nil {
		return []error{ErrMalformedSession}
	}
	return []error{ErrMalformedSession, e.err}
}

// lineErr builds a LineError. wrapped may be nil.
func lineErr(n int, wrapped error, format string, args ...any) *LineError {
	return &LineError{Line: n, msg: fmt.Sprintf(format, args...), err: wrapped}
}

// LiveCheck is what the liveness gate needs from its caller: the probe of the
// workspace lock and the clock (design 1.5). The caller does not Stat the session
// file; the scan makes both Stats itself, on its own descriptor. Both fields are
// required: a LiveCheck with either nil refuses the export with
// ErrLiveCheckIncomplete before anything is probed or opened, since a gate that
// cannot run must not pass.
type LiveCheck struct {
	// Probe reports whether the workspace's lock is held, without taking it. The
	// CLI passes ProbeLock bound to the data root and the workspace.
	Probe func() (LockState, error)
	// Now returns the current time, read once per export.
	Now func() time.Time
}

// PriceFunc prices one model's token counts at the catalog's rates: the cost in
// US dollars and true, or false for a model with no per-token price (a flat-rate
// or unknown one). The CLI passes a function over model.ModelInfo.Cost.
type PriceFunc func(model string, input, output, cacheRead, cacheWrite int64) (usd float64, ok bool)

// ExportOptions are the inputs of Export that are not the file. The document is a
// function of the file's bytes and these (design section 5): Version, Home,
// Workspaces, Price and CatalogFailed, OmitOutput, and whether LiveCheck is set.
type ExportOptions struct {
	// LiveCheck is the liveness gate (design 1.5). Nil means the gate is not run:
	// no probe is called and no clock is read. The comparison of the two Stats
	// runs either way, because it protects the one open, not only the gate.
	LiveCheck *LiveCheck

	// Version is the kirsch version the Summary names. The golden test passes
	// "0.0.0-test".
	Version string
	// Home and Workspaces are the exporting user's home directory and the workspace
	// roots (the CLI passes both the Root and the CanonicalRoot) that the path
	// hiding replaces with "~" and "<workspace>". Empty means skipped.
	Home       string
	Workspaces []string
	// Price prices a model's tokens for the Cost section. Nil means no price list
	// was given and money is not computed. CatalogFailed says the list was not
	// given because the model catalog did not load, which changes the reason the
	// document gives.
	Price         PriceFunc
	CatalogFailed bool
	// OmitOutput leaves every command's output out (--no-output).
	OmitOutput bool

	// afterLstat, afterOpen and afterScan are test seams: afterLstat runs between
	// the Lstat and the open, afterOpen once the file is open and its first Stat is
	// taken, afterScan between the scan and the second Stat. Production code
	// leaves them nil.
	afterLstat func()
	afterOpen  func()
	afterScan  func()
}

// SessionRef names one session chosen by ResolveSession.
type SessionRef struct {
	// ID is the session id, the file name without its extension.
	ID string
	// Path is the session file's path: the session folder joined with a name
	// taken from the folder's own listing.
	Path string
}

// ResolveSession picks the session an id or id prefix names, in the session
// folder of workspace under the data root (design 1.1).
//
// arg is never joined into a path. The folder is listed, the entries whose names
// fit the id pattern are the candidates, and arg is compared with their ids, so
// "../x", an absolute path or a name with a separator can match nothing. arg must
// be made only of 0-9, A-Z, a-z and "-", and at least 8 characters long; it is
// compared in upper case, which is how an id is written. A candidate need not be
// a regular file here: the export's own open refuses one (ErrNotSessionFile).
//
// The errors are ErrSessionNotNamed for an empty arg, and errors that wrap
// ErrNoSuchSession (an arg that is not a prefix, is too short, or fits nothing)
// or ErrAmbiguousSession (a prefix that fits more than one session; the message
// names up to five). It opens no session file and reads neither index.json nor
// the lock.
func ResolveSession(root, workspace, arg string) (SessionRef, error) {
	if arg == "" {
		return SessionRef{}, ErrSessionNotNamed
	}
	for i := 0; i < len(arg); i++ {
		c := arg[i]
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && c != '-' {
			return SessionRef{}, fmt.Errorf("%w: %q is not a session id or the start of one", ErrNoSuchSession, arg)
		}
	}
	if len(arg) < minSessionPrefix {
		return SessionRef{}, fmt.Errorf("%w: %q is too short; give at least %d characters of the id", ErrNoSuchSession, arg, minSessionPrefix)
	}

	dir := SessionDir(root, workspace)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return SessionRef{}, fmt.Errorf("list session folder: %w", err)
	}
	prefix := strings.ToUpper(arg)
	var matches []string
	for _, e := range entries {
		name := e.Name()
		if !sessionFileName.MatchString(name) {
			continue
		}
		if id := strings.TrimSuffix(name, sessionFileExt); strings.HasPrefix(id, prefix) {
			matches = append(matches, id)
		}
	}
	switch len(matches) {
	case 0:
		return SessionRef{}, fmt.Errorf("%w: no session matches %q", ErrNoSuchSession, arg)
	case 1:
		return SessionRef{ID: matches[0], Path: filepath.Join(dir, matches[0]+sessionFileExt)}, nil
	}
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	shown := matches
	if len(shown) > 5 {
		shown = shown[:5]
	}
	msg := strings.Join(shown, ", ")
	if more := len(matches) - len(shown); more > 0 {
		msg += fmt.Sprintf(" and %d more", more)
	}
	return SessionRef{}, fmt.Errorf("%w: %q matches %d sessions: %s", ErrAmbiguousSession, arg, len(matches), msg)
}

// openRegular opens the session file at path for reading, once, and returns it
// with its first Stat. It Lstats the path first, opens it with exportOpenFlags
// (O_NONBLOCK, so a FIFO swapped in after the Lstat cannot block the open, and
// O_NOFOLLOW where the platform has it, so a symlink swapped in after the Lstat is
// refused by the open itself), Stats the open file and requires it to be a regular
// file and the same file the Lstat saw, the pattern of OpenCheckpointCopy. Anything
// else returns an error that matches ErrNotSessionFile; one caused by a failed Stat
// or a refused link also wraps that cause. The caller closes the file.
//
// afterLstat is a test seam: when not nil it runs between the Lstat and the open,
// the window a swap of the path would use. Production callers pass nil.
func openRegular(path string, afterLstat func()) (*os.File, os.FileInfo, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, ErrNotSessionFile
	}
	if afterLstat != nil {
		afterLstat()
	}
	// #nosec G304 -- path is a name taken from the session folder's own listing
	// (ResolveSession and ListSessions) or a test's temp folder; the Lstat above,
	// O_NOFOLLOW and the SameFile check below refuse anything but the regular file
	// listed.
	f, err := os.OpenFile(path, exportOpenFlags, 0)
	if err != nil {
		// A link at the path makes an O_NOFOLLOW open fail with ELOOP (EMLINK on
		// FreeBSD): it is a refusal of the kind of file, not an I/O failure.
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
			return nil, nil, fmt.Errorf("%w: %w", ErrNotSessionFile, err)
		}
		return nil, nil, err
	}
	after, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%w: stat of the open file: %w", ErrNotSessionFile, err)
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) {
		_ = f.Close()
		return nil, nil, ErrNotSessionFile
	}
	return f, after, nil
}

// readExactly reads size bytes from f into a new slice. A file that turns out
// shorter than its Stat said was truncated while it was read, which is
// ErrExportChanged.
func readExactly(f *os.File, size int64) ([]byte, error) {
	data := make([]byte, size)
	if _, err := io.ReadFull(f, data); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, ErrExportChanged
		}
		return nil, fmt.Errorf("read session log: %w", err)
	}
	return data, nil
}

// validate returns ErrLiveCheckIncomplete, naming the missing field, for a
// LiveCheck with no probe or no clock, and nil otherwise.
func (lc *LiveCheck) validate() error {
	switch {
	case lc.Probe == nil:
		return fmt.Errorf("%w: no lock probe was given", ErrLiveCheckIncomplete)
	case lc.Now == nil:
		return fmt.Errorf("%w: no clock was given", ErrLiveCheckIncomplete)
	}
	return nil
}

// probeLock runs the lock probe of the gate and turns its answer into a refusal:
// nil only for LockFree with no error. A held lock refuses every session of the
// workspace, and a lock that cannot be read refuses too (design 1.5): the
// export never labels a lock state "unknown" and goes on.
func (lc *LiveCheck) probeLock() error {
	unknown := func(reason string) error {
		return &refusal{kind: ErrExportLockUnknown, msg: fmt.Sprintf("%s (%s)", ErrExportLockUnknown.Error(), reason)}
	}
	state, err := lc.Probe() // never nil: scanSession checks the LiveCheck first
	if err != nil {
		return unknown(err.Error())
	}
	switch state {
	case LockFree:
		return nil
	case LockHeld:
		return ErrExportLockHeld
	default:
		return unknown("the lock state is unknown")
	}
}

// durationText writes d for the recent-write refusal: whole minutes as "N
// minutes", other whole seconds as "N seconds", anything else as Go writes it.
func durationText(d time.Duration) string {
	switch {
	case d >= time.Minute && d%time.Minute == 0:
		if d == time.Minute {
			return "1 minute"
		}
		return fmt.Sprintf("%d minutes", int(d/time.Minute))
	case d%time.Second == 0:
		return fmt.Sprintf("%d seconds", int(d/time.Second))
	default:
		return d.String()
	}
}

// scanSession opens the session file at path once and returns the facts of its
// log, after the state table of design 1.4 and, when opts.LiveCheck is set, the
// liveness gate of 1.5. It is the one place a session file is read for export.
//
// In order: the check of the LiveCheck's own fields (ErrLiveCheckIncomplete); the
// gate's first lock probe (a held lock refuses every session of the
// workspace, an unreadable one refuses too); Lstat, open and Stat (ErrNotSessionFile);
// the size cap (ErrExportTooLarge); one read of at most the first Stat's size and
// one scan of those bytes; the "holds a turn" check (ErrNoTurns); the quiet
// period against the first Stat's modification time and the clock reading taken
// right after that Stat (a modification time in the future counts as recent); the
// second Stat on the same open descriptor, whose size and modification time must
// equal the first's (ErrExportChanged); and the second lock probe. A line-level
// refusal is a *LineError wrapping ErrMalformedSession. The path is never
// stat-ed again after the open, so a swap of the path cannot be what is judged.
//
// It writes nothing and runs no process. The id in a refusal message is the file
// name without its extension.
func scanSession(path string, opts ExportOptions) (*sessionScan, error) {
	id := strings.TrimSuffix(filepath.Base(path), sessionFileExt)
	lc := opts.LiveCheck
	if lc != nil {
		// Before anything is probed or opened: a gate that cannot run is the
		// caller's mistake, and it is named as one.
		if err := lc.validate(); err != nil {
			return nil, err
		}
		if err := lc.probeLock(); err != nil {
			return nil, err
		}
	}

	f, first, err := openRegular(path, opts.afterLstat)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if opts.afterOpen != nil {
		opts.afterOpen()
	}
	if first.Size() > maxExportFileBytes {
		return nil, ErrExportTooLarge
	}
	var now time.Time
	if lc != nil {
		now = lc.Now()
	}

	data, err := readExactly(f, first.Size())
	if err != nil {
		return nil, err
	}
	sc, err := scanBytes(data, redactOptions{Home: opts.Home, Workspaces: opts.Workspaces})
	if err != nil {
		return nil, err
	}
	if !sc.HoldsTurnValid {
		return nil, ErrNoTurns
	}
	if opts.afterScan != nil {
		opts.afterScan()
	}

	// The quiet period comes before the comparison of the two Stats, in the order
	// of design 1.5.
	if lc != nil && now.Sub(first.ModTime()) < quietPeriod {
		return nil, &refusal{
			kind: ErrExportRecentWrite,
			msg:  fmt.Sprintf("session %s was written to less than %s ago; it may still be open", id, durationText(quietPeriod)),
		}
	}
	second, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: stat of the open file: %w", ErrExportChanged, err)
	}
	if second.Size() != first.Size() || !second.ModTime().Equal(first.ModTime()) {
		return nil, ErrExportChanged
	}
	if lc != nil {
		// A lock free at the first probe and held now means a Kirsch started
		// during the read.
		if err := lc.probeLock(); err != nil {
			return nil, err
		}
	}
	return sc, nil
}

// sessionScan is the facts of one session log, derived from one pass over its
// bytes. It holds no Markdown, and every string but one is what the log held:
// whatever shows one cleans, redacts and fences it first. The exception is the
// unknown type names (Unknown), which the scan prepares itself, because a name can
// be far longer than what the scan may keep and must be redacted whole before it
// is cut (design 3.3, review 4c-2f C-1).
// Content that the document never shows is not kept (a thinking block, a
// compaction summary); a tool result's content is kept only for the tools whose
// results the document reads (keepsResult).
type sessionScan struct {
	// Size is the number of bytes scanned; Lines the number of lines, blank ones
	// included.
	Size  int64
	Lines int
	// HoldsTurn is the rule of HoldsNoTurns, negated: true when some line is not
	// one of model_changed, agent_changed, worktree, hook_ran and read_only, and a
	// line that is not valid JSON counts as another type. So a torn final line makes
	// it true. ListSessions uses it to hide a file with no turn.
	HoldsTurn bool
	// HoldsTurnValid is the same rule over the valid lines only. The export refuses
	// a file for which it is false (ErrNoTurns): a file of choice lines and a torn
	// tail has no turn to show.
	HoldsTurnValid bool
	// Torn reports that the final line is not valid JSON and nothing follows it;
	// TornBytes is the number of bytes from the start of that line to the end of the
	// file, which the scan ignored.
	Torn      bool
	TornBytes int

	// Turns holds one entry per turn.started line, in order.
	Turns []scanTurn
	// StrayCompleted counts turn.completed lines with no open turn to close.
	StrayCompleted int
	// Prompts is the number of prompts: a user.message that is the first since the
	// last turn.started (or the first of the file) starts one, and the messages
	// after it in the same turn are merged into it. FirstPrompt is the text of the
	// first prompt, its messages joined with no separator, as encodeUserAppend does.
	//
	// FirstPrompt holds at most maxFirstPromptBytes of that text: a value over
	// maxRedactBytes is never shown (design 2.3), so the scan stops collecting one
	// byte past it. FirstPromptBytes is the true length of the prompt, and
	// FirstPromptCut is true when FirstPrompt holds less than that. Read the text
	// through firstPromptText, which says "too large" for a cut prompt.
	Prompts          int
	FirstPrompt      string
	FirstPromptBytes int
	FirstPromptCut   bool

	// Calls holds every tool call, in file order, each with its result when the
	// log has one.
	Calls []scanCall
	// LastAssistant is the last assistant.message of the file, nil when none.
	// UserAfterReply is true when a user.message follows it: the log then ends
	// before the reply to that prompt, and LastAssistant is an earlier turn's.
	LastAssistant  *scanAssistant
	UserAfterReply bool

	// Models are the model_changed lines in order; Fallbacks the fallback_used
	// lines; Agent the last agent_changed line, nil when none; Worktree the last
	// worktree line (ValidateWorktree has accepted every one), nil when none.
	Models    []modelChangedEvent
	Fallbacks []fallbackUsedEvent
	Agent     *agentChangedEvent
	Worktree  *WorktreeRecord

	// Proposals are the patch_proposed lines, each checked by validateProposal
	// (its digest included) and numbered in rising order. Checkpoints are the
	// checkpoint and undo lines folded as LoadCheckpoints folds them.
	Proposals   []Proposal
	Checkpoints []Checkpoint

	// Events are the lines of the Session events section, in order: nudge, undo,
	// read_only, hook_ran, approval.scope_granted, approval.scopes_cleared and
	// compaction.applied (its summary dropped).
	Events []scanEvent

	// Usage is the sums LoadUsageTotals gives for the file. Segments split the
	// usage lines by the model named before them, for the cost section.
	Usage    UsageTotals
	Segments []usageSegment

	// Commits are the first maxCommits commit lines (m8-d9), in file order, each
	// checked for shape by applyCommit; CommitCount is the number of commit lines in
	// the file, every one of them checked, kept or not. The Commits section exists
	// only when CommitCount is above zero (design 6.1).
	Commits     []scanCommit
	CommitCount int

	// Unknown holds one entry per distinct raw unknown type name (unknownKey): the
	// name as it will be listed, already cleaned, redacted whole with the options
	// the scan was given and only then cut at maxUnknownTypeNameBytes, its line
	// count, and what preparing it did. UnknownOverflow counts the unknown lines
	// whose name was not tracked because maxTrackedTypeNames names were.
	// unknownTypes merges and lists them. The scan is never serialised; the tag
	// only keeps encoding/json, which cannot write a map with struct keys, from
	// failing on a scan a test marshals to look for kept text.
	Unknown         map[unknownKey]*unknownType `json:"-"`
	UnknownOverflow int
}

// unknownKey identifies one distinct raw unknown type name. A name of at most
// maxTypeNameKeyBytes is its own key (long false, sum zero). A longer name is
// keyed by the sha256 of the whole name (long true, name empty), so it is not
// kept, yet two different long names are not merged and one name on many lines
// is prepared once. The flag keeps a short name from ever equalling a digest key.
type unknownKey struct {
	name string
	long bool
	sum  [sha256.Size]byte
}

// newUnknownKey returns the key of the raw name raw. The digest of a long name is
// taken in fixed-size pieces through a stack buffer, so a name of hundreds of MiB
// is not copied whole to be hashed.
func newUnknownKey(raw string) unknownKey {
	if len(raw) <= maxTypeNameKeyBytes {
		return unknownKey{name: raw}
	}
	h := sha256.New()
	var buf [4096]byte
	for i := 0; i < len(raw); {
		n := copy(buf[:], raw[i:])
		_, _ = h.Write(buf[:n]) // a hash.Hash's Write never fails
		i += n
	}
	k := unknownKey{long: true}
	h.Sum(k.sum[:0])
	return k
}

// String summarises the scan as counts, so a test that prints a scan on failure
// (with %v or %+v) prints a line, not every prompt, call and 200 KiB result it
// holds. It names no content.
func (sc *sessionScan) String() string {
	if sc == nil {
		return "<nil scan>"
	}
	return fmt.Sprintf("scan{size %d, lines %d, turns %d, prompts %d (first %d bytes), calls %d, torn %t}",
		sc.Size, sc.Lines, len(sc.Turns), sc.Prompts, sc.FirstPromptBytes, len(sc.Calls), sc.Torn)
}

// scanTurn is one turn.started line and what closed it.
type scanTurn struct {
	// Number is the turn number the line recorded.
	Number int
	// Done reports that a turn.completed closed the turn; Status is its status
	// ("success", "cancelled" or "error" when the writer wrote one of them).
	Done   bool
	Status string
}

// scanCall is one tool call of an assistant.message.
type scanCall struct {
	// Seq is the call's position among all calls of the file, from 1.
	Seq int
	// ID, Tool and Input are the call as the line recorded it.
	ID    string
	Tool  string
	Input json.RawMessage
	// Turn is the number of the turn open when the call was made, 0 for none; Line
	// is the line of the assistant.message.
	Turn int
	Line int
	// Result is the call's tool.completed, nil when the log ends before one.
	Result *scanResult
}

// String summarises the call without its input or its result's content, for the
// same reason as sessionScan.String.
func (c scanCall) String() string {
	res := "no result"
	if c.Result != nil {
		res = fmt.Sprintf("result ok %t, %d content bytes, kept %t", c.Result.OK, c.Result.ContentBytes, c.Result.ContentKept)
	}
	return fmt.Sprintf("call{seq %d, tool %q, turn %d, line %d, %d input bytes, %s}", c.Seq, c.Tool, c.Turn, c.Line, len(c.Input), res)
}

// scanResult is the tool.completed paired with a call.
type scanResult struct {
	// OK is false for a failed result. Truncated is the line's own flag.
	OK        bool
	Truncated bool
	// Content is the result's text, kept only for run_command and apply_patch
	// (ContentKept); ContentBytes is its length either way.
	Content      string
	ContentKept  bool
	ContentBytes int
	// Line is the line of the tool.completed.
	Line int
}

// scanAssistant is an assistant.message as the final report needs it.
type scanAssistant struct {
	// Text is the message's text; Calls the number of tool calls it made; Line its
	// line.
	Text  string
	Calls int
	Line  int
}

// scanEvent is one line of the Session events section.
type scanEvent struct {
	// Line and Turn are the line and the turn open at it (0 for none); Type is
	// the line's type.
	Line int
	Turn int
	Type string
	// Data is the decoded line: nudgeEvent, undoEvent, readOnlyEvent, hookRanEvent,
	// approvalScopeGrantedEvent, approvalScopesClearedEvent or
	// compactionAppliedEvent (with Summary emptied).
	Data any
}

// scanCommit is one commit line as the Commits section needs it. Its strings are
// what the line held; the section cleans, redacts and cuts them before it shows
// them, and treats the file names as data, never as paths to be trusted.
type scanCommit struct {
	// Line is the line of the commit record; Turn the turn number it recorded.
	Line int
	Turn int
	// ID is the object id, already checked against reCommitID; Subject the
	// recorded subject.
	ID      string
	Subject string
	// Files holds at most maxCommitFilesEach of the recorded names, in order;
	// FileCount is how many names the line held.
	Files     []string
	FileCount int
}

// usageSegment is the usage lines written while one model_changed line was the
// last one before them.
type usageSegment struct {
	// Model is the index into sessionScan.Models of that model_changed line, -1 for
	// usage lines before any.
	Model int
	// TurnCalls and the four sums are over the turn calls of the segment.
	TurnCalls  int
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
	// The Compaction fields are over the compaction calls, which are not priced.
	CompactionCalls      int
	CompactionInput      int64
	CompactionOutput     int64
	CompactionCacheRead  int64
	CompactionCacheWrite int64
}

// unknownType is one unknown line type and how many lines had it.
type unknownType struct {
	// Name is the name after clean, redact and cut: safe to write as it is.
	Name  string
	Count int
	// Shortened is the number of backtick runs the cleaning shortened in the raw
	// names that merged into this one, TooLarge how many of them were over
	// maxRedactBytes and are shown as the notice, and Hits the values each
	// redaction rule replaced in them. Each raw name counts once, however many
	// lines held it; the caller adds them to the notes when it lists the name.
	Shortened int
	TooLarge  int
	Hits      ruleHits
}

// add folds the counts of o, another raw name that came to the same listed text,
// into u.
func (u *unknownType) add(o *unknownType) {
	u.Count += o.Count
	u.Shortened += o.Shortened
	u.TooLarge += o.TooLarge
	for i := range o.Hits {
		u.Hits[i] += o.Hits[i]
	}
}

// unknownTypes returns the unknown line types for the document: the names the
// scan prepared (cleaned, redacted whole and only then cut at 64 bytes, the fixed
// order of design 3.3), with the raw names that came to the same text merged and
// their counts summed, sorted, and the first 32 listed. moreNames is how many
// further distinct names there were and moreLines how many lines they and the
// untracked overflow held. It prepares nothing itself.
func (sc *sessionScan) unknownTypes() (listed []unknownType, moreNames, moreLines int) {
	merged := make(map[string]*unknownType, len(sc.Unknown))
	for _, raw := range sc.Unknown {
		u := merged[raw.Name]
		if u == nil {
			u = &unknownType{Name: raw.Name}
			merged[raw.Name] = u
		}
		u.add(raw)
	}
	names := make([]string, 0, len(merged))
	for name := range merged {
		names = append(names, name)
	}
	sort.Strings(names)
	for i, name := range names {
		if i < maxUnknownTypesListed {
			listed = append(listed, *merged[name])
			continue
		}
		moreNames++
		moreLines += merged[name].Count
	}
	return listed, moreNames, moreLines + sc.UnknownOverflow
}

// keepsResult reports whether the scan keeps the content of a result of tool: the
// document reads a command's output and an apply_patch result's text, and shows
// the content of no other tool.
func keepsResult(tool string) bool {
	return tool == "run_command" || tool == "apply_patch"
}

// scanState is what the scan carries from line to line.
type scanState struct {
	sc *sessionScan
	// line is the number of the line being applied.
	line int
	// curTurn is the number of the open turn; inPrompt is true from a user.message
	// until the next turn.started.
	curTurn  int
	inPrompt bool
	// pending maps the ids of the most recent assistant.message's calls to their
	// index in sc.Calls; Resume's rule (resume.go:132-135).
	pending map[string]int
	// curModel is the index of the last model_changed line, -1 before any.
	curModel int
	// cpIndex is applyCheckpointLine's seq-to-position map.
	cpIndex map[int]int
	// convLen and lastUser follow the length of the conversation Resume would
	// build, and whether its last message is a user message, only to check a
	// compaction.applied range as Resume does.
	convLen  int
	lastUser bool
	// prompt collects the first prompt, up to maxFirstPromptBytes; scanBytes
	// turns it into sessionScan.FirstPrompt at the end.
	prompt []byte
	// ro is the redaction's options, for the unknown type names the scan
	// prepares (countUnknown).
	ro redactOptions
}

// scanBytes scans the bytes of a session log once, in order, and returns its
// facts, or the first refusal of the state table of design 1.4: a line that is
// not valid JSON with more lines after it; a line whose v is not 1; a recognised
// line that does not decode or breaks a rule across lines. A final line that is
// not valid JSON, with nothing but blank lines after it, ends the scan and is
// reported as Torn, not refused: the same boundary Resume and repair use. An
// unknown type is counted and skipped; assistant.delta, a UI replay line, is
// skipped without a count.
//
// ro is the redaction's options. The scan uses them only to prepare the unknown
// type names it lists (countUnknown), so a caller that renders the scan must pass
// the same options to the render (Export passes opts.Home and opts.Workspaces to
// both).
//
// It does not check the size, the file or the gate; scanSession and ListSessions
// do, and the file's bytes are all it reads.
func scanBytes(data []byte, ro redactOptions) (*sessionScan, error) {
	sc := &sessionScan{Size: int64(len(data)), Unknown: make(map[unknownKey]*unknownType)}
	st := &scanState{sc: sc, curModel: -1, cpIndex: make(map[int]int), ro: ro}

	for pos := 0; pos < len(data); {
		start := pos
		var raw []byte
		if i := bytes.IndexByte(data[pos:], '\n'); i < 0 {
			raw, pos = data[pos:], len(data)
		} else {
			raw, pos = data[pos:pos+i], pos+i+1
		}
		st.line++
		sc.Lines = st.line
		raw = bytes.TrimSuffix(raw, []byte("\r"))
		sc.noteHoldsTurn(raw)

		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		if !json.Valid(line) {
			if len(bytes.TrimSpace(data[pos:])) > 0 {
				return nil, lineErr(st.line, nil, "line %d is not valid JSON and the log continues after it", st.line)
			}
			sc.Torn = true
			sc.TornBytes = len(data) - start
			break
		}
		if err := st.apply(line); err != nil {
			return nil, err
		}
	}
	sc.FirstPrompt = string(st.prompt)
	return sc, nil
}

// firstPromptText returns the first prompt as the document and the listing show
// it: cleaned and redacted by prepareText, or, when the prompt was cut by the
// scan, the notice of a value too large to show with the prompt's true length. It
// never returns text of a prompt over maxRedactBytes. notes (nil is allowed) gets
// the totals, as for prepareText.
func (sc *sessionScan) firstPromptText(opts redactOptions, notes *exportNotes) (string, textInfo) {
	if sc.FirstPromptCut {
		if notes != nil {
			notes.valuesTooLarge++
		}
		return valueTooLargeNotice(sc.FirstPromptBytes), textInfo{TooLarge: true}
	}
	return prepareText(sc.FirstPrompt, opts, notes)
}

// noteHoldsTurn applies the rule of HoldsNoTurns to one line (its "\n" and "\r"
// already removed, as the lineReader removes them): a non-empty line whose type
// cannot be read, or that is not one of the five choice and hook types, makes the
// file hold a turn. It reads the line exactly as HoldsNoTurns does, whitespace
// included, so the two agree on every file.
func (sc *sessionScan) noteHoldsTurn(raw []byte) {
	if sc.HoldsTurn || len(raw) == 0 {
		return
	}
	var base struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &base) != nil || !isNoTurnType(base.Type) {
		sc.HoldsTurn = true
	}
}

// isNoTurnType reports whether typ is one of the five types that do not make a
// file hold a turn (the list of HoldsNoTurns).
func isNoTurnType(typ string) bool {
	switch typ {
	case eventTypeModelChanged, eventTypeAgentChanged, eventTypeWorktree, eventTypeHookRan, eventTypeReadOnly:
		return true
	}
	return false
}

// decodeLine unmarshals line into dst and turns a failure into the line error of
// the state table: a recognised type whose line fails to decode.
func (st *scanState) decodeLine(line []byte, typ string, dst any) error {
	if err := json.Unmarshal(line, dst); err != nil {
		return lineErr(st.line, err, "line %d: invalid %s: %v", st.line, typ, err)
	}
	return nil
}

// event appends one entry of the Session events section.
func (st *scanState) event(typ string, data any) {
	st.sc.Events = append(st.sc.Events, scanEvent{Line: st.line, Turn: st.curTurn, Type: typ, Data: data})
}

// apply folds one valid-JSON line into the scan.
func (st *scanState) apply(line []byte) error {
	sc := st.sc
	var base baseEvent
	if err := json.Unmarshal(line, &base); err != nil {
		return lineErr(st.line, err, "line %d: not a session record (a JSON object with a number v and a string type)", st.line)
	}
	if base.Version != eventVersion {
		return lineErr(st.line, nil, "line %d: unsupported schema version", st.line)
	}
	if !isNoTurnType(base.Type) {
		sc.HoldsTurnValid = true
	}

	switch base.Type {
	case eventTypeUserMessage:
		var e userMessageEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		sc.UserAfterReply = true
		if !st.inPrompt {
			st.inPrompt = true
			sc.Prompts++
		}
		if sc.Prompts == 1 {
			// Appended to a buffer and only up to the bound: a string built by +=
			// copies everything so far at every message, which is quadratic in the
			// size of a hostile first turn.
			sc.FirstPromptBytes += len(e.Content)
			if room := maxFirstPromptBytes - len(st.prompt); room > 0 {
				st.prompt = append(st.prompt, e.Content[:min(room, len(e.Content))]...)
			}
			sc.FirstPromptCut = sc.FirstPromptBytes > maxFirstPromptBytes
		}
		if !st.lastUser {
			st.convLen++
		}
		st.lastUser = true

	case eventTypeAssistantThinking:
		var e assistantThinkingEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		st.convLen++
		st.lastUser = false

	case eventTypeAssistantMessage:
		var e assistantMessageEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		if e.Content == "" && len(e.ToolCalls) == 0 {
			return lineErr(st.line, nil, "line %d: assistant.message has no content or tool_calls", st.line)
		}
		st.pending = make(map[string]int, len(e.ToolCalls))
		for _, tc := range e.ToolCalls {
			sc.Calls = append(sc.Calls, scanCall{
				Seq: len(sc.Calls) + 1, ID: tc.ID, Tool: tc.Tool, Input: tc.Input, Turn: st.curTurn, Line: st.line,
			})
			st.pending[tc.ID] = len(sc.Calls) - 1
		}
		sc.LastAssistant = &scanAssistant{Text: e.Content, Calls: len(e.ToolCalls), Line: st.line}
		sc.UserAfterReply = false
		st.convLen++
		st.lastUser = false

	case eventTypeToolCompleted:
		return st.applyToolCompleted(line)

	case eventTypeCompactionApplied:
		var e compactionAppliedEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		// Resume's range rule (applyCompaction), over a count of the messages it
		// would hold; the summary is never kept.
		if e.ReplacedFrom < 0 || e.ReplacedTo < e.ReplacedFrom || e.ReplacedFrom >= st.convLen || e.ReplacedTo >= st.convLen {
			return lineErr(st.line, nil, "line %d: compaction.applied range [%d,%d] is invalid for %d messages", st.line, e.ReplacedFrom, e.ReplacedTo, st.convLen)
		}
		if e.ReplacedTo+1 >= st.convLen {
			st.lastUser = false // the summary is the last message, and it is the assistant's
		}
		st.convLen -= e.ReplacedTo - e.ReplacedFrom
		e.Summary = ""
		st.event(base.Type, e)

	case eventTypeAssistantDelta:
		// A UI replay line; never a source of truth (resume.go:170-172).

	case eventTypeTurnStarted:
		var e turnStartedEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		sc.Turns = append(sc.Turns, scanTurn{Number: e.Turn})
		st.curTurn = e.Turn
		st.inPrompt = false

	case eventTypeTurnCompleted:
		var e turnCompletedEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		if n := len(sc.Turns); n > 0 && !sc.Turns[n-1].Done {
			sc.Turns[n-1].Done, sc.Turns[n-1].Status = true, e.Status
		} else {
			sc.StrayCompleted++
		}

	case eventTypeUsage:
		var e usageEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		st.addUsage(e)

	case eventTypeModelChanged:
		var e modelChangedEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		sc.Models = append(sc.Models, e)
		st.curModel = len(sc.Models) - 1

	case eventTypeFallbackUsed:
		var e fallbackUsedEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		sc.Fallbacks = append(sc.Fallbacks, e)

	case eventTypeAgentChanged:
		var e agentChangedEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		sc.Agent = &e

	case eventTypeWorktree:
		var e worktreeEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		rec := WorktreeRecord{Name: e.Name, Path: e.Path, Branch: e.Branch, Base: e.Base, Created: e.Created}
		// LoadWorktree does not apply ValidateWorktree on read; the export does, and
		// shows nothing of a record it refuses (not even the error, which quotes the
		// path).
		if ValidateWorktree(rec) != nil {
			return lineErr(st.line, nil, "line %d: invalid worktree record", st.line)
		}
		sc.Worktree = &rec

	case eventTypeHookRan:
		var e hookRanEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		st.event(base.Type, e)

	case eventTypeReadOnly:
		var e readOnlyEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		st.event(base.Type, e)

	case eventTypeNudge:
		var e nudgeEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		st.event(base.Type, e)

	case eventTypeApprovalScopeGranted:
		var e approvalScopeGrantedEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		st.event(base.Type, e)

	case eventTypeApprovalScopesCleared:
		var e approvalScopesClearedEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		st.event(base.Type, e)

	case eventTypeCheckpoint, eventTypeUndo:
		// The rules of LoadCheckpoints, by its own per-line function: it opens no
		// file. Its errors already wrap ErrMalformedSession.
		if _, err := applyCheckpointLine(line, &sc.Checkpoints, st.cpIndex); err != nil {
			return lineErr(st.line, err, "line %d: %s", st.line, strings.TrimPrefix(err.Error(), ErrMalformedSession.Error()+": "))
		}
		if base.Type == eventTypeUndo {
			var e undoEvent
			if err := st.decodeLine(line, base.Type, &e); err != nil {
				return err
			}
			st.event(base.Type, e)
		}

	case eventTypePatchProposed:
		var e patchProposedEvent
		if err := st.decodeLine(line, base.Type, &e); err != nil {
			return err
		}
		if err := validateProposal(e.Proposal); err != nil {
			return lineErr(st.line, err, "line %d: proposal %d: %v", st.line, e.N, err)
		}
		if k := len(sc.Proposals); k > 0 && e.N <= sc.Proposals[k-1].N {
			return lineErr(st.line, nil, "line %d: proposal %d does not follow proposal %d", st.line, e.N, sc.Proposals[k-1].N)
		}
		sc.Proposals = append(sc.Proposals, e.Proposal)

	case eventTypeCommit:
		return st.applyCommit(line)

	default:
		st.countUnknown(base.Type)
	}
	return nil
}

// countUnknown counts one line of an unknown type whose raw name is raw. The first
// time a name is seen it is prepared from the whole raw name, in the fixed order
// of design 3.3: cleaned, redacted whole and only then cut at
// maxUnknownTypeNameBytes. Nothing is cut before the redaction, so a secret that a
// cut would have shortened below a rule's minimum, or whose end a cut would have
// removed, is already gone (review 4c-2f C-1). A name over maxRedactBytes becomes
// the fixed notice, as every value does. Once maxTrackedTypeNames distinct names
// are tracked, a new name is only counted in UnknownOverflow, never prepared.
//
// The cost is one preparation per distinct tracked name, linear in that name, and
// for a name over maxTypeNameKeyBytes one sha256 per line, linear in bytes the
// scan already holds; the memory kept is at most maxTrackedTypeNames keys of 1 KiB
// and prepared names of 64 bytes.
func (st *scanState) countUnknown(raw string) {
	sc := st.sc
	key := newUnknownKey(raw)
	if u := sc.Unknown[key]; u != nil {
		u.Count++
		return
	}
	if len(sc.Unknown) >= maxTrackedTypeNames {
		sc.UnknownOverflow++
		return
	}
	text, info := prepareText(raw, st.ro, nil)
	u := &unknownType{Name: cutAtRune(text, maxUnknownTypeNameBytes), Count: 1, Shortened: info.Shortened, Hits: info.Hits}
	if info.TooLarge {
		u.TooLarge = 1
	}
	sc.Unknown[key] = u
}

// applyCommit checks one commit line (m8-d9, design 6.1) for shape and keeps its
// facts, within maxCommits lines and maxCommitFilesEach names a line.
//
// The shape is the one marshalCommit writes, and nothing more is asked of it: turn
// is present and a whole number (the writer's int); id is a string of 40 or 64
// lowercase hex digits; subject is a string; files is a list whose every element
// is a string (the writer always writes a list, empty rather than null). A key
// that is absent or null fails, so a hand-made line cannot pass by leaving a field
// out. A line that fails is refused like any recognised line that does not decode:
// a *LineError wrapping ErrMalformedSession, whose message names the field and
// quotes nothing of the line. The values themselves (the subject's words, a name
// with a backslash, a name cut at 512 bytes, a control character) are not judged:
// they are data the section cleans, redacts and cuts. Every commit line is checked,
// including those past maxCommits, which are only counted.
//
// The rule differs from Resume and repair on purpose: both ignore a commit line
// whatever it holds, while the export refuses one that is not the writer's shape
// (the restrictive reading, as for an invalid worktree record).
func (st *scanState) applyCommit(line []byte) error {
	sc := st.sc
	var raw struct {
		Turn    json.RawMessage `json:"turn"`
		ID      json.RawMessage `json:"id"`
		Subject json.RawMessage `json:"subject"`
		Files   json.RawMessage `json:"files"`
	}
	if err := st.decodeLine(line, eventTypeCommit, &raw); err != nil {
		return err
	}
	bad := func(what string) error {
		return lineErr(st.line, nil, "line %d: invalid commit record: %s", st.line, what)
	}
	var c scanCommit
	if !jsonStarts(raw.Turn, '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9') || json.Unmarshal(raw.Turn, &c.Turn) != nil {
		return bad("turn is not a whole number")
	}
	if !jsonStarts(raw.ID, '"') || json.Unmarshal(raw.ID, &c.ID) != nil || !reCommitID.MatchString(c.ID) {
		return bad("id is not 40 or 64 lowercase hex digits")
	}
	if !jsonStarts(raw.Subject, '"') || json.Unmarshal(raw.Subject, &c.Subject) != nil {
		return bad("subject is not a string")
	}
	// files is walked in place, not decoded into a slice of its elements: a list of
	// N elements decoded that way costs a slice header and an allocation per element
	// whatever the cap, so one line of tiny elements could need many times the
	// file's size (review 4e W1). Only the names kept are decoded.
	keep := len(sc.Commits) < maxCommits
	takeNames := 0
	if keep {
		takeNames = maxCommitFilesEach
	}
	n, ok := eachJSONString(raw.Files, takeNames, func(el []byte) bool {
		var name string
		if json.Unmarshal(el, &name) != nil {
			return false
		}
		c.Files = append(c.Files, name)
		return true
	})
	if !ok {
		return bad("files is not a list of strings")
	}
	sc.CommitCount++
	if keep {
		c.Line, c.FileCount = st.line, n
		sc.Commits = append(sc.Commits, c)
	}
	return nil
}

// eachJSONString walks raw, a JSON value as json.RawMessage holds it, and reports
// whether it is a list whose every element is a string. It calls take with the raw
// bytes of each of the first limit elements (quotes and escapes included, a
// sub-slice of raw, not a copy) and returns how many elements the list holds. A
// take that returns false, an absent value, null, any other kind of value and any
// element that is not a string make it return false.
//
// raw must come from a json.Unmarshal that succeeded, which has checked the whole
// line as JSON: the walk relies on that for the inside of a string (it skips the
// byte after each backslash and ends at the first unescaped quote) and does not
// check escapes or UTF-8 itself. It still fails closed on any byte it does not
// expect where an element, a comma or the closing bracket must stand.
//
// It allocates nothing of its own, and it reads each byte of raw once, so the
// memory a list costs beyond raw is what take keeps: O(limit), not O(elements).
func eachJSONString(raw []byte, limit int, take func(el []byte) bool) (int, bool) {
	i := skipJSONSpace(raw, 0)
	if i >= len(raw) || raw[i] != '[' {
		return 0, false
	}
	i = skipJSONSpace(raw, i+1)
	if i < len(raw) && raw[i] == ']' {
		return 0, skipJSONSpace(raw, i+1) == len(raw)
	}
	n := 0
	for {
		if i >= len(raw) || raw[i] != '"' {
			return n, false
		}
		end := endOfJSONString(raw, i)
		if end < 0 {
			return n, false
		}
		if n < limit && !take(raw[i:end]) {
			return n, false
		}
		n++
		i = skipJSONSpace(raw, end)
		if i >= len(raw) {
			return n, false
		}
		switch raw[i] {
		case ',':
			i = skipJSONSpace(raw, i+1)
		case ']':
			return n, skipJSONSpace(raw, i+1) == len(raw)
		default:
			return n, false
		}
	}
}

// skipJSONSpace returns the index of the first byte of raw at or after i that is
// not JSON white space (space, tab, newline, carriage return), or len(raw).
func skipJSONSpace(raw []byte, i int) int {
	for i < len(raw) {
		switch raw[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// endOfJSONString returns the index just past the closing quote of the JSON
// string whose opening quote is raw[start], or -1 when raw ends first. A
// backslash escapes the byte after it; in valid JSON that byte is never the
// start of a longer escape that could hold a quote (\uXXXX is hex digits).
func endOfJSONString(raw []byte, start int) int {
	for j := start + 1; j < len(raw); j++ {
		switch raw[j] {
		case '\\':
			j++
		case '"':
			return j + 1
		}
	}
	return -1
}

// jsonStarts reports whether the JSON value raw (as json.RawMessage holds it,
// with no space before it) begins with one of the bytes in first. An absent value
// (empty) begins with none, and null begins with 'n', so a caller that lists only
// the bytes of the kind it wants refuses both.
func jsonStarts(raw json.RawMessage, first ...byte) bool {
	if len(raw) == 0 {
		return false
	}
	for _, b := range first {
		if raw[0] == b {
			return true
		}
	}
	return false
}

// applyToolCompleted pairs a tool.completed line with a call by Resume's rule:
// only a call of the most recent assistant.message that has not been answered
// can take a result (resume.go:132-150). Any other id, an empty one, or a second
// result for one id is malformed.
func (st *scanState) applyToolCompleted(line []byte) error {
	sc := st.sc
	var e toolCompletedEvent
	if err := st.decodeLine(line, eventTypeToolCompleted, &e); err != nil {
		return err
	}
	if e.ID == "" {
		return lineErr(st.line, nil, "line %d: tool.completed has empty id", st.line)
	}
	idx, ok := st.pending[e.ID]
	if !ok {
		return lineErr(st.line, nil, "line %d: tool.completed id %q does not match a pending tool call", st.line, cutAtRune(e.ID, 64))
	}
	delete(st.pending, e.ID)
	call := &sc.Calls[idx]
	res := &scanResult{OK: e.OK, Truncated: e.Truncated, ContentBytes: len(e.Content), Line: st.line}
	if keepsResult(call.Tool) {
		res.Content, res.ContentKept = e.Content, true
	}
	call.Result = res
	// A result joins the previous message when it is a user message (a tool result
	// is one), otherwise it is a message of its own.
	if !st.lastUser {
		st.convLen++
	}
	st.lastUser = true
	return nil
}

// addUsage folds one usage line into the sums of LoadUsageTotals and into the
// segment of the model named before it.
func (st *scanState) addUsage(e usageEvent) {
	sc := st.sc
	t := &sc.Usage
	t.InputTokens += int64(e.InputTokens)
	t.OutputTokens += int64(e.OutputTokens)
	t.CacheReadTokens += int64(e.CacheRead)
	t.CacheWriteTokens += int64(e.CacheWrite)

	if n := len(sc.Segments); n == 0 || sc.Segments[n-1].Model != st.curModel {
		sc.Segments = append(sc.Segments, usageSegment{Model: st.curModel})
	}
	seg := &sc.Segments[len(sc.Segments)-1]
	if e.Compaction {
		seg.CompactionCalls++
		seg.CompactionInput += int64(e.InputTokens)
		seg.CompactionOutput += int64(e.OutputTokens)
		seg.CompactionCacheRead += int64(e.CacheRead)
		seg.CompactionCacheWrite += int64(e.CacheWrite)
		return
	}
	seg.TurnCalls++
	seg.Input += int64(e.InputTokens)
	seg.Output += int64(e.OutputTokens)
	seg.CacheRead += int64(e.CacheRead)
	seg.CacheWrite += int64(e.CacheWrite)

	t.TurnCacheTokens += int64(e.CacheRead) + int64(e.CacheWrite)
	// The first turn call writes the cache for the first time; that is not waste.
	if t.TurnCalls > 0 && e.CacheWrite > 0 {
		t.CacheWasteTokens += int64(e.CacheWrite)
		t.CacheWasteCalls++
	}
	t.TurnCalls++
}
