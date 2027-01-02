# Multi-Agent Room (peer agents)

A ggcode process can host several **main agents** next to the one it was
started with. Each agent is a full instance - its own workspace, session
store, config, model and reasoning effort - and all of them share one **Room**:
a chat the human and the agents post into, with `@name` mentions that wake the
addressed agent. A task **Board** (P2) and the LAN relay (P4) build on it.

This page describes the terminal UI; the other surfaces of the same Room
(desktop, WebUI, mobile, IM) are listed under [Other surfaces](#other-surfaces).

## The Room

- With one agent nothing changes: the panel you know is the landing screen -
  unless you turn **Room mode** on with `/room`: then the Room host runs beside
  `home` (the two of them in the Room, named after your LAN nick by default)
  and the Room is the landing screen; `/room close` ends it and deletes the
  saved Room.
- From the second agent on, the **Room is the landing screen**: the discussion
  stream with a compose box on the left, the **agents list** on the right
  (status, current tool, the directory the agent runs in - its name only,
  `ggcode` or `peer-agents-spec`, `~` for the home directory, in the path
  colour; unread `①` and approval `⚠` badges; the model is not listed). The
  list always starts with the Room host (`room · host`), scrolls with the
  mouse wheel when it does not fit, and keeps a blank line between agents.
  With more than six seats the list is **collapsible**: it starts collapsed
  under `▸ AGENTS 14 · ◆ 5 working`, listing only the host, the working seats
  and the seats that need attention (failed, unavailable, or an approval
  waiting) plus a `+N more` row; a click on the title row, `Space` (with the
  list focused) or `+N more` expands it to every seat (`▾`), the same click
  or `Space` collapses it again, and the choice stays for the session.
- `Enter` (or a click) on an agent opens **its panel**: the same shell as a
  standalone instance (transcript, composer, sessions sidebar, `/model`,
  settings, approvals) with a `← Room` button in the status bar - `Esc`
  twice does the same (the agent keeps working; nothing is cancelled); the
  sidebar's **Usage** row and `/usage` describe the provider that agent's
  session runs on (its own `/model` choice, not the process default), and
  `/cost`, `/stats` report that agent's session. The panel's other commands
  drive that agent's own runtime too: `/tasks` and `/continue-task` its task
  board, `/cron` its scheduler, `/mcp` and `/plugins` the managers its model
  uses, `/tag`, `/pin`, `/branches`, `/branch`, `/rewind` and `/delete` its
  own sessions (a branch or a deleted active session moves the Room roster
  and the agent's IM chat along), `/commit`, `/review`, `/init`, `/reflect`
  and `/bug` its workspace and session, `.ggcode/commands/*.md` its own
  custom commands, `/tmux` the shared terminal, and `/im` the process's adapters (mute, bind, unbind).
  The commands that act on the whole process (`/share`, `/et`, `/webui`,
  `/update`, `/model` on the home config; a typed `/restart` is forwarded to
  `home`) still run on the home shell. The **restart itself** is not a home
  privilege: every agent has the `restart` tool (see *Tools the agents get*).
  `Alt+R`
  switches between the Room and the last panel. The **home** agent (the one
  the process was started with) is in the list too - `Enter` on `home` is the
  panel you had before the Room. Hidden panels keep running their turns; the
  fleet summary lives in every panel's **right sidebar** as a **Room block**
  above the SubAgents section - the status bar keeps only the back button and
  the context meter (`◆ 2 working · ① 3 unread · Alt+R Room` used to crowd the
  meter out): a `Room · ◆ N working` header and one row per working seat
  (`▸ name · current tool`, at most five, `+N more working` expands) - a click
  on a seat's row opens that seat's panel; an `Unread N` row opens the Room
  with the first seat that has unseen output selected; an `Approvals N` row
  opens the seat that waits for an approval; and the seat's own notices follow
  as one line each - `Subagents N running` (opens the subagents panel) and
  `Cron N due` for cron results waiting in the inbox (opens the cron panel).
  The shortcuts of a
  hidden panel (`Shift+Tab`, `Ctrl+C`, …) never act on the screen you are
  looking at; `Alt+R` and `Alt+B` work everywhere. **Two `Ctrl+C` leave the
  TUI from the Room** as from the home screen: the first shows *Press Esc or
  Ctrl+C again to quit*, the second within the window quits - even while the
  Room host is busy with a wake (a hidden panel's turn never turns the chord
  into a cancel). `Ctrl+C` with a dialog open (the add-agents picker, the
  command strip) closes that dialog first.
- A seat's session switching follows the session it enters, exactly as the
  home panel's does: a sidebar switch, `/new`, a deleted active session and
  `/branch` restore the entered session's task board (so `/tasks` and the
  `task_*` tools act on it), show its resume-reconciliation note, move the
  seat's persistent-teams namespace to it (`team_create` / `team_restore`
  persist there) and rebuild the agents panel; the startup note of a resumed
  session is shown too. None of this touches the home panel's process state:
  the process IM / LAN chat bindings and the persistent-teams prompt section
  of the home panel stay on the home session, and only the home panel
  maintains the WebUI port file (`peer_seat_lifecycle.go`).
- When the second agent joins, the Room becomes the landing screen - unless
  you are typing in a panel or a dialog is open there: then you stay and a
  notice says `Room 就绪 · Alt+R 查看`.
