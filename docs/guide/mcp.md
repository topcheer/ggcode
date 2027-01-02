# MCP Servers

MCP (Model Context Protocol) connects external tools and data sources to ggcode, extending what the agent can do.

## What MCP Does

MCP servers act as bridges — they expose tools, resources, and prompts that ggcode can invoke. Examples: web search, browser automation, database queries, GitHub access.

## Install a Server

### Interactive Wizard

Launch the wizard with no arguments:

```bash
ggcode mcp install
```

### stdio Server

Install a stdio-based MCP server:

```bash
ggcode mcp install my-server stdio npx -y @modelcontextprotocol/server-github
```

### HTTP Server

Install an HTTP-based MCP server:

```bash
ggcode mcp install my-http http https://api.example.com/mcp
```

### With Environment Variables

Pass env vars to the server process:

```bash
ggcode mcp install github stdio \
  --env GITHUB_TOKEN=ghp_xxx \
  -- npx -y @modelcontextprotocol/server-github
```

## Manage Servers

List all configured MCP servers:

```bash
ggcode mcp list
```

Remove a server:

```bash
ggcode mcp uninstall my-server
```

In the TUI, open `/mcp`, highlight the server and press `x` (confirmed first): this removes the entry **and** the server's stored OAuth credential (`mcp:<name>` in `~/.ggcode/provider_auth.json`). The CLI uninstall above removes the configuration only.

## Pre-configured Servers

The default config includes these servers:

| Server | Purpose |
|--------|---------|
| `cloudflare` | Cloudflare API and docs |
| `web-reader` | Fetch and read web pages |
| `zai-mcp-server` | Image analysis and OCR |

> **Note:** The `playwright` MCP preset has been removed. Use the built-in `browser` tool instead — it provides Go-native Chrome DevTools Protocol (CDP) automation with no Node.js or Playwright dependency. See the Tools section in `GGCODE.md` for details.

## Read-Only Mode

You can lock any MCP server to read-only operations by setting `read_only: true` in its configuration. This is useful for giving the agent access to a data source (e.g., docs, search, database queries) without allowing it to make changes.

```yaml
mcp_servers:
  my-docs:
    name: my-docs
    type: stdio
    command: npx
    args: ["-y", "@example/mcp-server-docs"]
    read_only: true
```

When `read_only: true`, ggcode blocks any MCP tool whose name matches a write/create/delete/execute keyword: short roots (`set`, `put`, `post`, `run`, `exec`, `edit`, `move`) must match a whole underscore- or camelCase-delimited word segment (`set_value`, `setValue` blocked; `get_dataset` allowed), while longer keywords (`write`, `delete`, `create`, `update`, `insert`, `patch`, `execute`, `shell`, `rename`, `upload`, `install`, `deploy`, `upsert`) match anywhere in the name. Read-only tools such as `read`, `get`, `list`, `search`, `fetch`, `query`, `stat`, and `show` are still allowed. Blocked tool calls return an error result explaining that the server is in read-only mode.

## Large Registries: Dynamic Tool Search

Every MCP tool schema is sent with every request, so a large mount eats context on each turn. When a workspace registers 20 or more MCP tools, ggcode hides their schemas and exposes a `tool_search` meta-tool instead. The `tool_search` description lists the hidden servers, each with its tool names and the opening sentence of the server's usage notes, so the model can pick a tool by name or search by those keywords even when the conversation never mentions the service; a keyword search returns the full schemas of the matching tools (up to 10 per search) and activates them, after which they are called directly by name. Calling a hidden MCP tool by a name the model already knows also activates it without a search. Matching surfaces every tool that matches a strict majority of the keywords, so one stray keyword does not hide the right tool. Three rules keep noise out: a keyword of up to 3 characters must be a whole word of a name or description (`cf`, `d1`, not `cf` inside `config`); a keyword that matches at least a quarter of the hidden tools (`api`, `get`, `list`) adds no rank, though it still counts toward the majority; and when the query has a specific keyword, a tool must hit at least one of them, so `railway project status` does not return every tool that merely mentions a project status. Articles, `please`, `show` and similar filler words are ignored. In the TUI, `/tools` lists `tool_search` together with the number of hidden schemas (it is dispatched by name rather than registered, so it appears there only through that status line). The hidden set follows the live registry: a server that connects, or is hot-loaded, while a request is in flight joins the index within that request, so it can be searched without starting a new one, and a removed server leaves the index the same way.

