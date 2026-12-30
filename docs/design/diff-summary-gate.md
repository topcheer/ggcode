# Diff summary self-review gate

Code: `internal/agent/diff_summary_gate.go`; called from
`internal/agent/chat_response_processing.go` on the turn's exit path.

When the agent produces a turn without tool calls and the preceding gates (incomplete todos,
fulfilment, final-turn evidence, research report, sync verify, change reconciliation,
adversarial review) let it finish, `checkDiffSummaryGate(runStats)` runs once per run
(`diffSummaryState.fired`, reset in `run_stream_setup.go`):

1. Returns early unless this run called a mutating source-edit tool (`codeChangedInRun`).
2. Runs `git diff --stat HEAD` (falls back to `git diff --stat` when there is no `HEAD`),
   scoped to the files recorded in `RunStats.FilesEdited` after dropping harness-state paths
   (`util.FilterHarnessStatePaths`); on a shared tree this keeps other agents' edits out of
   "your changes". If the scoped stat fails, it retries whole-tree. `.ggcode/` is excluded by
   pathspec, untracked files are appended from `git status --porcelain` as `path | 0 +`, and
   any path matched by `git check-ignore --no-index` is dropped. Each git call has a 5 s
   timeout (`gitDiffTimeout`).
3. Needs at least `diffSummaryMinFiles = 2` file lines (single-file edits already have per-edit
   diffs); shows at most `diffSummaryMaxFiles = 15` and appends `  ... and N more`.
4. Adds a `user` message:

   ```
   [Self-review: you are about to finish. Here is a summary of your changes (git diff --stat of the files edited this run; .ggcode/ and git-ignored paths excluded). Review this list, verify each change is intentional, complete, and matches the user's request.]
     path/to/a.go | 12 ++++---
     ...
   ```

   (the scope note reads `git diff --stat` when the whole tree was used) and returns
   `chatTurnContinue`, so the model gets one more iteration to react.

No configuration; deterministic, no LLM cost. Debug category `diff-summary`.
