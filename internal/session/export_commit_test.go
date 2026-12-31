package session

// Tests of the Commits section of the session export (m8-d10 design 6.1, test 28,
// step 5e): the shape check of the m8-d9 commit line, the section's text and caps,
// and the redaction of a subject and a file name the real Store wrote. Secrets are
// built in code from fragments, never written as one literal.

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
)

// exCommitID40 is a full SHA-1 object id; exCommitID64 a full SHA-256 one.
const exCommitID40 = "0123456789abcdef0123456789abcdef01234567"

var exCommitID64 = strings.Repeat("fedcba98", 8)

// exAbsent marks a key exCommitRec leaves out of the line (a nil value writes null).
type exAbsent struct{}

// exCommitRec returns a commit line: the valid base (turn 1, exCommitID40, a
// subject and two files) with the fields of change put over it, a field whose value
// is exAbsent{} left out.
func exCommitRec(t *testing.T, change map[string]any) string {
	t.Helper()
	fields := map[string]any{"turn": 1, "id": exCommitID40, "subject": "fix the parser", "files": []string{"a.go", "b/c.go"}}
	for k, v := range change {
		fields[k] = v
	}
	var kv []any
	for _, k := range []string{"turn", "id", "subject", "files"} {
		if _, gone := fields[k].(exAbsent); !gone {
			kv = append(kv, k, fields[k])
		}
	}
	return exRec(t, "commit", kv...)
}

// exCommitLog returns the lines of one turn whose body is the commit lines given;
// the first commit line is line 3.
func exCommitLog(t *testing.T, commits ...string) []string {
	t.Helper()
	lines := []string{exRec(t, "turn.started", "turn", 1), exRec(t, "user.message", "content", "commit it")}
	lines = append(lines, commits...)
	return append(lines, exRec(t, "assistant.message", "content", "done"), exRec(t, "turn.completed", "status", "success"))
}

// exGitHubToken returns a token of the shape rule 4 redacts, built from fragments.
func exGitHubToken() string {
	return "gh" + "p_" + strings.Repeat("A1b2", 6)
}

