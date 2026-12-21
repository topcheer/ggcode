# Tasks: ACP 子代理 Policy 继承（Workstream 5b2a）

**Input**: `spec/acp-subagent-policy/`
**Worktree**: `/Volumes/new/ggai/ggcode/.ggcode/worktrees/agent-introspect-policy`
**Branch**: `feat/agent-introspect-policy`（base `origin/main`）
**Rule**: Go 命令带 `-tags goolm`；不改 legacy TUI/WebUI/IM/A2A；不改主树。

## Format: `[ID] [P?] [Story] Description`

## Path Conventions

- `internal/acp/session_runtime.go`、`internal/acp/agent_loop.go`、`internal/acp/*_test.go`

---

## Phase 1: Setup

- [X] T001 Verify worktree/branch/base/spec
- [X] T002 [P] Baseline tests: `go test -tags goolm ./internal/acp/...`
- [X] T003 [P] Confirm pinned gofmt

## Phase 2: Foundational

- [X] T004 Add `policyMu` + `policyProvider` + `SetPermissionPolicyProvider`/`permissionPolicy` in `internal/acp/session_runtime.go`
- [X] T005 Inject provider from `AgentLoop` after `al.policy` creation in `internal/acp/agent_loop.go`

## Phase 3: User Story 1 - 子代理继承 policy (P1)

- [X] T006 [US1] `SessionRuntime.registerAgents` agentFactory sets child policy from provider; nil debug; no approval handler
- [X] T007 [P] [US1] Add provider/child inheritance/bypass/nil tests in `internal/acp/`
- [X] T008 [US1] Run focused tests and fix

## Phase 4: User Story 2 - 无回归 (P2)

- [X] T009 [US2] Verify main agent/other ACP tests unaffected; add focused regression assertions
- [X] T010 [US2] Run `go test -tags goolm ./internal/acp/...` and fix

## Phase 5: Polish

- [X] T011 [P] Pinned gofmt
- [X] T012 Run `go vet -tags goolm ./internal/acp/...`
- [X] T013 Run `go build -tags goolm ./...` + full affected tests
- [X] T014 Residual checks: diff-check, go.mod unchanged, main tree clean

## Phase 6: Delivery

- [X] T015 Verify main tree untouched
- [X] T016 Commit explicit paths with conventional message `feat(acp): inherit session policy in subagents`
- [X] T017 Push `feat/agent-introspect-policy` and create Ready PR (check existing; body-file; include spec); return URL

## Phase 7: Verification

<!-- verification_scope: build-only -->

- [X] T018 Build/test: `go build -tags goolm ./...` + `./internal/acp/...`; optionally `make verify-ci`
- [X] T019 Deploy/smoke: build binary, `--version`, run focused ACP policy scenarios; capture `/tmp/acp-subagent-policy-smoke.txt`

### Verification Results — 2026-12-21 (build-only)

| Story | Result | Evidence |
|---|---|---|
| US1 子代理继承 policy (P1) | PASS | Focused ACP policy tests 5/5 PASS (`TestSessionRuntimePermissionPolicyProvider`, `TestACPSubAgentInheritsSessionPolicy`, `TestACPSubAgentFollowsModeSwitch`, `TestACPSubAgentWithoutPolicyProviderKeepsLegacyBehavior`, `TestACPSubAgentAskFailsClosed`); provider test race-clean under `-race` |
| US2 无回归 (P2) | PASS | `go build -tags goolm ./...` ok; `go test -tags goolm -count=1 -p 1 -parallel 1 ./internal/acp/... ./internal/subagent/... ./internal/permission/... ./internal/agentruntime/...` all ok; `go vet` on same packages clean |
| US3 安全交付 (P2) | PASS | PR #6158 Ready/OPEN; includes `spec/acp-subagent-policy/{spec,plan,tasks}.md`; main tree clean; all PR checks pass |

Notes:

- Smoke artifact: `/tmp/acp-subagent-policy-smoke.txt`; binary `/tmp/ggcode-acp-policy --version` → `dev` (exit 0).
- `make verify-ci` stops at `go vet ./...` on a pre-existing darwin + `CGO_ENABLED=0` issue: `internal/tool/desktop_ax_live_common_test.go:22:6: undefined: bgLivePermissionOK`. Reproduced identically on a pristine `origin/main` snapshot; this PR does not touch `internal/tool`.
- ACP `-race` outside the provider test hits the pre-existing harness race (`InteractiveRuntimeCore.Close` vs `sessionidx.Manager.Start`); CI does not run ACP with `-race`. No regression from this PR.

---

## 📊 Dependency Graph

```mermaid
graph TD
  T001 --> T004
  T002 --> T004
  T003 --> T004
  T004 --> T005
  T004 --> T006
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
```

## ⚡ Parallel Execution Guide

| Phase | Tasks | Files | Notes |
|---|---|---|---|
| Setup | T001–T003 | root | T002/T003 并行 |
| Foundational | T004–T005 | acp | 顺序 |
| US1 | T006–T008 | session_runtime/test | T007 在 T006 后 |
| US2 | T009–T010 | acp tests | 顺序 |
| Polish | T011–T014 | root | T011 并行 |
| Delivery | T015–T017 | root | 串行 |
| Verification | T018–T019 | root | 串行 |

## Dependencies & Execution Order

- Setup → Foundational → US1 → US2 → Polish → Delivery → Verification

## Parallel Example

```text
Task: T006 agentFactory policy inheritance
Task: T007 ACP policy tests
```

## Implementation Strategy

1. Provider + loop injection
2. Child factory inheritance + fail-closed
3. Regression + polish
4. Delivery → Verification

## Notes

- A2A introspection TUI2/daemon、WebUI 重连快照、模板 store/文档漂移归 5b2b/5c
- PR 包含 `spec/acp-subagent-policy/`
