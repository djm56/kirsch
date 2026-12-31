package session

// The document half of the session export (m8-d10, design sections 2 and 3): it
// turns the facts of one scan (sessionScan) into Markdown. Everything the log
// holds is shown only inside a fence or a code span, after the cleaning,
// redaction and trimming of export_text.go, and in that order. The document is a
// function of the scan and ExportOptions and of nothing else: no clock, no
// environment, no map is ranged over on the way to output (design section 5).
//
// The reading of a result's fate (applied, rejected, proposed, a command's exit)
// is by the start of its text, against the constants of export_texts.go (the
// tools' words, pinned by a test in cmd/kirsch) and of internal/agent (the
// agent's own words, shared with it).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/patch"
)

// The caps of design section 2.3 that this file applies (the text helpers hold
// the rest). They are constants, not configuration.
const (
	maxFilesRead      = 500
	maxSearches       = 200
	maxPatches        = 200
	maxCommands       = 200
	maxEvents         = 200
	maxModelBullets   = 100
	maxFallbackGroups = 100
	maxCostSegments   = 100
	maxOtherTools     = 100

	// maxPatchPaths is how many paths one patch entry lists. A path and a rename's
	// old path are each cut at maxPatchPathBytes, so a patch's path list is at most
	// maxPatchPaths x 2 x 0.5 KiB, the same 1 KiB a slot as a path of the full
	// span cap would take: renamed files cost no more than others (design 2.3,
	// review 2-p W2).
	maxPatchPaths     = 10
	maxPatchPathBytes = 512

	// maxDescriptionRunes cuts a patch's description (design 2.3).
	maxDescriptionRunes = 200

	// The caps of the Commits section (design 6.1 and 2.3, step 5e). maxCommits is
	// how many commits the section lists; the scan keeps no more. maxCommitFilesEach
	// is how many file names one commit lists, the 200 of design 6.1 and of m8-d9's
	// own writer (maxCommitFiles). maxCommitFileNames is how many file names the
	// whole section lists: without it 100 commits of 200 names of 1 KiB would be
	// about 21 MiB, past the document limit, so it holds the section to about 0.66
	// MiB, which the sum of test 32 counts. maxCommitSubjectShownRunes cuts a
	// subject, as m8-d9's writer does (maxCommitSubjectRunes); a name is cut at the
	// standard 1 KiB span cap.
	maxCommits                 = 100
	maxCommitFilesEach         = 200
	maxCommitFileNames         = 500
	maxCommitSubjectShownRunes = 200
)

// maxDocumentBytes is the largest document Export returns, 16 MiB; a document
// over it is refused, not cut (design 2.3). It is a variable only so test 32 can
// lower it (to refuse a small document) and raise it (to measure a document that
// passes 16 MiB when the diff budget is removed); no production code assigns it.
var maxDocumentBytes = 16 << 20

// ErrDocumentTooLarge is returned by Export when the document would pass
// maxDocumentBytes. The caps are built so the limit is a backstop that is not
// reached.
var ErrDocumentTooLarge = errors.New("export would pass 16 MiB; nothing was written")

// exportNote is the fixed note at the head of every export (design 2). It says
// what the document is, that it must be read before it is shared, that it is
// trimmed and checked for common secret patterns and not guaranteed clean, that
// it may still hold names, addresses, repository and module names and paths of the
// machine it came from (design 3.5), and that long backtick runs are shortened
// (design 2.3).
const exportNote = "> This document was made from a Kirsch session log. Read it before you share it. " +
	"Command output and patch text are trimmed and checked for common secret patterns; that is not a guarantee. " +
	"It may still contain names, email addresses, repository and module names and paths from the machine it came from, " +
	"which the export does not recognise. Backtick runs longer than 8 in quoted text are shortened to 8."

// Notes that stand where a digest would. A digest of text a redaction rule changed,
// or of text the document hides because it holds a secret, is a way to check
// guesses for that text offline, so none is printed (design Q20).
const (
	noDigestHiddenNote     = "digest not shown: the diff holds text that a redaction rule changes"
	noDigestCredentialNote = "digest not shown: the patch touches a credential file"
	noDigestTooLargeNote   = "digest not shown: the diff is too large to check for secrets"
)

// The model-facing texts of the patch rules that internal/tool and internal/app
// make and that no constant pins: the suffix of an auto-approved patch.
var reAutoApproved = regexp.MustCompile(`\(auto-approved by patch level ([A-Za-z0-9_-]+)\)$`)

// renderNotes counts what the document did that Export notes reports, other than
// redactions (exportNotes). Counters are integers and lines are appended in
// render order, so nothing is ranged over a map.
type renderNotes struct {
	// capLines holds one fixed line per section whose cap acted.
	capLines []string

	spansCut           int
	outputsHeadTailCut int
	outputsByteCapped  int
	outputLinesCut     int
	outputsOmitted     int
	taskCut            int
	reportCut          int
	diffsCut           int
	diffsBudgetSpent   int
	diffsRedacted      int
	proposalsDiffer    int
	proposalsUnmatched int
	unclassified       int
	checkpointNote     string
}

// docWriter builds one document.
type docWriter struct {
	b      strings.Builder
	ro     redactOptions
	notes  exportNotes
	rn     renderNotes
	budget *diffBudget
}

// Export reads the session file at path once and returns the Markdown document
// for it (design sections 1.4, 1.5 and 2). The file is opened, checked and
// scanned by scanSession, which applies the state table of 1.4 and, when
// opts.LiveCheck is set, the liveness gate of 1.5; a refusal there is returned
// as it is. Export writes nothing and runs no process.
//
// The document is a function of the file's bytes and opts. It never says the
// session is finished: the log has no end record. A document that would pass
// maxDocumentBytes is refused with ErrDocumentTooLarge and no text.
func Export(path string, opts ExportOptions) (string, error) {
	sc, err := scanSession(path, opts)
	if err != nil {
		return "", err
	}
	id := strings.TrimSuffix(filepath.Base(path), sessionFileExt)
	return renderExport(id, sc, opts)
}

// renderExport builds the document for a scan. It is Export without the file, so
// a test or the fuzz target can render bytes through scanBytes alone. The scan
// must have been made with the redaction options opts gives (Home and
// Workspaces), because the unknown type names it lists were prepared by the scan.
func renderExport(id string, sc *sessionScan, opts ExportOptions) (string, error) {
	w := &docWriter{
		ro:     redactOptions{Home: opts.Home, Workspaces: opts.Workspaces},
		budget: newDiffBudget(),
	}
	w.line("# Kirsch session export")
	w.line("")
	w.line(exportNote)
	w.line("")

	calls := groupCalls(sc, w.ro)
	patches := classifyPatches(sc, calls.patches)

	w.summary(id, sc, opts)
	w.task(sc)
	w.models(sc)
	w.filesRead(calls.reads)
	w.searches(calls)
	w.patchesSection(patches)
	w.commands(calls.commands, opts)
	w.commitsSection(sc)
	w.events(sc)
	w.cost(sc, opts)
	w.finalReport(sc)
	w.crossCheck(sc, patches)
	w.exportNotes(sc, calls)

	doc := strings.TrimRight(w.b.String(), "\n") + "\n"
	if len(doc) > maxDocumentBytes {
		return "", ErrDocumentTooLarge
	}
	return doc, nil
}

// ---------------------------------------------------------------------------
// Writing helpers
// ---------------------------------------------------------------------------

// line writes one line.
func (w *docWriter) line(s string) {
	w.b.WriteString(s)
	w.b.WriteByte('\n')
}

// section starts a "## name" section.
func (w *docWriter) section(name string) {
	w.line("## " + name)
	w.line("")
}

