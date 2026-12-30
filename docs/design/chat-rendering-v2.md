# Chat Rendering Library (`internal/chat`)

A pure rendering library for terminal chat transcripts: items, a virtual-scrolling list, per-tool renderers and one style table, with no TUI toolkit, session or manager dependencies. Its consumer today is the daemon's follow display (`internal/daemon/follow.go`, `TerminalFollowDisplay`); the interactive TUI (`internal/tui2`, go-opentui) renders natively and IM adapters format through `internal/im/tool_format.go`.

## Model

| Type | File | Role |
|---|---|---|
| `Item` | `item.go` | `Render(width) string`, `ID()`, `Height(width) int`; `CachedItem` caches the last render per width (`GetCached` / `SetCached` / `Invalidate`) |
| `List` | `list.go` | ordered items with `offsetIdx` / `offsetLine`, `follow`, a dirty flag and a `maxItems` watermark (`DefaultMaxItems` 250, override `GGCODE_CHAT_MAX_ITEMS`; full transcripts stay in the session JSONL and the model context, not on screen) |
| `UserItem`, `AssistantItem`, `SystemItem` | `messages.go` | user prompt (plain or markdown), streaming assistant text with a render cache (`stream_markdown.go`), system/status rows |
| `BaseToolItem` and the per-tool items | `tools.go` | header + body + status; `BashToolItem`, `FileToolItem`, `SearchToolItem`, `ListToolItem`, `WebToolItem`, `GitToolItem`, `CmdToolItem`, `LspToolItem`, `GenericToolItem`, `TodoToolItem`, `AgentToolItem`; `NewToolItem` picks one from a `ToolContext` |
| `Styles` | `styles.go` | the single style table every item renders with |
| disclosure | `disclosure.go` | `ToggleLastExpandable` expands or collapses the last tool body |

### Virtual list

`List.Render()` walks from `offsetIdx` / `offsetLine`, renders only the items that intersect the visible window (using `Height(width)` for scroll math without rendering) and stops when the window is full. `SetFollow(true)` keeps the view at the bottom; `TruncateAfterLastUser` drops everything after the last user turn.

### Tool items

Each tool call is its own item with a status (`ToolStatus`: pending, running, success, error, canceled), a one-line header (name, primary argument) and a body that is truncated with an expand disclosure; `TodoToolItem` renders the task list with a done ratio, `AgentToolItem` a sub-agent with its nested tool lines.

## Render-path rules

- Render-path functions run on every frame: they must not allocate per frame, copy whole collections or compile regexes inline - hoist regexes to package vars, guard snapshots with cheap length checks, and keep the render cache keyed by width (two production incidents on one seat: a per-frame copy of the full usage history and per-frame regex compiles in the tool panel).
- Items are immutable after creation where possible; an update replaces the item through `UpdateByID` / `UpdateItem`, which invalidates the cache.
- The library stays toolkit-free so the daemon (plain ANSI to a file descriptor) and any other frontend can share the same item types and styles.
