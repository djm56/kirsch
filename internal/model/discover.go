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
)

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
	ids, err := discover(ctx, baseURL, key, timeout)
	if err != nil {
		return nil, redact(err, key)
	}
	return ids, nil
}

// discover is DiscoverWithTimeout before the key is scrubbed from its error.
func discover(ctx context.Context, baseURL, key string, timeout time.Duration) ([]string, error) {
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
		Timeout: timeout,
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

// DiscoveryCache holds, for one session, the result of the first discovery
// request per endpoint name: the ids, or the error. A later call for the same
// name returns what was stored and makes no request, so a failed endpoint is not
// retried within the session. It is safe for concurrent use; callers that race
// on one name share a single request.
//
// The first caller's ctx governs the stored request, so cancelling it stores a
// context error for the name. The zero value is not usable; use NewDiscoveryCache.
type DiscoveryCache struct {
	fetch   DiscoveryFetch
	mu      sync.Mutex
	entries map[string]*discoveryEntry
}

// discoveryEntry is one name's stored result. once guards the single request;
// ids and err are written inside it and read after it, so they need no lock.
type discoveryEntry struct {
	once sync.Once
	ids  []string
	err  error
}

// NewDiscoveryCache returns an empty cache that fetches with fetch, or with
// Discover when fetch is nil.
func NewDiscoveryCache(fetch DiscoveryFetch) *DiscoveryCache {
	if fetch == nil {
		fetch = Discover
	}
	return &DiscoveryCache{fetch: fetch, entries: make(map[string]*discoveryEntry)}
}

// Models returns the ids discovered for the endpoint called name, requesting
// them from baseURL with key on the first call for that name only. Later calls
// ignore baseURL and key and return the stored ids (a copy the caller may
// change) or the stored error.
func (c *DiscoveryCache) Models(ctx context.Context, name, baseURL, key string) ([]string, error) {
	c.mu.Lock()
	e, ok := c.entries[name]
	if !ok {
		e = &discoveryEntry{}
		c.entries[name] = e
	}
	c.mu.Unlock()

	e.once.Do(func() { e.ids, e.err = c.fetch(ctx, baseURL, key) })
	if e.err != nil {
		return nil, e.err
	}
	return slices.Clone(e.ids), nil
}

// DiscoveredInfo returns the ModelInfo for a model id that discovery found.
//
// Assumption (operator to confirm): the catalog wins when it knows the id. A
// catalog row is returned as Lookup returns it, with Known true, its own limits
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
