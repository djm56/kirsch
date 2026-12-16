package anthropic

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/provider"
)

// The idle timeout in these tests is milliseconds so none of them waits for
// real; the config range of 30-3600 seconds is the config package's business.
const testIdle = 300 * time.Millisecond

// stallBeforeHeaders never answers; it returns when the client gives up.
func stallBeforeHeaders(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

// stallMidBody sends the first third of body, then goes quiet until the client
// gives up.
func stallMidBody(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(body[:len(body)/3])
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
}

// slowSteady sends body in 15 chunks, one every 40 ms: well inside testIdle
// between chunks, and longer than testIdle in total.
func slowSteady(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		step := len(body)/15 + 1
		for i := 0; i < len(body); i += step {
			end := i + step
			if end > len(body) {
				end = len(body)
			}
			_, _ = w.Write(body[i:end])
			w.(http.Flusher).Flush()
			select {
			case <-time.After(40 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	}
}

// TestIdleTimeoutBeforeHeadersFails: a server that never sends headers fails the
// request with the stall text once the idle timeout passes. One attempt is
// allowed here so the failure is the first one.
func TestIdleTimeoutBeforeHeadersFails(t *testing.T) {
	rec := &recorder{}
	srv := serve(t, rec, stallBeforeHeaders)
	c := newClient(t, srv, "anthropic", &sleeps{}, func(o *Options) { o.MaxAttempts = 1; o.IdleTimeout = testIdle })
	start := time.Now()
	evs, err := run(t, c)
	pe := failure(t, evs, err, KindUnavailable)
	if !strings.Contains(pe.Message, "no data from the provider for 300ms") {
		t.Fatalf("message = %q, want the stall text", pe.Message)
	}
	if !errors.Is(pe, errStalled) {
		t.Fatalf("error does not wrap the stall sentinel: %v", pe)
	}
	if d := time.Since(start); d < testIdle || d > 10*time.Second {
		t.Fatalf("failed after %v, want about %v", d, testIdle)
	}
}

// TestIdleTimeoutBeforeHeadersIsRetried: a stall before the headers is a timeout
// and is retried like any transient network failure; the second request is
// answered, the retry event names the stall, and the stream completes.
func TestIdleTimeoutBeforeHeadersIsRetried(t *testing.T) {
	rec := &recorder{}
	srv := serve(t, rec, stallBeforeHeaders, sse(fixtureSSE(t)))
	sl := &sleeps{}
	c := newClient(t, srv, "anthropic", sl, func(o *Options) { o.MaxAttempts = 2; o.IdleTimeout = testIdle })
	evs, err := run(t, c)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if rec.count() != 2 {
		t.Fatalf("%d requests, want 2", rec.count())
	}
	var retry *provider.RetryInfo
	for _, e := range evs {
		if e.Type == provider.EventRetrying {
			retry = e.Retry
		}
	}
	if retry == nil || retry.Reason != "no data from the provider" {
		t.Fatalf("retry event = %+v, want reason %q", retry, "no data from the provider")
	}
	if evs[len(evs)-1].Type != provider.EventMessageDone {
		t.Fatalf("events end with %v, want MessageDone", evs[len(evs)-1].Type)
	}
}

// TestIdleTimeoutRetriesExhaustedSaysStall: when every attempt stalls, the final
// error says "no data from the provider", not the generic "service unavailable".
func TestIdleTimeoutRetriesExhaustedSaysStall(t *testing.T) {
	rec := &recorder{}
	srv := serve(t, rec, stallBeforeHeaders, stallBeforeHeaders)
	c := newClient(t, srv, "anthropic", &sleeps{}, func(o *Options) { o.MaxAttempts = 2; o.IdleTimeout = testIdle })
	evs, err := run(t, c)
	pe := failure(t, evs, err, KindUnavailable)
	if pe.Attempts != 2 || !strings.Contains(pe.Message, "no data from the provider for 300ms") {
		t.Fatalf("attempts=%d message=%q, want 2 and the stall text", pe.Attempts, pe.Message)
	}
}

// TestIdleTimeoutMidBodyFailsAndIsNotRetried: a server that sends part of the
// stream and then goes quiet fails the request with the stall text, as a stream
// failure. Nothing is retried once a 200 response has begun to stream, so the
// server sees one request although three attempts are allowed.
func TestIdleTimeoutMidBodyFailsAndIsNotRetried(t *testing.T) {
	rec := &recorder{}
	srv := serve(t, rec, stallMidBody(fixtureSSE(t)))
	c := newClient(t, srv, "anthropic", &sleeps{}, func(o *Options) { o.MaxAttempts = 3; o.IdleTimeout = testIdle })
	evs, err := run(t, c)
	pe := failure(t, evs, err, KindStream)
	if !strings.Contains(pe.Message, "no data from the provider for 300ms") {
		t.Fatalf("message = %q, want the stall text", pe.Message)
	}
	if rec.count() != 1 {
		t.Fatalf("%d requests, want 1 (a started stream is not retried)", rec.count())
	}
}

// TestSlowSteadyStreamIsNotCut: a response that keeps sending bytes for longer
// in total than the idle timeout succeeds. The timeout is an idle timeout, not a
// cap on the whole response.
func TestSlowSteadyStreamIsNotCut(t *testing.T) {
	rec := &recorder{}
	srv := serve(t, rec, slowSteady(fixtureSSE(t)))
	c := newClient(t, srv, "anthropic", &sleeps{}, func(o *Options) { o.MaxAttempts = 1; o.IdleTimeout = testIdle })
	start := time.Now()
	evs, err := run(t, c)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if d := time.Since(start); d <= testIdle {
		t.Fatalf("stream took %v, want longer than the idle timeout %v so the test means something", d, testIdle)
	}
	if evs[len(evs)-1].Type != provider.EventMessageDone {
		t.Fatalf("events end with %v, want MessageDone", evs[len(evs)-1].Type)
	}
}

// TestMaxAttemptsFollowsOption: with a server that always answers 503, a Client
// sends exactly Options.MaxAttempts requests, reports that number in the error,
// and waits the backoff schedule between them, reusing its last entry past the
// third (so attempt counts up to 6 work).
func TestMaxAttemptsFollowsOption(t *testing.T) {
	always503 := func(n int) []http.HandlerFunc {
		steps := make([]http.HandlerFunc, n)
		for i := range steps {
			steps[i] = status(503, "")
		}
		return steps
	}
	s := time.Second
	cases := []struct {
		attempts int
		want     []time.Duration
	}{
		{1, nil},
		{2, []time.Duration{s}},
		{5, []time.Duration{s, 4 * s, 16 * s, 16 * s}},
		{6, []time.Duration{s, 4 * s, 16 * s, 16 * s, 16 * s}},
		{0, []time.Duration{s, 4 * s}}, // unset: the default, 3
	}
	for _, tc := range cases {
		rec := &recorder{}
		srv := serve(t, rec, always503(8)...)
		sl := &sleeps{}
		c := newClient(t, srv, "anthropic", sl, func(o *Options) { o.MaxAttempts = tc.attempts })
		evs, err := run(t, c)
		pe := failure(t, evs, err, KindUnavailable)
		wantN := tc.attempts
		if wantN == 0 {
			wantN = 3
		}
		if rec.count() != wantN || pe.Attempts != wantN {
			t.Errorf("MaxAttempts %d: %d requests, Attempts %d, want %d", tc.attempts, rec.count(), pe.Attempts, wantN)
		}
		got := sl.get()
		if len(got) != len(tc.want) {
			t.Errorf("MaxAttempts %d: waits %v, want %v", tc.attempts, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("MaxAttempts %d: waits %v, want %v", tc.attempts, got, tc.want)
				break
			}
		}
	}
}

// TestStallErrorText pins the wording: whole seconds read "40 s".
func TestStallErrorText(t *testing.T) {
	if got := (&stallError{timeout: 40 * time.Second}).Error(); got != "no data from the provider for 40 s" {
		t.Fatalf("got %q", got)
	}
}
