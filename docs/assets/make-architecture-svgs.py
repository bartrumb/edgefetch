#!/usr/bin/env python3
"""Generate 7 animated, GitHub-safe architectural SVGs in docs/assets/arch/.

Visual standard:
  - Deep blueprint slate canvas (#0B111A) with subtle dot grid and soft drop-shadow cards.
  - Color-coded zones (rx=20) with tinted fills, accent borders, and icon badge headers.
  - Every component box renders: vector icon badge + bold name + auto-sized description + monospace code chip
    (card height is automatically validated against text + chip height so content can never overlap).
  - Every single wire renders: halo + CSS-animated directional dashed line + filled arrowhead + SMIL traveling
    signal packet + collision-free documented pill label.
  - Respects prefers-reduced-motion; zero <script> tags (safe inside GitHub Markdown <img> embeds).

Usage:
    python3 docs/assets/make-architecture-svgs.py
"""
from __future__ import annotations

import html
import math
import re
from pathlib import Path
from typing import Sequence

OUT_DIR = Path(__file__).resolve().parent / "arch"

# Semantic zone & flow palette
AMBER = "#F5B041"    # Callers, Entrypoints, Triggers, CLI Modes
ORANGE = "#F6821F"   # Cloudflare Edge / Worker / Durable Object
CYAN = "#38BDF8"     # Control Plane, Core Engine, HTTP/2 & Data Pipeline
VIOLET = "#A78BFA"   # WASI WASM, Declarative DSL v2 / Adapters, AI/LLM
EMERALD = "#34D399"  # Worker Nodes, Verified Outputs, Public Web, Clean MD
ROSE = "#F472B6"     # Identity, OAuth 2.1, Tenant Isolation, Vault Crypto
CORAL = "#F87171"    # Fail-Closed Security Gates (SSRF, Seccomp, Priv Drop, Stop)
SLATE = "#94A3B8"    # Secondary text / neutral metadata

PALETTE = [AMBER, ORANGE, CYAN, VIOLET, EMERALD, ROSE, CORAL]

FONT_SANS = "'Segoe UI Variable Display','Segoe UI',system-ui,-apple-system,sans-serif"
FONT_MONO = "ui-monospace,SFMono-Regular,Menlo,Consolas,monospace"

# Crisp 24x24 Lucide-style vector icon paths
ICONS: dict[str, str] = {
    "terminal": '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M7 9l3 3-3 3M13 15h4"/>',
    "cpu": '<rect x="6" y="6" width="12" height="12" rx="2"/><rect x="9.5" y="9.5" width="5" height="5" rx=".8"/><path d="M9 2v4M15 2v4M9 18v4M15 18v4M2 9h4M2 15h4M18 9h4M18 15h4"/>',
    "wasm": '<path d="M12 2l8.5 5v10L12 22 3.5 17V7z"/><path d="M7.5 9.5l1.6 5.5 1.9-4 1.9 4 1.6-5.5"/>',
    "cloud": '<path d="M6.5 19h11a4.5 4.5 0 0 0 .8-8.9A6 6 0 0 0 6.5 8.5 4.5 4.5 0 0 0 6.5 19z"/>',
    "server": '<rect x="3" y="3" width="18" height="7" rx="2"/><rect x="3" y="14" width="18" height="7" rx="2"/><circle cx="7" cy="6.5" r=".8"/><circle cx="7" cy="17.5" r=".8"/><path d="M11 6.5h6M11 17.5h6"/>',
    "bot": '<rect x="4" y="8" width="16" height="12" rx="3"/><path d="M12 8V4M8.5 4h7M2 14h2M20 14h2M9.5 13.5v1.5M14.5 13.5v1.5"/>',
    "plug": '<path d="M9 3v5M15 3v5M7 8h10v3a5 5 0 0 1-10 0zM12 16v5"/>',
    "shield": '<path d="M12 2.5l8 3.5v6c0 5-3.4 8.2-8 9.5-4.6-1.3-8-4.5-8-9.5V6z"/><path d="M8.8 12l2.3 2.3 4.3-4.6"/>',
    "lock": '<rect x="4.5" y="11" width="15" height="10" rx="2"/><path d="M8 11V7.5a4 4 0 0 1 8 0V11M12 15.5v2"/>',
    "key": '<circle cx="8" cy="14" r="4"/><path d="M11 11l9-8M16.5 6.5L19 9"/>',
    "globe": '<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c3 3 3 15 0 18M12 3c-3 3-3 15 0 18"/>',
    "browser": '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 9h18"/><circle cx="6.5" cy="6.5" r=".7"/><circle cx="9.5" cy="6.5" r=".7"/><circle cx="12.5" cy="6.5" r=".7"/>',
    "layers": '<path d="M12 3l9 4.5-9 4.5-9-4.5z"/><path d="M3 12l9 4.5 9-4.5M3 16.5l9 4.5 9-4.5"/>',
    "filter": '<path d="M3 5h18l-7 8v6l-4-2v-4z"/>',
    "database": '<ellipse cx="12" cy="6" rx="8" ry="3"/><path d="M4 6v12c0 1.7 3.6 3 8 3s8-1.3 8-3V6M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3"/>',
    "archive": '<rect x="3" y="4" width="18" height="4" rx="1"/><path d="M5 8v11a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8M10 13h4"/>',
    "file-code": '<path d="M6 3h8l4 4v14H6z"/><path d="M14 3v4h4M10 13l-2 2 2 2M14 13l2 2-2 2"/>',
    "search": '<circle cx="10.5" cy="10.5" r="6.5"/><path d="M15.5 15.5L21 21"/>',
    "git-branch": '<circle cx="6" cy="6" r="2.2"/><circle cx="18" cy="6" r="2.2"/><circle cx="6" cy="18" r="2.2"/><path d="M6 8.2v7.6M18 8.2c0 5-6 4.8-12 7.6"/>',
    "zap": '<path d="M13 2L4 14h7l-1 8 10-12h-7z"/>',
    "radar": '<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="5"/><path d="M12 12l6.2-6.2"/>',
    "stop": '<path d="M8 3h8l5 5v8l-5 5H8l-5-5V8z"/><path d="M9.5 9.5l5 5M14.5 9.5l-5 5"/>',
    "check": '<circle cx="12" cy="12" r="9"/><path d="M8.5 12.2l2.4 2.4 4.8-5"/>',
    "eye-off": '<path d="M3 3l18 18M10.6 10.6a2 2 0 0 0 2.8 2.8M9.9 5.2A10 10 0 0 1 12 5c6 0 10 7 10 7a17 17 0 0 1-3.2 4.1M6.6 6.6A17 17 0 0 0 2 12s4 7 10 7a9.7 9.7 0 0 0 4.4-1"/>',
    "clock": '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/>',
    "network": '<rect x="9" y="3" width="6" height="5" rx="1"/><rect x="3" y="16" width="6" height="5" rx="1"/><rect x="15" y="16" width="6" height="5" rx="1"/><path d="M12 8v4M6 16v-4h12v4"/>',
    "users": '<circle cx="9" cy="8" r="3.2"/><path d="M3 19c.8-3.8 3.2-5.5 6-5.5s5.2 1.7 6 5.5"/><circle cx="17" cy="9" r="2.5"/><path d="M17.5 14c2 .3 3.4 1.8 4 5"/>',
    "code": '<path d="M8 7l-5 5 5 5M16 7l5 5-5 5M14 5l-4 14"/>',
}


def hex_to_rgb(h: str) -> tuple[int, int, int]:
    h = h.lstrip("#")
    return int(h[0:2], 16), int(h[2:4], 16), int(h[4:6], 16)


def esc(s: str) -> str:
    return html.escape(s, quote=True)


def est_width(text: str, font_size: float, bold: bool = False, mono: bool = False) -> float:
    k = 0.62 if mono else (0.58 if bold else 0.53)
    return len(text) * font_size * k


def icon_svg(name: str, cx: float, cy: float, size: float, color: str, stroke_w: float = 1.9) -> str:
    s = size / 24.0
    tx = cx - size / 2.0
    ty = cy - size / 2.0
    path = ICONS[name]
    return (
        f'<g transform="translate({tx:.1f} {ty:.1f}) scale({s:.3f})" '
        f'fill="none" stroke="{color}" stroke-width="{stroke_w:.2f}" '
        f'stroke-linecap="round" stroke-linejoin="round">{path}</g>'
    )


def approx_path_len(d: str) -> float:
    pts = [float(x) for x in re.findall(r"-?\d+(?:\.\d+)?", d)]
    if len(pts) < 4:
        return 200.0
    total = 0.0
    for i in range(0, len(pts) - 3, 2):
        total += math.hypot(pts[i + 2] - pts[i], pts[i + 3] - pts[i + 1])
    return max(80.0, total)


