// retry regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sashabaranov/go-openai"
)

// ---- from issue518_test.go ----

func TestIsRetryable_String422NotRetryable(t *testing.T) {
	for _, msg := range []string{

		"error, status code: 422, message: invalid schema",

		"openai stream: error, status code: 422, message: invalid tool schema",

		`{"error":{"status":422,"message":"unprocessable entity"}}`,

		"statusCode:422 unprocessable entity",
	} {
		if isRetryable(fmt.Errorf("%s", msg)) {
			t.Errorf("expected 422 string error to be non-retryable: %q", msg)
		}
	}
}

func TestIsRetryable_String429StillRetryable(t *testing.T) {
	for _, msg := range []string{
		"error, status code: 429, message: rate limit exceeded",
		`{"error":{"status":429}}`,
		"statusCode:429 too many requests",
		"request failed with 429 ",
	} {
		if !isRetryable(fmt.Errorf("%s", msg)) {
			t.Errorf("expected 429 string error to remain retryable: %q", msg)
		}
	}

	for _, msg := range []string{
		"status code: 408, message: request timeout",
		"statusCode:409 conflict",
	} {
		if !isRetryable(fmt.Errorf("%s", msg)) {
			t.Errorf("expected %q to remain retryable (408/409 semantics)", msg)
		}
	}
}

func TestIsRetryable_DigitCoincidenceNotRetryCode(t *testing.T) {

	msg := "request id=42913 rejected by upstream validation: unknown field"

	for _, code := range []string{"408", "409", "429", "500", "502"} {
		if containsHTTPStatus(msg, code) {
			t.Errorf("containsHTTPStatus(%q, %q) should be false (digit coincidence)", msg, code)
		}
	}
}

// ---- from zz_issue2774_test.go ----

func TestIssue2774RetryPathsKeepFullBetaSet(t *testing.T) {
	src, err := readFileForIssue2774("anthropic.go")
	if err != nil {
		t.Fatalf("read anthropic.go: %v", err)
	}

	if n := strings.Count(src, `WithHeader("anthropic-beta"`); n != 1 {
		t.Fatalf("anthropic.go has %d WithHeader(\"anthropic-beta\") emitters, want exactly 1 (the aggregator) - split emitters overwrite each other per SDK Set semantics (#2774)", n)
	}

	if strings.Contains(src, "callOpts = nil") {
		t.Fatal("callOpts = nil found - retry paths must keep the full beta-header option set (#2774 Bug B)")
	}
}

func readFileForIssue2774(name string) (string, error) {
	data, err := os.ReadFile(name)
	return string(data), err
}

// ---- from zz_issue4214_test.go ----

func TestRetryAlwaysDoesNotRetryContextOverflow(t *testing.T) {
	SetRetryAlways(true)
	t.Cleanup(func() { SetRetryAlways(false) })

	overflow := errors.New("This model's maximum context length is 8192 tokens, however you requested 100000 tokens")
	if !IsContextOverflowError(overflow) {
		t.Fatal("precondition: fixture must be classified as context overflow")
	}
	if isRetryableForContext(context.Background(), overflow) {
		t.Fatal("retry-always must not retry a deterministic context overflow (#4214)")
	}
}

func TestRetryAlwaysStillRetriesGatewayErrors(t *testing.T) {
	SetRetryAlways(true)
	t.Cleanup(func() { SetRetryAlways(false) })

	gwErr := errors.New("unexpected 404 from upstream gateway: model not found")
	if !isRetryableForContext(context.Background(), gwErr) {
		t.Fatal("retry-always must keep retrying misleading gateway permanent codes")
	}
}

// ---- from zz_issue4729_test.go ----

type fakeTimeoutNetErr struct{}

func (fakeTimeoutNetErr) Error() string   { return "connection timed out (fake)" }
func (fakeTimeoutNetErr) Timeout() bool   { return true }
func (fakeTimeoutNetErr) Temporary() bool { return true }

type fakeNoTimeoutNetErr struct{}

func (fakeNoTimeoutNetErr) Error() string   { return "connection refused (fake)" }
func (fakeNoTimeoutNetErr) Timeout() bool   { return false }
func (fakeNoTimeoutNetErr) Temporary() bool { return true }

