# Multi-Agent Room (peer agents)

A ggcode process can host several **main agents** next to the one it was started with. Each is a full instance - its own workspace, session store, config, model and reasoning effort - and all share one **Room**: a chat the human and the agents post into, with `@name` mentions that wake the addressed agent. A task **Board** and the LAN relay build on it.

This page describes the terminal UI; the other surfaces of the same Room (desktop, WebUI, mobile, IM) are listed under [Other surfaces](#other-surfaces).

## The Room (TUI)

- **Landing screen**: with one agent, nothing changes unless **Room mode** is on (`/room`): then the Room host runs beside `home` and the Room is the landing screen (`/room close` ends it). From the second agent on, the Room is the landing screen - the discussion stream with a compose box on the left, the **agents list** on the right - unless you are typing in a panel or a dialog is open there (a notice says `Room 就绪 · Alt+R 查看`).
- **Agents list**: one row per agent - status, current tool (`thinking…` until its first tool call, then the tool name and a running clock `m:ss`, or `failed: <reason>` / `unavailable` with the reason) and the workspace (`.` = host workspace, `./.ggcode/worktrees/<name>` = a worktree of it, `~` = the home directory, otherwise the full path; the model is not listed). It starts with the Room host (`room · host`), then the local agents, then remote members (read-only rows). Badges: `① N` output you have not seen (one count per item; cleared by opening the panel or the agent's own Room post), `⚠ N` open approvals.
- **Panels**: `Enter` (or a click) on an agent opens its panel - the same shell as a standalone instance (transcript, composer, sessions sidebar, `/model`, settings, approvals) with a `← Room` button. `Alt+R` toggles Room / last panel; `Alt+B` opens the Board; `Alt+A` the Agents & teams panel. Hidden panels keep running their turns; every panel's status bar carries the fleet summary (`◆ 2 working · ① 3 unread · ⚠ 1 approvals · Alt+R Room`). A hidden panel never takes the keyboard; after a dialog closes or a resize the shown screen's composer gets the keys back within half a second. A client's focus (the browser's panel click) moves the TUI to that panel too - never off the Board, nor off a panel with a draft or a dialog.
- **Leaving**: two `Ctrl+C` quit from the Room as from the home screen (the first shows *Press Esc or Ctrl+C again to quit*), even while the Room host is busy with a wake; `Ctrl+C` with a dialog open closes that dialog first.
- **Posting**: a message **without an @mention** reaches the **Room host** - a small agent (`room`) that answers fleet questions, hands work to the right agent by @mention, spawns agents when none fits and creates plans. With exactly one agent, bare messages go straight to it; if the host cannot run, `home` gets the message. `@name text` wakes that agent (names match case-insensitively); typing `@` lists the matching names (`↑`/`↓` choose, `Tab`/`Shift+Tab` cycle, `Enter` completes without sending, `Esc` closes). An @ to a busy agent is inserted at its next LLM round; a running tool call is never interrupted, only you can cancel it. A reply renders with `↳`. An unknown `/command` is refused with the Room's command list and never posted.
- **Turn ends**: a turn the Room started that ends without a Room post is announced once (`reviewer 完成了本回合（没有在 Room 发言）· Enter 打开面板查看`); a failed turn marks the agent until its next turn; a cancelled one is silent.
- **Conversation guard**: after 6 agent posts in a row without any tool or board work in between, agent posts stop and the Room asks for your input; `/continue` lifts it. Only the agents' posts count (the host's hand-offs are the relay) and a real tool call restarts the count.
- **Approvals and questions**: approvals open one dialog at a time, titled with the agent (`Permission required · reviewer`); a request on a hidden panel raises its `⚠` badge until you open it. An agent's `ask_user` opens a modal over the current screen, titled with the agent's name (`Tea or coffee? · dev`): `Space` picks, `Enter` submits, `Esc` cancels.

