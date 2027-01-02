package agent

import (
	"strings"
	"testing"
)

// TestAgentResultTextsUseTheExportedConstants pins the contract between the agent
// and the session export (design note m8-d10, section 2.4 (b), test 37):
//
//   - the six exported constants hold the exact words the export reads, so a
//     reword of one is a visible change of a test, not a silent one;
//   - every result the agent makes itself (cutOffResults, loopRejectedResult,
//     shortCircuitResult, cancelledResult, unknownToolResult) has the prefix and
//     the reason stem, or is the cancelled content, that the export reads.
//
// The export shares the constants, so a reword of a stem changes both together;
// what this test guards is the agent making a result that no constant describes.
func TestAgentResultTextsUseTheExportedConstants(t *testing.T) {
	// The words themselves. A constant altered by one character fails here.
	for _, c := range []struct{ name, got, want string }{
		{"NotRunPrefix", NotRunPrefix, "not run: "},
		{"CancelledContent", CancelledContent, "cancelled"},
		{"UnknownToolPrefix", UnknownToolPrefix, "unknown tool "},
		{"NotRunCutOffReason", NotRunCutOffReason, "the reply was cut off"},
		{"NotRunRepeatedReason", NotRunRepeatedReason, "the user stopped this turn after the same call was repeated"},
		{"NotRunEarlierFailedReason", NotRunEarlierFailedReason, "an earlier call in this message failed"},
	} {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}

	// notRun is the text a "not run" result must begin with for a given stem.
	notRun := func(stem string) string { return NotRunPrefix + stem }

	cutOff := cutOffResults([]ToolCall{{ID: "a"}, {ID: "b"}})
	if len(cutOff) != 2 {
		t.Fatalf("cutOffResults gave %d results, want 2", len(cutOff))
	}
	for _, r := range cutOff {
		if !r.IsError || !strings.HasPrefix(r.Content, notRun(NotRunCutOffReason)) {
			t.Errorf("cut-off result = %+v, want an error beginning %q", r, notRun(NotRunCutOffReason))
		}
	}

	loop := loopRejectedResult("c")
	if !loop.IsError || !strings.HasPrefix(loop.Content, notRun(NotRunRepeatedReason)) {
		t.Errorf("loop-rejected result = %+v, want an error beginning %q", loop, notRun(NotRunRepeatedReason))
	}

	// Every failed kind, the empty one included, leaves the stem at the start.
	for _, kind := range []string{"policy_denied", "file_not_found", ""} {
		short := shortCircuitResult("d", kind)
		if !short.IsError || !strings.HasPrefix(short.Content, notRun(NotRunEarlierFailedReason)) {
			t.Errorf("short-circuit result for %q = %+v, want an error beginning %q", kind, short, notRun(NotRunEarlierFailedReason))
		}
	}

	cancelled := cancelledResult("e")
	if !cancelled.IsError || cancelled.Content != CancelledContent {
		t.Errorf("cancelled result = %+v, want an error with content exactly %q", cancelled, CancelledContent)
	}

	unknown := unknownToolResult("f", "nosuchtool", []string{"read_file"})
	if !unknown.IsError || !strings.HasPrefix(unknown.Content, UnknownToolPrefix+`"nosuchtool"`) {
		t.Errorf("unknown-tool result = %+v, want an error beginning %q", unknown, UnknownToolPrefix+`"nosuchtool"`)
	}
}
