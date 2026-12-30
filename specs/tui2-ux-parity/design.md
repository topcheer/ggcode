# tui2 UX Parity & Polish — Design

Feature: `tui2-ux-parity` · Status: DRAFT for approval · Depends on: `requirements.md`

## 1. Design goals and constraints

The design must make tui2 feel like a deliberate upgrade, not a port. It therefore:

- keeps the existing opentui node tree and rendering primitives;
- reuses the legacy semantics for `$`/`!`, `#`, and `@` instead of inventing new ones;
- extracts shared mention/command helpers instead of importing the legacy Bubble Tea package (avoiding a `tui` → `tui2` dependency cycle);
- makes keyboard operation the primary path and mouse an accelerator;
- keeps every new state observable and testable through the existing simulation-screen harness.

## 2. Current integration points

- Composer: `Shell.buildComposer` creates a `widgets.Textarea` and a separate `❯` prompt node. `Shell.Submit` is the single submit path; it currently handles slash commands and chat turns.
- Slash completion: `slash_complete.go` owns a one-line suggestion bar and `handleSlashNavKey` for Up/Down/Tab.
- Panels: `openListPanel` builds a dialog with filter input, selectable list, detail pane, action buttons, and Esc/PgUp/PgDn handling. Most panels already use it; some custom panels have their own nodes.
- Backend/runtime: `toolpkg.CommandJobManager` already provides detached/streamed command jobs; `lanchat.Hub` already provides LAN chat participants and send methods. `cmd/ggcode/tui2_open.go` wires tui2 options to runtime services.
- Legacy mention helpers: `internal/tui/completion.go` contains `DetectMention`, `CompleteMention`, `ExpandMentions`, budgeted directory/fuzzy search, and workspace-confinement checks.

## 3. Architecture

```text
┌────────────────────────────────────────────────────────────────────┐
│ tui2 Shell                                                         │
│                                                                    │
│  Composer ──KeyFunc──► ComposerMode state machine                  │
│     │                    │  normal / shell / chat                  │
│     │                    ├─ shell ──► ShellCommandRunner ──► jobs  │
│     │                    ├─ chat  ──► LANChatSink ──► lanchat.Hub  │
│     │                    └─ normal ─► Submit (existing)            │
│     │                                                               │
│     ├─ "@" ──► MentionPicker ──► shared internal/filemention        │
│     │                  └─ chat mode ──► participant picker          │
│     │                                                               │
│  Panels ──► listPanel / custom dialogs ──► PanelKeyboardContract    │
│  Sidebar ─► hotspots ──► same panel open/close/focus paths          │
│  Help / palette / status ──► discoverability                        │
└────────────────────────────────────────────────────────────────────┘
```

### 3.1 Composer mode state machine

New file: `internal/tui2/composer_mode.go`.

```go
type composerMode uint8

const (
    composerNormal composerMode = iota
    composerShell
    composerChat
)
```

State on `Shell`:

```go
composerMode      composerMode
composerPrompt    *widgets.Text // existing "❯" node, promoted to a field
shellRun          *shellRunState
lanChat           LANChatSink
mentionPicker     *mentionPickerState
```

Rules:

- `$` or `!` on an empty normal composer enters `composerShell`, consumes the key, sets prompt `$ `, sets a localized placeholder, and keeps focus in the textarea.
- `#` on an empty normal composer enters `composerChat`, consumes the key, sets prompt `# `, sets a localized placeholder, and keeps focus.
- `@` in normal mode opens the file mention picker. In chat mode it opens the participant picker. The key is consumed; the picker owns query typing until it closes.
- `Esc` order: close picker/suggestion first; then cancel a running shell job; then leave shell/chat mode; then existing run-cancel behavior.
- `Enter` routes by mode: shell → runner; chat → LAN sink; normal → existing `Submit`.
- Mode changes update prompt, placeholder, status hint, and draft persistence key (shell/chat drafts are not persisted as normal prompts).
- `Ctrl+C` while a shell command is running cancels the command first; a second press leaves shell mode.

Key interception is added to the existing composer `KeyFunc` wrapper before slash/history handling, so it composes with the current behavior.

### 3.2 Shell command runner

New file: `internal/tui2/shell_command.go`.

```go
type shellRunState struct {
    id          int
    command     string
    cancel      context.CancelFunc
    entry       *Entry
    output      strings.Builder
    running     bool
    status      string
}
```

