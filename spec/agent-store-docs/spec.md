# Feature Specification: Agent 模板 Store 与文档收尾（Workstream 5c）

**Created**: 2026-12-21
**Status**: Draft
**Input**: Workstream 5 最后收尾：named agent 模板跨进程锁/版本；文档漂移（ARCHITECTURE/delegation/WebUI/ACP/persistent-teams）；入口矩阵/成本精确回滚记录为后续。范围 `internal/subagent` + `docs/`；不改 legacy TUI/WebUI/ACP/IM 代码。

## Overview

named agent 模板以 JSON 文件保存，`TemplateStore` 只有进程内 mutex；两个 ggcode 进程/会话同一 workspace 并发 Save/Delete 会 last-writer-wins 或误删；模板无版本字段。文档仍有漂移：ARCHITECTURE 声称 Esc/Ctrl+C 取消所有 teammate（TUI2 只取消子代理，持久 team 保留）、swarm 依赖在 completed 时放行（现在需要 approved）；delegation 文档描述不存在的 `AggregateResults`；WebUI/ACP 文档未反映 agent 事件扇出/子代理 policy。本特性加模板版本 + 跨进程锁，并修正上述文档。范围 `internal/subagent/template_store.go` + `docs/`；不改前端/协议。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - 模板跨进程安全 (Priority: P1)

两个进程/会话同一 workspace 并发保存/删除 named agent 模板时，不丢更新、不误删；模板带版本字段。

**Acceptance Scenarios**:
1. **Given** 两个 store 实例同一目录，**When** 并发 Save 不同模板，**Then** 两个文件都存在，无 last-writer-wins 丢文件。
2. **Given** 并发 Save 同名模板，**Then** 串行化，最后写入完整 JSON，不出现截断/丢字段。
3. **Given** 并发 Delete/Save 同名，**Then** 串行化，结果确定。
4. **Given** 模板 JSON 无 version，**When** Load，**Then** 视为 version=1；Save 写 version=1。
5. **Given** 锁文件残留超过阈值，**Then** 可安全清理/重试，不永久阻塞。
6. **Given** Save/Delete 成功或失败，**Then** 锁文件被释放。

### User Story 2 - 文档与实现一致 (Priority: P2)

更新 ARCHITECTURE/delegation/webui/acp/persistent-teams 等文档，反映当前取消语义、评审门禁、worktree 自动交付、WebUI 事件/重连快照、ACP 子代理 policy、模板版本/锁。

**Acceptance Scenarios**:
1. **Given** ARCHITECTURE，**Then** 取消语义写明 TUI2 取消子代理、持久 team 保留；swarm 依赖需 approved。
2. **Given** delegation，**Then** 移除不存在的 `AggregateResults`/`NegotiateCapability` 承诺，描述实际 async delegate/timeout/activity。
3. **Given** WebUI/ACP 文档，**Then** 提及 subagent/teammate 事件、重连快照、子代理 policy 继承。
4. **Given** persistent-teams，**Then** clean footer/重分配/评审门禁与实现一致。
5. **Given** 模板存储，**Then** 文档说明 version + 跨进程锁。

### User Story 3 - 安全交付 (Priority: P2)

独立 worktree + 分支 + Ready PR，包含 spec；主树干净。

## Requirements *(mandatory)*

- **FR-001**: `NamedAgentTemplate` 增加 `Version int`（`json:"version,omitempty"`）；Load 0→1；Save 写 1；不破坏旧文件。
- **FR-002**: `TemplateStore.Save/Delete` 使用跨进程锁（同目录 lock 文件，`O_CREATE|O_EXCL` + 重试 + 过期清理），成功后释放；失败也释放。
- **FR-003**: 锁获取超时返回明确错误；不永久阻塞；不改变原子写/同名碰撞语义。
- **FR-004**: 测试覆盖并发 Save/Delete、同名串行、版本 round-trip、旧文件兼容、锁释放/过期。
- **FR-005**: 更新文档：`docs/ARCHITECTURE.md`、`docs/guide/delegation.md`、`docs/guide/webui.md`、`docs/guide/acp.md`、`docs/guide/persistent-teams.md`（按需）、模板存储说明。
- **FR-006**: 不修改前端/协议/legacy TUI/ACP/IM 代码；入口矩阵测试与美元成本精确回滚记录为后续，不在本 PR 伪造实现。
- **FR-007**: 交付 `.ggcode/worktrees/agent-store-docs` + `feat/agent-store-docs` + 包含 spec 的 Ready PR；主树干净。

## Success Criteria

- **SC-001**: 并发 Save/Delete 不丢更新/不误删；锁 100% 释放。
- **SC-002**: 旧模板 Load 兼容；version 0→1、Save=1。
- **SC-003**: 文档与当前实现一致（取消/评审/WebUI/ACP/模板）。
- **SC-004**: 现有测试全绿；build/vet/verify-ci 通过；PR 含 spec，主树干净。

## Assumptions

- 跨进程锁使用 lock 文件 + O_EXCL 重试（无需平台特定 flock）；过期阈值 30s。
- 版本只做 0→1 兼容；不引入迁移框架。
- 入口矩阵/成本精确回滚为后续；文档如实记录。
- 不新增配置；不改前端/协议。

## Open Questions

- 无阻塞性问题：锁实现、版本兼容、文档范围与后续项均已确认。
