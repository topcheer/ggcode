# ggcode Mobile

iOS and Android app (Flutter, `mobile/flutter/`) to monitor and interact with ggcode sessions on the go.

## Overview

ggcode Mobile connects to your desktop or CLI ggcode instance through a relay server, giving you remote access to your agent from anywhere.

## Installation

| Platform | Source |
|----------|--------|
| iOS | [App Store](https://apps.apple.com/us/app/ggcode-mobile/id6770855612) / [TestFlight](https://testflight.apple.com/join/J34wVD6p) |
| Android | [Google Play](https://play.google.com/store/apps/details?id=gg.ai.ggcode.mobile) |

## Pairing

Start a share on the host and scan its QR code with the app:

- TUI: `/share` shows the invite (connect URL + QR) in a dialog. Running `/share` again while the share is live re-shows that invite without starting a new relay session, so a phone that already paired stays connected; the dialog's stop action ends the share.
- Desktop: **Share Session** (`⌘⇧S`).
- WebUI: the sidebar's *Share* entry.

Or type / paste the connect URL on the app's **Connect** screen.

## Features

### Chat & interaction

- **Chat** - send prompts and receive responses from your agent; streaming of text and reasoning; tool calls with their results
- **Session resume** - sessions survive disconnects and app restarts; switch between the workspace's sessions
- **Mode switching** - change the permission mode (`supervised` / `bypass`)

### Remote control

- **Tool approvals** - approve or deny tool call requests remotely
- **Code review** - review diffs and code changes on the phone
- **ask_user responses** - answer structured questions; the questionnaire sheet is blocking (only Cancel or Submit closes it)
- **Interrupt** - cancel a running agent

### Notifications

Room events (mentions, urgent posts, approvals, finished or closed agents) arrive as `notification` frames and show as in-app banners with a badge on the Room tab. OS-level push notifications are not wired yet; a relay with APNs / FCM can key on `type == "notification"` for a remote push.

### Connecting and input

- The composer is multi-line (up to 6 lines): `Enter` inserts a newline, the send button sends. While the agent runs, **Send** appears next to **Stop** once the composer has a draft.
- The full-screen connecting view has a **Cancel** button; a relay sync that makes no progress is abandoned after 60s and returns to **Connect** with the reason (for example an expired share).
- Expand/collapse, the send/stop button, the approval card and the Connect-to-Chat switch are animated; the OS "reduce motion" setting disables them.
- The app detects the OS locale and keeps a language preference.

### Joining a share mid-session

- **Bounded history on join**: when the phone joins a share whose relay buffer is empty, the host replays only the newest events - at most 200 events and 256 KiB (`tunnel.DefaultJoinReplayMaxEvents` / `DefaultJoinReplayMaxBytes`). A share started from the TUI also seeds the conversation from the terminal transcript (newest user / assistant / reasoning / system / error rows within the same budget). The newest event is always delivered even if it alone exceeds the budget.
- **Tool output is omitted from the replay**: a `tool_result` keeps its `tool_id`, name, error flag and a one-line summary; `tool_call` arguments are cut to 200 characters. The full output stays in the terminal.
- **Sub-agent and teammate panels** are mirrored while the share is active (spawn, status, text and reasoning progress, tool calls cut to 200 characters); completion arrives as one line of at most 240 characters with share credentials redacted.
- **System lines** from the terminal reach the phone too; share and WebUI URLs in them are redacted (`auth_ticket`, `renew_token`, `kx_pub`, `#token` become `<redacted>`).

## Room and agents

When the host runs a peer-agents fleet ([Multi-Agent Room](peer-agents.md)), the share carries the **Room** to the phone: a second tab next to Chat with the Room stream, a composer that posts as the human, the agents list with status / model / workspace and unread / approval badges, per-agent approval cards, a board digest and a spawn sheet with the session picker. Tapping an agent opens its panel (live transcript, a Reply box bound to that agent, close with confirmation).

- A post that starts with `/` is a **command for the host**, never a message the Room host LLM reads: the fleet's commands run on the fleet, every other slash on the terminal's `home` agent, whose answer comes back as a Room notice row (tokens redacted). A spawn from the phone needs `--new` or `--session <id>` (the session picker exists only in the terminal).
- Answering a Room question uses `@asker <answer> [reply_to=N]`; approvals are numbered per agent (`1` allows #1, `n 1` denies) - the same contract as [IM](im-integration.md#im-is-the-room).
- The Room is opt-in on the wire: the host relays no fleet frame until the app sends a fleet action; a fleet-aware app sends `fleet_resume{cursor}` after the relay's `connected` notice and receives the roster, the Room messages and per-agent ring pages after its cursor, the board digest and `fleet_replay_done{cursor}` (newest 200 Room messages, 100 ring items per agent; dedupe live frames by `(type, agent, cursor)`).

The frames and actions (`room_post`, `agent_spawn`, `agent_status`, `agent_text`, `board_update`, `fleet_focus`, `room_meta`, `agent_approval`, `notification`, `fleet_ack`, `error`; `room_mode`, `prompt`, `approve` / `reject`, `session_search`, `agent_spawn`, `agent_close`, `fleet_resume`) are the WebUI's, documented in [Multi-Agent Room](peer-agents.md#client-events) and [WebUI](webui.md#fleet-console-multi-agent-room); on the phone the cursor sits inside `data`. Host side: `internal/tunnel/broker_fleet.go` (`tunnel.FleetSource`, wired in `cmd/ggcode/fleet_tunnel_hooks.go`); app side: `mobile/flutter/lib/features/room/`.

## How tunneling works

```
ggcode instance (desktop/CLI)
    | tunnel broker (WebSocket, event persistence)
Relay server (ggcode-relay)
    | WebSocket (encrypted)
ggcode Mobile app
```

1. The host runs a tunnel broker that records agent events.
2. Events are sent to the relay over WebSocket with backpressure.
3. The app connects to the relay and receives events in real time.
4. On reconnect, historical events are replayed for continuity.

### Relay vs P2P (the status pill)

After the relay connection is up, the host tries to upgrade to a direct WebRTC DataChannel (signalling through the relay). The chat screen's status pill shows the path: **Relay** (cloud icon) or **P2P** (lightning icon; the relay stays connected for signalling and as fallback). Until the app has sent something on the channel, every event is also sent over the relay and the app de-duplicates by event id; a silently dead channel is detected through missed keepalives and the host falls back to relay-only. A permanent Relay pill means direct connectivity is not possible on your networks. Details: `docs/design/p2p-direct-connection.md`.

## Security

- **End-to-end encrypted** between the device and the ggcode instance; a connect URL's `auth_ticket` admits one phone (a second device gets `401`).
- **Relay persistence** - the relay stores encrypted event data in SQLite for replay; events are deduplicated by event id.
- **Pairing keys** - device-specific and revocable at any time.
- **Session-scoped** - each room is keyed by workspace, preventing cross-project data leakage.

## Testing the app itself

The `mobile_device` tool drives iOS simulators through idb (auto-installed on first use) and Android through `adb`; see [Driving simulators with `mobile_device`](mobile-device-tool.md).

`cmd/ggcode/room_e2e_pty_test.go` (`TestRoomShareE2E`, opt-in) runs the whole chain with nothing faked: the real relay locally, the real TUI binary on a pty (`/share`, then `/agent spawn reviewer`), and the real Flutter app on a simulator posting a marker into the Room:

```sh
(cd ggcode-relay && PORT=18080 ./run-local.sh) &          # the real relay, share secret defaulted for local runs
GGCODE_E2E_ROOM=1 GGCODE_SHARE_RELAY_URL=ws://127.0.0.1:18080 \
GGCODE_E2E_URL_OUT=/tmp/share-url.txt \
go test -tags goolm ./cmd/ggcode -run TestRoomShareE2E -v -timeout 35m &
# once /tmp/share-url.txt exists, build the app for a simulator with the share baked in:
flutter build ios --simulator --debug \
  --dart-define="E2E_CONNECT_URL=$(cat /tmp/share-url.txt)" \
  --dart-define=E2E_ROOM_POST=e2e-phone-ping
```

`E2E_CONNECT_URL` and `E2E_ROOM_POST` are test-build hooks only (a production build never defines them). The TUI runs with a copy of `GGCODE_E2E_HOME/.ggcode` in a throwaway workspace, so no real session or Room state is touched.
