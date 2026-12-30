# ggcode A2A agent card

ggcode has no checked-in agent card. Every running instance builds its A2A (Agent-to-Agent) card at runtime in `internal/a2a/server.go` (`NewServer`) and serves it over HTTP from the A2A server that `cmd/ggcode/root.go` (`startA2AServer`) starts. The code is the source of truth; this page describes what the card contains.

## Fetching the card

The A2A server listens on `a2a.host:a2a.port` from `ggcode.yaml` (default `0.0.0.0` and a free port chosen at start; the advertised URL uses the machine's preferred LAN IPv4). Fetch the card with `curl -s http://127.0.0.1:<port>/.well-known/agent.json`; the same document is served at `/.well-known/a2a.json` and `/.well-known/agent-card.json` as a plain GET without authentication. Every other request goes through the auth middleware (`X-API-Key`, `Authorization: Bearer`, or a client certificate — see [a2a-auth.md](docs/a2a-auth.md)).

## Card fields

| Field | Value |
|-------|-------|
| `name` / `description` | `ggcode` / `AI coding agent for <project_name>` |
| `url` | `http(s)://<host>:<port>` of the running server |
| `version` / `protocolVersion` | `1.0.0` (card schema version, not the release) / `1.0` |
| `provider` | `https://github.com/topcheer/ggcode`, organization `topcheer` |
| `capabilities` | `streaming: true`, `pushNotifications` (on unless disabled in config), plus the configured A2A extensions |
| `defaultInputModes` / `defaultOutputModes` | `text/plain` |
| `skills` | the six built-in skills below |
| `securitySchemes` / `security` | one entry per enabled auth scheme (see below) |
| `metadata` | workspace path, detected languages and frameworks, `has_git`, `has_tests`, project name |
| `signatures` | not emitted by ggcode; the client verifies signatures when a peer's card carries them (`internal/a2a/card_signature.go`) |

## Skills

`DefaultSkills()` in `internal/a2a/handler.go`; a task with any skill other than `full-task` runs in a child agent restricted to that skill's allowlist (`skillPermissions` in the same file).

| ID | Name | Description |
|----|------|-------------|
| `code-edit` | Code Editing | Read, write, and edit source files with diff support |
| `file-search` | File Search | Search files by name pattern, content, or glob |
| `command-exec` | Command Execution | Run shell commands with timeout and output capture |
| `git-ops` | Git Operations | Git status, diff, log, and branch operations |
| `code-review` | Code Review | Review code changes and provide feedback |
| `full-task` | Full Task Execution | Execute a complete coding task end-to-end |

## Security schemes

`rebuildSecuritySchemes()` in `internal/a2a/server.go` advertises the configured schemes; a connecting ggcode client reads `security` in order and picks the first one it has credentials for (`Client.NegotiateAuth` in `internal/a2a/client.go`).

| Scheme key | Type | Wire form |
|------------|------|-----------|
| `apiKey` | `apiKey` in header `X-API-Key` | `X-API-Key: <key>`; by default the shared LAN key `ggcode-lan-a2a-v1`, or `a2a.auth.api_key` / `a2a.auth.api_keys` |
| `bearer` | `http` bearer | `Authorization: Bearer <token>` validated against the configured OAuth2/OIDC issuer (`a2a.auth.oauth2` or `a2a.auth.oidc`) |
| `mutualTLS` | `mutualTLS` | TLS client certificate signed by the CA in `a2a.auth.mtls.ca_file` |

Related: protocol implementation in `internal/a2a/` (server, client, JSON-RPC handler, mDNS discovery, MCP bridge); user guide [docs/guide/a2a.md](docs/guide/a2a.md); authentication [docs/a2a-auth.md](docs/a2a-auth.md).
