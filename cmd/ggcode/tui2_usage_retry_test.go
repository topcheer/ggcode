package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/usage"
)

// usageRetryProbe stands in for a vendor probe in the shared default service.
type usageRetryProbe struct {
	calls atomic.Int32
	ratel atomic.Bool
}

func (p *usageRetryProbe) Vendor() string { return "usage-retry-test" }

func (p *usageRetryProbe) MatchesURL(baseURL string) bool {
	return baseURL == "https://usage-retry.invalid/v4"
}

func (p *usageRetryProbe) Fetch(ctx context.Context, baseURL, apiKey string) (*usage.UsageInfo, error) {
	p.calls.Add(1)
	if p.ratel.Load() {
		return nil, &usage.RateLimitedError{RetryAfter: 5 * time.Minute}
	}
	return nil, errors.New("boom")
}

func usageRetryTestConfig() *config.Config {
	cfg := &config.Config{Vendor: "usage-retry-test", Endpoint: "e", Model: "m"}
	cfg.Vendors = map[string]config.VendorConfig{
		"usage-retry-test": {
			Endpoints: map[string]config.EndpointConfig{
				"e": {BaseURL: "https://usage-retry.invalid/v4", APIKey: "k", SelectedModel: "m", Models: []string{"m"}},
			},
		},
	}
	return cfg
}

// The tui2 usage provider goes through the shared service, so a failed probe
// is cached for a while (the sidebar tick reads it back) and openTUIUsageRetry
// drops it for the panel's refresh - except while a 429 Retry-After is running.
func TestOpenTUIUsageRetryDropsCachedFailureButHonorsRetryAfter(t *testing.T) {
	probe := &usageRetryProbe{}
	usage.DefaultService().Register(probe)
	cfg := usageRetryTestConfig()

	infos := openTUIUsageInfos(cfg)
	if len(infos) != 1 || infos[0].Error != "boom" || probe.calls.Load() != 1 {
		t.Fatalf("first probe: infos=%+v calls=%d", infos, probe.calls.Load())
	}
	if infos = openTUIUsageInfos(cfg); infos[0].Error != "boom" || probe.calls.Load() != 1 {
		t.Fatalf("the shared service must cache the failure for the next tick: infos=%+v calls=%d", infos, probe.calls.Load())
	}

	openTUIUsageRetry(cfg)
	if infos = openTUIUsageInfos(cfg); probe.calls.Load() != 2 {
		t.Fatalf("after openTUIUsageRetry the provider must re-probe: calls=%d infos=%+v", probe.calls.Load(), infos)
	}

	// Back off requested: the retry hook must not reopen the hammer window.
	probe.ratel.Store(true)
	openTUIUsageRetry(cfg)
	if infos = openTUIUsageInfos(cfg); probe.calls.Load() != 3 || infos[0].Error == "" {
		t.Fatalf("rate limit not surfaced: calls=%d infos=%+v", probe.calls.Load(), infos)
	}
	openTUIUsageRetry(cfg)
	if infos = openTUIUsageInfos(cfg); probe.calls.Load() != 3 {
		t.Fatalf("RetryNow must keep the 429 back off: calls=%d infos=%+v", probe.calls.Load(), infos)
	}

	// Unknown selection: nothing to resolve, nothing to drop.
	openTUIUsageRetry(nil)
	openTUIUsageRetry(&config.Config{})
}
