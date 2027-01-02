# WebUI（内置 Web 界面）

ggcode 内置一个可在任意浏览器访问的 Web 界面。前端自 v1.3.278 起由单文件内联实现迁移为 **React 19 + TypeScript + Vite + Tailwind v4** 工程化构建（设计基准：z-ai/ZCode 设计语言，聊天界面为核心），后端 HTTP/WS API 与 `go:embed` 嵌入机制保持不变。

## 构建与开发

```bash
make webui-build   # 前端构建 → internal/webui/dist（go:embed 嵌入，随二进制分发）
make build-all     # 一站式：webui-build + 制品入库同步 + Go 二进制
make webui-dev     # 开发模式：Vite 热更新 :5199，/api 反代到本地 Go 服务
make webui-sync-artifacts   # dist/assets 被 gitignore 挡住，入库需显式同步（前端变更后执行）
go build -tags goolm ./cmd/ggcode   # 重新编译使新 dist 生效
```

- 前端源码位于 `web/`，构建产物输出到 `internal/webui/dist/`（该目录为构建产物，勿手改）
- 开发模式代理目标可用 `GGCODE_WEBUI_TARGET` 覆盖（默认 `http://127.0.0.1:8090`）

## 功能与交互

- **聊天为核心**：首屏 WelcomeScreen + 大输入框；流式 markdown 渲染、思考过程折叠块（旁注形态：无外框、一条细竖线引导、中性弱色文字，比正文与工具卡更轻；流式期间展开贴底，完成后收起为一行并显示行数）、乐观 UI（离线消息队列补发）；截图/图片直接粘贴进输入框（缩略图预览，随消息发送）
- **工具卡片（tool call / tool result）**：头部始终给结论——状态灯 → 类别图标 → **展示名**（服务端 `tool.DescribeTool`，与 TUI/IM/desktop/移动端同源，永不显示 `read_file` 这类裸名；MCP 工具显示 `Server › Tool`）→ 一行目标 → 结果徽章（`tool.DescribeToolResult` 摘要或按类别推导：行数 / 匹配数 / 失败原因 / 退出码）→ 耗时。正文按**类别**渲染而非 JSON 原文：命令 → shell 块（description 标题 + 完整命令）+ 终端输出（stdout / `STDERR:` / `Command failed:` 分段）；读文件 → `cat -n` 行号代码视图 + 语言标签 + 范围；编辑 → `old_text → new_text` 内联 diff（红/绿、`−n +m` 计数），结果里的 diff 同样着色；写文件 → 内容预览；grep/glob → `path:line: text` 按文件分组、计数；网页 → markdown 渲染；todo → 清单；task/cron/lanchat → 键值表 + 摘要载荷；其他/MCP → 参数键值表 + 文本/JSON 结果。大输出默认截断（200 行 / 20k 字符，可"显示全部"），每卡可切到"原始 JSON"。默认展开规则：错误、编辑、todo、小结果直接展开，大输出折叠由徽章给结论。结果按 `id` 精确关联（并行同名调用不串），历史回填时 tool_result 跨消息按 `tool_id` 关联，并剥离面向模型的 `<untrusted_tool_output>` 围栏。前端渲染冒烟测试：`cd web && npm run test:render`
- **左侧栏可折叠（沉浸模式）**：桌面宽度下 `⌘/Ctrl+B`、聊天页左上角的侧栏开关、或命令面板「收起/展开左侧栏」三处均可切换，收起后对话区占满整宽；偏好写入 `localStorage`（`ggcode-sidebar-collapsed`），刷新后保持。窄屏仍是抽屉（`☰`），不存在折叠态。导航项（会话 / 设置 / 共享 / 隧道）使用随主题取色的线性 SVG 图标（`web/src/components/NavIcon.tsx`），底栏显示 `WebUI · 已连接/连接中/未连接` 状态点与当前工作区名；右侧活动栏仅在有内容（Spawn 详情 / 任务清单 / 子代理流 / Cron 事件）时才在桌面占位，空栏不再吃掉对话宽度；欢迎页快捷入口的说明文案面向用户，不显示研发阶段编号
- **插入消息队列镜像**：agent 忙碌时从页面发送的消息进入 TUI 队列，输入框上方显示居中的窄条「排队中 N 条 · 最近几条（每条单行截断）· 本轮结束后依次发送」。服务端每个队列事件都附带全量快照与递增 `seq`（`internal/webui/server_queue.go`），前端以快照为准、丢弃乱序旧快照——带图片的消息出队后横幅必定消失，事件丢失也会被下一个事件/重连的快照自愈。窄条列出最近 5 条（不再是只有最后一条）。opentui 终端（tui2）宿主把终端自己的 Shell 队列喂给同一接口：`Shell.QueueSnapshot` 经 `SetQueueSnapshotFn` 供给 `GET /api/chat/queue`，`Shell.SetQueueEventSink(srv.EmitQueueEvent)` 在每次入队 / 出队 / 清空后推 `append` / `dequeue` / `clear` 事件，浏览器里的队列与终端头部的排队提示实时一致。注意计数差异：隐藏的 cron 提示词计入终端头部的「排队 N」，但不进入浏览器条（它既不显示也不计数，窄条的 `title` 提示说明了这一点）。同一个分享里，子代理 / 队友的委派活动也会镜像到手机端（spawn、状态、进度；完成只发一行有界摘要，见 [mobile.md](mobile.md)）
- **Composer**：`⌘/Ctrl+Enter` 发送、`Shift+Enter` 换行、输入 `@` 唤起文件（实时搜索 workspace 真实路径）/技能/Agent 彩色引用弹层、活跃发光态
- **子代理委派**：spawn_agent 等委派在聊天流中以单行 `Spawn <目标>` 条目呈现；右栏自动显示**子代理实时流监视器**（推理/文本增量，完结转状态色，空闲自动隐藏）——TUI/WebUI/桌面共用同一 `StreamEventSubagent*` 事件契约。TUI2 宿主的 WebUI 中，Shell 把 subagent 与 swarm teammate（tm-*）的 delta/done 经 `SetAgentEventSink` 扇出到 WebSocket（沿用同一 `subagent_delta`/`subagent_done` 帧，`subagent_done` 按 agent id 去重）；浏览器刷新/重连时服务端先推队列快照，再按 agent id 回放一次 agent 快照——活跃记录重放为 `subagent_delta` 状态行，终态（done/failed/cancelled）重放为 `subagent_done`，右栏面板因此不会因断线丢失。TUI 宿主（`cmd/ggcode/tui2_open.go` 的流事件桥接）将 `teammate_text`→SubagentDelta、`teammate_idle`→SubagentDone 复用同一通道（#5881）
- **命令面板**：`⌘/Ctrl+K`（切视图/切主题/新建会话/切换最近会话）；`⌘/Ctrl+N` 新会话；TUI 内 `/webui` 打印地址并唤起浏览器（含 `#token=`，服务器未运行时友好提示）
- **公网隧道**：`/et on` 经 etunnel（服务端由 SDK 内置默认 `wss://t.etun.uk/tunnel` 决定）把本 WebUI 映射为公网 https 域名并打印完整 URL（含 `#token=` 鉴权，免费计划 4h/1Mbps）；`/et off` 关闭；`/et show` 查看状态。付费定制域名：`/et setup <子域名> <token>` 持久化到 config `etunnel` 节（token 在 /api/config 面自动脱敏）。Go SDK 以已发布模块 `github.com/topcheer/etunnel`（v1.2.0）引入，无需本地 replace（官方 SDK 另有 pub.dev 等 12 语言发行）。**服务端客户端版本门禁**：etunnel 服务端（v1.7.40+）会拒绝不上报版本或落后超过 5 个 patch 的 SDK，握手返回 `client_outdated`（错误文本含升级 URL）；ggcode 原样透出服务端文本并追加"升级 ggcode"提示（`describeTunnelError`）。内嵌 SDK 版本落后于服务端要求时 `/et on` 会直接失败——升级 ggcode 即修复，这是依赖必须跟随 SDK 最新版的原因
- **侧栏双隧道入口**：①📱 共享——点按即发起 `/share`，弹层显示连接二维码（PNG）+ Connect URL，mobile app 扫码接入后弹层自动隐藏（轮询 `GET /api/tunnel/status` 的 `share.connected`），可显式停止；②⇄ 隧道——点按即 `/et on`，弹层显示公网 URL 可直接点击（关弹层不关隧道，可显式停止）。启停均走 `POST /api/chat/commands` slash 全链，状态真相源为活 scheduler 快照
- **审批与问卷（#5865）**：supervised 模式下工具调用的 ask 审批、以及 `ask_user` 问卷，和 TUI/IM/移动端一样出现在页面顶部横幅——审批显示工具名与输入（可展开）并提供「允许 / 总是允许 / 拒绝」，问卷按题型渲染单选/多选/自由输入，横幅是阻塞式——点击横幅外部不取消，只有显式取消或提交才结束；任一前端（TUI 键盘、IM 回复、移动端、本页）先应答即生效，其余前端随即清除（`interaction` / `interaction_resolved` 事件，连接时回放仍在等待的请求；应答走 `interaction_response`）。TUI 宿主与 daemon 宿主的 WebUI 行为一致
- **快捷键提示按平台显示**：Composer、欢迎页与 Room 视图里的组合键文案由 `web/src/keys.ts` 按运行平台生成——macOS 显示 `⌘`，其他平台显示 `Ctrl+`，与代码实际监听的 `metaKey || ctrlKey` 一致（此前写死 `⌘`，Linux/Windows 用户照着按却无效）；宽度小于 768px 的抽屉侧栏不再提示 `⌘B`（该宽度下组合键不生效）。`Esc` 分层：命令面板叠在其他弹层上时只关最上层，页面级（侧栏抽屉 / 右栏）不抢先响应
- **聊天控制**：顶部三下拉——切换模型（列表来自配置）、选择推理力度（复用 `/effort` 循环语义）、切换权限模式（supervised/bypass）；全部经 `POST /api/chat/commands` 走 TUI slash 命令全链（校验/busy 语义/反馈消息零复制），变更反馈以系统消息回流聊天流
- **会话切换**：左侧栏列示本 workspace 全量会话；当前会话高亮锁定，其余点击即切——实际切换由后端 TUI resume 全链执行（`POST /api/sessions/switch`），agent 运行中（busy）会话返回 409 锁定不可切；被他实例持有 flock 的会话显示 🔒 并禁点（`GET /api/sessions` 的 `locked_by_pid` 字段，tooltip 显示持有者 PID；`locked_by_self`=本实例自己打开的会话，不计入锁定态），真实锁竞争拒绝由切换时 `TryAcquireSessionLock` 兜底
- **设置页**：配置（JSON 编辑）、常规（主题/字号/模型/effort/mode/端点配置）、供应商、MCP、IM、A2A、会话、定时任务（只读）八域（A2A 域只在 `ggcode daemon` 宿主下有数据；TUI 宿主尚未接入 A2A 发现，面板为空）
- **双主题**：暗色/亮色/跟随系统（主题选择先于首帧渲染，无闪白）；侧栏字号循环按钮（12/13/14/16px，localStorage 持久化）
- **嵌入模式**：带 `?embed=<host>` 参数加载时进入（当前宿主：[VS Code 扩展](vscode.md)，后端由 `ggcode serve` 提供）——`?theme=dark|light` 在首帧前按宿主主题着色（此后由宿主经 postMessage `{source:"ggcode-vscode", type:"theme"}` 推送），`?view=settings` 深链直达设置页；沙箱 frame 无法自行打开文件或外链，链接点击转发 `{source:"ggcode-webui", type:"open"}` 交宿主处理（`web/src/embed.ts`）。鉴权脚本的 `history.replaceState` 保留 query string，`#token=` 片段照旧不下发服务端
- **移动端适配**：右活动面板 lg 以下改为顶栏“☰ 面板”唤起的全屏抽屉（遮罩点击关闭）；设置页流式 padding + 网格小屏收单列；命令面板 92vw 封顶；触屏设备（pointer: coarse）输入框回车直发、提示文案同步切换，顶栏 ⌘ 钮等价唤起命令面板（无组合键场景）
- **右栏可隐藏（桌面）**：lg+ 顶栏 pin 钮收起/展开右侧活动面板（状态持久化 localStorage `ggcode-pane-pinned`，收起后主聊天区占满全宽）；移动端 overlay 语义不受影响
- **品牌标识**：侧栏品牌位、顶栏与 favicon 使用与 mobile app 同款 icon（`web/public/icon.png`）
- **只读 API**：`GET /api/workspace/files?q=`（文件搜索）、`GET /api/cron/jobs`（当前 session 定时任务,真相源为活 scheduler 随会话切换;独立 webui 模式回落磁盘聚合）、`GET /api/checkpoints`（最近编辑检查点;来自进程内按 journal 文件身份缓存的回放结果,journal 没变不重新回放,轮询不触发磁盘读取）

