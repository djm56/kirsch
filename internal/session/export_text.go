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

	// maxRedactBytes is the read cap of design 2.3 and 3.3: the largest single
	// value the helpers clean and redact. A value over it is not shown at all
	// (prepareText returns a fixed notice), because redacting the whole untrimmed
	// value copies it several times and the Task (the first user message) has no
	// cap upstream. 1 MiB is four times the largest diff a proposal can hold
	// (MaxProposedDiffBytes, 256 KiB) and thirty-two times the Final report's cap;
	// command output and diffs are also capped upstream, so only the Task and a
	// field the log's writer never capped can reach it. At roughly ten copies the
	// peak stays near 10 MiB for one value.
	maxRedactBytes = 1 << 20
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
	// valuesTooLarge counts values over maxRedactBytes that were replaced by the
	// fixed notice and not shown.
	valuesTooLarge int
}

// ruleHits is the number of values each redaction rule replaced in one value.
type ruleHits [redactRuleCount]int

// addPrepared adds the counts of a value that was cleaned and redacted earlier
// than the place that writes it (a tool name or an unknown record type name, which
// are grouped by their redacted text), so the totals still count it once:
// shortened backtick runs, tooLarge values shown as the notice, and hits per rule.
func (n *exportNotes) addPrepared(shortened, tooLarge int, hits ruleHits) {
	n.backtickRunsShortened += shortened
	n.valuesTooLarge += tooLarge
	for i := range hits {
		n.redactions[i] += hits[i]
	}
}

// Any reports whether any rule replaced anything.
func (h ruleHits) Any() bool {
	for _, n := range h {
		if n > 0 {
			return true
		}
	}
	return false
}

// The placeholders the rules write. A later rule leaves a value that an earlier
// one already replaced alone (see isPlaceholderValue).
const (
	placeholderRedacted   = "[redacted]"
	placeholderPrivateKey = "[redacted: private key]"
)

