# MCP Servers

MCP (Model Context Protocol) servers expose tools, resources and prompts to the agent - web search, browser automation, databases, GitHub, ...

## Install and manage

```bash
ggcode mcp install                                  # interactive wizard
ggcode mcp install my-server stdio npx -y @modelcontextprotocol/server-github
ggcode mcp install my-http http https://api.example.com/mcp
ggcode mcp install github stdio --env GITHUB_TOKEN=ghp_xxx -- npx -y @modelcontextprotocol/server-github
ggcode mcp install web-reader -t http https://mcp.example.com/api --header "Authorization: Bearer xxx"
ggcode mcp list
ggcode mcp uninstall my-server
```

Options: `-t, --transport <stdio|http|ws>` (default `stdio`), `--env KEY=VALUE`, `--header KEY:VALUE` (http/ws). Put `--` before the server command so its own flags are not read as installer flags. Servers start with ggcode; a failed start shows a warning in the TUI.

In the TUI, `/mcp` lists the servers (`enter` reconnect, `ctrl+d` enable/disable, `ctrl+f` refresh, `tab` list). `x` uninstalls after a confirmation and also removes the server's OAuth credential (`mcp:<name>` in `~/.ggcode/provider_auth.json`); the CLI uninstall removes only the configuration.

## Workspace `.mcp.json` and the project gate

A Claude-compatible `./.mcp.json` in the workspace and the `mcp.json` of Agent Plugins arrive with the cloned repository, so their servers are blocked until approved for this workspace:

```bash
ggcode mcp list-project                 # workspace servers and their gate status
ggcode mcp approve-project <name>...    # approve; bound to the command signature (a changed command needs re-approval)
ggcode mcp revoke-project <name>...
GGCODE_ALLOW_PROJECT_MCP=1 ggcode       # per-invocation bypass
```

Grants live in `~/.ggcode/instances/<hash>/mcp_project_grants.json`.

## Server options

```yaml
mcp_servers:
  - name: my-docs
    command: npx                       # stdio servers: command + args (+ env)
    args: ["-y", "@example/mcp-server-docs"]
    read_only: true
    stateless: false
    allow_tool_drift: false
    skip_osv_check: false
    oauth_client_id: ""
    oauth_client_secret: ""
  - name: remote
    type: http                         # stdio (default) | http | ws
    url: https://mcp.example.com/mcp
    headers: {Authorization: "Bearer ${MCP_TOKEN}"}
```

| Key | Effect |
|-----|--------|
| `read_only: true` | Blocks MCP tools whose name contains a write/create/delete/execute keyword: short roots (`set`, `put`, `post`, `run`, `exec`, `edit`, `move`) only as a whole word segment (`set_value`, `setValue` blocked; `get_dataset` allowed); longer keywords (`write`, `delete`, `create`, `update`, `insert`, `patch`, `execute`, `shell`, `rename`, `upload`, `install`, `deploy`, `upsert`) anywhere in the name. Blocked calls return an error result naming the read-only mode |
| `stateless: true` | MCP 2026-07-28 stateless mode: `Initialize` probes `server/discover` first; on success no handshake, every request carries the `_meta` envelope (protocol version, client info, capabilities) and the `MCP-Protocol-Version` header keeps working. A legacy server falls back to the unchanged initialize handshake. A version rejection (`-32022`, `data.supported`) is surfaced as `*mcp.UnsupportedProtocolVersionError` and retried once with a mutually supported version |
| `allow_tool_drift: true` | Suppresses the tool-definition drift alert (below); changes are only logged under `mcp-drift` |
| `skip_osv_check: true` | Skips the OSV malware gate (below) |

## Dynamic tool search

With 20 or more MCP tools registered, their schemas are hidden behind the `tool_search` meta-tool instead of travelling with every request. Its description lists the hidden servers with their tool names and the first sentence of each server's usage notes; a keyword search returns the full schemas of the matching tools (up to 10) and activates them for direct calls, and naming a hidden tool also activates it. Matching rules: a tool must match a strict majority of the keywords; a keyword of up to 3 characters must be a whole word (`cf`, `d1`); a keyword matching at least a quarter of the hidden tools (`api`, `get`, `list`) adds no rank; with a specific keyword in the query every result must hit at least one; filler words are ignored. `/tools` shows `tool_search` with the hidden-schema count, and the hidden set follows the live registry. Each search is an LLM turn and each activation grows the cached prefix, so prefer one complete query per task. `GGCODE_TOOL_SEARCH=off` always sends the full list; the 20-tool gate applies either way. Server usage notes are sent once per server, not per tool.

## Tool-definition drift alerts

ggcode hashes each server's tool definitions at first connection, stores the baseline in `mcp_baselines.json` under the config directory and re-checks it on every reconnect and `tools/list_changed`. A change after the baseline is reported through the host's alert channel (tool-name granularity); without a channel the baseline is kept so the drift is re-detected. Changes within 24 h of approval update the baseline silently.

## OSV malware gate

