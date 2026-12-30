# ggcode — agent instructions

Cross-CLI agent instructions for this repo; `GGCODE.md` is only a pointer stub to this file. `AGENTS.md` is also the project-memory file ggcode loads (`internal/memory/project.go`).

## Shared machine rules — tart VM and iOS simulators (owner, 2026-12-23)

Read this before starting a VM or a simulator; it overrides older notes in any memory.

- **Mac VM: one for everyone.** All instances share the tart VM `deskora-tests`, one user at a time. Before starting it, `tart list` must show it `stopped` and no `tart run` process that is not yours may exist. Start it only with `GGAiDeskora/scripts/vm/run.sh --no-graphics`, work only through `tart exec`, never open a window on the owner's screen, and leave it as found: close what you opened, `sync`, `tart stop deskora-tests`. Never clone it; `deskora-peer` belongs to Deskora. Owner's words: `~/.ggops/deskora/tf-b030c47/scripts/vm/README.md`.
- **iOS simulator: one of your own.** Create your own (`xcrun simctl create …`), boot it when needed, shut it down when done (delete one-offs). Several instances may each have one booted. Never boot, shut down or delete another instance's simulator; ask its owner on LAN chat.

## Project snapshot

| Item | Value |
|------|-------|
| What it is | Terminal AI coding agent (TUI + daemon + WebUI + IM + A2A/LAN multi-agent) with bring-your-own LLM provider |
| Module | `github.com/topcheer/ggcode` |
| Go | `go 1.26.10` from `go.mod` — never hand-bump; gates use the *pinned* toolchain |
| Build tag | **`goolm`** on every `go build` / `go test` / `go vet` (without it mautrix `crypto/libolm` fails: `olm/olm.h` not found) |
| Release | tag-driven (`vX.Y.Z`); playbook in `docs/release-process.md` |
| Sibling modules | `desktop/ggcode-desktop-wails` (`.../desktop/wails`) and `ggcode-relay`, each with its own `go.mod`; `desktop/wailskit` stays in the main module. CI's `test` job also builds/vets/tests the relay module; the Wails module only runs under `VERIFY_CI_FULL=1` and in the release workflow |
| Current release | `v1.3.311` (update this row on every release — `docs/release-process.md` §2 requires it) |

## Validation

Run these before claiming work is done:

```bash
make verify-ci                          # THE gate: scripts/dev/verify-ci.sh (gofmt + build + vet + goroutine check + tests)
make test                               # full suite, memory-throttled
make lint                               # go vet -tags goolm ./...
go test -tags goolm ./internal/permission/...                            # single package
go test -tags goolm ./internal/permission/... -run TestParsePermissionMode -v   # single test
CGO_ENABLED=0 go build -tags goolm -o /dev/null ./cmd/ggcode             # build smoke (CI shape)
GOOS=windows GOARCH=amd64 go build -tags goolm ./...                     # CI also builds darwin/arm64
```

`make verify-ci` runs, in order: `scripts/dev/gofmt-pinned.sh -l ./cmd ./internal` → `go mod download` → build → `go vet` (native and `GOOS=windows`) → `go run ./scripts/dev/goroutine_check.go ./internal ./cmd ./desktop` → `go test` per `./cmd` and each `./internal/<pkg>` chunk. `VERIFY_CI_FULL=1` adds cross-compile (linux/amd64, windows/amd64), the desktop module (gofmt/vet/test), desktop frontend Vitest and `python3 scripts/eval/validate_tasks.py`.

Traps:

