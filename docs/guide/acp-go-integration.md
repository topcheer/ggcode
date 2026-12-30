# ggcode-acp-go integration

ggcode delegates to external ACP agents through the standalone client library `github.com/topcheer/ggcode-acp-go` (pinned in `go.mod`, currently `v0.1.6`). This document describes the boundary between the library and ggcode's own code.

## Boundary

```text
github.com/topcheer/ggcode-acp-go
  ├─ agent discovery (built-in registry + PATH lookup)
  ├─ transport (ACP over JSON-RPC 2.0 on stdio)
  ├─ protocol types
  ├─ client runtime (process lifecycle, prompt streaming, sessions)
  └─ permission and logger hooks

ggcode/internal/acpclient
  └─ adapter into ggcode's tool + permission interfaces

ggcode/internal/acp
  ├─ ACP server command path (`ggcode acp`)
  ├─ protocol handler
  ├─ auth
  ├─ session host/state
  └─ MCP bridge / ask_user / host-side behavior
```

`internal/acp` is the agent side (ggcode as an ACP agent, see [ACP](acp.md)); `internal/acpclient` plus the library are the client side (ggcode as an ACP client). The client runtime lives only in the library.

## Runtime flow

1. `internal/agentruntime/subsystems.go` creates `internal/acpclient.ClientManager` (discovery runs at construction).
2. The adapter constructs the library's `ClientManager` and maps ggcode permission decisions into the library's decision model.
3. If at least one agent was discovered, `RegisterDelegateTool` registers the `delegate` tool (see [Delegation](delegation.md)); with no agent on the system the tool is not offered.
4. `delegate` calls the adapter's `Get(name)` and gets an `internal/tool.ACPAgentClient`; prompt events and results are converted into `internal/tool.ACPPromptEvent` / `ACPPromptResult`.

The rest of the app never sees the library directly: `internal/tool.ACPAgentRegistry` / `ACPAgentClient` are the only interfaces in play.

## Adapter responsibilities

`internal/acpclient/manager.go` is intentionally small. It owns:

- debug logging bridged into `internal/debug`,
- permission policy adaptation from `internal/permission.PermissionPolicy`,
- approval callback adaptation,
- prompt event/result conversion into `internal/tool` types.

It does not implement process lifecycle, transport or discovery.

## Discovered agents

The library's built-in registry lists these launch targets; a target is offered only when its check binary is found on `PATH` (an absolute path outside the working directory):

| Agent | Check binary | Launched as |
| --- | --- | --- |
| `pi` | `npx` | `npx pi-acp@^0.0.26` |
| `codex` | `npx` | `npx -y @agentclientprotocol/codex-acp@^0.0.44` |
| `claude` | `npx` | `npx -y @agentclientprotocol/claude-agent-acp@^0.37.0` |
| `gemini` | `gemini` | `gemini --acp` |
| `cursor` | `agent` or `cursor-agent` | `agent acp` |
| `copilot` | `copilot` | `copilot --acp --stdio` |
| `droid` (aliases `factory-droid`, `factorydroid`) | `droid` | `droid exec --input-format stream-jsonrpc --output-format stream-jsonrpc` |
| `fast-agent` | `uvx` | `uvx fast-agent-mcp acp` |
| `kilocode` | `npx` | `npx -y @kilocode/cli@rc acp` |
| `kimi` | `kimi` | `kimi acp` |
| `kiro` | `kiro-cli` or `kiro-cli-chat` | `kiro-cli acp` |
| `opencode` | `npx` or `opencode` | `npx -y opencode-ai acp` |
| `qoder` | `qodercli` | `qodercli --acp` |
| `qwen` | `qwen` | `qwen --acp` |
| `trae` | `traecli` | `traecli acp serve` |
| `ggcode` | `ggcode` | `ggcode acp` |

## Local development

To work against a local checkout of the library, add a `replace` for the session and leave it out of the commit:

```sh
go mod edit -replace github.com/topcheer/ggcode-acp-go=../topcheer-ggcode-acp-go
```

A library release reaches ggcode through the normal dependency path: tag the release, then in ggcode `go get github.com/topcheer/ggcode-acp-go@vX.Y.Z && go mod tidy` and run `make verify-ci`.
