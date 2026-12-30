# 旧 TUI（`internal/tui`）退役差距审计（2026-12-21）

> **状态（2026-12-23）：退役完成。** Phase 0（B1 #6192、B2 #6190、B3 #6193、B4 随 #6205）与 Phase 1 的全部删前必补 PR（#6181、#6183-#6188、#6191、#6194、#6196、#6197、#6199）已落地，Phase 3 D1 #6202 移除入口、D2 #6205 删除 `internal/tui`（同一个发版 v1.3.311）。删前必补的最后一条 `S6#23`（A2A introspector 8 面）已随 #6212 落地，Phase 1 的评审遗留由 #6209 / #6211 / #6214 收口；有意放弃的项逐条列在 v1.3.311。**Phase 2（P2/P3 按域排期）已开始**：U11 终端集成第一批（`statusline.command`、OSC 7501、`watch:` 触发器）→ #6215，U2 统一待处理收件箱 → #6218，U9 IM 远程面第一批（输出模式、mute/disable-all、配对拒绝回执）→ #6217，U6 的 LAN 回执 / 对端健康 → #6219，U5 连接与密钥页 PR-A（`/connect`：vendor/endpoint、脱敏密钥轮换、limits、模型发现）→ #6222，U5 PR-B（MCP OAuth：device-code 横幅、reset auth / uninstall）→ #6224，U10 多表面一致（排队提示词镜像到 WebUI、子代理/队友活动投影到手机、手机加入时有界历史回放 + 终端 transcript 种子、系统行推到手机且分享链接脱敏）→ 本 PR，D5 Intentions 接线 + `cfg.idle` 拆除（`S6#38` `S6#39`）→ #6239，D5 后续（意图 "[intention] firing" 系统行与 "Intention <id> failed" 收件箱标签、停机前先停引擎、`Started()` 与轮询循环钉、Emit 理由与 `$HOME` 级 store 文档改正、配置 removed-key 提示去重）→ #6244，D7 Windows 测试卫生 + tui2 评审幸存者（hook 测试走 helper 进程、install/sessionidx 测试二进制 Windows 可编译、session-index 启停交接去掉 -race、teammate_idle 摘要非空、`/connect` 拒绝句 / MCP 保存 / 更新审查文案与向导语言列表）→ #6248，D8 agentruntime 加固与评审遗留（session-index 交接等待加上界、teammate_idle "failed" 分支补钉、向导别名表、hooks 占位符按 shell 加引号——Windows PowerShell 下带撇号的 `$FILE_PATH` 不再解析失败、TestIssue3294 先回收 job）→ #6251，D9 PrivateClaw 坏 IV 拒绝与中继读循环 panic 兜底、四 provider 的 reasoning effort 竞态、teammate 完成帧去重复位、`TapeProvider.Close` 与确定性 WriteInput 测试、D8 评审廉价钉子 → #6260；见 TRIAGE §4/§6。下文与各分片是审计当时的原判，保留为记录；处置以 [TRIAGE.md](TRIAGE.md) 为准。
目标：在删除 Bubble Tea 旧 TUI（`internal/tui`，214 个文件 / 9.4 万行，仍可通过 `--tui=bubbletea` 进入）之前，逐条核对它承载的**用户可见行为 / 业务逻辑**在新 TUI（`internal/tui2`，opentui，默认前端）中是否已有实现，或是否存在同等/更优的替代；给出可直接执行的退役顺序。

> 结论先行：**现在还不能拆。** 506 条行为中有 16 条阻塞（3 条是"删了就编译不过 / 路径断裂"，13 条是用户可见功能无替代）、约 70 条去重后的应修复项。其中有一条是整个项目的硬伤（自定义斜杠命令在 tui2 里直接 `Unknown command`）、两条是安全问题（IM 远程 `/mode bypass` 无门禁；会话的权限模式不随恢复还原）。
>
> **2026-12-22 二次分诊**：开放项逐条处置见 [TRIAGE.md](TRIAGE.md)——197 条里真正的需求 118 条（删前必补 P0+P1 45 条），噪音 48 条，随 Knight / context 探测拆除 6 条，待拍板 6 条；本文件 §7 的退役顺序以 TRIAGE.md §4 为准，Knight 相关条目（S2#33、S3#49-51、S6#48）整体作废。

