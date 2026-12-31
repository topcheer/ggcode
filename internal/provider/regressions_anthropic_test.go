// anthropic regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ---- from issue1000_test.go ----

func TestIssue1000AnthropicWindowLimitNotQuotaExhausted(t *testing.T) {
	msg := "This request would exceed your usage limit for the 5-hour window. Your limit will reset at 5pm"
	cases := []struct {
		name string
		err  error
	}{
		{"429", fmt.Errorf("unexpected status 429: %s", msg)},
		{"plain", errors.New(msg)},
		{"weekly", errors.New("You have exceeded your weekly limit. Your limit will reset at 9am")},
	}
	for _, c := range cases {
		zh := UserFacingErrorLang(c.err, "zh-CN")
		if zh == "API 额度已用完或套餐已过期。请前往服务商页面查看额度状态、续订或充值后重试" {
			t.Errorf("%s: window limit misreported as permanent quota exhaustion: %q", c.name, zh)
		}
		en := UserFacingErrorLang(c.err, "en")
		if en == "API quota exhausted or plan expired. Check your provider dashboard, renew your plan or add credits, then retry" {
			t.Errorf("%s (en): window limit misreported as permanent quota exhaustion", c.name)
		}
	}
}

func TestIssue1000MiniMaxPermanentQuotaStillMatched(t *testing.T) {
	err := fmt.Errorf("status 429: usage limit exceeded, your 5-hour usage limit has been reached (code: 1028)")
	zh := UserFacingErrorLang(err, "zh-CN")
	if zh != "API 额度已用完或套餐已过期。请前往服务商页面查看额度状态、续订或充值后重试" {
		t.Errorf("permanent quota message lost its guidance: %q", zh)
	}
}

var _ = http.StatusTooManyRequests

// ---- from zz_issue2246_test.go ----

func TestIssue2246StopSequencesWithoutTemperature(t *testing.T) {
	p := newAnthropicProvider("k", "m", 1024, "")
	p.SetTemperature(0)

	p.SetSamplingOverride(&SamplingOverride{StopSequences: []string{"END", "\n\nUSER:"}})

	params := p.buildParams(context.Background(), nil, nil)
	if !reflect.DeepEqual(params.StopSequences, []string{"END", "\n\nUSER:"}) {
		t.Fatalf("stop_sequences must reach the request body with temperature=0, got %v", params.StopSequences)
	}

	p2 := newAnthropicProvider("k", "m", 1024, "")
	if got := p2.buildParams(context.Background(), nil, nil).StopSequences; len(got) != 0 {
		t.Fatalf("no sequences configured must omit the field, got %v", got)
	}
}

func TestIssue2266OverrideSequencesReachAnthropicParams(t *testing.T) {
	p := newAnthropicProvider("k", "m", 1024, "")
	p.SetSamplingOverride(&SamplingOverride{MaxTokens: 100, StopSequences: []string{"END"}})
	params := p.buildParams(context.Background(), nil, nil)
	if !reflect.DeepEqual(params.StopSequences, []string{"END"}) {
		t.Fatalf("override sequences must reach the request body, got %v", params.StopSequences)
	}
	if params.MaxTokens != 100 {
		t.Fatalf("override maxTokens must win, got %d", params.MaxTokens)
	}
	p.SetSamplingOverride(nil)
	if got := p.buildParams(context.Background(), nil, nil).StopSequences; len(got) != 0 {
		t.Fatalf("cleared override must fall back to defaults, got %v", got)
	}
}

// ---- from zz_issue2819_test.go ----

