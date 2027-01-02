# Room 的 IM 交互与移动端 Room 卡片设计

状态：设计稿（docs-only）。基线 `origin/main@4ba6b3a38`（#6392、#6400 已合入）。所有事实均来自代码阅读，引用 `file:line`；未能验证处明确标注。

主人的三个问题：① Room 的 IM 配对体验和席位的配对体验是否一致；② Room 中 IM 的交互能否按 Room 的特点优化；③ 移动端有没有 Room 卡片的渲染/交互，没有就设计起来。

## 0. 结论速览

- **配对是同一机制**：席位与 Room 走同一条 `Manager.HandlePairingInbound` 状态机（4 位码、TTL、黑名单、rebind），与 Room 是否存在无关。差别全在**配对之后**：绑定落在哪个会话上决定它是「席位的私聊」还是「Room」。新配对总是绑到进程的 home 会话（`internal/im/runtime.go:1801-1802`），因此**在 Room 里无法把一个新聊天直接配对给某个席位**，席位的私聊只能来自历史绑定的继承。
- **Room 卡片在 IM 侧完全没有渲染**：`imRoomPost` 不拷贝 `Card`（`cmd/ggcode/fleet_im.go:167-168`），IM 只看到帖子的正文字段；只能在 3 分钟裸答窗口内间接"回答"（`internal/im/room_bridge.go:347-351`），不能关闭、看不到 deadline。
- **移动端**：隧道 `room_post` 帧**已经带着 `card` 和 `images`**（`internal/peers/events.go:85-91`，`internal/tunnel/broker_fleet.go:253` 原样序列化），但 Flutter 客户端的 `RoomPost` 模型不解码这两个字段（`mobile/flutter/lib/core/models/fleet.dart:148-161`）；`card_resolved` 不产生事件且 `json:"-"`（`internal/peers/room.go:52-57, 398-402`）；`room_post` 动作没有 `reply_to`（`internal/tunnel/protocol.go:421-424`）。即：**有数据、无渲染、无交互**。
- 前提更正：任务描述说"移动端客户端源码不在本仓库"不准确——`mobile/flutter/` 是完整的 Flutter 客户端（`lib/` 43 个 dart 文件，含 Room 页与测试）；`ggcode-mobile/` 才是 hyperframes 封装（`index.html` 1370 B）。

## A. 现状（事实核查）

### A.1 IM 配对：一条机制，两种出口

| 环节 | 事实 | 出处 |
|---|---|---|
| 配对状态机 | 唯一入口 `Manager.HandlePairingInbound`：首个入站消息生成 4 位码挑战；同渠道输入正确码 → `bindChannelLocked`；已有绑定则为 rebind 并向旧渠道发提醒；错码 5 次或 3 次拒绝拉黑 15 分钟 | `internal/im/runtime.go:793-963`，常量 `internal/im/pairing.go:19-28` |
| `pairing.go` 的职责 | 只是挑战结构与黑名单状态的 JSON 存储（`~/.ggcode/im-pairing.json`），不含流程 | `internal/im/pairing.go:36-51, 91-153, 107-110` |
| 绑定落点 | `buildPairingBinding(…, m.session.Workspace)`；`bindChannelLocked` 在 `LastSessionID==""` 时写入 **m.session.SessionID（进程的 home 会话）** | `runtime.go:1858-1878, 1801-1802` |
| 未认领绑定 | 启动时 `claimUnclaimedBindings` 把同 workspace 下无 `LastSessionID` 的绑定认领给当前会话 | `runtime.go:271-289` |
| 席位加载的会话 | `/agent add` 加载的席位调用 `BindAgentSession`，其 workspace 的持久化绑定随之在本进程加载 | `cmd/ggcode/peer_seat.go:804, 929`；`runtime.go:1570-1599` |
| 入站分流 | 绑定的 `LastSessionID` 是某个席位会话 → 走**该席位的 bridge**（私聊）；否则走进程 bridge，若装有 Room relay 则 `room.HandleInbound` | `runtime.go:721-726`；`cmd/ggcode/tui2_approval_bridge.go:212`；`internal/im/daemon_bridge.go:546` |
| Room relay 安装 | `newFleetIM` → `mgr.SetRoom(relay)`；`/room close` 后 `detach` 回到单 agent 中继 | `cmd/ggcode/fleet_im.go:49-67`；`runtime.go:189-207` |
| TUI 配对入口 | `/im` 面板 `q` 显示二维码；配对弹窗显示 4 位码（来自 Manager 快照）；Esc 拒绝 → `RejectPendingPairing` | `cmd/ggcode/tui2_im_panel.go:133-159`；`cmd/ggcode/tui2_open.go:2681-2682`；文档 `docs/guide/im-integration.md:53-68` |
| CLI | `ggcode im pair <adapter>` 是桩（提示需 TUI/daemon）；`im bind` 跳过配对码直接绑定 | `cmd/ggcode/im_cmd.go:441-458, 295` |

