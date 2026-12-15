// Package authtest lays down credential stores for tests.
//
// It mirrors on purpose what the vendor CLIs write, so a test exercises the
// same files ggcode reads at run time.
package authtest

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// DevEcoJWT returns an unsigned JWT-shaped session token whose exp claim is exp.
func DevEcoJWT(t testing.TB, exp time.Time) string {
	t.Helper()
	return DevEcoJWTFor(t, exp, "")
}

// DevEcoJWTFor is DevEcoJWT for the account userID, the way the CLI's session
// names it in its userId claim.
func DevEcoJWTFor(t testing.TB, exp time.Time, userID string) string {
	t.Helper()
	part := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	claims := fmt.Sprintf(`{"exp":%d,"sub":"test"`, exp.Unix())
	if userID != "" {
		claims += `,"userId":"` + userID + `"`
	}
	return part(`{"alg":"HS256","typ":"JWT"}`) + "." + part(claims+"}") + ".signature"
}

// WriteDevEcoStore writes a DevEco Code CLI login into dir the way `deveco auth login`
// does: a key-encryption key under keys/, the data key wrapped with it (token.dek),
// and the session JWT wrapped with the data key (token.enc).
func WriteDevEcoStore(t testing.TB, dir, jwt string) {
	t.Helper()
	kek := random(t, 32)
	dek := random(t, 32)
	if err := os.MkdirAll(filepath.Join(dir, "keys"), 0o700); err != nil {
		t.Fatalf("creating key dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keys", "kek-v1.bin"), kek, 0o600); err != nil {
		t.Fatalf("writing kek: %v", err)
	}
	ciphertext, iv, tag := seal(t, kek, dek)
	writeJSON(t, filepath.Join(dir, "token.dek"), map[string]any{
		"version":      1,
		"algorithm":    "aes-256-gcm",
		"encryptedDek": base64.StdEncoding.EncodeToString(ciphertext),
		"iv":           base64.StdEncoding.EncodeToString(iv),
		"authTag":      base64.StdEncoding.EncodeToString(tag),
		"kekId":        "kek-v1",
	})
	ciphertext, iv, tag = seal(t, dek, []byte(jwt))
	writeJSON(t, filepath.Join(dir, "token.enc"), map[string]any{
		"version":    1,
		"algorithm":  "aes-256-gcm",
		"ciphertext": base64.StdEncoding.EncodeToString(ciphertext),
		"iv":         base64.StdEncoding.EncodeToString(iv),
		"authTag":    base64.StdEncoding.EncodeToString(tag),
	})
}

func random(t testing.TB, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("random bytes: %v", err)
	}
	return b
}

func seal(t testing.TB, key, plaintext []byte) (ciphertext, iv, tag []byte) {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	iv = random(t, aead.NonceSize())
	sealed := aead.Seal(nil, iv, plaintext, nil)
	split := len(sealed) - aead.Overhead()
	return sealed[:split], iv, sealed[split:]
}

func writeJSON(t testing.TB, path string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %s: %v", filepath.Base(path), err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("writing %s: %v", filepath.Base(path), err)
	}
}
