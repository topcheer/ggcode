# Feature Specification: 子代理安全边界与工具边界闭环

**Created**: 2026-12-20
**Status**: Draft
**Input**: 主代理/子代理交互闭环 review 的 Workstream 1（安全与工具边界），按用户要求仅关注 tui2 与共享运行时，不处理 legacy Bubble Tea TUI。

## Overview

当前 subagent / named agent / skill fork / trial fork / A2A full-task 创建的 child agent 没有继承父会话的 permission policy，`policy == nil` 时 agent 级权限门禁被整体跳过；同时子代理/teammate 的工具 deny list 不完整，仍能触达 `switch_mode`、`restart`、`config`、`im`、`delegate`、`use_namedagent`、`team_restore`、`merge_worktree` 等会话控制/嵌套/交付工具。Named agent 的 `mcp_servers` 字段保存但从不生效；TUI2 的 team auto-restore 发生在 policy/refusal/usage/prompt setter 之前，恢复的 teammate 实际以无 policy 状态运行。

本特性把“子代理安全边界”闭环：所有 child 继承父 policy；需要审批的调用在 child 中 fail-closed（明确拒绝，而不是静默 bypass）；工具边界用 `SubAgentBlockedTool` 标记 + 审计测试保证完整；named agent 的 MCP 过滤生效；TUI2 restore 顺序修正；A2A 远程 full-task 同样继承 policy 并在宿主无 policy 时拒绝执行。Legacy TUI（Bubble Tea）不在范围内；ACP 子代理的 policy 注入作为后续独立工作项。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Child agent 继承父权限，Ask fail-closed (Priority: P1)

父会话在 supervised/bypass 模式下派生子代理、named agent、skill fork、trial fork；child 必须继承父 policy。父 policy 判定 Ask 时，child 没有交互审批通道，必须明确拒绝并返回可操作错误，而不是静默执行。

**Why this priority**: 这是当前最高风险的安全缺口；child 现在完全绕过权限门禁。

**Independent Test**: 在 TUI2 中以 supervised policy 创建 `spawn_agent` / `use_namedagent` / fork skill，确认 child 的 `PermissionPolicy()` 等于父 policy；让 child 调用一个 Ask 工具（如 `write_file` 到受保护路径），确认返回“无审批通道/拒绝”而不是执行。

**Acceptance Scenarios**:

1. **Given** TUI2 主代理有非 nil policy，**When** `spawn_agent` 创建 child，**Then** child 的 policy 与父一致（同 mode、同规则）。
2. **Given** child 继承了 supervised policy 且没有 approval handler，**When** 工具判定 Ask，**Then** 工具不执行，返回明确的 fail-closed 错误。
3. **Given** 父处于 bypass，**When** child 运行，**Then** child 也处于 bypass（与父一致），不额外降级。
4. **Given** named agent / skill fork / trial fork 使用同一 factory，**Then** 它们同样继承 policy。
5. **Given** child 的 system prompt，**Then** 不再声称 “Permission mode is bypass”，而是说明继承父 policy 且审批类调用会被拒绝。

---

### User Story 2 - 工具边界完整，禁止会话控制/嵌套/越权工具 (Priority: P1)

subagent 与 teammate 的工具集必须明确排除会操作父会话、创建嵌套代理、绕过工作区或改变权限模式的工具；新增敏感工具必须通过标记或审计测试自动被拒绝。

**Why this priority**: 当前 deny list 是手写清单，`SubAgentBlockedTool` 标记没有任何生产工具实现，导致子代理可 `switch_mode` 改父模式、`restart`、`config`、`im`、`delegate`、`use_namedagent`、`team_restore` 等。

**Independent Test**: 枚举注册表中的全部工具，确认 `switch_mode`、`restart`、`config`、`im`、`delegate`、`use_namedagent`、`create/list/delete_namedagent`、`team_restore`、`team_list`、`team_review_*`、`trial_fork`、`enter/exit_worktree`、`merge_worktree`、`subagent_context`、`task_output` 等不在 child/teammate 工具集中；审计测试在新增工具未分类时失败。

**Acceptance Scenarios**:

1. **Given** 子代理工具集，**When** 检查敏感工具，**Then** 上述会话控制/嵌套/交付工具全部不存在。
2. **Given** teammate 工具集，**When** 检查敏感工具，**Then** 同样的工具被拒绝（保留 `sm` 所需的协作工具如 `report_to_leader`、`send_message`、`teammate_results`）。
3. **Given** 新增一个带 `SubAgentBlocked() true` 的工具，**When** 注册，**Then** 子代理自动拒绝，无需改静态清单。
4. **Given** 审计测试，**When** 注册表出现未在 allow/deny 分类中的新工具，**Then** 测试失败并提示补分类。
5. **Given** fork-mode skill，**When** actor 是 subagent/teammate，**Then** 拒绝 fork（避免私有 manager 绕过边界），普通 skill 仍可用。

---

### User Story 3 - A2A full-task 继承 policy，无 policy 时拒绝 (Priority: P1)

