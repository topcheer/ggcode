# Feature Specification: Agent 通知与消息闭环（Workstream 2）

**Created**: 2026-12-20
**Status**: Draft
**Input**: 主代理/子代理交互 review 的 Workstream 2；只关注 tui2，不处理 legacy Bubble Tea TUI；WebUI/ACP/IM 事件扇出留给后续 Workstream 5。

## Overview

Subagent 有 idle-report + 运行中 completion feed，但 TUI2 没有空闲唤醒：子代理完成时如果父代理已空闲，父代理不会被唤醒，只能等用户再发消息。Swarm 的 `teammate_idle` 只更新 UI 面板，不进入 leader 上下文；worker→leader 的 `leader_inbox` 在生产注册时缺少 `leader:true`，默认 TUI2 也没有注册 `report_to_leader`/`leader_inbox`；teammate 完成摘要要求 leader 本身是 teammate，导致默认 team 的完成通知实际不发；`send_message` 对已结束子代理仍返回成功，形成静默 dead letter。

本特性闭合 TUI2 的通知与消息循环：子代理空闲唤醒、leader inbox 生产接线 + 自动注入、teammate 完成摘要回传、消息发送语义与 sender 归属。范围仅 TUI2 + 共享 agent/swarm/tool 运行时；不改 legacy TUI；不做 WebUI/ACP/IM 扇出与跨进程持久化。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - TUI2 子代理完成空闲唤醒 (Priority: P1)

父代理空闲时，子代理完成应自动唤醒父代理一次，注入批量汇总（多个完成合并为一条 turn），而不是等用户再发消息。

**Acceptance Scenarios**:
1. **Given** 父代理空闲且子代理完成，**When** idle report 到达，**Then** TUI2 自动发起一次 digest turn，包含子代理 ID/名称/状态/摘要。
2. **Given** 多个子代理同时完成，**Then** 只发起一次 digest turn（批量）。
3. **Given** 父代理运行中，**Then** 不空闲唤醒，由运行中 completion feed 在下一 iteration 注入。
4. **Given** 用户取消/子代理取消，**Then** 不因取消产生额外唤醒；同一 report 不会重复唤醒。

---

### User Story 2 - Leader inbox 生产可用且自动注入 (Priority: P1)

`leader_inbox` 在 TUI2 生产环境中可调用；worker 的 `report_to_leader` 可用；leader 在下一 turn 自动看到 pending reports（同时保留手动 drain 工具）。

**Acceptance Scenarios**:
1. **Given** TUI2 主代理，**When** 调用 `leader_inbox`，**Then** 不再返回 “leader-only” 错误。
2. **Given** worker 调用 `report_to_leader`，**Then** 报告进入当前 session inbox。
3. **Given** leader 下一 turn 开始，**When** pending reports 存在，**Then** 自动注入一条汇总 user message；同一条 report 不重复注入。
4. **Given** 手动调用 `leader_inbox`，**Then** 消费并返回剩余报告（pull = ack）。

---

### User Story 3 - Teammate 完成摘要与身份闭环 (Priority: P1)

teammate 完成任务后，完成摘要能到达 leader（即使 leader 不是 teammate），teammate prompt 包含 team_id，`send_message` 的 sender 归属正确。

**Acceptance Scenarios**:
1. **Given** 默认 team（leader 非 teammate），**When** teammate 完成任务，**Then** 完成摘要进入 leader inbox（session 作用域），不静默丢弃。
2. **Given** teammate prompt，**Then** 包含 team_id，teammate 可直接调用 board/teammate 工具而无需先通过错误回传猜 ID。
3. **Given** teammate 调用 `send_message`，**Then** 消息的 From 是 teammate ID/actor，而不是硬编码 `"leader"`。
4. **Given** leader 是 team 内 teammate，**Then** 既有 inbox 路径保持可用（不重复发送）。

---

### User Story 4 - send_message 终态语义 (Priority: P2)

向已结束/已取消/失败的子代理发送消息必须返回可操作错误，而不是“sent”的假成功。

**Acceptance Scenarios**:
1. **Given** 子代理已完成/取消/失败，**When** `send_message`，**Then** 返回明确错误，说明运行已结束，建议 `wait_agent`/`task_output` 或新 spawn。
2. **Given** 子代理 running/pending，**Then** 消息仍入 mailbox，成功文案说明“下次 iteration 消费”。
3. **Given** mailbox 满，**Then** 保持现有明确错误。