The trade-off is round-trips versus schema size: each search is a full LLM turn, and each activation appends to the tools array, which sits at the head of the provider's cached prefix. The next request is therefore a complete cache miss even though the new definition is only appended; the request after it hits again. One search per task, with a complete and specific query, is cheaper than several narrow ones. For a small mount that is a net loss, which is why the registry-size gate exists. Set `GGCODE_TOOL_SEARCH=off` to always send the full list; `GGCODE_TOOL_SEARCH=on` opts in explicitly. The 20-tool gate applies either way (see [Environment Variables](environment-variables.md)).

Independently of this switch, an MCP server's usage notes are sent once per server instead of being repeated on every tool the server contributes.

## Tool Definition Drift Alerts (Anti-Rug-Pull)

A compromised or updated MCP server can silently change its tool definitions after you approved them — swapped descriptions, added tools, or rolled-back versions (the "rug pull" pattern). ggcode content-hashes each server's tool definitions at first connection, persists the baseline to `mcp_baselines.json` under the config directory, and re-checks it on every reconnect and `tools/list_changed` refresh, surviving restarts.

When the hash changes after the approved baseline, the drift is reported through the host's alert channel (`OnToolDrift`), which the MCP manager wires on every construction path into its server warnings list and UI update broadcast, diffed at tool-name granularity. If no alert channel is wired at all, the approved baseline is kept instead of being overwritten, so the tampered tool set is re-detected on every reconnect rather than silently accepted. Two false-positive guards are built in:

- **Onboarding window**: changes within 24h of approval update the baseline silently (first-day iteration of a server under active development).
- **Escape hatch**: for a server whose definitions legitimately churn, opt out of the alert:

```yaml
mcp_servers:
  dev-server:
    name: dev-server
    command: ./my-dev-server
    allow_tool_drift: true
```

With `allow_tool_drift: true` changes are logged (debug log, `mcp-drift` category) but never raise the alert; the baseline still moves forward with each observed change, so each drift reports at most once.

## OSV Malware Gate for Package-Runner Launches

