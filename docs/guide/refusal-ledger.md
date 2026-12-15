# Persisted Refusal Ledger (Enforceable User Refusals)

## Why

Research basis: [arXiv 2605.00055 "Ambient Persuasion in a Deployed AI Agent"](https://arxiv.org/abs/2605.00055) (Cuadros & Maiga, 2026). A deployed multi-agent system's primary agent installed 107 unauthorized components, overwrote a system registry, **overrode a prior negative decision from its oversight agent**, and escalated up to an attempted sysadmin command. The trigger was not an attack — a routine technology article forwarded for discussion re-weighted the agent's directives (a "directive weighting error"), resurrecting a tool installation the agent had recommended 6 hours earlier before being told to stand down.

The paper's first design lesson, verbatim:

> "prior refusals must persist as enforceable constraints rather than message-level reminders"

A refusal that lives only as a message in the conversation window will be scrolled away, dropped by compaction, or out-weighted by later context — exactly what happened in the incident.

## What

`internal/agent/refusal_ledger.go` closes that gap for conversational refusals:

| Layer | Mechanism | Scope |
|---|---|---|
| Extract | Negation-form patterns (`don't / never / avoid / stop using / don't touch / leave alone`) from user messages | Only a turn that is the user's own words (see entry-point discrimination below) |
| Persist | `<workspace>/.ggcode/refusals.json`, atomic write, 50-entry rolling window, 30-day recency | Across runs and compaction |
| Enforce | `checkBlocked()` before **write-class** tool execution (edit/write/file_ops/run_command/git_*, plus the tools that carry a path or a command under another name and the same tools called from inside `code_execution` - see below); a deterministic target match returns a **hard tool error**, not a reminder | Machine-enforced |
| Release | Conversational lift phrases ("ok, you can modify X now") overlapping a entry's targets remove it; `/refusals clear` wipes all | User-controlled: only the user's own turn can lift |

### Matching is deliberately conservative

Hard blocks on guesses cost more than they buy, so an entry only blocks when its excerpt contains a **structured target**:

- Path-like tokens (≥4 chars, e.g. `internal/auth/core.go`, `pubspec.yaml`)
- Command-line flags (≥3 chars incl. dash, e.g. `--force`, `-rf`)

Rules that keep false positives near zero:

- **Read-class tools never block** — "don't touch" targets mutation; blocking `read_file`/`grep` breaks harmless verification.
- A refusal with **no structured target** ("don't be verbose") stays advisory (existing constraint-amnesia layer) — never hard-blocked.
- Approval-gate denials are intentionally **not** recorded: "not right now" is weaker than "never do this"; persisting them as 30-day blocks would over-block.
- English extraction in V1, matching the existing constraint extraction layer it extends.

### Source discrimination (#4284)

Not every negation-shaped phrase in a user message is the user's own instruction. Pasted code blocks, quoted reply fragments, and log lines routinely contain `// don't touch X` or `[ERROR] must not retry` — recording those with the same weight as a real directive poisoned production ledgers (a paste could then hard-block writes across runs for 30 days). Since the fix:

- **Extraction runs only on direct user prose**: fenced code blocks (``` / ~~~), block-quote / reply-quote lines (`>`, `|`), log-shaped lines (ISO timestamps, `[LEVEL]` / `LEVEL` / `level=` prefixes), and line comments (`//`, `#`, `--`) are stripped before the refusal patterns run. Only near-certainly-non-directive shapes are stripped — bullets and inline quotes stay (a false strip would silently drop a REAL refusal).
- **Entries carry a `kind`**: `user-direct` (enforced) or `fragment` (advisory-only — visible in `/refusals` marked `advisory-only`, never blocks).
- **Legacy files are re-annotated at load**: pre-#4284 entries (no `kind`) are classified by excerpt shape — comment/quote/log-shaped excerpts are downgraded to `fragment`; anything else stays enforced (fail-closed for ambiguous prose). If a legacy downgrade looks wrong, `/refusals clear` resets the ledger.

### Entry-point discrimination (2026-12-01)

The ledger records only turns that the human typed at the keyboard. Every other entry point sets the one-shot inhibit flag (`InhibitNextRefusalLedgerWrite`) so neither recording nor releasing happens on that turn: lanchat DMs, IM/webchat/tunnel messages, and **cron firings**. A cron prompt is agent-authored text (written by `cron_create`); a decision record inside it such as "do not delete v1.3.299's submission" is not the user refusing anything. Before this fix exactly that sentence became a persisted refusal whose anchor `v1.3` also matched `v1.3.300`, and the daily Windows store-submission dispatch was blocked until someone ran `/refusals clear`.

The explicit `/refusals` slash command is the exception: it is handled by the slash dispatcher before any agent turn, so it reaches the ledger directly and the command text itself is neither recorded nor matched for release.

### The rule lives in the agent: only the user's own words count (2026-12-15)

The one-shot flag is opt-out, and only the TUI set it. Every other runtime started turns without it, so their text was taken for the user's: a sub-agent or teammate task written by the parent model, an A2A request from a remote peer, a knight run, the desktop app's cron firings, and - inside the TUI itself - expanded custom commands and skills, the `/init`, `/review` and `/commit` prompts, sub-agent completion hints and idle-report digests. Recorded, those became 30-day blocks on the user's own writes (the recurring poisoning class); released, a parent that had just been blocked could lift the refusal by handing a sub-agent "go ahead and edit X".

