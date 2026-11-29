package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/swarm"
)

type TeamCreateTool struct {
	Manager *swarm.Manager
}

func (t TeamCreateTool) Name() string { return "team_create" }
func (t TeamCreateTool) Description() string {
	return "Create a collaboration team. Teammates can be spawned to work on tasks in parallel. " +
		"Returns team info including ID. The ID only exists once this call has returned: spawn teammates in a LATER turn with that exact ID - " +
		"never batch teammate_spawn in the same message as team_create, and never reuse the ID of a team that was deleted."
}
func (t TeamCreateTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"name": {
			"type": "string",
			"description": "Team name (e.g., 'research-team', 'build-squad')"
		},
		"leader_id": {
			"type": "string",
			"description": "ID of the leader agent (defaults to current agent)"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"name",
		"description"
	]
}`)
}
func (t TeamCreateTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "team_create: swarm manager not available"}, nil
	}
	var args struct {
		Name     string `json:"name"`
		LeaderID string `json:"leader_id"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	if strings.TrimSpace(args.Name) == "" {
		return Result{IsError: true, Content: "name is required"}, nil
	}

	// #5867: unconfirmed session (fresh chat, no id yet) = no teams. The
	// manager would panic mid-loop and take the TUI down; an IsError result
	// lets the agent retry after the first message confirms the session.
	if t.Manager.SessionNamespace() == "" {
		return Result{IsError: true, Content: "session not confirmed yet: team tools unlock after the first message"}, nil
	}
	snap := t.Manager.CreateTeam(args.Name, args.LeaderID)
	out, _ := json.Marshal(snap)
	return Result{Content: string(out) + "\n"}, nil
}

type TeamDeleteTool struct {
	Manager *swarm.Manager
}

func (t TeamDeleteTool) Name() string { return "team_delete" }
func (t TeamDeleteTool) Description() string {
	return "Delete a team and shutdown all teammates. Destructive: teammates stop, team board removed. Use only when work is complete or user requests it."
}
func (t TeamDeleteTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"team_id": {
			"type": "string",
			"description": "Team ID to delete"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"team_id",
		"description"
	]
}`)
}
func (t TeamDeleteTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "team_delete: swarm manager not available"}, nil
	}
	var args struct {
		TeamID string `json:"team_id"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	if err := t.Manager.DeleteTeam(args.TeamID); err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	return Result{Content: fmt.Sprintf("Team %s deleted. Its ID is now invalid - create a new team for new work.\n", args.TeamID)}, nil
}

type TeammateSpawnTool struct {
	Manager *swarm.Manager
}

func (t TeammateSpawnTool) Name() string { return "teammate_spawn" }
func (t TeammateSpawnTool) Description() string {
	return "Spawn a teammate (worker agent) in a team with a persistent idle loop consuming inbox/board tasks. Spawn for parallel work or distinct roles; prefer swarm_task_create for tracked assignments. Each team holds at most 16 teammates (config: swarm.max_teammates_per_team). Delegation economics: each teammate re-reads context from scratch and adds coordination overhead - spawn only for genuinely independent parallel work, not for small tasks you can do yourself with local tools."
}
func (t TeammateSpawnTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"team_id": {
			"type": "string",
			"description": "Team ID exactly as returned by a COMPLETED team_create (or team_list) in an earlier turn. IDs of deleted teams are invalid; the error lists the live teams if this one is unknown."
		},
		"name": {
			"type": "string",
			"description": "Teammate name (e.g., 'researcher', 'coder', 'tester')"
		},
		"color": {
			"type": "string",
			"description": "ANSI color code for TUI display (e.g., '32' for green)"
		},
		"tools": {
			"type": "array",
			"items": {
				"type": "string"
			},
			"description": "Allowed tool names (defaults to all non-swarm tools)"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"team_id",
		"name",
		"description"
	]
}`)
}
func (t TeammateSpawnTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "teammate_spawn: swarm manager not available"}, nil
	}
	var args struct {
		TeamID string   `json:"team_id"`
		Name   string   `json:"name"`
		Color  string   `json:"color"`
		Tools  []string `json:"tools"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	if strings.TrimSpace(args.TeamID) == "" {
		return Result{IsError: true, Content: "team_id is required"}, nil
	}
	if strings.TrimSpace(args.Name) == "" {
		return Result{IsError: true, Content: "name is required"}, nil
	}

	snap, err := t.Manager.SpawnTeammate(args.TeamID, args.Name, args.Color, args.Tools)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	out, _ := json.Marshal(snap)
	return Result{Content: string(out) + "\n"}, nil
}

type TeammateListTool struct {
	Manager *swarm.Manager
}

