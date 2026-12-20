# Implementation Plan: 子代理安全边界与工具边界闭环

**Input**: Feature specification from `/Volumes/new/ggai/ggcode/.ggcode/worktrees/child-agent-boundary/spec/child-agent-boundary/spec.md`

## Summary

修复 child agent 的安全边界：在 TUI2/desktop 的 agent factory 中让 subagent、named agent、skill fork、trial fork 继承父 `PermissionPolicy()`；child 不安装 approval handler，使 Ask 统一 fail-closed；用 `SubAgentBlockedTool` 标记 + 全量注册表审计测试收紧 subagent/teammate 工具边界；A2A full-task 继承宿主 policy、无 policy 拒绝并使用 child 过滤后的 registry；named agent 的 `mcp_servers` 按 `mcp__<server>__` 前缀生效；TUI2 的 team auto-restore 移到 setter 之后。Legacy Bubble Tea TUI 不改；ACP 子代理 policy 注入作为后续工作项。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm` tag）
**Primary Dependencies**: `internal/agent`（policy/approval/prompt）、`internal/subagent`、`internal/tool`（registry/blocklist/named agent）、`internal/agentruntime`（prompt/factories）、`internal/a2a`、`cmd/ggcode/tui2_open.go`、`desktop/wailskit`
**State Management**: N/A（运行时策略快照；无新增持久化）
**Storage**: N/A（named agent 模板已有 `mcp_servers` 字段，不新增 schema）
**Testing**: Go `testing`；`go test -tags goolm ./internal/agent/... ./internal/subagent/... ./internal/tool/... ./internal/agentruntime/... ./internal/a2a/... ./cmd/ggcode/... ./desktop/wailskit/...`；`make verify-ci`
**Target Platform**: TUI2（主终端）、desktop、A2A；legacy TUI 不改；ACP 后续
**Project Type**: Go CLI/TUI monorepo
**Performance Goals**: 无新增网络/IO；工具过滤和 policy 继承为启动/ spawn 时 O(工具数)
**Constraints**: 不新增 CLI flag/配置；不改变 bypass 下父/子一致的语义；不修改 `go.mod`；所有改动仅在 worktree
**Scale/Scope**: 约 8–12 个生产文件 + 5–8 个测试文件；一个 Ready PR

## Project Structure

### Documentation (this feature, inside the worktree)

```text
/Volumes/new/ggai/ggcode/.ggcode/worktrees/child-agent-boundary/spec/
├── feature.json
└── child-agent-boundary/
    ├── spec.md
    ├── plan.md
    └── tasks.md
```

### Source Code (worktree root)

```text
internal/agent/
└── agent.go / prompt-related helpers       # 复用 PermissionPolicy()/ApprovalHandler()；必要时加 policy 快照 helper

internal/agentruntime/
├── prompt.go                               # 修正 subagent/teammate prompt 的 “bypass” 声明
```

internal/tool/
├── spawn_agent.go                          # 导出 BlockSubAgentTools；保持 factory 继承 policy
├── named_agent.go / use_named_agent.go     # named MCP 过滤；工具泄漏修复；mcp_servers 列表展示
├── switch_mode.go / restart.go / config.go / im_tool.go / delegate.go / trial_fork.go /
│   worktree_tools.go / merge_worktree.go / team_restore_tool.go / team_list_tool.go /
│   team_review.go / subagent_context.go / task_tools.go
│                                           # 实现 SubAgentBlocked() 标记
├── teammate_tools.go                       # 扩展 TeammateDeniedTools
├── skill.go                                # fork-mode skill 对 child/teammate 拒绝
└── subagent_boundary_test.go / teammate_boundary_test.go  # 全量审计测试

cmd/ggcode/
└── tui2_open.go                            # agentFactory/swarmAgentFactory 继承 policy；restore 顺序修正

desktop/wailskit/
└── chat.go                                 # agentFactory 继承 policy

internal/a2a/
└── handler.go                              # full-task 继承 policy、nil 拒绝、child registry 过滤

docs/
└── guide/multi-agent-modes.md              # 更新 child policy/工具边界说明
```

**Structure Decision**: 沿用现有 Go 包布局；不新增包。安全边界集中在 `internal/tool` 的 registry/deny 层与 host factory；policy 继承在 host factory（因 `internal/agent` 已 import `internal/subagent`，不能在 subagent 包反向 import agent 类型）。

