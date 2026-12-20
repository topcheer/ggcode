# Implementation Plan: tui2 工具调用渲染美化

**Input**: Feature specification from `/Volumes/new/ggai/ggcode/spec/tui2-tool-call-polish/spec.md`

## Summary

为 tui2 transcript 的工具行建立"按类别定制"的渲染管线：折叠行 = 单色 Unicode 类别图标 + 友好摘要 + 状态/耗时/展开提示；展开内容 = 按类别生成的富内容（编辑类 diff、命令类输出+退出码、搜索类命中摘要、读取类路径/行数摘要、通用回退）。实现上复用 `internal/tool` 的标签层并新增类别映射，在 `internal/tui2` 内新增工具行渲染模块（计划模型 + 缓存），复用 `internal/diff` 与现有审批预览的 diff 生成能力，使用 go-opentui 现有 `Text`/`Diff` 组件，新增秒级计时器刷新运行中耗时，并扩展 `ToolState` 记录开始时间/总耗时/取消状态。

## Technical Context

**Language/Version**: Go 1.26.10（`go.mod` 锁定工具链；所有构建/测试必须带 `goolm` tag）
**Primary Dependencies**: `github.com/topcheer/go-opentui v0.4.7`（widgets: `Text`、`Diff`、`VirtualList`）、`internal/tool` 展示层、`internal/diff`、`internal/provider` 事件、`internal/agent` 事件发射（不修改协议）
**State Management**: N/A（Go 终端 UI；Shell + Entry/ToolState 内存状态；非 ArkTS）
**Storage**: N/A（会话 JSONL 由 `internal/session` 管理，本特性只消费既有历史消息数据）
**Testing**: Go `testing` + tcell 仿真屏（`newSim`、`startRun`、`waitText`、`clickCell`、`uiEval`、`screenText`）；命令 `go test -tags goolm ./internal/tool/... ./internal/tui2/...`；CI 门禁 `make verify-ci`
**Target Platform**: macOS/Linux/Windows 终端，支持 Unicode 单色符号与 256 色
**Project Type**: CLI/TUI（Go monorepo）
**Performance Goals**: 5000 条混合 transcript 的 `SetMessages`+首帧保持现有 <500ms 阈值；运行中耗时刷新为每工具每秒至多 1 次行刷新；富内容 diff 仅对展开行按缓存生成
**Constraints**: 仅改 tui2 transcript 工具行；不改 agent/provider 事件协议；不改 `go.mod`（保持 go-opentui v0.4.7）；虚拟列表高度测量必须与实际绘制节点逐行一致
**Scale/Scope**: 新增 2 个源文件 + 1 个映射文件，修改约 6 个 tui2 文件；新增/更新约 6 个测试文件

## Project Structure

### Documentation (this feature)

```text
/Volumes/new/ggai/ggcode/spec/tui2-tool-call-polish/
├── spec.md
├── plan.md              # 本文件
└── tasks.md             # Phase 3 产出
```

### Source Code (repository root)

```text
/Volumes/new/ggai/ggcode/internal/tool/
├── category.go              # 新增：ToolCategory 枚举 + CategoryOf 映射（全量、含未知回退）
└── category_test.go         # 新增：类别映射表驱动测试

/Volumes/new/ggai/ggcode/internal/tui2/
├── tool_row.go              # 新增：类别图标、头部后缀（状态/耗时/展开提示）、富内容计划与缓存、时长格式化
├── tool_row_test.go         # 新增：类别/头部/富内容/取消/历史恢复测试
├── entry.go                 # 修改：EntryTool 分支改为委托 tool_row.go（header/height/glyph/role color/body）
├── tool_events.go           # 修改：创建行时记录 StartedAt；结果时冻结 Duration
├── shell.go                 # 修改：1s 耗时 ticker 生命周期；finishTurn 标记 Cancelled；startSpinner/stopSpinner
├── i18n.go                  # 修改：新增 chrome 文案（展开提示/取消/无输出/输出/差异/退出码/命中）
├── approval_preview.go      # 修改（最小）：导出 args→diff 文本的复用入口（保持审批弹窗行为不变）
└── markdown_widget.go       # 不改（references only）

/Volumes/new/ggai/ggcode/internal/diff/
└── diff.go                  # 复用：UnifiedDiff（不修改）
```

**Structure Decision**: 沿用 ggcode 现有 Go 仓库结构与 `internal/tui2` 单包布局（HarmonyOS/ArkTS 结构规则不适用）。类别映射放在 `internal/tool` 现有标签层旁，避免在 tui2 复制工具名列表导致漂移；所有渲染逻辑集中在新增的 `internal/tui2/tool_row.go`，不新增子包，不改变现有包边界。

