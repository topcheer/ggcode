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

## Composer mode parity

Final validation (2026-12-17): PR #6072 merged with green CI. Real-binary smoke covers
`$ printf`, `# broadcast`, and `@` picker open/close; final captures are in `docs/archive/ux/`; the current rendering rules are in `docs/ux/tui2-rendering.md`.
Remaining gaps and owners are tracked in `UX_MATRIX.md`.

| Legacy mode | tui2 implementation | Status |
|---|---|---|
| `$` / `!` shell command | `composerShell` prompt; `EntryShell` streaming row; `CommandJobManager`; cancel, single-run guard, history | done |
| `#` LAN chat | `composerChat` prompt; `LANChatSink`; broadcast and `@nick` DM; participant picker | done (unread prefill not available from hub) |
| `@` file mention | file browser mention mode; shared `internal/filemention` expansion; Enter inserts, Esc restores | partial (append-only insertion; no inline fuzzy list) |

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
| `/et` | done (public WebUI tunnel: `/et [on|off|show|setup|login]`, unified WebUI panel with inline QR) |
| `/export-trace` | done |
| `/feishu` | superseded-by `/im` (Feishu platform wizard) |
| `/forecast` | done |
| `/guidance` | done |
| `/image` | done (native image content-block pipeline: `/image <path>`, `paste`, `list`, `remove`, `clear`; backend sends text + image blocks and retries text-only when the endpoint rejects image blocks; real-model submit verified in session `20261215-234953-44097cf1631e5b4c`) |
| `/impersonate` | done (opens impersonate workbench) |
| `/init` | done |
| `/irc` | superseded-by `/im` (IRC platform wizard) |
| `/lang` | done - ten catalogs (en + zh, zh-TW, ja, ko, es, fr, de, ru, pt, vi) with the full UI key set each (`TestCatalogKeyParity`); help body zh-family only |
| `/lark` | superseded-by `/im` (Feishu platform wizard) |
| `/matrix` | superseded-by `/im` (Matrix platform wizard) |
| `/mattermost` | superseded-by `/im` (Mattermost platform wizard) |
| `/mm` | superseded-by `/im` (Mattermost platform wizard) |
| `/nick` | done (live lanchat.Hub SetNickRole) |
| `/nostr` | superseded-by `/im` (Nostr platform wizard) |
| `/notify` | done (mode/bell/desktop/min_duration persisted to config) |
| `/pc` | done (`/pc`, A9: PrivateClaw relay sessions over the existing client) |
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
| `dingtalk_panel.go`, `discord_panel.go`, `feishu_panel.go`, `irc_panel.go`, `matrix_panel.go`, `mattermost_panel.go`, `nostr_panel.go`, `pc_panel.go`, `qq_panel.go`, `signal_panel.go`, `slack_panel.go`, `tg_panel.go`, `twitch_panel.go`, `wechat_panel.go`, `wecom_panel.go`, `whatsapp_panel.go`, `im_panel.go` | done (per-platform panels) | `/qq`, `/telegram`, `/discord`, `/feishu`, `/slack`, ... each open that platform's panel. `/im` is the current-workspace binding status/control panel only. |
| Remote approvals (IM + mobile share) | done | `ApprovalBridge` mirrors the local modal to bound IM channels and the active mobile share; IM `y/a/n` replies and mobile `approval_response` events resolve the same request first-wins. |
| Share / etunnel / WebUI surfaces | done | `/share` has its own mobile-pairing panel; `/et` and `/webui` open one unified WebUI panel with local WebUI and public etunnel sections. The right sidebar exposes WebUI (local + public state) and Mobile Connection rows on taller terminals (and whenever a tunnel is active). Both local and public URLs have one-key Open in browser actions (local `o`, public `p`; the inline etunnel QR view also supports `o`/Open in browser). The etunnel QR is shown inline in the unified panel (Esc returns to the panel, then closes to chat); share/IM QR codes use the modal QR dialog. |
| `mcp_panel.go` | done | `/mcp` workbench with reconnect/enable/disable/refresh and server detail. |
| `skills_panel.go` | done | `/skills` workbench with insert-prompt action. |
| `stats_panel.go` | done | `/stats` session metrics workbench. |
| `usage_panel.go` | done | `/usage` quota meter workbench. |
| `hooks_panel.go` | done | `/hooks` workbench; secrets/headers are not exposed. |
| `inspector_panel.go` | done | `/inspector` hub with 20 registered panels. |
| `model_panel.go`, `provider_panel.go` | superseded-by combined model picker | `/model`, `/models`, `/provider` open one vendor/endpoint/model workbench. |
| `impersonate_panel.go` | done | `/impersonate` opens a master-detail workbench with model-picker and copy actions. |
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

## E2E think-marker verification (2026-12-15)

After commit `50612c6b3` the supervised GLM-5.3 real-model E2E was rerun
with the same harness: `--new-session`, `/allow bash`, prompt
`Run echo E2E_OK with the bash tool, then reply with exactly DONE.`,
then `/quit`. The captured pane showed:

- `THINKING · 126 chars` containing the reasoning text, with no
  `<think>`/`</think>` marker.
- `TOOL · Echo E2E_OK · done`.
- `ASSISTANT` with text `DONE.` (the model added a trailing period; the
  marker leak is gone).
- Full-pane marker grep: 0 matches for `<think>` or `</think>`.
- `/quit` returned the pane to `zsh` (`pane_current_command=zsh`) and the
  TUI process exited.

The stored session is
`20261215-211935-e205e47284522116.jsonl`; its raw JSONL still contains two
`</think>` markers. Reloading it with `--resume` rendered the THINKING row
and the assistant `DONE.` row with 0 markers, confirming the history path
applies the same split. This E2E supersedes the earlier `</think>DONE`
capture.

Merged-tree re-verification (2026-12-15 21:35 CST): the binary was rebuilt
from `e5bff3531` after merging `main` at `c91e3f6cf`, then the same
supervised GLM-5.3 smoke test was rerun with `--new-session`, `/allow bash`
and the `echo E2E_OK` prompt. New session
`20261215-213516-42dee900a36261ad` showed three provider retry backoff
notices, then `THINKING · 88 chars`, `TOOL · Echo E2E_OK verification
string · done`, and `ASSISTANT` `DONE`. Full-scrollback marker grep was 0
for both `<think>` and `</think>`; `/quit` returned to `zsh`
(`pane_current_command=zsh`, TUI process gone). The raw JSONL still contains
two `</think>` markers, but reloading it with `--resume` rendered THINKING +
`DONE` with 0 markers. No 30s stream-stall warning appeared in this run.

