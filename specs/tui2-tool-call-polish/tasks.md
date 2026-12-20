# Tasks: tui2 工具调用渲染美化

**Input**: Design documents from `/Volumes/new/ggai/ggcode/spec/tui2-tool-call-polish/`
**Prerequisites**: `plan.md`（必须）、`spec.md`（必须，含用户故事与优先级）

**Tests**: 包含测试任务（仓库规范要求新行为配套测试；非 TDD 强制顺序）。

**Organization**: 任务按用户故事分组，每个故事可独立实现、独立验证。所有命令均在 `/Volumes/new/ggai/ggcode` 执行，Go 命令必须带 `-tags goolm`。

## Format: `[ID] [P?] [Story] Description`

- **[P]**: 可并行执行（不同文件、无未完成依赖）
- **[Story]**: 所属用户故事（US1/US2/US3/US4）
- Setup/Foundational/Polish/Verification 阶段不带 Story 标签
- 每个任务以确切文件路径结尾

## Path Conventions

- 项目根：`/Volumes/new/ggai/ggcode`
- 工具展示层：`/Volumes/new/ggai/ggcode/internal/tool/`
- tui2 渲染层：`/Volumes/new/ggai/ggcode/internal/tui2/`
- diff 能力：`/Volumes/new/ggai/ggcode/internal/diff/`
- go-opentui 为外部依赖（v0.4.7），本特性不修改

---

## Phase 1: Setup (Shared Infrastructure)

**Purpose**: 确认基线状态与工具链可用性

- [X] T001 Run baseline tests and record pre-existing failures: `go test -tags goolm ./internal/tool/... ./internal/tui2/...` in `/Volumes/new/ggai/ggcode`
- [X] T002 [P] Confirm pinned gofmt works and record Go version: `./scripts/dev/gofmt-pinned.sh -l ./internal/tui2` in `/Volumes/new/ggai/ggcode`

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: 所有用户故事共享的类别映射、数据模型字段与文案键

**⚠️ CRITICAL**: 本阶段完成前不得开始用户故事实现

- [X] T003 Implement `ToolCategory` enum and `CategoryOf(toolName string) ToolCategory` per plan R-002/Data Model in `/Volumes/new/ggai/ggcode/internal/tool/category.go`
- [X] T004 [P] Add table-driven category mapping tests (all 7 categories + unknown fallback) in `/Volumes/new/ggai/ggcode/internal/tool/category_test.go`
- [X] T005 Extend `ToolState` with `StartedAt time.Time`, `Duration time.Duration`, `Cancelled bool`; add non-exported tool body cache fields on `Entry` in `/Volumes/new/ggai/ggcode/internal/tui2/entry.go`
- [X] T006 Add chrome i18n keys (`click to expand`, `cancelled`, `running`, `no output`, `output`, `diff`, `result`, `exit status`, `matches`, `files`, `waiting for result…`) to `zhUIStrings` in `/Volumes/new/ggai/ggcode/internal/tui2/i18n.go`

**Checkpoint**: 类别映射可用、状态字段就绪、文案可本地化

---

## Phase 3: User Story 1 - 按类别区分的紧凑折叠行 (Priority: P1) 🎯 MVP

**Goal**: 折叠行保持单行，以类别图标 + 友好摘要区分读取/编辑/搜索/命令/网络/代理/通用工具

**Independent Test**: 运行包含四类工具的会话，transcript 每行单行、带对应类别图标与语义摘要，外观互不相同

### Implementation for User Story 1

- [X] T007 [US1] Implement category glyph mapping and `toolMarkerGlyph`/status suffix helpers (collapsed header, single-line constants) in `/Volumes/new/ggai/ggcode/internal/tui2/tool_row.go`
- [X] T008 [US1] Wire `entryMarkerGlyph` and `entryHeader` EntryTool branches to the new glyph/header helpers (preserve truncation and existing failed/running semantics) in `/Volumes/new/ggai/ggcode/internal/tui2/entry.go`
- [X] T009 [P] [US1] Add tests for category glyph distinctness, header composition, and narrow-width truncation in `/Volumes/new/ggai/ggcode/internal/tui2/tool_row_test.go`
- [X] T010 [US1] Update existing assertions that expect the old dot glyph (`● ls -la`) in `/Volumes/new/ggai/ggcode/internal/tui2/layout_polish_test.go` and `/Volumes/new/ggai/ggcode/internal/tui2/history_tool_test.go`

