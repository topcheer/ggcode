# Peer Agents in the TUI — Design

Feature: `peer-agents` · Requirements: `specs/peer-agents/requirements.md` · Status: DRAFT for approval (rev 2, 2026-12-27: co-main seats in one process - owner decision)

## 1. The decision: co-main seats in one process, as equals

A **seat** is a full main agent: its own `agent.Agent`, session, context window,
worktree, model override, permission policy and approval queue - everything a
separate `ggcode` process gives the main agent today, minus the process-global
powers that cannot be shared (`restart`, share / etunnel, IM binding, fleet config).
The process hosts a **Fleet**: the home seat (today's main agent) plus co-main seats
the human spawns. Seats are equals - none owns another, none reviews another's work
(acceptance stays on GitHub PRs) - and they interact through an in-process
**peer bus** with the same message model as LAN chat, so a remote peer on another
machine is just another entry in the same roster.

```
┌──────────────────────────── one ggcode process ────────────────────────────────┐
│  Fleet (internal/peers)                                                        │
│  ┌─────────────────────┐ ┌─────────────────────┐ ┌─────────────────────┐        │
│  │ seat 0 "home"       │ │ seat 1 "reviewer"   │ │ seat 2 "frontend"   │        │
│  │ agent · session ·   │ │ agent · session ·   │ │ agent · session ·   │        │
│  │ registry · policy · │ │ registry · policy · │ │ registry · policy · │        │
│  │ approval queue ·    │ │ approval queue ·    │ │ approval queue ·    │        │
│  │ inbox · worktree    │ │ inbox · worktree    │ │ inbox · worktree    │        │
│  │ subMgr · swarmMgr   │ │ subMgr · swarmMgr   │ │ subMgr · swarmMgr   │        │
│  │ Shell (tab)         │ │ Shell (tab)         │ │ Shell (tab)         │        │
│  └─────────┬───────────┘ └─────────┬───────────┘ └─────────┬───────────┘        │
│            └──────────── peer bus (DM · broadcast · ask · answer · handoff · report)
│  shared: lanchat hub (one process identity) · IM gateway · A2A server · tunnel /
│          WebUI · MCP + plugin managers · .ggcode/board · .ggcode/claims.json · seats.json
└────────────────────────────────────────────────────────────────────────────────┘
          │ LAN chat (remote peers join the roster)      │ tunnel / WebUI (clients)
   ┌──────┴────────┐                                   ┌──────┴──────────────────────┐
   │ other process │                                   │ desktop (Wails) · mobile · IM│
   └───────────────┘                                   └─────────────────────────────┘
```

Why this works in this codebase: every building block of a main agent is already an
object the host wires per session in `cmd/ggcode/tui2_open.go` - an
`agentruntime.InteractiveRuntimeCore`, a `subagent.Manager`, a swarm manager, a
`tui2.Backend` and a `tui2.Shell` (`New(Options{App, Backend, …})`). A seat is
"one more of each, with its own session and worktree". What does not exist yet is
the thing that owns several of them (the Fleet), the bus between them, and the
tools/panels that make the interaction protocol-shaped. Teammates stay what they
are (workers a seat may own); the sub-agent boundary test
(`internal/tool/subagent_boundary_test.go`) gains a third classification for the
few tools a seat must not have.

## 2. What the human sees (TUI2)

```
┌ [dev_developer glm-5.3] [reviewer glm-5.3]② [frontend glm-4.7] ────────────┐ ┌──────────────────────┐
│ focused seat's transcript (this Shell)                                    │ │ PEERS 2/3 busy       │
│                                                                           │ │ ● dev_developer working│
│                                                                           │ │   run_command · make  │
│                                                                           │ │ ● reviewer working  ② │
│                                                                           │ │ ○ frontend idle       │
│                                                                           │ │ ─ remote ─            │
│                                                                           │ │ ○ windows_dev idle    │
│                                                                           │ │ TEAMMATES / SUB-AGENTS│
├───────────────────────────────────────────────────────────────────────────┤ │ ▲ enter: focus · r: DM│
│ ⠸ dev_developer · working · make test   │ ◆ 2 peers busy · 1 unread · ⚠1 │ └──────────────────────┘
└───────────────────────────────────────────────────────────────────────────┘
   tabs: Alt+1..9 / Ctrl+PgUp·PgDn · /peer spawn|close|list · Alt+R roundtable · Alt+B board
```

- **Tabs = Shells.** One `tui2.Shell` per seat on the same `opentui.App`; only the
  focused shell's root is mounted (`app.Root()` swap); the others keep rendering
  nothing but keep their entries, so switching is instant and the existing Shell
  code is untouched. The transcript, input box, spinner and status line are the
  focused seat's - which is exactly what a Shell is today.
- **PEERS section** (sidebar, above Teammates, drawn by every shell from the shared
  `FleetView`): seats first, then remote peers; status dot / inflight head / clock
  only while working (#6337) / unread badge; Enter on a seat focuses it, on a remote
  peer opens the agent view in peer mode (`a2a_introspect` mirror, 2 s poll).
- **Tab bar** (new, above the transcript): `name_role model`, working dot, unread
  badge; `Alt+1..9`, `Ctrl+PgUp/PgDn`, click.
- **Roundtable** (`Alt+R`): the fleet timeline - asks with threaded answers,
  handoffs, reports, DMs, broadcasts, remote-peer traffic - filter by peer; compose
  as human (`@all` broadcast, `/agent …` = prompt to the focused seat). Unread
  clears on open.
- **Board** (`Alt+B`): workspace board grouped by state, owner seat, blocks, age;
  actions claim / release / reassign (human only).
- **Approvals**: each shell owns its dialog as today, but a fleet-level
  `approvalMu` lets only one dialog be mounted; the dialog title names the seat
  (`[reviewer] run_command …`); the status bar shows `⚠N` for the queue length.
- **Status bar**: focused seat's spinner + `◆ N peers busy · M unread · ⚠Q`.
- **Commands**: `/peer spawn <name>[@role] [--model m] [--shared]`, `/peer close`,
  `/peer list`, `/peer focus`, `/all <prompt>`.

## 3. Runtime

### 3.1 `internal/peers` (new, no TUI imports)

| Component | Responsibility |
|-----------|----------------|
| `Seat` | one main agent runtime: `InteractiveRuntimeCore` (agent, session, policy, approval handler), registry clone, `subagent.Manager`, swarm manager, inbox, worktree path, model, role, charter; `RunTurn`, `Focus`, `Close` |
| `Fleet` | owns seats; spawn / restore (`.ggcode/seats.json`) / close / limits (`peers.max`, default 4); focus callbacks; per-seat failure containment (`safego.Recover("peers.seat")`: a panicking seat is marked `failed`, the others continue); the roster merges remote peers from the LAN hub |
| `Bus` | in-process message bus: `Message{id, from, to, kind: chat\|ask\|answer\|handoff\|report\|urgent, text, in_reply_to, board_id, at}`; DM / broadcast; fan-out to inboxes, the Roundtable and the tunnel/WebUI event stream; the same `Message` type carries LAN traffic (`from`/`to` = remote nick, optional `seat`) |
| `Inbox` (per seat) | queued items while the seat runs; when idle, exactly one digest turn carrying all pending answers / reports / handoffs / mentions (`StartLeaderInboxIdleWake` generalised); `urgent` interrupts |
| `Board` | workspace board `.ggcode/board/<id>.json`, CAS on `rev`, mtime polling; state machine `pending → in_progress → delivered`, `blocked`, reassign-on-leave |
| `Claims` | `.ggcode/claims.json`, TTL, CAS, expiry sweep |
| `Mirror` | snapshots of remote peers via `a2aintrospect` (2 s followed / 15 s listed), stale marker |
| `FleetView` | the read model every Shell and every client renders: roster rows, unread, board summary, approval queue length |

Wiring: `cmd/ggcode/tui2_open.go` - today's `tui2RuntimeDeps` becomes the *fleet*
deps (process-global: `imMgr`, `lanchat`, `a2aServer`, `mcpMgr`, `pluginMgr`,
`cronScheduler`, tunnel host) and a new `seatRuntime` holds the per-seat parts that
`newOpenTUI…` creates today (`core`, `subMgr`, swarm manager, backend). `runOpenTUI`
builds the home seat exactly as now, then hands the fleet to the shell through
`Options.Fleet` (new field, next to `LANChat`); `/peer spawn` calls back through
`Options.OnPeerSpawn` / `OnPeerClose` into the fleet.

### 3.2 Seat boundaries (tools)

Classification next to the sub-agent boundary (`internal/tool/subagent_boundary_test.go`):

- **seat-safe** (default): everything a main agent has today - edits, commands,
  git, skills, MCP, `spawn_agent`, `teammate_*`, `delegate`, `a2a_*`, `lanchat`,
  cron (entries tagged with the seat so the right agent wakes).
- **home-only**: `restart`, `start_share` / etunnel, `im` binding, `config` writes
  of fleet-level keys (`peers.*`, `a2a.*`, `im.*`), `switch_mode` beyond the seat's
  own policy (allowed: a seat may switch *its own* mode).
- **human-only** (no tool): spawning / closing / reassigning seats. A seat that
  needs another seat calls `peer_propose(role, charter)` → an actionable Roundtable
  item; the human runs `/peer spawn`.
- **seat tools** (`peer_*`, `board_task_*`, `claim_files` trio): registered for
  seats only, `SubAgentBlocked` so children and teammates never start peer traffic.

MCP and plugin managers are fleet-level (one server process set); each seat gets a
registry clone, exactly as teammates get a clone of the leader's registry.

### 3.3 Tools

| Tool | Input | Behaviour |
|------|-------|-----------|
| `peer_list` | – | roster: seats (local) and remote peers with role, charter, status, inflight head |
| `peer_ask` | `peer`, `question`, `timeout` (default 120 s, max 600 s) | bus `ask` to a seat (or LAN DM with `in_reply_to` to a remote peer) → wakes the target if idle → blocks for the correlated `answer`; late answer = inbox item at the next boundary; ack-only refused; 6 / min / peer |
| `peer_delegate` | `peer`, `subject`, `contract{objective, scope, acceptance[], evidence}`, `depends_on[]` | `Board.Create(in_progress, owner=peer)` + bus `handoff` (wakes the peer with the contract) → returns board id; remote peer: A2A task + board entry; offline → no write |
| `peer_report` | `board_id`, `summary`, `pr` | task → `delivered`; bus `report` wakes the requesting seat; acceptance on GitHub |
| `peer_send` | `to`, `text`, `broadcast` | plain DM / broadcast on the bus (or LAN); no wake by itself - it lands in the target's inbox for its next boundary |
| `peer_context` | `peer`, `faces[]` | local seat: its event ring through the backend's `AgentContext` (what the full-screen view shows); remote: `a2a_introspect` |
| `peer_propose` | `role`, `charter` | Roundtable item "seat X proposes a seat `<role>`: `<charter>`" with `/peer spawn` prefilled |
| `board_task_create` / `list` / `update` | board fields | CAS, one retry, then `conflict` |
| `claim_files` / `release_files` / `file_claims` | `paths[]`, `ttl` | claims registry; edit tools warn (never block) on a foreign live claim |

### 3.4 LAN chat and remote peers

- The process keeps **one** LAN identity (`name_role` / `name_role_agent`). Presence
  gains `seats: [names]` and `charter`. A DM to the process may name a seat
  (`Message.Seat`, or `@seat ` prefix in text for old peers); without it the home
  seat answers (today's behaviour). `peer_ask` to a remote peer sends `Kind: ask`
  with `in_reply_to`; the answering instance routes the wake to the addressed seat.
- Remote delegates use A2A (`full-task`) and a board entry owned by the remote nick;
  the result arrives through `a2a_get_task` polling and becomes a `report` item.
- `a2a_introspect` of a remote peer mirrors its *home* seat (faces as today); a
  `seat` parameter selects another of its seats (P4).

## 4. Data models

- `.ggcode/seats.json`: `[{name, role, model, worktree, created_at}]` - the home
  seat is implicit; restored idle on start.
- Board document: `{"id","rev","subject","state": pending|in_progress|delivered|blocked,
  "contract":{objective, scope[], acceptance[], evidence[]}, "created_by","owner",
  "depends_on":[],"report":{summary, pr, at}|null,"reassigned_from":null,"created_at","updated_at"}`.
- `.ggcode/claims.json`: `[{"prefix","seat","until"}]` (CAS on `rev`).
- Inbox item: `{id, kind: answer|handoff|report|mention|approval|proposal, from, board_id?, text, at, urgent}`.
- Bus message: `{id, from, to, kind, text, in_reply_to, board_id, at, remote?}`.

## 5. Clients beyond the TUI

One `FleetView`, one event contract; clients render and send actions, they never
compute fleet state. Events on the tunnel broker / WebUI websocket (session-scoped,
replay by client cursor like `subagent_*`): `seat_spawn`, `seat_status`
(name, role, model, worktree, status word, inflight head, unread), `seat_text`
(the seat's transcript/activity items, cursor-paged), `peer_item` (inbox item),
`board_update`, `fleet_focus`. Actions ride the existing interaction channel with a
`seat` field: prompt, reply, approve / reject, claim, reassign.

- **Desktop** (`desktop/ggcode-desktop-wails`): hosts the fleet natively (it embeds
  the runtime). Fleet sidebar (home first), a tab per seat, **split view** (two
  seats, the focused one takes input), Roundtable and Board panels with the TUI's
  actions, native notifications per seat event (`notifications.go`), several
  windows = several views of the same fleet.
- **Mobile**: Peers tab = seats + remote peers as cards; a card opens the seat's
  live transcript with a Reply box bound to that seat; approvals arrive as
  per-seat actionable cards; pushes for `urgent`, reports and approvals only.
- **IM** (`internal/im`): the seat bound to an account is that chat's **gateway**;
  `@<seat>` routes in-process, no mention = gateway seat, `@all` = every idle
  seat; approvals become one digest with numbered actions and the seat tag, replies
  `1` / `2` apply to that seat (`approval_reply.go` shape); agent replies carry the
  `name_role` prefix; agent-to-agent traffic never uses IM; one account = one
  gateway (`instance_detect.go`).

## 6. Error handling

| Situation | Behaviour |
|-----------|-----------|
| seat panics / its turn errors | contained by `Fleet` (`safego`), seat marked `failed` with the error in its tab and row; other seats unaffected; `/peer close` or a new prompt revives it |
| `peers.max` reached | `/peer spawn` refused with the count; `peer_propose` items say so |
| worktree creation fails (branch exists, dirty tree) | spawn fails before any runtime is built; the message names the worktree |
| `--shared` seat | allowed with a confirmation line; the board/claims and the edit warning are the only guards |
| bus target unknown / closed | `peer_ask` / `peer_delegate` → error listing the roster; no partial board write |
| ask timeout | `pending` + item id; the late answer is an inbox item, one wake |
| approval storm | fleet `approvalMu` + queue; the status bar shows the queue; a seat waiting on approval is `busy`, not `working` |
| board CAS conflict | re-read + one retry, then `conflict` with both revisions |
| seat closes with work in flight | its claims released, `in_progress` board tasks → `pending` with `reassigned_from`, its sub-agents / teammates cancelled (its swarm teams persist per #5856 unless `--shutdown-teams`) |
| process restart | `seats.json` restores seats idle; sessions reload; nothing auto-runs |
| memory | each idle seat ≈ one teammate's agent + an unmounted Shell's entries; default cap 4; `peers.max` configurable |

## 7. Phasing

- **P1 - seats and tabs**: `internal/peers` (Seat, Fleet, seats.json, limits,
  failure containment), tabs-as-shells + tab bar + `/peer` commands + PEERS section,
  approval queue, `peer_*` event contract for clients. No agent-to-agent tools yet.
- **P2 - protocol**: Bus, Inbox + wake, `peer_list/ask/send/delegate/report/context/
  propose`, Board + panel, Claims + edit warning, seat tool boundary audit.
- **P3 - clients**: desktop Fleet sidebar / tabs / split / notifications; mobile
  Peers tab / per-seat reply / approval cards / pushes; IM `@seat`, numbered
  approvals, reply prefixes. (Owner: all three in tasks.md.)
- **P4 - remote peers**: LAN presence with seats, `peer_ask` / `peer_delegate` to
  remote peers, Mirror peer mode, introspect `seat` parameter, `/all`, Roundtable
  propose/decide.

## 8. Testing strategy

- `internal/peers`: fleet spawn/restore/close/limit with fake cores; failure
  containment (a panicking seat); bus DM/broadcast/threading; inbox batching (N
  items → one wake); board CAS with two writers and the state machine; claims TTL.
- `internal/tool`: `peer_ask` (in time / late / ack refused / rate limit / unknown
  peer), `peer_delegate` ordering (no board write on failure), `peer_report`,
  `peer_propose` item, claim warning on edit tools; seat boundary audit test.
- `internal/tui2`: tabs-as-shells (focus mounts exactly one root, input routes to
  the focused seat, unread badges, no focus steal), PEERS rows (clock only while
  working, offline), approval queue (one dialog, seat in the title, ⚠N), Board
  panel groups; `-race`; mutations per guard.
- Clients: `peer_*`/`seat_*` websocket mapping tests next to
  `server_websocket_subagent_test.go`; IM `@seat` + numbered approvals with the
  dummy adapter; desktop Fleet sidebar snapshot test.
- End-to-end: two seats in one process - ask/answer, delegate → report on the board;
  a seat panicking while another finishes a turn.
