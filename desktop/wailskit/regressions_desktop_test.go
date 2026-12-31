// desktop regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package wailskit

import (
	"os"
	"strings"
	"testing"
)

// ---- from zz_issue2399_test.go ----

func TestIssue2399DesktopPicksProbeByURL(t *testing.T) {
	b, _ := os.ReadFile("usage.go")
	src := string(b)
	if !strings.Contains(src, "usageService.Resolve(ep.baseURL)") {
		t.Fatal("desktop /usage must Resolve the probe from the endpoint URL")
	}
	if strings.Contains(src, "Get(ctx, cfg.Vendor,") {
		t.Fatal("desktop /usage must never Get by config vendor name")
	}
	if !strings.Contains(src, "15*time.Second") {
		t.Fatal("#2400: outer budget must be 15s (TUI baseline), not the 5s clamp")
	}
	if strings.Contains(src, "FormatUsageForIM") {
		t.Fatal("#2400: never-wired FormatUsageForIM must be deleted")
	}
}

// ---- from zz_issue4727_test.go ----

func TestDesktopResolveRateMirrorsTUIChain(t *testing.T) {

	if r := desktopResolveRate("openai", "https://api.example.com/cn-coding-openi/v1", "gpt-x"); r.Type != "subscription" || r.Plan != "Coding Plan" {
		t.Fatalf("coding-plan endpoint: got type=%q plan=%q, want subscription/Coding Plan", r.Type, r.Plan)
	}

	if r := desktopResolveRate("kimi", "https://api.moonshot.cn/v1", "kimi-k2"); r.Type != "subscription" || r.Plan == "" {
		t.Fatalf("subscription vendor: got type=%q plan=%q, want subscription with non-empty plan", r.Type, r.Plan)
	}

	if r := desktopResolveRate("unknown-vendor", "https://example.com/v1", "mystery-model"); r.Type != "" {
		t.Fatalf("unknown vendor: got type=%q, want empty (metered/unknown)", r.Type)
	}

	if r := desktopResolveRate("github-copilot", "https://api.example.com/v1", "gpt-5-codex"); r.Type == "" {
		t.Fatalf("pricing-table vendor github-copilot should resolve non-empty, got %+v", r)
	}
}

func TestUsagePayloadCarriesPlanKeys(t *testing.T) {
	b := &ChatBridge{}
	p := b.currentUsagePayload()
	if _, ok := p["pricingType"]; !ok {
		t.Fatal("payload missing pricingType key")
	}
	if _, ok := p["planLabel"]; !ok {
		t.Fatal("payload missing planLabel key")
	}
}
