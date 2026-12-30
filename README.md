# ggcode

<p align="center">
  <img src="ggcode_cli_banner_1775456774280.png" alt="ggcode" width="600" />
</p>

**English** | **[中文](README_zh-CN.md)**

ggcode is an AI coding agent that runs in the terminal. It reads and edits a codebase, runs commands, and ships code, with bring-your-own-model providers, resumable sessions and multi-agent coordination.

- **Agent with a full toolset** - file edits with undo, shell and background jobs, Git, LSP, ripgrep search, batch find-and-replace, semantic code search
- **Extensible** - MCP servers, gRPC plugins, skills, hooks, tool macros, project memory
- **Multi-agent** - sub-agents, persistent teams, peer agents, A2A protocol, LAN chat
- **Many surfaces** - TUI, `--plain` line-oriented frontend, WebUI, VS Code extension, desktop and mobile apps, IM chat apps
- **Any model** - OpenAI, Anthropic, Gemini, DeepSeek, Kimi, Copilot and other OpenAI-compatible endpoints

## Install

```bash
curl -fsSL https://ggcode.dev/install.sh | bash      # macOS / Linux
irm https://ggcode.dev/install.ps1 | iex             # Windows (PowerShell)
```

Both scripts install into the user directory without sudo or administrator rights. Homebrew, Linux packages and building from source: [Installation guide](docs/guide/install.md).

## Quick Start

```bash
cd your-project
ggcode              # first launch runs the setup wizard (API key, model)
# Type your request. /help lists the slash commands, /config opens the settings browser.
```

Next: [Getting Started](docs/guide/getting-started.md) · [CLI reference](docs/guide/cli-reference.md) · [Slash commands](docs/guide/slash-commands.md)

## Features

**Agent and tools**
- File edits with checkpoints (`undo_edit`), shell commands with background jobs, Git, LSP, grep/glob search, `batch_replace` across files, `file_ops` for delete/move/mkdir
- `code_search` (BM25, kept fresh by a [background index](docs/guide/code-index.md)), `code_health` complexity metrics, `scan_todos`
- `code_execution`: batch read-only tool calls in one sandboxed JavaScript loop
- `browser` (Chrome DevTools Protocol, no Node.js), `screenshot`, `desktop_control`, `mobile_device`, clipboard and image paste, `open_editor`

**Extensible**
- [MCP servers](docs/guide/mcp.md) (tools, prompts, resources, sampling, OAuth) and [gRPC plugins](docs/guide/grpc-plugins.md) written in any language
- [Skills](docs/guide/skills.md), [hooks](docs/guide/hooks.md), [tool macros](docs/guide/tool-macros.md), [command snippets](docs/guide/command-snippets.md)
- [Project memory](docs/guide/project-memory.md) (`AGENTS.md`, `GGCODE.md`, `CLAUDE.md`, Cursor/Windsurf/Cline rule files), auto-memory, [knowledge graph](docs/guide/knowledge-graph.md), [goal graph](docs/guide/goal-graph.md)
- Scheduled jobs (cron), reminders and background automation

**Agents and teams**
- Sub-agents and [persistent teams](docs/guide/persistent-teams.md) with a shared task board and review gate; [peer agents](docs/guide/peer-agents.md) sharing one Room
- [A2A protocol](docs/guide/a2a.md) between instances, [LAN chat](docs/guide/lan-chat.md) with zero-config mDNS discovery, [delegation](docs/guide/delegation.md) to external CLI agents, [ACP](docs/guide/acp.md) for JetBrains, Zed and other editors

**Surfaces**
- TUI (default) and `--plain` line-oriented [frontend](docs/guide/plain-mode.md); [WebUI](docs/guide/webui.md); [VS Code extension](docs/guide/vscode.md); [desktop](docs/guide/desktop.md) and [mobile](docs/guide/mobile.md) apps
- Daemon mode with [IM adapters](docs/guide/im-integration.md): QQ, Telegram, Discord, Slack, Feishu, DingTalk, WeChat, WeCom, WhatsApp, Signal, Matrix, Mattermost, IRC, Nostr, Twitch and more
- Non-interactive pipe mode (`ggcode -p "..."`), `--resume` and `--resume-picker`, cross-session `/search`, `ggcode serve` for GUI frontends

