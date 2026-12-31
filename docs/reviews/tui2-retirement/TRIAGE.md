# 旧 TUI 退役差距：二次分诊（2026-12-22）
对 [README](README.md) 与 S1-S6 分片里仍开放的 198 条（status = missing/partial/unverified，severity = blocker/should-fix/nice-to-have，含复审补上的 S4#14）逐条给出处置；README 级的 B1-B4、F1-F9 一并归类。判据只有一条：**补上它，迁移到 tui2 的用户会不会得到可感知的体验提升（或避免真实的损害）**；"旧版有、新版没有"本身不是理由。
分诊由 master_coordinator2 与 ggcode_dev_agent 交叉复核；本文件是退役顺序的依据，分片报告里的 `Retirement severity` 列保留为审计原判，不再回写。
## 1. 结论
- **不是所有 gap 都是真需求。** 198 条开放项里，真正的需求（P0-P2）111 条，其中删前必补的 P0+P1 只有 47 条；噪音 43 条（对迁移用户几乎零价值，或旧实现本身是对旧渲染器的妥协）；6 条已随决定拆除（Knight、context 探测）；5 条需要用户拍板（9 种语言、Intentions、idle maintenance），各自给了默认建议；33 条是便宜的可选打磨。
- 审计把 107 条标成 should-fix/blocker，但其中相当一部分是"旧版有"的惯性：直切命令的文本形式、shell 直通、布局管理器、按角色的 token 分解、成本预测、 impersonation 编辑等。这些在删除旧 TUI 的 release note 里列为**有意放弃**。
- 真正的硬伤集中在五处：**安全**（IM 远程提权、PermissionMode 还原、API key 脱敏）、**数据丢失**（排队提示词、任务板、cron 绑定、SIGHUP 清理）、**日常盲区**（实时工具输出、通知、自定义命令、`/clear`/`/regen` 语义）、**多席位协作**（LAN chat 收件箱与审批、A2A introspector 8 面）、**连接管理**（密钥轮换、MCP OAuth、微信扫码）。
- 删除旧 TUI 前的最小集合：B1-B4（解耦，S6#87 即 B3）+ 全部 P0（4 条）+ 全部 P1（43 条）= **51 条**（去重后约 25 个改动，拆成 11 个 PR，见 §4）。S4#2（QQ 向导）已由 #6169 解决，不计。P2/P3 在删除后按域排期。

| 处置 | 条数 |
|---|---|
| P0 安全/数据丢失 | 4 |
| P1 删前必补 | 43 |
| P2 应补 | 64 |
| P3 可选打磨 | 33 |
| 需拍板 | 5 |
| 噪音 | 43 |
| 已拆除/随决定拆除 | 6 |

## 2. 逐条处置

### 安全与数据丢失（删前必补 P0/P1）
| 条目 | 处置 | 理由 |
|---|---|---|
| `S3#21` `S4#28` `F6` | ✅ 已补（#6181） | IM 远程 `/mode bypass` 无门禁：任何已绑定的 IM 用户可零确认提权（#2185 的保护在 tui2 失效）。 |
| `S3#22` | ✅ 已补（#6181） | IM 远程斜杠命令无回执、`/quit` 能远程退出 TUI；`/listim /muteim /muteall /muteself` 缺。与 S3#21 同一处接线（IM 命令注册表 + 门禁 + 回执）一起补。 |
| `S2#86` | ✅ 已补（#6181） | 会话保存的 PermissionMode 不随恢复还原：supervised 会话在 `--bypass` 进程里恢复成 bypass。 |
| `S1#69` | ✅ 已补（#6181） | provider 错误未脱敏直接进 transcript 与会话导出（API key 泄漏到磁盘）；同时丢掉了 401/403/404/429 的 i18n 友好提示。 |
| `F5` `S3#3` | ✅ 已补（#6181） | "始终允许"不持久化：旧版 `a` 生成命令前缀规则写入 rules.json；tui2 的 `a` 仅会话级、`p` 是内存 map 但 UI 标 "project"，重启即丢。需要 SaveRules + 前缀规则，并让 UI 如实标注作用域。 |
| `S1#72` | ✅ 已补（#6194, #6197） | 取消运行时排队的提示词（含图片）被丢弃——用户敲的后续内容消失。 |
| `S2#91` `S3#38` `S2#90` | ✅ 已补（#6188） | 任务板不随会话持久化/恢复，重启或切会话即丢；恢复时缺 env 指纹对账（branch/HEAD/dirty）提示。 |
| `S2#104` `S6#35` | ✅ 已补（#6191） | cron 调度器只绑定启动时的会话：切会话后 cron_create/list 落在旧会话的 store，任务"消失"或继续为旧会话触发。 |
| `S6#75` `S2#109` | ✅ 已补（#6191） | SIGHUP 不优雅退出：关终端后锁文件/端口文件不释放、journal 页脚标成 crashed。 |
| `S1#79` `S2#29` | ✅ 已补（#6183） | 手动 `/compact` 不触发 `pre_compact`/`compaction` hooks（trigger=manual）——用户配置的脚本静默失效。 |
| `S1#34` `F2` | ✅ 已补（#6194） | 空 composer + Enter 不发送已粘贴的图片——纯图片提交静默无效。一行判断的修复。 |
| `S4#40` | ✅ 已补（#6208） | 重复 `/share` 会新建 relay 会话把手机踢掉，而不是刷新邀请。 |
| `S4#21` | ✅ 已补（#6208, #6214） | IM 编辑改 token 后运行中的适配器不重启（旧 goroutine 继续跑）；`env.*` 键不能编辑。保存后先停再启。 |
| `S2#88` | ✅ 已补（#6191） | 崩溃恢复 / 续跑提示缺失，且 tui2 的 resume 不调用 CheckCrashRecovery——这正是 #6179 保留的崩溃重放保护在 tui2 下不播种的原因。 |
| `S2#99` `S6#70` | ✅ 已补（#6191） | 退出不清理空会话：空会话堆积成孤儿（daemon 路径仍清理）。 |
| `S6#64` | ✅ 已补（#6194） | `runtime` 工具在 tui2 下拿不到实时 provider（session id / mode / vendor / mobile 状态）——模型据此推理会出错。 |
| `S1#29` | ✅ 已补（#6194） | 剪贴板图片不落临时文件，提示词里的 "[Attached image path(s)]" 指向不存在的路径；无视觉端点时模型按路径读图会失败。 |
| `S6#20` `S6#73` | ✅ 已补（#6191） | 退出不 `CloseAll` ACP 子进程、不解绑 IM 适配器——进程退出才回收。 |

### 日常可感知的体验回退（删前补 P1）
| 条目 | 处置 | 理由 |
|---|---|---|
| `S1#39` `S6#46` | ✅ 已补（#6199, #6206, #6209, #6211） | 长命令没有实时输出，2 分钟的命令跑完才可见。日常最大的一项回退。 |
| `S1#67` `S1#68` `S3#15` `S6#59` `F9` | ✅ 已补（#6196 通知；统一收件箱 #6218） | 完成铃声/桌面通知与"需要输入"延迟响铃从不触发——`/notify` 的配置界面是死的。 |
| `S1#49` `S6#45` | ✅ 已补（#6199） | 自动验证（auto-verify）仍运行但无进度行和 ✅/❌ 结果证据行。 |
| `S1#86` `S2#76` `S2#108` `F1` | ✅ 已补（#6184） | 自定义斜杠命令 `.ggcode/commands/*.md` 在 tui2 直接 `Unknown command`（文档化的功能整体失效），含补全与 2s 热重载。 |
| `S6#65` | ✅ 已补（#6184） | 命令/技能 2s 热重载没了：新建或编辑的技能/命令要重启才可见。随 F1 一起做。 |
| `S1#24` `S2#7` | ✅ 已补（#6183） | `/clear`（Ctrl+L）只清屏：模型仍带着旧上下文而屏幕看起来是空的。改为开新会话（或至少明确提示用 `/new`）。 |
| `S1#62` `S2#50` | ✅ 已补（#6183） | `/regen` 是 `/retry` 别名：旧答案留在上下文里再跑一遍。应是丢弃上一条 assistant 后重跑。 |
| `S1#45` | ✅ 已补（#6194） | Anthropic `__redacted_thinking__` 占位符被原样渲染成 THINKING 行。 |
| `S4#33` | ✅ 已补（#6185, #6218） | LAN chat 入站消息在 transcript 里不可见、无未读计数——LAN 协作用户的消息被静默吞掉（本机 33 席位的环境里是日常路径）。 |
| `S4#35` `F7` | ✅ 已补（#6185, #6218） | LAN chat 对端 agent 的 DM 审批弹窗未注册 onApprovalReq，待审请求在 hub 侧超时。 |
| `S6#23` | P1 删前必补 | A2A introspector 8 面只剩 3：对端看不到本席位的 status/schedule/activity/conversation/env，inflight 缺主代理 CurrentTool 优先级。**done #6212**（v1.3.311）：TUI 运行时在 swarm 就绪后装齐 8 面，manager 为 nil 时空面不 panic。 |
| `S5#65` `S5#66` | ✅ 已补（#6183, #6190, #6235, #6252） | `/lang` 设置保存后不生效：shell 只认 zh/en（`zh-CN` 被渲染成英文，首次运行向导恰恰存的是 `zh-CN`），其他语言码被静默当成英文。SetLanguage 归一化 `zh*` 别名并在设置保存后调用，向导语言列表与 shell 能渲染的对齐（复审补充，约 15 行）。 |
| `S1#85` `S5#30` | ✅ 已补（#6183） | `/skill suggest\|accept` 缺：反思流水线记录的技能建议无处列出/接受（依赖 B1 把反思流水线迁到 agentruntime）。 |

