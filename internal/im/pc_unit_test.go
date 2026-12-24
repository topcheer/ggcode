package im

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

func TestPCGenerateAndDecodeSessionKey(t *testing.T) {
	key, err := pcGenerateSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	if key == "" {
		t.Error("expected non-empty key")
	}

	decoded, err := pcDecodeSessionKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 32 {
		t.Errorf("expected 32 bytes, got %d", len(decoded))
	}
}

func TestPCDecodeSessionKey_InvalidBase64(t *testing.T) {
	_, err := pcDecodeSessionKey("!!!invalid!!!")
	if err == nil {
		t.Error("expected error for invalid base64")
	}
}

func TestPCDecodeSessionKey_WrongLength(t *testing.T) {

	_, err := pcDecodeSessionKey("AA")
	if err == nil {
		t.Error("expected error for wrong length")
	}
}

func TestPCEncryptDecryptRoundTrip(t *testing.T) {
	sessionKey, _ := pcGenerateSessionKey()
	sessionID := "test-session-123"

	payload := pcPayload{
		"kind":  "user_message",
		"text":  "Hello, World!",
		"appId": "app-1",
	}

	envelope, err := pcEncryptPayload(sessionID, sessionKey, payload)
	if err != nil {
		t.Fatal(err)
	}
	if envelope.Version != 1 {
		t.Errorf("expected version 1, got %d", envelope.Version)
	}
	if envelope.MessageID == "" {
		t.Error("expected non-empty messageID")
	}
	if envelope.IV == "" || envelope.Ciphertext == "" || envelope.Tag == "" {
		t.Error("expected non-empty IV/Ciphertext/Tag")
	}

	decrypted, err := pcDecryptPayload(sessionID, sessionKey, envelope)
	if err != nil {
		t.Fatal(err)
	}
	if pcPayloadKind(decrypted) != "user_message" {
		t.Errorf("expected kind=user_message, got %q", pcPayloadKind(decrypted))
	}
	if pcPayloadString(decrypted, "text") != "Hello, World!" {
		t.Errorf("expected text='Hello, World!', got %q", pcPayloadString(decrypted, "text"))
	}
}

func TestPCDecryptPayload_BadVersion(t *testing.T) {
	sessionKey, _ := pcGenerateSessionKey()
	envelope := &pcEncryptedEnvelope{Version: 99}
	_, err := pcDecryptPayload("sid", sessionKey, envelope)
	if err == nil {
		t.Error("expected error for bad version")
	}
}

func TestPCDecryptPayload_BadIV(t *testing.T) {
	sessionKey, _ := pcGenerateSessionKey()
	envelope := &pcEncryptedEnvelope{
		Version:    1,
		IV:         "!!!bad!!!",
		Ciphertext: "AA",
		Tag:        "AA",
	}
	_, err := pcDecryptPayload("sid", sessionKey, envelope)
	if err == nil {
		t.Error("expected error for bad IV")
	}
}

func TestPCDecryptPayload_WrongKey(t *testing.T) {
	key1, _ := pcGenerateSessionKey()
	key2, _ := pcGenerateSessionKey()

	envelope, _ := pcEncryptPayload("sid", key1, pcPayload{"kind": "test"})
	_, err := pcDecryptPayload("sid", key2, envelope)
	if err == nil {
		t.Error("expected error for wrong key")
	}
}

func TestPCDecryptPayload_WrongSessionID(t *testing.T) {
	key, _ := pcGenerateSessionKey()
	envelope, _ := pcEncryptPayload("sid-correct", key, pcPayload{"kind": "test"})
	_, err := pcDecryptPayload("sid-wrong", key, envelope)
	if err == nil {
		t.Error("expected error for wrong session ID")
	}
}

func TestPCEncodeInviteToURI(t *testing.T) {
	invite := PCInvite{
		Version:    1,
		SessionID:  "sess-123",
		SessionKey: "key-abc",
		AppWsURL:   "ws://localhost:8080",
		ExpiresAt:  "2025-12-31T23:59:59Z",
	}

	uri, err := PCEncodeInviteToURI(invite)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, PCInviteURIPrefix) {
		t.Errorf("expected URI prefix %q, got %q", PCInviteURIPrefix, uri)
	}
}

func TestPCBuildMessageID(t *testing.T) {
	id := pcBuildMessageID("test")
	if !strings.HasPrefix(id, "test-") {
		t.Errorf("expected prefix 'test-', got %q", id)
	}
}

func TestPCNowISO(t *testing.T) {
	result := pcNowISO()
	if result == "" {
		t.Error("expected non-empty ISO timestamp")
	}

	_, err := time.Parse("2006-01-02T15:04:05.000Z", result)
	if err != nil {
		t.Errorf("expected valid ISO timestamp, got %q: %v", result, err)
	}
}

func TestPCSession_Lifecycle(t *testing.T) {
	invite := PCInvite{
		Version:    1,
		SessionID:  "sess-1",
		SessionKey: "key-1",
	}
	sess := newPCSession(invite, "test-label", false, time.Now().Add(time.Hour))

	if sess.IsExpired() {
		t.Error("session should not be expired")
	}
	if sess.IsActive() {
		t.Error("session should not be active (still awaiting hello)")
	}

	sess.SetActive()
	if !sess.IsActive() {
		t.Error("session should be active after SetActive")
	}
}

