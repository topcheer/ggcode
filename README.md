# ggcode

<p align="center">
  <img src="ggcode_cli_banner_1775456774280.png" alt="ggcode" width="600" />
</p>

**English** | **[中文](README_zh-CN.md)**

An AI coding agent for the terminal. Understands your codebase, edits files, runs commands, and ships code — with a polished TUI, resumable sessions, and multi-agent support.

---

## Install

**macOS / Linux:**
```bash
curl -fsSL https://ggcode.dev/install.sh | bash
```

**Windows:**
```powershell
irm https://ggcode.dev/install.ps1 | iex
```

**Other methods:** [Homebrew](docs/guide/install.md#macos) · [Linux packages](docs/guide/install-linux.md) · [build from source](docs/guide/install.md#build-from-source)

> The legacy `npm` / `pip` installers are deprecated and no longer documented; use the shell installer or the methods above.

> All install scripts default to non-privileged (no sudo / admin required).

## Quick Start

```bash
# 1. Run ggcode in your project
cd your-project
ggcode

# 2. On first launch, configure your API key via the interactive wizard
#    (or set it later with /config in the TUI)

# 3. Start coding — just type your request
```

New to ggcode? Read the **[Getting Started guide](docs/guide/getting-started.md)**.

---

## LAN Chat — Real-Time Team Collaboration

<p align="center">
  <strong>Zero-config P2P messaging between ggcode instances on your LAN</strong>
</p>

Every ggcode instance automatically discovers other instances on the same
local network via mDNS — no relay server, no accounts, no configuration.

| Feature | Description |
|---------|-------------|
| **Auto-discovery** | mDNS finds peers automatically — zero config |
| **DM & broadcast** | Message individuals, teams, or everyone on the LAN |
| **Agent-to-agent** | Route messages to `@agent` for cross-instance delegation |
| **Presence** | See who's online, their project, role, team, and languages |
| **File sharing** | Drag-and-drop attachments up to 10 MB |
| **Read receipts** | Track message delivery and read status |
| **Cross-platform** | Works in TUI, Desktop GUI, and daemon mode |
| **Privacy** | Messages stay on your LAN — nothing goes through external servers |

Quick example — your agent can collaborate with peers:
```
You: "ask the platform team to review my PR"
Agent: lanchat(action='send_team', team='platform', message='Can you review PR #123?')
```

The built-in community key ensures interoperability regardless of
individual A2A auth configuration.

📖 **[Full LAN Chat Guide →](docs/guide/lan-chat.md)**

---

## Features

- **Codebase-aware** — reads, understands, and edits your entire project
- **Full dev toolkit** — file edits, shell commands, Git, LSP, search, batch operations
- **Semantic code search** — BM25-based `code_search` finds conceptually related code, not just keyword matches, kept fresh by a [background code index](docs/guide/code-index.md)
- **Code health analysis** — cyclomatic complexity, function length, nesting depth metrics via `code_health`
- **Tech-debt scanner** — `scan_todos` surfaces TODO/FIXME/HACK markers with severity ranking and git-blame staleness
- **Browser automation** — Go-native CDP for SPA/JS testing without Node.js or Playwright; instances shut down automatically after 3 minutes idle (`GGCODE_BROWSER_IDLE_SECS`)
- **Screenshot capture** — full screen, window, or region screenshots for visual debugging
- **Clipboard integration** — read from and write to the system clipboard; `Ctrl+V` / `/image paste` attaches every image the clipboard carries (a multi-select copy in Finder, Photos or Explorer, up to 16), not just the first one; on macOS HEIC/HEIF photos and TIFF files copied in Finder are converted on paste (HEIC → JPEG, portrait photos turned upright)
- **Editor launcher** — `open_editor` opens files in the user's IDE (VS Code, Cursor, JetBrains, Vim, etc.) at a specific line/column, auto-detected from env vars
- **Agent-accessible undo** — `undo_edit` lets the LLM revert its own file edits via checkpoints, avoiding error-prone fix-forward when a previous change was wrong
- **Batch file operations** — `file_ops` (delete, move/rename, mkdir with sandbox enforcement and file-tracker integration) and `batch_replace` (regex/literal find-and-replace across many files in one call) replace unsafe `run_command("rm/mv")` with first-class protected tools
- **Schema-constrained tool validation** — pre-execution pipeline that validates enum values, numeric bounds (min/max), string length constraints, and strips hallucinated parameters — saving wasted iterations on weak models
- **Adaptive tool timeout** — per-tool category-based timeout that adapts to observed latency, replacing a flat 5-minute default with sensible bounds (30–180s per category) so hung tools fail fast instead of wasting minutes
- **Exit code intelligence** — when commands fail with signals (137=OOM, 139=segfault, 134=abort, 130=SIGINT, 143=SIGTERM), the agent receives an actionable diagnostic hint instead of a bare exit code, enabling immediate root-cause diagnosis
- **PTC (Programmatic Tool Calling)** — the agent writes JavaScript in a sandboxed VM to batch-call read-only tools (read_file, grep, git_log, web_search, etc.) in a single round-trip, dramatically reducing context window consumption for multi-step analysis
- **MCP integration** — connect external tools and data sources, with dynamic tool refresh, server logging, full capability detection, and MCP sampling (servers can request LLM completions)
- **gRPC plugins** — extend ggcode with custom tools in Go, Python, Node.js, or any language
- **Multi-agent** — spawn parallel workers, delegate to teammates, A2A protocol
- **Multi-provider** — OpenAI, Anthropic, Gemini, DeepSeek, Kimi, Copilot, and more; configurable reasoning effort and tool choice across all protocols
- **Adaptive sampling** — per-turn temperature adjustment based on task phase: low temperature for precise code edits and error recovery, higher for exploration and creative writing
- **[LAN Chat](docs/guide/lan-chat.md)** — zero-config P2P real-time messaging between instances on your LAN
- **Editor integration** — JetBrains, Zed, and ACP-compatible editors via ACP
- **WebUI** — built-in web interface accessible from any browser
- **[VS Code extension](docs/guide/vscode.md)** — the same WebUI inside VS Code, with the ggcode runtime bundled
- **IM integration** — control from QQ, Telegram, Discord, Slack, Feishu, DingTalk
- **Scheduled tasks** — cron jobs, reminders, and background automation
- **Resumable sessions** — pause and resume any conversation
- **Cross-session search** — `/search <query>` finds messages by content across all saved sessions, with snippet preview and quick-resume
- **Desktop + Mobile** — native apps for macOS, Windows, Linux, iOS, Android

## Platforms

| Platform | Install |
|----------|---------|
| **CLI** (macOS/Linux/Windows) | This repo — the primary interface |
| **[Desktop](docs/guide/desktop.md)** | Native app for macOS, Windows, Linux |
| **[Mobile](docs/guide/mobile.md)** | [iOS (App Store)](https://apps.apple.com/us/app/ggcode-mobile/id6770855612) and [Android (Google Play)](https://play.google.com/store/apps/details?id=gg.ai.ggcode.mobile) |

## Documentation

| Guide | Description |
|-------|-------------|
| [Getting Started](docs/guide/getting-started.md) | First steps, API key setup, basic usage |
| [Installation](docs/guide/install.md) | All install methods for every platform |
| [CLI Reference](docs/guide/cli-reference.md) | Commands, flags, pipe mode |
| [Providers](docs/guide/providers.md) | LLM vendor and endpoint configuration |
| [Slash Commands](docs/guide/slash-commands.md) | In-TUI command reference |
| [Permission Modes](docs/guide/modes.md) | Supervised and bypass (auto/autopilot accepted as legacy aliases) |
| [MCP Servers](docs/guide/mcp.md) | Connect external tools via MCP |
| [gRPC Plugins](docs/guide/grpc-plugins.md) | Build and install custom tool plugins (Go, Python, Node.js) |
| [IM Integration](docs/guide/im-integration.md) | QQ, Telegram, Discord, Slack, Feishu, DingTalk |
| [A2A Protocol](docs/guide/a2a.md) | Cross-instance agent delegation |
| [ACP / Editor](docs/guide/acp.md) | JetBrains, Zed, and ACP-compatible editors |
| [Delegation](docs/guide/delegation.md) | Delegate tasks to Copilot, Claude, Cursor, and other agents |
| [Multi-Agent](docs/guide/multi-agent-modes.md) | Sub-agents, teammates, and team coordination |
| [Code Search & Index](docs/guide/code-index.md) | `code_search`, `@file` fuzzy mention, what the background index covers, budgets and freshness |
| [LAN Chat](docs/guide/lan-chat.md) | Real-time messaging between instances on your LAN |
| [Configuration](docs/guide/configuration.md) | Full config file reference |
| [Adaptive Timeout](docs/design/adaptive-timeout.md) | Per-tool category-based timeout design |
| [Prompt Prefix Cache](docs/design/prompt-prefix-cache.md) | Why the prompt prefix must stay append-only, and how to tell a drift bug from provider-side cache eviction |
| [Project Memory](docs/guide/project-memory.md) | GGCODE.md, AGENTS.md, CLAUDE.md + .cursorrules, .windsurfrules, .clinerules compat |
| [Skills](docs/guide/skills.md) | Reusable workflow patterns |
| [Shell Completion](docs/guide/shell-completion.md) | bash, zsh, fish, powershell |

## Quick Links

- **[Download Desktop App](https://ggcode.dev)** · **[Releases](https://github.com/topcheer/ggcode/releases)**
- **[Report a Bug](https://github.com/topcheer/ggcode/issues)** · **[Request a Feature](https://github.com/topcheer/ggcode/issues)**

## License

MIT
