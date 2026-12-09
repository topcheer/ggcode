#!/usr/bin/env python3
"""Pin ``acp-registry/agent.json`` to a published ggcode release.

The file is the ggcode entry for the ACP Registry
(https://github.com/agentclientprotocol/registry). The registry pins the
stable channel to one release: a semantic ``version`` plus, per platform, the
archive URL and its SHA-256. Its CI rejects ``/latest/`` URLs, archives without
the version in their path, and checksums that do not match the upload.

Once an agent is listed, the registry follows GitHub Releases on its own: its
hourly job rewrites ``/vX.Y.Z/`` in the archive URLs and takes SHA-256 from
the GitHub asset digest. This script is therefore only needed for the initial
submission and for manual changes (description, platforms, asset naming).

Stdlib only, so it runs on the macOS system python.

Usage::

    scripts/release/acp-registry-entry.py v1.3.304                # rewrite the entry
    scripts/release/acp-registry-entry.py v1.3.304 --check        # exit 1 when stale
    scripts/release/acp-registry-entry.py v1.3.304 --verify-urls  # HEAD every archive

SHA-256 values come from the release's ``checksums.txt`` asset, which
GoReleaser writes and which equals the GitHub asset digests. Use
``--checksums-file`` to read a local copy instead of downloading.
"""

import argparse
import json
import re
import sys
import time
import urllib.request
from collections import OrderedDict
from pathlib import Path

REPO = "topcheer/ggcode"
REPO_ROOT = Path(__file__).resolve().parents[2]
ENTRY = REPO_ROOT / "acp-registry" / "agent.json"

# Registry platform key -> (release asset, command inside the archive).
# The asset names follow the ``archives.name_template`` in .goreleaser.yaml
# (``ggcode_<os>_<arch>``, with amd64 spelled ``x86_64``). They must stay
# stable across releases: the registry's hourly updater keeps them and only
# rewrites the ``/vX.Y.Z/`` path segment.
PLATFORMS = OrderedDict(
    [
        ("darwin-aarch64", ("ggcode_darwin_arm64.tar.gz", "./ggcode")),
        ("darwin-x86_64", ("ggcode_darwin_x86_64.tar.gz", "./ggcode")),
        ("linux-aarch64", ("ggcode_linux_arm64.tar.gz", "./ggcode")),
        ("linux-x86_64", ("ggcode_linux_x86_64.tar.gz", "./ggcode")),
        ("windows-aarch64", ("ggcode_windows_arm64.zip", "ggcode.exe")),
        ("windows-x86_64", ("ggcode_windows_x86_64.zip", "ggcode.exe")),
    ]
)
ARGS = ["acp"]
# Copied from the existing entry; only ``version`` and ``distribution`` are generated.
METADATA_KEYS = (
    "id",
    "name",
    "description",
    "repository",
    "website",
    "authors",
    "license",
    "license_url",
    "icon",
)
REQUIRED_METADATA = ("id", "name", "description", "license_url")
SEMVER = re.compile(r"^\d+\.\d+\.\d+$")
SHA256 = re.compile(r"^[a-f0-9]{64}$")


def fail(msg):
    sys.exit("error: " + msg)


def release_url(repo, tag, asset):
    return "https://github.com/{0}/releases/download/{1}/{2}".format(repo, tag, asset)


def parse_checksums(text):
    """Parse a GoReleaser ``checksums.txt`` (``<sha256>  <name>`` per line)."""
    sums = {}
    for line in text.splitlines():
        parts = line.split()
        if len(parts) == 2 and SHA256.match(parts[0]):
            sums[parts[1].lstrip("*")] = parts[0]
    return sums


def load_checksums(tag, path, repo):
    if path:
        return parse_checksums(Path(path).read_text(encoding="utf-8"))
    url = release_url(repo, tag, "checksums.txt")
    with urllib.request.urlopen(url, timeout=60) as resp:
        return parse_checksums(resp.read().decode("utf-8"))