## 1. 范围与方法

- 旧 TUI 全量非测试文件按领域切成 6 片，每片由一个只读审计 agent 逐文件读完，列出每条行为（含参数、子命令、键位、语义），再到 `internal/tui2/*.go` 与 `cmd/ggcode/tui2_*.go` 中读实现核对；**不采信** `internal/tui2/PARITY_AUDIT.md` / `UX_MATRIX.md` 的"done"结论（见第 6 节：多条被证伪）。
- 每条行为两侧都带 `file:line` 证据；分不清的标 `unverified`。严重度：**blocker** = 有文档/有用户依赖且无替代；**should-fix** = 语义丢失或安全/正确性回退，迁移用户会踩到；**nice-to-have** = 低频/外观；**drop** = 不值得迁（死代码、彩蛋、被更优实现取代）。
- 报告中的行号基于 `main@8050b82b0`（审计开始时）；#6169（IM 二维码 provider 化）已合入 `origin/main`，S4 中的 QQ share-link / Signal device-link 两行已由此解决，文中已标注。

| 分片 | 文件 | 行数 | done | partial | missing | superseded | obsolete | blocker | should-fix |
|---|---|---|---|---|---|---|---|---|---|
| S1 核心循环 / 输入 / 渲染 | [S1-core-loop.md](S1-core-loop.md) | 101 | 45 | 18 | 21 | 13 | 4 | 1 | 18 |
| S2 会话 / 历史 / 斜杠命令语义 | [S2-sessions-commands.md](S2-sessions-commands.md) | 127 | 58 | 31 | 18 | 11 | 8 | 1 | 19 |
| S3 审批 / ask_user / Knight / hooks / 子代理 / cron | [S3-approvals-collab.md](S3-approvals-collab.md) | 58 | 26 | 10 | 8 | 10 | 4 | 2 | 7 |
| S4 IM 全平台 / LAN chat / 隧道 / WebUI / tmux | [S4-im-tunnel.md](S4-im-tunnel.md) | 57 | 26 | 16 | 13 | 1 | 1 | 3 | 14 |
| S5 工作台面板 / onboarding / i18n | [S5-panels-onboarding-i18n.md](S5-panels-onboarding-i18n.md) | 69 | 19 | 19 | 18 | 7 | 6 | 6 | 21 |
| S6 `cmd/ggcode` 启动与运行时接线 | [S6-startup-wiring.md](S6-startup-wiring.md) | 94 | 51 | 10 | 18 | 9 | 6 | 3 | 18 |

计数按分片各自统计，跨片重复项（如通知、cron 重绑、`/clear`、`/regen`、compact hooks、自定义命令）在下文已合并。

## 2. 删除前必须先解决的"编译 / 路径级"阻塞

这些不是功能差距，而是**删掉 `internal/tui` 后构建即失败或某条启动路径直接消失**：

