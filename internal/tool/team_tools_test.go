package tool

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/swarm"
)

func swarmTestManager(t *testing.T) *swarm.Manager {
	t.Helper()
	mgr := swarm.NewManager(
		config.SwarmConfig{},
		"sess-t",
		nil,
		nil,
		nil,
	)
	// Every tool test shares the "sess-t" namespace: without its own board
	// root they all persisted into the real config dir, and team_list's
	// persisted scan (fixed to actually read the namespace) listed every
	// earlier test's team as persisted-not-restored.
	mgr.BoardRoot = filepath.Join(t.TempDir(), "boards")
	// Registered after the TempDir so it runs before its removal (LIFO):
	// Shutdown waits for the teammate loops, whose last writes into the
	// board root otherwise raced the cleanup ("directory not empty").
	t.Cleanup(mgr.Shutdown)
	return mgr
}

func TestTeamCreateTool(t *testing.T) {
	mgr := swarmTestManager(t)
	tool := TeamCreateTool{Manager: mgr}

	input, _ := json.Marshal(map[string]string{
		"name":      "build-squad",
		"leader_id": "agent-1",
	})
	result, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}
	if result.Content == "" {
		t.Error("expected content")
	}
}

func TestTeamCreateTool_EmptyName(t *testing.T) {
	mgr := swarmTestManager(t)
	tool := TeamCreateTool{Manager: mgr}

	input, _ := json.Marshal(map[string]string{"name": "   "})
	result, _ := tool.Execute(context.Background(), input)
	if !result.IsError {
		t.Error("expected error for empty name")
	}
}

func TestTeamCreateTool_InvalidJSON(t *testing.T) {
	mgr := swarmTestManager(t)
	tool := TeamCreateTool{Manager: mgr}

	result, _ := tool.Execute(context.Background(), json.RawMessage(`{invalid}`))
	if !result.IsError {
		t.Error("expected error for invalid JSON")
	}
}

func TestTeamDeleteTool(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("test", "leader")

	tool := TeamDeleteTool{Manager: mgr}
	input, _ := json.Marshal(map[string]string{"team_id": team.ID})

	result, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}
}

func TestTeamDeleteTool_NotFound(t *testing.T) {
	mgr := swarmTestManager(t)
	tool := TeamDeleteTool{Manager: mgr}

	input, _ := json.Marshal(map[string]string{"team_id": "nonexistent"})
	result, _ := tool.Execute(context.Background(), input)
	if !result.IsError {
		t.Error("expected error for nonexistent team")
	}
}

func TestTeammateSpawnTool(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("test", "leader")

	tool := TeammateSpawnTool{Manager: mgr}
	input, _ := json.Marshal(map[string]interface{}{
		"team_id": team.ID,
		"name":    "researcher",
		"color":   "32",
	})

	result, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}
}

func TestTeammateSpawnTool_MissingName(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("test", "leader")

	tool := TeammateSpawnTool{Manager: mgr}
	input, _ := json.Marshal(map[string]interface{}{
		"team_id": team.ID,
	})

	result, _ := tool.Execute(context.Background(), input)
	if !result.IsError {
		t.Error("expected error for missing name")
	}
}

func TestTeammateSpawnTool_TeamNotFound(t *testing.T) {
	mgr := swarmTestManager(t)
	tool := TeammateSpawnTool{Manager: mgr}

	input, _ := json.Marshal(map[string]interface{}{
		"team_id": "nonexistent",
		"name":    "researcher",
	})

	result, _ := tool.Execute(context.Background(), input)
	if !result.IsError {
		t.Error("expected error for nonexistent team")
	}
}

func TestTeammateListTool(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("test", "leader")
	mgr.SpawnTeammate(team.ID, "researcher", "32", nil)

	tool := TeammateListTool{Manager: mgr}
	input, _ := json.Marshal(map[string]string{"team_id": team.ID})

	result, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}
	if result.Content == "" {
		t.Error("expected content")
	}
}

func TestTeammateListTool_Empty(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("test", "leader")

	tool := TeammateListTool{Manager: mgr}
	input, _ := json.Marshal(map[string]string{"team_id": team.ID})

	result, _ := tool.Execute(context.Background(), input)
	if result.Content != "No teammates.\n" {
		t.Errorf("expected 'No teammates.', got %q", result.Content)
	}
}

func TestTeammateShutdownTool(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("test", "leader")
	tm, _ := mgr.SpawnTeammate(team.ID, "researcher", "", nil)

	tool := TeammateShutdownTool{Manager: mgr}
	input, _ := json.Marshal(map[string]string{
		"team_id":     team.ID,
		"teammate_id": tm.ID,
	})

	result, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.Content)
	}
}

