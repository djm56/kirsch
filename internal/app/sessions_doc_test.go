package app

// Test 13 of the m8-d11 design: doc/sessions.md states what /undo refuses in a
// headless run, with the text of ErrHeadlessUndo, and what it does not do. The
// test is in this package so it reads ErrHeadlessUndo itself.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// sessionsDocPath is the page, relative to this package's folder.
var sessionsDocPath = filepath.Join("..", "..", "doc", "sessions.md")

// readSessionsDoc returns the text of doc/sessions.md.
func readSessionsDoc(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(sessionsDocPath) // #nosec G304 -- the documentation page, a constant path under the module
	if err != nil {
		t.Fatalf("read %s: %v", sessionsDocPath, err)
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

// mustChange returns s with the first old replaced by repl, and fails the test
// when old is not in s, so a control cannot pass by changing nothing.
func mustChange(t *testing.T, s, old, repl string) string {
	t.Helper()
	if !strings.Contains(s, old) {
		t.Fatalf("control: the page has no %q to change", old)
	}
	return strings.Replace(s, old, repl, 1)
}

// ── Test 13 ─────────────────────────────────────────────────────────────────

// undoSection is the H2 the page keeps its /undo reference under.
const undoSection = "Undoing a patch"

// undoDoesNotDo are the four things the section must say /undo does not do, each
// by a fixed phrase: redo, an argument, directories and a headless run.
var undoDoesNotDo = []string{"redo", "/undo <n>", "directories", "kirsch run"}

// undoDocProblems checks "## Undoing a patch" of page: it must exist once, state
// the refusal of a headless run with the text of ErrHeadlessUndo, and hold each
// phrase of undoDoesNotDo. A phrase counts only inside the section.
func undoDocProblems(page string) []string {
	lines := strings.Split(page, "\n")
	start, end, err := pageSection(lines, 2, undoSection)
	if err != nil {
		return []string{err.Error()}
	}
	body := strings.Join(lines[start:end], "\n")
	var problems []string
	for _, need := range append([]string{ErrHeadlessUndo.Error()}, undoDoesNotDo...) {
		if !strings.Contains(body, need) {
			problems = append(problems, fmt.Sprintf("## %s lacks the phrase %q", undoSection, need))
		}
	}
	return problems
}

// TestSessionsDocUndo holds doc/sessions.md to the code: the section exists, it
// says what a headless undo answers with the text ErrHeadlessUndo holds, and it
// says what /undo does not do. The controls show each check can fail: the section
// removed, each phrase removed in turn, and a phrase that sits only outside the
// section.
func TestSessionsDocUndo(t *testing.T) {
	page := readSessionsDoc(t)
	for _, p := range undoDocProblems(page) {
		t.Error(p)
	}

	t.Run("controls", func(t *testing.T) {
		if len(undoDocProblems(mustChange(t, page, "## "+undoSection, "## Something else"))) == 0 {
			t.Error("the section removed was not flagged")
		}
		for _, need := range append([]string{ErrHeadlessUndo.Error()}, undoDoesNotDo...) {
			lines := strings.Split(page, "\n")
			start, end, err := pageSection(lines, 2, undoSection)
			if err != nil {
				t.Fatal(err)
			}
			body := strings.Join(lines[start:end], "\n")
			if !strings.Contains(body, need) {
				t.Fatalf("control: the section has no %q to remove", need)
			}
			cut := strings.ReplaceAll(body, need, "x")
			changed := strings.Join(lines[:start], "\n") + "\n" + cut + "\n" + strings.Join(lines[end:], "\n")
			if len(undoDocProblems(changed)) == 0 {
				t.Errorf("the phrase %q removed was not flagged", need)
			}
			// The phrase in another section does not stand in for one missing here.
			elsewhere := changed + "\n## Elsewhere\n\n" + need + "\n"
			if len(undoDocProblems(elsewhere)) == 0 {
				t.Errorf("the phrase %q outside the section was counted as inside it", need)
			}
		}
		if len(undoDocProblems("# T\n\n## "+undoSection+"\n\n## "+undoSection+"\n")) == 0 {
			t.Error("a section named twice was not flagged")
		}
	})
}
