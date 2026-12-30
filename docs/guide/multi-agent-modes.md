# Multi-Agent Execution Modes

ggcode has several mechanisms for delegating work to independent agents. Each differs in isolation level, tool access and workspace semantics.

## Quick Comparison

| | Sub-agent (`spawn_agent`) | Swarm teammate (`teammate_spawn`) | Peer agent (`agent_spawn`, Room) |
|---|---|---|---|
| Lifetime | One task, then exits | Idle loop, many tasks, survives restarts | Main agent with its own session |
| Process | Shared | Shared | Shared |
| Tool registry | Snapshot at spawn time | Clone rebuilt per teammate | Full runtime, own workspace (fresh worktree by default) |
| Workspace | Parent's cwd, or an isolated git worktree (`isolation: "worktree"`) | Parent's cwd | Its own workspace and model |

Peer agents are described in [peer-agents.md](peer-agents.md); the rest of this document covers sub-agents, `best_of_n` / `workflow_run`, swarm teammates, the worker-to-leader report channel and the goal tools.

## Sub-agent

**Code**: `internal/subagent/` (manager.go, runner.go), `internal/tool/spawn_agent.go`
**Spawned by**: `spawn_agent`, `use_namedagent`, fork-mode `skill` runs

### Tool Access

Tools come from the main agent's `*tool.Registry` at spawn time (`Clone()`, then `tool.BlockSubAgentTools`), so:

| Tool category | Available? | Notes |
|---|---|---|
| Built-in (read_file, run_command, ...) | Yes | Shared instances |
| Skill tool | Yes | Shared instance |
| MCP tools | Only those registered at spawn time | Servers that connect after spawn are not available |
| Agent tools (`spawn_agent`, `best_of_n`, `workflow_run`, `wait_agent`, `list_agents`, `cancel_agent`) | No | Static deny list |
| Session-control / delivery tools | No | `ask_user`, `compact_context`, `set_goal`, refusal-rule tools, team/teammate tools, `swarm_task_*`, `leader_inbox`, `send_message`, `lanchat`, `a2a_remote`, `a2a_send_task`, and every tool marked `SubAgentBlockedTool` (`switch_mode`, `restart`, `config`, `im`, `delegate`, named-agent tools, `trial_fork`, worktree/merge/`worktree_gc`, `subagent_context`, `task_output`, plan-mode tools, the Room/fleet tools) |

### Permission and tool boundary

Every local child (one-shot `spawn_agent`, `use_namedagent`, a fork-mode skill, `trial_fork`) is created by the host's agent factory and inherits the parent's `PermissionPolicy` snapshot at spawn time. The child does not inherit the parent's approval handler, so a tool call the inherited policy marks `Ask` fails closed with an explicit "no approval handler" denial instead of executing or prompting on the parent's behalf. Switching modes in the parent after a spawn does not rewrite an already-created child; spawn a new child to pick up the new policy. `internal/tool/subagent_boundary_test.go` audits the full builtin registry: a tool that is neither marked nor classified as child-safe fails the test. Fork-mode skills are rejected for a sub-agent/teammate actor (`sa-*` / `tm-*`) because a fork would spawn a private agent outside this boundary; the same skill still loads inline.

Named agent templates live at `~/.ggcode/subagents/<workspace-hash>/<name>.json` (schema `version: 1`; pre-versioning files load as version 1 and are upgraded on the next save). `create_namedagent` / `delete_namedagent` serialize through a `<dir>/.lock` file (`O_EXCL`, 50 ms retry, 2 s timeout, 30 s stale reclaim), so two processes sharing a workspace cannot lose an update. A named agent with a non-empty `mcp_servers` list gets only those servers' `mcp__<server>__*` tools (an empty list means no MCP filter); `list_namedagent` prints the restriction. Each `use_namedagent` invocation is a fresh session; an optional `model` override re-runs a task on a stronger model.

