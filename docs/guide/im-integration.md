# IM Platform Integration

Connect ggcode to instant messaging platforms so you can send prompts and receive responses directly from your chat client.

## Supported Platforms

| Platform | Key | Required Credentials |
|----------|-----|---------------------|
| QQ | `qq` | `app_id`, `app_secret`, `token` |
| Telegram | `telegram` | `token` |
| Discord | `discord` | `token` |
| Slack | `slack` | `token`, `signing_secret` |
| Feishu (Lark) | `feishu` | `app_id`, `app_secret` |
| DingTalk | `dingtalk` | `app_key`, `app_secret` |
| WeChat | `wechat` | `token` |
| WeCom | `wecom` | `token` |
| Mattermost | `mattermost` | `url`, `token` |
| Matrix | `matrix` | `homeserver`, `user_id`, `access_token` |
| Signal | `signal` | `phone_number` |
| IRC | `irc` | `server`, `nick`, `channel` |
| Nostr | `nostr` | `private_key` |
| Synology Chat | `synology` | `url`, `token` |
| Twitch | `twitch` | `token`, `client_id` |
| WhatsApp | `whatsapp` | `phone_number` |
| PrivateClaw | `privateclaw` | none (relay invite; optional `relay_base_url`) |

## Configuration

### Add an Adapter

```bash
ggcode im config add --platform telegram --name my-tg --token YOUR_TOKEN
```

### Edit an Adapter from the TUI

In the interactive frontend, `/im` → **Edit** opens the adapter's form (ctrl+s saves, esc cancels). Besides the platform fields, name, workspace and the enabled switch, the form lists every other `extra` key the adapter carries under **Extra options**, and its `env.*` keys as `env.NAME` rows. **Add key** appends a row: a name becomes an extra key, `env.NAME` an environment variable (env rows have a **Delete** button, which drops the key on save). Secret-looking values (tokens, passwords, API keys) are never echoed - the row shows `•••• (leave blank to keep current)`, so overwrite by typing a new value and leave it blank to keep the stored one; a saved secret key deleted and added back in the same form session gets the same hint, because a blank value still keeps the stored one. Saving restarts the edited adapter and also revives the other enabled adapters bound to this workspace that are not running.

Saving writes through the config APIs key by key, so fields the form does not show (`targets`, `allow_from`, `transport`, ...) survive the edit. A running adapter is stopped and started again so the change takes effect immediately; a disabled adapter is stopped and not started.

### List Adapters

```bash
ggcode im config list
```

### Remove an Adapter

```bash
ggcode im config remove my-tg
```

## Pairing from the TUI

Open `/im`, select an adapter and press `q` (**Show QR**). Each platform hands out its QR differently, and the panel picks the one that platform uses:

| Platform | What the QR is | After scanning |
|----------|----------------|----------------|
| QQ | a bot **share link** minted by the running adapter, carrying the workspace directory name as callback data | Add the bot in QQ, send it any message; the chat shows a 4-digit pairing code in the TUI |
| WhatsApp | the link-device login QR the running adapter publishes | Scan with WhatsApp → Linked devices |
| Signal | the device-link QR fetched from the signal-cli REST API (`base_url`), re-rendered for the terminal | Signal → Settings → Linked devices → Link new device |
| Telegram, Discord, Slack, Feishu, DingTalk, WeCom, Matrix, Mattermost | the bot's contact link | Open the chat, send `bind` |
| Nostr | the bot's npub (`nostr:npub…`), published by the running adapter | Open the profile in a Nostr client and DM the bot |
| WeChat | no QR of its own: press `a` to log in with an iLink QR (see below) | Scan with WeChat, confirm on the phone |

A configured QQ adapter is started on the way and the workspace's QQ channel is pre-bound, so the share link is available right after configuration - no login step exists for the official QQ bot API. An adapter bound in *another* workspace is not started from this seat (its QR belongs to the session that owns it). When a platform has nothing to show yet, the panel says what it still needs (start the adapter, start the signal-cli REST API, wait for the login QR) instead of a generic "no pairing contact".

**The pairing code goes in the chat, not the composer.** When a channel asks to bind, the dialog shows the 4-digit code and waits for it to arrive *from that chat*; typing it into the composer is recognised (a transcript line tells you where to send it and the dialog comes back) and is never sent to the model. `Esc` in the dialog rejects the request; three rejects blacklist the channel for 15 minutes. The peer is not left waiting either way: a reject answers in the requesting channel with "The current pairing request has been rejected. Please re-initiate to continue." (zh: "当前配对请求已被拒绝，如需继续请重新发起。"), and the reject that blacklists the channel answers "This channel has been blacklisted due to multiple rejections." (zh: "该渠道因多次被拒绝，已被加入黑名单。") - the language follows the IM runtime's language.

