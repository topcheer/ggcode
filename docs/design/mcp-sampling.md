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
unresolved tool-result ids. The reply is `SamplingResult` with `role`, `content`
(text / image / `tool_use` blocks) and `stopReason`.

## Client side (`handleSampling`)

- No handler -> `-32601 sampling not supported`.
- Parse/validation failure -> `-32602 invalid sampling params: <err>`.
- The handler runs under a 60 s timeout; an error -> `-32603 sampling failed: <err>`.
- `sampling` (with tool support) is advertised in the client capabilities only when a handler
  is set, so servers on a ggcode without a provider never call it.

## Runtime handler

`newMCPSamplingHandler(providerFn, disabled)` is registered in
`BuildInteractiveRuntimeCore`; `providerFn` closes over `core.samplingProvider`, which
`SetConfigAgent` sets from the agent's provider once the agent exists (MCP connects first).

Gates, in order:

- `mcp_sampling_disabled: true` (endpoint-independent config flag) ->
  `mcp sampling disabled by config (mcp_sampling_disabled) - refusing server sampling request (#1484-D)`.
- `samplingGateAllow`: at most `samplingRateLimit = 60` requests per minute and
  `samplingMaxInFlight = 2` concurrent; over the limit the request is refused with
  `mcp sampling rate limit exceeded (60/min) ...` / `mcp sampling concurrency limit reached (2) ...`.

Then `mcpSamplingHandlerWith`:

- `maxTokens = mcp.EffectiveMaxTokens(params.MaxTokens)` - clamped to `MaxSamplingTokens = 4096`
  (also used when the server sends 0 or nothing).
- The server's `temperature`, `stopSequences` and `maxTokens` are applied through
  `provider.SamplingOverride` (set-and-restore, or on a per-call clone when the provider
  supports cloning) so they never leak into the main conversation; `samplingMaxTokensMu`
  serialises sampling calls on the shared provider.
- Server `tools` are converted to `provider.ToolDefinition`s and passed to `Chat`; no tools
  means a plain completion.
- The response is mapped back to `SamplingResult` (`model` = provider name, `role: assistant`):
  text blocks are concatenated into `content`, `tool_use` blocks become `blocks` with
  `stopReason: toolUse`; otherwise `stopReason` is the provider's `max_tokens` /
  `stop_sequence` (inferred as `max_tokens` when output tokens hit the cap) or `end_turn`.

Tests: `internal/mcp/sampling_test.go`, `internal/agentruntime/zz_issue1484_gate_test.go`.
