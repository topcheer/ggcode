# CI integration

## Checking CI from the agent: `ci_status`

`internal/tool/ci_status.go` wraps the GitHub CLI (`gh` must be installed and
authenticated; GitHub repositories only). Read-only - it cannot trigger,
cancel or rerun workflows. The system prompt tells the agent to call it after
a push and to read the logs when CI failed.

| `action` | Query | Output |
|---|---|---|
| `status` (default) | `gh run list --branch <branch> --limit 1` | `CI PASSED` / `CI FAILED` / `CI CANCELLED` / `CI IN PROGRESS` with workflow name, short commit SHA, event and run ID; `No workflow runs found for branch ...` when there are none. |
| `list` | `gh run list --limit 10` (all branches) | `Recent CI runs in <owner/repo>:` with one line per run: status icon, status, workflow, branch, event, run ID. |
| `logs` | latest failed run on the branch, then `gh run view <id> --json jobs` | `Failed run <id> (<workflow>) in <owner/repo>:` with each failed job and `-> Step #n FAILED: <name>`, then `Failure logs:` - the last 100 lines of `gh run view --log-failed` when the log is longer. |

Parameters: `branch` (default: current git branch), `path` (default: current
directory), `pr` (PR number), `description` (required). `pr` resolves the
PR's head branch with `gh pr view <n> --json headRefName` and takes
precedence over `branch`: from a `main` checkout the default reports main's
checks while the PR head may be red.

```json
{"action": "status", "pr": 5035, "description": "check PR head CI"}
{"action": "logs", "pr": 5035, "description": "read failure logs"}
```

The tool fails fast with `Not a GitHub repository or gh not authenticated`
when `gh repo view` does not succeed.

## What GitHub Actions runs

`.github/workflows/ci.yml`, on pushes to `main`/`master`, pull requests and
manual dispatch:

- **Test**: refuses tracked Flutter build artifacts; `go build -tags goolm`
  of `./cmd/ggcode`; cross builds for `windows/amd64` and `darwin/arm64`;
  `go vet -tags goolm` (also `GOOS=windows`); then `go test -tags goolm -p 1
  -timeout 300s`. On pull requests the package set comes from
  `go run ./internal/citestselect/ciselect -changed <files>` (changed
  packages plus reverse-dependency closure; `go.mod`/`go.sum`/`ci.yml`/
  selector changes or any doubt select the full suite); pushes, dispatches
  and PRs labelled `full-test` always run
  `./cmd/... ./internal/... ./desktop/wailskit/...`. The `ggcode-relay`
  module is built, vetted and tested on every event.
- **Screen backends** (`ubuntu-latest`, `windows-latest`): only when
  `internal/screen/`, `internal/tool/desktop_*`, `internal/tool/screen_agent`,
  `go.mod`/`go.sum` or the workflow changed - X11 tests under `xvfb-run`, a
  dual-head Xorg run, and the Windows native tests.
- **webui-dist-freshness** (PRs touching `web/` or
  `internal/webui/dist/`): rebuilds the web UI with pnpm and fails if the
  committed `internal/webui/dist` differs (`make build-all` refreshes it).
- **mobile-test** (PRs touching `mobile/`): `flutter pub get` + `flutter test`.
- **lint**: `gofmt -l .` must be empty.
- **site** (PRs touching `docs/site/` or the pages workflow): `astro check`,
  two production builds (root base and `/ggcode` base) and Lighthouse CI
  budgets.

## Local equivalent

| Command | Runs |
|---|---|
| `make lint` | `go vet -tags goolm ./...` |
| `make test` | `go test -tags goolm -p 1 -parallel 1 -timeout 600s ./...` |
| `make verify-ci` (alias `make ci`) | `scripts/dev/verify-ci.sh`, the pre-commit check described below |

`verify-ci.sh` runs the Go checks with the go.mod-pinned toolchain
(`scripts/dev/gofmt-pinned.sh`), `CGO_ENABLED=0`, `GOTOOLCHAIN=local`, git
config isolation and the ZAI keys removed from the environment:

1. gofmt over `./cmd ./internal`;
2. `go mod download`, `go build -tags goolm ./cmd/ggcode`, `go vet -tags goolm
   ./...`, `go vet` for `GOOS=windows`;
3. the goroutine protection check (`go run ./scripts/dev/goroutine_check.go`);
4. `go test -tags goolm -timeout 300s` per chunk (`./cmd`, then each
   `./internal/<dir>`), `-p`/`-parallel`/`GOMAXPROCS` chosen from free memory
   (4, 2 or 1) and capped by load average; an OOM-killed step is retried with
   half the concurrency (up to 5 times).

A green verdict is cached per tree fingerprint (HEAD, diff, untracked files)
for 30 minutes and short-circuits the next run (`VERIFY_CI_NO_SHORTCUT=1`
disables that); concurrent runs serialize on a lock for up to 90 s.
`VERIFY_CI_FULL=1` adds cross-compiles for `linux/amd64` and `windows/amd64`,
the `desktop/ggcode-desktop-wails` module (gofmt, vet, tests with cgo), the
desktop frontend Vitest suite, and `scripts/eval/validate_tasks.py`.
`VERIFY_CI_MEMLIMIT` overrides the `GOMEMLIMIT` (default 2GiB).

CI test selection is implemented in `internal/citestselect` (the `ciselect`
command under `ciselect/`); the selector's own package is always full-tested.