class Diagram:
    def __init__(self, width: int, height: int, title: str, subtitle: str, badge: str, desc: str, legend: Sequence[tuple[str, str]] = ()):
        self.w = width
        self.h = height
        self.title = title
        self.subtitle = subtitle
        self.badge = badge
        self.desc = desc
        self.legend = legend
        self._defs: list[str] = []
        self._zones: list[str] = []
        self._flows: list[str] = []
        self._packets: list[str] = []
        self._cards: list[str] = []
        self._labels: list[str] = []
        self._notes: list[str] = []
        self._pidx = 0

    def zone(self, x: float, y: float, w: float, h: float, title: str, color: str, icon: str = "layers", dashed: bool = False) -> None:
        r, g, b = hex_to_rgb(color)
        dash = ' stroke-dasharray="7 6"' if dashed else ""
        pill_w = est_width(title, 13.0, bold=True) + 52
        self._zones.append(
            f'<g class="zone">'
            f'<rect x="{x:.0f}" y="{y:.0f}" width="{w:.0f}" height="{h:.0f}" rx="20" '
            f'fill="rgba({r},{g},{b},0.055)" stroke="{color}" stroke-opacity="0.48" stroke-width="1.8"{dash}/>'
            f'<rect x="{x + 18:.0f}" y="{y - 16:.0f}" width="{pill_w:.0f}" height="32" rx="16" '
            f'fill="#0B111A" stroke="{color}" stroke-opacity="0.88" stroke-width="1.6"/>'
            f'{icon_svg(icon, x + 36, y, 16, color, 2.0)}'
            f'<text x="{x + 52:.0f}" y="{y + 5:.0f}" font-family="{FONT_SANS}" font-size="13" font-weight="700" '
            f'fill="{color}" letter-spacing="0.2">{esc(title)}</text>'
            f'</g>'
        )

    def card(
        self,
        x: float,
        y: float,
        w: float,
        h: float,
        title: str,
        lines: Sequence[str],
        color: str,
        icon: str,
        chip: str = "",
        title_size: float = 15.5,
        body_size: float = 12.2,
        emphasis: bool = False,
    ) -> None:
        r, g, b = hex_to_rgb(color)
        sw = 2.2 if emphasis else 1.5
        so = 0.85 if emphasis else 0.52
        bg = f"rgba({r},{g},{b},0.11)" if emphasis else "#111B2B"
        bar_w = max(24, w - 36)

        # Compute guaranteed vertical budget so text can never collide with chip or bottom border.
        chip_h = 22 if chip else 0
        chip_bottom_pad = 9 if chip else 0
        top_pad = 28 if h >= 100 else (24 if h >= 76 else 21)
        line_step = 15.8 if h >= 100 else 14.5
        last_baseline = top_pad + len(lines) * line_step
        max_allowed = h - (chip_h + chip_bottom_pad + 10 if chip else 8)
        if lines and last_baseline > max_allowed:
            # Slightly tighten spacing if needed; assert so build fails loudly instead of rendering overlaps.
            line_step = max(13.2, (max_allowed - top_pad) / max(1, len(lines)))
            last_baseline = top_pad + len(lines) * line_step
            if last_baseline > max_allowed + 2:
                raise ValueError(f"Card '{title}' too short ({h}px) for {len(lines)} lines + chip='{chip}' (need ~{last_baseline + chip_h + chip_bottom_pad + 10:.0f}px)")

        ib_size = 40 if h >= 92 else 34
        ib_x = x + 13
        ib_y = y + (15 if h >= 92 else (h - ib_size) / 2.0)

        parts = [
            f'<g class="card" filter="url(#shadow)" aria-label="{esc(title)}">',
            f'<rect x="{x:.0f}" y="{y:.0f}" width="{w:.0f}" height="{h:.0f}" rx="14" '
            f'fill="{bg}" stroke="{color}" stroke-opacity="{so}" stroke-width="{sw}"/>',
            f'<rect x="{x + 18:.0f}" y="{y + 0.5:.0f}" width="{bar_w:.0f}" height="2.6" rx="1.3" '
            f'fill="{color}" fill-opacity="{0.88 if emphasis else 0.5}"/>',
            f'<rect x="{ib_x:.0f}" y="{ib_y:.0f}" width="{ib_size}" height="{ib_size}" rx="10" '
            f'fill="rgba({r},{g},{b},0.16)" stroke="{color}" stroke-opacity="0.55" stroke-width="1.3"/>',
            icon_svg(icon, ib_x + ib_size / 2.0, ib_y + ib_size / 2.0, 21 if ib_size == 40 else 18, color, 1.9),
        ]

        tx = ib_x + ib_size + 12
        avail_w = (x + w - 12) - tx
        # Auto-shrink title/body gently if a long string would touch the right edge.
        ts = title_size
        if est_width(title, ts, bold=True) > avail_w:
            ts = max(11.5, ts * avail_w / est_width(title, ts, bold=True))

        ty = y + top_pad
        parts.append(
            f'<text x="{tx:.0f}" y="{ty:.0f}" font-family="{FONT_SANS}" font-size="{ts:.1f}" font-weight="700" fill="#F1F5F9">{esc(title)}</text>'
        )

        bs = body_size
        for ln in lines:
            if est_width(ln, bs) > avail_w:
                bs = min(bs, max(10.0, body_size * avail_w / est_width(ln, body_size)))
        line_y = ty + line_step + 1.5
        for ln in lines:
            parts.append(
                f'<text x="{tx:.0f}" y="{line_y:.0f}" font-family="{FONT_SANS}" font-size="{bs:.1f}" font-weight="400" fill="#9FB0C4">{esc(ln)}</text>'
            )
            line_y += line_step

        if chip:
            chip_y = y + h - chip_h - chip_bottom_pad
            chip_x = x + 13
            max_chip_w = w - 26
            cs = 10.6
            if est_width(chip, cs, mono=True) + 18 > max_chip_w:
                cs = max(8.8, cs * (max_chip_w - 18) / est_width(chip, cs, mono=True))
            chip_w = min(max_chip_w, est_width(chip, cs, mono=True) + 18)
            parts.append(
                f'<rect x="{chip_x:.0f}" y="{chip_y:.0f}" width="{chip_w:.0f}" height="{chip_h}" rx="6" '
                f'fill="#0A121D" stroke="{color}" stroke-opacity="0.38" stroke-width="1.1"/>'
            )
            parts.append(
                f'<text x="{chip_x + 9:.0f}" y="{chip_y + 14.5:.0f}" font-family="{FONT_MONO}" font-size="{cs:.1f}" '
                f'font-weight="500" fill="{color}">{esc(chip)}</text>'
            )

        parts.append("</g>")
        self._cards.append("".join(parts))

    def flow(
        self,
        d: str,
        label: str,
        lx: float,
        ly: float,
        color: str,
        dur: float | None = None,
        begin: float | None = None,
        bidi: bool = False,
        dashed_slow: bool = False,
        label_sub: str = "",
        pill_align: str = "middle",
        stroke_w: float = 2.6,
    ) -> None:
        self._pidx += 1
        pid = f"p{self._pidx}"
        self._defs.append(f'<path id="{pid}" d="{d}"/>')
        cid = color.lstrip("#").upper()
        marker_end = f' marker-end="url(#arr-{cid})"'
        marker_start = f' marker-start="url(#arr-{cid})"' if bidi else ""
        if dur is None:
            length = approx_path_len(d)
            dur = round(max(1.8, min(5.2, length / 150.0)), 2)
        if begin is None:
            begin = -round((self._pidx * 0.43) % dur, 2)

        dash = "7 7" if dashed_slow else "10 7"
        cls = "flow-line slow" if dashed_slow else "flow-line"
        self._flows.append(
            f'<g>'
            f'<path d="{d}" fill="none" stroke="{color}" stroke-opacity="0.16" stroke-width="{stroke_w + 4.4:.1f}" stroke-linecap="round" stroke-linejoin="round"/>'
            f'<path d="{d}" fill="none" stroke="{color}" stroke-width="{stroke_w:.1f}" stroke-dasharray="{dash}" stroke-linecap="round" stroke-linejoin="round" class="{cls}"{marker_start}{marker_end}/>'
            f'</g>'
        )

        self._packets.append(
            f'<circle class="packet" r="5" fill="#FFFFFF" stroke="{color}" stroke-width="2.5">'
            f'<animateMotion dur="{dur:.2f}s" begin="{begin:.2f}s" repeatCount="indefinite" calcMode="linear">'
            f'<mpath href="#{pid}"/></animateMotion></circle>'
        )
        if bidi:
            self._packets.append(
                f'<circle class="packet" r="4.5" fill="{color}" stroke="#FFFFFF" stroke-width="1.8">'
                f'<animateMotion dur="{dur:.2f}s" begin="{begin - dur * 0.5:.2f}s" repeatCount="indefinite" calcMode="linear" keyPoints="1;0" keyTimes="0;1">'
                f'<mpath href="#{pid}"/></animateMotion></circle>'
            )

        if label:
            pw = max(est_width(label, 11.2, bold=True), est_width(label_sub, 10.0, mono=True) if label_sub else 0) + 18
            ph = 34 if label_sub else 22
            if pill_align == "left":
                px = lx
            elif pill_align == "right":
                px = lx - pw
            else:
                px = lx - pw / 2.0
            py = ly - ph / 2.0
            tx = px + pw / 2.0
            if label_sub:
                self._labels.append(
                    f'<g class="edge-label">'
                    f'<rect x="{px:.0f}" y="{py:.0f}" width="{pw:.0f}" height="{ph}" rx="7" '
                    f'fill="#0B111A" fill-opacity="0.97" stroke="{color}" stroke-opacity="0.82" stroke-width="1.3"/>'
                    f'<text x="{tx:.0f}" y="{py + 14:.0f}" text-anchor="middle" font-family="{FONT_SANS}" font-size="11.2" font-weight="700" fill="{color}">{esc(label)}</text>'
                    f'<text x="{tx:.0f}" y="{py + 27:.0f}" text-anchor="middle" font-family="{FONT_MONO}" font-size="9.8" font-weight="500" fill="#CBD5E1">{esc(label_sub)}</text>'
                    f'</g>'
                )
            else:
                self._labels.append(
                    f'<g class="edge-label">'
                    f'<rect x="{px:.0f}" y="{py:.0f}" width="{pw:.0f}" height="{ph}" rx="7" '
                    f'fill="#0B111A" fill-opacity="0.97" stroke="{color}" stroke-opacity="0.82" stroke-width="1.3"/>'
                    f'<text x="{tx:.0f}" y="{py + 15:.0f}" text-anchor="middle" font-family="{FONT_SANS}" font-size="11.2" font-weight="700" fill="{color}">{esc(label)}</text>'
                    f'</g>'
                )

    def note(self, x: float, y: float, w: float, text: str, color: str = SLATE, icon: str = "check") -> None:
        r, g, b = hex_to_rgb(color)
        self._notes.append(
            f'<g>'
            f'<rect x="{x:.0f}" y="{y:.0f}" width="{w:.0f}" height="34" rx="10" '
            f'fill="rgba({r},{g},{b},0.08)" stroke="{color}" stroke-opacity="0.4" stroke-width="1.2"/>'
            f'{icon_svg(icon, x + 20, y + 17, 16, color, 1.9)}'
            f'<text x="{x + 36:.0f}" y="{y + 21.5:.0f}" font-family="{FONT_SANS}" font-size="12" font-weight="500" fill="#CBD5E1">{esc(text)}</text>'
            f'</g>'
        )

    def render(self) -> str:
        markers = "".join(
            f'<marker id="arr-{c.lstrip("#").upper()}" viewBox="0 0 12 12" refX="10" refY="6" '
            f'markerWidth="11" markerHeight="11" markerUnits="userSpaceOnUse" orient="auto-start-reverse">'
            f'<path d="M 1 1.5 L 11 6 L 1 10.5 L 3.2 6 z" fill="{c}"/></marker>'
            for c in PALETTE
        )
        badge_w = est_width(self.badge, 11.5, bold=True, mono=True) + 28
        bx = self.w - 36 - badge_w

        legend_xml = ""
        if self.legend:
            # Right-aligned footer note sits cleanly away from legend items.
            lx = 40.0
            ly = self.h - 24.0
            items = []
            for color, label in self.legend:
                items.append(f'<circle cx="{lx:.0f}" cy="{ly - 4:.0f}" r="5" fill="{color}"/>')
                items.append(
                    f'<line x1="{lx + 9:.0f}" y1="{ly - 4:.0f}" x2="{lx + 27:.0f}" y2="{ly - 4:.0f}" '
                    f'stroke="{color}" stroke-width="2.2" stroke-dasharray="5 4" class="flow-line"/>'
                )
                items.append(
                    f'<text x="{lx + 34:.0f}" y="{ly:.0f}" font-family="{FONT_SANS}" font-size="11.3" font-weight="600" fill="#CBD5E1">{esc(label)}</text>'
                )
                lx += 34 + est_width(label, 11.3, bold=True) + 20
            right_note = "make-architecture-svgs.py · Animated flow = direction"
            if lx + est_width(right_note, 10.5, mono=True) + 50 < self.w:
                right_xml = (
                    f'<text x="{self.w - 36}" y="{ly:.0f}" text-anchor="end" font-family="{FONT_MONO}" '
                    f'font-size="10.5" fill="#64748B">{esc(right_note)}</text>'
                )
            else:
                right_xml = ""
            legend_xml = (
                f'<line x1="36" y1="{self.h - 48}" x2="{self.w - 36}" y2="{self.h - 48}" stroke="#1E2C40" stroke-width="1"/>'
                + "".join(items)
                + right_xml
            )

        return f'''<svg xmlns="http://www.w3.org/2000/svg" width="{self.w}" height="{self.h}" viewBox="0 0 {self.w} {self.h}" role="img" aria-labelledby="title desc">
  <title id="title">{esc(self.title)}</title>
  <desc id="desc">{esc(self.desc)}</desc>
  <defs>
    <pattern id="dotgrid" width="36" height="36" patternUnits="userSpaceOnUse">
      <circle cx="1.5" cy="1.5" r="1.2" fill="#233247" opacity="0.55"/>
    </pattern>
    <linearGradient id="headerGlow" x1="0%" y1="0%" x2="100%" y2="0%">
      <stop offset="0%" stop-color="#38BDF8" stop-opacity="0.18"/>
      <stop offset="50%" stop-color="#A78BFA" stop-opacity="0.08"/>
      <stop offset="100%" stop-color="#34D399" stop-opacity="0.14"/>
    </linearGradient>
    <filter id="shadow" x="-8%" y="-8%" width="116%" height="120%">
      <feDropShadow dx="0" dy="6" stdDeviation="7" flood-color="#020617" flood-opacity="0.52"/>
    </filter>
    {markers}
    {"".join(self._defs)}
    <style>
      .flow-line {{ animation: ef-flow 1.35s linear infinite; }}
      .flow-line.slow {{ animation: ef-flow 2.4s linear infinite; }}
      @keyframes ef-flow {{ to {{ stroke-dashoffset: -34; }} }}
      @media (prefers-reduced-motion: reduce) {{
        .flow-line, .flow-line.slow {{ animation: none; }}
        .packet {{ display: none; }}
      }}
    </style>
  </defs>

  <rect width="{self.w}" height="{self.h}" rx="18" fill="#0B111A"/>
  <rect x="1" y="1" width="{self.w - 2}" height="{self.h - 2}" rx="18" fill="url(#dotgrid)" stroke="#233247" stroke-width="1.5"/>
  <rect x="1" y="1" width="{self.w - 2}" height="90" rx="18" fill="url(#headerGlow)"/>
  <line x1="36" y1="90" x2="{self.w - 36}" y2="90" stroke="#1E2C40" stroke-width="1.2"/>

  <text x="38" y="45" font-family="{FONT_SANS}" font-size="26.5" font-weight="800" fill="#F8FAFC" letter-spacing="-0.4">{esc(self.title)}</text>
  <text x="38" y="72" font-family="{FONT_SANS}" font-size="14" font-weight="400" fill="#94A3B8">{esc(self.subtitle)}</text>

  <rect x="{bx:.0f}" y="28" width="{badge_w:.0f}" height="34" rx="17" fill="#0F1C2E" stroke="#38BDF8" stroke-opacity="0.65" stroke-width="1.4"/>
  <text x="{bx + badge_w / 2:.0f}" y="49" text-anchor="middle" font-family="{FONT_MONO}" font-size="11.5" font-weight="700" fill="#7DD3FC">{esc(self.badge)}</text>

  <g class="zones">{"".join(self._zones)}</g>
  <g class="flows">{"".join(self._flows)}</g>
  <g class="cards">{"".join(self._cards)}</g>
  <g class="packets">{"".join(self._packets)}</g>
  <g class="notes">{"".join(self._notes)}</g>
  <g class="labels">{"".join(self._labels)}</g>
  <g class="legend">{legend_xml}</g>
</svg>
'''


