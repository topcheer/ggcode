package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/util"
)

type SwarmTaskCreateTool struct {
	Manager *swarm.Manager
}

func (t SwarmTaskCreateTool) Name() string { return "swarm_task_create" }
func (t SwarmTaskCreateTool) Description() string {
	return "Create a task on a team's shared task board for coordinated, handoff-ready work. Set assignee to deliver directly to a teammate's inbox (do not also call swarm_task_claim). Leave assignee empty only when no specific teammate is known. Do not duplicate existing tracked tasks or use send_message to repeat an assigned task."
}
func (t SwarmTaskCreateTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"team_id": {
			"type": "string",
			"description": "Team ID"
		},
		"subject": {
			"type": "string",
			"description": "Brief actionable title"
		},
		"description": {
			"type": "string",
			"description": "Detailed requirements, structured as a task contract: input boundaries (files/scope), constraints, acceptance criteria (verifiable Done checks), and the evidence to return"
		},
		"assignee": {
			"type": "string",
			"description": "The teammate ID to assign this task to (e.g. tm-2). STRONGLY RECOMMENDED when you know the owner. If set, the task is direct-delivered to that teammate's inbox; do not also call swarm_task_claim. Leave empty only when no specific teammate can be determined."
		},
		"depends_on": {
			"type": "array",
			"items": {"type": "string"},
			"description": "Optional task IDs that must be approved before this task can be claimed or delivered. Creates a dependency edge on the board; claiming is rejected while any dependency is not approved (legacy completed counts as approved). Pending-review/rework tasks keep dependents blocked; the board unblocks automatically on approve. Cyclic dependencies are rejected."
		}
	},
	"required": [
		"team_id",
		"subject",
		"description"
	]
}`)
}
func (t SwarmTaskCreateTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "swarm_task_create: swarm manager not available"}, nil
	}
	var args struct {
		TeamID      string   `json:"team_id"`
		Subject     string   `json:"subject"`
		Description string   `json:"description"`
		Assignee    string   `json:"assignee"`
		DependsOn   []string `json:"depends_on"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	if strings.TrimSpace(args.Subject) == "" {
		return Result{IsError: true, Content: "subject is required"}, nil
	}

	tm, err := t.Manager.EnsureTaskManager(args.TeamID)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}

	metadata := map[string]string{}
	if args.Assignee != "" {

		team, ok := t.Manager.GetTeam(args.TeamID)
		if !ok {
			return Result{IsError: true, Content: t.Manager.TeamNotFoundErr(args.TeamID).Error()}, nil
		}
		found := false
		for _, tmSnap := range team.Teammates {
			if tmSnap.ID == args.Assignee {
				found = true
				break
			}
		}
		if !found {
			ids := make([]string, 0, len(team.Teammates))
			for _, tmSnap := range team.Teammates {
				ids = append(ids, tmSnap.ID)
			}
			return Result{IsError: true, Content: fmt.Sprintf(
				"assignee %q is not a teammate ID of team %q (have: %v) - the idle runner matches assignees by ID only, so this task would never run",
				args.Assignee, args.TeamID, ids)}, nil
		}
		metadata["assignee"] = args.Assignee
	}

	created := tm.Create(args.Subject, args.Description, "", metadata)

	if len(args.DependsOn) > 0 {
		if _, err := tm.Update(created.ID, task.UpdateOptions{AddBlockedBy: args.DependsOn}); err != nil {

			tm.Delete(created.ID)
			t.Manager.EmitBoardUpdated(args.TeamID)
			return Result{IsError: true, Content: fmt.Sprintf("depends_on rejected (task not created): %v", err)}, nil
		}
	}
	t.Manager.EmitBoardUpdated(args.TeamID)

	if args.Assignee != "" && len(unmetDependencies(tm, created.ID)) == 0 {
		prompt := formatTaskPrompt(created)
		err := t.Manager.SendToTeammate(args.TeamID, args.Assignee, swarm.MailMessage{
			From:    "leader",
			Content: prompt,
			Type:    "task",
			TaskID:  created.ID,
		})
		if err != nil {

			// #5748: delivery warning rides as a "note" field, not a raw
			// suffix after the task JSON.
			content, cErr := jsonContentWithNote(created, fmt.Sprintf("Warning: could not deliver to %q: %v (task stays on board for polling)", args.Assignee, err))
			if cErr != nil {
				return Result{IsError: true, Content: fmt.Sprintf("swarm_task_create: %v", cErr)}, nil
			}
			return Result{Content: content}, nil
		}
	}

	if args.Assignee == "" && len(unmetDependencies(tm, created.ID)) == 0 {
		t.Manager.NotifyIdleRunners(args.TeamID)
	}
	if unmet := unmetDependencies(tm, created.ID); len(unmet) > 0 {
		// #5748: blocked-state note rides as a "note" field, not a raw
		// suffix after the task JSON.
		content, cErr := jsonContentWithNote(created, fmt.Sprintf("Note: task is blocked by uncompleted dependencies %v; it stays on the board and cannot be claimed or delivered until they complete.", unmet))
		if cErr != nil {
			return Result{IsError: true, Content: fmt.Sprintf("swarm_task_create: %v", cErr)}, nil
		}
		return Result{Content: content}, nil
	}

	out, _ := json.Marshal(created)
	return Result{Content: string(out) + "\n"}, nil
}

