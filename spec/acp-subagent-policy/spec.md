# Feature Specification: ACP 子代理 Policy 继承（Workstream 5b2a）

**Created**: 2026-12-21
**Status**: Draft
**Input**: Workstream 5 的 ACP 安全收尾：ACP `SessionRuntime` 创建子代理时没有父 policy；本特性让 ACP 子代理继承 session policy，Ask fail-closed。A2A introspection TUI2/daemon 与 WebUI 重连快照归 5b2b；模板 store/文档归 5c。

## Overview

Workstream 1 让 TUI2/desktop/A2A 子代理继承父 permission policy，但 ACP `SessionRuntime` 的 `agentFactory` 仍直接 `agent.NewAgent`，不设置 policy；ACP 子代理因此无 agent 级门禁。ACP `AgentLoop` 有 per-session `policy`，但 `SessionRuntime` 在创建子代理 manager 时拿不到它。本特性增加 policy provider：AgentLoop 创建/启动时把 `al.policy` 提供给 runtime，子代理 factory 在 spawn 时读取并设置；不安装 approval handler，Ask 继续 fail-closed。范围 `internal/acp`；不改 legacy TUI/WebUI/IM/A2A。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - ACP 子代理继承 policy (Priority: P1)

ACP session 的 `spawn_agent`/named/skill fork 子代理必须继承该 session 的 policy（mode/rules），与主 agent 一致。

**Acceptance Scenarios**:
1. **Given** ACP session policy 为 supervised，**When** 子代理创建，**Then** `child.PermissionPolicy()` 等于 session policy。
2. **Given** session 切到 bypass，**Then** 后续子代理也 bypass。
3. **Given** policy provider 尚未设置（session 尚未运行），**Then** 子代理创建不 panic；保持兼容（无 policy）并 debug。
4. **Given** 子代理 Ask，**Then** 无 approval handler → fail-closed。

### User Story 2 - 无回归 (Priority: P2)

ACP 主 agent、工具注册、session 生命周期、TUI2/desktop/A2A 不受影响。

**Acceptance Scenarios**:
1. **Given** 现有 ACP 测试，**Then** 全绿。
2. **Given** 主 agent policy，**Then** 不变。
3. **Given** 子代理 factory，**Then** 只新增 policy 设置，不改变工具/工作目录/refusal。

### User Story 3 - 安全交付 (Priority: P2)

独立 worktree + 分支 + Ready PR，包含 spec；主树干净。

## Requirements *(mandatory)*

- **FR-001**: `acp.SessionRuntime` 增加 `SetPermissionPolicyProvider(func() permission.PermissionPolicy)` + 线程安全读取（mutex）。
- **FR-002**: `AgentLoop` 在 `al.policy` 创建后把 provider 设置到 `session.Runtime()`（若可用）。
- **FR-003**: `SessionRuntime.registerAgents` 的 `agentFactory` 在创建 child 时读取 provider；非 nil 则 `SetPermissionPolicy`；不设置 approval handler（fail-closed）。
- **FR-004**: provider 未设置时保持现有行为（无 policy）+ debug，不 panic。
- **FR-005**: 不改变主 agent、工具注册、session 生命周期、refusal/working dir；不改 legacy TUI/WebUI/IM/A2A。
- **FR-006**: 测试覆盖 provider 设置/子代理继承/bypass 跟随/未设置兼容/Ask fail-closed。
- **FR-007**: 交付 `.ggcode/worktrees/agent-introspect-policy`（或等价）+ `feat/agent-introspect-policy` + 包含 spec 的 Ready PR；主树干净。

## Success Criteria

- **SC-001**: ACP 子代理 100% 继承 session policy（provider 设置后）。
- **SC-002**: provider 未设置时 0 panic、行为兼容。
- **SC-003**: Ask 100% fail-closed（无 approval handler）。
- **SC-004**: 现有 ACP/TUI2/desktop/A2A 测试全绿；build/vet/verify-ci 通过；PR 含 spec，主树干净。

## Assumptions

- ACP 子代理仍不安装 approval handler；交互审批由 session 主 agent 处理，子代理 Ask fail-closed。
- A2A introspection TUI2/daemon、WebUI 重连快照、模板 store/文档漂移归 5b2b/5c。
- 不改 legacy TUI/WebUI/IM/A2A；不新增 CLI 配置。

## Open Questions

- 无阻塞性问题：provider 生命周期、fail-closed、兼容策略与范围均已确认。
