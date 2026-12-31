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

In the terminal frontend, `/share` shows the same invite as a QR code in the dialog. Running `/share` again while the share is live re-shows that invite (status line: "Refreshing share invite") without starting a new relay session, so a phone that already paired stays connected; the dialog's stop action ends the share. Once the phone has scanned the code and joined, the terminal lands a "Mobile connected" system row and the QR dialog closes on its own - the code was used, and the share itself keeps running (the sidebar's "Mobile Connection" row and `/share stop` remain available).

## Features

### Chat & Interaction
- **Chat** — send prompts and receive responses from your ggcode agent
- **Streaming** — real-time streaming of text and reasoning
- **Tool visualization** — view tool calls and their results
- **Session resume** — sessions survive disconnects and app restarts

### Remote Control
- **Tool approvals** — approve or deny tool call requests remotely
- **Code review** — review diffs and code changes directly on your phone
- **ask_user responses** — answer structured questions from the agent; the questionnaire sheet is blocking: tapping outside it or pressing the system back button does nothing, only Cancel or Submit closes it
- **Interrupt** — cancel a running agent from your phone

### Session Management
- **Multi-session** — switch between multiple sessions
- **Mode switching** — change permission mode (supervised/bypass; auto/autopilot accepted as legacy aliases)
- **Language sync** — interface language follows desktop setting
- **Notifications** — receive push alerts for task completions, errors, and review requests