# ─────────────────────────────────────────────────────────────────────────────
# 01 — Build Targets, Runtime Modes & WASI Boundary
# ─────────────────────────────────────────────────────────────────────────────
def build_01() -> str:
    d = Diagram(
        1920,
        1100,
        "01 · Build Targets, Runtime Modes & WASI Boundary",
        "One pure-Go engine (1 external dependency: coder/websocket) compiled to both the native binary and Cloudflare's WASI reactor",
        "SHARED CORE · ZERO POLICY DRIFT",
        "Shows how cmd/edgefetch native modes and cmd/edgefetch-wasm share the same Go core engine across the linear-memory WASI bridge.",
        legend=[
            (AMBER, "Native Modes"),
            (CYAN, "Shared Pure-Go Core"),
            (VIOLET, "WASI Linear-Memory RPC"),
            (ORANGE, "Cloudflare Bindings"),
            (EMERALD, "Outbound WSS"),
            (ROSE, "WebCrypto (outside WASM)"),
        ],
    )

    d.zone(38, 134, 520, 816, "Native Static Binary  (CGO_ENABLED=0)", AMBER, "terminal")
    d.card(64, 178, 468, 114, "CLI Mode", ["One-shot terminal scraper, doctor, init,", "and adapter-where URL diagnostics."], AMBER, "terminal", "cmd/edgefetch/cli.go")
    d.card(64, 306, 468, 114, "Stdio MCP Server", ["JSON-RPC 2.0 on stdout (logs on stderr)", "for Claude Code, Cursor, Codex, VS Code."], AMBER, "plug", "cmd/edgefetch/mcp_stdio.go")
    d.card(64, 434, 468, 114, "HTTP Fetch Server", ["--mode=server exposing /fetch & /healthz", "with bearer auth and private-host guards."], AMBER, "server", "cmd/edgefetch/main.go")
    d.card(64, 562, 468, 116, "Worker Node (Standby Agent)", ["--mode=agent: zero inbound ports, dials", "outbound wss://, renders in Chromium."], EMERALD, "bot", "internal/agent/agent.go", emphasis=True)
    d.card(64, 692, 468, 114, "Self-Hosted Go Hub", ["--mode=hub: /v1/*, /mcp, /admin, OAuth 2.1,", "pure-Go file + BM25 storage (no SQLite)."], CYAN, "globe", "internal/hub/")
    d.card(64, 820, 468, 114, "Native-Only OS & Network Layer", ["Mozilla fallback roots, UID drop, Chromium", "CDP, HTTP/2 dialer, hardened WebSocket."], CORAL, "shield", "fallbackroots · priv · browser · crawl · ws")

    d.zone(700, 134, 500, 816, "Shared Pure-Go Core  (Native + WASI)", CYAN, "cpu")
    d.card(728, 192, 444, 146, "Extraction & Declarative Adapters", ["491 pure-data YAML adapters, DSL v2", "engine, HTML-to-Markdown, sanitizer,", "RSS/OpenAPI/ipynb & pure-Go PDF text."], VIOLET, "file-code", "extract · dsl · docformat · pdftext", emphasis=True)
    d.card(728, 368, 444, 146, "Classification & Access Policy", ["WAF/CAPTCHA/402 detector, public IP", "allowlist, hub rules, caller-key scopes,", "and IsPrivate isolation source of truth."], CORAL, "shield", "classify · publichost · hubrules · callerinput", emphasis=True)
    d.card(728, 544, 444, 146, "MCP, Vault Prep & Artifact Search", ["Canonical 20-tool MCP schemas, remote", "schema sanitization, AAD envelope prep,", "and linear-time artifact cursor search."], ROSE, "lock", "mcpfed · mcpserver · artifactsearch")
    d.card(728, 720, 444, 146, "Domain Engines & Key Partitioning", ["Multi-step agent loop, search fusion,", "ATS job discovery, company profiles,", "store catalogs & tenant storage keys."], CYAN, "layers", "agentloop · jobs · company · catalog · storagekeys")
    d.note(728, 892, 444, "Zero crypto/*, net/http, or x509 imports allowed here", CORAL, "eye-off")

    d.zone(1344, 134, 538, 816, "Cloudflare Worker Hub  (128 MiB Isolate)", ORANGE, "cloud")
    d.card(1372, 180, 482, 114, "TypeScript Edge Gateway", ["Ordered ROUTE dispatch, auth checks,", "admin secret overlay & rate limits."], ORANGE, "zap", "hub/src/index.ts · hub/src/routes/", emphasis=True)
    d.card(1372, 328, 482, 114, "Linear-Memory RPC Bridge", ["Singleton WASM loader, 4 MiB input cap;", "evicts isolate instance >64 MiB / >8 MiB out."], VIOLET, "code", "hub/src/wasm-bridge.ts")
    d.card(1372, 476, 482, 128, "WASI Reactor Module", ["debug.SetMemoryLimit(48 MiB) heap cap;", "exports ef_in_ptr / ef_out_ptr RPCs.", "Reuses exact Go extraction & policy code."], VIOLET, "wasm", "cmd/edgefetch-wasm/reactor.go", emphasis=True)
    d.card(1372, 638, 482, 114, "WebCrypto AES-GCM & Ed25519", ["Runs outside WASM (avoids Go FIPS 32 MiB", "DRBG). Encrypts vault & signs OAuth tokens."], ROSE, "key", "hub/src/mcp-vault.ts · hub/src/oauth.ts")
    d.card(1372, 786, 482, 134, "AgentHubDO + D1 + R2 + Workflows", ["Hibernating WebSocket Durable Object,", "META & SEARCH D1, ARTIFACTS R2, and", "background Crawl / Ingest Workflows."], ORANGE, "database", "hub/src/agent-hub-do.ts · storage.ts")

    # Flows: Native -> Shared Core (wide gutter x=558..700)
    d.flow("M532,235 L728,235", "direct calls", 629, 218, AMBER)
    d.flow("M532,363 L626,363 Q638,363 638,375 L638,590 Q638,602 650,602 L728,602", "tool schemas", 629, 342, AMBER)
    d.flow("M532,491 L612,491 Q624,491 624,479 L624,282 Q624,270 636,270 L728,270", "parse & classify", 629, 466, CYAN)
    d.flow("M532,620 L602,620 Q614,620 614,608 L614,448 Q614,436 626,436 L728,436", "policy & extract", 629, 594, EMERALD)
    d.flow("M532,749 L620,749 Q632,749 632,761 L632,782 Q632,794 644,794 L728,794", "domain & auth", 629, 728, CYAN)
    d.flow("M532,877 C600,877 616,472 728,472", "dial + roots", 629, 862, CORAL, dashed_slow=True)

    # Flows: Cloudflare internals
    d.flow("M1613,294 L1613,328", "RPC invoke", 1676, 311, VIOLET)
    d.flow("M1613,442 L1613,476", "ef_in_ptr / out", 1690, 459, VIOLET, bidi=True)
    # Route Rose (encrypt/sign) and Orange (D1/R2/DO) strictly inside outer gutters so nothing crosses cards
    d.flow("M1372,237 L1318,237 Q1306,237 1306,249 L1306,683 Q1306,695 1318,695 L1372,695", "encrypt / sign", 1306, 652, ROSE, bidi=True)
    d.flow("M1854,237 L1892,237 Q1902,237 1902,247 L1902,843 Q1902,853 1892,853 L1854,853", "D1 / R2 / DO", 1834, 620, ORANGE, bidi=True)

    # Flows: WASI -> Shared Core (wide gutter x=1200..1344)
    d.flow("M1372,516 L1266,516 Q1254,516 1254,504 L1254,277 Q1254,265 1242,265 L1172,265", "same Go code", 1262, 246, VIOLET)
    d.flow("M1372,534 L1246,534 Q1234,534 1234,522 L1234,453 Q1234,441 1222,441 L1172,441", "same policy", 1262, 422, VIOLET)
    d.flow("M1372,554 L1246,554 Q1234,554 1234,566 L1234,605 Q1234,617 1222,617 L1172,617", "vault AAD prep", 1262, 578, ROSE)
    d.flow("M1372,572 L1262,572 Q1250,572 1250,584 L1250,781 Q1250,793 1238,793 L1172,793", "domain rules", 1262, 774, CYAN)

    # Bottom outbound WSS bus
    d.flow(
        "M298,678 L298,988 Q298,1006 316,1006 L1595,1006 Q1613,1006 1613,988 L1613,920",
        "Outbound-only TLS 1.3 WebSocket (/agent/ws) · Zero inbound ports on nodes",
        955,
        1006,
        EMERALD,
        bidi=True,
        dur=4.2,
    )

    d.note(38, 960, 232, "Single static binary", AMBER, "check")
    d.note(1642, 960, 240, "Zero third-party fetches", ORANGE, "shield")
    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 02 — Layered Go Package Map (4 cmd/ + 54 internal/)
