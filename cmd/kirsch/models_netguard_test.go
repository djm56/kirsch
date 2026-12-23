package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
)

// discoverCfg is a config with one discover endpoint, "lm", on baseURL.
func discoverCfg(offline bool, baseURL string) config.Config {
	cfg := config.Defaults()
	cfg.Provider.Offline = offline
	cfg.Provider.Endpoints["lm"] = config.EndpointConfig{BaseURL: baseURL, API: "openai-chat", Auth: "none", Model: "m", Thinking: "off", Discover: true}
	return cfg
}

// TestDiscoverEndpointsUsesTheGuardedFetchOnlyOffline: entry point
// discoverEndpoints. The guarded fetch (offlineFetch) is swapped for a recording
// one. With offline on, discovery asks it for the request and sends the endpoint's
// request through it; with offline off, it is not asked, and the request is
// model.Discover's, which reaches the loopback test server.
func TestDiscoverEndpointsUsesTheGuardedFetchOnlyOffline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"from-server"}]}`))
	}))
	t.Cleanup(srv.Close)

	var built, fetched int
	orig := offlineFetch
	t.Cleanup(func() { offlineFetch = orig })
	offlineFetch = func() model.DiscoveryFetch {
		built++
		return func(context.Context, string, string) ([]string, error) {
			fetched++
			return []string{"from-guard"}, nil
		}
	}

	var stderr bytes.Buffer
	getenv := func(string) string { return "" }

	got := discoverEndpoints(context.Background(), &stderr, discoverCfg(true, srv.URL+"/v1"), getenv)
	if built != 1 || fetched != 1 || strings.Join(got["lm"], ",") != "from-guard" {
		t.Errorf("offline on: built %d, fetched %d, ids %v; want 1, 1, [from-guard]", built, fetched, got["lm"])
	}

	built, fetched = 0, 0
	got = discoverEndpoints(context.Background(), &stderr, discoverCfg(false, srv.URL+"/v1"), getenv)
	if built != 0 || fetched != 0 || strings.Join(got["lm"], ",") != "from-server" {
		t.Errorf("offline off: built %d, fetched %d, ids %v; want 0, 0, [from-server]", built, fetched, got["lm"])
	}
}

// TestOfflineFetchRefusesANonLoopbackAddress: the real offlineFetch, unswapped,
// refuses a non-loopback address at connect, with an error that names it and holds
// no key, and reaches a loopback server. No network is needed: 192.0.2.1 is a
// documentation address and the refusal comes before any connect.
func TestOfflineFetchRefusesANonLoopbackAddress(t *testing.T) {
	_, err := offlineFetch()(context.Background(), "https://192.0.2.1:8080/v1", "sk-secret")
	if err == nil || !strings.Contains(err.Error(), "offline: refusing to connect to 192.0.2.1:8080 (not a loopback address)") {
		t.Fatalf("err = %v, want the offline refusal", err)
	}
	if strings.Contains(err.Error(), "sk-secret") {
		t.Errorf("the error holds the key: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"ok"}]}`))
	}))
	t.Cleanup(srv.Close)
	ids, err := offlineFetch()(context.Background(), srv.URL+"/v1", "")
	if err != nil || len(ids) != 1 || ids[0] != "ok" {
		t.Errorf("loopback: ids %v, err %v", ids, err)
	}
}