### Room and agents (peer agents)
- **Room and agents** — once the host runs a peer-agents fleet the app has a second tab next to Chat: the **Room** (stream, compose as the human, the agents with status and badges, approval cards, the board digest, a spawn sheet), and tapping an agent opens its panel (live transcript, Reply, close). The host side is pinned by broker tests (roster, Room stream, per-agent panels, approval cards, spawn, pushes); the app side by `mobile/flutter/test` (frame decoding and the Room state, the folded transcript, the Room screen and the shell's tab). The wire contract is in [Room and agents](#room-and-agents).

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

#### End to end: a real share and a real phone

`cmd/ggcode/room_e2e_pty_test.go` (`TestRoomShareE2E`, opt-in) runs the whole
chain with nothing faked: it starts the **real relay** locally, drives the
**real TUI binary** on a pty (`/share`, then `/agent spawn reviewer`), prints
the connect URL, and passes once the **real Flutter app** on a simulator has
posted the marker into the Room and the TUI shows it:

```sh
(cd ggcode-relay && PORT=18080 ./run-local.sh) &          # the real relay, share v2 enabled
GGCODE_E2E_ROOM=1 GGCODE_SHARE_RELAY_URL=ws://127.0.0.1:18080 \
GGCODE_E2E_URL_OUT=/tmp/share-url.txt \
go test -tags goolm ./cmd/ggcode -run TestRoomShareE2E -v -timeout 35m &
# once /tmp/share-url.txt exists, build the app for a simulator with the
# share baked in and launch it:
flutter build ios --simulator --debug \
  --dart-define="E2E_CONNECT_URL=$(cat /tmp/share-url.txt)" \
  --dart-define=E2E_ROOM_POST=e2e-phone-ping
```

`E2E_CONNECT_URL` and `E2E_ROOM_POST` are test-build hooks only (a production
build never defines them): the first connects on launch instead of waiting
for the QR, the second posts its text to the Room once the roster is in, so a
headless simulator - where taps may not work - still exercises the real UI
path. The TUI runs with a copy of `GGCODE_E2E_HOME/.ggcode` (default: your
own) in a throwaway workspace, so no real session or Room state is touched.
Two things the run teaches: a connect URL's `auth_ticket` admits **one**
phone (a second device gets `401`, or a `Share key exchange is still pending`
if it joins while the first is still on), and the TUI's composer only takes
keys on a pty after the focus is cycled to it (the harness Tabs until a probe
rune lands in it).

## Room and agents

When the host runs a peer-agents fleet ([Multi-Agent Room](peer-agents.md)),
the share carries the **Room** to the phone: a Room tab (stream + compose as
the human, agents list with status / model / workspace), a panel per agent
(live transcript, Reply box bound to that agent, status card, back button),
per-agent approval cards, pushes, and a spawn sheet with the session picker.
A post that starts with `/` is a **command for the host**, never a message the
Room host LLM reads: the fleet's commands run on the fleet, every other slash
on the terminal's `home` agent, whose answer comes back as a Room notice row
(tokens redacted); a refused command (`/agent spawn` needs `--new` or
`--session <id>` from the phone - the session picker exists only in the
terminal) answers with the `room_post` error. A spawn from the phone brings
up the Room host like one from the terminal, the browser or the desktop.
**Status: shipped on both sides** - the broker (`internal/tunnel/broker_fleet.go`,
pinned by `broker_fleet_test.go`) and the Flutter app (`lib/core/models/fleet.dart`
+ `lib/core/providers/fleet_provider.dart` for the state and the actions,
`lib/features/room/` for the screens, `ConnectedShell` in `main.dart` for the
Chat / Room tabs). This section is the contract both halves follow.

Everything travels over the existing gateway socket as `GatewayMessage` frames
(`type`, `stream_id`, `event_id`, `data`). The fleet's events are the WebUI's
(see "Client events" in the Room guide); on the phone the cursor and the time
of the cursor-bearing kinds sit **inside `data`** (`cursor`, `at`), because the
relay re-encodes the envelope from its own struct and would drop them next to
`type`. A ring sequence starts at `0`, so `agent_text` frames carry `cursor`
even when it is `0`.

### Frames the app renders

| `type` | `stream_id` | `data` | Renders as |
|---------|-------------|--------|------------|
| `room_post` | `room` | `cursor`, `at`, `from`, `kind`, `text`, `mentions`, `in_reply_to`, `task`, `urgent` | a row of the Room stream (human, agent, system) |
| `agent_spawn` | agent | `name`, `role`, `model`, `workspace`, `session_id`, `charter`, `spawned_by`, `home`, `status` | an agents-list row (replace the roster with them) |
| `agent_status` | agent | `status` (`closed` = left), `reason`, `inflight`, `unread`, `approvals`, `model`, `workspace`, `role` | the status card, badges; `closed` removes the row |
| `agent_text` | agent | `cursor`, `at`, `kind`, `text`, `tool`, `tool_id`, `is_error` | a transcript item of that agent's panel |
| `board_update` | `board` | `reason`, `plans[]` | the Board tab |
| `fleet_focus` | `focus` | `agent` (`""` = the Room view) | which panel the human looks at (mirrors the desktop) |
| `room_meta` | `room` | `name`, `on`, `gen`; `reset` + `floor` on the close itself | the title `Room · name` and the Room mode button; on `reset` (or a `gen` the phone has not seen) the old stream goes - on the reset every message up to `floor`, since the closing notice may have arrived first |
| `agent_approval` | agent | `agent`, `id`, `tool_name`, `input`; `resolved: true` + `decision` when it ended | the per-agent approval card; a resolved card is dismissed |
| `notification` | agent | `kind` (`mention` / `urgent` / `approval` / `done` / `left`), `agent`, `text`, `id` (approval), `cursor` (Room) | a local / push notification (below) |
| `fleet_replay_done` | - | `cursor` | the end of a replay; the cursor to resume from next time |
| `session_search_result` | - | `query`, `request_id` (echoed from the action), `sessions[]` (`session_id`, `title`, `workspace`, `updated`, `snippet`), `count` | the session picker's list |
| `fleet_ack` | agent | `action`, `agent`, `id`, `cursor`, `workspace`, `pending`, `note` | the acknowledgement of an action |
| `error` | - | `message`, `code`, `agent` | the refusal of an action |

The legacy `approval_request` / `approval_result` frames (the home agent's
dialog) keep their shape; the request now also takes the push path.

### Actions the app sends

Every action is a `GatewayMessage` with `type` and `data`; the broker validates
the agent against the roster and answers `fleet_ack` or `error` on the spot
(`code`: `fleet_unavailable` - the host has no Room, `unknown_agent`,
`invalid_action`, `not_pending`, `spawn_failed`, `feature_unavailable`).

- `{"type":"room_post","data":{"text":"...","agent":"name"}}` - the compose box.
  Posted to the Room **as the human**; with `agent` the text becomes an
  `@name` mention unless it already is one, so the Room's own routing wakes that
  agent and the post stays in the log for everyone. Answered with
  `fleet_ack{action:"room_post", agent, cursor}`; the `room_post` event itself
  reaches the sender like every other subscriber. Posts are capped at 8192
  characters.
- `{"type":"fleet_focus","data":{"agent":"name"}}` - tapping an agent. Every
  client gets the `fleet_focus` event; the phone then receives that agent's
  newest transcript page (`agent_text`, 100 items) and its live text.
  `"room"` (or `""`) is the back button. Answered with `fleet_ack{action:"fleet_focus", agent}`.
- `{"type":"room_mode","data":{"on":true|false}}` - the app bar's Room mode
  button: on is the TUI's `/room` (the Room host and home both in the Room);
  off is `/room close` - the phone asks first, the Room's persisted state is
  deleted. `{"type":"room_mode","data":{"name":"nova"}}` is the rename box
  (`/room setname`). Answered with `fleet_ack{action:"room_mode", note}`; the
  `room_meta` event reaches every client.
- `{"type":"prompt","data":{"agent":"name","text":"...","message_id":"user-..."}}` -
  the panel's Reply box: the text goes to that agent **directly** (the
  `/agent <name>` path, not through the Room). Answered with
  `fleet_ack{action:"prompt", agent}` and, for a `user-` message id, the usual
  `server_ack`.
