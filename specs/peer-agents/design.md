# Multi-Agent Room — Design

Feature: `peer-agents` (rev 6) · Requirements: `specs/peer-agents/requirements.md` · Status: DRAFT for approval (owner decisions 2026-12-27)

## 1. The model: independent instances around one Room

Every main agent is what a separate `ggcode` process is today - a full runtime
bound to its **own workspace**: that directory's config, sessions, `.ggcode/`,
cwd, skills and tools, and its **own model settings** (vendor / endpoint / model /
reasoning effort) resolved exactly like a standalone session started there. The
process simply hosts several of them. Nobody is the leader: any agent may
coordinate a plan, any agent may be assigned by another. What they share is the
**Room** (a persistent group chat every agent and the human belong to) and the
**Board**. Both are keyed by the host workspace and stored under the ggcode
home (`~/.ggcode/rooms/<workspace-key>/`) - the convention sessions already use
(`~/.ggcode/sessions` with a `workspace` field) - never inside the repository.
There is no cap on agents. **The Room has a host**: the **Room agent** (`room`),
a small LLM member that receives bare human messages and routes them - answers
fleet questions, @-mentions the right agents, spawns one when nobody fits, creates
plans on request, offers catch-up summaries. Everything that ever runs is an
agent's own LLM turn - woken by a mention, by the Room agent's routing, a board
assignment, a cron, or typed into its panel; tools such as `agent_spawn` are
called from an agent's turn, never by the Room log itself.

```
┌──────────────────────────── one ggcode process ────────────────────────────────┐
│ ggcode home ~/.ggcode/rooms/<host-workspace-key>/                                    │
│   room.jsonl        ◄── posts, @mentions, assignments, declinations ──►      │
│   board/            plans{coordinator, tasks{owner, state, progress}}         │
│   agents.json       roster{name, role, workspace, model settings, …}          │
│   room (host agent, session room-host) ◄── bare human messages: answer /    │
│        @route / spawn / plan / summarize                                   │
│                                                                                  │
│  ┌────────────────────┐ ┌────────────────────┐ ┌────────────────────┐            │
│  │ home  (host)       │ │ reviewer           │ │ frontend           │  … no cap  │
│  │ workspace: host    │ │ workspace: wt/rv   │ │ workspace: ~/app-x │            │
│  │ own config/sessions│ │ own config/sessions│ │ own config/sessions│            │
│  │ own model settings │ │ own model settings │ │ own model settings │            │
│  │ policy · approvals │ │ policy · approvals │ │ policy · approvals │            │
│  │ sub/swarm · ring   │ │ sub/swarm · ring   │ │ sub/swarm · ring   │            │
│  │ Shell (= a panel)  │ │ Shell (= a panel)  │ │ Shell (= a panel)  │            │
│  └────────────────────┘ └────────────────────┘ └────────────────────┘            │
│  shared: lanchat hub · IM gateway · A2A server · tunnel / WebUI · MCP · plugins │
└──────────────────────────────────────────────────────────────────────────────────┘
```

Everything a main agent consists of is already an object the CLI wires per
workspace in `cmd/ggcode` (`InteractiveRuntimeCore` built from the workspace
config and session store, `subagent.Manager`, swarm manager, `tui2.Backend`,
`tui2.Shell` via `New(Options{App, Backend, …})`). This design extracts that
construction into a reusable **`Agent` builder** (same code path for the home
agent), adds the **Fleet** that owns several, the **Room**, the **Board**, a
per-agent **event ring** (status / unread in the agents list, `peer_context`,
client transcripts), the **wake rules**, and the tools that make coordination
cheap. Teammates and sub-agents stay what they are.

## 2. What the human sees (TUI2)

