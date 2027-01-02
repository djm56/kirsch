package main

// Tests 8 and 11 of the m8-d11 design: the driver example of doc/headless.md
// names real things, and the page passes the hygiene rules. They sit in this
// package, with the schema tests, because they need jsonfe.Types and the wire
// check (wireSchema).

import (
	"encoding/json"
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
	"unicode"

	"github.com/djm56/kirsch/internal/textsafe"
)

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

// mustReplace returns s with the first old replaced by repl, and fails the test
// when old is not in s, so a control cannot pass by changing nothing.
func mustReplace(t *testing.T, s, old, repl string) string {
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

// ── Test 8: the driver example ──────────────────────────────────────────────

var (
	// typeRef finds an event type named in the script: .type == "name".
	typeRef = regexp.MustCompile(`\.type == "([^"]*)"`)
	// dataRef finds a field read from data: .data.name.
	dataRef = regexp.MustCompile(`\.data\.([A-Za-z_][A-Za-z0-9_]*)`)
	// caseLabel finds the label of a line of the final case: "0)" or "*)".
	caseLabel = regexp.MustCompile(`^\s*(\d+|\*)\)`)
)

// driverMaxLines is the most lines the driver's block may hold, so "about 30"
// stays true.
const driverMaxLines = 36

// exitTableCodes returns the codes in the first column of the first table of the
// "### Exit codes" section.
func exitTableCodes(lines []string) ([]string, error) {
	start, end, err := pageSection(lines, 3, "Exit codes")
	if err != nil {
		return nil, err
	}
	rows := firstTable(lines[start:end])
	if len(rows) < 2 {
		return nil, fmt.Errorf("the Exit codes section holds no table")
	}
	var codes []string
	for _, r := range rows[1:] {
		codes = append(codes, strings.Trim(r[0], "`"))
	}
	return codes, nil
}

// driverProblems checks the block of "## A driver" against what the code says.
// Each message starts with the letter of the design's check: a (one bash block,
// short), b (event types are in Types), c (a .data name is a field of the type
// the line's branch names) and d (a case label is a code of the exit table).
func driverProblems(page string, wire map[string][]wireField) []string {
	lines := strings.Split(page, "\n")
	start, end, err := pageSection(lines, 2, "A driver")
	if err != nil {
		return []string{"a: " + err.Error()}
	}
	var bash []fencedBlock
	for _, b := range fencedBlocks(lines[start:end]) {
		if b.Lang == "bash" {
			bash = append(bash, b)
		}
	}
	if len(bash) != 1 {
		return []string{fmt.Sprintf("a: ## A driver holds %d bash blocks, want exactly one", len(bash))}
	}
	body := bash[0].Body
	var problems []string
	if len(body) > driverMaxLines {
		problems = append(problems, fmt.Sprintf("a: the bash block is %d lines, at most %d", len(body), driverMaxLines))
	}

	named := map[string]bool{}
	branch := ""
	for i, l := range body {
		types := typeRef.FindAllStringSubmatch(l, -1)
		for _, m := range types {
			named[m[1]] = true
			if _, ok := wire[m[1]]; !ok {
				problems = append(problems, fmt.Sprintf("b: line %d names the event type %q, which is not in jsonfe.Types", i+1, m[1]))
			}
		}
		words := strings.Fields(l)
		inChain := len(words) > 0 && (words[0] == "if" || words[0] == "elif")
		if inChain {
			branch = ""
			if len(types) > 0 {
				branch = types[0][1]
			}
		}
		data := dataRef.FindAllStringSubmatch(l, -1)
		if len(data) == 0 {
			continue
		}
		typ := ""
		switch {
		case inChain:
			typ = branch
		case len(types) > 0:
			typ = types[0][1]
		}
		if typ == "" {
			problems = append(problems, fmt.Sprintf("c: line %d reads .data.%s with no event type to check it against", i+1, data[0][1]))
			continue
		}
		for _, m := range data {
			if !slices.ContainsFunc(wire[typ], func(f wireField) bool { return f.name == m[1] }) {
				problems = append(problems, fmt.Sprintf("c: line %d reads .data.%s, which is not a field of %s", i+1, m[1], typ))
			}
		}
	}
	for _, need := range []string{"session_started", "approval_requested", "nudge", "session_ended"} {
		if !named[need] {
			problems = append(problems, fmt.Sprintf("b: the block does not name the event type %q", need))
		}
	}

	codes, err := exitTableCodes(lines)
	if err != nil {
		return append(problems, "d: "+err.Error())
	}
	inCase, labels := false, 0
	for i, l := range body {
		trim := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(trim, "case "):
			inCase = true
		case trim == "esac":
			inCase = false
		case inCase:
			m := caseLabel.FindStringSubmatch(l)
			if m == nil || m[1] == "*" {
				continue
			}
			labels++
			if !slices.Contains(codes, m[1]) {
				problems = append(problems, fmt.Sprintf("d: line %d has the case label %s, which is not a code of the exit table", i+1, m[1]))
			}
		}
	}
	if labels == 0 {
		problems = append(problems, "d: the block has no case label to check")
	}
	return problems
}

