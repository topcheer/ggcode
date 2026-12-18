# tui2 UX Matrix

Status legend: **done** = keyboard path verified; **partial** = usable but a gap remains; **todo** = audit not completed. This file is the acceptance ledger for `specs/tui2-ux-parity/requirements.md` R5 and the task list in `tasks.md` T5.

## Composer and global input

| Surface | Entry points | Keyboard map | Mouse | Loading/empty/error | Focus return | Status |
|---|---|---|---|---|---|---|
| Normal composer | focus, `Ctrl+L` clear | type, Enter, Ctrl+J, Esc, Up/Down history | click, drag select | busy/idle placeholder | composer | done |
| Shell mode | `$` or `!` on empty composer | Enter run, Esc exit/cancel, Ctrl+C cancel | none | start failure, already-running, cancelled, failed | composer | done (sim tests) |
| LAN chat mode | `#` on empty composer | Enter send, `@` picker, Esc exit | none | unavailable, send failure, unknown user | composer | done (fake sink tests) |
| File mention picker | `@` in normal composer | type filter, Up/Down, Enter insert/open, Backspace up, Esc close | click item/button | empty/unreadable/oversize | composer | partial (cursor insertion is append-only) |
| LAN mention picker | `@` in chat mode | type filter, Up/Down, Enter insert, Esc close | click item/button | unavailable/empty | composer | done (sim tests) |
| Slash completion | `/` in composer | Up/Down, Tab/Enter, Esc | none | no matches | composer | done |
| Prompt history | Up/Down in composer | Up/Down, Enter | none | empty | composer | done |
| Command palette | `Ctrl+P`, `/palette` | type, Up/Down, Enter, Esc | click | no matches | composer | done |
| Global keys | anywhere | Ctrl+B/F/N/P/R, Alt+M/E/F/T/B/I/C/G | n/a | modal suppression | prior focus | partial (panel audit pending) |

## Panels and dialogs

| Panel | Entry points | Keyboard map | Mouse | States | Focus return | Status |
|---|---|---|---|---|---|---|
| Sessions | sidebar, `/sessions`, Alt+↑/↓ | Up/Down, Enter, Esc, filter | click row/action | empty/loading/error | composer | partial |
| Session picker | startup `--resume-picker` | Up/Down, Enter, Esc, filter | click | empty | composer | partial |
| Session search | `/search`, panel action | type, Up/Down, Enter, Esc | click | empty/inflight/error | composer | partial |
| Session info | `/info` | Esc, arrows/scroll | click | missing fields | composer | partial |
| Rename/delete session | sidebar actions, `/rename`, `/delete` | type, Enter, Esc, confirm | click | error | composer | partial |
| Branches | `/branches` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Checkpoints | `/checkpoints` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Files / diff | `/files`, `/diff`, `@` picker | Up/Down, Enter, Backspace, Esc, filter | click | empty/unreadable | composer | partial |
| Find in transcript | `Ctrl+F`, `/find` | type, Enter, Esc, next/prev | click | no match | composer | partial |
| History | `Ctrl+R`, `/history` | type, Up/Down, Enter, Esc | click | empty | composer | partial |
| Bookmarks | `/bookmarks`, Alt+B | Up/Down, Enter, Esc, filter | click | empty | composer | partial |
| Help | `/help`, `?` | scroll, Esc | click links | n/a | composer | partial |
| Keybindings | `/keybindings` | Up/Down, Enter, Esc, filter | click | empty/conflict | composer | partial |
| Settings | `/config`, `/settings` | form navigation, Ctrl+S, Esc | click | validation error | composer | partial |
| Theme picker | `/theme` | Up/Down, Enter, Esc | click | missing theme | composer | partial |
| Language picker | `/lang` | Up/Down, Enter, Esc | click | unavailable | composer | partial |
| Model picker | Alt+M, `/model` | Up/Down, Enter, Esc, filter | click | no models | composer | partial |
| Profiles | `/profiles` | Up/Down, Enter, Esc | click | empty | composer | partial |
| Workspaces | `/workspaces` | Up/Down, Enter, Esc | click | empty | composer | partial |
| MCP | `/mcp` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| MCP form | MCP action | form navigation, Ctrl+S, Esc | click | validation error | MCP panel | partial |
| IM | `/im` (unified workbench; `/qq`, `/telegram`, ... are focused filters) | Up/Down, Enter mute, `n` add, `e` edit, `b` bind/rebind, `q` QR, `m` mute, Ctrl+D, Esc, filter | click | empty/error | composer | done (workspace-scoped; add/edit/delete + inbound pairing code modal + auto-close on bind) |
| IM form / platform picker | IM action | form navigation, Ctrl+S, Esc | click | validation error | IM panel | done (unified panel returns to `/im`) |
| Skills | `/skills` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Tools | `/tools` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Plugins | `/plugins` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Hooks | `/hooks` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Cron | `/cron` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Cron form | Cron action | form navigation, Ctrl+S, Esc | click | validation error | cron panel | partial |
| Tasks | `/tasks` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Agents | `/agents` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Swarm | `/swarm` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Subagents | `/subagents` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Context | `/context` | Up/Down, Enter, Esc, filter | click | empty/error | composer | partial |
| Goal | `/goal` | Up/Down, Enter, Esc | click | empty/error | composer | partial |
| Stats | `/stats` | scroll, Esc | click | empty | composer | partial |
| Usage | `/usage` | scroll, Esc | click | loading/error | composer | partial |
| LAN chat report | `/lanchat` | scroll, Esc | click | unavailable | composer | partial |
| Impersonate | `/impersonate` | scroll, Esc | click | unavailable | composer | partial |
| Stream | `/stream` | scroll, Esc | click | unavailable | composer | partial |
| Knight | `/knight` | scroll, Esc | click | unavailable | composer | partial |
| Update review | `/update` | Up/Down, Enter, Esc | click | no update/error | composer | partial |
| Onboarding | `/onboard`, first run | form navigation, Enter, Esc | click | validation | composer | partial |
| Toast history | Alt+T | scroll, Esc | click | empty | composer | partial |
| Inspector | `/inspector` | Up/Down, Enter, Esc | click | empty | composer | partial |
| Image preview | click image, Alt+I | Esc, arrows, `i` | click close | missing image | prior focus | partial |
| Approval dialog | tool approval | y/a/n/Esc, arrows | click | n/a | prior focus | done (local + IM/mobile mirroring) |
| Ask-user dialog | agent question | ↑↓/Space/Enter, type | click | n/a | prior focus | partial |
| Share / etunnel / WebUI | sidebar rows, `/share`, `/et`, `/webui` | status rows open panels; Esc closes (etunnel QR returns to panel first) | click | unavailable | composer | done (right sidebar; etunnel inline QR, share/IM modal QR) |

