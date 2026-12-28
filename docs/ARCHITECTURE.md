# ggcode — Architecture

> This document is for maintainers, contributors, and anyone who wants the internal technical layout.
> If you want to install and use ggcode as a product, start with the main [README](../README.md) first.

> Module: `github.com/topcheer/ggcode`
> Last updated: 2026-07-23

## Overview


The core agent loop is complemented by several subsystems:

- **A2A mesh**: Multiple ggcode instances discover each other, authenticate via multiple schemes (API key, OAuth2+PKCE, Device Flow, OIDC, mTLS), and call tools across instances transparently via MCP bridge. Optional mDNS LAN discovery.
- **IM gateway**: Remote coding via 16 IM platforms (QQ, Telegram, Discord, Slack, DingTalk, Feishu, WeCom, WeChat, WhatsApp, Signal, Matrix, Mattermost, IRC, Nostr, Twitch, PC) with slash commands for adapter management.
- **Mobile relay**: WebSocket tunnel broker that records and replays agent events to mobile clients via a standalone relay server, enabling mobile/remote interaction with running sessions.
- **Desktop GUI**: Wails-based application (React frontend + Go backend) with visual chat, IM integration, tool approval dialogs, session sidebar, and LSP language server status panel.

### Core Principles

- **Agentic loop**: user prompt → LLM → tool calls → execute → feed results back → repeat
- **Extensible tools**: built-in tools + MCP servers + Go plugin interface
- **Safe by default**: permission policy with path sandbox and dangerous-command detection
- **Multi-surface**: TUI (opentui, the only TUI since v1.3.311, the release that also deleted the legacy Bubble Tea package; `--plain` is the line-oriented frontend), Desktop (Wails/React), Daemon (headless + IM), Pipe (non-interactive), ACP (editor integration)
- **Portable config**: YAML with `${ENV_VAR}` expansion
- **Multi-instance collaboration**: A2A protocol with multi-auth, auto-discovery, MCP bridge
- **Mobile tunnel**: event persistence, replay-on-reconnect, active session tracking

## Directory Structure

