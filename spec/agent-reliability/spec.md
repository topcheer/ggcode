# Feature Specification: Agent 可靠性与回收（Workstream 4a）

**Created**: 2026-12-20
**Status**: Draft
**Input**: 主代理/子代理交互 review 的 Workstream 4（可靠性/回收）；只关注 TUI2 + 共享运行时，不改 legacy TUI；worktree 自动交付/GC 与跨会话 namespace 归入 4b；WebUI/ACP/IM 归入 Workstream 5。

## Overview

当前仍有几个可靠性缺口：`Manager.Spawn` 限流/预算拒绝返回 synthetic ID，但 `spawn_agent`/`use_namedagent`/async `delegate` 仍报“已启动”并启动一个阻塞 goroutine；没有重复 spawn 防护；TUI2 取消只取消当前 turn，子代理继续运行；skill fork/trial fork 创建私有 subagent manager 后不 Shutdown，泄漏 watchdog goroutine；TUI2 从不调用 swarm `Shutdown`，正常退出仍写 crash footer；async delegate 没有 manager timeout，text 流不刷新 activity。本特性修复这些点。范围：`internal/subagent`、`internal/tool`、`internal/tui2`、`cmd/ggcode`、`desktop/wailskit`（仅 delegate 超时/activity 如涉及）；不改 legacy TUI。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Spawn 拒绝不再假成功 (Priority: P1)

当 `Manager.Spawn` 因并发/预算/shutdown 拒绝（synthetic `sa-limit-*`/`sa-budget-*`/`sa-shutdown-*`）时，所有 spawn 入口必须返回明确错误，且不启动 goroutine、不创建 worktree。

**Acceptance Scenarios**:
1. **Given** manager 达到并发上限，**When** `spawn_agent`，**Then** 返回 `IsError`，不出现“spawned”文案，不启动 runner goroutine。
2. **Given** `use_namedagent`/async `delegate`/best_of_n/workflow 遇到 synthetic ID，**Then** 同样返回错误，不继续启动。
3. **Given** worktree isolation 请求，**Then** 拒绝时不得创建 worktree/branch。
4. **Given** 正常 spawn，**Then** 行为不变。

### User Story 2 - 重复 spawn 防护 (Priority: P1)

同一 `task` + `description` 已有 pending/running 子代理时，再次 spawn 返回已有 ID 的可操作错误，而不是再启动一个。

**Acceptance Scenarios**:
1. **Given** 相同 task+description 的 running 子代理，**When** 再次 `spawn_agent`，**Then** 返回错误并给出已有 ID，提示 `wait_agent`/`task_output`。
2. **Given** 不相同的 task，**Then** 允许 spawn。
3. **Given** 已有子代理终态，**Then** 允许重新 spawn。
4. **Given** `use_namedagent` 相同 task+name，**Then** 同样防护。

### User Story 3 - TUI2 取消级联到子代理 (Priority: P1)

TUI2 用户取消当前 turn 时，当前 turn 的子代理必须被取消；持久化 team 不被隐式取消（沿用 #5856 的 persistent-team 语义）。

**Acceptance Scenarios**:
1. **Given** TUI2 turn 正在运行且有子代理，**When** CancelRun，**Then** `subMgr.CancelAll()` 被调用，子代理进入 cancelled。
2. **Given** 活跃 team，**When** CancelRun，**Then** team 不被 CancelAll（持久化团队保留），文档说明。
3. **Given** 父代理 turn 正常结束，**Then** 不自动取消子代理（保持现有语义）。
4. **Given** 取消后，**Then** 子代理 idle report 不产生额外唤醒。

### User Story 4 - Skill/trial manager 不泄漏 (Priority: P2)

fork skill 与 trial fork 创建的私有 `subagent.Manager` 在完成后必须 `Shutdown`，停止 watchdog/ticker，释放资源。

**Acceptance Scenarios**:
1. **Given** fork skill 完成/失败，**Then** private manager Shutdown。
2. **Given** trial fork 完成/失败/部分成功，**Then** manager Shutdown。
3. **Given** 多次调用，**Then** 无 goroutine/ticker 泄漏（测试/静态检查）。

### User Story 5 - TUI2 干净退出 (Priority: P2)

