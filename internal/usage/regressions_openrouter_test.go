// openrouter regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package usage

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// ---- from zz_2150_adapters2_test.go ----

func TestKimiProbeWindows(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		if r.URL.Path != "/coding/v1/usages" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.Write([]byte(`{"usage":{"limit":"100","used":"7","remaining":"93","resetTime":"2026-09-22T12:53:21Z"},"limits":[{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":"100","used":"1","remaining":"99","resetTime":"2026-09-18T13:53:21Z"}}],"usages":{"limit_5h":{"used_ratio":0.005,"reset_time":"2026-09-18T13:53:19Z"},"limit_7d":{"used_ratio":0.067,"reset_time":"2026-09-22T12:53:20Z"}}}`))
	}))
	defer srv.Close()
	info, err := KimiProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Windows) != 2 {
		t.Fatalf("windows = %+v", info.Windows)
	}
	if info.Windows[0].Label != "5h" || info.Windows[0].UsedPercent != 1 {
		t.Fatalf("5h window (sub2api: (limit-remaining)/limit) = %+v", info.Windows[0])
	}
	if info.Windows[1].Label != "weekly" || info.Windows[1].UsedPercent != 7 {
		t.Fatalf("weekly window = %+v", info.Windows[1])
	}
}

func TestMinimaxProbeRemainToUsed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"model_remains":[{"model_name":"video","current_interval_remaining_percent":10},{"model_name":"general","current_interval_remaining_percent":25,"end_time":1789831644997,"current_weekly_status":1,"current_weekly_remaining_percent":80,"weekly_end_time":1789738694871}]}`))
	}))
	defer srv.Close()
	info, err := MinimaxProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Windows) != 2 || info.Windows[0].UsedPercent != 75 || info.Windows[1].UsedPercent != 20 {
		t.Fatalf("remain->used conversion wrong: %+v", info.Windows)
	}
}

func TestAnthropicOAuthBetaHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("anthropic-beta") != "oauth-2025-04-20" {
			t.Errorf("missing beta header")
		}
		w.Write([]byte(`{"five_hour":{"utilization":0.96,"resets_at":"2026-09-15T08:00:00Z"},"seven_day":{"utilization":0.41}}`))
	}))
	defer srv.Close()
	info, err := AnthropicOAuthProbe{}.Fetch(context.Background(), srv.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Windows) != 2 || info.Windows[0].UsedPercent != 96 || info.Windows[1].UsedPercent != 41 {
		t.Fatalf("utilization->percent: %+v", info.Windows)
	}
}

func TestOpenrouterCreditsPrimary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/credits" {
			w.Write([]byte(`{"data":{"total_credits":50,"total_usage":12.5}}`))
			return
		}
		t.Errorf("unexpected path %s", r.URL.Path)
	}))
	defer srv.Close()
	info, err := OpenrouterProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if info.Balance == nil || *info.Balance != 37.5 {
		t.Fatalf("balance = %v", info.Balance)
	}
}

func TestOpenrouterDegradesToKeyLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/credits" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/v1/limit" {
			w.Write([]byte(`{"data":{"usage_limit":10,"usage":7}}`))
			return
		}
		t.Errorf("unexpected path %s", r.URL.Path)
	}))
	defer srv.Close()
	info, err := OpenrouterProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if info.Balance != nil || len(info.Windows) != 1 || info.Windows[0].UsedPercent != 70 {
		t.Fatalf("degraded shape wrong: %+v", info)
	}
}

func TestSiliconflowBalance(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":{"balance":66.6}}`))
	}))
	defer srv.Close()
	info, err := SiliconflowProbe{}.Fetch(context.Background(), srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	if info.Balance == nil || *info.Balance != 66.6 {
		t.Fatalf("balance = %v", info.Balance)
	}
}

// ---- from zz_2366_part3_test.go ----

func TestOpenrouterCredits429DoesNotDegrade(t *testing.T) {
	var creditsCalled, limitCalled int
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/credits", func(w http.ResponseWriter, r *http.Request) {
		creditsCalled++
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	mux.HandleFunc("/api/v1/limit", func(w http.ResponseWriter, r *http.Request) {
		limitCalled++
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"data":{"usage_limit":100,"usage":10}}`))
	})
	srv := &http.Server{Addr: "127.0.0.1:0", Handler: mux}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go srv.Serve(ln)

	probe := OpenrouterProbe{}
	_, err = probe.Fetch(context.Background(), "http://"+ln.Addr().String(), "k")
	if creditsCalled != 1 {
		t.Fatalf("credits called %d times, want 1", creditsCalled)
	}
	if limitCalled != 0 {
		t.Fatalf("limit endpoint must not be hit after a 429 on credits, hit %d times", limitCalled)
	}
	var rl *RateLimitedError
	if !errors.As(err, &rl) {
		t.Fatalf("want RateLimitedError, got %T %v", err, err)
	}
	if rl.RetryAfter != 120*time.Second {
		t.Fatalf("RetryAfter = %v, want 120s", rl.RetryAfter)
	}
}

func TestOpenrouterNon429StillDegrades(t *testing.T) {
	var limitCalled int
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/credits", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/api/v1/limit", func(w http.ResponseWriter, r *http.Request) {
		limitCalled++
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"data":{"usage_limit":100,"usage":10}}`))
	})
	srv := &http.Server{Handler: mux}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go srv.Serve(ln)

	probe := OpenrouterProbe{}
	info, err := probe.Fetch(context.Background(), "http://"+ln.Addr().String(), "k")
	if err != nil {
		t.Fatalf("degrade to limit should succeed, got %v", err)
	}
	if limitCalled != 1 {
		t.Fatalf("limit called %d times, want 1", limitCalled)
	}
	if info == nil || info.Source != "key-limit" || len(info.Windows) != 1 {
		t.Fatalf("want key-limit info with one window, got %+v", info)
	}
}
