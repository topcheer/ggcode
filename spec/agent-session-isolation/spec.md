# Feature Specification: Agent 跨会话隔离与可观测（Workstream 5a）

**Created**: 2026-12-21
**Status**: Draft
**Input**: Workstream 5 的第一部分：跨会话隔离、委派用量回滚、list_agents 可观测、receipts 清理、TUI2 agent map 增长、max_concurrent 文档；前端事件扇出归 5b，模板 store/文档漂移归 5c。

## Overview

subagent Manager 是进程级单例，session 切换后旧子代理仍可被 list/cancel/message，旧 idle report 可注入新 session，`max_total` 不是 per-session；TUI2/desktop 的子代理/teammate token 用量只记 session usage，不进入父 agent 的 token budget；`list_agents` 不显示 model/token；`~/.ggcode/subagent-results/*.txt` receipts 永不清理；TUI2 `agentOrder` 不清理终态 agent；`max_concurrent: 0` 文档说 unlimited，代码实际默认 16。本特性闭合这些点。范围 `internal/subagent`、`internal/tool`、`internal/tui2`、`cmd/ggcode`、`desktop/wailskit`；不改 legacy TUI；前端事件扇出/模板 store/文档整体漂移归 5b/5c。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Session 隔离 (Priority: P1)

Manager 按当前 session 隔离子代理：切换 session 后旧 session 的 agent 不再 list/cancel/message，旧 idle report 不注入新 session，`max_total` 按 session 计数；旧 pending/running 在切换时取消。

**Acceptance Scenarios**:
1. **Given** session A 有 running 子代理，**When** `SetSession(B)`，**Then** A 的 pending/running 被取消，A 的 terminal 记录不再 list，A 的 idle reports 被丢弃。
2. **Given** session B，**Then** `list_agents`/`wait_agent`/`send_message`/`cancel_agent` 只看到 B 的 agent；A 的 ID 返回“not found in this session”。
3. **Given** 未调用 `SetSession`（desktop/ACP 旧路径），**Then** 行为保持现状（兼容）。
4. **Given** session A 用满 max_total，**When** 切到 B，**Then** B 的计数独立重置。
5. **Given** TUI2 启动/切换 session，**Then** 调用 `SetSession` 并清理旧队列。

### User Story 2 - 委派用量回滚到父预算 (Priority: P1)

TUI2/desktop 的 subagent 与 swarm 用量在记录 session usage 的同时调用父 agent `RecordDelegatedTokenUsage`，使父 token budget 能计入子代理花费；成本限制尽量同步。

**Acceptance Scenarios**:
1. **Given** TUI2 子代理产生 usage，**Then** `backend.RecordUsage` 与 `ag.RecordDelegatedTokenUsage` 都被调用。
2. **Given** TUI2 swarm teammate 产生 usage，**Then** 同样回滚。
3. **Given** desktop 子代理/teammate usage，**Then** 回滚到 `b.agent`。
4. **Given** 父预算接近上限，**Then** 子代理花费使其正确触发 winding down（token budget）。

### User Story 3 - list_agents 可观测与 receipts 清理 (Priority: P2)

`list_agents` 显示 model 与每 agent token 用量；subagent runner 累计 usage；启动时清理过期 receipts；TUI2 agent map 不再无限增长。

**Acceptance Scenarios**:
1. **Given** 子代理有 usage，**Then** `list_agents` 显示 model 与 input/output tokens。
2. **Given** `~/.ggcode/subagent-results` 有过期 receipt，**When** 启动 sweep，**Then** 删除超过 30 天的文件，不删新文件。
3. **Given** TUI2 多次 spawn，**Then** 终态 agentOrder 有上限/清理，内存不无限增长。
4. **Given** 旧 agent 被清理，**Then** 不影响 wait_agent 的 manager 记录（仅 UI map）。

### User Story 4 - max_concurrent 文档一致 (Priority: P2)

`subagents.max_concurrent: 0` 的文档与代码一致（代码默认 16，不是 unlimited）。