func TestIssue4729_IsTimeoutClassError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"net timeout", fakeTimeoutNetErr{}, true},
		{"wrapped net timeout", fmt.Errorf("post: %w", fakeTimeoutNetErr{}), true},
		{"deadline exceeded", context.DeadlineExceeded, true},
		{"wrapped deadline", fmt.Errorf("post: %w", context.DeadlineExceeded), true},
		{"string connection timed out", errors.New("Post \"https://api\": Connection Timed Out."), true},
		{"string context deadline exceeded", errors.New("Post: context deadline exceeded"), true},
		{"refused is not timeout class", fakeNoTimeoutNetErr{}, false},
		{"string refused", errors.New("dial tcp: connection refused"), false},
		{"generic 500", errors.New("status code: 500"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isTimeoutClassError(tc.err); got != tc.want {
				t.Fatalf("isTimeoutClassError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestIssue4729_TimeoutRetryNoticeCadence(t *testing.T) {
	err := fmt.Errorf("post: %w", context.DeadlineExceeded)
	for attempt, wantDue := range map[int]bool{
		0: false,
		1: false,
		2: true,
		3: false,
		4: false,
		5: true,
		8: true,
	} {
		got := TimeoutRetryNotice(err, attempt)
		if (got != "") != wantDue {
			t.Fatalf("attempt %d (retry %d): notice due=%v, got %q", attempt, attempt+1, wantDue, got)
		}
		if wantDue && !strings.Contains(got, fmt.Sprintf("Timeout retry %d", attempt+1)) {
			t.Fatalf("notice %q missing retry number %d", got, attempt+1)
		}
	}

	if got := TimeoutRetryNotice(errors.New("status code: 503"), 2); got != "" {
		t.Fatalf("non-timeout notice should be empty, got %q", got)
	}
}

func TestIssue4729_RetryWithBackoffCtxTimeoutRetriesInPlace(t *testing.T) {

	calls := 0
	origSleep := retrySleep
	retrySleep = func(context.Context, time.Duration) error { return nil }
	defer func() { retrySleep = origSleep }()

	const succeedAfter = 5
	err := retryWithBackoffCtx(context.Background(), func() error {
		calls++
		if calls >= succeedAfter {
			return nil
		}
		return fmt.Errorf("post: %w", context.DeadlineExceeded)
	}, 1, true)
	if err != nil {
		t.Fatalf("expected in-place retry to succeed, got %v", err)
	}
	if calls != succeedAfter {
		t.Fatalf("calls = %d, want %d", calls, succeedAfter)
	}
}

func TestIssue4729_RetryWithBackoffCtxNonTimeoutStillCapped(t *testing.T) {

	calls := 0
	err := retryWithBackoffCtx(context.Background(), func() error {
		calls++
		return errors.New("status code: 503")
	}, 2, false)
	if err == nil {
		t.Fatal("expected capped failure")
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 (cap respected)", calls)
	}
}

func TestIssue4729_WrapFriendlyKeepsChain(t *testing.T) {

	inner := fmt.Errorf("dial tcp: %w", context.DeadlineExceeded)
	w := WrapFriendly(inner)
	if w.Error() != FriendlyError(inner) {
		t.Fatalf("wrapped text %q != FriendlyError %q", w.Error(), FriendlyError(inner))
	}
	if !errors.Is(w, context.DeadlineExceeded) {
		t.Fatal("errors.Is(DeadlineExceeded) lost through WrapFriendly")
	}

	innerNet := fmt.Errorf("post: %w", fakeTimeoutNetErr{})
	w2 := WrapFriendly(innerNet)
	var netErr net.Error
	if !errors.As(w2, &netErr) {
		t.Fatal("errors.As(net.Error) lost through WrapFriendly")
	}
	if !netErr.Timeout() {
		t.Fatal("net.Error.Timeout() lost through WrapFriendly")
	}
	if WrapFriendly(nil) != nil {
		t.Fatal("WrapFriendly(nil) must be nil")
	}
}

func TestIssue4729_UserFacingTimeoutStringMapped(t *testing.T) {

	msg := UserFacingErrorLang(errors.New(`Post "https://api.example.com/v1": connection timed out`), "en")
	if !strings.Contains(msg, "connect") && !strings.Contains(msg, "network") {
		t.Fatalf("expected network-branch mapping, got blind-spot text: %q", msg)
	}
	zh := UserFacingErrorLang(errors.New(`Post "https://api.example.com/v1": connection timed out`), "zh")
	if !strings.Contains(zh, "无法连接") {
		t.Fatalf("expected zh network mapping, got %q", zh)
	}
}

// ---- from zz_retry_always_test.go ----

func TestRetryAlwaysPermanentErrorsBecomeRetryable(t *testing.T) {
	SetRetryAlways(true)
	t.Cleanup(func() { SetRetryAlways(false) })

	cases := []error{
		&openai.APIError{HTTPStatusCode: 401, Message: "unauthorized"},
		&openai.APIError{HTTPStatusCode: 404, Message: "model not found"},
		&openai.APIError{HTTPStatusCode: 422, Message: "unprocessable"},
		errors.New("status code: 400, message: bad request"),

		errors.New("quota exceeded: billing cycle"),
	}
	ctx := context.Background()
	for _, err := range cases {
		if !isRetryableForContext(ctx, err) {
			t.Fatalf("retry-always must retry %q", err)
		}
	}
}

func TestRetryAlwaysCancellationStillStops(t *testing.T) {
	SetRetryAlways(true)
	t.Cleanup(func() { SetRetryAlways(false) })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if isRetryableForContext(ctx, context.Canceled) {
		t.Fatal("canceled ctx must never retry, even with retry-always")
	}
	deadlineCtx, dCancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer dCancel()
	<-deadlineCtx.Done()
	if isRetryableForContext(deadlineCtx, context.DeadlineExceeded) {
		t.Fatal("deadline-exceeded ctx must never retry, even with retry-always")
	}
}

func TestRetryAlwaysBudgetUnlimited(t *testing.T) {
	SetRetryAlways(true)
	t.Cleanup(func() { SetRetryAlways(false) })

	b := &retryBudget{unlimited: true}
	if err := b.sleep(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("zero-deadline budget must not exhaust, got %v", err)
	}
	if b.done {
		t.Fatal("zero-deadline budget must never be marked done")
	}
}

func TestRetryAlwaysAttemptsUnlimited(t *testing.T) {
	SetRetryAlways(true)
	t.Cleanup(func() { SetRetryAlways(false) })

	if got := (callPolicy{maxRetries: 3}).attempts(); got != retryAlwaysAttempts {
		t.Fatalf("retry-always must ignore the configured cap of 3, got %d", got)
	}
}

func TestRetryAlwaysDisabledKeepsClassifier(t *testing.T) {
	if RetryAlwaysEnabled() {
		t.Fatal("retry-always must default to off")
	}
	err := &openai.APIError{HTTPStatusCode: 401, Message: "unauthorized"}
	if isRetryableForContext(context.Background(), err) {
		t.Fatal("401 must stay non-retryable when retry-always is off")
	}
	if got := (callPolicy{maxRetries: 3}).attempts(); got != 3 {
		t.Fatalf("configured cap must apply when retry-always is off, got %d", got)
	}
}
