# TUI default migration (opentui first)

Date: 2026-12-17

The default and only interactive frontend is **opentui** (`internal/tui2`,
built on `go-opentui`). The legacy Bubble Tea REPL was removed from the binary
in v1.3.337 (tui2-retirement Phase 3 D1); `--tui` stays registered as a
deprecated no-op so restart/update handoffs from older installs keep working,
and `--tui=bubbletea` / `--tui=legacy` fail with a message that names the two
remaining frontends (default opentui, `--plain`). The `internal/tui` package
itself is deleted in Phase 3 D2.

## Current status

- `--tui` is deprecated: `normalizeTUIFrontend` accepts ""/`opentui` as a
  no-op and rejects `bubbletea`/`legacy` and unknown values with the
  removal message (`TestNormalizeTUIFrontendRemovedBubbleTeaNamesTheAlternatives`).
- The default startup path no longer launches Bubble Tea programs:
  - HOME-directory warning: native `tui2.ConfirmHomeDir` dialog.
  - First-run setup and `ggcode onboard`: native `tui2.RunOnboardingWizard`
    (language, provider/endpoint or custom endpoint, API key, model, permission
    mode); the cmd layer applies the result and persists keys through
    `AddEndpoint` -> `keys.env`.
  - `--resume-picker`: native tui2 session picker opened on shell start
    (`Options.OpenSessionsOnStart`).
  - `/restart`, `/update` and workspace/profile switches: `tui2RestartArgs`
    preserves the config path, bypass and the active session; no frontend
    flag is passed any more (opentui is the default, `--tui=opentui` from an
    older handoff is a no-op).
  - IM outbound mirror (`cmd/ggcode/tui2_im_emit.go`): the opentui shell feeds
    every stream event, prompt, turn error, cron firing and `ask_user` question
    into an `im.IMEmitter` with the legacy TUI's emission contract (tool status,
    tool results by `output_mode`, round summaries, prompt echo with origin
    exclusion, errors, question cards and answer summaries). The IM bridge also
    routes remote replies to an open questionnaire and registers the instance
    for auto-mute, matching `internal/tui`. Before this the adapters were online
    and inbound reached the agent, but nothing was ever pushed back.
- Transcript UX carried over from the legacy TUI:
  - Transient provider/agent notices (`[Retry n/m…]`, stream stall, rate-limit
    backoff) rewrite one status row per turn instead of appending a row per
    attempt; any other row in between starts a new one.
  - Scrolling away from the newest row shows a `↓ Latest` hotspot anchored to
    the transcript's bottom-right corner. It is synced by a 150 ms UI ticker
    because wheel and scrollbar scrolls are handled inside `VirtualList`;
    clicking it (or `Alt+End`) returns to the bottom and resumes following.
- Remote-surface parity with the legacy TUI (review follow-ups):
  - Inbound images are no longer dropped: WebUI chat uploads, mobile tunnel
    pictures and IM attachments go through `Shell.SubmitExternalContent`,
    become pending attachments like a pasted image and travel with the turn
    (an image-only message starts a turn with a neutral prompt).
  - Questionnaires (`ask_user`) are published to the mobile share and the
    browser tabs (`tui2AskUserBridge`) and resolved through
    `ResolveAskUserRemote` / the WebUI interaction responder; a cancelled
    dialog also notifies IM channels so their cards close. Stale ids are
    ignored so a late answer cannot resolve the next questionnaire.
  - Tunnel `language`/`theme`/`server_ack` commands are wired, and a remote
    mode change runs on the UI thread (`SetPermissionModeExternal`) so the
    header refreshes with the backend.
  - A failed session switch rolls the sidebar/header back to the session the
    backend still serves, reports the cause to remote callers, and a successful
    switch rebinds the swarm manager to the new session.
  - Mobile share parity: the run status (busy while streaming, idle
    `done`/`error` on completion) is pushed to the share (`tunnelRunState`)
    like the legacy TUI's `HandleRunState`, so a connected phone no longer
    sits on "ready" forever; a session switch while sharing re-prepares the
    online broker (`PrepareOnlineShare`) so the phone follows the new session
    instead of filtering out every event as foreign; the join snapshot reads
    model/mode live. With several phones in one room the relay stays in the
    fan-out path even after a P2P channel is confirmed (see
    `docs/design/p2p-direct-connection.md`), so every client receives every
    event instead of only the one holding the DataChannel.
  - IM approval replies received before the prompt appeared, or a bare `y`/`n`
    right after a prompt closed, are dropped with a notice instead of
    approving the next request.
  - Cron prompts and remote prompts arriving during a context compaction are
    queued (or skipped with a reason for the sender); goroutines launched by
    the shell go through `safego`, and a panicking compactor, usage fetch or
    backend turn resets the shell's busy flags instead of wedging the UI.
- No startup path launches a Bubble Tea program any more (v1.3.337,
  tui2-retirement Phase 3 D1): the legacy REPL fork, its WebUI/IM/A2A bridge
  wiring, the Bubble Tea onboarding entry (`runOnboardAndRestart`), the
  Bubble Tea `--resume-picker` (`resume_picker.go`) and the Bubble Tea HOME
  warning are gone from `cmd/ggcode`, which no longer imports `internal/tui`
  (`TestCmdGgcodeNoLongerImportsLegacyTUI`). The plain/dumb-terminal paths use
  `confirmHomeDirPlain` and the plain i18n catalog in `cmd/ggcode`.
- `internal/tui` itself is still compiled until Phase 3 D2 deletes it (only
  `internal/citestselect` still names it). Its tests are intentionally
  excluded from CI. When changing it, run `go test -tags goolm
  ./internal/tui/...` manually.

## Remaining work to remove Bubble Tea

1. ~~Extract shared language/plain-i18n helpers out of `internal/tui` so
   `cmd/ggcode/plain*.go` no longer imports the legacy package.~~ Done
   (Phase 0 B2 + Phase 3 D1).
2. ~~Remove the legacy fork, onboarding entry, picker and HOME warning from
   `cmd/ggcode`.~~ Done (Phase 3 D1, v1.3.337).
3. Phase 3 D2: delete `internal/tui`, fix `internal/citestselect`'s
   `legacyTUIBase` (Phase 0 B4), `go mod tidy` the `charm.land/bubbletea`,
   `bubbles` and `lipgloss` requirements, and update the docs that still
   describe the legacy tree.
