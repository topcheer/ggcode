# CLI Reference

> Run `ggcode --help` to see all available commands and flags for your version.

## Core Commands

### Interactive TUI (default)

```bash
ggcode                    # Launch interactive TUI
ggcode --bypass           # Start in bypass permission mode
ggcode --config <path>    # Use a specific config file
```

### Pipe Mode

```bash
ggcode -p "prompt"        # Non-interactive: send prompt, print response
echo "fix typo" | ggcode  # Read from stdin
```

Additional pipe-mode flags:
- `--allowedTools <name>` — restrict tools (repeatable)
- `--output <path>` — write output to file (default: stdout)
- `--output-schema <path>` — constrain the final response to a JSON Schema file (structured outputs; supported endpoints use constrained decoding, others fall back to prompt guidance + a JSON-validity exit-code check)

### Resume Session

```bash
ggcode --resume <id>      # Resume a specific session
ggcode --resume           # Auto-resume latest session
ggcode --resume-picker    # Open session picker
ggcode --new-session      # Skip auto-resume, always start fresh
ggcode --resume <id> --full  # Load every message of the session, not just the last 24h
```

`--resume`, `--resume-picker`, and `--new-session` are mutually exclusive.

A resumed session of 500+ messages renders only the messages of the last 24
hours by default (the whole transcript stays on disk; `/export`, search and
`session_recall` still cover it). Pass `--full` - the daemon's flag - to load
and render every message instead.

Large sessions load fast because of automatic slimming: after a resume - and
periodically while a session stays open - messages that cannot affect context
rebuild (everything before the last compaction checkpoint) move to
`~/.ggcode/sessions/history/<id>.jsonl`, superseded checkpoint/meta records and
old metrics leave the live file, so the next load reads a small file. `/export`,
session search and `session_recall` still cover the archived history.

### Daemon Mode

```bash
ggcode daemon             # Start daemon (headless + IM gateway + lanchat)
ggcode daemon --follow    # Daemon with terminal follow display
ggcode daemon --bypass    # Daemon in bypass mode
ggcode daemon --background  # Fork to background
ggcode daemon --tunnel    # Start with mobile tunnel (QR code for GGCode Mobile)
ggcode daemon --follow --etunnel  # Follow mode + auto-start the et WebUI tunnel (prints URL + scannable QR)
ggcode daemon --new-session  # Skip auto-loading most recent session
```

The daemon automatically loads the most recent unlocked session on startup. Use `--new-session` to always start fresh. The daemon also initializes a lanchat Hub for LAN discovery and messaging.

## Subcommands




```bash
```

**Review & Promote:**

```bash
```

**Release (progressive delivery):**

```bash
```

**Monitor:**

```bash
```

### onboard

Re-run the interactive setup wizard (provider, endpoint, API key, model, optional IM/A2A settings):

```bash
ggcode onboard                # fix a missing key, or switch provider
ggcode onboard --config /path/to/ggcode.yaml
```

The key goes to `~/.ggcode/keys.env`; the vendor file keeps only a `${ENV}` reference. The wizard
refuses to advance on an empty API key when the chosen provider needs one (a key already exported in
the environment satisfies the step).

The wizard needs an interactive terminal. Run without a TTY (a non-interactive SSH command, a
container exec, a systemd unit) it exits with the non-interactive alternative instead of blocking:

```
Error: onboarding needs an interactive terminal (no TTY on stdin/stdout).
Set the API key non-interactively instead:
    export DEEPSEEK_API_KEY='<your key>'
  or add it to ~/.ggcode/keys.env as: export DEEPSEEK_API_KEY='<your key>'
```

### mcp

MCP (Model Context Protocol) server management:

```bash
ggcode mcp list                        # List configured MCP servers
ggcode mcp install                     # Interactive MCP setup wizard
ggcode mcp install <name> <command...> # Install a stdio MCP server
ggcode mcp install <name> -t http <url>  # Install an HTTP MCP server
ggcode mcp install <name> -t ws <url>  # Install a WebSocket MCP server
ggcode mcp uninstall <name>            # Remove an MCP server
```

