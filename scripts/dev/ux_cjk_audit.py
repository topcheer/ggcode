#!/usr/bin/env python3
"""ux_cjk_audit.py <run-dir> [--lang en]: Chinese on the UI's own lines.

Every screen dump of a UX journey run is scanned for Han characters on the
lines the TUI writes itself - the Room header, the "system" rows, the
composer and status lines, the agents column - and the agents' own words
(posts, task titles, the home panel's model output) are left alone. With
--lang en (or any non-zh language) every hit is a string that missed the
catalog; with zh the hit list should be the opposite: the UI lines that are
still English are reported by --expect-zh.

Exit status 1 when a hit is found, so the journey's log can carry the result.
"""
import argparse, glob, os, re, sys

HAN = re.compile(r"[\u4e00-\u9fff]")
ASCII_WORD = re.compile(r"[A-Za-z]{3,}")


def ui_lines(path):
    """Yield (line-no, text) for the lines the TUI writes itself."""
    lines = open(path, encoding="utf-8", errors="replace").read().split("\n")
    nonempty = [i for i, l in enumerate(lines) if l.strip()]
    if not nonempty:
        return
    yield nonempty[0], lines[nonempty[0]]  # the header / title row
    for i in nonempty[1:]:
        l = lines[i]
        s = l.strip()
        if s.startswith("system") or "❯" in l or s.startswith("guard ") or "│" in l:
            yield i, l
        elif s and i == nonempty[-1]:
            yield i, l  # the status line
    # the right-hand agents column of a split screen
    for i in nonempty:
        l = lines[i]
        if "│" in l:
            right = l.split("│", 1)[1]
            if HAN.search(right):
                yield i, right.strip()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("run_dir")
    ap.add_argument("--lang", default="en")
    ap.add_argument("--expect-zh", action="store_true",
                    help="zh run: report UI lines that carry an English word instead")
    args = ap.parse_args()
    hits = 0
    for path in sorted(glob.glob(os.path.join(args.run_dir, "*.txt"))):
        seen = set()
        for no, text in ui_lines(path):
            key = (no, text.strip())
            if key in seen or not text.strip():
                continue
            seen.add(key)
            han = HAN.findall(text)
            # A failure reason is the provider's own text ("模型不存在" from
            # the API), not a UI string: the translated "%s failed: " prefix
            # is checked by the journey itself.
            if " failed: " in text or "chat error:" in text:
                continue
            if args.expect_zh:
                # A zh screen still shows English keys: the status words are
                # data (agent states), the rest is a miss.
                if not han and ASCII_WORD.search(text) and "system" not in text and "│" not in text:
                    print(f"{os.path.basename(path)}:{no+1}: EN on a zh screen: {text.strip()[:140]}")
                    hits += 1
            elif han and args.lang != "zh":
                print(f"{os.path.basename(path)}:{no+1}: CJK on an {args.lang} screen: {text.strip()[:140]}")
                hits += 1
    print(f"{args.lang}: {hits} hit(s) over {len(glob.glob(os.path.join(args.run_dir, '*.txt')))} screens")
    sys.exit(1 if hits else 0)


if __name__ == "__main__":
    main()
