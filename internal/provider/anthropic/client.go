package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/telemetry"
)

// ErrorKind refines a provider failure. Every failure is a provider_error to
// the user; Kind says which.
type ErrorKind string

const (
	KindUnavailable ErrorKind = "unavailable"  // retries ran out and the last attempt did not get a 429 (no response counts), a non-429 Retry-After beyond maxRetryAfter, a non-transient network error, or a failed retry wait
	KindRateLimited ErrorKind = "rate_limited" // retries ran out and the last attempt's response was a 429, or a 429 Retry-After beyond maxRetryAfter
	KindLockout     ErrorKind = "lockout"      // 429 the Lockout hook recognised
	KindAuth        ErrorKind = "auth"         // 401 or 403
	KindConfig      ErrorKind = "config"       // gateway policy error such as MissingSessionID
	KindBadRequest  ErrorKind = "bad_request"  // any other 400
	KindBilling     ErrorKind = "billing"      // 402; usage limit reached or billing not set up
	KindRedirect    ErrorKind = "redirect"     // any 3xx
	KindHTTP        ErrorKind = "http"         // any other non-2xx, or a 2xx other than 200
	KindStream      ErrorKind = "stream"       // failure while decoding a 200 response
)

// Error is every failure Stream returns, apart from cancellation.
type Error struct {
	Kind     ErrorKind
	Status   int    // HTTP status of the last response; 0 when there was none
	Attempts int    // requests sent
	Message  string // safe to display; never contains the key
	Err      error  // underlying cause; may be nil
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
type Options struct {
	Endpoint      string // endpoint name; x-opencode-session is added for the name "opencode" or a BaseURL on an opencode.ai host
	BaseURL       string // must pass config.ValidateBaseURL
	Auth          string // "x-api-key", "bearer" or "none" (no auth header; APIKey may be empty)
	APIKey        string // never logged, never in an error; required unless Auth is "none"
	KeyEnv        string // unprefixed variable name, for the onboarding message
	PromptCaching bool
	Version       string                                            // Kirsch version; User-Agent is kirsch/<Version>
	SessionID     string                                            // required for the name "opencode" or an opencode.ai BaseURL
	HTTPClient    *http.Client                                      // nil: a new client; never mutated; a Transport that follows redirects bypasses the refusal
	Log           *telemetry.Logger                                 // nil: disabled
	Sleep         func(ctx context.Context, d time.Duration) error  // nil: a timer that honours ctx; a non-cancellation error from Sleep fails the stream as KindUnavailable
	Lockout       func(status int, h http.Header, body []byte) bool // nil: no lockout signal known
	MaxAttempts   int                                               // requests one Stream may send, provider.retry_attempts; 0: 3
	IdleTimeout   time.Duration                                     // fail an attempt that receives no bytes for this long, provider.request_timeout_seconds; 0: 600 s. An idle timeout, never a cap on the whole response
}

// Client is a provider.Provider over one Messages endpoint.
type Client struct {
	endpoint      string
	baseURL       string
	auth          string
	key           string
	keyEnv        string
	promptCaching bool
	version       string
	sessionID     string
	httpClient    *http.Client
	log           *telemetry.Logger
	sleep         func(context.Context, time.Duration) error
	lockout       func(int, http.Header, []byte) bool
	maxAttempts   int
	idleTimeout   time.Duration
}

var _ provider.Provider = (*Client)(nil)

// usesOpenCodeSession reports whether requests carry x-opencode-session: the
// built-in endpoint named "opencode", or any endpoint whose base_url is on an
// opencode.ai host. The endpoint named "opencode" sends it wherever its
// base_url points; no other endpoint sends it.
func usesOpenCodeSession(endpoint, baseURL string) bool {
	return endpoint == "opencode" || config.IsOpenCodeHost(baseURL)
}

// New constructs a Client or returns an error. No error text may contain the key.
func New(o Options) (*Client, error) {
	if err := config.ValidateBaseURL(o.BaseURL); err != nil {
		return nil, err
	}
	if o.Auth != "x-api-key" && o.Auth != "bearer" && o.Auth != config.AuthNone {
		return nil, fmt.Errorf("auth must be x-api-key, bearer or none, got %q", o.Auth)
	}
	// auth = "none" sends no key, so an empty one is fine there only.
	if o.APIKey == "" && o.Auth != config.AuthNone {
		return nil, errors.New("api_key is required")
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

	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	maxAttempts := o.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = defaultMaxAttempts
	}
	idleTimeout := o.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultIdleTimeout
	}

	return &Client{
		endpoint:      o.Endpoint,
		baseURL:       strings.TrimSuffix(o.BaseURL, "/"),
		auth:          o.Auth,
		key:           o.APIKey,
		keyEnv:        o.KeyEnv,
		promptCaching: o.PromptCaching,
		version:       o.Version,
		sessionID:     o.SessionID,
		httpClient:    httpClient,
		log:           o.Log,
		sleep:         o.Sleep,
		lockout:       o.Lockout,
		maxAttempts:   maxAttempts,
		idleTimeout:   idleTimeout,
	}, nil
}

