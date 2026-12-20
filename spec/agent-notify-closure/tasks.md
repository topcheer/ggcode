# Tasks: Agent 通知与消息闭环（Workstream 2）

**Input**: `spec/agent-notify-closure/`
**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/agent-notify-closure`
**Branch**: `feat/agent-notify-closure`（base `origin/main`）
**Rule**: Go 命令带 `-tags goolm`；只改 tui2 + 共享运行时；不改 legacy `internal/tui`；不改主树。

## Format: `[ID] [P?] [Story] Description`

## Path Conventions

- Worktree 根、`internal/tui2`、`internal/agent`、`internal/subagent`、`internal/swarm`、`internal/tool`、`cmd/ggcode/tui2_open.go`、`internal/agentruntime/prompt.go`

---

## Phase 1: Setup

- [X] T001 Verify worktree/branch/base/spec in `/Volumes/new/ggai/ggcode/.ggcode/worktrees/agent-notify-closure`
- [X] T002 [P] Baseline tests: `go test -tags goolm ./internal/tui2/... ./internal/subagent/... ./internal/agent/... ./internal/swarm/... ./internal/tool/...`
- [X] T003 [P] Confirm pinned gofmt works

## Phase 2: Foundational

- [X] T004 Add `lastTurnEndedAt` to TUI2 `Shell` and set it in `finishTurn` in `internal/tui2/shell.go`
- [X] T005 Add batch idle digest helper in `internal/subagent/idle_report.go`
- [X] T006 Add `SetLeaderInboxFeed` + `LeaderInboxEntry` + turn-start injection in `internal/agent/leader_inbox_notify.go`
- [X] T007 Add `SetDoneSummarySink` to `internal/swarm/manager.go`
- [X] T008 Add teamID parameter to `BuildTeammateSystemPrompt`/`SubAgentPromptContext` in `internal/agentruntime/prompt.go`

## Phase 3: User Story 1 - TUI2 子代理空闲唤醒 (P1)

- [X] T009 [US1] Add `StartSubagentIdleWake(*subagent.Manager)` and digest submission in `internal/tui2/` (UI-thread safe, no wake while running, no duplicate)
- [X] T010 [US1] Wire the idle wake in `cmd/ggcode/tui2_open.go`
- [X] T011 [P] [US1] Add tests for single/batched/running/cancel wake in `internal/tui2/`
- [X] T012 [US1] Run focused TUI2/subagent tests and fix

## Phase 4: User Story 2 - Leader inbox 生产可用 + 自动注入 (P1)

- [X] T013 [US2] Fix `LeaderInboxTool` registration to `leader:true` in shared registration paths and register `ReportToLeaderTool`/`LeaderInboxTool` in `cmd/ggcode/tui2_open.go`
- [X] T014 [US2] Wire the agent leader inbox feed to `tool.LeaderInboxStore.Drain(sessionID)` in `cmd/ggcode/tui2_open.go`
- [X] T015 [P] [US2] Add tests for registration, feed injection, consume-once, manual drain in `internal/tool` / `internal/agent` / `cmd/ggcode`
- [X] T016 [US2] Run focused leader-inbox tests and fix

## Phase 5: User Story 3 - Teammate 完成摘要/身份闭环 (P1)

- [X] T017 [US3] Implement done-summary fallback to the sink in `internal/swarm/idle_runner.go`
- [X] T018 [US3] Wire the done-summary sink to leader inbox Push in `cmd/ggcode/tui2_open.go`
- [X] T019 [US3] Pass teamID at all `BuildTeammateSystemPrompt` call sites (`cmd/ggcode/tui2_open.go`, desktop, shared runtime)
- [X] T020 [US3] Use `util.ActorFromContext` for `send_message` From in `internal/tool/send_message.go`
- [X] T021 [P] [US3] Add tests for done fallback, team_id prompt, sender attribution in `internal/swarm` / `internal/agentruntime` / `internal/tool`
- [X] T022 [US3] Run focused swarm/prompt/send-message tests and fix

## Phase 6: User Story 4 - send_message 终态语义 (P2)

- [X] T023 [US4] Make `Manager.SendToAgent` reject terminal agents in `internal/subagent/manager.go`
- [X] T024 [US4] Surface the terminal error in `internal/tool/send_message.go`
- [X] T025 [P] [US4] Add tests for terminal/running/mailbox-full send_message in `internal/subagent` / `internal/tool`
- [X] T026 [US4] Run focused tests and fix

## Phase 7: Polish

- [X] T027 [P] Update `docs/guide/multi-agent-modes.md` / `docs/guide/persistent-teams.md`
- [X] T028 [P] Pinned gofmt on changed files
- [X] T029 Run `go vet -tags goolm` on affected packages
- [X] T030 Run `go build -tags goolm ./...` + full affected tests
- [X] T031 Residual checks: `git diff --check`, go.mod unchanged, main tree clean

## Phase 8: Delivery

- [X] T032 Verify main tree untouched
- [X] T033 Commit explicit paths with conventional message `feat(agent): close notification and message loops for tui2`
- [X] T034 Push `feat/agent-notify-closure` and create Ready PR (check existing; body-file; include spec); return URL

## Phase 9: Verification

<!-- verification_scope: build-only -->

- [X] T035 Build/test: `go build -tags goolm ./...` + affected test suites; optionally `make verify-ci`
- [X] T036 Deploy/smoke: build binary, `--version`, run focused notification/message scenario tests; capture `/tmp/agent-notify-closure-smoke.txt`

### Verification results (build-only scope, 2026-12-20)

| Item | Status | Evidence |
|---|---|---|
| T035 build | PASS | `go build -tags goolm ./...` exit 0 (attempt 1); CI-shape cross builds `GOOS=windows GOARCH=amd64` and `GOOS=darwin GOARCH=arm64` exit 0; `go vet -tags goolm ./...` exit 0; pinned `gofmt -l ./cmd ./internal` clean; `git diff --check` clean |
| T035 tests | PASS | `GOMEMLIMIT=2GiB GOGC=50 go test -tags goolm -count=1 -p 1 -parallel 1 -timeout 600s ./internal/tui2/... ./internal/subagent/... ./internal/agent/... ./internal/agentruntime/... ./internal/swarm/... ./internal/tool/... ./cmd/ggcode/...` → all 7 groups ok (tui2 22.3s, subagent 5.4s, agent 38.2s, agentruntime 27.7s, swarm 8.7s, tool 139.7s, cmd/ggcode 26.4s) |
| T036 smoke | PASS | `/tmp/ggcode-agent-notify --version` → `dev`; 28/28 focused scenario tests PASS, no panic/fatal; log `/tmp/agent-notify-closure-smoke.txt` |
| US1 TUI2 idle wake | PASS | 4/4: batches-into-one-digest, no-fire-while-running, consume-once, cancel-silences-until-next-submit (`internal/tui2`) |
| US2 leader inbox | PASS | 10/10: 5 feed tests (`internal/agent`), 3 TUI2 wiring tests (`cmd/ggcode`), 2 leader-instance registration tests (`internal/tool`); manual `leader_inbox` retains leader-only gate |
| US3 done summary / identity | PASS | 12/12: 4 sink-fallback tests (`internal/swarm`), 3 prompt/team_id tests (`internal/agentruntime`), 5 send_message actor/semantics tests (`internal/tool`) |
| US4 terminal send_message | PASS | 2/2: rejects completed/failed/cancelled, keeps pending/running mailbox (`internal/subagent`) |
| US5 safe delivery | PASS | PR #6145 OPEN/Ready, base `main`, includes `spec/agent-notify-closure/{spec,plan,tasks}.md`; no `internal/tui/` changes; `go.mod`/`go.sum` unchanged; main tree untouched (only another agent's unrelated uncommitted tui2 edits) |
| tui2 UX compatibility | PASS | Net diff vs `797f35a37` preserves #6144 `backend.SetAgentContextFn` block and adds done-summary sink; full `internal/tui2` package green (covers #6143/#6144) |
| PR CI | NOTE | Analyze×5, CodeQL, Format, Site build, mobile-test, Screen backends×2, webui-dist-freshness, GitGuardian pass; `Test` pending at verification time |
| Goroutine check (local `verify-ci` only) | PRE-EXISTING | 3 unprotected launches in `internal/auth/deveco_login.go:131,192` and `internal/tool/screen_ring.go:104` exist unchanged on `797f35a37`; not touched by this PR and not part of CI `Test`. New feature code uses `safego.Go` |

Scope note: `Verification_Scope = build-only`, so per-story `verify_ui` and the Phase 2 final pass are not applicable (Go repo, no HarmonyOS UI). Automatic injection covers only the leader inbox; WebUI/ACP/IM fan-out remains Workstream 5.

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T004
  T002 --> T004
  T003 --> T004
  T004 --> T009
  T005 --> T009
  T009 --> T010
  T010 --> T011
  T011 --> T012
  T006 --> T014
  T013 --> T014
  T014 --> T015
  T015 --> T016
  T007 --> T017
  T017 --> T018
  T008 --> T019
  T018 --> T021
  T019 --> T021
  T020 --> T021
  T021 --> T022
  T023 --> T024
  T024 --> T025
  T025 --> T026
  T012 --> T027
  T016 --> T027
  T022 --> T027
  T026 --> T027
  T027 --> T028
  T028 --> T029
  T029 --> T030
  T030 --> T031
  T031 --> T032
  T032 --> T033
  T033 --> T034
  T034 --> T035
  T035 --> T036
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Files | Notes |
|---|---|---|---|
| Setup | T001–T003 | worktree root | T002/T003 并行 |
| Foundational | T004–T008 | tui2 shell, subagent, agent, swarm, prompt | T005–T008 可并行 |
| US1 | T009–T012 | internal/tui2, tui2_open.go | T011 在 T010 后 |
| US2 | T013–T016 | leader_inbox.go, tui2_open.go, agent | T015 在 T014 后 |
| US3 | T017–T022 | swarm, tui2_open.go, prompt, send_message | T021 可并行 |
| US4 | T023–T026 | manager.go, send_message.go | T025 在 T024 后 |
| Polish | T027–T031 | docs + root | T027/T028 可并行 |
| Delivery | T032–T034 | root | 串行 |
| Verification | T035–T036 | root | 串行 |

## Dependencies & Execution Order

- Setup → Foundational → US1/US2/US3/US4 → Polish → Delivery → Verification
- US1/US2/US3 可并行；US4 独立
- Delivery/Verification 串行

## Parallel Example

```text
Task: T005 idle digest helper
Task: T006 leader inbox feed
Task: T007 done summary sink
Task: T008 team_id prompt param
```

## Implementation Strategy

1. Foundational 接口先就绪
2. US1 idle wake 3. US2 leader inbox 4. US3 done/identity 5. US4 send semantics
6. Polish → Delivery → Verification

## Notes

- 不改 legacy TUI；WebUI/ACP/IM 扇出留给 Workstream 5
- leader inbox 仍为 session 作用域内存队列
- PR 包含 `spec/agent-notify-closure/`
