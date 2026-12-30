# Instance-Level Configuration

`internal/config/instance.go`, `instance_delta.go`, `instance_reset.go`

```
~/.ggcode/ggcode.yaml                               global config
~/.ggcode/instances/<hash>/ggcode.yaml              per-workspace overrides (same schema, stored as a delta)
~/.ggcode/instances/<hash>/keys.env                 per-workspace secret references
```

`InstanceDir(workspace)` = `~/.ggcode/instances/` + the first 16 hex chars of `sha256(normalized workspace path)` (symlinks resolved, absolute, cleaned).

## Loading (`LoadWithInstance`)

1. `Load` the global file and keep a deep copy as `globalSnap` (the baseline every diff is taken against).
2. `MigrateA2AYaml`: a legacy `<workspace>/.ggcode/a2a.yaml` becomes the `a2a:` section of a fresh instance file (only when no instance file exists); `LoadA2AOverride` still honours the legacy file afterwards.
3. `LoadInstanceKeysEnv`: `${VAR}` references in the instance config expand from the instance `keys.env`.
4. `LoadInstanceConfig` + `MergeInstance` apply the instance file and record the affected top-level keys in `instanceFields`.
5. `SetInstancePaths` attaches `instanceDir` / `instancePath` / the workspace for scoped saves.

## Merge rule

Default is **fill the gaps**: an instance value applies only where the global value is the zero value. Exceptions:

- Keys written explicitly in the instance file override the global value for `language`, `system_prompt`, `default_mode`, `max_iterations` and `a2a.*` (`explicitKeys` = keys present in the parsed file; `a2a.disabled: true` switches A2A off for one workspace).
- Map entries are per key: `vendors` and `tool_permissions` take the instance entry when it differs from the global one; `im.adapters` adds only adapters the global file lacks.

| Group | Rule |
|---|---|
| `ui`, `im` (enabled, active session policy, streaming, STT, output mode), `subagents`, `swarm`, `hooks`, `pass_env`, `impersonation` (when the global preset is empty) | gap-fill |
| `allowed_dirs`, `mcp_servers`, `plugins` | instance list only when the global list is empty |
| `a2a` auth sub-structs | only when absent globally |
| `vendor` / `endpoint` / `model` | not merged into the live config; the IM `/model`, `/usage`, `/cost` commands read them from the instance file (`LoadInstanceConfig`) |

## Saving

- `Save()` writes the global file only: with a `globalSnap` it deletes every `instanceFields` key from the outgoing YAML, so merged values never leak; `vendors`, `im`, `mcp_servers` go through `saveExternalSections`.
- `SaveInstance(workspace)` writes a **delta**: `marshalInstanceDelta` emits only keys that differ from `globalSnap`; `applyInstanceResets` drops instance keys set back to the global value; the delta is merged into the existing file (`deepMergeYAMLMaps`) and an empty file is removed.
- `SaveScoped(scope)` routes to `Save` (`global`) or `SaveInstance` (`instance`); `SetSaveScope` / `GetSaveScope` hold the sticky scope; `SaveInstanceScoped` saves the instance file without touching it.
- API keys never enter either YAML: endpoint credentials go to `keys.env` next to the file and are referenced with `${VAR}`.

## Surfaces

Config tool (`internal/agentruntime/config_access.go`: `scope` key, every save through `SaveScoped`); WebUI (`server_handlers.go`, `server.go`: `hasInstance`, `hasInstanceFile`, `instanceDir`, `scope=instance` only when an instance config is attached); the model switch and the connect page save the global scope explicitly (`model_switch.go`, `cmd/ggcode/tui_connect.go`); `InstanceSummary()` renders the `/config` line. User-facing description: `docs/guide/configuration.md`.
