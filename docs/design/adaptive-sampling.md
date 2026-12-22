# Adaptive Sampling Control

## Overview

Adaptive sampling dynamically adjusts the LLM's temperature parameter on a per-turn basis, matching the sampling behavior to the current task phase. The reasoning effort is not adapted any more (the adaptive effort switcher was removed; the effort is the user's, `high` by default) — sampling controls output diversity only.

## Motivation

All major coding agents (Claude Code, Cursor, Aider, Codex CLI) use a fixed temperature throughout an entire session. However, the optimal temperature varies significantly by task phase:

- **Exploration/planning**: Slightly higher temperature (0.3-0.5) encourages diverse hypotheses about the codebase.
- **Code editing**: Low temperature (0.0-0.2) for deterministic, precise edits that match existing patterns.
- **Error recovery**: Very low temperature (0.0) to avoid compounding errors with creative but wrong guesses.
- **Creative writing**: Moderate temperature (0.4-0.6) for natural language fluency in commit messages and docs.

## Design

### Phase Detection

The controller uses a sliding window of recent tool interactions (the same shape the removed adaptive effort switcher used) to classify the current task phase:

| Phase | Temperature | Trigger Condition |
|-------|------------|-------------------|
| `phaseExploration` | 0.4 | >50% read-only tools in window |
| `phaseCodeEdit` | 0.1 | File edits comprising >=33% of window |
| `phaseErrorRecovery` | 0.0 | 2+ errors in recent window |
| `phaseCreative` | 0.5 | Creative tools (git_commit) >=50% of window |
| `phaseNone` | — (no change) | Insufficient data |

Priority order: error recovery > code editing > creative > exploration.

### Lifecycle

1. **Record**: After each tool execution, the tool name and error status are appended to the sliding window.
2. **Classify**: Before each LLM call, the window is analyzed to determine the current phase.
3. **Apply**: If the recommended temperature differs from the current setting by >=0.05, it is applied via `SamplingConfigProvider.SetTemperature()`.
4. **Restore**: After the LLM call completes, the previous temperature is restored.

### User Override

When the user explicitly sets temperature via config (`temperature` field) or slash command, the controller stays dormant. This matches the contract the effort has always had with an explicit setting.

### Provider Support

The `SamplingConfigProvider` interface is implemented by:

- **AnthropicProvider** — sends `temperature` and `top_p` in the MessageNew API request
- **OpenAIProvider** — sends `temperature` and `top_p` in the Chat Completion API request  
- **GeminiProvider** — sends `temperature` and `top_p` in the GenerateContent config

When a provider does not implement this interface (e.g., Copilot), the controller is a no-op.

## Files

| File | Purpose |
|------|---------|
| `internal/agent/adaptive_sampling.go` | Controller: phase detection, temperature recommendation, apply/restore |
| `internal/agent/adaptive_sampling_test.go` | Unit tests for phase classification, override, sliding window |
| `internal/provider/provider.go` | `SamplingConfigProvider` interface definition |
| `internal/provider/anthropic.go` | Anthropic temperature/topP in API request |
| `internal/provider/openai.go` | OpenAI temperature/topP in API request |
| `internal/provider/gemini.go` | Gemini temperature/topP in API request |

## Relationship to Reasoning Effort

The adaptive effort switcher (per-turn reasoning depth) was removed: the effort is the user's and only changes when the user switches it. Sampling stays adaptive under an unset temperature.

| Aspect | Reasoning effort (manual) | Adaptive Sampling |
|--------|---------------------------|------------------|
| Controls | Reasoning depth (thinking budget) | Output diversity (temperature) |
| Interface | `ReasoningEffortProvider` | `SamplingConfigProvider` |
| Granularity | low/medium/high | 0.0-0.5 continuous |
| Composable | Yes — the user's effort applies while sampling adapts | Yes |

The sampling controller runs before each `streamChatResponse` call and restores the temperature afterward; the effort controller that used to run beside it was removed (the effort is the user's, see `docs/guide/providers.md`).
