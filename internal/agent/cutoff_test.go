package agent

import (
	"context"
	"errors"
	"testing"
)

// cutOffText is the content every call of a cut-off message must get, written
// out here rather than read from the constant the agent uses.
const cutOffText = "not run: the reply was cut off at the output limit before this call was complete; send it again with smaller input, or split the work into smaller steps"

// twoCallRound is a model message with two read_file calls that ends with the
// given stop reason.
func twoCallRound(stop string) []Event {
	return []Event{
		callEnd("c1", "read_file", `{"path":"a.txt"}`),
		callEnd("c2", "read_file", `{}`),
		{Type: EventMessageDone, StopReason: stop},
	}
}

// TestMaxTokensMessageToolCallsAreNotInvoked runs Turn through its public entry
// point on a two-call message that stops at max_tokens, then a text round. No
// call reaches Invoke, both calls get the fixed error result in call order in
// one user message, the next request carries it, and the recorded sequence
// rebuilds the conversation. The same script with stop reason tool_use is the
// positive control: both calls are invoked and the results are the tool's.
func TestMaxTokensMessageToolCallsAreNotInvoked(t *testing.T) {
	h := newHarness(twoCallRound("max_tokens"), []Event{textEv("sent again"), msgDone()})
	h.mustTurn(t, "go")

	if n := len(h.tools.invoked); n != 0 {
		t.Fatalf("Invoke ran %d times on a cut-off message, want 0: %s", n, dump(h.tools.invoked))
	}
	results := h.message(t, 2)
	if results.Role != RoleUser || len(results.Content) != 2 {
		t.Fatalf("message 2 = %s, want a user message of two result blocks", dump(results))
	}
	for i, id := range []string{"c1", "c2"} {
		res := blockAt(t, results.Content, i).Result
		want := ResultBlock{CallID: id, Content: cutOffText, IsError: true, ErrorKind: "reply_cut_off"}
		expectEqual(t, "result "+id, res, &want)
	}
	if got := len(h.request(t, 1).Messages); got != 3 {
		t.Fatalf("second request carries %d messages, want user, assistant, results", got)
	}
	expectEqual(t, "second request results", h.request(t, 1).Messages[2], results)
	if last := h.message(t, 3); last.Role != RoleAssistant || blockAt(t, last.Content, 0).Text != "sent again" {
		t.Fatalf("message 3 = %s, want the model's text reply", dump(last))
	}
	expectRebuilds(t, h)

	ctl := newHarness(twoCallRound("tool_use"), []Event{textEv("done"), msgDone()})
	ctl.mustTurn(t, "go")
	if n := len(ctl.tools.invoked); n != 2 {
		t.Fatalf("control: Invoke ran %d times on a tool_use message, want 2", n)
	}
	if res := blockAt(t, ctl.message(t, 2).Content, 0).Result; res == nil || res.IsError || res.Content != "file body" {
		t.Fatalf("control: first result = %+v, want the tool's own", res)
	}
}

// TestCutOffRoundCountsTowardToolRounds scripts one more cut-off round than the
// round limit allows. Turn stops with ErrMaxTurnsExceeded after exactly that
// limit of requests; a round that did not count would reach the exhausted fake
// model instead, a different error.
func TestCutOffRoundCountsTowardToolRounds(t *testing.T) {
	turns := make([][]Event, defaultMaxToolRounds+1)
	for i := range turns {
		turns[i] = []Event{callEnd("c1", "read_file", `{}`), {Type: EventMessageDone, StopReason: "max_tokens"}}
	}
	h := newHarness(turns...)
	err := h.turn("go")
	if !errors.Is(err, ErrMaxTurnsExceeded) {
		t.Fatalf("err = %v, want ErrMaxTurnsExceeded", err)
	}
	if got := len(h.model.requests); got != defaultMaxToolRounds {
		t.Fatalf("model got %d requests, want %d", got, defaultMaxToolRounds)
	}
}

// TestCutOffRoundIsNotAHallucination scripts more consecutive cut-off rounds
// than the hallucination retries allow, each calling a tool name the registry
// does not have, then a text round. Turn returns nil: a cut-off round is
// answered before tool names are checked and does not consume the retries. The
// exhausts_after_two_retries case of TestHallucinatedToolNameSelfCorrects is
// the control that unknown names in tool_use messages do consume them.
func TestCutOffRoundIsNotAHallucination(t *testing.T) {
	var turns [][]Event
	for i := 0; i <= maxHallucinationRetries; i++ {
		turns = append(turns, []Event{callEnd("c1", "missing_tool", `{}`), {Type: EventMessageDone, StopReason: "max_tokens"}})
	}
	turns = append(turns, []Event{textEv("ok"), msgDone()})
	h := newHarness(turns...)
	if err := h.turn("go"); err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if n := len(h.tools.invoked); n != 0 {
		t.Fatalf("Invoke ran %d times, want 0", n)
	}
}

// unrunTools is a Tools that also implements UnrunReporter, recording what it
// is told.
type unrunTools struct {
	*fakeTools
	calls   []ToolCall
	results []ResultBlock
}

// Unrun implements UnrunReporter.
func (u *unrunTools) Unrun(_ context.Context, c ToolCall, r ResultBlock) {
	u.calls = append(u.calls, c)
	u.results = append(u.results, r)
}

// TestUnrunReporterGetsEachCutOffCall runs a two-call max_tokens message on a
// Tools that implements UnrunReporter. It is told of each call, in order, with
// the result block the conversation holds. The tool_use control tells it
// nothing, so the reports come from the cut-off path and not from every round.
func TestUnrunReporterGetsEachCutOffCall(t *testing.T) {
	h := newHarness(twoCallRound("max_tokens"), []Event{textEv("ok"), msgDone()})
	ut := &unrunTools{fakeTools: h.tools}
	h.agent.Tools = ut
	h.mustTurn(t, "go")

	if len(ut.calls) != 2 || ut.calls[0].ID != "c1" || ut.calls[1].ID != "c2" {
		t.Fatalf("Unrun calls = %s, want c1 then c2", dump(ut.calls))
	}
	if string(ut.calls[0].Input) != `{"path":"a.txt"}` {
		t.Fatalf("Unrun call 0 input = %s", ut.calls[0].Input)
	}
	for i := range ut.results {
		expectEqual(t, "reported result", &ut.results[i], h.message(t, 2).Content[i].Result)
	}

	ctl := newHarness(twoCallRound("tool_use"), []Event{textEv("ok"), msgDone()})
	cut := &unrunTools{fakeTools: ctl.tools}
	ctl.agent.Tools = cut
	ctl.mustTurn(t, "go")
	if len(cut.calls) != 0 {
		t.Fatalf("control: Unrun told of %d calls on a tool_use message", len(cut.calls))
	}
}
