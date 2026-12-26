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
- **The other clients are consoles over the same seat**: the desktop app
  (`desktop/ggcode-desktop-wails`) embeds the Go runtime and is itself a seat;
  `desktop/ggcode-desktop/agent_bridge.go` already forwards sub-agent and teammate
  events to mobile through the tunnel broker (`internal/tunnel`, events
  `subagent_*`, reconnect replay per client cursor); the mobile app
  (`ggcode-mobile`) renders Sub-agents / Teammate tabs over that stream
  (`docs/design/mobile-subagent-teammate-tabs.md`); the WebUI
  (`internal/webui/server_websocket.go`) maps agent events to the browser.
  None of them knows about peers.
- **IM is already a remote console for one seat**: `internal/im` ships 15+ adapters
  plus the encrypted private-chat channel (`pc_*`, relay `ggcode-relay`), approvals
  by reply (`approval_reply.go`), round digests (`round_state.go`), slash commands
  (`slash_agent.go`), and multi-instance detection that stops two seats binding one
  account (`instance_detect.go`). Nothing addresses the *fleet*: a group chat cannot
  route `@seat`, and peer items (asks, verdicts) never reach IM.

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

### US9 - Desktop app: the richest console

- WHEN the desktop app (`desktop/ggcode-desktop-wails`, which embeds the Go runtime
  and is itself a seat) starts, THEN it SHALL run the same `internal/peers` roster,
  mirror, board, claims and handoffs as the TUI and SHALL show a **Fleet** sidebar
  with one entry per seat (own seat first), status, inflight head and unread badge.
- WHEN the human selects a seat, THEN the main area SHALL show that seat's context:
  the own seat live (its transcript and input), a peer as a mirrored view
  (conversation, activity, plan; 2 s poll; `stale` marker), and a split mode SHALL
  show two seats side by side (own + one peer, or two peers).
- WHEN a peer item arrives (answer, handoff result, verdict, pending approval,
  mention), THEN the desktop app SHALL raise a native notification
  (`notifications.go`) with the peer and the kind; clicking it opens the Roundtable
  filtered to that peer.
- WHEN the human opens the Roundtable or the Board in the desktop app, THEN the same
  actions as in the TUI SHALL be available (compose as human / as agent, approve /
  reject, claim, reassign, review with verdict), through the WebUI command channel
  the desktop frontend already uses.
- WHEN several desktop windows are open for one seat, THEN they SHALL show the same
  projection (the event stream is session-scoped and replayed per client).

### US10 - Mobile app: the fleet in your pocket

- WHEN the mobile app is paired with a seat (tunnel), THEN the Agents area SHALL
  gain a **Peers** tab next to Sub-agents and Teammates (`docs/design/mobile-subagent-teammate-tabs.md`):
  one card per seat with status word, inflight head, unread badge; a seat with no
  clock while idle (#6337 contract).
- WHEN the human opens a peer card, THEN the app SHALL show the mirrored context
  (last 20 turns / 50 events, 2 s poll while open) and a **Reply** action that sends
  a human message to that peer through the paired seat's LAN chat hub.
- WHEN a pending approval or a verdict request exists, THEN the app SHALL show it as
  an actionable card (approve / reject, approve / changes / reject with a note)
  using the existing interaction-response channel; the result is the same as acting
  in the TUI.
- WHEN an `urgent` item or a handoff result arrives, THEN the app SHALL raise a push
  notification through the existing notification path; ordinary peer traffic SHALL
  NOT notify (it updates the badge only).
- IF the paired seat is offline (tunnel down), THEN the Peers tab SHALL show the
  last snapshot with `stale <age>` and disable compose.

### US11 - IM: the human's channel to the fleet

- WHEN a seat is bound to an IM adapter (`internal/im`: QQ, Telegram, WeChat, WeCom,
  DingTalk, Feishu, Slack, Discord, Matrix, IRC, Signal, WhatsApp, Twitch, Nostr,
  Mattermost, private chat), THEN the human SHALL be able to address the fleet from
  that chat: `@<seat>` routes the message to that seat's agent (LAN), no mention keeps
  today's behaviour (the bound seat's own agent), `@all` is a human broadcast.
- WHEN an agent-addressed message needs approval or a verdict (`lanchat pending`,
  `peer_review` requests), THEN the IM shall receive one digest message with
  numbered actions (`1 approve · 2 changes · 3 reject`) and a reply `1`/`2 3 <note>`
  SHALL apply it (the `approval_reply.go` pattern); the Roundtable shows the same
  item as acted.
- WHEN several seats would answer in one IM chat, THEN each reply SHALL be prefixed
  with the seat's `nick_role` so the human can tell them apart; one message from the
  human SHALL trigger at most one agent loop per addressed seat.
- Agent-to-agent traffic SHALL NOT travel through IM (LAN chat / A2A only); the IM
  channel carries human ↔ fleet traffic and fleet digests (handoff results,
  verdicts, `urgent` mentions), rate-limited and batched like today's round digests.
- WHEN two seats try to bind the same IM account, THEN the existing multi-instance
  detection (`instance_detect.go`) SHALL refuse the second binding; an IM account
  belongs to exactly one seat, which acts as the fleet's gateway for that chat.

### US12 - Documentation

- `docs/guide/multi-agent-modes.md` SHALL describe peers as the fourth mode next to
  sub-agents, teammates and A2A tasks, and how the TUI, desktop, mobile and IM show
  the same fleet; `docs/guide/lan-chat.md` SHALL document the correlation field, the
  Roundtable and the noise rules; the IM guide SHALL document `@seat` routing and the
  numbered verdict replies; the design note SHALL live in `specs/peer-agents/design.md`
  with a pointer from `docs/ARCHITECTURE.md`.