| # | 问题 | 证据 | 处理 |
|---|---|---|---|
| B1 | tui2 自己 import 了旧包：`cmd/ggcode/tui2_open.go:47` `legacytui "github.com/topcheer/ggcode/internal/tui"`，只为 `SetupReflection`（`:1866-1868`：cron 结果上报、自动记忆、经验采集、技能建议） | S6#40 | 把 `internal/tui/reflection.go` 迁到 `internal/agentruntime`（它只依赖 agent/cron/tool）。✅ 已解耦：流水线迁到 `internal/agentruntime`（SetupReflection），tui2_open.go 不再 import 旧包 |
| B2 | `--plain` / `TERM=dumb` 线性前端（`cmd/ggcode/plain.go:24,189-190`、`plain_i18n.go:8-12,152-170`）用旧包的 `Language` 枚举、`NormalizeLanguage` 与按 `tui.Language` 键控的文案表；`root.go:166-174` 用 `tui.ConfirmHomeDirPlain` | S6#86 | 把语言枚举 + plain 文案表搬到中立包（如 `internal/uilang`），plain 前端保留。✅ 已解耦：`internal/uilang`（#6190） |
| B3 | `--tui=bubbletea` / `--plain` / dumb 终端的首次运行向导只有 `tui.RunOnboard`（`onboard.go:99,192,308-309`）；dumb 终端的 `--resume-picker` 走 Bubble Tea 选择器（`resume_picker.go`） | S6#87 | 非 TTY 路径改走 `tui2.RunOnboardingWizard` 或一个纯文本向导；dumb 的 picker 用已有的 plain 列表。✅ plain/dumb 已解耦（纯文本向导与编号 picker）；bubbletea 回退前端在删除前仍用 `tui.RunOnboard` |
| B4 | `internal/citestselect/select.go:83` 的 `legacyTUIBase` 常量指向旧包（CI 测试选择） | 本次核查 | 删除时同步更新 |

## 3. 用户可见的功能级阻塞（无替代，必须补）

| # | 行为 | 旧实现 | tui2 现状 | 来源 |
|---|---|---|---|---|
| F1 | **自定义斜杠命令** `.ggcode/commands/*.md`（`$ARGS/$DIR` 模板、UserInvocable 门、用量记录、2s 热重载、补全） | `commands.go:598-631`、`completion.go:265-273`、`repl.go:1501-1521` | `slash.go:258-264` 直接 `Unknown command /xxx` 并吞掉输入；`UserSlashCommands()` 在 tui2 侧零调用（只喂了系统提示词，模型看得见、用户敲不得） | S1#86, S2#76 |
| F2 | **纯图片提交**（空 composer + Enter 发送已粘贴的图片） | `update_keys.go:602-605` 允许 `text=="" && pendingImages>0` | `shell.go:1962-1965` 先 `return`，再不看 `pendingImages` | S1#34 |
| F3 | **Provider / API key / base URL / 自定义模型** 的 TUI 内编辑；新增 vendor（5 步）与新增 endpoint（4 步）向导 | `config_mutation.go`、`provider_panel.go`、`model_panel.go` | 只有首次运行向导和 `/model` 选择器（列配置里已有模型）；`/config set apikey`、`add-endpoint`、`remove-endpoint` 无 TUI 路径，只能回 shell 跑 `ggcode onboard` | S5#10/37/38/39, S2#24 |
| F4 | **MCP OAuth**（PendingOAuth 自动起、DCR、device-code 横幅、浏览器回调、健康轮询） | `update_mcp.go:27-110` | ✅ #6224：`/mcp` 面板 device-code 横幅、`l` 登录（DCR / device-code / 浏览器授权码）、`c` / `o`、`a` reset auth、`x` uninstall（确认；连带凭据）；与旧 TUI 的差别：不自动起登录（按 `l`） | S5#23/20/21 |
| F5 | **"始终允许"语义**：旧 `a` = 按命令前缀生成规则（`npm test*`）持久化到 `rules.json` | `commands_slash.go:281-328, 838-850`、`permission.SaveRules` | `a` = 整个工具会话级放行（`backend_agent.go:431-442`）；`p` = 内存 map，UI 标 "project" 但重启即丢（`dialogs.go:484-500`）；无任何 `SaveRules` | S3#3 |
| F6 | **IM 远程命令安全门**：`im.remote_dangerous_commands` 门禁（#2185）、IM 斜杠命令走 IM 注册表并回执到频道 | `im_bridge.go`、`commands_slash_im.go` | IM 发来的 `/xxx` 直接进本地 dispatcher（`tui2_approval_bridge.go:106-137` → `shell.go:1980-1986` → `slash.go:254`）：`/mode bypass` 无门禁、`/quit` 能远程退出 TUI、频道无回执；`/listim /muteim /muteall /muteself` 缺 | S3#21, S4#28/22 |
| F7 | **LAN chat 对端 agent 的 DM 审批弹窗**（Enter 批准 / A 始终 / T 信任节点 / N 拒绝） | `lanchat_panel.go:101, 377-456` | 只接了 `SetOnAutoApprove`（`tui2_open.go:3801`）；未注册 `onApprovalReq`，待审请求在 hub 侧超时（`hub.go:2287-2290`） | S4#35 |
| F8 | **PrivateClaw `/pc` 会话管理**（list/create/QR/renew/close/bind） | `pc_panel.go:43-320` | 无任何 tui2 代码；`PARITY_AUDIT` 写的"superseded-by /im"不成立。**done（#6240）**：tui2 原生 `/pc` 面板 | S4#16 |

