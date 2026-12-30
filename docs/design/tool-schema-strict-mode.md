# Tool schema strict mode

Code: `internal/provider/strict_tools.go`; wiring `internal/provider/registry.go`,
`openai.go`, `anthropic.go`; config `internal/config/config.go` (`EndpointConfig`).

`strict: true` on a tool definition makes the OpenAI and Anthropic APIs constrain sampling so
the generated arguments match the JSON Schema (every `required` field present, exact types, no
extra properties). ggcode opts in per endpoint:

```yaml
vendors:
  anthropic:
    protocol: anthropic
    strict_tools: true                      # opt-in; off by default
    strict_tools_allow:                     # optional; default ["read_file", "edit_file", "write_file", "run_command"]
      - read_file
```

`registry.NewProvider` passes `strictToolsAllow(resolved)` only for the `anthropic` protocol and
the default (OpenAI chat-completions) protocol; Gemini, OpenAI Responses, Copilot and every other
protocol ignore the setting.

## Preparation (`PrepareStrictToolSchema`)

- Empty/invalid schema or a failed schema probe: tool sent unstrict (`provider` debug log).
- Any top-level property not in `required`: tool sent unstrict (strict mode needs all fields
  required).
- Otherwise `InjectAdditionalPropertiesFalse` sets `"additionalProperties": false` on the root,
  every nested `properties` member, `items`, `anyOf/oneOf/allOf/prefixItems` entry and
  `$defs/definitions` entry, and the tool is sent strict.

`provider.ToolDefinition.Strict` on a tool is OR-ed with the allowlist in `openai.go`
(`strict := t.Strict || p.strictTools[t.Name]`).

## Provider serialisation

- OpenAI chat (`openai.go`): `openai.FunctionDefinition.Strict` (`json:"strict,omitempty"`) plus
  the prepared `Parameters`.
- Anthropic (`anthropic.go`): `ToolParam.Strict = param.NewOpt(true)` and
  `additionalProperties: false` in `InputSchema.ExtraFields`.
- `Strict` is omitted for every other tool, so non-allowlisted tools serialise as before.

## Related

Regardless of strict mode, `description` is a required property on the tools that use it for the
TUI activity label; `tool.InjectDescriptionFallback` (`internal/tool/description_fallback.go`)
fills it from `path`/`file_path`/`pattern`/`command`/`query`/... when the model omits it
(matched via the `activity label` marker in the property description). Third-party
OpenAI-compatible endpoints may reject `strict: true` with HTTP 400, hence the opt-in.
