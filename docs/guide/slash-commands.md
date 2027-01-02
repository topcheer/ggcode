# Slash Commands

Slash commands are typed directly in the chat input within the TUI.

## Session & Conversation

| Command | Description |
|---------|-------------|
| `/help` | Show available commands |
| `/sessions` | List and resume sessions |
| `/search <query>` | Search message content across all saved sessions |
| `/resume [id prefix | title]` | Resume a specific session: an id prefix or a title substring (case-insensitive) switches straight to the one session it names; several matches open the picker pre-filtered to the text, no match says so. Bare `/resume` opens the picker. The shell knows the 200 most recent sessions of the workspace. |
| `/compact` | Compact conversation to save context. Summarizes the older part of the history with the `aux_model` when one is configured (else the main model), splitting payloads over ~12K tokens into up to 4 equal blocks summarized in parallel over the streaming transport; the debug log (`[ctx] Summarize:` / `summarizeParallel:` lines) carries per-phase and per-block timings. The `pre_compact` and `compaction` hooks fire with trigger `manual`, as for an automatic compaction. Long text blocks (pasted logs, injected archives) are capped in the summary payload; tool results already were. |
| `/clear` | Start a new session (same as `/new`): fresh context, agent state and history. The old session stays on disk and in the sidebar. A view-only wipe is "Clear transcript (view only)" in the command palette; the model keeps its context there. |
| `/context` | Show context window usage, breakdown, and provenance (external-source/injection-flagged) summary |
| `/copy` | Copy conversation to clipboard |
| `/export [path]` | Export session to file |
| `/stats` | Open session statistics panel |
| `/inbox` | (default `tui2` interface) Open the unified inbox: everything waiting on you, by priority (see Unified inbox below) |
| `/cost` | Show session token usage and estimated cost |
| `/mem` | Print a one-line memory reading for the running TUI: Go heap in use / released to the OS, goroutines, the C allocator and the process footprint (the Activity Monitor number, macOS), and the decoded-image cache. `/mem dump` writes `heap.pb.gz` (read with `go tool pprof -top <file>`), `goroutines.txt` and `snapshot.json` under `~/.ggcode/debug/mem-<timestamp>/` without restarting the TUI; `/mem gc` forces a GC and returns freed pages to the OS at once, printing the reading before and after |
| `/runreport` | Evaluate this session's trajectory and print an offline efficiency scorecard (wasted calls, duplicate tool calls, error rate, token overhead); sessions with swarm/subagent activity also show a Coordination section (cross-agent duplicate work, message round trips, delegation chain integrity, parallel-layer waste, coordination token share) |
| `/runreport all` | Cross-session aggregate scorecard (most recent 50 sessions): mean/min/max efficiency, worst-sessions leaderboard, most cross-session repeated tools, and global totals (tool calls, errors, wasted repeats, wasted context tax, overhead share) |
| `/export-training` | Append the current session (redacted: secrets masked, images dropped, last 400 messages) as one JSONL training sample to `.ggcode/training-samples.jsonl` for RLVR/SFT corpus collection. Automatic post-run export with reward labels is available via `GGCODE_TRAINING_EXPORT=1`; manual exports carry outcome `manual` and reward 0 |
| `/exit` | Exit ggcode |
| `/restart` | Restart ggcode (preserves current session). The home agent can restart the process itself with the `restart` tool (reason required, shown in the transcript): the exec waits for its turn to end, a resume nudge continues the session 10-30 s after the restart, and a seat cannot restart the process |
| `/update` | Check and install updates |

### Restarts and child processes

`/restart`, the `restart` tool, `/update` and a workspace or profile switch restart ggcode *in place*: the
process replaces itself with the new image (`exec`), keeping its pid and the terminal. Before that
happens the running image stops and reaps every child process it owns - MCP servers (the shared ones
included), LSP servers, gRPC plugins, stream encoders, background `start_command` jobs, the browser
launcher, the capture helper - through their own shutdown paths (graceful stop, then kill after a
1 s grace, then `wait`), so nothing is handed to the new image unreaped. The new image, at startup,
additionally drains any child the previous image still left behind (an earlier leak, a child that
could not be reaped in time): on macOS/Linux it reaps every already-exited inherited child in one
bounded pass before starting any child of its own, and logs the count under the `restart` debug
category. Processes ggcode started for you to keep - an editor opened with `open_editor`, an app
launched with the desktop tools - are not part of the handoff and keep running.

