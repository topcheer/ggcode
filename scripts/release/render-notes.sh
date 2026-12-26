#!/usr/bin/env bash
set -euo pipefail

tag="${1:?release tag is required}"
repo="${2:-${GITHUB_REPOSITORY:-topcheer/ggcode}}"
notes_file="docs/releases/${tag}.md"

if [[ -f "${notes_file}" ]]; then
  # GitHub rejects a release body over 125,000 characters (HTTP 422 "body is
  # too long"); v1.3.311's consolidated notes are ~152k, so its body stayed
  # GoReleaser's auto changelog. Keep the heading and as many whole lines
  # (bullets stay intact) as fit under the cap, then point at the full notes,
  # which the workflow attaches as an asset.
  max_body=120000
  body="$(cat "${notes_file}")"
  if (( ${#body} <= max_body )); then
    printf '%s\n' "${body}"
    exit 0
  fi
  # awk reads the file itself: `printf ... | awk` under pipefail dies with
  # SIGPIPE (exit 141) once the overflow exceeds the pipe buffer.
  keep="$(awk -v cap="${max_body}" '
    { n = length($0) + 1; if (kept + n > cap) { exit } print; kept += n }' "${notes_file}")"
  # Drop a dangling section heading / blank tail so the pointer follows a bullet.
  keep="$(printf '%s\n' "${keep}" | sed -e :a -e '/^\(#.*\)\?$/{$d;N;ba' -e '}')"
  total="$(grep -c '^- ' "${notes_file}" || true)"
  kept="$(printf '%s\n' "${keep}" | grep -c '^- ' || true)"
  printf '%s\n' "${keep}"
  printf '\n… %d more items omitted: GitHub caps a release body at 125,000 characters. Full notes: https://github.com/%s/blob/%s/%s (also attached to this release as `release-notes-%s.md`).\n' \
    "$(( total - kept ))" "${repo}" "${tag}" "${notes_file}" "${tag}"
  exit 0
fi

prev_tag="$(git tag --sort=-v:refname | grep -Fxv "${tag}" | head -n 1 || true)"
range="${tag}"
if [[ -n "${prev_tag}" ]]; then
  range="${prev_tag}..${tag}"
fi

echo "# ggcode ${tag}"
echo
echo "## Highlights"
echo
echo "- See the changelog below for the user-facing updates included in this release."
echo

if [[ -n "${prev_tag}" ]]; then
  echo "## Compare"
  echo
  echo "- Full diff: https://github.com/${repo}/compare/${prev_tag}...${tag}"
  echo
fi

echo "## Changelog"
echo
changelog="$(git log --no-merges --pretty='- %s' "${range}" | grep -Ev '^- (docs|ci|chore|style):' || true)"
if [[ -z "${changelog}" ]]; then
  echo "- No user-facing changes were captured in commit subjects for this release."
else
  printf '%s\n' "${changelog}"
fi
