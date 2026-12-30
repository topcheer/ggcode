# P2P Direct Connection

`internal/tunnel/{transport,broker,upgrade,relay_client}.go`, `internal/webrtc/`, `mobile/flutter/lib/webrtc/`

Between the host (CLI or desktop, Go) and a mobile client (Flutter) the share can leave the relay: once the client is in the room, the host negotiates a WebRTC DataChannel through the relay and moves the event stream onto it. The relay stays for signaling, TURN fallback and whenever more than one client is in the room. The `GatewayMessage` JSON, `event_id` ordering and replay semantics are identical on both transports.

```
Relay (signaling + room fan-out)      TURN (coturn, turn.allpayone.net:8443, relay-candidate fallback)
   SDP/ICE signaling via rtc_offer / rtc_answer / rtc_candidate (forwarded verbatim by the relay)
Host (pion/webrtc v4, offerer)  ====  DataChannel  ====  phone (flutter_webrtc, answerer)
```

## Flow

```
phone connects -> key exchange -> host sees the client
  host: SetP2PNegotiating(true) before the relay recovery plan, so the relay replay is skipped
        and relayLastEventID / relayHistoryCount are recorded
  host: UpgradeManager.Restart() (5 s debounce) -> SDP offer -> answer + ICE candidates
  +-- ICE connected: SetP2PTransport(dc) -> SyncP2PReplay() (events after relayLastEventID)
  +-- ICE timeout (25 s): TriggerReplayNow() -> replay the projection via the relay, stay there
```

## Broker (`broker.go`)

- `sendViaTransport` tries the DataChannel; a send error returns false and the event goes to the relay queue - nothing is dropped silently.
- `p2pUpgradePending()` makes the relay-connected recovery replay skip while a negotiation runs or a channel is active; `SyncP2PReplay` closes the gap by event id (the projection store is capped at `ProjectionReplayLimit` = 1000, never index by count). `TriggerReplayNow` clears the flag and replays the whole projection; the phone dedups by `event_id` / ordinal.

### Confirmation and keepalive

`DataChannel.OnOpen` proves only the host's side. After `SetP2PTransport` the broker marks `p2pConfirmed=false` and `senderLoop` mirrors every event (and `SyncP2PReplay` gaps) to the relay until the first upstream message on the channel (`noteP2PUpstream`). Within `ConfirmTimeout` (45 s) silence is only logged - older phone builds heartbeat over the relay WebSocket, so silence is not proof of a dead channel. The host sends `ping` right after installing the channel and then every `KeepAliveInterval` (20 s); a `pong` confirms and sets `p2pPongSeen`; a confirmed, pong-capable client missing 3 pongs is treated as dead (revert to relay, retry after `RetryDelay` 30 s). Phones that never pong are not judged by the streak; `pong` never reaches `OnCommand`.

### Several phones in one room

A DataChannel serves one client. `relayClients` tracks the room's client count (the relay reports `data.clients` / `data.client_id` on `connected` and `client_disconnected` with the remaining count; an older relay degrades to a monotonic join count). While `MultiClient()` is true every event that went to the channel is also sent via the relay (the P2P client dedups), a newly joined client is not skipped by the host-side recovery replay, and `Restart()` leaves an active channel with its current owner. Back to one client, confirmed P2P-only resumes.

## Upgrade manager (`upgrade.go`)

`UpgradeIdle -> UpgradeNegotiating -> UpgradeActive | UpgradeFailed`. `Restart()` is debounced by 5 s, each run gets a fresh `signalCh` (stale offers' candidates cannot race), and the wait ends on `p2pDone` rather than the ICE timeout once the channel is active. `UpgradeConfig`: `Enabled` (default true), `ICETimeout` 25 s, `KeepAliveInterval` 20 s, `RetryDelay` 30 s, `ConfirmTimeout` 45 s. The transport mode is not exposed to the TUI/desktop; the `tunnel` and `webrtc` debug categories are (`DataChannel ready, switching transport`, `P2P confirmed by upstream`, `P2P unconfirmed after 45s ...; keeping the relay mirror on`, `reverting to relay`).

## WebRTC peer (`internal/webrtc`)

`peer.go` wraps pion/webrtc v4 (`SetICETimeouts(15s, 30s, 700ms)`, logs to `debug.Log("webrtc")`), `host_factory.go` runs the offerer side, `signal.go` encodes SDP. ICE servers (`config.go`): `GGCODE_STUN_SERVER` (default `stun:turn.allpayone.net:8443`), `GGCODE_TURN_SERVER` (default `turn:turn.allpayone.net:8443?transport=udp,turn:turn.allpayone.net:8443?transport=tcp`), credentials `GGCODE_TURN_USERNAME` / `GGCODE_TURN_CREDENTIAL` (the share session supplies them to the phone). Candidate preference host > srflx > relay; ICE fails over between pairs on a network switch.

## Phone side

`mobile/flutter/lib/webrtc/p2p_peer.dart` (flutter_webrtc wrapper), `p2p_upgrade_manager.dart` (answerer: offer -> `RTCPeerConnection` -> `setRemoteDescription` -> `createAnswer` -> `rtc_answer` -> candidates -> `onDataChannel` switches routing), `lib/core/connection_service.dart` (`_handleRTCSignal`).

## Entry points and edge cases

Both frontends call `TunnelHost.StartShare` (`internal/agentruntime/tunnel_host.go`; the desktop from `desktop/ggcode-desktop-wails/app.go`). A dropped channel clears `p2pTransport` and traffic returns to the relay; a dropped relay is reconnected in the background while P2P keeps working; a network switch fails over to another candidate pair; iOS backgrounding may kill the channel and the phone reconnects relay-first. Relay room, replay and recovery semantics: `tunnel-relay-architecture.md`.
