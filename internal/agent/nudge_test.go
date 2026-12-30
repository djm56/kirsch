package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// ---------------------------------------------------------------------------
// Verify-before-done nudge (m8-d8, step 4a): the agent half. The App half, which
// decides what an applied patch and a command that ran are, is tested where it
// lives. These tests drive the tracker by hand, as the App will.
// ---------------------------------------------------------------------------

// newNudgeHarness returns a harness whose Agent holds a fresh VerifyTracker, and
// that tracker. The model replays turns.
func newNudgeHarness(turns ...[]Event) (*harness, *VerifyTracker) {
	h := newHarness(turns...)
	v := &VerifyTracker{}
	h.agent.Verify = v
	return h, v
}

// nudgesIn returns the EventNudge events of evs, in order.
func nudgesIn(evs []Event) []Event {
	var out []Event
	for _, ev := range evs {
		if ev.Type == EventNudge {
			out = append(out, ev)
		}
	}
	return out
}

// nudgesOfTurn runs one Turn that must succeed and returns the nudges that Turn
// emitted, leaving the ones of earlier Turns out.
func (h *harness) nudgesOfTurn(t *testing.T, text string) []Event {
	t.Helper()
	before := len(h.emitted)
	h.mustTurn(t, text)
	return nudgesIn(h.emitted[before:])
}

// textReply is a model message of one text block and no tool calls.
func textReply(s string) []Event { return []Event{textEv(s), msgDone()} }

// expectPending fails the test unless v has a nudge due for want patches. It
// spends the nudge.
func expectPending(t *testing.T, label string, v *VerifyTracker, want int) {
	t.Helper()
	n, ok := v.Take()
	if !ok || n != want {
		t.Fatalf("%s: Take() = (%d, %v), want (%d, true)", label, n, ok, want)
	}
}

// expectNothingDue fails the test when v has a nudge due.
func expectNothingDue(t *testing.T, label string, v *VerifyTracker) {
	t.Helper()
	if n, ok := v.Take(); ok {
		t.Fatalf("%s: Take() = (%d, true), want nothing due", label, n)
	}
}

