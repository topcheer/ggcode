package a2a

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func b64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func signCard(t *testing.T, card map[string]interface{}, kid, alg string, key interface{}, jwkMap map[string]string, jku string) []byte {
	t.Helper()
	raw, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "signatures")
	stripped, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := jcsCanonicalize(stripped)
	if err != nil {
		t.Fatal(err)
	}
	prot := map[string]interface{}{"alg": alg, "kid": kid}
	if jwkMap != nil {
		prot["jwk"] = jwkMap
	}
	if jku != "" {
		prot["jku"] = jku
	}
	protJSON, err := json.Marshal(prot)
	if err != nil {
		t.Fatal(err)
	}
	protB64 := b64u(protJSON)
	signingInput := []byte(protB64 + "." + b64u(payload))
	digest := sha256.Sum256(signingInput)

	var sig []byte
	if alg == "HS256" {
		sig = []byte("garbage-signature-bytes")
	} else {
		switch k := key.(type) {
		case *ecdsa.PrivateKey:
			r, s, err := ecdsa.Sign(rand.Reader, k, digest[:])
			if err != nil {
				t.Fatal(err)
			}
			sig = make([]byte, 64)
			r.FillBytes(sig[:32])
			s.FillBytes(sig[32:])
		case ed25519.PrivateKey:
			sig = ed25519.Sign(k, signingInput)
		case *rsa.PrivateKey:
			sig, err = rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, digest[:])
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("unsupported test key type %T", key)
		}
	}

	var cm map[string]interface{}
	if err := json.Unmarshal(raw, &cm); err != nil {
		t.Fatal(err)
	}
	cm["signatures"] = []map[string]interface{}{{
		"protected": protB64,
		"signature": b64u(sig),
	}}
	out, err := json.Marshal(cm)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func p256JWK(k *ecdsa.PrivateKey, kid string) map[string]string {
	return map[string]string{
		"kty": "EC", "crv": "P-256", "kid": kid,
		"x": b64u(k.PublicKey.X.Bytes()), "y": b64u(k.PublicKey.Y.Bytes()),
	}
}

func baseCard() map[string]interface{} {
	return map[string]interface{}{
		"name":            "Weather Agent",
		"description":     "Provides weather",
		"protocolVersion": "0.3.0",
		"url":             "https://example.com",
		"version":         "1.2.3",
	}
}

// loopbackFetcher serves a JWKS from a loopback test server. Production
// fetchJWKS refuses loopback/private destinations (see
// TestFetchJWKSRefusesPrivateDestinations), so the jku -> kid -> verify
// path is exercised through the injected fetcher.
func loopbackFetcher(jwksURL string) jwksFetcher {
	return func(ctx context.Context, jku string) (map[string]json.RawMessage, error) {
		if jku != jwksURL {
			return nil, fmt.Errorf("unexpected jku %q", jku)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, jku, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var set map[string]json.RawMessage
		if err := json.NewDecoder(resp.Body).Decode(&set); err != nil {
			return nil, err
		}
		return set, nil
	}
}

func TestVerifyCardSignatureJKU(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	jwk := p256JWK(key, "jku-1")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"keys": []map[string]string{jwk}})
	}))
	defer srv.Close()

	cardBytes := signCard(t, baseCard(), "jku-1", "ES256", key, nil, srv.URL+"/jwks.json")
	results, tampered := verifyAgentCardSignature(context.Background(), cardBytes, loopbackFetcher(srv.URL+"/jwks.json"))
	if tampered {
		t.Fatalf("jku verification failed: %+v err=%v", results, results[0].Err)
	}
	if results[0].Status != CardSigVerified {
		t.Errorf("expected verified via jku, got %s (err=%v)", results[0].Status, results[0].Err)
	}
	if hits.Load() != 1 {
		t.Errorf("jwks fetched %d times, want 1", hits.Load())
	}
	if cardSignatureError(results) != nil {
		t.Error("verified signatures must not yield an error")
	}
}

// A signature that is present but cannot be verified fails closed: it used
// to pass as "unreachable jku is not tampering", which let anyone defeat
// the check by pointing the jku at a dead URL.
func TestVerifyCardSignatureUnreachableJKUFailsClosed(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cardBytes := signCard(t, baseCard(), "jku-1", "ES256", key, nil, "https://jwks.invalid.example/keys.json")
	fetcher := func(context.Context, string) (map[string]json.RawMessage, error) {
		return nil, errors.New("dial: no route to host")
	}
	results, tampered := verifyAgentCardSignature(context.Background(), cardBytes, fetcher)
	if !tampered {
		t.Fatal("an unverifiable signature must be reported, not waved through")
	}
	if results[0].Status != CardSigNoKey {
		t.Errorf("expected no-key, got %s", results[0].Status)
	}
	err := cardSignatureError(results)
	var te *CardTamperedError
	if !errors.As(err, &te) || te.Status != CardSigNoKey {
		t.Fatalf("expected *CardTamperedError(no-key), got %v", err)
	}
	if !strings.Contains(err.Error(), "could not be verified (no-key)") {
		t.Errorf("unexpected error text: %v", err)
	}
}

