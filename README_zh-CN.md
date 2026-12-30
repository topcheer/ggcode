# ggcode

<p align="center">
  <img src="ggcode_cli_banner_1775456774280.png" alt="ggcode" width="600" />
</p>

**[English](README.md)** | **中文**

ggcode 是运行在终端里的 AI 编程 Agent。它能读懂并编辑代码仓库、执行命令、交付代码，支持自带模型（任意厂商端点）、可恢复会话和多 Agent 协作。

- **工具齐全的 Agent** — 可撤销的文件编辑、Shell 与后台任务、Git、LSP、ripgrep 搜索、批量查找替换、语义代码搜索
- **可扩展** — MCP 服务器、gRPC 插件、技能、钩子、工具宏、项目记忆
- **多 Agent** — 子 Agent、持久化团队、对等 Agent（Room）、A2A 协议、局域网聊天
- **多种界面** — TUI、`--plain` 线性前端、WebUI、VS Code 扩展、桌面与移动应用、IM 聊天软件
- **任意模型** — OpenAI、Anthropic、Gemini、DeepSeek、Kimi、Copilot 以及其他 OpenAI 兼容端点

## 安装

```bash
curl -fsSL https://ggcode.dev/install.sh | bash      # macOS / Linux
irm https://ggcode.dev/install.ps1 | iex             # Windows (PowerShell)
```

两个脚本都安装到用户目录，不需要 sudo 或管理员权限。Homebrew、Linux 软件包与源码编译见[安装指南](docs/guide/install.md)。

## 快速开始

```bash
cd your-project
ggcode              # 首次启动运行配置向导（API Key、模型）
# 直接输入需求。/help 列出斜杠命令，/config 打开设置浏览。
```

延伸阅读：[新手指南](docs/guide/getting-started.md) · [CLI 参考](docs/guide/cli-reference.md) · [斜杠命令](docs/guide/slash-commands.md)

## 功能

**Agent 与工具**
- 带检查点的文件编辑（`undo_edit`）、Shell 与后台任务、Git、LSP、grep/glob 搜索、跨文件 `batch_replace`、用于删除/移动/建目录的 `file_ops`
- `code_search`（BM25，由[后台索引](docs/guide/code-index.md)保持更新）、`code_health` 复杂度指标、`scan_todos`
- `code_execution`：在一个沙箱 JS 循环里批量调用只读工具
- `browser`（Chrome DevTools Protocol，无需 Node.js）、`screenshot`、`desktop_control`、`mobile_device`、剪贴板与图片粘贴、`open_editor`

**可扩展**
- [MCP 服务器](docs/guide/mcp.md)（工具、提示、资源、sampling、OAuth）与任意语言编写的 [gRPC 插件](docs/guide/grpc-plugins.md)
- [技能](docs/guide/skills.md)、[钩子](docs/guide/hooks.md)、[工具宏](docs/guide/tool-macros.md)、[命令片段](docs/guide/command-snippets.md)
- [项目记忆](docs/guide/project-memory.md)（`AGENTS.md`、`GGCODE.md`、`CLAUDE.md`、Cursor/Windsurf/Cline 规则文件）、自动记忆、[知识图谱](docs/guide/knowledge-graph.md)、[目标图谱](docs/guide/goal-graph.md)
- 定时任务（cron）、提醒与后台自动化

**Agent 与团队**
- 子 Agent 与带共享任务板和评审门的[持久化团队](docs/guide/persistent-teams.md)；共享一个 Room 的[对等 Agent](docs/guide/peer-agents.md)
- 实例间的 [A2A 协议](docs/guide/a2a.md)、零配置 mDNS 发现的[局域网聊天](docs/guide/lan-chat.md)、委托给外部 CLI Agent 的[任务委托](docs/guide/delegation.md)、面向 JetBrains、Zed 等编辑器的 [ACP](docs/guide/acp.md)

**界面**
- TUI（默认）与 `--plain` 线性[前端](docs/guide/plain-mode.md)；[WebUI](docs/guide/webui.md)；[VS Code 扩展](docs/guide/vscode.md)；[桌面](docs/guide/desktop.md)与[移动](docs/guide/mobile.md)应用
- 守护进程模式与 [IM 适配器](docs/guide/im-integration.md)：QQ、Telegram、Discord、Slack、飞书、钉钉、微信、企业微信、WhatsApp、Signal、Matrix、Mattermost、IRC、Nostr、Twitch 等
- 非交互管道模式（`ggcode -p "..."`）、`--resume` 与 `--resume-picker`、跨会话 `/search`、供 GUI 前端使用的 `ggcode serve`

