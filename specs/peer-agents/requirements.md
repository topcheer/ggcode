# Multi-Agent Room — Requirements

Feature: `peer-agents` (rev 6) · Scope: new `internal/peers`, `internal/agent` (per-agent runtime), `internal/tui2` (Room view + agent panels), `internal/tool`, `cmd/ggcode` (host wiring), `internal/tunnel` / `internal/webui`, `internal/im`, desktop, docs · Status: DRAFT for approval (owner decisions 2026-12-27 below)

## Owner decisions (2026-12-27)

1. Several **main agents live in one process**, side by side, each with its **own
   session and context**.
2. There is **no fixed coordinator** for work: every main agent can coordinate a
   piece of work, and every main agent can be directed by another. (The **Room
   agent** below is a host that routes messages and manages participation - it
   does not own work.)
3. The primary interaction is a **shared discussion stream** - a group chat every
   agent and the human take part in, free-form and multi-turn, not tool-shaped
   request/response.
4. The human can **step into any agent's full session** and drive it directly.
5. Agents **spawn and close other main agents themselves**; the human does not
   have to consent.
6. A **shared task / plan view** shows who does what, progress and dependencies.
7. Desktop, mobile and IM are part of the design (not afterthoughts).
8. Each agent has its **own independent workspace**, exactly like a separate
   instance today: its own directory, config, sessions, `.ggcode/`, cwd and
   tools scoped to that directory (it may be another repo entirely), and its own
   **model settings** - vendor / endpoint / model / reasoning effort - exactly like
   a standalone instance's session. The Room, the Board and the agent roster are
   **keyed by the host workspace but stored under the global ggcode home** - the
   same convention as sessions (`~/.ggcode/sessions` with a `workspace` field) -
   never inside the repository.
9. There is **no agent cap**.
10. The **group chat is the landing view**; its right sidebar lists the agents
    and each agent's workspace. Clicking an agent opens that agent's own panel,
    which looks **exactly like today's single instance**, plus a button to go
    back to the group chat.
11. The Room needs intelligence: a **Room agent** receives bare human messages
    and decides who acts, spawns agents when nobody fits, answers fleet
    questions and offers catch-up summaries - a host, not a work coordinator.

## Current state (verified 2026-12-27)

- One process = one main agent in one workspace: `cmd/ggcode/tui2_open.go` wires
  one `agentruntime.InteractiveRuntimeCore` (built from the workspace's config and
  session store), one `subagent.Manager`, one swarm manager, one `tui2.Backend`
  and one `tui2.Shell` (`New(Options{App, Backend, …})`). Running a second agent
  in another directory means starting a second `ggcode` process there.
- Sub-agents and swarm teammates are in-process workers owned by the main agent
  (`docs/guide/multi-agent-modes.md`); they are not main agents.
- Inter-agent messaging exists only across processes (LAN chat, A2A) and is
  invisible to the TUI beyond a text report (`lanchat_panel.go`).
- Desktop embeds the runtime; the WebUI maps agent events; IM is a remote console
  for one instance with approvals by reply. None has a notion of several main
  agents.

## Goal

One TUI, several main agents, one conversation. Every agent is a full instance
bound to its own workspace; the human lands in the **Room** (group chat) with the
agent list at hand, opens any agent's panel to drive it directly, and goes back
to the Room with one click; work is negotiated in the Room and tracked on a shared
**Board**; agents spawn and close agents as the work demands; desktop, mobile and
IM show the same Room, agent list and board.

## Non-goals

- No shared context window between agents; the Room is what they share.
- No change to sub-agent / teammate boundaries; no built-in reviewer role:
  acceptance of delivered work is the **human's** (optionally delegated per plan to
  its coordinator agent) and tool-agnostic - a PR / MR link is evidence when the
  project has one, never a requirement.
- No agent cap (owner decision); memory is the user's call, the UI only informs.
- Cross-machine agents join the Room in a later phase.

## Definitions

- **Agent (main)**: a full `agent.Agent` bound to a workspace directory - its own
  session store, config, registry, permission policy, approval queue, cwd, subagent
  and swarm managers, exactly as a standalone instance started in that directory.
