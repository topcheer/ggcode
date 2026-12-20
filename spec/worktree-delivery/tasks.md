# Tasks: Worktree 交付与回收（Workstream 4b）

**Input**: `spec/worktree-delivery/`
**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/worktree-delivery`
**Branch**: `feat/worktree-delivery`（base `origin/main`）
**Rule**: Go 命令带 `-tags goolm`；不改 legacy TUI/WebUI/ACP/IM；不改主树。

## Format: `[ID] [P?] [Story] Description`

## Path Conventions

- `internal/subagent/`、`internal/tool/`、`cmd/ggcode/tui2_open.go`、`docs/guide/`

---

## Phase 1: Setup

- [X] T001 Verify worktree/branch/base/spec
- [X] T002 [P] Baseline tests: `go test -tags goolm ./internal/subagent/... ./internal/tool/...`
- [X] T003 [P] Confirm pinned gofmt

## Phase 2: Foundational

- [X] T004 Add `RunnerConfig.OnWorktreeComplete` and call it after RunStream in `internal/subagent/runner.go`
- [X] T005 Add `autoCommitAgentWorktree` helper (dirty check, add/commit, author fallback, no-op clean) in `internal/tool/worktree_tools.go`
- [X] T006 Set the hook in `SpawnAgentTool.Launch` in `internal/tool/spawn_agent.go`
- [X] T007 Change `resolveWorktreeBase` order to HEAD → origin/main → main → master in `internal/tool/worktree_tools.go`

## Phase 3: User Story 1 - 自动提交 (P1)

- [X] T008 [US1] Ensure auto-commit runs on success/failure/cancel and never fails the run; debug on error
- [X] T009 [US1] Annotate `wait_agent` with worktree dirty/last commit in `internal/tool/wait_agent.go`
- [X] T010 [P] [US1] Add dirty/clean/failure/merge-delivery tests in `internal/tool/` / `internal/subagent/`
- [X] T011 [US1] Run focused tests and fix

## Phase 4: User Story 2 - Base HEAD (P2)

- [X] T012 [US2] Update base tests and notes/docs for HEAD-first behavior in `internal/tool/worktree_tools_test.go` + docs
- [X] T013 [US2] Run focused base tests and fix

## Phase 5: User Story 3 - Worktree GC (P2)

- [X] T014 [US3] Implement `WorktreeGCTool` (older_than_hours 72, dry_run true, include_branches true) in `internal/tool/worktree_tools.go` or new file
- [X] T015 [US3] Register `worktree_gc` alongside worktree tools in `internal/tool/` / `cmd/ggcode/tui2_open.go`
- [X] T016 [P] [US3] Add GC dry-run/delete/skip tests with temp git repos
- [X] T017 [US3] Run focused GC tests and fix

## Phase 6: Polish

- [X] T018 [P] Update docs `multi-agent-modes.md` / `delegation.md` (auto-commit, base HEAD, GC)
- [X] T019 [P] Pinned gofmt
- [X] T020 Run `go vet -tags goolm` affected packages
- [X] T021 Run `go build -tags goolm ./...` + full affected tests
- [X] T022 Residual checks: diff-check, go.mod unchanged, main tree clean

## Phase 7: Delivery

- [X] T023 Verify main tree untouched
- [X] T024 Commit explicit paths with conventional message `feat(worktree): auto-commit and garbage-collect agent worktrees`
- [X] T025 Push `feat/worktree-delivery` and create Ready PR (check existing; body-file; include spec); return URL

## Phase 8: Verification

<!-- verification_scope: build-only -->

- [X] T026 Build/test: `go build -tags goolm ./...` + affected suites; optionally `make verify-ci`
- [X] T027 Deploy/smoke: build binary, `--version`, run focused worktree delivery/GC scenarios; capture `/tmp/worktree-delivery-smoke.txt`

### Verification results (2026-12-21)

- Build: `go build -tags goolm ./...` PASS; `go vet -tags goolm` on affected packages PASS; pinned gofmt PASS.
- Tests: `go test -tags goolm -count=1 -p 1 -parallel 1 ./internal/subagent/... ./internal/tool/... ./internal/agentruntime/... ./cmd/ggcode/...` PASS (`subagent` 5.8s, `tool` 138.2s, `agentruntime` 31.0s, `cmd/ggcode` 26.6s).
- Smoke (`/tmp/worktree-delivery-smoke.txt`): 5/5 runner hook, 9/9 auto-commit/base/annotation, 8/8 GC PASS; binary `/tmp/ggcode-worktree-delivery --version` OK; no panic/fatal.
- Boundary: `TestSubAgentToolBoundaryAudit` + `TestTeammateToolBoundaryAudit` PASS (`worktree_gc` registered and denied to children/teammates; trial_fork list updated).
- Delivery: PR #6153 Ready, contains `spec/worktree-delivery/{spec,plan,tasks}.md`; main tree clean; `internal/tui`/WebUI/ACP/IM and `go.mod`/`go.sum` untouched; `origin/main` merged (branch current).

| Story | Result | Evidence |
|---|---|---|
| US1 隔离 worktree 自动提交 | PASS | runner hook 5/5 (success/failure/timeout/hook-error/not-called-without-worktree; panic path source-verified in recover defer), auto-commit dirty/clean/failure/merge-delivery 4/4, wait_agent/list_agents annotations 3/3 |
| US2 Worktree base 优先 HEAD | PASS | `TestResolveWorktreeBasePrefersParentHEAD`, `TestResolveWorktreeBaseFallsBackToOriginMainWithoutHEAD` |
| US3 Worktree GC | PASS | dry-run/live/include_branches/skips/current/per-item error/non-git/negative-hours 8/8 |
| US4 安全交付 | PASS | isolated worktree + branch + Ready PR with spec; main tree clean |

Pre-existing, not from this PR (reproduced on `origin/main`): on macOS `make verify-ci` with default `CGO_ENABLED=0` fails vet (`bgLivePermissionOK`); goroutine gate flags `internal/auth/deveco_login.go` and `internal/tool/screen_ring.go`; `internal/im` `TestJSONFileBindingStore_OldFileWithoutContextToken` is environment-flaky (`/tmp/ws` exists → duplicate map key → map-order-dependent). Out of scope (IM deferred to Workstream 5).

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T004
  T002 --> T004
  T003 --> T004
  T004 --> T005
  T005 --> T006
  T006 --> T008
  T008 --> T009
  T009 --> T010
  T010 --> T011
  T007 --> T012
  T012 --> T013
  T014 --> T015
  T015 --> T016
  T016 --> T017
  T011 --> T018
  T013 --> T018
  T017 --> T018
  T018 --> T019
  T019 --> T020
  T020 --> T021
  T021 --> T022
  T022 --> T023
  T023 --> T024
  T024 --> T025
  T025 --> T026
  T026 --> T027
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Files | Notes |
|---|---|---|---|
| Setup | T001–T003 | root | T002/T003 并行 |
| Foundational | T004–T007 | runner/worktree | T005/T007 并行 |
| US1 | T008–T011 | runner/tool | 顺序 |
| US2 | T012–T013 | worktree tests/docs | 顺序 |
| US3 | T014–T017 | worktree GC | T016 在 T015 后 |
| Polish | T018–T022 | docs/root | T018/T019 并行 |
| Delivery | T023–T025 | root | 串行 |
| Verification | T026–T027 | root | 串行 |

## Dependencies & Execution Order

- Setup → Foundational → US1/US2/US3 → Polish → Delivery → Verification
- US1 依赖 auto-commit hook；US2/US3 独立
- Delivery/Verification 串行

## Parallel Example

```text
Task: T005 auto-commit helper
Task: T007 base HEAD
Task: T014 worktree GC
```

## Implementation Strategy

1. Hook + auto-commit helper + base HEAD
2. Auto-commit/wait_agent
3. Base HEAD tests/docs
4. Worktree GC
5. Polish → Delivery → Verification

## Notes

- GC 默认 dry-run；只删 clean+merged 的非当前 agent worktree
- 跨会话 namespace / receipts / WebUI/ACP/IM 归 Workstream 5
- PR 包含 `spec/worktree-delivery/`
