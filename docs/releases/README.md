# Release notes

GitHub releases are rendered from this directory.

For the full end-to-end publishing playbook, see [`docs/release-process.md`](../release-process.md).

## One note per release

This directory holds **one `vX.Y.Z.md` per published release** - the file the tag of the
same name renders (`scripts/release/render-notes.sh`). It is not a per-PR changelog: a PR
does not create a new `vX.Y.Z.md`. Instead, the PR body carries the release-note text
(one bullet per user-visible change under "Release note", plus an "Upgrade notes" bullet
for behaviour changes or removals), and the release maintainer folds those bullets into
the draft for the upcoming release when the PR merges. Commit subjects and the PR
discussion keep the per-change detail; the release note is the user-facing summary.

The per-PR notes that accumulated between v1.3.310 and the legacy TUI retirement were
folded into one file (`scripts/release/consolidate_notes.py` reproduces the merge):
`docs/releases/v1.3.311.md` is the single release that covers everything merged since
v1.3.310 (2026-12-15) - the legacy Bubble Tea TUI retirement, the Knight removal and the
tui2 work that replaced them.

## Current release and the next draft

`docs/releases/v1.3.311.md` is the current release note (tagged `v1.3.311` on 2026-12-26). The
next release starts a new draft `docs/releases/vX.Y.Z.md`; its tag number is fixed at release
time - if the release is numbered differently, rename the file to match the tag before tagging
and update the `# ggcode vX.Y.Z` heading and the Compare link inside it. The previous published
release is `v1.3.310`.
