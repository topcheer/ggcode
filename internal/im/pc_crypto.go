package im

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

const (
	pcSessionKeyBytes = 32
	pcIVBytes         = 12
	pcEnvelopeVersion = 1
)

var pcB64 = base64.URLEncoding.WithPadding(base64.NoPadding)

func pcGenerateSessionKey() (string, error) {
	key := make([]byte, pcSessionKeyBytes)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	return pcB64.EncodeToString(key), nil
}

func pcDecodeSessionKey(encoded string) ([]byte, error) {
	key, err := pcB64.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("invalid session key base64: %w", err)
	}
	if len(key) != pcSessionKeyBytes {
		return nil, fmt.Errorf("session key must be %d bytes, got %d", pcSessionKeyBytes, len(key))
	}
	return key, nil
}

func pcEncryptPayload(sessionID, sessionKeyB64 string, payload pcPayload) (*pcEncryptedEnvelope, error) {
	key, err := pcDecodeSessionKey(sessionKeyB64)
	if err != nil {
		return nil, err
	}

	plaintext, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}

	iv := make([]byte, pcIVBytes)
	if _, err := rand.Read(iv); err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	sealed := aesgcm.Seal(nil, iv, plaintext, []byte(sessionID))

	tagSize := aesgcm.Overhead()
	ciphertext := sealed[:len(sealed)-tagSize]
	tag := sealed[len(sealed)-tagSize:]

	messageID := pcBuildMessageID("frame")

	return &pcEncryptedEnvelope{
		Version:    pcEnvelopeVersion,
		MessageID:  messageID,
		IV:         pcB64.EncodeToString(iv),
		Ciphertext: pcB64.EncodeToString(ciphertext),
		Tag:        pcB64.EncodeToString(tag),
		SentAt:     pcNowISO(),
	}, nil
}

func pcDecryptPayload(sessionID, sessionKeyB64 string, envelope *pcEncryptedEnvelope) (pcPayload, error) {
	if envelope == nil {
		return nil, fmt.Errorf("nil envelope")
	}
	if envelope.Version != pcEnvelopeVersion {
		return nil, fmt.Errorf("unsupported envelope version: %d", envelope.Version)
	}

	key, err := pcDecodeSessionKey(sessionKeyB64)
	if err != nil {
		return nil, err
	}

	iv, err := pcB64.DecodeString(envelope.IV)
	if err != nil {
		return nil, fmt.Errorf("decode iv: %w", err)
	}
	// aesgcm.Open PANICS ("crypto/cipher: incorrect nonce length given to
	// GCM") on any nonce that is not exactly pcIVBytes long. The relay is an
	// untrusted hop that can forward such an envelope, and a panic here
	// unwinds the relay read loop goroutine, so reject it as an error instead.
	if len(iv) != pcIVBytes {
		return nil, fmt.Errorf("iv must be %d bytes, got %d", pcIVBytes, len(iv))
	}

	ciphertext, err := pcB64.DecodeString(envelope.Ciphertext)
	if err != nil {
		return nil, fmt.Errorf("decode ciphertext: %w", err)
	}

	tag, err := pcB64.DecodeString(envelope.Tag)
	if err != nil {
		return nil, fmt.Errorf("decode tag: %w", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	// ciphertext+tag must carry at least the GCM tag. Open reports a bare
	// "message authentication failed" for anything shorter, so name the
	// lengths to keep a truncated envelope distinguishable from a forged one.
	if tagSize := aesgcm.Overhead(); len(ciphertext)+len(tag) < tagSize {
		return nil, fmt.Errorf("sealed payload too short: ciphertext %d + tag %d bytes is below the %d-byte GCM tag",
			len(ciphertext), len(tag), tagSize)
	}

	sealed := append(ciphertext, tag...)
	plaintext, err := aesgcm.Open(nil, iv, sealed, []byte(sessionID))
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}

	var payload pcPayload
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return nil, fmt.Errorf("unmarshal payload: %w", err)
	}
	return payload, nil
}

const (
	// pcReplayWindow is how far a frame's sentAt may differ from the local
	// clock in either direction: it absorbs sender clock skew and relay
	// transit delay while pinning a captured frame's useful lifetime.
	pcReplayWindow = 5 * time.Minute
	// pcReplaySeenMax bounds the (session, sender, nonce) dedupe cache per
	// adapter; the oldest quarter is evicted once the cap is exceeded, the
	// same shape as the nostr adapter's event-id LRU.
	pcReplaySeenMax = 4096
)

// pcReplayGuard is the per-adapter replay filter for inbound E2E frames.
// The relay is an untrusted hop: it sees every envelope and can re-send one
// verbatim, and a successful decrypt only proves the sender held the session
// key, not that the frame is fresh. The wire format already carries a nonce
// (messageId / clientMessageId) and a timestamp (sentAt), so no protocol
// change is needed: a frame is accepted only when its nonce was never seen
// and its sentAt lies within pcReplayWindow of now. The zero value is ready
// to use.
type pcReplayGuard struct {
	mu    sync.Mutex
	seen  map[string]time.Time
	order []string // insertion order of seen keys, oldest first (LRU eviction)
}

// check reports whether a frame may be processed. A frame whose timestamp
// is absent or unparseable is not window-checked (an older peer may omit
// it) but is still deduplicated by nonce.
func (g *pcReplayGuard) check(sessionID, sender, nonce, sentAt string) error {
	if sentAt != "" {
		if ts, err := time.Parse(time.RFC3339, sentAt); err == nil {
			if skew := time.Since(ts); skew > pcReplayWindow || skew < -pcReplayWindow {
				return fmt.Errorf("frame sentAt %s is outside the ±%s acceptance window", sentAt, pcReplayWindow)
			}
		}
	}
	if nonce == "" {
		return nil
	}
	key := sessionID + "\x00" + sender + "\x00" + nonce
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, dup := g.seen[key]; dup {
		return fmt.Errorf("replayed frame: nonce %q from %q was already processed", nonce, sender)
	}
	if g.seen == nil {
		g.seen = make(map[string]time.Time)
	}
	g.seen[key] = time.Now()
	g.order = append(g.order, key)
	if len(g.seen) > pcReplaySeenMax {
		drop := len(g.seen) - pcReplaySeenMax + pcReplaySeenMax/4
		for i := 0; i < drop && len(g.order) > 0; i++ {
			delete(g.seen, g.order[0])
			g.order = g.order[1:]
		}
	}
	return nil
}

// pcFrameIdentity picks the sender, nonce and timestamp a decrypted frame
// is deduplicated and window-checked under. Payload fields (covered by the
// GCM tag) win over the envelope's: only the session id is the AAD, so a
// relay could otherwise rewrite the envelope's plaintext messageId/sentAt
// and make a captured frame look fresh.
func pcFrameIdentity(payload pcPayload, envelope *pcEncryptedEnvelope) (sender, nonce, sentAt string) {
	sender = pcPayloadString(payload, "appId")
	nonce = pcPayloadString(payload, "clientMessageId")
	if nonce == "" {
		nonce = pcPayloadString(payload, "messageId")
	}
	sentAt = pcPayloadString(payload, "sentAt")
	if envelope != nil {
		if nonce == "" {
			nonce = envelope.MessageID
		}
		if sentAt == "" {
			sentAt = envelope.SentAt
		}
	}
	return sender, nonce, sentAt
}