### 应补（P2，可在删除旧 TUI 后排期）
| 条目 | 处置 | 理由 |
|---|---|---|
| `S3#57` | ✅ 已补（#6235） | 审批对话框（标题 / “Allow %s to run?” / 风险行 / 四个操作行 / 页脚 / toast / 状态前缀）、确认对话框（删除会话、init 提示、IM 配对、更新审查）、ask_user 按钮、HOME 警告与 imConfirmDialog 的 Cancel 全部过 `trUI`（+88 键，含 zh）；composer 占位 / 侧栏提示 / 命令面板标题也进目录。zh 用户不再看到混合语言的按钮。 |
| `S5#10` `S2#24` `S5#37` `F3` | ✅ 已补（#6222） | provider/密钥/base URL/自定义模型的 TUI 内编辑：密钥轮换与增删 endpoint 没有任何 TUI 路径。做一张 tui2 原生的"连接与密钥"设置页即可；5 步新 vendor 向导（S5#38/S5#39）按需。 |
| `S5#38` `S5#39` `S5#35` | ✅ 已补（#6222，单表单覆盖向导字段） | 新 vendor / 新 endpoint 向导；context window 与 max tokens 可编辑并持久化。 |
| `S5#34` `S5#53` | P2 应补 | `/model` 无 DiscoverModels：配置里没有的模型不可见（onboarding 的模型步骤同样只列预设）。 |
| `S5#23` `S5#20` `S5#21` `F4` | ✅ 已补（#6224） | MCP OAuth（DCR / device-code 横幅 / 浏览器回调 / 健康轮询）与 reset auth / uninstall：OAuth 保护的 MCP 服务器在默认 TUI 里无法认证。**done #6224**：`/mcp` 面板对 `OAuthRequired` 的服务器显示 device-code 横幅（用户码 / 验证链接 / 剩余时间），`l` 登录（DCR → device-code，无 device 端点回退浏览器授权码；关闭面板即取消），`c` 复制、`o` 开浏览器，`a` reset auth（确认）、`x` uninstall（确认，连带凭据）；host 侧 `cmd/ggcode/tui2_mcp_oauth.go` 编排并映射错误，响应体 / token 不进 UI；与旧 TUI 的差别：不自动起登录（横幅提示按 `l`）。 |
| `S2#2` `S2#3` `S2#102` `S5#3` | P2 应补 | 会话列表封顶 50、`/resume <id\|前缀\|标题>` 参数被忽略、无 "all workspaces"——老会话不可达。 |
| `S2#10` `S5#24` | P2 应补 | `/mcp answers\|answer\|discard`：Esc 推迟的 MCP 提问无法再回答，流程卡死。 |
| `S2#11` `S5#7` | P2 应补 | `/memory clear\|forget\|restore\|forgotten`：自动记忆的纠错面缺失。 |
| `S5#27` | P2 应补 | 技能 enable/disable（持久化）缺——控制提示词体积的手段。 |
| `S3#47` | P2 应补 | `/hooks` 只读，无 add/edit/delete/toggle；目前只能手改 ggcode.yaml。 |
| `S2#68` | P2 应补 | `/pin <text>` 跨压缩钉住上下文：ContextManager().Pinned() API 在，tui2 的 `/pin` 是会话钉住（重名）。 |
| `S2#66` | P2 应补 | `/guidance` 同名不同义：tui2 应对齐 #6179 之后的"统计 + suppress\|reset <tag>"。 |
| `S2#54` | ✅ 已补（#6356：rewind 提示列出回滚的文件，去重、≤20 行，并使 agent 的工具缓存失效） | `/rewind [N]` 后模型不知道哪些文件被回退了（旧版注入 "[rewind memory]" 消息），可能重做已撤销的工作。 |
| `S2#89` `S2#83` | ✅ 已补（#6354；摘要行含标题 / 条数 / 最后活动 / 最后回复首行，tokens 与触碰文件未含） | 恢复会话的摘要行（标题 / N 条消息 / tokens / 触碰文件 / 最后一条预览）与恢复失败回退提示。 |
| `S2#122` | P2 应补 | 上/下翻历史会把自动注入的 "[…]" 提示词也翻出来。 |
| `S1#93` `S4#55` `S6#58` `S3#16` | ✅ 已补（#6215） | OSC 7501 / 终端进度序列从不发射，`statusline.osc_7501` 配置静默失效。实现很便宜（状态变化时写一段转义序列）；否则删配置键与文档。 |
| `S1#94` | ✅ 已补（#6215） | `statusline.command` 用户脚本（Claude Code 兼容，有独立文档）从未被读取。便宜；否则删配置键与文档。 |
| `S3#54` `S4#48` `S6#50` | **done（#6233）** | WebUI 不显示排队中的提示词——已补：tui2 宿主把 Shell 的排队提示词经 `SetQueueSnapshotFn`（`GET /api/chat/queue` 快照）与 `SetQueueEventSink(srv.EmitQueueEvent)`（append / dequeue / clear 事件）喂给 WebUI，浏览器窄条列出最近 5 条并与终端头部实时一致；隐藏的 cron 提示词不计入、不显示（终端头部计数含它们，文档 `docs/guide/webui.md` 说明差异）。 |
| `S4#43` `S4#54` | **done（#6233）** | 移动端投影——已补：手机加入空 relay 房间时只回放最新 ≤200 条 / ≤256 KiB 的投影（`tunnel.replayTail`：tool_result 去正文、tool_call 参数截 200 字符），tui2 分享再以终端 transcript 尾部（`Shell.TranscriptTail`）作快照 History 种子；子代理 / 队友活动镜像到手机（spawn / 状态 / 文本 / reasoning / tool_call，完成只发 ≤240 字符单行摘要，结果体不上行）；系统行（`/model switched`、`session switched`、分享链接）推到手机，`auth_ticket` / `renew_token` / `kx_pub` / `#token` 一律脱敏为 `<redacted>`。 |
| `S4#18` `S4#19` | P2 应补 | IM 输出模式 verbose/quiet/summary 切换与 mute-all/disable-all 批量操作。 **done（#6217）**（v1.3.311）：`/im` 面板 `o` / `O` 切换全局 / 适配器自己的 `output_mode`（运行时按适配器过滤投递，微信默认 summary，旧版单模式门控改为带模式掩码）；`M` / `U` / `D` / `E` 批量静音 / 取消静音 / 禁用 / 启用（M、D 先确认；只持久化有绑定的适配器，一次 Save）。 |
| `S4#56` `S2#34` `S6#74` | P2 应补 | tmux：只保留 `/tmux enter\|attach`（exec 进 tmux 并恢复）这一 handoff；布局管理器、Ctrl+X 菜单、`GGCODE_TMUX_SETUP_LAYOUT` 不迁（S2#34 是 S4#56 的跨片重复）。 |
| `S4#22` | P2 应补 | 配对被拒时 IM 对端收不到任何反馈（旧版在频道回复 rejected）。 **done（#6217）**（v1.3.311）：`RejectPendingPairing` 自己把拒绝回执发到对端频道（en / zh；达三次后为黑名单文案），与旧版一致。 |
| `S4#34` `S4#38` | ✅ 已补（#6219） | LAN 回执 / 加入离开通知不可见；对端看不到本席位的模型与配额/鉴权健康状态。 |
| `S4#36` `S5#45` | P2 应补 | `/chat` 只剩只读报告：缺在线列表、可滚动历史、输入行、@mention 补全的交互面板。 |
| `S1#58` | ✅ 已补（#6353） | 端点无视觉时本轮切换到视觉模型（`agentruntime.VisionTurnModel` 已有，只有 daemon 路径接了，tui2_open 未接）。 |
| `S4#9` | P2 应补 | Nostr 向导只填名字时不生成密钥/默认 relay，表单提示是假的。 **done（#6221）**（v1.3.311）：`/nostr` 表单空白私钥即生成（hex 持久化到 `extra.private_key`），已填写的私钥先经 `ValidateNostrPrivateKey` 校验，空白 relays 写入默认三件套（`relay.damus.io` / `nos.lol` / `relay.nostr.band`）；保存后以 "Nostr — Public Key" 对话框展示 npub 二维码（编码 `nostr:npub`），状态行与 toast 一次性给出 nsec（"已为 %s 生成密钥 — 请保存此 nsec: %s"），nsec 不进 transcript；适配器发布 ContactURI，`q` 可随时看联系二维码；既有无密钥适配器可用 "生成 Nostr 密钥" 动作补生成并重启。 |
| `S4#10` | P2 应补 | Signal 向导缺 signal-cli REST 守护进程检查/安装步骤。 **done（#6225）**（发布说明见 PR 正文，合并入统一发布说明）：`/signal` 表单内置 "signal-cli Daemon" 状态行（检查中 / ✓ signal-cli-rest-api 可达 / ✕ 不可达 + 安装提示 / 正在安装 / 未在 PATH 中找到 docker），打开表单即对输入的 `base_url` 探测（`GET /v1/about`，3 s，UI 线程外），`r` 重新检查，`d` 通过 Docker 安装（仅当 PATH 上有 docker 才提供；命令 `docker run -d --name signal-cli-rest-api -p 8080:8080 -v signal-cli-config:/home/.local/share/signal-cli/ bbernhard/signal-cli-rest-api:latest`，120 s，完成后重新探测），守护进程状态不阻塞保存；中英文案沿用旧 TUI（"signal-cli 守护进程" / "检查中..." / "按 d 通过 Docker 安装，按 r 重新检查"）。 |
| `S4#12` `S4#14` | P2 应补 | 微信扫码登录（iLink 二维码 + 轮询）缺，只能手填 bot_token——对中文用户是硬门槛；WhatsApp 向导缺（`/whatsapp` 落到未过滤的 `/im`，im_platforms.go 无 spec，复审补充）。 **done（#6221）**（v1.3.311）：`/wechat` `a`（"扫码登录"）向 iLink 请求登录二维码并每 1.5 s 轮询，scanned 原地更新状态行（"已扫码！等待确认中..."），confirmed 保存 bot_token（无适配器时创建 `wechat` / `wechat-N` 并启动；"微信机器人授权成功！（name）"），其它状态提示 "扫码授权已结束（%s）。按 'a' 重新开始。"，连续 8 次轮询失败或关闭对话框即停；im_platforms.go 新增 whatsapp spec（仅名称即可创建，store_dir / proxy 可选），`/whatsapp`、`/wa` 落到按平台过滤的面板，保存后自动打开运行中适配器给出的登录二维码（"适配器 %q 已创建 — 扫码配对"，未就绪时重试数秒）。 |
| `S4#16` `F8` | ✅ 已补（#6240） | PrivateClaw `/pc` 会话管理（list/create/QR/renew/close/bind）在 tui2 零实现；PARITY_AUDIT 的 "superseded-by /im" 不成立。**done（#6240）**：tui2 原生 `/pc`（`/privateclaw`）面板——会话列表（状态/模式/参与者/过期/绑定）、`n` 新建（标签 + 群组开关表单）、`q` 邀请二维码（链接只出现在二维码对话框，不进列表/toast/日志）、`R` 续期、`x` 关闭（确认；关闭后自动解绑工作区）、`enter` 绑定/解绑、`r` 刷新；relay 调用全部在 UI 线程外，host 侧修正旧版"已配置适配器但未绑定 → 启动失败"的缺口；host 测试用本地假 relay，pty 真路径跑真客户端。 |
| `S5#12` | P2 应补 | LSP 状态（ready/unavailable + 安装）从 TUI 消失。 |
| `S5#40` `S5#41` | P2 应补 | Copilot device login（含 enterprise URL）与 Claude OAuth login/logout 无 TUI 路径。 |
| `S6#37` | ✅ 已补（#6215）；接线在 #6215 ~ #6229 之间失效，已修复 | `watch:` 文件监听触发器静默不工作（配置存在、文档存在）。接线便宜（复用 cron emit）；否则删配置与文档。**修复注记**：#6215 把触发器绑到 `scheduler.Emit`，但 tui2 的会话 scheduler 以 nil enqueue 构造（`tui2_open.go` `NewSessionCronScheduler(..., nil)` → `cron.NewScheduler` 换成 no-op），且只安装了 `SetEnqueueMeta`（仅 cron 任务路径使用），`Emit` 恒为 no-op——`watch:` 在 tui2 里从未投递过；现有测试注入了真实闭包所以一直绿。#6229 用 `installOpenTUICronEnqueue` 同时安装 meta 与普通 enqueue（→ `sh.SubmitCron`），并以生产构造路径端到端钉住。 |
| `S6#44` | ✅ 已补（#6300 复审修复；`cmd/ggcode/tui2_runtime_test.go:680` 钉住） | skill fork 子代理的花费不计入会话用量/预算。 |
| `S6#60` `S1#82` `S2#114` `S2#115` | ✅ 已补（#6354：启动后一次检查 + 系统行提示，无侧栏常驻；`GGCODE_NO_UPDATE_CHECK` 可关） | 更新检查：tui2 目前只有手动 `/update`；补启动时一次检查 + 侧栏"有更新"，不做每小时轮询与多安装提示（S2#114/S2#115 是其子项，不单独计）。 |
| `S1#75` | P2 应补 | 会话成本（$USD）在 composer 提示与侧栏的常驻显示没了，只剩按需 `/cost`。 |
| `S3#40` | P3 可选打磨 | todo 活动分组 / 侧栏在首个 todo 出现时自动展开：可选打磨。 |