Before launching a package-runner MCP server command (`npx`/`bunx`/`pnpm dlx` for npm, `uvx`/`uv tool run` for PyPI), ggcode queries [OSV](https://api.osv.dev) for `MAL-*` malware advisories on the resolved package and version. A typo-squatted or compromised MCP package is a real supply-chain vector — MCP tools run with your credentials.

- **Block on hit**: the launch is refused with the advisory IDs (e.g. `MAL-2026-0001`) in the error.
- **Fail open**: if OSV is unreachable, the server still starts — offline must never brick your MCP stack. A one-time visible warning is printed to stderr (naming the `skip_osv_check` escape hatch); repeated failures stay silent until connectivity returns.
- **24h verdict cache**: results (clean or flagged) are cached per package+version, so restarts do not re-query.
- Project-scoped commands (`uv run`, `pnpm install`) that operate on your local environment are not gated.

Escape hatch for air-gapped hosts and enterprise package mirrors whose packages OSV does not index:

```yaml
mcp_servers:
  mirror-server:
    name: mirror-server
    command: npx
    args: ["-y", "@internal/mirror-mcp"]
    skip_osv_check: true
```

## Stateless Protocol Mode (MCP 2026-07-28)

The MCP 2026-07-28 revision (SEP-2575) removes the protocol-level session and the initialize handshake: every request carries its protocol version, client info and client capabilities as per-request `_meta` members, and servers advertise themselves via a new `server/discover` method. ggcode supports this as an opt-in per server:

```yaml
mcp_servers:
  - name: modern
    command: ./modern-server
    stateless: true
```

With `stateless: true`, ggcode acts as a dual-era client:

- **Modern server** — the next `Initialize` probes `server/discover` first; on success the handshake is skipped entirely, the negotiated modern version (`2026-07-28`) and capabilities are cached exactly like the legacy handshake state (capability gates, dynamic refresh and the HTTP `MCP-Protocol-Version` header keep working), and every request carries the `_meta` envelope.
- **Legacy server** — any probe failure that is not a recognized modern error (typically method-not-found) falls back to the unchanged legacy initialize handshake, and legacy traffic stays byte-compatible (no `_meta` is added).
- **Version mismatch** — a modern server rejecting a protocol version answers with the `UnsupportedProtocolVersionError` (JSON-RPC `-32022`, `data.supported` lists what it supports). ggcode surfaces this as a typed `*mcp.UnsupportedProtocolVersionError` and retries once when a mutually supported, different version exists.

## Dynamic Tool Refresh

When an MCP server signals that its tool list has changed (via the `notifications/tools/list_changed` notification), ggcode automatically re-fetches and re-registers the updated tools — no restart needed. This keeps the agent in sync with servers that add, remove, or update tools at runtime (e.g., a database server exposing new tables, or a plugin system loading new capabilities).

Similarly, `notifications/resources/list_changed` triggers a resource list refresh. Server logging notifications (`notifications/message`) and progress notifications are forwarded to the debug log for observability.

### Resource Subscriptions

For servers that advertise the `resources.subscribe` capability (MCP specification 2025-06-18), ggcode lazily subscribes to each resource right after a successful `read_mcp_resource` call. Subscriptions are deduplicated per URI, and any `notifications/resources/updated` pushed by the server is recorded as a per-URI freshness stamp and logged. Subscriptions are cleaned up with `resources/unsubscribe` when the server connection closes. Servers without the capability are untouched — subscription is entirely opt-in on the server side.

## Server Capability Detection

During the MCP handshake, ggcode detects and caches the server's advertised capabilities:
- **Tools** with `listChanged` — enables dynamic tool refresh
- **Resources** with `subscribe` and `listChanged` — enables resource change tracking
- **Prompts** with `listChanged` — enables prompt list refresh
- **Logging** — enables `logging/setLevel` for server log control
- **Completions** (`completions`) — enables `completion/complete` argument autocompletion

This capability-aware design means ggcode only sends feature-specific requests to servers that support them, avoiding protocol errors.

## Argument Completion (`completion/complete`)

Servers that advertise the `completions` capability (spec 2025-06-18 "Completion") can provide argument autocompletion suggestions for prompt arguments and resource template URIs. ggcode exposes this via the MCP client (`Client.Complete`):

- Completion requests carry a reference (a prompt name or a resource template URI), the argument being completed, its current partial value, and optionally already-resolved sibling arguments for context-aware suggestions.
- Requests are gated on the server's advertised capability, so servers without completion support never receive an unsupported call.
- Results include relevance-ranked values (spec max 100 per response), an optional total, and a `hasMore` flag for pagination.

## MCP Sampling (Server-to-Client LLM Requests)

MCP servers can request LLM completions from the client via the `sampling/createMessage` method. This enables servers to perform tasks that require language model reasoning — for example, summarizing search results, generating commit messages, or classifying data.

ggcode handles these requests automatically:
- When an MCP server sends a `sampling/createMessage` request, ggcode uses the currently configured LLM provider to generate a completion.
- The server's requested messages, system prompt, and max tokens are passed to the provider. Max tokens are capped at 4096 to prevent runaway generation.
- The response (model name, stop reason, and generated text) is returned to the server.

Since protocol revision 2025-11-25 (spec change SEP-1577), ggcode also supports **tool-enabled sampling**:
- Servers may attach `tools` and `toolChoice` to a sampling request. ggcode declares the `sampling.tools` capability during initialize and forwards the tool definitions to the LLM provider.
- The server supplies tool definitions and executes the resulting tool calls itself; ggcode only runs the LLM. When the model decides to call a tool, the response relays `tool_use` content blocks with stop reason `toolUse`, and the server continues the loop by sending a follow-up sampling request with `tool_result` blocks in the message history.
- Malformed tool-enabled requests (a missing/unbalanced `tool_result` turn, tool results mixed with other content, `toolChoice` without `tools`) are rejected with JSON-RPC error -32602 so the server can self-correct.

No configuration is needed — sampling is enabled automatically when a provider is configured. If no provider is available (e.g., during startup before the agent is created), sampling requests are rejected with an error.

## MCP Elicitation (Server-to-User Input Requests)

MCP servers can request structured input directly from the user via the `elicitation/create` method (introduced in MCP protocol 2025-06-18). Unlike sampling (which asks the LLM), elicitation asks the human — useful for collecting API keys, configuration choices, confirmations, or free-form text.

ggcode handles these requests by routing them through the same `ask_user` interaction system used by the agent:
- When an MCP server sends an `elicitation/create` request with a JSON schema describing the desired fields, ggcode converts the schema into an interactive prompt.
- The prompt is delivered through whatever UI surface is active (TUI, IM adapter, desktop, or mobile).
- The user can accept (provide data), decline (reject), or cancel (dismiss).
- Responses are validated against the schema and returned to the server.

**Security**: The server-provided schema is validated before presentation — field count is capped at 20, only primitive types (string, number, integer, boolean) are allowed, and the server message is treated as untrusted content. In non-interactive contexts (no interaction broker available), elicitation requests are rejected.

No configuration is needed — elicitation is enabled automatically when an interactive session is active.

## MCP Tasks (Asynchronous Tool Execution, SEP-1686)

Since protocol revision 2025-11-25, MCP servers may execute tool calls asynchronously. When ggcode sends a `tools/call` with the `task` request option, a compliant server can answer immediately with a *task descriptor* (`resultType: "task"`) instead of blocking until the tool finishes.

ggcode's client implements the full task protocol:
- `CallToolAsTask` sends the task-augmented call, then polls `tasks/get` until the task reaches a terminal state, and fetches the final tool result via `tasks/result`. The server's `pollInterval` hint is honored, clamped to [200ms, 10s], and the total polling budget is capped at 10 minutes so a stuck server cannot hang a call forever. Both the 2025-11-25 field names (`pollInterval`/`ttl`) and the stable-extension names (`pollIntervalMs`/`ttlMs`) are decoded. A task lookup answered with JSON-RPC `-32602` (expired, TTL-deleted, or unknown task per the stable extension) surfaces as an explicit "expired or deleted" error instead of a bare "Invalid params".
- `ListTasks`, `GetTask`, `CancelTask`, and `HasTasks` expose task management; listing is gated on the server's advertised `tasks` capability (uncapable servers get an empty list, never an error).
- During initialize, ggcode declares client `tasks` support in both the legacy handshake and the modern per-request `_meta` envelope.

A task that ends `failed` or `cancelled` surfaces as an error carrying the server's `statusMessage`. Tasks that pause in `input_required` are reported to the caller rather than auto-resolved, since the interactive flow requires user-driven input.

### Pending answers (Esc on a server question)

When an MCP server pauses a tool call on a question (elicitation or sampling), answering it inline is the normal path. Pressing `Esc` instead of answering defers the round into a pending-answer queue instead of failing the call, so the server keeps waiting and the rest of the session continues. In the TUI:

- `/mcp answers` (or `/mcp pending`) lists the live entries with their id, server, tool and remaining time; entries expire after 30 minutes.
- `/mcp answer <id> <text>` answers one and resumes the call; the result (or the error) lands in the transcript. A server that asks a follow-up question queues a new pending answer.
- `/mcp answer --json <id> '{...}'` answers a round with several input requests; the object is keyed by request key (shell-style quotes around the payload are tolerated).
- `/mcp discard <id>` (or `/mcp cancel <id>`) drops a stale entry without answering.

The queue is per process: a restart clears it, and answering an id the server no longer knows returns an error advising a re-issue of the tool call.

## Subscription Streams (MCP 2026-07-28)

Protocol revision 2026-07-28 added correlated notification streams: a client may open a subscription with the `subscriptions/listen` request, and every notification the server sends on that stream carries a `_meta` field binding it to the subscription. This closes a long-standing ambiguity — when an agent talks to several MCP servers concurrently, a bare `notifications/tools/list_changed` cannot be attributed to a specific connection with certainty.

ggcode opens this stream automatically when a server connects, and self-detects protocol support:

- The listen request asks for the exact change set ggcode cares about (tool/prompt/resource list changes, resource subscriptions). The server replies with a `notifications/subscriptions/acknowledged` control message confirming the granted subset.
- If the server answers `-32601` (method not found), ggcode downgrades permanently for that connection — legacy servers never see a second `subscriptions/listen` call, and the classic uncorrelated notifications keep working exactly as before.
- Cancelling a subscription (client shutdown or transport teardown) follows the spec by sending `notifications/cancelled` with the listen request id.
- Per the protocol MUSTs, notifications with a subscription id for an unknown or unacknowledged subscription are dropped rather than forwarded, so a server bug cannot poison the client's cache invalidation logic.

**Transport support**: stdio (streaming) today; the HTTP transport only probes for the feature and treats unsupported responses as a graceful downgrade. WebSocket servers currently keep using uncorrelated notifications.

No configuration is needed — enablement is automatic and transparent, with fallback to the pre-2026-07-28 behavior on any server that predates the revision.

## Request Cancellation (Client-to-Server)

When ggcode gives up on an in-flight MCP request — the user interrupts a tool call, or a request exceeds its deadline — it sends the server a `notifications/cancelled` notification referencing the outstanding request id (MCP spec 2025-03-26). Spec-compliant servers stop processing the cancelled request and free associated resources instead of finishing orphaned work (a long-running database query, a partial file upload, etc.).

The `initialize` handshake is never cancelled, as the protocol forbids. Late responses that race the cancellation are handled gracefully: the error the agent already surfaced stands.

No configuration is needed — cancellation propagation is always on for supported servers.

## Auto-Start and Shared Instances

MCP servers connect automatically when ggcode launches. If a server fails to start, a warning is shown in the TUI.

**One server process per distinct config.** Within one ggcode process, servers whose *transport config* is identical share one running instance, however many sessions, seats or agents reference it. In a Room host with 35 seats and 7 configured servers that is 7 server processes instead of 245 (the surveyed host ran 941 child processes before this). The identity is the normalized transport, command, args, the `env` entries that differ from ggcode's own environment, URL and headers; the server `name`, `read_only` and `allow_tool_drift` are per-plugin and do not split instances. Remote (HTTP/SSE/WS) servers also keep their **name** in the identity, because the OAuth token store is keyed by it - `cf` and `cf2` on the same URL stay two accounts (see "Multiple Same-URL Servers"). Only the transport is shared: every agent keeps its own tool names (`mcp__<server>__<tool>`), allowlists, read-only policy and drift baseline. Server-to-client requests on a shared instance (sampling, elicitation) are answered by the first agent that attached to it.

**Lazy start (stdio).** A stdio server is spawned on the first tool call that needs it, not at session start. The tool listing of a server that has run before is cached under `~/.ggcode/mcp-listing/<config-hash>.json`, so a session registers its MCP tools from the listing without spawning anything; a session that never calls an MCP tool never starts a server. The first call starts the process (one start per config, however many callers), performs the handshake and refreshes the listing - a change in tool definitions is reported through the usual drift alert. A start failure reaches the caller of that first tool with `mcp[<server>]: starting server: ...` followed by the server's last stderr lines, so a config error such as an unresolved `${...}` placeholder is visible where it happened; the `/mcp` panel shows the server as failed - never as connected with no tools - while ggcode keeps retrying in the background. Only a listing from a successful handshake is cached; a failed start writes none. A config that has never run in this user account starts once at session build to learn its listing, exactly as before. The last agent referencing an instance closes it when it goes; the instance is started again on the next use. A lazily armed server shows as **connected** in `/mcp` because its tools work.

**Precompiled `go run` servers.** A stdio server configured as `go run pkg@version [args...]` is compiled once per version into `~/.ggcode/mcp-bin/<version-hash>/server` and started from that binary, instead of `go run` recompiling on every start and staying resident as the server's parent. `@latest` and other version queries are resolved to a concrete version on each start, so a new release is picked up the next time the server starts (and built once). Only the module-aware `pkg@version` form is precompiled - `go run .` or `go run ./cmd/x` track the working tree and keep `go run` (they still get the shared instance). A build that fails falls back to `go run` for that start. Set `GGCODE_MCP_GORUN=off` to disable precompiling; delete `~/.ggcode/mcp-bin` to force a rebuild.

## OAuth Support

For MCP servers that require authentication (e.g., remote HTTP servers like Cloudflare MCP), ggcode handles the full OAuth 2.1 flow automatically — dynamic client registration, PKCE, browser-based authorization, and token refresh.

### Log in from the /mcp panel

When a server reports **auth required**, open `/mcp` and highlight it. The detail shows the *MCP Device Authorization* block:

- Press `l` to start the login. ggcode registers a client (dynamic client registration) and runs the device-code grant when the server offers one: the block shows the **user code** and the **verification URL** (the code is copied to the clipboard; `c` copies it again, `o` opens the page in your browser). Servers without a device endpoint fall back to the browser authorization-code flow - the block shows the URL to open.
- The block counts the time left while it waits (`waiting for authorization...`); once you approve in the browser it reads `authenticated successfully` and the server reconnects by itself. Expired codes and denials show their reason; server response bodies never appear in the panel.
- Closing the panel cancels a running login; press `l` to start over. A second `l` while one runs is refused.
- If the server is already authorized but still reports **auth required** after its reconnect, `l` starts a new login. Any other failure shows one fixed line: *Login failed; see the debug log for details* (`/debug` shows the ring; file output needs `GGCODE_DEBUG`). A slow authorization server reads *Login timed out; check the connection and try again*; a code that ran out reads *Device code expired, please try again*. The server's URL never appears in the panel.
- `a` **reset auth** (after a confirmation) forgets the server's own credential and reconnects, which asks for a new login - see "Reset Auth (Switch Account)" below. `x` **uninstall** (after a confirmation) removes the server and its credential.

The block appears only for servers that actually require OAuth; a server that is merely still connecting does not show it.

### Token Storage

OAuth tokens are persisted to `~/.ggcode/provider_auth.json` using two types of keys:

| Key format | Scope | Purpose |
|------------|-------|---------|
| `mcp:<serverName>` | Per-server | Server-specific credential. Takes **priority** on load. |
| `mcp-shared:<issuer>\|<resource>` | Shared (canonical) | Same-issuer fallback for servers that haven't been individually authenticated. |

**Load priority**: `mcp:<serverName>` first, then `mcp-shared:<issuer>|<resource>`.

This dual-key design means:

- **First server** from an OAuth provider (e.g., `cf`) authenticates and seeds both keys.
- **Second server** from the same provider (e.g., `cf2`) automatically reuses the canonical key — no separate auth needed.
- **Reset Auth** on `cf2` deletes only `mcp:cf2` and temporarily skips the canonical fallback, forcing a fresh OAuth flow for a **different account** without affecting `cf`.

### Reset Auth (Switch Account)

To re-authenticate a specific MCP server with a different account:

**TUI**: Open the `/mcp` panel, highlight the server, press `a` and confirm.

**Desktop**: Go to Settings > MCP Servers, click the key icon next to an HTTP/WS server.

This will:
1. Unregister all existing tools (clears stale metadata like embedded account IDs).
2. Disconnect the current connection.
3. Delete the server-name credential (`mcp:<serverName>`).
4. Temporarily skip the canonical (shared) credential.
5. Reconnect — the missing token triggers a 401, which starts a fresh OAuth flow.
6. The browser opens the provider's authorization page. **Log out of the old account and log into the desired account before authorizing.**
7. The new token is saved under `mcp:<serverName>`. The canonical key is left untouched.

### Token Refresh

When a token expires, ggcode automatically refreshes it using the stored refresh token. The refreshed token is saved only to the server-name key — the canonical key is never overwritten during refresh (it may belong to a different account).

### Multiple Same-URL Servers

You can configure multiple MCP servers pointing to the same URL but authenticated with different accounts:

```yaml
mcp_servers:
  cf:
    name: cf
    type: http
    url: https://mcp.cloudflare.com/mcp
  cf2:
    name: cf2
    type: http
    url: https://mcp.cloudflare.com/mcp
```

Each server registers tools with distinct names (e.g., `mcp__cf__execute` vs `mcp__cf2__execute`) and distinct descriptions (e.g., different embedded account IDs), so the agent can correctly target the right account when you mention a specific server name.

## Listing Cache

Servers implementing the MCP 2026-07-28 spec (SEP-2549) attach a `ttlMs` freshness hint to `tools/list`, `prompts/list`, `resources/list` and `resources/read` results. When present, ggcode serves repeated listings from a short-lived cache instead of re-polling the server, which cuts startup latency and network chatter with spec-compliant servers.

- The cache lives per server connection and expires automatically after `ttlMs`.
- `notifications/tools/list_changed`, `notifications/prompts/list_changed`, `notifications/resources/list_changed` and `notifications/resources/updated` invalidate the affected entries immediately, so hot tool refreshes still observe fresh data.
- Re-initializing a connection (including reconnects) clears the whole cache.
- Servers that do not send `ttlMs` (all pre-2026-07-28 servers) are never cached — behavior is unchanged for them.

Separately, the **startup listing cache** (`~/.ggcode/mcp-listing/`) is what makes lazy start possible: it stores each server's last discovered tools, prompts and resources so a new session can register its MCP tools before the server process exists. It is written after every successful handshake and read only when no instance of that config is running in the current process; the first tool call then verifies it against the live server (see "Auto-Start and Shared Instances").

## Agent Plugins (agent-plugins.org)

Repositories may ship MCP servers as [Agent Plugins](https://agent-plugins.org)
packages (open standard published 2026-08 by OpenAI, AWS, Cursor, GitHub,
VS Code, and Vercel). A plugin lives in `.agent-plugins/<dir>/` with a
required `plugin.json` manifest and an optional `mcp.json` (Claude
`mcpServers` shape; `streamable-http` maps to the native `http` transport):

```
.agent-plugins/
  toolkit/
    plugin.json        {"name": "toolkit", "$schema": "https://agent-plugins.org/schema/v1.json"}
    skills/            optional agentskills.io skills (see /skills docs)
    mcp.json           {"mcpServers": {"linter": {"type": "stdio", "command": "run", "args": ["--root", "${PLUGIN_ROOT}"]}}}
```

Plugin MCP servers are gated exactly like workspace `.mcp.json` entries:
they launch only after `ggcode mcp approve-project <name>` (or setting
`GGCODE_ALLOW_PROJECT_MCP=1`), because plugin content arrives with the
cloned repository. `${PLUGIN_ROOT}` expands to the plugin directory and
`${PLUGIN_DATA}` to `~/.ggcode/plugin-data/<name>/` in args and env values
only - never in command, url, or headers, per the spec. An invalid package
(bad or missing `plugin.json`) is skipped whole with a debug log; sibling
plugins are unaffected.