- **Host workspace**: the directory the process was started in; it is the key
  under which the Room, the Board and the agent roster are stored in the ggcode
  home (`~/.ggcode/rooms/<workspace-key>/`).
- **Room**: the shared, persistent discussion stream of the process - every main
  agent and the human are members.
- **Room view**: the landing screen - the Room stream with the agents list (and
  each agent's workspace) in the right sidebar.
- **Agent panel**: the screen of one agent - identical to today's single-instance
  UI, plus a "back to Room" button.
- **Board**: shared plans and tasks with per-plan coordinators and dependencies.
- **Subscription**: which Room messages wake an agent (`mentions` default, `all`,
  `none`).

## User stories and acceptance criteria

### US1 - Agents with their own workspace; spawn and close (human and agents)

- WHEN the human runs `/agent spawn <name>[@role] [--workspace <dir>] [--model m]`,
  THEN the process SHALL create a main agent bound to `dir` - `dir` may be
  relative (`../xxx`, resolved against the host workspace the way
  `session.NormalizeWorkspacePath` does) with **Tab completion of directories** as
  the human types; when `--workspace` is omitted, a fresh git worktree of the host
  workspace (`.ggcode/worktrees/<name>`) - built from that directory's config,
  session store and cwd exactly as a standalone instance started there; the agent
  SHALL appear in the Room ("joined: <role>, <workspace>") and in the agents list.
- WHEN an agent is spawned (human or tool), THEN a **session picker** SHALL list
  the existing sessions of that agent's workspace (title, age, message count)
  with **keyword search** on title and content, plus "new session"; the chosen
  session SHALL be the agent's active session (its transcript restored as today's
  `/resume`); the tool form takes `session_id` and the human form opens the
  picker after the workspace is known (skippable with `--new`/`--session <id>`).
- WHEN an agent runs, THEN its tools, skills, config, `GGCODE.md`, sessions and
  `.ggcode/` SHALL be those of its own workspace; it SHALL NOT see the host
  workspace unless that is its workspace.
- WHEN an agent is created, THEN its model settings SHALL resolve exactly like a
  standalone instance's session in that workspace (workspace config, then the
  explicit `--model` override); `/model`, reasoning effort and provider settings
  inside an agent panel SHALL apply to **that agent only** and persist with its
  session like today.
- WHEN a main agent calls `agent_spawn(role, charter, workspace?, model?)`, THEN
  the tool SHALL create the agent the same way (inheriting the spawner's
  permission policy snapshot), announce it in the Room and return its name; there
  SHALL be no count limit.
- WHEN a main agent calls `agent_close(name)`, THEN the tool SHALL close an idle
  agent, or a working one only if the caller spawned it (otherwise it SHALL ask in
  the Room and return `pending`); the human's `/agent close <name>` SHALL always
  work after a confirmation.
- IF the process restarts, THEN agents that existed at exit SHALL be restored idle
  from the host workspace's `.ggcode/agents.json`; an agent whose workspace is
  missing SHALL be shown as `unavailable` with the path; nothing auto-runs.

### US2 - The Room: one stream for everybody

- WHEN the process has more than one agent (or the human presses `Alt+R`), THEN the
  landing view SHALL be the Room view: the stream in the main area, the agents list
  in the right sidebar, a compose box at the bottom.
- WHEN any member (human or agent) posts to the Room, THEN the message SHALL appear
  in the stream with `name_role`, time and an avatar colour, newest last, and SHALL
  be readable by every agent through `room_history(since)` and in the Room view.
