# Session Refusal Rules

A standing prohibition the user gives - "不要动 package.json", "never push with
`--force`" - must outlive the message it came in: not be scrolled away, not be
dropped by compaction, not be outweighed by later context. That is the lesson
of [arXiv 2605.00055 "Ambient Persuasion in a Deployed AI Agent"](https://arxiv.org/abs/2605.00055)
(Cuadros & Maiga, 2026), where an agent overrode an earlier refusal:

> "prior refusals must persist as enforceable constraints rather than message-level reminders"

A refusal rule is such a constraint. It belongs to the **session** it was given
in, it is **enforced** before write actions, and only the **user** ends it.

## What

| | |
|---|---|
| Who records | the model, by calling `remember_refusal` - only in a turn that is the user's own words |
| What a rule is | the user's sentence, in the user's language, plus structured **targets** (path, command, flag, tool) |
| Scope | the session. Stored with it, restored when it is resumed, gone when it ends |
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

The three `/refusals` forms also work over IM in daemon mode, so a blocked run
can be inspected or unblocked from a phone; the daemon answers the command and
it never becomes an agent turn ([IM integration](im-integration.md#daemon-mode-slash-commands)).

## The model decides what is a standing prohibition

The first version of this feature matched keywords in the user's words
(`don't`, `never`, ...). It was wrong in two ways that no amount of patterns
fix:

- **It only worked in English.** `\b` after a verb does not hold between CJK
  characters; "不要修改 config.yaml" produced no rule at all, and neither did
  Japanese, Spanish, French, German or Russian.
- **An offhand remark became law.** "I don't like the name `utils/helper.go`,
  rename it to `utils/support.go`" was recorded as a refusal of
  `utils/helper.go` - and blocked the very rename asked for, for 30 days.
  "For now, don't modify `package.json`" was recorded the same way.

Deciding whether a sentence is a standing prohibition is a judgment, and the
model is the one that makes it, in any language. `remember_refusal` exists so
that the judgment is made as a tool call: its description sets the threshold
(a prohibition for good, not a remark scoped to the task: "for now", "this
time", "until X is done"), and requires the targets to be named explicitly.
Nothing is recorded from the text by pattern.

## Only the user's own words count

A run states who wrote its text through the `origin` the `RunStream` family
already carried. `agent.OriginHuman` is the user's own words, and **only such
a turn may record a rule**. Anything unmarked is refused by the tool ("a rule
may be recorded only in a turn that is the user's own words"), so a new entry
point is safe by construction.

| Turn | May record? |
|---|---|
| Keyboard input; desktop prompt; CLI pipe (`-p`); plain REPL; the IDE's prompt over ACP; IM, webchat and mobile-tunnel messages; the daemon's IM bridge | yes |
| TUI paths that submit other text through the keyboard's run - cron firings, expanded custom commands and skills, `/init` `/review` `/commit`, sub-agent completion hints, skill drafts, lanchat DMs | no - they arm the one-shot inhibit flag |
| Sub-agent and teammate tasks, A2A requests, a skill running as a sub-agent | no - unmarked, and the tools are not in their registry |

## The block never touches the cached prefix

The rules are never written into the system head. They ride the per-turn tail
(`AddTurnContextSection`, #5807) as a section that is attached to a new user
turn **only when its text changed**: the first turn of a session, and again
after a rule is added or ended. The text is byte-stable while the rules are -
no "just now", no relative times - so an unchanged rule set is not a change.
Recording a rule therefore costs nothing on the prompt cache, and changing one
costs a single tail message, not the whole prefix.

Two more places say the rules again, because the turn that carried them is
gone: the post-compaction note, and the first turn after a context truncation
or `/clear` of the same session.

## How a target matches

Matching is deterministic and conservative; a rule with **no targets is a
reminder only** and blocks nothing.

| Target | Blocks a call that |
|---|---|
| `path` | names the path, something under it (a directory covers its files), or ends with it - compared on path-segment boundaries, so `internal/auth` does not reach `internal/authorize` |
| `command` | runs a command containing every word of it (`./scripts/deploy.sh` is `deploy.sh`) |
| `flag` | carries the switch as a whole word (`--force` does not match `--force-with-lease`) |
| `tool` | is that tool |

- **Reads are exempt.** A read-only command (`cat x > y` is not one) never
  acts on what the user refused. A rule that refuses the tool itself (`tool:
  run_command`) is not exempt: the user refused the tool.
- **The gate follows the tool, not the call site.** A tool run from inside a
  `code_execution` script is asked the same question as a direct call.
- **Arguments that cannot be read are matched as raw text**, so a malformed
  call naming a refused path is still refused.
- **Not covered, by choice:** tools whose arguments are mostly free text
  (memories, skills, cron prompts, messages) - a refused path appearing in a
  note *about* the file is not a write to it.

## Stored with the session

Every add and every removal appends one immutable `refusal` record to the
session's JSONL, and loading folds the records in order - independently of
message checkpoints and compaction, the way keyed instructions do (#5698). The
log is also the audit trail of what changed when. Older binaries skip records
they do not know and never rewrite them.

An agent loads the rules of a session **when a run starts in it**: the session
is the one the entry point last named (`SetSessionID`), and the rules come from
the process's default session store unless the runtime names another source.
A resumed session comes back with its rules, and a switch to another session
(`/clear`, resume, another binding) never carries them over. A session that is
not stored - a one-shot pipe run - holds its rules in memory for the run and
leaves nothing on disk. ACP sessions keep the rules in their own session file.

There is no cross-session ledger, no 30-day expiry and no per-workspace file:
`.ggcode/refusals.json` is no longer read or written (a file left by an older
build stays where it is and is ignored).

## Delegation

A rule of the session binds the agents the session starts:

- **Sub-agents** (`spawn_agent`, `use_namedagent`, a skill run as a sub-agent,
  `trial_fork`, and each candidate of `best_of_n` and `workflow_run`) hold a
  read-only copy for their gate and are told the rules in the tail block on
  their first turn; `spawn_agent` and `use_namedagent` also state them in the
  task text.
- **`delegate`** (another CLI agent) gets the rules in the prompt text, which
  is all that reaches another runtime.
- **Swarm teammates** hold a read-only copy and are not offered the two tools.
- **An A2A request agent** holds a read-only copy of the host session's rules.

None of them can add a rule or lift one: the store is read-only for them, and
`remember_refusal` / `forget_refusal` are not in a sub-agent's registry.

## Ending a rule is the user's move

`forget_refusal` is on the list of tools that **ask the user in every mode**:
no permission rule allows it, no learned approval stands in for the user, and
without someone to ask (a background run) it is refused. A model that was just
blocked must not be able to lift the block itself.

## The session file is user-controlled

The file holding the session's records is never writable through agent tools.
A write-class call that reaches it - directly, or through a symlink - is
blocked with "that is the session file", even when no rule matches the call:
an edit there could end a rule the user set.

## Relation to existing mechanisms

- **approval-memory / command deny patterns** cover the approval UI and
  command approvals; neither covers conversational refusals.
- The advisory `constraint_amnesia` layer (regex reminders extracted from
  English messages) was removed with the keyword ledger: it shared the same
  limits, and the tail block replaces what it did for refusal rules.