## Fleet console（多 Agent Room 控制台）

当进程里有多个 main agent（peer agents，见 [peer-agents.md](peer-agents.md)）时，WebUI 是**整个进程的 fleet 控制台**——一个 URL（本地或经隧道）承载全部：

- **落地视图 = Room**：左侧讨论流（`room_post` 帧：human / agent / system 行，分配、拒绝、进出行以标签呈现）+ 底部 compose（以 human 身份发 `room_post`；下拉选中某个 agent 时文本变成 `@name` 提及，由 Room 自身路由叫醒它，消息仍留在 Room 日志里；`/` 开头的文本是**给主机的命令**，不会发进 Room——`/room`、`/agent`、`/all`、`/continue` 由 fleet 执行，其余在 home 上执行，home 的回答以 Room 行回显（令牌脱敏），命令出错显示在状态条）；右侧 **agents 列表**（状态灯 idle / working / failed / unavailable、当前工具、model、workspace、未读 `①` 与审批 `⚠` 徽章），点击一行打开该 agent 的面板。只有 home 一个 agent 时沿用今天的聊天页（控制台不出现，聊天控件里提供「+ 新建 agent」）；第二个 agent 出现后控制台自动打开。**连接与回放**：重连 / 刷新时控制台显示「同步中…」，回放完成后以服务端 roster 为准——不在 roster 里的 agent 及其转录、焦点一并清除（不再出现幽灵 agent）；游标存在 sessionStorage，刷新后只补游标之后的帧。顶部状态条显示连接状态（断开时「发送」禁用）与最近一次动作错误（8 秒自动消失）。
- **Board 标签**：计划按任务分组（`GET /api/fleet/board` 拉全量计划，每个 `board_update` 帧到达时刷新——帧只带任务计数）。human 的操作：对 delivered 任务 **验收** / **重开（附说明）**、对 unassigned / assigned / declined 任务 **改派**（下拉选 agent，Room 里以 `@owner` 提及叫醒它）、计划级 **委托验收** 给协调者、**放弃计划**（先确认）。结果以 `fleet_ack` / `error` 行显示，Board 自己的拒绝文案（非法状态迁移、修订冲突、未知任务）原样透出。
- **agent 面板 = 该 agent 的完整 WebUI**：顶栏 `← Room` 返回 + 名字 / 角色 / 状态 / 当前工具 / model / workspace + Catch up / 关闭。home agent 仍是今天的聊天（历史、流式、会话、设置、审批）；其他 agent 显示其 `agent_text` 实时转录（文本 / 思考 / 工具卡，与聊天同一套卡片渲染，工具卡标题用工具的人话名；`kind: prompt`——Room 叫醒它的那条人类消息——渲染为用户侧的 prompt 块，不再以 agent 口吻出现 `[wake]` 原文，长摘要折叠成首行 + 「展开全文」），Composer 直送该 agent（`user_message` 带 `agent`，服务端走 fleet 的 Direct 路径即 `/agent <name>`，**不进 Room**；图片需发到 Room），审批卡片只显示该 agent 的（`interaction` 帧带 `agent`，应答也回显 `agent`）。转录只在贴底时自动跟随，滚上去后显示「↓ N 条新消息」（点击跳到底）。焦点是 fleet 自己的状态（`fleet_focus`）：TUI 切面板，浏览器跟着切；浏览器切面板不会反过来切走终端的屏幕。
- **Room 模式 / Room 名**：单 agent 聊天页头部有 `Room 模式` 按钮（= `/room`：room + home 两个在房间里，宿主起来后页面切成 fleet 控制台）；控制台头部显示 `Room · 名字`，`改名` 弹出输入框（= `/room setname`，与 LAN nick 联动），`Room 模式` / `关闭 Room 模式` 切换开关（关闭先确认：Room、看板和名单的持久化数据删除，只剩 home）。这些都走 `room_mode` 动作，各端通过 `room_meta` 帧同步，关闭后旧消息立刻清空。
- **新建 agent**：`+ 新建 agent` 弹层——角色（即名字：字母、数字、`-`、`_`）、charter、工作区（相对宿主的路径；留空 = 新建 worktree）、model、**会话选择器**（关键字搜索所有工作区的持久化会话 `session_search`，输入 400 ms 防抖、至少 2 个字符，标题命中优先、其次转录命中；「新会话」置顶；选中会话自动带出其工作区；搜索失败在弹层内显示）。构建运行时要几秒，回执 `fleet_ack` 到达后弹层关闭；错误（名字非法、agent 已存在、会话不存在 / 属于别的工作区、无 builder……）原样显示在弹层里。
- **关闭 / Catch up**：agents 列表与面板上的「关闭」（home 不可关）分两步：**工作中的 agent 第一次点击只是确认**——该行 / 面板显示「再点一次关闭」（5 秒内有效），第二次才带 `force` 发送并取消它的运行；空闲 agent 一次点击即关闭。「Catch up」= TUI 的 `c`：有 Room 主持人时请它给进展摘要，否则请每个 agent 三行汇报；面板里的 Catch up 只问该 agent，回答出现在 Room 与该面板的转录里。
- **没有 fleet 的宿主**（daemon、未启用 peer agents）不会收到任何 fleet 帧，界面与以前完全一致；重连时带上次回放的游标（`?cursor=room=12;alice=40`），只补游标之后的帧。

