package main

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/djm56/kirsch/internal/app"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
	"github.com/djm56/kirsch/internal/workspace"
)

// TestWireCallbacksWiresModelPicker: entry point wireCallbacks, the production
// wiring, over an App whose config has endpoints "alpha" (the default main) and
// "beta", which resolve a key through the lookup set with SetGetenv, and
// "gamma", which does not.
//
// Model.ModelChoices must return the App's choices (alpha and beta, in that
// order, alpha current) and leave out gamma, so the picker offers only what
// SetMainEndpoint accepts. Model.SetMainEndpoint must reach the App: switching
// to gamma returns the App's no-key error and leaves the main endpoint alone
// (the absence check), and switching to beta, the control through the same
// callback, succeeds and changes the main endpoint ActiveModelInfo reports.
func TestWireCallbacksWiresModelPicker(t *testing.T) {
	ws, err := workspace.Detect(t.TempDir())
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	log := telemetry.Disabled()
	cfg := config.Config{Provider: config.ProviderConfig{
		Default: "alpha",
		Endpoints: map[string]config.EndpointConfig{
			"alpha": {BaseURL: "https://alpha.example", Auth: "x-api-key", APIKeyEnv: "ALPHA_KEY", Model: "minimax-m3", Thinking: "off"},
			"beta":  {BaseURL: "https://beta.example", Auth: "bearer", APIKeyEnv: "BETA_KEY", Model: "claude-sonnet-5-5", Thinking: "off"},
			"gamma": {BaseURL: "https://gamma.example", Auth: "bearer", APIKeyEnv: "GAMMA_KEY", Model: "claude-sonnet-5-5", Thinking: "off"},
		},
	}}
	a := app.New(ws, cfg, log)
	t.Cleanup(func() { a.Close() })
	a.SetGetenv(func(k string) string {
		if k == "ALPHA_KEY" || k == "BETA_KEY" {
			return "k"
		}
		return ""
	})

	m := tui.New(tui.Options{Caps: tui.Caps{Colour: false, Unicode: false}})
	if m.ModelChoices != nil || m.SetMainEndpoint != nil || m.DiscoverModels != nil || m.SetMainModel != nil {
		t.Fatal("setup: a fresh model already has the picker callbacks wired, so this test proves nothing")
	}
	wireCallbacks(&m, a, log)

	want := []tui.ModelChoice{
		{Endpoint: "alpha", Model: "minimax-m3", Current: true},
		{Endpoint: "beta", Model: "claude-sonnet-5-5"},
	}
	if got := m.ModelChoices(); !reflect.DeepEqual(got, want) {
		t.Errorf("ModelChoices = %+v, want %+v", got, want)
	}

	if err := m.SetMainEndpoint("gamma"); err == nil || !strings.Contains(err.Error(), `no API key for endpoint "gamma"`) {
		t.Errorf("SetMainEndpoint(gamma) = %v, want the App's no-key error", err)
	}
	if got := a.ActiveModelInfo().Endpoint; got != "alpha" {
		t.Errorf("main endpoint after the refused switch = %q, want alpha", got)
	}
	if err := m.SetMainEndpoint("beta"); err != nil {
		t.Fatalf("SetMainEndpoint(beta) = %v, want nil", err)
	}
	if got := a.ActiveModelInfo().Endpoint; got != "beta" {
		t.Errorf("main endpoint after the switch = %q, want beta", got)
	}
}

// TestWireCallbacksWiresModelDiscovery: entry point wireCallbacks over an App
// whose "local" endpoint sets discover = true and points at an httptest server
// (loopback, so no real network) that lists two models, one of them the
// endpoint's configured model. Model.DiscoverModels must return the other as a
// discovered row and no failure; "alpha", which does not discover, is never
// asked. Model.SetMainModel must reach the App: choosing the discovered row
// changes the model ActiveModelInfo reports; the absence check through the same
// callback is "alpha", which does not discover, and the App refuses it.
func TestWireCallbacksWiresModelDiscovery(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"loc-model"},{"id":"qwen-x"}]}`))
	}))
	t.Cleanup(srv.Close)

	ws, err := workspace.Detect(t.TempDir())
	if err != nil {
		t.Fatalf("workspace.Detect: %v", err)
	}
	log := telemetry.Disabled()
	cfg := config.Config{Provider: config.ProviderConfig{
		Default: "alpha",
		Endpoints: map[string]config.EndpointConfig{
			"alpha": {BaseURL: "https://alpha.example", Auth: "x-api-key", APIKeyEnv: "ALPHA_KEY", Model: "minimax-m3", Thinking: "off"},
			"local": {BaseURL: srv.URL + "/v1", API: "openai-chat", Auth: "none", Model: "loc-model", Thinking: "off", Discover: true},
		},
	}}
	a := app.New(ws, cfg, log)
	t.Cleanup(func() { a.Close() })
	a.SetGetenv(func(k string) string {
		if k == "ALPHA_KEY" {
			return "k"
		}
		return ""
	})

	m := tui.New(tui.Options{Caps: tui.Caps{Colour: false, Unicode: false}})
	wireCallbacks(&m, a, log)
	if m.DiscoverModels == nil || m.SetMainModel == nil {
		t.Fatal("wireCallbacks left DiscoverModels or SetMainModel unwired")
	}

	got := m.DiscoverModels()
	want := []tui.ModelChoice{{Endpoint: "local", Model: "qwen-x", Discovered: true}}
	if !reflect.DeepEqual(got.Choices, want) || len(got.Failures) != 0 {
		t.Errorf("DiscoverModels = %+v, want choices %+v and no failures", got, want)
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("the server was asked %d times, want 1", n)
	}

	if err := m.SetMainModel("alpha", "qwen-x"); err == nil || !strings.Contains(err.Error(), "does not discover") {
		t.Errorf("SetMainModel(alpha, qwen-x) = %v, want the App's refusal", err)
	}
	if err := m.SetMainModel("local", "qwen-x"); err != nil {
		t.Fatalf("SetMainModel(local, qwen-x) = %v, want nil", err)
	}
	if info := a.ActiveModelInfo(); info.Endpoint != "local" || info.Model != "qwen-x" {
		t.Errorf("ActiveModelInfo = %+v, want local / qwen-x", info)
	}
}