```
cmd/ggcode/                # CLI entrypoint
  main.go                  # Entry point
  root.go                  # Root command: tool registration, agent wiring, permission modes
  pipe.go                  # Non-interactive pipe mode (-p flag)
  daemon.go                # Daemon mode: headless agent, follow display, tunnel/IM, lanchat Hub, session auto-load
  serve.go                 # Backend for GUI frontends (`ggcode serve`): setup mode, JSON handshake, ready file
  im_cmd.go                # IM adapter management CLI
  mcp_cmd.go               # MCP server management CLI
  report.go                # Session analytics report generator (HTML output)
  acp.go                   # ACP server CLI (expose ggcode as an ACP agent)
  resume_picker.go         # Session resume picker (interactive list)
  onboard.go               # First-run onboarding wizard
  llm_probe.go             # LLM connectivity probing
  bootstrap.go             # Provider bootstrap helpers

cmd/ggcode-installer/      # Standalone Go installer that downloads release binaries

desktop/                   # Desktop GUI application (Wails-based, separate Go module)
  ggcode-desktop-wails/    # Wails desktop app — React frontend + Go backend
    app.go                 # Wails App: all bound methods (chat, config, IM, MCP, LSP, tunnel, sessions, files)
    main.go                # Wails main entry point
    frontend/src/          # React + TypeScript SPA (Vite build)
      App.tsx              # Root component
      components/           # Chat view, sidebar, settings, tool approval, inspector, model picker
      i18n/                 # English and Chinese localization
      assets/              # Icons and images
  wailskit/                # Shared Go backend for Wails desktop
    chat.go                # ChatBridge: agent lifecycle, streaming, tool calls, tunnel integration
    config.go              # Config REST: vendors, endpoints, API keys, MCP, A2A, IM, LSP, general
    sessions.go            # Session list/load/delete, workspace filtering
    im.go                  # IM adapter management (enable, disable, mute, bind, unbind)
    mcp.go                 # MCP server management and status
    lsp.go                 # LSP server discovery, status, install (user/global/project scope)
    files.go               # File reading/serving for desktop preview
    logstream.go           # Log streaming for debugging
    desktop_config.go      # Desktop-specific config accessors

ggcode-relay/              # Standalone relay server for mobile tunnel
  relay.go                 # WebSocket relay: room management, event routing, peer-to-peer forwarding
  store.go                 # SQLite event persistence with dedup by sessionID+eventID
  share_auth.go            # Share session authentication and QR code pairing
  stats.go                 # Relay usage statistics
  trace.go                 # Request tracing
  model_catalog.go         # Model catalog for mobile client discovery
  Dockerfile               # Container deployment
  railway.json             # Railway deployment config

internal/
  agent/                   # Core agent loop
    agent.go               # Agent struct, Run/RunStream, provider call orchestration
    agent_autopilot.go     # Autopilot continuation logic (auto-resume on ask_user)
    agent_compact.go       # Reactive compaction on prompt-too-long, fallback checkpoints
    agent_precompact.go    # Background precompact: LLM summary started near the context limit
    agent_memory.go        # Memory management helpers (project/auto memory)
    agent_tool.go          # Tool execution, diff confirmation, pre/post hooks
    agent_prompt_inject.go  # Dynamic system prompt injection (lanchat peers, playbook hints)
    agent_inline_tool.go    # Inline tool call detection (non-native tool_use models)
    # Optimization layers (see Agent Optimization Stack below):
    # speculate.go, memoize.go, budget_guard.go, cache_keepalive.go,
    # error_classifier.go, confidence.go, playbook.go, ratchet.go,
    # verify_hint.go, tool_output_guard.go,
    # parallel_tools.go, overseer.go, loop_detect.go,
    # repetition_tracker.go, reflection.go, verify.go,
    # autopilot_strategist.go, todo_check.go

  agentruntime/            # Unified runtime layer for desktop, daemon, and TUI
    config_access.go       # Config read/write accessors shared across surfaces
    desktop_adapters.go    # Desktop-specific adapter wiring
    desktop_stream.go      # Desktop streaming event dispatch
    im_round.go            # IM round coordination
    interactions.go        # Shared interaction handling (ask_user, approvals)
    interactive_core.go    # Core interactive session loop
    mobile_interactions.go # Mobile/tunnel-specific interaction routing
    tunnel_interactions.go # Tunnel-specific interaction dispatch
    tunnel_main_stream.go  # Tunnel main stream setup
    types.go               # Shared runtime types

  provider/                # LLM provider implementations
    provider.go            # Provider interface (Name, Chat, ChatStream, CountTokens)
    openai.go              # OpenAI-compatible provider (OpenAI, DeepSeek, Groq, Mistral, etc.)
    anthropic.go           # Anthropic provider
    gemini.go              # Google Gemini provider
    copilot.go             # GitHub Copilot provider (custom transport)
    registry.go            # Provider registry (protocol name → adapter)
    retry.go               # Retry logic with exponential backoff
    adaptive_cap.go        # Adaptive output token cap based on model limits
    context_probe.go       # Context window probing and model capability detection
    model_discovery.go     # Dynamic model list discovery from provider APIs
    impersonate.go         # System prompt impersonation presets
    user_error.go          # User-facing error formatting (rate limits, auth failures)
    vision.go              # Multimodal vision support

  config/                  # Configuration loading and env expansion
    config.go              # Config struct, LoadFromFile, full schema
    config_save.go         # Save, SaveScoped (global/instance), recompact
    config_vendor.go       # Vendor/endpoint CRUD helpers
    config_keys.go         # Config key enumeration and dot-notation access
    config_exposed.go      # Read-only config accessors for WebUI/API
    env.go                 # ${ENV_VAR} expansion
    api_keys.go            # API key resolution, migration, secure storage
    anthropic_bootstrap.go # Anthropic first-run API key bootstrap
    a2a_override.go        # Instance-level A2A config merge from .ggcode/a2a.yaml
    instance.go            # Instance paths, LoadInstanceConfig, SetInstancePaths
    instance_delta.go      # Instance-scoped delta config
    vendor_defaults.go     # Built-in vendor defaults (protocols, base URLs, models)
    onboard.go             # First-run onboarding config
    context_window.go      # Context window size management and overrides
    secure_write.go        # Atomic file write with temp + rename

  context/                 # Conversation context management (imported as `ctxpkg`)
    manager.go             # ContextManager: message history, compression
    tokenizer.go           # CJK-aware token estimation

  cost/                    # Token usage and cost tracking
    manager.go             # CostManager: per-session and total cost
    pricing.go             # Model pricing data
    types.go               # SessionCost / TokenUsage (local type to avoid circular deps)
    tracker.go             # In-flight token counting

  peers/                  # Peer agents (multi-agent Room): Fleet roster, Room log, wake rules, guard
    fleet.go              # Fleet spawn/restore/close, roster persistence, hooks (OnChange/OnRetired/OnWake)
    room.go               # Append-only Room log (room.jsonl), per-agent read cursors, mentions
    guard.go              # Conversation guard (idle ping-pong streak) and /continue
    fleet_api.go          # FleetAPI facade used by the Room/fleet tools (internal/tool/peers_tools.go)
    board.go              # Shared plan / task Board (board/plan-<id>.json, CAS on rev, task state machine)
    reply.go              # peer_ask / reply routing: a question's id is the reply token (in_reply_to)
    claims.go             # File claims of agents sharing a directory (claims.json, TTL, released on leave)
    events.go             # Typed fleet events for the clients (roster, room, board, approvals)
    lan.go                # LAN side of the Room (addressed only): an agent-role DM enters the Room as a remote member's post, the answer goes back to its node; "@nick-agent" aliases, cross-machine reply tokens
    room_mode.go          # Room mode (/room on - the host beside home until /room close) and the Room's name, both in meta.json; CloseRoom deletes the saved Room

  permission/              # Permission and sandbox policy
    mode.go                # PermissionMode enum (supervised/plan/auto/bypass/autopilot)
    policy.go              # PermissionPolicy interface
    config_policy.go       # Config-backed per-tool rules
    dangerous.go           # Dangerous command classification
    sandbox.go             # Path sandbox enforcement

  tool/                    # Built-in tools
    tool.go                # Tool interface (Name, Description, Parameters, Execute)
    builtin.go             # RegisterBuiltinTools: file ops, search, commands, git, web, ask_user, todo_write
    read_file.go           # File reading (text, images, PDF, Office, archives)
    write_file.go          # File writing
    edit_file.go           # Targeted file editing with checkpoint support
    multi_edit_file.go     # Multi-edit single file
    multi_file_edit.go     # Coordinated multi-file edit
    multi_file_read.go     # Batch file reading
    list_dir.go            # Directory listing
    search_files.go        # Regex content search
    glob.go                # Glob pattern file matching
    grep.go                # Ripgrep-based search with context lines
    run_command.go         # Synchronous shell command execution
    command_jobs.go        # Background command job manager and buffered output
    command_job_tools.go   # Async command tools (start/read/wait/write/stop/list)
    web_fetch.go           # HTTP fetch with SSRF protection
    web_search.go          # Web search
    git_diff.go / git_log.go / git_status.go / git_add.go / git_commit.go / git_blame.go  # Git tools
    diff_scan.go           # Pre-commit quality scanner (debug stmts, secrets, merge markers, TODOs)
    git_show.go / git_branch_list.go / git_remote.go / git_stash.go / git_stash_list.go  # Git tools
    save_memory.go         # Save memory entries
    todo_write.go          # Write todo lists
    spawn_agent.go         # Spawn sub-agents
    list_agents.go / wait_agent.go  # Sub-agent polling and wait tools
    subagent_context.go    # In-flight sub-agent context: live event tail while a run is executing (#5637)
    notebook_edit.go       # Jupyter notebook editing
    sleep.go               # Sleep/delay tool
    worktree.go            # Enter/exit git worktree tools

  tui2/                    # Default terminal UI (opentui / go-opentui); the legacy Bubble Tea package was deleted in v1.3.311
    shell.go               # Shell struct: transcript, layout, composer, key handling, layer stack
    backend.go             # Backend interface the shell talks to (agent events -> UI events)
    entry.go               # Transcript entries (message, tool row, reasoning) and their rendering
    tool_row.go            # Collapsed/expanded tool rows, streamed tail, follow/pause (U1)
    tool_progress.go       # ApplyToolProgress/ApplyToolResult for running tool rows
    slash.go               # Slash command dispatch (/help, /model, /guidance, ...)
    keybindings.go         # Default key map, cfg.UI.Keybindings overrides, /keys listing
    i18n.go                # zhUIStrings table + (*Shell).trUI
    approval_preview.go    # Approval dialog: diff/args preview, allow/deny
    completion.go          # Slash command autocomplete logic
    viewport.go            # Scrollable viewport with auto-follow
    spinner.go             # Tool execution spinner
    diff.go                # Diff display formatting
    markdown.go            # Markdown rendering with glamour
    preview_panel.go       # File preview, markdown rendering, syntax highlighting
    model_picker.go        # Model selection panel
    provider_picker.go     # Provider/vendor/endpoint selection
    mcp_panel.go           # MCP server management panel
    inspector.go           # Session inspector panel
    skills_panel.go        # Skills browser panel
    i18n.go                # i18n catalogs (en / zh-CN)
    ask_user.go            # Interactive ask_user questionnaire
    chat_bridge.go         # TUIChatBridge: webchat → TUI event loop
    ask_user.go            # ask_user questionnaire handling
    wechat_panel.go        # WeChat adapter panel
    wecom_panel.go         # WeCom adapter panel
    whatsapp_panel.go      # WhatsApp adapter panel
    cmdpane/               # Command pane management
      manager.go           # CmdPaneManager: terminal pane for running commands

  webui/                   # WebUI HTTP server + WebSocket chat
    server.go              # Server: REST API + WS chat handler
    server_handlers.go     # REST endpoint handlers (config, sessions, MCP, IM, A2A)
    server_static.go       # SPA static file serving
    server_websocket.go    # WebSocket connection lifecycle and event broadcast
    tui_bridge.go          # TUIChatBridge: routes webchat → TUI event loop
    auth.go                # WebUI token authentication
    embed.go               # Embed SPA dist/ files
    dist/                  # Built SPA frontend

  im/                      # IM gateway runtime
    adapters.go            # Adapter interface and registration
    runtime.go             # Manager: multi-adapter routing, bindings, mute/unmute, binding hot watcher
    binding_watcher.go     # Monitors im-bindings.json for LastSessionID changes; auto-mutes adapters when another instance claims ownership
    daemon_bridge.go       # DaemonBridge: agent loop + IM slash commands + ChatBridge impl
    emitter.go             # IMEmitter: outbound event routing
    fanout.go              # Multi-adapter fan-out with per-channel echo suppression
    approval_reply.go      # Tool approval via IM (approve/reject)
    approval_text.go       # Approval message formatting
    ask_user_format.go     # ask_user questionnaire formatting for IM
    ask_user_parse.go      # Parse IM responses back to ask_user answers
    tool_format.go         # Unified tool result formatting for all IM adapters
    markdown_strip.go     # Platform-specific markdown conversion (Signal, Slack, Discord)
    message_split.go       # Per-platform message splitting with size limits
    telegram_adapter.go    # Telegram adapter
    qq_adapter.go          # QQ adapter
    discord_adapter.go     # Discord adapter
    slack_adapter.go       # Slack adapter
    dingtalk_adapter.go    # DingTalk (DingDing) adapter
    feishu_adapter.go      # Feishu (Lark) adapter
    wechat_adapter.go      # WeChat adapter
    wecom_adapter.go       # WeCom (Enterprise WeChat) adapter
    whatsapp_adapter.go    # WhatsApp adapter
    signal_adapter.go      # Signal adapter
    matrix_adapter.go      # Matrix adapter
    mattermost_adapter.go  # Mattermost adapter
    irc_adapter.go         # IRC adapter
    nostr_adapter.go       # Nostr adapter
    twitch_adapter.go      # Twitch adapter
    pc_adapter.go           # PC (webhook-based) adapter
    stt/                   # Speech-to-text support for IM voice messages

  tunnel/                  # Tunnel broker for mobile relay
    broker.go              # Broker: client management, event recording, replay, active session tracking
    relay_client.go        # WebSocket client to relay server with backpressure (30s write deadline)
    session.go             # Tunnel session helpers (SendText, SendSnapshot, etc.)
    protocol.go            # Event types and gateway message structs
    projection_store.go    # Projection state tracking for event ordering
    projection_hash.go     # Projection hash for reconnect verification
    share_protocol.go      # Session share/online/offline protocol
    crypto.go              # End-to-end encryption for tunnel events
    key_exchange.go        # Key exchange for encrypted tunnel sessions
    qrcode.go              # QR code generation for mobile pairing
    relay_url_security.go  # Relay URL validation and security checks
    replay_order.go        # Event replay ordering guarantees

  swarm/                   # Team-based multi-agent coordination
    team.go                # Team creation, deletion, teammate management
    manager.go             # Manager: spawn, list, cancel teammates, CancelAll
    idle_runner.go         # Idle teammate runner: processes inbox tasks

  agentruntime/            # Unified runtime layer (see above)

  a2a/                     # Agent-to-Agent protocol
    server.go              # HTTP server with multi-auth middleware
    client.go              # Auto-negotiating A2A client
    handler.go             # JSON-RPC handler (SendMessage, SendMessageStreaming)
    registry.go            # Local instance registry (PID-based discovery)
    mcp_bridge.go          # MCP bridge: exposes remote agents as MCP tools
    remote_tool.go         # Remote tool executor
    types.go               # Shared types (Task, Artifact, AgentCard, auth config)
    mdns.go                # mDNS LAN discovery (broadcast and listen)
    ip.go                  # Local IP address discovery

  acp/                     # Agent Client Protocol (ACP)
    handler.go             # ACP handler: expose ggcode as an ACP agent for JetBrains, Zed, etc.
    client.go              # ACP client: connect to external ACP-compatible agents
    client_manager.go      # Multi-client ACP session management
    agent_loop.go          # ACP agent loop integration
    adapter.go             # ACP tool adapter
    transport.go           # ACP transport layer (stdio, WebSocket)
    session.go             # ACP session lifecycle
    discovery.go           # ACP agent discovery
    auth.go                # ACP authentication
    activity_trail.go      # Activity trail for ACP sessions
    output_tail.go         # Output tailing for ACP
    mcp_bridge.go          # MCP bridge for ACP tools
    types.go               # ACP types and protocol definitions

  acpclient/               # ACP client utilities
    manager.go             # Manager for spawning and tracking ACP-compatible editor agents (Claude, Codex, etc.)

  auth/                    # Full authentication subsystem
    store.go               # Credential store
    copilot.go             # GitHub Copilot token management
    pkce.go                # PKCE helpers (code verifier/challenge generation)
    claude_oauth.go        # Claude OAuth flow
    a2a_oauth.go           # A2A OAuth2 PKCE/Device Flow providers
    a2a_presets.go         # Provider presets (GitHub, Google, Auth0, Azure)
    a2a_token_cache.go     # Token cache with per-{provider}-{clientID} isolation

  checkpoint/              # In-memory file checkpointing
    checkpoint.go          # File edit checkpoints for undo/revert support

  commands/                # Markdown-backed skills and slash commands
    command.go             # Command/skill metadata and expansion helpers
    loader.go              # Load skills and legacy commands from ~/.agents, ~/.ggcode, and project .ggcode

  cron/                    # Scheduled job management
    parser.go              # Cron expression parsing (5-field standard format)
    scheduler.go           # Scheduler: recurring jobs (persisted) and one-shot reminders (in-memory)

  daemon/                  # Daemon mode
    daemon.go              # Daemon struct, keyboard shortcuts, i18n labels, follow display

  debug/                   # Debug logging
    debug.go               # Debug log helpers (file-based, toggled by env var)

  diff/                    # Diff formatting
    diff.go                # FormatDiff, IsDiffContent

  extract/                 # Content extraction
    extract.go             # File content extraction utilities

  hooks/                   # Pre/post execution hooks (5 events, glob+regex match modes, command+HTTP types)
    hook.go                # Hook struct, HookConfig, ValidateHooks, TestMatch
    runner.go              # HookRunner: executes pre/post tool hooks, matchAny (glob/regex)

    project.go             # Project discovery and scaffold creation
    check.go               # Structural checks and validation commands
    release.go             # Release-batch planning and persisted release reports
    worktree.go            # Git worktree lifecycle for isolated task workspaces
    auto_init.go           # Auto-init: detect projects and scaffold
    auto_run.go            # Auto-run: pollable sub-agent-backed workers
    worker.go              # Worker: sub-agent-backed task execution
    context.go             # Bounded context binding
    context_config.go      # Context configuration model

  image/                   # Image handling for multimodal input
    image.go               # ReadFile, Placeholder
    clipboard_*.go         # Platform-specific clipboard integration (darwin, linux, windows)

  install/                 # Self-update and install
    install.go             # Self-update logic (download, verify, replace binary)

  lsp/                     # LSP client integration
    client.go              # Generic LSP client (gopls, rust-analyzer, clangd, etc.)
    discovery.go           # Auto-discovery from PATH and workspace files
    operations.go          # LSP operations (definition, references, hover, rename, etc.)
    session.go             # LSP session lifecycle management

  markdown/                # Markdown rendering
    render.go              # Glamour-based markdown rendering helpers

  mcp/                     # Model Context Protocol client
    client.go              # MCPClient: spawn and communicate with MCP servers
    adapter.go             # Tool adapter (MCP tool → ggcode tool interface)
    jsonrpc.go             # JSON-RPC protocol implementation
    oauth.go               # OAuth 2.1: metadata discovery, DCR, device flow, token refresh
    install.go             # MCP server installation (npm, npx, etc.)
    migration.go           # MCP config migration from legacy formats (diagnostics go to the debug log only, category "mcp")
    presets.go             # MCP preset definitions

  memory/                  # Project and auto memory
    auto.go                # AutoMemory: automatic memory extraction from sessions
    project.go             # ProjectMemory: load GGCODE.md, AGENTS.md, CLAUDE.md, COPILOT.md

  metrics/                 # Token usage metrics
    collector.go           # Metrics collector: aggregates usage across sessions
    digest.go              # Periodic usage digest generation
    summary.go             # Human-readable usage summary
    metrics.go             # Metrics type definitions

  plugin/                  # Go plugin system
    loader.go              # Plugin loader
    mcp_loader.go          # MCP server plugin loader
    plugin.go              # Plugin interface

  relaycatalog/            # Relay catalog
    client.go              # Client for relay model catalog API
    manager.go             # Catalog manager: model list, capability discovery
    store.go               # Catalog persistence
    layout_infer.go        # Layout inference from catalog data

  restart/                 # Process restart
    restart.go             # Restart support (exec self with same args)

  safego/                  # Safe goroutine helpers
    safego.go              # Panic recovery wrappers for goroutines (GoSafe, GoSafeWait)

  session/                 # Session persistence
    store.go               # Store: save/load sessions as JSONL with tunnel event recording.
                           #   Meta record persists: permission_mode, sidebar_visible (*bool),
                           #   title, workspace, vendor, endpoint, model, token usage.
                           #   Checkpoint support for summarize compaction.
                           #   Per-message timestamps with auto-backfill for legacy sessions.
    lock.go                # Session file locking (cross-platform)
    lock_unix.go           # Unix flock-based locking
    lock_windows.go        # Windows LockFileEx-based locking
    endpoint_stats.go      # Per-endpoint usage statistics

  stream/                  # Stream processing
    stream.go              # Stream utilities (channel helpers, fan-out)

  subagent/                # Sub-agent spawning and management
    manager.go             # Manager: spawn, list, cancel, snapshot sub-agents (semaphore concurrency)
    runner.go              # Runner: execute sub-agent tasks with timeout (default 30 min)

  task/                    # Task tracking primitives
    task.go                # Task primitives (create, update, dependencies, blocks/blockedBy)

  tmux/                    # Tmux client utilities
    client.go              # Tmux command wrapper for pane/window management

  runfile/               # Port file management for external process discovery
    runfile.go             # Write/read ~/.ggcode/run/<sessionID>.json

  vcs/                   # Multi-VCS abstraction (auto-detect git/hg/svn/jj)
    vcs.go                 # VCS interface and auto-detection
    git.go                 # Git backend

  lanchat/               # LAN Chat P2P messaging between ggcode instances
    hub.go                 # Hub: message routing, presence, identity
    types.go               # Core types (Message, Participant, Nickname)
    handlers.go            # Message handlers
    udp_transport.go       # TCP/UDP transport with fallback (mDNS via transport)
    store.go               # Message persistence (session JSONL)
    nicknames.go           # Nickname management
    attachment.go          # File attachment support
    peers_prompt.go        # Peer list prompt generation

  uiusage/                 # UI usage display
    display.go             # Token usage display formatting for UI surfaces

  util/                    # Shared utilities
    truncate.go            # String truncation, shell quoting

  version/                 # Build-time version info
    version.go             # Version, Commit, Date (injected via -X ldflags)

  chat/                    # Chat utilities
    types.go               # Shared chat types and helpers

docs/                      # Documentation
  ARCHITECTURE.md          # This file
  a2a-auth.md              # A2A authentication guide (5 schemes, config examples)
  releases/                # Version-specific release notes
  design/                  # Design documents and architecture decisions
  guide/                   # User guides
  reviews/                 # Review reports (security, mobile, full-codebase)

config/                    # MCP preset configuration (mcporter.json)

mobile/                    # Mobile application (Flutter)
  flutter/                 # Flutter app source
    lib/                   # Dart source: session provider, tunnel protocol, UI
    ios/                   # iOS platform code + fastlane
    android/               # Android platform code + fastlane

npm/                       # npm wrapper package (installs GitHub Release binary)
python/                    # Deprecated PyPI wrapper (no longer published)

scripts/                   # Build, release, and development scripts
  dev/                     # Development helpers (verify-ci.sh)
  release/                 # Release automation (winget, scoop, etc.)

vscode/                    # VS Code extension (TypeScript, no runtime npm dependencies)
  src/                     # Backend process manager, webview hosts, onboarding wizard, API client
  test/                    # Unit tests; integration suite and fake model server for the e2e run
  scripts/                 # VSIX packaging (bundles the ggcode runtime) and the real-VS-Code e2e
```

