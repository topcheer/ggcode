# Feature Specification: Worktree 交付与回收（Workstream 4b）

**Created**: 2026-12-20
**Status**: Draft
**Input**: Workstream 4 的剩余部分：worktree 自动交付/GC；只关注工具层与 TUI2；跨会话 namespace、WebUI/ACP/IM 归入 Workstream 5。

## Overview

当前 `spawn_agent` 的 `isolation:"worktree"` 只创建 worktree/branch，不在子代理完成时提交改动；`merge_worktree` 只合并 branch，因此子代理只编辑不 commit 时，父代理会“Already up to date”并静默丢失工作。worktree base 优先 origin/main，而不是父代理当前 HEAD，子代理看不到父代理本地提交。也没有 stale worktree/branch GC，长期工作区会累积 `.ggcode/worktrees/agent-*` 与分支。

本特性：子代理在隔离 worktree 完成时自动提交 dirty 改动（并让 `wait_agent`/`list_agent` 可见）；worktree base 改为优先 HEAD（回退 origin/main/main/master）；新增 `worktree_gc` 工具（dry-run 默认）安全清理已完成/已合并的 stale agent worktree 与分支。范围 `internal/subagent`、`internal/tool`、`cmd/ggcode`；不改 legacy TUI。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - 隔离 worktree 自动提交 (Priority: P1)

subagent 在 isolation=worktree 下完成时，如果 worktree 有未提交改动，自动 commit 到子代理分支，使 `merge_worktree` 能真正交付。

**Acceptance Scenarios**:
1. **Given** 子代理在 worktree 里修改文件且未 commit，**When** run 完成（成功/失败/取消），**Then** 自动 commit，commit message 含 subagent ID/task。
2. **Given** 无改动，**Then** 不产生空 commit。
3. **Given** 自动 commit 失败（identity/hook），**Then** 记录 debug，run 结果不因此失败；`wait_agent` 报告 dirty/失败原因。
4. **Given** `wait_agent`/`list_agent`，**Then** 显示 worktree 路径、dirty 状态、最后 commit。
5. **Given** `merge_worktree`，**Then** 能合并自动提交的改动。

### User Story 2 - Worktree base 优先 HEAD (Priority: P2)

隔离 worktree 默认基于父代理当前 HEAD（包含本地提交），而不是 origin/main；远程不可用/无 main 时回退 HEAD/main/master。

**Acceptance Scenarios**:
1. **Given** 父仓库在 feature 分支且有本地提交，**When** 创建 agent worktree，**Then** base 是 HEAD（含本地提交）。
2. **Given** HEAD 不可用，**Then** 回退 origin/main/main/master，并给出 note。
3. **Given** 文档/工具描述，**Then** 与实际 base 一致。

### User Story 3 - Worktree GC (Priority: P2)

新增 `worktree_gc` 工具，默认 dry-run，按阈值清理已完成/已合并的 stale agent worktree 与分支；dirty/当前/非 agent worktree 不删除。

**Acceptance Scenarios**:
1. **Given** stale agent worktree（超过阈值、clean、分支已合并），**When** `dry_run=true`，**Then** 只报告不删除。
2. **Given** `dry_run=false`，**Then** 删除 worktree + 分支，报告结果。
3. **Given** dirty/当前/未合并/非 agent worktree，**Then** 跳过并说明原因。
4. **Given** 默认阈值 72h，**Then** 不误删近期 worktree。
5. **Given** 删除失败，**Then** 报告错误，不中断其他清理。

### User Story 4 - 安全交付 (Priority: P2)

独立 worktree + 分支 + Ready PR，包含 spec；主树干净。

## Requirements *(mandatory)*

- **FR-001**: 隔离 worktree 的子代理完成时（成功/失败/取消）检查 dirty；有改动则自动 `git add -A && git commit`，message 含 subagent ID 与 task 摘要；无改动不 commit。
- **FR-002**: 自动 commit 失败不得使 run 失败；debug + `wait_agent` 可见原因。
- **FR-003**: `wait_agent`/`list_agent` 必须显示 worktree 路径、dirty 状态、最后 commit（或自动 commit 结果）。
- **FR-004**: `resolveWorktreeBase` 优先 HEAD；失败回退 origin/main/main/master；note 与实际一致；文档更新。
- **FR-005**: 新增 `worktree_gc` 工具：参数 `older_than_hours`（默认 72）、`dry_run`（默认 true）、`include_branches`（默认 true）；只处理 `<root>/.ggcode/worktrees/agent-*`。
- **FR-006**: GC 只删除 clean 且分支已合并/已在 HEAD 的 worktree；dirty、当前、未合并、非 agent、无法判断的一律跳过并说明。
- **FR-007**: GC 删除 worktree 后按 `include_branches` 删除对应分支（`git branch -d`），失败报告不中断。
- **FR-008**: 不新增 CLI flag/配置；默认 72h；不改 legacy TUI/WebUI/ACP/IM。
- **FR-009**: 测试覆盖自动 commit（dirty/clean/failure）、base HEAD、GC dry-run/删除/跳过、wait_agent 展示。
- **FR-010**: 交付 `.ggcode/worktrees/worktree-delivery` + `feat/worktree-delivery` + 包含 spec 的 Ready PR；主树干净。

## Success Criteria

- **SC-001**: dirty 隔离 worktree 在完成时 100% 自动 commit（无空 commit）；merge_worktree 可交付。
- **SC-002**: 自动 commit 失败 0 个导致 run 失败；wait_agent 100% 可见 dirty/失败原因。
- **SC-003**: worktree base 在父有本地提交时 100% 为 HEAD。
- **SC-004**: GC dry-run 0 删除；删除模式只删 clean+merged 的 stale agent worktree；dirty/当前/未合并 0 删除。
- **SC-005**: 现有测试全绿；build/vet/verify-ci 通过；PR 含 spec，主树干净。

## Assumptions

- 自动 commit 只在 isolation=worktree；shared cwd 子代理不自动 commit。
- commit 使用 `--no-verify`（避免父仓库钩子阻塞子代理）并带作者 fallback。
- GC 默认 dry-run；用户需显式 `dry_run=false` 执行删除。
- 跨会话 namespace、receipts 清理、WebUI/ACP/IM 归入 Workstream 5。
- 不新增配置；阈值 72h。

## Open Questions

- 无阻塞性问题：自动 commit 范围、base 策略、GC 安全条件与默认值均已确认。
