package peers

import (
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"
)

// rosterEntry is the persisted shape of an agent (agents.json). The runtime
// state (runner, status, ring) is rebuilt on restore; only identity is kept.
type rosterEntry struct {
	Name         string       `json:"name"`
	Role         string       `json:"role"`
	Workspace    string       `json:"workspace"`
	Model        string       `json:"model,omitempty"`
	SessionID    string       `json:"session_id,omitempty"`
	Charter      string       `json:"charter,omitempty"`
	SpawnedBy    string       `json:"spawned_by,omitempty"`
	Subscription Subscription `json:"subscription,omitempty"`
	Home         bool         `json:"home,omitempty"`
	CreatedAt    time.Time    `json:"created_at"`
}

// rosterMutex serializes roster writes across fleets of the same process
// (one host workspace per process in practice; the lock is cheap insurance).
var rosterMutex sync.Mutex

// PersistRoster writes the agents to path atomically.
func PersistRoster(path string, agents []*Agent) error {
	rosterMutex.Lock()
	defer rosterMutex.Unlock()
	entries := make([]rosterEntry, 0, len(agents))
	for _, a := range agents {
		entries = append(entries, rosterEntry{Name: a.Name, Role: a.Role, Workspace: a.Workspace, Model: a.Model,
			SessionID: a.SessionID, Charter: a.Charter, SpawnedBy: a.SpawnedBy, Subscription: a.Subscription,
			Home: a.Home, CreatedAt: a.CreatedAt})
	}
	raw, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadRoster reads the agents recorded at path (empty when missing).
func LoadRoster(path string) ([]*Agent, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []rosterEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	out := make([]*Agent, 0, len(entries))
	for _, e := range entries {
		out = append(out, &Agent{Name: e.Name, Role: e.Role, Workspace: e.Workspace, Model: e.Model, SessionID: e.SessionID,
			Charter: e.Charter, SpawnedBy: e.SpawnedBy, Subscription: e.Subscription, Home: e.Home, CreatedAt: e.CreatedAt})
	}
	return out, nil
}

// persistLocked writes the roster; the caller holds f.mu.
// persistLocked writes the roster. Until the first Restore has run, the
// records still on disk that are not in memory are kept: a host registers
// its own agent (Add -> persist) before it restores the rest, and that write
// must not erase the Room the restart is about to bring back.
func (f *Fleet) persistLocked() error {
	if f.rosterPath == "" {
		return nil
	}
	agents := f.agents
	if !f.restored {
		if disk, err := LoadRoster(f.rosterPath); err == nil {
			inMemory := make(map[string]bool, len(f.agents))
			for _, a := range f.agents {
				inMemory[a.Name] = true
			}
			merged := make([]*Agent, 0, len(f.agents)+len(disk))
			merged = append(merged, f.agents...)
			for _, a := range disk {
				if !inMemory[a.Name] {
					merged = append(merged, a)
				}
			}
			agents = merged
		}
	}
	return PersistRoster(f.rosterPath, agents)
}

func (f *Fleet) loadRoster() ([]*Agent, error) {
	if f.rosterPath == "" {
		return nil, nil
	}
	return LoadRoster(f.rosterPath)
}
