# MCP sampling (server asks the client's LLM)

Code: `internal/mcp/sampling.go` (types, validation), `internal/mcp/client.go`
(`handleSampling`), `internal/agentruntime/mcp_sampling.go` (provider-backed handler), wiring
`internal/agentruntime/interactive_core.go`; `internal/plugin/mcp_loader.go` propagates the
handler to each plugin client.

## Protocol

`sampling/createMessage` carries `messages`, optional `systemPrompt`, `maxTokens`,
`temperature`, `stopSequences`, `toolChoice` and `tools`. `ValidateSamplingParams` rejects
`toolChoice` without tools, a mode other than `auto`/`none`/`required`, tools without a name
or `inputSchema`, duplicate tool names, malformed `tool_use`/`tool_result` blocks and
unresolved tool-result ids. `SamplingContent` blocks are `text`, `image` (`data` + `mimeType`,
converted from request messages) or `tool_use`; the reply is `SamplingResult` with `role`,
`content` and `stopReason`.

## Client side (`handleSampling`)

- No handler -> `-32601 sampling not supported`; parse/validation failure -> `-32602 invalid
  sampling params: <err>`; handler error -> `-32603 sampling failed: <err>` (60 s timeout).
- The `sampling` capability (with tool support) is advertised at initialize only when a handler
  is set.

## Runtime handler

`newMCPSamplingHandler(providerFn, disabled)` is registered in `BuildInteractiveRuntimeCore`;
`providerFn` closes over `core.samplingProvider`, set by `SetConfigAgent` from the agent's
provider (MCP connects before the agent exists).

1. `mcp_sampling_disabled: true` (top-level config) -> refused with `mcp sampling disabled by
   config (mcp_sampling_disabled) - refusing server sampling request (#1484-D)`.
2. `samplingGateAllow`: at most `samplingRateLimit = 60` requests per minute and
   `samplingMaxInFlight = 2` concurrent; over the limit -> `mcp sampling rate limit exceeded
   (60/min) ...` / `mcp sampling concurrency limit reached (2) ...`.
3. `mcpSamplingHandlerWith`: `maxTokens = EffectiveMaxTokens(params.MaxTokens)` clamped to
   `MaxSamplingTokens = 4096` (also for 0/absent); the server's `temperature`, `stopSequences`
   and `maxTokens` go through `provider.SamplingOverride` (set-and-restore, or on a per-call
   provider clone) under `samplingMaxTokensMu` so they never leak into the main conversation;
   server `tools` become `provider.ToolDefinition`s passed to `Chat` (none -> plain completion).
4. Response -> `SamplingResult` (`model` = provider name, `role: assistant`): text blocks joined
   into `content`, `tool_use` blocks become `blocks` with `stopReason: toolUse`; otherwise
   `stopReason` = provider `max_tokens` / `stop_sequence` (inferred `max_tokens` when output
   tokens hit the cap) or `end_turn`.

Tests: `internal/mcp/sampling_test.go`, `internal/agentruntime/zz_issue1484_gate_test.go`.
