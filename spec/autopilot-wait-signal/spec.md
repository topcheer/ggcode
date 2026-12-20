# Feature Specification: Autopilot 长等待路由（等待信号 + 一次性 cron）

**Created**: 2026-12-20
**Status**: Draft
**Input**: User description: "策略师在等待外部状态时会循环满 100 次；需要 `<WAITING_FOR_EXTERNAL/>` 信号。另外长时间等待时 LLM 没有意识到可以用一次性 cron，需要在 sleep 工具里加建议，并支持简单的延迟参数。"

## Overview

Autopilot 目前只有“继续”和 `<GOAL_ACHIEVED/>` 两种策略师语义。对于依赖外部状态的目标（PR 审核、CI、测试完成、人工操作、cron 计划），策略师既不能宣布目标达成，也没有“暂停等待”的表达，只能反复返回 continue，导致一次 run 最多触发 100 次策略师调用，并把完整 goal 文本反复注入上下文。

同时，用户在长时间等待时倾向于反复调用 `sleep`（如 31s、1m24s、2m58s），而不是按设计意图创建一个一次性 cron 在未来触发继续检查。`sleep` 描述虽然提到“超过 5 分钟用 cron”，但阈值太高，且 `cron_create` 只接受 cron 表达式，没有简单的“延迟 N 分钟”参数，模型使用门槛高。

本特性同时交付两个互补机制：

1. **策略师外部等待信号**：策略师可输出 `<WAITING_FOR_EXTERNAL/>` + 原因，agent 干净地结束当前 run，保留 autopilot goal，只显示一条简短 system 消息，等待下一次 cron/用户触发；不再空转到 100 次。
2. **长等待路由**：`cron_create` 新增一次性延迟参数（`after`/`after_seconds`），`sleep` 工具在描述与结果中引导：sleep 只用于 ≤60s 的短轮询；外部等待 >60s 应创建一次性 cron 并结束当前回合，不要对同一事件连续 sleep。

## User Scenarios & Testing *(mandatory)*

### User Story 1 - 策略师在外部等待时干净停止 (Priority: P1)

当 autopilot 目标依赖外部状态（PR 审核、CI、人工审批、cron）且当前没有可执行的下一步时，策略师输出 `<WAITING_FOR_EXTERNAL/>` 和一句原因；agent 结束当前 run，保留 goal，只显示一条简短的“等待外部状态”消息。

**Why this priority**: 这是用户直接看到的空转问题；一次 run 从最多 100 次策略师调用降为 1 次，且不再重复完整 goal 文本。

**Independent Test**: 构造一个监控类 goal 和返回等待标记的 mock 策略师，运行 `RunStream`，确认策略师只被调用 1 次、run 干净结束、goal 仍存在、只出现一条简短 system 消息。

**Acceptance Scenarios**:

1. **Given** cruise 模式下存在 autopilot goal，**When** 模型给出无工具调用的“等待”回复且策略师返回 `<WAITING_FOR_EXTERNAL/> Waiting for PR review.`，**Then** run 在该轮后结束，策略师调用次数为 1，不再注入 continue guidance。
2. **Given** 等待信号触发，**Then** autopilot goal 仍然保留（`hasAutopilotGoal() == true`），下一次 cron/用户触发的 run 可继续使用同一个 goal。
3. **Given** 等待信号触发，**Then** 只出现一条 `[Strategist: waiting for external state - <reason>]` system 消息，不出现 “goal achieved” / “autopilot complete” 文案。
4. **Given** 策略师返回 `<GOAL_ACHIEVED/>` 与等待标记同时出现，**Then** 完成优先：清除 goal 并走原有完成分支。

---

### User Story 2 - 一次性 cron 支持简单延迟 (Priority: P1)

LLM 可以用 `cron_create` 的 `after`（如 `"3m"`、`"90s"`）或 `after_seconds`（如 `180`）创建一个一次性延迟任务，而不必编写 cron 表达式；任务在未来触发一次，触发后自删除。

