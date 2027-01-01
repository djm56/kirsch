package main

// Test 10 of the m8-d11 design: the flags table and the exit codes table of
// doc/headless.md against runUsageText, the exit constants and statusFor. The
// tests are in this package so they see the unexported code.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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

// tableOf returns the first table of the section with the given H3 text, its
// header row removed, or an error when the section or the table is missing.
func tableOf(page, h3 string) ([][]string, error) {
	lines := strings.Split(page, "\n")
	start, end, err := pageSection(lines, 3, h3)
	if err != nil {
		return nil, err
	}
	rows := firstTable(lines[start:end])
	if len(rows) < 2 {
		return nil, fmt.Errorf("the section %q holds no table", h3)
	}
	return rows[1:], nil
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

// ── The flags table ─────────────────────────────────────────────────────────

// flagName matches a long flag.
var flagName = regexp.MustCompile(`--[a-z][a-z-]*`)

// usageFlags returns the long flag of each line of runUsageText under "Flags
// (before the task):", which is where the help text lists them.
func usageFlags() []string {
	var out []string
	in := false
	for _, l := range strings.Split(runUsageText, "\n") {
		switch {
		case l == "Flags (before the task):":
			in = true
		case in && strings.TrimSpace(l) == "":
			return out
		case in && strings.HasPrefix(l, "  -"):
			out = append(out, flagName.FindString(l))
		}
	}
	return out
}

// flagProblems compares the first table of "### Flags" with the help text, in
// both directions.
func flagProblems(page string) []string {
	rows, err := tableOf(page, "Flags")
	if err != nil {
		return []string{err.Error()}
	}
	var problems []string
	seen := map[string]bool{}
	for _, r := range rows {
		names := flagName.FindAllString(r[0], -1)
		if len(names) != 1 {
			problems = append(problems, fmt.Sprintf("the flag cell %q must name exactly one --flag", r[0]))
			continue
		}
		if seen[names[0]] {
			problems = append(problems, fmt.Sprintf("the flag %s has two rows", names[0]))
		}
		seen[names[0]] = true
	}
	want := usageFlags()
	for _, f := range want {
		if !seen[f] {
			problems = append(problems, fmt.Sprintf("the help text lists %s and the page has no row for it", f))
		}
	}
	for f := range seen {
		if !slices.Contains(want, f) {
			problems = append(problems, fmt.Sprintf("the page has a row for %s, which the help text does not list", f))
		}
	}
	return problems
}

// TestHeadlessDocFlags pins the flags table of doc/headless.md to runUsageText:
// one row for each flag the help lists, and no row for another. Each rule has a
// control: a copy of the page with the fault fails it.
func TestHeadlessDocFlags(t *testing.T) {
	page := readHeadlessDoc(t)
	if got := usageFlags(); len(got) < 10 || slices.Contains(got, "") {
		t.Fatalf("read %d flags from the help text, want at least 10 and none empty: %q", len(got), got)
	}
	if problems := flagProblems(page); len(problems) > 0 {
		t.Fatalf("the flags table does not match the help text:\n  %s", strings.Join(problems, "\n  "))
	}

	lines := strings.Split(page, "\n")
	i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "| `--json` |") })
	if i < 0 {
		t.Fatal("control: no row for --json")
	}
	removed := strings.Join(append(slices.Clone(lines[:i]), lines[i+1:]...), "\n")
	if p := flagProblems(removed); len(p) != 1 || !strings.Contains(p[0], "--json") {
		t.Errorf("control: a row removed gave %q, want one message naming --json", p)
	}
	added := mustChange(t, page, "| `--json` |", "| `--bogus` | A flag the help text does not list. |\n| `--json` |")
	if p := flagProblems(added); len(p) != 1 || !strings.Contains(p[0], "--bogus") {
		t.Errorf("control: a row added gave %q, want one message naming --bogus", p)
	}
	twice := mustChange(t, page, "| `--json` |", "| `--json` | Twice. |\n| `--json` |")
	if p := flagProblems(twice); len(p) != 1 || !strings.Contains(p[0], "two rows") {
		t.Errorf("control: a row twice gave %q, want one message", p)
	}
}

// ── The exit codes table ────────────────────────────────────────────────────

// runExitConstants reads the exit constants of run_observe.go (the constants
// whose name starts with "exit" followed by a capital) with go/parser and
// returns code to name. Reading them this way, and not from a list in the test,
// means a constant added later has no row until the page documents it.
func runExitConstants() (map[int]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), "run_observe.go", nil, 0)
	if err != nil {
		return nil, err
	}
	out := map[int]string{}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, s := range gd.Specs {
			vs, ok := s.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, n := range vs.Names {
				if !strings.HasPrefix(n.Name, "exit") || len(n.Name) < 5 || n.Name[4] < 'A' || n.Name[4] > 'Z' || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.INT {
					return nil, fmt.Errorf("%s is not an integer literal", n.Name)
				}
				code, err := strconv.Atoi(lit.Value)
				if err != nil {
					return nil, err
				}
				out[code] = n.Name
			}
		}
	}
	return out, nil
}