// The redaction patterns. They are Go regexp (RE2), so the running time of each
// is linear in its input whatever the input holds (test 29 times a 1 MiB input).
var (
	// Rule 1: the header matched anywhere in a line, so a diff prefix before it
	// is no cover. The block runs to the matching END line, or to the end of the
	// value when there is none; the diff prefix before the END line is inside
	// the match, so the block's prefixed lines go with it. "PRIVATE KEY BLOCK" is
	// the PGP form. Any JSON-escaped newlines (backslash and n) right after the
	// END line are part of the match, so a value in a JSON string is replaced
	// whole and not left as a placeholder followed by an escape.
	rePrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----(?:\\[nrt])*|\z)`)

	// Rule 1, the other end: an END line that no BEGIN went with, which is what
	// the tail of a value is when the tool dropped its middle. Whatever stands
	// before it in the value could be the body, so it is all replaced.
	reOrphanKeyEnd = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----(?:\\[nrt])*`)

	// Rule 2: group 2 is the word after Bearer, Basic or token, which may itself
	// be quoted (the quote stays in group 1).
	reAuthorization = regexp.MustCompile(`(?i)(\bauthorization["']?[ \t]*:[ \t]*["']?(?:bearer|basic|token)[ \t]+["']?)([^\s"']+)`)

	// Rule 3: a name holding one of the keywords (the key names also in their
	// hyphen form, as scripts/secret-scan.sh reads api[_-]?key), an = or :, and a
	// value. The name may be followed by a quote, escaped or not ("password\":").
	// Group 2 is the value, the first alternative that fits:
	//   - an escaped-quote value, \"...\", to the next \" or to the end of the line
	//     (a JSON string inside a JSON string, so a value with spaces is whole);
	//   - a double-quoted value, to its closing quote or, when there is none, to the
	//     end of the line, so an unclosed quote hides the rest of the line and does
	//     not leave a tail; a backslash escapes the character after it, so an
	//     escaped quote inside the value ("ab\"cd") does not end it (review 4c-2 W2);
	//   - a single-quoted value, to its closing quote or the end of the line;
	//   - an unquoted value, to the next space or the end of the line, whatever
	//     quote characters it holds (password=ab'cd is one value).
	// A value that starts with a quote is never read as an unquoted one, so the
	// quoted forms are what the rows above are for (review 4a-p WA).
	reAssignment = regexp.MustCompile(`(?i)((?:TOKEN|SECRET|PASSWORD|PASSWD|API[_-]?KEY|ACCESS[_-]?KEY|PRIVATE[_-]?KEY|CREDENTIAL)[A-Za-z0-9_.-]*(?:\\?["'])?[ \t]*[=:][ \t]*)(\\"(?:[^\n]*?\\"|[^\n]*)|"(?:[^"\\\n]|\\.)*"?|'[^'\n]*'?|[^\s"'][^\s]*)`)

	// Rule 4: known token shapes. \b keeps "task-..." from reading as "sk-...".
	reTokenShape = regexp.MustCompile(`\b(?:sk-ant-[A-Za-z0-9_-]{20,}|sk-[A-Za-z0-9_-]{20,}|gh[pos]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[bp]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)`)

	// Rule 5: scheme://user:password@host; group 2 is the password. The user may
	// be empty (redis://:password@host).
	reURLCredential = regexp.MustCompile(`(\b[A-Za-z][A-Za-z0-9+.-]*://[^\s:/@"']*:)([^\s@/"']+)(@)`)

	// Rule 6, the generic forms. Group 1 keeps what stands before the path: the
	// start, a character that does not belong to a longer path, the "://" of a
	// file URL, or a one-letter flag such as -I. The user name stops at a
	// separator, a quote or a bracket, so /home/bob:/home/carol/bin hides both.
	reUnixHome    = regexp.MustCompile(`(^|[^A-Za-z0-9_./~-]|://|(?:^|[^A-Za-z0-9_./~-])-[A-Za-z])/(?:Users|home)/` + homeName)
	reWSLHome     = regexp.MustCompile(`(^|[^A-Za-z0-9_./~-])/mnt/[A-Za-z]/Users/` + homeName)
	reWindowsHome = regexp.MustCompile(`(^|[^A-Za-z0-9])[A-Za-z]:[\\/]+Users[\\/]+` + homeName)

	// Rule 6 for a user name that holds spaces ("Jane Doe"): two to four words
	// that are followed at once by a separator or a quote, so the name is known to
	// end there. A name of one word, or a run of prose words that is not followed
	// by a separator (/Users/alice and then /x), is the plain rule's. Group 1 is
	// the same prefix as the plain forms, group 2 the terminator, which is kept.
	// These run before the plain forms so the plain rule never sees half a name
	// (review 4a-p WB).
	reUnixHomeSpaced    = regexp.MustCompile(`(^|[^A-Za-z0-9_./~-]|://|(?:^|[^A-Za-z0-9_./~-])-[A-Za-z])/(?:Users|home)/` + homeNameSpaced)
	reWSLHomeSpaced     = regexp.MustCompile(`(^|[^A-Za-z0-9_./~-])/mnt/[A-Za-z]/Users/` + homeNameSpaced)
	reWindowsHomeSpaced = regexp.MustCompile(`(^|[^A-Za-z0-9])[A-Za-z]:[\\/]+Users[\\/]+` + homeNameSpaced)
)

// homeName is the regexp for a user name after /Users/, /home/ or Users\: at
// least one character that is not white space, a slash, a backslash, a list
// separator, a quote, an angle or round or square or curly bracket, a comma, a
// pipe or an equals sign. "/Users/<name>/" in prose therefore does not match.
const homeName = "[^\\s/\\\\:;\"'`<>|,()\\[\\]{}=]+"

// homeNameSpaced is a user name of two to four homeName words, each pair
// separated by one space, and the separator or quote that ends it (group 2).
const homeNameSpaced = homeName + "(?: " + homeName + "){1,3}([/\\\\\"'])"

// redactText applies the six rules of design 3.3 to s, in order, and returns the
// result. Each replaced value is counted in notes (nil is allowed). s should
// already be cleaned and must be the whole, untrimmed value.
func redactText(s string, opts redactOptions, notes *exportNotes) string {
	s, n := redactCounted(s, opts)
	if notes != nil {
		for i := range n {
			notes.redactions[i] += n[i]
		}
	}
	return s
}

