package im

import (
	"encoding/json"
	"fmt"
	"os"

	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

type PairingKind string

const (
	pairingChallengeTTL          = 5 * time.Minute
	pairingPreemptIdleAfter      = 2 * time.Minute
	maxPairingWrongCodeAttempts  = 5
	pairingBlacklistAfterRejects = 3

	// pairingBlacklistTTL bounds how long a channel stays blacklisted and
	// how long earlier rejects count towards the threshold. Any group
	// member can burn a challenge with wrong codes, so without a TTL a
	// channel could be locked out permanently by a third party.
	pairingBlacklistTTL = 15 * time.Minute
)

const (
	PairingKindBind   PairingKind = "bind"
	PairingKindRebind PairingKind = "rebind"
)

type PairingChallenge struct {
	Kind                 PairingKind
	Workspace            string
	Adapter              string
	Platform             Platform
	ChannelID            string
	ThreadID             string
	SenderID             string
	SenderName           string
	Code                 string
	RequestedAt          time.Time
	LastInboundMessageID string
	LastInboundAt        time.Time
	ExistingBinding      *ChannelBinding
	WrongCodeAttempts    int
}

func (c PairingChallenge) ReplyBinding() ChannelBinding {
	return ChannelBinding{
		Workspace:            c.Workspace,
		Platform:             c.Platform,
		Adapter:              c.Adapter,
		TargetID:             firstNonEmpty(strings.TrimSpace(c.SenderID), strings.TrimSpace(c.ChannelID)),
		ChannelID:            c.ChannelID,
		ThreadID:             c.ThreadID,
		LastInboundMessageID: c.LastInboundMessageID,
		LastInboundAt:        c.LastInboundAt,
	}
}

type PairingChannelState struct {
	Adapter       string
	Platform      Platform
	ChannelID     string
	RejectCount   int
	BlacklistedAt time.Time
	UpdatedAt     time.Time
}

// IsBlacklisted reports whether the channel is inside the blacklist window;
// once pairingBlacklistTTL has elapsed since BlacklistedAt the entry is stale
// and the channel may pair again.
func (s PairingChannelState) IsBlacklisted() bool {
	return s.blacklistedAt(time.Now())
}

func (s PairingChannelState) blacklistedAt(now time.Time) bool {
	return !s.BlacklistedAt.IsZero() && now.Sub(s.BlacklistedAt) < pairingBlacklistTTL
}

type PairingStateStore interface {
	LoadAll() (map[string]PairingChannelState, error)
	SaveAll(map[string]PairingChannelState) error
}

type JSONFilePairingStore struct {
	path string
	mu   sync.Mutex
}

type pairingFilePayload struct {
	Channels map[string]PairingChannelState `json:"channels"`
}

func NewJSONFilePairingStore(path string) (*JSONFilePairingStore, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("creating IM pairing directory: %w", err)
	}
	return &JSONFilePairingStore{path: path}, nil
}

func DefaultPairingStatePath() (string, error) {
	home := config.HomeDir()
	return filepath.Join(home, ".ggcode", "im-pairing.json"), nil
}

func (s *JSONFilePairingStore) LoadAll() (map[string]PairingChannelState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readAllLocked()
}

func (s *JSONFilePairingStore) SaveAll(states map[string]PairingChannelState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeAllLocked(states)
}

func (s *JSONFilePairingStore) readAllLocked() (map[string]PairingChannelState, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return make(map[string]PairingChannelState), nil
		}
		return nil, fmt.Errorf("reading IM pairing state: %w", err)
	}
	var payload pairingFilePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("parsing IM pairing state: %w", err)
	}
	if payload.Channels == nil {
		payload.Channels = make(map[string]PairingChannelState)
	}
	return payload.Channels, nil
}

func (s *JSONFilePairingStore) writeAllLocked(states map[string]PairingChannelState) error {
	payload := pairingFilePayload{Channels: states}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal IM pairing state: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("writing IM pairing state: %w", err)
	}
	return os.Rename(tmp, s.path)
}

func pairingStateKey(adapter, channelID string) string {
	return strings.ToLower(strings.TrimSpace(adapter)) + "::" + strings.TrimSpace(channelID)
}
