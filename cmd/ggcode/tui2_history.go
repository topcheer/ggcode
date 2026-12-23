package main

import (
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// tui2ShareHistoryMaxEntries / tui2ShareHistoryMaxBytes bound the transcript
// a phone is seeded with when it joins a tui2 share whose relay buffer is
// empty: the same budget the broker applies to a join replay (D4, S4#43).
const (
	tui2ShareHistoryMaxEntries = tunnel.DefaultJoinReplayMaxEvents
	tui2ShareHistoryMaxBytes   = tunnel.DefaultJoinReplayMaxBytes
)

// tui2SnapshotProvider builds the broker snapshot for the tui2 share: the
// session info and run status, plus the terminal transcript tail as the
// history a client joining an empty relay room is seeded with (D4, S4#43).
// transcriptTail is nil until a shell is attached. The shell serves it from
// a short-lived cache computed on the UI goroutine (Shell.TranscriptTail), so
// the provider is safe to call from any goroutine - including a UI-goroutine
// rebind that seeds the cache first (rebindOpenTUITunnelSessionFromUI).
func tui2SnapshotProvider(sessionInfo func() tunnel.SessionInfoData, status func() tunnel.StatusData, transcriptTail func() []tui2.TranscriptTailItem) func() tunnel.BrokerSnapshot {
	return func() tunnel.BrokerSnapshot {
		snapshot := tunnel.BrokerSnapshot{
			SessionInfo: sessionInfo(),
			Status:      status(),
		}
		if transcriptTail != nil {
			snapshot.History = tui2TranscriptHistory(transcriptTail())
		}
		return snapshot
	}
}

// tui2TranscriptHistory maps the shell's transcript tail to the snapshot
// history the broker seeds a late-joining client with (roles as
// seedHistoryDirect expects: user / assistant / reasoning / system / error).
func tui2TranscriptHistory(items []tui2.TranscriptTailItem) []tunnel.HistoryEntry {
	if len(items) == 0 {
		return nil
	}
	history := make([]tunnel.HistoryEntry, 0, len(items))
	for _, item := range items {
		history = append(history, tunnel.HistoryEntry{Role: item.Role, Content: item.Text})
	}
	return history
}