// TestDriverExampleNamesRealThings pins the driver example of "## A driver" to
// the code: the section holds one bash block of at most 36 lines, every event
// type it names is a Types entry (and it names the four it must), every .data
// name is a field of its type, and every case label is a code of the page's exit
// table (which TestHeadlessDocExitCodes in cmd/kirsch pins to the constants). The
// block is read, never run. Each rule has a control: a copy of the page with the
// fault fails it.
func TestDriverExampleNamesRealThings(t *testing.T) {
	_, wire := wireSchema(t)
	page := readPage(t, testRoot(t))
	if problems := driverProblems(page, wire); len(problems) > 0 {
		t.Fatalf("the driver example does not match the code:\n  %s", strings.Join(problems, "\n  "))
	}

	controls := []struct {
		name, tag string
		page      string
	}{
		{"an event type that does not exist", "b:", mustReplace(t, page, `.type == "nudge"`, `.type == "nudg"`)},
		{"a field its branch's type lacks", "c:", mustReplace(t, page, `.data.subject)`, `.data.subjects)`)},
		{"a field outside the if chain that the type lacks", "c:", mustReplace(t, page, `.data.text //`, `.data.txt //`)},
		{"a second bash block", "a:", mustReplace(t, page, "exit \"$code\"\n```\n", "exit \"$code\"\n```\n\n```bash\necho second\n```\n")},
		{"a case label that is not an exit code", "d:", mustReplace(t, page, `  0) echo "done"`, `  7) echo "done"`)},
	}
	for _, c := range controls {
		problems := driverProblems(c.page, wire)
		if !anyContains(problems, c.tag) {
			t.Errorf("control: %s was not reported with %q: %q", c.name, c.tag, problems)
		}
	}
}

// ── Test 11: the page hygiene rules ─────────────────────────────────────────

// hooksTestRel is the source file that defines the repository's rule for a
// service name and a local path. Test 11 reads its values from the source and
// never copies them, so a change to the hooks rule is a change to this rule.
const hooksTestRel = "internal/hook/doc_fields_test.go"

// hookRules are the values read from the hooks test's source.
type hookRules struct {
	localPath      *regexp.Regexp
	serviceName    *regexp.Regexp
	tableSeparator *regexp.Regexp
	ownRepoURL     string
}