// maxErrorBody caps how much of a non-200 response body is read.
const maxErrorBody = 64 << 10

// fail reports err as the stream's single failure: it emits one EventError
// carrying err and returns err — unless ctx is done, in which case it emits
// nothing and returns ctx.Err(). Every failure path goes through it.
func (c *Client) fail(ctx context.Context, onEvent func(provider.StreamEvent), err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	onEvent(provider.StreamEvent{Type: provider.EventError, Err: err})
	return err
}

// Stream sends req to the endpoint and reports the response through onEvent.
//
// Events arrive in stream order. On success the last event is MessageDone and
// Stream returns nil. On any failure other than cancellation, Stream emits
// exactly one EventError whose Err is the *Error it returns, and nothing after
// it; EventRetrying events may come before it. On cancellation Stream returns
// ctx.Err() unwrapped and emits nothing more, though EventRetrying events may
// already have been sent.
//
// Retries: Stream sends at most c.maxAttempts requests. isRetryable says which
// failures are retried and retryWait how long each wait lasts, including how a
// Retry-After header is read and when it is refused. Before each wait Stream
// sends an EventRetrying, which is not terminal. Nothing is retried once a 200
// response has begun to stream. A cancelled ctx during a wait returns ctx.Err().
//
// Stalls: an attempt that receives no bytes for the idle timeout
// (Options.IdleTimeout) fails with a "no data from the provider for N s" error.
// The wait covers the response headers and each gap between reads of the body;
// bytes arriving restart it, so a long response that keeps sending is never cut.
// A stall before the headers is retried like any transient network failure; one
// after the 200 headers is not, as with every failure of a stream that began.
//
// Failures carry an ErrorKind; see its constants. A 2xx other than 200 is
// KindHTTP. Redirects are refused through CheckRedirect on a copy of the
// caller's http.Client; a caller-supplied Transport that follows redirects
// itself bypasses that guard.
func (c *Client) Stream(ctx context.Context, req provider.Request, onEvent func(provider.StreamEvent)) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	reqBody, err := EncodeRequest(req, EncodeOptions{PromptCaching: c.promptCaching})
	if err != nil {
		e := &Error{Kind: KindBadRequest, Attempts: 0, Message: "request not sent: " + err.Error(), Err: err}
		return c.fail(ctx, onEvent, e)
	}
	var lastStatus int
	var lastNetErr error
	var lastBody []byte
	for attempt := 1; attempt <= c.maxAttempts; attempt++ {
		status, headers, body, retErr, retry := c.streamAttempt(ctx, attempt, reqBody, onEvent)
		lastStatus = status
		lastBody = body
		lastNetErr = nil
		if retErr != nil && isNetworkError(retErr) {
			lastNetErr = retErr
		}
		if !retry {
			return retErr
		}
		if attempt < c.maxAttempts {
			wait, waitErr := c.retryWait(status, headers, attempt)
			if waitErr != nil {
				if e, isErr := waitErr.(*Error); isErr {
					if e.Attempts == 0 {
						e.Attempts = attempt
					}
					// retryWait has no body; add this attempt's server text to the failure it refused to wait for.
					// Every *Error retryWait returns is a Retry-After refusal, so no Kind check is needed.
					e.Message = withServerMessage(e.Message, c.serverMessage(body))
				}
				return c.fail(ctx, onEvent, waitErr)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			onEvent(retryEvent(attempt, status, wait, retErr))
			c.logRetry(attempt, status, wait)
			if err := c.doSleep(ctx, wait); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				e := &Error{Kind: KindUnavailable, Status: status, Attempts: attempt, Message: "retry wait failed", Err: err}
				return c.fail(ctx, onEvent, e)
			}
		}
	}
	var e *Error
	if lastStatus == 429 {
		e = &Error{Kind: KindRateLimited, Status: lastStatus, Attempts: c.maxAttempts, Message: withServerMessage("rate limited", c.serverMessage(lastBody))}
	} else {
		msg := withServerMessage("service unavailable", c.serverMessage(lastBody))
		if errors.Is(lastNetErr, errStalled) {
			// The last attempt got nothing at all; say so rather than the generic text.
			msg = lastNetErr.Error()
		}
		e = &Error{Kind: KindUnavailable, Status: lastStatus, Attempts: c.maxAttempts, Message: msg, Err: lastNetErr}
	}
	return c.fail(ctx, onEvent, e)
}

