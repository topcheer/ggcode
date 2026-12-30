# Agent-quality heuristics

Mechanisms that shape the model's behaviour without being permission gates:
what gets added to its context, what is remembered across runs, and which
statistics are kept. Gates that deny, ask or warn live in [gates.md](gates.md);
write-time source checks live in [write-time-checks.md](write-time-checks.md).

## Ask quality gate

`internal/agent/ask_quality_gate.go`, run on every `ask_user` call before
execution (`chat_tool_loop.go`). Deterministic, no LLM cost, reset per run.

| Check | Behaviour |
|---|---|
| Self-answerable question | Title or prompt matches one of five patterns (file/dir exists, "signature of", "which branch/commit/tag", `go.mod`/`package.json`/`Cargo.toml` + "which/what version") - the call is refused with "[Ask Gate] The question ... is self-answerable from the codebase or environment" and the model is told to use `read_file`/`grep`/`git`. |
| Repeated question | A fingerprint of normalised title + prompt + sorted choice labels already seen this run - refused with "[Ask Gate] Question ... was already asked this run". Fingerprints are recorded only after a successful `ask_user` result. |
| Safe default present | A choice label containing `default`, `recommended`, `safe`, `preserve`, `skip`, `current` or `keep` - the call proceeds and the result carries the advisory "This question exposes a safe default choice. If the user does not answer ..., proceed with the stated default and declare the assumption". |

Any question in a batch that trips the first two checks refuses the whole
call; the batch must be re-shaped.

## Turn context

Per-turn text is attached to the new user turn under the header
`[Turn context - agent-assembled for this prompt]` (`agent_prompt_inject.go`), never
to the cached system prefix. It carries:

- **Turn impact report** (`turn_impact.go`): the previous run's write surface
  as `## Turn Impact (previous run, informational only)` - risk tier `high`
  (a destructive-flagged shell command), `medium` (any source-mutating shell
  command or more than 5 files) or `low`; `Files touched (N)` with the first
  tool per file; files under `.ggcode/worktrees/<name>/` listed separately as
  `Files touched in worktree <name>` (marked NOT the main tree); and the count
  of source-mutating shell commands with the destructive subset. Destructive
  is a keyword check (`git push`, `git reset`, `git clean`, `rm -rf`, `mkfs`,
  `dd if=`, `shutdown`, ...) that over-reports on purpose. Inform-only.
- **Environment fingerprint drift** (`env_fingerprint.go`): sha256 of
  `go.mod`, `go.sum` and `go version`, stored in
  `.ggcode/env-fingerprint.json`. The first run records the baseline
  silently; a changed fingerprint updates the baseline and adds one
  "[env-drift] environment fingerprint changed since the last run (... -> ...)"
  note so earlier build/test results are re-verified.
- **Failure attribution memory** (`playbook_failures.go`,
  `counterfactual_repair.go`): `.ggcode/playbook_failures.json` keeps up to 20
  entries of "task type + suspect tool/file" from failed runs; entries older
  than 14 days are not shown. Each turn gets up to 2 entries, task-type
  matched first, as
  `## Failure Attribution Memory (learned from past failed runs)` with a
  `→ fix:` repair step chosen by tool class (600 chars cap).
- The open autopilot goal, system-prompt injector/layers, and change-gated
  sections (for example the shared-workspace roster).

## Shift handoff

A fresh (non-resumed) session gets `## Previous Session Handoff` appended to
its system prompt: the most recent session in the same workspace that had user
interaction, if it ended within 72 hours - title, "ended N minutes/hours/days
ago", `Goal:` (first human message) and `Last state:` (last assistant
message), 280 runes each, 800 runes in total, ending with "Treat this as
background context only". `internal/agentruntime/handoff.go`; deterministic,
one session load. Disable with `disable_handoff: true`.

## Self-model

`internal/agent/self_model.go`. Every tool outcome is recorded per tool name
into `<workspace>/.ggcode/self_model.json` (`success`, `fail`, `lastFail`
truncated to 80 chars, mode 0600, atomic write; loading merges with the
existing file). `DelegationContext()` renders the card - `[agent self-model]
proven strengths: <tool> <rate>%(<calls>) ...` for the top 3 tools with at
least 3 calls, plus up to 3 declared limits - and it is appended to sub-agent
and teammate prompts built in `internal/agentruntime/prompt.go`. Nothing
writes declared limits today, so the card lists strengths only.

## Guidance budget, stats and overrides

- **Budget** (`guidance_budget.go`): hints appended to tool results
  (`appendGuidance`) and per-turn injections (`injectGuidance`) share a
  per-turn budget: at most 2 injected messages and 2048 bytes. Hints whose
  leading bracket is a critical tag (`SECURITY`, `DESTRUCTIVE`, `BLOCKED`,
  `hardcoded-secret`, ...) bypass the count and draw from a 1024-byte
  allowance instead. A tool-result hint whose text, or whose leading `[tag]`,
  was already delivered this turn is dropped. Suppressions are counted and
  logged under `guidance-budget`.
