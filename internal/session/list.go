package session

// The listing half of the session export (m8-d10, design 1.2): one row per
// session of a workspace, newest first. It opens each shown file once, to describe
// it, reads at most maxListFileBytes of it, and takes no lock and probes none: a
// row may be a session being written now, and the export's liveness gate is where
// that is decided. It writes nothing.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// maxListFileBytes is the most of one file ListSessions reads, 16 MiB. A larger
// file is listed with the status "not scanned" and its size is not guessed at.
// The export's 512 MiB cap is too large for a table that may read hundreds of
// files: the worst case is 40 x 16 MiB by default and 400 x 16 MiB with All (see
// listExamineFactor), each read once and never kept. It is a variable only so a test can lower it; no production code
// assigns it.
var maxListFileBytes int64 = 16 << 20

// The number of sessions ListSessions examines by default and with All.
const (
	listDefaultLimit = 20
	listAllLimit     = 200
)

// listExamineFactor sets the hard cap on the files one listing opens: this many
// times the limit of rows (40 by default, 400 with All). Hidden and skipped files
// do not use up the limit of rows, so without a cap a folder of files that hold no
// turn would be read to its end; with it the worst case is 40 x 16 MiB by default
// and 400 x 16 MiB (6.25 GiB, each read once and never kept) with All.
const listExamineFactor = 2

// listCellRunes cuts the Task and Model cells of a row.
const listCellRunes = 60

// listStartedLayout is how the id's timestamp is shown.
const listStartedLayout = "2006-01-02 15:04:05"

// The STATUS values of a row that are not the status of a turn.
const (
	// StatusIncomplete is a session whose last turn has no turn.completed line.
	StatusIncomplete = "incomplete"
	// StatusTorn is a session whose final line is not valid JSON.
	StatusTorn = "torn"
	// StatusUnreadable is a session that the export would refuse for what its
	// bytes hold (design 1.4) or that could not be read.
	StatusUnreadable = "unreadable"
	// StatusNotScanned is a session over maxListFileBytes.
	StatusNotScanned = "not scanned"
	// StatusUnrecognised is a last turn.completed whose status is none of
	// "success", "cancelled" and "error".
	StatusUnrecognised = "unrecognised"
)

// ListOptions are the inputs of ListSessions.
type ListOptions struct {
	// All lifts the limit of the newest 20 sessions to 200.
	All bool
	// Home and Workspaces are the redaction inputs of the Task cell (design 3.3,
	// rule 6): the exporting user's home and the workspace roots, empty meaning
	// skipped.
	Home       string
	Workspaces []string
}

// ListRow is one session of the table.
type ListRow struct {
	// ID is the full session id.
	ID string
	// Started is the id's timestamp as "2006-01-02 15:04:05" in UTC, "-" when the
	// prefix does not parse.
	Started string
	// Scanned is false for a file the listing did not read (over maxListFileBytes);
	// Turns, Model and Task are empty then, and so is a refused file's.
	Scanned bool
	// Turns is the number of turn.started lines.
	Turns int
	// Status is "success", "cancelled" or "error" (the last turn.completed), or
	// one of the Status constants. It is "-" for a session with no turn.started
	// line.
	Status string
	// Model is the last model_changed line's model and Task the first prompt's
	// first line; both are cleaned, redacted and cut to 60 runes, and "" when the
	// log has none.
	Model string
	Task  string
}

// ListResult is what ListSessions found.
type ListResult struct {
	// Rows are the shown sessions, newest first.
	Rows []ListRow
	// Examined is the number of files ListSessions opened. Older is the number of
	// candidate files it did not open, because the limit of rows was reached or the
	// cap on opens was (CapReached).
	Examined int
	Older    int
	// CapReached is true when the listing stopped at the cap on files examined
	// (listExamineFactor times the limit) with fewer rows than the limit.
	CapReached bool
	// NoTurnHidden is the number of examined files that hold no turn.
	NoTurnHidden int
	// Skipped is the number of entries that are not sessions: directories (the
	// .checkpoints folders among them), .lock, names that do not fit the id
	// pattern, and entries that are not regular files.
	Skipped int
}

