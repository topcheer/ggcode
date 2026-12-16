# tui2 UX audit (2026-12-17)

The opentui shell is no longer a spike. This is the current user-facing
baseline and the prioritized backlog for making it a complete daily driver.

## User journeys

| Journey | Current state | Gaps |
|---|---|---|
| First run | 3-step onboarding (model, mode, theme) when `OnboardingRequired`; `/onboard` reopens it | No API-key validation feedback inside the picker; no "skip and explore" affordance |
| Daily chat | Composer, queueing, Ctrl+C cancel/quit state machine, history, find | No draft persistence; busy placeholder is text-only |
| Tool approvals | Preview + `y`/`a`/`n`/`Esc` | No "always allow this project" distinction beyond tool name |
| Sessions | Sidebar, Alt+Up/Down, `/sessions`, `/search`, rename/pin/delete | No grouping/filter by project or age; sidebar footer only shows workspace/branch |
| Images | Auto-detect, thumbnails, fullscreen preview, native Kitty/iTerm2/Sixel, half-block fallback | Preview has no previous/next navigation; no keyboard shortcut before this slice |
| Customization | `/model`, `/mode`, `/theme`, `/lang`, `/config`, `/onboard` | Panel strings remain mostly English; full i18n parity is open |
| Recovery | Retry, compact, checkpoints, `/debug`, error rows | No guided recovery for provider auth/quota errors |
| Help | `/help`, Ctrl+P palette, inline slash suggestions | Help is a static document; no search/filter |

## What is strong

- One mental model: header, sidebar, transcript, composer, status bar.
- Keyboard-first: every major action has a shortcut and a palette entry.
- Safe fallbacks: images degrade to half-block; panels close with `Esc`/`Ctrl+C`.
- Session context is visible: model in the header, mode/context in the status
  bar, workspace and branch in the sidebar footer.
- Fast paths: virtualized transcript, cached image thumbnails, cached image plan.

## Implemented in this slice

- Sidebar workspace + git branch label, read without invoking `git`.
- `Alt+I` previews the newest image; palette command "Preview latest image".
- `Alt+C` copies the last assistant response.
- `/onboard` reopens setup after first run.
- Help/welcome text updated; tests cover all four additions.
- Fixed two test-only callback/UI races (`lifecycle_test.go`, `slash_test.go`).

## Prioritized remaining work

### P0 — complete daily-driver gaps

1. **Help search/filter**: make the 90-line help document findable; add a
   filter field and jump-to-section behavior.
2. **Image preview navigation**: when several images exist, `←/→` should move
   between them and the title should show `2 of 5`.
3. **Full i18n for panel titles and common actions**: `/lang` currently swaps
   core chrome only; users switching to Chinese still hit English panel text.
4. **Provider error recovery**: map 401/403/429 to a next step (login, quota,
   retry) instead of only showing a raw error row.

### P1 — polish

- Group sidebar sessions by project/recency and add a filter.
- Draft persistence per session (restore an unsent composer draft after restart).
- Toast history / notification inbox for missed events while scrolled up.
- Command palette recent actions and keyboard hints for each entry.
- Accessibility audit: focus order, contrast, screen-reader labels for
  decorative glyphs, and a documented `--plain` fallback.

### P2 — power-user depth

- Multiple workspaces/profiles with a fast switcher.
- Custom keybindings persisted in config.
- Theme editor with live preview.
- Transcript annotations/bookmarks and jump-back navigation.

## Verification baseline

- `go test -tags goolm ./internal/tui2 ./cmd/ggcode`
- `go test -race -tags goolm ./internal/tui2`
- `go vet -tags goolm ./internal/tui2 ./cmd/ggcode`
- Real-terminal checks on kitty, tmux passthrough, iTerm2, and the Mac mini
  SSH bench; see `PARITY_AUDIT.md` for the evidence log.
