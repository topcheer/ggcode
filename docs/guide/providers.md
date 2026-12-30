# Providers & Endpoints

Configure which LLM provider ggcode connects to: the active `vendor` / `endpoint` / `model` keys, the `vendors` map in `~/.ggcode/vendors.yaml`, and the keys in `~/.ggcode/keys.env`. Config keys are documented in [Configuration](configuration.md#vendors-and-endpoints).

## Built-in vendor presets

`internal/config` ships these vendors (`ggcode config` prints the full table with models). The endpoint id is what `endpoint:` selects; `default` is not a special name.

| Vendor | Display name | Endpoints (protocol, base URL) | Key env var | Default model |
|--------|--------------|---------------------------------|-------------|---------------|
| `zai` (default vendor) | Z.ai | `cn-coding-openai`, `cn-coding-anthropic`, `global-coding-openai`, `global-coding-anthropic`, `cn-api-openai`, `global-api-openai` | `ZAI_API_KEY` | `glm-5-turbo` (coding), `glm-4.5-air` (api) |
| `opencode` | OpenCode Zen | `zen-anthropic`, `zen-openai` (`https://opencode.ai/zen/v1`) | `OPENCODE_API_KEY` or `ggcode login opencode` | `claude-haiku-4-5`, `mimo-v2.5-free` |
| `deveco` | DevEco Code | `cn` (openai, `https://cn.devecostudio.huawei.com/sse/codeGenie/maas/v2`, OAuth) | HUAWEI ID login | `DeepSeek-V4.1-Flash-1017` |
| `anthropic` | Anthropic | `api` (`https://api.anthropic.com`), `oauth` | `ANTHROPIC_API_KEY` | `claude-3-5-sonnet-latest`, `claude-sonnet-4-20250514` |
| `openai` | OpenAI | `api` (`https://api.openai.com/v1`) | `OPENAI_API_KEY` | `gpt-4o-mini` |
| `google` | Google Gemini | `api` (`https://generativelanguage.googleapis.com`, gemini) | `GEMINI_API_KEY` | `gemini-1.5-flash` |
| `deepseek` | DeepSeek | `api` (`https://api.deepseek.com/v1`) | `DEEPSEEK_API_KEY` | `deepseek-chat` |
| `moonshot` | Moonshot AI | `api` (`https://api.moonshot.cn/v1`) | `MOONSHOT_API_KEY` | `moonshot-v1-8k` |
| `kimi` | Kimi Coding Plan | `coding-openai`, `coding-anthropic` (`https://api.kimi.com/coding/v1`, `/coding/`) | `KIMI_API_KEY` | `kimi-for-coding` |
| `minimax` | MiniMax Token Plan | `token-plan-openai`, `token-plan-anthropic` (`api.minimaxi.com`), `global-openai`, `global-anthropic` (`api.minimax.io`) | `MINIMAX_API_KEY` | `MiniMax-M2.7` |
| `groq` | Groq | `api` (`https://api.groq.com/openai/v1`) | `GROQ_API_KEY` | `llama-3.1-8b-instant` |
| `mistral` | Mistral | `api` (`https://api.mistral.ai/v1`) | `MISTRAL_API_KEY` | `mistral-small-latest` |
| `xiaomi-mimo` | XiaoMi MIMO | `cn-openai`, `cn-anthropic` (`token-plan-cn.xiaomimimo.com`) | `XIAOMI_MIMO_API_KEY` | `MiMo-V2.5-Pro` |
| `aliyun` | Aliyun Bailian Coding Plan | `coding-openai`, `coding-anthropic` (`coding.dashscope.aliyuncs.com`) | `DASHSCOPE_API_KEY` | `qwen3-coder-plus` |
| `ark` | Volcengine Ark Coding Plan | `coding-openai`, `coding-anthropic` (`ark.cn-beijing.volces.com/api/coding`) | `ARK_API_KEY` | `ark-code-latest` |
| `github-copilot` | GitHub Copilot | `github.com`, `enterprise` (copilot, OAuth) | GitHub device-flow login | `gpt-4o` |
| `ai-gateway` | AI Gateway | 18 gateways as endpoints: `302ai`, `aihubmix`, `chutes`, `fireworks`, `getgoapi`, `nebius`, `novita`, `nvidia`, `ollama`, `opencode`, `openrouter`, `perplexity`, `poe`, `requesty`, `siliconflow`, `siliconflow-cn`, `together`, `vercel` | the gateway's key, per endpoint | per endpoint |

Moonshot/Kimi endpoints validate tool JSON Schemas more strictly than OpenAI: for requests that target them (by base URL or model name) ggcode adds an explicit `additionalProperties` to free-form object nodes so tools like `define_tool` work; other endpoints get the original schemas.

## Configuration

### Interactive (recommended)

Just run `ggcode`: the onboarding wizard selects the provider and asks for the key (see [Getting Started](getting-started.md)). On a first launch with `ANTHROPIC_BASE_URL` plus `ANTHROPIC_AUTH_TOKEN` / `ANTHROPIC_API_KEY` pointing at a known relay, that vendor/endpoint is pre-selected without the wizard.

### Config file

```yaml
vendor: openai
endpoint: api              # named endpoint key under vendors.openai.endpoints - not a URL
model: gpt-4o
```

The API key lives in `~/.ggcode/keys.env` (`export OPENAI_API_KEY=sk-...`) and is referenced from `vendors.yaml` as `api_key: ${OPENAI_API_KEY}` - never stored in the YAML. See [Configuration](configuration.md#api-keys).

### Ad-hoc provider mode

Without any config file, flags (or the `GGCODE_LLM_*` env vars) select a one-off endpoint:

```bash
ggcode --llm-base-url http://localhost:11434/v1 --llm-model llama3 --llm-api-key x
```

`--llm-protocol` (`openai` | `anthropic` | `gemini`) defaults to one inferred from the URL; `--llm-context-window`, `--llm-max-tokens` override limits; `--llm-retry-always` retries every LLM error indefinitely. Both base URL and model are required.

## Multiple endpoints and switching

Define additional vendors or endpoints under `vendors` (every endpoint needs its own `protocol`):

```yaml
vendors:
  openai:
    display_name: OpenAI
    api_key: ${OPENAI_API_KEY}
    endpoints:
      api:
        base_url: https://api.openai.com/v1
        protocol: openai
        model_limits: {}
      coding:
        display_name: Codex
        base_url: https://code.openai.com/v1
        protocol: openai-responses
        default_model: gpt-5-codex
  deepseek:
    display_name: DeepSeek
    api_key: ${DEEPSEEK_API_KEY}
    endpoints:
      api:
        base_url: https://api.deepseek.com/v1
        protocol: openai
        default_model: deepseek-chat
```

Switch at runtime with `/model` (also `/provider`), the `/connect` page, or `/provider <vendor> [endpoint]` in `--plain`. The switch is saved to the config.

### Manage connections in the TUI: `/connect`

`/connect` (also `/providers`, `/endpoints`) opens the **Connections** page: one row per endpoint of every vendor with its protocol, key status and model count, and a detail pane for base URL, auth status, the env var the key comes from, the configured models and the context window / max tokens limits. `/provider` stays the switch command (and the IM remote switch); `/keys` is the keybindings panel.

| Key | Action |
|---|---|
| `Enter` | switch to the endpoint (same as picking it in `/model`) |
| `k` / `K` | edit the endpoint's API key / the vendor-level key |
| `b` | edit protocol and base URL |
| `l` | edit context window / max tokens |
| `m` | edit the model list (one model per line) |
| `r` | discover models: ask the endpoint for its real model list and append it (bypasses the discovery cache, so a rotated key is used at once) |
| `n` / `e` | new vendor (name, display name, first endpoint, protocol, base URL, key) / new endpoint under the selected vendor |
| `d` / `D` | delete the endpoint / the vendor (confirmation; the active selection is refused - switch with `/model` first) |

Type to filter; `Esc` closes; `Ctrl+S` saves a form, `Esc` cancels it. Keys are never shown: the page reports `key ready` / `vendor key` / `key missing` / `oauth` plus the env var name; the key input is masked and a blank keeps the current key, a typed key rotates it from the next request, `Clear key` removes it. Secrets land in `~/.ggcode/keys.env`, the YAML keeps a `${VAR}` reference.

**Context window / max tokens** (`l`): `0` means automatic - each model resolves its limits from the built-in capability table (synced from models.dev with `make sync-model-caps`); a non-zero value is an explicit cap for every model on the endpoint. An older `vendors.yaml` that still carries limits an earlier version baked in from the endpoint's default model is rewritten once on the first start, with a startup notice naming the endpoints; limits you set afterwards are kept (a sidecar `vendors.yaml.limits` marker records the rewritten file).

## Timeouts and retry behavior

Network errors (connection refused, DNS failures) and connection timeouts are retried with exponential backoff, up to 20 attempts by default. On the default path (no `request_timeout`) connection timeouts retry **in place without giving up**: the attempt cap and backoff budget are lifted and only Ctrl-C (or the end of the agent turn) stops the loop, with a system notice after every third consecutive timeout retry:

```
[Retry 4/20, waiting 5s...] [Timeout retry 3: provider still not responding - retrying in place until it recovers (Ctrl-C to stop)]
```

Endpoints behind a slow relay can instead set a per-call deadline so the fallback chain takes over quickly:

```yaml
vendors:
  acme:
    display_name: Acme relay
    endpoints:
      default:
        protocol: openai
        base_url: https://relay.example.com/v1
        request_timeout: 45s   # per-call deadline; 0/unset = none
        max_retries: 4         # attempt budget override; 0/unset = default (20)
```

With `request_timeout` set the deadline is a fail-fast contract: when it fires the call stops retrying and the fallback provider (if configured) takes over. The fallback chain (`fallback` / `fallbacks`) is described in [Configuration](configuration.md#provider-failover).

## DevEco Code (HUAWEI ID login)

`deveco` is DevEco Code's built-in model channel. It issues no API key: the channel is opened by a HUAWEI ID login.

1. Log in once with ggcode: `ggcode login deveco`. It opens the same HUAWEI ID page the DevEco Code CLI opens, takes the answer on a local callback (`127.0.0.1:10101`, else `34567`-`34570`) and keeps the session in `~/.ggcode/provider_auth.json`; the DevEco Code CLI does not have to be installed, but a login made with it (`deveco auth login`) is used when ggcode has none of its own. The TUI offers the same login where the missing one shows up: started with `deveco` as vendor and no login, ggcode runs the login before the TUI opens; in the model picker the DevEco Code models read `not logged in: enter to log in`, and `ctrl+x` on a logged-in entry drops ggcode's own login.
2. Point ggcode at the vendor:

```yaml
vendor: deveco
endpoint: cn
model: DeepSeek-V4.1-Flash-1017   # or GLM-5.3
```

ggcode mints the channel's 30-minute access token itself and renews it while a session runs. `ggcode login deveco --logout` drops ggcode's own login (the CLI's login is not ggcode's to remove).

| Model | Context | Max output |
|-------|---------|------------|
| `DeepSeek-V4.1-Flash-1017` (default) | 1,048,576 | 131,072 |
| `GLM-5.3` | 170,000 | 32,000 |

The channel has no `/models` route, so the model list is the one above. A static `api_key` set on the endpoint is sent as is. The channel is opened for the DevEco Code CLI and an account calling it from another client may be suspended, so every request carries the identity the CLI sends (its `User-Agent`, the `X-DevEco-*` session / request / project headers, no ggcode markers); `impersonate.custom_headers` overrides that when you need a different identity. The integration follows the CLI's login flow, its private login storage and its token endpoint - none of them is a documented contract.

## Custom vendors

Vendors not in the preset list (OpenRouter, Azure, a local LLM, ...) are added with `/connect` (`n`) or by hand; `ai-gateway` already fronts the common gateways:

```yaml
vendors:
  local:
    display_name: Ollama
    endpoints:
      default:
        protocol: openai
        base_url: http://localhost:11434/v1
        default_model: llama3
```

## Supported protocols

| Protocol | Description |
|----------|-------------|
| `openai` | OpenAI-compatible Chat Completions (most providers) |
| `openai-responses` | OpenAI Responses API (`/v1/responses`), required for Codex-family and o-series models; an `openai` endpoint whose `base_url` ends in `/responses` is routed here too |
| `anthropic` | Anthropic Claude native API |
| `gemini` | Google Gemini native API |
| `copilot` | GitHub Copilot (OAuth device flow, no API key) |

### OpenAI Responses API

Use `protocol: openai-responses` for Codex and o-series models. `reasoning_effort` and `tool_choice` are supported; tool calls use the API's native `function_call` / `function_call_output` items. ggcode runs the protocol statelessly (`store: false`): every request replays the full conversation, and reasoning models keep their chain-of-thought across tool calls because ggcode requests `include: ["reasoning.encrypted_content"]` and echoes the encrypted reasoning items back verbatim.

`text_verbosity` (`low` | `medium` | `high`) sets GPT-5 output length (answer length, not reasoning depth); it is omitted when unset and retried without when an endpoint rejects the parameter. `service_tier` (`auto` | `default` | `flex` | `priority` | `fast` | `scale`) trades cost against latency on `openai` / `openai-responses` endpoints with the same omit-and-retry behavior; Anthropic and Gemini ignore it. `responses_background: true` creates long-running responses with `background: true`, polls `GET /responses/{id}` until a terminal state and cancels server-side (`POST /responses/{id}/cancel`) when interrupted.

## Reasoning effort

`reasoning_effort` on the endpoint (`low` | `medium` | `high`) controls how much the model thinks before answering, on the `openai`, `anthropic` and `gemini` protocols. An unset effort resolves to `high`; `/effort auto` sends no reasoning parameters so the model uses its defaults. Nothing adjusts the effort behind your back - it changes only when you switch it (`/effort <level>` or the config key). A model that rejects the parameter costs one failed request per provider: the request is retried without it and the rejection is remembered until you switch the effort.

| Level | OpenAI | Anthropic (manual thinking) | Gemini |
|-------|--------|-----------------------------|--------|
| `low` | `reasoning_effort: low` | `budget_tokens` ~5K | `thinkingBudget` ~25% |
| `medium` | `reasoning_effort: medium` | `budget_tokens` ~16K | `thinkingBudget` ~50% |
| `high` | `reasoning_effort: high` | `budget_tokens` ~32K | `thinkingBudget` ~75% |

### Thinking mode (Anthropic)

Anthropic has two extended-thinking carriers. **Adaptive thinking** (`thinking: {type: "adaptive"}` + top-level `output_config.effort`) is used automatically on Claude 4.6+ and 5.x models - the only mode that interleaves thinking between tool calls there, with effort as its depth control. **Manual thinking** (`budget_tokens`) is used on the extended-thinking-only generation (Sonnet/Opus/Haiku 4.5 and earlier), with the `interleaved-thinking-2025-05-14` beta header when tools are present. `thinking_mode` overrides the detection per endpoint: `auto` (default) | `manual` | `adaptive`; unknown models always fall back to the manual carrier.

```yaml
vendors:
  anthropic:
    display_name: Anthropic
    endpoints:
      api:
        protocol: anthropic
        base_url: https://api.anthropic.com
        default_model: claude-sonnet-4
        reasoning_effort: high
        thinking_mode: adaptive    # auto (default) | manual | adaptive
        context_editing: all       # tool_results | thinking | all (empty = off)
```

Use `adaptive` when the endpoint fronts a Claude 4.6+/5.x model under a renamed model id, or `manual` to force `budget_tokens` on newer models.

### Context editing (Anthropic)

`context_editing` enables server-side context management (beta `context-management-2026-06-27`): once Claude has processed a tool result or thinking block, the API clears those blocks on later turns, so long sessions stay inside the context window without client-side compaction. `tool_results` (`clear_tool_uses_20250919`: older tool results cleared past the trigger threshold, the most recent 3 kept), `thinking` (`clear_thinking_20251015`: earlier thinking blocks cleared), `all` (both). Cleared block counts and token savings surface as a system message; local session files keep the full history.

## Tool choice

`tool_choice` on `openai`, `anthropic` and `gemini` endpoints: `auto` (default, the model decides), `required` (force at least one tool call), `none` (no tool calls). Gemini downgrades `required` to `auto` when built-in `server_tools` are configured.

## Confidence (logprobs)

`logprobs: true` on `openai` and `gemini` endpoints requests token logprobs and reports the turn's mean logprob as a confidence signal (always in the verbose debug log; a mean below -2.5 raises a low-confidence notice in the UI). Logprobs are not a calibrated probability - treat the signal as advisory.

## Strict tool use

`strict_tools: true` on `openai` and `anthropic` endpoints sends the allowlisted tools with `strict: true`, so the provider compiles each tool's JSON Schema into a generation grammar and `required` fields are always present with the right types. `strict_tools_allow` defaults to `read_file`, `edit_file`, `write_file`, `run_command`; tools with optional top-level fields are skipped automatically and `additionalProperties: false` is injected. Keep the allowlist short (Anthropic compiles at most 20 strict tools per request) and enable it only on first-party endpoints - some OpenAI-compatible APIs reject `strict: true` with HTTP 400.

## Server-side tools

`server_tools` declares provider-executed tools; they run inside the provider's API, so they need no approval flow:

| Protocol | `type` values |
|----------|---------------|
| `anthropic` | `web_search_20250305`, `web_fetch_20250910`, `tool_search_tool_regex`, `tool_search_tool_bm25` (MCP schemas ride with `defer_loading` and are expanded server-side; replaces the client-side `tool_search` while active) |
| `gemini` | `google_search` (alias `web_search`), `url_context` - grounding and source URLs come back as `[grounding]` blocks |
| `openai-responses` | `web_search` (aliases `web_search_2025_08_26`, `web_search_preview`), `code_interpreter` (optional `memory_limit`, `file_ids`), `file_search` (`vector_store_ids`); `apply_patch` is declared in-API but executed client-side through the hidden `apply_patch` executor under the normal sandbox |

Unknown `server_tools` types are ignored. Built-in tools are sent as separate tool entries from the function declarations (a Gemini API requirement).

```yaml
vendors:
  google:
    endpoints:
      api:
        protocol: gemini
        base_url: https://generativelanguage.googleapis.com
        server_tools: [{type: google_search}, {type: url_context}]
  openai:
    endpoints:
      api:
        protocol: openai-responses
        base_url: https://api.openai.com/v1
        server_tools: [{type: web_search}]
```

## Test connectivity

```bash
ggcode llm-probe               # every endpoint: streaming + non-streaming calls, auth, token usage
ggcode llm-probe --list-models # model discovery only
```
