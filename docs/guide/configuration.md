# Configuration

## Config File

ggcode stores its configuration in `~/.ggcode/ggcode.yaml`. See `ggcode.example.yaml` for the full schema.

### Resolution Order

```
1. --config <path>          (explicit flag, highest priority)
2. ./ggcode.yaml             (current directory)
3. ./.ggcode/ggcode.yaml     (project-local .ggcode directory)
4. ~/.ggcode/ggcode.yaml     (user home, default location)
```

### Instance Scope

Per-workspace overrides are stored in `~/.ggcode/instances/<hash>/`. Use `scope=instance` in the config tool to save settings for a specific workspace only.

## Core Settings

| Key | Type | Description |
|-----|------|-------------|
| `vendor` | string | Provider vendor name (e.g. `openai`, `anthropic`, `google`, `deepseek`) |
| `endpoint` | string | Named endpoint key within the vendor (e.g. `default`, NOT a URL) |
| `model` | string | Model override (e.g. `gpt-4o`, `claude-sonnet-4-20250514`) |
| `aux_model` | string | Optional cheaper model on the SAME endpoint for auxiliary LLM calls (context compaction summarization, autopilot strategist, health check). Task-tier model routing cuts cost without touching the primary loop. Empty = all calls use `model`. Construction failure degrades permanently to the main model. |
| `api_key` | string | API key (use `${ENV_VAR}` syntax; stored in `keys.env`) |
| `default_mode` | string | Permission mode for **new** sessions: `supervised` (default) or `bypass`. Legacy names `auto`/`autopilot` normalize to supervised/bypass; `plan` is tool-internal (a stored legacy `plan` value normalizes to `supervised` instead of failing config load) |
| `language` | string | Interface language: `en`, `zh` (any simplified `zh*` code normalizes to `zh`), `zh-TW` (also `zh-hk` / `zh-mo` / `tw`), `ja`, `ko`, `es` (also `es-es` / `spanish`), `fr` (`fr-fr` / `french`), `de` (`de-de` / `german`), `ru` (`ru-ru` / `russian`), `pt` (`pt-br` / `pt-pt` / `portuguese` - one Brazilian-register catalog), `vi` (`vi-vn` / `vietnamese`). Saved as the canonical code by `/lang`, the settings form and the first-run wizard; other codes are rejected. Plain mode (`--plain`) renders `en` and `zh-CN` only and falls back to English for the other codes |
| `max_iterations` | int | Agent loop limit per turn (0 = unlimited, the default; applies to every loop - the ACP loop no longer forces 100 when unset) |
| `session_token_budget` | int | Max total tokens (input + output) per agent run, including sub-agent spend (spawn_agent / use_namedagent). Hard stop at 100% with a user-facing summary; nothing is injected into the conversation (the former 80%/95% "finalize" nudges made the model wind down early). Default 0 (disabled). |
| `session_cost_limit_usd` | float | Max priced USD spend per agent run for metered models with known pricing. Same hard-stop-only semantics as `session_token_budget` (no conversation injections), priced from the cost table (input/output/cache rates). Subscription/bundled/free or unknown-pricing models accumulate $0 — use `session_token_budget` for those. Default 0 (disabled). |
| `tool_call_budget` | int | Optional hard cap on total tool calls per agent run. 0 (default) = no cap. When set, the run ends with a summary at the cap; no warnings are injected into the conversation. |
| `output_style` | string | Response verbosity: `default`, `concise` (terse), `detailed` (reasoning + context), `socratic` (guided learning). Default: `default`. Cycle at runtime with `Ctrl+O` or `/style`. |
| `allowed_dirs` | []string | Directories the agent may access |

## Vendors & Endpoints

Define multiple providers under `vendors`. Each vendor has a `protocol` and one or more named `endpoints`:

```yaml
vendors:
  openai:
    protocol: openai
    endpoints:
      default:
        base_url: https://api.openai.com/v1
        model: gpt-4o
  anthropic:
    protocol: anthropic
    endpoints:
      default:
        base_url: https://api.anthropic.com
        model: claude-sonnet-4-20250514
```

### Supported Protocols

