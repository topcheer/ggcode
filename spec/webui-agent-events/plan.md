# Implementation Plan: TUI2 WebUI Agent 事件扇出（Workstream 5b1）

**Input**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/webui-agent-events/spec/webui-agent-events/spec.md`

## Summary

给 TUI2 Shell 增加 agent event sink；`wireOpenTUIWebUI` 把 sink 设成 WebUI bridge 的 `BroadcastEvent`；subagent text/reasoning/completion 与 teammate text/idle 转成 `StreamEventSubagentDelta/Done` 广播；done 按 ID exactly-once。范围 `internal/tui2`、`cmd/ggcode/tui2_open.go`、`internal/webui`（转换已有）；不改 legacy TUI/ACP/IM/A2A。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm`）
**Primary Dependencies**: `internal/tui2`、`internal/provider`、`internal/subagent`、`internal/swarm`、`internal/webui`、`cmd/ggcode`
**State Management**: N/A（sink + done map）
**Storage**: N/A
**Testing**: Go `testing`；`go test -tags goolm ./internal/tui2/... ./internal/webui/... ./cmd/ggcode/...`
**Target Platform**: TUI2 + WebUI
**Constraints**: 不新增配置；不改 legacy TUI/ACP/IM/A2A；worktree only

## Project Structure

```text
internal/tui2/
├── shell.go            # agentEventSink + SetAgentEventSink/emit + done dedupe
└── *_test.go

cmd/ggcode/tui2_open.go # wire bridge sink; subagent/swarm callbacks emit events
internal/webui/*        # existing conversion (no change expected)
spec/webui-agent-events/
```

## Complexity Tracking

| 关注点 | 处理 | 理由 |
|---|---|---|
| Done 重复 | doneSent map + mutex per ID | cancel+backfill 双 Complete |
| 无 WebUI | sink nil no-op | TUI 行为不变 |
| 事件映射 | Delta kind text/reasoning; Done Result/IsError | 与既有 WebUI 契约一致 |

## Research & Decisions

### R-001: Shell sink
- **Decision**: Shell 增加 `agentEventSink func(provider.StreamEvent)` + `SetAgentEventSink`；`emitAgentEvent` 在 sink 非空时调用。
- **Rationale**: 不改变 manager callbacks 单槽；WebUI 是可选订阅者。
- **Alternatives**: 覆盖 manager callbacks —— 否决（会丢 TUI 更新）。

### R-002: Bridge wiring
- **Decision**: `wireOpenTUIWebUI` 创建 bridge 后 `sh.SetAgentEventSink(bridge.BroadcastEvent)`。
- **Rationale**: WebUI 连接时才设置；无 WebUI 保持 nil。

### R-003: 事件映射
- **Decision**: subagent `SetOnStreamText` → Delta{ID,Kind:"text",Text}; `SetOnReasoning` → Kind:"reasoning"; `SetOnComplete` → Done{Result,IsError}. swarm `teammate_text` → Delta; `teammate_idle` → Done.
- **Rationale**: 复用 WebUI 现有 `subagent_delta/done` 转换与前端 store。

### R-004: Exactly-once
- **Decision**: Shell 内 `agentDoneSent map[string]bool` + mutex；Done 前检查/标记；Delta 不标记。
- **Rationale**: manager Complete 可能双触发；前端不应重复关闭/渲染。

### R-005: 测试/交付
- **Decision**: fake sink 测试 subagent/teammate delta/done、exactly-once、nil sink、主事件不回归；worktree/PR。

## Data Model

- Shell: `agentEventSink`、`agentDoneSent`（进程内）。
- provider.SubagentEvent 复用（ID/Kind/Text/Result/IsError）。
- 无持久化/无 schema。

## Contracts & Interfaces

- `Shell.SetAgentEventSink(fn)`；nil no-op。
- subagent/teammate callbacks emit Delta/Done。
- Done exactly-once per ID。
- WebUI `streamEventToJSON` 现有转换不变。
- 交付 worktree/branch/PR。

## Test Contract

- `go test -tags goolm ./internal/tui2/... ./internal/webui/... ./cmd/ggcode/...`
- 覆盖 FR-008；`make verify-ci`；pinned gofmt。
