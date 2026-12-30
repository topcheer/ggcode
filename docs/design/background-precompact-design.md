# Background Pre-Compaction Design

`internal/agent/agent_precompact.go`

## Problem

When the token count passes `AutoCompactThreshold()`, a synchronous compaction inside the run makes a full LLM call (`Manager.Summarize`) before anything else happens - seconds of dead time the user watches. After a run completes the agent is idle until the next message; that idle time can carry the summary instead.

## Design

```
maybeAutoCompact (tokens >= threshold, no pass running, cooldown over, CompactGain > 0)
        │ emits "[Auto-compressing context (N tokens)...]", arms a 2-minute cooldown
        ▼
StartPreCompact: snapshot the conversation, run the summary on a goroutine
        │ pre_compact hook → preflushFacts → 6s delay → snapshot.Compact(bgCtx, aux provider)
        ▼
consumeReadyPreCompact (top of every loop iteration, and first in the prompt-too-long retry)
        ├─ still running → continue without waiting
        ├─ failed / cancelled → say so, continue
        └─ done → ApplyCompactResult(snapshot, result): apply if the live list still
                   contains the snapshot's last message; append what arrived since
```

### Scheduling (`maybeAutoCompact`, `agent_compact.go`)

- Runs once at run start (`conversation_loop.go`), before the first model call, when `TokenCount() >= AutoCompactThreshold()`.
- Skips while a pass is running or inside the 2-minute cooldown that starts with every scheduling, so a context that cannot shrink does not re-run the summary on every check.
- Skips when `Manager.CompactGain() <= 0`: above the threshold does not mean there is something to summarize (the verbatim tail may hold nearly the whole context), and a summary that replaces nothing leaves the context above the threshold.
- `RequestAutoCompact` (the `compact_context` tool) goes through the same `StartPreCompact`; below the threshold it schedules nothing.

### The background pass (`StartPreCompact`)

- `precompactState` holds `done`, `cancel`, `startedAt`, `startTok`, the `ctxpkg.CompactSnapshot` (messages, `OrigLen`, `LastMsgID`, window, reserve, todo path, version) and the `CompactResult`.
- The goroutine runs under `safego.Go` with its own context (`precompactBackgroundTimeout` = 180s, derived from the agent's shutdown context), independent of any user request: a user cancel never aborts the summary.
- Sequence: `pre_compact` hooks (trigger `auto`), `preflushFacts` (persist constraint-line facts before they are folded), a `precompactStartDelay` of 6s (a burst of quick turns does not start a summary per turn), then `snapshot.Compact` on `SummarizationProvider()` (the `aux_model` when configured). One retry on transient transport errors (`isRetryableCompactError`).
- No mechanical fold runs before the summary: a mid-conversation rewrite (reasoning placeholders, superseded reads) changes the prompt prefix and turns the next request into a full-price cache miss on every turn near the threshold (see `prompt-prefix-cache.md`). The LLM summary is the only thing that shrinks a near-limit context.

### Applying the result (`consumeReadyPreCompact`, `Manager.ApplyCompactResult`)

- Never waits. It is polled at the top of every conversation-loop iteration, so a long run applies the result before its next request; the prompt-too-long retry (`tryReactiveCompact`) also tries it first.
- The result is applied only if the live message list still contains the snapshot's `LastMsgID`; messages appended after that anchor are kept and follow the compacted prefix. A user reset (`/clear`, rewind) or a benign internal trim during the window makes `ApplyCompactResult` reject the result (`LastCompactRejectReason`: `CompactRejectUserReset`, `CompactRejectBenignTrim`, `CompactRejectNoChange`, `CompactRejectEmpty`) and the pass reports `[Auto-compressing context... result discarded (messages changed)]`.
- On apply: guidance counters reset, `compaction` hooks run with trigger `auto`, the checkpoint is saved for the snapshot's last message id, and the user sees `[Auto-compressing context... done (N → M tokens)]`.

### Cancellation

`CancelPreCompact` is called on `Agent.Close`, `SetContextManager`, `Clear` and when the tui2 backend runs a manual compaction (`CompactContext`): it drops the state, marks it cancelled and cancels the context; the goroutine closes `done` and a later consumer sees the cancelled flag rather than a stale result. `PreCompactStatus` reports whether a pass is running (start time and token count) for status displays.

## Related files

- `internal/agent/agent_compact.go` - `maybeAutoCompact` scheduling and cooldown, reactive compact on prompt-too-long
- `internal/agent/agent_compact_request.go` - `compact_context` tool path
- `internal/agent/conversation_loop.go` - the per-iteration consume
- `internal/context/manager.go` - `CompactSnapshot`, `ApplyCompactResult`, `CompactGain`
- `docs/design/context-management.md` - the compaction pipeline as a whole
