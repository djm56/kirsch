package policy

import "strings"

// allowWildcard is the trailing word that makes an allow entry extendable.
const allowWildcard = "*"

// Reasons an allow entry is refused. They are the text of AllowRefusal.Reason.
const (
	refuseEmpty       = "entry is empty"
	refuseBareStar    = "a bare \"*\" would allow every command"
	refuseShell       = "a shell or runner cannot be allowlisted"
	refuseUnmatchable = "the entry contains a separator, operator, \"$(\", a backtick or \"eval\" and could never match"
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
	s := strings.Join(e.prefix, " ")
	if e.extendable {
		s += " " + allowWildcard
	}
	return s
}

// AllowRefusal names an entry ParseAllow did not accept and says why.
type AllowRefusal struct {
	Entry  string // the entry as written
	Reason string // why it was refused
}

// ParseAllow reads `[policy] allow` entries. Each entry is an argv prefix
// written as words separated by whitespace, with no quoting. A last word of
// "*" (so a trailing " *") makes the entry extendable: it matches any argv that
// starts with the prefix. Without it a segment matches the entry only when the
// segment is exactly that argv; exactness holds per segment (see ForCommand).
//
// An entry is refused, never repaired, when it:
//   - has no words;
//   - is a bare "*", or a "*" extending nothing;
//   - has a shell or runner as its first word (see isShell);
//   - is unmatchable under splitArgv, that is its prefix holds a separator
//     element, an operator or newline inside text, "$(", a backtick or "eval".
//
// Accepted entries come back in order; every refused entry is listed once with
// its reason, in order.
func ParseAllow(entries []string) (accepted []AllowEntry, refused []AllowRefusal) {
	for _, raw := range entries {
		entry, reason := parseAllowEntry(raw)
		if reason != "" {
			refused = append(refused, AllowRefusal{Entry: raw, Reason: reason})
			continue
		}
		accepted = append(accepted, entry)
	}
	return accepted, refused
}

// parseAllowEntry parses one entry. It returns a non-empty reason, and a zero
// entry, when the entry is refused.
func parseAllowEntry(raw string) (AllowEntry, string) {
	words := strings.Fields(raw)
	if len(words) == 0 {
		return AllowEntry{}, refuseEmpty
	}

	extendable := false
	if len(words) > 1 && words[len(words)-1] == allowWildcard {
		extendable = true
		words = words[:len(words)-1]
	}
	if len(words) == 1 && words[0] == allowWildcard {
		return AllowEntry{}, refuseBareStar
	}
	if isShell(words) {
		return AllowEntry{}, refuseShell
	}
	if segments, unmatchable := splitArgv(words); unmatchable || len(segments) != 1 {
		return AllowEntry{}, refuseUnmatchable
	}
	return AllowEntry{prefix: words, extendable: extendable}, ""
}
