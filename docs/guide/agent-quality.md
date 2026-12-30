# Agent-quality heuristics

Mechanisms that shape the model's context and memory without being permission gates. Gates that
deny, ask or warn: [gates.md](gates.md). Source checks on write: [write-time-checks.md](write-time-checks.md).

## Ask quality gate

`internal/agent/ask_quality_gate.go`, run on every `ask_user` call before execution; deterministic,
no LLM cost, reset per run. One tripped question refuses the whole batch.

| Check | Behaviour |
|---|---|
| Self-answerable question | Title or prompt matches one of five patterns (file/dir exists, "signature of", "which branch/commit/tag", `go.mod`/`package.json`/`Cargo.toml` + "which/what version"): refused with "[Ask Gate] The question ... is self-answerable from the codebase or environment"; the model is told to use `read_file`/`grep`/`git`. |
| Repeated question | Fingerprint of normalised title + prompt + sorted choice labels already seen this run: refused with "[Ask Gate] Question ... was already asked this run". Fingerprints are recorded after a successful `ask_user` result. |
| Safe default present | A choice label containing `default`, `recommended`, `safe`, `preserve`, `skip`, `current` or `keep`: the call proceeds and its result carries "This question exposes a safe default choice. If the user does not answer ..., proceed with the stated default and declare the assumption". |

## Turn context

Each user turn gets a trailing block headed `[Turn context - agent-assembled for this prompt]`
(`agent_prompt_inject.go`), never the cached system prefix. It carries:

- **Turn impact report** (`turn_impact.go`): `## Turn Impact (previous run, informational only)` - risk tier
  `high` (a destructive-flagged shell command), `medium` (any source-mutating shell command or more than 5
  files) or `low`; `Files touched (N)` with the first tool per file; files under `.ggcode/worktrees/<name>/`
  listed as `Files touched in worktree <name>` (marked NOT the main tree); source-mutating shell command count
  with the destructive subset. Destructive is a keyword check (`git push`, `git reset`, `git clean`, `rm -rf`,
  `mkfs`, `dd if=`, `shutdown`, ...) that over-reports.
- **Environment fingerprint drift** (`env_fingerprint.go`): sha256 of `go.mod`, `go.sum` and `go version` in
  `.ggcode/env-fingerprint.json`. First run stores the baseline silently; a change updates it and adds
  "[env-drift] environment fingerprint changed since the last run (... -> ...)" so earlier build/test results
  are re-verified.
- **Failure attribution memory** (`playbook_failures.go`, `counterfactual_repair.go`): up to 20 "task type +
  suspect tool/file" entries in `.ggcode/playbook_failures.json`, entries older than 14 days not shown; up to
  2 per turn, task-type matches first, as `## Failure Attribution Memory (learned from past failed runs)` with
  a `→ fix:` step chosen by tool class (600 chars cap).
- The open autopilot goal, system-prompt injector/layers, and change-gated sections (e.g. the shared-workspace
  roster).

## Shift handoff

A fresh (non-resumed) session gets `## Previous Session Handoff` in its system prompt: the most recent session
of the same workspace with user interaction, if it ended within 72 hours - title, "ended N minutes/hours/days
ago", `Goal:` (first human message), `Last state:` (last assistant message), 280 runes each, 800 runes in total,
ending with "Treat this as background context only" (`internal/agentruntime/handoff.go`, one session load).
`disable_handoff: true` turns it off.

## Self-model

`internal/agent/self_model.go` records every tool outcome per tool name in `<workspace>/.ggcode/self_model.json`
(`success`, `fail`, `lastFail` cut to 80 chars; mode 0600, atomic write, merged on load). `DelegationContext()`
renders `[agent self-model] proven strengths: <tool> <rate>%(<calls>) ...` for the top 3 tools with ≥ 3 calls,
plus up to 3 declared limits, into sub-agent and teammate prompts (`internal/agentruntime/prompt.go`). Nothing
writes declared limits; the card lists strengths only.

## Guidance budget, stats and overrides

- **Budget** (`guidance_budget.go`): tool-result hints (`appendGuidance`) and per-turn injections
  (`injectGuidance`) share a per-turn budget of 2 injected messages and 2048 bytes; hints whose leading bracket
  is a critical tag (`SECURITY`, `DESTRUCTIVE`, `BLOCKED`, `hardcoded-secret`, ...) bypass the count with a
  1024-byte allowance. A tool-result hint whose text or leading `[tag]` was already delivered this turn is
  dropped. Suppressions are logged under `guidance-budget`.
