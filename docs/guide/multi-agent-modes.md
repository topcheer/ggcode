# Multi-Agent Execution Modes

ggcode has several mechanisms for delegating work to independent agents; they differ in lifetime, tool access and workspace.

| | Sub-agent (`spawn_agent`) | Swarm teammate (`teammate_spawn`) | Peer agent (`agent_spawn`, Room) |
|---|---|---|---|
| Lifetime | One task, then exits | Idle loop, many tasks, survives restarts | Main agent with its own session |
| Tool registry | Snapshot at spawn time | Clone rebuilt per teammate | Full runtime |
| Workspace | Parent's cwd, or an isolated git worktree (`isolation: "worktree"`) | Parent's cwd | Its own workspace (fresh worktree by default) and model |

Peer agents are described in [peer-agents.md](peer-agents.md); this page covers sub-agents, `best_of_n` / `workflow_run`, swarm teammates, the worker-to-leader report channel and the goal tools.

## Sub-agent

**Code**: `internal/subagent/`, `internal/tool/spawn_agent.go`. **Spawned by**: `spawn_agent`, `use_namedagent`, fork-mode `skill` runs.

### Tool access

Tools are the main agent's registry cloned at spawn time, minus `tool.BlockSubAgentTools`:

| Tool category | Available? | Notes |
|---|---|---|
| Built-in (`read_file`, `run_command`, ...), `skill` | Yes | Shared instances |
| MCP tools | Only those registered at spawn time | Servers connecting later are not available |
| Agent tools (`spawn_agent`, `best_of_n`, `workflow_run`, `wait_agent`, `list_agents`, `cancel_agent`) | No | Static deny list |
| Session-control / delivery tools | No | `ask_user`, `compact_context`, `set_goal`, refusal-rule tools, team/teammate tools, `swarm_task_*`, `leader_inbox`, `send_message`, `lanchat`, `a2a_remote`, `a2a_send_task`, and every tool marked `SubAgentBlockedTool` (`switch_mode`, `restart`, `config`, `im`, `delegate`, named-agent tools, `trial_fork`, worktree/merge/`worktree_gc`, `subagent_context`, `task_output`, plan-mode tools, the Room/fleet tools) |

### Permission and tool boundary

Every local child (`spawn_agent`, `use_namedagent`, a fork-mode skill, `trial_fork`) inherits the parent's `PermissionPolicy` snapshot at spawn time but not its approval handler: a call the inherited policy marks `Ask` fails closed with a "no approval handler" denial. A mode switch in the parent does not rewrite an existing child; spawn a new one. `internal/tool/subagent_boundary_test.go` audits the builtin registry (a tool neither marked nor classified child-safe fails the test). Fork-mode skills are rejected for a `sa-*` / `tm-*` actor - a fork would spawn a private agent outside the boundary - and still load inline.

Named agent templates live at `~/.ggcode/subagents/<workspace-hash>/<name>.json` (`version: 1`; older files load as version 1 and are upgraded on the next save). `create_namedagent` / `delete_namedagent` serialize through `<dir>/.lock` (`O_EXCL`, 50 ms retry, 2 s timeout, 30 s stale reclaim). A template with a non-empty `mcp_servers` list gets only those servers' `mcp__<server>__*` tools (empty = no filter; `list_namedagent` prints it). Each `use_namedagent` call is a fresh session; `model` overrides the model for that run.

A2A full-task children follow the same contract (inherited policy, registry through `tool.BlockSubAgentTools`); a host with no policy refuses the task.

### Workspace and worktree isolation

By default the sub-agent works in the parent's directory. `isolation: "worktree"` cuts a fresh git worktree:

- Created under `<repo>/.ggcode/worktrees/agent-<id>-<timestamp>-<rand>` on a branch of the same name, from the parent's current `HEAD` (local commits visible, uncommitted changes not; an unborn `HEAD` falls back to `origin/main`, `main`, `master`, and the output names the ref). A failed creation rejects the spawn. The spawn result and `wait_agent` / `list_agents` snapshots report the worktree path, dirty state and last commit.
- **Auto-commit on completion**: when the run ends (any outcome) a dirty worktree is staged (`git add -A`) and committed as `subagent <id>: <task summary>` with `--no-verify`; a clean tree produces no commit, nothing is pushed, and a failed auto-commit does not fail the run (`wait_agent` reports the dirty tree).
- `merge_worktree` brings the branch back: `action=merge` (default) merges and a clean merge auto-finalizes; conflicts return a structured arbitration report (conflict regions and both sides' commit intents) and keep the merge state for `edit_file`, then `action=finalize` (optionally gated by `verify_command`). `action=abort` rolls back; the branch is never deleted.
- Worktrees and branches are kept. `worktree_gc` removes `<repo>/.ggcode/worktrees/agent-*` that are older than `older_than_hours` (default 72), clean and merged into the main tree's `HEAD`; `dry_run` (default true) only reports, `include_branches` (default true) also runs `git branch -d`. Everything else is skipped with the reason.
- Go builds in a fresh worktree start with a cold `GOCACHE`; `export GOCACHE="$HOME/.cache/go-build"` keeps worktree verification on par with the main tree.
- `subagent_context` (`agent_id`) returns a run's header (status, current tool, last activity) plus its recent events (text, reasoning, tool calls, results) for `agent-*` and `tm-*` alike. The TUI's **Agents & teams** panel (`/agents`, `Alt+A`) lists runs with their current tool. When a run used web/browser/peer tools, `wait_agent` prepends a `[provenance: ...]` header with per-channel call counts.

### Budgets

No turn or call budget by default. `max_tool_calls` bounds N LLM turns and N tool calls, whichever comes first (the run stops with its partial result; the spawn result says whether a budget applies). A same-file reread breaker terminates a run that reads the same lines (same path, overlapping `offset`/`limit`) more than 3 times with no intervening edit; paging forward never counts. Runs without an edit tool, `mode: "research"` and the `Explore` `subagent_type` get a research calibration (warning at 12 reads, termination at 24); `mode: "default"` forces the strict breaker.

### Model, lifecycle, results

`model` picks one of the session's sub-agent models; without it the run inherits the parent's **current** provider, so a mid-session model switch applies to later spawns. Lifecycle: `spawn_agent` -> `Manager.Spawn()` -> a runner goroutine that creates an independent agent through `AgentFactory`, sets `WorkingDir` and runs `RunStream`; `Manager.Complete()` stores the full output; the parent reads it with `wait_agent`, `list_agents` or `task_output`.

- **Parent running**: finished runs are injected at the next conversation-loop iteration with their full result (or error text); several finishes arrive as one notice.
- **Parent idle (TUI)**: `Manager.IdleWakeCh()` wakes the shell, which drains only reports enqueued after the last turn ended and starts one digest turn. No wake during a turn or compaction; the drain is consume-once.
- **Cancel**: `Esc` / `Ctrl+C` on the parent turn cancels its sub-agents (swarm teams are not cancelled; only `teammate_shutdown` / `team_delete` stop them); silenced idle reports cannot wake the interrupted parent, results stay pollable.
- **Mailbox**: `send_message` reaches a pending/running sub-agent at its next iteration; a terminal run rejects it with an actionable error.

### Reliability

- **Rejected spawns are errors**: the manager returns a synthetic ID (`sa-limit-*`, `sa-budget-*`, `sa-shutdown-*`) when the concurrent limit (16 by default, `subagents.max_concurrent`), the lifetime budget or a shutdown refuses the run; every entrypoint (`spawn_agent`, `use_namedagent`, async `delegate`, `best_of_n` / `workflow_run` candidates) returns the reason and creates no worktree.
- **Duplicate guard**: the same `task` + `description` already pending/running is rejected with the existing agent ID; terminal runs never block (`use_namedagent` guards on template name + task).
- Private managers (fork-mode skills, `trial_fork`) are shut down on every return path; a clean TUI exit calls `swarm.Manager.Shutdown` (idempotent), flushing a `clean` journal footer per teammate.
- **Async `delegate`** runs are bounded by `subagents.timeout` (180 min default); streamed text refreshes the activity timestamp (1 s throttle) so the 5-minute inactivity watchdog - which only fails a `pending` entry whose `Run` never started - does not reap an active delegation. On failure the text received so far is kept as the result and echoed in the error.

### `best_of_n` and `workflow_run`

`best_of_n` runs 2-4 independent candidates (default 3, or one per entry of `models`, 2-4) on one task contract, waits for all and picks the winner:

- Each candidate gets its own worktree by default (`isolation: "worktree"`; the winner's path is reported for `merge_worktree`); `isolation: "none"` only for read-only tasks.
- Per-candidate summaries are ranked by consensus; ties fall back to a sequential-retry hint distilled from all rollouts. `verifier_models` (1-4) routes the tie-break discriminator to a model none of the tied candidates used (`[verifier=<model>]`).
- Needs N free sub-agent slots (16-session budget) and refuses otherwise. Cancelling the call does not kill the candidates - a partial report with live IDs comes back.
- A ledger (`~/.ggcode/bon-gap-ledger.json`, last 10 runs per task family, off under `go test`) appends an advisory `Note:` when the ensemble does not pay for itself (mean candidate success below 20%, or the selector misses existing successes in over 60% of runs while over 40% degrade). `description` is required.

`workflow_run` executes a task graph: 1-16 steps run as sub-agents in parallel layers (at most 8 per layer; cycles rejected); a step may carry a `verifier` instruction whose sub-agent tries to refute the result, a `tools` whitelist, a `model` override and `retries` (0..2); a `synthesis` instruction folds the surviving outputs into one report, which is all the parent receives. For repo-wide audits or many-file migrations, not single bugs or token-tight sessions.

## Swarm Teammate

**Code**: `internal/swarm/`. **Spawned by**: `teammate_spawn`. Persistence: [persistent-teams.md](persistent-teams.md); `team_list` shows live teams plus persisted-but-not-restored ones with the `team_restore` call. The teammate prompt carries its `team_id`.

### Tool access

`tool.TeammateRegistry` (`internal/tool/teammate_tools.go`) clones the main registry minus `tool.TeammateDeniedTools`: `ask_user`, `compact_context`, refusal-rule tools, agent-creation tools (`spawn_agent`, `best_of_n`, `workflow_run`, the named-agent tools, `delegate`, `wait_agent`, `list_agents`, `cancel_agent`), session control (`switch_mode`, `restart`, `config`, `im`, `enter_plan_mode`, `exit_plan_mode`), team lifecycle (`team_*`, `teammate_spawn`, `teammate_shutdown`, `leader_inbox`), delivery/workspace control (`trial_fork`, `enter_worktree`, `exit_worktree`, `merge_worktree`, `worktree_gc`), cross-agent observation (`subagent_context`, `task_output`), leader-seat identity (`lanchat`, `a2a_remote`, `a2a_send_task`) and the Room/fleet tools (`room_*`, `agent_spawn`, `agent_close`, `fleet_summary`, `session_search`, file claims, `plan_*`, `task_*`, `peer_ask`, `peer_context`). Collaboration (`send_message`, `report_to_leader`, `teammate_results`), `swarm_task_*` and the normal task tools stay; `teammate_boundary_test.go` audits the registry. A `tools` list on `teammate_spawn` is a real allowlist (empty = the full denied-filtered surface). The clone is rebuilt per teammate, so later MCP tools are available. Teammates never get `lanchat`: it would dial the LAN under the leader's identity.

### Lifecycle

`teammate_spawn` -> `Manager.SpawnTeammate()` -> an agent (parent's working directory, active permission policy) with an idle loop that polls the board; a task or message runs `executeTask()` -> `agent.RunStream()`, output stored as `LastResult`. The leader reads it with `teammate_results` (`teammate_id` returns that teammate's most recently delivered board result when one exists, else `LastResult`) or the `send_message` reply channel. Tool calls stream as `teammate_tool_call` events into the Agents & teams panel.

### Review gate (delivery is not acceptance)

`swarm_task_complete` by a teammate moves its own `in_progress` task to `pending_review` - a **delivery**; the leader owns acceptance. Statuses `pending` -> `in_progress` -> `pending_review` -> `approved`; `changes_requested` lives in `metadata["review_state"]` while the task sits at `pending` for rework; legacy `completed` still means accepted.

1. An empty result is not a delivery: back to `pending` with `empty_result` / `error` metadata (parked with `permanent_error=empty_result` at the retry cap).
2. `team_review_digest` lists `pending_review` tasks (`task_id`, owner, subject, result head, VERIFIED/unverified).
3. `team_review_decide` takes `task_id` (also after the teammate shut down) or legacy `teammate_id`. `approve` -> `approved` (`reviewed_by` / `reviewed_at`, `permanent_error` cleared). `changes` / `reject` need a note: back to `pending` with the original owner, `review_state=changes_requested`, `review_rejections` incremented and `[review <verdict>] <note>` sent to the owner.
4. The 3rd `changes` / `reject` parks the task (`pending`, `permanent_error=review_rejections_exceeded`, owner cleared, leader notified once): open a fresh task with the notes.
5. Only `approved` (or legacy `completed`) blockers release dependents; follow-up work that builds on a delivery is assigned only after `approve`, and rework re-delivers the same task.
6. A teammate can complete only its own `in_progress` task; the leader completing a `pending` / `in_progress` task is acceptance, completing a `pending_review` task is rejected.

### Liveness

- `teammate_shutdown` or a panicked loop returns the tasks it owned in `pending` / `in_progress` / rework to unowned `pending` (owner and `assignee` cleared, `reassigned_from` / `reassigned_at` / `reassign_reason` = `teammate_shutdown` / `teammate_crash`); `pending_review` deliveries stay; writes are CAS-guarded.
- A scan every minute reclaims `in_progress` tasks whose owner is not working or whose last update is over 30 minutes old (`reassign_reason=stale_in_progress`).
- Both emit one `team_board_updated` and one batched note to the leader. The constants are not configurable.

### Task ordering with `depends_on`

`swarm_task_create` takes `depends_on`: task IDs that must be approved (legacy `completed` counts) before the task runs. Blocked tasks are not delivered, cannot be claimed (`swarm_task_claim` rejects) and show `(blocked by: ...)` in `swarm_task_list`; the board unblocks when the blocker is approved; unknown IDs are rejected at creation. When a dependent is claimed, its approved dependencies' persisted results (`metadata["result"]`, 2000 runes each) are appended to its prompt (at most 6 entries, 800 runes each, 4800 total); failed or parked tasks persist none.

## Worker-to-leader report channel

**Code**: `internal/tool/leader_inbox.go`; queues are keyed by session ID.

- `report_to_leader` (worker-only) enqueues one report (pull-based: enqueue is the only confirmation) for early completion, blockers or mid-run decisions; the final result uses the normal channel. `leader_inbox` (leader-only) drains the session's reports (read = ack).
- At the start of every turn the agent drains the store and injects one merged message with all reports; `Push` also signals a capacity-1 wake so an idle TUI leader starts one digest turn (no wake during a turn or compaction; `CancelRun` silences the wake without dropping reports).
- The leader's own `report_to_leader` refuses to run and worker clones of `leader_inbox` refuse to drain; clones freeze the session ID at spawn. The inbox holds 64 reports per session.
- `[done <name>] task <id>: <first line>` goes to the team leader's inbox when the leader is a teammate, otherwise to the session leader inbox via the host sink - exactly once. Teammate messages carry `tm-*` as `From` (legacy `"leader"` without an actor).

## Goal tools (`set_goal`, `complete_goal`, `wait_for_external`)

Registered only where a goal loop runs: the TUI, `--plain`, `pipe`, `daemon`, the desktop chat bridge and ACP sessions; not on Room seats.

- `set_goal` declares the goal (one sentence); a later call replaces it.
- `complete_goal` clears the goal and ends the run when the turn finishes. In cruise mode (`bypass`, also `autopilot`) a call with **no open goal** (a scheduled run without `set_goal`, or a second call) still ends the run - nothing is cleared, and the announcement is `[Run ended (declared with complete_goal; no autopilot goal was open). <summary>]` instead of `[Goal achieved (declared with complete_goal) - autopilot complete. <summary>]`. Code changed in the run gets the same post-run verification as a strategist completion.
- `wait_for_external` ends the run and parks the session for an external event: with an open goal it is kept (`[Autopilot goal kept open - it resumes on your next message or on a scheduled cron; nothing runs until then.]`), without one nothing is parked (`[No autopilot goal is open - the next user message or scheduled cron starts a fresh run.]`). Schedule the resume first when the event has a predictable time (`cron_create(one_shot=true, after="3m", prompt="...")`).
- Outside cruise mode all three are refused ("no autopilot session is running (the mode is not bypass)"), and an open goal is cleared when the mode leaves cruise; switching back does not restore it. Sub-agents and teammates never get them.

## Decision guide

| Need | Mechanism |
|---|---|
| Quick parallel task, shared context | Sub-agent (`spawn_agent`) |
| Several attempts at a task that often fails | `best_of_n` |
| A job too big for one context window | `workflow_run` |
| Long-lived role-based team | Swarm teammate (`teammate_spawn`) |
| Several full agents in their own workspaces, coordinated in a chat | Peer agents ([peer-agents.md](peer-agents.md)) |
| Real-time coordination with other ggcode instances | LAN Chat ([lan-chat.md](lan-chat.md)) |
| Fire-and-forget editing in another workspace | `a2a_remote` ([a2a.md](a2a.md)) |
| External CLI agent (Claude, Codex, Copilot, ...) | `delegate` ([delegation.md](delegation.md)) |

**Shared-workspace collision alert**: when several lanchat instances work in the same directory, every instance's system prompt gains an iron-rules section - on git/svn trees worktree isolation and PR landing, no `stash` / `checkout` / `reset` or whole-tree staging on the shared tree; on non-versioned directories coordinate-first editing (new files over rewrites, announce bulk changes, DM the owner before touching foreign-modified files). It is re-evaluated before every run (so it appears once presence has converged after a restart and refreshes as peers join or leave) and names the online peers; single-agent workspaces get none.