## Platform logins from the TUI

Four platforms need more than a pasted token. The legacy per-platform panels each had their own flow; the `/im` panel carries the same semantics:

### WeChat QR login

`/wechat` opens the IM panel scoped to WeChat. Press `a` (**Scan QR to log in**, zh "扫码登录") - it works with a WeChat adapter selected (that adapter gets the new token) and with none configured yet (the login creates the first one). ggcode requests a login QR from iLink (`get_bot_qrcode`), shows it in the QR dialog ("Scan QR Code with WeChat", zh "请用微信扫描二维码") and polls its status every 1.5 s:

| Status | What happens |
|--------|--------------|
| `wait` / empty | keep polling |
| `scanned` | the status line changes to "Scanned! Waiting for confirmation..." (zh "已扫码！等待确认中...") |
| `confirmed` | the dialog closes, the `bot_token` is saved and the adapter starts: "WeChat Bot authorized successfully! (name)" (zh "微信机器人授权成功！（name）") |
| anything else | the login ended: "QR auth ended (status). Press 'a' to restart." (zh "扫码授权已结束（status）。按 'a' 重新开始。") |

Eight consecutive poll errors stop the login (the status line says so); closing the dialog ends it too. What is persisted is exactly the legacy payload: a `wechat` adapter (`wechat-2`, `wechat-3`, ... when taken) with `enabled: true` and `extra.bot_token`, or the new `bot_token` on the selected adapter - nothing else. A `base_url` extra on the adapter is honoured for both the QR request and the polls.

### WhatsApp

WhatsApp needs no token: create the adapter with a name only (`/whatsapp` or `/wa`, then `n`; the two optional extras are `store_dir` for the session database and `proxy`). Saving starts the adapter and opens its login QR right away - "Adapter \"name\" created — scan QR code to pair" (zh "适配器 \"name\" 已创建 — 扫码配对"). The QR itself comes from the running adapter once it has connected to WhatsApp, so the panel retries for a few seconds before it says "name is waiting for WhatsApp to emit the login QR - press q again in a moment"; `q` shows the login QR (or, once paired, the `wa.me` contact QR) at any time. Scan it with WhatsApp → Settings → Linked devices → Link a device.

### Nostr keys

Create the adapter with a name only: a blank **Private Key** generates one (the hint used to promise this without doing it), and blank **Relays** default to `wss://relay.damus.io,wss://nos.lol,wss://relay.nostr.band`; both are written to the adapter's `extra` (`private_key` as hex, `relays`), like the legacy panel did. After saving, the QR dialog shows the public key - title "Nostr — Public Key" (zh "Nostr — 公钥"), the QR encodes `nostr:<npub>`, the npub is listed under it - and the status line and toast carry the one-time message "Generated key for name — save this nsec: nsec…" (zh "已为 name 生成密钥 — 请保存此 nsec: nsec…"). The nsec is shown there and in the toast history only, never in the transcript; save it, it is not recoverable. From then on `q` shows the contact QR of the npub. An adapter created without a key (a pasted key is validated first) gets one through **Generate Nostr keys** (zh "生成 Nostr 密钥") on the nostr panel, which restarts the adapter and shows the same dialog.

### Signal daemon check