**结论**：配对流程（码、超时、黑名单、拒绝回执、rebind）对席位和 Room 完全一致；"席位的配对体验"与"Room 的配对体验"的差异是配对**后**的归属：绑定 = home 会话 → Room；绑定 = 席位会话 → 席位私聊。文档 `im-integration.md:298-316` 把后者描述为"加载的 agent 自带的聊天"。未在运行时实际走一遍配对，以上为代码阅读结论。

### A.2 配对后的体验差异（席位私聊 vs Room）

| 维度 | 席位私聊（`LastSessionID` = 席位会话） | Room（home 会话 + 进程有 Room） |
|---|---|---|
| 消息如何进 | 该 agent 的 prompt（legacy bridge） | `HumanSay` → Room 帖子，@ 唤醒席位；带 `[reply_to=N]` 则 `HumanReply` 线程到问题下（`room_bridge.go:343-346, 413-442`） |
| agent 输出如何出 | 该 agent 的工具结果/轮次摘要，受 `output_mode` | 所有席位的 Room 帖子，`name_role:` 前缀，1.2 s / 12 行批摘要；❓ 与 urgent 即时（`room_bridge.go:109-113, 604-620`） |
| 系统行 | 无 | join/leave/notice → `[room] …`；席位 finished/failed → `[room] x finished`（`room_bridge.go:582-583`；`fleet_im.go:101-147`） |
| 审批 | legacy `Approve? … 1 allow · 2 always · 3 deny`（`tui2_approval_bridge.go:215-225`） | 编号 `#N`，`y/n/a`，裸数字仅 120 s 内有效（`room_bridge.go:691-714, 124`） |
| 提问 | ask_user 问卷卡 | ❓ peer_ask + `[reply_to=N]`；`@human` 帖子后 3 分钟内裸答自动转给提问者（`room_bridge.go:128, 347-351`） |
| 斜杠命令 | IM 注册表（`/help /model …`） | 先 `/agents` `/all`，再 Room 命令经宿主，再注册表（`room_bridge.go:231-254`；`tui2_approval_bridge.go:187-208`）；`/status` 是 TUI-only，IM 收到拒绝（`slash_registry.go:152`） |
| 图片入站 | legacy 路径 | #6400：Telegram/QQ/Discord/Feishu/Slack/WeCom 存入 Room attachments（`room_bridge_images.go:73`；文档 `im-integration.md:266-277`） |

### A.3 Room 的 TUI 能力在 IM 侧与手机侧的对照

