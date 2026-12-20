# Implementation Plan: Autopilot 长等待路由（等待信号 + 一次性 cron）

**Input**: Feature specification from `/Volumes/new/ggai/ggcode/.ggcode/worktrees/autopilot-wait-signal/spec/autopilot-wait-signal/spec.md`

## Summary

新增两个互补机制，解决 autopilot 在外部等待场景下的空转与长 sleep 问题：

1. **策略师等待信号**：`<WAITING_FOR_EXTERNAL/>` + 原因。策略师解析出新状态后，agent 干净结束当前 run、保留 autopilot goal、只发一条简短 system 消息，不注入完整 goal/guidance。
2. **长等待路由**：`cron_create` 新增 `after`/`after_seconds` 一次性延迟参数（内部使用 `cron.Scheduler.CreateOneShotAt` 的 durable 一次性任务）；`sleep` 工具在描述与 ≥60s 的结果中引导模型改用 `cron_create one_shot=true after="3m"`，sleep 仅用于 ≤60s 短轮询。

全部改动在独立 worktree `/Volumes/new/ggai/ggcode/.ggcode/worktrees/autopilot-wait-signal`（分支 `feat/autopilot-wait-signal`）完成，通过 Ready PR 交付并包含 spec。

## Technical Context

**Language/Version**: Go 1.26.10（`go.mod` 锁定；构建/测试必须带 `goolm` tag）
**Primary Dependencies**: `internal/agent`（策略师/autopilot）、`internal/tool`（sleep/cron_create/labels）、`internal/cron`（Scheduler）、`internal/provider`（StreamEvent）、`internal/debug`
**State Management**: N/A（Go 运行时状态；autopilot goal 为进程内状态）
**Storage**: `internal/cron` 的持久化 store（仅延迟 one-shot 使用 `CreateOneShotAt` 的 durable 语义）；无新增存储
**Testing**: Go `testing`；`go test -tags goolm ./internal/agent/... ./internal/tool/... ./internal/cron/...`；`make verify-ci`；autopilot mock provider + 纯函数测试（避免真实 60s sleep）
**Target Platform**: 所有 autopilot 入口（TUI/daemon/serve/desktop/IM）；工具层为共享层
**Project Type**: Go CLI/TUI monorepo
**Performance Goals**: 无新增网络/IO；等待路径将单 run 策略师调用从最多 100 次降到 1 次；sleep 提示为常数时间字符串拼接
**Constraints**: 不改变 `<GOAL_ACHIEVED/>`、普通 guidance、现有 cron 表达式路径、sleep 180s 硬上限；不新增 CLI flag/配置；不修改 go.mod；所有代码/规划仅在 worktree
**Scale/Scope**: `internal/agent` 2 个文件 + 测试；`internal/tool` 3 个文件 + 测试；`internal/cron` 复用现有 API；docs 2 个文件；worktree + PR

## Project Structure

### Documentation (this feature, inside the worktree)

```text
/Volumes/new/ggai/ggcode/.ggcode/worktrees/autopilot-wait-signal/spec/
├── feature.json
└── autopilot-wait-signal/
    ├── spec.md
    ├── plan.md              # 本文件
    └── tasks.md             # Phase 3 产出
```

### Source Code (worktree root: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/autopilot-wait-signal`)

