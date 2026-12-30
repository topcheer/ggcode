# Command Snippets

`cmd_snippet` keeps a project-scoped library of reusable shell commands the agent discovers while working (build, test, deploy, debug), so later sessions do not re-discover them. Stored in `<project>/.ggcode/cmd-snippets.json` (git-ignored, local to the workspace).

| Action | Parameters | Effect |
|--------|-----------|--------|
| `save` | `name`, `command`, `description_field`, `tags` | Store or update a command |
| `list` | - | All snippets |
| `get` | `name` | One command; increments its usage counter |
| `search` | `query` | Relevance search over name, command, description and tags |
| `delete` | `name` | Remove a snippet |

```
cmd_snippet(action="save", name="build-go", command="go build -tags goolm ./...", description_field="Build the Go project with goolm tag", tags=["build", "go"])
cmd_snippet(action="search", query="build")
```

## Snippets vs skills

| | Skills | Command snippets |
|---|---|---|
| Content | Markdown workflow instructions | Shell commands |
| Scope | Global or project | Project only |
| Invocation | `skill` tool | `cmd_snippet` tool |

## Limits

200 snippets per project (oldest evicted); names 120 characters, commands 2000, descriptions 500; 8 tags per snippet; search returns at most 20 matches. Macros compose tool calls instead of shell commands - see [tool-macros.md](tool-macros.md).