// ListSessions describes the sessions in the session folder of workspace under
// the data root, newest first (design 1.2).
//
// The folder's listing gives the candidates: entries whose names fit the id
// pattern and that are regular files by their directory entry (a symlink is not
// one and is skipped, never followed). Ids sort chronologically, so the newest
// are the greatest. Files are examined newest first until 20 rows (200 with All)
// are shown: a file that is hidden or skipped does not use up a place. At most
// twice that many files are opened (listExamineFactor); a listing that reaches
// that cap with fewer rows says so (CapReached). The files not opened are counted
// in Older. Each examined file is opened once with the checks of the
// export's open, read up to maxListFileBytes and scanned by the export's own
// scan, so "unreadable" means the export's state table refuses the bytes. A file
// that holds no turn (HoldsNoTurns's rule, a torn tail counting as a turn) is
// not shown and is counted in NoTurnHidden. Nothing under a .checkpoints folder
// is opened. A missing folder is an empty result, not an error.
//
// The Task and Model cells are cleaned and redacted before they are cut, as the
// export's own text is.
func ListSessions(root, workspace string, opts ListOptions) (ListResult, error) {
	dir := SessionDir(root, workspace)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return ListResult{}, nil
	}
	if err != nil {
		return ListResult{}, fmt.Errorf("list session folder: %w", err)
	}

	var res ListResult
	var names []string
	for _, e := range entries {
		if !sessionFileName.MatchString(e.Name()) || !e.Type().IsRegular() {
			res.Skipped++
			continue
		}
		names = append(names, e.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))

	limit := listDefaultLimit
	if opts.All {
		limit = listAllLimit
	}
	maxExamined := limit * listExamineFactor

	// Files are opened newest first until limit rows are shown, so a file that is
	// hidden or skipped does not use up a place. maxExamined is the hard cap on
	// opens: a folder of many files that hold no turn cannot make the listing read
	// without bound.
	ro := redactOptions{Home: opts.Home, Workspaces: opts.Workspaces}
	for _, name := range names {
		if len(res.Rows) >= limit {
			break
		}
		if res.Examined >= maxExamined {
			res.CapReached = true
			break
		}
		res.Examined++
		id := strings.TrimSuffix(name, sessionFileExt)
		row, state := describeSession(filepath.Join(dir, name), id, ro)
		switch state {
		case describeSkipped:
			res.Skipped++
		case describeHidden:
			res.NoTurnHidden++
		default:
			res.Rows = append(res.Rows, row)
		}
	}
	res.Older = len(names) - res.Examined
	return res, nil
}

// describeState says what describeSession decided about a file.
type describeState int

const (
	// describeShown means the row is to be listed.
	describeShown describeState = iota
	// describeHidden means the file holds no turn and is counted, not listed.
	describeHidden
	// describeSkipped means the entry turned out not to be a regular file between
	// the listing and the open, so it is not a session.
	describeSkipped
)

// describeSession opens the file at path once and returns its row, or says that
// it is to be hidden or skipped.
func describeSession(path, id string, ro redactOptions) (ListRow, describeState) {
	row := ListRow{ID: id, Started: "-", Status: "-"}
	if t, err := time.Parse(timestampLayout, id[:len(timestampLayout)]); err == nil {
		row.Started = t.UTC().Format(listStartedLayout)
	}

	f, info, err := openRegular(path, nil)
	if errors.Is(err, ErrNotSessionFile) {
		return row, describeSkipped
	}
	if err != nil {
		row.Status = StatusUnreadable
		return row, describeShown
	}
	defer func() { _ = f.Close() }()
	if info.Size() > maxListFileBytes {
		row.Status = StatusNotScanned
		return row, describeShown
	}
	data, err := readExactly(f, info.Size())
	if err != nil {
		row.Status = StatusUnreadable
		return row, describeShown
	}
	sc, err := scanBytes(data, ro)
	if err != nil {
		row.Status = StatusUnreadable
		return row, describeShown
	}
	if !sc.HoldsTurn {
		return row, describeHidden
	}

	row.Scanned = true
	row.Turns = len(sc.Turns)
	row.Status = sc.listStatus()
	if n := len(sc.Models); n > 0 {
		row.Model = listCell(sc.Models[n-1].Model, ro)
	}
	if sc.Prompts > 0 {
		// A prompt over maxRedactBytes shows as the notice of a value too large.
		prompt, _ := sc.firstPromptText(ro, nil)
		row.Task = firstLineCell(prompt)
	}
	return row, describeShown
}

