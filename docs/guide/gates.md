# Gates

Gates are deterministic checks in the agent loop that deny a tool call, ask the user, or add a
message to the model's context. Modes: [modes.md](modes.md); config keys: [configuration.md](configuration.md).

## Permission layer

`internal/permission`, run per tool call by `executeToolWithPermissionGate` (`internal/agent/agent_tool.go`).

| Setting | Default | Effect |
|---|---|---|
| `default_mode` | `supervised` | `supervised` or `bypass` for new sessions (`auto`/`autopilot` are aliases); `plan` is entered with `enter_plan_mode`. |
| `tool_permissions` | none | `tool: allow\|deny\|ask`. |
| `permission_rules.json` (config dir) | none | Persisted `tool_overrides` and `command_allow_patterns` / `command_denied_patterns` (regex per shell segment), written on an approval dialog's "always" answer. A corrupt file fails closed: the session drops to `supervised`. |
| `allowed_dirs` | `["."]` | File-tool allow-list, enforced in `plan` mode only (non-read-only tools fail with "path not allowed by sandbox policy"); in `supervised`/`bypass` every path passes. |
| `protected_paths` | `.env`, `.env.*`, `.git/` | File tools refuse these writes ("path is protected by file guard"). |
| `sandbox.enabled`, `sandbox.allow_network`, `sandbox.extra_write_paths` | off | Tool sandbox policy (`internal/tool/shell_sandbox.go`). |
| `gates.merge.*` | see [Merge gate](#merge-gate) | Predicate of the `merge_preflight` tool. |

`ConfigPolicy.Check` order: (1) a `deny` or `ask` tool rule from either source applies in every mode;
(2) always-allowed tools pass - `lanchat`, `runtime`, `compact_context`, `recall_compacted`, `set_goal`,
`remember_refusal`, `complete_goal`, `wait_for_external`, `ask_user`, the memory tools - except `switch_mode`
to `bypass`, which asks; (3) command `deny` / `ask` patterns apply in every mode; (4) mode floors. `bypass`
and `supervised` ask for `critical`-tier commands (`rm -rf /`, disk wipes, ...), credential-payload
exfiltration, shell redirects into sensitive paths (`~/.ssh` keys and config, `~/.aws`, `~/.gnupg`, shell rc
files, dotfiles directly in `$HOME`, `.env*`, `*credential*`, `/etc`, cron, launchd/systemd, Windows
scheduler) and file-tool writes to them; `supervised` then applies the per-tool rule and allows unruled
tools. `plan` denies the file-writing tools (`write_file`, `edit_file`, `multi_edit_file`,
`multi_file_edit`, `multi_file_write`, `notebook_edit`, `file_ops`, `batch_replace`) and non-read-only
`mcp__*` tools, asks for critical commands, network exfiltration and out-of-sandbox redirects, and lets
shell commands run.

An `ask` then goes through: **mandatory approval** for `forget_refusal` (every mode, no learned approval);
**approval memory** - after 3 consecutive approvals of the same key (exact resolved path for file tools, `prog arg` for
commands; commands containing `; | & $ \`` or `<(` are never memorised) the next one is auto-approved unless `BlocksAutoApprove`
applies (`medium`+ dangerous commands, network exfiltration, sensitive-path redirects and writes); a denial or a mode switch
clears the memory (200 keys); **ask throttle** - the same request denied twice within 60 s is denied without prompting
("denied twice within the last minute"); **no approval handler** (pipe/headless) - an ask is a denial. A denial returns "Permission denied for tool ..." and audits as
`policy_denied`; user decisions audit as `approved` / `user_denied` / `ask_timeout`.

## Per-call gates

Execution order in `executeTool` (`internal/agent/agent_tool.go`, `chat_tool_loop.go`):

| Gate | Scope | Behaviour |
|---|---|---|
| Argument validation | all tools | Malformed JSON is repaired; unrecoverable JSON, missing required params and schema violations return an error without executing. |
| [Ask quality gate](agent-quality.md#ask-quality-gate) | `ask_user` | Blocks self-answerable or repeated questions. |
| Redacted-marker block | file tools | A `[REDACTED]` marker in write arguments is refused. |
| Session refusal rules | all tools | User prohibitions block matching calls; [session-refusal-rules.md](session-refusal-rules.md). |
| Branch-delete guard | `run_command`, `start_command` | `git branch -D` / `--delete --force` is blocked before execution while the branch has commits no remote has (12 branches probed, 5 SHAs listed); prefix `GGCODE_ALLOW_UNPUSHED_DELETE=1` to confirm. |
| Hooks `PreToolUse` | all tools | A hook can deny the call; [hooks.md](hooks.md). |
| Workflow-spec preconditions | command tools | Blocks or warns on a step's `on_commands` while its `requires` are incomplete; [invariants.md](invariants.md#workflow-spec). |
| Behavior invariants | write/delete/mkdir/move/exec targets | `.ggcode/invariants.json` rules block or warn; [invariants.md](invariants.md). |
| Self-modification warning | file tools | Editing ggcode's own config, memory, prompt, hooks, permission, MCP or skill files adds `[Self-Modification Warning]` (once per path, 3 per run). |
| Destructive git warning | `run_command`, `start_command`, `git_reset`/`git_stash`/`git_revert`/`git_checkout`, `file_ops` | `reset --hard`, `push --force`, `checkout/restore .`, `stash drop`, `rebase`, `filter-branch`, recursive deletes, ... warn once per pattern and command. |
| Prompt-injection guard | web, file-read, search, shell-output and browser tools, `mcp__*` | Output matching an injection pattern is wrapped in `[UNTRUSTED SOURCE: <tool>] --- BEGIN/END UNTRUSTED CONTENT ---`. |
| Guard-zone watchers | every tool result | Tainted-data influence, forged PAUSE/stop pseudo-directives in arguments and exfiltration chains add a user-role message (`taint_influence_check.go`, `exfil_chain_check.go`). |
| Post-write integrity checks | file tools | One warning per write; [write-time-checks.md](write-time-checks.md). |
| Secret redaction | every tool result | Potential secrets are masked before the model sees them. |
| Push-review staleness notice | `git push` | A push past an open PR's older approval notes that the approval is stale (once per branch). |
| Shared-tree notes | `git_checkout`, build/test commands | Build/test on a non-main branch in the shared main tree, or switching that tree to another branch, adds a note (once per branch). |

## Stop-before gates

Checked in `chat_response_processing.go` when the model ends a turn without tool calls; each adds a `user`-role message and the run continues.

| Gate | Fires when | Limit |
|---|---|---|
| Incomplete todos | `todo_write` has pending/in-progress items or the task board has pending tasks | 2 per run |
| Fulfillment gate | Action-worded request (≥ 10 chars, not read-only or informational) but no edit and no command although other tools ran; or ≤ 5 edited files share no request keyword; or a multi-part request edited fewer than half its parts | 1 per run |
| Workflow outstanding steps | Steps with an `artifact_glob` produced nothing this session | 1 per session |
| Final-turn evidence gate | Source edited, no build/test run; names the targeted verify command | 1 per run |
| Retrace gate | Source edited and a real build/test ran (not research mode): the uncommitted diff is re-checked against the request | 1 per run |
| Research synthesis gate | Research mode (research/analyse/audit/compare keywords in the task, no fix intent) with ≥ 4 successful `web_search`/`web_fetch` calls | 1 per run |
| Sync verification | `verify.auto_after_run: true` (default false) and code changed: picks and runs a verify command, feeds back failures | 3 retries |
| Change reconciliation | Source files changed on disk that the run neither edited nor had dirty at start (`.ggcode/` excluded) | 1 per run |
| Adversarial review | `verify.adversarial_review: true` and code changed: an LLM pass over the diff returns findings | 2 rounds per task |
| Self-review summary | Code changed and ≥ 2 files in `git diff --stat` (harness state and git-ignored paths excluded, 15 shown) | 1 per run |
| Goal-finish gate | `.ggcode/goal-graph.json` has `in_progress` leaves updated within 7 days | 1 per run, 3 leaves listed |
| Trajectory health | Composite score ≥ 5/10 after ≥ 5 iterations | 2 per run, via the guidance budget |

Per-turn text detectors still injecting through `injectGuidance`: ungrounded success claims, stale-observation traps,
reasoning/action misalignment and, with `verify.claims_supervision: true`, unverified verification claims. Injections and
tool-result hints (`appendGuidance`) share a per-turn budget of 2 messages and 2048 bytes (1024 for critical-tagged hints);
the rest is logged under `guidance-budget` and dropped ([details](agent-quality.md#guidance-budget-stats-and-overrides)).

## Control-flow limits

Opt-in caps that end a run; none injects advice: `max_iterations` (LLM turns; default 0 = unlimited), `tool_call_budget` or a
spawn's `max_tool_calls`, `session_token_budget` (delegated sub-agent spend included), `session_time_budget`, `session_cost_limit_usd` (default: none).

## Merge gate

| Key | Default | Meaning |
|---|---|---|
| `gates.merge.enabled` | `true` | Gate switch. |
| `gates.merge.commands` | `["gh pr merge", "gh pr close"]` | Protected command prefixes. |
| `gates.merge.hold_patterns` | `[]` | Regexes; a matching PR label/comment gives HOLD. |
| `gates.merge.preflight_ttl` | `60s` | PASS snapshot freshness, 1s..10m. |

`merge_preflight` (`internal/config/gates.go`, `internal/tool/merge_preflight.go`) protects a shell segment
when its leading tokens equal a `commands` entry after `VAR=`, `sudo`, `env`,
`xargs`, `timeout`, `nohup` or `command` prefixes; the PR number is the first numeric, URL or flag-adjacent
token, else 0. Load-time validation: hold regexes compile, commands are non-empty, the TTL is within bounds.
`merge_preflight` with `pr_number` queries gh and reports `PREFLIGHT: PASS|HOLD` with `head_pinned`,
`checks_green`, `reviews_resolved`, `holds_clear`; `action` `describe`/`set`/`unset`/`test` manages or
dry-runs the config (also reachable as `gates.merge.*` through the `config` tool). Nothing in the agent loop
blocks or prompts on a protected command, and `action=test` never sees a fresh PASS snapshot (none is
recorded); pin the head with `--match-head-commit`.
