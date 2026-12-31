package httpclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type outcome struct {
	status int
	body   string
	header http.Header
	err    error
}

type scriptedDoer struct {
	outcomes []outcome
	calls    int
	requests []*http.Request
}

func (d *scriptedDoer) Do(req *http.Request) (*http.Response, error) {
	idx := d.calls
	d.calls++
	d.requests = append(d.requests, req.Clone(context.Background()))
	if idx >= len(d.outcomes) {
		return nil, errors.New("scripted doer exhausted")
	}
	out := d.outcomes[idx]
	if out.err != nil {
		return nil, out.err
	}
	status := out.status
	if status == 0 {
		status = 200
	}
	header := out.header
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(out.body)),
	}, nil
}

func newRequest(t *testing.T) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "https://example.test/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func collectSleeps() (func(time.Duration), *[]float64) {
	sleeps := &[]float64{}
	return func(d time.Duration) {
		*sleeps = append(*sleeps, d.Seconds())
	}, sleeps
}

func TestSuccessAndRequestProperties(t *testing.T) {
	doer := &scriptedDoer{outcomes: []outcome{{body: "ok"}}}
	sleep, sleeps := collectSleeps()
	body, err := RequestWithRetry(context.Background(), doer, newRequest(t), 5*time.Second, Options{Retry: true, Sleep: sleep})
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "ok" || doer.calls != 1 || len(*sleeps) != 0 {
		t.Fatalf("body=%q calls=%d sleeps=%v", body, doer.calls, *sleeps)
	}
	if got := doer.requests[0].URL.String(); got != "https://example.test/x" {
		t.Errorf("url = %q", got)
	}
}

func Test5xxRetriesWithBackoffThenSucceeds(t *testing.T) {
	doer := &scriptedDoer{outcomes: []outcome{{status: 503}, {status: 500, body: "oops"}, {body: "ok"}}}
	sleep, sleeps := collectSleeps()
	body, err := RequestWithRetry(context.Background(), doer, newRequest(t), 5*time.Second, Options{Retry: true, Attempts: 3, Sleep: sleep})
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "ok" || doer.calls != 3 {
		t.Fatalf("body=%q calls=%d", body, doer.calls)
	}
	if len(*sleeps) != 2 || (*sleeps)[0] != 0.5 || (*sleeps)[1] != 1.0 {
		t.Errorf("sleeps = %v", *sleeps)
	}
}

func TestDefaultAttemptsAllowsThreeRetries(t *testing.T) {
	doer := &scriptedDoer{outcomes: []outcome{{status: 503}, {status: 503}, {status: 503}, {body: "ok"}}}
	sleep, sleeps := collectSleeps()
	body, err := RequestWithRetry(context.Background(), doer, newRequest(t), 5*time.Second, Options{Retry: true, Sleep: sleep})
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "ok" || doer.calls != 4 {
		t.Fatalf("body=%q calls=%d", body, doer.calls)
	}
	want := []float64{0.5, 1.0, 2.0}
	if len(*sleeps) != len(want) {
		t.Fatalf("sleeps = %v", *sleeps)
	}
	for i := range want {
		if (*sleeps)[i] != want[i] {
			t.Errorf("sleep %d = %v want %v", i, (*sleeps)[i], want[i])
		}
	}
}

func TestRetryAfterHeaderAndExhaustion(t *testing.T) {
	header := http.Header{"Retry-After": []string{"4"}}
	doer := &scriptedDoer{outcomes: []outcome{{status: 503, header: header}, {body: "ok"}}}
	sleep, sleeps := collectSleeps()
	if _, err := RequestWithRetry(context.Background(), doer, newRequest(t), 5*time.Second, Options{Retry: true, Sleep: sleep}); err != nil {
		t.Fatal(err)
	}
	if len(*sleeps) != 1 || (*sleeps)[0] != 4.0 {
		t.Errorf("sleeps = %v", *sleeps)
	}

	doer = &scriptedDoer{outcomes: []outcome{{status: 502, body: "bad gateway"}, {status: 502, body: "bad gateway"}, {status: 502, body: "bad gateway"}}}
	sleep, sleeps = collectSleeps()
	_, err := RequestWithRetry(context.Background(), doer, newRequest(t), 5*time.Second, Options{Retry: true, Attempts: 3, Sleep: sleep})
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("err = %v", err)
	}
	if statusErr.Code != 502 || statusErr.Detail != "bad gateway" || doer.calls != 3 || len(*sleeps) != 2 {
		t.Errorf("err=%+v calls=%d sleeps=%v", statusErr, doer.calls, *sleeps)
	}
}

func TestOther4xxNotRetried(t *testing.T) {
	doer := &scriptedDoer{outcomes: []outcome{{status: 404, body: "missing"}}}
	sleep, sleeps := collectSleeps()
	_, err := RequestWithRetry(context.Background(), doer, newRequest(t), 5*time.Second, Options{Retry: true, Attempts: 3, Sleep: sleep})
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) || statusErr.Code != 404 || statusErr.Detail != "missing" {
		t.Fatalf("err = %v", err)
	}
	if doer.calls != 1 || len(*sleeps) != 0 {
		t.Errorf("calls=%d sleeps=%v", doer.calls, *sleeps)
	}
}