## Build Tags

All Go operations require the `goolm` build tag (set in Makefile via `TAGS := goolm`). Without it, builds fail due to missing libolm C headers (mautrix crypto dependency for tunnel encryption).

```bash
go build -tags goolm ./...
go vet -tags goolm ./...
go test -tags "goolm,!integration" ./...     # unit tests (CI-equivalent)
go test -tags "goolm,integration" ./...      # include integration tests
```

CI alignment: `scripts/dev/verify-ci.sh` mirrors the CI pipeline and clears provider env vars before running tests.

## Key Patterns

- **TUI streaming**: Agent runs in a goroutine; the opentui shell consumes backend callbacks on its UI loop (the legacy `tea.Program.Send()` path went away with the Bubble Tea frontend in v1.3.311)
- **Permission policy**: Two layers — tool-level `ShouldAsk` + dangerous-command detection
- **Import cycle avoidance**: Shared types defined in downstream packages; `internal/context` imported as `ctxpkg`; `cost.TokenUsage` defined locally to avoid importing `provider`
- **Platform-specific files**: Go build tags for OS-specific code (`clipboard_darwin.go`, `clipboard_linux.go`, `clipboard_windows.go`, `run_command_unix.go` with `//go:build unix`, `run_command_other.go` with `//go:build !unix`)
- **MCP client**: Spawns fresh process per tool call (`callToolStandalone`); HTTP transport supports OAuth 2.1 with automatic metadata discovery, dynamic client registration, device flow, and token refresh
- **Provider SDKs**: OpenAI (go-openai), Anthropic (anthropic-sdk-go), Gemini (genai), Copilot (custom transport on top of the provider abstraction)
- **IM routing**: IM events are fanned out to all bound adapters; per-channel echo suppression skips the originating adapter for user mirror messages
- **Session format**: JSONL with index.json metadata; checkpoints recorded inline after compaction; per-message timestamps in each message record (auto-backfilled to 6 hours ago for pre-timestamp sessions on load)
- **A2A multi-auth**: Server advertises enabled auth schemes in agent card; client auto-negotiates the strongest available. Auth middleware validates each scheme independently. Multiple schemes can coexist.
- **Token cache**: OAuth2/OIDC tokens cached at `~/.ggcode/oauth-tokens/{provider}-{clientID[:12]}.json` with per-client isolation. Same client_id = shared token; different client_id = isolated.
- **IM mute**: In-memory only (not persisted to binding store). `MuteAllExcept(adapter)` prevents self-mute race. Daemon restart recovers all adapters.
- **WebUI ChatBridge**: Decouples WebSocket chat from agent implementation via `ChatBridge` interface (`SendUserMessage`, `Messages`, `Subscribe`). Two implementations:
  - `DaemonBridge` (daemon mode): Injects webchat messages through `pendingInterruptions` into agent's `SetInterruptionHandler`. Broadcasts events from agent stream callback.
  - `TUIChatBridge` (TUI mode): Routes webchat messages through `tui2WebchatSender.SendWebchatMessage` into the opentui shell's external-prompt path (`submitExternal` on the UI thread, the same path LAN/IM prompts take). No direct agent access — TUI handles queuing/interruption identically to keyboard input.
