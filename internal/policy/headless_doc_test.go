package policy

// Tests 9 and 12 of the m8-d11 design: the approval file section of
// doc/headless.md against the parser (the keys, the limits, the examples) and
// the placement and required phrases of its warnings. They are in this package
// so they see fileTopKeys, errFileApprovesNothing and the limits.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// headlessDocPath is the page, relative to this package's folder.
var headlessDocPath = filepath.Join("..", "..", "doc", "headless.md")

// readHeadlessDoc returns the text of doc/headless.md.
func readHeadlessDoc(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(headlessDocPath) // #nosec G304 -- the documentation page, a constant path under the module
	if err != nil {
		t.Fatalf("read %s: %v", headlessDocPath, err)
	}
	return string(b)
}

// ── The section reader ──────────────────────────────────────────────────────
//
// One rule for every test that reads a part of the page: a heading is a line,
// outside a code fence, that starts with one to six "#" and a space, and a
// section is its heading line and every line after it up to, not including, the
// next heading of the same or a higher level. This is a copy: the same reader,
// with the same four controls (TestPageSectionReader), is held in each package
// whose tests read a section (m8-d11 design, section 8).

// pageHeading is one heading line: its level, its text and its line index.
type pageHeading struct {
	Level int
	Text  string
	Index int
}

// headingLine matches a heading line.
var headingLine = regexp.MustCompile(`^(#{1,6}) (.*)$`)

// pageHeadings returns every heading of lines that is outside a code fence.
func pageHeadings(lines []string) []pageHeading {
	var out []pageHeading
	inFence := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if m := headingLine.FindStringSubmatch(l); m != nil {
			out = append(out, pageHeading{Level: len(m[1]), Text: strings.TrimRight(m[2], " \t"), Index: i})
		}
	}
	return out
}

// pageSection returns the half-open range [start, end) of the lines of the
// section whose heading has the given level and text. It is an error when no
// heading, or more than one, has that level and text.
func pageSection(lines []string, level int, text string) (start, end int, err error) {
	hs := pageHeadings(lines)
	found := -1
	for i, h := range hs {
		if h.Level != level || h.Text != text {
			continue
		}
		if found >= 0 {
			return 0, 0, fmt.Errorf("the heading %q appears twice", strings.Repeat("#", level)+" "+text)
		}
		found = i
	}
	if found < 0 {
		return 0, 0, fmt.Errorf("there is no heading %q", strings.Repeat("#", level)+" "+text)
	}
	start, end = hs[found].Index, len(lines)
	for _, h := range hs[found+1:] {
		if h.Level <= level {
			end = h.Index
			break
		}
	}
	return start, end, nil
}

// TestPageSectionReader is the control of the section reader: a heading at the
// same level ends a section, a deeper one does not, a "#" line inside a code
// fence is not a heading, and a heading that appears twice is a failure when a
// test names it.
func TestPageSectionReader(t *testing.T) {
	lines := strings.Split(strings.Join([]string{
		"# Title",
		"## A",
		"a text",
		"### A1",
		"deep text",
		"```sh",
		"# a comment, not a heading",
		"```",
		"after the fence",
		"## B",
		"b text",
		"## B",
		"",
	}, "\n"), "\n")

	start, end, err := pageSection(lines, 2, "A")
	if err != nil {
		t.Fatal(err)
	}
	if lines[start] != "## A" || lines[end] != "## B" {
		t.Errorf("section A runs from %q to %q, want it to end at the next same-level heading", lines[start], lines[end])
	}
	body := strings.Join(lines[start:end], "\n")
	if !strings.Contains(body, "deep text") {
		t.Error("a deeper heading ended the section")
	}
	if !strings.Contains(body, "after the fence") {
		t.Error("a # line inside a code fence ended the section")
	}
	if start1, end1, err := pageSection(lines, 3, "A1"); err != nil || lines[end1] != "## B" || lines[start1] != "### A1" {
		t.Errorf("section A1 ends at %d (%v), want the next higher heading", end1, err)
	}
	for _, h := range pageHeadings(lines) {
		if strings.Contains(h.Text, "comment") {
			t.Errorf("a line inside a code fence was read as a heading: %q", h.Text)
		}
	}
	if _, _, err := pageSection(lines, 2, "B"); err == nil {
		t.Error("a heading that appears twice was not a failure")
	}
	if _, _, err := pageSection(lines, 2, "Missing"); err == nil {
		t.Error("a heading that is absent was not a failure")
	}
}

