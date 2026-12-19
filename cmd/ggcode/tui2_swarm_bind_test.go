package main

import (
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/swarm"
)

func TestRebindOpenTUISwarmCoversFreshSessions(t *testing.T) {
	mgr := swarm.NewManager(config.SwarmConfig{}, "", nil, nil, nil)
	defer mgr.Shutdown()
	if got := mgr.SessionNamespace(); got != "" {
		t.Fatalf("fresh manager namespace = %q, want empty", got)
	}
	rebindOpenTUISwarm(mgr, "sess-fresh")
	if got := mgr.SessionNamespace(); got != "sess-fresh" {
		t.Fatalf("namespace after initial bind = %q, want sess-fresh", got)
	}
	rebindOpenTUISwarm(mgr, "sess-fresh")
	if got := mgr.SessionNamespace(); got != "sess-fresh" {
		t.Fatalf("same-session rebind changed namespace to %q", got)
	}
	rebindOpenTUISwarm(mgr, "sess-new")
	if got := mgr.SessionNamespace(); got != "sess-new" {
		t.Fatalf("namespace after new session = %q, want sess-new", got)
	}
	rebindOpenTUISwarm(nil, "ignored")
}
