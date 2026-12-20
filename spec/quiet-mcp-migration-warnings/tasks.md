# Tasks: 静默 MCP 迁移告警

**Input**: Design documents from `spec/quiet-mcp-migration-warnings/` (inside the delivery worktree)
**Prerequisites**: `spec.md`、`plan.md`

**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/quiet-mcp-migration-warnings`
**Branch**: `fix/quiet-mcp-migration-warnings`（base `origin/main` = `6f0f2d0ab`）
**Rule**: 所有命令在 worktree 根目录执行；Go 命令必须带 `-tags goolm`；不要修改主树。

## Format: `[ID] [P?] [Story] Description`

- **[P]**: 可并行执行（不同文件、无未完成依赖）
- **[Story]**: US1/US2/US3（本特性无 US4 代码任务；交付流程在 Delivery 阶段）
- Setup/Foundational/Polish/Delivery/Verification 阶段不带 Story 标签

## Path Conventions

- Worktree 根：`/Volumes/new/ggai/ggcode/.ggcode/worktrees/quiet-mcp-migration-warnings`
- 规格目录：`spec/quiet-mcp-migration-warnings/`
- 源码目录：`internal/mcp/`、`internal/agentruntime/`、`cmd/ggcode/`、`desktop/wailskit/`
- 文档：`docs/ARCHITECTURE.md`

---

## Phase 1: Setup

**Purpose**: 确认 worktree、基线测试与格式工具

- [X] T001 Verify worktree/branch/base and spec presence: `git branch --show-current`, `git merge-base --is-ancestor origin/main HEAD`, `ls spec/quiet-mcp-migration-warnings` in `/Volumes/new/ggai/ggcode/.ggcode/worktrees/quiet-mcp-migration-warnings`
- [X] T002 [P] Run baseline tests for affected packages: `go test -tags goolm ./internal/mcp/... ./internal/agentruntime/... ./desktop/wailskit/...` in the worktree root
- [X] T003 [P] Confirm pinned gofmt works: `./scripts/dev/gofmt-pinned.sh -l ./internal/mcp ./internal/agentruntime ./desktop/wailskit ./cmd/ggcode` in the worktree root

---

## Phase 2: Foundational

**Purpose**: 在迁移层公共边界实现"debug 记录 + 返回空 warnings"

- [X] T004 Add `internal/debug` import and a `logMigrationDiagnostics` helper; make `MergeStartupServersWithDeleted` log every diagnostic via `debug.Log("mcp", "%s", ...)` and return nil warnings in `internal/mcp/migration.go`
- [X] T005 Make `PersistUserClaudeServers` log merge diagnostics plus the migration info message via `debug.Log("mcp", ...)` and return nil warnings; keep `persisted`/`error` semantics in `internal/mcp/migration.go`
- [X] T006 [P] Update `internal/mcp/migration_test.go`: public APIs return zero warnings; use `debug.SetLiveSink` to capture category `mcp` messages for suppressed diagnostics and restore the sink; keep internal `mergeServers` diagnostics testable

**Checkpoint**: 公共迁移 API 已静默且 debug 可追溯

---

## Phase 3: User Story 1 - 干净启动，无迁移告警噪声 (Priority: P1) 🎯 MVP

**Goal**: 删除所有调用点的迁移 warning 输出；启动通知只保留项目门禁 warning

**Independent Test**: 构造同名 `~/.claude.json` 与 ggcode 配置，启动路径不再出现迁移 warning；项目未审批 server 的 gate warning 仍存在

### Implementation for User Story 1

- [X] T007 [US1] Remove the `PersistUserClaudeServers` warning loop in `cmd/ggcode/root.go`; keep error handling
- [X] T008 [P] [US1] Remove the `PersistUserClaudeServers` warning loop in `cmd/ggcode/daemon.go`; keep error handling
- [X] T009 [P] [US1] Remove the `PersistUserClaudeServers` warning loop in `cmd/ggcode/serve.go`; keep error handling
- [X] T010 [P] [US1] Remove the persist warning loop and the `ProjectServersStatus` migration warning loop in `cmd/ggcode/mcp_cmd.go`; keep project status/approval output and error handling
- [X] T011 [US1] In `internal/agentruntime/interactive_core.go`, ignore migration warnings and set `StartupNotices` to gate warnings only; keep debug logging for gate warnings
- [X] T012 [P] [US1] In `internal/agentruntime/mcp_hotreload.go`, ignore migration warnings and log only gate warnings
- [X] T013 [US1] In `desktop/wailskit/mcp.go`, ignore migration warnings; emit `mcp:gate` only with `blocked`/gate warnings and keep gate debug logging
- [X] T014 [P] [US1] Extend `internal/agentruntime/startup_notices_test.go` (or add a focused test there) with a duplicate Claude user migration source + unapproved project server; assert `StartupNotices` has no "skipped migrated MCP server" text and still contains the gate warning
- [X] T015 [P] [US1] Extend/verify `desktop/wailskit/mcp_project_gate_reload_test.go`: `mcp:gate` still fires for a blocked server and the payload contains no migration warning

**Checkpoint**: US1 可独立验收（所有入口无迁移告警）

---

## Phase 4: User Story 2 - 诊断可追溯，硬错误不被吞掉 (Priority: P1)

**Goal**: 被静默的诊断可在 debug 日志查到；配置保存失败等硬错误仍致命

**Independent Test**: 触发配置保存失败，确认启动返回错误；确认 debug 日志包含迁移诊断

### Implementation for User Story 2

- [X] T016 [US2] Add a hard-error test for `PersistUserClaudeServers` (unwritable config path → error returned, not swallowed) in `internal/mcp/migration_test.go`
- [X] T017 [US2] Add/verify `ProjectServersStatus` tests: status rows and errors unchanged while the migration warning list is empty in `internal/mcp/project_gate_test.go`

**Checkpoint**: US2 可独立验收（debug 可查、硬错误可见）

---

## Phase 5: User Story 3 - 迁移语义保持不变 (Priority: P2)

**Goal**: 合并/去重/持久化/tombstone 行为与改动前一致

**Independent Test**: 对比同名、重复签名、tombstone、无效 transport 的 merged server 集合与持久化结果

### Implementation for User Story 3

- [X] T018 [US3] Add a merge-semantics regression test (duplicate name, duplicate signature, tombstone, invalid transport skipped) with empty warnings in `internal/mcp/migration_test.go`
- [X] T019 [P] [US3] Add a persistence regression test (newly migrated server persisted, `persisted=true`, warnings empty, config content correct) in `internal/mcp/migration_test.go`
- [X] T020 [US3] Run the affected package tests and update any remaining expectations: `go test -tags goolm ./internal/mcp/... ./internal/agentruntime/... ./desktop/wailskit/...` in the worktree root

**Checkpoint**: US3 可独立验收（迁移结果不变）

---

## Phase 6: Polish

**Purpose**: 格式、静态检查、文档与残留检查

- [X] T021 [P] Run pinned gofmt on all changed files: `./scripts/dev/gofmt-pinned.sh -w ` on the changed paths in the worktree root
- [X] T022 Run `go vet -tags goolm ./internal/mcp/... ./internal/agentruntime/... ./desktop/wailskit/... ./cmd/ggcode/...` and fix findings
- [X] T023 [P] Update the MCP migration note in `docs/ARCHITECTURE.md` (line ~397) to state diagnostics are debug-log only
- [X] T024 Search for residual migration warning output: `rg -n "skipped migrated MCP server|mergeWarnings|persistWarnings"` in the worktree; only internal diagnostic generation + debug logging may remain
- [X] T025 Verify `go.mod`/`go.sum` unchanged and `git diff --check` is clean in the worktree

---

## Phase 7: Delivery (worktree + PR)

**Purpose**: 在不触碰主树的前提下提交、推送并创建 Ready PR

- [X] T026 Verify the main tree is untouched: `git -C /Volumes/new/ggai/ggcode status --short` shows no files for this feature
- [X] T027 Commit in the worktree with explicit paths only (code + `spec/quiet-mcp-migration-warnings/`), using a conventional message such as `fix(mcp): silence migration diagnostics at startup`
- [X] T028 Push `fix/quiet-mcp-migration-warnings` and create a Ready PR: `gh pr create --base main --head fix/quiet-mcp-migration-warnings --title "fix(mcp): silence migration diagnostics at startup" --body ...`; include summary, test plan, spec path, and return the PR URL

---

## Phase 8: Verification

<!-- verification_scope: build+ui -->

**Purpose**: 构建、启动冒烟与 UI 场景验证

- [X] T029 Build and test: `go build -tags goolm ./...` and `go test -tags goolm ./internal/mcp/... ./internal/agentruntime/... ./desktop/wailskit/... ./cmd/ggcode/...` in the worktree root; fix any failures
- [X] T030 Deploy/smoke: build `ggcode` and launch it in a PTY with a temp `HOME` containing a duplicate `~/.claude.json`; capture stderr/pane to `/tmp/quiet-mcp-smoke.txt`; confirm no migration warning lines and no crash. Also run `ggcode mcp list-project` with a temp config and confirm stderr is clean while status output remains
- [X] T031 Run UI verification for User Story 1–4 scenarios: no migration system rows in tui2 startup, gate warning still visible for an unapproved project server, `ggcode mcp` status output intact, and the PR exists from the dedicated worktree/branch. Use the affected-package tests plus the PTY capture; HarmonyOS `verify_ui` is not applicable to this Go CLI/TUI. Record pass/fail per story in `spec/quiet-mcp-migration-warnings/tasks.md`

**Verification summary (2026-12-20, commit `8fb1dcb6c`, worktree root)**:

- T029: `go build -tags goolm ./...` OK; affected tests (`./internal/mcp/... ./internal/agentruntime/... ./desktop/wailskit/... ./cmd/ggcode/...`) all `ok`; `go vet -tags goolm` on the same packages OK; pinned gofmt clean; goroutine check OK; full `make verify-ci` passed.
- T030: `/tmp/ggcode-quiet-mcp` with temp `HOME` (8 个同名 stdio server + 1 个新增 server). `ggcode mcp install` stderr = 0 字节（pre-fix 对照：8 条 "skipped migrated MCP server" + 1 条 info = 9 行）；`mcp list` stdout 正常列出 10 个 server 且 stderr = 0 字节；`mcp list-project` stdout 显示 `proj-unapproved blocked echo` 且 stderr = 0 字节；tmux 120x40 TUI 启动无崩溃、pane 与 stderr 均无迁移告警（pre-fix 对照 pane 含 9 条迁移 system 行），迁移结果仍持久化（`fresh-migrated` 写入 `mcp_servers.yaml`）。
- Captures: `/tmp/quiet-mcp-smoke.txt`（post-fix pane）、`/tmp/quiet-mcp-tui-err.txt`（post-fix stderr）、`/tmp/prefix-mcp-smoke.txt`（pre-fix 对照 pane）、`/tmp/prefix-mcp-err.txt`（pre-fix 对照 stderr）。

| Story | Scenario | Result | Evidence commands |
|---|---|---|---|
| US1 | 同名迁移源启动全入口无迁移告警，门禁 warning 保留 | PASS | `go test -tags goolm -count=1 ./internal/agentruntime -run '^(TestStartupNoticesSilentForMigrationDiagnostics|TestStartupNoticesCollectedFromMCPGate)$' -v`（2/2 PASS）；`go test -tags goolm -count=1 ./desktop/wailskit -run '^TestReloadSessionMCPServersGatesProjectServers$' -v`（PASS）；`go test -tags goolm -count=1 ./internal/mcp -run '^(TestMergeStartupServersWithDeleted_SilentDiagnostics|TestProjectServersStatus_SilentMigrationDiagnostics)$' -v`（2/2 PASS）；PTY/stderr smoke（见 T030） |
| US2 | 诊断可在 debug 日志追溯，保存失败仍致命，门禁/状态输出保留 | PASS | `go test -tags goolm -count=1 ./internal/mcp -run '^(TestPersistUserClaudeServers_HardErrorOnSaveFailure|TestMergeStartupServersWithDeleted_SilentDiagnostics)$' -v`（2/2 PASS，`debug.SetLiveSink` 断言 category=mcp）；`go test -tags goolm -count=1 ./internal/mcp -run '^TestProjectServersStatus_ReportsStates$' -v`（PASS）；`ggcode mcp list-project` smoke（见 T030） |
| US3 | 合并/去重/持久化/tombstone 语义不变 | PASS | `go test -tags goolm -count=1 ./internal/mcp -run '^(TestMergeStartupServersWithDeleted_MergeSemanticsRegression|TestMergeStartupServersWithDeleted_TombstoneSemantics|TestPersistUserClaudeServers_PersistsOnlyNewServers|TestPersistUserClaudeServers_WritesIntoConfig|TestPersistUserClaudeServers_SkipsProjectMCPFile)$' -v`（5/5 PASS）；冒烟持久化结果 = 8 个显式 server + fresh-migrated |
| US4 | 独立 worktree/分支 + Ready PR，主树无本特性改动 | PASS | `gh pr view 6127 --json number,state,isDraft,baseRefName,headRefName,files,url`（OPEN、Ready、base=main、head=fix/quiet-mcp-migration-warnings、含 spec.md/plan.md/tasks.md）；`git -C /Volumes/new/ggai/ggcode status --short` 为空；`git worktree list` 含 `.ggcode/worktrees/quiet-mcp-migration-warnings` |

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T004
  T002 --> T004
  T003 --> T004
  T004 --> T005
  T004 --> T006
  T005 --> T006
  T004 --> T007
  T005 --> T007
  T007 --> T008
  T007 --> T009
  T007 --> T010
  T004 --> T011
  T005 --> T011
  T011 --> T012
  T011 --> T013
  T011 --> T014
  T013 --> T015
  T004 --> T016
  T005 --> T016
  T005 --> T017
  T004 --> T018
  T005 --> T018
  T005 --> T019
  T018 --> T020
  T019 --> T020
  T020 --> T021
  T021 --> T022
  T022 --> T023
  T023 --> T024
  T024 --> T025
  T025 --> T026
  T026 --> T027
  T027 --> T028
  T028 --> T029
  T029 --> T030
  T030 --> T031
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Required Files | Execution Notes |
|---|---|---|---|
| Setup | T001–T003 | worktree root | T002/T003 可在 T001 后并行 |
| Foundational | T004–T006 | `internal/mcp/migration.go`, `internal/mcp/migration_test.go` | T006 在 T004/T005 后执行 |
| US1 | T007–T015 | `cmd/ggcode/*`, `internal/agentruntime/*`, `desktop/wailskit/*` | T008/T009/T010 可并行；T012/T014/T015 可并行 |
| US2 | T016–T017 | `internal/mcp/migration_test.go`, `internal/mcp/project_gate_test.go` | T016/T017 可并行 |
| US3 | T018–T020 | `internal/mcp/migration_test.go` | T018/T019 可并行；T020 最后 |
| Polish | T021–T025 | worktree root, `docs/ARCHITECTURE.md` | T021/T023 可并行；T024/T025 收尾 |
| Delivery | T026–T028 | worktree root | 严格串行：主树检查 → commit → push/PR |
| Verification | T029–T031 | worktree root | 严格串行：build/test → smoke → UI verify |

## Dependencies & Execution Order

### Phase Dependencies

- **Setup (Phase 1)**: 无依赖
- **Foundational (Phase 2)**: 依赖 Setup；阻塞所有故事
- **US1 (Phase 3)**: 依赖 Foundational；删除调用点输出
- **US2 (Phase 4)**: 依赖 Foundational；与 US1 可并行
- **US3 (Phase 5)**: 依赖 Foundational；与 US1/US2 可并行
- **Polish (Phase 6)**: 依赖所有故事
- **Delivery (Phase 7)**: 依赖 Polish
- **Verification (Phase 8)**: 依赖 Delivery，严格串行

### User Story Dependencies

- **US1**: 无其他故事依赖，可独立验收
- **US2**: 无其他故事依赖，可独立验收
- **US3**: 无其他故事依赖，可独立验收

### Within Each User Story

- 先实现/修改生产代码，再补测试
- 同文件任务按 ID 顺序执行
- 每个故事完成后运行对应包测试

## Parallel Example

US1 的调用点删除可并行执行：

```text
Task: T008 简化 daemon.go
Task: T009 简化 serve.go
Task: T010 简化 mcp_cmd.go
```

US3 的回归测试可并行编写：

```text
Task: T018 merge 语义回归测试
Task: T019 持久化回归测试
```

## Implementation Strategy

1. Setup + Foundational → 公共 API 静默且 debug 可追溯
2. US1 → 删除所有调用点输出，完成核心价值
3. US2 + US3 → 锁定硬错误与迁移语义
4. Polish → 格式/静态检查/文档/残留检查
5. Delivery → 独立 worktree 提交、推送、Ready PR
6. Verification → build/test + PTY 冒烟 + UI 场景验证

## Notes

- 所有改动只允许出现在 worktree；主树不得产生本特性文件
- 不修改 `go.mod`/`go.sum`、`internal/mcp/project_gate.go` 的门禁文案、agent/provider 协议
- 迁移诊断只写 `debug.Log("mcp", ...)`；项目门禁/审批 warning 保持原通道
- PR 必须包含 `spec/quiet-mcp-migration-warnings/`（spec.md/plan.md/tasks.md）
