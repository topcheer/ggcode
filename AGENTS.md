# ggcode — agent instructions

## Shared machine rules — tart VM and iOS simulators (owner, 2026-12-23)

**Read this before you start a VM or a simulator. It overrides older notes in this file or in any memory.**

- **Mac VM: one for everyone.** All ggcode instances on this Mac share the single tart VM `deskora-tests`, one user at a time. Before starting it: `tart list` must show it `stopped` and there must be no `tart run` process that is not yours (wait for whoever uses it). Start it only with `GGAiDeskora/scripts/vm/run.sh --no-graphics`, work only through `tart exec`, never open a window on the owner's screen, and leave it as you found it: close what you opened, `sync`, then `tart stop deskora-tests`. Never clone it; `deskora-peer` is Deskora's own second machine — leave it. The owner's full words: `~/.ggops/deskora/tf-b030c47/scripts/vm/README.md`.
- **iOS simulator: one of your own.** Every instance may create its own simulator (`xcrun simctl create …`), boot it when needed and shut it down when done (delete it if it was a one-off). More than one instance may have its own simulator booted at the same time. Never boot, shut down or delete another instance's simulator — if one is in your way, ask its owner on LAN chat; only the owner decides.
- 共享 tart 虚拟机全机只有一台（`deskora-tests`，一次一人，用完照原样停掉）；iOS 模拟器每个实例可以自建一台，随用随开、用完即关，别人的模拟器不要动。

Cross-CLI agent instructions for this repo. `GGCODE.md` is only a pointer stub to this file; keep the two consistent.

## Project snapshot

| Item | Value |
|------|-------|
| What it is | Terminal AI coding agent (TUI + daemon + WebUI + IM + A2A/LAN multi-agent) with bring-your-own LLM provider |
| Module | `github.com/topcheer/ggcode` |
| Go | `go 1.26.10` from `go.mod` — never hand-bump; gates use the *pinned* toolchain |
| Build tag | **`goolm`** on every `go build` / `go test` / `go vet` (without it mautrix `crypto/libolm` fails: `olm/olm.h` not found) |
| Release | tag-driven (`vX.Y.Z`); playbook in `docs/release-process.md` |
| Sibling modules | `desktop/ggcode-desktop-wails` (`.../desktop/wails`), `ggcode-relay` — separate `go.mod`. `desktop/wailskit` stays in the main module (CI tests it); CI's `test` job also builds/vets/tests the relay module, the Wails module only runs under `VERIFY_CI_FULL=1` and in the release workflow |
| Current release | `v1.3.311` (update this row on every release — `docs/release-process.md` §2 requires it) |

## Validation

Run these before claiming work is done. All commands below were executed against this tree.

```bash
make verify-ci                          # THE gate: scripts/dev/verify-ci.sh (gofmt + build + vet + goroutine check + tests)
make test                               # full suite, memory-throttled
make lint                               # go vet -tags goolm ./...

# single package / single test while iterating
go test -tags goolm ./internal/permission/...
go test -tags goolm ./internal/permission/... -run TestParsePermissionMode -v

# build smoke (CI shape)
CGO_ENABLED=0 go build -tags goolm -o /dev/null ./cmd/ggcode
GOOS=windows GOARCH=amd64 go build -tags goolm ./...   # CI also builds darwin/arm64
```

What `make verify-ci` actually enforces, in order: gofmt cleanliness via `scripts/dev/gofmt-pinned.sh -l ./cmd ./internal`
→ `go mod download` → build → `go vet` (native and `GOOS=windows`) → `go run ./scripts/dev/goroutine_check.go ./internal ./cmd ./desktop`
→ `go test` per `./cmd` + each `./internal/<pkg>` chunk. `VERIFY_CI_FULL=1` adds cross-compile (linux/amd64 + windows/amd64),
the desktop module (gofmt/vet/test), desktop frontend Vitest, and `python3 scripts/eval/validate_tasks.py`.

Traps that cost real time here:

- **Pin gofmt**: never bare `gofmt -w`. The local default toolchain can be newer than `go.mod`'s and will
  re-format files CI considers clean. Use `./scripts/dev/gofmt-pinned.sh -w <files>` (pre-commit does this).
- `verify-ci` serializes via a lock in `$TMPDIR` and short-circuits on a recent green verdict for an identical
  tree (TTL 30 min). Set `VERIFY_CI_NO_SHORTCUT=1` to force a real run.
- Memory: `GOMEMLIMIT=2GiB GOGC=50 -p 1 -parallel 1` is a requirement on shared machines, not a preference —
  packages `tui`/`agent`/`a2a` OOM-kill otherwise. CI passes `-p 1 -timeout 300s`; `make test` adds `-parallel 1`
  and uses `600s`.
- CI test selection (`.github/workflows/ci.yml`) is path-aware on PRs via `internal/citestselect`; go.mod/go.sum/
  selector changes or ambiguity fail open to the full suite. Label a PR `full-test` to force it.