func TestIssue2819AnthropicFoldsInjectedUserMessages(t *testing.T) {
	msgs := []Message{
		{Role: "assistant", Content: []ContentBlock{
			{Type: "tool_use", ToolID: "t1", ToolName: "edit_file", Input: json.RawMessage(`{"file_path":"a.go"}`)},
		}},
		{Role: "user", Content: []ContentBlock{
			{Type: "text", Text: "[detector guidance] warning text"},
		}},
		{Role: "user", Content: []ContentBlock{
			{Type: "tool_result", ToolID: "t1", Output: "ok"},
		}},
	}

	p := &AnthropicProvider{}
	params := p.buildParams(context.Background(), msgs, nil)

	if len(params.Messages) != 2 {
		t.Fatalf("#2819: expected injected message folded (2 messages), got %d", len(params.Messages))
	}
	if string(params.Messages[0].Role) != "assistant" || string(params.Messages[1].Role) != "user" {
		t.Fatalf("#2819: unexpected roles: %v, %v", params.Messages[0].Role, params.Messages[1].Role)
	}
	content := params.Messages[1].Content
	if len(content) == 0 || content[0].OfToolResult == nil {
		t.Fatalf("#2819: first block of tool_result turn must be a tool_result block (Anthropic ordering), got %+v", content)
	}
	if content[0].OfToolResult.ToolUseID != "t1" {
		t.Fatalf("#2819: tool_result block id = %q, want t1", content[0].OfToolResult.ToolUseID)
	}
	found := false
	for _, b := range content[1:] {
		if b.OfText != nil && strings.Contains(b.OfText.Text, "[detector guidance]") {
			found = true
		}
	}
	if !found {
		t.Fatalf("#2819: folded guidance text not found after tool_result block: %+v", content)
	}

	ctParams := p.buildCountTokensParams(msgs)
	if len(ctParams.Messages) != 2 {
		t.Fatalf("#2819: countTokens path: expected 2 messages, got %d", len(ctParams.Messages))
	}
	ctContent := ctParams.Messages[1].Content
	if len(ctContent) == 0 || ctContent[0].OfToolResult == nil {
		t.Fatalf("#2819: countTokens path: first block must be tool_result, got %+v", ctContent)
	}
}

// ---- from zz_issue602_test.go ----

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

// ---- from zz_issue624_test.go ----

func TestIssue624_OpenAIGroupDoesNotDropAnthropicTokenHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("x-ratelimit-remaining-requests", "3")
	h.Set("x-ratelimit-limit-requests", "100")
	h.Set("anthropic-ratelimit-tokens-remaining", "500")
	h.Set("anthropic-ratelimit-tokens-limit", "100000")

	info := parseRateLimitHeaders(h)

	if info.RemainingRequests != 3 || info.LimitRequests != 100 {
		t.Fatalf("OpenAI request fields lost: %+v", info)
	}
	if info.RemainingTokens != 500 {
		t.Fatalf("RemainingTokens = %d, want 500 (Anthropic token headers must merge past the OpenAI-group early return, #624)", info.RemainingTokens)
	}
	if info.LimitTokens != 100000 {
		t.Fatalf("LimitTokens = %d, want 100000", info.LimitTokens)
	}
	frac := info.TokenFractionRemaining()
	if frac < 0.0049 || frac > 0.0051 {
		t.Fatalf("TokenFractionRemaining = %v, want ~0.005 (was 1.000 pre-fix)", frac)
	}
	if !info.IsCritical() {
		t.Fatal("token-exhausted mixed-header response must be IsCritical")
	}
}

func TestIssue624_SingleGroupStillParses(t *testing.T) {
	h := http.Header{}
	h.Set("x-ratelimit-remaining-requests", "99")
	h.Set("x-ratelimit-limit-requests", "100")
	info := parseRateLimitHeaders(h)
	if info.RemainingRequests != 99 || info.LimitRequests != 100 {
		t.Fatalf("OpenAI-requests-only parse changed: %+v", info)
	}
	if info.RemainingTokens != -1 || info.LimitTokens != -1 {
		t.Fatalf("absent Anthropic headers must stay -1: %+v", info)
	}

	h2 := http.Header{}
	h2.Set("x-ratelimit-remaining-tokens", "42")
	h2.Set("x-ratelimit-limit-tokens", "1000")
	info2 := parseRateLimitHeaders(h2)
	if info2.RemainingTokens != 42 || info2.LimitTokens != 1000 {
		t.Fatalf("OpenAI-tokens-only parse changed: %+v", info2)
	}
	if info2.RemainingRequests != -1 {
		t.Fatalf("absent request headers must stay -1: %+v", info2)
	}
}

// ---- from zz_issue708_test.go ----

func TestCalibratorFailureBackoffSuppressesRecalibration(t *testing.T) {
	c := newTokenCountCalibrator()
	if !c.shouldCalibrate() {
		t.Fatal("fresh calibrator should calibrate (first call)")
	}

	c.recordFailure()

	if c.shouldCalibrate() {
		t.Fatal("shouldCalibrate must be false during the backoff window")
	}

	c.mu.Lock()
	c.lastFailure = time.Now().Add(-6 * time.Second)
	c.mu.Unlock()
	if !c.shouldCalibrate() {
		t.Fatal("shouldCalibrate must be true after the backoff window elapses")
	}
}