**Checkpoint**: US1 可独立验收（折叠行按类别可区分）

---

## Phase 4: User Story 2 - 展开查看按类别定制的富内容 (Priority: P1)

**Goal**: 展开后按类别呈现 diff / 命令输出+退出码 / 搜索命中摘要 / 读取路径与内容 / 通用回退

**Independent Test**: 分别展开编辑、命令、搜索、读取工具行，确认各自形态；未知工具回退不丢信息

### Implementation for User Story 2

- [X] T011 [US2] Implement width-independent `toolBodyItem` plan with per-entry cache (key = name+args+result+isError) in `/Volumes/new/ggai/ggcode/internal/tui2/tool_row.go`
- [X] T012 [US2] Implement category-specific meta extraction (read path/line count, search match/file counts + zero-hit hint, command output + exit-code parsing, web first-line meta, edit added/removed counts) in `/Volumes/new/ggai/ggcode/internal/tui2/tool_row.go`
- [X] T013 [P] [US2] Add `toolDiffPreview` thin wrapper around `approvalPreview` (no behavior change to approval dialog) in `/Volumes/new/ggai/ggcode/internal/tui2/approval_preview.go`
- [X] T014 [US2] Implement `toolBodyHeight` from the plan and route `entryBodyHeight` EntryTool branch through it in `/Volumes/new/ggai/ggcode/internal/tui2/entry.go`
- [X] T015 [US2] Implement `addToolBodyNodes` (meta/text via `widgets.NewText`, diff via `widgets.NewDiff` with theme colors, Wrap=false) and route `buildEntryRow` EntryTool branch through it in `/Volumes/new/ggai/ggcode/internal/tui2/entry.go`
- [X] T016 [P] [US2] Add body tests for edit diff, command output/exit status, search summary/zero hits, read meta/content, generic fallback, and height==rendered-lines at two widths in `/Volumes/new/ggai/ggcode/internal/tui2/tool_row_test.go`
- [X] T017 [US2] Add simulation test expanding/collapsing multiple rich rows (no overlap, no scroll jump, correct VirtualList heights) in `/Volumes/new/ggai/ggcode/internal/tui2/tool_row_test.go`

**Checkpoint**: US2 可独立验收（富内容按类别正确渲染）

---

## Phase 5: User Story 3 - 状态、耗时与可发现性 (Priority: P2)

**Goal**: 运行中实时已用时间、完成总耗时、失败/取消区分、折叠行展开提示

**Independent Test**: 执行耗时数秒的工具观察每秒更新与最终耗时；构造失败/取消场景；观察展开提示

### Implementation for User Story 3

- [X] T018 [US3] Implement `formatToolDuration` (`0.4s`/`12s`/`1m12s`, zero → empty) and elapsed calculation helpers in `/Volumes/new/ggai/ggcode/internal/tui2/tool_row.go`
- [X] T019 [US3] Record `StartedAt` on tool-row creation and freeze `Duration` in `applyToolResult` in `/Volumes/new/ggai/ggcode/internal/tui2/tool_events.go`
- [X] T020 [US3] Add a 1-second elapsed ticker in `startSpinner`/`stopSpinner` plus `refreshRunningToolRows` (refresh only running tool entries) in `/Volumes/new/ggai/ggcode/internal/tui2/shell.go`
- [X] T021 [US3] Mark still-running tools `Cancelled=true` with frozen `Duration` in `finishTurn` (turn cancel or error) in `/Volumes/new/ggai/ggcode/internal/tui2/shell.go`
- [X] T022 [US3] Render status suffix priority (`failed` > `cancelled` > `running <elapsed>` > `<duration>`), cancelled color, and expand affordance (`· click to expand`, spawn keeps `· click`) in `/Volumes/new/ggai/ggcode/internal/tui2/tool_row.go` and `/Volumes/new/ggai/ggcode/internal/tui2/entry.go`
- [X] T023 [P] [US3] Add tests for duration formatting, running elapsed, cancellation, and affordance; update affected assertions in `/Volumes/new/ggai/ggcode/internal/tui2/shell_test.go` and `/Volumes/new/ggai/ggcode/internal/tui2/shortcuts_test.go`
- [X] T024 [US3] Verify the elapsed ticker stops on turn end and leaves no running refresh loop (test + assertions) in `/Volumes/new/ggai/ggcode/internal/tui2/shell.go`

