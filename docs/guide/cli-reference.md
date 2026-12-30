# CLI Reference

Every command is defined in `cmd/ggcode`; `ggcode --help` and `ggcode <command> --help` show the flags of your build.

## Interactive TUI (default)

```bash
ggcode                    # Launch the TUI
ggcode --bypass           # Start in bypass permission mode
ggcode --config <path>    # Use a specific config file
ggcode --profile <name>   # ~/.ggcode/profiles/<name>.yaml (not with --config)
ggcode --plain            # Line-oriented frontend (auto-selected when TERM=dumb or unset)
```

Without `--config`, the config file is resolved as `./ggcode.yaml`, then `./.ggcode/ggcode.yaml`, then `~/.ggcode/ggcode.yaml`. Without `--bypass`, a first run without a usable provider starts the setup wizard ([Getting Started](getting-started.md)).

### Session selection

```bash
ggcode --resume <id>      # Resume a specific session
ggcode --resume-picker    # Session picker (a numbered text list under --plain / TERM=dumb)
ggcode --new-session      # Skip auto-loading the most recent unlocked session
```

Default: the most recent unlocked session of the workspace. The flags apply in the order `--resume-picker`, `--new-session`, `--resume`; only `daemon` rejects combining them.

### Pipe mode

```bash
ggcode -p "prompt"                        # Non-interactive: run the prompt, print the response
cat notes.md | ggcode -p "summarize"      # stdin is prepended to the prompt (text) or attached (image)
ggcode -p "..." --output out.md           # Also write the response to a file
ggcode -p "..." --output-schema s.json    # Constrain the final response to a JSON Schema file
```

