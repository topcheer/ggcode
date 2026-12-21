# Tasks: Agent 跨会话隔离与可观测（Workstream 5a）

**Input**: `spec/agent-session-isolation/`
**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/agent-session-isolation`
**Branch**: `feat/agent-session-isolation`（base `origin/main`）
**Rule**: Go 命令带 `-tags goolm`；不改 legacy TUI/WebUI/ACP/IM；不改主树。

## Format: `[ID] [P?] [Story] Description`

## Path Conventions

- `internal/subagent/`、`internal/tool/`、`internal/tui2/`、`cmd/ggcode/`、`desktop/wailskit/`、`docs/guide/`

---

## Phase 1: Setup

- [X] T001 Verify worktree/branch/base/spec
- [X] T002 [P] Baseline tests: `go test -tags goolm ./internal/subagent/... ./internal/tool/... ./internal/tui2/...`
- [X] T003 [P] Confirm pinned gofmt

## Phase 2: Foundational

- [X] T004 Add `SubAgent.SessionID` + Snapshot/StatusInfo fields; Manager `sessionID`/`spawnedBySession` in `internal/subagent/manager.go`
- [X] T005 Add `IdleReport.SessionID` + session-aware enqueue/drain/drop in `internal/subagent/idle_report.go`
- [X] T006 Add Input/Output token fields to SubAgent/Snapshot + runner accumulation in `internal/subagent/runner.go`
- [X] T007 Add `subagent.SweepResultReceipts(maxAge)` helper
- [X] T008 Add TUI2 agentOrder terminal cap/prune (50) in `internal/tui2/agents.go`

## Phase 3: User Story 1 - Session 隔离 (P1)

- [X] T009 [US1] Implement `Manager.SetSession(id)` (cancel old pending/running, drop old reports, reset per-session count) in `internal/subagent/manager.go`
- [X] T010 [US1] Tag Spawn with session; per-session maxTotal/maxConcurrent; List/Find/Send/Cancel filter current session in `internal/subagent/manager.go`
- [X] T011 [US1] TUI2 startup/switch/new/delete calls `SetSession` and clears old queues in `cmd/ggcode/tui2_open.go`
- [X] T012 [P] [US1] Add session isolation/switch/cancel/old-report/per-session budget tests
- [X] T013 [US1] Run focused tests and fix

## Phase 4: User Story 2 - 委派用量回滚 (P1)

- [X] T014 [US2] TUI2 subagent/swarm OnUsage also calls `ag.RecordDelegatedTokenUsage` in `cmd/ggcode/tui2_open.go`
- [X] T015 [US2] Desktop subagent/swarm OnUsage also calls `b.agent.RecordDelegatedTokenUsage` in `desktop/wailskit/chat.go`
- [X] T016 [P] [US2] Add usage rollup tests (TUI2/desktop) or unit-level assertions
- [X] T017 [US2] Run focused tests and fix

## Phase 5: User Story 3 - 可观测/回收 (P2)

- [X] T018 [US3] `list_agents` prints Model + input/output tokens in `internal/tool/list_agents.go`
- [X] T019 [US3] Call `SweepResultReceipts(30d)` at startup in `cmd/ggcode/root.go` (and TUI2 path if needed)
- [X] T020 [P] [US3] Add list_agents/receipts/agent-map-prune tests
- [X] T021 [US3] Run focused tests and fix

## Phase 6: User Story 4 - Docs (P2)

- [X] T022 [US4] Fix `docs/guide/configuration.md` max_concurrent 0=16 (and any related comment)
- [X] T023 [US4] Pin/confirm 0=16 test if applicable

## Phase 7: Polish

- [X] T024 [P] Pinned gofmt
- [X] T025 Run `go vet -tags goolm` affected packages
- [X] T026 Run `go build -tags goolm ./...` + full affected tests
- [X] T027 Residual checks: diff-check, go.mod unchanged, main tree clean

## Phase 8: Delivery

- [X] T028 Verify main tree untouched
- [X] T029 Commit explicit paths with conventional message `feat(agent): isolate subagents by session and account delegated usage`
- [X] T030 Push `feat/agent-session-isolation` and create Ready PR (check existing; body-file; include spec); return URL

## Phase 9: Verification

<!-- verification_scope: build-only -->

- [X] T031 Build/test: `go build -tags goolm ./...` + affected suites; optionally `make verify-ci`
- [X] T032 Deploy/smoke: build binary, `--version`, run focused session/usage/observability scenarios; capture `/tmp/agent-session-isolation-smoke.txt`

### Verification results (2026-12-21)

- Build: `go build -tags goolm ./...` PASS (attempt 1); `go vet -tags goolm` on affected packages PASS; pinned gofmt PASS.
- Tests: `go test -tags goolm -count=1 -p 1 -parallel 1 ./internal/subagent/... ./internal/tool/... ./internal/tui2/... ./cmd/ggcode/... ./desktop/wailskit/...` PASS except pre-existing darwin-flaky `internal/tool TestScreenRingLiveThumbnailNoise` (live screen capture, file untouched by this PR, fails in isolation; full `internal/tool` PASS with it skipped: subagent 6.1s, tool 127.0s skipped-flake, tui2 24.3s, cmd/ggcode 28.2s, desktop/wailskit 12.6s).
- Smoke (`/tmp/agent-session-isolation-smoke.txt`): binary `/tmp/ggcode-session-isolation --version` = `dev`; 19/19 focused tests PASS (session scope 7/7, tokens/receipts/runner 5/5, list_agents 1/1, TUI2 wiring 2/2, TUI2 agent-map prune 3/3, desktop delegated usage 1/1); no panic/fatal.
- Main freshness: `origin/main` = `2aeb07711` (unchanged; branch 0 behind / 2 ahead) — no merge needed.
- Delivery: PR #6154 OPEN/Ready, base `main`, contains `spec/agent-session-isolation/{spec,plan,tasks}.md`; main tree clean; `internal/tui`/WebUI/ACP/IM and `go.mod`/`go.sum` untouched; Analyze/Format/Screen backends/webui-dist-freshness PASS, `Test` pending at verification time (re-runs on this docs commit).

| Story | Result | Evidence |
|---|---|---|
| US1 Session 隔离 | PASS | session_scope tests 7/7: Spawn tags session, SetSession cancels+hides old, session-aware not-found errors, old idle reports dropped, per-session max_total/max_concurrent, same-id no-op + empty restores legacy; TUI2 `TestActivateTUISessionScopesSubAgentManager` |
| US2 委派用量回滚父预算 | PASS | TUI2 `TestOpenTUIRecordDelegatedUsageRollsIntoParentBudget` + desktop `TestRecordDelegatedUsageRollsIntoParentBudget`; code: session ledger recorded once, `RecordDelegatedTokenUsage` only adds to parent token budget (no double session count) |
| US3 list_agents/receipts/agent map | PASS | `TestListAgentsShowsModelAndTokens`; runner usage 3/3 (manager accumulation with/without host callback, host handler forwarded); receipts sweep 2/2 (stale `.txt` only, fresh kept, missing dir not an error, 30d constant); TUI2 prune 3/3 (cap-at-50 terminal only, running never pruned, `ResetAgents` clears) |
| US4 max_concurrent 文档一致 | PASS | `docs/guide/configuration.md` states `0 = default 16`; code `max <= 0 → 16` confirmed |
| US5 安全交付 | PASS | isolated worktree + `feat/agent-session-isolation` + Ready PR #6154 with spec; main tree clean |

Pre-existing, not from this PR (files untouched by the branch): darwin-only live screen test `TestScreenRingLiveThumbnailNoise` (environment-dependent stream-vs-probe noise); goroutine gate flags `internal/auth/deveco_login.go` and `internal/tool/screen_ring.go`. Out of scope for 5a: WebUI/ACP/IM event fan-out, template store, full docs drift (5b/5c).

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T004
  T002 --> T004
  T003 --> T004
  T004 --> T009
  T005 --> T009
  T009 --> T010
  T010 --> T011
  T011 --> T012
  T012 --> T013
  T006 --> T014
  T014 --> T015
  T015 --> T016
  T016 --> T017
  T006 --> T018
  T007 --> T019
  T008 --> T020
  T018 --> T020
  T019 --> T020
  T020 --> T021
  T021 --> T022
  T022 --> T023
  T013 --> T024
  T017 --> T024
  T021 --> T024
  T023 --> T024
  T024 --> T025
  T025 --> T026
  T026 --> T027
  T027 --> T028
  T028 --> T029
  T029 --> T030
  T030 --> T031
  T031 --> T032
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Files | Notes |
|---|---|---|---|
| Setup | T001–T003 | root | T002/T003 并行 |
| Foundational | T004–T008 | subagent/tui2 | T005/T006/T007/T008 可并行 |
| US1 | T009–T013 | manager/tui2_open | 顺序 |
| US2 | T014–T017 | tui2_open/desktop | 顺序 |
| US3 | T018–T021 | list_agents/root/tui2 | T020 在 T019 后 |
| US4 | T022–T023 | docs | 顺序 |
| Polish | T024–T027 | root | T024 并行 |
| Delivery | T028–T030 | root | 串行 |
| Verification | T031–T032 | root | 串行 |

## Dependencies & Execution Order

- Setup → Foundational → US1/US2/US3/US4 → Polish → Delivery → Verification
- US1 依赖 session/IdleReport 字段；US2/US3/US4 相对独立
- Delivery/Verification 串行

## Parallel Example

```text
Task: T006 token accumulation
Task: T007 receipts sweep
Task: T008 agent map prune
```

## Implementation Strategy

1. Session/token/idle-report 字段 + sweep/prune
2. SetSession/filter/per-session budget
3. TUI2 wiring + usage rollup
4. list_agents/receipts/map + docs
5. Polish → Delivery → Verification

## Notes

- 未调用 SetSession 的旧路径保持兼容
- 持久化 team 不在本特性取消（#5856）
- 前端事件扇出/模板 store/整体文档漂移归 5b/5c
- PR 包含 `spec/agent-session-isolation/`
