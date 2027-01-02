# Multi-Agent Execution Modes

> Last updated: 2026-12-20

ggcode has multiple mechanisms for delegating work to independent agents. Each differs in isolation level, tool access, and workspace semantics.

## Quick Comparison

|---|---|---|---|
| **Isolation** | Shared process, independent agent | Shared process, independent agent | **Independent process** |
| **Agent creation** | `AgentFactory` → `agent.NewAgent()` | `AgentFactory` → `agent.NewAgent()` | `BinaryRunner` → `exec.Command("ggcode", "--bypass")` |
| **Tool Registry** | Snapshot at spawn time | Shared reference (live) | Fresh instance (all tools) |
| **Workspace** | Main agent's cwd | Main agent's cwd | Git worktree (isolated) |
| **WorkingDir** | ✅ Propagated via `RunnerConfig.WorkingDir` | ✅ `SetWorkingDir` in factory | ✅ `cmd.Dir = worktree path` |

## Subagent

**Code**: `internal/subagent/` (manager.go, runner.go)  
**Spawned by**: `spawn_agent` tool, `skill` tool  
**Wire-up**: `cmd/ggcode/tui2_open.go` (`tui2RuntimeDeps.subMgr`) → the opentui shell

### Tool Access

Tools are sourced from the main agent's `*tool.Registry` at spawn time:

```
spawn_agent.go BuildToolSet():
  allToolInfo = t.Tools.List()  // snapshot of registry at this moment
  cloned = t.Tools.Clone()
  tool.BlockSubAgentTools(cloned)  // static deny list + SubAgentBlocked markers
  register allowed subset of cloned
```

| Tool Category | Available? | Notes |
|---|---|---|
| Built-in (read_file, run_command, etc.) | ✅ | Shared instance |
| Skill tool | ✅ | Shared instance |
| MCP tools | ⚠️ | Only those registered at spawn time. MCP servers that connect **after** spawn are not available. |
| Agent tools (spawn_agent, etc.) | ❌ | Excluded to prevent recursion |
| Session-control / delivery tools | ❌ | `switch_mode`, `restart`, `config`, `im`, `delegate`, named-agent and team tools, `trial_fork`, worktree/merge/`worktree_gc`, `subagent_context`, `task_output`, plan-mode and `leader_inbox` |

### Permission and tool boundary

Every local child (one-shot `spawn_agent`, `use_namedagent`, a fork-mode skill, and
`trial_fork`) is created by the host's agent factory and inherits the parent
agent's `PermissionPolicy` snapshot at spawn time (`SetPermissionPolicy`). The
child does **not** inherit the parent's approval handler: that handler belongs
to the parent's interactive turn. A tool call the inherited policy marks `Ask`
therefore fails closed with an explicit "no approval handler" denial instead
of executing or prompting on the parent's behalf. Switching modes in the parent
after a spawn does not rewrite an already-created child's snapshot; spawn a new
child to pick up the new policy.

The child tool set is `parent registry clone - subAgentBlockedTools - every
SubAgentBlockedTool`. The marker lives on the tool type (for example
`SwitchModeTool.SubAgentBlocked()`), so a new session-control tool is denied as
soon as it is registered. `internal/tool/subagent_boundary_test.go` audits the
full builtin registry: a tool that is neither marked nor explicitly classified
as child-safe fails the test. Fork-mode skills are additionally rejected for a
sub-agent/teammate actor (`sa-*`/`tm-*`), because a fork would spawn a private
agent outside this boundary; the same skill still loads inline.

Named agents with a non-empty `mcp_servers` list get only those servers'
`mcp__<server>__*` tools (an empty list means "no MCP filter", preserving the
previous behavior). `list_namedagent` prints the restriction.

Named agent templates live at `~/.ggcode/subagents/<workspace-hash>/<name>.json`.
Each file carries `version: 1`; files written before versioning have no
`version` field, load as version 1, and are upgraded on the next save.
`create_namedagent` / `delete_namedagent` serialize through a `<dir>/.lock`
file (`O_EXCL`, 50 ms retry, 2 s timeout, 30 s stale reclaim), so two ggcode
processes sharing a workspace cannot lose an update or delete each other's
template; the JSON write itself stays atomic.

A2A full-task runs follow the same contract: the child inherits the host
agent's policy, its registry is cloned and run through
`tool.BlockSubAgentTools`, and a host with no policy refuses the task instead
of running it ungated.

### Workspace

Working directory is propagated from the main agent:

```
RunnerConfig.WorkingDir → agent.SetWorkingDir() after creation
```

The subagent inherits the main agent's cwd, so file operations work relative to the project root without exploration.

### Filesystem Isolation (`isolation: "worktree"`)

By default the sub-agent edits files directly in the parent's working tree, which conflicts with concurrent edits (parent, other sub-agents, or humans) in the same tree. Pass `isolation: "worktree"` to `spawn_agent` to cut a fresh git worktree from HEAD:

