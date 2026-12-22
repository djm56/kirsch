package openaichat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/provider"
)

// testKey is a fake key. Failure messages in this file never print a header
// value or a body that could hold it; they report only what is wrong.
const testKey = "sk-test-SECRET-KEY-0123456789"

// seen is one request a test server received.
type seen struct {
	method, path string
	header       http.Header
	body         []byte
}

// recorder is a test server's log of the requests it received.
type recorder struct {
	mu   sync.Mutex
	reqs []seen
}

// add records r, reading its body.
func (rc *recorder) add(r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.reqs = append(rc.reqs, seen{r.Method, r.URL.Path, r.Header.Clone(), b})
}

// only returns the single request received, failing the test if there was not
// exactly one.
func (rc *recorder) only(t *testing.T) seen {
	t.Helper()
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if len(rc.reqs) != 1 {
		t.Fatalf("server received %d requests, want 1", len(rc.reqs))
	}
	return rc.reqs[0]
}

// n returns how many requests were received.
func (rc *recorder) n() int {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return len(rc.reqs)
}

// testReq is a small valid request.
func testReq() provider.Request {
	return provider.Request{
		Model:     "test-model",
		System:    []provider.SystemBlock{{Text: "be brief"}},
		Messages:  []provider.Message{{Role: provider.RoleUser, Content: []provider.Block{{Kind: provider.BlockText, Text: "hi"}}}},
		MaxTokens: 64,
	}
}

