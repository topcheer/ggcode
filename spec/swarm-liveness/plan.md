# Implementation Plan: Swarm 存活性与重分配（Workstream 3b）

**Input**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/swarm-liveness/spec/swarm-liveness/spec.md`

## Summary

补齐 swarm 存活性：teammate shutdown/crash 时重分配其拥有的任务；周期性 stale `in_progress` watchdog；`LeaderInboxStore` wake 信号 + TUI2 空闲唤醒；rejection 达到 3 次时 park 并通知 leader。范围 `internal/swarm`、`internal/tool`、`internal/tui2`、`cmd/ggcode`；不改 legacy TUI。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm`）
**Primary Dependencies**: `internal/swarm`、`internal/tool`、`internal/tui2`、`cmd/ggcode/tui2_open.go`、`internal/task`
**State Management**: N/A（进程内 ticker/wake）
**Storage**: board.json 通过现有 SnapshotJSON；新增 metadata 键
**Testing**: Go `testing`；`go test -tags goolm ./internal/swarm/... ./internal/tool/... ./internal/tui2/... ./cmd/ggcode/...`；`make verify-ci`
**Target Platform**: TUI2 + shared runtime；legacy TUI/WebUI/ACP/IM 不改
**Constraints**: 不新增 CLI flag/配置；常量 30m/3；所有改动仅在 worktree

## Project Structure

```text
internal/swarm/
├── manager.go          # ReassignTeammateTasks、stale watchdog 生命周期
├── idle_runner.go      # panic/crash 调用重分配；rework owner
├── board_persist.go    # 新 metadata 持久化（复用）
└── *_test.go

internal/tool/
├── leader_inbox.go     # WakeCh + Push signal
├── team_review.go      # rejection 上限 park + notify
└── *_test.go

internal/tui2/
├── leader_inbox_notify.go # idle wake/digest（或复用 subagent_notify 模式）
└── *_test.go

cmd/ggcode/tui2_open.go # 接线 leader inbox idle wake
docs/guide/multi-agent-modes.md / persistent-teams.md
```

## Complexity Tracking

| 关注点 | 处理 | 理由 |
|---|---|---|
| 重分配竞态 | 只在 shutdown/crash 后、teammate 已停止时执行；board Update CAS | 避免抢回活跃任务 |
| stale watchdog | Manager 级 ticker（1m）+ owner 状态/UpdatedAt 双条件 | 覆盖 hung agent 且不误杀 working |
| leader inbox wake | 容量 1 channel + UI thread drain | 与 subagent idle wake 对称 |
| rejection cap | 常量 3，park 后保留 pending_review? | 依赖阻塞、可审计 |

## Research & Decisions

### R-001: 重分配 helper
- **Decision**: 新增 `Manager.reassignTeammateTasks(teamID, tmID, reason)`：扫描 board，owner=tmID 且状态 pending/in_progress 或 pending+review_state=changes_requested → status pending、owner 清空、metadata `reassigned_from`/`reassigned_at`/`reassign_reason`；pending_review 保留；emit board updated + notify leader。
- **Rationale**: shutdown/crash 共用；避免任务永久不可 claim。
- **Alternatives**: 只在 shutdown 处理 —— 否决（panic 仍泄漏）。

### R-002: stale watchdog
- **Decision**: `Manager` 增加 1 分钟 ticker（safego），扫描每个 team 的 in_progress：owner 不是 working 或 `UpdatedAt` 超过 30m → 回 pending、清 owner、metadata `reassign_reason=stale_in_progress`、通知 leader；Shutdown 停止 ticker。
- **Rationale**: 覆盖 hung agent；双条件避免误杀。
- **Alternatives**: 只在 idle poll 里检查 —— 否决（唯一 teammate 卡住时无人 poll）。

### R-003: leader inbox wake
- **Decision**: `LeaderInboxStore` 增加 `wake chan struct{}`（cap 1）与 `WakeCh()`；Push 成功后非阻塞 signal；TUI2 新增 `StartLeaderInboxIdleWake(store, sessionID)`，UI 线程检查 `!running`、Drain、格式化 digest、startTurn；consume-once；取消抑制。
- **Rationale**: 与 subagent idle wake 对称；解决 idle leader 不醒。
- **Alternatives**: 只靠 turn-start feed —— 否决（idle 永不醒）。

### R-004: rejection cap
- **Decision**: `team_review_decide` changes/reject 时 `review_rejections+1`；达到 3 → 任务保持 pending + `permanent_error=review_rejections_exceeded`、清 owner、通知 leader；未达上限保持 3a rework。
- **Rationale**: 防止无限 rework；依赖保持阻塞。
- **Alternatives**: 无上限 —— 否决（死循环）。

### R-005: 通知
- **Decision**: 复用 swarm done summary sink/leader inbox；新增 `notifyLeader` helper 组装 reassign/stale/park 文案。
- **Rationale**: 不新增通知通道。

### R-006: 测试与交付
- **Decision**: 覆盖 shutdown/crash、stale、wake、cap；worktree/PR；不改 legacy。

## Data Model

- Task.Metadata 新键：`reassigned_from`、`reassigned_at`、`reassign_reason`、`review_rejections`（3a 已有）、`permanent_error=review_rejections_exceeded`。
- LeaderInboxStore：新增 `wake chan struct{}`（不持久化）。
- 常量：`staleInProgressTimeout=30m`、`maxReviewRejections=3`。

## Contracts & Interfaces

- `Manager.reassignTeammateTasks(...)`；ShutdownTeammate/panic 调用。
- `Manager` stale ticker；`Shutdown` 停止。
- `LeaderInboxStore.WakeCh()`；Push signal。
- TUI2 `StartLeaderInboxIdleWake(store, sessionID)`。
- `team_review_decide` 第 3 次 reject → park + notify。
- 交付 worktree/branch/PR；主树干净。

## Test Contract

- `go test -tags goolm ./internal/swarm/... ./internal/tool/... ./internal/tui2/... ./cmd/ggcode/...`
- 覆盖 FR-011；`make verify-ci` 通过；pinned gofmt 干净。