// subsection starts a "### name" subsection.
func (w *docWriter) subsection(name string) {
	w.line("### " + name)
	w.line("")
}

// endBlock closes a block of bullets with the blank line after it.
func (w *docWriter) endBlock() { w.line("") }

// none writes the line of an empty section and its blank line.
func (w *docWriter) none() {
	w.line("None.")
	w.line("")
}

// spanLimit returns s as a code span after the whole pipeline: clean, redact,
// cut at limit bytes (the cut marker is inside the span), and wrap. short, when
// not nil, gets the number of backtick runs the cleaning shortened, for the
// entry's own marker.
func (w *docWriter) spanLimit(s string, limit int, short *int) string {
	text, info := prepareText(s, w.ro, &w.notes)
	if short != nil {
		*short += info.Shortened
	}
	if len(text) > limit {
		text = cutAtRune(text, limit) + " [... cut ...]"
		w.rn.spansCut++
	}
	return codeSpan(text)
}

// span is spanLimit at the standard 1 KiB span cap.
func (w *docWriter) span(s string, short *int) string {
	return w.spanLimit(s, maxSpanBytes, short)
}

// spanRunes returns s as a code span after the whole pipeline in its fixed
// order: clean, redact the whole value, then cut to n runes (cutLineRunes, which
// appends "..."). It is for a value whose cap is counted in runes and carries no
// " [... cut ..." marker (the patch description). Cutting first would let a cut
// fall inside a secret, leaving a fragment no rule recognises (review 4c-2 C1).
func (w *docWriter) spanRunes(s string, n int, short *int) string {
	text, info := prepareText(s, w.ro, &w.notes)
	if short != nil {
		*short += info.Shortened
	}
	text, _ = cutLineRunes(text, n)
	return codeSpan(text)
}

// spanBytes is spanRunes for a cap counted in bytes with no marker (the first 12
// characters of a commit id): clean, redact the whole value, then cut.
func (w *docWriter) spanBytes(s string, n int, short *int) string {
	text, info := prepareText(s, w.ro, &w.notes)
	if short != nil {
		*short += info.Shortened
	}
	return codeSpan(cutAtRune(text, n))
}

// marks is the per-entry marker of review 2-p W3: it says that this entry's text
// had backtick runs shortened. An entry that did not carries no marker, so a
// reader can tell which entry was changed.
func marks(short int) string {
	if short == 0 {
		return ""
	}
	return fmt.Sprintf(" [backtick runs shortened in this entry: %d]", short)
}

// bullet writes one bullet. text is the entry's fixed words and spans; short is
// the number of backtick runs shortened in the entry.
func (w *docWriter) bullet(short int, text string) {
	w.line("- " + text + marks(short))
}

// fenced writes a bullet "label:" with the entry's markers and then content in a
// fence of the given info word. The fence is one backtick longer than the longest
// run in content (3.4); when that is more than the usual three, the bullet says so,
// because the entry needed a longer fence than the others (review 2-p W3).
func (w *docWriter) fenced(label, info, content string, short int) {
	text := label + ":"
	if n := longestBacktickRun(content) + 1; n > 3 {
		text += fmt.Sprintf(" [longer fence: %d backticks]", n)
	}
	w.bullet(short, text)
	w.b.WriteString(fenceBlock(info, content))
}

// capNote records that a section's cap acted: shown of total entries were
// written.
func (w *docWriter) capNote(what string, shown, total int) {
	if total > shown {
		w.rn.capLines = append(w.rn.capLines, fmt.Sprintf("%s: %d of %d shown", what, shown, total))
	}
}

// ---------------------------------------------------------------------------
// The calls of a scan, grouped by what the document does with them
// ---------------------------------------------------------------------------

// toolCount is the calls of one unlisted tool name, by outcome, and what preparing
// that name did.
type toolCount struct {
	ok, failed, none int
	// short is the number of backtick runs the cleaning shortened, tooLarge the
	// number of names over maxRedactBytes shown as the notice, and hits the values
	// each redaction rule replaced, summed over every distinct raw name that came
	// to this entry's text, each raw name once (the rule unknownTypes follows,
	// review 4c-2f W-a). They are added to the notes and to the entry's own marker
	// where the entry is written (review 4c-2 W3).
	short    int
	tooLarge int
	hits     ruleHits
	// cut reports that the entry's text was cut at maxSpanBytes and carries the
	// span cut marker. A cut text is longer than maxSpanBytes and an uncut one is
	// not, so all the raw names of one entry agree on it.
	cut bool
}

// callGroups is the scan's tool calls split by tool, in file order.
type callGroups struct {
	reads    []*scanCall
	searches []*scanCall
	patches  []*scanCall
	commands []*scanCall
	// other counts the calls of every other tool by cleaned name.
	other map[string]*toolCount
}

// groupCalls splits sc.Calls by tool name. A call to a tool the document has no
// section for is counted under its name as the document writes it
// (otherToolName): prepared once, here, and written as it is, never prepared a
// second time. Raw names that come to the same text share one entry, and what
// preparing each of them did is summed into it. Nothing else is kept of such a
// call. ro is the redaction's options.
func groupCalls(sc *sessionScan, ro redactOptions) callGroups {
	g := callGroups{other: make(map[string]*toolCount)}
	// prepared maps a raw name to its entry's text, so a tool called many times is
	// prepared once and its counts are added to the entry once.
	prepared := make(map[string]string)
	for i := range sc.Calls {
		c := &sc.Calls[i]
		switch c.Tool {
		case "read_file":
			g.reads = append(g.reads, c)
		case "search_code":
			g.searches = append(g.searches, c)
		case "apply_patch":
			g.patches = append(g.patches, c)
		case "run_command":
			g.commands = append(g.commands, c)
		default:
			key, seen := prepared[c.Tool]
			var n *toolCount
			if seen {
				n = g.other[key]
			} else {
				name := otherToolName(c.Tool, ro)
				key = name.text
				prepared[c.Tool] = key
				n = g.other[key]
				if n == nil {
					n = &toolCount{cut: name.cut}
					g.other[key] = n
				}
				n.short += name.info.Shortened
				if name.info.TooLarge {
					n.tooLarge++
				}
				for r := range name.info.Hits {
					n.hits[r] += name.info.Hits[r]
				}
			}
			switch {
			case c.Result == nil:
				n.none++
			case c.Result.OK:
				n.ok++
			default:
				n.failed++
			}
		}
	}
	return g
}

// preparedToolName is an unlisted tool's name as the document writes it.
type preparedToolName struct {
	// text is the name cleaned, redacted whole and then cut, with the span cut
	// marker when cut is true; or the fixed notice for a name over maxRedactBytes.
	text string
	cut  bool
	// info is what prepareText reported for the whole name.
	info textInfo
}

// otherToolName prepares the raw name of an unlisted tool in the fixed order of
// design 3.3, in one pass: clean it, redact the whole untrimmed name, and only
// then cut it at maxSpanBytes with the " [... cut ...]" marker (cutSpan), so the
// cut is marked and counted where the entry is written (design 2.3, review 4c-2f
// W-a). The result is written as it is: preparing it again could misread a
// placeholder the cut split ("[re") as a new value. A name over maxRedactBytes
// becomes the fixed notice, which is shorter than the cap. ro is the redaction's
// options. It counts nothing itself.
func otherToolName(raw string, ro redactOptions) preparedToolName {
	text, info := prepareText(raw, ro, nil)
	sp := cutSpan(text)
	return preparedToolName{text: sp.Text, cut: sp.Cut, info: info}
}

// turnPrefix is "turn N" for an entry made inside a turn, and empty otherwise.
func turnPrefix(turn int) string {
	if turn <= 0 {
		return ""
	}
	return fmt.Sprintf(" (turn %d)", turn)
}