## Complexity Tracking

| 关注点 | 处理方式 | 理由 |
|---|---|---|
| 避免 import cycle | policy 继承放在 host factory，而不是 `subagent.RunnerConfig` 里引用 `agent.ApprovalFunc` | `internal/agent` 已 import `internal/subagent` |
| Child Ask 无 UI 通道 | 不安装 approval handler，让 agent gate fail-closed | 安全优先；actor-aware approval 留给 Workstream 2 |
| 工具边界完整性 | `SubAgentBlocked()` 标记 + 全量注册表审计测试 | 避免手写清单漏项 |
| A2A 无 policy | 明确拒绝 full-task | 安全优先；避免远程无门禁执行 |

## Research & Decisions

### R-001: Policy 继承位置

- **Decision**: 在 TUI2 `agentFactory`/`swarmAgentFactory`、desktop `agentFactory` 中，创建 child 后调用 `a.SetPermissionPolicy(parent.PermissionPolicy())`；named/skill/trial 复用这些 factory，因此自动继承。
- **Rationale**: `internal/agent` 已 import `internal/subagent`，subagent 反向 import agent 会成环；host factory 有父 agent 引用，改动最小。
- **Alternatives**: 扩展 `RunnerConfig` 传 `agent.ApprovalFunc` —— 否决（import cycle）；在 subagent.Run 里用反射设置 —— 否决（脆弱）。

### R-002: Ask fail-closed

- **Decision**: 不设置 child approval handler；父 policy 返回 Ask 时，`executeToolWithPermissionGate` 走 “no approval handler” 分支并拒绝；更新 prompt 说明 child 继承 policy、审批类调用会被拒绝。
- **Rationale**: 当前 child 无 policy 导致完全跳过 gate；继承 policy + 无 handler 即 fail-closed，无需新增 UI 通道。
- **Alternatives**: 直接把父 approval handler 传给 child —— 否决（父 handler 是 per-turn、绑定 UI turn，child 在 turn 结束后调用可能失效/错归属）；本特性后续再做 actor-aware 路由。

### R-003: 工具边界完整性

- **Decision**:
  - 在敏感工具类型上实现 `SubAgentBlocked() bool { return true }`，覆盖 FR-005 列表；
  - `blockSubAgentTools` 已通过 `subAgentBlockedNames` 自动收集标记，无需重复维护；
  - 导出 `BlockSubAgentTools(reg *Registry)` 供 A2A 使用；
  - 新增审计测试：用 `RegisterBuiltinTools` 构造完整 registry，维护 child-allowed/child-blocked 分类；任何未分类工具使测试失败。
- **Rationale**: 标记 + 审计测试同时解决“漏项”和“新工具默认放行”的问题。
- **Alternatives**: 只扩充静态列表 —— 否决（仍会漂移）；反射扫描所有工具按名称前缀判断 —— 否决（语义不清晰）。

### R-004: Teammate 边界

- **Decision**: 扩展 `TeammateDeniedTools`，加入 FR-005 的敏感工具；保留 `report_to_leader`、`send_message`、`teammate_results`、普通 `task_*`/board 工具；新增 teammate 审计测试。
- **Rationale**: teammate 有 policy 但无 approval handler，仍需阻止会话控制/嵌套工具；协作通道不能断。
- **Alternatives**: 与 subagent 共用同一个 deny 集 —— 否决（会误删 teammate 协作工具）。

### R-005: Fork skill 拒绝

- **Decision**: 在 `SkillTool.Execute` 中，当 `cmd.Context == "fork"` 且 `util.ActorFromContext(ctx)` 表示 subagent/teammate 时，返回可操作错误；普通 skill 不受影响。
- **Rationale**: fork skill 会创建私有 subagent manager，绕过统一边界；按 actor 精确拒绝比整工具禁用更合理。
- **Alternatives**: 直接把 `skill` 加入 deny 集 —— 否决（会禁用普通 skill 能力）。

### R-006: A2A full-task

- **Decision**: `executeAgent` 从 `h.agent.PermissionPolicy()` 继承 policy；policy 为 nil 时返回明确错误；用 `tool.BlockSubAgentTools` 克隆并过滤 registry 后再创建 agent；继承 refusal rules 保持。
- **Rationale**: A2A 是远程入口，必须在宿主策略下运行；child 过滤防止远程 peer 触达会话控制工具。
- **Alternatives**: 给 A2A 一个默认 policy —— 否决（隐式放宽）；只继承 policy 不过滤工具 —— 否决（switch_mode/restart 等仍可达）。

