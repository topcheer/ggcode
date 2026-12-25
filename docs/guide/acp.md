# ggcode ACP (Agent Client Protocol) Support

ggcode supports the Agent Client Protocol (ACP), allowing it to be used as an AI coding agent in JetBrains IDEs, Zed, and other ACP-compatible editors.

For the standalone ACP client library ggcode uses to delegate to other agents, and the boundary between it and this agent side, see [ggcode-acp-go integration](acp-go-integration.md).

## What is ACP?

ACP is a standard protocol developed by JetBrains and Zed Industries for communication between IDEs (clients) and AI coding agents. It uses JSON-RPC 2.0 over stdio.

## Quick Start

### 1. Install ggcode

```bash
# Go install
go install github.com/topcheer/ggcode/cmd/ggcode@latest

# Or download from GitHub Releases
```

### 2. Configure ggcode

Set up your API key in `~/.ggcode/ggcode.yaml`:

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

### 3. Use with JetBrains IDE

1. Open Settings → Tools → Agent Client Protocol
2. Click "Add Agent"
3. Set the command to: `ggcode acp`
4. Click OK

### 4. Use with Zed

Add to your Zed `settings.json`:

```json
{
  "agent": {
    "providers": [
      {
        "name": "ggcode",
        "command": "ggcode",
        "args": ["acp"]
      }
    ]
  }
}
```

### 5. Use with Visual Studio Code

