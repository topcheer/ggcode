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
	registerUsageProbe(t, probe)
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

// registerUsageProbe registers p on the shared default service and drops the
// vendor's cached result on both sides of the test. The service caches an
// answer for 3 min (45 s for a failure), so under -count=N the second run's
// fresh probe was never called: the first run's cache answered first and the
// call counters read 0. Invalidate is the live API for that; the cleanup
// keeps this test's entries from leaking into the next one.
func registerUsageProbe(t *testing.T, p usage.Probe) {
	t.Helper()
	svc := usage.DefaultService()
	svc.Register(p)
	svc.Invalidate(p.Vendor())
	t.Cleanup(func() { svc.Invalidate(p.Vendor()) })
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
	registerUsageProbe(t, probe)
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

// usageCfgProbe stands for the configured (global default) vendor - the one the
// agent actually runs on when a restored session's own selection cannot resolve.
type usageCfgProbe struct {
	calls atomic.Int32
	fail  atomic.Bool
}

func (p *usageCfgProbe) Vendor() string { return "usage-cfg-test" }

func (p *usageCfgProbe) MatchesURL(baseURL string) bool {
	return baseURL == "https://usage-cfg.invalid/v4"
}

func (p *usageCfgProbe) Fetch(ctx context.Context, baseURL, apiKey string) (*usage.UsageInfo, error) {
	p.calls.Add(1)
	if p.fail.Load() {
		return nil, errors.New("boom")
	}
	balance := 1.5
	return &usage.UsageInfo{Vendor: p.Vendor(), Source: "test", Balance: &balance}, nil
}

// A restored session can name a selection the config no longer resolves - a
// vendor renamed or removed, an endpoint dropped, its key cleared. The agent
// then stays on the configured selection (applySessionProvider), so the usage
// row must describe that selection too instead of vanishing with the section;
// the retry hook must re-probe that same vendor.
func TestOpenTUIUsageInfosFallBackToTheConfiguredSelectionWhenTheSessionCannotResolve(t *testing.T) {
	probe := &usageCfgProbe{}
	registerUsageProbe(t, probe)
	registerUsageProbe(t, &usageSessionProbe{})
	cfg := usageRetryTestConfig()
	cfg.Vendor, cfg.Endpoint = "usage-cfg-test", "e"
	cfg.Vendors["usage-cfg-test"] = config.VendorConfig{
		Endpoints: map[string]config.EndpointConfig{
			"e": {BaseURL: "https://usage-cfg.invalid/v4", APIKey: "k", SelectedModel: "m", Models: []string{"m"}},
		},
	}
	cfg.Vendors["usage-session-test"] = config.VendorConfig{
		Endpoints: map[string]config.EndpointConfig{
			"e": {BaseURL: "https://usage-session.invalid/v4", APIKey: "k", SelectedModel: "m", Models: []string{"m"}},
		},
	}
	cfg.Vendors["usage-nokey-test"] = config.VendorConfig{
		Endpoints: map[string]config.EndpointConfig{
			"e": {BaseURL: "https://usage-nokey.invalid/v4", SelectedModel: "m", Models: []string{"m"}},
		},
	}

	// The row shows the configured vendor's result - a failure included, not a
	// blank section - and the retry hook re-probes that vendor.
	ghost := usageSelectionFor(cfg, &session.Session{Vendor: "ghost-vendor", Endpoint: "e", Model: "m"})
	probe.fail.Store(true)
	infos := openTUIUsageInfos(cfg, ghost)
	if len(infos) != 1 || infos[0].Vendor != "usage-cfg-test" || infos[0].Error != "boom" || probe.calls.Load() != 1 {
		t.Fatalf("unresolvable session: infos=%+v calls=%d, want the configured vendor's probe result", infos, probe.calls.Load())
	}
	if infos = openTUIUsageInfos(cfg, ghost); probe.calls.Load() != 1 {
		t.Fatalf("the failure must be cached for the next tick: calls=%d", probe.calls.Load())
	}
	probe.fail.Store(false)
	openTUIUsageRetry(cfg, ghost)
	if infos = openTUIUsageInfos(cfg, ghost); len(infos) != 1 || infos[0].Balance != "1.50" || probe.calls.Load() != 2 {
		t.Fatalf("after openTUIUsageRetry: infos=%+v calls=%d, want the configured vendor re-probed", infos, probe.calls.Load())
	}

	cases := []struct {
		name string
		ses  *session.Session
		want string
	}{
		{"vendor removed from the config", &session.Session{Vendor: "ghost-vendor", Endpoint: "e", Model: "m"}, "usage-cfg-test"},
		{"endpoint removed from the vendor", &session.Session{Vendor: "usage-session-test", Endpoint: "gone", Model: "m"}, "usage-cfg-test"},
		{"vendor without a key", &session.Session{Vendor: "usage-nokey-test", Endpoint: "e", Model: "m"}, "usage-cfg-test"},
		{"session selection resolves", &session.Session{Vendor: "usage-session-test", Endpoint: "e", Model: "m"}, "usage-session-test"},
	}
	for _, c := range cases {
		if infos := openTUIUsageInfos(cfg, usageSelectionFor(cfg, c.ses)); len(infos) != 1 || infos[0].Vendor != c.want {
			t.Errorf("%s: infos = %+v, want one entry for %q", c.name, infos, c.want)
		}
	}
}
