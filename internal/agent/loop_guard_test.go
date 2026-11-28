package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// approvingTools is fakeTools that also implements LoopApprover. It records
// every question, the number of Invoke calls made when it was asked, and
// answers through the optional hooks.
type approvingTools struct {
	*fakeTools
	// answer gives the verdict for a question, by run length. Nil means reject.
	answer func(repeats int) bool
	// err, when set, is returned from ApproveLoop.
	err error
	// block, when set, makes ApproveLoop wait for ctx and return ctx.Err().
	block bool
	// onAsk runs at the start of ApproveLoop.
	onAsk func()

	askedIDs     []string
	askedRepeats []int
	invokedAtAsk []int
}

// ApproveLoop implements LoopApprover.
func (a *approvingTools) ApproveLoop(ctx context.Context, c ToolCall, repeats int) (bool, error) {
	a.askedIDs = append(a.askedIDs, c.ID)
	a.askedRepeats = append(a.askedRepeats, repeats)
	a.invokedAtAsk = append(a.invokedAtAsk, len(a.invoked))
	if a.onAsk != nil {
		a.onAsk()
	}
	if a.block {
		<-ctx.Done()
		return false, ctx.Err()
	}
	if a.err != nil {
		return false, a.err
	}
	return a.answer != nil && a.answer(repeats), nil
}

// loopText is the content a rejected call must get, written out here rather
// than read from the constant the agent uses.
const loopText = "not run: the user stopped this turn after the same call was repeated with the same input"

// loopInput is the input every identical call in these tests carries.
const loopInput = `{"path":"a.txt"}`

// loopHarness returns a harness whose Tools is an approvingTools answering
// answer, whose tools offer read_file (succeeds), bad (fails) and other
// (succeeds), and whose model replays turns.
func loopHarness(answer func(int) bool, turns ...[]Event) (*harness, *approvingTools) {
	h := newHarness(turns...)
	h.tools.specs = append(h.tools.specs,
		ToolSpec{Name: "bad", Description: "fails", InputSchema: json.RawMessage(`{"type":"object"}`)},
		ToolSpec{Name: "other", Description: "other", InputSchema: json.RawMessage(`{"type":"object"}`)})
	h.tools.results = map[string]ToolResult{
		"read_file": {OK: true, Content: "file body"},
		"bad":       {OK: false, Content: "bad failed", ErrorKind: "tool_input_invalid"},
		"other":     {OK: true, Content: "other body"},
	}
	ap := &approvingTools{fakeTools: h.tools, answer: answer}
	h.agent.Tools = ap
	return h, ap
}

// one is a model message with a single call; the id is given by the caller.
func one(id, name, input string) []Event {
	return []Event{callEnd(id, name, input), msgDone()}
}

// done is the closing text message of a script.
func done() []Event { return []Event{textEv("done"), msgDone()} }

func always(int) bool { return true }

// TestLoopThresholdValue pins the value of loopThreshold; the behaviour tests
// below use literal call counts, so this keeps the constant and them together.
func TestLoopThresholdValue(t *testing.T) {
	if loopThreshold != 3 {
		t.Fatalf("loopThreshold = %d, want 3", loopThreshold)
	}
}