- **Tunnel event persistence**: Tunnel events are no longer persisted to session JSONL — the projection store (`~/.ggcode/mobile-projection/<sessionID>.json`) is the sole durable copy; `replayCanonicalEvents()` replays recorded events on reconnect, and the `TunnelEventsComplete` flag ensures only fully-recorded event sets are used for replay (incomplete sets fall back to snapshot-based recovery). The in-memory `Session.TunnelEvents` copy (desktop/TUI compatibility views) is serialized by the session-scoped `TunnelEventsMu` leaf lock (#2917): `TunnelHost.recordEvent` appends from publisher goroutines while desktop/TUI readers go through `SnapshotTunnelEvents()`.
- **Relay backpressure**: Peer writes in `ggcode-relay` use blocking sends with a 30s write deadline instead of buffered channel drops, preventing silent data loss during slow connections.
- **Relay event dedup**: `room.upsertHistoryEvent()` deduplicates by sessionID+eventID so replayed events don't accumulate. `snapshot_reset` (empty eventID) is not persisted to SQLite.
- **Swarm task board**: Tasks are assigned to specific teammates via `swarm_task_create` with `assignee`, which pushes directly to the assignee's inbox. Unassigned tasks can be claimed by any idle teammate. Task completion is tracked on a shared board visible to all teammates. `swarm_task_create` also accepts `depends_on` (a list of prerequisite task IDs): a task with incomplete dependencies stays blocked on the board — it is not delivered to any inbox and `swarm_task_claim` rejects claims — and unblocks automatically once every dependency is **approved** in review. Legacy boards whose blockers are `completed` (the pre-review-gate accepted status) still unblock; `pending_review`, rework (`changes_requested`) and permanently failed blockers keep dependents parked. `swarm_task_list` annotates blocked tasks with `(blocked by: ...)`.
- **TunnelHost unified management**: `agentruntime.TunnelHost` manages tunnel event streaming for all three surfaces (TUI, Daemon, Wails). Stream callbacks route through `PushStreamEvent` → broker → event recorder (persist) → session store → online broker (forward to mobile).
- **Interrupt/exit cascading**: ctrl+c/esc calls `cancelActiveRun()`, which cancels every running sub-agent (`subAgentMgr.CancelAll()`) and silences their pending idle reports so a late completion cannot wake the interrupted parent. On the default TUI2 shell, persistent swarm teams are deliberately **not** cancelled (#5856): a team survives across turns, so interrupting a turn must not tear it down — team lifecycle stays explicit (`teammate_shutdown` / `team_delete` / process exit).
- **Config validation**: Legacy `provider`/`providers` keys are explicitly rejected at load time; only `vendor`/`endpoint`/`vendors` schema is supported.

## Desktop Architecture (Wails)

The desktop application uses Wails v2 to bridge a Go backend with a React/TypeScript frontend. It is a separate Go module under `desktop/`.

```
desktop/
  ggcode-desktop-wails/        # Wails app (separate go.mod)
    app.go                     # All Wails-bound methods (chat, config, IM, MCP, LSP, tunnel, sessions)
    frontend/                  # React SPA (Vite + TypeScript)
      src/
        App.tsx                # Root component
        components/            # ChatView, Sidebar, Settings, ModelPicker, Inspector, etc.
        i18n/                  # en.json, zh-CN.json
    wails.json                 # Wails build config

  wailskit/                    # Shared Go backend (imported by ggcode-desktop-wails)
    chat.go                    # ChatBridge: agent lifecycle, streaming events, tool calls
    config.go                  # Config REST surface for desktop settings UI
    sessions.go                # Session management (list, load, delete, workspace filter)
    im.go                      # IM adapter lifecycle (enable/disable/mute/bind/unbind)
    mcp.go                     # MCP server management
    lsp.go                     # LSP discovery, status, install
    files.go                   # File serving for preview
    logstream.go               # Log streaming
```

### Key design decisions

- **Event-driven rendering**: The frontend receives streaming events (`text_delta`, `tool_call`, `tool_result`, `done`, `run_done`, etc.) via Wails event emitter. No polling — each event triggers a targeted React state update.
- **TunnelHost integration**: The Wails backend uses `agentruntime.TunnelHost` for unified tunnel event management, identical to the TUI and daemon.
- **Tool approval dialogs**: Desktop intercepts `ask_user` events and renders native-style approval dialogs instead of terminal lists.
- **Session workspace filtering**: `ListSessions()` filters by working directory so users only see sessions for the current project.
- **LSP integration**: Desktop Settings > Integrations > Language Servers shows auto-detected servers with one-click install (scope: user > global > project).

## Tunnel & Relay Architecture

The tunnel subsystem enables mobile and remote interaction with running ggcode sessions.

```
  ┌──────────────────────────────────────────────────────┐
  │  Host (TUI / Daemon / Desktop)                        │
  │                                                       │
  │  Agent ──► agentruntime.TunnelHost                    │
  │              │                                        │
  │              ▼                                        │
  │           tunnel.Broker                               │
  │           ├── Event recording (→ session JSONL)       │
  │           ├── Replay on reconnect                     │
  │           ├── Active session tracking                 │
  │           └── Multi-session switching                 │
  │              │                                        │
  │              ▼                                        │
  │           tunnel.RelayClient ──── WebSocket ──────►  │
  └──────────────────────────────────────────────────────┘
                                              │
                                    ┌─────────┴──────────┐
                                    │  ggcode-relay       │
                                    │  (standalone binary) │
                                    │                     │
                                    │  Room per workspace  │
                                    │  SQLite persistence  │
                                    │  Event dedup by      │
                                    │   sessionID+eventID  │
                                    │  active_session      │
                                    │   binding            │
                                    └─────────┬──────────┘
                                              │
                                    ┌─────────┴──────────┐
                                    │  Mobile Client      │
                                    │  (Flutter app)      │
                                    │                     │
                                    │  Connects to relay   │
                                    │  Receives events     │
                                    │  Sends interactions  │
                                    └────────────────────┘
```

### Key properties

- **Event persistence**: Tunnel events are appended to session JSONL via `AppendTunnelEventToDisk()`. On reconnect, `replayCanonicalEvents()` replays the canonical event stream.
- **Completeness flag**: `Session.TunnelEventsComplete` ensures only fully-recorded event sets are used for replay. Incomplete sets fall back to snapshot-based recovery.
- **Relay backpressure**: Peer writes use blocking sends with a 30s write deadline instead of channel drops, preventing silent data loss.
- **Event dedup**: Relay's `room.upsertHistoryEvent()` deduplicates by sessionID+eventID. `snapshot_reset` (empty eventID) is not persisted.
- **E2E encryption**: Tunnel supports encrypted event delivery via key exchange (`key_exchange.go`, `crypto.go`).
- **QR code pairing**: Mobile clients pair via QR code (`qrcode.go`) that encodes relay URL + session token.

## Peer Agents (Room)

Peer agents are **main agents** with their own workspace, model and session, hosted in one
TUI process (`cmd/ggcode/peer_seat.go` builds each seat through `AgentBuilder`; `fleet_ui.go`
mounts one `tui2.Shell` per agent on the shared App and the Room view between them).
`internal/peers` owns the roster (`Fleet`, persisted under `~/.ggcode/rooms/<key>/agents.json`),
the append-only Room log with per-agent read cursors (`Room`), the wake rules (mention / `@all` /
`@room` / bare message to the Room host) and the conversation guard. A 400-event `Ring` per agent
feeds `fleet_summary`, the Room agents list and the client events. Agents get the Room through
main-agent-only tools (`room_say`, `room_history`, `room_subscribe`, `session_search`, `agent_spawn`,
`agent_close`, `fleet_summary`), the Board through `plan_create` / `plan_list` / the `task_*` tools
(`task_progress` records progress; `task_accept` is human or the delegated coordinator), each other
through `peer_ask` (mention + reply token, waits for `in_reply_to`) and `peer_context`, and shared
directories through the file claims (`claim_files` / `release_files` / `file_claims`, a warning
line on the edit tools - never a refusal). The Room host is a peer whose registry is stripped to an
allowlist. The Board panel (`Alt+B`, `internal/tui2/board_view.go`) shows plans grouped with their
tasks and takes the human actions: accept, reopen with a note, reassign, drop, delegate acceptance.
Every other surface talks to the same Room through one fleet event sink (`Fleet.SetEventSink`,
`cmd/ggcode/fleet_ui.go`): the hosted WebUI (`internal/webui/server_websocket_fleet*.go`: replay by
cursor plus the validated actions `room_post` / `fleet_focus` / `agent_spawn` / `agent_close` /
`session_search` / `board_action` / `catch_up` / `room_mode`, served by type-asserted optional faces of the
fleet; the React console in `web/src/fleet/`), the mobile share (`internal/tunnel/broker_fleet.go`:
the same actions over the tunnel protocol, filtered `notification` pushes, replay after a cursor;
host side `cmd/ggcode/fleet_tunnel_hooks.go`), IM (`internal/im/room_bridge.go`: the bound chat is
the Room - numbered approvals, `[reply_to=N]` answers, batched `name_role` digests; adapted by
`cmd/ggcode/fleet_im.go`) and the desktop (`desktop/ggcode-desktop-wails/agent_bridge.go`, one
`fleet:frame` Wails event). A human's token reply resolves the pending `peer_ask` it answers
(`Room.routeLocked`). Per-agent approval cards reach every surface through the seat's
`agentApprovalBridge` (`cmd/ggcode/fleet_im.go`).
Design: `specs/peer-agents/design.md`; user guide: `docs/guide/peer-agents.md`.

## A2A Authentication Architecture

```
┌──────────────────────────────────────────────────────────┐
│                    A2A Server                             │
│  ┌─────────────────────────────────────────────────────┐ │
│  │ Auth Middleware                                      │ │
│  │  ┌─────────┐ ┌──────────┐ ┌─────┐ ┌──────┐ ┌────┐ │ │
│  │  │ API Key │ │ OAuth2   │ │OIDC │ │ mTLS │ │No  │ │ │
│  │  │ X-Header│ │ Bearer   │ │JWT  │ │ Cert │ │Auth│ │ │
│  │  └────┬────┘ └────┬─────┘ └──┬──┘ └───┬──┘ └─┬──┘ │ │
│  │       └───────┬───┴──────────┴────────┴───────┘    │ │
│  │               ▼ pass / fail                         │ │
│  │         [Request Context: identity]                 │ │
│  └─────────────────────────────────────────────────────┘ │
│  Agent Card: { schemes: [apiKey, oauth2, oidc, mtls] }   │
└──────────────────────────────────────────────────────────┘
         ▲                    ▲
    HTTP with             TLS with
    X-API-Key             client cert
         │                    │
┌────────┴──────┐    ┌───────┴─────┐
│  ggcode #1    │    │  ggcode #2  │
│  (client)     │    │  (client)   │
│               │    │             │
│ Token Cache:  │    │ Token Cache:│
│ ~/.ggcode/    │    │ ~/.ggcode/  │
│  oauth-tokens/│    │  oauth-     │
│   github-xxx  │    │   tokens/   │
└───────────────┘    └─────────────┘
```

Server rebuilds auth state from config on restart (no persistence needed). Client tokens survive restarts via cache. Optional mDNS broadcast (`a2a.lan_discovery`) enables LAN peer discovery when auth is configured.

See [`docs/a2a-auth.md`](a2a-auth.md) for the full authentication guide.

## Conversation Context Management

### Auto-Compact Strategy

The agent monitors conversation token usage and compacts the context when it approaches the model's limit. An LLM summary is the only thing that shrinks a near-limit context; local truncation is a last resort that is reached only after the provider reports prompt-too-long. Nothing rewrites the conversation on a token-count threshold before a request: the mechanical folds and the pre-send hard guard that used to do so were removed in 2026-12, because every mid-history rewrite makes the next request re-read the whole context uncached:

1. **Precompact (background)** — when tokens reach the **compaction threshold** (`AutoCompactThreshold()`: the context window minus the output reserve), an LLM summarizes the conversation in a background goroutine. The result is applied at the next safe run boundary, or as soon as it has finished during a long run.
2. **Reactive compact (prompt-too-long only)** — when the provider rejects a request, `agent_compact.go` applies a finished precompact result if there is one, otherwise runs a synchronous summarization, and only if that is unavailable or leaves the context over the prompt budget drops the oldest conversation groups (the last resort) before retrying.

Thresholds and heuristics:
- The compaction threshold is the context window minus the output reserve (10% by default, up to 25% when configured), optionally capped by a configured early-compact ratio. The prompt budget that bounds the last-resort truncation is that threshold minus a 5% safety margin.
- The summary output is capped at 5% of the context window, with a hard maximum of 12,000 tokens.
- The background precompact goroutine has a 180-second timeout and a 6-second start delay to avoid rate-limit collisions with the main LLM turn.
- A fallback checkpoint is forced when the conversation exceeds 500 messages even if compaction fails. It only fires again after at least 50 further messages since the last checkpoint (anti-spam, #2905) and anchors at the real last message ID so resume positioning stays precise.

### Session Checkpoints

After summarize compaction, the compacted message state is persisted as a **checkpoint** record in the session JSONL file. This enables efficient session recovery:

```
Session JSONL:
  msg1 → msg2 → ... → msg50
  [checkpoint: 3 compacted messages, 500 tokens]
  msg51 → msg52 → ...
```

On `--resume`, the loader finds the latest checkpoint and only loads:
1. Messages from the checkpoint snapshot
2. Messages recorded after the checkpoint

This avoids re-loading and re-compacting the entire conversation history. Checkpoints are triggered by all compaction paths:
- `maybeAutoCompact` (periodic check at loop start)
- `tryReactiveCompact` (after prompt-too-long errors)
- `forceCompactAndPause` (autopilot loop guard)

### Provider Error Detection

All provider adapters detect output truncation and policy errors:
- **OpenAI**: `finish_reason=length` returns error
- **Anthropic**: `stop_reason=max_tokens` or `stop_reason=refusal` returns error
- **Gemini**: `FinishReason=MAX_TOKENS`, `SAFETY`, `RECITATION`, etc. returns error

Default `max_output_tokens` is 16384 (configurable per endpoint). Adaptive cap (`adaptive_cap.go`) adjusts based on model-specific limits.

## Agent Optimization Stack

The agent loop (`internal/agent/`) includes multiple research-inspired optimization layers that reduce token waste, detect pathological patterns, and improve task success rates. All are deterministic (no LLM cost) and run in-process.

| Layer | File | Inspired By | Purpose |
|-------|------|-------------|---------|
| Speculative execution | `speculate.go` | PASTE (arXiv:2603.18897) | Pre-execute likely next read-only tools during LLM generation |
| Tool memoization | `memoize.go` | ToolCaching (arXiv:2601.15335) | Cache read-only tool results with mtime/TTL invalidation |
| Parallel execution | `parallel_tools.go` | LLMCompiler (ICML 2024) | Concurrent read-only tools per LLM batch (max 3) |
| Concurrent batches | `batch_concurrency.go` + `chat_tool_loop.go` | - | Every tool call of an LLM turn runs concurrently (no cap, no read-only gate); results collected in call order; approvals serialized - see `docs/design/tool-call-batch-concurrency.md` |
| Tool output guard | `tool_output_guard.go` | Chroma context fill study | Progressive truncation by context fill % |
| Error classifier | `error_classifier.go` | AgentDebug (arXiv:2509.25370) | 10-category tool-error classification; state only - feeds the weakness signal / Turn Impact (the per-error guidance hint was removed with the advisory sweep) |
| Confidence scorer | `confidence.go` | HTC (arXiv:2601.15778) | Holistic 6-signal trajectory quality metric |
| Drift detection | `overseer.go` | SICA | Progressive drift at 20/40/60 iterations |
| Repetition tracker | `repetition_tracker.go` | SICA | Detect failed-edit clusters on same file |
| Ratchet rules | `ratchet.go` | SICA | Learn error patterns from failures, match proactively (reactive result-injection channel removed with the advisory-gate sweep; RuleStore data layer remains) |
| Smart verify hint | `verify_hint.go` | Generate-Verify-Fix loop | Tracks source edits and verify commands for the end-of-turn evidence gate (the post-edit build reminder hint was removed with the advisory sweep) |
| Fallback checkpoint | `agent_compact.go` | — | Force checkpoint when messages > 500 even if compaction fails |
| Token calibration | `token_calibrator.go` (context) | — | Self-calibrating char/token ratio using API feedback |
| MCP read-only mode | `readonly.go` (mcp) | Devin enterprise | Per-server read_only flag blocks write-type tool calls |

### Context Window Management Pipeline

When context approaches the compaction threshold, an LLM summary shrinks it — see [Auto-Compact Strategy](#auto-compact-strategy) for the two routes (background precompact, prompt-too-long retry). The mechanical folds this pipeline used to list were removed in 2026-12: each one rewrote mid-history and made the next request re-read the whole context uncached.

## WebUI Architecture

The WebUI subsystem provides an HTTP+WebSocket interface for browser-based interaction with ggcode. It starts in both TUI and daemon modes on `127.0.0.1:0` (random port). In TUI mode, the URL is displayed as a system message inside the chat area. `ggcode serve` hosts the same API for an embedded GUI frontend (the VS Code extension in `vscode/`) and announces the address and bearer token as a JSON handshake on stdout; without a usable provider it serves only the configuration API (setup mode).

### ChatBridge Interface

```
                    ┌──────────────────────────┐
                    │     webui.Server          │
                    │  ┌──────────────────────┐ │
                    │  │ REST API              │ │
                    │  │ /api/config, sessions │ │
                    │  │ /api/mcp, im, a2a...  │ │
                    │  └──────────────────────┘ │
                    │  ┌──────────────────────┐ │
                    │  │ WebSocket Chat        │ │
                    │  │  ↓ SendUserMessage()  │ │
                    │  │  ↑ Subscribe() events │ │
                    │  └──────┬───────────────┘ │
                    └─────────┼─────────────────┘
                              │ ChatBridge interface
                    ┌─────────┼─────────────────┐
                    │         ▼                  │
          ┌─────────┴──────────┐  ┌─────────────┴──────────┐
          │   DaemonBridge     │  │    TUIChatBridge        │
          │   (daemon mode)    │  │    (TUI mode)           │
          │                    │  │                         │
          │ pendingInterrupts  │  │ tui2WebchatSender       │
          │ → agent interrupt  │  │ → shell.submitExternal   │
          │                    │  │ → startTurn /            │
          │ broadcastEvent()   │  │   queuePendingSubmission │
          │ from agent stream  │  │                         │
          │ callback           │  │ BroadcastEvent()        │
          │                    │  │ from TUI stream callback │
          └────────────────────┘  └─────────────────────────┘
```

### REST API Endpoints

| Path | Methods | Description |
|------|---------|-------------|
| `/api/config` | GET | Full configuration (vendors, endpoints, MCP, IM, A2A, general) |
| `/api/config/active` | GET/PUT | Active vendor/endpoint/model selection |
| `/api/vendors` | GET/POST | Vendor list / add vendor |
| `/api/vendors/{id}` | GET/PUT/DELETE | Vendor CRUD |
| `/api/vendors/{id}/endpoints` | GET/POST | Endpoint list / add |
| `/api/vendors/{id}/endpoints/{ep}` | GET/PUT/DELETE | Endpoint CRUD |
| `/api/vendors/{id}/endpoints/{ep}/apikey` | PUT | Set API key |
| `/api/mcp` | GET/POST | MCP servers config / add |
| `/api/mcp/status` | GET | Runtime MCP status |
| `/api/mcp/{name}` | DELETE | Remove MCP server |
| `/api/im` | GET | IM config |
| `/api/im/status` | GET | Runtime IM adapter status |
| `/api/im/adapters/{name}` | POST | IM adapter action (enable/disable/mute) |
| `/api/general` | GET/PUT | General settings (language, mode, iterations) |
| `/api/impersonate` | GET/PUT | Impersonation preset selection |
| `/api/a2a` | GET/PUT | A2A config |
| `/api/a2a/discover` | GET | Discover remote agents |
| `/api/sessions` | GET | List sessions grouped by workspace |
| `/api/sessions/{id}` | GET/DELETE | Session detail / delete |
| `/api/chat/history` | GET | Current chat history (from agent) |
| `/api/chat/ws` | WS | WebSocket chat (send messages, receive streaming events) |
| `/api/restart` | POST | Trigger restart |

### WebSocket Chat Protocol

**Client → Server** (JSON):
```json
{"type": "user_message", "text": "explain goroutines", "images": [...], "files": [...]}
```

**Server → Client** (JSON, event types):
| Event | Fields | Description |
|-------|--------|-------------|
| `user_ack` | `text`, `image_count`, `file_names` | Confirms message received |
| `text_delta` | `text` | Streaming text chunk |
| `tool_call_chunk` | `id`, `name`, `arguments_delta` | Partial tool call |
| `tool_call` | `id`, `name`, `arguments` | Complete tool call |
| `tool_result` | `name`, `result` | Tool execution result |
| `error` | `error` | Agent error |
| `done` | `usage` | Stream complete with token usage |

### Concurrency Safety

1. **WebSocket**: Per-connection write goroutine with buffered channel (256). Read/write fully separated.
2. **DaemonBridge.SendUserMessage**: TOCTOU-safe — cancelFunc check and run-slot claim happen under a single mutex lock.
3. **TUIChatBridge**: No direct agent access. Messages route through the opentui shell's `submitExternal` (`tui2WebchatSender`), the same external-prompt path as LAN chat and IM.
4. **Broadcast**: Non-blocking sends to subscriber channels. Slow subscribers drop events instead of blocking.