| 能力 | TUI（tui2 Room） | IM（Room relay） | 手机（Flutter） |
|---|---|---|---|
| 卡片渲染（title/body/asks/options/deadline/ref） | **有**：`Awaiting your reply (N)` 收件箱，选中卡显示正文与编号选项（`internal/tui2/room_view_inbox.go:20-44`） | **没有**：`imRoomPost` 不拷 `Card`，IM 只见帖子正文（`fleet_im.go:154-169`；`RoomPost` 无 Card 字段 `room_bridge.go:72-85`） | **没有**：线上带 `card`，客户端 `RoomPost.fromFrame` 不读（`events.go:85-87`；`fleet.dart:148-161`） |
| 卡片可答（选项/自由文本，线程到卡片） | **有**：`replyToCard` 预填 `@<sender> <选项>`，`replyTarget`=卡片行（`room_view_inbox.go:472-498`） | **部分**：3 分钟裸答 → `@asker …`，TUI 收件箱按"@了发送者"修剪（`room_bridge.go:347-351`；`room_view_inbox.go:205-209`）；无选项概念，帖子行不显示消息 id，无法 `[reply_to=]` | **没有**：`room_post` 动作无 `reply_to`（`protocol.go:421-424`；`broker_fleet.go:709`） |
| 卡片关闭 / 归档 | **有**：作者 `close_card` → `CardResolved`；人类回复/聊天归档/deadline 过期修剪；`Dismiss all` 仅本端（`room_view_inbox.go:24-34, 182-236`；`internal/peers/room.go:408-433`） | **没有**：无收件箱即无关闭；`CardResolved` 不出 IM | **没有**：`card_resolved` 无事件、`json:"-"`（`room.go:52-57, 398-402`） |
| deadline 过期 | **有**（机器可读形式，`peers/card.go:224-237`） | **没有** | **没有** |
| ❓ peer_ask + reply_to | **有**（文本含令牌） | **有**：❓ 前缀、令牌回复线程（`room_bridge.go:594-595, 446-462`） | **部分**：只显示 `↳ id`（`room_screen.dart:619-625`），不能回复到线程 |
| 审批卡 | **有** | **有**（编号 `#N`） | **有**：`agent_approval` + approve/reject（`broker_fleet.go:291-298, 799-839`；`room_screen.dart:409-514`） |
| ask_user 问卷 | **有** | **有**（legacy 路径优先，`tui2_approval_bridge.go:170-179`） | **部分**：仅 home 的提问（`cmd/ggcode/tui2_ask_bridge.go:37`） |
| 图片入站 → Room 附件 | **有**（composer 粘贴） | **有**（#6400） | **没有**（Composer 无附件；未在运行时验证） |
| 图片出站 | **有**（本地图渲染） | **部分**：仅 `[image]` 计数标记，文件不发（`room_bridge.go:81-84, 583, 599`；`room_bridge_images.go:187-192`） | **部分**：`images` 计数字段，客户端不解码（`events.go:88-91`） |
| @ 提及寻址 | **有**（composer 补全） | **有**：`@name` 唤醒、`/agents`、`/all`（`room_bridge.go:237-251`）；**无补全提示** | **有**：`@` 选择器，宿主补 `@seat_id`（`docs/guide/mobile.md:285-286`；`broker_fleet.go:704-707`） |
| 任务分配 / 交付通知 | **有**：`> a -> b (task t): …`、declination 行（`room.go:650-653`） | **部分**：assignment 作为普通带前缀帖子；finished/failed 为 `[room]` 行；`board_update` 不转发（`fleet_im.go:86`） | **部分**：kind=assignment 当普通行渲染（`room_screen.dart:576-653`）；有 BoardCard |
| 守卫提示 | **有**：trip 后 `[room]` 行（`internal/peers/fleet.go:1004-1012`） | **有**：notice → `[room] …`；拒绝错误只给 agent（`fleet.go:900-902`） | **部分**：系统行斜体（`room_screen.dart:583-595`），不触发通知 |
| 斜杠命令 | 全部 | `/agents` `/all` + Room 命令；`/status` 被拒 | **有**：`room_post` 以 `/` 开头走宿主命令（`broker_fleet.go:682-693`） |

### A.4 移动端现状（隧道协议 + 客户端）

- 事件表：`internal/tunnel/protocol.go:25-91`。Room 相关：`room_post` 等是 `peers` 常量别名（`:52-58`）；手机分享专有 `agent_approval` / `fleet_replay_done` / `notification` / `fleet_ack`（`:65-69`）。**没有** `room_card*` 事件。
- 推送路径：`PushFleetFrame` 把 `ev.Data` 原样 `json.Marshal`（`broker_fleet.go:252-281`），所以 `RoomPostData.Card`、`Images` **确实上了线**；但 `docs/guide/mobile.md:148` 的字段表未列 `card`/`images`。
- 通知：只有 @human / urgent / approval / done / left 五种（`protocol.go:451-457`；`broker_fleet.go:359-377`）；卡片帖必 @human（`internal/tool/peers_tools.go:237-238`）→ 卡片只会变成一条泛化的 `mention` 通知。
- 动作：`room_post{text, agent}`（`protocol.go:421-424`）→ `src.HumanSay(text)`（`broker_fleet.go:664-717`）；`FleetSource` 只有 `HumanSay`，没有 `HumanReply` / `ResolveCard`（`broker_fleet.go:40-50`）。`approve/reject` 只覆盖审批 id（`:799-839`）。
- 重放：`fleet_resume` → `src.Replay(cursor)` 逐帧重发 + `fleet_replay_done{cursor}`（`:971-997`）；重放的 `room_post` 同样带 `card`，但 `CardResolved` 永不序列化，手机无法得知卡片已关。
- 客户端：`mobile/flutter/lib/core/providers/fleet_provider.dart:375-429` 处理 `room_post`/`agent_approval`/`notification`/`fleet_replay_done`；`RoomPostTile` 只渲染名字、⚠、↳ id、markdown 正文（`room_screen.dart:576-653`）；`ApprovalCards` 有 Allow/Deny（`:409-514`）。i18n 在 `mobile/flutter/lib/core/l10n/app_localizations.dart`；OS 级推送未接线（`docs/guide/mobile.md:266-269`）。
- 旁证：WebUI 的 `web/src/fleet/*` 也没有渲染 RoomCard（仅工具卡），桌面端 `desktop/ggcode-desktop-wails/agent_bridge.go:272-306` 只转发 `RoomPostData`。

