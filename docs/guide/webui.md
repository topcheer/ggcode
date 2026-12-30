# WebUI (built-in web interface)

ggcode hosts a WebUI next to the agent: a React 19 + TypeScript + Vite + Tailwind app (`web/`) whose build output is embedded into the binary (`internal/webui/dist`, `go:embed`) and served by the same HTTP + WebSocket server in every frontend.

## Starting it

- The TUI and the daemon always start the WebUI on `127.0.0.1` (random port) behind a random token; there is no flag to turn it off. `/webui` prints and copies the URL (with its `#token=` fragment) and opens the WebUI panel; `--plain` does not start a WebUI.
- `ggcode serve` runs the same API for GUI frontends (see [CLI Reference](cli-reference.md#serve)).
- The address and token of a running instance are in its run file `~/.ggcode/run/<hash>.json` (`ggcode status` reads them).

Open the URL in a browser; the `#token=` fragment authenticates the first page load and is then removed from the address bar (`history.replaceState`) - it is never sent to the server.

## Features

- **Chat**: streaming Markdown, collapsible thinking blocks, pasted screenshots and images, tool cards whose header names the tool the way the TUI / IM / desktop do (`tool.DescribeTool`; MCP tools as `Server > Tool`), bodies rendered by category (shell block with `cat -n` file views, inline edit diffs, grouped grep hits, task / cron tables) with large output truncated (200 lines / 20k chars, "show all") and a raw-JSON toggle.
- **Sidebar** (collapsible with `⌘/Ctrl+B` at desktop widths; a drawer on narrow screens): sessions of the workspace, settings, share and tunnel entries; a connection status dot and the workspace name in the footer. `/`-commands from the chat go through the TUI's slash-command path (`POST /api/chat/commands`), so model, effort and mode switches and the queue behave exactly as in the terminal.
- **Queue mirror**: while the agent is busy, messages sent from the page enter the TUI queue and a banner lists the queued messages (`GET /api/chat/queue` snapshots; hidden cron prompts count in the terminal but not in the banner).
- **Composer**: `⌘/Ctrl+Enter` sends (plain `Enter` on touch devices), `Enter` / `Shift+Enter` inserts a newline, `@` opens the file / skill / agent mention picker.
- **Sub-agents**: delegation appears as `Spawn <target>` rows and a right-hand live stream of sub-agent and teammate deltas (`subagent_delta` / `subagent_done`, replayed after a reconnect).
- **Command palette** `⌘/Ctrl+K` (switch view / theme / new session / recent sessions), `⌘/Ctrl+N` new session.
- **Session switching** from the sidebar (`POST /api/sessions/switch`); a session busy in this instance answers 409, a session locked by another instance shows a lock with the owning PID.
- **Approvals and questionnaires**: `ask` decisions and `ask_user` questions appear as blocking banners at the top of the page; whichever frontend answers first (TUI, IM, mobile, browser) resolves it everywhere (`interaction` / `interaction_resolved` events).
- **Settings pages**: config (JSON editor), general (theme, font size, model, effort, mode, endpoint), vendors, MCP, IM, A2A, sessions, scheduled jobs (read-only).
- **Themes**: dark / light / system, chosen before the first frame; sidebar font size cycling.
- **Embed mode** for the [VS Code extension](vscode.md): `?embed=<host>` plus `?theme=dark|light`, `?view=settings`; link clicks are forwarded to the host via postMessage (`web/src/embed.ts`).
- **Mobile layout**: right-hand panels become full-screen drawers, touch devices send on `Enter`.
- **Read-only APIs**: `GET /api/workspace/files?q=` (file search), `GET /api/cron/jobs`, `GET /api/checkpoints`, `GET /api/tunnel/status`.

### Public tunnel (`/et`)

`/et on` publishes the running WebUI under a public https URL through etunnel (server default `wss://t.etun.uk/tunnel`, SDK `github.com/topcheer/etunnel`): the URL carries the `#token=` fragment; the free plan gives 4 h lifetime and 1 Mbps. `/et off` closes it, `/et show` prints status. `/et setup <subdomain> <token>` stores a paid-plan subdomain and API token in the `etunnel` config section; `/et login` runs the browser authorization flow and persists token, plan and custom-domain list. The sidebar has two entries for the same actions: *Share* (mobile share, QR + connect URL) and *Tunnel* (public URL). The etunnel server rejects clients that do not report a version or lag too many patch releases behind (`client_outdated`, with the upgrade URL); upgrade ggcode when `/et on` reports it.

## Fleet console (multi-agent Room)

With several main agents in the process ([peer agents](peer-agents.md)) the WebUI becomes the **fleet console** for the whole process - one URL (local or tunneled) for all of them:

- **Landing view = the Room**: the discussion stream (human / agent / system rows, assignments, join / leave notices) with a composer that posts as the human (`@name` mentions wake agents; a text starting with `/` is a command for the host, not a Room message), and the **agents list** (status, current tool, model, workspace, unread and approval badges; click to open an agent's panel). With only the `home` agent the chat page stays as before and offers *Room mode* (`/room`) and *+ new agent*; the console opens itself with the second agent.
- **Board tab**: plans grouped by task; the human can accept / reopen (with a note) delivered tasks, reassign tasks, delegate acceptance to the coordinator and drop a plan (with confirmation).
- **Agent panel**: that agent's full WebUI - live transcript (text, thinking, tool cards; the Room wake that started a turn shown as the user prompt), a composer that reaches the agent directly (not through the Room), and only that agent's approval cards. *Catch up* and *close* (two steps for a working agent) work from the panel and the list.
- **Room mode / name**: the header shows `Room . <name>` with a rename box (`/room setname`) and the Room mode switch (`/room`, `/room close` - closing deletes the Room's persisted state after confirmation).
- **New agent**: role (the name), charter, workspace (relative path; empty = a new worktree), model and a session picker with keyword search over all workspaces.
- Reconnect / refresh replays from a cursor kept in `sessionStorage`; agents no longer in the roster are removed; the status strip shows the connection state and the last action error.

The frames (`room_post`, `agent_spawn`, `agent_status`, `agent_text`, `board_update`, `fleet_focus`, `room_meta`, `fleet_replay_done`) and actions (`room_post`, `fleet_focus`, `room_mode`, `agent_spawn`, `agent_close`, `session_search`, `board_action`, `catch_up`, `user_message`, `interaction_response`) over `/api/chat/ws` are documented in [Multi-Agent Room](peer-agents.md#client-events); `GET /api/fleet` and `GET /api/fleet/board` load the roster and the plans on demand. Hosts without a fleet (daemon, peer agents off) send no fleet frames and the chat page is unchanged.

## Security

- The WebSocket upgrade checks the `Origin` header (cross-origin requests are refused) and requires the bearer token (header or query parameter).
- The runtime binds to `127.0.0.1` only; public access goes through `/et`, which keeps the auth fragment out of the tunnel target.

## Development

```bash
make webui-build            # web/ -> internal/webui/dist (go:embed; commit the dist)
make build-all              # webui-build + artifact sync + Go binary
make webui-dev              # Vite dev server on :5199, /api proxied to GGCODE_WEBUI_TARGET (default http://127.0.0.1:8090)
make webui-sync-artifacts   # dist/assets are gitignored; sync them explicitly after a frontend change
go build -tags goolm ./cmd/ggcode   # rebuild so the new dist is embedded
```

`internal/webui/dist` is build output - never edit it. Point `GGCODE_WEBUI_TARGET` at a live instance's port from its run file. Frontend render smoke test: `cd web && npm run test:render`. Design notes: `docs/archive/plans/webui-redesign-zcode-inspired-2026-11.md`.