**Why this priority**: 这是把“长时间等待”从占用会话的 sleep 转为后台继续检查的关键能力，直接降低模型的使用门槛。

**Independent Test**: 调用 `cron_create` 传入 `one_shot=true, after="3m", prompt=...`，确认创建一个非周期任务、NextFire 约为 3 分钟后、结果可读且包含触发时间。

**Acceptance Scenarios**:

1. **Given** `cron_create` 收到 `after="3m"` 与 `prompt`，**When** 创建成功，**Then** 生成一次性任务，NextFire ≈ now+3m，结果回显 next fire 与 one-shot/durable 语义。
2. **Given** `after_seconds=90`，**Then** 与 `after="90s"` 等价。
3. **Given** 同时传入 `cron` 与 `after`，**Then** 返回明确错误（二选一），不创建任务。
4. **Given** `after` 非法（非时长、≤0、超过 90 天）或与 `recurring=true` 冲突，**Then** 返回明确错误。
5. **Given** 不传 `after`，**Then** 原有 `cron_create`（cron 表达式）行为完全不变。

---

### User Story 3 - sleep 工具引导长等待改用一次性 cron (Priority: P1)

模型在需要等待外部事件时，从 `sleep` 的描述和结果中得到明确指引：sleep 只用于 ≤60s 的短轮询；外部等待预计 >60s 时，应使用 `cron_create one_shot=true after="3m" prompt="..."` 并结束当前回合，而不是连续 sleep。

**Why this priority**: 仅新增 cron 参数不足以改变模型行为；必须在模型最常调用的 `sleep` 工具上给出及时、可执行的建议。

**Independent Test**: 检查 sleep 工具描述与 ≥60s 的 sleep 结果，确认包含 `cron_create` + `after` 的可复制示例；<60s 的结果不追加提示。

**Acceptance Scenarios**:

1. **Given** 模型读取 `sleep` 工具描述，**Then** 描述明确写出：sleep 仅用于 ≤60s 短轮询；外部等待（CI/审核/测试/审批）>60s 用一次性 cron；同一事件不要连续 sleep。
2. **Given** 一次 sleep 时长 ≥60s，**When** 工具返回，**Then** 结果追加一条简短提示，包含 `cron_create(one_shot=true, after="3m", prompt="...")` 示例。
3. **Given** 一次 sleep 时长 <60s，**Then** 结果不追加该提示（保持短轮询语义）。
4. **Given** sleep 超过 180s 上限，**Then** 仍返回原有错误，并提示改用 `cron_create` 的 `after` 参数。

---

### User Story 4 - 无行为回归 (Priority: P2)

等待信号与 cron 延迟参数不改变既有 autopilot/策略师/cron 行为：`<GOAL_ACHIEVED/>` 仍完成并清除 goal；普通 guidance 仍注入并继续；现有 no-progress 测试仍通过；`cron_create` 的 cron 表达式路径、one-shot 语义、sleep 硬上限均保持。

**Why this priority**: 这些是已经过测试与线上验证的行为，回归会破坏 autopilot 的核心契约。

**Independent Test**: 运行现有 `internal/agent` autopilot 测试、`internal/tool` cron/sleep 测试与新增测试，确认全绿。

**Acceptance Scenarios**:

1. **Given** 策略师返回普通 guidance，**Then** 仍注入 `[Autopilot goal: ...] + guidance` 并继续（行为不变）。
2. **Given** 策略师返回 `<GOAL_ACHIEVED/>`，**Then** 仍清除 goal、发出完成消息并停止。
3. **Given** `cron_create` 使用 cron 表达式，**Then** 行为与改动前一致（含 one-shot/far/tomorrow 校验）。
4. **Given** `sleep` 0s/<60s/180s/超限，**Then** 原有边界行为不变。

---

### User Story 5 - 安全交付流程（工程约束） (Priority: P2)

变更在独立 worktree 中完成，通过分支推送并创建包含 spec 的 Ready PR；共享主树不产生代码改动。

**Why this priority**: 当前工作区被多个 agent 共享，直接在主树修改会增加冲突风险。

