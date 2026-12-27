# Multi-Agent Room — Design

Feature: `peer-agents` (rev 3) · Requirements: `specs/peer-agents/requirements.md` · Status: DRAFT for approval (owner decisions 2026-12-27)

## 1. The model: agents as equals around one Room

Several **main agents** live in one process, side by side, each a full `agent.Agent`
with its own session, context, registry, permission policy, approval queue,
worktree and subagent / swarm managers. Nobody is the leader: any agent may
coordinate a plan, any agent may be assigned by another. What they share is the
**Room** - a persistent group chat every agent and the human belong to - and the
**Board**, where plans, coordinators, tasks and progress live.

```
┌───────────────────────────── one ggcode process ──────────────────────────────┐
│ Room (.ggcode/room.jsonl)  ◄── posts, @mentions, assignments, declinations ──►  │
│   human · dev · reviewer · frontend · …  (subscription: mentions | all | none)  │
│ Board (.ggcode/board/)     plans{coordinator, tasks{owner, state, progress}}    │
│                                                                                 │
│  ┌──────────────┐  ┌──────────────┐  ┌──────────────┐  ┌──────────────┐         │
│  │ dev (home)   │  │ reviewer     │  │ frontend     │  │ … spawned by │         │
│  │ agent·session│  │ agent·session│  │ agent·session│  │ any agent    │         │
│  │ worktree     │  │ worktree     │  │ worktree     │  │ (agents.max) │         │
│  │ policy·appr. │  │ policy·appr. │  │ policy·appr. │  │              │         │
│  │ sub/swarm    │  │ sub/swarm    │  │ sub/swarm    │  │              │         │
│  │ event ring   │  │ event ring   │  │ event ring   │  │              │         │
│  └──────────────┘  └──────────────┘  └──────────────┘  └──────────────┘         │
│  shared: lanchat hub · IM gateway · A2A server · tunnel / WebUI · MCP · plugins │
└─────────────────────────────────────────────────────────────────────────────────┘
```

The pieces of a main agent already exist as objects the host wires per session in
`cmd/ggcode/tui2_open.go` (`InteractiveRuntimeCore`, `subagent.Manager`, swarm
manager, `tui2.Backend`, `tui2.Shell`). This design adds the **Fleet** that owns
several of them, the **Room**, the **Board**, a per-agent **event ring** (so other
panes can mirror an agent live), the **wake rules** that turn posts into agent
turns, and the tools that make coordination cheap. Teammates and sub-agents stay
what they are (workers an agent owns).

## 2. What the human sees (TUI2)

```
┌─ Room ────────────────────────────────────────┐┌─ reviewer ▮ ───────────────┐┌─ frontend ─────────┐
│ dev: plan "land #6339" - I'll coordinate      ││ ⠸ reviewer · working       ││ frontend · idle     │
│   @reviewer lock order in agent_tool.go?      ││   read_file agent_tool.go  ││   last: PR #6340    │
│ reviewer: on it, reading toolExecMu paths     ││                            ││                     │
│ frontend: taking the sidebar section (t-3)    ││ Thinking                   ││ (mirror: live text, │
│ ▮ you: @reviewer also check the yield close   ││ "the reacquire path …"     ││  reasoning, tool    │
│                                               ││ ● read_file agent_tool.go  ││  rows, status card) │
├───────────────────────────────────────────────┤│ ▸ run_command go vet …     ││                     │
│ compose: @who … (human)      budget ▮▮▮▮▮▯ 4/6 ││                            ││                     │
└────────────────────────────────────────────────┘└────────────────────────────┘└─────────────────────┘
 dev ▮ focused · working · run_command make test │ ◆ 2 working · 3 unread · ⚠1 · Alt+B board · Alt+R room
```

- **Room column** (left, `Alt+R` toggles): the stream with `name_role`, time,
  avatar colour; mentions highlighted; assignment / declination / join lines as
  system rows; compose box at the bottom (human voice; `@name` addresses,
  `@all` wakes everyone); the **conversation budget** meter (agent-to-agent streak)
  in the compose line.