## Complexity Tracking

无违反项。唯一跨包新增为 `internal/tool/category.go`：仅新增导出函数/类型，不修改既有 `DescribeTool`/`DescribeToolResult` 行为；这样做是为了让"工具名 → 类别"与既有标签映射同源，避免两处维护。

## Research & Decisions

### R-001: 是否修改 go-opentui 源头

- **Decision**: 本特性不修改 `/Volumes/new/ggai/go-opentui`，仅使用其 v0.4.7 现有 API（`widgets.Text`、`widgets.Diff` 含 `HeightFor`、`core.Style/Palette`）。
- **Rationale**: ggcode 的 `go.mod` 固定 `github.com/topcheer/go-opentui v0.4.7`；引用兄弟目录需要 `replace` 或本地 `go.work`，CI 无法解析外部路径，会破坏 `make verify-ci`。现有组件已覆盖全部需求（文本换行测量、diff 分行着色与高度查询）。
- **Alternatives considered**: (a) 在 ggcode 加 `replace ../go-opentui` —— 否决：CI/发布不可复现；(b) 在 tui2 自写 diff 组件 —— 否决：重复已有测试覆盖的组件。若后续遇到现有 API 无法满足的硬阻塞，应在 `../go-opentui` 实现并单独发版升级，本特性不包含。

### R-002: 工具类别映射的归属

- **Decision**: 在 `/Volumes/new/ggai/ggcode/internal/tool/category.go` 新增 `ToolCategory` 与 `func CategoryOf(toolName string) ToolCategory`；tui2 通过 `toolpkg.CategoryOf` 使用。
- **Rationale**: `internal/tool/labels.go` 已集中维护工具名语义；类别映射与其同源可避免新增工具时两处开关漂移。该改动为纯增量，legacy tui 行为不变。
- **Alternatives considered**: (a) tui2 本地 switch —— 否决：复制工具名清单，必然漂移；(b) 给 `ToolPresentation` 加 `Category` 字段 —— 否决：改动共享结构体及所有展示消费者，收益不足。

### R-003: 富内容"计划 + 缓存"渲染模型

- **Decision**: 新增宽度无关的 `toolBodyItem` 计划（meta/text/diff），按 `name+args+result+isError` 缓存到 `Entry`；`entryBodyHeight` 与 `buildEntryRow` 都从同一计划派生。文本高度用 `wrappedHeight`，diff 高度按行数（`Wrap=false`，一行一条视觉行）。
- **Rationale**: 现有实现中高度计算与节点构建是两套逻辑，新增 diff 后极易漂移导致 VirtualList 滚动错位；共享计划保证测量=绘制。缓存避免滚动时反复 JSON 解析与 diff 生成。
- **Alternatives considered**: (a) 只构建节点交给组件自行测量 —— 否决：VirtualList 需要独立的 `HeightFor`，无法同步取得节点测量值；(b) 用 Markdown 渲染工具结果 —— 否决：工具输出并非 Markdown，成本高且易误解；(c) 用 CodeBlock 做语法高亮 —— 本版否决：高度/宽度成本高，规格未要求。

### R-004: diff 来源与上限

- **Decision**: 编辑/写入/多文件编辑/patch 复用 `approvalPreview(toolName, args)` 生成 unified diff（`internal/diff.UnifiedDiff`，已含 240 行/16000 rune 上限），用 `widgets.Diff` 渲染，显式主题色：add=Success、del=Danger、hunk=Accent、meta=Muted；`Wrap=false`、`LineNumbers=false`。
- **Rationale**: 与审批弹窗语义完全一致、已有测试覆盖；`Wrap=false` 保证高度=行数，宽度不足由节点裁剪。
- **Alternatives considered**: (a) 从工具结果反推 diff —— 否决：结果文本不保证包含 old/new 内容；(b) 另写 diff 生成器 —— 否决：重复 `internal/diff`。

### R-005: 类别元数据的提取方式（best-effort，不改协议）

- **Decision**: 从现有 `ToolState.Args`/`Result` 字符串提取：
  - 读取类：args 路径 + 结果行数 → meta 行；
  - 搜索类：扫描结果行统计命中/文件数 → meta 行 + 原文；
  - 命令类：args 命令 + 结果输出；退出码从 `Command failed: exit status N` 或 `[Exit Code] N` 解析；无法解析时不虚构 0；
  - 编辑类：args 生成 diff；扫描 diff 的 `+`/`-` 行统计增删数；
  - 网络类：首行短文本作 meta，其余为正文；
  - 通用类：args + result 回退（现有信息不丢失）。
