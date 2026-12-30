# ggcode release process

Operator playbook for publishing a `ggcode` release: local prep, the Git flow, what each GitHub Actions workflow does, which files change, and recovery steps.

## 1. Release model

Tag-driven: prepare the release commit on `main`, push `main`, push a tag `vX.Y.Z`, GitHub Actions publishes. The main workflow is `.github/workflows/release-mas.yml` ("Release MAS"; there is no `release.yml`), triggered by `push.tags: ["v*"]` and by `workflow_dispatch` for packaging runs. The VS Code extension has its own tag series `vscode-vX.Y.Z` and workflow (section 10); those tags do not trigger `Release MAS`.

## 2. Pre-release checklist

### 2.1 Release notes

One notes file per release, `docs/releases/vX.Y.Z.md`; PRs carry their release-note text in the PR body and the maintainer folds it into the draft (`docs/releases/README.md`). Never edit an older notes file in place. Structure:

1. `# ggcode vX.Y.Z`
2. `## Highlights`
3. `## Fixes and improvements`
4. `## Upgrade notes`
5. `## Compare` — `https://github.com/topcheer/ggcode/compare/vPREV...vNEXT`

The binary version comes from the Git tag through GoReleaser ldflags, not from a source file.

### 2.2 Version pointers

Update together: the `| Current release | vX.Y.Z |` row in `AGENTS.md` (`GGCODE.md` carries no release pointer) and the current pointer in `docs/releases/README.md`.

### 2.3 Model capability table

```bash
make sync-model-caps
```

Regenerates `internal/config/context_window.go` and `internal/config/vendor_defaults.go` from the models.dev catalog (`https://models.dev/api.json`; needs network), formats them with the pinned gofmt and checks the package builds. Stage any diff in `internal/config/`; no diff means the table is current.

### 2.4 Validation

```bash
make verify-ci                                   # scripts/dev/verify-ci.sh
go test -tags "goolm,integration" ./cmd/... ./internal/...   # Tier 1 integration, manual
```

`verify-ci` runs, in order: `scripts/dev/gofmt-pinned.sh -l ./cmd ./internal` → `go mod download` → `go build -tags goolm -o /tmp/ggcode ./cmd/ggcode` → `go vet -tags goolm ./...` (native and `GOOS=windows`) → `go run ./scripts/dev/goroutine_check.go ./internal ./cmd ./desktop` → `go test -tags goolm` per `./cmd` and each `./internal/<pkg>` chunk (unit tests only). `VERIFY_CI_FULL=1` adds cross-compile (linux/amd64, windows/amd64), the desktop module (gofmt/vet/test), desktop frontend Vitest and `python3 scripts/eval/validate_tasks.py`. The script unsets `ZAI_API_KEY`, `GGCODE_ZAI_API_KEY`, `ZAI_MODEL` and inherited `GIT_*` variables.

Integration tiers (no CI job passes these tags; `make test` and `make verify-ci` pass `-tags goolm` only):

| Tier | Build tag | Needs | Command |
|------|-----------|-------|---------|
| 1 | `integration` | nothing (mock/local) | `go test -tags "goolm,integration" ./cmd/... ./internal/...` |
| 2 | `integration_local` | LLM API key (`ZAI_API_KEY` or `GGCODE_ZAI_API_KEY`) | `go test -tags 'goolm,integration,integration_local' ./cmd/... ./internal/...` |
| 3 | `integration_service` | external services (IM/QQ/TG adapters) | `go test -tags 'goolm,integration,integration_local,integration_service' ./cmd/... ./internal/...` |

Find the tagged files with `grep -rlE '^//go:build .*integration' --include=*_test.go cmd internal tests`. `scripts/acp_e2e/run.sh` checks the real `ggcode acp` binary against a fake model ([ACP](guide/acp.md)); it is not a `go test` tier. Run Tier 1 before every release.

### 2.5 Mobile build number (every release)

Every `v*` tag builds and ships Android and iOS (`.github/workflows/mobile-release.yml`, regardless of whether `mobile/flutter/` changed), so bump the build number before the release commit. Format `YYYYMMDDNN`:

```bash
cd mobile/flutter && bash scripts/version_sync.sh X.Y.Z   # same day → +1, new day → 01
```

The script updates `.build-number`, `pubspec.yaml` (`version: X.Y.Z+YYYYMMDDNN`), `android/app/build.gradle.kts` (`versionCode` + `versionName`) and `ios/Runner/Info.plist` (`CFBundleVersion` + `CFBundleShortVersionString`); stage all four. TestFlight and Google Play reject duplicate build numbers. Do not automate the bump in git hooks (a pre-push auto-bump loops).

TestFlight-only iOS builds:

- **No version bump**: keep `X.Y.Z`, bump only the build number (`version_sync.sh X.Y.Z`, commit it), push `main`, dispatch `Mobile Release` with `platform=ios` and `testflight_only=true` (leave `version` / `build_number_override` empty). `testflight_only` runs only `fastlane upload_testflight`: no expiry of other builds, no Beta App Review, no App Store Review; `expire_and_promote` moves a build to External Testing later.
- **From any branch, no repo bump**: dispatch with `--ref <branch>`, `platform=ios`, `testflight_only=true`, `version=X.Y.Z` (`v` prefix and `-rc` suffix are stripped) and `build_number_override=YYYYMMDDNN` (mandatory: Apple rejects a `CFBundleVersion` not above the last upload). Both values are written into `ios/Runner/Info.plist` and the `pubspec.yaml` guard is skipped; nothing is committed.

```bash
gh workflow run mobile-release.yml --ref main \
  -f platform=ios -f testflight_only=true -f version=1.3.302 -f build_number_override=2026120202
```

### 2.6 Pre-commit hook

With `.githooks/pre-commit` installed (`make install-git-hooks`), `git commit` runs `scripts/dev/gofmt-pinned.sh -w` on staged `.go` files, re-stages them, runs `go vet -tags goolm ./...` and `CGO_ENABLED=0 go build -tags goolm -o /dev/null ./cmd/ggcode`. `GGCODE_SKIP_CI_HOOK=1` bypasses the hook; don't ship that.

## 3. Tag flow

```bash
git add <release files>
git commit -m "release: vX.Y.Z"
git push origin main
git tag vX.Y.Z
git push origin vX.Y.Z
```

The release commit must be on `main` before the tag is pushed. `main` is protected: a direct push is accepted only from the repository admin (others get `GH006: Protected branch update failed`), while the tag push succeeds from any identity — so push `main` with the admin identity or merge the release commit through a PR first, then confirm:

```bash
git ls-remote origin refs/heads/main   # must print the release commit
```

### 3.1 Mac App Store review slot

A `v*` tag also runs `deploy-mas.yml`, which uploads GGCode Desktop to App Store Connect and submits it through `scripts/release/mas-submit-review.sh`. One version of an app can sit in the review slot at a time:

- A `WAITING_FOR_REVIEW` version is developer-rejected and replaced by the new build, so a version waiting for review does not block a tag.
- An `IN_REVIEW` version cannot be rejected: the script fails fast (`version X is IN_REVIEW ... wait for the review to complete, then re-run`). Do not tag while GGCode Desktop is under review.
- The build lookup pages through `/v1/apps/{id}/builds` (unsorted, 50 per page). `bash scripts/release/mas-submit-review.sh --self-test` checks that logic locally.
- `whatsNew` is read-only on the long-lived review slot (ASC returns 409 `STATE_ERROR`); the script only warns. Add release notes in App Store Connect.
- If the workflow fails after the upload, do not re-tag: run `scripts/release/mas-submit-review.sh --app-id 6771007556 --version X.Y.Z --build <build number from the run log>` with the team API key to submit the uploaded build.

Do not build "wait for approval, then release" automation around the desktop review state.

Desktop TestFlight-only build: dispatch `Deploy Mac App Store` with `--ref <branch>`, `package_version=vX.Y.Z` (mandatory; the `v0.0.0` default is rejected; `-rc` is stripped for `CFBundleShortVersionString`, the build number is a UTC timestamp) and `testflight_only=true`. The run builds, signs, uploads and polls until the build is `VALID`, then stops (`--no-submit`); tag pushes always submit.

```bash
gh workflow run deploy-mas.yml --ref main -f package_version=v1.3.302 -f testflight_only=true
```

## 4. What `Release MAS` does

Jobs in dependency order:

1. `dedup` — skips a re-pushed tag that already has a successful run; manual dispatch never skips.
2. `changes` — diffs the tagged commit against the previous tag and flags `cli`, `desktop_darwin`, `desktop_windows`, `desktop_linux`, `site` (first tag: everything).
3. `verify` — `go mod download`, `go build -tags goolm -o /tmp/ggcode-release ./cmd/ggcode`, `go test -tags goolm -timeout 300s` and `go vet -tags goolm` over `go list -tags goolm ./...` minus `/desktop` and `ggcode-desktop`.
4. `release` — Syft, GoReleaser (`goreleaser check` is non-fatal; `goreleaser release --clean` on tags, `--snapshot --clean --skip=publish` on dispatch), release notes via `scripts/release/render-notes.sh` applied with `gh release edit`, the full `docs/releases/vX.Y.Z.md` attached as `release-notes-vX.Y.Z.md` when it exists, `dist/` uploaded as the `goreleaser-dist` artifact. Runs when `verify` passes and `cli` changed (always on dispatch).
5. Installer and desktop jobs in parallel (tag runs, gated on the matching `changes` flag):

