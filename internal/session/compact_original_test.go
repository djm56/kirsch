package session

// Tests for amendment 109 (7): the summary message ends with the original task
// text (or the fixed line when that text is longer than originalTaskMaxChars),
// message 0 stays as it is, and a later compaction or a resumed session carries
// the text once. Every test calls Compact (or Resume after a recorded Compact);
// the one that calls renderMessagesForSummary says so in its name.

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
)

// originalTaskFirst and originalTaskSecond are message 0's two text blocks, so
// the join with "\n" is exercised.
const originalTaskFirst, originalTaskSecond = "ORIGINAL-TASK-LINE-ONE", "ORIGINAL-TASK-LINE-TWO"

// originalSuffix is what the summary must end with when message 0 holds the two
// blocks above.
const originalSuffix = "\n\n" + OriginalTaskLabel + "\n\n" + originalTaskFirst + "\n" + originalTaskSecond

// capturingModel replies with text and records every request it receives.
func capturingModel(reply string, reqs *[]agent.Request) *FakeModel {
	return &FakeModel{onStream: func(_ context.Context, req agent.Request, onEvent func(agent.Event)) error {
		*reqs = append(*reqs, req)
		onEvent(agent.Event{Type: agent.EventTextDelta, Text: reply})
		return nil
	}}
}

// originalTaskMessages is buildMessages(turns, false) with message 0 replaced
// by the two-block original task.
func originalTaskMessages(turns int) []agent.Message {
	msgs := buildMessages(turns, false)
	msgs[0] = agent.Message{Role: agent.RoleUser, Content: []agent.Block{
		{Kind: agent.BlockText, Text: originalTaskFirst},
		{Kind: agent.BlockText, Text: originalTaskSecond},
	}}
	return msgs
}

// requestText is the text of the single user message of a summary request.
func requestText(t *testing.T, req agent.Request) string {
	t.Helper()
	if len(req.Messages) != 1 || len(req.Messages[0].Content) != 1 {
		t.Fatalf("summary request has %d messages, want one with one block", len(req.Messages))
	}
	return req.Messages[0].Content[0].Text
}

// TestCompactSummaryEndsWithOriginalTaskVerbatim: the first compaction. The
// summary is the model's text, then the label, then message 0's text blocks
// joined with "\n"; the replacement message holds the same text; message 0 is
// unchanged. The mutant that appends nothing, and the mutant that joins the
// blocks with no separator, both fail the equality.
func TestCompactSummaryEndsWithOriginalTaskVerbatim(t *testing.T) {
	msgs := originalTaskMessages(7)
	// A deep copy: message 0 holds only text blocks (a string and nil pointers
	// each), so cloning the Content slice copies every block. A copy that shared
	// the slice would show an in-place edit of a block in both and miss it.
	before := msgs[0]
	before.Content = slices.Clone(msgs[0].Content)
	var reqs []agent.Request

	comp, err := Compact(context.Background(), capturingModel("MODEL-SUMMARY", &reqs), msgs, 1000)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}

	if want := "MODEL-SUMMARY" + originalSuffix; comp.Summary != want {
		t.Errorf("Summary = %q, want %q", comp.Summary, want)
	}
	if got := comp.Messages[comp.From].Content[0].Text; got != comp.Summary {
		t.Errorf("replacement message text = %q, want the Summary %q", got, comp.Summary)
	}
	if !reflect.DeepEqual(comp.Messages[0], before) || !reflect.DeepEqual(msgs[0], before) {
		t.Errorf("message 0 changed: compacted %+v, input %+v, want %+v", comp.Messages[0], msgs[0], before)
	}
}

// TestCompactWithoutTextInMessageZeroAppendsNothing: message 0 holds only a
// tool result, so there is no original text to append and no label either. The
// control is the case above, where the label is present.
func TestCompactWithoutTextInMessageZeroAppendsNothing(t *testing.T) {
	msgs := buildMessages(7, false)
	msgs[0] = resultMsg("x")
	var reqs []agent.Request

	comp, err := Compact(context.Background(), capturingModel("MODEL-SUMMARY", &reqs), msgs, 1000)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if comp.Summary != "MODEL-SUMMARY" {
		t.Errorf("Summary = %q, want the model's text alone", comp.Summary)
	}
}

