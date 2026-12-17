// Package pathkey turns a file name into the key that two spellings of one file
// share. It is a leaf: it imports no package of ours, so internal/patch,
// internal/policy and internal/workspace can all compare names through the one
// function and cannot drift apart (plan amendment 119 (15)).
package pathkey

import (
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Key returns the comparison key of name: two names that a supported
// filesystem may resolve to one file give the same key. It does not clean the
// path or touch the disk; a caller cleans name first (filepath.Clean or
// path.Clean, as its paths need) and compares only keys built the same way.
//
// The steps, in order:
//
//  1. NFD, so canonically equivalent spellings (café written with U+00E9 or
//     with e and U+0301) become one string before anything else runs. APFS
//     and HFS+ on macOS, and ext4 with casefold on Linux, treat the two as one
//     name; cases.Fold alone does not normalise, which is the hole this closes.
//  2. Full Unicode case folding (golang.org/x/text/cases Fold), so Small.go and
//     small.go, the long s and s, or the Kelvin sign and k, are one name.
//  3. Simple upper-casing (unicode.ToUpper) and a second fold. This merges the
//     few letters that a filesystem using an upper-case table (exFAT, FAT,
//     NTFS) makes one with a letter that Unicode folding keeps apart, the
//     dotless ı and i among them.
//  4. NFC, so the key is one canonical string whatever steps 2 and 3 left.
//
// Step 1 is applied first, so canonically equivalent inputs are byte-identical
// from then on, and steps 2 to 4 are functions of that string. Every step works
// within a "/" or "\" separated segment, since a separator is a starter that no
// mark combines with and no case mapping touches, so the key of a path is the
// keys of its segments joined by the same separators.
//
// Key errs toward merging: it gives one key to names a filesystem may tell
// apart (ß and ss, or a.go and A.go on a case-sensitive disk). A caller that
// refuses or asks on a shared key is therefore stricter than the filesystem,
// never looser. Compatibility forms (fullwidth letters, superscripts) are not
// merged, because no supported filesystem merges them; a ligature such as ﬁ is
// merged with fi by step 2, as Unicode folding defines.
func Key(name string) string {
	s := norm.NFD.String(name)
	s = cases.Fold().String(s)
	s = strings.Map(unicode.ToUpper, s)
	s = cases.Fold().String(s)
	return norm.NFC.String(s)
}