func formatTaskPrompt(tk task.Task) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Task: %s\n", tk.Subject))
	if tk.Description != "" {
		sb.WriteString(fmt.Sprintf("Description: %s\n", tk.Description))
	}
	sb.WriteString("\nComplete this task now.")
	sb.WriteString("\nBefore finishing, verify your result against the task's acceptance criteria and state the evidence (tests run, files changed).")
	sb.WriteString("\nIf this task reached you by direct assignment, start it directly and do not re-claim it from the board first.")
	sb.WriteString("\nBefore creating any new follow-up task, check whether related work is already tracked so you avoid duplicate effort.")
	sb.WriteString("\nIf you need help or discover specialized follow-up work, send one targeted request or create one clear handoff task with enough context.")
	sb.WriteString("\nReturn the final result with evidence (tests run, files changed). A successful run is a delivery: the teammate runner records it as pending_review, and the leader reviews it by task_id before dependent work may start. The teammate runner will update the task board when you finish.")
	return sb.String()
}

func unmetDependencies(tm *task.Manager, taskID string) []string {
	tk, ok := tm.Get(taskID)
	if !ok {
		return nil
	}
	var unmet []string
	for _, depID := range tk.BlockedBy {
		dep, ok := tm.Get(depID)
		if !ok {
			unmet = append(unmet, depID)
			continue
		}
		// Review gate: only accepted work (approved / legacy completed)
		// unblocks dependents, and a permanently parked blocker never does.
		if !task.IsAcceptedStatus(dep.Status) {
			unmet = append(unmet, depID)
			continue
		}
		if _, parked := dep.Metadata["permanent_error"]; parked {
			unmet = append(unmet, depID)
		}
	}
	return unmet
}

type SwarmTaskListTool struct {
	Manager *swarm.Manager
}

func (t SwarmTaskListTool) Name() string { return "swarm_task_list" }
func (t SwarmTaskListTool) Description() string {
	return "List all tasks on a team's shared task board."
}
func (t SwarmTaskListTool) Parameters() json.RawMessage {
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
func (t SwarmTaskListTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "swarm_task_list: swarm manager not available"}, nil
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
	if snap.TaskCount == 0 {
		return Result{Content: "No tasks.\n"}, nil
	}

	tm, err := t.Manager.EnsureTaskManager(args.TeamID)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}

	tasks := tm.List()
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })

	var sb strings.Builder
	for _, tk := range tasks {
		owner := tk.Metadata["assignee"]
		if owner == "" {
			owner = tk.Owner
		}
		ownerSuffix := ""
		if owner != "" {
			ownerSuffix = fmt.Sprintf(" → %s", owner)
		}
		blockedSuffix := ""
		if unmet := unmetDependencies(tm, tk.ID); len(unmet) > 0 {
			blockedSuffix = fmt.Sprintf(" (blocked by: %s)", strings.Join(unmet, ", "))
		}
		fmt.Fprintf(&sb, "- %s [%s] %s%s%s\n", tk.ID, tk.Status, tk.Subject, ownerSuffix, blockedSuffix)
	}
	return Result{Content: sb.String()}, nil
}

type SwarmTaskClaimTool struct {
	Manager *swarm.Manager
}

func (t SwarmTaskClaimTool) Name() string { return "swarm_task_claim" }
func (t SwarmTaskClaimTool) Description() string {
	return "Claim (start working on) an unassigned pending task on the team's task board. Use this only when a teammate is explicitly taking ownership of a pending board task. Do not call this for tasks that were created with an assignee, because those are direct-delivered to the teammate inbox."
}
func (t SwarmTaskClaimTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"team_id": {
			"type": "string",
			"description": "Team ID"
		},
		"task_id": {
			"type": "string",
			"description": "Task ID to claim"
		},
		"owner": {
			"type": "string",
			"description": "Teammate ID claiming the task"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"team_id",
		"task_id",
		"owner",
		"description"
	]
}`)
}
func (t SwarmTaskClaimTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "swarm_task_claim: swarm manager not available"}, nil
	}
	var args struct {
		TeamID string `json:"team_id"`
		TaskID string `json:"task_id"`
		Owner  string `json:"owner"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}

	tm, err := t.Manager.EnsureTaskManager(args.TeamID)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}

	if existing, ok := tm.Get(args.TaskID); ok {
		if assignee := existing.Metadata["assignee"]; assignee != "" && assignee != args.Owner {
			return Result{IsError: true, Content: fmt.Sprintf(
				"task %s is directly assigned to %s (direct-delivered to their inbox); do not claim it",
				args.TaskID, assignee)}, nil
		}
		if unmet := unmetDependencies(tm, args.TaskID); len(unmet) > 0 {
			return Result{IsError: true, Content: fmt.Sprintf(
				"task %s is blocked by uncompleted dependencies: %v - complete those first (the board unblocks automatically when they complete)",
				args.TaskID, unmet)}, nil
		}
	}

	updated, err := t.Manager.ClaimTaskSingleWinner(args.TeamID, args.TaskID, args.Owner)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	t.Manager.EmitBoardUpdated(args.TeamID)
	out, _ := json.Marshal(updated)
	return Result{Content: string(out) + "\n"}, nil
}

