# Tasks: Swarm 评审门禁（Workstream 3a）

**Input**: `spec/swarm-review-gate/`
**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/swarm-review-gate`
**Branch**: `feat/swarm-review-gate`（base `origin/main`）
**Rule**: Go 命令带 `-tags goolm`；不改 legacy TUI；不改主树。

## Format: `[ID] [P?] [Story] Description`

## Path Conventions

- `internal/task/`、`internal/swarm/`、`internal/tool/`、`internal/agentruntime/prompt.go`、`docs/guide/multi-agent-modes.md`

---

## Phase 1: Setup

- [X] T001 Verify worktree/branch/base/spec in `/Volumes/new/ggai/ggcode/.ggcode/worktrees/swarm-review-gate`
- [X] T002 [P] Baseline tests: `go test -tags goolm ./internal/task/... ./internal/swarm/... ./internal/tool/...`
- [X] T003 [P] Confirm pinned gofmt

## Phase 2: Foundational

- [X] T004 Add `pending_review`/`changes_requested`/`approved` statuses to `internal/task/manager.go`; update `ValidStatuses`, Digest stats/sorting
- [X] T005 Ensure board persistence/load retains new statuses (only in_progress rolls back) in `internal/swarm/board_persist.go` + tests
- [X] T006 Change `allBlockersComplete` to accept only `approved`/`completed` in `internal/swarm/idle_runner.go`
- [X] T007 Update delivery/acceptance prompt text in `internal/agentruntime/prompt.go`

## Phase 3: User Story 1 - 交付进入 pending_review (P1)

- [X] T008 [US1] Board-task completion → `pending_review` in `internal/swarm/idle_runner.go`
- [X] T009 [US1] Direct-inbox task completion → `pending_review` in `internal/swarm/idle_runner.go`
- [X] T010 [US1] Empty-result guard: do not enter pending_review; use failure/retry path in `internal/swarm/idle_runner.go`
- [X] T011 [US1] Done summary includes “pending review” + task_id in `internal/swarm/idle_runner.go`
- [X] T012 [P] [US1] Add state-transition/done-summary tests in `internal/swarm/`
- [X] T013 [US1] Run focused swarm tests and fix

## Phase 4: User Story 2 - 按任务评审与 rework (P1)

- [X] T014 [US2] `team_review_digest` lists `pending_review` tasks with task_id/owner/subject/result/VERIFIED in `internal/tool/team_review.go`
- [X] T015 [US2] `team_review_decide` accepts optional `task_id`; approve only from pending_review → approved with `reviewed_by`/`reviewed_at`
- [X] T016 [US2] changes/reject require note; set `review_state=changes_requested`, increment `review_rejections`, status pending, keep owner, send note
- [X] T017 [US2] Allow task_id review without a live teammate; emit board updated
- [X] T018 [P] [US2] Add digest/decide/audit/rework tests in `internal/tool/`
- [X] T019 [US2] Run focused review tests and fix

## Phase 5: User Story 3 - 依赖/永久错误/持久化 (P1)

- [X] T020 [US3] Clear `permanent_error` on approve; keep dependency blocked during rework in `internal/swarm/idle_runner.go` / `internal/tool/team_review.go`
- [X] T021 [P] [US3] Add dependency/permament_error/persistence tests in `internal/swarm/` / `internal/task/`
- [X] T022 [US3] Run focused tests and fix

## Phase 6: User Story 4 - task_complete actor/owner (P2)

- [X] T023 [US4] Actor-aware `swarm_task_complete`: teammate → pending_review (own in_progress only); leader/main → approved; terminal/pending_review errors in `internal/tool/swarm_task_tools.go`
- [X] T024 [P] [US4] Add actor/owner/status tests in `internal/tool/`
- [X] T025 [US4] Run focused task-complete tests and fix

## Phase 7: Polish

- [X] T026 [P] Update `docs/guide/multi-agent-modes.md` review flow/statuses
- [X] T027 [P] Pinned gofmt
- [X] T028 Run `go vet -tags goolm` on affected packages
- [X] T029 Run `go build -tags goolm ./...` + full affected tests
- [X] T030 Residual checks: `git diff --check`, go.mod unchanged, main tree clean

## Phase 8: Delivery

- [X] T031 Verify main tree untouched
- [X] T032 Commit explicit paths with conventional message `feat(swarm): make delivery review a real gate`
- [X] T033 Push `feat/swarm-review-gate` and create Ready PR (check existing; body-file; include spec); return URL

## Phase 9: Verification

<!-- verification_scope: build-only -->

- [X] T034 Build/test: `go build -tags goolm ./...` + affected suites; optionally `make verify-ci`
- [X] T035 Deploy/smoke: build binary, `--version`, run focused review-gate scenario tests; capture `/tmp/swarm-review-gate-smoke.txt`

### T035 Per-Story Verification Results

**Scope**: `build-only` (Go repo — no devecocli / `verify_ui`) · **Head under test**: `ff8234d6e` · **origin/main**: `751285c4a` (branch 2 ahead / 0 behind — no merge needed) · **Smoke log**: `/tmp/swarm-review-gate-smoke.txt`

| Story | Result | Evidence |
|---|---|---|
| US1 交付进入 pending_review（board + direct-inbox、空结果、done summary） | PASS | `go test ./internal/swarm` ok (e.g. `TestIdleRunner_PollsTaskBoardAndClaims`, `TestDirectTaskCompletionMarksBoard`, `TestParkEmptyDeliveryNeverEntersReview`, `TestDirectTaskEmptyResultDoesNotEnterReview`, `TestBuildDoneSummaryMarksPendingReview`, `TestDirectTaskDoneSummaryCarriesTaskIDAndPendingReview`) |
| US2 按任务评审 digest/decide、审计、rework、shutdown 后 task_id | PASS | `go test ./internal/tool` ok (`TestTeamReviewGate_PerTaskApproveAndRework`, `TestTeamReviewDigest_ListsPendingReviewTasks`, `TestTeamReviewDecide_TaskIDWorksAfterOwnerShutdown`, `TestTeamReviewDecide_ChangesNotifiesOwnerAndEmitsBoardEvent`); smoke 3/3 pass |
| US3 依赖门禁、rework 阻塞、历史 completed 兼容、permanent_error 清除、持久化 | PASS | `./internal/swarm` `TestAllBlockersCompleteReviewGate` / `TestDependentStaysBlockedThroughRework` / `TestLegacyCompletedBlockerStillUnblocks` 3/3; `./internal/task` `TestReviewStatuses` / `TestTaskBoardSnapshotRestoresReviewStatuses` / `TestDigestCountsReviewQueues` 4/4; `./internal/tool` approve-clears-permanent_error 3/3 |
| US4 task_complete actor/owner/status | PASS | `./internal/tool` 6/6 smoke: teammate own in_progress → pending_review, foreign/not-in_progress errors, leader pending/in_progress → approved, leader rejects review/terminal, leader clears permanent_error |
| US5 安全交付（worktree/branch/PR、主树干净） | PASS | PR #6148 OPEN non-draft, base `main`, MERGEABLE, includes `spec/swarm-review-gate/{spec,plan,tasks}.md`; main tree `git status --short` empty; diff has no `internal/tui`, `go.mod`, `go.sum` changes |

**Gate commands**: `go build -tags goolm ./...` exit 0 · `go vet -tags goolm` on task/swarm/tool/agentruntime exit 0 · pinned gofmt clean · affected suites `internal/task` 0.449s, `internal/swarm` 8.884s, `internal/tool` 137.573s, `internal/agentruntime` 27.453s — all `ok` · focused smoke 16/16 PASS, 0 FAIL, no panic/fatal · `/tmp/ggcode-swarm-review --version` → `dev`. PR CI at `ff8234d6e`: Test / Analyze (×6) / Format / webui-dist-freshness etc. all pass.

**Known pre-existing (not from this PR)**: goroutine gate reports 3 unprotected launches in `internal/auth/deveco_login.go:131,192` and `internal/tool/screen_ring.go:104` — files unchanged by this branch (identical at `751285c4a`), so a full local `make verify-ci` aborts at the goroutine step; the equivalent gofmt/build/vet/test steps were run individually and pass.

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T004
  T002 --> T004
  T003 --> T004
  T004 --> T005
  T004 --> T006
  T004 --> T007
  T005 --> T008
  T006 --> T008
  T008 --> T009
  T009 --> T010
  T010 --> T011
  T011 --> T012
  T012 --> T013
  T007 --> T014
  T014 --> T015
  T015 --> T016
  T016 --> T017
  T017 --> T018
  T018 --> T019
  T013 --> T020
  T019 --> T020
  T020 --> T021
  T021 --> T022
  T022 --> T023
  T023 --> T024
  T024 --> T025
  T025 --> T026
  T026 --> T027
  T027 --> T028
  T028 --> T029
  T029 --> T030
  T030 --> T031
  T031 --> T032
  T032 --> T033
  T033 --> T034
  T034 --> T035
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Files | Notes |
|---|---|---|---|
| Setup | T001–T003 | root | T002/T003 并行 |
| Foundational | T004–T007 | task/swarm/prompt | T005/T006/T007 可并行 |
| US1 | T008–T013 | idle_runner | 顺序 |
| US2 | T014–T019 | team_review | T018 在 T017 后 |
| US3 | T020–T022 | idle_runner/task/tool | T021 在 T020 后 |
| US4 | T023–T025 | swarm_task_tools | T024 在 T023 后 |
| Polish | T026–T030 | docs/root | T026/T027 并行 |
| Delivery | T031–T033 | root | 串行 |
| Verification | T034–T035 | root | 串行 |

## Dependencies & Execution Order

- Setup → Foundational → US1 → US2 → US3 → US4 → Polish → Delivery → Verification
- US2 依赖 Foundational 的 prompt/status；US3 依赖 US1/US2
- Delivery/Verification 串行

## Parallel Example

```text
Task: T005 board persistence
Task: T006 dependency gate
Task: T007 prompt text
```

## Implementation Strategy

1. 状态模型 + 持久化 + 依赖门禁
2. 交付进入 pending_review + 空结果
3. 按任务评审/rework
4. task_complete actor 校验
5. Polish → Delivery → Verification

## Notes

- 3a 不含重分配/stale watchdog/leader inbox 空闲唤醒（3b）
- 历史 `completed` 兼容为 approved
- PR 包含 `spec/swarm-review-gate/`