# ─────────────────────────────────────────────────────────────────────────────
def build_02() -> str:
    d = Diagram(
        1920,
        1290,
        "02 · Layered Go Package Map (4 cmd/ + 54 internal/)",
        "Every Go package grouped into 7 strict dependency layers — lower layers never import hub or agent orchestration",
        "58 GO PACKAGES · DRIFT-TESTED",
        "Architectural dependency diagram grouping all 4 cmd/ targets and all 54 internal/ Go packages into 7 layers enforced by TestArchitectureDocCoversAllPackages.",
        legend=[
            (AMBER, "L1 Entrypoints"),
            (ORANGE, "L2 Control Plane"),
            (EMERALD, "L3 Fleet & WS"),
            (CYAN, "L4 Crawl & Net"),
            (CORAL, "L5 Browser & Classify"),
            (VIOLET, "L6 Adapters & Extract"),
            (ROSE, "L7 Workflows, Storage & OS"),
        ],
    )

    d.zone(40, 130, 1840, 114, "Layer 1 · Entrypoints & Build Tools  (4 cmd/ targets)", AMBER, "terminal")
    d.card(64, 152, 438, 78, "cmd/edgefetch", ["Unified CLI, stdio MCP, server, agent & Go hub."], AMBER, "terminal", title_size=14.5, body_size=11.6)
    d.card(518, 152, 438, 78, "cmd/edgefetch-wasm", ["WASI reactor exposing Go core to Workers."], VIOLET, "wasm", title_size=14.5, body_size=11.6)
    d.card(972, 152, 434, 78, "cmd/adaptercompile", ["YAML validator & compiled bundle generator."], VIOLET, "file-code", title_size=14.5, body_size=11.6)
    d.card(1422, 152, 434, 78, "cmd/adapterrecord", ["Live fixture capture & redaction helper."], AMBER, "radar", title_size=14.5, body_size=11.6)

    d.zone(40, 294, 1840, 122, "Layer 2 · Hub Control Plane, Auth & MCP Federation  (9 packages)", ORANGE, "server")
    d.card(64, 318, 286, 86, "internal/hub", ["Go Hub HTTP/MCP, OAuth,", "hubauth & hubstore."], ORANGE, "server", title_size=14.0, body_size=11.4)
    d.card(364, 318, 286, 86, "internal/hubrules", ["Shared policies, scopes,", "limits & admin ops."], ORANGE, "shield", title_size=14.0, body_size=11.4)
    d.card(664, 318, 286, 86, "internal/mcpfed", ["Remote MCP vault, AAD", "& robots_bypass.go."], ROSE, "lock", title_size=14.0, body_size=11.4)
    d.card(964, 318, 280, 86, "internal/mcpserver", ["JSON-RPC framing & 20", "canonical tool schemas."], ORANGE, "plug", title_size=14.0, body_size=11.4)
    d.card(1258, 318, 280, 86, "internal/callerinput", ["IsPrivate isolation rule", "shared by Hub & WASM."], ROSE, "eye-off", title_size=14.0, body_size=11.4)
    d.card(1552, 318, 304, 86, "hubpages · hubevent · compat · tenant", ["Status pages, audit log,", "API shims & principals."], ORANGE, "users", title_size=12.8, body_size=11.2)

    d.zone(40, 466, 1840, 114, "Layer 3 · Fleet Scheduling & Wire Transport  (6 packages)", EMERALD, "network")
    d.card(64, 488, 296, 80, "internal/agent", ["Outbound node, slots.go", "and relay.go handler."], EMERALD, "bot", title_size=14.0, body_size=11.4)
    d.card(374, 488, 290, 80, "internal/fleet", ["Health views, capabilities", "& sticky-host routing."], EMERALD, "network", title_size=14.0, body_size=11.4)
    d.card(678, 488, 290, 80, "internal/nodecall", ["Job assignment, nonce", "verify & reply checks."], EMERALD, "zap", title_size=14.0, body_size=11.4)
    d.card(982, 488, 286, 80, "internal/noderequest", ["Scrape envelope shaping", "from hub to worker."], EMERALD, "code", title_size=14.0, body_size=11.4)
    d.card(1282, 488, 282, 80, "internal/ws", ["HTTP/1.1 ALPN, classic", "TLS curves, 1 MiB frames."], EMERALD, "globe", title_size=14.0, body_size=11.4)
    d.card(1578, 488, 278, 80, "internal/uploadclaim", ["Artifact upload claims", "& SHA-256 hash binding."], ROSE, "key", title_size=14.0, body_size=11.4)

    d.zone(40, 630, 1840, 122, "Layer 4 · Crawl, Politeness & Network Security Boundary  (11 packages)", CYAN, "globe")
    d.card(64, 654, 296, 86, "internal/crawl", ["HTTP/2 batch crawler,", "manual redirects, llms.txt."], CYAN, "globe", title_size=14.0, body_size=11.4)
    d.card(374, 654, 296, 86, "internal/politeness", ["Per-host lock, robots.txt,", "RejectNonPublicPeer hook."], CORAL, "shield", title_size=14.0, body_size=11.4)
    d.card(684, 654, 282, 86, "internal/publichost", ["2000::/3 IPv6 allowlist,", "CGNAT/RFC1918 reject."], CORAL, "lock", title_size=14.0, body_size=11.4)
    d.card(980, 654, 278, 86, "crawljob · fetchtool", ["Multi-page crawl state,", "fetch_url & fetch_batch."], CYAN, "clock", title_size=13.5, body_size=11.4)
    d.card(1272, 654, 274, 86, "socks5 · botauth", ["SSRF-checked egress &", "RFC 9421 bot signatures."], CORAL, "key", title_size=13.5, body_size=11.4)
    d.card(1560, 654, 296, 86, "fallbackroots · weburl · pathpattern · hostgaps", ["Mozilla roots, URL norm,", "linear path & gap radar."], CYAN, "radar", title_size=12.4, body_size=11.2)

    d.zone(40, 802, 1840, 114, "Layer 5 · Headless Browser Sandbox & Content Classifiers  (3 packages)", CORAL, "browser")
    d.card(64, 826, 600, 76, "internal/browser", ["CDP over stdio pipes, interact refs, loopback CONNECT proxy (proxy.go), challenge_guard.go."], CORAL, "browser", title_size=14.2, body_size=11.5)
    d.card(682, 826, 578, 76, "internal/trackerlist", ["EasyPrivacy host list parser & transfer to abort tracking subresources during renders."], CORAL, "filter", title_size=14.2, body_size=11.5)
    d.card(1278, 826, 578, 76, "internal/classify", ["WAF, CAPTCHA, login, 402 paywall, thin-JS detector & node failover rules (failover.go)."], CORAL, "stop", title_size=14.2, body_size=11.5)

    d.zone(40, 966, 1840, 118, "Layer 6 · Declarative Adapters & Extraction Engine  (10 packages + dsl)", VIOLET, "file-code")
    d.card(64, 990, 444, 82, "internal/extract + internal/extract/dsl", ["491 YAML adapters, compiled.json.gz, 64 KiB", "screen, 64-entry LRU & linear DSL v2 runtime."], VIOLET, "file-code", title_size=13.8, body_size=11.4)
    d.card(524, 990, 312, 82, "internal/adaptercompile", ["YAML parser, schema match", "& compile order checks."], VIOLET, "check", title_size=13.8, body_size=11.4)
    d.card(852, 990, 326, 82, "internal/pdftext · docformat", ["Bounded pure-Go PDF text,", "RSS, OpenAPI, ipynb, CSV."], VIOLET, "archive", title_size=13.8, body_size=11.4)
    d.card(1194, 990, 328, 82, "charset · htmlquote · inlinebody", ["Encoding sniff, safe escape", "& 40 KB inline cap paging."], VIOLET, "code", title_size=13.4, body_size=11.4)
    d.card(1538, 990, 318, 82, "passages · pagechange · ingest", ["Query chunking, snapshot", "diffs & FTS prep chunks."], VIOLET, "search", title_size=13.4, body_size=11.4)

    d.zone(40, 1134, 1840, 92, "Layer 7 · Domain Workflows, Artifacts, OS Priv & Telemetry  (15 packages)", ROSE, "database")
    d.card(64, 1158, 434, 56, "agentloop · websearch · rerank", ["LLM research loop, RRF fusion & Cohere rerank."], ROSE, "search", title_size=13.2, body_size=10.8)
    d.card(514, 1158, 404, 56, "jobs · company · catalog", ["ATS boards, SEC/Wikidata profiles, store diffs."], ROSE, "layers", title_size=13.2, body_size=10.8)
    d.card(934, 1158, 466, 56, "storagekeys · artifactpage · search · set", ["Tenant keys, paging, cursor scan, 1 MiB blocks."], ROSE, "database", title_size=13.0, body_size=10.8)
    d.card(1416, 1158, 440, 56, "priv · release · otel · otlp · errorreport", ["UID drop, Ed25519 verify, OTLP & opt-in errors."], ROSE, "shield", title_size=13.0, body_size=10.8)

    # Inter-layer directional flows — labels centered squarely in the open inter-zone gutters
    d.flow("M280,244 L280,294", "hub/mcp startup", 364, 269, AMBER)
    d.flow("M737,244 L737,294", "WASM RPC rules", 820, 269, VIOLET)
    d.flow("M1189,244 L1189,294", "schema/manifest", 1274, 269, VIOLET)

    d.flow("M340,416 L340,466", "dispatch & relay", 422, 441, ORANGE)
    d.flow("M1080,416 L1080,466", "caller claims", 1154, 441, ROSE)
    d.flow("M1640,416 L1640,466", "token & WS auth", 1720, 441, ORANGE)

    d.flow("M290,580 L290,630", "execute fetch", 364, 605, EMERALD)
    d.flow("M940,580 L940,630", "target checks", 1014, 605, CYAN)
    d.flow("M1510,580 L1510,630", "egress & roots", 1586, 605, CORAL)

    d.flow("M360,752 L360,802", "JS render fallback", 446, 777, CORAL)
    d.flow("M1564,752 L1564,802", "HTTP classification", 1652, 777, CYAN)

    d.flow("M360,916 L360,966", "rendered DOM", 434, 941, VIOLET)
    d.flow("M1564,916 L1564,966", "extract if 200 OK", 1648, 941, VIOLET)

    d.flow("M281,1084 L281,1134", "search/LLM inputs", 368, 1109, ROSE)
    d.flow("M716,1084 L716,1134", "structured records", 804, 1109, ROSE)
    d.flow("M1167,1084 L1167,1134", "paged artifacts", 1248, 1109, ROSE)
    d.flow("M1636,1084 L1636,1134", "spans & priv drop", 1720, 1109, ROSE)

    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 03 — Cloudflare Hub <-> AgentHubDO <-> Go Node (relay & dispatch)
