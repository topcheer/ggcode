# Tasks: Swarm 存活性与重分配（Workstream 3b）

**Input**: `spec/swarm-liveness/`
**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/swarm-liveness`
**Branch**: `feat/swarm-liveness`（base `origin/main`）
**Rule**: Go 命令带 `-tags goolm`；不改 legacy TUI/WebUI/ACP/IM；不改主树。

## Format: `[ID] [P?] [Story] Description`

## Path Conventions

- `internal/swarm/`、`internal/tool/`、`internal/tui2/`、`cmd/ggcode/tui2_open.go`、`docs/guide/`

---

## Phase 1: Setup

- [X] T001 Verify worktree/branch/base/spec
- [X] T002 [P] Baseline tests: `go test -tags goolm ./internal/swarm/... ./internal/tool/... ./internal/tui2/...`
- [X] T003 [P] Confirm pinned gofmt

## Phase 2: Foundational

- [X] T004 Add `Manager.reassignTeammateTasks(teamID, tmID, reason)` + notify helper in `internal/swarm/manager.go`
- [X] T005 Add stale watchdog ticker (1m) + constants in `internal/swarm/manager.go`; stop on Shutdown
- [X] T006 Add `LeaderInboxStore` wake channel + Push signal in `internal/tool/leader_inbox.go`
- [X] T007 Add rejection-cap helper/constants in `internal/tool/team_review.go`

## Phase 3: User Story 1 - Shutdown/crash 重分配 (P1)

- [X] T008 [US1] Call reassign helper from `ShutdownTeammate` in `internal/swarm/manager.go`
- [X] T009 [US1] Call reassign helper from the panic/crash path in `internal/swarm/idle_runner.go`
- [X] T010 [US1] Ensure pending_review tasks are left for review; pending/in_progress/changes_requested are reassigned
- [X] T011 [P] [US1] Add shutdown/crash reassignment tests in `internal/swarm/`
- [X] T012 [US1] Run focused tests and fix

## Phase 4: User Story 2 - Stale in_progress watchdog (P1)

- [X] T013 [US2] Implement stale scan: owner not working or UpdatedAt > 30m → pending, clear owner, metadata `reassign_reason=stale_in_progress`, notify leader
- [X] T014 [US2] Ensure working+fresh tasks are not reaped; only in_progress
- [X] T015 [P] [US2] Add stale/fresh/owner-idle tests in `internal/swarm/`
- [X] T016 [US2] Run focused tests and fix

## Phase 5: User Story 3 - Leader inbox 空闲唤醒 (P1)

- [X] T017 [US3] Add `StartLeaderInboxIdleWake(store, sessionID)` in `internal/tui2/` (UI-thread safe, no wake while running, consume-once, cancel suppression)
- [X] T018 [US3] Wire it in `cmd/ggcode/tui2_open.go`
- [X] T019 [P] [US3] Add wake tests (single/batched/running/consume-once) in `internal/tui2/` / `cmd/ggcode/`
- [X] T020 [US3] Run focused tests and fix

## Phase 6: User Story 4 - Rejection 上限 (P2)

- [X] T021 [US4] In `team_review_decide` changes/reject, increment `review_rejections`; at 3 park pending + `permanent_error=review_rejections_exceeded`, clear owner, notify leader
- [X] T022 [P] [US4] Add cap/park/no-cap tests in `internal/tool/`
- [X] T023 [US4] Run focused tests and fix

## Phase 7: Polish

- [X] T024 [P] Update docs `multi-agent-modes.md` / `persistent-teams.md`
- [X] T025 [P] Pinned gofmt
- [X] T026 Run `go vet -tags goolm` affected packages
- [X] T027 Run `go build -tags goolm ./...` + full affected tests
- [X] T028 Residual checks: diff-check, go.mod unchanged, main tree clean

## Phase 8: Delivery

- [X] T029 Verify main tree untouched
- [X] T030 Commit explicit paths with conventional message `feat(swarm): reassign stale work and wake idle leaders`
- [X] T031 Push `feat/swarm-liveness` and create Ready PR (check existing; body-file; include spec); return URL

## Phase 9: Verification

<!-- verification_scope: build-only -->

- [X] T032 Build/test: `go build -tags goolm ./...` + affected suites; optionally `make verify-ci`
- [X] T033 Deploy/smoke: build binary, `--version`, run focused liveness/wake/cap scenarios; capture `/tmp/swarm-liveness-smoke.txt`

### T033 Verification Results (build-only, head `a0bd2984a` + this record)

| Story | Result | Evidence |
|---|---|---|
| US1 Shutdown/crash 重分配 | **PASS** | `go test -tags goolm -count=1 ./internal/swarm -run '^(TestShutdownTeammateReassignsOnlyItsOwnWork\|TestPanicReassignsOwnedWork\|TestReassignableTaskStatuses)$' -v` → 3/3 PASS; statuses pending/in_progress/changes_requested → pending, owner+assignee cleared, `reassigned_from`/`reassigned_at`/`reassign_reason`, `pending_review`/approved/foreign untouched, 1 batched leader note + `team_board_updated` |
| US2 Stale in_progress watchdog | **PASS** | `go test -tags goolm -count=1 ./internal/swarm -run '^(TestStaleWatchdogScanDecisions\|TestStaleWatchdogIgnoresNonInProgress\|TestStaleWatchdogTickerRunsAndStopsOnShutdown)$' -v` → 3/3 PASS; working+fresh kept, stale/owner-not-working/unknown-owner/unowned reclaimed, non-in_progress untouched, ticker exits on `Shutdown` |
| US3 Leader inbox idle wake | **PASS** | `go test -tags goolm -count=1 ./internal/tui2 -run '^(TestLeaderInboxIdleWakeBatchesReportsIntoOneDigestTurn\|TestLeaderInboxIdleWakeDoesNotFireWhileRunning\|TestLeaderInboxIdleWakeCancelSilenceUntilNextSubmit\|TestFormatLeaderInboxDigest)$' -v` + `./internal/tool -run '^TestLeaderInboxPushSignalsWakeCoalesced$'` → 5/5 PASS; cap-1 coalesced wake, exactly 1 batched digest, no wake while running, cancel silence + re-arm, consume-once |
| US4 Rejection 上限 | **PASS** | `go test -tags goolm -count=1 ./internal/tool -run '^(TestTeamReviewDecide_ParksAtRejectionCap\|TestTeamReviewGate_PerTaskApproveAndRework\|TestTeamReviewDecide_TaskIDWorksAfterOwnerShutdown\|TestTeamReviewDecide_ChangesNotifiesOwnerAndEmitsBoardEvent)$' -v` → 4/4 PASS; rejections 1–2 keep 3a rework, 3rd parks pending + `permanent_error=review_rejections_exceeded`, owner cleared, dependents blocked, leader notified once, further verdicts refused |
| US5 安全交付 | **PASS** | Worktree `.ggcode/worktrees/swarm-liveness`, branch `feat/swarm-liveness`, Ready PR #6151 with spec; main tree clean; no legacy TUI/WebUI/ACP/IM or go.mod/go.sum changes; all PR checks green |

Build gates: `go build -tags goolm ./...` OK; `go test -tags goolm -count=1 -p 1 -parallel 1` on the 22 CI-selected packages OK; `go vet -tags goolm` on swarm/tool/tui2/cmd/ggcode OK; pinned gofmt clean; goroutine gate only the two known pre-existing findings (`internal/auth/deveco_login.go`, `internal/tool/screen_ring.go`). Smoke log: `/tmp/swarm-liveness-smoke.txt` (binary `--version` OK, 15/15 focused tests PASS, no panic/fatal).

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T004
  T002 --> T004
  T003 --> T004
  T004 --> T008
  T004 --> T009
  T004 --> T013
  T005 --> T013
  T008 --> T010
  T009 --> T010
  T010 --> T011
  T011 --> T012
  T013 --> T014
  T014 --> T015
  T015 --> T016
  T006 --> T017
  T017 --> T018
  T018 --> T019
  T019 --> T020
  T007 --> T021
  T021 --> T022
  T022 --> T023
  T012 --> T024
  T016 --> T024
  T020 --> T024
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
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Files | Notes |
|---|---|---|---|
| Setup | T001–T003 | root | T002/T003 并行 |
| Foundational | T004–T007 | swarm/tool | 可并行 |
| US1 | T008–T012 | manager/idle_runner | 顺序 |
| US2 | T013–T016 | manager | T015 在 T014 后 |
| US3 | T017–T020 | tui2/tui2_open | T019 在 T018 后 |
| US4 | T021–T023 | team_review | T022 在 T021 后 |
| Polish | T024–T028 | docs/root | T024/T025 并行 |
| Delivery | T029–T031 | root | 串行 |
| Verification | T032–T033 | root | 串行 |

## Dependencies & Execution Order

- Setup → Foundational → US1/US2/US3/US4 → Polish → Delivery → Verification
- US1/US2 共享 reassign helper；US3/US4 独立
- Delivery/Verification 串行

## Parallel Example

```text
Task: T008 shutdown reassign
Task: T017 leader inbox idle wake
Task: T021 rejection cap
```

## Implementation Strategy

1. Reassign helper + stale ticker + wake channel
2. Shutdown/crash reassignment
3. Stale watchdog
4. Leader inbox idle wake
5. Rejection cap
6. Polish → Delivery → Verification

## Notes

- 常量 30m/3；不新增配置
- leader inbox 仍为进程内存
- PR 包含 `spec/swarm-liveness/`
