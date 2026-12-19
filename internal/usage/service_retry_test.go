package usage

import (
	"context"
	"testing"
	"time"
)

// RetryNow is the "try again now" behind the usage panel's refresh: a cached
// failure is dropped so the next Get re-probes, a fresh success is kept, and
// a vendor that asked for back off (429 Retry-After) keeps its pacing.
func TestRetryNowDropsCachedFailureButHonorsRetryAfter(t *testing.T) {
	p := &fakeProbe{vendor: "retry-vendor"}
	svc := NewService()
	svc.Register(p)
	ctx := context.Background()

	if _, err := svc.Get(ctx, "retry-vendor", "", ""); err == nil {
		t.Fatal("first probe must fail")
	}
	if _, err := svc.Get(ctx, "retry-vendor", "", ""); err == nil || p.calls.Load() != 1 {
		t.Fatalf("negative cache must serve the failure without a second probe: calls=%d err=%v", p.calls.Load(), err)
	}

	svc.RetryNow("retry-vendor")
	p.result.Store(&cachedResult{info: &UsageInfo{Vendor: "retry-vendor"}})
	info, err := svc.Get(ctx, "retry-vendor", "", "")
	if err != nil || info == nil || p.calls.Load() != 2 {
		t.Fatalf("after RetryNow the next Get must re-probe: calls=%d info=%v err=%v", p.calls.Load(), info, err)
	}

	// A fresh success is not thrown away by RetryNow.
	svc.RetryNow("retry-vendor")
	if _, err := svc.Get(ctx, "retry-vendor", "", ""); err != nil || p.calls.Load() != 2 {
		t.Fatalf("RetryNow must keep a cached success: calls=%d err=%v", p.calls.Load(), err)
	}

	// 429 with Retry-After: the back-off entry survives RetryNow.
	p.result.Store(&cachedResult{err: &RateLimitedError{RetryAfter: 5 * time.Minute}})
	svc.Invalidate("retry-vendor")
	if _, err := svc.Get(ctx, "retry-vendor", "", ""); err == nil || p.calls.Load() != 3 {
		t.Fatalf("rate limit not surfaced: calls=%d err=%v", p.calls.Load(), err)
	}
	svc.RetryNow("retry-vendor")
	if _, err := svc.Get(ctx, "retry-vendor", "", ""); err == nil || p.calls.Load() != 3 {
		t.Fatalf("RetryNow must not reopen the hammer window during Retry-After: calls=%d err=%v", p.calls.Load(), err)
	}

	// A rate limit without Retry-After is an ordinary failure: retried at once.
	p.result.Store(&cachedResult{err: &RateLimitedError{}})
	svc.Invalidate("retry-vendor")
	if _, err := svc.Get(ctx, "retry-vendor", "", ""); err == nil || p.calls.Load() != 4 {
		t.Fatalf("rate limit without Retry-After not surfaced: calls=%d err=%v", p.calls.Load(), err)
	}
	svc.RetryNow("retry-vendor")
	if _, err := svc.Get(ctx, "retry-vendor", "", ""); err == nil || p.calls.Load() != 5 {
		t.Fatalf("RetryNow must drop a rate limit without Retry-After: calls=%d err=%v", p.calls.Load(), err)
	}
}

// The negative cache must be shorter than the sidebar's refresh tick so the
// tick after a failure re-probes instead of reading the stale error back.
func TestNegativeTTLShorterThanSidebarTick(t *testing.T) {
	if negativeTTL >= time.Minute {
		t.Fatalf("negativeTTL = %v, want < 1m so a 60s refresh tick always re-probes", negativeTTL)
	}
}

// DefaultService is shared: a second call returns the same instance with its
// cache, otherwise no caller would ever profit from the cache or back off.
func TestDefaultServiceIsShared(t *testing.T) {
	a, b := DefaultService(), DefaultService()
	if a == nil || a != b {
		t.Fatal("DefaultService must return one shared instance")
	}
	for _, v := range []string{"zai", "deepseek", "moonshot", "kimi", "minimax", "anthropic-oauth", "openrouter", "siliconflow", "volcengine"} {
		if !a.Has(v) {
			t.Errorf("shared service missing probe for %s", v)
		}
	}
}
