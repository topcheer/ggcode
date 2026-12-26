# Peer Agents in the TUI — Requirements

Feature: `peer-agents` · Scope: `internal/agent` (seat runtime), new `internal/peers`, `internal/tui2`, `internal/lanchat`, `internal/tool`, `cmd/ggcode/tui2_open.go`, `internal/tunnel` / `internal/webui`, `internal/im`, desktop, docs · Status: DRAFT for approval (rev 2: co-main seats in one process, owner decision 2026-12-27)

## Current state (verified 2026-12-27)

- **Three delegation mechanisms exist, none of them is "several main agents"**:
  one-shot sub-agents (`spawn_agent`, in-process, child-safe tool subset, one task),
  persistent swarm teammates (`teammate_spawn`, in-process workers owned by a leader,
  a session-scoped board, results through `team_review_*`), and remote A2A tasks
  (`a2a_send_task` / `a2a_remote`, headless code tasks on another instance).
  Teammates are subordinate: the human drives only the leader, teammates never get
  session-control tools (`docs/guide/multi-agent-modes.md`).
- **One process = one main agent.** `cmd/ggcode/tui2_open.go` builds one runtime
  (agent, session, subagent manager, swarm manager, lanchat hub, tunnel host) and one
  `tui2.Shell` whose transcript, input box, approval dialog and status bar belong to
  that agent. The owner runs four processes on four ttys to get four main agents;
  they cooperate through **LAN chat** (`internal/lanchat/hub.go`: DM / broadcast /
  receipts / `pending` approvals), **A2A** (`a2a_send_task`, `a2a_introspect` with
  eight faces) and git (worktrees, PRs, a pinned-head review protocol) - all of it
  invisible to the TUI and relayed by the human between terminals.
- **The other clients are consoles over that one seat**: the desktop app
  (`desktop/ggcode-desktop-wails`) embeds the Go runtime; `agent_bridge.go` forwards
  sub-agent / teammate events to mobile through the tunnel broker; the mobile app
  renders Sub-agents / Teammate tabs; the WebUI maps agent events to the browser.
  **IM** (`internal/im`, 15+ adapters plus the encrypted private-chat channel) is a
  remote console for one seat with approvals by reply (`approval_reply.go`) and
  multi-instance detection (`instance_detect.go`). Nothing knows about peers.
- Tool gap for agent-to-agent work: no synchronous question/answer, no handoff with
  a contract between equals, no board shared beyond one session's swarm, no file
  ownership beyond the "DM the owner before editing" social rule.

## Goal

**Several main agents (seats) live in one process and one TUI**, as equals: each
keeps its own session, model, permission scope and worktree; the human drives any of
them from the same screen (tabs), sees all of them at once, and the seats interact
freely yet with protocol - ask and answer, hand off with a contract, report back,
share a board, respect file ownership. Seats on other machines (LAN) join the same
roster as remote peers. Desktop, mobile and IM show the same fleet.

## Non-goals

- No change to sub-agent / teammate tool boundaries; seats are not teammates.
- No automatic "leader of leaders": seats are equals; the human is the only one who
  spawns, closes or reassigns seats (an agent may *propose* a seat).
- No cross-machine shared board in the first phases: the board is per workspace
  (file-backed), remote peers see it through the owning seat's `plan` face.
- Reviews stay on GitHub PRs (owner decision): no `peer_review` tool.

## Definitions

- **Seat**: a main agent hosted by this process - full `agent.Agent` with its own
  session, worktree, model override, permission policy and approval queue.
