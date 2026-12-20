# Implementation Plan: 静默 MCP 迁移告警

**Input**: Feature specification from `/Volumes/new/ggai/ggcode/.ggcode/worktrees/quiet-mcp-migration-warnings/spec/quiet-mcp-migration-warnings/spec.md`

## Summary

将 MCP 迁移诊断（同名/重复跳过、迁移源读取失败、transport 不支持、缺少 command/URL、迁移 info）从所有启动界面与 stderr 中移除，只在 debug 日志（category=`mcp`）记录。实现上在 `internal/mcp/migration.go` 的两个公共入口（`MergeStartupServersWithDeleted`、`PersistUserClaudeServers`）统一记录诊断并返回空 warning 列表，保留内部 `mergeServers` 的诊断生成能力；同步简化各调用点的 warning 打印逻辑；项目 MCP 门禁/审批 warning 保持原样。所有改动在独立 worktree 中完成，通过分支 + Ready PR 交付，PR 包含 spec 文档。

## Technical Context

**Language/Version**: Go 1.26.10（`go.mod` 锁定工具链；构建/测试必须带 `goolm` tag）
**Primary Dependencies**: `internal/mcp`、`internal/debug`、`internal/config`、`internal/agentruntime`、`cmd/ggcode`（cobra）、`desktop/wailskit`（主模块内包）
**State Management**: N/A（无 ArkTS/前端状态）
**Storage**: N/A（仅读取其他 agent 的 MCP 配置文件并写 debug 日志；不新增持久化）
**Testing**: Go `testing`；`go test -tags goolm ./internal/mcp/... ./internal/agentruntime/... ./cmd/ggcode/... ./desktop/wailskit/...`；`make verify-ci`；tui2/PTY 启动冒烟
**Target Platform**: ggcode 所有入口：tui2、legacy TUI、plain、daemon、serve、desktop/wailskit、`ggcode mcp` 命令
**Project Type**: Go CLI/TUI monorepo
**Performance Goals**: 启动路径无新增网络/IO；诊断数量小（个位数），debug 日志为 O(n)；不引入可感知启动延迟
**Constraints**: 迁移合并/持久化/tombstone 语义不变；项目门禁/审批 warning 保留；硬错误仍致命；不新增 CLI flag/配置；不修改 `go.mod`；公共函数签名保持不变；所有代码/规划改动仅在 worktree
**Scale/Scope**: 1 个核心文件（`internal/mcp/migration.go`）+ 约 7 个调用点 + 3–4 个测试文件；交付为 worktree + 分支 + Ready PR

## Project Structure

### Documentation (this feature, inside the worktree)

```text
/Volumes/new/ggai/ggcode/.ggcode/worktrees/quiet-mcp-migration-warnings/spec/
├── feature.json
└── quiet-mcp-migration-warnings/
    ├── spec.md
    ├── plan.md              # 本文件
    └── tasks.md             # Phase 3 产出
```

### Source Code (worktree root: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/quiet-mcp-migration-warnings`)

```text
internal/mcp/
├── migration.go             # 修改：公共入口记录 debug 并返回空 warnings；internal mergeServers 保留诊断生成
└── migration_test.go        # 修改/新增：公共 API 静默、迁移语义不变

internal/agentruntime/
├── interactive_core.go      # 修改：StartupNotices 只收集 gateWarnings
├── mcp_hotreload.go         # 修改：热重载只记录 gateWarnings
└── startup_notices_test.go  # 修改/新增：迁移诊断不进入 notices，门禁 warning 保留

cmd/ggcode/
├── root.go                  # 修改：删除 PersistUserClaudeServers warning 打印循环
├── daemon.go                # 修改：同上
├── serve.go                 # 修改：同上
└── mcp_cmd.go               # 修改：删除迁移 warning 打印；保留项目审批/状态输出

desktop/wailskit/
├── mcp.go                   # 修改：mcp:gate 事件只携带 gateWarnings/blocked，不再携带迁移 warning
└── mcp_project_gate_reload_test.go  # 视需要补充断言（门禁事件仍触发）
```

**Structure Decision**: 沿用 ggcode 现有 Go 仓库结构（HarmonyOS/ArkTS 结构规则不适用）。不新增包/子模块；修复集中在迁移层的公共边界，调用点仅做减法，降低跨模块风险。所有变更在独立 worktree 中实施，主树保持干净。

## Complexity Tracking