// fencedBlock is one fenced code block: its language word, the indexes of its
// two fence lines and its body.
type fencedBlock struct {
	Lang        string
	Open, Close int
	Body        []string
}

// fencedBlocks returns the closed fenced blocks of lines, in order.
func fencedBlocks(lines []string) []fencedBlock {
	var out []fencedBlock
	open := -1
	lang := ""
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if !strings.HasPrefix(t, "```") {
			continue
		}
		if open < 0 {
			open, lang = i, strings.TrimSpace(strings.TrimPrefix(t, "```"))
			continue
		}
		out = append(out, fencedBlock{Lang: lang, Open: open, Close: i, Body: lines[open+1 : i]})
		open = -1
	}
	return out
}

// splitCells returns the trimmed cells of one table line. A "\|" is a pipe
// inside a cell.
func splitCells(line string) []string {
	s := strings.TrimSpace(line)
	s = strings.TrimSuffix(strings.TrimPrefix(s, "|"), "|")
	s = strings.ReplaceAll(s, `\|`, "\x00")
	parts := strings.Split(s, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(strings.ReplaceAll(parts[i], "\x00", "|"))
	}
	return parts
}

// separatorCell matches one cell of a table's separator row.
var separatorCell = regexp.MustCompile(`^:?-+:?$`)

// firstTable returns the rows of the first table in lines, outside code fences,
// header row first and separator row left out.
func firstTable(lines []string) [][]string {
	var rows [][]string
	inFence := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") {
			inFence = !inFence
			if len(rows) > 0 {
				break
			}
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(t, "|") {
			rows = append(rows, splitCells(t))
			continue
		}
		if len(rows) > 0 {
			break
		}
	}
	if len(rows) >= 2 && !slices.ContainsFunc(rows[1], func(c string) bool { return !separatorCell.MatchString(c) }) {
		rows = append(rows[:1:1], rows[2:]...)
	}
	return rows
}

// TestPageTableReader is the control of the table reader (splitCells,
// separatorCell and firstTable), the same cases as in each package that holds a
// copy of it: a table inside a code fence is not read, the separator row is left
// out, "\|" is a pipe inside a cell, cells are trimmed, a table ends at the first
// line that is not a row, a table with no separator row keeps its second row,
// and a page with no table gives no rows.
func TestPageTableReader(t *testing.T) {
	lines := strings.Split(strings.Join([]string{
		"```",
		"| in | fence |",
		"| - | - |",
		"```",
		"text",
		"|  A  | B \\| C |",
		"| --- | :-: |",
		"| 1 | 2 |",
		"| 3 | 4 |",
		"after",
		"| later | table |",
	}, "\n"), "\n")
	if got, want := fmt.Sprintf("%q", firstTable(lines)), `[["A" "B | C"] ["1" "2"] ["3" "4"]]`; got != want {
		t.Errorf("firstTable = %s, want %s", got, want)
	}
	if got, want := fmt.Sprintf("%q", firstTable([]string{"| a | b |", "| c | d |", "```"})), `[["a" "b"] ["c" "d"]]`; got != want {
		t.Errorf("a table with no separator row, ended by a fence: firstTable = %s, want %s", got, want)
	}
	if rows := firstTable([]string{"no table here", "```", "| a |", "```"}); len(rows) != 0 {
		t.Errorf("a page with no table gave rows %q", rows)
	}
	if got, want := fmt.Sprintf("%q", splitCells(" | x | y\\|z | ")), `["x" "y|z"]`; got != want {
		t.Errorf("splitCells = %s, want %s", got, want)
	}
	for _, c := range []string{"---", ":-:", "-:", ":--"} {
		if !separatorCell.MatchString(c) {
			t.Errorf("separatorCell did not match %q", c)
		}
	}
	for _, c := range []string{"", "a-", "--x", "::", "- -"} {
		if separatorCell.MatchString(c) {
			t.Errorf("separatorCell matched %q", c)
		}
	}
}

