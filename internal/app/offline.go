package app

// Offline mode (m7-d6). With [provider] offline = true or --offline, Kirsch
// calls only endpoints on this machine: a base_url whose host is loopback
// (the lowercase name localhost, 127.0.0.0/8, ::1), decided by
// config.MayCallEndpoint on top of config.IsLoopbackBaseURL. Every rule about it
// lives in this file and goes through config.MayCallEndpoint, so there is one
// definition of "may this endpoint be called" (shared with `kirsch doctor` and
// `kirsch models`, which is why it is in internal/config and not here).
//
// The rules, in the order a run meets them:
//   - CheckOffline refuses to start when a setting names a remote endpoint
//     (--model, or the configured main when --model is not given;
//     [models].compact, [models].quick, each [models].fallback). A --model
//     endpoint stays the main for the whole run, so the configured main is not
//     checked when --model is given (see CheckOffline).
//   - SetStartupMainEndpoint (--model), the agent profile checks and the resume
//     restores refuse a remote endpoint the same way.
//   - /model leaves remote endpoints out (ModelChoices, DiscoverChoices) and
//     refuses one that is named (setMain).
//   - buildProvider, the one place a provider client is built, refuses a remote
//     endpoint as a last guard, so even a path the rules above missed sends no
//     request.
//
// An endpoint that is configured but named by no role is not an error: the
// built-in anthropic endpoint always exists.

import (
	"fmt"
	"net/http"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/netguard"
	"github.com/djm56/kirsch/internal/provider"
)

// offlineWhy is the reason text every offline refusal ends with. It says offline
// mode refuses the endpoint and gives the test applied to it, including the
// lowercase rule, so a refused LOCALHOST (on this machine, but not accepted) is
// explained as well as a remote host.
const offlineWhy = `which offline mode refuses (base_url host must be "localhost" in lowercase or a loopback address)`

// OfflineRefusal is the error for what (a role such as "[models].fallback", or
// "--model") naming the endpoint called name, which offline mode refuses. The
// text names the role and the endpoint and says why.
func OfflineRefusal(what, name string) error {
	return fmt.Errorf("offline: %s names %q, %s", what, name, offlineWhy)
}

// mayCall is config.MayCallEndpoint with the App's offline setting.
func (a *App) mayCall(ep config.EndpointConfig) bool {
	return config.MayCallEndpoint(a.cfg.Provider.Offline, ep)
}

// newGuardedClient builds the App's one guarded HTTP client, called once by New:
// with offline on, a client whose transport uses no proxy and refuses to connect
// to any address that is not loopback (netguard.Transport, the second line behind
// config.MayCallEndpoint: it also catches a name that resolves elsewhere); with
// offline off, nil. Building it once means every provider build and the discovery
// cache share one connection pool, so keep-alive connections are reused and none
// is orphaned by a dropped transport; App.Close closes the idle ones.
func newGuardedClient(offline bool) *http.Client {
	if !offline {
		return nil
	}
	return &http.Client{Transport: netguard.Transport()}
}

// offlineHTTPClient returns the HTTP client the provider adapters must send with:
// the App's guardedClient, the same one on every call, so all builds share one
// pool; nil with offline off, so each adapter makes the client it always has. It is
// set in New and not written after, so the answer does not change during a run.
// The adapters copy the client and set their own redirect refusal on the copy; the
// copy shares the transport, and so the pool.
func (a *App) offlineHTTPClient() *http.Client {
	return a.guardedClient
}

// discoveryFetch returns the fetch the App's DiscoveryCache is built with: given
// the guarded client (offline on), model discovery over its transport, so
// discovery shares the provider clients' pool (redirect refusal, timeout and key
// redaction kept); given nil (offline off), nil, which NewDiscoveryCache reads as
// model.Discover.
func discoveryFetch(guarded *http.Client) model.DiscoveryFetch {
	if guarded == nil {
		return nil
	}
	return model.DiscoverVia(guarded.Transport)
}

// buildProvider builds the provider client for endpoint name through
// a.providerBuilder. It refuses, without calling the builder, an endpoint that
// offline mode does not allow, so no client exists for it and no request can be
// sent. The error says offline mode is the reason.
func (a *App) buildProvider(name string, ep config.EndpointConfig, key string) (provider.Provider, error) {
	if !a.mayCall(ep) {
		return nil, OfflineRefusal("the endpoint in use", name)
	}
	return a.providerBuilder(name, ep, key, a.version, a.sessionID, a.log)
}

// CheckOffline is the start check. With offline off it returns nil. With it on
// it returns an error for the first setting, in this order, that names an
// endpoint offline mode refuses: --model when set; otherwise the configured main
// ([models].main, else [provider].default); then [models].compact,
// [models].quick and each [models].fallback entry. With --model given the
// configured main is not checked, because it can never come into effect: the
// --model override (mainOverride, set by SetStartupMainEndpoint) is never
// cleared, endpointFor returns the override before anything else (so /agent none,
// a /reload of profiles and NewSession leave the main where it is), a resume keeps
// the flag (restoreMainChoice does not read the log's model_changed event), and
// buildProvider refuses a remote endpoint as the last guard. Each check is
// labelled by the setting it reads, not by what is in effect. The error names the
// setting and the endpoint. A name the config does not hold is skipped;
// cfg.Validate reports it. Call it after SetStartupMainEndpoint and
// SetStartupAgent and before the TUI starts, so a refusal stops the start with
// no request sent.
func (a *App) CheckOffline() error {
	if !a.cfg.Provider.Offline {
		return nil
	}
	a.mu.Lock()
	override := a.mainOverride
	a.mu.Unlock()
	// The list of settings and their order are shared with `kirsch doctor`
	// (config.OfflineSettings), so the two cannot drift apart.
	if s, bad := config.FirstOfflineRefusal(a.cfg, override); bad {
		return OfflineRefusal(s.What, s.Endpoint)
	}
	return nil
}
