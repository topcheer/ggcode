package main

import (
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/a2a"
)

// The registry is published once the A2A server is up while IM goroutines are
// already rebuilding the system prompt. Run under -race, this pins that the
// publish/read pair is synchronised (a plain pointer used to race here).
func TestA2ARegistrySlotConcurrentPublishAndRead(t *testing.T) {
	var slot a2aRegistrySlot
	if got := slot.remoteAgentsInfo(); got != "" {
		t.Fatalf("an empty slot must render no remote agents, got %q", got)
	}

	reg, err := a2a.NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				slot.store(reg)
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				_ = slot.remoteAgentsInfo()
				_ = slot.load()
			}
		}()
	}
	wg.Wait()

	if slot.load() != reg {
		t.Fatal("the published registry must be the one read back")
	}
	// A registry that has not discovered any peer renders nothing.
	if got := slot.remoteAgentsInfo(); got != "" {
		t.Fatalf("a registry without peers must render no remote agents, got %q", got)
	}
}
