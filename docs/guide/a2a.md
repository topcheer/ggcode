# Agent-to-Agent (A2A) Protocol

A2A lets ggcode instances communicate and delegate tasks across workspaces and projects.

## Overview

In a monorepo with multiple services, each project can run its own ggcode instance. A2A allows these instances to talk to each other — delegating work, requesting code reviews, or executing commands remotely.

## Starting an A2A Server

ggcode automatically registers as an A2A agent when **daemon mode** is active. No manual server startup is required.

## Discovering Agents

List all connected ggcode instances:

```
a2a_discover
```

### Faces: inflight & children (P2 wiring)

The `a2a_introspect` snapshot's eight faces now include the three P2
wires:

- **inflight** — what is executing right now on the peer seat: the
  seat's own current tool call first (tool, params head, start time,
  instrumented in the main agent's tool loop, #5635 P2), falling back
  to the active sub-agent task summary (current tool, task head,
  start time). Idle/done seats are invisible here and show up under
  `children` instead.
- **children** — the full child census: every sub-agent seat (id, name,
  task head, state, model, worktree, current tool, tool-call count)
  plus background command jobs (id, command head, state).

Request them selectively with `faces: ["inflight","children"]`, or use
`depth: "brief"` for headers only.

### Warm Roster File (zero-wait discovery)

Each running ggcode daemon keeps a seat record in
`<workspace>/.ggcode/a2a-roster.json` (written on startup, refreshed every
15 seconds, removed on shutdown; entries older than 10 minutes are treated
as stale). When the mDNS browse window of a one-shot CLI comes up empty —
`ggcode a2a introspect list` — the CLI falls back to this file, so the
same-machine fleet roster is available with zero wait. mDNS remains the
primary channel and continues to cover cross-machine peers.

### Signed Agent Cards (A2A §8.4)

Publishers may attach JWS (RFC 7515) signatures to their Agent Card. A
signature covers the RFC 8785 (JCS) canonicalization of the card JSON with the
`signatures` field itself excluded. The verification key is taken from an
embedded `jwk` or a `jku` JWKS URL (https only; plain http is accepted for
loopback in local development).

ggcode's client verifies signatures automatically during discovery:

- a signature that **fails to verify** (ES256/RS256/EdDSA with a resolvable
  key) proves the card was modified in transit — discovery **refuses** the
  card;
- signatures the build cannot validate (e.g. symmetric HS256, or a key that
  cannot be fetched) are reported but do not block; the card is then used
  unverified, the same as a client without this capability.

Authenticated extended cards (`agent/getExtendedCard`) are verified the same
way.

## Sending Tasks

Delegate work to another ggcode instance by project name:

```
a2a_send_task --target order-service --skill full-task --message "Add pagination to the orders API"
```

## Target Addressing (#5616)

`--target` (and the agent tools `a2a_remote` / `a2a_introspect`) resolves
through four tiers, first match wins:

1. **Seat nick** - the lanchat nickname of a seat in a shared-workspace
   fleet (`dev_ggcode`, `reviewer_1`), including the composite `nick_role`
   form. Nicks are published into the roster automatically once the seat's
   lanchat hub is up.
2. **Pinned endpoint** - `name:port` or `host:port` (scheme prefixes are
   normalized away) selects one exact instance; use this when several
   seats share a project name.
3. **Name tier, healthy-first** - a bare project name resolves to the one
   live instance: identity heartbeat freshness short-circuits the probe,
   otherwise a TCP liveness check runs. Dead endpoints never answer a
   lookup; if every same-name candidate is unreachable the call fails with
   an explicit `unreachable (offline)` verdict instead of silently picking
   a dead seat.
4. **Substring** - legacy partial-name fallback over workspace names.

`a2a_introspect --target list` renders each instance with its
`Seat: nick (role=...)` line when identity is known, so agents can pick
nick targets straight from the roster. The default list view shows this
workspace's fleet and collapses the other workspaces into one summary
line; `all=true` expands every seat.

Targets resolve over the whole LAN roster, not only the local workspace:
`a2a_introspect` and `a2a_remote` both reach seats in other workspaces
by project name, seat nick or `name:port`.

## Remote Execution

Call a specific skill on a remote instance:

```
a2a_remote --target user-service --skill code-review --message "Review the latest commit"
```

Available skills: `code-edit`, `file-search`, `command-exec`, `git-ops`, `code-review`, `full-task`.

## Configuration

A2A supports multiple authentication schemes, configured in `~/.ggcode/ggcode.yaml`:

```yaml
a2a:
  host: 0.0.0.0:7878      # 0.0.0.0 when auth configured, 127.0.0.1 otherwise
  auth:
    api_key: "your-secret"                # Shared secret (simplest)
    api_keys:                             # Additional keys
      - "${A2A_EXTRA_KEY}"
    oauth2:
      provider: "github"                  # Zero-config GitHub OAuth
      # flow: "device"                    # or Device Flow
    oidc:
      provider: "google"                  # OpenID Connect
      client_id: "xxx"
    mtls:
      cert_file: ".ggcode/certs/server.pem"
      key_file: ".ggcode/certs/server.key"
      ca_file: ".ggcode/certs/ca.pem"
  lan_discovery: false                     # mDNS broadcast for LAN discovery
  introspect_same_workspace_only: false    # true = only same-workspace callers may read this seat's context
```

### LAN Team Mode (Zero Config)

**LAN discovery is ON by default.** When you install ggcode and start it,
it automatically:

1. Binds to `0.0.0.0` (LAN accessible)
2. Broadcasts via mDNS (`_ggcode._tcp`)
3. Uses a built-in community key (`ggcode-lan-a2a-v1`) for authentication

Any other ggcode instance on the same network will auto-discover and can
immediately send tasks or delegate work — **no configuration needed**.

An instance that goes down without a goodbye packet (crash, `kill -9`, sleep)
stays announced until its mDNS records expire. The mdns library (v1.4.0) lets
them expire — within about two minutes — and then drops the instance, and no
longer answers queries from its record cache, which used to re-issue a dead
instance's records at their original TTL for as long as the peers ran. ggcode
instances that still run an older build keep doing that until they restart,
and an instance can be announced while its port is closed (starting up,
wedged, asleep). Discovery therefore checks the instance itself — an
instance is returned only while its endpoint accepts connections — so dead
instance ids do not accumulate in `a2a introspect list` or in the LAN Chat
roster.

#### Disabling LAN Discovery

For single-user or security-sensitive environments:

```yaml
a2a:
  lan_discovery: false   # binds to 127.0.0.1 only
```

#### Using Your Own API Key

For teams that want real authentication:

```yaml
a2a:
  auth:
    api_key: "your-team-secret"
```

All team members must use the same key.

### Host Binding

- **Always binds to `0.0.0.0`** (LAN accessible)
- Loopback addresses (`127.0.0.1`, `::1`, `localhost`) are automatically overridden to `0.0.0.0`
- This ensures mDNS peer discovery and LAN Chat always work
- A built-in community key (`ggcode-lan-a2a-v1`) provides authentication even without explicit auth config

### Instance-Level Override

Per-workspace A2A config via `.ggcode/a2a.yaml` in the workspace root.

## Security

- A built-in default key (`ggcode-lan-a2a-v1`) is always active when no custom auth is configured — it ensures only ggcode instances can connect. Once any custom auth is configured (`api_keys` / OAuth2 / OIDC / mTLS), the built-in key is fully disabled so the public default cannot bypass your credentials
- Multiple auth schemes can be enabled simultaneously (any matching scheme authenticates)
- Without custom auth or lan_discovery, only localhost connections are accepted
- 401 responses carry a machine-readable `X-Auth-Reason` header (`api_key_missing` / `api_key_invalid` / `bearer_validator_absent` / `bearer_invalid` / `mtls_client_cert_missing` / `unauthenticated_denied`) plus an RFC 7235 `WWW-Authenticate` challenge listing the accepted schemes — the CLI `a2a introspect` surfaces these as an actionable remediation hint
- Sharp edge: a server configured with OAuth2 / OIDC / mTLS only has no API key at all, so a peer that still *presents* a key — a default-configured client always sends `ggcode-lan-a2a-v1` — is answered `401 api_key_invalid`, not "API keys are not accepted here" (a presented credential is classified before any other arm; pinned by `TestIssue125_KeylessServerDefaultKeyIsInvalid`). Such a peer must be configured with a credential the server accepts
- `a2a.require_auth: true` refuses even unauthenticated same-machine (loopback) callers; default `false` preserves the legacy open arm
- `a2a.introspect_same_workspace_only: true` restricts peer introspection (`runtime/snapshot`) to callers in the server's own workspace; default `false` lets any peer that passes the auth gate read the snapshot - the same reach `message/send` has
- API keys support `${ENV_VAR}` expansion and are stored in `keys.env`
- OAuth2 supports PKCE and Device Flow
- OIDC adds identity layer on top of OAuth2 with JWKS key rotation
- mTLS provides mutual certificate-based authentication

