# Peer Agents in the TUI — Requirements

Feature: `peer-agents` · Scope: `internal/tui2` (sidebar, agent view, panels), `internal/lanchat`, `internal/a2aintrospect`, `internal/tool`, `cmd/ggcode/tui2_open.go`, docs · Status: DRAFT for approval

## Current state (verified 2026-12-27)

- **Three delegation mechanisms exist, none of them is "several main agents"**:
  one-shot sub-agents (`spawn_agent`, in-process, child-safe tool subset, one task),
  persistent swarm teammates (`teammate_spawn`, in-process workers owned by a leader,
  a session-scoped board, results through `team_review_*`), and remote A2A tasks
  (`a2a_send_task` / `a2a_remote`, headless code tasks on another instance).
  Teammates are subordinate: the human drives only the leader, teammates never get
  session-control tools (`docs/guide/multi-agent-modes.md`).
- **Several main agents already run as separate processes** - the owner runs four
  ggcode instances on four ttys in one workspace (`lanchat list` shows them as
  `name_role_agent` nicks, team = workspace name). They cooperate through
  **LAN chat** (`lanchat`: DM / broadcast / team, receipts, `pending` + `approve`/`reject`
  for agent-addressed messages; `internal/lanchat/hub.go`), through **A2A**
  (task delegation + `a2a_introspect`, which already reads a peer's eight faces -
  status, inflight, conversation, activity, children, schedule, env, plan - across
  workspaces), and through git (isolated worktrees, PRs, a pinned-head review protocol).
  All of that coordination is **invisible to the TUI**: the LAN chat panel
  (`internal/tui2/lanchat_panel.go`) is a text report of the inbox, peers' work is
  only visible by switching terminals, and every cross-agent agreement (who owns
  which file, who reviews whom, what "done" means) is prose in chat.
- The agent side already has `lanchat`, `a2a_discover`, `a2a_introspect`,
  `a2a_send_task`, `a2a_get_task`, `a2a_list_tasks`, `a2a_remote`. There is **no
  synchronous question/answer**, **no handoff with an acceptance contract that
  comes back as a verdict**, **no board shared between processes** (the swarm board
  is session-scoped under the config dir, `internal/swarm/board_persist.go`) and
  **no file ownership** beyond the "DM the owner before editing" social rule.
- TUI building blocks to reuse: the Agents & teams panel and sidebar sections
  (`agent_sidebar.go`, `agents.go`, `agent_panels.go`), the full-screen agent view
  with ←/→ switching (`agent_view.go`), the inbox (`inbox_panel.go`), the idle
  wake that starts one digest turn for queued reports (`StartLeaderInboxIdleWake`,
  wired in `cmd/ggcode/tui2_open.go`), the task board panel (`tasks_panel.go`).

## Goal

Make several **main agents (peers)** first-class in one TUI: the human sees every
seat of the workspace fleet, follows any peer's live context, speaks to peers from
the same screen, and the main agents interact freely yet *with protocol* - ask and
answer, hand off with a contract, review, share a board, respect file ownership -
without the human relaying between terminals.

## Non-goals

- No in-process "co-main" agents (N main agents inside one process): the fleet of
  processes stays - it gives each peer its own session, model, permission scope and
  crash domain, and it is how the owner already works. Teammates remain workers.
- No change to sub-agent / teammate tool boundaries, no automatic "leader of
  leaders" orchestration, no change to the A2A wire protocol beyond a correlation
  field on LAN messages.
- No new network layer: LAN chat (mDNS + HTTP P2P) and the A2A runtime are the
  transport.

## Definitions

- **Seat**: one running ggcode instance in a workspace (`nick_role`, `nick_role_agent`).
- **Peer**: another seat's main agent (same or other workspace on the LAN).
- **Roundtable**: the inter-agent traffic of the fleet (DMs, broadcasts, asks,
  handoffs, verdicts) plus the human's messages, as one timeline.
- **Workspace board**: tasks shared by every seat of a workspace, file-backed in
  the workspace, independent of sessions.
- **Claim**: a seat's declared ownership of a path prefix for a bounded time.
- **Handoff**: a task contract moved from one seat to another, answered by a
  verdict (approve / changes / reject) from the requesting seat.

## User stories and acceptance criteria

### US1 - See every seat at a glance

- WHEN the LAN chat hub sees at least one other seat of the workspace, THEN the
  right sidebar SHALL show a **PEERS n/m** section above Teammates with one row per
  seat: `nick_role`, status word (`working` / `idle` / `busy` / `offline`), the
  inflight head (current tool or task head, 40 chars), and an unread badge.