// TestExportCommitLine (test 28): valid commit lines render in ## Commits, between
// Commands and Session events, with the turn, 12 digits of the id, the subject and
// the file names, and the Summary counts them; a line whose id, files, subject or
// turn is not the writer's shape refuses the export with the line number and quotes
// nothing of it, while Resume, which ignores the line, reads the same file (the
// deliberate difference); a file name with a backslash, one of 512 bytes (m8-d9's
// cut), one with a control character and one over the span cap render as cleaned
// data in a span and do not refuse. Control: a log with no commit line has no
// ## Commits and no Commits count.
func TestExportCommitLine(t *testing.T) {
	doc := exDoc(t, nil, exCommitLog(t,
		exCommitRec(t, nil),
		exCommitRec(t, map[string]any{"turn": 2, "id": exCommitID64, "subject": "", "files": []string{}}),
	)...)
	exMustContain(t, exSection(t, doc, "Commits"),
		"- Commit 1 (turn 1): `0123456789ab`, subject `fix the parser`\n",
		"- Files of commit 1: `a.go`, `b/c.go`\n",
		"- Commit 2 (turn 2): `fedcba98fedc`, subject ` `\n",
		"- Files of commit 2: none\n")
	exMustContain(t, exSection(t, doc, "Summary"), "- Commits: 2\n")
	exMustNotContain(t, doc, "Unknown record type", exCommitID40, exCommitID64)
	want := append(append(append([]string(nil), wantHeadings[:12]...), "## Commits"), wantHeadings[12:]...)
	if got := exHeadings(doc); !equalStrings(got, want) {
		t.Errorf("headings:\n got  %q\n want %q", got, want)
	}

	// Lines that are not the writer's shape refuse, each at line 3.
	for _, tc := range []struct {
		name   string
		change map[string]any
	}{
		{"id in upper case", map[string]any{"id": strings.ToUpper(exCommitID40)}},
		{"id of 39 digits", map[string]any{"id": exCommitID40[:39]}},
		{"id of 41 digits", map[string]any{"id": exCommitID40 + "0"}},
		{"id with a letter past f", map[string]any{"id": exCommitID40[:39] + "g"}},
		{"id a number", map[string]any{"id": 1234}},
		{"id null", map[string]any{"id": nil}},
		{"id absent", map[string]any{"id": exAbsent{}}},
		{"files a string", map[string]any{"files": "a.go"}},
		{"files null", map[string]any{"files": nil}},
		{"files absent", map[string]any{"files": exAbsent{}}},
		{"files an object", map[string]any{"files": map[string]any{"a": "b"}}},
		{"files holding a number", map[string]any{"files": []any{"a.go", 1}}},
		{"files holding null", map[string]any{"files": []any{nil}}},
		{"subject a number", map[string]any{"subject": 5}},
		{"subject a list", map[string]any{"subject": []string{"x"}}},
		{"subject null", map[string]any{"subject": nil}},
		{"subject absent", map[string]any{"subject": exAbsent{}}},
		{"turn a string", map[string]any{"turn": "1"}},
		{"turn a fraction", map[string]any{"turn": 1.5}},
		{"turn true", map[string]any{"turn": true}},
		{"turn null", map[string]any{"turn": nil}},
		{"turn absent", map[string]any{"turn": exAbsent{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := exCommitLog(t, exCommitRec(t, tc.change))
			path := exWrite(t, t.TempDir(), exID(1), strings.Join(lines, ""))
			got, err := Export(path, ExportOptions{Version: "0.0.0-test"})
			if !errors.Is(err, ErrMalformedSession) || got != "" {
				t.Fatalf("Export = %d bytes, %v; want ErrMalformedSession and no text", len(got), err)
			}
			if le := exLineErr(t, err); le.Line != 3 || !strings.Contains(le.Error(), "invalid commit record") {
				t.Errorf("error %q at line %d, want an invalid commit record at line 3", le.Error(), le.Line)
			}
			if strings.Contains(err.Error(), exCommitID40[:12]) || strings.Contains(err.Error(), "a.go") {
				t.Errorf("the refusal %q quotes the line", err.Error())
			}
			// The deliberate difference: Resume ignores a commit line, whatever it holds.
			if _, _, rerr := Resume(path); rerr != nil {
				t.Errorf("Resume refused the file the export refuses for its commit line: %v", rerr)
			}
		})
	}

	// A line past the commit cap is still checked: the 103rd line, invalid, refuses.
	var many []string
	for i := 0; i < maxCommits+2; i++ {
		many = append(many, exCommitRec(t, nil))
	}
	many = append(many, exCommitRec(t, map[string]any{"id": "not-hex"}))
	if _, err := exDocErr(t, nil, exCommitLog(t, many...)...); !errors.Is(err, ErrMalformedSession) || exLineErr(t, err).Line != 3+maxCommits+2 {
		t.Errorf("an invalid commit line past the cap gave %v, want a refusal at line %d", err, 3+maxCommits+2)
	}

	// Names are data: a backslash, m8-d9's 512-byte cut, a control character, a bidi
	// override and a name over the 1 KiB span cap render, cleaned, in spans.
	name512 := strings.Repeat("d/", 255) + "ab"
	long := "long-" + strings.Repeat("n", 1500)
	data := exDoc(t, nil, exCommitLog(t, exCommitRec(t, map[string]any{
		"subject": "subject with \x1b[31m an escape",
		"files":   []string{`dir\file.go`, name512, "ctl\x1bname", "bidi\u202ename", long},
	}))...)
	sec := exSection(t, data, "Commits")
	exMustContain(t, sec, "`dir\\file.go`", "`"+name512+"`", "`long-"+strings.Repeat("n", 1019)+" [... cut ...]`", "ctl", "bidi")
	exMustContain(t, data, "- Spans cut at their size limit: 1\n")
	exMustNotContain(t, data, "\x1b", "\u202e", strings.Repeat("n", 1100))
	if bad := checkMarkdownWith(data, -1, docSkeleton); len(bad) > 0 {
		t.Errorf("the checker found %d problems; first: %s", len(bad), bad[0])
	}

	// Control: no commit line, no section and no count.
	plain := exDoc(t, nil, exCommitLog(t)...)
	exMustNotContain(t, plain, "## Commits", "- Commits:")
}

// TestExportCommitAgreement is the agreement control of design 1.4 for the commit
// line. m8-d9 has no reader of the line: Resume and repair ignore it, and only
// HoldsNoTurns and HoldsOnlyChoices look at its type, counting it as a turn. So the
// control is that rule: for a file whose only line is a commit line, and for one
// with a turn and a commit line, the scan's "holds a turn" equals HoldsNoTurns
// negated, and the commit-only file exports (it holds a turn) with its section.
// Control: a file of only a model_changed line holds no turn by both readings.
func TestExportCommitAgreement(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		holds bool
	}{
		{"commit alone", []string{exCommitRec(t, nil)}, true},
		{"turn and commit", exCommitLog(t, exCommitRec(t, nil)), true},
		{"model only (control)", []string{exRec(t, "model_changed", "endpoint", "main", "model", "m")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := exWrite(t, t.TempDir(), exID(1), strings.Join(tc.lines, ""))
			none, err := HoldsNoTurns(path)
			if err != nil {
				t.Fatal(err)
			}
			sc, err := scanBytes([]byte(strings.Join(tc.lines, "")), redactOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if sc.HoldsTurn != !none || sc.HoldsTurn != tc.holds {
				t.Errorf("scan holds a turn %t, HoldsNoTurns %t; want holds %t by both", sc.HoldsTurn, none, tc.holds)
			}
			doc, err := Export(path, ExportOptions{})
			if tc.holds {
				if err != nil {
					t.Fatalf("Export: %v", err)
				}
				exMustContain(t, doc, "## Commits\n")
			} else if !errors.Is(err, ErrNoTurns) {
				t.Errorf("Export of a file with no turn: %v, want ErrNoTurns", err)
			}
		})
	}
}

// TestExportCommitCaps (test 28 and 32 for the section's caps): at most maxCommits
// commits, maxCommitFilesEach names a commit and maxCommitFileNames names in the
// section, each with its marker and its line in Export notes; a subject is cut to
// 200 runes (that the cut comes after the redaction is proved by
// TestExportCommitRedactBeforeCut). Controls: exactly at each cap, no marker.
func TestExportCommitCaps(t *testing.T) {
	commits := func(n int, files []string) []string {
		var out []string
		for i := 0; i < n; i++ {
			out = append(out, exCommitRec(t, map[string]any{"files": files}))
		}
		return out
	}
	names := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s%d.go", prefix, i)
		}
		return out
	}

	at := exDoc(t, nil, exCommitLog(t, commits(maxCommits, []string{"a.go"})...)...)
	exMustNotContain(t, at, "more commits not shown", "Cap reached, Commits:")
	over := exDoc(t, nil, exCommitLog(t, commits(maxCommits+3, []string{"a.go"})...)...)
	exMustContain(t, over, fmt.Sprintf("- Commit %d (turn 1):", maxCommits), "- 3 more commits not shown\n",
		fmt.Sprintf("- Cap reached, Commits: %d of %d shown\n", maxCommits, maxCommits+3), fmt.Sprintf("- Commits: %d\n", maxCommits+3))
	exMustNotContain(t, over, fmt.Sprintf("- Commit %d ", maxCommits+1))

	each := exDoc(t, nil, exCommitLog(t, commits(1, names("f", maxCommitFilesEach))...)...)
	exMustNotContain(t, each, "more not shown", "Cap reached, Commit file names:")
	eachOver := exDoc(t, nil, exCommitLog(t, commits(1, names("f", maxCommitFilesEach+1))...)...)
	exMustContain(t, eachOver, fmt.Sprintf("`f%d.go` and 1 more not shown\n", maxCommitFilesEach-1),
		fmt.Sprintf("- Cap reached, Commit file names: %d of %d shown\n", maxCommitFilesEach, maxCommitFilesEach+1))
	exMustNotContain(t, eachOver, fmt.Sprintf("`f%d.go`", maxCommitFilesEach))

	// The section's budget: three commits of 200 names and a fourth of 5. The third
	// shows the last 100 of the 500, the fourth none.
	lines := append(commits(3, names("s", maxCommitFilesEach)), commits(1, names("t", 5))...)
	budget := exDoc(t, nil, exCommitLog(t, lines...)...)
	exMustContain(t, budget, fmt.Sprintf("`s%d.go` and %d more not shown\n", maxCommitFileNames-2*maxCommitFilesEach-1, 3*maxCommitFilesEach-maxCommitFileNames),
		"- Files of commit 4: 5 not shown\n",
		fmt.Sprintf("- Cap reached, Commit file names: %d of %d shown\n", maxCommitFileNames, 3*maxCommitFilesEach+5))
	if n := strings.Count(exSection(t, budget, "Commits"), ".go`"); n != maxCommitFileNames {
		t.Errorf("the section lists %d names, want %d", n, maxCommitFileNames)
	}

	// The subject: cut to 200 runes (the order against redaction is tested in
	// TestExportCommitRedactBeforeCut).
	subj := exDoc(t, nil, exCommitLog(t, exCommitRec(t, map[string]any{"subject": strings.Repeat("\u00e9", 250)}))...)
	exMustContain(t, subj, "subject `"+strings.Repeat("\u00e9", maxCommitSubjectShownRunes)+"...`")
	exMustNotContain(t, subj, strings.Repeat("\u00e9", maxCommitSubjectShownRunes+1))
	exactly := exDoc(t, nil, exCommitLog(t, exCommitRec(t, map[string]any{"subject": strings.Repeat("\u00e9", maxCommitSubjectShownRunes)}))...)
	exMustContain(t, exactly, "subject `"+strings.Repeat("\u00e9", maxCommitSubjectShownRunes)+"`")
}