- **Panes**: the **focused** agent is a full `Shell` (its real transcript, input,
  dialogs); the other agents are **mirror panes** rendered from their event rings
  with the agent-view renderer (`agent_view.go`: text, reasoning, tool rows with
  results, status card). Up to three panes side by side; further agents as tabs
  on the pane strip. `Alt+1..9` / `Ctrl+PgUp·PgDn` / click focuses a pane: the
  focused agent's Shell mounts in its region and the previous one becomes a mirror.
  This keeps `Shell` unchanged (one mounted Shell) while every agent stays visible.
- **Status bar**: focused agent's spinner, `◆ N working · M unread · ⚠ approvals`,
  budget when it is running low.
- **Board** (`Alt+B`): grouped by plan - coordinator, tasks (owner, state,
  progress, age, blocked-by); human actions: reassign, close, `continue`.
- **Commands**: `/agent spawn|close|list|subscribe|focus`, `/all <prompt>`,
  `/continue` (reset the conversation budget), `/room` (toggle).

## 3. Runtime

### 3.1 `internal/peers` (new, no TUI imports)

| Component | Responsibility |
|-----------|----------------|
| `Agent` (main) | one runtime: `InteractiveRuntimeCore`, registry clone, policy snapshot, approval handler, `subagent.Manager`, swarm manager, worktree, model, role, charter, event ring (`Ring`, last 400 events recorded from the host's stream callback) |
| `Fleet` | owns agents: spawn (human or tool), restore (`agents.json`), close, `agents.max` (6), failure containment (`safego.Recover("peers.agent")`: a panicking agent is `failed`, others continue), focus callbacks, roster for clients |
| `Room` | append-only log (`room.jsonl`) + in-memory index; `Post(from, text, mentions, kind)`; membership; per-agent `last_read` cursor; wake evaluation on every post; conversation budget (`agents.talkBudget`, default 6) |
| `Wake` | per agent: if idle and (mentioned or subscribed `all`) → one turn carrying the unread Room slice (and pending board items) as a digest prompt; working → queued for the next boundary; `urgent` interrupts; batched like the leader-inbox wake (`StartLeaderInboxIdleWake` generalised) |
| `Board` | plans and tasks, file-backed (`.ggcode/board/plan-<id>.json`, CAS on `rev`), state machine below, dependencies, reassign-on-leave |
| `Claims` | `.ggcode/claims.json` (CAS, TTL) - only used by `--shared` agents |
| `FleetView` | read model for every client: roster (status, inflight head, unread), Room tail, board summary, budget, approval queue length |

Wiring: `tui2RuntimeDeps` splits into fleet-level (`imMgr`, `lanchat`, `a2aServer`,
`mcpMgr`, `pluginMgr`, `cronScheduler`, tunnel host) and per-agent (`core`,
`subMgr`, swarm manager, backend, ring) - the home agent is built exactly as today;
`runOpenTUI` hands the fleet to the Shell through new `Options` fields (`Fleet`,
`OnAgentSpawn`, `OnAgentClose`, `OnFocusAgent`) next to `LANChat`. The per-agent
event ring is recorded in the host's `OnEvent` wrapper (every `StreamEvent` the
Shell already receives).

### 3.2 Boundaries

- Agent tools are the main agent's tools today, plus the Room / Board / spawn tools
  below; `SubAgentBlocked` on all of them so sub-agents and teammates never post,
  assign or spawn (the boundary audit test in `internal/tool/subagent_boundary_test.go`
  gains the new names).
- **home-only**: `restart`, `start_share` / etunnel, `im` binding, fleet-level
  `config` writes (`agents.*`, `a2a.*`, `im.*`); cron entries carry the agent name
  so the right agent wakes.
- MCP / plugin managers are fleet-level; each agent gets a registry clone.

### 3.3 Tools

