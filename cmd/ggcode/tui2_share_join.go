package main

import (
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// openTUIShareConnected is ShareConfig.OnConnected of the mobile share: when
// the phone joins (role "client") the terminal says so as a system row and the
// open share QR dialog closes on its own - the code was scanned, and the legacy
// TUI dismissed it at that point (tui2 retirement S4#41). The browser popup
// role is not a phone and leaves the dialog as it is.
func openTUIShareConnected(sh *tui2.Shell) func(tunnel.RelayConnectedState) {
	return func(info tunnel.RelayConnectedState) {
		if info.Role != "client" || sh == nil {
			return
		}
		sh.AppendSystemNote("Mobile connected: the phone joined this share.")
		sh.CloseShareQR()
	}
}
