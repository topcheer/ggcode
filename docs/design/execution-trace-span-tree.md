# Execution Trace: Span Tree and Waterfall

`internal/metrics/trace_export.go`, `span_tree.go`, `waterfall.go`, `otel_export.go`; command `/export-trace` (`internal/tui2/slash.go`, wired in `cmd/ggcode/tui2_open.go`)

## Overview

`/export-trace [session-id]` writes the session's `MetricEvent` log as a JSON trace document with three views of the same data:

1. **Flat event log** (`events[]`) - every LLM call and tool execution as recorded by the agent loop
2. **Span tree** (`span_tree`) - `session -> turn -> [llm, tool, ...]` hierarchy
3. **Waterfall** (`waterfall[]`) - per-turn latency analysis with parallel groups, critical path and bottleneck

plus `error_spans[]` (the failed tool spans) for root-cause reading. Everything is derived from the events already collected - no extra instrumentation, no model calls - and the new fields leave consumers of `events[]` and `summary` untouched.

## Span tree (`span_tree.go`)

`SpanNode`: `span_id`, `parent_id`, `name`, `kind` (`session`, `turn`, `llm`, `tool`), `start_time`, `end_time`, `attributes` (tokens, cost, success, error), `children`. `BuildSpanTree(sessionID, events)` builds it:

- **Deterministic ids**: a span id is the SHA-1 of parent id + kind + turn index + sequence index, so traces are reproducible and diffable across runs (regression analysis).
- **Start-time reconstruction**: metric events are emitted at completion with a duration, so `start = timestamp - duration`.
- Helpers: `FlattenSpans` (OTLP-style flat array with parent references), `FindErrorSpans` (failed tool spans).

## Waterfall (`waterfall.go`)

`AnalyzeWaterfall(events)` returns one `WaterfallAnalysis` per turn: `wall_clock_ms`, `total_tool_time_ms`, `llm_time_ms`, `overlap_ratio`, `critical_path_ms`, `bottleneck_tool` / `bottleneck_duration_ms`, `parallel_groups`, `sequential_chain`.

- **Overlap ratio** = `(totalToolTime - mergedToolWallClock) / totalToolTime` (0 = sequential, 1 = fully parallel), where the merged wall clock is the union of the tool intervals.
- **Parallel groups**: interval merging - tools whose `[start, end)` intervals intersect form a group.
- **Critical path**: the longest chain of non-overlapping intervals, i.e. the minimum wall clock with perfect parallelization.
- **Bottleneck**: the single longest tool.

## Trace document (`trace_export.go`)

```json
{
  "session_id": "...", "vendor": "...", "endpoint": "...", "model": "...",
  "created_at": "...", "exported_at": "...",
  "summary": { "...": "..." },
  "events": [ "... per LLM call / tool execution ..." ],
  "span_tree": { "kind": "session", "children": [ "... turns ..." ] },
  "waterfall": [ { "turn_index": 1, "wall_clock_ms": 0, "overlap_ratio": 0 } ],
  "error_spans": [ "..." ]
}
```

Output file `trace-<session-id>.json` in the working directory. The JSON can be read with `jq`, loaded into Langfuse / LangSmith-style viewers, or diffed across sessions to spot latency regressions.

## OTLP / GenAI export (`otel_export.go`)

`/export-trace --otel <id>` (alias `--otlp`) renders the same events as an OTLP/HTTP protobuf-JSON trace following the OpenTelemetry GenAI semantic conventions, ready to POST to a collector (`:4318`), Jaeger, Tempo or Langfuse without conversion. Output file `trace-<session-id>.otel.json`; the default export format is unchanged.

| Span kind | Span name | GenAI attributes |
|---|---|---|
| session root | `agent.run` | `gen_ai.agent.name=ggcode` (`ggcode:subagent:<id>` for a sub-agent run), `session.id` |
| turn | `turn N` | `session.id` |
| llm | `chat <model>` | `gen_ai.operation.name=chat`, `gen_ai.system`, `gen_ai.request.model` / `gen_ai.response.model`, `gen_ai.usage.input_tokens` / `output_tokens`, `gen_ai.conversation.id`; ggcode extras (`ttft_ms`, `think_time_ms`, `cache.*`) under a `ggcode.` prefix |
| tool | `execute_tool <tool>` | `gen_ai.operation.name=execute_tool`, `gen_ai.tool.name`; failures carry `error.type=tool_failure` and an error span status |

The trace id is the SHA-1 of the session id (16 bytes) so re-exports stay diffable; span ids reuse the deterministic span ids. Vendor `google` maps to `gemini`; unknown vendors pass through lowercased. Integer attributes are encoded as decimal strings (protobuf-JSON 64-bit mapping).
