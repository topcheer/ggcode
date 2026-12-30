# Environment Variables

Configuration keys live in [Configuration](configuration.md); this page lists only environment variables. Unless noted otherwise, "set" means any non-empty value. Several boolean switches accept explicit `0` / `false` to force-disable while empty means "use the default". `${VAR}` references in the YAML files are expanded from the environment and from `~/.ggcode/keys.env`.

## Core behavior

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_NO_COAUTHOR` | Do not inject the `Co-Authored-By: ggcode <noreply@ggcode.dev>` trailer into git commit messages (the `git_commit` tool, `run_command`'s shell-path rewrite and the system-prompt directive). | Any non-empty value disables injection. |
| `GGCODE_SKIP_AUTOCONFIG` | Skip every automatic configuration decision: provider auto-configuration, the first-launch Anthropic bootstrap, the plaintext-key migration/warning flow. | Any non-empty value. |
| `GGCODE_INSECURE` | Skip TLS certificate verification (self-signed gateways). | `1` / `true` / `yes` / `on`. Trusted endpoints only. |
| `GGCODE_ALLOW_PROJECT_MCP` | Per-invocation approval of workspace `.mcp.json` and Agent Plugin MCP servers (the project gate). | `1`. |
| `GGCODE_WRAPPER_KIND` | Declares the wrapper context (npm, brew, ...) to the update flow. | Wrapper identifier. |
| `GGCODE_TRIAL_FORK` | Internal: opt into the experimental trial fork path (daemon/pipe). | Any non-empty value. |
| `GGCODE_PLAIN_APPROVE` | `--plain`: approval requests are accepted by default. | `deny` rejects instead. |

## Provider & model

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_LLM_BASE_URL`, `GGCODE_LLM_MODEL` | Ad-hoc provider mode without a config file; both are required. | URL / model name (`--llm-base-url`, `--llm-model`). |
| `GGCODE_LLM_API_KEY`, `GGCODE_LLM_PROTOCOL`, `GGCODE_LLM_CONTEXT_WINDOW`, `GGCODE_LLM_MAX_TOKENS` | Optional ad-hoc settings; the protocol defaults to one inferred from the URL. | Key / `openai`\\|`anthropic`\\|`gemini` / integers. |
| `GGCODE_LLM_RETRY_ALWAYS` | Retry every LLM error indefinitely (auth, 404, quota, overflow); only Ctrl-C stops. | `true` / `1`. |
| `GGCODE_RATE_LIMIT_RETRY_MAX` | Max attempts for rate-limited LLM calls. | Integer; unset or `0` = unlimited. |
| `GGCODE_RATE_LIMIT_RETRY_INTERVAL` | Cap of the exponential backoff between rate-limit retries. | Duration or seconds; default `5m`. |
| `GGCODE_FILES_API` | Force the Anthropic Files API for gateways that do not advertise `/v1/files` forwarding. | `1` force-enable, `0` disable everywhere; empty = auto-detect. |
| `GGCODE_STREAM_IDLE_TIMEOUT` | Idle timeout for streaming LLM responses. | Duration string (e.g. `120s`). |
| `GGCODE_GITHUB_COPILOT_CLIENT_ID` | Override the GitHub Copilot device-flow client ID. | Client ID string. |
| `GGCODE_MODEL_LIMITS_RELAY_URL`, `GGCODE_RELAY_URL` | Override the relay endpoints the model-limits catalog is refreshed from. | URL. |
| `ANTHROPIC_BASE_URL`, `ANTHROPIC_AUTH_TOKEN` / `ANTHROPIC_API_KEY`, `ANTHROPIC_MODEL` | First launch only: when the base URL is a known relay (e.g. bigmodel) and a credential is set, ggcode pre-selects the matching vendor/endpoint/model instead of opening the wizard. Also read from `~/.claude/settings.json` `env`. | URLs / tokens / model name. |
| `<VENDOR>_API_KEY` | Vendor keys (`OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `ZAI_API_KEY`, ...): exported in the shell or stored in `~/.ggcode/keys.env`, referenced from `vendors.yaml` as `${...}`. | API key. |
| `GGCODE_ZAI_API_KEY` | Fallback for the e2e helpers when `ZAI_API_KEY` is unset. | API key. |
| `GGCODE_LLM_TAPE` | LLM response cassette for deterministic offline runs. | `record:<path>` or `replay:<path>` (JSONL). Handles close on teardown; under `ggcode acp` at process exit ([ACP](acp.md)). |
| `GGCODE_LLM_FAULT` | LLM fault injection for resilience tests, composed with `GGCODE_LLM_TAPE=replay:<path>`. | Comma-separated `<kind>@<call>` (1-based call index); kinds `crash`, `omit-tool`, `omit-content`, `value-args`, `value-text`. Invalid directives are skipped. |
| `GGCODE_TOOL_TAPE` | Tool-call cassette (deterministic replay harness). Replay misses fail closed. | `record:<path>` or `replay:<path>` (one JSON document). |

## Tool runtime

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_TOOL_DEDUP` | Crash-window replay guard: for 30 minutes after a crash recovery, a side-effecting call that already ran before the crash is refused instead of running twice. | `0` disables the guard. |
| `GGCODE_TOOL_SEARCH` | Dynamic tool search: with 20 or more MCP tools their schemas are hidden behind the `tool_search` meta-tool. | `off` disables; default on. The 20-tool gate applies either way. |
| `GGCODE_MCP_REQUEST_TIMEOUT_SECS` | Per-request deadline for every JSON-RPC call to an MCP server. | Positive integer seconds; default 120. |
| `GGCODE_JOB_MEM_LIMIT` | Heap ceiling above which new background shell jobs are refused. | Bytes; unset = 1.5x the runtime's soft memory limit; `0` = unset. |
| `GGCODE_MAX_RUNNING_JOBS` | Max concurrent background shell jobs. | Integer; default 8. |
| `GGCODE_CODE_INDEX_MAX_TERMS` | Cap on code index terms ([Code Search & Index](code-index.md)). | Integer; default 1500000, negative = unlimited. |
| `GGCODE_BROWSER_IDLE_SECS` | How long an unused browser instance survives after its last `browser` call. | Seconds; default 180, `0` disables idle shutdown. |
| `GGCODE_BROWSER_PROFILE_GC` | GC of leaked browser profiles. | `0` disables. |
| `GGCODE_BROWSER_PROFILE_TTL_DAYS` | Age at which an unused per-session browser profile is deleted (the shared `system` profile is never collected). | Days; default 7. |
| `GGCODE_SCREEN_SCK` | macOS: how the desktop tools capture - in-process ScreenCaptureKit, the helper process (the default when the executable is not on the boot disk), or the `screencapture` CLI. | `1`/`true`/`on`/`force` = in-process everywhere; `0`/`false`/`off` = ScreenCaptureKit off; unset = pick by executable location. See [desktop_control platform notes](desktop-control-tool.md#platform-notes). |
| `GGCODE_EDITOR` | Editor opened by the `open_editor` tool (checked before `GID_EDITOR`, then auto-detected IDEs). | Editor name or command. |
| `GGCODE_SKILL_LOCK_STRICT` | `skill lock` mode: the loader refuses project-source skills that are not pinned in `skills-lock.json`. | `1`. See [Skill Supply Chain](skill-supply-chain.md). |
| `GGCODE_MOBILE_NO_INSTALL` | Do not auto-install `idb` for the `mobile_device` tool on iOS. | `1`. |

### Browser profiles

The `browser` tool has no `profile` argument: a call runs in the profile of its ggcode session (`~/.ggcode/browser-profiles/sess-<sessionID>`), shared by that session's sub-agents. `shared_profile=true` opts a call into the single shared profile `~/.ggcode/browser-profiles/system`; pipe mode before the first message uses an ephemeral profile. Each profile is 100-200 MB, so stale session profiles are collected by the rules above.

## Memory & observability

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_MEM_DEFAULTS` | The TUI applies `GOMEMLIMIT=768MiB` and `GOGC=50` defaults for its long-lived process; explicit values in the environment win. | `0` keeps Go's defaults. Evaluated once at startup. |
| `GGCODE_MEMRECLAIM_INTERVAL` | Cadence of the slow freed-heap-to-OS pass (`debug.FreeOSMemory` when idle spans exceed the threshold). A faster idle pass runs every minute once the TUI is up. | Seconds; default 1800; `0` disables the loop. |
| `GGCODE_MEMRECLAIM_THRESHOLD` | Idle-span bytes that trigger the slow reclaim. | Bytes; default 536870912; 64 MiB or less, or unparsable, falls back to the default. |
| `GGCODE_MEM_SAMPLE` | Append one JSONL memory record (MemStats, top heap sites, native malloc, footprint) per slow reclaim tick to `~/.ggcode/memstats-<pid>.jsonl`. | `1` / `true`, or the marker file `~/.ggcode/mem-sample`. Off by default. |
| `GGCODE_MEM_SAMPLE_TOP` | Top allocation sites kept per sampling record. | Integer; default 10. |
| `GGCODE_MEM_SAMPLE_ALLOC` | Include the native allocator sample in each record. | `0` disables. |
| `GGCODE_MEM_SAMPLE_JSONL_DIR` | Directory for the sampling records. | Default `~/.ggcode`. |
| `~/.ggcode/ctx-sample` (marker file) | Prompt-cache drift sampling: each completed model turn appends one record to `~/.ggcode/ctxstats-<pid>.jsonl` (system-head fingerprint, cache usage, drift classification). | Create the file to enable; delete it to stop. |
| `GGCODE_CHAT_MAX_ITEMS` | Max rendered items kept in the TUI scrollback before the oldest are trimmed to 75%. Transcripts stay on disk. | Integer; default 250. |
| `GGCODE_SESSIONIDX_TOTAL_BUDGET` | Cap on the decoded sibling-session-index heap per instance. | Bytes; default 268435456 (256 MB); `0` disables (only for the shared index host). |
| `GGCODE_SESSIONIDX_BUDGET` | Same cap for the dedicated index daemon. | Bytes. |
| `GGCODE_DEBUG` | Enable debug logging (files under `~/.ggcode/debug/`). | `1` / `true` / `yes` / `on` / `all` = all categories; comma list (`agent,provider`) = only those. |
| `GGCODE_DEBUG_<CATEGORY>` | Enable a single category (suffixes are the categories of `internal/debug`). | `1`; `2` / `verbose` / `trace` for higher verbosity. |
| `GGCODE_PPROF` | Serve `net/http/pprof` on a port. | Port number, or a port in the marker file `~/.ggcode/pprof-port` for the next relaunch. `/mem dump` profiles a running TUI without a port. |
| `GGCODE_AUDIT_LEDGER` | Write a tamper-evident audit ledger of agent runs (read back by `ggcode audit`). | Path to `audit.jsonl`. |
| `GGCODE_TRAINING_EXPORT` | Export trajectories (secrets redacted) for training/analysis. | `1`. |
| `GGCODE_TUI_THEME` | TUI theme, overriding `ui.theme`. | `dark` / `light` / `high-contrast`. |

## IM, network and sharing

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_IM_MATRIX_HOMESERVER` / `GGCODE_IM_MATRIX_ACCESS_TOKEN` | Matrix adapter fallbacks when the adapter config omits them. | Homeserver URL / access token. |
| `GGCODE_IM_QQ_BOT_APPSECRET` | QQ bot app secret fallback. | Secret. |
| `GGCODE_WHISPER_CPP_MODEL` | Local whisper.cpp model path for speech-to-text. | Path to an existing `ggml-*.bin` file. |
| `GGCODE_TURN_USERNAME` / `GGCODE_TURN_CREDENTIAL` | WebRTC TURN relay credentials for mobile share tunnels. | Username / password. |
| `GGCODE_TURN_SERVER` / `GGCODE_STUN_SERVER` | WebRTC TURN / STUN server overrides. | URLs. |
| `GGCODE_SHARE_RELAY_URL` | Relay the `/share` command issues the mobile share on, instead of the public `wss://gateway.ggcode.dev` (local relay runs, see [Testing the app itself](mobile.md#testing-the-app-itself)). | `ws://127.0.0.1:<port>`. |
| `GGCODE_PC_RELAY_BASE_URL` | Default PrivateClaw relay for every adapter without `extra.relay_base_url`. | URL. |
| `GGCODE_RELAY_DB_PATH` | ggcode-relay SQLite database location. | File path. |
| `GGCODE_FLEET_LANCHAT` | Peer agents (a Room with more than `home`) may use the outbound `lanchat` tool; otherwise their lanchat actions are refused. | `1` / `true` / `yes`. |
| `GGCODE_WAILSKIT_DISABLE_A2A` | wailskit desktop hosts: disable A2A (also keeps wailskit tests hermetic). | `1`. |

## Installer & updates

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_INSTALL_BASE_URL` | Go installer (`cmd/ggcode-installer`): download base. | URL. |
| `GGCODE_INSTALL_GOOS` / `GGCODE_INSTALL_GOARCH` | Go installer: force the target platform. | GOOS / GOARCH. |
| `GGCODE_UPDATE_BASE_URLS` | Self-update: release sources to check, instead of the defaults. | Comma-separated base URLs. |
| `GGCODE_INSTALL_DIR`, `GGCODE_VERSION`, `GGCODE_INSTALL_DRY_RUN`, `GGCODE_DOWNLOAD_BASE`, `GGCODE_MANIFEST_URL`, `GGCODE_CHECKSUMS_URL`, `GGCODE_ARCHIVE_URL` | Options of the shell (`install.sh`) and PowerShell (`install.ps1`) installers - see the header of the script. | |

## Tests & e2e (opt-in only, safe to ignore in production)

| Variable | Purpose |
|----------|---------|
| `GGCODE_E2E` | `1` enables IM e2e suites (also `-tags=integration`). |
| `GGCODE_E2E_API_KEY` / `GGCODE_E2E_BASE_URL` / `GGCODE_E2E_MODEL` | Provider settings for builtin-tools e2e. |
| `GGCODE_E2E_QQ_ADAPTER` / `GGCODE_E2E_QQ_CHANNEL` / `GGCODE_E2E_QQ_CHAT_TYPE` | QQ e2e send target. |
| `GGCODE_E2E_TG_CHAT_ID` | Telegram e2e target chat. |
| `GGCODE_LIVE_SESSION_AUDIT` / `GGCODE_AUDIT_DAYS` / `GGCODE_SESSION_DIR` | Live session audit harness over real session files. |
| `GGCODE_REAL_STORE` | `1` permits perf tests to touch the real session store (read-only + index). |
| `GGCODE_SKIP_NET` | Skips tests needing network access. |
| `GGCODE_TEST_ALLOW_REAL_HOME` | `1` lets a test bypass the real-home write guard. |
| `GGCODE_PLUGIN` | Internal plugin test injection (go-plugin magic cookie). |

## Hook runtime contract (injected, not user-set)

The hook runner injects these into hook processes; hook scripts read them, users do not set them:

`GGCODE_HOOK_EVENT`, `GGCODE_HOOK_PAYLOAD`, `GGCODE_RAW_INPUT`, `GGCODE_RAW_INPUT_TRUNCATED`, `GGCODE_TOOL_NAME`, `GGCODE_TOOL_RESULT`, `GGCODE_TOOL_ERROR`, `GGCODE_TOOL_SUCCESS`, `GGCODE_TOOL_DURATION`, `GGCODE_SESSION_SOURCE`, `GGCODE_SESSION_END_REASON`.

See the [hooks guide](hooks.md) for the payload schema and the inherited-environment rules (`hooks.pass_env`).
