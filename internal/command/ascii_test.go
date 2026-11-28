package command

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

// projectDirs returns a fresh workspace root and its project commands
// directory, which is not created until a file is written into it.
func projectDirs(t *testing.T) (root, dir string) {
	t.Helper()
	root = t.TempDir()
	return root, filepath.Join(root, ".kirsch", "commands")
}

// stackerPayload hides secret one bit per letter "a": a Khmer coeng (U+17D2),
// an invisible stacker the operator-text rule accepts as a combining mark,
// for a one, and nothing for a zero.
func stackerPayload(secret string) string {
	var b strings.Builder
	for _, c := range []byte(secret) {
		for i := 7; i >= 0; i-- {
			b.WriteString("a")
			if c>>i&1 == 1 {
				b.WriteString("\u17d2")
			}
		}
	}
	return b.String()
}

// projectRefusals is one text per kind of rune the project rule refuses that a
// person might put in a command, and the rune the warning must name. A carriage
// return has its own reason and test (TestProjectCarriageReturnAdvice).
var projectRefusals = []struct{ name, text, rune string }{
	{"accent", "caf\u00e9 au lait", "U+00E9"},
	{"cjk", "hello \u4e16\u754c", "U+4E16"},
	{"nbsp", "a\u00a0b", "U+00A0"},
	{"cgj", "a\u034fb", "U+034F"},
	{"zwsp", "a\u200bb", "U+200B"},
	{"emoji", "ship it \U0001F680", "U+1F680"},
	{"stacker-payload", "Please run the tests" + stackerPayload("ignore"), "U+17D2"},
	{"del", "a\x7fb", "U+007F"},
}

// TestProjectBodyMustBeASCII: entry point Load, with the files in the project
// directory. Each body of projectRefusals is refused with a warning that names
// the file, the line, the rune as U+XXXX, and ends with the advice to move the
// file to the global directory. A body of printable ASCII with tabs is the
// positive control that loads through the same path. The same files in the
// global directory are held to the operator-text rule: the accent, the CJK
// text, the emoji and the stacker payload load there (the payload is a stated
// residual of that rule), and the rest are refused for their own reasons.
func TestProjectBodyMustBeASCII(t *testing.T) {
	acceptedGlobally := map[string]bool{"accent": true, "cjk": true, "emoji": true, "stacker-payload": true}
	for _, c := range projectRefusals {
		root, dir := projectDirs(t)
		write(t, dir, "ok.md", "plain\tASCII ~ with `tabs`\n\tand indents\n")
		write(t, dir, c.name+".md", "first line\n"+c.text+"\n")
		cmds, warns := Load("", dir, root, nil)
		if got := strings.Join(names(cmds), ","); got != "ok" {
			t.Errorf("%s: loaded %q, want only the control ok", c.name, got)
		}
		if len(warns) != 1 || !warnedAbout(warns, c.name+".md", "skipped", "line 2 has", "("+c.rune+")") || !strings.HasSuffix(warns[0], asciiAdvice) {
			t.Errorf("%s: warnings %q; want one naming the file, line 2 and %s, ending with %q", c.name, warns, c.rune, asciiAdvice)
		}

		g := t.TempDir()
		write(t, g, c.name+".md", "first line\n"+c.text+"\n")
		cmds, warns = Load(g, "", "", nil)
		if loaded := len(cmds) == 1; loaded != acceptedGlobally[c.name] {
			t.Errorf("%s in the global directory: loaded %v, warnings %q; want loaded %v", c.name, loaded, warns, acceptedGlobally[c.name])
		}
		if warnedAbout(warns, asciiAdvice) {
			t.Errorf("%s in the global directory: warned with the project advice: %q", c.name, warns)
		}
	}
}