// TestNudgeAtTextOnlyEnd: with a patch pending, a model message of text and no
// tool calls ends the Turn with exactly one EventNudge carrying the count, after
// the message's own events and its usage, and the nudge is spent. The conversation
// and the Recorder do not hold it. The control is every other way a Turn can end:
// none of them emits a nudge or spends it, so a check that ignored how the Turn
// ended would fail the table. A nil emit has nowhere to send it, so it is not
// spent either.
func TestNudgeAtTextOnlyEnd(t *testing.T) {
	t.Run("text_only_end_nudges_once", func(t *testing.T) {
		done := Event{Type: EventMessageDone, Usage: &Usage{InputTokens: 1}}
		h, v := newNudgeHarness([]Event{textEv("all "), textEv("done"), done})
		v.PatchApplied()
		h.mustTurn(t, "go")

		want := []Event{
			textEv("all "), textEv("done"), done,
			usageEv(Usage{InputTokens: 1}),
			{Type: EventNudge, Patches: 1},
		}
		expectEqual(t, "emitted events", h.emitted, want)
		expectNothingDue(t, "after the nudge", v)
		if got := len(h.conv.Messages); got != 2 {
			t.Fatalf("conversation has %d messages, want 2 (user, assistant): %s", got, dump(h.conv.Messages))
		}
		if got := len(h.rec.entries); got != 2 {
			t.Fatalf("Recorder saw %d entries, want 2: %s", got, dump(h.rec.entries))
		}
	})

	t.Run("patch_count_is_carried", func(t *testing.T) {
		h, v := newNudgeHarness(textReply("done"))
		v.PatchApplied()
		v.PatchApplied()
		v.PatchApplied()
		got := h.nudgesOfTurn(t, "go")
		expectEqual(t, "nudges", got, []Event{{Type: EventNudge, Patches: 3}})
	})

	t.Run("after_a_tool_round", func(t *testing.T) {
		// The check is at the Turn's end, not at the first message: a patch applied
		// by the tool round of this same Turn is pending when the text arrives.
		h, v := newNudgeHarness(
			[]Event{callEnd("c1", "read_file", `{}`), msgDone()},
			textReply("done"),
		)
		h.tools.onInvoke = func(*ToolCall) { v.PatchApplied() }
		got := h.nudgesOfTurn(t, "go")
		expectEqual(t, "nudges", got, []Event{{Type: EventNudge, Patches: 1}})
	})

	t.Run("nil_emit_is_not_spent", func(t *testing.T) {
		h, v := newNudgeHarness(textReply("done"))
		v.PatchApplied()
		if err := h.agent.Turn(context.Background(), h.conv, "go", nil); err != nil {
			t.Fatalf("Turn with nil emit: %v", err)
		}
		expectPending(t, "after a Turn with no emit", v, 1)
	})

	// Every Turn below fails or is stopped before a model message ends it. The
	// patch is pending throughout, so a nudge here could only come from a check
	// that ignored how the Turn ended.
	cancelMidTool := func(t *testing.T, h *harness) error {
		blocker := make(chan struct{})
		t.Cleanup(func() { close(blocker) })
		h.tools.blockUntil = blocker
		h.tools.holdThroughCancel = true // only the agent's own ctx.Done answers
		ctx, cancel := context.WithCancel(context.Background())
		h.tools.onInvoke = func(*ToolCall) { cancel() }
		return h.agent.Turn(ctx, h.conv, "go", func(ev Event) { h.emitted = append(h.emitted, ev) })
	}
	sameCall := func(id string) []Event { return []Event{callEnd(id, "read_file", `{"path":"a.txt"}`), msgDone()} }

	cases := []struct {
		name    string
		turns   [][]Event
		limits  *TurnLimits
		run     func(t *testing.T, h *harness) error // nil means h.turn("go")
		wantErr error                                // nil means any error
	}{
		{
			name:    "max_tool_rounds",
			turns:   [][]Event{sameCall("c1")},
			limits:  &TurnLimits{MaxToolRounds: 1},
			wantErr: ErrMaxTurnsExceeded,
		},
		{
			name:  "stream_error_event",
			turns: [][]Event{{textEv("partial"), errEv(errors.New("boom"))}},
		},
		{
			name:    "protocol_error",
			turns:   [][]Event{{textEv("no message done")}},
			wantErr: ErrStreamProtocol,
		},
		{
			name:    "cancel_mid_tool",
			turns:   [][]Event{sameCall("c1"), textReply("never reached")},
			run:     cancelMidTool,
			wantErr: context.Canceled,
		},
		{
			// The third identical call is held and, with no approver, rejected.
			name:    "rejected_loop",
			turns:   [][]Event{sameCall("c1"), sameCall("c2"), sameCall("c3")},
			wantErr: ErrLoopRejected,
		},
		{
			name: "hallucination_retries_used_up",
			turns: [][]Event{
				{callEnd("c1", "missing_a", `{}`), msgDone()},
				{callEnd("c2", "missing_b", `{}`), msgDone()},
				{callEnd("c3", "missing_c", `{}`), msgDone()},
			},
			wantErr: ErrToolNameHallucination,
		},
	}
	for _, c := range cases {
		t.Run("no_nudge_on_"+c.name, func(t *testing.T) {
			h, v := newNudgeHarness(c.turns...)
			h.agent.Limits = c.limits
			v.PatchApplied()
			run := c.run
			if run == nil {
				run = func(_ *testing.T, h *harness) error { return h.turn("go") }
			}
			err := run(t, h)
			if err == nil {
				t.Fatal("Turn returned nil, want an error")
			}
			if c.wantErr != nil && !errors.Is(err, c.wantErr) {
				t.Fatalf("Turn error = %v, want %v", err, c.wantErr)
			}
			if got := nudgesIn(h.emitted); len(got) != 0 {
				t.Fatalf("a Turn that failed emitted %d nudge(s): %s", len(got), dump(got))
			}
			expectPending(t, "after a failed Turn", v, 1)
		})
	}
}

