# Implementation Plan: Swarm 评审门禁（Workstream 3a）

**Input**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/swarm-review-gate/spec/swarm-review-gate/spec.md`

## Summary

把 swarm 评审从“事后检查”改为门禁：`internal/task` 增加 `pending_review`/`changes_requested`/`approved`；teammate 成功交付进入 `pending_review`；依赖只对 `approved`/历史 `completed` 放行；`team_review_digest` 按任务列待评审队列；`team_review_decide` 支持 `task_id`，approve 记录审计并转 `approved`，changes/reject 回到 rework 并保留 owner；`swarm_task_complete` 按 actor/owner/status 校验；空结果不进入评审；持久化保留新状态。3b 再处理重分配、stale watchdog、leader inbox 空闲唤醒。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm`）
**Primary Dependencies**: `internal/task`、`internal/swarm`、`internal/tool`、`internal/agentruntime/prompt.go`、`cmd/ggcode`（tool registration unchanged）
**State Management**: N/A
**Storage**: `board.json` 通过 `task.SnapshotJSON`/`RestoreJSON` 持久化；新状态只增加字符串值，无 schema 版本升级
**Testing**: Go `testing`；`go test -tags goolm ./internal/task/... ./internal/swarm/... ./internal/tool/... ./internal/agentruntime/...`；`make verify-ci`
**Target Platform**: TUI2/tools/swarm；legacy TUI 不改
**Constraints**: 不改 `go.mod`；不新增 CLI flag；历史 `completed` 兼容；所有改动仅在 worktree

## Project Structure

```text
internal/task/
├── manager.go          # 新状态、ValidStatuses、Digest 统计/排序
└── manager_test.go     # 状态/持久化测试

internal/swarm/
├── idle_runner.go      # 完成→pending_review、空结果、依赖 approved、done summary
├── board_persist.go    # 新状态持久化/load 行为
├── manager.go          # done summary sink 复用（不改 3b 重分配）
└── *_test.go           # 状态机/依赖/持久化测试

internal/tool/
├── team_review.go      # 按任务 digest/decide、task_id、审计 metadata、rework
├── swarm_task_tools.go # task_complete actor/owner/status 校验
└── *_test.go

internal/agentruntime/prompt.go # delivery/acceptance/review 文案
docs/guide/multi-agent-modes.md # 状态机/评审流程
```

**Structure Decision**: 沿用现有包；状态机在 `internal/task`，swarm 负责生命周期转换，tool 负责 leader/worker 接口。避免引入新包。

## Complexity Tracking

| 关注点 | 处理 | 理由 |
|---|---|---|
| 新状态兼容 | 保留 `completed` 作为 approved 兼容 | 旧 board 不迁移也能放行依赖 |
| 空结果 | 不进入 pending_review，走失败/重试 | 避免“空交付”解锁评审 |
| 评审按任务 | decide 增加 `task_id`，保留 teammate_id 兼容 | 修复 latest-only 与误 approve |
| rework owner | 状态 `pending` + metadata `review_state=changes_requested`，保留 owner | 现有 poller 只 claim pending，rework 可继续 |
| 持久化 | 新状态字符串直接落盘；load 只回滚 in_progress | 最小 schema 变更 |

## Research & Decisions

### R-001: 状态模型
- **Decision**: `StatusPendingReview="pending_review"`, `StatusChangesRequested="changes_requested"`, `StatusApproved="approved"`；`ValidStatuses` 包含；`completed` 视为历史 approved。
- **Rationale**: 显式状态才能门禁依赖与审计；completed 兼容旧 board。
- **Alternatives**: 只用 metadata 不改 status —— 否决（依赖/查询/持久化分散）。

### R-002: 完成转换
- **Decision**: idle_runner 的 board/direct 完成路径 `in_progress/pending → pending_review`；结果归档；done summary 标注 pending review。
- **Rationale**: 交付不等于接受；依赖必须等待 approved。
- **Alternatives**: 保留 completed + metadata review —— 否决（依赖仍会放行）。