A2A 远程 full-task 创建的 agent 必须继承宿主 agent 的 policy，并使用经过 child 过滤的工具集；宿主没有 policy 时拒绝执行，而不是无门禁运行。

**Why this priority**: A2A full-task 当前拿到完整 registry 且无 policy/approval，远程 peer 可写文件/执行命令/创建代理。

**Independent Test**: 构造带 policy 的宿主 agent，发起 A2A full-task，确认子 agent 的 policy 被设置；构造 nil policy 宿主，确认任务返回明确错误。

**Acceptance Scenarios**:

1. **Given** 宿主 agent 有非 nil policy，**When** 执行 A2A full-task，**Then** 子 agent 继承 policy，且工具集经 child 过滤。
2. **Given** 宿主 agent policy 为 nil，**When** 执行 A2A full-task，**Then** 返回明确错误，不运行。
3. **Given** A2A 子 agent，**When** 调用受保护/Ask 工具，**Then** 按继承 policy fail-closed。

---

### User Story 4 - Named agent 的 mcp_servers 生效 (Priority: P2)

`create_namedagent` 的 `mcp_servers` 必须实际限制该 named agent 可用的 MCP 工具；空列表保持现有“不过滤”语义，非空时只保留 `mcp__<server>__*` 中列出的 server。

**Why this priority**: 字段已保存并在 release notes 中宣称可用，但当前完全不生效，模板作者会误以为限制已生效。

**Independent Test**: 创建带 `mcp_servers:["srv-a"]` 的 named agent，确认其工具集只含 `mcp__srv-a__*`，不含 `mcp__srv-b__*`；空列表时保持全部 MCP 工具。

**Acceptance Scenarios**:

1. **Given** 模板 `mcp_servers` 非空，**When** `use_namedagent` 运行，**Then** 只保留列出的 MCP server 工具。
2. **Given** 模板 `mcp_servers` 为空，**Then** 行为与改动前一致（不额外过滤）。
3. **Given** 模板列出的 server 没有工具，**Then** 该 server 无工具可用，不报错。
4. **Given** `list_namedagent` 输出，**Then** 显示 `mcp_servers` 限制（可读性修复）。

---

### User Story 5 - TUI2 restore 顺序修正 (Priority: P2)

TUI2 启动时，持久化的 team 必须在 `SetPermissionPolicyGetter`、`SetRefusalRuleGetter`、`SetUsageHandler`、`SetSystemPromptBuilder` 之后恢复，确保恢复的 teammate 获得 policy、refusal rules、usage 记录与正确的 teammate prompt。

**Why this priority**: 当前 restore 在 setter 之前，恢复的 teammate 以无 policy 状态运行，是 #5464 的回归。

**Independent Test**: 在 TUI2 中创建并持久化一个 team，重启/恢复后检查 teammate agent 的 policy 非 nil、system prompt 含 team board 指令、usage 被记录。

**Acceptance Scenarios**:

1. **Given** 持久化 team 存在，**When** TUI2 启动恢复，**Then** restore 调用发生在所有 setter 之后。
2. **Given** 恢复的 teammate，**Then** policy 非 nil、refusal rules 生效、usage handler 记录、prompt 不是 fallback。
3. **Given** legacy TUI，**Then** 不修改（不在本特性范围）。

---

### User Story 6 - 安全交付（工程约束）(Priority: P2)

变更通过独立 worktree + 分支 + Ready PR 交付，包含 spec；主树不产生代码改动。

**Acceptance Scenarios**:

1. **Then** 在 `.ggcode/worktrees/child-agent-boundary` 创建 worktree，分支 `feat/child-agent-boundary`，基于 `origin/main`。
2. **Then** 主树没有本特性代码改动。
3. **Then** 创建包含 spec 的 Ready PR（base `main`）。

### Edge Cases

