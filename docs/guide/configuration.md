# Configuration

## Config files

| File | Contents |
|------|----------|
| `~/.ggcode/ggcode.yaml` | Main config: active `vendor` / `endpoint` / `model`, behavior keys, hooks, sub-agents, A2A, ... |
| `~/.ggcode/vendors.yaml` | The `vendors` map (presets plus your edits) |
| `~/.ggcode/im.yaml` | The `im` section (adapters and bindings) |
| `~/.ggcode/mcp_servers.yaml` | The `mcp_servers` list |
| `~/.ggcode/keys.env` | Secrets (`export OPENAI_API_KEY=...`), referenced from the YAML as `${VAR}` |
| `~/.ggcode/instances/<hash>/ggcode.yaml` | Per-workspace overrides (the `instance` scope of the config setters and of `ggcode im config ... --scope instance`) |
| `~/.ggcode/profiles/<name>.yaml` | A profile selected with `--profile <name>` |

A `vendors:`, `im:` or `mcp_servers:` section written inside `ggcode.yaml` still loads; on the next start it is moved to its own file. `ggcode config` prints the merged effective configuration with secrets masked. `ggcode.example.yaml` in the repository shows the full shape.

### Resolution order

```
1. --config <path>        explicit flag (highest)
2. --profile <name>       ~/.ggcode/profiles/<name> ("default" = the user config); not with --config
3. ./ggcode.yaml          current directory
4. ./.ggcode/ggcode.yaml  project-local
5. ~/.ggcode/ggcode.yaml  user config (default)
```

The chosen file is then merged with the workspace's instance config (instance values win). Env vars are expanded with `${VAR}` everywhere in the YAML.

## Core keys

| Key | Default | Description |
|-----|---------|-------------|
| `vendor` | `zai` | Active vendor key (a key of `vendors`, e.g. `openai`, `anthropic`, `deveco`) |
| `endpoint` | `cn-coding-openai` | Named endpoint under `vendors.<vendor>.endpoints` - not a URL |
| `model` | `glm-5-turbo` | Model override; empty = the endpoint's `selected_model`, else `default_model` |
| `aux_model` | - | Cheaper model on the same endpoint for auxiliary calls (compaction summaries, autopilot strategist, health check); empty = `model`. Failure falls back to the main model |
| `language` | `en` | Interface language: `en`, `zh-CN`, `zh-TW`, `ja`, `ko`, `es`, `fr`, `de`, `ru`, `pt`, `vi` (regional aliases such as `zh-hk`, `pt-br`, `japanese` normalize to these; anything else loads as English). `--plain` ships `en` and `zh-CN` only |
| `default_mode` | `supervised` | Permission mode for new sessions: `supervised` or `bypass` (`auto` / `autopilot` are legacy aliases). See [Permission Modes](modes.md) |
| `output_style` | `default` | Response verbosity: `default`, `concise`, `detailed`, `socratic` (`/style`) |
| `extra_prompt` | - | Text appended to the system prompt |
| `allowed_dirs` | `[.]` | Directories the agent may access |
| `protected_paths` | - | Paths the write tools refuse even inside the sandbox |
| `max_iterations` | `0` | Agent loop limit per turn (0 = unlimited) |
| `session_token_budget` | `0` | Max total tokens (input + output) per run incl. sub-agent spend; hard stop with a summary. 0 = off |
| `session_cost_limit_usd` | `0` | Max priced USD spend per run (metered models with known pricing; subscription models accumulate $0) |
| `session_time_budget` | `0` | Wall-clock soft budget per run (duration, e.g. `1h`); 0 = off |
| `session_timeout` | `0` | Wall-clock hard timeout per run (duration); 0 = none, except 72h in bypass (cruise) mode |
| `tool_call_budget` | `0` | Hard cap on tool calls per run; 0 = off |
| `disable_handoff` | `false` | Do not inject the previous-session handoff brief into fresh sessions |
| `mcp_sampling_disabled` | `false` | Refuse MCP `sampling/createMessage` requests |
| `onboard_incomplete` | - | Set by the wizard when it ended without a usable key; makes ggcode offer onboarding again |