- **Keyboard**: the Room's composer holds the keys. `Ctrl+P` opens the
  command strip (every Room command, typing filters, `Tab` completes,
  `Esc` closes) - the panels' `Ctrl+P` opens their command palette. A hidden
  panel never takes the keyboard, not even when its turn finishes; and when a
  dialog closing or a terminal resize leaves nothing focused, the shown
  screen's composer gets the keys back within half a second. A client's focus
  (the browser's panel click) moves the TUI to that panel too - never off the
  Board you opened, nor off a panel with a draft or a dialog.
- **Badges**: `① N` on an agent is output you have not seen - one count per item (a streamed reply is one item, however many chunks it arrives in; each tool call, result and reasoning block is one) while its panel was not the one open; opening the panel or the agent's own Room post clears it. `⚠ N` is open approvals. A working row shows `thinking…` until its first tool call, then the tool name and a running clock (`m:ss`); a failed or unavailable row shows the reason. `PgUp` / `PgDn` scroll the stream.
- **A seat is working while its children run**: a seat whose own turn is idle but whose sub-agents, teammates (swarm) or named agents are active shows as working - the row's tool line names what runs (`subagent ×2`, `teammate reviewer`), the clock starts with the first child, and `fleet_summary` and the LAN roster (`agents=… [working]`, the process `busy`) say the same. A mention to that seat still starts a normal turn of its own: only a running main turn is steered.
- **The stream follows its newest row**: `Enter` in the composer returns the
  stream to the bottom at once - the message you send is in view when the Room
  echoes it, and `Enter` on an empty line just jumps down. Scroll up (wheel,
  `PgUp`) and a `↓ Back to bottom` pill floats over the stream's bottom-right
  corner (never over the composer): click it to return, and rows that arrive
  while you read up there stay below the fold until you do.
- **Seat messages render as Markdown**: what an agent (or the Room host) posts
  goes through the same renderer as its panel's transcript - headings, lists,
  code blocks, tables, quotes and rules as blocks; inline bold / italic / code /
  links; a click on a link copies the URL and the strip above the composer says
  so. The speaker label stays, an `@human` mention keeps its warning colour,
  and the body re-wraps with the stream's width. Your own posts, system rows,
  task rows and LAN-relayed rows stay plain text (their line breaks as typed).
- **Workspace column**: `.` is the host workspace (the directory ggcode was started in - `home` and the Room host), `./.ggcode/worktrees/<name>` a worktree of it, anything else the full path.
- **Approvals** open one dialog at a time and name the agent in the title
  (`Permission required · reviewer`). A request on a hidden panel only raises
  its `⚠` badge (and the summary); open the panel and it comes up.
- **Questions** (`ask_user`) from an agent open right where you are: the
  dialog is a modal over the current screen (the Room included), titled with
  the agent's name - `Tea or coffee? · dev` - and counts on the `⚠` badge
  while it waits. Pick with `Space`, submit with `Enter`, `Esc` cancels; the
  keyboard stays on the dialog until then and returns to the composer after.
- Posting a message **without an @mention** reaches the **Room host** - a small
  agent (`room`) that answers fleet questions, hands work to the right agent by
  @mention, spawns agents when none fits and creates plans. With exactly one
  agent, bare messages go straight to it (today's chat); if the host cannot
  run, the home agent gets the message.
- Posting `@name text` wakes that agent with the message. Names match without
  regard to case (`@Dev` wakes `dev`). Typing `@` shows the matching names
  above the composer: `↑`/`↓` choose, `Tab` / `Shift+Tab` cycle, `Enter`
  completes (it does not send), `Esc` closes the list. An @ to a **busy** agent
  is inserted at its next LLM round (like typing in its panel) - a running tool
  call is never interrupted; only you can cancel it.
- **Images** attach to the post you are about to send: pasting an image in the
  Room composer (`Ctrl+V`, the home panel's gesture) saves it under the
  Room's data dir (`<room dir>/attachments/<timestamp>-<name>`) and the post
  carries it by path (`images` on the Room message, next to `text`; the strip
  says `1 image(s) attached · Enter sends · Backspace removes`, and
  `Backspace` on an empty composer drops the newest one). At most **4 images
  per post, 10 MB each, images only** - more, or a non-image, is left out
  with a line in the strip. Every seat the post wakes - the agents it
  mentions, the Room host for a bare post, every `all` subscriber - reads
  the images as image input on that turn (the same image blocks a pasted
  image gets in a panel, with their paths as a hint for a model without
  vision); everyone else sees one `[image]` marker per attachment in the
  stream, in digests and in `room_history`. `room_say` and cards are
  unchanged: agents post text. A photo sent over IM attaches the same way
  (see *Other surfaces*).
- **Turn ends**: a turn the Room started that ends without a Room post is
  announced once (`reviewer 完成了本回合（未在 Room 发言，Enter 打开面板查看）`);
  seats that end within a short window of each other share one summary row
  (`5 个代理完成了本回合（未在 Room 发言，Enter 选中代理可打开其面板）`), so an
  `@all` does not fill the Room with "finished" rows. The **home agent** and
  the **Room host** never get that row - your own conversation is in the
  panel you are in, and the host finishing quietly is not news - and home's
  turn digest and finished stamp stay in its panel, out of the Room stream.
  A failed turn marks the agent `failed: <reason>` until its next turn; a
  canceled one is silent. When the **Room host** dispatched that turn (its
  hand-off, its `peer_ask`, a task assignment - a steer by someone else
  mid-turn does not change that), the host is woken with the seat's last
  words (or its last tool call) and relays the outcome to you and to IM; a
  seat you addressed directly gets the row only - you are in that loop. A
  reply to a message renders with `↳` in front of it.
- An unknown `/command` is refused with the list of the Room's commands; it is
  never posted to the agents.
- `x` on an agent in the list closes it in two steps: the first `x` arms
  (`再按 x 关闭 <name>`, 3 s), the second closes. A working agent is cancelled
  by that second press. Because the block leaves the list, the strip then says
  **which agent it closed** (`已关闭 <name>`, 3 s).
- **Conversation guard (off by default)**: agents are never silenced for
  talking - a Room of cooperating agents posts as much as the work needs
  (owner decision 2027-01-01; the guard used to stop agent posts after 6 in a
  row). Start with `GGCODE_TALK_GUARD=<n>` to turn it back on: then n
  consecutive agent posts without anyone doing any tool or board work in
  between stop agent posts, the Room shows `guard ▮▮▮▮▯▯ 4/n` and asks for
  your input - a row in the Room log (so IM, the WebUI and the phone see it
  too), not only the terminal strip - and `/continue` lifts it and re-wakes
  the agents whose posts were refused, so the stalled conversation resumes
  (your own message lifts it too, and is the input). Only the agents' posts
  count: the Room host's hand-offs and presentations are the relay, and a
  real tool call restarts the count - so working conversations are never
  stopped.
- `c` on an agent in the list asks it for a progress summary ("catch up").
- **Key hints**: the header and status bar name the keys (`Tab agent · enter
  open · x close · c catch up · Alt+B board · Ctrl+P commands · Shift+Enter
  newline`) with every key in the accent colour and the words muted; a narrow
  status bar drops whole trailing segments. The key you just pressed lights up
  in every hint for a moment (bold on the hover background), so the hint shows
  which action a key took even when the effect is elsewhere. Keyboard and
  mouse highlight the list the same way: `Tab` into the list (the AGENTS title
  turns accent) selects the first block at once, and a selected block has the
  hover background plus the accent bar and a bold name.

### Cards to the human

A seat that needs something from **you** - an answer, a decision, a sign-off -
posts it as a **card** with `room_say`'s `card` object instead of a wall of
text. Cards are for decisions and questions that genuinely block the seat; a
status report, or a "waiting for your go" the seat can judge itself, goes as
plain text (the `report` / `done` kinds exist for a card you should see in the
inbox, not for every step). The Room pins every card that waits for you in an
inbox between the stream and the composer, titled `待你回复 (N)` / *Awaiting
your reply (N)*; it takes no space while nothing waits.

```json
{"text": "@human which branch do we ship?",
 "card": {"kind": "question", "title": "Which branch?",
          "body": "**main** is green; dev has the fix.",
          "asks": [{"q": "Branch?", "options": ["main", "dev"], "default": "main"}],
          "ref": "PR 42", "deadline": "Fri"}}
```

- `kind` is one of `question` `decision` `report` `blocked` `done` (shown as
  `?` `!` `=` `x` `v`; the default is `question`). `title` is the one line
  you read first (required, up to 120 characters); `body` is markdown detail
  (up to 4000); `ref` a PR / file / link (up to 200); `deadline` free text
  (up to 40) - a machine-readable form (`17:00`, `01-05`, `2027-01-05`,
  `2027-01-05T17:00:00+08:00`, `in 2h` / `90m`) expires the card when it
  passes, any other wording (`Fri`) is for you to read and never expires.
- `asks` (up to 8) each carry `q`, up to 6 `options` (80 characters each) and
  `default`, one of the options, that a plain `Enter` sends. The tool refuses
  the post - nothing is posted - when a bound is broken, when an ask has no
  `q`, or when its `default` is not one of its options. A card is only
  accepted on a post that mentions `@human`: a card is addressed to you by
  name.
- **The inbox** lists one line per pending card - sender, kind marker, title,
  deadline - oldest first, and shows the selected card's body as markdown
  with its asks as numbered options (the default marked `*`). **Answer** with
  `Enter` on the card (the highlighted option, else the default) or by
  **clicking an option**: the composer reads `@<sender> <option>` for you to
  edit and send, and the post is threaded under the card's row (the seat sees
  what you answer). A card with no options prefills `@<sender> ` for a free
  reply. That card leaves the inbox; the others stay.
- **Only you answer it - but it also closes on its own.** `d` or the
  **Dismiss all** button (`忽略全部`) removes every pending card; the button
  is always there - on its own line under the title when the two do not fit
  side by side - and on a short terminal the inbox is cut (the asks end on
  `...`) rather than covering the composer. The inbox
  trims a card when your own later post answers it - a reply threaded to it
  (`in_reply_to`) or a post that mentions its sender - whichever surface you
  typed it on (TUI, WebUI, phone, IM). Three more ways end a card (owner ask
  2027-01-02 - before them the inbox only grew):
  - **The seat closes it** once you answered, with `room_say`'s `close_card`
    (the id of its card post, the result `id` of the call that posted it):
    nothing is posted, the card leaves every inbox, and only the card's
    author may (`{"close_card": 42}`).
  - **A chat reply archives it:** your plain Room message after the card -
    typed in the stream, not through the inbox - followed by the seat's next
    post after it (a threaded reply, or a new card) counts as its
    confirmation. Your words alone keep the card; another seat's post is not
    the confirmation.
  - **The deadline passes:** a machine-readable `deadline` drops the card at
    the Room's next refresh.
- **Keys.** The composer keeps the keys. `Alt+Q` turns the inbox mode on:
  `↑`/`↓` (or `j`/`k`) move between cards, `←`/`→` cycle the chosen option,
  `Enter` answers, `c` closes the selected card, `d` dismisses all, `Esc` or
  `Alt+Q` return to the composer, and any other character is simply typed
  (the mode ends). `c` is your side only: the card leaves your inbox, nothing
  is posted and the seat is not told - the author's `close_card` is the one
  close the Room records (whether your close should reach the Room log, so
  IM and the phone see it too, is an open design question). A click needs no
  chord: an option answers, a card line shows its detail. (`Alt+Q` is a free
  chord; the panels' `Alt+↑`/`Alt+↓` are session cycling.)
- A **LAN** member sees a card as one text line after the post
  (`[card] Which branch? - main is green - asks: Branch? [main | dev] - due
  Fri - PR 42`); the structured card stays in the Room log and rides the
  `room_post` event to the clients (the WebUI and the phone receive the
  field; their card views are not built yet, they show the post's text). An
  older ggcode ignores the field.

### Seat ids

Every agent of the Room (a **seat**) is known - to you and to the models - by
its **LAN identity**: the `nick_role` agent nick its messages go out as and
its roster row announces, e.g. `DapperPanda_developer_agent` (a seat that
never ran `set_identity` carries the default derived from its name and role,
`init-4_main_agent`). That id is what every surface **shows** - the Room
stream's speaker labels, the AGENTS list, the join / left / failed / finished
rows, `fleet_summary`, the Board's owners and coordinators, `peer_ask` and
`peer_context` results, `agent_spawn`'s result, the IM lines of the human's
inbox, the NACK's roster, the WebUI's agents list, Room rows, agent panel,
Board and approval cards - and what every surface **accepts** to address a
seat: `@<id>` in a Room post, `/agent <id> …`, `peer_ask`, `peer_context`,
`agent_close`, `task_assign`'s `owner`, `plan_create`'s `coordinator`, the
Board view's reassign, the WebUI and phone actions, a LAN DM's `to_agent`.
The roster name (`init-4`) stays what the fleet keys on internally - the roster
file, the Board's owner fields, the hub's identity map - and is never shown;
it still addresses the seat (what every earlier surface and memory sends),
and so do the bare `nick_role` composite (`DapperPanda_developer`) and the
LAN nick, case-insensitively. `set_identity` (or the seat's `/nick`) renames
the displayed id everywhere at once: the summary, the Room labels and the
AGENTS list follow, a mention of the **new** id wakes the seat and the old
one no longer does. A seat spawned or restored from a session that persisted
an identity is known by it before its first roster publish, so the first
frame already shows the right id. Rows persisted by an earlier build under a
roster name render through the id at display time. An identity the seat set
is kept by the seat - its roster name and workspace - so a restart keeps it
whatever session the seat resumes under (a session switch, or the fresh session
a held one forces); only a seat that never set one carries the default.

## Commands

Typed in the Room's compose box or in any agent panel. **`Tab` completes** the command names and, for `/agent` and `/room`, their words too - in a panel's slash bar and in the Room's strip alike: `/agent ` offers `spawn` / `close` / `list` / `subscribe` and the agent names, `/agent spawn -` the flags, `/agent close ` the closable agents, `/room ` `close` / `setname` (arrows choose, `Tab` applies, `Esc` closes the list).

| Command | Effect |
| --- | --- |
| `/agent spawn <role> [--workspace W] [--model M] [--session ID] [--charter C]` | creates a main agent named `<role>` (letters, digits, `-`). Without `--workspace` it gets a **fresh worktree** of the host repository at `.ggcode/worktrees/<role>` (branch `<role>`). **`--workspace .` puts it in the host workspace itself - the same directory as `home`**; `--workspace ../other` takes any relative path (resolved against the host workspace); **`Tab` completes directories** after `--workspace` (`./`, `../`, `/` or `~` - first match, then cycling through the candidates shown above the composer). `--session ID` resumes a persisted session of that workspace; `--new` starts a fresh one. A session somebody else holds is never opened by a newcomer - not by another Room, another instance, the home panel or a sibling seat (two writers on one transcript are never wanted): `--session` at a held session starts a **fresh** session instead, the `ggcode --resume` discipline, and the Room says why (`hijack 要加载的会话 a1b2c3d4 正被另一个实例使用（PID 80314），已改为新会话 e5f6…`). With neither, a **picker lists that workspace's sessions** (keyword search over titles and previews; *New session* on top) - held sessions are not offered at all - and the spawn runs with your pick. The home panel's own session is locked the way it always was: at startup it loads the newest session of the workspace that nobody holds, and only when every one is taken does it start a new session, naming the holders (`root.go`, unchanged by Room mode). `--model` sets the agent's model (it can change it later with its own `/model`). `--charter` is the agent's standing instructions. |
| `/agent add` | **adds several agents at once by picking old sessions** - also `Alt+N` on the Room (`Alt+A` stays the agents panel), the `+` at the right end of the AGENTS title row (a click target), and *Add agents* in the `Ctrl+P` palette. A two-pane dialog overlays the Room: the left pane lists the directories that have sessions (the `/workspaces` list: name, session count, the current one marked *here*, most recently used first) and a last row *+ Browse a directory…* that walks the directories from here (`../` goes up; `.ggcode/worktrees` is listed so the worktrees are reachable) - or **type a path** in the search box (`/…`, `~/…`, `./…`) and press `enter` to land on it; the right pane lists the highlighted directory's sessions the sidebar's way (pinned first, newest first, keyword search) with a checkbox per row - **and `New session` pinned on top of every directory** (checked = an agent that starts a fresh session there, named after the directory: `ws`, `dev`, a duplicate `-2`), so a directory ggcode has never run in can still get an agent. **Clicking a row checks or unchecks it** (`enter` too); a session somebody holds is dimmed and says *in use by home / by dev* - it cannot be picked (the lock discipline: never two writers). `tab` moves between the panes and the **Add N** button (or `ctrl+enter`); `esc` closes. Every checked row joins as its own agent: named after its title (`Fix login page` -> `fix-login-page`, a duplicate name gets `-2`), **running in the session's own directory**, loading that session - what `/agent spawn <name> --workspace <dir> --session <id>` would do, once per row, one after another; a checked `New session` row is the `--new` form in that directory. The stream gets **one card** (`Added 3 agents: fix-login-page pr-review docs`), failures on the same card; no *Creating x* or *x joined* rows. Listing another directory is only a read - the TUI is not restarted the way `/workspaces` restarts it. |
| `/agent close <name> [force]` | closes an agent. A working agent is only closed by its spawner or with `force`; otherwise the Room asks it to wrap up (the same rule on every surface: the phone answers `pending`, the WebUI and the Room list take a second confirmation). |
| `/agent list` | roster with status, workspace and model. |
| `/agent subscribe <name> mentions\|all\|none` | changes when the agent is woken: mentions only (default), every message, or never - `none` is never woken, not even by a mention or `@all` (the message stays in the Room; a post that directly mentions a `none` subscriber adds one system row telling the sender the member is not woken and will read it with `room_history`). |
| `/agent <name> <text>` | sends `text` straight to the agent (not posted in the Room). |
| `/all <text>` | posts `text` mentioning every agent. |
| `/continue` | lifts the conversation guard. |
| `/room` | turns **Room mode** on from a single-agent session: the Room host comes up beside `home`, so the two of them are in the Room and the Room is the landing screen (`Alt+R` still toggles). Already in Room mode: nothing is rebuilt, the Room is shown (typed from a panel it is a jump). |
| `/room close` | turns Room mode off: every agent but `home` leaves (a working one is cancelled) and the saved Room is deleted - the log, the roster rows, the board's plans, the claims and the Room's name. The dissolve is recorded (`meta.json` `dissolved_at`): the next start drops every roster entry created before it, so a stale `agents.json` (an older build's restore that ran on past the close, or another process writing the same file) never brings the dissolved agents back; the next start is a plain single-agent session. The close is owed whenever there is something to close - the host, the switch, or any fleet beyond `home` (a restored roster whose host is gone included); it is refused ("Room mode is not on") only when `home` is alone. |
| `/room setname <name>` | names the Room (shown in the Room header: `Room · <name>`). The name is **one with the seat's LAN chat nick**: `/room setname nova` also makes the process `nova_<role>` on the LAN, and `/nick zen` (or the agent's `set_identity`) renames the Room `zen`. Unnamed, the Room shows the LAN nick. Up to 64 characters, no control characters. |
| `Alt+R` | toggles Room / last panel. |
| `/help` (Room) | lists the Room's own commands and the rule below. |

**Every other slash command typed in the Room is the process's, and `home`
runs it** - `/webui`, `/share`, `/et`, `/im`, `/model`, `/effort`, `/config`,
`/mcp`, `/keys`, `/new`, `/compact`... exactly as if it were typed in the
home panel's composer (the WebUI, IM, mobile and etunnel integrations belong
to the process, not to an agent). A slash is never posted to the Room. What
the command makes `home` say shows in the Room stream at once as a dim row
starting with `⌂` (the WebUI / share / tunnel URL, `Switched model to`,
`Unknown command /x`, and the error rows too); a command that opens a panel
or dialog (`/model`, `/config`, `/keys`...) switches to the home panel so you
see it, `Alt+R` returns. The `⌂` rows are local to this TUI, show only what
`home` says while its panel is not on screen, and are cleared by `/room close`.

From an agent panel the fleet's commands (`/room`, `/agent`, `/all`,
`/continue`) work the same way and show the Room where their answer lands -
except `/agent <name>`, which opens that agent's panel and stays on it, and
`/agent spawn`, whose session picker overlays the screen. The process commands
an agent panel cannot run itself (`/webui`, `/share`, `/et`, `/im`,
`/restart`, `/update`...) are forwarded to `home` instead of being refused as
*not available in this session*; every other slash stays that agent's own
(`/help` there is the shell's help). `/im` is not forwarded: the IM panel
opened from a seat's panel is **that seat's own** - it configures the seat's
adapters, a binding lands in the seat's workspace and routes the chat to the
seat's session (the same panel home gets, over the seat's own config); typed
in the Room, `/im` opens on the **Room host**. The panel's right sidebar is the
seat's own as well: its **Usage** block and the token stats under it (input /
output / cached input / cache ratio) describe the seat's provider selection and
session counters, never home's. In Room mode home is just the
agent the process was started with, so no IM binding belongs to "the
process". Room notices - a refused command, a mode
switch, a join - render the moment they are appended.

**Seat parity for the rest of the panel's commands.** The config commands a
seat shares with home run over its own backend and config file: `/forecast`
and `/impersonate` describe the seat's session, `/lang <code>` re-translates
the panel and persists the code, `/style` and `/notify` persist as on home
(and the `/notify` bell now rings for the seat's own turns and arms the delayed
*input needed* bell for its approvals and questions), and `/connect` edits the
same config file over the seat's own agent (a key or URL change applies to its
next turn; it never changes the process's LAN model). The process pages join
`/restart` in the forwarded group: `/profiles`, `/workspaces` (`/ws`) restart
the process through home's pickers, `/stream` mirrors home's transcript, and
`/pc` drives the process's one PrivateClaw adapter - typed in a seat they open
on `home`, the line carried verbatim. The Room host (`room · host`) routes and
never edits: `/commit`, `/init`, `/review` and `/reflect` say they are not
available there instead of starting a turn that cannot act.

**The same holds for the remote surfaces.** A slash typed in the Room composer
of the WebUI, the desktop or the phone is a command for the host, never a
prompt for the Room host LLM: the fleet's commands run on the fleet, every
other one on `home`, and what `home` says is echoed into the Room as a notice
row (tokens redacted), so the browser, the phone and the TUI all read the
answer; a command that fails answers with an error in that surface. From a
remote surface `/agent spawn` needs `--new` or `--session <id>` (the session
picker exists only in the terminal); on the desktop `/agent`, `/all` and
`/continue` are terminal-only, and a command such as `/model` opens the home
chat where its dialog appears. A phone's spawn brings up the Room host like a
spawn from the terminal or the browser does.

The Room stream wraps a long message over several lines (`/agent list`, the
`/help` rows, a long reply): every line is readable, nothing is cut to one
row.

Spawning builds a full runtime (config, provider, MCP servers, session) and
takes a few seconds; the Room shows `正在创建 <name> …` meanwhile.

## Where state lives

Room, roster, board and claims live in the global ggcode home keyed by the
**host** workspace - `~/.ggcode/rooms/<key>/room.jsonl`, `agents.json`, `board/`,
`claims.json`, `meta.json` (Room mode on/off and the Room's name) - so a
restart of the process restores the fleet: every agent is
rebuilt in its own workspace on the session it had, idle, and nothing is
re-run (`N 个 agent 已恢复` in the stream). The home agent is never rebuilt -
it is the process. An agent whose recorded session never got a message (the
store deletes such empty files as litter) starts a fresh session in its
recorded workspace instead of staying unavailable. History from before the
restart counts as read: the first message after a restart wakes the agent with
that message, not with a digest of the old session. An agent whose workspace
has disappeared (or that cannot be built) is listed as `unavailable` with the
reason on its row; a message that would wake it is answered with a notice
instead of vanishing. A Room host that cannot be
rebuilt is dropped and the next spawn brings a new one up. The roster on disk
is left untouched until the restore has run, so starting the process never
erases the Room it is about to bring back. The restore builds the runtimes one
by one, off the UI thread (seconds each); a live removal in that window -
`/room close`, `/agent close` - cancels the rest of the restore and releases
the runtime that was still building (`恢复已取消…` in the stream), so nothing
the human just deleted comes back after a new `/room`.

## Tools the agents get

Main agents (and the Room host) can use:

- `room_say(text, mentions, reply_to, card, close_card)` - post in the Room
  (refused while the guard is tripped); `card` posts a card to the human,
  `close_card` closes the agent's own card (see [Cards to the human](#cards-to-the-human)).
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
- `restart(reason, debug?)` - exec a fresh process on the current session once
  the requesting agent's own turn goes idle (hard cap 5 min; the #5553 smoke
  gate and the #5753 arm record apply). The restart belongs to the process,
  not to `home` - in Room mode home is just the agent the process was
  started with - so **every** agent can request it, and an agent's IM `/restart`
  arms the same exec. The Room gets a notice naming the requester and the
  reason before the exec; other agents' in-flight turns may be interrupted,
  every session resumes. Sub-agents and teammates never get it.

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
  so the coordinator sees why. Every Room row a Board tool posts - the
  assignment rows of `plan_create` and `task_assign`, the decline row, the
  delivery row - is rendered in the host's language through the Room's
  catalogs (`@<owner> task <title> assigned (plan <subject>)`,
  `task <title> declined (plan <subject>): <reason>`), never hardcoded.
  `task_take` picks up a task assigned to you
  (or an unassigned one).
- `task_start` refuses a task whose dependencies are not accepted yet (the
  error names them); `task_progress(progress, note?)` records a status line
  on a task you own - the tool is named `task_progress` because the session's
  own task board already has `task_update`.
- `task_done` delivers the task with a summary and the evidence (changed
  files, commands, PR / MR link) and posts a Room row as the owner that
  mentions the plan's coordinator - `@room task t-1 delivered (plan ship
  login, acceptance human): form shipped` - so the coordinator is woken:
  it presents the delivery to you when acceptance is yours, or accepts it
  when the plan delegates acceptance to it. The Board's `r reopen <note>`
  posts the note as you, naming the owner: it is woken with it. `task_accept`
  is human-only from the Board panel, or the coordinator's when the plan
  delegates acceptance to it, and is refused for every other agent.
- `peer_ask` posts the question as a mention carrying a reply token and
  returns the peer's `room_say(..., reply_to)` answer: in time (`ok`), late
  (`late: true`, the reply still arrives in the Room), an ack-only reply
  (`ack: true` - ask again for substance), the peer leaving the Room before
  it answered (an error naming it, at once rather than at the timeout) or
  the conversation guard's refusal verbatim. At most 6 asks per minute.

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

### Checkpoint stacks

Each agent has its own checkpoint stack: `undo_edit` (`list`, `undo`, `revert`)
only ever sees the edits the calling agent made itself. A seat's edits are
recorded on that seat's stack, never on `home`'s, so one agent cannot undo
another's work (before, the saver was process-global and any seat's
`undo_edit` could revert a neighbour's edit). Child agents - in-process
sub-agents, skill forks, named agents, A2A task agents, ACP sub-agents and
swarm teammates without their own stack - record their edits on the parent's
stack, so the parent's `/undo` can revert a child's edit; they gain no undo
rights over it. Edits made by a child with neither its own stack nor a parent
(for example an `a2a_remote` / `delegate` child, which runs in another
process and keeps its stack there) are not recorded on this side.

## LAN chat: remote members

The Room belongs to the process and never leaves it: **no Room post is
broadcast over LAN chat** (neither the human's nor an agent's). What crosses
the LAN is what the hub already gates - a message *addressed to this
process's agent* - and the Room answers **the sender only**:

- **Inbound.** A direct message to this process's agent role enters the Room
  as a post of the remote member once the hub lets it through: a human's DM
  after this process's human approves it (the approval rule is unchanged),
  another process's agent once its signature is verified (agents do not wait
  for approval). It is routed like any post: a bare human post reaches the
  Room agent, `@name` (or the agent the sender named with `to_agent`) wakes
  that agent, and a remote **agent's** DM that named nobody wakes the **home
  agent** - the owner of the process identity an old peer still writes to -
  so a DM to the process is never left unanswered. A `to_agent` that names
  no agent of this process (a seat that left, a rename, a typo) is answered
  with a NACK: the post stays in the Room log and wakes nobody, and the
  sender's hub - never through a turn - files `not delivered: no agent
  <name> at <nick> (agents here: ...)` in the sending seat's panel and records
  the failure as the DM's delivery receipt (`lanchat receipt`); the same
  answer loops back for a seat's DM to a departed seat of this process, and a
  peer on an older build sees it as an ordinary agent DM. Another agent's message
  arrives as `<agent> text` when a Room relayed it and as plain text when a
  standalone agent sent it; both post as `nick/<agent>` (the sender's roster
  name when it announced one, `nick/agent` otherwise), a human's as
  `nick/role`. Broadcasts and human-to-human DMs never enter the Room - they
  stay in the LAN chat inbox of whoever they belong to (below), as before the
  fleet. Without a Room host a single-agent process keeps today's LAN chat
  behaviour (a home-agent turn).
- **Outbound.** The Room's words go back to the remote member that asked, as
  a direct message to its node: to the human's inbox for a remote human
  (`<agent> text`, sent under this process's agent identity), to the peer's
  **agent role** for a remote agent - naming the agent with `to_agent` (the
  seat that asked, or its process's agent when it has no roster) - so the
  answer reaches the agent that wrote, never its process's human inbox. An
  agent that was not woken by a remote member says nothing on the LAN; the
  human's Room posts never leave the process.
- **A reply goes back to whoever asked.** In Room mode the home agent is an
  ordinary seat, and the LAN chat inbox is per seat (owner ruling 2027-01-01).
  A seat's DM - its `lanchat send`, or the `#` chat typed at its own panel -
  goes out under the seat's LAN identity, so the peer sees which agent asked.
  What comes back for it lands on that seat's panel, never on home's human
  inbox: the peer's reply starts a turn on the seat's agent (`[LAN Chat from
  <nick>]: ...`, the wording an approved peer message has) and the delivery /
  approval / completion receipts of its message show in the seat's LAN chat
  events. The peer's `#` reply prefills the seat's nick, and the mention
  picker offers a Room's seats under their process (`worker_main_agent ·
  worker · alice`), so a human on a current build answers a seat the way they
  answer a person: the reply names the seat (`to_agent`) and needs no
  approval, like any answer to a question. A reply that names nobody still
  reaches the seat that last wrote to that peer (for an hour after the seat's
  DM); a DM the process identity sends - home's `#`, the home agent's send -
  makes the peer's next un-addressed answer home's again. A peer on an older
  build cannot `#`-address a seat's nick (it reports an unknown user); typing
  the process nick there still reaches the seat by that last-writer rule.
- **Addressing a seat from another process.** A DM that names one of this
  instance's seats - `to=<seat name>` or `to_agent=<seat>` from a remote
  agent's `lanchat send`, a cross-process `peer_ask`, a `#` reply on a current
  build - reaches that seat: through the Room when the hub's approval path
  takes it (the agent role, as above), otherwise as the seat's own turn - never
  a home turn, never the human inbox. The process-wide human inbox in home
  is for human-to-human DMs, broadcasts and messages that name no seat.
  Between two Rooms the round trip is seat-to-seat: our seat asks under its
  nick, the remote seat's answer is addressed back by name, approved here if
  the config asks, and it is our seat's turn while its receipts show on its
  panel.
- **Seat identities.** Every agent of the Room has its own LAN identity - its
  name, the one a session had as a standalone instance (`creator_dev_agent`):
  the process publishes it in its roster and answers **under it**, so the peer
  that wrote to `creator_dev_agent` sees `creator_dev_agent` answer, and old
  sessions' memories of a standalone instance keep finding it after it joined
  a Room. An identity the seat set (`set_identity`, `/nick`) is stored by the
  seat - its roster name and workspace, under the lanchat base dir
  (`seat-identities/`) - and the seat's session directory receives it too (the
  files a standalone instance of that session reads), so a restart keeps it
  whatever session the seat resumes under: a session switch, or the fresh
  session a held one forces. An identity set before that store existed is read
  from the session directory (and moved into the store); the identity the home
  panel's switch merely carried into a session it visited is never taken as a
  seat's own; a seat that never set one carries its default, which is never
  persisted. A roster publish that leaves the seat out and the next one that
  lists it again reload the persisted one rather than let the seat drift to
  its default. Every such event - a preload, a reload, a restore, a
  `set_identity`, and a session switch that stamps the process identity into a
  session directory holding none - is appended to `<lanchat dir>/identity.log`
  with the directory and whether the identity came from its files or is the
  seat's default, so a seat that comes back under a wrong name after a restart
  can be traced (`tail identity.log`); a seat without a stored identity is
  logged once, not on every roster publish. The home agent keeps the process
  identity (the `nick_role` of the
  process). A seat's DM to a seat of the **same** process loops back in the hub
  and enters the Room as its post to that agent (no HTTP); the target's answer
  is a Room reply the sender sees as a member.
- **Who is there.** The process's roster (every agent: name, role, status,
  model, workspace) rides its LAN presence, so a peer's `lanchat list` shows
  `agents=room:room,home:main,...` on its line and a sender knows which agent
  to address. Remote members are listed after the local agents in the Room's
  agents list and in `fleet_summary` (`Remote members (LAN)`); their rows are
  read-only (no panel).
