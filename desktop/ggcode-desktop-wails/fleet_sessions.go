package main

// fleet_sessions.go - the session picker of the spawn dialog (peer-agents
// US7 / US10: keyword search over the persisted sessions, narrowed to the
// workspace the agent will run in) and the desktop's spawn resolution (a
// session decides the workspace; a relative workspace is relative to the
// host's) - the same rules the TUI host applies in cmd/ggcode.

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/session"
)

// defaultSessionSearchLimit bounds a picker page.
const defaultSessionSearchLimit = 20

// FleetSessionHit is one row of the spawn dialog's session picker.
type FleetSessionHit struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Workspace string `json:"workspace"`
	Snippet   string `json:"snippet,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
}

// openSessionStore is the store SearchSessions reads; a test points it at a
// temp directory.
var openSessionStore = func() (*session.JSONLStore, error) { return session.NewDefaultStore() }

// SessionSearch lists the persisted sessions matching every keyword of the
// query (session_search), narrowed to workspace when given. Newest first.
func (a *App) SessionSearch(query, workspace string, limit int) []FleetSessionHit {
	return a.fleet.SearchSessions(query, workspace, limit)
}

// SearchSessions pages the session store for the picker.
func (b *AgentBridge) SearchSessions(query, workspace string, limit int) []FleetSessionHit {
	return searchSessions(query, workspace, limit)
}

func searchSessions(query, workspace string, limit int) []FleetSessionHit {
	query = strings.TrimSpace(query)
	if query == "" {
		return []FleetSessionHit{}
	}
	if limit <= 0 {
		limit = defaultSessionSearchLimit
	}
	store, err := openSessionStore()
	if err != nil {
		return []FleetSessionHit{}
	}
	hits, err := store.SearchSessions(query, limit*4)
	if err != nil {
		return []FleetSessionHit{}
	}
	workspace = strings.TrimSpace(workspace)
	out := make([]FleetSessionHit, 0, len(hits))
	for _, h := range hits {
		if len(out) >= limit {
			break
		}
		ses, err := store.Load(h.SessionID)
		if err != nil || ses == nil {
			continue
		}
		if workspace != "" && !agentruntime.WorkspaceMatches(ses.Workspace, workspace) {
			continue
		}
		ts := h.Timestamp
		if ts.IsZero() {
			ts = ses.UpdatedAt
		}
		out = append(out, FleetSessionHit{ID: ses.ID, Title: h.Title, Workspace: ses.Workspace,
			Snippet: h.Snippet, Timestamp: ts.Format(time.RFC3339)})
	}
	return out
}

// resolveSpawnSpec settles a spawn request before anything is built: the
// Room agent lives in the host workspace; a session id decides (or must
// match) the workspace; no workspace means the host workspace; a relative
// workspace is relative to the host's.
func resolveSpawnSpec(store *session.JSONLStore, spec peers.AgentSpec, hostWs string) (peers.AgentSpec, error) {
	if spec.Role == peers.RoleRoom {
		spec.Workspace = hostWs
		return spec, nil
	}
	if id := strings.TrimSpace(spec.SessionID); id != "" {
		ses, err := store.Load(id)
		if (err != nil || ses == nil) && spec.FromRestore {
			// The recorded session never got a message (empty session files
			// are deleted as litter): rebuild with a fresh one in the recorded
			// workspace instead of failing the restore.
			spec.SessionID = ""
			if ws, err := resolveSpawnWorkspace(hostWs, spec.Workspace); err != nil {
				return spec, err
			} else if ws != "" {
				spec.Workspace = ws
			}
			return spec, nil
		}
		if err != nil || ses == nil {
			return spec, fmt.Errorf("session %q not found - search sessions to pick one", id)
		}
		switch {
		case strings.TrimSpace(spec.Workspace) == "":
			spec.Workspace = hostWs
			if strings.TrimSpace(ses.Workspace) != "" {
				spec.Workspace = ses.Workspace
			}
		default:
			ws, err := resolveSpawnWorkspace(hostWs, spec.Workspace)
			if err != nil {
				return spec, err
			}
			if !agentruntime.WorkspaceMatches(ses.Workspace, ws) {
				if spec.FromRestore {
					spec.SessionID = ""
					return spec, nil
				}
				return spec, fmt.Errorf("session %q belongs to workspace %s, not %s (omit the workspace to resume it there)", id, ses.Workspace, ws)
			}
			spec.Workspace = ws
		}
		return spec, nil
	}
	if strings.TrimSpace(spec.Workspace) == "" {
		spec.Workspace = hostWs
		return spec, nil
	}
	ws, err := resolveSpawnWorkspace(hostWs, spec.Workspace)
	if err != nil {
		return spec, err
	}
	spec.Workspace = ws
	return spec, nil
}

// resolveSpawnWorkspace resolves the workspace argument of a spawn relative
// to the host workspace (../x); absolute paths are cleaned.
func resolveSpawnWorkspace(hostWorkspace, arg string) (string, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "", nil
	}
	if !filepath.IsAbs(arg) {
		arg = filepath.Join(hostWorkspace, arg)
	}
	return filepath.Clean(arg), nil
}
