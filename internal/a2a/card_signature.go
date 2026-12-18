package a2a

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/tool"
)

type AgentCardSignature struct {
	Protected string            `json:"protected"`
	Signature string            `json:"signature"`
	Header    map[string]string `json:"header,omitempty"`
}

type CardSigStatus string

const (
	CardSigVerified    CardSigStatus = "verified"
	CardSigInvalid     CardSigStatus = "invalid"
	CardSigUnsupported CardSigStatus = "unsupported-alg"
	CardSigNoKey       CardSigStatus = "no-key"
)

type CardSignatureResult struct {
	Index  int
	Alg    string
	KID    string
	Status CardSigStatus
	Err    error
}

type CardTamperedError struct {
	Index int
	Alg   string
	// Status is the verification outcome of the refused signature: invalid
	// (mismatch/malformed), no-key (jwk/jku unusable) or unsupported-alg.
	Status CardSigStatus
	// Err is the underlying verification error, for logs and tests.
	Err error
}

func (e *CardTamperedError) Error() string {
	if e.Status != "" && e.Status != CardSigInvalid {
		return fmt.Sprintf("a2a: agent card signature %d (alg %s) could not be verified (%s) - refusing the card", e.Index, e.Alg, e.Status)
	}
	return fmt.Sprintf("a2a: agent card signature %d (alg %s) does not verify - card may be tampered", e.Index, e.Alg)
}

func (e *CardTamperedError) Unwrap() error { return e.Err }

const jwksFetchTimeout = 5 * time.Second

// jwksMaxBodyBytes bounds a JWKS document; a key set is a few KiB.
const jwksMaxBodyBytes = 1 << 20

const cardMaxBodyBytes = 1 << 20