**Models and safety**
- [Providers](docs/guide/providers.md): built-in presets for Z.ai, OpenAI, Anthropic, Google Gemini, DeepSeek, Moonshot/Kimi, MiniMax, Groq, Mistral, Xiaomi MiMo, Aliyun Bailian, Volcengine Ark, GitHub Copilot and more; configurable reasoning effort and tool choice
- [Permission modes](docs/guide/modes.md) (`supervised` / `bypass`), dangerous-command detection, path sandbox, [agent quality](docs/guide/agent-quality.md), [invariants](docs/guide/invariants.md), [completion gates](docs/guide/gates.md)
- Usage and cost tracking, `ggcode report`, [observability](docs/guide/observability.md)

## Platforms

| Surface | Platforms |
|----------|-----------|
| CLI / TUI | macOS, Linux, Windows |
| [Desktop](docs/guide/desktop.md) | macOS, Windows, Linux |
| [Mobile](docs/guide/mobile.md) | [iOS (App Store)](https://apps.apple.com/us/app/ggcode-mobile/id6770855612) · [Android (Google Play)](https://play.google.com/store/apps/details?id=gg.ai.ggcode.mobile) |
| [WebUI](docs/guide/webui.md) / [VS Code](docs/guide/vscode.md) | Any browser / VS Code, Cursor, VSCodium (Open VSX) |

## Documentation

**Start here**
[Getting Started](docs/guide/getting-started.md) · [Installation](docs/guide/install.md) · [Linux packages](docs/guide/install-linux.md) · [CLI reference](docs/guide/cli-reference.md) · [Slash commands](docs/guide/slash-commands.md) · [Configuration](docs/guide/configuration.md) · [Environment variables](docs/guide/environment-variables.md)

**Using ggcode**
[Providers](docs/guide/providers.md) · [Permission modes](docs/guide/modes.md) · [Plain mode](docs/guide/plain-mode.md) · [WebUI](docs/guide/webui.md) · [Desktop](docs/guide/desktop.md) · [Mobile](docs/guide/mobile.md) · [Project memory](docs/guide/project-memory.md) · [Skills](docs/guide/skills.md) · [Create a skill](docs/guide/create-skill.md) · [Hooks](docs/guide/hooks.md) · [Command snippets](docs/guide/command-snippets.md) · [Tool macros](docs/guide/tool-macros.md) · [Knowledge graph](docs/guide/knowledge-graph.md) · [Goal graph](docs/guide/goal-graph.md) · [Session recall](docs/guide/session-recall.md) · [Code search and index](docs/guide/code-index.md) · [Status line](docs/guide/statusline.md) · [Shell completion](docs/guide/shell-completion.md)

**Integrations**
[MCP servers](docs/guide/mcp.md) · [gRPC plugins](docs/guide/grpc-plugins.md) · [IM chat apps](docs/guide/im-integration.md) · [ACP / editors](docs/guide/acp.md) · [VS Code](docs/guide/vscode.md) · [Delegation](docs/guide/delegation.md) · [Git tools](docs/guide/git-tools.md) · [Web tools](docs/guide/web-tools.md) · [Desktop control](docs/guide/desktop-control-tool.md) · [Mobile device](docs/guide/mobile-device-tool.md) · [CI/CD status](docs/guide/ci-cd-integration.md)

**Agents and teams**
[Multi-agent modes](docs/guide/multi-agent-modes.md) · [Persistent teams](docs/guide/persistent-teams.md) · [Peer agents](docs/guide/peer-agents.md) · [A2A protocol](docs/guide/a2a.md) · [A2A authentication](docs/a2a-auth.md) · [LAN chat](docs/guide/lan-chat.md)

**Reference**
[Completion gates](docs/guide/gates.md) · [Invariants](docs/guide/invariants.md) · [Agent quality](docs/guide/agent-quality.md) · [Intentions](docs/guide/intentions.md) · [Observability](docs/guide/observability.md) · [Project scaffolding](docs/guide/project-scaffolding.md) · [Release process](docs/release-process.md)

Internals: [Agent loop design](docs/design/agent-loop.md) · [Architecture](docs/ARCHITECTURE.md)

## Quick Links

- [Website](https://ggcode.dev) · [Releases](https://github.com/topcheer/ggcode/releases)
- [Report a bug](https://github.com/topcheer/ggcode/issues) · [Request a feature](https://github.com/topcheer/ggcode/issues)

## License

MIT
