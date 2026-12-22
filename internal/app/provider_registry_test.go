package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/provider/anthropic"
	"github.com/djm56/kirsch/internal/provider/openaichat"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
)

// TestProviderRegistryHasEveryAPI fails when a name in provider.APINames has no
// builder in the app's registry, which is what lets config accept a value the
// app cannot build.
func TestProviderRegistryHasEveryAPI(t *testing.T) {
	got := providerRegistry().Names()
	want := provider.APINames() // sorted already
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("registered = %v, provider.APINames = %v", got, want)
	}
}

// TestDefaultProviderBuilderPicksTheAdapterByAPI: an endpoint's api chooses the
// client type; an empty api (a hand-built endpoint, or a file without the key)
// and "anthropic-messages" both build the Messages client.
func TestDefaultProviderBuilderPicksTheAdapterByAPI(t *testing.T) {
	a := testAppWithConfig(t, config.Defaults(), newCollector(-1))
	t.Cleanup(a.Close)
	base := config.EndpointConfig{BaseURL: "https://example.test/v1", Auth: "bearer", APIKeyEnv: "K", Model: "m"}
	for _, tc := range []struct {
		api  string
		want string
	}{
		{"", "*anthropic.Client"},
		{"anthropic-messages", "*anthropic.Client"},
		{"openai-chat", "*openaichat.Client"},
	} {
		ep := base
		ep.API = tc.api
		p, err := a.defaultProviderBuilder("mine", ep, "sk-test", "1.0.0", "sess", telemetry.Disabled())
		if err != nil {
			t.Fatalf("api %q: %v", tc.api, err)
		}
		var got string
		switch p.(type) {
		case *anthropic.Client:
			got = "*anthropic.Client"
		case *openaichat.Client:
			got = "*openaichat.Client"
		}
		if got != tc.want {
			t.Errorf("api %q built %T, want %s", tc.api, p, tc.want)
		}
	}

	ep := base
	ep.API = "gemini"
	if _, err := a.defaultProviderBuilder("mine", ep, "sk-test", "1.0.0", "sess", telemetry.Disabled()); err == nil ||
		!strings.Contains(err.Error(), "gemini") {
		t.Errorf("unknown api: err = %v, want one naming it", err)
	}
}

// TestFallbackReasonCarriesAnOpenAIChatKind: main fails with an
// *openaichat.Error (wrapped, as errors.As must see through) and the hook's
// Reason is that error's Kind.
func TestFallbackReasonCarriesAnOpenAIChatKind(t *testing.T) {
	mainErr := &openaichat.Error{Kind: openaichat.KindRateLimited, Status: 429, Message: "slow down"}
	main := &scriptProvider{events: []provider.StreamEvent{evErr(mainErr)}, err: mainErr}
	fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
	f := newFallbackFixture(main, fb)
	if err := f.run(context.Background(), fallbackReq()); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if len(f.hooks) != 1 || f.hooks[0].Reason != "rate_limited" || !f.hooks[0].OK {
		t.Fatalf("hooks = %+v, want one OK with reason rate_limited", f.hooks)
	}
	if got := failureReason(&openaichat.Error{Kind: openaichat.KindAuth}); got != "auth" {
		t.Errorf("failureReason(openaichat auth) = %q", got)
	}
}

// TestSubmitThroughAnOpenAIChatEndpoint runs one real turn: the App is
// configured with an openai-chat endpoint on a test server that replays the
// recorded LM Studio C1 stream, and the turn's text reaches the UI.
func TestSubmitThroughAnOpenAIChatEndpoint(t *testing.T) {
	sse, err := os.ReadFile(filepath.Join("..", "..", "testdata", "probe", "lmstudio",
		"2026-12-22T0913Z", "qwen_qwen3.5-9b", "C1-text.sse"))
	if err != nil {
		t.Fatal(err)
	}
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse)
	}))
	t.Cleanup(srv.Close)

	cfg := config.Defaults()
	cfg.Provider.Default = "local"
	cfg.Provider.Endpoints["local"] = config.EndpointConfig{
		API: "openai-chat", BaseURL: srv.URL, Auth: "bearer", APIKeyEnv: "LOCAL_KEY",
		Model: "qwen/qwen3.5-9b", Thinking: "off",
	}
	c := newCollector(-1)
	a := testAppWithConfig(t, cfg, c)
	t.Cleanup(a.Close)
	a.SetSessionID("sess-openai-chat")
	a.SetVersion("test")

	a.Submit("ping", func(string) string { return "sk-local" })

	deadline := time.Now().Add(20 * time.Second)
	var msgs []any
	for {
		msgs = c.snapshot()
		if findMsgType[tui.TurnCompleteMsg](msgs) || findMsgType[tui.TurnErrorMsg](msgs) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no terminal message; got %d messages", len(msgs))
		}
		time.Sleep(5 * time.Millisecond)
	}
	a.inFlight.Wait()
	msgs = c.snapshot()

	if e := findMsg[tui.TurnErrorMsg](msgs); e != nil {
		t.Fatalf("turn failed: %+v", *e)
	}
	var text strings.Builder
	for _, m := range msgs {
		if d, ok := m.(tui.AssistantTextDeltaMsg); ok {
			text.WriteString(d.Delta)
		}
	}
	if got := strings.TrimSpace(text.String()); got != "pong" {
		t.Errorf("assistant text = %q, want pong", got)
	}
	if gotPath != "/chat/completions" || gotAuth != "Bearer sk-local" {
		t.Errorf("server saw path %q auth %q, want /chat/completions and a bearer token", gotPath, gotAuth)
	}
}
