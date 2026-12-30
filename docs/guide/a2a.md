# Agent-to-Agent (A2A) Protocol

A2A lets ggcode instances communicate and delegate tasks across workspaces and projects.

## Overview

In a monorepo with multiple services, each project can run its own ggcode instance. A2A allows these instances to talk to each other: delegating work, requesting code reviews, or executing commands remotely.

## Starting an A2A Server

ggcode starts the A2A server automatically in the TUI (also `--plain`) and daemon modes unless `a2a.disabled: true` is set. No manual server startup is required; `pipe` runs do not start one.

## Discovering Agents

- Agent tool: `a2a_remote` with `target: "list"` (or an empty target) prints the discovered instances with their project name, endpoint, workspace and, when the seat identity is known, a `Seat: nick (role=...)` line.
- CLI: `ggcode a2a introspect list` prints the same roster. The default view shows this workspace's fleet and collapses other workspaces into one summary line.

Discovery is mDNS based (`_ggcode._tcp`, always on while the server runs). An instance that goes down without a goodbye packet (crash, `kill -9`, sleep) stays announced until its mDNS records expire (about two minutes), and an instance can be announced while its port is still closed. Discovery therefore checks the endpoint itself: an instance is returned only while its endpoint accepts connections.

### Warm roster file

Each running instance keeps a seat record in `<workspace>/.ggcode/a2a-roster.json` (written on registration, refreshed every 15 seconds, removed on shutdown; entries older than 10 minutes are treated as stale). A one-shot `ggcode a2a introspect list` that comes up with an empty mDNS browse window falls back to this file, so the same-machine fleet roster is available with zero wait. mDNS remains the primary channel and covers cross-machine peers.

### Target addressing

`a2a_remote` and `a2a_introspect` resolve `target` through four tiers, first match wins:

1. **Seat nick**: the lanchat nickname of a seat (`dev_ggcode`, `reviewer_1`) or the composite `nick_role` form. Nicks are published into the roster once the seat's lanchat hub is up.
2. **Pinned endpoint**: `name:port` or `host:port` (scheme prefixes are normalized away) selects one exact instance; use it when several seats share a project name.
3. **Project name**, healthy first: a bare name resolves to the one live instance (identity heartbeat freshness, otherwise a TCP liveness check). If every same-name candidate is unreachable the call fails with an explicit `unreachable (offline)` verdict instead of picking a dead seat.
4. **Substring**: legacy partial-name fallback over workspace names.

Targets resolve over the whole LAN roster, not only the local workspace.

## Sending Tasks

Delegate work to another instance with `a2a_remote`:

```
a2a_remote --target order-service --skill full-task --message "Add pagination to the orders API"
```

Parameters: `target`, `skill`, `message` (all required). Skills: `code-edit`, `file-search`, `command-exec`, `git-ops`, `code-review`, `full-task`. Each skill restricts the tools the remote child agent may use (for example `git-ops` to `git_status`, `git_diff`, `git_log`; `full-task` to the full registry); `git-ops` is refused when the target workspace has no git repository. `a2a_remote` is for headless code tasks, not for questions; use `lanchat` to talk to peers.

The bridge tools `a2a_discover`, `a2a_send_task`, `a2a_get_task`, `a2a_list_tasks`, `a2a_cancel_task` talk to the **local** instance's own server through the same protocol. `a2a_send_task` (`skill`, `message`, optional `task_id` to continue a task that is in `input-required` state) runs asynchronously; poll it with `a2a_get_task`.

## Peer runtime introspection

`a2a_introspect` (agent tool) and `ggcode a2a introspect <peer|list|url>` (CLI) read a peer seat's current context in one hop over the `runtime/snapshot` JSON-RPC method. Content is raw verbatim, no redaction.