无架构违反项。需要特别注意的跨模块点：

| 关注点 | 处理方式 | 理由 |
|---|---|---|
| `desktop/wailskit` 的 `mcp:gate` 事件 | 仅保留 `gateWarnings` 与 `blocked` | 桌面端仍需展示项目门禁告警，但迁移诊断必须静默 |
| 公共函数签名 | 保持不变（warnings 返回空切片） | 避免影响 `desktop/ggcode-desktop-wails` 等独立模块的编译兼容性 |
| `ggcode mcp` 命令 | 迁移 warning 静默；项目状态/审批输出保留 | 满足“所有路径静默迁移告警”，同时不丢失审批信息 |

## Research & Decisions

### R-001: 静默位置选择

- **Decision**: 在 `internal/mcp/migration.go` 的两个公共入口统一 `debug.Log("mcp", ...)` 并返回空 warning 列表；内部 `mergeServers` 继续生成诊断字符串。
- **Rationale**: 一处修改即可覆盖全部调用方（TUI、daemon、serve、desktop、CLI），无需在每个调用点做字符串过滤；内部诊断生成保持可测试/可扩展。
- **Alternatives considered**: (a) 在每个调用点过滤字符串 —— 否决：重复且易漏（desktop/CLI/TUI 多路径）；(b) 直接删除诊断生成 —— 否决：失去 debug 排查能力。

### R-002: 调用点简化

- **Decision**: 删除 `root.go`/`daemon.go`/`serve.go`/`mcp_cmd.go` 的迁移 warning 打印循环；`interactive_core.go` 只把 `gateWarnings` 放入 `StartupNotices`；`mcp_hotreload.go` 只记录 `gateWarnings`；`desktop/wailskit/mcp.go` 的 `mcp:gate` payload 只包含 `gateWarnings`/`blocked`。
- **Rationale**: 让“迁移静默、门禁可见”的边界在代码上显式，防止后续重新引入打印。
- **Alternatives considered**: 保留循环但依赖空切片 —— 否决：误导维护者，且未来若公共 API 恢复 warnings 会重新产生噪声。

### R-003: 硬错误保持

- **Decision**: 仅静默 warning/info 列表；`PersistUserClaudeServers` 的 `error` 返回值与各调用点的错误处理保持不变。
- **Rationale**: 配置保存失败等属于真实故障，必须阻止启动并报错。
- **Alternatives considered**: 连错误一起静默 —— 否决：会掩盖配置损坏/磁盘写入失败。

### R-004: 项目门禁/审批告警保留

- **Decision**: 不修改 `internal/mcp/project_gate.go` 的 gate warning 文本与 `applyProjectMCPGate`/`GateProjectServers` 行为；`ProjectServersStatus` 的 status 行与审批错误保持；`mcp_cmd.go` 的 `list-project` 输出保留。
- **Rationale**: 未审批项目 server 被拦截属于安全关键信息，与迁移噪声性质不同。
- **Alternatives considered**: 一并静默 —— 否决：会造成安全告警丢失。

### R-005: Debug 日志契约

- **Decision**: 每条被静默诊断使用 `debug.Log("mcp", "%s", diagnostic)`；迁移 info 同样记录；不改变日志格式中的原始文本。
- **Rationale**: 与现有 `internal/mcp` 其他文件的 debug category 一致，便于按 `mcp` 过滤排查。
- **Alternatives considered**: 新 category（如 `mcp-migration`）—— 否决：现有排查习惯使用 `mcp`，且需求未要求新分类。

### R-006: 测试策略

- **Decision**: 
  - 更新 `internal/mcp/migration_test.go`：公共 API 返回空 warnings；持久化/合并/tombstone 语义断言保持不变。
  - 新增/扩展 `internal/agentruntime/startup_notices_test.go`：构造同名迁移源 + 未审批项目 server，断言 `StartupNotices` 不含迁移文本但包含门禁 warning。
  - 视需要更新 `desktop/wailskit/mcp_project_gate_reload_test.go`：确认 `mcp:gate` 仍触发且只包含门禁信息。
- **Rationale**: 覆盖用户可见行为（无迁移系统消息）与安全边界（门禁 warning 仍在），同时锁定迁移结果不变。
- **Alternatives considered**: 仅测公共函数返回空 —— 否决：无法防止调用点重新打印或 StartupNotices 重新聚合。

### R-007: 交付流程（worktree + PR）

