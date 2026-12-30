# Configuration

## Config files

| File | Contents |
|------|----------|
| `~/.ggcode/ggcode.yaml` | Main config: active `vendor` / `endpoint` / `model`, behavior keys, hooks, sub-agents, A2A, ... |
| `~/.ggcode/vendors.yaml` | The `vendors` map (built-in presets plus your edits) |
| `~/.ggcode/im.yaml` | The `im` section (adapters) |
| `~/.ggcode/mcp_servers.yaml` | The `mcp_servers` list |
| `~/.ggcode/keys.env` | Secrets (`export OPENAI_API_KEY=...`), referenced from the YAML as `${VAR}` |
| `~/.ggcode/instances/<hash>/ggcode.yaml` | Per-workspace overrides (the `instance` scope of the config setters and `ggcode im config ... --scope instance`) |
| `~/.ggcode/profiles/<name>.yaml` | Profile selected with `--profile <name>` |

A `vendors:`, `im:` or `mcp_servers:` section inside `ggcode.yaml` still loads and is moved to its own file on the next start. `ggcode config` prints the merged effective configuration with secrets masked; `ggcode.example.yaml` in the repository shows the full shape. Environment variables: [Environment Variables](environment-variables.md).

Resolution: `--config <path>` > `--profile <name>` (`default` = the user config; not with `--config`) > `./ggcode.yaml` > `./.ggcode/ggcode.yaml` > `~/.ggcode/ggcode.yaml`. The chosen file is merged with the workspace's instance config (instance values win); `${VAR}` is expanded everywhere.

## Core keys

| Key | Default | Description |
|-----|---------|-------------|
| `vendor` | `zai` | Active vendor key (a key of `vendors`, e.g. `openai`, `anthropic`, `deveco`) |
| `endpoint` | `cn-coding-openai` | Named endpoint under `vendors.<vendor>.endpoints` - not a URL |
| `model` | `glm-5-turbo` | Model override; empty = the endpoint's `selected_model`, else `default_model` |
| `aux_model` | - | Cheaper model on the same endpoint for auxiliary calls (compaction summaries, autopilot strategist, health check); empty = `model`; failure falls back to the main model |
| `language` | `en` | `en`, `zh-CN`, `zh-TW`, `ja`, `ko`, `es`, `fr`, `de`, `ru`, `pt`, `vi` (aliases such as `zh-hk`, `pt-br`, `japanese` normalize; anything else loads as English). `--plain` ships `en` and `zh-CN` only |
| `default_mode` | `supervised` | Permission mode for new sessions: `supervised` or `bypass` (`auto` / `autopilot` are legacy aliases) - see [Permission Modes](modes.md) |
| `output_style` | `default` | `default`, `concise`, `detailed`, `socratic` (`/style`) |
| `extra_prompt` | - | Text appended to the system prompt |
| `allowed_dirs` | `[.]` | Directories the agent may access |
| `protected_paths` | - | Paths the write tools refuse even inside the sandbox |
| `max_iterations` | `0` | Agent loop limit per turn (0 = unlimited) |
| `session_token_budget` | `0` | Max total tokens (input + output) per run incl. sub-agent spend; hard stop with a summary. 0 = off |
| `session_cost_limit_usd` | `0` | Max priced USD spend per run (metered models with known pricing; subscription models accumulate $0) |
| `session_time_budget` | `0` | Wall-clock soft budget per run (duration, e.g. `1h`); 0 = off |
| `session_timeout` | `0` | Wall-clock hard timeout per run; 0 = none, except 72h in bypass (cruise) mode |
| `tool_call_budget` | `0` | Hard cap on tool calls per run; 0 = off |
| `disable_handoff` | `false` | Do not inject the previous-session handoff brief into fresh sessions |
| `mcp_sampling_disabled` | `false` | Refuse MCP `sampling/createMessage` requests |
| `onboard_incomplete` | - | Set by the wizard when it ended without a usable key; makes ggcode offer onboarding again |

`--token-budget` / `--time-budget` override the two budgets for one run.

## Vendors and endpoints

Vendors live in `~/.ggcode/vendors.yaml`: a `display_name`, an optional vendor-level `api_key` and named `endpoints`, each with its own `protocol` and `base_url` (vendor-level `protocol` / `reasoning_effort` are not read - set them on the endpoint).