See [A2A Authentication Guide](../a2a-auth.md) for detailed setup instructions.

## Delegation Declarations (Audit Anchors)

ggcode agents can attach delegation declarations to outgoing A2A tasks
(`ggcode.dev/on-behalf-of` and `ggcode.dev/delegation` message metadata),
recording WHO the agent acts for and WHY (intent summary). Receiving
instances can enforce an inbound policy:

```yaml
a2a:
  delegation:
    require_on_behalf_of: true  # reject tasks without an on-behalf-of declaration
    max_depth: 3                # reject delegation chains deeper than 3
```

Both knobs default to off (zero behavior change). **These are declarations,
not signatures**: they do not prevent forgery or tampering and are never an
authentication basis - they give auditors and policy-enforcing receivers an
anchor, complementing (not replacing) the auth schemes above.

## Protocol Extensions (A2A v1.0)

ggcode implements the A2A extension negotiation protocol:

- **Declaration**: an agent lists the extensions it supports in the Agent Card (`capabilities.extensions`, mirrored in the legacy top-level `extensions` field for older peers).
- **Activation**: a client opts in by sending the `A2A-Extensions` request header (comma-separated extension URIs) on JSON-RPC calls. The agent echoes back the set it actually activated — unknown/unsupported URIs are ignored, never substituted.
- **Required extensions**: when an extension is declared `required: true`, clients that did not activate it are rejected with JSON-RPC error `-32004` (Unsupported operation), naming the missing URIs.

### Serving extensions (server side)

Declare the extensions this instance supports in the `a2a` config block:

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

### Activating remote extensions (client side)

To opt in to extensions on remote agents this instance calls:

```yaml
a2a:
  activate_extensions:
    - "https://example.com/ext/signed-message/v1"
```

Outgoing calls automatically attach the `A2A-Extensions` header. Before sending, the client checks the remote agent card: if an extension is marked `required` there but not activated here, the call **fails fast** with a clear error instead of violating the remote agent's contract.

The canonical well-known path `/.well-known/agent-card.json` is served in addition to `/.well-known/agent.json` and `/.well-known/a2a.json`.

## A2A v1.0 compatibility

ggcode stays interoperable with both 0.2.x/0.3.x peers and A2A v1.0 (2026-03) agents:

**Task state enums (1.0.0 #1384, ADR-001 ProtoJSON).** The wire accepts both the legacy lowercase names (`working`, `input-required`) and the v1.0 ProtoJSON enum names (`TASK_STATE_WORKING`, `TASK_STATE_INPUT_REQUIRED`), plus historical spellings (`cancelled`, `input_required`). Incoming values normalize to the canonical constants, so terminal-state detection works regardless of the remote encoding. Outgoing states stay lowercase - the SDK's backwards-compat allowance (1.0.0 #1401).

**Well-known URI fallback (0.3.0 rename).** `Discover` probes `/.well-known/agent-card.json` first, falling back to `/.well-known/agent.json` only when the path returns 404/405 or the response is not a usable card. Errors on a real card (bad signature, tampering) surface as-is instead of being masked by a retry.

**`application/a2a+json` (1.0.1 #1753).** Servers advertise `protocolVersion` in the agent card and prefer the v1.0 media type: requests that arrive with (or accept) `a2a+json` get `a2a+json` responses; legacy peers keep `application/json`. On the client side, a discovered card declaring a 1.x version switches request bodies to `a2a+json`; sync-error detection accepts both media types (a plain `application/json` substring check would misclassify an `a2a+json` error response as SSE).

## Peer runtime introspection (v3, #5597)

Eight faces, one hop, verbatim, no redaction (the v1/v2 HMAC/domain-key
machinery was REMOVED by the final design ruling - runtime/snapshot is a
plain JSON-RPC method behind the server's existing auth).

A seat run by the TUI serves all eight faces (until v1.3.311 its runtime
wired only children, inflight and plan, so peers saw a seat without
status / schedule / activity / conversation / env); a daemon-mode seat
serves children and inflight only; a `--plain` run starts the A2A server
but installs no introspector, so `runtime/snapshot` answers `-32002` for
it. A face a seat cannot serve is omitted from the snapshot; a face it
serves with nothing to show is present and empty (an idle seat's
`conversation: 0 turns`).

**Cross-workspace is open by default.** A seat in any workspace on the
LAN can read any other seat's snapshot - the same reach `message/send` /
`a2a_remote` already have behind the first auth gate. (Earlier builds
installed a same-workspace gate on every server and answered `-32003
Cross-workspace introspection denied`, which left a coordinator seat
unable to read peers outside its own workspace.)

`a2a.introspect_same_workspace_only: true` opts a server back into that
boundary. The gate then has three arms (#5667 tightened the declared
arm): the caller's `X-Ggcode-Workspace` self-declaration matching the
peer's own workspace path passes ONLY together with a valid
`X-Ggcode-Workspace-Proof` - a stateless HMAC-SHA256 possession proof of
the workspace DOMAIN KEY (#5655 made the declaration alone sufficient,
which gated cross-workspace introspection on two public constants: the
well-known default API key and the path string; #5667 binds the
declaration to a per-workspace random credential); otherwise the
caller's endpoint must resolve in the local mDNS roster to an instance
of the SAME workspace; loopback always passes. A caller never sends its
own workspace declaration or proof to a seat it knows to sit in another
workspace - the peer only verifies the declaration against its own
workspace, so the credential would be useless there.

The domain key is a 32-byte secret at `<gitdir>/a2a.key` (the linked
worktree family shares the main gitdir's key; non-git workspaces use
`<workspace>/.ggcode/a2a-domain.key`). Cross-host negotiation rides
the same LAN discovery channel that distributes nick/endpoint: each
instance advertises the key ID and key material (`wkid`/`wkkey`) in
its mDNS TXT record and the workspace roster file, so same-workspace
peers mint proofs with ZERO manual config - including independent
clones at identical paths on different hosts (the #5655 field shape).
Trust scope (with the opt-in on): this blocks non-ggcode callers and
foreign-workspace instances that only hold public constants; it is not
a defense
against an active LAN attacker spoofing discovery declarations
(trust-on-first-use, same class as the rest of the LAN a2a stack -
plaintext HTTP, static API keys). Proof timestamps allow ±10 minutes
of clock skew; replay inside the window is accepted (identical to the
static API-key first gate).

- Schedule face crons carry last_fire/fire_count/missed_count so a peer can
  tell a live schedule from a silently dead one (#5657 followup item 6);
  the activity face carries an aggregate stats block (tool_calls,
  tool_failures, failure_pct, retry_chains) over the sampled window.

- Faces: status (busy/goal/model/iteration/tokens_in/tokens_out/
  context_pct, live from the agent's run snapshot, #5635 P2) /
  (status also carries goal_progress - has_goal/strategist_calls/no_progress_streak -
  and budget_pct session-budget headroom; env face lists memory_keys, the
  auto-memory key index, #5657 followup) /
  inflight (main-agent current tool call, sub-agent fallback) /
  conversation
  (verbatim, default 20 turns, cursor pagination) / activity (recent
  tool events + touched files, cursor pagination; sourced from the
  in-memory debug ring with real tool names/OK flags) / children (running
  subagents with live event tails + background jobs) / schedule (crons
  + todos) / env (workspace/branch/HEAD/dirty/provider + mounted MCP
  servers, IM adapters, active skills, mobile/tunnel state) / plan
  (the declared working set: session todos, durable goal graph, task
  board - intent and standing, not just activity).
  Plan also carries teams: the swarm teams this seat runs - team,
  leader, task count, member states (nick/state/current_task) and, at
  full depth, the board tasks (#5657 followup item 7).
- Depth tiers: `brief` IS the summary mode - heavy fields (conversation
  bodies beyond clip, child event tails, cron prompt bodies, plan item
  bodies, team board tasks) are stripped; fetch `full` or the specific
  face for verbatim detail. `full` is complete verbatim.
- Category pull (#5635 user ruling ②): `--category mounts|state|content`
  (agent tool param `category`) selects a face subset by layer -
  `mounts` = env (mounted MCP/IM/skills/mobile), `state` = status /
  inflight / children / schedule / plan, `content` = the heavy verbatim
  faces (conversation + activity, cursor-paginated). Category expands
  to a faces subset server-side; an explicit `faces` list intersects
  within the category. Unknown category names error.
- Agent tool `a2a_introspect`: `target` (or `list`), `depth`, `faces`,
  `category`, `cursor_conversation`, `cursor_activity`.
- CLI: `ggcode a2a introspect <peer> [--depth brief|full] [--faces ...] [--category mounts|state|content]`.
- Zero config: introspection is always ON and reaches every workspace
  (`a2a.introspection` is deprecated and ignored). `message/send` /
  `a2a_remote` keep cross-workspace reach - that is a feature, not a gap.
  Mixed fleets: a peer still on an older build, or one that opted in,
  answers `-32003`; the tool error names the cause so the agent does not
  retry blindly.
