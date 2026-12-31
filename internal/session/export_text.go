package session

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/djm56/kirsch/internal/textsafe"
)

// This file is the text-safety half of the session export (m8-d10, design
// sections 2.3, 3.3 and 3.4): the cleaning, the redaction rules, the trimming,
// the path hiding and the fence and span helpers. Everything here is a pure
// function of its arguments. Nothing reads a file, a clock or the environment,
// so the export's document stays a function of the log's bytes and its options.
//
// The order is fixed and every pipeline below follows it: clean, redact the
// whole untrimmed value, then trim, and only then write the value into a fence
// or span (whose length is computed from the trimmed text). A cut applied
// before redaction could leave a fragment of a secret that no rule recognises.

// Caps of design section 2.3 that the helpers here apply. They are constants,
// not configuration.
const (
	// maxBacktickRun is the longest run of backticks the cleaning leaves in
	// untrusted text, so a fence or span delimiter is at most 9 bytes.
	maxBacktickRun = 8

	// outputHeadLines and outputTailLines are the lines of a command's output
	// kept at each end; outputLineRunes cuts one line; outputMaxBytes is the
	// cap on the whole shown output.
	outputHeadLines = 20
	outputTailLines = 20
	outputLineRunes = 240
	outputMaxBytes  = 8 << 10

	// maxTaskBytes and maxReportBytes cap the Task and the Final report.
	maxTaskBytes   = 8 << 10
	maxReportBytes = 32 << 10

	// maxSpanBytes caps a path, query, glob, argv, grant pattern or any other
	// single-line span.
	maxSpanBytes = 1 << 10

	// maxDiffLines and maxDiffBytes cap one shown diff; diffBudgetBytes is the
	// budget of all shown diffs in one document.
	maxDiffLines    = 4000
	maxDiffBytes    = 256 << 10
	diffBudgetBytes = 6 << 20
)

// Fence info strings. They are fixed words, never log text.
const (
	fenceText    = "text"
	fenceConsole = "console"
	fenceDiff    = "diff"
)

// ---------------------------------------------------------------------------
// Cleaning (design 3.4, step 1)
// ---------------------------------------------------------------------------

// cleanExportText makes untrusted text safe to carry into the document. In
// order it runs textsafe.Scrub (ANSI sequences, CRLF to LF, control, bidi and
// tag characters), turns every remaining format character (category Cf) and the
// line and paragraph separators U+2028 and U+2029 into a bullet, as the
// session package's cleanText treats them, and shortens any run of more than 8
// backticks to 8. It returns the cleaned text and the number of backtick runs
// it shortened, so a caller can mark the entry that changed (design 2.3).
// "\n" and "\t" are kept.
func cleanExportText(s string) (string, int) {
	s = textsafe.Scrub(s)
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return '·'
		}
		return r
	}, s)
	return shortenBacktickRuns(s)
}

// shortenBacktickRuns cuts every run of more than maxBacktickRun backticks in s
// down to maxBacktickRun. It returns the text and how many runs it shortened
// (zero when s is returned unchanged), which is what lets the export say, on the
// entry itself, that the shown text can differ from the bytes a digest covers.
func shortenBacktickRuns(s string) (string, int) {
	if !strings.Contains(s, strings.Repeat("`", maxBacktickRun+1)) {
		return s, 0
	}
	var b strings.Builder
	b.Grow(len(s))
	shortened, run := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '`' {
			run = 0
			b.WriteByte(c)
			continue
		}
		run++
		switch {
		case run <= maxBacktickRun:
			b.WriteByte(c)
		case run == maxBacktickRun+1:
			shortened++
		}
	}
	return b.String(), shortened
}

// longestBacktickRun returns the length of the longest run of backticks in s.
func longestBacktickRun(s string) int {
	longest, run := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] != '`' {
			run = 0
			continue
		}
		run++
		if run > longest {
			longest = run
		}
	}
	return longest
}

// ---------------------------------------------------------------------------
// Redaction (design 3.3)
// ---------------------------------------------------------------------------

// redactRule names one redaction rule of design 3.3; its value indexes the
// per-rule counters.
type redactRule int

// The rules, in the order they are applied. The order matters: a private key
// block goes first so no later rule works on its body, and the local-path rule
// goes last so it cannot hide the start of a secret from the rules before it.
const (
	redactPrivateKey redactRule = iota
	redactAuthorization
	redactAssignment
	redactTokenShape
	redactURLCredential
	redactLocalPath
	redactRuleCount
)

