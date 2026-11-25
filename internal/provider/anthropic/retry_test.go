package anthropic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/provider"
)

// countType returns how many events in evs have type t.
func countType(evs []provider.StreamEvent, t provider.EventType) int {
	n := 0
	for _, e := range evs {
		if e.Type == t {
			n++
		}
	}
	return n
}

// withoutRetrying returns evs with every EventRetrying removed.
func withoutRetrying(evs []provider.StreamEvent) []provider.StreamEvent {
	var out []provider.StreamEvent
	for _, e := range evs {
		if e.Type != provider.EventRetrying {
			out = append(out, e)
		}
	}
	return out
}

// retryInfos returns the RetryInfo of each EventRetrying in evs, in order.
func retryInfos(evs []provider.StreamEvent) []provider.RetryInfo {
	var out []provider.RetryInfo
	for _, e := range evs {
		if e.Type == provider.EventRetrying {
			out = append(out, *e.Retry)
		}
	}
	return out
}

// TestRetry429ThenOK: a 429 without Retry-After waits the first backoff, sends
// one retry event before the stream, and then the stream succeeds.
func TestRetry429ThenOK(t *testing.T) {
	rec, sl := &recorder{}, &sleeps{}
	srv := serve(t, rec, status(429, "{}"), sse(fixtureSSE(t)))
	evs, err := run(t, newClient(t, srv, "opencode", sl))
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if got := types(evs); got != "EventRetrying,EventTextDelta,EventMessageDone" {
		t.Fatalf("events = %s", got)
	}
	want := provider.RetryInfo{Attempt: 1, Wait: time.Second, Status: 429, Reason: "429"}
	if got := *evs[0].Retry; got != want {
		t.Errorf("retry = %+v, want %+v", got, want)
	}
	if fmt.Sprint(sl.get()) != fmt.Sprint([]time.Duration{time.Second}) {
		t.Errorf("sleeps = %v", sl.get())
	}
}

// TestRetryBudgetThreeRequests: three 529 responses are three requests, two
// retry events (1s then 4s), then exactly one EventError and nothing after it.
func TestRetryBudgetThreeRequests(t *testing.T) {
	rec, sl := &recorder{}, &sleeps{}
	// A fourth step would answer 200; reaching it shows the budget is over three.
	srv := serve(t, rec, status(529, "{}"), status(529, "{}"), status(529, "{}"), sse(fixtureSSE(t)))
	evs, err := run(t, newClient(t, srv, "opencode", sl))
	pe := failure(t, evs, err, KindUnavailable)
	if pe.Attempts != 3 || pe.Status != 529 || rec.count() != 3 {
		t.Fatalf("attempts=%d status=%d requests=%d", pe.Attempts, pe.Status, rec.count())
	}
	if got := types(evs); got != "EventRetrying,EventRetrying,EventError" {
		t.Fatalf("events = %s", got)
	}
	infos := retryInfos(evs)
	if infos[0].Attempt != 1 || infos[0].Wait != time.Second || infos[1].Attempt != 2 || infos[1].Wait != 4*time.Second {
		t.Errorf("retry infos = %+v", infos)
	}
	if fmt.Sprint(sl.get()) != fmt.Sprint([]time.Duration{time.Second, 4 * time.Second}) {
		t.Errorf("sleeps = %v", sl.get())
	}
}

// TestRetryStatusesRetried: each status is retried once and then succeeds, with
// its own code in the retry event.
func TestRetryStatusesRetried(t *testing.T) {
	for _, code := range []int{408, 500, 503, 529, 599} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			rec, sl := &recorder{}, &sleeps{}
			srv := serve(t, rec, status(code, "{}"), sse(fixtureSSE(t)))
			evs, err := run(t, newClient(t, srv, "opencode", sl))
			if err != nil || rec.count() != 2 {
				t.Fatalf("err=%v requests=%d", err, rec.count())
			}
			infos := retryInfos(evs)
			if len(infos) != 1 || infos[0].Status != code || infos[0].Reason != fmt.Sprint(code) {
				t.Fatalf("retry infos = %+v", infos)
			}
		})
	}
}

// TestRetry408ExhaustedIsUnavailable: a 408 that keeps failing ends as
// KindUnavailable after three requests.
func TestRetry408ExhaustedIsUnavailable(t *testing.T) {
	rec := &recorder{}
	srv := serve(t, rec, status(408, "{}"), status(408, "{}"), status(408, "{}"))
	evs, err := run(t, newClient(t, srv, "opencode", &sleeps{}))
	pe := failure(t, evs, err, KindUnavailable)
	if pe.Status != 408 || pe.Attempts != 3 || rec.count() != 3 {
		t.Fatalf("status=%d attempts=%d requests=%d", pe.Status, pe.Attempts, rec.count())
	}
}