// ---------------------------------------------------------------------------
// Summary, Task, Models
// ---------------------------------------------------------------------------

// startedUTC reads a session id's timestamp as "2006-01-02 15:04:05" (UTC), or
// "-" when the id has none that parses. The id is the document's only time.
func startedUTC(id string) string {
	if len(id) >= len(timestampLayout) {
		if t, err := time.Parse(timestampLayout, id[:len(timestampLayout)]); err == nil {
			return t.UTC().Format("2006-01-02 15:04:05")
		}
	}
	return "-"
}

// turnBreakdown is the Summary's turn counts: "5 (success 3, cancelled 1, error 0,
// incomplete 1)", with ", other N" when a turn.completed carried a status that is
// none of the three.
func turnBreakdown(turns []scanTurn) string {
	var success, cancelled, errored, incomplete, other int
	for _, t := range turns {
		switch {
		case !t.Done:
			incomplete++
		case t.Status == "success":
			success++
		case t.Status == "cancelled":
			cancelled++
		case t.Status == "error":
			errored++
		default:
			other++
		}
	}
	s := fmt.Sprintf("%d (success %d, cancelled %d, error %d, incomplete %d", len(turns), success, cancelled, errored, incomplete)
	if other > 0 {
		s += fmt.Sprintf(", other %d", other)
	}
	return s + ")"
}

// summary writes the Summary section (design 2.1).
func (w *docWriter) summary(id string, sc *sessionScan, opts ExportOptions) {
	w.section("Summary")
	var short int
	w.bullet(0, "Session: "+w.span(id, &short))
	w.bullet(0, "Started (UTC): "+w.span(startedUTC(id), &short))
	w.bullet(0, "Exported by: "+w.span("kirsch "+opts.Version, &short))
	w.bullet(0, "Turns: "+turnBreakdown(sc.Turns))
	w.bullet(0, fmt.Sprintf("Prompts: %d", sc.Prompts))
	if sc.CommitCount > 0 {
		// Only a log that holds a commit line says so, as only such a log has the
		// Commits section (design 6.1).
		w.bullet(0, fmt.Sprintf("Commits: %d", sc.CommitCount))
	}
	if sc.Torn {
		w.bullet(0, fmt.Sprintf("Log state: no end record; ends at a torn final line (%d bytes ignored)", sc.TornBytes))
	} else {
		w.bullet(0, "Log state: no end record; the last line is whole")
	}
	if opts.LiveCheck == nil {
		w.bullet(0, "Liveness check: not run")
	} else {
		w.bullet(0, "Liveness check: the workspace lock was free and the file had not changed for 2 minutes; this does not show that the session ended")
	}
	if rec := sc.Worktree; rec != nil {
		var s int
		text := "Worktree: " + w.span(rec.Name, &s) + " at " + w.span(rec.Path, &s) +
			", branch " + w.span(rec.Branch, &s) + ", base " + w.spanBytes(rec.Base, 12, &s)
		w.bullet(s, text)
	} else {
		w.bullet(0, "Worktree: none recorded")
	}
	w.bullet(0, w.agentText(sc))
	w.endBlock()
}

// agentText is the Summary's and the Models section's line for the last
// agent_changed record.
func (w *docWriter) agentText(sc *sessionScan) string {
	if sc.Agent == nil {
		return "Agent profile: none recorded"
	}
	var s int
	text := "Agent profile: " + w.span(sc.Agent.Name, &s)
	if sc.Agent.Source != "" {
		text += ", source " + w.span(sc.Agent.Source, &s)
	}
	if s > 0 {
		text += marks(s)
	}
	return text
}

// task writes the Task section: the first prompt in a fence, and the count of the
// later ones (design 2.1, Q13).
func (w *docWriter) task(sc *sessionScan) {
	w.section("Task")
	if sc.Prompts == 0 {
		w.none()
	} else {
		text, info := sc.firstPromptText(w.ro, &w.notes)
		bt := trimBlock(text, maxTaskBytes)
		if bt.BytesCut > 0 {
			w.rn.taskCut++
		}
		w.fenced("First prompt", fenceText, bt.Text, info.Shortened)
	}
	w.bullet(0, fmt.Sprintf("Later prompts: %d", max(sc.Prompts-1, 0)))
	w.endBlock()
}

// fallbackKey is the tuple fallback_used lines are grouped by (design 2.1).
type fallbackKey struct {
	from, to, model, reason string
	ok                      bool
}

// fallbackGroup is the fallback_used lines with one key, and how many.
type fallbackGroup struct {
	key   fallbackKey
	count int
}

// models writes the Models section: every model_changed in file order, the
// fallback groups in first-seen order, and the agent profile (design 2.1).
func (w *docWriter) models(sc *sessionScan) {
	w.section("Models")
	if len(sc.Models) == 0 {
		w.bullet(0, "Not recorded: the session ran on the configured default; the log names a model only after an override (spec section 7)")
	}
	for i, m := range sc.Models {
		if i == maxModelBullets {
			w.bullet(0, fmt.Sprintf("%d more not shown", len(sc.Models)-maxModelBullets))
			w.capNote("Models", maxModelBullets, len(sc.Models))
			break
		}
		var s int
		text := w.span(m.Endpoint, &s) + " / " + w.span(m.Model, &s)
		if m.Discovered {
			text += " (discovered)"
		}
		w.bullet(s, text)
	}

	// Groups are kept in a slice in first-seen order; the map only finds a group.
	var groups []fallbackGroup
	index := make(map[fallbackKey]int)
	for _, f := range sc.Fallbacks {
		key := fallbackKey{f.From, f.To, f.Model, f.Reason, f.OK}
		if i, seen := index[key]; seen {
			groups[i].count++
			continue
		}
		index[key] = len(groups)
		groups = append(groups, fallbackGroup{key: key, count: 1})
	}
	for i, g := range groups {
		if i == maxFallbackGroups {
			w.bullet(0, fmt.Sprintf("%d more groups not shown", len(groups)-maxFallbackGroups))
			w.capNote("Fallback groups", maxFallbackGroups, len(groups))
			break
		}
		var s int
		text := "Fallback from " + w.span(g.key.from, &s) + " to " + w.span(g.key.to, &s) +
			", model " + w.span(g.key.model, &s) + ", reason " + w.span(g.key.reason, &s)
		if g.key.ok {
			text += ", answered"
		} else {
			text += ", failed"
		}
		text += fmt.Sprintf(", %d times", g.count)
		w.bullet(s, text)
	}
	w.bullet(0, w.agentText(sc))
	w.endBlock()
}

// ---------------------------------------------------------------------------
// Files read, Searches
// ---------------------------------------------------------------------------

// decodeInput unmarshals a call's input into dst and reports whether it could.
func decodeInput(raw json.RawMessage, dst any) bool {
	return len(raw) > 0 && json.Unmarshal(raw, dst) == nil
}

// filesRead writes the Files read section: the distinct paths of read_file calls
// that succeeded, in first-read order, with their counts; the calls that did not
// succeed are only counted (design 2.1). No content of any read is shown.
func (w *docWriter) filesRead(reads []*scanCall) {
	w.section("Files read")
	var order []string
	counts := make(map[string]int)
	var failed, noResult, unreadable int
	for _, c := range reads {
		switch {
		case c.Result == nil:
			noResult++
			continue
		case !c.Result.OK:
			failed++
			continue
		}
		var in struct {
			Path string `json:"path"`
		}
		if !decodeInput(c.Input, &in) || in.Path == "" {
			unreadable++
			continue
		}
		if counts[in.Path] == 0 {
			order = append(order, in.Path)
		}
		counts[in.Path]++
	}
	for i, p := range order {
		if i == maxFilesRead {
			w.bullet(0, fmt.Sprintf("%d more not shown", len(order)-maxFilesRead))
			w.capNote("Files read", maxFilesRead, len(order))
			break
		}
		var s int
		text := w.span(p, &s)
		if n := counts[p]; n > 1 {
			text += fmt.Sprintf(" (read %d times)", n)
		}
		w.bullet(s, text)
	}
	if failed > 0 {
		w.bullet(0, fmt.Sprintf("%d read_file calls failed (not listed)", failed))
	}
	if noResult > 0 {
		w.bullet(0, fmt.Sprintf("%d read_file calls recorded no result (not listed)", noResult))
	}
	if unreadable > 0 {
		w.bullet(0, fmt.Sprintf("%d read_file calls whose input could not be read (not listed)", unreadable))
	}
	if len(order) == 0 && failed+noResult+unreadable == 0 {
		w.none()
		return
	}
	w.endBlock()
}

