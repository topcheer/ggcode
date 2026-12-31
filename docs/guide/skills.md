# Skills

## What Skills Are

Skills are reusable, composable workflows that ggcode can invoke. Each skill is a markdown file containing step-by-step instructions that guide the agent through a specific task pattern.

## Availability

Skills are available through the `skill` tool. When a listed skill clearly matches the user's task, the agent invokes it before continuing. Skills can also be loaded explicitly via the `skill` tool or the `/skills` slash command.

## Viewing Skills

Run `/skills` in the TUI to list all available skills:

```
/skills
```

Selecting a skill inserts its invocation prompt into the composer. `/skills list` prints every skill with its enabled state, and `/skills enable <name>` / `/skills disable <name>` switch a skill: the choice is written to `~/.ggcode/disabled_skills.json`, which the loader applies on every start, so it survives restarts and the system prompt's skills section follows it immediately. Bundled skills cannot be disabled.

## Loading a Skill

ggcode auto-loads a skill when the context matches its conditions. You can also explicitly load a skill via the `skill` tool:

```
skill(skill="debug", args="investigate the failing test in auth_test.go")
```

## Built-in Skills

| Skill | Description |
|-------|-------------|
| `browser-automation` | Drive a browser via built-in CDP browser tool |
| `debug` | Systematic debugging workflow |
| `documentation-update` | Keep docs in sync with code changes |
| `verify` | Run tests and validate changes |
| `simplify` | Refactor and reduce complexity |

## Skill Files

Skills are markdown files with workflow instructions:

```markdown
---
name: debug
trigger: "error message | test failure | stack trace"
---

## Debug Workflow

1. Read the error message carefully
2. Identify the failing file and line
3. Read the surrounding code
4. Form a hypothesis
5. Test the fix
6. Verify with the original failing case
```

## Skill Locations

| Location | Scope |
|----------|-------|
| `.agents/skills/` | Project-specific skills (agentskills.io open standard; same format, works with Claude Code / Codex CLI / VS Code) |
| `.ggcode/skills/` | Project-specific skills |
| `.agent-plugins/*/skills/` | Skills shipped by Agent Plugins packages (agent-plugins.org open standard; requires a valid `plugin.json` manifest in the plugin dir) |
| `~/.ggcode/skills/` | Global skills (all projects) |
| `~/.agents/skills/` | Global skills (open standard) |

Project-specific skills override global skills with the same name; within
the project, `.ggcode/skills/` overrides `.agents/skills/`, and every
native directory overrides a plugin-shipped skill of the same name
(plugin skill targets are loaded first and are the lowest precedence).

## MCP Prompt Skills

MCP has no `skills` primitive, but every prompt a connected server exposes
through `prompts/list` is registered as a skill named `<server>:<prompt>`
(e.g. `appstore-connect:submit-for-review`, `github:issue_to_fix_workflow`).
They appear in `/skills` under the "MCP prompt-backed skills" summary, are
listed by `skill: "?keyword"`, and load through the normal skill path:

```
skill(skill="appstore-connect:find-latest-build")
skill(skill="github:issue_to_fix_workflow", args="123")      # bare text → the prompt's "input" argument
skill(skill="server:prompt", args='{"issue": 123}')          # JSON → named arguments
```

Loading calls `prompts/get` on the server and injects the returned messages
as the skill body. The list follows the live server snapshot (a server that
starts exposing prompts after launch is picked up without a restart), and
`/skills` can disable an MCP prompt skill by name like any other skill.
`list_mcp_capabilities` shows which connected servers expose prompts; a
server with `prompts: (none)` contributes no skills.

## Fuzzy Name Matching

When a skill name is slightly off -- different casing, hyphens vs underscores,
or a partial name -- the `skill` tool suggests the closest matches instead of
failing with a bare "not found" error. For example:

```
skill(skill="browser_automation")  → "Did you mean: browser-automation?"
skill(skill="verify")               → "Did you mean: verify, verify-lint, verify-changes?"
```

