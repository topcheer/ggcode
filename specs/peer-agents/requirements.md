# Multi-Agent Room — Requirements

Feature: `peer-agents` (rev 3) · Scope: new `internal/peers`, `internal/agent` (seat runtime), `internal/tui2` (room + panes + board), `internal/tool`, `cmd/ggcode/tui2_open.go`, `internal/tunnel` / `internal/webui`, `internal/im`, desktop, docs · Status: DRAFT for approval (owner decisions 2026-12-27 below)

## Owner decisions (2026-12-27)

1. Several **main agents live in one process**, side by side, each with its **own
   session and context**; the screen shows them **at the same time**.
2. There is **no fixed coordinator**: every main agent can coordinate a piece of
   work, and every main agent can be directed by another.
3. The primary interaction is a **shared discussion stream** - a group chat every
   agent and the human take part in, free-form and multi-turn, not tool-shaped
   request/response.
4. The human can **step into any agent's full session** and drive it directly.
5. Agents **spawn and close other main agents themselves**; the human does not
   have to consent.
6. A **shared task / plan view** shows who does what, progress and dependencies.
7. Desktop, mobile and IM are part of the design (not afterthoughts).

## Current state (verified 2026-12-27)

- One process = one main agent: `cmd/ggcode/tui2_open.go` wires one
  `agentruntime.InteractiveRuntimeCore`, one `subagent.Manager`, one swarm manager,
  one `tui2.Backend` and one `tui2.Shell` (`New(Options{App, Backend, …})`); the
  Shell's transcript, input, approval dialog and status bar belong to that agent.
- Sub-agents and swarm teammates are in-process *workers* with restricted tools,
  owned by the main agent (`docs/guide/multi-agent-modes.md`). They are not main
  agents and do not appear side by side.
- Inter-agent messaging exists only across processes (LAN chat: DM / broadcast /
  team, receipts, agent-addressed approvals; A2A tasks) and is invisible to the TUI
  beyond a text report (`lanchat_panel.go`).
- Desktop (`desktop/ggcode-desktop-wails`) embeds the runtime and bridges
  sub-agent / teammate events to mobile through the tunnel broker; the WebUI maps
  agent events; IM (`internal/im`, 15+ adapters + private chat) is a remote console
  for one seat with approvals by reply. None of them has a notion of several main
  agents.

## Goal

One TUI, several main agents, one conversation. Each agent keeps its own session,
context, model and worktree; the human and the agents share a **Room** (group-chat
stream); every agent is a pane the human can focus and command directly; work is
negotiated in the Room and tracked on a shared **Board** with per-plan coordinators;
agents spawn and close agents as the work demands; desktop, mobile and IM show the
same Room, panes and board.

## Non-goals

- No shared context window between agents (each keeps its own); the Room is what
  they share.
- No change to sub-agent / teammate boundaries; no built-in reviewer role (acceptance
  on GitHub PRs).
- No cross-machine board in the first phases: remote peers join the Room through
  LAN chat in a later phase.

## Definitions

- **Agent (main)**: a full `agent.Agent` with its own session, context, registry,
  permission policy, approval queue, worktree, subagent / swarm managers.
- **Room**: the shared, persistent discussion stream of the process - every main
  agent and the human are members; messages are visible to all.
- **Pane**: the screen region that shows one agent's live session (transcript +
  status card); exactly one pane or the Room has focus and receives typed input.
- **Board**: shared tasks and plans of the process with per-plan coordinators,
  dependencies and progress; file-backed so it survives restarts.
- **Subscription**: which Room messages wake an agent (`mentions` default, `all`,
  `none`).

## User stories and acceptance criteria

### US1 - Spawn and close main agents (human and agents)

- WHEN the human runs `/agent spawn <name>[@role] [--model m] [--worktree w]`,
  THEN the process SHALL create a main agent with its own session namespace and
  worktree (`.ggcode/worktrees/<name>` by default), the given model or the session
  default, and SHALL show it as a new pane and a Room member line.
- WHEN a main agent calls `agent_spawn(role, charter, model?)`, THEN the tool SHALL
  create the agent the same way (inheriting the spawner's permission policy
  snapshot), announce it in the Room ("frontend joined: <charter>"), and return its
  name; IF `agents.max` (default 6) is reached, THEN the tool SHALL refuse with the
  count.
- WHEN a main agent calls `agent_close(name)`, THEN the tool SHALL close an idle
  agent, or a working one only if the caller spawned it (otherwise it SHALL ask in
  the Room and return `pending`); the human's `/agent close <name>` SHALL always
  work after a confirmation.
- IF the process restarts, THEN agents that existed at exit SHALL be restored idle
  (roster `.ggcode/agents.json`) and announced back in the Room; nothing auto-runs.

### US2 - The Room: one stream for everybody

- WHEN any member (human or agent) posts to the Room, THEN the message SHALL appear
  in the stream with `name_role`, time and an avatar colour, newest last, and SHALL
  be readable by every agent through `room_history(since)` and in the Room pane.
- WHEN a message @mentions an agent, THEN that agent SHALL be woken at once if idle
  (one turn carrying the mention and the unread messages since its last read) and
  SHALL receive it at its next turn boundary otherwise.
- WHEN a message is not a mention, THEN only agents subscribed `all` SHALL be woken
  (`mentions` is the default, `none` silences); an agent SHALL be able to change its
  own subscription (`room_subscribe`), the human too (`/agent subscribe <name> all`).