func TestCalibratorBackoffEscalatesExponentially(t *testing.T) {
	c := newTokenCountCalibrator()

	for i := 1; i <= 3; i++ {
		c.recordFailure()
	}

	c.mu.Lock()
	c.lastFailure = time.Now().Add(-10 * time.Second)
	inBackoff := c.shouldCalibrate()
	c.mu.Unlock()
	if inBackoff {
		t.Fatal("after 3 consecutive failures, 10s must still be inside the 20s backoff")
	}

	c.mu.Lock()
	c.lastFailure = time.Now().Add(-25 * time.Second)
	escaped := c.shouldCalibrate()
	c.mu.Unlock()
	if !escaped {
		t.Fatal("25s must be outside the 20s backoff window")
	}
}

func TestCalibratorDisablesAfterMaxConsecutiveFailures(t *testing.T) {
	c := newTokenCountCalibrator()
	for i := 0; i < calibrateMaxConsecutiveFailures; i++ {
		c.recordFailure()
	}
	if c.shouldCalibrate() {
		t.Fatal("calibrator must be disabled after max consecutive failures")
	}
	c.mu.Lock()
	ratio := c.ratio
	enabled := c.enabled
	c.mu.Unlock()
	if enabled {
		t.Fatal("enabled must be false after max consecutive failures")
	}
	if ratio != 1.0 {
		t.Fatalf("disabled calibrator ratio = %f, want 1.0 (raw local estimate)", ratio)
	}
}

func TestCalibratorSuccessResetsFailureState(t *testing.T) {
	c := newTokenCountCalibrator()
	c.recordFailure()
	c.recordFailure()

	c.applyResult(1000, 1500)

	c.mu.Lock()
	failCount := c.failCount
	lastFailure := c.lastFailure
	c.mu.Unlock()
	if failCount != 0 || !lastFailure.IsZero() {
		t.Fatalf("success must reset failure state, got failCount=%d lastFailure=%v", failCount, lastFailure)
	}

	c.mu.Lock()
	c.lastCalibrate = time.Now().Add(-calibrateInterval - time.Second)
	c.callCount = calibrateMinCalls + 1
	c.mu.Unlock()
	if !c.shouldCalibrate() {
		t.Fatal("no residual backoff may survive a successful calibration")
	}
}

func TestCalibratorFailureFewerThanMaxKeepsEnabled(t *testing.T) {
	c := newTokenCountCalibrator()
	for i := 0; i < calibrateMaxConsecutiveFailures-1; i++ {
		c.recordFailure()
	}
	c.mu.Lock()
	enabled := c.enabled
	c.mu.Unlock()
	if !enabled {
		t.Fatal("calibrator must remain enabled below the consecutive-failure threshold")
	}
}

