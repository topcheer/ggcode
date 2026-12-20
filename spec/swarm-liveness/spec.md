# Feature Specification: Swarm 存活性与重分配（Workstream 3b）

**Created**: 2026-12-20
**Status**: Draft
**Input**: Workstream 3 的剩余闭环：teammate 退出/崩溃重分配、陈旧 in_progress watchdog、leader inbox 空闲唤醒、rejection 上限；只关注 TUI2/共享运行时，不改 legacy TUI。

## Overview

3a 让评审成为门禁，但仍有存活性问题：teammate shutdown/crash 后，绑定给它的 `pending`/`in_progress`/`changes_requested` 任务可能永久不可 claim；`in_progress` 任务没有 stale watchdog，hung agent 会永久占住任务；leader inbox 只有 turn-start 注入，空闲 leader 不会被唤醒；reject 可以无限循环。本特性补齐：退出/崩溃时重分配任务、周期性 stale 回收、leader inbox idle wake、rejection 上限 park。范围 `internal/swarm`、`internal/tool`、`internal/tui2`、`cmd/ggcode`；不改 legacy TUI。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Teammate 退出/崩溃重分配 (Priority: P1)

teammate shutdown 或 panic/crash 后，归它所有的 `pending`/`in_progress`/不需要评审的 rework 任务回到可 claim 的 pending 并清空 owner；`pending_review` 留给 leader 评审；leader 收到通知。

**Acceptance Scenarios**:
1. **Given** teammate 有 in_progress 任务，**When** shutdown，**Then** 任务 → pending、owner 清空、metadata 记录 `reassigned_from`/`reassigned_at`/`reassign_reason`。
2. **Given** teammate 有 pending 且 owner 是它的任务，**When** shutdown/crash，**Then** 同样可被其他 teammate claim。
3. **Given** teammate 有 pending_review 任务，**Then** 保持 pending_review，leader 仍可评审。
4. **Given** reassignment，**Then** leader 收到通知（done summary/leader inbox sink）。
5. **Given** 任务 owner 不是该 teammate，**Then** 不修改。

### User Story 2 - Stale in_progress watchdog (Priority: P1)

周期性回收 stale `in_progress` 任务：owner 不是 working 或任务超过默认 30 分钟未更新时，回 pending、清空 owner、记录 reason、通知 leader；新鲜且 owner 在工作的任务不受影响。

**Acceptance Scenarios**:
1. **Given** in_progress 任务超过 30 分钟未更新，**Then** 回收为 pending。
2. **Given** owner teammate 已 idle/shutting_down，**Then** 立即回收（即使未到 30 分钟）。
3. **Given** owner 正在 working 且任务新鲜，**Then** 不回收。
4. **Given** 回收，**Then** metadata `reassign_reason=stale_in_progress`，leader 通知。
5. **Given** pending_review/approved，**Then** 不回收。

### User Story 3 - Leader inbox 空闲唤醒 (Priority: P1)

worker 调用 `report_to_leader` 或 done summary 进入 leader inbox 时，如果 TUI2 父代理空闲，自动唤醒一次并注入 digest；运行中由 turn-start feed 注入；consume-once。

**Acceptance Scenarios**:
1. **Given** 父代理空闲且 leader inbox 收到 Push，**Then** TUI2 发起一次 digest turn。
2. **Given** 多条报告，**Then** 合并为一条 digest。
3. **Given** 父代理运行中，**Then** 不空闲唤醒，turn-start feed 注入。
4. **Given** 唤醒/手动 drain，**Then** 报告不重复注入。
5. **Given** 取消流程，**Then** 不产生额外唤醒。

### User Story 4 - Rejection 上限 (Priority: P2)

同一任务 review reject/changes 次数达到 3 次时，park 为 `pending` + `permanent_error=review_rejections_exceeded`，通知 leader，不再无限 rework。

**Acceptance Scenarios**:
1. **Given** `review_rejections` 达到 3，**When** 再次 reject/changes，**Then** 任务 park，依赖保持阻塞，leader 收到通知。
2. **Given** 未达上限，**Then** 原 rework 流程不变。
3. **Given** leader approve，**Then** 清除 `permanent_error`（沿用 3a）。

### User Story 5 - 安全交付 (Priority: P2)

独立 worktree + 分支 + Ready PR，包含 spec；主树干净。

## Requirements *(mandatory)*

- **FR-001**: `ShutdownTeammate` 必须重分配该 teammate 拥有的 `pending`/`in_progress`/`changes_requested` 任务：状态 pending、owner 清空、metadata 记录 reassigned_*；`pending_review` 保留。
- **FR-002**: panic/crash 路径必须执行同样的重分配（或调用同一 helper）。
- **FR-003**: 重分配后必须通知 leader（复用 done sink/leader inbox），且 emit board updated。
- **FR-004**: 周期性 stale watchdog：`in_progress` 任务在 owner 非 working 或 `UpdatedAt` 超过 30 分钟时回收为 pending、清空 owner、metadata `reassign_reason=stale_in_progress`、通知 leader。
- **FR-005**: watchdog 不得回收 owner 正在 working 且新鲜的任务；不得回收 pending_review/approved/completed。
- **FR-006**: `LeaderInboxStore` 增加容量 1 的 wake 信号（Push 时非阻塞 signal）；TUI2 增加 idle wake，UI 线程安全、运行中不唤醒、consume-once、取消抑制。
- **FR-007**: leader inbox idle wake 的 digest 包含 From/Kind/Summary/Content（截断），多条合并。
- **FR-008**: reject/changes 在 `review_rejections >= 3` 时 park 为 pending + `permanent_error=review_rejections_exceeded`，通知 leader；未达上限保持 3a rework。
- **FR-009**: 默认 stale timeout 30 分钟、rejection 上限 3；本特性不新增 CLI flag/配置（常量 + 文档）。
- **FR-010**: 不改 legacy TUI/WebUI/ACP/IM；所有通知走 TUI2 + 共享运行时。
- **FR-011**: 测试覆盖 shutdown/crash 重分配、stale 新鲜/非 fresh/owner idle、leader inbox wake 单次/批量/运行中/consume-once、rejection 上限、board 持久化。
- **FR-012**: 交付 `.ggcode/worktrees/swarm-liveness` + `feat/swarm-liveness` + 包含 spec 的 Ready PR；主树干净。

## Success Criteria

- **SC-001**: shutdown/crash 后，绑定任务 100% 可被重新 claim（pending_review 除外），0 个永久不可 claim。
- **SC-002**: stale in_progress 在超时/owner 非 working 后 100% 回收；working+fresh 0 误回收。
- **SC-003**: leader inbox Push 在空闲 TUI2 下 5 秒内唤醒且仅 1 次 digest；运行中 0 次 idle wake；consume-once。
- **SC-004**: 第 3 次 rejection 后任务 100% park，依赖阻塞，leader 通知。
- **SC-005**: 现有测试全绿；build/vet/verify-ci 通过；PR 含 spec，主树干净。

## Assumptions

- stale timeout/rejection cap 使用常量（30m/3），不加配置；后续需要再加。
- leader inbox 仍为进程内存、session 作用域。
- 重分配只处理 board task；ad-hoc inbox 消息不重放。
- watchdog 在 swarm manager 生命周期内运行；进程退出后依赖重启 load（in_progress 已回滚）。
- 不改 legacy TUI/WebUI/ACP/IM。

## Open Questions

- 无阻塞性问题：重分配范围、stale 阈值、wake 语义、rejection 上限均已确认。