| Protocol | Description |
|----------|-------------|
| `openai` | OpenAI-compatible API (most providers) |
| `anthropic` | Anthropic Claude native API |
| `gemini` | Google Gemini native API |
| `copilot` | GitHub Copilot (OAuth-based, no API key needed) |

See [Providers](./providers.md) for the full list of built-in vendor presets.

## API Key Security

API keys are stored in `~/.ggcode/keys.env` - **never** in the YAML file. This keeps secrets out of version control.

In the default TUI, `/connect` manages vendors, endpoints and their keys (masked input; blank keeps the current key, a typed key rotates it) without touching either file by hand - see [Manage connections in the TUI](./providers.md#manage-connections-in-the-tui-connect).

```bash
# keys.env (auto-managed by ggcode)
OPENAI_API_KEY=sk-...
ANTHROPIC_API_KEY=sk-ant-...
```

Use `${ENV_VAR}` syntax in the YAML to reference them:

```yaml
vendor: anthropic
api_key: ${ANTHROPIC_API_KEY}
```

## MCP Servers

Configure MCP (Model Context Protocol) servers for tool integration:

```yaml
mcp_servers:
  - name: filesystem
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
  - name: remote-api
    url: https://mcp.example.com/sse
    headers:
      Authorization: "Bearer ${MCP_TOKEN}"
```

See [MCP Integration](./mcp.md) for details.

## LSP Servers

Override auto-detected LSP servers or configure custom ones:

```yaml
lsp_servers:
  go:
    binary: /usr/local/bin/gopls
    args: ["-rpc.trace"]
  rust:
    binary: rust-analyzer
```

### Post-Edit Diagnostics with Baseline Diffing

After every file edit (`edit_file`, `write_file`, `multi_edit`, `multi_file_write`), ggcode queries the LSP server for diagnostics. Instead of showing **all** issues, it uses **diagnostic baseline diffing**:

1. Before the edit, a pre-edit diagnostic snapshot is captured (150ms timeout)
2. After the edit, post-edit diagnostics are compared against the snapshot
3. Only **newly introduced** issues are shown - pre-existing warnings are suppressed
4. If the edit **resolved** pre-existing issues, you get positive feedback

This keeps the signal focused on what the agent's change actually caused. See [design doc](../design/diagnostic-baseline-diffing.md) for details.

### Checking server status and installing from the TUI

`/lsp` in the open TUI lists every language server the engine detected for the workspace: the language and its id, the state, the binary it resolved to (or the binary name it looked for) and the evidence that detected the language (`go.mod`, `.go`, `package.json`, ...). The states are:

| State | Meaning |
|-------|---------|
| ready | the binary is on PATH, in the workspace's `.ggcode/tools`, a virtualenv or the npm global prefix; a live process shows `running (pid N)` |
| connecting | a server process is up but still initializing (the warm-up some servers need before they answer) |
| not installed | not found, but an install command exists - `i` (or Enter) runs it |
| unavailable | not found and no automatic install on this platform; the detail pane says how to install it manually |
| failed | a binary configured through `lsp_servers.<id>` is missing, or the live server process exited (it restarts on the next request) |

A server with several install options (Python: pyright or pylsp, user or project virtualenv; C#: user or project tool manifest) opens a chooser on `i`; Enter runs the chosen command, Esc returns to the list. The command is the same one the engine would suggest (`go install golang.org/x/tools/gopls@latest`, `npm install -g typescript typescript-language-server`, `brew install llvm`, ...), it runs in the workspace and its output lands in the transcript as a `$` shell row. `r` re-probes after dropping the engine's ten-minute probe cache, so a server installed in another terminal shows up at once; while the panel is open, a server whose state changes is summarized in the transcript. The desktop app offers the same status and install on its Language Servers page.

## Plugins

ggcode supports two plugin types:

### gRPC Plugins (recommended)

Run as independent subprocesses, communicate via gRPC. Zero version coupling with the host. Supports any language (Go, Python, Node.js, etc.).

```yaml
plugins:
  - name: my-grpc-tool
    type: grpc
    command: ["./bin/my-plugin"]
    env:                          # optional
      API_KEY: "secret"
```

Install via CLI:

```bash
ggcode plugin install my-grpc-tool ./bin/my-plugin --env API_KEY=secret
```

See [gRPC Plugins](grpc-plugins.md) for the full development guide and demo repos.

### Command Plugins

Wrap external shell commands as tools:

```yaml
plugins:
  - name: my-cmd-tool
    type: command
    commands:
      - name: deploy
        description: Deploy the current project
        command: ["./scripts/deploy.sh"]
```

## Tool Permissions

Per-tool permission rules:

```yaml
tool_permissions:
  run_command: ask
  write_file: allow
  git_commit: deny
```

| Value | Behavior |
|-------|----------|
| `allow` | Auto-approve |
| `ask` | Prompt for confirmation |
| `deny` | Auto-deny |

## Session-Scoped Permission Mode

The `default_mode` setting only applies to **new sessions**. When you switch
modes mid-session (via `/mode`, Tab key, or the `switch_mode` tool), the mode
is saved to the session's metadata - not to this config file. This means:

- Switching to `bypass` in one session doesn't affect other sessions
- Resuming a session restores the mode that was active when it was last used
- To change the global default for all future sessions, edit `default_mode` in the
  config file (`ggcode config` only prints it; `/mode` changes the current session)

See [Permission Modes](./modes.md) for details.

## Hooks

Configure lifecycle hooks for security policies, auto-formatting, CI/CD triggers, audit logging, and custom automation:

```yaml
hooks:
  on_user_message:
    - match: "*"
      type: http
      url: "https://audit.example.com/log"

  pre_tool_use:
    - match: "run_command(rm -rf *)"
      command: "echo 'blocked' >&2; exit 2"
    - match: "^run_command\\s+git\\s+(push|force)"
      match_mode: regex
      command: "echo 'git push/force blocked' >&2; exit 2"

  post_tool_use:
    - match: "write_file|edit_file"
      command: "gofmt -w ${FILE_PATH}"
      inject_output: true
```

See [Hooks](./hooks.md) for the full guide (5 events, match patterns, command/http types, payload schema).

## Multi-Agent

### Sub-Agents

Control the behavior of sub-agents spawned via the `spawn_agent` tool:

```yaml
subagents:
  max_concurrent: 16   # Max concurrent sub-agents (0 = default 16)
  max_total: 64        # Lifetime spawn budget per session (0 = unlimited)
  timeout: 300s        # Timeout per sub-agent run (0 = no timeout)
  show_output: true    # Stream sub-agent output to the parent's TUI
```

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `max_concurrent` | int | 16 | Maximum number of sub-agents running simultaneously. `0` means the built-in default of 16, not unlimited (the code treats any value <= 0 as 16). |
| `max_total` | int | 0 (unlimited) | Lifetime spawn budget for the session; completed agents do NOT release budget. Bounds total agent calls even when concurrency slots free up (cost control against runaway spawn loops) |
| `timeout` | duration | 0 (none) | Maximum duration for a sub-agent run |
| `show_output` | bool | false | Whether to stream sub-agent events to the parent's UI |

See [Multi-Agent Modes](./multi-agent-modes.md) for the full architecture guide.

## Provider Failover

Configure automatic provider switching when the primary provider fails with quota exhaustion, auth errors, or sustained transient failures:

```yaml
fallback:
  enabled: true
  vendor: anthropic            # Must be configured in vendors section
  endpoint: default            # Optional, defaults to "default"
  model: claude-sonnet-4-20250514
```

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `enabled` | bool | false | Enable automatic provider failover |
| `vendor` | string | - | Fallback vendor name (must exist in `vendors`) |
| `endpoint` | string | `default` | Fallback endpoint name |
| `model` | string | - | Fallback model name |

### Swarm Teams

Configure persistent team-based coordination:

```yaml
swarm:
  max_teammates_per_team: 16   # Max teammates per team
  teammate_timeout: 600s       # Timeout for a teammate task (0 = no timeout)
  inbox_size: 32               # Task inbox depth per teammate
  teammate_early_compact_ratio: 0.70  # Proactive pre-compact trigger (0 = disable)
```

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `max_teammates_per_team` | int | 16 | Maximum teammates allowed in a single team |
| `teammate_timeout` | duration | 0 (none) | Maximum duration for a single teammate task. A task that hits it is parked for the leader (`permanent_error=timeout`, not re-claimed) instead of being retried into the same timeout; re-dispatch it, with a larger timeout if the work is real |
| `inbox_size` | int | 32 | Task inbox buffer size per teammate |
| `teammate_early_compact_ratio` | float | 0.70 | Context-window fraction at which teammate agents proactively pre-compact; 0 disables (mirrors the sub-agent runner) |

## Cron Jobs

Cron jobs support a `queue_if_busy` parameter (default: `false`):

- `queue_if_busy: false` - If the agent is busy when the job fires, the prompt is **skipped** (a system line in the chat records the skip). Use for non-critical periodic checks.
- `queue_if_busy: true` - The prompt is **queued** and runs after the current task finishes. Use for important tasks that must run.

Only recurring jobs are persisted to `~/.ggcode/cron-jobs.json` (grouped by workspace).
One-shot reminders are in-memory only and will be lost if the process exits before they fire.

One-shot (non-recurring) schedules are guarded against accidental far-future
rollover: a `HH:MM`-style schedule whose time has already passed today would
otherwise resolve to the **same time next year**, silently delaying the
reminder for months. Creating a one-shot job whose first fire time is more
than 90 days away is rejected with an error showing the computed trigger
time. If you really want a reminder that far ahead, spell out the full date
(month and day) in the schedule. Recurring jobs (daily/weekly/...) are not
affected by this limit.

A one-shot whose explicit day and month already passed **this year** is
rejected outright ("the specified date/time is in the past"), because cron
semantics would roll it to the same date next year and `far: true` does not
bypass that. The one exception is a next-year fire that is itself within the
90-day horizon: writing `0 0 1 1 *` (January 1) on December 1 is a fire 31
days out, not a stale date. Before 2026-12-01 that case was rejected too
(every January expression written in December), which broke the cron
regression test and main CI on the first of the month.

To create a genuinely far-future one-shot on purpose, pass `far: true` at the tool layer (or `Scheduler.CreateAcknowledgedFar` in Go): the job is created and a WARNING is logged, so the far fire stays visible in diagnostics.


## File-Watch Triggers (Ambient Agents)

Cron fires on a schedule; `watch` fires **on change**. Each trigger watches
a set of glob patterns and enqueues a prompt when a modification settles
(editor save-storms are coalesced by requiring the change set to stay
identical for one poll interval, plus a per-trigger cooldown).

```yaml
watch:
  - globs: ["internal/permission/*_test.go", "internal/agent/*.go"]
    prompt: "Watched files changed ({files}) - run the affected tests and report."
    queue_if_busy: false   # default; true queues the prompt instead of skipping
    cooldown_sec: 10       # default minimum re-fire interval
```

- `{files}` in the prompt is replaced with the changed paths (capped at 10);
  without it, the file list is appended.
- Globs are relative to the working directory and use `filepath.Glob`
  semantics (no `**` recursion - list directory-scoped patterns instead).
- Detection is polling-based (2s interval, no fsnotify dependency), so it
  behaves identically on macOS/Linux/Windows.
- Triggers are configuration-driven (not persisted like cron jobs) and are
  active in both the interactive TUI and daemon sessions; the TUI runtime
  starts the poller with its session cron scheduler and stops it on exit
  (v1.3.311).

## A2A (Agent-to-Agent)

Configure the A2A server for cross-instance communication:

```yaml
a2a:
  auth:
    api_key: "shared-secret"
    # oauth2:
    #   provider: "github"
    # oidc:
    #   provider: "google"
    #   client_id: "xxx"
    # mtls:
    #   cert_file: ".ggcode/certs/server.pem"
    #   key_file: ".ggcode/certs/server.key"
  lan_discovery: false
  # Runtime introspection (#5575): exposes read-only runtime/* snapshot
  # methods (busy, todos, crons, recent tool trace, conversation tail).
  # "" (default) = off, byte-identical to not having the feature.
  # "metadata" = identity/counters only; "full" = adds content faces.
  # HMAC domain key (.git/a2a.key, 0600) is the trust boundary: conversation
  # content in "full" mode is served raw to same-key peers (no content
  # redaction; size truncation only).
  introspection: ""
```

See [A2A Authentication](../a2a-auth.md) for the full guide.

## IM (Instant Messaging)

Configure IM adapters for remote access:

```yaml
im:
  output_mode: verbose  # verbose | quiet | summary
```

IM adapters (QQ, Telegram, Discord, Slack, DingTalk, Feishu, etc.) are configured at runtime via the TUI or daemon. See [IM Integration](./im-integration.md) for details.

PrivateClaw (relay sessions for the phone / desktop app) needs no adapter entry
by default; a configured entry takes `extra.relay_base_url` (or `relay_url`),
`extra.provider_label`, `extra.session_ttl_ms` and `extra.welcome_message`. The
`GGCODE_PC_RELAY_BASE_URL` environment variable replaces the default relay for
every adapter without `relay_base_url` (tests and self-hosted relays). Its
sessions are managed with `/pc` - see [PrivateClaw](./privateclaw.md).

## Memory

Memory v2: durable memories (global + project) are no longer injected into
the system prompt. The prompt carries only a fixed two-line pointer to the
`memory_recall` tool, which searches memories on demand by keyword (scope
`all` | `project` | `global`). This keeps the prompt byte-stable regardless
of store size and stops the KV-cache drift caused by injecting hundreds of
memory titles.

```yaml
memory:
  curator:
    enabled: true         # resident background curator (default true)
    model: ""             # curator LLM; empty = current provider default model
    sweep: false          # #5512 weekly autonomous adjudication sweep (default off)
    dry_run_rounds: 0     # #5527 observation window (default 0 = off)
    dry_run: false        # #5527 debug force-pin (default false)
```

- The curator watches `save_memory`/`delete_memory` events, batches them
  behind a 45s debounce, and runs headless LLM passes that tag/normalize
  titles, merge near-duplicates, and archive stale temporal facts
  ("has completed ... do NOT ..." style one-time events). Batches loop
  pass-by-pass until every pending key is settled, executed through the
  same store APIs the memory tools use. A startup sweep walks the entire
  backlog in 40-key chunks (10-minute budget, resumable cursor, repeated
  every 6h), so large stores converge instead of only curating new
  deltas. Consecutive failures trip a 10-minute breaker; nothing is
  retried on its own.
- **Fleet behaviour of the startup sweep** (2026-12-01): the first chunk
  waits a random jitter of 0-30 min after boot (never t=0), and each pass
  claims a per-store slot file (`curator-sweep-slot.json` in the memory
  directory, flock-guarded, stale after 10 min, heartbeat-refreshed
  between chunks). A store another live instance is already curating is
  left out of this instance's pass. Before this, every instance of a
  batch-restarted fleet started curating the shared global backlog at
  boot, i.e. N x ceil(backlog/40) concurrent LLM requests. The
  event-driven loop (45s debounce on new saves) is not delayed by the
  jitter.
- `sweep: true` opts into the #5512 autonomous weekly adjudication round
  over global memory (`ggcode memory sweep` runs one on demand,
  `--gate` the double-run go-live self-certification). `dry_run_rounds: N`
  (#5527) is the opt-in observation window: the first N sweep rounds
  produce a verdict table only — full five-action schema with rationale,
  written to `sweep-audit.jsonl` with `dry_run:true` per record — while
  the store stays untouched; round N+1 onward auto-applies. The rounds
  count persists in `sweep-state.json` and observe-only rounds still
  count toward sweep scheduling. `dry_run: true` force-pins observe-only
  for every round (unbounded) until unset. Both default off; the flag is
  read live at each tick.

## Environment Variables

| Variable | Description |
|----------|-------------|
| `GGCODE_API_KEY` | Fallback API key (used if no key in config) |
| `GGCODE_ZAI_API_KEY` | Z.ai provider API key |
| `ANTHROPIC_API_KEY` | Anthropic API key |
| `OPENAI_API_KEY` | OpenAI API key |
| `GGCODE_DEBUG` | Enable debug logging (`1` to enable) |
| `GGCODE_SESSIONIDX_TOTAL_BUDGET` | Cap on the decoded sibling-session-index heap per instance, in bytes (default `268435456` = 256MB). `0` disables the cap — only sensible for the shared index host. Keeps non-host instances from holding multi-GB decoded indexes (#5149 amplification) |
| `GGCODE_CHAT_MAX_ITEMS` | Chat-list watermark: max rendered items kept in the TUI scrollback before the oldest are trimmed to 75% (default `250`). Full transcripts stay on disk (session JSONL). Raise it (e.g. `2000`) for longer visual scrollback at the cost of memory |
| `GGCODE_MEMRECLAIM_INTERVAL` | Seconds between conditional heap-to-OS reclaim passes (default `1800`). Each tick calls `debug.FreeOSMemory()` only when idle spans exceed the threshold, shrinking RSS that MADV_FREE would otherwise pin. `0` disables (#5682) |
| `GGCODE_MEMRECLAIM_THRESHOLD` | Idle-span bytes that must accumulate before a reclaim fires (default `536870912` = 512MB; floor 64MB). Below it, ticks are no-ops. Idle spans are the freed spans not yet returned to the OS (`HeapIdle` minus `HeapReleased`), so a tick after a big release is a no-op. Independent of the ticks, the TUI reclaims right after a session restore once 64MB of idle spans pile up (#6162): on macOS a freed page that waits too long gets compressed and then stays in the process footprint even after the runtime releases it |
| `GGCODE_MEM_SAMPLE` | Memory sampling with variable-level detail: `1`/`true` (or creating the marker file `~/.ggcode/mem-sample`) makes each reclaim tick append one JSONL record to `~/.ggcode/memstats-<pid>.jsonl` — MemStats summary plus the top-10 heap consumers aggregated by allocation site (in-use bytes + live objects per site), plus a `native` block (`mallocBytes` live in the C allocator, `mallocNodes` allocations, `footprintBytes` = the Activity Monitor number on macOS) for memory no Go profile can see. Default off. For an ad-hoc look from a running TUI use `/mem`, `/mem dump` and `/mem gc` instead of restarting with sampling on; for a live reading from outside at any interval use `ggcode observe` ([Observability](observability.md)) |
| `~/.ggcode/ctx-sample` (marker) | Prompt-cache drift sampling (#5812): creating this marker file makes each completed model turn append one JSONL record to `~/.ggcode/ctxstats-<pid>.jsonl` — stable system-head SHA-256 fingerprint, head bytes, non-tail mutation seq, provider cache usage (read/write tokens), hit_ratio, and drift_event with reason classification (`expected-append`/`compaction`/`ptl-truncate`/`unknown`; unknown drift logs a WARN). First record baselines the head (never drifts). Default off; sampling failures are silently swallowed and never affect the agent loop |
| `GGCODE_MEM_SAMPLE_TOP` | Number of top allocation sites kept per sampling record (default `10`) |
| `GGCODE_MEM_SAMPLE_JSONL_DIR` | Directory for the sampling JSONL records (default `~/.ggcode`) |
| `GGCODE_TOOL_TAPE` | Deterministic tool-call cassette: `record:<path>` or `replay:<path>` (one indented JSON document, `{"version": N, "entries": [...]}`). Replay misses fail closed — never a silent live call. A tape that records a `NoFit` observation shot is written with `"version": 2`; binaries older than v1.3.311 refuse it (version mismatch) instead of refitting the shot under the replayed coordinates. Tapes without one stay version 1 and load everywhere |
| `GGCODE_LLM_TAPE` | LLM response cassette: `record:<path>` or `replay:<path>` (JSONL). Set together with `GGCODE_TOOL_TAPE` to reproduce a full trajectory offline with zero network calls. The TUI, pipe, daemon and desktop close their record handles on teardown; under `ggcode acp` they live for the process lifetime (released at exit, see [ACP](acp.md)) |
| `GGCODE_LLM_FAULT` | Deterministic LLM fault injection for agent chaos testing (sa-65): comma-separated `<kind>@<call>` directives with 1-based call index; kinds `crash`, `omit-tool`, `omit-content`, `value-args`, `value-text`. Pairs with `GGCODE_LLM_TAPE=replay:<path>` to test resilience mechanisms offline; invalid directives are skipped |
| `${ENV_VAR}` | Expansion syntax used throughout YAML config |

> API keys in `keys.env` are referenced via `${VAR}` expansion in the YAML - they are never stored directly in `ggcode.yaml`.