- The worktree is created under `<repo>/.ggcode/worktrees/agent-<id>-<timestamp>-<rand>` on a dedicated branch of the same name.
- The sub-agent runs with its working directory set to the worktree, so its file edits never touch the parent's working tree.
- The spawn result and `wait_agent`/`list_agents` snapshots report the worktree path, its dirty state, and its last commit, so the parent can tell delivered work from work that never got committed.
- To see what a worker is doing WHILE it runs, call `subagent_context` with its ID: it returns the header (status, current tool/task, last activity) plus the most recent events from the in-memory ring - text, reasoning, tool calls, tool results - so you can tell whether it is stuck or looping without waiting. It works for `agent-*` runs and `tm-*` teammates alike (re-poll to follow; pair with `cancel_agent` / `teammate_shutdown` as stop-loss).
- In the TUI, the right sidebar lists every one-shot run under **Sub-agents (N active, M total)** - one row per run with a status bullet (`▶` running, `◌` pending, `✓` done, `✗` failed, `⊘` cancelled) and, for live runs, the tool it is executing right now (or the error for failed ones). Live runs sort to the top. The section is about showing that work is happening: a finished run lingers for 30 seconds so you can see it complete, then its row disappears, and once nothing is running the whole section hides. Persistent swarm teammates are not repeated here - they have their own **Swarm Teams** section.
- On the default opentui frontend (tui2, 2026-12-20) progress moved out of the chat panel: orchestration tool calls (`spawn_agent`, `list_agents`, `team_create`, ...) no longer render transcript rows - only results you read (`delegate`, `wait_agent`, `teammate_results`, `team_review_digest`, `leader_inbox`) do - and sub-agent output never appears as a progress row. Instead the right sidebar has a **SUBAGENTS n/m** section (status dot, name, elapsed, current tool; click a row for a full-screen view of that worker's conversation - thinking, tool calls with results, text as Markdown; with more than six agents the section is collapsible: it starts collapsed under `▸ SUBAGENTS 1/14`, listing only the active agents plus `+N more`, and the header, `+N more`, `Enter` on the header or `Space` expand it to every agent (`▾`) - the choice stays for the session; the `/agents` overview (also `Alt+A`) lists every agent as a selectable row carrying only its status, elapsed time and current tool - `↑`/`↓` or a click moves the cursor, Enter opens that agent's view, and `←`/`→` switch the open view to the previous/next agent; Enter in the Agent loop / Subagents / Swarm panels opens the same view). The bottom status bar no longer carries an agents strip: the counts live in the sidebar (the `Subagents N running` row of the fleet's Room block, or the dashboard's `Subagents N active` row). Statuses: a one-shot sub-agent is `working` (or its current tool) and ends at `done`/`failed`; a swarm teammate is persistent - it shows `idle` between tasks (no elapsed clock while idle; the status card carries `last task: <duration>` and `idle since: <time>`), `working` while a task runs, and only `shutdown`/an error is terminal, so a teammate never freezes at `done` after finishing a task. Exports, `/find` and `/info` still include every tracked agent's output.
- When the sub-agent used external-source tools (web/browser/peer channels), the `wait_agent` result carries a `[provenance: ...]` header with per-channel call counts, so the parent can weigh external content accordingly (trust-cascade defense).
- To recover a finished branch, use the `merge_worktree` tool: clean merges auto-finalize; on conflicts it returns a structured arbitration report (conflict regions + both sides' commit intents) and keeps the merge state so you can resolve the markers with `edit_file`, then `action=finalize` (optionally gated by `verify_command`). `action=abort` rolls back; the branch is never deleted.
- **Auto-commit on completion**: when an isolated run ends — success, failure, or cancellation — a dirty worktree is staged (`git add -A`) and committed on the sub-agent branch as `subagent <id>: <task summary>` (with `--no-verify`, so parent-repo hooks cannot block delivery). A clean worktree produces no empty commit. Nothing is pushed. An auto-commit failure never fails the run: it is logged, surfaced as a worktree delivery note, and `wait_agent` reports the still-dirty tree so the parent can commit manually.
- **Delivery**: after auto-commit the branch has real commits for the `merge_worktree` tool; a dirty tree only edited by the sub-agent would otherwise merge as "Already up to date" and silently lose the work.
- Worktrees and branches are **kept after the run** (never auto-removed at completion). Clean up merged/stale agent worktrees with the `worktree_gc` tool instead of deleting them by hand:
  - Parameters: `older_than_hours` (default 72), `dry_run` (default **true**), `include_branches` (default true).
  - Only `<repo>/.ggcode/worktrees/agent-*` is considered. A worktree is removable only when it is older than the threshold, clean, and its branch is already merged into the main tree's `HEAD`; the current worktree, dirty worktrees, unmerged branches, non-agent paths, and worktrees whose state cannot be determined are skipped and reported with the reason.
  - `dry_run=false` removes the worktree with `git worktree remove` and, with `include_branches`, deletes the branch with `git branch -d`. Per-item failures are reported and do not stop the batch.
- If worktree creation fails (not a git repo, git errors), the spawn is rejected and the sub-agent cancelled rather than silently downgraded to non-isolated.
- Note: the worktree starts from the parent's **current `HEAD`**, so local commits on the parent's branch are visible to the sub-agent. If `HEAD` is unborn (a fresh clone never checked out), the base falls back to `origin/main`, then local `main`, then `master`, and the tool output states which ref was used. Uncommitted changes in the parent tree are still not visible to the sub-agent.
- Go builds in a fresh worktree run against a **cold `GOCACHE`**, making full-repo verification 3-5x slower than the main tree — a hidden incentive to work in the shared tree instead. Set a shared cache before building: `export GOCACHE="$HOME/.cache/go-build"` (the content-addressed store is race-safe for concurrent builds). The main tree usually already points there, so reusing it keeps worktree verification costs on par with main-tree work (#4804).

### Optional tool-call budget (`max_tool_calls`)

A spawned sub-agent has no turn or call budget by default: it runs until the task is complete or the caller cancels (the former conservative 60-turn / 60-call default stopped productive runs mid-work and was removed). Pass `max_tool_calls` (integer) when a bound is genuinely wanted: it bounds the run on BOTH axes — N LLM turns AND N actual tool calls, whichever is hit first stops the run with its partial result (#5013; the per-call gate exists because parallel tool batching can issue many calls in one turn). Nothing is injected into the sub-agent's conversation to make it wind down early; the spawn result discloses whether a budget applies. A complementary same-file reread circuit breaker terminates runs that read the same lines more than 3 times with no intervening edit (same path AND an overlapping `offset`/`limit` window - paging through a large file with successive offsets is forward progress and never counts), with the looped path and count in the termination reason. Since #5737 the breaker is task-type-aware: runs whose toolset contains no edit tool — and runs spawned with `mode: "research"` or the `Explore` subagent type — get a research calibration instead (warn at 12 same-file reads, delivered into the run so the model can course-correct, terminate at 24); pass `mode: "default"` to force the strict breaker explicitly. Reading the same file across iterations is the task shape for read-only research seats, so the strict limit only applies where an edit could have reset it.

### Model Selection

The `spawn_agent` tool accepts an optional `model` parameter:

- **With `model`**: The sub-agent uses the specified model (validated against available models on the current endpoint). Choose a cheaper/faster model for simple tasks, a stronger model for complex reasoning.
- **Without `model`**: The sub-agent inherits the parent agent's current runtime model, ensuring consistency.

The model name is displayed in the TUI as `[model-name]` in the sub-agent label, providing visibility into which model each sub-agent is using.

### Lifecycle

1. `spawn_agent` tool → `Manager.Spawn()` → `safego.Go(subagent.Run)`
2. `subagent.Run()` creates independent agent via `AgentFactory`
3. Sets `WorkingDir`, runs agentic loop via `RunStream`
4. Text events accumulated per-turn (not per-chunk), stored in 200-event ring buffer
5. `Manager.Complete()` stores full output (no truncation)
6. Parent retrieves result via `wait_agent` or `list_agents`

### Completion delivery

- **Parent running**: a completion feed drains finished runs and injects them at the next conversation-loop iteration (#5700).
- **Parent idle (TUI2)**: the shell listens on `subagent.Manager.IdleWakeCh()`. On a wake it drains only reports enqueued after the last turn ended (`DrainIdleReportsSince(lastTurnEndedAt)`) and starts exactly ONE digest turn containing every report's id, name, terminal status and **full result** — N simultaneous finishes still cost one turn, and the parent reads the results inline instead of calling `wait_agent` for each. No wake fires while a turn or compaction is running (the in-run completion feed carries the same full results at the next iteration boundary), and the drain is consume-once, so a report never wakes the parent twice.
- **Cancel silence**: `CancelRun` silences idle reports until the next submission re-arms them, and finishing a turn consumes any stale wake edge — an interrupted parent is not self-woken by a late report. Results stay pollable with `wait_agent`/`list_agents`.
- **Mailbox**: `send_message` reaches a pending/running sub-agent at its next iteration. A terminal (completed/failed/cancelled) run rejects the send with an actionable error instead of claiming success.

### Provider Freshness

Sub-agents always use the parent agent's **current runtime provider**, not the provider that was active at process startup. If you switch models mid-session via the model picker, subsequently spawned sub-agents will use the new provider. This ensures sub-agents respect runtime configuration changes.

### Reliability and reclaim (workstream 4a)

- **Rejected spawns are errors, never false successes**: `Manager.Spawn` returns a synthetic ID (`sa-limit-*`, `sa-budget-*`, `sa-shutdown-*`) when the concurrent limit, the lifetime budget, or a shutting-down manager refuses the run. Every entrypoint — `spawn_agent`, `use_namedagent`, async `delegate`, and the `best_of_n` / `workflow_run` candidate spawner — checks `subagent.IsSyntheticID` before starting a runner goroutine or creating an isolation worktree and returns the manager's reason (e.g. "concurrent sub-agent limit reached (16). Wait for existing sub-agents to finish...") as an error result. No worktree/branch is created for a rejected spawn.
- **Duplicate spawn guard**: an exact `task` + `description` pair already pending/running is rejected with the existing agent ID and the recovery path (`wait_agent`, `task_output`, `send_message`, or `cancel_agent` first). Different wording, a different description, or a terminal run (completed/failed/cancelled) does not block a new spawn, so retries after a failure stay possible. `use_namedagent` applies the same guard on template name + task.
- **TUI2 cancel cascade**: `CancelRun` (Esc / Ctrl+C on a running turn) cancels the turn's sub-agents through `subMgr.CancelAll`. Persistent swarm teams are deliberately NOT cancelled — only an explicit `teammate_shutdown` / `team_delete` stops them (#5856 persistent-team semantics). Idle reports are silenced before the cancel, so the cancelled children's terminal reports cannot wake the interrupted parent; results stay pollable via `wait_agent`.
- **Private managers are reclaimed**: fork-mode skills and `trial_fork` create a private `subagent.Manager`; it is shut down on every return path (success, failure, partial success), so its watchdog/ticker goroutines do not outlive the call.
- **Clean TUI2 exit**: the opentui shell calls `swarm.Manager.Shutdown` when it exits normally, flushing a `clean` journal footer per teammate so the next restore does not report a normal quit as crashed. No team is a safe no-op; `Shutdown` is idempotent, so an earlier explicit teardown cannot double-finalize.
- **Async delegate timeout/activity**: the delegated external-agent run is bounded by the sub-agent manager timeout (default from `subagents.timeout`, 180 min) instead of running unbounded, and streamed text refreshes the run's activity timestamp (throttled to 1s) so the 5-minute inactivity watchdog does not reap a delegation that is actively answering. On failure, the text already received is kept as the run result (read it with `task_output`) and a bounded excerpt is included in the error.

### Best-of-N Sampling

**Spawned by**: `best_of_n` tool (implementation: `internal/agentruntime/bon_orchestrator.go`)

For tasks where a single attempt frequently fails (tricky refactor, elusive bug, ambiguous architecture), `best_of_n` launches N (2-4, default 3) **independent sub-agent candidates on the same task**, waits for all to finish, and picks the winner:

- **Isolation**: each candidate runs in its own git worktree by default (`isolation: "worktree"`), so file edits never collide. The winner's worktree path is reported for merging (via `merge_worktree`); the others are disposable. Use `isolation: "none"` only for read-only/research tasks.
- **Task contract**: a suffix appended to the task requires every candidate to verify its own work (targeted build/test) and state the outcome in its final message.
- **Selection**: per-rollout distilled summaries (attempted/progress/failures/verdict) are ranked by consensus; ties or a failed "best-of-a-bad-lot" degrade to a **sequential-retry conditioning hint** distilled from ALL rollouts (RTV escalation from "Scaling Test-time Compute for LLM Agents", arXiv 2506.12928).
- **Economics**: N runs cost N x sub-agent tokens - only justified for tasks where one attempt frequently fails. The orchestrator needs N free sub-agent slots (16-session budget) and refuses cleanly otherwise.
- **Cancellation**: cancelling the tool call does NOT kill the candidates; a partial report with live IDs comes back and they keep running (poll via `wait_agent`/`list_agents`).
- **Cross-model ensemble** (heterogeneous candidates): pass `models` (2-4 model names, each available on the current endpoint) instead of `n` — one candidate runs per model, e.g. mixing a cheap model with flagships. Decorrelating candidate errors gives the consensus ranking genuinely independent votes instead of N copies of one model's failure modes (Mixture-of-Models-style ensembles, 2026); the per-candidate model appears in the report lines.
- **Heterogeneous verifier** (verdict independence): pass `verifier_models` (1-4 model names) to route the execution tie-break discriminator - used when candidates rank too close to separate by consensus - to a model different from the tied candidates. The first entry not used by either candidate is picked, and the discriminator evidence is tagged `[verifier=<model>]`. Same-family verification is measurably weaker than cross-family (arXiv:2512.02304): a judge sharing the candidates' model inherits their blind spots, so this decorrelates the verdict too. Omitted = discriminator inherits the parent model.
- **Ensemble admission hint** (does the ensemble pay for itself?): the generator-verifier gap study (Shahi & Chaudhary, MIT 2026) measured that 47% of multi-agent configurations are net-negative at matched token budget - ensemble gain is bounded by coverage headroom (how often any candidate succeeds) times selection efficiency (how often the winner is a real success). ggcode keeps a rolling ledger per recurring task family (`~/.ggcode/bon-gap-ledger.json`, last 10 runs) and, when the history turns bad (mean candidate success < 20%, or the selector fails to pick the existing successes in > 60% of runs while > 40% degrade), appends an advisory `Note:` to the report recommending a single focused agent + sequential retry, or `verifier_models`. Hints never block a run; history ages out so a task family re-qualifies after model/tooling changes. The ledger is disabled under `go test` and never records partial/aborted runs.

```json
{"task": "Fix the flaky test in internal/session by ..., verify with go test -run TestSession ./internal/session/", "n": 3, "isolation": "worktree", "description": "并行修 flaky 测试"}
```

```json
{"task": "...same contract...", "models": ["glm-5.3-flash", "glm-5.2"], "description": "异构双模型并行取证"}
```

```json
{"task": "...same contract...", "models": ["glm-5.3", "glm-5.2"], "verifier_models": ["glm-5.3-flash"], "description": "异构候选 + 独立判别者"}
```

---

## Swarm Teammate

**Code**: `internal/swarm/` (manager.go, idle_runner.go, team.go)  
**Spawned by**: `teammate_spawn` tool  
**Wire-up**: `cmd/ggcode/root.go` → `swarm.NewManager(cfg, prov, factory, builder)`  
**Live context**: the leader can watch any teammate in-flight with `subagent_context` (`agent_id: tm-N`) - same header + recent-events view as for sub-agents, sourced from the teammate's event ring; `teammate_results` only ever shows the latest completed output, so use `subagent_context` for "is it stuck?".
**Persistence**: teammates survive restarts - journals, manifest, and the `team_restore` entry path are covered in [persistent-teams.md](persistent-teams.md) (#5829). Discover what exists with `team_list`: live teams with each member's status, plus persisted-but-not-restored teams with their manifest roster (the system-prompt `## Persistent Teams` section is only a build-time snapshot).
**Identity in the prompt**: the teammate system prompt carries its `team_id` (alongside the team name), so `teammate_list`, `send_message`, `swarm_task_*` and the review tools can be called directly - the teammate no longer has to learn the id from a failed call.

### Tool Access

Teammates get a **clone** of the main agent's registry, built by `tool.TeammateRegistry` (`internal/tool/teammate_tools.go`) - the single source of truth shared by the CLI and desktop chains:

```go
root.go:
  swarmToolBuilder := func(allowedTools []string) interface{} {
      return tool.TeammateRegistry(registry, allowedTools)
  }
```

1. Every tool in `tool.TeammateDeniedTools` is removed: `ask_user`, agent-creation tools (`spawn_agent`, `best_of_n`, `workflow_run`, the `use_namedagent`/`create_namedagent`/`list_namedagent`/`delete_namedagent` family, `delegate`, `wait_agent`, `list_agents`, `cancel_agent`), session control (`switch_mode`, `restart`, `config`, `im`, `enter_plan_mode`, `exit_plan_mode`), team/teammate lifecycle (`team_create`, `team_delete`, `team_restore`, `team_list`, `team_review_digest`, `team_review_decide`, `teammate_spawn`, `teammate_shutdown`, `leader_inbox`), delivery/workspace control (`trial_fork`, `enter_worktree`, `exit_worktree`, `merge_worktree`, `worktree_gc`), cross-agent observation (`subagent_context`, `task_output`), and leader-seat identity (`lanchat`, `a2a_remote`, `a2a_send_task`). Collaboration (`send_message`, `report_to_leader`, `teammate_results`), the task board (`swarm_task_*`) and the normal task tools stay available; `internal/tool/teammate_boundary_test.go` audits the full registry for unclassified tools.
2. If `teammate_spawn` was given `tools`, everything not in that list is removed too (real allowlist; an empty list inherits the full denied-filtered surface).

| Tool Category | Available? | Notes |
|---|---|---|
| Built-in tools | ✅ | Clone of the shared registry |
| Skill tool | ✅ | |
| MCP tools | ✅ | Live - tools registered after spawn are available because the clone is rebuilt per teammate |
| Board + messaging | ✅ | `swarm_task_*`, `teammate_list`, `teammate_results`, `send_message`, `report_to_leader` |
| Leader-only / nested-agent tools | ❌ | `TeammateDeniedTools` |

### Workspace

Working directory set in the agent factory:

```
root.go:
  swarmAgentFactory := func(prov, tools, systemPrompt, maxTurns) {
      a := agent.NewAgent(prov, reg, systemPrompt, maxTurns)
      a.SetWorkingDir(ag.WorkingDir())  // main agent's cwd
      return a
  }
```

### Lifecycle

1. `teammate_spawn` → `Manager.SpawnTeammate()` → creates agent + starts `runTeammateLoop` goroutine; the agent is gated with the active permission policy, same as the primary agent (`SetPermissionPolicy`, #5464) — tool calls inside a teammate go through the same policy checks
2. Teammate enters idle loop, polls team task board periodically
3. On task/message received → `handleMessage()` → `executeTask()` → `agent.RunStream()`
4. Output collected in `strings.Builder`, stored as `LastResult`
5. Leader retrieves via `teammate_results` or `send_message` reply channel. A per-teammate query (`teammate_id`) returns the archived result of that teammate's most recently delivered board task (pending_review/approved; legacy completed boards included) when one exists, falling back to the session-level `LastResult` — so later unrelated work does not overwrite the answer to the task you asked about (#5890); whole-team queries return each teammate's latest session output

### Review gate (delivery is not acceptance)

A teammate marks its own `in_progress` task complete (`swarm_task_complete`, plus a concise result) when it *believes* it is done - that is a **delivery**. The leader owns acceptance. Statuses: `pending` → `in_progress` → `pending_review` → `approved`; `changes_requested` is recorded in `metadata["review_state"]` while the task sits at `pending` for rework. Legacy `completed` keeps its old "already accepted" meaning (old boards load unchanged and still unblock dependents).

1. Delivery: a successful run moves the board task to `pending_review` and archives its result. An empty result is **not** a delivery: it returns to `pending` with `empty_result`/`error` metadata for a retry (or parks with `permanent_error=empty_result` at the retry cap) and never enters review.
2. `team_review_digest` lists `pending_review` tasks **by task**, not by teammate: `task_id`, owner, subject, result head, VERIFIED/unverified flag. One teammate can have several deliveries in the queue.
3. `team_review_decide` takes `task_id` (preferred; it works even after the teammate shut down) or the legacy `teammate_id`. `approve` only accepts a `pending_review` task and moves it to `approved`, recording `reviewed_by`/`reviewed_at` and clearing any `permanent_error`. `changes` / `reject` require a note: below the cap the task returns to `pending` with the **original owner retained**, `review_state=changes_requested`, `review_rejections` incremented, and the `[review <verdict>] <note>` message sent to the owner's inbox.
3b. **Rejection cap**: the 3rd `changes`/`reject` (constant `maxReviewRejections=3`) parks the task instead of reworking it again — status stays `pending` (dependents remain blocked) with `permanent_error=review_rejections_exceeded`, the owner is cleared, and the leader is notified once. A parked task refuses further verdicts; open a fresh task with the accumulated notes.
4. Dependencies: only `approved` (or legacy `completed`) blockers release downstream work. `pending_review`, `changes_requested` rework, and `permanent_error` keep dependents blocked.
5. The leader assigns follow-up tasks that build on a delivery **only after** `approve`; the teammate reworks the same task and re-delivers with `swarm_task_complete` so the leader re-reviews. Do not create a duplicate task for rework.
6. A team member (actor `tm-*`) can only complete its own `in_progress` task (→ `pending_review`). The leader/main can complete a `pending`/`in_progress` task, which is explicit acceptance (→ `approved`); completing a `pending_review` task is rejected so the verdict is always recorded by `team_review_decide`.

### Liveness: reassignment and stale reclaim

Swarm work must never stay bound to a dead or hung owner (workstream 3b):

- **Shutdown / crash reassignment**: when `teammate_shutdown` stops a teammate, or its loop panics and the crash path recovers, every board task the teammate still owns in `pending`, `in_progress` or `changes_requested` returns to `pending` with the owner cleared and metadata `reassigned_from` / `reassigned_at` / `reassign_reason` (`teammate_shutdown` / `teammate_crash`). The `assignee` marker is cleared as well, otherwise the idle claimer would keep skipping the task. `pending_review` deliveries stay for leader review and accepted work is untouched. Every write is CAS-guarded by the observed status, so a delivery that lands while the shutdown is in flight is left in review rather than yanked back.
- **Stale `in_progress` watchdog**: a manager-level scan runs every minute (constants `staleScanInterval=1m`, `staleInProgressTimeout=30m`) and reclaims `in_progress` tasks whose owner is not a working teammate (idle, shutting down, removed) or whose last update is older than 30 minutes. Reclaimed tasks go back to `pending`, owner cleared, `reassign_reason=stale_in_progress`. Working owners with fresh tasks are never reclaimed; `pending_review`/`approved`/`completed`/`pending` are never scanned. The ticker stops with `Manager.Shutdown`.
- **Leader notification**: both paths emit one `team_board_updated` and send one batched note to the leader — a teammate leader receives it in its inbox, the session-agent leader through the leader-inbox sink.
- **No new knobs**: 3b deliberately adds no CLI flag or config key; the timeout and the rejection cap are constants.

### Task Ordering with `depends_on`

`swarm_task_create` accepts `depends_on`: a list of prerequisite task IDs that must be **approved** (legacy `completed` counts) before this task becomes runnable. While any dependency is pending, in progress, awaiting review, in rework, or permanently failed, the task stays parked on the board — it is not delivered to any inbox (even with an `assignee` set), `swarm_task_claim` rejects claims, and `swarm_task_list` shows it as `(blocked by: ...)`. The board unblocks automatically when the blocker is approved in review; no manual unblock step exists. Unknown dependency IDs are rejected at creation (the task is not created). Use this to express cross-teammate ordering (e.g. "review" blocked by "implement") instead of polling completion yourself.

#
Teammates and sub-agents do **not** have the `lanchat` tool: it would dial the LAN under the leader's seat identity (name/role/team), letting a worker impersonate the main agent externally. Workers report through `report_to_leader`; external-facing messaging stays leader-only.


# Worker-to-Leader Report Channel

- **Code**: `internal/tool/leader_inbox.go`
- **Wire-up**: `cmd/ggcode/root.go` (CLI/TUI), `cmd/ggcode/tui2_open.go` (default opentui frontend), `internal/agentruntime/subsystems.go` (headless/desktop)
- **Session-scoped**: queues are keyed by the session ID; a worker can only reach the leader of its own session

Sub-agents (`agent-*`) and teammates (`tm-*`) can push a mid-run report to their leader instead of staying silent until the final poll:

- `report_to_leader` (worker-only): enqueues one report into the leader's inbox for the current session. Pull-based — delivery confirms enqueue only. Use it for early completion, blockers, or mid-run decisions; the final result still goes through the normal result channel.
- `leader_inbox` (leader-only): drains and consumes the current session's pending reports (read = ack). Returns only this session's messages, never other sessions'.
- **Automatic turn-start injection (TUI2)**: the agent also has a leader-inbox feed. At the start of every turn (before the model request) it drains the same session store and injects ONE merged user message with each report's sender, kind, summary and content. The drain is the ack, so a report is never injected twice and manually calling `leader_inbox` afterwards returns only newer reports. `cmd/ggcode/tui2_open.go` wires the feed to the same `LeaderInboxStore` the tools use.
- **Idle wake (TUI2, 3b)**: `LeaderInboxStore` also exposes a capacity-1 wake channel that every successful `Push` signals (non-blocking; a burst coalesces). TUI2's `StartLeaderInboxIdleWake` listens and, when the leader is idle, drains the store and starts ONE batched digest turn carrying from/kind/summary and the report content verbatim. There is no wake while a turn or compaction runs — the turn-start feed owns those reports — and the drain is consume-once. `CancelRun` silences the wake without dropping reports; the next submission re-arms it. Wired next to the inbox in `cmd/ggcode/tui2_open.go` and stopped with the shell event loop.
- **Leader identity**: register the pull half with `tool.NewLeaderInboxTool` on every leader path. A zero-value `LeaderInboxTool{}` has its unexported leader flag false and refuses even the leader's own calls with the "leader-only" error; worker clones still refuse (`Clone` flips the flag).
- Role boundaries ride the registry clone: the leader's own `report_to_leader` instance refuses to run, and worker toolsets receive a `leader_inbox` clone that refuses to drain. Clones freeze the session ID at spawn time, so a worker keeps reporting into the session it was spawned in even if the leader switches sessions (Ctrl+L / `/session`) — the stale session's inbox is dropped on rebind.
- Each session's inbox is bounded (64 reports); further pushes are rejected until the leader drains it.
- **Teammate completion summaries**: when a teammate finishes a task, the one-line `[done <name>] task <id>: <first line>` note goes to `team.LeaderID`'s inbox if that leader is a teammate. In the default team the leader is the session agent, not a teammate, so the swarm manager falls back to a host sink — TUI2 wires it to the session leader inbox (the report above), so the note is not dropped. A note is delivered exactly once: the fallback is used only when the teammate path cannot deliver.
- **Send semantics**: teammate messages carry the sender's actor id (`tm-*`) as `From`; without an actor the legacy `"leader"` label remains. `send_message` to a sub-agent is only accepted while the run is pending/running; a completed/failed/cancelled run returns an actionable error (use `wait_agent`/`task_output` or spawn a new agent) instead of a false success.

### Dependency Findings Handoff (team blackboard)

When a teammate delivers a board task, its final output is persisted on the
task itself (`metadata["result"]`, capped at 2000 runes). When a later task
with `BlockedBy` dependencies is claimed from the board, the persisted
results of its approved (or legacy completed) dependencies are appended to the claim prompt
(bounded: max 6 entries, 800 runes each, 4800 runes total — the same cost
profile as the subagent findings handoff). This closes the dependency-chain
content gap: `BlockedBy` used to convey ordering only, forcing the claiming
agent to re-derive findings its teammate had already produced.

Boundaries:

- Failed or parked tasks (e.g. `permanent_error`) never persist a result,
  so their metadata cannot leak into a dependent's prompt.
- Direct-inbox delivery (`send_message`, assigned tasks) is unchanged —
  the sender already controls that prompt.
- Findings are injected into the teammate's task prompt before execution
  starts; the leader's context is never enlarged.

### Key Differences from Subagent

- **Persistent**: Teammate runs an idle loop and handles multiple tasks over its lifetime (subagent handles one task then exits)
- **Shared registry**: Gets live MCP tool updates; subagent gets a frozen snapshot
- **Event recording**: Teammate tool calls/results are streamed as `teammate_tool_call` events (tool name, args, result, error flag) and surface in the subagent panel

---



### Tool Access


```
run.go BinaryRunner.Run():
  cmd := exec.CommandContext(ctx, "ggcode", "--bypass", "--config", cfg, "--prompt", prompt)
  cmd.Dir = req.WorkingDir  // worktree path
```

| Tool Category | Available? | Notes |
|---|---|---|
| Built-in tools | ✅ | Fresh instance registers all tools |
| Skill tool | ✅ | Fresh instance loads skills |
| MCP tools | ✅ | Fresh instance connects MCP servers independently |

### Workspace

Isolated via git worktree:

```
run.go ExecuteTask():
  workspace := PrepareWorkspace(ctx, project, cfg, task)
  workingDir := workspace.Path  // worktree directory
  req := RunRequest{
      WorkingDir:          workingDir,
      AllowedDirs:         []string{workingDir},
  }
```

- Workspace is a git worktree created from HEAD (or a checkpoint branch)
- File system access restricted to the worktree via `--allowedDir`
- Read-only access to project root for shared files

### Lifecycle

1. `ExecuteTask()` → `PrepareWorkspace()` (git worktree)
2. `BuildRunPrompt()` constructs task-specific prompt with context
3. `BinaryRunner.Run()` or `executeTaskViaWorker()` starts the process
4. Worker writes output to stdout, captured in real-time
5. After completion: delivery report, drift detection, review/approval, promotion
6. Worktree preserved for review or removed after promotion

### Key Differences from Subagent/Teammate

- **Process isolation**: No shared memory, no shared registry, completely independent
- **Git worktree**: Changes are isolated; can be reviewed and promoted to main branch
- **Full tool suite**: Independent MCP connections, fresh skill loading
- **Governance**: Review → approve → promote workflow with delivery reports
- **No parent agent**: Worker is a standalone ggcode instance, not a sub-agent

---

---

## Peer agents (Room)

Peer agents are **main agents, not children**: `/agent spawn <role>` builds a complete
runtime per agent - its own workspace (a fresh worktree by default, or `--workspace`),
its own model, its own persisted session - and mounts it as a panel on the shared TUI.
The human and the agents talk in a **Room** (a chat with `@name` mentions); a small
**Room host** agent routes bare messages, spawns agents when no charter fits and keeps
plans. Unlike a subagent or a teammate, a peer agent has the full toolset, survives as
a session you can `/resume`, and is closed only by you or its spawner (`agent_close`).

```text
/agent spawn reviewer --workspace ../api --model glm-5.3 --charter "review every PR"
@reviewer please look at the failing test in user_test.go
```

Full guide: [peer-agents.md](peer-agents.md).

---

## Decision Guide

| When to use | Mechanism |
|---|---|
| Quick parallel task, shared context | **Subagent** |
| Long-lived team with multiple tasks, role-based | **Swarm Teammate** |
| Several full agents, each in its **own workspace / model / session**, coordinated by you in a chat Room | **Peer agents (Room)** - see below |
| Real-time question/coordination with other ggcode instances on LAN | **LAN Chat** (`lanchat` tool) |
| Fire-and-forget code editing in another workspace | **A2A Remote** (`a2a_remote` tool) |
| Delegate to external CLI agent (Claude, Codex, Copilot, etc.) | **Delegate** (`delegate` tool) |

### Shared-workspace collision alert

When several lanchat instances work in the **same directory** at once, every instance's system prompt automatically gains a salient iron-rules section (#4915, #4917): on git/svn trees the rules mandate worktree isolation + PR landing and forbid `stash`/`checkout`/`reset` and whole-tree staging on the shared tree; on non-versioned directories (nothing can be reverted) they mandate coordinate-first editing — prefer new files over rewrites, announce bulk changes in lanchat, DM the owning agent before touching foreign-modified files. The section is re-evaluated before every run (#4917): after a restart/resume the alert appears on the first message once LAN presence converges, and it refreshes as same-workspace peers join or leave. Single-agent workspaces get no injection (zero prompt cost). The rules name the currently online peers in that workspace so agents know who is beside them.

---

## Delegation coaching: removed

Earlier versions shipped three in-loop "orchestration gates" (orphaned delegation, serial delegation,
over-delegation) that injected reminders into the agent's context. They were removed together with the
rest of the guidance injectors (`internal/agent/delegation_orchestration.go` is gone); the loop no longer
nudges the model about *how* it delegates. The orchestration know-how now lives in the prompt rules above
and in the tools themselves. Record of the trim and of what deliberately stayed:
[`docs/design/guidance-injection-trim.md`](../design/guidance-injection-trim.md).