## B. Room 的 IM 交互优化提案

Room 的特点：多席位、异步、人类是协调者——人类在 IM 上最需要的是"**谁在等我、我一句话能答、答完有回执**"，而不是把终端搬过来。每条给：价值 / 改动面 / 风险与回滚。

| # | 提案 | 用户价值 | 改动面 | 风险与回滚 |
|---|---|---|---|---|
| B1 | **卡片在 IM 内可答**：`im.RoomPost` 加 `Card`，`formatRoomLine` 渲染 `[card] 标题 · kind · due …`、编号选项、正文前 400 字（复用 `peers.RoomCard.Flatten` 的截断规则 `card.go:179-207`）；question/decision/blocked 走 critical 即时刷出。relay 维护 `cards` 表（如 `approvals`），`回 N`（N=选项号）→ `HumanReply("@asker <option>", cardID)`；`回 <文本>` → 自由文本；裸答窗口逻辑不变 | 人类在聊天里一眼看到结构化问题并一键/一句作答，回复线程到卡片下，TUI 收件箱同步消失（`roomInboxAnswered` 的 InReplyTo 规则 `room_view_inbox.go:202-203`） | `internal/im/room_bridge.go`（RoomPost、formatRoomLine、新 `CardPosted/CardResolved` 与回复解析）、`cmd/ggcode/fleet_im.go:imRoomPost` 拷贝 Card；adapter 能力矩阵：编号回复对所有平台可用 | 文案与审批编号冲突：审批裸数字只在 120 s 窗口有效且要求 `pending>0`（`room_bridge.go:333-342`），卡片用前缀「回 / r」规避；回滚 = 不拷贝 Card 即回到现状 |
| B2 | **原生按钮**：Telegram/Slack/Feishu/Discord 已实现 `InteractiveSender.SendInteractive`（`types.go:324-347`；`tg_adapter.go:1415`、`slack_adapter.go:1191`、`feishu_adapter.go:1755`、`discord_adapter.go:970`），每个选项一个按钮，回调 → `InteractiveCallback` → relay 回复；QQ/钉钉/微信用 B1 的编号回复 | 点一下即答，零输入 | relay 侧按 adapter 是否实现 `InteractiveSender` 分支；回调经 `SetInteractiveCallback`（`runtime.go:179`）接到 Room 路径 | 钉钉有卡片回调但无 `SendInteractive`（`dingtalk_adapter.go:40, 353`）——先不启用；回滚 = 开关关闭 |
| B3 | **`关 N` / `归档 N`**：人类在 IM 关卡 | 不再被已答/已过期的卡打扰 | 需要先定生命周期：作者 `close_card` 是唯一持久化关闭（`room.go:414-433`），人类侧只有本端 Dismiss；建议新增人类归档标记（见 E2）；短期方案：`关 N` 走 `HumanReply("@asker 已关闭/无需答复", id)`，靠 @ 提及修剪 | 改动 `room.go`（新 mark）会同时影响 TUI/手机——这正是目标；回滚 = 不读新 mark |
| B4 | **超时提醒在 IM 侧可见**：卡片行带 `due …`；deadline 机器可读且将过（如 T-15 min）时由 relay 推一条 `[room] 提醒：<标题> 将在 15 分钟后到期`；到期后推 `[room] 已到期` | 异步协调者不会错过决策窗口 | relay 需要一个定时器扫 `cards` 的 `DeadlineTime`（`card.go:224-237`）；只对 IM 已渲染的卡片 | 与 TUI 的"到期静默消失"不同——是增量提醒；回滚 = 关闭提醒 |
| B5 | **摘要分组可配置**：`im.room_digest = off \| seat \| topic`、`im.room_quiet_hours`；默认保持现状（1.2 s 合并） | 多席位长跑时减少刷屏，按席位/主题成组 | `room_bridge.go` 的 `enqueue/joinRoomLines`（`:604-686`）+ `config.IMConfig` | 配置项新增需文档；回滚 = 默认值 |
| B6 | **@ 提及补全提示 + `/agents` 快捷**：收到未匹配的 `@xyz` 时回 `未找到 xyz，可用：a_dev · b_qa`；`/agents` 输出加 seat_id 便于复制 | 少一次往返 | `room_bridge.go` `HandleInbound` 末尾 + `rosterText`（`:257-275`） | 无 |
| B7 | **出站图片真正发送**：`RoomPost.Images` 从计数改为路径列表，adapter 实现 `FileSender` 时用 `SendFile` 发图（tg/qq/matrix/discord/slack/feishu/wecom/signal/mattermost/whatsapp 已实现，`im_filesend*.go`），否则退回 `[image]` 标记 | 人类在手机/IM 上看到截图而非 `[image]` | `fleet_im.go:imRoomPost`、`room_bridge.go`、`peers.RoomPostData.Images`→`ImagePaths`（兼容：保留计数字段） | 流量/隐私（截图可能含敏感内容）、大小上限；默认只发 ≤ N MB；回滚 = 退回标记 |
| B8 | **`/cards`（等待人类的清单）+ `/status`**：列出 open 卡片（编号、席位、标题、剩余时间）与 pending 审批；`/status` 对 IM 开放 Room 版（席位状态一行） | 回到聊天时一眼知道欠什么 | `room_bridge.go` `HandleSlashFrom` 新增 case；`/status` 目前是 TUI-only（`slash_registry.go:152`），需在注册表前拦截 | 无 |
| B9 | **答复后回执**：人类答卡后 IM 回 `↳ 已回复 alice_dev：<选项>`；asker 后续帖子带 `↳` 前缀（已有 `room_bridge.go:596-597`） | 确认送达 | `room_bridge.go` `reply()` 加一行回执（现有 `roomForwardedText` `:947-953` 可复用） | 无 |

