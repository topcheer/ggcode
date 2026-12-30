# Gemini Reasoning Effort and Tool Choice

`internal/provider/gemini.go`

## Context

`ReasoningEffortProvider` and `ToolChoiceProvider` are optional provider capabilities (`internal/provider/provider.go`). The Gemini provider implements both so that `reasoning_effort` and `tool_choice` configured on a Gemini endpoint are honoured; the registry applies the resolved values on construction (`registry.go`) and `CloneWithModel` preserves them.

## Reasoning effort -> `ThinkingConfig`

`applyReasoningEffort(config)` is a no-op without an effort. `maxTok` is `effectiveMaxTokens()`: a sampling override, else the adaptive output cap, else the configured maximum.

- **Gemini 3 models** map the effort to a thinking level: `low` / `medium` / `high` -> `ThinkingLevelLow` / `Medium` / `High`. With `maxTok <= 1024` the level is `ThinkingLevelMinimal`.
- **Earlier models** use a token budget as a fraction of `maxTok`: `low` 1/4, `medium` 1/2, `high` 3/4, clamped to `[512, maxTok-1]`. With `maxTok <= 1024` the budget is 0 (thinking disabled), because the API minimum budget would not leave room for an answer.

## Tool choice -> `FunctionCallingConfig.Mode`

`applyToolChoice(config, tools)` applies only when the request carries tools:

| `tool_choice` | Gemini mode |
|---|---|
| `auto` | `AUTO` |
| `required` | `ANY` |
| `none` | `NONE` |

`ANY` is downgraded to `AUTO` when the request also carries Gemini built-in tools (the API rejects `ANY` with them).

Both helpers run after the base config is built in `Chat` and `ChatStream`. Tests: `internal/provider/gemini_test.go`. User-facing description: `docs/guide/providers.md`.
