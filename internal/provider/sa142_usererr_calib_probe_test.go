package provider

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/sashabaranov/go-openai"
)

type sa142StatusErr struct {
	code int
	msg  string
}

func (e *sa142StatusErr) Error() string       { return e.msg }
func (e *sa142StatusErr) HTTPStatusCode() int { return e.code }

func TestSA142_UserFacingErrorLang(t *testing.T) {
	cases := []struct {
		name string
		err  error
		zh   string
		en   string
	}{
		{
			name: "401 auth",
			err:  &openai.APIError{HTTPStatusCode: http.StatusUnauthorized, Message: "bad key"},
			zh:   "API 密钥无效",
			en:   "Invalid or missing API key",
		},
		{
			name: "403 terminated",
			err:  &openai.APIError{HTTPStatusCode: http.StatusForbidden, Message: "your account has been access_terminated"},
			zh:   "本计费周期",
			en:   "this billing cycle",
		},
		{
			name: "403 billing-cycle usage limit",
			err:  &openai.APIError{HTTPStatusCode: http.StatusForbidden, Message: "usage limit reached for this billing cycle"},
			zh:   "本计费周期",
			en:   "this billing cycle",
		},
		{
			name: "403 rate limit flavor",
			err:  &openai.APIError{HTTPStatusCode: http.StatusForbidden, Message: "rate limit hit"},
			zh:   "请求太频繁或额度不足",
			en:   "Rate limited or quota exceeded",
		},
		{
			name: "403 plain",
			err:  &openai.APIError{HTTPStatusCode: http.StatusForbidden, Message: "nope"},
			zh:   "无权访问该接口",
			en:   "Access denied",
		},
		{
			name: "404",
			err:  &openai.APIError{HTTPStatusCode: http.StatusNotFound, Message: "no route"},
			zh:   "接口不存在 (404)",
			en:   "Endpoint not found (404)",
		},
		{
			name: "429 coding-plan permanent",
			err:  &openai.APIError{HTTPStatusCode: http.StatusTooManyRequests, Message: "coding plan quota exceeded"},
			zh:   "额度已用完或套餐已过期",
			en:   "quota exhausted or plan expired",
		},
		{
			name: "429 balance permanent",
			err:  &openai.APIError{HTTPStatusCode: http.StatusTooManyRequests, Message: "余额不足，请充值"},
			zh:   "额度已用完或套餐已过期",
			en:   "quota exhausted or plan expired",
		},
		{
			name: "429 transient",
			err:  &openai.APIError{HTTPStatusCode: http.StatusTooManyRequests, Message: "slow down"},
			zh:   "请求太频繁",
			en:   "Rate limited by the server",
		},
		{
			name: "blind spot zh stem",
			err:  errors.New("totally unrecognized sa142 failure shape"),
			zh:   fallbackErrMsgZh,
			en:   fallbackErrMsgEn,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := UserFacingErrorLang(tc.err, "zh-CN"); !strings.Contains(got, tc.zh) {
				t.Fatalf("zh message %q missing %q", got, tc.zh)
			}
			if got := UserFacingErrorLang(tc.err, "en"); !strings.Contains(got, tc.en) {
				t.Fatalf("en message %q missing %q", got, tc.en)
			}
		})
	}
	if got := UserFacingErrorLang(nil, "zh-CN"); got != "" {
		t.Fatalf("nil error must map to empty string, got %q", got)
	}

	wrapped := fmt.Errorf("outer: %w", &openai.APIError{HTTPStatusCode: http.StatusUnauthorized, Message: "k"})
	if got := UserFacingErrorLang(wrapped, "en"); !strings.Contains(got, "Invalid or missing API key") {
		t.Fatalf("wrapped 401 misclassified: %q", got)
	}

	duck := &sa142StatusErr{code: http.StatusUnauthorized, msg: "custom wrapper"}
	if got := UserFacingErrorLang(duck, "en"); !strings.Contains(got, "Invalid or missing API key") {
		t.Fatalf("duck-typed status error misclassified: %q", got)
	}
}

func TestSA142_TruncateRawError(t *testing.T) {
	short := truncateRawError("tiny")
	if short != "tiny" {
		t.Fatalf("short raw = %q", short)
	}
	long := strings.Repeat("a", blindSpotRawLimit*2)
	got := truncateRawError(long)
	if !strings.HasSuffix(got, "…(truncated)") || len(got) > blindSpotRawLimit+len("…(truncated)")+10 {
		t.Fatalf("long raw truncation wrong: len=%d suffix=%q", len(got), got[len(got)-20:])
	}
	cjk := strings.Repeat("汉", blindSpotRawLimit)
	gotCJK := truncateRawError(cjk)
	if !utf8.ValidString(gotCJK) {
		t.Fatal("CJK truncation produced invalid UTF-8 (mid-rune cut)")
	}
	if !strings.HasSuffix(gotCJK, "…(truncated)") {
		t.Fatalf("CJK truncation missing marker: %q", gotCJK[len(gotCJK)-30:])
	}
}