| Job | Builds |
|-----|--------|
| `release-macos-pkg` | `.pkg` via `scripts/release/build-macos-pkg.sh` |
| `release-windows-msi` | `.msi` via `scripts/release/build-windows-msi.ps1` (WiX 4) |
| `build-desktop-darwin` | `.dmg` via `scripts/release/build-desktop-darwin.sh` (Wails) |
| `build-desktop-windows` | `ggcode-desktop.exe` via `scripts/release/build-desktop-windows.ps1` (Wails) |
| `build-desktop-linux-amd64`, `build-desktop-linux-arm64` | Linux packages via `scripts/release/build-desktop-linux.sh` |

   The desktop app is the separate module `desktop/ggcode-desktop-wails/go.mod`, built with Wails, `CGO_ENABLED=1` and the `goolm` tag (`make build-desktop-wails` locally).
6. `upload-release-assets` — puts those artifacts (and the CLI archives when `cli` changed) on the GitHub Release; dispatch runs stop here.
7. `publish-winget` (desktop), `publish-winget-cli` (CLI) via `scripts/release/publish-winget.ps1`; `publish-homebrew-desktop` updates the Homebrew Cask.
8. `publish-site-release-branch` — only when the `site` flag is set (`docs/site/`, `scripts/release/publish-site-branch.sh`, `scripts/install/` or one of the two workflows changed): pushes the site to the deployment branch `copilot/site-release-update` through `scripts/release/publish-site-branch.sh --target-branch "copilot/site-release-update" --source-label "${GITHUB_REF_NAME}"`.

The smoke scripts `scripts/release/smoke-binary.sh` / `.ps1` and `smoke-installer.sh` are not wired into any workflow; run them by hand against a built artifact.

Release assets are mirrored at https://download.ggcode.dev by the Cloudflare Worker in `workers/download-mirror/` (no per-release step): `/latest/manifest.json` (from the tag's `checksums.txt`), `/latest/checksums.txt`, `/vX.Y.Z/<asset>`. The installers use the mirror and fall back to GitHub.

## 5. What GoReleaser publishes

`.goreleaser.yaml`: binary `ggcode` from `./cmd/ggcode` for linux/darwin/windows × amd64/arm64 (`CGO_ENABLED=0`, tag `goolm`), with `-X github.com/topcheer/ggcode/internal/version.{Version,Commit,Date}` ldflags. Archives `ggcode_<os>_<arch>.tar.gz` (`x86_64` for amd64; `.zip` on Windows), `checksums.txt`, SBOMs for archives, and NFPM packages `.deb`, `.rpm`, `.apk`, `.ipk`, Arch Linux `.pkg.tar.zst`.

## 6. Site publishing outside a release

`.github/workflows/site-release.yml` ("Publish Site") runs when `docs/site/**`, the workflow or `scripts/release/publish-site-branch.sh` changes on `main`, or on manual dispatch (optional `target_branch`, default `copilot/site-release-update`). It pushes the built site to that branch with `scripts/release/publish-site-branch.sh`, then purges the Cloudflare cache after the Railway deployment picks it up. Site SEO and Cloudflare settings: [`docs/site/SEO.md`](site/SEO.md).

## 7. Release notes resolution

`scripts/release/render-notes.sh`: if `docs/releases/<tag>.md` exists it is used as-is; otherwise a generated body from commit subjects since the previous tag, excluding subjects starting with `docs:`, `ci:`, `chore:`, `style:`, plus a compare link. GitHub caps a release body at 125,000 characters: the body is cut to 120,000 at whole lines with a pointer to the full notes, which the workflow attaches as `release-notes-<tag>.md`.

## 8. Operator checklist and monitoring

1. Finish code changes; create `docs/releases/vX.Y.Z.md`; update the `AGENTS.md` and `docs/releases/README.md` pointers.
2. `cd mobile/flutter && bash scripts/version_sync.sh X.Y.Z` and stage the four files.
3. `make sync-model-caps`; stage any diff in `internal/config/`.
4. `make verify-ci`; Tier 1 integration tests.
5. Review `git status`, commit `release: vX.Y.Z`, push `main`, tag and push `vX.Y.Z` (section 3).
6. Monitor — all workflows must reach `completed` / `success` (`gh run list --branch vX.Y.Z`):
   - `Release MAS` (section 4)
   - `Mobile Release` (Android / iOS, every `v*` tag)
   - `Deploy Mac App Store` (section 3.1)
   - `docker-release` (container images)
   - `store-submission` (Microsoft Store; see `STORE_SUBMISSION.md`). It defers with `Windows publish for <version> deferred - re-dispatch store-submission after it publishes` while the previous submission is in certification; re-dispatch from `main` once it publishes.
   - on `main`: `CI`