`--token-budget` / `--time-budget` override the two budgets for one run.

## Vendors and endpoints

Vendors live in `~/.ggcode/vendors.yaml`. Each vendor has a `display_name`, an optional vendor-level `api_key` and named `endpoints`; every endpoint declares its own `protocol` and `base_url` (vendor-level `protocol` / `reasoning_effort` keys are not read - set them on the endpoint):

```yaml
vendors:
  openai:
    display_name: OpenAI
    api_key: ${OPENAI_API_KEY}     # vendor-level key, inherited by endpoints without their own
    endpoints:
      api:                          # the built-in endpoint id; "default" is NOT special
        display_name: OpenAI API
        protocol: openai
        base_url: https://api.openai.com/v1
        auth_type: api_key          # api_key (default) | oauth (copilot, deveco, anthropic/oauth)
        default_model: gpt-4o-mini
        selected_model: gpt-4o
        models: [gpt-4o, gpt-4o-mini]   # static list; /connect "discover models" appends live results
        context_window: 0           # 0 = per-model capability table
        max_tokens: 0               # 0 = per-model capability table
        request_timeout: 0s         # per-call deadline; 0 = none (unbounded in-place retry on timeouts)
        max_retries: 0              # attempt budget; 0 = default 20
        reasoning_effort: high      # low | medium | high (default high; "" sends nothing)
        thinking_mode: auto         # anthropic: auto | manual | adaptive
        context_editing: ""         # anthropic: tool_results | thinking | all
        tool_choice: auto           # auto | required | none
        strict_tools: false         # openai/anthropic grammar-constrained tool inputs
        strict_tools_allow: [read_file, edit_file, write_file, run_command]
        logprobs: false             # openai/gemini confidence telemetry
        text_verbosity: ""          # openai-responses: low | medium | high
        service_tier: ""            # openai/openai-responses: auto | default | flex | priority | fast | scale
        responses_background: false # openai-responses background mode
        server_tools: []            # provider-executed tools: [{type: web_search}, ...]
        memory_tool: false          # openai-responses
        supports_vision: true       # override the capability table
        model_limits: {}            # per-model {context_window, max_tokens, request_timeout, max_retries}
        tags: [official]
```

Protocols: `openai` (chat completions), `openai-responses` (Responses API; an `openai` endpoint whose `base_url` ends in `/responses` is routed there too), `anthropic`, `gemini`, `copilot` (GitHub OAuth). See [Providers](providers.md) for the built-in presets and the semantics of each key.

### API keys

Keys are stored in `~/.ggcode/keys.env` as `export NAME=value` lines and referenced as `${NAME}` in the YAML; plaintext keys found in the YAML are migrated there (the startup `confirmPlaintextAPIKeys` flow; disabled with `GGCODE_SKIP_AUTOCONFIG`). An endpoint key (`vendors.<v>.endpoints.<e>.api_key`) overrides the vendor key. `/connect` edits keys with masked input (blank keeps the current key).

### Provider failover

```yaml
fallback:                      # single fallback (kept for compatibility)
  enabled: true
  vendor: anthropic
  endpoint: api
  model: claude-sonnet-4-5
fallbacks:                     # ordered chain, tried after `fallback`
  - enabled: true
    vendor: deepseek
    endpoint: api
    model: deepseek-chat
```

