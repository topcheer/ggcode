# gRPC Plugin Development

gRPC plugins extend ggcode with tools written in any language. They run as independent subprocesses talking to the host over gRPC, so there is no version coupling with the host.

Reference implementations: [Go](https://github.com/topcheer/ggcode-plugin-demo-go) (`timestamp`, `uuid`), [Python](https://github.com/topcheer/ggcode-plugin-demo-python) (`weather`, `calc`), [Node.js](https://github.com/topcheer/ggcode-plugin-demo-node) (`base64_encode`, `base64_decode`, `hash`).

## Quick start

```bash
git clone https://github.com/topcheer/ggcode-plugin-demo-go.git && cd ggcode-plugin-demo-go
go build -o ggcode-plugin-demo .
ggcode plugin install time-uuid-tools $(pwd)/ggcode-plugin-demo
ggcode plugin list        # the tools appear after the next ggcode start
```

Python and Node.js demos work the same way (`pip install -r requirements.txt && ./generate_proto.sh`, `npm install && npm run build`): `ggcode plugin install weather-calc python $(pwd)/plugin.py`, `ggcode plugin install crypto-tools node $(pwd)/dist/plugin.js`.

## CLI

```bash
ggcode plugin install <name> <command...> [--env KEY=VALUE ...] [--type grpc|command]
ggcode plugin install jira-tools python -m my_jira_plugin --env JIRA_TOKEN=xxx
ggcode plugin install api-tools ./bin/api-tool --env API_KEY=secret --env DEBUG=true
ggcode plugin install my-tools --type command     # command plugin: tools go under plugins[].commands in YAML
ggcode plugin list
ggcode plugin uninstall <name>
ggcode plugin test <name>                         # connect and list the plugin's tools
```

The type defaults to `grpc` and is auto-detected when the first argument is an executable. `command` plugins (shell commands wrapped as tools) are configured in YAML only - see [Configuration](configuration.md#tools-plugins-mcp-lsp-sandbox).

## How it works

```
ggcode host process
  |-- starts the plugin subprocess
  |-- connects over gRPC (Unix domain socket, go-plugin handshake)
  |-- ListTools() -> tools registered in the agent's tool registry
  |-- LLM calls a tool -> host calls Execute() -> result returned
  |-- shutdown: Shutdown() -> SIGTERM -> grace period -> SIGKILL
```

Manual configuration (`ggcode.yaml`):

```yaml
plugins:
  - name: my-plugin
    type: grpc
    command: ["./bin/my-plugin"]
    env: {API_KEY: "${MY_API_KEY}", DEBUG: "true"}
```

## Go SDK

```bash
mkdir my-plugin && cd my-plugin && go mod init my-plugin
go get github.com/topcheer/ggcode/sdk/plugin
```

```go
package main

import (
    "encoding/json"
    "fmt"
    "github.com/topcheer/ggcode/sdk/plugin"
)

type myPlugin struct{}

func (p *myPlugin) ListTools() []plugin.ToolSpec {
    return []plugin.ToolSpec{{
        Name:        "create_ticket",
        Description: "Create a support ticket",
        Parameters: json.RawMessage(`{
            "type": "object",
            "properties": {
                "title": {"type": "string", "description": "Ticket title"},
                "priority": {"type": "string", "enum": ["low", "medium", "high"]}
            },
            "required": ["title"]
        }`),
    }}
}

func (p *myPlugin) Execute(toolName string, input json.RawMessage, ctx plugin.Context) (*plugin.Result, error) {
    var args struct {
        Title    string `json:"title"`
        Priority string `json:"priority"`
    }
    _ = json.Unmarshal(input, &args)
    return &plugin.Result{Content: fmt.Sprintf("Created ticket: %s (priority: %s)", args.Title, args.Priority)}, nil
}

func (p *myPlugin) Shutdown() {}

func main() { plugin.Serve(&myPlugin{}) }
```

```bash
go build -o my-plugin . && ggcode plugin install ticket-tools $(pwd)/my-plugin
```

### SDK reference

| `ToolSpec` | Type | Description |
|------------|------|-------------|
| `Name` | `string` | Unique tool identifier |
| `Description` | `string` | Description shown to the LLM |
| `Parameters` | `json.RawMessage` | JSON Schema of the parameters |
| `Categories` | `[]string` | Optional grouping tags |

| `Context` | Type | Description |
|-----------|------|-------------|
| `WorkingDir` | `string` | Agent's current working directory |
| `SessionID` | `string` | Current session identifier |
| `Extra` | `map[string]string` | Additional context values |
| `Done()` | `<-chan struct{}` | Closed when the host cancelled the call (user cancellation or deadline); nil when unavailable |

| `Result` | Type | Description |
|----------|------|-------------|
| `Content` | `string` | Text returned to the LLM |
| `IsError` | `bool` | Treated as an error |
| `Images` | `[]ResultImage` | Images in the result (`Mime`, `Base64`, `Width`, `Height`) |
| `SuggestedWorkingDir` | `string` | Optional hint to change the working directory |

`ToolProvider` is the interface: `ListTools() []ToolSpec`, `Execute(toolName string, input json.RawMessage, ctx Context) (*Result, error)`, `Shutdown()`; `plugin.Serve(provider)` runs it.

## Non-Go plugins

Any language with gRPC support works. The plugin must:

1. Check that `GGCODE_PLUGIN` equals `ggcode-grpc-plugin-v1` (magic cookie, protocol version 1).
2. Create a Unix domain socket.
3. Print the go-plugin handshake line on stdout: `1|1|unix|/tmp/plugin-XXXXX|grpc|` (`core_version|app_version|network|socket_path|protocol|cert`).
4. Serve gRPC on that socket.
5. Register a health check service (go-plugin requires it).
6. Implement `ToolService` with `ListTools`, `Execute`, `Shutdown`.

Transport: gRPC over a Unix domain socket; framework: HashiCorp go-plugin; proto: [`proto/ggcode_plugin.proto`](https://github.com/topcheer/ggcode/blob/main/proto/ggcode_plugin.proto).

## Security and limits

- Plugins run with the same user permissions as ggcode; the host's `tool_permissions` apply to plugin tools.
- Plugins do not get the host's API keys or config; only `working_dir` and `session_id` are passed in the execution context.
- One plugin process per config entry; startup adds to launch time; no hot-reload (restart ggcode to pick up changes).
