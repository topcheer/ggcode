# Implementation Plan: Agent 模板 Store 与文档收尾（Workstream 5c）

**Input**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/agent-store-docs/spec/agent-store-docs/spec.md`

## Summary

给 named agent 模板加 `Version` 兼容（0→1）与跨进程 lock 文件（O_EXCL + 重试 + 过期清理）；修正 ARCHITECTURE/delegation/webui/acp/persistent-teams 文档漂移。范围 `internal/subagent/template_store.go` + `docs/`；不改前端/协议/legacy TUI/ACP/IM。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm`）
**Primary Dependencies**: `internal/subagent`、`internal/util`、`docs/`
**State Management**: N/A
**Storage**: `~/.ggcode/subagents/<workspace-hash>/*.json` + `.lock`
**Testing**: Go `testing`；`go test -tags goolm ./internal/subagent/...`；`make verify-ci`
**Target Platform**: 所有宿主（store 共享）
**Constraints**: 不改前端/协议；不新增配置；worktree only

## Project Structure

```text
internal/subagent/
├── template_store.go   # Version + lock
└── template_store_test.go

docs/
├── ARCHITECTURE.md
├── guide/delegation.md
├── guide/webui.md
├── guide/acp.md
└── guide/persistent-teams.md
spec/agent-store-docs/
```

## Complexity Tracking

| 关注点 | 处理 | 理由 |
|---|---|---|
| 跨进程锁 | `.lock` O_EXCL + 50ms 重试 + 30s stale | 可移植，无平台 syscall |
| 版本 | 0→1 on Load/Save | 旧文件兼容 |
| 锁释放 | defer remove | 异常路径不残留 |

## Research & Decisions

### R-001: Version
- **Decision**: `NamedAgentTemplate.Version int` (`json:"version,omitempty"`); Load 0→1; Save 1.
- **Rationale**: 最小兼容；无迁移框架。

### R-002: 跨进程锁
- **Decision**: `acquireTemplateLock(dir)`：MkdirAll、`os.OpenFile(dir/.lock, O_CREATE|O_EXCL|O_WRONLY, 0600)`；已存在则检查 mtime > 30s 删除重试；50ms 间隔最多 2s；release 删除。Save/Delete 在 `s.mu` 前后顺序：先 lock，再 mu，defer release。
- **Rationale**: 可移植；过期清理避免死锁；原子写保持。
- **Alternatives**: flock/LockFileEx —— 平台分支多；否决。

### R-003: 文档
- **Decision**: 更新取消语义（TUI2 子代理 only，teams persistent）、swarm approved 依赖、delegation 实际 async/timeout/activity、WebUI 事件/重连、ACP 子代理 policy、模板 version/lock。
- **Rationale**: 文档与 10 个 PR 的实现一致。

### R-004: 测试/交付
- **Decision**: 并发/版本/旧文件/锁释放/过期测试；worktree/PR；入口矩阵/成本精确回滚记录为后续。

## Data Model

- `NamedAgentTemplate.Version`（0/1）。
- 模板目录 `.lock`（临时，不持久化）。
- 无其他 schema。

## Contracts & Interfaces

- `Version` JSON 字段；Load/Save 兼容。
- `acquireTemplateLock`/release；Save/Delete 串行化。
- 文档更新。
- 交付 worktree/branch/PR。

## Test Contract

- `go test -tags goolm ./internal/subagent/...`
- 覆盖 FR-004；`make verify-ci`；pinned gofmt。