```yaml
vendors:
  openai:
    display_name: OpenAI
    api_key: ${OPENAI_API_KEY}          # vendor-level key, inherited by endpoints without their own
    endpoints:
      api:                               # the built-in endpoint id; "default" is NOT special
        protocol: openai                 # openai | openai-responses | anthropic | gemini | copilot
        base_url: https://api.openai.com/v1
        auth_type: api_key               # api_key (default) | oauth (copilot, deveco, anthropic/oauth)
        default_model: gpt-4o-mini       # used when selected_model and `model` are empty
        selected_model: gpt-4o
        models: [gpt-4o, gpt-4o-mini]    # static list; /connect "discover models" appends live results
        context_window: 0                # 0 = per-model capability table
        max_tokens: 0                    # 0 = per-model capability table
        request_timeout: 0s              # per-call deadline; 0 = none (unbounded in-place retry on timeouts)
        max_retries: 0                   # attempt budget; 0 = default 20
        reasoning_effort: high           # low | medium | high (default high; "" sends nothing)
        thinking_mode: auto              # anthropic: auto | manual | adaptive
        context_editing: ""              # anthropic: tool_results | thinking | all
        tool_choice: auto                # auto | required | none
        strict_tools: false              # openai/anthropic grammar-constrained tool inputs
        strict_tools_allow: [read_file, edit_file, write_file, run_command]
        logprobs: false                  # openai/gemini confidence telemetry
        text_verbosity: ""               # openai-responses: low | medium | high
        service_tier: ""                 # openai/openai-responses: auto | default | flex | priority | fast | scale
        responses_background: false      # openai-responses background mode
        server_tools: []                 # provider-executed tools, e.g. [{type: web_search}]
        memory_tool: false               # openai-responses
        supports_vision: true            # override the capability table
        model_limits: {}                 # per-model {context_window, max_tokens, request_timeout, max_retries}
        tags: [official]
```

Protocols: `openai` (chat completions; a `base_url` ending in `/responses` is routed to the Responses API), `openai-responses`, `anthropic`, `gemini`, `copilot` (GitHub OAuth). Semantics of each key: [Providers](providers.md).

### API keys

Keys live in `~/.ggcode/keys.env` (`export NAME=value`) and are referenced as `${NAME}`; plaintext keys found in the YAML are migrated there (startup `confirmPlaintextAPIKeys` flow, disabled with `GGCODE_SKIP_AUTOCONFIG`). An endpoint `api_key` overrides the vendor key. `/connect` edits keys with masked input (blank keeps the current key).

### Provider failover

```yaml
fallback:                       # single fallback, tried first
  {enabled: true, vendor: anthropic, endpoint: api, model: claude-sonnet-4-5}
fallbacks:                      # ordered chain after `fallback`
  - {enabled: true, vendor: deepseek, endpoint: api, model: deepseek-chat}
```