**Acceptance Scenarios**:
1. **Given** 配置文档，**Then** 写明 0 = 默认 16（或代码改为 unlimited，但本特性选择文档修正）。
2. **Given** 现有测试，**Then** 0=16 行为保持并 pinned。

### User Story 5 - 安全交付 (Priority: P2)

独立 worktree + 分支 + Ready PR，包含 spec；主树干净。

## Requirements *(mandatory)*

- **FR-001**: `subagent.SubAgent` 增加 `SessionID`；`Snapshot`/`StatusInfo` 暴露；`Manager` 增加当前 session、per-session spawn 计数。
- **FR-002**: `Manager.SetSession(id)`：若有变化，取消旧 session pending/running、丢弃旧 idle reports；terminal 记录按 session 过滤（或清理）；重置新 session 计数；为空时保持兼容。
- **FR-003**: `Spawn` 打上当前 session；`maxTotal`/`maxConcurrent` 计数按 session；`List`/`FindActiveByTask`/`SendToAgent`/`Cancel`/`wait_agent`/`list_agents` 只操作当前 session（未设置 session 时兼容）。
- **FR-004**: `IdleReport` 增加 SessionID；`DrainIdleReportsSince`/`Silence` 按 session 过滤；旧 session report 不注入新 session。
- **FR-005**: TUI2 在启动/切换/新建/删除 session 时调用 `SetSession`（`activateTUISession`/rebind），并清理旧队列；desktop/ACP 可选设置。
- **FR-006**: TUI2/desktop 的 subagent/swarm `OnUsage` 同时调用父 agent `RecordDelegatedTokenUsage`；成本限制如可行同步（否则文档说明）。
- **FR-007**: `SubAgent`/`Snapshot` 增加 InputTokens/OutputTokens（可选 cached）；runner 在 OnUsage 累计；`list_agents` 显示 Model/Tokens。
- **FR-008**: 新增 `subagent.SweepResultReceipts(maxAge)`，启动时清理 `~/.ggcode/subagent-results` 过期文件（30 天）；不删新文件。
- **FR-009**: TUI2 `agentOrder`/agent map 对终态 agent 设置上限/清理（例如 50），不影响 manager 记录。
- **FR-010**: 修正 `max_concurrent: 0` 文档为默认 16；必要时 pin 测试。
- **FR-011**: 不新增 CLI flag/配置；不改 legacy TUI；WebUI/ACP/IM 事件扇出/模板 store 归 5b/5c。
- **FR-012**: 测试覆盖 session 隔离/切换取消/旧 report 丢弃/per-session budget、usage 回滚、list_agents、receipts sweep、agent map prune。
- **FR-013**: 交付 `.ggcode/worktrees/agent-session-isolation` + `feat/agent-session-isolation` + 包含 spec 的 Ready PR；主树干净。

## Success Criteria

- **SC-001**: 切换 session 后旧 session agent 0 个可见/可操作；旧 idle report 0 个注入；旧 running 100% 取消。
- **SC-002**: per-session max_total 独立；未设置 session 时行为不变。
- **SC-003**: TUI2/desktop 子代理/teammate usage 100% 回滚到父 token budget。
- **SC-004**: list_agents 100% 显示 model/tokens；receipts 过期清理、新文件保留；TUI2 map 有上限。
- **SC-005**: 文档与 0=16 行为一致；现有测试全绿；build/vet/verify-ci 通过；PR 含 spec，主树干净。

## Assumptions

- session 隔离在 host 调用 `SetSession` 时启用；未调用的旧路径保持兼容。
- 切换 session 取消旧 pending/running 子代理（one-shot 不跨 session）；持久化 team 由 3b/#5856 语义处理，不在本特性取消。
- 委派成本限制若无法精确同步，至少 token budget 回滚，并在文档说明。
- receipts sweep 30 天；TUI2 agent map 上限 50（常量）。
- WebUI/ACP/IM 事件扇出、模板 store 锁/版本、docs 整体漂移归 5b/5c。

## Open Questions

- 无阻塞性问题：session 隔离、usage 回滚、observability、receipts、文档修正均已确认。
