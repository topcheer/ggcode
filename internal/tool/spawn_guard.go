package tool

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/subagent"
)

// syntheticSpawnError converts a synthetic (rejected) spawn ID - sa-limit-*,
// sa-budget-*, sa-shutdown-* - into an error carrying the manager's rejection
// reason. It returns nil for a normal spawn ID, so a spawn entrypoint can gate
// its goroutine and worktree setup on it. Manager.Spawn records the rejected
// spawn as a failed agent, so the reason stays queryable through Snapshot; a
// missing agent degrades to a generic message instead of a silent success.
func syntheticSpawnError(mgr *subagent.Manager, id string) error {
	if mgr == nil || !subagent.IsSyntheticID(id) {
		return nil
	}
	reason := ""
	if snap, ok := mgr.Snapshot(id); ok {
		reason = strings.TrimSpace(snap.Error)
	}
	if reason == "" {
		reason = "the sub-agent manager rejected the spawn (no reason recorded)"
	}
	return fmt.Errorf("sub-agent spawn rejected (%s): %s", id, reason)
}

// activeDuplicateError checks for an already pending/running sub-agent with
// the exact same effective task and description. Terminal agents never match,
// so a finished task can be spawned again. The error is actionable: it names
// the existing agent ID and the follow-up tools instead of starting a second
// parallel run of the same work.
func activeDuplicateError(mgr *subagent.Manager, task, description string) error {
	if mgr == nil {
		return nil
	}
	sa, ok := mgr.FindActiveByTask(task, description)
	if !ok || sa == nil {
		return nil
	}
	status := sa.CurrentStatus()
	return fmt.Errorf(
		"a sub-agent with this exact task and description is already %s (agent_id: %s). Do not spawn a duplicate: use wait_agent with agent_id %q to wait for it, task_output with agent_id %q to read its result, or send_message to add context. Wait for it to finish (or cancel_agent it) before spawning the same task again.",
		status, sa.ID, sa.ID, sa.ID)
}