| Tool | Input | Behaviour |
|------|-------|-----------|
| `room_say` | `text`, `mentions[]` | posts as the agent; mentioned agents are woken; refuses when the conversation budget is exhausted (returns `budget: human input needed`) |
| `room_history` | `since` (cursor) | the Room slice the agent has not read, with mentions flagged |
| `room_subscribe` | `mentions\|all\|none` | changes the agent's own wake rule |
| `peer_ask` | `agent`, `question`, `timeout` (default 120 s, max 600 s) | posts the question as a mention and waits for that agent's reply (its `room_say` with `in_reply_to`); late reply = Room item at the next boundary; ack-only refused; 6 / min / agent |
| `peer_context` | `agent`, `faces[]` | status, current tool, recent turns / activity / plan from the agent's ring and board entries - read-only, untrusted data |
| `agent_spawn` | `role`, `charter`, `model?`, `worktree?` | creates a main agent (policy snapshot inherited), announces it in the Room, returns the name; refuses past `agents.max` |
| `agent_close` | `agent`, `force?` | idle agent: closes; working agent: only the spawner or `force` (asks in the Room otherwise, returns `pending`); releases claims, reassigns its tasks, announces the leave |
| `plan_create` / `plan_list` | `subject`, `goal`, `tasks[]?` | a plan with `coordinator = self`; any agent may create one |
| `task_assign` | `agent`, `task`, `plan`, `depends_on[]?` | creates the task owned by `agent`, posts an assignment mention (wakes it) |
| `task_take` / `task_start` | `task` | self-assign an unassigned task / accept an assignment (coordinator informed in the Room) |
| `task_decline` | `task`, `reason` | back to `unassigned`; reason posted in the Room |
| `task_done` / `task_update` | `task`, `summary`, `pr?` / `progress`, `note` | `delivered` with summary / progress note on the Board |
| `claim_files` / `release_files` / `file_claims` | `paths[]`, `ttl` | shared-cwd agents only; edit tools warn (never block) on a foreign live claim |

### 3.4 Wake rules and the conversation budget

- A post is evaluated against every other agent: mentioned → wake; else `all`
  subscribers → wake; else nothing (they read it via `room_history` at their next
  turn or in their digest).
- A wake carries the unread slice since the agent's `last_read` (mentions first),
  capped at 40 messages / 8 KB; the agent's reply is a normal turn.
- **Budget**: the Room counts consecutive agent posts without a human post; at
  `agents.talkBudget` (6) further `room_say` calls return `budget exhausted` and the
  Room shows `human input needed - /continue`; the human's post or `/continue`
  resets it. Prevents two agents from spending the night agreeing with each other.
- Working agents are never interrupted except by `urgent`.

### 3.5 Board state machine

Plan: `active → done` (all tasks delivered) `| dropped`. Task: `unassigned →
assigned → active → delivered`; `assigned → declined → unassigned` (reason kept);
`blocked` while a dependency is not delivered; owner leaving (closed) → `unassigned`
with `reassigned_from`. Acceptance of delivered work stays on GitHub PRs.

### 3.6 Remote peers (P4)

The process keeps one LAN identity; Room posts relay to / from remote processes
through LAN chat (`broadcast` for Room traffic, `Message.Seat` for a specific
agent), `peer_ask` across machines rides `in_reply_to`. Remote peers appear in the
Room as members and in the roster; their panes are mirrors over `a2a_introspect`.

## 4. Data models

- `.ggcode/room.jsonl`: `{"id","at","from","kind":post|assignment|declination|join|leave|notice,"text","mentions":[],"in_reply_to","task","urgent"}`.
- `.ggcode/agents.json`: `[{"name","role","model","worktree","charter","spawned_by","created_at","subscription"}]` (home agent implicit).
- `.ggcode/board/plan-<id>.json`: `{"id","rev","subject","goal","coordinator","state","tasks":[{"id","title","owner","state","progress","depends_on":[],"summary","pr","reassigned_from","updated_at"}]}`.
- `.ggcode/claims.json`: `[{"prefix","agent","until"}]` with `rev`.
- Event ring per agent: last 400 `StreamEvent`s (text, reasoning, tool call / result, done) for mirrors and `peer_context`.

## 5. Clients beyond the TUI

