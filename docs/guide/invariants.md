# Behavior invariants

Declarative rules in `.ggcode/invariants.json` that a tool call must satisfy
before it runs. Unlike prompt instructions, a `block` invariant rejects the
call deterministically. `internal/agent/invariants.go`, enforced in
`executeTool` for every agent instance (main session, sub-agents, teammates)
from its working directory. Other per-call gates are listed in
[gates.md](gates.md).

## Files

| Scope | Path | Precedence |
|---|---|---|
| user | `~/.ggcode/invariants.json` | lower |
| project | `<workspace>/.ggcode/invariants.json` | higher (same `id` overrides the user rule) |

Both files are read once per session on the first tool call. A missing file
contributes no rules; a file that fails to parse is skipped (logged under
`agent` as `[invariants] ... failed to parse`) without affecting the other
scope. With no rules the engine does nothing.

## Rule fields

```json
{
  "invariants": [
    {
      "id": "no-delete-env",
      "on_tools": ["file_ops"],
      "op": "delete",
      "path_glob": "**/.env*",
      "mode": "block",
      "message": "never delete env files"
    },
    {
      "id": "only-own-products",
      "on_tools": ["file_ops"],
      "op": "delete",
      "created_by_run": true,
      "mode": "block",
      "message": "only delete files this run created"
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `id` | Required; shown in the rejection and stored as `invariant_id` in the audit ledger. Rules without an `id` are ignored. |
| `on_tools` | Tool names, with a leading or trailing `*` wildcard (`file_*`, `*_file`); empty = every tool. |
| `op` | `delete`, `write`, `mkdir`, `move` or `exec` (case-insensitive); empty = any. |
| `path_glob` | Glob on the target path: `*` within a segment, `?` one character, `**` across directories; a bare name such as `.env` matches in any directory. Empty = any target. |
| `created_by_run` | Requirement: `true` = the target must have been produced (written, created or moved to) by a successful call earlier in this session; `false` = it must not have been. The product set is not reset between runs. |
| `mode` | `block` rejects the call; anything else is `warn`. |
| `message` | Text added to the rejection or warning. |

All predicates must match (conjunction); `created_by_run` is a requirement
whose failure is the violation.

### Targets and ops

- `write`: `write_file`, `edit_file`, `multi_edit_file` (`file_path`),
  `notebook_edit` (`notebook_path`), every file of `multi_file_write` and
  `batch_replace`.
- `exec`: `run_command`, `start_command`, `write_command_input`,
  `desktop_control` (no path).
- `file_ops`: one target per operation - `delete` → `source`, `mkdir` →
  `source`, `move` → `destination`.
- Read-only tools never match.

### Outcome

- block: the call is not executed; the tool result is
  `[invariant:<id> BLOCKED] <message> (target: "..." op: ...). The call was
  rejected by a declared behavior invariant; ...` and an audit entry with
  status `invalid` and `invariant_id` is written when the ledger is enabled.
- warn: the call runs and the result gets
  `[invariant:<id>] <message> (target: "...") - warn-mode invariant matched; proceed carefully.`
  appended.

## Workflow spec

`.ggcode/workflow-spec.json` (same two scopes, same merge and parse rules)
adds ordered steps with command preconditions. `internal/agent/workflow_spec.go`.

```json
{
  "steps": [
    {"id": "write-tests", "artifact_glob": "internal/**/*_test.go"},
    {"id": "run-tests",  "requires": ["write-tests"], "mode": "warn", "on_commands": ["go test*"]},
    {"id": "release",    "requires": ["run-tests"],   "mode": "block", "on_commands": ["git push*", "git tag*"]}
  ]
}
```

| Field | Meaning |
|---|---|
| `id` | Step identifier; a same-named project step replaces the user one. |
| `artifact_glob` | A file matching this glob counts as the step's completion. |
| `on_commands` | Command globs checked against `run_command` / `start_command` segments: `git push*` prefix, `*test*` contains, otherwise exact; `*` matches everything except `echo`/`printf` report lines. Empty = the step guards no command. |
| `requires` | Steps that must be complete before a guarded command may run. |
| `mode` | `block` (default) rejects the command; `warn` lets it run with a note. |
| `message` | Appended to the rejection as ` Note: ...`. |

A step is complete when a file matching its `artifact_glob` was produced by
one of the session's write-type calls, or such a file was modified on disk
since the engine started (the first tool call of the session; checked before
guarded commands and after every command tool). Steps without an
`artifact_glob` never complete. Completion state is per session, although
the messages say "this run".

- Precondition failure: `[workflow:<step> BLOCK] "<command>" is guarded by
  step "<step>" which requires step "<req>" first, and no artifact matching
  "<glob>" was produced this run. ...` (or "... the guarded command for that
  prerequisite was not executed this run" when the prerequisite has no glob),
  followed by the recorded attempts of that prerequisite, if any. Block
  rejections are audited with `invariant_id` `workflow:<step>`.
- Before the agent may end a turn, steps with a `glob` but no artifact are
  listed, once per session: `[workflow-spec] Declared steps with no produced
  artifacts yet this run: ...`.

Invariants are a deterministic guard rail; they do not replace the
permission layer ([gates.md](gates.md)) or
[session refusal rules](session-refusal-rules.md).
