package provider

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestIssue602_R1_StringFallback402NotRetryable(t *testing.T) {

	msgs := []string{
		`error, status code: 402, message: Payment Required - billing hard limit reached`,
		`Request failed with status code 402: credit balance is zero`,
		"400 Bad Request-ish decoy must not save us: status code: 402.",
	}
	for _, msg := range msgs {
		err := errors.New(msg)
		if !containsHTTPStatus(msg, "402") {
			t.Fatalf("containsHTTPStatus should recognize 402 in %q", msg)
		}
		if isRetryable(err) {
			t.Fatalf("isRetryable(string 402) = true, want false: %q", msg)
		}
	}
}

func TestIssue602_R1_StringFallback413NotRetryable(t *testing.T) {
	err := errors.New(`error, status code: 413, message: payload too large (request body exceeds limit)`)
	if isRetryable(err) {
		t.Fatal("isRetryable(string 413) = true, want false")
	}
}

func TestIssue602_R1_TypedVsStringAgreement(t *testing.T) {

	for _, code := range []int{400, 401, 402, 403, 404, 413, 422} {
		if isRetryableHTTPStatus(code) {
			t.Errorf("typed %d: isRetryableHTTPStatus = true, want false", code)
		}
		strErr := fmt.Errorf("error, status code: %d, message: boom", code)
		if isRetryable(strErr) {
			t.Errorf("string %d: isRetryable = true, want false", code)
		}
	}

	for _, code := range []int{408, 429, 500, 502, 503, 529} {
		if !isRetryableHTTPStatus(code) {
			t.Errorf("typed %d: isRetryableHTTPStatus = false, want true", code)
		}
		strErr := fmt.Errorf("error, status code: %d, message: boom", code)
		if !isRetryable(strErr) {
			t.Errorf("string %d: isRetryable = false, want true", code)
		}
	}
}

type mockStreamProvider struct {
	name   string
	events int
}

type errThenHangProvider struct {
	name string
}

func TestIssue602_R3_FiveDigitStatusDoesNotPierceAuthAnchor(t *testing.T) {
	err := errors.New(`request failed: {"error":{"message":"invalid model id","type":"invalid_request_error","param":null,"code":"model_not_found","status":40139}}`)
	if got := ClassifyLLMError(err); got != FailureTransient {
		t.Fatalf("ClassifyLLMError(status=40139) = %v, want FailureTransient (not auth)", got)
	}
}

func TestIssue602_R3_FiveDigitStatusDoesNotPierceRateLimitAnchor(t *testing.T) {

	err := errors.New(`upstream responded {"error":{"message":"model unavailable for account tier","status":42999}}`)
	if got := ClassifyLLMError(err); got != FailureTransient {
		t.Fatalf("ClassifyLLMError(status=42999) = %v, want FailureTransient (not rate limit)", got)
	}
}

func TestIssue602_R3_RealFourDigitStatusStillMatches(t *testing.T) {

	authErr := errors.New(`error, status code: 401, message: invalid x-api-key`)
	if got := ClassifyLLMError(authErr); got != FailureAuth {
		t.Fatalf("ClassifyLLMError(401 with comma) = %v, want FailureAuth", got)
	}
	rlErr := errors.New(`error, status code: 429, message: rate limit exceeded`)
	if got := ClassifyLLMError(rlErr); got != FailureRateLimit {
		t.Fatalf("ClassifyLLMError(429 with comma) = %v, want FailureRateLimit", got)
	}
	jsonAuth := errors.New(`{"error":{"status":401,"message":"unauthorized"}}`)
	if got := ClassifyLLMError(jsonAuth); got != FailureAuth {
		t.Fatalf("ClassifyLLMError(json 401) = %v, want FailureAuth", got)
	}
	jsonRL := errors.New(`{"error":{"status":429,"message":"rate_limited"}}`)
	if got := ClassifyLLMError(jsonRL); got != FailureRateLimit {
		t.Fatalf("ClassifyLLMError(json 429) = %v, want FailureRateLimit", got)
	}

	if !containsPatternAnchored(`bad status":401`, `status":401`) {
		t.Error("anchor should match at end-of-string")
	}
	if !containsPatternAnchored(`bad status":401, more`, `status":401`) {
		t.Error("anchor should match before comma")
	}
	if containsPatternAnchored(`bad status":40139`, `status":401`) {
		t.Error("anchor must not match when followed by a digit")
	}

	if containsHTTPStatus(`status code: 42999, msg`, "429") {
		t.Error("containsHTTPStatus(42999) must not match 429")
	}
	if !containsHTTPStatus(`status code: 429, msg`, "429") {
		t.Error("containsHTTPStatus(429,) must match 429")
	}
}

