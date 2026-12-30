#!/usr/bin/env python3
"""Audit UX journey screens (tmux captures) for what a human cannot read.

Usage: ux_screen_audit.py <run-dir> [--width N]

Every screen is a capture of the pane at a fixed width (200 cols by
default), trailing blanks kept. The audit separates the PRIMARY areas
(the Room stream, the header line, the composer, dialog titles and text,
the agents list's status/name line - a cut here loses information the
human has no other way to see) from the AUXILIARY ones (the agents list's
workspace . model line and tool line, the sidebar's session meta, picker
titles, tool previews - a cut is fine as long as the layout stays whole).

Checks:
  1. every "..." (U+2026) with the text before it, grouped by area;
  2. raw tokens a human should never see ([reply_to=, ESC, "peers:",
     "<nil>", "panic", "goroutine");
  3. layout integrity: a "|" line whose right border sits at a different
     column than its neighbours' (text pushed the border), lines wider
     than the pane (clipped) - these must be zero for every screen.
"""
import glob
import os
import re
import sys
import unicodedata

run = sys.argv[1]
width = 200
if "--width" in sys.argv:
    width = int(sys.argv[sys.argv.index("--width") + 1])
ELL = "\u2026"


def cols(s):
    return sum(2 if unicodedata.east_asian_width(c) in "WF" else 1 for c in s)


def area(line, in_dialog):
    stripped = line.strip()
    if in_dialog or stripped.startswith("\u2577") or stripped.startswith("\u2575"):
        return "dialog"
    if stripped.startswith("Room \u00b7") or stripped.startswith("Board \u00b7") or stripped.startswith("Clarification") or stripped.startswith("Permission"):
        return "header"
    if "\u276f" in line and ("Message or" in line or "\u53d1\u5230 Room" in line):
        return "composer"
    # The agents column: text right of the sidebar border.
    right = line[line.rfind("\u2502") + 1:] if "\u2502" in line else ""
    if right.startswith("\u258c") or right.startswith("AGENTS") or right.startswith(" "):
        if "\u2502\u258c" in line or re.search(r"\u2502\s*(\u25cb|\u25cf|AGENTS|\u2460|\u26a0)", line):
            return "agents"
    return "stream"


trunc = {}
raw = []
borders = []
clipped = []
for path in sorted(glob.glob(os.path.join(run, "*.txt"))):
    name = os.path.basename(path)
    lines = open(path, encoding="utf-8", errors="replace").read().split("\n")
    prev_border = None
    in_dialog = False
    for i, raw_line in enumerate(lines):
        line = raw_line.rstrip("\r")
        if line.lstrip().startswith("\u256d"):
            in_dialog = True
        if line.lstrip().startswith("\u2570"):
            in_dialog = False
        a = area(line, in_dialog)
        for m in re.finditer(ELL, line):
            before = line[: m.start()].rstrip()
            tail = before[-24:]
            trunc.setdefault((a, tail), []).append(f"{name}:{i+1}")
        for tok in ["[reply_to=", "\x1b", "peers:", "<nil>", "panic", "goroutine"]:
            if tok in line:
                raw.append((name, i + 1, tok, line.strip()[:120]))
        # A toast or dialog frame overlays the corner for a moment; its own
        # "│" is not the sidebar border.
        if "\u2502" in line and not re.search("[\u256d\u256e\u2570\u256f\u2500]", line):
            idx = line.rfind("\u2502")
            col = cols(line[:idx])
            if prev_border is not None and abs(col - prev_border) > 1:
                borders.append((name, i + 1, prev_border, col, line.strip()[:100]))
            prev_border = col
        else:
            prev_border = None
        if len(line) > width and cols(line) > width:
            clipped.append((name, i + 1, line[:60]))

print("## truncation sites (area, tail before ...): count, screens")
for (a, k), v in sorted(trunc.items(), key=lambda kv: (kv[0][0], -len(kv[1]))):
    screens = sorted(set(x.split(":")[0] for x in v))
    print(f"{a:9s} {len(v):3d}  {k!r}  in {len(screens)} screens e.g. {v[0]}")
print(f"\n## raw tokens: {len(raw)}")
for r in raw[:20]:
    print("  ", r)
print(f"\n## LAYOUT: border column jumps: {len(borders)}  (must be 0)")
for b in borders[:20]:
    print("  ", b)
print(f"## LAYOUT: lines wider than {width}: {len(clipped)}  (must be 0)")
for c in clipped[:10]:
    print("  ", c)
