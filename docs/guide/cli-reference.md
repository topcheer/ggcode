# CLI Reference

Every command below is defined in `cmd/ggcode`. Run `ggcode --help` or `ggcode <command> --help` to see the flags of your build.

## Interactive TUI (default)

```bash
ggcode                    # Launch interactive TUI
ggcode --bypass           # Start in bypass permission mode
ggcode --config <path>    # Use a specific config file
ggcode --profile <name>   # Use ~/.ggcode/profiles/<name>.yaml (not with --config)
ggcode --plain            # Line-oriented frontend (auto-selected when TERM=dumb or unset)
```

When `--config` is not given, the config file is resolved as `./ggcode.yaml`, then `./.ggcode/ggcode.yaml`, then `~/.ggcode/ggcode.yaml`. Without `--bypass`, the first run without a usable provider starts the setup wizard (see [Getting Started](getting-started.md)).

### Session selection

```bash
ggcode --resume <id>      # Resume a specific session
ggcode --resume-picker    # Open the session picker (a numbered text list under --plain / TERM=dumb)
ggcode --new-session      # Skip auto-loading the most recent unlocked session
```

Without any of these flags the most recent unlocked session of the workspace is loaded. The flags are applied in the order `--resume-picker`, `--new-session`, `--resume`; only `daemon` rejects combining them.

### Pipe mode

```bash
ggcode -p "prompt"                  # Non-interactive: run the prompt, print the response
cat notes.md | ggcode -p "summarize"  # stdin is prepended to the prompt (text) or attached (image)
ggcode -p "..." --output out.md     # Write the response to a file (also printed to stdout)
ggcode -p "..." --output-schema s.json  # Constrain the final response to a JSON Schema file
```

Pipe-mode flags:

- `-p, --prompt <prompt>` - the prompt (required to enter pipe mode; `echo "x" | ggcode` without `-p` starts the TUI, not a pipe run)
- `--allowedTools <name>` - restrict the tools (repeatable)
- `--output <path>` - write the response to a file (default: stdout only)
- `--output-schema <path>` - JSON Schema the final response must conform to; endpoints with constrained decoding use it, others get prompt guidance plus a JSON-validity check (exit 1 when the response is not JSON)
- `--token-budget`, `--time-budget` - per-run budget overrides (see [Configuration](configuration.md))
- `--llm-*` - ad-hoc provider without a config file (see [Providers](providers.md#ad-hoc-provider-mode))

Piped stdin is read only in pipe mode (idle timeout 30s, 10 MiB limit): text is prepended to the prompt, an image becomes an image block. Tool progress and reasoning go to stderr, the response to stdout.

Exit codes: `0` success; `1` on any error (provider failure, a tool run flagged as failed, invalid `--output-schema`, response not valid JSON, write error); `130` / `143` when a second Ctrl-C / SIGTERM arrives while the first one is still winding the run down.

### Daemon mode

```bash
ggcode daemon                  # Headless: IM gateway + WebUI + lanchat hub
ggcode daemon --follow         # Terminal follow display (mutually exclusive with --background)
ggcode daemon --etunnel        # Also start the public etunnel tunnel and print URL + QR
ggcode daemon --background     # Fork to the background (-b)
ggcode daemon --tunnel         # Start with the mobile share tunnel (QR code for GGCode Mobile)
ggcode daemon --bypass         # Bypass permission mode
ggcode daemon --resume <id> | --resume-picker | --new-session   # mutually exclusive
ggcode daemon --full           # Load all messages of the session (default: last 24h for rendering)
```

The daemon requires at least one IM channel bound to the workspace and loads the most recent unlocked session unless told otherwise.

## Subcommands

### onboard

Re-run the interactive setup wizard (provider, endpoint, API key, model, options):

```bash
ggcode onboard
ggcode onboard --config /path/to/ggcode.yaml
```

The key goes to `~/.ggcode/keys.env`; the vendor file keeps only a `${ENV}` reference. The wizard refuses to advance on an empty API key when the chosen provider needs one (a key already exported in the environment satisfies the step). Without a TTY (non-interactive SSH, container exec, systemd unit) it exits with the non-interactive alternative instead of blocking:

```
Error: onboarding needs an interactive terminal (no TTY on stdin/stdout).
Set the API key non-interactively instead:
    export DEEPSEEK_API_KEY='<your key>'
  or add it to ~/.ggcode/keys.env as: export DEEPSEEK_API_KEY='<your key>'
```

### login

```bash
ggcode login opencode         # OAuth login for a vendor, credential stored in ~/.ggcode/provider_auth.json
ggcode login deveco           # HUAWEI ID login for DevEco Code
ggcode login <vendor> --logout  # Drop the stored credential
```

Supported vendors: `opencode`, `deveco` (see [Providers](providers.md#deveco-code-huawei-id-login)).

### config

```bash
ggcode config                 # Print the version, the config file in effect and the merged
                              # (global + instance) configuration as YAML, secrets masked
```

`config` only prints; change settings through `/connect`, the settings form, the `update-config` skill or the files themselves.

### mcp

```bash
ggcode mcp list                          # List configured MCP servers
ggcode mcp install                       # Interactive MCP setup wizard
ggcode mcp install <name> stdio <command...>      # Install a stdio server
ggcode mcp install <name> -t http <url>  # Install an HTTP server (also: ws)
ggcode mcp install <name> --env KEY=VALUE -- <command...>
ggcode mcp install <name> -t http <url> --header "Authorization: Bearer xxx"
ggcode mcp uninstall <name>              # Remove a server
ggcode mcp list-project                  # Show workspace .mcp.json servers and gate status
ggcode mcp approve-project <name>...     # Approve workspace .mcp.json servers for this workspace
ggcode mcp revoke-project <name>...      # Revoke those approvals
```

Install options: `-t, --transport <stdio|http|ws>` (default `stdio`), `--env KEY=VALUE` (repeatable), `--header KEY:VALUE` (http/ws only, repeatable). Put `--` before the server command so its own flags are not read as installer flags. See [MCP](mcp.md).

### plugin

```bash
ggcode plugin list                               # List configured plugins
ggcode plugin install <name> <command...> [-- env KEY=VALUE ...]   # gRPC plugin
ggcode plugin install <name> --type command      # command plugin (tools defined in YAML)
ggcode plugin uninstall <name>
ggcode plugin test <name>                        # Connect and list the plugin's tools
```

Options: `-e, --env KEY=VALUE` (repeatable), `--type grpc|command` (default `grpc`; auto-detected when the first argument is an executable). See [gRPC Plugins](grpc-plugins.md).

### im

```bash
ggcode im status                 # Overview of adapters + bindings (default)
ggcode im list [--json]          # Configured adapters
ggcode im bindings               # Channel bindings
ggcode im bind <adapter> --channel <id> [--thread <id>] [--target <name>] [--workspace <path>]
ggcode im unbind [<adapter>] [--workspace <path>] [--all]
ggcode im pair <adapter> [--timeout 120s]        # Interactive pairing
ggcode im share                  # Stub: prints that share-link generation requires a running PrivateClaw adapter (use /pc)
ggcode im config add [name]      # Add an adapter (interactive wizard when name and --platform are absent)
ggcode im config remove <name>
ggcode im config show <name> [--json]
ggcode im config set <name> <key> <value>
```

`config add` options: `--platform <qq|telegram|feishu|dingtalk|discord|slack|privateclaw>` (required without the wizard), `--extra key=value` (repeatable, the platform credentials), `--transport`, `--enabled`, `--allow-from`. `config add`, `remove` and `set` take `--scope auto|global|instance` (default `auto`), choosing between `~/.ggcode/ggcode.yaml` and the workspace's instance config. See [IM Integration](im-integration.md).

### acp

```bash
ggcode acp                     # ACP agent over stdio JSON-RPC (editors: Zed, JetBrains, ...)
ggcode acp --vendor openai --endpoint api --model gpt-4o
```

See [ACP](acp.md).

### a2a

```bash
ggcode a2a introspect <peer>               # Read a peer instance's context (eight faces, verbatim)
ggcode a2a introspect list                 # Peers reachable from this workspace
ggcode a2a introspect <peer> --depth brief --faces plan --category state
```

Flags: `--depth brief|full`, `--faces <comma list>`, `--category mounts|state|content`. See [Peer Agents](peer-agents.md) and [A2A](a2a.md).

### status

```bash
ggcode status                  # List running instances
ggcode status list             # Same, explicit
ggcode status list --agent | --im | --mobile | --json
ggcode status get [workspace]  # Detailed status (default: current workspace)
```

Each running instance writes `~/.ggcode/run/<hash>.json` (WebUI address, token, PID); `status` reads those files and queries `/api/status`. Columns: `PID`, `WORKSPACE`, `SESSION`, `MODE`, `AGENT` (busy/idle), `IM` (adapters, online count), `MOBILE`, `MODEL`. Stale port files of dead processes are removed on read.

### observe

Live memory and performance readings of a running instance, served by its WebUI port with the token from its run file. Nothing is cached: every reading is taken at request time, so you can poll at any interval.

```bash
ggcode observe                              # Every instance, one quick reading each
ggcode observe get [pid|workspace]          # One complete reading
ggcode observe get 21090 -i 500ms           # Streamed, one line per tick
ggcode observe get 21090 -i 1s --json       # Raw JSON per tick
ggcode observe mem 21090 --top 20           # MemStats + runtime/metrics + GC + top heap sites
ggcode observe heap 21090 --top 20          # The heap by allocation site
ggcode observe heap 21090 --profile -o h.pb # Raw pprof heap profile
ggcode observe goroutines 21090             # States, seat=/go= labels, stacks, waits
ggcode observe seats 21090                  # Each hosted agent, sized
ggcode observe profile 21090 --name cpu --seconds 30 -o cpu.pb
ggcode observe gc 21090                     # Force a reclaim
ggcode observe memlimit 21090 --bytes 4GiB  # Change GOMEMLIMIT live
ggcode observe pprof 21090                  # The go tool pprof commands for the instance
```

A target is a PID or a workspace path prefix; without one the current workspace's instance (or the only one running) is used. Flags: `--json` (any subcommand); `get`: `-i, --interval`, `--goroutines` (include the goroutine summary in every streamed tick), `--no-goroutines`, `--no-metrics`; `mem`: `--top N`; `heap`: `--top` (default 20), `--profile`, `-o, --out`, `--gc`; `goroutines`: `--debug 0|1|2`, `--top` (default 25); `profile`: `--name cpu|heap|goroutine|block|mutex|threadcreate|allocs`, `--seconds` (default 30, 1..300), `--debug`, `-o, --out`; `memlimit`: `--bytes` (a number, or `512MiB` / `4GiB`; negative lifts the limit). See [Observability](observability.md).

### serve

```bash
ggcode serve                              # Backend for GUI frontends; prints one JSON handshake line
ggcode serve --ready-file /run/ggcode.json  # Also write the handshake to a file
ggcode serve --resume <sessionID>         # Resume a previous session (full mode only)
```

`serve` hosts the same HTTP+WebSocket API as the daemon on `127.0.0.1` (random port) behind a random bearer token. The VS Code extension starts it; other frontends can use it the same way. Handshake:

```json
{"type": "ggcode.serve.ready", "addr": "127.0.0.1:52341", "url": "http://127.0.0.1:52341", "token": "...", "pid": 1234, "configured": true, "first_run": false}
```

- `configured` is `false` when no usable provider is selected; the process then serves only the configuration API so a frontend can run its first-run setup through the same endpoints the CLI uses, then restart the process.
- `first_run` is `true` when no config file existed before this start.
- `--ready-file` writes the same object atomically (owner-readable) for a parent that does not read stdout.
- Exit code `75` when the API requested a restart.

### llm-probe

```bash
ggcode llm-probe                       # Test every configured endpoint (streaming + non-streaming)
ggcode llm-probe --vendor zai          # One vendor
ggcode llm-probe --endpoint <name>     # One endpoint
ggcode llm-probe --model <name>        # Override the model for all endpoints
ggcode llm-probe --list-models         # List models, no API call tests
ggcode llm-probe --timeout 30          # Seconds per API call (default 20)
ggcode llm-probe -v                    # Full request/response bodies
```

### skill

```bash
ggcode skill lock [--project <dir>]    # Pin the sha256 of every loaded skill into skills-lock.json
```

With `GGCODE_SKILL_LOCK_STRICT=1` the loader refuses project-source skills that are not in the lock file. See [Skill Supply Chain](skill-supply-chain.md).

### memory

```bash
ggcode memory sweep [--gate]           # One autonomous LLM curator sweep over global memory
```

`--gate` runs the double-run consistency gate. See [Configuration](configuration.md#memory).

### bom

```bash
ggcode bom                     # Bill of materials of the learning artifacts (skills, memories, trajectory insights)
ggcode bom --workspace /path   # Another workspace (--home overrides the home directory)
```

Read-only JSON inventory with content hash, source path, scope and promotion gate (`auto` / `manual`) for skills, staged skills, memories and trajectory insights.

### audit

```bash
GGCODE_AUDIT_LEDGER=~/.ggcode/audit.jsonl ggcode    # Record a tamper-evident ledger during the session
ggcode audit report [--session <id>] [--path <ledger>] [--files a,b] [--strict]
ggcode audit viz [--session <id>] [--path <ledger>] [-o ggaudit.html] [--no-open] [--max-entries N]
```

`report` reconstructs a run as text (`--strict` exits non-zero when chain verification fails); `viz` renders an offline HTML decision timeline.

### report

```bash
ggcode report                           # Self-contained HTML analytics report, opened in the browser
ggcode report -o ~/Desktop/report.html
ggcode report --no-open
ggcode report --sessions-dir /custom    # Default ~/.ggcode/sessions
```

Daily token usage, workspace distribution, session table and per-turn detail, TTFT and duration histograms (P50/P95/P99), tool success rates. Charts are embedded (Chart.js); the file works offline.

### completion

```bash
ggcode completion bash | zsh | fish | powershell
```

See [Shell Completion](shell-completion.md).

### version

```bash
ggcode version          # or ggcode --version / -v: version, commit, build date
```

## Global flags

| Flag | Description |
|------|-------------|
| `--config <path>` | Config file path (persistent; accepted by every subcommand) |
| `--profile <name>` | Config profile `~/.ggcode/profiles/<name>.yaml` (`default` = the user config; not with `--config`) |
| `--bypass` | Start in bypass permission mode (auto-approve safe ops, warn on dangerous) |
| `--plain` | Line-oriented frontend; sets `NO_COLOR`; auto-selected when `TERM=dumb` or unset. See [Plain Mode](plain-mode.md) |
| `--persist-session` | With `--plain`: append every message to the session store (write-only; auto-resume and the picker ignore these sessions) |
| `--resume [id]` | Resume a session by ID |
| `--resume-picker` | Open the session picker |
| `--new-session` | Skip auto-resume, always start a new session |
| `-p, --prompt <prompt>` | Non-interactive pipe mode |
| `--allowedTools <name>` | Restrict tools in pipe mode (repeatable) |
| `--output <path>` | Output file path (pipe mode; default stdout) |
| `--output-schema <path>` | JSON Schema the final response must conform to (pipe mode) |
| `--token-budget <n>` | Per-run session token budget override (0 = config) |
| `--time-budget <d>` | Per-run wall-clock soft budget override, e.g. `10m` (0 = config) |
| `--llm-base-url <url>` | Ad-hoc provider mode (env `GGCODE_LLM_BASE_URL`) |
| `--llm-model <name>` | Ad-hoc provider model (env `GGCODE_LLM_MODEL`) |
| `--llm-api-key <key>` | Ad-hoc provider API key (env `GGCODE_LLM_API_KEY`) |
| `--llm-protocol <p>` | `openai`, `anthropic` or `gemini`; default inferred from the URL (env `GGCODE_LLM_PROTOCOL`) |
| `--llm-context-window <n>` | Context window override (env `GGCODE_LLM_CONTEXT_WINDOW`) |
| `--llm-max-tokens <n>` | Max output tokens override (env `GGCODE_LLM_MAX_TOKENS`) |
| `--llm-retry-always` | Retry every LLM error indefinitely; only Ctrl-C stops (env `GGCODE_LLM_RETRY_ALWAYS=true`) |
| `--version`, `-v` | Print version and exit |
| `-h, --help` | Show help |

`--tui <frontend>` is deprecated: `opentui` is accepted as a no-op, the Bubble Tea frontend was removed (use `--plain` for the line-oriented frontend). Hidden flags (`--allowedDir`, `--readOnlyAllowedDir`, `update-helper`, `selfcheck`, the screen-capture helper) are internal.