**模型与安全**
- [模型厂商](docs/guide/providers.md)：内置 Z.ai、OpenAI、Anthropic、Google Gemini、DeepSeek、Moonshot/Kimi、MiniMax、Groq、Mistral、小米 MiMo、阿里云百炼、火山引擎 Ark、GitHub Copilot 等预设；可配置推理强度与工具选择
- [权限模式](docs/guide/modes.md)（`supervised` / `bypass`）、危险命令检测、路径沙箱、[智能体质量](docs/guide/agent-quality.md)、[行为不变量](docs/guide/invariants.md)、[完成门禁](docs/guide/gates.md)
- 用量与成本统计、`ggcode report`、[可观测性](docs/guide/observability.md)

## 平台

| 界面 | 平台 |
|------|------|
| CLI / TUI | macOS、Linux、Windows |
| [桌面端](docs/guide/desktop.md) | macOS、Windows、Linux |
| [移动端](docs/guide/mobile.md) | [iOS (App Store)](https://apps.apple.com/us/app/ggcode-mobile/id6770855612) · [Android (Google Play)](https://play.google.com/store/apps/details?id=gg.ai.ggcode.mobile) |
| [WebUI](docs/guide/webui.md) / [VS Code](docs/guide/vscode.md) | 任意浏览器 / VS Code、Cursor、VSCodium（Open VSX） |

## 文档

**从这里开始**
[新手指南](docs/guide/getting-started.md) · [安装指南](docs/guide/install.md) · [Linux 软件包](docs/guide/install-linux.md) · [CLI 参考](docs/guide/cli-reference.md) · [斜杠命令](docs/guide/slash-commands.md) · [配置参考](docs/guide/configuration.md) · [环境变量](docs/guide/environment-variables.md)

**使用 ggcode**
[模型配置](docs/guide/providers.md) · [权限模式](docs/guide/modes.md) · [Plain 模式](docs/guide/plain-mode.md) · [WebUI](docs/guide/webui.md) · [桌面端](docs/guide/desktop.md) · [移动端](docs/guide/mobile.md) · [项目记忆](docs/guide/project-memory.md) · [技能系统](docs/guide/skills.md) · [创建技能](docs/guide/create-skill.md) · [钩子](docs/guide/hooks.md) · [命令片段](docs/guide/command-snippets.md) · [工具宏](docs/guide/tool-macros.md) · [知识图谱](docs/guide/knowledge-graph.md) · [目标图谱](docs/guide/goal-graph.md) · [会话回忆](docs/guide/session-recall.md) · [代码搜索与索引](docs/guide/code-index.md) · [状态栏](docs/guide/statusline.md) · [Shell 补全](docs/guide/shell-completion.md)

**集成**
[MCP 服务器](docs/guide/mcp.md) · [gRPC 插件](docs/guide/grpc-plugins.md) · [IM 聊天软件](docs/guide/im-integration.md) · [ACP / 编辑器](docs/guide/acp.md) · [VS Code](docs/guide/vscode.md) · [任务委托](docs/guide/delegation.md) · [Git 工具](docs/guide/git-tools.md) · [Web 工具](docs/guide/web-tools.md) · [桌面控制](docs/guide/desktop-control-tool.md) · [移动设备](docs/guide/mobile-device-tool.md) · [CI/CD 状态](docs/guide/ci-cd-integration.md)

**Agent 与团队**
[多 Agent 模式](docs/guide/multi-agent-modes.md) · [持久化团队](docs/guide/persistent-teams.md) · [对等 Agent](docs/guide/peer-agents.md) · [A2A 协议](docs/guide/a2a.md) · [A2A 认证](docs/a2a-auth.md) · [局域网聊天](docs/guide/lan-chat.md)

**参考**
[完成门禁](docs/guide/gates.md) · [行为不变量](docs/guide/invariants.md) · [智能体质量](docs/guide/agent-quality.md) · [意图](docs/guide/intentions.md) · [可观测性](docs/guide/observability.md) · [项目脚手架](docs/guide/project-scaffolding.md) · [发布流程](docs/release-process.md)

内部实现：[Agent 循环设计](docs/design/agent-loop.md) · [架构](docs/ARCHITECTURE.md)

## 快速链接

- [官网](https://ggcode.dev) · [发布版本](https://github.com/topcheer/ggcode/releases)
- [报告问题](https://github.com/topcheer/ggcode/issues) · [功能建议](https://github.com/topcheer/ggcode/issues)

## 许可证

MIT
