package openaichat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/telemetry"
)

// ErrorKind refines a provider failure. Every failure is a provider_error to
// the user; Kind says which. The kinds mirror the Messages adapter's where they
// apply (internal/provider/anthropic), minus lockout and config, which this
// adapter has no signal for.
type ErrorKind string

const (
	KindUnavailable ErrorKind = "unavailable"  // 5xx, or no response (network failure, idle timeout)
	KindRateLimited ErrorKind = "rate_limited" // 429
	KindAuth        ErrorKind = "auth"         // 401 or 403
	KindBadRequest  ErrorKind = "bad_request"  // 400, or a request that could not be encoded
	KindBilling     ErrorKind = "billing"      // 402
	KindRedirect    ErrorKind = "redirect"     // any 3xx
	KindHTTP        ErrorKind = "http"         // any other non-2xx
	KindStream      ErrorKind = "stream"       // failure while decoding a 2xx response, or a 2xx that is not an event stream
)

// Error is every failure Stream returns, apart from cancellation.
type Error struct {
	Kind   ErrorKind
	Status int    // HTTP status of the response; 0 when there was none
	Type   string // the server's error.type when it sent one; made safe to display
	// Message is safe to display and never contains the key.
	Message string
	Err     error // underlying cause; may be nil
}

// Error returns "provider_error: <Kind>: <Message>".
func (e *Error) Error() string {
	return fmt.Sprintf("provider_error: %s: %s", e.Kind, e.Message)
}

// Unwrap returns the underlying error.
func (e *Error) Unwrap() error {
	return e.Err
}

// Options configures a Client. The caller resolves the key (config.ResolveKey).
// The fields mean what they do in anthropic.Options; PromptCaching, Lockout and
// the retry fields are left out because this client makes one attempt.
type Options struct {
	Endpoint    string            // endpoint name; x-opencode-session is added for the name "opencode" or a BaseURL on an opencode.ai host
	BaseURL     string            // must pass config.ValidateBaseURL; "/chat/completions" is appended
	APIKey      string            // never logged, never in an error; "" sends no Authorization header (a local server needs none)
	KeyEnv      string            // unprefixed variable name, for the onboarding message
	Version     string            // Kirsch version; User-Agent is kirsch/<Version>
	SessionID   string            // required for the name "opencode" or an opencode.ai BaseURL
	HTTPClient  *http.Client      // nil: a new client; never mutated; a Transport that follows redirects bypasses the refusal
	Log         *telemetry.Logger // nil: disabled
	IdleTimeout time.Duration     // fail a request that receives no bytes for this long, provider.request_timeout_seconds; 0: 600 s. An idle timeout, never a cap on the whole response
}

// Client is a provider.Provider over one Chat Completions endpoint.
//
// It makes ONE attempt per Stream: no retry and no fallback to another
// endpoint or model. A transient failure (429, 5xx, a dropped connection) is
// reported as the stream's error and the caller decides what to do. Retries are
// a later deliverable.
type Client struct {
	endpoint    string
	baseURL     string
	key         string
	keyEnv      string
	version     string
	sessionID   string
	httpClient  *http.Client
	log         *telemetry.Logger
	idleTimeout time.Duration
}

var _ provider.Provider = (*Client)(nil)

// defaultIdleTimeout is the stall timeout used when Options.IdleTimeout is not
// set: the built-in provider.request_timeout_seconds, 600.
const defaultIdleTimeout = 600 * time.Second

// maxErrorBody caps how much of a non-2xx response body is read.
const maxErrorBody = 64 << 10

// maxServerMessage caps the server text shown to the user, in bytes before the
// ellipsis clip adds.
const maxServerMessage = 300

// usesOpenCodeSession reports whether requests carry x-opencode-session: the
// built-in endpoint named "opencode", or any endpoint whose base_url is on an
// opencode.ai host. It is the same rule as the Messages adapter's helper of the
// same name, copied (three lines) so this package does not import that one.
func usesOpenCodeSession(endpoint, baseURL string) bool {
	return endpoint == "opencode" || config.IsOpenCodeHost(baseURL)
}