func Test429RetryAfterAndExhausted(t *testing.T) {
	header := http.Header{"Retry-After": []string{"7"}}
	doer := &scriptedDoer{outcomes: []outcome{{status: 429, header: header}, {body: "ok"}}}
	sleep, sleeps := collectSleeps()
	if _, err := RequestWithRetry(context.Background(), doer, newRequest(t), 5*time.Second, Options{Retry: true, Attempts: 3, Sleep: sleep}); err != nil {
		t.Fatal(err)
	}
	if doer.calls != 2 || len(*sleeps) != 1 || (*sleeps)[0] != 7.0 {
		t.Errorf("calls=%d sleeps=%v", doer.calls, *sleeps)
	}

	doer = &scriptedDoer{outcomes: []outcome{{status: 429}, {body: "ok"}}}
	sleep, sleeps = collectSleeps()
	if _, err := RequestWithRetry(context.Background(), doer, newRequest(t), 5*time.Second, Options{Retry: true, Attempts: 3, Sleep: sleep}); err != nil {
		t.Fatal(err)
	}
	if len(*sleeps) != 1 || (*sleeps)[0] != 0.5 {
		t.Errorf("sleeps = %v", *sleeps)
	}

	header = http.Header{"Retry-After": []string{"3"}}
	doer = &scriptedDoer{outcomes: []outcome{
		{status: 429, header: header},
		{status: 429, header: header},
		{status: 429, header: header},
	}}
	sleep, sleeps = collectSleeps()
	_, err := RequestWithRetry(context.Background(), doer, newRequest(t), 5*time.Second, Options{Retry: true, Attempts: 3, Sleep: sleep})
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) || statusErr.Code != 429 {
		t.Fatalf("err = %v", err)
	}
	if statusErr.RetryAfter == nil || *statusErr.RetryAfter != 3.0 {
		t.Errorf("retry_after = %v", statusErr.RetryAfter)
	}
	if len(*sleeps) != 2 || (*sleeps)[0] != 3.0 || (*sleeps)[1] != 3.0 {
		t.Errorf("sleeps = %v", *sleeps)
	}
}

func TestTransientTransportErrorsRetryWithBackoff(t *testing.T) {
	failures := []error{
		context.DeadlineExceeded,
		errors.New("unreachable"),
		errors.New("reset"),
	}
	for _, failure := range failures {
		doer := &scriptedDoer{outcomes: []outcome{{err: failure}, {err: failure}, {err: failure}}}
		sleep, sleeps := collectSleeps()
		_, err := RequestWithRetry(context.Background(), doer, newRequest(t), 5*time.Second, Options{Retry: true, Attempts: 3, Sleep: sleep})
		if !errors.Is(err, failure) {
			t.Errorf("err = %v", err)
		}
		if doer.calls != 3 || len(*sleeps) != 2 || (*sleeps)[0] != 0.5 || (*sleeps)[1] != 1.0 {
			t.Errorf("calls=%d sleeps=%v", doer.calls, *sleeps)
		}
	}
}

func TestRetryFalseRaisesImmediately(t *testing.T) {
	doer := &scriptedDoer{outcomes: []outcome{{status: 503}, {body: "ok"}}}
	sleep, sleeps := collectSleeps()
	_, err := RequestWithRetry(context.Background(), doer, newRequest(t), 5*time.Second, Options{Retry: false, Attempts: 3, Sleep: sleep})
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) || statusErr.Code != 503 {
		t.Fatalf("err = %v", err)
	}
	if doer.calls != 1 || len(*sleeps) != 0 {
		t.Errorf("calls=%d sleeps=%v", doer.calls, *sleeps)
	}
}

func TestIsRetryableMethod(t *testing.T) {
	if !IsRetryableMethod("GET") || !IsRetryableMethod("patch") {
		t.Error("GET/PATCH should be retryable")
	}
	for _, method := range []string{"POST", "DELETE", "PUT"} {
		if IsRetryableMethod(method) {
			t.Errorf("%s should not be retryable", method)
		}
	}
}

func TestRetryReplaysRequestBody(t *testing.T) {
	doer := &scriptedDoer{outcomes: []outcome{{status: 503}, {body: "ok"}}}
	req, err := http.NewRequest(http.MethodPost, "https://example.test/x", strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	sleep, _ := collectSleeps()
	if _, err := RequestWithRetry(context.Background(), doer, req, 5*time.Second, Options{Retry: true, Sleep: sleep}); err != nil {
		t.Fatal(err)
	}
	if doer.calls != 2 {
		t.Fatalf("calls = %d", doer.calls)
	}
	for i, captured := range doer.requests {
		body, _ := io.ReadAll(captured.Body)
		if string(body) != "payload" {
			t.Errorf("attempt %d body = %q", i, body)
		}
	}
}