// TestRetryNotRetried: these responses end the stream at once with the right
// kind, one request, no wait and no retry event. The no-retry-event check is an
// absence; TestRetryStatusesRetried is its positive control, retrying through the
// same path.
func TestRetryNotRetried(t *testing.T) {
	lockout := func(o *Options) {
		o.Lockout = func(st int, _ http.Header, _ []byte) bool { return st == http.StatusTooManyRequests }
	}
	for _, tc := range []struct {
		name   string
		step   http.HandlerFunc
		kind   ErrorKind
		mutate func(*Options)
	}{
		{"400", status(400, `{"error":{"type":"invalid_request_error","message":"bad"}}`), KindBadRequest, nil},
		{"401", status(401, "{}"), KindAuth, nil},
		{"402", status(402, "{}"), KindBilling, nil},
		{"403", status(403, "{}"), KindAuth, nil},
		{"404", status(404, "{}"), KindHTTP, nil},
		{"lockout 429", status(429, "{}", "Retry-After", "1"), KindLockout, lockout},
		{"redirect", status(302, "", "Location", "https://example.test/x"), KindRedirect, nil},
		{"600", status(600, "{}"), KindHTTP, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, sl := &recorder{}, &sleeps{}
			srv := serve(t, rec, tc.step, sse(fixtureSSE(t)))
			var mutations []func(*Options)
			if tc.mutate != nil {
				mutations = append(mutations, tc.mutate)
			}
			evs, err := run(t, newClient(t, srv, "opencode", sl, mutations...))
			pe := failure(t, evs, err, tc.kind)
			if rec.count() != 1 || pe.Attempts != 1 || len(sl.get()) != 0 || countType(evs, provider.EventRetrying) != 0 {
				t.Fatalf("requests=%d attempts=%d sleeps=%v events=%s", rec.count(), pe.Attempts, sl.get(), types(evs))
			}
		})
	}
}

// TestRetryAfterReplacesBackoff: Retry-After replaces the 1s backoff, on a 429
// and on a 529, and the retry event carries the waited time.
func TestRetryAfterReplacesBackoff(t *testing.T) {
	for _, code := range []int{429, 529} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			rec, sl := &recorder{}, &sleeps{}
			srv := serve(t, rec, status(code, "{}", "Retry-After", "2"), sse(fixtureSSE(t)))
			evs, err := run(t, newClient(t, srv, "opencode", sl))
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if fmt.Sprint(sl.get()) != fmt.Sprint([]time.Duration{2 * time.Second}) {
				t.Errorf("sleeps = %v, want [2s]", sl.get())
			}
			if infos := retryInfos(evs); len(infos) != 1 || infos[0].Wait != 2*time.Second {
				t.Errorf("retry infos = %+v", infos)
			}
		})
	}
}

// TestRetryAfterBeyondCeiling: a Retry-After of 61s fails at once with no retry
// event, as KindRateLimited for a 429 and KindUnavailable for a 529. The
// absence checks have TestRetryAfterReplacesBackoff as positive control, which
// honours a Retry-After within the ceiling on the same two statuses.
func TestRetryAfterBeyondCeiling(t *testing.T) {
	for _, tc := range []struct {
		code int
		kind ErrorKind
	}{{429, KindRateLimited}, {529, KindUnavailable}} {
		t.Run(fmt.Sprint(tc.code), func(t *testing.T) {
			rec, sl := &recorder{}, &sleeps{}
			srv := serve(t, rec, status(tc.code, "{}", "Retry-After", "61"), sse(fixtureSSE(t)))
			evs, err := run(t, newClient(t, srv, "opencode", sl))
			pe := failure(t, evs, err, tc.kind)
			if pe.Status != tc.code || pe.Attempts != 1 || rec.count() != 1 || len(sl.get()) != 0 || countType(evs, provider.EventRetrying) != 0 {
				t.Fatalf("status=%d attempts=%d requests=%d sleeps=%v events=%s", pe.Status, pe.Attempts, rec.count(), sl.get(), types(evs))
			}
		})
	}
}

// TestRetryAfterCeilingBoundary: 60s is honoured, the largest wait allowed.
func TestRetryAfterCeilingBoundary(t *testing.T) {
	rec, sl := &recorder{}, &sleeps{}
	srv := serve(t, rec, status(529, "{}", "Retry-After", "60"), sse(fixtureSSE(t)))
	if _, err := run(t, newClient(t, srv, "opencode", sl)); err != nil {
		t.Fatalf("err = %v", err)
	}
	if fmt.Sprint(sl.get()) != fmt.Sprint([]time.Duration{60 * time.Second}) {
		t.Errorf("sleeps = %v, want [1m0s]", sl.get())
	}
}