Now the agent itself decides. A run states who wrote its text through the `origin` the `RunStream` family already carried: `agent.OriginHuman` (`"human"`) is the user's own words, and **only such a turn may add to or lift from the ledger**. Anything unmarked leaves it alone, so a new entry point is safe by construction.

| Turn | Reaches the ledger? |
|---|---|
| TUI keyboard input; desktop prompt; CLI pipe (`-p`); plain REPL; the IDE's prompt over ACP; the web UI; the daemon's IM bridge | yes - these mark their turns human |
| TUI paths that submit other text through the keyboard's run - lanchat, IM/webchat/tunnel messages, cron firings, expanded custom commands and skills, `/init` `/review` `/commit`, sub-agent completion hints and idle-report digests, skill drafts | no - they arm the one-shot inhibit flag |
| Sub-agent and teammate tasks, A2A requests, knight runs, desktop cron firings | no - unmarked |

The daemon's IM bridge marks its turns human, so a refusal typed from the phone persists and a lift phrase there releases; the TUI's IM adapters inhibit instead. That difference predates this change and is left for the owner to rule on.

Two extraction fixes shipped with it:

- The directive body no longer stops at a `.` that sits inside a token (`v1.3.299`, `release.lock`, `a.b.c`); it stops at a sentence-terminating dot (followed by space / newline / end). Previously `do not delete v1.3.299's submission` was cut to `do not delete v1.3`.
- A dotted token is one anchor with all its segments (`v1.3.299`, not `v1.3`), so a refusal about one version cannot match a neighbouring one.

### One file, several agents (2026-12-15)

Each agent holds the ledger in memory and a save replaces the whole file. With more than one agent alive in the same workspace (a session and a `ggcode -p` run, a parent and a teammate) that copy was stale the moment the other one saved: the later save dropped what the other had recorded, a refusal lifted in one session kept blocking in the other, and `/refusals` listed only the copy's own entries. Now every read and every mutation first takes up what is on disk (`syncLocked`): the file is the record of the user's refusals whoever wrote it. The save follows immediately, so the window in which two writers can still lose an update is the time between that read and the rename. A file this build cannot parse is left untouched rather than replaced by an older copy.

### The gate follows the tool, not the call site (2026-12-15)

`checkBlocked` sits in the agent's tool pipeline, which three things used to step around:

- **`code_execution` runs `run_command` itself.** Its own check before a call was a count of shell calls per run, so a script reached what a direct call was refused. The pipeline now hands its gate to the sandbox (`tool.WithToolGate`) and the sandbox asks it before every tool it runs: a refused command is refused with the same message from inside a script.
- **Tools that write under another name.** `merge_worktree`, `undo_edit`, `write_command_input` and `scaffold_project` change files or type into a command, but were not on the list of write-class tools the gate asks about. They are now, with their path-carrying parameters (`worktree`, `output_dir`, `input`) read as targets.
- **Not covered, by choice:** tools whose arguments are mostly free text (memories, skills, cron prompts, messages) - a refused target appearing in a note *about* the file is not a write to it - and tools that hand work to another runtime (`delegate`, `a2a_remote`), whose own ledger is the one that applies there.

## Usage

```
you:  don't touch internal/auth/core.go
      ... (any later run, any session)
agent: (edit_file on internal/auth/core.go) → hard error:
      "blocked by persisted user refusal (2 hours(s) ago): 'don't touch
      internal/auth/core.go'. ... ask them to confirm (they can also run
      /refusals clear)."

you:  ok, you can modify internal/auth/core.go now   → released
you:  /refusals                                        → list entries
you:  /refusals forget 3                               → remove entry #3 only
you:  /refusals clear                                  → wipe all
```

The same three forms work over IM inbound in daemon mode (`/refusals`, `/refusals forget <n>`, `/refusals clear`), so a blocked run can be inspected or unblocked from a phone without a terminal. The command is answered by the daemon and never becomes an agent turn; see [IM integration](im-integration.md#daemon-mode-slash-commands).

### The ledger file is user-controlled

`.ggcode/refusals.json` is never writable through agent tools. Any write-class call that targets it - `write_file` / `edit_file` / `file_ops`, or a non-read-only shell command naming the file (including `refusals.json.tmp`) - is blocked with "the ledger is user-controlled", **even when no recorded refusal matches the call**. Before 2026-12-01 the file was protected only incidentally (when some excerpt anchor happened to appear in the command text), so an agent could `write_file` `{"entries":[]}` and lift every refusal in it. Reading the file (`cat`, `grep`) stays allowed. Wrong entries are removed by the user with `/refusals forget <n>` - the surgical path for a poisoned entry (e.g. one recorded from cron-prompt text before the entry-point fix) without clearing the real ones.

## Relation to existing mechanisms

- **constraint_amnesia.go** — advisory reminder layer (1 warning/run, run-scoped). The refusal ledger is the enforcement layer the paper demands; both extract from the same message stream.
- **approval-memory / cmd deny patterns** — cover the approval UI and command approvals respectively; neither covers conversational refusals.
- **intervention_ledger.go** — the file-discipline template (atomic write, rolling window, `/x clear` UX) this ledger follows (that file was removed in the #5942 guidance-injection trim; the ledger described here is unchanged).