**Checkpoint**: US3 可独立验收（状态/耗时/提示完整）

---

## Phase 6: User Story 4 - 历史会话一致性 (Priority: P2)

**Goal**: 恢复/切换会话时历史工具行使用同一渲染；无耗时数据时不显示耗时

**Independent Test**: 恢复含多类工具调用的历史会话，与实时行外观一致；历史行不出现耗时字段

### Implementation for User Story 4

- [X] T025 [US4] Verify and adjust `entryFromMessage`/`SetMessages` so restored tool rows share the category renderer and keep zero `StartedAt`/`Duration` in `/Volumes/new/ggai/ggcode/internal/tui2/shell.go`
- [X] T026 [P] [US4] Extend restored-history tests for edit/command/search category rendering and no-duration assertion in `/Volumes/new/ggai/ggcode/internal/tui2/history_tool_test.go`
- [X] T027 [US4] Extend session-switch coverage to confirm category rendering survives `SetMessages` in `/Volumes/new/ggai/ggcode/internal/tui2/history_tool_test.go`

**Checkpoint**: US4 可独立验收（历史与实时一致）

---

## Phase 7: Polish & Cross-Cutting Concerns

**Purpose**: 格式、静态检查、性能、文档与清理

- [X] T028 [P] Run pinned gofmt on all changed files via `./scripts/dev/gofmt-pinned.sh -w` in `/Volumes/new/ggai/ggcode`
- [X] T029 Run `go vet -tags goolm ./internal/tool/... ./internal/tui2/...` and fix any findings in `/Volumes/new/ggai/ggcode`
- [X] T030 [P] Run the 5000-entry soak test `go test -tags goolm ./internal/tui2 -run TestSoakLargeMixedTranscriptSetMessages -count=1` and confirm it stays under the existing 500ms threshold in `/Volumes/new/ggai/ggcode`
- [X] T031 [P] Document the tool category glyph/body matrix in `/Volumes/new/ggai/ggcode/docs/ux/tui2-baseline/README.md`
- [X] T032 Remove dead tool-row helpers only after confirming no callers (keep `toolArgsText` used by export/dialogs) in `/Volumes/new/ggai/ggcode/internal/tui2/entry.go`

---

## Phase 8: Verification

<!-- verification_scope: build+ui -->

**Purpose**: 构建、可运行性验证与（按用户选择）UI 验证

- [X] T033 Build project and fix any compilation errors: `go build -tags goolm ./...` plus targeted `go test -tags goolm ./internal/tool/... ./internal/tui2/...` in `/Volumes/new/ggai/ggcode`
- [X] T034 Deploy/smoke the TUI in a PTY: `go build -tags goolm -o /tmp/ggcode-tui2-polish ./cmd/ggcode`, launch under tmux/script against a temp session, capture pane text to `/tmp/tui2-tool-rows.txt` in `/Volumes/new/ggai/ggcode`
- [X] T035 Run UI verification against the deployed TUI covering User Story 1–4 scenarios (folded category rows, expanded diff/output/search/read, elapsed/done/failed/cancelled states, restored history). Use tcell simulation tests and the PTY capture; HarmonyOS `verify_ui` is not applicable to this Go terminal UI. Record pass/fail per story in `/Volumes/new/ggai/ggcode/spec/tui2-tool-call-polish/tasks.md`

### Verification Results (T035, 2026-12-20)

