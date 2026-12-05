package im

import (
	"path/filepath"
	"testing"
)

// mustTestBindingStore returns an isolated, real binding store. The in-memory
// test-only store was removed; production only ships the JSON file store.
func mustTestBindingStore(t *testing.T) BindingStore {
	t.Helper()
	s, err := NewJSONFileBindingStore(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatalf("NewJSONFileBindingStore: %v", err)
	}
	return s
}
