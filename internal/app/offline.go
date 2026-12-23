package app

// Offline mode (m7-d6). With [provider] offline = true or --offline, Kirsch
// calls only endpoints on this machine: a base_url whose host is loopback
// (localhost, 127.0.0.0/8, ::1), decided by config.IsLoopbackBaseURL. Every rule
// about it lives in this file and goes through MayCallEndpoint, so there is one
// definition of "may this endpoint be called".
//
// The rules, in the order a run meets them:
//   - CheckOffline refuses to start when a role names a remote endpoint (main as
//     in effect, [models].compact, [models].quick, each [models].fallback).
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

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/provider"
)

// offlineWhy is the reason text every offline refusal ends with. It states the
// fact (the endpoint is not on this machine) and the test applied to it.
const offlineWhy = "which is not on this machine (base_url host is not loopback)"

// MayCallEndpoint reports whether Kirsch may call ep: always when offline is
// off, and only for a loopback base_url when it is on. It is the single rule for
// offline mode; the App, `kirsch models` and every other caller use it and do
// not test for loopback themselves.
func MayCallEndpoint(offline bool, ep config.EndpointConfig) bool {
	return !offline || config.IsLoopbackBaseURL(ep.BaseURL)
}

// OfflineRefusal is the error for what (a role such as "[models].fallback", or
// "--model") naming the endpoint called name, which offline mode refuses. The
// text names the role and the endpoint and says why.
func OfflineRefusal(what, name string) error {
	return fmt.Errorf("offline: %s names %q, %s", what, name, offlineWhy)
}

// mayCall is MayCallEndpoint with the App's offline setting.
func (a *App) mayCall(ep config.EndpointConfig) bool {
	return MayCallEndpoint(a.cfg.Provider.Offline, ep)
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
// it returns an error for the first role, in this order, that names an endpoint
// offline mode refuses: the main endpoint in effect (after --model and an agent
// profile), [models].compact, [models].quick, then each [models].fallback entry.
// The error names the role and the endpoint. A name the config does not hold is
// skipped; cfg.Validate reports it. Call it after SetStartupMainEndpoint and
// SetStartupAgent and before the TUI starts, so a refusal stops the start with
// no request sent.
func (a *App) CheckOffline() error {
	if !a.cfg.Provider.Offline {
		return nil
	}
	refused := func(what, name string) error {
		if ep, ok := a.cfg.Provider.Endpoints[name]; ok && !a.mayCall(ep) {
			return OfflineRefusal(what, name)
		}
		return nil
	}

	a.mu.Lock()
	main := a.endpointFor(a.mainOverride, a.profile)
	what := "[provider].default"
	switch {
	case a.mainOverride != "":
		what = "--model"
	case a.cfg.Models.Main != "":
		what = "[models].main"
	}
	a.mu.Unlock()

	if err := refused(what, main); err != nil {
		return err
	}
	if err := refused("[models].compact", a.cfg.Models.Compact); err != nil {
		return err
	}
	if err := refused("[models].quick", a.cfg.Models.Quick); err != nil {
		return err
	}
	for _, name := range a.cfg.Models.Fallback {
		if err := refused("[models].fallback", name); err != nil {
			return err
		}
	}
	return nil
}