func hasCardSignatures(raw json.RawMessage) bool {
	var m struct {
		Signatures []json.RawMessage `json:"signatures"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	return len(m.Signatures) > 0
}

type jwksFetcher func(ctx context.Context, jku string) (map[string]json.RawMessage, error)

// verifyAgentCardSignature checks every signature on a card. The second
// result is true when the card carries signatures that did not all verify:
// a signature that is present but unusable (bad signature, unreachable or
// private jku, unknown kid, unsupported algorithm) fails closed, because
// accepting it would let anyone strip the protection by pointing the jku
// at a dead URL or naming an algorithm we do not implement.
func verifyAgentCardSignature(ctx context.Context, rawCard []byte, fetcher jwksFetcher) ([]CardSignatureResult, bool) {
	var cardMap map[string]json.RawMessage
	if err := json.Unmarshal(rawCard, &cardMap); err != nil {
		return []CardSignatureResult{{Status: CardSigInvalid, Err: err}}, true
	}
	sigsJSON, ok := cardMap["signatures"]
	if !ok {
		return nil, false
	}
	var sigs []AgentCardSignature
	if err := json.Unmarshal(sigsJSON, &sigs); err != nil {
		return []CardSignatureResult{{Status: CardSigInvalid, Err: fmt.Errorf("decode signatures: %w", err)}}, true
	}
	if len(sigs) == 0 {
		return nil, false
	}

	delete(cardMap, "signatures")
	stripped, err := json.Marshal(cardMap)
	if err != nil {
		return []CardSignatureResult{{Status: CardSigInvalid, Err: err}}, true
	}
	payload, err := jcsCanonicalize(stripped)
	if err != nil {
		return []CardSignatureResult{{Status: CardSigInvalid, Err: err}}, true
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payload)

	results := make([]CardSignatureResult, 0, len(sigs))
	tampered := false
	for i := range sigs {
		res := verifyOneCardSignature(ctx, i, &sigs[i], payloadB64, fetcher)
		results = append(results, res)
		if res.Status != CardSigVerified {
			tampered = true
		}
	}
	return results, tampered
}

// cardSignatureError turns a non-verified result into the error the caller
// returns; nil when every signature verified.
func cardSignatureError(results []CardSignatureResult) error {
	for _, r := range results {
		if r.Status != CardSigVerified {
			return &CardTamperedError{Index: r.Index, Alg: r.Alg, Status: r.Status, Err: r.Err}
		}
	}
	return nil
}

func verifyOneCardSignature(ctx context.Context, idx int, sig *AgentCardSignature, payloadB64 string, fetcher jwksFetcher) CardSignatureResult {
	res := CardSignatureResult{Index: idx}
	if sig.Protected == "" || sig.Signature == "" {
		res.Status = CardSigInvalid
		res.Err = fmt.Errorf("missing protected header or signature")
		return res
	}
	protBytes, err := base64.RawURLEncoding.DecodeString(sig.Protected)
	if err != nil {
		res.Status = CardSigInvalid
		res.Err = fmt.Errorf("decode protected header: %w", err)
		return res
	}
	var prot struct {
		Alg string          `json:"alg"`
		KID string          `json:"kid"`
		JKU string          `json:"jku"`
		JWK json.RawMessage `json:"jwk"`
	}
	if err := json.Unmarshal(protBytes, &prot); err != nil {
		res.Status = CardSigInvalid
		res.Err = fmt.Errorf("decode protected header JSON: %w", err)
		return res
	}
	res.Alg = prot.Alg
	res.KID = prot.KID

	sigBytes, err := base64.RawURLEncoding.DecodeString(sig.Signature)
	if err != nil {
		res.Status = CardSigInvalid
		res.Err = fmt.Errorf("decode signature: %w", err)
		return res
	}
	signingInput := []byte(sig.Protected + "." + payloadB64)

	var jwk json.RawMessage
	switch {
	case len(prot.JWK) > 0:
		jwk = prot.JWK
	case prot.JKU != "":
		set, ferr := fetcher(ctx, prot.JKU)
		if ferr != nil {
			res.Status = CardSigNoKey
			res.Err = fmt.Errorf("fetch jku %q: %w", prot.JKU, ferr)
			return res
		}
		if jwk = matchJWKSKey(set, prot.KID); jwk == nil {
			res.Status = CardSigNoKey
			res.Err = fmt.Errorf("jku JWKS has no key with kid %q", prot.KID)
			return res
		}
	default:
		res.Status = CardSigNoKey
		res.Err = fmt.Errorf("no jwk or jku in protected header")
		return res
	}

	verified, verr := jwsVerify(prot.Alg, jwk, signingInput, sigBytes)
	if verr != nil {
		if _, unsupported := verr.(errUnsupportedAlg); unsupported {
			res.Status = CardSigUnsupported
		} else {
			res.Status = CardSigNoKey
		}
		res.Err = verr
		return res
	}
	if !verified {
		res.Status = CardSigInvalid
		res.Err = fmt.Errorf("signature mismatch")
		return res
	}
	res.Status = CardSigVerified
	return res
}

type errUnsupportedAlg string

func (e errUnsupportedAlg) Error() string { return "unsupported JWS algorithm: " + string(e) }

func jwsVerify(alg string, jwk json.RawMessage, signingInput, sig []byte) (bool, error) {
	digest := sha256.Sum256(signingInput)
	switch alg {
	case "ES256":
		key, err := jwkECDSAP256(jwk)
		if err != nil {
			return false, err
		}
		if len(sig) != 64 {
			return false, fmt.Errorf("ES256 signature must be 64 bytes (r||s), got %d", len(sig))
		}
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		return ecdsa.Verify(key, digest[:], r, s), nil
	case "RS256":
		key, err := jwkRSA(jwk)
		if err != nil {
			return false, err
		}
		if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
			return false, nil
		}
		return true, nil
	case "EdDSA":
		key, err := jwkEd25519(jwk)
		if err != nil {
			return false, err
		}
		return ed25519.Verify(key, signingInput, sig), nil
	default:
		return false, errUnsupportedAlg(alg)
	}
}

func b64uField(jwk map[string]string, name string) ([]byte, error) {
	v, ok := jwk[name]
	if !ok || v == "" {
		return nil, fmt.Errorf("jwk missing %q", name)
	}
	b, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return nil, fmt.Errorf("jwk %q: %w", name, err)
	}
	return b, nil
}

func jwkMap(jwk json.RawMessage) (map[string]string, string, error) {
	var m map[string]string
	if err := json.Unmarshal(jwk, &m); err != nil {
		return nil, "", fmt.Errorf("decode jwk: %w", err)
	}
	kty := m["kty"]
	if kty == "" {
		return nil, "", fmt.Errorf("jwk missing kty")
	}
	return m, kty, nil
}

func jwkECDSAP256(jwk json.RawMessage) (*ecdsa.PublicKey, error) {
	m, kty, err := jwkMap(jwk)
	if err != nil {
		return nil, err
	}
	if kty != "EC" || m["crv"] != "P-256" {
		return nil, fmt.Errorf("ES256 requires EC P-256 jwk, got kty=%q crv=%q", kty, m["crv"])
	}
	x, err := b64uField(m, "x")
	if err != nil {
		return nil, err
	}
	y, err := b64uField(m, "y")
	if err != nil {
		return nil, err
	}
	return &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}, nil
}

func jwkRSA(jwk json.RawMessage) (*rsa.PublicKey, error) {
	m, kty, err := jwkMap(jwk)
	if err != nil {
		return nil, err
	}
	if kty != "RSA" {
		return nil, fmt.Errorf("RS256 requires RSA jwk, got kty=%q", kty)
	}
	n, err := b64uField(m, "n")
	if err != nil {
		return nil, err
	}
	e, err := b64uField(m, "e")
	if err != nil {
		return nil, err
	}
	if len(e) == 0 || len(e) > 8 {
		return nil, fmt.Errorf("jwk exponent out of range")
	}
	eInt := new(big.Int).SetBytes(e)
	if !eInt.IsInt64() || eInt.Int64() < 3 {
		return nil, fmt.Errorf("jwk exponent invalid")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(eInt.Int64())}, nil
}

func jwkEd25519(jwk json.RawMessage) (ed25519.PublicKey, error) {
	m, kty, err := jwkMap(jwk)
	if err != nil {
		return nil, err
	}
	if kty != "OKP" || m["crv"] != "Ed25519" {
		return nil, fmt.Errorf("EdDSA requires OKP Ed25519 jwk, got kty=%q crv=%q", kty, m["crv"])
	}
	k, err := b64uField(m, "x")
	if err != nil {
		return nil, err
	}
	if len(k) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("Ed25519 public key must be %d bytes, got %d", ed25519.PublicKeySize, len(k))
	}
	return ed25519.PublicKey(k), nil
}

func matchJWKSKey(set map[string]json.RawMessage, kid string) json.RawMessage {
	if set == nil {
		return nil
	}
	var keys []json.RawMessage
	if k, ok := set["keys"]; ok {
		_ = json.Unmarshal(k, &keys)
	}
	if len(keys) == 0 {
		return nil
	}
	if kid == "" {
		if len(keys) == 1 {
			return keys[0]
		}
		return nil
	}
	for _, k := range keys {
		var m struct {
			KID string `json:"kid"`
		}
		if err := json.Unmarshal(k, &m); err == nil && subtle.ConstantTimeCompare([]byte(m.KID), []byte(kid)) == 1 {
			return k
		}
	}
	return nil
}

// resolveJKUAddress validates a jku destination and returns the address the
// fetch must dial. Only https is accepted, and every address the host
// resolves to must be public: a card from a hostile peer may point its jku
// at 127.0.0.1, a RFC1918 host or a cloud metadata endpoint, and the fetch
// below would otherwise be the SSRF. Resolution failures fail closed too.
func resolveJKUAddress(ctx context.Context, jku string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(jku))
	if err != nil {
		return "", fmt.Errorf("jku %q: %w", jku, err)
	}
	if u.Scheme != "https" {
		return "", fmt.Errorf("jku %q: only https JWKS URLs are allowed", jku)
	}
	host := u.Hostname()
	if host == "" {
		return "", fmt.Errorf("jku %q: missing host", jku)
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return "", fmt.Errorf("jku %q: resolve: %w", jku, err)
	}
	if len(ips) == 0 {
		return "", fmt.Errorf("jku %q: host resolves to no address", jku)
	}
	for _, ip := range ips {
		if isPrivateJKUAddress(ip.IP) {
			return "", fmt.Errorf("jku %q: resolves to private/internal address %s, refusing", jku, ip.IP)
		}
	}
	return net.JoinHostPort(ips[0].IP.String(), port), nil
}

// isPrivateJKUAddress mirrors the web_fetch SSRF determination (loopback,
// RFC1918, link-local, CGNAT-free, ULA) plus the unspecified and multicast
// ranges, which a resolver can return for specially crafted names.
func isPrivateJKUAddress(ip net.IP) bool {
	return tool.IsPrivateHost(ip.String()) || ip.IsUnspecified() || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast()
}

func fetchJWKS(ctx context.Context, jku string) (map[string]json.RawMessage, error) {
	dialAddr, err := resolveJKUAddress(ctx, jku)
	if err != nil {
		return nil, err
	}
	// Dial the validated address, not the name: a DNS answer that changes
	// between the check and the connect (rebinding) cannot redirect the
	// request to a private host. Redirects are refused for the same reason
	// - a public jku must serve its key set directly.
	dialer := &net.Dialer{Timeout: jwksFetchTimeout}
	c := &http.Client{
		Timeout: jwksFetchTimeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, dialAddr)
			},
			TLSHandshakeTimeout: jwksFetchTimeout,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(jku), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jwks fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks fetch: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, jwksMaxBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("jwks read: %w", err)
	}
	var set map[string]json.RawMessage
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("jwks decode: %w", err)
	}
	return set, nil
}