TUI2 正常退出时调用 swarm `Shutdown`，写 clean journal footer，避免下次 restore 误报 crashed。

**Acceptance Scenarios**:
1. **Given** TUI2 有活跃 team，**When** 正常退出，**Then** swarm Shutdown 被调用、footer clean。
2. **Given** 退出路径无 team，**Then** 无 panic。
3. **Given** 下次 restore，**Then** 不因正常退出报 crashed（除非确实 crashed）。

### User Story 6 - Async delegate 超时与 activity (Priority: P2)

async `delegate` 使用 manager timeout，并在外部 agent 文本流时刷新 activity，避免 5 分钟 watchdog 误杀；失败保留已收到文本（若可行）。

**Acceptance Scenarios**:
1. **Given** async delegate，**Then** context 带 manager timeout。
2. **Given** 外部 agent 持续输出 text，**Then** activity 被刷新，不被 inactivity watchdog 误杀。
3. **Given** 失败，**Then** 错误包含已收到文本（或明确说明丢弃），不静默丢。

### User Story 7 - 安全交付 (Priority: P2)

独立 worktree + 分支 + Ready PR，包含 spec；主树干净。

## Requirements *(mandatory)*

- **FR-001**: 所有 spawn 入口在 `subagent.IsSyntheticID(id)` 时必须返回错误（含 manager 错误原因），不启动 goroutine/worktree；覆盖 `spawn_agent`、`use_namedagent`、async `delegate`、best_of_n/workflow 的 CandidateSpawner。
- **FR-002**: `Manager` 增加 exact task+description 的 pending/running 重复查询；`spawn_agent`/`use_namedagent` 在 spawn 前检查并返回已有 ID 错误；终态不阻止。
- **FR-003**: TUI2 Shell 增加子代理 cancel hook；`CancelRun` 调用 `subMgr.CancelAll()`；不取消 swarm team；取消后抑制 idle wake。
- **FR-004**: fork skill 与 trial fork 在完成后 `defer mgr.Shutdown()`（覆盖成功/失败/部分成功路径）。
- **FR-005**: TUI2 退出路径调用 `swarmMgr.Shutdown()`（clean footer）；无 team 时安全。
- **FR-006**: async delegate 使用 manager timeout；text 流调用 `UpdateActivity`；失败保留/呈现已收到文本（按实现可行性）。
- **FR-007**: 不新增 CLI flag/配置；不改 legacy TUI/WebUI/ACP/IM。
- **FR-008**: 测试覆盖 synthetic 拒绝、重复 spawn、TUI2 cancel、skill/trial shutdown、swarm shutdown、delegate timeout/activity。
- **FR-009**: 交付 `.ggcode/worktrees/agent-reliability` + `feat/agent-reliability` + 包含 spec 的 Ready PR；主树干净。

## Success Criteria

- **SC-001**: synthetic spawn 100% 返回错误，0 个成功文案/0 个 runner goroutine/0 个 worktree。
- **SC-002**: 相同 task+description running 时 100% 返回已有 ID 错误；终态可重新 spawn。
- **SC-003**: TUI2 CancelRun 100% 调用 subMgr.CancelAll；team 0 个被隐式取消。
- **SC-004**: fork/trial 每次调用 100% Shutdown；无新增 goroutine 泄漏。
- **SC-005**: TUI2 正常退出 100% 写 clean footer（有 team 时）。
- **SC-006**: async delegate 100% 带 timeout；text 流刷新 activity。
- **SC-007**: 现有测试全绿；build/vet/verify-ci 通过；PR 含 spec，主树干净。

## Assumptions

- 持久化 team 不在 CancelRun 时取消（#5856）；显式 `teammate_shutdown`/`team_delete` 才停止。
- 重复 spawn 只做 exact task+description 匹配，不做语义相似度；终态允许重新 spawn。
- worktree 自动交付/GC、跨会话 namespace、WebUI/ACP/IM 归入 4b/5。
- 不改 legacy TUI；desktop Stop 语义对齐不在本 PR（如涉及仅修 delegate）。
- 不新增配置；行为默认生效。

## Open Questions

- 无阻塞性问题：spawn 拒绝、重复防护、TUI2 cancel 语义、manager shutdown、delegate timeout 均已确认。
