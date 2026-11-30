#!/usr/bin/env python3
"""Render a captured terminal session into docs/assets/demo.svg (CSS-animated, no scripts, GitHub-safe).

Usage: python3 docs/assets/make-demo-svg.py transcript.txt > docs/assets/demo.svg

The transcript is plain text: lines starting with "$ " are typed commands, every other line is output that was
printed by that command. Capture it from a real run so the demo never shows output EdgeFetch did not produce, e.g.
    { echo '$ edgefetch scrape https://crates.io/crates/serde'; edgefetch scrape https://crates.io/crates/serde; } > t.txt
"""
import html
import sys

MAX_COLS = 118
MAX_OUTPUT_LINES = 22
CHAR_W = 8.4
LINE_H = 19
PAD_X = 18
TOP = 44
TYPE_SPEED = 0.045  # seconds per typed character
LINE_STEP = 0.09  # seconds between revealed output lines
HOLD = 4.0  # seconds to hold the final frame before looping


def clip(line: str) -> str:
    line = line.rstrip("\n").replace("\t", "    ")
    return line if len(line) <= MAX_COLS else line[: MAX_COLS - 1] + "…"


def main() -> None:
    raw = open(sys.argv[1], encoding="utf-8").read().splitlines()
    rows = []  # (kind, text)
    shown_output = 0
    for line in raw:
        if line.startswith("$ "):
            rows.append(("cmd", clip(line[2:])))
            shown_output = 0
        elif shown_output < MAX_OUTPUT_LINES:
            rows.append(("out", clip(line)))
            shown_output += 1
        elif shown_output == MAX_OUTPUT_LINES:
            rows.append(("out", "…"))
            shown_output += 1

    t = 0.6
    timeline = []  # (kind, text, start, duration)
    for kind, text in rows:
        if kind == "cmd":
            dur = max(0.3, len(text) * TYPE_SPEED)
            timeline.append((kind, text, t, dur))
            t += dur + 0.5
        else:
            timeline.append((kind, text, t, 0.0))
            t += LINE_STEP
    total = t + HOLD

    width = int(PAD_X * 2 + MAX_COLS * CHAR_W)
    height = int(TOP + len(rows) * LINE_H + 18)

    def pct(sec: float) -> str:
        return f"{min(100.0, sec / total * 100):.3f}%"

    css = [
        "text{font:14px ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;white-space:pre}",
        ".p{fill:#7ee787}.c{fill:#e6edf3}.o{fill:#c9d1d9}.h{fill:#79c0ff;font-weight:600}",
    ]
    body = []
    for i, (kind, text, start, dur) in enumerate(timeline):
        y = TOP + i * LINE_H
        if kind == "cmd":
            cmd_w = len(text) * CHAR_W
            clip_id = f"t{i}"
            css.append(
                f"@keyframes k{i}{{0%,{pct(start)}{{width:0}}{pct(start + dur)},100%{{width:{cmd_w + 2:.1f}px}}}}"
                f"#{clip_id} rect{{animation:k{i} {total:.2f}s steps({max(1, len(text))},end) infinite}}"
            )
            css.append(f"@keyframes v{i}{{0%,{pct(start - 0.01)}{{opacity:0}}{pct(start)},100%{{opacity:1}}}}")
            body.append(f'<clipPath id="{clip_id}"><rect x="{PAD_X + 2 * CHAR_W:.1f}" y="{y - 15}" height="{LINE_H}" width="0"/></clipPath>')
            body.append(f'<text x="{PAD_X}" y="{y}" class="p" style="animation:v{i} {total:.2f}s step-end infinite">$</text>')
            body.append(f'<text x="{PAD_X + 2 * CHAR_W:.1f}" y="{y}" class="c" clip-path="url(#{clip_id})">{html.escape(text)}</text>')
        else:
            cls = "h" if text.startswith("#") else "o"
            css.append(f"@keyframes v{i}{{0%,{pct(start - 0.01)}{{opacity:0}}{pct(start)},100%{{opacity:1}}}}")
            body.append(
                f'<text x="{PAD_X}" y="{y}" class="{cls}" style="opacity:0;animation:v{i} {total:.2f}s step-end infinite">{html.escape(text)}</text>'
            )

    print(f'<svg xmlns="http://www.w3.org/2000/svg" width="{width}" height="{height}" viewBox="0 0 {width} {height}" role="img" aria-label="EdgeFetch terminal demo">')
    print("<title>EdgeFetch terminal demo</title>")
    print(f"<style>{''.join(css)}</style>")
    print(f'<rect width="{width}" height="{height}" rx="10" fill="#0d1117"/>')
    print('<circle cx="22" cy="18" r="6" fill="#ff5f56"/><circle cx="42" cy="18" r="6" fill="#ffbd2e"/><circle cx="62" cy="18" r="6" fill="#27c93f"/>')
    print("\n".join(body))
    print("</svg>")


if __name__ == "__main__":
    main()
