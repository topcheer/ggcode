# Multi-Agent Room (peer agents)

A ggcode process can host several **main agents** next to the one it was
started with. Each agent is a full instance - its own workspace, session
store, config, model and reasoning effort - and all of them share one **Room**:
a chat the human and the agents post into, with `@name` mentions that wake the
addressed agent. A task **Board** (P2) and the LAN relay (P4) build on it.

This page describes the terminal UI (the desktop, mobile and WebUI surfaces
mirror it in P3).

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

Room, roster and board live in the global ggcode home keyed by the **host**
workspace - `~/.ggcode/rooms/<key>/room.jsonl`, `agents.json`, `board/` - so a
restart of the process restores the fleet: every agent is rebuilt in its own
workspace on the session it had, idle, and nothing is re-run. An agent whose
workspace has disappeared is listed as `unavailable`.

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
- `peer_ask`, `peer_context` (read-only look at another agent).

The Room host only has these and the planning tools - it cannot edit files or
run commands. Sub-agents and teammates never get these tools.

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

## Notes

- A spawned agent inherits the process permission mode.
- `agents.json` is the roster: `name`, `role`, `workspace`, `model`,
  `session_id`, `charter`, `spawned_by`, subscription.
- LAN identity stays with the process (one `name_role` per ggcode instance).