Install options:
- `-t, --type <stdio|http|ws>` — transport type (default: stdio)
- `-e, --env KEY=VALUE` — environment variables (repeatable)
- `--header KEY:VALUE` — HTTP headers for http/ws transports (repeatable)

> See [MCP Guide](mcp.md) for the full guide.

### plugin

Manage gRPC and command plugins:

```bash
ggcode plugin list                     # List configured plugins
ggcode plugin install <name> <cmd...>  # Install a plugin
ggcode plugin uninstall <name>         # Remove a plugin
ggcode plugin test <name>              # Test a plugin can start and handshake
```

Install options:
- `-e, --env KEY=VALUE` — environment variables (repeatable)
- `--type grpc|command` — plugin type (default: grpc)

> See [gRPC Plugins](grpc-plugins.md) for the full guide.

### im

IM (Instant Messaging) adapter and binding management:

```bash
ggcode im status                       # Show overview of adapters + bindings
ggcode im list                         # List configured IM adapters
ggcode im list --json                  # JSON output for scripting
ggcode im bindings                     # List channel bindings
ggcode im bind <adapter>               # Bind a channel to an adapter
ggcode im unbind [<adapter>]           # Unbind a channel
ggcode im pair <adapter>               # Start interactive pairing
ggcode im share                        # Stub: create and share a PrivateClaw session with /pc in the TUI
```

Binding options:
- `--channel <id>` — target channel/thread ID
- `--thread <id>` — thread ID (platform-specific)
- `--target <name>` — target name for binding
- `--workspace <path>` — workspace path (default: current directory)

IM adapter configuration:

```bash
ggcode im config add [name]            # Add an adapter configuration
ggcode im config remove <name>         # Remove an adapter configuration
ggcode im config show <name>           # Show adapter details
ggcode im config show <name> --json    # JSON output
ggcode im config set <name> <key> <val>  # Modify a single setting
```

> See [IM Integration](im-integration.md) for the full guide.

### acp

Agent Client Protocol support for editor integration (JetBrains, Zed, VS Code, etc.):

```bash
ggcode acp                             # Start ACP server (stdio JSON-RPC)
ggcode acp --vendor openai             # Override vendor
ggcode acp --endpoint <name>           # Override endpoint
ggcode acp --model <name>              # Override model
```

> See [ACP Guide](acp.md) for the full guide.

### usage (slash command)

Available inside the TUI and over IM (`/usage`):

- Shows the active vendor's live balance and coding-plan window usage
  (5h / weekly bars with reset countdowns) for the eight supported
  vendors: zai, kimi, minimax, deepseek, moonshot, anthropic-oauth,
  openrouter, siliconflow.
- The right sidebar renders the same data continuously (refreshes every
  60 s; data is cached 3 minutes; yellow at 80% window usage, red at 95%).
  A failed probe does not blank the row: the last successfully fetched
  balance and windows stay, marked "last known value", until a probe succeeds
  again; only a vendor that never returned data shows "probe failed".
- Vendors without a usage endpoint show nothing (ambient information -
  never an error). Data is cached 3 minutes; rate-limited endpoints are
  re-probed only after the server's Retry-After window (#2150).

### webui (slash command)

Available inside the TUI (`/webui`):

- Prints the URL of the running WebUI server (address + `#token=` fragment
  for one-click auth) and opens it in the system browser.
- If no WebUI server is running in this session (e.g. `--no-webui` or
  headless mode), prints a friendly notice instead of an error.

### et (slash command)

Manage the etunnel public tunnel for the WebUI (top-level command,
replaces the former `/webui tunnel`):

- `/et on` — publish the running WebUI over a public HTTPS URL (prints the
  URL with its `#token=` auth fragment; free plan: 4h lifetime, 1 Mbps).
