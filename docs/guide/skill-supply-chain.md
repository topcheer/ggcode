# Skill supply-chain lock

Cloning a repository that ships `.ggcode/skills/`, `.agents/skills/` or
`.ggcode/commands/` content is a prompt-injection surface: those files become
commands and skill instructions. `ggcode skill lock` pins their hashes so the
loader can refuse a changed file. `internal/commands/skilllock.go`,
`cmd/ggcode/skill_cmd.go`.

## Pin

```sh
ggcode skill lock [--project DIR]   # DIR defaults to the current directory
```

Hashes every skill (`SKILL.md`) and command markdown file the loader would
read from the project scope - `<DIR>/.agents/skills`,
`<DIR>/.ggcode/skills`, `<DIR>/.ggcode/commands` - and writes
`<DIR>/.ggcode/skills-lock.json` (mode 0600):

```json
{
  "version": 1,
  "skills": [
    {"name": "deploy", "path": "/abs/DIR/.ggcode/skills/deploy/SKILL.md",
     "source": "project", "sha256": "…", "locked_at": "2026-10-13T10:00:00Z"}
  ]
}
```

It prints `pinned N skill files -> <path>` followed by `hash8 path` per entry.
User-scope files (`~/.ggcode`, `~/.agents`) are never pinned. Entries store
absolute paths, so a lock file verifies only in the checkout path it was
created in; elsewhere every entry is untracked.

## Load gate

Applied by `internal/commands/loader.go` on every load:

| Situation | Result |
|---|---|
| Locked file, hash matches | loads |
| Locked file, hash differs (or unreadable) | refused; debug log `skill-lock`: `REFUSED <name>: integrity mismatch (expected <8 hex>, actual <8 hex>)`. Re-run `ggcode skill lock` after an intentional change. |
| Untracked project-scope file, `GGCODE_SKILL_LOCK_STRICT=1` | refused; log `REFUSED untracked project skill <name> (strict mode: pin it via 'ggcode skill lock')` |
| Untracked project-scope file, strict off | loads |
| No `skills-lock.json` | everything loads; one log line `no skills-lock.json in project: skill integrity unverified (run 'ggcode skill lock' to pin)` |
| Lock file unreadable or malformed | integrity checks disabled for the session (logged), everything loads |

Refusals are visible only through the `skill-lock` debug category
(`GGCODE_DEBUG=skill-lock`); the skill simply does not appear in the
session. Re-checking is per load, so a new session is needed after re-pinning.

## Related

- `skills-lock.json`, `.ggcode/skills/` and `.ggcode/commands/` are on the
  self-modification guard's list ([gates.md](gates.md#per-call-gates)): an
  agent editing them gets a warning, not a block.
- Release archives are verified by sha256 on install
  (`install.verifyArchive`), which covers the binary, not repository content.
