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
	"github.com/djm56/kirsch/internal/provider/anthropic"
	"github.com/djm56/kirsch/internal/session"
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

// bodyRecorder is an httptest server that answers every request with one fixed
// SSE stream and keeps each request body it received.
type bodyRecorder struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []string
}

// newBodyRecorder starts a recorder that answers with textOnlySSE.
func newBodyRecorder(t *testing.T) *bodyRecorder {
	t.Helper()
	return newSSERecorder(t, []byte(textOnlySSE))
}

// newSSERecorder starts a recorder that answers every request with sse, and
// registers its shutdown with t.
func newSSERecorder(t *testing.T, sse []byte) *bodyRecorder {
	t.Helper()
	r := &bodyRecorder{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.bodies = append(r.bodies, string(b))
		r.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse)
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

// TestMessagesEndpointDropsChatThinking sends a history through a real Messages
// client to a test server and reads the bytes it received. A thinking block of
// origin openai-chat must not be sent; a block of empty origin must be, unchanged,
// whether it is signed, unsigned (the opencode qwen stream sends an empty
// signature) or redacted. A thinking-only chat message is dropped whole, and so
// is a thinking block with no payload (nil Thinking), on this path too.
func TestMessagesEndpointDropsChatThinking(t *testing.T) {
	nilPayload := agent.Message{Role: agent.RoleAssistant, Content: []agent.Block{
		{Kind: agent.BlockThinking},
		{Kind: agent.BlockText, Text: "a1"},
	}}
	tests := []struct {
		name string
		msgs []agent.Message
		// want are substrings the body must hold, absent those it must not.
		want, absent []string
	}{
		{
			name:   "chat thinking beside text is dropped",
			msgs:   []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Text: "LOCAL-REASONING", Origin: "openai-chat"}, "a1"), userMsg("q2")},
			want:   []string{`"a1"`},
			absent: []string{`"type":"thinking"`, "LOCAL-REASONING", "redacted_thinking"},
		},
		{
			name:   "chat thinking carrying a signature is dropped too",
			msgs:   []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Text: "LOCAL-REASONING", Signature: "sigchat", Origin: "openai-chat"}, "a1"), userMsg("q2")},
			want:   []string{`"a1"`},
			absent: []string{`"type":"thinking"`, "LOCAL-REASONING", "sigchat"},
		},
		{
			name:   "unsigned thinking of empty origin is sent",
			msgs:   []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Text: "EMPTY-SIG-REASONING"}, "a1"), userMsg("q2")},
			want:   []string{`"type":"thinking"`, "EMPTY-SIG-REASONING", `"signature":""`},
			absent: []string{"redacted_thinking"},
		},
		{
			name:   "signed thinking is sent",
			msgs:   []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Text: "SIGNED-REASONING", Signature: "sig123"}, "a1"), userMsg("q2")},
			want:   []string{`"type":"thinking"`, "SIGNED-REASONING", `"signature":"sig123"`},
			absent: []string{"redacted_thinking"},
		},
		{
			name:   "redacted thinking is sent",
			msgs:   []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Redacted: true, Data: "REDACTED-DATA"}, "a1"), userMsg("q2")},
			want:   []string{"redacted_thinking", "REDACTED-DATA"},
			absent: nil,
		},
		{
			name:   "chat thinking-only message is dropped whole",
			msgs:   []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Text: "LOCAL-REASONING", Origin: "openai-chat"}, ""), userMsg("q2")},
			want:   []string{`"q1"`, `"q2"`},
			absent: []string{`"type":"thinking"`, "LOCAL-REASONING", `"role":"assistant"`},
		},
		{
			name:   "a thinking block with no payload is dropped, the text beside it is sent",
			msgs:   []agent.Message{userMsg("q1"), nilPayload, userMsg("q2")},
			want:   []string{`"a1"`},
			absent: []string{`"type":"thinking"`, "redacted_thinking"},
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

// TestChatThinkingFilterLeavesTheConversationAlone: Stream filters the copy it
// sends. The caller's messages, blocks included, are as they were. The model is
// hand-built with an empty api, which is a Messages endpoint as in production.
func TestChatThinkingFilterLeavesTheConversationAlone(t *testing.T) {
	rp := &replayProvider{body: []byte(textOnlySSE)}
	pm := &providerModel{p: rp, model: "m"}
	msgs := []agent.Message{userMsg("q1"), thinkingMsg(agent.Thinking{Text: "LOCAL", Origin: "openai-chat"}, "a1"), userMsg("q2")}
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

// TestThinkingOriginFailsSafeForNewAPIs pins the inverted rule: thinkingOrigin
// leaves "" and anthropic-messages unlabelled and labels every other api with its
// own name, and a Messages endpoint drops a block with any non-empty origin, so
// an adapter added later is filtered with no change to the filter.
func TestThinkingOriginFailsSafeForNewAPIs(t *testing.T) {
	for api, want := range map[string]string{
		"":                            "",
		provider.APIAnthropicMessages: "",
		provider.APIOpenAIChat:        "openai-chat",
		"future-api":                  "future-api",
	} {
		if got := thinkingOrigin(api); got != want {
			t.Errorf("thinkingOrigin(%q) = %q, want %q", api, got, want)
		}
	}

	rp := &replayProvider{body: []byte(textOnlySSE)}
	pm := &providerModel{p: rp, model: "m", api: provider.APIAnthropicMessages}
	msgs := []agent.Message{
		userMsg("q1"),
		thinkingMsg(agent.Thinking{Text: "FUTURE", Origin: thinkingOrigin("future-api")}, "a1"),
		userMsg("q2"),
	}
	if err := pm.Stream(context.Background(), agent.Request{Messages: msgs}, func(agent.Event) {}); err != nil {
		t.Fatal(err)
	}
	if got := firstThinking(providerMessagesToAgent(rp.reqs[0].Messages)); got != nil {
		t.Errorf("a block labelled future-api reached a Messages endpoint: %+v", got)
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
	if strings.Contains(body, `"type":"thinking"`) || strings.Contains(body, "redacted_thinking") {
		t.Errorf("the Messages request carries a thinking block:\n%s", body)
	}
}

// builtModel builds the agent.Model for ep the way production does: through
// defaultProviderBuilder and newProviderModel, not a hand-built value.
func builtModel(t *testing.T, a *App, name string, ep config.EndpointConfig) *providerModel {
	t.Helper()
	prov, err := a.defaultProviderBuilder(name, ep, "sk-test", "1.0.0", "sess", telemetry.Disabled())
	if err != nil {
		t.Fatal(err)
	}
	return a.newProviderModel(name, prov, ep)
}

// TestMessagesEndpointKeepsItsOwnEmptySignature is the C1 case. A Messages
// endpoint (the recorded opencode qwen stream) sends thinking with an empty
// signature. The next request must carry that block back with "signature":"",
// as it did before openai-chat thinking was filtered; the filter acts on the
// block's origin, not on its signature.
func TestMessagesEndpointKeepsItsOwnEmptySignature(t *testing.T) {
	sse, err := os.ReadFile(filepath.Join(sigFixtures, "2026-10-22/qwen3.8-flash/say-hello.sse"))
	if err != nil {
		t.Fatal(err)
	}
	rec := newSSERecorder(t, sse)
	a := testAppWithConfig(t, config.Defaults(), newCollector(-1))
	t.Cleanup(a.Close)
	pm := builtModel(t, a, "msgs", config.EndpointConfig{
		API: "anthropic-messages", BaseURL: rec.srv.URL, Auth: "x-api-key", APIKeyEnv: "K", Model: "qwen3.8-flash",
	})

	ag := &agent.Agent{Model: pm, Tools: noTools{}, MaxTokens: 64}
	conv := &agent.Conversation{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := ag.Turn(ctx, conv, "say hello", nil); err != nil {
		t.Fatalf("first Turn: %v", err)
	}
	th := firstThinking(conv.Messages)
	if th == nil || th.Signature != "" || th.Text == "" {
		t.Fatalf("control: the stream should leave an unsigned thinking block with text, got %+v", th)
	}
	if th.Origin != "" {
		t.Errorf("a Messages endpoint's thinking has Origin %q, want empty", th.Origin)
	}
	if err := ag.Turn(ctx, conv, "and again", nil); err != nil {
		t.Fatalf("second Turn: %v", err)
	}
	body := rec.last(t)
	if !strings.Contains(body, `"type":"thinking"`) || !strings.Contains(body, `"signature":""`) {
		t.Errorf("the second request lost the empty-signature thinking block:\n%s", body)
	}
}

// TestChatThinkingOriginSurvivesSaveAndResume runs an openai-chat turn that
// reasons, saves the session, resumes it, and sends the resumed conversation to a
// Messages endpoint. The block carries origin openai-chat at every stage and the
// Messages request holds no thinking block.
func TestChatThinkingOriginSurvivesSaveAndResume(t *testing.T) {
	sse, err := os.ReadFile(filepath.Join("..", "..", "testdata", "probe", "lmstudio",
		"2026-12-22T0913Z", "qwen_qwen3.5-9b", "C3-reasoning.sse"))
	if err != nil {
		t.Fatal(err)
	}
	chat := newSSERecorder(t, sse)
	msgs := newBodyRecorder(t)
	a := testAppWithConfig(t, config.Defaults(), newCollector(-1))
	t.Cleanup(a.Close)
	chatPM := builtModel(t, a, "local", config.EndpointConfig{
		API: "openai-chat", BaseURL: chat.srv.URL, Auth: "bearer", APIKeyEnv: "K", Model: "qwen/qwen3.5-9b",
	})
	msgsPM := builtModel(t, a, "msgs", config.EndpointConfig{
		API: "anthropic-messages", BaseURL: msgs.srv.URL, Auth: "x-api-key", APIKeyEnv: "K", Model: "m",
	})

	path := filepath.Join(t.TempDir(), "session.jsonl")
	store, err := session.New(path, session.WithCadence(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conv := &agent.Conversation{}
	ag := &agent.Agent{Model: chatPM, Tools: noTools{}, Recorder: store, MaxTokens: 64}
	if err := ag.Turn(ctx, conv, "first question", nil); err != nil {
		t.Fatalf("chat Turn: %v", err)
	}
	if err := store.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if th := firstThinking(conv.Messages); th == nil || th.Origin != "openai-chat" {
		t.Fatalf("control: the chat turn should leave a block of origin openai-chat, got %+v", th)
	}

	resumed, _, err := session.Resume(path)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	th := firstThinking(resumed.Messages)
	if th == nil {
		t.Fatal("control: no thinking block after resume, so the filter would have nothing to drop")
	}
	if th.Origin != "openai-chat" {
		t.Errorf("after resume Origin = %q, want openai-chat", th.Origin)
	}

	ag = &agent.Agent{Model: msgsPM, Tools: noTools{}, MaxTokens: 64}
	if err := ag.Turn(ctx, resumed, "second question", nil); err != nil {
		t.Fatalf("Messages Turn: %v", err)
	}
	body := msgs.last(t)
	if !strings.Contains(body, "first question") || !strings.Contains(body, "second question") {
		t.Fatalf("the Messages request does not carry the history:\n%s", body)
	}
	if strings.Contains(body, `"type":"thinking"`) || strings.Contains(body, "redacted_thinking") {
		t.Errorf("the Messages request carries a thinking block after resume:\n%s", body)
	}
}

// TestFallbackWiringLabelsChatReasoning runs the production path: config names a
// Messages main and an openai-chat fallback in [models].fallback, so
// resolveFallback builds the fallback target (and its api) itself. The first
// request to main fails, the fallback answers with the recorded reasoning stream,
// and a second turn on main must then send no thinking block. Without the api
// field in resolveFallback the fallback's block is unlabelled and goes out.
func TestFallbackWiringLabelsChatReasoning(t *testing.T) {
	sse, err := os.ReadFile(filepath.Join("..", "..", "testdata", "probe", "lmstudio",
		"2026-12-22T0913Z", "qwen_qwen3.5-9b", "C3-reasoning.sse"))
	if err != nil {
		t.Fatal(err)
	}
	chat := newSSERecorder(t, sse)

	// main answers its first request with a 400 (not retried) and every later one
	// with a text reply; it keeps each body.
	var (
		mu     sync.Mutex
		bodies []string
	)
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		n := len(bodies)
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"boom"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(textOnlySSE))
	}))
	t.Cleanup(main.Close)

	cfg := config.Defaults()
	cfg.Provider.Default = "msgs"
	cfg.Provider.Endpoints["msgs"] = config.EndpointConfig{
		API: "anthropic-messages", BaseURL: main.URL, Auth: "x-api-key", APIKeyEnv: "MSGS_KEY", Model: "m",
	}
	cfg.Provider.Endpoints["local"] = config.EndpointConfig{
		API: "openai-chat", BaseURL: chat.srv.URL, Auth: "bearer", APIKeyEnv: "LOCAL_KEY", Model: "qwen/qwen3.5-9b",
	}
	cfg.Models.Fallback = []string{"local"}
	c := newCollector(-1)
	a := testAppWithConfig(t, cfg, c)
	t.Cleanup(a.Close)
	a.SetSessionID("sess-fallback-wiring")
	a.SetVersion("test")
	getenv := func(string) string { return "sk-test" }
	a.SetGetenv(getenv)

	a.Submit("first question", getenv)
	waitTurns(t, a, c, 1)

	// Control: main failed, the fallback answered, and its reply held reasoning.
	mu.Lock()
	failed := len(bodies) == 1
	mu.Unlock()
	if !failed {
		t.Fatal("control: main should have received exactly one request before the fallback answered")
	}
	reasoned := false
	for _, m := range c.snapshot() {
		if _, ok := m.(tui.ThinkingDeltaMsg); ok {
			reasoned = true
		}
	}
	if !reasoned {
		t.Fatal("control: the fallback produced no thinking delta; the test would filter nothing")
	}

	a.Submit("second question", getenv)
	waitTurns(t, a, c, 2)

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("main received %d requests, want 2", len(bodies))
	}
	body := bodies[1]
	if !strings.Contains(body, "first question") || !strings.Contains(body, "second question") {
		t.Fatalf("the second Messages request does not carry the history:\n%s", body)
	}
	if strings.Contains(body, `"type":"thinking"`) || strings.Contains(body, "redacted_thinking") {
		t.Errorf("the second Messages request carries the fallback's thinking block:\n%s", body)
	}
}

// TestFallbackReplyCarriesTheFallbackAPI: a reply answered by the fallback is
// labelled with the fallback's api, not main's, and a reply from main with main's.
func TestFallbackReplyCarriesTheFallbackAPI(t *testing.T) {
	thinkingOrigins := func(evs []agent.Event) []string {
		var out []string
		for _, e := range evs {
			if e.Type == agent.EventThinkingDone && e.Thinking != nil {
				out = append(out, e.Thinking.Origin)
			}
		}
		return out
	}

	t.Run("fallback is openai-chat, main is Messages", func(t *testing.T) {
		main := &scriptProvider{err: kindErr(anthropic.KindUnavailable)}
		fb := &scriptProvider{events: []provider.StreamEvent{evThinkDone(), evText("fb"), evDone()}}
		f := newFallbackFixture(main, fb)
		f.pm.api = provider.APIAnthropicMessages
		f.pm.fallback.api = provider.APIOpenAIChat
		if err := f.run(context.Background(), fallbackReq()); err != nil {
			t.Fatalf("Stream: %v", err)
		}
		if got := thinkingOrigins(f.got); len(got) != 1 || got[0] != "openai-chat" {
			t.Errorf("origins of the fallback's thinking = %q, want [openai-chat]", got)
		}
	})

	t.Run("main is openai-chat, fallback is Messages", func(t *testing.T) {
		main := &scriptProvider{err: kindErr(anthropic.KindUnavailable)}
		fb := &scriptProvider{events: []provider.StreamEvent{evThinkDone(), evText("fb"), evDone()}}
		f := newFallbackFixture(main, fb)
		f.pm.api = provider.APIOpenAIChat
		f.pm.fallback.api = provider.APIAnthropicMessages
		if err := f.run(context.Background(), fallbackReq()); err != nil {
			t.Fatalf("Stream: %v", err)
		}
		if got := thinkingOrigins(f.got); len(got) != 1 || got[0] != "" {
			t.Errorf("origins of the fallback's thinking = %q, want [\"\"]", got)
		}
	})

	t.Run("main answers", func(t *testing.T) {
		main := &scriptProvider{events: []provider.StreamEvent{evThinkDone(), evText("hi"), evDone()}}
		fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
		f := newFallbackFixture(main, fb)
		f.pm.api = provider.APIOpenAIChat
		f.pm.fallback.api = provider.APIAnthropicMessages
		if err := f.run(context.Background(), fallbackReq()); err != nil {
			t.Fatalf("Stream: %v", err)
		}
		if got := thinkingOrigins(f.got); len(got) != 1 || got[0] != "openai-chat" {
			t.Errorf("origins of main's thinking = %q, want [openai-chat]", got)
		}
	})
}