func TestPCSession_Expired(t *testing.T) {
	invite := PCInvite{Version: 1, SessionID: "exp"}
	sess := newPCSession(invite, "", false, time.Now().Add(-time.Hour))

	if !sess.IsExpired() {
		t.Error("session should be expired")
	}
}

func TestPCSession_Participants(t *testing.T) {
	sess := newPCSession(PCInvite{Version: 1}, "", true, time.Now().Add(time.Hour))

	sess.UpsertParticipant("app1", "Alice", "Mac")
	if sess.ParticipantCount() != 1 {
		t.Errorf("expected 1 participant, got %d", sess.ParticipantCount())
	}

	sess.UpsertParticipant("app1", "Bob", "PC")
	if sess.ParticipantCount() != 1 {
		t.Errorf("expected 1 participant after upsert, got %d", sess.ParticipantCount())
	}

	sess.MarkAppRemoved("app1")
	if !sess.IsAppRemoved("app1") {
		t.Error("app1 should be removed")
	}
	if sess.ParticipantCount() != 0 {
		t.Errorf("expected 0 participants after removal, got %d", sess.ParticipantCount())
	}
}

func TestPCSession_History(t *testing.T) {
	sess := newPCSession(PCInvite{Version: 1}, "", false, time.Now().Add(time.Hour))

	for i := 0; i < 5; i++ {
		sess.AppendHistory(pcConversationTurn{
			MessageID: "msg-" + string(rune('0'+i)),
			Role:      "user",
			Text:      "message " + string(rune('0'+i)),
		})
	}

	recent := sess.RecentHistory(3)
	if len(recent) != 3 {
		t.Errorf("expected 3, got %d", len(recent))
	}
	if recent[0].MessageID != "msg-2" {
		t.Errorf("expected msg-2, got %q", recent[0].MessageID)
	}

	all := sess.RecentHistory(0)
	if len(all) != 5 {
		t.Errorf("expected 5, got %d", len(all))
	}
}

