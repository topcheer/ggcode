# Tasks: 子代理安全边界与工具边界闭环

**Input**: Design documents from `spec/child-agent-boundary/` (inside the delivery worktree)
**Prerequisites**: `spec.md`、`plan.md`

**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/child-agent-boundary`
**Branch**: `feat/child-agent-boundary`（base `origin/main`）
**Rule**: 所有命令在 worktree 根目录执行；Go 命令必须带 `-tags goolm`；不要修改主树；不修改 legacy `internal/tui`。

## Format: `[ID] [P?] [Story] Description`

- **[P]**: 可并行执行（不同文件、无未完成依赖）
- **[Story]**: US1–US5
- Setup/Foundational/Polish/Delivery/Verification 阶段不带 Story 标签

## Path Conventions

- Worktree 根：`/Volumes/new/ggai/ggcode/.ggcode/worktrees/child-agent-boundary`
- 规格：`spec/child-agent-boundary/`
- Agent：`internal/agent/`
- 工具：`internal/tool/`
- 运行时 prompt：`internal/agentruntime/prompt.go`
- TUI2：`cmd/ggcode/tui2_open.go`
- Desktop：`desktop/wailskit/chat.go`
- A2A：`internal/a2a/handler.go`

---

## Phase 1: Setup

- [X] T001 Verify worktree/branch/base and spec presence in `/Volumes/new/ggai/ggcode/.ggcode/worktrees/child-agent-boundary`
- [X] T002 [P] Baseline tests: `go test -tags goolm ./internal/tool/... ./internal/subagent/... ./internal/agent/... ./internal/agentruntime/... ./internal/a2a/...`
- [X] T003 [P] Confirm pinned gofmt works: `./scripts/dev/gofmt-pinned.sh -l ./internal/tool ./internal/subagent ./internal/agent ./internal/agentruntime ./internal/a2a ./cmd/ggcode ./desktop/wailskit`

---

## Phase 2: Foundational

**Purpose**: 在 host factory 建立 policy 继承；修正 prompt 的错误声明

- [X] T004 Add parent policy inheritance to `agentFactory` and `swarmAgentFactory` in `cmd/ggcode/tui2_open.go`
- [X] T005 Add parent policy inheritance to `agentFactory` in `desktop/wailskit/chat.go`
- [X] T006 [P] Add factory-level tests asserting child policy equals parent policy for TUI2/desktop factories in `cmd/ggcode/tui2_runtime_test.go` / `desktop/wailskit/chat_test.go`
- [X] T007 Update `internal/agentruntime/prompt.go` subagent/teammate prompt text: remove “Permission mode is bypass”, state inherited policy and fail-closed Ask; add prompt test

**Checkpoint**: 本地 child 默认继承父 policy；prompt 不再误导

---

## Phase 3: User Story 1 - Child 继承 policy，Ask fail-closed (Priority: P1) 🎯 MVP

**Goal**: child 在 supervised 下遇到 Ask 明确拒绝；bypass 下与父一致

- [X] T008 [US1] Add a child Ask fail-closed test in `internal/subagent` (child policy inherited, no approval handler → tool not executed)
- [X] T009 [US1] Verify named agent / fork skill / trial fork use the policy-inheriting factory; add focused tests where feasible in `internal/tool/named_agent_test.go` / `internal/tool/skill*_test.go` / `internal/tool/trial_fork_test.go`
- [X] T010 [US1] Run focused policy tests and fix failures in the worktree root

**Checkpoint**: US1 可独立验收（policy 继承 + fail-closed）

---

## Phase 4: User Story 2 - 工具边界完整 (Priority: P1)

**Goal**: child/teammate 工具集排除会话控制/嵌套/交付敏感工具；新增工具不会默认放行

- [X] T011 [US2] Implement `SubAgentBlocked() bool` on sensitive tools listed in FR-005 in `internal/tool/` (switch_mode, restart, config, im, delegate, named agents, team_restore/list, team_review_*, trial_fork, worktree tools, merge_worktree, subagent_context, task_output, plan mode tools)
- [X] T012 [US2] Export `BlockSubAgentTools(reg *Registry)` from `internal/tool/spawn_agent.go` (or a new boundary file) for A2A and other callers
- [X] T013 [P] [US2] Extend `TeammateDeniedTools` in `internal/tool/teammate_tools.go` with the same sensitive tools, keeping collaboration tools (`report_to_leader`, `send_message`, `teammate_results`, task/board tools)
- [X] T014 [US2] Reject fork-mode skill for subagent/teammate actors in `internal/tool/skill.go`; keep normal skills working
- [X] T015 [P] [US2] Add full-registry subagent boundary audit test in `internal/tool/subagent_boundary_test.go` (every registered tool must be explicitly child-allowed or child-blocked)
- [X] T016 [P] [US2] Add full-registry teammate boundary audit test in `internal/tool/teammate_boundary_test.go`
- [X] T017 [US2] Add tests for fork-skill rejection and sensitive-tool absence in `internal/tool/`
- [X] T018 [US2] Run `go test -tags goolm ./internal/tool/...` focused boundary tests and fix failures

**Checkpoint**: US2 可独立验收（边界完整 + 审计）

---

## Phase 5: User Story 3 - A2A full-task 继承 policy (Priority: P1)

- [X] T019 [US3] In `internal/a2a/handler.go` `executeAgent`: inherit `h.agent.PermissionPolicy()`, reject when nil, clone/block child tools via `tool.BlockSubAgentTools`, keep refusal rules
- [X] T020 [P] [US3] Add A2A tests for policy inheritance, nil-policy rejection, and filtered registry in `internal/a2a/`
- [X] T021 [US3] Run `go test -tags goolm ./internal/a2a/...` and fix failures

**Checkpoint**: US3 可独立验收

---

## Phase 6: User Story 4 - Named agent mcp_servers 生效 (Priority: P2)

- [X] T022 [US4] Filter `mcp__<server>__*` tools by `tmpl.MCPServers` in `internal/tool/use_named_agent.go`; show `mcp_servers` in `internal/tool/named_agent.go` list output
- [X] T023 [P] [US4] Add named MCP filter tests (non-empty allowlist, empty no-filter, missing server) in `internal/tool/`
- [X] T024 [US4] Run focused named-agent tests and fix failures

**Checkpoint**: US4 可独立验收

---

## Phase 7: User Story 5 - TUI2 restore 顺序修正 (Priority: P2)

- [X] T025 [US5] Move `AutoRestoreSessionTeams()` after `SetPermissionPolicyGetter`/`SetRefusalRuleGetter`/`SetUsageHandler`/`SetSystemPromptBuilder` in `cmd/ggcode/tui2_open.go`
- [X] T026 [P] [US5] Add a test asserting restored teammate policy/prompt/usage wiring order where feasible in `cmd/ggcode/tui2_runtime_test.go` / `internal/swarm/`
- [X] T027 [US5] Run focused swarm/restore tests and fix failures

**Checkpoint**: US5 可独立验收

---

## Phase 8: Polish

- [X] T028 [P] Update `docs/guide/multi-agent-modes.md` with child policy inheritance, fail-closed Ask, and tool boundary rules
- [X] T029 [P] Run pinned gofmt on all changed files
- [X] T030 Run `go vet -tags goolm` on affected packages
- [X] T031 Run `go build -tags goolm ./...` and the full affected test suite
- [X] T032 Residual checks: `rg "Permission mode is bypass"`, `rg "SubAgentBlocked"`, `git diff --check`, `go.mod` unchanged, main tree untouched

---

## Phase 9: Delivery (worktree + PR)

- [X] T033 Verify the main tree is untouched: `git -C /Volumes/new/ggai/ggcode status --short`
- [X] T034 Commit explicit paths only (code + tests + docs + `spec/child-agent-boundary/`), conventional message `feat(agent): harden child-agent permission and tool boundaries`
- [X] T035 Push `feat/child-agent-boundary` and create a Ready PR (check existing PR first; use `--body-file`; include spec and test plan); return the PR URL

---

## Phase 10: Verification

<!-- verification_scope: build-only -->

**Purpose**: 构建、测试与安全场景验证

- [X] T036 Build and test: `go build -tags goolm ./...` + `go test -tags goolm ./internal/tool/... ./internal/subagent/... ./internal/agent/... ./internal/agentruntime/... ./internal/a2a/... ./cmd/ggcode/... ./desktop/wailskit/...`; optionally `make verify-ci`; fix failures
  - 结果（commit `fe8ef2089`，无需修复）：`go build -tags goolm ./...` 通过；`go vet -tags goolm` 8 个包通过；`go test -tags goolm -count=1 -p 1 -parallel 1 -timeout 600s` 全部 `ok`（tool 145.4s、subagent 5.4s、agent 37.7s、agentruntime 27.3s、a2a 104.5s、swarm 8.9s、cmd/ggcode 26.2s、desktop/wailskit 12.5s）；`./scripts/dev/gofmt-pinned.sh -l ./cmd ./internal ./desktop` 干净。
  - `make verify-ci` 未整体执行：其 goroutine 检查在 `internal/tool/screen_ring.go:104` 失败，但该文件与 `origin/main` 完全一致、不在本 PR diff 中（`d74c0ff2c` 引入的基线问题），CI 的 Test job 不运行该检查。
- [X] T037 Deploy/smoke: build `ggcode`, run `--version`, and run the focused security scenario tests (policy inheritance, Ask fail-closed, A2A nil policy, named MCP filter, restore order); capture output to `/tmp/child-agent-boundary-smoke.txt`
  - 二进制：`go build -tags goolm -o /tmp/ggcode-child-boundary ./cmd/ggcode` 成功；`/tmp/ggcode-child-boundary --version` 输出 `dev`（exit 0，无 crash）。
  - smoke 日志：`/tmp/child-agent-boundary-smoke.txt`，7 个场景全部通过，`--- PASS:` 25 次 / `--- FAIL:` 0 次 / 无 panic 或 fatal error。

  | 场景 | 证据命令（worktree 根，`-tags goolm -count=1`） | 结果 |
  |---|---|---|
  | US1 TUI2 子代理 factory 继承 policy | `go test ./cmd/ggcode -run '^(TestOpenTUIChildFactoriesInheritParentPolicy\|TestOpenTUIChildFactoryNilParentDoesNotPanic\|TestRebindOpenTUIChildFactoriesRetargetsSkillAndTrialFork\|TestOpenTUIRestoreRunsAfterSwarmSetters)$' -v` | PASS 4/4 |
  | US1 desktop factory 继承 policy | `go test ./desktop/wailskit -run '^(TestWailsSubagentFactoryInheritsParentPolicy\|TestWailsSubagentFactoryNilParentDoesNotPanic)$' -v` | PASS 2/2 |
  | US1 child Ask fail-closed | `go test ./internal/subagent -run '^TestChildAgentAskFailsClosedWithoutApprovalHandler$' -v` | PASS 1/1 |
  | US2 工具边界审计 + fork skill | `go test ./internal/tool -run '^(TestSubAgentToolBoundaryAudit\|TestSubAgentBoundaryAuditFlagsUnclassifiedTool\|TestSensitiveToolsCarrySubAgentBlockedMarker\|TestBlockSubAgentToolsHonoursMarkerAndKeepsSafeTools\|TestTeammateToolBoundaryAudit\|TestTeammateBoundaryAuditFlagsUnclassifiedTool\|TestSkillToolRejectsForkModeForChildActors\|TestSkillToolInlineStillWorksForChildActor\|TestSkillToolForkStillWorksForParentActor)$' -v` | PASS 9/9 |
  | US3 A2A 继承 / nil 拒绝 / 过滤 / Ask | `go test ./internal/a2a -run '^(TestNewTaskChildAgentInheritsHostPolicy\|TestNewTaskChildAgentRejectsNilHostPolicy\|TestChildRegistryFiltersChildDeniedTools\|TestExecuteAgentAskFailsClosed)$' -v` | PASS 4/4 |
  | US4 named agent MCP allowlist | `go test ./internal/tool -run '^(TestNamedAgentMCPServersAllowlist\|TestNamedAgentMCPServersEmptyDoesNotFilter\|TestNamedAgentMCPServersMissingServerIsEmptyNotError\|TestListNamedAgentShowsMCPServers)$' -v` | PASS 4/4 |
  | US5 TUI2 restore 顺序 | `go test ./internal/swarm -run '^TestAutoRestoreTeammateReceivesSetters$' -v` | PASS 1/1 |

  - 交付检查：PR #6142 Ready（`isDraft=false`，base `main`，head `feat/child-agent-boundary`），26 个文件含 `spec/child-agent-boundary/{spec,plan,tasks}.md`；`git diff --name-only origin/main...HEAD` 无 `internal/tui/`、无 `go.mod`/`go.sum`；主树 `git status --short` 为空；worktree 在本记录写入前干净（当前唯一未提交改动即本文件的验证记录，因无代码修复故未新建 commit；PR CI `Test`/`Format` 均通过）。
  - 已知边界（非本特性失败）：TUI2/desktop 之外（daemon/pipe 风格 wiring）父 policy 为 nil 时，本地 child 记录 debug 后保持无门禁（不 panic），而 A2A 在 nil policy 时直接拒绝；ACP 子代理 policy 注入为后续工作项。

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T004
  T002 --> T004
  T003 --> T004
  T004 --> T005
  T004 --> T006
  T004 --> T007
  T007 --> T008
  T005 --> T008
  T008 --> T009
  T009 --> T010
  T004 --> T011
  T011 --> T012
  T012 --> T015
  T013 --> T016
  T014 --> T017
  T015 --> T018
  T016 --> T018
  T017 --> T018
  T012 --> T019
  T019 --> T020
  T020 --> T021
  T004 --> T022
  T022 --> T023
  T023 --> T024
  T005 --> T025
  T025 --> T026
  T026 --> T027
  T010 --> T028
  T018 --> T028
  T021 --> T028
  T024 --> T028
  T027 --> T028
  T028 --> T029
  T029 --> T030
  T030 --> T031
  T031 --> T032
  T032 --> T033
  T033 --> T034
  T034 --> T035
  T035 --> T036
  T036 --> T037
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Required Files | Execution Notes |
|---|---|---|---|
| Setup | T001–T003 | worktree root | T002/T003 可并行 |
| Foundational | T004–T007 | tui2_open.go, desktop chat.go, agentruntime prompt.go | T006/T007 可并行 |
| US1 | T008–T010 | subagent/agentruntime/tool tests | T009 在 T008 后 |
| US2 | T011–T018 | internal/tool boundary files | T013/T015/T016 可并行；T018 最后 |
| US3 | T019–T021 | internal/a2a/handler.go | T020 在 T019 后 |
| US4 | T022–T024 | named_agent.go/use_named_agent.go | T023 在 T022 后 |
| US5 | T025–T027 | tui2_open.go/swarm tests | T026 在 T025 后 |
| Polish | T028–T032 | docs + worktree root | T028/T029 可并行；T030–T032 收尾 |
| Delivery | T033–T035 | worktree root | 严格串行：主树检查 → commit → push/PR |
| Verification | T036–T037 | worktree root | 串行：build/test → smoke |

## Dependencies & Execution Order

### Phase Dependencies

- Setup → Foundational → US1/US2/US3 → US4/US5 → Polish → Delivery → Verification
- US1/US2/US3 可并行；US4/US5 依赖对应生产文件修改完成
- Polish 依赖所有故事；Delivery/Verification 串行

### User Story Dependencies

- **US1**: 依赖 Foundational 的 policy 继承与 prompt 修正
- **US2**: 依赖 Foundational；与 US1 可并行
- **US3**: 依赖 US2 导出的 `BlockSubAgentTools`
- **US4**: 依赖 Foundational；可与 US1/US2 并行
- **US5**: 依赖 Foundational；可与 US1/US2 并行

### Within Each User Story

- 先改生产代码，再补测试
- 同文件任务按 ID 顺序执行
- 每个故事完成后运行对应包测试

## Parallel Example

US2 的审计测试可并行编写：

```text
Task: T015 subagent full-registry boundary audit
Task: T016 teammate full-registry boundary audit
```

US1/US4 的测试可并行：

```text
Task: T008 child Ask fail-closed test
Task: T023 named MCP filter tests
```

## Implementation Strategy

1. Setup + Foundational → policy 继承 + prompt 修正
2. US1 → child Ask fail-closed
3. US2 → 完整工具边界 + 审计
4. US3 → A2A 安全入口
5. US4/US5 → named MCP + TUI2 restore
6. Polish → 文档/格式/静态检查
7. Delivery → worktree commit + Ready PR
8. Verification → build/test + 安全场景 smoke

## Notes

- 不修改 legacy `internal/tui`（Bubble Tea）；ACP 子代理 policy 注入作为后续工作项
- 不新增 CLI flag/配置；不修改 `go.mod`
- Child Ask 统一 fail-closed；actor-aware approval 路由留给 Workstream 2
- PR 必须包含 `spec/child-agent-boundary/`