// TestCallKey drives callKey directly: inputs that mean the same JSON value
// give the same key, and a different name, number spelling, array order or
// value gives a different key. Input that is not one valid JSON value is hashed
// as its raw bytes, so it differs when its bytes do.
func TestCallKey(t *testing.T) {
	key := func(name, input string) [32]byte {
		return callKey(ToolCall{Name: name, Input: json.RawMessage(input)})
	}
	same := []struct{ label, a, b string }{
		{"key order", `{"a":1,"b":2}`, `{"b":2,"a":1}`},
		{"whitespace", `{"a":1,"b":[1,2]}`, " {\n \"a\" : 1 ,\t\"b\" : [ 1 , 2 ] }\n"},
		{"nested key order", `{"o":{"x":1,"y":{"p":true,"q":null}},"z":"s"}`, `{"z":"s","o":{"y":{"q":null,"p":true},"x":1}}`},
		{"string escape", `{"a":"A"}`, `{"a":"A"}`},
		{"large integer exact", `{"n":12345678901234567890}`, `{ "n": 12345678901234567890 }`},
	}
	for _, c := range same {
		if key("t", c.a) != key("t", c.b) {
			t.Errorf("%s: %s and %s gave different keys", c.label, c.a, c.b)
		}
	}
	diff := []struct {
		label        string
		n1, a, n2, b string
	}{
		{"number spelling", "t", `{"n":1}`, "t", `{"n":1.0}`},
		{"large integers one apart", "t", `{"n":12345678901234567890}`, "t", `{"n":12345678901234567891}`},
		{"name", "t", `{"n":1}`, "u", `{"n":1}`},
		{"array order", "t", `[1,2]`, "t", `[2,1]`},
		{"value", "t", `{"n":1}`, "t", `{"n":2}`},
		{"invalid input, different bytes", "t", `{"n":`, "t", `{"n": `},
		{"invalid trailing data", "t", `{"n":1} x`, "t", `{"n":1}`},
	}
	for _, c := range diff {
		if key(c.n1, c.a) == key(c.n2, c.b) {
			t.Errorf("%s: (%s %s) and (%s %s) gave the same key", c.label, c.n1, c.a, c.n2, c.b)
		}
	}
	invalid := `{"n":`
	if key("t", invalid) != key("t", string([]byte(invalid))) {
		t.Error("invalid input hashed twice gave different keys")
	}
	if callKey(ToolCall{Name: "t"}) != callKey(ToolCall{Name: "t", Input: json.RawMessage{}}) {
		t.Error("nil and empty input gave different keys")
	}
}

// TestLoopThirdCallAsksBeforeRunning runs Turn on three one-call rounds with the
// same call. The third is put to the approver with repeats 3 before Invoke sees
// it, and on approval runs. The control is the first two calls, which are never
// asked about.
func TestLoopThirdCallAsksBeforeRunning(t *testing.T) {
	h, ap := loopHarness(always,
		one("c1", "read_file", loopInput), one("c2", "read_file", loopInput),
		one("c3", "read_file", loopInput), done())
	h.mustTurn(t, "go")

	expectEqual(t, "asked ids", ap.askedIDs, []string{"c3"})
	expectEqual(t, "asked repeats", ap.askedRepeats, []int{3})
	expectEqual(t, "invoked before the question", ap.invokedAtAsk, []int{2})
	if n := len(h.tools.invoked); n != 3 {
		t.Fatalf("Invoke ran %d times, want 3 (approved call runs)", n)
	}
	expectRebuilds(t, h)
}

// TestLoopCountsWithinOneMessage puts three identical calls in one assistant
// message; the third is asked about, with the first two already invoked.
func TestLoopCountsWithinOneMessage(t *testing.T) {
	h, ap := loopHarness(always, []Event{
		callEnd("c1", "read_file", loopInput),
		callEnd("c2", "read_file", loopInput),
		callEnd("c3", "read_file", loopInput),
		msgDone(),
	}, done())
	h.mustTurn(t, "go")
	expectEqual(t, "asked ids", ap.askedIDs, []string{"c3"})
	expectEqual(t, "invoked before the question", ap.invokedAtAsk, []int{2})
}

// TestLoopTwoIdenticalCallsAreNotAsked is the control for the threshold: two
// identical calls run without a question.
func TestLoopTwoIdenticalCallsAreNotAsked(t *testing.T) {
	h, ap := loopHarness(always,
		one("c1", "read_file", loopInput), one("c2", "read_file", loopInput), done())
	h.mustTurn(t, "go")
	if len(ap.askedIDs) != 0 || len(h.tools.invoked) != 2 {
		t.Fatalf("asked %v, invoked %d; want no question and 2 invocations", ap.askedIDs, len(h.tools.invoked))
	}
}

// TestLoopKeyIgnoresInputSpelling makes the third call with its keys reordered
// and respaced; it is still the third identical call and is asked about.
func TestLoopKeyIgnoresInputSpelling(t *testing.T) {
	h, ap := loopHarness(always,
		one("c1", "read_file", `{"path":"a.txt","n":1}`), one("c2", "read_file", `{"n":1,"path":"a.txt"}`),
		one("c3", "read_file", ` { "path" : "a.txt" , "n" : 1 } `), done())
	h.mustTurn(t, "go")
	expectEqual(t, "asked ids", ap.askedIDs, []string{"c3"})
}