// outcomeWord is "ok", "failed" or "no result recorded" for a call.
func outcomeWord(c *scanCall) string {
	switch {
	case c.Result == nil:
		return "no result recorded"
	case c.Result.OK:
		return "ok"
	}
	return "failed"
}

// searches writes the Searches section: each search_code call, numbered, with its
// query, regex flag, glob and outcome, and then one line per other tool, counted
// by name (design 2.1). Nothing of any result is shown.
func (w *docWriter) searches(g callGroups) {
	w.section("Searches")
	for i, c := range g.searches {
		if i == maxSearches {
			w.bullet(0, fmt.Sprintf("%d more not shown", len(g.searches)-maxSearches))
			w.capNote("Searches", maxSearches, len(g.searches))
			break
		}
		var in struct {
			Query string `json:"query"`
			Regex bool   `json:"regex"`
			Glob  string `json:"glob"`
		}
		var s int
		text := fmt.Sprintf("Search %d%s: ", i+1, turnPrefix(c.Turn))
		if decodeInput(c.Input, &in) {
			text += "query " + w.span(in.Query, &s)
			if in.Regex {
				text += ", regex"
			}
			if in.Glob != "" {
				text += ", glob " + w.span(in.Glob, &s)
			}
		} else {
			text += "input could not be read"
		}
		w.bullet(s, text+", "+outcomeWord(c))
	}

	names := make([]string, 0, len(g.other))
	for name := range g.other {
		names = append(names, name)
	}
	sort.Strings(names)
	callsShown := 0
	for i, name := range names {
		n := g.other[name]
		if i >= maxOtherTools {
			continue
		}
		// The name was cleaned, redacted and cut when the calls were grouped, and is
		// written as it is; what that did is counted here, once, for the entry that
		// shows it.
		w.notes.addPrepared(n.short, n.tooLarge, n.hits)
		if n.cut {
			w.rn.spansCut++
		}
		s := n.short
		nameSpan := codeSpan(name)
		text := "Other tool " + nameSpan + fmt.Sprintf(": ok %d, failed %d", n.ok, n.failed)
		if n.none > 0 {
			text += fmt.Sprintf(", no result recorded %d", n.none)
		}
		w.bullet(s, text)
		callsShown += n.ok + n.failed + n.none
	}
	total := 0
	for _, n := range g.other {
		total += n.ok + n.failed + n.none
	}
	if len(names) > maxOtherTools {
		w.bullet(0, fmt.Sprintf("%d more tools not shown (%d calls)", len(names)-maxOtherTools, total-callsShown))
		w.capNote("Other tools", maxOtherTools, len(names))
	}
	if len(g.searches) == 0 && len(names) == 0 {
		w.none()
		return
	}
	w.endBlock()
}

// ---------------------------------------------------------------------------
// Patches (design 2.4)
// ---------------------------------------------------------------------------

// patchState is the fate of one apply_patch call, read from its result.
type patchState int

// The states, in the order of the subsections.
const (
	patchApplied patchState = iota
	patchRejected
	patchFailed
	patchProposed
	patchUnknown
)

// patchEntry is one apply_patch call and what the document says about it.
type patchEntry struct {
	call  *scanCall
	n     int
	state patchState
	// reason is the reading of a failed patch's result; unclassified is true for an
	// ok result whose text the export does not know (listed under Outcome unknown).
	reason       string
	unclassified bool
	// level is the patch level that auto-approved an applied patch, "" for none.
	level string
	// proposal is the recorded proposal of a proposed patch.
	proposal *Proposal
}

// agentReading returns the fixed reading of a result the agent made itself, and
// true when content is one: not run (with its reason), cancelled, or an unknown
// tool. The texts are internal/agent's own constants.
func agentReading(content string) (string, bool) {
	switch {
	case strings.HasPrefix(content, agent.NotRunPrefix):
		rest := strings.TrimPrefix(content, agent.NotRunPrefix)
		switch {
		case strings.HasPrefix(rest, agent.NotRunCutOffReason):
			return "not run (the reply was cut off)", true
		case strings.HasPrefix(rest, agent.NotRunRepeatedReason):
			return "not run (stopped by the user after a repeated call)", true
		case strings.HasPrefix(rest, agent.NotRunEarlierFailedReason):
			return "not run (an earlier call in the message failed)", true
		}
		return "not run", true
	case content == agent.CancelledContent:
		return "cancelled", true
	case strings.HasPrefix(content, agent.UnknownToolPrefix+`"`):
		return "refused (unknown tool)", true
	}
	return "", false
}

// failureKind is the error kind a failed result's text leads with: the text
// before the first ": " when it is one of the tool's kinds, else "unrecognised".
func failureKind(content string) string {
	head, _, ok := strings.Cut(content, ": ")
	if ok {
		for _, k := range ToolErrorKinds() {
			if head == k {
				return k
			}
		}
	}
	return "unrecognised"
}

// classifyPatches decides the state of every apply_patch call (design 2.4: the
// first rule that matches, read from the start of the result's text). byCall maps
// a call id to its patch_proposed record.
func classifyPatches(sc *sessionScan, calls []*scanCall) []*patchEntry {
	byCall := make(map[string]*Proposal, len(sc.Proposals))
	for i := range sc.Proposals {
		if id := sc.Proposals[i].Call; id != "" {
			byCall[id] = &sc.Proposals[i]
		}
	}
	out := make([]*patchEntry, 0, len(calls))
	for i, c := range calls {
		e := &patchEntry{call: c, n: i + 1}
		out = append(out, e)
		if c.Result == nil {
			e.state = patchUnknown
			continue
		}
		content, ok := c.Result.Content, c.Result.OK
		switch {
		case ok && strings.HasPrefix(content, TextPatchApplied):
			e.state = patchApplied
			if m := reAutoApproved.FindStringSubmatch(content); m != nil {
				e.level = m[1]
			}
		case ok && strings.HasPrefix(content, TextPatchProposed) && byCall[c.ID] != nil:
			e.state = patchProposed
			e.proposal = byCall[c.ID]
		case ok:
			e.state, e.unclassified = patchUnknown, true
		case content == TextPatchRejected:
			e.state = patchRejected
		default:
			e.state = patchFailed
			if r, isAgent := agentReading(content); isAgent {
				e.reason = r
			} else if strings.HasPrefix(content, TextPolicyDeniedPrefix) {
				e.reason = "policy_denied"
			} else {
				e.reason = failureKind(content)
			}
		}
	}
	return out
}

// isCredentialName reports whether a file name is one the export treats as a
// credential file: the list of design 2.5 (a small fixed table, not a copy of the
// workspace denylist, which this package cannot import). The match is on the base
// name, case-folded.
func isCredentialName(name string) bool {
	base := strings.ToLower(name)
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	if base == ".env" || base == "credentials" {
		return true
	}
	for _, p := range [...]string{".env.", ".npmrc", ".netrc", ".git-credentials", "id_rsa", "id_dsa", "id_ed25519", "id_ecdsa"} {
		if strings.HasPrefix(base, p) {
			return true
		}
	}
	for _, s := range [...]string{".pem", ".key", ".p12", ".pfx", ".kdbx"} {
		if strings.HasSuffix(base, s) {
			return true
		}
	}
	return false
}