## 4. 应修复（去重后按域）

### 4.1 会话与命令语义（S2 为主）

- **`/clear` 只清屏**（`shell.go:2799-2816`）：旧版是开新会话并取消子代理/swarm（`commands_slash.go:29-76`）；tui2 里旧上下文仍发给模型而屏幕看起来是空的——迁移用户的"上下文串台"陷阱。`/new` 才是真正的重置。建议 `/clear`→`NewSession` 或至少提示。
- `/resume <id|前缀|标题>` 的参数被忽略（`slash.go:169-170` 只开选择器），列表 `ListForWorkspace` 封顶 50；无 "all workspaces" 切换。
- `/regen|/regenerate` 应丢弃上一条 assistant 再跑；tui2 是 `/retry` 别名，上下文里留着旧答案（`slash.go:69-70, 362-374`）。
- **会话的 PermissionMode 不随恢复/切换还原**（`tui2_open.go:2140-2179` 从不读 `ses.PermissionMode`）：`supervised` 保存的会话在 `--bypass` 进程里恢复成 bypass。安全相关。
- **cron 调度器只绑定启动时的会话**（`tui2_open.go:445-449`），切换会话后不 `SwitchSession`：任务列表/创建都落在旧会话的 store 上。
- 任务板不持久化/恢复（`task.NewManager()` 每次新建）；崩溃恢复检测与 `/continue-task` 的原语义丢失；退出不清理空会话（`CleanupIfEmpty`）。
- `/mcp answers|answer|discard`（Esc 推迟的 MCP 提问队列）；`/memory clear|forget|restore|forgotten`（自动记忆的纠错面）；`/pin <text>`（跨压缩的上下文钉住，`/pin` 现在是会话钉住）；`/instructions put|remove`；`/config set apikey` 等；`/export` 会话导出 markdown。
- `/knight` 24 个子命令只剩 13（无 review/run/propose/proposals/approve/reject/freeze/unfreeze/rollback/rate/scenarios/rejects）；`/hooks` 只读（无 add/edit/delete/toggle）。
- `/skill suggest|accept`（反思流水线产出的技能建议无处接受，`/skill suggest` → `Unknown skill`）。

### 4.2 审批与协作（S3）

- Knight 审批链：staging approve/reject（全局双确认）、proposals approve/reject、freeze/unfreeze/delete 均缺。
- `/stream config` 的目标增删改与持久化没了，只剩 Start/Stop，帧固定 100x40 的 markdown。
- 子代理/队友活动不镜像到 mobile 隧道；WebUI 队列镜像（`/api/chat/queue`）未接；WebUI Knight 面板在 tui2 下失效。

### 4.3 IM / 隧道 / LAN chat（S4）

- Nostr：空密钥不自动生成、无默认 relay、无 npub/QR；WeChat 扫码登录/轮询缺失（只能手填 bot_token）；WhatsApp 无平台 spec，`/whatsapp` 落到未过滤的 `/im`，UI 无法创建适配器。（Signal daemon 安装检查、QQ share-link 已由 #6169 补上 device-link / 分享链接。）
- IM 输出模式 verbose/quiet/summary 不能在 UI 切换；无 mute-all / disable-all；IM 编辑不能改 `env.*`，运行中的适配器改配置不会先停再启。
- LAN chat 入站消息 / 未读 / 回执不显示（未注册 hub 回调）；`/share` 重复执行会替换 relay 会话（手机被断开）而不是刷新邀请。
- `/tmux` 精简到 6 个子命令：enter/attach、layout、pane 生命周期、Ctrl+X 菜单没了。

