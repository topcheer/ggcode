# Execution Trace: Span Tree and Waterfall

`internal/metrics/{trace_export,span_tree,waterfall,otel_export}.go`; `/export-trace` (`internal/tui2/slash.go`, wired in `cmd/ggcode/tui2_open.go`)

`/export-trace [session-id]` writes the session's `MetricEvent` log as a JSON document with three views of the same data plus the failed tool spans, derived from the events already collected (no extra instrumentation, no model calls):

1. `events[]` - every LLM call and tool execution as recorded;
2. `span_tree` - `session -> turn -> [llm, tool, ...]`;
3. `waterfall[]` - per-turn latency analysis;
4. `error_spans[]` - failed tool spans.

## Span tree

`SpanNode`: `span_id`, `parent_id`, `name`, `kind` (`session`, `turn`, `llm`, `tool`), `start_time`, `end_time`, `attributes` (tokens, cost, success, error), `children`. `BuildSpanTree(sessionID, events)`: a span id is the SHA-1 of parent id + kind + turn index + sequence index (traces are reproducible and diffable across runs); `start = timestamp - duration` because events are emitted at completion. Helpers: `FlattenSpans` (flat array with parent references), `FindErrorSpans`.

## Waterfall

`AnalyzeWaterfall(events)` returns per turn: `wall_clock_ms`, `total_tool_time_ms`, `llm_time_ms`, `overlap_ratio` = `(totalToolTime - mergedToolWallClock) / totalToolTime` (0 sequential, 1 fully parallel), `critical_path_ms` (longest chain of non-overlapping intervals), `bottleneck_tool` / `bottleneck_duration_ms` (the longest tool), `parallel_groups` (interval merging of `[start, end)`), `sequential_chain`.

## Document

```json
{
  "session_id": "...", "vendor": "...", "endpoint": "...", "model": "...",
  "created_at": "...", "exported_at": "...",
  "summary": {}, "events": [],
  "span_tree": { "kind": "session", "children": [] },
  "waterfall": [ { "turn_index": 1, "wall_clock_ms": 0, "overlap_ratio": 0 } ],
  "error_spans": []
}
```

Output file `trace-<session-id>.json` in the working directory.

## OTLP / GenAI export

`/export-trace --otel <id>` (alias `--otlp`) renders the same events as an OTLP/HTTP protobuf-JSON trace following the OpenTelemetry GenAI semantic conventions, ready to POST to a collector (`:4318`), Jaeger, Tempo or Langfuse; output `trace-<session-id>.otel.json`; the default format is unchanged.

| Span kind | Span name | GenAI attributes |
|---|---|---|
| session root | `agent.run` | `gen_ai.agent.name=ggcode` (`ggcode:subagent:<id>` for a sub-agent run), `session.id` |
| turn | `turn N` | `session.id` |
| llm | `chat <model>` | `gen_ai.operation.name=chat`, `gen_ai.system`, `gen_ai.request.model` / `gen_ai.response.model`, `gen_ai.usage.input_tokens` / `output_tokens`, `gen_ai.conversation.id`; ggcode extras (`ttft_ms`, `think_time_ms`, `cache.*`) under a `ggcode.` prefix |
| tool | `execute_tool <tool>` | `gen_ai.operation.name=execute_tool`, `gen_ai.tool.name`; failures carry `error.type=tool_failure` and an error span status |

The trace id is the SHA-1 of the session id (16 bytes); span ids reuse the deterministic span ids; vendor `google` maps to `gemini`; integers are decimal strings (protobuf-JSON 64-bit mapping).
