# Tool timeouts

Code: `internal/agent/adaptive_timeout.go` (category table, `computeAdaptiveTimeout`),
`internal/agent/agent_tool.go` (`executeToolWithTimeout`, `toolsWithoutTimeout`),
`internal/agent/tool_latency.go` (`LatencyTracker`).

`executeToolWithTimeout` runs every tool call except those in `toolsWithoutTimeout`
(`run_command`, `start_command`, `wait_command`, `read_command_output`, `write_command_input`,
`stop_command`, `sleep`, `wait_agent`, `use_namedagent`, `delegate`, `spawn_agent`,
`task_output`, `teammate_results`, `ask_user`) under a timer set to
`latencyTracker.computeAdaptiveTimeout(toolName)`.

## Category defaults

`classifyTool` checks the explicit `timeoutCategoryByTool` table first, then the `mcp__`,
`lsp_` and `git_` prefixes, else the default category.

| Category | Tools | Default |
|---|---|---|
| File I/O | `read_file`, `multi_file_read`, `list_directory` | 60 s |
| Search | `grep`, `search_files`, `glob`, `code_search` | 60 s |
| Edit | `edit_file`, `write_file`, `multi_edit_file`, `multi_file_edit`, `multi_file_write`, `batch_replace`, `lsp_rename`, `file_ops`, `notebook_edit` | 30 s |
| LSP | `code_health`, `lsp_*` | 60 s |
| Git | `git_*` | 60 s |
| Web | `web_search`, `web_fetch` | 120 s |
| MCP | `mcp__*` | 120 s |
| Browser | `browser`, `screenshot`, `mobile_device` | 180 s |
| LLM | `llm_call` (non-streaming, thinking models take minutes) | 10 min, never adapted |
| Default | everything else | 120 s |

## Adaptive value

With at least `adaptiveMinSamples = 3` recorded samples for the tool, the timeout would be
`mean * adaptiveTimeoutMultiplier (5)`, clamped to [`adaptiveTimeoutFloor` 10 s,
`adaptiveTimeoutCeil` 5 min], and raised back to the category default when it falls below it
(`llm_call` always keeps its default). **This branch is currently unreachable**: the only
recording entry point, `LatencyTracker.RecordAndCheck` (which also produced the slow-outlier
warning for `latencyMonitoredTools`), lost its last production caller in the #5942 guidance
trim, so `sampleCount` stays 0 and every tool runs with its category default.

Tests: `internal/agent/adaptive_timeout_test.go`, `internal/agent/tool_latency_test.go`.