A2A full-task runs follow the same contract: the child inherits the host agent's policy, its registry is cloned through `tool.BlockSubAgentTools`, and a host with no policy refuses the task instead of running it ungated.

### Workspace and worktree isolation

By default the sub-agent works in the parent's directory. Pass `isolation: "worktree"` to `spawn_agent` to cut a fresh git worktree:

- The worktree is created under `<repo>/.ggcode/worktrees/agent-<id>-<timestamp>-<rand>` on a branch of the same name; the sub-agent's working directory is the worktree, so its edits never touch the parent's tree. The spawn result and `wait_agent` / `list_agents` snapshots report the worktree path, its dirty state and its last commit.
- `subagent_context` (`agent_id`) returns a run's header (status, current tool/task, last activity) plus the most recent events from its in-memory ring (text, reasoning, tool calls, tool results); it works for `agent-*` runs and `tm-*` teammates.
- The TUI lists one-shot runs and teammates in the **Agents & teams** panel (`/agents`, `Alt+A`); live runs show the tool they are executing.
- When the run used external-source tools (web/browser/peer channels), the `wait_agent` result carries a `[provenance: ...]` header with per-channel call counts.
- The worktree starts from the parent's current `HEAD` (local parent commits are visible; uncommitted changes are not). If `HEAD` is unborn the base falls back to `origin/main`, then `main`, then `master`, and the tool output states which ref was used. If worktree creation fails, the spawn is rejected instead of being downgraded.
- **Auto-commit on completion**: when an isolated run ends (success, failure or cancellation), a dirty worktree is staged (`git add -A`) and committed on the sub-agent branch as `subagent <id>: <task summary>` with `--no-verify`. A clean worktree produces no commit; nothing is pushed; an auto-commit failure never fails the run (it is logged and `wait_agent` reports the still-dirty tree).
- `merge_worktree` brings the branch back: `action=merge` (default) merges and a clean merge auto-finalizes; on conflicts it returns a structured arbitration report (conflict regions and both sides' commit intents) and keeps the merge state so you can resolve the markers with `edit_file`, then `action=finalize` (optionally gated by `verify_command`). `action=abort` rolls back; the branch is never deleted.
- Worktrees and branches are kept after the run. `worktree_gc` cleans up: `older_than_hours` (default 72), `dry_run` (default true), `include_branches` (default true). Only `<repo>/.ggcode/worktrees/agent-*` that are older than the threshold, clean and merged into the main tree's `HEAD` are removable; everything else is skipped and reported with the reason. `dry_run=false` removes the worktree with `git worktree remove` and, with `include_branches`, deletes the branch with `git branch -d`.
- Go builds in a fresh worktree start with a cold `GOCACHE` unless it is shared: `export GOCACHE="$HOME/.cache/go-build"` keeps worktree verification on par with the main tree.

### Budgets: `max_tool_calls` and the reread breaker

A spawned sub-agent has no turn or call budget by default. `max_tool_calls` bounds the run on both axes (N LLM turns and N tool calls, whichever is hit first stops the run with its partial result); the spawn result discloses whether a budget applies. A same-file reread circuit breaker terminates a run that reads the same lines more than 3 times with no intervening edit (same path and an overlapping `offset`/`limit` window; paging forward through a large file never counts). Runs whose toolset has no edit tool, runs with `mode: "research"` and the `Explore` `subagent_type` get a research calibration instead (warning at 12 same-file reads, termination at 24); `mode: "default"` forces the strict breaker.

### Model selection and lifecycle

With `model`, the sub-agent uses that model (one of the models listed under "Sub-agent models" in the prompt); without it the sub-agent inherits the parent's **current runtime** provider, so a model switch mid-session applies to runs spawned afterwards.

1. `spawn_agent` -> `Manager.Spawn()` -> `safego.Go(subagent.Run)`
2. The runner creates an independent agent through `AgentFactory`, sets `WorkingDir`, and runs the loop with `RunStream`.
3. `Manager.Complete()` stores the full output (no truncation).
4. The parent reads the result via `wait_agent`, `list_agents` or `task_output`.

### Completion delivery

- **Parent running**: a completion feed drains finished runs and injects them at the next conversation-loop iteration, with each run's full result (or full error text); several simultaneous finishes arrive as one merged notice.
- **Parent idle (TUI)**: the shell listens on `Manager.IdleWakeCh()`; on a wake it drains only reports enqueued after the last turn ended and starts one digest turn containing every report. No wake fires while a turn or compaction is running, and the drain is consume-once.
- **Cancel**: cancelling the parent turn (`Esc` / `Ctrl+C`) cancels the turn's sub-agents; persistent swarm teams are not cancelled (only `teammate_shutdown` / `team_delete` stop them). Idle reports are silenced so the cancelled children cannot wake the interrupted parent; results stay pollable.
- **Mailbox**: `send_message` reaches a pending/running sub-agent at its next iteration; a terminal run rejects the send with an actionable error.

### Reliability

- **Rejected spawns are errors**: `Manager.Spawn` returns a synthetic ID (`sa-limit-*`, `sa-budget-*`, `sa-shutdown-*`) when the concurrent limit (16 by default, `subagents.max_concurrent`), the lifetime budget or a shutting-down manager refuses the run; every entrypoint (`spawn_agent`, `use_namedagent`, async `delegate`, `best_of_n` / `workflow_run` candidates) returns the manager's reason as an error and creates no worktree.
- **Duplicate spawn guard**: an exact `task` + `description` pair already pending/running is rejected with the existing agent ID; a terminal run does not block a new spawn. `use_namedagent` applies the same guard on template name + task.
- **Private managers** (fork-mode skills, `trial_fork`) are shut down on every return path.
- **Clean TUI exit** calls `swarm.Manager.Shutdown`, flushing a `clean` journal footer per teammate; `Shutdown` is idempotent.
- **Async `delegate`** runs are bounded by `subagents.timeout` (180 min by default); streamed text refreshes the activity timestamp (throttled to 1 s) so the 5-minute inactivity watchdog does not reap an active delegation. On failure the text already received is kept as the result and a bounded excerpt is included in the error. The watchdog itself only fails a `pending` entry whose `Run` was never invoked.

### `best_of_n`

`best_of_n` launches 2-4 independent candidates (default 3; `n` or a `models` list of 2-4 per-candidate models) on the same task contract, waits for all of them and picks the winner.

- Each candidate runs in its own git worktree by default (`isolation: "worktree"`); the winner's worktree path is reported for `merge_worktree`. Use `isolation: "none"` only for read-only tasks.
- Per-candidate summaries (attempted/progress/failures/verdict) are ranked by consensus; ties degrade to a sequential-retry conditioning hint distilled from all rollouts. `verifier_models` (1-4 models) routes the tie-break discriminator to a model none of the tied candidates used; the evidence is tagged `[verifier=<model>]`.
- The orchestrator needs N free sub-agent slots (16-session budget) and refuses cleanly otherwise. Cancelling the tool call does not kill the candidates: a partial report with live IDs comes back and they keep running.
- A rolling ledger (`~/.ggcode/bon-gap-ledger.json`, last 10 runs per task family, disabled under `go test`) appends an advisory `Note:` when the history shows the ensemble does not pay for itself (mean candidate success below 20%, or the selector misses existing successes in over 60% of runs while over 40% degrade). Hints never block a run.
- `description` is required (UI label, in the user's language).

### `workflow_run`

`workflow_run` executes a generated task graph: steps run as independent sub-agents in parallel layers (1-16 steps, at most 8 per layer, dependency cycles rejected), each step may carry a `verifier` instruction whose sub-agent tries to refute the result, a `tools` whitelist, a `model` override and `retries` (0..2), and a `synthesis` instruction folds the surviving outputs into one final report. The parent context receives only the final report. Use it for repo-wide audits, many-file migrations or stress-testing a plan; not for single bugs or token-tight sessions.

---

## Swarm Teammate

**Code**: `internal/swarm/` (manager.go, idle_runner.go, team.go)
**Spawned by**: `teammate_spawn`
**Persistence**: see [persistent-teams.md](persistent-teams.md). `team_list` shows live teams (member status and current task) plus persisted-but-not-restored teams with their manifest roster and the `team_restore` call to revive each.

The teammate system prompt carries its `team_id`, so `teammate_list`, `send_message`, `swarm_task_*` and the review tools can be called directly.

### Tool Access

Teammates get a clone of the main agent's registry built by `tool.TeammateRegistry` (`internal/tool/teammate_tools.go`):

1. Every tool in `tool.TeammateDeniedTools` is removed: `ask_user`, `compact_context`, refusal-rule tools, agent-creation tools (`spawn_agent`, `best_of_n`, `workflow_run`, `use_namedagent` / `create_namedagent` / `list_namedagent` / `delete_namedagent`, `delegate`, `wait_agent`, `list_agents`, `cancel_agent`), session control (`switch_mode`, `restart`, `config`, `im`, `enter_plan_mode`, `exit_plan_mode`), team lifecycle (`team_create`, `team_delete`, `team_restore`, `team_list`, `team_review_digest`, `team_review_decide`, `teammate_spawn`, `teammate_shutdown`, `leader_inbox`), delivery/workspace control (`trial_fork`, `enter_worktree`, `exit_worktree`, `merge_worktree`, `worktree_gc`), cross-agent observation (`subagent_context`, `task_output`), leader-seat identity (`lanchat`, `a2a_remote`, `a2a_send_task`) and the Room/fleet tools (`room_*`, `agent_spawn`, `agent_close`, `fleet_summary`, `session_search`, file claims, `plan_*`, `task_*`, `peer_ask`, `peer_context`). Collaboration (`send_message`, `report_to_leader`, `teammate_results`), the task board (`swarm_task_*`) and the normal task tools stay available; `internal/tool/teammate_boundary_test.go` audits the registry for unclassified tools.
2. If `teammate_spawn` was given `tools`, everything not in that list is removed too (an empty list inherits the full denied-filtered surface).

The clone is rebuilt per teammate, so MCP tools registered after spawn are available. Teammates and sub-agents do not have `lanchat`: it would dial the LAN under the leader's seat identity. Workers report through `report_to_leader`; external messaging stays leader-only.

### Workspace and lifecycle

The teammate agent is created by the host's factory with the main agent's working directory and gated by the active permission policy, like the primary agent.

1. `teammate_spawn` -> `Manager.SpawnTeammate()` -> agent + `runTeammateLoop` goroutine.
2. The teammate idles and polls the team task board.
3. On a task or message: `handleMessage()` -> `executeTask()` -> `agent.RunStream()`.
4. Output is stored as `LastResult`; the leader reads it with `teammate_results` (a `teammate_id` query returns the archived result of that teammate's most recently delivered board task when one exists, otherwise the session-level `LastResult`) or through the `send_message` reply channel.

Tool calls stream as `teammate_tool_call` events and show up in the Agents & teams panel.

### Review gate (delivery is not acceptance)

A teammate marks its own `in_progress` task complete (`swarm_task_complete`, with a concise result) when it believes it is done - that is a **delivery**. The leader owns acceptance. Statuses: `pending` -> `in_progress` -> `pending_review` -> `approved`; `changes_requested` is recorded in `metadata["review_state"]` while the task sits at `pending` for rework. Legacy `completed` keeps its "already accepted" meaning.

1. A successful run moves the task to `pending_review` and archives its result. An empty result is not a delivery: it returns to `pending` with `empty_result`/`error` metadata for a retry (or parks with `permanent_error=empty_result` at the retry cap).
2. `team_review_digest` lists `pending_review` tasks by `task_id`, owner, subject, result head and VERIFIED/unverified flag.
3. `team_review_decide` takes `task_id` (works even after the teammate shut down) or the legacy `teammate_id`. `approve` accepts a `pending_review` task (records `reviewed_by`/`reviewed_at`, clears `permanent_error`). `changes` / `reject` require a note: the task returns to `pending` with the original owner, `review_state=changes_requested`, `review_rejections` incremented, and the `[review <verdict>] <note>` message is sent to the owner's inbox.
4. The 3rd `changes`/`reject` parks the task: status stays `pending` (dependents remain blocked) with `permanent_error=review_rejections_exceeded`, the owner is cleared and the leader is notified once. Open a fresh task with the accumulated notes.
5. Only `approved` (or legacy `completed`) blockers release dependents; `pending_review`, rework and `permanent_error` keep them blocked. Assign follow-up work that builds on a delivery only after `approve`; the teammate reworks the same task and re-delivers.
6. A teammate (`tm-*`) can only complete its own `in_progress` task. The leader can complete a `pending`/`in_progress` task, which is explicit acceptance; completing a `pending_review` task is rejected so the verdict is always recorded by `team_review_decide`.

### Liveness: reassignment and stale reclaim

- **Shutdown / crash reassignment**: when `teammate_shutdown` stops a teammate, or its loop panics, every task it still owns in `pending`, `in_progress` or `changes_requested` returns to `pending` with the owner and `assignee` cleared and `reassigned_from` / `reassigned_at` / `reassign_reason` (`teammate_shutdown` / `teammate_crash`) in metadata. `pending_review` deliveries stay for review. Writes are CAS-guarded so a delivery landing mid-shutdown stays in review.
- **Stale `in_progress` watchdog**: a scan every minute reclaims `in_progress` tasks whose owner is not a working teammate, or whose last update is older than 30 minutes (`reassign_reason=stale_in_progress`). Other statuses are never scanned.
- Both paths emit one `team_board_updated` and one batched note to the leader (a teammate leader's inbox, or the session leader inbox).
- The timeout and the rejection cap are constants; there is no config key or flag.

### Task ordering with `depends_on`

`swarm_task_create` accepts `depends_on`: prerequisite task IDs that must be approved (legacy `completed` counts) before the task becomes runnable. While any dependency is blocked the task is parked: it is not delivered to any inbox (even with an `assignee`), `swarm_task_claim` rejects claims and `swarm_task_list` shows `(blocked by: ...)`. The board unblocks automatically when the blocker is approved. Unknown dependency IDs are rejected at creation.

When a dependent task is claimed, the persisted results of its approved dependencies (`metadata["result"]`, capped at 2000 runes) are appended to the claim prompt (at most 6 entries, 800 runes each, 4800 total). Failed or parked tasks never persist a result.

---

## Worker-to-Leader Report Channel

**Code**: `internal/tool/leader_inbox.go`. Queues are keyed by session ID; a worker can only reach the leader of its own session.

- `report_to_leader` (worker-only) enqueues one report into the leader's inbox. Pull-based: delivery confirms enqueue only. Use it for early completion, blockers or mid-run decisions; the final result still goes through the normal result channel.
- `leader_inbox` (leader-only) drains and consumes the session's pending reports (read = ack).
- **Turn-start injection**: at the start of every turn the agent drains the same store and injects one merged user message with each report's sender, kind, summary and content; a report is never injected twice.
- **Idle wake**: `Push` also signals a capacity-1 wake channel. When the leader is idle, the TUI drains the store and starts one batched digest turn. No wake fires while a turn or compaction runs; `CancelRun` silences the wake without dropping reports, and the next submission re-arms it.
- Role boundaries ride the registry clone: the leader's own `report_to_leader` refuses to run and worker clones of `leader_inbox` refuse to drain. Clones freeze the session ID at spawn time. Each session's inbox is bounded (64 reports); further pushes are rejected until the leader drains it.
- **Teammate completion summaries**: `[done <name>] task <id>: <first line>` goes to `team.LeaderID`'s inbox when the leader is a teammate; otherwise the swarm manager hands the note to the host sink, which the TUI wires to the session leader inbox. A note is delivered exactly once.
- Teammate messages carry the sender's actor id (`tm-*`) as `From`; without an actor the legacy `"leader"` label remains.

---

## Goal tools (`set_goal`, `complete_goal`, `wait_for_external`)

The goal tools exist only in run modes that drive a goal loop: the TUI, `--plain`, `pipe`, `daemon`, the desktop chat bridge and ACP sessions. Room seats do not get them (a seat is driven by the Room).

- `set_goal` declares the goal of an autopilot session (one sentence). A second call replaces the goal.
- `complete_goal` declares the goal achieved and ends the run: the goal is cleared and the run stops when the turn finishes. In cruise mode (`bypass`, also `autopilot`) a call with **no open goal** (a scheduled run that never called `set_goal`, or a second call after the first cleared the goal) still ends the run - nothing is cleared, and the announcement is `[Run ended (declared with complete_goal; no autopilot goal was open). <summary>]` instead of `[Goal achieved (declared with complete_goal) - autopilot complete. <summary>]`. When code changed in the run, the same post-run verification the strategist's completion gets is booked.
- `wait_for_external` parks the session until an external event happens and ends the run. With an open goal the goal is kept (`[Autopilot goal kept open - it resumes on your next message or on a scheduled cron; nothing runs until then.]`); with no open goal nothing is parked and the announcement says `[No autopilot goal is open - the next user message or scheduled cron starts a fresh run.]`. If the event has a predictable time, schedule the resume first with `cron_create(one_shot=true, after="3m", prompt="...")`.
- Outside cruise mode all three are refused: `set_goal` answers "no autopilot session is running (the mode is not bypass); nothing was recorded." (the same for `complete_goal` and `wait_for_external`), and a goal that was open is cleared when the mode leaves cruise. Switching the mode back to cruise does not restore it.
- Sub-agents and teammates do not get the goal tools (`set_goal` is in both deny lists).

---

## Decision Guide

| When to use | Mechanism |
|---|---|
| Quick parallel task, shared context | Sub-agent (`spawn_agent`) |
| Several attempts at a task that often fails | `best_of_n` |
| A job too big for one context window | `workflow_run` |
| Long-lived team with multiple tasks, role-based | Swarm teammate (`teammate_spawn`) |
| Several full agents, each in its own workspace / model / session, coordinated in a chat Room | Peer agents (see [peer-agents.md](peer-agents.md)) |
| Real-time question/coordination with other ggcode instances on the LAN | LAN Chat (`lanchat` tool, see [lan-chat.md](lan-chat.md)) |
| Fire-and-forget code editing in another workspace | `a2a_remote` (see [a2a.md](a2a.md)) |
| Delegate to an external CLI agent (Claude, Codex, Copilot, ...) | `delegate` (see [delegation.md](delegation.md)) |

### Shared-workspace collision alert

When several lanchat instances work in the same directory at once, every instance's system prompt gains an iron-rules section: on git/svn trees it mandates worktree isolation and PR landing and forbids `stash` / `checkout` / `reset` and whole-tree staging on the shared tree; on non-versioned directories it mandates coordinate-first editing (prefer new files over rewrites, announce bulk changes in lanchat, DM the owning agent before touching foreign-modified files). The section is re-evaluated before every run, so it appears once LAN presence has converged after a restart and refreshes as same-workspace peers join or leave; it names the currently online peers. Single-agent workspaces get no injection.