// TestCompactTwiceCarriesOriginalTaskOnce: the second compaction. The first
// summary (ending with the original under the label) sits in the range the
// second compacts. The request must not carry the label or the original text,
// since message 0 is outside the range and the earlier suffix is dropped; the
// new summary carries each once. Controls: the request does carry the first
// summary's own text and a later turn's text, so it is not empty. The mutant
// that renders the earlier summary whole puts the original in the request and
// fails the count of zero.
func TestCompactTwiceCarriesOriginalTaskOnce(t *testing.T) {
	var reqs []agent.Request
	first, err := Compact(context.Background(), capturingModel("FIRST-SUMMARY", &reqs), originalTaskMessages(7), 1000)
	if err != nil {
		t.Fatalf("first Compact: %v", err)
	}

	// Later turns on top, enough for PlanCompaction to find a range again.
	msgs := append([]agent.Message(nil), first.Messages...)
	msgs = append(msgs, textMsg("LATER-TURN-A"), replyMsg("r"), textMsg("LATER-TURN-B"), replyMsg("r"))

	reqs = nil
	second, err := Compact(context.Background(), capturingModel("SECOND-SUMMARY", &reqs), msgs, 1000)
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if len(reqs) != 1 {
		t.Fatalf("second Compact sent %d requests, want 1", len(reqs))
	}

	got := requestText(t, reqs[0])
	if !strings.Contains(got, "FIRST-SUMMARY") {
		t.Fatalf("control: the second request lacks the first summary's text:\n%s", got)
	}
	if n := strings.Count(got, originalTaskFirst); n != 0 {
		t.Errorf("second request carries the original text %d times, want 0:\n%s", n, got)
	}
	if n := strings.Count(got, OriginalTaskLabel); n != 0 {
		t.Errorf("second request carries the label %d times, want 0:\n%s", n, got)
	}
	if want := "SECOND-SUMMARY" + originalSuffix; second.Summary != want {
		t.Errorf("second Summary = %q, want %q", second.Summary, want)
	}
	if n := strings.Count(second.Summary, originalTaskFirst); n != 1 {
		t.Errorf("second Summary carries the original %d times, want 1", n)
	}
	if n := strings.Count(second.Summary, OriginalTaskLabel); n != 1 {
		t.Errorf("second Summary carries the label %d times, want 1", n)
	}
}

// TestRenderMessagesForSummaryKeepsTextThatOnlyMentionsLabel calls
// renderMessagesForSummary directly, with each of the two suffix forms a
// conversation can have: the verbatim text and the fixed line. A block that ends
// with the whole suffix is shortened; a block that mentions the label but ends
// with different text, a block that ends with the other form's suffix, and a
// block with the suffix in the middle are rendered whole. They are the controls
// that the strip is not "cut at the label".
func TestRenderMessagesForSummaryKeepsTextThatOnlyMentionsLabel(t *testing.T) {
	verbatim := "\n\n" + OriginalTaskLabel + "\n\nTHE-TASK"
	fixed := "\n\n" + OriginalTaskLabel + "\n\n" + OriginalTaskTooLong
	cases := []struct {
		name, suffix, in, want string
	}{
		{"verbatim suffix is dropped", verbatim, "summary text" + verbatim, "summary text"},
		{"fixed-line suffix is dropped", fixed, "summary text" + fixed, "summary text"},
		{"label then other text is kept", verbatim, "see " + OriginalTaskLabel + "\n\nOTHER", "see " + OriginalTaskLabel + "\n\nOTHER"},
		{"the other form's suffix is kept (verbatim wanted)", verbatim, "summary text" + fixed, "summary text" + fixed},
		{"the other form's suffix is kept (fixed wanted)", fixed, "summary text" + verbatim, "summary text" + verbatim},
		{"suffix in the middle is kept", verbatim, "x" + verbatim + " and more", "x" + verbatim + " and more"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := renderMessagesForSummary([]agent.Message{replyMsg(tc.in)}, tc.suffix)
			if want := "\n--- Message 0 (assistant) ---\n" + tc.want + "\n"; got != want {
				t.Errorf("rendered %q, want %q", got, want)
			}
		})
	}
}

