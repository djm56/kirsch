package policy

import (
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/text/cases"
)

// refShapeMatch is an independent oracle for "does argv match pattern by shape".
// It shares no code with matchesShape, matchesGlob or isGlobWord: it names the
// glob characters itself and decides word by word, with the length rule applied
// last, in a different order from the code under test. A pattern word that holds
// any of `*?[\` is matched by path.Match, an error counting as no match; any
// other word by equality. An extendable pattern takes any further words; a fixed
// one needs exactly as many. An empty pattern matches nothing.
func refShapeMatch(pattern []string, extendable bool, argv []string) bool {
	if len(pattern) == 0 {
		return false
	}
	lengthOK := len(argv) == len(pattern) || (extendable && len(argv) > len(pattern))
	for i, w := range pattern {
		if i >= len(argv) {
			return false
		}
		if strings.ContainsAny(w, `*?[\`) {
			if ok, err := path.Match(w, argv[i]); err != nil || !ok {
				return false
			}
		} else if w != argv[i] {
			return false
		}
	}
	return lengthOK
}

// TestMatchesShapeAgreesWithOracle: the deny path's matcher (matchesShape) and
// the allow path's matcher (matchesGlob) each give the yes or no that an
// independent oracle (refShapeMatch) gives, so splitting them changed no result.
// matchesGlob calls matchesShape, so comparing the two with each other would
// agree by construction; the oracle is what makes the test able to fail.
func TestMatchesShapeAgreesWithOracle(t *testing.T) {
	// The rows with a backslash and with an empty word are the edge of path.Match's
	// escaping and of the shape walk; both matchers must agree on them too.
	argvs := [][]string{
		{},
		{"push"},
		{"push", "o", "m"},
		{"push", "--force-x"},
		{"R.md"},
		{"a", "b", "c"},
		{"a", "b", "c", "d"},
		{"x"},
		{""},
		{"push", ""},
		{"", "o"},
		{"a*"},
		{"a", "*"},
		{`a\*`},
		{`\x`},
		{`a\b`},
		{"push", `\*`},
		{"push", "*"},
	}
	for _, pattern := range [][]string{{"push", "*"}, {"push", "--force*"}, {"*.md"}, {"a", "?", "c"}, {"x"}, {"["}, {}, {`a\*`}, {`\x`}, {`a\\b`}, {"push", `\*`}} {
		for _, extendable := range []bool{true, false} {
			for _, argv := range argvs {
				want := refShapeMatch(pattern, extendable, argv)
				if got := matchesShape(pattern, extendable, argv); got != want {
					t.Errorf("matchesShape(%q, %v, %q) = %v, oracle says %v", pattern, extendable, argv, got, want)
				}
				if got, _ := matchesGlob(pattern, extendable, argv); got != want {
					t.Errorf("matchesGlob(%q, %v, %q) = %v, oracle says %v", pattern, extendable, argv, got, want)
				}
			}
		}
	}
}

// TestDenyMatchCostDoesNotGrowWithArgv pins that a deny match does not copy the
// words a trailing "*" covers. The argv is unsplittable (a "$(" word), so denied
// scans it from every element. Two shapes are run:
//
//   - "match first": the matching entry sits first, ahead of a very long run, so
//     one start is tried and a copy of the covered words would show once per call.
//   - "name matches everywhere, no hit": every word of the run is "git", so every
//     start passes the command-name test and goes on to the later words, which
//     fail. This is where a copy of the rest of the run per start would show. A
//     hit placed last cannot do this: the scan stops at the hit, so only that one
//     start could ever copy anything.
//
// Bytes allocated are counted rather than time, so the check is not flaky:
// copying the tail even once per call would allocate megabytes here.
func TestDenyMatchCostDoesNotGrowWithArgv(t *testing.T) {
	const n = 200000
	filler := make([]string, n)
	for i := range filler {
		filler[i] = "x"
	}
	gits := make([]string, n)
	for i := range gits {
		gits[i] = "git"
	}
	first := append(append([]string{"git", "push"}, filler...), "$(id)")
	allNames := append(gits, "$(id)")
	p := newTestPolicy(t, nil, []string{"git push *", "git push --force*", "rm -rf *", "sudo *", "curl *"})

	for _, tc := range []struct {
		name    string
		argv    []string
		wantHit bool
	}{{"match first", first, true}, {"name matches everywhere, no hit", allNames, false}} {
		name, argv := tc.name, tc.argv
		if _, hit := p.denied(argv); hit != tc.wantHit {
			t.Fatalf("%s: deny hit = %v, want %v; the test no longer exercises the path it was written for", name, hit, tc.wantHit)
		}
		const runs = 20
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for range runs {
			p.denied(argv)
		}
		runtime.ReadMemStats(&after)
		got := after.TotalAlloc - before.TotalAlloc
		if name == "match first" {
			// One start position is tried. One copy of the tail is n * 16 bytes (3.2
			// MB), so any per-call copy shows as tens of MB over the runs. The bound
			// is far above allocator noise.
			if got > 1<<20 {
				t.Errorf("%s: %d bytes allocated over %d calls on an argv of %d words; a deny match must not copy the covered words", name, got, runs, len(argv))
			}
			continue
		}
		// Every word is tried as a start, and folding the command name allocates a
		// little each time, so the cost is linear in the words. A per-word budget
		// well above that still fails a copy of the rest of the run per position,
		// which would be n * 16 bytes per word.
		if perWord := got / runs / uint64(len(argv)); perWord > 512 {
			t.Errorf("%s: %d bytes per word per call; a deny match must cost in proportion to the entry, not the rest of the argv", name, perWord)
		}
	}
}

// fakePathCheck stands in for the workspace check the app injects. A word
// passes when, read as a relative path, it stays inside the root and no segment
// is a denied name. Absolute words, "~" words and anything that climbs out fail.
// A relative word is read against cwd, as the real check does.
func fakePathCheck(cwd, word string) bool {
	if word == "" {
		return true
	}
	if strings.HasPrefix(word, "/") || strings.HasPrefix(word, "~") {
		return false
	}
	clean := path.Clean(path.Join(cwd, word))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return false
	}
	base := path.Base(clean)
	for _, pat := range []string{".env", ".env.*", "*.pem", "*.key", "id_rsa"} {
		if ok, _ := path.Match(pat, base); ok {
			return false
		}
	}
	return true
}

// newTestPolicy builds a policy from allow and deny entry text, with the fake
// path check, grants and command approval on. It fails the test on a refused
// entry.
func newTestPolicy(t *testing.T, allow, deny []string) *Policy {
	t.Helper()
	a, refusedA := ParseAllow(allow)
	d, refusedD := ParseDeny(deny)
	if len(refusedA) != 0 || len(refusedD) != 0 {
		t.Fatalf("setup: refused allow %+v deny %+v", refusedA, refusedD)
	}
	return New(true, true, true, a...).WithDeny(d...).WithPathCheck(fakePathCheck)
}

// TestParseAllowGlobsAccepted: wildcard words are kept as written.
func TestParseAllowGlobsAccepted(t *testing.T) {
	for _, raw := range []string{"cat *.md", "git log ?", "ls [ab]*", "go * build", "cat *.md *", "echo \\*"} {
		got, refused := ParseAllow([]string{raw})
		if len(refused) != 0 || len(got) != 1 || got[0].String() != raw {
			t.Errorf("ParseAllow(%q) = %v refused %v; want it accepted unchanged", raw, got, refused)
		}
	}
}

// TestParseAllowRefusesWildcardShapes: a wildcard in the first word, and a
// malformed pattern in any word, are refused with a reason, never accepted.
func TestParseAllowRefusesWildcardShapes(t *testing.T) {
	cases := []struct {
		raw        string
		reason     string // exact, or a prefix when prefix is true
		prefixOnly bool
	}{
		{"*  build", refuseFirstGlob, false},
		{"* build *", refuseFirstGlob, false},
		{"?at x", refuseFirstGlob, false},
		{"[c]at x", refuseFirstGlob, false},
		{"ca* x", refuseFirstGlob, false},
		{"*", refuseBareStar, false},
		{"bash *", refuseShell, false},
		{"cat [", "the word \"[\" is not a valid pattern", true},
		{"cat [a", "the word \"[a\" is not a valid pattern", true},
		{"cat a[", "the word \"a[\" is not a valid pattern", true},
		{"cat [a-b-c]", "the word \"[a-b-c]\" is not a valid pattern", true},
		{"cat x\\", "is not a valid pattern", true},
		{"cat *.md [", "the word \"[\" is not a valid pattern", true},
	}
	for _, tc := range cases {
		accepted, refused := ParseAllow([]string{"make *", tc.raw, "ls"})
		if len(accepted) != 2 || accepted[0].String() != "make *" || accepted[1].String() != "ls" {
			t.Errorf("%q: accepted = %v, want the two control entries", tc.raw, accepted)
		}
		if len(refused) != 1 || refused[0].Entry != tc.raw {
			t.Errorf("%q: refused = %+v, want it refused", tc.raw, refused)
			continue
		}
		got := refused[0].Reason
		if (tc.prefixOnly && !strings.HasPrefix(got, tc.reason) && !strings.Contains(got, tc.reason)) || (!tc.prefixOnly && got != tc.reason) {
			t.Errorf("%q: reason = %q, want %q", tc.raw, got, tc.reason)
		}
	}
}

// TestAllowGlobMatching pins what a glob word matches: exactly one element,
// never across "/".
func TestAllowGlobMatching(t *testing.T) {
	p := newTestPolicy(t, []string{"cat *.md", "git log ?", "ls [ab]*", "go * build", "show *.md *"}, nil)
	cases := []struct {
		name string
		argv []string
		want Decision
	}{
		{"star word matches one element", []string{"cat", "README.md"}, DecisionAllow},
		{"star word does not match another extension", []string{"cat", "README.txt"}, DecisionAskUser},
		{"star never crosses a slash", []string{"cat", "docs/a.md"}, DecisionAskUser},
		{"star never spans two elements", []string{"cat", "a.md", "b.md"}, DecisionAskUser},
		{"star word needs an element", []string{"cat"}, DecisionAskUser},
		{"star may match a space inside one element", []string{"cat", "my notes.md"}, DecisionAllow},
		{"question mark matches one character", []string{"git", "log", "x"}, DecisionAllow},
		{"question mark does not match two", []string{"git", "log", "xy"}, DecisionAskUser},
		{"question mark does not match none", []string{"git", "log", ""}, DecisionAskUser},
		{"class matches", []string{"ls", "a1"}, DecisionAllow},
		{"class excludes", []string{"ls", "c1"}, DecisionAskUser},
		{"middle star word", []string{"go", "x", "build"}, DecisionAllow},
		{"middle star word is one element", []string{"go", "x", "y", "build"}, DecisionAskUser},
		{"glob then trailing star", []string{"show", "a.md", "x", "y"}, DecisionAllow},
		{"glob then trailing star, bare", []string{"show", "a.md"}, DecisionAllow},
		{"glob then trailing star, glob fails", []string{"show", "a.txt", "x"}, DecisionAskUser},
	}
	for _, tc := range cases {
		if got, reason := p.ForCommand(tc.argv); got != tc.want {
			t.Errorf("%s: ForCommand(%q) = %v (%s), want %v", tc.name, tc.argv, got, reason, tc.want)
		}
	}
}

// TestAcceptanceCatMd is the milestone 6 acceptance test: `cat *.md` runs
// README.md silently and asks for .env.md, which the denylist covers.
func TestAcceptanceCatMd(t *testing.T) {
	p := newTestPolicy(t, []string{"cat *.md"}, nil)
	if got, reason := p.ForCommand([]string{"cat", "README.md"}); got != DecisionAllow {
		t.Errorf("cat README.md = %v (%s), want allow", got, reason)
	}
	if got, reason := p.ForCommand([]string{"cat", ".env.md"}); got != DecisionAskUser {
		t.Errorf("cat .env.md = %v (%s), want ask", got, reason)
	}
}

// TestPathCheck covers the words a wildcard covers: a glob word and every word a
// trailing star takes.
func TestPathCheck(t *testing.T) {
	p := newTestPolicy(t, []string{"make *", "cat *.txt"}, nil)
	cases := []struct {
		name string
		argv []string
		want Decision
	}{
		{"plain words", []string{"make", "build", "-j4"}, DecisionAllow},
		{"path inside the workspace", []string{"make", "./sub/x"}, DecisionAllow},
		{"dot dot staying inside", []string{"make", "a/../b"}, DecisionAllow},
		{"climbing out", []string{"make", "../x"}, DecisionAskUser},
		{"climbing out through a folder", []string{"make", "a/../../x"}, DecisionAskUser},
		{"absolute path", []string{"make", "/etc/passwd"}, DecisionAskUser},
		{"home path", []string{"make", "~/x"}, DecisionAskUser},
		{"bare tilde", []string{"make", "~"}, DecisionAskUser},
		{"denylisted file", []string{"make", ".env"}, DecisionAskUser},
		{"denylisted file in a folder", []string{"make", "sub/server.key"}, DecisionAskUser},
		{"denylisted name that does not look like a path", []string{"make", "id_rsa"}, DecisionAskUser},
		{"one bad word among good ones", []string{"make", "build", "../x", "test"}, DecisionAskUser},
		{"glob word outside", []string{"cat", "../a.txt"}, DecisionAskUser},
		{"glob word inside", []string{"cat", "sub/a.txt"}, DecisionAskUser},
		{"glob word plain", []string{"cat", "a.txt"}, DecisionAllow},
	}
	for _, tc := range cases {
		if got, reason := p.ForCommand(tc.argv); got != tc.want {
			t.Errorf("%s: ForCommand(%q) = %v (%s), want %v", tc.name, tc.argv, got, reason, tc.want)
		}
	}
}

// TestLiteralWordsNeedNoPathCheck: the user wrote that exact word, so a literal
// entry matches it whatever it names.
func TestLiteralWordsNeedNoPathCheck(t *testing.T) {
	p := newTestPolicy(t, []string{"cat /etc/hostname", "cat ../notes.txt", "stat ~"}, nil)
	for _, argv := range [][]string{{"cat", "/etc/hostname"}, {"cat", "../notes.txt"}, {"stat", "~"}} {
		if got, reason := p.ForCommand(argv); got != DecisionAllow {
			t.Errorf("ForCommand(%q) = %v (%s), want allow", argv, got, reason)
		}
	}
}

// TestNoPathCheckSet: without an injected check a path-like word covered by a
// wildcard never matches, and a plain word does.
func TestNoPathCheckSet(t *testing.T) {
	a, _ := ParseAllow([]string{"make *"})
	p := New(true, true, true, a...)
	if got, reason := p.ForCommand([]string{"make", "build"}); got != DecisionAllow {
		t.Errorf("plain word = %v (%s), want allow", got, reason)
	}
	for _, w := range []string{"./x", "a/b", ".hidden", "~/x", "/abs"} {
		if got, reason := p.ForCommand([]string{"make", w}); got != DecisionAskUser {
			t.Errorf("make %s = %v (%s), want ask", w, got, reason)
		}
	}
}

// TestBuiltinEntriesUnchanged: the built-in entries are literal and behave as
// before, with and without a path check.
func TestBuiltinEntriesUnchanged(t *testing.T) {
	for _, p := range []*Policy{New(true, true, true), New(true, true, true).WithPathCheck(fakePathCheck)} {
		for _, argv := range [][]string{{"go", "build"}, {"go", "test"}, {"git", "log"}, {"ls"}} {
			if got, reason := p.ForCommand(argv); got != DecisionAllow {
				t.Errorf("ForCommand(%q) = %v (%s), want allow", argv, got, reason)
			}
		}
		for _, argv := range [][]string{{"go", "build", "./..."}, {"ls", "-la"}, {"git", "log", "-n"}, {"go", "test", "../x"}} {
			if got, reason := p.ForCommand(argv); got != DecisionAskUser {
				t.Errorf("ForCommand(%q) = %v (%s), want ask (exact entries)", argv, got, reason)
			}
		}
	}
}

// TestSessionGrantsStayLiteral: a grant recorded from an argv that holds a
// wildcard character matches only that text, never as a glob.
func TestSessionGrantsStayLiteral(t *testing.T) {
	for _, tc := range []struct {
		grant      []string
		matches    []string
		nonMatches []string
	}{
		{[]string{"cat", "*.md"}, []string{"cat", "*.md"}, []string{"cat", "a.md"}},
		{[]string{"ls", "a?"}, []string{"ls", "a?"}, []string{"ls", "ab"}},
		{[]string{"ls", "[ab]"}, []string{"ls", "[ab]"}, []string{"ls", "a"}},
		{[]string{"ls", "[bad"}, []string{"ls", "[bad"}, []string{"ls", "bad"}},
		{[]string{"ls", "x\\y"}, []string{"ls", "x\\y"}, []string{"ls", "xy"}},
	} {
		p := newTestPolicy(t, nil, nil)
		if err := p.Grant(OperationCommand, tc.grant); err != nil {
			t.Fatalf("Grant(%q) = %v", tc.grant, err)
		}
		// Grants extend, so the literal argv with more words also matches.
		if got, reason := p.ForCommand(append(append([]string{}, tc.matches...), "more")); got != DecisionAllow {
			t.Errorf("grant %q: ForCommand(%q + more) = %v (%s), want allow", tc.grant, tc.matches, got, reason)
		}
		if got, reason := p.ForCommand(tc.matches); got != DecisionAllow {
			t.Errorf("grant %q: ForCommand(%q) = %v (%s), want allow", tc.grant, tc.matches, got, reason)
		}
		if got, reason := p.ForCommand(tc.nonMatches); got != DecisionAskUser {
			t.Errorf("grant %q: ForCommand(%q) = %v (%s), want ask: a grant is never a glob", tc.grant, tc.nonMatches, got, reason)
		}
	}
}

// TestParseDeny pins what a deny entry accepts and refuses.
func TestParseDeny(t *testing.T) {
	accepted, refused := ParseDeny([]string{
		"git push *", "sudo *", "Git Push", "/usr/bin/git push --force*", "env *", "rm -rf ?", // accepted
		"", "   ", "*", "* *", "* push", "g*t push *", "git [", "git push a;b", "eval *", // refused
	})
	var got []string
	for _, e := range accepted {
		got = append(got, e.String())
	}
	want := []string{"git push *", "sudo *", "Git Push", "/usr/bin/git push --force*", "env *", "rm -rf ?"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("accepted = %q, want %q", got, want)
	}
	wantReasons := []string{refuseEmpty, refuseEmpty, refuseBareStarDen, refuseBareStarDen, refuseFirstGlob, refuseFirstGlob}
	if len(refused) != 9 {
		t.Fatalf("refused %d, want 9: %+v", len(refused), refused)
	}
	for i, r := range wantReasons {
		if refused[i].Reason != r {
			t.Errorf("refused[%d] = %+v, want reason %q", i, refused[i], r)
		}
	}
	if !strings.Contains(refused[6].Reason, "not a valid pattern") {
		t.Errorf("refused[6] = %+v, want a malformed-pattern reason", refused[6])
	}
	if refused[7].Reason != refuseUnmatchable || refused[8].Reason != refuseUnmatchable {
		t.Errorf("refused[7:] = %+v, want unmatchable", refused[7:])
	}
}

// TestDenyBeatsEverything: a deny match refuses first, whatever the settings,
// the allowlist, a grant or a shell.
func TestDenyBeatsEverything(t *testing.T) {
	allow := []string{"git push *", "sudo ls"}
	deny := []string{"git push *", "sudo *", "rm -rf *"}
	a, _ := ParseAllow(allow[:1]) // sudo is refused from allow
	d, _ := ParseDeny(deny)
	if len(a) != 1 || len(d) != 3 {
		t.Fatalf("setup: %d allow, %d deny", len(a), len(d))
	}

	for _, approval := range []bool{true, false} {
		p := New(true, true, approval, a...).WithDeny(d...).WithPathCheck(fakePathCheck)
		if err := p.Grant(OperationCommand, []string{"rm", "-rf"}); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			argv []string
			want string
		}{
			{"allow entry does not beat deny", []string{"git", "push", "origin", "main"}, "git push *"},
			{"bare prefix", []string{"git", "push"}, "git push *"},
			{"grant does not beat deny", []string{"rm", "-rf", "x"}, "rm -rf *"},
			{"runner first word, before the shell check", []string{"sudo", "ls"}, "sudo *"},
			{"later segment", []string{"ls", "&&", "git", "push", "origin"}, "git push *"},
			{"after a semicolon", []string{"git", "pull", ";", "git", "push"}, "git push *"},
			{"after a pipe", []string{"echo", "x", "|", "sudo", "tee", "f"}, "sudo *"},
			{"after a newline element", []string{"ls", "\n", "git", "push"}, "git push *"},
		} {
			got, reason := p.ForCommand(tc.argv)
			if got != DecisionDeny || !strings.Contains(reason, `"`+tc.want+`"`) {
				t.Errorf("approval=%v %s: ForCommand(%q) = %v (%s), want deny naming %q", approval, tc.name, tc.argv, got, reason, tc.want)
			}
		}
		// Controls: the same policy still allows what no deny entry matches.
		if got, reason := p.ForCommand([]string{"git", "pull"}); got == DecisionDeny {
			t.Errorf("approval=%v: git pull denied (%s)", approval, reason)
		}
	}
}

// TestDenyWithoutAllowlist: deny holds under NewWithoutAllowlist too.
func TestDenyWithoutAllowlist(t *testing.T) {
	d, _ := ParseDeny([]string{"curl *"})
	p := NewWithoutAllowlist(true, true, true).WithDeny(d...)
	if got, _ := p.ForCommand([]string{"curl", "x"}); got != DecisionDeny {
		t.Errorf("curl x = %v, want deny", got)
	}
	if got, _ := p.ForCommand([]string{"ls"}); got != DecisionAskUser {
		t.Errorf("control: ls = %v, want ask", got)
	}
}

// TestDenyFirstWord: the first word is matched by base name, case folded.
func TestDenyFirstWord(t *testing.T) {
	cases := []struct {
		entry string
		argv  []string
		want  bool
	}{
		{"git push *", []string{"git", "push", "x"}, true},
		{"Git push *", []string{"git", "push", "x"}, true},
		{"git push *", []string{"GIT", "push", "x"}, true},
		{"git push *", []string{"/usr/bin/git", "push", "x"}, true},
		{"/usr/bin/git push *", []string{"git", "push", "x"}, true},
		{"/usr/bin/GIT push *", []string{"./bin/git", "push"}, true},
		{"git push *", []string{"gitx", "push"}, false},
		{"git push *", []string{"git", "PUSH"}, false}, // later words are case-sensitive
		{"git push *", []string{"git"}, false},
		{"git push", []string{"git", "push"}, true},
		{"git push", []string{"git", "push", "x"}, false},
		{"rm", []string{"rm"}, true},
		{"rm", []string{"rm", "x"}, false},
		{"rm *", []string{"rm"}, true},
		{"rm *", []string{"rm", "-rf", "/"}, true},
		{"git push --force*", []string{"git", "push", "--force-with-lease"}, true},
		{"git push --force*", []string{"git", "push", "--force-with-lease", "origin"}, false}, // not extendable
		{"git push --force* *", []string{"git", "push", "--force-with-lease", "origin"}, true},
		{"git push --force* *", []string{"git", "push", "origin"}, false},
		{"git push ? *", []string{"git", "push", "x", "y"}, true},
		{"git push ? *", []string{"git", "push", "xy", "y"}, false},
		{"git push *", []string{"git", "push"}, true},
	}
	for _, tc := range cases {
		d, refused := ParseDeny([]string{tc.entry})
		if len(refused) != 0 {
			t.Fatalf("ParseDeny(%q) refused: %+v", tc.entry, refused)
		}
		p := NewWithoutAllowlist(true, true, true).WithDeny(d...)
		got, reason := p.ForCommand(tc.argv)
		if (got == DecisionDeny) != tc.want {
			t.Errorf("deny %q vs %q: decision %v (%s), want denied=%v", tc.entry, tc.argv, got, reason, tc.want)
		}
	}
}

// TestDenyKnownLimitOptionForms pins the documented limit: option words that sit
// where the entry expects a subcommand are not caught, so the command asks. If
// this test ever fails the docs are wrong, so change both together.
func TestDenyKnownLimitOptionForms(t *testing.T) {
	d, _ := ParseDeny([]string{"git push *"})
	p := NewWithoutAllowlist(true, true, true).WithDeny(d...)
	for _, argv := range [][]string{
		{"git", "-C", ".", "push", "origin"},
		{"git", "-c", "x=y", "push"},
		{"env", "git", "push"},
	} {
		got, reason := p.ForCommand(argv)
		if got == DecisionDeny {
			t.Errorf("ForCommand(%q) = deny (%s); the known limit says option forms are not caught", argv, reason)
		}
		if got != DecisionAskUser {
			t.Errorf("ForCommand(%q) = %v, want ask (it must never run silently)", argv, got)
		}
	}
}

// TestDenyUnmatchable: a command the splitter cannot split is scanned from every
// element, so a deny entry still sees it, and an undenied one is decided as before.
func TestDenyUnmatchable(t *testing.T) {
	d, _ := ParseDeny([]string{"git push *", "rm *"})
	for _, approval := range []bool{true, false} {
		p := New(true, true, approval).WithDeny(d...)
		for _, tc := range []struct {
			name string
			argv []string
			deny bool
		}{
			{"operator inside a word of the denied segment", []string{"git", "push", "a|b"}, true},
			{"operator text in the first word's segment", []string{"git", "push", "x;y"}, true},
			{"command substitution in an argument", []string{"git", "push", "$(id)"}, true},
			{"backtick in an argument", []string{"git", "push", "`id`"}, true},
			{"eval before the denied segment", []string{"eval", "x", "&&", "git", "push"}, true},
			{"denied segment after an unmatchable word", []string{"echo", "a;b", "&&", "rm", "-rf", "x"}, true},
			{"denied command named inside an unmatchable one", []string{"echo", "a|b", "git", "push", "x"}, true},
			{"empty segment", []string{"git", "push", "&&"}, true},
			{"leading separator", []string{"&&", "rm", "x"}, true},
			{"doubled separator", []string{"ls", "&&", "&&", "rm", "x"}, true},
			{"unmatchable, nothing denied", []string{"echo", "$(id)"}, false},
			{"unmatchable, nothing denied, eval", []string{"eval", "ls"}, false},
			{"empty argv", nil, false},
		} {
			got, reason := p.ForCommand(tc.argv)
			if tc.deny {
				if got != DecisionDeny {
					t.Errorf("approval=%v %s: ForCommand(%q) = %v (%s), want deny", approval, tc.name, tc.argv, got, reason)
				}
				continue
			}
			// Not denied: the decision is the one it had before deny existed. With
			// approval required an unmatchable command asks; with it off it is allowed.
			want := DecisionAskUser
			if !approval {
				want = DecisionAllow
			}
			if got != want {
				t.Errorf("approval=%v %s: ForCommand(%q) = %v (%s), want %v", approval, tc.name, tc.argv, got, reason, want)
			}
		}
	}
}

// TestSubstitutionAndEvalStillAsk: nothing in the wildcard or path rules lets
// `$(`, a backtick or eval through an allow entry.
func TestSubstitutionAndEvalStillAsk(t *testing.T) {
	p := newTestPolicy(t, []string{"make *", "cat *.md", "echo *"}, nil)
	for _, argv := range [][]string{
		{"make", "$(id)"},
		{"make", "`id`"},
		{"make", "a$(id)"},
		{"cat", "$(id).md"},
		{"cat", "`id`.md"},
		{"echo", "eval"},
		{"make", "eval"},
		{"eval", "make"},
		{"make", "a;b"},
		{"cat", "a|b.md"},
		{"make", "x", "&&", "make", "$(id)"},
	} {
		if got, reason := p.ForCommand(argv); got != DecisionAskUser {
			t.Errorf("ForCommand(%q) = %v (%s), want ask", argv, got, reason)
		}
	}
}

// refDenyMatch is an independent reference for "does a deny entry hit argv". It
// shares no code with denied, matchesKey or splitArgv, so a bug in them shows as
// a disagreement. It follows the written rules: argv is cut at whole-element
// separators; an element that holds operator text, "$(", a backtick or is "eval",
// or an empty segment, makes the argv unmatchable, and then every non-separator
// element starts a run that ends at the next separator; otherwise only each
// segment's first element does. A run hits when its first word has the entry's
// command name by base name after case folding, and the later words match one
// to one, by path.Match for a glob word and by equality for the rest, with a
// trailing "*" taking any further words. The caller passes an entry ParseDeny
// accepted.
func refDenyMatch(entry string, argv []string) bool {
	words := strings.Fields(entry)
	extend := false
	if len(words) > 1 && words[len(words)-1] == "*" {
		extend = true
		words = words[:len(words)-1]
	}
	isSep := func(s string) bool { return s == "&&" || s == "||" || s == ";" || s == "|" || s == "\n" }

	unmatchable := len(argv) == 0 || isSep(argv[0]) || isSep(argv[len(argv)-1])
	for i, e := range argv {
		if i > 0 && isSep(e) && isSep(argv[i-1]) {
			unmatchable = true
		}
		if isSep(e) {
			continue
		}
		for _, op := range []string{"&&", "||", ";", "|", "\n", "$(", "`"} {
			if strings.Contains(e, op) {
				unmatchable = true
			}
		}
		if e == "eval" {
			unmatchable = true
		}
	}

	name := cases.Fold().String(filepath.Base(words[0]))
	runHits := func(run []string) bool {
		if cases.Fold().String(filepath.Base(run[0])) != name {
			return false
		}
		want, got := words[1:], run[1:]
		if len(got) < len(want) || (!extend && len(got) != len(want)) {
			return false
		}
		for i, w := range want {
			if strings.ContainsAny(w, "*?[\\") {
				if ok, err := path.Match(w, got[i]); err != nil || !ok {
					return false
				}
			} else if w != got[i] {
				return false
			}
		}
		return true
	}
	for i := range argv {
		if isSep(argv[i]) || (!unmatchable && i > 0 && !isSep(argv[i-1])) {
			continue
		}
		end := i
		for end < len(argv) && !isSep(argv[end]) {
			end++
		}
		if runHits(argv[i:end]) {
			return true
		}
	}
	return false
}

// FuzzForCommandDeny fuzzes the matcher with an arbitrary entry and argv. It
// checks that nothing panics, that a command a deny entry names literally is
// denied and never allowed, and that ForCommand denies exactly when the
// independent reference (refDenyMatch) says a deny entry hits. The seed corpus
// is in code on purpose, so the repository holds no corpus files up front. When
// the fuzzer finds a failure it does write the input to
// internal/policy/testdata/fuzz/FuzzForCommandDeny/ so the run can be repeated;
// commit that file with the fix.
func FuzzForCommandDeny(f *testing.F) {
	seeds := []struct{ entry, argv string }{
		{"git push *", "git\x00push\x00origin\x00main"},
		{"git push *", "/usr/bin/git\x00push"},
		{"Git Push", "git\x00Push"},
		{"sudo *", "sudo\x00ls"},
		{"rm -rf ?", "rm\x00-rf\x00x"},
		{"git push --force*", "git\x00push\x00--force-with-lease"},
		{"git push *", "git\x00-C\x00.\x00push"},
		{"git push *", "ls\x00&&\x00git\x00push"},
		{"git push *", "echo\x00a|b\x00git\x00push"},
		{"git push *", "git\x00push\x00$(id)"},
		{"cat *.md", "cat\x00README.md"},
		{"cat [", "cat\x00["},
		{"cat \\", "cat\x00x"},
		{"* x", "x"},
		{"", ""},
	}
	for _, s := range seeds {
		f.Add(s.entry, s.argv)
	}
	f.Fuzz(func(t *testing.T, entry, argvText string) {
		argv := strings.Split(argvText, "\x00")
		deny, _ := ParseDeny([]string{entry})
		allow, _ := ParseAllow([]string{entry, "echo *", "cat *.md"})
		p := New(true, true, true, allow...).WithDeny(deny...).WithPathCheck(fakePathCheck)
		_ = p.Grant(OperationCommand, argv) // may be refused; must not panic
		off := New(true, true, false).WithDeny(deny...)

		for _, pol := range []*Policy{p, off} {
			got, _ := pol.ForCommand(argv)
			// The reference is built from the entry text, not from denied, so it
			// can disagree with ForCommand. It applies only when the entry parsed.
			if len(deny) == 1 {
				if want := refDenyMatch(entry, argv); want != (got == DecisionDeny) {
					t.Fatalf("entry %q argv %q: ForCommand = %v, reference says deny=%v", entry, argv, got, want)
				}
			} else if got == DecisionDeny {
				t.Fatalf("no deny entry parsed from %q but ForCommand denied %q", entry, argv)
			}
		}

		// A command that spells the entry out, with literal words only, is denied.
		if len(deny) == 1 {
			words := strings.Fields(entry)
			if deny[0].extendable {
				words = words[:len(words)-1]
			}
			literal := true
			for _, w := range words {
				if isGlobWord(w) {
					literal = false
				}
			}
			if literal {
				cmd := append(append([]string{}, words...), "extra")
				if !deny[0].extendable {
					cmd = words
				}
				if got, _ := p.ForCommand(cmd); got != DecisionDeny {
					t.Fatalf("entry %q spelled as %q = %v, want deny", entry, cmd, got)
				}
			}
		}
	})
}
