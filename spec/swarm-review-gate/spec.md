# Feature Specification: Swarm 评审门禁（Workstream 3a）

**Created**: 2026-12-20
**Status**: Draft
**Input**: 主代理/子代理交互 review 的 Workstream 3（Swarm review gate）；只关注 TUI2/工具层，不处理 legacy Bubble Tea TUI；重分配/陈旧任务 watchdog/leader inbox 空闲唤醒归入 3b。

## Overview

当前 swarm 的“评审”是事后检查，不是门禁：teammate 成功执行后直接把任务置为 `completed`，依赖任务在 `completed` 上放行，`team_review_decide approve` 只是把已经 `completed` 的任务再写一次；`team_review_digest` 只看每个 teammate 的最新输出，无法按任务评审；reject 只把最新任务重置为 `pending`，没有评审状态、拒绝计数或稳定的 owner 归属。结果是未评审的交付可以解锁下游，评审通过/拒绝没有可审计的状态。

本特性把评审变成真正的门禁：worker 交付进入 `pending_review`；依赖只对 `approved`（或历史 `completed`）放行；review 队列按任务列出；approve 记录 reviewer/time 并转为 `approved`；changes/reject 进入 rework（保留 owner、发送 note、递增 `review_rejections`），依赖继续阻塞；空结果不得进入评审；`swarm_task_complete` 校验 actor/owner/status。范围：`internal/task`、`internal/swarm`、`internal/tool`、prompt/docs；不改 legacy TUI。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Worker 交付进入待评审，不自动完成 (Priority: P1)

teammate 完成任务后，任务进入 `pending_review`，而不是 `completed`；依赖该任务的下游任务保持阻塞。

**Acceptance Scenarios**:
1. **Given** teammate 成功执行 board task，**Then** 状态 `in_progress → pending_review`，结果归档，done summary 标明待评审。
2. **Given** direct-inbox board task 成功，**Then** 同样进入 `pending_review`。
3. **Given** 依赖该任务的下游任务，**Then** 在 `pending_review`/`changes_requested` 下不启动。
4. **Given** 历史 board 中已有 `completed`，**Then** 视为已通过（兼容），不阻塞依赖。

### User Story 2 - 按任务评审，approve/reject 有状态与审计 (Priority: P1)

Leader 通过 `team_review_digest` 看到按任务的待评审队列；`team_review_decide` 支持 `task_id`，approve 记录 reviewer/time，reject/changes 进入 rework 并保留 owner。

**Acceptance Scenarios**:
1. **Given** 多个 `pending_review` 任务，**Then** digest 按任务列出 task_id、owner、subject、结果摘要与 VERIFIED 标记。
2. **Given** approve + task_id，**Then** 任务 `pending_review → approved`，metadata 记录 `reviewed_by`/`reviewed_at`，依赖放行。
3. **Given** changes/reject + note + task_id，**Then** 任务回到可 rework 状态（pending + `review_state=changes_requested`），owner 保持原 teammate，`review_rejections` +1，note 进入 teammate inbox。
4. **Given** 已 shutdown 的 teammate 的 pending_review 任务，**Then** leader 仍可按 task_id 评审（不要求 live member）。
5. **Given** approve/reject，**Then** 发出 board updated 事件，面板可刷新。

### User Story 3 - 依赖、重试与永久错误 (Priority: P1)

依赖只对 `approved`/历史 `completed` 放行；rework 成功后清除 `permanent_error`；空结果不进入评审。

**Acceptance Scenarios**:
1. **Given** blocker `pending_review`/`changes_requested`/`permanent_error`，**Then** `allBlockersComplete` 返回 false。
2. **Given** blocker `approved` 或历史 `completed`，**Then** 放行。
3. **Given** worker 返回空结果，**Then** 不进入 `pending_review`，按 transient/失败路径回到 pending 并记录原因。
4. **Given** rework 后 approve，**Then** `permanent_error` 被清除，后续依赖可放行。

### User Story 4 - task_complete 校验与通知 (Priority: P2)

`swarm_task_complete` 按 actor/owner/status 校验；teammate 完成进入 pending_review，leader/main 完成可直接 approved；评审待处理通知通过 done summary/leader inbox 传递。

