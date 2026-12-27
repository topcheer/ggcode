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

## Notes

- A spawned agent inherits the process permission mode.
- `agents.json` is the roster: `name`, `role`, `workspace`, `model`,
  `session_id`, `charter`, `spawned_by`, subscription.
- LAN identity stays with the process (one `name_role` per ggcode instance).
