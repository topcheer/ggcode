# Environment Variables

ggcode reads configuration from `GGCODE_*` environment variables. Unless noted otherwise, "set" means any non-empty value. Several boolean switches accept explicit `0`/`false` to force-disable while empty means "use the default".

## Core behavior

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_NO_COAUTHOR` | Do not inject the `Co-Authored-By: ggcode <noreply@ggcode.dev>` trailer into git commit messages. Covers all three injection paths: the `git_commit` tool, `run_command`'s shell-path rewrite, and the system-prompt directive. | Any non-empty value disables injection (same convention as `GGCODE_SKIP_AUTOCONFIG`). |
| `GGCODE_SKIP_AUTOCONFIG` | Skip automatic provider auto-configuration (and the plaintext API key warning flow). | Any non-empty value. |
| `GGCODE_INSECURE` | Skip TLS certificate verification (self-signed gateways). | `1` / `true` / `yes` to enable. Use only against trusted endpoints. |
| `GGCODE_ASCII_LOGO` | Render the ASCII logo on startup (TTY detection override). | Any non-empty value shows the logo. |
| `GGCODE_TMUX_SETUP_LAYOUT` | tmux startup layout for the built-in terminal. Set automatically by the TUI when spawning subprocesses. | Layout name. |
| `GGCODE_NO_UPDATE_CHECK` | Skip the open TUI's one-shot release check after start (air-gapped machines). `/update` still checks on demand. | `1` / any non-empty value but `0` / `false`. |
| `GGCODE_ALLOW_PROJECT_MCP` | One-shot approval for workspace-local `.mcp.json` MCP servers (project MCP gate). | `1` to approve for the invocation. |
| `GGCODE_WRAPPER_KIND` | Declares the wrapper context (e.g. npm/brew) for the update flow. | Wrapper identifier. |
| `GGCODE_TRIAL_FORK` | Internal: opt into the experimental trial fork path (daemon/pipe). | Any non-empty value. |

## Provider & model

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_FILES_API` | Force the Anthropic Files API on/off for gateways that do not advertise `/v1/files` forwarding. | `1` force-enable, `0` disable everywhere; empty = auto-detect. |
| `GGCODE_STREAM_IDLE_TIMEOUT` | Idle timeout for streaming LLM responses. | Duration string (e.g. `120s`). |
| `GGCODE_LLM_TAPE` | Record/replay all LLM traffic for deterministic offline runs. | `record:<path>` or `replay:<path>`. The TUI, pipe, daemon and desktop close their record handles on teardown; under `ggcode acp` they live for the process lifetime (released at exit, see [ACP](acp.md)). |
| `GGCODE_LLM_FAULT` | Fault injection composed with `GGCODE_LLM_TAPE=replay` for resilience testing. | Injection spec (see `internal/provider/fault_inject.go`). |
| `GGCODE_TOOL_TAPE` | Record/replay tool-call results (deterministic replay harness). | `record:<path>` or `replay:<path>`. |
| `GGCODE_GITHUB_COPILOT_CLIENT_ID` | Override the GitHub Copilot device-flow client ID. | Client ID string. |
| `GGCODE_OAUTH_CLIENT_SECRET` | A2A OAuth2 client secret fallback. | Secret string. |
| `GGCODE_ZAI_API_KEY` | Z.ai API key for e2e helpers (fallback when `ZAI_API_KEY` is unset). | API key. |