// listStatus is the STATUS column of a scanned session: torn when the final line
// is not valid JSON, else incomplete when the last turn has no turn.completed,
// else the status of the last turn, "-" when no turn started.
func (sc *sessionScan) listStatus() string {
	if sc.Torn {
		return StatusTorn
	}
	n := len(sc.Turns)
	if n == 0 {
		return "-"
	}
	last := sc.Turns[n-1]
	if !last.Done {
		return StatusIncomplete
	}
	switch last.Status {
	case "success", "cancelled", "error":
		return last.Status
	}
	return StatusUnrecognised
}

// listCell makes one cell of the table from log text: the value is cleaned and
// redacted whole (design 3.3: before any cut), its first line is taken, tabs
// become spaces, and the line is cut to 60 runes with "...". An empty result is
// "".
func listCell(s string, ro redactOptions) string {
	s, _ = prepareText(s, ro, nil)
	return firstLineCell(s)
}

// firstLineCell makes a cell from text that is already cleaned and redacted: its
// first line, tabs as spaces, cut to 60 runes with "...".
func firstLineCell(s string) string {
	first, _, _ := strings.Cut(s, "\n")
	first = strings.TrimSpace(strings.ReplaceAll(first, "\t", " "))
	first, _ = cutLineRunes(first, listCellRunes)
	return first
}

// WriteSessionList writes res as the terminal report of "session list": a table
// with the columns ID, STARTED (UTC), TURNS, STATUS, MODEL and TASK (a cell with
// nothing reads "-"), then the lines for the sessions not opened (and, when the
// cap on opens stopped the listing, a line saying so), the ones hidden for
// holding no turn and the entries skipped, each only when above zero, and last,
// for a table with at least one row, "A listed session may still be open; export
// checks that.". With no row it writes "No sessions recorded for this workspace."
// before those lines, or, when older files were not opened, "No session with a
// turn was found in the newest N files examined.", which does not claim there is
// none. The rows' strings are already cleaned and
// hold no tab or newline, so the table has no escape character.
func WriteSessionList(w io.Writer, res ListResult) error {
	var err error
	printf := func(format string, args ...any) {
		if err == nil {
			_, err = fmt.Fprintf(w, format, args...)
		}
	}
	dash := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}

	if len(res.Rows) == 0 {
		if res.Older > 0 {
			// Only reachable when the cap on opens stopped the listing: older files
			// exist and were not opened, so "none recorded" would be false.
			printf("No session with a turn was found in the newest %d files examined.\n", res.Examined)
		} else {
			printf("No sessions recorded for this workspace.\n")
		}
	} else {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ID\tSTARTED (UTC)\tTURNS\tSTATUS\tMODEL\tTASK")
		for _, r := range res.Rows {
			turns := "-"
			if r.Scanned {
				turns = fmt.Sprintf("%d", r.Turns)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.Started, turns, r.Status, dash(r.Model), dash(r.Task))
		}
		if ferr := tw.Flush(); err == nil {
			err = ferr
		}
	}
	if res.Older > 0 {
		printf("%d older sessions not shown\n", res.Older)
	}
	if res.CapReached {
		printf("list stopped after opening %d files; older files were not opened\n", res.Examined)
	}
	if res.NoTurnHidden > 0 {
		printf("%d sessions with no turn hidden\n", res.NoTurnHidden)
	}
	if res.Skipped > 0 {
		printf("%d other entries skipped\n", res.Skipped)
	}
	if len(res.Rows) > 0 {
		printf("A listed session may still be open; export checks that.\n")
	}
	return err
}
