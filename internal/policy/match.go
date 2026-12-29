package policy

import (
	"path"
	"path/filepath"
	"strings"
)

// PathCheck decides whether one argv word, read as a path, may be covered by an
// allow-entry wildcard. It returns true when the path resolves inside the
// workspace and is not on the path denylist, and false for anything else,
// including a word it cannot place. cwd is the folder the command runs in,
// relative to the workspace root; "" or "." means the root. A relative word is
// read against cwd, because a program normally looks for a relative word from the
// folder it runs in. Known limit: a program that changes folder from its own
// arguments (`make -C sub`, `git -C sub`, `tar -C sub` and the like) is not
// followed; the words after such a flag are still read against cwd. internal/policy
// imports no other package of ours, so the app injects the check (see
// Policy.WithPathCheck).
//
// A PathCheck must be safe for concurrent use and must fail closed: when in
// doubt it returns false, so the command asks.
type PathCheck func(cwd, word string) bool

// looksLikePath reports whether an argv word reads as a path rather than a
// plain word: it holds a "/", or starts with "." or "~".
func looksLikePath(word string) bool {
	return strings.Contains(word, "/") || strings.HasPrefix(word, ".") || strings.HasPrefix(word, "~")
}

// matchesLiteral reports whether argv matches a literal pattern: every word of
// pattern equals the argv element at its place, with no wildcard of any kind.
// If extendable is true, any argv that starts with the pattern matches. If it is
// false, argv must equal the pattern exactly. Session grants match through this
// function only, so a `*`, `?` or `[` in a granted argv is an ordinary
// character.
func matchesLiteral(pattern []string, extendable bool, argv []string) bool {
	if len(pattern) == 0 {
		return false
	}
	if len(argv) < len(pattern) {
		return false
	}
	for i, p := range pattern {
		if argv[i] != p {
			return false
		}
	}
	if extendable {
		return true
	}
	return len(argv) == len(pattern)
}

// matchesGlob reports whether argv matches a pattern whose words may be globs.
// Each pattern word matches exactly one argv element: a literal word by
// equality, a glob word (see isGlobWord) by path.Match, which never matches "/"
// and never spans two elements. A malformed pattern matches nothing; ParseAllow
// and ParseDeny refuse such entries, so this cannot happen for a parsed entry.
// If extendable is true, any further argv elements match as well; if false, argv
// must have exactly as many elements as the pattern.
//
// wild is the argv elements that wildcards covered: the one for each glob word,
// then every further element an extendable pattern consumed. It is what the path
// check reads. It is nil when matched is false.
func matchesGlob(pattern []string, extendable bool, argv []string) (matched bool, wild []string) {
	if !matchesShape(pattern, extendable, argv) {
		return false, nil
	}
	for i, p := range pattern {
		if isGlobWord(p) {
			wild = append(wild, argv[i])
		}
	}
	if extendable {
		wild = append(wild, argv[len(pattern):]...)
	}
	return true, wild
}

// matchesShape is the matching half of matchesGlob: it reports whether argv
// matches pattern by the same rules, but collects nothing. The cost is in
// proportion to len(pattern), never to len(argv): a trailing wildcard of an
// extendable pattern accepts the rest of argv without reading or copying it. The
// deny path uses it because a deny entry has no path check and so needs no
// covered words; the allow path goes through matchesGlob, which adds them.
func matchesShape(pattern []string, extendable bool, argv []string) bool {
	if len(pattern) == 0 || len(argv) < len(pattern) {
		return false
	}
	for i, p := range pattern {
		if !isGlobWord(p) {
			if argv[i] != p {
				return false
			}
			continue
		}
		ok, err := path.Match(p, argv[i])
		if err != nil || !ok {
			return false
		}
	}
	return extendable || len(argv) == len(pattern)
}

