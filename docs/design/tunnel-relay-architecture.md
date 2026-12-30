# Tunnel and Relay Architecture

`internal/tunnel` (broker, relay client, projection, crypto), `ggcode-relay/` (own module), `internal/agentruntime/tunnel_host.go`

```
ggcode host (internal/tunnel.Broker)  -- RelayClient -->  relay room per share token  -- fan-out -->  phone / web tab / peer seat
  session event stream + hashes                           in-memory history (capped 1000)                  cursor resume
  projection events + authority epoch                      SQLite store (ggcode-relay/store.go)
                                                          share auth (connect / renew tokens)
```

The host connects as `server`, everything else as `client`. Traffic is end-to-end encrypted with a key derived from the share token (`crypto.go`: argon2id for short tokens, AES-256-GCM); peers exchange keys through the relay's `key_offer` / `key_accept` envelope (`key_exchange.go`), so the relay stores ciphertext it cannot read.

## Event identity

- Every event is a `GatewayMessage` with `session_id`, `event_id` (monotonic), optional `stream_id`, `type`, `data`; clients dedup on `event_id` / ordinal and detect gaps by it.
- `ProjectionEventHash` (`projection_hash.go`) hashes the identity tuple; `ProjectionHash` / `ProjectionHashPrefix` / `ProjectionHashSuffix` hash the ordered list or a part; the relay computes the same hash (`room.projectionHashLocked`) so both sides compare histories with one string.
- `AuthorityEpoch` is the host's claim to be the room's writer: persisted with the projection (`projection_store.go`), presented to the relay on connect, bumped by the relay on a change (`bindRoomSession`).

## Relay room (`ggcode-relay/relay.go`)

- One `room` per share token: bound `sessionID`, `authorityEpoch`, workspace/provider/model, `history` bounded by `maxRoomHistoryEvents` = 1000 (`trimHistoryLocked`), connected `peer`s with their acked `cursor`.
- `appendEvent` dedups against the tail and persists to SQLite (upsert on `(token_hash, session_id, event_id)`), then `relayToOthers`.
- `bindRoomSession(sessionID, authorityEpoch, replaceHistory)`: a session change, a `replace_history` active-session mode or an authority change clears the in-memory history (`clearHistoryLocked`); the host re-uploads. Rehydration from SQLite (`hydrateLocked`) happens only for a pristine room (no session id, empty history), so it never races a live bind.
- Resume: a (re)connecting client presents its cursor; `prepareResumeLocked` answers `resume_ack` (`resume_mode` `incremental` or `full_history` without a cursor, `replay_count`, session id, authority epoch) and replays `eventsAfter(cursor)`, stopping when the peer's send buffer is nearly full (`replayTruncationHeadroom`). Acks advance the cursor and are persisted (`relay_client_cursors`).
- Pending rooms expire after 2 minutes; after a relay restart hosts reconnect after 10 s and clients after 30 s, with a 5-minute recovery retention.

### Store and auth

SQLite in WAL mode at `GGCODE_RELAY_DB_PATH`: `relay_rooms`, `relay_sessions` / `relay_global_sessions`, `relay_events` / `relay_global_events`, `relay_client_cursors`, the model-catalog tables. Share mode `v3`: the host mints connect and renew tokens from `GGCODE_SHARE_V2_SECRET` (TTLs `GGCODE_SHARE_V2_CONNECT_TTL` / `GGCODE_SHARE_V2_RENEW_TTL`); a renewal is what triggers the reconnect flow below. `GGCODE_RELAY_ADMIN_TOKEN` guards admin endpoints, `PORT` the listen port. Deployment: `Dockerfile`, `deploy.sh` (Railway, `railway.json` with `build.watchPatterns = ["/ggcode-relay/**"]` and the service's Config File path set to `/ggcode-relay/railway.json`), `run-local.sh`; a deploy disconnects every share with reason `relay_restarting`.

## Recovery plan (`Broker.relayRecoveryPlan`)

On every (re)connect the relay reports the room state (`RelayConnectedState`: role, session id, authority epoch, history count, last event id, projection hash) and the host picks a plan - repairing the relay for its own `server` connection, or deciding whether the relay can serve a joining `client`:

| Situation | Plan |
|---|---|
| no local replay state | `reset` if the relay holds anything |
| relay session differs from the local session | `reset`, replay everything |
| same session and epoch, counts, hash and last ids equal | `trusted` - keep the relay history, mark ready |
| relay holds the newest `HistoryCount` of our events (`relayHoldsNewestSuffix`) | `trusted` - the relay capped its buffer by design |
| relay holds a verified prefix (`ProjectionHashPrefix` and last id match) | `replayFrom = HistoryCount` - upload the suffix |
| epoch differs but prefix hash and last id verify | trust the relay anyway - a token renewal must not cost a full re-upload |
| anything else | `reset`, replay from 0 |

A `reset` sends `active_session` with mode `replace_history` before the replay. A joining client gets the suffix bounded by `replay_tail.go` (newest 200 events / 256 KB, no tool bodies) or, without a canonical replay, the live snapshot path (`snapshot_reset`, snapshot, active text and reasoning, `replay_done`). The resync runs under `beginProjectionSync` / `beginClientReplaySync`, so live events cannot interleave with a replay and duplicate syncs are coalesced.

## Why this shape

The relay is untrusted and amnesic: it holds ciphertext, caps its memory and may restart; everything needed to rebuild a client's view lives on the host (`projection_store.go`), and the hash / epoch check lets the host skip the rebuild when the relay is already consistent. Dedup lives on both ends (relay upsert by event id, clients skip ordinals at or below their last), which makes "replay the suffix, or everything" always safe. `p2p-direct-connection.md` covers the DataChannel shortcut; `docs/guide/mobile.md` the user-facing pairing.
