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