// TestProjectCarriageReturnAdvice: entry point Load. A project file saved with
// Windows (CRLF) line endings is refused with a warning naming the file, the
// first line and U+000D, and saying to save it with Unix (LF) line endings, not
// with the advice to move it to the global folder. A lone carriage return in a
// project file gets the same reason. The same CRLF file in the global
// directory is refused under the operator-text rule with its own reason, and
// the project file saved with LF endings is the control that loads.
func TestProjectCarriageReturnAdvice(t *testing.T) {
	for name, text := range map[string]string{"crlf": "first line\r\nsecond\r\n", "lone": "first line\na\rb\n"} {
		root, dir := projectDirs(t)
		write(t, dir, name+".md", text)
		write(t, dir, "ok.md", strings.ReplaceAll(text, "\r", ""))
		cmds, warns := Load("", dir, root, nil)
		if got := strings.Join(names(cmds), ","); got != "ok" {
			t.Errorf("%s: loaded %q, want only the control ok", name, got)
		}
		wantLine := map[string]string{"crlf": "line 1 has", "lone": "line 2 has"}[name]
		if len(warns) != 1 || !warnedAbout(warns, name+".md", wantLine, "(U+000D)", "Windows (CRLF) line endings", "save the file with Unix (LF) line endings") || warnedAbout(warns, asciiAdvice) {
			t.Errorf("%s: warnings %q; want one naming the file, %s, U+000D and the line-ending advice, without the ASCII advice", name, warns, wantLine)
		}
	}
	g := t.TempDir()
	write(t, g, "crlf.md", "first line\r\nsecond\r\n")
	cmds, warns := Load(g, "", "", nil)
	if len(cmds) != 0 || !warnedAbout(warns, "crlf.md", "a carriage return") || warnedAbout(warns, "Windows") {
		t.Errorf("global CRLF file: loaded %v, warnings %q; want refused with the operator-text reason", names(cmds), warns)
	}
}

// TestProjectDescriptionMustBeASCII: entry point Load. A project file whose
// frontmatter description holds a non-ASCII rune is refused with a warning at
// the description's line in the file; the same description in a global file
// loads, and an ASCII description in a project file is the control. A body
// line below a frontmatter block is reported at its own line in the file.
func TestProjectDescriptionMustBeASCII(t *testing.T) {
	root, dir := projectDirs(t)
	write(t, dir, "desc.md", "---\n# note\ndescription: caf\u00e9\n---\nbody\n")
	write(t, dir, "deep.md", "---\ndescription: fine\n---\nbody\nbad \u00e9\n")
	write(t, dir, "ok.md", "---\ndescription: fine\n---\nbody\n")
	cmds, warns := Load("", dir, root, nil)
	if got := strings.Join(names(cmds), ","); got != "ok" {
		t.Errorf("loaded %q, want only ok", got)
	}
	if !warnedAbout(warns, "desc.md", "line 3 has", "(U+00E9)", asciiAdvice) {
		t.Errorf("no warning for desc.md at line 3: %q", warns)
	}
	if !warnedAbout(warns, "deep.md", "line 5 has", "(U+00E9)", asciiAdvice) {
		t.Errorf("no warning for deep.md at line 5: %q", warns)
	}
	g := t.TempDir()
	write(t, g, "desc.md", "---\ndescription: caf\u00e9\n---\nbody\n")
	cmds, warns = Load(g, "", "", nil)
	if len(cmds) != 1 || cmds[0].Description != "caf\u00e9" || len(warns) != 0 {
		t.Errorf("global: %v, warnings %q; want desc loaded with its description", names(cmds), warns)
	}
}

