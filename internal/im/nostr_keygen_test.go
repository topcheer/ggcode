package im

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nbd-wtf/go-nostr"
	"github.com/nbd-wtf/go-nostr/nip19"
	"github.com/topcheer/ggcode/internal/config"
)

// GenerateNostrKey makes an identity whose halves decode back to each other:
// the npub is the pubkey of the hex key and the nsec the key itself
// (tui2-retirement S4#9).
func TestGenerateNostrKeyRoundTrip(t *testing.T) {
	hexKey, nsec, npub, err := GenerateNostrKey()
	if err != nil {
		t.Fatalf("GenerateNostrKey: %v", err)
	}
	if len(hexKey) != 64 || strings.ToLower(hexKey) != hexKey {
		t.Fatalf("hex key = %q, want 64 lowercase hex chars", hexKey)
	}
	if _, v, err := nip19.Decode(nsec); err != nil || v != hexKey {
		t.Fatalf("nsec %q decodes to %v, %v; want the hex key", nsec, v, err)
	}
	pub, err := nostr.GetPublicKey(hexKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, v, err := nip19.Decode(npub); err != nil || v != pub {
		t.Fatalf("npub %q decodes to %v, %v; want the key's pubkey %s", npub, v, err, pub)
	}
	if !strings.HasPrefix(nsec, "nsec1") || !strings.HasPrefix(npub, "npub1") {
		t.Fatalf("nsec=%q npub=%q, want bech32 forms", nsec, npub)
	}
	if NormalizeNostrPrivateKey(nsec) != hexKey {
		t.Fatalf("NormalizeNostrPrivateKey(nsec) = %q, want the hex key", NormalizeNostrPrivateKey(nsec))
	}
	if err := ValidateNostrPrivateKey(hexKey); err != nil {
		t.Fatalf("the generated key must validate: %v", err)
	}
	if other, _, otherNpub, _ := GenerateNostrKey(); other == hexKey || otherNpub == npub {
		t.Fatal("two generated keys must differ")
	}
}

// The adapter publishes its npub as the contact URI so the IM panel's `q` has
// something to show after a key was generated, like the chat platforms (S4#9).
func TestNostrAdapterPublishesNpubContactURI(t *testing.T) {
	hexKey, _, npub, err := GenerateNostrKey()
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager()
	a, err := newNostrAdapter("nostr-bot", config.IMConfig{}, config.IMAdapterConfig{
		Extra: map[string]interface{}{"private_key": hexKey, "relays": "wss://relay.example.com"},
	}, mgr)
	if err != nil {
		t.Fatal(err)
	}
	a.publishState(true, "connected", "")
	found := false
	for _, st := range mgr.Snapshot().Adapters {
		if st.Name != "nostr-bot" {
			continue
		}
		found = true
		if st.ContactURI != "nostr:"+npub {
			t.Fatalf("ContactURI = %q, want nostr:%s", st.ContactURI, npub)
		}
	}
	if !found {
		t.Fatal("the adapter did not publish its state")
	}
	if got := nostrContactURI("not-a-pubkey"); got != "" {
		t.Fatalf("an unencodable pubkey must yield no URI, got %q", got)
	}
}

// Blank relays fall back to the exported default trio, the same list the tui2
// form writes into the config on a save.
func TestNostrDefaultRelaysUsedWhenBlank(t *testing.T) {
	hexKey, _, _, err := GenerateNostrKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOSTR_RELAYS", "")
	a, err := newNostrAdapter("n", config.IMConfig{}, config.IMAdapterConfig{
		Extra: map[string]interface{}{"private_key": hexKey},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.relays, NostrDefaultRelays) {
		t.Fatalf("relays = %v, want the default trio %v", a.relays, NostrDefaultRelays)
	}
	if len(NostrDefaultRelays) != 3 || NostrDefaultRelays[0] != "wss://relay.damus.io" {
		t.Fatalf("default relays = %v, want the legacy trio", NostrDefaultRelays)
	}
}
