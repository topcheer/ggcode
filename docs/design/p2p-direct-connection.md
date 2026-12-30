# P2P Direct Connection

Between the host (CLI or desktop, Go) and a mobile client (Flutter) the share can leave the relay: once the client is in the room, the host negotiates a WebRTC DataChannel through the relay and moves the event stream onto it. The relay stays for signaling, for TURN fallback, and whenever more than one client is in the room.

Goals: P2P first (every mobile connect tries the upgrade), zero message loss on failure (seamless fallback to the relay, no re-send the client cannot dedup), protocol unchanged (the `GatewayMessage` JSON, `event_id` ordering and replay semantics are the same on both transports), and one implementation for CLI and desktop.

## Architecture

```
                 Relay (ggcode-relay)           TURN (coturn, turn.allpayone.net:8443)
              signaling + room fan-out          relay-candidate fallback
        ┌──────────────┬──────────────┐
   SDP/ICE signaling   │              │
                 ┌─────┴─────┐   ┌────┴─────┐
                 │ Host (Go) │═══│ DataChan │  pion/webrtc v4 on the host,
                 │ offerer   │   │ (direct) │  flutter_webrtc on the phone
                 └───────────┘   └──────────┘
```

The host is always the offerer (creates the `PeerConnection` and the SDP offer); the phone is the answerer. Signaling rides the existing relay WebSocket as three transient `GatewayMessage` types - `rtc_offer` (host -> phone), `rtc_answer` (phone -> host), `rtc_candidate` (both ways) - which the relay forwards verbatim to every connected client in the room; the relay has no P2P logic.

## Flow

```
phone connects to the relay -> key exchange -> host sees the client in the room
  host: SetP2PNegotiating(true) before the relay recovery plan, so the relay replay is skipped
        and relayLastEventID / relayHistoryCount are recorded instead
  host: UpgradeManager.Restart() (5s debounce) -> SDP offer -> answer + ICE candidates
  ├─ ICE connected, DataChannel open: SetP2PTransport(dc) -> SyncP2PReplay() (events after relayLastEventID)
  └─ ICE timeout (25s): TriggerReplayNow() -> replay the projection through the relay, stay there
```

## Transport and broker (`internal/tunnel/transport.go`, `broker.go`)

`Transport` is `Send` / `OnMessage` / `OnDisconnect` / `Close` / `IsConnected`; the relay WebSocket and the DataChannel both implement it. The broker keeps the active P2P transport (`p2pTransport`), the negotiating flag (`p2pNegotiating`) and the relay history snapshot, and routes every outbound event in `senderLoop`:

- `sendViaTransport` tries the DataChannel; a send error returns false and the event goes to the relay queue - nothing is dropped silently.
- `p2pUpgradePending()` makes the relay-connected recovery replay skip while a negotiation is running or a channel is active; the gap is closed by `SyncP2PReplay` on the channel instead (suffix after `relayLastEventID`; the projection store is capped at `ProjectionReplayLimit` = 1000, so the lookup is by event id, never by count index).
- `TriggerReplayNow()` clears the negotiating flag and replays the whole projection through the relay; the phone dedups by `event_id` / ordinal.

### End-to-end confirmation and keepalive

`DataChannel.OnOpen` only proves the host's side opened. The phone may never have activated the channel while pion's `Send` keeps returning nil, and a host that had already switched to P2P-only would black-hole every following event. Hence:

- **Mirror until confirmed.** After `SetP2PTransport` the broker marks `p2pConfirmed=false` and `senderLoop` sends every event on both the channel and the relay (the phone dedups); `SyncP2PReplay` gaps are mirrored too. The first upstream message on the channel (`noteP2PUpstream`) confirms it and the mirror stops.
- **Silence is not proof.** Within `ConfirmTimeout` (45s) an unconfirmed channel is only logged; the channel stays and the mirror continues, because older phone builds heartbeat over the relay WebSocket and never write to the channel - falling back here used to knock a healthy session back to the relay every 45s.
- **Keepalive.** The host sends `ping` on the channel right after installing it and then every `KeepAliveInterval` (20s); newer phones answer `pong` on the same channel (counts as confirmation, sets `p2pPongSeen`). A confirmed, pong-capable client that misses 3 pings is treated as dead: the host reverts to the relay and retries after `RetryDelay` (30s). Phones that never answered a pong are not judged by the streak. `pong` never reaches `OnCommand`.

