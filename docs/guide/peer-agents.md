# Multi-Agent Room (peer agents)

A ggcode process can host several **main agents** next to the one it was
started with. Each agent is a full instance - its own workspace, session
store, config, model and reasoning effort - and all of them share one **Room**:
a chat the human and the agents post into, with `@name` mentions that wake the
addressed agent. A task **Board** (P2) and the LAN relay (P4) build on it.

This page describes the terminal UI; the other surfaces of the same Room
(desktop, WebUI, mobile, IM) are listed under [Other surfaces](#other-surfaces).

## The Room

- With one agent nothing changes: the panel you know is the landing screen.
- From the second agent on, the **Room is the landing screen**: the discussion
  stream with a compose box on the left, the **agents list** on the right
  (status, current tool, workspace, model, unread `①` and approval `⚠`
  badges). The list always starts with the Room host (`room · host`).
- `Enter` (or a click) on an agent opens **its panel**: the same shell as a
  standalone instance (transcript, composer, sessions sidebar, `/model`,
  settings, approvals) with a `← Room` button in the status bar. `Alt+R`
  switches between the Room and the last panel. Hidden panels keep running
  their turns; the status bar of every panel carries the fleet summary
  (`◆ 2 working · ① 3 unread · ⚠ 1 approvals · Alt+R Room`).
- **Approvals** open one dialog at a time and name the agent in the title
  (`Permission required · reviewer`). A request on a hidden panel only raises
  its `⚠` badge (and the summary); open the panel and it comes up.
- Posting a message **without an @mention** reaches the **Room host** - a small
  agent (`room`) that answers fleet questions, hands work to the right agent by
  @mention, spawns agents when none fits and creates plans. With exactly one
  agent, bare messages go straight to it (today's chat).
- Posting `@name text` wakes that agent with the message. **`Tab` completes
  the `@` you are typing** (agent names, then `human` and `all`; `Shift+Tab`
  cycles back). An @ to a **busy** agent is inserted at its next LLM round
  (like typing in its panel) - a running tool call is never interrupted; only
  you can cancel it.
- **Conversation guard**: when agents talk to each other for 6 messages without
  anyone doing any tool or board work, agent posts stop and the Room asks for
  your input. `/continue` lifts it. Working conversations are never stopped.
- `c` on an agent in the list asks it for a progress summary ("catch up").

## Commands

Typed in the Room's compose box or in any agent panel:

| Command | Effect |
| --- | --- |
| `/agent spawn <role> [--workspace W] [--model M] [--session ID] [--charter C]` | creates a main agent named `<role>` (letters, digits, `-`). Without `--workspace` it gets a **fresh worktree** of the host repository at `.ggcode/worktrees/<role>` (branch `<role>`). `--workspace ../other` takes a relative path (resolved against the host workspace); **`Tab` completes directories** after `--workspace` (`./`, `../`, `/` or `~` - first match, then cycling through the candidates shown above the composer). `--session ID` resumes a persisted session of that workspace; `--new` starts a fresh one. With neither, a **picker lists that workspace's sessions** (keyword search over titles and previews; *New session* on top) and the spawn runs with your pick. `--model` sets the agent's model (it can change it later with its own `/model`). `--charter` is the agent's standing instructions. |
| `/agent close <name> [force]` | closes an agent. A working agent is only closed by its spawner or with `force`; otherwise the Room asks it to wrap up. |
| `/agent list` | roster with status, workspace and model. |
| `/agent subscribe <name> mentions\|all\|none` | changes when the agent is woken: mentions only (default), every message, or never. |
| `/agent <name> <text>` | sends `text` straight to the agent (not posted in the Room). |
| `/all <text>` | posts `text` mentioning every agent. |
| `/continue` | lifts the conversation guard. |
| `/room` | shows the Room. |
| `Alt+R` | toggles Room / last panel. |

Spawning builds a full runtime (config, provider, MCP servers, session) and
takes a few seconds; the Room shows `正在创建 <name> …` meanwhile.

## Where state lives

Room, roster, board and claims live in the global ggcode home keyed by the
**host** workspace - `~/.ggcode/rooms/<key>/room.jsonl`, `agents.json`, `board/`,
`claims.json` - so a restart of the process restores the fleet: every agent is
rebuilt in its own workspace on the session it had, idle, and nothing is
re-run. An agent whose workspace has disappeared is listed as `unavailable`.

## Tools the agents get

Main agents (and the Room host) can use:

- `room_say(text, mentions)` - post in the Room (refused while the guard is
  tripped).
- `room_history(since, limit)` - what the agent has not read yet.
- `room_subscribe(mode)` - its own wake rule.
- `session_search(query, workspace, limit)` - persisted sessions of **every**
  workspace on the machine, so an agent can hand a valid `session_id` to a
  spawn.
- `agent_spawn(role, charter, workspace?, model?, session_id?)` - spawn a
  main agent (no count limit). An unknown session fails with the nearest
  matches; a session of another workspace is refused unless `workspace` was
  omitted (then the session's workspace is adopted).
- `agent_close(agent, force?)`, `fleet_summary()`.
- `plan_create(subject, goal, tasks, coordinator?)`, `plan_list()` - the
  shared Board (below).
- `task_assign(plan_id, task_id, owner)`, `task_take`, `task_start`,
  `task_decline(reason)`, `task_done(summary, evidence)`, `task_progress`,
  `task_accept` - the task lifecycle on the Board.
- `peer_ask(agent, text, timeout_sec?)` - ask another agent and wait for its
  answer; `peer_context(agent)` - a read-only look at another agent.
- `claim_files(paths, ttl_minutes?)`, `release_files(paths)`, `file_claims(path?)` -
  the file claims, for agents that share a directory (below).

The Room host only has these and the planning tools - it cannot edit files or
run commands. Sub-agents and teammates never get these tools.

### Board tools

Every main agent works on the shared Board through the same tools the Board
panel shows (`Alt+B`):

- `plan_create` writes a plan with its tasks (a task may `depends_on`
  earlier tasks) and names the coordinator - the agent that accepts delivered
  work when acceptance is delegated to it.
- `task_assign` hands a task to an owner and posts a Room mention that wakes
  it; `task_decline` gives the task back with the reason posted in the Room
  so the coordinator sees why. `task_take` picks up a task assigned to you
  (or an unassigned one).
- `task_start` refuses a task whose dependencies are not accepted yet (the
  error names them); `task_progress(progress, note?)` records a status line
  on a task you own - the tool is named `task_progress` because the session's
  own task board already has `task_update`.
- `task_done` delivers the task with a summary and the evidence (changed
  files, commands, PR / MR link); `task_accept` is human-only from the Board
  panel, or the coordinator's when the plan delegates acceptance to it, and
  is refused for every other agent.
- `peer_ask` posts the question as a mention carrying a reply token and
  returns the peer's `room_say(..., reply_to)` answer: in time (`ok`), late
  (`late: true`, the reply still arrives in the Room), an ack-only reply
  (`ack: true` - ask again for substance) or the conversation guard's refusal
  verbatim. At most 6 asks per minute.

### File claims

Agents spawned with `--workspace` into the **same directory** (the default
worktrees never overlap) step on each other's files. Before editing, an agent
calls `claim_files` with the files or directories it is about to touch; a
directory claim covers everything below it. A claim holds for `ttl_minutes`
(default 30, at most 240) and claiming again extends it. `claim_files` **fails
when another agent holds a live claim** on the path (or above or below it) and
names the holder and the expiry - coordinate in the Room (`@holder`) or wait
instead of editing. `file_claims` lists every claim (and with `path`, names its
holder); `release_files` frees the agent's own claims, and everything it holds
is released when it is closed or when its claims expire.

The edit tools never block on a claim - `edit_file`, `write_file`,
`multi_edit_file`, `multi_file_write` and `apply_patch` append a warning line
to a successful result when the file is claimed by another agent
(`WARNING: <path> is claimed by <holder> until <time> (file_claims); coordinate
in the Room before editing`). The claims live in `claims.json` of the Room dir
with a revision, so two agents (also two processes) never overwrite each
other's claims.

## LAN chat: remote members

With LAN chat on, the Room is what the LAN talks to (once the Room host
exists; a single-agent process keeps today's LAN chat behaviour):

- An inbound LAN message enters the Room as a post of the remote member -
  `nick/role` for a human, `nick/agent` for another process's agent (sent as
  `<agent> text`) - and is routed like any post: a bare human post reaches
  the Room agent, `@name` wakes that agent. Remote members are listed after
  the local agents in the Room's agents list and in `fleet_summary`
  (`Remote members (LAN)`); their rows are read-only (no panel).
- Local posts go out under the process identity: the human's verbatim, an
  agent's as `<agent> text`. Posts that came from the LAN are not relayed on
  (one hop).
- Another process addresses your agents as `@<nick>-<agent>`; your `@name`
  mentions of a remote agent use the same alias.
- `peer_ask` works across machines: the question carries the reply token
  (`[reply_to=<nick>#N]`), the answer carries it back and reaches the
  waiting ask.
- The hub's approval flow is unchanged: a message that needs approval still
  waits for it; an approved message then enters the Room instead of
  starting a home-agent turn.

## Client events

The Room and the fleet are mirrored to clients - the WebUI browser (on its
chat socket, `/api/chat/ws`) and a mobile share (through the tunnel broker,
where the frames travel like the `subagent_*` events). Every event names the
agent it is about in an `agent` field; payload fields are snake_case.

| Event | Fields | When |
| --- | --- | --- |
| `room_post` | `agent` (speaker), `cursor` (message id), `at`, `from`, `kind` (`post`, `assignment`, `declination`, `join`, `leave`, `notice`), `text`, `mentions`, `in_reply_to`, `task`, `urgent` | every message appended to the Room log |
| `agent_spawn` | `agent`, `at`, `name`, `role`, `model`, `workspace`, `session_id`, `charter`, `spawned_by`, `home`, `status` | an agent joins the roster (spawn or restore) |
| `agent_status` | `agent`, `status` (or `closed` when the agent left), `reason`, `inflight` (the agent's current tool: the latest open tool call of its ring), `unread`, `approvals`, `model`, `workspace`, `role` | status, unread, approval or model changes; an agent leaving |
| `agent_text` | `agent`, `cursor` (ring sequence), `at`, `kind` (`text`, `reasoning`, `tool_call`, `tool_result`), `text`, `tool`, `tool_id`, `is_error` | one transcript item of an agent (tool results are cut at 2000 runes, call arguments at 500) |
| `board_update` | `reason` (`leave`, `change`, `replay`), `plans[]` (`id`, `subject`, `state`, `rev`, `coordinator`, `acceptance`, `tasks` counts by state) | an agent leaves (its tasks go back to unassigned), the board tools call `Fleet.BoardChanged()`, the (re)connect replay |
| `fleet_focus` | `agent` (`""` = the Room view) | the human switches the panel they look at |

**Replay by cursor.** Every `room_post` carries the Room message id and every
`agent_text` the ring sequence as its `cursor`. A (re)connecting browser passes
what it saw last as the `cursor` query parameter
(`/api/chat/ws?cursor=room=12;alice=40`) - the newest Room message id and, per
agent, the newest ring sequence - and receives only what follows: the roster
(`agent_spawn` + `agent_status` for every agent, so the client replaces its
roster), the Room messages after the cursor, each agent's ring items after its
cursor, a `board_update` (`reason: replay`), the current `fleet_focus`, and
finally `fleet_replay_done` with the cursor to resume from next time. Pages are
the newest 200 messages and 100 ring items per agent. A cursor of `0` for an
agent means "nothing seen". Delivery is at-least-once: dedupe by
(`type`, `agent`, `cursor`). On the mobile share the same frames are recorded
with event ids, so the tunnel's own `last_event_id` replay carries them.

**Actions.** A browser addresses the Room through the same socket; an action
that names an agent must carry it in `agent`, and an unknown agent is answered
with `{"type":"error","error":"unknown agent \"x\"","agent":"x"}`:

- `{"type":"room_post","text":"..."}` posts to the Room as the human. With
  `"agent":"name"` (must be in the roster) the text becomes an `@name` mention,
  so the Room's own routing wakes that agent and the post stays in the log.
  Answered with `{"type":"fleet_ack","action":"room_post","cursor":<id>}`; the
  `room_post` event itself reaches the sender like every other subscriber.
- `{"type":"fleet_focus","agent":"name"}` (or `"room"`) records which agent the
  client looks at; every subscriber receives the `fleet_focus` event.

## Other surfaces

Every surface talks to the **same** Room, roster and Board of the process:

- **Desktop** (Wails) - `Alt+R` Room / `Alt+B` Board: the Room stream with
  the agents list, a per-agent panel with `← Room`, the Board with the human
  actions, spawn with the workspace and session pickers, catch-up, close;
  native notifications name the agent. The desktop cannot build another
  agent's runtime yet: spawn shows the reason and non-home agents open as
  transcript panels. See [desktop.md](desktop.md#room-and-agents).
- **WebUI** - one URL per process: once a fleet exists the **fleet console**
  replaces the chat page (Room | Board, agents list, a per-agent WebUI with a
  back button, spawn, close, catch-up, per-agent approval cards); with one
  agent the chat is unchanged. See [webui.md](webui.md#fleet-console).
- **Mobile** - the Room tab (stream, compose as the human, agents list),
  per-agent panels and approval cards; pushes only for `@human` mentions,
  `urgent` posts and approvals. See [mobile.md](mobile.md#room-and-agents).
- **IM** - a bound IM chat **is** the Room: your messages become Room posts
  (bare ones reach the Room host, `[reply_to=N]` answers a question), agent
  posts arrive as batched `name_role` digests, approvals are numbered per
  agent (`1` allows, `n 1` denies). See
  [im-integration.md](im-integration.md#im-is-the-room).
- **LAN chat** - remote members and cross-machine asks, see above.

## Notes

- A spawned agent inherits the process permission mode.
- `agents.json` is the roster: `name`, `role`, `workspace`, `model`,
  `session_id`, `charter`, `spawned_by`, subscription.
- LAN identity stays with the process (one `name_role` per ggcode instance).
