package lsp

import (
	"path/filepath"
	"slices"
	"strings"
)

// LiveServerState is the lifecycle state of one language-server process the
// session manager holds (LiveServers).
type LiveServerState string

const (
	// LiveConnecting: the process exists but the project-ready signal has not
	// been observed yet - the initialize handshake, or the warm-up a server
	// such as csharp-ls needs before it answers project-wide requests.
	LiveConnecting LiveServerState = "connecting"
	// LiveReady: connected and answering requests.
	LiveReady LiveServerState = "ready"
	// LiveFailed: the process exited or its transport broke. The next request
	// evicts the session and starts a fresh one (sessionManager.acquire).
	LiveFailed LiveServerState = "failed"
)

// LiveServer is one live language-server process, read-only: the rows of the
// TUI's /lsp panel (tui2-retirement S5#12) show "running (pid N)" from it.
type LiveServer struct {
	LanguageID string
	Binary     string
	PID        int
	State      LiveServerState
}

// LiveServers snapshots the session manager's live processes for workspace.
// Sessions started for another workspace and already closed ones are left
// out; nothing is started or stopped. The result is sorted by language id so
// a status surface rendered from it does not flicker between probes.
func LiveServers(workspace string) []LiveServer {
	return globalSessions.liveServers(workspace)
}

func (m *sessionManager) liveServers(workspace string) []LiveServer {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return nil
	}
	want := filepath.Clean(workspace)
	var out []LiveServer
	func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, session := range m.sessions {
			if session == nil || strings.TrimSpace(session.workspace) == "" || filepath.Clean(session.workspace) != want {
				continue
			}
			if session.isClosed() {
				continue
			}
			// session.client is written once, before the session enters the
			// map under m.mu; every reader holds the same lock, so the read is
			// safe.
			client := session.client
			state := LiveConnecting
			if client != nil {
				switch {
				case client.isFailed():
					state = LiveFailed
				case session.projectReady():
					state = LiveReady
				}
			}
			live := LiveServer{LanguageID: session.resolved.LanguageID, Binary: session.resolved.Binary, State: state}
			if client != nil && client.cmd != nil && client.cmd.Process != nil {
				live.PID = client.cmd.Process.Pid
			}
			out = append(out, live)
		}
	}()
	slices.SortFunc(out, func(a, b LiveServer) int {
		if a.LanguageID != b.LanguageID {
			return strings.Compare(a.LanguageID, b.LanguageID)
		}
		return strings.Compare(a.Binary, b.Binary)
	})
	return out
}