// opWord is the document's word for a patch operation.
func opWord(op patch.Op) string {
	switch op {
	case patch.OpCreate:
		return "create"
	case patch.OpDelete:
		return "delete"
	case patch.OpRename:
		return "rename"
	case patch.OpModify:
		return "modify"
	}
	return "modify"
}

// patchFacts is what an entry shows of a patch's paths and size.
type patchFacts struct {
	paths, ops, oldPaths, after []string
	added, removed              int
	parsed                      bool
}

// factsFromDiff reads a diff with patch.Parse, the parser apply_patch uses. A diff
// that cannot be parsed has no facts (parsed false).
func factsFromDiff(diff string) patchFacts {
	changes, err := patch.Parse([]byte(diff))
	if err != nil {
		return patchFacts{}
	}
	f := patchFacts{parsed: true}
	for _, ch := range changes {
		f.paths = append(f.paths, ch.Path)
		f.ops = append(f.ops, opWord(ch.Op))
		old := ""
		if ch.Op == patch.OpRename {
			old = ch.OldPath
		}
		f.oldPaths = append(f.oldPaths, old)
		for _, h := range ch.Hunks {
			for _, l := range h.Lines {
				switch l.Prefix {
				case '+':
					f.added++
				case '-':
					f.removed++
				}
			}
		}
	}
	return f
}

// factsFromProposal reads the paths and counts the proposal itself recorded, which
// the scan has validated (design 2.4); the after-content digests are the
// proposal's own.
func factsFromProposal(p *Proposal) patchFacts {
	return patchFacts{
		paths: p.Paths, ops: p.Ops, oldPaths: p.OldPaths, after: p.AfterSHA256,
		added: p.Added, removed: p.Removed, parsed: true,
	}
}

// hexPrefix returns the first n characters of a digest.
func hexPrefix(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// patchesSection writes the Patches section with its five subsections.
func (w *docWriter) patchesSection(entries []*patchEntry) {
	w.section("Patches")
	groups := []struct {
		name  string
		state patchState
	}{
		{"Applied", patchApplied},
		{"Rejected", patchRejected},
		{"Failed", patchFailed},
		{"Proposed (not applied)", patchProposed},
		{"Outcome unknown", patchUnknown},
	}
	shown := 0
	for _, g := range groups {
		w.subsection(g.name)
		var list []*patchEntry
		for _, e := range entries {
			if e.state == g.state {
				list = append(list, e)
			}
		}
		if len(list) == 0 {
			w.none()
			continue
		}
		for i, e := range list {
			if shown == maxPatches {
				w.bullet(0, fmt.Sprintf("%d more not shown", len(list)-i))
				break
			}
			shown++
			w.patchEntry(e)
		}
		w.endBlock()
	}
	w.capNote("Patches", min(shown, maxPatches), len(entries))
}

// patchEntry writes one patch: its number, turn, description, paths, counts, digest
// and, for a proposal, the proposal's number and its diff in a fence.
func (w *docWriter) patchEntry(e *patchEntry) {
	var in struct {
		Diff        string `json:"diff"`
		Description string `json:"description"`
	}
	inputOK := decodeInput(e.call.Input, &in)

	var short int
	text := fmt.Sprintf("Patch %d%s", e.n, turnPrefix(e.call.Turn))
	if e.proposal != nil {
		text += fmt.Sprintf(", proposal %d", e.proposal.N)
	}
	text += ": "
	desc := in.Description
	if desc == "" && e.proposal != nil {
		desc = e.proposal.Description
	}
	if desc != "" {
		text += "description " + w.spanRunes(desc, maxDescriptionRunes, &short) + ". "
	}
	if e.state == patchFailed {
		text += "Reason: " + e.reason + ". "
	}
	if e.unclassified {
		w.rn.unclassified++
		text += "The result text is not one the export knows. "
	}

	var facts patchFacts
	switch {
	case e.proposal != nil:
		facts = factsFromProposal(e.proposal)
	case inputOK:
		facts = factsFromDiff(in.Diff)
	}

	// The diff's redaction status decides whether any digest of it or of what it
	// leaves may be shown (Q20): a digest of text a rule changes, or of a patch to a
	// credential file, would let a reader test guesses for the secret offline.
	digestNote := ""
	var proposalDiff diffTrim
	switch {
	case e.proposal != nil:
		proposalDiff = w.proposalDiff(e.proposal)
		short += proposalDiff.Shortened
		if proposalDiff.Hits.Any() {
			digestNote = noDigestNote
			w.rn.diffsRedacted++
		}
	case inputOK:
		digestNote = hiddenDiffDigestNote(in.Diff, w.ro)
	}
	// A rename away from a credential file touches one as much as a rename to it
	// does, so the old paths count too (review 4c-2 W1).
	for _, p := range append(append([]string(nil), facts.paths...), facts.oldPaths...) {
		if p != "" && isCredentialName(p) {
			digestNote = noDigestCredentialNote
		}
	}
	if e.proposal != nil && len(e.proposal.Diff) > maxRedactBytes && digestNote == "" {
		digestNote = noDigestTooLargeNote
	}

	if !facts.parsed {
		text += "The diff could not be parsed. "
	} else {
		text += w.pathList(facts, digestNote == "", &short)
		text += fmt.Sprintf(" +%d / -%d. ", facts.added, facts.removed)
	}
	switch {
	case digestNote != "":
		text += "Diff sha256: " + digestNote + ". "
	case e.proposal != nil:
		text += "Diff sha256: " + w.span(e.proposal.DiffSHA256, &short) + ". "
	case inputOK:
		sum := sha256.Sum256([]byte(in.Diff))
		text += "Diff sha256: " + w.span(hex.EncodeToString(sum[:]), &short) + ". "
	}
	if e.level != "" {
		text += "Approved by patch level " + w.span(e.level, &short) + ". "
	}
	if e.proposal == nil {
		text += "Diff not shown (shown for proposals only)."
	}
	w.bullet(short, strings.TrimRight(text, " "))

	if e.proposal != nil {
		if inputOK && in.Diff != e.proposal.Diff {
			w.rn.proposalsDiffer++
		}
		w.proposalDiffBlock(e.proposal, proposalDiff)
	}
}

// pathList writes a patch's paths: at most maxPatchPaths, each with its operation
// and, for a rename, its old path, and, when digests may be shown, the first 12
// digits of the digest of what the change leaves. Then "and N more".
func (w *docWriter) pathList(f patchFacts, digests bool, short *int) string {
	if len(f.paths) == 0 {
		return "No files. "
	}
	var parts []string
	for i, p := range f.paths {
		if i == maxPatchPaths {
			parts = append(parts, fmt.Sprintf("and %d more", len(f.paths)-maxPatchPaths))
			break
		}
		part := w.spanLimit(p, maxPatchPathBytes, short) + " (" + f.ops[i]
		if i < len(f.oldPaths) && f.oldPaths[i] != "" {
			part += " from " + w.spanLimit(f.oldPaths[i], maxPatchPathBytes, short)
		}
		if digests && i < len(f.after) && f.after[i] != "" {
			part += ", after " + w.span(hexPrefix(f.after[i], 12), short)
		}
		parts = append(parts, part+")")
	}
	return "Files: " + strings.Join(parts, ", ") + "."
}

// hiddenDiffDigestNote decides whether the digest of a diff the document does not
// show may be printed: it may not when a redaction rule would change the diff (the
// rules are run on it here, and their hits are not counted in Export notes, since
// nothing of it is shown) or when it is too large to check. It returns the note
// that stands where the digest would, or "" when the digest may be shown.
func hiddenDiffDigestNote(diff string, ro redactOptions) string {
	if len(diff) > maxRedactBytes {
		return noDigestTooLargeNote
	}
	cleaned, _ := cleanExportText(diff)
	if _, hits := redactCounted(cleaned, ro); hits.Any() {
		return noDigestHiddenNote
	}
	return ""
}

// proposalDiff prepares a proposal's recorded diff: cleaned, redacted whole, then
// trimmed within the document's diff budget. The digest in its markers is the
// diff's own, and only for a diff no rule changed.
func (w *docWriter) proposalDiff(p *Proposal) diffTrim {
	res := prepareDiff(p.Diff, w.ro, &w.notes, w.budget)
	switch {
	case !res.Shown:
		w.rn.diffsBudgetSpent++
	case res.LinesCut > 0 || res.FirstLineCut:
		w.rn.diffsCut++
	}
	return res
}

// proposalDiffBlock writes a prepared proposal diff in a diff fence, or, when the
// budget was spent, the replacement line.
func (w *docWriter) proposalDiffBlock(p *Proposal, res diffTrim) {
	label := fmt.Sprintf("Diff of proposal %d", p.N)
	if !res.Shown {
		w.bullet(res.Shortened, label+": "+res.Text)
		return
	}
	w.fenced(label, fenceDiff, res.Text, res.Shortened)
}

// ---------------------------------------------------------------------------
// Commands (design 2.5)
// ---------------------------------------------------------------------------

// quoteArgv writes argv as the m8-d8 card shows a command: the elements joined by
// single spaces, an element that is empty or holds a space, tab, double quote or
// backslash written with strconv.Quote.
func quoteArgv(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || strings.ContainsAny(a, " \t\"\\") {
			parts[i] = strconv.Quote(a)
		} else {
			parts[i] = a
		}
	}
	return strings.Join(parts, " ")
}

