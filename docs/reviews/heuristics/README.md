# 自动"聪明逻辑"审计：哪些会在正常工作时烧 token / 杀任务（2026-12-22）

起因：#5013 的 same-file reread breaker 只按路径计数，一次按 offset 翻页读大文件的评审子代理在第 4 页被终止，之前花的 token 全部作废。用户要求全量复盘还有没有同类逻辑。三份分片报告（只读审计，file:line 两侧证据）：

- `H1-subagent-swarm.md` — 子代理 / teammate / swarm 运行管线（48 条）
- `H2-agent-loop.md` — 主循环、重试、压缩、调优（30 条）
- `H3-tools-hidden-spend.md` — 工具输出截断（15 条）+ 用户回合之外的隐藏 LLM 调用（10 条）

本文是汇总与处置建议；细节看分片表。

## 一、真正烧 token 的（按量级）

| # | 机制 | 位置 | 为什么烧 | 处置 |
|---|---|---|---|---|
| 1 | **idle-wake 隐藏回合**：子代理完成 / leader inbox 推送 / teammate done-summary 到达时，若主代理空闲就 `startTurnAs(digest)` 起一个新回合 | `internal/tui2/subagent_notify.go:102-138`, `leader_inbox_notify.go:98-137`, `idle_runner.go:253-265` | 每次都是**主模型 + 完整上下文**的回合；摘要只有 400/800 字，通常还要再一轮 `wait_agent`/`teammate_results` 才拿到结果。N 个子代理陆续结束 = N 次唤醒 + N 次收割；无配置项、无防抖 | 改成可配置（默认只在 autopilot 开）；done-summary 只进 UI 与运行中注入，不唤醒；唤醒时携带完整结果 |
| 2 | **自适应 reasoning effort 切换**（默认开） | `internal/agent/adaptive_effort.go:224-311`，构造 `agent.go:501` | 代码自己的注释：provider 按 effort 值分别缓存，**每切一次整段前缀冷读**（300K 上下文 = 300K 未缓存输入 token）；编辑失败后的升级不限次数；只在 debug 日志可见 | **已删除**（用户决定 2026-12-22）：默认 `reasoning_effort=high`，只保留 `/effort` 手动切换；provider 对拒绝该参数的模型重试一次并记住 |
| 3 | **context-window 探测器** | `internal/provider/context_probe.go:21-32,423-444` | 未知 (vendor, baseURL, model) 时后台一次发 1M / 512K / … token 的 padding 请求，预算上限 1.5M；预算算术 bug：1M 被拒后 512K 也放不下 → 钱花了、窗口没探到；用户不知情 | 探测前发系统事件说明上限；从最小档开始；修预算算术 |
| 4 | **429 / 配额重试锯齿**：外层默认无限次（`attempt 57/0` 实测），每次吃掉一个 `max_iterations` 槽并重发整段 prompt；provider 层 timeout 类错误默认 `1<<30` 次原地重试 | `internal/agent/chat_turn_error.go:73-98`, `agent.go:57-96`, `provider/retry.go:271-299` | 5 小时配额耗尽被重试 57 轮 × 每轮最多 20 次，持续 80+ 分钟（429 不计费，但耗尽迭代预算、占住会话） | **按设计保留**（用户决定 2026-12-22）：无限重试保证套餐余量耗尽后 run 留在原地供人手工驱动，不改。只可单独讨论副作用（重试消耗 `max_iterations` 槽） |
| 5 | **级联升级提示**：失败子代理若用了别的模型，就提示父代理"用自己的模型再跑一次" | `internal/tool/subagent_cascade.go:48-60` | breaker / 超时 / 预算 / 取消导致的失败不是能力问题，提示会让父代理把整个任务重跑一遍（2× token），第二次撞同一堵墙 | **已修**：stopped 类失败不再给提示 |
| 6 | **stale in_progress 看门狗**：任务行 >30 分钟没更新就回收重派，即使 owner 正在工作 | `internal/swarm/manager.go:442-509` | 任何超过 30 分钟的 teammate 任务都会被跑两遍，第一份交付因 CAS 失败被丢 | **已修**：owner 的运行事件作为心跳，在工作的 teammate 不再被回收；idle/关闭中/未知 owner 照旧回收 |
| 7 | **超时任务走瞬时重试**：`teammate_timeout` 到期被当成瞬时错误，回到 pending 重跑 3 次 | `internal/swarm/idle_runner.go:394-460` | 同一任务 3× token，撞同一堵墙 | **已修**：超时直接 park（`permanent_error=timeout`）给 leader 决定 |
| 8 | **DoD read-back 握手**：任务带验收标准时强制"第一句先复述标准" | `internal/tool/delegation_readback.go:21-38`, `spawn_agent.go:272` | 每次 spawn 多一轮纯文本回合（token + 延迟）；`use_namedagent` 不走这条，不一致 | 改为 spawn 参数可选；或把要求放进系统提示而不强制"首轮复述" |

## 二、静默改变行为 / 杀掉正常工作的