```text
internal/agent/
├── autopilot_strategist.go      # 修改：等待标记常量/解析、strategistResult.Waiting、原因清洗、系统提示更新
├── chat_response_processing.go  # 修改：等待分支（干净结束、保留 goal、一条 system 消息、不注入 guidance）
├── autopilot_wait_signal_test.go # 新增：等待信号/优先级/大小写/下一轮恢复/原因清洗测试
└── autopilot_no_forced_stop_test.go # 回归：现有 no-progress 测试保持通过

internal/tool/
├── sleep.go                     # 修改：60s 软阈值描述、结果动态 cron 建议、超限错误提到 after
├── sleep_test.go                # 修改/新增：描述与纯函数 hint 测试
├── cron_tools.go                # 修改：cron_create 新增 after/after_seconds、校验、CreateOneShotAt、结果 note
├── cron_tools_test.go           # 修改/新增：延迟创建/校验/冲突测试（或新增 zz_oneshot_delay_test.go）
└── labels.go                    # 修改：describeCronCreateResult 支持无 cron_expr 的延迟 one-shot 摘要

internal/cron/
└── scheduler.go                 # 复用：CreateOneShotAt（不修改）

docs/
├── guide/modes.md               # 修改：strategist 停止条件加入等待信号
└── design/agent-loop.md         # 修改：等待信号 + 长等待路由说明
```

**Structure Decision**: 沿用 ggcode 现有 Go 仓库结构（HarmonyOS/ArkTS 规则不适用）。等待信号放在 `internal/agent` 现有策略师/回合处理路径；cron 延迟参数扩展现有 `cron_create` 工具；sleep 引导留在 `internal/tool`，不新增包或工具。所有改动在独立 worktree 中实施。

## Complexity Tracking

无架构违反项。需要特别注意的跨层点：

| 关注点 | 处理方式 | 理由 |
|---|---|---|
| 等待信号终止语义 | 复用 `chatTurnFatal, nil`（与 goal achieved 相同的干净结束路径），但不清理 goal | 避免引入新的 loop action/错误类型，保持 TUI 不显示 Cancelled/Error |
| cron 延迟任务持久化 | 使用 `CreateOneShotAt`（durable） | 现有 cron 表达式 one-shot 是内存态；延迟任务需要跨重启可靠性 |
| 结果 JSON 契约 | 继续使用 `jsonContentWithNote`，note 放 one-shot/durable 语义与 next fire | 保持“leading JSON”契约与现有 Unmarshal 调用方兼容 |
| 工具结果展示 | 更新 `cronJobResultView`/`describeCronCreateResult` 支持 `CronExpr==""` | tui2 等前端不应在延迟场景回退为原始 JSON |

## Research & Decisions

### R-001: 等待标记与解析

- **Decision**: 新增常量 `strategistWaitingMarker = "<WAITING_FOR_EXTERNAL/>"`；`strategistResult` 增加 `Waiting bool`；解析顺序为 complete 优先，其次 waiting；大小写不敏感（复用 `strings.ToUpper`/`Contains` 风格）。
- **Rationale**: 与现有 `<GOAL_ACHIEVED/>` 解析保持一致；complete 优先避免“目标已完成却被当成等待”的歧义。
- **Alternatives considered**: 使用 `<BLOCKED/>` 别名 —— 否决（用户明确选择单一语义标记，避免误用）；仅前缀匹配 —— 否决（现有 complete 用 Contains，保持一致性更稳）。

### R-002: 等待后的终止语义

- **Decision**: 在 `chat_response_processing.go` 的 strategist 结果链中，`Complete` 分支之后、`Guidance` 分支之前增加 `Waiting` 分支：
  - 不调用 `ClearAutopilotGoal`；
  - 不向 `contextManager` 注入 guidance；
  - 发一条 `provider.StreamEventSystem`：`[Strategist: waiting for external state - <reason>]`（reason 为空时用通用文案）；
  - `return chatTurnFatal, nil`（干净结束）。
- **Rationale**: 复用 goal achieved 的干净结束路径，TUI 不会显示 Cancelled/Error；保留 goal 让下一次 cron/用户触发继续。
- **Alternatives considered**: 返回 `context.Canceled` —— 否决（会显示 Cancelled）；新增 loop action 类型 —— 否决（改动面大且无必要）。

### R-003: 等待原因清洗