def build_entry(current, tag, sums, repo):
    version = tag[1:] if tag.startswith("v") else tag
    if not SEMVER.match(version):
        fail("tag {0!r} is not a semantic version (vX.Y.Z)".format(tag))
    missing_meta = [key for key in REQUIRED_METADATA if not current.get(key)]
    if missing_meta:
        fail("{0} is missing required metadata: {1}".format(ENTRY, ", ".join(missing_meta)))

    entry = OrderedDict()
    for key in METADATA_KEYS:
        if key in current:
            entry[key] = current[key]
        if key == "name":
            entry["version"] = version

    missing = []
    binary = OrderedDict()
    for platform, (asset, cmd) in PLATFORMS.items():
        digest = sums.get(asset)
        if not digest:
            missing.append(asset)
            continue
        binary[platform] = OrderedDict(
            [
                ("archive", release_url(repo, tag, asset)),
                ("sha256", digest),
                ("cmd", cmd),
                ("args", list(ARGS)),
            ]
        )
    if missing:
        fail("checksums.txt has no entry for: " + ", ".join(missing))
    entry["distribution"] = OrderedDict([("binary", binary)])
    return entry


def render(entry):
    return json.dumps(entry, indent=2, ensure_ascii=False) + "\n"


def head_status(url, attempts=3):
    """HEAD a URL, retrying transient failures (GitHub's asset redirect is slow at times).

    An HTTP error status is final; only timeouts and connection errors are retried.
    """
    for attempt in range(1, attempts + 1):
        request = urllib.request.Request(
            url, method="HEAD", headers={"User-Agent": "ggcode-acp-registry-entry"}
        )
        try:
            with urllib.request.urlopen(request, timeout=45) as resp:
                return resp.status
        except OSError as exc:
            code = getattr(exc, "code", None)
            if code or attempt == attempts:
                return code or str(exc)
            time.sleep(2 * attempt)


def verify_urls(entry):
    """HEAD every archive; GitHub answers 302 -> 200 for a published asset."""
    bad = []
    for platform, target in entry["distribution"]["binary"].items():
        status = head_status(target["archive"])
        print("  {0:<16} {1}  {2}".format(platform, status, target["archive"].rsplit("/", 1)[-1]))
        if status != 200:
            bad.append(platform)
    return bad


def main():
    parser = argparse.ArgumentParser(description="Pin acp-registry/agent.json to a release tag.")
    parser.add_argument("tag", help="published release tag, e.g. v1.3.304")
    parser.add_argument("--repo", default=REPO, help="GitHub repository (default: %(default)s)")
    parser.add_argument(
        "--checksums-file", help="read SHA-256 values from this file instead of downloading"
    )
    parser.add_argument(
        "--check", action="store_true", help="do not write; exit 1 if the entry is not up to date"
    )
    parser.add_argument("--verify-urls", action="store_true", help="HEAD every archive URL first")
    args = parser.parse_args()

    if not ENTRY.is_file():
        fail("{0} not found (run from a checkout of {1})".format(ENTRY, REPO))
    existing = ENTRY.read_text(encoding="utf-8")
    current = json.loads(existing)
    sums = load_checksums(args.tag, args.checksums_file, args.repo)
    entry = build_entry(current, args.tag, sums, args.repo)
    rendered = render(entry)

    if args.verify_urls:
        print("Checking archive URLs for {0}:".format(args.tag))
        bad = verify_urls(entry)
        if bad:
            fail("unreachable archives for: " + ", ".join(bad))

    rel = ENTRY.relative_to(REPO_ROOT)
    if existing == rendered:
        print("{0} already up to date ({1})".format(rel, args.tag))
        return

    if args.check:
        print("{0} is stale: version {1} -> {2}".format(rel, current.get("version"), entry["version"]))
        old_binary = current.get("distribution", {}).get("binary", {})
        for platform, new_target in entry["distribution"]["binary"].items():
            old_target = old_binary.get(platform)
            if old_target == new_target:
                continue
            print("  {0}:".format(platform))
            if not old_target:
                print("    (new platform)")
                continue
            if old_target.get("archive") != new_target["archive"]:
                print("    archive {0} -> {1}".format(old_target.get("archive"), new_target["archive"]))
            if old_target.get("sha256") != new_target["sha256"]:
                print(
                    "    sha256  {0} -> {1}".format(
                        str(old_target.get("sha256"))[:16], new_target["sha256"][:16]
                    )
                )
        sys.exit(1)

    ENTRY.write_text(rendered, encoding="utf-8")
    print("wrote {0} for {1} ({2} platforms)".format(rel, args.tag, len(PLATFORMS)))


if __name__ == "__main__":
    main()
