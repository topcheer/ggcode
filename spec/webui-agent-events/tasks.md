# Tasks: TUI2 WebUI Agent 事件扇出（Workstream 5b1）

**Input**: `spec/webui-agent-events/`
**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/webui-agent-events`
**Branch**: `feat/webui-agent-events`（base `origin/main`）
**Rule**: Go 命令带 `-tags goolm`；不改 legacy TUI/ACP/IM/A2A；不改主树。

## Format: `[ID] [P?] [Story] Description`

## Path Conventions

- `internal/tui2/`、`cmd/ggcode/tui2_open.go`、`internal/webui/`

---

## Phase 1: Setup

- [x] T001 Verify worktree/branch/base/spec
- [x] T002 [P] Baseline tests: `go test -tags goolm ./internal/tui2/... ./internal/webui/...`
- [x] T003 [P] Confirm pinned gofmt

## Phase 2: Foundational

- [x] T004 Add `agentEventSink`/`SetAgentEventSink`/`emitAgentEvent` + done dedupe map in `internal/tui2/shell.go`
- [x] T005 Add a small event-mapping helper (subagent/teammate → StreamEventSubagentDelta/Done) in `internal/tui2/`

## Phase 3: User Story 1 - Subagent 流到 WebUI (P1)

- [x] T006 [US1] In `cmd/ggcode/tui2_open.go` subagent callbacks emit Delta on text/reasoning and Done on complete
- [x] T007 [US1] Ensure done exactly-once per ID; nil sink no-op
- [x] T008 [P] [US1] Add subagent delta/done/dedupe tests in `internal/tui2/` / `cmd/ggcode/`

## Phase 4: User Story 2 - Teammate 流到 WebUI (P1)

- [x] T009 [US2] In `cmd/ggcode/tui2_open.go` swarm `teammate_text` emits Delta, `teammate_idle` emits Done
- [x] T010 [P] [US2] Add teammate delta/done tests

## Phase 5: User Story 3 - Bridge wiring / no regression (P2)

- [x] T011 [US3] `wireOpenTUIWebUI` sets the sink to `bridge.BroadcastEvent`
- [x] T012 [P] [US3] Add nil-sink/no-WebUI + main-event-no-regression tests
- [x] T013 [US3] Run focused tests and fix

## Phase 6: Polish

- [x] T014 [P] Pinned gofmt
- [x] T015 Run `go vet -tags goolm` affected packages
- [x] T016 Run `go build -tags goolm ./...` + full affected tests
- [x] T017 Residual checks: diff-check, go.mod unchanged, main tree clean

## Phase 7: Delivery

- [x] T018 Verify main tree untouched
- [x] T019 Commit explicit paths with conventional message `feat(tui2): fan out agent events to webui`
- [x] T020 Push `feat/webui-agent-events` and create Ready PR (check existing; body-file; include spec); return URL

## Phase 8: Verification

<!-- verification_scope: build-only -->

- [x] T021 Build/test: `go build -tags goolm ./...` + affected suites; optionally `make verify-ci`
- [x] T022 Deploy/smoke: build binary, `--version`, run focused event fan-out scenarios; capture `/tmp/webui-agent-events-smoke.txt`

### Verification results (2026-12-21, build-only)

Initial verification at head `8307fd59a`; `origin/main` advanced to `d60c09d8c` (#6156 tui2 empty-session welcome hint) and was merged as `8d8568d1e`; all gates below were re-run on the merge commit.

| Check | Command | Result |
|---|---|---|
| Build | `go build -tags goolm ./...` | PASS (exit 0, pre- and post-merge) |
| Affected tests | `go test -tags goolm -count=1 -p 1 -parallel 1 ./internal/tui2/... ./internal/webui/... ./cmd/ggcode/...` | PASS (pre-merge tui2 24.7s / webui 4.3s / cmd 26.4s; post-merge 25.7s / 4.5s / 26.4s) |
| Vet | `go vet -tags goolm` on same packages | PASS (exit 0, pre- and post-merge) |
| Smoke binary | `/tmp/ggcode-webui-agent-events --version` | PASS (`dev`, exit 0; rebuilt post-merge) |
| Race | `-race` on new tui2 + cmd/ggcode fan-out tests | PASS |
| Pinned gofmt | `scripts/dev/gofmt-pinned.sh -l` on changed Go files | PASS (empty, incl. merged `shell.go`) |
| PR CI | `gh pr checks 6157` | PASS on `8307fd59a` and `ba61f5e90` (Test 10m22s / 9m15s, Analyze ×5, Format, CodeQL, webui-dist-freshness, …) |
| Scope | diff vs `origin/main` | 6 code + 3 spec files; no `internal/tui`/ACP/IM/A2A; `go.mod`/`go.sum` unchanged |
| Main tree | `git -C /Volumes/new/ggai/ggcode status --short` | Clean (empty) |

| Story | Result | Evidence |
|---|---|---|
| US1 Subagent stream → WebUI | PASS | `TestSubagentEventMapping`, `TestEmitAgentDeltaFansOutEveryChunk`, `TestEmitAgentDoneExactlyOncePerID`, `TestEmitAgentDoneConcurrentExactlyOnce`; callbacks emit after `HandleAgentUpdate` (`tui2_open.go:3380,3393,3397`) |
| US2 Teammate stream → WebUI | PASS | `TestEmitSwarmAgentEventFansOutTeammateStream`, `TestEmitSwarmAgentEventNilSinkNoOp`; `emitSwarmAgentEvent` after `HandleAgentUpdate`, idle-without-result emits no done |
| US3 Exactly-once / no regression | PASS | `TestEmitAgentDoneExactlyOncePerID`, `TestEmitAgentDoneConcurrentExactlyOnce`, `TestEmitAgentEventNilSinkNoOp`, `TestWireOpenTUIWebUIInstallsAgentEventSink` (main text event still broadcast); manager double-`onComplete` (cancel+backfill) covered |
| US4 Safe delivery | PASS | PR #6157 OPEN/Ready, base `main`, spec included, main tree clean |

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T004
  T002 --> T004
  T003 --> T004
  T004 --> T005
  T005 --> T006
  T006 --> T007
  T007 --> T008
  T005 --> T009
  T009 --> T010
  T011 --> T012
  T012 --> T013
  T008 --> T014
  T010 --> T014
  T013 --> T014
  T014 --> T015
  T015 --> T016
  T016 --> T017
  T017 --> T018
  T018 --> T019
  T019 --> T020
  T020 --> T021
  T021 --> T022
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Files | Notes |
|---|---|---|---|
| Setup | T001–T003 | root | T002/T003 并行 |
| Foundational | T004–T005 | tui2 | 顺序 |
| US1 | T006–T008 | tui2_open/tui2 | T008 在 T007 后 |
| US2 | T009–T010 | tui2_open | T010 在 T009 后 |
| US3 | T011–T013 | tui2_open | T012 在 T011 后 |
| Polish | T014–T017 | root | T014 并行 |
| Delivery | T018–T020 | root | 串行 |
| Verification | T021–T022 | root | 串行 |

## Dependencies & Execution Order

- Setup → Foundational → US1/US2/US3 → Polish → Delivery → Verification
- US1/US2 共享 sink/映射；US3 依赖 bridge wiring
- Delivery/Verification 串行

## Parallel Example

```text
Task: T006 subagent delta/done
Task: T009 teammate delta/done
Task: T011 bridge sink wiring
```

## Implementation Strategy

1. Shell sink + mapping helper
2. Subagent events
3. Teammate events
4. Bridge wiring/tests
5. Polish → Delivery → Verification

## Notes

- 重连快照、ACP/IM/A2A introspection 归 5b2
- Done exactly-once per ID
- PR 包含 `spec/webui-agent-events/`
