package im

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nbd-wtf/go-nostr"
	"github.com/nbd-wtf/go-nostr/nip04"
	"github.com/topcheer/ggcode/internal/config"
)

type nostrReplayBridge struct {
	mu      sync.Mutex
	inbound []InboundMessage
}

func (b *nostrReplayBridge) SubmitInboundMessage(_ context.Context, msg InboundMessage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inbound = append(b.inbound, msg)
	return nil
}

func (b *nostrReplayBridge) messages() []InboundMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]InboundMessage(nil), b.inbound...)
}

// newNostrReplayHarness builds an adapter with its sender already bound so a
// decrypted DM reaches the bridge.
func newNostrReplayHarness(t *testing.T) (*nostrAdapter, string, *nostrReplayBridge) {
	t.Helper()
	botSK := nostr.GeneratePrivateKey()
	senderSK := nostr.GeneratePrivateKey()
	senderPK, err := nostr.GetPublicKey(senderSK)
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewManager()
	bridge := &nostrReplayBridge{}
	mgr.SetBridge(bridge)
	mgr.BindSession(SessionBinding{Workspace: t.TempDir()})
	mgr.RegisterSink(&namedCaptureSink{name: "nostr-replay"})

	adapter, err := newNostrAdapter("nostr-replay", config.IMConfig{}, config.IMAdapterConfig{
		Enabled:  true,
		Platform: string(PlatformNostr),
		Extra:    map[string]any{"private_key": botSK},
	}, mgr)
	if err != nil {
		t.Fatalf("create adapter: %v", err)
	}
	mgr.currentBindings["nostr-replay"] = &ChannelBinding{ChannelID: senderPK, Platform: PlatformNostr, Adapter: "nostr-replay"}
	return adapter, senderSK, bridge
}

func nostrReplayEvent(t *testing.T, senderSK, botPK, text string, createdAt nostr.Timestamp) *nostr.Event {
	t.Helper()
	shared, err := nip04.ComputeSharedSecret(botPK, senderSK)
	if err != nil {
		t.Fatalf("ECDH: %v", err)
	}
	encrypted, err := nip04.Encrypt(text, shared)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	senderPK, _ := nostr.GetPublicKey(senderSK)
	evt := &nostr.Event{
		PubKey:    senderPK,
		CreatedAt: createdAt,
		Kind:      nostr.KindEncryptedDirectMessage,
		Tags:      nostr.Tags{{"p", botPK}},
		Content:   encrypted,
	}
	if err := evt.Sign(senderSK); err != nil {
		t.Fatalf("sign: %v", err)
	}
	return evt
}

// Every (re)subscribe asks the relay for the last nostrStartupLookback seconds,
// so a reconnect replays stored DMs. The same event id must be handled once.
func TestNostrHandleEvent_ReplayedEventIDHandledOnce(t *testing.T) {
	adapter, senderSK, bridge := newNostrReplayHarness(t)

	first := nostrReplayEvent(t, senderSK, adapter.pubKey, "first", nostr.Now())
	second := nostrReplayEvent(t, senderSK, adapter.pubKey, "second", nostr.Now())
	for _, evt := range []*nostr.Event{first, second} {
		adapter.handleEvent(context.Background(), evt)
	}
	// Reconnect: the relay replays the whole lookback window again.
	for _, evt := range []*nostr.Event{first, second, first, second} {
		adapter.handleEvent(context.Background(), evt)
	}

	got := bridge.messages()
	if len(got) != 2 {
		t.Fatalf("replayed events were re-processed: got %d inbound, want 2", len(got))
	}
	if !adapter.markSeen(first.ID) || !adapter.markSeen(second.ID) {
		t.Fatal("processed event ids must stay recorded in the dedup LRU")
	}
}

// created_at is chosen by the sender; ReceivedAt must be the local receive time.
func TestNostrHandleEvent_ReceivedAtIsLocalReceiveTime(t *testing.T) {
	adapter, senderSK, bridge := newNostrReplayHarness(t)

	stale := nostrReplayEvent(t, senderSK, adapter.pubKey, "old clock", nostr.Now()-3600)
	start := time.Now()
	adapter.handleEvent(context.Background(), stale)

	got := bridge.messages()
	if len(got) != 1 {
		t.Fatalf("got %d inbound, want 1", len(got))
	}
	receivedAt := got[0].Envelope.ReceivedAt
	if receivedAt.Before(start) {
		t.Fatalf("ReceivedAt %s is earlier than the local receive time %s", receivedAt, start)
	}
	if receivedAt.Before(stale.CreatedAt.Time().Add(50 * time.Minute)) {
		t.Fatalf("ReceivedAt %s follows the sender's created_at %s instead of the local clock", receivedAt, stale.CreatedAt.Time())
	}
}

// The dedup map is a bounded LRU: it never exceeds nostrDedupMaxSize and the
// most recent ids - the ones a reconnect replay would resend - stay recorded.
func TestNostrMarkSeen_BoundedLRU(t *testing.T) {
	adapter := &nostrAdapter{name: "lru"}
	total := nostrDedupMaxSize + 100
	ids := make([]string, total)
	for i := range ids {
		ids[i] = fmt.Sprintf("evt-%06d", i)
		if adapter.markSeen(ids[i]) {
			t.Fatalf("id %d reported as already seen", i)
		}
	}

	adapter.mu.Lock()
	size := len(adapter.seen)
	adapter.mu.Unlock()
	if size > nostrDedupMaxSize {
		t.Fatalf("dedup LRU holds %d ids, cap %d", size, nostrDedupMaxSize)
	}
	for _, id := range ids[total-nostrDedupMaxSize/4:] {
		if !adapter.markSeen(id) {
			t.Fatalf("recent id %s was evicted", id)
		}
	}
	for _, id := range ids[:nostrDedupMaxSize/4] {
		if adapter.markSeen(id) {
			t.Fatalf("old id %s should have been evicted", id)
		}
	}
}