- **Rationale**: 不扩展 provider/agent 事件；所有信息已存在于字符串；解析失败自动降级为原文，不损失信息。
- **Alternatives considered**: (a) 扩展事件协议携带结构化元数据 —— 否决：跨模块且超出规格范围；(b) 仅解析 JSON 结果 —— 否决：多数工具返回预格式化文本。

### R-006: 运行中耗时的刷新机制

- **Decision**: 在 `startSpinner` 内新增一个 1 秒 `s.app.AddTicker`（与 90ms 状态 spinner 并列），回调仅遍历刷新 `EntryTool && Running && StartedAt 非零` 的行；`stopSpinner` 停止该 ticker。创建行时写入 `StartedAt`，结果/取消时冻结 `Duration`。
- **Rationale**: 复用既有 ticker 生命周期（返回 stop 函数），避免每帧取时间；工作量有界（仅运行中的行，每秒 1 次刷新）。
- **Alternatives considered**: (a) 每次绘制实时计算 —— 否决：头部文本只在 Refresh 时重建，需每帧失效；(b) 独立 goroutine —— 否决：既有 `AddTicker` 已是该场景的标准机制。

### R-007: 取消/中断语义

- **Decision**: `ToolState` 新增 `Cancelled bool`。`finishTurn` 对仍处于 Running 的工具行设置 `Running=false`、`Cancelled=true` 并冻结 `Duration`；头部显示"cancelled"（本地化）且使用 Muted 色。无论该回合是用户取消还是出错结束，被放弃的工具都不再渲染为成功。
- **Rationale**: 修复现状中"被放弃的工具显示为成功"的缺陷，满足 FR-007。
- **Alternatives considered**: (a) 置 `IsError=true` —— 否决：工具本身未失败，错误色与错误文案会误导；(b) 引入完整状态枚举 —— 否决：当前布尔组合已足够，重构收益低。

### R-008: 头部后缀与本地化

- **Decision**: 后缀优先级：`failed` > `cancelled` > `running <elapsed>` > `<duration>`；随后对"折叠且有可展开内容"的行追加展开提示（`· click to expand`，zh：`· 点击展开`）；spawn 行保持 `· click`（点击打开代理面板）。仅 chrome 文案走 `s.trUI`，工具标签/参数/输出保持原文。
- **Rationale**: 信息层级清晰、噪音最小，保持既有交互；现有精确匹配 i18n 机制即可满足。
- **Alternatives considered**: (a) 纯图标提示 —— 否决：可发现性差；(b) 多行提示 —— 否决：破坏紧凑单行。

### R-009: 类别图标选型

- **Decision**: 单宽单色字符：读取 `▤`(U+25A4)、编辑 `✎`(U+270E)、搜索 `⌕`(U+2315)、命令 `$`、网络/浏览 `◈`(U+25C8)、代理/任务 `◆`(U+25C6)、通用 `●`(U+25CF)。状态通过颜色（Running=Warning、Error=Danger、Success=Success、Cancelled=Muted）与后缀文本表达。
- **Rationale**: 均为非 Emoji、常见终端字体可渲染、轮廓可区分；与现有几何符号风格一致。
- **Alternatives considered**: (a) Emoji —— 用户已否决（宽度不一致）；(b) Nerd Font 图标 —— 否决：引入字体依赖。

### R-010: 历史会话恢复

- **Decision**: `Message` 不新增字段；恢复行 `StartedAt`/`Duration` 为零值，头部不显示耗时。图标/摘要/富内容全部由 name/args/result 推导，与实时行共用渲染器。
- **Rationale**: 会话 JSONL 未记录单次工具耗时；虚构数字比省略更糟。
- **Alternatives considered**: 扩展会话 schema —— 否决：范围外且历史数据仍缺失。

## Data Model

### ToolCategory（新增，`internal/tool`）

- 枚举：`ToolCategoryRead`、`ToolCategoryEdit`、`ToolCategorySearch`、`ToolCategoryCommand`、`ToolCategoryWeb`、`ToolCategoryAgent`、`ToolCategoryGeneric`。
- 映射规则（代表性工具名，未知 → Generic）：
  - Read: `read_file`、`multi_file_read`、`list_directory`
  - Edit: `edit_file`、`write_file`、`multi_edit`、`multi_edit_file`、`multi_file_edit`、`multi_file_write`、`apply_patch`
  - Search: `glob`、`grep`、`search_files`
  - Command: `run_command`、`bash`、`powershell`、`start_command`、`write_command_input`、`read_command_output`、`wait_command`
  - Web: `browser`、`web_fetch`、`web_search`（存在则映射）
  - Agent: `spawn_agent`、`teammate_spawn`、`task_*`、`swarm_*`、`cron_*`、`*_namedagent`
  - Generic: 其余（含插件/MCP 工具）

