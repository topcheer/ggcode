# Tunnel and Relay Architecture

How a share (phone, browser tab, desktop peer) receives the session projection, and how it recovers after a reconnect without losing or duplicating messages.

```
ggcode host                               relay (ggcode-relay, own module)           clients
internal/tunnel.Broker  ── RelayClient ──▶ room per share token ── fan-out ──▶ mobile/flutter, web tab, peer seat
   session event stream                    in-memory history (capped 1000)        cursor resume
   projection events + hashes              SQLite store (ggcode-relay/store.go)
   authority epoch                         share auth (connect / renew tokens)
```

Roles: the host connects as `server`, everything else as `client`. Traffic is end-to-end encrypted with a key derived from the share token (`internal/tunnel/crypto.go`: argon2id derivation for short tokens, AES-256-GCM); peers exchange keys through the relay's `key_offer` / `key_accept` nonce envelope (`key_exchange.go`), so the relay stores ciphertext-bound event bodies it cannot read.

## Event identity (`internal/tunnel`)

- Every event the broker emits is a `GatewayMessage` with `session_id`, `event_id` (monotonic, `replay_order.go`), optional `stream_id`, `type` and `data`. Clients dedup on `event_id`/ordinal and detect gaps by it.
- `ProjectionEventHash` (`projection_hash.go`) hashes the identity tuple (`session_id`, `event_id`, `stream_id`, `type`, `data`); `ProjectionHash(events)` hashes the whole ordered list, `ProjectionHashPrefix` / `ProjectionHashSuffix` a prefix or the newest suffix. The relay computes the same hash over the events it holds (`room.projectionHashLocked`) so both sides can compare "do we hold the same history?" with one string.
- `AuthorityEpoch` is the host's claim to be the current writer of the room. It is persisted with the projection (`projection_store.go`) and restored on session switch; the relay bumps the room's epoch when the host presents a different one (`bindRoomSession`), and clients treat a changed epoch as "the history may have been rebuilt".

## Relay room (`ggcode-relay/relay.go`)

- One `room` per share token, holding the bound `sessionID`, `authorityEpoch`, workspace/provider/model, the `history` slice of `roomEvent` (bounded by `maxRoomHistoryEvents` = 1000, oldest dropped by `trimHistoryLocked`), and the connected `peer`s with their acked `cursor`.
- `appendEvent` dedups against the tail and persists to SQLite (`persistEvent`, upsert on `(token_hash, session_id, event_id)`), then `relayToOthers` broadcasts to the other peers.
- `bindRoomSession(sessionID, authorityEpoch, replaceHistory)`: a session change, a `replace_history` active-session mode or an authority change clears the in-memory history (`clearHistoryLocked`); the host then re-uploads the projection. The room is rehydrated from SQLite only when it is pristine (`hydrateLocked`: empty session id and empty history), so a hydrate never races a live bind.
- Client resume: a (re)connecting client presents its cursor; `prepareResumeLocked` answers `resume_ack` (`resume_mode` `incremental` or `full_history` when there is no cursor, `replay_count`, the session id and the authority epoch) and replays `eventsAfter(cursor)`. Replay stops when the peer's send buffer is nearly full (`replayTruncationHeadroom`); the client continues from the acked cursor. Acks advance the cursor and are persisted (`relay_client_cursors`).
- Pending rooms (created by a client before the host arrives) expire after 2 minutes; after a relay restart hosts are told to reconnect first (10s backoff) and clients after 30s, with a 5-minute recovery retention.

### Store (`ggcode-relay/store.go`)

SQLite in WAL mode at `GGCODE_RELAY_DB_PATH`: `relay_rooms`, `relay_sessions` / `relay_global_sessions` (with expiry), `relay_events` / `relay_global_events`, `relay_client_cursors`, and the model-catalog sync tables (`model_catalog.go`). The store outlives the in-memory history; it is what lets a restarted relay rehydrate rooms and answer resume requests for events the host no longer replays.

### Share authentication (`ggcode-relay/share_auth.go`)

