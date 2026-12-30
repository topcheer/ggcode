# ggcode release process

This document is the operator playbook for publishing a new `ggcode` release. It covers the local prep, the exact Git flow, what every GitHub Actions workflow does, which files must be updated, how the site branch is refreshed, and the common failure modes.

## 1. Release model

The repository uses a **tag-driven release flow**:

1. Prepare the release commit on `main`.
2. Push `main`.
3. Create and push a tag named `vX.Y.Z`.
4. GitHub Actions publishes binaries, OS packages, and the static download mirror.

The main release workflow is `.github/workflows/release-mas.yml` ("Release MAS"; there is no `release.yml`). It triggers on:

- `push.tags: ["v*"]` for real releases
- `workflow_dispatch` for manual packaging / dry-run style jobs

The VS Code extension has its own tag series, `vscode-vX.Y.Z`, and its own workflow (section 13);
those tags do not trigger `Release MAS`.

## 2. Files that usually change in a normal release

At a minimum, check these files before tagging:

| Purpose | File |
| --- | --- |
| GitHub release notes body | `docs/releases/vX.Y.Z.md` |
| Release notes index pointer | `docs/releases/README.md` |
| Project quick reference pointer | `AGENTS.md` (`| Current release | vX.Y.Z |` row; `GGCODE.md` carries no release pointer) |

Notes:

- The Go CLI version embedded in binaries comes from the Git tag through GoReleaser ldflags, not from a hard-coded source file.
- If a tag-specific notes file does not exist, `scripts/release/render-notes.sh` falls back to a generated notes body based on commit subjects.
- Do **not** edit an older release note file in place; create a new `docs/releases/vX.Y.Z.md`.

## 3. Local pre-release checklist

### 3.1 Update release notes

There is **one notes file per release**, named after the tag; PRs do not create one each (their release-note text travels in the PR body and is folded into the draft - see `docs/releases/README.md`). At release time, confirm the draft carries the final version number:

```bash
docs/releases/vX.Y.Z.md
```

Recommended structure:

1. `# ggcode vX.Y.Z`
2. `## Highlights`
3. `## Fixes and improvements`
4. `## Upgrade notes`
5. `## Compare`

The compare link format is:

```text
https://github.com/topcheer/ggcode/compare/vPREV...vNEXT
```

### 3.2 Update version references

For a normal release, bump these version references together:

1. `AGENTS.md` → the `| Current release | vX.Y.Z |` row
2. `docs/releases/README.md` → current release notes pointer

### 3.3 Sync the model capability table

Regenerate the static model capability table (context windows, max output tokens, vision support) from the models.dev catalog (`https://models.dev/api.json`). This keeps `supports_vision` inference and context-window auto-detection current for newly released models:

```bash
make sync-model-caps
```

This rewrites `internal/config/context_window.go` and
`internal/config/vendor_defaults.go` (formatted with the pinned gofmt), then verifies the generated code builds.
Review the diff (`git diff internal/config/`) and include any changes in the
release commit. No diff means the table is already current. Needs network
access to models.dev; skip only if offline.

### 3.4 Run CI-aligned local validation

Use the repository’s CI-equivalent check:

```bash
make verify-ci
```

That runs `scripts/dev/verify-ci.sh`, which does:

1. `scripts/dev/gofmt-pinned.sh -l ./cmd ./internal` cleanliness check (the go.mod-pinned gofmt)
2. `go mod download`
3. `go build -tags goolm -o /tmp/ggcode ./cmd/ggcode`
4. `go vet -tags goolm ./...`, native and `GOOS=windows`
5. goroutine canary check (`go run ./scripts/dev/goroutine_check.go ./internal ./cmd ./desktop`)
6. `go test -tags goolm` over `./cmd` and each `./internal/<pkg>` chunk - unit tests only, no integration tag
7. with `VERIFY_CI_FULL=1`: cross-compile (linux/amd64, windows/amd64), desktop-module `gofmt` / `go vet` / `go test`, desktop frontend Vitest, and `python3 scripts/eval/validate_tasks.py`

