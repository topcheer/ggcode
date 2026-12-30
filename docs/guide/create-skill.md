# Skill Creation (`create_skill`)

The `create_skill` tool lets the agent save a repeatable workflow as a skill file that persists across sessions (`internal/tool/create_skill.go`).

## How it works

1. The agent identifies a repeatable workflow worth saving.
2. It calls `create_skill` with a name, a description and the full instructions.
3. The skill is written as `SKILL.md` with YAML frontmatter into `.ggcode/skills/<name>/` (project) or `~/.ggcode/skills/<name>/` (global).
4. The command manager reloads automatically - the skill is available at once.
5. Later sessions invoke it with `skill: "<name>"`.

## Parameters

| Parameter | Required | Description |
|-----------|----------|-------------|
| `name` | Yes | Skill name (lowercase, hyphens and digits only, e.g. `deploy-to-vercel`); must be unique |
| `description` | Yes | Short description of what the skill does |
| `content` | Yes | Full skill body - the instructions executed when invoked |
| `when_to_use` | No | When this skill should be used (shown in the skill list and search) |
| `allowed_tools` | No | Tools this skill may use in fork mode (empty = all) |
| `requires_tools` | No | External CLIs that must be on `PATH` (e.g. `["docker", "kubectl"]`); validated at load time |
| `dependencies` | No | Prerequisite skill names, optionally with a version constraint (`base-skill@>=1.0.0`) |
| `scope` | No | `project` (default) or `global` |
| `context` | No | `inline` (default) or `fork` execution mode |

## Skill file format

```markdown
---
name: deploy-to-vercel
description: Deploy the project to Vercel
when_to_use: When the user wants to deploy to Vercel
requires-tools:
  - vercel
dependencies:
  - build-app
---

## Steps
1. Run the build...
2. Deploy with the vercel CLI...
```

The frontmatter keys are the loader's (`internal/commands/loader.go`): `name`, `description`, `when_to_use`, `allowed-tools`, `requires-tools`, `dependencies`, `version`, `user-invocable`, `disable-model-invocation`, `context`, `precondition`, `postcondition`, `state-contract`, `failure-modes`. See [Skills](skills.md) for the full format, locations and precedence.

## Dependencies

- `requires-tools` - external CLIs that must be installed and on `PATH`; when the skill is invoked each one is checked with `exec.LookPath`, and a missing tool blocks execution with an error naming it.
- `dependencies` - prerequisite skills loaded before the current one. A constraint (`>=`, `>`, `<=`, `<`, `==` / `=`, `!=`, `^`, `~`, or a bare exact version) that the dependency's declared `version` fails produces an advisory `Version mismatch` line; execution proceeds.

## Scope

- **Project** (`.ggcode/skills/`): shared with the team through version control.
- **Global** (`~/.ggcode/skills/`): available across all projects on the machine.

## Related

- [Skills](skills.md) - loading, searching, exporting and importing skills
