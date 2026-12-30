# IM Platform Integration

Connect ggcode to chat platforms: send prompts and receive the agent's output from your chat client.

## Supported platforms

| Platform | `platform` key | Credentials (`extra` keys) |
|----------|---------------|----------------------------|
| QQ | `qq` | `app_id` (or `appid`), `app_secret` (or `appsecret`); the bot token is obtained from the QQ API |
| Telegram | `telegram` | `bot_token` (or `token`); optional `api_root`, `parse_mode` |
| Discord | `discord` | `token` |
| Slack | `slack` | `bot_token` (`xoxb-...`, Socket Mode), `app_token` (`xapp-...`) |
| Feishu (Lark) | `feishu` | `app_id`, `app_secret`; optional `domain`, `encrypt_key`, `verification_token`, `webhook_port` |
| DingTalk | `dingtalk` | `app_key`, `app_secret` |
| WeChat | `wechat` | `bot_token` (iLink QR login); optional `base_url` |
| WeCom | `wecom` | `bot_id`, `secret` |
| Mattermost | `mattermost` | `url`, `token` |
| Matrix | `matrix` | `homeserver`, `access_token`, `user_id` (or `GGCODE_IM_MATRIX_*`) |
| Signal | `signal` | `base_url` (signal-cli-rest-api, default `http://127.0.0.1:8080`), `account` |
| IRC | `irc` | `host`, `nick`, `channels` (comma-separated; `IRC_CHANNELS` fallback) |
| Nostr | `nostr` | `private_key` (generated when blank), `relays`; optional `proxy` |
| Twitch | `twitch` | `token`, `nick`, `channels`; optional `client_id` |
| WhatsApp | `whatsapp` | none (link-device QR); optional `store_dir`, `proxy` |
| PrivateClaw | `privateclaw` | none (relay invite); optional `relay_base_url` (or `relay_url`), `provider_label`, `session_ttl_ms`, `welcome_message` |

## Configuration

```bash
ggcode im config add                 # interactive wizard
ggcode im config add my-tg --platform telegram --extra bot_token=123456:ABC
ggcode im config add my-qq --platform qq --extra app_id=cli_xxx --extra app_secret=sss
ggcode im config add my-slack --platform slack --extra bot_token=xoxb-xxx --extra app_token=xapp-xxx
ggcode im list                       # configured adapters (ggcode im = overview with bindings)
ggcode im config show my-tg
ggcode im config remove my-tg
```

`--scope auto|global|instance` picks the file: `global` = `~/.ggcode/im.yaml`, `instance` = the workspace's instance config.

`/im` > **Edit** opens the adapter form (`ctrl+s` saves, `esc` cancels): platform fields, name, workspace, enabled switch, every other `extra` key under *Extra options* and `env.*` keys as `env.NAME` rows; *Add key* appends a row, env rows have a *Delete* button. Secret-looking values are never echoed (`•••• (leave blank to keep current)`): type to overwrite, leave blank to keep. Saving writes key by key through the config APIs (fields the form does not show, such as `targets`, `allow_from`, `transport`, survive), restarts the edited adapter and revives the other enabled adapters of this workspace that are not running; a disabled adapter is stopped and not started.

## Pairing from the TUI

`/im`, select an adapter, `q` (**Show QR**):

| Platform | QR | After scanning |
|----------|----|----------------|
| QQ | bot share link minted by the running adapter (workspace name as callback data) | add the bot in QQ and send it any message; the chat shows a 4-digit pairing code in the TUI |
| WhatsApp | link-device login QR from the running adapter | WhatsApp > Linked devices |
| Signal | device-link QR from the signal-cli REST API (`base_url`) | Signal > Settings > Linked devices > Link new device |
| Telegram, Discord, Slack, Feishu, DingTalk, WeCom, Matrix, Mattermost | the bot's contact link | open the chat, send `bind` |
| Nostr | the bot's npub (`nostr:npub...`) | DM the bot from a Nostr client |
| WeChat | none of its own: `a` starts the iLink QR login | scan with WeChat, confirm on the phone |

A configured QQ adapter is started on the way and its channel pre-bound (the official QQ bot API has no login step); an adapter bound in another workspace is not started from this seat. When a platform has nothing to show yet, the panel says what it needs (start the adapter, start the signal-cli REST API, wait for the login QR).