type SwarmTaskCompleteTool struct {
	Manager *swarm.Manager
}

func (t SwarmTaskCompleteTool) Name() string { return "swarm_task_complete" }
func (t SwarmTaskCompleteTool) Description() string {
	return "Mark a task on the team's task board complete. A teammate (actor tm-*) may complete only its OWN in_progress task: that is a delivery, and the task moves to pending_review for the leader's verdict. The leader/main may complete a pending or in_progress task, which accepts it directly as approved. Already accepted, changes-requested, or pending_review tasks are rejected (review those with team_review_decide). This updates board state only; it does not stop a running teammate or retrieve output. Use teammate_results to read the teammate's latest delivered output."
}
func (t SwarmTaskCompleteTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"team_id": {
			"type": "string",
			"description": "Team ID"
		},
		"task_id": {
			"type": "string",
			"description": "Task ID to complete"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"team_id",
		"task_id",
		"description"
	]
}`)
}
func (t SwarmTaskCompleteTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "swarm_task_complete: swarm manager not available"}, nil
	}
	var args struct {
		TeamID string `json:"team_id"`
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}

	tm, err := t.Manager.EnsureTaskManager(args.TeamID)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}

	cur, ok := tm.Get(args.TaskID)
	if !ok {
		return Result{IsError: true, Content: fmt.Sprintf("task %s not found", args.TaskID)}, nil
	}

	actor := util.ActorFromContext(ctx)
	if strings.HasPrefix(actor, "tm-") {
		// Teammate delivery: own in_progress task only, and it is NOT
		// acceptance. The leader reviews it by task_id.
		if cur.Owner != actor {
			return Result{IsError: true, Content: fmt.Sprintf(
				"teammate %s cannot complete task %s: it is owned by %q - only the owner delivers its own task",
				actor, cur.ID, cur.Owner)}, nil
		}
		if cur.Status != task.StatusInProgress {
			if task.IsAwaitingReview(cur.Status) || task.IsAcceptedStatus(cur.Status) {
				return Result{IsError: true, Content: fmt.Sprintf(
					"task %s is already %s (owner %q) - nothing to deliver", cur.ID, cur.Status, cur.Owner)}, nil
			}
			return Result{IsError: true, Content: fmt.Sprintf(
				"teammate %s can only complete its own in_progress task; task %s is %s - claim it first with swarm_task_claim",
				actor, cur.ID, cur.Status)}, nil
		}
		expected := task.StatusInProgress
		pendingReview := task.StatusPendingReview
		updated, uerr := tm.Update(args.TaskID, task.UpdateOptions{
			ExpectedStatus: &expected,
			Status:         &pendingReview,
			Metadata:       map[string]string{"review_state": "pending_review"},
		})
		if uerr != nil {
			return Result{IsError: true, Content: uerr.Error()}, nil
		}
		t.Manager.EmitBoardUpdated(args.TeamID)
		return Result{Content: fmt.Sprintf("Task %s delivered by %s; pending review.\n", updated.ID, actor)}, nil
	}

	// Leader/main: explicit acceptance. Pending or in_progress work can be
	// accepted directly; a delivery already in review must go through
	// team_review_decide (which records the verdict per task).
	if task.IsAcceptedStatus(cur.Status) {
		return Result{IsError: true, Content: fmt.Sprintf("task %s is already %s (owner %q)", cur.ID, cur.Status, cur.Owner)}, nil
	}
	if task.IsAwaitingReview(cur.Status) {
		return Result{IsError: true, Content: fmt.Sprintf(
			"task %s is pending_review - decide it with team_review_decide{team_id, task_id, verdict}", cur.ID)}, nil
	}
	if cur.Status != task.StatusPending && cur.Status != task.StatusInProgress {
		return Result{IsError: true, Content: fmt.Sprintf(
			"task %s is %s; cannot complete it from this state", cur.ID, cur.Status)}, nil
	}
	reviewer := actor
	if reviewer == "" {
		reviewer = "leader"
	}
	expected := cur.Status
	approved := task.StatusApproved
	updated, uerr := tm.Update(args.TaskID, task.UpdateOptions{
		ExpectedStatus: &expected,
		Status:         &approved,
		Metadata: map[string]string{
			"reviewed_by": reviewer,
			"reviewed_at": time.Now().UTC().Format(time.RFC3339),
		},
		RemoveMetadata: []string{"permanent_error", "review_state"},
	})
	if uerr != nil {
		return Result{IsError: true, Content: uerr.Error()}, nil
	}
	t.Manager.EmitBoardUpdated(args.TeamID)
	return Result{Content: fmt.Sprintf("Task %s approved (explicit leader acceptance by %s).\n", updated.ID, reviewer)}, nil
}