## Model & Provider

| Command | Description |
|---------|-------------|
| `/model [name]` | Show or switch the current model. Also works while a run is in progress: the picker opens over the running turn and the switch applies from the model's next request. An argument switches to the first matching model or pre-filters the picker; `ctrl+d` in the picker lists the highlighted model's endpoint (the `/connect` discovery) so a model the endpoint serves but the config does not list yet becomes selectable. |
| `/provider [vendor] [endpoint]` | Show or switch LLM provider |
| `/connect` | (default `tui2` interface; also `/providers`, `/endpoints`) Open the Connections page: vendors → endpoints with masked key status, edit / rotate / clear API keys, base URL, context window / max tokens, model list, discover models, add or delete vendors and endpoints, and the GitHub Copilot device login (with the enterprise URL) and Claude OAuth login / logout on their rows (`o` / `x`). See [Providers](./providers.md). |
| `/impersonate [provider/model]` | Impersonate a provider/model for testing |
| `/lang [en\|zh\|zh-TW\|ja\|ko\|es\|fr\|de\|ru\|pt\|vi]` | Switch interface language; the settings form applies the language on save too. Any simplified `zh*` code (the first-run wizard stores `zh-CN`) selects the Chinese catalog, `zh-hk` / `zh-mo` / `tw` select Traditional Chinese (`zh-TW`), `ja` / `ko` / `es` / `fr` / `de` / `ru` / `pt` / `vi` their own catalogs - each ships the full key set (`internal/tui2/i18n_*.go`, pinned by `TestCatalogKeyParity`). `es-es`/`spanish`, `fr-fr`/`french`, `de-de`/`german`, `ru-ru`/`russian`, `pt-br`/`pt-pt`/`portuguese`, `vi-vn`/`vietnamese` select their catalogs (`pt-br` and `pt-pt` share one Portuguese catalog); other codes are rejected. The persisted value is the canonical code. `/help` body prose, model output and provider errors follow the zh family only (all nine other languages read English help text). |
| `/stream` | Toggle stream mode |
| `/pc` | Open provider config panel |

## Permission & Configuration