- **Pin gofmt**: never bare `gofmt -w` (the machine's default toolchain can be newer than `go.mod`'s); use `./scripts/dev/gofmt-pinned.sh -w <files>`. The pre-commit hook (`.githooks/pre-commit`, `make install-git-hooks`) runs pinned gofmt on staged files, `go vet -tags goolm ./...` and a build; `GGCODE_SKIP_CI_HOOK=1` bypasses it — don't ship that.
- `verify-ci` serializes through a lock in `$TMPDIR` and reuses a green verdict for an identical tree for 30 min; `VERIFY_CI_NO_SHORTCUT=1` forces a real run.
- Memory: `GOMEMLIMIT=2GiB GOGC=50 -p 1 -parallel 1` is required on shared machines (the heavy packages OOM-kill otherwise). CI passes `-p 1 -timeout 300s`; `make test` adds `-parallel 1` and uses `600s`.
- CI test selection (`.github/workflows/ci.yml`) is path-aware on PRs via `internal/citestselect`; go.mod/go.sum/selector changes or ambiguity fail open to the full suite. Label a PR `full-test` to force it.
- `internal/tui2` (go-opentui) is the only TUI; `--plain` is the line-oriented frontend.
- The `webui-dist-freshness` CI job fails when `web/**` changed but `internal/webui/dist` was not rebuilt: run `make build-all` (not just `make build`) and commit `internal/webui/dist`.
- Hook scripts (`.githooks/pre-commit`) must stay **bash 3.2** compatible: no `mapfile`/`readarray`/`declare -A`/`${v,,}`/`&>>`/`coproc`; use `while IFS= read -r`. Pinned by `internal/agent/zz_issue5767_test.go`.
- Deletions: `deadcode ./...` from the repo root cannot see callers in `desktop/ggcode-desktop-wails` (separate module), so sweep from both roots first; when a production symbol goes, its tests go with it (no `*ForTest` seams kept in prod code).
- Integration tests are build-tag gated: `integration` (Tier 1, CI-safe), `integration_local` and `integration_service` (need network/keys). No CI job passes those tags; run `go test -tags goolm,integration ./cmd/... ./internal/...` yourself.

## Architecture

Full package map: `docs/ARCHITECTURE.md`.

```
cmd/ggcode/            CLI: root.go (TUI path), pipe.go (non-interactive), daemon*.go, serve.go, plain*.go, acp.go, status.go; cmd/ggcode-installer/ downloads release binaries
internal/agent/        agent loop, tool dispatch, autopilot strategist, compaction   (largest logic surface)
internal/agentruntime/ runtime assembly + subsystem wiring shared by TUI/daemon/desktop (SetupReflection)
internal/tool/         built-in tools: registry + core set (builtin.go), shell sandbox, file guard, risk ledger
internal/tui2/         opentui shell: panels, onboarding, approvals, i18n
internal/provider/     protocol adapters (openai / anthropic / gemini), Copilot, retry, friendly errors
internal/config/       vendor/endpoint/model schema, vendor defaults, context-window table, .ggcode/a2a.yaml override
internal/context/      context manager, token counting, compaction (import as ctxpkg); internal/session = JSONL store, index, checkpoint, locks
internal/memory/       project memory (GGCODE.md/AGENTS.md/CLAUDE.md/COPILOT.md) + auto-memory (project.go); internal/commands = skills & slash commands, loader precedence
internal/a2a/          A2A server/client + mDNS discovery; internal/a2aintrospect = peer snapshots; internal/lanchat = LAN chat
internal/peers/        peer agents (Room): fleet roster, Room log, Board, file claims
internal/swarm/        teams, teammates, shared task board, review gate; internal/subagent = one-shot sub-agents
internal/im/           IM adapters (QQ, WeChat/WeCom, Telegram, Discord, Slack, Feishu, DingTalk, Matrix, WhatsApp, ...)
internal/webui/        HTTP + WebSocket server, go:embed of dist/; web/ = React 19 + Vite + Tailwind source
internal/tunnel/       mobile/remote tunnel; ggcode-relay/ = relay server (own go.mod); mobile/flutter/ = Flutter app
internal/acp/          ACP agent for editors; internal/acpclient = client half; internal/mcp/ + internal/plugin/ = MCP + gRPC tools
internal/permission/   permission modes, dangerous-command detection, sandbox policy; internal/debug + internal/safego = logging, goroutine recovery
desktop/ggcode-desktop-wails/  Wails desktop app (own go.mod); desktop/wailskit = shared desktop host
```

