# Skills

## What skills are

Skills are reusable workflows: a Markdown file with YAML frontmatter and step-by-step instructions. The agent invokes them through the `skill` tool when a listed skill matches the task; `/skills` browses them.

## Viewing and loading

`/skills` in the TUI lists every loaded skill and inserts an invocation prompt. Explicitly:

```
skill(skill="debug", args="investigate the failing test in auth_test.go")
```

The loaded text is returned as guidance for the agent; `args` is free text the skill body can refer to.

## Built-in skills

| Skill | Description |
|-------|-------------|
| `browser-automation` | Use the built-in CDP browser tool |
| `debug` | Debug systematically |
| `documentation-update` | Update documentation after code changes |
| `simplify` | Simplify design |
| `update-config` | Update ggcode config |
| `verify` | Verify work (tests, reproduction) |

They ship in `internal/commands/bundled.go` and behave like any other skill.

## Skill file format

```markdown
---
name: debug
description: Systematic debugging workflow
when_to_use: An error message, a failing test or a stack trace needs a root cause
allowed-tools: [read_file, grep, run_command]
requires-tools: [go]
dependencies: [verify]
version: "1.2.0"
context: inline
---

## Debug workflow

1. Read the error message carefully
2. Identify the failing file and line
3. Read the surrounding code
4. Form a hypothesis
5. Test the fix
6. Verify with the original failing case
```

Frontmatter keys (`internal/commands/loader.go`): `name`, `description`, `allowed-tools` (fork mode), `argument-hint`, `arguments`, `when_to_use`, `requires-tools` (external CLIs checked on `PATH` at load time), `dependencies` (skill names, optionally `name@constraint`), `version`, `user-invocable` (`false` = model-only), `disable-model-invocation` (`true` = user-only), `context` (`inline` default or `fork`), `precondition`, `postcondition`, `state-contract`, `failure-modes`.

A skill is a directory with a `SKILL.md`, or a single `.md` file in a `commands/` directory (the legacy slash-command form, see [Slash Commands](slash-commands.md#project-commands)).

## Skill locations

Loaded in this order; a later entry with the same name overrides an earlier one (`internal/commands/loader.go`):

| Order | Location | Scope |
|-------|----------|-------|
| 1 (lowest) | `.agent-plugins/*/skills/` | Skills shipped by Agent Plugins packages (agent-plugins.org; needs a valid `plugin.json`) |
| 2 | `~/.agents/skills/` | Global (agentskills.io open standard - the same format Claude Code / Codex CLI / VS Code read) |
| 3 | `~/.ggcode/skills/` | Global |
| 4 | `~/.ggcode/commands/` | Global command files |
| 5 | `.agents/skills/` | Project (open standard) |
| 6 | `.ggcode/skills/` | Project |
| 7 (highest) | `.ggcode/commands/` | Project command files |

## MCP prompt skills

MCP has no `skills` primitive, but every prompt a connected server exposes through `prompts/list` is registered as a skill named `<server>:<prompt>` (e.g. `appstore-connect:find-latest-build`). They appear in `/skills` under "MCP prompt-backed skills", are found by `skill: "?keyword"`, and load through `prompts/get`:

```
skill(skill="github:issue_to_fix_workflow", args="123")      # bare text -> the prompt's "input" argument
skill(skill="server:prompt", args='{"issue": 123}')          # JSON -> named arguments
```

The list follows the live server snapshot; `list_mcp_capabilities` shows which servers expose prompts.

## Fuzzy name matching

A slightly off name (casing, hyphens vs underscores, a partial name) returns the closest matches instead of a bare "not found": `skill(skill="browser_automation")` answers "Did you mean: browser-automation?".

## Search ranking

`skill: "?keyword"` ranks by lexical relevance, then by use: the recorded use count (`~/.ggcode/skill_usage.json`) decays with a 7-day half-life (floor 0.1), so often-used skills rank higher and skills without history are not penalized. Staleness demotes, it never hides a strong match.

## Versioning and dependencies

`version` is shown when the skill loads (`Skill "deploy-to-vercel" (v1.2.0) loaded.`) and in search results. `dependencies` may carry a constraint with `@`:

```yaml
dependencies:
  - check-env@>=1.0.0      # operators: >= > <= < == != = ^ ~ ; a bare version is exact
  - deploy-helper@<3.0.0
```

A dependency whose declared version fails the constraint produces an advisory `Version mismatch: ...` line in the result; nothing is blocked. Skills can chain by naming other skills in their body.

## Hot reload

Skill and command directories are re-read while ggcode runs (5 s polling with a 500 ms debounce in `internal/agentruntime/skill_hotreload.go`; the TUI rescans its command manager every 2 s), so an edited, added or removed file applies without a restart.

## Exporting and importing skills

`#export` packs a skill into a portable `.ggskill` bundle (a gzipped tar with a `manifest.json`): a directory skill with all of its files (scripts, templates, config; dotfiles and `go.sum` skipped), a single-file skill with that file. `#import` extracts a bundle into the global skills directory.

```
skill(skill="#export:debug")                                   # writes debug.ggskill in the current directory
skill(skill="#export:debug", args="/tmp/shared/debug.ggskill")  # custom output path
skill(skill="#import:./debug.ggskill")                          # -> ~/.ggcode/skills/debug/
skill(skill="#import:https://example.com/skills/debug.ggskill")
skill(skill="#import:./debug.ggskill", args="/path/to/project/.ggcode/skills")
```

Limits: bundles are capped at 16 MB; entries whose path escapes the destination directory are rejected during extraction; the skill is available immediately after import (hot reload).
