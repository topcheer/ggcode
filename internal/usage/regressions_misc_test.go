// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package usage

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---- from zz_2150_probe_test.go ----

func TestZaiProbeQuotaWindow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/monitor/usage/quota/limit" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Write([]byte(`{"code":200,"msg":"ok","data":{"limits":[{"type":"TIME_LIMIT","unit":5,"number":1,"usage":4000,"currentValue":500,"remaining":3500,"percentage":25,"nextResetTime":1789831644997},{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":60,"nextResetTime":1789738694871}]},"success":true}`))
	}))
	defer srv.Close()
	info, err := ZaiProbe{}.Fetch(context.Background(), srv.URL+"/api/paas/v4", "k")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Windows) != 1 || info.Windows[0].Label != "5h" || info.Windows[0].UsedPercent != 60 {
		t.Fatalf("only the TOKENS_LIMIT(unit=3) entry may show as 5h; TIME_LIMIT is a different meter: %+v", info.Windows)
	}
}

func TestDeepSeekBalancePrefersUSD(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"balance_infos":[{"currency":"CNY","total_balance":88.5},{"currency":"USD","total_balance":12.34}]}`))
	}))
	defer srv.Close()
	info, err := DeepSeekProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if info.Balance == nil || *info.Balance != 12.34 {
		t.Fatalf("balance = %v", info.Balance)
	}
}

func TestMoonshotNestedBalance(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":{"available_balance":42.0}}`))
	}))
	defer srv.Close()
	info, err := MoonshotProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if info.Balance == nil || *info.Balance != 42.0 {
		t.Fatalf("balance = %v", info.Balance)
	}
}

func TestServiceCacheAndSingleflight(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Write([]byte(`{"data":{"available_balance":1}}`))
	}))
	defer srv.Close()
	s := NewService()
	s.Register(moonshotAt(srv.URL))
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = s.Get(ctx, "moonshot", "", "k") }()
	}
	wg.Wait()
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("singleflight violated: %d hits", hits)
	}

	if _, err := s.Get(ctx, "moonshot", "", "k"); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("TTL cache violated: %d hits", hits)
	}

	s.Invalidate("moonshot")
	_, _ = s.Get(ctx, "moonshot", "", "k")
	if atomic.LoadInt32(&hits) != 2 {
		t.Fatalf("invalidate violated: %d hits", hits)
	}
}

func TestServiceUnsupportedVendor(t *testing.T) {
	s := NewService()
	if _, err := s.Get(context.Background(), "nope", "", ""); err != ErrUnsupported {
		t.Fatalf("want ErrUnsupported, got %v", err)
	}
}

type moonshotAtP struct{ url string }

func (p moonshotAtP) Vendor() string { return "moonshot" }
func (p moonshotAtP) Fetch(ctx context.Context, _, apiKey string) (*UsageInfo, error) {
	return MoonshotProbe{}.Fetch(ctx, p.url, apiKey)
}
func moonshotAt(url string) Probe { return moonshotAtP{url: url} }

var _ = time.Second

// ---- from zz_issue2807_test.go ----

func issue2807BalanceServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/balance" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	}))
}

func TestIssue2807MultiCurrencyNoUSDFallsBackToFirst(t *testing.T) {
	srv := issue2807BalanceServer(t, `{"balance_infos":[{"currency":"CNY","total_balance":42.5},{"currency":"EUR","total_balance":7}]}`)
	defer srv.Close()
	info, err := DeepSeekProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if info.Balance == nil || float64(*info.Balance) != 42.5 {
		t.Errorf("multi-currency no-USD must fall back to first entry (CNY 42.5), got %+v (#2807 recurrence)", info.Balance)
	}
}

func TestIssue2807USDStillPreferred(t *testing.T) {
	srv := issue2807BalanceServer(t, `{"balance_infos":[{"currency":"CNY","total_balance":88.5},{"currency":"USD","total_balance":12.34}]}`)
	defer srv.Close()
	info, err := DeepSeekProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if info.Balance == nil || float64(*info.Balance) != 12.34 {
		t.Errorf("USD must be preferred, got %+v", info.Balance)
	}
}

func TestIssue2807SingleEntryAndEmpty(t *testing.T) {
	srv := issue2807BalanceServer(t, `{"balance_infos":[{"currency":"CNY","total_balance":3.25}]}`)
	defer srv.Close()
	info, err := DeepSeekProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil || info.Balance == nil || float64(*info.Balance) != 3.25 {
		t.Fatalf("single-entry must return its balance, got %+v err=%v", info.Balance, err)
	}

	srv2 := issue2807BalanceServer(t, `{"balance_infos":[]}`)
	defer srv2.Close()
	info2, err := DeepSeekProbe{}.Fetch(context.Background(), srv2.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if info2.Balance != nil {
		t.Errorf("empty table must keep Balance=nil, got %+v", info2.Balance)
	}
}

// ---- from zz_issue4141_test.go ----

func TestIssue4141_ExhaustedWindowsStillShown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"model_remains":[{"model_name":"general","current_interval_remaining_percent":0,"end_time":1789831644997,"current_weekly_status":1,"current_weekly_remaining_percent":0,"weekly_end_time":1789738694871}]}`))
	}))
	defer srv.Close()
	info, err := MinimaxProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Windows) != 2 {
		t.Fatalf("exhausted windows dropped: %+v", info.Windows)
	}
	for i, want := range []float64{100, 100} {
		if info.Windows[i].UsedPercent != want {
			t.Fatalf("window[%d] used = %v, want %v (100%% used on exhaustion)", i, info.Windows[i].UsedPercent, want)
		}
	}
	if info.Windows[0].ResetsAt.IsZero() || info.Windows[1].ResetsAt.IsZero() {
		t.Fatalf("reset timestamps lost: %+v", info.Windows)
	}
}

func TestIssue4141_AbsentWindowsStillHidden(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"model_remains":[{"model_name":"general"}]}`))
	}))
	defer srv.Close()
	info, err := MinimaxProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Windows) != 0 {
		t.Fatalf("absent windows fabricated: %+v", info.Windows)
	}
}

// ---- from zz_resolve_test.go ----

func TestResolveByURL(t *testing.T) {
	svc := DefaultService()
	cases := map[string]string{
		"https://open.bigmodel.cn/api/coding/paas/v4":     "zai",
		"https://open.bigmodel.cn/api/anthropic":          "zai",
		"https://open.bigmodel.cn/api/paas/v4":            "",
		"https://api.deepseek.com":                        "deepseek",
		"https://api.moonshot.cn/v1":                      "moonshot",
		"https://api.moonshot.ai/v1":                      "moonshot",
		"https://openrouter.ai/api/v1":                    "openrouter",
		"https://api.anthropic.com":                       "anthropic-oauth",
		"https://api.siliconflow.cn/v1":                   "siliconflow",
		"https://api.minimax.io/v1":                       "minimax",
		"https://ark.cn-beijing.volces.com/api/coding/v3": "volcengine",
		"https://ark.cn-beijing.volces.com/api/coding":    "volcengine",
		"https://gw.unknown.example/v1":                   "",
		"":                                                "",
	}
	for url, want := range cases {
		if got := svc.Resolve(url); got != want {
			t.Errorf("Resolve(%q) = %q, want %q", url, got, want)
		}
	}
}
