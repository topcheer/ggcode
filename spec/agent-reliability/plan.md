# Implementation Plan: Agent 可靠性与回收（Workstream 4a）

**Input**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/agent-reliability/spec/agent-reliability/spec.md`

## Summary

修复 spawn 拒绝假成功、重复 spawn、TUI2 取消不级联子代理、skill/trial manager 泄漏、TUI2 swarm 非干净退出、async delegate 无 timeout/activity。范围 `internal/subagent`、`internal/tool`、`internal/tui2`、`cmd/ggcode`；不改 legacy TUI；worktree 自动交付/GC 与跨会话 namespace 归 4b。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm`）
**Primary Dependencies**: `internal/subagent`、`internal/tool`、`internal/tui2`、`cmd/ggcode`、`internal/agentruntime`（bon/workflow spawner）
**State Management**: N/A
**Storage**: N/A
**Testing**: Go `testing`；`go test -tags goolm ./internal/subagent/... ./internal/tool/... ./internal/tui2/... ./cmd/ggcode/...`；`make verify-ci`
**Target Platform**: TUI2 + 共享运行时
**Constraints**: 不新增配置；不改 legacy TUI/WebUI/ACP/IM；worktree only

## Project Structure

```text
internal/subagent/
├── manager.go          # synthetic/duplicate 查询、CancelAll 语义
├── runner.go           # 不改
└── *_test.go

internal/tool/
├── spawn_agent.go      # synthetic 检查、重复检查、Launch 不启动
├── use_named_agent.go  # 同上
├── delegate.go         # synthetic 检查、timeout、activity、partial text
├── skill.go            # private manager Shutdown
├── trial_fork.go       # manager Shutdown
└── *_test.go

internal/tui2/
├── shell.go            # subagent cancel hook
└── *_test.go

cmd/ggcode/tui2_open.go # wire cancel hook + swarm Shutdown
internal/agentruntime/bon_orchestrator.go / workflow_orchestrator.go # synthetic 检查
```

## Complexity Tracking

| 关注点 | 处理 | 理由 |
|---|---|---|
| synthetic ID | `subagent.IsSyntheticID` + manager error | 不改 Spawn 签名 |
| 重复 spawn | exact task+description 查询 | 低误报 |
| CancelRun | 只取消 subMgr，不取消 swarm | #5856 persistent teams |
| swarm Shutdown | TUI2 退出 hook | clean footer |

## Research & Decisions

### R-001: Spawn 拒绝
- **Decision**: `SpawnAgentTool.Launch`/`UseNamedAgentTool`/async `DelegateTool`/CandidateSpawner 在 `id := mgr.Spawn(...)` 后检查 `IsSyntheticID`；若 synthetic，读取 `mgr.Get(id)` 的错误并返回 `Result{IsError:true}`，不启动 goroutine/worktree。
- **Rationale**: 消除假成功与阻塞 goroutine。
- **Alternatives**: 改 Manager.Spawn 返回 error —— 改动面大，保留兼容。

### R-002: 重复 spawn
- **Decision**: `Manager.FindActiveByTask(task, description) (*SubAgent, bool)`；`spawn_agent`/`use_namedagent` spawn 前 exact 匹配 pending/running；命中返回已有 ID 错误；终态忽略。
- **Rationale**: 防止同一任务重复消耗预算；不做语义相似度。
- **Alternatives**: 默认队列 —— 否决（改变交互）。

### R-003: TUI2 cancel
- **Decision**: Shell 增加 `SetSubagentCanceler(func())`；`CancelRun` 调用；`wireOpenTUIRuntime` 注入 `deps.subMgr.CancelAll`；不取消 swarm；取消后 silence idle wake。
- **Rationale**: 用户取消应停止子代理；持久化 team 保留（#5856）。
- **Alternatives**: 同时取消 team —— 否决（破坏 persistent teams）。

### R-004: skill/trial shutdown
- **Decision**: `skill.go`/`trial_fork.go` 私有 manager `defer mgr.Shutdown()`。
- **Rationale**: 停止 watchdog/ticker，避免泄漏。

### R-005: swarm clean exit
- **Decision**: TUI2 退出路径 `defer swarmMgr.Shutdown()`（或 shell close hook）；无 team 安全。
- **Rationale**: 写 clean journal footer，避免 restore 误报 crashed。

### R-006: delegate timeout/activity
- **Decision**: async delegate 使用 `context.WithTimeout(mgr.RootContext(), mgr.Timeout())`（或 manager 配置）；text 流调用 `UpdateActivity`；失败时把已收到文本附加到错误/结果。
- **Rationale**: 避免 watchdog 误杀与静默丢输出。

### R-007: 测试/交付
- **Decision**: 覆盖 synthetic、重复、cancel、shutdown、delegate；worktree/PR；不改 legacy。

## Data Model

无新增持久化。`Manager` 增加 active task 查询；Shell 增加 canceler；无 schema 变更。

## Contracts & Interfaces

- `subagent.IsSyntheticID` 在所有 spawn 入口检查。
- `Manager.FindActiveByTask(task, description)`。
- `Shell.SetSubagentCanceler(fn)`；`CancelRun` 调用。
- `skill`/`trial_fork` defer `Manager.Shutdown`。
- TUI2 退出 `swarmMgr.Shutdown`。
- async delegate timeout/activity/partial text。
- 交付 worktree/branch/PR。

## Test Contract

- `go test -tags goolm ./internal/subagent/... ./internal/tool/... ./internal/tui2/... ./cmd/ggcode/...`
- 覆盖 FR-008；`make verify-ci`；pinned gofmt。
