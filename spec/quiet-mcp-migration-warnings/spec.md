# Feature Specification: 静默 MCP 迁移告警

**Created**: 2026-12-19
**Status**: Draft
**Input**: User description: "迁移其他agent的mcp工具的warning在实例启动的时候不需要打印系统消息；改这个的时候需要使用 worktree + pr 模式，因为这是一个共享工作区"

## Overview

ggcode 启动时会自动迁移其他 agent（Claude 用户级/项目级配置、agent plugins 等）的 MCP server 配置。遇到同名、重复、无法读取或无效配置时，当前实现会把逐条 warning 作为 TUI system 消息显示在 transcript 顶部，或在 daemon/serve/root/desktop 启动时写入 stderr，造成明显启动噪声（实测一次启动可出现 8 条以上 warning）。

本特性将所有 MCP 迁移诊断（同名/重复跳过、迁移源读取失败、transport 不支持、缺少 command/URL、迁移 info 等）改为**仅写入 debug 日志**，不再输出到任何启动界面或 stderr；迁移本身的合并、去重、持久化、tombstone 语义保持不变；真正的硬错误（如配置保存失败）与项目 MCP 审批/门禁告警继续可见。变更必须通过独立 worktree + 分支 + Ready PR 交付，包含本规格文档，不直接修改共享主树代码。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - 干净启动，无迁移告警噪声 (Priority: P1)

用户启动 tui2 / legacy TUI / plain / daemon / serve，且本机存在其他 agent 的同名 MCP 配置时，启动界面与 stderr 不再出现迁移 warning 或 system 消息。

**Why this priority**: 这是用户直接可见的问题；启动噪声占据 transcript 顶部，干扰对真正重要信息（项目门禁、错误）的注意力。

**Independent Test**: 构造 `~/.claude.json` 与本机 ggcode 配置同名的 8 个 MCP server，启动 tui2，确认 transcript 无 "skipped migrated MCP server" system 行，stderr 无迁移 warning。

**Acceptance Scenarios**:

1. **Given** ggcode 已配置 8 个 MCP server 且 `~/.claude.json` 提供同名项，**When** 启动 tui2，**Then** transcript 不出现任何 "skipped migrated MCP server" / "duplicate of" / 迁移 info 的 system 行，stderr 也无对应输出。
2. **Given** 以 daemon 或 serve 模式启动，**When** 迁移发生同名跳过，**Then** stderr 不输出迁移 warning（debug 日志除外）。
3. **Given** 以 plain 或 legacy TUI 启动，**Then** 启动提示列表不包含迁移 warning 或 info。

---

### User Story 2 - 诊断仍可追溯，硬错误不被吞掉 (Priority: P1)

需要排查迁移问题时，开发者仍能在 debug 日志中看到每条被静默的诊断；真正的硬错误继续阻止启动并报错。

**Why this priority**: 静默不能等于丢失诊断；同时必须避免把"配置保存失败"这类真错误一起静默。

**Independent Test**: 触发同名跳过与一次配置保存失败，确认 debug 日志包含跳过记录、启动仍因保存失败返回错误。

**Acceptance Scenarios**:

1. **Given** 发生同名跳过，**When** 查看 debug 日志，**Then** 存在 category 为 `mcp` 的对应记录，内容包含 server 名与来源。
2. **Given** 配置文件保存失败，**When** 启动，**Then** 启动仍返回错误并可见（不被静默）。
3. **Given** 项目 MCP server 未审批被拦截，**When** 启动，**Then** 项目门禁 warning 仍然显示（不属于迁移诊断）。

---

### User Story 3 - 迁移语义保持不变 (Priority: P2)

用户现有的 MCP 配置合并结果、持久化结果与去重行为与改动前完全一致，只是不再输出提示。

**Why this priority**: 本特性只改可见性，不能改变迁移决策，否则会造成 MCP 服务集合的隐性变化。

**Independent Test**: 对比改动前后 merged server 集合、持久化结果与 tombstone 行为；使用现有迁移测试验证。

**Acceptance Scenarios**:

1. **Given** 迁移源与显式配置同名，**When** 合并，**Then** 保留显式（ggcode）配置并跳过迁移项，结果与改动前一致。
2. **Given** 存在可迁移的新 server，**When** 启动/持久化，**Then** 仍会合并并写入配置。
3. **Given** `DeletedMCPServers` tombstone，**When** 合并，**Then** 语义不变。

---

### User Story 4 - 安全的交付流程（工程约束） (Priority: P2)

变更在独立 worktree 中完成，通过分支推送并创建 Ready PR；共享主树不产生代码改动。

**Why this priority**: 当前工作区被多个 agent 共享，直接在主树修改会增加冲突与互相破坏的风险。

**Independent Test**: 检查 worktree 路径、分支、PR 链接，以及主树 `git status` 是否只有 spec 文档改动。