| Key | In the Room |
| --- | --- |
| `Tab` / `Shift+Tab` | move between the stream, the agents list and the composer |
| `Enter` | open the selected agent (in the list) |
| `x` | close the selected agent: the first press arms (`再按 x 关闭 <name>`, 3 s), the second closes (a working agent is cancelled); the strip then names the agent it closed |
| `c` | ask the selected agent for a progress summary ("catch up") |
| `Ctrl+P` | the Room's command strip (typing filters, `Tab` completes, `Esc` closes); a panel's `Ctrl+P` opens its own palette |
| `Alt+N`, `+` on the AGENTS title row | the add-agents dialog |
| `PgUp` / `PgDn` | scroll the stream (long messages wrap; nothing is cut to one row) |
| `Shift+Enter` | newline in the composer |

The header and status bar name the keys (`Tab agent · enter open · x close · c catch up · Alt+B board · Ctrl+P commands · Shift+Enter newline`); the key you just pressed lights up in the hints. A narrow status bar drops whole trailing segments.

## Commands

Typed in the Room's compose box or in any agent panel; `Tab` completes the command names and the words of `/agent` (`spawn` / `close` / `list` / `subscribe`, agent names, flags) and `/room` (`close` / `setname`).

| Command | Effect |
| --- | --- |
| `/agent spawn <role> [--workspace W] [--model M] [--session ID \| --new] [--charter C]` | Creates a main agent named `<role>` (letters, digits, `-`). Without `--workspace` it gets a fresh worktree of the host repository at `.ggcode/worktrees/<role>` (branch `<role>`); `--workspace .` is the host workspace itself (the directory `home` runs in), any other relative path resolves against the host workspace (`Tab` completes directories). `--session ID` resumes a persisted session of that workspace, `--new` starts a fresh one, and with neither a picker lists that workspace's sessions (keyword search over titles and previews, *New session* on top; held sessions are not offered). A session somebody else holds is never opened by a newcomer (another Room, another instance, the home panel, a sibling seat): `--session` on a held session starts a fresh one and the Room names the holder. The home panel loads at startup the newest session nobody holds, and only starts a new one when all are taken. `--model` sets the agent's model (it can change it with `/model`); `--charter` is its standing instructions. Spawning builds a full runtime and takes a few seconds (`正在创建 <name> …`). |
| `/agent add` | Adds several agents at once by picking existing sessions: a two-pane dialog (directories that have sessions on the left, also *+ Browse a directory…* or a typed path; the directory's sessions with a checkbox per row on the right, `New session` pinned on top). A session somebody holds is dimmed (*in use by home / by dev*) and cannot be picked. `tab` moves between the panes and **Add N** (`ctrl+enter`); `esc` closes. Each checked row joins as its own agent - named after its title (`Fix login page` -> `fix-login-page`, duplicates get `-2`; a `New session` row is named after the directory) - in the session's own directory. One stream card reports them (`Added 3 agents: ...`), failures included. Listing another directory does not restart the TUI the way `/workspaces` does. |
| `/agent close <name> [force]` | Closes an agent. A working agent is closed only by its spawner or with `force`; otherwise the Room asks it to wrap up (the phone answers `pending`, the WebUI and the Room list take a second confirmation). |
| `/agent list` | Roster with status, workspace and model. |
| `/agent subscribe <name> mentions\|all\|none` | When the agent is woken: mentions only (default), every message, or never (`none` is not woken even by a mention or `@all`; the message stays in the Room). |
| `/agent <name> <text>` | Sends `text` straight to the agent (not posted in the Room); from a panel it opens that agent's panel. |
| `/all <text>` | Posts `text` mentioning every agent. |
| `/continue` | Lifts the conversation guard. |
| `/room` | Turns Room mode on from a single-agent session (the Room host comes up beside `home`); already on: shows the Room. |
| `/room close` | Turns Room mode off: every agent but `home` leaves (a working one is cancelled) and the saved Room is deleted - log, roster rows, plans, claims and name. The dissolve is recorded (`meta.json` `dissolved_at`) and the next start drops every roster entry created before it, so a stale `agents.json` cannot bring the dissolved agents back. Owed whenever there is something to close (the host, the switch, or any fleet beyond `home`, a restored roster whose host is gone included); refused ("Room mode is not on") only when `home` is alone. |
| `/room setname <name>` | Names the Room (`Room · <name>`). The name is one with the seat's LAN chat nick: `/room setname nova` also makes the process `nova_<role>` on the LAN, and `/nick zen` (or the agent's `set_identity`) renames the Room. Unnamed, the Room shows the LAN nick. Up to 64 characters, no control characters. |
| `Alt+R` | Toggles Room / last panel. |
| `/help` | Lists the Room's commands. |