Build: `go build -tags goolm ./...` → PASS (exit 0). Tests: `go test -tags goolm -p 1 -parallel 1 ./internal/tool/... ./internal/tui2/...` → both packages `ok` (tool 146.4s, tui2 20.7s). Vet: `go vet -tags goolm ./internal/tool/... ./internal/tui2/...` → clean. Soak: `TestSoakLargeMixedTranscriptSetMessages` → PASS (68.7ms, threshold 500ms).
PTY smoke: `/tmp/ggcode-tui2-polish` in tmux 120×40 → boots to transcript + composer (`❯ Message or /command…`) + status line (`● Ready`), capture at `/tmp/tui2-tool-rows.txt`, no crash.

| 用户故事 | 结果 | 证据（attempt 1，无需修复） |
|---|---|---|
| US1 折叠行类别图标/摘要 | PASS | `go test -tags goolm ./internal/tool ./internal/tui2 -run '^(TestCategoryOf\|TestToolCategoryValuesAreDistinct\|TestToolCategoryGlyphsAreDistinct\|TestToolMarkerGlyphPerCategory\|TestToolHeaderSuffixComposition\|TestToolHeaderSpawnKeepsClickAffordance\|TestCollapsedToolRowStaysSingleLineAtNarrowWidth\|TestTranscriptUsesColoredRoleMarkersWithWhitespace)$'` — 8/8 |
| US2 展开类别富内容 | PASS | `go test -tags goolm ./internal/tui2 -run '^(TestEditToolBodyRendersDiffWithCounts\|TestMultiFileEditDiffIsSegmentedPerFile\|TestEditToolBodyKeepsErrorResult\|TestCommandToolBodyShowsOutputAndExitStatus\|TestCommandToolBodyWithoutExitCodeDoesNotFabricateZero\|TestCommandToolBodyEmptyOutputShowsPlaceholder\|TestSearchToolBodySummarizesHitsAndZeroHits\|TestReadToolBodyMetaAndContent\|TestGenericToolBodyFallsBackToArgsAndResult\|TestWebToolBodyFirstLineMeta\|TestToolBodyMetaExtractionHelpers\|TestExpandedToolBodyHeightMatchesRenderedLines\|TestExpandedEditDiffColorsAddAndDelDifferently\|TestToolRowsExpandAndCollapseWithoutOverlap)$'` — 14/14 |
| US3 状态/耗时/可发现性 | PASS | `go test -tags goolm ./internal/tui2 -run '^(TestFormatToolDuration\|TestToolResultFreezesMeasuredDuration\|TestElapsedTickerUpdatesRunningRow\|TestTurnCancelMarksRunningToolCancelled\|TestCollapsedRowsExposeExpandAffordance\|TestElapsedTickerStopsWithTurn\|TestToolBodyChromeLocalizesToChinese)$'` — 7/7 |
| US4 历史会话一致性 | PASS | `go test -tags goolm ./internal/tui2 -run '^(TestRestoredHistoryUsesCategoryRendererWithoutDuration\|TestSessionSwitchKeepsCategoryRendering\|TestLoadedSessionHistoryRendersToolCallsAndResults\|TestToolCallChunkAndDoneShareOneRow\|TestToolResultWithoutDoneStillRenders)$'` — 5/5 |

No code was modified during verification; Phase 2 (final no-fix pass) skipped as authoritative Phase 1 results already green.

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T003
  T002 --> T003
  T003 --> T004
  T003 --> T005
  T001 --> T005
  T001 --> T006
  T003 --> T007
  T005 --> T007
  T007 --> T008
  T008 --> T009
  T008 --> T010
  T007 --> T011
  T011 --> T012
  T011 --> T013
  T011 --> T014
  T012 --> T014
  T014 --> T015
  T013 --> T015
  T015 --> T016
  T015 --> T017
  T005 --> T018
  T005 --> T019
  T018 --> T020
  T019 --> T020
  T019 --> T021
  T008 --> T022
  T018 --> T022
  T021 --> T022
  T022 --> T023
  T020 --> T024
  T008 --> T025
  T015 --> T025
  T025 --> T026
  T025 --> T027
  T015 --> T028
  T028 --> T029
  T015 --> T030
  T022 --> T031
  T015 --> T032
  T028 --> T033
  T029 --> T033
  T033 --> T034
  T034 --> T035