Share mode `v3`: the host mints connect and renew tokens from `GGCODE_SHARE_V2_SECRET` (TTLs `GGCODE_SHARE_V2_CONNECT_TTL` / `GGCODE_SHARE_V2_RENEW_TTL`); a client presents a connect token on join and renews while connected, which is what triggers the reconnect/recovery flow below. `GGCODE_RELAY_ADMIN_TOKEN` guards the admin endpoints; `PORT` sets the listen port. Deployment: `Dockerfile`, `deploy.sh` (Railway; `railway.json` / `railway.toml`), `run-local.sh`. The Railway service deploys from `main` with root directory `/ggcode-relay` and `build.watchPatterns = ["/ggcode-relay/**"]` (the service's Config File path must point at `/ggcode-relay/railway.json`, otherwise the watch patterns are not read and every push redeploys); a deploy disconnects every share with reason `relay_restarting` (hosts reconnect after 10s, clients after 30s), so only relay changes should trigger it.

## Recovery plan on (re)connect (`Broker.relayRecoveryPlan`)

Whenever a peer (re)connects, the relay reports the room state (`RelayConnectedState`: role, session id, authority epoch, history count, last event id, projection hash). The host runs the same plan in both cases and then acts on the role: for its own connection (`server`) it repairs the relay and marks it ready; for a joining `client` it decides whether the relay can serve that client's resume or whether the host must re-seed first. The plan:

| Situation | Plan |
|---|---|
| no local canonical replay state | `reset` if the relay holds anything |
| relay session differs from the local session | `reset` (replace history) and replay everything |
| same session, same epoch, counts and hash equal, last ids equal | `trusted`: keep the relay history, just mark ready |
| relay holds the newest `HistoryCount` of our events (`relayHoldsNewestSuffix`: prefix hash of that suffix and last id match) | `trusted`: the relay capped its buffer by design, nothing to re-upload |
| relay holds a verified prefix (`ProjectionHashPrefix(events, HistoryCount)` matches, same last id) | `replayFrom = HistoryCount`: upload only the suffix |
| anything else (hash or last-id mismatch, relay claims more than we have) | `reset`, replay from 0 |
| authority epoch differs but the prefix hash and last id verify | trust the relay's history anyway (`trusted`, or suffix replay) - a token renewal must not cost a full re-upload |

A `reset` sends `active_session` with mode `replace_history` before the replay; otherwise `active_session` alone. For a joining client the suffix is bounded (`replay_tail.go`: newest 200 events / 256 KB, no tool bodies) rather than the whole projection since the share started; a trusted client is left on the relay's resume. If the canonical replay cannot be produced, the broker falls back to the live snapshot path (`snapshot_reset`, snapshot, active text and reasoning replay, `replay_done`). The whole resync runs under `beginProjectionSync` / `beginClientReplaySync`, so live events cannot interleave with a replay and duplicate client syncs for the same session are coalesced.

## Why it is shaped this way

- The relay is untrusted and amnesic: it holds ciphertext, caps its memory, and may restart. Everything needed to rebuild a client's view lives on the host (`projection_store.go` keeps the projection across sessions), and the hash/epoch check lets the host skip the rebuild when the relay is already consistent.
- Dedup lives on both ends: the relay upserts by event id, clients skip events at or below their last ordinal. A replay that overlaps what a client already applied is therefore harmless, which is what makes "replay the suffix, or everything" a safe default.
- The relay clears in-memory history on bind but never deletes the SQLite rows; the store is the recovery source for a restarted relay and the audit trail for `trace.go`, not the live buffer.

## Related files

- `internal/tunnel`: `broker.go` (streams, replay, recovery plan), `relay_client.go` (host/client connection, reconnect backoff), `session.go`, `projection_hash.go`, `projection_store.go`, `replay_order.go`, `replay_tail.go`, `protocol.go`, `share_protocol.go` (share URL and QR payload), `crypto.go`, `key_exchange.go`, `file_transfer.go`, `http_api.go`
- `internal/agentruntime/tunnel_host.go` - binds a session to the broker and restores the projection and authority epoch
- `ggcode-relay`: `relay.go`, `store.go`, `share_auth.go`, `stats.go`, `trace.go`, `model_catalog.go`
- `docs/design/p2p-direct-connection.md` - the DataChannel shortcut and when the relay stays in the path
- `docs/guide/mobile.md` - user-facing pairing and sharing
