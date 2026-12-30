# Auxiliary model routing (`aux_model`)

Code: `internal/agent/model_routing.go`; config `aux_model` (`internal/config/config.go`,
top level); wiring `SetAuxModel` in `cmd/ggcode/root.go`, `pipe.go`, `daemon.go`,
`peer_seat.go` and `internal/acp/agent_loop.go`.

`aux_model` names a model served by the same resolved endpoint (same vendor / key /
protocol). `SetAuxModel(resolved, model)` clones the endpoint with `Model = aux_model`
(no-op when empty or equal to the main model). `auxProviderFor()` lazily builds the second
provider; if construction fails it logs once and permanently falls back to the main provider,
so routing can never break compaction or the strategist.

Call sites (everything else uses `a.provider`):

| Call | Site |
|---|---|
| `CheckAndSummarize(ctx, a.auxProviderFor())` - reactive compaction | `agent_compact.go` |
| `SummarizationProvider()` - manual `/compact` and pre-compaction summaries | `agent_precompact.go` |
| autopilot strategist `Chat` | `autopilot_strategist.go` |
| `HealthCheck` (`auxChat`) | `health_check.go` |
| model cascade probe (`aux := a.auxProviderFor()`) | `model_cascade.go` |

Debug logs under the `agent` category: `model routing: auxiliary calls routed to %q (main: %q)`
or `model routing: aux provider build failed for %q, falling back to main model: %v`.
Unset `aux_model` is byte-for-byte the previous behaviour.