- Faces: `status` (busy/goal/model/iteration/token counts/context percentage, goal progress and budget headroom), `inflight` (the seat's current tool call, or the active sub-agent's), `conversation` (default 20 turns, cursor pagination), `activity` (tool events with touched files, default 50, cursor pagination, plus an aggregate stats block), `children` (sub-agents and background command jobs), `schedule` (crons with last-fire/fire/missed counters, plus todos), `env` (workspace/branch/HEAD/provider, mounted MCP servers, IM adapters, active skills, mobile/tunnel state, memory key index), `plan` (session todos, durable goal graph, task board, swarm teams).
- Depth: `brief` returns headers and counters only; `full` (default) returns verbatim content.
- Category: `mounts` (env), `state` (status/inflight/children/schedule/plan), `content` (conversation + activity). An explicit `faces` list narrows within the category.
- Agent tool parameters: `target` (or `list`), `depth`, `faces`, `category`, `all` (list seats from other workspaces too), `cursor_conversation`, `cursor_activity`. CLI flags: `--depth`, `--faces`, `--category`.

Which faces a seat serves depends on how it runs: a TUI seat serves all eight; a daemon seat serves `children` and `inflight` only; a `--plain` run answers with an empty snapshot. A face a seat serves with nothing to show is present and empty.

Cross-workspace reads are open by default: any peer that passes the auth gate can read the snapshot, the same reach `message/send` has. `a2a.introspect_same_workspace_only: true` opts a server back into the same-workspace boundary (`-32003 Cross-workspace introspection denied` for others). The gate passes loopback callers, callers whose host matches a roster entry of the same workspace, and callers that send both an `X-Ggcode-Workspace` declaration equal to the server's workspace and a valid `X-Ggcode-Workspace-Proof` (HMAC-SHA256 over the `runtime/snapshot` method name and a timestamp, keyed with the workspace domain key; 10 minutes of clock skew allowed). The domain key is a 32-byte secret stored at `<gitdir>/a2a.key` (linked worktrees share the main gitdir's key; non-git workspaces use `<workspace>/.ggcode/a2a-domain.key`) and is advertised as `wkid`/`wkkey` in the mDNS TXT record and the roster file, so same-workspace peers need no manual configuration. This blocks non-ggcode callers and foreign-workspace instances; it is not a defense against an attacker spoofing discovery declarations (trust on first use, like the rest of the LAN stack).

## Configuration

Global config lives in `~/.ggcode/ggcode.yaml`; a per-workspace override can be placed in `<workspace>/.ggcode/a2a.yaml` (merged over the global `a2a` block).

```yaml
a2a:
  disabled: false
  host: 0.0.0.0          # loopback values are overridden to 0.0.0.0
  port: 0                # 0 = pick a free port
  max_tasks: 5           # concurrent remote tasks
  task_timeout: 5m
  interfaces: []         # interfaces mDNS advertises on (default: all)
  require_auth: false    # true = refuse callers that present no credential
  introspect_same_workspace_only: false
  auth:
    api_key: "your-secret"                # shared secret (simplest)
    api_keys:                             # additional accepted keys
      - "${A2A_EXTRA_KEY}"
    oauth2:
      provider: "github"                  # preset providers resolve client_id/issuer; flow: "device" for Device Flow
    oidc:
      provider: "google"
      client_id: "xxx"
    mtls:
      cert_file: ".ggcode/certs/server.pem"
      key_file: ".ggcode/certs/server.key"
      ca_file: ".ggcode/certs/ca.pem"
  delegation:
    require_on_behalf_of: false
    max_depth: 0
  extensions: []
  activate_extensions: []
```

`api_key`, `api_keys` and `host` support `${ENV_VAR}` expansion. `a2a.introspection` is deprecated and ignored.

### Host binding and the default key

- The server always binds to `0.0.0.0`: loopback hosts (`127.0.0.1`, `::1`, `localhost`) are overridden, so mDNS discovery and LAN Chat work without configuration. To stop listening entirely, set `a2a.disabled: true`.
- When no `auth` scheme is configured, the server accepts the built-in community key `ggcode-lan-a2a-v1`, which every default-configured instance also sends, so any ggcode instance on the LAN can connect. Once any of `api_key` / `api_keys` / `oauth2` / `oidc` / `mtls` is configured, the built-in key is disabled.
- A request that presents no credential is refused with `401 api_key_missing` whenever an API key is set (including the built-in one). `a2a.require_auth: true` closes the remaining open arm of a server built without any credential scheme.