# ─────────────────────────────────────────────────────────────────────────────
def build_03() -> str:
    d = Diagram(
        1920,
        1180,
        "03 · Cloudflare Hub ↔ AgentHubDO ↔ Go Node (relay & dispatch)",
        "Secrets, OAuth, storage, and LLM/search keys stay strictly on the Hub — worker nodes fetch untrusted public pages only",
        "OUTBOUND WSS · ZERO INBOUND PORTS",
        "Dual-path architecture diagram showing Path A (high-level relay) and Path B (low-level batch dispatch) between Cloudflare Workers, AgentHubDO, R2/D1, and Go worker nodes.",
        legend=[
            (AMBER, "Caller"),
            (ORANGE, "Hub Internal"),
            (EMERALD, "WS Control"),
            (CYAN, "Path A: Relay"),
            (VIOLET, "Path B: Dispatch"),
            (ROSE, "Hub-Only Keys"),
            (CORAL, "Public Web"),
        ],
    )

    d.zone(36, 138, 240, 932, "Callers", AMBER, "users")
    d.zone(344, 138, 706, 932, "Cloudflare Hub  (Never Fetches Web Pages)", ORANGE, "cloud")
    d.zone(1148, 138, 392, 932, "Go Worker Node  (NAT / HAOS)", EMERALD, "bot")
    d.zone(1622, 138, 260, 932, "External Internet", CORAL, "globe")

    d.card(56, 226, 200, 134, "AI MCP Clients", ["Claude, ChatGPT,", "Gemini, Grok,", "Cursor, Codex."], AMBER, "bot", "/mcp (OAuth 2.1)")
    d.card(56, 470, 200, 134, "REST & SDKs", ["TypeScript, Python,", "Go & curl callers", "with Bearer keys."], AMBER, "code", "/v1/* · /fetch")
    d.card(56, 714, 200, 134, "Admin Console", ["Fleet, node tokens,", "vault, policies &", "audit logs."], AMBER, "shield", "/admin (CSRF)")

    d.card(372, 198, 314, 134, "Worker Edge Gateway", ["Auth, OAuth 2.1 PKCE, scopes,", "quotas, access policy & cache", "check before dispatching work."], ORANGE, "zap", "hub/src/index.ts", emphasis=True)
    d.card(714, 198, 308, 134, "AgentHubDO (Hibernating)", ["Single WSS/site, stickyHost 30m,", "slot rules (1-4 jobs), ping/pong", "edge auto-response ($0 idle)."], ORANGE, "cpu", "hub/src/agent-hub-do.ts", emphasis=True)

    d.card(372, 384, 314, 134, "Path A: High-Level Relay", ["Shapes /v1/scrape, /extract,", "/map, /jobs, /company, /catalog,", "/interact into relay envelope."], CYAN, "git-branch", "hub/src/node-relay.ts", emphasis=True)
    d.card(714, 384, 308, 134, "Hub-Only Keyed Services", ["Serper/Brave/Tavily, Cohere,", "LLMs, Google Maps & official", "keyed APIs. Keys stay here."], ROSE, "key", "web-search.ts · keyed-fetch.ts")

    d.card(372, 570, 314, 134, "Path B: Batch Dispatch", ["Raw /fetch batches & large", "artifact-sets-v1 jobs (<=256 MiB", "in 1 MiB blocks) + jobNonce."], VIOLET, "layers", "hub/src/fetch-dispatch.ts")
    d.card(714, 570, 308, 134, "Artifact & Reply Gate", ["Constant-time (site, jobId,", "jobNonce) verify + SHA-256", "re-hash before verified_at."], ROSE, "lock", "artifact-upload.ts · routes/node.ts")

    d.card(372, 756, 650, 128, "Cloudflare Storage & Workflows  (R2 + D1)", ["R2 ARTIFACTS: gzip blobs, md:<sha256>, set:<index> blocks · D1 META: cache, users, OAuth,", "caller keys, vault · D1 SEARCH: FTS5 collections · CrawlWorkflow & IngestWorkflow."], ORANGE, "database", "hub/src/storage.ts · crawl-job.ts · ingest.ts")
    d.note(372, 916, 650, "No connected node? Hub returns 503 no_agents — never leaks Worker IP.", CORAL, "stop")

    d.card(1178, 198, 332, 134, "Outbound WS Client", ["Dials wss://hub/agent/ws.", "ALPN http/1.1, classic TLS", "curves, 1 MiB frame cap."], EMERALD, "network", "internal/ws/client.go", emphasis=True)
    d.card(1178, 384, 332, 134, "Embedded Relay Hub", ["Runs relayed requests in Go.", "Calls /agent/relay-search for", "hub search keys (max 40/job)."], CYAN, "server", "internal/agent/relay.go", emphasis=True)
    d.card(1178, 570, 332, 134, "Batch Job Runner", ["Up to 4 concurrent hosts;", "streams gzip bodies directly", "to R2 (never through DO RAM)."], VIOLET, "bot", "internal/agent/agent.go")
    d.card(1178, 756, 332, 138, "Polite Fetch & Browser", ["robots.txt, RejectNonPublicPeer,", "491 YAML adapters, sandboxed", "Chromium & HTML sanitizer."], CORAL, "shield", "crawl · politeness · browser")
    d.note(1178, 916, 332, "Bearer tokens stay off node", ROSE, "eye-off")

    d.card(1646, 224, 214, 152, "Keyed Provider APIs", ["Search, rerank, LLMs,", "Google Maps Places,", "keyed official APIs."], ROSE, "key", "Hub-only egress")
    d.card(1646, 514, 214, 166, "Public Websites", ["HTML pages, APIs,", "feeds, PDFs, llms.txt.", "429 Retry-After sets", "node cooldowns."], CORAL, "globe", "Node-only egress", emphasis=True)
    d.card(1646, 756, 214, 134, "Site JS / Challenges", ["Rendered in Chromium", "or stopped cleanly on", "CAPTCHA / WAF / 402."], CORAL, "browser", "No bypasses")

    # Callers -> Hub
    d.flow("M256,292 L372,256", "HTTPS MCP", 314, 256, AMBER, bidi=True)
    d.flow("M256,536 L316,536 Q328,536 328,524 L328,282 Q328,270 340,270 L372,270", "REST", 304, 420, AMBER, bidi=True)
    d.flow("M256,781 L372,810", "admin ops", 314, 770, AMBER)

    # Hub internals
    d.flow("M686,265 L714,265", "pick", 700, 232, ORANGE)
    d.flow("M529,332 L529,384", "route A", 576, 358, CYAN)
    d.flow("M686,451 L714,451", "keys", 700, 420, ROSE)
    d.flow("M372,312 L344,312 Q334,312 334,322 L334,625 Q334,637 346,637 L372,637", "route B", 308, 636, VIOLET)
    d.flow("M868,704 L868,756", "store verified", 936, 730, ROSE)
    d.flow("M529,704 L529,756", "cache R/W", 582, 730, ORANGE, bidi=True)

    # WS control plane
    d.flow("M1178,265 L1022,265", "wss:// (ping/pong)", 1100, 236, EMERALD, bidi=True)

    # Path A relay loop (spaced vertically so pills never touch)
    d.flow("M1022,296 L1096,296 Q1108,296 1108,308 L1108,424 Q1108,436 1120,436 L1178,436", 'WS "relay" + jobNonce', 1100, 392, CYAN)
    d.flow("M1178,476 L1090,476 Q1078,476 1078,488 L1078,592 Q1078,604 1066,604 L1022,604", "POST /agent/relay-reply", 1100, 540, CYAN)

    # Path B dispatch loop
    d.flow("M1022,642 L1178,642", 'WS "dispatch" + PUT r2', 1100, 676, VIOLET, bidi=True)

    # Mid-flight hub search callback (own horizontal lane y=354)
    d.flow("M1178,408 L1138,408 Q1128,408 1128,398 L1128,364 Q1128,354 1118,354 L868,354 L868,384", "relay-search (<=40/job)", 998, 354, ROSE, bidi=True)

    # Hub-only keyed API egress along top bus y=166 (clear of zone title pills)
    d.flow("M868,198 L868,176 Q868,166 878,166 L1582,166 Q1594,166 1594,178 L1594,274 Q1594,286 1606,286 L1646,286", "Hub-only keyed API calls", 1252, 166, ROSE)

    # Node internal & public web egress
    d.flow("M1344,518 L1344,570", "batch", 1384, 544, EMERALD)
    d.flow("M1344,704 L1344,756", "polite fetch", 1400, 730, CORAL)
    d.flow("M1510,796 L1568,796 Q1580,796 1580,784 L1580,608 Q1580,596 1592,596 L1646,596", "HTTP/2 + SSRF check", 1580, 668, CORAL, bidi=True)
    d.flow("M1510,836 L1646,836", "Chromium CDP", 1578, 868, CORAL, dashed_slow=True)

    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 04 — Life of a Scrape Request & Adapter-First Decision Pipeline