- `/et off` — close the tunnel.
- `/et show` — status plus a masked plan summary.
- `/et setup <subdomain> <token>` — persist a paid-plan custom subdomain
  and API token to the config `etunnel` section (token is redacted in
  API responses).
- `/et login` — browser authorization against the tunnel server (SDK
  loopback flow): opens the auth page and persists the account's API
  token, plan and custom-domain list to the config `etunnel` section.
  Takes effect on the next `/et on`; requires the interactive TUI (the
  IM `/et login` surface points back here).

### llm-probe

Test LLM provider connectivity, authentication, and token usage accuracy:

```bash
ggcode llm-probe                       # Test all configured endpoints
ggcode llm-probe --vendor zai          # Test only a specific vendor
ggcode llm-probe --endpoint <name>     # Test only a specific endpoint
ggcode llm-probe --model <name>        # Override model for all endpoints
ggcode llm-probe --list-models         # List models (no API call tests)
ggcode llm-probe --timeout 30          # 30s timeout per API call
ggcode llm-probe -v                    # Verbose: full request/response
```

### status

Discover running ggcode instances and query their runtime state:

```bash
ggcode status              # List all running instances
ggcode status list         # Same as above (explicit)
ggcode status list --agent # Show only agent busy/idle status
ggcode status list --im    # Show only IM adapter status
ggcode status list --mobile # Show only mobile tunnel connections
ggcode status list --json  # JSON output for scripting
ggcode status get [workspace] # Detailed status for a specific workspace
```

The status command reads port files from `~/.ggcode/run/<sessionID>.json`. Each running
ggcode instance (TUI, daemon, desktop) writes its own port file keyed by session ID.
Multiple instances in the same workspace each appear as separate entries.

| Column | Description |
|--------|-------------|
| PID | OS process ID |
| WORKSPACE | Working directory |
| SESSION | Session ID (truncated) |
| MODE | Permission mode |
| AGENT | `busy` or `idle` |
| IM | Number of IM adapters (online count in parentheses) |
| MOBILE | Mobile tunnel connection status |
| MODEL | Active LLM model |

Stale port files (from crashed or killed processes) are automatically cleaned up on read.

### observe

Read a running instance's live memory and performance data from outside - the
complete Go memory state, every `runtime/metrics` series, the heap by
allocation site, goroutines by state / label / stack, and each hosted agent
sized - at any polling interval. Served by the instance's WebUI port with the
token from its run file; nothing is cached, so every reading is current.

```bash
ggcode observe                              # every instance, one quick reading each
ggcode observe get [pid|workspace]          # one complete reading
ggcode observe get 21090 -i 500ms           # streamed, one line per tick
ggcode observe get 21090 -i 1s --json       # raw JSON per tick
ggcode observe mem 21090 --top 20           # MemStats + metrics + GC + heap sites
ggcode observe heap 21090 --profile -o h.pb # raw profile for go tool pprof
ggcode observe goroutines 21090            # states, seat=/go= labels, stacks, waits
ggcode observe seats 21090                 # each hosted agent, sized
ggcode observe profile 21090 --name cpu --seconds 30 -o cpu.pb
ggcode observe gc 21090                    # force a reclaim
ggcode observe memlimit 21090 --bytes 4GiB # change GOMEMLIMIT live
```

See [Observability](observability.md) for the readings, their cost on the
observed process, and the HTTP routes (`/api/observe/*`) a script can poll.

### serve

Run the backend that GUI frontends use, headlessly, and announce it on stdout:

```bash
ggcode serve                                # print the JSON handshake once the API is listening
ggcode serve --ready-file /run/ggcode.json  # also write the handshake to a file
ggcode serve --resume <sessionID>           # resume a previous session (full mode only)
```

`serve` hosts the same HTTP+WebSocket API as the daemon on `127.0.0.1` (random port), protected by a
random bearer token. The VS Code extension starts it; other frontends can use it the same way. The
handshake is one JSON line on stdout:

