package hook

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// testCommon is the common block every golden payload starts with. The time is
// given in a zone other than UTC, with a fraction, to pin the conversion.
func testCommon() Common {
	zone := time.FixedZone("test", 2*3600)
	at := time.Date(2026, 12, 29, 14, 5, 9, 987654321, zone)
	return NewCommon(at, "sess-1", "v0.4.0", "/repo", "box", "alice")
}

// goldenCommon is testCommon as written, for the event named in event.
func goldenCommon(event string) string {
	return `{"version":1,"event":"` + event + `","time":"2026-12-29T12:05:09Z",` +
		`"session_id":"sess-1","kirsch_version":"v0.4.0","repo_root":"/repo","host":"box","user":"alice"`
}

// TestEncodeGolden pins the field names, their order and their JSON types for
// each event against the tables of milestone 8.5 D4.
func TestEncodeGolden(t *testing.T) {
	t.Parallel()
	cost := 0.0123
	zero := 0.0
	cases := []struct {
		name    string
		payload Payload
		want    string
	}{
		{
			"session_start",
			SessionStart{Common: testCommon(), Resumed: true, Models: Models{
				Main: "primary", Compact: "primary", Quick: "fast", Fallback: []string{"backup"},
			}},
			goldenCommon("session_start") + `,"resumed":true,"models":{"main":"primary","compact":"primary","quick":"fast","fallback":["backup"]}}`,
		},
		{
			"session_start with no fallback",
			SessionStart{Common: testCommon(), Models: Models{Main: "m", Compact: "m", Quick: "m"}},
			goldenCommon("session_start") + `,"resumed":false,"models":{"main":"m","compact":"m","quick":"m","fallback":[]}}`,
		},
		{
			"patch_applied",
			PatchApplied{Common: testCommon(), Files: []string{"old.go", "new.go"}, Diff: "--- a\n+++ b\n", Approval: "manual"},
			goldenCommon("patch_applied") + `,"files":["old.go","new.go"],"diff":"--- a\n+++ b\n","approval":"manual"}`,
		},
		{
			"patch_applied with no files",
			PatchApplied{Common: testCommon(), Approval: "edits"},
			goldenCommon("patch_applied") + `,"files":[],"diff":"","approval":"edits"}`,
		},
		{
			"command_finished",
			CommandFinished{Common: testCommon(), Argv: []string{"go", "test", "./..."}, ExitCode: -1, DurationMS: 1500, Approval: "session"},
			goldenCommon("command_finished") + `,"argv":["go","test","./..."],"exit_code":-1,"duration_ms":1500,"approval":"session"}`,
		},
		{
			"command_finished with no argv",
			CommandFinished{Common: testCommon(), Approval: "policy"},
			goldenCommon("command_finished") + `,"argv":[],"exit_code":0,"duration_ms":0,"approval":"policy"}`,
		},
		{
			"session_end with a cost",
			SessionEnd{Common: testCommon(), Reason: "interrupt", Turns: 7, CostUSD: &cost},
			goldenCommon("session_end") + `,"reason":"interrupt","turns":7,"cost_usd":0.0123}`,
		},
		{
			"session_end with a cost of zero",
			SessionEnd{Common: testCommon(), Reason: "exit", CostUSD: &zero},
			goldenCommon("session_end") + `,"reason":"exit","turns":0,"cost_usd":0}`,
		},
		{
			"session_end without a cost",
			SessionEnd{Common: testCommon(), Reason: "new", Turns: 2},
			goldenCommon("session_end") + `,"reason":"new","turns":2}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Encode(tc.payload)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("payload =\n%s\nwant\n%s", got, tc.want)
			}
			var generic map[string]any
			if err := json.Unmarshal(got, &generic); err != nil {
				t.Errorf("payload is not one JSON object: %v", err)
			}
		})
	}
}

// TestEncodeSetsVersionAndEvent pins that the caller cannot mislabel a payload:
// whatever sits in Version and Event, the type decides.
func TestEncodeSetsVersionAndEvent(t *testing.T) {
	t.Parallel()
	c := testCommon()
	c.Version, c.Event = 9, "something_else"
	got, err := Encode(SessionEnd{Common: c, Reason: "exit"})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if !strings.HasPrefix(string(got), `{"version":1,"event":"session_end",`) {
		t.Errorf("payload = %s", got)
	}
}

// TestEncodeNoTrailingNewline pins that the payload is exactly one object.
func TestEncodeNoTrailingNewline(t *testing.T) {
	t.Parallel()
	got, err := Encode(SessionEnd{Common: testCommon(), Reason: "exit"})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if strings.HasSuffix(string(got), "\n") {
		t.Errorf("payload ends with a newline: %q", got)
	}
}

// TestEncodeNoHTMLEscaping pins that a diff reads as written: <, > and & stay.
func TestEncodeNoHTMLEscaping(t *testing.T) {
	t.Parallel()
	diff := "+if a < b && c > d { fmt.Println(\"<tag>\") }\n"
	got, err := Encode(PatchApplied{Common: testCommon(), Diff: diff, Approval: "manual"})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	for _, escaped := range []string{`\u003c`, `\u003e`, `\u0026`} {
		if strings.Contains(string(got), escaped) {
			t.Errorf("payload holds %s: %s", escaped, got)
		}
	}
	var back PatchApplied
	if err := json.Unmarshal(got, &back); err != nil || back.Diff != diff {
		t.Errorf("diff round trip = %q, %v; want %q", back.Diff, err, diff)
	}
}

// TestEncodeInvalidUTF8 pins that each invalid byte of a diff becomes U+FFFD,
// and that the object stays valid.
func TestEncodeInvalidUTF8(t *testing.T) {
	t.Parallel()
	diff := "a\xffb\xc3(\xe2\x82"
	got, err := Encode(PatchApplied{Common: testCommon(), Diff: diff, Approval: "manual"})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if !utf8.Valid(got) {
		t.Fatalf("payload is not valid UTF-8: %q", got)
	}
	var back PatchApplied
	if err := json.Unmarshal(got, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	// \xff, the lone \xc3 and the truncated \xe2\x82 (two bytes) are each a bad byte.
	if want := "a\ufffdb\ufffd(\ufffd\ufffd"; back.Diff != want {
		t.Errorf("diff = %q, want %q", back.Diff, want)
	}
	if back.DiffTruncated {
		t.Error("diff_truncated set for a short diff")
	}
}

// TestEncodeDiffCap pins the cap at its exact boundary: MaxDiffBytes bytes pass
// whole and with no diff_truncated field; one more is cut and flagged.
func TestEncodeDiffCap(t *testing.T) {
	t.Parallel()
	hasTruncatedKey := func(t *testing.T, payload []byte) bool {
		t.Helper()
		var generic map[string]json.RawMessage
		if err := json.Unmarshal(payload, &generic); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		raw, present := generic["diff_truncated"]
		if present && string(raw) != "true" {
			t.Errorf("diff_truncated = %s, want true when present", raw)
		}
		return present
	}
	decode := func(t *testing.T, diff string) (PatchApplied, []byte) {
		t.Helper()
		got, err := Encode(PatchApplied{Common: testCommon(), Diff: diff, Approval: "manual"})
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		var back PatchApplied
		if err := json.Unmarshal(got, &back); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return back, got
	}

	t.Run("exactly at the cap", func(t *testing.T) {
		t.Parallel()
		diff := strings.Repeat("x", MaxDiffBytes)
		back, raw := decode(t, diff)
		if back.Diff != diff || hasTruncatedKey(t, raw) {
			t.Errorf("diff len %d, truncated key %v; want the whole diff and no key", len(back.Diff), hasTruncatedKey(t, raw))
		}
	})
	t.Run("one byte over", func(t *testing.T) {
		t.Parallel()
		diff := strings.Repeat("x", MaxDiffBytes+1)
		back, raw := decode(t, diff)
		if len(back.Diff) != MaxDiffBytes || !back.DiffTruncated || !hasTruncatedKey(t, raw) {
			t.Errorf("diff len %d, truncated %v; want %d and true", len(back.Diff), back.DiffTruncated, MaxDiffBytes)
		}
	})
	t.Run("cut backs off to a rune boundary", func(t *testing.T) {
		t.Parallel()
		// A three-byte rune that starts one byte before the cap: it does not fit,
		// so the cut lands before it.
		diff := strings.Repeat("x", MaxDiffBytes-1) + "\u20ac" + "tail"
		back, _ := decode(t, diff)
		if want := strings.Repeat("x", MaxDiffBytes-1); back.Diff != want || !back.DiffTruncated {
			t.Errorf("diff len %d, truncated %v; want %d bytes and true", len(back.Diff), back.DiffTruncated, len(want))
		}
		if !utf8.ValidString(back.Diff) {
			t.Error("cut diff is not valid UTF-8")
		}
	})
	t.Run("a rune that ends exactly at the cap stays", func(t *testing.T) {
		t.Parallel()
		diff := strings.Repeat("x", MaxDiffBytes-3) + "\u20ac" + "tail"
		back, _ := decode(t, diff)
		if want := strings.Repeat("x", MaxDiffBytes-3) + "\u20ac"; back.Diff != want || !back.DiffTruncated {
			t.Errorf("diff len %d, truncated %v; want %d bytes and true", len(back.Diff), back.DiffTruncated, len(want))
		}
	})
	t.Run("the caller cannot set the flag", func(t *testing.T) {
		t.Parallel()
		got, err := Encode(PatchApplied{Common: testCommon(), Diff: "short", DiffTruncated: true, Approval: "manual"})
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		if strings.Contains(string(got), "diff_truncated") {
			t.Errorf("payload carries diff_truncated for an uncut diff: %s", got)
		}
	})
	t.Run("the cap counts the bytes after replacement", func(t *testing.T) {
		t.Parallel()
		// Each bad byte becomes a three-byte U+FFFD, so this is over the cap as the
		// hook will read it although the input is only a third of that.
		diff := strings.Repeat("\xff", MaxDiffBytes/3+10)
		back, _ := decode(t, diff)
		if !back.DiffTruncated || len(back.Diff) > MaxDiffBytes || !utf8.ValidString(back.Diff) {
			t.Errorf("diff len %d, truncated %v; want a valid cut diff of at most %d bytes", len(back.Diff), back.DiffTruncated, MaxDiffBytes)
		}
	})
}

// TestEncodeDropsNonFiniteCost pins that a cost JSON cannot hold (NaN, an
// infinity) is left out of the payload, as for an unpriced model, and that the
// caller's float is not touched. A finite zero is still written.
func TestEncodeDropsNonFiniteCost(t *testing.T) {
	t.Parallel()
	for name, v := range map[string]float64{"NaN": math.NaN(), "+Inf": math.Inf(1), "-Inf": math.Inf(-1)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cost := v
			got, err := Encode(SessionEnd{Common: testCommon(), Reason: "exit", Turns: 2, CostUSD: &cost})
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if strings.Contains(string(got), "cost_usd") {
				t.Errorf("payload carries cost_usd for a non-finite cost: %s", got)
			}
			if !json.Valid(got) {
				t.Errorf("payload is not valid JSON: %s", got)
			}
			// NaN is not equal to itself, so compare the bit patterns.
			if math.Float64bits(cost) != math.Float64bits(v) {
				t.Errorf("the caller's cost changed from %v to %v", v, cost)
			}
		})
	}
	zero := 0.0
	got, err := Encode(SessionEnd{Common: testCommon(), Reason: "exit", CostUSD: &zero})
	if err != nil || !strings.Contains(string(got), `"cost_usd":0`) {
		t.Errorf("Encode of a zero cost = %s, %v; want cost_usd 0", got, err)
	}
}

// TestEncodeNilPayload pins that a nil payload and a nil pointer to each event
// struct (the pointer types satisfy Payload through the value methods) give an
// error, not a panic.
func TestEncodeNilPayload(t *testing.T) {
	t.Parallel()
	cases := map[string]Payload{
		"nil interface":        nil,
		"nil *SessionStart":    (*SessionStart)(nil),
		"nil *PatchApplied":    (*PatchApplied)(nil),
		"nil *CommandFinished": (*CommandFinished)(nil),
		"nil *SessionEnd":      (*SessionEnd)(nil),
	}
	for name, p := range cases {
		if got, err := Encode(p); err == nil {
			t.Errorf("%s: Encode = %s, want an error", name, got)
		}
	}
	// Control: a pointer to a real value still encodes.
	if got, err := Encode(&SessionEnd{Common: testCommon(), Reason: "exit"}); err != nil || !json.Valid(got) {
		t.Errorf("Encode of a non-nil pointer = %s, %v; want a valid object", got, err)
	}
}

// TestPayloadFieldSet pins that each event holds exactly the keys of D4 and no
// others, so nothing like an environment or a key can appear by accident.
func TestPayloadFieldSet(t *testing.T) {
	t.Parallel()
	cost := 1.5
	common := []string{"version", "event", "time", "session_id", "kirsch_version", "repo_root", "host", "user"}
	cases := []struct {
		name    string
		payload Payload
		extra   []string
	}{
		{"session_start", SessionStart{Common: testCommon()}, []string{"resumed", "models"}},
		{
			"patch_applied",
			PatchApplied{Common: testCommon(), Diff: strings.Repeat("x", MaxDiffBytes+1)},
			[]string{"files", "diff", "diff_truncated", "approval"},
		},
		{"command_finished", CommandFinished{Common: testCommon()}, []string{"argv", "exit_code", "duration_ms", "approval"}},
		{"session_end", SessionEnd{Common: testCommon(), CostUSD: &cost}, []string{"reason", "turns", "cost_usd"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Encode(tc.payload)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			var generic map[string]json.RawMessage
			if err := json.Unmarshal(got, &generic); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			want := map[string]bool{}
			for _, k := range append(append([]string{}, common...), tc.extra...) {
				want[k] = true
			}
			for k := range generic {
				if !want[k] {
					t.Errorf("unexpected key %q", k)
				}
			}
			for k := range want {
				if _, ok := generic[k]; !ok {
					t.Errorf("missing key %q", k)
				}
			}
		})
	}
}

// TestNewCommonTime pins the time field: RFC 3339, UTC, at the second.
func TestNewCommonTime(t *testing.T) {
	t.Parallel()
	got := NewCommon(time.Date(2026, 1, 2, 3, 4, 5, 999999999, time.FixedZone("west", -5*3600)), "s", "v", "/r", "h", "u")
	if got.Time != "2026-01-02T08:04:05Z" {
		t.Errorf("Time = %q, want 2026-01-02T08:04:05Z", got.Time)
	}
}