## Release usability check (2026-12-15)

**Resolved 2026-12-15.** The go-opentui source was published as a public
module under the `topcheer` account:

- Repository: `https://github.com/topcheer/go-opentui` (`PUBLIC`)
- Module tag: `v0.1.0` at commit `fb44018`
- ggcode dependency commit: `12626f25a` — `require
  github.com/topcheer/go-opentui v0.1.0`; the local absolute-path
  `replace` was removed.
- `go mod tidy` completed and `go.sum` contains the published module
  hashes.

Fresh-clone verification:

- Cloned `feat/opentui-tui2-shell` from the local repository into
  `/tmp/ggcode-clean-clone`; `go.mod` contains no `replace`.
- `go build -tags goolm ./cmd/ggcode` succeeded.
- Repeated with an isolated empty `GOMODCACHE` and `GOPATH`; Go downloaded
  the published module and the build succeeded again.

The earlier local-vendoring fallback is no longer needed for release.

Post-release smoke (2026-12-15 22:39 CST): the binary rebuilt from
`573670040` (same code as dependency commit `12626f25a`) ran the supervised
GLM-5.3 E2E in session `20261215-223942-98ce3a6e4ff60065`. The provider
emitted two 30s stream-stall warnings and a retry, then completed with
`THINKING · 88 chars`, `TOOL · Run echo E2E_OK · done`, and `ASSISTANT`
`DONE`; full-scrollback `<think>`/`</think>` count was 0, and `/quit`
returned to `zsh` with the TUI process gone. The stall is provider-side
(`internal/agent/stream_health.go`) and does not block the release path.

## Image rendering roadmap (Phase 1 + Phase 2)

Status 2026-12-16: **Phase 1 implemented** in tui2 (commit `9778b1791`):

- Auto-detection of local image paths in assistant output and tool
  arguments/results (markdown, HTML img, quoted paths, bare paths; URLs
  ignored; file magic/size validated).
- `IMAGE` transcript rows with half-block thumbnails, clickable for a
  fullscreen preview overlay (`Esc` or outside click closes).
- Pending-image preview strip above the composer for `/image` and clipboard
  paste, also clickable for fullscreen preview.
- Asynchronous decode plus scaled-thumbnail cache; large transcript reloads
  keep a fast no-image path.
- History/session reload re-runs detection over loaded entries.

Phase 1 tests: `TestExtractImageCandidates`,
`TestAssistantImageDetectionCreatesThumbnailAndPreview`,
`TestToolResultImageDetectionCreatesThumbnail`,
`TestPendingImagePreviewStripShowsAndOpensPreview`.

### Phase 2: go-opentui native image protocol layer

Status 2026-12-16: **Phase 2 implemented for Kitty graphics** in
`github.com/topcheer/go-opentui` tag **`v0.2.0`** (commit `af86edf`):

- New `imageproto` package: terminal detection from `TERM`,
  `TERM_PROGRAM`, `LC_TERMINAL`, and `KITTY_WINDOW_ID`; no TTY or no match
  falls back to `HalfBlock`. `Sixel` and `ITerm2` are reserved detection
  values only (no encoder/renderer implemented).
- Kitty encoder: pure APC sequence builder with 4096-byte base64 chunks,
  `m=1` on non-final chunks and `m=0` on the final chunk, plus cursor-move
  and delete-all helpers.
- New `widgets.Image` node (`Data`, `Fit`, `Alt`) that records `(bounds,
  payload)` on `core.DrawContext`. `App.render()` flushes after
  `screen.Show()` using `LockRegion(..., true)` -> `Tty().Write(move+APC)`
  -> `LockRegion(..., false)`. Cleanup emits Kitty delete-all on resize /
  bounds or payload change / node removal / App exit.
- `tmux` limitation: detection intentionally treats `TMUX` and
  `screen*`/`tmux*` TERM as `HalfBlock`; Kitty graphics passthrough inside
  tmux is not enabled by default.
- ggcode dependency bump: commit `a8c7d9a8a` (`go-opentui v0.2.0`).
- tui2 integration: commit `bf52dd4aa`. When native protocol is selected,
  transcript thumbnails, pending composer preview, and fullscreen preview
  use `widgets.Image`; non-PNG payloads are encoded to PNG in an async
  cache. Simulation screens / unsupported terminals / tmux keep the
  Phase 1 half-block renderer, which remains the default safe fallback.

Phase 2 tests:
- go-opentui: `TestDetectProtocols`,
  `TestKittyEncoderSingleChunk`, `TestKittyEncoderChunksLargePayload`,
  `TestMoveAndDeleteSequences`,
  `TestAppFlushKittyImageAndCleanup`,
  `TestAppFlushSkipsNativeWhenNoTTYProtocol`; `go test -race ./...` green.
- ggcode tui2: `TestNativeKittyOpenImagePreviewFlushesWidgetsImage`
  (stub TTY asserts Kitty APC write + LockRegion true/false),
  `TestNativeKittyTranscriptAndPendingPreviewFlush` (transcript and
  pending strip both flush native), and
  `TestSimulationScreenHalfBlockFallbackUnchanged` (simulation screen
  still renders `▀` half-block under Kitty-like env).

Real-device evidence (2026-12-16):
- tmux fallback smoke (`/tmp/e2e-dot.png`, tmux does not pass through Kitty
  graphics): `/image` showed `IMAGE · e2e-dot.png · 1 pending · click to
  preview` with a half-block `▀` thumbnail; SGR mouse click opened the
  fullscreen preview (`esc close · click outside to close`), `Esc` closed
  it, and `/quit` returned to `zsh`.
- Real-model E2E (GLM-5.3, supervised config, session
  `20261216-132328-41829cc4e539eb2b`, 2026-12-16 13:23 CST): `/allow
  bash`; prompt requested `echo /tmp/e2e-dot.png`. Result: `TOOL · Echo
  the e2e dot file path · done`, tool-result auto-detection produced
  `IMAGE · e2e-dot.png · tool · click to preview` with half-block
  thumbnail, assistant replied `DONE.`, and `/quit` returned to `zsh`.
- Native pixel rendering cannot be screenshotted through this tmux
  harness because tmux intentionally blocks Kitty passthrough; the
  Kitty APC write/unlock sequence is proven by the stub-TTY unit tests
  above, while the tmux run proves the fallback path end to end.

