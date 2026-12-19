package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func getJSON(ctx context.Context, url, apiKey string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {

		return &RateLimitedError{RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("usage probe %s: status %d", url, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type RateLimitedError struct {
	RetryAfter time.Duration
}

func (e *RateLimitedError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("rate limited (retry after %s)", e.RetryAfter)
	}
	return "rate limited"
}

func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func f64(v float64) *float64 { return &v }

type ZaiProbe struct{}

func (ZaiProbe) Vendor() string { return "zai" }

func (ZaiProbe) MatchesURL(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return false
	}
	if !hostMatch(strings.ToLower(u.Hostname()), "open.bigmodel.cn", "api.z.ai", "z.ai") {
		return false
	}

	p := strings.ToLower(u.Path)
	return strings.Contains(p, "/coding") || strings.Contains(p, "/api/anthropic")
}

func (ZaiProbe) Fetch(ctx context.Context, baseURL, apiKey string) (*UsageInfo, error) {
	base := strings.TrimRight(baseURL, "/")

	for _, suffix := range []string{"/api/coding/paas/v4", "/api/paas/v4", "/api/anthropic", "/v4"} {
		if strings.HasSuffix(base, suffix) {
			base = strings.TrimSuffix(base, suffix)
		}
	}
	var payload struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Limits []struct {
				Type         string `json:"type"`
				Unit         int    `json:"unit"`
				Number       int    `json:"number"`
				Percentage   int    `json:"percentage"`
				NextResetMs  int64  `json:"nextResetTime"`
				CurrentValue int64  `json:"currentValue"`
				Remaining    int64  `json:"remaining"`
			} `json:"limits"`
		} `json:"data"`
	}
	if err := getJSON(ctx, base+"/api/monitor/usage/quota/limit", apiKey, &payload); err != nil {
		return nil, err
	}

	type zaiEntry struct {
		resetMs  int64
		hasReset bool
		percent  float64
	}
	var fiveHour, weekly *zaiEntry
	var unclassified []zaiEntry
	var creditFallback []zaiEntry
	hasTokensLimit := false
	for _, l := range payload.Data.Limits {
		t := strings.ToUpper(strings.TrimSpace(l.Type))
		if t != "TOKENS_LIMIT" && t != "CREDIT_LIMIT" {
			continue
		}
		e := zaiEntry{percent: clampPercent(float64(l.Percentage)), resetMs: l.NextResetMs, hasReset: l.NextResetMs > 0}
		if t == "CREDIT_LIMIT" {
			creditFallback = append(creditFallback, e)
			continue
		}
		hasTokensLimit = true
		var slot **zaiEntry
		switch l.Unit {
		case 3:
			slot = &fiveHour
		case 6:
			slot = &weekly
		}
		if slot != nil && *slot == nil {
			*slot = &e
		} else {
			unclassified = append(unclassified, e)
		}
	}
	if !hasTokensLimit {
		unclassified = append(unclassified, creditFallback...)
	}
	sort.SliceStable(unclassified, func(i, j int) bool {
		if unclassified[i].hasReset != unclassified[j].hasReset {
			return !unclassified[i].hasReset
		}
		return unclassified[i].resetMs < unclassified[j].resetMs
	})
	for _, e := range unclassified {
		ee := e
		switch {
		case fiveHour == nil:
			fiveHour = &ee
		case weekly == nil:
			weekly = &ee
		}
	}
	info := &UsageInfo{Vendor: "zai", Source: "quota/limit"}
	if fiveHour != nil {
		w := UsageWindow{Label: "5h", UsedPercent: fiveHour.percent}
		if fiveHour.hasReset {
			w.ResetsAt = time.UnixMilli(fiveHour.resetMs)
		}
		info.Windows = append(info.Windows, w)
	}
	if weekly != nil {
		w := UsageWindow{Label: "weekly", UsedPercent: weekly.percent}
		if weekly.hasReset {
			w.ResetsAt = time.UnixMilli(weekly.resetMs)
		}
		info.Windows = append(info.Windows, w)
	}
	return info, nil
}

type DeepSeekProbe struct{}

func (DeepSeekProbe) Vendor() string { return "deepseek" }

func (DeepSeekProbe) MatchesURL(baseURL string) bool {
	return hostMatch(urlHostOf(baseURL), "api.deepseek.com")
}

func (DeepSeekProbe) Fetch(ctx context.Context, baseURL, apiKey string) (*UsageInfo, error) {
	base := strings.TrimRight(baseURL, "/")

	base = strings.TrimSuffix(base, "/v1")
	var payload struct {
		BalanceInfos []struct {
			Currency     string    `json:"currency"`
			TotalBalance flexFloat `json:"total_balance"`
		} `json:"balance_infos"`
	}
	if err := getJSON(ctx, base+"/user/balance", apiKey, &payload); err != nil {
		return nil, err
	}
	for _, b := range payload.BalanceInfos {
		if b.Currency == "USD" || len(payload.BalanceInfos) == 1 {
			return &UsageInfo{Vendor: "deepseek", Balance: f64(float64(b.TotalBalance)), Source: "user/balance"}, nil
		}
	}

	if len(payload.BalanceInfos) > 0 {
		return &UsageInfo{Vendor: "deepseek", Balance: f64(float64(payload.BalanceInfos[0].TotalBalance)), Source: "user/balance"}, nil
	}
	return &UsageInfo{Vendor: "deepseek", Source: "user/balance"}, nil
}

type MoonshotProbe struct{}

func (MoonshotProbe) Vendor() string { return "moonshot" }

func (MoonshotProbe) MatchesURL(baseURL string) bool {
	return hostMatch(urlHostOf(baseURL), "api.moonshot.cn", "api.moonshot.ai")
}

func (MoonshotProbe) Fetch(ctx context.Context, baseURL, apiKey string) (*UsageInfo, error) {
	base := strings.TrimRight(baseURL, "/")

	base = strings.TrimSuffix(base, "/v1")
	var payload struct {
		Data struct {
			AvailableBalance flexFloat `json:"available_balance"`
		} `json:"data"`
	}
	if err := getJSON(ctx, base+"/v1/users/me/balance", apiKey, &payload); err != nil {
		return nil, err
	}
	return &UsageInfo{Vendor: "moonshot", Balance: f64(float64(payload.Data.AvailableBalance)), Source: "users/me/balance"}, nil
}

var (
	defaultServiceOnce sync.Once
	defaultService     *Service
)

// DefaultService is the process-wide usage service. Sharing one instance is
// what makes the success cache and 429 Retry-After pacing work: a caller that
// builds a new service per refresh (the tui2 sidebar ticks every minute)
// would hit the vendor on every tick and ignore back off.
func DefaultService() *Service {
	defaultServiceOnce.Do(func() {
		s := NewService()
		s.Register(ZaiProbe{})
		s.Register(DeepSeekProbe{})
		s.Register(MoonshotProbe{})
		s.Register(KimiProbe{})
		s.Register(MinimaxProbe{})
		s.Register(AnthropicOAuthProbe{})
		s.Register(OpenrouterProbe{})
		s.Register(SiliconflowProbe{})
		s.Register(VolcengineProbe{})
		defaultService = s
	})
	return defaultService
}

func urlHostOf(baseURL string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func hostMatch(host string, known ...string) bool {
	for _, k := range known {
		if host == k || strings.HasSuffix(host, "."+k) {
			return true
		}
	}
	return false
}