- `-p, --prompt <prompt>` enters pipe mode (`echo "x" | ggcode` without `-p` starts the TUI). Piped stdin is read only here (30 s idle timeout, 10 MiB limit).
- `--allowedTools <name>` restricts the tools (repeatable); `--output <path>` writes the response to a file (default stdout only).
- `--output-schema <path>`: endpoints with constrained decoding use the schema, others get prompt guidance plus a JSON-validity check (exit 1 when the response is not JSON).
- `--token-budget`, `--time-budget`: per-run budget overrides ([Configuration](configuration.md)); `--llm-*`: ad-hoc provider without a config file ([Providers](providers.md#ad-hoc-provider-mode)).
- Tool progress and reasoning go to stderr, the response to stdout.
- Exit codes: `0` success; `1` on any error (provider failure, a tool run flagged as failed, invalid `--output-schema`, non-JSON response, write error); `130` / `143` when a second Ctrl-C / SIGTERM arrives while the first is still winding the run down.

### Daemon mode

```bash
ggcode daemon                  # Headless: IM gateway + WebUI + lanchat hub
ggcode daemon --follow         # Terminal follow display (not with --background)
ggcode daemon --etunnel        # Also start the public etunnel tunnel; prints URL + QR
ggcode daemon --background     # Fork to the background (-b)
ggcode daemon --tunnel         # Start with the mobile share tunnel (QR for GGCode Mobile)
ggcode daemon --bypass
ggcode daemon --resume <id> | --resume-picker | --new-session   # mutually exclusive
ggcode daemon --full           # Load the whole session (default: last 24h for rendering)
```

The daemon requires at least one IM channel bound to the workspace and loads the most recent unlocked session unless told otherwise.

## Setup and configuration

| Command | Description |
|---------|-------------|
| `ggcode onboard [--config <path>]` | Re-run the setup wizard (provider, endpoint, API key, model, options). The key goes to `~/.ggcode/keys.env`; the wizard does not advance on an empty key the provider needs (an exported key counts). Without a TTY it exits with the `export <VENDOR>_API_KEY` / `keys.env` alternative instead of blocking |
| `ggcode login <vendor> [--logout]` | OAuth login for `opencode` or `deveco` (HUAWEI ID); credentials in `~/.ggcode/provider_auth.json`; `--logout` drops ggcode's stored credential. See [Providers](providers.md#deveco-code-huawei-id-login) |
| `ggcode config` | Print the version, the config file in effect and the merged (global + instance) configuration as YAML, secrets masked. Read-only: change settings through `/connect`, the settings form, the `update-config` skill or the files |

## Servers: MCP, plugins, IM

```bash
ggcode mcp list                                  # Configured MCP servers
ggcode mcp install                               # Interactive wizard
ggcode mcp install <name> stdio <command...>     # stdio server
ggcode mcp install <name> -t http <url>          # http (or ws) server
ggcode mcp install <name> --env KEY=VALUE -- <command...>
ggcode mcp install <name> -t http <url> --header "Authorization: Bearer xxx"
ggcode mcp uninstall <name>
ggcode mcp list-project | approve-project <name>... | revoke-project <name>...   # workspace .mcp.json gate
```

Options: `-t, --transport <stdio|http|ws>` (default `stdio`), `--env KEY=VALUE`, `--header KEY:VALUE` (http/ws). Put `--` before the server command. See [MCP](mcp.md).

```bash
ggcode plugin list
ggcode plugin install <name> <command...> [-- env KEY=VALUE ...]   # gRPC plugin
ggcode plugin install <name> --type command                        # command plugin (tools in YAML)
ggcode plugin uninstall <name>
ggcode plugin test <name>                        # Connect and list the plugin's tools
```

Options: `-e, --env KEY=VALUE`, `--type grpc|command` (default `grpc`, auto-detected for an executable path). See [gRPC Plugins](grpc-plugins.md).

```bash
ggcode im                                  # Overview of adapters + bindings (default; also: im status)
ggcode im list [--json]                    # Configured adapters
ggcode im bindings
ggcode im bind <adapter> --channel <id> [--thread <id>] [--target <name>] [--workspace <path>]
ggcode im unbind [<adapter>] [--workspace <path>] [--all]
ggcode im pair <adapter> [--timeout 120s]  # Interactive pairing
ggcode im share                            # Stub: share links need a running PrivateClaw adapter (use /pc)
ggcode im config add [name]                # Add an adapter (wizard when name and --platform are absent)
ggcode im config remove <name>
ggcode im config show <name> [--json]
ggcode im config set <name> <key> <value>
```

`config add`: `--platform <qq|telegram|feishu|dingtalk|discord|slack|privateclaw>` (required without the wizard), `--extra key=value` (the platform credentials, repeatable), `--transport`, `--enabled`, `--allow-from`. `config add|remove|set` take `--scope auto|global|instance` (default `auto`: `~/.ggcode/im.yaml` vs the workspace instance config). See [IM Integration](im-integration.md).

## Protocols: ACP, A2A

```bash
ggcode acp [--vendor openai] [--endpoint api] [--model gpt-4o]   # ACP agent over stdio JSON-RPC (Zed, JetBrains, ...)
ggcode a2a introspect <peer>                                   # Peer context, eight faces, verbatim
ggcode a2a introspect list                                     # Peers reachable from this workspace
ggcode a2a introspect <peer> --depth brief --faces plan --category state
```

`a2a introspect` flags: `--depth brief|full`, `--faces <comma list>`, `--category mounts|state|content`. See [ACP](acp.md), [A2A](a2a.md), [Peer Agents](peer-agents.md).

## Observing instances: status, observe, serve

```bash
ggcode status                                # Running instances
ggcode status list --agent | --im | --mobile | --json
ggcode status get [workspace]                # Detailed status (default: current workspace)
```

Each instance writes `~/.ggcode/run/<hash>.json` (WebUI address, token, PID); `status` reads them and queries `/api/status`. Columns: `PID`, `WORKSPACE`, `SESSION`, `MODE`, `AGENT` (busy/idle), `IM` (adapters, online count), `MOBILE`, `MODEL`. Stale files of dead processes are removed on read.

```bash
ggcode observe                              # Every instance, one quick reading each
ggcode observe get [pid|workspace]          # One complete reading
ggcode observe get 21090 -i 500ms [--json]  # Streamed, one reading per tick
ggcode observe mem 21090 --top 20           # MemStats + runtime/metrics + GC + top heap sites
ggcode observe heap 21090 --top 20          # Heap by allocation site
ggcode observe heap 21090 --profile -o h.pb # Raw pprof heap profile
ggcode observe goroutines 21090             # States, seat=/go= labels, stacks, waits
ggcode observe seats 21090                  # Each hosted agent, sized
ggcode observe profile 21090 --name cpu --seconds 30 -o cpu.pb
ggcode observe gc 21090                     # Force a reclaim
ggcode observe memlimit 21090 --bytes 4GiB  # Change GOMEMLIMIT live
ggcode observe pprof 21090                  # The go tool pprof commands for the instance
```

Readings are served by the instance's WebUI port with the token from its run file, uncached, so any polling interval works. A target is a PID or a workspace path prefix (default: the current workspace's or the only instance). Flags: `--json`; `get`: `-i, --interval`, `--goroutines` (goroutine summary in every tick), `--no-goroutines`, `--no-metrics`; `mem`: `--top N`; `heap`: `--top` (20), `--profile`, `-o, --out`, `--gc`; `goroutines`: `--debug 0|1|2`, `--top` (25); `profile`: `--name cpu|heap|goroutine|block|mutex|threadcreate|allocs`, `--seconds` (30, 1..300), `--debug`, `-o, --out`; `memlimit`: `--bytes` (a number, `512MiB`, `4GiB`; negative lifts the limit). See [Observability](observability.md).

### serve

```bash
ggcode serve                                # Backend for GUI frontends; prints one JSON handshake line
ggcode serve --ready-file /run/ggcode.json  # Also write the handshake to a file
ggcode serve --resume <sessionID>           # Resume a previous session (full mode only)
```

`serve` hosts the daemon's HTTP+WebSocket API on `127.0.0.1` (random port) behind a random bearer token; the VS Code extension starts it. Handshake: `{"type": "ggcode.serve.ready", "addr": "127.0.0.1:52341", "url": "http://127.0.0.1:52341", "token": "...", "pid": 1234, "configured": true, "first_run": false}` - `configured: false` means only the configuration API is served (a frontend runs first-run setup, then restarts the process); `first_run: true` means no config file existed; `--ready-file` writes the same object atomically (owner-readable); exit code `75` when the API requested a restart.

## Maintenance commands

| Command | Description |
|---------|-------------|
| `ggcode llm-probe [--vendor <v>] [--endpoint <e>] [--model <m>] [--list-models] [--timeout <s>] [-v]` | Test every configured endpoint with streaming and non-streaming calls (auth, latency, token usage); `--list-models` only lists models; timeout default 20 s; `-v` prints request/response bodies |
| `ggcode skill lock [--project <dir>]` | Pin the sha256 of every loaded skill into `skills-lock.json`; with `GGCODE_SKILL_LOCK_STRICT=1` the loader refuses untracked project skills - see [Skill Supply Chain](skill-supply-chain.md) |
| `ggcode memory sweep [--gate]` | One LLM curator sweep over global memory; `--gate` = double-run consistency gate - see [Configuration](configuration.md#memory) |
| `ggcode bom [--workspace <dir>] [--home <dir>]` | Read-only bill of materials of skills, staged skills, memories and trajectory insights (content hash, source path, scope, promotion gate `auto` / `manual`) |
| `GGCODE_AUDIT_LEDGER=<file> ggcode` | Record a tamper-evident audit ledger during the session |
| `ggcode audit report [--session <id>] [--path <ledger>] [--files a,b] [--strict]` | Reconstruct a run from the ledger; `--strict` exits non-zero when chain verification fails |
| `ggcode audit viz [--session <id>] [--path <ledger>] [-o ggaudit.html] [--no-open] [--max-entries N]` | Render the ledger as an offline HTML decision timeline |
| `ggcode report [-o <file>] [--no-open] [--sessions-dir <dir>]` | Self-contained HTML analytics report over `~/.ggcode/sessions` (daily token usage, workspaces, session table, per-turn detail, TTFT/duration P50/P95/P99, tool success rates; embedded Chart.js) |
| `ggcode completion bash\|zsh\|fish\|powershell` | Shell completion scripts - see [Shell Completion](shell-completion.md) |
| `ggcode version` (also `--version`, `-v`) | Version, commit, build date |

## Global flags

| Flag | Description |
|------|-------------|
| `--config <path>` | Config file path (persistent; accepted by every subcommand) |
| `--profile <name>` | `~/.ggcode/profiles/<name>.yaml` (`default` = the user config; not with `--config`) |
| `--bypass` | Start in bypass permission mode (auto-approve safe ops, warn on dangerous) |
| `--plain` | Line-oriented frontend; sets `NO_COLOR`; auto-selected when `TERM=dumb` or unset - [Plain Mode](plain-mode.md) |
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