// TestExportCommitFromStoreIsRedacted (review 6 W1): a commit line written by the
// real Store.RecordCommit after a git_commit call goes through the export; it is in
// ## Commits and not among the unknown record types, and a secret-shaped subject
// and file name are redacted. Both are short, so no cut is involved here; a secret
// across the subject's or a name's cut is TestExportCommitRedactBeforeCut's.
// Control: the same commit with plain text shows its subject and name unchanged
// and redacts nothing.
func TestExportCommitFromStoreIsRedacted(t *testing.T) {
	record := func(subject string, files []string) string {
		return exStoreDoc(t, nil, func(s *Store) {
			s.RecordTurnStarted(3)
			s.Record(agent.RecordAppend, userText("commit"))
			fxCall(s, "g1", "git_commit", `{"message":"m"}`)
			fxResult(s, "g1", true, "committed 0123456 on main: m\n")
			s.RecordCommit(3, exCommitID40, subject, files)
			s.Record(agent.RecordAppend, fxAssistant("done"))
			s.RecordTurnCompleted("success")
		})
	}
	secret := exSecretAssignment()
	token := exGitHubToken()
	doc := record("fix: "+secret, []string{"keys/" + token + ".txt", "a.go"})
	sec := exSection(t, doc, "Commits")
	exMustContain(t, sec, "- Commit 1 (turn 3): `0123456789ab`, subject `fix: password=[redacted]`\n",
		"- Files of commit 1: `keys/[redacted].txt`, `a.go`\n")
	exMustNotContain(t, doc, secret[len("password="):], token, "Unknown record type", "Values redacted: none")
	exMustContain(t, doc, "- Other tool `git_commit`: ok 1, failed 0\n")

	plain := record("fix the parser", []string{"keys/readme.txt"})
	exMustContain(t, exSection(t, plain, "Commits"), "subject `fix the parser`", "`keys/readme.txt`")
	exMustContain(t, plain, "- Values redacted: none\n")
}