// TestLoopNameIsPartOfKey makes the same input under two tool names; the run
// never reaches three of one name, so nobody is asked.
func TestLoopNameIsPartOfKey(t *testing.T) {
	h, ap := loopHarness(always,
		one("c1", "read_file", loopInput), one("c2", "other", loopInput),
		one("c3", "read_file", loopInput), one("c4", "other", loopInput), done())
	h.mustTurn(t, "go")
	if len(ap.askedIDs) != 0 || len(h.tools.invoked) != 4 {
		t.Fatalf("asked %v, invoked %d; want no question and 4 invocations", ap.askedIDs, len(h.tools.invoked))
	}
}

// TestLoopDifferentCallResetsRun interleaves a different call: a, a, b, a, a
// never makes three in a row, so nobody is asked.
func TestLoopDifferentCallResetsRun(t *testing.T) {
	h, ap := loopHarness(always,
		one("c1", "read_file", loopInput), one("c2", "read_file", loopInput),
		one("c3", "other", `{}`),
		one("c4", "read_file", loopInput), one("c5", "read_file", loopInput), done())
	h.mustTurn(t, "go")
	if len(ap.askedIDs) != 0 || len(h.tools.invoked) != 5 {
		t.Fatalf("asked %v, invoked %d; want no question and 5 invocations", ap.askedIDs, len(h.tools.invoked))
	}
}

// TestLoopApprovalRestartsRun makes the same call six times with approval: the
// questions come at the third and the sixth call and at no other, each with
// repeats 3. Fewer than three more calls after an approval ask nothing.
func TestLoopApprovalRestartsRun(t *testing.T) {
	var turns [][]Event
	for i := 1; i <= 6; i++ {
		turns = append(turns, one(fmt.Sprintf("c%d", i), "read_file", loopInput))
	}
	h, ap := loopHarness(always, append(turns, done())...)
	h.mustTurn(t, "go")
	expectEqual(t, "asked ids", ap.askedIDs, []string{"c3", "c6"})
	expectEqual(t, "asked repeats", ap.askedRepeats, []int{3, 3})
	if n := len(h.tools.invoked); n != 6 {
		t.Fatalf("Invoke ran %d times, want 6", n)
	}
}

// rejectScript is one message of four identical calls followed by a text round
// the turn must never reach.
func rejectScript() [][]Event {
	return [][]Event{{
		callEnd("c1", "read_file", loopInput),
		callEnd("c2", "read_file", loopInput),
		callEnd("c3", "read_file", loopInput),
		callEnd("c4", "read_file", loopInput),
		msgDone(),
	}, done()}
}

// checkRejected asserts the state after the rejection of c3 in rejectScript:
// two calls invoked, c3 rejected by the guard with the fixed text, c4 answered
// as skipped with the text that names loop_rejected (shortCircuitResult), the
// results appended as one message that answers every id, one model request, and
// a recorded sequence that rebuilds the conversation.
func checkRejected(t *testing.T, h *harness, err error) {
	t.Helper()
	if !errors.Is(err, ErrLoopRejected) {
		t.Fatalf("Turn error = %v, want ErrLoopRejected", err)
	}
	if n := len(h.tools.invoked); n != 2 {
		t.Fatalf("Invoke ran %d times, want 2 (c3 and c4 not run)", n)
	}
	if n := len(h.model.requests); n != 1 {
		t.Fatalf("model got %d requests, want 1", n)
	}
	if n := len(h.conv.Messages); n != 3 {
		t.Fatalf("conversation has %d messages, want user, assistant, results: %s", n, dump(h.conv.Messages))
	}
	want := []Block{
		{Kind: BlockToolResult, Result: &ResultBlock{CallID: "c1", Content: "file body"}},
		{Kind: BlockToolResult, Result: &ResultBlock{CallID: "c2", Content: "file body"}},
		{Kind: BlockToolResult, Result: &ResultBlock{CallID: "c3", Content: loopText, IsError: true, ErrorKind: "loop_rejected"}},
		{Kind: BlockToolResult, Result: &ResultBlock{
			CallID: "c4", Content: "not run: an earlier call in this message failed (loop_rejected)",
			IsError: true, ErrorKind: "cancelled",
		}},
	}
	expectEqual(t, "results message", h.message(t, 2).Content, want)
	expectRebuilds(t, h)
}