| Command | Description |
|---------|-------------|
| `/mode [supervised\|bypass]` | Switch permission mode (auto/autopilot accepted as legacy aliases; plan is tool-internal) |
| `/config` | Configuration management |
| `/allow [tool]` | Permanently allow a tool (override permission policy) |
| `/init` | Create `GGCODE.md` project memory file |
| `/memory` | Manage auto memory. Bare `/memory` shows the loaded memory context; `/memory forget <key>` soft-deletes one entry (restorable via `/memory restore <key>` until the next GC), `/memory forgotten` lists them, `/memory clear` asks for confirmation and `/memory clear confirm` empties the store |
| `/rules` | Manage ratchet rules (learned error patterns) |
| `/undo` | Undo last file changes |
| `/redo` | Redo previously undone file changes |
| `/checkpoints` | Show available checkpoints |
| `/hooks` | List and edit lifecycle hooks. Bare `/hooks` opens the panel (Enable/Disable action); `/hooks list` prints every hook with an index; `/hooks enable <n>`, `/hooks disable <n>`, `/hooks toggle <n>` set its `disabled` flag, `/hooks inject <n>` flips `inject_output`, `/hooks edit <n> <command>` replaces a command hook's command (validated first), `/hooks delete <n>` removes it. Changes are written to `ggcode.yaml` first and applied to the live agent second |
| `/notify [mode <all\|long\|errors\|off> \| bell <on\|off> \| desktop <on\|off> \| min_duration <seconds>]` | Show or change notification settings (terminal bell / desktop notification on run completion, delayed ring while the agent waits for you); applies live, see [Notifications](#notifications-default-tui2-interface) |
| `/cron [subcommand]` | Manage scheduled cron jobs (list, create, delete, pause, resume) |

## Tools & Integrations

| Command | Description |
|---------|-------------|
| `/mcp` | Show MCP server status. `/mcp answers` lists the server questions deferred with Esc (pending answers); `/mcp answer <id> <text>` (or `/mcp answer --json <id> '{...}'` for a multi-request round) answers one and resumes the call; `/mcp discard <id>` drops it. See [MCP](./mcp.md) |
| `/lsp` | Language server status per language detected in the workspace (ready / connecting / not installed / unavailable / failed, with the binary path and what detected the language). `i` or Enter installs a missing server (one install command runs at once; several, as for Python or C#, open a chooser), `r` re-probes after dropping the engine's probe cache, Esc closes. See [LSP Servers](./configuration.md#lsp-servers). |
| `/im` | Show IM adapter status |
| `/pc` | (also `/privateclaw`) Open the PrivateClaw sessions page: list relay sessions, create 1:1 or group sessions, show the invite QR, renew, close (confirm), bind the workspace to a session. See [PrivateClaw](./privateclaw.md). |
| `/skills` | Manage skills. `/skills` browses and inserts a skill prompt; `/skills list` prints every skill with its state; `/skills enable <name>` / `/skills disable <name>` switch a skill and persist the choice in `~/.ggcode/disabled_skills.json` (bundled skills cannot be disabled). The agent can also search skills by keyword via the skill tool (prefix `?`, e.g. `"?deploy"`). |
| `/skill suggest` | List the skill suggestions recorded by the `skill_suggest` gate (a workflow that succeeded twice) |
| `/skill accept <n> [confirm\|draft] [name]` | Preview suggestion `<n>` as a `SKILL.md` scaffold; `confirm` writes it to `.ggcode/skills/<name>/SKILL.md` and consumes the suggestion line, `draft` asks the agent to distil the suggestion into a skill draft instead |
| `/plugins` | Manage plugins |
| `/image` | Image handling: `/image paste` (or `Ctrl+V`) attaches every image on the clipboard — a multi-select copy in Finder / Photos / Explorer attaches all of them (up to 16), non-image files in the selection are skipped. On macOS a HEIC/HEIF photo or a TIFF file copied in Finder is converted on paste (HEIC → JPEG with the portrait orientation baked in, TIFF → PNG); attached images are sent to the model downscaled to an 800 px long edge as JPEG (GIF/WebP and the original files are left as they are); `/image list`, `/image remove` (or `Ctrl+H`); `/image <path>` attaches a file, the same formats plus HEIC/HEIF and TIFF on macOS |
| `/todo` | View/manage todo list |
| `/status` | Show current status |
| `/files` | Open file browser |
| `/inspector [filter]` | Open inspector panel (view tool calls, results, logs) |
| `/diff [file]` | Show git diff in chat |
| `/edit` | Edit last user message and resubmit |
| `/retry` | Retry last agent turn |
| `/regenerate` (`/regen`) | Drop the last answer from the model context, the session history and the transcript, then re-run the same prompt in its place. `/retry` instead sends the prompt again as a new turn with the old answer still in context. |
| `/continue-task` | Resume the task interrupted by a crash in this session (available right after the `[Crash Recovery]` notice appears; one-shot) |

## LAN Chat

| Command | Description |
|---------|-------------|
| `/chat` | Open the LAN Chat panel (broadcast, DM, history, @agent approvals) |
| `/nick [name][@role][@team]` | Set your LAN Chat identity. Without args, shows current. Missing team defaults to the workspace name. |

`/nick` examples:

```
/nick                        → show current nick, role, team
/nick alice                  → alice_developer @ <workspace-name>
/nick alice@frontend         → alice_frontend @ <workspace-name>
/nick alice@frontend@platform → alice_frontend @ platform
```

## Sharing & Tunnel

| Command | Description |
|---------|-------------|
| `/tunnel` | Start sharing session via mobile relay tunnel |
| `/unshare` | Stop sharing |

## Advanced

| Command | Description |
|---------|-------------|
| `/tmux` | Manage tmux session |
| `/bug` | Report a bug |
| `/reflect` | Trigger agent self-reflection on recent runs |
| `/export-trace` | Export session execution trace as structured JSON (TTFT, tool latency, token usage); `--otel` emits OTLP/GenAI semconv spans ingestible by Jaeger/Grafana/Langfuse |
| `/style` | Cycle output style (default → concise → detailed → socratic) |
| `/branch [N]` / `/fork [N]` | Branch/fork current session; N drops the last N user turns to fork from an earlier point |
| `/rewind [N]` | Coordinated rewind: drop the last N user turns (default 1) AND revert the file edits those runs made, then continue in a forked session with a rewind-memory breadcrumb; the original session is preserved (refuses safely if checkpoint baselines were evicted) |
| `/pin` / `/unpin` | Pin/unpin the current session to the top of the sessions sidebar (pinned sessions survive cleanup) |
| `/tag <tag>...` | Add tags to the session (deduplicated case-insensitively) |
| `/untag <tag>...` | Remove tags from the session |
| `/tags` | Show the current session's tags |

## IM-Specific Commands

Per-platform commands are available when IM adapters are configured:

| Command | Description |
|---------|-------------|
| `/qq` | QQ adapter |
| `/telegram` / `/tg` | Telegram adapter |
| `/discord` | Discord adapter |
| `/feishu` / `/lark` | Feishu/Lark adapter |
| `/slack` | Slack adapter |
| `/dingtalk` / `/ding` | DingTalk adapter |
| `/wechat` | WeChat adapter |
| `/wecom` | WeCom adapter |
| `/mattermost` / `/mm` | Mattermost adapter |
| `/matrix` | Matrix adapter |
| `/signal` | Signal adapter |
| `/irc` | IRC adapter |
| `/nostr` | Nostr adapter |
| `/whatsapp` / `/wa` | WhatsApp adapter |
| `/twitch` | Twitch adapter |

## Input Modes

The TUI input supports three modes, indicated by the prompt prefix:

| Mode | Trigger | Prompt | Description |
|------|---------|--------|-------------|
| Normal (default) | — | `❯` | Standard chat input. Messages go to the agent. |
| Shell mode | `$` or `!` | `$` | Run shell commands inline. Output is captured and shown in the chat. Exits after each command. Press `Esc` to exit. |
| Chat mode | `#` | `#` | Send LAN Chat messages without opening the `/chat` panel. Stays active until you press `Esc`. |

**Shell and chat modes work independently of the agent.** You can enter `$` or `#`
and send commands/messages even while the agent is running. Shell commands execute
immediately and do not enter the agent queue. Chat messages are sent via LAN Chat
and never reach the agent. Only normal-mode text is queued for the agent when busy.

**Queued input is drained by origin.** If you type more shell commands while one
is still running they queue and chain: each runs as the next shell command when
the previous finishes. Messages that arrive from the outside while a shell
command runs (approved `@agent` LAN Chat DMs, IM/tunnel text, cron prompts) are
queued in the same buffer but are never executed as shell commands - when the
shell finishes they are handed to the agent as conversation turns instead.
Queued text is also merged per origin, so your typed input and a teammate's
message always submit as separate turns.

### Chat Mode (`#`)

Quick-send messages to other ggcode instances on your LAN directly from the main input:

1. Type `#` in an empty input to enter chat mode.
2. A user list appears showing online participants (plus "All" for broadcast).
3. Select a target (or "All" for broadcast), type your message, and press `Enter`.
4. **Stays in chat mode** — type another message without re-entering the mode.
5. Press `Esc` to exit.

**Unread messages**: When there are unread LAN Chat messages, entering `#` auto-fills `@sender` so you can reply immediately.

**`@` inside chat mode**: Press `@` to bring up the user list again. This does not conflict with `@file` mentions in normal mode.

## Keyboard Shortcuts

| Key | Action |
|-----|--------|
| `Esc` | Cancel current operation / exit shell/chat mode / go back |
| `Ctrl+C` | Cancel current operation |
| `Ctrl+D` | Exit ggcode |
| `Ctrl+R` | Toggle sidebar visibility |
| `Ctrl+L` | Start a new session (equivalent to `/clear`, which is `/new`) |
| `Ctrl+G` | Cycle reasoning effort level |
| `Ctrl+O` | Cycle output style (default → concise → detailed → socratic) |
| `Ctrl+\` | Toggle compact mode (hide/show sidebar) |
| `Ctrl+T` | Toggle config save scope (global ↔ instance) |
| `Ctrl+X` | Open the tmux action menu (inside tmux only; see `/tmux`) |
| `Ctrl+Shift+C` | Copy last assistant response to clipboard |
| `Shift+Tab` | Cycle permission mode (supervised → bypass) |
| `Alt+Up` / `Alt+K` | Cycle to previous session |
| `Alt+Down` / `Alt+J` | Cycle to next session |
| `Esc` / `Esc Esc` | In an agent panel under the Room (it has a `← Room` button): two `Esc` presses return to the Room - the agent keeps working in the background, nothing is cancelled. A draft in the composer takes the first `Esc`; an open panel or dialog takes one `Esc` to close. Elsewhere `Esc` is like `Ctrl+C`: closes an open panel, cancels a running turn (second press within the window), or quits when idle (second press within the window). The checkpoint rollback is the `/undo` command. |

> **Note:** The agent can also undo its own edits programmatically via the `undo_edit` tool (actions: `undo`, `list`, `revert`). This shares the same checkpoint store as the user-facing `/undo` command.

### Checkpoint journal

Checkpoints persist per workspace in an append-only JSONL journal under
`<user config dir>/ggcode/checkpoints/` (`~/Library/Application Support/ggcode/checkpoints/` on macOS, `~/.config/ggcode/checkpoints/` on Linux). Every seat that shares the workspace appends to the same file, and the stack keeps at most 50 checkpoints (older ones are evicted, which `/undo-run` refuses to roll back past). Because the file only ever grew, a busy workspace could accumulate a multi-GB journal that every seat build and every WebUI checkpoint listing replayed in full.

On open the journal is therefore compacted when it reaches **64 MB or 10,000 events**: it is rewritten to keep only what the stack still serves (the live checkpoints, the redo stack, the corrections history and the evicted-run flags), using a temp file + fsync + rename while holding the `<journal>.lock` file lock, so concurrent seats or processes compact it once and never rewrite a file another live process holds. The format is unchanged - a compacted file is the same one-event-per-line sequence, so an older binary still reads it (it ignores the `compact`/`correction` lines and loses only the evicted-run flags and the corrections history, not checkpoints). Within one process the journal is replayed at most once per file state: seats built for the same workspace share the replay, and `GET /api/checkpoints` answers from that in-memory state (replaying only after a writer appended an event) instead of re-reading the file on every poll.

### Session lifecycle (default `tui2` interface)

- **Quitting is graceful.** `Ctrl+Q`, `/quit`, `/exit` and a terminal hang-up (SIGHUP, e.g. an ssh session dropping) all take the same path: an in-flight turn is cancelled and waited for, the active session is persisted, and a session you never typed into is deleted again together with its IM channel bindings. The session lock, the WebUI port file and the cron scheduler are released on the way out, so the next start does not report a clean quit as a crash.
- **Crash and continuation notices.** When the previous run of a session did not end cleanly (crash, `kill -9`, terminal closed without the graceful path), switching to it shows a `[Crash Recovery]` notice naming the interrupted task; a cancelled run shows a `Continuation point:` notice instead. Each notice appears once, and a side-effecting tool call that already ran before the crash is refused on replay inside the 30-minute crash window instead of duplicating its effect.
- **`/cron` jobs belong to the session.** `/cron list|create|update|pause|resume|delete` and the agent's cron tools act on the active session's job store: switching sessions rebinds the scheduler, so the previous session's jobs stop firing and the new session's jobs load.

### Notifications (default `tui2` interface)

- **Completion bell / desktop notification.** When a run finishes the terminal bell rings (and, with `desktop: true`, the OS shows a "ggcode: task complete" / "ggcode: task failed" notification) according to `notifications.mode`: `off` never, `errors` only for failed runs, `long` for successful runs that lasted at least `min_duration_sec` (failures always), `all` for every run. A run you cancel yourself stays silent. `bell: false` silences the bell, `desktop: true` turns the desktop notification on.
- **Delayed "input needed" ring.** When a permission prompt or an `ask_user` question is waiting for you, the bell rings (desktop notification: "ggcode: input needed") once `input_bell_delay_sec` after the dialog opened (default 5 s; a negative value disables it), unless you answered before then. Answering, closing the dialog, switching sessions or quitting cancels it, so nothing rings after the fact or after exit.
- **Settings apply live.** `/notify mode all`, `/notify bell off`, `/notify desktop on`, `/notify min_duration 10` take effect on the next run without a restart; `/notify` alone shows the current values. The same keys can be set in `ggcode.yaml` under `notifications:` (including `input_bell_delay_sec`).

### Unified inbox (default `tui2` interface)

Everything that waits on you lands in one inbox, and the right sidebar's dashboard carries one row for it: `Inbox 2 pending (approval)` counts the unread items and names the most urgent kind; click it (or type `/inbox`) to open the list. (The row replaced the status bar badge, which crowded out the context meter; the sidebar hides itself below 72 columns - the items stay.) `Enter` opens the item's surface, `m` marks it read (with the list focused), `r` the reverse, `Esc` closes. The items, most urgent first:

| Kind | Filed when | Resolved by |
|------|-----------|-------------|
| `approval` | a permission prompt has the floor | your decision, or the dialog closing |
| `ask_user` | a questionnaire is open | submitting, cancelling, or the dialog closing |
| `lan_dm_approval` | a peer's `@agent` request awaits approval (also while it is deferred behind another dialog) | deciding it, or the request lapsing |
| `lan_dm` | an unread human message arrives over LAN Chat | replying with `#`, or opening `/lanchat` |
| `cron_result` | a cron job **failed**, or a one-shot job finished while you were away (no keypress for 5 min; recurring successes never file) | opening the item (the cron panel) |
| `subagent_done` / `leader_report` | the idle digest drains a finished report or a worker-to-leader report | opening the item (its digest row) |

Result items are one glance and done (opening them from `/inbox` with `Enter` clears them - `/cron` itself does not); the others are resolved only by the surface that filed them, so a prompt cannot be dismissed by reading about it. The badge is per-session (it does not survive a restart). The delayed "input needed" ring below subscribes to the same events: an `approval` or `ask_user` item resolved before the delay cancels the ring. The completion bell / desktop notification are unchanged: they fire when a run finishes, not from the inbox.

### Running tool rows (default `tui2` interface)

While a tool call runs, its row streams the output so far (the last line in the collapsed header, the newest lines in the expanded body), and the row offers three affordances - each a key plus a clickable segment on the row:

| Key | Row segment | Action |
|-----|-------------|--------|
| `Alt+P` | `⏸ pause` / `▶ follow` | Freeze the expanded body on the lines shown now while the output keeps streaming (the header says `⏸ paused`); press again to return to the live tail. |
| `Ctrl+O` | `⤢ full output` | Open the running tool's whole streamed output in a panel that follows the newest line (`PgUp`/`PgDn` scroll, `Esc` returns, `Ctrl+O` toggles). When the call ends the panel shows the result. |
| `Ctrl+X` | `✕ abort` | Cancel the run through the same path as the double `Esc`/`Ctrl+C` interrupt, so the row ends as cancelled exactly like an interrupt. |

The expanded running body keeps the last 10 wrapped lines of the stream (an `… N more lines` hint counts the rest), tail-aligned like the legacy TUI, so a long command's newest line stays in view. While paused, the row's `▶ follow` segment counts the lines that arrived since the pause (`▶ follow · +N lines` - `run_command` and `wait_command` report their cumulative line count with every streamed window, so the count is the whole stream, not the kept tail or the 5-line window); they stay hidden until `▶ follow`. A pause ends with its call - result, cancel or error - and the open panel then shows the result or `cancelled` instead of a stale stream. The actions are configurable under `ui.keybindings` as `tool.toggle_follow`, `tool.output_panel` and `tool.abort`. Behind any other dialog the three keys toast `Close the dialog first` instead of doing nothing, except panels that bind the same key themselves - those act first (the cron panel's `Ctrl+X` deletes the selected job, the model picker's `Ctrl+X` logs out). With the output panel itself open, `Ctrl+X` closes the panel and aborts, `Alt+P` pauses the row behind it and `Ctrl+O` toggles. In this interface `Ctrl+O` and `Ctrl+X` are the running-tool keys above; the generic table's output-style cycle and tmux menu belonged to the removed legacy frontend.

## Project Commands

A Markdown file in `.ggcode/commands/<name>.md` (project) or `~/.ggcode/commands/<name>.md` (user) becomes the slash command `/<name>` in every frontend, including the default `tui2` interface:

```markdown
---
description: Deploy the current branch to a target
argument-hint: <target>
---
Deploy the current branch to $ARGS. Working directory: $DIR. Run the test suite first and stop on failure.
```

- `$ARGS` is replaced with everything after the command name, `$DIR` with the session's working directory; the expanded text is sent as the prompt while the transcript shows `/<name> <args>`.
- `user-invocable: false` keeps the command for the model only; running it from the composer is refused.
- A file named like a built-in command (`model.md`, `help.md`, ...) is ignored: built-ins always win.
- Commands complete next to the built-in slash commands while typing `/<prefix>` (description and argument hint included), their use is counted towards the skills ranking, and the directories are re-read every 2 seconds, so a file added while ggcode runs is usable without a restart.