// readHookRules parses the Go source src and returns the values of the variables
// localPath, serviceName and tableSeparator (each a call of regexp.MustCompile
// with one string literal) and of the constant ownRepoURL (a string literal). A
// name that is missing, a value of another shape, or a pattern that does not
// compile is an error: there is no built-in copy to fall back on.
func readHookRules(src string) (hookRules, error) {
	f, err := parser.ParseFile(token.NewFileSet(), hooksTestRel, src, 0)
	if err != nil {
		return hookRules{}, err
	}
	values := map[string]ast.Expr{}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || (gd.Tok != token.VAR && gd.Tok != token.CONST) {
			continue
		}
		for _, s := range gd.Specs {
			vs, ok := s.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, n := range vs.Names {
				if i < len(vs.Values) {
					values[n.Name] = vs.Values[i]
				}
			}
		}
	}
	literal := func(e ast.Expr) (string, bool) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(lit.Value)
		return s, err == nil
	}
	pattern := func(name string) (*regexp.Regexp, error) {
		e, ok := values[name]
		if !ok {
			return nil, fmt.Errorf("%s: no variable %s", hooksTestRel, name)
		}
		call, ok := e.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return nil, fmt.Errorf("%s: %s is not a call of regexp.MustCompile with one argument", hooksTestRel, name)
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return nil, fmt.Errorf("%s: %s is not a call of regexp.MustCompile", hooksTestRel, name)
		}
		if id, isIdent := sel.X.(*ast.Ident); !isIdent || id.Name != "regexp" || sel.Sel.Name != "MustCompile" {
			return nil, fmt.Errorf("%s: %s is not a call of regexp.MustCompile", hooksTestRel, name)
		}
		s, ok := literal(call.Args[0])
		if !ok {
			return nil, fmt.Errorf("%s: the argument of %s is not a string literal", hooksTestRel, name)
		}
		re, err := regexp.Compile(s)
		if err != nil {
			return nil, fmt.Errorf("%s: %s does not compile: %w", hooksTestRel, name, err)
		}
		return re, nil
	}
	var r hookRules
	if r.localPath, err = pattern("localPath"); err != nil {
		return hookRules{}, err
	}
	if r.serviceName, err = pattern("serviceName"); err != nil {
		return hookRules{}, err
	}
	if r.tableSeparator, err = pattern("tableSeparator"); err != nil {
		return hookRules{}, err
	}
	e, ok := values["ownRepoURL"]
	if !ok {
		return hookRules{}, fmt.Errorf("%s: no constant ownRepoURL", hooksTestRel)
	}
	if r.ownRepoURL, ok = literal(e); !ok || r.ownRepoURL == "" {
		return hookRules{}, fmt.Errorf("%s: ownRepoURL is not a string literal", hooksTestRel)
	}
	return r, nil
}

// serviceNamesIn returns each service name found in text, after the project's
// own repository URL prefix is removed. A service name in any other URL is still
// found. It is a copy of the hooks test's helper, over the pattern read from its
// source.
func serviceNamesIn(r hookRules, text string) []string {
	return r.serviceName.FindAllString(strings.ReplaceAll(text, r.ownRepoURL, ""), -1)
}

// tableLineProblems checks the table blocks of a page, reading code fences so
// that a fenced "|" line is not a table. A block runs from the header row (the
// line before the separator row) to the first blank line, and every line of it
// must start and end with "|", because in GitHub Markdown a line that follows
// table rows without a blank line becomes a row of its own, so a row wrapped over
// two lines silently breaks the table. It returns one message per bad line and
// the number of tables read. It is a copy of the hooks test's helper, over the
// separator pattern read from its source.
func tableLineProblems(r hookRules, page string) (problems []string, tables int) {
	lines := strings.Split(page, "\n")
	inFence, inTable := false, false
	bad := func(i int) {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "|") || !strings.HasSuffix(trimmed, "|") {
			problems = append(problems, fmt.Sprintf("line %d: a table line must start and end with \"|\": %q", i+1, trimmed))
		}
	}
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(trimmed, "```"):
			inFence, inTable = !inFence, false
		case inFence:
		case trimmed == "":
			inTable = false
		case inTable:
			bad(i)
		case r.tableSeparator.MatchString(trimmed):
			inTable = true
			tables++
			if i > 0 && strings.TrimSpace(lines[i-1]) != "" {
				bad(i - 1)
			}
		}
	}
	return problems, tables
}

// hygieneProblems applies the rules every page shares: no service name, no local
// path (text matching the hooks rule's pattern, and nothing else), whole tables,
// and every json block valid. tables is the number of tables read.
func hygieneProblems(r hookRules, page string) (problems []string, tables int) {
	for _, n := range serviceNamesIn(r, page) {
		problems = append(problems, fmt.Sprintf("the page names a service: %q", n))
	}
	for _, p := range r.localPath.FindAllString(page, -1) {
		problems = append(problems, fmt.Sprintf("the page holds a local path: %q", p))
	}
	tp, tables := tableLineProblems(r, page)
	problems = append(problems, tp...)
	lines := strings.Split(page, "\n")
	for _, b := range fencedBlocks(lines) {
		if b.Lang == "json" && !json.Valid([]byte(strings.Join(b.Body, "\n"))) {
			problems = append(problems, fmt.Sprintf("line %d: the json block is not valid JSON", b.Open+1))
		}
	}
	return problems, tables
}

