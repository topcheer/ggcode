# Tool Macros and Agent-Defined Tools

Two built-ins turn a recurring multi-step read-only pattern into a named, reusable asset, so the model does not re-expand the same tool sequence on every run: `macro` replays a recorded sequence of tool calls, `define_tool` adds a parameter schema on top of it. Both persist per workspace and both only compose read-only tools, so neither can bypass per-call approval of a write.

## `macro`

| Action | Parameters | Effect |
|---|---|---|
| `define` | `name`, `description`, `steps: [{tool, args}]` | Persist a macro (same name overwrites). 1-8 steps; `tool` must be a read-only tool; string values in `args` may contain `{{1}}`..`{{9}}` positional placeholders. |
| `run` | `name`, `args: [...]` | Substitute the placeholders and execute the steps in order; stops at the first error. At most 9 positional values. |
| `list` / `get` / `delete` | `name` | Manage stored macros. |

Storage: `.ggcode/macros.json` (shared per workspace, at most 50 entries; a corrupt file is quarantined). Output budget: 2 KB per step, 16 KB per run. Macros cannot call macros.

```json
{"action":"define","name":"release-preflight","description":"Pre-release checks","steps":[
  {"tool":"git_status"},
  {"tool":"git_log","args":{"count":3}},
  {"tool":"grep","args":{"pattern":"versionName","glob":"*.gradle"}}
]}
```

```json
{"action":"run","name":"release-preflight"}
```

## `define_tool`

`define_tool` is the parameterized form: the step list is the same (1-8 read-only steps, `{{param}}` placeholders substituted at call time) but the parameters are declared in a JSON Schema (`params_schema`, up to 9 properties; validated at define time), and `call` validates the arguments against the schema's required list before running.

| Action | Effect |
|---|---|
| `define` | Persist `{name, description, params_schema, steps}` (same name overwrites). |
| `call` | Validate `params` against the schema, substitute, execute in order, stop at the first error. |
| `list` / `get` / `delete` | Manage stored definitions. |

Storage: `.ggcode/define_tools.json` (shared per workspace, at most 50 entries).

Step-output references let a later step consume an earlier step's result: `{{steps[N].key}}` injects field `key` (dot path, e.g. `items.0.name`; `raw` for the whole text) of step `N`'s output into a step argument. References must point backwards (`N` < current step); forward and self references are rejected at define time, and a reference to a missing key fails the call with `unresolvable step reference` instead of silently passing an empty value. This is a `define_tool` feature; `macro` placeholders are positional only.

```json
{"action":"define","name":"find_then_read","description":"Locate, then read",
 "params_schema":{"type":"object","properties":{"symbol":{"type":"string"}},"required":["symbol"]},
 "steps":[
  {"tool":"search_files","args":{"pattern":"{{symbol}}"}},
  {"tool":"read_file","args":{"path":"{{steps[0].path}}"}}
 ]}
```

## Read-only boundary

The step whitelist is the same set `code_execution` allows (the read-only groups: files, git, LSP, code intelligence, memory and recall, background commands, schedule and tasks, agents and teams, MCP, runtime, web). Write tools (`edit_file`, `run_command`, ...) are rejected at define time. `code_execution` additionally allows `run_command` and `lanchat` inside its own sandbox; that relaxation does not extend to `define_tool` or `macro` steps.

## Related

- [command-snippets.md](command-snippets.md) - reusable shell commands (macros compose tool calls; snippets reuse shell commands).
