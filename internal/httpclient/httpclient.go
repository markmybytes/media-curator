// Package httpclient ports media_curator/services/http.py: the shared retry helper
// for the Notion and qBittorrent clients.
package httpclient

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultRetries     = 3
	DefaultAttempts    = DefaultRetries + 1
	BaseBackoffSeconds = 0.5
)

// HTTPStatusError is raised when an HTTP response has a non-success status code.
type HTTPStatusError struct {
	Code       int
	Detail     string
	RetryAfter *float64
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Code, e.Detail)
}

// IsRetryableMethod reports whether method is a read-only GET or idempotent PATCH.
func IsRetryableMethod(method string) bool {
	switch strings.ToUpper(method) {
	case "GET", "PATCH":
		return true
	default:
		return false
	}
}

// Doer is the HTTP transport seam (http.Client implements it).
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// Options configures retries.
type Options struct {
	Retry    bool
	Attempts int
	Sleep    func(time.Duration)
	Now      func() time.Time
}

// RequestWithRetry opens req and returns the body, retrying transient failures
// (timeouts, transport errors, 5xx and 429) with exponential backoff and
// honoring Retry-After. timeout applies per attempt (0 means no per-call timeout).
func RequestWithRetry(ctx context.Context, doer Doer, req *http.Request, timeout time.Duration, opts Options) ([]byte, error) {
	attempts := opts.Attempts
	if attempts <= 0 {
		attempts = DefaultAttempts
	}
	sleep := opts.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	now := opts.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	attempt := 1
	for {
		attemptCtx := ctx
		var cancel context.CancelFunc
		if timeout > 0 {
			attemptCtx, cancel = context.WithTimeout(ctx, timeout)
		}
		clone := req.Clone(attemptCtx)
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err == nil {
				clone.Body = body
			}
		}
		response, err := doer.Do(clone)
		var body []byte
		if err == nil {
			body, err = io.ReadAll(response.Body)
			_ = response.Body.Close()
			if cancel != nil {
				cancel()
			}
			if err != nil {
				// Transport read failure: treat like a transport error.
				response = nil
			} else if response.StatusCode >= 400 {
				detail := strings.ToValidUTF8(string(body), "\uFFFD")
				retryAfter := parseRetryAfter(response.Header.Get("Retry-After"), now)
				retryable := response.StatusCode == 429 || (response.StatusCode >= 500 && response.StatusCode < 600)
				if !opts.Retry || !retryable || attempt >= attempts {
					return nil, &HTTPStatusError{Code: response.StatusCode, Detail: detail, RetryAfter: retryAfter}
				}
				wait := backoff(attempt)
				if retryAfter != nil {
					wait = time.Duration(*retryAfter * float64(time.Second))
				}
				sleep(wait)
				attempt++
				continue
			} else {
				return body, nil
			}
		} else if cancel != nil {
			cancel()
		}
		if !opts.Retry || attempt >= attempts {
			return nil, err
		}
		sleep(backoff(attempt))
		attempt++
	}
}

func backoff(attempt int) time.Duration {
	seconds := BaseBackoffSeconds * float64(int(1)<<(attempt-1))
	return time.Duration(seconds * float64(time.Second))
}

func parseRetryAfter(raw string, now func() time.Time) *float64 {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil
	}
	if seconds, err := strconv.ParseFloat(text, 64); err == nil {
		if seconds < 0 {
			seconds = 0
		}
		return &seconds
	}
	target, err := http.ParseTime(text)
	if err != nil {
		return nil
	}
	delta := target.Sub(now()).Seconds()
	if delta < 0 {
		delta = 0
	}
	return &delta
}