// exNoFragment fails the test when doc holds any run of 6 or more consecutive
// bytes of secret. The rule: a token of rule 4 is a 4-byte public prefix and at
// least 20 characters of body; a run under 6 bytes is at most the prefix and one
// character, or 5 body characters, neither of which identifies the token, while a
// longer run is a fragment that a cut left behind.
func exNoFragment(t *testing.T, doc, secret string) {
	t.Helper()
	for i := 0; i+6 <= len(secret); i++ {
		if strings.Contains(doc, secret[i:i+6]) {
			t.Errorf("the document holds %q, a fragment of the secret", secret[i:i+6])
			return
		}
	}
}

// TestExportCommitRedactBeforeCut (review 4e W2): a token placed across the
// subject's 200-rune cut and across a file name's 1 KiB span cut is redacted whole
// before either cut, so the document holds the marker and no fragment of it (the
// exNoFragment rule). A rule-4 token is used because the cut matters for it: the
// piece before the cut is too short for the rule (gh?_ needs 20 characters after
// it), so a cut made first would leave that piece in the document. Controls: a plain
// value of the token's length at the same place is cut in its middle, which shows
// that the cut does fall where the token stands, and nothing is redacted.
func TestExportCommitRedactBeforeCut(t *testing.T) {
	token := exGitHubToken()
	plain := strings.Repeat("plain", 6)[:len(token)]

	// The subject: 190 runes, then the value. Redacted first, the marker fills runes
	// 190-199 and the cut falls just after it; cut first, the cut would keep the
	// value's first 10 runes.
	pad := strings.Repeat("s", maxCommitSubjectShownRunes-11) + " "
	subjectOf := func(v string) string { return pad + v + " and the rest of the subject" }
	doc := exDoc(t, nil, exCommitLog(t, exCommitRec(t, map[string]any{"subject": subjectOf(token)}))...)
	exMustContain(t, exSection(t, doc, "Commits"), "subject `"+pad+"[redacted]...`\n")
	exNoFragment(t, doc, token)
	exMustNotContain(t, doc, "- Values redacted: none\n")
	ctl := exDoc(t, nil, exCommitLog(t, exCommitRec(t, map[string]any{"subject": subjectOf(plain)}))...)
	exMustContain(t, exSection(t, ctl, "Commits"), "subject `"+pad+plain[:10]+"...`\n")
	exMustContain(t, ctl, "- Values redacted: none\n")

	// A file name: 1010 bytes, then the value. Redacted first, the marker fills
	// bytes 1010-1019 and the 1 KiB cut keeps "/ttt" after it; cut first, the cut
	// would keep the value's first 14 bytes.
	npad := strings.Repeat("n", maxSpanBytes-15) + "/"
	nameOf := func(v string) string { return npad + v + "/" + strings.Repeat("t", 40) }
	named := exDoc(t, nil, exCommitLog(t, exCommitRec(t, map[string]any{"files": []string{nameOf(token)}}))...)
	exMustContain(t, exSection(t, named, "Commits"), "`"+npad+"[redacted]/ttt [... cut ...]`\n")
	exNoFragment(t, named, token)
	exMustNotContain(t, named, "- Values redacted: none\n")
	nctl := exDoc(t, nil, exCommitLog(t, exCommitRec(t, map[string]any{"files": []string{nameOf(plain)}}))...)
	exMustContain(t, exSection(t, nctl, "Commits"), "`"+npad+plain[:14]+" [... cut ...]`\n")
	exMustContain(t, nctl, "- Values redacted: none\n")
}