// sampleProblems checks every json block that is a stream line (an object whose
// keys are exactly type, seq and data): its type is in Types, and its data holds
// no key the wire lacks and every key the wire always writes.
func sampleProblems(page string, wire map[string][]wireField) []string {
	var problems []string
	for _, b := range fencedBlocks(strings.Split(page, "\n")) {
		if b.Lang != "json" {
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal([]byte(strings.Join(b.Body, "\n")), &obj) != nil || len(obj) != 3 {
			continue
		}
		if _, ok := obj["seq"]; !ok {
			continue
		}
		dataRaw, hasData := obj["data"]
		var typ string
		if _, hasType := obj["type"]; !hasType || !hasData || json.Unmarshal(obj["type"], &typ) != nil {
			continue
		}
		at := fmt.Sprintf("line %d (%s)", b.Open+1, typ)
		fields, ok := wire[typ]
		if !ok {
			problems = append(problems, at+": the type is not in jsonfe.Types")
			continue
		}
		got := map[string]string{}
		if err := flatten("", dataRaw, got); err != nil {
			problems = append(problems, at+": data is not an object")
			continue
		}
		known := map[string]bool{}
		for _, f := range fields {
			known[f.name] = true
		}
		for k := range got {
			if !known[k] {
				problems = append(problems, fmt.Sprintf("%s: data holds %q, which the wire does not write", at, k))
			}
		}
		for _, f := range fields {
			if f.present != "always" {
				continue
			}
			if parent, _, nested := strings.Cut(f.name, "."); nested {
				if _, has := got[parent]; !has {
					continue
				}
			}
			if _, has := got[f.name]; !has {
				problems = append(problems, fmt.Sprintf("%s: data lacks %q, which the wire always writes", at, f.name))
			}
		}
	}
	return problems
}

// widthNames are the six fields whose text is cut at a width, dotted with their
// type because description is also a field of patch_proposed. This is the only
// place the test holds them (design section 1.5).
var widthNames = []string{
	"tool_started.target",
	"tool_target.target",
	"tool_completed.target",
	"approval_requested.description",
	"approval_requested.subject",
	"approval_requested.detail",
}

// widthProblems requires one paragraph of "## The stream" to hold the value of
// textsafe.MaxRenderedLineWidth and all six names of widthNames.
func widthProblems(page string) []string {
	lines := strings.Split(page, "\n")
	start, end, err := pageSection(lines, 2, "The stream")
	if err != nil {
		return []string{err.Error()}
	}
	need := append([]string{strconv.Itoa(textsafe.MaxRenderedLineWidth)}, widthNames...)
	var paras []string
	var cur []string
	for _, l := range lines[start:end] {
		if strings.TrimSpace(l) == "" {
			if len(cur) > 0 {
				paras = append(paras, strings.Join(cur, "\n"))
				cur = nil
			}
			continue
		}
		cur = append(cur, l)
	}
	if len(cur) > 0 {
		paras = append(paras, strings.Join(cur, "\n"))
	}
	best := need
	for _, p := range paras {
		var missing []string
		for _, n := range need {
			if !strings.Contains(p, n) {
				missing = append(missing, n)
			}
		}
		if len(missing) < len(best) {
			best = missing
		}
	}
	if len(best) > 0 {
		return []string{fmt.Sprintf("no paragraph of ## The stream holds all of the width and the six names; the nearest lacks %q", best)}
	}
	return nil
}

// linkRef finds the target of a Markdown link: the text inside the parentheses
// after "](", when the bracket is not escaped.
var linkRef = regexp.MustCompile(`[^\\]\]\(([^)\s]+)\)`)

// slug is the anchor GitHub gives a heading: lower case, letters, digits,
// hyphens and underscores kept, spaces turned into hyphens, the rest dropped.
func slug(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

// linkProblems checks every relative link of page: the file it names must
// exist, and an #anchor must be the slug of a heading of that file. read returns
// the text of a path relative to the page's folder, or an error when it does not
// exist. A link outside a code fence only; http, https and mailto links are not
// checked.
func linkProblems(page string, read func(rel string) (string, error)) []string {
	return linkProblemsTo(page, read, nil)
}

// linkProblemsTo is linkProblems limited to the links whose file part is one of
// files (a link that only names an anchor of its own page has the empty file part
// and is not one of them). With files nil every link is checked. It is how a page
// that this deliverable only edits, such as doc/usage.md, is held to its links to
// the new pages and not to its other links, which another test owns.
func linkProblemsTo(page string, read func(rel string) (string, error), files []string) []string {
	var problems []string
	lines := strings.Split(page, "\n")
	inFence := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		for _, m := range linkRef.FindAllStringSubmatch(l, -1) {
			target := m[1]
			if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "mailto:") {
				continue
			}
			file, anchor, _ := strings.Cut(target, "#")
			if files != nil && !slices.Contains(files, file) {
				continue
			}
			text := page
			if file != "" {
				var err error
				if text, err = read(file); err != nil {
					problems = append(problems, fmt.Sprintf("line %d: the link %q names a file that does not exist", i+1, target))
					continue
				}
			}
			if anchor == "" {
				continue
			}
			found := false
			for _, h := range pageHeadings(strings.Split(text, "\n")) {
				if slug(h.Text) == anchor {
					found = true
					break
				}
			}
			if !found {
				problems = append(problems, fmt.Sprintf("line %d: the link %q names a heading that does not exist", i+1, target))
			}
		}
	}
	return problems
}