A fallback entry counts only when `enabled`, `vendor` and `model` are set. The chain takes over on quota exhaustion, auth errors, sustained transient failures, or when a `request_timeout` fires. See [Providers](providers.md#timeouts-and-retry-behavior).

## Tools, plugins, MCP

```yaml
tool_permissions:          # per-tool rule: allow | ask | deny
  run_command: ask
  git_commit: deny
```

Explicit rules win over the mode default in every mode; they cannot cross the safety floors (see [Permission Modes](modes.md)).

```yaml
plugins:
  - name: my-grpc-tool            # gRPC plugin: a subprocess speaking the plugin protocol
    type: grpc                    # grpc (default) | command | so
    command: ["./bin/my-plugin"]
    env: {API_KEY: "${MY_API_KEY}"}
  - name: my-cmd-tool             # command plugin: wraps shell commands as tools
    type: command
    commands:
      - name: deploy
        description: Deploy the current project
        execute: ./scripts/deploy.sh
        args: ["--prod"]          # the tool also takes a free-text `args` parameter
```

`type: so` (`go-plugin`) loads a Go `.so` from `path`. `~/.ggcode/plugins/` is scanned for additional entries. See [gRPC Plugins](grpc-plugins.md).

```yaml
mcp_servers:
  - name: filesystem
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    env: {}
  - name: remote
    type: http                    # stdio (default) | http | ws
    url: https://mcp.example.com/mcp
    headers: {Authorization: "Bearer ${MCP_TOKEN}"}
    read_only: false              # block write/create/delete/execute tools
    stateless: false              # MCP 2026-07-28 stateless mode
    allow_tool_drift: false       # suppress tool-definition drift alerts
    skip_osv_check: false         # skip the OSV malware gate for package-runner commands
    oauth_client_id: ""
    oauth_client_secret: ""
```

Workspace `.mcp.json` servers are gated behind `ggcode mcp approve-project`. See [MCP](mcp.md).

```yaml
lsp_servers:
  go: {binary: /usr/local/bin/gopls, args: ["-rpc.trace"]}
  rust: {binary: rust-analyzer}
```

After every edit, diagnostics are compared with a pre-edit snapshot and only newly introduced issues are shown ([design](../design/diagnostic-baseline-diffing.md)).

```yaml
sandbox:
  enabled: false
  allow_network: true
  extra_write_paths: []
```

## Behavior

```yaml
subagents:
  max_concurrent: 16      # simultaneous sub-agents (0 or negative = 16)
  max_total: 0            # lifetime spawn budget per session; 0 = unlimited
  timeout: 0s             # per sub-agent run; 0 = 180m
  show_output: false      # stream sub-agent events to the parent UI

swarm:
  max_teammates_per_team: 16
  teammate_timeout: 0s          # per teammate task; 0 = none
  inbox_size: 32
  poll_interval: 1s
  teammate_early_compact_ratio: 0.70   # proactive pre-compact trigger; 0 disables

verify:
  auto_after_run: false          # run the post-loop verification pass after a run that edited code
  claims_supervision: false      # supervise the run's claims against evidence
  adversarial_review: false      # adversarial review of changes

watch:                           # file-watch triggers: a prompt when globs change
  - globs: ["internal/permission/*_test.go"]
    prompt: "Watched files changed ({files}) - run the affected tests and report."
    queue_if_busy: false
    cooldown_sec: 10
```

`watch` globs are relative to the working directory with `filepath.Glob` semantics (no `**`), polled every 2s; `{files}` is replaced with the changed paths (max 10). Cron jobs are created by the `cron_create` tool (`queue_if_busy` is a tool parameter); only recurring jobs persist to `~/.ggcode/cron-jobs.json`. See [Multi-Agent Modes](multi-agent-modes.md), [Persistent Teams](persistent-teams.md).

```yaml
ui:
  sidebar_visible: true
  theme: dark                     # dark | light | high-contrast (env GGCODE_TUI_THEME overrides)
  keybindings: {palette.open: ctrl+p, sidebar.toggle: ctrl+b}   # overrides by action name (/keys lists them)

notifications:
  mode: long                      # all | long | errors | off
  bell: true
  desktop: false
  min_duration_sec: 3             # "long" threshold
  input_bell_delay_sec: 5         # delayed "input needed" ring; negative disables

statusline:                       # user-scripted status bar; see statusline.md
  command: ""
  timeout_ms: 2000
  osc_7501: false

stream:                           # screen-stream targets; see desktop.md
  hardware_encoder: ""
  fps: 0
  width: 0
  height: 0
  quality: 0
  font_size: 0
  font_path: ""
  targets: [{name: "", enabled: false, url: "", key: ""}]

impersonate:                      # client identity presets for provider requests
  preset: none                    # none | claude-cli | codex-cli | gemini-cli | opencode | copilot | cline | aider
  custom_version: ""
  custom_headers: {}
```

## Memory

```yaml
memory:
  curator:
    enabled: true                 # resident background curator (default true)
    model: ""                     # curator LLM; empty = current provider default model
    sweep: false                  # weekly autonomous adjudication sweep (ggcode memory sweep runs one on demand)
    dry_run_rounds: 0             # first N sweep rounds produce verdicts only (audit to sweep-audit.jsonl)
    dry_run: false                # force observe-only rounds
```

Durable memories are not injected into the prompt; the agent searches them with `memory_recall` (see [Project Memory](project-memory.md)).

## Hooks

```yaml
hooks:
  pass_env: [GITHUB_TOKEN, MY_TOOL_*]   # extra env vars forwarded to hook commands
  pre_tool_use:
    - match: "run_command(rm -rf *)"
      command: "echo 'blocked' >&2; exit 2"
```

Nine events (`on_user_message`, `pre_tool_use`, `post_tool_use`, `pre_compact`, `on_compaction`, `on_agent_stop`, `on_stream_stop`, `on_session_start`, `on_session_end`), `command` and `http` hook types, match patterns and the payload schema: see [Hooks](hooks.md).

## IM

```yaml
im:
  enabled: false
  output_mode: verbose            # verbose | quiet | summary (per-adapter override: adapters.<name>.output_mode)
  active_session_policy: ""
  require_local_session: false
  remote_dangerous_commands: false  # allow /mode bypass over IM
  streaming: {enabled: false, transport: "", edit_interval_sec: 0, buffer_threshold: 0, cursor: ""}
  stt: {provider: "", base_url: "", api_key: "", model: "", local_model: ""}
  adapters:
    my-tg:
      enabled: true
      platform: telegram
      transport: ""
      command: ""
      args: []
      env: {}
      allow_from: []
      output_mode: ""
      targets: [{id: "", label: "", channel: "", thread: "", metadata: {}}]
      extra: {bot_token: "${TELEGRAM_BOT_TOKEN}"}   # platform credentials
```

Managed by `ggcode im ...` and the `/im` panel. See [IM Integration](im-integration.md).

## A2A, LAN chat, tunnels

```yaml
a2a:
  disabled: false
  host: 0.0.0.0
  port: 0                          # 0 = pick a free port
  max_tasks: 5
  task_timeout: 5m
  interfaces: []
  require_auth: false              # refuse the unauthenticated loopback arm even without credentials
  introspect_same_workspace_only: false
  delegation: {require_on_behalf_of: false, max_depth: 0}
  extensions: []                   # [{uri, description, required, params}]
  activate_extensions: []
  auth:
    api_key: ""                    # or api_keys: [...]
    hmac_secret: ""
    valid_issuers: []
    # oauth2: {provider, client_id, client_secret, issuer_url, scopes, flow}
    # oidc: {provider, client_id, client_secret, issuer_url, scopes, flow}
    # mtls: {cert_file: server.pem, key_file: server.key, ca_file: ca.pem}

lanchat:
  dm_cooldown: 30s                 # per-pair cooldown for agent-originated DMs
  require_approval_for_agents: false
  api_key: ""                      # empty = the shared LAN key

etunnel:                           # public WebUI tunnel (/et setup, /et login write these)
  subdomain: ""
  token: ""
  plan: ""
  subdomains: []

p2p:
  disabled: false                  # WebRTC direct path for mobile shares
```

`a2a.introspection` is deprecated: runtime introspection is always on, `introspect_same_workspace_only` is the remaining switch. See [A2A Authentication](../a2a-auth.md), [A2A](a2a.md), [LAN Chat](lan-chat.md), [WebUI](webui.md).

## Gates

```yaml
gates:
  merge:
    enabled: true
    commands: [gh pr merge, gh pr close]   # default protected lifecycle commands
    hold_patterns: []
    preflight_ttl: 60s            # 1s..10m: how long a PREFLIGHT: PASS stays fresh
```

See [Gates](gates.md).

## Environment variables

Environment variables are listed in [Environment Variables](environment-variables.md); provider keys such as `OPENAI_API_KEY` are read through `${VAR}` references in `keys.env` and the vendor file.