func TestSA142_BlindSpotAndStatus(t *testing.T) {
	if IsBlindSpotError(nil) {
		t.Fatal("nil error is not a blind spot")
	}
	if IsBlindSpotError(&openai.APIError{HTTPStatusCode: 401, Message: "x"}) {
		t.Fatal("classified 401 is not a blind spot")
	}
	if !IsBlindSpotError(errors.New("xyzzy unclassifiable")) {
		t.Fatal("unclassifiable error must be a blind spot")
	}
	if got := extractHTTPStatus(nil); got != 0 {
		t.Fatalf("extractHTTPStatus(nil) = %d", got)
	}
	if got := extractHTTPStatus(errors.New("plain")); got != 0 {
		t.Fatalf("extractHTTPStatus(plain) = %d", got)
	}
	if got := extractHTTPStatus(&openai.APIError{HTTPStatusCode: 503}); got != 503 {
		t.Fatalf("extractHTTPStatus(openai) = %d", got)
	}
	if got := extractHTTPStatus(&sa142StatusErr{code: 403}); got != 403 {
		t.Fatalf("extractHTTPStatus(duck) = %d", got)
	}
	if !hasHTTPStatus(&sa142StatusErr{code: 403}, 403) {
		t.Fatal("hasHTTPStatus missed the duck-typed carrier")
	}
	if hasHTTPStatus(&sa142StatusErr{code: 403}, 401) {
		t.Fatal("hasHTTPStatus matched the wrong status")
	}
}

func TestSA142_TokenCalibrator(t *testing.T) {
	c := newTokenCountCalibrator()
	if got := c.currentRatio(); got != 1.0 {
		t.Fatalf("initial ratio = %v, want 1.0", got)
	}

	c.applyResult(0, 100)
	c.applyResult(100, 0)
	c.applyResult(-5, -5)
	if got := c.currentRatio(); got != 1.0 {
		t.Fatalf("invalid samples moved the ratio to %v", got)
	}

	c.applyResult(100, 130)
	first := c.currentRatio()
	if first != clampRatio(1.3) {
		t.Fatalf("first calibration ratio = %v, want clamp(1.3)", first)
	}

	c.applyResult(100, 100)
	want := clampRatio(first*0.7 + 1.0*0.3)
	if got := c.currentRatio(); got != want {
		t.Fatalf("incremental ratio = %v, want %v", got, want)
	}

	c2 := newTokenCountCalibrator()
	c2.recordSkip()
	c2.mu.Lock()
	skipped := !c2.lastCalibrate.IsZero()
	c2.mu.Unlock()
	if !skipped {
		t.Fatal("recordSkip did not advance lastCalibrate")
	}

	c3 := newTokenCountCalibrator()
	c3.recordFailure()
	c3.mu.Lock()
	backingOff := !c3.lastFailure.IsZero() && c3.enabled
	c3.mu.Unlock()
	if !backingOff {
		t.Fatal("first failure must start the backoff window while enabled")
	}
	for i := 0; i < calibrateMaxConsecutiveFailures; i++ {
		c3.recordFailure()
	}
	if c3.enabled || c3.currentRatio() != 1.0 {
		t.Fatal("calibrator must disable and reset ratio after consecutive failures")
	}
	c3.recordSkip()
	c3.recordFailure()

	c4 := newTokenCountCalibrator()
	c4.disable()
	if c4.enabled || c4.currentRatio() != 1.0 {
		t.Fatal("disable() must turn calibration off")
	}
	c4.disable()

	if clampRatio(-1) != ratioClampMin || clampRatio(1e9) != ratioClampMax || clampRatio(0.5) != 0.5 {
		t.Fatalf("clampRatio bounds wrong: %v %v %v", clampRatio(-1), clampRatio(1e9), clampRatio(0.5))
	}
}

func TestSA142_CopilotHelpers(t *testing.T) {
	if err := validateCopilotResolved("", "key"); err == nil {
		t.Fatal("empty baseURL must be rejected")
	}
	if err := validateCopilotResolved("  ", "key"); err == nil {
		t.Fatal("blank baseURL must be rejected")
	}
	if err := validateCopilotResolved("https://x", ""); err == nil {
		t.Fatal("empty apiKey must be rejected")
	}
	if err := validateCopilotResolved("https://x", "key"); err != nil {
		t.Fatalf("valid resolved rejected: %v", err)
	}

	isAgent, isVision := inspectCopilotRequest([]byte(`{"messages":[{"role":"assistant","content":"hi"}]}`))
	if !isAgent || isVision {
		t.Fatalf("assistant-last string content: agent=%v vision=%v, want true/false", isAgent, isVision)
	}
	isAgent, isVision = inspectCopilotRequest([]byte(`{"messages":[{"role":"user","content":[{"type":"image_url"}]}]}`))
	if isAgent || !isVision {
		t.Fatalf("user image content: agent=%v vision=%v, want false/true", isAgent, isVision)
	}
	isAgent, isVision = inspectCopilotRequest([]byte(`{"messages":[{"role":"user","content":[{"type":"text"}]}]}`))
	if isAgent || isVision {
		t.Fatalf("plain user content: agent=%v vision=%v, want false/false", isAgent, isVision)
	}
	if isAgent, isVision = inspectCopilotRequest([]byte(`not-json`)); isAgent || isVision {
		t.Fatalf("malformed body: agent=%v vision=%v, want false/false", isAgent, isVision)
	}

	p := NewCopilotProvider("k", "m", 10, "http://127.0.0.1:9")
	p.SetImpersonatedUA("sa142-ua")
	if rt, ok := p.OpenAIProvider.transport.base.(*copilotHeaderRoundTripper); !ok || rt.impersonatedUA != "sa142-ua" {
		t.Fatalf("impersonated UA not installed: ok=%v ua=%q", ok, rt.impersonatedUA)
	}
	bare := &CopilotProvider{}
	bare.SetImpersonatedUA("x")
}

func TestSA142_MakeProbeKey(t *testing.T) {
	if got := MakeProbeKey(" v ", " u ", " m "); got != "v|u|m" {
		t.Fatalf("MakeProbeKey = %q", got)
	}
}
