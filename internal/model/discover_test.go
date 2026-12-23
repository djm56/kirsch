package model

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	lmstudioModelsFixture = "../../testdata/probe/lmstudio/2026-12-22T0913Z/_global/C0-models.sse"
	opencodeModelsFixture = "../../testdata/probe/opencode-chat/2026-12-22T0919Z/_global/C0-models.sse"
)

// fixtureServer serves the recorded /v1/models body at path file on /v1/models
// and returns the server and a pointer to the last Authorization header seen
// ("-" when the header was absent).
func fixtureServer(t *testing.T, file string) (*httptest.Server, *atomic.Value) {
	t.Helper()
	body, err := os.ReadFile(filepath.FromSlash(file))
	if err != nil {
		t.Fatal(err)
	}
	var auth atomic.Value
	auth.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if h := r.Header.Get("Authorization"); h != "" {
			auth.Store(h)
		} else {
			auth.Store("-")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &auth
}

// TestDiscoverLMStudioRecording: the recorded LM Studio response yields its two
// ids in server order.
func TestDiscoverLMStudioRecording(t *testing.T) {
	srv, _ := fixtureServer(t, lmstudioModelsFixture)
	got, err := Discover(context.Background(), srv.URL+"/v1", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"qwen/qwen3.5-9b", "text-embedding-nomic-embed-text-v1.5"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ids = %q, want %q", got, want)
	}
}

// TestDiscoverOpenCodeRecording: the recorded opencode response yields every
// entry, first and last in server order, with no repeats.
func TestDiscoverOpenCodeRecording(t *testing.T) {
	srv, _ := fixtureServer(t, opencodeModelsFixture)
	got, err := Discover(context.Background(), srv.URL+"/v1/", "k")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 30 || got[0] != "deepseek-v4.1-flash" || got[len(got)-1] != "kimi-k3.1-pro-fast" {
		t.Errorf("ids = %d, first %q, last %q", len(got), got[0], got[len(got)-1])
	}
	seen := map[string]bool{}
	for _, id := range got {
		if id == "" || seen[id] {
			t.Errorf("empty or repeated id %q", id)
		}
		seen[id] = true
	}
}

// TestDiscoverBearerHeader: the header is sent with a key and absent without.
func TestDiscoverBearerHeader(t *testing.T) {
	srv, auth := fixtureServer(t, lmstudioModelsFixture)
	if _, err := Discover(context.Background(), srv.URL+"/v1", "sk-test-123"); err != nil {
		t.Fatal(err)
	}
	if got := auth.Load(); got != "Bearer sk-test-123" {
		t.Errorf("Authorization with key = %q", got)
	}
	if _, err := Discover(context.Background(), srv.URL+"/v1", ""); err != nil {
		t.Fatal(err)
	}
	if got := auth.Load(); got != "-" {
		t.Errorf("Authorization without key = %q, want absent", got)
	}
}

// TestDiscoverSkipsEmptyAndDuplicateIds pins the filter, order and the empty
// list case.
func TestDiscoverSkipsEmptyAndDuplicateIds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"b"},{"id":""},{"id":"a"},{"id":"b"},{"object":"model"}]}`))
	}))
	t.Cleanup(srv.Close)
	got, err := Discover(context.Background(), srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"b", "a"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ids = %q, want %q", got, want)
	}
}

// TestDiscoverErrors: each failure shape returns an error, and none contains
// the key, which every handler also echoes into its response.
func TestDiscoverErrors(t *testing.T) {
	const key = "sk-secret-key-9"
	cases := []struct {
		name    string
		handler http.HandlerFunc
		timeout time.Duration
		want    string
	}{
		{"non-200", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "bad "+r.Header.Get("Authorization"), http.StatusUnauthorized)
		}, time.Second, "HTTP 401"},
		{"204", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }, time.Second, "HTTP 204"},
		{"malformed JSON", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("{not json " + key))
		}, time.Second, "not a model list"},
		{"no data array", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"object":"list"}`))
		}, time.Second, "no \"data\" array"},
		{"oversized", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"data":[{"id":"`))
			_, _ = w.Write([]byte(strings.Repeat("x", MaxDiscoverBody)))
			_, _ = w.Write([]byte(`"}]}`))
		}, 5 * time.Second, "larger than"},
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		}, time.Second, "redirect refused"},
		{"timeout", func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}, 50 * time.Millisecond, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			t.Cleanup(srv.Close)
			ids, err := DiscoverWithTimeout(context.Background(), srv.URL+"/v1", key, tc.timeout)
			if err == nil {
				t.Fatalf("no error; ids = %q", ids)
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to contain %q", err, tc.want)
			}
			if strings.Contains(err.Error(), key) {
				t.Errorf("error holds the key: %q", err)
			}
		})
	}
}

