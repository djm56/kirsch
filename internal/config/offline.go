package config

// The rule and the role list behind offline mode (m7-d6). They live here, not in
// internal/app, so the App's start check and `kirsch doctor` read one definition
// without doctor importing the App.

import (
	"net/netip"
	"net/url"
)

// MayCallEndpoint reports whether Kirsch may call ep: always when offline is
// off, and only for a loopback base_url when it is on. It is the single rule for
// offline mode; the App, `kirsch models`, `kirsch doctor` and every other caller
// use it and do not test for loopback themselves.
//
// Offline is stricter than IsLoopbackBaseURL on the name: the host must be
// exactly "localhost" (lowercase) or an IP literal. IsLoopbackBaseURL accepts
// any case, but Go's proxy exemption (httpproxy useProxy) matches only the
// lowercase "localhost", so with HTTP_PROXY set a request to "LOCALHOST" would
// go to the proxy. Offline must never allow that, so it refuses the spelling.
func MayCallEndpoint(offline bool, ep EndpointConfig) bool {
	if !offline {
		return true
	}
	if !IsLoopbackBaseURL(ep.BaseURL) {
		return false
	}
	u, err := url.Parse(ep.BaseURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if _, err := netip.ParseAddr(host); err == nil {
		return true // a loopback IP literal; the proxy rule exempts it
	}
	return host == "localhost"
}

// OfflineSetting is one setting that names an endpoint offline mode must be able
// to call: What is how the setting is written ("[models].compact") and Endpoint is
// the endpoint name it holds, which may be empty for a role that is not set.
type OfflineSetting struct {
	What     string
	Endpoint string
}

// OfflineSettings lists, in check order, every setting offline mode reads:
// modelFlag (--model) when it is not empty; otherwise, only when modelFlag is
// empty, the configured main ([models].main, else [provider].default); then
// [models].compact, [models].quick and each [models].fallback entry. With a
// --model given the configured main is not listed: the --model endpoint stays the
// main for the whole run (see CheckOffline in internal/app), so a remote
// configured main never comes into effect. A setting that is not set is listed
// with an empty Endpoint; FirstOfflineRefusal skips it.
func OfflineSettings(cfg Config, modelFlag string) []OfflineSetting {
	var out []OfflineSetting
	if modelFlag != "" {
		out = append(out, OfflineSetting{"--model", modelFlag})
	} else {
		what := "[provider].default"
		if cfg.Models.Main != "" {
			what = "[models].main"
		}
		out = append(out, OfflineSetting{what, cfg.MainEndpoint()})
	}
	out = append(out,
		OfflineSetting{"[models].compact", cfg.Models.Compact},
		OfflineSetting{"[models].quick", cfg.Models.Quick},
	)
	for _, name := range cfg.Models.Fallback {
		out = append(out, OfflineSetting{"[models].fallback", name})
	}
	return out
}

// FirstOfflineRefusal returns the first setting in OfflineSettings order whose
// endpoint offline mode refuses, and true; or false when there is none. It reads
// cfg.Provider.Offline itself, so with offline off it always returns false. A name
// the config does not hold is skipped (Validate reports it).
func FirstOfflineRefusal(cfg Config, modelFlag string) (OfflineSetting, bool) {
	if !cfg.Provider.Offline {
		return OfflineSetting{}, false
	}
	for _, s := range OfflineSettings(cfg, modelFlag) {
		if ep, ok := cfg.Provider.Endpoints[s.Endpoint]; ok && !MayCallEndpoint(true, ep) {
			return s, true
		}
	}
	return OfflineSetting{}, false
}