func TestPCResolveRelayWSURL(t *testing.T) {
	t.Setenv(pcRelayBaseURLEnv, "") // the default row pins the public relay, not a shell override
	tests := []struct {
		input string
		want  string
	}{
		{"ws://relay.example.com", "ws://relay.example.com"},
		{"wss://relay.example.com/path", "wss://relay.example.com/path"},
		{"http://relay.example.com", "ws://relay.example.com/ws/provider"},
		{"https://relay.example.com", "wss://relay.example.com/ws/provider"},
		{"", "wss://relay.privateclaw.us/ws/provider"},
	}
	for _, tc := range tests {
		got := pcResolveRelayWSURL(tc.input)
		if got != tc.want {
			t.Errorf("pcResolveRelayWSURL(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestPCResolveAppWsURL(t *testing.T) {
	t.Setenv(pcRelayBaseURLEnv, "")
	tests := []struct {
		input string
		want  string
	}{
		{"", "wss://relay.privateclaw.us/ws/app"},
		{"ws://app.example.com", "ws://app.example.com"},
		{"wss://app.example.com", "wss://app.example.com"},
		{"http://app.example.com", "ws://app.example.com/ws/app"},
		{"https://app.example.com", "wss://app.example.com/ws/app"},
	}
	for _, tc := range tests {
		got := pcResolveAppWsURL(tc.input)
		if got != tc.want {
			t.Errorf("pcResolveAppWsURL(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

// GGCODE_PC_RELAY_BASE_URL overrides the builtin relay URL (L2b d6): with the
// override, an empty base URL - the builtin adapter's, or an entry without
// relay_base_url - resolves to it through the usual scheme rules; a configured
// base URL still wins; without it the default is the public relay, unchanged.
// TestPCRelayBaseURLEnvName pins the documented environment variable name by
// its literal: TestPCRelayBaseURLOverride sets and reads through the same
// constant, so a misspelled constant would stay green while the documented
// override silently stopped working.
func TestPCRelayBaseURLEnvName(t *testing.T) {
	if pcRelayBaseURLEnv != "GGCODE_PC_RELAY_BASE_URL" {
		t.Fatalf("pcRelayBaseURLEnv = %q, want the documented GGCODE_PC_RELAY_BASE_URL", pcRelayBaseURLEnv)
	}
}

// Mutation: ignore the override -> the override rows fail; hard-code the
// default -> the default rows still hold, so the pin is the pair.
func TestPCRelayBaseURLOverride(t *testing.T) {
	t.Setenv(pcRelayBaseURLEnv, "")
	if got := pcResolveRelayWSURL(""); got != "wss://relay.privateclaw.us/ws/provider" {
		t.Errorf("provider URL without the override = %q, want the default", got)
	}
	if got := pcResolveAppWsURL(""); got != "wss://relay.privateclaw.us/ws/app" {
		t.Errorf("app URL without the override = %q, want the default", got)
	}
	t.Setenv(pcRelayBaseURLEnv, " http://127.0.0.1:8080 ")
	if got := PCRelayBaseURLOverride(); got != "http://127.0.0.1:8080" {
		t.Errorf("PCRelayBaseURLOverride() = %q, want the trimmed value", got)
	}
	if got := pcResolveRelayWSURL(""); got != "ws://127.0.0.1:8080/ws/provider" {
		t.Errorf("provider URL with the override = %q", got)
	}
	if got := pcResolveAppWsURL(""); got != "ws://127.0.0.1:8080/ws/app" {
		t.Errorf("app URL with the override = %q", got)
	}
	// A configured base URL wins over the override.
	if got := pcResolveRelayWSURL("wss://relay.example.com"); got != "wss://relay.example.com" {
		t.Errorf("provider URL with a configured base = %q", got)
	}
	if got := pcResolveAppWsURL("wss://app.example.com"); got != "wss://app.example.com" {
		t.Errorf("app URL with a configured base = %q", got)
	}
	// A blank override is no override.
	t.Setenv(pcRelayBaseURLEnv, "   ")
	if got := pcResolveRelayWSURL(""); got != "wss://relay.privateclaw.us/ws/provider" {
		t.Errorf("provider URL with a blank override = %q, want the default", got)
	}
}

func TestPCPayloadKindToRole(t *testing.T) {
	tests := []struct {
		kind string
		want string
	}{
		{pcKindUserMessage, "user"},
		{pcKindAssistantMessage, "assistant"},
		{pcKindSystemMessage, "system"},
		{"unknown", "unknown"},
	}
	for _, tc := range tests {
		got := payloadKindToRole(tc.kind)
		if got != tc.want {
			t.Errorf("payloadKindToRole(%q) = %q, want %q", tc.kind, got, tc.want)
		}
	}
}

func TestPCEncryptedEnvelopeJSON(t *testing.T) {
	env := pcEncryptedEnvelope{
		Version:    1,
		MessageID:  "msg-123",
		IV:         "iv-base64",
		Ciphertext: "ct-base64",
		Tag:        "tag-base64",
		SentAt:     "2025-01-01T00:00:00.000Z",
	}
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var decoded pcEncryptedEnvelope
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.MessageID != "msg-123" {
		t.Errorf("expected msg-123, got %q", decoded.MessageID)
	}
}

func TestPCRelayErrorJSON(t *testing.T) {
	err := pcRelayError{
		Type:    pcTypeError,
		Code:    "session_not_found",
		Message: "session does not exist",
	}
	data, _ := json.Marshal(err)
	if !strings.Contains(string(data), "session_not_found") {
		t.Errorf("expected code in JSON: %s", data)
	}
}

func TestPCResolveAttachment_DataURL(t *testing.T) {
	adapter := &pcAdapter{}
	img := ExtractedImage{
		Kind: "data_url",
		Data: "data:image/png;base64,iVBORw0KGgo=",
	}
	att, err := adapter.resolvePCAttachment(context.Background(), img, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if att["mimeType"] != "image/png" {
		t.Errorf("mimeType = %v", att["mimeType"])
	}
	if att["dataBase64"] == nil || att["dataBase64"] == "" {
		t.Error("expected non-empty dataBase64")
	}
	if att["sizeBytes"] == nil {
		t.Error("expected sizeBytes")
	}
}

func TestPCResolveAttachment_JPEGDataURL(t *testing.T) {
	adapter := &pcAdapter{}
	img := ExtractedImage{
		Kind: "data_url",
		Data: "data:image/jpeg;base64,/9j/4AAQ",
	}
	att, err := adapter.resolvePCAttachment(context.Background(), img, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if att["mimeType"] != "image/jpeg" {
		t.Errorf("mimeType = %v", att["mimeType"])
	}
	name, _ := att["name"].(string)
	if name != "image_1.jpg" {
		t.Errorf("name = %q", name)
	}
}

func TestPCResolveAttachment_InvalidDataURL(t *testing.T) {
	adapter := &pcAdapter{}
	img := ExtractedImage{
		Kind: "data_url",
		Data: "invalid",
	}
	_, err := adapter.resolvePCAttachment(context.Background(), img, 0)
	if err == nil {
		t.Error("expected error for invalid data URL")
	}
}

func TestPCResolveAttachment_UnknownKind(t *testing.T) {
	adapter := &pcAdapter{}
	img := ExtractedImage{Kind: "unknown", Data: "test"}
	_, err := adapter.resolvePCAttachment(context.Background(), img, 0)
	if err == nil {
		t.Error("expected error for unknown kind")
	}
}

func TestPCNewAdapter_DefaultValues(t *testing.T) {
	adapter, err := newPCAdapter("test", config.IMConfig{}, config.IMAdapterConfig{
		Extra: map[string]any{},
	}, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if adapter.providerLabel != "ggcode" {
		t.Errorf("providerLabel = %q", adapter.providerLabel)
	}
	if adapter.welcomeMessage != "Connected to ggcode" {
		t.Errorf("welcomeMessage = %q", adapter.welcomeMessage)
	}
}
