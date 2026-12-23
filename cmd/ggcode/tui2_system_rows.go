package main

import (
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// wireOpenTUISystemRows routes transcript system rows and projected host
// notices from the shell to the mobile share (D4 / U10, S4#54). The shell
// redacts share credentials before the text leaves the TUI; the tunnel host
// turns the line into a system_message frame through its projection broker,
// which records it for a later join replay and mirrors it to the online share
// broker. Without a share the push is a no-op; without a host the sink stays
// unset and the TUI-only path is unchanged.
func wireOpenTUISystemRows(sh *tui2.Shell, shareHost *agentruntime.TunnelHost) {
	if sh == nil || shareHost == nil {
		return
	}
	sh.SetSystemRowSink(func(text string) {
		shareHost.PushSystemMessageData(tunnel.MessageData{Text: text, Kind: "system"})
	})
}
