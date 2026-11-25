package session

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
)

// TestRecordFallbackUsedWritesTheEvent: entry point Store.RecordFallbackUsed.
// It checks every field of the line, and that ok is written when false.
func TestRecordFallbackUsedWritesTheEvent(t *testing.T) {
	for _, ok := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "session.jsonl")
		s, err := New(path, WithCadence(time.Hour))
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		s.RecordFallbackUsed("main-ep", "fb-ep", "fb-model", "rate_limited", ok)
		if err := s.Flush(); err != nil {
			t.Fatalf("Flush: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var lines []map[string]any
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Fatalf("line %q is not JSON: %v", sc.Text(), err)
			}
			lines = append(lines, m)
		}
		_ = f.Close()

		var got map[string]any
		for _, m := range lines {
			if m["type"] == "fallback_used" {
				got = m
			}
		}
		want := map[string]any{
			"v": float64(1), "type": "fallback_used", "from": "main-ep", "to": "fb-ep",
			"model": "fb-model", "reason": "rate_limited", "ok": ok,
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ok=%v: fallback_used line = %v, want %v", ok, got, want)
		}
	}
}

// TestResumeIgnoresFallbackUsed: entry point Resume. A log with fallback_used
// events written between messages resumes to the same conversation and
// transcript as the same log without them.
func TestResumeIgnoresFallbackUsed(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.jsonl")
	writeSession(t, plain,
		record{Kind: agent.RecordAppend, Message: userText("one")},
		record{Kind: agent.RecordAppend, Message: assistantText("two")},
	)

	withEv := filepath.Join(dir, "with.jsonl")
	s, err := New(withEv, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.Record(agent.RecordAppend, userText("one"))
	s.RecordFallbackUsed("main-ep", "fb-ep", "fb-model", "overloaded", false)
	s.Record(agent.RecordAppend, assistantText("two"))
	s.RecordFallbackUsed("main-ep", "fb-ep", "fb-model", "overloaded", true)
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	raw, err := os.ReadFile(withEv)
	if err != nil {
		t.Fatal(err)
	}
	if n := countOccurrences(string(raw), `"type":"fallback_used"`); n != 2 {
		t.Fatalf("log holds %d fallback_used lines, want 2 (control)", n)
	}

	wantConv, wantTr, err := Resume(plain)
	if err != nil {
		t.Fatalf("Resume(plain): %v", err)
	}
	gotConv, gotTr, err := Resume(withEv)
	if err != nil {
		t.Fatalf("Resume(with fallback_used): %v", err)
	}
	if !reflect.DeepEqual(gotConv, wantConv) || !reflect.DeepEqual(gotTr, wantTr) {
		t.Errorf("resume differs with fallback_used events present:\n got %+v / %+v\nwant %+v / %+v", gotConv, gotTr, wantConv, wantTr)
	}
}

// countOccurrences returns how many times sub occurs in s.
func countOccurrences(s, sub string) int {
	n := 0
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			n++
		}
	}
	return n
}
