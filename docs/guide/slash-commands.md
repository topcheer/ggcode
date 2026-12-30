# Slash Commands

Slash commands are typed in the composer of the TUI. The registry is `internal/tui2/slash.go`; `/help` (or `Ctrl+P` for the command palette) lists what your build ships. A project can add its own commands (see [Project commands](#project-commands)).

## Session & conversation

| Command | Description |
|---------|-------------|
| `/help [query]` (also `/?`, `/commands`) | Keyboard shortcuts and slash-command reference, filtered by `query` |
| `/onboard` | Reopen the setup wizard |
| `/new` (also `/clear`, `/reset`) | Start a new session: fresh context, agent state and history; the old session stays on disk and in the sidebar |
| `/sessions` (also `/resume`) | Browse and switch sessions |
| `/search <query>` | Search message text across all saved sessions |
| `/rename [title]`, `/title [title]` | Show or set the session title |
| `/delete` | Delete the current session |
| `/pin`, `/unpin` | Pin or unpin the current session (pinned sessions list first and survive cleanup) |
| `/tag <tag>...`, `/untag <tag>...`, `/tags` | Manage session tags |
| `/branch [N]`, `/fork [N]` | Fork the session, optionally dropping the last N user turns |
| `/branches`, `/branch-switch <id>` | Browse parent, sibling and child branches; switch to one |
| `/rewind [N]` | Drop the last N user turns (default 1) and revert the file edits those runs made, then continue in a forked session with a rewind breadcrumb; the original is preserved |
| `/compact` | Summarize older messages to free context (the `pre_compact` / `compaction` hooks fire with trigger `manual`) |
| `/context`, `/instructions`, `/memory`, `/rules` | Inspect the system prompt, the loaded memory files and keyed instructions |
| `/find`, `/history` | Find in transcript; recall an earlier prompt |
| `/copy`, `/export` | Copy the last assistant response; copy the transcript as Markdown |
| `/info`, `/status` | Session model, mode, context usage and transcript stats |
| `/stats` | Session latency, token, tool and per-turn metrics |
| `/usage` | Fetch vendor quota / balance usage for the current endpoint |
| `/cost` | Token cost breakdown for the current session |
| `/inbox` (also `/pending`) | Everything waiting for you, by priority (see [Unified inbox](#unified-inbox)) |
| `/toasts` (also `/toast-history`) | Recent toast notifications |
| `/bookmark`, `/note <text>` | Bookmark the latest assistant response, with an optional note |
| `/bookmarks` | Jump to a bookmarked response |
| `/goal [text\|clear\|off]` | Set, clear or show the strategist autopilot goal and the workspace graph (bypass mode) |
| `/evidence`, `/why [N]`, `/refusals [clear\|forget N]`, `/traj [list\|clear [global]\|export [path]\|import [path]]` | Diagnostics: evidence for the last answer, recent decisions, the refusal ledger, trajectory learnings |
| `/runreport [all]`, `/export-training`, `/export-trace [--otel] [id]` | Run-quality scorecard (cross-session with `all`); export a training sample; export the execution trace (`--otel` = OTLP spans) |
| `/mem [dump\|gc]` (also `/memstat`) | Live memory reading; `dump` writes heap/goroutine/snapshot files under `~/.ggcode/debug/mem-<timestamp>/`, `gc` forces a reclaim |
| `/debug` | In-memory debug log |
| `/stop`, `/cancel` | Stop the running turn |
| `/quit`, `/exit` | Exit ggcode |
| `/restart [debug]` | Restart ggcode on the current session, optionally with debug logging |
| `/update` | Check for a newer release |
| `/continue-task` | Resume the task interrupted by a crash (after the `[Crash Recovery]` notice) |
| `/sidebar`, `/expand` | Toggle the session sidebar; expand/collapse the newest tool or thinking row |
| `/workspaces` (also `/ws`), `/group`, `/profiles` | Switch workspace (restarts the TUI); toggle sidebar grouping; switch config profile (restarts) |
| `/themes`, `/theme [dark\|light\|high-contrast]` | Preview and apply a theme; show or persist the theme |
| `/keys` | Show keyboard shortcuts and configure overrides |

## Model & provider

| Command | Description |
|---------|-------------|
| `/model [name]` (also `/models`, `/provider`) | Switch model; the picker also opens over a running turn and applies from the next request |
| `/connect` (also `/providers`, `/endpoints`) | Connections page: vendors, endpoints, masked key status, base URL, limits, model discovery. See [Providers](providers.md#manage-connections-in-the-tui-connect) |
| `/impersonate` | Impersonate a client identity (`claude-cli`, `codex-cli`, ...) for the active endpoint |
| `/lang <code>` | Switch interface language (`en`, `zh-CN`, `zh-TW`, `ja`, `ko`, `es`, `fr`, `de`, `ru`, `pt`, `vi`); the canonical code is persisted |
| `/effort [auto\|low\|medium\|high]` | Cycle or set reasoning effort |
| `/style <name>` | Set output style: `default`, `concise`, `detailed`, `socratic` |
| `/stream` | Stream settings (screen-stream targets) |

## Permission & configuration

| Command | Description |
|---------|-------------|
| `/mode [supervised\|bypass]` | Show or set the permission mode (`auto` / `autopilot` are legacy aliases; `plan` is tool-internal). See [Permission Modes](modes.md) |
| `/config` | Browse the safe configuration settings |
| `/allow <tool>` | Always allow a tool (saved to `permission_rules.json`) |
| `/notify [mode <all\|long\|errors\|off> \| bell <on\|off> \| desktop <on\|off> \| min_duration <seconds>]` | Show or change notification settings; applies live (see [Notifications](#notifications)) |
| `/cron` | Scheduled cron jobs (pause / resume / delete); jobs belong to the active session |
| `/init` | Create the project memory file (`AGENTS.md`) - see [Project Memory](project-memory.md) |
| `/tasks`, `/todo` | Task board and todo list |
| `/checkpoints`, `/undo`, `/undo-run`, `/redo` | Browse file checkpoints; undo the last edit or the last run's edits; redo |
| `/hooks` | Configured hook events and actions |

## Tools and integrations

| Command | Description |
|---------|-------------|
| `/mcp` | MCP servers (reconnect, refresh, enable/disable, OAuth login, uninstall) - see [MCP](mcp.md) |
| `/im`, `/qq`, `/telegram` (`/tg`), `/discord`, `/feishu` (`/lark`), `/slack`, `/dingtalk` (`/ding`), `/wechat`, `/wecom`, `/matrix`, `/mattermost` (`/mm`), `/signal`, `/irc`, `/nostr`, `/whatsapp` (`/wa`), `/twitch` | IM workbench, optionally filtered to one platform - see [IM Integration](im-integration.md) |
| `/pc` (also `/privateclaw`) | PrivateClaw relay sessions: list, new, invite QR, renew, close, bind - see [PrivateClaw](privateclaw.md) |
| `/skills` | Browse skills and insert an invocation prompt |
| `/skill <name>`, `/skill suggest`, `/skill accept <n> [confirm\|draft] [name]` | Insert a skill prompt; review the recorded skill suggestions - see [Skills](skills.md) |
| `/plugins` | Loaded plugins and their tools |
| `/tools` | Browse registered tools (and the hidden-schema count of `tool_search`) |
| `/files` | Workspace file browser (inserts paths) |
| `/inspector` (also `/panels`) | Panel hub listing every available view |
| `/diff` | Scrollable working-tree git diff |
| `/agents` (also `/subagents`, `/swarm`, `/teammates`) | Live subagents and teammates with their streaming output |
| `/image <path\|paste\|list\|remove\|clear>` | Attach images: `paste` (also `Ctrl+V`) attaches clipboard images (HEIC/TIFF converted on macOS), `<path>` attaches a file |
| `/edit` | Load the last prompt into the composer for editing |
| `/retry` | Resend the last prompt as a new turn |
| `/regen` (also `/regenerate`) | Drop the last answer from context, history and transcript, then regenerate it |
| `/commit [--amend] [message]` | Prepare a commit of the current changes through the agent |
| `/review` | Start the code-review workflow |
| `/reflect` | Agent self-reflection on recent runs |
| `/guidance`, `/forecast` | Guidance statistics; token forecast |
| `/tmux` | tmux actions (inside tmux only) |
| `/bug` | Report a bug |
| `/chat`, `/nick [name][@role][@team]`, `/lanchat [status\|peers\|messages\|approvals]` | LAN Chat panel and identity - see [LAN Chat](lan-chat.md) |

## Sharing & tunnels

| Command | Description |
|---------|-------------|
| `/share [start\|status\|stop]` (also `/tunnel`, `/unshare`) | Mobile share tunnel: the invite dialog shows the QR and the connect URL; running `/share` again while live re-shows the invite - see [Mobile](mobile.md) |
| `/webui` | Print and copy the URL of the running WebUI (with its `#token=` fragment) and open the WebUI panel - see [WebUI](webui.md) |
| `/et [on\|off\|show\|setup\|login]` | Public etunnel tunnel for the WebUI: publish, close, status, persist a paid subdomain + token, or browser login |

## Input modes

| Mode | Trigger | Prompt | Description |
|------|---------|--------|-------------|
| Normal (default) | - | `❯` | Chat input; messages go to the agent |
| Shell | `$` or `!` | `$` | Run a shell command inline; output is shown in the chat. Exits after each command (`Esc` to exit) |
| Chat | `#` | `#` | Send a LAN Chat message without opening `/chat`: pick a target (or All), type, `Enter`; stays in chat mode until `Esc`. `@` reopens the user list; unread messages pre-fill `@sender` |

Shell and chat modes work while the agent is running. Queued shell commands chain; messages that arrive from outside (approved `@agent` LAN DMs, IM/tunnel text, cron prompts) while a shell command runs are handed to the agent as conversation turns when it finishes, never run as shell commands.

## Keyboard shortcuts

| Key | Action |
|-----|--------|
| `Ctrl+P` | Command palette |
| `Ctrl+B`, `Alt+F` | Toggle the session sidebar; filter it |
| `Ctrl+N`, `Ctrl+L` | New session |
| `Ctrl+Q` | Quit; `Ctrl+C` once closes a panel, twice quits or stops a run; `Esc` cancels the run |
| `Shift+Tab` | Cycle permission mode (`supervised` <-> `bypass`) |
| `Alt+M` | Model picker |
| `Ctrl+G` | Cycle reasoning effort |
| `Alt+Up` / `Alt+Down` | Previous / next session |
| `Ctrl+R`, `Ctrl+F` | Prompt history; find in transcript |
| `PgUp` / `PgDn`, `Alt+Home` / `Alt+End` | Scroll the transcript; jump to top / bottom |
| `Alt+E` | Expand/collapse the newest tool or thinking row |
| `Ctrl+O`, `Alt+P`, `Ctrl+X` | Running tool: full output panel; pause/resume its follow; abort the run (see [Running tool rows](#running-tool-rows)) |
| `Alt+R`, `Alt+A`, `Alt+B` | Room / last agent panel; agents & teams; bookmark the latest response (the Board in a fleet) |
| `Alt+T`, `Alt+I` | Notification history; preview the latest image |
| `Ctrl+V`, `Ctrl+Shift+C`, `Alt+C` | Paste image or text; copy selection; copy the latest response |
| `Enter`, `Ctrl+J` | Send; newline |
| `y`, `a`, `n`/`Esc` | Approval dialog: allow, always allow, deny; questionnaires: arrows / `Space` / `Enter` |

Keybindings are configurable under `ui.keybindings` by action name (`/keys` lists them with their defaults).

### Session lifecycle

- Quitting is graceful: `Ctrl+Q`, `/quit`, `/exit` and SIGHUP cancel an in-flight turn, persist the session and delete a session you never typed into (with its IM bindings); the session lock, WebUI port file and cron scheduler are released.
- After a crash (`kill -9`, closed terminal), switching to the session shows a `[Crash Recovery]` notice naming the interrupted task (`/continue-task` resumes it); a cancelled run shows `Continuation point:` instead. Inside the 30-minute crash window a side-effecting tool call that already ran is refused on replay rather than duplicated.
- `/cron` jobs belong to the active session: switching sessions rebinds the scheduler.

### Notifications

- When a run finishes, the terminal bell rings (and with `desktop: true` the OS shows a "ggcode: task complete" / "task failed" notification) according to `notifications.mode`: `off` never, `errors` only failed runs, `long` successful runs of at least `min_duration_sec` (failures always), `all` every run. A run you cancel stays silent.
- A permission prompt or `ask_user` question waiting for you rings once `input_bell_delay_sec` after the dialog opened (default 5 s; negative disables), unless you answered before.
- `/notify` changes apply on the next run; the same keys live under `notifications:` in the config.

### Unified inbox

Everything that waits for you lands in one inbox with one status-bar badge (`2 pending (approval)`; the kind drops on narrow terminals, the badge hides below 72 columns). `Enter` opens the item's surface, `m` / `r` mark it read / unread, `Esc` closes.

| Kind | Filed when | Resolved by |
|------|-----------|-------------|
| `approval` | a permission prompt has the floor | your decision or the dialog closing |
| `ask_user` | a questionnaire is open | submitting, cancelling or the dialog closing |
| `lan_dm_approval` | a peer's `@agent` request awaits approval | deciding it, or the request lapsing |
| `lan_dm` | an unread human LAN Chat message | replying with `#` or opening `/lanchat` |
| `cron_result` | a cron job failed, or a one-shot finished while you were away | opening the item |
| `subagent_done` / `leader_report` | a finished report or worker-to-leader report drains | opening the item |

The badge is per-session and does not survive a restart.

### Running tool rows

While a tool call runs, its row streams the output so far (last line in the collapsed header, newest lines in the expanded body) and offers three actions, each a key plus a clickable segment:

| Key | Row segment | Action |
|-----|-------------|--------|
| `Alt+P` | pause / follow | Freeze the expanded body on the lines shown while the output keeps streaming; press again to return to the live tail |
| `Ctrl+O` | full output | Open the running tool's whole output in a panel (`PgUp`/`PgDn`, `Esc` returns, `Ctrl+O` toggles); when the call ends the panel shows the result |
| `Ctrl+X` | abort | Cancel the run through the same path as the double `Esc` / `Ctrl+C` interrupt |

Behind another dialog the three keys toast "Close the dialog first", except panels that bind the same key (the cron panel's `Ctrl+X` deletes the selected job). The actions are `tool.toggle_follow`, `tool.output_panel` and `tool.abort` under `ui.keybindings`.

## Project commands

A Markdown file in `.ggcode/commands/<name>.md` (project) or `~/.ggcode/commands/<name>.md` (user) becomes `/<name>`:

```markdown
---
description: Deploy the current branch to a target
argument-hint: <target>
---
Deploy the current branch to $ARGS. Working directory: $DIR. Run the test suite first and stop on failure.
```

- `$ARGS` is everything after the command name, `$DIR` the session's working directory; the expanded text is sent as the prompt while the transcript shows `/<name> <args>`.
- `user-invocable: false` keeps the command for the model only.
- A file named like a built-in (`model.md`, `help.md`, ...) is ignored: built-ins win.
- Commands complete next to the built-ins while typing `/<prefix>`, count towards the skills ranking, and the directories are re-read every 2 seconds. Command files are skills (`internal/commands` loader); see [Skills](skills.md) for frontmatter and precedence.