### 4.4 面板 / 登录 / i18n（S5）

- **语言：旧 11 种 → 新 2 种**（zh/en）。旧 `en/zh` 各 542 键 + ~750 模块键，`ja 458 / ko 440 / es 440 / fr 440 / de 444 / ru 433 / pt 434 / vi 438`；tui2 `zhUIStrings` 517 键。审批对话框与按钮仍是硬编码英文（`dialogs.go:595, 689-716`），向导却提供 11 种语言。
- `/model` 无模型发现（`DiscoverModels`）；context-window / max-tokens 不能在 UI 改；`/status` 无 LSP 状态/安装；skill enable/disable（持久化）缺。
- Copilot device login（含 enterprise URL）与 Claude OAuth login/logout 缺（`OnVendorLogin` 只接了 DevEco）；impersonate 只读（preset/版本/自定义 header 编辑缺）。
- onboarding：模型只列预设；无 Knight/A2A 开关；模式只有 2 种。

### 4.5 运行时接线（S6）

- **通知从不触发**：`notify.OnCompletion`（按 mode/min_duration 的完成铃声与桌面通知）与 `notify.OnInputNeeded`（审批/提问挂起 `input_bell_delay_sec` 后响铃+桌面通知）只在旧 TUI 调用（`update_done.go:162,249,322`、`update_approval.go:119-151`）；tui2 只有 `/notify` 的设置界面，配置是死的。
- 工具实时部分输出（`SetToolProgressCallback`，`repl.go:147-157`）未接：长命令在 tui2 里跑完才有输出；`/verify` 的进度/结果行；`runtime` 工具的 provider 为空（`repl.SetRuntimeStatusProvider` 只在旧路径）。
- 命令/技能 **2s 热重载**没了（新技能、新命令要重启）；`cfg.watch` 文件监听触发、Intentions 引擎（#5260）、idle maintenance/consolidation、config 热重载的 UI 通知、ACP `CloseAll`、A2A introspector 8 面只剩 3（无 status/schedule/activity/conversation/env）、skill-fork 用量记录、启动/每小时"有更新"提示、SIGHUP 优雅退出（关终端不释放锁/端口文件）、tmux `GGCODE_TMUX_SETUP_LAYOUT` handoff。

### 4.6 核心循环与渲染（S1）

- `statusline.command` 用户脚本（Claude Code 兼容 JSON 载荷，有独立文档 `docs/guide/statusline.md`）与 `statusline.osc_7501` 在 tui2 里从未被读取——配置静默失效。
- 取消运行时排队的提示词被丢弃（旧版恢复到 composer）；`__redacted_thinking__` 占位符被原样渲染；剪贴板图片不落临时文件，提示里引用的路径不存在；URL 自动展开（带 UNTRUSTED 警告）没有；端点不支持视觉时没有"本轮降级到视觉模型"的回退；错误信息无 i18n 且 API key 不脱敏；composer 提示/侧栏无会话成本（$USD）；`/compact` 不触发 `pre_compact`/`compaction` hooks。

## 5. 已有同等或更优替代（不必迁移）

