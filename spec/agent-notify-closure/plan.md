# Implementation Plan: Agent 通知与消息闭环（Workstream 2）

**Input**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/agent-notify-closure/spec/agent-notify-closure/spec.md`

## Summary

在 TUI2 与共享运行时闭合通知/消息循环：TUI2 监听 subagent idle report 并在空闲时发起一次批量 digest turn；leader inbox 生产注册修正 + TUI2 注册 report/inbox + agent 每 turn 自动注入 pending reports；teammate 完成摘要回退到 leader inbox；teammate prompt 注入 team_id；`send_message` 使用真实 actor 并拒绝向终态子代理发送。范围仅 TUI2 + 共享代码；不改 legacy TUI；WebUI/ACP/IM 扇出留给 Workstream 5。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm`）
**Primary Dependencies**: `internal/tui2`、`internal/subagent`、`internal/agent`、`internal/swarm`、`internal/tool`、`cmd/ggcode/tui2_open.go`、`internal/agentruntime/prompt.go`
**State Management**: N/A（进程内队列/时间戳）
**Storage**: N/A（leader inbox 仍为进程内存）
**Testing**: Go `testing`；`go test -tags goolm ./internal/tui2/... ./internal/subagent/... ./internal/agent/... ./internal/swarm/... ./internal/tool/... ./cmd/ggcode/...`；`make verify-ci`
**Target Platform**: TUI2（主终端）；legacy TUI 不改
**Constraints**: 不改 `go.mod`；不新增 CLI flag；不做 WebUI/ACP/IM 扇出；所有改动仅在 worktree

## Project Structure

```text
internal/tui2/
├── shell.go                 # lastTurnEndedAt、idle wake 入口
├── subagent_notify.go       # (new) idle digest + wake 调度
└── *_test.go                # wake/digest 测试

internal/agent/
└── leader_inbox_notify.go   # (new) SetLeaderInboxFeed + turn-start 自动注入

internal/subagent/
└── idle_report.go           # 复用/新增 digest 格式化 helper

internal/swarm/
├── manager.go               # SetDoneSummarySink
└── idle_runner.go           # done summary fallback

internal/tool/
├── leader_inbox.go          # 注册 leader:true；sender/actor
├── send_message.go          # actor attribution
└── send_message/manager 测试

cmd/ggcode/tui2_open.go      # idle wake 接线、leader inbox feed 接线、report/inbox 注册、done sink
internal/agentruntime/prompt.go # team_id 注入
docs/guide/multi-agent-modes.md / persistent-teams.md # 更新
```

**Structure Decision**: 沿用现有包；TUI2 负责终端唤醒，agent 负责 turn-start 注入，swarm 通过回调向 host 报告 done summary，避免 tool↔swarm 循环依赖。

## Complexity Tracking

| 关注点 | 处理 | 理由 |
|---|---|---|
| idle report 重复唤醒 | `DrainIdleReportsSince(lastTurnEndedAt)` + consume-once | 复用 #5700 语义 |
| leader inbox 自动注入 | agent feed + consume-once map | 与 subagent completion feed 对称 |
| swarm→tool 依赖 | done summary 用 callback sink | 避免 import cycle |
| sender 归属 | `util.ActorFromContext` + 兼容 fallback | 不破坏现有调用 |

## Research & Decisions

### R-001: TUI2 idle wake
- **Decision**: `Shell` 增加 `lastTurnEndedAt`（finishTurn 设置）；新增 `StartSubagentIdleWake(mgr)`，监听 `mgr.IdleWakeCh()`，在 UI 线程检查 `!s.running`，`DrainIdleReportsSince(lastTurnEndedAt)`，用一条 digest 调用 `startTurn`/外部提交；digest 复用/新增 `subagent.FormatIdleReportDigest`。
- **Rationale**: 复用 #5700 idle report 与 TUI2 现有 turn API；批量合并避免 N 次唤醒。
- **Alternatives**: 每次 report 各自唤醒 —— 否决（成本高）；在 manager 回调里直接 startTurn —— 否决（非 UI 线程）。