- **Home seat**: the seat the process starts with (the today's main agent).
- **Remote peer**: a main agent on another ggcode instance on the LAN.
- **Fleet**: home seat + co-main seats + remote peers, one roster.
- **Roundtable**: the inter-agent traffic of the fleet (DMs, asks, answers, handoffs,
  reports) plus the human's messages, as one timeline.
- **Workspace board**: tasks shared by the seats of a workspace, file-backed.
- **Claim**: a seat's declared ownership of a path prefix for a bounded time.

## User stories and acceptance criteria

### US1 - Spawn and close seats from the TUI

- WHEN the human runs `/peer spawn <name>[@role] [--model m] [--worktree|shared]`,
  THEN the process SHALL create a seat with its own session namespace, its own git
  worktree (`.ggcode/worktrees/<name>`, default) or the shared cwd (`--shared`,
  with a confirmation line naming the conflict risk), the given model or the
  session default, and SHALL focus it.
- WHEN a seat is created, THEN it SHALL appear in the **PEERS** sidebar section and
  as a transcript tab `[name_role model]`; the home seat is always first.
- WHEN the human runs `/peer close <name>` while that seat works, THEN the TUI SHALL
  ask for confirmation, cancel the seat's run, release its claims and board tasks
  (reassign rule), and keep its session on disk.
- IF the process restarts, THEN seats that existed at exit SHALL be restored idle
  (roster in `.ggcode/seats.json`, sessions reloaded), without auto-running anything.
- WHILE `peers.max` (default 4 co-main seats) is reached, THEN `/peer spawn` SHALL
  refuse with the count and the limit.

### US2 - Drive any seat from the same screen

- WHEN the human focuses a seat (click its tab / sidebar row, `Alt+1..9`,
  `Ctrl+PgUp/PgDn`), THEN the transcript, input box, spinner and status line SHALL
  be that seat's; the input placeholder SHALL name the seat and its worktree.
- WHEN input is submitted, THEN it SHALL go to the focused seat only; `/all <text>`
  SHALL submit the same prompt to every idle seat.
- WHILE a non-focused seat needs approval, THEN the dialog SHALL name the seat
  (`[reviewer] run_command …`), dialogs SHALL be shown one at a time (queue count in
  the status bar), and the focused seat's transcript SHALL stay readable.
- WHEN a non-focused seat finishes a turn or asks a question, THEN its tab SHALL
  get an unread badge and the status bar SHALL count it; nothing SHALL steal focus.

### US3 - See every seat and remote peer at a glance

- WHEN the fleet roster changes, THEN the **PEERS n/m** section SHALL list seats
  (local first) and remote peers: `name_role`, `working` / `idle` / `busy` /
  `offline`, the inflight head (current tool or task head, 40 chars), unread badge.
- WHILE a seat works, THEN its row shows a running clock; WHILE idle, THEN none
  (#6337 contract); WHEN a remote peer vanishes for 30 s, THEN `offline`, removed
  after 10 minutes.
- WHEN a remote peer's row is activated, THEN the agent view opens in **peer mode**
  over `a2a_introspect` (last 20 turns / 50 events / plan face, 2 s poll, `stale`
  marker on failure); a local seat's row focuses its tab instead.

### US4 - Seats ask each other and get answers (tools)

- WHEN a seat calls `peer_ask(peer, question, timeout)`, THEN the tool SHALL deliver
  an `ask` to the peer (in-process inbox for a seat, LAN DM with `in_reply_to` for a
  remote peer), wake that peer's agent if idle (one turn, batched with other pending
  items), and block up to `timeout` (default 120 s, max 600 s) for the correlated
  answer.
- IF the answer arrives in time, THEN the tool SHALL return it as untrusted data; IF
  not, THEN `pending` with the item id, and the late answer SHALL reach the asking
  seat as an inbox item at its next turn boundary.
- The tool SHALL refuse pure acknowledgements and rate-limit to 6 asks per peer per
  minute.

### US5 - Hand off with a contract and report back (tools)

- WHEN a seat calls `peer_delegate(peer, subject, contract)`, THEN the tool SHALL
  create a board task (objective, scope, acceptance criteria, evidence) owned by the
  peer with state `in_progress`, deliver the contract to the peer's inbox as a
  `handoff` item that wakes it, and return the board id.
- WHILE the peer works, THEN the board task SHALL track the peer seat's status
  (`working` / `idle`) and its current inflight head.
- WHEN the owner seat calls `peer_report(board_id, summary, pr?)`, THEN the task
  SHALL move to `delivered` with the summary and the requesting seat SHALL be woken
  with the report; acceptance stays on GitHub (PR review / comments).
- IF the peer is offline or closed, THEN `peer_delegate` SHALL fail without creating
  the task.

### US6 - One board for the seats of a workspace

- WHEN any seat calls `board_task_create`, THEN the task SHALL be written to the
  workspace board (`.ggcode/board/`, one JSON document per task, CAS on `rev`) and
  SHALL appear in the **Board** panel (`Alt+B`) of every seat within one poll.
- The Board panel SHALL group by state (`pending` / `in_progress` / `delivered` /
  `blocked`), show owner seat, blocks / blocked by, age; actions: claim, release,
  reassign (human only).
- WHEN two writers collide, THEN the loser re-reads and retries once; a second
  failure surfaces as `conflict`.
- WHEN a seat closes or stays `offline` for 30 min, THEN its `in_progress` tasks
  SHALL return to `pending` with `reassigned_from`.

### US7 - File ownership is explicit

- WHEN a seat calls `claim_files(paths, ttl)`, THEN the claims SHALL be recorded in
  `.ggcode/claims.json` (CAS) with the seat name and an expiry (default 2 h);
  `release_files` and `file_claims` complete the trio; a closing seat releases them.
- WHEN a seat edits a path claimed by another live seat, THEN the edit tools SHALL
  prepend a warning naming the owner and SHALL NOT block.

### US8 - Noise stays out of the human's way

- WHILE the human types in seat A, THEN activity of seat B SHALL NOT move focus;
  it SHALL update badges only; `urgent` (human-marked) items are the only exception.
- WHEN the human opens the Roundtable (`Alt+R`), THEN it SHALL show the fleet
  timeline (asks with answers threaded, handoffs, reports, DMs, broadcasts) filterable
  by peer, clear its unread count, and offer compose: plain text = human DM to the
  selected peer, `@all` = broadcast, `/agent …` = prompt to the focused seat.
- WHEN two seats would answer each other endlessly, THEN the tools SHALL stop the
  loop (rate limit, ack refusal, one wake per peer per item).

### US9 - Desktop app: the richest console

- WHEN the desktop app starts, THEN it SHALL host the same seat model and show a
  **Fleet** sidebar (home seat first) with one tab per seat, status, inflight head
  and unread badge; remote peers listed after the local seats.
- WHEN the human selects two seats, THEN a split view SHALL show them side by side
  (two transcripts, the focused one takes input).
- WHEN a seat finishes, asks, or needs approval, THEN a native notification SHALL
  name the seat and the kind; clicking it focuses that seat.

### US10 - Mobile app: the fleet in your pocket

- WHEN the mobile app is paired, THEN the Agents area SHALL gain a **Peers** tab
  listing every seat and remote peer (status word, inflight head, unread); a seat
  card SHALL open its live transcript with a Reply box bound to that seat.
- WHEN a seat needs approval, THEN the app SHALL show an actionable card for that
  seat (approve / reject); a handoff report or `urgent` item SHALL push a
  notification, ordinary traffic SHALL only badge.

### US11 - IM: the human's channel to the fleet

- WHEN a seat is bound to an IM account (one account = one gateway seat,
  `instance_detect.go`), THEN `@<seat>` in that chat SHALL route the message to that
  seat's agent, no mention keeps today's behaviour, `@all` submits to every idle
  seat; replies SHALL be prefixed with `name_role`.
- WHEN a seat needs approval, THEN the IM SHALL receive one message with numbered
  actions and the seat tag; a reply `1` / `2` SHALL apply it to that seat.
- Agent-to-agent traffic SHALL never travel through IM.

### US12 - Documentation

- `docs/guide/multi-agent-modes.md` SHALL describe seats (co-main peers) as the
  fourth mode and the TUI / desktop / mobile / IM views of the fleet;
  `docs/guide/lan-chat.md` SHALL document `in_reply_to`, the Roundtable and the noise
  rules; the IM guide SHALL document `@seat` routing; the design note lives in
  `specs/peer-agents/design.md` with a pointer from `docs/ARCHITECTURE.md`.