// hygienePages are the pages test 11 reads whole, relative to the module root,
// with the fewest tables each must hold (so a page whose tables were all broken
// into text cannot pass with none).
var hygienePages = map[string]int{pageRel: 5, sessionsRel: 2}

// sessionsRel is the sessions page, a page test 11 reads whole.
const sessionsRel = "doc/sessions.md"

// linkedPages are the pages that this deliverable edits to point at the new ones.
// Test 11 checks only their links to linkTargets, so a link they hold to
// anything else, which no test of this deliverable owns, is not its business.
var linkedPages = []string{"doc/usage.md", "doc/configuration.md", "doc/README.md"}

// linkTargets are the file names, relative to doc/, whose links test 11 follows
// from linkedPages.
var linkTargets = []string{"headless.md", "sessions.md"}

// readRel returns the text of a path under root, with slashes.
func readRel(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) // #nosec G304 -- a documentation or test source file, named by the module root and a constant
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

// firstAlternative returns the first alternative of the first "(?:a|b|...)" group
// of a pattern that is plain letters, so a control can build a service name
// without the test spelling one.
func firstAlternative(pattern string) string {
	_, rest, ok := strings.Cut(pattern, "(?:")
	if !ok {
		return ""
	}
	group, _, _ := strings.Cut(rest, ")")
	for _, alt := range strings.Split(group, "|") {
		if regexp.MustCompile(`^[A-Za-z]+$`).MatchString(alt) {
			return alt
		}
	}
	return ""
}