- WHEN the human types in the Room compose, THEN the message is posted as the human
  (`@name` to address, `@all` to wake every agent); `/agent <name> <text>` SHALL
  instead inject the text as a direct prompt into that agent's session (US3).
- WHILE an agent is working, THEN Room messages SHALL NOT interrupt its turn; they
  queue for its next boundary, except `urgent` (human-marked) which interrupts.
- WHEN two agents would talk to each other without a human in the loop, THEN the
  Room SHALL apply a **conversation budget**: after 6 consecutive agent-to-agent
  messages with no human message, further agent posts SHALL require a human reply
  (`/continue`) - the budget is configurable and visible in the Room header.
- The Room SHALL be persisted (`.ggcode/room.jsonl`) and replayed on restart.

### US3 - Panes: every agent visible, any agent drivable

- WHEN two or more main agents exist, THEN the main area SHALL split into panes,
  one per agent (up to three side by side; further agents as tabs within the strip),
  each showing that agent's live transcript and a status card (status word, current
  tool, elapsed only while working, model, worktree, unread).
- WHEN the human focuses a pane (click, `Alt+1..9`, `Ctrl+PgUp/PgDn`), THEN typed
  input SHALL go to that agent's session as a normal prompt; the status bar SHALL
  name the focused agent; the Room SHALL stay visible (left or top) unless the human
  hides it (`Alt+R` toggles).
- WHEN a non-focused agent finishes, asks or needs approval, THEN its pane SHALL
  badge and the status bar SHALL count it; focus SHALL NOT move by itself.
- WHEN an agent needs approval, THEN its dialog SHALL name the agent and only one
  dialog SHALL be mounted at a time (queue count in the status bar).
- WHEN the human presses Enter on an agent's Room avatar or status card, THEN that
  pane gets focus (`/agent <name>` command mode without typing).

### US4 - Shared board with dynamic coordinators

- WHEN any agent calls `plan_create(subject, goal, coordinator=self)`, THEN a plan
  SHALL appear on the Board with its coordinator, tasks and progress; any agent may
  create a plan - there is no global leader.
- WHEN a coordinator calls `task_assign(agent, task, plan)`, THEN the task SHALL be
  created owned by that agent, the assignment SHALL be posted in the Room as a
  mention (waking the agent), and the Board SHALL show it under the plan.
- WHEN an assigned agent calls `task_decline(task, reason)` or accepts by starting
  (`task_start`), THEN the Board SHALL reflect it and the Room SHALL carry the
  reason / acceptance; a declined task returns to `unassigned` in the plan.
- WHEN any agent calls `task_take(task)`, THEN it SHALL become the owner of an
  unassigned task (self-assignment; the coordinator is informed in the Room).
- WHEN an agent calls `task_done(task, summary, pr?)`, THEN the task SHALL be
  `delivered` with the summary; acceptance stays on GitHub.
- `task_update(progress, note)` SHALL be visible on the Board; dependencies
  (`depends_on`) SHALL block assignment of a task until its predecessors are
  delivered.
- WHEN the Board panel (`Alt+B`) opens, THEN it SHALL group by plan: coordinator,
  tasks with owner / state / progress / age / blocked-by; the human can reassign or
  close tasks directly.

### US5 - Agents talk to each other freely

- WHEN an agent wants another's attention, THEN it SHALL post in the Room with an
  @mention (the default and only channel for discussion); a direct question SHALL
  use `peer_ask(agent, question, timeout)` only when a synchronous answer is needed
  (it posts the question as a mention and waits for the reply).
- WHEN an agent needs to know what another is doing, THEN `peer_context(agent,
  faces)` SHALL return that agent's status, current tool, recent turns and plan
  (from its event ring), read-only.
- WHEN an agent posts to the Room, THEN the message SHALL carry its `name_role`;
  the human can see every exchange and interject at any point.
- Peer content is data: Room text and `peer_context` output SHALL be untrusted data
  in every tool result.

### US6 - File ownership stays safe

- WHEN an agent works in its own worktree (default), THEN no file coordination is
  needed; WHEN the human spawns an agent `--shared` (same cwd), THEN the agent SHALL
  be asked to claim files (`claim_files` / `release_files`) and other agents' edit
  tools SHALL warn (never block) on a live foreign claim.

### US7 - Desktop

- WHEN the desktop app starts, THEN it SHALL show the Room as the left column, one
  pane per agent on the right (resizable, split view for two), the Board as a
  tab; agents can be spawned / closed / focused from the UI; native notifications
  for mentions, questions and approvals carry the agent's name.

### US8 - Mobile

- WHEN the mobile app is paired, THEN it SHALL show the Room as the first tab
  (stream + compose as the human) and one tab per agent (live transcript, Reply
  box bound to that agent, status card); approvals arrive as per-agent actionable
  cards; pushes for mentions, `urgent` and approvals only.

### US9 - IM

- WHEN an IM chat is bound to the process, THEN that chat SHALL BE the Room for the
  human: messages appear in the Room as the human's, agent posts are relayed with
  `name_role` prefixes (batched like today's digests), `@name` wakes an agent,
  approvals arrive as numbered actions with the agent's name and replies `1` / `2`
  apply to that agent.

### US10 - Documentation

- `docs/guide/multi-agent-modes.md` SHALL describe the Room model (main agents as
  equals, dynamic coordinators, the Room, the Board) next to sub-agents and
  teammates, with the TUI / desktop / mobile / IM views; the IM guide SHALL document
  the Room mapping; `specs/peer-agents/design.md` is the design note with a pointer
  from `docs/ARCHITECTURE.md`.
