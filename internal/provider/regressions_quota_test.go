// quota regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
)

// ---- from issue302_306_test.go ----

func TestClassifyLLMError_TokenCountNotAuth(t *testing.T) {
	err := fmt.Errorf("request failed: requested 40123 tokens, maximum is 131072")
	if got := ClassifyLLMError(err); got == FailureAuth {
		t.Fatalf("token-count message misclassified as FailureAuth: %v", got)
	}
}

func TestClassifyLLMError_Anchored401StillAuth(t *testing.T) {
	for _, msg := range []string{
		"request failed: status 401 unauthorized body",
		`openai: {"error":{"status":401,"message":"bad key"}}`,
		"statusCode:401",
		"invalid api key provided",

		"error, status code: 401, message: You must be a member of an organization to use the API",
		"error, status code: 401, status: , message: bad key",
		"failed with code: 401",
		"relay said 401,\nbody empty",
	} {
		if got := ClassifyLLMError(fmt.Errorf("%s", msg)); got != FailureAuth {
			t.Errorf("expected FailureAuth for %q, got %v", msg, got)
		}
	}
}

func TestClassifyLLMError_OverflowNotAuthQuota(t *testing.T) {
	err := fmt.Errorf("request failed: requested 40123 tokens, maximum is 131072")
	if IsContextOverflowError(err) != true {
		t.Fatalf("expected overflow detection for token-count message")
	}
	got := ClassifyLLMError(err)
	if got == FailureAuth || got == FailureQuota {
		t.Fatalf("overflow misclassified as %v", got)
	}
}

func TestMaybeFailover_CanceledNotCounted(t *testing.T) {
	f := &FallbackProvider{
		consecutiveFail: atomic.Int32{},
	}

	for i := 0; i < 5; i++ {
		_, retry := f.maybeFailover(context.Canceled, 0)
		if retry {
			t.Fatalf("cancellation offered fallback retry")
		}
		if f.consecutiveFail.Load() != 0 {
			t.Fatalf("cancellation incremented consecutiveFail to %d", f.consecutiveFail.Load())
		}
		if f.activeIdx.Load() != 0 {
			t.Fatalf("cancellation triggered sticky failover")
		}
	}
}

func TestIsRetryable_String400NotRetryable(t *testing.T) {
	for _, msg := range []string{
		"upstream request failed: status code: 400, message: invalid tool_use id: toolu_abc",
		`relay: {"status":400,"error":"bad request"}`,
		"statusCode:400 bad parameters",
	} {
		if isRetryable(fmt.Errorf("%s", msg)) {
			t.Errorf("expected 400 string error to be non-retryable: %q", msg)
		}
	}
}

func TestIsRetryable_String4xxNotRetryable(t *testing.T) {
	for _, code := range []string{"401", "403", "404"} {
		if isRetryable(fmt.Errorf("status code: %s", code)) {
			t.Errorf("expected %s string error to be non-retryable", code)
		}
	}
}

func TestIsRetryable_CanceledNeverRetryable(t *testing.T) {
	if isRetryable(context.Canceled) {
		t.Fatalf("context.Canceled should not be retryable")
	}
	var netErr net.Error = &timeoutErr{}
	if !isRetryable(netErr) {
		t.Fatalf("plain net timeout should remain retryable")
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// ---- from zz_issue_ratelimit_glm_window_test.go ----

// Captured live 2026-11-05 from zai cn-coding-openai (glm-5.3):
//
//	HTTP 429 {"error":{"code":"1308","message":"已达到 5 小时的使用上限。您的限额将在 2026-11-05 18:58:07 重置。"}}
//
// This is a RECOVERABLE plan-window limit: it must classify as rate_limited so
// the agent retries the call in place every 5 minutes until the window resets,
// instead of failing the turn as a hard quota.
func TestIssueRateLimitGLMWindowLimitIsRecoverable(t *testing.T) {
	real := errors.New(`429 {"error":{"code":"1308","message":"已达到 5 小时的使用上限。您的限额将在 2026-11-05 18:58:07 重置。"}}`)
	if got := ClassifyLLMError(real); got != FailureRateLimit {
		t.Fatalf("GLM 5-hour window limit classified as %v, want FailureRateLimit (recoverable, retry in place)", got)
	}
}

// The reset timestamp wording alone (no 5-hour phrase) must also be recovered.
func TestIssueRateLimitGLMResetWording(t *testing.T) {
	for _, s := range []string{
		"您的限额将在 2026-11-05 18:58:07 重置",
		"已达到小时使用上限，请稍后再试",
	} {
		if got := ClassifyLLMError(errors.New(s)); got != FailureRateLimit {
			t.Errorf("%q classified as %v, want FailureRateLimit", s, got)
		}
	}
}

// A genuinely dead plan/balance must still fail fast - blind retry there would
// loop forever.
func TestIssueRateLimitGLMHardQuotaStillFailsFast(t *testing.T) {
	for _, s := range []string{
		"您的余额不足，请充值后重试",
		"账户欠费，服务已停止",
		"套餐已到期，请续费",
		"额度已用完",
	} {
		if got := ClassifyLLMError(errors.New(s)); got != FailureQuota {
			t.Errorf("%q classified as %v, want FailureQuota (hard, fail-fast)", s, got)
		}
	}
}

// The generic Chinese "使用上限" marker without reset semantics keeps its prior
// classification (hard quota) - we only promoted the window-limit forms.
func TestIssueRateLimitGenericUsageCeilingUnchanged(t *testing.T) {
	// "配额超限" has no reset/window wording -> stays quota.
	if got := ClassifyLLMError(errors.New("配额超限")); got != FailureQuota {
		t.Errorf("bare 配额超限 = %v, want FailureQuota (behavior preserved)", got)
	}
}
