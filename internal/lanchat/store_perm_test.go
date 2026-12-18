package lanchat

import (
	"os"
	"path/filepath"
	"testing"
)

func assertMode0600(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("%s has mode %o, want 600 (message/identity files must stay owner-only)", path, got)
	}
}

// Message caches and identity files used to be written 0644 (os.Create /
// os.WriteFile default), letting every other local user read LAN chat history
// and peer trust data.
func TestStore_AppendWritesMessageCacheOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if err := s.Append("sess-1", Message{ID: "m1", Content: "secret lan message"}); err != nil {
		t.Fatal(err)
	}
	assertMode0600(t, filepath.Join(dir, "sess-1.jsonl"))

	msgs, err := s.LoadRecent("sess-1", 10)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("LoadRecent = %v, %v", msgs, err)
	}
}

func TestLanchatIdentityAndTrustFilesAreOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadOrCreateNodeKey(dir); err != nil {
		t.Fatal(err)
	}
	if err := SaveNick(dir, "nick"); err != nil {
		t.Fatal(err)
	}
	if err := SaveRole(dir, "dev"); err != nil {
		t.Fatal(err)
	}
	if err := SaveTeam(dir, "team"); err != nil {
		t.Fatal(err)
	}
	if err := SaveTeamExplicit(dir); err != nil {
		t.Fatal(err)
	}
	if err := SaveKeyPins(dir, map[string]string{"fp:1": "aa"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveTrustedPeers(dir, map[string]string{"fp:1": "aa"}); err != nil {
		t.Fatal(err)
	}
	if err := SavePeerArchive(dir, []ArchivedPeer{{HumanNick: "a"}}); err != nil {
		t.Fatal(err)
	}
	if err := SaveApprovalPolicies(dir, map[string]string{"fp:1": "allow"}); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{
		"node-ed25519.key", "lanchat-nick", "lanchat-role", "lanchat-team", "lanchat-team-explicit",
		"node-key-pins.json", "trusted-peers.json", peerArchiveFile, "approval-policies.json",
	} {
		assertMode0600(t, filepath.Join(dir, name))
	}

	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}