// mustChange returns s with the first old replaced by repl, and fails the test
// when old is not in s, so a control cannot pass by changing nothing.
func mustChange(t *testing.T, s, old, repl string) string {
	t.Helper()
	if !strings.Contains(s, old) {
		t.Fatalf("control: the page has no %q to change", old)
	}
	return strings.Replace(s, old, repl, 1)
}

// anyContains reports whether any of problems contains want.
func anyContains(problems []string, want string) bool {
	return slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, want) })
}

// cutSection returns the lines of the section (level, text) of page, and the
// page without them, and the index in the rest where the section began. It fails
// the test when the section is not unique.
func cutSection(t *testing.T, lines []string, level int, text string) (cut, rest []string, at int) {
	t.Helper()
	start, end, err := pageSection(lines, level, text)
	if err != nil {
		t.Fatalf("control: %v", err)
	}
	cut = slices.Clone(lines[start:end])
	rest = append(slices.Clone(lines[:start]), lines[end:]...)
	return cut, rest, start
}

// insertAt returns lines with block inserted before index at.
func insertAt(lines []string, at int, block []string) []string {
	out := slices.Clone(lines[:at])
	out = append(out, block...)
	return append(out, lines[at:]...)
}

// ── Test 9: the keys and the examples ───────────────────────────────────────

// keyNames returns the dotted name of every key the parser knows, from
// fileTopKeys, filePatchKeys and fileCommandKeys.
func keyNames() []string {
	var out []string
	for _, k := range fileTopKeys {
		switch k {
		case "commands":
			for _, c := range fileCommandKeys {
				out = append(out, "commands."+c)
			}
		case "patches":
			for _, p := range filePatchKeys {
				out = append(out, "patches."+p)
			}
		default:
			out = append(out, k)
		}
	}
	return out
}

// limitPhrases are the limits the page states, built from the constants.
func limitPhrases() []string {
	return []string{
		fmt.Sprintf("%d KiB", FileMaxBytes>>10),
		fmt.Sprint(FileMaxEntries),
		fmt.Sprintf("%d bytes", FileMaxEntryBytes),
		fmt.Sprintf("%d to %d", FileMaxLinesMin, FileMaxLinesMax),
	}
}

// keysProblems compares the first table of "### Keys" with the key lists of the
// parser, in both directions, and requires the section to state each limit.
func keysProblems(page string) []string {
	lines := strings.Split(page, "\n")
	start, end, err := pageSection(lines, 3, "Keys")
	if err != nil {
		return []string{err.Error()}
	}
	rows := firstTable(lines[start:end])
	if len(rows) < 2 {
		return []string{"the Keys section holds no table"}
	}
	var problems []string
	seen := map[string]bool{}
	for _, r := range rows[1:] {
		name := strings.Trim(r[0], "`")
		if seen[name] {
			problems = append(problems, fmt.Sprintf("the key %q has two rows", name))
		}
		seen[name] = true
	}
	want := keyNames()
	for _, k := range want {
		if !seen[k] {
			problems = append(problems, fmt.Sprintf("the parser knows the key %q and the page has no row for it", k))
		}
	}
	for k := range seen {
		if !slices.Contains(want, k) {
			problems = append(problems, fmt.Sprintf("the page has a row for %q, which the parser does not know", k))
		}
	}
	text := strings.Join(lines[start:end], "\n")
	for _, p := range limitPhrases() {
		if !strings.Contains(text, p) {
			problems = append(problems, fmt.Sprintf("the Keys section does not state the limit %q", p))
		}
	}
	return problems
}