### 可选打磨（P3：便宜就顺手做，不做也不影响迁移）
| 条目 | 处置 | 理由 |
|---|---|---|
| `S1#87` `S2#77` | ✅ 已补（#6356） | 未知命令的 "Did you mean /xxx?"——20 行代码，提升可发现性。 |
| `S2#78` `S2#79` | P3 可选打磨 | 补全：参数占位提示（`/model <model-name>`）、描述排序。 |
| `S1#96` | P3 可选打磨 | 状态栏信息密度：运行计时、当前工具 + 参数、排队数、todo 焦点、tokens/s——放进 tui2 原生状态栏设计里一起做。 |
| `S2#103` `S5#11` `S5#42` | P3 可选打磨 | 会话详情/状态面板的元数据行（vendor/endpoint 显示名、标签、凭据状态）。 |
| `S3#43` | P3 可选打磨 | `/cron pauseall\|resumeall`。 |
| `S4#41` | 部分已补（#6354：Mobile connected 已补；二维码自动关闭未做） | "Mobile connected" 通知、二维码自动关闭。 |
| `S5#51` `S5#52` | P3 可选打磨 | onboarding 的 vendor 过滤 + Custom 行、API key 必填校验。 |
| `S6#49` `S6#51` | P3 可选打磨 | WebUI A2A 发现面板、usage/tags 面板数据。 |
| `S3#33` | P3 可选打磨 | plan mode 进入/退出的提示行。 |
| `S2#12` | P3 可选打磨 | `/undo` 后失效 speculator/tool-memo 缓存（未验证影响）。 |
| `S2#85` | ✅ 已补（#6354） | 恢复超大会话时的截断提示（未验证 tui2 路径是否已截断）。 |
| `S2#130` | P3 可选打磨 | tmux `enter` exec on exit：审计未评估，实现 `/tmux enter` 时顺带验证。 |
| `S2#4` `S2#5` `S5#14` `S5#15` | ✅ 已补（#6356：含子串直切；无匹配时预过滤选择器） | `/model <name>`、`/provider <vendor>` 带参数时参数被静默丢弃（只开选择器）：按精确/前缀解析并切换，否则把参数预填进选择器（复审补充，约 20 行）。 |
| `S2#75` | P3 可选打磨 | 迁移前 `/instructions put` 写入的 keyed instruction 在 tui2 无处移除：给上下文面板加 remove，或随旧 TUI 一起退役并在 release note 说明（复审补充）。 |
| `S2#117` | ✅ 已补（#6351：home shell 注入 Requester，`cmd/ggcode/tui2_restart.go`） | `restart` 工具在 tui2 下 Requester 为 nil（模型重建二进制后调用得到 'not available in this host'）：注入 Requester 或从 tui2 注册表隐藏（复审补充）。 |
| `S3#6` `S1#89` | P3 可选打磨 | 审批挂起时排队后续提示词：S3#6 与 S1#89 是同一行为的跨片重复，草稿暂存一半已被 S3#5 取代。 |
| `S6#24` | P3 可选打磨 | 远端 A2A 任务的生命周期事件行（任务仍执行，只缺反馈）。 |
| `S2#105` `S6#66` | P3 可选打磨 | 代码索引启动预热与进度提示（首次 `@` 搜索等待）。 |
| `S1#56` | ✅ 已补（#6356） | `@file` 展开失败时 pending 图片应恢复（边缘情况）。 |
| `S1#66` `S2#95` | P3 可选打磨 | 会话标题自动生成/二次精修（当前首行 48 字符标题对 /resume 够用）。 |

### 噪音（不补：对迁移用户几乎零价值，或旧实现本身是妥协）
| 条目 | 处置 | 理由 |
|---|---|---|
| `S1#5` `S2#124` | 噪音 | 空 composer 按 Up 取回最后一条排队提示词——已有 Ctrl+R 历史与草稿持久化。 |
| `S1#13` | 噪音 | Esc Esc 触发 /undo 的手势；命令与键位仍在。 |
| `S1#19` `S2#69` | 噪音 | Ctrl+O 输出风格循环 / `/style` 子命令：tui2 保留 `/style` 即可。 |
| `S1#21` | 噪音 | Ctrl+T 切换 global/instance 保存作用域：tui2 设置页没有 instance 概念。 |
| `S1#32` | 噪音 | 粘贴 >100KB 的提醒。 |
| `S1#57` | 噪音 | URL 自动抓取并附加 UNTRUSTED 警告：tui2 由模型调用 web_fetch，少一次工具往返不值得一条启发式。 |
| `S1#70` | 噪音 | blind-spot 错误的开文件日志提示——旧版也只是一条提示。 |
| `S1#76` `S1#77` `S1#78` `S2#74` | 噪音 | 上下文条的阈值/预警文案、pre-compact 进度、按角色的 token 分解与 provenance：tui2 已有 meter 与 `/inspector`，不再复刻。 |
| `S1#80` | 已拆除/随决定拆除 | 主动 context-window 探测已随 #6179 删除；模型切换后 relay 目录刷新可并入 `/model` 发现（S5#34）。 |
| `S1#22` | 噪音 | Ctrl+X tmux 菜单与 `GGCODE_TMUX_SETUP_LAYOUT` 启动布局：不迁（`/tmux enter\|attach` 见 P2）。复审纠正。 |
| `S1#99` | 噪音 | tmux 命令面板（side pane tail 工具日志）。 |
| `S1#100` `S5#63` `S5#64` | ✅ L1 #6235 + L2 #6252 已补 | zh-TW / ja / ko 以**完整**目录恢复（974 键，与 `zhUIStrings` 键集 / 占位符对齐，`TestCatalogKeyParity`），`/lang` 接受并持久化规范码（zh-hk/zh-mo/tw → zh-TW）。旧目录未导入（只有 434-458/1292 键，是半翻译界面）：目录由一次性 LLM 翻译生成并经交叉校对。es/fr/de/ru/pt/vi 以完整目录恢复（L2 #6252：i18n_es/fr/de/ru/pt/vi.go，1046 键，`TestCatalogKeyParity`；`/lang` 与设置表单接受 6 个代码及别名，pt-br/pt-pt → pt；“coming in the next release” 行删除）。 |
| `S2#6` `S5#44` | 噪音 | `/impersonate` 的预设/版本/自定义 header 编辑：tui2 明确不激活 impersonation header，属于开发调试特性；保留配置级能力即可。 |
| `S2#13` | 噪音 | `/files` 列出 agent 改过的文件——命令名已被复用。 |
| `S2#21` `S5#4` | 噪音 | `/export <id>` 导出任意会话：当前会话可导出到剪贴板。 |
| `S2#23` | 噪音 | `/bug` 报告。 |
| `S2#26` | 噪音 | `/rules` 列出 ratchet 规则（只读可见性）。 |
| `S2#30` `S5#8` | 噪音 | `/todo clear` / todos 面板 `c` 删 todo 文件。 |
| `S2#39` `S3#45` `S5#47` `S5#48` | 噪音 | `/stream config` 目标增删改与命名目标启停：RTMP 推流目标继续在 ggcode.yaml 里改。 |
| `S2#45` | 顺手已补（#6356：`/debug export [category]` 按 debug ring 分类导出） | `/debug export` 文件导出（模型侧有 debug_log export）。 |
| `S2#73` | 噪音 | `/forecast` 成本预测：旧版也未文档化，删掉 tui2 的桩。 |
| `S3#10` | 噪音 | bypass 模式下罕见提示的红色标题。 |
| `S4#20` | 噪音 | 多实例自动 mute 的可见性提示——核心保护仍在。 |
| `S4#27` `S4#51` `S4#52` `S4#53` | 噪音 | `$cmd`/`!cmd` shell 直通（本来就是 opt-in 且少用）及其到隧道/WebUI 的镜像、完成后的自动续跑。 |
| `S4#26` | 噪音 | IM emit 格式化的 partial 差异（按输出模式的状态行）。 |
| `S5#54` | 噪音 | 首次运行向导的 A2A 开关：A2A 本来就默认开启（`cfg.A2A.Disabled` 零值 false，服务对所有前端启动，旧向导只是显式写 false）；Knight 开关随 Knight 拆除。复审纠正。 |
| `S5#26` | 噪音 | 技能目录的分组/分页展示（Bundled/Project/User/Plugin…）——列表可用即可。 |
| `S5#60` | 噪音 | onboarding 的 `s` 跳过键。 |
| `S6#63` | 噪音 | config 热重载的 UI 通知（探测重启已删；providerChanged 的表头刷新可顺手）。语言相关的 S5#65 已升为 P1。 |
| `S6#78` `S6#82` | 噪音 | stdout 健康监控 / 启动 trace marks（开发诊断）。 |
| `S6#38` | 已接线（D5 #6239） | Intentions 引擎（#5260，有 ADR 与文档）：`intention` 工具（单个工具，非 `intention_*`）此前不在 tui2 注册表，已存意图静默失效。已镜像 daemon.go 的 store + engine + RegisterIntentionTools 接入 `runOpenTUI`；触发提示词经 `sh.SubmitCronJob`（带 `Origin: intention` 的 turn info）进入会话——同 cron 轮次路径（"[intention] firing" 系统行、失败入收件箱为 "Intention <id> failed"、忙时静默排队）；不用调度器的 `Emit`：它是 daemon/wailskit 的签名（不带 turn info），tui2 下 `installOpenTUICronEnqueue` 紧在接线前安装 enqueue 后 `Emit` 已能投递（丢提示词的是 nil-enqueue 时的 `Emit`，#6229），而 `SubmitCronJob` 是显式、不依赖 enqueue 的路径，且能附上意图的 turn info；空 store 零提示词、零文件。 |
| `S6#39` | 已拆除（D5 #6239） | idle maintenance / consolidation（"Sleep-Time Compute"，`cfg.idle`）：空闲时自动压缩/整理会消耗 token。不迁：`cfg.idle`/`IdleConfig`、daemon 接线（ApplyIdleMaintenance/AttachIdleConsolidation）、`IdleMaintainer` 及其测试、configuration.md 与 example.yaml 条目在同一 commit 删除；含 `idle:` 的配置加载时 stderr 警告 + 启动提示“已忽略，请删除”（与本轮"静默花费的启发式一律拆除"一致）。 |

### 随 Knight 整体拆除（用户决定）
| 条目 | 处置 | 理由 |
|---|---|---|
| `S2#33` `S3#49` `S3#50` `S3#51` `S6#48` | 已拆除/随决定拆除 | `/knight` 子命令、Knight 面板/审批链、运行时可见性、WebUI Knight 面板：Knight 功能整体拆除，移除所有接线（独立 PR）。 |

## 3. tui2 侧的体验提升（不只是追平）

分诊只回答"补不补"；这一节回答"既然 go-opentui 完全自主可控，迁移后的体验能不能比旧版更好"。按价值排序，每项标明它吸收了哪些 KEEP 条目与由哪个 Phase 1 PR 交付其中的 P0/P1 部分，S/M/L 是在 tui2 现有结构上的大致体量。