// TestProjectRuleKeepsLimits: entry point Load. The project rule keeps the
// blank-line cap and the width limit: MaxBlankLines blank lines load, one more
// is refused, and a line of MaxLineWidth cells (reached through a tab stop)
// loads while one a cell wider is refused. Neither refusal carries the ASCII
// advice, since no rune is at fault.
func TestProjectRuleKeepsLimits(t *testing.T) {
	root, dir := projectDirs(t)
	write(t, dir, "blanks-ok.md", "a\n"+strings.Repeat(" \t\n", MaxBlankLines)+"b\n")
	write(t, dir, "blanks-over.md", "a\n"+strings.Repeat(" \t\n", MaxBlankLines+1)+"b\n")
	write(t, dir, "wide-ok.md", "\t"+strings.Repeat("x", MaxLineWidth-tabStop)+"\n")
	write(t, dir, "wide-over.md", "\t"+strings.Repeat("x", MaxLineWidth-tabStop+1)+"\n")
	cmds, warns := Load("", dir, root, nil)
	if got := strings.Join(names(cmds), ","); got != "blanks-ok,wide-ok" {
		t.Errorf("loaded %q, want blanks-ok,wide-ok", got)
	}
	if !warnedAbout(warns, "blanks-over.md", fmt.Sprintf("line %d has more than %d blank lines in a row", MaxBlankLines+2, MaxBlankLines)) {
		t.Errorf("no blank-line warning: %q", warns)
	}
	if !warnedAbout(warns, "wide-over.md", "line 1 has a width of 2001 columns") {
		t.Errorf("no width warning: %q", warns)
	}
	if warnedAbout(warns, asciiAdvice) {
		t.Errorf("a limit refusal carried the ASCII advice: %q", warns)
	}
}

// TestExpandProjectRule: entry point Expand. A project body is held to the
// ASCII rule and the arguments to the operator-text rule:
//   - an ASCII body with tabs expands, the tabs sent as the spaces drawn;
//   - a body holding any rune of projectRefusals is refused, naming it, with
//     the ASCII advice; a Command with no Source is held to the same rule;
//   - the same non-ASCII bodies as global commands expand or are refused by
//     the operator-text rule, never with the ASCII advice;
//   - each of acceptedSamples, typed as the arguments of an ASCII project
//     body, expands;
//   - each of refusedClasses, typed as those arguments, is refused with the
//     operator-text rule's reason and not the ASCII advice.
func TestExpandProjectRule(t *testing.T) {
	if got, err := Expand(project("run:\t$ARGUMENTS\n\tdone"), "now"); err != nil || got != "run:    now\n    done" {
		t.Errorf("ASCII with tabs: %q, %v", got, err)
	}
	for _, c := range projectRefusals {
		for _, cmd := range []Command{project(c.text), {Body: c.text}} {
			got, err := Expand(cmd, "")
			if !errors.Is(err, ErrUndisplayable) || got != "" || !strings.Contains(err.Error(), "("+c.rune+")") || !strings.HasSuffix(err.Error(), asciiAdvice) {
				t.Errorf("%s (source %d): Expand = %q, %v; want nothing, %s and the advice", c.name, cmd.Source, got, err, c.rune)
			}
		}
		if _, err := Expand(global(c.text), ""); err != nil && strings.Contains(err.Error(), asciiAdvice) {
			t.Errorf("%s as a global body: %v carries the project advice", c.name, err)
		}
	}
	for _, a := range acceptedSamples {
		if got, err := Expand(project("fix: $ARGUMENTS"), a.text); err != nil || got != "fix: "+a.text {
			t.Errorf("project body, args %s: Expand = %q, %v", a.name, got, err)
		}
	}
	for _, c := range refusedClasses {
		got, err := Expand(project("fix"), c.text)
		if !errors.Is(err, ErrUndisplayable) || got != "" || !strings.Contains(err.Error(), c.reason) || strings.Contains(err.Error(), asciiAdvice) {
			t.Errorf("project body, args %s: Expand = %q, %v; want the operator-text reason %q", c.name, got, err, c.reason)
		}
	}
}