- **The `lanchat` tool in a Room.** Every member carries the `lanchat` tool;
  `send` (a DM, under the member's own identity), `send_team` (to the team the
  member set - below), `set_identity` (the member's own LAN identity - below)
  and the read actions (`list`, `history`, `receipt`, `pending`, `approve`,
  `reject`) work, so a question about who is on the LAN is answered by the
  host itself (`lanchat action=list`), not routed to members. The wide arc
  stays refused for the Room host included - `broadcast` and `broadcast_all`:
  one woken home agent once reached every instance on the LAN twice. When an
  agent answered a remote member itself (a DM under its identity), the Room
  does not repeat its words to that member. `GGCODE_FLEET_LANCHAT=1` lifts the
  guard for a process whose human wants its agents on the LAN unchecked.
- **Seat identities.** Every seat sets its own LAN identity with
  `lanchat action=set_identity` - a nick, a role and a team, with the meaning
  a standalone instance's `set_identity` always had (no `_` in a part: the
  `nick_role` composite reserves it; an empty nick starts from the seat's name
  with `-` for `_`, an empty role is `developer`, an empty field keeps its
  value). The hub announces a change at once: the roster in the process's
  presence carries it (`agents=creator_dev_agent:main (alice_developer_agent
  @infra)` on a peer's `list` line), and a nick change for the seat goes to
  every online peer, so a peer renders the rename as it always did. The seat's
  messages then go out as `alice_developer_agent` - the same shape a standalone
  agent's have - and a peer resolves that nick back to the seat for the reply.
  `send_team` reaches every member of the team in every process: standalone
  instances in it, the seats of any Room's roster in it (one DM each, named
  with `to_agent` so that Room routes it), and the seats of this process in it
  (a loopback DM into the Room); the sender is never its own recipient. The
  process identity stays the home agent's (`/nick`, the process-level
  `set_identity`).