## C. 移动端 Room 卡片

### C.1 前提

- 客户端源码在本仓库 `mobile/flutter/`（见 §0 更正）；需要客户端配合的部分：模型解码、收件箱 UI、卡片详情、回复/关闭动作、通知与角标、i18n 字串、mock 隧道测试。
- 服务端已有：`room_post.card`（`events.go:85-87`）、`images` 计数、重放（`broker_fleet.go:987-997`）、`fleet_ack`。缺：卡片关闭/过期事件、线程回复动作、人类归档。

### C.2 事件与动作（JSON 草案）

```json
// 新卡 / 状态更新（stream_id "room"；open|answered|closed|expired|archived）
{"type":"room_card","stream_id":"room","data":{
  "cursor":57,"at":"2027-01-02T05:00:00Z","card_id":57,"from":"alice_dev","state":"open",
  "card":{"kind":"decision","title":"用方案 A 还是 B？","body":"…","asks":[{"q":"方案","options":["A","B"],"default":"A"}],"ref":"PR #123","deadline":"18:00"},
  "images":0}}
// 关闭/归档（与 room_card 同一事件，state 变化；重放时按 log 推导）
{"type":"room_card","stream_id":"room","data":{"card_id":57,"state":"closed","by":"alice_dev"}}
{"type":"room_card","stream_id":"room","data":{"card_id":57,"state":"archived","by":"human"}}
// 手机 → 宿主：选项或自由文本（线程到卡片下，与 TUI replyToCard 同一落点）
{"type":"room_card_reply","data":{"card_id":57,"ask":0,"option":1,"text":""}}
{"type":"room_card_reply","data":{"card_id":57,"text":"先按 A 做，B 写进 backlog"}}
// 手机 → 宿主：人类归档（需 E2 决定是否入 log）
{"type":"room_card_close","data":{"card_id":57}}
// 宿主回执（复用 fleet_ack）
{"type":"fleet_ack","data":{"action":"room_card_reply","card_id":57,"cursor":58}}
// 兼容扩展：room_post 动作加 reply_to
{"type":"room_post","data":{"text":"@alice_dev A","reply_to":57}}
// 通知新增 kind
{"type":"notification","data":{"kind":"card","agent":"alice_dev","text":"用方案 A 还是 B？","cursor":57}}
```

