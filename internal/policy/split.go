package policy

import "strings"

// separators are the argv elements that end a segment when they stand alone.
// A lone newline element is a separator too (see isSeparator).
var separators = []string{"&&", "||", ";", "|"}

// operatorText lists the substrings that make an element unmatchable when they
// appear inside other text. A separator that is not a whole element cannot be
// told apart from an attempt to smuggle one past the matcher.
var operatorText = []string{"&&", "||", ";", "|", "\n"}

// isSeparator reports whether an argv element is, by itself, a segment
// separator: one of separators, or exactly a newline.
func isSeparator(elem string) bool {
	if elem == "\n" {
		return true
	}
	for _, s := range separators {
		if elem == s {
			return true
		}
	}
	return false
}

// splitArgv cuts argv into command segments at separator elements and reports
// whether the command is unmatchable. run_command executes argv with no shell,
// so the split works on whole argv elements and never parses inside one.
//
// Rules, applied in this order for each element:
//   - An element that is exactly a separator (see isSeparator) ends the
//     current segment.
//   - Any other element that contains an operator or a newline inside other
//     text makes the command unmatchable.
//   - An element that contains "$(" or a backtick, or that is exactly "eval",
//     makes the command unmatchable.
//
// After the walk, an empty segment (a leading, trailing or doubled separator,
// or an empty argv) also makes the command unmatchable.
//
// When unmatchable is true the returned segments are nil and must not be used
// for matching. Otherwise every segment is non-empty and holds no separator.
// The returned segments alias argv's backing array.
func splitArgv(argv []string) (segments [][]string, unmatchable bool) {
	start := 0
	for i, elem := range argv {
		if isSeparator(elem) {
			segments = append(segments, argv[start:i])
			start = i + 1
			continue
		}
		if containsOperatorText(elem) || strings.Contains(elem, "$(") ||
			strings.Contains(elem, "`") || elem == "eval" {
			return nil, true
		}
	}
	segments = append(segments, argv[start:])

	for _, seg := range segments {
		if len(seg) == 0 {
			return nil, true
		}
	}
	return segments, false
}

// leadsShell reports whether argv starts with a shell (see isShell) or has one
// as the element immediately after any separator element (see isSeparator). It
// walks argv itself and does not use splitArgv, so an argv that splitArgv calls
// unmatchable is still checked in full.
func leadsShell(argv []string) bool {
	for i := range argv {
		if (i == 0 || isSeparator(argv[i-1])) && isShell(argv[i:]) {
			return true
		}
	}
	return false
}

// containsOperatorText reports whether elem holds an operator or newline.
func containsOperatorText(elem string) bool {
	for _, op := range operatorText {
		if strings.Contains(elem, op) {
			return true
		}
	}
	return false
}