// TestLoopRejectStopsTheTurn rejects the third identical call: it is not run, it
// gets the loop_rejected result, the call after it is answered as skipped after
// a loop_rejected call, the results are appended and recorded, and Turn returns
// ErrLoopRejected.
func TestLoopRejectStopsTheTurn(t *testing.T) {
	h, ap := loopHarness(func(int) bool { return false }, rejectScript()...)
	err := h.turn("go")
	checkRejected(t, h, err)
	expectEqual(t, "asked ids", ap.askedIDs, []string{"c3"})
}

// TestLoopWithoutApproverRejects runs the same script on Tools that does not
// implement LoopApprover: the outcome is the rejection. The control is the same
// script with an approver that approves, which runs all four calls.
func TestLoopWithoutApproverRejects(t *testing.T) {
	h := newHarness(rejectScript()...)
	h.tools.results = map[string]ToolResult{"read_file": {OK: true, Content: "file body"}}
	err := h.turn("go")
	checkRejected(t, h, err)

	ctl, _ := loopHarness(always, rejectScript()...)
	ctl.mustTurn(t, "go")
	if n := len(ctl.tools.invoked); n != 4 {
		t.Fatalf("control: Invoke ran %d times with an approving approver, want 4", n)
	}
}

// TestLoopApproverErrorIsCancellation makes ApproveLoop return an error while
// the context is live: c3 gets the bare cancelled result, c4 the skipped-call
// text naming cancelled (shortCircuitResult), the results are appended, and Turn
// returns the approver's error and not ErrLoopRejected.
//
// TestLoopContextCancelledWhileAsking is the other side: there the approval
// fails because the context ended, and c4 keeps the bare cancelled.
func TestLoopApproverErrorIsCancellation(t *testing.T) {
	h, ap := loopHarness(always, rejectScript()...)
	boom := errors.New("boom")
	ap.err = boom
	err := h.turn("go")
	if !errors.Is(err, boom) || errors.Is(err, ErrLoopRejected) {
		t.Fatalf("Turn error = %v, want the approver's error and not ErrLoopRejected", err)
	}
	if !errors.Is(err, errLoopApproval) {
		t.Fatalf("Turn error = %v, want it to wrap errLoopApproval as well", err)
	}
	if strings.Contains(err.Error(), "\n") {
		t.Fatalf("Turn error %q spans more than one line", err.Error())
	}
	if n := len(h.tools.invoked); n != 2 {
		t.Fatalf("Invoke ran %d times, want 2", n)
	}
	want := []Block{
		{Kind: BlockToolResult, Result: &ResultBlock{CallID: "c1", Content: "file body"}},
		{Kind: BlockToolResult, Result: &ResultBlock{CallID: "c2", Content: "file body"}},
		{Kind: BlockToolResult, Result: &ResultBlock{CallID: "c3", Content: "cancelled", IsError: true, ErrorKind: "cancelled"}},
		{Kind: BlockToolResult, Result: &ResultBlock{
			CallID: "c4", Content: "not run: an earlier call in this message failed (cancelled)",
			IsError: true, ErrorKind: "cancelled",
		}},
	}
	if len(h.conv.Messages) != 3 {
		t.Fatalf("conversation has %d messages, want 3: %s", len(h.conv.Messages), dump(h.conv.Messages))
	}
	expectEqual(t, "results message", h.message(t, 2).Content, want)
	expectRebuilds(t, h)
}