Install an ACP client extension such as [ACP Client](https://marketplace.visualstudio.com/items?itemName=formulahendry.acp-client) (MIT; also on Open VSX for Cursor, Windsurf and Trae). Run the command **ACP: Add Agent Configuration** with the name `GGCode`, the command `ggcode` and the argument `acp` - or add the entry to `acp.agents` in `settings.json` yourself:

```json
"acp.agents": {
  "GGCode": {
    "command": "ggcode",
    "args": ["acp"]
  }
}
```

Open the ACP panel, pick **GGCode** and start a conversation.

> **Known in v1.3.304 and earlier, fixed by [#6012](https://github.com/topcheer/ggcode/pull/6012)** - on those versions `ggcode acp` answers `session/prompt` before the turn ends, so a client that follows the ACP spec strictly (this extension bundles the official SDK) shows the turn as finished immediately. The reply still streams into the panel, but it is not rendered as Markdown or kept in the panel history (it is gone after the window is reloaded), and a running turn cannot be stopped from the UI. Opening a saved session from the **Agents** view never finishes: `session/load` gets a response with neither `result` nor `error`, so the panel stays on "Loading session...". Both were observed in VS Code with ACP Client 0.2.0 against v1.3.304. #6012 makes `session/prompt` answer only once the turn has ended and gives `session/load` a proper result. See [#6009](https://github.com/topcheer/ggcode/issues/6009).

## How It Works

When you open a chat panel in your IDE, the IDE starts a `ggcode acp` process and communicates via JSON-RPC 2.0 over stdin/stdout:

```
┌─────────────────────────┐
│  IDE (JetBrains / Zed)  │
│  Chat Panel             │
└───────────┬─────────────┘
            │ stdin/stdout (JSON-RPC 2.0)
            ▼
┌─────────────────────────┐
│  ggcode acp             │
│                         │
│  Transport              │◄── initialize, session/new
│  Protocol Handler       │◄── session/prompt (user messages)
│  Agent Loop             │◄── session/cancel
│    ├── Streaming events │──► session/update (text, tool calls)
│    ├── Tool formatting  │──► "Read /tmp/test.go" (not "read_file")
│    ├── ask_user routing │──► session/request_permission (choices)
│    └── Permission checks│──► session/request_permission (approve)
│  Tool System            │
│  Session Persistence    │
└─────────────────────────┘
```

### Message Flow

1. **IDE → ggcode**: `initialize` → exchange capabilities
2. **IDE → ggcode**: `session/new` → create session with project CWD
3. **IDE → ggcode**: `session/prompt` → user sends a message
4. **ggcode → IDE**: `session/update` (agent_message_chunk) → streaming text response
5. **ggcode → IDE**: `session/update` (tool_call) → tool starts executing
6. **ggcode → IDE**: `session/update` (tool_call_update) → tool completed/failed with formatted title
7. **ggcode → IDE**: `session/request_permission` → ask for approval (dangerous tools)
8. **ggcode → IDE**: response to `session/prompt` (`stopReason` `end_turn`, or `cancelled` after `session/cancel`) → the turn is over. It is sent only after the last update of the turn, so a client can treat it as the end-of-turn signal. A turn that fails is answered with a JSON-RPC error instead. ggcode sends no `session/prompt_complete`: it is not in the ACP schema, and official clients report an unknown method for it.
9. **Repeat 3–8** until the task is done

Opening a saved session (`session/load`) replays its history first: every message and tool call comes back as the same `session/update` notifications, and only then is `session/load` answered with the session's modes and config options.

Once the response to `session/new`, `session/load` or `session/resume` is out, two more notifications follow: an `available_commands_update` with the slash commands the session offers (when it has any) and a `usage_update` with the context the session starts with.

### What a Session Runs On

An ACP session runs on the same runtime as the interactive app, not on a reduced one:

- **System prompt**: the application's own prompt. It names the session's tools, carries the skills section, the reply-language and output-style settings, the mode guidance, the project sections (overview, commands, toolchain, symbols, dependencies) and the memory pointer; the live repository state (branch, HEAD, uncommitted files) rides each turn.
- **Tools**: the built-in tools plus memory (`save_memory`, `delete_memory`, `list_memory`, `memory_recall`), recall (`recall_experience`, `recall_toolflow`, `recall_compacted`), `symbols`, `config`, compaction (`compact_context`), skills (`skill`, `create_skill`) and the sub-agent family (`spawn_agent`, `wait_agent`, `list_agents`, `cancel_agent`, `llm_call`, `best_of_n`, `workflow_run`, the named-agent tools).
- **Skills**: the skill directories the TUI reads - bundled, `~/.ggcode/skills`, `~/.ggcode/commands`, the project's `.ggcode/skills` and `.ggcode/commands`, plugins - for the session's own directory.
- **MCP servers and plugins**: the `mcp_servers` of `ggcode.yaml` (after the project gate), in-process and gRPC plugins, and the MCP meta tools (`list_mcp_capabilities`, `get_mcp_prompt`, `read_mcp_resource`). The servers a client passes to `session/new` or `session/load` belong to that session alone.
- **Model setup**: the configured fallback chain, the endpoint's limits, the auxiliary model, reasoning level and verification settings.

Each session holds its own tool scope. What it adds - its MCP servers, the tools bound to the turn's agent, its `ask_user` dispatcher - is invisible to the other sessions of the process, and a session that lives in another directory than the process gets that directory's skills and project memory.

### Record Tapes (`GGCODE_LLM_TAPE=record:`)

With `GGCODE_LLM_TAPE=record:<path>` every agent the process builds - one per session, plus the sub-agents a session spawns - records its LLM traffic to `<path>` (see [Environment variables](environment-variables.md)). The ACP front-end is the one front-end that does not close those record handles when a session ends or when its runtime core shuts down: the core has a single agent slot and an ACP process has one agent per session, so nothing is bound and the tapes live for the process lifetime, released at exit. Recording is unbuffered (every entry is appended as it happens), so a tape is complete up to the last request without an explicit close; the cost is one open handle per agent for the life of the process, plus one per model switch - a switch's superseded tape is retired on the agent and, under ACP, released only at exit as well.

### Tool Call Display

Tool calls appear in the IDE with human-readable titles, the same format as the TUI:

| Raw tool call | IDE displays |
|---|---|
| `read_file {"path":"/src/main.go"}` | `Read /src/main.go` |
| `edit_file {"file_path":"/src/main.go",...}` | `Edit /src/main.go` |
| `write_file {"path":"/src/new.go",...}` | `Write /src/new.go` |
| `run_command {"command":"go test ./..."}` | `go test ./...` |
| `search_files {"pattern":"TODO"}` | `Search TODO` |
| `git_diff {"cached":true}` | `Diff --cached` |
| `web_search {"query":"golang"}` | `Search golang` |
| `ask_user {"prompt":"Which file?"}` | Shows choice dialog in IDE |

Status updates show `pending` → `completed` or `failed`. Tool results are not sent to the IDE — only the formatted title and status.

### User Interaction (ask_user)

When the LLM needs to ask a question, it uses the `ask_user` tool. In ACP mode this is routed to the IDE:

- **Single/multi choice questions** → displayed as options in a permission dialog
- **Text input questions** → not supported by the permission UI, so the LLM falls back to asking in plain text within the conversation
- **User cancels** → the LLM is told the user dismissed the question and re-asks in plain text

### Permission Model

A session runs in one of two modes, the same two the TUI offers:

| Mode | Behavior |
|------|----------|
| `supervised` (default) | Most tool calls flow. What asks is what the TUI asks for: a tool gated by `tool_permissions`, an extremely dangerous command, credential exfiltration, a persistence-backdoor write - and every file write, which is confirmed with its diff |
| `bypass` | Nothing is gated except system-level destructive commands and persistence-backdoor writes |

The picker (`modes.availableModes` and the `mode` config option) is the application's own list, so `auto` and `autopilot` are not offered. They are still accepted as legacy aliases (`auto` → `supervised`, `autopilot` → `bypass`) and reported back in that form. A session starts in `default_mode`.

A session's permissions are the application's interactive ones: `tool_permissions`, `allowed_dirs` and `~/.ggcode/permission_rules.json` apply exactly as in the TUI, and an **Always allow** answer in the IDE is written to that same file, so every ggcode front-end shares it.

The session's sub-agents inherit that policy: `spawn_agent`, `use_namedagent` and the other spawn paths read it when the child is created, so a mode switch (`session/set_mode`, `session/set_config_option`, or the model's `switch_mode`) reaches sub-agents spawned afterwards. A sub-agent never gets the session's client approval bridge, though: a tool call the inherited policy marks **Ask** fails closed with an explicit "no approval handler" denial instead of prompting the IDE on the parent's behalf or running ungated.

Switching sends a `current_mode_update` notification, whichever side changed the mode: the client through `session/set_mode` or `session/set_config_option`, or the model through its `switch_mode` tool. A `config_option_update` with the complete configuration state follows, so that a client reading `configOptions` sees the new value too.

### Configuration Options

`session/new`, `session/load` and `session/resume` answer with the session's configuration state, and `session/set_config_option` changes it:

| Option | Category | Values |
|--------|----------|--------|
| `mode` | `mode` | The modes above |
| `model` | `model` | Every model the configuration can run, the session's endpoint first. A value is `vendor/endpoint/model`; a model name alone is accepted when exactly one endpoint has it |
| `thought_level` | `thought_level` | `auto`, `low`, `medium`, `high` - offered where the model takes a reasoning level (the TUI's `/effort`) |

The model choice belongs to the session. It applies to the turn in flight from its next model call, to every later turn, and it is stored with the session; `ggcode.yaml` is not rewritten, so other sessions and the TUI keep their model. An endpoint that cannot run (no credentials) is not listed, and a value that is not one of the listed choices, or a model that cannot run, is `-32602`.

### Errors

Failed requests are answered with the JSON-RPC codes the ACP spec defines:

| Code | When |
|------|------|
| `-32600` | A request other than `initialize` arrived before initialization |
| `-32601` | A method ggcode does not implement |
| `-32602` | Malformed parameters; an unknown mode id; a config option or value ggcode did not declare |
| `-32002` | A request names a session that is not active, with `data.sessionId` |
| `-32000` | A prompt arrived before the negotiated authentication completed |

Closing a session that does not exist succeeds.

## Protocol Support

ggcode implements ACP protocol version 1 with the following capabilities:

| Feature | Status |
|---------|--------|
| `initialize` | ✅ Supported |
| `authenticate` | ✅ Supported (env_var + agent) |
| `session/new` | ✅ Supported (with CWD validation); answers the mode state and config options |
| `session/prompt` | ✅ Supported (streaming) |
| `session/cancel` | ✅ Supported |
| `session/load` | ✅ Supported (replays history first; follows the client's `cwd`) |
| `session/resume` | ✅ Supported |
| `session/close` | ✅ Supported (idempotent) |
| `session/list` | ✅ Supported (with titles) |
| `session/set_mode` | ✅ Supported (`modeId`) |
| `session/set_config_option` | ✅ Supported: `mode`, `model` and `thought_level` selectors |
| `session/set_title` | ✅ Supported (`sessionCapabilities.title`); also renames a session that is not active |
| `session/update` notifications | ✅ `agent_message_chunk`, `agent_thought_chunk`, `user_message_chunk`, `tool_call`, `tool_call_update`, `current_mode_update`, `config_option_update`, `session_info_update`, `available_commands_update`, `usage_update` |
| `session/request_permission` | ✅ Names the tool call (`toolCallId`, arguments, locations); allow / always allow / reject |
| MCP servers | ✅ The configuration's servers and the servers a session is given |
| Tool calls | ✅ Full tool system with formatted display |
| ask_user | ✅ Routed through IDE permission dialog |
| Image support | ✅ Advertised when the configured model takes images |
| Usage and cost | ✅ `usage_update` with the context in use, its window and the cumulative cost |
| Slash commands | ✅ `available_commands_update`; a command sent as `/name args` runs as its template |

The wire follows the ACP v1 schema: `modes.currentModeId` / `modes.availableModes`, select options as `{value, name}`, images as `{type, mimeType, data}`. The pre-conformance keys (`modes` / `current`, option `id`, `imageMime` / `imageData`, `authMethodId`, set_mode's `mode`) are no longer sent and are still accepted on input.

### Session Titles

The first user message titles the session the way the TUI titles it (markup, links and code are stripped, the first sentence is kept); the title is announced at once as a `session_info_update` and returned by `session/list`. A message that says nothing about the task (`hi`, `test`) is titled from the first run instead (`Agent task (N tool calls)`).

`session/set_title` lets the client name a session. The title is trimmed, collapsed and capped, the stored title is returned, and from then on the agent leaves it alone. The session need not be active: one found through `session/list` is renamed where it is stored. A title without text is `-32602`, an unknown session `-32002`. `session_info_update` carries an `updatedAt` timestamp next to the title.

### Usage and Cost

A `usage_update` reports the context a session has in use: `used` tokens of a window of `size`, plus the session's cumulative `cost` in USD when its models have metered rates (a subscription or coding plan has no per-token price, so no cost is sent). One goes out when a session is set up, after each model response and at the end of a turn. The figures are the session's - they carry over from turn to turn and are stored with the session, so a loaded session reports what its last turn left.

### Slash Commands

A session tells the client the commands the user may send it (`available_commands_update`): the user's own commands, by name without the slash, with a hint of what follows the name. A command the user picks arrives as the prompt `/name args` and runs as the command's template, as it does when typed into the TUI. A command file added or removed while the IDE is open shows up in the list without a restart.

## Authentication

### Environment Variable (Recommended)

Set your API key as an environment variable:

```bash
export GGCODE_API_KEY=your-api-key
```

### Agent Auth (GitHub Device Flow)

When using ACP with an IDE, you can authenticate through ggcode's built-in GitHub Device Flow. The IDE will display a code and URL for you to complete authentication.

## Advanced Configuration

### ACP-specific settings in `ggcode.yaml`:

```yaml
acp:
  enabled: true
  log_level: info
```

### Custom System Prompt

```yaml
system_prompt: "You are a helpful coding assistant."
```

### Tool Permissions

In ACP mode a session's permissions come from the same settings as the TUI's: `tool_permissions` (ask / allow / deny per tool), `allowed_dirs` and the persisted always-allow rules (see [Permission Model](#permission-model)). A tool set to `ask` is approved in the IDE before it runs.

## Multiple Instances & Workspaces

ggcode ACP fully supports running multiple instances simultaneously. Each IDE window starts its own independent `ggcode acp` process via stdio, so there is no conflict between instances.

### How It Works

```
JetBrains Window A (Project X)          JetBrains Window B (Project Y)
         │                                          │
    ggcode acp                                 ggcode acp
         │                                          │
   Session CWD: /projects/x                  Session CWD: /projects/y
   Sessions: ~/.ggcode/acp-sessions/a1b2c3/   Sessions: ~/.ggcode/acp-sessions/d4e5f6/
```

Each instance is completely independent — no shared state, no IM bridge, no daemon dependency.

### Per-Workspace Configuration

**Option 1: Project-level config file (auto-discovered)**

Create `ggcode.yaml` or `.ggcode/ggcode.yaml` in your project root:

```yaml
# .ggcode/ggcode.yaml — project-specific config
vendor: anthropic
model: claude-sonnet-4-20250514
system_prompt: "You are an expert in this project's codebase."
allowed_dirs:
  - .
```

ggcode will automatically discover this config when started from the project directory.

**Option 2: Explicit config via --config flag**

Configure the IDE agent command as:

```
ggcode --config /path/to/project-config.yaml acp
```

**Option 3: Per-instance flags**

```
ggcode acp --vendor anthropic --model claude-sonnet-4-20250514
```

### Per-Workspace MCP Servers

Each `session/new` request can specify its own MCP servers, next to the ones `ggcode.yaml` names:

```json
{
  "method": "session/new",
  "params": {
    "cwd": "/projects/my-app",
    "mcpServers": [
      {
        "name": "project-tools",
        "command": "node",
        "args": ["mcp-server.js"],
        "env": [{"name": "PROJECT_ROOT", "value": "/projects/my-app"}]
      }
    ]
  }
}
```

### Session Isolation

- Sessions are persisted per-workspace under `~/.ggcode/acp-sessions/<workspace-hash>/`
- Session IDs are cryptographically random (128-bit) — no collision risk
- Each process instance manages its own sessions independently
- Each session has its own tool scope, skills, sub-agents, model and thought level; nothing one session registers is visible to another
- The process stays out of the machine-wide session-index host election: one agent process serves one editor window and goes away with it

## What ACP Does NOT Include

ACP mode is a focused IDE integration. The following features from daemon/TUI mode are intentionally excluded:

| Feature | Available in ACP? | Why |
|---------|-------------------|-----|
| TUI (terminal UI) | ❌ | IDE provides the chat UI |
| IM (instant messaging) | ❌ | IDE is the communication channel |
| WebUI | ❌ | IDE provides the interface |
| A2A (agent-to-agent) | ❌ | Single-agent per IDE window |
| Daemon bridge | ❌ | Stateless process per IDE window |
| Swarms and persistent teams (`team_*`, `teammate_*`, `swarm_task_*`) | ❌ | Their surfaces are TUI panels; the prompt does not advertise them here |
| Plan mode (`enter_plan_mode` / `exit_plan_mode`) | ❌ | Plan mode is a TUI workflow; the modes above are the ones offered |
| Cron jobs, file-watch triggers, intentions, the task board | ❌ | They need a session that outlives the IDE window |
| The resident memory curator | ❌ | Only the TUI starts one; a memory an ACP session saves through `save_memory` is curated by the next TUI start |
| `lanchat`, `delegate` to external CLI agents | ❌ | LAN and multi-agent setups of the TUI |

If you need IM, WebUI, or A2A features, use `ggcode` (TUI) or `ggcode daemon` mode instead.

## Troubleshooting

### "missing api key" error

Ensure your API key is configured in `ggcode.yaml` or set as an environment variable.

### No response from agent

Check stderr for error messages:
```bash
ggcode acp 2>acp.log
```

### Protocol errors

ACP uses stdout exclusively for JSON-RPC messages. If you see non-JSON output on stdout, please report it as a bug.

### Checking a build against the wire

`scripts/acp_e2e/run.sh` builds the binary and drives the real `ggcode acp` process over stdio against a fake model. It checks the handshake, the mode state and switching, the error codes above, permission requests (including an **Always allow** landing in the rules file), session titles, `session/load`, and that SIGTERM ends the process; then, with a fake MCP server as well, that a session runs on the app's runtime: its prompt and tools, slash commands, usage updates, the model and thought-level selectors, `session/set_title`, a configured MCP server reaching the session, and two sessions keeping their own state. With `ACP_E2E_SDK_DIR` pointing at the official `@agentclientprotocol/sdk` package, the same checks run through that SDK, which validates every message with the schemas real clients use. It needs Python 3 (and Node for the SDK part); pass a binary path to check a build you already have.

### Tool calls not showing in IDE

Make sure your IDE supports ACP v1 and displays `session/update` notifications with `tool_call` / `tool_call_update` types.

## References

- [ACP Official Documentation](https://agentclientprotocol.com/)
- [ACP GitHub](https://github.com/agentclientprotocol/agent-client-protocol)
- [ACP Registry](https://github.com/agentclientprotocol/registry)
- ggcode's registry entry lives in `acp-registry/agent.json`; regenerate it for a release with `scripts/release/acp-registry-entry.py vX.Y.Z`
