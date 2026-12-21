# Feature Specification: TUI2 WebUI Agent 事件扇出（Workstream 5b1）

**Created**: 2026-12-21
**Status**: Draft
**Input**: Workstream 5 的前端一致性第一部分：TUI2 宿主 WebUI 的 subagent/swarm 实时事件与 one-shot `subagent_done`；重连快照、ACP/IM/A2A introspection 归 5b2。

## Overview

TUI2 的 WebUI bridge 只转发主 agent 的 `OnStreamEvent`；subagent/swarm 的 manager callbacks 只更新 TUI2 shell（`HandleAgentUpdate`），WebUI 收不到 `subagent_delta`/`subagent_done`。结果：WebUI 的 subagent 面板看不到子代理实时输出，one-shot 子代理完成后仍显示 running（无 done 帧）。本特性给 TUI2 Shell 增加 agent event sink，WebUI bridge 订阅；subagent text/reasoning/completion 与 teammate text/idle 转成 `StreamEventSubagentDelta/Done` 广播；done 按 ID exactly-once。范围 `internal/tui2`、`cmd/ggcode/tui2_open.go`、`internal/webui`（转换已有）；不改 legacy TUI/ACP/IM/A2A。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Subagent 实时流到 WebUI (Priority: P1)

TUI2 宿主 WebUI 能看到子代理 text/reasoning delta 与完成/失败 done。

**Acceptance Scenarios**:
1. **Given** TUI2 子代理输出 text，**Then** WebUI 收到 `subagent_delta`（ID/Kind=text/增量）。
2. **Given** reasoning，**Then** `kind=reasoning`。
3. **Given** 子代理完成/失败/取消，**Then** WebUI 收到一次 `subagent_done`（Result/IsError）。
4. **Given** 没有 WebUI，**Then** TUI2 shell 行为不变（sink 为空）。

### User Story 2 - Teammate 流到 WebUI (Priority: P1)

TUI2 宿主 WebUI 能看到 teammate text 与 idle/done。

**Acceptance Scenarios**:
1. **Given** `teammate_text`，**Then** WebUI 收到 `subagent_delta`（kind=text）。
2. **Given** `teammate_idle`，**Then** WebUI 收到一次 `subagent_done`（Result/IsError）。
3. **Given** teammate 失败，**Then** IsError true。

### User Story 3 - Exactly-once / 无回归 (Priority: P2)

Done 帧按 agent ID 只发一次（manager 可能 cancel+backfill 双 Complete）；不重复、不丢；TUI2 shell 现有更新不受影响。

**Acceptance Scenarios**:
1. **Given** 同一 ID 两次 Complete，**Then** 只广播一次 done。
2. **Given** WebUI 未连接，**Then** 不 panic/不阻塞。
3. **Given** 主 agent 事件，**Then** 仍正常广播。

### User Story 4 - 安全交付 (Priority: P2)

独立 worktree + 分支 + Ready PR，包含 spec；主树干净。

## Requirements *(mandatory)*

- **FR-001**: TUI2 Shell 增加 `SetAgentEventSink(func(provider.StreamEvent))`/内部 emit；sink 为空时 no-op。
- **FR-002**: `wireOpenTUIWebUI` 创建 bridge 后设置 sink 为 `bridge.BroadcastEvent`。
- **FR-003**: subagent `SetOnStreamText`/`SetOnReasoning` 广播 `StreamEventSubagentDelta`；`SetOnComplete` 广播 `StreamEventSubagentDone`。
- **FR-004**: swarm `teammate_text` 广播 Delta；`teammate_idle` 广播 Done；`IsError` 来自 ev.Error。
- **FR-005**: Done 按 agent ID exactly-once（mutex/map）；取消/backfill 双 Complete 不重复。
- **FR-006**: 不影响 TUI2 `HandleAgentUpdate`、主 agent 事件、既有 WebUI 转换契约。
- **FR-007**: 不新增 CLI 配置；不改 legacy TUI/ACP/IM/A2A；重连快照归 5b2。
- **FR-008**: 测试覆盖 subagent/teammate delta/done、exactly-once、nil sink、主事件不回归。
- **FR-009**: 交付 `.ggcode/worktrees/webui-agent-events` + `feat/webui-agent-events` + 包含 spec 的 Ready PR；主树干净。

## Success Criteria

- **SC-001**: TUI2 子代理 text/reasoning/completion 100% 到达 WebUI（delta/done）。
- **SC-002**: teammate text/idle 100% 到达 WebUI。
- **SC-003**: 同一 agent done 0 重复；TUI2 现有 agent 更新测试全绿。
- **SC-004**: 无 WebUI 时 0 行为变化/0 panic。
- **SC-005**: 现有测试全绿；build/vet/verify-ci 通过；PR 含 spec，主树干净。

## Assumptions

- WebUI 前端已支持 `subagent_delta`/`subagent_done`（转换与 store 已有）。
- 重连快照、ACP/IM/A2A introspection 归 5b2。
- 不新增状态帧；done 足以关闭前端 stream。
- TUI2 是默认终端；legacy TUI 不改。

## Open Questions

- 无阻塞性问题：事件映射、exactly-once、nil sink 与范围均已确认。
