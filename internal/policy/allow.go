package policy

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// allowWildcard is the trailing word that makes an allow or deny entry
// extendable.
const allowWildcard = "*"

// globChars are the characters that make a pattern word a glob, as path.Match
// reads them: `*`, `?`, a `[...]` class and the backslash escape. A word with
// none of them is literal and matches only an argv element equal to it.
const globChars = "*?[\\"

// Reasons an allow or deny entry is refused. They are the text of
// AllowRefusal.Reason.
const (
	refuseEmpty       = "entry is empty"
	refuseBareStar    = "a bare \"*\" would allow every command"
	refuseBareStarDen = "a bare \"*\" would deny every command"
	refuseShell       = "a shell or runner cannot be allowlisted"
	refuseUnmatchable = "the entry contains a separator, operator, \"$(\", a backtick or \"eval\" and could never match"
	refuseFirstGlob   = "the first word must be a literal command name; a wildcard (*, ?, [ or a backslash) is not allowed there"
)

// AllowEntry is one parsed `[policy] allow` entry: an argv prefix and whether
// it extends. The fields are unexported so that only ParseAllow makes one, and
// ParseAllow refuses every shape the matcher must never see.
type AllowEntry struct {
	prefix     []string
	extendable bool
}

// String returns the entry as ParseAllow would read it back: the prefix words
// joined by single spaces, followed by " *" when the entry is extendable.
func (e AllowEntry) String() string {
	return entryString(e.prefix, e.extendable)
}

// entryString is the canonical text of an entry: words joined by single
// spaces, then " *" when extendable.
func entryString(prefix []string, extendable bool) string {
	s := strings.Join(prefix, " ")
	if extendable {
		s += " " + allowWildcard
	}
	return s
}

// AllowRefusal names an entry ParseAllow or ParseDeny did not accept and says
// why.
type AllowRefusal struct {
	Entry  string // the entry as written
	Reason string // why it was refused
}

// ParseAllow reads `[policy] allow` entries. Each entry is an argv prefix
// written as words separated by whitespace, with no quoting. A last word of
// "*" (so a trailing " *") makes the entry extendable: it matches any argv that
// starts with the prefix. Without it a segment matches the entry only when the
// segment is exactly that many words; exactness holds per segment (see
// ForCommand).
//
// Every other word is a pattern that matches exactly one argv element: a word
// with none of `*`, `?`, `[` or a backslash matches only itself, and any other
// is a glob read by path.Match, so it never matches across a "/" and never
// across two elements. A word that carries a wildcard, and each word a trailing
// "*" covers, is also path-checked when the entry matches (see
// Policy.WithPathCheck).
//
// An entry is refused, never repaired, when it:
//   - has no words;
//   - is a bare "*", or a "*" extending nothing;
//   - has a wildcard in its first word;
//   - has a shell or runner as its first word (see isShell);
//   - holds a pattern word path.Match calls malformed (a bad bracket);
//   - is unmatchable under splitArgv, that is its prefix holds a separator
//     element, an operator or newline inside text, "$(", a backtick or "eval".
//
// Accepted entries come back in order; every refused entry is listed once with
// its reason, in order.
func ParseAllow(entries []string) (accepted []AllowEntry, refused []AllowRefusal) {
	for _, raw := range entries {
		prefix, extendable, reason := parseEntry(raw, false)
		if reason != "" {
			refused = append(refused, AllowRefusal{Entry: raw, Reason: reason})
			continue
		}
		accepted = append(accepted, AllowEntry{prefix: prefix, extendable: extendable})
	}
	return accepted, refused
}

// parseEntry parses one allow or deny entry. It returns a non-empty reason when
// the entry is refused. deny differs from allow in one rule only: a shell or
// runner is a fine first word in a deny entry, so that `sudo *` can be denied.
func parseEntry(raw string, deny bool) (prefix []string, extendable bool, reason string) {
	words := strings.Fields(raw)
	if len(words) == 0 {
		return nil, false, refuseEmpty
	}

	if len(words) > 1 && words[len(words)-1] == allowWildcard {
		extendable = true
		words = words[:len(words)-1]
	}
	if len(words) == 1 && words[0] == allowWildcard {
		if deny {
			return nil, false, refuseBareStarDen
		}
		return nil, false, refuseBareStar
	}
	if strings.ContainsAny(words[0], globChars) {
		return nil, false, refuseFirstGlob
	}
	if !deny && isShell(words) {
		return nil, false, refuseShell
	}
	for _, w := range words {
		if !isGlobWord(w) {
			continue
		}
		// Matching against "" checks the whole pattern's syntax: path.Match
		// reports a malformed pattern even when the name does not match.
		if _, err := path.Match(w, ""); err != nil {
			return nil, false, fmt.Sprintf("the word %q is not a valid pattern (%v)", w, err)
		}
	}
	if segments, unmatchable := splitArgv(words); unmatchable || len(segments) != 1 {
		return nil, false, refuseUnmatchable
	}
	return words, extendable, ""
}

// isGlobWord reports whether a pattern word holds a glob character.
func isGlobWord(word string) bool {
	return strings.ContainsAny(word, globChars)
}

// DenyEntry is one parsed `[policy] deny` entry. It has the allow-entry form
// (words, a trailing " *" extends), with two differences: its first word is a
// command name matched by base name after case folding, and a shell or runner is
// a valid first word. The fields are unexported so that only ParseDeny makes one.
type DenyEntry struct {
	prefix     []string // the words as written
	key        string   // the first word's base name after case folding (shellKey)
	extendable bool
}

// String returns the entry as ParseDeny would read it back.
func (e DenyEntry) String() string {
	return entryString(e.prefix, e.extendable)
}

// ParseDeny reads `[policy] deny` entries, in the form ParseAllow reads, with
// these differences. A shell or runner is accepted as the first word. The first
// word is matched by its base name after full Unicode case folding, the way
// isShell reads argv[0], so `Git push *` and `/usr/bin/git push *` are one rule;
// the later words match as allow entries do, by glob. An entry that is empty, a
// bare "*", has a wildcard in its first word, holds a malformed pattern word, or
// could never match is refused with the reason, in order.
func ParseDeny(entries []string) (accepted []DenyEntry, refused []AllowRefusal) {
	for _, raw := range entries {
		prefix, extendable, reason := parseEntry(raw, true)
		if reason != "" {
			refused = append(refused, AllowRefusal{Entry: raw, Reason: reason})
			continue
		}
		accepted = append(accepted, DenyEntry{
			prefix:     prefix,
			key:        shellKey(filepath.Base(prefix[0])),
			extendable: extendable,
		})
	}
	return accepted, refused
}