// TestResumeReplaysOriginalTaskOnce: Compact, record the Compaction in a real
// store and Resume it, with message 0 as one text block, which is how a first
// turn that succeeds writes it. The resumed summary message equals the live one
// and ends with the original once; compacting the resumed conversation again
// keeps it once. The live and resumed messages are compared with DeepEqual, so
// a summary recorded without the suffix fails. The multi-block message 0 that a
// failed first turn and its retry leave is
// TestResumeAfterFailedFirstTurnRetryKeepsOriginalOnce.
func TestResumeReplaysOriginalTaskOnce(t *testing.T) {
	msgs := originalTaskMessages(7)
	msgs[0] = textMsg(originalTaskFirst + "\n" + originalTaskSecond)
	var reqs []agent.Request
	comp, err := Compact(context.Background(), capturingModel("FIRST-SUMMARY", &reqs), msgs, 1000)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}

	path := filepath.Join(t.TempDir(), "session.jsonl")
	store, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, m := range msgs {
		store.Record(agent.RecordAppend, m)
	}
	store.RecordCompaction(comp.From, comp.To, comp.Summary)
	if err := store.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	conv, _, err := Resume(path)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if !reflect.DeepEqual(conv.Messages, comp.Messages) {
		t.Fatalf("resumed messages differ from the compacted ones:\nresumed  %+v\ncompacted %+v", conv.Messages, comp.Messages)
	}
	summaryMsg := conv.Messages[comp.From].Content[0].Text
	if !strings.HasSuffix(summaryMsg, originalSuffix) || strings.Count(summaryMsg, originalTaskFirst) != 1 {
		t.Errorf("resumed summary %q does not end with the original exactly once", summaryMsg)
	}

	resumed := append([]agent.Message(nil), conv.Messages...)
	resumed = append(resumed, textMsg("LATER-TURN-A"), replyMsg("r"), textMsg("LATER-TURN-B"), replyMsg("r"))
	reqs = nil
	again, err := Compact(context.Background(), capturingModel("SECOND-SUMMARY", &reqs), resumed, 1000)
	if err != nil {
		t.Fatalf("Compact after resume: %v", err)
	}
	if n := strings.Count(again.Summary, originalTaskFirst); n != 1 {
		t.Errorf("summary after resume and a second compaction carries the original %d times, want 1", n)
	}
	if n := strings.Count(requestText(t, reqs[0]), originalTaskFirst); n != 0 {
		t.Errorf("request after resume carries the original %d times, want 0", n)
	}
}

// recordConversation writes msgs to a new session store, records comp, flushes
// and closes it, and returns the log path. Message 0 goes in as its first block
// alone, then each further block as a RecordMerge: the sequence agent.addUserText
// writes (a RecordAppend of the first prompt, then a RecordMerge of the retry's
// text into that message). Every other message is a RecordAppend.
func recordConversation(t *testing.T, msgs []agent.Message, comp *Compaction) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	store, err := New(path)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	store.Record(agent.RecordAppend, agent.Message{Role: msgs[0].Role, Content: msgs[0].Content[:1]})
	for _, b := range msgs[0].Content[1:] {
		store.Record(agent.RecordMerge, agent.Message{Role: msgs[0].Role, Content: []agent.Block{b}})
	}
	for _, m := range msgs[1:] {
		store.Record(agent.RecordAppend, m)
	}
	store.RecordCompaction(comp.From, comp.To, comp.Summary)
	if err := store.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return path
}