- **Decision**: 在 `/Volumes/new/ggai/ggcode/.ggcode/worktrees/quiet-mcp-migration-warnings`（分支 `fix/quiet-mcp-migration-warnings`，基于 `origin/main`）完成 spec、代码、测试；使用 pinned gofmt；提交信息遵循仓库 conventional commit 风格；推送后创建 Ready PR（base `main`），PR 包含 `spec/quiet-mcp-migration-warnings/`。
- **Rationale**: 共享工作区中避免主树冲突；PR 便于审阅与回滚；spec 随代码入库保留决策记录。
- **Alternatives considered**: 主树直接修改 —— 否决（用户明确要求）；只提交代码不带 spec —— 否决（用户选择包含 spec）。

### R-008: 不新增开关

- **Decision**: 不增加 `--verbose`/配置项；静默为默认行为，debug 日志由现有 `debug.Init` 控制。
- **Rationale**: 需求明确“不需要打印”，新增开关会增加测试面与文档负担。
- **Alternatives considered**: 增加 `--show-migration-warnings` —— 否决：范围外，后续可按需追加。

## Data Model

无持久化数据模型变更。诊断去向约定：

| 诊断类型 | 产生位置 | 去向 |
|---|---|---|
| 同名已存在 / duplicate signature | `mergeServers` | debug (`mcp`) |
| 迁移源读取失败 | `loadClaudeServers` | debug (`mcp`) |
| 缺少 command/URL、transport 不支持 | `loadClaudeServers` | debug (`mcp`) |
| 迁移成功 info | `PersistUserClaudeServers` | debug (`mcp`) |
| 配置保存失败 | `PersistUserClaudeServers` | `error` 返回（致命） |
| 项目 MCP 门禁/审批 warning | `applyProjectMCPGate` / `GateProjectServers` | StartupNotice / stderr / desktop `mcp:gate`（保持） |

公共 API 返回契约：

- `MergeStartupServersWithDeleted` 第二个返回值恒为空（nil/空切片）。
- `PersistUserClaudeServers` 第一个返回值恒为空（nil/空切片）；`persisted` 与 `error` 语义不变。
- `ProjectServersStatus` 的 warning 列表恒为空；status 行与 error 语义不变。

## Contracts & Interfaces

### `internal/mcp`

- `func MergeStartupServersWithDeleted(workingDir string, explicit []config.MCPServerConfig, deleted []string) ([]config.MCPServerConfig, []string)`：签名不变；诊断写入 debug；warnings 返回 nil。
- `func PersistUserClaudeServers(cfg *config.Config) ([]string, bool, error)`：签名不变；诊断与迁移 info 写入 debug；warnings 返回 nil；`error` 保持。
- `func mergeServers(...) ([]config.MCPServerConfig, []string)`：内部签名与诊断生成不变（供同包测试/未来扩展）。
- `func ProjectServersStatus(...) ([]ProjectServerStatus, []string, error)`：签名不变；warnings 来自迁移路径时为 nil；status/error 不变。

### 调用点

- `cmd/ggcode/root.go`、`daemon.go`、`serve.go`、`mcp_cmd.go`：`PersistUserClaudeServers` 只处理 `error`，不打印 warnings。
- `internal/agentruntime/interactive_core.go`：`StartupNotices = gateWarnings`（迁移 warnings 不再进入）。
- `internal/agentruntime/mcp_hotreload.go`：仅 `gateWarnings` 写 debug。
- `desktop/wailskit/mcp.go`：`mcp:gate` 事件的 `warnings` 字段只含 `gateWarnings`；`blocked` 逻辑不变。

### 交付契约

- Worktree：`/Volumes/new/ggai/ggcode/.ggcode/worktrees/quiet-mcp-migration-warnings`
- Branch：`fix/quiet-mcp-migration-warnings`，base `origin/main`（`6f0f2d0ab`）
- PR：Ready、base `main`、包含代码 + `spec/quiet-mcp-migration-warnings/`
- 主树：不得出现本特性的代码改动；spec 目录只存在于 worktree

### 测试契约

- `go test -tags goolm ./internal/mcp/... ./internal/agentruntime/... ./cmd/ggcode/... ./desktop/wailskit/...` 全绿。
- 新增/更新测试覆盖：公共 API 静默、迁移结果不变、`StartupNotices` 无迁移文本、门禁 warning 保留。
- `make verify-ci` 或等价 build+vet+test 通过；pinned gofmt 干净。
