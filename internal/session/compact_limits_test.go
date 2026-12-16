package session

import (
	"context"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
)

// TestPlanCompactionLimitsNonDefault runs the planner with the two compaction
// turn counts changed. Each turn is three messages (buildMessages with tool
// results), so turn i starts at message 3*i.
func TestPlanCompactionLimitsNonDefault(t *testing.T) {
	cases := []struct {
		name     string
		turns    int
		lim      CompactionLimits
		from, to int
		wantOK   bool
	}{
		{"default keeps 4, needs 6", 7, DefaultCompactionLimits(), 1, 8, true},
		{"min_turns 4 compacts 4 turns", 4, CompactionLimits{KeepRecentTurns: 2, MinTurns: 4}, 1, 5, true},
		{"default would refuse 4 turns", 4, DefaultCompactionLimits(), 0, 0, false},
		{"keep_recent_turns 2 of 7", 7, CompactionLimits{KeepRecentTurns: 2, MinTurns: 6}, 1, 14, true},
		{"keep_recent_turns 10 of 12", 12, CompactionLimits{KeepRecentTurns: 10, MinTurns: 12}, 1, 5, true},
		{"min_turns 12 refuses 11 turns", 11, CompactionLimits{KeepRecentTurns: 4, MinTurns: 12}, 0, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			from, to, ok := PlanCompactionLimits(buildMessages(c.turns, true), c.lim)
			if ok != c.wantOK || from != c.from || to != c.to {
				t.Fatalf("got from=%d to=%d ok=%v, want from=%d to=%d ok=%v", from, to, ok, c.from, c.to, c.wantOK)
			}
		})
	}
}

// TestPlanCompactionLimitsBadValuesDoNotPanic calls the planner with values the
// config layer would never pass: keep above min, keep above the turn count, and
// zero or negative counts. None may index out of range; a value below 1 reads as
// its default.
func TestPlanCompactionLimitsBadValuesDoNotPanic(t *testing.T) {
	msgs := buildMessages(7, true)
	for _, lim := range []CompactionLimits{
		{KeepRecentTurns: 20, MinTurns: 4},
		{KeepRecentTurns: 8, MinTurns: 7},
		{KeepRecentTurns: 7, MinTurns: 7},
		{KeepRecentTurns: 0, MinTurns: 0},
		{KeepRecentTurns: -3, MinTurns: -3},
		{KeepRecentTurns: 6, MinTurns: 2},
	} {
		from, to, ok := PlanCompactionLimits(msgs, lim)
		if ok && (from < 1 || to < from || to >= len(msgs)) {
			t.Errorf("%+v: ok with an invalid range from=%d to=%d", lim, from, to)
		}
	}
	// Zero values read as the defaults, so they match PlanCompaction.
	f1, t1, ok1 := PlanCompactionLimits(msgs, CompactionLimits{})
	f2, t2, ok2 := PlanCompaction(msgs)
	if f1 != f2 || t1 != t2 || ok1 != ok2 {
		t.Errorf("zero limits gave %d %d %v, default gave %d %d %v", f1, t1, ok1, f2, t2, ok2)
	}
}

// TestCompactLimitsUsesTheLimits compacts a 4-turn conversation, which the
// default limits would refuse, with min_turns 4 and keep_recent_turns 2.
func TestCompactLimitsUsesTheLimits(t *testing.T) {
	msgs := buildMessages(4, true)
	model := &FakeModel{
		onStream: func(_ context.Context, _ agent.Request, onEvent func(agent.Event)) error {
			onEvent(agent.Event{Type: agent.EventTextDelta, Text: "summary"})
			return nil
		},
	}
	if _, err := Compact(context.Background(), model, msgs, 1000); err == nil {
		t.Fatal("default Compact on 4 turns succeeded, want ErrNothingToCompact")
	}
	comp, err := CompactLimits(context.Background(), model, msgs, 1000, CompactionLimits{KeepRecentTurns: 2, MinTurns: 4})
	if err != nil {
		t.Fatalf("CompactLimits: %v", err)
	}
	if comp.From != 1 || comp.To != 5 {
		t.Fatalf("range %d-%d, want 1-5", comp.From, comp.To)
	}
}