```

## Dependencies & Execution Order

### Phase Dependencies

- **Setup (Phase 1)**: 无依赖，可立即开始
- **Foundational (Phase 2)**: 依赖 Setup 完成，阻塞所有用户故事
- **User Stories (Phase 3–6)**: 依赖 Foundational 完成
  - 可按优先级串行（US1 → US2 → US3 → US4）
  - US4 依赖 US1/US2 的渲染入口完成后才能验证一致性
- **Polish (Phase 7)**: 依赖所有目标用户故事完成
- **Verification (Phase 8)**: 依赖 Polish 完成，严格串行执行

### User Story Dependencies

- **US1 (P1)**: Foundational 完成后可开始，无其他故事依赖
- **US2 (P1)**: 依赖 US1 的 `tool_row.go` 头部/行框架；富内容体可独立验证
- **US3 (P2)**: 依赖 Foundational 状态字段与 US1 头部；可独立验证
- **US4 (P2)**: 依赖 US1/US2 渲染入口；仅验证恢复路径，不新增渲染规则

### Within Each User Story

- 先实现渲染/状态逻辑，再补测试
- 同一文件的任务按任务 ID 顺序执行
- 每个故事完成即运行 `go test -tags goolm ./internal/tui2/...` 验证独立可交付
- 故事完成后才能进入下一优先级

## ⚡ Parallel Execution Guide

| Phase | Tasks | Required Files | Execution Notes |
|---|---|---|---|
| Setup | T001, T002 | repo root | T002 与 T001 可同时执行 |
| Foundational | T003, T004, T005, T006 | `internal/tool/category.go`, `internal/tui2/entry.go`, `internal/tui2/i18n.go` | T004/T006 可在 T003/T001 后并行 |
| US1 | T007–T010 | `internal/tui2/tool_row.go`, `entry.go`, tests | T009 在 T008 后并行；T010 独立更新测试断言 |
| US2 | T011–T017 | `internal/tui2/tool_row.go`, `entry.go`, `approval_preview.go` | T013 与 T011 后并行；T016/T017 在 T015 后并行 |
| US3 | T018–T024 | `internal/tui2/tool_row.go`, `tool_events.go`, `shell.go` | T018/T019 可并行；T023/T024 在 T022 后并行 |
| US4 | T025–T027 | `internal/tui2/shell.go`, `history_tool_test.go` | T026/T027 在 T025 后并行 |
| Polish | T028–T032 | repo root, `docs/ux/tui2-baseline/README.md` | T028/T030/T031 可并行；T032 最后 |
| Verification | T033–T035 | repo root | 严格串行：build → deploy → UI verify |

## Parallel Example

US2 的测试与高度一致性验证可在 T015 完成后并行启动：

```text
Task: T016 按类别富内容测试（tool_row_test.go）
Task: T017 展开/折叠高度一致性仿真测试（tool_row_test.go）
```

US3 的耗时测试与 ticker 生命周期测试可在 T022 完成后并行启动：

```text
Task: T023 duration/cancel/affordance 测试
Task: T024 ticker 停止与无泄漏验证
```

---

## Implementation Strategy

### MVP First (User Story 1 + 2)

1. 完成 Phase 1 Setup 与 Phase 2 Foundational
2. 完成 US1（类别图标 + 折叠行）
3. 完成 US2（按类别富内容）
4. **STOP and VALIDATE**：用仿真测试与 PTY 验证折叠/展开的核心价值
5. 继续 US3/US4 补齐状态、耗时与历史一致性

### Incremental Delivery

1. Setup + Foundational → 基础就绪
2. US1 → 类别可区分（可演示）
3. US2 → 富内容展开（核心价值完成）
4. US3 → 状态/耗时/提示（专业感）
5. US4 → 历史一致（完整闭环）
6. Polish + Verification → 可交付

---

## Notes

- `[P]` 任务位于不同文件且无未完成依赖
- 每个用户故事完成时先跑对应测试再进入下一故事
- 不修改 `/Volumes/new/ggai/go-opentui` 与 `go.mod`
- 不修改 agent/provider 事件协议；历史 `Message` 结构不扩展
- 工具自身标签/参数/输出保持原文，仅 chrome 文案走 `trUI`
- 每完成一个逻辑组运行 `go test -tags goolm ./internal/tui2/...` 防止回归

---