// baseName is the last element of a path written with either separator.
func baseName(s string) string {
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		return s[i+1:]
	}
	return s
}

// outputOmission returns the reason a command's output is left out whole, or ""
// when it is shown (design 2.5): --no-output, a command that prints environment
// values, or one that names a credential file. The checks are on the argv alone.
// An element is read both whole and word by word, so `sh -c "cat .env"` is caught;
// that is the restrictive reading and can over-match a word that only looks like
// a credential name.
func outputOmission(argv []string, omitOutput bool) string {
	if omitOutput {
		return "omitted by --no-output"
	}
	if len(argv) > 0 {
		switch strings.ToLower(baseName(argv[0])) {
		case "env", "printenv", "set", "export", "declare", "compgen":
			return "the command prints environment values"
		}
	}
	for _, a := range argv {
		if isCredentialName(a) {
			return "the command names a credential file"
		}
		for _, word := range strings.Fields(a) {
			if isCredentialName(word) {
				return "the command names a credential file"
			}
		}
	}
	return ""
}

// commandReading is how a run_command result reads.
type commandReading struct {
	// text is the fixed reading; detail, when not empty, is log text that follows
	// it in a span (a signal's name).
	text, detail string
	// output is the process's own output, with a command_failed header removed.
	output string
}

// classifyCommand reads a run_command result by the rows of design 2.5, from the
// start of its text. A nil result is "no result recorded".
func classifyCommand(res *scanResult) commandReading {
	if res == nil {
		return commandReading{text: "no result recorded"}
	}
	if res.OK {
		return commandReading{text: "exit 0", output: res.Content}
	}
	c := res.Content
	// A failed result is "kind: message", then a blank line and any output; the
	// header goes and the fence holds the process's output only.
	outputAfterHeader := func() string {
		if _, rest, ok := strings.Cut(c, "\n\n"); ok {
			return rest
		}
		return ""
	}
	switch {
	case strings.HasPrefix(c, TextCommandExitPrefix):
		head, _, _ := strings.Cut(c, "\n")
		n := strings.TrimPrefix(head, TextCommandExitPrefix)
		if v, err := strconv.Atoi(n); err == nil {
			return commandReading{text: fmt.Sprintf("exit %d", v), output: outputAfterHeader()}
		}
		return commandReading{text: "failed (command_failed)", output: outputAfterHeader()}
	case strings.HasPrefix(c, TextCommandSignalPrefix):
		head, _, _ := strings.Cut(c, "\n")
		return commandReading{text: "ended by signal", detail: strings.TrimPrefix(head, TextCommandSignalPrefix), output: outputAfterHeader()}
	case strings.HasPrefix(c, TextCommandNotStartedPrefix), strings.HasPrefix(c, TextCommandRunFailedPrefix):
		return commandReading{text: "did not start", output: outputAfterHeader()}
	case strings.HasPrefix(c, TextCommandTimeoutPrefix):
		return commandReading{text: "timed out"}
	case strings.HasPrefix(c, TextCommandCancelled):
		return commandReading{text: "cancelled"}
	case c == TextCommandRejected:
		return commandReading{text: "rejected by the user or the approval policy"}
	case strings.HasPrefix(c, TextCommandDeniedPrefix):
		return commandReading{text: "denied by policy"}
	case strings.HasPrefix(c, TextPolicyDeniedPrefix):
		return commandReading{text: "refused (policy_denied)"}
	}
	if r, ok := agentReading(c); ok {
		return commandReading{text: r}
	}
	kind := failureKind(c)
	if kind == "command_failed" {
		return commandReading{text: "failed (command_failed)", output: outputAfterHeader()}
	}
	return commandReading{text: "refused (" + kind + ")"}
}

// commands writes the Commands section (design 2.5).
func (w *docWriter) commands(calls []*scanCall, opts ExportOptions) {
	w.section("Commands")
	if len(calls) == 0 {
		w.none()
		return
	}
	for i, c := range calls {
		if i == maxCommands {
			w.bullet(0, fmt.Sprintf("%d more not shown", len(calls)-maxCommands))
			w.capNote("Commands", maxCommands, len(calls))
			break
		}
		w.command(i+1, c, opts)
	}
	w.endBlock()
}

// command writes one command: the bullet with its argv, cwd, timeout and result,
// and then its output in a console fence or the reason it is not shown.
func (w *docWriter) command(n int, c *scanCall, opts ExportOptions) {
	var in struct {
		Argv           []string `json:"argv"`
		Cwd            string   `json:"cwd"`
		TimeoutSeconds int      `json:"timeout_seconds"`
	}
	inputOK := decodeInput(c.Input, &in)

	var short int
	text := fmt.Sprintf("Command %d%s: ", n, turnPrefix(c.Turn))
	if inputOK {
		text += "argv " + w.span(quoteArgv(in.Argv), &short)
		if in.Cwd != "" && in.Cwd != "." {
			text += ", cwd " + w.span(in.Cwd, &short)
		}
		if in.TimeoutSeconds > 0 {
			text += fmt.Sprintf(", timeout %d seconds", in.TimeoutSeconds)
		}
	} else {
		text += "input could not be read"
	}
	reading := classifyCommand(c.Result)
	text += ", result: " + reading.text
	if reading.detail != "" {
		text += " " + w.span(reading.detail, &short)
	}
	capped := c.Result != nil && c.Result.Truncated
	if capped {
		text += ", output capped by the tool"
	}
	w.bullet(short, text)

	label := fmt.Sprintf("Output of command %d", n)
	if c.Result == nil || !c.Result.ContentKept {
		return
	}
	if why := outputOmission(in.Argv, opts.OmitOutput); why != "" {
		w.rn.outputsOmitted++
		w.bullet(0, label+": [output omitted: "+why+"]")
		return
	}
	if strings.TrimSpace(reading.output) == "" {
		w.bullet(0, label+": none")
		return
	}
	trim := prepareOutput(reading.output, w.ro, &w.notes)
	if trim.LinesOmitted > 0 {
		w.rn.outputsHeadTailCut++
	}
	if trim.ByteCapped {
		w.rn.outputsByteCapped++
	}
	w.rn.outputLinesCut += trim.LinesCut
	w.fenced(label, fenceConsole, trim.Text, trim.Shortened)
}