## Tool runtime

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_TOOL_DEDUP` | Kill switch for the crash-window replay guard (for 30 minutes after a crash recovery, a side-effecting call that already ran before the previous run crashed is refused, with a notice, instead of running twice). The 60 s cross-turn dedup ledger was removed in v1.3.311. | `0` disables the guard entirely. |
| `GGCODE_TOOL_SEARCH` | Dynamic tool search: with 20 or more MCP tools, their schemas are hidden behind the `tool_search` meta-tool instead of being sent with every request. | `off` disables; default on. `on` is accepted but redundant, and neither value bypasses the 20-tool gate. |
| `GGCODE_MCP_REQUEST_TIMEOUT_SECS` | Per-request deadline for every JSON-RPC call to an MCP server (tool calls, capability listings, `initialize`). Raise it for servers whose tools legitimately run longer than the default. | Positive integer seconds; default 120. Unset, `0`, negative or malformed values keep the default. |
| `GGCODE_JOB_MEM_LIMIT` | Ceiling on the heap in use above which new background shell jobs are refused ("process memory pressure"). Unset, the ceiling is 1.5x the runtime's soft memory limit - `GOMEMLIMIT`, else the per-roster limit the TUI sets (768 MiB + 256 MiB per hosted agent) - re-read on every start so it follows the roster. The sample is the in-use heap, not the bytes obtained from the OS (those stay at their peak on macOS). A refusal with no job running says so: the heap is the agents' own, only a higher ceiling or fewer agents changes it. | Bytes (uint); `0` or malformed = unset. |
| `GGCODE_CODE_INDEX_MAX_TERMS` | Cap on code index terms (see [Code Search & Index](code-index.md)). | Integer; default 1500000, negative = unlimited. |
| `GGCODE_BROWSER_PROFILE_GC` | Toggle GC of leaked browser profiles. | `0` disables. |
| `GGCODE_BROWSER_PROFILE_TTL_DAYS` | Age threshold before a stale browser profile is collected. | Days (integer). |
| `GGCODE_BROWSER_IDLE_SECS` | How long an unused browser instance (profile + Chrome process) survives after its last `browser` call before it is shut down; `0` disables idle shutdown. | Seconds (integer); default 180. |
| `GGCODE_SCREEN_SCK` | macOS only: how the desktop tools capture. Unset: in-process ScreenCaptureKit when the ggcode executable sits on the boot disk, and through a recyclable helper process (a copy of the binary on the boot disk, frames over stdin/stdout) when it sits on an external or second disk - the ReplayKit proxy SCK leaves behind leaks native memory on every reconnect after a replayd restart, so it must never live in a long-lived process on another disk (see [desktop_control platform notes](desktop-control-tool.md#platform-notes)). | `1`, `true`, `on` or `force` turns the in-process path on regardless of the executable's location (grant the app Removable Volumes access first); `0`, `false` or `off` turns ScreenCaptureKit off everywhere, in-process and the helper, leaving the `screencapture` CLI (case-insensitive, surrounding spaces ignored); unset picks by executable location, following a symlinked install to the real file. Evaluated once per process. |
| `GGCODE_MEM_DEFAULTS` | The TUI applies two Go GC defaults for its long-lived process: a soft heap limit of 768 MiB (`GOMEMLIMIT`) and a growth target of 50 % (`GOGC`) instead of Go's 100 %. Rationale: the 2026-12-26 seat survey measured ~100 MB of live heap but 1-2 GB of retained heap per seat - at GOGC 100 every churn spike doubles the heap, and on a memory-pressured macOS the compressor takes the freed pages before any reclaim can hand them back. An explicit `GOMEMLIMIT` / `GOGC` in the environment wins over the corresponding default. | `0` keeps Go's defaults (no soft limit, GOGC 100); unset applies them. Evaluated once at startup. |
| `GGCODE_MEMRECLAIM_INTERVAL` | Cadence of the slow freed-heap-to-OS pass (`debug.FreeOSMemory` when idle spans exceed `GGCODE_MEMRECLAIM_THRESHOLD`). A faster idle pass runs every minute once the TUI is up: it reclaims above 64 MB only while no agent turn is running and at most every 2 minutes. | Seconds (integer); default 1800; `0` disables the whole loop. |
| `GGCODE_MEMRECLAIM_THRESHOLD` | Idle (freed, not yet returned) span bytes that trigger a reclaim on the slow pass. | Bytes (integer); default 536870912; a value of 67108864 (64 MiB) or less, or unparsable, falls back to the default. |
| `GGCODE_MEM_SAMPLE` | Appends one JSONL memory record (MemStats summary, top heap allocation sites, native malloc and footprint) to `~/.ggcode/memstats-<pid>.jsonl` on every slow (`GGCODE_MEMRECLAIM_INTERVAL`) tick; the once-a-minute idle pass does not sample. Diagnostic; off by default. For a live reading from outside at any interval instead, see `ggcode observe` ([Observability](observability.md)). | `1` enables; unset off. |
| `GGCODE_SHARE_RELAY_URL` | Relay the `/share` command (and `start_share`) issues the mobile share on, instead of the public `wss://gateway.ggcode.dev`. For end-to-end runs against a local relay (`ggcode-relay/run-local.sh`); see [Testing the app itself](mobile.md#testing-the-app-itself). | `ws://127.0.0.1:<port>` for a local relay. |

### Browser profiles

The `browser` tool has no `profile` argument. The Chrome profile a call runs in is **fixed to
the ggcode session** the call belongs to: `~/.ggcode/browser-profiles/sess-<sessionID>` (cookies,
logins and settings persist for that session and are reused when it is resumed). Sub-agents spawned
from the session share it. One exception, as an explicit opt-in: `shared_profile=true` runs the call
in the single shared profile `~/.ggcode/browser-profiles/system` (for a site you already logged into
there). Without a confirmed session (pipe mode before the first message) the call uses an ephemeral
temporary profile and leaves nothing on disk.