设计要点：`room_card` 不另存状态——它是对 Room log 的**投影**；`room_post` 帧继续带 `card`（向后兼容），`room_card` 只在卡片进入/离开 open 集合时发送。`expired` 由宿主按 `DeadlineTime` 计算后推送，不写 log。

### C.3 服务端状态机（与 TUI/IM 同一份生命周期）

```
open ──人类回复(InReplyTo=card 或 @sender)──▶ answered
     ──作者 close_card（card_resolved mark）──▶ closed
     ──人类归档（card_archived mark，待定 E2）──▶ archived
     ──deadline 到期（读时计算）──▶ expired
```

- 事实来源只有 Room log（`room.go:275-290` 的 `card_resolved` 重放）和"人类后续行"（`room_view_inbox.go:182-218`）。建议把 `roomInboxAnswered` / `roomInboxExpired` 提升为 `internal/peers` 的纯函数（输入 rows + 卡片 + now → state），TUI 收件箱、IM relay、tunnel 三处共用，避免三套规则漂移。
- 回复落点：`Fleet.Room().PostReply(peers.Human, "@<from> <option|text>", cardID)`，与 TUI `replyToCard`（`room_view_inbox.go:487-493`）完全一致；`FleetSource` 需新增可选接口（如 `FleetCardReplier{ HumanReply; ArchiveCard }`），`broker_fleet.go` 按类型断言 feature-detect（现有 `FleetPrompter` 模式，`:52-56`）。
- 宿主侧 diff 推送：每次 Room 快照后计算 open 集合，与上次比较 → `room_card` 帧；`card_resolved`/`card_archived` 重放时同样产生 `closed/archived` 帧。`notification` 仅在 `state=open` 时发一次（kind `card`）。

### C.4 推送、离线重连、多席位归属、i18n

- 推送：`notification{kind:"card"}` 走现有 in-app banner + Room 角标（`docs/guide/mobile.md:266-269`）；OS 级/APNs/FCM 仍未接线，不在本设计范围。
- 离线与重连：客户端存 `fleet_replay_done.cursor`；`fleet_resume{cursor}` 重放的 `room_post` 带 `card` → 客户端自行重建 open 集合（用 C.3 的同一规则，Dart 复刻或由宿主在重放末尾补发当前 open 集合——建议后者，减少客户端逻辑）。`room_card` 帧本身记录进 replay（`enqueueWithBytes(..., true, ...)` `broker_fleet.go:223`），与 `room_post` 一致。
- 多席位归属：卡片 `from` = 席位 roster 名，显示用 seat_id（`fleet_im.go:161-164` 同规则）；回复时宿主补 `@seat_id`；长按席位名 → 把 `@seat_id ` 放进 Composer（Composer 已有 `@` 选择器 `mobile.md:285-286`）。
- i18n：客户端字串进 `app_localizations.dart`（随现有语言集）；宿主产生的 IM/通知文案按 `ToolLangZhCN`/英文二分（`room_bridge.go:243-247` 现状）。

### C.5 移动 UI 规范

- **收件箱列表**（Room 页顶部，open 卡片数 > 0 时出现）：标题 `等待你回复 (N)`；一行一卡：席位 · kind 徽标 · 标题 · 剩余时间（`due 18:00` / `剩 2h` / 已到期灰显）；最新在后；点击进入详情。
- **卡片详情**（bottom sheet）：标题；kind 徽标（question ❓ / decision ⚖ / report 📋 / blocked ⛔ / done ✅）；正文 markdown（折叠超过 8 行）；每个 ask 一组**编号选项按钮**（最多 6，`card.go:39`），默认项高亮；自由文本输入框 + 发送；deadline 倒计时；ref 可点；`关闭`按钮（见交互）；线程：卡片下的回复以 `↳` 显示，可跳回 Room 流。
- **状态徽标**：open / answered / closed / expired / archived；非 open 的卡留在流里但不在收件箱。
- **交互细节**：一键答复 = 点选项即发送（无二次确认，可撤销提示 3 s）；滑动关闭需确认对话框（"关闭后不再提醒，agent 不会被通知"）；长按席位名 → @ 进 Composer；`blocked` 卡用强调色并触发 `urgent` 样式通知；report/done 只给「知道了」（归档）。

