package tui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/event"
)

// TestMovedMessagesAreAliases pins that each message moved to internal/event is
// the same type under its tui name, not a copy. The headless path type-switches
// on the event type and the TUI on the Msg name; they only see the same values if
// the two names are one type. A tui type declared afresh (a defined type with the
// same fields) would compile everywhere else and fail here, because reflect
// would report two types, and %T would print a tui name.
func TestMovedMessagesAreAliases(t *testing.T) {
	cases := []struct {
		name  string
		tui   any
		event any
	}{
		{"ToolStartedMsg", ToolStartedMsg{}, event.ToolStarted{}},
		{"ToolTargetMsg", ToolTargetMsg{}, event.ToolTarget{}},
		{"ToolCompletedMsg", ToolCompletedMsg{}, event.ToolCompleted{}},
		{"CommandOutputChunkMsg", CommandOutputChunkMsg{}, event.CommandOutputChunk{}},
		{"ErrorMsg", ErrorMsg{}, event.Error{}},
		{"NoticeMsg", NoticeMsg{}, event.Notice{}},
		{"ApprovalRequestedMsg", ApprovalRequestedMsg{}, event.ApprovalRequested{}},
		{"AssistantTextDeltaMsg", AssistantTextDeltaMsg{}, event.AssistantTextDelta{}},
		{"ThinkingDeltaMsg", ThinkingDeltaMsg{}, event.ThinkingDelta{}},
		{"UsageMsg", UsageMsg{}, event.Usage{}},
		{"SessionUsageMsg", SessionUsageMsg{}, event.SessionUsage{}},
		{"ModelChangedMsg", ModelChangedMsg{}, event.ModelChanged{}},
		{"AgentChangedMsg", AgentChangedMsg{}, event.AgentChanged{}},
		{"BudgetMsg", BudgetMsg{}, event.Budget{}},
		{"TurnCompleteMsg", TurnCompleteMsg{}, event.TurnComplete{}},
		{"TurnErrorMsg", TurnErrorMsg{}, event.TurnError{}},
		{"TurnCancelledMsg", TurnCancelledMsg{}, event.TurnCancelled{}},
		{"CompactingMsg", CompactingMsg{}, event.Compacting{}},
		{"SessionCompactedMsg", SessionCompactedMsg{}, event.SessionCompacted{}},
		{"StatusWarningMsg", StatusWarningMsg{}, event.StatusWarning{}},
	}
	if len(cases) != 20 {
		t.Fatalf("%d cases, want the 20 moved types", len(cases))
	}
	for _, c := range cases {
		if reflect.TypeOf(c.tui) != reflect.TypeOf(c.event) {
			t.Errorf("%s is %T, want the same type as %T", c.name, c.tui, c.event)
		}
		if got := fmt.Sprintf("%T", c.tui); !strings.HasPrefix(got, "event.") {
			t.Errorf("%s prints as %q, want a name starting %q", c.name, got, "event.")
		}
	}
	if ApprovalKindLoop != event.ApprovalKindLoop {
		t.Errorf("ApprovalKindLoop = %q, event.ApprovalKindLoop = %q", ApprovalKindLoop, event.ApprovalKindLoop)
	}
}

// TestApprovalKindCommitAlias (m8-d9 test 32): the tui constant is the event
// constant, and both are the string the app's kindString writes and the card's
// switch reads. Control: the loop kind is a different string.
func TestApprovalKindCommitAlias(t *testing.T) {
	if ApprovalKindCommit != event.ApprovalKindCommit || event.ApprovalKindCommit != "commit" {
		t.Errorf("tui.ApprovalKindCommit = %q, event.ApprovalKindCommit = %q, want both %q", ApprovalKindCommit, event.ApprovalKindCommit, "commit")
	}
	if ApprovalKindCommit == ApprovalKindLoop {
		t.Errorf("the commit and loop kinds are both %q", ApprovalKindCommit)
	}
}

// TestStayingMessagesAreNotAliases pins the other half: a message that holds a
// tui-only type stays a tui type and prints under its tui name, which the
// resume pin in testdata/capture-inputs.json relies on.
func TestStayingMessagesAreNotAliases(t *testing.T) {
	if got := fmt.Sprintf("%T", TranscriptLoadedMsg{}); got != "tui.TranscriptLoadedMsg" {
		t.Errorf("TranscriptLoadedMsg prints as %q, want tui.TranscriptLoadedMsg", got)
	}
}