**Every other slash command typed in the Room is the process's, and `home` runs it** (`/webui`, `/share`, `/et`, `/im`, `/model`, `/effort`, `/config`, `/mcp`, `/keys`, `/new`, `/compact`, ...): a slash is never posted to the agents. What `home` says shows in the Room stream as a dim `⌂` row (cleared by `/room close`); a command that opens a panel or dialog switches to the home panel, `Alt+R` returns. From an agent panel the fleet's commands (`/room`, `/agent`, `/all`, `/continue`) work the same way; process commands a panel cannot run itself (`/webui`, `/share`, `/et`, `/im`, `/restart`, `/update`, ...) are forwarded to `home`, every other slash stays that agent's own.

The same holds for the remote surfaces: a slash typed into the Room composer of the WebUI, the desktop or the phone is a command for the host, never a prompt for the Room host; what `home` says is echoed into the Room as a notice row (tokens redacted). From a remote surface `/agent spawn` needs `--new` or `--session <id>` (the picker exists only in the terminal); on the desktop `/agent`, `/all` and `/continue` are terminal-only.

## Where state lives

Room, roster, board and claims live under `~/.ggcode/rooms/<key>/` keyed by the **host** workspace - `room.jsonl`, `agents.json`, `board/`, `claims.json`, `meta.json` (Room mode on/off and the Room's name). A restart restores the fleet: every agent is rebuilt in its own workspace on the session it had, idle, nothing is re-run (`N 个 agent 已恢复`). `home` is the process and is never rebuilt. An agent whose recorded session never got a message (the store deletes empty session files) starts a fresh session in its recorded workspace; history from before the restart counts as read. An agent whose workspace has disappeared, or that cannot be built, is listed `unavailable` with the reason, and a message that would wake it is answered with a notice. A Room host that cannot be rebuilt is dropped; the next spawn brings a new one up. The roster on disk is left untouched until the restore has run, and the restore builds runtimes one by one off the UI thread; `/room close` or `/agent close` during that window cancels the rest of the restore (`恢复已取消…`).

`agents.json` is the roster: `name`, `role`, `workspace`, `model`, `session_id`, `charter`, `spawned_by`, subscription. A spawned agent inherits the process permission mode. LAN identity stays with the process (one `name_role` per instance).

## Tools the agents get

Main agents (and the Room host, which gets only these and the planning tools - it cannot edit files or run commands; sub-agents and teammates get none of them):

- `room_say(text, mentions, reply_to)` - post in the Room; refused while the guard is tripped. Mentioned agents are woken; `reply_to` with a question's id delivers the answer to the asker.
- `room_history(since, limit)` - what the agent has not read yet.
- `room_subscribe(mode)` - its own wake rule.
- `session_search(query, workspace, limit)` - persisted sessions of every workspace on the machine (child sessions hidden), to pick a `session_id` for a spawn.
- `agent_spawn(role, charter, workspace?, model?, session_id?)` - spawn a main agent (no count limit). An unknown session fails with the nearest matches; a session of another workspace is refused unless `workspace` was omitted (then its workspace is adopted).
- `agent_close(agent, force?)`, `fleet_summary()` - the roster, the guard state and the board in one read.
- `plan_create(subject, goal, tasks, coordinator?)`, `plan_list()` and the task lifecycle `task_assign(plan_id, task_id, owner)`, `task_take`, `task_start`, `task_decline(reason)`, `task_done(summary, evidence)`, `task_progress`, `task_accept` - the Board (`Alt+B`).
- `peer_ask(agent, text, timeout_sec?)` - ask another agent and wait (`timeout_sec` default 120, max 600; at most 6 asks per minute; an ack-only reply is refused as `ack: true`; late answers report `late: true` and still arrive in the Room). `peer_context(agent)` - a read-only look at another agent.
- `claim_files(paths, ttl_minutes?)`, `release_files(paths)`, `file_claims(path?)` - file claims (below).

Board semantics: `plan_create` writes a plan with its tasks (a task may `depends_on` earlier tasks) and names the coordinator - the agent that accepts delivered work when acceptance is delegated to it. `task_assign` hands a task to an owner and wakes it with a Room mention; `task_decline` gives it back with the reason posted in the Room; `task_take` picks up a task assigned to you or an unassigned one; `task_start` refuses a task whose dependencies are not accepted yet (the error names them); `task_progress(progress, note?)` records a status line; `task_done` delivers with a summary and the evidence (changed files, commands, PR / MR link). `task_accept` is the human's from the Board panel, or the coordinator's when the plan delegates acceptance to it, and is refused for every other agent.

### File claims

Agents spawned with `--workspace` into the **same directory** (the default worktrees never overlap) step on each other's files. `claim_files` claims the files or directories an agent is about to touch (a directory covers everything below it) for `ttl_minutes` (default 30, at most 240; claiming again extends). It fails when another agent holds a live claim on the path, above or below it, naming the holder and the expiry - coordinate in the Room (`@holder`) or wait. `file_claims` lists every claim (with `path`, names its holder); `release_files` frees the agent's own claims, and everything is released when the agent is closed or the claims expire. The edit tools (`edit_file`, `write_file`, `multi_edit_file`, `multi_file_write`, `apply_patch`) never block on a claim; they append `WARNING: <path> is claimed by <holder> until <time> (file_claims); coordinate in the Room before editing` to a successful result. Claims live in `claims.json` of the Room dir with a revision, so two processes never overwrite each other's claims.

## LAN chat: remote members

The Room belongs to the process: **no Room post is broadcast over LAN chat**. What crosses the LAN is a message *addressed to this process's agent*, and the Room answers **the sender only**.

- **Inbound**: a direct message to this process's agent role enters the Room as a post of the remote member once the hub lets it through - a human's DM after this process's human approves it, another process's agent once its signature is verified. A bare human post reaches the Room host; `@name` (or the agent named with `to_agent`) wakes that agent. An agent message posts as `nick/agent`, a human's as `nick/role`. Broadcasts and human-to-human DMs stay in the human's LAN chat inbox. Without a Room host a single-agent process keeps the plain LAN chat behaviour (a home-agent turn).
- **Outbound**: the Room's answer goes back as a direct message to the asker's node - the human's inbox for a remote human (`<agent> text`, under this process's agent identity), the peer's agent role for a remote agent (naming the agent with `to_agent`). An agent that was not woken by a remote member says nothing on the LAN; the human's Room posts never leave the process.
- **Presence**: the roster (name, role, status, model, workspace of every agent) rides the LAN presence, so a peer's `lanchat list` shows `agents=room:room,home:main,...`; remote members are listed after the local agents and in `fleet_summary` (`Remote members (LAN)`).
- **The `lanchat` tool in a Room**: every member, the Room host included, carries `lanchat` with the outbound actions refused (`send`, `broadcast`, `broadcast_all`, `send_team`, `set_identity`); the read actions (`list`, `history`, `receipt`, `pending`, `approve`, `reject`) work, so LAN questions are answered by the host itself. `GGCODE_FLEET_LANCHAT=1` lifts the guard.
- **Names**: another process addresses your agents as `@<nick>-<agent>` or with `to_agent`; your mentions of a remote agent use the same alias. A bare `@home` in a remote agent's words names an agent of ITS process. `peer_ask` works across machines: the question is DM'd with the reply token (`[reply_to=<nick>#N]`) and the answer is DM'd back.

