# Tasks: Agent 可靠性与回收（Workstream 4a）

**Input**: `spec/agent-reliability/`
**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/agent-reliability`
**Branch**: `feat/agent-reliability`（base `origin/main`）
**Rule**: Go 命令带 `-tags goolm`；不改 legacy TUI/WebUI/ACP/IM；不改主树。

## Format: `[ID] [P?] [Story] Description`

## Path Conventions

- `internal/subagent/`、`internal/tool/`、`internal/tui2/`、`cmd/ggcode/tui2_open.go`、`internal/agentruntime/`

---

## Phase 1: Setup

- [X] T001 Verify worktree/branch/base/spec
- [X] T002 [P] Baseline tests: `go test -tags goolm ./internal/subagent/... ./internal/tool/... ./internal/tui2/...`
- [X] T003 [P] Confirm pinned gofmt

## Phase 2: Foundational

- [X] T004 Add `Manager.FindActiveByTask(task, description)` + tests in `internal/subagent/manager.go`
- [X] T005 Add `Shell.SetSubagentCanceler(func())` + state in `internal/tui2/shell.go`
- [X] T006 Add synthetic-ID helper checks at common spawn points (spawn_agent/use_namedagent/delegate) in `internal/tool/`
- [X] T007 Add TUI2 cleanup hook scaffolding for swarm Shutdown in `cmd/ggcode/tui2_open.go`

## Phase 3: User Story 1 - Spawn 拒绝不假成功 (P1)

- [X] T008 [US1] `SpawnAgentTool.Launch` rejects synthetic IDs before worktree/goroutine in `internal/tool/spawn_agent.go`
- [X] T009 [US1] `UseNamedAgentTool` rejects synthetic IDs in `internal/tool/use_named_agent.go`
- [X] T010 [US1] Async `DelegateTool` rejects synthetic IDs in `internal/tool/delegate.go`
- [X] T011 [US1] best_of_n/workflow CandidateSpawner rejects synthetic IDs in `internal/agentruntime/`
- [X] T012 [P] [US1] Add synthetic rejection tests (no goroutine/worktree) in `internal/tool/` / `internal/agentruntime/`
- [X] T013 [US1] Run focused tests and fix

## Phase 4: User Story 2 - 重复 spawn 防护 (P1)

- [X] T014 [US2] `spawn_agent` checks FindActiveByTask before spawn; return existing ID error in `internal/tool/spawn_agent.go`
- [X] T015 [US2] `use_namedagent` same guard in `internal/tool/use_named_agent.go`
- [X] T016 [P] [US2] Add duplicate/terminal/reuse tests in `internal/tool/` / `internal/subagent/`
- [X] T017 [US2] Run focused tests and fix

## Phase 5: User Story 3 - TUI2 取消级联 (P1)

- [X] T018 [US3] `CancelRun` calls the subagent canceler; do not cancel swarm; suppress idle wake in `internal/tui2/shell.go`
- [X] T019 [US3] Wire `deps.subMgr.CancelAll` in `cmd/ggcode/tui2_open.go`
- [X] T020 [P] [US3] Add cancel-cascade and team-preserved tests in `internal/tui2/` / `cmd/ggcode/`
- [X] T021 [US3] Run focused tests and fix

## Phase 6: User Story 4 - Skill/trial manager shutdown (P2)

- [X] T022 [US4] `defer mgr.Shutdown()` in `internal/tool/skill.go` fork path and `internal/tool/trial_fork.go`
- [X] T023 [P] [US4] Add lifecycle tests in `internal/tool/`
- [X] T024 [US4] Run focused tests and fix

## Phase 7: User Story 5/6 - Swarm clean exit + delegate timeout (P2)

- [X] T025 [US5] Ensure TUI2 exit calls `swarmMgr.Shutdown()` in `cmd/ggcode/tui2_open.go` (clean footer)
- [X] T026 [US6] Async delegate uses manager timeout + `UpdateActivity` + partial-text error in `internal/tool/delegate.go`
- [X] T027 [P] [US5/US6] Add shutdown/delegate timeout/activity tests
- [X] T028 [US5/US6] Run focused tests and fix

## Phase 8: Polish

- [X] T029 [P] Update docs `multi-agent-modes.md` / `delegation.md`
- [X] T030 [P] Pinned gofmt
- [X] T031 Run `go vet -tags goolm` affected packages
- [X] T032 Run `go build -tags goolm ./...` + full affected tests
- [X] T033 Residual checks: diff-check, go.mod unchanged, main tree clean

## Phase 9: Delivery

- [X] T034 Verify main tree untouched
- [X] T035 Commit explicit paths with conventional message `feat(agent): harden spawn reliability and cancellation`
- [X] T036 Push `feat/agent-reliability` and create Ready PR (check existing; body-file; include spec); return URL

## Phase 10: Verification

<!-- verification_scope: build-only -->

- [X] T037 Build/test: `go build -tags goolm ./...` + affected suites; optionally `make verify-ci`
- [X] T038 Deploy/smoke: build binary, `--version`, run focused reliability scenarios; capture `/tmp/agent-reliability-smoke.txt`

### T038 Per-Story Verification Results (2026-12-21, build-only)

**Gates**: `go build -tags goolm ./...` PASS; `go vet -tags goolm` on subagent/tool/tui2/agentruntime/cmd/wailskit PASS; full `make test` PASS (all packages `ok`, legacy tui excluded); focused `-race` runs on the new reliability tests PASS; smoke binary `/tmp/ggcode-agent-reliability --version` → `dev`; `/tmp/agent-reliability-smoke.txt` → 26 PASS / 0 FAIL.

**Note**: `make verify-ci` reaches the goroutine-protection gate and fails on 3 pre-existing unprotected goroutines untouched by this PR (`internal/auth/deveco_login.go:131,192`, `internal/tool/screen_ring.go:104`); its darwin `CGO_ENABLED=0` vet also trips the pre-existing `desktop_ax_live_common_test.go` symbol mismatch. Both are environment/pre-existing, not introduced here.

| Story | Result | Evidence |
|---|---|---|
| US1 Spawn 拒绝不假成功 | PASS | `TestSpawnAgentToolRejectsSyntheticSpawn`, `TestUseNamedAgentRejectsSyntheticSpawn`, `TestDelegateAsyncRejectsSyntheticSpawn`, `TestSpawnAgentLaunchSyntheticErrorIsNotWorktreeError`, `TestRunBestOfNRejectsSyntheticCandidate`, `TestRunWorkflowRejectsSyntheticStep` |
| US2 重复 spawn 防护 | PASS | `TestManagerFindActiveByTask`, `TestSpawnAgentLaunchRejectsDuplicateActiveTask`, `TestSpawnAgentExecuteRejectsDuplicateActiveTask`, `TestUseNamedAgentRejectsDuplicateActiveTask`, `TestActiveDuplicateErrorAllowsTerminalAndDifferentTask` |
| US3 TUI2 取消级联 | PASS | `TestCancelRunInvokesSubagentCanceler`, `TestCancelRunWhenIdleDoesNotCancelSubagents`, `TestCancelRunSilencesIdleBeforeCancellingSubagents`, `TestCancelRunWithoutSubagentCanceler`, `TestOpenTUICancelSubagentsCancelsRunsButNotPersistentTeams` |
| US4 Skill/trial manager 回收 | PASS | `TestForkSkillShutsDownPrivateManager` (success/failure), `TestTrialForkShutsDownPrivateManager` (partial-success/all-failed) |
| US5 TUI2 干净退出 | PASS | `TestShutdownTUI2SwarmWritesCleanFooter`; full `cmd/ggcode` suite PASS |
| US6 Async delegate timeout/activity | PASS | `TestDelegateAsyncRefreshesActivityOnTextAndUsesManagerTimeout`, `TestDelegateAsyncPreservesPartialTextOnFailure`, `TestDelegateAsyncHonorsManagerTimeout` |
| US7 安全交付 | PASS | PR #6152 OPEN/Ready, base `main`, contains `spec/agent-reliability/`; main tree clean; no `internal/tui`, WebUI/ACP/IM, `go.mod`/`go.sum` changes; branch level with `origin/main` (`de4c20a`) |

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T004
  T002 --> T004
  T003 --> T004
  T004 --> T006
  T005 --> T018
  T006 --> T008
  T006 --> T009
  T006 --> T010
  T006 --> T011
  T008 --> T012
  T009 --> T012
  T010 --> T012
  T011 --> T012
  T012 --> T013
  T004 --> T014
  T014 --> T015
  T015 --> T016
  T016 --> T017
  T018 --> T019
  T019 --> T020
  T020 --> T021
  T022 --> T023
  T023 --> T024
  T007 --> T025
  T025 --> T027
  T026 --> T027
  T027 --> T028
  T013 --> T029
  T017 --> T029
  T021 --> T029
  T024 --> T029
  T028 --> T029
  T029 --> T030
  T030 --> T031
  T031 --> T032
  T032 --> T033
  T033 --> T034
  T034 --> T035
  T035 --> T036
  T036 --> T037
  T037 --> T038
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Files | Notes |
|---|---|---|---|
| Setup | T001–T003 | root | T002/T003 并行 |
| Foundational | T004–T007 | subagent/tool/tui2 | 可并行 |
| US1 | T008–T013 | spawn/use/delegate/orchestrators | T012 在 T011 后 |
| US2 | T014–T017 | spawn/use | 顺序 |
| US3 | T018–T021 | tui2/tui2_open | 顺序 |
| US4 | T022–T024 | skill/trial | T023 在 T022 后 |
| US5/6 | T025–T028 | tui2_open/delegate | T027 在 T026 后 |
| Polish | T029–T033 | docs/root | T029/T030 并行 |
| Delivery | T034–T036 | root | 串行 |
| Verification | T037–T038 | root | 串行 |

## Dependencies & Execution Order

- Setup → Foundational → US1/US2/US3/US4/US5/6 → Polish → Delivery → Verification
- US1/US2 共享 synthetic/duplicate helper；US3/US4/US5/6 独立
- Delivery/Verification 串行

## Parallel Example

```text
Task: T008 spawn synthetic check
Task: T018 TUI2 cancel hook
Task: T022 skill manager shutdown
```

## Implementation Strategy

1. Synthetic/duplicate helpers + cancel hook
2. Spawn rejection + duplicate guard
3. TUI2 cancel cascade
4. skill/trial shutdown + swarm clean exit + delegate timeout
5. Polish → Delivery → Verification

## Notes

- 持久化 team 不在 CancelRun 时取消（#5856）
- worktree 自动交付/GC、跨会话 namespace 归 4b；WebUI/ACP/IM 归 5
- PR 包含 `spec/agent-reliability/`
