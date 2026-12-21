# Implementation Plan: WebUI Agent 重连快照（Workstream 5b2b）

**Input**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/webui-agent-snapshot/spec/webui-agent-snapshot/spec.md`

## Summary

给 WebUI Server 增加 `AgentSnapshot` + `SetAgentSnapshotFn`；WebSocket 连接建立时在 queue snapshot 后按现有 `subagent_delta/done` 契约推送 agent 快照；TUI2 `wireOpenTUIWebUI` 用 Shell `AgentSnapshot()` 转换接线。无前端改动/新契约。范围 `internal/webui`、`cmd/ggcode/tui2_open.go`、`internal/tui2`（仅接口方法如需）；不改 legacy TUI/ACP/IM/A2A。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm`）
**Primary Dependencies**: `internal/webui`、`internal/tui2`、`cmd/ggcode`
**State Management**: N/A（连接时快照）
**Storage**: N/A
**Testing**: Go `testing`；`go test -tags goolm ./internal/webui/... ./internal/tui2/... ./cmd/ggcode/...`
**Target Platform**: TUI2-hosted WebUI
**Constraints**: 不新增配置；不改前端/契约；worktree only

## Project Structure

```text
internal/webui/
├── server.go             # AgentSnapshot + SetAgentSnapshotFn
├── server_websocket.go   # connect 后发送快照帧
└── *_test.go

cmd/ggcode/tui2_open.go   # wire snapshot fn (Shell.AgentSnapshot)
internal/tui2/agents.go   # existing AgentSnapshot (no change unless interface)
spec/webui-agent-snapshot/
```

## Complexity Tracking

| 关注点 | 处理 | 理由 |
|---|---|---|
| 活跃 agent 表示 | delta kind=text + status line | 复用前端现有 store，无新帧 |
| 终态 | done frame | 关闭 stream |
| 无快照 | no-op | 其他宿主兼容 |

## Research & Decisions

### R-001: WebUI contract
- **Decision**: `webui.AgentSnapshot{ID,Name,Kind,TeamID,Status,Result,IsError,Done,UpdatedAt}`; `Server.SetAgentSnapshotFn`.
- **Rationale**: 与 tui2 `AgentState` 解耦，避免 webui 依赖 tui2。

### R-002: WebSocket frames
- **Decision**: connect 后 `queueSnapshotMsg`，再遍历 snapshot：
  - `Done || Status in {done,failed,cancelled}` → `{"type":"subagent_done","id":..., "result":..., "is_error":...}`；
  - 否则 → `{"type":"subagent_delta","id":..., "kind":"text","text":"[agent <name> <status>]"}`。
- **Rationale**: 前端已处理 delta/done；重连恢复可见性。

### R-003: TUI2 wiring
- **Decision**: `wireOpenTUIWebUI` 设置 `srv.SetAgentSnapshotFn(func() []webui.AgentSnapshot { convert(sh.AgentSnapshot()) })`；`tui2WebUIShell` 接口加 `AgentSnapshot()` 如需。
- **Rationale**: Shell 已聚合 subagent/teammate 状态。

### R-004: 测试/交付
- **Decision**: 单测帧生成/空/未设置；TUI2 转换/wiring；worktree/PR。

## Data Model

- `webui.AgentSnapshot`（连接时临时，不持久化）。
- 复用 `tui2.AgentState`。
- 无 schema/配置变更。

## Contracts & Interfaces

- `Server.SetAgentSnapshotFn(fn)`; nil-safe.
- WebSocket connect: queue snapshot then agent frames.
- TUI2 wiring.
- 现有 `subagent_delta/done` 契约不变。
- 交付 worktree/branch/PR.

## Test Contract

- `go test -tags goolm ./internal/webui/... ./internal/tui2/... ./cmd/ggcode/...`
- 覆盖 FR-006；`make verify-ci`；pinned gofmt。
