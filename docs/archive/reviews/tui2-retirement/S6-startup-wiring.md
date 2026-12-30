# TUI gap audit - slice S6: startup / runtime wiring in cmd/ggcode

**Method**
1. Read `cmd/ggcode/root.go` `run()` end-to-end (L525-2149) and split it at the `frontend != "bubbletea"` fork (L1268): everything before L1268 is shared by both frontends; L1313-2148 executes only for the legacy Bubble Tea path. Read the shared pre-`run()` flow in `NewRootCmd` (L88-230, flags L233-263), `main.go` (stderr redirect / crash ring), `onboard.go`, `plain.go`, `plain_i18n.go`, `resume_picker.go`.
2. Read `cmd/ggcode/tui2_open.go` (all 3984 lines; `runOpenTUI` L371-1899, `wireOpenTUIRuntime` L3382-3727, `wireOpenTUIWebUI` L3102-3205), `tui2_session_lock.go`, `tui2_im_emit.go`, `tui2_approval_bridge.go`, `tui2_ask_bridge.go`, `tui2_tunnel_status.go`, `tui2_settings.go`, `tui2_branches.go`, `tui2_diagnostics.go`, `a2a_introspect.go`.
3. Read the legacy REPL's own startup/exit contract (`internal/tui/repl.go` L132-268, L1428-1768), `model.go` Init (L780-880), `update.go`, `update_approval.go`, `update_done.go`, `repl_tty_guard.go`, `repl_stdout_health.go`, and `internal/tui2/shell.go` Run/New, `backend_agent.go`, `init_prompt.go`.
4. For every integration, grepped both `cmd/ggcode/tui2_*.go` and `internal/tui2/` for the symbol the legacy path uses; "none found" means the grep returned nothing outside tests. Verified `github.com/topcheer/go-opentui@v0.4.10` module source for signal/termios handling (no `signal.Notify` anywhere; `screen.Fini()` in `opentui/app.go:242-262`).
5. Status = behavior parity; severity = what deleting `internal/tui` costs. Ledger files (PARITY_AUDIT.md etc.) were not trusted; every row cites code.

Legend: R = `cmd/ggcode/root.go`, O = `cmd/ggcode/tui2_open.go`, REP = `internal/tui/repl.go`, MOD = `internal/tui/model.go`.