**Acceptance Scenarios**:

1. **Given** 实现开始，**Then** 在 `.ggcode/worktrees/quiet-mcp-migration-warnings` 创建 worktree，分支 `fix/quiet-mcp-migration-warnings`，基于 `origin/main`。
2. **Given** 实现完成，**Then** 主树没有代码文件改动（仅 spec 文档）。
3. **Then** 推送分支并创建 Ready PR（base `main`），PR 包含代码修复与 `spec/quiet-mcp-migration-warnings/` 文档。

### Edge Cases

- 迁移源文件不可读/JSON 损坏：仅 debug 日志，不影响启动。
- 多个迁移源产生大量诊断：无需聚合，全部静默。
- debug 日志不可写/未启用：启动仍保持静默，日志失败不得阻塞或打印。
- desktop/wailskit 启动路径：同样静默迁移诊断。
- `ggcode mcp` 显式命令：迁移诊断静默，但项目审批/状态相关 warning 与错误保留。
- `PersistUserClaudeServers` 返回错误（如保存失败）：保持致命错误行为。
- 项目门禁 warning（blocked/unapproved/approvals unreadable/env bypass）：保持可见，不受本特性影响。

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: MCP 迁移路径产生的所有诊断（同名已存在、duplicate、迁移源读取失败、缺少 command/URL、不支持的 transport、迁移成功 info）**禁止**写入 stdout/stderr，也**禁止**进入任何启动 system 消息/notice。
- **FR-002**: 每条被静默的诊断必须写入 debug 日志（category 为 `mcp`），保留原始消息内容与来源信息。
- **FR-003**: 迁移的合并、去重、持久化、tombstone 语义必须保持不变。
- **FR-004**: 硬错误（例如配置保存失败）必须继续可见并保持失败语义，不得被静默。
- **FR-005**: 项目 MCP 审批/门禁告警必须保持可见，不受本特性影响。
- **FR-006**: 静默必须覆盖所有入口：tui2 启动通知、legacy TUI/plain 启动提示、daemon、serve、root 交互启动、desktop/wailskit，以及显式 `ggcode mcp` 命令。
- **FR-007**: `ggcode mcp` 命令仍需显示项目 MCP server 的审批/状态 warning 与错误。
- **FR-008**: 不需要新增用户可见开关；静默为默认行为。
- **FR-009**: 测试必须更新/新增，覆盖：公共 API 不再返回迁移诊断、迁移结果不变、项目门禁 warning 仍存在。
- **FR-010**: 交付必须使用独立 worktree（`.ggcode/worktrees/quiet-mcp-migration-warnings`）与分支（`fix/quiet-mcp-migration-warnings`，基于 `origin/main`），并创建包含 spec 文档的 Ready PR（base `main`）；禁止在主树直接提交代码改动。

### Key Entities *(include if feature involves data)*

- **MCP 迁移诊断（Migration Diagnostic）**：合并/持久化其他 agent MCP 配置时产生的消息；包含来源、级别（warning/info）与文本。
- **启动通知（Startup Notice）**：用户可见的启动消息通道，包括 tui2 system 行、legacy TUI notice、stderr 行。
- **Debug 日志条目（Debug Log Entry）**：按 category 记录的诊断，供排查使用。
- **迁移结果（Migration Result）**：合并后的 server 列表与持久化标志；语义保持不变。

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: 在 8 个同名迁移 server 的场景下，tui2 启动的迁移相关 system 行从 8 条降为 0 条，stderr 迁移 warning 行从 8 条降为 0 条。
- **SC-002**: 被静默的诊断 100% 可在 debug 日志（category=mcp）中找到。
- **SC-003**: 未审批项目 server 的门禁 warning 仍 100% 显示。
- **SC-004**: 迁移合并/持久化/tombstone 相关测试结果与改动前一致，全部现有测试通过。
- **SC-005**: 存在一个来自独立 worktree/分支的 Ready PR，包含代码与 spec 文档，且主树无代码改动。

## Assumptions

- "迁移诊断"特指 `internal/mcp/migration.go` 合并/持久化/加载路径产生的消息，不包含项目 MCP 门禁/审批 warning。
- 需要迁移细节的用户通过 debug 日志排查；本特性不提供 `/mcp` 面板展示或启动汇总。
- debug 日志写入失败不得影响启动，也不得回退为 stderr 输出。
- worktree 路径与分支名采用已确认的 `.ggcode/worktrees/quiet-mcp-migration-warnings` 与 `fix/quiet-mcp-migration-warnings`，PR base 为 `main`。
- 不新增 CLI flag 或配置项，静默为默认行为。

## Open Questions

- 无阻塞性问题：静默方式、静默范围、生效入口与 PR 形式均已在需求澄清阶段确认。