// TestDiscoverRedirectNotFollowed: the redirect target is never requested, so
// the key does not travel to a second URL.
func TestDiscoverRedirectNotFollowed(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/target" {
			hits.Add(1)
		}
		http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	if _, err := Discover(context.Background(), srv.URL+"/v1", "k"); err == nil {
		t.Fatal("redirect accepted")
	}
	if hits.Load() != 0 {
		t.Errorf("redirect target requested %d times", hits.Load())
	}
}

// TestDiscoverBodyAtCapAccepted: a body of exactly MaxDiscoverBody bytes is read
// whole, so the cap is on size and not off by one.
func TestDiscoverBodyAtCapAccepted(t *testing.T) {
	prefix, suffix := `{"data":[{"id":"only"}],"pad":"`, `"}`
	pad := strings.Repeat("x", MaxDiscoverBody-len(prefix)-len(suffix))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(prefix + pad + suffix))
	}))
	t.Cleanup(srv.Close)
	got, err := Discover(context.Background(), srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"only"}) {
		t.Errorf("ids = %q", got)
	}
}

// TestRedactScrubsKey: text the HTTP stack or a server could put in an error is
// scrubbed, and an error without the key is returned as is.
func TestRedactScrubsKey(t *testing.T) {
	orig := errors.New("boom sk-abc boom")
	got := redact(orig, "sk-abc")
	if strings.Contains(got.Error(), "sk-abc") || !strings.Contains(got.Error(), "[redacted]") {
		t.Errorf("redact = %q", got)
	}
	if redact(orig, "") != orig || redact(orig, "zzz") != orig {
		t.Error("an error without the key must be returned unchanged")
	}
}

// TestDiscoveryCacheOneRequestPerName: concurrent callers for one name share a
// single request; a second name makes its own.
func TestDiscoveryCacheOneRequestPerName(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	c := NewDiscoveryCache(func(ctx context.Context, baseURL, key string) ([]string, error) {
		calls.Add(1)
		<-release
		return []string{"m1", "m2"}, nil
	})
	var wg sync.WaitGroup
	results := make([][]string, 16)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids, err := c.Models(context.Background(), "lm", "http://x/v1", "")
			if err != nil {
				t.Error(err)
			}
			results[i] = ids
		}()
	}
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("requests = %d, want 1", calls.Load())
	}
	for i, ids := range results {
		if !reflect.DeepEqual(ids, []string{"m1", "m2"}) {
			t.Errorf("caller %d got %q", i, ids)
		}
	}
	if _, err := c.Models(context.Background(), "other", "http://y/v1", ""); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Errorf("requests after second name = %d, want 2", calls.Load())
	}
}

