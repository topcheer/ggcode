# Providers & Endpoints

Configure which LLM provider ggcode connects to: the active `vendor` / `endpoint` / `model` keys, the `vendors` map in `~/.ggcode/vendors.yaml` and the keys in `~/.ggcode/keys.env`. Key reference: [Configuration](configuration.md#vendors-and-endpoints).

## Built-in vendor presets

`internal/config` ships these vendors (`ggcode config` prints the full table with models). `endpoint:` selects an endpoint id; `default` is not a special name.

| Vendor | Endpoints (protocol, base URL) | Key env var | Default model |
|--------|---------------------------------|-------------|---------------|
| `zai` (default) | `cn-coding-openai`, `cn-coding-anthropic`, `global-coding-openai`, `global-coding-anthropic` (coding plans, `open.bigmodel.cn` / `api.z.ai`), `cn-api-openai`, `global-api-openai` (standard API) | `ZAI_API_KEY` | `glm-5-turbo` (coding), `glm-4.5-air` (api) |
| `opencode` | `zen-anthropic`, `zen-openai` (`https://opencode.ai/zen/v1`) | `OPENCODE_API_KEY` or `ggcode login opencode` | `claude-haiku-4-5`, `mimo-v2.5-free` |
| `deveco` | `cn` (openai, `https://cn.devecostudio.huawei.com/sse/codeGenie/maas/v2`, OAuth) | HUAWEI ID login | `DeepSeek-V4.1-Flash-1017` |
| `anthropic` | `api` (`https://api.anthropic.com`), `oauth` | `ANTHROPIC_API_KEY` | `claude-3-5-sonnet-latest`, `claude-sonnet-4-20250514` |
| `openai` | `api` (`https://api.openai.com/v1`) | `OPENAI_API_KEY` | `gpt-4o-mini` |
| `google` | `api` (`https://generativelanguage.googleapis.com`, gemini) | `GEMINI_API_KEY` | `gemini-1.5-flash` |
| `deepseek` | `api` (`https://api.deepseek.com/v1`) | `DEEPSEEK_API_KEY` | `deepseek-chat` |
| `moonshot` | `api` (`https://api.moonshot.cn/v1`) | `MOONSHOT_API_KEY` | `moonshot-v1-8k` |
| `kimi` | `coding-openai` (`https://api.kimi.com/coding/v1`), `coding-anthropic` (`.../coding/`) | `KIMI_API_KEY` | `kimi-for-coding` |
| `minimax` | `token-plan-openai`, `token-plan-anthropic` (`api.minimaxi.com`), `global-openai`, `global-anthropic` (`api.minimax.io`) | `MINIMAX_API_KEY` | `MiniMax-M2.7` |
| `groq` | `api` (`https://api.groq.com/openai/v1`) | `GROQ_API_KEY` | `llama-3.1-8b-instant` |
| `mistral` | `api` (`https://api.mistral.ai/v1`) | `MISTRAL_API_KEY` | `mistral-small-latest` |
| `xiaomi-mimo` | `cn-openai`, `cn-anthropic` (`token-plan-cn.xiaomimimo.com`) | `XIAOMI_MIMO_API_KEY` | `MiMo-V2.5-Pro` |
| `aliyun` | `coding-openai`, `coding-anthropic` (`coding.dashscope.aliyuncs.com`) | `DASHSCOPE_API_KEY` | `qwen3-coder-plus` |
| `ark` | `coding-openai`, `coding-anthropic` (`ark.cn-beijing.volces.com/api/coding`) | `ARK_API_KEY` | `ark-code-latest` |
| `github-copilot` | `github.com`, `enterprise` (copilot, OAuth) | GitHub device-flow login | `gpt-4o` |
| `ai-gateway` | 18 gateways as endpoints: `302ai`, `aihubmix`, `chutes`, `fireworks`, `getgoapi`, `nebius`, `novita`, `nvidia`, `ollama`, `opencode`, `openrouter`, `perplexity`, `poe`, `requesty`, `siliconflow`, `siliconflow-cn`, `together`, `vercel` | the gateway's key | per endpoint |

Moonshot/Kimi endpoints validate tool JSON Schemas more strictly than OpenAI: for requests that target them (by base URL or model name) ggcode adds an explicit `additionalProperties` to free-form object nodes; other endpoints get the original schemas.

## Configuration

Running `ggcode` opens the onboarding wizard ([Getting Started](getting-started.md)). With `ANTHROPIC_BASE_URL` plus `ANTHROPIC_AUTH_TOKEN` / `ANTHROPIC_API_KEY` pointing at a known relay, the first launch pre-selects that vendor/endpoint.

```yaml
vendor: openai
endpoint: api              # endpoint id under vendors.openai.endpoints - not a URL
model: gpt-4o
```

The key lives in `~/.ggcode/keys.env` (`export OPENAI_API_KEY=sk-...`), referenced from `vendors.yaml` as `api_key: ${OPENAI_API_KEY}` ([Configuration](configuration.md#api-keys)).

### Ad-hoc provider mode

Without a config file, flags (or the `GGCODE_LLM_*` env vars) select a one-off endpoint; base URL and model are both required:

```bash
ggcode --llm-base-url http://localhost:11434/v1 --llm-model llama3 --llm-api-key x
```

`--llm-protocol` (`openai` | `anthropic` | `gemini`) defaults to one inferred from the URL; `--llm-context-window` / `--llm-max-tokens` override the limits; `--llm-retry-always` retries every LLM error indefinitely.

## Multiple endpoints and switching

Every endpoint declares its own `protocol`; additional vendors or endpoints go under `vendors` (by hand or with `/connect`):

```yaml
vendors:
  openai:
    endpoints:
      coding:
        display_name: Codex
        protocol: openai-responses
        base_url: https://code.openai.com/v1
        default_model: gpt-5-codex
```

Switch at runtime with `/model` (also `/provider`), the `/connect` page, or `/provider <vendor> [endpoint]` under `--plain`; the switch is saved to the config. `ai-gateway` already fronts the common gateways (OpenRouter, Together, Ollama, ...); other custom vendors use the same shape with `protocol: openai` and their `base_url`.

### Manage connections in the TUI: `/connect`

`/connect` (also `/providers`, `/endpoints`) opens the **Connections** page: one row per endpoint of every vendor with protocol, key status and model count, and a detail pane for base URL, auth status, the env var the key comes from, the models and the context window / max tokens limits. `/provider` stays the switch command (and the IM remote switch); `/keys` is the keybindings panel.

| Key | Action |
|---|---|
| `Enter` | switch to the endpoint (as in `/model`) |
| `k` / `K` | edit the endpoint's API key / the vendor-level key |
| `b` | edit protocol and base URL |
| `l` | edit context window / max tokens |
| `m` | edit the model list (one model per line) |
| `r` | discover models: ask the endpoint for its real model list and append it (bypasses the discovery cache, so a rotated key is used at once) |
| `n` / `e` | new vendor (name, display name, first endpoint, protocol, base URL, key) / new endpoint under the selected vendor |
| `d` / `D` | delete the endpoint / the vendor (confirmation; the active selection is refused - switch with `/model` first) |

Type to filter; `Esc` closes; `Ctrl+S` saves a form. Keys are never shown: the page reports `key ready` / `vendor key` / `key missing` / `oauth` plus the env var name; the key input is masked, a blank keeps the current key, a typed key rotates it from the next request, `Clear key` removes it. Secrets land in `~/.ggcode/keys.env`; the YAML keeps a `${VAR}` reference.

Context window / max tokens (`l`): `0` = automatic, each model resolves its limits from the built-in capability table (synced from models.dev with `make sync-model-caps`); a non-zero value is an explicit cap for every model on the endpoint. An older `vendors.yaml` still carrying limits baked in from the endpoint's default model is rewritten once on the first start with a startup notice; limits set afterwards are kept (sidecar `vendors.yaml.limits` marker).

## Timeouts and retry behavior

Network errors and connection timeouts are retried with exponential backoff, up to 20 attempts by default. Without `request_timeout`, connection timeouts retry **in place without giving up** (attempt cap and backoff budget lifted; only Ctrl-C or the end of the agent turn stops the loop), with a system notice after every third consecutive timeout retry:

```
[Retry 4/20, waiting 5s...] [Timeout retry 3: provider still not responding - retrying in place until it recovers (Ctrl-C to stop)]
```

A slow relay can set a per-call deadline so the fallback chain takes over quickly:

```yaml
vendors:
  acme:
    endpoints:
      default: {protocol: openai, base_url: "https://relay.example.com/v1", request_timeout: 45s, max_retries: 4}
      # request_timeout: per-call deadline, 0/unset = none; max_retries: attempt budget, 0/unset = 20
```

With `request_timeout` set the deadline is fail-fast: when it fires the call stops retrying and the fallback provider takes over (`fallback` / `fallbacks`: [Configuration](configuration.md#provider-failover)).

## DevEco Code (HUAWEI ID login)

`deveco` is DevEco Code's built-in model channel: no API key, opened by a HUAWEI ID login.

1. `ggcode login deveco` opens the same HUAWEI ID page as the DevEco Code CLI, takes the answer on a local callback (`127.0.0.1:10101`, else `34567`-`34570`) and stores the session in `~/.ggcode/provider_auth.json`. The CLI need not be installed; a login made with it (`deveco auth login`) is used when ggcode has none. Started with `deveco` as vendor and no login, ggcode runs the login before the TUI opens; in the model picker the DevEco models read `not logged in: enter to log in`, and `ctrl+x` on a logged-in entry drops ggcode's login.
2. Select the vendor:

```yaml
vendor: deveco
endpoint: cn
model: DeepSeek-V4.1-Flash-1017   # or GLM-5.3
```

| Model | Context | Max output |
|-------|---------|------------|
| `DeepSeek-V4.1-Flash-1017` (default) | 1,048,576 | 131,072 |
| `GLM-5.3` | 170,000 | 32,000 |

The channel has no `/models` route (the list above is fixed). ggcode mints the 30-minute access token itself and renews it while a session runs; `ggcode login deveco --logout` drops ggcode's login (the CLI's is not ggcode's to remove). A static `api_key` on the endpoint is sent as is. The channel is opened for the CLI and an account calling it from another client may be suspended, so requests carry the CLI's identity (`User-Agent`, `X-DevEco-*` session / request / project headers, no ggcode markers); `impersonate.custom_headers` overrides it. The login flow, the CLI's private login storage and its token endpoint are not a documented contract.

## Supported protocols

| Protocol | Description |
|----------|-------------|
| `openai` | OpenAI-compatible Chat Completions (most providers); a `base_url` ending in `/responses` is routed to the Responses API |
| `openai-responses` | OpenAI Responses API (`/v1/responses`), required for Codex-family and o-series models |
| `anthropic` | Anthropic Claude native API |
| `gemini` | Google Gemini native API |
| `copilot` | GitHub Copilot (OAuth device flow, no API key) |

### OpenAI Responses API

`reasoning_effort` and `tool_choice` are supported; tool calls use the native `function_call` / `function_call_output` items. ggcode runs statelessly (`store: false`): every request replays the conversation and reasoning models keep their chain-of-thought because ggcode requests `include: ["reasoning.encrypted_content"]` and echoes the encrypted reasoning items back. `text_verbosity` (`low` | `medium` | `high`) sets GPT-5 output length (not reasoning depth); `service_tier` (`auto` | `default` | `flex` | `priority` | `fast` | `scale`) trades cost against latency - both are omitted when unset and retried without when an endpoint rejects them (Anthropic and Gemini ignore `service_tier`). `responses_background: true` creates long-running responses with `background: true`, polls `GET /responses/{id}` until terminal and cancels server-side (`POST /responses/{id}/cancel`) when interrupted.

## Reasoning effort

`reasoning_effort` (`low` | `medium` | `high`) on `openai`, `anthropic` and `gemini` endpoints. Unset resolves to `high`; `/effort auto` sends no reasoning parameters. The effort changes only when you switch it (`/effort <level>` or the key). A model that rejects the parameter costs one failed request per provider: the request is retried without it and the rejection remembered until you switch.

| Level | OpenAI | Anthropic (manual thinking) | Gemini |
|-------|--------|-----------------------------|--------|
| `low` | `reasoning_effort: low` | `budget_tokens` ~5K | `thinkingBudget` ~25% |
| `medium` | `reasoning_effort: medium` | `budget_tokens` ~16K | `thinkingBudget` ~50% |
| `high` | `reasoning_effort: high` | `budget_tokens` ~32K | `thinkingBudget` ~75% |

### Thinking mode (Anthropic)

**Adaptive thinking** (`thinking: {type: "adaptive"}` + `output_config.effort`) is used automatically on Claude 4.6+ / 5.x - the only mode that interleaves thinking between tool calls there, with effort as depth control. **Manual thinking** (`budget_tokens`) serves the extended-thinking-only generation (Sonnet/Opus/Haiku 4.5 and earlier), with the `interleaved-thinking-2025-05-14` beta header when tools are present. `thinking_mode` overrides the detection: `auto` (default) | `manual` | `adaptive`; unknown models use the manual carrier.

```yaml
vendors:
  anthropic:
    endpoints:
      api: {protocol: anthropic, base_url: "https://api.anthropic.com", default_model: claude-sonnet-4,
            reasoning_effort: high, thinking_mode: adaptive, context_editing: all}
      # thinking_mode: auto (default) | manual | adaptive; context_editing: tool_results | thinking | all (empty = off)
```

Use `adaptive` when the endpoint fronts a Claude 4.6+/5.x model under a renamed id, `manual` to force `budget_tokens` on newer models.

### Context editing (Anthropic)

`context_editing` enables server-side context management (beta `context-management-2026-06-27`): blocks Claude has processed are cleared by the API on later turns, so long sessions stay inside the window without client-side compaction. `tool_results` (`clear_tool_uses_20250919`: older tool results cleared past the trigger, the most recent 3 kept), `thinking` (`clear_thinking_20251015`: earlier thinking cleared), `all`. Cleared counts and token savings surface as a system message; local session files keep the full history.

## Tool choice

`tool_choice` on `openai`, `anthropic`, `gemini`: `auto` (default), `required` (at least one tool call), `none`. Gemini downgrades `required` to `auto` when built-in `server_tools` are configured.

## Confidence (logprobs)

`logprobs: true` (`openai`, `gemini`) requests token logprobs and reports the turn's mean logprob (verbose debug log; a mean below -2.5 raises a low-confidence notice). Not a calibrated probability - advisory only.

## Strict tool use

`strict_tools: true` (`openai`, `anthropic`) sends the allowlisted tools with `strict: true`, so the provider compiles each schema into a grammar and `required` fields are always present with the right types. `strict_tools_allow` defaults to `read_file`, `edit_file`, `write_file`, `run_command`; tools with optional top-level fields are skipped and `additionalProperties: false` is injected. Keep the allowlist short (Anthropic compiles at most 20 strict tools per request) and use first-party endpoints only - some OpenAI-compatible APIs reject `strict: true` with HTTP 400.

## Server-side tools

`server_tools` declares provider-executed tools (no approval flow):

| Protocol | `type` values |
|----------|---------------|
| `anthropic` | `web_search_20250305`, `web_fetch_20250910`, `tool_search_tool_regex`, `tool_search_tool_bm25` (MCP schemas ride with `defer_loading`, expanded server-side; replaces the client-side `tool_search` while active) |
| `gemini` | `google_search` (alias `web_search`), `url_context` - grounding and source URLs come back as `[grounding]` blocks |
| `openai-responses` | `web_search` (aliases `web_search_2025_08_26`, `web_search_preview`), `code_interpreter` (`memory_limit`, `file_ids`), `file_search` (`vector_store_ids`); `apply_patch` is declared in-API but executed client-side under the normal sandbox |

Unknown types are ignored; built-in tools are sent as separate entries from the function declarations (a Gemini requirement).

```yaml
vendors:
  google:
    endpoints: {api: {protocol: gemini, base_url: "https://generativelanguage.googleapis.com", server_tools: [{type: google_search}, {type: url_context}]}}
  openai:
    endpoints: {api: {protocol: openai-responses, base_url: "https://api.openai.com/v1", server_tools: [{type: web_search}]}}
```

## Test connectivity

```bash
ggcode llm-probe [--list-models] [--vendor <v>] [--endpoint <e>] [--model <m>] [-v]
```