// replay serves status, content type and body for every request and records it.
func replay(t *testing.T, status int, ctype string, body []byte) (*httptest.Server, *recorder) {
	t.Helper()
	rc := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rc.add(r)
		if ctype != "" {
			w.Header().Set("Content-Type", ctype)
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, rc
}

// newClient builds a Client for the server; mod adjusts the Options first.
func newClient(t *testing.T, baseURL string, mod func(*Options)) *Client {
	t.Helper()
	o := Options{Endpoint: "local", BaseURL: baseURL, APIKey: testKey, KeyEnv: "LOCAL_API_KEY", Version: "1.2.3"}
	if mod != nil {
		mod(&o)
	}
	c, err := New(o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

// stream runs one Stream and returns its events and error.
func stream(ctx context.Context, c *Client) ([]provider.StreamEvent, error) {
	var evs []provider.StreamEvent
	err := c.Stream(ctx, testReq(), func(e provider.StreamEvent) { evs = append(evs, e) })
	return evs, err
}

// terminals counts the MessageDone and EventError events.
func terminals(evs []provider.StreamEvent) int {
	return count(evs, provider.EventMessageDone) + count(evs, provider.EventError)
}

// noKey fails the test, and stops it, if the key appears in err's text or any
// field of an *Error. It stops so no later message in the test can print text
// that holds the key.
func noKey(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatalf("key in error text")
	}
	var pe *Error
	if errors.As(err, &pe) && (strings.Contains(pe.Message, testKey) || strings.Contains(pe.Type, testKey)) {
		t.Fatalf("key in Error fields")
	}
}

// failedWith runs a Stream that must fail with one EventError equal to the
// returned *Error of the given kind and status, and returns that error.
func failedWith(t *testing.T, c *Client, kind ErrorKind, status int) *Error {
	t.Helper()
	evs, err := stream(context.Background(), c)
	var pe *Error
	if !errors.As(err, &pe) {
		t.Fatalf("error = %T %v, want *Error", err, err)
	}
	if terminals(evs) != 1 || last(t, evs).Type != provider.EventError || last(t, evs).Err != err {
		t.Fatalf("want exactly one trailing EventError equal to the returned error; events %s", types(evs))
	}
	if pe.Kind != kind || pe.Status != status {
		// The message is left out: this runs before noKey, so it could hold the key.
		t.Fatalf("kind/status = %s/%d, want %s/%d", pe.Kind, pe.Status, kind, status)
	}
	noKey(t, err)
	return pe
}

// TestStreamRecordings replays recorded 200 streams through the client and
// checks the events equal Decode's own, and that the server saw the request the
// encoder produces.
func TestStreamRecordings(t *testing.T) {
	for _, file := range []string{
		lmstudio + "/C1-text.sse",
		lmstudio + "/C2-tool-call.sse",
		opencode + "/C2-tool-call.sse",
	} {
		t.Run(file, func(t *testing.T) {
			body, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			srv, rc := replay(t, 200, "text/event-stream", body)
			evs, err := stream(context.Background(), newClient(t, srv.URL, nil))
			md := mustSucceed(t, evs, err)
			want, werr := decodeFile(t, file)
			mustSucceed(t, want, werr)
			if !reflect.DeepEqual(evs, want) {
				t.Errorf("events differ from Decode's: %s vs %s", types(evs), types(want))
			}
			if strings.Contains(file, "C2-tool-call") {
				if md.StopReason != provider.StopToolUse || len(ofType(evs, provider.EventToolCallEnd)) != 1 {
					t.Errorf("want one tool call and tool_use; got %s %s", md.StopReason, types(evs))
				}
			} else if md.StopReason != provider.StopEndTurn || len(join(evs, provider.EventTextDelta)) != 6 {
				t.Errorf("want end_turn and 6 bytes of text; got %s", md.StopReason)
			}

			got := rc.only(t)
			wantBody, eerr := EncodeRequest(testReq())
			if eerr != nil {
				t.Fatal(eerr)
			}
			if got.method != http.MethodPost || got.path != "/chat/completions" {
				t.Errorf("request = %s %s", got.method, got.path)
			}
			if !bytes.Equal(got.body, wantBody) {
				t.Errorf("request body differs from EncodeRequest output")
			}
		})
	}
}

// TestRequestURLJoin: the path is appended to the base URL with one trailing
// slash normalised away.
func TestRequestURLJoin(t *testing.T) {
	for _, suffix := range []string{"/zen/go/v1", "/zen/go/v1/", ""} {
		srv, rc := replay(t, 200, "text/event-stream", []byte(fin("stop")+use(1, 1, 0)+done))
		evs, err := stream(context.Background(), newClient(t, srv.URL+suffix, nil))
		mustSucceed(t, evs, err)
		if want := strings.TrimSuffix(suffix, "/") + "/chat/completions"; rc.only(t).path != want {
			t.Errorf("base %q: path = %q, want %q", suffix, rc.only(t).path, want)
		}
	}
}

// TestRequestHeaders: the identity headers, Bearer exact when there is a key and
// absent when there is none, and the OpenCode session header under its rule.
func TestRequestHeaders(t *testing.T) {
	ok := []byte(fin("stop") + use(1, 1, 0) + done)
	do := func(t *testing.T, base string, mod func(*Options)) seen {
		t.Helper()
		srv, rc := replay(t, 200, "text/event-stream", ok)
		c := newClient(t, base+srv.URL, mod)
		evs, err := stream(context.Background(), c)
		mustSucceed(t, evs, err)
		return rc.only(t)
	}

	t.Run("key", func(t *testing.T) {
		h := do(t, "", nil).header
		if h.Get("Authorization") != "Bearer "+testKey {
			t.Errorf("Authorization is not exactly Bearer <key>")
		}
		if h.Get("Content-Type") != "application/json" || h.Get("Accept") != "text/event-stream" || h.Get("User-Agent") != "kirsch/1.2.3" {
			t.Errorf("identity headers = %q %q %q", h.Get("Content-Type"), h.Get("Accept"), h.Get("User-Agent"))
		}
		if _, has := h["X-Opencode-Session"]; has {
			t.Errorf("session header sent to a non-opencode endpoint")
		}
	})
	t.Run("no key", func(t *testing.T) {
		h := do(t, "", func(o *Options) { o.APIKey = "" }).header
		if _, has := h["Authorization"]; has {
			t.Errorf("Authorization sent with no key")
		}
	})
	t.Run("opencode name", func(t *testing.T) {
		h := do(t, "", func(o *Options) { o.Endpoint = "opencode"; o.SessionID = "sess-1" }).header
		if h.Get("x-opencode-session") != "sess-1" {
			t.Errorf("session header = %q, want sess-1", h.Get("x-opencode-session"))
		}
	})
	t.Run("opencode host", func(t *testing.T) {
		// The rule keys on the base_url host, which a test server cannot have, so
		// the request is sent to a real-looking opencode.ai URL and the transport
		// reroutes it to the test server.
		srv, rc := replay(t, 200, "text/event-stream", ok)
		addr := strings.TrimPrefix(srv.URL, "http://")
		hc := &http.Client{Transport: rewriteTransport(func(r *http.Request) {
			r.URL.Scheme, r.URL.Host = "http", addr
		})}
		c := newClient(t, "https://opencode.ai/zen/go/v1", func(o *Options) { o.SessionID = "sess-2"; o.HTTPClient = hc })
		evs, err := stream(context.Background(), c)
		mustSucceed(t, evs, err)
		got := rc.only(t)
		if got.header.Get("x-opencode-session") != "sess-2" || got.path != "/zen/go/v1/chat/completions" {
			t.Errorf("session header = %q path = %q", got.header.Get("x-opencode-session"), got.path)
		}
	})
}

// rewriteTransport is an http.RoundTripper that edits a clone of each request
// and sends it with the default transport.
type rewriteTransport func(*http.Request)

// RoundTrip implements http.RoundTripper.
func (f rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	f(r2)
	return http.DefaultTransport.RoundTrip(r2)
}

// TestNewValidation: New refuses what it cannot use, and no error holds the key.
func TestNewValidation(t *testing.T) {
	for name, o := range map[string]Options{
		"plain http, not loopback": {BaseURL: "http://example.com/v1", Version: "1"},
		"no base url":              {Version: "1"},
		"no version":               {BaseURL: "http://127.0.0.1:1/v1"},
		"opencode, no session":     {Endpoint: "opencode", BaseURL: "https://example.com/v1", Version: "1"},
		"opencode host, no session": {
			Endpoint: "x", BaseURL: "https://opencode.ai/zen/go/v1", Version: "1",
		},
	} {
		o.APIKey = testKey
		if _, err := New(o); err == nil {
			t.Errorf("%s: New accepted it", name)
		} else if strings.Contains(err.Error(), testKey) {
			t.Errorf("%s: key in error", name)
		}
	}
	if _, err := New(Options{BaseURL: "http://127.0.0.1:1/v1", Version: "1"}); err != nil {
		t.Errorf("a keyless local endpoint was refused: %v", err)
	}
}

// TestRecordedOpenCodeError replays the recorded OpenCode Go C4 response: an
// HTTP 400 with a JSON error body, sent before any stream.
func TestRecordedOpenCodeError(t *testing.T) {
	status, err := os.ReadFile(opencode + "/C4-error.status")
	if err != nil {
		t.Fatal(err)
	}
	code, err := strconv.Atoi(strings.TrimSpace(string(status)))
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(opencode + "/C4-error.sse")
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := replay(t, code, "application/json", body)
	pe := failedWith(t, newClient(t, srv.URL, nil), KindBadRequest, 400)
	if pe.Type != "server_error" {
		t.Errorf("Type = %q, want server_error", pe.Type)
	}
	want := `bad request: server said "Model kirsch-probe-no-such-model isn't included in OpenCode Go. See the models it includes at https://opencode.ai/console/go."`
	if pe.Message != want {
		t.Errorf("Message = %q, want %q", pe.Message, want)
	}
	if got := pe.Error(); got != "provider_error: bad_request: "+want {
		t.Errorf("Error() = %q", got)
	}
}

// TestHTTPStatusErrors: each status maps to its kind, with a body that is not
// JSON where the case says so, and the server's text only where it is meant to
// show.
func TestHTTPStatusErrors(t *testing.T) {
	jsonMsg := `{"error":{"type":"overloaded","message":"try later"}}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
		kind   ErrorKind
		has    string // substring of Message
		not    string // substring Message must not have
	}{
		{"401 plain", 401, "Unauthorized", KindAuth, `rejected the API key (HTTP 401); set KIRSCH_LOCAL_API_KEY or LOCAL_API_KEY`, "Unauthorized"},
		{"403 json", 403, jsonMsg, KindAuth, "HTTP 403", "try later"},
		{"429 plain", 429, "slow down", KindRateLimited, "rate limited", "slow down"},
		{"429 json", 429, jsonMsg, KindRateLimited, `rate limited: server said "try later"`, ""},
		{"500 plain", 500, "<html>boom</html>", KindUnavailable, "service unavailable (HTTP 500)", "boom"},
		{"503 json", 503, jsonMsg, KindUnavailable, `server said "try later"`, ""},
		{"402", 402, jsonMsg, KindBilling, "payment required", ""},
		{"404 string error", 404, `{"error":"no such route"}`, KindHTTP, `HTTP 404: server said "no such route"`, ""},
		{"400 empty", 400, "", KindBadRequest, "bad request", "server said"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, rc := replay(t, tc.status, "text/plain", []byte(tc.body))
			pe := failedWith(t, newClient(t, srv.URL, nil), tc.kind, tc.status)
			if !strings.Contains(pe.Message, tc.has) {
				t.Errorf("Message (%d bytes) does not contain %q", len(pe.Message), tc.has)
			}
			if tc.not != "" && strings.Contains(pe.Message, tc.not) {
				t.Errorf("Message (%d bytes) contains %q", len(pe.Message), tc.not)
			}
			if rc.n() != 1 {
				t.Errorf("%d requests sent; there is one attempt and no retry", rc.n())
			}
		})
	}
}

// TestAuthErrorWithoutKey: a 401 or 403 from a client built with no key (auth
// none) does not advise setting a key variable, even when KeyEnv is set (the
// app passes it empty, but the client does not rely on that).
func TestAuthErrorWithoutKey(t *testing.T) {
	want := `provider "local" refused an unauthenticated request (HTTP %d); the endpoint needs auth and api_key_env set`
	for _, status := range []int{401, 403} {
		for _, keyEnv := range []string{"", "LOCAL_API_KEY"} {
			srv, _ := replay(t, status, "text/plain", []byte("Unauthorized"))
			c := newClient(t, srv.URL, func(o *Options) { o.APIKey, o.KeyEnv = "", keyEnv })
			pe := failedWith(t, c, KindAuth, status)
			if w := fmt.Sprintf(want, status); pe.Message != w {
				t.Errorf("status %d keyEnv %q: Message = %q, want %q", status, keyEnv, pe.Message, w)
			}
		}
	}
}

// TestServerMessageIsMadeSafe: control characters and format characters are
// removed, whitespace collapses, long text is clipped, and a message that holds
// the key is dropped whole.
func TestServerMessageIsMadeSafe(t *testing.T) {
	msgOf := func(t *testing.T, jsonMessage string) *Error {
		t.Helper()
		srv, _ := replay(t, 400, "application/json", []byte(`{"error":{"message":`+jsonMessage+`}}`))
		return failedWith(t, newClient(t, srv.URL, nil), KindBadRequest, 400)
	}
	if m := msgOf(t, `"\u001b[31mred\u001b[0m\n\n  ok`+"\\u200b"+`"`).Message; m != `bad request: server said "[31mred[0m ok"` {
		t.Errorf("Message = %q", m)
	}
	if m := msgOf(t, `"`+strings.Repeat("x", 1000)+`"`).Message; len(m) > len(`bad request: server said ""`)+maxServerMessage+len("…") {
		t.Errorf("not clipped: %d bytes", len(m))
	}
	for name, raw := range map[string]string{
		"as sent": `"bad key ` + testKey + `"`,
		"split":   `"bad key ` + testKey[:10] + "\\u200b" + testKey[10:] + `"`,
	} {
		if m := msgOf(t, raw).Message; m != "bad request" {
			t.Errorf("%s: server text containing the key was not dropped (Message is %d bytes)", name, len(m))
		}
	}
}

// TestJSONOKIsAnError: a 200 whose Content-Type is JSON is an error, whether it
// is an error body or a whole non-streamed completion.
func TestJSONOKIsAnError(t *testing.T) {
	for name, tc := range map[string]struct{ ctype, body, has string }{
		"error body":  {"application/json", `{"error":{"type":"x","message":"model not loaded"}}`, `server said "model not loaded"`},
		"completion":  {"application/json; charset=utf-8", `{"choices":[{"message":{"content":"hi"}}]}`, "expected an event stream, got application/json"},
		"vendor json": {"application/vnd.api+json", `{}`, "got application/vnd.api+json"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := replay(t, 200, tc.ctype, []byte(tc.body))
			pe := failedWith(t, newClient(t, srv.URL, nil), KindStream, 200)
			if !strings.Contains(pe.Message, tc.has) {
				t.Errorf("Message = %q, want it to contain %q", pe.Message, tc.has)
			}
		})
	}
}

// TestRedirectRefused: a 3xx is not followed, so neither the request nor the key
// reaches the other host.
func TestRedirectRefused(t *testing.T) {
	other, orc := replay(t, 200, "text/event-stream", []byte(fin("stop")+done))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/chat/completions", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	pe := failedWith(t, newClient(t, srv.URL, nil), KindRedirect, http.StatusTemporaryRedirect)
	if !strings.Contains(pe.Message, "redirects are refused") || !strings.Contains(pe.Message, "127.0.0.1") {
		t.Errorf("Message = %q", pe.Message)
	}
	if orc.n() != 0 {
		t.Errorf("the redirect target received %d requests", orc.n())
	}
}

// TestRedirectRefusedWithCallerClient: the refusal holds on a copy of a
// caller-supplied client, which is left as it was.
func TestRedirectRefusedWithCallerClient(t *testing.T) {
	other, orc := replay(t, 200, "text/event-stream", []byte(done))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	hc := &http.Client{}
	failedWith(t, newClient(t, srv.URL, func(o *Options) { o.HTTPClient = hc }), KindRedirect, http.StatusFound)
	if hc.CheckRedirect != nil {
		t.Errorf("the caller's client was mutated")
	}
	if orc.n() != 0 {
		t.Errorf("the redirect target received %d requests", orc.n())
	}
}

// TestMidStreamErrorThroughClient: an error object inside the stream arrives as
// the one EventError, a KindStream *Error wrapping the decoder's StreamError.
func TestMidStreamErrorThroughClient(t *testing.T) {
	body := txt("hello") + `data: {"error":{"type":"server_error","message":"overloaded"}}` + "\n\n" + txt("never") + done
	srv, _ := replay(t, 200, "text/event-stream", []byte(body))
	pe := failedWith(t, newClient(t, srv.URL, nil), KindStream, 200)
	var se *StreamError
	if !errors.As(pe, &se) || se.Type != "server_error" || se.Message != "overloaded" {
		t.Errorf("cause = %#v", pe.Err)
	}
	if pe.Message != "overloaded" || pe.Type != "server_error" {
		t.Errorf("Message/Type = %q/%q", pe.Message, pe.Type)
	}

	// A mid-stream message that holds the key is withheld.
	body = `data: {"error":{"type":"t","message":"nope ` + testKey + `"}}` + "\n\n"
	srv, _ = replay(t, 200, "text/event-stream", []byte(body))
	pe = failedWith(t, newClient(t, srv.URL, nil), KindStream, 200)
	if pe.Message != "server error (message withheld)" {
		t.Errorf("server text containing the key was not withheld (Message is %d bytes)", len(pe.Message))
	}
	// The wrapped cause is a cleaned copy: unwrapping never reaches the key either.
	if cause := pe.Unwrap(); cause == nil || strings.Contains(cause.Error(), testKey) {
		t.Errorf("the cause is missing or holds the key")
	}
}

// TestMidStreamKeyBehindPadding: a mid-stream error message of about 500 control
// characters followed by the key is longer than the decoder's 512-byte clip once
// the key is counted. The client must still find the key in the unclipped text,
// so no part of it reaches the error or the event.
func TestMidStreamKeyBehindPadding(t *testing.T) {
	const minLeak = 8 // a key prefix this long or longer counts as a leak
	for name, msg := range map[string]string{
		"control characters": strings.Repeat(`\u0001`, 500) + testKey,
		"spaces":             strings.Repeat(" ", 500) + testKey,
	} {
		t.Run(name, func(t *testing.T) {
			body := `data: {"error":{"type":"t","message":"` + msg + `"}}` + "\n\n"
			srv, _ := replay(t, 200, "text/event-stream", []byte(body))
			evs, err := stream(context.Background(), newClient(t, srv.URL, nil))
			var pe *Error
			if !errors.As(err, &pe) || pe.Kind != KindStream {
				t.Fatalf("want a KindStream *Error; events %s", types(evs))
			}
			shown := []string{pe.Message, pe.Error(), last(t, evs).Err.Error()}
			if cause := pe.Unwrap(); cause != nil {
				shown = append(shown, cause.Error())
			}
			for _, s := range shown {
				for n := minLeak; n <= len(testKey); n++ {
					if strings.Contains(s, testKey[:n]) {
						t.Fatalf("a %d-byte prefix of the key is in the error", n)
					}
				}
			}
			if pe.Message != "server error (message withheld)" {
				t.Errorf("Message is %d bytes, want the message withheld", len(pe.Message))
			}
		})
	}
}

// TestSuccessContentTypes: a 2xx with no Content-Type is decoded as an event
// stream, and a 2xx that is not an event stream (text/html) ends in one
// KindStream error.
func TestSuccessContentTypes(t *testing.T) {
	t.Run("no content type, valid stream", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			// A nil entry stops net/http from sniffing a type from the body.
			w.Header()["Content-Type"] = nil
			_, _ = io.WriteString(w, txt("hi")+fin("stop")+done)
		}))
		t.Cleanup(srv.Close)
		evs, err := stream(context.Background(), newClient(t, srv.URL, nil))
		mustSucceed(t, evs, err)
	})
	t.Run("text/html", func(t *testing.T) {
		srv, _ := replay(t, 200, "text/html", []byte("<html><body>captive portal</body></html>"))
		failedWith(t, newClient(t, srv.URL, nil), KindStream, 200)
	})
}

// TestStreamEndedEarly: a body that ends before the stream finished is a
// KindStream failure carrying the decoder's text.
func TestStreamEndedEarly(t *testing.T) {
	srv, _ := replay(t, 200, "text/event-stream", []byte(txt("par")))
	pe := failedWith(t, newClient(t, srv.URL, nil), KindStream, 200)
	if pe.Message != "stream ended early" {
		t.Errorf("Message = %q", pe.Message)
	}
}

// TestEncodeFailureSendsNothing: a request the encoder refuses is a
// KindBadRequest failure and no HTTP request goes out.
func TestEncodeFailureSendsNothing(t *testing.T) {
	srv, rc := replay(t, 200, "text/event-stream", []byte(done))
	c := newClient(t, srv.URL, nil)
	req := testReq()
	req.Model = ""
	var evs []provider.StreamEvent
	err := c.Stream(context.Background(), req, func(e provider.StreamEvent) { evs = append(evs, e) })
	var pe *Error
	if !errors.As(err, &pe) || pe.Kind != KindBadRequest || terminals(evs) != 1 || last(t, evs).Err != err {
		t.Fatalf("err = %v; events %s", err, types(evs))
	}
	if rc.n() != 0 {
		t.Errorf("%d requests sent", rc.n())
	}
}

// TestNetworkFailure: no server at all is KindUnavailable with no status.
func TestNetworkFailure(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // the port is now closed
	pe := failedWith(t, newClient(t, url, nil), KindUnavailable, 0)
	if !strings.HasPrefix(pe.Message, "request failed: ") {
		t.Errorf("Message = %q", pe.Message)
	}
}

// blockServer sends first (if not empty) as a 200 event stream, flushes it, then
// holds the connection open until the client goes away.
func blockServer(t *testing.T, first string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The body is read first: the server notices a closed connection, and so
		// cancels r.Context(), only once it has been read.
		_, _ = io.Copy(io.Discard, r.Body)
		if first != "" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(200)
			_, _ = io.WriteString(w, first)
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestCancelMidStream: cancelling while the stream is open stops the request and
// the decode, returns context.Canceled, and sends no terminal event.
func TestCancelMidStream(t *testing.T) {
	srv := blockServer(t, txt("hello"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var evs []provider.StreamEvent
	err := newClient(t, srv.URL, nil).Stream(ctx, testReq(), func(e provider.StreamEvent) {
		evs = append(evs, e)
		if e.Type == provider.EventTextDelta {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if err != context.Canceled {
		t.Errorf("the error is wrapped: %T", err)
	}
	if terminals(evs) != 0 || count(evs, provider.EventTextDelta) != 1 {
		t.Errorf("events %s, want the text and no terminal event", types(evs))
	}
}

// TestCancelBeforeResponse: cancelling while the request waits for headers
// returns context.Canceled with no event.
func TestCancelBeforeResponse(t *testing.T) {
	srv := blockServer(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	evs, err := stream(ctx, newClient(t, srv.URL, nil))
	if err != context.Canceled || len(evs) != 0 {
		t.Errorf("err = %v, events %s", err, types(evs))
	}
}

// TestCancelledBeforeStart: a context that is already done sends nothing.
func TestCancelledBeforeStart(t *testing.T) {
	srv, rc := replay(t, 200, "text/event-stream", []byte(done))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	evs, err := stream(ctx, newClient(t, srv.URL, nil))
	if err != context.Canceled || len(evs) != 0 || rc.n() != 0 {
		t.Errorf("err = %v, events %s, requests %d", err, types(evs), rc.n())
	}
}

// TestIdleTimeoutBeforeHeaders: a server that never answers fails the request
// once the idle timeout passes.
func TestIdleTimeoutBeforeHeaders(t *testing.T) {
	srv := blockServer(t, "")
	pe := failedWith(t, newClient(t, srv.URL, func(o *Options) { o.IdleTimeout = 50 * time.Millisecond }), KindUnavailable, 0)
	if !strings.Contains(pe.Message, "no data from the provider for 50ms") {
		t.Errorf("Message = %q", pe.Message)
	}
}

// TestIdleTimeoutMidStream: a stream that goes quiet after it began fails with
// the same text, after the events it had delivered.
func TestIdleTimeoutMidStream(t *testing.T) {
	srv := blockServer(t, txt("hello"))
	c := newClient(t, srv.URL, func(o *Options) { o.IdleTimeout = 80 * time.Millisecond })
	evs, err := stream(context.Background(), c)
	var pe *Error
	if !errors.As(err, &pe) || pe.Kind != KindStream || !strings.Contains(pe.Message, "no data from the provider for 80ms") {
		t.Fatalf("err = %v", err)
	}
	if join(evs, provider.EventTextDelta) != "hello" || terminals(evs) != 1 || last(t, evs).Err != err {
		t.Errorf("events %s", types(evs))
	}
}

// TestIdleTimeoutIsNotACap: a response that keeps sending bytes is never cut,
// however long it runs in total.
func TestIdleTimeoutIsNotACap(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		for i := 0; i < 20; i++ {
			_, _ = io.WriteString(w, txt("x"))
			w.(http.Flusher).Flush()
			sent.Add(1)
			time.Sleep(20 * time.Millisecond)
		}
		_, _ = io.WriteString(w, fin("stop")+use(1, 20, 0)+done)
	}))
	t.Cleanup(srv.Close)
	// 20 chunks at 20 ms take about 400 ms; the idle timeout is 250 ms.
	c := newClient(t, srv.URL, func(o *Options) { o.IdleTimeout = 250 * time.Millisecond })
	evs, err := stream(context.Background(), c)
	mustSucceed(t, evs, err)
	if sent.Load() != 20 || len(join(evs, provider.EventTextDelta)) != 20 {
		t.Errorf("sent %d chunks, text %d bytes", sent.Load(), len(join(evs, provider.EventTextDelta)))
	}
}
