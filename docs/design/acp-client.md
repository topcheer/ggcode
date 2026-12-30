# ACP Client: External Agents as Built-in Tools

```
MCP  = agent calls external tools   (ggcode -> MCP server)
ACP  = tool calls external agent    (ggcode -> ACP agent)
A2A  = agent calls another agent    (ggcode -> another ggcode instance)
```

ggcode acts as an ACP **host**: at startup it scans for installed ACP-compatible CLI agents, and the model reaches each of them through one built-in tool, `delegate`. The user can also ask for it directly ("let copilot analyze this").

## Where the code lives

| Piece | Location | Role |
|---|---|---|
| Client runtime | `github.com/topcheer/ggcode-acp-go` (separate module) | discovery (`KnownAgents`, overrides), process launch, JSON-RPC transport, `initialize` / `session/new` / `session/resume` / `session/prompt`, the read loop, `fs/*` and `session/request_permission` handling, Droid/Codex/Claude session variants |
| Adapter | `internal/acpclient/manager.go` | `ClientManager` / `Client` wrappers: logger to `debug.Log("acp-client")`, permission policy adapter, approval handler, event and result types in `internal/tool` terms |
| Tool | `internal/tool/delegate.go` | `DelegateTool` (`agent`, `prompt`, optional `description`): sync or delegated-sub-agent execution |
| Wiring | `internal/agentruntime/subsystems.go` | `NewACPClientManager`, `RegisterDelegateTool` (registered only when at least one agent was discovered) |

The server side of the protocol (`internal/acp`) is a separate product surface; see `docs/guide/acp.md`. For the module boundary and the runtime flow see `docs/guide/acp-go-integration.md`.

## Design

### Discovery and lazy clients

`acpgo.Discover` looks for the `KnownAgents` binaries (pi, codex, claude, gemini, cursor, copilot, droid, fast-agent, kilocode, kimi, kiro, opencode, qoder, qwen, trae, ggcode) on `$PATH`, merged with any user overrides (`MergeAgentRegistry`). Discovery only finds the binary; the process is started and the ACP handshake (`initialize`, capabilities, auth) runs on first use through `ClientManager.Get(ctx, name)`. The working directory is pushed into the manager before every delegation so a session/workspace switch reaches the agent.

### One `delegate` tool, not `delegate_to_<name>` per agent

The tool description and its `agent` enum are rendered from `ClientManager.Available()`. One tool keeps the tools array small and stable; a per-agent tool would add or remove a definition whenever an agent is installed, and the tools array sits at the head of the cached prompt prefix. For the same reason `Available()` returns a **sorted** list (`acpclient/manager.go`) and the description sorts again - the bytes must be identical on every run (`TestDelegateToolDefinitionIsDeterministic`, see `prompt-prefix-cache.md`).

The description tells the model when *not* to delegate: external delegation costs several times the tokens and latency of doing the work with local tools, and the delegate needs the full context in the prompt because follow-up instructions are unreliable.

### Permission and filesystem requests

The agent process is driven through the ggcode permission policy, not around it:

- `permissionPolicyAdapter.Check(toolName, input)` maps `permission.Allow` / `Deny` / anything else to the ACP decision `Allow` / `Deny` / `Ask`; `AllowedPathForTool` gates `fs/read_text_file` and `fs/write_text_file` the same way ggcode's own file tools are gated.
- The approval handler wired by `NewACPClientManager` lets the host surface a permission prompt (`session/request_permission`, Droid's permission and ask-user methods) through the normal approval UI.

### Sync and delegated execution

- Without a sub-agent manager, `delegate` runs `Client.Prompt` synchronously and returns `formatDelegateOutput` (agent text plus a tool-call summary).
- With one, `executeAsync` spawns a sub-agent entry (`subagent.Manager.Spawn`, the manager's limits and timeout apply), closes the client when the run ends, streams the agent's events into the sub-agent record, and preserves already-streamed text if the goroutine panics. The result tells the model to follow the run with `wait_agent` / `list_agents`.
- A rejected spawn (limit, budget, shutdown) is reported as an error result and the client is closed; it never starts the goroutine.

### Sessions and cost attribution

`Client.Prompt` opens a `session/new` (Droid's Factory protocol has its own session path) in the current working directory; `Client.ResumeSession` restores a known session id when a caller has one. `CloseAll` on shutdown ends every process. Delegates authenticate and bill with their own credentials - nothing is configured on the ggcode side, and the usage is the external agent's, not ggcode's.

## Related files

- `internal/tool/delegate.go`, `delegate_order_test.go`, `delegate_reliability_test.go`
- `internal/acpclient/manager.go`
- `cmd/ggcode/tui2_open.go`, `peer_seat.go`, `tui2_session_continuity.go` - frontends install the approval handler on the manager and close every agent process on shutdown