- **Decision**: 新增纯函数 `compactStrategistWaitReason(s string) string`：取首行/折叠空白、Trim、截断到约 240 rune（超出加 `…`）；空值由调用方替换为通用原因。
- **Rationale**: 避免多行/超长 reason 污染 transcript；纯函数便于单测。
- **Alternatives considered**: 直接使用完整 `Guidance` —— 否决（可能重复完整 goal/长文本）；使用 `internal/tool` 的 `compactSingleLine` —— 否决（跨包依赖且截断策略不同）。

### R-004: 策略师系统提示更新

- **Decision**: 在 `autopilot_strategist.go` 的 system prompt 中新增 “Waiting for external state” 段落：
  - 仅当没有可执行的下一步、且下一进展依赖外部事件（PR review、CI、tests、human approval、cron、external service）时使用；
  - 格式：响应以 `<WAITING_FOR_EXTERNAL/>` 开头，下一行写一句原因；
  - 禁止在仍有可执行工作、未验证完成、或只是“不想继续”时使用；
  - 与 `<GOAL_ACHIEVED/>` 互斥；完成时只用完成标记；
  - 提示：若外部事件有明确时间点，优先让 agent 用 `cron_create(one_shot=true, after="...")` 安排下一次检查。
- **Rationale**: 标记只有配合明确的使用条件才能避免策略师把“等待”当成逃避工作的出口。
- **Alternatives considered**: 只在代码里解析、不改提示 —— 否决（模型不知道标记存在）；把等待标记写进完成标记段落 —— 否决（语义混淆）。

### R-005: cron_create 延迟参数

- **Decision**: 扩展 `CronCreateTool`：
  - 参数新增 `after`（string，Go duration，如 `"90s"`/`"3m"`/`"1h"`）与 `after_seconds`（integer）；两者互斥，且只能二选一与 `cron` 互斥；
  - `after`/`after_seconds` 隐含一次性任务；与 `recurring=true` 或 `one_shot=false` 冲突时报错；
  - 延迟必须 >0 且 ≤90 天；解析失败给出可复制示例；
  - 使用 `Scheduler.CreateOneShotAt(now+delay, prompt, queueIfBusy)` 创建 durable 一次性任务；
  - 结果使用 `jsonContentWithNote`，note 说明 “durable one-shot / fires once / next fire”；
  - 不传延迟参数时，原有 cron 表达式路径完全不变；
  - `cron` 从 JSON Schema 的 `required` 移除，改由 Execute 校验“cron 或 after 二选一”。
- **Rationale**: 延迟参数比 cron 表达式更贴近“N 分钟后检查一次”的意图，显著降低模型使用门槛；`CreateOneShotAt` 已提供精确 fire time 与持久化。
- **Alternatives considered**: 仅靠 cron 表达式 —— 否决（无法表达 90s 精确延迟，且易解析错）；新增独立 `cron_once` 工具 —— 否决（工具数量增加、模型选择成本更高）；使用内存 one-shot + timer —— 否决（跨重启丢失，且需要新调度 API）。

### R-006: 延迟 one-shot 的结果展示

- **Decision**: 更新 `cronJobResultView`（增加 `Persist bool`）与 `describeCronCreateResult`：
  - `CronExpr != ""`：保持现有 “Scheduled [one-shot] <expr>” 摘要；
  - `CronExpr == "" && NextFire != ""`：摘要为 “Scheduled one-shot at <NextFire>”，payload 显示 Job ID / Mode / Next fire / Prompt / Durable；
  - 两者皆空：回退 false。
- **Rationale**: 延迟任务没有 cron 表达式，不能走原始 JSON 回退；tui2/legacy TUI 的工具行需要可读摘要。
- **Alternatives considered**: 在结果里伪造一个 cron 表达式 —— 否决（误导且无法表达秒级延迟）；强制前端解析 JSON —— 否决（每个前端重复实现）。

### R-007: sleep 工具引导