Still not implemented in Phase 2: **Sixel encoder/renderer** and **iTerm2 inline
image encoder/renderer** (detection enum values only); Kitty native path
is enabled only when detection selects it and the screen exposes a TTY.
These were completed in Phase 3 below.

### Phase 3: smart detection, iTerm2/Sixel, tmux passthrough (2026-12-16)

Status: implemented in `github.com/topcheer/go-opentui` tags **`v0.3.0`**
(commit `715f08c`) and **`v0.3.1`** (commit `459d55f`); ggcode commits
`3e0e552ec` (dependency bump) and `dd55a9a51` (tui2 plan integration).

- Smarter detection:
  - Explicit override `GGCODE_IMAGE_PROTOCOL=kitty|sixel|iterm2|halfblock|auto`
    (also accepts `iterm` / `half-block`).
  - Richer terminal markers: `KITTY_WINDOW_ID`, `GHOSTTY_RESOURCES_DIR`,
    `WEZTERM_PANE`/`WEZTERM_EXECUTABLE`, `ITERM_SESSION_ID`, plus
    `TERM`/`TERM_PROGRAM`/`LC_TERMINAL` (Kitty/Ghostty/WezTerm, iTerm2,
    foot/mlterm/contour/Sixel). `Protocol.Native()` now covers Kitty,
    iTerm2 and Sixel.
  - tmux-aware planning: `DetectRuntime` probes tmux
    `display-message -p '#{client_termname}'` and global/pane
    `allow-passthrough`; only when passthrough is `on`/`all` and the outer
    terminal matches does it select a native protocol with `WrapTmux` DCS
    wrapping. Otherwise it falls back to `HalfBlock` safely.
  - `opentui.App` caches the auto-detected plan and accepts `SetImagePlan`
    from ggcode; no tmux subprocess probing on every render.
- New encoders: iTerm2 inline image (`OSC 1337 File=inline=1...`) and a
  pure-Go Sixel encoder (fixed 6x6x6 216-color cube, nearest-neighbour
  scaling). App flushes iTerm2/Sixel via the same
  `LockRegion -> Tty.Write -> LockRegion` path, wrapping all sequences for
  tmux when enabled.

Phase 3 tests: `TestDetectPlanOverridesAndTmux`, `TestWrapTmux`,
`TestEncodeITerm2`, `TestEncodeSixel`, `TestAppFlushITerm2WithPlan`,
`TestAppFlushSixelWithPlan`, `TestAppFlushTmuxPassthroughAndCleanup`, and
`TestNativeImagePlanITerm2AndTmuxPassthrough`; `go test -race ./...` green.

Real-terminal evidence (2026-12-16, host macOS, patterned 64x64 PNG
`/tmp/e2e-quad.png`):
- **kitty 0.51.0 GUI window**: no protocol override; screenshot
  `/tmp/v031-kitty.png` shows smooth quadrants and diagonal (native Kitty
  pixels, not half-block `▀` cells).
- **kitty + tmux 3.8, `allow-passthrough on`**: no override;
  `DetectRuntime` read `client_termname=xterm-kitty` and passthrough on,
  selected Kitty + DCS wrapping; screenshot `/tmp/v031-tmux.png` shows the
  same smooth native image inside tmux.
- **kitty + tmux 3.8, `allow-passthrough off`**: auto-selected HalfBlock;
  colored half-block fallback verified in `/tmp/v031-tmux-off-color.png`
  (run with `NO_COLOR` unset; `NO_COLOR=1` makes tcell render monochrome,
  as designed).
- **iTerm2**: default detection selected iTerm2 OSC 1337 and rendered the
  preview (`/tmp/iterm-gg4.png`); forcing `GGCODE_IMAGE_PROTOCOL=sixel`
  rendered the Sixel encoder output in iTerm2 (`/tmp/iterm-sixel.png`).
  Sixel output is intentionally basic: nearest-neighbour + 216-color cube,
  stretched to the target cell rectangle.
- **Tart VM probe**: cloned `deskora-tests` to `ggcode-img-verify`, booted
  headlessly and verified the guest agent with `tart exec`; the clean
  macOS 26.6.2 guest has only Safari/Utilities + brew (no Go/tmux/terminal
  apps), so it is available for clean-install tests but real pixel
  verification used the host's kitty/Ghostty/iTerm GUI + `screencapture`.

Verification-environment finding: tmux alone cannot carry Kitty graphics
unless `allow-passthrough on`; true pixel verification needs a
GUI-capable terminal emulator plus a screenshot path. The host provides
kitty/Ghostty/iTerm, and the new tmux probe/wrapper removes the previous
"tmux always half-block" limitation when the user enables passthrough.

Remaining limitations: Sixel quality is basic (216-color nearest-neighbour,
no aspect-ratio letterboxing); iTerm2/Sixel through tmux passthrough is
unit-tested but not GUI-verified; Ghostty detection is unit-tested rather
than screenshot-verified; `NO_COLOR` intentionally disables tcell colour
(so half-block fallback is monochrome under `NO_COLOR`).

## Open acceptance items

- [x] Close every `missing` command row above with an implementation or a
      documented drop decision approved against the ultimate goal.
      Current missing count: 0 (see command ledger).
- [x] Close the missing panel rows: impersonate, stream,
      update review, onboarding. All panel rows are closed in the panel
      ledger above.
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
      `--new-session`, `/allow bash`, prompt, `TOOL · Echo E2E_OK · done`,
      THINKING row with reasoning text, assistant reply `DONE.`, and zero
      `<think>`/`</think>` markers in the full pane. `/quit` returned to
      `zsh`. Reloading the stored session also rendered clean history.
      E2E is closed as validated-with-provider-caveat (earlier 30s stall
      warning was provider-side; no stall warning appeared in this run).
- [x] Implement native image attachments for `/image`.
      Evidence: `image_attach.go` adds pending-image state, path/clipboard
      attach, list/remove/clear, and text + image `provider.ContentBlock`
      construction; `AgentBackend.RunTurn` uses `RunStreamWithContent` and
      retries text-only on image-block rejection. Tests:
      `TestImageSlashAttachesImageToNextTurn`, `TestImageSlashListAndClear`.
