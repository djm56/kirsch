package anthropic

import (
	"testing"

	"github.com/djm56/kirsch/internal/provider"
)

// tailWithStop is a message_delta carrying stopReason (omitted when empty)
// followed by message_stop.
func tailWithStop(stopReason string) string {
	delta := `{"type":"message_delta","delta":{},"usage":{"output_tokens":9}}`
	if stopReason != "" {
		delta = `{"type":"message_delta","delta":{"stop_reason":"` + stopReason + `"},"usage":{"output_tokens":9}}`
	}
	return block(delta) + block(`{"type":"message_stop"}`)
}

// toolBlock is one tool_use block, id and name given, whose streamed input is
// partial (a single input_json_delta, none when partial is empty).
func toolBlock(idx, id, partial string) string {
	s := block(`{"type":"content_block_start","index":` + idx + `,"content_block":{"type":"tool_use","id":"` + id + `","name":"read_file","input":{}}}`)
	if partial != "" {
		// partial is a JSON string literal body, so it is escaped by the caller.
		s += block(`{"type":"content_block_delta","index":` + idx + `,"delta":{"type":"input_json_delta","partial_json":"` + partial + `"}}`)
	}
	return s + block(`{"type":"content_block_stop","index":`+idx+`}`)
}

// cutPartial is a tool input cut off mid-object: {"path":"a
const cutPartial = `{\"path\":\"a`

// TestDecodeCutOffToolInputFinishesOnMaxTokens drives Decode with a tool call
// whose input is cut mid-JSON, or is valid JSON that is not an object, and a
// stop reason of max_tokens. The stream finishes: the call closes with input
// {} and MessageDone, last, carries StopMaxTokens. The valid-input row is the
// control that the same stream shape yields a call with its own input.
func TestDecodeCutOffToolInputFinishesOnMaxTokens(t *testing.T) {
	for _, c := range []struct{ name, partial, wantInput string }{
		{"cut mid-object", cutPartial, "{}"},
		{"not an object", "null", "{}"},
		{"valid input (control)", `{\"path\":\"a\"}`, `{"path":"a"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			evs, err := decodeString(t, sseHead+toolBlock("0", "t3", c.partial)+tailWithStop("max_tokens"))
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			var end *provider.ToolCall
			for _, e := range evs {
				if e.Type == provider.EventToolCallEnd {
					end = e.ToolCall
				}
				if e.Type == provider.EventError {
					t.Fatalf("unexpected EventError %v", e.Err)
				}
			}
			if end == nil || end.ID != "t3" || string(end.Input) != c.wantInput {
				t.Fatalf("ToolCallEnd = %+v, want id t3 and input %s", end, c.wantInput)
			}
			last := evs[len(evs)-1]
			if last.Type != provider.EventMessageDone || last.StopReason != provider.StopMaxTokens {
				t.Fatalf("last event = %+v, want MessageDone with StopMaxTokens", last)
			}
		})
	}
}

// TestDecodeInvalidToolInputFailsOnOtherStopReasons drives Decode with the same
// invalid tool input as above and the stop reasons end_turn, tool_use,
// stop_sequence and none at all. The stream fails with the error text
// toolInput produces, one EventError last, and no MessageDone. The max_tokens
// row of TestDecodeCutOffToolInputFinishesOnMaxTokens is the control that the
// input alone does not fail the stream.
func TestDecodeInvalidToolInputFailsOnOtherStopReasons(t *testing.T) {
	inputs := []struct{ name, partial, wantErr string }{
		{"cut mid-object", cutPartial, `tool call "t3" input is not valid JSON`},
		{"not an object", "null", `tool call "t3" input is not a JSON object`},
	}
	for _, in := range inputs {
		for _, stop := range []string{"end_turn", "tool_use", "stop_sequence", ""} {
			t.Run(in.name+"/stop="+stop, func(t *testing.T) {
				evs, err := decodeString(t, sseHead+toolBlock("0", "t3", in.partial)+tailWithStop(stop))
				if err == nil || err.Error() != in.wantErr {
					t.Fatalf("err = %v, want exactly %q", err, in.wantErr)
				}
				last := evs[len(evs)-1]
				if last.Type != provider.EventError || last.Err != err {
					t.Fatalf("last event = %+v, want the EventError carrying the returned error", last)
				}
				for _, e := range evs {
					if e.Type == provider.EventMessageDone {
						t.Fatal("MessageDone emitted on a failed stream")
					}
				}
			})
		}
	}
}

// TestDecodeFirstInvalidToolInputIsTheErrorReported drives Decode with a first
// and a later tool call whose inputs are both invalid and a stop reason of
// end_turn. The error names the first one, the one a decoder that failed at its
// block stop would have reported.
func TestDecodeFirstInvalidToolInputIsTheErrorReported(t *testing.T) {
	_, err := decodeString(t, sseHead+toolBlock("0", "first", cutPartial)+toolBlock("1", "second", cutPartial)+tailWithStop("end_turn"))
	if err == nil || err.Error() != `tool call "first" input is not valid JSON` {
		t.Fatalf("err = %v", err)
	}
}

// TestDecodeTextAfterInvalidToolInputIsEmitted drives Decode with a bad tool
// call followed by a text block and a stop reason of max_tokens. The text delta
// that follows the bad call is emitted, after the call's ToolCallEnd and before
// MessageDone. The valid-input run of the same stream is the control that the
// delta is found by this scan when the call is fine.
func TestDecodeTextAfterInvalidToolInputIsEmitted(t *testing.T) {
	text := block(`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`) +
		block(`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"after"}}`) +
		block(`{"type":"content_block_stop","index":1}`)
	for _, c := range []struct{ name, partial string }{
		{"invalid input", cutPartial},
		{"valid input (control)", `{\"path\":\"a\"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			evs, err := decodeString(t, sseHead+toolBlock("0", "t3", c.partial)+text+tailWithStop("max_tokens"))
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			endAt, textAt := -1, -1
			for i, e := range evs {
				switch {
				case e.Type == provider.EventToolCallEnd:
					endAt = i
				case e.Type == provider.EventTextDelta && e.Text == "after":
					textAt = i
				}
			}
			if endAt < 0 || textAt < endAt {
				t.Fatalf("ToolCallEnd at %d, text delta at %d, want the delta after the call end", endAt, textAt)
			}
			if last := evs[len(evs)-1]; last.Type != provider.EventMessageDone {
				t.Fatalf("last event = %+v, want MessageDone", last)
			}
		})
	}
}