// pathWordOK reports whether one word a wildcard covered passes the path check.
// With a PathCheck set, every covered word goes through it: it applies the
// denylist to the word whatever it looks like, since a bare name such as
// `id_rsa` is a denied path to a command that opens it, and it holds a
// path-like word (looksLikePath) to the workspace. With none set, a path-like
// word fails, because nothing can say where it points, and any other word
// passes. cwd is passed to the check as it is (see PathCheck).
func (p *Policy) pathWordOK(cwd, word string) bool {
	if p.pathCheck == nil {
		return !looksLikePath(word)
	}
	return p.pathCheck(cwd, word)
}

// matchesAllowEntry reports whether seg matches one allowlist entry: the
// structure by glob, then the path check on every word a wildcard covered. A
// segment whose wildcard words fail the check is not matched by that entry. cwd
// is the folder the command runs in (see PathCheck).
func (p *Policy) matchesAllowEntry(cwd string, entry allowlistEntry, seg []string) bool {
	matched, wild := matchesGlob(entry.prefix, entry.extendable, seg)
	if !matched {
		return false
	}
	for _, w := range wild {
		if !p.pathWordOK(cwd, w) {
			return false
		}
	}
	return true
}

// matchesKey reports whether the non-empty seg matches the deny entry. key is
// the base name of seg[0] after case folding, the way isShell reads it (denyHit
// computes it once per segment, because folding allocates, and not once per
// entry); the rest of the entry matches by glob, as in an allow entry. There is no
// path check: a deny entry matches the words as they are written.
func (e DenyEntry) matchesKey(key string, seg []string) bool {
	if key != e.key {
		return false
	}
	rest := e.prefix[1:]
	if len(rest) == 0 {
		// Only the command name is given: exact means no further words, and an
		// extendable entry takes any.
		return e.extendable || len(seg) == 1
	}
	// matchesShape, not matchesGlob: no covered words are collected, so a match
	// costs in proportion to the entry, not to the length of seg.
	return matchesShape(rest, e.extendable, seg[1:])
}

// denied returns the first deny entry that a segment of argv matches. A
// matchable argv is split as splitArgv says and each segment is tested. An
// unmatchable argv cannot be split reliably, so every element that is not a
// separator is tried as the start of a segment, which ends at the next separator
// element. That scan covers each segment a lenient split would give, and also
// text a command carries inside an element, at the price that a denied command
// named in the arguments of an unmatchable command, such as in an echo, is
// denied too. A deny only refuses, so the extra reach cannot run anything.
func (p *Policy) denied(argv []string) (DenyEntry, bool) {
	// Read the list under the read lock, since AddDeny can append while a command
	// is decided. The list is append-only, so the slice taken here is a fixed
	// view: AddDeny writes only past its length (or to a new array), and the
	// matching below needs no lock. An entry added after this point applies from
	// the next decision.
	p.mu.RLock()
	deny := p.deny
	p.mu.RUnlock()
	if len(deny) == 0 {
		return DenyEntry{}, false
	}
	segments, unmatchable := splitArgv(argv)
	if !unmatchable {
		for _, seg := range segments {
			if e, ok := denyHit(deny, seg); ok {
				return e, true
			}
		}
		return DenyEntry{}, false
	}
	// end is the index of the separator that closes the run holding i, computed once
	// per run rather than once per start position.
	end := -1
	for i := range argv {
		if isSeparator(argv[i]) {
			continue
		}
		if end < i {
			end = i
			for end < len(argv) && !isSeparator(argv[end]) {
				end++
			}
		}
		if e, ok := denyHit(deny, argv[i:end]); ok {
			return e, true
		}
	}
	return DenyEntry{}, false
}

// denyHit returns the first entry of deny that seg matches. deny is the view
// denied took under the lock.
func denyHit(deny []DenyEntry, seg []string) (DenyEntry, bool) {
	if len(seg) == 0 {
		return DenyEntry{}, false
	}
	key := shellKey(filepath.Base(seg[0]))
	for _, e := range deny {
		if e.matchesKey(key, seg) {
			return e, true
		}
	}
	return DenyEntry{}, false
}