```
┌─ Room ───────────────────────────────────────────────────────┐┌─ AGENTS ──────────────────────────────┐
│ dev: 我来协调 #6339，建了 plan                                 ││ ● dev_developer   working · glm-5.3      │
│   @reviewer 帮我看 agent_tool.go 的锁顺序？                    ││   run_command · make test · 0:12        │
│ reviewer: 在看 toolExecMu 路径                                 ││   /Volumes/wt/host                      │
│ frontend: 侧栏那块我接了（t-3）                                ││ ● reviewer        working · glm-5.3   ①  │
│ ▮ you: @reviewer 顺带看 yield close                            ││   read_file · agent_tool.go · 0:31      │
│                                                               ││   /Volumes/wt/reviewer                  │
│                                                               ││ ○ frontend        idle · glm-4.7         │
│                                                               ││   ~/app-x                               │
├───────────────────────────────────────────────────────────────┤│ ─ TEAMMATES / SUB-AGENTS (dev) ─       │
│ compose: @谁 … (human)                     budget ▮▮▮▮▮▯ 4/6  ││ ▲▼ select · enter: open panel · r: DM   │
└───────────────────────────────────────────────────────────────┘└────────────────────────────────────────┘
 dev ▮ ● working · run_command make test │ ◆ 2 working · ① 1 unread · ⚠0 · Alt+R room · Alt+B board
```

```
┌ [← Room]  reviewer · glm-5.3 · /Volumes/wt/reviewer ──────────────────────────────────────────────────┐
│                                                                                                          │
│  (the agent's own Shell - exactly today's single-instance UI: transcript, thinking, tool rows, sidebar   │
│   with its sessions, /model, settings, approval dialogs, status bar)                                     │
│                                                                                                          │
│ ▮ input                                                                                                  │
└──────────────────────────────────────────────────────────────────────────────────────────────────────────┘
```

- **Room view** (landing when more than one agent exists; `Alt+R` from anywhere):
  the stream with `name_role`, time and avatar colour; mentions highlighted;
  join / leave / assignment / declination rows; compose box (human voice, `@name`
  addresses, `@all` wakes everyone, no mention = the Room agent); the
  **conversation guard** meter in the compose line; a **catch up** action
  (`@room 刚才发生了什么`).