### R-007: Named agent MCP 过滤

- **Decision**: 在 `UseNamedAgentTool.Execute` 中，当 `tmpl.MCPServers` 非空时，卸载所有 `mcp__<server>__*` 中 server 不在列表内的工具；空列表不过滤；`list_namedagent` 输出 `mcp_servers`。
- **Rationale**: MCP 工具命名规范为 `mcp__<server>__<tool>`（`internal/mcp/adapter.go:77`），前缀过滤可靠。
- **Alternatives**: 改 MCP manager 绑定 —— 否决（改动大、影响其他 agent）；忽略该字段 —— 否决（当前是死字段）。

### R-008: TUI2 restore 顺序

- **Decision**: 在 `cmd/ggcode/tui2_open.go` 中把 `AutoRestoreSessionTeams()` 循环移到 `SetPermissionPolicyGetter`、`SetRefusalRuleGetter`、`SetUsageHandler`、`SetSystemPromptBuilder` 之后；legacy TUI 不改。
- **Rationale**: 恢复时 `constructTeammateAgent` 需要这些 getter 才能设置 policy/refusal/prompt/usage。
- **Alternatives**: 改 `constructTeammateAgent` 延迟读取 —— 否决（复杂且易漏）；同时改 legacy —— 用户明确不做。

### R-009: 范围排除

- **Decision**: 不修改 `internal/tui`（Bubble Tea）；ACP 子代理 policy 注入记录为后续工作项（Workstream 5 或独立 PR）。
- **Rationale**: 用户明确 legacy TUI 将拆除；ACP 不在终端范围，且其 SessionRuntime 需要额外的 policy provider 设计。
- **Alternatives**: 一并改 ACP —— 推迟（保持本 PR 可控）。

### R-010: 测试与交付

- **Decision**: 新增/更新测试覆盖 FR-014；pinned gofmt、vet、`make verify-ci`；worktree commit、push、Ready PR 包含 spec；主树干净。
- **Rationale**: 安全边界必须有可执行的回归测试；worktree/PR 满足共享工作区约束。

## Data Model

无持久化 schema 变更。

- **Child Policy Snapshot**：spawn 时 `parent.PermissionPolicy()` 的引用；child `SetPermissionPolicy` 持有。
- **Tool Classification**：`child-allowed` / `child-blocked`；blocked 由 `SubAgentBlocked()` + 静态 deny 列表组成。
- **Named MCP Filter**：`mcp_servers []string` → 允许的 `mcp__<server>__` 前缀。
- **Restore Order Contract**：setter → `AutoRestoreSessionTeams`。

## Contracts & Interfaces

### Child policy

- 所有 host factory 在 `agent.NewAgent` 后调用 `SetPermissionPolicy(parent.PermissionPolicy())`（父非 nil 时）。
- child 不设置 approval handler；Ask → fail-closed。
- prompt 不再声明 bypass；说明继承父 policy。

### Tool boundary

- `SubAgentBlockedTool` 标记实现于敏感工具；`subAgentBlockedNames` 自动收集。
- 导出 `tool.BlockSubAgentTools(reg *Registry)`。
- 审计测试覆盖 `RegisterBuiltinTools` 全量工具；未分类工具失败。

### A2A

- `executeAgent`：非 nil policy → 继承；nil → 返回错误；registry → `BlockSubAgentTools` 克隆过滤。

### Named agent

- `mcp_servers` 非空 → 只保留列出的 `mcp__<server>__` 工具；空 → 不过滤。
- `list_namedagent` 显示 `mcp_servers`。

### TUI2 restore

- setter 全部注册后，再 `AutoRestoreSessionTeams()`。

### Delivery

- Worktree：`/Volumes/new/ggai/ggcode/.ggcode/worktrees/child-agent-boundary`
- Branch：`feat/child-agent-boundary`，base `origin/main`
- PR：Ready、base `main`、包含 `spec/child-agent-boundary/`
- 主树：无代码改动

### Test contract

- `go test -tags goolm ./internal/tool/... ./internal/subagent/... ./internal/agent/... ./internal/agentruntime/... ./internal/a2a/... ./desktop/wailskit/...`
- 新增测试覆盖 spec FR-014；`make verify-ci` 通过。
