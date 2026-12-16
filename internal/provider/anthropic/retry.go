package anthropic

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"syscall"
	"time"

	"github.com/djm56/kirsch/internal/provider"
)

const (
	// defaultMaxAttempts is the number of requests one Stream call may send when
	// Options.MaxAttempts is not set (config key provider.retry_attempts, 3). The
	// number in force is Client.maxAttempts.
	defaultMaxAttempts = 3
	// maxRetryAfter is the longest Retry-After wait Stream honours.
	maxRetryAfter = 60 * time.Second
)

// retryAfterDigitsOnly matches a Retry-After given as whole seconds.
var retryAfterDigitsOnly = regexp.MustCompile(`^[0-9]+$`)

// backoffSchedule is the wait before retry n, indexed by the failed attempt
// number minus one. backoffFor reuses the last entry when attempt runs past it.
// Stream waits only after an attempt that another follows (client.go checks
// attempt < c.maxAttempts), so the entry for the last attempt is never waited on;
// TestBackoffForSchedule pins the values and the reuse of the last entry. The
// configured attempt count goes up to 6 (provider.retry_attempts), so attempts 4
// and 5 are followed by the last entry, 16 s, again.
var backoffSchedule = []time.Duration{time.Second, 4 * time.Second, 16 * time.Second}

// backoffFor returns the backoff wait after the given failed attempt (1-based).
func backoffFor(attempt int) time.Duration {
	i := attempt - 1
	if i < 0 {
		i = 0
	}
	if i >= len(backoffSchedule) {
		i = len(backoffSchedule) - 1
	}
	return backoffSchedule[i]
}

// isRetryable reports whether a failed attempt may be retried. status is the
// HTTP status, 0 when there was none; isLockout is the Lockout hook's verdict on a
// 429, taken once per attempt. The conditions are the checks below, with
// isNetworkError deciding which network errors are transient;
// TestRetryStatusesRetried and TestRetryNotRetried pin the statuses.
func (c *Client) isRetryable(status int, err error, isLockout bool) bool {
	if (status >= 500 && status <= 599) || status == http.StatusRequestTimeout {
		return true
	}
	if status == http.StatusTooManyRequests {
		return !isLockout
	}
	return isNetworkError(err)
}

// retryWait returns how long to wait before the attempt after the failed one.
// A Retry-After header, given as whole seconds or an HTTP-date, replaces the
// backoff; a value beyond maxRetryAfter returns an *Error (KindRateLimited for a
// 429, KindUnavailable otherwise) with Attempts 0. A header in any other form is
// ignored and the backoff applies.
func (c *Client) retryWait(status int, headers http.Header, attempt int) (time.Duration, error) {
	if retryAfter := headers.Get("Retry-After"); retryAfter != "" {
		tooLong := &Error{Kind: KindUnavailable, Status: status, Attempts: 0, Message: "retry-after exceeded maximum"}
		if status == http.StatusTooManyRequests {
			tooLong.Kind = KindRateLimited
		}
		if retryAfterDigitsOnly.MatchString(retryAfter) {
			secs, err := strconv.ParseInt(retryAfter, 10, 64)
			if err == nil && secs <= int64(maxRetryAfter/time.Second) {
				return time.Duration(secs) * time.Second, nil
			}
			return 0, tooLong
		}
		if t, err := http.ParseTime(retryAfter); err == nil {
			wait := time.Until(t)
			if wait < 0 {
				wait = 0
			}
			if wait > maxRetryAfter {
				return 0, tooLong
			}
			return wait, nil
		}
	}
	return backoffFor(attempt), nil
}

// retryReason names a failed attempt for a retry event: the status code, or a
// short label for a network error.
func retryReason(status int, err error) string {
	if status != 0 {
		return strconv.Itoa(status)
	}
	switch {
	case errors.Is(err, errStalled):
		return "no data from the provider"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection reset"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection closed"
	default:
		return "network error"
	}
}

// retryEvent builds the non-terminal event sent before a retry wait. attempt is
// the attempt that failed; status is 0 when err, a network error, caused it.
func retryEvent(attempt, status int, wait time.Duration, err error) provider.StreamEvent {
	return provider.StreamEvent{
		Type: provider.EventRetrying,
		Retry: &provider.RetryInfo{
			Attempt: attempt,
			Wait:    wait,
			Status:  status,
			Reason:  retryReason(status, err),
		},
	}
}

// logRetry logs a retry attempt.
func (c *Client) logRetry(attempt int, status int, wait time.Duration) {
	if c.log == nil {
		return
	}
	c.log.Debug("provider retry", slog.Int("attempt", attempt), slog.Int("status", status), slog.String("wait", wait.String()))
}