// TestResumeAfterFailedFirstTurnRetryKeepsOriginalOnce is the realistic path to
// a message 0 with two text blocks: the first turn fails, the user submits
// again, agent.addUserText adds the new text to message 0 as a second block and
// records it as a RecordMerge, which encodeMerge writes as a second user.message
// line. Resume's mergeUserText then rebuilds two separate blocks, so the live
// and the resumed message 0 are the same message. (A single RecordAppend of a
// multi-block user message, encodeUserAppend, would concatenate the blocks with
// no separator; Kirsch does not write that for message 0.)
//
// The test compacts the live conversation, records it as above, resumes it, and
// checks that the resumed messages equal the live ones, that the resumed summary
// ends with the original once, and that a second compaction of the live
// conversation and of the resumed one give the same summary, with the original
// once and not in the summary request.
func TestResumeAfterFailedFirstTurnRetryKeepsOriginalOnce(t *testing.T) {
	msgs := originalTaskMessages(7) // message 0 holds the two blocks of a failed first turn and its retry
	var reqs []agent.Request
	comp, err := Compact(context.Background(), capturingModel("FIRST-SUMMARY", &reqs), msgs, 1000)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	path := recordConversation(t, msgs, comp)

	conv, _, err := Resume(path)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := len(conv.Messages[0].Content); got != 2 {
		t.Fatalf("control: resumed message 0 has %d blocks, want the 2 the live one has", got)
	}
	if !reflect.DeepEqual(conv.Messages, comp.Messages) {
		t.Fatalf("resumed messages differ from the compacted ones:\nresumed  %+v\ncompacted %+v", conv.Messages, comp.Messages)
	}
	if got := conv.Messages[comp.From].Content[0].Text; !strings.HasSuffix(got, originalSuffix) || strings.Count(got, originalTaskFirst) != 1 {
		t.Errorf("resumed summary %q does not end with the original exactly once", got)
	}

	later := []agent.Message{textMsg("LATER-TURN-A"), replyMsg("r"), textMsg("LATER-TURN-B"), replyMsg("r")}
	compactAgain := func(base []agent.Message) (*Compaction, string) {
		all := append(append([]agent.Message(nil), base...), later...)
		var reqs []agent.Request
		again, err := Compact(context.Background(), capturingModel("SECOND-SUMMARY", &reqs), all, 1000)
		if err != nil {
			t.Fatalf("second Compact: %v", err)
		}
		return again, requestText(t, reqs[0])
	}
	live, liveReq := compactAgain(comp.Messages)
	resumed, resumedReq := compactAgain(conv.Messages)

	if live.Summary != resumed.Summary {
		t.Errorf("second summaries differ:\nlive    %q\nresumed %q", live.Summary, resumed.Summary)
	}
	if want := "SECOND-SUMMARY" + originalSuffix; resumed.Summary != want {
		t.Errorf("second summary after resume = %q, want %q", resumed.Summary, want)
	}
	for name, req := range map[string]string{"live": liveReq, "resumed": resumedReq} {
		if !strings.Contains(req, "FIRST-SUMMARY") {
			t.Fatalf("control: the %s second request lacks the first summary's text", name)
		}
		if n := strings.Count(req, originalTaskFirst) + strings.Count(req, OriginalTaskLabel); n != 0 {
			t.Errorf("the %s second request carries the original or its label %d times, want 0:\n%s", name, n, req)
		}
	}
}

// longTaskMessages is buildMessages(turns, false) with message 0 replaced by
// one text block holding task.
func longTaskMessages(turns int, task string) []agent.Message {
	msgs := buildMessages(turns, false)
	msgs[0] = textMsg(task)
	return msgs
}

// TestCompactOriginalTaskBound: the bound of originalTaskMaxChars, in
// characters (runes). A task of exactly that many characters is repeated
// verbatim; one more gets the fixed line after the label and its text is not in
// the summary; message 0 is unchanged either way. The tasks are made of "é", two
// bytes each, so a bound counted in bytes would send the exact-length case to the
// fixed line, and the one-over case checks the other side.
func TestCompactOriginalTaskBound(t *testing.T) {
	for _, tc := range []struct {
		name  string
		chars int
		want  string // what follows the label
	}{
		{"exactly the bound is verbatim", originalTaskMaxChars, strings.Repeat("é", originalTaskMaxChars)},
		{"one over the bound gets the fixed line", originalTaskMaxChars + 1, OriginalTaskTooLong},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := strings.Repeat("é", tc.chars)
			msgs := longTaskMessages(7, task)
			var reqs []agent.Request

			comp, err := Compact(context.Background(), capturingModel("MODEL-SUMMARY", &reqs), msgs, 1000)
			if err != nil {
				t.Fatalf("Compact: %v", err)
			}

			if want := "MODEL-SUMMARY\n\n" + OriginalTaskLabel + "\n\n" + tc.want; comp.Summary != want {
				t.Errorf("Summary is %d bytes, want %d; it starts %q", len(comp.Summary), len(want), comp.Summary[:min(len(comp.Summary), 60)])
			}
			if got := msgs[0].Content[0].Text; got != task || len(msgs[0].Content) != 1 {
				t.Errorf("message 0 changed: %d blocks, %d bytes of text; want 1 block of %d bytes", len(msgs[0].Content), len(got), len(task))
			}
			if got := comp.Messages[0].Content[0].Text; got != task {
				t.Errorf("message 0 in the compacted conversation changed")
			}
		})
	}
}