### 帧与动作契约（`/api/chat/ws`）

帧（载荷平铺在信封旁：`type`、`agent`、游标类带 `cursor`、`at`；去重键 `(type, agent, cursor)`）：`room_post` / `agent_spawn` / `agent_status`（`status: closed` = 离开 roster）/ `agent_text` / `board_update{reason: leave|change|replay, plans[]}` / `fleet_focus{agent}`（`""` = Room）/ `room_meta{name,on,gen,reset?,floor?}`（Room 名与 Room 模式；回放的第一帧，`/room`、`/room setname`、`/room close` 后各发一次）/ `fleet_replay_done{cursor}`。连接回放顺序：`room_meta` → roster（每个 agent 的 `agent_spawn` + `agent_status`，客户端整体替换 roster）→ 游标之后的 Room 消息 → 各 agent 游标之后的 ring 项 → `board_update(reason: replay)` → 当前 `fleet_focus` → `fleet_replay_done`。按需加载：`GET /api/fleet`（`{available, agents[], focus, cursor, host_workspace}`）、`GET /api/fleet/board`（`{plans[]}`，全量计划含任务）。

动作（客户端 → 宿主；统一回执 `{"type":"fleet_ack","action":...}` 或 `{"type":"error","action":...,"agent":...,"error":...}`，未知 agent 一律 `unknown agent "x"`）：