# ─────────────────────────────────────────────────────────────────────────────
def build_04() -> str:
    d = Diagram(
        1920,
        1240,
        "04 · Life of a Scrape Request & Adapter-First Decision Pipeline",
        "Fail-closed pipeline inside internal/crawl & internal/extract — manual redirect hops, site-adapter priority, and final challenge stops",
        "ADAPTER FIRST · POLITE FALLBACK",
        "Decision flowchart tracing a scrape URL from cache check through host lock, robots.txt, post-DNS SSRF dial checks, adapter priority, challenge stops, Chromium escalation, sanitization, and artifact paging.",
        legend=[
            (AMBER, "Entry / Redirect Loop"),
            (CYAN, "Cache & HTTP/2 Fetch"),
            (CORAL, "Fail-Closed Guard / Stop"),
            (VIOLET, "Adapter & Browser Path"),
            (EMERALD, "Verified Output"),
        ],
    )

    d.zone(38, 134, 1844, 218, "Stage 1 · Cache, URL Pre-Check & Host Politeness", CYAN, "clock")
    d.zone(38, 404, 1844, 224, "Stage 2 · Adapter-First Routing, Post-DNS Fetch & Manual Redirect Loop", ORANGE, "globe")
    d.zone(38, 680, 1844, 224, "Stage 3 · Classification, Challenge Stop & Extraction Waterfall", VIOLET, "file-code")
    d.zone(38, 956, 1844, 174, "Stage 4 · Sanitization, Prompt-Injection Check & Paged Delivery", EMERALD, "check")

    # Stage 1
    d.card(66, 178, 266, 134, "1. Incoming Request", ["URL, formats, maxChars,", "renderMode & caller", "visibility context."], AMBER, "terminal", "POST /v1/scrape")
    d.card(386, 178, 290, 134, "2. Cache & ETag Lookup", ["Keyed by pipelineVersion", "+ public/private namespace.", "304 revalidates in ~35 ms."], CYAN, "database", "SCRAPE_PIPELINE_VERSION")
    d.card(730, 178, 300, 134, "3. PublicHTTPS Pre-Check", ["Requires https://:443,", "no IP literals, userinfo,", "or private suffixes."], CORAL, "lock", "crawl.PublicHTTPS")
    d.card(1084, 178, 310, 134, "4. Host Lock & Timers", ["holdingHost chan(1) lock;", "nextAllowed + penaltyUntil", "(Retry-After <= 5m clamp)."], CYAN, "clock", "internal/politeness")
    d.card(1448, 178, 404, 134, "5. RFC 9309 robots.txt Check", ["Checks raw + normalized paths;", "4 MiB linear scan budget +", "Content-Signal: ai-input=no."], CORAL, "shield", "robotsanswer.go", emphasis=True)

    # Stage 2
    d.card(66, 448, 352, 136, "6. Official API Twin Match?", ["Maps page URL to official JSON,", "XML, RSS or CSV API endpoint", "before touching page HTML."], VIOLET, "zap", "ResolveDeclarativeTwin")
    d.card(476, 448, 376, 136, "7. Site HTML Adapter Match?", ["HasSiteHTMLAdapterRoute excludes", "generic schema-* extractors.", "Requests HTML first if matched."], VIOLET, "file-code", "HasSiteHTMLAdapterRoute", emphasis=True)
    d.card(910, 448, 396, 136, "8. HTTP/2 Fetch + Dial Hook", ["net.Dialer.Control executes", "RejectNonPublicPeer AFTER DNS.", "Proxy:nil · <=16 MiB body."], CORAL, "shield", "RejectNonPublicPeer", emphasis=True)
    d.card(1364, 448, 488, 136, "9. Manual 3xx Redirect Guard", ["Stdlib auto-follow disabled.", "Strips cross-origin caller headers,", "blocks HTTPS→HTTP downgrade."], AMBER, "git-branch", "internal/crawl/crawl.go")

    # Stage 3
    d.card(66, 724, 316, 138, "10. Response Classifier", ["Detects WAF, CAPTCHA,", "login wall, 402 paywall,", "or thin JS app shell."], CORAL, "filter", "internal/classify")
    d.card(434, 724, 294, 138, "FINAL Challenge Stop", ["CAPTCHA / WAF / 402 halts.", "Never retried on another", "node, browser or IP."], CORAL, "stop", "challenge_final.go", emphasis=True)
    d.card(780, 724, 320, 138, "11. Run Site Adapter", ["DSL v2 or Go formatter.", "Produces clean Markdown,", "metadata & JSON records."], VIOLET, "file-code", "internal/extract")
    d.card(1152, 724, 322, 138, "12. Companion MD Fallback", ["Only if adapter returned", "empty on 200 OK: tries", ".md / negotiated Markdown."], CYAN, "archive", "llms_scrape.go")
    d.card(1526, 724, 326, 138, "13. Chromium Escalation", ["Thin JS shell & renderMode", "allows: renders page via", "sandboxed Chrome CDP."], VIOLET, "browser", "internal/browser")

    # Stage 4 (tall cards: 120px for 2 description lines + chip with generous breathing room)
    d.card(66, 990, 526, 120, "14. Generic Content Extractors", ["HTML→Markdown, pure-Go PDF / poppler,", "RSS/Atom, OpenAPI specs & notebooks."], CYAN, "code", "docformat · pdftext")
    d.card(666, 990, 540, 120, "15. Hostile-Text Sanitizer", ["Strips hidden / zero-width text & unsafe URLs;", "flags suspected prompt injection directives."], CORAL, "eye-off", "SanitizeMarkdown", emphasis=True)
    d.card(1280, 990, 572, 120, "16. 40 KB Inline Cap & Artifact Paging", ["Returns clean MD + metadata + nextCall.", "Slices re-run SanitizeMarkdownPageSlice."], EMERALD, "check", "artifactpage · artifactsearch", emphasis=True)

    # Stage 1 flows
    d.flow("M332,245 L386,245", "check", 359, 218, AMBER)
    d.flow("M531,178 L531,152 L1566,152 L1566,178", "HIT / 304 -> skip to step 16", 1048, 152, EMERALD, dashed_slow=True)
    d.flow("M676,245 L730,245", "miss", 703, 218, CYAN)
    d.flow("M1030,245 L1084,245", "https ok", 1057, 218, CORAL)
    d.flow("M1394,245 L1448,245", "turn ready", 1421, 218, CYAN)

    # Stage 1 -> Stage 2
    d.flow("M1650,312 L1650,378 Q1650,390 1638,390 L254,390 Q242,390 242,402 L242,448", "allowed (robots_disallowed stops here)", 940, 390, EMERALD)

    # Stage 2 flows
    d.flow("M418,516 L476,516", "no twin", 447, 488, VIOLET)
    d.flow("M852,516 L910,516", "HTML/MD", 881, 488, VIOLET)
    d.flow("M1306,516 L1364,516", "3xx", 1335, 488, AMBER)
    d.flow("M1776,448 L1776,358 Q1776,346 1764,346 L882,346 Q870,346 870,334 L870,312", "hop re-checks URL + lock + robots + DNS", 1340, 346, AMBER, dashed_slow=True)
    d.flow("M242,584 L242,608 Q242,618 254,618 L1106,618 Q1118,618 1118,606 L1118,584", "twin API request (same robots & SSRF)", 680, 618, VIOLET)

    # Stage 2 -> Stage 3
    d.flow("M1184,584 L1184,654 Q1184,666 1172,666 L236,666 Q224,666 224,678 L224,724", "HTTP response", 704, 666, CYAN)

    # Stage 3 flows
    d.flow("M382,793 L434,793", "blocked", 408, 766, CORAL)
    d.flow("M224,862 L224,884 Q224,894 236,894 L928,894 Q940,894 940,882 L940,862", "200 OK -> run adapter", 582, 894, EMERALD)
    d.flow("M1100,793 L1152,793", "empty", 1126, 766, CYAN)
    d.flow("M1474,793 L1526,793", "thin JS", 1500, 766, VIOLET)

    # Stage 3 -> Stage 4
    d.flow("M940,862 L940,990", "extracted MD", 864, 932, VIOLET)
    d.flow("M1313,862 L1313,924 Q1313,934 1303,934 L1032,934 Q1022,934 1022,944 L1022,990", "companion MD", 1168, 934, CYAN)
    d.flow("M1689,862 L1689,938 Q1689,948 1679,948 L339,948 Q329,948 329,958 L329,990", "rendered DOM", 1480, 948, VIOLET)

    # Stage 4 flows
    d.flow("M592,1050 L666,1050", "raw MD", 629, 1022, CYAN)
    d.flow("M1206,1050 L1280,1050", "safe MD", 1243, 1022, EMERALD)

    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 05 — Declarative YAML Adapter Pipeline (491 Pure-Data Adapters)
