# ggcode


## Quick Reference

| Item | Value |
|------|-------|
| Module | `github.com/topcheer/ggcode` |
| Go version | 1.26.10 (see `go.mod`) |
| Build tag | **`-tags goolm`** required for ALL `go build` / `go test` |
| Current release | v1.3.306 |
| Platform | Linux / macOS / Windows (amd64 + arm64) |

## Validation Commands

```bash
# CI-equivalent check (what pre-commit hook runs)
make verify-ci

# Quick build
go build -tags goolm -o /tmp/ggcode ./cmd/ggcode

# Run tests (use memory limits on shared/CI machines)
GOMEMLIMIT=2GiB GOGC=50 go test -tags goolm -p 1 -parallel 1 -timeout 600s ./...

# Lint
go vet -tags goolm ./...

# Cross-platform build check
CGO_ENABLED=0 go build -tags goolm ./...
```

**Git hooks bash-3.2 contract** (#5767): scripts in `.githooks/` run with
`#!/usr/bin/env bash`, which is stock bash 3.2 on macOS hosts without a
Homebrew bash on PATH. They must not use bash>=4-only constructs (`mapfile`,
`readarray`, `declare -A`, `${var,,}`, `&>>`, `coproc`) - use a portable
`while IFS= read -r` loop instead. `internal/agent/zz_issue5767_test.go`
pins this contract.

**Deadcode/unreachable caveat** (#5204): the maintenance-sweep analyzer
is the external `golang.org/x/tools/cmd/deadcode` CLI; it resolves
interface dispatch (struct in an interface field, `Register(x Interface)`,
interface-typed params) correctly. The real FP source is **module scope**:
symbols whose production callers live only in `desktop/ggcode-desktop-wails`
(a separate Go module) - e.g. `NewSubAgentManager` and every tool it
registers, `LLMCallTool` included - are invisible to a root-rooted
`deadcode ./...` sweep and report as unreachable. Run the sweep from BOTH
roots (`./...` at the repo root and `./...` inside
`desktop/ggcode-desktop-wails`) before acting on any verdict. Note that
test-only symbols are still TRUE findings: `NewMemoryBindingStore` and
`NewTokenProviderFromPreset` had zero non-test callers (removed in the
2026-12 dead-code sweep) - before deleting anything, grep the symbol AND its
constructor/registration sites outside `*_test.go`.

**Sweep hygiene** (2026-12 sweep): when a production symbol goes, its tests
go with it - do not keep `*ForTest` seams in prod for them. A test that
only needs the *behaviour* is adapted to the live API instead (e.g. memory
stores -> `NewJSONFileBindingStore(t.TempDir())`, `NewConfigPolicy` ->
`NewConfigPolicyWithMode(..., DefaultMode)`). Two false-positive classes
bited the mechanical test pruning there: selector-based pruning deleted
stub methods whose *name* matched a removed symbol (`Save`, `Execute`,
`len`) even though the receiver was a test type, and a bare-ident check
that ignores predeclared identifiers treats builtin `len` as a removed
method. Match on `RecvType.method` and exempt predeclared names.

**Key rule**: Always use `-tags goolm`. Without it, CGO-only packages (e.g. `go-olm`) will fail to compile.

## Major Directories

| Path | Purpose |
|------|---------|
| `cmd/ggcode/` | Main CLI entrypoint, root command, resume picker |
| `cmd/ggcode-installer/` | Go-based binary installer |
| `internal/agent/` | Agent loop, tool execution, autopilot strategist, compaction |
| `internal/tui/` | Bubble Tea terminal UI, panels, slash commands, i18n |
| `internal/provider/` | LLM provider adapters (OpenAI, Anthropic, Gemini), retry, error formatting |
| `internal/config/` | Config schema, vendor/endpoint resolution, built-in vendor defaults, i18n display names |
| `internal/session/` | JSONL session store, debounce, index, checkpoints |
| `internal/context/` | Context manager, token counting, compaction |
| `internal/tool/` | Built-in tools (file edit, search, run_command, browser, etc.) |
| `internal/im/` | IM adapters (QQ, Telegram, Discord, Slack, Feishu, WeChat, etc.) |
| `internal/permission/` | Permission modes, dangerous command detection |
| `internal/a2a/` | Agent-to-agent protocol, mDNS discovery |
| `internal/mcp/` | MCP server/client integration |
| `internal/debug/` | Debug logging system (category-based ring buffer) |
| `internal/safego/` | Panic recovery for goroutines |
| `internal/util/` | Shell detection, path helpers, common utilities |
| `mobile/flutter/` | Flutter mobile app (iOS + Android) |
| `desktop/ggcode-desktop-wails/` | Desktop app (Wails: Go backend + web frontend) |
| `desktop/ggcode-desktop/` | Legacy desktop builds (no active go.mod) |
| `docs/` | Documentation, architecture notes, release process |

## Architecture

### Provider System
- Config uses `vendor` / `endpoint` / `model` schema (not old `provider/providers`)
- Built-in vendors: ZAI, Anthropic, OpenAI, Google, Kimi, Aliyun, Ark, MiniMax, MiMo, GitHub Copilot, etc.
- `ResolveEndpointSelection()` resolves active config to `ResolvedEndpoint` with display names
- Built-in vendor/endpoint display names are i18n-aware (`vendor_display_i18n.go`)
- Coding plan providers return 429 for both transient limits AND quota exhaustion — `isQuotaExhaustedError()` distinguishes them

### TUI Layout
- When any panel is open, conversation is hidden; panel fills full height
- `renderContextBox` forces full height; `renderContextBoxAuto` for compact elements (status bar)
- Composer/input position stays fixed regardless of panel content height

### Error Handling
- `FriendlyError()` — detailed error classification for retry decisions
- `UserFacingErrorLang()` — user-facing messages with i18n (zh-CN/en)
- Both detect quota exhaustion patterns from all coding plan providers
- Non-streaming `Chat()` paths in all 3 providers have `debug.Log` on errors

## Release Process

**Full playbook**: `docs/release-process.md`

Quick checklist:
1. Create `docs/releases/vX.Y.Z.md`
2. Run `cd mobile/flutter && bash scripts/version_sync.sh X.Y.Z` (bumps 4 files)
3. `make verify-ci`
4. `git commit -m "release: vX.Y.Z"` → push main
5. `git tag vX.Y.Z` → push tag
6. Monitor CI, Release, Mobile Release, CodeQL — all must pass

**Do NOT** push tag before mobile version sync. TestFlight/Google Play reject duplicate build numbers.

## Runtime Modes

| Mode | Behavior |
|------|----------|
| `supervised` | Default; asks confirmation for tool calls |
| `plan` | Read-only exploration only (tool-internal; entered via plan-mode tools, not directly switchable) |
| `bypass` | Almost everything allowed; enables autopilot cruise surface |

`auto` and `autopilot` are accepted as **legacy aliases**: `auto` normalizes to `supervised`, `autopilot` to `bypass` (see `internal/permission/mode.go`).

Mid-run user interruptions are typed (InterruptBench arXiv:2604.00892):
**addition** (default, legacy preamble) / **revision** (explicit redirection marker -> goal-supersession preamble) / **retraction-stop** (whole-message stop phrase like `stop`, `算了` -> abort the run without another LLM call; the withdrawal notice stays in context for the next resume). Classification is deterministic (`internal/agent/interrupt_typing.go`).

## Coding Conventions

- **Build tag**: All `go build`/`go test` must use `-tags goolm`
- **Debug logging**: Use `debug.Log(category, format, args...)` — never `log.Printf` for diagnostics
- **Goroutine safety**: Use `safego.Recover("name")` or `safego.Go("name", fn)` for all goroutines
- **Circular imports**: `debug` imports `util`; `util` cannot import `debug` — use injectable callback (`SetDebugLogFn`)
- **Panel rendering**: All full-screen panels use `renderContextBox`; compact elements use `renderContextBoxAuto`
- **Error handling**: Don't swallow errors silently — add `debug.Log` on error paths
- **i18n**: TUI uses `tr(lang, key)` system; register catalogs via `registerCatalog(en, zh)` in `init()`
- **Windows shell**: PowerShell is primary (`-NoProfile -ExecutionPolicy Bypass`); Git Bash is fallback. Detection cached with `sync.Once`. Dangerous PowerShell patterns in `dangerous.go`.
- **Sub-agent model**: `spawn_agent` accepts optional `model` param; inherits parent runtime model if omitted. Sub-agents and swarm teammates always use current runtime provider, not startup-time snapshot.
- **Inline tool call detection**: `hasInlineToolCall` scans first 4KB of model response to detect non-native tool calls (nudge limited to 2 attempts).
- **Pre-commit hook**: Runs `gofmt`, `go vet`, `go build` on staged files

## Testing

```bash
# CI-safe (unit + Tier 1 integration)
go test -tags "goolm,integration" ./cmd/... ./internal/...

# Full suite (needs API key + external services)
go test -tags 'goolm,integration,integration_local,integration_service' ./...
```

Test memory limits: `GOMEMLIMIT=2GiB GOGC=50` on shared/CI machines.
Use `-p 1 -parallel 1` to avoid OOM on large packages.