// TestLoopContextCancelledWhileAsking cancels the context while ApproveLoop
// waits: Turn returns context.Canceled, c3 and c4 both get the bare cancelled
// result (a context cancel, not a skipped call), and the results are appended.
func TestLoopContextCancelledWhileAsking(t *testing.T) {
	h, ap := loopHarness(always, rejectScript()...)
	ctx, cancel := context.WithCancel(context.Background())
	ap.block = true
	ap.onAsk = cancel
	err := h.agent.Turn(ctx, h.conv, "go", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Turn error = %v, want context.Canceled", err)
	}
	if len(h.conv.Messages) != 3 {
		t.Fatalf("conversation has %d messages, want 3: %s", len(h.conv.Messages), dump(h.conv.Messages))
	}
	res := h.message(t, 2).Content
	for i, id := range []string{"c3", "c4"} {
		got := blockAt(t, res, 2+i).Result
		want := ResultBlock{CallID: id, Content: "cancelled", IsError: true, ErrorKind: "cancelled"}
		expectEqual(t, "result "+id, got, &want)
	}
}

// TestLoopStateDoesNotCarryAcrossTurns runs two Turns on one Agent: the first
// makes two identical calls, the second three. Only the third call of the
// second Turn is asked about; had the first Turn's run carried over, the first
// call of the second would be.
func TestLoopStateDoesNotCarryAcrossTurns(t *testing.T) {
	h, ap := loopHarness(always,
		one("c1", "read_file", loopInput), one("c2", "read_file", loopInput), done(),
		one("c3", "read_file", loopInput), one("c4", "read_file", loopInput),
		one("c5", "read_file", loopInput), done())
	h.mustTurn(t, "first")
	h.mustTurn(t, "second")
	expectEqual(t, "asked ids", ap.askedIDs, []string{"c5"})
}

// TestLoopCountsCutOffCalls checks that calls of a cut-off message, answered
// without running, still count: cut-off calls c1 and c2 then the same call in a
// tool_use message makes c3 the call that is asked about.
func TestLoopCountsCutOffCalls(t *testing.T) {
	cut := func(id string) []Event {
		return []Event{callEnd(id, "read_file", loopInput), {Type: EventMessageDone, StopReason: "max_tokens"}}
	}
	h, ap := loopHarness(always, cut("c1"), cut("c2"), one("c3", "read_file", loopInput), done())
	h.mustTurn(t, "go")
	expectEqual(t, "asked ids", ap.askedIDs, []string{"c3"})
	expectEqual(t, "asked repeats", ap.askedRepeats, []int{3})
	if n := len(h.tools.invoked); n != 1 {
		t.Fatalf("Invoke ran %d times, want 1 (only c3)", n)
	}
}

// TestLoopAsksWhenRunOvershootsThreshold notes three identical cut-off calls,
// which are never asked about, then the same call as a known call: the run is
// then longer than loopThreshold and the call is still asked about, with the
// whole run length.
func TestLoopAsksWhenRunOvershootsThreshold(t *testing.T) {
	cut := func(id string) []Event {
		return []Event{callEnd(id, "read_file", loopInput), {Type: EventMessageDone, StopReason: "max_tokens"}}
	}
	h, ap := loopHarness(always, cut("c1"), cut("c2"), cut("c3"), one("c4", "read_file", loopInput), done())
	h.mustTurn(t, "go")
	expectEqual(t, "asked ids", ap.askedIDs, []string{"c4"})
	expectEqual(t, "asked repeats", ap.askedRepeats, []int{4})
	if n := len(h.tools.invoked); n != 1 {
		t.Fatalf("Invoke ran %d times, want 1 (only c4)", n)
	}
}

// TestLoopNeverAsksAboutCutOffMessage puts three identical calls in one cut-off
// message: none runs, and nobody is asked. The control is the same message with
// stop reason tool_use, which asks at the third call.
func TestLoopNeverAsksAboutCutOffMessage(t *testing.T) {
	msg := func(stop string) []Event {
		return []Event{
			callEnd("c1", "read_file", loopInput), callEnd("c2", "read_file", loopInput),
			callEnd("c3", "read_file", loopInput),
			{Type: EventMessageDone, StopReason: stop},
		}
	}
	h, ap := loopHarness(always, msg("max_tokens"), done())
	h.mustTurn(t, "go")
	if len(ap.askedIDs) != 0 || len(h.tools.invoked) != 0 {
		t.Fatalf("asked %v, invoked %d; want neither", ap.askedIDs, len(h.tools.invoked))
	}
	ctl, cap := loopHarness(always, msg("tool_use"), done())
	ctl.mustTurn(t, "go")
	expectEqual(t, "control asked ids", cap.askedIDs, []string{"c3"})
}

