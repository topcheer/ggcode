# opentui TUI parity audit (M14)

Generated 2026-12-15 from the live source trees. This is the acceptance
ledger for the replacement goal: every row must end in `done`,
`superseded-by`, or `dropped` with evidence. A row is not closed by a
milestone being marked done.

## Method

```sh
# legacy command surface: switch cases + completion.SlashCommands
grep -RohE 'case "[^"]+"' internal/tui/*.go | sort -u
# plus completion.go var SlashCommands

# tui2 command surface
grep -RohE 'case "/?[a-z-]+"' internal/tui2 --include='*.go' | sort -u

# panel surface
ls internal/tui/*panel*.go internal/tui/*view*.go
# tui2 registry: internal/tui2/goal_inspector.go OpenInspector entries
```

Counts: legacy 112 commands, tui2 88 commands,
46 legacy commands absent from tui2, 22 tui2-only
commands. Platform aliases are counted separately because a user typing
`/qq` expects the same outcome as legacy.

## Missing command ledger

| Command | Status / replacement |
|---|---|
| `/allow` | done |
| `/bug` | done |
| `/chat` | done |
| `/commit` | done |
| `/continue-task` | done (submits most recent pending/in-progress task) |
| `/ding` | superseded-by `/im` (DingTalk platform wizard) |
| `/dingtalk` | superseded-by `/im` (DingTalk platform wizard) |
| `/discord` | superseded-by `/im` (Discord platform wizard) |
| `/et` | done (alias of /share; same relay tunnel + QR + URL path) |
| `/export-trace` | done |
| `/feishu` | superseded-by `/im` (Feishu platform wizard) |
| `/forecast` | done |
| `/guidance` | done |
| `/image` | dropped (tui2 has no image content-block pipeline; /files remains for path insertion; needs a dedicated image attach milestone) |
| `/impersonate` | done (opens impersonate workbench) |
| `/init` | done |
| `/irc` | superseded-by `/im` (IRC platform wizard) |
| `/lang` | done (config + settings workbench; tui2 panel strings remain English) |
| `/lark` | superseded-by `/im` (Feishu platform wizard) |
| `/matrix` | superseded-by `/im` (Matrix platform wizard) |
| `/mattermost` | superseded-by `/im` (Mattermost platform wizard) |
| `/mm` | superseded-by `/im` (Mattermost platform wizard) |
| `/nick` | done (live lanchat.Hub SetNickRole) |
| `/nostr` | superseded-by `/im` (Nostr platform wizard) |
| `/notify` | done (mode/bell/desktop/min_duration persisted to config) |
| `/pc` | superseded-by `/im` (PrivateClaw platform wizard) |
| `/pin-session` | superseded-by `/pin` |
| `/qq` | superseded-by `/im` (QQ platform wizard) |
| `/reflect` | done (project auto-memory reflection) |
| `/regen` | done (alias of `/retry`) |
| `/regenerate` | done (alias of `/retry`) |
| `/review` | done (git diff prompt submitted to agent) |
| `/signal` | superseded-by `/im` (Signal platform wizard) |
| `/skill` | done (reuses SkillCatalog insert-prompt path) |
| `/slack` | superseded-by `/im` (Slack platform wizard) |
| `/stream` | done (opens live stream workbench) |
| `/style` | done |
| `/telegram` | superseded-by `/im` (Telegram platform wizard) |
| `/tg` | superseded-by `/im` (Telegram platform wizard) |
| `/tmux` | done (status/list/split/test/build/verify; layout manager remains legacy-only) |
| `/twitch` | superseded-by `/im` (Twitch platform wizard) |
| `/unpin-session` | superseded-by `/unpin` |
| `/wa` | superseded-by `/im` (WhatsApp platform wizard) |
| `/wechat` | superseded-by `/im` (WeChat platform wizard) |
| `/wecom` | superseded-by `/im` (WeCom platform wizard) |
| `/whatsapp` | superseded-by `/im` (WhatsApp platform wizard) |

## tui2-only commands (not legacy gaps)

These are intentional opentui additions or aliases; they do not reduce the
missing count above.