This saves the agent an iteration by pointing directly to the correct name.

## Search Ranking Decay

Skill search results are ranked by lexical relevance, then demoted by
staleness: a skill whose last recorded use (`.ggcode/skill-usage.json`) is
more than 30 days old loses ranking points, and one unused for 90+ days
loses more. Skills with no usage history are never penalized, so newly
installed skills remain discoverable; and a strong name/description match
always stays retrievable -- staleness demotes, it never erases. This keeps
long-lived workspaces from surfacing months-abandoned skills ahead of the
ones the agent actually uses.

## Skill Versioning

Skills can declare a semantic version in frontmatter. This enables version-aware
dependency management and helps track which version of a workflow is active.

```markdown
---
name: deploy-to-vercel
version: "1.2.0"
description: Deploy the project to Vercel
---
```

The version is displayed when the skill is loaded (`Skill "deploy-to-vercel" (v1.2.0) loaded.`)
and in search results.

### Version-Constrained Dependencies

Dependencies can specify version constraints using the `@` syntax:

```yaml
dependencies:
  - check-env@>=1.0.0      # minimum version 1.0.0
  - build-app@2.0.0         # exact version 2.0.0
  - deploy-helper@<3.0.0    # any version before 3.0.0
```

Supported operators: `>=`, `>`, `<=`, `<`, `==` (or `=`), and bare version (exact match).

When a loaded dependency's version does not satisfy the constraint, the agent
receives a warning like:

```
Version mismatch: check-env (requires >=1.0.0, found 0.9.0).
```

Version mismatches are advisory -- they do not block execution. This lets the
agent proceed while alerting it to potential incompatibilities.

## Skill Chaining

Skills can chain -- one skill can invoke another within its workflow:

```markdown
## Workflow
1. Run the `verify` skill to confirm tests pass
2. If tests fail, invoke the `debug` skill
3. After fixing, run `documentation-update` to reflect changes
```

This makes skills composable building blocks rather than isolated scripts.

## Hot-Reload

Skills are automatically hot-reloaded during a running session. When you edit,
add, or remove a `SKILL.md` file (or a legacy `.md` command file), ggcode detects
the change within a few seconds and applies it immediately -- no restart needed.

This covers all skill directories: global (`~/.agents/skills`, `~/.ggcode/skills`),
project-local (`.agents/skills`, `.ggcode/skills`), and legacy command directories.

The watcher uses a 5-second polling interval with a 500ms debounce window, so
multi-file edits and atomic-save patterns (temp file + rename) are handled
correctly. Changes are detected via file mtime signatures, keeping overhead low.

## Exporting & Importing Skills

Skills can be packaged into portable `.ggskill` bundles for sharing across
machines, teams, or the broader community. A `.ggskill` file is a gzipped tar
archive containing a `manifest.json` metadata file plus all skill source files.

### Export

Package a skill into a `.ggskill` file:

```
skill(skill="#export:debug")
```

This creates `debug.ggskill` in the current directory. Specify a custom output
path via `args`:

```
skill(skill="#export:debug", args="/tmp/shared/debug-skill.ggskill")
```

The bundle includes all files in the skill directory (SKILL.md plus any
companion files like scripts, templates, or configuration).

### Import

Extract a `.ggskill` bundle into your global skills directory:

```
skill(skill="#import:./debug.ggskill")
```

Import from a URL:

```
skill(skill="#import:https://example.com/skills/debug.ggskill")
```

Specify a custom destination directory via `args`:

```
skill(skill="#import:./debug.ggskill", args="/path/to/project/.ggcode/skills")
```

By default, imported skills are placed in `~/.ggcode/skills/<skill-name>/` and
become immediately available (no restart needed thanks to hot-reload).

### Security

- Bundle size is capped at 16 MB to prevent abuse
- Path traversal entries (e.g., `../../etc/passwd`) are rejected during extraction
- Only simple filenames are allowed inside bundles -- no subdirectories