// redactCounted is redactText returning the hits of this one value, so a caller
// can tell whether any rule acted on it (the diff digest depends on that).
func redactCounted(s string, opts redactOptions) (string, ruleHits) {
	var n ruleHits
	s = redactPrivateKeys(s, &n[redactPrivateKey])
	s = replaceGroup(reAuthorization, s, 2, placeholderRedacted, &n[redactAuthorization])
	s = replaceGroup(reAssignment, s, 2, placeholderRedacted, &n[redactAssignment])
	// Rules 4 and 5 are tried only when the value holds a literal that every match
	// of the rule starts with or holds; the check is exact, so it changes no output
	// and spares the regexp engine a scan of every byte (review 4c-2 W5).
	if containsAny(s, tokenShapeLiterals) {
		s = replaceGroup(reTokenShape, s, 0, placeholderRedacted, &n[redactTokenShape])
	}
	if strings.Contains(s, "://") {
		s = replaceGroup(reURLCredential, s, 2, placeholderRedacted, &n[redactURLCredential])
	}
	s = hideLocalPaths(s, opts, &n[redactLocalPath])
	return s, n
}

// tokenShapeLiterals is the start of every alternative of reTokenShape: a match
// of rule 4 holds one of them.
var tokenShapeLiterals = []string{"sk-", "ghp_", "gho_", "ghs_", "github_pat_", "xoxb-", "xoxp-", "AKIA", "eyJ"}

// containsAny reports whether s holds any of the literals.
func containsAny(s string, literals []string) bool {
	for _, l := range literals {
		if strings.Contains(s, l) {
			return true
		}
	}
	return false
}

// maxOrphanKeyBodyBytes bounds what one orphan END line removes: the text before
// it, up to this many bytes (never past the end of the previous removal). A PEM
// body is a few KiB (a 4096-bit RSA key is about 3 KiB, a 16384-bit one about 13
// KiB), so 16 KiB reaches the start of any real key, and text further back is not
// the body. Without a bound one stray END line in a long output, such as a test
// that quotes the footer, would remove everything before it (review 4a-p WC).
const maxOrphanKeyBodyBytes = 16 << 10

// redactPrivateKeys is rule 1: each BEGIN...END block, or BEGIN...end of value,
// becomes the private key placeholder. An END line with no BEGIN before it is
// what is left of a block whose start was cut upstream (the tool keeps a head and
// a tail of a long output), so the text before it, from the start of the value or
// from maxOrphanKeyBodyBytes back when that is nearer, up to and including the
// END line, is replaced by a placeholder that says how many bytes it removed.
// Several orphan END lines each remove their own stretch, none reaching back into
// what the one before removed.
func redactPrivateKeys(s string, count *int) string {
	// A block holds "-----BEGIN " and an END line holds "-----END ": with neither
	// literal there is nothing for the patterns to find (review 4c-2 W5).
	if strings.Contains(s, "-----BEGIN ") {
		s = replaceGroup(rePrivateKey, s, 0, placeholderPrivateKey, count)
	}
	if !strings.Contains(s, "-----END ") {
		return s
	}
	ends := reOrphanKeyEnd.FindAllStringIndex(s, -1)
	if len(ends) == 0 {
		return s
	}
	var b strings.Builder
	written := 0
	for _, e := range ends {
		start := max(written, e[0]-maxOrphanKeyBodyBytes)
		for start > written && !utf8.RuneStart(s[start]) {
			start-- // never start inside a UTF-8 sequence; removing a little more is safe
		}
		b.WriteString(s[written:start])
		fmt.Fprintf(&b, "[redacted: private key, %d bytes removed]", e[1]-start)
		written = e[1]
		*count++
	}
	b.WriteString(s[written:])
	return b.String()
}