`make verify-ci` (and every CI workflow) passes `-tags goolm` only. None of the integration tiers below run in CI — Tier 1 is a manual pre-release step.

### Integration test tiers

Integration tests use Go build tags to separate three tiers:

| Tier | Build tag | What it runs | When to use |
|------|-----------|--------------|-------------|
| **Tier 1** | `integration` | Mock/local tests — no API keys, no network, no external services | Pre-release + local dev (CI does not run it) |
| **Tier 2** | `integration_local` | Tests requiring LLM API key (`ZAI_API_KEY` or `GGCODE_ZAI_API_KEY`) | Local dev only (needs key) |
| **Tier 3** | `integration_service` | Tests requiring external services (IM/QQ/TG adapters) | Local dev only (needs service config) |

```bash
# Tier 1 (no keys, no network) — run before every release; no CI job passes the tag
go test -tags "goolm,integration" ./cmd/... ./internal/...

# Local dev with LLM (Tier 1 + 2)
go test -tags 'goolm,integration,integration_local' ./cmd/... ./internal/...

# Full suite (Tier 1 + 2 + 3)
go test -tags 'goolm,integration,integration_local,integration_service' ./cmd/... ./internal/...
```

Tier assignment by file:

**Tier 1** (`integration` — no keys, no network):
- `cmd/e2e_test/worktree_e2e_test.go` — git worktree operations
- `internal/context/integration_test.go` — context summarization
- `internal/im/adapter_close_e2e_test.go` — adapter lifecycle
- `internal/im/pc_e2e_test.go` — PC adapter
- `internal/mcp/integration_test.go` — MCP protocol
- `internal/swarm/e2e_test.go` — swarm orchestration
- `internal/swarm/collab_e2e_test.go` — collaborative editing
- `internal/task/e2e_test.go` — task management

**Tier 2** (`integration_local` — needs API key):
- `cmd/e2e_test/builtin_tools_e2e_test.go` — LLM tool execution
- `cmd/e2e_test/worktree_llm_e2e_test.go` — LLM worktree tests
- `internal/a2a/a2e2e_test.go` — A2A mDNS discovery
- `internal/a2a/e2e_test.go` — A2A real calls
- `internal/a2a/e2e_mesh_test.go` — A2A mesh
- `internal/a2a/multi_agent_test.go` — multi-agent
- `internal/provider/integration_test.go` — provider integration
- `internal/tool/e2e_test.go` — tool execution with LLM
- `internal/acp/acp_e2e_test.go` — ACP agent half over an in-process pipe transport
- `tests/acp_integration/acp_integration_test.go` — full ACP lifecycle

The real `ggcode acp` binary on the wire, against a fake model, is checked by `scripts/acp_e2e/run.sh` (see [ACP](guide/acp.md)); it is not a `go test` tier.

**Tier 3** (`integration_service` — needs external service):
- `internal/im/qq_e2e_test.go` — QQ adapter
- `internal/im/qq_send_e2e_test.go` — QQ sending
- `internal/im/tg_e2e_test.go` — Telegram adapter

Important details:

- CI runs **no** integration tier: `ci.yml`, `release-mas.yml`, `make test` and `make verify-ci` all pass `-tags goolm` only. Run Tier 1 yourself before tagging: `go test -tags "goolm,integration" ./cmd/... ./internal/...`.
- The verify-ci script unsets `ZAI_API_KEY`, `GGCODE_ZAI_API_KEY`, and `ZAI_MODEL`.
- The script also clears inherited `GIT_*` environment variables so nested test repos behave like CI.

### 3.5 Bump mobile build number (every release)

Every `v*` tag triggers the mobile release pipeline (`.github/workflows/mobile-release.yml` builds and ships Android and iOS regardless of whether `mobile/flutter/` changed), so bump the build number **before** the release commit on every release. Build numbers use the format `YYYYMMDDNN` (date + 2-digit daily sequence):

