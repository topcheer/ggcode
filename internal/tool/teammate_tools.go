package tool

// TeammateDeniedTools is the single source of truth for tools a swarm
// teammate must never hold, no matter what allowed_tools says. It used to be
// duplicated (and drift) between the CLI and desktop tool builders.
//
// Why each group:
//   - no interactive user, no nested agents, no session-scoped control:
//     ask_user / spawn_agent-family / best_of_n / workflow_run /
//     use_namedagent / create-namedagent family / delegate / wait_agent /
//     list_agents / cancel_agent / switch_mode / restart / config / im /
//     compact_context / team lifecycle / teammate_spawn / teammate_shutdown /
//     remember_refusal / forget_refusal (the session's refusal rules are the
//     user's to set and to lift; a teammate holds a read-only copy)
//     (teammate_list stays: read-only roster, needed to address peers)
//   - leader-seat identity: lanchat (#5917), a2a_remote / a2a_send_task
//     (they act as this workspace's leader toward other instances)
//   - leader-only review + inbox: team_review_* / leader_inbox
//   - delivery/workspace control and cross-agent observation: trial_fork,
//     the worktree tools (enter/exit/merge_worktree), subagent_context and
//     task_output - a teammate owns its own seat, not the parent's session
//     or another agent's run.
//   - the Room / fleet / Board tools of the main agents (peer-agents design
//     3.4, tasks #14 / #15): room_say / room_history / room_subscribe /
//     agent_spawn / agent_close / fleet_summary / session_search / plan_create /
//     plan_list / task_assign / task_take / task_start / task_decline /
//     task_done / task_progress / task_accept / peer_ask / peer_context, and
//     the file claims claim_files / release_files / file_claims - a
//     teammate never posts, subscribes, spawns or closes in the Room, never
//     plans, assigns, takes or accepts work on the shared Board, never asks a
//     peer or reads its context, nor picks sessions for a spawn. They are
//     SubAgentBlocked too; TeammateRegistry filters by this list only, so
//     the names must be here as well.
var TeammateDeniedTools = []string{
	"ask_user",
	"compact_context",
	"remember_refusal",
	"forget_refusal",
	"spawn_agent",
	"best_of_n",
	"workflow_run",
	"use_namedagent",
	"create_namedagent",
	"list_namedagent",
	"delete_namedagent",
	"delegate",
	"wait_agent",
	"list_agents",
	"cancel_agent",
	"switch_mode",
	"restart",
	"config",
	"im",
	"enter_plan_mode",
	"exit_plan_mode",

	"teammate_spawn",
	"teammate_shutdown",
	"team_create",
	"team_delete",
	"team_restore",
	"team_list",
	"team_review_digest",
	"team_review_decide",
	"leader_inbox",

	"trial_fork",
	"enter_worktree",
	"exit_worktree",
	"worktree_gc",
	"merge_worktree",
	"subagent_context",
	"task_output",

	"lanchat",
	"a2a_remote",
	"a2a_send_task",

	"room_say",
	"room_history",
	"room_subscribe",
	"agent_spawn",
	"agent_close",
	"fleet_summary",
	"session_search",
	"claim_files",
	"release_files",
	"file_claims",
	"plan_create",
	"plan_list",
	"task_assign",
	"task_take",
	"task_start",
	"task_decline",
	"task_done",
	"task_progress",
	"task_accept",
	"peer_ask",
	"peer_context",
}

// TeammateRegistry clones src into the tool set a teammate may use: every
// tool in TeammateDeniedTools is removed first, then - when allowedTools is
// non-empty - everything not named in it is removed as well (allowlist).
// An empty allowedTools means "inherits the full (denied-filtered) surface",
// matching Teammate.AllowedTools semantics.
func TeammateRegistry(src *Registry, allowedTools []string) *Registry {
	if src == nil {
		return nil
	}
	cloned := src.Clone()
	for _, name := range TeammateDeniedTools {
		cloned.Unregister(name)
	}
	if len(allowedTools) > 0 {
		for _, name := range cloned.ToolNames() {
			if !sliceContains(allowedTools, name) {
				cloned.Unregister(name)
			}
		}
	}
	return cloned
}