## Legacy command mapping

| Legacy surface | tui2 equivalent | Status |
|---|---|---|
| `$` / `!` shell mode | composer shell mode | done (sim tests) |
| `#` LAN chat | composer chat mode | done (fake sink tests; real hub adapter) |
| `@` file mention | file browser mention mode | partial (append-only insertion; no inline fuzzy list) |
| `/help` | help dialog | done |
| `/sessions`, `/rename`, `/delete`, `/pin` | sidebar + session panels | partial |
| `/branch`, `/fork`, `/branches` | branches panel | partial |
| `/checkpoints`, `/rewind` | checkpoints panel | partial |
| `/files`, `/diff` | files/diff panels | partial |
| `/find`, `/history` | find/history panels | partial |
| `/bookmarks` | bookmarks panel | partial |
| `/config`, `/theme`, `/lang` | settings/theme/language panels | partial |
| `/model`, `/profiles`, `/workspaces` | pickers | partial |
| `/mcp`, `/im`, `/skills`, `/tools`, `/plugins`, `/hooks` | panels | partial |
| `/cron`, `/tasks`, `/agents`, `/swarm`, `/subagents` | panels | partial |
| `/context`, `/goal`, `/stats`, `/usage`, `/lanchat`, `/impersonate`, `/stream`, `/knight` | panels | partial |
| `/update`, `/onboard`, `/inspector` | panels | partial |
| Keyboard-first operation | global contract | partial (audit pending) |
| Mouse equivalence | global contract | partial (audit pending) |

## Accepted gaps (2026-12-17)

Severity: **high** = a keyboard path is missing or blocked; **medium** = discoverability or
edge-state gap; **low** = cosmetic or documentation-only. Owner names the follow-up surface.

| Surface | Gap | Severity | Owner |
|---|---|---|---|
| `#` LAN chat | unread prefill unavailable; hub exposes no unread feed | medium | LAN chat hub |
| `@` file mention | insertion is append-only; `Textarea` exposes no cursor read/write API | medium | opentui upstream |
| `listPanel`-backed panels | footer hint slot exists and shows `enter … · esc close`; per-row action audit remains partial | medium | tui2 panels |
| Custom scroll panels (help, stats, usage, lanchat report, impersonate, stream, knight, toast history) | no per-action hint line; Esc/scroll only | medium | tui2 panels |
| Sessions, session picker, branches, checkpoints, find/history, bookmarks | keyboard map exists; row-level action audit not exhaustive | medium | tui2 panels |
| Forms (MCP, IM, cron, onboarding) | form navigation and Ctrl+S/Esc exist; validation-state audit not exhaustive | medium | tui2 forms |
| Image preview, ask-user dialog | keyboard paths exist; focus/hover visual audit not exhaustive | medium | tui2 dialogs |
| Themes | dark/light/high-contrast role colors and contrast floors are tested; no manual light/high-contrast screenshot | low | tui2 theme |
| Narrow/short layouts | 80×24, 120×40, 40×10, and zh placeholder at 60×15 are tested; 60×15 text capture only | low | tui2 layout |
| Screenshots | final captures are plain-text tmux panes; color is verified by theme tests, not pixels | low | UX validation |
| Release notes | UX parity entry drafted in `docs/releases/v1.3.311.md`; lands at the next version bump | low | release checklist |

## Audit rules

1. Every actionable row must have a keyboard path; mouse may duplicate it but must not be the only path.
2. Every panel must restore focus to the composer (or a documented prior node) on close.
3. Every panel must handle loading, empty, and error states without a dead end.
4. Global shortcuts must not fire behind a modal layer.
5. Every visible action must appear in the panel hint or have a documented shortcut.
6. Compact (80×24) and tall (120×40) layouts must keep primary actions visible.
