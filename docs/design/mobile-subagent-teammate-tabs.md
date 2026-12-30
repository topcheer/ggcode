# Mobile Mirror of Sub-Agents and Teammates

The mobile share (`mobile/flutter`) shows what spawned sub-agents and swarm teammates are doing. Nothing here is a second execution path: the agent managers stay authoritative, two bridges project their events onto the share broker's `subagent_*` frames, and the phone renders them as one panel.

## Protocol (`internal/tunnel/protocol.go`, `broker.go`)

Session-scoped events, all keyed by `agent_id`:

| Event | Push method | Payload |
|---|---|---|
| `subagent_spawn` | `PushSubagentSpawn(agentID, name, task, color, parentID)` | name, task label, color, `parent_id` (empty for sub-agents, the team id for teammates) |
| `subagent_status` | `PushSubagentStatus` | `running` / `waiting` / `completed` plus a one-line message (current tool) |
| `subagent_text` | `PushSubagentText(msgID, chunk, done)` | streamed text chunks |
| `subagent_reasoning` / `subagent_reasoning_done` | `PushSubagentReasoning` | reasoning chunks (teammates only) |
| `subagent_tool_call` / `subagent_tool_result` | `PushSubagentToolCall` / `PushSubagentToolResult` | tool name, display name, arguments cut at `tunnelToolArgsMaxRunes` (200), bounded result text |
| `subagent_complete` | `PushSubagentComplete(name, summary, success)` | one bounded summary line and a success flag |

Reconnect replay is the relay's generic per-client cursor resume; the events carry no state the client cannot rebuild from a replay.

## Bridges

- **Sub-agents** - `cmd/ggcode/tui2_subagent_tunnel.go`. Hooks installed right after the TUI update in the sub-agent manager callbacks: spawn and `running` status on the first update, a status line whenever the current tool changes (`<tool> done` when it finishes), and `subagent_complete` with the final text. Neither tool arguments nor tool result bodies go on the wire for sub-agents; the summary is redacted (`tui2.RedactProjection`), whitespace-collapsed and cut at `tunnelSummaryMaxRunes` (240).
- **Teammates** - `internal/agentruntime/swarm_tunnel.go`, driven by the swarm manager's update callback: `teammate_spawned` -> `subagent_spawn` (task `teammate`, `parent_id` = team id, a per-teammate color), `teammate_working` -> status, tool call/result, reasoning and text chunks, `teammate_idle` -> `subagent_complete` with a non-empty summary (a result-less idle is summed up rather than left blank), `teammate_shutdown` -> `subagent_complete` with `shutdown`.
- Both are no-ops without an active share (the broker getter returns nil).

## Phone side (`mobile/flutter`)

`connection_provider.dart` turns the frames into `SubagentInfo` entries (`ui_providers.dart`); `features/chat/subagent_panel.dart` renders the list with status, tool activity and the final summary. A completed entry is removed five seconds after completion (`_subagentCleanupTimers`), so finished agents do not accumulate in the panel. Teammates are shown as agents whose `parentId` is the team id - there is no separate team grouping or tab in the panel.