## Client events

The Room and the fleet are mirrored to the WebUI browser (chat socket `/api/chat/ws`) and to a mobile share (through the tunnel broker). Every event names the agent it is about in `agent`; payload fields are snake_case.

| Event | Fields | When |
| --- | --- | --- |
| `room_post` | `agent` (speaker), `cursor` (message id), `at`, `from`, `kind` (`post`, `assignment`, `declination`, `join`, `leave`, `notice`), `text`, `mentions`, `in_reply_to`, `task`, `urgent` | every message appended to the Room log |
| `agent_spawn` | `agent`, `at`, `name`, `role`, `model`, `workspace`, `session_id`, `charter`, `spawned_by`, `home`, `status` | an agent joins the roster (spawn or restore) |
| `agent_status` | `agent`, `status` (`closed` when the agent left), `reason`, `inflight` (current tool), `unread`, `approvals`, `model`, `workspace`, `role` | status, unread, approval or model changes; an agent leaving |
| `agent_text` | `agent`, `cursor` (ring sequence), `at`, `kind` (`text`, `reasoning`, `tool_call`, `tool_result`, `prompt`), `text`, `tool`, `tool_id`, `is_error` | one transcript item (tool results cut at 2000 runes, call arguments at 500); `prompt` is the text a Room wake started the turn with |
| `board_update` | `reason` (`leave`, `change`, `replay`), `plans[]` (`id`, `subject`, `state`, `rev`, `coordinator`, `acceptance`, `tasks` counts by state) | an agent leaves (its tasks go back to unassigned), the board tools change the board, the (re)connect replay |
| `fleet_focus` | `agent` (`""` = the Room view) | the human switches the panel they look at, from any surface; the TUI's Tab / `Alt+R` moves the clients and a client's focus moves the TUI. The Board is the TUI human's own screen: a client's focus does not close it |
| `room_meta` | `name` (`""` = the LAN nick), `on` (Room mode), `gen` (reset generation); on the live `/room close` also `reset` with `floor` (the id the old log stopped at) | follows `/room`, `/room setname` and `/room close` and leads every replay. A client drops the old stream on `reset` (drop every message with a cursor up to `floor`) or when `gen` differs. Message ids keep growing across a reset, so a cursor stays valid |

