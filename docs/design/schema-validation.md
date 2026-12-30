# Tool argument validation pipeline

Code: `internal/tool/schema_validation.go`, `arg_coercion.go`, `enum_correction.go`,
`description_fallback.go`, `internal/agent/tool_required_check.go`; wired in
`executeToolInner` (`internal/agent/agent_tool.go`).

Before a tool's `Execute` runs, the agent normalises and validates `tc.Arguments` against the
tool's JSON Schema in this order. A step that returns an error result stops the pipeline; the
error text is what the model sees.

| Step | Function | Effect |
|---|---|---|
| 1 | `provider.RepairJSON` | fixes malformed JSON (see [tool-argument-json-repair.md](tool-argument-json-repair.md)); unrecoverable input fails with `Tool %q: arguments are not valid JSON and could not be auto-repaired (%s). Resend the complete arguments as valid JSON: double-quoted keys and string values, no trailing commas, no single quotes.` |
| 2 | `tool.CoerceArguments` | `"2"` -> `2`, `"true"` -> `true`, ... for typed fields |
| 3 | `tool.CoerceEnumValues` | rewrites a value to the closest `enum` member when unambiguous |
| 4 | `tool.InjectDescriptionFallback` | when `description` is a required property whose text contains `activity label` and the call left it empty, derives a label from `path`/`file_path`/`pattern`/`command`/`query`/... |
| 5 | `tool.ValidateRequiredParams` | `Tool %q: missing required parameter(s): %s. Please provide all required parameters and retry.` (an empty string is legal where the schema allows it) |
| 6 | `tool.ValidateSchemaConstraints` | `Tool %q: <violation>.` - first violation only, see below |
| 7 | `a.refusalBlock` | configured refusal rules may reject the call |
| 8 | `a.checkGitDestructive` | advisory warning for destructive git commands |
| 9 | `tool.StripUnknownParams` | deletes argument keys not in `properties` (skipped when the schema sets `"additionalProperties": true`); silent, logged under `agent` |
| 10 | hooks, then `safeExecute` -> `preflightRequiredCheck` | a second required-field check against a cached schema (`missing required parameter(s): %s` + per-field description + `resend the call with these parameters included.`) before `t.Execute` |

## `ValidateSchemaConstraints`

Reads `properties` from the schema and, for every present non-empty argument, checks in this
order:

- `enum` (string or numeric, compared on raw JSON): `parameter %q must be one of [a, b], got
  %s` plus `. Did you mean %q?` when an allowed value is close (`suggestClosestEnum`).
- `minimum` / `exclusiveMinimum` / `maximum` / `exclusiveMaximum`, only when the property
  `type` is `integer` or `number`: `parameter %q must be >= %v, got %v` (also `>`, `<=`, `<`).
- `minLength` / `maxLength`, only for `type: string`, counted in runes: `parameter %q must be
  at least %d characters, got %d` / `must be at most %d characters`.

Unparseable schema or arguments make the function return `""` (no error).
