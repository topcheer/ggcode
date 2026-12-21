# Implementation Plan: A2A Introspection TUI2/Daemon（Workstream 5b2c）

**Input**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/a2a-introspect/spec/a2a-introspect/spec.md`

## Summary

把 a2aServer 传入 TUI2 runtime deps；在 swarm manager 就绪后安装 `a2aintrospect.Sources`（Children/Inflight/Plan）；daemon 在 subMgr 创建后安装 Children/Inflight。legacy wiring 不变；其他 face 保持 nil。范围 `cmd/ggcode`/`internal/a2aintrospect`。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm`）
**Primary Dependencies**: `cmd/ggcode`、`internal/a2a`、`internal/a2aintrospect`、`internal/subagent`、`internal/swarm`、`internal/task`
**State Management**: N/A
**Storage**: todo/goal graph 文件 best-effort 读取
**Testing**: Go `testing`；`go test -tags goolm ./cmd/ggcode/... ./internal/a2aintrospect/...`
**Target Platform**: TUI2/daemon + A2A peers
**Constraints**: 不改 A2A 协议/legacy TUI/WebUI/ACP/IM；不新增配置；worktree only

## Project Structure

```text
cmd/ggcode/
├── tui2_open.go        # deps.a2aServer + wire Sources after swarm ready
├── root.go             # pass a2aServer in deps
├── daemon.go           # wire Sources after subMgr
└── *_test.go

internal/a2aintrospect/  # existing helpers; maybe small exported builder
spec/a2a-introspect/
```

## Complexity Tracking

| 关注点 | 处理 | 理由 |
|---|---|---|
| TUI2 提前 return | a2aServer 通过 deps 进入 runOpenTUI | root 的 legacy wiring 不执行 |
| sources 时机 | swarm ready 后安装；daemon subMgr 后 | 需要 manager 引用 |
| nil face | 只填 Children/Inflight/Plan | Sources 省略 nil |

## Research & Decisions

### R-001: deps
- **Decision**: `tui2RuntimeDeps.a2aServer *a2a.Server`；root deps literal 传入 `a2aServer`。
- **Rationale**: runOpenTUI 提前 return，无法复用 legacy wiring。

### R-002: TUI2 Sources
- **Decision**: 在 `wireOpenTUIRuntime` 的 `onSwarmReady` 回调后（swarmMgr 已创建）调用 `wireOpenTUIA2AIntrospector(deps.a2aServer, ag, deps.subMgr, swarmMgr, deps.taskMgr, registry, workingDir)`；实现 Children/Inflight/Plan（teams/board/todos/tasks；goal graph optional）。
- **Rationale**: 最小 face 覆盖 peer 最关心的 children/teams。

### R-003: Daemon
- **Decision**: `daemon.go` 在 `subMgr` 创建后（~632）调用 `wireDaemonA2AIntrospector(a2aSrv, subMgr)`；仅 Children/Inflight；a2aServer nil/A2A disabled 安全。
- **Rationale**: daemon 无 swarm；delegate 子代理可见。

### R-004: 测试
- **Decision**: 抽出纯 builder（输入 subMgr snapshot/swarm/task）测试 children/plan/empty/nil；TUI2/daemon wiring 可单测 helper；legacy 不变。
- **Rationale**: 避免启动完整 A2A server。

## Data Model

无新增持久化；复用 a2a.RuntimeSubagent/RuntimePlan/RuntimeTeamView/RuntimeBoardTask。

## Contracts & Interfaces

- `tui2RuntimeDeps.a2aServer`.
- `wireOpenTUIA2AIntrospector(...)` / `wireDaemonA2AIntrospector(...)`.
- Sources Children/Inflight/Plan; nil-safe.
- legacy `SetIntrospectorV3` 不变。
- 交付 worktree/branch/PR.

## Test Contract

- `go test -tags goolm ./cmd/ggcode/... ./internal/a2aintrospect/...`
- 覆盖 FR-006；`make verify-ci`；pinned gofmt。