| # | 提升项 | 用户得到什么 | 覆盖的条目 | 其中 P0/P1 由谁交付 | 体量 |
|---|---|---|---|---|---|
| U1 | **运行中工具的实时输出**：每个工具行边跑边流式显示，follow/暂停、展开折叠、跳到侧栏全屏、行内中止；验证（auto-verify）的进度行与 ✅/❌ 证据行同管线 | 长命令不再"黑盒两分钟"；失败的命令一眼看到 tail | S1#39 S6#46 S1#49 S6#45 S1#45 | PR-R1（流式）/ PR-R2（redacted-thinking）/ PR-R1b（follow/暂停、全量输出面板、行内中止） | M |
| U2 | **统一待处理收件箱**（✅ #6218；`S4#34` 对端健康 → #6219 ✅）：审批 / ask_user / LAN DM 审批 / cron 结果 / 子代理完成，汇成一个按优先级排序的收件箱，状态栏未读角标 + 完成铃声与桌面通知 + `input_bell_delay` 后的"需要输入"通知 + IM/移动端推送同一事件源 | 离开终端也不会错过阻塞点；回来一眼看到所有等待自己的事 | F9 S1#67 S1#68 S3#15 F7 S4#33 S4#34 | PR-N（通知）/ PR-L1（LAN 审批与收件箱） | M |
| U3 | **会话连续性卡片**：恢复会话时的"欢迎回来"卡片（标题 / 消息数 / tokens / 触碰文件 / 最后一条预览 / 分支-HEAD-dirty 指纹对账 / 任务板 / 崩溃窗口提示） | 切会话与重启不再丢任务板与上下文；崩溃恢复真正生效（并给 #6179 的重放保护播种） | S2#88 S2#89 S2#90 S2#91 S3#38 S2#83 | PR-K1 | M |
| U4 | **权限透明化**：`/permissions` 面板展示当前模式、已持久化的前缀规则、会话级/项目级作用域如实标注；`a` 生成可编辑的前缀规则并 SaveRules；恢复会话还原模式；审批对话框全部过 i18n catalog | "始终允许"真的持久；不会再出现 supervised 会话恢复成 bypass | F5 S3#3 S2#86 S3#57 | PR-S | S |
| U5 | **连接与密钥设置页**（F3 → #6222 ✅ `/connect`；F4 MCP OAuth → #6224 ✅）：vendor/endpoint 的 key、base URL、自定义模型、context window / max tokens 可编辑，`DiscoverModels` 列出端点真实模型，OAuth 登录（Copilot device / Claude / MCP DCR + device-code 横幅），reset auth / uninstall，保存即同步 provider 并脱敏显示 | 轮换密钥、加端点、登 OAuth 不用回 shell 重跑 onboard | F3 F4 S5#10 S2#24 S5#37 S5#38 S5#39 S5#35 S5#34 S5#53 S5#40 S5#41 S5#20 S5#21 | PR-A（F3，#6222）/ PR-B（F4，#6224） | L || U6 | **多席位工作台**（对端健康 S4#34 S4#38 → #6219 ✅）：LAN chat 收件箱（入站消息进 transcript、未读、回执、@mention 补全）+ 可交互 `/chat` 面板 + 对端 DM 审批弹窗 + 对端健康（模型/配额/鉴权）；`/peers` 面板承载 A2A introspector 的 8 个面（status / inflight / conversation / activity / children / schedule / env / plan，带游标翻页） | 一个终端里看懂并操作整个局域网机队 | S4#33 S4#35 F7 S4#36 S5#45 S4#34 S4#38 S6#23 S4#22 | PR-L1（LAN 入站 + 审批）/ PR-L2（introspector 8 面）；其余 Phase 2 | L |
| U7 | **命令与技能热层**：`.ggcode/commands` 自定义命令（$DIR/$ARGS、补全、2s 热重载、用量记录）+ "Did you mean" + 参数占位提示 + Ctrl+P 面板同时搜内置/自定义命令与会话 | 项目命令即写即用，不用重启 | F1 S1#86 S2#76 S2#108 S6#65 S1#87 S2#77 S2#78 S2#79 | PR-C1 | M |
| U8 | **渲染与反馈打磨**：`__redacted_thinking__` 过滤、provider 错误走 i18n 友好映射并脱敏、状态栏加运行计时 / 当前工具 / 排队数 / tokens/s、composer 与侧栏常驻成本、会话标题二次精修、`/clear` 改为开新会话、`/regen` 丢弃上一条 assistant、`/lang` 保存即生效 | 日常可感知的"更顺" | S1#45 S1#69 S1#96 S1#75 S1#66 S2#95 S1#24 S2#7 S1#62 S2#50 S5#65 S5#66 | PR-S（S1#69）/ PR-C2（/clear /regen S5#65 S5#66）/ PR-R2（S1#45） | S |
| U9 | **IM 远程面**：远程命令走 IM 注册表 + `im.remote_dangerous_commands` 门禁 + 频道回执；`/quit` 不可远程；编辑即重启适配器；微信扫码登录、Nostr 密钥生成、WhatsApp 向导 | 手机上遥控既安全又有反馈 | F6 S3#21 S4#28 S3#22 S4#18 S4#19 S4#21 S4#22 S4#12 S4#14 S4#9 S4#10 | PR-S（门禁 + 回执）/ PR-IM（适配器重启）/（#6217：S4#18 输出模式 o/O + 适配器 output_mode、S4#19 mute-all / disable-all、S4#22 配对拒绝回执）/（#6221：S4#12 微信扫码登录 a 键、S4#14 WhatsApp 名称即建 + 自动登录二维码、S4#9 Nostr 空白密钥即生成）；（#6225：S4#10 Signal 守护进程检查/安装 d/r，发布说明见 PR 正文）；U9 全部完成 | M |
| U10 | **多表面一致**：排队提示词镜像到 WebUI/手机；子代理/队友活动投影；手机加入时历史回放；`/share` 刷新邀请不换会话；系统行推到手机 | 手机与浏览器不再是二等公民 | S3#54 S4#48 S6#50 S4#43 S4#40 S4#54 | PR-IM（S4#40，relay 侧 `agentruntime/tunnel_host.go`）；D4 U10 多表面一致 → #6233（S3#54 S4#48 S6#50 S4#43 S4#54：排队镜像到 WebUI、子代理/队友投影、手机加入时有界回放 + transcript 种子、系统行推到手机；见 §6） | M |
| U11 | **终端与进程礼仪**：OSC 7501 / 进度序列、`statusline.command` 脚本（或删除这两个配置键与文档）、SIGHUP 优雅退出、ACP `CloseAll`、退出清理空会话与 IM 绑定、cron 随会话重绑、手动 `/compact` 触发 hooks、`watch:` 触发器接线 | 关终端不留脏状态；配置不再静默失效 | S1#93 S4#55 S6#58 S3#16 S1#94 S6#75 S2#109 S6#20 S6#73 S2#99 S6#70 S2#104 S6#35 S1#79 S2#29 S6#37 | PR-K2（SIGHUP / 退出清理 / cron 重绑）/ PR-C2（compact hooks）/ #6215（statusline.command / OSC 7501 / watch: 触发器，v1.3.311） | S |
| U12 | **P2/P3 池**：`/mcp answers`、`/memory` 纠错面、技能 enable/disable、`/hooks` 编辑器、`/pin` 上下文钉住、`/guidance` 对齐、`/rewind` 记忆注入、历史过滤、LSP 状态与安装、A2A 事件行、skill-fork 用量、启动时更新检查、代码索引预热、`/model <name>` 参数、`/instructions remove`、`restart` 工具、视觉回退 | 按用量排期 | S2#10 S5#24 S2#11 S5#7 S5#27 S3#47 S2#68 S2#66 S2#54 S2#122 S5#12 S6#24 S6#44 S6#60 S1#82 S2#105 S6#66 S2#3 S2#2 S2#102 S5#3 S3#6 S1#89 S1#56 S1#58 S4#56 S2#34 S6#74 S2#130 S2#4 S2#5 S5#14 S5#15 S2#75 S2#117 S1#66 S2#95 | Phase 2 | M |

## 4. 修订后的退役顺序

Knight 拆除是独立 PR，先行合入（用户决定，不依赖本分诊）。Phase 1 的 11 个 PR 按此顺序：**PR-S → PR-C2 → PR-C1 → PR-K1 → PR-K2 → PR-R2 → PR-R1 → PR-N → PR-L1 → PR-L2 → PR-IM**（先安全，再审计的头号硬伤 F1，再数据丢失，再日常反馈；过大的单元按子系统拆开，便于评审）。

| 阶段 | 内容 | 验收 |
|---|---|---|
| Phase 0 解耦 | B1 反思流水线迁 `agentruntime`；B2 语言枚举 + plain 文案迁中立包；B3（= S6#87）非 TTY 向导 / dumb picker 改走 tui2 或纯文本；B4 citestselect | 把 `internal/tui` 临时改名为 `_tui` 后 `go build -tags goolm ./...` 仍通过 |
| Phase 1 删前必补（P0 + P1，51 条含 B1-B4 → 11 个 PR） | **PR-S 安全包**：IM 远程门禁 + 回执 + `/quit` 守卫（F6 S3#21 S4#28 S3#22）、PermissionMode 还原（S2#86）、API key 脱敏 + 友好错误（S1#69）、`a` 前缀规则持久化（F5 S3#3）。**PR-C2 命令语义（小，先合）**：`/clear`→新会话（S1#24 S2#7）、`/regen` 语义（S1#62 S2#50）、`/skill suggest\|accept`（S1#85 S5#30）、手动 `/compact` 触发 hooks（S1#79 S2#29）、`/lang` 保存即生效（S5#65 S5#66）。**PR-C1 自定义命令**：`.ggcode/commands` 加载/模板/补全/用量 + 2s 热重载（F1 S1#86 S2#76 S2#108 S6#65）。**PR-K1 会话连续性**：崩溃恢复 + 播种（S2#88）、任务板持久化与对账（S2#90 S2#91 S3#38）。**PR-K2 生命周期礼仪**：cron 重绑（S2#104 S6#35）、SIGHUP（S6#75 S2#109）、退出清理（S2#99 S6#70 S6#20 S6#73）。**PR-R2 快修**：redacted-thinking 过滤（S1#45）、`runtime` 实时 provider（S6#64）、取消恢复排队提示词（S1#72）、纯图片提交（S1#34）、图片路径落盘（S1#29）。**PR-R1 流式输出**：实时工具输出（S1#39 S6#46）、验证证据行（S1#49 S6#45）。**PR-N 通知**：OnCompletion / OnInputNeeded（F9 S1#67 S1#68 S3#15 S6#59）。**PR-L1 LAN chat**：入站消息 + 未读 + 审批弹窗（S4#33 S4#35 F7）。**PR-L2 A2A introspector**：8 面（S6#23）。**PR-IM**：`/share` 刷新（S4#40，relay 侧）、编辑即重启适配器（S4#21）。 | 每条在真机路径上验一次（通知铃声在 kitty/tmux 里、IM 远程命令在真 IM 上、SIGHUP 关终端），不能只靠单测；`docs/releases/v1.3.31x.md` 逐 PR 记录 |
| Phase 2 删除后按域排期（P2 → U5 U6 U9 U10 U11 U12；**进行中**，见 §6 末尾） | 连接与密钥页（F3 F4）、多席位工作台其余（S4#36 S5#45 S4#34 S4#38 S4#22）、IM 远程面补全（S4#12 S4#14 S4#9 S4#10 S4#18 S4#19）、移动端/WebUI 一致、终端集成、P2/P3 池 | 按 U 表逐项验收 |
| Phase 3 删除 ✅（#6202 + #6205） | 移除 `internal/tui`、`cmd/ggcode/resume_picker.go`、`--tui` 开关（保留 `--plain`），`go.mod` 去掉 bubbletea/lipgloss 直接依赖；更新 `docs/design/tui2-default-migration.md`、`docs/guide/desktop-control-tool.md` 等引用；release note 把本文件 §2 的"噪音"与"已拆除"逐条列为**有意放弃** | `make verify-ci` 通过；`--plain`/dumb 终端首次运行向导可用 |

## 5. 需要用户拍板（2026-12-23 已拍板）

| 条目 | 问题 | 默认建议 |
|---|---|---|
| S1#100 S5#63 S5#64 | 9 种界面语言（ja/ko/es/fr/de/ru/pt/vi/zh-TW）是否恢复 | 不直接导入旧目录（覆盖不到 40%，是半翻译界面）；先把审批/对话框全部过 catalog（S3#57），之后若要多语言，用一次性 LLM 翻译生成**完整**目录并校对，再按 zh-TW/ja/ko 顺序评估。S5#65/S5#66（`zh-CN` 被渲染成英文）是独立的现行 bug，已进 P1，不在此决策内 |
| S6#38 | Intentions 引擎（#5260）在 tui2 不注册 `intention` 工具（单个工具，非 `intention_*`），已存意图静默失效 | 已决定并落地（D5 #6239）：接线——镜像 daemon.go 的 store + engine + RegisterIntentionTools 几行即可，store 按 `$HOME` 共享（`~/.ggcode/intentions/intentions.json`）；若确认无人用，则连引擎、ADR 与文档一起退役 |
| S6#39 | idle maintenance / consolidation（`cfg.idle`，"Sleep-Time Compute"）在 tui2 从不运行 | 已决定并落地（D5 #6239）：不迁；删除配置键，并在同一 PR 里删除 daemon 侧接线（`daemon.go` 的 ApplyIdleMaintenance）与 `docs/guide/configuration.md` 条目，否则 daemon 模式下该键仍然生效、release note 说谎。与本轮"静默花费的启发式一律拆除"一致 |
| S4#16 F8 | PrivateClaw `/pc` 会话管理是否保留 | 保留（P2）：它是 PrivateClaw 产品面，统一 `/im` 面板无法创建/绑定/续期 PC 会话；若 PrivateClaw 有真实用户，它是现有 client 之上一个很小的 CRUD 面板，可提前进 Phase 1 |

**决定（2026-12-23，用户）**：

