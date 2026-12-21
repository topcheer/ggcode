package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/session"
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

	infos := openTUIUsageInfos(cfg, usageSelectionFor(cfg, nil))
	if len(infos) != 1 || infos[0].Error != "boom" || probe.calls.Load() != 1 {
		t.Fatalf("first probe: infos=%+v calls=%d", infos, probe.calls.Load())
	}
	if infos = openTUIUsageInfos(cfg, usageSelectionFor(cfg, nil)); infos[0].Error != "boom" || probe.calls.Load() != 1 {
		t.Fatalf("the shared service must cache the failure for the next tick: infos=%+v calls=%d", infos, probe.calls.Load())
	}

	openTUIUsageRetry(cfg, usageSelectionFor(cfg, nil))
	if infos = openTUIUsageInfos(cfg, usageSelectionFor(cfg, nil)); probe.calls.Load() != 2 {
		t.Fatalf("after openTUIUsageRetry the provider must re-probe: calls=%d infos=%+v", probe.calls.Load(), infos)
	}

	// Back off requested: the retry hook must not reopen the hammer window.
	probe.ratel.Store(true)
	openTUIUsageRetry(cfg, usageSelectionFor(cfg, nil))
	if infos = openTUIUsageInfos(cfg, usageSelectionFor(cfg, nil)); probe.calls.Load() != 3 || infos[0].Error == "" {
		t.Fatalf("rate limit not surfaced: calls=%d infos=%+v", probe.calls.Load(), infos)
	}
	openTUIUsageRetry(cfg, usageSelectionFor(cfg, nil))
	if infos = openTUIUsageInfos(cfg, usageSelectionFor(cfg, nil)); probe.calls.Load() != 3 {
		t.Fatalf("RetryNow must keep the 429 back off: calls=%d infos=%+v", probe.calls.Load(), infos)
	}

	// Unknown selection: nothing to resolve, nothing to drop.
	openTUIUsageRetry(nil, usageSelection{})
	openTUIUsageRetry(&config.Config{}, usageSelection{})
}

// usageSessionProbe stands for the restored session's vendor; a vendor of its
// own keeps the shared service's cache from coupling this test to the one above.
type usageSessionProbe struct{ calls atomic.Int32 }

func (p *usageSessionProbe) Vendor() string { return "usage-session-test" }

func (p *usageSessionProbe) MatchesURL(baseURL string) bool {
	return baseURL == "https://usage-session.invalid/v4"
}

func (p *usageSessionProbe) Fetch(ctx context.Context, baseURL, apiKey string) (*usage.UsageInfo, error) {
	p.calls.Add(1)
	balance := 7.5
	return &usage.UsageInfo{Vendor: p.Vendor(), Source: "test", Balance: &balance}, nil
}

// A restored session carries its own vendor/endpoint/model; applySessionProvider
// binds those to the agent only, so the usage probe must read the session's
// selection (falling back to the config field by field), or the sidebar shows
// the global default vendor's quota beside a session talking to another one.
func TestOpenTUIUsageInfosProbeTheSessionProviderNotTheConfigDefault(t *testing.T) {
	probe := &usageSessionProbe{}
	usage.DefaultService().Register(probe)
	cfg := usageRetryTestConfig()
	cfg.Vendors["usage-session-test"] = config.VendorConfig{
		Endpoints: map[string]config.EndpointConfig{
			"e": {BaseURL: "https://usage-session.invalid/v4", APIKey: "k", SelectedModel: "m", Models: []string{"m"}},
		},
	}
	cfg.Vendor, cfg.Endpoint = "zai", "default" // the global default moved on
	cfg.Vendors["zai"] = config.VendorConfig{
		Endpoints: map[string]config.EndpointConfig{
			"default": {BaseURL: "https://zai.invalid/v4", APIKey: "k", SelectedModel: "m", Models: []string{"m"}},
		},
	}

	ses := &session.Session{Vendor: "usage-session-test", Endpoint: "e", Model: "m"}
	if got := usageSelectionFor(cfg, ses); got != (usageSelection{Vendor: "usage-session-test", Endpoint: "e", Model: "m"}) {
		t.Fatalf("usageSelectionFor(session) = %+v, want the session's selection", got)
	}
	if got := usageSelectionFor(cfg, &session.Session{Model: "m2"}); got != (usageSelection{Vendor: "zai", Endpoint: "default", Model: "m2"}) {
		t.Fatalf("usageSelectionFor(partial session) = %+v, want field-wise fallback", got)
	}
	if got := usageSelectionFor(cfg, nil); got != (usageSelection{Vendor: "zai", Endpoint: "default", Model: "m"}) {
		t.Fatalf("usageSelectionFor(nil session) = %+v, want the config selection", got)
	}

	// With the session's selection the probe hits the session vendor's base
	// URL; the config default (zai, no probe) would have returned nothing.
	infos := openTUIUsageInfos(cfg, usageSelectionFor(cfg, ses))
	if len(infos) != 1 || infos[0].Vendor != "usage-session-test" || infos[0].Balance != "7.50" {
		t.Fatalf("infos = %+v, want the session vendor's probe result", infos)
	}
	if probe.calls.Load() != 1 {
		t.Fatalf("probe calls = %d, want exactly one for the session vendor", probe.calls.Load())
	}
	// Without a session the config default is what gets resolved (no probe
	// registered for zai, so nothing comes back and the session vendor is not
	// touched).
	if infos := openTUIUsageInfos(cfg, usageSelectionFor(cfg, nil)); len(infos) != 0 {
		t.Fatalf("config default without a probe must yield no infos, got %+v", infos)
	}
	if probe.calls.Load() != 1 {
		t.Fatalf("the session vendor must not be probed for the config default: calls=%d", probe.calls.Load())
	}
}
