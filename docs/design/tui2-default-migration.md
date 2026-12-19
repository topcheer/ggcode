# TUI default migration (opentui first)

Date: 2026-12-17

The default interactive frontend is **opentui** (`internal/tui2`, built on
`go-opentui`). `--tui=bubbletea` (alias `--tui=legacy`) keeps the old Bubble Tea
REPL available as a fallback and as reference implementation while the tea
logic is removed. The end state is to delete the Bubble Tea wiring entirely.

## Current status

- `--tui` defaults to `opentui`; `normalizeTUIFrontend` rejects unknown values
  and routes only explicit `bubbletea`/`legacy` to the old REPL.
- The default startup path no longer launches Bubble Tea programs:
  - HOME-directory warning: native `tui2.ConfirmHomeDir` dialog.
  - First-run setup and `ggcode onboard`: native `tui2.RunOnboardingWizard`
    (language, provider/endpoint or custom endpoint, API key, model, permission
    mode); the cmd layer applies the result and persists keys through
    `AddEndpoint` -> `keys.env`.
  - `--resume-picker`: native tui2 session picker opened on shell start
    (`Options.OpenSessionsOnStart`).
  - `/restart`, `/update` and workspace/profile switches: `tui2RestartArgs`
    preserves `--tui=opentui`, config path, bypass and the active session.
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
- Legacy paths that still intentionally use Bubble Tea:
  - `--tui=bubbletea` (REPL, HOME warning, onboarding, resume picker).
  - `--plain` / dumb-terminal startup still calls `tui.ConfirmHomeDirPlain` and
    plain-mode i18n helpers from `internal/tui` (no Bubble Tea event loop, but
    the package is still imported).
  - `internal/tui` itself remains compiled because the fallback is available at
    runtime. Its tests are intentionally excluded from CI; the package is still
    compiled and vetted. When changing the fallback, run
    `go test -tags goolm ./internal/tui/...` manually.

## Remaining work to remove Bubble Tea

1. Extract shared language/plain-i18n helpers out of `internal/tui` so
   `cmd/ggcode/plain*.go` no longer imports the legacy package.
2. Move the remaining legacy calls behind an explicit legacy adapter/build tag
   (keeping the old sources as reference), then remove the `internal/tui`
   dependency from the default binary.
3. Delete `internal/tui` and the `charm.land/bubbletea`, `bubbles` and
   `lipgloss` module requirements once opentui parity is signed off.
