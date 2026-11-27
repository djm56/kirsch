package policy

import (
	"reflect"
	"testing"
)

// TestParseAllowAccepts drives ParseAllow on well-formed entries and checks the
// parsed shape through String, which writes the entry back in canonical form.
func TestParseAllowAccepts(t *testing.T) {
	cases := []struct {
		raw        string
		wantString string
		extendable bool
	}{
		{"make", "make", false},
		{"make build", "make build", false},
		{"make *", "make *", true},
		{"cargo test *", "cargo test *", true},
		{"  npm   run   lint  ", "npm run lint", false},
		{"grep bash", "grep bash", false}, // a shell word that is not first is an argument
		{"git log * x", "git log * x", false},
	}
	for _, tc := range cases {
		got, refused := ParseAllow([]string{tc.raw})
		if len(refused) != 0 || len(got) != 1 {
			t.Fatalf("ParseAllow(%q) = %v, refused %v; want one accepted", tc.raw, got, refused)
		}
		if got[0].String() != tc.wantString || got[0].extendable != tc.extendable {
			t.Errorf("ParseAllow(%q) = %q extendable=%v; want %q extendable=%v",
				tc.raw, got[0].String(), got[0].extendable, tc.wantString, tc.extendable)
		}
	}
}

// TestParseAllowRefuses pins each refusal and its reason, with an accepted
// entry in the same call as the positive control: the refused entries must
// vanish while the control survives, in order.
func TestParseAllowRefuses(t *testing.T) {
	cases := []struct {
		raw    string
		reason string
	}{
		{"", refuseEmpty},
		{"   ", refuseEmpty},
		{"*", refuseBareStar},
		{" * ", refuseBareStar},
		{"* *", refuseBareStar},
		{"sh", refuseShell},
		{"bash -c *", refuseShell},
		{"/usr/bin/zsh *", refuseShell},
		{"env FOO=1 *", refuseShell},
		{"xargs rm", refuseShell},
		{"nohup make", refuseShell},
		{"dash", refuseShell},
		{"make && rm", refuseUnmatchable},
		{"make ;", refuseUnmatchable},
		{"make |", refuseUnmatchable},
		{"make || x", refuseUnmatchable},
		{"make a;b", refuseUnmatchable},
		{"make $(id)", refuseUnmatchable},
		{"make `id`", refuseUnmatchable},
		{"make eval", refuseUnmatchable},
		{"eval", refuseUnmatchable},
		{"eval *", refuseUnmatchable},
	}
	in := []string{"make *"}
	for _, tc := range cases {
		in = append(in, tc.raw)
	}
	in = append(in, "ls")

	accepted, refused := ParseAllow(in)
	var acceptedStrings []string
	for _, e := range accepted {
		acceptedStrings = append(acceptedStrings, e.String())
	}
	if want := []string{"make *", "ls"}; !reflect.DeepEqual(acceptedStrings, want) {
		t.Errorf("accepted = %q, want %q (the controls around the refused entries)", acceptedStrings, want)
	}
	if len(refused) != len(cases) {
		t.Fatalf("refused %d entries, want %d: %+v", len(refused), len(cases), refused)
	}
	for i, tc := range cases {
		if refused[i].Entry != tc.raw || refused[i].Reason != tc.reason {
			t.Errorf("refused[%d] = %+v, want entry %q reason %q", i, refused[i], tc.raw, tc.reason)
		}
	}
}

// TestParseAllowNewline: a newline inside an entry is whitespace to the parser,
// so it splits words and never reaches the matcher as text.
func TestParseAllowNewline(t *testing.T) {
	got, refused := ParseAllow([]string{"make\nbuild"})
	if len(refused) != 0 || len(got) != 1 || got[0].String() != "make build" {
		t.Errorf("ParseAllow = %v, refused %v; want one entry \"make build\"", got, refused)
	}
}

// TestNewWithExtraAllow drives Policy.ForCommand with extra entries from
// ParseAllow: exact versus extendable, the built-ins still standing, and a
// refused shell entry never reaching the policy.
func TestNewWithExtraAllow(t *testing.T) {
	entries, refused := ParseAllow([]string{"make build", "cargo test *", "sh", "bash -c *"})
	if len(entries) != 2 || len(refused) != 2 {
		t.Fatalf("setup: accepted %d refused %d, want 2 and 2", len(entries), len(refused))
	}
	p := New(true, true, true, entries...)
	cases := []struct {
		name string
		argv []string
		want Decision
	}{
		{"exact entry matches", []string{"make", "build"}, DecisionAllow},
		{"exact entry does not extend", []string{"make", "build", "-j4"}, DecisionAskUser},
		{"exact entry needs all words", []string{"make"}, DecisionAskUser},
		{"extendable entry matches bare prefix", []string{"cargo", "test"}, DecisionAllow},
		{"extendable entry extends", []string{"cargo", "test", "--all"}, DecisionAllow},
		{"extendable entry stops at the prefix", []string{"cargo", "build"}, DecisionAskUser},
		{"built-in entry stands", []string{"go", "test"}, DecisionAllow},
		{"built-in stays exact", []string{"go", "test", "./..."}, DecisionAskUser},
		{"added entry in a compound", []string{"make", "build", "&&", "cargo", "test", "-q"}, DecisionAllow},
		{"added entry then unknown asks", []string{"make", "build", "&&", "rm", "x"}, DecisionAskUser},
		{"refused shell entry never matches", []string{"sh"}, DecisionAskUser},
		{"refused shell entry never matches with args", []string{"bash", "-c", "x"}, DecisionAskUser},
	}
	for _, tc := range cases {
		if got, reason := p.ForCommand(tc.argv); got != tc.want {
			t.Errorf("%s: ForCommand(%q) = %v (%s), want %v", tc.name, tc.argv, got, reason, tc.want)
		}
	}
}

// TestAllowEntryZeroValueNeverMatches: a zero AllowEntry handed to New adds an
// entry with no prefix, which matches nothing.
func TestAllowEntryZeroValueNeverMatches(t *testing.T) {
	p := New(true, true, true, AllowEntry{})
	if got, _ := p.ForCommand([]string{"anything"}); got != DecisionAskUser {
		t.Errorf("ForCommand(anything) = %v, want ask", got)
	}
	if got, _ := p.ForCommand([]string{"ls"}); got != DecisionAllow {
		t.Errorf("control: ForCommand(ls) = %v, want allow", got)
	}
}