// ---------------------------------------------------------------------------
// Commits (design 6.1, step 5e)
// ---------------------------------------------------------------------------

// commitsSection writes the Commits section, and only when the log holds a commit
// line: it is the one section left out when empty (design 2). Each listed commit is
// one bullet with its ordinal, its turn, the first 12 digits of its id and its
// subject (cleaned, redacted whole, then cut to maxCommitSubjectShownRunes), and a
// second bullet with its file names, each cleaned, redacted and cut at the 1 KiB
// span cap in a span of its own. A name is data, not a path to be trusted: a
// backslash, a name m8-d9 cut at 512 bytes and any other shape are shown as they
// read, never refused or resolved.
//
// Caps, each with its marker and a line in Export notes: maxCommits commits (then
// "N more commits not shown"); maxCommitFilesEach names a commit and
// maxCommitFileNames names in the whole section (then "and N more not shown" on the
// commit whose names were cut).
func (w *docWriter) commitsSection(sc *sessionScan) {
	if sc.CommitCount == 0 {
		return
	}
	w.section("Commits")
	names, namesTotal := 0, 0
	for i, c := range sc.Commits {
		var s int
		text := fmt.Sprintf("Commit %d%s: ", i+1, turnPrefix(c.Turn)) + w.spanBytes(c.ID, 12, &s) +
			", subject " + w.spanRunes(c.Subject, maxCommitSubjectShownRunes, &s)
		w.bullet(s, text)

		label := fmt.Sprintf("Files of commit %d: ", i+1)
		namesTotal += c.FileCount
		if c.FileCount == 0 {
			w.bullet(0, label+"none")
			continue
		}
		var fs int
		var parts []string
		for _, f := range c.Files {
			if names == maxCommitFileNames {
				break
			}
			parts = append(parts, w.span(f, &fs))
			names++
		}
		more := c.FileCount - len(parts)
		switch {
		case len(parts) == 0:
			w.bullet(0, label+fmt.Sprintf("%d not shown", more))
		case more > 0:
			w.bullet(fs, label+strings.Join(parts, ", ")+fmt.Sprintf(" and %d more not shown", more))
		default:
			w.bullet(fs, label+strings.Join(parts, ", "))
		}
	}
	if more := sc.CommitCount - len(sc.Commits); more > 0 {
		w.bullet(0, fmt.Sprintf("%d more commits not shown", more))
		w.capNote("Commits", len(sc.Commits), sc.CommitCount)
	}
	w.capNote("Commit file names", names, namesTotal)
	w.endBlock()
}

// ---------------------------------------------------------------------------
// Session events, Cost, Final report
// ---------------------------------------------------------------------------

// events writes the Session events section: one bullet per event in file order,
// each with its turn when one is open, at most maxEvents (design 2.1).
func (w *docWriter) events(sc *sessionScan) {
	w.section("Session events")
	if len(sc.Events) == 0 {
		w.none()
		return
	}
	for i, ev := range sc.Events {
		if i == maxEvents {
			w.bullet(0, fmt.Sprintf("%d more events not shown", len(sc.Events)-maxEvents))
			w.capNote("Session events", maxEvents, len(sc.Events))
			break
		}
		var s int
		text := w.eventText(ev, &s)
		if ev.Turn > 0 {
			text = fmt.Sprintf("Turn %d: ", ev.Turn) + text
		}
		w.bullet(s, text)
	}
	w.endBlock()
}

// eventText is the text of one event bullet. Every string from the log is in a
// span; nothing of a compaction's summary is kept (design 2.2).
func (w *docWriter) eventText(ev scanEvent, s *int) string {
	switch d := ev.Data.(type) {
	case nudgeEvent:
		text := fmt.Sprintf("nudge for turn %d: %d applied patches had no command run after them", d.Turn, d.Patches)
		if len(d.Command) > 0 {
			text += ", configured command " + w.span(quoteArgv(d.Command), s)
		}
		return text
	case undoEvent:
		if d.OK {
			return fmt.Sprintf("undo of checkpoint %d: ok", d.Seq)
		}
		return fmt.Sprintf("undo of checkpoint %d: failed", d.Seq)
	case readOnlyEvent:
		return "session made read-only by hook " + w.span(d.Hook, s) + " for event " + w.span(d.Event, s) + ", reason " + w.span(d.Reason, s)
	case hookRanEvent:
		text := "hook " + w.span(d.Name, s) + " for event " + w.span(d.Event, s) + ", source " + w.span(d.Source, s) + fmt.Sprintf(", exit code %d", d.ExitCode)
		if d.Error != "" {
			text += ", error " + w.span(d.Error, s)
		}
		return text
	case approvalScopeGrantedEvent:
		return "session grant for action " + w.span(d.Action, s) + " with pattern " + w.span(d.Pattern, s)
	case approvalScopesClearedEvent:
		return "all session grants cleared"
	case compactionAppliedEvent:
		return fmt.Sprintf("compaction of messages %d to %d", d.ReplacedFrom, d.ReplacedTo)
	}
	return "event of type " + w.span(ev.Type, s)
}

// usdText writes a dollar figure as "$%.4f".
func usdText(v float64) string { return fmt.Sprintf("$%.4f", v) }

// cost writes the Cost section (design 2.6): tokens always, money only when the
// log makes it exact enough.
func (w *docWriter) cost(sc *sessionScan, opts ExportOptions) {
	w.section("Cost")
	if len(sc.Segments) == 0 {
		w.bullet(0, "Tokens: none recorded")
		w.bullet(0, "Cost: not computed (the log holds no usage lines)")
		w.endBlock()
		return
	}
	u := sc.Usage
	w.bullet(0, fmt.Sprintf("Tokens, all calls: input %d, output %d, cache read %d, cache write %d",
		u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens))
	var cIn, cOut, cRead, cWrite int64
	var cCalls int
	anyTurnCall, unnamedTurnCall := false, false
	for _, seg := range sc.Segments {
		cCalls += seg.CompactionCalls
		cIn += seg.CompactionInput
		cOut += seg.CompactionOutput
		cRead += seg.CompactionCacheRead
		cWrite += seg.CompactionCacheWrite
		if seg.TurnCalls > 0 {
			anyTurnCall = true
			if seg.Model < 0 {
				unnamedTurnCall = true
			}
		}
	}
	if cCalls > 0 {
		w.bullet(0, fmt.Sprintf("Compaction calls: %d, input %d, output %d, cache read %d, cache write %d, unpriced (their endpoint is not named in the log)",
			cCalls, cIn, cOut, cRead, cWrite))
	}

	// The first reason money cannot be computed, in the order of design 2.6; empty
	// when it can.
	reason := ""
	switch {
	case !anyTurnCall:
		reason = "the log holds no model calls"
	case opts.Price == nil && opts.CatalogFailed:
		reason = "the model catalog did not load"
	case opts.Price == nil:
		reason = "no price list was given"
	case unnamedTurnCall:
		reason = "the log names no model"
	default:
		for _, f := range sc.Fallbacks {
			if f.OK {
				reason = "a fallback endpoint answered some calls"
				break
			}
		}
	}
	usd := make([]float64, len(sc.Segments))
	unpriced := "" // the first model, in file order, with no per-token price
	if reason == "" {
		for i, seg := range sc.Segments {
			if seg.TurnCalls == 0 {
				continue
			}
			v, ok := opts.Price(sc.Models[seg.Model].Model, seg.Input, seg.Output, seg.CacheRead, seg.CacheWrite)
			if !ok {
				unpriced = sc.Models[seg.Model].Model
				break
			}
			usd[i] = v
		}
	}
	if reason != "" || unpriced != "" {
		w.segments(sc, nil)
		var s int
		if unpriced != "" {
			sp := w.span(unpriced, &s)
			w.bullet(s, "Cost: not computed ("+sp+" has no per-token price)")
		} else {
			w.bullet(0, "Cost: not computed ("+reason+")")
		}
		w.endBlock()
		return
	}
	w.segments(sc, usd)
	total := 0.0
	for _, v := range usd {
		total += v
	}
	text := "Total: " + usdText(total) + ", an estimate at today's catalog rates"
	if len(sc.Segments) > maxCostSegments {
		text += fmt.Sprintf("; %d segments are not listed above but are in this total", len(sc.Segments)-maxCostSegments)
	}
	w.bullet(0, text)
	w.endBlock()
}