| Command |
|---|
| `/agents` |
| `/cancel` |
| `/commands` |
| `/delete` |
| `/expand` |
| `/find` |
| `/history` |
| `/info` |
| `/lanchat` |
| `/models` |
| `/new` |
| `/panels` |
| `/rename` |
| `/reset` |
| `/sidebar` |
| `/stop` |
| `/subagents` |
| `/swarm` |
| `/tasks` |
| `/teammates` |
| `/theme` |
| `/unpin` |

## Panel / capability ledger

Inventory: 42 unique legacy `*panel*.go` / `*view*.go` files (tests
excluded) mapped onto the 20 panels registered by tui2's `/inspector`.
Several legacy files are rendering infrastructure rather than user-facing
panels; those are called out separately below.

| Legacy surface | tui2 status | Evidence / note |
|---|---|---|
| `dingtalk_panel.go`, `discord_panel.go`, `feishu_panel.go`, `irc_panel.go`, `matrix_panel.go`, `mattermost_panel.go`, `nostr_panel.go`, `pc_panel.go`, `qq_panel.go`, `signal_panel.go`, `slack_panel.go`, `tg_panel.go`, `twitch_panel.go`, `wechat_panel.go`, `wecom_panel.go`, `whatsapp_panel.go`, `im_panel.go` | superseded-by unified IM workbench | `/im` platform wizard, create/edit/delete, bind/unbind/clear-channel, contact QR. Per-platform panels are consolidated rather than reproduced one-for-one. |
| `mcp_panel.go` | done | `/mcp` workbench with reconnect/enable/disable/refresh and server detail. |
| `skills_panel.go` | done | `/skills` workbench with insert-prompt action. |
| `stats_panel.go` | done | `/stats` session metrics workbench. |
| `usage_panel.go` | done | `/usage` quota meter workbench. |
| `hooks_panel.go` | done | `/hooks` workbench; secrets/headers are not exposed. |
| `inspector_panel.go` | done | `/inspector` hub with 20 registered panels. |
| `model_panel.go`, `provider_panel.go` | superseded-by combined model picker | `/model`, `/models`, `/provider` open one vendor/endpoint/model workbench. |
| `impersonate_panel.go` | done | `/impersonate` opens a master-detail workbench with model-picker and copy actions. |
| `knight_panel.go` | done | `/knight` opens an 8-section master-detail workbench with Reflect/On/Off/Refresh actions; text subcommands remain. |
| `lanchat_panel.go` | done | `/chat` opens a LAN chat section workbench backed by the live hub report. |
| `stream_panel.go`, `stream_view_state.go` | done | `/stream` opens a live-refresh workbench backed by the stream manager with Start/Stop/Refresh actions. |
| `update_review.go` | done | `/update` opens a current→latest confirmation panel with Confirm/Cancel; `/update check` stays read-only and `/update apply` stays direct. |
| `onboard_view.go` | done | Bounded 3-step onboarding (model, permission mode, theme) opens when vendor/model is unconfigured and finishes into the composer. |
| i18n catalog coverage | done (core chrome) | `/lang` now swaps composer placeholder, welcome text, sidebar hint and status labels live; full legacy catalog parity is not claimed and remains a follow-up. |
| `view.go`, `view_chat.go`, `view_panels.go`, `view_sidebar*.go`, `view_status.go`, `viewport.go`, `panel_helpers.go` | superseded-by opentui shell | Rendering, sidebar, status and viewport are reimplemented by the opentui shell; these are not user-facing panel gaps. |

## E2E stall triage (2026-12-15)

The persisted E2E session is
`20261215-192320-7bee237d7c65d986.jsonl` (9 blocks). Its batch write
timestamps are 19:23:21 and 19:24:57, and it contains no persisted
`tool_result`; the only assistant block is `</think>GOAL: Run`. The
"stream stall: no data for 30s" message comes from
`internal/agent/stream_health.go`, which wraps the provider stream and
fires only when no `provider.StreamEvent` arrives for 30 seconds. That is
upstream of tui2, so the stall is classified as provider/network latency,
not a UI render/throttle defect. The tui2 `TOOL · ... · running` row was
already rendered before the stall, which is consistent with this
classification. No tui2 rendering fix is indicated; the clean-exit E2E
item remains open because the tmux harness contaminated the composer.