func TestIssue602_R4_NonAnthropicQuotaWithResetPhraseIsQuota(t *testing.T) {
	err := errors.New(`insufficient_quota: usage limit exceeded; your limit will reset at 2026-01-01T00:00Z. upgrade your plan`)
	if got := ClassifyLLMError(err); got != FailureQuota {
		t.Fatalf("ClassifyLLMError(openai insufficient_quota + reset phrase) = %v, want FailureQuota", got)
	}
	if !IsQuotaExhaustedError(err) {
		t.Fatal("IsQuotaExhaustedError(insufficient_quota + reset phrase) = false, want true")
	}
}

func TestIssue602_R4_AnthropicWindowLimitStillRateLimit(t *testing.T) {

	err := errors.New(`rate_limit_error: your limit will reset at 5:00pm (America/Los_Angeles)`)
	if got := ClassifyLLMError(err); got != FailureRateLimit {
		t.Fatalf("ClassifyLLMError(anthropic window limit) = %v, want FailureRateLimit", got)
	}
	if IsQuotaExhaustedError(err) {
		t.Fatal("anthropic window-limit 429 must not be quota")
	}
}

func TestIssue602_R6_MixedPrefixHeadersMerge(t *testing.T) {

	h := http.Header{}
	h.Set("anthropic-ratelimit-requests-remaining", "4")
	h.Set("anthropic-ratelimit-requests-limit", "100")
	h.Set("reratelimit-tokens-remaining", "5000")
	h.Set("reratelimit-tokens-limit", "100000")

	info := parseRateLimitHeaders(h)
	if info.RemainingTokens != 5000 {
		t.Fatalf("RemainingTokens = %d, want 5000 (mixed prefix must merge, R6)", info.RemainingTokens)
	}
	if info.LimitTokens != 100000 {
		t.Fatalf("LimitTokens = %d, want 100000", info.LimitTokens)
	}
	if info.RemainingRequests != 4 {
		t.Fatalf("RemainingRequests = %d, want 4", info.RemainingRequests)
	}
	if info.LimitRequests != 100 {
		t.Fatalf("LimitRequests = %d, want 100", info.LimitRequests)
	}

	if frac := info.TokenFractionRemaining(); frac < 0.049 || frac > 0.051 {
		t.Fatalf("TokenFractionRemaining = %v, want ~0.05", frac)
	}
}

func TestIssue602_R6_SinglePrefixStillParses(t *testing.T) {

	h := http.Header{}
	h.Set("anthropic-ratelimit-tokens-remaining", "42")
	h.Set("anthropic-ratelimit-tokens-limit", "1000")
	info := parseRateLimitHeaders(h)
	if info.RemainingTokens != 42 || info.LimitTokens != 1000 {
		t.Fatalf("single-prefix parse changed: %+v", info)
	}
	h2 := http.Header{}
	h2.Set("reratelimit-requests-remaining", "7")
	info2 := parseRateLimitHeaders(h2)
	if info2.RemainingRequests != 7 {
		t.Fatalf("new-prefix-only parse: %+v", info2)
	}
}