- `{"type":"approve","data":{"agent":"name","id":"..."}}` and `reject` - the
  approval cards. The decision is applied to **that agent's** pending approval
  only: an id that belongs to another agent's card is refused (`not_pending`)
  before the host is asked. Answered with `fleet_ack{action, agent, id}`; the
  host announces the outcome with `agent_approval{resolved:true, decision}`.
  Without the host's approval seam only the home agent is reachable (through
  the legacy `approval_response` path); others answer `feature_unavailable`.
- `{"type":"session_search","data":{"query":"login","workspace":"app","limit":20}}` -
  the spawn sheet's session picker: keyword search (ANDed) over the persisted
  sessions of **every workspace**, title hits first, then transcript hits, then
  (no query) the most recently updated; child runs (branches, sub-agent and
  teammate sessions) are hidden. Answered with `session_search_result`
  (default 20 rows, max 100).
- `{"type":"agent_spawn","data":{"role":"dev","charter":"...","workspace":"...","model":"...","session_id":"...","name":"..."}}` -
  the spawn sheet. `role` (lowercase, doubles as the default name) and
  `charter` are required; `session_id` picks the session the newcomer loads
  (take it from the picker and pass that session's `workspace`, or omit both
  for a fresh worktree). The agent is built off the relay goroutine; the answer
  is `fleet_ack{action:"agent_spawn", agent, workspace}` or
  `error{code:"spawn_failed"}` with the host's reason (unknown session,
  duplicate name, build failure). Its `agent_spawn` / `agent_status` events
  follow through the stream. The phone spawns at most 8 agents: with a full
  roster the answer is `error{code:"invalid_action"}` before anything is built.
- `{"type":"agent_close","data":{"agent":"name","force":false}}` - close an
  agent. A **working** agent is not closed by `force:false`: the host answers
  `fleet_ack{pending:true, note:"working - resend with force:true to cancel its
  run"}` (show it as the confirmation step); `force:true` cancels its run and
  closes it. The home agent never closes. The `agent_status{status:"closed"}`
  event removes the row.
- `{"type":"fleet_resume","data":{"cursor":"room=12;alice=40"}}` - the cursor
  replay (below).

### (Re)connect and replay

The Room is **opt-in**: the host relays no fleet frame until the client sent a
fleet action, so an app without the Room tab is never pushed into a reconnect
(fleet frames would look like a gap in its event ids). A fleet-aware app sends
`fleet_resume{cursor}` right after the relay's `connected` notice, with the
cursor it saw last (`""` on a fresh install). The host answers with the
roster, the Room messages after the cursor, each agent's ring items after its
cursor, the board digest (`reason: replay`), the current focus and
`fleet_replay_done{cursor: <the host's cursor when the page was built>}` - store
that cursor for the next resume. Pages are the newest 200 Room messages and 100
ring items per agent. The relay consumes `resume_hello`, so the fleet cursor
cannot ride the connect handshake.

Delivery is at-least-once: live events that arrive meanwhile may duplicate
replayed ones - dedupe by (`type`, `agent`, `cursor`). A per-agent cursor of `0`
means "nothing seen" (the whole page replays). Live `room_post` / `agent_text`
frames carry their cursor too (the host feeds the whole `peers.FleetEvent`
through `PushFleetFrame`), so the app can advance its cursor from them as
well; the tunnel's own `last_event_id` replay still carries the recorded
frames.

### Pushes: what becomes a notification

Only five things produce a `notification` frame, each carrying the agent's
name (`agent`, also the `stream_id`) and a one-line `text` (at most 160
characters):

