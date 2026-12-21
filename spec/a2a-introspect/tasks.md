# Tasks: A2A Introspection TUI2/Daemon（Workstream 5b2c）

**Input**: `spec/a2a-introspect/`
**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/a2a-introspect`
**Branch**: `feat/a2a-introspect`（base `origin/main`）
**Rule**: Go 命令带 `-tags goolm`；不改 legacy TUI/WebUI/ACP/IM；不改主树。

## Format: `[ID] [P?] [Story] Description`

## Path Conventions

- `cmd/ggcode/tui2_open.go`、`cmd/ggcode/root.go`、`cmd/ggcode/daemon.go`、`internal/a2aintrospect/`

---

## Phase 1: Setup

- [X] T001 Verify worktree/branch/base/spec
- [X] T002 [P] Baseline tests: `go test -tags goolm ./cmd/ggcode/... ./internal/a2aintrospect/...`
- [X] T003 [P] Confirm pinned gofmt

## Phase 2: Foundational

- [X] T004 Add `a2aServer *a2a.Server` to `tui2RuntimeDeps` and root deps literal
- [X] T005 Add pure Sources builder helpers (children/inflight/plan) in `cmd/ggcode` or `internal/a2aintrospect`

## Phase 3: User Story 1 - TUI2 children/teams (P1)

- [X] T006 [US1] Wire `wireOpenTUIA2AIntrospector` after swarm ready in `cmd/ggcode/tui2_open.go`
- [X] T007 [US1] Implement Children (`FromSubagents`+events), Inflight, Plan (teams/board/tasks/todos) with nil safety
- [X] T008 [P] [US1] Add builder/wiring tests for children/plan/empty/nil
- [X] T009 [US1] Run focused tests and fix

## Phase 4: User Story 2 - Daemon children (P2)

- [X] T010 [US2] Wire `wireDaemonA2AIntrospector` after subMgr creation in `cmd/ggcode/daemon.go`
- [X] T011 [US2] Children/Inflight only; a2aServer nil/A2A disabled safe
- [X] T012 [P] [US2] Add daemon helper tests
- [X] T013 [US2] Run focused tests and fix

## Phase 5: User Story 3 - 无回归 (P2)

- [X] T014 [US3] Verify legacy `SetIntrospectorV3` untouched; other frontends unchanged
- [X] T015 [US3] Run full `./cmd/ggcode/... ./internal/a2aintrospect/...` and fix

## Phase 6: Polish

- [X] T016 [P] Pinned gofmt
- [X] T017 Run `go vet -tags goolm` affected packages
- [X] T018 Run `go build -tags goolm ./...` + full affected tests
- [X] T019 Residual checks: diff-check, go.mod unchanged, main tree clean

## Phase 7: Delivery

- [X] T020 Verify main tree untouched
- [X] T021 Commit explicit paths with conventional message `feat(a2a): expose tui2 and daemon agent introspection`
- [X] T022 Push `feat/a2a-introspect` and create Ready PR (check existing; body-file; include spec); return URL

## Phase 8: Verification

<!-- verification_scope: build-only -->

- [X] T023 Build/test: `go build -tags goolm ./...` + affected suites; optionally `make verify-ci`
  - `go build -tags goolm ./...` → exit 0
  - `go test -tags goolm -count=1 -p 1 -parallel 1 ./cmd/ggcode/... ./internal/a2aintrospect/...` → `ok cmd/ggcode 27.2s`, `ok internal/a2aintrospect 0.5s`
  - `go vet -tags goolm ./cmd/ggcode/... ./internal/a2aintrospect/...` → exit 0
  - `make verify-ci` → pre-existing darwin/CGO-disabled vet gap in untouched `internal/tool` (`bgLivePermissionOK` under `//go:build darwin && cgo`), identical to `origin/main`; passes with `CGO_ENABLED=1`. Goroutine check reports 3 pre-existing unprotected launches in untouched files. Neither is from this PR.
- [X] T024 Deploy/smoke: build binary, `--version`, run focused introspection scenarios; capture `/tmp/a2a-introspect-smoke.txt`
  - `/tmp/ggcode-a2a-introspect --version` → `dev`
  - Focused smoke: 7/7 PASS, 0 FAIL/panic/fatal

### Per-Story Results (T024, build-only)

| Story | Result | Evidence |
|---|---|---|
| US1 TUI2 children/teams | PASS | `TestA2AChildrenFromMapsAndAttachesEvents`, `TestOpenTUIA2ASourcesEmptySeat`, `TestA2APlanFromParts`, `TestOpenTUIA2APlanFaceReadsGoalGraphBestEffort` pass; TUI2 wiring after swarm ready (`tui2_open.go:1852`), Sources install points confirmed |
| US2 Daemon children | PASS | `TestDaemonA2ASourcesChildrenInflightOnly`, `TestA2AIntrospectorWiringNilServerSafe` pass; daemon wiring after A2A start (`daemon.go:1143`), children/inflight only, nil server safe |
| US3 No-regression delivery | PASS | Legacy `SetIntrospectorV3` block untouched (root.go diff is the single deps field); no `internal/tui`/WebUI/ACP/IM changes; go.mod/go.sum unchanged; PR #6163 Ready with spec; main tree clean; all CI checks pass |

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
  T008 --> T009
  T007 --> T010
  T010 --> T011
  T011 --> T012
  T012 --> T013
  T009 --> T014
  T013 --> T014
  T014 --> T015
  T015 --> T016
  T016 --> T017
  T017 --> T018
  T018 --> T019
  T019 --> T020
  T020 --> T021
  T021 --> T022
  T022 --> T023
  T023 --> T024
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Files | Notes |
|---|---|---|---|
| Setup | T001–T003 | root | T002/T003 并行 |
| Foundational | T004–T005 | tui2/deps | 顺序 |
| US1 | T006–T009 | tui2_open | T008 在 T007 后 |
| US2 | T010–T013 | daemon | T012 在 T011 后 |
| US3 | T014–T015 | root | 顺序 |
| Polish | T016–T019 | root | T016 并行 |
| Delivery | T020–T022 | root | 串行 |
| Verification | T023–T024 | root | 串行 |

## Dependencies & Execution Order

- Setup → Foundational → US1 → US2 → US3 → Polish → Delivery → Verification

## Parallel Example

```text
Task: T006 TUI2 children/plan wiring
Task: T010 daemon children wiring
```

## Implementation Strategy

1. deps + pure Sources builder
2. TUI2 wiring/tests
3. Daemon wiring/tests
4. Regression/polish → Delivery → Verification

## Notes

- 仅最小 faces（Children/Inflight/Plan）；其他 face 保持 nil
- legacy TUI wiring 不变
- PR 包含 `spec/a2a-introspect/`