Signal adapters talk to a local [signal-cli-rest-api](https://github.com/bbernhard/signal-cli-rest-api) (`base_url`, default `http://127.0.0.1:8080`). The Signal form (`/signal`, then `n`) carries the legacy panel's daemon step: a **signal-cli Daemon** (zh "signal-cli 守护进程") status line that probes the `base_url` you entered - `GET /v1/about` with a 3 s deadline, off the UI thread - when the form opens and whenever you press `r` (**Re-check**, zh "重新检查"):

| Line | Meaning |
|------|---------|
| "Checking..." (zh "检查中...") | a probe is running |
| "✓ signal-cli-rest-api is reachable" (zh "✓ signal-cli-rest-api 可达") | the daemon answered (any status below 500 counts, so a reverse proxy's 404 still means it is up) |
| "✕ signal-cli-rest-api is NOT reachable" (zh "✕ signal-cli-rest-api 不可达") + "Press d to install via Docker, r to re-check" (zh "按 d 通过 Docker 安装，按 r 重新检查") | nothing answered; the probe error is shown under the hint |
| "Installing signal-cli-rest-api via Docker (this may take a minute)..." (zh "正在通过 Docker 安装 signal-cli-rest-api (可能需要一分钟)...") | `d` (**Install via Docker**, zh "通过 Docker 安装") is running |
| "docker was not found on PATH — install signal-cli-rest-api yourself, r to re-check" (zh "未在 PATH 中找到 docker — 请自行安装 signal-cli-rest-api，按 r 重新检查") | no `docker` executable on `PATH`: the install is not offered (`d` does nothing), start the daemon yourself and press `r` |

`d` runs exactly the legacy command under a 120 s limit - `docker run -d --name signal-cli-rest-api -p 8080:8080 -v signal-cli-config:/home/.local/share/signal-cli/ bbernhard/signal-cli-rest-api:latest` - records its combined output in the transcript, waits 3 s for the container's API and re-probes. The keys work when no text field has the focus (a field takes the letter as input); the buttons work from anywhere. The daemon result never blocks **Save & connect**: the adapter is saved and started either way, and its own start reports the daemon (health check against `/v1/health`), so you can configure the adapter first and bring the daemon up later.

## Slash Commands Over IM

The following slash commands are available in any connected IM channel - in daemon mode and in the interactive frontends (opentui `tui2` and the legacy Bubble Tea TUI) once the session has a bound adapter. Every frontend routes them through the same registry (`internal/im/slash_registry.go`), so the rules are identical:

| Command | Description |
|---------|-------------|
| `/listim` | List all IM adapters with status (online/muted/active) |
| `/muteim <name>` | Mute a specific adapter (cannot mute yourself) |
| `/muteall` | Mute all adapters except the one you're messaging from |
| `/muteself` | Mute the current adapter — stops all replies |
| `/restart` | Restart daemon (unmutes all — mute is in-memory) |
| `/refusals [forget <n> \| clear]` | List this session's refusal rules, end rule `<n>`, or end all of them (same subcommands as the TUI command) - see [Session refusal rules](session-refusal-rules.md) |
| `/help` | Show available commands |

- The sender gets a receipt on the channel for every command (result or error), and unknown commands get the registry's "Unknown command" reply instead of being run as a prompt.
- `/mode` to `bypass`/`autopilot` is refused over IM unless `im.remote_dangerous_commands: true` is set in the instance config (`.ggcode/ggcode.yaml` of the workspace) - a zero-confirmation privilege escalation from a chat window is never the default. In the interactive frontends the switch goes through the TUI's own mode path, so the header and status bar show the new mode.
- TUI-only commands (`/quit`, panel and picker commands) are not in the registry, so a remote sender gets the "Unknown command" reply and nothing runs; a remote `/quit` must never exit the terminal session.
- `/model <name>` and `/provider <vendor>` switch through the same path as the local picker (saved to config and persisted on the session); `/restart` in `tui2` execs a fresh process on the current session.

## LLM Tool: `im`

The agent can manage IM adapters and send messages via the `im` tool. This tool is available in all permission modes (always allowed, no confirmation needed).

### Actions

| Action | Parameters | Description |
|--------|-----------|-------------|
| `status` | — | List all adapters for the current workspace with health, platform, muted/disabled state, and channel info. Shows a warning if other instances have active channels. |
| `mute` | `adapter` | Mute an adapter: drops the connection, suppresses inbound/outbound. Binding stays active for fast restore. |
| `unmute` | `adapter` | Unmute: reconnects and resumes message flow. |
| `disable` | `adapter` | Disable an adapter: moves binding to disabled state, drops connection. |
| `enable` | `adapter` | Re-enable: moves binding back, reconnects. |
| `send` | `adapter`, `message`, `auto_start?` | Send a text message to the adapter's bound channel. |
| `send_file` | `adapter`, `path`, `caption?`, `auto_start?` | Push a local file to the bound channel (absolute path, ≤20MB). Image files (png/jpg/jpeg/gif/webp) are uploaded as preview-capable media; on adapters implementing the file channel (#3316 — telegram/qq/discord/matrix/slack) ANY file type is uploaded as a real downloadable file/document (caption rides the same message where the platform allows it, otherwise as a follow-up text). On other adapters non-image files are delivered as the file path text; wechat only carries public http(s) image URLs, so local files degrade to path text there. Message text that contains local image paths also triggers media upload automatically — no explicit call needed. |

### Send with `auto_start`

By default, `send` only works on active (unmuted + enabled + healthy) adapters. When `auto_start=true`:

1. Checks if other instances in the same workspace have active IM channels (via `InstanceDetect`). If so, refuses to start a competing connection — reports the conflict instead.
2. If no conflict: calls `unmute` or `enable` to activate the adapter.
3. Waits up to 15 seconds for the adapter to become healthy.
4. Sends the message via `SendDirect` (targets the specific adapter, not all bound channels).

```
{"action": "send", "adapter": "tg-bot", "message": "Deploy complete", "auto_start": true}
```

### Mute vs Disable

Both operations **drop the connection** (cancel adapter context + close sink). The difference:

| | `mute` | `disable` |
|---|--------|----------|
| Connection | Dropped | Dropped |
| Binding location | `currentBindings` (stays active) | `disabledBindings` (moved out) |
| UI shows | Muted badge | Removed from active list |
| Restore speed | Faster (unmute) | Slower (enable) |
| Persisted | No (in-memory) | Yes (`enabled: false` in the config; `E` writes `enabled: true` back) |

### Workspace Scope

All status/bindings are workspace-scoped: the tool only shows and operates on adapters bound to the current workspace's session.

### Binding Hot Watcher

The IM runtime includes a **binding hot watcher** (`binding_watcher.go`) that monitors `~/.ggcode/im-bindings.json` for changes by other ggcode instances. The watcher polls every 3 seconds and detects when another instance claims a binding (different `LastSessionID`). When this happens, the watcher auto-mutes the affected adapter to prevent conflicts. This ensures only one instance per session can actively use an IM channel. The watcher stops on `UnbindSession` and restarts on `BindSession` with the new session ID.

## Output modes

How much of a run reaches the IM channel is decided per adapter, by its output mode:

| Mode | Tool results | Compact round summary | Final LLM text |
|------|--------------|-----------------------|----------------|
| `verbose` (default) | every result, as it happens | - | yes |
| `quiet` | only **failed** results, as they happen | yes (the successful tools) | yes |
| `summary` | none | yes (every tool) | yes |

- The global default is `im.output_mode` in the config (`verbose`, `quiet` or `summary`).
- An adapter can override it with its own `im.adapters.<name>.output_mode` (same values); without the key the adapter inherits the global. A WeChat adapter with no explicit mode defaults to `summary` unless the global already asks for `quiet` or `summary`.
- In the `/im` panel the status line shows the global mode (`output: verbose (o)`) and the detail pane title the selected adapter's own mode (`· output: inherit (O)`); switching a mode toasts its description from the table above. `o` cycles the global mode (`verbose` → `quiet` → `summary`) and persists `im.output_mode`; `O` (shift+O) cycles the selected adapter's mode (`inherit` → `verbose` → `quiet` → `summary`) and persists its `output_mode`. Both apply at once - the next event is filtered by them.
- Filtering happens at delivery, so two adapters bound to the same round can sit in different modes and each gets what its mode promises. Long-running tool status lines, the prompt echo, approval requests, `ask_user` questions and run errors are not gated by the mode.

## Mute all / disable all

In the `/im` panel four keys act on every bound adapter at once (the legacy TUI's batch keys):

| Key | Action | Confirmation |
|-----|--------|---------------|
| `M` | mute every bound adapter: connections drop, bindings stay | yes (undo hint: `U`)
| `U` | unmute all - the undo of `M` | no, acts at once |
| `D` | disable every bound adapter: bindings move to disabled and the adapters are switched off in the config | yes (undo hint: `E`)
| `E` | enable all - the undo of `D` | no, acts at once |

Mute is runtime-only (not persisted; a restart recovers adapters unmuted) while disable also writes `enabled: false` to the config - only for adapters that have a binding, a configured adapter that was never bound is left alone. Each action saves the config at most once and the toast reports how many adapters changed ("Muted 3 adapters"). Lowercase `m` stays the per-adapter mute and `Ctrl+D` the per-adapter enable/disable toggle. The IM-side `/muteall` slash command (mute every other channel from a chat) still exists and is unchanged.

## Runtime Behavior

- IM adapters **auto-start** when the daemon launches, and when an interactive
  session (opentui `tui2` or the legacy Bubble Tea TUI) binds its session.
- Users send prompts from their IM client; ggcode responds directly in the chat.
- Both interactive frontends mirror the run to the bound channels with the same
  contract: the local prompt echo (skipping the channel a message came from),
  tool status for long-running tools, tool results by `im.output_mode`, one
  round summary per assistant turn, a user-facing error line when a run fails,
  the `[cron] firing` row, approval requests/results, and `ask_user` questions
  (an interactive card when the question has choices, text otherwise). Replying
  from IM while a questionnaire is open answers it — a partial answer moves to
  the next question — instead of starting a new turn.
- IM adapters can be enabled/disabled/muted at runtime without restarting — via slash commands, the TUI IM panel, or the `im` tool.
- Mute state is in-memory — daemon restart recovers all adapters unmuted. Disable is
  persisted: it writes `enabled: false` to the adapter's config entry (`im.adapters.<name>.enabled`),
  and enabling it again (`E` in the `/im` panel, or the per-adapter toggle) writes `enabled: true` back.
- Tool result delivery granularity is controlled by the output mode - the global
  `im.output_mode`, overridden per adapter by `im.adapters.<name>.output_mode`
  (see [Output modes](#output-modes)):
  - `verbose` (default) — full tool results
  - `quiet` — minimal output (only failed tool results) plus the compact summary
  - `summary` — summarized results (tool results are held back; the round
    summary carries the turn's text). WeChat adapters default to `summary`.
- Each instance registers itself under `<workspace>/.ggcode/instances/`. When
  another live instance shares the workspace, channels it owns are auto-muted so
  two instances never both answer the same channel.

## IM is the Room

When the process runs a [fleet of agents](./peer-agents.md) (the interactive
`ggcode` session with its Room), a chat bound to that process **is the Room for
you**: the bound chat and the terminal's Room composer are the same surface.
Nothing changes for a single-agent session or for the daemon - the mapping
below switches on the Room being there (the IM runtime feature-detects it), so
the single-agent relay described in [Runtime Behavior](#runtime-behavior) stays
byte-for-byte what it was.

**One account = one gateway.** The bot account belongs to the process, not to
one agent: every adapter bound to the process speaks for the whole fleet, and
one relay per process feeds them. A second adapter bound to the same process
sees the same Room (and the `[User] …` echo of a message you sent from the
first one, as today) - with one exception, below: a chat bound to a loaded
agent's session is that agent's own chat.

**What you see**

- Your messages appear in the Room as **your** posts (the Room log records them
  like a composer line), so the terminal shows them too. The chat you wrote in
  never gets them echoed back.
- Agents' Room posts (`room_say`, assignments, answers) arrive with a
  `name_role` prefix - `alice_dev: the tests pass`, `room_host: …` for the Room
  agent - **batched into one digest** like the round summaries: posts that land
  within about a second of each other go out as one message, so a short
  exchange is one line group instead of a storm.
- Join / leave / notice rows arrive as `[room] …` lines.
- A question an agent asks another (`peer_ask`) is marked `❓` and goes out at
  once, carrying its reply token: `❓ alice_dev: @bob_qa does the build pass? [reply_to=57]`.
- A post with image attachments (a paste in the terminal's Room composer, or
  your own photo below) shows one `[image]` marker per attachment on its line
  - the files stay on the host.
- **Photos attach to your post** the way the composer's paste does: a message
  with media on an adapter that fetches inbound images (Telegram, QQ,
  Discord, Feishu, Slack, WeCom) has them saved under the Room's attachments
  dir and carried by your Room post by path, so every seat the post wakes
  reads them as image input on that turn; the chat answers
  `📎 2 image(s) attached to your Room post`, and the other bound adapters
  see your message with its `[image]` markers. Limits are the Room's: 4 per
  message, 10 MB each, images only - a document, or an image the adapter
  only named by URL (nothing fetches it here), keeps its `[Attached …
  path/url: …]` line in the text and the chat says it was not attached. A
  decision word with a photo (`y` + image) is your post, never an approval
  answer.

**Mentions wake agents**, exactly as in the composer:

- a bare message reaches the **Room agent** when two or more agents exist (it
  answers, routes with an @mention, spawns or plans); with one agent it goes to
  that agent directly, as today's chat;
- `@name …` wakes that agent; `@all …` wakes everyone; `@room …` the Room agent.
  `/agents` lists the roster (`name · role · status`) and `/all <text>` is the
  shorthand that mentions every agent for you.
- The Room's other commands work from the chat too, on the host as in the
  terminal: `/room`, `/room close`, `/room setname <name>`, `/agent list`,
  `/agent close <name>`, `/agent spawn <role> --new` (a spawn from IM needs
  `--new` or `--session <id>` - the session picker exists only in the
  terminal), `/continue`; their answers are Room rows the chat relays, a
  refusal is a receipt. The process commands the IM registry does not know
  (`/webui`, `/share`...) run on the terminal's `home` agent the same way,
  while the registry's own set (`/help`, `/model`, `/config`, `/mode`,
  `/et`...) keeps its receipts; `/help` lists the Room commands while a Room
  is up.

**A loaded agent's own chat stays its own.** The agents [`/agent add`](./peer-agents.md)
loads bring their sessions - and with them the chats bound to those sessions. A
chat whose binding names a session a loaded agent runs is **that agent's
private chat**, not the Room: what you write there reaches that agent as
before the Room (its prompt, its answers, its round summaries), never as a
Room post - it needs no `@name`, and the Room's stream does not show it. Its
approvals come the legacy way in that chat (`Approve? … reply 1 allow · 2
always · 3 deny`), answered there; the Room's numbered actions are for the
Room. While nobody runs that session, the chat is nobody's here - a message on
it gets no answer and the binding is *owned by another session* in the panel.

Muting, unmuting, rebinding or unbinding it is done from **any** agent's IM
panel (`/im` on that agent, or the home's): the actions act on the process's
chats, and unmute keeps the agent as the owner. When the agent leaves (`x`,
`/agent close`, `/room close`) its chat leaves with it - the binding stays
recorded for that session, and the next ggcode run that loads the session
(a standalone `ggcode` in that directory, or the Room loading it again) owns
it again. A session that is deleted (empty at exit) takes its bindings'
ownership with it. Mute state is runtime-only, as everywhere.

**Answering a question.** Reply with `@asker <answer> [reply_to=N]`, copying the
token from the line: the reply is posted as the answer to that question
(threaded under it in every client) and the asker is mentioned so it wakes; a
mention is added for you when you leave it out. Without the token the same text
is a plain Room post - unless an agent asked you (`@human …`) in the last three
minutes: then a plain answer goes to that agent (`↳ 已转给 alice_dev`).

**Approvals are numbered actions.** When any agent needs one - home, a spawned
agent, the Room agent's own tools - the chat gets the request with the agent's
name and its number:

```
🔒 Approval required · alice_dev · dev · #1
   Write README.md

Reply 1 allow · a 1 always allow · n 1 deny
Pending: #1 alice_dev · #2 bob_qa
```

- `1` allows approval #1 - **that agent's** request, never another's; `n 1`
  denies it and `a 1` always allows it (`n 2` / `2 always` work in either order).
  Numbers are stable: `#2` stays `#2` after `#1` is resolved.
- The words that count as an approval reply are exactly `y` / `n` / `a` (also
  `yes` / `no` / `always`): they answer the **oldest** pending approval, so the
  single-agent habit still works. Anything else - `ok`, `好的`, `允许` - is a
  message, never a decision.
- A bare number is an approval reply only within two minutes of the last card;
  `n 1` / `1 always` always are. A number that names no pending approval
  answers `⚠ There is no approval #7 (2 pending)` with the list instead of
  posting.
- The outcome comes back naming the agent: `✅ Allowed: Write README.md —
  alice_dev`.
- The terminal shows the same request in that agent's panel (its `⚠` badge),
  and answering it on either side resolves it on both.

**Working and finished.** Agents' posts, questions (`❓`) and urgent lines are
relayed as they come; a turn that ends arrives as `[room] alice_dev finished`
(or `[room] alice_dev failed: <reason>`) with the next digest, so a long run is
not minutes of silence.

An `ask_user` questionnaire still works as before: replying from IM while one
is open answers it instead of starting a turn.

**Not relayed:** your own posts (the terminal shows them), tool calls and tool
results of agents that are not the home agent (open the agent's panel or the
WebUI for those), images (the Room gets `[Attached image from remote IM]` -
describe the picture in text), and the conversation guard's refusal (post or
`/continue` in the Room to reset it).

## Sharing Sessions

Share a session with an IM channel:

```bash
ggcode im share
```

This mirrors the agent's output to the IM channel, allowing remote monitoring and interaction.

For PrivateClaw, `ggcode im share` is a stub: open `/pc` in the TUI to create a
relay session and scan its invite QR on the phone (see
[PrivateClaw](./privateclaw.md)).
