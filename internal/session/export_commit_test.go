package session

// Tests of the Commits section of the session export (m8-d10 design 6.1, test 28,
// step 5e): the shape check of the m8-d9 commit line, the section's text and caps,
// and the redaction of a subject and a file name the real Store wrote. Secrets are
// built in code from fragments, never written as one literal.

import (
	"errors"
	"fmt"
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
// 200 runes after it is redacted. Controls: exactly at each cap, no marker.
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

	// The subject: cut to 200 runes, after the redaction.
	subj := exDoc(t, nil, exCommitLog(t, exCommitRec(t, map[string]any{"subject": strings.Repeat("\u00e9", 250)}))...)
	exMustContain(t, subj, "subject `"+strings.Repeat("\u00e9", maxCommitSubjectShownRunes)+"...`")
	exMustNotContain(t, subj, strings.Repeat("\u00e9", maxCommitSubjectShownRunes+1))
	exactly := exDoc(t, nil, exCommitLog(t, exCommitRec(t, map[string]any{"subject": strings.Repeat("\u00e9", maxCommitSubjectShownRunes)}))...)
	exMustContain(t, exactly, "subject `"+strings.Repeat("\u00e9", maxCommitSubjectShownRunes)+"`")
}

// TestExportCommitFromStoreIsRedacted (review 6 W1): a commit line written by the
// real Store.RecordCommit after a git_commit call goes through the export; it is in
// ## Commits and not among the unknown record types, and a secret-shaped subject
// and file name are redacted, whole, before the subject's cut. Control: the same
// commit with plain text shows its subject and name unchanged and redacts nothing.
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
