package swarm

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/task"
)

// TestConcurrentAccess merges the two standalone race probes
// (TestTeam_TeammatesMapConcurrentAccess and
// TestTeammateSnapshot_ConcurrentWithSpawnTeammate): every surface that reads
// the teammates map while spawns and removals are in flight must stay
// lock-clean. The failures these guard against only surface under -race; the
// trailing assertions pin that the writers really ran.
func TestConcurrentAccess(t *testing.T) {
	// Team_TeammatesMapConcurrentAccess
	{
		team := &Team{
			ID:        "team-1",
			Name:      "concurrent-test",
			Teammates: make(map[string]*Teammate),
			Tasks:     task.NewManager(),
			CreatedAt: time.Now(),
		}

		var wg sync.WaitGroup
		stop := make(chan struct{})

		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
						team.mu.RLock()
						for id := range team.Teammates {
							_ = id
						}
						team.mu.RUnlock()
					}
				}
			}()
		}

		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				id := fmt.Sprintf("tm-concurrent-%d", idx)
				tm := &Teammate{
					ID:        id,
					Name:      "concurrent",
					Status:    TeammateIdle,
					Inbox:     make(chan MailMessage, 16),
					CreatedAt: time.Now(),
				}
				team.mu.Lock()
				team.Teammates[id] = tm
				team.mu.Unlock()

				time.Sleep(10 * time.Millisecond)

				team.mu.Lock()
				delete(team.Teammates, id)
				team.mu.Unlock()
			}(i)
		}

		time.Sleep(300 * time.Millisecond)
		close(stop)
		wg.Wait()

		team.mu.RLock()
		remaining := len(team.Teammates)
		team.mu.RUnlock()
		if remaining != 0 {
			t.Errorf("Team_TeammatesMapConcurrentAccess: expected every concurrently added teammate to be removed, %d left", remaining)
		}
	}

	// TeammateSnapshot_ConcurrentWithSpawnTeammate
	{
		m, _ := testManager(t)
		defer m.Shutdown()

		teamSnap := m.CreateTeam("race-team", "")
		teamID := teamSnap.ID

		m.SetWorkingDir("/tmp")

		var wg sync.WaitGroup
		stop := make(chan struct{})

		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
						m.TeammateSnapshot("tm-999")
					}
				}
			}()
		}

		errCh := make(chan error, 10)
		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				if _, err := m.SpawnTeammate(teamID, fmt.Sprintf("tm-race-%d", idx), "32", nil); err != nil {
					errCh <- err
				}
			}(i)
		}

		time.Sleep(500 * time.Millisecond)
		close(stop)
		wg.Wait()
		close(errCh)

		for err := range errCh {
			t.Errorf("TeammateSnapshot_ConcurrentWithSpawnTeammate: concurrent spawn error: %v", err)
		}
		snap, ok := m.GetTeam(teamID)
		if !ok || len(snap.Teammates) != 10 {
			t.Errorf("TeammateSnapshot_ConcurrentWithSpawnTeammate: expected 10 concurrently spawned teammates, got %d (ok=%v)", len(snap.Teammates), ok)
		}
	}
}