// TestHeadlessDocHygiene holds doc/headless.md to the rules of the hooks pages:
// no service name, no local path, whole tables, every json block valid, every
// stream-line sample matching the wire, links that resolve, and, in
// "## The stream", one paragraph that holds the width and the six cut fields. The
// patterns are read from the hooks test's source.
func TestHeadlessDocHygiene(t *testing.T) {
	root := testRoot(t)
	rules, err := readHookRules(readRel(t, root, hooksTestRel))
	if err != nil {
		t.Fatal(err)
	}
	_, wire := wireSchema(t)

	for rel, minTables := range hygienePages {
		page := readRel(t, root, rel)
		problems, tables := hygieneProblems(rules, page)
		problems = append(problems, sampleProblems(page, wire)...)
		dir := filepath.Dir(filepath.Join(root, filepath.FromSlash(rel)))
		problems = append(problems, linkProblems(page, func(p string) (string, error) {
			b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p))) // #nosec G304 -- a link of a documentation page, joined to the page's own folder
			return string(b), err
		})...)
		if rel == pageRel {
			problems = append(problems, widthProblems(page)...)
		}
		for _, p := range problems {
			t.Errorf("%s: %s", rel, p)
		}
		if tables < minTables {
			t.Errorf("%s: read %d tables, want at least %d", rel, tables, minTables)
		}
	}

	// The pages this deliverable edits: their links to the new pages resolve.
	for _, rel := range linkedPages {
		page := readRel(t, root, rel)
		dir := filepath.Dir(filepath.Join(root, filepath.FromSlash(rel)))
		problems := linkProblemsTo(page, func(p string) (string, error) {
			b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p))) // #nosec G304 -- a link of a documentation page, joined to the page's own folder
			return string(b), err
		}, linkTargets)
		for _, p := range problems {
			t.Errorf("%s: %s", rel, p)
		}
		if !strings.Contains(page, "](headless.md") && !strings.Contains(page, "](sessions.md") {
			t.Errorf("%s: holds no link to %s, which this deliverable adds", rel, strings.Join(linkTargets, " or "))
		}
	}

	t.Run("controls", func(t *testing.T) {
		hygienic := func(page string) bool {
			p, _ := hygieneProblems(rules, page)
			return len(p) == 0
		}
		// The three local-path prefixes, each in a made-up path built from the
		// prefix the rule itself holds.
		prefixes := strings.Split(rules.localPath.String(), "|")
		if len(prefixes) != 3 {
			t.Fatalf("the local-path rule is %q, want three alternatives", rules.localPath)
		}
		for _, prefix := range prefixes {
			if hygienic("see " + prefix + "name/x for it\n") {
				t.Errorf("a path under %s was not flagged", prefix)
			}
		}
		good := "#!/usr/bin/env bash\nrun >/dev/null\nuse ~/kirsch-approve.toml and scripts/headless-schema\n"
		if p, _ := hygieneProblems(rules, good); len(p) > 0 {
			t.Errorf("a page with a system path, a home path and a repository path was flagged: %q", p)
		}

		svc := firstAlternative(rules.serviceName.String())
		if svc == "" {
			t.Fatalf("no plain alternative in the service rule %q", rules.serviceName)
		}
		if hygienic("see https://example.org/" + svc + "/x\n") {
			t.Error("a service name inside another URL was not found")
		}
		if !hygienic("see " + rules.ownRepoURL + "blob/main/doc/x.md\n") {
			t.Error("the project's own repository URL was flagged")
		}

		table := "| a | b |\n| --- | --- |\n| c | d |\n"
		if !hygienic(table) {
			t.Error("a whole table was flagged")
		}
		if hygienic("| a | b |\n| --- | --- |\n| c | d\ne |\n") {
			t.Error("a row wrapped over two lines was not flagged")
		}
		// The line before the separator row is the header row: a line of text there
		// is not one, and the table would be read as text.
		if hygienic("text\n| --- | --- |\n| c | d |\n") {
			t.Error("a separator row after a line of text, with no header row, was not flagged")
		}
		if p, n := hygieneProblems(rules, "```\n"+table+"```\n"); len(p) > 0 || n != 0 {
			t.Errorf("a table inside a code fence was read as a table: %q, %d tables", p, n)
		}
		if hygienic("```json\n{\"a\":\n```\n") {
			t.Error("a json block that is not JSON was not flagged")
		}

		// The reader: a source with localPath renamed, or with its call changed,
		// is an error, so it cannot pass by finding nothing.
		src := readRel(t, root, hooksTestRel)
		if _, err := readHookRules(mustReplace(t, src, "var localPath", "var renamedPath")); err == nil {
			t.Error("a source with localPath renamed was read without an error")
		}
		if _, err := readHookRules(mustReplace(t, src, "var tableSeparator = regexp.MustCompile(", "var tableSeparator = compile(")); err == nil {
			t.Error("a source with tableSeparator not built by regexp.MustCompile was read without an error")
		}
		if _, err := readHookRules(mustReplace(t, src, "const ownRepoURL", "const renamedURL")); err == nil {
			t.Error("a source with ownRepoURL renamed was read without an error")
		}

		// The samples.
		sample := func(typ, data string) string {
			return "```json\n{\"type\":\"" + typ + "\",\"seq\":1,\"data\":" + data + "}\n```\n"
		}
		okData := `{"status":"done","turns":1,"proposed":0}`
		if p := sampleProblems(sample("session_ended", okData), wire); len(p) > 0 {
			t.Errorf("a good sample was flagged: %q", p)
		}
		for name, page := range map[string]string{
			"a type not in Types": sample("bogus", okData),
			"an unknown key":      sample("session_ended", `{"status":"done","turns":1,"proposed":0,"extra":1}`),
			"a missing key":       sample("session_ended", `{"status":"done","turns":1}`),
		} {
			if len(sampleProblems(page, wire)) == 0 {
				t.Errorf("a sample with %s was not flagged", name)
			}
		}

		// The width paragraph.
		actual := readPage(t, root)
		if p := widthProblems(actual); len(p) > 0 {
			t.Fatalf("the real page: %q", p)
		}
		if len(widthProblems(mustReplace(t, actual, widthNames[3], "x"))) == 0 {
			t.Error("a width paragraph lacking one name was not flagged")
		}
		if len(widthProblems(strings.ReplaceAll(actual, strconv.Itoa(textsafe.MaxRenderedLineWidth), "N"))) == 0 {
			t.Error("a width paragraph lacking the width was not flagged")
		}
		lines := strings.Split(actual, "\n")
		from := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "**Widths.**") })
		if from < 0 {
			t.Fatal("control: the page has no paragraph that starts **Widths.**")
		}
		to := from
		for to < len(lines) && strings.TrimSpace(lines[to]) != "" {
			to++
		}
		moved := append(slices.Clone(lines[:from]), lines[to:]...)
		moved = append(moved, "", strings.Join(lines[from:to], "\n"))
		if len(widthProblems(strings.Join(moved, "\n"))) == 0 {
			t.Error("the width paragraph moved out of ## The stream was not flagged")
		}

		// The links.
		pages := map[string]string{"other.md": "# Other\n\n## A section\n"}
		read := func(p string) (string, error) {
			if s, ok := pages[p]; ok {
				return s, nil
			}
			return "", os.ErrNotExist
		}
		linked := "# Here\n\n## Home base\n\n[a](other.md#a-section) [b](#home-base) [c](https://example.org/x#nope)\n"
		if p := linkProblems(linked, read); len(p) > 0 {
			t.Errorf("good links were flagged: %q", p)
		}
		for name, page := range map[string]string{
			"a missing file":           "[a](gone.md)\n",
			"an anchor the file lacks": "[a](other.md#nope)\n",
			"an anchor the page lacks": "# Here\n\n[b](#nope)\n",
		} {
			if len(linkProblems(page, read)) == 0 {
				t.Errorf("%s was not flagged", name)
			}
		}
		if p := linkProblems("```\n[a](gone.md)\n```\n", read); len(p) > 0 {
			t.Errorf("a link inside a code fence was read: %q", p)
		}

		// The links of an edited page: only those to the named files are read.
		pages["headless.md"] = "# Headless\n\n## The verify note in a run\n"
		edited := "[a](headless.md#the-verify-note-in-a-run) [b](gone.md) [c](#nope) [d](other.md#nope)\n"
		if p := linkProblemsTo(edited, read, []string{"headless.md"}); len(p) > 0 {
			t.Errorf("a good link to the named file, and bad links to others, gave %q", p)
		}
		for name, page := range map[string]string{
			"a link to the named file with a broken anchor": "[a](headless.md#nope)\n",
			"a link to a named file that does not exist":    "[a](sessions.md)\n",
		} {
			if len(linkProblemsTo(page, read, []string{"headless.md", "sessions.md"})) == 0 {
				t.Errorf("%s was not flagged", name)
			}
		}
	})
}