// New constructs a Client or returns an error. No error text may contain the key.
func New(o Options) (*Client, error) {
	if err := config.ValidateBaseURL(o.BaseURL); err != nil {
		return nil, err
	}
	if usesOpenCodeSession(o.Endpoint, o.BaseURL) && o.SessionID == "" {
		return nil, errors.New("session_id is required for opencode endpoint")
	}
	if o.Version == "" {
		return nil, errors.New("version is required")
	}

	httpClient := o.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	} else {
		clientCopy := *httpClient
		httpClient = &clientCopy
	}
	// A redirect would resend the request, and with it the key, to another host.
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	idleTimeout := o.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultIdleTimeout
	}

	return &Client{
		endpoint:    o.Endpoint,
		baseURL:     strings.TrimSuffix(o.BaseURL, "/"),
		key:         o.APIKey,
		keyEnv:      o.KeyEnv,
		version:     o.Version,
		sessionID:   o.SessionID,
		httpClient:  httpClient,
		log:         o.Log,
		idleTimeout: idleTimeout,
	}, nil
}

// fail reports err as the stream's single failure: it emits one EventError
// carrying err and returns err, unless ctx is done, in which case it emits
// nothing and returns ctx.Err(). Every failure path goes through it.
func (c *Client) fail(ctx context.Context, onEvent func(provider.StreamEvent), err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	onEvent(provider.StreamEvent{Type: provider.EventError, Err: err})
	return err
}

// Stream sends req to <BaseURL>/chat/completions and reports the response
// through onEvent.
//
// Events arrive in stream order. On success the last event is MessageDone and
// Stream returns nil. On any failure other than cancellation, Stream emits
// exactly one EventError whose Err is the *Error it returns, and nothing after
// it. On cancellation Stream returns ctx.Err() unwrapped and emits no terminal
// event. EventRetrying is never sent: there is one attempt, no retry.
//
// Failures carry an ErrorKind; see its constants. A non-2xx response is read up
// to a cap, and the server's own error.message is appended, made safe to
// display (see serverMessage), except for 401 and 403, which keep fixed text. A
// 2xx whose Content-Type is JSON, not an event stream, is a KindStream failure.
// Redirects are refused through CheckRedirect on a copy of the caller's
// http.Client; a caller-supplied Transport that follows redirects itself
// bypasses that guard.
//
// Stalls: a request that receives no bytes for the idle timeout
// (Options.IdleTimeout) fails with "no data from the provider for N s". The
// wait covers the response headers and each gap between reads of the body;
// bytes arriving restart it, so a long response that keeps sending is never cut.
func (c *Client) Stream(ctx context.Context, req provider.Request, onEvent func(provider.StreamEvent)) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	reqBody, err := EncodeRequest(req)
	if err != nil {
		e := &Error{Kind: KindBadRequest, Message: "request not sent: " + err.Error(), Err: err}
		return c.fail(ctx, onEvent, e)
	}

	// The request goes out on reqCtx, a child of ctx that the idle watch cancels
	// when no bytes arrive for the idle timeout. ctx itself is never touched, so
	// ctx.Err() below always means "the caller cancelled".
	reqCtx, watch := newIdleWatch(ctx, c.idleTimeout)
	defer watch.stop()
	resp, err := c.doRequest(reqCtx, reqBody)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if watch.stalled.Load() {
			err = watch.err()
		}
		e := &Error{Kind: KindUnavailable, Message: "request failed: " + clip(err.Error(), 200), Err: err}
		return c.fail(ctx, onEvent, e)
	}
	defer func() { _ = resp.Body.Close() }()
	watch.touch() // the headers are bytes
	body := idleReader{r: resp.Body, w: watch}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return c.streamBody(ctx, resp, body, onEvent)
	}
	raw, readErr := io.ReadAll(io.LimitReader(body, maxErrorBody))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if readErr != nil {
		c.logf("provider error body read failed", resp.StatusCode, readErr.Error())
	}
	e := c.httpError(resp.StatusCode, raw, resp.Header)
	c.logf("provider request failed", resp.StatusCode, e.Message)
	return c.fail(ctx, onEvent, e)
}

// doRequest makes the HTTP request and returns the response unread, or an
// error. The caller must close the response body.
func (c *Client) doRequest(ctx context.Context, reqBody []byte) (*http.Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("User-Agent", "kirsch/"+c.version)
	if c.key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.key)
	}
	if usesOpenCodeSession(c.endpoint, c.baseURL) {
		httpReq.Header.Set("x-opencode-session", c.sessionID)
	}
	return c.httpClient.Do(httpReq)
}

