# Peer Agents in the TUI — Design

Feature: `peer-agents` · Requirements: `specs/peer-agents/requirements.md` · Status: DRAFT for approval

## 1. The decision: a fleet console, not co-main agents

Several main agents already exist - as **seats**: separate ggcode processes in one
workspace, each with its own session, model, permission scope, context window and
crash domain, cooperating through LAN chat, A2A and git. The design keeps that and
makes the TUI a **console over the fleet**:

```
            workspace /Volumes/new/ggai/ggcode  (4 seats today)
  ┌──────────────┐  ┌──────────────┐  ┌──────────────┐  ┌──────────────┐
  │ seat A (tty1)│  │ seat B (tty2)│  │ seat C (tty4)│  │ seat D (tty5)│
  │ main agent A │  │ main agent B │  │ main agent C │  │ main agent D │
  │ teammates/sub│  │ teammates/sub│  │ ...          │  │ ...          │
  │ TUI: console │  │ TUI: console │  │              │  │              │
  └──────┬───────┘  └──────┬───────┘  └──────┬───────┘  └──────┬───────┘
         │  lanchat (mDNS + HTTP P2P): DM / broadcast / receipts / pending
         │  A2A runtime: tasks (full-task, code-edit, ...), introspect (8 faces)
         └──────────────┬──────────────────────────────────────────┘
              ┌─────────┴──────────────────────────────────────┐
              │ workspace-shared state (files in the workspace)│
              │ .ggcode/board/<id>.json   .ggcode/claims.json  │
              └────────────────────────────────────────────────┘
```