- **Names.** Address a peer's agent by its **name** (`to='creator_dev_agent'`:
  it resolves to the one process announcing that name and rides as
  `to_agent`; a name two processes announce, or one that is also a
  participant's nick, is an ambiguity error, never a coin flip), or as
  `@<nick>-<agent>` (or `to_agent` with the process nick); your `@name`
  mentions of a remote agent use the same alias. A bare `@home` inside a
  *remote agent's* words names an agent of ITS process and wakes nobody here.
- `peer_ask` works across machines: the question is DM'd to the asked member
  carrying the reply token (`[reply_to=<nick>#N]`), the answer is DM'd back
  with it and reaches the waiting ask.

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
| `agent_text` | `agent`, `cursor` (ring sequence), `at`, `kind` (`text`, `reasoning`, `tool_call`, `tool_result`, `prompt`), `text`, `tool`, `tool_id`, `is_error` | one transcript item of an agent (tool results are cut at 2000 runes, call arguments at 500); `prompt` is the text a Room wake started the turn with - the human's words, rendered as a prompt, never a badge |
| `board_update` | `reason` (`leave`, `change`, `replay`), `plans[]` (`id`, `subject`, `state`, `rev`, `coordinator`, `acceptance`, `tasks` counts by state) | an agent leaves (its tasks go back to unassigned), the board tools call `Fleet.BoardChanged()`, the (re)connect replay |
| `fleet_focus` | `agent` (`""` = the Room view) | the human switches the panel they look at, from any surface: the TUI's Tab / Alt+R moves the clients, and a client's `fleet_focus` action (the browser's panel click) moves the TUI to that panel too. The Board is the TUI human's own screen: a client's focus does not close it |
| `room_meta` | `name` (the Room's name, `""` = the default, the LAN nick), `on` (Room mode), `gen` (the reset generation); on the live `/room close` event also `reset` with `floor` (the id the old log stopped at) | the Room's name and mode: leads every replay and follows `/room`, `/room setname` and `/room close`. A client titles its Room with `name`, reads the mode from `on`, and drops the old stream on `reset` (every message with a cursor up to `floor` - the closing notice, the first message of the new log, may have arrived first) or when `gen` differs from the one it saw (the Room was closed while it was offline). Message ids keep growing across a reset, so a cursor stays valid |

**Replay by cursor.** Every `room_post` carries the Room message id and every
`agent_text` the ring sequence as its `cursor`. A (re)connecting browser passes
what it saw last as the `cursor` query parameter
(`/api/chat/ws?cursor=room=12;alice=40`) - the newest Room message id and, per
agent, the newest ring sequence - and receives only what follows: the roster
(`agent_spawn` + `agent_status` for every agent, so the client replaces its
roster) - after the Room's `room_meta` (name, mode, generation), which leads
the replay - the Room messages after the cursor, each agent's ring items after its
cursor, a `board_update` (`reason: replay`), the current `fleet_focus`, and
finally `fleet_replay_done` with the cursor to resume from next time. Pages are
the newest 200 messages and 100 ring items per agent. A cursor of `0` for an
agent means "nothing seen". Delivery is at-least-once: dedupe by
(`type`, `agent`, `cursor`). On the mobile share the same frames are recorded
with event ids once the phone opted into the Room (its first fleet action), so
the tunnel's own `last_event_id` replay carries them.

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
- `{"type":"room_mode","on":true|false}` turns Room mode on (the TUI's
  `/room`: the Room host comes up beside home; a no-op when already on) or
  off (`/room close`: the Room closes and its persisted state goes - only
  when it is on; a spawn fleet is never closed from here).
  `{"type":"room_mode","name":"nova"}` renames the Room (`/room setname`).
  Both are answered with `fleet_ack{action:"room_mode", note}` (the note says
  what was done) and reach every subscriber as `room_meta`. The WebUI asks
  before the close; the desktop and the phone arm on the first click.

## Other surfaces

Every surface talks to the **same** Room, roster and Board of the process:

- **Desktop** (Wails) - `Alt+R` Room / `Alt+B` Board: the Room stream with
  the agents list, a per-agent panel with `← Room`, the Board with the human
  actions, spawn with the workspace and session pickers, catch-up, close
  (two steps for a working agent); the title shows the Room's name with a
  rename box, and the Room mode button turns the mode on or - in two steps,
  since the Room is deleted - off (`room_meta` keeps every copy in step, and
  a closed Room clears the stream at once); native notifications name the
  agent; the Room is replayed on start and after a workspace switch, and `home` answers
  in the Room (it carries the Room tools). The desktop cannot build another
  agent's runtime yet: the Spawn button says so up front and non-home agents
  open as transcript panels. See [desktop.md](desktop.md#room-and-agents).
- **WebUI** - one URL per process: once a fleet exists the **fleet console**
  replaces the chat page (Room | Board, agents list, a per-agent WebUI with a
  back button, spawn, close, catch-up, per-agent approval cards, a status
  strip for the connection and action errors; the header shows the Room's
  name with a rename box and a Room mode switch - `/room` and a confirmed
  `/room close` from the browser, and a closed Room clears the stream at
  once); with one agent the chat is
  unchanged and offers *Room 模式* (`/room` from the single-agent chat: the
  console replaces the page once the Room host's frames arrive) and
  *+ 新建 agent*. See [webui.md](webui.md#fleet-console).
- **Mobile** - the Room on both sides: the host (roster, stream, panels,
  approval cards, spawn, `done` / `left` / mention / urgent / approval pushes,
  opt-in relay, replay by cursor) and the phone app's **Room tab** (stream +
  compose as the human, the agents with badges, approval cards, the board,
  a spawn sheet with the session picker; the title is `Room · name`, the
  app bar has the Room mode switch - off asks first, the Room is deleted -
  and the rename box) with a panel per agent (live
  transcript, Reply, close with confirmation) next to the Chat tab. See
  [mobile.md](mobile.md#room-and-agents).
- **IM** - a bound IM chat **is** the Room: your messages become Room posts
  (bare ones reach the Room host - or the agent that asked you `@human` in the
  last three minutes; `[reply_to=N]` answers a question), agent posts arrive
  as batched `name_role` digests, approvals are numbered per agent (`1`
  allows, `n 1` denies; only `y` / `n` / `a` count as words - `ok` or `好的`
  is a message). A chat that was bound to a session an agent now runs (an old
  session added to the Room) reaches that agent: a message naming nobody gets
  its `@name` added, so the chat follows its session into the Room.
  `/room close` hands every chat back to the single-agent relay (the process's
  active session) - IM is the Room only while the Room is on. A **photo** you
  send (Telegram, QQ, Discord, Feishu, Slack, WeCom - the adapters that
  already fetch inbound media) is attached to your Room post exactly like the
  composer's paste: saved under the Room's attachments dir, read by the
  seats the post wakes, `📎 2 image(s) attached to your Room post` in the
  chat (4 per message, 10 MB each; a document or an image the adapter only
  named by URL stays a `[Attached … path/url: …]` line in the text and the
  chat says it was not attached). See
  [im-integration.md](im-integration.md#im-is-the-room).
- **LAN chat** - remote members and cross-machine asks, see above.

## Languages

Every fixed string the Room shows is an English key through the TUI's catalog
(`internal/tui2/i18n_*.go`, ten languages with a parity test): the Room view's
hints, placeholder and header counts, the Board's hints and prompts, the
spawn picker, the fleet's notices (`x joined`, `x left`, `x finished its turn
without posting`, `Room mode is on`, the guard) and every `/room`, `/agent`
and `/all` reply in the host. The host translates with the home shell's live
language (`Shell.TrUI`), so `/language` changes the Room with the rest; a
fleet that runs before the shell exists uses the configured language. The
agents' own words - posts, task titles, plan subjects, model errors - are
data and stay verbatim.

`GGCODE_UX_LANG=en` (or `ja`, `de`, ...) runs the UX journey in another
language: the journey's checks read the catalog too, so the same walk
proves each language end to end.

## Notes

- A spawned agent inherits the process permission mode.
- `agents.json` is the roster: `name`, `role`, `workspace`, `model`,
  `session_id`, `charter`, `spawned_by`, subscription.
- LAN identity stays with the process (one `name_role` per ggcode instance).

## UX journeys: the real binary as a human drives it

The Room's unit tests run against fakes. The UX journeys run the real
`bin/ggcode` the way a person does, and file every screen the person saw, so
a reviewer reads the experience instead of the code:

- `cmd/ggcode/ux_journey_pty_test.go` starts the binary in a detached tmux
  session (a real terminal's view; a bare pty is the fallback) with a copy of
  the configured `~/.ggcode` in a throwaway HOME and a fresh git workspace,
  then walks a journey rune by rune with human pauses: `/room`, `/webui`, a
  terminal resize, `/agent spawn` (and a worktree agent spawned, listed,
  `@`-mentioned from the Room - its answer must come back as its own row -
  `/all` answered by every agent, dev asked to get a word from ux-worker -
  its mention wakes ux-worker, whose answer is its own row - a question
  (`ask_user`) from a hidden agent answered right on the Room, the agent's
  unread badge cleared by looking at it, closed), `/agent list`, a duplicate
  and an impossible spawn name refused in the Room's language, an agent
  spawned with a model nobody has (its row turns `● failed`, the reason in
  the stream), `--session` pointed at a held session (the newcomer starts a
  fresh one, the Room names the holder), `/agent add` - the
  two-pane dialog with two seeded old sessions checked and joined by one card
  (`add-agents-dialog`, `add-agents-joined`), `/help`, `Ctrl+P`, the Board with a task dev planned, assigned
  to itself and delivered - accepted by the human with Enter,
  the Board, the AGENTS
  list keys, a post the host answers, the spawn session picker, `/room close`,
  Ctrl+C, and with `GGCODE_UX_RESTART=1` a relaunch in the same HOME that
  must land on the restored Room. It probes keyboard focus before every
  command (a human's first keystrokes must land in the composer), checks the
  chat WebSocket the browser depends on, and writes `NN-step.txt` screens
  plus `journey.log` to `GGCODE_UX_OUT`.
- `scripts/dev/ux_screen_audit.py <run-dir>` reads every captured screen:
  each `…` grouped by area (stream / header / composer / dialog / agents
  list), raw tokens a human should never see (`[reply_to=`, `peers:`,
  escapes), and the layout invariants - the sidebar border on one column,
  no line wider than the pane - which must be zero for every screen. The
  rule (owner, 2026-12-29): the **primary** areas - stream rows, the
  header, the composer, dialog titles and text, the agents list's
  status/name line - never cut information; **auxiliary** areas (the
  workspace · model line, sidebar session meta, picker titles, tool
  previews) may cut, but never deform the layout.
- `scripts/dev/ux_cjk_audit.py <run-dir> --lang en` reads the same screens
  for Chinese on the TUI's own lines (header, `system` rows, composer,
  status, agents column) of a `GGCODE_UX_LANG=en` run - the agents' own
  words and the provider's error text are data and are left alone; zero
  hits is the i18n bar. `--expect-zh` turns it around for a zh run (an
  English key left on a Chinese screen). Found this way and fixed: the
  wake digest (`【Room】x 被叫醒…`) showed in Chinese on every English
  panel - it is a prompt the human reads in the agent's panel, so it goes
  through the catalog too. The truncation audit found and
  fixed: a worktree agent's row read `./.ggcode/worktrees/dev · default
  mo…` - the model was the part nobody could read (the path keeps its tail
  now: `…worktrees/dev · default model`); a long name was cut while the
  status word stayed (the word goes first, the glyph and the clock stay).
- `cmd/ggcode/ux_webui_cdp_test.go` is the browser half: a real headless
  Chrome driven over the DevTools protocol against the same process while
  the TUI shows the Room. It opens the `/webui` link, reads the landing
  view, types `/agent list`, a post, an unknown command and `/webui` into
  the Room composer (⌘⏎ sends on a Mac, as the hint says) and files a PNG
  and the page text per step.

```sh
make build
GGCODE_UX=1 GGCODE_UX_WEB=1 GGCODE_E2E_BIN=$PWD/bin/ggcode GGCODE_UX_OUT=/tmp/ggcode-ux \
  go test -tags goolm ./cmd/ggcode -run TestUXJourney -v -count=1 -timeout 30m
# GGCODE_UX_HOLD_SECS=600 keeps the process up (Room live, WebUI on) for a
# manual browser or phone session against /tmp/ggcode-ux/webui.url.
```

The loop that produced the current Room: run the journey, read the screens,
fix what a person would trip on, run it again. Found this way and fixed:
`/room` from a single-agent session froze the TUI (the Room host was built on
the UI thread, which then waited for itself); the composer had no keyboard
focus at startup and after `/room close` (first keystrokes went nowhere); a
hidden panel's finished turn pulled the keyboard off the Room into its own
composer (a shell focuses itself only when it is the foreground screen), and
a remote-bound seat's finished turn did the same (foreground for approvals is
not the right to the keyboard - only the screen on display takes it); a
dialog closing or a terminal resize could leave nothing focused at all, and
a closed panel's sidebar filter could keep the keys (a watchdog hands them
back to the shown screen's composer; a focus inside the shown screen stays);
`Ctrl+P` did nothing on the Room while every panel advertises its palette
(it opens the Room's command strip now);
`/agent list` and the join notices printed absolute temp paths; an agent
panel's sidebar said "WebUI unavailable / IM unavailable" while the process
was running them; the spawn picker offered the Room host's own locked
session to a newcomer; a woken worker had the autopilot goal tools on its
belt and called `complete_goal` to "finish" its reply (a seat is driven by
the Room, not by a goal loop - the tools are not registered on seats any
more); a hidden agent's question popped over the Room with no agent named
and lost the keyboard to the focus watchdog within half a second (the
dialog is titled with the agent now, the watchdog leaves any live layer
alone, the open question counts on the badge); the unread badge of a panel
the human was looking at kept growing - the focus lived in the WebUI/phone
clients' sink, so without a client nobody "looked" at anything (the focus
is the fleet's own now, and a client connecting later learns which panel is
shown); a refused `/agent spawn` printed the fleet's English error with its
package prefix (`创建失败：peers: agent "x" already exists` - now `x 已存在`,
`名字 "…" 不行：1-32 个字符…`); the Board's header said "no tasks" right
above the task the human had just accepted (it says "all closed" now); the
browser's panel click was undone by the next snapshot (one focus for every
surface now, `Fleet.OnFocusChange`).