// streamBody decodes a 2xx response. A JSON body is refused as an error, since
// a server that ignored stream:true answers with one whole completion. Decode's
// EventError is rewrapped as a KindStream *Error before it reaches onEvent, so
// the event and the returned error are the same value.
func (c *Client) streamBody(ctx context.Context, resp *http.Response, body io.Reader, onEvent func(provider.StreamEvent)) error {
	if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt == "application/json" || strings.HasSuffix(mt, "+json") {
		raw, _ := io.ReadAll(io.LimitReader(body, maxErrorBody))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg, typ := c.serverMessage(raw)
		e := &Error{
			Kind: KindStream, Status: resp.StatusCode, Type: typ,
			Message: withServerMessage("expected an event stream, got "+mt, msg),
		}
		return c.fail(ctx, onEvent, e)
	}

	var failure *Error
	wrapped := func(ev provider.StreamEvent) {
		if ev.Type == provider.EventError {
			failure = c.streamError(resp.StatusCode, ev.Err)
			ev.Err = failure
		}
		onEvent(ev)
	}
	err := Decode(ctx, body, wrapped)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if failure != nil {
		return failure
	}
	// Decode reports every failure as an EventError first, so this is not
	// reached; it keeps the contract if that ever changes.
	return c.fail(ctx, onEvent, c.streamError(resp.StatusCode, err))
}

// streamError wraps a Decode failure as a KindStream *Error. The server's text
// in a StreamError goes through the same cleaning as an HTTP error body, so a
// mid-stream error cannot carry control characters or the key to the display.
func (c *Client) streamError(status int, err error) *Error {
	var se *StreamError
	if errors.As(err, &se) {
		// Clean the unclipped text where the decoder kept it: the decoder's 512-byte
		// clip could otherwise cut the key in half before clean looks for it, and
		// removing control characters would then leave a key prefix on display.
		rawMsg, rawTyp := se.rawMessage, se.rawType
		if rawMsg == "" {
			rawMsg = se.Message
		}
		if rawTyp == "" {
			rawTyp = se.Type
		}
		msg := c.clean(rawMsg)
		if msg == "" && rawMsg != "" {
			msg = "server error (message withheld)"
		}
		// The cause is a cleaned copy, so unwrapping the error never reaches the raw text.
		typ := c.clean(rawTyp)
		return &Error{Kind: KindStream, Status: status, Type: typ, Message: msg, Err: &StreamError{Type: typ, Message: msg}}
	}
	return &Error{Kind: KindStream, Status: status, Message: clip(err.Error(), maxServerMessage), Err: err}
}

// withServerMessage returns base when msg is empty, otherwise base followed by
// ": server said " and strconv.Quote(msg), which marks msg as the server's text
// and escapes any quote inside it.
func withServerMessage(base, msg string) string {
	if msg == "" {
		return base
	}
	return base + ": server said " + strconv.Quote(msg)
}

// clean makes raw safe to display: control characters and Unicode format
// characters are removed, each whitespace run becomes one space, and the result
// is trimmed and clipped to maxServerMessage bytes (plus a 3-byte ellipsis). It
// returns "" when raw contains the client's key, as sent or after the removals
// (which can join the pieces of a key); the whole text is dropped, never partly
// redacted. A case variant or a partial key is not detected.
func (c *Client) clean(raw string) string {
	if c.key != "" && strings.Contains(raw, c.key) {
		return ""
	}
	var b strings.Builder
	pendingSpace := false
	for _, r := range raw {
		switch {
		case unicode.IsSpace(r):
			pendingSpace = b.Len() > 0
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			// dropped
		default:
			if pendingSpace {
				b.WriteByte(' ')
				pendingSpace = false
			}
			b.WriteRune(r)
		}
	}
	out := b.String()
	if c.key != "" && strings.Contains(out, c.key) {
		return ""
	}
	return clip(out, maxServerMessage)
}

// serverMessage returns the message and type of an error body, cleaned by
// clean. It reads {"error":{"type":...,"message":...}}, the shape OpenAI, OpenCode
// Go and most compatible servers send, and {"error":"text"}, which some local
// servers send. It returns "", "" for an empty or non-JSON body or one with
// neither shape.
func (c *Client) serverMessage(body []byte) (msg, typ string) {
	var env struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil || len(env.Error) == 0 {
		return "", ""
	}
	var obj struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(env.Error, &obj); err == nil {
		return c.clean(obj.Message), c.clean(obj.Type)
	}
	var s string
	if err := json.Unmarshal(env.Error, &s); err == nil {
		return c.clean(s), ""
	}
	return "", ""
}

