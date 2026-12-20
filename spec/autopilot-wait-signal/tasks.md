# Tasks: Autopilot 长等待路由（等待信号 + 一次性 cron）

**Input**: Design documents from `spec/autopilot-wait-signal/` (inside the delivery worktree)
**Prerequisites**: `spec.md`、`plan.md`

**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/autopilot-wait-signal`
**Branch**: `feat/autopilot-wait-signal`（base `origin/main`）
**Rule**: 所有命令在 worktree 根目录执行；Go 命令必须带 `-tags goolm`；不要修改主树。

## Format: `[ID] [P?] [Story] Description`

- **[P]**: 可并行执行（不同文件、无未完成依赖）
- **[Story]**: US1/US2/US3/US4
- Setup/Foundational/Polish/Delivery/Verification 阶段不带 Story 标签。

## Path Conventions

- Worktree 根：`/Volumes/new/ggai/ggcode/.ggcode/worktrees/autopilot-wait-signal`
- 规格目录：`spec/autopilot-wait-signal/`
- Agent：`internal/agent/`
- 工具：`internal/tool/`
- Cron：`internal/cron/`
- 文档：`docs/guide/modes.md`、`docs/design/agent-loop.md`

---

## Phase 1: Setup

**Purpose**: 确认 worktree、基线测试与格式工具

- [X] T001 Verify worktree/branch/base and spec presence: `git branch --show-current`, `git merge-base --is-ancestor origin/main HEAD`, `ls spec/autopilot-wait-signal` in `/Volumes/new/ggai/ggcode/.ggcode/worktrees/autopilot-wait-signal`
- [X] T002 [P] Run baseline tests: `go test -tags goolm ./internal/agent/... ./internal/tool/... ./internal/cron/...` in the worktree root
- [X] T003 [P] Confirm pinned gofmt works: `./scripts/dev/gofmt-pinned.sh -l ./internal/agent ./internal/tool ./internal/cron` in the worktree root

---

## Phase 2: Foundational

**Purpose**: 等待标记解析、cron 延迟解析、sleep hint 纯函数等共享基础

- [X] T004 Add `strategistWaitingMarker`, `strategistResult.Waiting`, marker strip helper, and `compactStrategistWaitReason` in `internal/agent/autopilot_strategist.go`
- [X] T005 [P] Add unit tests for waiting marker parsing, case-insensitivity, and reason compaction in `internal/agent/autopilot_wait_signal_test.go`
- [X] T006 Add `parseCronDelay(after string, afterSeconds *int) (time.Duration, error)` validation helper in `internal/tool/cron_tools.go`
- [X] T007 [P] Add table tests for delay parsing/validation in `internal/tool/cron_tools_test.go`
- [X] T008 Add pure `sleepCronHint(d time.Duration) string` helper (≥60s threshold) in `internal/tool/sleep.go`
- [X] T009 [P] Add boundary tests for `sleepCronHint` (59s/60s/0s) in `internal/tool/sleep_test.go`

**Checkpoint**: 标记解析、延迟解析、sleep hint 纯函数就绪

---

## Phase 3: User Story 1 - 策略师外部等待时干净停止 (Priority: P1) 🎯 MVP

**Goal**: 策略师输出 `<WAITING_FOR_EXTERNAL/>` 后，run 干净结束、goal 保留、只发一条简短 system 消息、不注入 guidance

**Independent Test**: mock provider 让主模型 text-only、策略师返回等待标记，确认策略师只调用 1 次、run 无错误、goal 仍在、消息正确

### Implementation for User Story 1

- [X] T010 [US1] Update the strategist system prompt with the “Waiting for external state” section (usage, format, restrictions, precedence, cron suggestion) in `internal/agent/autopilot_strategist.go`
- [X] T011 [US1] Implement the `result.Waiting` branch in `internal/agent/chat_response_processing.go`: retain goal, no guidance injection, one `[Strategist: waiting for external state - <reason>]` system event, clean `chatTurnFatal, nil` return
- [X] T012 [P] [US1] Add mock-provider end-to-end tests: single strategist call, goal retained, one message, no guidance injection, case-insensitive, complete precedence, second run resumes in `internal/agent/autopilot_wait_signal_test.go`
- [X] T013 [P] [US1] Add a prompt-content test asserting the strategist system prompt contains `<WAITING_FOR_EXTERNAL/>` and the usage rules in `internal/agent/autopilot_wait_signal_test.go`
- [X] T014 [US1] Run autopilot regression tests (including `TestAutopilotNoProgressNeverForceTerminates`) and fix any failures in the worktree root

**Checkpoint**: US1 可独立验收（等待信号正确终止）

---

## Phase 4: User Story 2 - 一次性 cron 支持简单延迟 (Priority: P1)

**Goal**: `cron_create` 支持 `after`/`after_seconds`，创建 durable 一次性延迟任务，并正确展示结果

**Independent Test**: `cron_create(one_shot=true, after="3m", prompt=...)` 创建非周期任务，NextFire ≈ now+3m，结果可读

### Implementation for User Story 2

- [X] T015 [US2] Update `CronCreateTool.Parameters()`: add `after`/`after_seconds`, remove `cron` from required, update descriptions/examples in `internal/tool/cron_tools.go`
- [X] T016 [US2] Implement the delay execution path in `CronCreateTool.Execute`: mutual exclusion/validation, `Scheduler.CreateOneShotAt`, `jsonContentWithNote` with durable/one-shot/next-fire note in `internal/tool/cron_tools.go`
- [X] T017 [P] [US2] Add creation/validation/conflict tests (`after`, `after_seconds`, after+cron, after+recurring, invalid/zero/>90d) in `internal/tool/cron_tools_test.go`
- [X] T018 [US2] Update `cronJobResultView` and `describeCronCreateResult` to summarize delayed one-shots (`CronExpr==""`, `NextFire!=""`) in `internal/tool/labels.go`
- [X] T019 [P] [US2] Add result-presentation tests for delayed one-shots in `internal/tool/labels_test.go`
- [X] T020 [US2] Run `go test -tags goolm ./internal/tool/...` (cron-focused) and fix regressions in the worktree root

**Checkpoint**: US2 可独立验收（延迟 cron 创建与展示）

---

## Phase 5: User Story 3 - sleep 工具引导长等待改用一次性 cron (Priority: P1)

**Goal**: sleep 描述/参数与 ≥60s 结果引导模型使用 `cron_create after=...`，<60s 不提示

**Independent Test**: 检查描述与 `sleepCronHint` 边界；≥60s 结果包含 cron 示例，<60s 不含

### Implementation for User Story 3

- [X] T021 [US3] Update `SleepTool.Description()` and parameter descriptions with the 60s rule, `cron_create after="3m"` example, no-chained-sleeps rule, 180s cap, start_command/wait_command guidance in `internal/tool/sleep.go`
- [X] T022 [US3] Append `sleepCronHint` to successful sleep results (≥60s only) and update over-limit error messages to mention `after` in `internal/tool/sleep.go`
- [X] T023 [P] [US3] Update/extend `internal/tool/sleep_test.go`: description keywords, hint boundaries, 0s/100ms no hint, over-limit mentions `after`
- [X] T024 [US3] Run `go test -tags goolm ./internal/tool -run 'Sleep'` and fix regressions in the worktree root

**Checkpoint**: US3 可独立验收（sleep 引导生效）

---

## Phase 6: User Story 4 - 无行为回归 (Priority: P2)

**Goal**: `<GOAL_ACHIEVED/>`、普通 guidance、现有 cron 表达式路径、sleep 边界全部保持

**Independent Test**: 运行现有 autopilot/cron/sleep 测试与新增回归测试，全部通过

### Implementation for User Story 4

- [X] T025 [US4] Run the focused regression suite (autopilot no-progress/complete/guidance, cron expression paths, sleep boundaries) and fix any failures in the worktree root
- [X] T026 [US4] Add/verify completion and normal-guidance regression tests in `internal/agent/autopilot_wait_signal_test.go` (goal cleared on complete; guidance still injected on normal path)

**Checkpoint**: US4 可独立验收（无回归）

---

## Phase 7: Polish

**Purpose**: 文档、格式、静态检查、残留检查

- [X] T027 [P] Update strategist stop conditions with the waiting signal in `docs/guide/modes.md`
- [X] T028 [P] Update the autopilot/strategist section with the waiting signal and one-shot cron routing in `docs/design/agent-loop.md`
- [X] T029 [P] Run pinned gofmt on all changed files via `./scripts/dev/gofmt-pinned.sh -w` in the worktree root
- [X] T030 Run `go vet -tags goolm ./internal/agent/... ./internal/tool/... ./internal/cron/...` and fix findings
- [X] T031 Run `go build -tags goolm ./...` and the full affected test suite `go test -tags goolm ./internal/agent/... ./internal/tool/... ./internal/cron/...`
- [X] T032 Residual checks: `rg -n "WAITING_FOR_EXTERNAL|after_seconds|sleepCronHint"`, `git diff --check`, `go.mod`/`go.sum` unchanged, main tree untouched

---

## Phase 8: Delivery (worktree + PR)

**Purpose**: 提交、推送并创建包含 spec 的 Ready PR

- [X] T033 Verify the main tree is untouched: `git -C /Volumes/new/ggai/ggcode status --short` shows no files for this feature
- [X] T034 Commit in the worktree with explicit paths only (agent/tool code + tests + docs + `spec/autopilot-wait-signal/`), using a conventional message such as `feat(autopilot): add external-wait signal and one-shot cron delay`
- [X] T035 Push `feat/autopilot-wait-signal` and create a Ready PR (check `gh pr list --head ...` first; `gh pr create --base main --head feat/autopilot-wait-signal --title ... --body-file ...`); include summary, behavior, test plan, and spec path; return the PR URL

---

## Phase 9: Verification

<!-- verification_scope: build+ui -->

**Purpose**: 构建、场景冒烟与 UI 行为验证

- [X] T036 Build and test: `go build -tags goolm ./...` and `go test -tags goolm ./internal/agent/... ./internal/tool/... ./internal/cron/...` in the worktree root; optionally `make verify-ci`; fix any failures
- [X] T037 Deploy/smoke: build the binary (`go build -tags goolm -o /tmp/ggcode-autopilot-wait ./cmd/ggcode`), run `--version`, and run the focused autopilot wait-signal + cron delay scenario tests as deploy evidence; capture outputs to `/tmp/autopilot-wait-smoke.txt`
- [X] T038 Run UI verification for User Story 1–4 scenarios: waiting signal ends a mock autopilot run after one strategist call with goal retained and one message; `cron_create after="3m"` creates a durable one-shot with readable result; sleep ≥60s hint vs <60s no hint; existing regressions pass; PR exists from the dedicated worktree/branch. Record pass/fail per story in `spec/autopilot-wait-signal/tasks.md`

### T038 Verification Results (2026-12-20)

| User Story | Result | Evidence (worktree, `-tags goolm`) |
|---|---|---|
| US1 策略师等待信号 | PASS | `go test -count=1 ./internal/agent -run '^(TestStrategistWaitMarkerParsing\|TestCompactStrategistWaitReason\|TestStripStrategistWaitingMarker\|TestAutopilotWaitSignalEndsRunOnce\|TestAutopilotWaitSignalEmptyReasonUsesGenericText\|TestAutopilotWaitSignalCaseInsensitiveEndToEnd\|TestAutopilotWaitSignalCompletePrecedenceEndToEnd\|TestAutopilotWaitSignalRetainedGoalResumesNextRun\|TestAutopilotNormalGuidanceStillInjected\|TestStrategistPromptDocumentsWaitingSignal\|TestAutopilotNoProgressNeverForceTerminates)$' -v` — 11/11 top-level tests PASS (attempt 1; Phase 2 final pass PASS) |
| US2 一次性 cron 延迟 | PASS | `go test -count=1 ./internal/tool -run '^(TestParseCronDelay\|TestParseCronDelayAfterSecondsOverflowGuard\|TestCronCreateTool_AfterCreatesDurableOneShot\|TestCronCreateTool_AfterSecondsCreatesDurableOneShot\|TestCronCreateTool_DelayConflicts\|TestCronCreateTool_ParametersDocumentDelay\|TestDescribeCronCreateResultDelayedOneShot\|TestDescribeCronCreateResultCronExpressionUnchanged\|TestDescribeCronCreateResultDelayedRequiresNextFire\|TestCronCreateOneShotSelfDeletes)$' -v` — 10/10 PASS (attempt 2 after overflow-guard fix; Phase 2 final pass PASS) |
| US3 sleep 引导 | PASS | `go test -count=1 ./internal/tool -run '^(TestSleep_Basic\|TestSleep_WithMilliseconds\|TestSleep_ExceedsMax\|TestSleep_NegativeSeconds\|TestSleepToolDescriptionClarifiesDelayUse\|TestSleep_ContextCancellation\|TestSleepCronHintBoundaries\|TestSleepToolDescriptionMentions60sRule\|TestSleep_ShortSleepHasNoCronHint\|TestSleep_OverLimitMentionsAfter)$' -v` — 10/10 PASS (attempt 1; Phase 2 final pass PASS) |
| US4 无回归与交付 | PASS | Full `./internal/agent/... ./internal/tool/... ./internal/cron/...` suite green; no-progress/complete/guidance + cron-expression + sleep-boundary focused tests PASS; PR #6134 OPEN/Ready/base `main`/head `feat/autopilot-wait-signal` @ `89cf3354d` with `spec/autopilot-wait-signal/{spec,plan,tasks}.md`; main tree clean; dedicated worktree present (Phase 2 final pass PASS) |

Build/smoke evidence:

- `go build -tags goolm ./...` PASS; `go vet -tags goolm ./internal/agent/... ./internal/tool/... ./internal/cron/...` PASS; pinned gofmt clean.
- Binary `/tmp/ggcode-autopilot-wait --version` → `dev`; scenario smoke captured at `/tmp/autopilot-wait-smoke.txt`.
- Per-story fix: `internal/tool/cron_tools.go` + `cron_tools_test.go` now bound `after_seconds` before multiplying by `time.Second`, closing a 64-bit overflow that could turn a >90-day value into a small positive delay; commit `89cf3354d` pushed to the PR branch.
- Phase 2 final pass: all four stories re-verified with no fixes — PASS (authoritative).
- Caveats (environmental, not feature regressions): local `make verify-ci` under darwin + `CGO_ENABLED=0` fails `go vet` on pre-existing `internal/tool/desktop_ax_live_common_test.go` (`bgLivePermissionOK` is only defined in darwin+cgo/linux/windows test files) — reproducible on `origin/main` 02801461b and unrelated to this feature; one full-suite run hit the real-cursor flake `TestNativeCommandMoveIsHandledWhenPermitted`, which passed on rerun.

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T004
  T002 --> T004
  T003 --> T004
  T004 --> T005
  T004 --> T010
  T004 --> T011
  T006 --> T007
  T006 --> T016
  T008 --> T009
  T008 --> T022
  T010 --> T011
  T011 --> T012
  T011 --> T013
  T012 --> T014
  T013 --> T014
  T015 --> T016
  T016 --> T017
  T016 --> T018
  T018 --> T019
  T017 --> T020
  T019 --> T020
  T021 --> T022
  T022 --> T023
  T023 --> T024
  T014 --> T025
  T020 --> T025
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
  T035 --> T036
  T036 --> T037
  T037 --> T038
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Required Files | Execution Notes |
|---|---|---|---|
| Setup | T001–T003 | worktree root | T002/T003 可在 T001 后并行 |
| Foundational | T004–T009 | `internal/agent/autopilot_strategist.go`, `internal/tool/cron_tools.go`, `internal/tool/sleep.go` | T005/T007/T009 可在对应 helper 后并行 |
| US1 | T010–T014 | `internal/agent/autopilot_strategist.go`, `chat_response_processing.go`, tests | T012/T013 在 T011 后并行 |
| US2 | T015–T020 | `internal/tool/cron_tools.go`, `labels.go`, tests | T017/T019 可并行；T020 最后 |
| US3 | T021–T024 | `internal/tool/sleep.go`, `sleep_test.go` | T023 在 T022 后 |
| US4 | T025–T026 | `internal/agent/autopilot_wait_signal_test.go` | T026 在 T025 后 |
| Polish | T027–T032 | docs + worktree root | T027/T028/T029 可并行；T030–T032 收尾 |
| Delivery | T033–T035 | worktree root | 严格串行：主树检查 → commit → push/PR |
| Verification | T036–T038 | worktree root | 严格串行：build/test → smoke → UI verify |

## Dependencies & Execution Order

### Phase Dependencies

- **Setup (Phase 1)**: 无依赖
- **Foundational (Phase 2)**: 依赖 Setup；阻塞所有故事
- **US1/US2/US3 (Phase 3–5)**: 依赖 Foundational，可并行
- **US4 (Phase 6)**: 依赖 US1–US3 完成后运行回归
- **Polish (Phase 7)**: 依赖所有故事
- **Delivery (Phase 8)**: 依赖 Polish
- **Verification (Phase 9)**: 依赖 Delivery，严格串行

### User Story Dependencies

- **US1**: 无其他故事依赖
- **US2**: 无其他故事依赖
- **US3**: 无其他故事依赖
- **US4**: 依赖 US1/US2/US3 的实现完成（回归验证）

### Within Each User Story

- 先实现生产代码，再补测试
- 同文件任务按 ID 顺序执行
- 每个故事完成后运行对应包测试

## Parallel Example

US1 的测试可并行编写：

```text
Task: T012 mock-provider end-to-end tests
Task: T013 strategist prompt-content test
```

US2 的测试可并行编写：

```text
Task: T017 cron delay creation/validation tests
Task: T019 delayed one-shot result presentation tests
```

## Implementation Strategy

1. Setup + Foundational → 解析与纯函数就绪
2. US1 + US2 + US3 → 三个 P1 机制并行/顺序实现
3. US4 → 回归锁定
4. Polish → 文档/格式/静态检查
5. Delivery → worktree commit、push、Ready PR
6. Verification → build/test + scenario smoke + UI verification

## Notes

- 所有改动只允许出现在 worktree；主树不得产生本特性文件
- 不修改 `go.mod`/`go.sum`、`<GOAL_ACHIEVED/>` 行为、cron 表达式路径、sleep 180s 硬上限
- 等待路径不注入完整 goal/guidance；只发一条简短 system 消息
- PR 必须包含 `spec/autopilot-wait-signal/`（spec.md/plan.md/tasks.md）
