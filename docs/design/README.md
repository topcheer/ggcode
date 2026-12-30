# Architecture designs

Design notes for the subsystems of ggcode: what each piece does, why it is shaped that way, and where the code lives. Every file here describes the code as it is in the tree; historical review reports, research scans and plans are in `docs/archive/`, user-facing guides in `docs/guide/`, release notes in `docs/releases/`. Design decisions that look like defects are listed in `design-decisions.md`.

## Agent loop and context

- `agent-loop.md` - the tool-calling loop, its optimization stack, trajectory statistics, reliability layers and completion gates
- `context-management.md` - the context manager, the compaction pipeline, output guard, thresholds, system-prompt sections and harness-state exclusion
- `background-precompact-design.md` - the background summary: scheduling, snapshot, apply and cancellation
- `prompt-prefix-cache.md` - the append-only message-list invariant, the injection routes, the two prefix breakers outside the message list, instrumentation and enforcement
- `prompt-latency.md` - the submit path from Enter to the first model token and where the time goes
- `tool-call-batch-concurrency.md` - concurrent tool batches with in-order results, locks, completion notices and cancellation semantics
- `adaptive-timeout.md` - per-category tool timeouts adapted from the latency tracker
- `model-routing.md` - `aux_model`: routing mechanical calls to a cheaper model on the same endpoint
- `gemini-reasoning-toolchoice.md` - Gemini thinking budget / level and tool-choice mapping
- `design-decisions.md` - deliberate decisions that look like defects, verified against the code

## Guidance, verification and quality gates

- `guidance-injection-trim.md` - the guidance budget and the injectors that remain
- `write-integrity-checks.md` - post-write integrity gate and its detector registry
- `diff-summary-gate.md` - the self-review summary gate on the turn's exit path
- `quality-regression-detection.md` - response quality scoring at reflection time
- `reverify-escalation.md` - stale negative observations that must be re-run after mutations
- `run-state-journaling.md` - the run journal: crash detection and continuation notices
- `disk-space-monitor.md` - low-disk advisory at run start
- `untrusted-content-spotlighting.md` - structural data marking for tool results, IM inbound and delegation
- `tool-result-sanitization.md` - the prompt-injection guard on tool results
- `tool-schema-strict-mode.md`, `schema-validation.md`, `tool-argument-json-repair.md` - strict tool schemas, argument validation and JSON repair
- `code-index.md` - the BM25 background index behind `code_search`

## ACP, sessions, memory and config

- `acp-client.md` - external ACP agents through the `delegate` tool
- `adr-0001-intentions-vs-keyed-session-instructions.md` - prospective intentions vs keyed session instructions
- `instance-config.md` - per-workspace config overrides, merge rule and scoped saves
- `cross-tool-rules-compat.md` - reading other tools' rules files as compatibility sources
- `cross-session-search.md` - content search across stored sessions
- `memory-intelligence.md` - the auto-memory lifecycle (curation, GC, supersede, taint, forget)

## Tunnel, relay and mobile

- `tunnel-relay-architecture.md` - event identity, the relay room, recovery plans on reconnect, persistence and auth
- `p2p-direct-connection.md` - the WebRTC DataChannel upgrade, confirmation, keepalive and multi-client mirroring
- `mobile-file-transfer.md` - chunked file delivery to the phone
- `mobile-subagent-teammate-tabs.md` - the mobile mirror of sub-agents and teammates

## Tools

- `browser-desktop-borrowings.md` - browser snapshot budget, visible-match targeting, focus guard, error codes
- `screen-control-go.md` - the Go screen-control stack: capture ring, mapping, event planning, safety gate, helper
- `desktop-preview-panel.md` - the desktop preview panel (Live / Agent modes), dev-server detection and co-browsing
- `lsp-rename-blast-radius.md` - warning before applying a wide `lsp_rename`
- `diagnostic-baseline-diffing.md` - post-edit LSP diagnostics against the pre-edit baseline
- `open-editor.md`, `undo-edit.md` - opening files in the user's editor; agent-facing undo through checkpoints
- `live-stream.md` - RTMP/RTMPS streaming of the transcript
- `execution-trace-span-tree.md` - `/export-trace`: span tree, waterfall and OTLP export

## MCP

- `mcp-sampling.md`, `mcp-elicitation.md`, `mcp-dynamic-notifications.md` - server-to-client requests and notifications

## Desktop and daemon rendering

- `desktop-notification-system.md` - OS notifications for agent events
- `desktop-file-drag-drop.md` - native file drop into the composer
- `chat-rendering-v2.md` - the pure rendering library behind the daemon's follow display

## Stream health and detectors

- `stream-stall-detection.md` - stall detection around provider streams
- `range-nil-ptr-detection.md`, `regex-loop-check.md`, `resource-leak-detection.md` - the remaining design notes for individual write-time detectors