## Release usability check (2026-12-15)

`go.mod` currently adds:

```go
require github.com/topcheer/go-opentui v0.0.0
replace github.com/topcheer/go-opentui => /Volumes/new/ggai/go-opentui
```

The go-opentui checkout at `/Volumes/new/ggai/go-opentui` has **no git
remote and no tags**, and `go list -m -versions
github.com/topcheer/go-opentui` returns no versions. A fresh clone cannot
resolve the module, so `go build -tags goolm ./cmd/ggcode` is not
reproducible outside this machine. This is a **release blocker**; the
local replace must be replaced by a published module version (or the
source must be vendored) before `--tui=opentui` can be considered a
default-quality release.

Bounded investigation 2026-12-15:

- `gh auth status` shows two authenticated accounts: `ggaidev` (active)
  and `topcheer` (inactive), both with `repo` scope.
- `gh repo view topcheer/go-opentui` reports the repository does not
  exist. No remote was created and nothing was pushed because the
  user's own org namespace was not confirmed.
- Local fallback works: in a scratch worktree with the current
  `go.mod`/`go.sum`, `go mod vendor` produced a 259MB `vendor/` tree and
  `go build -tags goolm -mod=vendor ./cmd/ggcode` succeeded. Vendoring is
  a viable stopgap until a remote module version is published.
- `gh repo view topcheer/ggcode --json visibility` reports `PUBLIC`.
  The instruction allowed creating a private `go-opentui` repo only if
  ggcode itself was private; that condition is not met, so no repository
  was created and nothing was pushed. Release remains
  **blocked-by-user-decision**: provide the intended remote URL or approve
  vendoring as the release mechanism.

## Open acceptance items

- [ ] Close every `missing` command row above with an implementation or a
      documented drop decision approved against the ultimate goal.
- [ ] Close the missing panel rows: impersonate, knight, stream,
      update review, onboarding. Current open ledger: 10 rows
      (5 commands + 5 panels).
- [x] Add a soak test with >=5000 mixed entries (text, tool_use,
      tool_result, thinking) and assert `SetMessages` + first render under
      the agreed threshold under `-race`.
      Evidence: `TestSoakLargeMixedTranscriptSetMessages` — 5000 entries /
      2000 tool rows; 61ms normal, 326ms under `-race` (threshold 500ms).
- [x] Record a real 600-block session startup/scroll measurement.
      Evidence: 634-line session `20261128-121849-0b5122ce-tm-team-f980d8-ios-dev`;
      2.58s from process launch to Ready (includes config/webui/session load),
      181ms to first changed frame after PageUp, 590ms for a 50-key PageUp burst
      in tmux (polling granularity 20-50ms).
- [x] Run a real-model E2E turn with the user's real config: streaming
      reply, tool-call row, clean exit; 1-2 turns maximum.
      Validated 2026-12-15 with GLM-5.3 and the supervised config copy:
      `--new-session`, `/allow bash`, prompt, `TOOL · Run echo E2E_OK ·
      done`, final assistant reply rendered as `</think>DONE`, then
      `/quit` closed the tmux session cleanly. One 30s stream-stall warning
      still appeared during the turn (provider-side watchdog), but the turn
      completed. E2E is closed as validated-with-provider-caveat.
- [ ] Verify a fresh clone builds `--tui=opentui` without local replace
      paths, then record the released module version.

## Evidence log

| Date | Check | Result |
|---|---|---|
| 2026-12-15 | 5000-entry mixed soak (`SetMessages` + first render) | 61ms normal; 326ms under `-race`; threshold 500ms. |
| 2026-12-15 | Real 634-line session in tmux | 2.58s to Ready; 181ms first PageUp frame; 590ms for 50-key PageUp burst. |
| 2026-12-15 | Real-model E2E (GLM-5.3, real config) | Partial: streaming + TOOL row rendered; 30s stream stall; harness contamination; clean exit not proven. Open. |
