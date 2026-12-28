# ggcode Desktop

Native desktop application for macOS, Windows, and Linux.

## Overview

ggcode Desktop is built with [Wails](https://wails.io) (Go backend + React/WebView frontend). It provides a graphical interface for chat, configuration, and management alongside the same agent engine that powers the CLI.

## Installation

### macOS

Download the universal `.dmg` from [GitHub Releases](https://github.com/topcheer/ggcode/releases) or [ggcode.dev](https://ggcode.dev).

### Windows

```powershell
winget install gg.ai.ggcode-desktop
```

Or download the `.msi` installer (per-user or per-machine) from GitHub Releases.

### Linux

Download from GitHub Releases:

| Format | File |
|--------|------|
| Debian/Ubuntu | `.deb` |
| Fedora/RHEL | `.rpm` |
| Universal | `.AppImage` |

## Features

### Core
- **Chat interface** — visual chat with streaming responses, tool call visualization, and reasoning display
- **Session management** — create, switch, filter by workspace, and manage coding sessions
- **Multiple workspaces** — manage several projects side by side
- **Window state persistence** — window position, size, and maximized state are saved on exit and restored on next launch
- **Usage badge** — the status bar shows the active vendor's balance or
  main window usage (same data as the TUI sidebar and `/usage`; blank
  when the vendor has no usage endpoint)
- **System tray icon** — native macOS status bar item with quick actions (Show GGCode, New Session, Quit). Closing the window hides it to the tray; close again within 3 seconds to actually quit
- **Always-on-top pinning** — pin the window above other applications via title bar toggle

### Settings & Configuration
- **Config editor** — edit vendor, endpoint, model, API key, and permission settings through a structured UI
- **Provider picker** — switch between configured LLM providers visually
- **Permission modes** — switch between supervised and bypass (auto/autopilot are accepted legacy aliases)

### Integrations
- **MCP browser** — explore connected MCP servers, their tools, prompts, and resources
- **Language Servers (LSP)** — view detection status and install missing servers with one click (scope: user > global > project)
- **IM management** — configure, enable, disable, mute, and monitor IM adapters (QQ, Telegram, Discord, Slack, DingTalk, Feishu, etc.)
- **Etunnel public mapping** (#5574) — Settings > Integrations card that exposes this desktop instance on a public https domain via the built-in etunnel tunnel. Start/Stop/Status mirror the WebUI `/et` commands; **Setup** persists a paid subdomain + API token (`etunnel_subdomain` / `etunnel_token` in `~/.ggcode/desktop-config.json`). The tunnel targets a loopback-only embedded WebUI (127.0.0.1 + `#token` fragment — the auth fragment never enters the tunnel target), state flips push to the UI via the `etunnel:state` event, and shutdown tears the tunnel down cleanly. Browser login (paid accounts) is guided by the reply text.

### Collaboration
- **Room and agents** — when the workspace has a fleet of agents, the desktop lands on the Room (stream + agents list, Board tab, spawn dialog); see [Room and agents](#room-and-agents)
- **LAN Chat** — real-time messaging with other ggcode instances on your local network. Multi-room view with broadcast + DM rooms, unread badges, file attachments, and @agent message approvals. See [LAN Chat](./lan-chat.md).
- **Tunnel sharing** — share sessions to mobile devices via relay
- **Team board** — manage swarm teammates and task assignments
- **Sub-agent panels** — observe running sub-agents and their output

### Preview panel

A right-hand panel with two modes for everything you look at in a browser while coding:

- **Live** — your dev server rendered in an embedded frame, with native latency and HMR. When the agent starts a server with `start_command` (Vite, Next, CRA, uvicorn, Rails, `python -m http.server`, ...), ggcode reads the URL from its output, confirms the port really serves an HTML page, and opens the panel once per server per session — never stealing focus. Closing the panel remembers that server for the workspace; the policy dropdown in the panel header switches between **Auto (once per server)**, **Ask first** (a small prompt instead of opening) and **Never**. Several servers show up as chips (`:5173 · npm run dev`). Paste any URL in the address bar to preview it; pages that refuse framing (`X-Frame-Options` / CSP `frame-ancestors`) say so instead of showing a blank frame.
- **Agent** — a live mirror of the tab the agent drives with the built-in `browser` tool, so you watch exactly what it sees (same Chrome, same logins). Every `browser` call switches the panel to this mode; pin Live (the pin icon) when you want to keep watching your own app while the agent browses elsewhere. The mirror is read-only in this version; the agent's browser stays alive while you watch and is cleaned up three minutes after you close the panel. Each agent action (click, type, scroll, hover, select, drag, upload) is marked where it happens - a red ripple with a short caption such as `click #submit` - so you can follow what it is doing without reading the tool log. The Desktop / Tablet / Phone switch in the header resizes the agent's viewport so you can watch it work at a phone width. The mouse-pointer button turns on **Take control**: your clicks and scrolls on the mirror are forwarded to the agent's tab (a banner reminds you while it is on), which is handy for a login or captcha the agent cannot pass; the agent stays in charge and its next action goes wherever it decides.

Detection only covers servers the agent starts; servers started in your own terminal can be previewed by pasting their URL.

### Room and agents

When the workspace has a **fleet** of agents (the peer-agents model: every agent is a full runtime bound to its own workspace, sharing one **Room** and one **Board**), the desktop app shows the Room instead of a single chat:

- **Landing view = the Room.** The left side is the Room stream (posts, assignments, join / leave notices; rows that @mention you or are flagged `urgent` are highlighted), the right side the **agents list**: every agent with its status dot and word, the tool it is running *while it works*, its model and its workspace path, unread and approval badges. The `room` agent (the Room's host) and `home` (the workspace the app was started in) come first. With only the `home` agent the app looks exactly as before - unless **Room mode is on** (`/room`), which lands on the Room as the terminal and the browser do; the Room stays one click away (the Room button in the nav rail, or `Alt+R`).
- **Agent panels.** Click an agent (or press `Enter` on its row) to open its panel with a **"← Room"** button (`Alt+R` returns). The `home` agent's panel *is* the single-instance desktop UI (chat, sessions, settings, dialogs) under that header; the panel of an agent that runs elsewhere shows its live transcript (text, reasoning, tool calls and results; the text a Room wake started a turn with is shown as *woken in the Room*), its status card and a composer that addresses it in the Room as the human (`@name` is added for you - the hint above the composer says so; an `unavailable` agent's composer is disabled with the reason as placeholder). `Catch up` asks the Room agent for a progress digest (or the agent itself when clicked on its row); `×` closes an idle agent, a **working** one on the second click within 5 s. Posts you write in the Room reach the Room host (the `room` agent), which routes them - a post without an `@` goes to the agents it picks, `@name` addresses one; with no host (only `home`) they reach `home`, which carries the Room tools (`room_say`, `room_history`, …) and answers in the Room. A post that starts with `/` is a **command for the host**, not a message: `/room`, `/room close` and `/room setname <name>` act on the Room (the toggle in the header does the same), every other slash runs on the `home` chat and the app opens that chat where the answer or dialog appears (`/agent`, `/all` and `/continue` are terminal-only).
- **Board tab.** Plans grouped by task with owner / state / progress / blocked-by and age; delivered rows show the agent's summary and evidence. Human actions: **Accept**, **Reopen** with a note, **Reassign** / **Assign** to another agent (the Room wakes it with a mention), **Delegate acceptance** to the plan's coordinator (and take it back), **Drop plan**. `Alt+B` toggles the Board.
- **Spawn dialog.** Role, optional name, charter, the **workspace picker** (a path, relative to the host workspace, or a native directory picker; quick picks from the workspaces already in the roster) and the **session picker with keyword search** (the persisted sessions of that workspace; picking one resumes it - and decides the workspace when none is given; results carry the picker's request id, so fast typing never shows an older answer). Optional model override. When the host cannot spawn (see below) the dialog says so up front and its Submit stays disabled; a refused spawn is reported inside the dialog, not in the Room's error bar.
- **Stream and notifications.** The Room stream follows the bottom only while you are there; scrolled up, a *new messages* pill counts what arrived (click to jump). A Room post that @mentions you or is urgent, and an approval waiting on an agent, raise a native notification titled with the agent's name (`alice`, not "GGCode"); the home agent's own banners read `GGCode · home` once the fleet has other members. A broken connection and a refused action show in the console's status strip (the Room's send button is disabled while offline).

The desktop process hosts its own runtime as the `home` agent and shares the Room of the workspace with a `ggcode` TUI session started in the same directory: the Room log and the Board it left behind are what the desktop opens (replayed on start and again after a workspace switch - each replay replaces the previous Room, so two workspaces' Rooms never merge), and the agents that session persisted appear as *unavailable* with the reason. Building the runtime of a second agent inside the desktop process is not wired yet: until it is, the Room's Spawn button is labelled *Spawn unavailable* and the dialog explains why instead of failing after the form.

### Power Features
- **File browser** — fullscreen file browser with side-by-side preview
- **Command palette** — quick access to commands
- **Debug console** — view debug logs
- **Context panel** — inspect conversation context and token usage
- **Preview panel** (`⌘⇧P`) — see below
- **Onboarding wizard** — guided setup for first-time users
- **Session export** — export any session as Markdown or JSON via the sidebar context menu (right-click a session). Copy to clipboard or save to file. Also available from the command palette.
- **Global hotkey** — show or hide GGCode from any application with Option+Command+G (macOS). Toggle in Settings > Appearance.

## Auto-Update

ggcode Desktop checks for updates automatically and applies them on restart. No manual download required for subsequent versions.

## Keyboard Shortcuts

Common TUI keyboard shortcuts work in the desktop app's chat input. See [Slash Commands](./slash-commands.md) for the full list.

Desktop-specific shortcuts:

| Shortcut | Action |
|----------|--------|
| `⌘K` | Command palette |
| `⌘N` | New session |
| `⌘⇧[` | Previous session |
| `⌘⇧]` | Next session |
| `⌘⇧F` | Focus session search |
| `⌘B` | Toggle sidebar |
| `⌘.` | Toggle context panel |
| `⌘⇧P` | Toggle preview panel |
| `⌘⇧T` | Toggle theme |
| `⌘⇧S` | Share session (mobile tunnel) |
| `⌥⌘G` | Toggle window visibility (global, any app) |
| `⌘,` | Settings |
| `Alt+R` | Room / back to the Room from an agent panel (with a fleet; `Option+R` on macOS) |
| `Alt+B` | Board tab (with a fleet; `Option+B` on macOS) |
| `⌘+` / `⌘-` / `⌘0` | Zoom in / out / reset |
| `⌘1`-`⌘7` | Switch view (chat, files, IM, MCP, settings, debug, LAN chat) |
| `?` | Show keyboard shortcuts |

Behavior notes (v1.3.297):

- `⌘+` / `⌘-` / `⌘0` scale the whole interface (CSS zoom); the setting is persisted per install.
- `⌘7` opens LAN Chat and `⌘8` opens Scheduled Tasks (the nav rail labels follow the platform modifier: `⌘` on macOS, `Ctrl+` elsewhere).
- While an IME composition is active (for example Pinyin candidate selection), `Enter` and `Escape` keep their IME meaning - they never send the message or cancel the run.
- The tool-approval dialog takes keyboard focus when it opens: `Enter` = allow, `Shift+Enter` = always allow, `Esc` = deny, but only while focus is inside the dialog and never during the first 400 ms. Typing in the composer when an approval appears can no longer approve it.
- `⌘,` (Settings) and `⌘⇧P` (preview panel) work from every view, `⌘⇧[` / `⌘⇧]` switch sessions on every keyboard layout, and `⌘G` / `⌘⇧F` / `⌘.` / `⌘B` do what the shortcuts dialog says (hint audit 2026-12-28). On Windows and Linux the shortcuts dialog and the nav rail show `Ctrl+` instead of `⌘`.
- The command palette (`⌘K`) is the top layer: `Esc` closes only it, `j` / `k` type into its search box, the arrow keys move.
- The ask-user questionnaire and the tool-approval dialog are blocking layers: a click outside them does nothing (no cancel, no deny); answer and submit, or press Cancel / `Esc` (approval) explicitly.
- Fonts are bundled with the app (no network needed on first launch); Chinese text falls back to PingFang / Microsoft YaHei / Noto Sans CJK.