### Several phones in one room

A DataChannel serves one client. `relayClients` tracks the room's client count (the relay reports `data.clients` / `data.client_id` on `connected` and `client_disconnected` with the remaining count; an older relay without these fields degrades to a monotonic join count). While `MultiClient()` is true every event that went to the channel is also `sendViaRelay` (the relay broadcasts to the whole room, the P2P client dedups), a newly joined client is not skipped by the host-side recovery replay (the relay buffer missed events during P2P-only), and `UpgradeManager.Restart()` leaves an active channel with its current owner. Back to one client, confirmed P2P-only resumes.

## Upgrade manager (`internal/tunnel/upgrade.go`)

States `UpgradeIdle -> UpgradeNegotiating -> UpgradeActive | UpgradeFailed`. `Restart()` is debounced by 5s (a reconnect can produce several `confirmed as client` events), each run gets a fresh `signalCh` (stale offers' ICE candidates cannot race the new one), and the wait ends on `p2pDone` rather than the ICE timeout once the channel is active - only a DataChannel disconnect ends an active upgrade. `UpgradeConfig`: `Enabled` (default true), `ICETimeout` 25s, `KeepAliveInterval` 20s, `RetryDelay` 30s, `ConfirmTimeout` 45s. `OnStateChange` / `ShareStatusSnapshot` do not yet expose the transport mode to the TUI or desktop; the `tunnel` / `webrtc` debug categories do (`DataChannel ready, switching transport`, `P2P confirmed by upstream`, `P2P unconfirmed after 45s ...; keeping the relay mirror on`, `reverting to relay`).

## WebRTC peer (`internal/webrtc`)

`peer.go` wraps pion/webrtc v4 (`SetICETimeouts(15s, 30s, 700ms)`, pion logs redirected to `debug.Log("webrtc")`), `host_factory.go` runs the offerer side (connection, offer, trickle ICE, remote answer and candidates), `signal.go` encodes SDP. ICE servers come from `config.go`: `GGCODE_STUN_SERVER` (default `stun:turn.allpayone.net:8443`) and `GGCODE_TURN_SERVER` (default `turn:turn.allpayone.net:8443?transport=udp,turn:turn.allpayone.net:8443?transport=tcp`), credentials from `GGCODE_TURN_USERNAME` / `GGCODE_TURN_CREDENTIAL` (the share session supplies them for the phone). Candidate preference host > srflx > relay; ICE fails over between candidate pairs on a network switch without tearing the channel down.

## Phone side (`mobile/flutter/lib/webrtc`)

`p2p_peer.dart` wraps flutter_webrtc (`handleOffer`, `createPeerConnection`), `p2p_upgrade_manager.dart` runs the answerer side (offer -> `RTCPeerConnection` -> `setRemoteDescription` -> `createAnswer` -> `rtc_answer` -> candidates -> `onDataChannel` switches routing to the channel), `lib/core/connection_service.dart` dispatches `_handleRTCSignal` for the three RTC message types.

## Entry points

Both frontends share `TunnelHost.StartShare` (`internal/agentruntime/tunnel_host.go`); the desktop app calls it from `desktop/ggcode-desktop-wails/app.go`. Everything under `internal/tunnel` and `internal/webrtc` is shared code.

## Edge cases

| Scenario | Behavior |
|---|---|
| Channel drops after it was established | `OnDisconnect` clears `p2pTransport`, traffic returns to the relay |
| Relay drops while P2P is active | P2P keeps working, the relay reconnects in the background |
| Phone switches network (WiFi -> cellular) | ICE fails over to another candidate pair; the channel usually survives |
| ICE timeout | `TriggerReplayNow`, stay on the relay |
| iOS backgrounds the phone | the OS may kill the channel; on return the phone reconnects to the relay and the upgrade runs again |
| Phone restarts | a fresh cycle: relay first, then the upgrade |

See `tunnel-relay-architecture.md` for the relay room, replay and recovery semantics both transports rely on.