| 条目 | 决定 | 落地 |
|---|---|---|
| S1#100 S5#63 S5#64 | 恢复多语言，但不导入旧目录：先把审批/对话框全部过 catalog（`S3#57`），再用一次性 LLM 翻译生成**完整**目录并交叉校对 | L1：目录基础设施（按语言分文件、键集与 `zhUIStrings` 对齐的测试、`/lang` 接受 9 个代码）+ `S3#57` + zh-TW / ja / ko 首批；L2：es / fr / de / ru / pt / vi。**L1 已落地（#6235）**；**L2 已落地（#6252）** |
| S6#38 | 接线：tui2 注册 `intention` 工具（镜像 daemon.go 的 store + engine + RegisterIntentionTools） | D5 ✅（#6239） |
| S6#39 | 不迁；同一 PR 里删除 `cfg.idle` 配置键、daemon 侧接线（`ApplyIdleMaintenance`）与配置文档条目 | D5 ✅（#6239） |
| S4#16 F8 | 保留为 P2：现有 client 之上一个小的 CRUD 面板（list / create / QR / renew / close / bind） | A9 |
| S6#38 | 接线：tui2 注册 `intention_*` 工具（镜像 daemon.go 的 store + engine + RegisterIntentionTools） | D5 |
| S6#39 | 不迁；同一 PR 里删除 `cfg.idle` 配置键、daemon 侧接线（`ApplyIdleMaintenance`）与配置文档条目 | D5 |
| S4#16 F8 | ✅ done（#6240）：tui2 原生 `/pc`（`/privateclaw`）会话面板，见 §6 行 | A9 |

## 6. 落地记录（Phase 0-3，2026-12-22 ~ 12-23）

每个 PR 都是 main 上一次 squash merge，带测试与 release note，并由另一席位（ggcode_dev_agent ↔ master_coordinator2）从只读导出做交叉评审、以 PR 评论作为 review of record 后再合入。

| PR | 内容 | 关闭的条目 | release note |
|---|---|---|---|
| #6181 PR-S 安全包 | IM 远程命令门禁 + 回执、`/quit` 守卫、PermissionMode 随会话还原、API key 脱敏 + 友好错误、`a` 前缀规则持久化 | `F6` `S3#21` `S4#28` `S3#22` `S2#86` `S1#69` `F5` `S3#3` | v1.3.311 |
| #6182 Knight 拆除 | 删除 `internal/knight*` 与 daemon/root/skill-tool 接线（228 文件，-22605 行） | §5 "随 Knight 整体拆除" 全部 | v1.3.311 |
| #6183 PR-C2 命令语义 | `/clear`/Ctrl+L 开新会话、`/regen` 真重生成、手动 `/compact` 跑钩子、`/skill suggest\|accept`、`/lang` 保存即生效（zh→zh-CN 归一） | `S1#24` `S2#7` `S1#62` `S2#50` `S5#65` `S5#66` `S1#79` `S2#29` `S1#85` `S5#30` | v1.3.311 |
| #6184 PR-C1 项目命令 | `.ggcode/commands` 的 `/name`：展开、补全、用量记录、2s 热重载；IM 侧不可达 | `F1` `S1#86` `S2#76` `S2#108` `S6#65` | v1.3.311 |
| #6185 PR-L1 LAN chat 收件箱 | 入站消息进 transcript + 未读 + `#` 回复预填、对端 agent DM 审批弹窗（enter/a/t/n/方向键/esc）、`/lanchat approvals`、批准后本地起一轮 | `S4#33` `S4#35` `F7` | v1.3.311 |
| #6186 PR-C3 跟进 | `/help`（中英）与补全追上 `/regen` `/skill` 新 `/clear`；`/regen` 压缩期守卫；LAN 收件箱与 `/regen` `/skill` 文案过 `trUI`；`y` 批准；`/lanchat approvals` 被占时 toast；文档：内置命令优先于同名文件 | #6183/#6184/#6185 评审的非阻塞项 | v1.3.311 |
| #6187 PR-L2 LAN chat 对齐 | 回执/上下线/改昵称进 `/lanchat` 面板的 Events 段（改昵称的 A→A 噪音过滤，行宽 400 runes 上限）；运行期 `SetAgentBusy`；一轮结束向对端发 Completed/NotCompleted 回执（失败与取消都是 NotCompleted，两条批准路径）；打开面板清未读；`PendingApprovals` 读时清理过期项 | U6 的"回执"、§2 评审遗留 | v1.3.311 |
| #6188 PR-K2 任务板持久化 | 任务板随会话存取（与旧 TUI 同一 `TasksJSON`/`TasksEnvJSON` 字段，跨前端可往返）；切换/`/new`/branch 前快照；恢复时对账提示层 | `S2#90` `S2#91` `S3#38` | v1.3.311 |
| #6190 Phase 0 B2 语言词汇 | `Language`/`Lang*`/`NormalizeLanguage` 迁到中立的 `internal/uilang`（旧包保留别名）；plain 模式不再 import 旧包；tui2 `/lang` 接受旧版地区变体（`zh_CN` `zh_Hans` `cn` `zh-hk` `tw` …） | Phase 0 B2（`S6#86` 的一部分） | v1.3.311 |
| #6191 PR-K1 会话连续性 | 每次会话激活统一钩子：崩溃恢复/续点提示（各一次）+ 崩溃重放保护播种（#6179）、cron 按会话重绑、SIGHUP 优雅退出、退出时取消在途轮次并等待后再落盘 | `S2#88` `S2#99` `S2#104` `S2#109` `S6#35` `S6#20` `S6#70` `S6#73` `S6#75` | v1.3.311 |
| #6192 Phase 0 B1 反思流水线 | `SetupReflection` 及其 skill 建议/漏用技能/snippet 蒸馏/经验记录从 `internal/tui` 迁到 `internal/agentruntime`；tui2 与旧 TUI 共用同一函数；`cmd/ggcode/tui2_open.go` 不再 import 旧包 | Phase 0 B1（`S6#40`） | v1.3.311 |