// exAllocBytes returns the heap bytes f allocates per call, averaged over runs
// calls after one warm-up call. It reads runtime.MemStats.TotalAlloc, which only
// grows, so a collection during the runs hides nothing. The figure is for the whole
// process, so it is meaningful only while no other test runs (this package has no
// parallel tests).
func exAllocBytes(runs int, f func()) uint64 {
	f()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < runs; i++ {
		f()
	}
	runtime.ReadMemStats(&after)
	return (after.TotalAlloc - before.TotalAlloc) / uint64(runs)
}

// TestExportCommitManyFiles (review 4e W1): a commit line whose files list holds
// 200,000 empty names is checked whole and kept within the cap: the scan keeps
// maxCommitFilesEach names and counts them all, the section says how many are not
// shown, and the same list with a number as its last element still refuses. What
// the scan allocates for the line does not grow with the element count: against a
// line of 1,000 names, the larger line adds fewer than 100 allocations and fewer
// than 4 bytes allocated per byte it adds. Decoding the list into one value per
// element costs an allocation and a 24-byte slice header per 3-byte element, which
// both bounds refuse.
func TestExportCommitManyFiles(t *testing.T) {
	const small, big = 1000, 200000
	logOf := func(files any) []string {
		return exCommitLog(t, exCommitRec(t, map[string]any{"files": files}))
	}
	smallLog := []byte(strings.Join(logOf(make([]string, small)), ""))
	bigLines := logOf(make([]string, big))
	bigLog := []byte(strings.Join(bigLines, ""))

	sc, err := scanBytes(bigLog, redactOptions{})
	if err != nil {
		t.Fatalf("scan of %d names: %v", big, err)
	}
	if sc.CommitCount != 1 || len(sc.Commits) != 1 {
		t.Fatalf("CommitCount %d, %d kept; want 1 and 1", sc.CommitCount, len(sc.Commits))
	}
	if c := sc.Commits[0]; c.FileCount != big || len(c.Files) != maxCommitFilesEach || c.Line != 3 {
		t.Errorf("commit at line %d: FileCount %d, %d names kept; want line 3, %d and %d", c.Line, c.FileCount, len(c.Files), big, maxCommitFilesEach)
	}
	doc := exDoc(t, nil, bigLines...)
	exMustContain(t, exSection(t, doc, "Commits"), fmt.Sprintf(" and %d more not shown\n", big-maxCommitFilesEach))

	// Every element is still checked, not only those kept.
	last := make([]any, big)
	for i := range last {
		last[i] = ""
	}
	last[big-1] = 1
	if _, err := exDocErr(t, nil, logOf(last)...); !errors.Is(err, ErrMalformedSession) || exLineErr(t, err).Line != 3 {
		t.Errorf("a number as the last of %d names gave %v, want a refusal at line 3", big, err)
	}

	scan := func(data []byte) func() {
		return func() {
			if _, err := scanBytes(data, redactOptions{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	allocsSmall, allocsBig := testing.AllocsPerRun(3, scan(smallLog)), testing.AllocsPerRun(3, scan(bigLog))
	bytesSmall, bytesBig := exAllocBytes(3, scan(smallLog)), exAllocBytes(3, scan(bigLog))
	extra := uint64(len(bigLog) - len(smallLog))
	t.Logf("allocations %v and %v; bytes %d and %d; the larger log is %d bytes longer", allocsSmall, allocsBig, bytesSmall, bytesBig, extra)
	if allocsBig-allocsSmall >= 100 {
		t.Errorf("the scan makes %v allocations for %d names and %v for %d: it allocates per element", allocsBig, big, allocsSmall, small)
	}
	if bytesBig > bytesSmall && bytesBig-bytesSmall >= 4*extra {
		t.Errorf("the scan allocates %d bytes for %d names and %d for %d, %d more for %d more bytes of line: it allocates per element", bytesBig, big, bytesSmall, small, bytesBig-bytesSmall, extra)
	}
}

// TestEachJSONString pins the walk applyCommit uses for a commit's files: which
// values are a list of strings, how many elements it counts, and that take sees
// exactly the first limit elements, as their raw bytes. White space between the
// parts and escaped quotes and backslashes inside a string are walked; a value that
// is not a list, a list holding anything but a string, a trailing comma, a list
// cut short and a take that refuses all fail.
func TestEachJSONString(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		n    int
		ok   bool
		took []string
	}{
		{`[]`, 0, true, nil},
		{`[ ]`, 0, true, nil},
		{`["a"]`, 1, true, []string{`"a"`}},
		{`["a","b\"c","\\","d"]`, 4, true, []string{`"a"`, `"b\"c"`}},
		{"[ \"a\" ,\n\t\"\" \r]", 2, true, []string{`"a"`, `""`}},
		{`["a",1]`, 1, false, []string{`"a"`}},
		{`[1]`, 0, false, nil},
		{`[null]`, 0, false, nil},
		{`[["a"]]`, 0, false, nil},
		{`["a",]`, 1, false, []string{`"a"`}},
		{`["a"`, 1, false, []string{`"a"`}},
		{`["a`, 0, false, nil},
		{`["a"]x`, 1, false, []string{`"a"`}},
		{`{"a":"b"}`, 0, false, nil},
		{`"a"`, 0, false, nil},
		{`null`, 0, false, nil},
		{``, 0, false, nil},
	} {
		var took []string
		n, ok := eachJSONString([]byte(tc.raw), 2, func(el []byte) bool {
			took = append(took, string(el))
			return true
		})
		if n != tc.n || ok != tc.ok || !equalStrings(took, tc.took) {
			t.Errorf("eachJSONString(%q) = %d, %t, took %q; want %d, %t, took %q", tc.raw, n, ok, took, tc.n, tc.ok, tc.took)
		}
	}
	if _, ok := eachJSONString([]byte(`["a","b"]`), 2, func(el []byte) bool { return string(el) != `"b"` }); ok {
		t.Error("eachJSONString passed a list whose take refused an element")
	}
}
