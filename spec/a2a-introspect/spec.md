# Feature Specification: A2A Introspection TUI2/Daemon（Workstream 5b2c）

**Created**: 2026-12-21
**Status**: Draft
**Input**: Workstream 5 的 A2A 收尾：legacy TUI 已 wiring `SetIntrospectorV3`，TUI2/daemon 仍为空；本特性给 TUI2/daemon 安装最小可用 Sources（Children/Inflight/Plan），让同工作区 peer 能看到子代理/teammates/tasks。范围 `cmd/ggcode`/`internal/a2aintrospect`；不改 legacy TUI/WebUI/ACP/IM。

## Overview

`a2aServer.SetIntrospectorV3(&a2aintrospect.Sources{...})` 只在 legacy root 路径调用；TUI2 提前 `return runOpenTUI(...)`，daemon 也没有 introspector。结果：TUI2/daemon 的 A2A peers 看到空 children/plan，即使本 seat 有子代理/teams。本特性把 a2aServer 传入 TUI2 runtime deps，在 swarm manager 就绪后安装 Children/Inflight/Plan Sources；daemon 在 subMgr 创建后安装 Children/Inflight。Sources 的 nil face 会被省略；不追求 legacy 的全量 8 faces。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - TUI2 peer 看到 children/teams (Priority: P1)

TUI2 运行时，同工作区 A2A peer 的 introspection 能看到子代理与 teams/board。

**Acceptance Scenarios**:
1. **Given** TUI2 有 running/completed 子代理，**When** peer 拉取 children，**Then** 返回对应 `RuntimeSubagent`（ID/name/status/task）。
2. **Given** TUI2 有 team/board，**When** peer 拉取 plan，**Then** 返回 teams/members/tasks。
3. **Given** 无子代理/teams，**Then** 空数组而非错误。
4. **Given** legacy TUI，**Then** 现有 wiring 不变。

### User Story 2 - Daemon peer 看到 children (Priority: P2)

daemon 运行时，A2A peer 能看到 `delegate` 子代理（daemon 没有 swarm）。

**Acceptance Scenarios**:
1. **Given** daemon 有 running delegate 子代理，**Then** children 返回它。
2. **Given** 无子代理，**Then** 空数组。
3. **Given** A2A disabled，**Then** 不 wiring、不 panic。

### User Story 3 - 无回归/安全交付 (Priority: P2)

不改变 A2A 协议、legacy wiring、其他前端；独立 worktree + PR，包含 spec。

## Requirements *(mandatory)*

- **FR-001**: `tui2RuntimeDeps` 增加 `a2aServer *a2a.Server`；root 调用 deps 时传入当前 a2aServer。
- **FR-002**: TUI2 在 swarm manager 就绪后安装 `a2aintrospect.Sources`，至少提供：
  - Children: `FromSubagents(subMgr.List())` + `AttachSubagentEvents`（若 subMgr 非 nil）；
  - Inflight: `InflightFromSubagents`（若 subMgr 非 nil）；
  - Plan: teams/members/board tasks（swarmMgr），todo/task board（deps.taskMgr/current session），goal graph 可选。
  - 其他 face 保持 nil（Sources 会省略）。
- **FR-003**: Daemon 在 `subMgr` 创建后安装 Sources（Children/Inflight），a2aServer 非 nil 且 A2A enabled。
- **FR-004**: nil subMgr/swarmMgr/taskMgr 安全；无 agent 时返回空数组；不 panic。
- **FR-005**: 不改变 A2A 协议/legacy TUI wiring/WebUI/ACP/IM；不新增配置。
- **FR-006**: 测试覆盖 TUI2 Sources children/plan、daemon children、nil/empty、legacy 不变。
- **FR-007**: 交付 `.ggcode/worktrees/a2a-introspect` + `feat/a2a-introspect` + 包含 spec 的 Ready PR；主树干净。

## Success Criteria

- **SC-001**: TUI2 peers 100% 能看到当前子代理与 teams/board（有数据时），空时返回空。
- **SC-002**: daemon peers 100% 能看到 delegate 子代理。
- **SC-003**: legacy TUI introspection 不变；其他前端 0 改动。
- **SC-004**: 现有测试全绿；build/vet/verify-ci 通过；PR 含 spec，主树干净。

## Assumptions

- 只做最小 Sources（Children/Inflight/Plan）；Status/Conversation/Activity/Env/Schedule 继续 nil/legacy，避免大改。
- Plan 的 todo/goal graph 读取为 best-effort；文件缺失忽略。
- Daemon 没有 swarm manager；Plan 不提供 teams。
- 不改 A2A 协议；peers 用现有 face 获取。

## Open Questions

- 无阻塞性问题：最小 face、TUI2/daemon wiring、nil 安全与范围均已确认。