- Uses `toolpkg.NewCommandJobManager(toolpkg.NearestLiveDir(workDir))` and `Start`/`Wait`, matching `internal/tui/shell_mode.go`.
- Streams chunks to the UI thread through the existing `s.ui(...)` pattern; appends output to a dedicated `EntryShell` row (see §4).
- Enforces one active shell command at a time and rejects a second submission with a system notice.
- On completion, records success/failed/cancelled and keeps output readable.
- `Esc`/`Ctrl+C` cancels the context and marks the entry cancelled.
- The command is added to prompt history so Up/Down can recall it.

### 3.3 LAN chat sink

New file: `internal/tui2/lan_chat.go`.

tui2 must not import the legacy `tui` package. Define a small interface in tui2 and adapt the real hub in `cmd/ggcode/tui2_open.go`:

```go
type LANChatParticipant struct {
    NodeID    string
    HumanNick string
    AgentNick string
    Online    bool
    Team      string
}

type LANChatSink interface {
    Available() bool
    Participants() []LANChatParticipant
    SendBroadcast(text string) error
    SendDirect(nodeID, role, text string) error
    TakeUnread() (nick, role string, ok bool)
}
```

- Add `LANChat LANChatSink` to `tui2.Options`; wire it from the existing `deps.lanchat`/hub in `tui2_open.go`.
- `#` enters chat mode; `@` opens the participant picker; Enter sends broadcast or DM.
- Chat messages render as `EntryChat` rows with `#` marker and `[Broadcast]`/`[DM → nick]` header.
- If the sink is unavailable, show an actionable system entry and leave the composer usable.

### 3.4 Mention/file picker

New shared package: `internal/filemention` (extracted from `internal/tui/completion.go`):

```go
type Candidate struct {
    Path  string // workspace-relative
    IsDir bool
}

func DetectMention(value string, cursor int) (active bool, prefix string)
func CompleteMention(prefix, workDir string, fuzzy FuzzySearcher) []string
func ExpandMentions(text, workDir string) (string, error)
type FuzzySearcher func(query string, maxResults int) []string
```

- Move `DetectMention`, `CompleteMention`, `ExpandMentions`, `readDirBudgeted`, `recursiveFuzzySearchBudgeted`, and workspace-confinement helpers into this package; make legacy `internal/tui` call it. Keep behavior identical.
- New tui2 file: `internal/tui2/mention_picker.go`.
- Picker UI reuses `openListPanel`:
  - `@` opens a modal picker with a filter field; initial items are top-level workspace entries (directories first, then files).
  - Typing filters through `CompleteMention`/fuzzy search; directories can be entered with Enter/Right; `..`/Backspace at empty query navigates up.
  - Enter inserts `@relative/path ` at the saved composer cursor; Tab completes a directory or unique candidate; Esc closes without changing the composer.
  - The picker stores the composer value/cursor before opening and restores it on close; focus returns to the composer.
  - Chat mode uses the same picker shell with participant items from `LANChatSink`.
- The picker has loading/empty/error states, bounded search, and a visible "↑↓ select · Enter insert · Esc cancel" hint.

### 3.5 Entry model additions

New kinds in `entry.go`:

```go
EntryShell
EntryChat
```

Fields:

```go
type Entry struct {
    // existing fields...
    ShellCommand string
    ShellOutput  string
    ShellStatus  string // running/success/failed/cancelled
    ChatKind     string // broadcast/dm
    ChatTarget   string
}
```

- `EntryShell` marker `$`, role color by status; header `$ command · status`; body streams output (muted, wrapped, capped); click toggles full output.
- `EntryChat` marker `#`, header `[Broadcast]` or `[DM → nick]`; body is the message text.
- Update every exhaustive switch: role color, marker glyph, body height, background, build row, export/transcript Markdown, find/search text, image detection (ignore), and info counts.
- No role words are introduced; markers carry the role.

### 3.6 Panel keyboard contract

Enhance `listPanel` and custom panels with a shared contract:

- Every panel gets an explicit initial focus target: filter input, first list row, or first action.
- Every panel handles: Up/Down, Home/End, PgUp/PgDn, Enter, Esc, Tab/Shift+Tab (when focus moves), and typing to filter.
- Every action has a visible shortcut or appears in the panel hint.
- `OnClose` always restores composer focus and clears panel-specific state.
- Global shortcuts are suppressed while a modal layer is open, except explicit panel keys.
- Mouse click selects the same item/activates the same action as Enter; hover never changes selection permanently.

New test helper: `internal/tui2/panel_keyboard_test.go`:

```go
func testPanelKeyboard(t *testing.T, open func(), isOpen func() bool, wantFocus func() bool)
```

Table-driven tests open every panel with fake providers, assert focus, press Up/Down/Esc, and assert closure + composer focus. Panels requiring special state get dedicated tests.

