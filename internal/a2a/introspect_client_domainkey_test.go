package a2a

import (
	"bytes"
	"sync"
	"testing"
)

// ownDomainKey used to lazily load the workspace key with an unguarded
// domainKeySet/domainKey pair: concurrent introspect calls raced on both
// (and could each create a key file). Run under -race.
func TestIntrospectToolOwnDomainKeyConcurrent(t *testing.T) {
	ws := t.TempDir()
	it := NewIntrospectTool(nil, "", ws)

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%8 == 0 {
				it.SetDomainKey(bytes.Repeat([]byte{byte(i + 1)}, 32))
			}
			if key := it.ownDomainKey(); len(key) != 0 && len(key) != 32 {
				t.Errorf("ownDomainKey = %d bytes, want 0 or 32", len(key))
			}
		}()
	}
	wg.Wait()

	// A later explicit key still wins, and a plain tool resolves the key
	// exactly once from its workspace.
	it.SetDomainKey(bytes.Repeat([]byte{7}, 32))
	if got := it.ownDomainKey(); !bytes.Equal(got, bytes.Repeat([]byte{7}, 32)) {
		t.Fatalf("SetDomainKey not honored after concurrent use: %x", got)
	}
	fresh := NewIntrospectTool(nil, "", ws)
	first := fresh.ownDomainKey()
	if len(first) != 32 {
		t.Fatalf("lazy key = %d bytes, want 32", len(first))
	}
	if second := fresh.ownDomainKey(); !bytes.Equal(first, second) {
		t.Fatal("second ownDomainKey call returned a different key")
	}
}
