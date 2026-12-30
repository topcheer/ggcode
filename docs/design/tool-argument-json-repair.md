# Tool argument JSON repair

Code: `provider.RepairJSON` in `internal/provider/jsonrepair.go`; applied first in
`executeToolInner` (`internal/agent/agent_tool.go`) and in the provider stream parsers
(`openai.go`, `openai_stream_flush.go`, `openai_responses.go`, `tool_input.go`).

`RepairJSON(raw) ([]byte, bool)` returns `(trimmed, false)` immediately when the input is
valid JSON or empty. Otherwise it applies these rewrites in order, returning at the first
step whose result passes `json.Valid` (each success is logged under the `jsonrepair` debug
category with the before/after text, truncated to 200 runes):

1. `stripCodeFences` - removes a ```` ```json ... ``` ```` wrapper.
2. `normalizeQuotes` - smart/curly quotes become ASCII quotes.
3. `normalizePythonLiterals` (`True`/`False`/`None` -> `true`/`false`/`null`),
   `quoteUnquotedKeys` (bare identifiers followed by `:`), `normalizeSingleQuotedStrings`
   (single-quoted values without escapes), `quoteBareStringValues` (a value whose closing
   quote exists but opening quote is missing; a value with no closing quote is left alone so
   the repair fails honestly instead of changing the value).
4. `extractJSONObject` - first `{` to last `}`, dropping surrounding prose.
5. `removeTrailingCommas` - commas before `}` / `]` or at the end.
6. `closeUnclosed` - appends the missing `}` / `]`; refused (`closable == false`) when the
   input ends inside an unterminated string, i.e. a truncated value.

If nothing validates, the original bytes are returned with `false`.

In `executeToolInner` the repair result replaces `tc.Arguments`; when the repair fails and the
trimmed input is not valid JSON the call fails immediately with
`Tool %q: arguments are not valid JSON and could not be auto-repaired (%s). Resend the
complete arguments as valid JSON: double-quoted keys and string values, no trailing commas,
no single quotes.` (`%s` = `describeJSONError`, the syntax error with byte offset). The
provider stream parsers use the same function before decoding tool-call argument deltas.

Tests: `internal/provider/jsonrepair_test.go`.