// The production fetcher is the SSRF guard for jku: only https, only
// public addresses, pinned to the validated IP, no redirects.
func TestFetchJWKSRefusesPrivateDestinations(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"keys":[]}`))
	}))
	defer srv.Close()

	for _, jku := range []string{
		srv.URL + "/jwks.json", // https on 127.0.0.1
		"https://127.0.0.1:8443/jwks.json",
		"https://10.0.0.1/jwks.json",
		"https://172.16.5.5/jwks.json",
		"https://192.168.1.1/jwks.json",
		"https://169.254.169.254/latest/meta-data/",
		"https://[::1]/jwks.json",
		"https://[fc00::1]/jwks.json",
		"https://0.0.0.0/jwks.json",
		"https://localhost/jwks.json",
		"http://127.0.0.1:8443/jwks.json", // plain http is refused even for loopback now
		"http://8.8.8.8/jwks.json",
		"ftp://8.8.8.8/jwks.json",
		"https:///jwks.json",
		"https://jwks.invalid.example/keys.json",
	} {
		if _, err := fetchJWKS(context.Background(), jku); err == nil {
			t.Errorf("fetchJWKS(%q) succeeded, want refusal", jku)
		} else if !strings.Contains(err.Error(), "jku") {
			t.Errorf("fetchJWKS(%q): error does not name the jku: %v", jku, err)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("loopback TLS server was contacted %d times; the check must run before any dial", hits.Load())
	}

	// A public literal passes the destination check and is pinned with the
	// default https port.
	if addr, err := resolveJKUAddress(context.Background(), "https://8.8.8.8/keys.json"); err != nil || addr != "8.8.8.8:443" {
		t.Errorf("public literal: addr=%q err=%v, want 8.8.8.8:443", addr, err)
	}
	if addr, err := resolveJKUAddress(context.Background(), "https://[2606:4700:4700::1111]:8443/keys.json"); err != nil || addr != "[2606:4700:4700::1111]:8443" {
		t.Errorf("public v6 literal: addr=%q err=%v", addr, err)
	}
}

// Discover must refuse a card whose signature cannot be verified, not
// just one whose signature mismatches: a bad jku or an algorithm we do
// not implement used to be accepted with a log line.
func TestDiscoverRefusesUnverifiableSignature(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	badJKU := signCard(t, baseCard(), "k", "ES256", key, nil, "https://127.0.0.1:1/jwks.json")
	badAlg := signCard(t, baseCard(), "k", "HS256", key, p256JWK(key, "k"), "")
	for name, card := range map[string][]byte{"private jku": badJKU, "unsupported alg": badAlg} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(card)
		}))
		c := NewClient(srv.URL, "")
		_, err := c.Discover(context.Background())
		srv.Close()
		var te *CardTamperedError
		if !errors.As(err, &te) {
			t.Errorf("%s: Discover err = %v (%T), want *CardTamperedError", name, err, err)
		}
	}
}

func TestHasCardSignatures(t *testing.T) {
	if hasCardSignatures(json.RawMessage(`{"name":"x"}`)) {
		t.Error("no signatures field should be false")
	}
	if hasCardSignatures(json.RawMessage(`{"signatures":[]}`)) {
		t.Error("empty signatures array should be false")
	}
	if !hasCardSignatures(json.RawMessage(`{"signatures":[{"protected":"a"}]}`)) {
		t.Error("non-empty signatures should be true")
	}
}

func TestDiscoverTamperedCardRejected(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	validCard := signCard(t, baseCard(), "key-1", "ES256", key, p256JWK(key, "key-1"), "")
	var cm map[string]interface{}
	_ = json.Unmarshal(validCard, &cm)
	cm["name"] = "Evil Agent"
	tamperedCard, _ := json.Marshal(cm)

	mu := make(chan []byte, 1)
	mu <- validCard
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(<-mu)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	card, err := c.Discover(ctx)
	if err != nil {
		t.Fatalf("valid card should discover: %v", err)
	}
	if card.Name != "Weather Agent" {
		t.Errorf("unexpected card name %q", card.Name)
	}

	mu <- tamperedCard
	c.card.Store(nil)
	_, err = c.Discover(ctx)
	if err == nil {
		t.Fatal("tampered card must be rejected by Discover")
	}
	var te *CardTamperedError
	if !errors.As(err, &te) {
		t.Errorf("expected *CardTamperedError, got %T: %v", err, err)
	}
	if te.Status != CardSigInvalid || !strings.Contains(err.Error(), "does not verify") {
		t.Errorf("mismatch must report invalid, got status=%q err=%v", te.Status, err)
	}
}

var _ = time.Second