// TestNudgeNeedsAnAppliedPatch: a text-only end with no patch pending emits no
// nudge. The control is the same end with one PatchApplied call, which does.
func TestNudgeNeedsAnAppliedPatch(t *testing.T) {
	for _, patched := range []bool{false, true} {
		t.Run(fmt.Sprintf("patched_%v", patched), func(t *testing.T) {
			h, v := newNudgeHarness(textReply("done"))
			if patched {
				v.PatchApplied()
			}
			got := h.nudgesOfTurn(t, "go")
			if patched && len(got) != 1 {
				t.Fatalf("control: nudges = %s, want one", dump(got))
			}
			if !patched && len(got) != 0 {
				t.Fatalf("nudges = %s, want none with no patch applied", dump(got))
			}
		})
	}
}

// TestNudgeNilVerifyIsUnchanged: an Agent with no tracker behaves as it did before
// the field existed. It emits exactly the model's events and the usage event, never
// a nudge, and a tracker that holds a pending patch but is not attached is not
// read. The control is the same Turn with the tracker attached, which nudges.
func TestNudgeNilVerifyIsUnchanged(t *testing.T) {
	events := []Event{textEv("do"), textEv("ne"), {Type: EventMessageDone, Usage: &Usage{InputTokens: 1}}}
	want := append(append([]Event{}, events...), usageEv(Usage{InputTokens: 1}))

	pending := &VerifyTracker{}
	pending.PatchApplied()

	h := newHarness(events)
	if h.agent.Verify != nil {
		t.Fatal("newHarness set Verify; this test needs it nil")
	}
	h.mustTurn(t, "go")
	expectEqual(t, "emitted events", h.emitted, want)
	expectPending(t, "tracker that was never attached", pending, 1)

	attached := newHarness(events)
	control := &VerifyTracker{}
	control.PatchApplied()
	attached.agent.Verify = control
	attached.mustTurn(t, "go")
	expectEqual(t, "control: emitted events", attached.emitted, append(append([]Event{}, want...), Event{Type: EventNudge, Patches: 1}))
}

// TestNudgeClearedByCommand: CommandRan clears what is pending, so the sequences
// patch, command, text-only end nudges not at all, and patch, command, patch,
// text-only end nudges once. The controls are the sequences with no command in
// them, which do nudge. Each row's steps are applied to one tracker; a "text" step
// runs a Turn and records how many nudges it emitted and with what count.
func TestNudgeClearedByCommand(t *testing.T) {
	cases := []struct {
		name  string
		steps []string
		want  []int // the Patches of the nudge each "text" step emitted; 0 means none
	}{
		{"patch_command_text", []string{"patch", "command", "text"}, []int{0}},
		{"patch_command_patch_text", []string{"patch", "command", "patch", "text"}, []int{1}},
		{"patch_patch_command_text", []string{"patch", "patch", "command", "text"}, []int{0}},
		{"control_patch_text", []string{"patch", "text"}, []int{1}},
		{"control_two_patches_text", []string{"patch", "patch", "text"}, []int{2}},
		{"control_command_patch_text", []string{"command", "patch", "text"}, []int{1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			texts := 0
			for _, s := range c.steps {
				if s == "text" {
					texts++
				}
			}
			turns := make([][]Event, texts)
			for i := range turns {
				turns[i] = textReply("done")
			}
			h, v := newNudgeHarness(turns...)

			var got []int
			for _, s := range c.steps {
				switch s {
				case "patch":
					v.PatchApplied()
				case "command":
					v.CommandRan()
				case "text":
					n := h.nudgesOfTurn(t, "go")
					switch len(n) {
					case 0:
						got = append(got, 0)
					case 1:
						got = append(got, n[0].Patches)
					default:
						t.Fatalf("one Turn emitted %d nudges", len(n))
					}
				}
			}
			expectEqual(t, "nudge counts per text-only end", got, c.want)
		})
	}
}