- **Stats** (`guidance_stats.go`): at the end of a run every guidance tag is
  appended to `.ggcode/memory/guidance-stats.jsonl` as
  `{"ts","model","tag","delivered","suppressed"}`, and the last delivered
  text per tag is written to `.ggcode/memory/guidance-hints.jsonl`
  (overwritten each run).
- **Manual overrides** (`harness_tuning.go`): `~/.ggcode/harness-overrides.json`
  maps a tag to `{"tier":0,...}`; `injectGuidance` drops such tags. There is
  no command that writes the file any more (the `/guidance suppress|reset`
  subcommands went with the legacy TUI) - edit it by hand. A corrupt file is
  moved to `.bak` and ignored.
- `/guidance` prints runtime stats only (iterations, tokens in/out, context
  usage, strategist calls, no-progress streak, goal).

## Decision audit ledger

Set `GGCODE_AUDIT_LEDGER=/path/audit.jsonl` to append one entry per tool
result (`internal/agent/audit_ledger.go`, `internal/audit`): `seq`, `time`,
`session`, `tool`, `status` (`ok`, `error`, `cancelled`, `invalid`,
`approved`, `user_denied`, `ask_timeout`, `policy_denied`), `input_hash`,
`duration_ms`, `err` (300 chars), `invariant_id` (on `invalid` entries
from `block` invariants and workflow preconditions; `warn` matches are only
logged), `rationale`, `prev_hash`, `hash` (SHA-256 chain).
`rationale` is the `arg_rationale` argument the model attached to the call,
truncated to 500 runes. Post-hoc commands:

```sh
ggcode audit report --path audit.jsonl [--session ID] [--files a,b] [--strict]
ggcode audit viz    --path audit.jsonl [-o ggaudit.html] [--session ID] [--max-entries N] [--no-open]
```

`report` prints chain verification (tamper evidence first), the approval
timeline, policy-denied and invariant counts, A2A peer/task attribution,
per-tool activity and error clusters; `--files` adds a blast-radius hint
(`copy` < `code` < `critical`); `--strict` exits non-zero on a broken chain.
`viz` writes a self-contained HTML timeline (escaped rationale/error text,
degraded banner when the chain fails to verify) and opens it unless
`--no-open`.

## `why` lookup

The `why` tool (`internal/tool/why.go`) takes `target` - a path, optionally
`path:line` - and resolves it to the checkpoint edit intents that touched the
file: up to 3 tasks with description and latest rationale. Without
checkpoints it falls back to a session-transcript search (up to 10 hits,
400-char excerpts) and shows the original user prompt. Local only.

## Learning-artifact inventory

```sh
ggcode bom [--workspace DIR] [--home DIR]
```

Prints a JSON bill of materials of every persisted artifact that shapes
behaviour (`internal/bom/bom.go`), read-only:

| `type` | Store (project and global) | `promotion_gate` |
|---|---|---|
| `skill` | `.ggcode/skills/*/SKILL.md` | `manual` |
| `skill-staged` | `.ggcode/skills-staging/*/SKILL.md` | `manual` |
| `memory` | `.ggcode/memory/*.md` | `auto` for keys with a `research-`, `build-`, `release-` or `preference-` prefix, else `manual` |
| `traj-insight` | `.ggcode/trajectory-learnings.jsonl` (one entry, `items` = line count) | `auto` |

Entries carry `name`, `scope`, `path`, `sha256` (first 12 hex), `bytes`,
`modified`, `enabled` (skills; honours `~/.ggcode/disabled_skills.json`) and
`promotion_gate`; the report ends with per-type `counts` and lists unreadable
stores under `warnings`.

## Statistics that no longer steer

These recorders still run, but their state never reaches the conversation
(and several have no reader at all):

- **Error budget** (`error_budget.go`): 20-call sliding window against a 0.85
  success-rate SLO.
- **Trajectory confidence** (`confidence.go`): per-run call, failure, edit
  and error-cluster counters plus the provider's last average logprob.
- **Cross-detector consensus** (`consensus.go`), **compounded uncertainty**
  (`compounded_uncertainty.go`), **action hedging** (`action_hedging.go`,
  hedging phrases in assistant text), **capability boundary**
  (`capability_boundary.go`), **premature-termination guard**
  (`premature_termination_guard.go`, 12-step error ring), **plan adherence**
  (`plan_drift.go`, items captured from `exit_plan_mode`), **tool
  effectiveness**, **build idempotency**, **edit coverage**, **serial read**:
  counters only.
- **Response quality scorer** (`response_quality.go`,
  `quality_regression.go`): in-memory ring of the last 100 runs scored 0-1
  from success (0.40), tool efficiency (0.25), error rate (0.15), iteration
  ratio (0.10) and context peak (0.10); after ≥ 3 earlier runs of the same
  provider/model it compares the run with the mean of the last 10 and flags a
  regression (score ≥ 0.15 lower, iteration ratio > 1.6×, error rate above
  max(0.15, 1.8× baseline)) to the debug log only. No config key, command or
  tool exposes it.

For on-demand complexity analysis use the `code_health` tool
(`internal/codehealth`): functions with cyclomatic complexity ≥ 11 (default),
top 20 per report, `vendor`/`testdata`/`node_modules`/`.git`/`third_party`
excluded. It is a manual tool - nothing runs it automatically.
