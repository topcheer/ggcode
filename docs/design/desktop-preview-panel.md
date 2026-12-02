# 桌面端 Preview 面板：本地预览自动弹出 + Agent 浏览器实时镜像

> 状态：**已实现**（2026-12-02；四个决策点见 §7）
> 影响面：`internal/tool/browser.go`、`internal/tool/command_jobs.go`、
> `desktop/wailskit`、`desktop/ggcode-desktop-wails`（`app.go`/`main.go`/前端 `Layout.tsx`/`PreviewPanel.tsx`）
> 关联：`browser-desktop-borrowings.md`（browser 工具借鉴设计）

## 1. 目标

1. 用户在做 Web 应用 / 本地站点预览时，桌面端**自动**在右侧弹出内置预览面板
   （不抢焦点、不重复打扰）。
2. agent 使用内置 `browser` 工具时，用户能在面板里**实时看到**工具正在进行的
   视觉操作（所见即 agent 所见）。
3. 两者是同一个面板的两种模式，按"谁在浏览"自动切换；用户可钉住任一模式。

非目标（本期）：用户接管/反向输入、设备宽度切换、动作坐标标注、移动端。

## 2. 现状与硬约束

| 层 | 现状 |
|---|---|
| 桌面端 | Wails v2 + React/Vite/TS；右侧已有可切换 `ContextPanel`；链接一律 `BrowserOpenURL` 交给系统浏览器；没有任何网页预览面板 |
| agent 运行 | **桌面端里 agent 与前端桥同进程**（`desktop/wailskit/chat.go`），工具事件经 `chat:stream` 的 `tool_call_done` / `tool_result` 推给前端 |
| `browser` 工具 | chromedp（CDP），Chrome 子进程，默认 headless；profile 名由会话 ID 派生（`sess-<sid>`，`shared_profile` 则为 `system`）；**每次动作结束冻结该 profile 全部 tab**（`SetWebLifecycleState=frozen`，防 SwiftShader 空转）；**3 分钟无动作回收整个浏览器**（`GGCODE_BROWSER_IDLE_SECS`） |
| 缺失 | dev server 侦测、"打开预览"入口、screencast、设计文档 |

硬约束：Wails webview 在 macOS 是 WKWebView、Windows 是 WebView2，都**不是**
agent 驱动的那个 Chrome；Chrome 136+ 禁止对用户默认 profile 做 CDP，所以
"复用用户自己的 Chrome"不存在。

## 3. 渲染策略：双模式

| 模式 | 渲染 | 用于 |
|---|---|---|
| **Live** | `<iframe src=<dev server URL>>` | 面板因 dev server 触发打开时的默认形态；零延迟、原生交互、HMR 直接生效 |
| **Agent** | agent 那个 Chrome 的 **CDP Screencast 镜像**（chromedp `Page.startScreencast` → 本地 MJPEG 流 → `<img>`） | agent 开始调 `browser` 时切入；同 Chrome / 同 profile / 同登录态，任何站点都能显示 |

- iframe 加载失败（`X-Frame-Options` / `frame-ancestors` 拒绝）→ **不渲染空白框**：面板显示原因卡 + "在浏览器中打开"，并提示
  "agent 用 browser 访问该地址时会自动镜像"（镜像依赖 agent 真的在浏览它，不能先于 agent 发生）。
- 代价：镜像有 100–200ms 延迟与 JPEG 画质；本期只看不管，反向输入留到下一期。

### 帧传输

- Wails asset server 挂 `/__preview/stream?token=<会话级随机>` 的
  `multipart/x-mixed-replace`（MJPEG）处理器，前端 `<img src>` 直接播放，
  与应用同源、零桥接开销；token 不对返回 403；窗口隐藏（已有
  `SetWindowFocused(false)` 钩子）时前端断开 `<img>`，Go 侧无观察者即停流。
- 帧参数：`maxWidth` 1920（等于不下采样，DPR=1 时帧像素 == CSS 像素）、
  ≤15fps 节流、JPEG q≈75；Chrome 只在页面变化时出帧，静态页近零开销。

### 动作标注与接管（二期）