- The legacy Bubble Tea `internal/tui` package was deleted (v1.3.311, tui2-retirement Phase 3 D2); `internal/tui2`
  (go-opentui) is the only TUI and `--plain` the line-oriented frontend.
- The `webui-dist-freshness` CI job fails when `web/**` changed but `internal/webui/dist` was not rebuilt:
  run `make build-all` (not just `make build`) and commit `internal/webui/dist`.
- Pre-commit (`.githooks/pre-commit`, install with `make install-git-hooks`) runs pinned gofmt on staged files,
  `go vet -tags goolm ./...`, and a build. `GGCODE_SKIP_CI_HOOK=1` bypasses it; don't ship that.
- Hook scripts must stay **bash 3.2** compatible (stock macOS bash): no `mapfile`/`readarray`/`declare -A`/`${v,,}`/
  `&>>`/`coproc` — use `while IFS= read -r`. Pinned by `internal/agent/zz_issue5767_test.go` (#5767).
- **Deadcode sweeps** (#5204): `deadcode ./...` rooted at the repo root cannot see callers that live in
  `desktop/ggcode-desktop-wails` (a separate module), so symbols only it uses report as unreachable — run the sweep
  from both roots before deleting anything.
- When a production symbol goes, its tests go with it: no `*ForTest` seams kept in prod code just to keep a test
  alive — adapt the test to the live API instead.

Integration tests are build-tag gated: `integration` (Tier 1, written to be CI-safe), `integration_local` and
`integration_service` (need network/keys). No CI job passes those tags
(`ci.yml` runs `-tags goolm` only), so run them yourself:
`go test -tags goolm,integration ./cmd/... ./internal/...`.

## Architecture

```
cmd/ggcode/            CLI: main.go, root.go (TUI path), pipe.go (non-interactive path), daemon.go, status.go, webui_convert.go
cmd/ggcode-installer/  Go installer that downloads release binaries
internal/agent/        agent loop, tool dispatch, autopilot strategist, sub-agent notify, compaction   (largest logic surface)
internal/tool/         built-in tools: registry + the core set (builtin.go), shell sandbox, file guard, risk ledger
internal/tui2/         default opentui shell (go-opentui), panels, onboarding, approvals, i18n
internal/agentruntime/ runtime assembly + subsystems wiring shared by TUI/daemon/desktop; run-reflection
                       pipeline (SetupReflection) shared by every frontend
internal/provider/     protocol adapters (openai / anthropic / gemini), retry, friendly errors
internal/config/       vendor/endpoint/model schema, built-in vendor defaults, context-window table, display i18n
internal/session/      JSONL session store, index, checkpoint, lock probe
internal/context/      context manager, token counting, compaction  (import as ctxpkg)
internal/memory/       project memory (GGCODE.md/AGENTS.md/CLAUDE.md/COPILOT.md) + auto-memory, file-driven (project.go)
internal/commands/     markdown-backed skills & custom slash commands, loader precedence
internal/im/           IM adapters (QQ, WeChat/WeCom, Telegram, Discord, Slack, Feishu, DingTalk, Matrix, WhatsApp, ...)
internal/webui/        HTTP + WebSocket server, go:embed of dist/, serves web/ build output
internal/lanchat/      zero-config mDNS P2P messaging between local instances
internal/swarm/        teams, teammates, shared task board, review gate
internal/subagent/     one-shot sub-agent runs, worktree isolation
internal/a2a/          A2A protocol + mDNS discovery; internal/a2aintrospect = peer context snapshots
internal/mcp/          MCP client/server, capability detection, sampling
internal/acp/          ACP agent for editors (JetBrains, Zed); internal/acpclient = client half that runs external ACP agents
internal/tunnel/       mobile/remote tunnel: broker, relay client, replay, QR pairing (ggcode-relay is the server)
internal/peers/        peer agents (Room): fleet roster, Room log, Board, file claims, LAN side
internal/cron/         scheduled jobs and one-shot reminders; internal/hooks = pre/post tool hooks
internal/lsp/          LSP client and server discovery; internal/screen + internal/image = screen capture, clipboard images
internal/auth/         provider OAuth (Copilot, Anthropic, ...) and A2A bearer-token validation
internal/plugin/       gRPC plugin host (proto/ggcode_plugin.proto); merged with MCP tools at runtime
internal/permission/   permission modes, dangerous-command detection, sandbox policy
internal/debug/        category-based ring-buffer debug log; internal/safego = goroutine panic recovery
web/                   React 19 + Vite + Tailwind WebUI source (builds into internal/webui/dist)
desktop/ggcode-desktop-wails/  Wails desktop app (own go.mod); desktop/wailskit = shared desktop host
mobile/flutter/        Flutter iOS/Android app
ggcode-relay/          mobile relay backbone (own go.mod)
vscode/  npm/  python/  packaging/  docker/  sdk/plugin/  proto/  scripts/  docs/  skills/
```

Key flows: `cmd/ggcode/root.go` and `cmd/ggcode/pipe.go` deliberately mirror each other (load config → resolve
endpoint → permission policy → register built-ins → attach MCP/plugin tools → load memory → register skills →
`agent.NewAgent`). **A change to any of those steps usually must land in both files.** Core tools register in
`internal/tool/builtin.go`; subsystem tools (cron, memory, tasks, teams, A2A, ...) register next to their wiring in
`internal/agentruntime/subsystems.go`, `interactive_core.go` and the `cmd/ggcode` entry points; MCP/plugin tools
merge in through `internal/mcp` + `internal/plugin`.

## Coding conventions

- **Debug logging**: `debug.Log(category, format, args...)`. Never `log.Printf`/`fmt.Println` for diagnostics
  (no `log.Printf` call site remains in non-test `internal/` or `cmd/` code — keep it that way).
- **Goroutines**: every `go` statement needs `safego.Go(name, fn)` / `safego.Recover(name)`, or an entry in
  `scripts/dev/goroutine-allowlist.txt` explained by a comment. `verify-ci` fails otherwise.
- **Errors**: no silent swallowing — attach `debug.Log` on the error path. User-facing text goes through the
  provider error helpers (`FriendlyError`, `UserFacingErrorLang`), not raw wrapping.
- **Circular imports**: `debug` may import `util`; `util` must not import `debug` — use the injectable
  `SetDebugLogFn` callback.
- **Memory & skills are file-driven**: project memory files load via `internal/memory/project.go` from
  `~/.ggcode` plus walked parent/nested dirs; never hard-code prompt content. Skills/slash commands are
  markdown with loader precedence, lowest to highest: agent-plugin skills (project `.agent-plugins/`) →
  `~/.agents/skills` → `~/.ggcode/{skills,commands}` → project `.agents/skills` → project `.ggcode/{skills,commands}`
  — later entries override earlier ones (pinned by internal/commands tests).
- **Config schema**: `vendor` / `endpoint` / `model` / `vendors`. The old `provider`/`providers` keys are gone;
  resolve once through `config.ResolveEndpointSelection`, don't scatter vendor logic into callers.
- **Permission modes**: canonical values are `supervised` and `bypass`; `auto`→supervised and
  `autopilot`→bypass are legacy aliases (`internal/permission/mode.go`); `plan` is tool-internal only.
- **i18n**: tui2 UI text goes through `s.trUI(text)` with the per-language catalogs (`internal/tui2/i18n_<lang>.go`, one per catalog language - zh, zh-TW, ja, ko, es, fr, de, ru, pt, vi - registered in `internal/tui2/i18n.go`; every new key needs an entry in all ten - `TestCatalogKeyParity`)
  (`zhUIStrings`, keyed by the English string); the plain frontend uses `plainTr(lang, key)` with
  `plainCatalogs` in `cmd/ggcode/plain_i18n.go`. Languages are normalized in `internal/uilang`.
- **TUI layout**: the composer position must stay fixed regardless of panel height.
- **WebUI**: `web/` is React+TS built by pnpm (`web/package.json`, `packageManager: pnpm@9.15.9`); the Go side
  only serves `internal/webui/dist` via `go:embed`. Never hand-edit `dist`. Dev loop: `make webui-dev`, which
  proxies `/api` to `GGCODE_WEBUI_TARGET` (default `127.0.0.1:8090`) — point it at a live instance's port from
  `~/.ggcode/run/<session>.json`.
- **Tests**: table-driven `t.Run`-free style with `{name, want}` structs and `got != want` messages is the house
  style (see `internal/permission/mode_test.go`). New behavior gets a test next to the package, plus a real
  end-to-end check on the user-visible path.
- **Comments**: explain *why*, cite the issue number (`#5733`, `#5416`) when a rule exists because of a
  regression. Issue numbers in comments are load-bearing — read them before "cleaning up".

## Releases and versioned surfaces

One release note per **release**, not per PR: a PR puts its release-note text in the PR body (see `docs/releases/README.md`), and the maintainer folds it into the draft for the upcoming release. Release notes in `docs/releases/vX.Y.Z.md` + pointer in `docs/releases/README.md`; then tag `vX.Y.Z` and let
`.github/workflows/release-mas.yml` publish. Mobile version sync (`mobile/flutter` scripts) must happen **before**
the tag — TestFlight/Play reject duplicate build numbers. Keep the `Current release` row in the snapshot table in sync.
`make sync-model-caps` regenerates the model capability tables from models.dev and must be followed by the pinned
gofmt — it is a required pre-release step.

## Shared-workspace safety

This tree is often shared by several concurrent agents. Do not `git stash` / `git checkout` / `git reset --hard`
here — it destroys other agents' uncommitted work. Stage explicit paths (`git add <file>`), never `git add -A`.
Before committing or pushing, check for a teammate mid-commit (ref-lock contention). Use a worktree under
`.ggcode/worktrees/` for risky or long-running edits.
