# Implementation Plan: ACP 子代理 Policy 继承（Workstream 5b2a）

**Input**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/agent-introspect-policy/spec/acp-subagent-policy/spec.md`

## Summary

给 ACP `SessionRuntime` 增加 permission policy provider；`AgentLoop` 创建 `al.policy` 后注入；子代理 `agentFactory` 在 spawn 时读取并 `SetPermissionPolicy`，不安装 approval handler（Ask fail-closed）。范围 `internal/acp`；不改 legacy TUI/WebUI/IM/A2A。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm`）
**Primary Dependencies**: `internal/acp`、`internal/agent`、`internal/permission`、`internal/subagent`
**State Management**: N/A（provider + mutex）
**Storage**: N/A
**Testing**: Go `testing`；`go test -tags goolm ./internal/acp/...`；`make verify-ci`
**Target Platform**: ACP（IDE）
**Constraints**: 不改主 agent/工具注册；不新增配置；worktree only

## Project Structure

```text
internal/acp/
├── session_runtime.go  # provider 字段/Set/读取；agentFactory 继承
├── agent_loop.go       # al.policy 创建后注入 provider
└── *_test.go
spec/acp-subagent-policy/
```

## Complexity Tracking

| 关注点 | 处理 | 理由 |
|---|---|---|
| provider 生命周期 | AgentLoop 注入，runtime mutex 读取 | loop 创建在 runtime 之后 |
| 未设置兼容 | nil → 保持现状 + debug | 不破坏旧路径 |
| Ask | 不设 approval handler | fail-closed，与 W1 一致 |

## Research & Decisions

### R-001: Provider
- **Decision**: `SessionRuntime` 增加 `policyMu` + `policyProvider func() permission.PermissionPolicy`；`SetPermissionPolicyProvider` / `permissionPolicy()`。
- **Rationale**: runtime 创建早于 AgentLoop；provider 延迟解析。

### R-002: AgentLoop 注入
- **Decision**: `AgentLoop` 在 `al.policy = sessionPermissionPolicy(...)` 后调用 `session.Runtime().SetPermissionPolicyProvider(func() permission.PermissionPolicy { return al.policy })`（若 runtime 非 nil）。
- **Rationale**: 子代理 spawn 时读取当前 policy（mode 切换跟随）。

### R-003: Factory 继承
- **Decision**: `SessionRuntime.registerAgents` 的 `agentFactory` 中 `a := agent.NewAgent(...)` 后，若 `policy := rt.permissionPolicy(); policy != nil { a.SetPermissionPolicy(policy) }`；不设 approval handler；nil 时 debug。
- **Rationale**: 与 W1 的 child factory 语义一致。

### R-004: 测试
- **Decision**: 单元测试 provider 设置/读取、child factory 继承、bypass 跟随、nil 兼容、Ask fail-closed（可复用 agent gate 测试）。
- **Rationale**: 安全边界必须 pin。

### R-005: 交付
- **Decision**: worktree/PR；不改 legacy/ACP 主 agent。

## Data Model

- `SessionRuntime.policyProvider` + mutex（进程内，不持久化）。
- 无 schema 变更。

## Contracts & Interfaces

- `SessionRuntime.SetPermissionPolicyProvider(fn)`.
- `AgentLoop` 注入 `al.policy`.
- `agentFactory` child `SetPermissionPolicy` when non-nil.
- No approval handler.
- 交付 worktree/branch/PR.

## Test Contract

- `go test -tags goolm ./internal/acp/...`
- 覆盖 FR-006；`make verify-ci`；pinned gofmt。