# ─────────────────────────────────────────────────────────────────────────────
def build_05() -> str:
    d = Diagram(
        1860,
        960,
        "05 · Declarative YAML Adapter Pipeline (491 Pure-Data Adapters)",
        "Zero executable code in YAML — compiled once into compiled.json.gz, lazily decoded via 64-entry LRU, and executed in bounded linear time",
        "491 ADAPTERS · 397 WORKED LIVE",
        "End-to-end build-time and runtime pipeline showing how 491 declarative adapter.yaml definitions compile into embedded compiled.json.gz and execute safely inside the 3-stage DSL v2 engine.",
        legend=[
            (AMBER, "Build & CI Regen"),
            (VIOLET, "Lazy Screen & Decode"),
            (CYAN, "DSL v2 3-Stage Engine"),
            (CORAL, "Safety Caps & Rejections"),
            (EMERALD, "Sanitized Output"),
        ],
    )

    d.zone(38, 140, 560, 690, "Build / Regen Time  (scripts/generate.sh)", AMBER, "code")
    d.zone(656, 140, 530, 690, "Runtime Match & Lazy Decode", VIOLET, "zap")
    d.zone(1244, 140, 578, 690, "3-Stage Bounded DSL v2 Engine", CYAN, "layers")

    d.card(68, 194, 500, 128, "491 adapter.yaml + Fixtures", ["One directory per site or platform", "(commerce, dev, gov, jobs, finance, health).", "YAML rejects anchors, aliases & tags."], AMBER, "file-code", "internal/extract/adapters/*/*/adapter.yaml")
    d.card(68, 378, 500, 134, "Compiler & Schema Validator", ["Verifies JSON Schema agreement, route", "order, regex bounds & golden fixtures.", "CI blocks PRs that drift generated files."], AMBER, "check", "compile-adapters.mjs · internal/adaptercompile", emphasis=True)
    d.card(68, 568, 500, 128, "Embedded Compiled Bundle", ["Gzipped JSON embedded directly into Go", "binary and WASI reactor — zero runtime", "filesystem reads or network downloads."], VIOLET, "archive", "internal/extract/manifests/compiled.json.gz", emphasis=True)
    d.note(68, 742, 500, "2026-12-25 sweep: 397 work · 46 key · 25 blocked · 11 robots · 12 broken", EMERALD, "check")

    d.card(686, 194, 470, 134, "Host & Path Router", ["Exact site routes checked first; generic", "universalEngine platforms (Shopify,", "Discourse, MediaWiki) run only if needed."], VIOLET, "radar", "ResolveDeclarativeTwin")
    d.card(686, 384, 470, 134, "64 KiB Fast Probe Screen", ["Runs probeContains / requireAnyProbe", "inside first 64 KiB BEFORE decoding", "heavy specs or parsing full DOM."], CORAL, "filter", "internal/extract/dsl/lazy_screen.go", emphasis=True)
    d.card(686, 574, 470, 134, "64-Entry Lazy LRU Decoder", ["Specs stay raw JSON until first hit.", "Capped at 64 decoded specs to protect", "Cloudflare's 128 MiB Worker isolate."], VIOLET, "database", "internal/extract/dsl/lazy.go", emphasis=True)
    d.note(686, 742, 470, "Negative shells & 404/error bodies rejected before emit", CORAL, "stop")

    d.card(1274, 184, 518, 132, "Stage 1 · Bounded Source Readers", ["Streaming JSON, HTML DOM, 512 KiB max", "hydration JSON, XML/RSS, CSV/TSV & text.", "Single-pass linear scans only."], CYAN, "archive", "dsl/emitter.go · dsl/json_stream.go")
    d.card(1274, 368, 518, 132, "Stage 2 · Ops, Variants & Fallback", ["Variable extraction, collections, regex", "steps, variants[].when dispatch &", "fallback branch (e.g. oversized hydration)."], CYAN, "git-branch", "dsl/defaults.go · dsl/emitter.go", emphasis=True)
    d.card(1274, 552, 518, 146, "Stage 3 · Sanitized Emitter", ["Unconditionally runs sanitizer hooks", "on every emitted title, bullet, table,", "Markdown body, link & JSON record."], EMERALD, "check", "sanitizeEmittedDocument", emphasis=True)
    d.note(1274, 742, 518, "Adapters receive URL + text only — zero secrets or net clients", CORAL, "shield")

    d.flow("M318,322 L318,378", "validate", 364, 350, AMBER)
    d.flow("M318,512 L318,568", "embed gzip", 374, 540, VIOLET)
    d.flow("M568,632 L624,632 Q636,632 636,620 L636,274 Q636,262 648,262 L686,262", "load manifest index", 627, 452, VIOLET)
    d.flow("M921,328 L921,384", "candidate", 974, 356, VIOLET)
    d.flow("M921,518 L921,574", "screen pass", 978, 546, CORAL)
    d.flow("M1156,641 L1212,641 Q1224,641 1224,629 L1224,262 Q1224,250 1236,250 L1274,250", "decoded Spec", 1215, 444, CYAN)
    d.flow("M1533,316 L1533,368", "parsed tree", 1590, 342, CYAN)
    d.flow("M1533,500 L1533,552", "vars + rows", 1590, 526, EMERALD)

    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 06 — Sandboxed Chromium & OS Privilege-Drop Confinement
# ─────────────────────────────────────────────────────────────────────────────
def build_06() -> str:
    d = Diagram(
        1880,
        1120,
        "06 · Sandboxed Chromium & OS Privilege-Drop Confinement",
        "Untrusted JavaScript and browser sub-requests never inherit hub secrets, TCP debug ports, or direct access to private networks",
        "FAIL-CLOSED SANDBOX · UID 65532",
        "Defense-in-depth confinement diagram for Linux/Docker/HAOS worker nodes showing root-to-65532 privilege drop, seccomp-sandboxed Chromium over stdio pipes, pre-script challenge aborts, and the loopback CONNECT proxy.",
        legend=[
            (AMBER, "Startup & Secret Lockdown"),
            (CORAL, "Hard Security Boundary"),
            (VIOLET, "Headless Chromium Process"),
            (CYAN, "Loopback CONNECT Proxy"),
            (EMERALD, "Allowed Public Egress"),
        ],
    )

    d.zone(38, 136, 486, 836, "1 · OS Startup & UID Isolation", AMBER, "lock")
    d.zone(586, 136, 620, 836, "2 · Headless Chromium Sandbox", CORAL, "browser")
    d.zone(1268, 136, 574, 836, "3 · Network Confinement & Egress", CYAN, "shield")

    # Zone 1 — taller cards so every line + chip sits with clean padding
    d.card(66, 188, 430, 140, "Root Startup (Only If Needed)", ["Starts UID 0 strictly to read HAOS", "/data/options.json or bind hub port.", "Drops before touching any webpage."], AMBER, "key", "cmd/edgefetch/main.go")
    d.card(66, 378, 430, 140, "Secret File Lockdown", ["Locks /data to 0700 0:0 and options", "to 0600 0:0 so the unprivileged worker", "cannot read tokens after dropping UID."], CORAL, "lock", "internal/priv/priv_linux.go", emphasis=True)
    d.card(66, 568, 430, 160, "Irreversible Privilege Drop", ["1. PR_SET_NO_NEW_PRIVS = 1", "2. setgid / setuid → 65532:65532", "3. PR_SET_DUMPABLE = 0 (last!)", "Proves /proc/self/environ unreadable."], CORAL, "shield", "internal/priv/priv_linux.go", emphasis=True)
    d.card(66, 782, 430, 144, "All-in-One Container Split", ["Hub runs as UID 1000 holding /data.", "Spawns worker via env -i as UID 65532.", "Worker never sees hub API keys."], AMBER, "server", "scripts/all-in-one-entrypoint.sh")

    # Zone 2
    d.card(616, 188, 560, 142, "Allowlisted Env & Stdio CDP Pipes", ["Child env built from tiny allowlist (zero tokens).", "DevTools runs over inherited pipes — zero", "localhost TCP debugging port to hijack."], VIOLET, "terminal", "internal/browser/browser_process.go")
    d.card(616, 382, 560, 142, "OS Namespace + Seccomp Sandbox", ["Linux user/PID/net namespaces enforced via", "deploy/seccomp/chromium-sandbox.json.", "Fail-closed if blocked (no silent fallback)."], CORAL, "shield", "EDGEFETCH_REQUIRE_BROWSER_SANDBOX=1", emphasis=True)
    d.card(616, 576, 560, 142, "Pre-Script Challenge & Tracker Guards", ["challenge_guard.go aborts Turnstile/WAF at", "response stage before script executes.", "EasyPrivacy list aborts tracking subresources."], CORAL, "stop", "challenge_guard.go · trackerlist", emphasis=True)
    d.card(616, 770, 560, 142, "Zero Direct Network Flags", ["Disables DNS prefetch, QUIC/HTTP3, unproxied", "WebRTC & loopback proxy bypass list.", "Closes every side-channel around proxy."], VIOLET, "eye-off", "internal/browser/browser_choice.go")

    # Zone 3
    d.card(1298, 188, 514, 148, "Loopback 127.0.0.1 CONNECT Proxy", ["Every navigation, XHR, script, font & image", "request terminates here inside the Go node.", "Also re-checks robots.txt on interact clicks."], CYAN, "network", "internal/browser/proxy.go", emphasis=True)
    d.card(1298, 390, 514, 160, "Post-DNS Peer Policy Gate", ["crawl.PublicHTTPS + net.Dialer.Control", "blocks loopback, RFC 1918, CGNAT/Tailscale,", "cloud metadata (169.254.169.254), NAT64,", "6to4, Teredo & the node's own Hub."], CORAL, "shield", "politeness.RejectNonPublicPeer", emphasis=True)
    d.card(1298, 604, 514, 140, "Public Internet Only", ["Only verified public unicast IPv4/IPv6 peers", "receive outbound TCP/TLS connections.", "16 MiB DOM cap protects shared CDP pipe."], EMERALD, "globe", "2000::/3 IPv6 allowlist")
    d.card(1298, 798, 514, 134, "Post-Navigation Re-Check", ["Client-side redirects re-checked against", "PublicHTTPS & robots.txt; custom-header", "browser restarts once idle."], AMBER, "clock", "action_navigation.go")

    d.flow("M281,328 L281,378", "config read", 340, 353, AMBER)
    d.flow("M281,518 L281,568", "0600 locked", 340, 543, CORAL)
    d.flow("M281,782 L281,728", "env -i spawn", 340, 755, AMBER)

    d.flow("M496,648 L544,648 Q556,648 556,636 L556,271 Q556,259 568,259 L616,259", "UID 65532 launches", 554, 452, CORAL)

    d.flow("M896,330 L896,382", "inherited pipes", 964, 356, VIOLET)
    d.flow("M896,524 L896,576", "confined render", 964, 550, CORAL)
    d.flow("M896,718 L896,770", "forced proxy", 956, 744, VIOLET)

    d.flow("M1176,841 L1226,841 Q1238,841 1238,829 L1238,274 Q1238,262 1250,262 L1298,262", "all browser egress", 1236, 550, CYAN)

    d.flow("M1555,336 L1555,390", "resolve + inspect", 1630, 363, CYAN)
    d.flow("M1555,550 L1555,604", "public IP only", 1620, 577, EMERALD)
    d.flow("M1555,798 L1555,744", "re-verify final URL", 1636, 771, AMBER)

    d.note(38, 1002, 1804, "Verified in CI on every PR: AppArmor enforce, UID 65532, /data unreadable, and Chromium rendered with seccomp sandbox ON (zero --no-sandbox).", EMERALD, "check")
    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 07 — Storage, Tenant Isolation & Vault AAD Cryptography