// isPlaceholderValue reports whether s[start:end], a rule's value group, is only
// a placeholder written by an earlier rule (so it must not be replaced or counted
// again). The value may be one quote on each side, and its end may fall inside
// the placeholder when the rule's own pattern stops at a space ("[redacted:" of
// "[redacted: private key]"). A placeholder is "[redacted]" or "[redacted: private
// key]" or the orphan form "[redacted: private key, N bytes removed]": it starts
// with "[redacted" and the value ends no later than its closing bracket. A value
// with any other text next to a placeholder, such as password=x[redacted] or
// password=[redacted]x, is not one: it is replaced whole.
func isPlaceholderValue(s string, start, end int) bool {
	if start < end && (s[start] == '"' || s[start] == '\'') {
		quote := s[start]
		start++
		if end > start && s[end-1] == quote {
			end--
		}
	}
	rest := s[start:]
	known := strings.HasPrefix(rest, placeholderRedacted) ||
		strings.HasPrefix(rest, "[redacted: private key]") ||
		strings.HasPrefix(rest, "[redacted: private key, ")
	if start >= end || !known {
		return false
	}
	closing := strings.IndexByte(rest, ']')
	return closing >= 0 && end <= start+closing+1
}

// replaceGroup replaces capture group `group` of every match of re in s with
// repl and adds the number of replacements to *count. A match whose group is
// only a placeholder of an earlier rule is left alone and not counted, so one
// value redacted by an earlier rule is not counted twice or mangled.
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
		if start < 0 || isPlaceholderValue(s, start, end) {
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
// directory "~", and whatever matches /Users/<name>, /home/<name>,
// /mnt/<drive>/Users/<name> or C:\Users\<name> (either slash, any number of
// them, so JSON-escaped text too) becomes "~", with the rest of the path kept.
// It adds the number of replacements to *count. Best effort and narrow on
// purpose (design 3.5): a path of another machine in any other shape passes
// through.
func hideLocalPaths(s string, opts redactOptions, count *int) string {
	// Longest root first, so a root nested in another is not half replaced.
	roots := append([]string(nil), opts.Workspaces...)
	sort.SliceStable(roots, func(i, j int) bool { return len(roots[i]) > len(roots[j]) })
	for _, root := range roots {
		s = replacePathRoot(s, root, "<workspace>", count)
	}
	s = replacePathRoot(s, opts.Home, "~", count)
	// The Windows form goes first: "C:/Users/x" would otherwise read as a Unix
	// path after the colon.
	// The spaced forms first, each keeping its terminator (group 2), then the plain
	// ones.
	// Each form is tried only when the literal text every match of it holds is
	// there: the patterns start with an alternation, so the regexp engine has no
	// literal to skip ahead to and would otherwise scan every byte of a large
	// value (a hidden diff) six times. The checks are exact: a form that holds
	// none of its literal cannot match, so the output does not change (review 4c-2
	// W5).
	windows := strings.Contains(s, "Users")
	wsl := strings.Contains(s, "/mnt/") && windows
	unix := strings.Contains(s, "/Users/") || strings.Contains(s, "/home/")
	if windows {
		s = replaceHomeCounted(reWindowsHomeSpaced, s, "${1}~${2}", count)
	}
	if wsl {
		s = replaceHomeCounted(reWSLHomeSpaced, s, "${1}~${2}", count)
	}
	if unix {
		s = replaceHomeCounted(reUnixHomeSpaced, s, "${1}~${2}", count)
	}
	if windows {
		s = replaceHomeCounted(reWindowsHome, s, "${1}~", count)
	}
	if wsl {
		s = replaceHomeCounted(reWSLHome, s, "${1}~", count)
	}
	if unix {
		s = replaceHomeCounted(reUnixHome, s, "${1}~", count)
	}
	return s
}

// replaceHomeCounted replaces every match of re in s with repl (which may use the
// groups), adds the number of matches to *count and returns the result. It finds
// the matches once and returns s as it is when there are none, so the second pass
// of a replace is run only when it changes something.
func replaceHomeCounted(re *regexp.Regexp, s, repl string, count *int) string {
	n := len(re.FindAllStringIndex(s, -1))
	if n == 0 {
		return s
	}
	*count += n
	return re.ReplaceAllString(s, repl)
}

// pathStartOK reports whether a root found at s[i:] begins a path of its own and
// is not the tail of a longer one. It does when it starts the text, when the
// byte before it is no path character, when it follows the "://" of a file URL
// (file:///Users/x), or when it follows a one-letter flag that is itself a
// separate word (-I/Users/x, -L/home/y).
func pathStartOK(s string, i int) bool {
	if i == 0 || !isPathByte(s[i-1]) {
		return true
	}
	if i >= 3 && s[i-3:i] == "://" {
		return true
	}
	c := s[i-1]
	letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	return letter && i >= 2 && s[i-2] == '-' && (i == 2 || !isPathByte(s[i-3]))
}

// replacePathRoot replaces each occurrence of root in s that stands as a whole
// path prefix with repl. An occurrence that does not begin a path (pathStartOK:
// it would be the tail of a longer path) or that is followed by a name character
// (/data/devious for root /data/dev) or by a dot and a name character
// (/work/proj.bak) is left alone; a dot ending a sentence is not part of a name.
// An empty root, or one that is only separators, is skipped.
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
		if !pathStartOK(s, i) {
			continue
		}
		if end < len(s) && isNameByte(s[end]) {
			continue
		}
		if end+1 < len(s) && s[end] == '.' && isNameByte(s[end+1]) {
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

// textInfo is what prepareText reports about one value, for the caller to mark
// on the entry (design 2.3); notes also gets the totals.
type textInfo struct {
	// Shortened is the number of backtick runs the cleaning shortened.
	Shortened int
	// Hits is the number of values each redaction rule replaced.
	Hits ruleHits
	// TooLarge reports that the value was over maxRedactBytes: the text returned
	// is the fixed notice, and the value was neither cleaned nor redacted.
	TooLarge bool
}

// valueTooLargeNotice is what is shown in place of a value of n bytes that is
// over maxRedactBytes. It holds nothing of the value but its length.
func valueTooLargeNotice(n int) string {
	return fmt.Sprintf("[... value of %d bytes not shown ...]", n)
}

// prepareText is the first two steps of the fixed order for one value: clean
// it, then redact the whole untrimmed result. A value over maxRedactBytes is
// checked first, before any copy of it is made, and is replaced by
// valueTooLargeNotice: it is never shown, and never shown unredacted. notes (nil
// is allowed) gets the totals.
func prepareText(s string, opts redactOptions, notes *exportNotes) (string, textInfo) {
	if len(s) > maxRedactBytes {
		if notes != nil {
			notes.valuesTooLarge++
		}
		return valueTooLargeNotice(len(s)), textInfo{TooLarge: true}
	}
	s, shortened := cleanExportText(s)
	s, hits := redactCounted(s, opts)
	if notes != nil {
		notes.backtickRunsShortened += shortened
		for i := range hits {
			notes.redactions[i] += hits[i]
		}
	}
	return s, textInfo{Shortened: shortened, Hits: hits}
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
	s, info := prepareText(s, opts, notes)
	res := trimOutput(s)
	res.Shortened = info.Shortened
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

// trimBlock cuts already redacted text to limit bytes on a rune boundary and,
// when it cut, adds the line "[... cut: N bytes not shown ...]".
func trimBlock(s string, limit int) blockTrim {
	if len(s) <= limit {
		return blockTrim{Text: s}
	}
	kept := cutAtRune(s, limit)
	n := len(s) - len(kept)
	return blockTrim{Text: fmt.Sprintf("%s\n[... cut: %d bytes not shown ...]", kept, n), BytesCut: n}
}

// prepareBlock is the whole pipeline for the Task (limit maxTaskBytes) and the
// Final report (limit maxReportBytes): clean, redact the whole text, then cut.
func prepareBlock(s string, limit int, opts redactOptions, notes *exportNotes) blockTrim {
	s, info := prepareText(s, opts, notes)
	res := trimBlock(s, limit)
	res.Shortened = info.Shortened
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
	s, info := prepareText(s, opts, notes)
	res := cutSpan(s)
	res.Shortened = info.Shortened
	return res
}

// diffBudget is what is left of a document's 6 MiB of shown diff text. One
// value is shared by every diff of one export.
type diffBudget struct {
	remaining int
}

// diffBudgetLimit is the budget a new document starts with. It is a variable only
// so tests can change it: test 32 lowers it to spend the budget on a small log,
// and removes it to show that a log whose diffs then pass 16 MiB is refused by the
// document cap. No production code assigns it.
var diffBudgetLimit = diffBudgetBytes

// newDiffBudget returns a full budget.
func newDiffBudget() *diffBudget {
	return &diffBudget{remaining: diffBudgetLimit}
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
	// FirstLineCut reports that the first line was cut inside, because it alone
	// passed the cap; the marker says so.
	FirstLineCut bool
	// Shortened is the number of backtick runs shortened in this value.
	Shortened int
	// Hits is the number of values each redaction rule replaced in this diff. When
	// any is set no digest is printed (see prepareDiff).
	Hits ruleHits
}

// noDigestNote is what stands where a digest would, for a diff a redaction rule
// changed. A digest of the unredacted text would let a reader who sees all of a
// diff but one redacted value test guesses for that value offline.
const noDigestNote = "digest not shown: the diff was redacted"

// trimDiff applies design 2.3's diff rule to an already redacted diff: at most
// maxDiffLines lines, at most maxDiffBytes bytes and at most what is left of b,
// the smallest of the three. sum is the sha256 (hex) of the whole diff as it was
// sent, which the markers carry; an empty sum means the digest is not to be
// printed, and the markers say so instead. The cut falls on a line boundary
// unless the first line alone is too long, in which case that line is cut and
// the marker says so, even when it is the only line. What is shown is taken from
// b. A spent budget shows no text, only the replacement line.
func trimDiff(s, sum string, b *diffBudget) diffTrim {
	if b.remaining <= 0 {
		digest := noDigestNote
		if sum != "" {
			digest = "sha256 " + sum
		}
		return diffTrim{Text: fmt.Sprintf("[diff not shown: the 6 MiB diff budget of this export is spent; %s]", digest)}
	}
	limit := min(maxDiffBytes, b.remaining)
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	used, n := 0, 0
	for n < len(lines) && n < maxDiffLines && used+len(lines[n])+1 <= limit {
		used += len(lines[n]) + 1
		n++
	}
	var text string
	firstCut := false
	if n == 0 {
		// The first line alone passes the cap: show the part that fits.
		text = cutAtRune(lines[0], limit)
		firstCut = len(text) < len(lines[0])
		used = len(text) + 1
		n = 1
	} else {
		text = strings.Join(lines[:n], "\n")
	}
	res := diffTrim{Text: text, Shown: true, FirstLineCut: firstCut}
	if n < len(lines) {
		res.LinesCut = len(lines) - n
	}
	if res.LinesCut > 0 || firstCut {
		res.Text += "\n" + diffCutMarker(firstCut, res.LinesCut, sum)
	}
	b.remaining -= used
	return res
}

// diffCutMarker is the marker line after a cut diff. It names each cut that
// acted (the first line, the later lines) and then either the digest of the whole
// diff or, for an empty sum, noDigestNote.
func diffCutMarker(firstCut bool, moreLines int, sum string) string {
	var parts []string
	if firstCut {
		parts = append(parts, "the first line was cut")
	}
	if moreLines > 0 {
		parts = append(parts, fmt.Sprintf("%d more lines", moreLines))
	}
	digest := noDigestNote
	if sum != "" {
		digest = "sha256 " + sum + " of the whole diff"
	}
	return "[... diff cut: " + strings.Join(parts, ", ") + ", " + digest + " ...]"
}

// prepareDiff is the whole pipeline for a proposal's diff: clean, redact the
// whole untrimmed diff, then trim. The digest in the markers is of the diff as
// sent (the argument), not of the redacted text, so it can be matched against
// the bytes the log holds, but only when no redaction rule changed the diff: a
// digest of text that held a redacted value is a way to check guesses for that
// value, so it is never printed then. A diff over maxRedactBytes is replaced by
// the fixed notice, with no digest and no share of the budget.
func prepareDiff(s string, opts redactOptions, notes *exportNotes, b *diffBudget) diffTrim {
	cleaned, info := prepareText(s, opts, notes)
	if info.TooLarge {
		return diffTrim{Text: cleaned, Shown: true}
	}
	sum := ""
	if !info.Hits.Any() {
		h := sha256.Sum256([]byte(s))
		sum = hex.EncodeToString(h[:])
	}
	res := trimDiff(cleaned, sum, b)
	res.Shortened = info.Shortened
	res.Hits = info.Hits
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