- **Agents list** (right sidebar of the Room view): one row per agent - status
  dot and word, current tool, clock **only while working** (#6337), model,
  **workspace path**, unread / approval badge; the **Room agent** is the first
  row (`room · host`, its model, no workspace of its own), openable like any panel
  so the human can see why it routed a message. `Enter` / click opens the agent's
  panel; `r` opens a DM; `▲▼` move.
- **Agent panel** = that agent's own `tui2.Shell`, unchanged, plus a **"← Room"**
  button in the header; `Alt+R` also returns. One Shell is mounted at a time
  (the open agent's, or none in the Room view), so switching is instant and the
  Shell code is untouched apart from the header button.
- **Status bar**: the open agent's spinner (or the Room's summary), `◆ N working ·
  ① unread · ⚠ approvals`, budget when running low.
- **Board** (`Alt+B`): grouped by plan - coordinator, tasks (owner, state,
  progress, age, blocked-by); human actions reassign / close / `continue`.
- **Commands**: `/agent spawn|close|list|subscribe`, `/agent <name> <text>`,
  `/all <prompt>`, `/continue`, `/room`. `/agent spawn --workspace <dir>` takes
  relative paths (`../xxx`, resolved against the host workspace like
  `session.NormalizeWorkspacePath`) with **Tab completion of directories** as the
  human types; after the workspace is known it opens a **session picker** for that
  workspace - the existing session picker component (`SessionSearch` with keyword
  search on title and content, `SessionSummary` rows: title, age, message count)
  with "new session" at the top - so the agent starts on an old session or a
  fresh one.
- **Room mode and the Room's name (revision 2026-12-27, owner request).** The
  composer completes the words of a command, not only its name: `/agent `
  offers `spawn` / `close` / `list` / `subscribe` and the agent names,
  `/agent spawn -` the flags, `/agent close ` the closable agents, `/room `
  `close` / `setname` (the shell asks the host that owns the command through
  `Shell.SetSlashArgCompleter`; arrows choose, Tab applies). The Room view's
  composer has no shell of its own: its strip shows the same suggestions through
  `RoomViewOptions.OnSlashSuggest`, which the host answers with the home
  shell's `SlashSuggest`. `/room` from a
  single-agent session turns **Room mode** on: the Room host runs beside `home`
  - the two of them in the Room, the Room the landing screen - and stays until
  `/room close`; already on, the command is ignored. Without the switch the
  host exists only while two or more agents do, as before. `/room close` ends
  Room mode: every agent but `home` leaves and the saved Room is deleted (the
  log, the roster rows, the board's plans, the claims, the name). The Room has
  a **name** shown in its header (`Room · <name>`), one with the seat's LAN
  chat nick: unnamed it is the LAN nick, `/room setname nova` renames both, a
  `/nick` (or `set_identity`) change renames the Room. Both live in
  `meta.json` in the Room dir.

## 3. Runtime

### 3.1 `internal/peers` (new, no TUI imports)

| Component | Responsibility |
|-----------|---------------|
| `Agent` | one main agent = a runtime built from a **workspace**: `InteractiveRuntimeCore`, provider / model settings, session store, registry, policy snapshot, approval handler, `subagent.Manager`, swarm manager, cwd, role, charter, event ring (last 400 `StreamEvent`s); built through the shared `AgentBuilder` (the path `cmd/ggcode` uses for the home agent) |
| `Fleet` | owns agents: spawn (human or tool), restore (`agents.json`), close (release claims, reassign tasks), focus callbacks, failure containment (`safego.Recover("peers.agent")`: a panicking agent is `failed`, others continue); **no cap**. Spawn flow: resolve the workspace (explicit or worktree default) → build the runtime → select the session (picker for the human, `session_id` for the tool, default new) → register, announce in the Room |
| `Host` | the Room agent: a small runtime with its own session (`room-host`, model `agents.roomModel`), woken by every bare human message while two or more agents exist; its tools are `room_*`, `peer_context`, `fleet_summary`, `agent_spawn` / `agent_close` (agents it spawned), `plan_*`, `task_*` - no edits, no commands; every routing turn is a normal turn in its panel |
| `Room` | append-only log (`room.jsonl`) + in-memory index; `Post(from, text, mentions, kind)`; membership; per-agent `last_read`; wake evaluation on every post; conversation guard (`agents.talkGuard`, 6) |
| `Wake` | per agent: idle and addressed (mentioned, or the host for a bare human message) → one turn carrying the unread Room slice (and pending board items); working → **inserted into the next LLM round** through the same steering queue a message typed into its panel uses; never interrupts; batched like the leader-inbox wake |
| `Board` | plans and tasks, file-backed (`.ggcode/board/plan-<id>.json`, CAS on `rev`), state machine below, dependencies, reassign-on-leave |
| `Claims` | `.ggcode/claims.json` (CAS, TTL) - only for agents that share a directory |
| `FleetView` | read model for every client: roster (status, inflight head, model, workspace, unread), Room tail, board summary, budget, approval queue length |

Wiring: `cmd/ggcode` - the per-workspace construction in `tui2_open.go` moves into
an `AgentBuilder{Workspace, ModelOverride, Policy}` used for the home agent and for
every spawned agent; `tui2RuntimeDeps` keeps the process-global parts (`imMgr`,
`lanchat`, `a2aServer`, `mcpMgr`, `pluginMgr`, `cronScheduler`, tunnel host);
`runOpenTUI` hands the fleet to the Shell through new `Options` fields (`Fleet`,
`OnAgentSpawn`, `OnAgentClose`, `OnOpenAgent`) and a `Header` slot for the
"← Room" button. Per-agent stream events are recorded into its ring by the
host's `OnEvent` wrapper.

### 3.2 Model settings per agent

The builder resolves the agent's provider / model exactly as a standalone
instance does for a session in that workspace: workspace config → session
override → explicit `--model`. `/model`, reasoning effort and provider settings
selected inside an agent panel go through that agent's own core and persist with
its session; the other agents are untouched. The agents list shows each agent's
model.

### 3.3 Boundaries

- Agent tools are the main agent's tools today, plus the Room / Board / spawn
  tools below; `SubAgentBlocked` on all of them so sub-agents and teammates never
  post, assign or spawn (boundary audit test in
  `internal/tool/subagent_boundary_test.go` gains the new names).
- **home-only**: `restart`, `start_share` / etunnel, `im` binding, fleet-level
  `config` writes (`agents.*`, `a2a.*`, `im.*`); cron entries carry the agent
  name so the right agent wakes.
- MCP / plugin managers are fleet-level; each agent gets a registry clone built
  from its own workspace config.

### 3.4 Tools

| Tool | Input | Behaviour |
|------|-------|-----------|
| `room_say` | `text`, `mentions[]` | posts as the agent; mentioned agents are woken; refuses only when the conversation guard tripped (`guard: human input needed`) |
| `room_history` | `since` (cursor) | the Room slice the agent has not read, mentions flagged |
| `room_subscribe` | `mentions\|all\|none` | changes the agent's own wake rule |
| `peer_ask` | `agent`, `question`, `timeout` (default 120 s, max 600 s) | posts the question as a mention and waits for that agent's reply (`in_reply_to`); late reply = Room item at the next boundary; ack-only refused; 6 / min / agent |
| `peer_context` | `agent`, `faces[]` | status, current tool, recent turns / activity / plan from the agent's ring and board entries - read-only, untrusted data |
| `fleet_summary` | `since?` | the fleet read model for the host: roster with status / model / workspace / inflight head, unread counts, board summary, recent Room activity - what the Room agent answers "who is doing what" and "what did I miss" from |
| `session_search` | `query?`, `workspace?`, `limit?` | lists persisted sessions of **all** workspaces on this machine (global store index): id, title, workspace, updated, first-prompt snippet; keyword search on titles plus transcript hits (`JSONLStore.SearchSessions`), child / sub-agent sessions hidden. Main agents and the Room agent use it to find a relevant session before `agent_spawn(session_id=…)` |
| `agent_spawn` | `role`, `charter`, `workspace?`, `model?`, `session_id?` | creates a main agent (default workspace: a fresh worktree of the host workspace; policy snapshot inherited; `session_id` resumes an existing session of that workspace, else a new session). Validation: an unknown id fails with the nearest `session_search` matches; a session of another workspace fails unless `workspace` was omitted, in which case the session's workspace is adopted, announces it in the Room, returns its name; no count limit |
| `agent_close` | `agent`, `force?` | idle agent: closes; working agent: only the spawner or `force` (asks in the Room otherwise, `pending`); releases claims, reassigns tasks, announces the leave |
| `plan_create` / `plan_list` | `subject`, `goal`, `tasks[]?` | a plan with `coordinator = self`; any agent may create one |
| `task_assign` | `agent`, `task`, `plan`, `depends_on[]?` | creates the task owned by `agent`, posts an assignment mention (wakes it) |
| `task_take` / `task_start` | `task` | self-assign an unassigned task / accept an assignment (coordinator informed) |
| `task_decline` | `task`, `reason` | back to `unassigned`; reason posted in the Room |
| `task_done` / `task_update` | `task`, `summary`, `evidence` / `progress`, `note` | `delivered` with evidence (changed files, commands, PR / MR link if any) / progress note on the Board |
| `task_accept` | `task`, `note` | human-only from the Board UI, or the plan's coordinator agent when the human delegated that plan's acceptance; `delivered → accepted` (or `reopen` → `active` with the note) |
| `claim_files` / `release_files` / `file_claims` | `paths[]`, `ttl` | shared-directory agents only; edit tools warn (never block) on a foreign live claim |

### 3.5 Wake rules and the conversation guard

- Who is addressed: a mention → that agent; `@all` → everyone; `@room` → the host;
  a human message with no mention → the **Room agent** while two or more agents
  exist (it answers, @-routes, spawns or plans), or the single agent directly when
  it is alone (today's chat). Agents subscribed `all` additionally read every
  message at their next wake.
- Idle agent → one turn carrying the unread slice since its `last_read` (mentions
  first), capped at 40 messages / 8 KB; the reply is a normal turn.
- Working agent → the message is **inserted into its next LLM round** through the
  runtime's steering queue, exactly like a message typed into its panel while it
  runs: the current tool / model call finishes, the next round sees the message.
  Nothing interrupts a running turn (only the human can cancel, as today).
- **Conversation guard** (cost guard against agent-to-agent ping-pong): the Room
  counts consecutive agent posts without a human post; when that streak reaches
  `agents.talkGuard` (6) **and those turns contained no activity** (no tool call,
  no board change), further `room_say` calls return `guard: human input needed`
  and the compose line says so; the human's post or `/continue` resets it. Working
  conversations never trip it.

### 3.6 Board state machine

Plan: `active → done` (all tasks accepted) `| dropped`. Task: `unassigned →
assigned → active → delivered → accepted`; `delivered → active` on `reopen`
(note kept); `assigned → declined → unassigned` (reason kept); `blocked` while a
dependency is not accepted; owner leaving (closed) → `unassigned` with
`reassigned_from`. A task whose files span workspaces names the workspace in its
contract. Acceptance belongs to the human (Board UI) or, per plan, to its
coordinator when the human delegates it; evidence is whatever the agent attached -
a PR / MR link only if the project uses one.

### 3.7 LAN chat identity and remote agents (P4)

The LAN identity belongs to the **process**, not to the home agent: one
`name_role` per process, as today. Inbound LAN messages enter the Room as posts
from the remote peer and are routed like any message (bare → Room agent, `@agent`
→ that agent); outbound agent posts go under the process identity with the agent
name attached (`<nick>/<agent>` / `from_agent`). Remote agents appear in the
Room as members and in the agents list; their panels are read-only mirrors over
`a2a_introspect`.

**Addressed only (revision 2026-12-27, owner decision).** The Room is the
process's and never leaves it: no Room post is broadcast over LAN chat. Only a
message the hub addresses to this process's agent role enters the Room - a
human's DM after the human's approval (the approval rule is unchanged), another
process's agent once verified - and the Room's answer goes back to that member
only, as a direct message to its node (the human's inbox for a human, the
agent role for an agent, the agent named with `to_agent`). The process's
roster rides its presence (`Participant.Agents`), so a peer knows which agent
to address; a remote agent's bare `@name` names an agent of its own process
and wakes nobody here. `peer_ask` across machines rides `in_reply_to`: the
question is DM'd to the asked member, the answer DM'd back with the token.

## 4. Data models

- Room message (one JSON per line in `room.jsonl`): `{"id","at","from","kind":post|assignment|declination|join|leave|notice,"text","mentions":[],"in_reply_to","task","urgent"}`.
- Room / roster / board / claims / meta: `~/.ggcode/rooms/<host-workspace-key>/` - `room.jsonl`, `agents.json` (`[{"name","role","workspace","model":{…},"session_id","charter","spawned_by","created_at","subscription"}]`, home agent implicit, the Room agent is the entry with `"role":"room"` and session `room-host`), `board/plan-<id>.json` (`{"id","rev","subject","goal","coordinator","state","tasks":[{"id","title","owner","workspace?","state","progress","depends_on":[],"summary","pr","reassigned_from","updated_at"}]}`), `claims.json` (`[{"prefix","agent","until"}]` with `rev`), `meta.json` (`{"on":true,"name":"nova"}` - Room mode on and the Room's name; absent = off, unnamed). The key is `session.NormalizeWorkspacePath(hostDir)` hashed into a directory name, as sessions key their `workspace` field.
- Event ring per agent: last 400 `StreamEvent`s.

## 5. Clients beyond the TUI

One `FleetView`, one event contract (`room_post`, `agent_spawn`, `agent_status`
(name, role, model, workspace, status word, inflight head, unread),
`agent_text` (ring item, cursor-paged), `board_update`, `fleet_focus`,
`room_meta` - the Room's name and mode, leading every replay and following
`/room`, `/room setname` and `/room close`; on the close it carries the reset
and the id floor, so every copy drops the old stream at once while message
ids stay monotonic - a cursor survives the reset); actions
carry an `agent` field on the existing interaction channel (prompt, room post,
approve / reject, assign) and `room_mode` (`on` / `name`: the Room mode
switch and the rename from every surface).

- **WebUI** (`internal/webui`): the same fleet console as the TUI in the browser -
  one URL per process: Room landing view (stream + compose, agents list with status /
  model / workspace), Board, catch-up; clicking an agent opens **that agent's full
  WebUI** (chat, its workspace's sessions, settings, approvals - today's pages)
  with a back button; spawn (workspace + session pickers) / close from the UI; the
  same `room_*` / `agent_*` events; the mobile app renders them too.
- **Desktop**: Room as the landing view with the agents list (status, model,
  workspace); clicking an agent opens its full panel (the single-instance desktop
  UI) with a back button; Board tab; spawn dialog = workspace picker + session
  picker with keyword search; close / focus from the UI; native notifications
  naming the agent.
- **Mobile**: Room tab first (stream + compose as the human, agents list), tapping
  an agent opens its panel (live transcript, Reply bound to that agent, status
  card, back button); approvals as per-agent cards; pushes for mentions /
  `urgent` / approvals only; spawn offers the session picker with search.
- **IM**: the bound chat **is** the Room for the human - human messages are Room
  posts, agent posts relay with `name_role` prefixes (batched digests), `@name`
  wakes, approvals arrive as numbered actions with the agent name; one account =
  one gateway.

## 6. Error handling

| Situation | Behaviour |
|-----------|-----------|
| agent panics / turn error | contained by `Fleet`; the agent is `failed` (row + Room notice); others continue; a new prompt or `/agent close` |
| Room agent fails | bare messages get an error row in the Room; `@` any agent still works; the next bare message restarts the host |
| workspace missing at restore / spawn | agent `unavailable` with the path; spawn fails before any runtime exists |
| worktree creation fails (default workspace) | spawn fails with the worktree path in the message |
| `agent_close` on a working non-spawned agent | asks in the Room, returns `pending`; `force` cancels its run |
| conversation guard tripped | `room_say` refuses; compose line shows `human input needed`; human post / `/continue` resets |
| message for a working agent | inserted into its next LLM round via the steering queue (one digest, never two inserts for one agent); no interrupt |
| approval storm | one dialog mounted (fleet `approvalMu`), queue in the status bar, `⚠` on the agent row, agent `busy` meanwhile |
| board CAS conflict | re-read + one retry, then `conflict` with both revisions |
| agent closed with work in flight | claims released, tasks `unassigned` with `reassigned_from`, its sub-agents cancelled, its swarm teams persist (#5856) unless `force` |
| restart | `agents.json` restores agents idle, Room replayed, nothing auto-runs |
| memory | no cap (owner decision); each idle agent ≈ one teammate's agent + a 400-event ring; the agents list shows RSS per agent so the human can decide |

## 7. Phasing

- **P1 - agents, Room view, agent panels**: `AgentBuilder` + `Fleet` / `Agent` /
  rings, `/agent spawn|close|list|focus|subscribe`, Room view + agents list +
  agent panel switching with the back button, Room persistence + mention wakes +
  budget, approval queue, `agent_spawn` / `agent_close` / `room_*` tools, client
  events.
- **P2 - coordination**: Board (plans, tasks, state machine, panel), `plan_*` /
  `task_*` tools, `peer_ask`, `peer_context`, claims for shared directories.
- **P3 - clients**: desktop Room + agents list + full panels + Board +
  notifications; mobile Room tab + agents list + agent panels + approval cards;
  IM Room mapping.
- **P4 - remote agents**: LAN relay of the Room, remote members and mirrors,
  cross-machine `peer_ask`.

## 8. Testing strategy

- `internal/peers`: builder creates an agent from a temp workspace with its own
  config and model settings; fleet spawn / restore / close (no cap) with fake
  cores; failure containment; Room log replay; wake rules (mention / all / none /
  urgent / working → queued, one digest); budget; board state machine and CAS.
- `internal/tool`: `room_say` budget refusal, `peer_ask` (in time / late / ack
  refused / rate limit), `agent_spawn` with an explicit workspace, `agent_close`
  semantics, `task_assign` → wake, `task_decline` → Room reason, boundary audit.
- `internal/tui2`: Room view (post / mention / budget meter / agents list rows
  with workspace and clock only while working), panel switching (exactly one
  Shell mounted, back button returns, input routes to the open agent, badges
  without view switching), approval queue (one dialog, agent name, ⚠N), Board
  panel; `-race`; mutations per guard.
- Clients: websocket mapping tests next to `server_websocket_subagent_test.go`;
  WebUI Room / agents-list / panel routing tests; IM Room mapping and LAN inbound
  routing with the dummy adapter; desktop agents-list snapshot test.
- End-to-end: three agents in three workspaces - a plan, two assignments, one
  declination, a delivered task; an agent panicking while another finishes.