| #6194 PR-R2 快修 | `__redacted_thinking__` 过滤、`runtime` 工具实时 provider（tui2 下不再是"未配置"降级输出）、取消恢复排队提示词与图片、纯图片提交、剪贴板图片落盘到 `ggcode-images` 供路径提示 | `S1#45` `S6#64` `S1#72` `S1#34` `F2` `S1#29` | v1.3.311 |
| #6197 PR-R2b 取消后不开跑 | #6194 评审遗留：取消运行后不再自动开跑下一条排队提示词（隐藏的 cron 提示词留到用户下次提交），与旧 TUI 的 `!wasCanceled` 一致 | `S1#72` | v1.3.311 |
| #6193 Phase 0 B3 纯文本向导 / picker | `--plain` / `TERM=dumb` 的首次运行向导改为逐行编号菜单（`cmd/ggcode/plain_onboard.go`：语言/供应商/端点/API key/模型/模式/A2A，自定义供应商），`--resume-picker` 改为编号文本列表；这些路径不再启动 Bubble Tea 向导/选择器。密钥提示只显示环境变量名 | Phase 0 B3（`S6#87`） | v1.3.311 |
| #6196 PR-N 通知 | 完成铃声/桌面通知与"需要输入"延迟响铃按 `/notify` 触发（同一事件源） | `F9` `S1#67` `S1#68` `S3#15` `S6#59` | v1.3.311 |
| #6199 PR-R1 流式输出 | 运行中的工具行流式显示输出（折叠行预览最后一行、展开显示尾部，120 ms 合并刷新）；验证进度行与 ✅/❌ 证据行进 transcript | `S1#39` `S6#46` `S1#49` `S6#45` | v1.3.311 |
| #6206 PR-R1b 运行中工具行 | 展开的运行中行尾对齐保留最新 10 行（`… N more lines`）；`Alt+P`/行内 `⏸ pause` 冻结视图而输出继续（`⏸ paused`，`▶ follow` 恢复）；`Ctrl+O`/`⤢ full output` 打开跟随最新行的全量输出面板（Esc 返回，结束后显示结果）；`Ctrl+X`/`✕ abort` 走与双击 Esc 相同的 `CancelRun` 路径，行以 cancelled 收尾；zh 文案、`/help` `/keys` 列出键位 | `U1` 余项 | v1.3.311 |
| PR-R1b follow-up（#6209） | #6206 评审遗留：turn 结束的 abandonment 循环一并清掉 Paused/PausedOutput 并刷新输出面板（UI 线程外的取消也不再有"(streaming)"标题与陈旧尾部）；暂停中的折叠行标题显示 `⏸ paused · +N new lines`；`Alt+P`/`Ctrl+O`/`Ctrl+X` 在其他对话框后面 toast "Close the dialog first" 而非静默无效，输出面板打开时 `Ctrl+X` 关面板并中止、`Alt+P` 暂停、`Ctrl+O` 切换，approval 优先于切换；测试读后端 cancelled 标志不再有 -race 偶发 | `U1` 余项 | v1.3.311 |
| PR-IM `/share` 刷新 + IM 编辑（#6208） | `TunnelHost.StartShare` 在活跃会话存活时幂等：重复 `/share` 重新展示同一邀请，不掉线已配对手机（会话已关闭则换新）；`/im` 编辑表单可改任意 `extra` 键与 `env.*` 键（密钥不回显、可增删），保存走 `SetIMAdapterExtra/Env`，运行中的适配器先停再启 | `S4#40` `S4#21` | v1.3.311 |
| #6212 S6#23 A2A introspector 8 面 | TUI 运行时装齐 A2A introspector 的 8 个面：status（忙/模型/goal 与 strategist 计数/上下文/预算）、schedule（cron 与一次性任务 + 任务板）、activity（debug ring，游标翻页）、conversation（当前会话最近 200 条，游标翻页）、env（工作区/分支/HEAD/dirty/记忆键/技能/MCP/IM/手机共享）；inflight 以主代理当前工具调用优先；manager 为 nil 时空面不 panic；daemon 切片不变 | `S6#23` | v1.3.311 |
| PR-IM follow-up（#6214） | #6208 评审的非阻塞项：已保存的密钥 `env.*` 键删除后加回且留空时显示"留空保留当前值"占位（保存本就保留旧值，之前是静默的）；保存后恢复对其他已绑定、未运行的适配器的 revive（先启动被编辑的适配器，避免二次启动；禁用/启动失败时也 revive）；删除无调用方的 `DeleteIMAdapterExtra`；`ShareBroker()` 对已关闭会话返回 nil（与 `GetShareInfo` 一致）；share 面板注释走 `trUI`（zh 文案） | `S4#21` 评审 | v1.3.311 |
| #6211 PR-R1b follow-up 2 | #6209 评审遗留：`▶ follow · +N lines` 改为计数生产者真正流出的行数——`run_command`/`wait_command` 每 300 ms 只发 5 行窗口（≤ 4 个换行），旧的按 payload 计数最多显示 +4；两个生产者现在随每个窗口上报累计行数（`tool.ToolProgressLinesFunc` → agent → tui2 合并器），行优先用该计数并在暂停时快照；回放测试用生产接线（`RunCommand{JobManager}`）下真实 `run_command` 捕获的 payload 验证 +N == 暂停后到达的行数（每 300 ms 轮询一窗 + 结束一窗），`streamJobOutput`/`wait_command` 的每窗口 `TotalLines` 计数与 `cmd.Run()` 流式分支（stdout/stderr 共用一个计数器）各有测试钉住，两条路径的计数规则写在 `ToolProgressLinesFunc` 文档；resume 一并清掉 PausedLines，body 缓存键去掉冗余的 newLines；标志移到 actions 行以免 80x24 下被截断；turn 结束与正常完成一并清掉 PausedLines；新增 approval 叠在输出面板之上的键位测试，每个键以自己的 toast 记录为证；guide 补充“自带同名键的面板优先” | `U1` 余项 | v1.3.311 |
| #6215 U11 remainder（statusline / OSC 7501 / watch:） | `statusline.command` 接回 tui2 运行时：`sh -c` 收文档化的 stdin JSON（核心 Claude Code 字段 + ggcode context/cost），`timeout_ms` 默认 2000 + 进程组 kill，首行 stdout 为状态行，超时/非零退出保留上一好行，首成前不渲染；只在 run 边界刷新，在飞时合并为至多一次后续（携最新 payload）；composer 上方一行状态栏。OSC 7501 记录按协议边界发射（idle/working/blocked:kind=permission|question/done/error，msg ≤ 120 rune base64，TTY-only，尽力而为，`statusline.osc_7501` 门控）。`watch:` 触发器随会话 cron 调度器启停（复用 `scheduler.Emit`） | `S1#94` `S1#93` `S4#55` `S6#58` `S3#16` `S6#37` | v1.3.311 |
| D1 IM 远程面（#6217） | `/im` 面板：配对拒绝回执重新发到对端频道（`RejectPendingPairing` 自己发，en/zh，黑名单文案）；`M`/`U`/`D`/`E` 批量静音 / 取消静音 / 禁用 / 启用（M、D 先确认；disable/enable 只持久化有绑定的适配器，一次 Save；toast 带数量）；输出模式按适配器生效：门控改为事件带模式掩码、manager 投递时按适配器 `output_mode` → 微信默认 → 全局 `im.output_mode` 过滤，面板 `o` 切全局、`O` 切选中适配器（inherit → verbose → quiet → summary），新增 `SetIMOutputMode` / `SetIMAdapterOutputMode`；tui2 镜像补上 quiet/summary 的紧凑摘要（旧 TUI 从未 flush） | `S4#22` `S4#19` `S4#18` | v1.3.311 |
| #6218 U2 统一待处理收件箱 | tui2 统一待处理收件箱：审批 / ask_user / LAN DM 审批（含被其它对话框压后时）/ LAN 私信 / cron 结果 / 子代理完成 / 领导者报告七类按优先级汇入一个会话级 store，状态栏常驻角标（`N pending (kind)`，点击打开 `/inbox`，窄终端省略类别、更窄隐藏；原 header 栏已不在布局中，旧的 " · N LAN unread" 从未真正渲染）；由生产者落项、生产者解决（决策 / 提交 / 取消 / 关闭 / LAN 同步 / `#` 回复 / 打开面板），结果类打开即清；cron 结果只在失败或用户离开（5 分钟无按键）时的一次性任务完成时落项，循环成功不落（scheduler 新增可选的带元数据 enqueue，排队的提示词保留 job 身份）；`/inbox` 面板（cron 面板键盘模型：过滤、Enter 打开对应表面、m/r 标记已读、Esc 关闭；分组标题，标题带最高优先级类别，打开期间实时刷新，中英 i18n；Ctrl+P hub 第 21 个面板、`/help` 收录）；store 发出 item-added / item-resolved 事件，"需要输入"延迟铃订阅它（延迟前解决即取消），桥接不再各自调用通知 | `F9` `S1#67` `S1#68` `S3#15` `F7` `S4#33` | v1.3.311 |
| #6219 U6 LAN 回执 / 通知进 transcript + 对端健康 | tui2 把 LAN 回执（delivered / pending / approved / agent running / completed / rejected）和对端上线 / 下线 / 改名通知写进主 transcript（系统行，视图只在已到底时跟随；`/lanchat` 面板的 Events 区保留最近 50 条；不进统一收件箱、不动未读数），改名文案回到 legacy 的 "is now known as"；hub 健康接线同 daemon：启动用配置模型、会话切换 / 分支 / `/model` 跟随 `SetModel`，`ag.SetRunHealthHandler` 把每轮结果按 `provider.ClassifyLLMError` 报给 hub（quota / auth 立即、限流两次滞后、成功清零），`SetHealthProber(agent.HealthCheck)` 让降级席位自愈，对端 presence 因此带上本席位模型与配额 / 鉴权 / 限流状态；`/lanchat` 默认报告新增 online peers 块（`nick (role) · model · busy · status`）；agent 角色回执仍按 legacy 不显示（审批流由收件箱 / 审批对话框 / `/lanchat approvals` 承载） | `S4#34` `S4#38` | v1.3.311 |
| D2 IM 远程面（#6221） | tui2 IM 远程面补全：`/wechat` `a` 微信扫码登录（iLink 二维码 + 1.5 s 轮询，scanned 原地更新、confirmed 保存 bot_token 并创建 / 更新 `wechat` 适配器、其它状态提示按 `a` 重来，8 次轮询失败或关闭对话框即停）；im_platforms.go 新增 whatsapp spec（仅名称即可创建，store_dir / proxy 可选，`/whatsapp`、`/wa` 与选择器可达），保存后自动打开运行中适配器给出的登录二维码（未就绪时重试数秒）；Nostr 空白私钥即生成（已填写的先校验，空白 relays 写入默认三件套），保存后 "Nostr — Public Key" 对话框展示 npub 二维码并一次性给出 nsec（不进 transcript），适配器发布 ContactURI 让 `q` 可用，"生成 Nostr 密钥" 动作补齐既有无密钥适配器；#6217 五项跟进：运行中只读 toast 走 trUI、确认框正文按终端列宽测高、文档修正 disable 持久化、U9 余项补 S4#10、enable-all 失败回滚（运行时绑定回到已禁用 + 配置恢复 enabled: false，错误说明恢复数量） | `S4#12` `S4#14` `S4#9` | v1.3.311 |
| #6222 U5 PR-A 连接与密钥页 | tui2 原生 `/connect`（别名 `/providers` `/endpoints`；`/provider` 仍是切换模型，`/keys` 仍是键位面板，IM 不可达）：vendor → endpoint 列表带脱敏密钥状态（key ready / vendor key / key missing / oauth / logged in）与环境变量名、协议、base URL、模型数，详情面板给 limits / 活动选择；`k`/`K` 编辑端点 / 供应商密钥（掩码输入，留空保留、输入即轮换并立即重解析 provider、Clear key 删除），`b` 协议 + base URL，`l` context window / max tokens（`SetEndpointModelLimits`），`m` 模型列表，`r` `ForceDiscoverModels` 追加到配置列表并即时进 `/model`，`n`/`e` 新建供应商（含首个 endpoint）/ endpoint，`d`/`D` 确认后删除（活动选择拒绝并指向 `/model`，删除 endpoint 先清 keys.env 条目）；全部走 config setters，YAML 只留 `${VAR}`，密钥只在 keys.env；错误经 `userFacingError` + 脱敏；zh 全覆盖。真实路径：pty 内 `/connect` 新建 endpoint（掩码）→ 发现 → `/model` 选中发现模型 → 一轮请求携带新密钥打到假供应商，哨兵密钥未出现在任何帧。 | `S5#10` `S2#24` `S5#37` `F3` `S5#38` `S5#39` `S5#35` | v1.3.311 |
| D3 IM 远程面收尾（#6225） | tui2 IM 远程面收尾：`/signal` 表单内置 signal-cli 守护进程检查/安装步骤（S4#10：状态行对输入的 base_url 探测 `GET /v1/about` 3 s，`r` 重新检查，`d` 通过 Docker 安装——仅 PATH 上有 docker 时提供，120 s 后重新探测，守护进程状态不阻塞保存，中英文案沿用旧 TUI）；#6221 三项收尾钉（微信轮询 token QueryEscape、enable-all 回滚只恢复自己写的标志、三个向导的宿主级 e2e）；#6220 三项钉（live-top-layer 同步、SetMessages 解析、正常 cron turn 清理）+ ResolveKind 返回顺序改为 kind + 插入序；#6219 四项（LAN 回执 / presence 行走 trUI 补中文、/lanchat 在线节点块按昵称排序、去掉死参数、e2e 固定 sleep 换同步点）；发布说明见 PR 正文（合并入统一发布说明） | `S4#10` | 本 PR |
| #6232 #6215 / #6222 评审遗留（A8b） | tui2 review survivors：statusline 运行器 `stop()` 丢弃退出时仍在合并中的后续刷新（TUI 退出后不再拉起进程，`request` 变为空操作）；首行 stdout 为空时隐藏状态栏而非露出空白行（与旧 TUI 一致，下一非空行重新显示），guide 补充"仅取首行、不剥离 BOM、空行不渲染、退出丢弃后续刷新"；`cost.session_usd` 聚合估值按值钉住（当前费率、billed input = prompt total − cache read、未计量为 0）、默认 2 s 超时钉住、watch 停止断言改为可失败（cooldown 1 s + 两个轮询周期窗口）、done 通道读加超时、OSC emit 同步写注释；`/connect`：模型发现的解析与持久化回到 UI 线程（仅网络列表在协程上跑，Config 无锁；`OnConnectDiscover` 返回列表闭包，新增 `OnConnectDiscovered`），会话级运行所用的 endpoint / vendor 删除被拒绝并说明原因指向 `/model`（此前静默成功；拒绝原因以 `*tui2.ConnectRefusal` 直达 toast——此前连活动端点的拒绝也经 provider 错误映射被吞成 "Request failed"），"logged in" 行实心字形并计入 `connectHasKey`，oauth 行不再显示 env 提示，vendor key 行显示服务商变量名而非未展开的 endpoint 引用；修正"并发按键"测试注释并补真实并发按键钉 | `S1#94` `S1#93` `S4#55` `S6#58` `S3#16` `S6#37` `S5#10` `S2#24` `S5#37` `F3` `S5#38` `S5#39` `S5#35` | v1.3.311（PR 正文折叠） |
| D4 U10 多表面一致（#6233） | tui2 多表面一致：① WebUI 排队镜像——`Shell.QueueSnapshot` 经 `SetQueueSnapshotFn` 供给 `GET /api/chat/queue`，`Shell.SetQueueEventSink(srv.EmitQueueEvent)` 在入队 / 出队 / 清空后推 append / dequeue / clear，浏览器窄条列出最近 5 条（隐藏 cron 提示词不计入、不显示，title 说明与终端头部计数的差异；`internal/webui/server_queue.go` 的 `SetQueueNotifyFn` 注释同步改正）；② 系统行推到手机——`Shell.SetSystemRowSink` 把持久系统行（`appendEntry` 的 `EntrySystem && !notice`，瞬态通知不算）经 `TunnelHost.PushSystemMessageData` 推为 `system_message`，`Shell.ProjectSystemLine` 在 `/model switched`、`session switched` toast 旁投影同一文案而不写 transcript 行，`tui2.RedactProjection` 把 `auth_ticket=` / `renew_token=` / `kx_pub=` / `#token=` 的值及其后 query 脱敏为 `<redacted>`（分享链接行与 `/webui` 行）；③ 子代理 / 队友活动——`cmd/ggcode/tui2_subagent_tunnel.go` 接 `SetOnUpdate/StreamText/Reasoning/ToolCall/ToolResult/Complete` 与 swarm 回调：spawn / running 状态 / 文本与 reasoning 进度 / tool_call（参数截 200 字符）/ tool_result 只留空结果 + "<tool> done"，完成只发 ≤240 字符、空白折叠、脱敏的单行摘要，`agentruntime.PushTunnelSwarmEventMapped` 给桌面宿主保留原样结果；④ 手机加入时有界回放——`internal/tunnel/replay_tail.go` 的 `replayTail` 只回放最新 ≤200 条且 ≤256 KiB 的后缀（`DefaultJoinReplayMaxEvents/MaxBytes`，`Broker.SetJoinReplayBounds` 可覆盖），tool_result 去正文、tool_call 参数截 200 字符，replayProvider 输出与 hash 前缀逻辑不动，受信重连不受影响；tui2 快照经 `Shell.TranscriptTail` 以终端 transcript 尾部（user/assistant/reasoning/system/error，跳过 tool/子代理/图片/shell/chat、排队与已取消行、瞬态通知，系统行脱敏）填充 `History` 作空 relay 房间的种子 | `S3#54` `S4#48` `S6#50` `S4#43` `S4#54` | v1.3.311 (PR body folded) |
| Phase 3 D1 移除 Bubble Tea 入口（#6202） | `--tui=bubbletea`/`legacy` 改为明确报错（`--tui=opentui` 保留为弃用 no-op，重启/更新握手不再传该 flag）；删除 `cmd/ggcode` 中的旧 REPL fork 及其 WebUI/IM/A2A 桥接、Bubble Tea 向导入口、`resume_picker.go`、Bubble Tea HOME 警告（纯文本版迁入 `cmd/ggcode/home_warn_plain.go`）；`cmd/ggcode` 不再 import `internal/tui`（仅剩 citestselect，随 D2 删除） | Phase 3 | v1.3.311 |
| #6224 U5 PR-B MCP OAuth | tui2 `/mcp` 面板：`OAuthRequired` 的服务器显示 *MCP Device Authorization* 横幅（用户码、验证链接、剩余时间、DCR 提示、token 健康）；`l` 登录在面板自己的 goroutine 上阻塞（关闭即取消，编辑表单的重开保留，二次 `l` 拒绝），`c` 复制用户码、`o` 开浏览器；`a` reset auth（确认）同步删除本服务器凭据并强制重连，`x` uninstall（确认）删除条目与凭据；host `cmd/ggcode/tui2_mcp_oauth.go` 编排 DCR / device-code / 授权码、按稳定标记映射错误（响应体 / token 不进 UI）；假 OAuth MCP 服务器测试 + 13 个突变全红 + pty 真实路径 | `S5#23` `S5#20` `S5#21` `F4` | v1.3.311（PR 正文折叠） |
| watch 触发器接线修复 + 到期一次性任务补投（#6229） | tui2 的会话 scheduler 以 nil enqueue 构造，`Scheduler.Emit` 恒为 no-op，`watch:` 触发器（S6#37）自 #6215 起从未投递提示词；现由 `installOpenTUICronEnqueue` 同时安装 `SetEnqueueMeta`（cron 任务，带 JobID）与 `SetEnqueue`（→ `sh.SubmitCron`，"[cron] firing" 轮次、忙时静默排队）；钉测试走生产构造路径端到端（文件变更 → `NewFileWatchTrigger` → `Emit` → `SubmitCron` → 后端收到提示词）并断言 meta 路径仍带 JobID；同类陷阱扫描：`cron.Scheduler.SetSession` 为无生产调用方的死 API（已记录，不在本 PR 修）；同 PR 第二提交：`Scheduler.Load` 对停机期间到期的持久一次性任务的投递改为延后到 enqueue 安装后再发（经 meta 路径，带 JobID），不再在 tui2 里丢失 | `S6#37` | #6229 |
| #6235 L1 多语言目录 | 按语言分文件（i18n_zh.go 原样迁出、i18n_zh_tw/ja/ko.go 完整目录 974 键）、`catalogs` 注册表、键集/占位符对齐测试（TestCatalogKeyParity）、`/lang` 接受 zh-TW/ja/ko 并对 L2 代码（es fr de ru pt vi）答 "coming in the next release"、S3#57 全部审批/确认文案过 trUI（+88 键）、pty 验收 zh-TW/ja/ko | `S3#57` `S1#100` `S5#63` `S5#64` | v1.3.311（PR 正文折叠） |
| D5 Intentions 接线 + 拆除 idle maintenance（#6239） | ① tui2 接入 Intentions 引擎（S6#38）：`cmd/ggcode/tui2_intentions.go` 镜像 daemon.go 的 store（`~/.ggcode/intentions/intentions.json`）+ engine + `RegisterIntentionTools`，在 `runOpenTUI` 紧随 `installOpenTUICronEnqueue` 之后接入；触发提示词经 `sh.SubmitCronJob`（带 `Origin: intention` 的 turn info）进入会话（"[intention] firing" 系统行、失败入收件箱为 "Intention <id> failed"、忙时静默排队），不用调度器 `Emit`（daemon/wailskit 签名、不带 turn info；tui2 下 enqueue 安装后它已能投递，丢提示词的是 nil-enqueue 时的 `Emit`，#6229——`SubmitCronJob` 才是显式、不依赖 enqueue 且能附 turn info 的路径）；空 store 零提示词、零文件。钉测试：注册 / 空 store list、store 写入经工具可见、真实 shell 收到触发提示词、空 store 2.5 s 零 turn 零文件、源码钉（调用必须在 runOpenTUI 内）；`RegisterIntentionTools` nil-safe。② 同 PR 第二提交拆除 idle maintenance（S6#39）：删除 `cfg.idle`/`IdleConfig`、`ApplyIdleMaintenance`/`AttachIdleConsolidation`、`IdleMaintainer`（agent 字段 / RunBegin-RunEnd 钩子）与四个测试文件、daemon 接线、configuration.md 条目与 example.yaml 示例；含 `idle:` 的配置仍可加载，stderr `warning:` + 启动提示（tui2 / --plain）说明已忽略并请删除；钉测试：`TestLoad_IdleKeyIsIgnoredWithNotice`、daemon 源码钉、root.go 启动提示源码钉，编译级 grep 零命中 | `S6#38` `S6#39` | 本 PR |
| #6240 PR-PC PrivateClaw `/pc` | tui2 原生 PrivateClaw 会话面板（S4#16 F8）：列表 + 新建表单（标签/群组）+ 邀请二维码 + 续期 + 关闭确认 + 绑定/解绑；`OnPCAction` 在 UI 线程准备、relay 调用在 UI 线程外、`OnPCDone` 回 UI 线程收尾（关闭后解绑）；邀请链接只在二维码对话框出现；host：已配置适配器用 `StartNamedAdapter`、否则 `StartPCAdapterOnly`（修旧版缺口），builtin 控制器随运行时停止；测试：sim（列表/键盘/确认/取消/错误/zh）+ host 假 relay + 源码 pin + pty 真路径；文档：新 guide 页 + slash-commands + configuration + im-integration + PARITY_AUDIT 修正 | `S4#16` `F8` | v1.3.311（PR 正文折叠） |
| D5 后续：意图触发行 / 失败标签、停机窗口、轮询钉、Emit 理由与 `$HOME` store 文档、配置提示去重（#6244） | ① tui2 触发的意图不再冒充 cron：`wireOpenTUIIntentions` 的 emit 用 `IntentionIDFromPrompt`（`firedPrompt` 的逆向）取意图 id，走 `sh.SubmitCronJob` 附 `CronTurnInfo{JobID: "intention <id>", Origin: "intention"}`（`CronTurnInfo` 新增 `Origin`，"" / "cron" 行为逐字节不变），系统行渲染为 "[intention] firing" / "[intention] firing (queued)" / "[intention] skipped (...)"（含排队出队时的真实开始行），收件箱为 "Intention <id> failed" / "Intention <id> finished"（四目录新键）；`Engine.Stop` 幂等（sync.Once），`fire`/`Poll`/`Observe` 尊重 stopped（停机后到期的意图既不 emit 也不标 fired，下个会话再触发），`runOpenTUI` 在 `err := sh.Run()` 之后第一条语句就是 `stop()`（defer 保留给提前返回；在拆 UI 的退出清理之前）；钉测试：真实 shell 的触发 / 排队 / 失败三子测试、`TestEngineStopIsIdempotentAndFireRespectsStopped`、源码钉 `TestRunOpenTUIStopsTheIntentionsEngineRightAfterRun`，突变 m1-m5 全红。② `Engine.Started()` + 接线断言 + 首个经 2 s 轮询循环端到端投递 due time cue 的钉（`SetNextFireForTest`：cron 表达式是分钟粒度）；Emit 理由改正（非"tui2 下 no-op"：`installOpenTUICronEnqueue` 紧在接线前安装 enqueue 后它能投递，丢的是 nil-enqueue 的 Emit；`SubmitCronJob` 才是显式、不依赖 enqueue 且能附 turn info 的路径）；`docs/guide/intentions.md` 与 ADR-0001 的 store 改为按 `$HOME`（非 workspace 级），相对 file cue 按先轮询会话的工作目录 glob。③ `noteRemovedKey` 按 (path, key, what) 去重：stderr 每次 Load 仍警告，启动提示只记一次（热重载不再无限增长）；钉 `TestLoad_IdleKeyNoticeIsRecordedOnceAcrossReloads`，突变 m8 红。 | `S6#38` `S6#39` | #6244 |
| D7 Windows 测试卫生 + tui2 评审幸存者（#6248） | ① Windows 测试二进制：`internal/sessionidx` 只把 `TestUnixTransport_Descriptor` 留在 `!windows` 文件，其余 loopback 钉在 Windows 上也编译并运行（去掉 D6 的整文件保护）；`internal/install` 的 #1827 钉整文件 unix-only（Windows 没有 profile PATH 块，`path_windows.go` 走 PowerShell）；② 平台无关夹具：code_search 测试输入走 `json.Marshal`（Windows 临时路径里的 `\U` 不是 JSON 转义，此前答 "invalid input"）、Signal 表单的 docker 探测加 LookPath 接缝（Windows 夹具用 `docker.exe`，PATHEXT 不动）、运行中工具行测试改用测试二进制自身做 300 行发射器（PowerShell 跑不了 `seq`/`echo` 循环）、`FileIntegrityTracker.CheckStale` 的外部写入用 `Chtimes` 推到未来（同刻写入盲区钉为 by-design，不再 sleep）；两处 `-count=N` 共享状态修为隔离（usage 默认服务的缓存 → `Invalidate`；commands 用量去抖 → 每次运行独立的命令名）；③ hooks 测试改走 helper 进程（新 `internal/hooks/hooktest`：无 BOM 写入 / 读 env / exit 2 语义经真实 runner，PowerShell 形式带 `exit $LASTEXITCODE`；产品代码不变）；④ agentruntime：session index 的 Start/Stop 显式交接（`sessionIndexStarted` 通道），`-race -count=3` 由 4/4 FAIL 转 ok，顺带把 `TestWithoutSessionIndexHostTurnsTheElectionOff` 的 `Close()` 改为 `ReleaseForRebuild()`（进程级 `lsp.ShutdownAll` 污染同进程后续测试）；`teammate_idle` 的完成摘要不再为空；⑤ tui2：D4 幸存者钉（queue sink 在 `queueEventMu` 外调用；受信重连发 `replay_done` 且不 `snapshot_reset`）、`/connect` 删除拒绝句 / MCP 保存 toast 与状态 / 更新审查正文与标题过 `trUI` 并进四份目录（9 键）、审批框 ko 风险行不再被 `Px(1)` 截断、向导语言列表扩到 zh-TW/ja/ko（归一复用 `CanonicalLanguage`）、`fmtVerb` 覆盖全部动词与索引形式；删除无调用方的 `connectCallbacks()` | #6232 A8b 1/2/4、#6233 M2/M14、#6235 (2)(3)(4)(6)、Windows 基线 | 本 PR（PR 正文） |
| D8 agentruntime 加固、本地化遗留、Windows hooks 幸存者、rig 抖动（#6251） | ① `ReleaseForRebuild` 对 `sessionIndexStarted` 的等待加上界（2 s，`waitForSessionIndexStart` + debug 日志）：Start 卡在磁盘工作时不再阻塞重建路径（#6248 评审项 1）；② `teammate_idle` 兜底的 "failed" 分支补钉（`errors.New("")` 行，`"failed"`→`"error"` 变异由存活转 RED，评审项 3），两条英文兜底句与其消费方（手机端 `subagent_complete`）记在代码旁，归"cron 行未本地化"同一类处理（评审项 2）；③ 向导语言归一补显式别名表测试（`zh_CN`/`zh_Hans`/`ZH-cn`/`zh_tw`/`JA`/`KO_KR`… → 展示码，`zh` → `zh-CN`，不可渲染 → `en`，评审项 4）；`fmtVerb` 对散文里任意动词字母的行为钉住（`50%off` 计为 `%o`，`100% done` 计为 `% d`——空格是 fmt 标志，评审项 5 的"% d 不匹配"不成立）；④ 产品修复：hooks 模板占位符（`$FILE_PATH` 等）按运行 hook 的 shell 加引号——此前一律 POSIX 形式，PowerShell 下带撇号的路径是解析错误，Windows 上每个用到 `$FILE_PATH` 的 hook 在运行前就失败（#566 的 special-char 用例，Windows 基线唯一的 hooks 幸存者，评审项 6）；⑤ `TestIssue3294_StartCommandDenialsRecorded` 在旁路放行后会真的起一个 job，测试随即返回，Windows 上 `t.TempDir` 清理与活进程句柄竞争（整机 1/3、单测 3/3）——改为先 `ShutdownAll` 再结束（评审项 7） | #6248 评审非阻塞项 1-7、windows&linux #6248 pass | 本 PR（PR 正文） |
| D9 PrivateClaw 坏 IV 拒绝、reasoning effort 竞态、teammate 完成帧丢失、rig 发现、D8 评审遗留（#6260） | ① **im（HIGH）**：`pcDecryptPayload` 在 base64 解码后、`aesgcm.Open` 之前校验 IV 长度（`pcIVBytes`）与密封载荷最小长度（`Overhead()`），非 12 字节 IV 不再触发 GCM panic；中继读循环的 `heartbeatCancel`/`lifecycleCancel`/`cleanupConn`/`onDisconnected` 改为在进入 `ReadLoop` 前 `defer`——此前 panic 展开时四步全被跳过，适配器成为"connected healthy"的僵尸（读循环已死、`isAlive()` 为真、不再重连）；钉子：13/11/0 字节 IV 与过短载荷返回错误且不 panic、E2E 坏 IV 帧后连接存活且后续帧被处理、经 `onFrame` 注入 panic 后发布断开并重连、AST 钉四步 `defer` 及顺序；② **provider（MEDIUM）**：四个 provider 的 `reasoningEffort` 由裸 string 改为 `effortCell`（`atomic.Pointer[string]`），`SetReasoningEffort` 写入、`Chat`/`ChatStream`/`CloneWithModel`/`ReasoningEffort()` 在读点取快照，不跨 HTTP 调用持锁；`/effort` 仅在 `agent.mu` 下写而请求 goroutine 无锁读，`-race` 钉（并发 `SetReasoningEffort` + `Chat` 对 httptest）在 main 上 18 条 DATA RACE，修复后 0；③ **tui2（MEDIUM）**：`agentDoneSent` 按 agent ID 去重且从不清空，`teammate_idle` 每个任务后都触发，同一 teammate 的第二个 `subagent_done` 帧永远发不出去（ee0912e59 引入）；改为在 `emitSwarmAgentEvent` 处理 `teammate_working` 时 `Shell.ResetAgentDone(id)`，帧协议不变、同一任务的重复 idle 仍去重；钉子：同一 TeammateID 连续两个任务 → sink 收到两个 done 帧（main 上 RED）；④ **rig 发现**：`TapeProvider.Close()` 释放录制文件（此前进程生命周期内永不关闭，Windows 上文件被锁，`record_env_wraps` 的 `t.TempDir` 清理 3/3 失败），录制模式测试在 `t.Cleanup` 关闭；`TestCommandJobManagerWriteInputFailsForStoppedJob` 改为轮询到完成状态（`Wait` 的 nil 错误也可能是超时，满载时 printf 2 s 内未退出即抖动），并断言"is not running"这条状态路径的报错；⑤ **D8 评审廉价项**：到期分支的 `debug.Log` 结构钉、2 s 上界的值钉、`TestIssue3294` 断言旁路确实启动了 job、`${FILE_PATH}` 花括号形式在 PowerShell/POSIX 下的加引号行；`DetectShell` 缓存失效与 POSIX 包装器移除留作专项 | #6251 评审非阻塞项 1-9、windows&linux rig 发现、外部评审（pc_crypto IV / reasoningEffort） | #6260（PR 正文） |
| #6252 L2 多语言目录 | es / fr / de / ru / pt / vi 以完整目录恢复（i18n_es/fr/de/ru/pt/vi.go，1046 键 = 1035 + D7 的 9 键与 #6244 的 2 键增量，TestCatalogKeyParity）、`CanonicalLanguage` 接受 6 个代码及别名（pt-br/pt-pt → pt）、`/lang` usage 与设置表单错误文案改为完整列表、“coming in the next release” 行与 pendingLanguages 删除、向导语言列表扩到全部目录语言（原生语言名）、sim/pty 验收 6 种语言 | `S1#100` `S5#63` `S5#64` | v1.3.311 |
| #6351 tui2 restart requester | home shell 注入 Requester（`cmd/ggcode/tui2_restart.go`），`restart` 工具在 tui2 下重新可用；座席仍不注册（`builtin.go` nil Requester → `Available()=false`） | `S2#117` | v1.3.311 |
| #6352 seat host parity | Room 座席面板接上 home 的 host 面（`peer_seat_wiring.go`：会话钩子、LAN/IM 钩子、`/tmux` 共享助手、cron / 项目记忆 / 供应商登录等），`/tmux` 闭包抽成共享助手；座席用量已接线但不在 Room agent 行展示（用户约束） | 座席审计（docs/guide/peer-agents.md） | v1.3.311 |
| #6353 daemon→tui2 home wiring parity | daemon 有而 tui2 缺的 11 项：启动模型接线（overflow 推断的 probe key + relay 限流刷新）、`ApplyProjectMemoryToAgent`、`SetProcessOwnerSession`、共享工作区探针、`--full` 全量加载、A2A 任务事件行（shell + IM）、WebUI `/api/a2a/discover` 与嵌套 tunnel status、`/et` 状态、模式切换即时落盘、IM 视觉轮（`internal/im/vision_turn.go`，daemon 桥共用） | `S1#58` + sa-56 审计 | v1.3.311 |
| #6354 tui2 host notices | 恢复摘要行与恢复失败提示、压缩恢复提示、"Mobile connected"、启动后一次更新检查（`GGCODE_NO_UPDATE_CHECK`）；PR-L2 遗留（丢弃的已批准提示词回 Rejected、presence 空端点守卫，`Hub.SetOnAutoApproveReported`）；`swarm.DescribeVisibleTeams` 的 `swarm/teams` 双拼修复（持久团队面不再为空） | `S2#89` `S2#83` `S2#85` `S4#41` `S6#60` `S1#82` `S2#114` | v1.3.311 |
| #6356 tui2 审计跟进（18 项小缺口 + 交叉评审遗留） | 命令面：`/model <text>` / `/provider <vendor>` 带参、未知命令 "Did you mean"、补全/别名对齐、`/debug export [category]`、历史 recall 过滤运行时注入的 user 轮；行为：compaction 期外部提示词入队不丢弃、`@file` 展开失败放回图片、undo/redo/revert/rewind 后 `InvalidateToolCaches`、rewind 提示列出回滚文件、`SnapshotTaskBoard` 固定会话（L3）、对账复用快照指纹（L4）、detached HEAD "(detached)"（L5）、`uilang` 死分支与 `.UTF-8`（L8/L9）、IM 远程 `/quit` 交互措辞、错误脱敏断言、十种语言目录同步；第 11 项（presence 端点守卫）由 #6354 承担，第 18 项（AgentBackend 内视觉轮）需 host 接线设计，未做 | `S2#54` `S1#87` `S2#77` `S2#4` `S2#5` `S5#14` `S5#15` `S1#56` `S2#45` + PR-K2/PR-B2 遗留 | v1.3.311 |

