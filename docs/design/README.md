# Architecture designs

What each subsystem does, how it works, where the code lives. Every file describes the code as it is; historical reports, scans and plans are in `docs/archive/`, user-facing guides in `docs/guide/`. Decisions that look like defects: `design-decisions.md`.
## Agent loop, context and guidance
- `agent-loop.md` - the tool-calling loop, autopilot/strategist, optimization layers, statistics, reliability, completion gates
- `context-management.md` - context manager, compaction pipeline, thresholds, output guard, system-prompt sections
- `background-precompact-design.md` - the background summary: scheduling, snapshot, apply, cancel
- `prompt-prefix-cache.md` - append-only message list, injection routes, prefix breakers, instrumentation, enforcement
- `prompt-latency.md` - the submit path from Enter to the first token
- `tool-call-batch-concurrency.md` - concurrent tool batches with in-order results
- `adaptive-timeout.md` - per-category tool timeouts adapted from latency
- `model-routing.md` - `aux_model` for mechanical calls
- `gemini-reasoning-toolchoice.md` - Gemini thinking level / budget and tool choice
- `guidance-injection-trim.md` - the guidance funnels and per-turn budget
- `design-decisions.md` - deliberate decisions that look like defects
## Verification and quality gates
- `write-integrity-checks.md` - the post-write integrity gate and its detector registry
- `diff-summary-gate.md` - self-review summary on the turn's exit path
- `quality-regression-detection.md` - response quality scoring at reflection time
- `reverify-escalation.md` - stale negative observations that must be re-run
- `run-state-journaling.md` - run journal: crash detection, continuation notices
- `disk-space-monitor.md` - low-disk advisory at run start
- `untrusted-content-spotlighting.md` - data marking for tool results, IM inbound, delegation
- `tool-result-sanitization.md` - prompt-injection guard on tool results
- `tool-schema-strict-mode.md` - strict tool schemas per endpoint
- `schema-validation.md` - argument validation pipeline
- `tool-argument-json-repair.md` - JSON repair of tool arguments
- `code-index.md` - BM25 background index behind `code_search`
## ACP, sessions, memory, config
- `acp-client.md` - external ACP agents through `delegate`
- `adr-0001-intentions-vs-keyed-session-instructions.md` - intentions vs keyed instructions
- `instance-config.md` - per-workspace config overrides and scoped saves
- `cross-tool-rules-compat.md` - other tools' rules files as compatibility sources
- `cross-session-search.md` - content search across sessions
- `memory-intelligence.md` - auto-memory lifecycle
## Tunnel, relay, mobile
- `tunnel-relay-architecture.md` - event identity, relay room, recovery plans, persistence, auth
- `p2p-direct-connection.md` - WebRTC DataChannel upgrade, confirmation, keepalive
- `mobile-file-transfer.md` - chunked file delivery to the phone
- `mobile-subagent-teammate-tabs.md` - mobile mirror of sub-agents and teammates
## Tools
- `browser-desktop-borrowings.md` - browser snapshot budget, visible-match targeting, focus guard, error codes
- `screen-control-go.md` - screen-control stack: capture ring, mapping, event planning, safety gate, helper
- `desktop-preview-panel.md` - desktop preview panel, dev-server detection, co-browsing
- `lsp-rename-blast-radius.md` - warning before a wide `lsp_rename`
- `diagnostic-baseline-diffing.md` - post-edit LSP diagnostics vs the pre-edit baseline
- `open-editor.md` - opening files in the user's editor
- `undo-edit.md` - agent-facing undo through checkpoints
- `live-stream.md` - RTMP/RTMPS streaming of the transcript
- `execution-trace-span-tree.md` - `/export-trace`: span tree, waterfall, OTLP
## MCP
- `mcp-sampling.md` - `sampling/createMessage`
- `mcp-elicitation.md` - `elicitation/create`
- `mcp-dynamic-notifications.md` - server notifications and capability gating
## Desktop, daemon, stream health
- `desktop-notification-system.md` - OS notifications for agent events
- `desktop-file-drag-drop.md` - native file drop into the composer
- `chat-rendering-v2.md` - rendering library behind the daemon's follow display
- `stream-stall-detection.md` - stall detection around provider streams
