# Plan: tui2-native `/connect` page (vendors → endpoints, keys, models) — 2026-12-23

Status: **BRIEF (research only, no code changed).** Implementation brief for the
"连接与密钥设置页" row (U5) of `docs/archive/reviews/tui2-retirement/TRIAGE.md:176`
(covers F3 F4 S5#10 S2#24 S5#37 S5#38 S5#39 S5#35 …). Read-only research; every
claim cites `path:line`. Citations without a sha are `origin/main` at
`2e5bc0ed4`; `@850ae9aea` marks the legacy Bubble Tea TUI (deleted in #6205,
commit `87e0d2b0d`).

Two premise corrections for the implementer:

- The "5-step new-vendor wizard (S5#38/S5#39)" is **not** in `onboard.go`. It
  is the footer wizard of the legacy `/provider` panel:
  `@850ae9aea:internal/tui/provider_panel.go:993-1098` (logic) and
  `:1473-1539` (render). `onboard.go` is the first-run 8-step wizard.
- `@850ae9aea:internal/tui/update_keys.go` is the global key dispatcher; the
  key-edit flows live in `provider_panel.go:707-801` (`a`/`u`) and
  `commands_slash_admin.go:407-430` (`/config set apikey`).

---

## 1. Legacy flows (@850ae9aea)

### 1.1 First-run wizard (`onboard.go`, `onboard_update.go`, `onboard_view.go`, `onboard_i18n.go`)

Steps enum `onboard.go:37-46`: `Language → Vendor → Custom → Endpoint → Model →
Optional → IM → Done`; header `[n/8]` at `onboard_view.go:36-37`. Esc / Ctrl+C
go back one step (quit only on the language step), clearing `m.err`
(`onboard.go:342-361`); `prevStep` skips `Custom` when a preset was chosen
(`:382-405`).

| Step | Fields / behaviour | Validation | Config setters |
|---|---|---|---|
| Language | 11 languages, ↑↓ + enter (`onboard_update.go:14-32`) | — | none (result carries `Language`) |
| Vendor | filter input (`/` to filter), preset list + "Custom provider…" pseudo-row (`onboard_view.go:72-99`); `selectVendor` resets the key input and focuses it directly for single-endpoint presets (`onboard_update.go:113-127`) | none | none |
| Custom | protocol ←→ over `["openai","anthropic","ollama"]` (`onboard.go:69`), display name, base URL, API key (masked), model (`onboard_view.go:258-304`) | `submitCustom`: name required (`custom_err_name`), URL required (`custom_err_url`) (`onboard_update.go:599-617`) | none; result `CustomProvider` (`onboard.go:281-289`, requires BOTH name and URL — #4600) |
| Endpoint | endpoint picker ↔ key input via Tab/Enter (`onboard_update.go:129-191`) | `validateAPIKey` (`:193-217`): a preset with `NeedsAPIKey` refuses an empty key unless its `APIKeyEnvHint` is set in the environment; error `err_apikey_required` | none |
| Model | seeds from preset `Models` / `DefaultModel` or the sentinel `"default"`, then async `provider.DiscoverModels(context.Background(), resolved)` with a generation guard (`onboard_update.go:219-291`); result handled in `onboard.go:307-340` — **errors are swallowed** (`models: nil`) | enter refused while the sentinel list is shown (`:310`); custom + sentinel → `custom_err_model` (`onboard.go:332-335`) | none |
| Optional / IM | permission-mode cycle + A2A toggle; IM tokens (all masked); `s` skips to Done (`onboard_update.go:373-501`) | — | none |
| End | `RunOnboard` collects `OnboardResult{Language, VendorID, EndpointID, APIKey, Model, Mode, A2A, IMAdapters, CustomProvider}` (`onboard.go:221-292`); cancel → `"onboard cancelled"` (`:293`). **No config write inside the wizard, no model discovery at the end, no first turn.** | | |

Result application (the cmd layer, unchanged in spirit today): the legacy
`OnboardResult` was applied by the cmd layer; the native successor is
`cmd/ggcode/onboard.go:113-200` `applyOnboardingOutcome` — custom provider →
`cfg.AddVendor(sanitizeVendorID(name), name, key)` (`:127`) then
`cfg.AddEndpoint(vendorID, "default", protocol, baseURL, key)` (`:131`) then
`DefaultModel`/`SelectedModel` (`:135-142`); preset → copy from
`config.DefaultConfig().Vendors` if missing (`:152-157`), then
`cfg.AddEndpoint(vendor, endpoint, "", "", apiKey)` so the key lands in
keys.env as `${ENV}` ("a direct field write is dropped by Save's
unedited-vendor snapshot", `:159-168`), then `SelectedModel` (`:171-178`).

Masking: `ak.EchoMode = textinput.EchoPassword; ak.EchoCharacter = '•'`
(`onboard.go:170-173`); custom key field `:196-197`; IM inputs `:183-189`.
Errors: `m.err` rendered red (colour 9) at the bottom (`onboard_view.go:44-47`),
navigation hint in grey (`:48-50`).

Strings (`onboard_i18n.go:22-68` en / `:69-115` zh):

- `title` "🚀 ggcode setup" / "🚀 ggcode 初始设置"
- `step_vendor` "Choose your AI provider" / "选择 AI 供应商"
- `step_endpoint` "Configure %s" / "配置 %s"; `endpoint_label` "Endpoint:" / "端点："; `apikey_label` "API Key:" / "API 密钥："
- `step_model` "Select model for %s" / "为 %s 选择模型"; `loading_models` "Loading models..." / "加载模型中..."
- `custom_apikey` "API Key (optional):" / "API 密钥（可选）："; `custom_model` "Model (optional, auto-detected):" / "模型（可选，自动发现）："
- `err_apikey_required` "%s needs an API key - paste it above and press Enter (or export the vendor's API key env var and re-run)" / "%s 需要填写 API Key —— 在上方粘贴后按 Enter（或设置该厂商的 API Key 环境变量后重新运行）"
- `custom_err_model` "Model name is required (or ensure your endpoint supports model discovery)" / "模型名称不能为空（或确保端点支持模型发现）"
- `custom_err_name` "Display name is required" / "显示名称不能为空"; `custom_err_url` "Base URL is required" / "基础 URL 不能为空"
- `hint_nav` "↑↓ navigate · Enter select · Tab switch · Esc back · Ctrl+C quit" / "↑↓ 导航 · Enter 选择 · Tab 切换 · Esc 返回 · Ctrl+C 退出"

### 1.2 `/provider` panel = the legacy vendors / endpoints / models screen (`provider_panel.go`)

Layout (`renderProviderPanel` `:346-497`): three lists — **Vendors** (left,
`:399-404`) | **Endpoints** (right top, `:416-421`) over **Models** (right
bottom, 10 visible rows, filter row when >10 — `:94`, `:589-591`, `:574-587`);
footer lines `:443-462`: `Active draft: v / e / model`, `Protocol`, `Auth:
<status>`, optional `Env var: NAME`, `Base URL`, `Tags`, then either the edit
line (`:463-469`), the wizard (`:470-473`) or the main hint (`:475`); Copilot /
Anthropic-OAuth hints (`:477-482`); `message` in yellow (`:486-488`). Display
names via `config.ResolveDisplayName` (`:390-415`, `:608-620`).

Key model (`handleProviderPanelKey` `:645-991`): Tab/→ and Shift+Tab/← cycle
focus Vendor → Endpoint → Model (`:824-831`); `a` vendor key (`:884-887`),
`u` endpoint key (`:888-892`), `b` base URL (`:893-906`), `e` new endpoint
(`:907-917`), `m` custom model (`:918-925`), `l`/`x` OAuth login / logout
(`:926-961`), `n` new vendor (`:962-972`), enter/`s` apply + activate
(`:973-988`), `/` model filter (`:818-823`), esc close (`:811-817`). Opening
merges vendor/endpoint definitions from disk first (`reloadProviderConfigFromDisk`
`:291-327`, `openProviderPanel` `:329-339`).

**Key-edit flow (`:707-801`)** — `startEditing(field, initialValue)` (`:204-216`)
pre-fills the input with the **stored value** (`vc.APIKey` / `ep.APIKey`, normally
a `${VAR}` reference, not the secret) and sets `EchoMode = EchoPassword` when
`isProviderSecretField` (`:218-224`: `api_key|apikey|secret|token|password` or
`secretfield.LooksLikeSecretField`). Enter (`:713-795`): `SetEndpointAPIKey(vendor,
endpoint, value, true)` for "vendor api key", `…, false)` for "endpoint api
key" (`:718-721`); error → `panel.message = err.Error()` (`:759-762`);
`m.saveConfig()` (`:768` = `config.SaveScoped(configSaveScope)`,
`model.go:1572-1577`); for key edits `m.ensureProviderSync()` (`:773-775`);
message `panel.provider.saved` (`:777`); endpoint key / base URL edits then
trigger `refreshProviderModelsForVendor` (`:790-794`, rule `:1445-1452`).
Legacy semantics: **blank = clear** (empty value → `SetEndpointAPIKey(…, "",
scoped)` clears, see §2.1). No "leave blank to keep" exists in legacy.

Provider re-sync (`commands_slash_admin.go`): `ensureProviderSync` `:621-640` =
`agentruntime.ResolveCurrentSelection(cfg)` → `ApplyProviderToAgent(m.agent,
prov, resolved)` → `applySessionLevelLimits()` (`:609-619`) →
`StartAsyncRelayModelLimitRefreshWithSession` → `setActiveRuntimeSelection` →
`syncSessionSelection()` (`:642-654`: copies `cfg.Vendor/Endpoint/Model` into
the session and `AppendMetaToDisk`). `tryActivateCurrentSelection` `:585-607`
is the same minus the session sync; `reloadActiveProvider` `:440-446` =
tryActivate + sync.

Key status without exposing the value (`:1337-1443`):
`providerHasUsableAPIKey(value)` = `ExpandEnv` non-empty and not an unexpanded
`${…}` (`:1337-1343`); `resolveAPIKey(epKey, vcKey)` prefers the endpoint key,
falls back to the vendor key (`:1399-1405`); `providerCredentialStatus`
(`:1407-1432`) → `"panel.provider.auth.connected"` / `"not_connected"` for
Anthropic-OAuth and Copilot, `"deveco_login"` / `"deveco_missing"` for DevEco,
else `"api_key.configured"` / `"api_key.missing"`. Env-var name line:
`config.PreferredAPIKeyEnvVar(vendor, endpoint, vc.APIKey, ep.APIKey)`
(`:1434-1443`).

**5-step new-vendor wizard** (constants `:102-108`; logic `:993-1098`; render
`:1473-1539`; one shared `textinput` `newVendorInput`, re-created per step):

1. Vendor name — non-empty (`new_vendor.error.name_empty` `:1000-1003`), must not exist (`new_vendor.error.vendor_exists` `:1004-1007`)
2. Endpoint name — non-empty (`new_vendor.error.endpoint_empty` `:1017-1021`)
3. Protocol — `["openai","openai-responses","anthropic","gemini","copilot"]` (`:65`), ←→ (`:1027-1035`)
4. Base URL — free text, **no validation** (`:1037-1046`)
5. API key — masked (`EchoPassword`, `:1040-1044`), "leave empty to skip" → on enter: `AddVendor(name, "", "")` (`:1052`); `AddEndpoint(vendor, ep, protocol, baseURL, apiKey)` (`:1057`, rollback `RemoveVendor` `:1059`); `saveConfig()` (`:1066`, rollback `:1068`); select the new rows (`:1076-1087`); message `new_vendor.created` (`:1089`); then `refreshProviderModelsForVendor` when `baseURL != ""` (`:1091-1093`).

**4-step new-endpoint wizard** (`:1100-1175`, render `:1541-1600`): name
(non-empty, not existing → `new_endpoint.error.endpoint_exists` `:1106-1115`) →
protocol (`:1121-1129`) → base URL (`:1131-1140`) → masked key (`:1142-1149`);
`AddEndpoint` (`:1145`, rollback `RemoveEndpoint` `:1152`), save, select,
`new_endpoint.created` (`:1167`), refresh (`:1168-1170`). Esc/Ctrl+C cancels
(`:651-656`, `:681-684`).

Model refresh (`refreshProviderModelsForVendor` `:1177-1255`): skips DevEco
(`:1181-1184`); skips when no usable credential unless the base URL is local or
the vendor is a gateway (`:1202-1212`); only
`openai|openai-responses|anthropic|gemini|copilot` (`:1216`); 20 s timeout;
`provider.DiscoverModels(ctx, resolved)` (`:1243`); error wrapped `"%s: %w"`
per endpoint (`:1246`). Result (`update_provider.go:9-32`) → `configMutationMsg`
running `SetEndpointModels(vendor, epID, models)` + `saveConfig()` (`:13-19`);
panel messages `refresh.save_failed / partial / success / failed / none`
(`:43-54`). The `/model` panel variant merges built-in models with discovered
ones (`model_panel.go:274-279`, 12 s timeout `:262`). Limits editing
(`model_panel.go:300-400`) calls `SetEndpointModelLimits` (`:366`) only for a
non-zero value and pushes it to the live context manager (`:371-392`).

`/config set apikey <value> [--vendor|-v]` (`commands_slash_admin.go:407-430`):
`SetEndpointAPIKey(cfg.Vendor, cfg.Endpoint, value, vendorScoped)` (`:414`) →
`saveConfig()` (`:418`) → chat line `✓ API key set for <scope>: <masked>` via
`maskAPIKey` (`:22-28`: ≤8 runes → `****`, else first4 + `*`×n + last4) →
`reloadActiveProvider()` (`:428`). The raw key is the user's own composer line,
so it lands in the transcript — **do not replicate**. `/config add-endpoint
<name> <base_url> [--protocol] [--apikey]` (`:656-709`, masked echo `:701-705`).

`/provider <vendor> [endpoint]` = switch (`commands.go:310-340`, save +
`command.provider_switched`), no argument = summary + `openProviderPanel()`
(`:335-338`). Completion text: `"/provider": "Open provider manager"`
(`completion.go:71`).

Strings (`i18n_en.go:250-373` / `i18n_zh.go:256-379`, same keys):

| key | en | zh |
|---|---|---|
| `panel.provider.vendors` | Vendors | 供应商 |
| `panel.provider.endpoints` | Endpoints | 端点 |
| `panel.provider.models` | Models | 模型 |
| `panel.provider.active_draft` | Active draft | 当前草稿 |
| `panel.provider.protocol` | Protocol | 协议 |
| `panel.provider.auth` | Auth | 认证 |
| `panel.provider.env_var` | Env var | 环境变量 |
| `panel.provider.api_key.missing` / `.configured` | missing / configured | 未配置 / 已配置 |
| `panel.provider.auth.connected` / `.not_connected` | connected / not connected | 已连接 / 未连接 |
| `panel.provider.base_url` / `.not_set` | Base URL / (not set) | Base URL / (未设置) |
| `panel.provider.tags` | Tags | 标签 |
| `panel.provider.model.set_with_m` | (set with m) | (按 m 设置) |
| `panel.provider.edit` | Edit | 编辑 |
| `panel.provider.edit.vendor_api_key` / `.endpoint_api_key` / `.endpoint_base_url` / `.custom_model` | vendor api key / endpoint api key / endpoint base url / custom model | 供应商 API Key / 端点 API Key / 端点 Base URL / 自定义模型 |
| `panel.provider.hint.edit` | Enter save • Esc cancel | Enter 保存 • Esc 取消 |
| `panel.provider.hint.main` | "Tab/Shift+Tab change focus • j/k move • / focus filter • Enter or s apply • a vendor key • u endpoint key • b base URL • m custom model • e add endpoint • n new vendor • Esc close" | "Tab/Shift+Tab 切换焦点 • j/k 移动 • / 聚焦筛选 • Enter 或 s 应用 • a 供应商 key • u 端点 key • b Base URL • m 自定义模型 • e 新增端点 • n 新增供应商 • Esc 关闭" |
| `panel.provider.hint.copilot` | GitHub Copilot: l login • x logout • b edit enterprise domain | GitHub Copilot：l 登录 • x 登出 • b 编辑企业域名 |
| `panel.provider.hint.protocol_select` | j/k select • Enter confirm | j/k 选择 • Enter 确认 |
| `panel.provider.new_vendor.title` | New Vendor | 新增供应商 |
| `panel.provider.new_vendor.vendor` / `.endpoint` / `.protocol` / `.base_url` | Vendor / Endpoint / Protocol / Base URL | 供应商 / 端点 / 协议 / Base URL |
| `panel.provider.new_vendor.step_vendor` | Enter vendor name (e.g. openai, anthropic, or custom): | 输入供应商名称（如 openai、anthropic 或自定义）： |
| `panel.provider.new_vendor.step_endpoint` | Enter endpoint name (e.g. default, eu, fast): | 输入端点名称（如 default、eu、fast）： |
| `panel.provider.new_vendor.step_protocol` | Select protocol: | 选择协议： |
| `panel.provider.new_vendor.step_base_url` | Enter base URL (e.g. https://api.openai.com/v1): | 输入 Base URL（如 https://api.openai.com/v1）： |
| `panel.provider.new_vendor.step_api_key` | Enter API key (leave empty to skip): | 输入 API Key（留空跳过）： |
| `panel.provider.new_vendor.created` | Created vendor %q with endpoint %q. | 已创建供应商 %q 及端点 %q。 |
| `panel.provider.new_vendor.error.name_empty` / `.vendor_exists` / `.endpoint_empty` | Vendor name cannot be empty. / Vendor already exists. / Endpoint name cannot be empty. | 供应商名称不能为空。 / 供应商已存在。 / 端点名称不能为空。 |
| `panel.provider.new_endpoint.title` / `.created` / `.error.endpoint_exists` | New Endpoint / Endpoint %q created. / Endpoint already exists. | 新增端点 / 已创建端点 %q。 / 端点已存在。 |
| `panel.provider.saved` / `.saved_activated` | Saved. / Saved and activated. | 已保存。 / 已保存并激活。 |
| `panel.provider.refreshing_vendor` | Refreshing models for %s... | 正在刷新 %s 的模型... |
| `panel.provider.refresh.save_failed` | Refreshed models, but saving config failed: %s | 模型已刷新，但保存配置失败：%s |
| `panel.provider.refresh.partial` | Refreshed %d endpoint(s), discovered %d model(s). Some endpoints failed: %v | 已刷新 %d 个端点，发现 %d 个模型。部分端点失败：%v |
| `panel.provider.refresh.success` | Refreshed %d endpoint(s), discovered %d model(s). | 已刷新 %d 个端点，发现 %d 个模型。 |
| `panel.provider.refresh.failed` / `.none` | Model refresh failed: %s / No refreshable endpoints for this vendor. | 模型刷新失败：%s / 该 vendor 没有可刷新的 endpoint。 |
| `panel.provider.no_vendor_selected` | No vendor selected - add a vendor first | 未选择 vendor - 请先添加 |

Anthropic OAuth hints: `i18n_provider.go:9-17` / `:23-31` ("Anthropic OAuth:
l login • x logout" / "Anthropic OAuth：l 登录 • x 登出").

---

## 2. Config + provider layer at origin/main (the API the page must use — no new keys)

### 2.1 Data shapes

- `EndpointConfig` `internal/config/config.go:100-128` — `DisplayName, Protocol,
  BaseURL, AuthType, APIKey, ContextWindow, MaxTokens, RequestTimeout,
  MaxRetries, ReasoningEffort, …, DefaultModel, SelectedModel, Models, Tags,
  ModelLimits, …`
- `VendorConfig` `:138-142` — `DisplayName, APIKey, Endpoints
  map[string]EndpointConfig`
- `ResolvedEndpoint` `:144-174` — the flattened view; **`APIKey` here is the
  expanded secret** (see `ResolveEndpointSelection` `config_vendor.go:48-50`).
- `VendorPreset` / `EndpointPreset` `internal/config/onboard.go:13-29`;
  `VendorPresets()` `:170` enumerates `DefaultConfig().Vendors` as the built-in
  catalog (`ID, DisplayName, APIKeyEnvHint, DefaultEndpoint, NeedsAPIKey,
  Endpoints`).

Getters the page needs (`internal/config/config_vendor.go`):
`ResolveActiveEndpoint()` `:17-19`, `ResolveEndpoint(v,e)` `:21-23`,
`ResolveEndpointSelection(v,e,model)` `:25-215` (needs a model and a base URL;
resolves OAuth tokens), `ResolveDisplayName(v,e)` `:217-236` (localized),
`VendorNames()` `:238-248` (sorted), `EndpointNames(vendor)` `:250-264`,
`ActiveEndpointConfig()` `:266-279`, `SetActiveSelection(v,e,model)` `:281-306`
(errors: not configured / `"endpoint %q for vendor %q has no model configured"`).

### 2.2 Setter table

| Function | Signature | Persists? | Errors | Secrets handling |
|---|---|---|---|---|
| `SetEndpointAPIKey` `internal/config/config_keys.go:16-92` | `(c *Config) SetEndpointAPIKey(vendor, endpoint, apiKey string, vendorScoped bool) error` | **No Save.** Writes `keys.env` + `os.Setenv` immediately (`:66-71`); `markVendorEdited` (`:90`) | `"config is nil"`; `"vendor %q is not configured"`; `"endpoint %q is not configured for vendor %q"`; `"persisting API key for %s/%s: %w"` | Plaintext → env var `preferredVendorAPIKeyEnvVar(vendor)` (vendor scope, `api_keys.go:203-208`, e.g. `OPENAI_API_KEY`) or `preferredEndpointAPIKeyEnvVar(vendor, endpoint)` (`:214-216`, `VENDOR_ENDPOINT_API_KEY`); YAML gets `api_key: ${NAME}` (`:77-89`). A `${VAR}` input is stored verbatim (`:36-57`). **Empty string = clear**: vendor scope → `clearAPIKeyRefEnv(vc.APIKey)` + `syncVendorKeyEnv(vendor, "")` (`:38-41`); endpoint scope → `clearAPIKeyRefEnv(ep.APIKey)` (`:49-51`). Vendor scope also writes the sibling `<VENDOR>_DEFAULT_API_KEY` (`syncVendorKeyEnv` `:94-117`). |
| `SetVendorAPIKey` `:128-161` | `(vendor, apiKey string) error` | No Save; keys.env immediate | `"vendor %q not found"` | Empty → clear (`:140-144`); env name `preferredEndpointAPIKeyEnvVar(vendor,"default")` (`:148`) + sibling; `vc.APIKey = "${…}"` (`:156`). |
| `UpsertVendorEndpoint` `:163-184` | `(vendor, endpoint string) (changed bool)` | No Save (caller `agentruntime.SyncVendorEndpointToGlobal` saves globally, `model_switch.go:183-190`) | none | creates a skeleton vendor/endpoint with empty config |
| `AddEndpoint` `internal/config/config_vendor.go:458-521` | `(vendor, endpointName, protocol, baseURL, apiKey string) error` | No Save; keys.env immediate when a plaintext key is given (`:488-497`); `markVendorEdited` (`:519`) | `"config is nil"`; `"vendor %q is not configured"`; `"endpoint name cannot be empty"`; `"persisting API key…"` | Creates or **merges** into an existing endpoint: protocol/baseURL overwritten only when non-empty, APIKey only when non-empty (`:505-516`); protocol defaults `"openai"` only for a new endpoint (`:474-476`); **baseURL is not validated** (may be empty → later `"has no base_url configured"`, `:138-140`). |
| `AddVendor` `:573-608` | `(name, displayName, apiKey string) error` | No Save; keys.env immediate (`:592-603`) | `"vendor name cannot be empty"`; `"vendor %q already exists"` | Key → `<NAME>_DEFAULT_API_KEY` + sibling; `vc.APIKey="${…}"`. |
| `SetEndpointModels` `:308-328` | `(vendor, endpoint string, models []string) error` | No Save | vendor/endpoint not configured | **Replaces** `ep.Models` with `unique(models + SelectedModel)` (`:320`); manual models outside the list are dropped unless selected; `normalizeActiveModel()` when it is the active endpoint (`:323-325`). |
| `SetEndpointModelLimits` `:654-672` | `(vendor, endpoint string, contextWindow, maxTokens int) error` | **Saves itself**: `c.SaveScoped("global")` (`:671`) — a double write if the caller saves again, and it writes the global file even from instance scope | vendor/endpoint not configured | n/a |
| `RemoveEndpoint` `:523-571` | `(vendor, endpoint string) error` | No Save | `"endpoint %q does not exist under vendor %q"` | **Leaves `<VENDOR>_<ENDPOINT>_API_KEY` orphaned in keys.env** — clear it first. Re-points `c.Endpoint` (and vendor) when the active one is removed (`:537-568`). |
| `RemoveVendor` `:610-652` | `(name string) error` | No Save | `"vendor %q not found"` | Clears the vendor's keys.env entries (`:618-621`); re-points the selection (`:624-649`). |

### 2.3 Where secrets live, precedence, persistence rules

- **keys.env**: `KeysEnvPath()` = `<ConfigDir()>/keys.env` (`api_keys.go:364-369`).
  Format (`writeKeysEnvTo` `:482-532`): header `# Managed by ggcode — DO NOT
  EDIT manually.` / `# Use ggcode config to change API keys.`, then sorted
  `export NAME='value'` lines; atomic write, mode 0600, under a file lock;
  `removeKeysEnv` `:426-480` rewrites without the named entries. Loaded into the
  process env at startup (`LoadKeysEnv` `:373-379`, a real env var wins).
- **YAML**: vendors live in `<configDir>/vendors.yaml` (`external_files.go:17-19`,
  written by `SaveVendors` `:119-150` via `saveExternalSections` `:98-117`
  inside `Save()` `config_save.go:20-153`); the main `ggcode.yaml` keeps the
  `vendor/endpoint/model` selection. After the setters the YAML holds only
  `api_key: ${VAR}`; `Save()` also migrates any plaintext key out of the files
  (`:131-144`).
- **Snapshot rule**: `Save()` writes a vendor to `vendors.yaml` only if it was
  marked edited this session (`markVendorEdited` `:217-232`,
  `vendorsForGlobalSave` `:166-215`). Direct map writes are dropped unless a
  setter touched the vendor; in `instance` scope `markVendorEdited` is a no-op
  (`:225-227`) — `SaveScoped(scope)` `instance.go:453-461` routes to
  `SaveInstance`. Write vendor definitions with `cfg.SaveScoped("global")`
  (precedent `SyncVendorEndpointToGlobal`), never the shell's instance scope.
- **Vendor-scoped vs endpoint-scoped precedence**
  (`resolveEffectiveAPIKeyRef` `config_keys.go:186-209`, applied at
  `config_vendor.go:48-50` then `ExpandEnv`): the endpoint key wins when it is
  non-empty **and** either not a `${REF}` or the ref expands; an endpoint
  `${REF}` whose env is unset falls back to the vendor key. Because a vendor
  key also owns `<VENDOR>_DEFAULT_API_KEY` (`:94-117`), editing the vendor key
  changes the "default" endpoint's key.
- **Key status without exposing the value**: `key :=
  util.FirstNonEmpty(ep.APIKey, vc.APIKey)`; `"missing"` when
  `!providerHasUsableAPIKey(config.ExpandEnv(key))` (legacy
  `@850ae9aea:provider_panel.go:1337-1343`; the provider package has the same
  helper unexported, `model_discovery.go:280-286`); `"vendor key"` when
  `ep.APIKey == "" && vc.APIKey != ""`; `"oauth"` when `ep.AuthType ==
  "oauth"`. The env var **name** to show: `PreferredAPIKeyEnvVar(vendor,
  endpoint, vc.APIKey, ep.APIKey)` (`api_keys.go:232-240`). tui2's picker
  computes a weaker status (`cmd/ggcode/tui2_open.go:2116-2130`: a present
  `${VAR}` counts as ready even when unset) — reuse the stricter check.
- **`agentruntime.ApplyProviderToAgent`** `internal/agentruntime/model_switch.go:101-123`
  → `agent.SetProvider` under `a.mu` (`internal/agent/agent.go:880-896`);
  `Provider()` reads under the same lock (`:897-901`), so an in-flight turn's
  next request sees the swap.

### 2.4 Discovery (`internal/provider/model_discovery.go`)

- `DiscoverModels(ctx, resolved *config.ResolvedEndpoint) ([]string, error)`
  `:50-52`; `ForceDiscoverModels(…)` `:54-56` (invalidates the cache entry
  `:74-76`). **Use Force after a key change** — the cache lives 6 h
  (`modelDiscoveryCacheTTL` `:33`) in `<ConfigDir>/model_discovery_cache.json`
  (`:482-484`), keyed by host/vendor/path (`:321-338`), and is returned before
  any network call (`:77-80`).
- Errors (`:58-105`): `"resolved endpoint is nil"`, `endpoint %q has no API key
  configured` (skipped for local base URLs `localhost|127.0.0.1|::1`,
  `:299-319`), `endpoint %q has no base URL configured`, `protocol %q does not
  support model discovery` (only `openai|openai-responses|anthropic|gemini|copilot`),
  per candidate `GET <url>: …` / `GET <url>: status <code>: <body ≤512>` /
  `decode <url>: …` / `GET <url>: no model IDs returned`, joined with `"; "`;
  `no models returned by %q`; all passed through `redactAPIKey` (`:288-297`,
  replaces the resolved key with `[REDACTED]`).
- Endpoints hit (`modelDiscoveryCandidates` `:237-269`): `<base>/models`, plus
  `<base>/v1/models` when the base path does not end in `/v1`; gemini
  `v1beta/models`, `v1/models`, `models`. Auth (`:115-137`): anthropic
  `x-api-key` + `anthropic-version: 2023-06-01`; gemini `x-goog-api-key`
  header + `pageSize=1000` (paginated `:171-206`, `models/` prefix stripped
  `:219-221`); copilot `Authorization: Bearer` + `User-Agent: ggcode`; openai
  `Authorization: Bearer` when a usable key exists. Response `data[]` or
  `models[]` with `id` / `name` (`:22-31`, `:208-230`).

### 2.5 Reaching the live agent

- `agentruntime.ResolveCurrentSelection(cfg) (*ResolvedEndpoint, provider.Provider, error)`
  `model_switch.go:14-19` → `ResolveSelection` `:26-50` (fresh provider every
  call + fallback wrapper; errors `"no api key configured for vendor %q
  endpoint %q"` / `"no login configured…"`). `ApplyProviderToAgent(ag, prov,
  resolved)` `:101-123` (provider, limits, vision, probe key, session id).
- The one switch path in the tui2 host is `applyModelSwitch`
  `cmd/ggcode/tui2_open.go:574-607`: `SetActiveSelection` →
  `ResolveCurrentSelection` → `ApplyProviderToAgent` → `cfg.Save()` → session
  meta (`cur.Vendor/Endpoint/Model`, `AppendMetaToDisk`) → `sh.SetSessions` →
  `sh.RefreshUsage()`; wired as `OnModelSwitch` (`:1525`) and shared with the IM
  `/provider`, `/model` commands (`:572-573`). A key change must do the same
  re-resolve + `ApplyProviderToAgent` (legacy `ensureProviderSync`
  `@850ae9aea:commands_slash_admin.go:621-640`).
- Session-scoped selection: `applySessionProvider(ag, cfg, ses)`
  `tui2_open.go:2192-2220` re-resolves with `ResolveSelection(cfg, ses.Vendor,
  ses.Endpoint, ses.Model)` when the session differs from `cfg`; called at
  startup (`:476-479`), on session select (`:717-719`) and after branch
  (`tui2_branches.go:122`). `activateTUISession` `:2247-2292` is the hook every
  session change goes through. **A key change on the active session's endpoint
  must re-apply for the session's selection, not blindly `cfg.Vendor`.**
- Caches to refresh after a save: `s.modelOptions` is a snapshot taken in
  `New()` (`internal/tui2/shell.go:742`) and read by the picker / dropdown /
  onboarding (`model_picker.go:219-255`, `dropdown.go:179-220`,
  `onboarding.go:21`) — new vendors/models are invisible until the host re-sets
  it (no `SetModelOptions` exists today); the discovery cache (6 h);
  `backend.Info()` / session meta (`sh.RefreshUsage()`).

### 2.6 Redaction + masked input helpers (tui2)

- `Shell.userFacingError(err)` `internal/tui2/turn_error.go:12-26` →
  `provider.UserFacingErrorLang(err, "zh-CN"|"en")`
  (`internal/provider/user_error.go:23`; raw fallback `sanitizeRawError`
  `:288-293` = `blindSpotSecretRe` then `security.RedactForDisplay`). Used for
  transcript errors (`shell.go:3960`) and inbox details (`inbox.go:482`).
  `security.RedactForDisplay(content)` `internal/security/display_redact.go:62-96`
  masks key-shaped values (`sk-…`, `sk-ant-…`, `ghp_…`, `api_key=…`, JWTs…).
- `s.toast(msg, fg)` `shell.go:2515-2526`, `s.appendEntry` `:1705-1715` and
  `s.SetStatus` `:1868-1880` do **not** redact; `SetStatus` translates whole
  strings via `trUI` (`:1876`), `toast` / `appendEntry` do not translate at
  all. `openListPanel` translates only `Title`, `ListTitle`, `Placeholder` and
  action labels (`list_panel.go:105-113`).
- Masked input: `widgets.InputOptions{Mask: '•'}` — `im_form.go:229-241`
  (`input(id, value, placeholder string, secret bool)`), `onboard_wizard.go:625-642`
  (`addInput(..., mask bool)` sets `in.Mask = '\u2022'`). "Leave blank to keep"
  semantics: an existing secret renders with `value=""` and placeholder
  `"•••• (leave blank to keep current)"` (`im_form.go:259-263`, `:289-302`); on
  save a blank secret keeps the original (`:446-450`, `:467-475`, `:481-483`);
  a row the user just added keeps its typed value (`:285-289`; tests
  `im_form_added_rows_test.go:86-141`). Wizard copy: "Paste the API key. Leave
  empty to keep the existing key or environment variable." / “粘贴 API Key；留空则保留现有 Key 或环境变量。"
  (`onboard_wizard.go:240`), summary `"(unchanged)"/"（保持不变）"` vs
  `"(new key)"/"（新 Key）"` (`:566-572`). Clearing a key is therefore a
  separate, explicit action (legacy blank = clear, `provider_panel.go:714-721`).

---

## 3. tui2 surfaces to reuse

### 3.1 List panel framework (the page body)

`openListPanel(cfg listPanelConfig) *listPanelState` — `internal/tui2/list_panel.go:95`;
config `:24-60` (`ID, Title, ListTitle, Placeholder, InitialQuery, SelectedID,
Width, Items func(query) []widgets.SelectItem, Detail / DetailMarkdown /
DetailBuilder, Poll, PollInterval, Hint func(count) string, OnSelect, OnKey,
OnClose, Actions []listPanelAction, FillList, LeftWidth`); state `:63-91` with
`selected() (widgets.SelectItem, bool)` `:586`, `refresh(keepSel bool)` `:568`,
`refreshLive()` `:577`, `selectByID(id)` `:460`, `applyFilter(q, keepSel)`
`:424`, `query()` `:593`, `close()` `:600`, `updateDetail()` `:509`,
`syncActions()` `:478`. Two-pane dialog at 88 % height (`:140-158`), filter input
(`:180-195`), footer hint + clickable action buttons (`:296-327`).

Reference users: `/mcp` `mcp_panel.go:71-200` (status precedence `:13-41`:
disabled → **`OAuthRequired || Pending` = "auth required"** `:18` → connected →
error → raw status; key handling with the "not while the filter is focused"
guard `:141-153`; live `Poll` `:182-193`), `/config` `stats_panel.go:73-135`
(`e` opens the edit form `:130-134`), onboarding `onboarding.go:12-80`, hub
`goal_inspector.go:108-146`. `compactOneLine(s, max)` `mcp_panel.go:58-68`.

Entry guard everywhere: `if s.xPanel != nil || s.approval != nil ||
s.liveTopLayer() != nil { return }` (`mcp_panel.go:72`; `liveTopLayer`
`shell.go:1579-1585`).

### 3.2 Form skeleton (edit dialogs)

`OpenSettingsForm` `settings_form.go:26-111`: state struct `:15-23`;
availability check on `opts.SettingsProvider/OnSettingsSave` `:30-34`; parent
panel close + reopen via `s.ui(func(){ s.OpenConfig() })` `:35-48`;
`widgets.NewDialog(DialogOptions{ID, Title: s.trUI(...), Width, Style,
BorderStyle, OnClose: cleanup})` `:49-52`; `errText` (`th.Danger`, height 1)
`:55-58`; `label(id,text)` and `input(id,value,placeholder)` closures `:59-72`;
footer hint + Save/Cancel buttons `:83-91`; ctrl+s intercept by wrapping
`dlg.Root.KeyFunc` `:92-102`; `route.Route{Kind: route.Dialog, ID}` +
`s.nav.Bind/Push` `:105-110`. Save path `saveSettingsForm` `:113-171`: clear
error → per-field validate with `errText.SetText` + `s.app.Focus(field.Node)`
→ `OnSettingsSave` → `compactOneLine(err.Error(), 120)` → close →
`s.toast("Settings saved", Success)` + `SetStatus`. Variants: `mcp_form.go:29-146`
(`ScrollBody: true`, `Card.Height 92 %`, textarea closure `:105-113`);
`im_form.go` adds `imFieldSpec{Key, Label, Placeholder, Hint, Secret, Required,
Validate}` (`im_platforms.go:9-17`) and masked inputs (`:229-241`). Note the
settings/mcp form labels and `Save`/`Cancel` are not wrapped in `trUI` (only
titles are) — wrap everything in the new page.

### 3.3 Model picker (`/model`)

`ModelOption` `backend.go:14-30` (`Vendor, Endpoint, Model, VendorName,
EndpointName, KeyStatus, KeyMissing, LoginBased, LoginNeeded`); built once by the
host `openTUIModelOptions(cfg)` `cmd/ggcode/tui2_open.go:2072-2158` (models =
`ep.Models + SelectedModel + DefaultModel [+ cfg.Model if active]`, key status
`:2116-2141`); `OpenModelPicker` `model_picker.go:108-211`; `filterModels`
`:213-244`; `switchModel` `:353-386` (KeyMissing toast → LoginNeeded login →
`OnModelSwitch` → toast `"applies from the next request"` while running);
`startVendorLogin` `:392-441` is the background pattern: `safego.Go(...)` +
`s.ui(func(){...})`. KeyStatus strings are translated via `s.trUI(o.KeyStatus)`
(`:63-68`); zh entries `"key ready"→"密钥就绪"`, `"key missing"→"密钥缺失"`,
`"oauth"→"OAuth 登录"`, `"logged in"`, `"not logged in: enter to log in"`
(`i18n.go:276-280`). A discovered model becomes pickable only after the host
recomputes `ModelOptions` (see §2.5) — add `func (s *Shell)
SetModelOptions([]ModelOption)` (assign `s.modelOptions`, re-run
`s.filterModels` if the picker is open, refresh the dropdown).

### 3.4 Options / callback pattern (shell stays config-agnostic)

`internal/tui2` imports `internal/config` only for `config.StatusLineConfig`
(`shell.go:19`), `config.ConfigDir()` (`backend_agent.go:535`) and the
standalone onboard wizard (`onboard_wizard.go:14`); panels read data only
through `Options` callbacks (`shell.go:91-274`): `ConfigProvider func()
[]SettingInfo` `:118` (rule: "Secrets must never be included by providers",
`backend.go:117-118`; host impl `cmd/ggcode/tui2_settings.go:20-22`),
`MCPConfigProvider/OnMCPSave` `:246-247`, `IMConfigProvider/OnIMSave/OnIMDelete…`
`:248-256`, `SettingsProvider/OnSettingsSave` `:264-265`, `OnModelSwitch`
`:186`, `OnVendorLogin/Logout` `:187-188` (`VendorLoginFunc` `backend.go:36-40`;
host only supports DevEco, `tui2_open.go:1528-1544`), `ModelOptions []ModelOption`
`:189`. Host wiring lives in the `tui2.Options{…}` literal
`tui2_open.go:628-1560` (`ConfigProvider` `:766`, `SettingsProvider/OnSettingsSave`
`:779-800`, `OnModelSwitch` `:1525`); the IM save implementation is the closest
end-to-end template (`cmd/ggcode/tui2_im_save.go:47-80`: config mutation →
runtime restart → error surfacing).

New fields a `/connect` page needs (names follow the house style):

```go
// internal/tui2/shell.go (Options)
ConnectProvider   func() []ConnectInfo                                   // read-only, never secrets
OnConnectSave     func(original string, in ConnectConfigInfo) error     // add/edit vendor|endpoint|key|models|limits
OnConnectDelete   func(kind, vendor, endpoint string) error             // "vendor" | "endpoint"
OnConnectDiscover func(vendor, endpoint string) ([]string, error)       // ForceDiscoverModels, run off the UI thread
OnConnectLogin    func(vendor string, onOpen func(url string, openErr error)) (string, error) // reuse VendorLoginFunc if desired
```

Activation reuses `OnModelSwitch`. Data shapes to add in `backend.go` next to
`ModelOption`:

```go
type ConnectInfo struct {
    Vendor, VendorName, Endpoint, EndpointName string
    Protocol, BaseURL, AuthType string
    KeyStatus string   // "key ready" | "key missing" | "vendor key" | "oauth" | "connected" | "not connected" (trUI'd by the shell)
    KeyEnvVar string   // e.g. OPENAI_API_KEY (name only)
    Models []string; ContextWindow, MaxTokens int; Active bool; SupportsDiscovery bool
}
type ConnectConfigInfo struct {
    Vendor, Endpoint, Protocol, BaseURL, APIKey string // APIKey "" = keep; ClearKey bool = remove
    Models []string; ContextWindow, MaxTokens int; SetModels, SetLimits bool
}
```

---

## 4. Exact registration points

| What | Where | Change |
|---|---|---|
| Dispatch | `internal/tui2/slash.go:60-61` `case "/model", "/models", "/provider": s.OpenModelPicker()` | Split: `case "/model", "/models": s.OpenModelPicker()`; add `case "/connect", "/providers", "/endpoints", "/provider": s.OpenConnect()` (keep `/provider` as the legacy name → the new page; `/keys` at `:38-39` is the keybindings panel, confirmed). |
| Completion | `internal/tui2/slash_complete.go:19-105` (`slashCommandSpecs`) | Insert `{"/connect", "Manage vendors, endpoints, API keys and discovered models"}` right after `/model` (`:22`); aliases are accepted but not listed (comment `:17-18`). |
| Help (en) | `internal/tui2/help.go:86` (`helpText` `- **/model** — switch model`) | Add `- **/connect** — vendors, endpoints, API keys and models (/providers, /endpoints)`; language chosen by `helpDocumentFor(s.language)` (`help_zh.go:105`, used at `help.go:189`). |
| Help (zh) | `internal/tui2/help_zh.go:79` | Add `- **/connect** — 管理服务商、端点、API Key 与模型（/providers、/endpoints）`. |
| Hub list | `internal/tui2/goal_inspector.go:85-107` `entries` **and** the duplicated table in `openInspectorEntry` `:154-176` | Add `{"connect", "Connections", "Vendors, endpoints, API keys and models", s.OpenConnect}` to both. |
| Hub count test | `internal/tui2/goal_inspector_test.go:34` `waitText(t, app, sim, "Panels (21)")` | Bump to `"Panels (22)"`. |
| i18n | `internal/tui2/i18n.go:6` `zhUIStrings` (keyed by English source; `trUI` whole-string match `:691-705`) | Add every fixed label/hint/status of the page; copy the zh test shape from `im_panel_output_mode_test.go:128-162` (assert `sh.trUI(key) != key` for each key, plus toast/status text read from the shell). |
| Host wiring | `cmd/ggcode/tui2_open.go` `tui2.Options{…}` (`:628-1560`) | Add the five callbacks; implement in a new `cmd/ggcode/tui2_connect.go` (mirrors `tui2_settings.go` / `tui2_im_save.go`), and after any structural save call `sh.SetModelOptions(openTUIModelOptions(cfg))` (`:2072`). |
| IM allowlist | `internal/im/slash_extended.go:33-75` | **Do not add** `/connect`: IM-issued commands fall through to the TUI-only response (#6181); a key-entry page must never be reachable from a chat channel. Keep IM `/provider` = switch (`:45-61`). |

---

## 5. Hazards

1. **Secret leakage via labels/detail/toasts/errors.** `ep.APIKey`/`vc.APIKey`
   are usually `${VAR}` but can be plaintext (hand-edited YAML; migration can
   fail, `config_save.go:131-144`). Never render them; `ConnectInfo` carries
   status strings only. `toast`/`appendEntry`/`SetStatus` do not redact or
   translate (`shell.go:2515`, `:1705`, `:1868-1880`); discovery/save errors must
   go through `s.userFacingError(err)` (`turn_error.go:12-26`) or
   `security.RedactForDisplay` before display. Never write the typed key into an
   `Entry` (legacy `/config set apikey` did, `@850ae9aea:commands_slash_admin.go:427`).
   Input: `Mask:'•'`, never pre-fill a secret, placeholder `"•••• (leave blank to keep current)"`,
   and a dedicated **Clear key** action (blank = keep). `resolved.APIKey` from
   `ResolveEndpointSelection` is the expanded secret (`config_vendor.go:48-50`) —
   keep it inside the host callback.
2. **Provider/model caching.** `s.modelOptions` snapshot (`shell.go:742`) →
   re-set after saves; 6 h discovery cache (`model_discovery.go:33`) →
   `ForceDiscoverModels` after a key change; `agent.provider` swap is safe under
   `a.mu` (`agent.go:880-901`) but the session-scoped provider
   (`applySessionProvider` `tui2_open.go:2192-2220`) may differ from `cfg` —
   re-apply for the **session's** selection when the active session uses another
   vendor/endpoint.
3. **Vendor-scoped precedence.** Endpoint key wins when resolvable; an
   unresolvable endpoint `${REF}` falls back to the vendor key
   (`config_keys.go:186-209`); a vendor key also owns `<VENDOR>_DEFAULT_API_KEY`
   (`:94-117`). Show the "vendor key" status and the env var *name*
   (`PreferredAPIKeyEnvVar`, `api_keys.go:232-240`) in the detail pane so the
   user understands which key is in effect.
4. **keys.env write timing.** Setters write `keys.env` and
   `os.Setenv`/`Unsetenv` immediately (`config_keys.go:66-71`, `:119-126`),
   before `Save()`. On **clear**, the env is gone before the YAML `${VAR}` is
   removed — a failed Save leaves a dangling reference and the running process
   already lost the variable. Order: structural change (`AddVendor`/`AddEndpoint`)
   → `SaveScoped("global")` → key set/clear → `Save()`; on a failed save after a
   clear, re-set the previous key or surface a loud error (legacy rolled back
   only the vendor/endpoint, `@850ae9aea:provider_panel.go:1059-1073`).
5. **`markVendorEdited` scope.** Direct map writes are dropped unless a setter
   marked the vendor, and instance scope never marks (`config_save.go:217-232`).
   Use the setters + `SaveScoped("global")` for vendor definitions;
   `SetEndpointModelLimits` saves globally on its own (`config_vendor.go:671`).
6. **`SetEndpointModels` replaces the list** with discovered + selected
   (`:320`) — merge the existing list first if manual models must survive
   (legacy merged, `@850ae9aea:model_panel.go:274-279`).
7. **`RemoveEndpoint` orphans `<VENDOR>_<ENDPOINT>_API_KEY`** in keys.env
   (`:523-571`); `RemoveVendor` deletes the vendor's entries (`:618-621`). Both
   need a confirmation step; clear the endpoint key first.
8. **No base-URL/protocol validation in `AddEndpoint`** (`:474-481`) → validate
   `http(s)://…` and a protocol from
   `openai|openai-responses|anthropic|gemini|copilot|ollama` in the form before
   saving.
9. **Alias collision / vocabulary.** Local `/provider` currently opens the model
   picker (`slash.go:60-61`); IM `/provider` is a remote switch
   (`slash_extended.go:45-61`). Moving the local alias must keep `/model`,
   `/models` on the picker and leave the IM registry untouched; check
   `slash_test.go` / `dropdown_test.go` for pins on `/provider`. `/providers`
   is a **UI alias only**: the config vocabulary stays `vendor` / `endpoint` /
   `model` / `vendors`, and the host resolves once through
   `config.ResolveEndpointSelection` instead of re-deriving vendor logic
   (`AGENTS.md:125-126`).
10. **Running turn.** Switching the active selection mid-run is allowed (toast
    "applies from the next request", `model_picker.go:378-383`); deleting the
    endpoint the running session uses is not — refuse with a toast and point to
    `/model` first.
11. **OAuth/login vendors.** Copilot / Anthropic-OAuth / DevEco have no editable
    key; status comes from the auth store (legacy `providerCredentialStatus`
    `@850ae9aea:provider_panel.go:1407-1432`); tui2 only wires login for DevEco
    (`tui2_open.go:1528-1544`) — render "run `ggcode login …`" hints instead of
    dead buttons.
12. **i18n mechanics.** `SetStatus` translates whole strings only
    (`shell.go:1876`); build statuses/toasts from `trUI`'d parts;
    `Hint`/`Detail`/item labels are not translated by `openListPanel`
    (`:105-113`) — wrap them; the hub test and the zh coverage test pin the
    strings.

---

## 6. Recommended minimal page design

Consistent with `/mcp` (list) + `/mcp` form (edit), with the legacy `/provider`
semantics:

`OpenConnect()` → `openListPanel(listPanelConfig{ID: "connect.panel", Title:
"Connections" / "连接", ListTitle: "Endpoints" / "端点", Placeholder: "Filter
vendors, endpoints or models…", Width: 96, LeftWidth: 46%})`:

- Rows: one per endpoint across vendors (a vendor with zero endpoints gets a
  `(no endpoint)` row). `Label = vendor / endpoint` with a state glyph: `●` key
  ready / connected, `○` key missing / not connected, `✗` last error.
  `Description = protocol · <trUI(KeyStatus)> · N models · (current)`.
- Filter haystack: vendor, display name, endpoint, protocol, base URL, models.
- Detail (Markdown): `Vendor`, `Endpoint`, `Protocol`, `Base URL`, `Auth:
  <status> · env <NAME>`, `Models: N configured (first 8…)`, `Limits:
  context_window / max_tokens (0 = relay default)`, `Active:
  vendor/endpoint/model`.
- Keys (only when the filter is not focused, guard `mcp_panel.go:142`): `enter`
  activate (→ `OnModelSwitch(vendor, endpoint, SelectedModel || DefaultModel)`),
  `k` edit endpoint key, `K` edit vendor key, `b` edit base URL/protocol, `m`
  models (sub-list with toggle + "replace with discovered"), `r` refresh
  (`OnConnectDiscover` in `safego.Go`, spinner status, result merged into
  `Models`), `n` new vendor, `e` new endpoint under the selected vendor, `d`
  delete endpoint (confirm), `D` delete vendor (confirm), esc close. Footer
  buttons: `New vendor`, `New endpoint`, `Edit key`, `Discover models`.
- `Poll` not needed; call `pl.refresh(true)` after every host callback.

`OpenConnectForm(mode)` (one dialog, fields per mode; copy `settings_form.go:26-111`
+ `im_form.go:229-241`): `ModeVendor` = display name + key; `ModeEndpoint` =
name, protocol (typed select over the legacy list), base URL, key, context
window, max tokens; key field `Mask:'•'`, placeholder `"•••• (leave blank to keep current)"`,
`Clear key` toggle button, `ctrl+s` save, `esc` cancel, error line `th.Danger`,
labels through `s.trUI`. New-vendor wizard (S5#38/S5#39 "按需"): reuse the same
dialog with the five legacy fields (vendor → endpoint → protocol → base URL →
key) in one form rather than five prompts.

Host (`cmd/ggcode/tui2_connect.go`): build `ConnectInfo` from `cfg.Vendors` with
the legacy status logic (`ExpandEnv` + usable check, vendor/endpoint precedence,
`AuthType`, `PreferredAPIKeyEnvVar`); save = validate →
`AddVendor`/`AddEndpoint`/`SetEndpointAPIKey`/`SetEndpointModels`/`SetEndpointModelLimits`
→ `cfg.SaveScoped("global")` → if the active selection's key/URL changed:
`ResolveCurrentSelection` + `ApplyProviderToAgent` + session-meta update +
`sh.RefreshUsage()` (factor `applyModelSwitch`'s tail, `tui2_open.go:581-605`,
into a helper) → `sh.SetModelOptions(openTUIModelOptions(cfg))` → return errors
already compacted; never include the key in any returned string.

### Real-path harness recipe (D)

1. In-process UI (primary): `newSim`/`startRun`/`waitText`/`typeAndEnter`/`waitForUI`/`uiEval`
   (`internal/tui2/shell_test.go:18-27`, `:326-353`, `:374-399`, `:454`,
   `:355-367`) with `fakeBackend` (`:45`) and recording callbacks; assert
   `/connect` opens, the `k` form masks (`in.Mask == '•'`), blank keeps, errors
   land in `errText`, toasts are zh under `Language: "zh"` (template
   `im_panel_output_mode_test.go:128-162`).
2. Fake OpenAI-compatible vendor: `httptest.NewServer` serving `GET /v1/models`
   → `{"data":[{"id":"model-a"},{"id":"model-b"}]}` (shape from
   `internal/provider/model_discovery_test.go:17-44`) and `POST
   /v1/chat/completions` streaming `data: {...}\n\n` … `data: [DONE]` (SSE shapes
   in `internal/provider/openai_*_test.go`); record the `Authorization` header
   to prove the new key is used.
3. Real config path in a test: `t.Setenv("HOME", t.TempDir())` (→
   `ConfigDir()/keys.env`, `api_keys.go:364-369`), `config.Load`, `AddVendor` +
   `AddEndpoint(..., server.URL+"/v1", "test-key")`, `SaveScoped("global")`;
   assert `keys.env` has `export <VENDOR>_DEFAULT_API_KEY='test-key'`,
   `vendors.yaml` has `api_key: ${…}`; `ForceDiscoverModels` returns the fake
   list; `ResolveCurrentSelection` → `ApplyProviderToAgent` on a real
   `agent.New` and run one turn against the SSE fake.
4. Built binary + pty (secret-echo check): `go build -tags goolm ./cmd/ggcode`;
   re-exec child pattern with `github.com/creack/pty/v2`
   (`cmd/ggcode/plain_onboard_pty_test.go:14`, `:24-29`, `:54-81`, `:83-120`),
   `HOME=$tmp`, `TERM=xterm-256color`, a config pointing at the fake server; type
   `/connect`, enter the key, assert the transcript never contains the key and
   `keys.env` does. `cmd/e2e_test` (`//go:build integration_local`, real LLM
   env, `cmd/e2e_test/worktree_llm_e2e_test.go:1`, `:16-18`) and `scripts/eval`
   (`scripts/eval/llm_client.py:25-32`, real endpoints) are not fake-vendor
   harnesses.

---

## 7. Implementation order (each step independently verifiable)

1. **Contracts.** Add `ConnectInfo` / `ConnectConfigInfo` next to `ModelOption`
   in `internal/tui2/backend.go:12-30` and the five `Options` fields
   (`ConnectProvider`, `OnConnectSave`, `OnConnectDelete`, `OnConnectDiscover`,
   `OnConnectLogin`) in `internal/tui2/shell.go:186-189` (model block) with doc
   comments in the house style. Verify: `go build -tags goolm ./...` (nothing
   calls them yet; the `goolm` tag is mandatory for every build/test/vet,
   `AGENTS.md:12`).
2. **List panel.** `internal/tui2/connect_panel.go`: `OpenConnect()` via
   `openListPanel` (`list_panel.go:95`) with the row/detail/hint design of §6,
   reading `s.opts.ConnectProvider()`; guard like `mcp_panel.go:72`; nil-provider
   fallback = system entry + status (`mcp_panel.go:75-79`). Verify: new sim test
   `connect_panel_test.go` types `/connect` and `waitText`s the title and one row
   (helpers `shell_test.go:18-27`, `:326-399`, `:454`). House test style:
   table-driven `{name, want}` structs without `t.Run`, `got != want` messages
   (`AGENTS.md:138-140`).
3. **Form.** `OpenConnectForm(mode)` copying `settings_form.go:26-111` and the
   masked `input(..., secret)` closure from `im_form.go:229-241`; blank-keeps
   semantics `im_form.go:446-450`; explicit Clear-key toggle. Verify: test
   asserts the key input has `Mask == '•'`, an empty value with an existing key
   sends `APIKey == ""` (keep), Clear sends `ClearKey == true`, validation errors
   land in `errText`, ctrl+s saves, esc cancels.
4. **Registration.** Split `slash.go:60-61` and add the `/connect` case; add the
   spec after `slash_complete.go:22`; help lines at `help.go:86` and
   `help_zh.go:79`; hub entries in `goal_inspector.go:85-107` **and**
   `:154-176`; bump `goal_inspector_test.go:34` to `"Panels (22)"`; add every
   page string to `i18n.go:6` `zhUIStrings` and a `TestConnectPanelZh` modelled
   on `im_panel_output_mode_test.go:128-162`. Verify:
   `go test -tags goolm ./internal/tui2 -run 'Connect|GoalDialog|Slash|Help'`.
5. **Picker refresh.** Add `func (s *Shell) SetModelOptions(opts []ModelOption)`
   (assign `s.modelOptions` — `shell.go:742` field — refresh the open picker via
   `filterModels` `model_picker.go:213` and the dropdown `dropdown.go:179`);
   call it at the end of every successful `OnConnectSave`/`OnConnectDelete`.
   Verify: test saves a new model through the callback, opens `/model`, finds it.
6. **Host callbacks.** `cmd/ggcode/tui2_connect.go`: `openTUIConnectInfos(cfg)`
   (status via `ExpandEnv` + usable check, precedence `config_keys.go:186-209`,
   env name `api_keys.go:232-240`); save with the ordering of hazard 4
   (`AddVendor`/`AddEndpoint` → `SaveScoped("global")` → `SetEndpointAPIKey` →
   `Save()`), merge models before `SetEndpointModels` (hazard 6), clear the
   endpoint key before `RemoveEndpoint` (hazard 7), re-apply the provider for
   the session's selection (`tui2_open.go:2192-2220`) when the active endpoint
   changed, `sh.RefreshUsage()`; wire the five fields in the `tui2.Options{…}`
   literal (`tui2_open.go:628-1560`). Errors pass through
   `security.RedactForDisplay` before returning. Verify: unit test with a
   `config.Config` built in a temp HOME — vendors.yaml contains `${…}` and never
   the plaintext key; keys.env contains it.
7. **Real path.** (a) httptest fake vendor test (recipe D.2 + D.3) in
   `cmd/ggcode`: `ForceDiscoverModels` returns the fake list, a turn streams from
   the SSE handler, the `Authorization` header carries the key set through
   `OnConnectSave`; (b) pty secret-echo test modelled on
   `plain_onboard_pty_test.go:83-120`: the typed key is absent from the pty
   transcript and present in keys.env.
8. **Full verification.** `go build -tags goolm ./...` and
   `go test -tags goolm ./internal/tui2/... ./internal/config/... ./cmd/ggcode/...`
   under the shared-machine memory setting `GOMEMLIMIT=2GiB GOGC=50 -p 1
   -parallel 1` (`AGENTS.md:46-48`; `make test` applies it), then `make
   verify-ci` (the gate, `AGENTS.md:22`). Confirm `goal_inspector_test.go:34`
   passes with `"Panels (22)"` and the new zh coverage test is green.