## D. 分阶段实施切片（每片一个 PR）

| 片 | 内容 | 规模 | 验收 / 测试策略 | 依赖 |
|---|---|---|---|---|
| D1 | IM 渲染卡片 + `回 N`/`回 文本` + 回执（B1, B9） | S | `internal/im` 单测：`formatRoomLine` 五种 kind 的行文、编号选项、critical 刷出；`HandleInbound` 对 `回 1` 调 `HumanReply(cardID)`；`cmd/ggcode/fleet_im_test.go` 断言 `imRoomPost` 拷贝 Card。真机：Telegram 发一张 decision 卡，IM 回 `回 2`，TUI 收件箱消失且帖子线程在卡下 | #6392（已合） |
| D2 | `/cards` + `/status` Room 版 + @ 补全提示（B6, B8） | S | `HandleSlashFrom` 表驱动单测；`/status` 不再被注册表拒绝 | D1 |
| D3 | 原生按钮（B2）+ 出站图片（B7） | M | 各 adapter 用 dummy recorder 断言 `SendInteractive` 的按钮数/值；`SendFile` 实现者断言图片路径、非实现者断言 `[image]` 标记；回滚开关单测 | #6400（已合） |
| D4 | 生命周期规则下沉 `peers` + 人类归档标记 + `room_card` 事件/`room_card_reply`/`room_card_close`/`room_post.reply_to` + 通知 kind `card` | M | `internal/peers`：state 推导表驱动测试（answered/closed/archived/expired 各路径，重放后一致）；`internal/tunnel`：`protocol_fleet_test.go` 断言帧 JSON、`broker_fleet_room_test.go` 断言重放含 `room_card` 状态与 `fleet_replay_done` 游标；`FleetSource` 无新接口时优雅降级 | D1 |
| D5 | Flutter：`RoomPost.card/images` 解码、收件箱、卡片详情、回复/关闭、角标、i18n | M | `mobile/flutter/test/features/room`（已有目录）：mock 隧道回放 D4 的帧 → 断言收件箱 N、点选项发出 `room_card_reply`、`archived` 后移除；widget 测试覆盖 sheet 与确认框 | D4 |
| D6 | 摘要分组与静默期（B5）、到期提醒（B4） | M | relay 定时器单测（注入时钟）；配置默认值不变 | D1 |

#6399（`perf/mcp-shared-servers`，OPEN）与本设计无关，不构成依赖。

## E. 开放问题（需主人决定）

1. **配对到席位**：现状在 Room 内只能把新聊天配对给 home 会话（→ Room），席位私聊靠历史绑定继承。是否需要"在 `/im` 面板选席位 → 配对码绑给该席位会话"？会改 `HandlePairingInbound` 的 `m.session` 假设（`runtime.go:858, 925`）。
2. **人类"关闭/归档"是否入 Room log**：入 log 则 TUI/IM/手机一致消失（建议，新增 `card_archived` mark）；不入则仅本端。agent 是否需要知道人类关了卡（当前 `close_card` 只给作者）？
3. **IM 卡片回复的令牌格式**：「回 N」 vs 「r N」 vs 裸数字——裸数字与审批编号冲突（`room_bridge.go:333-342`）。
4. **出站图片默认行为**：默认发图还是发 `[image]`？大小/数量上限、是否受 `output_mode` 影响。
5. **到期提醒**：是否要主动推送到 IM/手机（TUI 目前是静默消失）；提前量。
6. **WebUI / 桌面端**：`web/src/fleet/*` 与 Wails 桥同样未渲染卡片——是否纳入 D4 的同一事件（WebUI 走 `server_websocket_fleet.go` 的扁平帧）。
7. **OS 级推送**：`notification` 仍只有 in-app banner（`mobile.md:266-269`）；卡片推送是否等 relay 侧 APNs/FCM。