- **渲染/侧栏/状态栏/视口**：opentui shell 整体重实现；图片管线（原生 Kitty/iTerm2/Sixel、缩略图、去重、全屏预览、Ctrl+V 粘贴）远超旧版。
- **输入**：Ctrl+P 命令面板、Ctrl+R 可过滤历史、每会话草稿持久化、书签（Alt+B）、toast 历史（Alt+T）、`/keys` 自定义键位、`/themes`、`/workspaces`、`/profiles`、会话锁、`/find` 高亮跳转。
- **审批**：并行审批排队、IM 过期回复 5s 窗口拒收、审批对话框内嵌 diff 预览、子代理继承父权限策略。
- **cron**：创建/编辑表单带校验、一次性与 queue-if-busy；cron 轮次在压缩期间延后。
- **面板**：结构化 MCP 创建/编辑表单、统计面板（tokens/cache/调用数/tok-s/按工具表）、用量面板 meter、`/inspector` 可过滤中心、checkpoint 撤销/重做、全屏实时代理视图（左右切换）、Tasks 面板 Complete/Reopen、leader-inbox 空闲唤醒。
- **IM**：按 workspace 分组（here / unbound / other）的统一工作台、安全删除确认、入站附件（语音转写/文件提示）折入提示词、移动端历史回放与中途加入的运行状态投影、provider 化二维码（#6169）。
- **有意不迁**：`pet.go` 彩蛋、旧 diff-confirm（死代码，`SetCheckpointManager` 无调用方）、`/ding /tg /qq …` 平台别名命令（由 `/im` 平台向导覆盖）、旧 `alt+r` 历史。

## 6. 被本次审计证伪的现有台账条目

| `PARITY_AUDIT.md` 条目 | 实际 |
|---|---|
| `/pc` superseded-by `/im` | tui2 无 PrivateClaw 代码（F8）→ 已补：tui2 原生 `/pc`（#6240） |
| `/regen` `/regenerate` done (alias of `/retry`) | 语义不同：未丢弃上一条 assistant（4.1） |
| `/skill` done | 只有 `/skill <name>` 插提示词；`suggest/accept` 缺 |
| `/notify` done | 只有设置界面；通知从不触发（4.5） |
| `/tmux` done（layout manager remains legacy-only） | 还缺 enter/attach、pane 生命周期、Ctrl+X 菜单 |
| i18n catalog coverage "done (core chrome)" | 9 种语言整体消失；审批对话框未翻译 |
| `/clear` 未列 | 语义已变（只清屏） |

## 7. 建议的退役顺序与验收（初审版；以 [TRIAGE.md §4](TRIAGE.md) 的修订版为准）

**Phase 0 — 解耦（删前必做，小）**：B1 反思流水线迁 `agentruntime`；B2 语言枚举 + plain 文案迁中立包；B3 非默认路径的向导/picker 改走 tui2 或纯文本；B4 citestselect。验收：`go build ./...` 在 `internal/tui` 改名为 `_tui` 后仍通过（临时验证手法）。

**Phase 1 — 功能阻塞（中）**：F1 自定义命令（含补全、热重载）；F2 图片提交；F5 规则持久化（`SaveRules` + 前缀规则 UI）；F6 IM 远程命令门禁与回执；F7 LAN chat 审批弹窗；F9 通知接线（`OnCompletion`/`OnInputNeeded`）——虽然 S6 标 should-fix，但它是长任务日常依赖，建议随 Phase 1 一起；F3/F4（provider 编辑、MCP OAuth）与 F8（PrivateClaw）按用户量排期，若决定放弃需在 release note 明示并删除对应文档。（F8 已落地：tui2 原生 `/pc`，#6240。）

**Phase 2 — 应修复 P0（中）**：会话 PermissionMode 还原、cron 重绑、`/clear` 语义、`/regen` 语义、工具实时输出、技能/命令热重载、`runtime` 工具 provider、SIGHUP、statusline 脚本/OSC7501、i18n 至少把 9 种语言的旧目录导入 tui2（旧表是数据，可直接复用），其余按分片报告逐条勾。

**Phase 3 — 删除**：移除 `internal/tui`、`cmd/ggcode/resume_picker.go`、`--tui` 开关（保留 `--plain`），`go.mod` 去掉 bubbletea/lipgloss 直接依赖；更新 `docs/design/tui2-default-migration.md`、`docs/guide/desktop-control-tool.md` 等引用；release note 列出有意放弃的项。

每条的验收标准写在分片报告的 Notes 列；涉及真实终端的项（通知铃声、statusline、tmux、IM 远程命令）需在真机 tmux/kitty 里跑一遍，不能只靠单测。