// TestLoopCountsUnknownToolCall checks that an unknown-tool call counts as a
// call: a, a, unknown, a is not three in a row, so nobody is asked. The
// control is a, a, a, which asks.
func TestLoopCountsUnknownToolCall(t *testing.T) {
	h, ap := loopHarness(always,
		one("c1", "read_file", loopInput), one("c2", "read_file", loopInput),
		one("c3", "nosuch", `{}`), one("c4", "read_file", loopInput), done())
	h.mustTurn(t, "go")
	if len(ap.askedIDs) != 0 || len(h.tools.invoked) != 3 {
		t.Fatalf("asked %v, invoked %d; want no question and 3 invocations", ap.askedIDs, len(h.tools.invoked))
	}
	ctl, cap := loopHarness(always,
		one("c1", "read_file", loopInput), one("c2", "read_file", loopInput),
		one("c3", "read_file", loopInput), done())
	ctl.mustTurn(t, "go")
	expectEqual(t, "control asked ids", cap.askedIDs, []string{"c3"})
}

// TestLoopNeverAsksAboutUnknownTool repeats an unknown-tool call until the
// hallucination limit ends the turn: the approver is not asked. The control is
// the same calls with a known tool, which asks at the third.
func TestLoopNeverAsksAboutUnknownTool(t *testing.T) {
	h, ap := loopHarness(always,
		one("c1", "nosuch", `{}`), one("c2", "nosuch", `{}`), one("c3", "nosuch", `{}`), done())
	err := h.turn("go")
	if !errors.Is(err, ErrToolNameHallucination) {
		t.Fatalf("Turn error = %v, want ErrToolNameHallucination", err)
	}
	if len(ap.askedIDs) != 0 {
		t.Fatalf("asked %v about an unknown tool, want no question", ap.askedIDs)
	}
	// Control: the same script with a known tool is asked about at its third
	// call, so the absence above is the guard's doing and not a harness that
	// never asks.
	ctl, cap := loopHarness(always,
		one("c1", "read_file", loopInput), one("c2", "read_file", loopInput), one("c3", "read_file", loopInput), done())
	ctl.mustTurn(t, "go")
	expectEqual(t, "control asked ids", cap.askedIDs, []string{"c3"})
}

// TestLoopCountsCallsSkippedAfterFailure makes a message of a failing call then
// two identical calls that are skipped, then the same call in the next round:
// the skipped calls count, so the next-round call is the third and is asked
// about.
func TestLoopCountsCallsSkippedAfterFailure(t *testing.T) {
	h, ap := loopHarness(always, []Event{
		callEnd("c1", "bad", `{}`),
		callEnd("c2", "read_file", loopInput),
		callEnd("c3", "read_file", loopInput),
		msgDone(),
	}, one("c4", "read_file", loopInput), done())
	h.mustTurn(t, "go")
	expectEqual(t, "asked ids", ap.askedIDs, []string{"c4"})
	expectEqual(t, "asked repeats", ap.askedRepeats, []int{3})
	if n := len(h.tools.invoked); n != 2 {
		t.Fatalf("Invoke ran %d times, want 2 (bad and c4)", n)
	}
}

// TestLoopCountsCallsAfterUnknownTool makes a message of an unknown call then
// two identical known calls, which are answered as cancelled without running,
// then the same known call in the next round: the two cancelled calls count,
// so the next-round call is the third and is asked about. The unknown call
// differs from them, so it only starts a run of its own.
func TestLoopCountsCallsAfterUnknownTool(t *testing.T) {
	h, ap := loopHarness(always, []Event{
		callEnd("c1", "nosuch", `{}`),
		callEnd("c2", "read_file", loopInput),
		callEnd("c3", "read_file", loopInput),
		msgDone(),
	}, one("c4", "read_file", loopInput), done())
	h.mustTurn(t, "go")
	expectEqual(t, "asked ids", ap.askedIDs, []string{"c4"})
	expectEqual(t, "asked repeats", ap.askedRepeats, []int{3})
	if n := len(h.tools.invoked); n != 1 {
		t.Fatalf("Invoke ran %d times, want 1 (c4 only)", n)
	}
}