```json
{"type": "ggcode.serve.ready", "addr": "127.0.0.1:52341", "url": "http://127.0.0.1:52341", "token": "...", "pid": 1234, "configured": true, "first_run": false}
```

- `configured` is `false` when no usable provider is selected (a machine that never ran ggcode, or
  a key that was never entered). The process then serves only the configuration API, so a frontend
  can run its first-run setup through the same endpoints the CLI uses, and restarts the process
  afterwards to get an agent.
- `first_run` is `true` when no config file existed before this start.
- `--ready-file` writes the same object atomically (readable by the owner only) to the given path,
  for a parent process that does not read stdout.
- The process exits with code `75` when the API requested a restart.

### bom

Print a bill of materials for the agent's learning artifacts (see [Learning-Artifact BOM](learning-artifact-bom.md)):

```bash
ggcode bom                      # Inventory for the current workspace + home
ggcode bom --workspace /path    # Inventory for another workspace
```

Aggregates skills, memories, and trajectory insights into one
deterministic JSON inventory with content hash, source path, and the promotion
gate each artifact passed (`auto` / `manual`).
Read-only.

### session

Session file maintenance:

```bash
ggcode session slim <id>   # Move pre-checkpoint history out of one session file
ggcode session slim --all  # Do it for every session file >= 2 MiB
```

This is the manual form of the automatic slimming: the first time a newer
build starts it trims every existing session in the background, after that a
resume and a periodic pass for sessions that stay online keep files small. The
command is a no-op ("nothing to move") for files under 2 MiB or already
slimmed sessions; the rebuilt context is identical before and after. Teammate
journals are skipped.

### report

Generate a self-contained HTML analytics report from all session JSONL files:

```bash
ggcode report                           # Generate report and open in browser
ggcode report -o ~/Desktop/report.html  # Specify output path
ggcode report --no-open                 # Generate without opening browser
ggcode report --sessions-dir /custom    # Override sessions directory
```

The report includes:
- **Overview**: daily token usage trends, workspace distribution, tool call summary, date range filter
- **Sessions**: sortable table with workspace/date filters, click-through to detail
- **Session Detail**: per-turn token bars, TTFT model comparison, draggable time range slider
- **Daily Details**: per-model token breakdown for any selected day (click daily chart bars)
- **Performance**: TTFT/duration histograms (P50/P95/P99), tool success rates

Charts use embedded Chart.js — fully offline, no CDN dependencies. The generated HTML
file is self-contained and shareable.

### completion

Generate shell completion scripts:

```bash
ggcode completion bash                 # Bash completion
ggcode completion zsh                  # Zsh completion
ggcode completion fish                 # Fish completion
ggcode completion powershell           # PowerShell completion
```

> See [Shell Completion](shell-completion.md) for installation instructions.

### version

```bash
ggcode version                         # Print version, commit, and build date
```

## Global Flags

| Flag | Description |
|------|-------------|
| `--config <path>` | Use a specific config file |
| `--bypass` | Start in bypass permission mode |
| `-p, --prompt <prompt>` | Non-interactive pipe mode |
| `--allowedTools <name>` | Restrict tools in pipe mode (repeatable) |
| `--output <path>` | Output file path (default: stdout) |
| `--output-schema <path>` | JSON Schema the final response must conform to (pipe mode) |
| `--resume [id]` | Resume a session |
| `--resume-picker` | Open session picker (a numbered text list on `--plain` / `TERM=dumb`) |
| `--new-session` | Skip auto-resume, always start a new session |
| `--full` | Load all messages from the session file (default: only last 24h for rendering) |
| `--plain` | Linear no-TUI frontend (also auto-selected when `TERM=dumb` or unset). See [Plain Mode](plain-mode.md) |
| `--persist-session` | With `--plain`: append every message to the session store (write-only; auto-resume/picker ignore these sessions) |
| `-v` | Shorthand for `--version` |
| `-h, --help` | Show help |
