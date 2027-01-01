package main

import (
	"testing"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// tui2-tool-wiring audit P1: screen_agent was dropped with the legacy TUI.
// The retired REPL registered it on the main registry, and the daemon, the
// pipe and the ACP/desktop runtime (NewSubAgentManager) still do, but tui2 -
// the only TUI - registered it nowhere although
// docs/guide/desktop-control-tool.md documents it. The shared runtime wiring
// (wireOpenTUIRuntime) registers it now with the same construction, which
// covers the home and every seat. Pinned on a real seat built through
// buildPeerSeat: the registry the seat's agent runs with carries the tool
// with the seat's provider, the provider getter and the delegated usage sink,
// and advertises it to the model.
func TestWireOpenTUIRuntimeInstallsScreenAgent(t *testing.T) {
	lh := newLifecycleHost(t)
	seat := lh.buildSeat(t, "")
	raw, ok := seat.core.Registry.Get("screen_agent")
	if !ok {
		t.Fatal("screen_agent is not registered on a tui2 seat")
	}
	sa, ok := raw.(toolpkg.ScreenAgentTool)
	if !ok {
		t.Fatalf("screen_agent registered as %T, want toolpkg.ScreenAgentTool", raw)
	}
	if sa.Provider == nil {
		t.Fatal("screen_agent must carry the seat's provider")
	}
	if sa.Provider != seat.ag.Provider() {
		t.Fatal("screen_agent must plan with the seat's own provider")
	}
	if sa.ProviderGetter == nil {
		t.Fatal("screen_agent must carry the provider getter (a /model switch moves the planner with the session)")
	}
	if got := sa.ProviderGetter(); got != seat.ag.Provider() {
		t.Fatal("the provider getter must resolve the seat's current provider")
	}
	if sa.OnUsage == nil {
		t.Fatal("screen_agent must carry the delegated usage sink: its planner / verifier / fast-model rounds bypass the loop")
	}
	if sa.WorkingDir != seat.spec.Workspace {
		t.Fatalf("screen_agent working dir = %q, want the seat's workspace %q", sa.WorkingDir, seat.spec.Workspace)
	}
	advertised := false
	for _, d := range seat.core.Registry.ToDefinitions() {
		if d.Name == "screen_agent" {
			advertised = true
		}
	}
	if !advertised {
		t.Fatal("screen_agent must be advertised to the seat's model")
	}
}
