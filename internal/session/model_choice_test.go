package session

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
)

// TestRecordModelChangedWritesTheEvent: entry point Store.RecordModelChanged.
// The raw line is compared byte for byte with the example form in section 7.
func TestRecordModelChangedWritesTheEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	s, err := New(path, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.RecordModelChanged("backup", "minimax-m3", false)
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"v":1,"type":"model_changed","endpoint":"backup","model":"minimax-m3"}` + "\n"
	if string(raw) != want {
		t.Errorf("log = %q, want %q", raw, want)
	}
}

// TestModelChangedDiscoveredFlag: entry points Store.RecordModelChanged and
// LoadModelChoice. A discovered choice writes "discovered":true and loads back
// with Discovered set; a configured choice writes no such key and loads back
// with it false; a line from before the flag existed (no key) loads with it
// false, so it is never restored as an override.
func TestModelChangedDiscoveredFlag(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	s, err := New(path, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.RecordModelChanged("lan", "qwen-x", true)
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"v":1,"type":"model_changed","endpoint":"lan","model":"qwen-x","discovered":true}` + "\n"
	if string(raw) != want {
		t.Errorf("log = %q, want %q", raw, want)
	}
	got, ok, err := LoadModelChoice(path)
	if err != nil || !ok {
		t.Fatalf("LoadModelChoice ok=%v err=%v", ok, err)
	}
	if w := (ModelChoice{Endpoint: "lan", Model: "qwen-x", Discovered: true}); got != w {
		t.Errorf("choice = %+v, want %+v", got, w)
	}

	old := filepath.Join(dir, "old.jsonl")
	if err := os.WriteFile(old, []byte(`{"v":1,"type":"model_changed","endpoint":"lan","model":"qwen-x"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ok, err = LoadModelChoice(old)
	if err != nil || !ok {
		t.Fatalf("LoadModelChoice(old) ok=%v err=%v", ok, err)
	}
	if got.Discovered {
		t.Errorf("a line with no discovered key loaded Discovered = true")
	}
}

// TestLoadModelChoiceReturnsTheLastEvent: entry point LoadModelChoice. Two
// events with a message between them give the later one; a log with none
// reports ok false (control: the same loader reads the log that does hold one).
func TestLoadModelChoiceReturnsTheLastEvent(t *testing.T) {
	dir := t.TempDir()
	none := filepath.Join(dir, "none.jsonl")
	writeSession(t, none, record{Kind: agent.RecordAppend, Message: userText("hi")})
	if _, ok, err := LoadModelChoice(none); err != nil || ok {
		t.Fatalf("LoadModelChoice(no event) ok=%v err=%v, want false, nil", ok, err)
	}

	path := filepath.Join(dir, "two.jsonl")
	s, err := New(path, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.RecordModelChanged("first", "m1", false)
	s.Record(agent.RecordAppend, userText("hi"))
	s.RecordModelChanged("second", "m2", false)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	got, ok, err := LoadModelChoice(path)
	if err != nil || !ok {
		t.Fatalf("LoadModelChoice ok=%v err=%v", ok, err)
	}
	if want := (ModelChoice{Endpoint: "second", Model: "m2"}); !reflect.DeepEqual(got, want) {
		t.Errorf("choice = %+v, want %+v", got, want)
	}
}

// TestResumeIgnoresModelChanged: entry point Resume. A log with a
// model_changed event resumes to the same conversation as the log without it.
func TestResumeIgnoresModelChanged(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.jsonl")
	writeSession(t, plain, record{Kind: agent.RecordAppend, Message: userText("one")})

	with := filepath.Join(dir, "with.jsonl")
	s, err := New(with, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.RecordModelChanged("backup", "m", false)
	s.Record(agent.RecordAppend, userText("one"))
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, ok, _ := LoadModelChoice(with); !ok {
		t.Fatal("control: the log holds no model_changed event")
	}
	wantConv, wantTr, err := Resume(plain)
	if err != nil {
		t.Fatal(err)
	}
	gotConv, gotTr, err := Resume(with)
	if err != nil {
		t.Fatalf("Resume(with model_changed): %v", err)
	}
	if !reflect.DeepEqual(gotConv, wantConv) || !reflect.DeepEqual(gotTr, wantTr) {
		t.Errorf("resume differs with a model_changed event present")
	}
}

// TestHoldsOnlyChoices: entry point HoldsOnlyChoices. A log with only
// model_changed and agent_changed lines (one or several, in any mix) and a log
// with no lines report true; a log with a user.message, in any position, and a
// damaged line report false. The user.message rows are the controls: the same
// reader answers false for them, so the true rows are not a reader that accepts
// everything.
func TestHoldsOnlyChoices(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const mc = `{"v":1,"type":"model_changed","endpoint":"a","model":"m"}` + "\n"
	const ac = `{"v":1,"type":"agent_changed","name":"review","source":"built-in"}` + "\n"
	const um = `{"v":1,"type":"user.message","text":"hi"}` + "\n"
	for _, tc := range []struct {
		name    string
		content string
		want    bool
	}{
		{"no lines", "", true},
		{"one model_changed", mc, true},
		{"two model_changed", mc + mc, true},
		{"one agent_changed", ac, true},
		{"agent_changed and model_changed", ac + mc + ac, true},
		{"user.message after (control)", mc + um, false},
		{"user.message before (control)", um + mc, false},
		{"user.message after agent_changed (control)", ac + um, false},
		{"damaged line", mc + "{\"v\":1,\"type\":\"model_ch", false},
		{"damaged agent line (control)", ac + "{\"v\":1,\"type\":\"agent_ch", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := HoldsOnlyChoices(write(tc.name+".jsonl", tc.content))
			if err != nil || got != tc.want {
				t.Errorf("HoldsOnlyChoices = %v, %v; want %v, nil", got, err, tc.want)
			}
		})
	}
	if _, err := HoldsOnlyChoices(filepath.Join(dir, "missing.jsonl")); err == nil {
		t.Error("a missing file returned no error")
	}
}