// exitProblems compares the first table of "### Exit codes" (code, status,
// meaning) with the exit constants and statusFor, in both directions, and
// requires the meaning cell of the row of exitDenied to name a denial, a block
// hook and a read-only state. Only the meaning cell is searched: the status cell
// of that row is the word "denied" and would satisfy the first check alone.
func exitProblems(page string, consts map[int]string) []string {
	rows, err := tableOf(page, "Exit codes")
	if err != nil {
		return []string{err.Error()}
	}
	var problems []string
	seen := map[int]bool{}
	for _, r := range rows {
		if len(r) != 3 {
			problems = append(problems, fmt.Sprintf("the row %q must have three cells (code, status, meaning)", r))
			continue
		}
		code, err := strconv.Atoi(strings.Trim(r[0], "`"))
		if err != nil {
			problems = append(problems, fmt.Sprintf("the code cell %q is not a number", r[0]))
			continue
		}
		if seen[code] {
			problems = append(problems, fmt.Sprintf("the code %d has two rows", code))
		}
		seen[code] = true
		if _, ok := consts[code]; !ok {
			problems = append(problems, fmt.Sprintf("the page has a row for %d, which no exit constant has", code))
			continue
		}
		if status := strings.Trim(r[1], "`"); status != statusFor(code) {
			problems = append(problems, fmt.Sprintf("the row for %d says the status is %q, statusFor gives %q", code, status, statusFor(code)))
		}
		if code == exitDenied {
			for _, word := range []string{"denied", "block", "read-only"} {
				if !strings.Contains(r[2], word) {
					problems = append(problems, fmt.Sprintf("the meaning cell of the row for %d lacks %q", code, word))
				}
			}
		}
	}
	for code, name := range consts {
		if !seen[code] {
			problems = append(problems, fmt.Sprintf("%s = %d has no row", name, code))
		}
	}
	return problems
}

// TestHeadlessDocExitCodes pins the exit codes table of doc/headless.md to the
// constants of run_observe.go and to statusFor. Each rule has a control: a copy
// of the page with the fault fails it.
func TestHeadlessDocExitCodes(t *testing.T) {
	page := readHeadlessDoc(t)
	consts, err := runExitConstants()
	if err != nil {
		t.Fatal(err)
	}
	if len(consts) < 9 || consts[exitDenied] != "exitDenied" {
		t.Fatalf("read %d exit constants (%v), want at least 9 with exitDenied = 4", len(consts), consts)
	}
	if problems := exitProblems(page, consts); len(problems) > 0 {
		t.Fatalf("the exit codes table does not match the code:\n  %s", strings.Join(problems, "\n  "))
	}

	lines := strings.Split(page, "\n")
	i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "| `143` |") })
	if i < 0 {
		t.Fatal("control: no row for 143")
	}
	removed := strings.Join(append(slices.Clone(lines[:i]), lines[i+1:]...), "\n")
	if p := exitProblems(removed, consts); len(p) != 1 || !strings.Contains(p[0], "143") {
		t.Errorf("control: a row removed gave %q, want one message naming 143", p)
	}
	added := mustChange(t, page, "| `143` |", "| `7` | `error` | A code no constant has. |\n| `143` |")
	if p := exitProblems(added, consts); len(p) != 1 || !strings.Contains(p[0], "no exit constant") {
		t.Errorf("control: a row added gave %q, want one message", p)
	}
	status := mustChange(t, page, "| `2` | `max_turns` |", "| `2` | `budget` |")
	if p := exitProblems(status, consts); len(p) != 1 || !strings.Contains(p[0], "statusFor") {
		t.Errorf("control: a status word changed gave %q, want one message", p)
	}

	// The row for 4 with a meaning cell that has no "denied" while its status cell
	// still reads `denied`: the check must read the meaning cell only.
	const head = "| `4` | `denied` |"
	j := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, head) })
	if j < 0 {
		t.Fatal("control: no row for 4")
	}
	mutated := slices.Clone(lines)
	mutated[j] = head + strings.ReplaceAll(strings.TrimPrefix(lines[j], head), "denied", "refused")
	if p := exitProblems(strings.Join(mutated, "\n"), consts); len(p) != 1 || !strings.Contains(p[0], `lacks "denied"`) {
		t.Errorf("control: a meaning cell without denied gave %q, want one message", p)
	}
	for _, word := range []string{"block", "read-only"} {
		mutated[j] = head + strings.ReplaceAll(strings.TrimPrefix(lines[j], head), word, "x")
		if p := exitProblems(strings.Join(mutated, "\n"), consts); len(p) != 1 || !strings.Contains(p[0], `lacks "`+word+`"`) {
			t.Errorf("control: a meaning cell without %s gave %q, want one message", word, p)
		}
	}
}
