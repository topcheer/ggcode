package swarm

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
)

// TestNotifyIdleRunners folds the former TestNotifyIdleRunnersDoesNotPanic.
// The wake-up hint must leave an idle runner undisturbed while the board is
// empty (no run, still idle), and an unknown team must leave the manager as is.
func TestNotifyIdleRunners(t *testing.T) {
	cfg := config.SwarmConfig{
		MaxTeammatesPerTeam: 2,
		InboxSize:           16,
		TeammateTimeout:     5 * time.Second,
	}
	var mu sync.Mutex
	runs := 0
	m := NewManager(cfg, "sess-t", nil,
		func(_ provider.Provider, _ interface{}, _ string, _ int) AgentRunner {
			return &mockAgentRunner{
				runStreamFn: func(ctx context.Context, _ string, _ func(provider.StreamEvent)) error {
					mu.Lock()
					runs++
					mu.Unlock()
					<-ctx.Done()
					return nil
				},
			}
		},
		func(_ []string) interface{} { return nil },
	)
	defer m.Shutdown()

	team := m.CreateTeam("notify-team", "leader-1")
	m.SpawnTeammate(team.ID, "idle-worker", "", nil)
	time.Sleep(50 * time.Millisecond)

	assertUndisturbed := func(t *testing.T) {
		t.Helper()
		snap, ok := m.GetTeam(team.ID)
		if !ok || len(snap.Teammates) != 1 {
			t.Fatalf("expected the single idle teammate to survive, got %+v", snap.Teammates)
		}
		if got := snap.Teammates[0].Status; got != TeammateIdle {
			t.Errorf("teammate status = %s, want idle", got)
		}
		mu.Lock()
		defer mu.Unlock()
		if runs != 0 {
			t.Errorf("runner invoked %d times, want 0 (an empty board must not start a run)", runs)
		}
	}

	t.Run("IdleRunner", func(t *testing.T) {
		m.NotifyIdleRunners(team.ID)
		time.Sleep(100 * time.Millisecond)
		assertUndisturbed(t)
	})

	t.Run("NonexistentTeam", func(t *testing.T) {
		m.NotifyIdleRunners("nonexistent")
		if n := len(m.ListTeams()); n != 1 {
			t.Errorf("expected 1 team after notifying an unknown team, got %d", n)
		}
		assertUndisturbed(t)
	})
}

func TestBroadcastToTeamDropsOnFullInbox(t *testing.T) {
	cfg := config.SwarmConfig{
		MaxTeammatesPerTeam: 2,
		InboxSize:           2,
		TeammateTimeout:     5 * time.Second,
	}
	m := NewManager(cfg, "sess-t", nil,
		func(_ provider.Provider, _ interface{}, _ string, _ int) AgentRunner {
			return &mockAgentRunner{

				runStreamFn: func(ctx context.Context, _ string, _ func(provider.StreamEvent)) error {
					<-ctx.Done()
					return nil
				},
			}
		},
		func(_ []string) interface{} { return nil },
	)
	defer m.Shutdown()

	team := m.CreateTeam("drop-team", "leader-1")
	tmSnap, _ := m.SpawnTeammate(team.ID, "worker", "", nil)
	time.Sleep(50 * time.Millisecond)

	m.SendToTeammate(team.ID, tmSnap.ID, MailMessage{Type: "task", Content: "block-me"})
	time.Sleep(50 * time.Millisecond)

	m.mu.Lock()
	internalTeam := m.teams[team.ID]
	m.mu.Unlock()
	tm := internalTeam.Teammates[tmSnap.ID]
	tm.Inbox <- MailMessage{Type: "task", Content: "fill-1"}
	tm.Inbox <- MailMessage{Type: "task", Content: "fill-2"}

	sent := m.BroadcastToTeam(team.ID, MailMessage{Type: "message", Content: "should-drop"})
	if len(sent) != 0 {
		t.Errorf("expected 0 sent (inbox full), got %d", len(sent))
	}
}
