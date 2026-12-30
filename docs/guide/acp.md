# ggcode ACP (Agent Client Protocol) Support

ggcode speaks the Agent Client Protocol (ACP), so IDEs (JetBrains, Zed, VS Code with an ACP client extension) can run it as their coding agent. ACP is JSON-RPC 2.0 over stdio between the IDE (client) and the agent. For the ACP client library ggcode uses to delegate to other agents, see [ggcode-acp-go integration](acp-go-integration.md).

## Quick Start

Install ggcode (`go install github.com/topcheer/ggcode/cmd/ggcode@latest` or a release download) and configure a provider in `~/.ggcode/ggcode.yaml`:

```yaml
vendor: openai
endpoint: default
vendors:
  openai:
    endpoints:
      default:
        protocol: openai
        base_url: https://api.openai.com/v1
        api_key: ${OPENAI_API_KEY}
```

Register `ggcode acp` with the editor:

- **JetBrains**: Settings -> Tools -> Agent Client Protocol -> Add Agent, command `ggcode acp`.
- **Zed** (`settings.json`): `{"agent": {"providers": [{"name": "ggcode", "command": "ggcode", "args": ["acp"]}]}}`
- **VS Code**: an ACP client extension such as [ACP Client](https://marketplace.visualstudio.com/items?itemName=formulahendry.acp-client) (also on Open VSX); command **ACP: Add Agent Configuration** with name `GGCode`, command `ggcode`, argument `acp` - or `"acp.agents": {"GGCode": {"command": "ggcode", "args": ["acp"]}}` in `settings.json`.

Flags: `--vendor`, `--endpoint`, `--model` override the config for the process; `--config <path>` (a global flag) selects another config file. There are no ACP-specific config keys.

## How It Works

The IDE starts one `ggcode acp` process per window and talks JSON-RPC over stdin/stdout (stdout carries JSON-RPC only; logs go to stderr). One turn:

1. `initialize` (capabilities), `session/new` (session with the project CWD).
2. `session/prompt` with the user's message.
3. `session/update` notifications: `agent_message_chunk` (streaming text), `tool_call` / `tool_call_update` (tool start and completion with a formatted title), `session/request_permission` for gated calls.
4. The `session/prompt` response (`stopReason` `end_turn`, or `cancelled` after `session/cancel`) is sent only after the last update of the turn, so a client can treat it as the end-of-turn signal; a failed turn is answered with a JSON-RPC error. ggcode sends no `session/prompt_complete` (not in the ACP schema).

`session/load` replays the saved history as the same `session/update` notifications before it answers. After `session/new`, `session/load` and `session/resume` an `available_commands_update` (the session's slash commands, when it has any) and a `usage_update` follow.

### What a session runs on

An ACP session runs on the application's runtime, not a reduced one: the application's system prompt (tools, skills section, language and output-style settings, mode guidance, project sections, memory pointer; the live repository state rides each turn); the built-in tools plus memory (`save_memory`, `delete_memory`, `list_memory`, `memory_recall`), recall (`recall_experience`, `recall_toolflow`, `recall_compacted`), `symbols`, `config`, `compact_context`, `skill` / `create_skill` and the sub-agent family (`spawn_agent`, `wait_agent`, `list_agents`, `cancel_agent`, `llm_call`, `best_of_n`, `workflow_run`, the named-agent tools); the skill directories the TUI reads for the session's own directory; the `mcp_servers` of `ggcode.yaml`, in-process and gRPC plugins and the MCP meta tools; and the configured fallback chain, endpoint limits, auxiliary model, reasoning level and verification settings. Each session holds its own tool scope (its MCP servers, the tools bound to its turn's agent, its `ask_user` dispatcher); a session in another directory than the process gets that directory's skills and project memory.

With `GGCODE_LLM_TAPE=record:<path>` every agent the process builds (one per session, plus sub-agents) records its LLM traffic to `<path>`. The ACP front-end does not close those record handles when a session ends: the tapes live for the process lifetime and are released at exit (recording is unbuffered, so a tape is complete up to the last request). See [Environment variables](environment-variables.md).

### Tool call display

Tool calls appear with the same human-readable titles as the TUI (`read_file {"path":"/src/main.go"}` -> `Read /src/main.go`, `run_command {"command":"go test ./..."}` -> `go test ./...`, `git_diff {"cached":true}` -> `Diff --cached`, `ask_user` -> the IDE's choice dialog). Status goes `pending` -> `completed` or `failed`; tool results are not sent to the IDE, only title and status.

### `ask_user`

Choice questions are displayed as options in a permission dialog; free-text questions are not supported by that UI, so the model asks in plain text; a dismissed dialog tells the model, which re-asks in text.

### Permission model

| Mode | Behavior |
|------|----------|
| `supervised` (default) | What the TUI asks for: a tool gated by `tool_permissions`, an extremely dangerous command, credential exfiltration, a persistence-backdoor write - and every file write, confirmed with its diff |
| `bypass` | Nothing gated except system-level destructive commands and persistence-backdoor writes |

`modes.availableModes` is the application's own list (`auto` and `autopilot` are not offered; they are accepted as legacy aliases and reported back in that form). A session starts in `default_mode`. Permissions are the interactive ones - `tool_permissions`, `allowed_dirs`, `~/.ggcode/permission_rules.json` - and an **Always allow** answer in the IDE is written to that same file, shared by every front-end.

Sub-agents (`spawn_agent`, `use_namedagent`, the other spawn paths) inherit the policy at creation, so a mode switch reaches those spawned afterwards. A sub-agent never gets the client approval bridge: a call the inherited policy marks **Ask** fails closed with a "no approval handler" denial.

A mode switch by either side (`session/set_mode`, `session/set_config_option`, or the model's `switch_mode`) sends a `current_mode_update` notification followed by a `config_option_update` with the complete configuration state.

### Configuration options

`session/new`, `session/load` and `session/resume` answer with the configuration state; `session/set_config_option` changes it.

| Option | Category | Values |
|--------|----------|--------|
| `mode` | `mode` | The modes above |
| `model` | `model` | Every model the configuration can run, the session's endpoint first; a value is `vendor/endpoint/model`, a bare model name is accepted when exactly one endpoint has it. An endpoint that cannot run (no credentials) is not listed |
| `thought_level` | `thought_level` | `auto`, `low`, `medium`, `high` where the model takes a reasoning level (the TUI's `/effort`) |

The model choice belongs to the session: it applies from the next model call, persists with the session, and `ggcode.yaml` is not rewritten. An undeclared option or value is `-32602`.

### Errors

| Code | When |
|------|------|
| `-32600` | A request other than `initialize` arrived before initialization |
| `-32601` | A method ggcode does not implement |
| `-32602` | Malformed parameters; an unknown mode id; an undeclared config option or value; an empty title |
| `-32002` | A request names a session that is not active, with `data.sessionId` |
| `-32000` | A prompt arrived before the negotiated authentication completed |

Closing a session that does not exist succeeds.

## Protocol Support

ACP protocol version 1:

| Feature | Status |
|---------|--------|
| `initialize` | Supported |
| `session/authenticate` | Method `agent` (GitHub Device Flow) or `api-key` (env var `GGCODE_API_KEY`) |
| `session/new` | Supported (CWD validated); answers the mode state and config options |
| `session/prompt` | Supported (streaming) |
| `session/cancel` | Supported |
| `session/load` | Supported (replays history first; follows the client's `cwd`) |
| `session/resume` | Supported |
| `session/close` | Supported (idempotent) |
| `session/list` | Supported (with titles) |
| `session/set_mode` | Supported (`modeId`) |
| `session/set_config_option` | `mode`, `model`, `thought_level` |
| `session/set_title` | Supported (`sessionCapabilities.title`); also renames a session that is not active |
| `session/update` notifications | `agent_message_chunk`, `agent_thought_chunk`, `user_message_chunk`, `tool_call`, `tool_call_update`, `current_mode_update`, `config_option_update`, `session_info_update`, `available_commands_update`, `usage_update` |
| `session/request_permission` | Names the tool call (`toolCallId`, arguments, locations); allow / always allow / reject |
| MCP servers | The configuration's servers and the servers a session is given |
| Image support | Advertised when the configured model takes images |

The wire follows the ACP v1 schema: `modes.currentModeId` / `modes.availableModes`, select options as `{value, name}`, images as `{type, mimeType, data}`. The pre-conformance keys (`modes` / `current`, option `id`, `imageMime` / `imageData`, `authMethodId`, set_mode's `mode`) are no longer sent and are still accepted on input.

**Titles.** The first user message titles the session the way the TUI does (markup, links and code stripped, first sentence kept; a message that says nothing about the task is titled from the first run, `Agent task (N tool calls)`); the title is announced as `session_info_update` (with `updatedAt`) and returned by `session/list`. `session/set_title` sets it (trimmed, collapsed, capped; the agent then leaves it alone) - also for a session found through `session/list`. An empty title is `-32602`, an unknown session `-32002`.

**Usage and cost.** `usage_update` reports `used` tokens of a window of `size` plus the session's cumulative `cost` in USD when its models have metered rates (no cost for subscription plans). It is sent when a session is set up, after each model response and at the end of a turn; the figures persist with the session.

**Slash commands.** `available_commands_update` lists the user's own commands (name without the slash, with a hint of what follows); a picked command arrives as the prompt `/name args` and runs as its template. A command file added or removed while the IDE is open shows up without a restart.

## Authentication

`session/authenticate` accepts method `api-key` (the `GGCODE_API_KEY` env var) or `agent` (ggcode's built-in GitHub Device Flow: the IDE shows a code and URL to complete).

## Multiple instances and per-workspace configuration

Each IDE window starts its own `ggcode acp` process; instances share nothing (no IM bridge, no daemon dependency). Sessions are persisted per workspace under `~/.ggcode/acp-sessions/<workspace-hash>/` with 128-bit random IDs; each session has its own tool scope, skills, sub-agents, model and thought level. The process stays out of the machine-wide session-index host election.

Per-workspace configuration:

- A `ggcode.yaml` or `.ggcode/ggcode.yaml` in the project directory is auto-discovered (`vendor`, `model`, `allowed_dirs: [.]`, ...).
- `ggcode --config /path/to/project-config.yaml acp` names a file explicitly.
- `ggcode acp --vendor anthropic --model <model>` overrides per process.

`session/new` (and `session/load`) can carry MCP servers for that session alone, next to the configured ones:

```json
{"method": "session/new", "params": {"cwd": "/projects/my-app",
  "mcpServers": [{"name": "project-tools", "command": "node", "args": ["mcp-server.js"],
                  "env": [{"name": "PROJECT_ROOT", "value": "/projects/my-app"}]}]}}
```

## What ACP does not include

| Feature | Why |
|---------|-----|
| TUI, WebUI, IM | The IDE is the chat UI and the channel |
| A2A, daemon bridge | One process per IDE window, no A2A server |
| Swarms and persistent teams (`team_*`, `teammate_*`, `swarm_task_*`) | TUI panels; the prompt does not advertise them |
| Plan mode (`enter_plan_mode` / `exit_plan_mode`) | A TUI workflow; the modes above are the ones offered |
| Cron jobs, file-watch triggers, intentions, the task board | They need a session that outlives the IDE window |
| The resident memory curator | Only the TUI and `--plain` runs start one; a memory saved here is curated by the next such start |
| `lanchat`, `delegate` | LAN and multi-agent setups of the TUI |

Use the TUI or `ggcode daemon` for those.

## Troubleshooting

- **missing api key**: configure the provider in `ggcode.yaml` or export `GGCODE_API_KEY`.
- **No response**: read stderr (`ggcode acp 2>acp.log`); stdout is reserved for JSON-RPC, so non-JSON output there is a bug.
- **Tool calls not showing**: the client must support ACP v1 and render `tool_call` / `tool_call_update`.

`scripts/acp_e2e/run.sh` drives the real `ggcode acp` process over stdio against a fake model (and a fake MCP server): handshake, mode state and switching, error codes, permission requests (including an **Always allow** landing in the rules file), titles, `session/load`, SIGTERM, the session runtime (prompt, tools, slash commands, usage updates, model and thought-level selectors, a configured MCP server reaching the session, two sessions keeping their own state). With `ACP_E2E_SDK_DIR` pointing at the official `@agentclientprotocol/sdk` package the same checks run through that SDK. It needs Python 3 (and Node for the SDK part) and takes a binary path to check an existing build.

## References

- [ACP documentation](https://agentclientprotocol.com/), [spec repository](https://github.com/agentclientprotocol/agent-client-protocol), [registry](https://github.com/agentclientprotocol/registry)
- ggcode's registry entry: `acp-registry/agent.json`; regenerate for a release with `scripts/release/acp-registry-entry.py vX.Y.Z`
