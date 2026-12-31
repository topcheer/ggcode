package main

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// S4#41: the production share hook on a real share over the fake relay. When
// the relay reports a phone joining the room, the terminal gets the "Mobile
// connected" system row AND the open share QR dialog closes by itself (the
// legacy TUI dismissed the code once it was scanned; tui2 kept it up). The
// browser popup role is not a phone: it leaves the dialog alone.
func TestShareOnPhoneJoinClosesQRAndNotesTheJoin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := tui2.New(tui2.Options{App: app, SessionName: "share-join"})
	startTUI2App(t, app)
	relay := newFakeShareRelay(t)
	host := agentruntime.NewTunnelHost()
	t.Cleanup(host.Close)
	res, err := host.StartShare(agentruntime.ShareConfig{
		Workspace: "/tmp/project", Model: "m", Provider: "p", Mode: "supervised", Version: "test",
		RelayURL:    relay.wsURL,
		OnConnected: openTUIShareConnected(sh),
		SnapshotProvider: tui2SnapshotProvider(
			func() tunnel.SessionInfoData {
				return tunnel.SessionInfoData{Workspace: "/tmp/project", Version: "dev"}
			},
			func() tunnel.StatusData { return tunnel.StatusData{Status: tunnel.StatusIdle} },
			func() []tui2.TranscriptTailItem { return nil },
		),
	})
	if err != nil {
		t.Fatalf("StartShare: %v", err)
	}
	// The /share flow shows the invite as the share QR dialog.
	if !postBool(t, app, func() bool {
		return sh.OpenQRDialog("Mobile share QR", res.ConnectURL, "QR-JOIN-LINE", "Scan with GGCode Mobile")
	}) {
		t.Fatal("share QR dialog did not open")
	}
	waitScreen(t, app, sim, "QR-JOIN-LINE")

	// Another role joins first: the hook only answers the phone (role
	// "client"), so nothing is announced and the QR stays up.
	relay.clientJoinsAs(t, "room-1", "peer-1", "peer")
	waitScreen(t, app, sim, "QR-JOIN-LINE")
	if text := simTextOn(app, sim); strings.Contains(text, "Mobile connected") {
		t.Fatalf("a non-client join must not be announced as the phone joining; screen:\n%s", text)
	}

	// The phone joins: the row lands and the dialog is gone.
	relay.clientJoins(t, "room-1", "phone-1")
	waitScreen(t, app, sim, "Mobile connected")
	deadline := time.Now().Add(3 * time.Second)
	for strings.Contains(simTextOn(app, sim), "QR-JOIN-LINE") {
		if time.Now().After(deadline) {
			t.Fatalf("share QR still shown after the phone joined; screen:\n%s", simTextOn(app, sim))
		}
		time.Sleep(15 * time.Millisecond)
	}
}