// TestApprovalFileDocKeys pins the keys table of doc/headless.md to the keys the
// parser knows, and the limits it states to the constants. Each rule has a
// control: a copy of the page with the fault fails it.
func TestApprovalFileDocKeys(t *testing.T) {
	page := readHeadlessDoc(t)
	if got := keyNames(); len(got) < 7 {
		t.Fatalf("read %d key names, want at least 7: %q", len(got), got)
	}
	if problems := keysProblems(page); len(problems) > 0 {
		t.Fatalf("the keys section does not match the parser:\n  %s", strings.Join(problems, "\n  "))
	}

	lines := strings.Split(page, "\n")
	i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "| `paths_deny` |") })
	if i < 0 {
		t.Fatal("control: no row for paths_deny")
	}
	removed := strings.Join(append(slices.Clone(lines[:i]), lines[i+1:]...), "\n")
	if p := keysProblems(removed); len(p) != 1 || !strings.Contains(p[0], "paths_deny") {
		t.Errorf("control: a row removed gave %q, want one message naming paths_deny", p)
	}
	added := mustChange(t, page, "| `paths_deny` |", "| `bogus` | A key the parser does not know. | None. |\n| `paths_deny` |")
	if p := keysProblems(added); len(p) != 1 || !strings.Contains(p[0], "bogus") {
		t.Errorf("control: a row added gave %q, want one message naming bogus", p)
	}
	twice := mustChange(t, page, "| `paths_deny` |", "| `paths_deny` | Twice. | None. |\n| `paths_deny` |")
	if p := keysProblems(twice); len(p) != 1 || !strings.Contains(p[0], "two rows") {
		t.Errorf("control: a row twice gave %q, want one message", p)
	}
	// A key renamed is two faults, one in each direction.
	renamed := mustChange(t, page, "| `paths_deny` |", "| `paths_dny` |")
	if p := keysProblems(renamed); len(p) != 2 {
		t.Errorf("control: a key renamed gave %q, want one message for each direction", p)
	}
	for _, limit := range limitPhrases() {
		// The phrase is removed from the whole Keys section, where it may appear more than once.
		ls := slices.Clone(lines)
		start, end, err := pageSection(ls, 3, "Keys")
		if err != nil {
			t.Fatal(err)
		}
		for j := start; j < end; j++ {
			ls[j] = strings.ReplaceAll(ls[j], limit, "x")
		}
		if p := keysProblems(strings.Join(ls, "\n")); !anyContains(p, fmt.Sprintf("%q", limit)) {
			t.Errorf("control: the limit %q removed gave %q, want a message naming it", limit, p)
		}
	}
}

// refusedHeading and examplesHeading are the headings test 9 finds the examples
// by: the H4 of the one refused file, inside the H3 of the examples.
const (
	examplesHeading = "Examples"
	refusedHeading  = "A file the code refuses"
)

// exampleBlocks splits the toml blocks of "### Examples" into the refused one
// (inside "#### A file the code refuses") and the accepted ones. The indexes are
// lines of the page.
func exampleBlocks(lines []string) (refused, accepted []fencedBlock, err error) {
	exStart, exEnd, err := pageSection(lines, 3, examplesHeading)
	if err != nil {
		return nil, nil, err
	}
	inEx := lines[exStart:exEnd]
	rs, re, err := pageSection(inEx, 4, refusedHeading)
	if err != nil {
		return nil, nil, err
	}
	for _, b := range fencedBlocks(inEx) {
		if b.Lang != "toml" {
			continue
		}
		b.Open, b.Close = b.Open+exStart, b.Close+exStart
		if b.Open >= rs+exStart && b.Open < re+exStart {
			refused = append(refused, b)
		} else {
			accepted = append(accepted, b)
		}
	}
	return refused, accepted, nil
}

