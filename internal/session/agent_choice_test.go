package session

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
)

// TestRecordAgentChangedWritesTheEvent: entry point Store.RecordAgentChanged.
// The raw lines are compared byte for byte, for a profile and for "none".
func TestRecordAgentChangedWritesTheEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	s, err := New(path, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.RecordAgentChanged("review", "built-in")
	s.RecordAgentChanged("none", "")
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"v":1,"type":"agent_changed","name":"review","source":"built-in"}` + "\n" +
		`{"v":1,"type":"agent_changed","name":"none","source":""}` + "\n"
	if string(raw) != want {
		t.Errorf("log = %q, want %q", raw, want)
	}
}

// TestLoadAgentChoiceReturnsTheLastEvent: entry point LoadAgentChoice. Two
// events with a message between them give the later one; a log with none reports
// ok false (control: the same loader reads the log that does hold one). A
// model_changed line is not an agent choice.
func TestLoadAgentChoiceReturnsTheLastEvent(t *testing.T) {
	dir := t.TempDir()
	none := filepath.Join(dir, "none.jsonl")
	writeSession(t, none, record{Kind: agent.RecordAppend, Message: userText("hi")})
	if _, ok, err := LoadAgentChoice(none); err != nil || ok {
		t.Fatalf("LoadAgentChoice(no event) ok=%v err=%v, want false, nil", ok, err)
	}

	path := filepath.Join(dir, "two.jsonl")
	s, err := New(path, WithCadence(time.Hour))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.RecordAgentChanged("first", "global")
	s.Record(agent.RecordAppend, userText("hi"))
	s.RecordModelChanged("ep", "m", false)
	s.RecordAgentChanged("second", "project")
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	got, ok, err := LoadAgentChoice(path)
	if err != nil || !ok {
		t.Fatalf("LoadAgentChoice ok=%v err=%v", ok, err)
	}
	if want := (AgentChoice{Name: "second", Source: "project"}); !reflect.DeepEqual(got, want) {
		t.Errorf("choice = %+v, want %+v", got, want)
	}
}

// TestResumeIgnoresAgentChanged: entry point Resume. A log with an agent_changed
// line gives the same conversation and transcript as the same log without it.
func TestResumeIgnoresAgentChanged(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.jsonl")
	writeSession(t, plain, record{Kind: agent.RecordAppend, Message: userText("hi")})
	with := filepath.Join(dir, "with.jsonl")
	s, err := New(with, WithCadence(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s.RecordAgentChanged("review", "built-in")
	s.Record(agent.RecordAppend, userText("hi"))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	wantConv, wantTr, err := Resume(plain)
	if err != nil {
		t.Fatal(err)
	}
	gotConv, gotTr, err := Resume(with)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotConv, wantConv) || !reflect.DeepEqual(gotTr, wantTr) {
		t.Errorf("resume differs with an agent_changed event present")
	}
}