// TestCompactTwiceCarriesFixedLineOnce: message 0 is over the bound. The second
// compaction's request carries neither the label nor the fixed line (the
// earlier summary's ending is left out), and its summary ends with the fixed
// line once. Control: the request has the first summary's own text. The mutant
// whose strip knows only the verbatim form leaves the fixed line in the request
// and fails the count of zero.
func TestCompactTwiceCarriesFixedLineOnce(t *testing.T) {
	task := strings.Repeat("x", originalTaskMaxChars+1)
	var reqs []agent.Request
	first, err := Compact(context.Background(), capturingModel("FIRST-SUMMARY", &reqs), longTaskMessages(7, task), 1000)
	if err != nil {
		t.Fatalf("first Compact: %v", err)
	}
	fixedSuffix := "\n\n" + OriginalTaskLabel + "\n\n" + OriginalTaskTooLong
	if !strings.HasSuffix(first.Summary, fixedSuffix) {
		t.Fatalf("control: the first summary does not end with the fixed line: %q", first.Summary[:min(len(first.Summary), 80)])
	}

	msgs := append([]agent.Message(nil), first.Messages...)
	msgs = append(msgs, textMsg("LATER-TURN-A"), replyMsg("r"), textMsg("LATER-TURN-B"), replyMsg("r"))
	reqs = nil
	second, err := Compact(context.Background(), capturingModel("SECOND-SUMMARY", &reqs), msgs, 1000)
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}

	got := requestText(t, reqs[0])
	if !strings.Contains(got, "FIRST-SUMMARY") {
		t.Fatalf("control: the second request lacks the first summary's text:\n%s", got)
	}
	if n := strings.Count(got, OriginalTaskTooLong) + strings.Count(got, OriginalTaskLabel); n != 0 {
		t.Errorf("second request carries the label or the fixed line %d times, want 0", n)
	}
	if want := "SECOND-SUMMARY" + fixedSuffix; second.Summary != want {
		t.Errorf("second Summary tail wrong: %q", second.Summary[max(0, len(second.Summary)-120):])
	}
	if n := strings.Count(second.Summary, OriginalTaskTooLong); n != 1 {
		t.Errorf("second Summary carries the fixed line %d times, want 1", n)
	}
}

// TestResumeReplaysFixedLine: message 0 is over the bound. Compact, record it
// and Resume it: the resumed messages equal the live ones, the resumed summary
// ends with the label and the fixed line once, and the long text is not in it.
func TestResumeReplaysFixedLine(t *testing.T) {
	task := strings.Repeat("x", originalTaskMaxChars+1)
	msgs := longTaskMessages(7, task)
	var reqs []agent.Request
	comp, err := Compact(context.Background(), capturingModel("FIRST-SUMMARY", &reqs), msgs, 1000)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	path := recordConversation(t, msgs, comp)

	conv, _, err := Resume(path)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if !reflect.DeepEqual(conv.Messages, comp.Messages) {
		t.Fatalf("resumed messages differ from the compacted ones")
	}
	got := conv.Messages[comp.From].Content[0].Text
	if want := "FIRST-SUMMARY\n\n" + OriginalTaskLabel + "\n\n" + OriginalTaskTooLong; got != want {
		t.Errorf("resumed summary = %q, want %q", got[:min(len(got), 120)], want)
	}
	if strings.Contains(got, task[:100]) {
		t.Error("the resumed summary carries the long original text")
	}
}