- `Browser.annotateAction` 在 click/type/scroll/hover/select/press(:focus)/drag/upload 派发前
  跑一次 JS 探针（第一个可见匹配元素中心，否则视口中心），带真实 `innerWidth/innerHeight`
  发 `Annotate`；仅在有观察者时执行。前端按 `<img>` 的 `naturalWidth` 与 letterbox 偏移映射到叠加层，
  红色涟漪 + `click #submit` 式短标题，900ms 消失。
- 接管（co-browsing）是**显式开关**（标题栏鼠标图标），开启后镜像上的 pointer/wheel 事件按同一
  映射反算为页面 CSS 像素，经 `PreviewInput` → `Input.dispatchMouseEvent`（move/down/up/wheel）
  转发到 agent 的标签页；顶部横幅提示"你正在控制 agent 的浏览器"。agent 仍是权威（下一次动作
  照常导航/点击）。键盘转发未做（焦点/IME 边界复杂，收益小）。视口尺寸通过 `Layout` 回调每秒上报。
- 设备宽度切换复用 `doResize`（`Emulation.setDeviceMetricsOverride`），Desktop 1280x800 /
  Tablet 820x1180 / Phone 390x844；agent 后续动作看到同一宽度。

## 4. 与 browser 工具生命周期的耦合（必须改）

| 现状 | 有观察者时 |
|---|---|
| 动作结束冻结 profile 全部 tab | **被镜像的 tab 保持 active**，其余 tab 照旧冻结（frozen 页不出帧） |
| 3 分钟无动作回收 | 观察者存在期间空闲计时暂停；面板关闭 / 观察者为 0 后恢复 3 分钟回收 |
| 每次动作取当前 tab | 镜像跟随**最近一次动作使用的 tab**（`open_tab` 后自动切流） |

观察者注册表放在 `internal/tool`（`browser_view.go`）：包级
`AttachBrowserViewer(sessionKey, Viewer)` / `DetachBrowserViewer`，
`Browser.Execute` 在动作前后查询观察者；桌面端通过 wailskit 的桥调用。
profile 名用与工具相同的推导（会话 ID → `sess-<sid>`），保证挂到 agent
将要用的那个 Chrome 上。

## 5. 触发与切换策略

### 5.1 dev server 侦测（自动弹出的信号源）

- **只嗅探 `start_command` 起的任务**（dev server 都是后台服务；`run_command` 跑测试、curl、grep 的
  输出永不触发预览）。两种横幅：`http://host:port` 形式，以及 `listening/serving/... port N` 形式
  （覆盖 `python -m http.server` 与不打印 URL 的自写服务器；HTML 探活兜底误报）。同一端口多个主机
  时 loopback 优先。
- 两步确认，避免误报：端口 TCP 探活 → `GET /` 返回 `text/html`（排除端口上是
  API 的情况）。异步执行，不阻塞命令输出。
- 命中后通过包级钩子 `SetDevServerHook` 发出结构化事件
  `{url, port, jobId, source}`；wailskit 注册钩子 → `EmitEvent("preview:candidate")`。
  TUI/CLI 不接钩子，行为不变（传输无关，以后可打印一行提示）。
- 每个 (job, port) 只发一次。

### 5.2 自动弹出（智能默认）

- 每个端口每会话只自动打开一次（HMR 重启不重复弹）。
- 以右侧面板形式打开，**绝不抢焦点**；用户正输入时不动光标。
- 用户手动关闭某端口的面板 → 记住（localStorage，按工作区），不再自动弹。
- 多个服务（5173 前端 + 3000 API）：面板顶部以 chips 列出候选，自动显示第一个
  HTML 候选，其余只加 chip。
- 策略三档：智能默认 / 每次只弹 toast / 从不自动。默认智能。下拉位于面板标题栏（前端
  localStorage 记忆，无 yaml 配置）。

### 5.3 Agent 跟随（一律自动跟随）

- `chat:stream` 的 `tool_call_done` 且 `name == "browser"` → 切 Agent 模式；
  面板关闭时自动打开（每个 browser 调用链只打开一次：以 `tool_result` 收尾
  后 10s 内无新 browser 调用视为链结束）。