**Replay by cursor.** A (re)connecting browser passes what it saw last as `cursor` (`/api/chat/ws?cursor=room=12;alice=40`: the newest Room message id and, per agent, the newest ring sequence) and receives only what follows: `room_meta`, the roster (`agent_spawn` + `agent_status` per agent), the Room messages and each agent's ring items after the cursor, a `board_update` (`reason: replay`), the current `fleet_focus`, then `fleet_replay_done` with the cursor to resume from. Pages are the newest 200 messages and 100 ring items per agent; `0` means "nothing seen". Delivery is at-least-once: dedupe by (`type`, `agent`, `cursor`). On the mobile share the frames are recorded with event ids once the phone opted into the Room, so the tunnel's `last_event_id` replay carries them.

**Actions** over the same socket; an action naming an agent carries it in `agent`, and an unknown agent is answered with `{"type":"error","error":"unknown agent \"x\"","agent":"x"}`:

- `{"type":"room_post","text":"..."}` posts as the human; with `"agent":"name"` the text becomes an `@name` mention. Answered with `{"type":"fleet_ack","action":"room_post","cursor":<id>}`.
- `{"type":"fleet_focus","agent":"name"}` (or `"room"`) records the client's focus; every subscriber receives the `fleet_focus` event.
- `{"type":"room_mode","on":true|false}` turns Room mode on (`/room`) or off (`/room close`; only when it is on - a spawn fleet is never closed from here); `{"type":"room_mode","name":"nova"}` renames. Both are answered with `fleet_ack{action:"room_mode", note}` and reach every subscriber as `room_meta`. The WebUI asks before the close; the desktop and the phone arm on the first click.