### R-002: Leader inbox feed
- **Decision**: `Agent` 新增 `SetLeaderInboxFeed(func() []LeaderInboxEntry)` + `injectLeaderInboxReports()`，在 conversation loop 起点调用；TUI2 用 `tool.LeaderInboxStore.Drain(sessionID)` 提供 feed。`LeaderInboxTool` 注册改 `leader:true`；TUI2 注册 `ReportToLeaderTool`/`LeaderInboxTool`。
- **Rationale**: 与 subagent completion feed 对称；手动 drain 保留；consume-once 由 Drain 保证。
- **Alternatives**: 只修 tool 注册、不自动注入 —— 否决（leader 仍需主动轮询）。

### R-003: Teammate done summary
- **Decision**: `swarm.Manager` 增加 `SetDoneSummarySink(func(teamID, teammateID, taskID, summary string))`；`sendDoneSummaryToLeader` 在 leader 非 teammate/为空时调用 sink；TUI2 把 sink 接到 leader inbox Push。
- **Rationale**: 解决默认 team leader 不是 teammate 的静默丢失；不引入 swarm→tool 依赖。
- **Alternatives**: 强制 leader 必须是 teammate —— 否决（改变 team 模型）。

### R-004: team_id prompt
- **Decision**: `BuildTeammateSystemPrompt` 增加 teamID 参数（或 `SubAgentPromptContext.TeamID`），所有 call sites 传入；prompt 明确 `team_id` 与 board/teammate 工具用法。
- **Rationale**: teammate 当前只知道 team name，无法直接调用需要 team_id 的工具。
- **Alternatives**: 靠错误信息回传 team ID —— 否决（多一轮、脆弱）。

### R-005: sender attribution
- **Decision**: `send_message` 优先 `util.ActorFromContext(ctx)` 作为 From；无 actor 时保持 `"leader"`/`"main"`。
- **Rationale**: teammate/子代理发送消息不再被误标为 leader。
- **Alternatives**: 新增 From 参数 —— 否决（可由调用方伪造）。

### R-006: terminal send_message
- **Decision**: `Manager.SendToAgent` 在 agent 非 running/pending 时返回明确错误；`send_message` 直接呈现。
- **Rationale**: 消除静默 dead letter。
- **Alternatives**: 保留成功文案但提示 —— 否决（仍是假成功）。

### R-007: 范围与交付
- **Decision**: 不改 legacy TUI/WebUI/ACP/IM；worktree + Ready PR；pinned gofmt/vet/verify-ci；spec 入库。
- **Rationale**: 用户明确 tui2-only；保持 PR 可控。

## Data Model

- **IdleReport**（既有）：ID/Name/Failed/Summary/Timestamp。
- **LeaderInboxEntry**（agent 侧）：From/Kind/Summary/Content/Seq；feed 返回并 consume-once。
- **DoneSummarySink**：`func(teamID, teammateID, taskID, summary string)`。
- **lastTurnEndedAt**：TUI2 Shell 时间戳，用于 idle wake cutoff。

## Contracts & Interfaces

- `subagent.FormatIdleReportDigest([]IdleReport) string`（或等价 helper）：批量 digest 文本。
- `Shell.StartSubagentIdleWake(*subagent.Manager)`：监听 idle wake，安全地发起 digest turn。
- `Agent.SetLeaderInboxFeed(func() []LeaderInboxEntry)`；loop 起点自动注入。
- `swarm.Manager.SetDoneSummarySink(...)`；done summary fallback。
- `BuildTeammateSystemPrompt(..., teamID)`；teammate prompt 含 team_id。
- `SendToAgent` 终态错误；`send_message` actor 归属。

## Test Contract

- `go test -tags goolm ./internal/tui2/... ./internal/subagent/... ./internal/agent/... ./internal/swarm/... ./internal/tool/... ./cmd/ggcode/...`
- 覆盖：idle wake 单次/批量/运行中/取消；leader inbox 注册/注入/consume-once；done summary fallback；team_id prompt；sender 归属；terminal send_message。
- `make verify-ci` 通过；pinned gofmt 干净。
