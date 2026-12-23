package main

import (
	"strings"
	"testing"
)

// Source pins (the tui2_connect_wiring_test.go style) for the /pc host wiring
// (A9): deleting any of these lines leaves vet and every TestTuiPC green
// while the page loses its host - rows, the invite, the actions or the
// finish half (the unbind after a close) - or the builtin adapter controller
// outlives the runtime.
func TestOpenTUIWiresPCPanel(t *testing.T) {
	body := runOpenTUISource(t)
	for _, line := range []string{
		"pc := newTuiPC(cfg, func() *im.Manager { return deps.imMgr })",
		"defer pc.stop()",
		"PCProvider: pc.provider(),",
		"OnPCInvite: pc.inviteHook(),",
		"OnPCAction: pc.actionHook(),",
		"OnPCDone:   pc.doneHook(),",
	} {
		if !strings.Contains(body, line) {
			t.Fatalf("runOpenTUI must wire the /pc page: %s missing", strings.TrimSpace(line))
		}
	}
	// The PC lines sit right after the /connect block so the IM Options
	// literal (edited by every IM PR) stays a conflict-free neighbour.
	connect := strings.Index(body, "OnConnectDiscovered: connect.discovered,")
	provider := strings.Index(body, "PCProvider: pc.provider(),")
	if connect < 0 || provider < connect || provider-connect > 400 {
		t.Fatalf("the /pc wiring must follow the /connect block closely (connect at %d, pc at %d)", connect, provider)
	}
	// stop() runs with the runtime: the defer is in runOpenTUI's own body,
	// before the shell exists (it is registered where the host is built).
	stop := strings.Index(body, "defer pc.stop()")
	newShell := strings.Index(body, "sh = tui2.New(tui2.Options{")
	if stop < 0 || newShell < 0 || stop > newShell {
		t.Fatalf("defer pc.stop() must be registered with the runtime before the shell is built (stop at %d, shell at %d)", stop, newShell)
	}
}
