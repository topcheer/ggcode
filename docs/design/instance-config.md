# Instance-Level Configuration

`internal/config/instance.go`, `instance_delta.go`, `instance_reset.go`

## Problem

Most config fields (model selection, IM, MCP, A2A, ...) were global-only, so two workspaces on one machine could not disagree; and `Config.Save()` marshalled the whole in-memory struct, which would have written values that came from a workspace override back into the global file.

## Storage

```
~/.ggcode/ggcode.yaml                               global config
~/.ggcode/instances/<hash>/ggcode.yaml              per-workspace overrides (same schema, a delta)
~/.ggcode/instances/<hash>/keys.env                 per-workspace secret references
```

`InstanceDir(workspace)` = `~/.ggcode/instances/` + the first 16 hex chars of `sha256(normalized workspace path)`, where normalization resolves symlinks and cleans the absolute path (`normalizeInstanceWorkspacePath`). `InstanceConfigPath` is the `ggcode.yaml` inside it.

## Loading (`LoadWithInstance`)

1. `Load` the global file and keep a deep copy as `globalSnap` (the baseline every later diff is taken against).
2. `MigrateA2AYaml`: a legacy `<workspace>/.ggcode/a2a.yaml` is moved into a fresh instance file as its `a2a:` section (only when no instance file exists yet); the legacy file is still honoured by `LoadA2AOverride` afterwards for workspaces that keep it.
3. `LoadInstanceKeysEnv`: `keys.env` in the instance directory (`${VAR}` references in the instance config expand from it).
4. `LoadInstanceConfig` + `MergeInstance` apply the instance file and record in `instanceFields` which top-level keys came from it.
5. `SetInstancePaths` attaches `instanceDir` / `instancePath` / the workspace for scoped saves.

## Merge rule

The default is **fill the gaps**: an instance value applies only where the global value is the zero value. Two deliberate exceptions:

- Keys written explicitly in the instance file override the global value for `language`, `system_prompt`, `default_mode`, `max_iterations` and the `a2a.*` fields (`explicitKeys` is the set of keys present in the parsed file; `a2a.disabled: true` can switch A2A off for one workspace).
- Map entries are per key: `vendors` and `tool_permissions` take the instance entry when it differs from the global one (a workspace can point a vendor at another endpoint or model), `im.adapters` adds only adapters the global file does not define.

| Group | Rule |
|---|---|
| `language`, `system_prompt`, `default_mode`, `max_iterations` | gap-fill, or explicit override |
| `ui`, `im` (enabled, active session policy, streaming, STT, output mode), `subagents`, `swarm`, `hooks`, `pass_env` | gap-fill |
| `vendors`, `tool_permissions` | instance entry wins when different |
| `im.adapters` | instance adds missing adapters |
| `allowed_dirs`, `mcp_servers`, `plugins` | instance list only when the global list is empty |
| `a2a` | gap-fill or explicit override; auth sub-structs only when absent globally |
| `impersonation` | instance when the global preset is empty |
| `vendor` / `endpoint` / `model` | not merged into the live config; the IM `/model`, `/usage` and `/cost` commands read them from the instance file (`LoadInstanceConfig`) |

## Saving

- `Save()` writes the global file only. With a `globalSnap` present it deletes every key listed in `instanceFields` from the outgoing YAML, so merged values never leak into the global file; `vendors`, `im` and `mcp_servers` go through `saveExternalSections` instead of the main document.
- `SaveInstance(workspace)` writes a **delta**: `marshalInstanceDelta` compares the live config with `globalSnap` and emits only differing keys. The delta is merged into the instance file's existing YAML (`deepMergeYAMLMaps`) after `applyInstanceResets` drops instance keys that were set back to the global value; a file that ends up empty is removed.
- `SaveScoped(scope)` routes to `Save` for `global` and to `SaveInstance` for `instance`. `SetSaveScope` / `GetSaveScope` hold the sticky scope the config surfaces use (`global` by default); `SaveInstanceScoped` saves the instance file without touching the sticky scope.
- API keys are never written into either YAML: endpoint credentials go to `keys.env` next to the file and are referenced with `${VAR}`.

## Surfaces

- Config tool (`internal/agentruntime/config_access.go`): `scope` key sets the sticky scope; every save goes through `SaveScoped(GetSaveScope())`.
- WebUI (`internal/webui/server_handlers.go`, `server.go`): the config endpoints report `hasInstance`, `hasInstanceFile` and `instanceDir`, accept `scope=instance` only when an instance config is attached, and save through `SaveScoped`.
- The model switch and the connect page save the global scope explicitly (`model_switch.go`, `cmd/ggcode/tui_connect.go`).
- `InstanceSummary()` renders the attached-instance line in `/config`.

User-facing description: `docs/guide/configuration.md`.
