package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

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