### ToolState（扩展，`internal/tui2`）

| 字段 | 类型 | 含义 |
|---|---|---|
| ID/Name/Args/Result/Running/IsError/Expanded | 既有 | 不变 |
| StartedAt | time.Time | 行首次创建（chunk/done/result）时写入；历史恢复为零值 |
| Duration | time.Duration | 结果/取消时冻结；未知为零值 |
| Cancelled | bool | 回合结束时仍运行 → true；绝不渲染为成功 |

### ToolBodyItem / 缓存（新增，`internal/tui2` 包内）

- `toolBodyItemKind`：`toolBodyMeta`（Muted 短行，自动换行）、`toolBodyText`（正文/输出，按状态着色、自动换行）、`toolBodyDiff`（unified diff，一行一条视觉行）。
- `Entry` 增加非导出缓存：`items []toolBodyItem` + `cacheKey string`（name+args+result+isError）。宽度相关高度按需计算，不入缓存。

### 状态迁移

- 准备/运行：`Running=true`，`StartedAt=now`；chunk/done 更新 Args。
- 成功：结果事件 → `Running=false`、`Done=true`、`IsError=false`、`Duration=now-StartedAt`。
- 失败：结果事件 isErr → 同上且 `IsError=true`。
- 取消：回合结束仍 Running → `Running=false`、`Cancelled=true`、`Duration` 冻结。

## Contracts & Interfaces

### `internal/tool`

- `type ToolCategory uint8` 及 7 个导出常量。
- `func CategoryOf(toolName string) ToolCategory`：纯函数、全量、未知回退 Generic；不改变 `DescribeTool`/`DescribeToolResult` 的签名与行为。

### `internal/tui2`

- `func (s *Shell) toolCategory(e *Entry) toolpkg.ToolCategory`
- `func (s *Shell) toolMarkerGlyph(e *Entry) string`（`entryMarkerGlyph` 的 EntryTool 分支委托）
- `func (s *Shell) toolHeaderSuffix(e *Entry) string`（本地化状态/耗时/展开提示）
- `func (s *Shell) toolBodyItems(e *Entry) []toolBodyItem`（带缓存）
- `func (s *Shell) toolBodyHeight(e *Entry, cw int) int`（与绘制同源）
- `func (s *Shell) addToolBodyNodes(rowID string, e *Entry, add func(*core.Node))`
- `func formatToolDuration(d time.Duration) string`（`0.4s` / `12s` / `1m12s`；零值 → 空串）
- `func (s *Shell) refreshRunningToolRows()`（1s ticker 回调）
- `startSpinner`/`stopSpinner` 管理耗时 ticker 句柄；`finishTurn` 标记 Cancelled。
- 复用入口：`func toolDiffPreview(toolName, args string) (label, diff string, ok bool)`（薄封装 `approvalPreview`，不改变其行为）

### UI 契约（transcript 行）

折叠示例：
- `$ ls -la · 0.8s · click to expand`
- `✎ internal/tui2/entry.go · 1.2s`
- `⌕ CategoryOf · 0.1s`
- `▤ README.md · failed`
- spawn：`◆ Spawn agent … · click`

展开内容：
- 编辑：meta `path · +12 −3` + diff（增绿删红）
- 命令：命令行（Muted）+ 输出正文 + 可解析时的退出码/失败状态
- 搜索：`N matches in M files` meta + 结果原文（零命中明确提示）
- 读取：`path · N lines` meta + 内容
- 通用：`args`/`result` 分区（Muted 标签）+ 原文

新增 `zhUIStrings` 键：`click to expand`、`cancelled`、`running`、`no output`、`output`、`diff`、`result`、`exit status`、`matches`、`files`、`waiting for result…`（复用既有 `args`）。

### 测试契约

- `go test -tags goolm ./internal/tool/... ./internal/tui2/...`
- 新增覆盖：类别映射全表；7 类图标互不相同；运行/完成/失败/取消的头部后缀；编辑 diff 展开；历史恢复无耗时；两种宽度下展开高度与绘制行数一致。
- 需同步更新：`layout_polish_test.go`（`● ls -la` → `$ ls -la`）、`history_tool_test.go`（失败行后缀含耗时规则）、`tool_events_test.go`（StartedAt/Duration 断言）、`shell_test.go`/`shortcuts_test.go`（展开提示文案）。
