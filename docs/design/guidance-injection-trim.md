# Guidance injection: delivery paths and budget

Code: `internal/agent/guidance_budget.go`, `guidance_append.go`, `guidance_conflict.go`,
`guidance_stats.go`, `harness_tuning.go`, `trim_shared_helpers.go`. User-facing summary of the
budget, stats and manual overrides: `docs/guide/agent-quality.md`, "Guidance budget, stats and
overrides".

"Guidance" is text the harness adds to the model's context outside the normal tool-result path.
Only correctness and safety signals use it; heuristic coaching nudges were dropped as noise.

## Two funnels

| Funnel | Lands in | Current callers |
|---|---|---|
| `appendGuidance(&result, hint)` | appended to the tool result (`\n\n` + hint) | post-write integrity warnings, `checkGitDestructive`, batch-edit conflict warnings, `mutate_outcome.go` non-atomic notes (`[non-atomic]`), `runPostWriteWarnings` |
| `injectGuidance(text)` | a synthetic `user` message mid-turn | `chat_response_processing.go` (false premise, stale-observation reverify, phantom verify, reasoning/action alignment, trajectory health), `giveup_revert.go`, `tool_integration_monitor.go` |

Direct `contextManager.Add(user)` calls (disk-space advisory, self-review summary, inline
tool-call format reminder) bypass both funnels and are not budgeted.

## Budget (`guidanceBudget`, reset every user turn in `conversation_loop.go`)

- `guidanceBudgetPerTurn = 2` injected non-critical messages; `guidanceBudgetBytesPerTurn = 2048`
  bytes of appended non-critical hints; `guidanceBudgetCriticalBytesPerTurn = 1024` bytes for
  critical hints (critical hints skip the count limit); `[guidance-conflict]` hints skip the count.
- A hint is critical when its leading bracket tag (`hintTagRe`) matches `criticalHintTags`
  case-insensitively: `CRITICAL`, `PERMISSION`, `IRREVERSIBLE`, `DESTRUCTIVE`, `SAFETY`,
  `SECURITY`, `BLOCKED`, `FATAL`, `pre-commit-build-gate`, `hardcoded-secret`, `path-traversal`,
  `git-destructive`, `non-atomic`, `read-only`.
- `appendGuidance` drops a hint already contained in the result text and one whose tag was already
  delivered this turn (`allowDeduped`); delivered hints are recorded by `guidanceStats.record`.

## Conflict detection and overrides

`detectGuidanceConflict` compares a new `injectGuidance` message with the hints delivered this
turn; a contradiction adds a `[guidance-conflict]` message. `harnessOverrideSuppresses` makes
`injectGuidance` (not `appendGuidance`) drop tags listed in `~/.ggcode/harness-overrides.json`;
no command writes that file (`/guidance` prints runtime stats only).

Adding a mid-run reminder is the last resort: fix the tool result, the prompt, or a gate.
