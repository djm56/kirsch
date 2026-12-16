package agent

import (
	"errors"
	"strings"
	"testing"
)

// TestTurnLimitsMaxToolRounds sets agent.max_tool_rounds to 3 and scripts more
// rounds than that. Turn stops after exactly three requests and the error names
// the configured limit, not the default.
func TestTurnLimitsMaxToolRounds(t *testing.T) {
	turns := make([][]Event, 10)
	for i := range turns {
		turns[i] = []Event{callEnd("c1", "read_file", `{"path":"a.txt"}`), msgDone()}
	}
	h := newHarness(turns...)
	h.agent.Limits = &TurnLimits{MaxToolRounds: 3, UnknownToolRetries: 2, LoopThreshold: 99}
	err := h.turn("go")
	if !errors.Is(err, ErrMaxTurnsExceeded) {
		t.Fatalf("err = %v, want ErrMaxTurnsExceeded", err)
	}
	if got := len(h.model.requests); got != 3 {
		t.Fatalf("model got %d requests, want 3", got)
	}
	if want := "3 tool rounds exceeded limit of 3"; !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %q, want it to contain %q", err, want)
	}
}

// TestTurnLimitsUnknownToolRetries sets agent.unknown_tool_retries to 0 and
// then 4. With 0 the first unknown tool name ends the Turn; with 4 the model gets
// four retries, so the fifth unknown round is the one that fails.
func TestTurnLimitsUnknownToolRetries(t *testing.T) {
	script := func() [][]Event {
		var turns [][]Event
		for i := 0; i < 8; i++ {
			turns = append(turns, []Event{callEnd("c1", "missing_tool", `{}`), msgDone()})
		}
		return turns
	}
	for _, c := range []struct{ retries, wantRequests int }{{0, 1}, {4, 5}} {
		h := newHarness(script()...)
		h.agent.Limits = &TurnLimits{MaxToolRounds: 25, UnknownToolRetries: c.retries, LoopThreshold: 3}
		err := h.turn("go")
		if !errors.Is(err, ErrToolNameHallucination) {
			t.Fatalf("retries %d: err = %v, want ErrToolNameHallucination", c.retries, err)
		}
		if got := len(h.model.requests); got != c.wantRequests {
			t.Fatalf("retries %d: model got %d requests, want %d", c.retries, got, c.wantRequests)
		}
	}
}

// TestTurnLimitsLoopThreshold sets agent.loop_threshold to 5. The approver is
// asked at the fifth identical call, not the third.
func TestTurnLimitsLoopThreshold(t *testing.T) {
	var turns [][]Event
	for i := 0; i < 5; i++ {
		turns = append(turns, one("c", "read_file", loopInput))
	}
	turns = append(turns, done())
	h, ap := loopHarness(always, turns...)
	h.agent.Limits = &TurnLimits{MaxToolRounds: 25, UnknownToolRetries: 2, LoopThreshold: 5}
	h.mustTurn(t, "go")
	if len(ap.askedRepeats) != 1 || ap.askedRepeats[0] != 5 {
		t.Fatalf("approver asked at repeats %v, want one question at 5", ap.askedRepeats)
	}
}

// TestTurnLimitsNilAndZeroMeanDefaults pins that an Agent with no Limits, and a
// TurnLimits with unset round and threshold fields, use the built-in values.
func TestTurnLimitsNilAndZeroMeanDefaults(t *testing.T) {
	d := DefaultTurnLimits()
	if d.MaxToolRounds != 25 || d.UnknownToolRetries != 2 || d.LoopThreshold != 3 {
		t.Fatalf("defaults = %+v, want 25, 2, 3", d)
	}
	e := TurnLimits{UnknownToolRetries: -1}.effective()
	if e != d {
		t.Fatalf("effective of unset = %+v, want %+v", e, d)
	}
	if z := (TurnLimits{UnknownToolRetries: 0}).effective(); z.UnknownToolRetries != 0 {
		t.Fatalf("zero retries became %d, want 0 kept", z.UnknownToolRetries)
	}
}
