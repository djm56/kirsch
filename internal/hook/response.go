package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxContextBytes is the most context text, in bytes, that all session_start
	// hooks together may add to the system prompt (16 KiB). CapContexts enforces
	// it.
	MaxContextBytes = 16 * 1024
	// MaxDenyEntries is the most deny entries one hook may return.
	MaxDenyEntries = 64
	// MaxDenyEntryBytes is the longest one deny entry may be, in bytes.
	MaxDenyEntryBytes = 256
	// CutMarker is the line CapContexts adds, inside the block, to the text of the
	// hook it cut. It names the cap, so the model and the user can see the text
	// stops short.
	CutMarker = "[hook context cut at 16384 bytes]"
)

// SessionStartResponse is what a session_start hook may say on stdout: text for
// the system prompt and command deny entries. It has exactly these two fields on
// purpose. Every other field a hook prints is skipped by the decoder and never
// reaches this type, so nothing a hook returns can loosen a policy, a patch level
// or an endpoint (the "can only tighten" rule). A test pins the field count.
type SessionStartResponse struct {
	// Context is the text for the system prompt, cleaned by CleanContext. It is
	// empty when the hook gave none, and always empty when ParseSessionStart
	// returned an error: the context of a failed response is never applied.
	Context string
	// Deny holds the deny entries as the hook wrote them, unparsed: this package
	// imports no package of ours, so the host runs them through policy.ParseDeny.
	// With an error from a count or length limit, Deny still holds the entries that
	// were within the limits, because a deny can only tighten. With any other error
	// it is empty.
	Deny []string
}

// ErrDenyLimit is wrapped by the error ParseSessionStart returns when a response
// breaks the per-hook deny limits (more than MaxDenyEntries entries, or an entry
// longer than MaxDenyEntryBytes). The response was valid JSON in that case, so a
// caller can tell it from a parse failure with errors.Is and word its warning
// accordingly.
var ErrDenyLimit = errors.New("deny limit")

// jsonSpace is the four bytes JSON calls whitespace. ParseSessionStart trims
// exactly these and no other byte, so stray text such as a no-break space is not
// quietly dropped.
const jsonSpace = " \t\r\n"

// rawSessionStart is the shape the decoder fills. The standard decoder skips
// every field not named here, which is how the "ignore every other field" rule is
// kept. The pointer tells an absent or null context from an empty string.
type rawSessionStart struct {
	Context *string  `json:"context"`
	Deny    []string `json:"deny"`
}

// ParseSessionStart reads the stdout of a session_start hook.
//
// A caller must not call it on a capture that was cut at the cap
// (Result.StdoutTruncated): it must treat that run as a failure (FailOutput) and
// parse nothing. The parser cannot see that a cut happened, and a cut capture is
// not always invalid JSON. A hook that prints one object, more than the cap of
// whitespace, and a second object is cut to the first object alone, which parses
// as a success, although D5 calls a second value a failure.
//
// Empty or all-whitespace stdout (JSON whitespace: space, tab, carriage return,
// newline) is a success with no response: the zero SessionStartResponse and a nil
// error. Anything else must be exactly one JSON object. Invalid JSON, a second
// value after the object, a top-level value that is not an object (an array, a
// string, a number, null), a context that is not a string and a deny that is not
// an array of strings are each an error, and the response is then empty.
//
// A valid object is read with the standard decoder, so fields other than
// "context" and "deny" are skipped. That decoder matches field names without
// regard to case ("Context" and "DENY" are read as the two fields) and, when a
// name is given twice, the last value wins; both are by design (D5: the
// loosest the reader can be is two fields, and a repeat can only replace text or
// a list that the host then checks). Context is cleaned by CleanContext. Deny must
// hold at most MaxDenyEntries entries of at most MaxDenyEntryBytes bytes each:
// the entries past the first MaxDenyEntries and any longer entry are dropped and
// make the error non-nil (it wraps ErrDenyLimit), and the entries within the
// limits are kept in Deny. In that case Context is empty, as for every error. The
// per-hook limits are checked here; the 16 KiB cap across hooks is CapContexts,
// and the grammar of an entry is the host's policy.ParseDeny.
func ParseSessionStart(stdout []byte) (SessionStartResponse, error) {
	trimmed := bytes.Trim(stdout, jsonSpace)
	if len(trimmed) == 0 {
		return SessionStartResponse{}, nil
	}
	if trimmed[0] != '{' {
		return SessionStartResponse{}, errors.New("session_start output is not a JSON object")
	}

	var raw rawSessionStart
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&raw); err != nil {
		return SessionStartResponse{}, fmt.Errorf("session_start output is not valid: %w", err)
	}
	// Token returns io.EOF only when nothing but whitespace follows the object;
	// anything else, a second value or stray text, is a failure.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return SessionStartResponse{}, errors.New("session_start output holds more than one JSON value")
	}

	resp := SessionStartResponse{}
	var problems []string
	if len(raw.Deny) > MaxDenyEntries {
		problems = append(problems, fmt.Sprintf("deny holds %d entries, more than the %d allowed; the extra entries are dropped", len(raw.Deny), MaxDenyEntries))
		raw.Deny = raw.Deny[:MaxDenyEntries]
	}
	tooLong := 0
	for _, entry := range raw.Deny {
		if len(entry) > MaxDenyEntryBytes {
			tooLong++
			continue
		}
		resp.Deny = append(resp.Deny, entry)
	}
	if tooLong > 0 {
		problems = append(problems, fmt.Sprintf("%d deny entries are longer than %d bytes and are dropped", tooLong, MaxDenyEntryBytes))
	}
	if len(problems) > 0 {
		return resp, fmt.Errorf("%w: %s", ErrDenyLimit, strings.Join(problems, "; "))
	}
	if raw.Context != nil {
		resp.Context = CleanContext(*raw.Context)
	}
	return resp, nil
}

