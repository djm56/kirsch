package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
)

// textOnlySSE is a minimal Messages stream: one text block, then end_turn.
const textOnlySSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_t","type":"message","role":"assistant","model":"synthetic","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":1,"output_tokens":1}}

event: message_stop
data: {"type":"message_stop"}

`

// bodyRecorder is an httptest server that answers every request with
// textOnlySSE and keeps each request body it received.
type bodyRecorder struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []string
}

// newBodyRecorder starts the server and registers its shutdown with t.
func newBodyRecorder(t *testing.T) *bodyRecorder {
	t.Helper()
	r := &bodyRecorder{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.bodies = append(r.bodies, string(b))
		r.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(textOnlySSE))
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// last returns the newest request body, failing the test when there is none.
func (r *bodyRecorder) last(t *testing.T) string {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.bodies) == 0 {
		t.Fatal("the server received no request")
	}
	return r.bodies[len(r.bodies)-1]
}

// thinkingMsg is an assistant message holding one thinking block and, when
// text is not empty, a text block after it.
func thinkingMsg(th agent.Thinking, text string) agent.Message {
	blocks := []agent.Block{{Kind: agent.BlockThinking, Thinking: &th}}
	if text != "" {
		blocks = append(blocks, agent.Block{Kind: agent.BlockText, Text: text})
	}
	return agent.Message{Role: agent.RoleAssistant, Content: blocks}
}

// userMsg is a user message holding one text block.
func userMsg(text string) agent.Message {
	return agent.Message{Role: agent.RoleUser, Content: []agent.Block{{Kind: agent.BlockText, Text: text}}}
}

// TestMessagesEndpointDropsUnsignedThinking sends a history through a real
// Messages client to a test server and reads the bytes it received. An unsigned
// thinking block, as the openai-chat adapter makes from reasoning, must not be
// sent; a signed one and a redacted one must be, unchanged. A thinking-only
// unsigned message is dropped whole.
func TestMessagesEndpointDropsUnsignedThinking(t *testing.T) {
	tests := []struct {
		name string
		msgs []agent.Message
		// want are substrings the body must hold, absent those it must not.
		want, absent []string
	}{
		{
			name:   "unsigned thinking beside text is dropped",
			msgs:   []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Text: "LOCAL-REASONING"}, "a1"), userMsg("q2")},
			want:   []string{`"a1"`},
			absent: []string{`"thinking"`, "LOCAL-REASONING", "redacted_thinking"},
		},
		{
			name:   "signed thinking is still sent",
			msgs:   []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Text: "SIGNED-REASONING", Signature: "sig123"}, "a1"), userMsg("q2")},
			want:   []string{`"type":"thinking"`, "SIGNED-REASONING", `"signature":"sig123"`},
			absent: []string{"redacted_thinking"},
		},
		{
			name:   "redacted thinking is still sent",
			msgs:   []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Redacted: true, Data: "REDACTED-DATA"}, "a1"), userMsg("q2")},
			want:   []string{"redacted_thinking", "REDACTED-DATA"},
			absent: nil,
		},
		{
			name:   "unsigned thinking-only message is dropped whole",
			msgs:   []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Text: "LOCAL-REASONING"}, ""), userMsg("q2")},
			want:   []string{`"q1"`, `"q2"`},
			absent: []string{`"thinking"`, "LOCAL-REASONING", `"role":"assistant"`},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := newBodyRecorder(t)
			a := testAppWithConfig(t, config.Defaults(), newCollector(-1))
			t.Cleanup(a.Close)
			ep := config.EndpointConfig{
				API: "anthropic-messages", BaseURL: rec.srv.URL, Auth: "x-api-key", APIKeyEnv: "K", Model: "m",
			}
			prov, err := a.defaultProviderBuilder("msgs", ep, "sk-test", "1.0.0", "sess", telemetry.Disabled())
			if err != nil {
				t.Fatal(err)
			}
			pm := a.newProviderModel("msgs", prov, ep)

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := pm.Stream(ctx, agent.Request{Messages: tc.msgs, MaxTokens: 100}, func(agent.Event) {}); err != nil {
				t.Fatalf("Stream: %v", err)
			}
			body := rec.last(t)
			for _, s := range tc.want {
				if !strings.Contains(body, s) {
					t.Errorf("body lacks %q:\n%s", s, body)
				}
			}
			for _, s := range tc.absent {
				if strings.Contains(body, s) {
					t.Errorf("body holds %q:\n%s", s, body)
				}
			}
		})
	}
}

// TestUnsignedThinkingFilterLeavesTheConversationAlone: Stream filters the copy
// it sends. The caller's messages, blocks included, are as they were.
func TestUnsignedThinkingFilterLeavesTheConversationAlone(t *testing.T) {
	rp := &replayProvider{body: []byte(textOnlySSE)}
	pm := &providerModel{p: rp, model: "m", api: provider.APIAnthropicMessages}
	msgs := []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Text: "LOCAL"}, "a1"), userMsg("q2")}
	if err := pm.Stream(context.Background(), agent.Request{Messages: msgs}, func(agent.Event) {}); err != nil {
		t.Fatal(err)
	}
	if len(msgs[1].Content) != 2 || msgs[1].Content[0].Thinking == nil || msgs[1].Content[0].Thinking.Text != "LOCAL" {
		t.Errorf("the caller's message was changed: %+v", msgs[1])
	}
	if got := firstThinking(providerMessagesToAgent(rp.reqs[0].Messages)); got != nil {
		t.Errorf("the provider request still holds thinking: %+v", got)
	}
}

// providerMessagesToAgent maps just the thinking blocks of msgs back to agent
// messages, so firstThinking can look for one in a provider.Request.
func providerMessagesToAgent(msgs []provider.Message) []agent.Message {
	out := make([]agent.Message, len(msgs))
	for i, m := range msgs {
		out[i].Role = agent.Role(m.Role)
		for _, b := range m.Content {
			if b.Kind == provider.BlockThinking && b.Thinking != nil {
				out[i].Content = append(out[i].Content, agent.Block{
					Kind:     agent.BlockThinking,
					Thinking: &agent.Thinking{Text: b.Thinking.Text, Signature: b.Thinking.Signature, Redacted: b.Thinking.Redacted},
				})
			}
		}
	}
	return out
}

// waitTurns blocks until c has seen n TurnCompleteMsg, failing on a
// TurnErrorMsg or after 20 seconds.
func waitTurns(t *testing.T, a *App, c *collector, n int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		msgs := c.snapshot()
		done := 0
		for _, m := range msgs {
			switch v := m.(type) {
			case tui.TurnCompleteMsg:
				done++
			case tui.TurnErrorMsg:
				t.Fatalf("turn failed: %+v", v)
			}
		}
		if done >= n {
			a.inFlight.Wait()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("saw %d of %d turns complete", done, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestModelSwitchFromChatReasoningToMessages runs the /model path end to end:
// a turn on an openai-chat endpoint that replays the recorded reasoning stream
// (so the conversation holds an unsigned thinking block), SetMainEndpoint to an
// anthropic-messages endpoint, then a turn there. The bytes the Messages server
// receives must hold no thinking block.
func TestModelSwitchFromChatReasoningToMessages(t *testing.T) {
	sse, err := os.ReadFile(filepath.Join("..", "..", "testdata", "probe", "lmstudio",
		"2026-12-22T0913Z", "qwen_qwen3.5-9b", "C3-reasoning.sse"))
	if err != nil {
		t.Fatal(err)
	}
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse)
	}))
	t.Cleanup(chat.Close)
	msgs := newBodyRecorder(t)

	cfg := config.Defaults()
	cfg.Provider.Default = "local"
	cfg.Provider.Endpoints["local"] = config.EndpointConfig{
		API: "openai-chat", BaseURL: chat.URL, Auth: "bearer", APIKeyEnv: "LOCAL_KEY", Model: "qwen/qwen3.5-9b",
	}
	cfg.Provider.Endpoints["msgs"] = config.EndpointConfig{
		API: "anthropic-messages", BaseURL: msgs.srv.URL, Auth: "x-api-key", APIKeyEnv: "MSGS_KEY", Model: "m",
	}
	c := newCollector(-1)
	a := testAppWithConfig(t, cfg, c)
	t.Cleanup(a.Close)
	a.SetSessionID("sess-switch")
	a.SetVersion("test")
	getenv := func(string) string { return "sk-test" }
	a.SetGetenv(getenv)

	a.Submit("first question", getenv)
	waitTurns(t, a, c, 1)

	// Control: the chat turn did produce reasoning, so the filter has work to do.
	reasoned := false
	for _, m := range c.snapshot() {
		if _, ok := m.(tui.ThinkingDeltaMsg); ok {
			reasoned = true
		}
	}
	if !reasoned {
		t.Fatal("the recorded chat stream produced no thinking delta; the test would filter nothing")
	}

	if err := a.SetMainEndpoint("msgs"); err != nil {
		t.Fatalf("SetMainEndpoint: %v", err)
	}
	a.Submit("second question", getenv)
	waitTurns(t, a, c, 2)

	body := msgs.last(t)
	if !strings.Contains(body, "first question") || !strings.Contains(body, "second question") {
		t.Fatalf("the Messages request does not carry the history:\n%s", body)
	}
	if strings.Contains(body, `"thinking"`) || strings.Contains(body, "redacted_thinking") {
		t.Errorf("the Messages request carries a thinking block:\n%s", body)
	}
}