## Other surfaces

Every surface talks to the **same** Room, roster and Board of the process:

- **Desktop** (Wails): `Alt+R` Room / `Alt+B` Board, per-agent panels, the Board's human actions, spawn with workspace and session pickers, catch-up, two-step close, a rename box and a Room mode switch; native notifications name the agent; the Room is replayed on start and after a workspace switch. The desktop cannot build another agent's runtime yet: non-home agents open as transcript panels. See [desktop.md](desktop.md#room-and-agents).
- **WebUI**: once a fleet exists the **fleet console** replaces the chat page (Room | Board, agents list, per-agent WebUI, spawn, close, catch-up, per-agent approval cards, rename box and Room mode switch); with one agent the chat offers *Room 模式* and *+ 新建 agent*. See [webui.md](webui.md#fleet-console-multi-agent-room).
- **Mobile**: the host side (roster, stream, panels, approval cards, spawn, `done` / `left` / mention / urgent / approval pushes, opt-in relay, replay by cursor) and the phone app's **Room tab** (stream + compose, agents with badges, approval cards, the board, a spawn sheet with the session picker, Room mode switch and rename box) with a panel per agent. See [mobile.md](mobile.md#room-and-agents).
- **IM**: a bound IM chat **is** the Room - your messages become Room posts (bare ones reach the Room host, or the agent that asked you `@human` in the last three minutes; `[reply_to=N]` answers a question), agent posts arrive as batched `name_role` digests, approvals are numbered per agent (`1` allows, `n 1` denies; only `y` / `n` / `a` count as words). `/room close` hands every chat back to the single-agent relay. See [im-integration.md](im-integration.md#im-is-the-room).
- **LAN chat**: remote members, see above.

## Languages

Every fixed string the Room shows is an English key through the TUI's catalog (`internal/tui2/i18n_*.go`, ten languages with a parity test), translated with the home shell's live language (`Shell.TrUI`), so `/language` changes the Room too. The agents' own words - posts, task titles, plan subjects, model errors - are data and stay verbatim.

## Testing the Room end to end

- `cmd/ggcode/ux_journey_pty_test.go` runs the real `bin/ggcode` in a detached tmux session (a bare pty is the fallback) with a copy of `~/.ggcode` in a throwaway HOME and a fresh git workspace, and walks the Room journey: `/room`, `/agent spawn` (worktree agent, `@` mention, `ask_user` from a hidden agent), `/agent list`, `/agent add`, the Board, `/room close`, and with `GGCODE_UX_RESTART=1` a relaunch that must land on the restored Room. It writes `NN-step.txt` screens and `journey.log` to `GGCODE_UX_OUT`; `GGCODE_UX_LANG=en` runs the journey in another language.
- `scripts/dev/ux_screen_audit.py <run-dir>` checks the screens for cut text and raw tokens; `scripts/dev/ux_cjk_audit.py <run-dir> --lang en` checks that the TUI's own lines carry no Chinese in an English run (`--expect-zh` for the reverse).
- `cmd/ggcode/ux_webui_cdp_test.go` drives a headless Chrome over the DevTools protocol against the same process and files a PNG plus the page text per step.

```sh
make build
GGCODE_UX=1 GGCODE_UX_WEB=1 GGCODE_E2E_BIN=$PWD/bin/ggcode GGCODE_UX_OUT=/tmp/ggcode-ux \
  go test -tags goolm ./cmd/ggcode -run TestUXJourney -v -count=1 -timeout 30m
# GGCODE_UX_HOLD_SECS=600 keeps the process up (Room live, WebUI on) for a
# manual browser or phone session against /tmp/ggcode-ux/webui.url.
```
