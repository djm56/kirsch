package app

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tui"
)

// cutOffCallText is the text a cut-off call's card and result carry, written
// out here rather than read from the agent's constant.
const cutOffCallText = "not run: the reply was cut off at the output limit before this call was complete; send it again with smaller input, or split the work into smaller steps"

// cutOffCardHead is the part of the failed card's head row that fits the frame
// width newFrameModel gives (the full text is clipped there).
const cutOffCardHead = "fake_tool · ✗ not run: the reply was cut off at the output limit before this call was complete"

// TestAgentStopMaxTokensEqualsProviderStopMaxTokens pins the agent's own
// StopMaxTokens string to the provider's. The agent package may not import
// provider, so it repeats the value; this package sees both and compares them.
func TestAgentStopMaxTokensEqualsProviderStopMaxTokens(t *testing.T) {
	if agent.StopMaxTokens != string(provider.StopMaxTokens) {
		t.Fatalf("agent.StopMaxTokens = %q, provider.StopMaxTokens = %q; they must be equal",
			agent.StopMaxTokens, string(provider.StopMaxTokens))
	}
}

// sessionLogPath returns the path of the single session log under the env's
// storage directory.
func sessionLogPath(t *testing.T, a *App) string {
	t.Helper()
	var found []string
	_ = filepath.WalkDir(a.cfg.Session.StorageDir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jsonl") {
			found = append(found, p)
		}
		return nil
	})
	if len(found) != 1 {
		t.Fatalf("session logs = %v, want exactly one", found)
	}
	return found[0]
}

// TestSubmitCutOffToolCardEndsFailedWithFixedText runs, through Submit ->
// RunTurn -> agent.Turn, a message with a tool call that stops on max_tokens,
// then a text round, and feeds everything the app sent into a real TUI model.
// The card started for the call is completed by a ToolCompletedMsg for the same
// id that is not OK, of kind reply_cut_off, carrying the fixed text; the frame
// draws it failed, before the model's next reply. The tool_use run of the same
// script is the control: the card ends OK with the tool's summary and the
// fixed text is nowhere in the frame. The snapshot is read after
// TurnCompleteMsg (usageEnv.turn), which the outbox delivers after every
// earlier message.
func TestSubmitCutOffToolCardEndsFailedWithFixedText(t *testing.T) {
	e := newUsageEnv(t, unknownModel,
		provider.Turn{ToolCalls: []provider.ToolCall{toolCall()}, StopReason: provider.StopMaxTokens},
		provider.Turn{Text: "retrying"})
	e.a.reg.Register(fakeTool{})
	e.turn("go")

	msgs := e.c.snapshot()
	started, done := findMsg[tui.ToolStartedMsg](msgs), findMsg[tui.ToolCompletedMsg](msgs)
	if started == nil || done == nil {
		t.Fatalf("want ToolStartedMsg and ToolCompletedMsg, got %#v", msgs)
	}
	if done.ID != started.ID || done.OK || done.ErrorKind != "reply_cut_off" || done.ErrorMsg != cutOffCallText {
		t.Errorf("ToolCompletedMsg = %+v, want id %d, not OK, kind reply_cut_off, the fixed text", *done, started.ID)
	}
	if n := countMsgs[tui.ToolCompletedMsg](msgs); n != 1 {
		t.Errorf("ToolCompletedMsg count = %d, want 1", n)
	}

	view := liveView(e)
	card, reply := strings.Index(view, cutOffCardHead), strings.Index(view, "retrying")
	if card < 0 || reply < 0 || card > reply {
		t.Errorf("frame: failed card at %d, reply at %d, want the card first:\n%s", card, reply, view)
	}

	ctl := newUsageEnv(t, unknownModel,
		provider.Turn{ToolCalls: []provider.ToolCall{toolCall()}, StopReason: provider.StopToolUse},
		provider.Turn{Text: "retrying"})
	ctl.a.reg.Register(fakeTool{})
	ctl.turn("go")
	ctlDone := findMsg[tui.ToolCompletedMsg](ctl.c.snapshot())
	if ctlDone == nil || !ctlDone.OK || ctlDone.ErrorKind != "" {
		t.Fatalf("control: ToolCompletedMsg = %+v, want OK from the tool", ctlDone)
	}
	if v := liveView(ctl); strings.Contains(v, "not run: the reply was cut off") || !strings.Contains(v, "✓ ok") {
		t.Errorf("control: frame should show the finished card and no cut-off text:\n%s", v)
	}
}

// TestResumeRebuildsCutOffToolResult runs the same cut-off turn through Submit,
// then reads the session log back with session.Resume (the function
// ResumeLastSession calls). The log's tool.completed line carries the fixed
// text and not-OK, and the rebuilt conversation answers the call with an error
// result holding that text, followed by the model's reply.
func TestResumeRebuildsCutOffToolResult(t *testing.T) {
	e := newUsageEnv(t, unknownModel,
		provider.Turn{ToolCalls: []provider.ToolCall{toolCall()}, StopReason: provider.StopMaxTokens},
		provider.Turn{Text: "retrying"})
	e.a.reg.Register(fakeTool{})
	e.turn("go")

	var line map[string]any
	for _, l := range sessionLogLines(t, e.a) {
		if l["type"] == "tool.completed" {
			line = l
		}
	}
	if line == nil {
		t.Fatal("no tool.completed line in the session log")
	}
	if line["id"] != "call-1" || line["ok"] != false || line["content"] != cutOffCallText {
		t.Errorf("tool.completed = %v, want id call-1, ok false, the fixed text", line)
	}

	conv, _, err := session.Resume(sessionLogPath(t, e.a))
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	var res *agent.ResultBlock
	for _, m := range conv.Messages {
		for _, b := range m.Content {
			if b.Kind == agent.BlockToolResult {
				res = b.Result
			}
		}
	}
	if res == nil || res.CallID != "call-1" || !res.IsError || res.Content != cutOffCallText {
		t.Fatalf("rebuilt result = %+v, want call-1, an error, the fixed text", res)
	}
	last := conv.Messages[len(conv.Messages)-1]
	if last.Role != agent.RoleAssistant || len(last.Content) == 0 || last.Content[0].Text != "retrying" {
		t.Errorf("last rebuilt message = %+v, want the model's reply after the result", last)
	}
}