Each Chrome profile directory is roughly 100-200 MB, so before this rule the model invented a new
one per task ("og-check", "og-check-2", "tcshots", ...) and the directory grew by 1.4 GB in two
days. Now every session owns exactly one, and `GC removed stale profile dir` (visible with
`GGCODE_DEBUG=1`) deletes a session's directory once it is older than `GGCODE_BROWSER_PROFILE_TTL_DAYS`
(default 7) and no Chrome process holds it; the shared `system` profile is never collected.

## Debugging & observability

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_DEBUG` | Enable debug logging. | `1` / `true` / `all` = all categories; comma list (`agent,provider`) = only those categories. |
| `GGCODE_DEBUG_<CATEGORY>` | Enable a single category (e.g. `GGCODE_DEBUG_AGENT=1`). Category suffixes are defined in `internal/debug`. | `1`; `2` / `verbose` / `trace` for higher verbosity (where supported). |
| `GGCODE_PPROF` | Serve `net/http/pprof` on a port. | Port number (e.g. `GGCODE_PPROF=6060 ggcode`); a port number in the marker file `~/.ggcode/pprof-port` enables it for the next relaunch without changing the environment. For a running TUI, `/mem dump` writes a heap profile and goroutine dump without a port. |
| `GGCODE_AUDIT_LEDGER` | Write a verifiable audit ledger of agent runs. | Path to `audit.jsonl`. |
| `GGCODE_TRAINING_EXPORT` | Export trajectories (secret-pattern redacted) for training/analysis. | `1` to enable the sampling outlet. |

## IM & network adapters

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_IM_MATRIX_HOMESERVER` / `GGCODE_IM_MATRIX_ACCESS_TOKEN` | Matrix adapter fallbacks when config omits them. | Homeserver URL / access token. |
| `GGCODE_IM_QQ_BOT_APPSECRET` | QQ bot app secret fallback. | Secret string. |
| `GGCODE_WHISPER_CPP_MODEL` | Local whisper.cpp model path for speech-to-text. | Path to a model file (must exist). |
| `GGCODE_TURN_USERNAME` / `GGCODE_TURN_CREDENTIAL` | WebRTC TURN relay credentials (mobile share tunnels). | Username / password. |
| `GGCODE_RELAY_DB_PATH` | Override the ggcode-relay SQLite database location. | File path. |

## Desktop & A2A

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_WAILSKIT_DISABLE_A2A` | Disable A2A in wailskit desktop (also keeps wailskit tests hermetic). | `1` to disable. |

## Installer & updates

| Variable | Purpose | Value semantics |
|----------|---------|-----------------|
| `GGCODE_INSTALL_BASE_URL` | Override the download base for the installer. | URL. |
| `GGCODE_INSTALL_GOOS` / `GGCODE_INSTALL_GOARCH` | Force the target platform of the installed binary. | GOOS / GOARCH pair. |

## Tests & e2e (opt-in only, safe to ignore in production)

| Variable | Purpose |
|----------|---------|
| `GGCODE_E2E` | `1` enables IM e2e suites (QQ/TG/daemon bridge; also `-tags=integration`). |
| `GGCODE_E2E_API_KEY` / `GGCODE_E2E_BASE_URL` / `GGCODE_E2E_MODEL` | Provider settings for builtin-tools e2e. |
| `GGCODE_E2E_QQ_ADAPTER` / `GGCODE_E2E_QQ_CHANNEL` / `GGCODE_E2E_QQ_CHAT_TYPE` | QQ e2e send target. |
| `GGCODE_E2E_TG_CHAT_ID` | Telegram e2e target chat. |
| `GGCODE_RUN_REAL_COPILOT_ACP_E2E` | `1` runs the real Copilot ACP e2e. |
| `GGCODE_LIVE_SESSION_AUDIT` / `GGCODE_AUDIT_DAYS` / `GGCODE_SESSION_DIR` | Live session audit harness over real session files. |
| `GGCODE_REAL_STORE` | `1` permits perf tests to touch the real session store (read-only + index). |
| `GGCODE_SKIP_NET` | Skips tests needing network access. |
| `GGCODE_TEST_ALLOW_REAL_HOME` | `1` lets a test bypass the real-home write guard (isolate first when possible). |
| `GGCODE_PLUGIN` | Internal plugin test injection. |

## Hook runtime contract (injected, not user-set)

The hook runner injects these into hook processes automatically. They are read by hook scripts, not set by users:

`GGCODE_HOOK_EVENT`, `GGCODE_HOOK_PAYLOAD`, `GGCODE_RAW_INPUT`, `GGCODE_RAW_INPUT_TRUNCATED`, `GGCODE_SESSION_END_REASON`, `GGCODE_SESSION_SOURCE`, `GGCODE_TOOL_NAME`, `GGCODE_TOOL_RESULT`, `GGCODE_TOOL_ERROR`, `GGCODE_TOOL_SUCCESS`, `GGCODE_TOOL_DURATION`.

See the [hooks guide](hooks.md) for the payload schema.