Key flow: `cmd/ggcode/root.go` and `cmd/ggcode/pipe.go` mirror each other (load config → resolve endpoint → permission policy → register built-ins → attach MCP/plugin tools → load memory → register skills → `agent.NewAgent`); a change to a step usually must land in both. Core tools register in `internal/tool/builtin.go`; subsystem tools next to their wiring in `internal/agentruntime/subsystems.go`, `interactive_core.go` and the `cmd/ggcode` entry points.

## Coding conventions

- **Debug logging**: `debug.Log(category, format, args...)`; never `log.Printf`/`fmt.Println` for diagnostics.
- **Goroutines**: every `go` statement uses `safego.Go(name, fn)` / `safego.Recover(name)`, or has an entry in `scripts/dev/goroutine-allowlist.txt` explained by a comment; `verify-ci` fails otherwise.
- **Errors**: no silent swallowing — `debug.Log` on the error path. User-facing text goes through `FriendlyError` / `UserFacingErrorLang`.
- **Circular imports**: `debug` may import `util`; `util` must not import `debug` — use `SetDebugLogFn`.
- **Memory and skills are file-driven**: project memory loads via `internal/memory/project.go` from `~/.ggcode` plus walked parent/nested dirs; never hard-code prompt content. Skills/slash commands are markdown with loader precedence, lowest to highest: project `.agent-plugins/` → `~/.agents/skills` → `~/.ggcode/{skills,commands}` → project `.agents/skills` → project `.ggcode/{skills,commands}`.
- **Config schema**: `vendor` / `endpoint` / `model` / `vendors` (`provider`/`providers` are rejected); resolve once through `config.ResolveEndpointSelection`.
- **Permission modes**: canonical `supervised` and `bypass`; `auto`→supervised, `autopilot`→bypass are legacy aliases (`internal/permission/mode.go`); `plan` is tool-internal only.
- **i18n**: tui2 text goes through `s.trUI(text)` with `internal/tui2/i18n_<lang>.go` (zh, zh-TW, ja, ko, es, fr, de, ru, pt, vi; every new key needs all ten — `TestCatalogKeyParity`); the plain frontend uses `plainTr(lang, key)` with `plainCatalogs` in `cmd/ggcode/plain_i18n.go`; languages are normalized in `internal/uilang`.
- **TUI layout**: the composer position stays fixed regardless of panel height.
- **WebUI**: `web/` is React + TS built by pnpm (`packageManager: pnpm@9.15.9`); Go only serves `internal/webui/dist` via `go:embed` — never hand-edit `dist`. Dev loop: `make webui-dev` proxies `/api` to `GGCODE_WEBUI_TARGET` (default `127.0.0.1:8090`), the port of a live instance from `~/.ggcode/run/<session>.json`.
- **Tests**: table-driven, `t.Run`-free, `{name, want}` structs with `got != want` messages (`internal/permission/mode_test.go`). New behavior gets a test next to the package plus an end-to-end check on the user-visible path.
- **Comments**: explain *why* and cite the issue number when a rule exists because of a regression; issue numbers in comments are load-bearing.

## Releases

One release note per release: PRs put their release-note text in the PR body (`docs/releases/README.md`); the maintainer folds it into `docs/releases/vX.Y.Z.md` and updates the pointer in `docs/releases/README.md`. Before tagging: `make sync-model-caps` (regenerates the model capability tables from models.dev; follow with pinned gofmt) and the mobile build-number bump (`cd mobile/flutter && bash scripts/version_sync.sh X.Y.Z` — TestFlight/Play reject duplicates). Tag `vX.Y.Z`; `.github/workflows/release-mas.yml` publishes. Keep the `Current release` row above in sync.

## Shared-workspace safety

This tree is often shared by concurrent agents: no `git stash` / `git checkout` / `git reset --hard` here, stage explicit paths (`git add <file>`, never `git add -A`), check for a teammate mid-commit before pushing, and use a worktree under `.ggcode/worktrees/` for risky or long-running edits.