// exampleProblems checks the examples of the page against ParseFile: the one
// block under "#### A file the code refuses" fails with the approves-nothing
// error, every other toml block of "### Examples" passes, at least two do, and at
// least one parses to a file that allows commits.
func exampleProblems(page string) []string {
	lines := strings.Split(page, "\n")
	refused, accepted, err := exampleBlocks(lines)
	if err != nil {
		return []string{err.Error()}
	}
	var problems []string
	if len(refused) != 1 {
		problems = append(problems, fmt.Sprintf("%s holds %d toml blocks, want exactly one", refusedHeading, len(refused)))
	}
	for _, b := range refused {
		_, err := ParseFile([]byte(strings.Join(b.Body, "\n")))
		if !errors.Is(err, errFileApprovesNothing) {
			problems = append(problems, fmt.Sprintf("the refused block at line %d gives %v, want the approves-nothing error", b.Open+1, err))
		}
	}
	commits := 0
	for _, b := range accepted {
		f, err := ParseFile([]byte(strings.Join(b.Body, "\n")))
		if err != nil {
			problems = append(problems, fmt.Sprintf("the accepted block at line %d is refused: %v", b.Open+1, err))
			continue
		}
		if f.Summary().Commit {
			commits++
		}
	}
	if len(accepted) < 2 {
		problems = append(problems, fmt.Sprintf("the examples hold %d accepted toml blocks, want at least 2", len(accepted)))
	}
	if commits == 0 {
		problems = append(problems, "no accepted example allows commits (Summary().Commit is false for all)")
	}
	return problems
}

// TestApprovalFileDocExamples runs every toml example of doc/headless.md through
// ParseFile, in the two classes the headings give. Each rule has a control.
func TestApprovalFileDocExamples(t *testing.T) {
	page := readHeadlessDoc(t)
	if problems := exampleProblems(page); len(problems) > 0 {
		t.Fatalf("the examples do not match the parser:\n  %s", strings.Join(problems, "\n  "))
	}

	lines := strings.Split(page, "\n")
	refused, accepted, err := exampleBlocks(lines)
	if err != nil {
		t.Fatal(err)
	}
	withBody := func(b fencedBlock, repl []string) string {
		out := slices.Clone(lines[:b.Open+1])
		out = append(out, repl...)
		return strings.Join(append(out, lines[b.Close:]...), "\n")
	}
	without := func(b fencedBlock) string {
		return strings.Join(append(slices.Clone(lines[:b.Open]), lines[b.Close+1:]...), "\n")
	}
	commitBlock := -1
	for i, b := range accepted {
		if strings.Contains(strings.Join(b.Body, "\n"), `commit = "allow"`) {
			commitBlock = i
		}
	}
	if commitBlock < 0 {
		t.Fatal("control: no accepted example holds commit = \"allow\"")
	}

	cases := []struct {
		name, want string
		page       string
	}{
		{"the refused block deleted", "holds 0 toml blocks", without(refused[0])},
		{"a second block under the refused heading", "holds 2 toml blocks", strings.Join(insertAt(lines, refused[0].Close+1, []string{"", "```toml", `commit = "allow"`, "```"}), "\n")},
		{"the refused block replaced by a good file", "want the approves-nothing error", withBody(refused[0], accepted[0].Body)},
		{"the accepted commit block deleted", "accepted toml blocks", without(accepted[commitBlock])},
		{"an accepted block made invalid", "is refused", withBody(accepted[0], []string{"this is = = not toml"})},
	}
	for _, c := range cases {
		if p := exampleProblems(c.page); !anyContains(p, c.want) {
			t.Errorf("control: %s gave %q, want a message containing %q", c.name, p, c.want)
		}
	}
	// With only the commit block left out of the accepted ones, no example allows
	// commits: the page with that block made a plain one is flagged for it alone.
	plain := withBody(accepted[commitBlock], []string{"[commands]", `allow = ["go test ./..."]`})
	if p := exampleProblems(plain); !anyContains(p, "allows commits") {
		t.Errorf("control: no accepted example with commit gave %q, want the commit message", p)
	}
}

// ── Test 12: the warnings and the placement ─────────────────────────────────

// approvalH3s are the H3s of "## The approval file", in this order and no others.
var approvalH3s = []string{"Keys", "Warnings", "The denial count", "`commit` in full", "Where the file may live", "Examples"}