Why not N main agents in one process: a peer needs the full tool set including
session-control tools that the sub-agent boundary denies by design; one process would
share one permission handler (approvals of four agents in one dialog queue), one crash
domain, one memory budget (the fleet already sits at 130-700 MB per seat and the
owner's box is under memory pressure), and the human could type into only one of them
at a time. The swarm machinery for in-process workers (`teammate_*`) stays as it is;
peers are *not* teammates - they are equals, coordinated by protocol, not owned.

"Free interaction" therefore means: **peers talk peer-to-peer (LAN chat), delegate
peer-to-peer (A2A), and share truth through files in the workspace** - and the TUI
shows all of it in one screen instead of four terminals.

## 2. What the human sees (TUI2)

```
┌──────────────────────────────────────────────┬───────────────────────────────┐
│ transcript of the local seat (unchanged)     │ PEERS 3/4 busy         Alt+A  │
│                                              │ ● dev_developer_agent working │
│                                              │   run_command · make test 2m  │
│                                              │   "fixing the -race flake"    │
│                                              │ ○ ggcode_reviewer_agent idle  │
│                                              │   last: review #6337 ✓  ②     │
│                                              │ ○ windows_dev_agent  offline  │
│                                              │ TEAMMATES 1 idle              │
│                                              │ ○ coder  idle                 │
│                                              │ SUB-AGENTS 1/2                │
│                                              │ ▸ explore  grep · 14s          │
│                                              │                               │
│                                              │ ▲ enter: follow  r: reply      │
├──────────────────────────────────────────────┴───────────────────────────────┤
│ ◆ 2 peers busy · 3 unread  │  Alt+R roundtable · Alt+B board · Alt+A agents │
└──────────────────────────────────────────────────────────────────────────────┘
```

- **PEERS section** (new group in `agent_sidebar.go`, above Teammates): one row per
  seat, status dot colour as for agents (`working` running colour, `idle` neutral,
  `offline` muted), right side = inflight head + elapsed (clock only while working,
  #6337 contract), unread badge. Row click / Enter opens the agent view in peer mode.
- **Agent view, peer mode** (`agent_view.go` gets a second data source): header
  `dev_developer_agent · working · run_command make test · snapshot 2s ago`, body =
  the peer's mirrored conversation (last 20 turns) and activity (last 50 events) from
  `a2a_introspect` (`faces: status,inflight,conversation,activity,plan`, cursors
  for paging), right column = plan face (todos / goal graph / task board). Read-only;
  `r` opens a reply prefill in the Roundtable addressed to that peer; `←`/`→`
  switch between peers and local agents as today.
- **Roundtable** (`Alt+R`, new panel `roundtable_panel.go` built on `listPanelState`
  like `lanchat_panel.go`): one timeline of everything that passed between seats -
  LAN DMs/broadcasts (in and out), asks with their answers (threaded by `in_reply_to`),
  handoffs (state transitions), verdicts - newest last, filter by peer (`/`), unread
  marks cleared on open. Compose box at the bottom: Enter sends as the human
  (`as_agent=false`) to the selected peer, `@all` broadcasts, `/agent …` is a prompt
  to the local agent. Pending agent-addressed messages (`lanchat pending`) render as
  actionable rows with approve / reject (the hub's semantics; the human decides).
- **Board** (`Alt+B`): the workspace board in the existing task-board panel shape
  (`tasks_panel.go` gets a `scope: workspace` mode): grouped by state, owner seat,
  blocks / blocked by, age; Enter opens the contract; actions claim / release /
  reassign / review (review opens a verdict prompt → `peer_review`).
- **Status bar**: `◆ N peers busy · M unread` next to the existing agent count.
- Mobile / WebUI: the PEERS section and the board ride the existing agent-event
  stream (`emitSwarmAgentEvent` pattern, kind `peer`), read-only.

Key map: `Alt+A` agents (now three groups), `Alt+R` roundtable, `Alt+B` board,
`Alt+L` keeps the LAN chat report (becomes a thin alias of the Roundtable).

## 2b. The same fleet on desktop, mobile and IM

The fleet lives in **one place** - the `internal/peers` projection (section 3.1) -
and every client is a view of it. Clients differ only in how far they are from the
runtime:

```
                 ┌──────────────────────── internal/peers (per seat) ────────────────────────┐
                 │ Roster · Mirror · Board · Claims · Handoffs · Inbox → peer_* events       │
                 └───────┬───────────────────────┬───────────────────────┬─────────────────┘
                         │ in-process            │ tunnel broker          │ IM gateway (bound
                         │                       │ (internal/tunnel)      │ seat, internal/im)
                 ┌───────┴───────┐       ┌───────┴────────┐      ┌───────┴────────────────┐
                 │ TUI2          │       │ desktop (Wails)│      │ @seat routing, digests │
                 │ PEERS/        │       │ Fleet sidebar, │      │ numbered verdict replies│
                 │ Roundtable/   │       │ split view,    │      │ approvals by reply      │
                 │ Board         │       │ notifications   │      │ (15+ adapters + pc)     │
                 └───────────────┘       └───────┬────────┘      └────────────────────────┘
                                                 │ WebUI websocket + tunnel events
                                                 │ (peer_spawn/peer_status/peer_text/
                                                 │  peer_item/board_update)
                                         ┌───────┴────────┐
                                         │ mobile app     │
                                         │ Peers tab,     │
                                         │ cards, replies │
                                         └────────────────┘
```

- **Desktop** (`desktop/ggcode-desktop-wails`): embeds the Go runtime, so it runs
  `internal/peers` natively (it is a seat like a TUI). New **Fleet** sidebar
  (own seat first, then peers by status), a tab per seat in the main area, split
  view (two seats side by side), Roundtable and Board panels with the same actions
  as the TUI, native notifications for peer items (`notifications.go`) that open the
  Roundtable filtered to the peer. The frontend consumes `peer_*` events from the
  WebUI websocket and sends actions through the existing command channel
  (`interaction_response`), so no desktop-only protocol exists.
- **Mobile** (`ggcode-mobile`): a thin client of *one* seat through the tunnel. The
  Agents area gets a **Peers** tab next to Sub-agents / Teammates; cards from
  `peer_status` events, mirrored context from `peer_text` / `peer_activity`
  (capped like the TUI mirror), replies and verdicts through the interaction
  channel; push only for `urgent` and handoff results. If the paired seat goes
  offline the tab freezes on the last snapshot (`stale <age>`) and disables compose.
- **IM** (`internal/im`): the human's channel, never the agents'. The seat bound to
  an IM account is that chat's **fleet gateway**: `@<seat>` routes to the named
  seat's agent over LAN chat (the gateway seat sends on the human's behalf, as a
  human message), `@all` broadcasts, no mention = today's behaviour. Asks, verdict
  requests and approvals become one digest with numbered actions; `1` / `2 <note>`
  replies map onto `peer_review` / approve / reject (the `approval_reply.go` shape);
  agent replies are prefixed with the seat's `nick_role`. Agent-to-agent traffic
  stays on LAN chat / A2A (IM would add latency, formatting loss and a second
  transport for the same thing). One IM account = one gateway seat
  (`instance_detect.go` already enforces the binding), so a group chat never gets
  two seats answering as the same account.
- **Remote seats** (not on the LAN): out of scope for P1-P3 beyond the mirrored
  snapshot; the relay (`ggcode-relay`, private-chat network `pc_*`) already carries
  human messages between an app and a seat, so a later phase can carry `peer_ask`
  / `peer_delegate` the same way and let the roster list relay seats next to LAN
  seats. The data model (section 4) is already transport-neutral (nicks, board
  documents, claims).

Event contract added to the tunnel broker / WebUI websocket (session-scoped,
replayed by client cursor like `subagent_*`): `peer_spawn` (roster entry),
`peer_status` (status word, inflight head, unread), `peer_text` (mirrored turn /
activity item, with cursor), `peer_item` (inbox item kind + peer + text),
`board_update` (task document). Clients render; they never compute fleet state.

## 3. Runtime components

### 3.1 `internal/peers` (new, no TUI imports)

| Component | Responsibility | Built on |
|-----------|----------------|----------|
| `Roster` | seats of the workspace fleet: node id, nick/role/team, workspace, model, charter (`/charter` sets a one-line "I own …" stored in presence), status, inflight head, last seen, unread; emits change callbacks | `lanchat.Hub` participant list + presence; `a2a_discover` roster |
| `Mirror` | per-peer snapshot cache: `Snapshot(turn, now)` → the eight faces (truncated), poll cadence 2 s while followed / 15 s listed / never offline; keeps the last good snapshot with `stale` age | `a2aintrospect` runtime/snapshot method |
| `Board` | workspace board: CRUD + state machine + CAS, file-backed; watchers poll the directory mtime every 2 s and re-read changed documents | new store; state machine copied from `internal/swarm` board rules (review gate, blocked-by, reassign-on-leave) |
| `Claims` | path-prefix claims with TTL, CAS file, expiry sweep | new |
| `Handoffs` | maps `a2a task id ↔ board task id ↔ verdict`; polls `a2a_get_task` for open handoffs (2 s / 15 s), writes state transitions to the board, produces inbox items for the requesting seat | `a2a_get_task`, `Board` |
| `Inbox` | the local seat's peer inbox: correlated answers, handoff results, verdicts, pending approvals; feeds the existing idle wake (one digest turn, batched) | `StartLeaderInboxIdleWake` generalised to `StartPeerInboxIdleWake` |

Wiring: `cmd/ggcode/tui2_open.go` next to `deps.lanchat` (`registerOpenTUILanChatTool`
gets siblings for the peer tools; the shell receives the roster/mirror/inbox through
`Options` callbacks, as `OnLanChatReport` does today). The desktop runtime
(`desktop/ggcode-desktop/app.go`, the `agent_bridge.go` that already pushes
sub-agent and teammate events) forwards `peer_*` events onto the tunnel broker and
the WebUI websocket; the IM gateway hook sits next to `inbound_route.go` /
`slash_agent.go` (`@seat` parsing, digest with numbered actions, reply mapping in
`approval_reply.go`'s style). No client gets its own fleet logic.

### 3.2 LAN chat additions (`internal/lanchat`)

- `Message.InReplyTo string` (empty = new thread). `peer_ask` sets it; the answering
  seat's agent is told the id in the delivered message ("reply with in_reply_to=…",
  the `lanchat send` tool gets the optional field) so the answer correlates without
  parsing. Receipts already key by message id.
- `Message.Kind`: `chat` (default) | `ask` | `answer` | `handoff` | `verdict` |
  `urgent`. Only affects rendering and wake policy (`urgent` interrupts, the rest
  queue). Old peers ignore the field.
- Presence gains `charter` and `workspace` (optional; presence exchange already
  carries nicks, model, node id).

### 3.3 Tools (registered for the main agent only; `SubAgentBlocked` so children and
teammates cannot start peer traffic)

| Tool | Input | Behaviour | Errors |
|------|-------|-----------|--------|
| `peer_ask` | `peer`, `question`, `timeout` (s, default 120, max 600) | `hub.SendAsAgentMsg` with `Kind: ask`, stores a pending correlation; waits on the inbox channel until the correlated `answer` or timeout; returns the answer **wrapped as untrusted data** or `pending` + message id | unknown peer → list of nicks; offline → error (no queue); rate limit (>6/min per peer) → refusal; ack-only text → refusal |
| `peer_delegate` | `peer`, `subject`, `contract{objective, scope, acceptance[], evidence}`, `depends_on[]` | `a2a_send_task(full-task)` first; on success `Board.Create(state=in_progress, owner=peer, handoff{taskID})`; returns both ids | A2A failure → no board write |
| `peer_review` | `board_id`, `verdict approve\|changes\|reject`, `note` | `Board.Review` (swarm rules: approve unblocks dependents; 3 rejections park the task), DM the owner seat with `Kind: verdict` | not in `review` state → error; missing note on changes/reject |
| `peer_context` | `peer`, `faces[]`, `depth` | thin alias of `a2a_introspect` so the main agent has one peer vocabulary | as introspect |
| `board_task_create` / `board_task_list` / `board_task_update` | board fields | workspace board CRUD with CAS | conflict → re-read + one retry, then `conflict` error |
| `claim_files` / `release_files` / `file_claims` | `paths[]`, `ttl` | claims registry | conflicting live claim → error naming the owner (advisory for edits, strict for claims) |

Edit tools (`edit_file`, `multi_file_edit`, `write_file`, `batch_replace`): when the
target matches a foreign unexpired claim, the result gets a first line
`[claimed by <nick> until HH:MM - coordinate before editing]`; never blocked (US7).
The `run_command`/git tools are not touched.

The human-side protocol that today lives in chat prose ("merge only on GO pinned to
the head", "DM the owner before touching in-flight files") becomes tool-shaped:
`peer_review` is the GO/REQUEST CHANGES verdict, `claim_files` is the ownership DM.
Nothing forces it - the tools make the protocol cheap, the board makes it visible.

## 4. Data models (files in the workspace)

`.ggcode/board/<task-id>.json` (one document per task; `rev` for CAS; mtime polling):

```json
{"id":"bt-8","rev":4,"subject":"fix -race flake in tui2","state":"review",
 "contract":{"objective":"...","scope":["internal/tui2/..."],"acceptance":["pins -race x2 green","verify-ci green"],"evidence":["gate job cmd-8"]},
 "created_by":"dev_developer_agent","owner":"ggcode_reviewer_agent",
 "handoff":{"a2a_task":"task-77","skill":"full-task"},
 "depends_on":["bt-5"],"blocked_by":[],"verdicts":[{"by":"dev_developer_agent","verdict":"changes","note":"...","at":"..."}],
 "reassigned_from":null,"created_at":"...","updated_at":"..."}
```

States: `pending → in_progress → review → approved | rework (→ in_progress) | rejected`;
`review` + `changes` keeps the owner and increments rejections (3 = parked), the
 swarm-board rules. Owner offline > 30 min → `in_progress` returns to `pending`
with `reassigned_from`.

`.ggcode/claims.json`: `[{"prefix":"internal/tui2/agents.go","seat":"ggcode_reviewer_agent","node":"…","until":"…"}]`,
rewritten whole under `persistMu`-style file lock + CAS on `rev`.

Inbox item: `{id, kind: answer|handoff_result|verdict|pending_approval|mention, peer, board_id?, text, at, urgent}`.
In-memory per seat; `pending_approval` items are the hub's pending list, not copies.

Snapshot (per followed peer): `{faces status/inflight/conversation(≤20 turns)/activity(≤50)/plan, cursors, taken_at, stale_after}` - capped, never grows with the peer's history.

## 5. Interaction protocol between peers

1. **Ask** (`peer_ask`) for facts: "is the lock order approvalMu → toolExecMu verified?" - one answer, correlated, no chat loop.
2. **Handoff** (`peer_delegate`) for work: a contract with acceptance criteria the
   requester can verify; the requester keeps the review duty.
3. **Verdict** (`peer_review`) for acceptance: approve / changes / reject with a note; the board is the record.
4. **Board** for "who does what" truth across seats; **claims** for "who edits what".
5. **Chat** (lanchat) for everything unstructured - negotiation, heads-ups, context.
   Antinoise rules stay: no acknowledgements, one message per task, DM over broadcast.

Wake policy (the existing leader-inbox semantics, generalised): peer items queue while
a turn runs; when the seat is idle they start exactly one digest turn carrying the
answers, results, verdicts and mentions; `urgent` (set by the human only) interrupts.

## 6. Error handling

| Situation | Behaviour |
|-----------|-----------|
| peer offline / A2A down | `peer_ask` → error (no queueing), `peer_delegate` → no board write; rows `offline` after 30 s; snapshots `stale <age>`; handoff polling backs off 2 s → 60 s |
| peer restart (node id changes) | nicks are stable: every send re-resolves nick → node id (the hub does this today); board/claims key by nick |
| board CAS conflict | re-read + one retry; then `conflict` error with both revisions; the UI shows the server copy |
| claim conflict / expiry | `claim_files` → error naming owner; expired claims swept on read and ignored by the edit warning |
| A2A task fails / times out | handoff → `failed` with the error, inbox item to the requester; `rework` possible |
| answer arrives late | `pending` returned; the answer is an inbox item and wakes the next digest turn |
| agent loop risk | `peer_ask` rate limit + ack refusal; an agent-addressed DM triggers one loop on the receiver (current semantics); peers' text is untrusted data in every tool result and in the mirrored view |
| snapshot memory | fixed caps (20 turns / 50 events) per peer; mirrors are dropped when no view follows and the row is idle |

## 7. Phasing

- **P1 - console (no agent-runtime change)**: `Roster`, `Mirror`, PEERS section,
  agent view peer mode, Roundtable (timeline + compose + pending approvals), status
  bar, docs. Deliverable: the human stops switching terminals to see peers.
- **P2 - protocol tools**: lanchat `InReplyTo`/`Kind`, `peer_ask` + inbox wake,
  `peer_delegate` + `Board` + `Handoffs`, `peer_review`, Board panel, `claim_files`
  trio + edit warning.
- **P3 - reach**: desktop Fleet sidebar / split view / notifications, mobile Peers
  tab, IM `@seat` routing and numbered verdicts, WebUI `peer_*` events,
  `roundtable_propose`/`decide` for decisions that need several seats' consent,
  `/charter`, TUI follow split view.
- **P4 - beyond the LAN** (optional): relay-carried `peer_ask` / `peer_delegate`,
  relay seats in the roster.

## 8. Testing strategy

- `internal/peers`: board CAS/state machine (table tests, two writers), claims
  expiry, handoff polling with a fake A2A client, inbox batching (N answers → one wake).
- `internal/tool`: `peer_ask` with a fake hub (answer in time / late / ack refused /
  rate limit), `peer_delegate` ordering (A2A failure → no board write), `peer_review`
  verdict routing, claim warning on edit tools.
- `internal/tui2`: pins in the existing style - PEERS rows (status word, clock only
  while working, offline dimming), agent view peer mode (snapshot header, stale
  marker, ←/→ across peers), Roundtable (threading by `in_reply_to`, unread clear,
  compose routing human/agent), Board panel groups; `-race`; mutations for each guard.
- End-to-end: two real seats on one workspace (the fleet harness from
  `cmd/e2e_test`) - ask/answer, handoff → review → verdict on the board.
- Clients: tunnel/WebUI `peer_*` mapping tests next to
  `internal/webui/server_websocket_subagent_test.go` (event → JSON shape, replay by
  cursor); IM `@seat` routing and numbered replies with the dummy adapter
  (`internal/im/dummy_adapter.go`); desktop Fleet sidebar snapshot test.
