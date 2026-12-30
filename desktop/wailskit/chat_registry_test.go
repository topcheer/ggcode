package wailskit

// Registry / OnRegistryBuilt (the desktop's fleet host, peer-agents P0-1): the
// host extends the registry the runtime core built on every InitAgent, and
// before the first init there is no registry to extend.

import (
	"os"
	"strings"
	"testing"
)

func TestRegistryIsNilBeforeTheFirstInitAndNilSafe(t *testing.T) {
	var nilBridge *ChatBridge
	if reg := nilBridge.Registry(); reg != nil {
		t.Fatalf("a nil bridge has registry %v, want nil", reg)
	}
	if reg := (&ChatBridge{}).Registry(); reg != nil {
		t.Fatalf("a bridge without a runtime has registry %v, want nil", reg)
	}
}

// InitAgent rebuilds the registry on every (re)init; the host's hook must run
// on the registry it ends with, so the tools it adds are never lost after a
// /clear or a session switch (the call needs a provider, hence the source).
func TestInitAgentTellsTheHostAboutEveryRegistryItBuilds(t *testing.T) {
	src, err := os.ReadFile("chat.go")
	if err != nil {
		t.Fatalf("read chat.go: %v", err)
	}
	body := funcBody(string(src), "func (b *ChatBridge) InitAgent(")
	if !strings.Contains(body, "b.registry = core.Registry") {
		t.Fatalf("InitAgent must install the core registry:\n%s", body)
	}
	if !strings.Contains(body, "b.OnRegistryBuilt(b.registry)") {
		t.Fatalf("InitAgent must hand the registry it built to the host's OnRegistryBuilt hook:\n%s", body)
	}
}