- [x] Polish image UX: centered aspect-correct native images, preview
      dimensions in the header, `file://` URI decoding and `~/` expansion,
      richer adaptive Sixel output, cursor restoration after native flush,
      and an iTerm2 cursor-position/image-write separation fix.
      Evidence: go-opentui v0.4.0 (`FitCells` + richer Sixel), v0.4.1
      (cursor restore), v0.4.2 (iTerm2 split cursor move from OSC 1337);
      ggcode commits `76ee910b8`, `b8ab496ee`; tests
      `TestNativeKittyOpenImagePreviewFlushesWidgetsImage`,
      `TestNativeKittyTranscriptAndPendingPreviewFlush`,
      `TestOpenImagePreviewDecodesFileURI`, and the real-terminal rows below.
- [x] Validate image rendering on a second real machine over SSH:
      Mac mini `10.202.0.2` (macOS 27.3, arm64), kitty 0.51.1 + tmux 3.8a.
      Drove the final binary entirely through SSH (`open -a kitty.app` +
      `kitty @` remote control); captured screenshots from the mini GUI
      session with a `.command` wrapper around `screencapture -l <window>`.
      Evidence: native Kitty `/tmp/mini-kitty.png`; tmux with
      `allow-passthrough on` `/tmp/mini-tmux.png`; tmux with passthrough off
      auto-falls back to colored half-block `/tmp/mini-tmux-off.png`.
- [x] Strip leaked `<think>`/`</think>` markup from streamed assistant
      text and from stored-history reconstruction.
      Evidence: commit `50612c6b3`; `TestThinkMarkupIsRoutedToReasoningEntry`,
      `TestLeakedThinkCloseMarkerIsStripped`, `TestSplitThinkMarkerAcrossDeltasIsBuffered`,
      `TestLeakedClosePromotesAccumulatedAssistantText`, and the E2E capture above.
- [x] Verify a fresh clone builds `--tui=opentui` without local replace
      paths, then record the released module version.
      Evidence: published `github.com/topcheer/go-opentui v0.1.0`;
      ggcode commit `12626f25a`; clean clone build passed with and without
      an isolated module cache.

## Evidence log