// segments writes one bullet per model segment, at most maxCostSegments: the
// model, the turn calls and their four token counts, and, when usd is not nil, the
// segment's cost. A segment's compaction calls are in the line above, not here.
func (w *docWriter) segments(sc *sessionScan, usd []float64) {
	for i, seg := range sc.Segments {
		if i == maxCostSegments {
			w.bullet(0, fmt.Sprintf("%d more segments not shown", len(sc.Segments)-maxCostSegments))
			w.capNote("Cost segments", maxCostSegments, len(sc.Segments))
			break
		}
		var s int
		name := "model not recorded"
		if seg.Model >= 0 {
			m := sc.Models[seg.Model]
			name = w.span(m.Endpoint, &s) + " / " + w.span(m.Model, &s)
		}
		text := fmt.Sprintf("%s: %d calls, input %d, output %d, cache read %d, cache write %d",
			name, seg.TurnCalls, seg.Input, seg.Output, seg.CacheRead, seg.CacheWrite)
		if usd != nil && seg.TurnCalls > 0 {
			text += ", " + usdText(usd[i])
		}
		w.bullet(s, text)
	}
}

// finalReport writes the Final report section: the last assistant message when it
// has text and no tool call, redacted, in a fence, cut at 32 KiB (design 2.1).
func (w *docWriter) finalReport(sc *sessionScan) {
	w.section("Final report")
	a := sc.LastAssistant
	switch {
	case a == nil || sc.UserAfterReply:
		w.line("No final report: the log ends before a reply.")
		w.line("")
	case a.Calls > 0:
		w.line("No final report: the log ends in a tool call.")
		w.line("")
	default:
		bt := prepareBlock(a.Text, maxReportBytes, w.ro, &w.notes)
		if bt.BytesCut > 0 {
			w.rn.reportCut++
		}
		w.fenced("Final report", fenceText, bt.Text, bt.Shortened)
		w.endBlock()
	}
}

// crossCheck compares the patches read as applied with the sealed checkpoints the
// scan found (design 2.4). It changes no state: it is a witness, and its result is
// one line in Export notes.
func (w *docWriter) crossCheck(sc *sessionScan, patches []*patchEntry) {
	applied, sealed := 0, 0
	for _, p := range patches {
		if p.state == patchApplied {
			applied++
		}
	}
	for _, cp := range sc.Checkpoints {
		if cp.Sealed {
			sealed++
		}
	}
	switch {
	case applied > 0 && len(sc.Checkpoints) == 0:
		w.rn.checkpointNote = fmt.Sprintf("Checkpoint cross-check: %d patches read as applied and no checkpoint line in the log (a session from before checkpoints)", applied)
	case applied != sealed:
		w.rn.checkpointNote = fmt.Sprintf("Checkpoint cross-check: %d patches read as applied, %d sealed checkpoints", applied, sealed)
	}
	for _, p := range sc.Proposals {
		matched := false
		for _, e := range patches {
			if e.proposal != nil && e.proposal.N == p.N {
				matched = true
				break
			}
		}
		if !matched {
			w.rn.proposalsUnmatched++
		}
	}
}

// ---------------------------------------------------------------------------
// Export notes
// ---------------------------------------------------------------------------

// exportNotes writes the Export notes section: what the export did to the
// document. It says what was left out or changed and never that nothing was.
func (w *docWriter) exportNotes(sc *sessionScan, g callGroups) {
	w.section("Export notes")
	n, r := &w.notes, &w.rn

	// The unknown record types are prepared first (cleaned, redacted, cut), and
	// what that did is added to the totals before they are written below, so the
	// totals include them.
	listed, moreNames, moreLines := sc.unknownTypes()
	for _, u := range listed {
		n.addPrepared(u.Shortened, u.TooLarge, u.Hits)
	}

	total := 0
	var parts []string
	for i, c := range n.redactions {
		if c > 0 {
			total += c
			parts = append(parts, fmt.Sprintf("%s %d", redactRuleNames[i], c))
		}
	}
	if total == 0 {
		w.bullet(0, "Values redacted: none")
	} else {
		w.bullet(0, fmt.Sprintf("Values redacted: %d (%s)", total, strings.Join(parts, ", ")))
	}
	count := func(label string, v int) {
		if v > 0 {
			w.bullet(0, fmt.Sprintf("%s: %d", label, v))
		}
	}
	count("Backtick runs shortened", n.backtickRunsShortened)
	count("Values too large to show", n.valuesTooLarge)
	count("Spans cut at their size limit", r.spansCut)
	count("Command outputs cut to head and tail lines", r.outputsHeadTailCut)
	count("Command outputs cut to 8 KiB", r.outputsByteCapped)
	count("Output lines cut at 240 characters", r.outputLinesCut)
	count("Command outputs omitted", r.outputsOmitted)
	count("Task cut to 8 KiB", r.taskCut)
	count("Final report cut to 32 KiB", r.reportCut)
	count("Proposal diffs cut", r.diffsCut)
	count("Proposal diffs not shown because the diff budget was spent", r.diffsBudgetSpent)
	count("Proposal diffs redacted (diff redacted, no digest printed)", r.diffsRedacted)
	for _, l := range r.capLines {
		w.bullet(0, "Cap reached, "+l)
	}

	for _, u := range listed {
		// The name is already cleaned, redacted and cut; the span is computed before
		// the bullet call because Go does not fix the order in which an argument list
		// reads a variable and runs a call that changes it (review 4c-2 W3).
		nameSpan := codeSpan(u.Name)
		w.bullet(u.Shortened, "Unknown record type "+nameSpan+fmt.Sprintf(" skipped: %d lines", u.Count))
	}
	if moreNames > 0 || moreLines > 0 {
		w.bullet(0, fmt.Sprintf("More unknown record types not listed: %d names, %d lines", moreNames, moreLines))
	}
	if len(g.other) > 0 {
		calls := 0
		for _, c := range g.other {
			calls += c.ok + c.failed + c.none
		}
		w.bullet(0, fmt.Sprintf("Tool calls with no section of their own: %d calls to %d tool names (counted under Searches)", calls, len(g.other)))
	}
	count("Patches whose result text the export did not recognise", r.unclassified)
	count("Proposals whose recorded diff differs from the call's input", r.proposalsDiffer)
	count("Proposals not matched to an apply_patch call (not shown)", r.proposalsUnmatched)
	count("turn.completed lines with no open turn", sc.StrayCompleted)
	if r.checkpointNote != "" {
		w.bullet(0, r.checkpointNote)
	}
	w.endBlock()
}