7. Confirm `gh release view vX.Y.Z`, `https://download.ggcode.dev/latest/manifest.json` reports the new tag and `/latest/checksums.txt` matches the release's `checksums.txt` (if not, check the Worker's `/healthz` and deploy).
8. ACP registry (`acp-registry/agent.json`): no per-release step; the registry follows GitHub Releases hourly. If stale, run `scripts/release/acp-registry-entry.py vX.Y.Z --verify-urls` and commit (`--check` is read-only).

```bash
gh run list --limit 10
gh run list --workflow "Release MAS" --limit 5
gh run watch <run-id>
gh run view <run-id> --log-failed
gh release view vX.Y.Z
```

`gh run watch --exit-status` can return 0 on a transient poll failure; after every watch, confirm the final state once:

```bash
gh api repos/topcheer/ggcode/actions/runs/<run-id> --jq '{status, conclusion}'
```

## 9. Recovery

| Situation | Fix |
|-----------|-----|
| A workflow fails | `gh run view <run-id> --log-failed`; fix on `main`; delete the tag (`git push origin :refs/tags/vX.Y.Z && git tag -d vX.Y.Z`) and re-tag the fix commit; re-monitor. |
| `verify` fails on a pre-existing `go vet` warning | fix the root cause (for example `sync.Mutex` value fields → `*sync.Mutex`), push, re-tag as above. |
| Tag moved while older tag workflows were still running (`tag 'vX.Y.Z' does not point to the expected commit`) | do not force-push `main`; commit the content fix on `main`, then `git fetch origin main --prune && git reset --hard origin/main`, `git push origin main`, `git tag -f vX.Y.Z HEAD`, `git push origin vX.Y.Z`; monitor only the newest run. |
| Release body is wrong | usually a follow-up patch release with a new tag. |
| `git commit` fails in the hook | re-stage gofmt changes; fix the vet / build error; rerun `make verify-ci`. |

## 10. Manual runs and the VS Code extension

`Release MAS` dispatch takes `package_version`: GoReleaser runs in snapshot mode, nothing is published, no release-note editing — a packaging / validation path. The store pipelines also accept dispatch from any branch (`--ref <branch>`):

| Workflow | Inputs | Effect |
|---|---|---|
| `Deploy Mac App Store` (`deploy-mas.yml`) | `package_version`, `testflight_only` | full MAS build + upload; `testflight_only=true` stops after the build is `VALID` |
| `Mobile Release` (`mobile-release.yml`) | `platform`, `testflight_only`, `version`, `build_number_override` | `platform=ios` + `testflight_only=true` uploads to TestFlight only; `version` + `build_number_override` are written into `ios/Runner/Info.plist` without a repo bump (section 2.5) |

The VS Code extension (`vscode/`) ships through `.github/workflows/vscode-extension.yml`, independent of the core release:

| Trigger | Effect |
|---|---|
| `pull_request` touching `vscode/**`, the workflow or `internal/webui/dist/**` | unit tests, then one `.vsix` per target (`darwin-arm64`, `darwin-x64`, `linux-x64`, `linux-arm64`, `win32-x64`, `win32-arm64`) with the runtime cross-compiled for it; nothing published |
| `push.tags: ["vscode-v*"]` | the same build, a GitHub release `vscode-v<version>` with the six packages, then a publish of all six to [Open VSX](https://open-vsx.org/extension/topcheer/ggcode) (`topcheer.ggcode`) |
| `workflow_dispatch` | build only, unless the `publish` input is set |

- To cut a release: set `version` in `vscode/package.json`, get the commit onto `main`, push `vscode-v<version>`. Tags are never moved; fixes ship as the next version. The build fails when the tag and `package.json` versions differ.
- Each package carries the `ggcode` runtime built from the tagged commit; the runtime reports the nearest core tag (`git describe`, e.g. `1.3.307-6-g1a2b3c4`), not the extension version. `vscode-v*` never matches `Release MAS`, and an extension release is never the repository's latest release.
- A version already on the registry is skipped on a re-run; a published version cannot be replaced.
- Publishing needs the `OVSX_PAT` repository secret ([Open VSX access token](https://open-vsx.org/user-settings/tokens)) or a [trusted publisher](https://open-vsx.org/user-settings/trusted-publishers) for this repository and workflow (OIDC, `id-token: write`); the secret takes precedence. The `topcheer` namespace must exist first (`npx ovsx create-namespace topcheer`); a trusted publisher can only be registered once the extension has an active version (first publish with `npx ovsx publish <file>.vsix -p <token>`).

## 11. Source of truth

If this document and the automation disagree, trust: `.github/workflows/release-mas.yml`, `site-release.yml`, `deploy-mas.yml` + `scripts/release/mas-submit-review.sh`, `mobile-release.yml`, `vscode-extension.yml`, `.goreleaser.yaml`, `scripts/dev/verify-ci.sh`, `scripts/release/render-notes.sh`, `scripts/release/publish-site-branch.sh`.
