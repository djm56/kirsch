package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// DiscoverTimeout is how long one discovery request may take, connect and
	// body together (m7-d4: 2 s).
	DiscoverTimeout = 2 * time.Second

	// MaxDiscoverBody is the most response body discovery reads: 1 MiB. The
	// largest recorded /v1/models response (opencode, 33 models with pricing
	// and capability detail) is about 30 KiB, so the cap leaves a wide margin
	// while bounding memory against a server that streams without end.
	MaxDiscoverBody = 1 << 20

	// MaxDiscoveredIDBytes is the longest discovered model id Kirsch offers: 256
	// bytes. Real ids are a few dozen bytes; the bound exists because an id is
	// server text that is written whole into a model_changed line of the session
	// log when it is picked, and a log line past 64 KiB cannot be read back by
	// resume. It also keeps a hostile id from filling the picker's label.
	MaxDiscoveredIDBytes = 256

	// SkippedIDsReason is why ids are skipped, as the notices for them say: one
	// phrase for the TUI, the `kirsch models` stderr line and the docs.
	SkippedIDsReason = "too long or containing spaces or control characters"
)

// ValidDiscoveredID reports whether a discovered model id may be offered: it is
// non-empty, at most MaxDiscoveredIDBytes bytes, valid UTF-8, and holds no space
// and no character that does not print (control, format and other non-printing
// characters, which includes tabs and newlines). The rule is one function so the
// /model picker and `kirsch models` list the same ids.
func ValidDiscoveredID(id string) bool {
	if id == "" || len(id) > MaxDiscoveredIDBytes || !utf8.ValidString(id) {
		return false
	}
	for _, r := range id {
		// unicode.IsPrint accepts only the ASCII space among the spaces, so the
		// space is refused by name.
		if r == ' ' || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// FilterDiscoveredIDs returns the ids that pass ValidDiscoveredID, in order, and
// how many it left out. An empty id is dropped without being counted: it is not a
// model, and discovery already omits it. The input is not changed.
func FilterDiscoveredIDs(ids []string) (kept []string, skipped int) {
	kept = make([]string, 0, len(ids))
	for _, id := range ids {
		switch {
		case id == "":
		case ValidDiscoveredID(id):
			kept = append(kept, id)
		default:
			skipped++
		}
	}
	return kept, skipped
}

// Discover lists the model ids an openai-chat endpoint serves, with the default
// timeout. See DiscoverWithTimeout.
func Discover(ctx context.Context, baseURL, key string) ([]string, error) {
	return DiscoverWithTimeout(ctx, baseURL, key, DiscoverTimeout)
}

// DiscoverWithTimeout GETs baseURL + "/models" (baseURL already ends in /v1)
// and returns the "id" of each entry of the response's "data" array, in server
// order, skipping empty and repeated ids.
//
// The request carries "Authorization: Bearer <key>" only when key is non-empty.
// It is bounded by timeout (and by ctx), never follows a redirect (a 3xx is an
// error, so the key is not sent to a second host), accepts only HTTP 200, and
// reads at most MaxDiscoverBody bytes. Any error is returned as text that never
// contains key. The package is a leaf, so the caller passes the base URL and
// the resolved key in; it does no config lookup and sends nothing else.
func DiscoverWithTimeout(ctx context.Context, baseURL, key string, timeout time.Duration) ([]string, error) {
	return discoverWith(ctx, baseURL, key, timeout, nil)
}

// DiscoverVia returns a DiscoveryFetch that is Discover over the transport rt
// instead of the default one. Offline mode passes a transport that uses no proxy
// and refuses a non-loopback address (internal/netguard); this package is a leaf
// and so takes the transport and does not build it. Every other rule of
// DiscoverWithTimeout holds: DiscoverTimeout, no redirect, status 200 only, the
// body cap, and a key that is never in an error. A nil rt is the default
// transport, as in Discover.
func DiscoverVia(rt http.RoundTripper) DiscoveryFetch {
	return func(ctx context.Context, baseURL, key string) ([]string, error) {
		return discoverWith(ctx, baseURL, key, DiscoverTimeout, rt)
	}
}

// discoverWith is DiscoverWithTimeout over rt (nil: the default transport), with
// the key scrubbed from any error.
func discoverWith(ctx context.Context, baseURL, key string, timeout time.Duration, rt http.RoundTripper) ([]string, error) {
	ids, err := discover(ctx, baseURL, key, timeout, rt)
	if err != nil {
		return nil, redact(err, key)
	}
	return ids, nil
}

// discover is discoverWith before the key is scrubbed from its error.
func discover(ctx context.Context, baseURL, key string, timeout time.Duration, rt http.RoundTripper) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	client := &http.Client{
		Transport: rt, // nil: http.DefaultTransport
		Timeout:   timeout,
		// Return the 3xx itself instead of following it.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, fmt.Errorf("HTTP %d: redirect refused", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	// Read one byte past the cap so a body of exactly the cap is accepted and
	// anything longer is told apart from it.
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxDiscoverBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > MaxDiscoverBody {
		return nil, fmt.Errorf("response is larger than %d bytes", MaxDiscoverBody)
	}

	var parsed struct {
		Data *[]struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("response is not a model list: %w", err)
	}
	if parsed.Data == nil {
		return nil, errors.New("response is not a model list: no \"data\" array")
	}
	seen := make(map[string]bool, len(*parsed.Data))
	ids := make([]string, 0, len(*parsed.Data))
	for _, m := range *parsed.Data {
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// redact returns err unchanged when key is empty or absent from its text, and
// otherwise an error whose text is err's with each occurrence of key replaced by
// "[redacted]". The errors discover builds do not hold the key; this is the
// backstop for text that comes from the HTTP stack or the server.
func redact(err error, key string) error {
	if key == "" || !strings.Contains(err.Error(), key) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), key, "[redacted]"))
}

// DiscoveryFetch is the request a DiscoveryCache makes on a miss. Discover is
// the production value; tests pass a counting fake.
type DiscoveryFetch func(ctx context.Context, baseURL, key string) ([]string, error)

// DiscoveryCache holds, for one session, the ids discovered per endpoint name.
// Only a success is stored: a later call for that name returns the stored ids and
// makes no request. An error is returned to the callers of that request and is
// not stored, so the next call retries (a server started after Kirsch, or a
// request cut short, is found on a later call).
//
// It is safe for concurrent use. Callers that race on one name share one
// in-flight request. That request runs on a context detached from every caller's
// cancellation (context.WithoutCancel, values kept) and is bounded by the fetch's
// own timeout (Discover: DiscoverTimeout), so one caller giving up does not fail
// the others. Each waiting caller still returns early with its own ctx.Err()
// when its ctx ends; the shared request carries on and may be stored.
//
// The cache is keyed by endpoint name only: baseURL and key are taken from the
// call that starts a request, and a call that joins a request or hits the store
// ignores its own. The zero value is not usable; use NewDiscoveryCache.
type DiscoveryCache struct {
	fetch    DiscoveryFetch
	mu       sync.Mutex
	stored   map[string][]string
	inflight map[string]*discoveryFlight
}

// discoveryFlight is one in-flight request. ids and err are written before done
// is closed and read only after, so they need no lock.
type discoveryFlight struct {
	done chan struct{}
	ids  []string
	err  error
}

// NewDiscoveryCache returns an empty cache that fetches with fetch, or with
// Discover when fetch is nil.
func NewDiscoveryCache(fetch DiscoveryFetch) *DiscoveryCache {
	if fetch == nil {
		fetch = Discover
	}
	return &DiscoveryCache{
		fetch:    fetch,
		stored:   make(map[string][]string),
		inflight: make(map[string]*discoveryFlight),
	}
}

// Models returns the ids discovered for the endpoint called name: the stored ids
// when an earlier request succeeded, otherwise the result of one shared request
// to baseURL with key (see DiscoveryCache for the semantics). The ids are a copy
// the caller may change. It returns the request's error (not stored), or
// ctx.Err() when ctx ends before the request does. A fetch that panics is
// returned to its waiters as an error.
func (c *DiscoveryCache) Models(ctx context.Context, name, baseURL, key string) ([]string, error) {
	c.mu.Lock()
	if ids, ok := c.stored[name]; ok {
		c.mu.Unlock()
		return slices.Clone(ids), nil
	}
	f, ok := c.inflight[name]
	if !ok {
		f = &discoveryFlight{done: make(chan struct{})}
		c.inflight[name] = f
		go c.run(context.WithoutCancel(ctx), name, baseURL, key, f)
	}
	c.mu.Unlock()

	select {
	case <-f.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if f.err != nil {
		return nil, f.err
	}
	return slices.Clone(f.ids), nil
}

// run makes the request for f, stores a success, clears the in-flight entry and
// releases the waiters. A panic in the fetch is recovered into f.err, which is
// never stored.
func (c *DiscoveryCache) run(ctx context.Context, name, baseURL, key string, f *discoveryFlight) {
	defer func() {
		if r := recover(); r != nil {
			f.ids, f.err = nil, fmt.Errorf("discovery panicked: %v", r)
		}
		c.mu.Lock()
		if f.err == nil {
			c.stored[name] = f.ids
		}
		delete(c.inflight, name)
		c.mu.Unlock()
		close(f.done)
	}()
	f.ids, f.err = c.fetch(ctx, baseURL, key)
}

// DiscoveredInfo returns the ModelInfo for a model id that discovery found.
//
// Operator decision (2026-12-22, mission m7-d4): the catalog row wins when the
// catalog knows the id. A catalog row is returned as Lookup returns it, with
// Known true, its own limits
// and its own pricing, whatever the endpoint. An id the catalog does not hold
// gets Lookup's fallback figures with Known false, and pricing per O34: Flat
// when loopback is true (a local server, so no per-token money), Unknown when it
// is false. loopback is the caller's fact about the endpoint's base URL
// (config.IsLoopbackBaseURL); this package imports no config.
func (c *Catalog) DiscoveredInfo(id string, loopback bool) ModelInfo {
	info := c.Lookup(id)
	if info.Known {
		return info
	}
	if loopback {
		info.Pricing = PricingFlat
	} else {
		info.Pricing = PricingUnknown
	}
	return info
}