// TestRetryAfterHTTPDateWithinCeiling: an HTTP-date 30s ahead on a 529 is waited
// out, so the wait lands between 20s and 30s.
func TestRetryAfterHTTPDateWithinCeiling(t *testing.T) {
	rec, sl := &recorder{}, &sleeps{}
	when := time.Now().Add(30 * time.Second).UTC().Format(http.TimeFormat)
	srv := serve(t, rec, status(529, "{}", "Retry-After", when), sse(fixtureSSE(t)))
	if _, err := run(t, newClient(t, srv, "opencode", sl)); err != nil {
		t.Fatalf("err = %v", err)
	}
	if d := sl.get(); len(d) != 1 || d[0] < 20*time.Second || d[0] > 30*time.Second {
		t.Fatalf("sleeps = %v", d)
	}
}

// TestRetryCancelDuringWait: with the real timer (Sleep nil), a cancel made 50ms
// after the retry event arrives, from another goroutine while the 1s wait is
// blocked, ends the wait: ctx.Err() comes back unwrapped between 40ms and 800ms,
// no EventError follows the retry event, and no second request is sent.
func TestRetryCancelDuringWait(t *testing.T) {
	rec := &recorder{}
	srv := serve(t, rec, status(503, "{}"), sse(fixtureSSE(t)))
	c := newClient(t, srv, "opencode", &sleeps{}, func(o *Options) { o.Sleep = nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var evs []provider.StreamEvent
	start := time.Now()
	err := c.Stream(ctx, simpleReq(), func(e provider.StreamEvent) {
		evs = append(evs, e)
		if e.Type == provider.EventRetrying {
			// Cancel from another goroutine after the callback has returned, so the
			// cancel lands while doSleep is blocked on its 1s timer.
			go func() {
				time.Sleep(50 * time.Millisecond)
				cancel()
			}()
		}
	})
	var pe *Error
	if !errors.Is(err, context.Canceled) || errors.As(err, &pe) {
		t.Fatalf("err = %v, want bare context.Canceled", err)
	}
	if types(evs) != "EventRetrying" || rec.count() != 1 {
		t.Fatalf("events=%s requests=%d", types(evs), rec.count())
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond || elapsed > 800*time.Millisecond {
		t.Fatalf("returned after %v, want after the 50ms cancel and under the 1s backoff", elapsed)
	}
}

// TestRetryExhaustionKindFollowsLastStatus: when the retries run out, the kind
// comes from the status of the last response alone. 503, 503, 429 is
// KindRateLimited; 429, 429, 503 is KindUnavailable, the mirror that shows the
// kind is not chosen by whether any 429 was seen.
func TestRetryExhaustionKindFollowsLastStatus(t *testing.T) {
	for _, tc := range []struct {
		name  string
		codes [3]int
		kind  ErrorKind
	}{
		{"503 503 429", [3]int{503, 503, 429}, KindRateLimited},
		{"429 429 503", [3]int{429, 429, 503}, KindUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{}
			srv := serve(t, rec, status(tc.codes[0], "{}"), status(tc.codes[1], "{}"), status(tc.codes[2], "{}"))
			evs, err := run(t, newClient(t, srv, "opencode", &sleeps{}))
			pe := failure(t, evs, err, tc.kind)
			if pe.Status != tc.codes[2] || pe.Attempts != 3 || rec.count() != 3 {
				t.Fatalf("status=%d attempts=%d requests=%d", pe.Status, pe.Attempts, rec.count())
			}
		})
	}
}

// TestBackoffForSchedule: the schedule is 1s, 4s, 16s, and an attempt past its
// end reuses the last entry.
func TestBackoffForSchedule(t *testing.T) {
	for attempt, want := range map[int]time.Duration{
		1: time.Second, 2: 4 * time.Second, 3: 16 * time.Second, 4: 16 * time.Second,
	} {
		if got := backoffFor(attempt); got != want {
			t.Errorf("backoffFor(%d) = %v, want %v", attempt, got, want)
		}
	}
}

// TestRetryReason calls retryReason directly: a status code names itself, and a
// network error gets a short label.
func TestRetryReason(t *testing.T) {
	for _, tc := range []struct {
		status int
		err    error
		want   string
	}{
		{529, nil, "529"},
		{0, fmt.Errorf("read: %w", syscall.ECONNRESET), "connection reset"},
		{0, syscall.ECONNREFUSED, "connection refused"},
		{0, io.EOF, "connection closed"},
		{0, errors.New("other"), "network error"},
	} {
		if got := retryReason(tc.status, tc.err); got != tc.want {
			t.Errorf("retryReason(%d, %v) = %q, want %q", tc.status, tc.err, got, tc.want)
		}
	}
	if strings.Contains(retryReason(0, errors.New("Post https://host/?key=SECRET")), "SECRET") {
		t.Error("network reason echoes the error text")
	}
}