**The pairing code goes in the chat, not the composer.** When a channel asks to bind, the dialog shows the 4-digit code and waits for it from that chat; typing it into the composer is recognised (a transcript line says where to send it) and never reaches the model. `Esc` rejects the request; three rejects blacklist the channel for 15 minutes. The requester is answered in its channel: "The current pairing request has been rejected. Please re-initiate to continue." / "This channel has been blacklisted due to multiple rejections." (localized with the IM runtime's language).

## Platform logins from the TUI

| Platform | Flow |
|----------|------|
| WeChat | `/wechat`, `a` (**Scan QR to log in**): ggcode requests a QR from iLink (`get_bot_qrcode`), shows it and polls every 1.5 s - `wait` keeps polling, `scanned` shows "Scanned! Waiting for confirmation...", `confirmed` saves `bot_token` and starts the adapter, anything else ends the login ("QR auth ended (status). Press 'a' to restart."). Eight consecutive poll errors or closing the dialog ends it. Works with a selected WeChat adapter (gets the token) or none (creates `wechat`, `wechat-2`, ... with `enabled: true` and `extra.bot_token`); an adapter `base_url` is used for the QR request and the polls |
| WhatsApp | Create the adapter with a name only (`/whatsapp` or `/wa`, `n`; optional `store_dir`, `proxy`); saving starts it and opens the login QR ("Adapter \"name\" created - scan QR code to pair"); `q` shows the login QR or, once paired, the `wa.me` contact QR |
| Nostr | A blank **Private Key** generates one; blank **Relays** default to `wss://relay.damus.io,wss://nos.lol,wss://relay.nostr.band`; both are stored in `extra` (`private_key` hex, `relays`). The QR dialog shows the public key (`nostr:<npub>`); the one-time "Generated key for name - save this nsec: nsec..." appears in the status line and toast history only - save it, it is not recoverable. **Generate Nostr keys** on an existing keyless adapter restarts it and shows the same dialog |
| Signal | The form (`/signal`, `n`) probes the entered `base_url` (`GET /v1/about`, 3 s) when it opens and on `r` (**Re-check**): *signal-cli-rest-api is reachable* (any status below 500), *NOT reachable - Press d to install via Docker, r to re-check*, or *docker was not found on PATH* (`d` does nothing). `d` (**Install via Docker**) runs `docker run -d --name signal-cli-rest-api -p 8080:8080 -v signal-cli-config:/home/.local/share/signal-cli/ bbernhard/signal-cli-rest-api:latest` under a 120 s limit, records the output in the transcript and re-probes; Save & connect works regardless |

## Slash Commands Over IM

Available in any bound channel (daemon and interactive TUI), through one registry (`internal/im/slash_registry.go`):

| Command | Description |
|---------|-------------|
| `/help` | Available commands |
| `/listim`, `/muteim <name>`, `/muteall`, `/muteself` | List adapters; mute one (not yourself); mute all except the current; mute the current |
| `/restart` | Restart the daemon / exec a fresh TUI process (mute is in-memory, so everything unmutes) |
| `/model <name>`, `/provider <vendor>` | Switch as the local pickers do (persisted) |
| `/mode <supervised\|bypass>` | `bypass` is refused unless `im.remote_dangerous_commands: true` in the workspace instance config |
| `/config`, `/tools`, `/files`, `/diff` | Config view; registered tools; workspace files; working-tree diff |
| `/et [on\|off\|show\|setup\|login]` | Public WebUI tunnel control; the browser `login` needs the interactive TUI |
| `/agents`, `/all <text>`, `/nick` | Room roster and broadcast (see [IM is the Room](#im-is-the-room)); LAN chat identity |
| `/refusals [forget <n> \| clear]` | Refusal rules of the session - see [Session refusal rules](session-refusal-rules.md) |

Every command answers with a receipt; unknown commands get the "Unknown command" reply instead of running as a prompt. The TUI-only registry entries (`/stats`, `/status`, `/edit`, `/copy`, `/context`) answer that they need the terminal UI; panel and picker commands are not in the registry, so a remote `/quit` never exits the terminal session.

## LLM tool: `im`

Always allowed, no confirmation.

| Action | Parameters | Effect |
|--------|-----------|--------|
| `status` | - | Adapters of the current workspace with health, platform, muted/disabled state and channel info; warns when other instances have active channels |
| `mute` / `unmute` | `adapter` | Drop the connection and suppress traffic (binding stays active) / reconnect and resume |
| `disable` / `enable` | `adapter` | Move the binding to disabled, drop the connection (`enabled: false` persisted) / move it back and reconnect |
| `send` | `adapter`, `message`, `auto_start?` | Text to the adapter's bound channel |
| `send_file` | `adapter`, `path`, `caption?`, `auto_start?` | Local file (absolute path, up to 20 MB) to the bound channel: images (png/jpg/jpeg/gif/webp) as preview-capable media; any file type as a downloadable document on telegram / qq / discord / matrix / slack; the path as text on other adapters (WeChat carries only public http(s) image URLs). Message text containing local image paths also uploads them |

`auto_start=true` first refuses if another instance of the workspace has active IM channels, otherwise unmutes/enables the adapter, waits up to 15 s for health and sends via `SendDirect` to that adapter only. Status and bindings are workspace-scoped. A binding watcher polls `~/.ggcode/im-bindings.json` every 3 s and auto-mutes an adapter another instance claims (`LastSessionID` changed), so one session owns a channel at a time.

## Output modes

| Mode | Tool results | Compact round summary | Final LLM text |
|------|--------------|-----------------------|----------------|
| `verbose` (default) | every result, as it happens | - | yes |
| `quiet` | only failed results | yes (the successful tools) | yes |
| `summary` | none | yes (every tool) | yes |

`im.output_mode` is the global default; `im.adapters.<name>.output_mode` overrides it per adapter (WeChat adapters default to `summary`). In `/im`, `o` cycles the global mode and `O` the selected adapter's (`inherit` > `verbose` > `quiet` > `summary`); both persist and apply from the next event. Filtering happens at delivery; tool status lines, the prompt echo, approvals, `ask_user` questions and run errors are never gated.

## Mute all / disable all

`/im` batch keys: `M` mute every bound adapter (confirmation; bindings stay), `U` unmute all, `D` disable all (confirmation; bindings move to disabled, `enabled: false` written for adapters that have a binding), `E` enable all (`enabled: true` written back). Mute is runtime-only; disable persists. `m` stays the per-adapter mute, `Ctrl+D` the per-adapter enable/disable toggle.

## Runtime behavior

- Adapters auto-start with the daemon and when an interactive session binds; prompts from the chat go to the agent, answers come back in the chat.
- Runs are mirrored to the bound channels: prompt echo (skipping the originating channel), tool status for long-running tools, tool results by output mode, one round summary per assistant turn, a user-facing error line on failure, the `[cron] firing` row, approval requests/results and `ask_user` questions (a card when there are choices, text otherwise). Replying from IM while a questionnaire is open answers it (a partial answer moves to the next question).
- Enable, disable and mute work at runtime (slash commands, `/im`, the `im` tool); mute is in-memory, disable persists.
- Each instance registers under `<workspace>/.ggcode/instances/`; channels owned by another live instance of the same workspace are auto-muted.
- `ggcode im share` is a stub: a phone relay session is created with `/pc` ([PrivateClaw](privateclaw.md)), the mobile tunnel with `/share` ([Mobile](mobile.md)).

## IM is the Room

With a [fleet of agents](peer-agents.md) a chat bound to the process **is the Room**: the chat and the terminal's Room composer are the same surface (single-agent sessions and the daemon are unchanged).

- **One account = one gateway**: every adapter bound to the process speaks for the whole fleet; a chat bound to a session that a loaded agent runs stays that agent's own chat.
- **Posts**: your messages become Room posts; agents' posts arrive with a `name_role` prefix, batched into digests; join / leave / notice rows as `[room] ...`; `peer_ask` questions at once with their reply token (`❓ alice_dev: @bob_qa ... [reply_to=57]`).
- **Mentions**: a bare message reaches the Room agent (or the only agent), `@name` that agent, `@all` everyone, `@room` the Room agent; `/agents` lists the roster, `/all <text>` broadcasts. Room commands work from the chat (`/room`, `/room close`, `/room setname <name>`, `/agent list`, `/agent close <name>`, `/agent spawn <role> --new`, `/continue`); a spawn needs `--new` or `--session <id>` (the session picker is terminal-only).
- **Answers**: `@asker <answer> [reply_to=N]` with the token from the question line; without a token it is a plain post, unless an agent asked you (`@human ...`) in the last three minutes.
- **Approvals** are numbered per agent (`🔒 Approval required · <agent> · <role> · #N`): `1` allows #1, `n 1` denies, `a 1` always allows; `y` / `n` / `a` (`yes` / `no` / `always`) answer the oldest pending approval, anything else is a message; a bare number counts only within two minutes of the last card, an unknown one answers `⚠ There is no approval #7 (2 pending)`. The terminal shows the same request; answering on either side resolves both.
- **Turns** end as `[room] <agent> finished` (or `failed: <reason>`); open `ask_user` questionnaires are still answered from IM.
- **Not relayed**: your own posts, tool calls and results of non-home agents (their panel or the WebUI), images (`[Attached image from remote IM]`), the conversation guard's refusal (post or `/continue` in the Room).

Frames, actions and replay: [Multi-Agent Room](peer-agents.md#other-surfaces). Mute, rebind and unbind work from any agent's `/im` panel; a chat whose agent leaves keeps its binding for the next run that loads that session.