**Acceptance Scenarios**:
1. **Given** teammate actor `tm-*` 完成自己的 in_progress 任务，**Then** → pending_review。
2. **Given** teammate 完成他人任务或非 in_progress 任务，**Then** 明确错误。
3. **Given** leader/main 完成 pending/in_progress 任务，**Then** → approved（显式接受）。
4. **Given** 任务已 approved/completed/pending_review，**Then** 再次 complete 报错。
5. **Given** 进入 pending_review，**Then** done summary 含 “pending review” 与 task_id，进入 leader inbox。

### User Story 5 - 安全交付（工程约束）(Priority: P2)

独立 worktree + 分支 + Ready PR，包含 spec；主树不产生代码改动。

## Requirements *(mandatory)*

- **FR-001**: `internal/task` 新增状态 `pending_review`、`changes_requested`、`approved`；保留 `completed` 作为历史/显式通过兼容。
- **FR-002**: teammate 成功完成 board task 必须进入 `pending_review`，不得直接 `completed`；direct-inbox 路径同样。
- **FR-003**: 空结果不得进入 `pending_review`；按失败/重试路径处理并记录原因。
- **FR-004**: `allBlockersComplete` 只接受 `approved` 或历史 `completed`；`pending_review`/`changes_requested`/`permanent_error` 阻塞。
- **FR-005**: `team_review_digest` 改为按任务列 `pending_review`（含 task_id/owner/subject/result/VERIFIED）；无待评审时明确提示。
- **FR-006**: `team_review_decide` 新增可选 `task_id`；提供 task_id 时不要求 live teammate；approve 仅接受 `pending_review`，记录 `reviewed_by`/`reviewed_at` 并转为 `approved`。
- **FR-007**: changes/reject 必须有 note；任务回到 `pending` + `review_state=changes_requested`，保留原 owner，`review_rejections` +1，note 进入 teammate inbox；不得重置为无 owner 的 pending。
- **FR-008**: approve 成功后清除 `permanent_error`；rework 期间依赖保持阻塞。
- **FR-009**: `swarm_task_complete` 按 actor 校验：`tm-*` 只能完成自己拥有的 `in_progress` 任务 → `pending_review`；leader/main 可将 pending/in_progress → `approved`；已终态/待评审报错。
- **FR-010**: done summary 在进入 pending_review 时标明 “pending review” 与 task_id，并通过现有 leader inbox/done sink 传递。
- **FR-011**: board 持久化必须保存新状态；load 只回滚 `in_progress`，`pending_review`/`changes_requested`/`approved` 保留。
- **FR-012**: prompt/docs 更新：delivery vs acceptance、pending_review/approved、按 task_id 评审、rework owner。
- **FR-013**: 测试覆盖状态机、依赖、review digest/decide、task_complete actor/owner、空结果、permanent_error 清除、持久化。
- **FR-014**: 交付 `.ggcode/worktrees/swarm-review-gate` + `feat/swarm-review-gate` + 包含 spec 的 Ready PR；主树干净。

## Success Criteria

- **SC-001**: teammate 成功交付 100% 进入 pending_review，0% 直接 completed。
- **SC-002**: 依赖在 pending_review/changes_requested 下 100% 不启动；approved/completed 下放行。
- **SC-003**: digest 100% 按任务列出 pending_review；approve/reject 100% 有状态与审计 metadata。
- **SC-004**: 空结果 0% 进入 pending_review；permanent_error 在 approve 后 100% 清除。
- **SC-005**: task_complete actor/owner/status 违规 100% 报错。
- **SC-006**: 现有测试全绿；build/vet/verify-ci 通过；PR 含 spec，主树干净。

## Assumptions

- 历史 `completed` 等价于已通过，避免破坏旧 board。
- 本 PR 不引入硬性 rejection 上限；只记录 `review_rejections`，3b 再决定 park/limit。
- 重分配（teammate shutdown）、stale in_progress watchdog、leader inbox 空闲唤醒归入 3b。
- 不新增 CLI flag/配置；评审门禁默认启用。
- 不改 legacy TUI；TUI2 的面板通过 board updated 事件刷新。

## Open Questions

- 无阻塞性问题：状态机、依赖门禁、按任务评审、rework owner、空结果与兼容策略均已确认。