// TestNudgeOncePerStretch: one nudge per stretch of patches. patch, text, text,
// patch, text nudges at the first and the third text-only end and not the second;
// a new applied patch re-arms it. A reader of Take that nudged at every end, or
// one that never re-armed, fails this.
func TestNudgeOncePerStretch(t *testing.T) {
	h, v := newNudgeHarness(textReply("one"), textReply("two"), textReply("three"))
	v.PatchApplied()
	got := []int{len(h.nudgesOfTurn(t, "a"))}
	got = append(got, len(h.nudgesOfTurn(t, "b")))
	v.PatchApplied()
	third := h.nudgesOfTurn(t, "c")
	got = append(got, len(third))
	expectEqual(t, "nudges at the three text-only ends", got, []int{1, 0, 1})
	// The re-armed nudge counts both patches: the first stretch is not forgotten
	// by being nudged, only by a command (or a reset).
	expectEqual(t, "third nudge", third, []Event{{Type: EventNudge, Patches: 2}})
}

// TestNudgeNotOnCutOffOrThinkingOnly: a message cut off at the output limit did not
// claim to be done, and a message with no text (thinking only, or blank text) says
// nothing to verify. Neither nudges, and neither spends the nudge: a later clean
// end still nudges. The control is the same text with a normal stop reason, which
// nudges.
func TestNudgeNotOnCutOffOrThinkingOnly(t *testing.T) {
	cutOff := []Event{textEv("partial answer"), {Type: EventMessageDone, StopReason: StopMaxTokens}}
	thinkingOnly := []Event{thinkDelta("hmm"), thinkDone(Thinking{Text: "hmm", Signature: "s"}), msgDone()}
	blankText := []Event{textEv(" \n\t "), msgDone()}

	for _, c := range []struct {
		name   string
		events []Event
	}{
		{"cut_off_at_max_tokens", cutOff},
		{"thinking_only", thinkingOnly},
		{"blank_text_only", blankText},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, v := newNudgeHarness(c.events, textReply("a clean end"))
			v.PatchApplied()
			if got := h.nudgesOfTurn(t, "first"); len(got) != 0 {
				t.Fatalf("nudges = %s, want none", dump(got))
			}
			// Not spent: the next clean end still nudges.
			got := h.nudgesOfTurn(t, "second")
			expectEqual(t, "nudges of the later clean end", got, []Event{{Type: EventNudge, Patches: 1}})
		})
	}

	t.Run("control_same_text_normal_stop", func(t *testing.T) {
		normal := []Event{textEv("partial answer"), {Type: EventMessageDone, StopReason: "end_turn"}}
		h, v := newNudgeHarness(normal)
		v.PatchApplied()
		expectEqual(t, "nudges", h.nudgesOfTurn(t, "go"), []Event{{Type: EventNudge, Patches: 1}})
	})

	t.Run("thinking_then_text_nudges", func(t *testing.T) {
		both := []Event{thinkDelta("hmm"), thinkDone(Thinking{Text: "hmm", Signature: "s"}), textEv("done"), msgDone()}
		h, v := newNudgeHarness(both)
		v.PatchApplied()
		expectEqual(t, "nudges", h.nudgesOfTurn(t, "go"), []Event{{Type: EventNudge, Patches: 1}})
	})
}