// streamAttempt makes one request. Returns (status, headers, body, error, shouldRetry).
// Emits error events for fatal failures.
func (c *Client) streamAttempt(ctx context.Context, attempt int, reqBody []byte, onEvent func(provider.StreamEvent)) (int, http.Header, []byte, error, bool) {
	// The request goes out on reqCtx, a child of ctx that the idle watch cancels
	// when no bytes arrive for the idle timeout. ctx itself is never touched, so
	// the ctx.Err() checks below still mean "the caller cancelled".
	reqCtx, watch := newIdleWatch(ctx, c.idleTimeout)
	defer watch.stop()
	resp, err := c.doRequest(reqCtx, reqBody)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, nil, ctx.Err(), false
		}
		if watch.stalled.Load() {
			err = watch.err() // no response headers in time; a timeout, so retried
		}
		if !c.isRetryable(0, err, false) {
			e := &Error{Kind: KindUnavailable, Status: 0, Attempts: attempt, Message: "request failed: " + clip(err.Error(), 200), Err: err}
			return 0, nil, nil, c.fail(ctx, onEvent, e), false
		}
		return 0, nil, nil, err, true
	}
	watch.touch() // the headers are bytes
	respBody := idleReader{r: resp.Body, w: watch}
	if resp.StatusCode == 200 {
		defer func() { _ = resp.Body.Close() }()
		err := c.decodeStream(ctx, respBody, attempt, onEvent)
		return 200, resp.Header, nil, err, false
	}
	body, readErr := io.ReadAll(io.LimitReader(respBody, maxErrorBody))
	_ = resp.Body.Close()
	if readErr != nil && ctx.Err() == nil {
		c.logErrorBodyReadFailed(readErr, resp.StatusCode)
	}
	if ctx.Err() != nil {
		return resp.StatusCode, resp.Header, body, ctx.Err(), false
	}
	var isLockout bool
	if resp.StatusCode == 429 && c.lockout != nil {
		isLockout = c.lockout(resp.StatusCode, resp.Header, body)
	}
	if !c.isRetryable(resp.StatusCode, nil, isLockout) {
		e := c.handleNonRetryable(resp.StatusCode, body, resp.Header, attempt, isLockout, reqBody)
		return resp.StatusCode, resp.Header, body, c.fail(ctx, onEvent, e), false
	}
	return resp.StatusCode, resp.Header, body, nil, true
}

// doRequest makes one HTTP request and returns the response unread, or an error.
// The caller must close the response body.
func (c *Client) doRequest(ctx context.Context, reqBody []byte) (*http.Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/messages", bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	httpReq.Header.Set("User-Agent", "kirsch/"+c.version)
	switch c.auth {
	case "x-api-key":
		httpReq.Header.Set("x-api-key", c.key)
	case config.AuthNone:
		// No auth header at all.
	default:
		httpReq.Header.Set("Authorization", "Bearer "+c.key)
	}
	if usesOpenCodeSession(c.endpoint, c.baseURL) {
		httpReq.Header.Set("x-opencode-session", c.sessionID)
	}
	return c.httpClient.Do(httpReq)
}

