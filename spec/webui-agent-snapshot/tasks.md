# Tasks: WebUI Agent 重连快照（Workstream 5b2b）

**Input**: `spec/webui-agent-snapshot/`
**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/webui-agent-snapshot`
**Branch**: `feat/webui-agent-snapshot`（base `origin/main`）
**Rule**: Go 命令带 `-tags goolm`；不改前端/legacy TUI/ACP/IM/A2A；不改主树。

## Format: `[ID] [P?] [Story] Description`

## Path Conventions

- `internal/webui/`、`cmd/ggcode/tui2_open.go`、`internal/tui2/agents.go`

---

## Phase 1: Setup

- [X] T001 Verify worktree/branch/base/spec
- [X] T002 [P] Baseline tests: `go test -tags goolm ./internal/webui/... ./internal/tui2/...`
- [X] T003 [P] Confirm pinned gofmt

## Phase 2: Foundational

- [X] T004 Add `webui.AgentSnapshot` + `SetAgentSnapshotFn` in `internal/webui/server.go`
- [X] T005 Add snapshot-frame builder (active delta / terminal done / nil-safe) in `internal/webui/server_websocket.go` or a helper

## Phase 3: User Story 1 - 重连恢复 (P1)

- [X] T006 [US1] On websocket connect, send agent snapshot frames after `queueSnapshotMsg`
- [X] T007 [P] [US1] Add active/terminal/empty/no-fn frame tests in `internal/webui/`
- [X] T008 [US1] Run focused tests and fix

## Phase 4: User Story 2 - TUI2 wiring (P2)

- [X] T009 [US2] `wireOpenTUIWebUI` sets snapshot fn from `sh.AgentSnapshot()`; add interface method if needed
- [X] T010 [P] [US2] Add TUI2 conversion/wiring test in `cmd/ggcode/` / `internal/tui2/`
- [X] T011 [US2] Run focused tests and fix

## Phase 5: Polish

- [X] T012 [P] Pinned gofmt
- [X] T013 Run `go vet -tags goolm` affected packages
- [X] T014 Run `go build -tags goolm ./...` + full affected tests
- [X] T015 Residual checks: diff-check, go.mod unchanged, main tree clean

## Phase 6: Delivery

- [X] T016 Verify main tree untouched
- [X] T017 Commit explicit paths with conventional message `feat(webui): replay agent snapshot on reconnect`
- [X] T018 Push `feat/webui-agent-snapshot` and create Ready PR (check existing; body-file; include spec); return URL

## Phase 7: Verification

<!-- verification_scope: build-only -->

- [X] T019 Build/test: `go build -tags goolm ./...` + affected suites; optionally `make verify-ci`
- [X] T020 Deploy/smoke: build binary, `--version`, run focused snapshot scenarios; capture `/tmp/webui-agent-snapshot-smoke.txt`

### Verification record (2026-12-21, build-only)

| Story | Result | Evidence |
|---|---|---|
| US1 重连后恢复 agent 流 (P1) | PASS | `go build -tags goolm ./...` OK; `go test -tags goolm -count=1 -p 1 -parallel 1 ./internal/webui/... ./internal/tui2/... ./cmd/ggcode/...` all ok; focused `TestAgentSnapshotFrames`/`TestE2EAgentSnapshotOnConnect` PASS (4/4 webui) |
| US2 无快照源兼容 (P2) | PASS | `TestConnectAgentSnapshotFramesNilSafe`/`TestE2EAgentSnapshotNoSourceSendsNoFrames` PASS; TUI2 wiring `TestTUI2AgentSnapshotsToWebUI`/`TestWireOpenTUIWebUIAgentSnapshotReplay` PASS (2/2 cmd) |
| US3 安全交付 (P2) | PASS | `go vet` clean; PR #6160 OPEN/Ready, base main, includes `spec/webui-agent-snapshot/`; main tree clean; `web/`, `internal/tui`, ACP/IM/A2A, go.mod/go.sum unchanged; origin/main == merge-base (branch 0 behind / 2 ahead) |
| Smoke | PASS | `/tmp/ggcode-webui-snapshot --version` → `dev`; `/tmp/webui-agent-snapshot-smoke.txt` 6/6 PASS, no panic/fatal |

CI on PR #6160: Test / Analyze / Format / webui-dist-freshness / Screen backends / mobile-test all pass.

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
  T004 --> T009
  T009 --> T010
  T010 --> T011
  T008 --> T012
  T011 --> T012
  T012 --> T013
  T013 --> T014
  T014 --> T015
  T015 --> T016
  T016 --> T017
  T017 --> T018
  T018 --> T019
  T019 --> T020
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Files | Notes |
|---|---|---|---|
| Setup | T001–T003 | root | T002/T003 并行 |
| Foundational | T004–T005 | webui | 顺序 |
| US1 | T006–T008 | websocket | T007 在 T006 后 |
| US2 | T009–T011 | tui2_open | T010 在 T009 后 |
| Polish | T012–T015 | root | T012 并行 |
| Delivery | T016–T018 | root | 串行 |
| Verification | T019–T020 | root | 串行 |

## Dependencies & Execution Order

- Setup → Foundational → US1 → US2 → Polish → Delivery → Verification

## Parallel Example

```text
Task: T006 websocket snapshot frames
Task: T009 TUI2 snapshot wiring
```

## Implementation Strategy

1. WebUI snapshot contract + frame builder
2. Connect-time frames + tests
3. TUI2 wiring
4. Polish → Delivery → Verification

## Notes

- 无前端改动；复用 subagent_delta/done
- A2A introspection TUI2/daemon、模板 store/文档归 5b2c/5c
- PR 包含 `spec/webui-agent-snapshot/`
