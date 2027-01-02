package tui2

// helpTextZH is the Chinese help document used when /lang is zh. It mirrors
// helpText section-for-section so filtering and dialog layout stay identical.
const helpTextZH = `# 键盘快捷键

- **Ctrl+P** 命令面板 · **Ctrl+B** 侧栏 · **Alt+F** 过滤侧栏
- **Alt+R** Room · **Alt+A** agents · **Alt+T** 通知历史 · **Alt+B** 书签（fleet 里是 Board）· **Alt+I** 最新图片
- **Enter** 发送 · **Ctrl+J** 换行 · **Esc** 取消运行
- **$** 或 **!** 执行 Shell 命令 · **#** 局域网聊天 · **@** 文件引用
- **Ctrl+R** 提示历史 · **Ctrl+F** 在对话中查找
- **PgUp/PgDn** 滚动对话 · **Alt+Home/End** 跳到顶部/底部
- **Alt+E** 展开最新的工具/思考行
- **Ctrl+O** 运行中工具的完整输出 · **Alt+P** 暂停/恢复跟随 · **Ctrl+X** 中止本轮运行
- **Shift+Tab** 切换权限模式
- **Alt+M** 切换模型 · **Ctrl+G** 切换推理强度
- **Alt+↑/↓** 上一个/下一个会话
- **Ctrl+N / Ctrl+L** 新建会话
- **Ctrl+V** 粘贴图片或文本 · **Ctrl+Shift+C** 复制 · **Alt+C** 复制回复 · **Ctrl+Q** 退出
- 审批：**y** 允许 · **a** 总是允许 · **n/Esc** 拒绝 · 提问：**↑↓/Space/Enter**
- **Ctrl+C** 按一次关闭面板 · 按两次退出/停止运行
- **macOS：** **⌥ Option** 即 **Alt**（Option+R 按 Alt+R 识别）。Option 发不出的组合（Alt+E/I/N、Alt+↑/↓）先按 **Esc** 松开再按该键

# 斜杠命令

- 输入 **/** 显示内联命令建议 · **↑↓** 选择 · **Tab** 补全
- **/help** — 帮助 · **/onboard** — 重新打开设置
- **/clear** — 新建会话（/new 的别名）
- **/new** — 新建会话
- **/find** — 在当前对话中查找
- **/history** — 回忆之前的提示
- **/toasts** — 最近的通知消息
- **/bookmark** — 收藏最新的助手回复
- **/note <text>** — 收藏并添加备注
- **/bookmarks** — 跳转到收藏的回复
- **/themes** — 预览并应用 TUI 主题
- **/keys** — 查看快捷键并配置覆盖
- **/workspaces** — 切换到最近的工作区（重启 TUI）
- **/group** — 切换侧栏分组（最近 / 项目）
- **/profiles** — 切换配置档案（重启 TUI）
- **/sessions** — 浏览并切换会话
- **/search <query>** — 跨所有会话搜索消息文本
- **/mcp** — MCP 服务器面板（重连/刷新/启用/禁用）
- **/lsp** — 各语言的 LSP 服务器状态（就绪/未安装/不可用/失败、二进制路径）；i 或 Enter 安装缺失的服务器，r 重新检测
- **/im** — 统一 IM 工作台：新增/编辑/删除适配器、绑定/改绑、绑定码、静音、启用/禁用
- **/pc** — PrivateClaw 中继会话（/privateclaw）：列表、新建（标签/群组）、邀请二维码、续期、关闭、绑定当前工作区
- **/agents** — 子代理与团队成员实时输出
- **/skills** — 浏览技能并插入调用提示
- **/tools** — 浏览已注册工具并复制名称
- **/files** — 工作区文件浏览器（插入路径）
- **/instructions** — 查看系统提示、记忆文件和指令
- **/diff** — 可滚动的工作区 git diff
- **/checkpoints** — 浏览/回退文件检查点（/undo、/redo、/undo-run）
- **/debug** — 内存调试日志
- **/tasks** / **/todo** — 任务板和待办列表
- **/cron** — 定时任务（暂停/恢复/删除）
- **/plugins** — 已加载插件及其工具
- **/hooks** — 已配置的钩子事件和动作
- **/info** — 会话模型、模式、上下文用量和统计
- **/stats** — 会话延迟、Token、工具和轮次指标
- **/inbox** — 所有等待你处理的事项（审批、提问、LAN 消息、cron 结果、报告），按优先级
- **/config** — 浏览安全的配置项
- **/tag <tag>...** / **/untag <tag>...** / **/tags** — 管理会话标签
- **/branch [N]** / **/fork [N]** — 分叉当前会话，可丢弃 N 轮
- **/branches** — 浏览父、兄弟和子分支
- **/branch-switch <id>** — 切换到另一个分支
- **/rewind [N]** — 回退 N 轮并恢复最近的检查点
- **/goal [text|clear|off]** — 设置/清除自动驾驶目标；无参数显示目标和工作区图
- **/share [start|status|stop]** - 启动/停止移动端分享隧道；**/et [on|off|show|setup|login]** - 公共 WebUI 隧道；**/webui** - 打开本地 WebUI 面板
- **/restart [debug]** — 重启 ggcode；**/update** — 检查新版本
- **/evidence** — 引用上一条回答中由工具证据支持的说法
- **/why [N]** — 解释最近的代理决策
- **/refusals [clear|forget N]** — 查看或管理拒绝记录
- **/traj [list|clear [global]|export [path]|import [path]]** — 轨迹学习
- **/runreport [all]** — 评估会话或跨会话运行质量
- **/cost** — 显示当前会话的 Token 成本
- **/lanchat [status|peers|messages]** — 局域网聊天节点/同伴/最近消息
- **/theme [dark|light|high-contrast]** — 显示或保存 TUI 主题
- **/export-training** — 从当前会话导出训练样本
- **/inspector** — 列出所有可用视图的面板中心
- **/usage** — 获取当前端点的服务商额度/余额
- **/model** — 切换模型
- **/connect** — 管理服务商、端点、API Key 与模型（/providers、/endpoints）
- **/mode [supervised|bypass]** — 显示或设置权限模式
- **/effort [auto|low|medium|high]** — 切换或设置推理强度
- **/rename [title]** — 重命名当前会话
- **/title [title]** — 显示或设置会话标题
- **/delete** — 删除当前会话
- **/pin** / **/unpin** — 固定或取消固定当前会话
- **/compact** — 压缩较早的消息以释放上下文
- **/stop** — 停止当前运行
- **/copy** — 复制上一条助手回复
- **/edit** — 把上一条提示加载到输入框编辑
- **/retry** — 重新发送上一条提示 · **/regen** — 丢弃上一个回答并重新生成
- **/skill suggest** / **/skill accept** — 查看已记录的技能建议
- **/export** — 将对话复制为 Markdown
- **/expand** — 展开/折叠最新的工具或思考行
- **/sidebar** — 切换会话侧栏
- **/quit** — 退出 ggcode

# 对话框导航

- **Tab / Shift+Tab** 在输入框、列表和按钮之间移动焦点
- **Enter / Space** 激活聚焦的按钮
- **Esc** 关闭对话框或取消
`

// helpDocumentFor returns the help document for the active language. Only the
// zh family has a translated document; every non-zh language renders the
// English prose (the catalog's charter excludes help prose, L1 follow-up).
func helpDocumentFor(lang string) string {
	if zhFamily(lang) {
		return helpTextZH
	}
	return helpText
}