// httpError maps a non-2xx response to an *Error. The server's own message is
// appended for every status except 401, 403 and 3xx, which keep fixed text.
func (c *Client) httpError(status int, body []byte, headers http.Header) *Error {
	msg, typ := c.serverMessage(body)
	e := &Error{Status: status, Type: typ}
	switch {
	case status == 401 || status == 403:
		e.Kind = KindAuth
		e.Type = ""
		e.Message = fmt.Sprintf("provider %q rejected the API key (HTTP %d)", c.endpoint, status)
		switch {
		case c.key == "":
			// No Authorization header was sent (auth none), so there is no key to advise setting.
			e.Message = fmt.Sprintf("provider %q refused an unauthenticated request (HTTP %d); the endpoint needs auth and api_key_env set", c.endpoint, status)
		case c.keyEnv != "":
			e.Message += fmt.Sprintf("; set KIRSCH_%s or %s", c.keyEnv, c.keyEnv)
		}
	case status == 400:
		e.Kind = KindBadRequest
		e.Message = withServerMessage("bad request", msg)
	case status == 402:
		e.Kind = KindBilling
		e.Message = withServerMessage("payment required (HTTP 402): usage limit reached or billing not set up for this key", msg)
	case status == 429:
		e.Kind = KindRateLimited
		e.Message = withServerMessage("rate limited", msg)
	case status >= 500:
		e.Kind = KindUnavailable
		e.Message = withServerMessage(fmt.Sprintf("service unavailable (HTTP %d)", status), msg)
	case status >= 300 && status < 400:
		e.Kind = KindRedirect
		e.Type = ""
		e.Message = fmt.Sprintf("provider %q redirected (HTTP %d) to host %q; redirects are refused", c.endpoint, status, c.locationHost(headers))
	default:
		e.Kind = KindHTTP
		e.Message = withServerMessage(fmt.Sprintf("HTTP %d", status), msg)
	}
	return e
}

// locationHost returns the clipped host of a redirect's Location header,
// resolved against the request URL, or "unknown" when it has none.
func (c *Client) locationHost(headers http.Header) string {
	loc := headers.Get("Location")
	base, err := url.Parse(c.baseURL + "/chat/completions")
	if loc == "" || err != nil {
		return "unknown"
	}
	u, err := base.Parse(loc)
	if err != nil || u.Hostname() == "" {
		return "unknown"
	}
	return clip(u.Hostname(), 255)
}

// logf logs a failed request at debug level: endpoint, status and one cleaned
// text. It never logs a body, which could echo the key.
func (c *Client) logf(msg string, status int, text string) {
	if c.log == nil {
		return
	}
	c.log.Debug(msg, slog.String("endpoint", c.endpoint), slog.Int("status", status), slog.String("detail", clip(text, maxServerMessage)))
}

// stallError is the failure of a request that received no bytes for the idle
// timeout.
type stallError struct{ timeout time.Duration }

// Error words the stall as "no data from the provider for N s".
func (e *stallError) Error() string {
	if e.timeout%time.Second == 0 {
		return fmt.Sprintf("no data from the provider for %d s", int64(e.timeout/time.Second))
	}
	return "no data from the provider for " + e.timeout.String() // only tests reach this form
}

// idleWatch is the idle timer of one request (provider.request_timeout_seconds).
// Every read that returns bytes starts the wait again, so a response that keeps
// sending is never cut, however long it runs. It is armed when the request
// starts, which covers the wait for the headers. When it fires it cancels the
// request's context, which fails the pending Do or body Read.
type idleWatch struct {
	timeout time.Duration
	cancel  context.CancelFunc
	timer   *time.Timer
	stalled atomic.Bool
}

// newIdleWatch returns the context to send the request with, derived from
// parent, and the armed watch. The caller must call stop when done.
func newIdleWatch(parent context.Context, timeout time.Duration) (context.Context, *idleWatch) {
	ctx, cancel := context.WithCancel(parent)
	w := &idleWatch{timeout: timeout, cancel: cancel}
	w.timer = time.AfterFunc(timeout, func() {
		w.stalled.Store(true)
		cancel()
	})
	return ctx, w
}

// touch starts the idle wait again, because bytes arrived.
func (w *idleWatch) touch() {
	if !w.stalled.Load() {
		w.timer.Reset(w.timeout)
	}
}

// stop disarms the timer and cancels the request's context, releasing it.
func (w *idleWatch) stop() {
	w.timer.Stop()
	w.cancel()
}

// err returns the stall error for this watch.
func (w *idleWatch) err() error { return &stallError{timeout: w.timeout} }

// idleReader reads from r and touches the watch on every read that returns
// bytes. When the watch has fired, a failed read returns the stall error in
// place of the context error the cancelled request produced.
type idleReader struct {
	r io.Reader
	w *idleWatch
}

// Read implements io.Reader.
func (ir idleReader) Read(p []byte) (int, error) {
	n, err := ir.r.Read(p)
	if n > 0 {
		ir.w.touch()
	}
	if err != nil && err != io.EOF && ir.w.stalled.Load() {
		return n, ir.w.err()
	}
	return n, err
}