// warningPhrases are the required phrases of the twelve warnings, one list for
// each row of the design's table. Each is found by fixed-string search, case
// sensitive, inside "### Warnings".
var warningPhrases = [][]string{
	{"not a sandbox"},
	{"no person present"},
	{"refused for every command", "go test *"},
	{"is not a complete list"},
	{"owns every entry"},
	{"git log -p"},
	{"grep -r"},
	{"opens paths on its own", "no folder root"},
	{"256 files"},
	{"repository marker", "bind mount", "renamed between"},
	{"read-only", "no run writes"},
	{"exit 4"},
}

// shadowPhrases are the four limits of the shadow guarantee, found inside
// "## Shadow runs".
var shadowPhrases = []string{"access times", "Kirsch's own files", "clean filter", "another process"}

// warningProblems checks the placement of the approval file's sections and the
// phrases of the warnings and of the shadow limits. It checks scope and not
// exclusivity: a phrase must appear inside its section, and may appear elsewhere.
func warningProblems(page string) []string {
	lines := strings.Split(page, "\n")
	aStart, aEnd, err := pageSection(lines, 2, "The approval file")
	if err != nil {
		return []string{err.Error()}
	}
	within := lines[aStart:aEnd]
	var problems []string

	var h3s, h4s []string
	for _, h := range pageHeadings(within) {
		switch h.Level {
		case 3:
			h3s = append(h3s, h.Text)
		case 4:
			h4s = append(h4s, h.Text)
		}
	}
	if !slices.Equal(h3s, approvalH3s) {
		problems = append(problems, fmt.Sprintf("the H3s of ## The approval file are %q, want %q in this order", h3s, approvalH3s))
	}
	if !slices.Equal(h4s, []string{refusedHeading}) {
		problems = append(problems, fmt.Sprintf("the H4s of ## The approval file are %q, want only %q", h4s, refusedHeading))
	}
	exS, exE, exErr := pageSection(within, 3, examplesHeading)
	if exErr == nil {
		for _, h := range pageHeadings(within) {
			if h.Level == 4 && (h.Index < exS || h.Index >= exE) {
				problems = append(problems, fmt.Sprintf("the H4 %q is outside ### Examples", h.Text))
			}
		}
		for _, b := range fencedBlocks(within) {
			if b.Lang == "toml" && (b.Open < exS || b.Open >= exE) {
				problems = append(problems, fmt.Sprintf("a toml block at line %d of the section is outside ### Examples", b.Open+1))
			}
		}
	} else {
		problems = append(problems, exErr.Error())
	}

	wS, wE, wErr := pageSection(within, 3, "Warnings")
	if wErr != nil {
		return append(problems, wErr.Error())
	}
	if inner := pageHeadings(within[wS+1 : wE]); len(inner) > 0 {
		problems = append(problems, fmt.Sprintf("### Warnings holds a heading of its own: %q", inner[0].Text))
	}
	warnings := strings.Join(within[wS:wE], "\n")
	for i, row := range warningPhrases {
		for _, p := range row {
			if !strings.Contains(warnings, p) {
				problems = append(problems, fmt.Sprintf("warning row %d: the ### Warnings section lacks %q", i+1, p))
			}
		}
	}

	sS, sE, sErr := pageSection(lines, 2, "Shadow runs")
	if sErr != nil {
		return append(problems, sErr.Error())
	}
	shadow := strings.Join(lines[sS:sE], "\n")
	for _, p := range shadowPhrases {
		if !strings.Contains(shadow, p) {
			problems = append(problems, fmt.Sprintf("shadow: the ## Shadow runs section lacks %q", p))
		}
	}
	return problems
}