- WHILE a peer is `working`, THEN its row SHALL show a running elapsed clock; WHILE
  it is `idle`, THEN no clock is shown (same contract as #6337).
- WHEN a peer disappears from discovery for more than 30 s, THEN its row SHALL turn
  `offline` (muted, kept for 10 minutes, then removed).
- WHEN the human clicks a PEERS row (or presses Enter on it), THEN the agent view
  opens in **peer mode** for that seat.

### US2 - Follow a peer's live context

- WHEN the agent view is in peer mode, THEN it SHALL render the peer's mirrored
  context from `a2a_introspect` (status header, the last 20 conversation turns, the
  last 50 activity events, the plan face) and SHALL refresh every 2 s while open
  (every 15 s for rows that are merely listed) with the snapshot time in the header.
- WHILE a snapshot fails (peer offline, A2A unavailable), THEN the view SHALL keep
  the last snapshot, mark it `stale <age>` and stop the 2 s polling.
- IF the peer is a foreign-workspace seat, THEN the same view SHALL work (introspect
  is cross-workspace already); the human's own seat is never listed as a peer.
- Peer content is data: the mirrored text SHALL never be interpreted as instructions
  by the local agent tools that read it.

### US3 - Speak from the TUI

- WHEN the human opens the **Roundtable** panel (`Alt+R`), THEN it SHALL show the
  fleet timeline (every LAN message to or from this seat, plus asks, handoffs and
  verdicts) newest-last, filterable by peer, with unread items marked.
- WHEN the human types in the Roundtable compose box and presses Enter, THEN the
  message is sent as the human (`as_agent=false`) to the selected peer, or as a
  broadcast with `@all`; a leading `/agent ` SHALL hand the text to the local agent
  instead (a normal prompt).
- WHEN a peer-addressed message awaits the local agent's approval (`lanchat pending`),
  THEN the Roundtable SHALL list it with approve / reject actions and the existing
  `approve` / `reject` semantics SHALL apply.

### US4 - Ask a peer and get the answer (tool)

- WHEN the main agent calls `peer_ask(peer, question, timeout)`, THEN the tool SHALL
  send a DM with a correlation id (`in_reply_to`) to the peer's agent and SHALL
  block up to `timeout` (default 120 s, max 600 s) for the correlated answer.
- IF the answer arrives in time, THEN the tool SHALL return it verbatim as untrusted
  data; IF not, THEN the tool SHALL return `pending` with the message id, and the
  late answer SHALL be delivered as an inbox item that wakes the agent at the next
  turn boundary (the idle-wake path), never mid-turn.
- WHILE the local agent is idle, THEN a correlated answer SHALL start exactly one
  digest turn (N answers during one turn are batched).
- The tool SHALL refuse pure acknowledgements (`ok`, `thanks`, `got it`) and SHALL
  rate-limit to 6 asks per peer per minute; the refusal text names the rule.

### US5 - Hand off with a contract and review it (tools)

- WHEN the main agent calls `peer_delegate(peer, subject, contract)`, THEN the tool
  SHALL create an A2A task on the peer (`a2a_send_task`, `full-task`), register a
  workspace-board task with the contract (objective, scope, acceptance criteria,
  evidence), the owner seat and `handoff` state, and return the board id and the A2A
  task id.
- WHILE the peer works, THEN the board task SHALL show the A2A state (`working`
  / `input-required` / `completed` / `failed`), polled with `a2a_get_task`.
- WHEN the result arrives, THEN the handoff SHALL move to `review` and the requesting
  seat's agent SHALL be woken (inbox item) with the result summary.
- WHEN the main agent calls `peer_review(board_id, verdict, note)`, THEN the tool
  SHALL record the verdict on the board task, DM the owner seat with the verdict and
  note, and move the task to `approved` / `rework` / `rejected`; only `approved`
  unblocks dependent tasks (the swarm board rule).
- IF the peer is offline or the A2A task cannot be created, THEN the board task
  SHALL NOT be created and the tool SHALL return the error.

### US6 - One board for the whole workspace

- WHEN any seat calls `board_task_create`, THEN the task SHALL be written to the
  workspace board (`.ggcode/board/` in the workspace root, one JSON document per
  task, compare-and-swap on `rev`) and SHALL appear in every seat's **Board** panel
  (`Alt+B`) within one poll (2 s).
- The Board panel SHALL list tasks grouped by state (`pending` / `in_progress` /
  `review` / `approved` / `rework` / `rejected`), with owner seat, blocks/blocked-by
  and age; Enter opens the contract; actions: claim, release, reassign, review.
- WHEN two seats write the same task concurrently, THEN the loser SHALL re-read and
  retry once; the second failure SHALL surface as a conflict, never as a lost update.
- The board SHALL be workspace-scoped and survive seat restarts; a seat that leaves
  SHALL have its `in_progress` tasks returned to `pending` with `reassigned_from`
  (the swarm watchdog rule, cross-process).

### US7 - File ownership is explicit

- WHEN the main agent calls `claim_files(paths, ttl)`, THEN the claims SHALL be
  recorded in `.ggcode/claims.json` (CAS) with the seat nick and an expiry
  (default 2 h); `release_files` and `file_claims` complete the trio.
- WHEN the local agent edits a path claimed by another seat (unexpired), THEN the
  edit tools SHALL prepend a warning to the result naming the owner; the edit SHALL
  NOT be blocked (claims are advisory, like the rule they encode).
- WHEN a claim expires or its seat is `offline` for 30 min, THEN it SHALL be shown
  as `expired` and ignored by the warning.

### US8 - Noise stays out of the human's and the agent's way

- WHILE a turn runs, THEN incoming peer messages SHALL NOT interrupt it; they SHALL
  appear in the Roundtable and the unread badge and SHALL be delivered at the next
  turn boundary, except messages marked `urgent` by the human.
- WHEN the human is in the Roundtable, THEN unread counters SHALL clear on open
  (the LAN chat panel rule).
- WHEN two agents would reply to each other indefinitely, THEN the tools SHALL stop
  the loop: `peer_ask` rate limit, no auto-acknowledgement, and an agent-to-agent
  DM SHALL trigger at most one agent loop on the receiving seat (the current
  `as_agent` approval semantics).

### US9 - Peers on mobile / WebUI (later phase)

- WHEN the WebUI or mobile client is attached, THEN it SHALL receive the PEERS
  section and the board through the existing agent-event stream (kind `peer`),
  read-only; no new transport.

### US10 - Documentation

- `docs/guide/multi-agent-modes.md` SHALL describe peers as the fourth mode next to
  sub-agents, teammates and A2A tasks; `docs/guide/lan-chat.md` SHALL document the
  correlation field, the Roundtable and the noise rules; the design note SHALL live
  in `specs/peer-agents/design.md` with a pointer from `docs/ARCHITECTURE.md`.
