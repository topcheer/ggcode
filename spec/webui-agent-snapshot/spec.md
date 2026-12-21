# Feature Specification: WebUI Agent 重连快照（Workstream 5b2b）

**Created**: 2026-12-21
**Status**: Draft
**Input**: Workstream 5 的前端一致性：WebUI 重连/刷新后 subagent/teammate 流丢失；本特性在连接建立时推送 agent 快照。A2A introspection TUI2/daemon 归 5b2c；模板 store/文档归 5c。

## Overview

TUI2 WebUI 现在能收到实时 `subagent_delta`/`subagent_done`，但连接建立时只推送队列快照，不推送已有 agent；页面刷新/重连后，活跃/已完成的子代理与 teammate 流消失。TUI2 Shell 已有 `AgentSnapshot()`（ID/Name/Kind/TeamID/Status/Result/IsError/Done 等），本特性让 WebUI Server 在连接建立时通过 `SetAgentSnapshotFn` 取快照，并按现有 `subagent_delta`/`subagent_done` 契约发送：活跃 agent 发 delta（kind=text，含状态行），终态发 done。无前端改动、无新契约。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - 重连后恢复 agent 流 (Priority: P1)

WebUI 刷新/重连后，活跃与已完成的 subagent/teammate 仍然出现在 agent 面板。

**Acceptance Scenarios**:
1. **Given** 一个活跃子代理，**When** 新 WebSocket 连接，**Then** 收到一条 `subagent_delta`（ID、kind=text、状态行文本）。
2. **Given** 一个已完成/失败子代理，**Then** 收到 `subagent_done`（Result/IsError）。
3. **Given** 多个 agent，**Then** 每个 ID 一帧；不会阻塞/panic。
4. **Given** 之后实时事件，**Then** 继续追加/覆盖，行为不变。

### User Story 2 - 无快照源兼容 (Priority: P2)

未设置 snapshot fn 的 WebUI（其他宿主/测试）不发送额外帧，行为不变。

**Acceptance Scenarios**:
1. **Given** `SetAgentSnapshotFn` 未设置，**When** 连接，**Then** 只发 queue snapshot，无 agent 帧。
2. **Given** snapshot fn 返回空，**Then** 无帧、无错误。

### User Story 3 - 安全交付 (Priority: P2)

独立 worktree + 分支 + Ready PR，包含 spec；主树干净。

## Requirements *(mandatory)*

- **FR-001**: `internal/webui` 增加 `AgentSnapshot` 类型（ID/Name/Kind/TeamID/Status/Result/IsError/Done/UpdatedAt）与 `Server.SetAgentSnapshotFn(func() []AgentSnapshot)`。
- **FR-002**: WebSocket 连接建立时，在 queue snapshot 后迭代 agent 快照：活跃 → `subagent_delta{id,kind:text,text:"[agent <name> <status>]"}`；终态 → `subagent_done{id,result,is_error}`。
- **FR-003**: 无 snapshot fn/空快照 → 不发帧；不改变现有实时事件/队列快照。
- **FR-004**: TUI2 `wireOpenTUIWebUI` 设置 snapshot fn 为 Shell `AgentSnapshot()` 的转换；不在 TUI2 之外改行为。
- **FR-005**: 不新增 CLI 配置；不改前端代码/契约；legacy TUI/ACP/IM/A2A 不改。
- **FR-006**: 测试覆盖活跃/终态/空/未设置、帧内容、TUI2 wiring（可单测转换/帧生成）。
- **FR-007**: 交付 `.ggcode/worktrees/webui-agent-snapshot` + `feat/webui-agent-snapshot` + 包含 spec 的 Ready PR；主树干净。

## Success Criteria

- **SC-001**: 重连后活跃/终态 agent 100% 以 delta/done 出现。
- **SC-002**: 未设置 snapshot fn 时 0 额外帧、0 行为变化。
- **SC-003**: 现有 WebUI/TUI2 测试全绿；build/vet/verify-ci 通过；PR 含 spec，主树干净。

## Assumptions

- 前端已支持 `subagent_delta/done`；活跃 agent 用 status 文本 delta 表示，足够恢复面板可见性。
- 不新增 `subagent_snapshot` 帧，避免 web 构建/契约变更。
- A2A introspection TUI2/daemon、模板 store/文档归 5b2c/5c。

## Open Questions

- 无阻塞性问题：快照契约、活跃/终态映射、兼容策略均已确认。
