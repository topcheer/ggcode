// key regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nbd-wtf/go-nostr/nip19"
	"github.com/topcheer/ggcode/internal/config"
)

// ---- from dingtalk_issue1027_test.go ----

func TestDingtalkKeyAliases(t *testing.T) {
	a, err := newDingtalkAdapter("d", nil, config.IMAdapterConfig{
		Extra: map[string]interface{}{"client_id": "cid", "client_secret": "sec"},
	})
	if err != nil || a.appKey != "cid" || a.appSecret != "sec" {
		t.Fatalf("legacy keys rejected: err=%v", err)
	}
	a2, err := newDingtalkAdapter("d", nil, config.IMAdapterConfig{
		Extra: map[string]interface{}{"app_key": "ak", "app_secret": "as"},
	})
	if err != nil || a2.appKey != "ak" || a2.appSecret != "as" {
		t.Fatalf("canonical keys rejected: err=%v", err)
	}

	_, err = newDingtalkAdapter("d", nil, config.IMAdapterConfig{
		Extra: map[string]interface{}{"app_key": nil, "app_secret": nil},
	})
	if err == nil {
		t.Fatal("nil credentials must be rejected")
	}
}

// ---- from zz_issue2110_test.go ----

func zz2110Encrypt(t *testing.T, plaintext, encryptKey string) string {
	t.Helper()
	key := sha256.Sum256([]byte(encryptKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	pad := aes.BlockSize - len(plaintext)%aes.BlockSize
	padded := append([]byte(plaintext), bytes.Repeat([]byte{byte(pad)}, pad)...)
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, key[:aes.BlockSize]).CryptBlocks(ciphertext, padded)
	return base64.StdEncoding.EncodeToString(ciphertext)
}

func TestFeishuEncryptedWebhookRoundTrip(t *testing.T) {
	mgr := NewManager()
	mgr.SetInteractiveCallback(func(cb InteractiveCallback) {})
	a := newFeishu955Adapter(mgr, "")
	a.encryptKey = "test-encrypt-key"

	inner := map[string]any{"challenge": "ch-2110"}
	innerRaw, _ := json.Marshal(inner)
	enc := zz2110Encrypt(t, string(innerRaw), a.encryptKey)

	body, _ := json.Marshal(map[string]string{"encrypt": enc})
	req := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body))

	ts := fmt.Sprintf("%d", time.Now().Unix())
	nonce := "n-2110"
	mac := hmac.New(sha256.New, []byte(a.encryptKey))
	mac.Write([]byte(ts + nonce + a.encryptKey + string(body)))
	req.Header.Set("X-Lark-Request-Timestamp", ts)
	req.Header.Set("X-Lark-Request-Nonce", nonce)
	req.Header.Set("X-Lark-Signature", hex.EncodeToString(mac.Sum(nil)))

	rec := httptest.NewRecorder()
	a.handleWebhook(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("encrypted challenge: status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "ch-2110") {
		t.Fatalf("challenge must be echoed from INSIDE the ciphertext, got: %s", rec.Body.String())
	}
}

func TestFeishuEncryptedWebhookNoKeyConfigured(t *testing.T) {
	mgr := NewManager()
	mgr.SetInteractiveCallback(func(cb InteractiveCallback) {})
	a := newFeishu955Adapter(mgr, "")
	a.encryptKey = ""

	body, _ := json.Marshal(map[string]string{"encrypt": "AAAA"})
	rec := httptest.NewRecorder()
	a.handleWebhook(rec, httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body)))
	if rec.Code == http.StatusOK {
		t.Fatalf("encrypted body with no local encrypt_key must surface (was: silent bare 200), got %d", rec.Code)
	}
}

// ---- from zz_issue2626_test.go ----

func TestNormalizeNostrPrivateKeyExport(t *testing.T) {

	hexKey := strings.Repeat("ab", 32)
	nsec, err := nip19.EncodePrivateKey(hexKey)
	if err != nil {
		t.Fatalf("setup: EncodePrivateKey: %v", err)
	}
	if !strings.HasPrefix(nsec, "nsec1") {
		t.Fatalf("setup: expected nsec1 prefix, got %q", nsec)
	}

	if got := NormalizeNostrPrivateKey(nsec); got != hexKey {
		t.Fatalf("nsec input must normalize to hex %q, got %q", hexKey, got)
	}
	if got := NormalizeNostrPrivateKey("  " + hexKey + " "); got != hexKey {
		t.Fatalf("hex input with whitespace must pass through trimmed, got %q", got)
	}
	if got := NormalizeNostrPrivateKey("not-a-key"); got != "not-a-key" {
		t.Fatalf("garbage must pass through unchanged (validation rejects it), got %q", got)
	}
}