// TestDiscoveryCacheErrorNotStored: a failure is returned to its caller and not
// stored, so the next call retries and a success is then stored (no third
// request); a returned slice is a copy.
func TestDiscoveryCacheErrorNotStored(t *testing.T) {
	var calls atomic.Int32
	boom := errors.New("boom")
	c := NewDiscoveryCache(func(ctx context.Context, baseURL, key string) ([]string, error) {
		if calls.Add(1) <= 2 {
			return nil, boom
		}
		return []string{"late"}, nil
	})
	for i := 0; i < 2; i++ {
		if _, err := c.Models(context.Background(), "lm", "u", ""); !errors.Is(err, boom) {
			t.Fatalf("call %d error = %v, want boom", i, err)
		}
	}
	for i := 0; i < 2; i++ {
		ids, err := c.Models(context.Background(), "lm", "u", "")
		if err != nil || !reflect.DeepEqual(ids, []string{"late"}) {
			t.Fatalf("call %d = %q, %v, want the late success", i+2, ids, err)
		}
	}
	if calls.Load() != 3 {
		t.Errorf("requests = %d, want 3 (two failures, one success, then stored)", calls.Load())
	}

	ok := NewDiscoveryCache(func(ctx context.Context, baseURL, key string) ([]string, error) {
		return []string{"a"}, nil
	})
	first, _ := ok.Models(context.Background(), "n", "u", "")
	first[0] = "changed"
	if again, _ := ok.Models(context.Background(), "n", "u", ""); again[0] != "a" {
		t.Errorf("cache returned its own slice: %q", again)
	}
}

// TestDiscoveryCacheCallerCancelDoesNotPoison: the first caller's ctx ending
// returns that caller its own ctx.Err() at once, but the shared request runs on a
// detached context (its ctx is not cancelled), finishes, and is stored, so the
// next call gets the ids with no second request.
func TestDiscoveryCacheCallerCancelDoesNotPoison(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var fetchCtxErr atomic.Value
	c := NewDiscoveryCache(func(ctx context.Context, baseURL, key string) ([]string, error) {
		calls.Add(1)
		close(started)
		<-release
		if err := ctx.Err(); err != nil {
			fetchCtxErr.Store(err)
			return nil, err
		}
		return []string{"m1"}, nil
	})
	ctxA, cancel := context.WithCancel(context.Background())
	errA := make(chan error, 1)
	go func() {
		_, err := c.Models(ctxA, "lm", "u", "")
		errA <- err
	}()
	<-started
	cancel()
	if err := <-errA; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller error = %v, want context.Canceled", err)
	}
	close(release)
	ids, err := c.Models(context.Background(), "lm", "u", "")
	if err != nil || !reflect.DeepEqual(ids, []string{"m1"}) {
		t.Fatalf("next call = %q, %v, want the ids", ids, err)
	}
	if got := fetchCtxErr.Load(); got != nil {
		t.Errorf("the shared request saw its ctx cancelled: %v", got)
	}
	if calls.Load() != 1 {
		t.Errorf("requests = %d, want 1", calls.Load())
	}
}

// TestDiscoveryCacheWaiterLeavesEarly: with a request in flight, a second
// caller whose ctx ends returns ctx.Err() without waiting for it, a caller that
// stays gets the ids, and the request uses the baseURL and key of the call that
// started it.
func TestDiscoveryCacheWaiterLeavesEarly(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var seen atomic.Value
	c := NewDiscoveryCache(func(ctx context.Context, baseURL, key string) ([]string, error) {
		calls.Add(1)
		seen.Store(baseURL + "|" + key)
		close(started)
		<-release
		return []string{"m1"}, nil
	})
	stay := make(chan []string, 1)
	go func() {
		ids, _ := c.Models(context.Background(), "lm", "http://first/v1", "k1")
		stay <- ids
	}()
	<-started

	ctxB, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Models(ctxB, "lm", "http://second/v1", "k2"); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter with an ended ctx: error = %v, want context.Canceled", err)
	}
	close(release)
	if ids := <-stay; !reflect.DeepEqual(ids, []string{"m1"}) {
		t.Errorf("staying caller got %q", ids)
	}
	if calls.Load() != 1 {
		t.Errorf("requests = %d, want 1", calls.Load())
	}
	if got := seen.Load(); got != "http://first/v1|k1" {
		t.Errorf("request used %q, want the first call's baseURL and key", got)
	}
}

