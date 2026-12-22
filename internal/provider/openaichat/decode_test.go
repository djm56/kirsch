package openaichat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/provider"
)

const (
	lmstudio = "../../../testdata/probe/lmstudio/2026-12-22T0913Z/qwen_qwen3.5-9b"
	opencode = "../../../testdata/probe/opencode-chat/2026-12-22T0919Z/minimax-m3.1-flash"
	ollama   = "../../../testdata/probe/ollama/constructed/qwen3_8b"
)

// decodeString decodes an SSE string with a background context.
func decodeString(t *testing.T, sse string) ([]provider.StreamEvent, error) {
	t.Helper()
	var evs []provider.StreamEvent
	err := Decode(context.Background(), strings.NewReader(sse), func(e provider.StreamEvent) { evs = append(evs, e) })
	return evs, err
}

// decodeFile decodes a recorded stream.
func decodeFile(t *testing.T, path string) ([]provider.StreamEvent, error) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return decodeString(t, string(b))
}

// types lists the event types, comma separated.
func types(evs []provider.StreamEvent) string {
	var s []string
	for _, e := range evs {
		s = append(s, e.Type.String())
	}
	return strings.Join(s, ",")
}

// join concatenates the Text of every event of type typ.
func join(evs []provider.StreamEvent, typ provider.EventType) string {
	var sb strings.Builder
	for _, e := range evs {
		if e.Type == typ {
			sb.WriteString(e.Text)
		}
	}
	return sb.String()
}

// count returns how many events have type typ.
func count(evs []provider.StreamEvent, typ provider.EventType) int {
	n := 0
	for _, e := range evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}

