package app

// Wiring tests for the offline network guard (D-m7-d6-network-guard): with offline
// on, the provider clients defaultProviderBuilder builds and the App's model
// discovery go through the guarded transport; with it off, they do not. None of
// them needs the network: 192.0.2.1 is a documentation address, and the guarded
// transport refuses it before it connects.

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/telemetry"
)

// refusalText is the start of the error the guarded transport gives for 192.0.2.1.
const refusalText = "offline: refusing to connect to 192.0.2.1:8080 (not a loopback address)"

// guardedURL is a base_url whose address the guard refuses.
const guardedURL = "https://192.0.2.1:8080/v1" // https: the adapters accept http only on loopback

// guardCfg returns the defaults with offline set as given.
func guardCfg(offline bool) config.Config {
	cfg := config.Defaults()
	cfg.Provider.Offline = offline
	return cfg
}

// TestOfflineHTTPClient: nil with offline off (each adapter keeps its own client);
// with it on, a client whose transport has no proxy and refuses a non-loopback
// address.
func TestOfflineHTTPClient(t *testing.T) {
	off := testAppWithConfig(t, guardCfg(false), newCollector(-1))
	t.Cleanup(off.Close)
	if c := off.offlineHTTPClient(); c != nil {
		t.Errorf("offline off: client = %+v, want nil", c)
	}

	on := testAppWithConfig(t, guardCfg(true), newCollector(-1))
	t.Cleanup(on.Close)
	c := on.offlineHTTPClient()
	if c == nil {
		t.Fatal("offline on: client is nil")
	}
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("offline on: transport is %T, want *http.Transport", c.Transport)
	}
	if tr.Proxy != nil {
		t.Error("offline on: the transport has a Proxy func, want none")
	}
	c.Timeout = 5 * time.Second // a guard that stops refusing fails in seconds
	if _, err := c.Get(guardedURL + "/models"); err == nil || !strings.Contains(err.Error(), refusalText) {
		t.Errorf("GET %s: err = %v, want the offline refusal", guardedURL, err)
	}
}

// TestOfflineHTTPClientIsSharedAcrossBuilds: with offline on, every call gets the
// same client, and so the same transport and pool (a new one per provider build
// orphaned its idle connections); with offline off, every call is nil.
func TestOfflineHTTPClientIsSharedAcrossBuilds(t *testing.T) {
	on := testAppWithConfig(t, guardCfg(true), newCollector(-1))
	t.Cleanup(on.Close)
	c1, c2 := on.offlineHTTPClient(), on.offlineHTTPClient()
	if c1 == nil || c1 != c2 {
		t.Fatalf("offline on: clients %p and %p, want the same non-nil client", c1, c2)
	}
	if c1.Transport != c2.Transport {
		t.Error("offline on: the two clients have different transports")
	}

	off := testAppWithConfig(t, guardCfg(false), newCollector(-1))
	t.Cleanup(off.Close)
	for i := 0; i < 2; i++ {
		if c := off.offlineHTTPClient(); c != nil {
			t.Errorf("offline off, call %d: client = %+v, want nil", i+1, c)
		}
	}
}

// TestDefaultProviderBuilderOfflineUsesTheGuardedClient: through the real builder,
// each adapter's client is guarded when offline is on. The endpoint's base_url is
// a non-loopback address (config.MayCallEndpoint, the first line, is not in this
// path: buildProvider is not called), so a stream that reaches it must be refused
// by the transport, and the error must say so.
func TestDefaultProviderBuilderOfflineUsesTheGuardedClient(t *testing.T) {
	a := testAppWithConfig(t, guardCfg(true), newCollector(-1))
	t.Cleanup(a.Close)
	for _, api := range []string{"openai-chat", "anthropic-messages"} {
		ep := config.EndpointConfig{BaseURL: guardedURL, API: api, Auth: "bearer", APIKeyEnv: "K", Model: "m"}
		p, err := a.defaultProviderBuilder("mine", ep, "sk-test", "1.0.0", "sess", telemetry.Disabled())
		if err != nil {
			t.Fatalf("%s: build: %v", api, err)
		}
		req := provider.Request{
			Model:     "m",
			MaxTokens: 16,
			Messages:  []provider.Message{{Role: provider.RoleUser, Content: []provider.Block{{Kind: provider.BlockText, Text: "hi"}}}},
		}
		// Bounded, so a guard that stops refusing fails this test in seconds and
		// does not leave it waiting on an address nothing answers at.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err = p.Stream(ctx, req, func(provider.StreamEvent) {})
		cancel()
		if err == nil || !strings.Contains(err.Error(), refusalText) {
			t.Errorf("%s: Stream err = %v, want one containing %q", api, err, refusalText)
		}
		if err != nil && strings.Contains(err.Error(), "sk-test") {
			t.Errorf("%s: the error holds the key: %v", api, err)
		}
	}
}

// TestDefaultProviderBuilderOfflineOffSetsNoClient: with offline off, the client
// the builder passes down is nil, so the adapters build the one they always have
// (an adapter's own client is not visible from outside it, so the check is on the
// value the builder passes, and that the build still works).
func TestDefaultProviderBuilderOfflineOffSetsNoClient(t *testing.T) {
	a := testAppWithConfig(t, guardCfg(false), newCollector(-1))
	t.Cleanup(a.Close)
	if c := a.offlineHTTPClient(); c != nil {
		t.Fatalf("client = %+v, want nil with offline off", c)
	}
	// And the build still works.
	ep := config.EndpointConfig{BaseURL: "https://example.test/v1", API: "openai-chat", Auth: "bearer", APIKeyEnv: "K", Model: "m"}
	if _, err := a.defaultProviderBuilder("mine", ep, "sk-test", "1.0.0", "sess", telemetry.Disabled()); err != nil {
		t.Fatal(err)
	}
}

// TestDiscoveryFetch: nil with offline off (NewDiscoveryCache then uses
// model.Discover); with it on, a fetch whose request is refused at connect for a
// non-loopback address, and whose error holds no key.
func TestDiscoveryFetch(t *testing.T) {
	if f := discoveryFetch(nil); f != nil {
		t.Error("offline off: fetch is not nil")
	}
	f := discoveryFetch(newGuardedClient(true))
	if f == nil {
		t.Fatal("offline on: fetch is nil")
	}
	_, err := f(context.Background(), guardedURL, "sk-secret") // bounded by DiscoverTimeout
	if err == nil || !strings.Contains(err.Error(), refusalText) {
		t.Fatalf("err = %v, want the offline refusal", err)
	}
	if strings.Contains(err.Error(), "sk-secret") {
		t.Errorf("the error holds the key: %v", err)
	}
}

// TestNewBuildsTheDiscoveryCacheFromTheOfflineSetting: the App's own cache, built
// by New, asks through the guarded fetch when offline is on. models() is the cache
// the /model picker reads.
func TestNewBuildsTheDiscoveryCacheFromTheOfflineSetting(t *testing.T) {
	a := testAppWithConfig(t, guardCfg(true), newCollector(-1))
	t.Cleanup(a.Close)
	_, err := a.discovery.Models(context.Background(), "x", guardedURL, "")
	if err == nil || !strings.Contains(err.Error(), refusalText) {
		t.Fatalf("err = %v, want the offline refusal from the App's own cache", err)
	}
}