// TestEventTypeString pins the name of every EventType, EventNudge included, and
// the fallback for a value no constant names. A new constant belongs in this
// table: the last row, EventNudge + 1, fails the day a constant takes that value,
// which is the reminder to list the new constant above it.
func TestEventTypeString(t *testing.T) {
	rows := []struct {
		e    EventType
		want string
	}{
		{EventTextDelta, "EventTextDelta"},
		{EventThinkingDelta, "EventThinkingDelta"},
		{EventThinkingDone, "EventThinkingDone"},
		{EventToolCallStart, "EventToolCallStart"},
		{EventToolCallDelta, "EventToolCallDelta"},
		{EventToolCallEnd, "EventToolCallEnd"},
		{EventMessageDone, "EventMessageDone"},
		{EventError, "EventError"},
		{EventUsage, "EventUsage"},
		{EventNudge, "EventNudge"},
		{EventType(-1), "EventUnknown"},
		{EventNudge + 1, "EventUnknown"},
	}
	for _, r := range rows {
		if got := r.e.String(); got != r.want {
			t.Errorf("EventType(%d).String() = %q, want %q", int(r.e), got, r.want)
		}
	}
}

// TestVerifyTrackerNilReceiver: every method is a no-op on a nil *VerifyTracker and
// Take returns 0, false, so an App built without a tracker cannot panic in the
// executor. Control: a real tracker given the same calls does report a nudge, so
// the test can tell a no-op from a tracker that is simply never due.
func TestVerifyTrackerNilReceiver(t *testing.T) {
	var v *VerifyTracker
	v.PatchApplied()
	v.CommandRan()
	v.Reset()
	if n, ok := v.Take(); n != 0 || ok {
		t.Errorf("nil Take = %d, %v, want 0, false", n, ok)
	}

	var real VerifyTracker
	real.PatchApplied()
	if n, ok := real.Take(); n != 1 || !ok {
		t.Errorf("control: a real tracker Take = %d, %v, want 1, true", n, ok)
	}
}

// TestVerifyTrackerConcurrent: the tracker is safe under -race and keeps exact
// state. The sequential rows pin what each method does; the concurrent rows check
// that no patch is lost, that one stretch yields exactly one nudge however many
// callers ask, and that a mix of every method is race-free.
func TestVerifyTrackerConcurrent(t *testing.T) {
	t.Run("sequence", func(t *testing.T) {
		var v VerifyTracker
		expectNothingDue(t, "zero value", &v)
		v.PatchApplied()
		v.PatchApplied()
		expectPending(t, "two patches", &v, 2)
		expectNothingDue(t, "second Take of a stretch", &v)
		v.PatchApplied()
		expectPending(t, "a new patch re-arms", &v, 3)
		v.CommandRan()
		expectNothingDue(t, "after CommandRan", &v)
		v.PatchApplied()
		v.Reset()
		expectNothingDue(t, "after Reset", &v)
		v.PatchApplied()
		expectPending(t, "a patch after Reset starts a new count", &v, 1)
	})

	t.Run("no_patch_is_lost", func(t *testing.T) {
		const workers, each = 8, 250
		var v VerifyTracker
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < each; i++ {
					v.PatchApplied()
				}
			}()
		}
		wg.Wait()
		expectPending(t, "after concurrent patches", &v, workers*each)
	})

	t.Run("one_nudge_per_stretch", func(t *testing.T) {
		const askers = 32
		var v VerifyTracker
		v.PatchApplied()
		var wg sync.WaitGroup
		var mu sync.Mutex
		granted := 0
		for i := 0; i < askers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, ok := v.Take(); ok {
					mu.Lock()
					granted++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if granted != 1 {
			t.Fatalf("%d callers were granted the nudge of one stretch, want exactly 1", granted)
		}
	})

	t.Run("mixed_operations", func(t *testing.T) {
		var v VerifyTracker
		var wg sync.WaitGroup
		for w := 0; w < 8; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 200; i++ {
					switch (w + i) % 4 {
					case 0:
						v.PatchApplied()
					case 1:
						v.CommandRan()
					case 2:
						if n, ok := v.Take(); ok && n < 1 {
							t.Errorf("Take granted a nudge for %d patches", n)
						} else if !ok && n != 0 {
							t.Errorf("Take refused with a count of %d", n)
						}
					default:
						v.Reset()
					}
				}
			}()
		}
		wg.Wait()
	})
}