| `kind` | When | Extra fields |
|--------|------|--------------|
| `mention` | an agent's Room post whose `mentions` include `human` | `cursor` (the Room message id) |
| `urgent` | a Room post flagged `urgent` | `cursor` |
| `approval` | an approval is waiting: `agent_approval`, or the home agent's legacy `approval_request` | `id` (the approval id) |
| `done` | an agent that was working went idle (its last line is the text) | `cursor` of that line when it is a Room post |
| `left` | an agent closed or failed (`failed: <reason>` is the text) | - |

Everything else stays in the stream: a plain agent post, the human's own posts
(even urgent ones), system rows, agent text, board and roster updates.
Notifications are never recorded for replay, so a reconnecting phone is not
re-notified about old events (the stream still carries them). The app shows a
`notification` frame as an in-app banner (with a *Room* action when the Chat
tab is the one shown) and counts it toward the Room tab's badge; OS-level
notifications are not wired yet, and a relay with APNs / FCM can key on
`type == "notification"` for a remote push.

### What the app does with it

- **Tabs.** The connected app is a two-destination shell, Chat and Room (both
  kept alive, so a draft or a scroll position survives the switch). The Room
  destination carries a badge: the open approvals plus the agent posts that
  arrived while the Room tab was not shown; opening the tab clears the posts.
  A share whose host has no Room (`error{code: fleet_unavailable}`) hides the
  tab.
- **Room tab.** The app bar counts agents, working, unread and approvals; the
  roster is a rail (the Room host first, then home, then the others - status
  dot, name, `① unread` / `⚠ approvals` from the host, so every surface shows
  the same badges); the stream shows human, agent (markdown) and system rows
  with `↳ id` reply markers and an urgent mark; the open approval cards sit
  above the stream with Allow / Deny; the board digest is one line per plan
  (`done/total · state`). The composer has an `@` addressee picker (the
  `room_post` action's `agent`) and posts as the human. Offline, a strip says
  so and the last state stays on screen. The title is `Room · <name>` (the
  `room_meta` frame; the name follows the host's LAN nick until someone names
  the Room), the app bar has the Room mode button (on at once; off asks
  first - `/room close` deletes the Room) and a rename box, both through the
  `room_mode` action.
- **Agent panel.** Opening it sends `fleet_focus{agent}` (the host pages the
  agent's newest transcript right after), the back button returns the focus
  to the Room. The ring items are folded into blocks the way the WebUI folds
  them (consecutive text / reasoning deltas join, a tool call opens a card
  that its result closes, a wake is the human's prompt shown aside). The Reply
  box is the `prompt` action (direct, not through the Room). Close asks for
  confirmation on a working agent and then sends `force: true`; the home
  agent has no close action.
- **Spawn sheet.** `role` (validated: lowercase, digits, `-`; refused when the
  name is taken), `charter`, optional model and workspace (the hint says `.` is
  the same directory as home, empty a fresh worktree), and a session picker
  (`session_search`, results keyed by request id) whose pick fills the session
  and its workspace. The answer is a banner: `{agent} joined the Room`, the
  host's `error{spawn_failed}` reason, or the close confirmation note.
- **Replay.** `fleet_resume{cursor}` goes out right after the relay's
  `connected` notice (after the stored cursor resolved); the frames it brings
  are deduped by cursor and the roster is replaced with what the replay
  re-announced at `fleet_replay_done`, whose cursor is stored for the next
  time (`fleet_cursor` in the app's preferences).

### Host side

The broker answers the actions through a small seam, `tunnel.FleetSource`
(the same five methods as the WebUI's; `*peers.Fleet` implements it), with the
optional capabilities found by type assertion: `Direct` (prompt), `SpawnBuilt`,
`Close`, and a per-agent `ApprovalResolver` the host sets with
`SetFleetApprovalResolver`. The host injects them with
`broker.SetFleetSource(fleet)`, `broker.SetFleetSessionLister(store)` (the
session store behind the picker) and feeds every `peers.FleetEvent` whole to
`broker.PushFleetFrame(ev)` - cursor and timestamp included, so live
`room_post` / `agent_text` frames can be resumed after. In `cmd/ggcode` this
is `fleet_tunnel_hooks.go` (`peerHost.wireFleetTunnel`, run when a fleet
starts and again whenever a share broker appears) plus the fleet sink in
`fleet_ui.go`; every seat's approval dialog is mirrored with
`broker.PushAgentApproval(agent, id, tool, input)` and
`PushAgentApprovalResolved` by its `agentApprovalBridge` (`fleet_im.go`).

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