---

### User Story 5 - 安全交付（工程约束）(Priority: P2)

通过独立 worktree + 分支 + Ready PR 交付，包含 spec；主树不产生代码改动。

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: TUI2 必须监听 `subagent.Manager.IdleWakeCh()`，在父代理空闲时 drain `DrainIdleReportsSince(lastTurnEndedAt)` 并以**一条** digest turn 唤醒父代理。
- **FR-002**: idle wake digest 必须包含子代理 ID/名称/完成或失败状态/摘要；多个 report 合并；不得重复注入同一条 report。
- **FR-003**: 父代理运行中不得 idle wake；不得在 cancel 流程中产生额外唤醒。
- **FR-004**: `LeaderInboxTool` 在生产注册时必须带 `leader:true`（tui2 + shared subsystems/root 路径）；TUI2 必须注册 `ReportToLeaderTool` 与 `LeaderInboxTool`。
- **FR-005**: Agent 必须支持 leader inbox feed，在每次 turn 开始时自动注入 pending reports（一条汇总 user message），并保证 consume-once；手动 `leader_inbox` 仍可 drain。
- **FR-006**: teammate 完成摘要必须在 leader 不是 teammate 时回退到 leader inbox（session 作用域）；不得重复发送。
- **FR-007**: `BuildTeammateSystemPrompt` 必须包含 team_id；所有调用点传入 team ID。
- **FR-008**: `send_message` 的 sender 必须优先使用当前 actor（`util.ActorFromContext`）；无 actor 时保持 `"leader"`/`"main"` 兼容。
- **FR-009**: `Manager.SendToAgent` 在子代理处于终态时必须返回错误；`send_message` 将其呈现为可操作错误。
- **FR-010**: 不新增 CLI flag/配置；不修改 legacy `internal/tui`；不做 WebUI/ACP/IM 事件扇出（Workstream 5）。
- **FR-011**: 测试覆盖：idle wake 单次/批量/运行中/取消、leader inbox 注册与自动注入、teammate done 回退、team_id prompt、sender 归属、终态 send_message。
- **FR-012**: 交付使用 `.ggcode/worktrees/agent-notify-closure` + `feat/agent-notify-closure` + 包含 spec 的 Ready PR；主树干净。

### Key Entities

- **IdleReport / Digest**：子代理完成报告与批量唤醒文本。
- **LeaderInboxStore / InboxMessage**：session 作用域的 worker→leader 报告队列。
- **Leader Inbox Feed**：agent 每 turn 自动注入 pending reports 的 feed。
- **Teammate Done Summary**：teammate 任务完成摘要，回退到 leader inbox。
- **Actor**：`send_message` 的发送者归属。

## Success Criteria *(mandatory)*

- **SC-001**: TUI2 空闲父代理在子代理完成后 5 秒内发起且仅发起 1 次 digest turn；N 个同时完成仍为 1 次。
- **SC-002**: 父代理运行中 0 次 idle wake；取消流程 0 次额外 wake。
- **SC-003**: TUI2 `leader_inbox` 调用成功；worker `report_to_leader` 进入 session inbox；下一 turn 自动注入且 consume-once。
- **SC-004**: 默认 team（leader 非 teammate）teammate 完成摘要 100% 进入 leader inbox；leader 是 teammate 时不重复。
- **SC-005**: teammate prompt 100% 含 team_id；teammate `send_message` 的 From 为 teammate actor。
- **SC-006**: 终态子代理 `send_message` 100% 返回错误，不再假成功。
- **SC-007**: 现有测试全绿；`go build`/`vet`/`make verify-ci` 通过；PR 含 spec，主树干净。

## Assumptions

- Idle wake 由 TUI2 shell 负责；legacy TUI 已有实现，不改。
- Leader inbox 仍为进程内存、session 作用域；跨重启持久化不在本特性范围。
- 自动注入只针对 leader inbox；WebUI/ACP/IM 的事件扇出留给 Workstream 5。
- 不新增审批/权限行为；沿用 Workstream 1 的边界。
- `send_message` 终态错误不改变 running/pending 的 mailbox 语义。

## Open Questions

- 无阻塞性问题：范围、唤醒语义、leader inbox 自动注入、done 回退与终态消息均已确认。
