#!/usr/bin/env python3
"""Fold the per-PR release notes (v1.3.311-v1.3.355) into one release note.

Usage: python3 scripts/release/consolidate_notes.py <from> <to> <out-version> [--write]
Reads docs/releases/v<from>..v<to>.md (inclusive; every input is read fully into memory
before anything is written, so <out-version> may be one of the inputs) and prints the
merged note on stdout; with --write it also writes docs/releases/v<out-version>.md.
Never redirect stdout onto one of the input files - that truncates it before the read.
Sections are merged by heading; "Fixes and improvements" bullets are grouped by area
(prefix first, then keyword overrides); "Compare" is regenerated.
"""
import collections
import os
import re
import sys

ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..")
REL = os.path.join(ROOT, "docs", " releases".strip())

PREFIX_GROUP = {
    "tui2": "tui2", "tui2/im": "tui2", "provider/tui": "tui2", "provider/tui2": "tui2",
    "desktop_control": "tui2", "macos": "tui2",
    "agent": "runtime", "sub-agent": "runtime", "sub-agents": "runtime", "swarm": "runtime",
    "tools": "runtime", "provider": "runtime", "safego": "runtime", "browser": "runtime",
    "tests": "runtime", "verify-ci": "runtime", "internal/notify": "runtime",
    "a2a": "im", "lanchat": "im",
    "docs": "docs",
}
# keyword (lowercased substring of the bullet) -> group, applied when the prefix is
# unknown or when the bullet carries no prefix.
KEYWORD_GROUP = [
    ("tui2 `/im`", "tui2"),
    ("tui2 share panel", "tui2"),
    ("knight", "retirement"),
    ("run-reflection pipeline", "retirement"),
    ("tui2-retirement phase 0", "retirement"),
    ("internal (tui2-retirement", "retirement"),
    ("bubble tea", "retirement"),
    ("plain mode", "retirement"),
    ("the wizard never prints", "retirement"),
    ("im slash commands", "im"),
    ("lanchat hub", "im"),
    ("tui2 `/im`", "tui2"),
    ("tui2 share panel", "tui2"),
    ("tui2 `/im` edit form", "tui2"),
    ("deliberate, unchanged", "tui2"),
    ("restored-session footprint", "tui2"),
    ("`/mem`", "tui2"),
    ("cascade escalation", "runtime"),
    ("decoders read the aliases", "runtime"),
    ("test hygiene", "runtime"),
    ("ggcode login", "runtime"),
    ("the tui2 composer", "tui2"),
    ("panel contracts", "tui2"),
    ("tui2 layout", "tui2"),
    ("`desktop_control`", "tui2"),
]
# tui2 `/im` and the share panel are tui2 features even when the bullet mentions the
# legacy Bubble Tea TUI it restores parity with - they are tested before "bubble tea".

# Upgrade-note bullets that are meaningless or false inside the merged release.
UPGRADE_DROP_IF = [
    "the legacy tui's behaviour is unchanged",
    "bubble tea fallback",
    "`#` unread-message prefill is deferred",
]
# Post-generation rewordings of folded sentences that read wrong in one release.
HAND_FIXES = [
    ("Since this release nothing reached it any more",
     "Since the D1 entry-point removal nothing reached it any more"),
    ("like the editor did before v1.3.311",
     "like the editor did before this release's /im work"),
]
FOLDED = re.compile(r"v1\.3\.3(?:1[1-9]|[2-4][0-9]|5[0-5])\b")
GROUPS = [
    ("retirement", "Legacy TUI retirement and Knight removal"),
    ("tui2", "Terminal UI (tui2)"),
    ("im", "IM, LAN chat and A2A"),
    ("runtime", "Agent, sub-agents, tools and runtime"),
    ("docs", "Docs, review records and release process"),
]


def bullets(lines):
    """Yield (bullet, [continuation lines]) for every top-level bullet."""
    cur, cont = None, []
    for line in lines:
        if line.startswith("- "):
            if cur is not None:
                yield cur, cont
            cur, cont = line, []
        elif cur is not None:
            cont.append(line)
    if cur is not None:
        yield cur, cont


