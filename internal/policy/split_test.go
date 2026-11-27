package policy

import (
	"reflect"
	"strings"
	"testing"
)

// TestSplitArgv drives splitArgv directly with a table covering each rule and
// its boundary. want is nil when unmatchable is expected.
func TestSplitArgv(t *testing.T) {
	cases := []struct {
		name        string
		argv        []string
		want        [][]string
		unmatchable bool
	}{
		{name: "single segment", argv: []string{"go", "test"}, want: [][]string{{"go", "test"}}},
		{name: "and separator", argv: []string{"a", "&&", "b"}, want: [][]string{{"a"}, {"b"}}},
		{name: "or separator", argv: []string{"a", "||", "b"}, want: [][]string{{"a"}, {"b"}}},
		{name: "semicolon separator", argv: []string{"a", ";", "b"}, want: [][]string{{"a"}, {"b"}}},
		{name: "pipe separator", argv: []string{"a", "|", "b"}, want: [][]string{{"a"}, {"b"}}},
		{name: "newline element separator", argv: []string{"a", "\n", "b"}, want: [][]string{{"a"}, {"b"}}},
		{name: "three segments", argv: []string{"a", "x", "&&", "b", ";", "c"}, want: [][]string{{"a", "x"}, {"b"}, {"c"}}},
		{name: "attached semicolon", argv: []string{"a;b"}, unmatchable: true},
		{name: "trailing attached and", argv: []string{"x&&"}, unmatchable: true},
		{name: "attached pipe", argv: []string{"foo|bar"}, unmatchable: true},
		{name: "attached or", argv: []string{"a", "x||y"}, unmatchable: true},
		{name: "newline inside text", argv: []string{"a\nb"}, unmatchable: true},
		{name: "trailing newline in text", argv: []string{"a", "b\n"}, unmatchable: true},
		{name: "double newline element is not a separator", argv: []string{"a", "\n\n", "b"}, unmatchable: true},
		{name: "command substitution", argv: []string{"echo", "$(id)"}, unmatchable: true},
		{name: "dollar without paren is plain", argv: []string{"echo", "$HOME", "$"}, want: [][]string{{"echo", "$HOME", "$"}}},
		{name: "backtick", argv: []string{"echo", "`id`"}, unmatchable: true},
		{name: "lone backtick", argv: []string{"echo", "`"}, unmatchable: true},
		{name: "substitution in later segment", argv: []string{"a", "&&", "b", "$(x)"}, unmatchable: true},
		{name: "eval whole element", argv: []string{"eval", "x"}, unmatchable: true},
		{name: "eval later in segment", argv: []string{"a", "eval"}, unmatchable: true},
		{name: "evaluate is plain", argv: []string{"evaluate", "x"}, want: [][]string{{"evaluate", "x"}}},
		{name: "eval inside text is plain", argv: []string{"a", "xeval"}, want: [][]string{{"a", "xeval"}}},
		{name: "leading separator", argv: []string{"&&", "a"}, unmatchable: true},
		{name: "trailing separator", argv: []string{"a", ";"}, unmatchable: true},
		{name: "doubled separator", argv: []string{"a", "&&", "&&", "b"}, unmatchable: true},
		{name: "separator alone", argv: []string{"|"}, unmatchable: true},
		{name: "empty argv", argv: []string{}, unmatchable: true},
		{name: "nil argv", argv: nil, unmatchable: true},
		{name: "spaced and is text not a separator", argv: []string{"a", " && ", "b"}, unmatchable: true},
		{name: "and with newline in text", argv: []string{"a", "&&\n"}, unmatchable: true},
		{name: "carriage return newline element", argv: []string{"a", "\r\n", "b"}, unmatchable: true},
		{name: "plain carriage return element", argv: []string{"a", "\r"}, want: [][]string{{"a", "\r"}}},
		{name: "empty string element", argv: []string{"a", ""}, want: [][]string{{"a", ""}}},
		{name: "empty string argv0", argv: []string{"", "x"}, want: [][]string{{"", "x"}}},
		{name: "single ampersand is plain", argv: []string{"a", "&", "b"}, want: [][]string{{"a", "&", "b"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, unm := splitArgv(tc.argv)
			if unm != tc.unmatchable {
				t.Fatalf("splitArgv(%q) unmatchable = %v, want %v", tc.argv, unm, tc.unmatchable)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("splitArgv(%q) = %q, want %q", tc.argv, got, tc.want)
			}
		})
	}
}

// FuzzSplit checks splitArgv's properties on arbitrary argv built from the
// fuzzer's elements. It calls splitArgv directly. Seeds are the table's shapes,
// joined by the unit separator byte 0x1f because the fuzzer takes one string.
func FuzzSplit(f *testing.F) {
	seeds := [][]string{
		{"go", "test"},
		{"a", "&&", "b"},
		{"a", "||", "b"},
		{"a", ";", "b"},
		{"a", "|", "b"},
		{"a", "\n", "b"},
		{"a;b"},
		{"x&&"},
		{"foo|bar"},
		{"a\nb"},
		{"echo", "$(id)"},
		{"echo", "`id`"},
		{"eval", "x"},
		{"evaluate", "x"},
		{"&&", "a"},
		{"a", ";"},
		{"a", "&&", "&&", "b"},
		{""}, // one empty-string element: strings.Split never yields an empty argv
	}
	for _, s := range seeds {
		f.Add(strings.Join(s, "\x1f"))
	}
	f.Fuzz(func(t *testing.T, joined string) {
		argv := strings.Split(joined, "\x1f")
		segs, unm := splitArgv(argv)

		// Independent oracle: is any element a reason for unmatchable?
		wantUnm := false
		seps := 0
		var plain []string
		for _, e := range argv {
			if isSeparatorRef(e) {
				seps++
				continue
			}
			plain = append(plain, e)
			if strings.Contains(e, "$(") || strings.Contains(e, "`") || e == "eval" ||
				strings.ContainsAny(e, ";|\n") || strings.Contains(e, "&&") {
				wantUnm = true
			}
		}
		if wantUnm && !unm {
			t.Fatalf("argv %q has a forbidden element but unmatchable = false", argv)
		}
		// Converse: with no forbidden element and no empty segment (an empty
		// argv, or a leading, trailing or doubled separator), the argv matches.
		emptySeg := len(argv) == 0 || isSeparatorRef(argv[0]) || isSeparatorRef(argv[len(argv)-1])
		for i := 1; i < len(argv); i++ {
			if isSeparatorRef(argv[i]) && isSeparatorRef(argv[i-1]) {
				emptySeg = true
			}
		}
		if !wantUnm && !emptySeg && unm {
			t.Fatalf("argv %q has no forbidden element or empty segment but unmatchable = true", argv)
		}
		if unm {
			if segs != nil {
				t.Fatalf("unmatchable but segments = %q", segs)
			}
			return
		}

		// Matchable: no returned element is an operator token, no segment is
		// empty, and separators plus segment elements rebuild the input.
		var flat []string
		for _, seg := range segs {
			if len(seg) == 0 {
				t.Fatalf("empty segment in %q for %q", segs, argv)
			}
			for _, e := range seg {
				if isSeparatorRef(e) {
					t.Fatalf("operator token %q left in segment of %q", e, argv)
				}
			}
			flat = append(flat, seg...)
		}
		if len(segs)-1 != seps {
			t.Fatalf("%d segments but %d separators for %q", len(segs), seps, argv)
		}
		if !reflect.DeepEqual(flat, plain) {
			t.Fatalf("segments %q do not reproduce non-separator elements %q", segs, plain)
		}
		// Walk argv segment by segment: each segment's elements sit at the
		// current position, and every boundary between segments is a
		// separator element.
		pos := 0
		for i, seg := range segs {
			if pos+len(seg) > len(argv) || !reflect.DeepEqual(argv[pos:pos+len(seg)], seg) {
				t.Fatalf("segment %d %q is not at position %d of %q", i, seg, pos, argv)
			}
			pos += len(seg)
			if i < len(segs)-1 {
				if pos >= len(argv) || !isSeparatorRef(argv[pos]) {
					t.Fatalf("no separator element after segment %d of %q", i, argv)
				}
				pos++
			}
		}
		if pos != len(argv) {
			t.Fatalf("segments %q cover %d of %d elements of %q", segs, pos, len(argv), argv)
		}
	})
}

// isSeparatorRef is the fuzz oracle's own separator test, kept apart from
// isSeparator so a fault there cannot hide itself.
func isSeparatorRef(e string) bool {
	return e == "&&" || e == "||" || e == ";" || e == "|" || e == "\n"
}