// ofType returns the events of type typ.
func ofType(evs []provider.StreamEvent, typ provider.EventType) []provider.StreamEvent {
	var out []provider.StreamEvent
	for _, e := range evs {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

// q JSON-quotes a string.
func q(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// dc is a chunk with the given delta JSON and no finish_reason.
func dc(delta string) string {
	return `data: {"choices":[{"index":0,"delta":` + delta + `}]}` + "\n\n"
}

// txt is a content chunk.
func txt(s string) string { return dc(`{"content":` + q(s) + `}`) }

// rsn is a reasoning_content chunk.
func rsn(s string) string { return dc(`{"reasoning_content":` + q(s) + `}`) }

// fin is a finish_reason chunk with an empty delta.
func fin(reason string) string {
	return `data: {"choices":[{"index":0,"delta":{},"finish_reason":` + q(reason) + `}]}` + "\n\n"
}

// use is a usage-only chunk with an empty choices list, the OpenCode shape.
func use(prompt, completion, cached int) string {
	return fmt.Sprintf(`data: {"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"prompt_tokens_details":{"cached_tokens":%d}}}`+"\n\n",
		prompt, completion, cached)
}

// call is a tool call fragment chunk. id and name may be empty (omitted).
func call(index int, id, name, args string) string {
	f := ""
	if name != "" {
		f += `"name":` + q(name) + `,`
	}
	f += `"arguments":` + q(args)
	idp := ""
	if id != "" {
		idp = `"id":` + q(id) + `,"type":"function",`
	}
	return dc(fmt.Sprintf(`{"tool_calls":[{"index":%d,%s"function":{%s}}]}`, index, idp, f))
}

const done = "data: [DONE]\n\n"

// last returns the final event.
func last(t *testing.T, evs []provider.StreamEvent) provider.StreamEvent {
	t.Helper()
	if len(evs) == 0 {
		t.Fatal("no events")
	}
	return evs[len(evs)-1]
}

// mustFail checks the stream failed with exactly one EventError, as the last
// event, equal to the returned error, with no MessageDone.
func mustFail(t *testing.T, evs []provider.StreamEvent, err error) error {
	t.Helper()
	if err == nil {
		t.Fatalf("no error; events %s", types(evs))
	}
	if n := count(evs, provider.EventError); n != 1 || last(t, evs).Type != provider.EventError || last(t, evs).Err != err {
		t.Fatalf("want one trailing EventError == %v; events %s", err, types(evs))
	}
	if count(evs, provider.EventMessageDone) != 0 {
		t.Fatalf("MessageDone after failure: %s", types(evs))
	}
	return err
}

// mustSucceed checks the stream succeeded with MessageDone as the only and last
// event of its kind, and returns it.
func mustSucceed(t *testing.T, evs []provider.StreamEvent, err error) provider.StreamEvent {
	t.Helper()
	if err != nil {
		t.Fatalf("error %v; events %s", err, types(evs))
	}
	if count(evs, provider.EventMessageDone) != 1 || last(t, evs).Type != provider.EventMessageDone || last(t, evs).Usage == nil {
		t.Fatalf("want one trailing MessageDone with usage; events %s", types(evs))
	}
	if count(evs, provider.EventError) != 0 {
		t.Fatalf("EventError in a successful stream: %s", types(evs))
	}
	return last(t, evs)
}

// TestDecodeRecordings decodes every recorded 200 stream, LM Studio and OpenCode
// Go, and checks its shape against the recording's README and usage chunk.
// Lengths are in bytes: summary.json's reasoning_len and text_len are byte
// counts (LM Studio C3's reasoning has a three-byte character).
func TestDecodeRecordings(t *testing.T) {
	cases := []struct {
		file       string
		stop       provider.StopReason
		usage      provider.Usage
		thinkChars int // bytes; -1 not checked
		textChars  int // bytes
		tool       bool
	}{
		{lmstudio + "/C1-text.sse", provider.StopEndTurn, provider.Usage{InputTokens: 17, OutputTokens: 149}, 581, 6, false},
		{lmstudio + "/C2-tool-call.sse", provider.StopToolUse, provider.Usage{InputTokens: 286, OutputTokens: 66}, -1, 2, true},
		{lmstudio + "/C3-reasoning.sse", provider.StopEndTurn, provider.Usage{InputTokens: 23, OutputTokens: 440}, 1029, 5, false},
		// C4 is a normal stream cut off by max_tokens: all reasoning, no text.
		{lmstudio + "/C4-error.sse", provider.StopMaxTokens, provider.Usage{InputTokens: 17, OutputTokens: 256}, 1064, 0, false},
		// prompt_tokens 209 includes 128 cached, so 81 are input.
		{opencode + "/C1-text.sse", provider.StopEndTurn, provider.Usage{InputTokens: 81, OutputTokens: 14, CacheReadTokens: 128}, 46, 4, false},
		{opencode + "/C2-tool-call.sse", provider.StopToolUse, provider.Usage{InputTokens: 318, OutputTokens: 38, CacheReadTokens: 128}, 0, 37, true},
		{opencode + "/C3-reasoning.sse", provider.StopEndTurn, provider.Usage{InputTokens: 85, OutputTokens: 16, CacheReadTokens: 128}, 32, 3, false},
	}
	for _, c := range cases {
		t.Run(filepath.Base(filepath.Dir(c.file))+"/"+filepath.Base(c.file), func(t *testing.T) {
			evs, err := decodeFile(t, c.file)
			md := mustSucceed(t, evs, err)
			if md.StopReason != c.stop || *md.Usage != c.usage {
				t.Errorf("done = %v %+v, want %v %+v", md.StopReason, *md.Usage, c.stop, c.usage)
			}
			think, text := join(evs, provider.EventThinkingDelta), join(evs, provider.EventTextDelta)
			if c.thinkChars >= 0 && len(think) != c.thinkChars {
				t.Errorf("thinking = %d bytes, want %d", len(think), c.thinkChars)
			}
			if len(text) != c.textChars {
				t.Errorf("text = %d bytes, want %d", len(text), c.textChars)
			}
			if strings.Contains(think+text, "think>") {
				t.Errorf("tag text leaked: %q %q", think, text)
			}
			// Thinking ends once, before any text or tool call, with the whole
			// text and no continuation data (O33).
			dones := ofType(evs, provider.EventThinkingDone)
			if think == "" {
				if len(dones) != 0 {
					t.Errorf("ThinkingDone without thinking")
				}
			} else {
				if len(dones) != 1 {
					t.Fatalf("%d ThinkingDone, want 1: %s", len(dones), types(evs))
				}
				th := dones[0].Thinking
				if th == nil || th.Text != think || th.Signature != "" || th.Data != "" || th.Redacted {
					t.Errorf("ThinkingDone = %+v", th)
				}
				seen := false
				for _, e := range evs {
					if e.Type == provider.EventThinkingDone {
						seen = true
					}
					if (e.Type == provider.EventTextDelta || e.Type == provider.EventToolCallStart) && !seen {
						t.Errorf("%v before ThinkingDone", e.Type)
					}
				}
			}
			ends := ofType(evs, provider.EventToolCallEnd)
			if !c.tool {
				if len(ends) != 0 || count(evs, provider.EventToolCallStart) != 0 {
					t.Errorf("unexpected tool call: %s", types(evs))
				}
				return
			}
			starts := ofType(evs, provider.EventToolCallStart)
			if len(starts) != 1 || len(ends) != 1 {
				t.Fatalf("want one tool call: %s", types(evs))
			}
			tc := ends[0].ToolCall
			if tc.Name != "read_file" || string(tc.Input) != `{"path":"README.md"}` || tc.ID == "" ||
				starts[0].ToolCall.ID != tc.ID || starts[0].ToolCall.Name != "read_file" || starts[0].ToolCall.Input != nil {
				t.Errorf("start %+v end %+v input %s", starts[0].ToolCall, tc, tc.Input)
			}
			if join(evs, provider.EventToolCallDelta) != `{"path":"README.md"}` {
				t.Errorf("deltas = %q", join(evs, provider.EventToolCallDelta))
			}
		})
	}
}

// TestDecodeRecordedToolIDs: the two servers' id forms both pass through as is.
func TestDecodeRecordedToolIDs(t *testing.T) {
	for file, want := range map[string]string{
		lmstudio + "/C2-tool-call.sse": "806930231",
		opencode + "/C2-tool-call.sse": "call_01a29d0c425b74c98889621e",
	} {
		evs, err := decodeFile(t, file)
		mustSucceed(t, evs, err)
		if got := ofType(evs, provider.EventToolCallEnd)[0].ToolCall.ID; got != want {
			t.Errorf("%s: id = %q, want %q", file, got, want)
		}
	}
}

// TestDecodeOllamaConstructed: the constructed Ollama streams have no [DONE], no
// finish_reason and no usage, and are only partly trusted (D-m7-d1-ollama-partial).
// They must decode without a panic and give C1's text. Nothing is asserted about
// how they end, beyond that the decoder reports exactly one outcome. The missing
// id and the early end are covered on synthetic streams (TestToolMissingIDOrName,
// TestEOFBeforeFinish).
func TestDecodeOllamaConstructed(t *testing.T) {
	for _, name := range []string{"C1-text.sse", "C2-tool-call.sse", "C3-reasoning.sse"} {
		evs, err := decodeFile(t, filepath.Join(ollama, name))
		if (err == nil) != (count(evs, provider.EventMessageDone) == 1) || count(evs, provider.EventError)+count(evs, provider.EventMessageDone) != 1 {
			t.Errorf("%s: err %v, events %s", name, err, types(evs))
		}
		if name == "C1-text.sse" {
			if got := join(evs, provider.EventTextDelta); got != "PLACEHOLDER PLACEHOLDER" {
				t.Errorf("%s: text = %q", name, got)
			}
		}
	}
}

// TestThinkTagSplitEverywhere: <think>..</think> decodes the same however the
// content is cut into chunks, including a cut inside either tag.
func TestThinkTagSplitEverywhere(t *testing.T) {
	const content = "<think>weigh it</think>answer"
	var splits [][]string
	for i := 0; i <= len(content); i++ {
		splits = append(splits, []string{content[:i], content[i:]})
	}
	var chars []string
	for _, r := range content {
		chars = append(chars, string(r))
	}
	splits = append(splits, chars)
	for _, parts := range splits {
		sse := ""
		for _, p := range parts {
			sse += txt(p)
		}
		evs, err := decodeString(t, sse+fin("stop")+done)
		mustSucceed(t, evs, err)
		if join(evs, provider.EventThinkingDelta) != "weigh it" || join(evs, provider.EventTextDelta) != "answer" {
			t.Fatalf("split %q: thinking %q text %q", parts, join(evs, provider.EventThinkingDelta), join(evs, provider.EventTextDelta))
		}
		dones := ofType(evs, provider.EventThinkingDone)
		if len(dones) != 1 || dones[0].Thinking.Text != "weigh it" {
			t.Fatalf("split %q: ThinkingDone %+v", parts, dones)
		}
		// The thinking ends before the first text.
		seenDone := false
		for _, e := range evs {
			if e.Type == provider.EventThinkingDone {
				seenDone = true
			}
			if e.Type == provider.EventTextDelta && !seenDone {
				t.Fatalf("split %q: text before ThinkingDone", parts)
			}
		}
	}
}

// TestThinkTagLeadingWhitespaceAndNoText: whitespace before <think> is dropped,
// and an empty block gives no thinking at all.
func TestThinkTagLeadingWhitespaceAndNoText(t *testing.T) {
	evs, err := decodeString(t, txt("\n <think>a</think>\n\nhi")+fin("stop")+done)
	mustSucceed(t, evs, err)
	if join(evs, provider.EventThinkingDelta) != "a" || join(evs, provider.EventTextDelta) != "\n\nhi" {
		t.Errorf("events %s thinking %q text %q", types(evs), join(evs, provider.EventThinkingDelta), join(evs, provider.EventTextDelta))
	}
	evs, err = decodeString(t, txt("<think></think>hi")+fin("stop")+done)
	mustSucceed(t, evs, err)
	if types(evs) != "EventTextDelta,EventMessageDone" {
		t.Errorf("empty block: %s", types(evs))
	}
}

// TestThinkUnterminated: a <think> that never closes is all thinking, held tail
// included, and ends at finish.
func TestThinkUnterminated(t *testing.T) {
	evs, err := decodeString(t, txt("<think>still going</th")+fin("length")+done)
	md := mustSucceed(t, evs, err)
	if join(evs, provider.EventThinkingDelta) != "still going</th" || md.StopReason != provider.StopMaxTokens {
		t.Errorf("thinking %q stop %v", join(evs, provider.EventThinkingDelta), md.StopReason)
	}
	if got := ofType(evs, provider.EventThinkingDone); len(got) != 1 || got[0].Thinking.Text != "still going</th" {
		t.Errorf("ThinkingDone %+v", got)
	}
}

// TestBareCloseTagIsText: a </think> with no opening <think> is plain text, in
// every chunking, and nothing becomes thinking.
func TestBareCloseTagIsText(t *testing.T) {
	const content = "Let me think.</think>\n\nThe answer is 4."
	for i := 0; i <= len(content); i++ {
		evs, err := decodeString(t, txt(content[:i])+txt(content[i:])+fin("stop")+done)
		mustSucceed(t, evs, err)
		if got := join(evs, provider.EventTextDelta); got != content || count(evs, provider.EventThinkingDelta)+count(evs, provider.EventThinkingDone) != 0 {
			t.Fatalf("cut %d: text %q events %s", i, got, types(evs))
		}
	}
}

// TestTextIsNotHeldBack: ordinary text is emitted as it arrives, chunk for chunk,
// not at the end of the message. Only whitespace or a possible start of <think>
// is held, and it is released the moment it cannot be the tag.
func TestTextIsNotHeldBack(t *testing.T) {
	for name, tc := range map[string]struct {
		sse  string
		want string
	}{
		"plain chunks":        {txt("Hello ") + txt("world") + fin("stop") + done, "EventTextDelta,EventTextDelta,EventMessageDone"},
		"tag-like then plain": {txt("<thi") + txt("s is text") + txt(" more") + fin("stop") + done, "EventTextDelta,EventTextDelta,EventMessageDone"},
		"whitespace held":     {txt("  ") + txt("hi") + txt("!") + fin("stop") + done, "EventTextDelta,EventTextDelta,EventMessageDone"},
	} {
		evs, err := decodeString(t, tc.sse)
		mustSucceed(t, evs, err)
		if got := types(evs); got != tc.want {
			t.Errorf("%s: events = %s, want %s", name, got, tc.want)
		}
	}
	// A mid-stream view: the first chunk is out before the second is read.
	var seen int
	pr := txt("Hello ") + txt("world")
	_ = Decode(context.Background(), strings.NewReader(pr), func(e provider.StreamEvent) {
		if e.Type == provider.EventTextDelta {
			seen++
		}
	})
	if seen != 2 {
		t.Errorf("text deltas before the end of the stream = %d, want 2", seen)
	}
}

// TestThinkTagMustOpenTheContent: a <think> that does not open the content is
// text, and so is everything after it, even a matching </think>.
func TestThinkTagMustOpenTheContent(t *testing.T) {
	const content = "ab <think>x</think>y"
	evs, err := decodeString(t, txt(content[:3])+txt(content[3:])+fin("stop")+done)
	mustSucceed(t, evs, err)
	if got := join(evs, provider.EventTextDelta); got != content || count(evs, provider.EventThinkingDelta) != 0 {
		t.Errorf("text %q events %s", got, types(evs))
	}
}

// TestLeadWhitespaceHoldIsBounded: many whitespace-only chunks up to the cap
// still leave room for <think>, and whitespace past the cap is released as text.
func TestLeadWhitespaceHoldIsBounded(t *testing.T) {
	var within string
	for i := 0; i < maxLeadWhitespace; i++ {
		within += txt(" ")
	}
	evs, err := decodeString(t, within+txt("<think>a</think>b")+fin("stop")+done)
	mustSucceed(t, evs, err)
	if join(evs, provider.EventThinkingDelta) != "a" || join(evs, provider.EventTextDelta) != "b" {
		t.Errorf("within the cap: thinking %q text %q", join(evs, provider.EventThinkingDelta), join(evs, provider.EventTextDelta))
	}

	over := within + txt(" ") + txt("<think>a</think>b")
	evs, err = decodeString(t, over+fin("stop")+done)
	mustSucceed(t, evs, err)
	want := strings.Repeat(" ", maxLeadWhitespace+1) + "<think>a</think>b"
	if got := join(evs, provider.EventTextDelta); got != want || count(evs, provider.EventThinkingDelta) != 0 {
		t.Errorf("past the cap: text %q events %s", got, types(evs))
	}
	// The whitespace went out as soon as the cap was passed, before the tag arrived.
	first := ofType(evs, provider.EventTextDelta)
	if len(first) == 0 || first[0].Text != strings.Repeat(" ", maxLeadWhitespace+1) {
		t.Errorf("first text delta %+v, want the whitespace alone", first)
	}
}

// TestLeadReleasedBeforeToolCall: lead text is text, and comes out before the call.
func TestLeadReleasedBeforeToolCall(t *testing.T) {
	evs, err := decodeString(t, txt("I'll read it.")+call(0, "c1", "read_file", `{}`)+fin("tool_calls")+done)
	mustSucceed(t, evs, err)
	if got := types(evs); got != "EventTextDelta,EventToolCallStart,EventToolCallDelta,EventToolCallEnd,EventMessageDone" {
		t.Errorf("events = %s", got)
	}
}

// TestTagLikeTextStaysText: text that only looks like a tag is never swallowed.
func TestTagLikeTextStaysText(t *testing.T) {
	for _, s := range []string{
		"<thinking>not a tag</thinking>",
		"< think>spaced</ think>",
		"<THINK>upper</THINK>",
		"<think >attr",
		"a <thi",
		"<",
		"<think",
	} {
		evs, err := decodeString(t, txt(s)+fin("stop")+done)
		mustSucceed(t, evs, err)
		if got := join(evs, provider.EventTextDelta); got != s || count(evs, provider.EventThinkingDelta) != 0 {
			t.Errorf("%q: text %q, events %s", s, got, types(evs))
		}
	}
	// The same when the text is split so that a tag-like prefix straddles chunks.
	evs, err := decodeString(t, txt("<thi")+txt("nking> hmm")+fin("stop")+done)
	mustSucceed(t, evs, err)
	if got := join(evs, provider.EventTextDelta); got != "<thinking> hmm" {
		t.Errorf("split lookalike: %q", got)
	}
}

// TestTagsAfterTheLeadAreText: once the start of the message is settled, a tag in
// the text is text, whether the message began with reasoning_content or with a
// whole think block.
func TestTagsAfterTheLeadAreText(t *testing.T) {
	evs, err := decodeString(t, rsn("hm")+txt("Use <think> and </think> tags.")+fin("stop")+done)
	mustSucceed(t, evs, err)
	if got := join(evs, provider.EventTextDelta); got != "Use <think> and </think> tags." {
		t.Errorf("after reasoning_content: %q", got)
	}
	evs, err = decodeString(t, txt("<think>a</think>say <think>b</think> too")+fin("stop")+done)
	mustSucceed(t, evs, err)
	if join(evs, provider.EventThinkingDelta) != "a" || join(evs, provider.EventTextDelta) != "say <think>b</think> too" {
		t.Errorf("after a block: thinking %q text %q", join(evs, provider.EventThinkingDelta), join(evs, provider.EventTextDelta))
	}
}

// TestReasoningContent: reasoning_content is thinking, ends at the first text,
// and a second run of reasoning is a second block.
func TestReasoningContent(t *testing.T) {
	evs, err := decodeString(t, rsn("a")+rsn("b")+txt("x")+rsn("c")+fin("stop")+done)
	mustSucceed(t, evs, err)
	want := "EventThinkingDelta,EventThinkingDelta,EventThinkingDone,EventTextDelta,EventThinkingDelta,EventThinkingDone,EventMessageDone"
	if got := types(evs); got != want {
		t.Fatalf("events = %s", got)
	}
	dones := ofType(evs, provider.EventThinkingDone)
	if dones[0].Thinking.Text != "ab" || dones[1].Thinking.Text != "c" {
		t.Errorf("blocks %q %q", dones[0].Thinking.Text, dones[1].Thinking.Text)
	}
}

// TestReasoningField: delta.reasoning (vLLM's documented field; no recording
// shows it, so these streams are synthetic) is thinking. When a delta carries
// both fields, reasoning_content is used and reasoning is ignored, so the text is
// not doubled.
func TestReasoningField(t *testing.T) {
	// Different values, so choosing the wrong field, or both, fails the test.
	both := dc(`{"reasoning_content":"RC","reasoning":"R"}`)
	for name, tc := range map[string]struct {
		sse, think, text string
	}{
		"reasoning only":         {dc(`{"reasoning":"a"}`) + dc(`{"reasoning":"b"}`) + fin("stop") + done, "ab", ""},
		"both in one delta":      {both + both + fin("stop") + done, "RCRC", ""},
		"reasoning then content": {dc(`{"reasoning":"hm"}`) + txt("hi") + fin("stop") + done, "hm", "hi"},
	} {
		evs, err := decodeString(t, tc.sse)
		mustSucceed(t, evs, err)
		if join(evs, provider.EventThinkingDelta) != tc.think || join(evs, provider.EventTextDelta) != tc.text {
			t.Errorf("%s: thinking %q text %q, want %q %q", name, join(evs, provider.EventThinkingDelta), join(evs, provider.EventTextDelta), tc.think, tc.text)
		}
		dones := ofType(evs, provider.EventThinkingDone)
		if len(dones) != 1 || dones[0].Thinking.Text != tc.think {
			t.Errorf("%s: ThinkingDone %+v", name, dones)
		}
	}
}

// TestToolArgumentFragments: arguments split into single characters join into
// one valid input, delivered once, at finish_reason.
func TestToolArgumentFragments(t *testing.T) {
	const args = `{"path":"a/b.txt","n":12}`
	sse := call(0, "c1", "read_file", "")
	for _, r := range args {
		sse += call(0, "", "", string(r))
	}
	evs, err := decodeString(t, sse+fin("tool_calls")+use(10, 5, 0)+done)
	md := mustSucceed(t, evs, err)
	if md.StopReason != provider.StopToolUse {
		t.Errorf("stop = %v", md.StopReason)
	}
	ends := ofType(evs, provider.EventToolCallEnd)
	if len(ends) != 1 || string(ends[0].ToolCall.Input) != args || ends[0].ToolCall.ID != "c1" || ends[0].ToolCall.Name != "read_file" {
		t.Fatalf("ends = %+v", ends)
	}
	if join(evs, provider.EventToolCallDelta) != args || count(evs, provider.EventToolCallDelta) != len(args) {
		t.Errorf("deltas %d %q", count(evs, provider.EventToolCallDelta), join(evs, provider.EventToolCallDelta))
	}
	if json.Valid(ends[0].ToolCall.Input) == false {
		t.Error("input is not valid JSON")
	}
}

// TestToolArgumentsNotParsedBeforeFinish: arguments that are already valid JSON
// after the first fragment are not taken as the whole input. Here the fragments
// join into invalid JSON, so a decoder that parsed early would deliver a call.
func TestToolArgumentsNotParsedBeforeFinish(t *testing.T) {
	evs, err := decodeString(t, call(0, "c1", "f", `{"a":1}`)+call(0, "", "", `{"b":2}`)+fin("tool_calls")+done)
	mustFail(t, evs, err)
	if count(evs, provider.EventToolCallEnd) != 0 || !strings.Contains(err.Error(), "not valid JSON") {
		t.Errorf("events %s error %v", types(evs), err)
	}
}

// TestToolIDAndNameArriveLate: a call whose id comes in a later fragment starts
// when it arrives, and the earlier arguments are delivered then.
func TestToolIDAndNameArriveLate(t *testing.T) {
	sse := call(0, "", "", `{"a"`) + call(0, "c9", "", `:1}`) + call(0, "", "f", "")
	evs, err := decodeString(t, sse+fin("tool_calls")+done)
	mustSucceed(t, evs, err)
	if got := types(evs); got != "EventToolCallStart,EventToolCallDelta,EventToolCallEnd,EventMessageDone" {
		t.Fatalf("events = %s", got)
	}
	if evs[0].ToolCall.ID != "c9" || evs[0].ToolCall.Name != "f" || evs[1].Text != `{"a":1}` || string(evs[2].ToolCall.Input) != `{"a":1}` {
		t.Errorf("events %+v %+v %+v", evs[0], evs[1], evs[2])
	}
}

// TestParallelToolCalls: two calls interleaved by index each get their own input.
func TestParallelToolCalls(t *testing.T) {
	sse := call(0, "c0", "read_file", "") + call(1, "c1", "grep", "") +
		call(0, "", "", `{"path":`) + call(1, "", "", `{"re":"x`) +
		call(0, "", "", `"a"}`) + call(1, "", "", `y"}`)
	evs, err := decodeString(t, sse+fin("tool_calls")+done)
	mustSucceed(t, evs, err)
	ends := ofType(evs, provider.EventToolCallEnd)
	if len(ends) != 2 {
		t.Fatalf("events = %s", types(evs))
	}
	if a := ends[0].ToolCall; a.ID != "c0" || a.Name != "read_file" || string(a.Input) != `{"path":"a"}` {
		t.Errorf("first = %+v %s", a, a.Input)
	}
	if b := ends[1].ToolCall; b.ID != "c1" || b.Name != "grep" || string(b.Input) != `{"re":"xy"}` {
		t.Errorf("second = %+v %s", b, b.Input)
	}
	// Both are delivered after the finish_reason chunk, not as each completes.
	for i, e := range evs {
		if e.Type == provider.EventToolCallEnd && count(evs[:i], provider.EventToolCallDelta) != 4 {
			t.Errorf("ToolCallEnd before all deltas: %s", types(evs))
		}
	}
}

// TestToolInvalidJSONAtFinish: arguments that are not a JSON object fail the
// stream and deliver no call, at any finish_reason other than the output limit.
func TestToolInvalidJSONAtFinish(t *testing.T) {
	for _, tc := range []struct{ args, finish string }{
		{`{"path":"RE`, "tool_calls"},
		{`{"path":"RE`, "stop"},
		{`not json`, "tool_calls"},
		{`[1,2]`, "tool_calls"},
		{`null`, "tool_calls"},
		{`"x"`, "tool_calls"},
	} {
		evs, err := decodeString(t, call(0, "c1", "f", tc.args)+fin(tc.finish)+done)
		mustFail(t, evs, err)
		if count(evs, provider.EventToolCallEnd) != 0 || !strings.Contains(err.Error(), `"c1"`) {
			t.Errorf("%q/%s: events %s error %v", tc.args, tc.finish, types(evs), err)
		}
	}
}

// TestToolCutByLengthIsSalvaged: a call cut off at finish_reason "length" closes
// with Input {} and the stream finishes with StopMaxTokens and its usage. A
// complete call in the same message keeps its input.
func TestToolCutByLengthIsSalvaged(t *testing.T) {
	for _, args := range []string{`{"path":"RE`, `not json`, `[1,2]`} {
		sse := call(0, "c0", "ok", `{"a":1}`) + call(1, "c1", "f", args) + fin("length") + use(10, 5, 0) + done
		evs, err := decodeString(t, sse)
		md := mustSucceed(t, evs, err)
		if md.StopReason != provider.StopMaxTokens || *md.Usage != (provider.Usage{InputTokens: 10, OutputTokens: 5}) {
			t.Errorf("%q: done = %v %+v", args, md.StopReason, md.Usage)
		}
		ends := ofType(evs, provider.EventToolCallEnd)
		if len(ends) != 2 || string(ends[0].ToolCall.Input) != `{"a":1}` || ends[1].ToolCall.ID != "c1" || string(ends[1].ToolCall.Input) != "{}" {
			t.Errorf("%q: ends %+v", args, ends)
		}
	}
	// One call, as the agent sees it: one ToolCallEnd with {}, then StopMaxTokens.
	evs, err := decodeString(t, call(0, "c1", "f", `{"path":"RE`)+fin("length")+done)
	mustSucceed(t, evs, err)
	if got := types(evs); got != "EventToolCallStart,EventToolCallDelta,EventToolCallEnd,EventMessageDone" {
		t.Errorf("events = %s", got)
	}
	// A call with no id is not salvaged: it still fails.
	evs, err = decodeString(t, call(0, "", "f", `{"path":"RE`)+fin("length")+done)
	mustFail(t, evs, err)
}

// TestToolBadArgumentsWithoutFinishFail: with no finish_reason, bad arguments fail
// at [DONE] and at EOF, as they do at finish_reason "stop".
func TestToolBadArgumentsWithoutFinishFail(t *testing.T) {
	for name, sse := range map[string]string{
		"[DONE]": call(0, "c1", "f", `{"path":"RE`) + done,
		"EOF":    call(0, "c1", "f", `{"path":"RE`),
	} {
		evs, err := decodeString(t, sse)
		mustFail(t, evs, err)
		if count(evs, provider.EventToolCallEnd) != 0 || !strings.Contains(err.Error(), "not valid JSON") {
			t.Errorf("%s: events %s error %v", name, types(evs), err)
		}
	}
}

// TestToolEmptyArguments: empty or absent arguments become {}.
func TestToolEmptyArguments(t *testing.T) {
	absent := dc(`{"tool_calls":[{"index":0,"id":"c2","type":"function","function":{"name":"now"}}]}`)
	for name, sse := range map[string]string{
		"empty string": call(0, "c1", "now", ""),
		"whitespace":   call(0, "c1", "now", "  \n"),
		"absent":       strings.Replace(absent, "c2", "c1", 1),
	} {
		evs, err := decodeString(t, sse+fin("tool_calls")+done)
		mustSucceed(t, evs, err)
		ends := ofType(evs, provider.EventToolCallEnd)
		// Whitespace is a fragment and is passed on as a delta; the input is still {}.
		if len(ends) != 1 || string(ends[0].ToolCall.Input) != "{}" || (name != "whitespace" && count(evs, provider.EventToolCallDelta) != 0) {
			t.Errorf("%s: events %s", name, types(evs))
		}
	}
}

// TestToolMissingIDOrName: a call that never gets an id or a name fails the
// stream, at finish, naming what is missing. No half call is delivered.
func TestToolMissingIDOrName(t *testing.T) {
	for _, tc := range []struct{ sse, want string }{
		{call(0, "", "f", `{}`), "no id"},
		{call(0, "c1", "", `{}`), "no name"},
		{dc(`{"tool_calls":[{"index":3,"function":{"arguments":"{}"}}]}`), "no id or name"},
	} {
		evs, err := decodeString(t, tc.sse+fin("tool_calls")+done)
		mustFail(t, evs, err)
		if !strings.Contains(err.Error(), tc.want) || count(evs, provider.EventToolCallStart)+count(evs, provider.EventToolCallEnd) != 0 {
			t.Errorf("%s: events %s error %v", tc.want, types(evs), err)
		}
	}
}

// TestToolIndexOutOfRange: an index outside [0, 1023] is an error.
func TestToolIndexOutOfRange(t *testing.T) {
	for _, i := range []int{-1, 1024} {
		evs, err := decodeString(t, call(i, "c", "f", `{}`)+fin("tool_calls")+done)
		mustFail(t, evs, err)
	}
}

// TestToolCallWithoutIndex: a server that sends no index still works: a fragment
// with an id is a new call, one without goes to the latest.
func TestToolCallWithoutIndex(t *testing.T) {
	sse := dc(`{"tool_calls":[{"id":"a","function":{"name":"f","arguments":"{\"x\":"}}]}`) +
		dc(`{"tool_calls":[{"function":{"arguments":"1}"}}]}`) +
		dc(`{"tool_calls":[{"id":"b","function":{"name":"g","arguments":"{}"}}]}`)
	evs, err := decodeString(t, sse+fin("tool_calls")+done)
	mustSucceed(t, evs, err)
	ends := ofType(evs, provider.EventToolCallEnd)
	if len(ends) != 2 || string(ends[0].ToolCall.Input) != `{"x":1}` || ends[1].ToolCall.ID != "b" {
		t.Errorf("events %s", types(evs))
	}
}

// TestToolCallsClosedAtEndOfStream: with no finish_reason, the call is closed at
// the end of the stream, then the stream fails as ended early.
func TestToolCallsClosedAtEndOfStream(t *testing.T) {
	evs, err := decodeString(t, call(0, "c1", "f", `{"a":1}`))
	mustFail(t, evs, err)
	if err.Error() != "stream ended early" {
		t.Errorf("error = %v", err)
	}
	if got := types(evs); got != "EventToolCallStart,EventToolCallDelta,EventToolCallEnd,EventError" {
		t.Errorf("events = %s", got)
	}
}

// TestMidStreamError: a top-level error object is a StreamError and ends the
// stream; so does a bare string, and a malformed one.
func TestMidStreamError(t *testing.T) {
	long := strings.Repeat("x", 5000)
	for _, tc := range []struct {
		data, typ, msg string
	}{
		{`{"error":{"type":"server_error","message":"overloaded"}}`, "server_error", "overloaded"},
		{`{"error":"boom"}`, "error", "boom"},
		{`{"error":{"message":"no type"}}`, "error", "no type"},
		{`{"error":{}}`, "error", "malformed error event"},
		{`{"error":[1]}`, "error", "malformed error event"},
	} {
		evs, err := decodeString(t, txt("hi")+"data: "+tc.data+"\n\n"+txt("never")+done)
		mustFail(t, evs, err)
		var se *StreamError
		if !errors.As(err, &se) || se.Type != tc.typ || se.Message != tc.msg {
			t.Errorf("%s: error = %#v", tc.data, err)
		}
		// The error fails the stream at once: nothing after it is read.
		if strings.Contains(join(evs, provider.EventTextDelta), "never") {
			t.Errorf("text after the error: %s", types(evs))
		}
	}
	evs, err := decodeString(t, `data: {"error":{"type":"t","message":"`+long+`"}}`+"\n\n")
	mustFail(t, evs, err)
	if msg := err.(*StreamError).Message; len(msg) > 512+len("…") {
		t.Errorf("message not clipped: %d bytes", len(msg))
	}
	// "error": null is not an error.
	evs, err = decodeString(t, `data: {"error":null,"choices":[]}`+"\n\n"+fin("stop")+done)
	mustSucceed(t, evs, err)
}

// TestEOFBeforeFinish: a stream cut off mid-text, with thinking open, ends with
// ThinkingDone and the text it had, then one error.
func TestEOFBeforeFinish(t *testing.T) {
	evs, err := decodeString(t, rsn("hmm")+txt("par"))
	mustFail(t, evs, err)
	if err.Error() != "stream ended early" {
		t.Errorf("error = %v", err)
	}
	if got := types(evs); got != "EventThinkingDelta,EventThinkingDone,EventTextDelta,EventError" {
		t.Errorf("events = %s", got)
	}
	evs, err = decodeString(t, "")
	mustFail(t, evs, err)
	if types(evs) != "EventError" {
		t.Errorf("empty stream: %s", types(evs))
	}
}

// TestDoneWithoutFinish: [DONE] with no finish_reason closes the message as
// StopOther; EOF right after a finish_reason, with no [DONE], is a clean end.
func TestDoneWithoutFinish(t *testing.T) {
	evs, err := decodeString(t, txt("ok")+done)
	md := mustSucceed(t, evs, err)
	if md.StopReason != provider.StopOther || *md.Usage != (provider.Usage{}) {
		t.Errorf("done = %v %+v", md.StopReason, md.Usage)
	}
	evs, err = decodeString(t, txt("ok")+fin("stop")+use(7, 3, 0))
	md = mustSucceed(t, evs, err)
	if md.StopReason != provider.StopEndTurn || *md.Usage != (provider.Usage{InputTokens: 7, OutputTokens: 3}) {
		t.Errorf("EOF after finish: %v %+v", md.StopReason, md.Usage)
	}
}

// TestMalformedJSON: a data line that is not JSON fails the stream at once.
func TestMalformedJSON(t *testing.T) {
	for _, bad := range []string{`{"choices":[`, `nope`, `"str"`, `{"choices":{}}`} {
		evs, err := decodeString(t, txt("hi")+"data: "+bad+"\n\n"+txt("more")+fin("stop")+done)
		mustFail(t, evs, err)
		if !strings.Contains(err.Error(), "invalid sse data") {
			t.Errorf("%s: error = %v", bad, err)
		}
	}
}

// TestFinishReasonMapping: each finish_reason maps to its StopReason.
func TestFinishReasonMapping(t *testing.T) {
	for reason, want := range map[string]provider.StopReason{
		"stop":           provider.StopEndTurn,
		"tool_calls":     provider.StopToolUse,
		"length":         provider.StopMaxTokens,
		"content_filter": provider.StopOther,
		"function_call":  provider.StopOther,
		"whatever":       provider.StopOther,
	} {
		evs, err := decodeString(t, txt("x")+fin(reason)+done)
		if md := mustSucceed(t, evs, err); md.StopReason != want {
			t.Errorf("%s: stop = %v, want %v", reason, md.StopReason, want)
		}
	}
}

// TestMessageDoneComesAfterUsage: MessageDone is not emitted at the finish_reason
// chunk. Usage that follows it is in the event, and an event is emitted once.
func TestMessageDoneComesAfterUsage(t *testing.T) {
	var seen []string
	sse := txt("x") + fin("stop") + use(100, 9, 40) + done
	err := Decode(context.Background(), strings.NewReader(sse), func(e provider.StreamEvent) {
		seen = append(seen, e.Type.String())
	})
	if err != nil || strings.Join(seen, ",") != "EventTextDelta,EventMessageDone" {
		t.Fatalf("err %v events %v", err, seen)
	}
}

// TestUsage covers where usage arrives and how it is read.
func TestUsage(t *testing.T) {
	const withUsage = `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":50,"completion_tokens":7}}` + "\n\n"
	for name, tc := range map[string]struct {
		sse  string
		want provider.Usage
	}{
		"after finish, separate chunk": {txt("x") + fin("stop") + use(100, 9, 40) + done, provider.Usage{InputTokens: 60, OutputTokens: 9, CacheReadTokens: 40}},
		"before finish":                {txt("x") + use(100, 9, 40) + fin("stop") + done, provider.Usage{InputTokens: 60, OutputTokens: 9, CacheReadTokens: 40}},
		"in the finish chunk":          {txt("x") + withUsage + done, provider.Usage{InputTokens: 50, OutputTokens: 7}},
		"last non-null wins":           {txt("x") + use(10, 1, 0) + fin("stop") + use(100, 9, 40) + done, provider.Usage{InputTokens: 60, OutputTokens: 9, CacheReadTokens: 40}},
		"null after usage is ignored": {txt("x") + use(100, 9, 40) + `data: {"choices":[],"usage":null}` + "\n\n" +
			fin("stop") + done, provider.Usage{InputTokens: 60, OutputTokens: 9, CacheReadTokens: 40}},
		"no usage at all":              {txt("x") + fin("stop") + done, provider.Usage{}},
		"cached more than prompt":      {txt("x") + fin("stop") + use(10, 1, 30) + done, provider.Usage{InputTokens: 0, OutputTokens: 1, CacheReadTokens: 30}},
		"no cache details":             {txt("x") + fin("stop") + `data: {"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2}}` + "\n\n" + done, provider.Usage{InputTokens: 5, OutputTokens: 2}},
		"null cache details":           {txt("x") + fin("stop") + `data: {"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":null}}}` + "\n\n" + done, provider.Usage{InputTokens: 5, OutputTokens: 2}},
		"unknown fields ignored":       {txt("x") + fin("stop") + `data: {"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2,"cost":0.5,"opencode":{"tokens":{"input":1}},"total_tokens":7}}` + "\n\n" + done, provider.Usage{InputTokens: 5, OutputTokens: 2}},
		"clamped to int32":             {txt("x") + fin("stop") + use(1<<40, 1<<40, 0) + done, provider.Usage{InputTokens: 1<<31 - 1, OutputTokens: 1<<31 - 1}},
		"negative figures become zero": {txt("x") + fin("stop") + use(-5, -5, 0) + done, provider.Usage{}},
	} {
		evs, err := decodeString(t, tc.sse)
		md := mustSucceed(t, evs, err)
		if *md.Usage != tc.want {
			t.Errorf("%s: usage = %+v, want %+v", name, *md.Usage, tc.want)
		}
	}
}

// TestSSEFraming: comments, blank lines, event:/id: lines, CRLF line ends and a
// "data:" with no space are all handled, and a final event with no blank line
// after it is still read.
func TestSSEFraming(t *testing.T) {
	sse := ": keep-alive\n\n\n" +
		"event: message\r\nid: 1\r\ndata: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\r\n\r\n" +
		"data:{\"choices\":[{\"delta\":{\"content\":\"b\"},\"finish_reason\":\"stop\"}]}\n\n" +
		": trailing comment\n" +
		"data: [DONE]"
	evs, err := decodeString(t, sse)
	mustSucceed(t, evs, err)
	if got := join(evs, provider.EventTextDelta); got != "ab" {
		t.Errorf("text = %q", got)
	}
}

// TestFirstChoiceOnly: choices[0] is read, later choices are ignored, and an
// empty choices list does not disturb the stream.
func TestFirstChoiceOnly(t *testing.T) {
	two := `data: {"choices":[{"index":0,"delta":{"content":"one"}},{"index":1,"delta":{"content":"two"}}]}` + "\n\n"
	evs, err := decodeString(t, two+`data: {"choices":[]}`+"\n\n"+fin("stop")+done)
	mustSucceed(t, evs, err)
	if got := join(evs, provider.EventTextDelta); got != "one" {
		t.Errorf("text = %q", got)
	}
}

// TestRoleAndNullFieldsIgnored: repeated role fields and null content, null
// reasoning_content and null tool_calls (as vLLM and OpenCode send them) are inert.
func TestRoleAndNullFieldsIgnored(t *testing.T) {
	sse := dc(`{"role":"assistant","content":null,"reasoning_content":null,"tool_calls":null}`) +
		dc(`{"role":"assistant","content":"hi"}`) + fin("stop") + done
	evs, err := decodeString(t, sse)
	mustSucceed(t, evs, err)
	if types(evs) != "EventTextDelta,EventMessageDone" {
		t.Errorf("events = %s", types(evs))
	}
}

// TestContentAfterFinishIgnored: after finish_reason only usage is read.
func TestContentAfterFinishIgnored(t *testing.T) {
	evs, err := decodeString(t, txt("a")+fin("stop")+txt("late")+call(0, "c", "f", "{}")+use(4, 2, 0)+done)
	md := mustSucceed(t, evs, err)
	if join(evs, provider.EventTextDelta) != "a" || count(evs, provider.EventToolCallStart) != 0 || md.Usage.InputTokens != 4 {
		t.Errorf("events %s usage %+v", types(evs), md.Usage)
	}
}

// TestCancelDuringStream: cancelling from the callback stops decoding. Decode
// returns the context error and emits no EventError.
func TestCancelDuringStream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var evs []provider.StreamEvent
	sse := rsn("a") + txt("b") + txt("c") + fin("stop") + done
	err := Decode(ctx, strings.NewReader(sse), func(e provider.StreamEvent) {
		evs = append(evs, e)
		cancel()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if len(evs) != 1 || count(evs, provider.EventError) != 0 {
		t.Errorf("events = %s", types(evs))
	}
}

// TestCancelBeforeStart: an already cancelled context returns at once with no event.
func TestCancelBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n := 0
	err := Decode(ctx, strings.NewReader(txt("a")+fin("stop")+done), func(provider.StreamEvent) { n++ })
	if !errors.Is(err, context.Canceled) || n != 0 {
		t.Errorf("err %v, %d events", err, n)
	}
}

// TestCancelDuringMessageDone: a cancel from the MessageDone callback does not
// turn a finished stream into a failure.
func TestCancelDuringMessageDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	err := Decode(ctx, strings.NewReader(txt("a")+fin("stop")+done), func(e provider.StreamEvent) {
		if e.Type == provider.EventMessageDone {
			cancel()
		}
	})
	if err != nil {
		t.Errorf("err = %v", err)
	}
}

// TestCancelBeforeEOFError: a stream that is cut off after the context is
// cancelled reports the cancellation, not "stream ended early".
func TestCancelBeforeEOFError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var evs []provider.StreamEvent
	err := Decode(ctx, strings.NewReader(txt("a")), func(e provider.StreamEvent) { evs = append(evs, e); cancel() })
	if !errors.Is(err, context.Canceled) || count(evs, provider.EventError) != 0 {
		t.Errorf("err %v events %s", err, types(evs))
	}
}

// TestRetainedCap: a stream that retains more than the cap fails.
func TestRetainedCap(t *testing.T) {
	old := maxRetainedBytes
	maxRetainedBytes = 10
	defer func() { maxRetainedBytes = old }()
	evs, err := decodeString(t, rsn("0123456789")+rsn("x")+fin("stop")+done)
	mustFail(t, evs, err)
	if !strings.Contains(err.Error(), "retained bytes") {
		t.Errorf("error = %v", err)
	}
}

// TestEventCap: one SSE event that never ends fails the stream.
func TestEventCap(t *testing.T) {
	old := maxEventBytes
	maxEventBytes = 16
	defer func() { maxEventBytes = old }()
	evs, err := decodeString(t, "data: "+strings.Repeat("x", 20)+"\n")
	mustFail(t, evs, err)
	if !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("error = %v", err)
	}
}

// TestClip: clip keeps UTF-8 whole.
func TestClip(t *testing.T) {
	if got := clip("héllo", 2); got != "h…" {
		t.Errorf("clip = %q", got)
	}
	if got := clip("abc", 3); got != "abc" {
		t.Errorf("clip = %q", got)
	}
}
