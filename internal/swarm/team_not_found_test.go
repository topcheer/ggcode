package swarm

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// Observed in production: a model re-used the teammate_spawn args that had
// worked hours earlier - after that team was team_delete'd - and batched
// them with a fresh team_create. Three identical "team not found" failures
// gave it nothing to act on. The error must now explain the stale ID and
// point at the live team.
func TestTeamNotFoundErr_StaleDeletedIDPointsAtLiveTeam(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	defer m.Shutdown()

	old := m.CreateTeam("read-file-vision", "")
	if err := m.DeleteTeam(old.ID); err != nil {
		t.Fatalf("DeleteTeam: %v", err)
	}
	fresh := m.CreateTeam("delete-account", "")

	_, err := m.SpawnTeammate(old.ID, "ios-dev", "", nil)
	if err == nil {
		t.Fatal("spawning into a deleted team must fail")
	}
	msg := err.Error()
	for _, want := range []string{
		`team "` + old.ID + `" not found`,
		`team "read-file-vision" was deleted at`,
		"single-use",
		"live teams: " + fresh.ID + ` ("delete-account", 0 teammates)`,
		"did you mean " + fresh.ID,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error should contain %q; got:\n%s", want, msg)
		}
	}

	// Every team-scoped entry point shares the same explanation.
	if err := m.ShutdownTeammate(old.ID, "tm-1"); err == nil || !strings.Contains(err.Error(), "was deleted at") {
		t.Errorf("ShutdownTeammate should explain the stale ID; got %v", err)
	}
	if _, err := m.EnsureTaskManager(old.ID); err == nil || !strings.Contains(err.Error(), "did you mean") {
		t.Errorf("EnsureTaskManager should point at the live team; got %v", err)
	}
	if err := m.DeleteTeam(old.ID); err == nil || !strings.Contains(err.Error(), "was deleted at") {
		t.Errorf("DeleteTeam on a deleted ID should explain; got %v", err)
	}
	if err := m.SendToTeammate(old.ID, "tm-1", MailMessage{}); err == nil || !strings.Contains(err.Error(), "was deleted at") {
		t.Errorf("SendToTeammate should explain the stale ID; got %v", err)
	}
	if _, err := m.NegotiateCapability(old.ID, "tm-1", nil); err == nil || !strings.Contains(err.Error(), "was deleted at") {
		t.Errorf("NegotiateCapability should explain the stale ID; got %v", err)
	}
}

// The other half of the observed failure: create + spawn batched in one
// message, so the spawn ran before any team existed. With no live team the
// error must spell out the ordering instead of a bare "not found".
func TestTeamNotFoundErr_NoLiveTeamsExplainsOrdering(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	defer m.Shutdown()

	_, err := m.SpawnTeammate("team-696c03", "ios-dev", "", nil)
	if err == nil {
		t.Fatal("spawning into an unknown team must fail")
	}
	msg := err.Error()
	for _, want := range []string{"no live teams", "team_create first", "cannot be batched with team_create"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error should contain %q; got:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "was deleted at") {
		t.Errorf("an ID never seen in this session must not be reported as deleted; got:\n%s", msg)
	}
}

func TestRememberDeletedTeam_IsBounded(t *testing.T) {
	m := NewManager(config.SwarmConfig{}, "sess-t", nil, nil, nil)
	defer m.Shutdown()

	var first string
	for i := 0; i < maxRememberedDeletedTeams+5; i++ {
		snap := m.CreateTeam("t", "")
		if i == 0 {
			first = snap.ID
		}
		if err := m.DeleteTeam(snap.ID); err != nil {
			t.Fatalf("DeleteTeam: %v", err)
		}
	}
	m.mu.Lock()
	n := len(m.deletedTeams)
	m.mu.Unlock()
	if n != maxRememberedDeletedTeams {
		t.Fatalf("deleted-team memory should be capped at %d, got %d", maxRememberedDeletedTeams, n)
	}
	m.mu.Lock()
	_, still := m.deletedTeams[first]
	m.mu.Unlock()
	if still {
		t.Fatal("oldest deleted-team entry should have been evicted (FIFO)")
	}
}