**Phase 0 进度**：B1 ✅（#6192）、B2 ✅（#6190）、B3 ✅（#6193）、B4 ✅（#6205）。

| Phase 3 D2 删除 `internal/tui`（#6205） | 390 文件 / ~90k 行删除；B4（citestselect 不再特殊处理）；`go mod tidy` 去掉 bubbletea/bubbles/clipboard/reflow 直接依赖（lipgloss 由 `internal/chat` 使用，保留）；`make test` / CI / release 工作流不再过滤该树；`GGCODE_DEBUG_BUBBLETEA` 接线随唯一消费者移除；AGENTS.md / ARCHITECTURE / 三篇 guide / 迁移设计文档收口；release note 逐条列出有意放弃的项（§2 噪音 + 已拆除） | Phase 3 | v1.3.311 |

**Phase 3 进度**：D1 移除入口 ✅（#6202）；D2 删除 `internal/tui` ✅（#6205）——**旧 TUI 退役完成**。删除后仍开放的：§2 的 P2/P3 池——**Phase 2 已开始**：U11 终端集成第一批（`S1#93` `S4#55` `S6#58` `S3#16` `S1#94` `S6#37` → #6215 ✅）、U9 IM 远程面第一批（`S4#18` `S4#19` `S4#22` → #6217 ✅）、U2 统一待处理收件箱（`F9` `S1#67` `S1#68` `S3#15` `F7` `S4#33` → #6218 ✅）、U6 的 LAN 回执 / 加入离开通知进 transcript + 对端健康广播（`S4#34` `S4#38` → #6219 ✅）、U9 IM 远程面第二批（`S4#12` `S4#14` `S4#9` → #6221 ✅；`S4#10` → #6225 ✅，发布说明见 PR 正文；U9 完成）、U5 连接与密钥页 PR-A（`/connect`：`S5#10` `S2#24` `S5#37` `S5#38` `S5#39` `S5#35` → #6222 ✅；F4 MCP OAuth → #6224 ✅）、D5 Intentions 接线 + `cfg.idle` 拆除（`S6#38` `S6#39` → #6239 ✅）；其余按 §4 的 U 表排期。
**Phase 3 进度**：D1 移除入口 ✅（#6202）；D2 删除 `internal/tui` ✅（#6205）——**旧 TUI 退役完成**。删除后仍开放的：§2 的 P2/P3 池——**Phase 2 已开始**：U11 终端集成第一批（`S1#93` `S4#55` `S6#58` `S3#16` `S1#94` `S6#37` → #6215 ✅）、U9 IM 远程面第一批（`S4#18` `S4#19` `S4#22` → #6217 ✅）、U2 统一待处理收件箱（`F9` `S1#67` `S1#68` `S3#15` `F7` `S4#33` → #6218 ✅）、U6 的 LAN 回执 / 加入离开通知进 transcript + 对端健康广播（`S4#34` `S4#38` → #6219 ✅）、U9 IM 远程面第二批（`S4#12` `S4#14` `S4#9` → #6221 ✅；`S4#10` → #6225 ✅，发布说明见 PR 正文；U9 完成）、U5 连接与密钥页 PR-A（`/connect`：`S5#10` `S2#24` `S5#37` `S5#38` `S5#39` `S5#35` → #6222 ✅；F4 MCP OAuth → #6224 ✅）、F8 PrivateClaw → #6240 ✅（`/pc` 会话面板）；其余按 §4 的 U 表排期。
**未关闭、仍按 §4 排队**：`S4#34` / `S4#38` 随 #6219 关闭；#6186 之后的剩余非阻塞项（legacy 的 `y` 之外键位；SubmitExternal 在压缩期丢弃已批准提示词 → 已补，#6356 改为入队、compaction 结束后自动起一轮）。

