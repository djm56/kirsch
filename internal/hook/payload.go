package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"time"
	"unicode/utf8"
)

// What a payload says about itself.
const (
	// PayloadVersion is the value of the version field. A later release may add
	// fields to version 1; removing or retyping one is version 2.
	PayloadVersion = 1

	// MaxDiffBytes is the most bytes of diff a patch_applied payload carries
	// (1 MiB, H13). A longer diff is cut at a rune boundary and the payload says so
	// with diff_truncated.
	MaxDiffBytes = 1 << 20
)

// The event names, as written in the event field of a payload, in KIRSCH_EVENT
// and in the config.
const (
	EventSessionStart    = "session_start"
	EventPatchApplied    = "patch_applied"
	EventCommandFinished = "command_finished"
	EventSessionEnd      = "session_end"
)

// Payload is the JSON object written to a hook's stdin. It is implemented by the
// four event structs of this file and by nothing else: the interface is sealed so
// that every payload goes through finish, which fixes the version and the event
// name and applies the diff cap, whatever the caller put in those fields.
//
// What a payload can hold is limited by construction. The structs have fields for
// the values of milestone 8.5 D4 and no map, interface or free-form field, so
// there is no place in a payload for an environment, an API key or the name of a
// key variable: the host cannot pass one in without changing these types. The
// strings the caller does supply (repo_root, host, user, the file names, argv,
// the diff, the endpoint names) are the caller's to choose, and the host must
// give none of them a secret. A hook must still treat the model-written ones
// (diff, files, argv) as untrusted text.
type Payload interface {
	// finish returns a copy that is ready to encode.
	finish() Payload
}

// Common is the set of fields on every event. Embedded in each event struct, its
// fields sit at the top level of the object, before the event's own.
type Common struct {
	// Version is always PayloadVersion; Encode sets it.
	Version int `json:"version"`
	// Event is the event name; Encode sets it from the struct's type.
	Event string `json:"event"`
	// Time is RFC 3339, UTC, at the second. NewCommon fills it.
	Time string `json:"time"`
	// SessionID is the session store id of the session the event belongs to: the
	// id in the session file's name, not the per-run provider id.
	SessionID string `json:"session_id"`
	// KirschVersion is the running Kirsch version.
	KirschVersion string `json:"kirsch_version"`
	// RepoRoot is the absolute workspace root.
	RepoRoot string `json:"repo_root"`
	// Host is the machine's host name, empty when it is not known.
	Host string `json:"host"`
	// User is the account name, empty when it is not known.
	User string `json:"user"`
}

// NewCommon returns the common fields for an event at the time at. Time is
// written in UTC, to the second. Version and Event are left for Encode.
func NewCommon(at time.Time, sessionID, kirschVersion, repoRoot, host, user string) Common {
	return Common{
		Time:          at.UTC().Format(time.RFC3339), // RFC3339 has no fractional second
		SessionID:     sessionID,
		KirschVersion: kirschVersion,
		RepoRoot:      repoRoot,
		Host:          host,
		User:          user,
	}
}

// Models names the endpoints of a session by role. It holds names only: no key,
// key variable, URL or model id.
type Models struct {
	// Main, Compact and Quick are the endpoint names of those roles, an unset role
	// reading as main.
	Main    string `json:"main"`
	Compact string `json:"compact"`
	Quick   string `json:"quick"`
	// Fallback is the configured fallback list; nil is written as an empty array.
	Fallback []string `json:"fallback"`
}

// SessionStart is the payload of the session_start event.
type SessionStart struct {
	Common
	// Resumed is true for a resumed session.
	Resumed bool `json:"resumed"`
	// Models is the session's endpoints by role.
	Models Models `json:"models"`
}

// PatchApplied is the payload of the patch_applied event.
type PatchApplied struct {
	Common
	// Files are the paths the patch touched, relative to repo_root, a rename's old
	// path included, in diff order. Nil is written as an empty array.
	Files []string `json:"files"`
	// Diff is the unified diff the model sent. Encode makes invalid UTF-8 into
	// U+FFFD and cuts it to MaxDiffBytes.
	Diff string `json:"diff"`
	// DiffTruncated is set by Encode, and only when Diff was cut: the field is
	// absent otherwise.
	DiffTruncated bool `json:"diff_truncated,omitempty"`
	// Approval is how the patch was approved: manual, a patch level (edits, files
	// or all), or a headless origin (policy-file or decider).
	Approval string `json:"approval"`
}