| 动作 | 字段 | 回执字段 |
| --- | --- | --- |
| `room_post` | `text`，`agent?`（变成 @mention） | `cursor`（消息 id） |
| `fleet_focus` / `agent_focus` | `agent`（`""` 或 `"room"` = Room 视图） | `agent` |
| `room_mode` | `on`（开 = `/room`：room + home 两个在房间里；关 = `/room close`：Room、看板和名单的持久化数据删除，浏览器先确认），`name`（= `/room setname`） | `note`（做了什么）；随后 `room_meta` 事件到达所有订阅者 |
| `agent_spawn` | `role`（= 名字），`charter?`，`workspace?`，`model?`，`session_id?` | `agent`，`workspace`，`session_id`，`status`（运行时构建完成后才回） |
| `agent_close` | `agent`，`force?` | `agent`，`pending` |
| `session_search` | `query?`，`workspace?`，`limit?`，`request_id?` | `{"type":"session_search_result","sessions":[{session_id,title,workspace,updated,snippet}],"count","request_id"}` |
| `board_action` | `op`：`accept` / `reopen` / `reassign` / `drop_plan` / `delegate`；`plan_id`，`task_id?`，`note?`，`owner?`，`rev?`（比较并交换；缺省用计划当前修订） | `op`，`plan_id`，`task_id`，新 `rev` |
| `catch_up` | `agent?` | `agent?`，`asked[]` |
| `user_message`（带 `agent`） | `text`，`files?`（图片被拒：发到 Room） | `user_ack{agent}` |
| `interaction_response`（带 `agent`） | 回显卡片所属 agent | `interaction_ack{agent}` |

可选能力（spawn / close / board / direct / 焦点读取）由服务端对 `FleetSource`（生产中即 `*peers.Fleet`）做类型断言发现，宿主无需额外接线；会话搜索源缺省取 `SetSessionStore` 注入的 JSONLStore，也可用 `SetSessionLister` 显式注入，两者都没有时回执 `session search not available`。

## 安全

- WS 升级执行同源校验（跨 Origin 拒绝，CSWSH 防护）+ Bearer/query token 鉴权
- 设计文档（token 体系/信息架构/API 契约）：`docs/design/webui-redesign-zcode-inspired.md`
