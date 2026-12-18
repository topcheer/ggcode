package usage

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func clearVolcengineEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"VOLC_ARK_AK", "VOLC_ARK_SK",
		"VOLC_ACCESS_KEY", "VOLC_SECRET_KEY",
		"VOLC_ACCESSKEY", "VOLC_SECRETKEY",
		"VOLC_ACCESS_KEY_ID", "VOLC_SECRET_ACCESS_KEY",
		"VOLCENGINE_ACCESSKEY", "VOLCENGINE_SECRETKEY",
		"VOLCENGINE_ACCESS_KEY", "VOLCENGINE_SECRET_KEY",
		"VOLCENGINE_ACCESS_KEY_ID", "VOLCENGINE_SECRET_ACCESS_KEY",
		"VOLCENGINE_ACCESS_KEY_SECRET",
		"ARK_ACCESS_KEY", "ARK_SECRET_KEY",
		"VOLC_AK", "VOLC_SK",
	} {
		t.Setenv(k, "")
	}
}

func TestVolcengineCredentialsPrefersExplicitAccessKey(t *testing.T) {
	clearVolcengineEnv(t)
	t.Setenv("VOLC_ARK_AK", "ark-ak")
	t.Setenv("VOLC_ARK_SK", "ark-sk")
	t.Setenv("VOLC_ACCESS_KEY", "billing-ak")
	t.Setenv("VOLC_SECRET_KEY", "billing-sk")

	ak, sk := volcengineCredentials()
	if ak != "billing-ak" || sk != "billing-sk" {
		t.Fatalf("credentials = %q/%q, want explicit billing Access Key pair", ak, sk)
	}
}

func TestVolcengineProbeFetchesBalance(t *testing.T) {
	clearVolcengineEnv(t)
	t.Setenv("VOLC_ACCESS_KEY", "test-ak")
	t.Setenv("VOLC_SECRET_KEY", "test-sk")

	oldBilling := volcengineBillingBaseURL
	defer func() { volcengineBillingBaseURL = oldBilling }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if got := r.URL.Query().Get("Action"); got != "QueryBalanceAcct" {
			t.Errorf("Action = %q", got)
		}
		if got := r.URL.Query().Get("Version"); got != "2022-01-01" {
			t.Errorf("Version = %q", got)
		}
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "HMAC-SHA256 Credential=test-ak/") ||
			!strings.Contains(auth, "SignedHeaders=host;x-content-sha256;x-date") ||
			!strings.Contains(auth, "Signature=") {
			t.Errorf("authorization = %q", auth)
		}
		if r.Header.Get("X-Date") == "" || r.Header.Get("X-Content-Sha256") == "" {
			t.Errorf("missing signing headers")
		}
		body, _ := io.ReadAll(r.Body)
		if strings.TrimSpace(string(body)) != "{}" {
			t.Errorf("body = %q, want {}", string(body))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ResponseMetadata":{"Action":"QueryBalanceAcct"},"Result":{"AccountID":123,"AvailableBalance":"77.01","CashBalance":"80.00","Currency":"CNY"}}`))
	}))
	defer srv.Close()
	volcengineBillingBaseURL = srv.URL + "/"

	info, err := (VolcengineProbe{}).Fetch(context.Background(), "https://ark.cn-beijing.volces.com/api/coding/v3", "ark-key")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if info.Vendor != "volcengine" {
		t.Fatalf("vendor = %q", info.Vendor)
	}
	if info.Balance == nil || *info.Balance != 77.01 {
		t.Fatalf("balance = %v, want 77.01", info.Balance)
	}
	if len(info.Windows) != 0 {
		t.Fatalf("windows = %+v, want none", info.Windows)
	}
	if info.Source != "query/balance" {
		t.Fatalf("source = %q", info.Source)
	}
}

func TestVolcengineProbeSurfacesAPIError(t *testing.T) {
	clearVolcengineEnv(t)
	t.Setenv("VOLC_ARK_AK", "ark-ak")
	t.Setenv("VOLC_ARK_SK", "ark-sk")

	oldBilling := volcengineBillingBaseURL
	defer func() { volcengineBillingBaseURL = oldBilling }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"InvalidAccessKey","Message":"bad key"}}}`))
	}))
	defer srv.Close()
	volcengineBillingBaseURL = srv.URL + "/"

	if _, err := (VolcengineProbe{}).Fetch(context.Background(), "", ""); err == nil {
		t.Fatal("expected API error")
	}
}

func TestVolcengineProbeReturnsEnvelopeError(t *testing.T) {
	clearVolcengineEnv(t)
	t.Setenv("VOLCENGINE_ACCESS_KEY_ID", "id")
	t.Setenv("VOLCENGINE_ACCESS_KEY_SECRET", "secret")

	oldBilling := volcengineBillingBaseURL
	defer func() { volcengineBillingBaseURL = oldBilling }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"AccessDenied","Message":"no permission"}}}`))
	}))
	defer srv.Close()
	volcengineBillingBaseURL = srv.URL + "/"

	_, err := (VolcengineProbe{}).Fetch(context.Background(), "", "")
	if err == nil {
		t.Fatal("expected envelope error")
	}
	if !strings.Contains(err.Error(), "AccessDenied") || !strings.Contains(err.Error(), "no permission") {
		t.Fatalf("error = %v", err)
	}
}

func TestVolcengineProbeRequiresAccessKeys(t *testing.T) {
	clearVolcengineEnv(t)
	if _, err := (VolcengineProbe{}).Fetch(context.Background(), "", ""); err == nil {
		t.Fatal("expected an error when no Access Key pair is configured")
	}
}