// redactRuleNames are the labels Export notes uses for each rule's count. A
// count is by rule and number, never by content.
var redactRuleNames = [redactRuleCount]string{ // #nosec G101 -- labels of the redaction rules, not credentials
	redactPrivateKey:    "private key",
	redactAuthorization: "authorization value",
	redactAssignment:    "secret assignment",
	redactTokenShape:    "token shape",
	redactURLCredential: "URL credential",
	redactLocalPath:     "local path",
}

// redactOptions carries the two inputs of the path-hiding rule. Empty values
// are skipped. The CLI passes the workspace's Root and its CanonicalRoot, which
// differ when a symlink is in the path.
type redactOptions struct {
	// Home is the exporting user's home directory; it becomes "~".
	Home string
	// Workspaces are the workspace roots; each becomes "<workspace>".
	Workspaces []string
}

// exportNotes is what the text helpers count for the Export notes section.
// Counters are plain integers, so no map is ranged over on the way to output.
type exportNotes struct {
	// redactions counts values replaced, per rule.
	redactions [redactRuleCount]int
	// backtickRunsShortened counts runs cut to maxBacktickRun by the cleaning.
	backtickRunsShortened int
}

// The redaction patterns. They are Go regexp (RE2), so the running time of each
// is linear in its input whatever the input holds (test 29 times a 1 MiB input).
var (
	// Rule 1: the header matched anywhere in a line, so a diff prefix before it
	// is no cover. The block runs to the matching END line, or to the end of the
	// value when there is none; the diff prefix before the END line is inside
	// the match, so the block's prefixed lines go with it.
	rePrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|\z)`)

	// Rule 2: group 2 is the word after Bearer, Basic or token.
	reAuthorization = regexp.MustCompile(`(?i)(\bauthorization["']?[ \t]*:[ \t]*["']?(?:bearer|basic|token)[ \t]+)([^\s"']+)`)

	// Rule 3: a name holding one of the keywords, an = or :, and a value up to
	// the next space or end of line (or a quoted value, for the JSON form).
	// Group 2 is the value.
	reAssignment = regexp.MustCompile(`(?i)((?:TOKEN|SECRET|PASSWORD|PASSWD|API_KEY|APIKEY|ACCESS_KEY|PRIVATE_KEY|CREDENTIAL)[A-Za-z0-9_.-]*["']?[ \t]*[=:][ \t]*)("[^"\n]*"|'[^'\n]*'|[^\s"']+)`)

	// Rule 4: known token shapes. \b keeps "task-..." from reading as "sk-...".
	reTokenShape = regexp.MustCompile(`\b(?:sk-ant-[A-Za-z0-9_-]{20,}|sk-[A-Za-z0-9_-]{20,}|gh[pos]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[bp]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)`)

	// Rule 5: scheme://user:password@host; group 2 is the password.
	reURLCredential = regexp.MustCompile(`(\b[A-Za-z][A-Za-z0-9+.-]*://[^\s:/@"']+:)([^\s@/"']+)(@)`)

	// Rule 6, the generic forms. Group 1 keeps the character before the path,
	// which must not itself belong to a longer path.
	reUnixHome    = regexp.MustCompile(`(^|[^A-Za-z0-9_./~-])/(?:Users|home)/[^/\s]+/`)
	reWindowsHome = regexp.MustCompile(`(^|[^A-Za-z0-9])[A-Za-z]:\\Users\\[^\\\s]+\\`)
)

// redactText applies the six rules of design 3.3 to s, in order, and returns the
// result. Each replaced value is counted in notes (nil is allowed). s should
// already be cleaned and must be the whole, untrimmed value.
func redactText(s string, opts redactOptions, notes *exportNotes) string {
	var n [redactRuleCount]int
	s = replaceGroup(rePrivateKey, s, 0, "[redacted: private key]", &n[redactPrivateKey])
	s = replaceGroup(reAuthorization, s, 2, "[redacted]", &n[redactAuthorization])
	s = replaceGroup(reAssignment, s, 2, "[redacted]", &n[redactAssignment])
	s = replaceGroup(reTokenShape, s, 0, "[redacted]", &n[redactTokenShape])
	s = replaceGroup(reURLCredential, s, 2, "[redacted]", &n[redactURLCredential])
	s = hideLocalPaths(s, opts, &n[redactLocalPath])
	if notes != nil {
		for i := range n {
			notes.redactions[i] += n[i]
		}
	}
	return s
}