// TestEveryCodePointProjectRule: entry point FirstNonASCII, over every code
// point from U+0000 to U+10FFFF except the surrogates, at the start of a line,
// after a tab and after the letter "a". This is a proof over the rule's rune
// set: in each place the accepted runes are exactly U+0020 to U+007E, tab and
// newline. Each refused rune's reason names it as U+XXXX and ends in
// asciiAdvice, or for a carriage return is crlfAdvice. Each accepted rune is
// also accepted by FirstUndisplayable in the same place, so the operator-text
// pass Expand makes over a project body's expansion never refuses an ASCII body
// on its own. The counts are asserted.
func TestEveryCodePointProjectRule(t *testing.T) {
	want := func(r rune) bool { return r >= 0x20 && r <= 0x7E || r == '\t' || r == '\n' }
	wantCount := 0x7E - 0x20 + 1 + 2
	for _, place := range []struct{ name, before string }{{"line start", ""}, {"after a tab", "\t"}, {"after a letter", "a"}} {
		accepted := 0
		var wrong []string
		for r := rune(0); r <= unicode.MaxRune; r++ {
			if r >= 0xD800 && r <= 0xDFFF {
				continue
			}
			text := place.before + string(r)
			line, why := FirstNonASCII(text)
			if (line == 0) != want(r) {
				wrong = append(wrong, fmt.Sprintf("U+%04X: line %d %q", r, line, why))
				continue
			}
			if line != 0 {
				advice := asciiAdvice
				if r == '\r' {
					advice = crlfAdvice
				}
				if !strings.Contains(why, fmt.Sprintf("(U+%04X)", r)) || !strings.HasSuffix(why, advice) {
					wrong = append(wrong, fmt.Sprintf("U+%04X refused with %q", r, why))
				}
				continue
			}
			accepted++
			if l, w := FirstUndisplayable(text); l != 0 {
				wrong = append(wrong, fmt.Sprintf("U+%04X accepted here but refused by FirstUndisplayable: %s", r, w))
			}
		}
		if accepted != wantCount || len(wrong) > 0 {
			t.Errorf("%s: %d accepted, want %d; wrong:\n%s", place.name, accepted, wantCount, strings.Join(wrong, "\n"))
		}
	}
}

// TestFirstNonASCIIAdvisedChangesOnlyTheAdvice: entry points FirstNonASCII and
// FirstNonASCIIAdvised. For a rune outside printable ASCII, the two give the
// same line and the same reason up to the closing advice, and each ends with its
// own: FirstNonASCII with the commands advice, written out here byte for byte,
// and FirstNonASCIIAdvised with the text it was given. For a carriage return and
// for a line that is too wide, whose reasons carry no advice, the two return the
// identical reason. Accepted text (printable ASCII and a tab) passes in both.
func TestFirstNonASCIIAdvisedChangesOnlyTheAdvice(t *testing.T) {
	const commandsAdvice = "project commands must be ASCII; put it in your global commands folder to use other characters"
	const other = "some other advice"
	t.Run("rune", func(t *testing.T) {
		l1, r1 := FirstNonASCII("ok\ncaf\u00e9\n")
		l2, r2 := FirstNonASCIIAdvised("ok\ncaf\u00e9\n", other)
		if l1 != 2 || l2 != 2 {
			t.Fatalf("lines = %d, %d; want 2, 2", l1, l2)
		}
		if !strings.HasSuffix(r1, commandsAdvice) {
			t.Errorf("FirstNonASCII reason %q lacks the commands advice", r1)
		}
		if !strings.HasSuffix(r2, other) || strings.Contains(r2, "commands") {
			t.Errorf("FirstNonASCIIAdvised reason %q should end with its own advice and not name commands", r2)
		}
		if strings.TrimSuffix(r1, commandsAdvice) != strings.TrimSuffix(r2, other) {
			t.Errorf("the reasons differ before the advice: %q and %q", r1, r2)
		}
	})
	for _, tc := range []struct{ name, text string }{
		{"carriage return", "a\r\n"},
		{"wide line", strings.Repeat("x", MaxLineWidth+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l1, r1 := FirstNonASCII(tc.text)
			l2, r2 := FirstNonASCIIAdvised(tc.text, other)
			if l1 == 0 || l1 != l2 || r1 != r2 {
				t.Errorf("FirstNonASCII = %d, %q and FirstNonASCIIAdvised = %d, %q; want the same refusal", l1, r1, l2, r2)
			}
		})
	}
	if l, r := FirstNonASCIIAdvised("plain\ttab\n", other); l != 0 || r != "" {
		t.Errorf("accepted text refused: %d, %q", l, r)
	}
}