# ─────────────────────────────────────────────────────────────────────────────
def build_07() -> str:
    d = Diagram(
        1900,
        1120,
        "07 · Storage, Tenant Isolation & Vault AAD Cryptography",
        "Strict namespace partitioning between public and private caller data, SHA-256 verification gates, and row-bound AES-GCM encryption",
        "TENANT ISOLATION · AAD CRYPTO",
        "Shows how both the Cloudflare Hub (R2, D1, Workflows) and the pure-Go Hub (file store + BM25) enforce callerinput.IsPrivate namespace separation, SHA-256 verified_at gating, and AAD-bound vault encryption.",
        legend=[
            (AMBER, "Principal"),
            (EMERALD, "Public Shared"),
            (ROSE, "Private / Vault"),
            (ORANGE, "Cloudflare Store"),
            (CYAN, "Pure-Go Disk"),
            (CORAL, "Tamper Gate"),
        ],
    )

    d.zone(38, 134, 480, 824, "Caller Identity & Isolation Gate", AMBER, "users")
    d.zone(584, 134, 626, 486, "Cloudflare Hub Storage  (R2 + D1 + WF)", ORANGE, "cloud")
    d.zone(584, 656, 626, 302, "Self-Hosted Go Hub Storage  (No SQLite)", CYAN, "server")
    d.zone(1284, 134, 578, 824, "Integrity Gates & Vault Cryptography", ROSE, "lock")

    # Zone 1
    d.card(66, 186, 424, 138, "Caller Authentication", ["Static CALLER_TOKEN, scoped named", "caller keys (hashed at rest), or", "OAuth 2.1 + PKCE rotating refresh tokens."], AMBER, "key", "hub/src/oauth.ts · internal/hub/hubauth")
    d.card(66, 378, 424, 158, "Single Isolation Decision", ["callerinput.IsPrivate forces private", "mode whenever caller headers, cookies,", "API keys, MCP servers, or a non-owner", "user is present — even if asked public."], CORAL, "eye-off", "internal/callerinput/callerinput.go", emphasis=True)
    d.card(66, 600, 424, 138, "Public Namespace", ["Shared cache & artifacts keyed under", "raw/ and tmp/. Content-addressed by", "SHA-256 + SCRAPE_PIPELINE_VERSION."], EMERALD, "globe", "internal/storagekeys")
    d.card(66, 792, 424, 138, "Private Tenant Namespace", ["Keyed strictly under private/<userId>/.", "Cross-tenant reads return identical", "404 as missing — zero existence leak."], ROSE, "lock", "private/<userId>/", emphasis=True)

    # Zone 2 — increased D1 card height to 142px so 3 lines + chip breathe cleanly
    d.card(614, 182, 566, 114, "R2 ARTIFACTS Bucket", ["Gzipped response bodies, derived md:<sha256>,", "and chunked 1 MiB artifact-sets-v1 blocks."], ORANGE, "archive", "hub/src/storage.ts · artifact-set.ts")
    d.card(614, 326, 274, 140, "D1 META Database", ["fetch_cache, verified_at,", "users, OAuth, caller_keys,", "encrypted vault & overrides."], ORANGE, "database", "hub/src/d1-schema.ts")
    d.card(906, 326, 274, 140, "D1 SEARCH (FTS5)", ["Quoted-word MATCH only;", "atomic single-batch replace", "keeps triggers consistent."], ORANGE, "search", "hub/src/search-store.ts")
    d.card(614, 494, 566, 108, "Cloudflare Durable Workflows", ["Background CrawlWorkflow & IngestWorkflow", "persist multi-step progress across restarts."], ORANGE, "clock", "hub/src/crawl-job.ts · ingest.ts")

    # Zone 3 — increased card heights to 116px
    d.card(614, 704, 566, 112, "Pure-Go Data Directory", ["Content-addressed files + artifact-sets-v1", "blocks stored on disk under EDGEFETCH_DATA_DIR."], CYAN, "archive", "internal/hub/hubstore")
    d.card(614, 830, 566, 112, "Embedded BM25 Full-Text Index", ["Same paging & search lookup path so private", "404 behavior cannot differ between operations."], CYAN, "search", "internal/artifactpage · artifactsearch")

    # Zone 4
    d.card(1314, 186, 518, 158, "Node Upload SHA-256 Gate", ["Worker treats claimed hashes as untrusted.", "Decompresses & hashes bytes itself before", "setting verified_at in D1. Wrong claims", "never delete another caller's blob."], CORAL, "shield", "hub/src/artifact-upload.ts", emphasis=True)
    d.card(1314, 396, 518, 144, "Artifact Set Index Validation", ["Accepts set:<index> ONLY if every listed", "1 MiB block was uploaded by the same", "jobId/jobNonce with matching totals."], CORAL, "check", "internal/artifactset")
    d.card(1314, 592, 518, 160, "AAD-Bound AES-GCM Vault", ["Envelope binds ciphertext to AAD:", "(userId, rowId, origin or secretName).", "Transplanting a ciphertext to another row", "or tenant fails decryption immediately."], ROSE, "lock", "internal/mcpfed/vault_envelope.go", emphasis=True)
    d.card(1314, 800, 518, 130, "Activity Log Query Redaction", ["Strips URL query strings before writing", "activity logs or fetch history so tokens", "in URLs never leak to dashboards."], AMBER, "eye-off", "hub/src/activity-log.ts")

    # Flows Zone 1
    d.flow("M278,324 L278,378", "principal", 330, 351, AMBER)
    d.flow("M166,536 L166,600", "public", 130, 568, EMERALD)
    d.flow("M388,536 L388,792", "private (forced)", 444, 654, ROSE)

    # Zone 1 -> Zone 2 & 3
    d.flow("M490,669 L542,669 Q554,669 554,657 L554,251 Q554,239 566,239 L614,239", "raw/ · tmp/", 554, 444, EMERALD)
    d.flow("M490,861 L538,861 Q550,861 550,849 L550,772 Q550,760 562,760 L614,760", "private/<uid>/", 554, 808, ROSE)

    # Zone 2 internals
    d.flow("M751,296 L751,326", "meta", 786, 311, ORANGE)
    d.flow("M1043,296 L1043,326", "index", 1080, 311, ORANGE)
    d.flow("M751,466 L751,494", "state", 788, 480, ORANGE)

    # Zone 2 -> Zone 4 (routed cleanly outside D1 SEARCH box!)
    d.flow("M1180,239 L1314,239", "verify bytes", 1247, 212, CORAL, bidi=True)
    d.flow("M1180,270 L1224,270 Q1234,270 1234,280 L1234,458 Q1234,468 1244,468 L1314,468", "block check", 1244, 376, CORAL)
    d.flow("M751,466 L751,478 L1226,478 Q1238,478 1238,490 L1238,660 Q1238,672 1250,672 L1314,672", "encrypted rows", 1246, 580, ROSE, bidi=True)
    d.flow("M1180,886 L1246,886 Q1256,886 1256,876 L1256,865 L1314,865", "strip query", 1247, 836, AMBER)

    d.note(38, 988, 1824, "Core invariant: VAULT_MASTER_KEY and CALLER_TOKEN can never be overridden via /admin secret overrides.", ROSE, "shield")
    return d.render()


BUILDERS = [
    ("01-targets-wasm-boundary.svg", build_01),
    ("02-package-layers.svg", build_02),
    ("03-hub-node-relay-dispatch.svg", build_03),
    ("04-scrape-decision-pipeline.svg", build_04),
    ("05-declarative-adapter-engine.svg", build_05),
    ("06-chromium-privilege-confinement.svg", build_06),
    ("07-storage-tenant-vault.svg", build_07),
]


def main() -> None:
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    for filename, fn in BUILDERS:
        svg = fn()
        out = OUT_DIR / filename
        out.write_text(svg, encoding="utf-8", newline="\n")
        print(f"wrote {out.relative_to(OUT_DIR.parent.parent.parent)} ({len(svg):,} bytes)")


if __name__ == "__main__":
    main()