**Independent Test**: 检查 worktree/分支/PR，以及主树 `git status` 是否干净。

**Acceptance Scenarios**:

1. **Then** 在 `.ggcode/worktrees/autopilot-wait-signal` 创建 worktree，分支 `feat/autopilot-wait-signal`，基于 `origin/main`。
2. **Then** 主树没有本特性代码改动。
3. **Then** 创建 Ready PR（base `main`），包含代码与 `spec/autopilot-wait-signal/`。

### Edge Cases

- 等待标记与完成标记同时出现：完成优先。
- 等待标记嵌在长文本中/大小写不同：不区分大小写检测，并剥离标记。
- 等待标记出现在句子中间（引用/否定，如 "Do not emit <WAITING_FOR_EXTERNAL/> yet"）：不算信号，整段按普通 guidance 注入；标记只有在某一行行首（允许前导空白）才算。
- 等待原因为空/多行/超长：取首行、去空白、截断（约 240 rune）；为空时使用通用原因。
- 策略师只在无工具调用的回合被调用；等待信号不会跳过仍有工具工作的回合。
- `after` 与 `cron` 同时提供：报错；`after` 与 `recurring=true`：报错；`after` ≤0 或 >90 天：报错；`after_seconds` 非整数由 JSON 解码报错。
- 调度器不可用：沿用现有 `cron_create: scheduler not available` 错误。
- 进程在延迟任务触发前重启：沿用 `CreateOneShotAt` 的 durable 语义（pending 会重新接管；过期未触发可能被丢弃，属既有调度器行为）。
- 等待信号触发时存在 queued 用户消息：当前 run 干净结束，下一条消息开启新 run，goal 保留。
- 等待信号不得被渲染为 Cancelled/Error；TUI 状态应为正常结束。
- 同一事件连续短 sleep（<60s）：工具结果不提示；由描述中的“不要连续 sleep”约束模型。

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: 策略师响应必须支持 `<WAITING_FOR_EXTERNAL/>` 标记，大小写不敏感，且必须在某一行行首（允许前导空白）才算；句子中的引用/否定不算信号。`<GOAL_ACHIEVED/>` 优先级更高。
- **FR-002**: 等待标记触发时，agent 必须干净结束当前 run（无 error/cancel 语义），不得进入普通 guidance 注入分支。
- **FR-003**: 等待标记触发时，autopilot goal 必须保留，不得调用 `ClearAutopilotGoal`。
- **FR-004**: 等待标记触发时，发出一条简短 system 消息，格式为 `[Strategist: waiting for external state - <reason>]`；reason 为首行、去空白、截断后的文本；为空时使用通用原因。随后再发一条恢复提示（goal 保留，下一条消息或定时 cron 触发时恢复），避免把等待误认为会话已结束。
- **FR-005**: 等待标记触发时，不得把完整 goal 或 strategy guidance 作为 user 消息注入上下文（避免长文本重复）。
- **FR-006**: 策略师系统提示必须说明等待标记的用途、格式、适用场景（PR 审核/CI/cron/人工审批/外部服务）、禁止滥用（仍有可执行工作时不得等待），以及与完成标记的优先级。
- **FR-007**: `cron_create` 必须支持 `after`（Go duration 字符串，如 `"90s"`、`"3m"`、`"1h"`）与 `after_seconds`（整数）两种延迟写法；两者等价，且只能与 `one_shot`/一次性任务一起使用。
- **FR-008**: `after`/`after_seconds` 与 `cron` 互斥；与 `recurring=true` 冲突时报错；延迟必须 >0 且 ≤90 天；错误信息必须说明正确用法。
- **FR-009**: 延迟任务必须通过一次性调度创建（`CreateOneShotAt` 语义），触发一次后自删除，并在结果中回显 next fire、相对时间与 durable/one-shot 语义。
- **FR-010**: `cron_create` 不传延迟参数时，原有 cron 表达式行为、one-shot/far/tomorrow 校验与结果格式保持不变。
- **FR-011**: 延迟任务的结果展示必须可读：即使没有 `cron_expr`，也应显示“Scheduled one-shot at <next fire>”之类的摘要，而不是原始 JSON。
- **FR-012**: `sleep` 工具描述与参数描述必须写明：sleep 仅用于 ≤60s 短轮询；外部等待 >60s 使用一次性 cron（`cron_create one_shot=true after="3m"`）；同一事件不要连续 sleep；180s 硬上限不变。
- **FR-013**: `sleep` 执行结果在时长 ≥60s 时必须追加一条简短、可复制的 cron 建议；<60s 时不追加；超限错误信息必须提到 `after` 参数。
- **FR-014**: 不得新增 CLI flag 或配置项；等待信号与长等待路由为默认行为。
- **FR-015**: 测试必须覆盖：等待信号（单次策略师调用、goal 保留、消息文本、无 guidance 注入、大小写、完成优先、下一次 run 恢复）；`cron_create` 延迟（创建/校验/冲突/结果展示）；`sleep` 描述与结果提示（纯函数测试，避免真实等待 60s）；既有 autopilot/cron/sleep 回归。
- **FR-016**: 交付必须使用独立 worktree（`.ggcode/worktrees/autopilot-wait-signal`）与分支（`feat/autopilot-wait-signal`，基于 `origin/main`），创建包含 spec 的 Ready PR（base `main`）；禁止在主树提交代码改动。