## Security

- Multiple auth schemes can be enabled simultaneously; a presented credential is classified before any other arm is tried.
- 401 responses carry an `X-Auth-Reason` header (`api_key_missing` / `api_key_invalid` / `bearer_validator_absent` / `bearer_invalid` / `mtls_client_cert_missing` / `unauthenticated_denied`) and a `WWW-Authenticate` challenge listing the accepted schemes; `ggcode a2a introspect` surfaces both as a remediation hint.
- A server configured with OAuth2 / OIDC / mTLS only has no API key, so a default-configured peer (which always sends `ggcode-lan-a2a-v1`) gets `401 api_key_invalid`. Such a peer must be configured with a credential the server accepts.
- OAuth2 presets support PKCE and Device Flow; OIDC validates tokens against the provider's JWKS (keys are re-fetched on rotation); mTLS requires a client certificate.

See [A2A Authentication Guide](../a2a-auth.md) for detailed setup instructions.

## Signed Agent Cards (A2A §8.4)

Publishers may attach JWS (RFC 7515) signatures to their Agent Card. A signature covers the RFC 8785 (JCS) canonicalization of the card JSON with the `signatures` field excluded. The verification key is an embedded `jwk` or a `jku` JWKS URL (https only, and the host must resolve to a public address; private or loopback targets are refused).

The client verifies signatures during discovery and fails closed: a card whose signatures do not all verify (ES256 / RS256 / EdDSA with a resolvable key) is refused. A card without a `signatures` field is used as before. Authenticated extended cards (`agent/getExtendedCard`) are verified the same way.

## Delegation declarations

Agents can attach declarations to outgoing tasks (`ggcode.dev/on-behalf-of` and `ggcode.dev/delegation` message metadata) recording who the agent acts for and why (intent summary, delegation depth). A receiving instance can enforce an inbound policy:

```yaml
a2a:
  delegation:
    require_on_behalf_of: true  # reject tasks without an on-behalf-of declaration
    max_depth: 3                # reject delegation chains deeper than 3
```

Both default to off. These are declarations, not signatures: they do not prevent forgery or tampering and are never an authentication basis.

## Protocol Extensions (A2A v1.0)

- **Declaration**: an agent lists the extensions it supports in the Agent Card (`capabilities.extensions`, mirrored in the legacy top-level `extensions` field).
- **Activation**: a client opts in by sending the `A2A-Extensions` request header (comma-separated extension URIs). The agent echoes back the set it activated; unknown URIs are ignored.
- **Required extensions**: when an extension is declared `required: true`, clients that did not activate it are rejected with JSON-RPC error `-32004`, naming the missing URIs.

Server side:

```yaml
a2a:
  extensions:
    - uri: "https://example.com/ext/timestamp/v1"
      description: "Adds server timestamps to task artifacts"
      required: false
      params:
        timezone: "Asia/Shanghai"
    - uri: "https://example.com/ext/signed-message/v1"
      required: true   # clients must activate it or get -32004
```

Client side (`activate_extensions`): outgoing calls attach the header, and before sending, the client checks the remote card; a remote `required` extension that is not activated here fails fast with a clear error.

The card is served at `/.well-known/agent-card.json`, `/.well-known/agent.json` and `/.well-known/a2a.json`. `Discover` probes `agent-card.json` first and falls back to `agent.json` only on 404/405 or an unusable card; errors on a real card (bad signature) surface as-is.

## A2A v1.0 compatibility

- **Task states**: the wire accepts legacy lowercase names (`working`, `input-required`), the v1.0 ProtoJSON names (`TASK_STATE_WORKING`, `TASK_STATE_INPUT_REQUIRED`) and historical spellings (`cancelled`, `input_required`); incoming values normalize to the canonical constants. Outgoing states stay lowercase.
- **Media type**: servers advertise `protocolVersion` and answer `application/a2a+json` to clients that send or accept it; legacy peers keep `application/json`. A discovered card declaring a 1.x version switches the client's request bodies to `a2a+json`.