def group_of(bullet):
    m = re.match(r"- \*{0,2}([A-Za-z0-9_/\-\.]+)\*{0,2}:\s", bullet)
    if m and m.group(1).lower() in PREFIX_GROUP:
        return PREFIX_GROUP[m.group(1).lower()]
    low = bullet.lower()
    for kw, g in KEYWORD_GROUP:
        if kw in low:
            return g
    return None


def fold_versions(text):
    before310 = text.count("v1.3.310")
    text = re.sub(r"\(v1\.3\.3(?:1[1-9]|[2-4][0-9]|5[0-5])\)", "(this release)", text)
    text = re.sub(r"\b(in|since|shipped in|from|until|landed in|of) v1\.3\.3(?:1[1-9]|[2-4][0-9]|5[0-5])\b", r"\1 this release", text, flags=re.IGNORECASE)
    text = re.sub(r"\(follow-up to v1\.3\.3(?:1[1-9]|[2-4][0-9]|5[0-5]),", "(follow-up to this release's earlier /im work,", text)
    text = re.sub(r"the v1\.3\.3(?:1[1-9]|[2-4][0-9]|5[0-5]) note", "this release's note", text)
    text = FOLDED.sub("v1.3.311", text)
    assert text.count("v1.3.310") == before310, "v1.3.310 (the published release) must never be rewritten"
    return text


def main():
    lo, hi, out = int(sys.argv[1]), int(sys.argv[2]), sys.argv[3]
    files = []
    for f in os.listdir(REL):
        m = re.match(r"v1\.3\.(\d+)\.md$", f)
        if m and lo <= int(m.group(1)) <= hi:
            files.append((int(m.group(1)), f))
    files.sort()
    fixes = collections.defaultdict(list)
    upgrades, extra = [], collections.OrderedDict()
    unmapped = []
    for ver, f in files:
        lines = open(os.path.join(REL, f), encoding="utf-8").read().splitlines()
        i = 0
        while i < len(lines) and (lines[i].startswith("# ") or not lines[i].strip()):
            i += 1
        head = None
        body = []
        sections = []
        for line in lines[i:]:
            if line.startswith("## "):
                sections.append((head, body))
                head, body = line[3:].strip(), []
            else:
                body.append(line)
        sections.append((head, body))
        for head, body in sections:
            if head is None:
                continue
            h = head.lower()
            if not (h.startswith("fixes") or h.startswith("highlights") or h.startswith("upgrade") or h.startswith("compare")):
                # non-standard sections (e.g. the audit's "deliberately not
                # carried over" list) are kept whole - prose paragraph included
                extra[(head, ver)] = ["\n".join(body).strip()]
                continue
            for b, cont in bullets(body):
                item = [b] + cont
                tail = []
                while item and not item[-1].strip():
                    tail.insert(0, item.pop())
                text = "\n".join(item)
                if h.startswith("compare"):
                    continue
                if h.startswith("upgrade"):
                    if b.strip() == "- None.":
                        continue
                    m = re.match(r"- None\b[;.]?(?:\s*for users \([^)]*\))?\.?\s*", b)
                    if m and m.end() < len(b):
                        b = "- " + b[m.end():]
                        text = "\n".join([b] + cont).rstrip()
                    if any(k in text.lower() for k in UPGRADE_DROP_IF):
                        continue
                    upgrades.append(text)
                elif h.startswith("fixes") or h.startswith("highlights"):
                    g = group_of(b)
                    if g is None:
                        unmapped.append((ver, b[:90]))
                        g = "runtime" if not b.startswith("- tui2") else "tui2"
                    fixes[g].append(text)

    if unmapped:
        print("UNMAPPED bullets (review the keyword table):", file=sys.stderr)
        for u in unmapped:
            print("  ", u, file=sys.stderr)
    o = []
    o.append(f"# ggcode {out}")
    o.append("")
    o.append("One release for everything merged since v1.3.310 (2026-12-15): the legacy Bubble Tea TUI is")
    o.append("retired and deleted, the Knight feature is removed, and tui2 (go-opentui) is the only terminal UI -")
    o.append("with the parity work that made the deletion safe (streaming tool rows, permissions, IM editing, LAN")
    o.append("chat, A2A introspection, notifications, session continuity) and the follow-on UX work (paused-row")
    o.append("follow, unified inbox, statusline / OSC 7501, `/connect`, the IM remote-surface wizards). Each bullet")
    o.append("names the PR or audit item it came from; the per-PR notes that used to live in this directory were")
    o.append("folded into this file.")
    o.append("")
    o.append("## Highlights")
    o.append("")
    for h in HIGHLIGHTS:
        o.append(h)
    o.append("")
    o.append("## Fixes and improvements")
    o.append("")
    for key, title in GROUPS:
        items = fixes.get(key, [])
        if not items:
            continue
        o.append(f"### {title}")
        o.append("")
        for it in items:
            o.append(fold_versions(it))
        o.append("")
    if upgrades:
        o.append("## Upgrade notes")
        o.append("")
        o.append("Most changes need no migration; only the items below do.")
        o.append("")
        for it in upgrades:
            o.append(fold_versions(it))
        o.append("")
    heads = []
    for (head, ver), items in extra.items():
        if head not in heads:
            heads.append(head)
            o.append(f"## {head}")
            o.append("")
        for it in items:
            if it:
                o.append(fold_versions(it))
                o.append("")
    o.append("## Compare")
    o.append("")
    o.append(f"- Full diff: https://github.com/topcheer/ggcode/compare/v1.3.310...{out}")
    o.append("")
    text = "\n".join(o)
    for a, b in HAND_FIXES:
        assert text.count(a) == 1, (a, text.count(a))
        text = text.replace(a, b)
    out_path = os.path.join(REL, f"{out}.md")
    if os.path.exists(out_path):
        first = open(out_path, encoding="utf-8").read(4096)
        if first.startswith(f"# ggcode {out}") and "One release for everything merged since" in first:
            sys.stderr.write(f"{out_path} is already the folded note; re-running would duplicate - rename it first\n")
            sys.exit(2)
    if "--write" in sys.argv[4:]:
        with open(out_path, "w", encoding="utf-8") as fh:
            fh.write(text)
    else:
        sys.stdout.write(text)