### Key Entities *(include if feature involves data)*

- **StrategistResult**：策略师返回结果；新增 `Waiting` 状态与等待原因。
- **等待标记（Wait Marker）**：`<WAITING_FOR_EXTERNAL/>`，表示当前无可行下一步、等待外部状态变化。
- **Autopilot Goal**：跨 run 保留的目标文本；等待后不清除。
- **One-shot Cron Delay**：`after`/`after_seconds` 表达的一次性延迟任务；有 next fire，触发一次后删除。
- **Sleep Hint**：sleep 工具在描述/结果中给出的长等待路由建议。

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: 监控类 goal + 等待型策略师场景下，策略师调用次数从最多 100 次降为 **1 次**，run 干净结束。
- **SC-002**: 等待后 `hasAutopilotGoal()` 仍为 true；下一次 run 可继续使用同一 goal。
- **SC-003**: 等待路径只产生 **1 条** system 消息，包含 “waiting for external state” 与原因；不包含 “goal achieved”/“autopilot complete”；上下文不新增完整 goal/guidance user 消息。
- **SC-004**: `cron_create(one_shot=true, after="3m", ...)` 创建的 NextFire 与预期误差 <5s；结果摘要可读；触发后任务自删除。
- **SC-005**: sleep ≥60s 的结果 100% 包含 `cron_create` + `after` 建议；<60s 的结果 0 条该建议；描述包含 60s 规则。
- **SC-006**: 现有 `internal/agent`、`internal/tool`、`internal/cron` 相关测试全部通过；新增测试覆盖上述场景；`go build`/`go vet`/`make verify-ci` 通过。
- **SC-007**: 存在来自独立 worktree/分支、包含 spec 的 Ready PR，主树干净。

## Assumptions

- “外部状态”指 PR 审核/CI、人工审批/操作、cron 计划、外部服务状态等 agent 无法自行推进的事件。
- 等待信号只在策略师被调用的“无工具调用”回合生效；仍有工具工作的回合继续正常执行。
- 一次性延迟任务使用调度器 `CreateOneShotAt` 的 durable 语义；跨重启的 pending 任务会重新接管，过期未触发的行为沿用既有调度器实现。
- sleep 仍保留 180s 硬上限；60s 是“建议改用 cron”的软阈值，不是新的硬限制。
- autopilot goal 的跨 run 保留发生在同一进程内；进程重启后的 goal 持久化不在本特性范围。
- 不新增 CLI flag/配置；等待信号与 cron 建议默认启用。

## Open Questions

- 无阻塞性问题：标记、goal 处理、输出形式、cron 延迟参数、sleep 引导位置与阈值均已在需求澄清阶段确认。