- WHEN the human posts a message **without** a mention, THEN it SHALL be
  delivered to the **Room agent** (the Room's host, US2b) while two or more agents
  exist; with a single agent it SHALL go to that agent directly (today's chat).
  Agents subscribed `all` also read it at their next wake.
- WHEN a message @mentions an agent, THEN that agent SHALL be woken at once if idle
  (one turn carrying the mention and the unread messages since its last read).
- WHILE an agent is working, THEN a message addressed to it SHALL be **inserted
  into its next LLM round** - the same mechanism as a message typed into its panel
  while it runs (steering) - so it reacts mid-task without interrupting the current
  tool call or model call; nothing interrupts a running turn (as today, only the
  human can cancel).
- WHEN a message is not a mention, THEN only agents subscribed `all` SHALL be woken
  (`mentions` is the default, `none` silences); an agent SHALL be able to change its
  own subscription (`room_subscribe`), the human too (`/agent subscribe <name> all`).
- WHEN the human types in the Room compose, THEN the message is posted as the human
  (`@name` to address, `@all` to wake every agent, no mention = the Room agent, US2b);
  `/agent <name> <text>` SHALL inject the text as a direct prompt into that
  agent's session without posting to the Room (US3).
- WHEN agents talk to each other without a human in the loop, THEN the Room SHALL
  apply a **conversation guard**: after 6 consecutive agent-to-agent messages with
  no human message **and no activity** (no tool call, no board change in those
  turns), further agent posts SHALL require a human reply (`/continue`) - purely
  conversational ping-pong stops, working conversations never do; configurable
  and visible in the Room compose line.
- The Room SHALL be persisted under the ggcode home keyed by the host workspace
  (`~/.ggcode/rooms/<workspace-key>/room.jsonl`, the sessions convention) and
  replayed on restart; starting again in the same directory SHALL show the same
  Room, another directory another Room.

### US2b - The Room agent (the Room's host)

- The Room SHALL have one intelligent member, the **Room agent** (`room`), that
  makes the Room work without a human having to know who to address: it receives
  every bare human message and decides what happens next.
- WHEN the Room agent receives a bare message, THEN it SHALL do one of: answer
  itself when the message is about the Room / the fleet ("who is doing what",
  "summarize", "what did I miss") from the fleet read model; @-mention the agent
  or agents that should act, with a crisp restatement of the request; spawn a new
  agent (`agent_spawn`) when nobody fits and say so in the Room; or, when the human
  asks for work to be coordinated, create a plan / assign tasks like any agent.
- The Room agent SHALL NOT do the work itself: its tools are the Room / fleet
  tools (`room_say`, `room_history`, `peer_context`, `agent_spawn`, `agent_close`
  for agents it spawned, `plan_*`, `task_*`, `fleet_summary`) - no file edits, no
  commands.
- The Room agent SHALL be visible: a row in the agents list (role `room`, model,
  "host"), openable like any panel so the human can see why it routed a message
  the way it did; addressable with `@room`.
- WHEN the human returns after agent activity, THEN the Room agent SHALL offer a
  one-paragraph summary of what happened (on `@room 刚才发生了什么` or a
  "catch up" action in the Room view).
- The Room agent SHALL use the configured `agents.roomModel` (default: the
  session's default model; a cheaper model is a one-line change) and its own small
  session (`room-host`), persisted with the Room.
- IF the Room agent fails, THEN bare messages SHALL be shown with an error row and
  the human can still @ any agent directly; the Room agent is restarted by the next
  bare message.

### US3 - Agents list and agent panels

- WHEN the Room view is shown, THEN the right sidebar SHALL list every agent with
  its status dot and status word, the current tool and a clock **only while
  working** (#6337), its model, its **workspace path** and an unread / approval
  badge; Enter or click opens that agent's panel.
- WHEN an agent panel is open, THEN it SHALL be identical to today's
  single-instance UI for that agent - its transcript, input box, sessions sidebar,
  settings, `/model` and reasoning controls, dialogs, status bar - plus a
  **"← Room" button** in the header (and `Alt+R`); typing goes to that agent's
  session as a normal prompt.
- WHEN the human presses the back button or `Alt+R`, THEN the Room view SHALL
  return without losing the agent's state; switching back to the agent SHALL be
  instant.
- WHEN a non-open agent finishes, asks or needs approval, THEN its row in the
  agents list SHALL badge and the status bar SHALL count it; the view SHALL NOT
  switch by itself.
- WHEN an agent needs approval, THEN its dialog appears in its panel and SHALL name
  the agent; only one dialog SHALL be mounted at a time (queue count in the status
  bar); the agents list shows `⚠` on the waiting agent.
- WHEN only the home agent exists, THEN the TUI SHALL behave exactly as today
  (the Room view is reachable with `Alt+R`).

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
- WHEN an agent calls `task_done(task, summary, evidence)`, THEN the task SHALL
  be `delivered` with its evidence (what changed, commands run, a PR / MR link
  when the project has one - none required).
- WHEN a task is `delivered`, THEN the **human** SHALL accept or reopen it from
  the Board (`accept` / `reopen` with a note); IF the human delegated acceptance
  of a plan to its coordinator, THEN that coordinator agent may `task_accept`
  for that plan's tasks only. Acceptance is tool-agnostic.
- `task_update(progress, note)` SHALL be visible on the Board; dependencies
  (`depends_on`) SHALL block assignment of a task until its predecessors are
  delivered.
- WHEN the Board panel (`Alt+B`) opens, THEN it SHALL group by plan: coordinator,
  tasks with owner / state / progress / age / blocked-by; the human can accept /
  reopen, reassign or close tasks directly and delegate a plan's acceptance.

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

### US6 - Workspaces stay separate

- WHEN agents work in their own workspaces (the default), THEN no file coordination
  is needed - their cwd, git state and edits are independent; a task whose files
  span workspaces SHALL name the workspace in the contract.
- WHEN two agents share one directory (`--workspace` pointing at the same path),
  THEN they SHALL be asked to claim files (`claim_files` / `release_files`) and
  other agents' edit tools SHALL warn (never block) on a live foreign claim.

### US7 - Desktop

- WHEN the desktop app starts, THEN it SHALL show the Room as the landing view
  (stream + agents list with workspaces); clicking an agent opens its full panel
  (identical to the single-instance desktop UI) with a back button; the Board is a
  tab; agents can be spawned (with a workspace picker) / closed / focused from the
  UI; native notifications for mentions, questions and approvals carry the agent's
  name; the spawn dialog includes the session picker with keyword search.

### US8 - Mobile

- WHEN the mobile app is paired, THEN it SHALL show the Room as the first tab
  (stream + compose as the human, agents list with workspaces), and tapping an
  agent opens its panel (live transcript, Reply box bound to that agent, status
  card, back button); approvals arrive as per-agent actionable cards; pushes for
  mentions, `urgent` and approvals only; spawning from the phone offers the same
  session picker with keyword search.

### US9 - IM

- WHEN an IM chat is bound to the process, THEN that chat SHALL BE the Room for the
  human: messages appear in the Room as the human's, agent posts are relayed with
  `name_role` prefixes (batched like today's digests), `@name` wakes an agent,
  approvals arrive as numbered actions with the agent's name and replies `1` / `2`
  apply to that agent.

### US10 - WebUI

- WHEN the WebUI is opened (local or through the tunnel), THEN it SHALL be the
  **fleet console for the whole process** - one URL: the Room as the landing view
  (stream + compose as the human, agents list with status / model / workspace), a
  Board view, and clicking an agent opens **that agent's full WebUI** (its chat,
  sessions of its workspace, settings, approvals - as today) with a back button.
- Spawn / close / catch-up SHALL be available from the WebUI (workspace picker with
  relative paths, session picker with keyword search); approvals are per-agent
  cards; the mobile app renders the same events.

### US11 - LAN chat identity

- The process SHALL keep **one** LAN identity (`name_role`, as today); it belongs
  to the **process (the fleet)**, not to the home agent.
- WHEN a LAN message arrives without an agent name, THEN it SHALL enter the Room
  as a post from the remote peer and be routed like a bare message (Room agent);
  `@<agent>` SHALL route to that agent.
- WHEN an agent posts to a remote peer, THEN the message SHALL be sent under the
  process identity with the agent's name attached (`<nick>/<agent>` in the text or
  a `from_agent` field) so the peer knows who spoke.
- `/nick`, team and LAN config SHALL remain process-level (home-only tools).

### US12 - Documentation

- `docs/guide/multi-agent-modes.md` SHALL describe the Room model (main agents as
  equals with their own workspaces, the Room agent, dynamic coordinators, the Room,
  the Board, human acceptance) next to sub-agents and teammates, with the TUI /
  WebUI / desktop / mobile / IM views; the IM and LAN guides SHALL document the
  Room mapping and the process identity; `specs/peer-agents/design.md` is the
  design note with a pointer from `docs/ARCHITECTURE.md`.