// replaceGroup replaces capture group `group` of every match of re in s with
// repl and adds the number of replacements to *count. A match whose group
// already reads repl is left alone and not counted, so one value redacted by an
// earlier rule is not counted twice.
func replaceGroup(re *regexp.Regexp, s string, group int, repl string, count *int) string {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if matches == nil {
		return s
	}
	var b strings.Builder
	last := 0
	changed := false
	for _, m := range matches {
		start, end := m[2*group], m[2*group+1]
		if start < 0 || s[start:end] == repl {
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(repl)
		last = end
		changed = true
		*count++
	}
	if !changed {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// hideLocalPaths is rule 6: the workspace roots become "<workspace>", the home
// directory "~", and whatever matches /Users/<name>/, /home/<name>/ or
// C:\Users\<name>\ becomes "~/" or "~\". It adds the number of replacements to
// *count. Best effort and narrow on purpose (design 3.5): a path of another
// machine in any other shape passes through.
func hideLocalPaths(s string, opts redactOptions, count *int) string {
	// Longest root first, so a root nested in another is not half replaced.
	roots := append([]string(nil), opts.Workspaces...)
	sort.SliceStable(roots, func(i, j int) bool { return len(roots[i]) > len(roots[j]) })
	for _, root := range roots {
		s = replacePathRoot(s, root, "<workspace>", count)
	}
	s = replacePathRoot(s, opts.Home, "~", count)
	*count += len(reUnixHome.FindAllStringIndex(s, -1))
	s = reUnixHome.ReplaceAllString(s, "${1}~/")
	*count += len(reWindowsHome.FindAllStringIndex(s, -1))
	s = reWindowsHome.ReplaceAllString(s, `${1}~\`)
	return s
}

// replacePathRoot replaces each occurrence of root in s that stands as a whole
// path prefix with repl. An occurrence preceded by a path character (it would be
// the tail of a longer path) or followed by a name character (/data/devious for
// root /data/dev) is left alone. An empty root, or one that is only separators,
// is skipped.
func replacePathRoot(s, root, repl string, count *int) string {
	root = strings.TrimRight(root, `/\`)
	if root == "" {
		return s
	}
	var b strings.Builder
	written, from := 0, 0
	for {
		i := strings.Index(s[from:], root)
		if i < 0 {
			break
		}
		i += from
		end := i + len(root)
		from = i + 1
		if i > 0 && isPathByte(s[i-1]) {
			continue
		}
		if end < len(s) && isNameByte(s[end]) {
			continue
		}
		b.WriteString(s[written:i])
		b.WriteString(repl)
		written, from = end, end
		*count++
	}
	if written == 0 {
		return s
	}
	b.WriteString(s[written:])
	return b.String()
}

// isNameByte reports whether c can continue a path component's name.
func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// isPathByte reports whether c, standing right before a root, shows the root is
// the tail of a longer path.
func isPathByte(c byte) bool {
	return isNameByte(c) || c == '.' || c == '/' || c == '\\' || c == '~'
}

// prepareText is the first two steps of the fixed order for one value: clean
// it, then redact the whole untrimmed result. It returns the text and the
// number of backtick runs the cleaning shortened in this value, for the caller
// to mark on the entry; notes (nil is allowed) also gets the totals.
func prepareText(s string, opts redactOptions, notes *exportNotes) (string, int) {
	s, shortened := cleanExportText(s)
	s = redactText(s, opts, notes)
	if notes != nil {
		notes.backtickRunsShortened += shortened
	}
	return s, shortened
}

// ---------------------------------------------------------------------------
// Trimming (design 2.3)
// ---------------------------------------------------------------------------

// cutAtRune returns s cut to at most n bytes without splitting a UTF-8
// sequence.
func cutAtRune(s string, n int) string {
	if n >= len(s) {
		return s
	}
	if n < 0 {
		n = 0
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// outputTrim is a command's output after the head and tail rule.
type outputTrim struct {
	// Text is the output to put in a console fence, with its markers.
	Text string
	// LinesOmitted is the number of lines between head and tail (0: none).
	LinesOmitted int
	// LinesCut is the number of shown lines cut at outputLineRunes.
	LinesCut int
	// ByteCapped reports that the 8 KiB cap acted.
	ByteCapped bool
	// Shortened is the number of backtick runs shortened in this value.
	Shortened int
}

// trimOutput applies the output rule of design 2.3 to text that is already
// cleaned and redacted: the first 20 and last 20 lines, each cut at 240 runes
// with "...", and 8 KiB in all. Between head and tail it writes
// "[... N lines omitted ...]"; when the byte cap acts it ends the text with
// "[... output cut to 8 KiB ...]", inside the 8 KiB. Exactly 40 lines or fewer
// get no omission marker. One trailing newline is dropped.
func trimOutput(s string) outputTrim {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return outputTrim{}
	}
	var res outputTrim
	lines := strings.Split(s, "\n")
	cut := func(ls []string) []string {
		out := make([]string, len(ls))
		for i, l := range ls {
			var did bool
			out[i], did = cutLineRunes(l, outputLineRunes)
			if did {
				res.LinesCut++
			}
		}
		return out
	}
	var shown []string
	if len(lines) > outputHeadLines+outputTailLines {
		res.LinesOmitted = len(lines) - outputHeadLines - outputTailLines
		shown = append(shown, cut(lines[:outputHeadLines])...)
		shown = append(shown, fmt.Sprintf("[... %d lines omitted ...]", res.LinesOmitted))
		shown = append(shown, cut(lines[len(lines)-outputTailLines:])...)
	} else {
		shown = cut(lines)
	}
	text := strings.Join(shown, "\n")
	if len(text) > outputMaxBytes {
		const marker = "[... output cut to 8 KiB ...]"
		text = cutAtRune(text, outputMaxBytes-len(marker)-1) + "\n" + marker
		res.ByteCapped = true
	}
	res.Text = text
	return res
}

// cutLineRunes cuts line to n runes and appends "..." when it was longer. It
// reports whether it cut.
func cutLineRunes(line string, n int) (string, bool) {
	if utf8.RuneCountInString(line) <= n {
		return line, false
	}
	i, runes := 0, 0
	for i < len(line) && runes < n {
		_, size := utf8.DecodeRuneInString(line[i:])
		i += size
		runes++
	}
	return line[:i] + "...", true
}

// prepareOutput is the whole pipeline for a command's output: clean, redact the
// whole untrimmed text, then trim. The caller removes a leading
// "command_failed: ..." header first and puts the result in a console fence.
func prepareOutput(s string, opts redactOptions, notes *exportNotes) outputTrim {
	s, shortened := prepareText(s, opts, notes)
	res := trimOutput(s)
	res.Shortened = shortened
	return res
}

// blockTrim is the Task or the Final report after the byte cap.
type blockTrim struct {
	// Text is the text to put in a text fence, with the marker line when cut.
	Text string
	// BytesCut is the number of bytes not shown (0: none).
	BytesCut int
	// Shortened is the number of backtick runs shortened in this value.
	Shortened int
}

// trimBlock cuts already redacted text to max bytes on a rune boundary and, when
// it cut, adds the line "[... cut: N bytes not shown ...]".
func trimBlock(s string, max int) blockTrim {
	if len(s) <= max {
		return blockTrim{Text: s}
	}
	kept := cutAtRune(s, max)
	n := len(s) - len(kept)
	return blockTrim{Text: fmt.Sprintf("%s\n[... cut: %d bytes not shown ...]", kept, n), BytesCut: n}
}

// prepareBlock is the whole pipeline for the Task (max maxTaskBytes) and the
// Final report (max maxReportBytes): clean, redact the whole text, then cut.
func prepareBlock(s string, max int, opts redactOptions, notes *exportNotes) blockTrim {
	s, shortened := prepareText(s, opts, notes)
	res := trimBlock(s, max)
	res.Shortened = shortened
	return res
}

// spanTrim is a single-line value after the span cap.
type spanTrim struct {
	// Text is the value, with " [... cut ...]" appended when it was cut.
	Text string
	// Cut reports that the cap acted.
	Cut bool
	// Shortened is the number of backtick runs shortened in this value.
	Shortened int
}

// cutSpan cuts already redacted text to maxSpanBytes on a rune boundary and
// marks the cut with " [... cut ...]".
func cutSpan(s string) spanTrim {
	if len(s) <= maxSpanBytes {
		return spanTrim{Text: s}
	}
	return spanTrim{Text: cutAtRune(s, maxSpanBytes) + " [... cut ...]", Cut: true}
}

// prepareSpan is the whole pipeline for a value shown in a code span (a path,
// query, glob, argv, pattern, name): clean, redact, cut. codeSpan turns it into
// one line.
func prepareSpan(s string, opts redactOptions, notes *exportNotes) spanTrim {
	s, shortened := prepareText(s, opts, notes)
	res := cutSpan(s)
	res.Shortened = shortened
	return res
}

// diffBudget is what is left of a document's 6 MiB of shown diff text. One
// value is shared by every diff of one export.
type diffBudget struct {
	remaining int
}

// newDiffBudget returns a full budget.
func newDiffBudget() *diffBudget {
	return &diffBudget{remaining: diffBudgetBytes}
}

// diffTrim is a proposal's diff after the line, byte and budget caps.
type diffTrim struct {
	// Text is the diff to put in a diff fence, with its marker; or, when the
	// budget is spent, the replacement line.
	Text string
	// Shown is false when the budget was spent and no diff text is shown.
	Shown bool
	// LinesCut is the number of lines not shown (0: none).
	LinesCut int
	// Shortened is the number of backtick runs shortened in this value.
	Shortened int
}

// trimDiff applies design 2.3's diff rule to an already redacted diff: at most
// maxDiffLines lines, at most maxDiffBytes bytes and at most what is left of b,
// the smallest of the three. sum is the sha256 (hex) of the whole diff as it was
// sent, which the markers carry. The cut falls on a line boundary unless the
// first line alone is too long. What is shown is taken from b. A spent budget
// shows no text, only the replacement line.
func trimDiff(s, sum string, b *diffBudget) diffTrim {
	if b.remaining <= 0 {
		return diffTrim{Text: fmt.Sprintf("[diff not shown: the 6 MiB diff budget of this export is spent; sha256 %s]", sum)}
	}
	limit := min(maxDiffBytes, b.remaining)
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	used, n := 0, 0
	for n < len(lines) && n < maxDiffLines && used+len(lines[n])+1 <= limit {
		used += len(lines[n]) + 1
		n++
	}
	var text string
	if n == 0 {
		// The first line alone passes the cap: show the part that fits.
		text = cutAtRune(lines[0], limit)
		used = len(text) + 1
		n = 1
	} else {
		text = strings.Join(lines[:n], "\n")
	}
	res := diffTrim{Text: text, Shown: true}
	if n < len(lines) {
		res.LinesCut = len(lines) - n
		res.Text += fmt.Sprintf("\n[... diff cut: %d more lines, sha256 %s of the whole diff ...]", res.LinesCut, sum)
	}
	b.remaining -= used
	return res
}

// prepareDiff is the whole pipeline for a proposal's diff: clean, redact the
// whole untrimmed diff, then trim. The digest in the markers is of the diff as
// sent (the argument), not of the redacted text, so it can be matched against
// the bytes the log holds.
func prepareDiff(s string, opts redactOptions, notes *exportNotes, b *diffBudget) diffTrim {
	sum := sha256.Sum256([]byte(s))
	cleaned, shortened := prepareText(s, opts, notes)
	res := trimDiff(cleaned, hex.EncodeToString(sum[:]), b)
	res.Shortened = shortened
	return res
}

// ---------------------------------------------------------------------------
// Fences and spans (design 3.4, steps 2 and 3)
// ---------------------------------------------------------------------------

// fenceBlock returns content as a fenced block, ending in a newline. The fence
// is a run of backticks one longer than the longest run anywhere in content, and
// at least three, so no line of content can close it. It opens and closes at
// column 0 and the content's lines are copied byte for byte, never indented.
// info is one of the fixed words fenceText, fenceConsole and fenceDiff. content
// must be the text that will be written, after redaction and trimming: the
// length is computed from it.
func fenceBlock(info, content string) string {
	ticks := strings.Repeat("`", max(3, longestBacktickRun(content)+1))
	var b strings.Builder
	b.WriteString(ticks)
	b.WriteString(info)
	b.WriteByte('\n')
	if content != "" {
		b.WriteString(content)
		if !strings.HasSuffix(content, "\n") {
			b.WriteByte('\n')
		}
	}
	b.WriteString(ticks)
	b.WriteByte('\n')
	return b.String()
}

// codeSpan returns s as a one-line code span. Newlines and tabs become a space;
// the delimiter is a backtick run one longer than the longest run in s, padded
// with one space on each side when s starts or ends with a backtick. An empty
// value is written as a span holding one space, since two bare backticks are not
// a span. A span is never put in a table cell.
func codeSpan(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\r' {
			return ' '
		}
		return r
	}, s)
	if s == "" {
		s = " "
	}
	ticks := strings.Repeat("`", longestBacktickRun(s)+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		return ticks + " " + s + " " + ticks
	}
	return ticks + s + ticks
}
