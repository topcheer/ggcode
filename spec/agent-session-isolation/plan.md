# Implementation Plan: Agent 跨会话隔离与可观测（Workstream 5a）

**Input**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/agent-session-isolation/spec/agent-session-isolation/spec.md`

## Summary

给 subagent Manager 增加 session 作用域：`SetSession` 取消旧 pending/running、丢弃旧 idle reports、per-session max_total；Spawn/List/Find/Send/Cancel/idle report 按 session 过滤。TUI2/desktop 的 subagent/swarm 用量回滚父 token budget；`list_agents` 显示 model/tokens；新增 receipts sweep；TUI2 agent map 清理终态；修正 max_concurrent 文档。范围 `internal/subagent`、`internal/tool`、`internal/tui2`、`cmd/ggcode`、`desktop/wailskit`；不改 legacy TUI。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm`）
**Primary Dependencies**: `internal/subagent`、`internal/tool`、`internal/tui2`、`cmd/ggcode`、`desktop/wailskit`、`internal/agent`
**State Management**: N/A
**Storage**: receipts 文件 sweep；无 schema
**Testing**: Go `testing`；`go test -tags goolm ./internal/subagent/... ./internal/tool/... ./internal/tui2/... ./cmd/ggcode/... ./desktop/wailskit/...`
**Target Platform**: TUI2 + shared runtime; legacy TUI 不改
**Constraints**: 不新增配置；未设置 session 时兼容；worktree only

## Project Structure

```text
internal/subagent/
├── manager.go          # session fields, SetSession, spawn/list/filter, per-session counters
├── idle_report.go      # IdleReport.SessionID, drain filter
├── runner.go           # token accumulation
└── *_test.go

internal/tool/
├── list_agents.go      # model/tokens display
├── wait_agent.go       # session-aware ID errors (manager)
└── *_test.go

internal/tui2/
├── agents.go           # agentOrder cap/prune
└── *_test.go

cmd/ggcode/
├── tui2_open.go        # SetSession wiring, OnUsage delegated rollup
└── root.go             # receipts sweep startup

desktop/wailskit/chat.go # delegated usage rollup (subagent/swarm)
docs/guide/configuration.md # max_concurrent 0=16
```

## Complexity Tracking

| 关注点 | 处理 | 理由 |
|---|---|---|
| session 切换取消 | SetSession 取消旧 pending/running、丢弃 reports | one-shot 不跨 session |
| 兼容 | 未设置 session 时不隔离 | desktop/ACP 旧路径 |
| usage 回滚 | OnUsage 同时 RecordUsage + RecordDelegatedTokenUsage | 父预算正确 |
| agent map | UI 终态上限 50 | 不改 manager 记录 |

## Research & Decisions

### R-001: Session 模型
- **Decision**: `SubAgent.SessionID`；`Manager.sessionID`、`spawnedBySession map[string]int`；`SetSession(id)` 变化时取消旧 pending/running、`dropIdleReportsForSession(old)`、`List`/`Find`/`Send`/`Cancel` 过滤当前 session；空 session 兼容。
- **Rationale**: 关闭跨 session 泄漏；per-session max_total。
- **Alternatives**: 每个 session 一个 manager —— 改动大；否决。

### R-002: Host wiring
- **Decision**: TUI2 在 `activateTUISession`/rebind/new/delete 调 `deps.subMgr.SetSession(ag.SessionID())`；desktop/ACP 可选设置（未设置保持兼容）。
- **Rationale**: 默认终端 TUI2 先闭环。

### R-003: 委派用量
- **Decision**: TUI2 `OnUsage` 闭包在 `backend.RecordUsage` 后调用 `ag.RecordDelegatedTokenUsage(in,out)`；swarm 同样；desktop 用 `b.agent`；成本限制若无法精确同步，文档说明 token budget 已回滚。
- **Rationale**: 父 token budget 计入子花费。

### R-004: list_agents model/tokens
- **Decision**: `SubAgent`/Snapshot 增加 InputTokens/OutputTokens（可选 cached read/write）；runner OnUsage 累计；`list_agents` 打印 Model/Tokens。
- **Rationale**: 可观测；不改变 manager 生命周期。

### R-005: Receipts/agent map
- **Decision**: `subagent.SweepResultReceipts(maxAge)` 扫描 `~/.ggcode/subagent-results`，删除 mtime 超过 30 天的 `*.txt`；启动时（root/tui2 路径）调用。TUI2 `agents.go` 对终态 agentOrder 上限 50，超出按最旧清理，不影响 manager。
- **Rationale**: 磁盘/内存不无限增长。

### R-006: docs
- **Decision**: `docs/guide/configuration.md` 把 `max_concurrent: 0` 改为“默认 16”，与代码一致；测试 pin 0=16（如已有）。
- **Rationale**: 消除文档误导。

### R-007: 测试/交付
- **Decision**: session 隔离/切换/旧 report/per-session budget、usage 回滚、list_agents、receipts、agent map、docs；worktree/PR；不改 legacy。

## Data Model

- `SubAgent.SessionID`、`InputTokens`、`OutputTokens`（可选 CachedRead/Write）；Snapshot 同步。
- `IdleReport.SessionID`。
- Manager：`sessionID`、`spawnedBySession`；无持久化。
- TUI2 agentOrder 上限常量 50。

## Contracts & Interfaces

- `Manager.SetSession(id)`；`Spawn` 打 session；`List`/`FindActiveByTask`/`SendToAgent`/`Cancel` 过滤。
- `IdleReport.SessionID`；drain 过滤。
- `OnUsage` 回滚 `RecordDelegatedTokenUsage`。
- `list_agents` Model/Tokens。
- `SweepResultReceipts(maxAge)`。
- `docs/guide/configuration.md` 0=16。
- 交付 worktree/branch/PR。

## Test Contract

- `go test -tags goolm ./internal/subagent/... ./internal/tool/... ./internal/tui2/... ./cmd/ggcode/... ./desktop/wailskit/...`
- 覆盖 FR-012；`make verify-ci`；pinned gofmt。