- 父 policy 为 nil（daemon/pipe/A2A 某些路径）：child 不静默 bypass；A2A 拒绝执行；本地 subagent 若父无 policy，记录 debug 并保持 fail-closed（或拒绝 spawn，按实现选择并测试）。
- 父 policy 在 child 运行期间切换模式：child 持有 spawn 时的 policy 快照；不要求实时跟随，但需在文档/测试中说明。
- child approval handler：本特性不引入 UI 审批路由，Ask 统一 fail-closed；后续 Workstream 2 再接入 actor-aware approval。
- named agent 自定义 system prompt：仍需继承 policy；prompt 可以自定义，但安全边界由运行时保证。
- fork skill 在 child 中拒绝：返回可操作错误，不影响普通 skill。
- teammate 需要 `report_to_leader`/`send_message`/`teammate_results`：保留；不因为边界收紧而断掉协作。
- 恢复 teammate 时 setter 缺失（非 TUI2 路径）：记录 debug，不 crash；TUI2 路径必须顺序正确。

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: 所有本地 child（`spawn_agent`、`use_namedagent`、fork skill、trial fork）在创建时必须继承父 agent 的 `PermissionPolicy()`。
- **FR-002**: child 没有 approval handler 时，policy 判定 Ask 必须 fail-closed，返回明确错误；不得静默执行。
- **FR-003**: child 的 system prompt 必须移除 “Permission mode is bypass” 的错误声明，说明继承父 policy 且审批类调用会被拒绝。
- **FR-004**: 实现 `SubAgentBlockedTool` 标记于所有会话控制/嵌套/交付敏感工具；`subAgentBlockedNames` 必须自动收集。
- **FR-005**: 子代理 deny 集必须包含：`switch_mode`、`restart`、`config`、`im`、`delegate`、`use_namedagent`、`create_namedagent`、`list_namedagent`、`delete_namedagent`、`team_restore`、`team_list`、`team_review_digest`、`team_review_decide`、`trial_fork`、`enter_worktree`、`exit_worktree`、`merge_worktree`、`subagent_context`、`task_output`、`enter_plan_mode`、`exit_plan_mode`、`leader_inbox` 以及现有静态列表。
- **FR-006**: teammate deny 集必须同样收紧（保留 `report_to_leader`、`send_message`、`teammate_results`、普通 task/board 工具）。
- **FR-007**: fork-mode skill 在 actor 为 subagent/teammate 时必须拒绝；普通 skill 不受影响。
- **FR-008**: 新增审计测试：注册表全量工具必须被显式分类为 child-allowed 或 child-blocked；未分类的新工具使测试失败。teammate 边界同样有审计。
- **FR-009**: A2A full-task 子 agent 必须继承宿主 policy，并使用经过 child 过滤的工具集；宿主 policy 为 nil 时返回明确错误。
- **FR-010**: named agent 的 `mcp_servers` 非空时，按 `mcp__<server>__` 前缀过滤 MCP 工具；空列表保持不过滤；`list_namedagent` 显示该限制。
- **FR-011**: TUI2 的 `AutoRestoreSessionTeams` 必须移动到 policy/refusal/usage/system-prompt setter 之后；legacy TUI 不改。
- **FR-012**: 恢复的 teammate 必须获得非 nil policy、refusal rules、usage handler 与正确 prompt；缺失 setter 时记录 debug 而非静默。
- **FR-013**: 不修改 legacy `internal/tui`（Bubble Tea）行为；ACP 子代理 policy 注入作为后续工作项记录在 spec/PR 描述中。
- **FR-014**: 测试覆盖：policy 继承、Ask fail-closed、blocklist 全量审计、teammate 边界、fork skill 拒绝、A2A policy/nil 拒绝、named MCP 过滤、TUI2 restore 顺序、恢复 teammate 属性。
- **FR-015**: 交付使用 `.ggcode/worktrees/child-agent-boundary` + `feat/child-agent-boundary` + 包含 spec 的 Ready PR；主树干净。

### Key Entities

- **Child Policy Snapshot**：spawn 时从父 agent 获取的 `PermissionPolicy`；child 持有快照。
- **Child Tool Boundary**：child-allowed / child-blocked 的工具分类，由 `SubAgentBlockedTool` 标记 + 静态 deny + 审计测试维护。
- **Named Agent MCP Filter**：`mcp_servers` → `mcp__<server>__` 工具前缀白名单。
- **Restore Order**：TUI2 swarm manager setter 与 `AutoRestoreSessionTeams` 的调用顺序。

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: TUI2 下 `spawn_agent`/`use_namedagent`/fork skill 创建的 child，100% 继承父 policy（测试断言）。
- **SC-002**: child 的 Ask 工具 100% fail-closed，不执行副作用（测试断言）。
- **SC-003**: 审计测试覆盖注册表全部工具；敏感工具 100% 不在 child/teammate 工具集；新增未分类工具使测试失败。
- **SC-004**: A2A full-task 在有 policy 时继承、无 policy 时 100% 拒绝；工具集经 child 过滤。
- **SC-005**: named agent `mcp_servers` 非空时只保留列出的 server 工具（100%）；空列表行为不变。
- **SC-006**: TUI2 restore 在 setter 之后执行；恢复 teammate 的 policy 非 nil、prompt 正确、usage 记录（测试/集成验证）。
- **SC-007**: 现有测试全绿；`go build`/`vet`/`make verify-ci` 通过；PR 包含 spec，主树干净。

## Assumptions

- 本特性不引入交互式 child approval UI；Ask 统一 fail-closed，Workstream 2 再接入 actor-aware approval 路由。
- 父 policy 快照在 spawn 时获取；child 运行期间父模式切换不要求实时同步（文档说明）。
- `mcp_servers` 空列表 = 不过滤（向后兼容）；非空 = 白名单。
- Legacy Bubble Tea TUI 不在范围；ACP 子代理 policy 注入作为后续独立工作项。
- 不新增 CLI flag/配置；安全边界默认生效。

## Open Questions

- 无阻塞性问题：范围、fail-closed 语义、A2A 拒绝策略、named MCP 语义与 TUI2-only 范围均已确认。
