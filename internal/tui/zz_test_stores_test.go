package tui

import (
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/im"
)

// newTestBindingStore returns an isolated, real binding store (the in-memory
// test-only store was removed; production only ships the JSON file store).
func newTestBindingStore(t *testing.T) im.BindingStore {
	t.Helper()
	s, err := im.NewJSONFileBindingStore(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatalf("NewJSONFileBindingStore: %v", err)
	}
	return s
}

// newTestPairingStore returns an isolated pairing-state store.
func newTestPairingStore(t *testing.T) im.PairingStateStore {
	t.Helper()
	s, err := im.NewJSONFilePairingStore(filepath.Join(t.TempDir(), "pairing.json"))
	if err != nil {
		t.Fatalf("NewJSONFilePairingStore: %v", err)
	}
	return s
}