HIGHLIGHTS = [
    "- **The legacy Bubble Tea TUI is retired and deleted.** tui2 (opentui) is the only terminal UI; `--plain` /"
    " `TERM=dumb` keep a line-oriented first-run wizard and a numbered resume picker. The deletion (390 files, ~90k"
    " lines) followed a 198-item audit whose dispositions - including what was deliberately **not** carried over -"
    " are recorded in `docs/archive/reviews/tui2-retirement/TRIAGE.md` and listed below.",
    "- **Knight is removed.** The autonomous background agent and all of its wiring are gone (228 files); skill"
    " suggestions stay through the run-reflection pipeline that never depended on it.",
    "- **Running tools stream in tui2.** Each tool row shows its output while it runs, with follow / pause"
    " (`Alt+P`, a `+N lines` count of what the producer streamed), a full-output panel, inline abort, and"
    " verification progress lines with their evidence rows.",
    "- **Safety and data-loss parity landed before the deletion:** IM remote-command gating with receipts,"
    " `PermissionMode` restored per session, API-key redaction with friendly errors, persisted \"always allow\""
    " prefix rules, queued prompts / task board / cron bindings that survive session switches, SIGHUP graceful"
    " exit, project commands with hot reload, `/clear` and `/regen` semantics, and the notification bell / desktop"
    " / \"needs input\" path.",
    "- **Multi-seat work in one terminal:** LAN chat inbox with unread count and peer-DM approvals, delivery"
    " receipts and peer notices in the transcript, hub health broadcast, all eight A2A introspector faces, and a"
    " unified pending inbox (`/inbox`) with a status-bar badge.",
    "- **IM remote surface:** adapter editing with masked secrets, per-adapter output modes, mute-all /"
    " disable-all, WeChat QR login, WhatsApp and Nostr wizards, pairing-rejected receipts.",
    "- **Terminal integration and settings:** `statusline.command`, OSC 7501 state records and `watch:` triggers"
    " are honoured by the TUI; `/connect` edits vendors, endpoints, masked keys and model lists with model"
    " discovery.",
    "- **Smaller:** background window observation in `desktop_control`, `/mem` diagnostics, camelCase edit"
    " aliases, and the removal of several automatic \"clever\" mechanisms (adaptive effort, sentiment escalation,"
    " the tool-call dedup ledger, the auto-tuner, the proactive context probe) - reasoning effort is the user's"
    " only.",
]

if __name__ == "__main__":
    main()
