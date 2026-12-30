# Gates

A gate is a deterministic check in the agent loop that denies a tool call,
asks the user, or adds a message to the model's context. Everything on this
page is enforced in code; none of it is a prompt-level suggestion. Mid-run
"coaching" nudges were removed from the loop - what remains blocks, asks, or
reports a fact the model cannot see otherwise.

Permission modes are described in [modes.md](modes.md); the config keys are
listed in [configuration.md](configuration.md).

## Permission layer

`internal/permission`. Evaluated once per tool call by
`executeToolWithPermissionGate` (`internal/agent/agent_tool.go`) before the
tool runs.

| Setting | Default | Effect |
|---|---|---|
| `default_mode` | `supervised` | Mode for new sessions: `supervised` or `bypass` (`auto`/`autopilot` are accepted aliases). `plan` is entered at runtime with `enter_plan_mode`. |
| `tool_permissions` | none | `tool_name: allow\|deny\|ask` per tool. |
| `permission_rules.json` (config dir) | none | Persisted `tool_overrides` plus `command_allow_patterns` / `command_denied_patterns` (regex, shell-segment aware). Written when an approval dialog answer is "always allow/deny"; a corrupt file fails closed (the session drops to `supervised` instead of ignoring deny rules). |
| `allowed_dirs` | `["."]` (workspace) | Directory allow-list for file tools. It is enforced in `plan` mode only (non-read-only tools are refused outside it with "path not allowed by sandbox policy"); in `supervised`/`bypass` the check passes every path and only `protected_paths` and the sensitive-path floor apply. |
| `protected_paths` | `.env`, `.env.*`, `.git/` | File tools refuse to write these paths ("path is protected by file guard"). |
| `sandbox.enabled`, `sandbox.allow_network`, `sandbox.extra_write_paths` | off | Tool sandbox policy (`internal/tool/shell_sandbox.go`). |
| `gates.merge.*` | see [Merge gate](#merge-gate) | Predicate for the `merge_preflight` tool. |

Decision order in `ConfigPolicy.Check`:

1. A `deny` tool rule (from `tool_permissions` or `permission_rules.json`)
   denies in every mode; an `ask` rule asks in every mode.
2. Always-allowed tools (`lanchat`, `runtime`, `compact_context`,
   `recall_compacted`, `set_goal`, `remember_refusal`, `complete_goal`,
   `wait_for_external`, `ask_user`, the memory tools) pass, except
   `switch_mode` to `bypass`, which always asks.
3. Command `deny` patterns deny in every mode; command `ask` patterns ask in
   every mode.
4. Mode floors:
   - `bypass`: asks only for `critical`-tier commands (`rm -rf /`, disk
     wipes, ...), commands that exfiltrate a credential payload, redirects
     into sensitive paths (`~/.ssh` keys and config, `~/.aws`, `~/.gnupg`,
     shell rc files, any dotfile directly in `$HOME`, `.env*`,
     `*credential*`, `/etc`, cron, launchd/systemd and Windows scheduler
     locations) and file-tool writes to those paths. Everything else is allowed.
   - `supervised`: the same floors as `bypass` for critical commands,
     credential exfiltration and sensitive paths, then the per-tool rule
     applies; unruled tools are allowed.
   - `plan`: denies the file-writing tools (`write_file`, `edit_file`,
     `multi_edit_file`, `multi_file_edit`, `multi_file_write`,
     `notebook_edit`, `file_ops`, `batch_replace`), denies non-read-only
     `mcp__*` tools, asks for critical commands, network exfiltration and
     out-of-sandbox redirects. Shell commands run, so planning stays grounded
     in real diagnostics.
5. Otherwise allow.

The `ask` outcome then goes through:

- **Mandatory approval**: `forget_refusal` always prompts, in every mode.
- **Approval memory**: after 3 consecutive approvals of the same request the
  4th is auto-approved. Keys are the exact resolved path for file tools and
  `prog arg` for commands; commands containing `; | & $ \`` or `<(` are
  never memorised, and neither is anything `BlocksAutoApprove` covers
  (`medium`+ dangerous commands, network exfiltration, sensitive-path
  redirects and writes). A denial or a mode switch clears the memory
  (200 keys max).
- **Ask throttle**: the same request denied twice within 60 s is denied
  without prompting ("denied twice within the last minute").
- **No approval handler** (pipe/headless runs): an `ask` is a denial.

A denied call returns "Permission denied for tool ..." and is audited as
`policy_denied`; user decisions as `approved` / `user_denied` /
`ask_timeout`.

## Per-call gates

In execution order inside `executeTool` (`internal/agent/agent_tool.go`,
`chat_tool_loop.go`):

| Gate | Scope | Behaviour |
|---|---|---|
| Argument repair | all tools | Malformed JSON is repaired; unrecoverable JSON, missing required params and schema violations return an error result without executing. |
| [Ask quality gate](agent-quality.md#ask-quality-gate) | `ask_user` | Blocks self-answerable or repeated questions. |
| Redacted-marker write block | file tools | Writing a `[REDACTED]` marker into a file is refused (the real value is not in context). |
| Session refusal rules | all tools | User prohibitions ("never push --force") block matching calls; see [session-refusal-rules.md](session-refusal-rules.md). |
| Branch-delete guard | `run_command`, `start_command` | `git branch -D` / `--delete --force` is blocked pre-execution while the branch has commits no remote has (up to 12 branches probed, 5 SHAs listed). `GGCODE_ALLOW_UNPUSHED_DELETE=1` prefixed to the command confirms the deletion. |
| Hooks `PreToolUse` | all tools | A hook can deny the call; see [hooks.md](hooks.md). |
| Workflow-spec preconditions | command tools | A command matching a step's `on_commands` is blocked (or warned) while its `requires` steps are incomplete; see [invariants.md](invariants.md#workflow-spec). |
| Behavior invariants | write, delete, mkdir, move, exec targets | `.ggcode/invariants.json` rules block or warn; see [invariants.md](invariants.md). |
| Self-modification warning | file tools | Editing ggcode's own config, memory, prompt, hooks, permission, MCP or skill files adds a `[Self-Modification Warning]` (once per path, at most 3 per run). |
| Destructive git warning | `run_command`, `start_command`, `git_reset`, `git_stash`, `git_revert`, `git_checkout`, `file_ops` | `reset --hard`, `push --force`, `checkout/restore .`, `stash drop`, `rebase`, `filter-branch`, recursive deletes, ... append a warning once per pattern and command. |
| Prompt-injection guard | web, file-read, search, shell-output and browser tools, `mcp__*` | Output matching an injection pattern is wrapped as `[UNTRUSTED SOURCE: <tool>] --- BEGIN UNTRUSTED CONTENT --- ... --- END UNTRUSTED CONTENT ---`. |
| Guard-zone watchers | every tool result | Tainted-data influence, forged PAUSE/stop pseudo-directives in arguments and exfiltration chains add a user-role message (`internal/agent/taint_influence_check.go`, `exfil_chain_check.go`). |
| Post-write integrity checks | file tools | One warning per write from the registered checks; see [write-time-checks.md](write-time-checks.md). |
| Secret redaction | every tool result | Potential secrets in tool output are masked before reaching the model. |
| Push-review staleness notice | `git push` | After a push that advances a branch with an open PR holding an older approval, notes that the approval is now stale (once per branch). |
| Shared-tree notes | `git_checkout`, build/test commands | Building on a non-main branch in the shared main tree, or switching that tree to another branch, adds a note (once per branch). |

## Stop-before gates

Checked in `chat_response_processing.go` when the model ends a turn without
tool calls. Each returns a `user`-role message and the run continues.

| Gate | Fires when | Limit |
|---|---|---|
| Incomplete todos | `todo_write` has pending/in-progress items or the task board has pending tasks | twice per run |
| Fulfillment gate | The request names actions (prompt ≥ 10 chars, action verbs, not read-only or informational) but, although other tools ran, no file was edited and no command ran; or ≤ 5 edited files share no keyword with the request; or a multi-part request edited fewer files than half its parts | once per run |
| Workflow outstanding steps | Declared steps with an `artifact_glob` produced nothing this session | once per session |
| Final-turn evidence gate | Source files were edited but no build/test ran; names the targeted verify command | once per run |
| Retrace gate | Source was edited and a real build/test ran (not in research mode): the uncommitted diff is re-checked against the request | once per run |
| Research synthesis gate | Research mode - the task text contains research/analyse/audit/compare-style keywords and no fix intent - with ≥ 4 successful `web_search`/`web_fetch` calls | once per run |
| Sync verification | `verify.auto_after_run: true` (default false) and code changed: picks a verify command, runs it, feeds back failures | 3 retries |
| Change reconciliation | Source files changed on disk that this run neither edited nor had dirty at start (`.ggcode/` excluded) | once per run |
| Adversarial review | `verify.adversarial_review: true` and code changed: an LLM pass over the diff returns findings | 2 rounds per task |
| Self-review summary | Code changed and ≥ 2 files in `git diff --stat` (harness state and git-ignored paths excluded, 15 shown) | once per run |
| Goal-finish gate | `.ggcode/goal-graph.json` has `in_progress` leaves updated within 7 days | once per run, 3 leaves listed |
| Trajectory health | Composite score ≥ 5/10 after ≥ 5 iterations (error load, read/edit balance, tool failure rate, assumption density) | twice per run, through the guidance budget |

Per-turn text detectors that still inject through `injectGuidance`: ungrounded
success claims, stale-observation traps, reasoning/action misalignment and
(only with `verify.claims_supervision: true`) unverified verification claims.
Tool-result hints (`appendGuidance`) and these injections share a per-turn
budget: at most 2 injected messages and 2048 bytes (hints with a critical
leading tag bypass the count with a 1024-byte allowance); anything beyond is
logged under `guidance-budget` and dropped. Details in
[agent-quality.md](agent-quality.md#guidance-budget-stats-and-overrides).

## Control-flow limits

Opt-in caps that end a run; they never inject advice.

| Key | Default | Effect |
|---|---|---|
| `max_iterations` | 0 (unlimited) | LLM turns per run. |
| `tool_call_budget` (or a spawn's `max_tool_calls`) | none | Tool invocations per run. |
| `session_token_budget` | none | Tokens per session, delegated sub-agent spend included. |
| `session_time_budget` | none | Wall-clock per session. |
| `session_cost_limit_usd` | none | Estimated cost per session. |

## Merge gate

`gates.merge` configures the predicate behind the `merge_preflight` tool
(`internal/config/gates.go`, `internal/tool/merge_preflight.go`):

```yaml
gates:
  merge:
    enabled: true                          # default true
    commands: ["gh pr merge", "gh pr close"]  # protected prefixes, default as shown
    hold_patterns: []                      # regexes; a matching PR label/comment yields HOLD
    preflight_ttl: 60s                     # PASS snapshot freshness, 1s..10m
```

- A command is protected when a shell segment's leading tokens equal a
  `commands` entry (after `VAR=`, `sudo`, `env`, `xargs`, `timeout`, `nohup`,
  `command` prefixes); the PR number is taken from the first numeric, URL or
  flag-adjacent token, else 0.
- Config is validated on load: hold regexes must compile, commands must be
  non-empty, the TTL must be within bounds.
- `merge_preflight` actions: `pr_number` (query gh, report
  `PREFLIGHT: PASS|HOLD` with `head_pinned`, `checks_green`,
  `reviews_resolved`, `holds_clear`), `describe`, `set`, `unset`, `test`
  (dry-run of the predicate and the PASS snapshot store). The same keys are
  reachable through the `config` tool as `gates.merge.*`.
- The agent loop no longer prompts on a protected command: the advisory
  requirement was removed and `RecordPreflightResult` has no caller, so the
  snapshot store read by `action=test` is always empty. Use
  `merge_preflight` with `pr_number` and pin the head with
  `--match-head-commit`.
