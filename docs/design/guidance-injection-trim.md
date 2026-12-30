# Guidance injection: budget and remaining injectors

Code: `internal/agent/guidance_budget.go`, `guidance_append.go`, `guidance_conflict.go`,
`guidance_stats.go`, `harness_tuning.go`, `trim_shared_helpers.go`.

"Guidance" is text the harness adds to the model's context outside the normal tool-result
path. In late 2026 the ~150 heuristic detectors that produced it were removed as noise
(#5940, #5942); what remains is the delivery mechanism below plus a small set of
correctness and safety signals.

## Two funnels

| Funnel | Lands in | Used by |
|---|---|---|
| `appendGuidance(&result, hint)` | appended to the tool result content (`\n\n` + hint) | post-write integrity warnings, `checkGitDestructive`, batch-edit conflict warnings, `mutate_outcome.go` non-atomic outcome notes (`[non-atomic]` tag), the multi-file `runPostWriteWarnings` path |
| `injectGuidance(text)` | a synthetic `user` message added to the context mid-turn | `chat_response_processing.go` (false premise, stale-observation reverify, phantom verify, reasoning/action alignment, trajectory health), `giveup_revert.go`, `tool_integration_monitor.go` |

`injectGuidance` is live, not a no-op: it delivers when the budget allows. Direct
`contextManager.Add(user)` calls (disk-space advisory, self-review summary, inline
tool-call format reminder) bypass both funnels and are not budgeted.

## Budget (`guidanceBudget`)

Reset at the start of every user turn (`conversation_loop.go`). Per turn:

- `guidanceBudgetPerTurn = 2` injected non-critical messages;
- `guidanceBudgetBytesPerTurn = 2048` bytes of appended non-critical hints;
- `guidanceBudgetCriticalBytesPerTurn = 1024` bytes of critical hints (critical hints skip
  the count limit);
- hints tagged `[guidance-conflict]` bypass the count limit.

A hint is *critical* when its bracket tag (first line, `hintTagRe`) case-insensitively matches
one of `criticalHintTags`: `CRITICAL`, `PERMISSION`, `IRREVERSIBLE`, `DESTRUCTIVE`,
`SAFETY`, `SECURITY`, `BLOCKED`, `FATAL`, `pre-commit-build-gate`, `hardcoded-secret`,
`path-traversal`, `git-destructive`, `non-atomic`, `read-only`.

`appendGuidance` additionally drops a hint whose text is already contained in the result
(per-file detectors emit the same text once per file) and one whose tag was already delivered
this turn (`allowDeduped`). Every delivered hint is recorded in
`.ggcode/memory/guidance-stats.jsonl` (`guidanceStats.record`); suppressed counts are logged
under the `guidance-budget` debug category.

## Conflict detection

Before delivering an `injectGuidance` message, `detectGuidanceConflict` compares it with the
hints already delivered this turn; a contradiction adds a `[guidance-conflict]` message.

## Manual suppression

`harness_tuning.go` reads `~/.ggcode/harness-overrides.json` (a JSON map of hint tag ->
`{"tier": 0}`); a tag present there makes `harnessOverrideSuppresses` return true and
`injectGuidance` drops that tag (not `appendGuidance`). Nothing in the tree writes the file
any more: `SetHarnessSuppressed` / `ClearHarnessOverride` have no callers and the `/guidance`
slash command only prints runtime stats, so the file is maintained by hand.

## Adding a new reminder

Prefer fixing the tool result, the prompt, or a gate that blocks. A mid-run reminder is the
last resort and competes for two slots per turn.