func TestTeammateShutdownTool_NotFound(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("test", "leader")

	tool := TeammateShutdownTool{Manager: mgr}
	input, _ := json.Marshal(map[string]string{
		"team_id":     team.ID,
		"teammate_id": "nonexistent",
	})

	result, _ := tool.Execute(context.Background(), input)
	if !result.IsError {
		t.Error("expected error for nonexistent teammate")
	}
}

func TestTeamToolDescriptionsClarifyTeammateLifecycleAndResults(t *testing.T) {
	deleteDesc := TeamDeleteTool{}.Description()
	for _, want := range []string{"Destructive", "team board removed", "user requests it"} {
		if !strings.Contains(deleteDesc, want) {
			t.Fatalf("team_delete description should mention %q, got %q", want, deleteDesc)
		}
	}

	spawnDesc := TeammateSpawnTool{}.Description()
	for _, want := range []string{"persistent idle loop", "parallel work", "distinct role", "swarm_task_create", "parallel work", "coordination overhead"} {
		if !strings.Contains(spawnDesc, want) {
			t.Fatalf("teammate_spawn description should mention %q, got %q", want, spawnDesc)
		}
	}

	shutdownDesc := TeammateShutdownTool{}.Description()
	for _, want := range []string{"stopping all processing", "not for cancelling a single task", "retiring that teammate"} {
		if !strings.Contains(shutdownDesc, want) {
			t.Fatalf("teammate_shutdown description should mention %q, got %q", want, shutdownDesc)
		}
	}

	resultsDesc := TeammateResultsTool{}.Description()
	for _, want := range []string{"latest completed output only", "not a queue", "not cleared after reading", "swarm_task_list", "teammate_list"} {
		if !strings.Contains(resultsDesc, want) {
			t.Fatalf("teammate_results description should mention %q, got %q", want, resultsDesc)
		}
	}
	params := string(TeammateResultsTool{}.Parameters())
	if !strings.Contains(params, "not a history queue") || !strings.Contains(params, "not cleared after reading") {
		t.Fatalf("teammate_results teammate_id schema should clarify latest-result semantics: %s", params)
	}
}

func TestTeammateSpawnDescriptionDocumentsLimit(t *testing.T) {
	desc := TeammateSpawnTool{}.Description()
	if !strings.Contains(desc, "16 teammates") {
		t.Errorf("teammate_spawn description must document the 16-per-team limit, got: %s", desc)
	}
}

// Production repro: team_create + 3x teammate_spawn batched in ONE model
// message, the spawns carrying the ID of a team deleted hours earlier. The
// tool result must tell the model which team IS live so the retry is right.
func TestTeammateSpawnTool_StaleTeamIDResultListsLiveTeam(t *testing.T) {
	mgr := swarmTestManager(t)
	old := mgr.CreateTeam("read-file-vision", "")
	if err := mgr.DeleteTeam(old.ID); err != nil {
		t.Fatalf("DeleteTeam: %v", err)
	}
	fresh := mgr.CreateTeam("delete-account", "")

	spawn := TeammateSpawnTool{Manager: mgr}
	input, _ := json.Marshal(map[string]string{"team_id": old.ID, "name": "ios-dev"})
	result, err := spawn.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.IsError {
		t.Fatal("spawning into a deleted team must be an error result")
	}
	for _, want := range []string{"was deleted at", "live teams: " + fresh.ID, "did you mean " + fresh.ID} {
		if !strings.Contains(result.Content, want) {
			t.Errorf("result should contain %q; got:\n%s", want, result.Content)
		}
	}

	list := TeammateListTool{Manager: mgr}
	input, _ = json.Marshal(map[string]string{"team_id": old.ID})
	result, err = list.Execute(context.Background(), input)
	if err != nil || !result.IsError || !strings.Contains(result.Content, "did you mean "+fresh.ID) {
		t.Errorf("teammate_list should point at the live team; got err=%v result=%q", err, result.Content)
	}

	del := TeamDeleteTool{Manager: mgr}
	input, _ = json.Marshal(map[string]string{"team_id": fresh.ID})
	result, err = del.Execute(context.Background(), input)
	if err != nil || result.IsError || !strings.Contains(result.Content, "Its ID is now invalid") {
		t.Errorf("team_delete should state the ID is invalid; got err=%v result=%q", err, result.Content)
	}
}

func TestTeamCreateTool_DescriptionForbidsBatchingSpawn(t *testing.T) {
	d := TeamCreateTool{}.Description()
	for _, want := range []string{"LATER turn", "never batch teammate_spawn", "deleted"} {
		if !strings.Contains(d, want) {
			t.Errorf("team_create description should contain %q", want)
		}
	}
	p := string(TeammateSpawnTool{}.Parameters())
	if !strings.Contains(p, "COMPLETED team_create") || !strings.Contains(p, "IDs of deleted teams are invalid") {
		t.Errorf("teammate_spawn team_id description should state the ordering and single-use rule; got:\n%s", p)
	}
}