- **Stats** (`guidance_stats.go`): at run end every guidance tag is appended to `.ggcode/memory/guidance-stats.jsonl`
  as `{"ts","model","tag","delivered","suppressed"}`; the last delivered text per tag is rewritten to
  `.ggcode/memory/guidance-hints.jsonl`.
- **Manual overrides** (`harness_tuning.go`): `~/.ggcode/harness-overrides.json` maps a tag to `{"tier":0,...}`;
  `injectGuidance` drops such tags. The file is hand-edited (no command writes it); a corrupt file is moved to
  `.bak` and ignored. `/guidance` prints runtime stats only: iterations, tokens in/out, context usage, strategist
  calls, no-progress streak, goal.

## Decision audit ledger

`GGCODE_AUDIT_LEDGER=/path/audit.jsonl` appends one entry per tool result (`internal/agent/audit_ledger.go`,
`internal/audit`): `seq`, `time`, `session`, `tool`, `status` (`ok`, `error`, `cancelled`, `invalid`,
`approved`, `user_denied`, `ask_timeout`, `policy_denied`), `input_hash`, `duration_ms`, `err` (300 chars),
`invariant_id` (on `invalid` entries from `block` invariants and workflow preconditions; `warn` matches are only
logged), `rationale` (the call's `arg_rationale`, 500 runes), `prev_hash`, `hash` (SHA-256 chain).

```sh
ggcode audit report --path audit.jsonl [--session ID] [--files a,b] [--strict]
ggcode audit viz    --path audit.jsonl [-o ggaudit.html] [--session ID] [--max-entries N] [--no-open]
```

`report`: chain verification (tamper evidence first), approval timeline, policy-denied and invariant counts,
A2A peer/task attribution, per-tool activity, error clusters; `--files` adds a blast-radius hint (`copy` <
`code` < `critical`); `--strict` exits non-zero on a broken chain. `viz`: a self-contained HTML timeline
(escaped rationale/error text, degraded banner when verification fails), opened unless `--no-open`.

## `why` lookup

The `why` tool (`internal/tool/why.go`) takes `target` (a path, optionally `path:line`) and resolves it to the
checkpoint edit intents that touched the file: up to 3 tasks with description and latest rationale. Without
checkpoints it searches session transcripts (up to 10 hits, 400-char excerpts) and shows the original user
prompt. Local only.

## Learning-artifact inventory

`ggcode bom [--workspace DIR] [--home DIR]` prints a read-only JSON bill of materials of every persisted artifact
that shapes behaviour (`internal/bom/bom.go`):

| `type` | Store (project and global) | `promotion_gate` |
|---|---|---|
| `skill` | `.ggcode/skills/*/SKILL.md` | `manual` |
| `skill-staged` | `.ggcode/skills-staging/*/SKILL.md` | `manual` |
| `memory` | `.ggcode/memory/*.md` | `auto` for keys with a `research-`, `build-`, `release-` or `preference-` prefix, else `manual` |
| `traj-insight` | `.ggcode/trajectory-learnings.jsonl` (one entry, `items` = line count) | `auto` |

Entries carry `name`, `scope`, `path`, `sha256` (first 12 hex), `bytes`, `modified`, `enabled` (skills; honours
`~/.ggcode/disabled_skills.json`) and `promotion_gate`; the report ends with per-type `counts` and unreadable
stores under `warnings`.

## Statistics only

Counters that never reach the conversation and are not exposed by any config key, command or tool: error budget
(20-call window, 0.85 SLO), trajectory confidence, cross-detector consensus, compounded uncertainty, action
hedging, capability boundary, premature-termination guard, plan adherence, tool effectiveness, build idempotency,
edit coverage, serial read, and the response-quality scorer (last 100 runs; weights and regression thresholds in
[quality-regression-detection.md](../design/quality-regression-detection.md)).

The `code_health` tool (`internal/codehealth`) is manual, nothing runs it automatically: functions with cyclomatic
complexity ≥ 11 (default), top 20 per report, `vendor`/`testdata`/`node_modules`/`.git`/`third_party` excluded.