func TestIsAnthropicWindowLimitChineseQuotaVeto(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{

		{"would exceed your usage limit for the 5-hour window (limit will reset at 9pm)", true},
		{"your weekly limit will reset on monday", true},

		{"insufficient_quota: your limit will reset at ...", false},

		{"rate limit exceeded: limit will reset at 2026-01-01, 使用上限已达", false},
		{"429: your limit will reset soon; 配额超限，请升级套餐", false},
		{"limit will reset; 额度已用完", false},
	}
	for _, tc := range cases {
		if got := isAnthropicWindowLimit(lowercase(tc.msg)); got != tc.want {
			t.Errorf("isAnthropicWindowLimit(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}

func lowercase(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

// ---- from zz_issue722_test.go ----

func TestIssue722_RetryBudgetSleep(t *testing.T) {
	cases := []struct {
		name       string
		deadlineIn time.Duration
		delay      time.Duration
		wantErr    error
		wantDone   bool
		minElapsed time.Duration
		maxElapsed time.Duration
	}{
		{
			name:       "expired budget returns sentinel without sleeping",
			deadlineIn: -1 * time.Second,
			delay:      5 * time.Second,
			wantErr:    errRetryBudgetExhausted,
			wantDone:   true,
			maxElapsed: 1 * time.Second,
		},
		{
			name:       "sleep longer than remaining is truncated then sentinel",
			deadlineIn: 80 * time.Millisecond,
			delay:      time.Hour,
			wantErr:    errRetryBudgetExhausted,
			wantDone:   true,
			minElapsed: 50 * time.Millisecond,
			maxElapsed: 5 * time.Second,
		},
		{
			name:       "sleep within budget returns nil",
			deadlineIn: 10 * time.Second,
			delay:      10 * time.Millisecond,
			wantErr:    nil,
			wantDone:   false,
			maxElapsed: 2 * time.Second,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &retryBudget{deadline: time.Now().Add(tc.deadlineIn)}
			start := time.Now()
			err := b.sleep(context.Background(), tc.delay)
			elapsed := time.Since(start)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("sleep err = %v, want %v", err, tc.wantErr)
			}
			if b.done != tc.wantDone {
				t.Fatalf("budget.done = %v, want %v", b.done, tc.wantDone)
			}
			if elapsed < tc.minElapsed {
				t.Fatalf("elapsed %v < min %v (sleep should not be skipped)", elapsed, tc.minElapsed)
			}
			if elapsed > tc.maxElapsed {
				t.Fatalf("elapsed %v > max %v (sleep exceeded the budget cap)", elapsed, tc.maxElapsed)
			}
		})
	}
}

func TestIssue722_RetryWithBackoffCtx_BudgetCap(t *testing.T) {

	oldBudget := providerRetryTimeBudget
	providerRetryTimeBudget = 50 * time.Millisecond
	t.Cleanup(func() { providerRetryTimeBudget = oldBudget })

	var calls atomic.Int32
	providerErr := errors.New("status code: 503 Service Unavailable")
	start := time.Now()
	err := retryWithBackoffCtx(context.Background(), func() error {
		calls.Add(1)
		return providerErr
	}, providerRetryAttempts, false)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error after exhausted budget")
	}
	if !errors.Is(err, errRetryBudgetExhausted) {
		t.Fatalf("error should wrap errRetryBudgetExhausted, got: %v", err)
	}
	if !errors.Is(err, providerErr) {
		t.Fatalf("error should preserve the provider error, got: %v", err)
	}
	if got := calls.Load(); got > 3 {
		t.Fatalf("fn called %d times — budget cap should stop retries early (max 20 attempts)", got)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("retry loop took %v — cumulative backoff budget not enforced", elapsed)
	}
}

func TestIssue722_RetryWithBackoffCtx_UnbudgetedStillRetries(t *testing.T) {

	oldBudget := providerRetryTimeBudget
	providerRetryTimeBudget = 1 * time.Hour
	t.Cleanup(func() { providerRetryTimeBudget = oldBudget })
	oldSleep := retrySleep
	retrySleep = func(ctx context.Context, delay time.Duration) error { return nil }
	t.Cleanup(func() { retrySleep = oldSleep })

	var calls atomic.Int32
	err := retryWithBackoffCtx(context.Background(), func() error {
		calls.Add(1)
		if calls.Load() < 3 {
			return errors.New("status code: 502 Bad Gateway")
		}
		return nil
	}, providerRetryAttempts, false)
	if err != nil {
		t.Fatalf("expected success on 3rd attempt, got: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 3 calls, got %d", calls.Load())
	}
}

func TestIssue722_ChatUsageFallbackWhenOmitted(t *testing.T) {
	cases := []struct {
		name           string
		body           string
		wantInput      int
		wantOutput     int
		wantFromServer bool
	}{
		{
			name: "usage omitted by relay falls back to estimates",
			body: `{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hello world, this is a summary"},"finish_reason":"stop"}]}`,

			wantInput:  -1,
			wantOutput: -1,
		},
		{
			name:           "usage present is used verbatim",
			body:           `{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}`,
			wantInput:      7,
			wantOutput:     3,
			wantFromServer: true,
		},
		{
			name:       "zero-valued usage falls back to estimates",
			body:       `{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"a longer summary body"},"finish_reason":"stop"}],"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}}`,
			wantInput:  -1,
			wantOutput: -1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			p := NewOpenAIProviderWithBaseURL("test-key", "test-model", 9999, server.URL+"/v1")
			msgs := []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "please summarize this rather long conversation"}}}}
			resp, err := p.Chat(context.Background(), msgs, nil)
			if err != nil {
				t.Fatalf("Chat returned error: %v", err)
			}
			if tc.wantFromServer {
				if resp.Usage.InputTokens != tc.wantInput || resp.Usage.OutputTokens != tc.wantOutput {
					t.Fatalf("usage = %+v, want input=%d output=%d (server values must be kept)", resp.Usage, tc.wantInput, tc.wantOutput)
				}
				return
			}

			if resp.Usage.InputTokens <= 0 {
				t.Fatalf("usage.InputTokens = %d, want > 0 (relay omitted usage; CountTokens estimate missing)", resp.Usage.InputTokens)
			}
			if resp.Usage.OutputTokens <= 0 {
				t.Fatalf("usage.OutputTokens = %d, want > 0 (chars-based estimate missing)", resp.Usage.OutputTokens)
			}
		})
	}
}