// CommandFinished is the payload of the command_finished event.
type CommandFinished struct {
	Common
	// Argv is the command as run. Nil is written as an empty array.
	Argv []string `json:"argv"`
	// ExitCode is the exit status, or -1 when the process ended by a signal, a
	// timeout or a cancel.
	ExitCode int `json:"exit_code"`
	// DurationMS is the wall time of the process in milliseconds, not counting the
	// approval wait.
	DurationMS int64 `json:"duration_ms"`
	// Approval is how the command was approved: policy, manual or session, or a
	// headless origin (policy-file or decider).
	Approval string `json:"approval"`
}

// SessionEnd is the payload of the session_end event.
type SessionEnd struct {
	Common
	// Reason is why the session ended: exit, new, cancel, error, signal or
	// interrupt.
	Reason string `json:"reason"`
	// Turns is the number of turns the session had.
	Turns int `json:"turns"`
	// CostUSD is the session's cost in US dollars. It is nil, and the field
	// absent, unless the main model has per-token pricing; a set zero is written.
	// Encode also leaves it out when it is NaN or an infinity.
	CostUSD *float64 `json:"cost_usd,omitempty"`
}

// finish implements Payload.
func (p SessionStart) finish() Payload {
	p.Version, p.Event = PayloadVersion, EventSessionStart
	if p.Models.Fallback == nil {
		p.Models.Fallback = []string{}
	}
	return p
}

// finish implements Payload. It makes the diff valid UTF-8 first and cuts it
// second, so the cap counts the bytes the hook will read and the cut never lands
// inside a replacement character either.
func (p PatchApplied) finish() Payload {
	p.Version, p.Event = PayloadVersion, EventPatchApplied
	if p.Files == nil {
		p.Files = []string{}
	}
	p.Diff = validUTF8(p.Diff)
	p.DiffTruncated = false
	if len(p.Diff) > MaxDiffBytes {
		p.Diff = cutAtRune(p.Diff, MaxDiffBytes)
		p.DiffTruncated = true
	}
	return p
}

// finish implements Payload.
func (p CommandFinished) finish() Payload {
	p.Version, p.Event = PayloadVersion, EventCommandFinished
	if p.Argv == nil {
		p.Argv = []string{}
	}
	return p
}

// finish implements Payload. A cost JSON cannot hold (NaN or an infinity) is
// dropped, so the field is absent as it is for an unpriced model, rather than
// making the whole payload fail to encode. The copy's pointer is cleared; the
// caller's float is not touched.
func (p SessionEnd) finish() Payload {
	p.Version, p.Event = PayloadVersion, EventSessionEnd
	if p.CostUSD != nil && (math.IsNaN(*p.CostUSD) || math.IsInf(*p.CostUSD, 0)) {
		p.CostUSD = nil
	}
	return p
}

// Encode returns the payload as one JSON object, with no trailing newline, ready
// to be written to a hook's stdin. HTML characters are not escaped, so a diff
// reads as written. Version and event are set from the payload's type, and for a
// patch_applied payload the diff is made valid UTF-8 and capped (MaxDiffBytes).
// Any other string that holds invalid UTF-8 is also written with U+FFFD, which is
// what encoding/json does; the object is always valid UTF-8. A non-finite
// cost_usd is left out (see SessionEnd).
//
// Encode returns an error for a nil payload, for a nil pointer to one of the
// event structs (their value methods make the pointer types satisfy Payload too),
// and for a value JSON cannot hold. The caller treats an error as a failed hook
// start. It never panics on those inputs.
func Encode(p Payload) ([]byte, error) {
	if p == nil {
		return nil, errors.New("hook: encode payload: nil payload")
	}
	if v := reflect.ValueOf(p); v.Kind() == reflect.Pointer && v.IsNil() {
		return nil, fmt.Errorf("hook: encode payload: nil %T", p)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p.finish()); err != nil {
		return nil, fmt.Errorf("hook: encode payload: %w", err)
	}
	// Encoder ends every value with a newline; the payload is exactly one object.
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// validUTF8 returns s with each byte that is not part of a valid UTF-8 sequence
// replaced by U+FFFD, the same replacement encoding/json makes. It returns s
// itself when there is nothing to replace.
func validUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b bytes.Buffer
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
		} else {
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

// cutAtRune returns the first n bytes of the valid UTF-8 string s, backed off to
// the start of a rune so no rune is split. The caller has checked len(s) > n.
func cutAtRune(s string, n int) string {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