func (t TeammateListTool) Name() string { return "teammate_list" }
func (t TeammateListTool) Description() string {
	return "List all teammates in a team with their status (idle/working/shutting_down)."
}
func (t TeammateListTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"team_id": {
			"type": "string",
			"description": "Team ID"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"team_id",
		"description"
	]
}`)
}
func (t TeammateListTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "teammate_list: swarm manager not available"}, nil
	}
	var args struct {
		TeamID string `json:"team_id"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}

	snap, ok := t.Manager.GetTeam(args.TeamID)
	if !ok {
		return Result{IsError: true, Content: t.Manager.TeamNotFoundErr(args.TeamID).Error()}, nil
	}
	if len(snap.Teammates) == 0 {
		return Result{Content: "No teammates.\n"}, nil
	}

	sort.Slice(snap.Teammates, func(i, j int) bool {
		return snap.Teammates[i].ID < snap.Teammates[j].ID
	})

	var sb strings.Builder
	for _, tm := range snap.Teammates {
		task := ""
		if tm.CurrentTask != "" {
			task = fmt.Sprintf(" — %s", tm.CurrentTask)
		}
		active := ""
		if !tm.LastActiveAt.IsZero() {
			active = fmt.Sprintf(" (last active %s)", tm.LastActiveAt.Format(time.RFC3339))
		}
		fmt.Fprintf(&sb, "- %s [%s] %s%s%s\n", tm.ID, tm.Status, tm.Name, task, active)
	}
	return Result{Content: sb.String()}, nil
}

type TeammateShutdownTool struct {
	Manager *swarm.Manager
}

func (t TeammateShutdownTool) Name() string { return "teammate_shutdown" }
func (t TeammateShutdownTool) Description() string {
	return "Shutdown a specific teammate, stopping all processing. Use when retiring that teammate, not for cancelling a single task."
}
func (t TeammateShutdownTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"team_id": {
			"type": "string",
			"description": "Team ID"
		},
		"teammate_id": {
			"type": "string",
			"description": "Teammate ID to shutdown"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"team_id",
		"teammate_id",
		"description"
	]
}`)
}
func (t TeammateShutdownTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "teammate_shutdown: swarm manager not available"}, nil
	}
	var args struct {
		TeamID     string `json:"team_id"`
		TeammateID string `json:"teammate_id"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	if err := t.Manager.ShutdownTeammate(args.TeamID, args.TeammateID); err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	return Result{Content: fmt.Sprintf("Teammate %s in team %s shut down.\n", args.TeammateID, args.TeamID)}, nil
}

type TeammateResultsTool struct {
	Manager *swarm.Manager
}

func (t TeammateResultsTool) Name() string { return "teammate_results" }
func (t TeammateResultsTool) Description() string {
	return "Collect teammate outputs for a team. Returns each teammate's latest completed output only; results are not a queue, are not cleared after reading, and later work overwrites the previous result. " +
		"Use this after send_message or swarm_task_create to check whether teammate work has produced output. If no result is available yet, the teammate may still be working — try again later. " +
		"Use swarm_task_list for tracked board status and teammate_list for current idle/working state. Optionally specify teammate_id to get one teammate's latest result."
}
func (t TeammateResultsTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"team_id": {
			"type": "string",
			"description": "Team ID"
		},
		"teammate_id": {
			"type": "string",
			"description": "Optional: get only this teammate's latest completed output. This is not a history queue and is not cleared after reading."
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"team_id",
		"description"
	]
}`)
}
func (t TeammateResultsTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "teammate_results: swarm manager not available"}, nil
	}
	var args struct {
		TeamID     string `json:"team_id"`
		TeammateID string `json:"teammate_id"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}

	if args.TeammateID != "" {
		// #dup-report fix: prefer the per-task archived result (what THIS
		// task actually produced) over the teammate's session-level last
		// output, which any later unrelated work overwrites. Fall back to
		// the legacy session result when no board archive exists.
		if taskID, taskResult, ok := t.Manager.GetTeammateTaskResult(args.TeamID, args.TeammateID); ok {
			return Result{Content: fmt.Sprintf("Result from %s (task %s, archived):\n%s\n", args.TeammateID, taskID, taskResult)}, nil
		}
		result, ok := t.Manager.GetTeammateResult(args.TeamID, args.TeammateID)
		if !ok {
			return Result{Content: fmt.Sprintf("No result available for teammate %s.\n", args.TeammateID)}, nil
		}
		return Result{Content: fmt.Sprintf("Result from %s:\n%s\n", args.TeammateID, result)}, nil
	}

	results := t.Manager.GetTeamResults(args.TeamID)
	if len(results) == 0 {
		return Result{Content: "No results available from any teammate yet.\n"}, nil
	}

	team, ok := t.Manager.GetTeam(args.TeamID)
	if !ok {
		return Result{IsError: true, Content: t.Manager.TeamNotFoundErr(args.TeamID).Error()}, nil
	}

	names := make(map[string]string)
	lastActive := make(map[string]time.Time)
	for _, tm := range team.Teammates {
		names[tm.ID] = tm.Name
		lastActive[tm.ID] = tm.LastActiveAt
	}

	ids := make([]string, 0, len(results))
	for id := range results {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Results from %d teammate(s):\n\n", len(ids)))
	for _, id := range ids {
		name := names[id]
		if name == "" {
			name = id
		}
		active := ""
		if la := lastActive[id]; !la.IsZero() {
			active = fmt.Sprintf(", last active %s", la.Format(time.RFC3339))
		}
		fmt.Fprintf(&sb, "─── %s (%s%s) ───\n%s\n\n", name, id, active, results[id])
	}
	return Result{Content: sb.String()}, nil
}