Before launching a package-runner command (`npx`, `bunx`, `pnpm dlx`, `uvx`, `uv tool run`) ggcode queries [OSV](https://api.osv.dev) for `MAL-*` advisories on the resolved package and version. A hit refuses the launch with the advisory IDs; when OSV is unreachable the server still starts with a one-time stderr warning. Verdicts are cached 24 h per package and version; project-scoped commands (`uv run`, `pnpm install`) are not gated.

## Dynamic refresh and subscriptions

- `notifications/tools/list_changed` re-fetches and re-registers the tools; `notifications/resources/list_changed` refreshes the resource list; logging and progress notifications go to the debug log.
- Servers advertising `resources.subscribe` (spec 2025-06-18) get a lazy `resources/subscribe` after each successful `read_mcp_resource` (deduplicated per URI); `notifications/resources/updated` is recorded as a freshness stamp; `resources/unsubscribe` runs when the connection closes.
- Advertised capabilities are cached at handshake and gate the feature calls: tools `listChanged`, resources `subscribe`/`listChanged`, prompts `listChanged`, logging (`logging/setLevel`), completions (`completion/complete` for prompt arguments and resource templates: reference, partial value, optional sibling arguments; up to 100 ranked values with `hasMore`).
- MCP 2026-07-28 subscription streams: on connect ggcode sends `subscriptions/listen` for tool/prompt/resource list changes and resource subscriptions, expects `notifications/subscriptions/acknowledged`, and on `-32601` downgrades permanently for that connection. Shutdown sends `notifications/cancelled` with the listen id; notifications for unknown or unacknowledged subscriptions are dropped. Transports: stdio streaming; HTTP probes and degrades; WebSocket keeps uncorrelated notifications.
- Listing cache: a `ttlMs` hint on `tools/list`, `prompts/list`, `resources/list`, `resources/read` results is honored per connection; the three `list_changed` notifications and `resources/updated` invalidate, re-initialize clears.
- Cancellation: when a request is interrupted or exceeds its deadline, `notifications/cancelled` (spec 2025-03-26) is sent with the request id; `initialize` is never cancelled.

## Server-to-client requests

| Method | Behaviour |
|--------|-----------|
| `sampling/createMessage` | Answered with the configured provider (messages, system prompt, max tokens capped at 4096; model, stop reason and text returned). Tool-enabled sampling (2025-11-25): `tools`/`toolChoice` are forwarded to the provider, the server executes the tool calls, ggcode relays `tool_use` blocks with stop reason `toolUse` and accepts `tool_result` in the follow-up; malformed requests get `-32602`. Refused when no provider is available; `mcp_sampling_disabled: true` turns it off |
| `elicitation/create` | Routed through the `ask_user` surface of the active frontend (TUI, IM, desktop, mobile); the schema is validated first - at most 20 fields, primitive types only (`string`, `number`, `integer`, `boolean`), message treated as untrusted - and rejected when no interactive broker exists |
| `tools/call` with the `task` option | A `resultType: "task"` descriptor is polled through `tasks/get` (honoring `pollInterval`, clamped to 200 ms - 10 s, 10 min total) and the result fetched with `tasks/result`; `-32602` on lookup surfaces as "expired or deleted". `ListTasks`/`GetTask`/`CancelTask`/`HasTasks` are gated on the `tasks` capability; client `tasks` support is declared in both handshakes. `failed`/`cancelled` become errors carrying `statusMessage`; `input_required` is reported, not auto-resolved |

## OAuth

For servers that require OAuth 2.1 (dynamic client registration, PKCE, browser authorization, token refresh) the `/mcp` panel shows an *MCP Device Authorization* block once the server reports **auth required**:

| Key | Action |
|-----|--------|
| `l` | Start the login: device-code grant when the server offers one (user code + verification URL shown; the code is copied) or the browser authorization-code flow (URL shown). Reconnects by itself after approval; closing the panel cancels; a second `l` is refused |
| `c` / `o` | Copy the code again / open the page in the browser |
| `a` | Reset auth (after a confirmation): forget the server's own credential and reconnect, which starts a fresh login |
| `x` | Uninstall (after a confirmation) |

Expired codes, denials and timeouts show their reason; the server's URL and response bodies never appear in the panel. Errors go to the debug log (`/debug`).

Tokens are stored in `~/.ggcode/provider_auth.json`: `mcp:<server>` (per server, takes priority) and `mcp-shared:<issuer>|<resource>` (shared fallback for servers of the same issuer). The first server of a provider seeds both; a second one reuses the shared key; **reset auth** deletes only `mcp:<server>` and skips the shared fallback, so the next login can use a different account (log out of the old one in the browser first). Refreshes update only the per-server key. Desktop: Settings > MCP Servers > *Reset OAuth (switch account)*.

Several servers may share a URL with different accounts; each registers its tools under its own name (`mcp__cf__execute`, `mcp__cf2__execute`).

## Agent Plugins (agent-plugins.org)

A plugin lives in `.agent-plugins/<dir>/` with a required `plugin.json` and an optional `mcp.json` (Claude `mcpServers` shape; `streamable-http` maps to `http`); its `skills/` directory is loaded as skills. Plugin servers pass the same project gate as `.mcp.json`. `${PLUGIN_ROOT}` (plugin directory) and `${PLUGIN_DATA}` (`~/.ggcode/plugin-data/<name>/`) expand in args and env values only. An invalid package is skipped with a debug log; siblings are unaffected.

```
.agent-plugins/toolkit/
  plugin.json   {"name": "toolkit", "$schema": "https://agent-plugins.org/schema/v1.json"}
  mcp.json      {"mcpServers": {"linter": {"type": "stdio", "command": "run", "args": ["--root", "${PLUGIN_ROOT}"]}}}
```
