# ADR-0001: Prospective intentions vs keyed session instructions

Status: accepted. Components: `internal/intentions`, `internal/tool/intention_tools.go`, `internal/agent/keyed_instructions.go`, `internal/session/instructions.go`.

## Context

Two persistence layers with different lifecycles:

- **Keyed session instructions** - read-time standing directives keyed into session context ("always run tests before committing"), injected into every relevant session on load.
- **Prospective intentions** - write-time "when X happens, do Y" statements that stay dormant until a cue fires (file change, cron time, observed event), then surface with the originating utterance.

Without a ruling an intention could be injected as a standing instruction (a deferred trigger becomes an always-on directive) or a session instruction stored as an intention (standing guidance becomes a one-shot trigger).

## Decision

1. **Namespace isolation.** Intentions persist under `memory.intentions.*` in one per-`$HOME` store (`~/.ggcode/intentions/intentions.json`, shared by every seat and session on the machine, `"namespace": "memory.intentions"` marker, cross-process flock sidecar). Keyed instructions stay under `session.instructions.*`. Neither layer reads or writes the other's keys; loaders refuse files whose namespace marker mismatches.
2. **No injection.** Intentions never enter session context at read time; they surface only when their cue fires, through the session emit path cron uses, carrying the verbatim origin excerpt plus an explicit realize/retire instruction. Firing only enqueues a prompt - the engine never acts autonomously.
3. **Capture invariants.** `put` requires statement, cue family, cue pattern, origin session and origin excerpt; duplicates on (statement, family, pattern) are suppressed among pending intentions; lifecycle `pending -> fired -> realized|retired` (fire-once by default, `repeat` re-arms with a cooldown).
4. **Any merge is a read-side join, never a storage migration.** A unified "agent commitments" view may read both stores (or re-target the keyed surface onto the intention store with an always-on cue family); each keeps its own write path, lifecycle and provenance. A single schema would be lossy for a perpetual or a fire-once side.

## Cue families

`file` (glob change, `FileWatchTrigger` semantics: prime-then-fire), `time` (cron expression via `cron.NextTime`), `event` (case-insensitive substring over pushed observations, `Engine.Observe`, exercised through the intention tool's `observe` action; production feeds such as IM or tool-result auto-push are the extension point). A poll-adapter family (deadlines, webhooks) registers as a new `CueFamily` plus a poll hook - no schema change.

## Consequences

- Concurrent seats sharing one `~/.ggcode` are serialized by flock + read-under-lock; a fired intention is re-checked for activity inside the mutation, so two seats cannot double-fire.
- With no captured intentions the engine polls an empty store and emits nothing. Wiring is additive at the construction sites (`cmd/ggcode/tui2_intentions.go`, `daemon.go`, `desktop/wailskit/chat.go`); under tui2 a fired cue is submitted through the shell like a cron firing.

## Keyed layer

- **Storage:** every put/remove appends an immutable `instruction` record to the session JSONL (actor provenance + timestamp); loading folds records last-wins per key independently of message/checkpoint replay, so entries survive revert, compaction and restart; older binaries skip unknown `instruction` lines.
- **Write gate:** `Agent.PutKeyedInstruction` / `RemoveKeyedInstruction` accept only `user` and `parent-agent` provenance; subagent, MCP, tool-result and model provenance are rejected before any mutation. Every attempt leaves an audit line (`debug.Log`) and the record log.
- **Render:** entries render as sorted keyed blocks in the dynamic system prompt; only a changed entry's block rewrites, and put/remove prepend one delta line inside that block at the next assembly (announce bit consumed on shipment) - no extra model turn.
- **Surface:** tui2 `/instructions` (aliases `/context`, `/memory`, `/rules`) lists the keyed blocks in the context panel; there is no production writer in the tree at the moment (the `parent-agent` writer is reserved for the spawn/subagent configuration surface).
