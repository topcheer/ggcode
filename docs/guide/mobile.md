# ggcode Mobile

iOS and Android app to monitor and interact with ggcode sessions on the go.

## Overview

ggcode Mobile connects to your desktop or CLI ggcode instance via a relay server, giving you remote access to your agent from anywhere.

## Installation

| Platform | Source |
|----------|--------|
| iOS | [App Store](https://apps.apple.com/us/app/ggcode-mobile/id6770855612) · [TestFlight](https://testflight.apple.com/join/J34wVD6p) |
| Android | [Google Play](https://play.google.com/store/apps/details?id=gg.ai.ggcode.mobile) |

## Pairing

Pair your mobile device by scanning a QR code generated from either:

- The desktop app (Settings → Pair Mobile)
- The CLI:

```bash
ggcode mobile pair
```

Scan the QR code with the ggcode Mobile app to complete pairing.

In the terminal frontend, `/share` shows the same invite as a QR code in the dialog. Running `/share` again while the share is live re-shows that invite (status line: "Refreshing share invite") without starting a new relay session, so a phone that already paired stays connected; the dialog's stop action ends the share.

## Features

### Chat & Interaction
- **Chat** — send prompts and receive responses from your ggcode agent
- **Streaming** — real-time streaming of text and reasoning
- **Tool visualization** — view tool calls and their results
- **Session resume** — sessions survive disconnects and app restarts

### Remote Control
- **Tool approvals** — approve or deny tool call requests remotely
- **Code review** — review diffs and code changes directly on your phone
- **ask_user responses** — answer structured questions from the agent
- **Interrupt** — cancel a running agent from your phone

### Session Management
- **Multi-session** — switch between multiple sessions
- **Mode switching** — change permission mode (supervised/bypass; auto/autopilot accepted as legacy aliases)
- **Language sync** — interface language follows desktop setting
- **Notifications** — receive push alerts for task completions, errors, and review requests

### Input and motion (v1.3.297)

- The composer is multi-line (up to 6 lines): `Enter` inserts a newline, send with the send button; long prompts no longer need a single line.
- The system back gesture closes the QR scanner instead of leaving the app.
- **Connect** is the primary action and stays disabled until a URL is entered (or pair with **Scan QR Code**).
- Expand/collapse (tool results, code blocks, reasoning, subagent cards, workspace groups), the send/stop button, the scroll-to-latest button, the approval card and the Connect → Chat switch are animated; the OS "reduce motion" setting disables the ambient pulses and the transitions.
- Approving, denying, copying and submitting a questionnaire give haptic feedback.
- **Clear all cached data** (workspace sheet) now also drops the persisted selection: previously the stale `selected_session_id` was restored on the next launch and the app opened on a "cached historical session" that no longer existed, with no way back to the Connect screen. After clearing, the next launch starts on **Connect**.

### Connecting, cancelling and sheets (v1.3.298)

- The full-screen progress view ("Connecting…" / "Syncing with relay") has a **Cancel** button, so a host that never answers can no longer trap you on it. Cancelling keeps the URL in the form, and an immediate retry starts a fresh attempt.
- A relay sync that makes no progress is flagged as stalled after 30s and abandoned after another 30s: the app returns to **Connect** with an error ("The host did not send session data…"), e.g. when the share has expired. A handshake that never completes is bounded by a timeout as well.
- The workspace sheet's drag handle is a real **Dismiss** control: tap it (or the scrim) to close the sheet; screen readers and UI automation get the same action.
- While the agent is running you can still send: once the composer has a draft, **Send** appears next to **Stop** (an empty draft keeps Stop only).

### Joining a terminal (tui2) share mid-session

- **Bounded history on join**: when the phone joins a share whose relay buffer is empty, the host replays only the newest events of the projection — at most 200 events and 256 KiB in total (`tunnel.DefaultJoinReplayMaxEvents` / `DefaultJoinReplayMaxBytes`) — instead of every event since the share started. A share started from the opentui terminal (tui2) additionally seeds the conversation from the terminal transcript: the newest user / assistant / reasoning / system / error rows within the same budget (tool, sub-agent, image, shell and LAN chat rows are not part of it). The newest event is always delivered even if it alone exceeds the budget. Live events and a reconnecting phone whose relay history still matches are unaffected.
- **Tool output is omitted from the replay**: a `tool_result` keeps its `tool_id`, name, error flag and one-line summary but no body; `tool_call` arguments are cut to 200 characters. The full output stays in the terminal.
- **Sub-agent and teammate panels**: delegation from the terminal is mirrored while the share is active — spawn, status (current tool), text and reasoning progress, tool calls (arguments cut to 200 characters) — and completion arrives as a single line of at most 240 characters (whitespace-collapsed, share credentials redacted, never empty: an agent that ends without a final text reports its status instead). Full result bodies never go to the phone; the terminal keeps them.
- **System lines**: durable system rows written by the terminal reach the phone too, including `/model switched …` and `session switched …` (shown as toasts in the terminal, never as transcript rows). A share URL or WebUI URL in such a line is redacted before it leaves the host: the values of `auth_ticket`, `renew_token`, `kx_pub` and `#token` are replaced by `<redacted>`, so the phone never receives the terminal's own credentials.

### Testing the app itself

The `mobile_device` tool drives iOS simulators through idb (auto-installed on
first use) and Android through `adb`; see [Driving simulators with
`mobile_device`](mobile-device-tool.md) for coordinates, element refs and the
paste-based text input that works with CJK keyboards.

## How Tunneling Works

```
ggcode instance (desktop/CLI)
    ↓ tunnel broker (WebSocket, event persistence)
Relay server
    ↓ WebSocket (encrypted)
ggcode Mobile app
```

1. The desktop/CLI instance runs a **tunnel broker** that records agent events
2. Events are sent to the relay server via WebSocket with backpressure
3. The mobile app connects to the relay and receives events in real-time
4. On reconnect, historical events are replayed for continuity

### Relay vs P2P (the status pill)

After the relay connection is up, the host automatically tries to upgrade to a
direct WebRTC DataChannel (signalling goes through the relay). The chat screen's
status pill shows which path the app is currently using:

- **Relay** (cloud icon) — events arrive over the relay WebSocket.
- **P2P** (lightning icon) — events arrive over the DataChannel; the relay stays
  connected for signalling and as the fallback path.

The host never trusts the DataChannel on its own: until the app has sent
something on it (newer app builds answer a keepalive ping right away), every
event is also sent over the relay and the app de-duplicates by event id. If the
channel dies silently (app backgrounded, network path lost), the host detects
the missed keepalives, falls back to relay-only and retries later — the pill may
flip between P2P and Relay during that recovery, but no messages are lost. If
the pill shows Relay permanently, direct connectivity is simply not possible on
your networks (symmetric NAT / cellular without TURN) and the relay path is
used. Details: `docs/design/p2p-direct-connection.md`.

## Security

- **End-to-end encrypted** — your data is encrypted between your device and your ggcode instance
- **Relay persistence** — the relay stores encrypted event data in SQLite for session replay; events are deduplicated by event ID to prevent history bloat
- **Pairing keys** — device-specific and revocable at any time
- **Session-scoped** — each room is keyed by workspace, preventing cross-project data leakage