// doSleep waits for the given duration. If Sleep returns an error, that error
// is returned immediately with no retry.
func (c *Client) doSleep(ctx context.Context, d time.Duration) error {
	if c.sleep != nil {
		return c.sleep(ctx, d)
	}
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// maxServerMessage caps the server text shown to the user, in bytes before the
// ellipsis clip adds. The real messages seen so far run to about 120 bytes; 300
// leaves room for a longer one while keeping the provider_error line to a few
// terminal rows, so a hostile or runaway body cannot flood the display.
const maxServerMessage = 300

// withServerMessage returns base when msg is empty, otherwise base followed by
// ": server said " and strconv.Quote(msg). The label marks msg as the server's
// text; Quote escapes any quote or backslash inside msg, so the closing quote
// is unambiguous.
func withServerMessage(base, msg string) string {
	if msg == "" {
		return base
	}
	return base + ": server said " + strconv.Quote(msg)
}

// serverMessage returns error.message from an Anthropic-shaped error body,
// {"type":"error","error":{"type":...,"message":...}}, made safe to display:
// control characters (C0 including ESC, DEL, and C1 other than U+0085) and
// Unicode format characters (category Cf, such as U+200B and the bidi
// overrides U+202E and U+2066) are removed; each whitespace run, which
// includes U+0085 (NEL) and U+00A0, becomes one space; the result is trimmed
// and clipped by clip to maxServerMessage bytes. When clipped, an ellipsis of
// 3 bytes is appended, so the result can be up to maxServerMessage+3 bytes.
// It returns "" for an empty or non-JSON body, a body whose top-level type is
// not "error", or one without error.message.
// It also returns "" when the message contains the client's API key, either
// as sent (checked first) or after control/format removal and whitespace
// collapse (checked again on the cleaned text); the whole message
// is dropped, never partly redacted. That guarantee covers the whole key as
// sent: a case variant or a partial key is not detected.
func (c *Client) serverMessage(body []byte) string {
	var env struct {
		Type  string `json:"type"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil || env.Type != "error" {
		return ""
	}
	raw := env.Error.Message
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
	clean := b.String()
	// Removing control or format characters can join the pieces of a key into one run.
	if c.key != "" && strings.Contains(clean, c.key) {
		return ""
	}
	return clip(clean, maxServerMessage)
}

// handleNonRetryable handles non-retryable responses. The server's own message
// (via serverMessage, labelled by withServerMessage) is appended for 400 other
// than MissingSessionID, 402, 429 (rate limited and lockout) and any status
// reaching the default case other than 3xx. These keep fixed text with no
// server text: 401, 403, 3xx and the 400 MissingSessionID configuration error.
func (c *Client) handleNonRetryable(status int, bodyBytes []byte, headers http.Header, attempt int, isLockout bool, reqBody []byte) *Error {
	switch status {
	case 401, 403:
		msg := fmt.Sprintf("provider %q rejected the API key (HTTP %d)", c.endpoint, status)
		switch {
		case c.auth == "none":
			// No key was sent, so there is none to advise setting.
			msg = fmt.Sprintf("provider %q refused an unauthenticated request (HTTP %d); the endpoint needs auth and api_key_env set", c.endpoint, status)
		case c.keyEnv != "":
			msg += fmt.Sprintf("; set KIRSCH_%s or %s", c.keyEnv, c.keyEnv)
		}
		return &Error{Kind: KindAuth, Status: status, Attempts: attempt, Message: msg}
	case 400:
		if c.isMissingSessionID(bodyBytes) {
			return &Error{Kind: KindConfig, Status: status, Attempts: attempt, Message: fmt.Sprintf("provider %q refused the request: MissingSessionID (configuration error, not retried)", c.endpoint)}
		}
		c.logBadRequest(string(reqBody), string(bodyBytes))
		return &Error{Kind: KindBadRequest, Status: status, Attempts: attempt, Message: withServerMessage("bad request", c.serverMessage(bodyBytes))}
	case 402:
		msg := withServerMessage("payment required (HTTP 402): usage limit reached or billing not set up for this key", c.serverMessage(bodyBytes))
		return &Error{Kind: KindBilling, Status: status, Attempts: attempt, Message: msg}
	case 429:
		// The non-lockout branch below is defensive: Stream retries a 429 that is not a lockout.
		if isLockout {
			return &Error{Kind: KindLockout, Status: status, Attempts: attempt, Message: withServerMessage("rate limit lockout", c.serverMessage(bodyBytes))}
		}
		return &Error{Kind: KindRateLimited, Status: status, Attempts: attempt, Message: withServerMessage("rate limited", c.serverMessage(bodyBytes))}
	default:
		if status >= 300 && status < 400 {
			baseURL, _ := url.Parse(c.baseURL + "/messages")
			host := c.getLocationHost(baseURL, headers)
			return &Error{Kind: KindRedirect, Status: status, Attempts: attempt, Message: fmt.Sprintf("provider %q redirected (HTTP %d) to host %q; redirects are refused", c.endpoint, status, host)}
		}
		return &Error{Kind: KindHTTP, Status: status, Attempts: attempt, Message: withServerMessage(fmt.Sprintf("HTTP %d", status), c.serverMessage(bodyBytes))}
	}
}

// isMissingSessionID checks if the error is MissingSessionID.
func (c *Client) isMissingSessionID(bodyBytes []byte) bool {
	var msg struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(bodyBytes, &msg); err != nil {
		return false
	}
	return msg.Error.Type == "MissingSessionID"
}

// getLocationHost extracts and clips the host from a Location header, resolving
// relative URLs against the origin. A missing or unparseable host returns "unknown".
func (c *Client) getLocationHost(baseURL *url.URL, headers http.Header) string {
	locationURL := headers.Get("Location")
	if locationURL == "" {
		return "unknown"
	}
	u, err := baseURL.Parse(locationURL)
	if err != nil {
		return "unknown"
	}
	host := u.Hostname()
	if host == "" {
		return "unknown"
	}
	return clip(host, 255)
}

// logBadRequest logs a 400 response with request and response body.
func (c *Client) logBadRequest(reqBody, respBody string) {
	if c.log == nil {
		return
	}
	c.log.Debug("provider bad request", slog.String("endpoint", c.endpoint), slog.Int("status", 400),
		slog.String("request_body", reqBody), telemetry.Content("response_body", respBody))
}

// logErrorBodyReadFailed logs a failure to read an error response body.
func (c *Client) logErrorBodyReadFailed(err error, status int) {
	if c.log == nil {
		return
	}
	c.log.Debug("provider error body read failed", slog.String("endpoint", c.endpoint), slog.Int("status", status), slog.String("error", err.Error()))
}

// decodeStream decodes a 200 response body. Wraps EventError to mark stream
// failures as KindStream. Returns ctx.Err() directly if context is cancelled.
func (c *Client) decodeStream(ctx context.Context, body io.Reader, attempt int, onEvent func(provider.StreamEvent)) error {
	var lastStreamErr error
	wrappedEvent := func(e provider.StreamEvent) {
		if e.Type == provider.EventError {
			if se, ok := e.Err.(*StreamError); ok {
				wrappedErr := &Error{Kind: KindStream, Status: 200, Attempts: attempt, Message: se.Message, Err: se}
				lastStreamErr = wrappedErr
				e.Err = wrappedErr
			} else {
				wrappedErr := &Error{Kind: KindStream, Status: 200, Attempts: attempt, Message: e.Err.Error(), Err: e.Err}
				lastStreamErr = wrappedErr
				e.Err = wrappedErr
			}
		}
		onEvent(e)
	}
	err := Decode(ctx, body, wrappedEvent)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if lastStreamErr != nil {
			return lastStreamErr
		}
		if se, ok := err.(*StreamError); ok {
			return &Error{Kind: KindStream, Status: 200, Attempts: attempt, Message: se.Message, Err: se}
		}
		return &Error{Kind: KindStream, Status: 200, Attempts: attempt, Message: err.Error(), Err: err}
	}
	return nil
}

// isNetworkError checks if an error is a transient network error worth retrying.
// io.EOF, io.ErrUnexpectedEOF, syscall ECONNRESET/ECONNREFUSED, net.Error with
// Timeout(), and *net.DNSError with IsTemporary or IsTimeout are transient.
// TLS and certificate errors return false (not transient).
func isNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && (dnsErr.IsTemporary || dnsErr.IsTimeout) {
		return true
	}
	return false
}
