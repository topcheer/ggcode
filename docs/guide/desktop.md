# ggcode Desktop

Native desktop application for macOS, Windows and Linux, built with [Wails](https://wails.io) (Go backend + React/WebView frontend) around the same agent engine as the CLI.

## Installation

| Platform | Source |
|----------|--------|
| macOS | universal `.dmg` from [GitHub Releases](https://github.com/topcheer/ggcode/releases) or [ggcode.dev](https://ggcode.dev) |
| Windows | `winget install gg.ai.ggcode-desktop`, or the `.msi` installer (per-user or per-machine) from GitHub Releases |
| Linux | GitHub Releases: `.deb` (Debian/Ubuntu), `.rpm` (Fedora/RHEL), `.AppImage` |

ggcode Desktop checks for updates automatically and applies them on restart.

## Features

### Core

- **Chat**: streaming responses, tool call visualization, reasoning display; sub-agent panels show running sub-agents and their output.
- **Sessions and workspaces**: create, switch and filter sessions by workspace; several projects side by side; session export as Markdown or JSON (sidebar context menu or the command palette; copy or save to file).
- **Window state** (position, size, maximized) is restored on the next launch; **always-on-top pinning** from the title bar.
- **Usage badge**: the status bar shows the active vendor's balance or coding-plan usage (same data as the TUI sidebar and `/usage`; blank when the vendor has no usage endpoint).
- **System tray** (macOS status bar item: Show GGCode, New Session, Quit): closing the window hides it to the tray; close again within 3 seconds to quit.
- **Global hotkey**: show or hide GGCode from any application with `⌥⌘G` (macOS; toggle in Settings > Appearance).
- **Command palette**, **debug console**, **context panel** (conversation context and token usage), **fullscreen file browser** with side-by-side preview, **onboarding wizard**.

### Settings and integrations

- **Config editor and provider picker**: vendor, endpoint, model, API key and permission mode (`supervised` / `bypass`; `auto` / `autopilot` are legacy aliases).
- **MCP browser**: connected servers with their tools, prompts and resources (OAuth login / reset per server - see [MCP](mcp.md#oauth)).
- **Language servers**: detection status and one-click install (scope: user > global > project).
- **IM management**: configure, enable, disable, mute and monitor adapters - see [IM Integration](im-integration.md).
- **Etunnel public mapping** (Settings > Integrations): exposes this instance on a public https domain through the built-in etunnel tunnel. Start / Stop / Status mirror `/et`; **Setup** persists a paid subdomain + API token (`etunnel_subdomain` / `etunnel_token` in `~/.ggcode/desktop-config.json`). The tunnel targets the loopback-only embedded WebUI (`#token` fragment never enters the target); state changes arrive as `etunnel:state` events and shutdown tears the tunnel down.
- **LAN Chat**: messaging with other ggcode instances on the local network (broadcast + DM rooms, unread badges, attachments, `@agent` approvals) - see [LAN Chat](./lan-chat.md).
- **Tunnel sharing** to mobile devices and the **team board** for swarm teammates.

### Preview panel

A right-hand panel with two modes:

- **Live**: your dev server in an embedded frame. When the agent starts a server with `start_command` (Vite, Next, CRA, uvicorn, Rails, `python -m http.server`, ...), ggcode reads the URL from its output, checks that the port serves HTML and opens the panel once per server per session without stealing focus; several servers appear as chips (`:5173 . npm run dev`). The header policy switches between **Auto (once per server)**, **Ask first** and **Never**. Paste any URL in the address bar (servers started in your own terminal included); pages that refuse framing (`X-Frame-Options` / CSP `frame-ancestors`) say so.
- **Agent**: a live mirror of the tab the `browser` tool drives (same Chrome, logins included); every `browser` call switches to this mode, the pin keeps Live. Each agent action is marked where it happens (red ripple, `click #submit`); Desktop / Tablet / Phone resize the agent's viewport; **Take control** (mouse-pointer button) forwards your clicks and scrolls to the agent's tab for a login or captcha. The mirror is read-only; the agent's browser is cleaned up three minutes after the panel closes.

### Room and agents

With a **fleet** of agents ([peer agents](peer-agents.md): every agent is a full runtime bound to its own workspace, sharing one **Room** and one **Board**) the desktop shows the Room instead of a single chat:

- **Landing view = the Room**: the Room stream on the left (posts, assignments, join / leave notices; rows that @mention you or are `urgent` are highlighted), the **agents list** on the right (status, the tool it is running, model, workspace, unread and approval badges; `room` and `home` first). With only `home` the app looks as before unless **Room mode** is on (`/room`); the Room is one click away (nav rail, `Alt+R`).
- **Agent panels** (`Enter` on a row, `← Room` / `Alt+R` back): `home`'s panel is the single-instance UI; another agent's panel shows its live transcript (the Room wake shown as *woken in the Room*), status card and a composer that addresses it as the human (`@name` added for you). *Catch up* asks the Room agent for a digest; `x` closes an idle agent, a working one on the second click within 5 s. A post starting with `/` is a command for the host: `/room`, `/room close`, `/room setname <name>` act on the Room, every other slash runs on the `home` chat (`/agent`, `/all`, `/continue` are terminal-only).
- **Board tab** (`Alt+B`): plans grouped by task with owner / state / progress / blocked-by / age; **Accept**, **Reopen** with a note, **Reassign** / **Assign**, **Delegate acceptance** (and take it back), **Drop plan**.
- **Spawn dialog**: role, optional name, charter, the workspace picker (a path relative to the host workspace, a native directory picker, or a quick pick from the roster) and the session picker with keyword search (picking one resumes it and decides the workspace when none is given); optional model override. When the host cannot spawn the dialog says so and Submit stays disabled; a refused spawn is reported inside the dialog.
- **Stream and notifications**: the stream follows the bottom only while you are there (a *new messages* pill counts what arrived); mentions, urgent posts and pending approvals raise native notifications titled with the agent's name (`GGCode . home` for the home agent once the fleet has other members); connection and action errors show in the status strip (send is disabled while offline).

The desktop hosts its own runtime as `home` and shares the Room of the workspace with a `ggcode` TUI started in the same directory: the Room log and Board left behind are replayed on start and after a workspace switch (each replay replaces the previous Room), and agents that session persisted show as *unavailable* with the reason. Building a second agent's runtime inside the desktop process is not wired yet: the Spawn button reads *Spawn unavailable* and the dialog explains why.

## Keyboard shortcuts

The TUI shortcuts work in the chat input ([Slash Commands](./slash-commands.md)). Desktop-specific (`⌘` on macOS, `Ctrl+` elsewhere):

| Shortcut | Action |
|----------|--------|
| `⌘K` | Command palette |
| `⌘N`, `⌘⇧[` / `⌘⇧]`, `⌘⇧F` | New session; previous / next session; session search |
| `⌘B`, `⌘.`, `⌘⇧P`, `⌘⇧T` | Sidebar; context panel; preview panel; theme |
| `⌘⇧S` | Share session (mobile tunnel) |
| `⌥⌘G` | Toggle window visibility (global, any app) |
| `⌘,` | Settings |
| `Alt+R`, `Alt+B` | Room / back to the Room from an agent panel; Board tab (with a fleet) |
| `⌘+` / `⌘-` / `⌘0` | Zoom in / out / reset (CSS zoom, persisted per install) |
| `⌘1`-`⌘8` | Switch view: chat, files, IM, MCP, settings, debug, LAN chat, scheduled tasks |
| `?` | Shortcuts dialog |

Behavior notes:

- During an IME composition (Pinyin candidates) `Enter` and `Escape` keep their IME meaning - they never send or cancel.
- The tool-approval dialog takes focus when it opens: `Enter` = allow, `Shift+Enter` = always allow, `Esc` = deny, only while focus is inside it and never during the first 400 ms; typing in the composer cannot approve.
- `⌘,` and `⌘⇧P` work from every view; `⌘⇧[` / `⌘⇧]` switch sessions on every layout.
- The command palette (`⌘K`) is the top layer: `Esc` closes only it; `j` / `k` type into its search, arrows move.
- The approval dialog and the ask-user questionnaire are blocking: a click outside does nothing; answer and submit, or Cancel / `Esc`.
- Fonts are bundled; Chinese text falls back to PingFang / Microsoft YaHei / Noto Sans CJK.