| 机制 | 位置 | 问题 | 处置 |
|---|---|---|---|
| harness 自动调优 + "stale heuristic" 检测 | `internal/agent/harness_tuning.go:212-266`, `guidance_stale.go:28-132` | 每次运行结束按"引导提示文本是否含 error/fail"的统计，把某条引导提示**全局**（所有工作区）压制并写进 `~/.ggcode/harness-overrides.json`；信号是提示文本，不是运行结果；用户不知情 | 删除或默认关；若保留：按项目、切换时发系统事件、用真实运行结果 |
| 用户情绪升级 | `internal/agent/user_sentiment.go:189,314-376` | 关键词分类器：3 条"负面"消息后注入一条**合成的 user 消息**让模型"不要再改，等用户确认"；"测试失败了，继续做剩下的"也会计数；与 #5013 同类的软杀 | 不合成 user 消息；最多到 level 1 并以系统行可见 |
| 子代理不活动看门狗 | `internal/subagent/manager.go:468-513` | 5 分钟硬编码：模型 5 分钟没有事件且没有工具在跑就取消（隐藏思考、首 token 慢、非流式代理都会中），错误信息与用户取消无法区分 | 加 `subagents.inactivity_timeout`；LLM 请求在途时不计；返回明确的超时错误 |
| pending "never started" 看门狗 | `manager.go:500-537` | 排队等槽位超过 5 分钟的 spawn 被标失败，但 goroutine 还在等 | 只在 Run 从未被调用时才判失败 |
| 工具去重 60s | `internal/agent/tool_dedup.go:22-54,105-142` | `run_command` 一律算"可变"：60s 内重复的只读轮询（`cat build.log`、`docker ps`、`git status`）被抑制并回放旧输出，模型拿到的是过期状态 | 只对 `commandMayRewriteWorkspace` 为真的命令去重；opt-out 进配置 |
| 会话打开自动恢复团队 | `cmd/ggcode/tui2_open.go:3640`, `swarm/restore.go:222-260` | 恢复会话即启动所有 teammate 循环，poller 领取 pending 任务 → 无人值守的模型回合；快速关闭应用 3 次还会把任务永久 park（`#38`） | 恢复为 idle，等 leader 派发/用户确认；ctx-cancel 不计入重试预算 |
| worktree 退出自动提交 | `internal/subagent/runner.go:113-127` | 取消/失败/被 breaker 杀掉的半成品也会被提交，分支看起来像"已交付" | 只在成功时提交；失败留脏树或 wip 标记 |
| 评审 VERIFIED 启发式 / 验收模糊匹配 | `internal/tool/team_review.go:58-100`, `delegation_readback.go:107-140` | 尾部 400 字含 pass/ok 就标 VERIFIED；词重叠 <0.6 标 MISSING → leader 要求返工（多一轮）或未审即批 | 标注为文本检查，不进入自动批准；MISSING 每个代理只发一次 |
| PTL 分类器过宽 | `internal/provider/retry.go:77-131` | "maximum is"/"token limit" 等词命中非溢出的 400 也会触发压缩 → 白白丢上下文 | 仅当 400 且 tokens ≥ 0.8×窗口 才当 PTL |
| retract 分类器 | `internal/agent/interrupt_typing.go:53-70` | 整句匹配才算（保守），但杀运行时不告诉用户命中了哪个短语 | 发系统事件说明 |

## 三、工具输出截断导致的重读

- 静默截断、无补救提示：`search_files` 50 条（无 offset）、`web_fetch` 20000 字、`session_recall` 10 / `memory_recall` 8（不说还有多少）、`browser extract` 50000 字。→ 加"还有 N 条 / 用 offset / 改用 browser"提示。
- `code_execution` 30s / 25s 预算会杀掉正常的构建测试，模型得改走 `start_command`+`wait_command` 再来 2-3 轮。→ 放宽或自动转后台。
- `run_command` 的 `[Result Summary]` 在输出没超限时也前置一份摘要（重复 token）。→ 仅超限时输出。

## 四、查过、不是问题

- 运行后反思流水线（experience / skill 建议 / 片段蒸馏 / 偏好捕获 / 自动记忆）、会话自动标题、metrics digest：**0 次 LLM 调用**，全是本地规则。
- stream stall 30s 只发一条系统提示，不重试不起回合。
- fallback 链只在未输出前切换、有提示，是 429 的正确解法。
- `max_iterations`/token/费用/时长上限默认全关（不会误杀）；问题只是重试会消耗迭代槽（见一.4）。

## 五、处置状态

- 已修（PR #6173）：reread breaker 按"同一批行"计数。
- 已修（本 PR）：级联升级提示对 stopped 类失败静默；stale in_progress 看门狗认心跳；超时任务不再重试。
- 已修（PR #6174，已合）：级联升级提示对 stopped 类失败静默；stale in_progress 看门狗认心跳；超时任务不再重试。
- 已修（PR #6176）：idle-wake 与运行中注入都携带子代理**完整结果**（不截断、无配置项，默认注入）；子代理 inactivity 看门狗不再误判在途 LLM 请求与排队的 spawn（无新配置项）。
- 已删（本 PR）：自适应 reasoning effort 切换；默认 `reasoning_effort=high`，仅 `/effort` 手动切换。
- 按设计保留（用户决定 2026-12-22）：429 / 配额无限重试（一.4）。
- 待删（下一 PR，用户决定 2026-12-22）：harness 自动调优与 stale-heuristic 检测、情绪升级、tool-call dedup；context-window probe 逻辑删除（TUI2 未接线）。