- **Decision**:
  - 更新 `SleepTool.Description()` 与参数描述：sleep 仅用于 ≤60s 短轮询；外部等待（CI/审核/测试/审批）>60s 使用 `cron_create one_shot=true after="3m"` 并结束当前回合；同一事件不要连续 sleep；180s 硬上限不变；命令 >2min 用 `start_command`；有 job ID 用 `wait_command`。
  - 新增纯函数 `sleepCronHint(d time.Duration) string`：`d >= 60s` 时返回一条简短、可复制的 `cron_create(one_shot=true, after="3m", prompt="...")` 提示；否则返回空。
  - `Execute` 成功 sleep 后，若 hint 非空则追加到结果文本。
  - 超限错误信息提到 `after` 参数。
- **Rationale**: 静态描述让模型在调用前看到；动态结果在长 sleep 发生时立即提醒。纯函数避免测试真的等待 60s。
- **Alternatives considered**: 仅在描述中写 —— 否决（模型可能忽略，截图显示连续 sleep）；仅在结果中写 —— 否决（调用前没有引导）；把 60s 设为硬限制 —— 否决（短轮询仍需要 60–180s 的空间）。

### R-008: 等待信号与 cron 的关系

- **Decision**: 两个机制独立但互补：sleep/cron 引导负责“把等待从会话中移走”；等待信号负责“策略师确认没有可执行工作后干净停止”。等待路径不自动创建 cron（保持职责分离与可预测性）；策略师提示中建议优先用 `cron_create after=...` 安排时间型检查。
- **Rationale**: 自动创建 cron 需要 agent 访问 scheduler、决定 delay/prompt，且可能重复创建；让模型显式调用工具更可控、可审计。
- **Alternatives considered**: 等待信号自动调度 cron —— 否决（需要跨层依赖与幂等 ID，超出当前范围）；等待时注入“请创建 cron”guidance —— 否决（与“不注入完整 guidance”冲突，且会多一轮策略师调用）。

### R-009: 测试策略

- **Decision**:
  - `internal/agent/autopilot_wait_signal_test.go`：mock provider（主模型 text-only；策略师返回等待/完成/普通 guidance）；覆盖单次策略师调用、goal 保留、消息文本、无 guidance 注入、大小写、完成优先、第二次 run 恢复、原因清洗。
  - `internal/tool/cron_tools_test.go`（或新文件）：`after`/`after_seconds` 创建、NextFire 误差、与 cron/recurring 冲突、非法时长、结果 note/JSON 契约、`describeCronCreateResult` 延迟摘要。
  - `internal/tool/sleep_test.go`：描述包含 60s/cron/after；`sleepCronHint` 59s/60s 边界；0s/100ms 无 hint；超限错误包含 after。
  - 回归：`TestAutopilotNoProgressNeverForceTerminates`、现有 cron/sleep 测试、`internal/cron` 测试。
- **Rationale**: 覆盖用户可见行为与工具契约，避免真实 60s 等待；mock 策略师可精确控制 stop 条件。
- **Alternatives considered**: 端到端真实 LLM 测试 —— 否决（不稳定、慢）；只测纯函数 —— 否决（无法验证 run 终止/goal 保留）。

### R-010: 文档与交付

- **Decision**: 更新 `docs/guide/modes.md` 与 `docs/design/agent-loop.md` 的 strategist 停止条件，加入 `<WAITING_FOR_EXTERNAL/>` 与一次性 cron 路由；所有改动在 worktree `autopilot-wait-signal` 完成，pinned gofmt、`make verify-ci`、显式路径 commit、push、Ready PR（base `main`，包含 spec）。
- **Rationale**: 文档当前明确写“只有 goal achieved / 模型自己结束 / 用户取消才停”，不更新会与实现冲突；worktree/PR 满足共享工作区约束。
- **Alternatives considered**: 不改文档 —— 否决（会误导用户与后续维护者）；主树直接修改 —— 否决（用户明确要求 worktree + PR）。