An entry counts only when `enabled`, `vendor` and `model` are set. The chain takes over on quota exhaustion, auth errors, sustained transient failures or a fired `request_timeout` ([Providers](providers.md#timeouts-and-retry-behavior)).

## Tools, plugins, MCP, LSP, sandbox

```yaml
tool_permissions:               # per-tool rule: allow | ask | deny
  run_command: ask
  git_commit: deny

plugins:
  - name: my-grpc-tool          # gRPC plugin: a subprocess speaking the plugin protocol
    type: grpc                  # grpc (default) | command | so
    command: ["./bin/my-plugin"]
    env: {API_KEY: "${MY_API_KEY}"}
  - name: my-cmd-tool           # command plugin: shell commands as tools (each tool also takes a free-text `args`)
    type: command
    commands:
      - {name: deploy, description: Deploy the current project, execute: ./scripts/deploy.sh, args: ["--prod"]}

lsp_servers:
  go: {binary: /usr/local/bin/gopls, args: ["-rpc.trace"]}
  rust: {binary: rust-analyzer}

sandbox: {enabled: false, allow_network: true, extra_write_paths: []}
```

- `tool_permissions` rules win over the mode default in every mode but cannot cross the safety floors ([Permission Modes](modes.md)).
- `type: so` (`go-plugin`) loads a Go `.so` from `path`; `~/.ggcode/plugins/` is scanned for more entries - see [gRPC Plugins](grpc-plugins.md).
- `mcp_servers` keys (`type` stdio/http/ws, `url`, `headers`, `env`, `read_only`, `stateless`, `allow_tool_drift`, `skip_osv_check`, `oauth_client_id`, `oauth_client_secret`) are documented in [MCP](mcp.md#server-options); workspace `.mcp.json` servers need `ggcode mcp approve-project`.
- After every edit, LSP diagnostics are diffed against a pre-edit snapshot and only new issues are shown ([design](../design/diagnostic-baseline-diffing.md)).
- `sandbox.enabled` wraps shell commands in an OS-level sandbox (`allow_network` defaults to true, `extra_write_paths` adds writable directories).

## Behavior

```yaml
subagents:
  max_concurrent: 16            # simultaneous sub-agents (0 or negative = 16)
  max_total: 0                  # lifetime spawn budget per session; 0 = unlimited
  timeout: 0s                   # per sub-agent run; 0 = 180m
  show_output: false            # stream sub-agent events to the parent UI

swarm:
  max_teammates_per_team: 16
  teammate_timeout: 0s          # per teammate task; 0 = none
  inbox_size: 32
  poll_interval: 1s
  teammate_early_compact_ratio: 0.70   # proactive pre-compact trigger; 0 disables

verify: {auto_after_run: false, claims_supervision: false, adversarial_review: false}
  # auto_after_run: post-loop verification after a run that edited code; claims_supervision: check the run's claims; adversarial_review: adversarial review of changes

watch:                          # file-watch triggers: a prompt when globs change
  - globs: ["internal/permission/*_test.go"]
    prompt: "Watched files changed ({files}) - run the affected tests and report."
    queue_if_busy: false
    cooldown_sec: 10

ui:
  sidebar_visible: true
  theme: dark                   # dark | light | high-contrast (GGCODE_TUI_THEME overrides)
  keybindings: {palette.open: ctrl+p, sidebar.toggle: ctrl+b}   # by action name (/keys lists them)

notifications:
  mode: long                    # all | long | errors | off
  bell: true
  desktop: false
  min_duration_sec: 3           # "long" threshold
  input_bell_delay_sec: 5       # delayed "input needed" ring; negative disables

statusline: {command: "", timeout_ms: 2000, osc_7501: false}   # see statusline.md

stream: {hardware_encoder: "", fps: 0, width: 0, height: 0, quality: 0, font_size: 0, font_path: "", targets: [{name: "", enabled: false, url: "", key: ""}]}   # screen-stream targets (desktop)

impersonate:                    # client identity for provider requests
  preset: none                  # none | claude-cli | codex-cli | gemini-cli | opencode | copilot | cline | aider
  custom_version: ""
  custom_headers: {}
```

`watch` globs are relative to the working directory (`filepath.Glob`, no `**`), polled every 2 s; `{files}` becomes the changed paths (max 10). Cron jobs come from the `cron_create` tool (`queue_if_busy` is a tool parameter); only recurring jobs persist to `~/.ggcode/cron-jobs.json`. Sub-agents and teams: [Multi-Agent Modes](multi-agent-modes.md), [Persistent Teams](persistent-teams.md).

## Memory

```yaml
memory:
  curator:
    enabled: true               # resident background curator (default true)
    model: ""                   # curator LLM; empty = the current provider's default model
    sweep: false                # weekly autonomous adjudication sweep (ggcode memory sweep runs one on demand)
    dry_run_rounds: 0           # first N sweep rounds write verdicts only (sweep-audit.jsonl)
    dry_run: false              # force observe-only rounds
```

Durable memories are not injected into the prompt; the agent searches them with `memory_recall` ([Project Memory](project-memory.md)).

## Hooks

`hooks:` holds `pass_env` and one list per event (`on_user_message`, `pre_tool_use`, `post_tool_use`, `pre_compact`, `on_compaction`, `on_agent_stop`, `on_stream_stop`, `on_session_start`, `on_session_end`); hook fields, match patterns and the payload: [Hooks](hooks.md).

## IM

```yaml
im:
  enabled: false
  output_mode: verbose          # verbose | quiet | summary (per adapter: adapters.<name>.output_mode)
  active_session_policy: ""
  require_local_session: false
  remote_dangerous_commands: false   # allow /mode bypass over IM
  streaming: {enabled: false, transport: "", edit_interval_sec: 0, buffer_threshold: 0, cursor: ""}
  stt: {provider: "", base_url: "", api_key: "", model: "", local_model: ""}
  adapters:
    my-tg: {enabled: true, platform: telegram, transport: "", command: "", args: [], env: {}, allow_from: [], output_mode: "",
            targets: [{id: "", label: "", channel: "", thread: "", metadata: {}}], extra: {bot_token: "${TELEGRAM_BOT_TOKEN}"}}
    # transport "" = auto; allow_from = allowed source IDs; extra = platform credentials (see IM Integration)
```

Managed by `ggcode im ...` and `/im` - see [IM Integration](im-integration.md).

## A2A, LAN chat, tunnels

```yaml
a2a:
  disabled: false
  host: 0.0.0.0
  port: 0                       # 0 = a free port
  max_tasks: 5
  task_timeout: 5m
  interfaces: []
  require_auth: false           # refuse the unauthenticated loopback arm even without credentials
  introspect_same_workspace_only: false
  delegation: {require_on_behalf_of: false, max_depth: 0}
  extensions: []                # [{uri, description, required, params}]
  activate_extensions: []
  auth: {api_key: "", hmac_secret: "", valid_issuers: []}   # or api_keys: [...]
  # auth.oauth2 / auth.oidc: {provider, client_id, client_secret, issuer_url, scopes, flow}
  # auth.mtls: {cert_file: server.pem, key_file: server.key, ca_file: ca.pem}

lanchat: {dm_cooldown: 30s, require_approval_for_agents: false, api_key: ""}   # per-pair DM cooldown; empty api_key = the shared LAN key

etunnel: {subdomain: "", token: "", plan: "", subdomains: []}           # public WebUI tunnel; /et setup and /et login write these

p2p: {disabled: false}          # WebRTC direct path for mobile shares

gates:
  merge: {enabled: true, commands: [gh pr merge, gh pr close], hold_patterns: [], preflight_ttl: 60s}
  # commands: protected lifecycle commands; preflight_ttl (1s..10m): how long a PREFLIGHT: PASS stays fresh
```

Runtime introspection is always on (`a2a.introspection` is ignored); `introspect_same_workspace_only` is the remaining switch. See [A2A Authentication](../a2a-auth.md), [A2A](a2a.md), [LAN Chat](lan-chat.md), [WebUI](webui.md) and [Gates](gates.md).
