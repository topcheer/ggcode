// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ---- from zz_coverage_a2a_oauth_test.go ----

func genTestCert(t *testing.T, dir string) (certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ggcode-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	certPath = filepath.Join(dir, "cert.pem")
	keyPath = filepath.Join(dir, "key.pem")
	_ = os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	_ = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)
	return certPath, keyPath
}

func TestBuildTLSConfigSuccess(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := genTestCert(t, dir)
	cfg, err := (&MTLSConfig{CertFile: certPath, KeyFile: keyPath, CAFile: certPath}).BuildTLSConfig()
	if err != nil {
		t.Fatalf("BuildTLSConfig failed: %v", err)
	}
	if cfg.ClientAuth != tls.RequireAndVerifyClientCert || cfg.MinVersion < tls.VersionTLS12 {
		t.Fatalf("unexpected tls config: %+v", cfg)
	}
}

func TestBuildTLSConfigErrors(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := genTestCert(t, dir)

	if _, err := (&MTLSConfig{CertFile: filepath.Join(dir, "missing.pem"), KeyFile: keyPath}).BuildTLSConfig(); err == nil {
		t.Fatal("expected error for missing cert file")
	}
	badCA := filepath.Join(dir, "bad-ca.pem")
	_ = os.WriteFile(badCA, []byte("not a cert"), 0o600)
	if _, err := (&MTLSConfig{CertFile: certPath, KeyFile: keyPath, CAFile: badCA}).BuildTLSConfig(); err == nil {
		t.Fatal("expected error for non-PEM CA file")
	}
}

func TestWithValidIssuers(t *testing.T) {
	tv := &TokenValidator{}
	WithValidIssuers([]string{"https://extra", ""})(tv)
	if len(tv.validIssuers) != 2 || tv.validIssuers[0] != "https://extra" {
		t.Fatalf("option did not apply: %+v", tv.validIssuers)
	}
}

// ---- from zz_issue560_test.go ----

func noRedirectClient560() *http.Client {
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Timeout: 5 * time.Second,
	}
}

func TestIssue560OAuthCodeSingleConsumption(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	flow, err := StartClaudeOAuthFlow(ctx)
	if err != nil {
		t.Skipf("cannot bind local OAuth listener in this environment: %v", err)
	}
	defer flow.Close()

	client := noRedirectClient560()
	callbackURL := fmt.Sprintf("http://127.0.0.1:%d%s?%s", flow.Port, claudeOAuthCallbackPath,
		url.Values{"code": {"first-code"}, "state": {flow.State}}.Encode())

	type waitResult struct {
		code string
		err  error
	}

	doneA := make(chan waitResult, 1)
	go func() {
		code, _, werr := WaitForClaudeAuthCode(ctx, flow)
		doneA <- waitResult{code, werr}
	}()

	resp, err := client.Get(callbackURL)
	if err != nil {
		t.Fatalf("first callback request failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("first callback: expected 302, got %d", resp.StatusCode)
	}

	select {
	case r := <-doneA:
		if r.err != nil {
			t.Fatalf("first delivery returned error: %v", r.err)
		}
		if r.code != "first-code" {
			t.Fatalf("first delivery: expected "+"first-code, got %q", r.code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first callback was not delivered to waiter within 5s")
	}

	time.Sleep(200 * time.Millisecond)

	ctxB, cancelB := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancelB()
	doneB := make(chan waitResult, 1)
	go func() {
		code, _, werr := WaitForClaudeAuthCode(ctxB, flow)
		doneB <- waitResult{code, werr}
	}()

	if resp2, err2 := client.Get(callbackURL); err2 == nil {
		resp2.Body.Close()
	}

	select {
	case r := <-doneB:
		if r.err == nil {
			t.Fatalf("second code delivered to waiter B — replay leak still present (code=%q)", r.code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("waiter B neither received a code nor timed out — unexpected hang")
	}
}

func TestIssue560ReplayedCallbackGetsGone(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	flow, err := StartClaudeOAuthFlow(ctx)
	if err != nil {
		t.Skipf("cannot bind local OAuth listener in this environment: %v", err)
	}
	defer flow.Close()

	client := noRedirectClient560()
	callbackURL := fmt.Sprintf("http://127.0.0.1:%d%s?%s", flow.Port, claudeOAuthCallbackPath,
		url.Values{"code": {"code-x"}, "state": {flow.State}}.Encode())

	resp, err := client.Get(callbackURL)
	if err != nil {
		t.Fatalf("first callback request failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("first callback: expected 302, got %d", resp.StatusCode)
	}

	select {
	case <-flow.callbackCh:
	case <-time.After(2 * time.Second):
		t.Fatal("first result not delivered")
	}

	resp2, err2 := client.Get(callbackURL)
	if err2 != nil {
		return
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusGone {
		t.Fatalf("replayed callback: expected 410 Gone or connection refused, got %d", resp2.StatusCode)
	}
}
