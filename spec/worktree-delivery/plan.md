# Implementation Plan: Worktree 交付与回收（Workstream 4b）

**Input**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/worktree-delivery/spec/worktree-delivery/spec.md`

## Summary

隔离 worktree 的子代理完成时自动提交 dirty 改动；worktree base 优先 HEAD；新增 `worktree_gc` 工具安全清理 stale agent worktree/branch；`wait_agent` 展示 dirty/最后 commit。范围 `internal/subagent`、`internal/tool`、`cmd/ggcode`；不改 legacy TUI。

## Technical Context

**Language/Version**: Go 1.26.10（`goolm`）
**Primary Dependencies**: `internal/subagent`、`internal/tool`（worktree/merge）、`cmd/ggcode`（tool wiring）
**State Management**: N/A
**Storage**: git worktree/branch；无数据库
**Testing**: Go `testing` + temp git repos；`go test -tags goolm ./internal/subagent/... ./internal/tool/... ./cmd/ggcode/...`；`make verify-ci`
**Target Platform**: TUI2 + tools
**Constraints**: 不新增配置；不改 legacy TUI/WebUI/ACP/IM；worktree only

## Project Structure

```text
internal/subagent/
├── runner.go            # RunnerConfig.OnWorktreeComplete hook
└── manager.go           # worktree snapshot fields (optional)

internal/tool/
├── spawn_agent.go       # set auto-commit hook
├── worktree_tools.go    # autoCommitAgentWorktree、resolveWorktreeBase HEAD、WorktreeGCTool
├── wait_agent.go        # dirty/last commit annotation
├── builtin.go / registration # register worktree_gc
└── *_test.go

cmd/ggcode/tui2_open.go  # ensure worktree_gc registered where worktree tools are
docs/guide/multi-agent-modes.md / delegation.md
```

## Complexity Tracking

| 关注点 | 处理 | 理由 |
|---|---|---|
| 自动 commit 失败 | 不使 run 失败；debug + wait_agent 可见 | 交付尽力而为，不破坏任务 |
| 空 commit | `status --porcelain` 为空则跳过 | 避免噪声 |
| GC 安全 | 只删 clean+merged+非当前 agent worktree；默认 dry-run | 防误删 |
| base HEAD | 优先 HEAD，回退 origin/main/main/master | 父本地提交可见 |

## Research & Decisions

### R-001: 自动 commit
- **Decision**: `subagent.RunnerConfig` 增加 `OnWorktreeComplete func(ctx context.Context, agentID, worktreePath, task string) error`；`spawn_agent.Launch` 设置；runner 在 RunStream 返回后（成功/失败/取消）调用。`autoCommitAgentWorktree` 在 `internal/tool/worktree_tools.go`：dirty → `git add -A && git commit --no-verify -m "subagent <id>: <task summary>"`，设置 author fallback；clean → no-op；错误返回给 hook，runner debug 记录，不改 run 结果。
- **Rationale**: 让 merge_worktree 能拿到 branch 提交；不破坏 run 语义。
- **Alternatives**: 在 manager.Complete 里 commit —— 需要 git 逻辑跨包；否决。

### R-002: wait_agent 展示
- **Decision**: `wait_agent` 对 worktree 路径运行 `git status --porcelain` 与 `git log -1 --format=%h %s`，输出 dirty/最后 commit；无 worktree 不变。
- **Rationale**: 用户/模型能看到是否已交付；无需新字段。

### R-003: base HEAD
- **Decision**: `resolveWorktreeBase` 顺序改为 HEAD → origin/main → main → master；仍 fetch origin main 作为回退；note 标注 HEAD。
- **Rationale**: 父本地提交可见；文档一致。
- **Alternatives**: 保持 origin/main —— 否决（静默丢父本地提交）。

### R-004: GC 工具
- **Decision**: 新增 `WorktreeGCTool`：
  - 参数 `older_than_hours`(default 72)、`dry_run`(default true)、`include_branches`(default true)；
  - `git worktree list --porcelain` 过滤 `.ggcode/worktrees/agent-*`；
  - 跳过当前、dirty、无法判断、非 agent、未合并；
  - `git merge-base --is-ancestor <branch> HEAD` 判断 merged；
  - dry_run 只报告；否则 `git worktree remove` + `git branch -d`；
  - 每个失败独立报告，不中断。
- **Rationale**: 安全清理磁盘/worktree list；默认 dry-run。
- **Alternatives**: 自动后台 GC —— 否决（风险高）。

### R-005: 测试/交付
- **Decision**: temp git repo 测试 auto-commit/base/GC/wait_agent；worktree/PR；不改 legacy。

## Data Model

- `RunnerConfig.OnWorktreeComplete`（函数，不持久化）。
- `wait_agent` 输出 worktree dirty/last commit。
- 无新持久化字段；GC 使用 git 元数据。

## Contracts & Interfaces

- `OnWorktreeComplete(ctx, agentID, worktreePath, task)`；spawn_agent 设置；runner 调用。
- `autoCommitAgentWorktree(...)`。
- `resolveWorktreeBase` 顺序 HEAD/…。
- `WorktreeGCTool` 参数/安全条件/输出。
- `wait_agent` worktree 注解。
- 交付 worktree/branch/PR。

## Test Contract

- `go test -tags goolm ./internal/subagent/... ./internal/tool/... ./cmd/ggcode/...`
- 覆盖 FR-009；`make verify-ci`；pinned gofmt。