func TestIssue722_ToolCallDeltaNilIndex(t *testing.T) {
	cases := []struct {
		name         string
		chunks       []string
		wantToolCall bool
		wantToolName string
		description  string
	}{
		{
			name: "single tool call without index defaults to 0",
			chunks: []string{
				`{"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"SF\"}"}}]},"finish_reason":null}]}`,
				`{"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			wantToolCall: true,
			wantToolName: "get_weather",
			description:  "minimal relay omitting index on a single-call delta must not discard the tool call",
		},
		{
			name: "multiple tool calls without index or id stay dropped",
			chunks: []string{
				`{"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"type":"function","function":{"name":"fn_one","arguments":"{}"}},{"type":"function","function":{"name":"fn_two","arguments":"{}"}}]},"finish_reason":null}]}`,
				`{"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			wantToolCall: false,
			description:  "#4535: multi-call deltas without index AND without id cannot be located and remain dropped (deltas carrying ids are covered by TestIssue4535_MultiToolCallDeltaNoIndexWithID)",
		},
		{
			name: "indexed tool calls still work",
			chunks: []string{
				`{"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_9","type":"function","function":{"name":"indexed_fn","arguments":"{}"}}]},"finish_reason":null}]}`,
				`{"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			},
			wantToolCall: true,
			wantToolName: "indexed_fn",
			description:  "regression control: explicit index keeps working",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for _, chunk := range tc.chunks {
					fmt.Fprintf(w, "data: %s\n\n", chunk)
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer server.Close()

			p := NewOpenAIProviderWithBaseURL("test-key", "test-model", 9999, server.URL+"/v1")
			ch, err := p.ChatStream(context.Background(), []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil)
			if err != nil {
				t.Fatalf("ChatStream returned error: %v", err)
			}

			var toolCalls []ToolCallDelta
			var sawDone bool
			timeout := time.After(30 * time.Second)
		loop:
			for {
				select {
				case ev, ok := <-ch:
					if !ok {
						break loop
					}
					switch ev.Type {
					case StreamEventToolCallDone:
						toolCalls = append(toolCalls, ev.Tool)
					case StreamEventError:
						t.Fatalf("unexpected stream error: %v", ev.Error)
					case StreamEventDone:
						sawDone = true
					}
				case <-timeout:
					t.Fatalf("%s: stream did not finish within 30s", tc.description)
				}
			}
			if !sawDone {
				t.Fatalf("%s: no Done event", tc.description)
			}
			if tc.wantToolCall {
				if len(toolCalls) != 1 {
					t.Fatalf("%s: got %d tool calls, want 1", tc.description, len(toolCalls))
				}
				if toolCalls[0].Name != tc.wantToolName {
					t.Fatalf("%s: tool name = %q, want %q", tc.description, toolCalls[0].Name, tc.wantToolName)
				}
			} else if len(toolCalls) != 0 {
				t.Fatalf("%s: got %d tool calls, want 0 (unlocatable deltas must be dropped)", tc.description, len(toolCalls))
			}
		})
	}
}

func TestIssue722_AnthropicMessageStartZeroDoesNotClobber(t *testing.T) {

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{},\"usage\":{\"input_tokens\":99,\"output_tokens\":2}}\n\n")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":0,\"output_tokens\":0}}}\n\n")
		fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n")
		fmt.Fprint(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer server.Close()

	p := NewAnthropicProviderWithBaseURL("test-key", "test-model", 9999, server.URL)
	ch, err := p.ChatStream(context.Background(), []Message{{Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}}}, nil)
	if err != nil {
		t.Fatalf("ChatStream returned error: %v", err)
	}

	var done *StreamEvent
	timeout := time.After(30 * time.Second)
loop:
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				break loop
			}
			if ev.Type == StreamEventError {
				t.Fatalf("unexpected stream error: %v", ev.Error)
			}
			if ev.Type == StreamEventDone {
				done = &ev
			}
		case <-timeout:
			t.Fatal("stream did not finish within 30s")
		}
	}
	if done == nil {
		t.Fatal("no Done event on stream")
	}
	if done.Usage.InputTokens != 99 {
		t.Fatalf("Usage.InputTokens = %d, want 99 (message_start with input_tokens=0 must not clobber the earlier non-zero delta)", done.Usage.InputTokens)
	}
}
