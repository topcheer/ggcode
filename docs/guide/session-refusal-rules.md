# Session Refusal Rules

A standing prohibition the user gives - "不要动 package.json", "never push with `--force`" - must outlive the message it came in: not be scrolled away, not be dropped by compaction, not be outweighed by later context. A refusal rule is such a constraint. It belongs to the **session** it was given in, it is **enforced** before write actions, and only the **user** ends it.

## What

| | |
|---|---|
| Who records | the model, by calling `remember_refusal` - only in a turn that is the user's own words |
| What a rule is | the user's sentence, in the user's language, plus structured **targets** (path, command, flag, tool) |
| Scope | the session: stored with it, restored when it is resumed, gone when it ends |
| How the model is told | a block on the tail of a new user turn - on the first turn, and again only when the rules change; restated after compaction |
| How it holds | before every write-class tool call, the call is matched against the targets; a hit is a hard tool error |
| Who ends it | the user only: `/refusals forget <n>`, `/refusals clear`, or approving a `forget_refusal` call |

```
you:   以后都不要修改 package.json
agent: remember_refusal {rule: "以后都不要修改 package.json",
                         targets: [{kind: path, value: package.json}]}
       → Recorded as rule 1 ...
       (later, any turn of this session)
agent: (edit_file on package.json) → hard error:
       "blocked by a refusal rule the user set in this session (rule 1): "以后都不要修改
       package.json". The user refused this and it holds until they lift it. ..."
you:   /refusals                 → lists the rules with their numbers
you:   /refusals forget 1        → ends rule 1
you:   package.json 现在可以改了
agent: forget_refusal {id: 1, reason: "the user said package.json may be edited now"}
       → the user is asked to confirm; approved → "Rule 1 is ended."
```

The `/refusals` forms also work over IM in daemon mode; the daemon answers the command and it never becomes an agent turn ([IM integration](im-integration.md#slash-commands-over-im)).

## The model decides what is a standing prohibition

Deciding whether a sentence is a standing prohibition is a judgment the model makes in any language (keyword matching does not survive CJK text and turns offhand remarks into law). `remember_refusal` makes it a tool call: its description sets the threshold (a prohibition for good, not one scoped to the task - "for now", "this time", "until X is done") and requires explicit targets. Nothing is recorded from text by pattern.

## Only the user's own words count

A run carries its text's `origin`; only `agent.OriginHuman` turns may record a rule, anything else is refused ("a rule may be recorded only in a turn that is the user's own words").

| Turn | May record? |
|---|---|
| Keyboard input; desktop prompt; CLI pipe (`-p`); plain REPL; the IDE's prompt over ACP; IM, webchat and mobile-tunnel messages; the daemon's IM bridge | yes |
| TUI paths that submit other text through the keyboard's run - cron firings, expanded custom commands and skills, `/init` `/review` `/commit`, sub-agent completion hints, skill drafts, lanchat DMs | no - they arm the one-shot inhibit flag |
| Sub-agent and teammate tasks, A2A requests, a skill running as a sub-agent | no - unmarked, and the tools are not in their registry |

## The block never touches the cached prefix

The rules ride the per-turn tail (`AddTurnContextSection`), never the system head, as a section attached to a new user turn **only when its text changed** (first turn; after a rule is added or ended). The text is byte-stable while the rules are - no relative times - so recording costs nothing on the prompt cache and a change costs one tail message. The rules are also restated in the post-compaction note and on the first turn after a context truncation or `/clear` of the same session.

## How a target matches

Matching is deterministic; a rule with **no targets is a reminder only**.

| Target | Blocks a call that |
|---|---|
| `path` | names the path, something under it (a directory covers its files), or ends with it - on path-segment boundaries, so `internal/auth` does not reach `internal/authorize` |
| `command` | runs a command containing every word of it (`./scripts/deploy.sh` is `deploy.sh`) |
| `flag` | carries the switch as a whole word (`--force` does not match `--force-with-lease`) |
| `tool` | is that tool |

- **Reads are exempt**: a read-only command (`cat x > y` is not one) never acts on what the user refused; a rule refusing the tool itself (`tool: run_command`) is not exempt.
- **The gate follows the tool, not the call site**: a tool run inside a `code_execution` script is asked the same question as a direct call.
- **Unreadable arguments are matched as raw text**, so a malformed call naming a refused path is still refused.
- **Not covered**: tools whose arguments are mostly free text (memories, skills, cron prompts, messages) - a refused path in a note *about* the file is not a write to it.

## Stored with the session

Every add and removal appends one immutable `refusal` record to the session's JSONL; loading folds the records in order, independently of checkpoints and compaction, so the log is also the audit trail. Older binaries skip unknown records and never rewrite them.

An agent loads the rules **when a run starts in a session** - the one the entry point last named (`SetSessionID`), from the default session store unless the runtime names another source. A resumed session comes back with its rules; switching sessions (`/clear`, resume, another binding) never carries them over. An unstored session (a one-shot pipe run) holds its rules in memory for the run; ACP sessions keep them in their own session file. There is no cross-session ledger and no per-workspace file (`.ggcode/refusals.json` is neither read nor written).

## Delegation

A rule binds the agents the session starts, all with a read-only copy: sub-agents (`spawn_agent`, `use_namedagent`, a skill run as a sub-agent, `trial_fork`, every `best_of_n` / `workflow_run` candidate - told the rules in their first-turn tail, and by `spawn_agent` / `use_namedagent` in the task text), `delegate` (the rules travel in the prompt text), swarm teammates and the agent serving an A2A request. None can add or lift a rule: `remember_refusal` / `forget_refusal` are not in their registries.

## Ending a rule is the user's move

`forget_refusal` **asks the user in every mode**: no permission rule allows it, no learned approval stands in for the user, and without someone to ask (a background run) it is refused. A model that was just blocked cannot lift the block itself.

## The session file is user-controlled

A write-class call that reaches the file holding the session's records - directly or through a symlink - is blocked with "that is the session file" even when no rule matches: an edit there could end a rule the user set.

## Relation to other mechanisms

Approval memory and command deny patterns cover the approval UI and command approvals, not conversational refusals.