// TestApprovalFileDocWarnings pins where the warnings and the examples sit in
// the approval file section, and that every warning carries its required phrase
// inside "### Warnings", so a warning cannot leave the format's page without a
// test failing. Each rule has a control on the real page, in memory.
func TestApprovalFileDocWarnings(t *testing.T) {
	page := readHeadlessDoc(t)
	if len(warningPhrases) != 12 {
		t.Fatalf("the test holds %d warning rows, want 12", len(warningPhrases))
	}
	if problems := warningProblems(page); len(problems) > 0 {
		t.Fatalf("the approval file section does not pass:\n  %s", strings.Join(problems, "\n  "))
	}
	lines := strings.Split(page, "\n")
	join := func(ls []string) string { return strings.Join(ls, "\n") }

	// Placement.
	cutW, restNoW, _ := cutSection(t, lines, 3, "Warnings")
	keysAt, _, err := pageSection(restNoW, 3, "Keys")
	if err != nil {
		t.Fatal(err)
	}
	_, exEnd, err := pageSection(restNoW, 3, examplesHeading)
	if err != nil {
		t.Fatal(err)
	}
	_, restNoDenial, _ := cutSection(t, lines, 3, "The denial count")
	keysS, _, err := pageSection(lines, 3, "Keys")
	if err != nil {
		t.Fatal(err)
	}
	wS, _, err := pageSection(lines, 3, "Warnings")
	if err != nil {
		t.Fatal(err)
	}
	placement := []struct {
		name, want string
		page       string
	}{
		{"the Warnings section removed", "the H3s of ## The approval file", join(restNoW)},
		{"### Warnings swapped with ### Keys", "the H3s of ## The approval file", join(insertAt(restNoW, keysAt, cutW))},
		{"### Warnings moved after ### Examples", "the H3s of ## The approval file", join(insertAt(restNoW, exEnd, cutW))},
		{"### The denial count removed", "the H3s of ## The approval file", join(restNoDenial)},
		{"an H4 inserted inside ### Warnings", "holds a heading of its own", join(insertAt(lines, wS+2, []string{"#### Stray", ""}))},
		{"a toml block moved into ### Keys", "outside ### Examples", join(insertAt(lines, keysS+2, []string{"```toml", `commands.allow = ["go test ./..."]`, "```", ""}))},
	}
	for _, c := range placement {
		if p := warningProblems(c.page); !anyContains(p, c.want) {
			t.Errorf("control: %s gave %q, want a message containing %q", c.name, p, c.want)
		}
	}

	// Phrases: each removed in turn from the Warnings section, one row at a time.
	wStart, wEnd, err := pageSection(lines, 3, "Warnings")
	if err != nil {
		t.Fatal(err)
	}
	removePhrase := func(phrase string) []string {
		ls := slices.Clone(lines)
		for j := wStart; j < wEnd; j++ {
			ls[j] = strings.ReplaceAll(ls[j], phrase, "")
		}
		return ls
	}
	for i, row := range warningPhrases {
		for _, phrase := range row {
			p := warningProblems(join(removePhrase(phrase)))
			if !anyContains(p, fmt.Sprintf("warning row %d:", i+1)) || !anyContains(p, fmt.Sprintf("%q", phrase)) {
				t.Errorf("control: the phrase %q of row %d removed gave %q, want a message naming the row and the phrase", phrase, i+1, p)
			}
		}
	}

	// A phrase that is present only outside the section does not count, including
	// one that is present only in the text of the refused example.
	_, refusedEnd, err := pageSection(lines, 4, refusedHeading)
	if err != nil {
		t.Fatal(err)
	}
	const moved = "refused for every command"
	outside := insertAt(removePhrase(moved), refusedEnd, []string{"This text says " + moved + ".", ""})
	if p := warningProblems(join(outside)); !anyContains(p, "warning row 3:") {
		t.Errorf("control: a phrase present only in the refused example's text gave %q, want a message for row 3", p)
	}

	// The shadow phrases, each removed in turn from the Shadow runs section.
	sStart, sEnd, err := pageSection(lines, 2, "Shadow runs")
	if err != nil {
		t.Fatal(err)
	}
	for _, phrase := range shadowPhrases {
		ls := slices.Clone(lines)
		for j := sStart; j < sEnd; j++ {
			ls[j] = strings.ReplaceAll(ls[j], phrase, "")
		}
		if p := warningProblems(join(ls)); !anyContains(p, "shadow:") || !anyContains(p, fmt.Sprintf("%q", phrase)) {
			t.Errorf("control: the shadow phrase %q removed gave %q, want a message naming it", phrase, p)
		}
	}
}