// CleanContext makes hook text safe to put in the prompt: control characters
// other than newline and tab are removed (this takes out carriage return, escape,
// NUL, DEL and the C1 controls), Unicode format characters (category Cf: the
// bidirectional overrides such as U+202E, the zero-width characters, the byte
// order mark, the soft hyphen) are removed too, the line separator U+2028 and the
// paragraph separator U+2029 each become a newline, and every byte of invalid
// UTF-8 becomes U+FFFD. It returns s unchanged when there is nothing to clean.
//
// Removing format characters is the restrictive reading (D5): they are invisible
// or reorder what is shown, so the text the user reads in /hooks could differ from
// what the model gets. The cost is that an emoji sequence joined by U+200D loses
// its joiner and shows as separate emoji. The two separators become newlines for
// the same reason: a program that splits lines on them would show a different line
// structure from the one a reader of the prompt sees, so both are given the one
// line break there is.
func CleanContext(s string) string {
	var b strings.Builder
	changed := false
	for i, r := range s {
		switch {
		case r == utf8.RuneError && !validRuneAt(s, i):
			// range yields RuneError, width 1, for an invalid byte; a real U+FFFD in
			// the text is three bytes and is kept as it is.
			b.WriteRune(utf8.RuneError)
			changed = true
		case r == '\u2028' || r == '\u2029':
			b.WriteByte('\n')
			changed = true
		case unicode.IsControl(r) && r != '\n' && r != '\t', unicode.Is(unicode.Cf, r):
			changed = true
		default:
			b.WriteRune(r)
		}
	}
	if !changed {
		return s
	}
	return b.String()
}

// validRuneAt reports whether s holds a well-formed rune at byte offset i.
func validRuneAt(s string, i int) bool {
	r, size := utf8.DecodeRuneInString(s[i:])
	return r != utf8.RuneError || size > 1
}

// CapResult is what CapContexts decided for a list of hook texts.
type CapResult struct {
	// Texts is one entry per input text, in order: the text kept whole, the text
	// cut (ending in the CutMarker line), or "" for a hook dropped whole.
	Texts []string
	// Cut is the index of the hook whose text was cut, or -1 when none was.
	Cut int
	// Dropped holds the indexes of the hooks whose text was dropped whole because
	// an earlier hook had used the room, in order.
	Dropped []int
}

// CapContexts applies the MaxContextBytes cap to the context texts of all
// session_start hooks, taken in hook order. A text that fits in the room left is
// kept whole. The first text that does not fit is cut, at a rune boundary, to the
// room that is left (which may be nothing), and CutMarker is added to it on a
// line of its own; the marker does not count against the cap. Every later text is
// dropped whole, whatever its size, and named in Dropped, so a short later text
// never slips in behind a long cut one (H6). A text with no bytes is kept as it
// is and never counts as cut or dropped.
//
// Every text must be valid UTF-8; the host passes CleanContext output, which is.
// For a text that is not, the cut backs up to the nearest byte that starts a
// rune, which may be the start of the text, so the kept part can be shorter than
// the room (even empty). It is never longer than the room, whatever the input.
//
// It is a pure function: it holds no state and does no I/O.
func CapContexts(texts []string) CapResult {
	res := CapResult{Texts: make([]string, len(texts)), Cut: -1}
	room := MaxContextBytes
	full := false // set once a text has been cut: every later text is dropped
	for i, t := range texts {
		switch {
		case t == "":
			// Nothing to add, nothing to cut or drop.
		case full:
			res.Dropped = append(res.Dropped, i)
		case len(t) <= room:
			res.Texts[i] = t
			room -= len(t)
		default:
			end := room
			// Back up to the start of a rune so the cut never splits one.
			for end > 0 && !utf8.RuneStart(t[end]) {
				end--
			}
			res.Texts[i] = t[:end] + "\n" + CutMarker
			res.Cut = i
			full = true
		}
	}
	return res
}