// TestDiscoveryCachePanicBecomesError: a fetch that panics gives its caller an
// error (never nil, nil), is not stored, and the next call retries.
func TestDiscoveryCachePanicBecomesError(t *testing.T) {
	var calls atomic.Int32
	c := NewDiscoveryCache(func(ctx context.Context, baseURL, key string) ([]string, error) {
		if calls.Add(1) == 1 {
			panic("kaboom")
		}
		return []string{"ok"}, nil
	})
	ids, err := c.Models(context.Background(), "lm", "u", "")
	if err == nil || ids != nil || !strings.Contains(err.Error(), "kaboom") {
		t.Fatalf("panicking fetch: ids = %q, err = %v, want an error naming the panic", ids, err)
	}
	ids, err = c.Models(context.Background(), "lm", "u", "")
	if err != nil || !reflect.DeepEqual(ids, []string{"ok"}) {
		t.Fatalf("retry = %q, %v, want the ids", ids, err)
	}
	if calls.Load() != 2 {
		t.Errorf("requests = %d, want 2", calls.Load())
	}
}

// TestNewDiscoveryCacheNilFetchUsesDiscover: a nil fetch falls back to Discover.
func TestNewDiscoveryCacheNilFetchUsesDiscover(t *testing.T) {
	srv, _ := fixtureServer(t, lmstudioModelsFixture)
	ids, err := NewDiscoveryCache(nil).Models(context.Background(), "lm", srv.URL+"/v1", "")
	if err != nil || len(ids) != 2 {
		t.Errorf("ids = %q, err = %v", ids, err)
	}
}