| Date | Check | Result |
|---|---|---|
| 2026-12-15 | 5000-entry mixed soak (`SetMessages` + first render) | 61ms normal; 326ms under `-race`; threshold 500ms. |
| 2026-12-15 | Real 634-line session in tmux | 2.58s to Ready; 181ms first PageUp frame; 590ms for 50-key PageUp burst. |
| 2026-12-15 | Real-model E2E (GLM-5.3, supervised config) | THINKING + `TOOL · Echo E2E_OK · done` + assistant `DONE.` rendered; 0 think markers; `/quit` returned to zsh. |
| 2026-12-15 | Stored-session reload (`20261215-211935-e205e47284522116`) | Raw JSONL has 2 `</think>` markers; rendered history has 0 markers (THINKING + `DONE.`). |
| 2026-12-15 | Published module + clean clone build | `topcheer/go-opentui` public, tag `v0.1.0`; ggcode `12626f25a`; clean clone `go build -tags goolm ./cmd/ggcode` passed with isolated module cache. |
| 2026-12-15 | Published-module real-model E2E (`20261215-223942-98ce3a6e4ff60065`) | Two 30s provider stall warnings, then THINKING + `TOOL · Run echo E2E_OK · done` + `DONE`; 0 think markers; `/quit` returned to zsh. |
| 2026-12-15 | `/image` real-TUI smoke | Attached a 1x1 PNG; composer placeholder/status updated, `/image list` showed it, `/image clear` reset placeholder/status, `/quit` returned to zsh. |
| 2026-12-15 | `/image` real-model submit (`20261215-234953-44097cf1631e5b4c`) | User message persisted a `image/png` content block; only one user message, so no text-only fallback retry was recorded. Assistant replied `DONE`; one 30s provider stall warning; no error entry; `/quit` returned to zsh. |
| 2026-12-16 | Image Phase 1 real-TUI smoke | `/image /tmp/e2e-dot.png` rendered pending thumbnail strip with half-block pixels; real-model assistant detection attempt stopped at provider 403 before output. |
| 2026-12-16 | go-opentui v0.2.0 native Kitty layer | `imageproto` detection + 4096-byte chunked APC encoder; `widgets.Image` + `App` flush after `screen.Show()` with LockRegion; `go test -race ./...` green. |
| 2026-12-16 | Image Phase 2 tui2 integration | `widgets.Image` used for transcript/pending/fullscreen under Kitty; stub-TTY tests assert APC write + lock/unlock; simulation screen still renders half-block `▀`; tmux fallback smoke passed click/`Esc`/`/quit`. |
| 2026-12-16 | Tool-result image real-model E2E (`20261216-132328-41829cc4e539eb2b`) | `/allow bash` + `echo /tmp/e2e-dot.png` produced `IMAGE · e2e-dot.png · tool · click to preview` with half-block thumbnail; assistant `DONE.`; `/quit` returned to zsh. |
| 2026-12-16 | Merged-binary tmux fallback smoke (`b30f791c9`, 13:29 build) | On merged `/tmp/ggcode-tui2`: `/image /tmp/e2e-dot.png` -> `IMAGE · e2e-dot.png · 1 pending · click to preview` + 8 `▀` thumbnail lines; SGR click opened fullscreen (`esc close` = 1); `Esc` closed it (`esc close` = 0, header retained); `/quit` -> `zsh`; tmux cleaned (only gotui4/m11val). tmux does not carry Kitty passthrough, so native pixel rendering remains covered by stub-TTY unit tests. |
| 2026-12-16 | go-opentui v0.3.1 smart image protocols | `DetectPlan`/`DetectRuntime`, `GGCODE_IMAGE_PROTOCOL` override, tmux `client_termname` + `allow-passthrough` probe and `WrapTmux`; iTerm2 OSC 1337 + pure-Go Sixel encoders; `App.SetImagePlan`; `go test -race ./...` green. |
| 2026-12-16 | Real kitty 0.51 GUI native image | `/tmp/e2e-quad.png` via `/image`; auto-detected Kitty; screenshot `/tmp/v031-kitty.png` shows smooth 64x64 pixels (not `▀` half-block). |
| 2026-12-16 | Real kitty + tmux 3.8 passthrough | `allow-passthrough on` with no env override: auto-selected Kitty + DCS wrap; screenshot `/tmp/v031-tmux.png` shows native pixels inside tmux. With `allow-passthrough off`, auto-fallback half-block verified (`/tmp/v031-tmux-off-color.png`, NO_COLOR unset). |
| 2026-12-16 | Real iTerm2 native + Sixel | Default iTerm2 detection rendered OSC 1337 inline image (`/tmp/iterm-gg4.png`); `GGCODE_IMAGE_PROTOCOL=sixel` rendered Sixel in iTerm2 (`/tmp/iterm-sixel.png`). |
| 2026-12-16 | Host real-terminal verification environment | Local macOS provides kitty/Ghostty/iTerm GUI + `screencapture`; tmux alone only works for Kitty with `allow-passthrough on`. Tart VM `deskora-tests` cloned/booted headlessly; guest agent works, clean macOS 26.6.2 has only Safari/Utilities + brew (no Go/tmux/terminal apps). |
| 2026-12-16 | v0.4.0 polish in real kitty/iTerm2 | Centered 64x64 quad image in kitty (`/tmp/v040-kitty.png`) and Sixel in iTerm2 (`/tmp/v040-iterm-sixel.png`); aspect preserved, no half-block fallback. |
| 2026-12-16 | v0.4.1 cursor restore | kitty `/tmp/v041-kitty.png` shows the native image with the text cursor back in the composer. One lifecycle race-test flake could not be reproduced and the rerun passed. |
| 2026-12-16 | v0.4.2 iTerm2 write separation | Defensive split of the cursor-position CSI from the OSC 1337 payload (20ms gap). Final active-window screenshots: `/tmp/final-iterm2-active.png` (native inline) and `/tmp/final-iterm2-sixel-active.png` (Sixel) show centered, aspect-correct images with the composer cursor restored. |
| 2026-12-16 | iTerm2 verification caveat | iTerm2 does not repaint inline/Sixel images while its window is inactive; screenshots taken before activating the window showed a stale blank cell area. Real iTerm2 verification must activate the window first (`tell application "iTerm" to activate`). |
| 2026-12-16 | Tart VM as a TUI test bench | Installed kitty/iTerm2 in a `deskora-tests` clone and confirmed in-guest `screencapture` works. kitty cannot start in the VM (GLFW/NSGL "failed to find a suitable pixel format"; needs OpenGL 3.3), and iTerm2 AppleScript automation is blocked by guest TCC. Real pixel verification therefore remains on the host; the VM is still usable for non-GUI and Terminal.app tests. |
| 2026-12-17 | Mac mini remote bench (`10.202.0.2`, SSH) | No host desktop sharing: installed kitty/tmux on the mini, launched ggcode via `open` + kitty remote control, and captured the mini GUI window. Native Kitty `/tmp/mini-kitty.png`; tmux `allow-passthrough on` `/tmp/mini-tmux.png`; tmux off -> colored half-block fallback `/tmp/mini-tmux-off.png`. |
| 2026-12-17 | tui2 UX slice (workspace + shortcuts) | Sidebar now shows the active project name and full git branch; `Alt+I` previews the latest image, `Alt+C` copies the last response, `/onboard` reopens setup, and the palette exposes latest-image preview. Tests: `TestWorkspaceHelpersShowBranch`, `TestWorkspaceLabelFollowsLinkedWorktreeGitDir`, `TestSidebarShowsWorkspaceLabel`, `TestAltIOpensLatestImagePreview`, `TestAltCCopiesLastResponse`, `TestSlashOnboardReopensSetup`. UX baseline and remaining P0/P1/P2 backlog: `internal/tui2/UX_AUDIT.md`. |
| 2026-12-17 | Image preview keyboard navigation | `Alt+I` opens the newest image; `←/→` moves through all transcript/pending images; title shows `N/M` and the footer shows the arrows. Test: `TestImagePreviewArrowNavigation`. |
| 2026-12-17 | Help filter (P0) | Fixed filter row above the scrollable help body; case-insensitive section/line filtering; Esc clears the filter before closing; PgUp/PgDn still scroll. Tests: `TestHelpFilterAndClear`, updated `TestSlashHelpUnknownAndDialogCommands`. |
| 2026-12-17 | Provider error guided recovery (P0) | 401/403 append an auth next-step row; 429 appends a rate/quota next-step row; generic errors stay unchanged. `/retry` works immediately after the failure. Tests: `TestProviderErrorGuidance`, `TestAuthErrorShowsGuidanceAndRetry`, `TestRateLimitErrorShowsGuidance`, `TestGenericErrorHasNoGuidance`. |
| 2026-12-17 | Common panel i18n (P0) | `zhUIStrings` + `Shell.trUI` now localize common panel titles, filters, action labels, status/mode labels, image preview chrome, onboarding labels and error guidance. List-panel translation is centralized in `openListPanel`. Tests: `TestLanguageSwitchTranslatesPanelChrome` (zh + en); real kitty screenshot `/tmp/i18n-help-kitty.png`. Panel body/detail prose and full help text remain English (P1). |
| 2026-12-17 | Draft persistence (P1) | Unsent composer text is written per session to `~/.ggcode/drafts` (sha1 filename, 0600, 300ms debounce) and restored on restart/session switch; submit clears it. Tests cover save/clear, startup restore, per-session switching, submit clear, and typed input. Real kitty: typed draft, Ctrl+C restart, restored in the composer (`/tmp/draft-final-restored.png`). |
| 2026-12-17 | Sidebar session filter (P1) | `Alt+F` or click focuses a persistent filter row; multi-token case-insensitive matching across title/preview/detail/tags; no-match row; Enter opens the only match; Esc clears and refocuses the composer. Tests: `TestSidebarFilterNarrowsSessionsAndClears`, `TestSidebarFilterEnterSelectsOnlyMatch`, `TestSessionMatchesFilterTokens`; real kitty screenshots `/tmp/sidebar-filtered.png` and `/tmp/sidebar-empty.png`. Grouping by project/recency remains open. |
| 2026-12-17 | Palette shortcut hints + recents (P1) | Palette descriptions show the direct binding (`[ctrl+n]`, `[/help]`, ...) and the five most recently run commands float to the top on an empty query with a `Recent` marker. Tests: `TestPaletteShowsShortcutHints`, `TestPaletteRecentActionsFloatToTop`, `TestPaletteRunRecordsRecent`, `TestPaletteRecentListIsBoundedAndDeduplicated`; real kitty screenshots `/tmp/palette-hints.png` and `/tmp/palette-recent.png`. Recents are in-memory per shell. |
| 2026-12-17 | Toast history (P1) | Every toast is retained in a 50-entry newest-first history; `Alt+T`, `/toasts`, or palette "Notification history" opens a searchable panel with timestamps, Enter copies the selected message. Tests: `TestToastHistoryRecordsNewestFirstAndCaps`, `TestToastHistoryOpensNewestFirstPanel`, `TestToastHistorySlashAndAltT`; real kitty screenshots `/tmp/toast-trigger.png` and `/tmp/toast-history-entry2.png`. History is in-memory per shell. |
| 2026-12-17 | Full help document i18n (P1) | `/lang zh` now renders the complete Chinese help document, including the new sidebar-filter and notification-history shortcuts; section filtering works in Chinese. Tests: `TestHelpDocumentLanguageSelection`, `TestHelpDialogRendersChineseDocument`; real kitty screenshot `/tmp/help-zh4.png`. Panel body/detail prose remains English. |
| 2026-12-17 | Sidebar recency grouping (P1) | Sessions are grouped into Pinned / Today / This week / Earlier using `UpdatedAt`, with one-line headers and variable row heights; grouping follows the active language and works with the sidebar filter. Test: `TestSidebarGroupsSessionsByRecency`; real kitty screenshot `/tmp/sidebar-groups.png` (Chinese headers). Project-based grouping remains open. |
| 2026-12-17 | Accessibility contrast audit (P1) | Adjusted dark muted text, light muted text, light warning and light danger; all themes now meet 4.5:1 for body/muted text and 3.0:1 for status accents across Bg/Panel/Surface/CodeBg. Test: `TestThemeContrastMeetsAccessibilityFloors`. `--plain` remains the line-oriented no-color fallback. |
| 2026-12-17 | Transcript bookmarks (P2) | `Alt+B`/`/bookmark` toggles a bookmark on the latest assistant response; the header shows `★ bookmarked`; `/bookmarks` opens a searchable jump-back panel. Tests: `TestBookmarkToggleAndHeader`, `TestBookmarkSlashAndPanelJump`; real kitty screenshots `/tmp/bookmarks-panel.png` and `/tmp/bookmark-transcript.png`. Bookmarks are in-memory per shell. |
| 2026-12-17 | Session info i18n (P1) | `/lang zh` now translates the session info panel's labels and values (model, permission mode, context, usage, transcript counts) and its footer hint. Test: `TestSessionInfoChineseLabels`; real kitty screenshot `/tmp/info-zh.png`. Other panel detail prose remains English. |
| 2026-12-17 | Theme picker (P2) | `/themes` opens a live-preview panel with color swatches; Enter applies and persists the theme immediately. Test: `TestThemePickerAppliesLive`; real kitty screenshot `/tmp/theme-picker2.png`. |
| 2026-12-17 | Bookmark notes (P2) | `/note <text>` and `/bookmark <text>` save a short annotation on the latest assistant response; the bookmark list uses the note as its label and shows it above the saved text. Test: `TestBookmarkNote`. |
| 2026-12-17 | MCP/IM detail i18n (P1) | Status summaries, counts, field labels, hints and action labels in the MCP and IM panels now follow `/lang`; boolean values render as localized yes/no. Test: `TestMCPAndIMDetailsChinese`; real kitty screenshots `/tmp/mcp-zh.png` and `/tmp/im-zh.png`. Other panel detail prose remains English. |
| 2026-12-17 | Skills/tools/files i18n (P1) | Metadata labels, hints and directory navigation text in the skills, tools and file-browser panels now follow `/lang`. Test: `TestSkillAndToolDetailsChinese`. Remaining panel prose is limited to lower-traffic views. |
| 2026-12-17 | Custom keybindings (P2) | `/keys` opens a searchable shortcut reference (Enter copies the key); `ui.keybindings` in config overrides defaults, disabling the old key and skipping conflicting bindings with a warning. Tests: `TestCustomKeybindingOverridesDefault`, `TestKeybindingConflictIsSkipped`, `TestUIConfigKeybindingsParse`; real kitty screenshot `/tmp/keys-panel.png`. |
| 2026-12-17 | Workspace switcher (P2) | `/workspaces` (alias `/ws`) lists recent workspaces with session counts and active marker; Enter restarts the opentui TUI in that directory while preserving `--tui=opentui`. Tests: `TestWorkspaceSwitcherSelectsWorkspace`, `TestWorkspaceSwitcherUnavailableWithoutProvider`, `TestOpenTUIWorkspacesActiveFirstAndCounts`; real kitty screenshot `/tmp/workspaces-panel.png`. |
| 2026-12-17 | Sidebar project grouping (P1) | `/group project` groups sessions under their project path and shows a `Project: <path>` header with an active marker; `/group recency|none` restores recency/flat grouping. Tests: `TestSidebarGroupsSessionsByProject`; real kitty screenshot `/tmp/sidebar-project-group.png`. |
| 2026-12-17 | Config profile switcher (P2) | `/profiles` lists the default config plus `~/.ggcode/profiles/*.yaml`; Enter restarts with `--config <profile>` while preserving `--tui=opentui`; `--profile <name>` selects a profile at startup. Tests: `TestProfilePathListAndName`, `TestProfileSwitcherSelectsProfile`, `TestProfileSwitcherUnavailableWithoutProvider`, `TestOpenTUIProfilesListsDefaultAndNamed`; real kitty screenshot `/tmp/profiles-panel.png`. |
| 2026-12-17 | Low-traffic panel i18n (P1) | Empty/search hints across checkpoints, cron, plugins/hooks, session search/picker, task board, notifications, history, find and usage follow `/lang`; stats/config/usage and plugin/hook/checkpoint/cron/task/branch detail labels are translated. Test: `TestLowTrafficDetailsChinese`. |
| 2026-12-17 | Inline bookmark notes (P2) | A saved `/note` annotation now appears in the assistant entry header next to `★ bookmarked` as well as in the bookmarks panel. Test: `TestBookmarkNote`. |
| 2026-12-17 | Ctrl+V clipboard image paste | Ctrl+V in the composer attaches clipboard images as pending attachments and falls back to text paste when no image is present; `/image paste` remains. Tests: `TestCtrlVPastesClipboardImage`, `TestCtrlVFallsBackToTextPaste`. |
| 2026-12-17 | Markdown table rendering | GFM pipe tables in assistant markdown now render as aligned, wrapping TextTable rows with column alignment and inline markup stripping; fenced code tables are untouched. Tests: `TestSplitMarkdownTables`, `TestMarkdownTableInsideFenceIgnored`, `TestMarkdownTableRendersInTranscript`. |
| 2026-12-17 | UX journey gaps | Onboarding key status + skip, animated busy placeholder, project-scoped approval allow (`p`), basename project headers, image preview zoom/rotate/reset, broader provider error guidance, and `/help <query>` pre-filter land with focused tests. |
| 2026-12-17 | Warp native image protocol | Warp reports `TERM_PROGRAM=WarpTerminal` with `TERM=xterm-256color`, which did not match upstream detection and silently fell back to half-block cells (blurry thumbnails/preview). ggcode now maps Warp (and `WARP_*` session env) to native Kitty graphics, honors tmux passthrough, and still lets `GGCODE_IMAGE_PROTOCOL` override it. Test: `TestDetectImagePlanRecognizesWarp`. |
| 2026-12-17 | Native image clipping fix | Native Kitty image draws are flushed outside the cell buffer, and partially visible transcript thumbnails could emit placements past the viewport (overlapping the composer and causing terminal scroll/screen corruption). `imageEntryNode` now clips native image bounds to the draw context clip before recording `ImageDraw`, so only visible image cells are flushed. Test: `TestNativeImageDrawClipsToViewport`. |
| 2026-12-17 | Compact image thumbnails + pending attachment card | Transcript image thumbnails are now aspect-sized, capped at 20 cols x 6 rows and left-aligned; pending composer attachments use a distinct Surface/Warning card with a compact thumbnail and a clickable `✕ remove (Del)` control, and Backspace/Delete on an empty composer removes the newest pending image. Tests: `TestImageThumbnailIsSmallAndLeftAligned`, `TestPendingImageCardStyleAndDeletion`. |
| 2026-12-17 | Sticky iTerm2/Sixel inline images | iTerm2 inline images flashed and disappeared because opentui unlocked the cell region right after writing, marking cells dirty so the next tcell `Show` redrew over the image. `stickyImageScreen` keeps the image node region locked until the image moves/disappears, and clears/relocks on payload rewrites. Tests: `TestStickyImageScreenKeepsLocksUntilImageMoves`, `TestStickyITerm2ImagePersistsAcrossFrames`. |
| 2026-12-17 | Suppress background native images under modals | Native images are composited above the cell grid, so transcript/pending thumbnails were still flushed on top of the fullscreen preview. Image nodes outside the active top layer are now skipped while a modal is open; only the preview canvas is flushed. Test: `TestNativePreviewSuppressesBackgroundThumbnails`. |
| 2026-12-17 | Context-ordered images + content dedupe | Session-load image detection no longer appends every image at the transcript tail; detected images are inserted immediately after their source message/tool row. Identical image bytes (even under different filenames) render once: later occurrences become compact `↳ SAME IMAGE ... click to jump` bars that scroll to and highlight the first anchor, both on session load and during streaming tool results. Tests: `TestSetMessagesImageOrderAndContentDedupe`, `TestStreamingDuplicateImagesDedupeOnceAndStayInOrder`, `TestImageAliasClickJumpsToAnchor`. |
| 2026-12-17 | Session lock parity (tui2) | Root startup still runs the HOME-directory warning and config onboarding for every frontend (including `--tui=opentui`), and its resume/auto-load lock check notices flow into the opentui transcript. tui2 now owns the per-session flock for its whole lifetime: new/switch/branch/delete acquire the next lock before releasing the old one, restart/update/workspace/profile exec handoff releases first, and exit releases the lock. Locked sessions show a `⊘` marker + `locked (PID n)` detail in the sidebar and `/sessions`; clicking/Entering one warns with the holder PID (and `fg` / `kill -CONT` / `kill -KILL` guidance when the holder is suspended) without switching. Tests: `TestTUI2SessionLocksSwitchReleasesPrevious`, `TestTUI2SessionLocksAnnotateMarksOtherSessions`, `TestLockedSessionShowsMarkerAndBlocksSwitch`, `TestSessionPickerLockedKeepsPanelOpenAndShowsSuspendedHint`, `TestSessionLockMessageLocalization`. |
| 2026-12-17 | tui2 restart/update handoff | All opentui exec handoffs (`/restart`, `/update`, workspace/profile switch) share one argument builder that preserves `--tui=opentui`, `--config` and `--bypass`, and resume the currently active session rather than the session loaded at startup. `/update` no longer drops into the legacy Bubble Tea UI after restarting. Test: `TestTUI2RestartArgsPreserveFrontendConfigResumeBypass`. |
| 2026-12-17 | opentui default + legacy isolation | `--tui` defaults to `opentui` (`bubbletea`/`legacy` is explicit fallback). Default startup no longer launches Bubble Tea: HOME warning uses `tui2.ConfirmHomeDir`, first-run/`ggcode onboard` uses `tui2.RunOnboardingWizard` (provider/endpoint/custom endpoint/API key/model/mode; key persisted through `keys.env`), and `--resume-picker` opens the native tui2 session picker (`OpenSessionsOnStart`). Tests: `TestHomeWarnDialogContinueAndExit`, `TestOnboardWizardPresetFlow`, `TestOnboardWizardCustomProviderFlow`, `TestOnboardWizardChineseLanguageAndCancel`, `TestOpenSessionsOnStartOpensNativePicker`, `TestNormalizeTUIFrontend`, `TestTUIFlagDefaultsToOpenTUI`, `TestApplyOnboardingOutcomePresetPersistsKeyAndSelection`, `TestApplyOnboardingOutcomeCustomProvider`; tmux checks: default launch, fresh-HOME wizard -> shell restart, physical-HOME warning dialog, `--resume-picker`, `--tui=bubbletea` fallback. Migration notes: the legacy Bubble Tea TUI was deleted in Phase 3 D2 (v1.3.311); the retirement audit is in `docs/archive/reviews/tui2-retirement/`. |
| 2026-12-17 | Loaded-session thinking collapsed by default | Restoring/switching to a session no longer expands historical reasoning blocks: `entryFromMessage` creates reasoning/thinking entries collapsed (`Expanded=false`), so the header shows `click to expand` and the body stays hidden until clicked. Test: `TestLoadedSessionThinkingIsCollapsedByDefault`. |
| 2026-12-19 | Image dedupe across encodings of one capture | The byte-level dedupe still rendered a screenshot twice when one tool call wrote the capture and a converted copy of it (`shot.sh vm-5.png; sips -Z 1400 vm-5.png --out vm-5.jpg`): same picture, different bytes. Files with the same name stem in the same directory detected for the SAME parent entry now fold into one image plus a `SAME IMAGE ... identical to <anchor>` jump bar. The stem rule is scoped to one tool call, so a later re-capture of the same file name still renders as the new picture. Tests: `TestSetMessagesSameStemInOneToolCallDedupes`, `TestSameStemAcrossToolCallsIsNotAnAlias`, `TestStreamingSameStemInOneToolCallDedupes`. |
| 2026-12-20 | Real native thumbnails, no per-frame file stats | Scrolling a transcript with screenshots lagged because opentui's `flushImages` re-sends every visible native image whose bounds moved: `imageDrawSignature` hashed the full file, `EncodeKitty` base64-encoded it and the pty carried megabytes per frame, which the terminal then decoded again. Transcript thumbnails (`imageEntryNode` with rows > 0) now hand the protocol a PNG downscaled once per size to the thumbnail's pixel box (`encodeThumbPNG`, 16x32 px per cell for HiDPI, capped at 640 px) and cached on the entry (`thumbPNG`); the decoded bitmap is released afterwards on native shells (`releaseBitmapIfNative`); the fullscreen preview keeps the full payload. The cache key (a `stat`) is computed once per node instead of on every frame, header dimensions are cached per key (`imageDimensions`), and the half-block fallback reuses sampled cells (`halfCells`) instead of sampling the bitmap per frame. Tests: `TestNativeTranscriptScrollFlushesRealThumbnails` (one scrolled frame with three Retina screenshots: 147 KB instead of 2.3 MB, bitmaps released), `TestEncodeThumbPNGKeepsAspectAndOpaqueBytes`, `TestHalfBlockCellsCacheReusesSampledBitmap`, `TestImageDimensionsCachedPerKey`; benchmark `BenchmarkNativeFramePayloadCost`. |
| 2026-12-21 | Re-place instead of re-send (go-opentui v0.4.10) | Real thumbnails cut the payload, but go-opentui's `flushImages` still hashed every visible payload for the frame signature on each frame whose images moved, ran `d=A` + `a=T` for all Kitty images, re-quantised Sixel every frame and slept 20 ms per iTerm2 image per frame. go-opentui v0.4.10 keys the signature on payload identity, transmits a Kitty image once and re-places it with `a=p` (`d=i` for images that left), caches Sixel payloads, and defaults the iTerm2 settle to zero (`OPENTUI_ITERM2_SETTLE_MS` restores it). `Plan.KittyPlace` gates `a=p` to kitty/Ghostty/WezTerm (also through tmux); the Warp plan ggcode builds stays without it and keeps the old contract. `ProbeTmux` now also reads window-scope `allow-passthrough` (tmux 3.8 prints nothing for `show-options -pv`), so passthrough-only-window setups no longer fall back to half-block cells. Verified in real kitty 0.51 (transmit once, placement follows, `d=i` removes) and iTerm2 3.7.11 (30 back-to-back images, no settle). Test: `TestDetectImagePlanRecognizesWarp`. |
| 2026-12-21 | Centered welcome hint for an empty session | A new session showed a blank transcript pane whenever a startup notice (a disabled-feature hint) was the only entry, because `updateTranscriptVisibility` hid the welcome as soon as `len(entries) > 0`; the old welcome was also a dense wrapped markdown list rather than a few readable lines. The welcome is now a DrawFunc block (`welcome.go`): wordmark + tagline, a bold headline, three shortcut lines and a `/help` pointer, centered in the pane; each line picks the longest variant that fits the width (`welcomeLines`), zh via `trUI`. `conversationStarted` treats `EntrySystem` rows as not-a-conversation, so notices stay on top at their natural height (`layoutNotices`, re-synced by the UI ticker) while the hint is centered below; the list returns to `FlexGrow 1` / auto height with the first message. Verified in real kitty (tmux): new session -> hint under the notice; first message against a local fake OpenAI endpoint -> hint gone; `/clear` -> hint back. Tests: `TestWelcomeHintShowsUnderStartupNotices`, `TestWelcomeHintHidesAfterFirstMessage`, `TestWelcomeHintPicksVariantsThatFit`, `TestWelcomeHintFollowsLanguage`. |
| 2026-12-21 | Memory: native leak fixed, restore footprint bounded, `/mem` from the keyboard | Seats at 1-6 GB in Activity Monitor were not a Go-heap problem: `heap <pid>` showed 78-85 million `NSError`/`__NSMallocBlock__`/semaphore nodes (4.6-5.1 GB) in the malloc zone of the two biggest processes while their Go heap was ~50 MB - the macOS screen bridge (`internal/screen/mac/bridge_darwin.m`) ran its ScreenCaptureKit calls on cgo threads without an autorelease pool, so each failed grab leaked its error, completion block and semaphore and each retry rebuilt the shareable-content graph (`scripts/dev/malloc-probe`: 227 nodes per grab, 158 per failing grab; now 2 and 1). A restored 870 MB session additionally sat at 1.78 GB with 1.55 GB compressed for hours: `loadSession` copied every line twice and the freed pages were only returned at the 30-minute memreclaim tick, after the compressor had swallowed them; the loader now decodes in place and `runOpenTUI` calls `memreclaim.ReclaimIfIdle(64 MB)` right after the restore (262 MB footprint, 0 compressed, measured on the same session). The decoded-image cache is also bounded by bytes (256 MB) on non-native protocols, and `/mem` (`/mem dump`, `/mem gc`) exposes the Go heap, the C allocator, the footprint and the image cache from the running shell; the sampler records the same native block. Tests: `TestGrabberCaptureDoesNotLeakNativeMemory` (fails on the old bridge), `TestImageCacheBudgetEvictsByBytes`, `TestMemSlashSummaryDumpAndUsage`, `TestIdleOfSubtractsReleased`, `TestReclaimIfIdleThreshold`. |

## Queued follow-ups (2026-12-17)

- Queued prompts are now drained through `Agent.SetInterruptionHandler` at each LLM iteration boundary and mid-tool checkpoint, matching the legacy TUI interjection path. They are no longer parked until the entire multi-step run finishes; the UI row is marked delivered and the queue remains thread-safe for the agent goroutine. Test: `TestShellQueuedPromptInjectedAtLLMTurnBoundary`.