### 3.7 Panel/UX audit matrix

New doc: `internal/tui2/UX_MATRIX.md` (or extend `docs/archive/reviews/tui2-retirement/PARITY_AUDIT.md` (archived)):

| Panel | Entry points | Keyboard map | Mouse actions | Loading/empty/error | Refresh | Focus return | Status |
|---|---|---|---|---|---|---|---|

Every panel gets a row; every legacy command gets a mapping. The matrix is the acceptance ledger for R5.

### 3.8 Discoverability

- Update `welcomeText`, `help.go`, `help_zh.go`, `palette_hints.go`, and composer placeholders to document:
  - `$`/`!` shell mode;
  - `#` LAN chat;
  - `@` file picker;
  - panel navigation (arrows, Enter, Esc, PgUp/PgDn, filter);
  - mouse is optional.
- Add palette actions for "Shell command", "LAN chat", and "Insert file mention" so mouse users can discover them too.
- Add a status/hint line while a mode is active, including how to exit.

## 4. Data/state and error handling

| Case | Behavior |
|---|---|
| Shell command start fails | System entry with actionable error; composer stays in shell mode; command preserved. |
| Shell command already running | Reject second command with system notice; do not queue. |
| Shell command cancelled | Mark entry cancelled; keep partial output; return to shell mode. |
| LAN chat unavailable | System entry "LAN chat unavailable"; composer remains usable. |
| LAN send fails | System entry with target/error; do not lose the typed message. |
| Unknown `@nick` | System entry "Unknown user: @nick"; keep chat draft. |
| File picker no matches | Empty state with query and Esc hint; no insertion. |
| File outside workspace / binary / oversize | Skip or mark as skipped, matching legacy limits. |
| Panel provider unavailable | Panel shows empty/error state and a close path; no crash. |
| Focus loss after panel close | Always return to composer; if composer unavailable, focus root. |

All errors are surfaced as transcript system entries and/or toasts, never silent logs. New user-facing strings go through `s.trUI` and get en/zh entries.

## 5. Testing strategy

- **Unit/simulation tests** for composer mode transitions, prompt/placeholder updates, Enter/Esc routing, and history.
- **Shell runner tests** using a fake command job manager or a real `echo` command in a temp dir; assert streaming, completion, cancel, single-run guard, and error paths.
- **LAN chat tests** with a fake sink; assert broadcast/DM, unavailable, unknown mention, unread prefill, and focus return.
- **Mention picker tests** in a temp workspace; assert directory navigation, filtering, insertion at cursor, Esc restore, binary/oversize handling, and chat participant mode.
- **Panel keyboard matrix tests** for every registered panel; assert open/close/focus and at least one keyboard action.
- **Rendered-layout tests** at compact (80×24) and tall (120×40) sizes for sidebar, transcript spacing, and panel alignment.
- **Real binary smoke test** after rebuild: `$ echo ok`, `#` with no hub, `@` picker open/cancel, one panel keyboard flow, mouse+keyboard equivalence.
- **No-regression check**: run the full `go test -tags goolm ./...`, `go vet`, `gofmt`, and the existing tui2/cmd suites; compare legacy command/panel coverage in the UX matrix.

## 6. Rollout plan

1. **Baseline**: merge PR #6070; capture screenshots at 80×24 and 120×40.
2. **Input modes**: implement composer state machine + shell runner + LAN chat sink; tests.
3. **Mention picker**: extract shared helper; implement picker; tests.
4. **Panel contract**: add keyboard helper/tests; fix each panel found lacking.
5. **Discoverability/visual polish**: help, palette, placeholders, spacing, i18n.
6. **No-regression validation**: full suites, binary smoke, UX matrix sign-off.
7. **Follow-up**: address any remaining accepted gaps from the matrix in separate PRs.

## 7. Risks and mitigations

| Risk | Mitigation |
|---|---|
| Import cycle between tui2 and legacy tui | Extract shared helpers into `internal/filemention`; adapt legacy. |
| Shell commands bypass permission prompts (legacy behavior) | Preserve legacy semantics but document; optionally add a confirmation setting later. |
| Picker search freezes UI | Keep budgeted scan/fuzzy helpers; run heavy work off UI thread if needed. |
| New entry kinds break export/find | Add exhaustive switch tests and update every consumer in the same change. |
| Panels regress keyboard behavior | Add panel keyboard matrix before visual changes; run on every PR. |
| Mouse-only actions sneak in | Add a lint/test that every actionable node has a keyboard path or documented exception. |
| Visual changes clash with terminal themes | Test dark/light/high-contrast and compact/tall layouts. |