**交叉评审遗留（非阻塞，P2 排期）**：
- PR-L2（#6187）：`noteApproved` 在 submit 之前置位，压缩期丢弃已批准提示词会让下一轮 unrelated 的运行误发 Completed；hub `HandlePresence` 无条件覆盖 endpoint（`hub.go:910`，应加 `p.Endpoint != ""` 守卫）。→ 两项均已补（#6354：`lanChatDispatchApproved` 在 submit 接受后才 arm 回执、丢弃即回 Rejected；`HandlePresence` 加端点守卫）。
- PR-K2（#6188）：`SnapshotTaskBoard` 解锁后重读 `b.ses`（非原子，目前无害 → 已补 #6356：`saveSessionOf` 固定保存被快照的会话）；每次切换两次 `CaptureEnvFingerprint`（各 ≤8 次 git spawn）跑在 UI 线程 → 已补 #6356：`BoardReconciliationNoteWith` 复用快照指纹；detached HEAD 显示 "HEAD" 而非旧版的 "(detached)" → 已补 #6356；`persistEligible` 门无测试；对账提示文案仅英文（面向模型，与旧版一致）。
- PR-B2（#6190）：`uilang` 的 `"zh_hans"` 分支不可达（`_`→`-` 先行，原样搬运）；`shell.go` 的英文门禁未剥 `.UTF-8` 后缀（`en_US.UTF-8` 仍被拒，主分支原本两者都拒）。→ 两项均已补（#6356）。