### R-003: 空结果
- **Decision**: `strings.TrimSpace(result)==""` 时按失败/重试路径处理（回 pending 或 retry metadata），不进入 pending_review。
- **Rationale**: 空交付不应占用评审队列或解锁下游。

### R-004: 依赖门禁
- **Decision**: `allBlockersComplete` 只接受 `approved`/`completed`；`pending_review`/`changes_requested`/`permanent_error` 阻塞。
- **Rationale**: 评审门禁的核心。
- **Alternatives**: 只对 changes_requested 阻塞 —— 否决（pending_review 仍会放行）。

### R-005: Review digest/decide
- **Decision**: digest 按任务列 `pending_review`（task_id/owner/subject/result/VERIFIED）；decide 增加可选 `task_id`；有 task_id 时不要求 live teammate；approve 只接受 pending_review，写 `reviewed_by`/`reviewed_at` → approved；changes/reject 需 note，写 `review_state=changes_requested`、`review_rejections`，状态回 pending，保留 owner，note 入 inbox；emit board updated。
- **Rationale**: 按任务评审、可审计、可 rework；修复 latest-only 与 approve 无效。
- **Alternatives**: 继续 latest-only —— 否决（多任务无法分别评审）。

### R-006: task_complete actor 校验
- **Decision**: 用 `util.ActorFromContext(ctx)` 判断：`tm-*` actor 只能完成自己拥有的 in_progress → pending_review；leader/main（无 tm actor）可把 pending/in_progress → approved；已终态/pending_review 报错。
- **Rationale**: 防止 teammate 完成他人任务/绕过评审；leader 保留显式接受路径。

### R-007: 持久化
- **Decision**: 新状态通过 `SnapshotJSON` 落盘；`loadTeamBoard` 只回滚 in_progress；pending_review/changes_requested/approved 保留。
- **Rationale**: 重启不丢评审队列。
- **Alternatives**: 把所有非终态回滚 —— 否决（丢失评审上下文）。

### R-008: 通知与 prompt
- **Decision**: done summary 在 pending_review 时包含 “pending review” + task_id，复用现有 leader inbox/done sink；prompt/docs 更新 delivery vs acceptance、task_id 评审、rework owner。
- **Rationale**: Leader 知道有待评审；teammate 知道 rework 归属。

### R-009: 范围
- **Decision**: 3a 不含 teammate shutdown 重分配、stale in_progress watchdog、leader inbox 空闲唤醒、硬性 rejection 上限；这些归 3b。
- **Rationale**: 保持 PR 可控；状态机先落地。

## Data Model

- `TaskStatus`: `pending` / `in_progress` / `pending_review` / `changes_requested` / `approved` / `completed`（legacy）。
- `Task.Metadata` 新键：`review_state`（`changes_requested`）、`review_rejections`（int string）、`reviewed_by`、`reviewed_at`、`review_note`。
- `BlockedBy` 语义：仅 approved/completed 满足。
- Board JSON：状态字符串直接持久化；无 schema 版本变更。

## Contracts & Interfaces

- `task.ValidStatuses()` 包含新状态；`Digest` 统计 pending_review。
- idle_runner：成功 → pending_review；空结果 → 失败/重试；done summary 标注。
- `team_review_digest`：按任务 pending_review 队列。
- `team_review_decide`：`task_id` 可选；approve/reject 语义如上；board updated 事件。
- `swarm_task_complete`：actor/owner/status 校验；teammate → pending_review；leader → approved。
- `allBlockersComplete`：approved/completed only。
- 交付：worktree/branch/PR；主树干净。

## Test Contract

- `go test -tags goolm ./internal/task/... ./internal/swarm/... ./internal/tool/... ./internal/agentruntime/...`
- 覆盖：状态转换、依赖、空结果、review digest/decide task_id、approve 审计、rework owner/rejections、task_complete actor/owner、持久化 load、permanent_error 清除。
- `make verify-ci` 通过；pinned gofmt 干净。