// TestDecodeProtocolErrorAfterInvalidToolInputIsTheErrorReported drives Decode
// with a bad tool call followed by a duplicate block index, or by an error
// event, and then a clean end_turn tail. Decode returns the later error, not
// the held bad-input error, and the one EventError carries it. The text delta
// before the failure shows the stream was read on past the bad call.
func TestDecodeProtocolErrorAfterInvalidToolInputIsTheErrorReported(t *testing.T) {
	textStart := block(`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`)
	textDelta := block(`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"after"}}`)
	for _, c := range []struct{ name, later, wantErr string }{
		{"duplicate index", block(`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`), "content block index 1 already started"},
		{"error event", block(`{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			evs, err := decodeString(t, sseHead+toolBlock("0", "t3", cutPartial)+textStart+textDelta+c.later+tailWithStop("end_turn"))
			if err == nil || err.Error() == `tool call "t3" input is not valid JSON` {
				t.Fatalf("err = %v, want the later protocol error", err)
			}
			if c.wantErr != "" && err.Error() != c.wantErr {
				t.Fatalf("err = %v, want exactly %q", err, c.wantErr)
			}
			if _, ok := err.(*StreamError); c.wantErr == "" && !ok {
				t.Fatalf("err = %T %v, want *StreamError", err, err)
			}
			last := evs[len(evs)-1]
			if last.Type != provider.EventError || last.Err != err {
				t.Fatalf("last event = %+v, want the EventError carrying the returned error", last)
			}
			sawText := false
			for _, e := range evs {
				if e.Type == provider.EventTextDelta && e.Text == "after" {
					sawText = true
				}
			}
			if !sawText {
				t.Fatal("text delta after the bad call was not emitted")
			}
		})
	}
}
