# Prompt Submission Latency

What happens between the user pressing Enter and the first model token, and which steps can cost time. The frontend described is tui2 (`internal/tui2`); the agent-side steps are the same for every frontend.

## Call chain

```
UI thread (Shell.Submit, internal/tui2/shell.go)
  ├─ OnUserPrompt hook; a busy run queues the prompt instead of rejecting it
  ├─ the user entry is appended to the in-memory transcript; composer cleared
  └─ startTurn -> startTurnGoroutine: the turn runs in safego.Go("tui2-backend-turn")

turn goroutine (runBackendTurn -> AgentBackend.RunTurn -> runUserTurn)
  ├─ filemention.ExpandMentions (only when the prompt contains "@"): stat + read of each
  │  mentioned file / directory; the transcript keeps the mention text, the model gets the contents
  ├─ agent.RunStreamWithContent(ctx, content, onEvent, origin)
  │    ├─ contextManager.Add(user message)  - token estimate: the provider's CountTokens is called
  │    │                                     under a 100 ms budget with a local-estimate fallback; a
  │    │                                     provider answering in under 1 ms is treated as a local
  │    │                                     estimator and not called again
  │    ├─ maybeAutoCompact: token-count check; at or above the threshold it schedules the
  │    │   background summary and returns at once (no wait on this path)
  │    ├─ tools.ToDefinitions(): the tools array
  │    └─ loop iteration 0: consumeReadyPreCompact (apply a finished background summary),
  │        Messages() (copy of the list under the lock), streamChatResponse -> provider.ChatStream
  │        (provider message conversion + JSON, then the HTTP POST)
  └─ persistMessage / AppendMessagesBatchToDisk: the session JSONL is written from this
     goroutine, never from the UI thread

stream events -> onEvent -> UI updates -> first token rendered
```

## Where the time goes

| Step | Cost | Notes |
|---|---|---|
| Transcript append on the UI thread | microseconds | in-memory only; the JSONL write is on the turn goroutine |
| `ExpandMentions` | 1-50 ms per mentioned file, more for large files (capped) | off the UI thread; delays the request, not the UI |
| `contextManager.Add` | 0-1 ms (local estimate); up to 100 ms per call while the provider's count RPC is used | `Manager.countTokens` falls back to the local estimate on error or timeout and stops calling a provider that turns out to be local |
| `maybeAutoCompact` | ~0 ms | scheduling only; the summary itself runs in the background (see `background-precompact-design.md`) |
| `Messages()` copy | 0.01 ms (a few messages) to a few ms (hundreds of messages with large tool results) | linear in history, once per model call |
| Message conversion + JSON serialization | 0.1-50 ms | linear in history; large tool results dominate |
| HTTP POST to the model | 0.5-3 s first run; 1-10 s+ with a 10-500 KB payload | upload of the prefix plus the provider's time to first byte; a cached prefix does not shorten the upload, only the provider's processing |

Before the first request the harness work is a few milliseconds on an empty session and tens of milliseconds on a long one; the first-token latency is dominated by the network call.

## What is deliberately not done

- No synchronous compaction on the submit path: a context at the threshold schedules the background summary and the request goes out as it stands; the only synchronous summary is the prompt-too-long retry, after the provider has already rejected a request.
- No pre-send truncation of old messages to shrink the upload: a cut rewrites the prompt prefix and turns every following request into a full cache miss (see `prompt-prefix-cache.md`); the context shrinks only through the LLM summary.

## Measuring

The `[ctx]` debug category logs token counts and the auto-compact decision; the provider's usage report on the stream-done event carries the cached-input ratio per call (`prompt-prefix-cache.md` describes the `ctxstats` sampler for per-turn attribution). `/export-trace` (`execution-trace-span-tree.md`) gives per-turn wall clock, LLM time and tool time.
