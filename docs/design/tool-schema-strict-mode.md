# Tool schema strict mode

Code: `internal/provider/strict_tools.go`; wiring `internal/provider/registry.go`,
`openai.go`, `anthropic.go`; config `internal/config/config.go`.

## What it does

With `strict: true` on a tool definition the OpenAI and Anthropic APIs constrain sampling so
the generated arguments match the JSON Schema: every `required` field present, exact types, no
extra properties. ggcode opts in per endpoint:

```yaml
vendors:
  anthropic:
    protocol: anthropic
    strict_tools: true                      # opt-in; off by default
    strict_tools_allow:                     # optional; default ["read_file", "edit_file", "write_file", "run_command"]
      - read_file
```

Both keys live on `EndpointConfig` (`internal/config/config.go`). `registry.NewProvider` passes
`strictToolsAllow(resolved)` to the provider only for the `anthropic` protocol and the default
(OpenAI chat-completions) protocol. Gemini, OpenAI Responses, Copilot and every other
protocol ignore the setting.

## Preparation (`PrepareStrictToolSchema`)

For each tool in the allowlist the provider prepares the schema before serialising it:

- Empty or invalid schema, or a schema probe that fails: tool sent unstrict (`provider`
  debug log).
- Any top-level property not listed in `required`: tool sent unstrict - strict mode requires
  all fields to be required.
- Otherwise `InjectAdditionalPropertiesFalse` sets `"additionalProperties": false` on the root
  and on every nested `properties` member, `items`, `anyOf/oneOf/allOf/prefixItems` entry and
  `$defs/definitions` entry, and the tool is sent strict.

A tool definition may also carry `Strict` itself (`provider.ToolDefinition.Strict`); the
allowlist is OR-ed with it in `openai.go` (`strict := t.Strict || p.strictTools[t.Name]`).

## Provider serialisation

- **OpenAI chat** (`openai.go`): `openai.FunctionDefinition.Strict` (`json:"strict,omitempty"`)
  plus the prepared `Parameters`.
- **Anthropic** (`anthropic.go`): `ToolParam.Strict = param.NewOpt(true)` and
  `additionalProperties: false` added to `InputSchema.ExtraFields`.
- `Strict` is omitted (zero value) for every other tool, so non-allowlisted tools serialise
  exactly as before.

## Companion soft measures

These apply regardless of strict mode: `description` is a required property on the tools
that use it for the TUI activity label, and `tool.InjectDescriptionFallback`
(`internal/tool/description_fallback.go`) fills it from `path`/`file_path`/`pattern`/`command`
/`query`/... when the model omits it (matched via the `activity label` marker in the property
description).

## Risk

Third-party OpenAI-compatible endpoints may reject `strict: true` with HTTP 400; that is why
the switch is opt-in per endpoint.