- 逃生口："钉住 Live"开关——钉住时不切换、不自动打开（agent 去外站查资料
  时用户仍可盯着自己的应用）。
- agent 浏览器被回收（面板关闭 3 分钟后）或 Chrome 缺失 → Agent 模式显示
  定格帧 + 说明，不报错弹窗。

## 6. 分期

| 期 | 内容 | 状态 |
|---|---|---|
| **一期** | Preview 面板（Live/Agent 双模式）+ dev server 侦测 + 智能自动弹出 + 一律跟随 + 冻结/回收语义改造 + MJPEG 流 + 文档 | **已实现**（2026-12-02） |
| **二期** | ~~动作坐标标注~~（已实现 2026-12-02）、~~设备宽度切换~~（已实现）、~~接管与反向输入~~（鼠标/滚轮，显式开关，已实现）、键盘转发、`/preview <url>` 命令、"把当前页交给 agent" | 部分完成 |

## 7. 决策记录（2026-12-02，与用户逐点确认）

| 决策点 | 选择 | 备注 |
|---|---|---|
| 渲染策略 | 双模式（iframe 为主 + Agent 镜像，iframe 失败退镜像） | 否决"纯镜像单一真相"（画质/延迟）与"只做 iframe"（看不到 agent 操作） |
| 自动弹出默认 | 智能默认：每端口每会话一次、不抢焦点、记住手动关闭 | |
| Agent 跟随 | **一律自动跟随**（含外部站点） | 保留"钉住 Live"作为逃生口 |
| 一期范围 | 直接做到 Agent 镜像 + 跟随 | 接管/标注留二期 |
| 检测范围（实施中追加） | **只检测 agent 用 `start_command` 起的服务**；不做本机端口扫描 / 外部终端服务发现（用户裁定：外部无意义） | 外部服务可粘贴 URL 手动预览 |

## 8. 测试（已通过）
- Go 单测（`internal/tool`，`-race`）：URL/port-N 嗅探与归一化、loopback 优先、探活只收 HTML、
  `sniffDev` 门控（run_command 任务永不触发）、观察者注册/计数、被镜像 tab 不冻结、
  观察者存在时空闲回收暂停、未初始化报错。
- Go 集成（`-tags integration`，真 Chrome）：`TestBrowserIntegration_ViewerMirrorsAgentTab` ——
  观察者附加后 `browser navigate` 本地动画页：帧到达、URL 上报、动作结束后帧持续（未被冻结）；
  `browser click #b` 在派发前发出 `click` 标注，坐标落在按钮中心、携带真实 `innerWidth/innerHeight`；
  `Layout` 上报 vw=1280；`DispatchViewInput("click", 按钮中心)` 使页面 `__clicks` 恰好 +1（接管点击真的点到）。
- 前端 vitest（169 例）：含 `preview:annotate` 叠加层渲染、设备预设调用 `PreviewSetDevice(390, 844)`、
  接管开关后 pointer/wheel 按映射转发为页面坐标（`down 640 200`、`wheel 640 200 120`）且未开启时不转发。
- 动作标注：`Browser.annotateAction` 在 click/type/scroll/hover/select/press(:focus)/drag/upload 派发前跑一次 JS 探针
  （第一个可见匹配元素的中心，否则视口中心），仅在有观察者时执行；前端按 `<img>` 的 `naturalWidth` 与
  letterbox 偏移把页面 CSS 像素映射到叠加层，涟漪 900ms 后消失。设备宽度切换复用 `doResize`
  （`Emulation.setDeviceMetricsOverride`），agent 后续动作看到同一宽度。
- 前端 vitest（`previewState.test.ts`，7 例）：每端口每会话一次、不抢 agent 镜像、dismissed 记忆、
  ask/never 策略、一律跟随与钉住逃生口。
- 端到端手动：面板 `⌘⇧P` 打开；`start_command` 起 Vite → 面板自动出现；让 agent `browser navigate`
  本地页 → 切镜像出帧；关闭面板 3 分钟后 Chrome 进程消失。