| # | Legacy startup/runtime behavior | Legacy evidence (file:line) | tui2 status | tui2 evidence (file:line) or "none found" | Better replacement? | Retirement severity | Notes |
|---|---|---|---|---|---|---|---|
| 1 | Root flags (`--tui`, `--plain`, `--resume`, `--resume-picker`, `--new-session`, `-p/--prompt`, `--config`, `--profile`, `--bypass`, `--persist-session`, budgets, ad-hoc LLM) + `--tui` normalization | R:233-263, R:509-523 | done | shared pre-fork; restart keeps `--tui=opentui` O:294-306 | no | drop | No `--continue` flag exists in either path (grep of R flags). |
| 2 | Config/profile resolution, plaintext-API-key confirm, `debug.Init`, budget overrides, `PersistUserClaudeServers`, `NO_COLOR` for plain | R:99-152 | done | shared | no | drop | |
| 3 | Headless pipe mode (`-p`) | R:154-161 | done | shared (`RunPipe`, pipe.go) | no | drop | |
| 4 | Home-directory guard confirm | R:163-185 (`tui2.ConfirmHomeDir` at R:178) | done | R:178 | no | drop | |
| 5 | First-run onboarding + argv re-exec; `ggcode onboard` re-entry | R:187-199; onboard.go:95-134, 280-314 | done | onboard.go:108-117 (`tui2.RunOnboardingWizard`), onboard.go:311 | no | drop | See #87 for the plain/dumb path. |
| 6 | `--resume-picker` opens legacy Bubble Tea picker before TUI | R:201-225 | superseded | R:1288 `openSessionsOnStart`; O:596 `OpenSessionsOnStart`; O:748 `OpenSessions()` | yes (native in-shell picker, re-openable any time) | drop | |
| 7 | `--new-session` / `--resume <id>` / auto-load latest unlocked session + lock-conflict notices | R:978-1078, R:2136-2141 | done | O:390-426 (load + `locks.switchTo`); tui2_session_lock.go:50-83 | no | drop | |
| 8 | Provider resolve; DevEco/HUAWEI login at startup when needed | R:533-547 | done | shared; plus in-picker login/logout O:1477-1493 | yes | drop | |
| 9 | Knight provider/agent creation, start, lock-conflict hint, Knight IM emitter, skill-exposure recording | R:550-554, R:1092-1114, R:1257-1259; hint R:1376-1382 / REP:566 | done | R:1270-1276 (hint as startup notice); O:714-719 (report/action) | no | drop | |
| 10 | Permission policy + mode resolution (bypass flag, config default) | R:571-572, R:927 | done | O:433 `NewAgentBackend(ag, policy)`; plan-mode switcher O:3470-3479 | no | drop | |
| 11 | Interactive runtime core (MCP manager, plugin manager, commands/skills, auto-memory, startup notices) + `StartBackgroundServices` | R:577-608; REP:1655-1659 | done | O:382-385 | no | drop | |
| 12 | Restart self-check notices (#5367 / #5753) | R:593-605 | done | passed as `startupNotices` O:471-480 | no | drop | |
| 13 | Session store init, `RepairIndex`, stale-lock cleanup, journal cleanup, 90d retention, subagent sweeps | R:936-976 | done | shared | no | drop | |
| 14 | Shift-handoff brief for fresh sessions | R:1083-1089 | done | shared | no | drop | |
| 15 | Memory curator + weekly sweep | R:830-897 | done | shared | no | drop | |
| 16 | User hooks (`cfg.Hooks`) on the agent | R:928 | done | shared | no | drop | |
| 17 | Checkpoint manager + pre-write saver + compaction checkpoint persistence | R:931-932; REP:1544-1580 | done | shared + internal/tui2/backend_agent.go:79-91 | no | drop | |
| 18 | Per-message persistence handler | REP:1582-1596 | done | backend_agent.go:88 | no | drop | |
| 19 | skill / create_skill / trial_fork tools; sub-agent + teammate prompt builders | R:634-660, R:756-770, R:1351-1369 | done | R:1292-1309 (`deps.systemPromptBuilder`); O:3232-3276 | yes (child agents inherit parent permission policy; legacy factory did not) | drop | |
| 20 | ACP client manager: delegate tool (shared), approval handler, **`CloseAll()` on exit** | R:661-671; REP:1766; REP:1711-1713 | partial | O:1870-1874 (approval handler only); no `CloseAll` on exit | no | should-fix | ACP subprocesses are not closed until process exit. |
| 21 | Leader inbox tools + turn-start feed | R:822-824 (shared) | done | O:3399-3406, O:3914-3963 | yes (idle-wake digest turn) | drop | Legacy drops previous session inbox on switch (R:2115); tui2 store is session-keyed so stale entries are inert. |
| 22 | A2A server start (registry, OAuth2/OIDC/mTLS, domain key, MCP bridge + remote + introspect tools, seat identity) | R:1134-1167, R:2328-2556 | done | shared; `deps.a2aServer` | no | drop | |
| 23 | A2A introspector v3 faces: status, inflight (main agent first), children, schedule, activity, conversation, env, plan | R:1413-1687 | done | #6212: a2a_introspect.go (wiring, all eight Sources) + a2a_introspect_faces.go (status/schedule/activity/conversation/env; inflight = main agent's `CurrentTool` over the sub-agent view); nil manager = empty face | no | drop | Legacy definitions readable at `850ae9aea` root.go:1290-1583. |
| 24 | Remote A2A task lifecycle events rendered in the TUI | R:1315-1317; internal/tui/model.go:1431-1441 | missing | none found | no | nice-to-have | Tasks still execute (TaskHandler holds `ag`); only the UI feedback is gone. |
| 25 | lanchat hub, seat-nick republish, 10s peer sync, 5s network watcher | R:1169-1237 | done | shared; closed on exit O:387-389 | no | drop | |
| 26 | lanchat tool registration; auto-approved peer message starts a local turn; /lanchat sink; /nick | REP:99-140; R:1318-1320 | done | O:276-288, O:456, O:1824-1826, O:3042, O:3797-3850; nick O:831-836 + tui2_diagnostics.go:494 | no | drop | |
| 27 | lanchat peers/alert injected via `SetSystemPromptInjector` | REP:246-258 | superseded | R:789-800 shared `AddTurnContextSection` (both frontends) | yes (per-turn tail keeps prompt-cache head stable) | drop | |
| 28 | IM runtime init, current-workspace adapter start, stop on exit, Knight emitter | R:1239-1267 | done | shared | no | drop | |
| 29 | IM session binding, instance registration, auto-mute of channels owned by other instances, adapter restart callback | internal/tui/im_runtime_shared.go (detectAndAutoMute) | done | O:458-465, O:2185-2208 | no | drop | |
| 30 | IM outbound mirror (tool status/results by output mode, round summaries, prompt echo, run errors, cron rows, ask_user cards) | internal/tui/im_emit.go | done | O:515-523; tui2_im_emit.go:29-228 | no | drop | |
| 31 | IM inbound bridge (prompts + attachments, approval replies + stale-reply guard, questionnaire answers) | internal/tui/im_bridge.go | done | O:1887-1893; tui2_approval_bridge.go:81-233 | no | drop | |
| 32 | Approval / ask_user mirrored to mobile share and browser tabs, with remote resolution | internal/tui/update_approval.go:106-118 | done | O:525-536; tui2_approval_bridge.go:28-79; tui2_ask_bridge.go:28-106 | no | drop | |
| 33 | IM pairing prompt + pairing QR | internal/tui/im_panel.go | done | O:1827-1846, O:1701-1735 | no | drop | |
| 34 | Cron scheduler start; fire -> enqueue -> `SubmitCron`; cron tools; cron panel | R:1390-1395 | done | O:445-453, O:1848-1852, O:3480-3488, O:1760-1821 | no | drop | See #35. |
| 35 | Cron scheduler rebound to the active session on every session switch | REP:333-343, REP:1911 | missing | none found (scheduler bound once to startup `resumeID`, O:445-449) | no | should-fix | After /new, delete-active, branch or sidebar switch, `cron_create/list/...` keep operating on the startup session's store; jobs "vanish" from the active session's view and fire under the wrong session. |
| 36 | Task manager + agent board snapshotter + task tools | R:1385-1388 | done | O:443-455, O:3489-3495 | no | drop | |
| 37 | File-watch triggers (`cfg.watch` -> prompt via cron emit) | R:1397-1399 | missing | none found | no | should-fix | Configured `watch:` triggers silently do nothing in tui2. |
| 38 | Intentions engine + intention tools (#5260) | R:1401-1407 | missing | none found | no | should-fix | `intention_*` tools absent from the tui2 registry. |
| 39 | Idle maintenance + idle consolidation | R:1689-1692 | missing | none found | no | should-fix | `cfg.idle` auto-compact/consolidation never runs in tui2. |
| 40 | Reflection scheduler (`SetupReflection`) | internal/tui/reflection.go:93 | done (but see severity) | O:1866-1868 via `legacytui "github.com/topcheer/ggcode/internal/tui"` (O:47) | no | **blocker** | tui2 imports the legacy package for this one function; deleting `internal/tui` breaks the build. Relocate `reflection.go` to `internal/agentruntime`. |
| 41 | Sub-agent manager wiring (events, stream batching, completion feed, cancel cascade, idle wake, spawn/wait/list/cancel/best_of_n/workflow/named-agent tools) | R:1370-1372, R:2050-2061 | done | O:3407-3469, O:3496-3568 | yes | drop | |
| 42 | Swarm manager (session restore, journals, policy/refusal/usage getters, teammate prompt, team tools, review digest/decide, event fan-out, clean shutdown) | R:1714-1767 | done | O:3572-3726, O:229-234 | yes (explicit clean journal footer on exit) | drop | |
| 43 | Delegated (child/teammate) usage folded into parent token budget | internal/tui/delegated_usage.go | superseded | O:215-222 | yes | drop | |
| 44 | Skill-fork sub-agent usage recorded into session usage/budget (`skillUsageHandler = repl.SessionUsageHandler()`) | R:617, R:634-638, R:1314 | missing | none found (`skillUsageHandler` never assigned in the tui2 path; O:3251-3276 only rebinds the factory) | no | should-fix | `skill` fork spend is invisible to the session usage/budget in tui2. |
| 45 | Verify callbacks: `/verify` progress + result shown in TUI | REP:137-144; internal/agent/verify.go:144-150 | missing | none found | no | should-fix | Verify still runs (shared R:925) but produces no UI output in tui2. |
| 46 | Tool progress callback: live partial output of running tools | REP:147-157; producer internal/agent/agent_tool.go:483, wait_parallel.go:134 | missing | none found | no | should-fix | Long-running commands show nothing until completion in tui2. |
| 47 | WebUI: chat bridge, chat commands/controls, session switch, restart, cron list, tunnel status, IM/MCP status, plugins + memory panels, status fn | R:1769-1792, R:1912-1935, R:2063-2069 | done | O:495-498, O:1875-1886, O:3102-3205 | yes (agent snapshot replay O:3116-3120) | drop | |
| 48 | WebUI Knight panel (status, actions promote/reject/freeze/rollback/analyze, skill content) | R:1794-1910 | missing | none found | no | should-fix | Browser Knight UI is inert under tui2. |
| 49 | WebUI A2A discovery panel | R:1777-1786 | missing | none found | no | nice-to-have | |
| 50 | WebUI message-queue events + snapshot | R:2045-2046 | missing | none found (tui2 queue is TUI-internal) | no | nice-to-have | |
| 51 | WebUI "usage" (vendor balance) and "tags" panel data | R:1955-2027 | missing | none found | no | nice-to-have | |
| 52 | WebUI runfile/port file: write at start and on every session create, remove on exit/restart | R:2084-2124; REP:653-688 | done | O:63-105, O:386, O:2178, O:1272, O:1880 | no | drop | |
| 53 | WebUI URL surfaced in the TUI | REP:1617-1619 | done | O:1069 `OnWebUIURL` | no | drop | |
| 54 | etunnel `/webui` tunnel controller, subdomain/token setup, login, QR | R:2076-2079; internal/tui/et_cmd.go | done | O:499-500, O:1174-1231 | yes (in-TUI etunnel login + plan display) | drop | |
| 55 | Mobile share / etunnel auto-start on launch | none in legacy (share is manual; REP:285 `injectShareController`) | obsolete | O:2940-2967, O:1071-1156 (manual /share) | no | drop | Neither frontend auto-starts a share. |
| 56 | Tunnel session binding + session info + busy/idle status projection | internal/tui (daemonTunnelShareController.HandleStreamEvent) | done | O:240-271; tui2_tunnel_status.go:21-84 | yes (mid-run join snapshot) | drop | |
| 57 | Terminal title (workspace/model, status updates) | MOD:1582; internal/tui/model_terminal.go | done | O:597; internal/tui2/shell.go:3079-3140 | no | drop | |
| 58 | OSC idle/progress status sequences to the terminal | MOD:851; internal/tui/osc_status.go | missing | none found | no | nice-to-have | Terminal progress indicator (iTerm2/kitty) absent. |
| 59 | Bell / desktop notifications honoring `/notify` (completion by mode + min duration, input-needed delay) | internal/tui/update_done.go:162,249,322; update_approval.go:119-151; internal/notify/notify.go | missing | none found (tui2 only edits the settings: O:872-933) | no | should-fix | `/notify` config is saved but inert: no `notify.OnCompletion`/`OnInputNeeded` call exists in `internal/tui2` or `cmd/ggcode/tui2_*`. |
| 60 | Startup update check + hourly re-check + "update available" notice | MOD:875-878; internal/tui/update.go:19-36, 138-146 | partial | O:1281-1310 (manual `/update` check/review only) | no | should-fix | No automatic update notice in tui2. |
| 61 | `/update` apply: `ApplyBinary`, resolve, lock release, exec handoff, #5753 fail record | internal/tui/update.go:40-140; REP:1961 | done | O:342-366, O:1311-1335 | yes | drop | |
| 62 | `/restart` exec handoff (release lock, remove port file, close lanchat, debug mode) | REP:1756-1765 | done | O:1264-1280 | no | drop | |
| 63 | Config hot-reload -> UI notify (context probe restart, providerChangedMsg) | R:2143-2145; REP:358-366 | partial | none found (`core.SetConfigUINotify` never called in tui2) | no | should-fix | Agent-level reload still happens (internal/agentruntime/config_access.go:1265-1283) but the header/context probe is not refreshed. |
| 64 | `runtime` tool live provider (session id, mode, vendor, mobile state) | R:1323; REP:399-411; internal/tool/runtime_tool.go:68 (nil-provider fallback) | missing | none found | no | should-fix | `runtime` tool reports degraded info under tui2 (daemon wires it: daemon.go:588). |
| 65 | Command/skill hot-reload ticker (2s) + `skillsChangedHook` | REP:1501-1521 | missing | none found (`OnSkillsChanged` only fired from the skills panel: internal/tui2/browse_panels.go:31-32; no `commandMgr.Reload()` loop) | no | should-fix | New/edited skill or slash files are invisible until restart. |
| 66 | Code index: startup background build + progress notice + `SetCodeIndexManager` | REP:1624-1643, REP:287-291 | partial | none (lazy start on first `@` search: internal/tool/code_search.go:98) | no | nice-to-have | First `@` search waits for the index; no progress notice. |
| 67 | Project-memory (AGENTS.md) startup notice / `/init` reminder | MOD:858-869 (initPromptCheckMsg) | superseded | O:1823 `OpenInitPrompt`; internal/tui2/init_prompt.go:17 | yes (proactive dialog) | drop | `openTUIProjectMemoryNotice` (O:134-143) is dead code (tests only). |
| 68 | Session-created callback chain (swarm rebind/confirm, port file rewrite) | R:2109-2120 | done | O:466, O:624-646, O:1369, O:1512 (`rebindOpenTUISwarm`), O:2178 | no | drop | |
| 69 | Auto-title generation + post-run title refinement | internal/tui/submit.go:44; update_done.go:328-363 | done | backend_agent.go:665 | no | nice-to-have | unverified: only `compactTitle` found; `RefineTitleAfterRun` parity not confirmed. |
| 70 | Exit: persist full session, delete empty session (`CleanupIfEmpty`) + clear its IM bindings | REP:1717-1729 | partial | O:1894-1897 (`SyncSession` only when not running); no `CleanupIfEmpty` | no | should-fix | Empty sessions accumulate in tui2. |
| 71 | Exit: release session lock | REP:1732-1735 | done | O:420 | no | drop | |
| 72 | Exit: tunnel graceful close, title reset | REP:1737-1744 | done | O:492 (`StopShare`), O:500 | no | drop | |
| 73 | Exit: IM `UnbindSession` (stop adapters), instance unregister, ACP `CloseAll` | REP:1694-1696, REP:1711-1716 | partial | R:1255 (shared `UnregisterInstance`); no `UnbindSession`/`CloseAll` | no | nice-to-have | Process exit cleans up; no user-visible symptom expected (unverified). |
| 74 | tmux: `GGCODE_TMUX_SETUP_LAYOUT` startup layout + `/tmux enter` exec handoff | REP:1746-1754; MOD:682-683, 877-880 | missing | O:934-982 (manual `/tmux` status/list/split only) | no | should-fix | tmux-oriented startup/handoff features absent. |
| 75 | SIGHUP -> graceful quit (defers run: lock release, port file, journal footer) | REP:1665-1679 | missing | none found; go-opentui v0.4.10 has no `signal.Notify` (module cache verified) | no | should-fix | On terminal close the process dies without cleanup; stale port file, "crashed" journal footer. |
| 76 | SIGINT/SIGTERM handlers | none in legacy (raw-mode ctrl+c is a key) | obsolete | internal/tui2/shell.go:1401 (ctrl+c = cancel/clear) | no | drop | Parity. |
| 77 | Terminal restore on exit | bubbletea | superseded | tcell `screen.Fini()` go-opentui opentui/app.go:242-262 | yes | drop | |
| 78 | stdout guard writer + stdout health monitor (display sleep / dead stdout) | REP:1468, REP:1482-1486; repl_stdout_guard.go; repl_stdout_health.go | partial | none found | no | nice-to-have | unverified whether tcell handles dead stdout; no display-sleep/wake signal to the shell. |
| 79 | TTY raw-mode watchdog, stdin residual drain, TEA_TRACE | REP:1458-1463; repl_tty_guard.go | obsolete | tcell owns termios | no | drop | unverified whether raw mode lost by a child process is re-applied under tui2. |
| 80 | Ctrl+Z suspend handling | none in legacy | obsolete | internal/tui2/checkpoints_panel.go:100 (ctrl+z = checkpoint undo) | no | drop | |
| 81 | Clipboard copy | internal/tui/model_clipboard.go | done | internal/tui2/shell.go:1543 (`app.CopyText`) | no | drop | |
| 82 | Startup trace marks | R:526-527; REP:1429-1663 | partial | last mark R:1269; none inside `runOpenTUI` | no | nice-to-have | Startup profiling blind after the fork. |
| 83 | Metrics collector | REP:102-106 (async queue) | superseded | backend_agent.go:79, 233 (sync `RecordMetric`) | yes | drop | |
| 84 | Debug log init, stderr redirect + crash ring, panic recovery | main.go:31-141, 205-210; R:127, R:2578-2582 | done | shared | no | drop | |
| 85 | Pet easter egg animation | MOD:872-873 | obsolete | none | no | drop | |
| 86 | `--plain` / `TERM=dumb` linear frontend | R:1119-1132; plain.go:54-110 | done (but see severity) | served by `RunLinearREPL` (frontend-independent) | no | **blocker** | plain.go:24,189-190 and plain_i18n.go:8-12,152-170 import `internal/tui` (`NormalizeLanguage`, `LangEnglish`, `LangZhCN`, catalogs keyed by `tui.Language`); R:166-174 uses `tui.ConfirmHomeDirPlain`. Must re-home the language enum + catalogs before deletion. |
| 87 | Onboarding wizard for `--tui=bubbletea`, `--plain`, `TERM=dumb` | R:191-193; onboard.go:99, 192, 308-309 (`tui.RunOnboard`) | partial | tui2 wizard only for the default frontend (onboard.go:311) | no | **blocker** | Deleting `internal/tui` removes the only wizard for non-TTY-ish/dumb paths; route them to `tui2.RunOnboardingWizard` or a plain wizard. |
| 88 | Legacy Bubble Tea resume picker (plain/dumb path) | resume_picker.go:9,60 | done | uses `charm.land/bubbletea/v2` directly, not `internal/tui` | no | drop | Survives deletion; UX stays Bubble Tea for plain/dumb. |
| 89 | `GGCODE_TUI_THEME` env override | none in legacy | superseded | O:483-487 | yes | drop | tui2-only. |
| 90 | User-facing run error formatting | internal/tui/error_format.go:5-16 | done | tui2_im_emit.go:230-253 | no | drop | |
| 91 | `FirstRun` language selector when onboarding was skipped | MOD:1495 | obsolete | O:595 `OnboardingRequired` = vendor/model empty | no | drop | Edge case (GGCODE_SKIP_AUTOCONFIG / existing config). |
| 92 | In-shell onboarding when vendor/model unset | none | superseded | O:595 -> `OpenOnboarding()` | yes | drop | tui2-only. |
| 93 | In-shell profile / workspace switcher via exec restart | only `--profile` flag (R:238) | superseded | O:547-594, O:2427-2460, O:2465-2514 | yes | drop | tui2-only. |
| 94 | Working directory + git status detection for prompts | R:556, R:751, R:2588-2590 | done | shared; O:3633 | no | drop | |

## Legacy-only code after the fork (root.go)

- **R:1313-1383** - `tui.NewREPL` + every `repl.Set*`: A2A handler, lanchat hub, runtime status provider, update service, config/store/IM/MCP/core/plugin/command managers, skills hook, prompt rebuilder, auto-memory + project-memory loader, system-prompt builder, job manager, sub-agent manager, ask_user, command pane, knight + startup hint.
- **R:1385-1388** - task manager + board snapshotter.
- **R:1390-1399** - cron scheduler + **file-watch trigger** (legacy-only feature).
- **R:1401-1407** - **intentions engine** (legacy-only feature).
- **R:1408-1687** - full A2A introspector v3 (8 faces); tui2 installs 3 (see #23).
- **R:1689-1696** - **idle maintenance/consolidation** (legacy-only) + plan-mode/send_message/task_output tool registration.
- **R:1698-1767** - swarm manager construction (tui2 has its own in `wireOpenTUIRuntime`).
- **R:1769-2134** - WebUI server + all callbacks (Knight/A2A/queue/usage/tags panels legacy-only), runfile write, session-created callback, pre-exec cleanup.
- **R:2136-2148** - resume id/lock handoff, `core.SetConfigUINotify`, `repl.Run()`.
- Helpers only the legacy path uses: `tuiWebchatSender` R:2172-2181, `toTuiMCPInfos` R:2592-2608 (still computed pre-fork at R:1116 for both frontends - wasted work in tui2).
