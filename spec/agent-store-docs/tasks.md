# Tasks: Agent 模板 Store 与文档收尾（Workstream 5c）

**Input**: `spec/agent-store-docs/`
**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/agent-store-docs`
**Branch**: `feat/agent-store-docs`（base `origin/main`）
**Rule**: Go 命令带 `-tags goolm`；不改前端/协议/legacy TUI/ACP/IM 代码；不改主树。

## Format: `[ID] [P?] [Story] Description`

## Path Conventions

- `internal/subagent/template_store.go`、`docs/`

---

## Phase 1: Setup

- [X] T001 Verify worktree/branch/base/spec
- [X] T002 [P] Baseline tests: `go test -tags goolm ./internal/subagent/...`
- [X] T003 [P] Confirm pinned gofmt

## Phase 2: Foundational

- [X] T004 Add `Version int` to `NamedAgentTemplate`; Load 0→1; Save=1
- [X] T005 Add `acquireTemplateLock`/release (O_EXCL, 50ms retry, 30s stale) in `internal/subagent/template_store.go`

## Phase 3: User Story 1 - 跨进程安全 (P1)

- [X] T006 [US1] Use the lock in Save/Delete; release on all paths; preserve atomic write/collision semantics
- [X] T007 [P] [US1] Add concurrent Save/Delete, same-name serialization, version/legacy, lock release/stale tests
- [X] T008 [US1] Run focused tests and fix

## Phase 4: User Story 2 - 文档 (P2)

- [X] T009 [US2] Update `docs/ARCHITECTURE.md` cancel semantics + swarm approved dependencies
- [X] T010 [US2] Update `docs/guide/delegation.md` (remove non-existent AggregateResults/NegotiateCapability; actual async/timeout/activity)
- [X] T011 [US2] Update `docs/guide/webui.md` (subagent/teammate events + reconnect snapshot)
- [X] T012 [US2] Update `docs/guide/acp.md` (subagent policy inheritance/fail-closed)
- [X] T013 [US2] Update `docs/guide/persistent-teams.md` / template store version+lock as needed

## Phase 5: Polish

- [X] T014 [P] Pinned gofmt
- [X] T015 Run `go vet -tags goolm ./internal/subagent/...`
- [X] T016 Run `go build -tags goolm ./...` + full affected tests
- [X] T017 Residual checks: diff-check, go.mod unchanged, main tree clean

## Phase 6: Delivery

- [X] T018 Verify main tree untouched
- [X] T019 Commit explicit paths with conventional message `fix(subagent): lock templates across processes and refresh docs`
- [X] T020 Push `feat/agent-store-docs` and create Ready PR (check existing; body-file; include spec); return URL

## Phase 7: Verification

<!-- verification_scope: build-only -->

- [X] T021 Build/test: `go build -tags goolm ./...` + `./internal/subagent/...`; optionally `make verify-ci`
- [X] T022 Deploy/smoke: build binary, `--version`, run focused template lock/version scenarios; capture `/tmp/agent-store-docs-smoke.txt`

### Verification results (build-only)

| Story | Scope | Result | Evidence |
|---|---|---|---|
| US1 模板跨进程安全 | Version 0→1 round-trip/legacy; cross-process lock release/stale/timeout; concurrent Save/same-name/Delete/no deadlock | **PASS** | `go build -tags goolm ./...` exit 0; `go test -tags goolm -count=1 -p 1 -parallel 1 ./internal/subagent/...` ok (11.2s); `go vet -tags goolm ./internal/subagent/...` exit 0; 9/9 focused tests PASS, 0 panic/fatal (`/tmp/agent-store-docs-smoke.txt`) |
| US2 文档与实现一致 | ARCHITECTURE cancel/swarm gate, delegation APIs, WebUI fan-out/reconnect, ACP policy, persistent-teams review state, template version/lock | **PASS** | Claims source-audited; two accuracy drifts fixed during verification: (1) legacy-TUI interrupt cancels sub-agents only (`/clear` + confirmed exit still cancel swarm); (2) `wait_agent` waits up to `wait_seconds`, not until finish, and `task_output` reports `[failed] <error>` when no text exists |
| US3 安全交付 | Worktree/branch/Ready PR with spec; main tree clean | **PASS** | PR #6164 OPEN/Ready, base main, head feat/agent-store-docs, includes `spec/agent-store-docs/*`; main tree `git status --short` empty; behind origin/main = 0 |

Pre-existing (not this PR): `make verify-ci` aborts at `go vet` with `CGO_ENABLED=0` on darwin — `internal/tool/desktop_ax_live_common_test.go` references `bgLivePermissionOK`, defined only under `darwin && cgo` (and non-darwin OS files); identical on `origin/main` and untouched by this branch.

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
  T009 --> T010
  T010 --> T011
  T011 --> T012
  T012 --> T013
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
| Foundational | T004–T005 | template_store | 顺序 |
| US1 | T006–T008 | template_store/test | T007 在 T006 后 |
| US2 | T009–T013 | docs | 可并行编辑不同文档 |
| Polish | T014–T017 | root | T014 并行 |
| Delivery | T018–T020 | root | 串行 |
| Verification | T021–T022 | root | 串行 |

## Dependencies & Execution Order

- Setup → Foundational → US1 → US2 → Polish → Delivery → Verification

## Parallel Example

```text
Task: T007 template lock/version tests
Task: T009 ARCHITECTURE doc
Task: T010 delegation doc
```

## Implementation Strategy

1. Version + lock
2. Save/Delete integration + tests
3. Docs drift
4. Polish → Delivery → Verification

## Notes

- 入口矩阵测试/美元成本精确回滚记录为后续
- 不改前端/协议
- PR 包含 `spec/agent-store-docs/`