## Data Model

### StrategistResult（扩展，`internal/agent`）

| 字段 | 类型 | 含义 |
|---|---|---|
| Guidance | string | 普通 guidance 或等待原因（等待时为首行清洗后的原因） |
| Complete | bool | `<GOAL_ACHIEVED/>` |
| Waiting | bool | `<WAITING_FOR_EXTERNAL/>`；Complete 优先 |

### Cron 延迟 one-shot（`internal/cron.Job`，复用）

| 字段 | 值 |
|---|---|
| CronExpr | 空（延迟任务无表达式） |
| Recurring | false |
| NextFire | now + delay |
| Persist | true（`CreateOneShotAt` durable） |
| Prompt / QueueIfBusy | 来自工具参数 |

### 工具参数契约（`cron_create`）

- `cron`：与 `after`/`after_seconds` 二选一；原有表达式路径。
- `after`：Go duration 字符串；仅一次性。
- `after_seconds`：整数秒；与 `after` 二选一。
- `prompt` / `description` / `queue_if_busy`：沿用。
- `recurring` / `one_shot` / `far` / `tomorrow`：仅 cron 表达式路径使用；与延迟参数冲突时报错/忽略（见 Contracts）。

### Sleep Hint（纯函数）

- `sleepCronHint(d time.Duration) string`：`d >= 60s` 返回固定建议文本；否则空。结果文本在成功 sleep 后追加。

### Autopilot Goal（不变）

- 等待路径不调用 `ClearAutopilotGoal`；goal 在同一进程内跨 run 保留。

## Contracts & Interfaces

### 等待信号

- 标记：`<WAITING_FOR_EXTERNAL/>`，大小写不敏感；`<GOAL_ACHIEVED/>` 优先。
- system 消息：`[Strategist: waiting for external state - <reason>]`；reason 单行、Trim、≤240 rune；空 reason 使用通用文案。
- 终止：`chatTurnFatal, nil`；不清理 goal；不注入 user guidance。
- 调试日志：`debug.Log("agent", "strategist declared external wait: ...")`。

### `cron_create`

- 签名/工具名不变；新增参数 `after`、`after_seconds`；`cron` 从 `required` 移除。
- 校验：
  - `after` 与 `after_seconds` 互斥；
  - 延迟与 `cron` 互斥；
  - 延迟与 `recurring=true`、`one_shot=false` 冲突；
  - 延迟 >0 且 ≤90 天；
  - 解析失败返回可复制示例。
- 创建：`Scheduler.CreateOneShotAt(now+delay, prompt, queueIfBusy)`；结果 `jsonContentWithNote(job, note)`，note 含 durable/one-shot/next fire。
- 不传延迟：现有 `Create`/`CreateAcknowledgedFar` 路径不变。

### `sleep`

- 描述/参数：sleep ≤60s 短轮询；外部等待 >60s 用 `cron_create one_shot=true after="3m"`；同一事件不连续 sleep；180s 硬上限。
- 结果：`d >= 60s` 追加固定 hint；`d < 60s` 不追加。
- 超限错误：提到 `cron_create(one_shot=true, after="3m", ...)`。

### 结果展示

- `describeCronCreateResult` 支持 `CronExpr=="" && NextFire!=""` 的延迟 one-shot 摘要；不改变现有 cron 表达式摘要。

### 交付

- Worktree：`/Volumes/new/ggai/ggcode/.ggcode/worktrees/autopilot-wait-signal`
- Branch：`feat/autopilot-wait-signal`，base `origin/main`
- PR：Ready、base `main`、包含 `spec/autopilot-wait-signal/`
- 主树：不得出现本特性代码改动

### 测试契约

- `go test -tags goolm ./internal/agent/... ./internal/tool/... ./internal/cron/...`
- 新增测试覆盖 spec FR-015；`make verify-ci` 通过；pinned gofmt 干净。
