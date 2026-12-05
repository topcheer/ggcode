//go:build integration

package a2a

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"github.com/topcheer/ggcode/internal/auth"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	meshAPIKey1 = "mesh-api-key-001"
	meshAPIKey5 = "mesh-api-key-005"
)

type certKeyPair struct {
	Cert *x509.Certificate
	Key  *rsa.PrivateKey
}

func generateTestCA(t *testing.T) certKeyPair {
	t.Helper()
	return generateTestCertInternal(t, nil, nil, "Test CA", true)
}

func generateTestChild(t *testing.T, ca certKeyPair, name string) certKeyPair {
	t.Helper()
	return generateTestCertInternal(t, ca.Cert, ca.Key, name, false)
}

func generateTestCertInternal(t *testing.T, parent *x509.Certificate, parentKey *rsa.PrivateKey, name string, isCA bool) certKeyPair {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	serialNumber, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	template := &x509.Certificate{
		SerialNumber: serialNumber,
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now(),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		DNSNames:     []string{"localhost"},
	}
	if isCA {
		template.IsCA = true
		template.BasicConstraintsValid = true
		template.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	}

	signCert := template
	signKey := key
	if parent != nil {
		signCert = parent
		signKey = parentKey
	}

	certDER, err := x509.CreateCertificate(rand.Reader, template, signCert, &key.PublicKey, signKey)
	if err != nil {
		t.Fatalf("create cert %s: %v", name, err)
	}
	cert, err := x509.ParseCertificate(certDER)
	if err != nil {
		t.Fatal(err)
	}
	return certKeyPair{Cert: cert, Key: key}
}

func encodeCertPEM(cert *x509.Certificate, key *rsa.PrivateKey) (certPEM, keyPEM []byte) {
	var certBuf, keyBuf bytes.Buffer
	pem.Encode(&certBuf, &pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	pem.Encode(&keyBuf, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return certBuf.Bytes(), keyBuf.Bytes()
}

func pemEncode(blockType string, data []byte) []byte {
	var buf bytes.Buffer
	pem.Encode(&buf, &pem.Block{Type: blockType, Bytes: data})
	return buf.Bytes()
}

func loadCert(t *testing.T, certFile, keyFile string) tls.Certificate {
	t.Helper()
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatalf("load cert: %v", err)
	}
	return cert
}

func loadCAPool(t *testing.T, caFile string) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	data, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	pool.AppendCertsFromPEM(data)
	return pool
}

func createTestJWT(t *testing.T, clientID, issuer string, expiresIn time.Duration) string {
	t.Helper()
	header := base64url([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload := base64url([]byte(fmt.Sprintf(
		`{"sub":"test-user","iss":"%s","aud":"%s","exp":%d,"iat":%d}`,
		issuer, clientID, time.Now().Add(expiresIn).Unix(), time.Now().Unix(),
	)))
	signingInput := header + "." + payload
	mac := hmacSHA256([]byte(clientID), []byte(signingInput))
	return signingInput + "." + base64url(mac)
}

func base64url(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}

func hmacSHA256(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}

func doAuthenticatedRequest(t *testing.T, ctx context.Context, baseURL, method, apiKey, bearerToken string) *http.Response {
	t.Helper()
	body := `{"jsonrpc":"2.0","method":"tasks/get","id":1,"params":{"id":"test"}}`
	req, err := http.NewRequestWithContext(ctx, "POST", baseURL, bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	switch method {
	case "apiKey":
		req.Header.Set("X-API-Key", apiKey)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func doMTLSRequest(t *testing.T, ctx context.Context, baseURL, certDir string) *http.Response {
	t.Helper()
	cert := loadCert(t, filepath.Join(certDir, "client.pem"), filepath.Join(certDir, "client.key"))
	caPool := loadCAPool(t, filepath.Join(certDir, "ca.pem"))
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				Certificates: []tls.Certificate{cert},
				RootCAs:      caPool,
			},
		},
	}
	body := `{"jsonrpc":"2.0","method":"tasks/get","id":1,"params":{"id":"test"}}`
	req, err := http.NewRequestWithContext(ctx, "POST", baseURL, bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}