```bash
# Auto-increment from current value (same day → +1, new day → reset to 01)
cd mobile/flutter && bash scripts/version_sync.sh X.Y.Z

# The script updates all four files in sync:
#   .build-number                        → raw build number
#   pubspec.yaml                         → version: X.Y.Z+YYYYMMDDNN
#   android/app/build.gradle.kts         → versionCode + versionName
#   ios/Runner/Info.plist                → CFBundleVersion + CFBundleShortVersionString
```

Stage all four files as part of the release commit. Each mobile release within the same day must have a distinct build number — TestFlight and Google Play reject duplicates.

**Do not automate this in git hooks.** A pre-push hook that auto-bumps causes an infinite push loop (hook creates commit → push doesn't include it → next push bumps again).

**TestFlight-only builds (no version bump).** To ship a new iOS build to internal TestFlight testers without a new version — e.g. to validate a change like a lowered deployment target before the next release — keep `X.Y.Z`, bump only the build number (`version_sync.sh X.Y.Z` with the current version; Apple rejects a `CFBundleVersion` that is not higher than the last upload, and the next release's auto-bump must also land above it, so commit the bump), push `main`, then dispatch `Mobile Release` with `platform=ios` and `testflight_only=true` (leave `version` / `build_number_override` empty so `pubspec.yaml` is the source of truth). `testflight_only` runs only `fastlane upload_testflight`: it does **not** expire other builds, submit a Beta App Review, or submit for App Store Review, so a version already waiting for review is untouched. Use `expire_and_promote` later if the build should go to External Testing.

**TestFlight-only build from any branch, without a repo bump.** `Mobile Release` dispatch accepts `--ref <branch>` plus `platform=ios`, `testflight_only=true`, `version=X.Y.Z` (a `v` prefix or `-rc` suffix is stripped) **and** `build_number_override=YYYYMMDDNN`. In that mode the workflow writes both values straight into `ios/Runner/Info.plist` before the build - the plist carries literal values (see `version_sync.sh`), so this is the only place Xcode reads them from - and skips the `pubspec.yaml` guard. `build_number_override` is mandatory: Apple rejects a build whose `CFBundleVersion` is not above the last upload of that version, so pick the next number yourself (the run fails fast if you forget it). Nothing is committed; the next regular release must still go through `version_sync.sh`.

```bash
gh workflow run mobile-release.yml --ref main \
  -f platform=ios -f testflight_only=true -f version=1.3.302 -f build_number_override=2026120202
```

### 3.6 Know what the pre-commit hook will do

If `.githooks/pre-commit` is installed (`make install-git-hooks`), `git commit` will:

1. run `scripts/dev/gofmt-pinned.sh -w` on the staged `.go` files
2. re-stage those files
3. run `go vet -tags goolm ./...`
4. run `CGO_ENABLED=0 go build -tags goolm -o /dev/null ./cmd/ggcode`

So a commit may fail on vet or a build error even after you already ran checks if something changed between runs. `GGCODE_SKIP_CI_HOOK=1` bypasses the hook; don't ship that.

## 4. Exact release command flow

The intended operator flow is:

```bash
git add <release files>
git commit -m "release: vX.Y.Z"
git push origin main
git tag vX.Y.Z
git push origin vX.Y.Z
```

Why this order matters:

1. The release commit must exist on `main`.
2. The tag is what triggers the release workflow.
3. Pushing the tag before the release commit is on `main` is easy to avoid and makes the history harder to reason about.

**`main` is a protected branch.** A direct `git push origin main` is only accepted from an
identity that holds the bypass (the repository admin); any other identity gets

```
remote: error: GH006: Protected branch update failed for refs/heads/main.
remote: - Changes must be made through a pull request.
```

while the tag push in the next step succeeds from either identity - the result is a tag whose
release commit is not on `main`. So either push `main` with the admin identity (as the
v1.3.294 and v1.3.295 releases did), or open a PR for the release commit and merge it before
tagging. Before tagging, confirm the commit landed:

```bash
git ls-remote origin refs/heads/main   # must print the release commit
```

### 4.1 Mac App Store review slot

A `v*` tag also runs `deploy-mas.yml`, which uploads GGCode Desktop to App Store Connect and
submits it through `scripts/release/mas-submit-review.sh`. ASC allows one version of an app
in the review slot at a time, and the script handles that slot itself:

- a **`WAITING_FOR_REVIEW`** version of the same app is developer-rejected and replaced by the
  new build (v1.3.295 took over the slot v1.3.294 was waiting in), so a desktop version waiting
  for review does **not** block cutting a tag;
- an **`IN_REVIEW`** version cannot be developer-rejected - the script fails fast
  (`version X is IN_REVIEW ... wait for the review to complete, then re-run`). Do not tag while
  GGCode Desktop is actively being reviewed; wait for that review to finish first.
- the build lookup pages through `/v1/apps/{id}/builds` (the endpoint is unsorted and caps a page
  at 50; the app passed 50 builds with v1.3.302, whose build sat on page 2). `bash
  scripts/release/mas-submit-review.sh --self-test` is the local check for any change to that flow.
- **What's New is NOT set by the script on the long-lived review slot.** ASC keeps `whatsNew`
  read-only (409 `STATE_ERROR`) on the version that gets renamed in place release after release
  (measured on v1.3.302: 28 attempts over 5 minutes, while a `description` PATCH on the same
  localization returned 200). The release still submits; the script only warns. Add the notes in
  App Store Connect when they matter.
- if the workflow fails **after** the upload step (the pkg is already in ASC), do not re-tag: run the
  script locally against the uploaded build (`--app-id 6771007556 --version X.Y.Z --build <build
  number from the run log>` with the team API key) and it submits for review without re-uploading.

Do not build "wait for approval, then release" automation around the desktop review state.

**Desktop TestFlight-only build from any branch.** `Deploy Mac App Store` dispatch accepts `--ref <branch>` plus `package_version=vX.Y.Z` (mandatory - the `v0.0.0` default is rejected before anything touches ASC; a `-rc` suffix is stripped for `CFBundleShortVersionString`, the build number is a UTC timestamp) and `testflight_only=true`. The run builds, signs and uploads the pkg exactly like a tag run, polls the build until it is `VALID`, and then stops (`mas-submit-review.sh --no-submit`): the review slot is never touched, so a desktop version waiting for review is safe. Tag pushes always submit.

```bash
gh workflow run deploy-mas.yml --ref main -f package_version=v1.3.302 -f testflight_only=true
```


## 5. What the release workflow does

The main workflow is `.github/workflows/release-mas.yml` ("Release MAS"). A tag push fans out through these jobs, in dependency order:

1. `dedup` - skips the run when an earlier successful run already handled the same tag (re-pushed tags do not publish twice). Manual dispatch never skips.
2. `changes` - compares the tagged commit with the previous tag and flags which areas changed (`cli`, `desktop_darwin`, `desktop_windows`, `desktop_linux`, `site`). On the first tag everything is built.
3. `verify` - the gate every other job waits for.
4. `release` - GoReleaser, release notes, then the installer and desktop jobs in parallel, then `upload-release-assets` and the publish jobs.

### 5.1 `verify`

Runs on Ubuntu before anything else:

1. `go mod download`
2. `go build -tags goolm -o /tmp/ggcode-release ./cmd/ggcode`
3. `go test -tags goolm -timeout 300s $(go list -tags goolm ./... | grep -v /desktop | grep -v ggcode-desktop)`
4. `go vet -tags goolm $(go list -tags goolm ./... | grep -v /desktop | grep -v ggcode-desktop)`

This differs from `make verify-ci`: release verification runs the non-desktop Go package set with `-tags goolm`, while `make verify-ci` runs the CI-aligned main-module checks plus desktop-module validation when `VERIFY_CI_FULL=1`.

### 5.2 `release` (GoReleaser)

If `verify` succeeds and `cli` changed (always on `workflow_dispatch`):

1. installs Syft
2. installs GoReleaser and runs `goreleaser check` (non-fatal)
3. runs `goreleaser release --clean` for tag-driven releases, `goreleaser release --snapshot --clean --skip=publish` for manual `workflow_dispatch`
4. renders release notes with `scripts/release/render-notes.sh` and sets the GitHub Release body with `gh release edit`
5. attaches the full `docs/releases/vX.Y.Z.md` as the asset `release-notes-vX.Y.Z.md` whenever that file exists (the body may be capped, see section 8)
6. uploads the `dist/` directory as a workflow artifact named `goreleaser-dist`

### 5.3 Installer and desktop jobs

After `verify`, these jobs build in parallel (tag runs only, gated on the matching `changes` flag):

| Job | What it builds |
|-----|----------------|
| `release-macos-pkg` | `.pkg` via `scripts/release/build-macos-pkg.sh` |
| `release-windows-msi` | `.msi` via `scripts/release/build-windows-msi.ps1` (WiX 4) |
| `build-desktop-darwin` | macOS `.dmg` via `scripts/release/build-desktop-darwin.sh` (Wails) |
| `build-desktop-windows` | `ggcode-desktop.exe` via `scripts/release/build-desktop-windows.ps1` (Wails) |
| `build-desktop-linux-amd64`, `build-desktop-linux-arm64` | Linux desktop packages via `scripts/release/build-desktop-linux.sh` |

The desktop application uses the separate module `desktop/ggcode-desktop-wails/go.mod`, Wails (Go backend + web frontend), `CGO_ENABLED=1`, the `goolm` tag, and `make build-desktop-wails` for local builds.

### 5.4 Asset upload and publish jobs

- `upload-release-assets` collects the artifacts of the jobs above (and the CLI archives when `cli` changed) onto the GitHub Release. Manual dispatch runs stop before publishing.
- `publish-winget` (desktop) and `publish-winget-cli` (CLI) run `scripts/release/publish-winget.ps1` after the assets are up.
- `publish-homebrew-desktop` updates the Homebrew Cask for the desktop app.

The smoke scripts in `scripts/release/` (`smoke-binary.sh` / `.ps1`, `smoke-installer.sh`) are not wired into any workflow; run them by hand against a built artifact when you need to.

### 5.5 Release asset mirror and site deployment branch refresh

Release assets are mirrored at **https://download.ggcode.dev** by a Cloudflare Worker
(`workers/download-mirror/`): it resolves `releases/latest`, streams the assets from GitHub
and caches them at the edge, so the mirror needs **no per-release publishing step** and
nothing in the release workflow. URLs: `/latest/manifest.json` (built from the tag's
`checksums.txt`, no GitHub API call), `/latest/checksums.txt`, `/vX.Y.Z/<asset>`. The
installers use it as their download base and fall back to GitHub for every step.

`publish-site-release-branch` runs only when `docs/site/**` changed between the previous tag
and this one. It pushes the site (not the assets) to the deployment branch
`copilot/site-release-update`:

```bash
./scripts/release/publish-site-branch.sh \
  --target-branch "copilot/site-release-update" \
  --source-label "${GITHUB_REF_NAME}"
```

## 6. What GoReleaser publishes

The GoReleaser config lives in `.goreleaser.yaml`.

### 6.1 Binary matrix

The main CLI binary is built from:

```text
./cmd/ggcode
```

Platforms:

- `linux`
- `darwin`
- `windows`

Architectures:

- `amd64`
- `arm64`

### 6.2 Embedded version metadata

GoReleaser injects:

- `internal/version.Version={{ .Version }}`
- `internal/version.Commit={{ .Commit }}`
- `internal/version.Date={{ .Date }}`

### 6.3 Archive naming

Archives are emitted like:

- `ggcode_linux_x86_64.tar.gz`
- `ggcode_linux_arm64.tar.gz`
- `ggcode_darwin_x86_64.tar.gz`
- `ggcode_darwin_arm64.tar.gz`
- `ggcode_windows_x86_64.zip`
- `ggcode_windows_arm64.zip`

### 6.4 Additional packages

GoReleaser also builds native packages via NFPM:

- `.deb`
- `.rpm`
- `.apk`
- `.ipk`
- Arch Linux package (`.pkg.tar.zst`)

It also generates:

- `checksums.txt`
- SBOMs for archive artifacts

## 7. Static site publishing outside a release

The repository also has `.github/workflows/site-release.yml` ("Publish Site").

This is separate from the normal release flow and runs when:

1. `docs/site/**`, `.github/workflows/site-release.yml` or `scripts/release/publish-site-branch.sh` changes on `main`, or
2. someone manually dispatches the workflow (optional `target_branch` input)

It pushes the built site to the deployment branch `copilot/site-release-update` through `scripts/release/publish-site-branch.sh`, then purges the Cloudflare cache once the Railway deployment that serves the branch has picked it up.

SEO / GEO baseline for the site (structured data, `llms.txt`, robots, canonical
redirects) and the Cloudflare-side settings that live outside the repo are
documented in [`docs/site/SEO.md`](site/SEO.md); run its operator checklist after
a site deploy.

## 8. How release notes are chosen

Release notes are resolved by `scripts/release/render-notes.sh`.

Resolution order:

1. If `docs/releases/vX.Y.Z.md` exists, use it as-is.
2. Otherwise:
   - find the previous tag
   - generate a compare link
   - generate a filtered changelog from commit subjects

The fallback changelog excludes commits whose subjects start with:

- `docs:`
- `ci:`
- `chore:`
- `style:`

GitHub rejects a release body over 125,000 characters, so `render-notes.sh` keeps the heading and as many whole lines as fit under 120,000 and appends a pointer to the full notes; the workflow uploads the complete file as `release-notes-vX.Y.Z.md` on the release.

## 9. Recommended operator checklist

Use this checklist for every real release:

1. Finish code changes.
2. Create `docs/releases/vX.Y.Z.md`.
3. Update the `AGENTS.md` `Current release` pointer.
4. Update `docs/releases/README.md` current pointer.
5. **Every release** (every tag builds and ships mobile): `cd mobile/flutter && bash scripts/version_sync.sh X.Y.Z` then stage the four updated files.
6. Run `make sync-model-caps` and stage any diff in `internal/config/` (see §3.3).
7. Run `make verify-ci`.
8. Review `git status`.
9. Commit `release: vX.Y.Z`.
10. Push `main`.
11. Create and push tag `vX.Y.Z`.
12. Monitor GitHub Actions - **all workflows must reach `completed` / `success` before the release is considered done**. A `v*` tag fans out to (check with `gh run list --branch vX.Y.Z`):
    - `Release MAS` (dedup → verify → GoReleaser → macOS pkg / Windows msi / desktop builds → upload release assets → winget / Homebrew → site branch)
    - `Mobile Release` (verify → build & deploy Android / iOS; runs on every `v*` tag)
    - `Deploy Mac App Store` (GGCode Desktop: build, sign, upload, submit for review - see §4.1)
    - `docker-release` (container images)
    - `store-submission` (Microsoft Store). If the previous version's submission is still in Store certification, the run **defers** (exit 0 with a notice: "Windows publish for <version> deferred - re-dispatch store-submission after it publishes") instead of failing; once that submission publishes, run the workflow's `workflow_dispatch` from `main` with the four-part package version. Never delete a committed Store submission to make room - that skips a Store version irreversibly (`-DeletePendingSubmission` is the explicit opt-in). A commit that fails with `InvalidState: Submission has active validation errors which cannot be exposed via API` is deterministic and must be read in Partner Center; the script no longer PUTs the retired empty `pricing.sales` resource, and the MSIX is kept as the `submitted-msix` artifact even when the submit step fails.
    - on `main`: `CI` (build → vet → test)
13. If any workflow fails:
    - `gh run view <run-id> --log-failed` to identify root cause
    - Fix the issue locally, commit, push to `main`
    - **Delete the tag** (`git push origin :refs/tags/vX.Y.Z && git tag -d vX.Y.Z`) and **re-tag** on the fix commit
    - Re-monitor all workflows from step 11
14. Confirm the release assets exist on GitHub (`gh release view vX.Y.Z`).
15. Confirm `https://download.ggcode.dev/latest/manifest.json` reports the new tag and `https://download.ggcode.dev/latest/checksums.txt` matches the release's `checksums.txt` (the mirror is a Worker and needs no publishing; if it does not update, check `/healthz` and the Worker deploy).
16. ACP Registry entry (`acp-registry/agent.json`): no per-release step. Once ggcode is listed, the registry follows GitHub Releases on its own (hourly: it rewrites `/vX.Y.Z/` in the archive URLs and takes SHA-256 from the GitHub asset digests). If the entry is stale or the release asset naming changes, run `scripts/release/acp-registry-entry.py vX.Y.Z --verify-urls` and commit the result; `--check` is the read-only form.

## 10. Recommended monitoring commands

Useful commands after pushing a tag:

```bash
gh run list --limit 10
gh run list --workflow "Release MAS" --limit 5
gh run watch <run-id>
gh release view vX.Y.Z
```

> **Never trust `gh run watch` exit status alone** (#5274). `--exit-status` returns 0
> even when the trailing status poll failed transiently (observed: run 42415985612
> exited 0 while the run was still `in_progress`). After every watch that exits 0,
> do ONE independent final-state check before acting on the result:
>
> ```bash
> gh api repos/topcheer/ggcode/actions/runs/<run-id> --jq '{status, conclusion}'
> ```
>
> Proceed only when this shows `status=completed` and the expected `conclusion`.
> The same rule applies to any scripted gate that wraps `gh run watch`.

If a job fails and you need details:

```bash
gh run view <run-id> --log-failed
```

## 11. Common failure modes

### 11.1 Release notes point at the wrong version

Symptom:

- `AGENTS.md` or `docs/releases/README.md` still points to the previous release

Fix:

- update both pointers as part of the release commit

### 11.2 Local checks pass, commit still fails

Symptom:

- `git commit` fails during pre-commit

Cause:

- staged `.go` files were reformatted and need re-staging
- or the hook's `go vet` / build step failed

Fix:

- inspect the hook output
- re-stage any gofmt changes
- fix the vet / build error, then rerun `make verify-ci`

### 11.3 Tag exists but the release content is wrong

Symptom:

- the workflow publishes an unintended release body

Cause:

- the release commit was incomplete before tagging

Fix:

- the safest path is usually a follow-up patch release with a new tag

### 11.4 CI or Release workflow fails on pre-existing vet/lint issues

Symptom:

- `go vet -tags goolm ./...` fails on `sync.Mutex` copy-by-value or similar pre-existing warnings
- Release workflow's "Verify release inputs" step fails even though your code is clean

Cause:

- pre-existing issues in the codebase that CI's `go vet -tags goolm ./...` catches

Fix:

- fix the root cause (e.g. change `sync.Mutex` value fields to `*sync.Mutex` pointers)
- commit the fix, push to `main`
- delete and re-create the tag on the fix commit:

```bash
# Remove old tag locally and remotely
git tag -d vX.Y.Z
git push origin :refs/tags/vX.Y.Z

# Re-tag on the fix commit
git tag vX.Y.Z
git push origin vX.Y.Z
```

- re-monitor all workflows until every one reaches `completed` / `success`

### 11.5 Tag was moved after workflows already started

Symptom:

- a tag-triggered workflow fails with a message like `tag 'vX.Y.Z' does not point to the expected commit`
- release assets or package workflows were started from the wrong commit

Cause:

- the tag was deleted/re-created or force-moved while older tag workflows were still running

Fix:

- do not force-push `main` to chase the old workflow
- create a normal follow-up commit on `main` that fixes the bad release content
- move the tag only after `main` contains the fix:

```bash
git fetch origin main --prune
git reset --hard origin/main
# apply or commit the release-content fix here
git push origin main
git tag -f vX.Y.Z HEAD
git push origin vX.Y.Z
```

- treat failures from the superseded workflow run as expected; monitor only the newest run for the final tag commit

## 12. Manual packaging runs

The `Release MAS` workflow supports `workflow_dispatch` with `package_version`.

In manual mode:

- GoReleaser runs in snapshot mode
- publish is skipped
- release-note editing is skipped
- the job is best treated as a packaging / validation path, not a real release

The store pipelines also accept manual dispatch, always with `--ref <branch>` so the build comes from that branch's HEAD:

| Workflow | Inputs | Effect |
|---|---|---|
| `Deploy Mac App Store` (`deploy-mas.yml`) | `package_version` (required in practice), `testflight_only` | Full MAS build + upload; `testflight_only=true` stops after the build is `VALID` and skips review submission (section 4.1) |
| `Mobile Release` (`mobile-release.yml`) | `platform`, `testflight_only`, `version`, `build_number_override` | `platform=ios` + `testflight_only=true` uploads to TestFlight only; with `version` + `build_number_override` both are written into `ios/Runner/Info.plist` without a repo bump (section 3.5) |

## 13. VS Code extension releases

The VS Code extension (`vscode/`) is released by `.github/workflows/vscode-extension.yml`, separately from the core release:

| Trigger | Effect |
|---|---|
| `pull_request` touching `vscode/**`, the workflow or `internal/webui/dist/**` | Unit tests, then one `.vsix` per target (`darwin-arm64`, `darwin-x64`, `linux-x64`, `linux-arm64`, `win32-x64`, `win32-arm64`) with the runtime cross-compiled for it; nothing is published |
| `push.tags: ["vscode-v*"]` | The same build, then a GitHub release `vscode-v<version>` carrying the six packages, then a publish of all six to [Open VSX](https://open-vsx.org/extension/topcheer/ggcode) (`topcheer.ggcode`) |
| `workflow_dispatch` | Build only, unless the `publish` input is set |

Notes:

- To cut a release: set `version` in `vscode/package.json` to the version being released, get that commit onto `main`, and push the tag `vscode-v<version>` at it. A pushed tag is never moved; a fix ships as the next version.
- Each package carries the `ggcode` runtime built from the tagged commit. The runtime reports the core release it was built from (`git describe` of the nearest core tag, for example `1.3.307-6-g1a2b3c4`), not the extension version.
- `vscode-v*` does not match the `v*` pattern of `Release MAS`; the two tag series are independent, and the GitHub release of an extension tag is never marked as the repository's latest release.
- The build fails when the tag version differs from `version` in `vscode/package.json`, and when a package is not marked with its target platform: the registry would file it as `universal` and the packages would collide.
- A version already on the registry is skipped on a re-run. A published version cannot be replaced; fix forward with a new `vscode-v<version>` tag.
- Publishing needs one of:
  - a [trusted publisher](https://open-vsx.org/user-settings/trusted-publishers) registered for this repository and workflow by an owner of the `topcheer` namespace: the workflow's OIDC ID token is exchanged for a short-lived token (`id-token: write` on the publish job);
  - the `OVSX_PAT` repository secret, an Open VSX [access token](https://open-vsx.org/user-settings/tokens). It takes precedence.
- The `topcheer` namespace has to exist on Open VSX before the first publish (`npx ovsx create-namespace topcheer`, or once through the web UI).
- A trusted publisher is registered per extension and only once that extension has an active version: the first version of a new extension is published once with an access token (`npx ovsx publish <file>.vsix -p <token>`), then the registration is made under Settings > Trusted Publishers with the repository `topcheer/ggcode` and the workflow filename `vscode-extension.yml`.

## 14. Source of truth

If this document and the automation disagree, trust the code in:

1. `.github/workflows/release-mas.yml`
2. `.github/workflows/site-release.yml`
3. `.github/workflows/deploy-mas.yml` and `scripts/release/mas-submit-review.sh` (Mac App Store upload + review slot)
4. `.github/workflows/mobile-release.yml`
5. `.goreleaser.yaml`
6. `scripts/dev/verify-ci.sh`
7. `scripts/release/render-notes.sh`
8. `scripts/release/publish-site-branch.sh`
9. `.github/workflows/vscode-extension.yml`