One `FleetView`, one event contract (`room_post`, `agent_spawn`, `agent_status`,
`agent_text` (ring item, cursor-paged), `board_update`, `fleet_focus`); actions
carry an `agent` field on the existing interaction channel (prompt, room post,
approve / reject, assign).

- **Desktop**: Room as the left column, one pane per agent on the right with
  **full transcripts side by side** (the web frontend can mount several), Board
  tab, spawn / close / focus from the UI, native notifications with the agent name.
- **Mobile**: Room tab first (stream + compose as the human), one tab per agent
  (live transcript, Reply box bound to that agent, status card), approvals as
  per-agent cards, pushes for mentions / `urgent` / approvals only.
- **IM**: the bound chat **is** the Room for the human - human messages are Room
  posts, agent posts relay with `name_role` prefixes (batched digests), `@name`
  wakes, approvals arrive as numbered actions with the agent name; one account =
  one gateway (`instance_detect.go`).

## 6. Error handling

| Situation | Behaviour |
|-----------|-----------|
| agent panics / turn error | contained by `Fleet`; the agent is `failed` (pane + Room notice); others continue; a new prompt or `/agent close` |
| `agents.max` reached | `agent_spawn` refuses with the count; the Room notice suggests `/agent max N` |
| worktree creation fails | spawn fails before any runtime exists; message names the worktree |
| `agent_close` on a working non-spawned agent | asks in the Room, returns `pending`; `force` cancels its run |
| budget exhausted | `room_say` refuses; Room shows `human input needed`; human post / `/continue` resets |
| wake during a turn | queued; delivered at the next boundary as one digest (never two wakes for one agent) |
| approval storm | one dialog mounted (fleet `approvalMu`), queue in the status bar, agent `busy` meanwhile |
| board CAS conflict | re-read + one retry, then `conflict` with both revisions |
| agent closed with work in flight | claims released, tasks `unassigned` with `reassigned_from`, its sub-agents cancelled, its swarm teams persist (#5856) unless `force` |
| restart | `agents.json` restores agents idle, Room replayed, nothing auto-runs |
| memory | idle agent ≈ one teammate's agent + a 400-event ring; mirrors render from rings; default cap 6 |

## 7. Phasing

- **P1 - agents, panes, Room**: `Fleet` / `Agent` / event rings, `/agent spawn|close|list|focus`, panes + mirrors + focus, Room column + persistence + mention wakes + budget, approval queue, `agent_spawn` / `agent_close` / `room_*` tools, `seat_*`/`room_post` events.
- **P2 - coordination**: Board (plans, tasks, state machine, panel), `plan_*` / `task_*` tools, `peer_ask`, `peer_context`, claims for `--shared`.
- **P3 - clients**: desktop Room + side-by-side panes + Board + notifications; mobile Room tab + agent tabs + approval cards; IM Room mapping.
- **P4 - remote peers**: LAN relay of the Room, remote members and mirrors, cross-machine `peer_ask`.

## 8. Testing strategy

- `internal/peers`: fleet spawn / restore / close / max with fake cores; failure
  containment; Room log replay; wake rules (mention / all / none / urgent / working
  → queued, one digest); budget (6 agent posts → refusal, human post resets);
  board state machine and CAS with two writers.
- `internal/tool`: `room_say` budget refusal, `peer_ask` (reply in time / late /
  ack refused / rate limit), `agent_spawn` past max, `agent_close` semantics,
  `task_assign` → wake, `task_decline` → Room reason, boundary audit.
- `internal/tui2`: panes (exactly one Shell mounted, mirrors update from rings,
  focus routing, badges, no focus steal), Room column (post / mention / budget
  meter), approval queue (one dialog, agent name, ⚠N), Board panel; `-race`;
  mutations per guard.
- Clients: websocket mapping tests next to `server_websocket_subagent_test.go`;
  IM Room mapping with the dummy adapter; desktop pane snapshot test.
- End-to-end: three agents in one process - a plan, two assignments, one
  declination, a delivered task; an agent panicking while another finishes.