// TestValidDiscoveredID: entry point ValidDiscoveredID. Ids that real servers
// send pass, including one at the length limit; an id over the limit, with a
// space (ASCII or not), a control character, a non-printing format character or
// invalid UTF-8, and the empty id, are refused. The passing rows are the controls
// for the refusing ones.
func TestValidDiscoveredID(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   string
		want bool
	}{
		{"plain", "claude-sonnet-5-5", true},
		{"slash and dot", "qwen/qwen3.5-9b", true},
		{"colon", "models/gemini:1.5-pro", true},
		{"non-ASCII letters", "modèle-é", true},
		{"at the limit", strings.Repeat("a", MaxDiscoveredIDBytes), true},
		{"over the limit", strings.Repeat("a", MaxDiscoveredIDBytes+1), false},
		{"empty", "", false},
		{"space", "foo bar", false},
		{"fake current marker", "foo                    (current)", false},
		{"leading space", " foo", false},
		{"non-breaking space", "foo" + string(rune(0xa0)) + "bar", false},
		{"tab", "foo\tbar", false},
		{"newline", "foo\nbar", false},
		{"escape", "foo\x1b[31m", false},
		{"DEL", "foo\x7f", false},
		{"C1 control", "foo\u0085", false},
		{"bidi override", "foo" + string(rune(0x202e)) + "bar", false},
		{"zero-width space", "foo" + string(rune(0x200b)) + "bar", false},
		{"invalid UTF-8", "foo\xffbar", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidDiscoveredID(tc.id); got != tc.want {
				t.Errorf("ValidDiscoveredID(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
}

// TestFilterDiscoveredIDs: entry point FilterDiscoveredIDs. Valid ids are kept in
// order, each refused id is counted, an empty id is dropped without a count, and
// the input slice is left as it was.
func TestFilterDiscoveredIDs(t *testing.T) {
	in := []string{"a", "bad id", "", "b", strings.Repeat("x", MaxDiscoveredIDBytes+1), "c\x1b"}
	orig := append([]string(nil), in...)

	kept, skipped := FilterDiscoveredIDs(in)

	if want := []string{"a", "b"}; !reflect.DeepEqual(kept, want) {
		t.Errorf("kept = %q, want %q", kept, want)
	}
	if skipped != 3 {
		t.Errorf("skipped = %d, want 3 (space, too long, escape)", skipped)
	}
	if !reflect.DeepEqual(in, orig) {
		t.Errorf("the input was changed: %q", in)
	}
	if kept, skipped := FilterDiscoveredIDs(nil); len(kept) != 0 || skipped != 0 {
		t.Errorf("FilterDiscoveredIDs(nil) = %q, %d; want nothing", kept, skipped)
	}
}

// TestDiscoveredInfo: an id the catalog lacks is Known false with flat pricing
// on loopback and unknown pricing elsewhere (O34); a catalog id keeps its row.
func TestDiscoveredInfo(t *testing.T) {
	cat := Embedded()
	fallback := cat.Lookup("qwen/qwen3.5-9b")

	loop := cat.DiscoveredInfo("qwen/qwen3.5-9b", true)
	if loop.Known || loop.Pricing != PricingFlat || loop.ContextWindow != fallback.ContextWindow || loop.MaxOutput != fallback.MaxOutput {
		t.Errorf("loopback info = %+v", loop)
	}
	remote := cat.DiscoveredInfo("qwen/qwen3.5-9b", false)
	if remote.Known || remote.Pricing != PricingUnknown {
		t.Errorf("remote info = %+v", remote)
	}

	want := cat.Lookup("minimax-m3")
	if !want.Known {
		t.Fatal("control: minimax-m3 is not in the embedded catalog")
	}
	for _, loopback := range []bool{true, false} {
		got := cat.DiscoveredInfo("minimax-m3", loopback)
		if !got.Known || got.Pricing != want.Pricing || got.ContextWindow != want.ContextWindow {
			t.Errorf("catalog id, loopback=%v: info = %+v, want the catalog row %+v", loopback, got, want)
		}
	}
}

// roundTripFunc is an http.RoundTripper made from a function.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestDiscoverViaUsesTheTransport: the request goes through the transport given,
// with the same URL and bearer header Discover sends, and its answer is parsed.
func TestDiscoverViaUsesTheTransport(t *testing.T) {
	var gotURL, gotAuth string
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotURL, gotAuth = r.URL.String(), r.Header.Get("Authorization")
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"a"},{"id":"b"}]}`)),
			Header:     http.Header{},
			Request:    r,
		}, nil
	})
	ids, err := DiscoverVia(rt)(context.Background(), "http://127.0.0.1:1/v1", "k")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids, []string{"a", "b"}) {
		t.Errorf("ids = %v", ids)
	}
	if gotURL != "http://127.0.0.1:1/v1/models" || gotAuth != "Bearer k" {
		t.Errorf("transport saw %q with auth %q", gotURL, gotAuth)
	}
}

// TestDiscoverViaKeepsTheRules: over a custom transport a redirect is still
// refused (the transport's 302 is returned, not followed) and a key in a
// transport error is still redacted.
func TestDiscoverViaKeepsTheRules(t *testing.T) {
	redirect := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		h := http.Header{}
		h.Set("Location", "http://127.0.0.1:2/elsewhere")
		return &http.Response{StatusCode: http.StatusFound, Body: http.NoBody, Header: h, Request: r}, nil
	})
	if _, err := DiscoverVia(redirect)(context.Background(), "http://127.0.0.1:1/v1", ""); err == nil || !strings.Contains(err.Error(), "redirect refused") {
		t.Errorf("redirect: err = %v, want the redirect refusal", err)
	}

	leaky := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial failed for sk-secret-key")
	})
	_, err := DiscoverVia(leaky)(context.Background(), "http://127.0.0.1:1/v1", "sk-secret-key")
	if err == nil || strings.Contains(err.Error(), "sk-secret-key") || !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("err = %v, want the key redacted", err)
	}
}