// ---- from zz_issue4644_test.go ----

func TestIssue4644_KeyReRequestWired(t *testing.T) {
	data, err := os.ReadFile("matrix_adapter.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "crypto.ErrNoSessionFound") {
		t.Fatal("decrypt-failure path must classify ErrNoSessionFound (#4644)")
	}
	if !strings.Contains(text, "SendRoomKeyRequest(ctx, id.RoomID(roomID)") {
		t.Fatal("key re-request must be wired on the missing-session path (#4644)")
	}
	if !strings.Contains(text, `id.UserID(sender):   {"*"}`) && !strings.Contains(text, `id.UserID(sender):  {"*"}`) {
		t.Fatal("key request must target the sender's devices (#4644)")
	}
	if !strings.Contains(text, "DecryptMegolmEvent(ctx, evt)\n\t\t\t\t\t\t}") && !strings.Contains(text, "for attempt := 0; attempt < 3") {
		t.Fatal("bounded retry loop missing (#4644)")
	}
}

// ---- from zz_issue4698_test.go ----

func TestIssue4698_KeyRetryCtxAware(t *testing.T) {
	data, err := os.ReadFile("matrix_adapter.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	i := strings.Index(text, "key-retry aborted by ctx cancellation")
	if i < 0 {
		t.Fatal("ctx cancellation abort missing from the retry loop (#4698)")
	}

	region := text[max(0, i-600) : i+400]
	if !strings.Contains(region, "case <-ctx.Done():") || !strings.Contains(region, "case <-time.After(800 * time.Millisecond):") {
		t.Fatal("retry wait must be a select over ctx.Done and time.After (#4698)")
	}
	if !strings.Contains(region, "for attempt := 0; attempt < 3") {
		t.Fatal("bounded retry loop shape must be preserved (#4644 semantics)")
	}
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// ---- from zz_pr6195_edit_alias_test.go ----

// #6195: the IM formatters decode old_text / new_text only, while the
// arguments they are handed may still carry the camelCase / Anthropic aliases:
// every stream event carries the raw arguments (admission rewrites only the
// copy the gate executes, the transcript tool_use keeps the bytes as sent).
// Aliased payloads must count and label exactly like canonical ones; before,
// an aliased edit showed +0 -0 and was labelled Create.
func TestEditKeyAliasesInIMFormatters(t *testing.T) {
	const canonical = `{"file_path":"/x/a.go","old_text":"a\nb","new_text":"c"}`
	added, removed := countEditLines(canonical)
	if added != 1 || removed != 2 {
		t.Fatalf("canonical countEditLines = +%d -%d, want +1 -2", added, removed)
	}
	for _, args := range []string{
		`{"file_path":"/x/a.go","oldText":"a\nb","newText":"c"}`,
		`{"file_path":"/x/a.go","old_string":"a\nb","new_string":"c"}`,
		`{"file_path":"/x/a.go","edits":[{"oldText":"a\nb","newText":"c"}]}`,
	} {
		if a, r := countEditLines(args); a != added || r != removed {
			t.Errorf("countEditLines(%s) = +%d -%d, want +%d -%d", args, a, r, added, removed)
		}
	}

	want := DescribeTool(ToolLangEn, "edit_file", canonical)
	for _, args := range []string{
		`{"file_path":"/x/a.go","oldText":"a","newText":"c"}`,
		`{"file_path":"/x/a.go","old_string":"a","new_string":"c"}`,
	} {
		if got := DescribeTool(ToolLangEn, "edit_file", args); got != want {
			t.Errorf("DescribeTool(%s) = %+v, want the canonical presentation %+v (Edit, not Create)", args, got, want)
		}
	}
	if got := DescribeTool(ToolLangEn, "edit_file", `{"file_path":"/x/a.go","new_text":"c"}`); got == want {
		t.Errorf("an edit_file without any old text must still present as a create, got %+v", got)
	}
}
