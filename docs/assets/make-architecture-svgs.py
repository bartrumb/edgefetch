#!/usr/bin/env python3
"""Generate 7 animated, pure-vector, GitHub-safe architectural SVGs in docs/assets/arch/.

Visual standard:
  - Web-native 1440px canvas width so inline rendering on docs pages (~1180-1280px) stays near 1:1 scale.
  - Zero <filter> / <feDropShadow> tags anywhere: card elevation uses pure-vector offset shadow rects so
    browsers never rasterize <text> glyphs into low-res filter bitmaps.
  - Color-coded zones (rx=18) with tinted fills, accent borders, and icon badge headers.
  - Every component box renders: vector icon badge + bold name + crisp high-contrast description + monospace
    code chip (card height is automatically validated against text + chip height so nothing can overlap).
  - Every wire renders: soft halo + CSS-animated directional dashed line + filled arrowhead + SMIL traveling
    signal packet + collision-free pill label.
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

FONT_SANS = "'Schibsted Grotesk','Segoe UI Variable Display','Segoe UI',system-ui,-apple-system,sans-serif"
FONT_MONO = "'IBM Plex Mono',ui-monospace,SFMono-Regular,Menlo,Consolas,monospace"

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
    k = 0.62 if mono else (0.57 if bold else 0.52)
    return len(text) * font_size * k


def icon_svg(name: str, cx: float, cy: float, size: float, color: str, stroke_w: float = 2.0) -> str:
    s = size / 24.0
    tx = round(cx - size / 2.0, 1)
    ty = round(cy - size / 2.0, 1)
    path = ICONS[name]
    return (
        f'<g transform="translate({tx} {ty}) scale({s:.3f})" '
        f'fill="none" stroke="{color}" stroke-width="{stroke_w:.2f}" '
        f'stroke-linecap="round" stroke-linejoin="round">{path}</g>'
    )


def approx_path_len(d: str) -> float:
    pts = [float(x) for x in re.findall(r"-?\d+(?:\.\d+)?", d)]
    if len(pts) < 4:
        return 180.0
    total = 0.0
    for i in range(0, len(pts) - 3, 2):
        total += math.hypot(pts[i + 2] - pts[i], pts[i + 3] - pts[i + 1])
    return max(80.0, total)


class Diagram:
    def __init__(
        self,
        width: int,
        height: int,
        title: str,
        subtitle: str,
        badge: str,
        desc: str,
        legend: Sequence[tuple[str, str]] = (),
    ):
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

    def zone(
        self,
        x: float,
        y: float,
        w: float,
        h: float,
        title: str,
        color: str,
        icon: str = "layers",
        dashed: bool = False,
    ) -> None:
        r, g, b = hex_to_rgb(color)
        dash = ' stroke-dasharray="7 6"' if dashed else ""
        pill_w = min(w - 32, est_width(title, 13.5, bold=True) + 52)
        self._zones.append(
            f'<g class="zone">'
            f'<rect x="{x:.0f}" y="{y:.0f}" width="{w:.0f}" height="{h:.0f}" rx="18" '
            f'fill="rgba({r},{g},{b},0.055)" stroke="{color}" stroke-opacity="0.48" stroke-width="1.6"{dash}/>'
            f'<rect x="{x + 16:.0f}" y="{y - 16:.0f}" width="{pill_w:.0f}" height="32" rx="16" '
            f'fill="#0B111A" stroke="{color}" stroke-opacity="0.88" stroke-width="1.5"/>'
            f'{icon_svg(icon, x + 34, y, 16, color, 2.0)}'
            f'<text x="{x + 50:.0f}" y="{y + 5:.0f}" font-family="{FONT_SANS}" font-size="13.5" font-weight="700" '
            f'fill="{color}">{esc(title)}</text>'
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
        title_size: float = 16.0,
        body_size: float = 13.0,
        emphasis: bool = False,
    ) -> None:
        r, g, b = hex_to_rgb(color)
        sw = 2.0 if emphasis else 1.4
        so = 0.88 if emphasis else 0.52
        bg = f"rgba({r},{g},{b},0.11)" if emphasis else "#111C2D"
        bar_w = max(24, w - 32)

        # Strict vertical budget check so text never touches the chip or bottom border.
        chip_h = 24 if chip else 0
        chip_bottom_pad = 9 if chip else 0
        top_pad = 28 if h >= 96 else (25 if h >= 72 else 22)
        line_step = 17.0 if h >= 104 else 15.5
        last_baseline = top_pad + len(lines) * line_step
        max_allowed = h - (chip_h + chip_bottom_pad + 10 if chip else 8)
        if lines and last_baseline > max_allowed:
            line_step = max(14.0, (max_allowed - top_pad) / max(1, len(lines)))
            last_baseline = top_pad + len(lines) * line_step
            if last_baseline > max_allowed + 2:
                raise ValueError(
                    f"Card '{title}' too short ({h}px) for {len(lines)} lines + chip='{chip}' "
                    f"(need ~{last_baseline + chip_h + chip_bottom_pad + 10:.0f}px)"
                )

        ib_size = 38 if h >= 92 else 34
        ib_x = x + 12
        ib_y = y + (14 if h >= 92 else round((h - ib_size) / 2.0))

        # Pure-vector offset shadow rect (ZERO <filter> rasterization!).
        parts = [
            f'<g class="card" aria-label="{esc(title)}">',
            f'<rect x="{x:.0f}" y="{y + 5:.0f}" width="{w:.0f}" height="{h:.0f}" rx="13" fill="#020617" fill-opacity="0.52"/>',
            f'<rect x="{x:.0f}" y="{y:.0f}" width="{w:.0f}" height="{h:.0f}" rx="13" '
            f'fill="{bg}" stroke="{color}" stroke-opacity="{so}" stroke-width="{sw}"/>',
            f'<rect x="{x + 16:.0f}" y="{y:.0f}" width="{bar_w:.0f}" height="2.5" rx="1.2" '
            f'fill="{color}" fill-opacity="{0.9 if emphasis else 0.55}"/>',
            f'<rect x="{ib_x:.0f}" y="{ib_y:.0f}" width="{ib_size}" height="{ib_size}" rx="9" '
            f'fill="rgba({r},{g},{b},0.16)" stroke="{color}" stroke-opacity="0.55" stroke-width="1.3"/>',
            icon_svg(icon, ib_x + ib_size / 2.0, ib_y + ib_size / 2.0, 20 if ib_size == 38 else 18, color, 2.0),
        ]

        tx = ib_x + ib_size + 11
        avail_w = (x + w - 12) - tx
        ts = title_size
        if est_width(title, ts, bold=True) > avail_w:
            ts = max(13.0, ts * avail_w / est_width(title, ts, bold=True))

        ty = y + top_pad
        parts.append(
            f'<text x="{tx:.0f}" y="{ty:.0f}" font-family="{FONT_SANS}" font-size="{ts:.1f}" '
            f'font-weight="700" fill="#F8FAFC">{esc(title)}</text>'
        )

        bs = body_size
        for ln in lines:
            if est_width(ln, bs) > avail_w:
                bs = min(bs, max(11.5, body_size * avail_w / est_width(ln, body_size)))
        line_y = ty + line_step + 2
        for ln in lines:
            parts.append(
                f'<text x="{tx:.0f}" y="{line_y:.0f}" font-family="{FONT_SANS}" font-size="{bs:.1f}" '
                f'font-weight="500" fill="#CBD5E1">{esc(ln)}</text>'
            )
            line_y += line_step

        if chip:
            chip_y = y + h - chip_h - chip_bottom_pad
            chip_x = x + 12
            max_chip_w = w - 24
            cs = 11.8
            if est_width(chip, cs, mono=True) + 18 > max_chip_w:
                cs = max(10.0, cs * (max_chip_w - 18) / est_width(chip, cs, mono=True))
            chip_w = min(max_chip_w, est_width(chip, cs, mono=True) + 18)
            parts.append(
                f'<rect x="{chip_x:.0f}" y="{chip_y:.0f}" width="{chip_w:.0f}" height="{chip_h}" rx="6" '
                f'fill="#070D16" stroke="{color}" stroke-opacity="0.42" stroke-width="1.1"/>'
            )
            parts.append(
                f'<text x="{chip_x + 9:.0f}" y="{chip_y + 16:.0f}" font-family="{FONT_MONO}" font-size="{cs:.1f}" '
                f'font-weight="600" fill="{color}">{esc(chip)}</text>'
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
        pill_align: str = "middle",
        stroke_w: float = 2.4,
    ) -> None:
        self._pidx += 1
        pid = f"p{self._pidx}"
        self._defs.append(f'<path id="{pid}" d="{d}"/>')
        cid = color.lstrip("#").upper()
        marker_end = f' marker-end="url(#arr-{cid})"'
        marker_start = f' marker-start="url(#arr-{cid})"' if bidi else ""
        if dur is None:
            length = approx_path_len(d)
            dur = round(max(1.8, min(5.0, length / 140.0)), 2)
        if begin is None:
            begin = -round((self._pidx * 0.43) % dur, 2)

        dash = "7 7" if dashed_slow else "10 7"
        cls = "flow-line slow" if dashed_slow else "flow-line"
        self._flows.append(
            f'<g>'
            f'<path d="{d}" fill="none" stroke="{color}" stroke-opacity="0.16" stroke-width="{stroke_w + 4.2:.1f}" stroke-linecap="round" stroke-linejoin="round"/>'
            f'<path d="{d}" fill="none" stroke="{color}" stroke-width="{stroke_w:.1f}" stroke-dasharray="{dash}" stroke-linecap="round" stroke-linejoin="round" class="{cls}"{marker_start}{marker_end}/>'
            f'</g>'
        )

        self._packets.append(
            f'<circle class="packet" r="4.5" fill="#FFFFFF" stroke="{color}" stroke-width="2.2">'
            f'<animateMotion dur="{dur:.2f}s" begin="{begin:.2f}s" repeatCount="indefinite" calcMode="linear">'
            f'<mpath href="#{pid}"/></animateMotion></circle>'
        )
        if bidi:
            self._packets.append(
                f'<circle class="packet" r="4.0" fill="{color}" stroke="#FFFFFF" stroke-width="1.6">'
                f'<animateMotion dur="{dur:.2f}s" begin="{begin - dur * 0.5:.2f}s" repeatCount="indefinite" calcMode="linear" keyPoints="1;0" keyTimes="0;1">'
                f'<mpath href="#{pid}"/></animateMotion></circle>'
            )

        if label:
            pw = est_width(label, 11.8, bold=True) + 18
            ph = 24
            if pill_align == "left":
                px = lx
            elif pill_align == "right":
                px = lx - pw
            else:
                px = lx - pw / 2.0
            py = ly - ph / 2.0
            tx = px + pw / 2.0
            self._labels.append(
                f'<g class="edge-label">'
                f'<rect x="{px:.0f}" y="{py:.0f}" width="{pw:.0f}" height="{ph}" rx="7" '
                f'fill="#0B111A" fill-opacity="0.97" stroke="{color}" stroke-opacity="0.82" stroke-width="1.3"/>'
                f'<text x="{tx:.0f}" y="{py + 16:.0f}" text-anchor="middle" font-family="{FONT_SANS}" font-size="11.8" font-weight="700" fill="{color}">{esc(label)}</text>'
                f'</g>'
            )

    def note(self, x: float, y: float, w: float, text: str, color: str = SLATE, icon: str = "check") -> None:
        r, g, b = hex_to_rgb(color)
        fs = 12.6
        avail = w - 48
        if est_width(text, fs) > avail:
            fs = max(11.0, fs * avail / est_width(text, fs))
        self._notes.append(
            f'<g>'
            f'<rect x="{x:.0f}" y="{y:.0f}" width="{w:.0f}" height="36" rx="10" '
            f'fill="rgba({r},{g},{b},0.09)" stroke="{color}" stroke-opacity="0.45" stroke-width="1.2"/>'
            f'{icon_svg(icon, x + 20, y + 18, 16, color, 2.0)}'
            f'<text x="{x + 36:.0f}" y="{y + 23:.0f}" font-family="{FONT_SANS}" font-size="{fs:.1f}" font-weight="600" fill="#E2E8F0">{esc(text)}</text>'
            f'</g>'
        )

    def render(self) -> str:
        markers = "".join(
            f'<marker id="arr-{c.lstrip("#").upper()}" viewBox="0 0 12 12" refX="10" refY="6" '
            f'markerWidth="10" markerHeight="10" markerUnits="userSpaceOnUse" orient="auto-start-reverse">'
            f'<path d="M 1 1.5 L 11 6 L 1 10.5 L 3.2 6 z" fill="{c}"/></marker>'
            for c in PALETTE
        )
        badge_w = est_width(self.badge, 11.5, bold=True, mono=True) + 26
        bx = self.w - 28 - badge_w

        legend_xml = ""
        if self.legend:
            lx = 32.0
            ly = self.h - 22.0
            items = []
            for color, label in self.legend:
                items.append(f'<circle cx="{lx:.0f}" cy="{ly - 4:.0f}" r="4.5" fill="{color}"/>')
                items.append(
                    f'<line x1="{lx + 9:.0f}" y1="{ly - 4:.0f}" x2="{lx + 26:.0f}" y2="{ly - 4:.0f}" '
                    f'stroke="{color}" stroke-width="2.2" stroke-dasharray="5 4" class="flow-line"/>'
                )
                items.append(
                    f'<text x="{lx + 33:.0f}" y="{ly:.0f}" font-family="{FONT_SANS}" font-size="12" font-weight="600" fill="#CBD5E1">{esc(label)}</text>'
                )
                lx += 33 + est_width(label, 12.0, bold=True) + 18
            right_note = "Animated flow = direction"
            if lx + est_width(right_note, 11.2, mono=True) + 40 < self.w:
                right_xml = (
                    f'<text x="{self.w - 28}" y="{ly:.0f}" text-anchor="end" font-family="{FONT_MONO}" '
                    f'font-size="11.2" fill="#94A3B8">{esc(right_note)}</text>'
                )
            else:
                right_xml = ""
            legend_xml = (
                f'<line x1="28" y1="{self.h - 46}" x2="{self.w - 28}" y2="{self.h - 46}" stroke="#1E2C40" stroke-width="1"/>'
                + "".join(items)
                + right_xml
            )

        return f'''<svg xmlns="http://www.w3.org/2000/svg" width="{self.w}" height="{self.h}" viewBox="0 0 {self.w} {self.h}" text-rendering="geometricPrecision" shape-rendering="geometricPrecision" role="img" aria-labelledby="title desc">
  <title id="title">{esc(self.title)}</title>
  <desc id="desc">{esc(self.desc)}</desc>
  <defs>
    <pattern id="dotgrid" width="32" height="32" patternUnits="userSpaceOnUse">
      <circle cx="1.5" cy="1.5" r="1.1" fill="#233247" opacity="0.52"/>
    </pattern>
    <linearGradient id="headerGlow" x1="0%" y1="0%" x2="100%" y2="0%">
      <stop offset="0%" stop-color="#38BDF8" stop-opacity="0.16"/>
      <stop offset="50%" stop-color="#A78BFA" stop-opacity="0.08"/>
      <stop offset="100%" stop-color="#34D399" stop-opacity="0.13"/>
    </linearGradient>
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

  <rect width="{self.w}" height="{self.h}" rx="14" fill="#0B111A"/>
  <rect x="1" y="1" width="{self.w - 2}" height="{self.h - 2}" rx="14" fill="url(#dotgrid)" stroke="#233247" stroke-width="1.5"/>
  <rect x="1" y="1" width="{self.w - 2}" height="86" rx="14" fill="url(#headerGlow)"/>
  <line x1="28" y1="86" x2="{self.w - 28}" y2="86" stroke="#1E2C40" stroke-width="1.2"/>

  <text x="28" y="42" font-family="{FONT_SANS}" font-size="24" font-weight="800" fill="#F8FAFC" letter-spacing="-0.3">{esc(self.title)}</text>
  <text x="28" y="68" font-family="{FONT_SANS}" font-size="14" font-weight="500" fill="#CBD5E1">{esc(self.subtitle)}</text>

  <rect x="{bx:.0f}" y="26" width="{badge_w:.0f}" height="34" rx="17" fill="#0F1C2E" stroke="#38BDF8" stroke-opacity="0.65" stroke-width="1.4"/>
  <text x="{bx + badge_w / 2:.0f}" y="47" text-anchor="middle" font-family="{FONT_MONO}" font-size="11.5" font-weight="700" fill="#7DD3FC">{esc(self.badge)}</text>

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
# 01 — Build Targets, Runtime Modes & WASI Boundary (1440 x 1080)
# ─────────────────────────────────────────────────────────────────────────────
def build_01() -> str:
    d = Diagram(
        1440,
        1080,
        "01 · Build Targets, Runtime Modes & WASI Boundary",
        "One Go core (only coder/websocket outside stdlib) compiled to both the native binary and Cloudflare's WASI reactor",
        "SHARED CORE · ZERO DRIFT",
        "Shows how cmd/edgefetch native modes and cmd/edgefetch-wasm share one Go core across the linear-memory WASI bridge.",
        legend=[
            (AMBER, "Native Modes"),
            (CYAN, "Shared Go Core"),
            (VIOLET, "WASI RPC"),
            (ORANGE, "Cloudflare"),
            (EMERALD, "Outbound WSS"),
            (ROSE, "WebCrypto"),
        ],
    )

    d.zone(28, 126, 404, 796, "Native Static Binary (CGO_ENABLED=0)", AMBER, "terminal")
    d.card(48, 166, 364, 112, "CLI Mode", ["One-shot scraper, doctor, init,", "and adapter-where diagnostics."], AMBER, "terminal", "cmd/edgefetch/cli.go")
    d.card(48, 290, 364, 112, "Stdio MCP Server", ["JSON-RPC on stdout (logs on stderr)", "for Claude, Cursor, Codex, VS Code."], AMBER, "plug", "cmd/edgefetch/mcp_stdio.go")
    d.card(48, 414, 364, 112, "HTTP Fetch Server", ["--mode=server exposing /fetch &", "/healthz with bearer auth."], AMBER, "server", "cmd/edgefetch/main.go")
    d.card(48, 538, 364, 114, "Worker Node (Agent)", ["--mode=agent: zero inbound ports,", "outbound wss:// & Chromium."], EMERALD, "bot", "internal/agent/agent.go", emphasis=True)
    d.card(48, 664, 364, 112, "Self-Hosted Go Hub", ["--mode=hub: /v1/*, /mcp, /admin,", "OAuth 2.1, disk + BM25 store."], CYAN, "globe", "internal/hub/")
    d.card(48, 788, 364, 112, "Native OS & Network", ["Mozilla roots, UID drop, Chromium", "CDP, HTTP/2 & hardened WS."], CORAL, "shield", "fallbackroots · priv · browser · crawl")

    d.zone(520, 126, 400, 796, "Shared Go Core (Native + WASI)", CYAN, "cpu")
    d.card(540, 174, 360, 148, "Extraction & Adapters", ["491 YAML adapters, DSL v2,", "HTML to Markdown, sanitizer,", "RSS/OpenAPI & PDF text."], VIOLET, "file-code", "extract · dsl · docformat · pdftext", emphasis=True)
    d.card(540, 344, 360, 148, "Classification & Policy", ["WAF/CAPTCHA/402 checks,", "public IP allowlist, hub rules,", "and IsPrivate isolation."], CORAL, "shield", "classify · publichost · hubrules", emphasis=True)
    d.card(540, 514, 360, 148, "MCP, Vault & Search", ["20 canonical MCP tools,", "remote schema cleanup, AAD", "vault prep & cursor search."], ROSE, "lock", "mcpfed · mcpserver · artifactsearch")
    d.card(540, 684, 360, 148, "Domain Engines & Keys", ["Research loop, search fusion,", "ATS jobs, company profiles,", "catalogs & tenant keys."], CYAN, "layers", "agentloop · jobs · company · catalog")
    d.note(540, 862, 360, "No crypto/*, net/http, or x509 imports here", CORAL, "eye-off")

    d.zone(1008, 126, 404, 796, "Cloudflare Worker Hub (128 MiB)", ORANGE, "cloud")
    d.card(1028, 166, 364, 114, "TypeScript Edge Gateway", ["Ordered route dispatch, auth,", "admin overrides & rate limits."], ORANGE, "zap", "hub/src/index.ts · routes/", emphasis=True)
    d.card(1028, 308, 364, 114, "Linear-Memory Bridge", ["Singleton WASM, 4 MiB input;", "recycles >64 MiB / >8 MiB out."], VIOLET, "code", "hub/src/wasm-bridge.ts")
    d.card(1028, 450, 364, 126, "WASI Reactor Module", ["48 MiB Go heap limit; exports", "ef_in_ptr / ef_out_ptr RPCs.", "Runs exact same Go core."], VIOLET, "wasm", "cmd/edgefetch-wasm/reactor.go", emphasis=True)
    d.card(1028, 604, 364, 114, "WebCrypto AES-GCM", ["Runs outside WASM (skips 32 MiB", "Go FIPS DRBG). Vault & OAuth."], ROSE, "key", "mcp-vault.ts · oauth.ts")
    d.card(1028, 746, 364, 144, "AgentHubDO + D1 + R2", ["Hibernating WS Durable Object,", "META & SEARCH D1, R2 blobs,", "Crawl & Ingest Workflows."], ORANGE, "database", "agent-hub-do.ts · storage.ts")

    # Flows: Native -> Shared Core (gutter 432..520)
    d.flow("M412,222 L540,222", "direct", 476, 202, AMBER)
    d.flow("M412,346 L468,346 Q478,346 478,356 L478,568 Q478,578 488,578 L540,578", "schemas", 476, 326, AMBER)
    d.flow("M412,470 L458,470 Q468,470 468,460 L468,262 Q468,252 478,252 L540,252", "parse", 476, 448, CYAN)
    d.flow("M412,595 L448,595 Q458,595 458,585 L458,418 Q458,408 468,408 L540,408", "policy", 476, 574, EMERALD)
    d.flow("M412,720 L464,720 Q474,720 474,730 L474,752 Q474,762 484,762 L540,762", "domains", 476, 700, CYAN)
    d.flow("M412,844 C464,844 472,442 540,442", "dial + CA", 476, 824, CORAL, dashed_slow=True)

    # Flows: Cloudflare internals
    d.flow("M1210,280 L1210,308", "RPC", 1252, 294, VIOLET)
    d.flow("M1210,422 L1210,450", "ef_in / out", 1266, 436, VIOLET, bidi=True)
    d.flow("M1028,224 L996,224 Q986,224 986,234 L986,650 Q986,660 996,660 L1028,660", "crypto", 974, 628, ROSE, bidi=True)
    d.flow("M1392,224 L1418,224 Q1426,224 1426,232 L1426,810 Q1426,818 1418,818 L1392,818", "D1/R2", 1378, 590, ORANGE, bidi=True)

    # Flows: WASI -> Shared Core (gutter 920..1008)
    d.flow("M1028,488 L964,488 Q954,488 954,478 L954,256 Q954,246 944,246 L900,246", "same Go", 962, 224, VIOLET)
    d.flow("M1028,506 L948,506 Q938,506 938,496 L938,426 Q938,416 928,416 L900,416", "policy", 962, 396, VIOLET)
    d.flow("M1028,526 L948,526 Q938,526 938,536 L938,578 Q938,588 928,588 L900,588", "AAD prep", 962, 558, ROSE)
    d.flow("M1028,544 L960,544 Q950,544 950,554 L950,748 Q950,758 940,758 L900,758", "domains", 962, 740, CYAN)

    # Bottom outbound WSS bus
    d.flow(
        "M230,652 L230,968 Q230,984 246,984 L1194,984 Q1210,984 1210,968 L1210,890",
        "Outbound-only TLS 1.3 WebSocket (/agent/ws) · Zero inbound ports on nodes",
        720,
        984,
        EMERALD,
        bidi=True,
        dur=4.0,
    )

    d.note(28, 938, 190, "Single static binary", AMBER, "check")
    d.note(1224, 938, 188, "No page fetches here", ORANGE, "shield")
    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 02 — Layered Go Package Map (4 cmd/ + 54 internal/) (1440 x 1540)
# ─────────────────────────────────────────────────────────────────────────────
def build_02() -> str:
    d = Diagram(
        1440,
        1540,
        "02 · Layered Go Package Map (4 cmd/ + 54 internal/)",
        "All 58 Go packages grouped into 7 strict layers — lower layers never import hub or agent orchestration",
        "58 PACKAGES · CI-CHECKED",
        "Dependency map of all 4 cmd/ targets and all 54 internal/ packages verified by TestArchitectureDocCoversAllPackages.",
        legend=[
            (AMBER, "L1 Entrypoints"),
            (ORANGE, "L2 Control Plane"),
            (EMERALD, "L3 Fleet & WS"),
            (CYAN, "L4 Crawl & Net"),
            (CORAL, "L5 Browser"),
            (VIOLET, "L6 Extract"),
            (ROSE, "L7 Workflows & OS"),
        ],
    )

    # L1: 4 cards x 324 (gap 16)
    d.zone(28, 124, 1384, 118, "Layer 1 · Entrypoints & Build Tools (4 cmd/ targets)", AMBER, "terminal")
    d.card(48, 148, 324, 80, "cmd/edgefetch", ["CLI, stdio MCP, server, node & hub."], AMBER, "terminal", title_size=15.0, body_size=12.5)
    d.card(388, 148, 324, 80, "cmd/edgefetch-wasm", ["WASI reactor for Workers & playground."], VIOLET, "wasm", title_size=15.0, body_size=12.5)
    d.card(728, 148, 324, 80, "cmd/adaptercompile", ["YAML validator & manifest compiler."], VIOLET, "file-code", title_size=15.0, body_size=12.5)
    d.card(1068, 148, 324, 80, "cmd/adapterrecord", ["Live fixture capture & redaction."], AMBER, "radar", title_size=15.0, body_size=12.5)

    # L2: 2 rows x 3 cards (w=436, gap=18)
    d.zone(28, 290, 1384, 198, "Layer 2 · Hub Control Plane, Auth & MCP Federation (9 packages)", ORANGE, "server")
    d.card(48, 314, 436, 74, "internal/hub (+ hubauth, hubstore)", ["Go Hub HTTP/MCP, OAuth 2.1, disk & BM25."], ORANGE, "server", title_size=15.0, body_size=12.6)
    d.card(502, 314, 436, 74, "internal/hubrules", ["Shared policies, scopes, limits & admin ops."], ORANGE, "shield", title_size=15.0, body_size=12.6)
    d.card(956, 314, 436, 74, "internal/mcpfed", ["Remote MCP vault, AAD & robots_bypass.go."], ROSE, "lock", title_size=15.0, body_size=12.6)
    d.card(48, 400, 436, 74, "internal/mcpserver", ["MCP JSON-RPC framing & 20 tool schemas."], ORANGE, "plug", title_size=15.0, body_size=12.6)
    d.card(502, 400, 436, 74, "internal/callerinput", ["Single IsPrivate isolation rule for both hubs."], ROSE, "eye-off", title_size=15.0, body_size=12.6)
    d.card(956, 400, 436, 74, "hubpages · hubevent · compat · tenant", ["Status pages, audit log, API shims & tenants."], ORANGE, "users", title_size=14.4, body_size=12.6)

    # L3: 2 rows x 3 cards (w=436)
    d.zone(28, 536, 1384, 198, "Layer 3 · Fleet Scheduling & Wire Transport (6 packages)", EMERALD, "network")
    d.card(48, 560, 436, 74, "internal/agent", ["Outbound worker node, slots.go & relay.go."], EMERALD, "bot", title_size=15.0, body_size=12.6)
    d.card(502, 560, 436, 74, "internal/fleet", ["Health views, capabilities & sticky routing."], EMERALD, "network", title_size=15.0, body_size=12.6)
    d.card(956, 560, 436, 74, "internal/nodecall", ["Job assignment, nonce verify & reply checks."], EMERALD, "zap", title_size=15.0, body_size=12.6)
    d.card(48, 646, 436, 74, "internal/noderequest", ["Scrape envelope shaping from hub to worker."], EMERALD, "code", title_size=15.0, body_size=12.6)
    d.card(502, 646, 436, 74, "internal/ws", ["HTTP/1.1 ALPN, classic TLS & 1 MiB frames."], EMERALD, "globe", title_size=15.0, body_size=12.6)
    d.card(956, 646, 436, 74, "internal/uploadclaim", ["Artifact upload claims & SHA-256 binding."], ROSE, "key", title_size=15.0, body_size=12.6)

    # L4: 2 rows x 3 cards (w=436)
    d.zone(28, 782, 1384, 198, "Layer 4 · Crawl, Politeness & Network Security (11 packages)", CYAN, "globe")
    d.card(48, 806, 436, 74, "internal/crawl", ["HTTP/2 batch crawler, manual redirects, llms.txt."], CYAN, "globe", title_size=15.0, body_size=12.6)
    d.card(502, 806, 436, 74, "internal/politeness", ["Per-host lock, robots.txt & RejectNonPublicPeer."], CORAL, "shield", title_size=15.0, body_size=12.6)
    d.card(956, 806, 436, 74, "internal/publichost", ["2000::/3 IPv6 allowlist & private IP rejection."], CORAL, "lock", title_size=15.0, body_size=12.6)
    d.card(48, 892, 436, 74, "crawljob · fetchtool", ["Multi-page crawl state, fetch_url & fetch_batch."], CYAN, "clock", title_size=15.0, body_size=12.6)
    d.card(502, 892, 436, 74, "socks5 · botauth", ["SSRF-checked SOCKS5 & RFC 9421 bot signing."], CORAL, "key", title_size=15.0, body_size=12.6)
    d.card(956, 892, 436, 74, "fallbackroots · weburl · pathpattern · hostgaps", ["Mozilla roots, URL norm, path match & gaps."], CYAN, "radar", title_size=13.8, body_size=12.5)

    # L5: 1 row x 3 cards (w=436)
    d.zone(28, 1028, 1384, 118, "Layer 5 · Headless Browser Sandbox & Classifiers (3 packages)", CORAL, "browser")
    d.card(48, 1052, 436, 80, "internal/browser", ["Stdio CDP, interact refs, proxy.go & challenge guard."], CORAL, "browser", title_size=15.0, body_size=12.5)
    d.card(502, 1052, 436, 80, "internal/trackerlist", ["EasyPrivacy list to abort trackers during renders."], CORAL, "filter", title_size=15.0, body_size=12.5)
    d.card(956, 1052, 436, 80, "internal/classify", ["WAF, CAPTCHA, 402, thin-JS & failover rules."], CORAL, "stop", title_size=15.0, body_size=12.5)

    # L6: 1 row x 4 cards (w=324)
    d.zone(28, 1194, 1384, 118, "Layer 6 · Declarative Adapters & Extraction (10 packages + dsl)", VIOLET, "file-code")
    d.card(48, 1218, 324, 80, "extract + extract/dsl", ["491 adapters, 64-LRU & DSL v2."], VIOLET, "file-code", title_size=14.8, body_size=12.4)
    d.card(388, 1218, 324, 80, "adaptercompile · pdftext", ["YAML compiler & Go PDF text."], VIOLET, "check", title_size=14.8, body_size=12.4)
    d.card(728, 1218, 324, 80, "docformat · charset · htmlquote", ["Feeds, OpenAPI, ipynb, escaping."], VIOLET, "archive", title_size=14.0, body_size=12.4)
    d.card(1068, 1218, 324, 80, "inlinebody · passages · diff · ingest", ["40 KB cap, BM25 & change diffs."], VIOLET, "search", title_size=13.8, body_size=12.4)

    # L7: 1 row x 4 cards (w=324)
    d.zone(28, 1360, 1384, 118, "Layer 7 · Domain Workflows, Artifacts, OS Priv & OTel (15 packages)", ROSE, "database")
    d.card(48, 1384, 324, 80, "agentloop · websearch · rerank", ["LLM loop, RRF search & Cohere."], ROSE, "search", title_size=14.2, body_size=12.4)
    d.card(388, 1384, 324, 80, "jobs · company · catalog", ["ATS boards, profiles & stores."], ROSE, "layers", title_size=14.8, body_size=12.4)
    d.card(728, 1384, 324, 80, "storagekeys · artifact*", ["Tenant keys, paging & 1 MiB sets."], ROSE, "database", title_size=14.4, body_size=12.4)
    d.card(1068, 1384, 324, 80, "priv · release · otel · otlp · err", ["UID drop, Ed25519 & OTLP spans."], ROSE, "shield", title_size=14.0, body_size=12.4)

    # Clean inter-layer flows
    d.flow("M210,242 L210,290", "hub / mcp", 272, 266, AMBER)
    d.flow("M550,242 L550,290", "WASM RPC", 618, 266, VIOLET)
    d.flow("M890,242 L890,290", "manifests", 956, 266, VIOLET)

    d.flow("M266,488 L266,536", "relay / dispatch", 346, 512, ORANGE)
    d.flow("M720,488 L720,536", "caller claims", 794, 512, ROSE)
    d.flow("M1174,488 L1174,536", "token auth", 1244, 512, ORANGE)

    d.flow("M266,734 L266,782", "execute fetch", 342, 758, EMERALD)
    d.flow("M720,734 L720,782", "host policy", 788, 758, CYAN)
    d.flow("M1174,734 L1174,782", "egress & roots", 1252, 758, CORAL)

    d.flow("M320,980 L320,1028", "JS render", 384, 1004, CORAL)
    d.flow("M1120,980 L1120,1028", "classify HTTP", 1196, 1004, CYAN)

    d.flow("M320,1146 L320,1194", "rendered DOM", 398, 1170, VIOLET)
    d.flow("M1120,1146 L1120,1194", "extract 200 OK", 1200, 1170, VIOLET)

    d.flow("M210,1312 L210,1360", "LLM / search", 282, 1336, ROSE)
    d.flow("M550,1312 L550,1360", "records", 604, 1336, ROSE)
    d.flow("M890,1312 L890,1360", "artifacts", 948, 1336, ROSE)
    d.flow("M1230,1312 L1230,1360", "OTLP & priv", 1296, 1336, ROSE)

    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 03 — Cloudflare Hub <-> AgentHubDO <-> Go Node (1440 x 1100)
# ─────────────────────────────────────────────────────────────────────────────
def build_03() -> str:
    d = Diagram(
        1440,
        1100,
        "03 · Cloudflare Hub ↔ AgentHubDO ↔ Go Node (relay & dispatch)",
        "Secrets, OAuth, storage, and search/LLM keys stay on the Hub — worker nodes fetch untrusted public pages only",
        "OUTBOUND WSS · ZERO PORTS",
        "Shows Path A (high-level relay) and Path B (batch dispatch) between Cloudflare Workers, AgentHubDO, R2/D1, and Go worker nodes.",
        legend=[
            (AMBER, "Caller"),
            (ORANGE, "Hub"),
            (EMERALD, "WS Control"),
            (CYAN, "Path A: Relay"),
            (VIOLET, "Path B: Dispatch"),
            (ROSE, "Hub-Only Keys"),
            (CORAL, "Public Web"),
        ],
    )

    d.zone(24, 130, 194, 882, "Callers", AMBER, "users")
    d.zone(266, 130, 536, 882, "Cloudflare Hub (Never Fetches Pages)", ORANGE, "cloud")
    d.zone(874, 130, 294, 882, "Go Worker Node (NAT)", EMERALD, "bot")
    d.zone(1214, 130, 202, 882, "External Internet", CORAL, "globe")

    d.card(38, 214, 166, 130, "AI MCP Clients", ["Claude, ChatGPT,", "Gemini, Cursor."], AMBER, "bot", "/mcp (OAuth)", title_size=14.5, body_size=12.4)
    d.card(38, 434, 166, 130, "REST & SDKs", ["TypeScript, Python,", "Go & curl."], AMBER, "code", "/v1/* · /fetch", title_size=14.5, body_size=12.4)
    d.card(38, 654, 166, 130, "Admin Console", ["Fleet, keys, vault", "& audit logs."], AMBER, "shield", "/admin (CSRF)", title_size=14.5, body_size=12.4)

    d.card(284, 188, 244, 130, "Edge Gateway", ["OAuth 2.1, scopes,", "policy & cache check."], ORANGE, "zap", "hub/src/index.ts", title_size=15.0, body_size=12.6, emphasis=True)
    d.card(542, 188, 242, 130, "AgentHubDO", ["Sticky host 30m, 1-4", "slots, $0 ping/pong."], ORANGE, "cpu", "agent-hub-do.ts", title_size=15.0, body_size=12.6, emphasis=True)

    d.card(284, 362, 244, 130, "Path A: Relay", ["/v1/scrape, /extract,", "/map, /jobs, /interact."], CYAN, "git-branch", "node-relay.ts", title_size=15.0, body_size=12.6, emphasis=True)
    d.card(542, 362, 242, 130, "Keyed Services", ["Search, Cohere, LLMs,", "official API keys."], ROSE, "key", "web-search.ts", title_size=15.0, body_size=12.6)

    d.card(284, 536, 244, 130, "Path B: Dispatch", ["Raw /fetch batches &", "artifact-sets (256 MiB)."], VIOLET, "layers", "fetch-dispatch.ts", title_size=15.0, body_size=12.6)
    d.card(542, 536, 242, 130, "Artifact Gate", ["jobNonce verify +", "SHA-256 re-hash."], ROSE, "lock", "artifact-upload.ts", title_size=15.0, body_size=12.6)

    d.card(284, 710, 500, 126, "Cloudflare Storage & Workflows (R2 + D1)", ["R2 gzip blobs & 1 MiB blocks · D1 META cache/vault ·", "D1 FTS5 search · Crawl & Ingest Workflows."], ORANGE, "database", "storage.ts · crawl-job.ts · ingest.ts", title_size=15.5, body_size=12.8)
    d.note(284, 864, 500, "No connected node? Returns 503 no_agents — never leaks Worker IP.", CORAL, "stop")

    d.card(892, 188, 258, 130, "Outbound WS Client", ["Dials wss://hub/agent/ws.", "ALPN 1.1, 1 MiB frames."], EMERALD, "network", "internal/ws/client.go", title_size=15.0, body_size=12.6, emphasis=True)
    d.card(892, 362, 258, 130, "Embedded Relay Hub", ["Runs relayed tools in Go;", "relay-search (<=40/job)."], CYAN, "server", "internal/agent/relay.go", title_size=15.0, body_size=12.6, emphasis=True)
    d.card(892, 536, 258, 130, "Batch Job Runner", ["Up to 4 hosts; streams", "gzip bodies directly to R2."], VIOLET, "bot", "internal/agent/agent.go", title_size=15.0, body_size=12.6)
    d.card(892, 710, 258, 126, "Polite Fetch & Browser", ["robots.txt, SSRF dialer,", "491 adapters & Chromium."], CORAL, "shield", "crawl · politeness · browser", title_size=14.6, body_size=12.5)
    d.note(892, 864, 258, "Hub tokens stay off node", ROSE, "eye-off")

    d.card(1228, 206, 174, 140, "Keyed APIs", ["Search, LLMs,", "Places & official", "keyed APIs."], ROSE, "key", "Hub-only", title_size=14.5, body_size=12.3)
    d.card(1228, 474, 174, 150, "Public Sites", ["HTML, APIs,", "feeds, PDFs.", "429 sets cooldown."], CORAL, "globe", "Node-only", title_size=14.5, body_size=12.3, emphasis=True)
    d.card(1228, 704, 174, 132, "JS / Challenges", ["Chromium render", "or clean stop on", "CAPTCHA / 402."], CORAL, "browser", "No bypasses", title_size=14.5, body_size=12.3)

    # Callers -> Hub
    d.flow("M204,276 L284,244", "MCP", 242, 236, AMBER, bidi=True)
    d.flow("M204,498 L244,498 Q254,498 254,488 L254,274 Q254,264 264,264 L284,264", "REST", 240, 384, AMBER, bidi=True)
    d.flow("M204,718 L284,748", "admin", 242, 704, AMBER)

    # Hub internals
    d.flow("M528,252 L542,252", "pick", 535, 222, ORANGE)
    d.flow("M406,318 L406,362", "Path A", 448, 340, CYAN)
    d.flow("M528,426 L542,426", "keys", 535, 396, ROSE)
    d.flow("M284,296 L272,296 Q262,296 262,306 L262,590 Q262,600 272,600 L284,600", "Path B", 244, 598, VIOLET)
    d.flow("M663,666 L663,710", "verified", 712, 688, ROSE)
    d.flow("M406,666 L406,710", "cache", 448, 688, ORANGE, bidi=True)

    # WS & Path A/B between Hub and Node (gutter 784..892)
    d.flow("M892,252 L784,252", "wss:// ping", 838, 224, EMERALD, bidi=True)
    d.flow("M784,284 L832,284 Q842,284 842,294 L842,402 Q842,412 852,412 L892,412", 'WS "relay"', 838, 376, CYAN)
    d.flow("M892,456 L830,456 Q820,456 820,466 L820,564 Q820,574 810,574 L784,574", "relay-reply", 838, 514, CYAN)
    d.flow("M784,608 L892,608", "dispatch + PUT", 838, 640, VIOLET, bidi=True)
    d.flow("M892,386 L858,386 Q850,386 850,378 L850,344 Q850,336 842,336 L663,336 L663,362", "relay-search", 748, 336, ROSE, bidi=True)

    # Hub-only keyed API egress along top bus y=158
    d.flow("M663,188 L663,166 Q663,158 671,158 L1182,158 Q1192,158 1192,168 L1192,262 Q1192,272 1202,272 L1228,272", "Hub-only keyed API calls", 960, 158, ROSE)

    # Node internal & public web egress
    d.flow("M1021,492 L1021,536", "batch", 1058, 514, EMERALD)
    d.flow("M1021,666 L1021,710", "fetch", 1056, 688, CORAL)
    d.flow("M1150,746 L1182,746 Q1192,746 1192,736 L1192,556 Q1192,546 1202,546 L1228,546", "HTTP/2 + SSRF", 1188, 636, CORAL, bidi=True)
    d.flow("M1150,786 L1228,786", "CDP", 1188, 816, CORAL, dashed_slow=True)

    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 04 — Life of a Scrape Request & Adapter-First Decision Pipeline (1440 x 1220)
# ─────────────────────────────────────────────────────────────────────────────
def build_04() -> str:
    d = Diagram(
        1440,
        1220,
        "04 · Life of a Scrape Request & Adapter-First Pipeline",
        "Fail-closed pipeline inside internal/crawl & internal/extract — manual redirect hops, adapter priority, and final challenge stops",
        "ADAPTER FIRST · FAIL CLOSED",
        "Decision flow tracing a scrape URL from cache check through host locks, robots.txt, post-DNS peer checks, adapters, challenge stops, Chromium, and sanitization.",
        legend=[
            (AMBER, "Entry / Redirect"),
            (CYAN, "Cache & HTTP/2"),
            (CORAL, "Guard / Final Stop"),
            (VIOLET, "Adapter & Browser"),
            (EMERALD, "Verified Output"),
        ],
    )

    d.zone(28, 126, 1384, 206, "Stage 1 · Cache, URL Pre-Check & Host Politeness", CYAN, "clock")
    d.zone(28, 388, 1384, 212, "Stage 2 · Adapter-First Routing, Post-DNS Fetch & Manual Redirect Loop", ORANGE, "globe")
    d.zone(28, 658, 1384, 214, "Stage 3 · Classification, Challenge Stop & Extraction Waterfall", VIOLET, "file-code")
    d.zone(28, 930, 1384, 200, "Stage 4 · Generic Extractors, Sanitization & Paged Delivery", EMERALD, "check")

    # 4 wide cards (w=318, gap=24) in Stages 1-3
    d.card(48, 168, 318, 134, "1. Cache & ETag Lookup", ["Keyed by pipelineVersion +", "public/private. 304 in ~35 ms."], CYAN, "database", "SCRAPE_PIPELINE_VERSION")
    d.card(390, 168, 318, 134, "2. PublicHTTPS Check", ["Requires https://:443; blocks", "IP literals & private suffixes."], CORAL, "lock", "crawl.PublicHTTPS")
    d.card(732, 168, 318, 134, "3. Host Lock & Timers", ["holdingHost chan(1) lock;", "nextAllowed + penaltyUntil."], CYAN, "clock", "internal/politeness")
    d.card(1074, 168, 318, 134, "4. RFC 9309 robots.txt", ["Raw + normalized paths;", "4 MiB cap & Content-Signal."], CORAL, "shield", "robotsanswer.go", emphasis=True)

    d.card(48, 432, 318, 136, "5. Official API Twin?", ["Maps page URL to official", "JSON/XML/CSV API endpoint."], VIOLET, "zap", "ResolveDeclarativeTwin")
    d.card(390, 432, 318, 136, "6. Site HTML Adapter?", ["Excludes generic schema-*;", "requests HTML first if matched."], VIOLET, "file-code", "HasSiteHTMLAdapterRoute", emphasis=True)
    d.card(732, 432, 318, 136, "7. HTTP/2 + Dial Hook", ["RejectNonPublicPeer AFTER", "DNS. Proxy:nil · <=16 MiB."], CORAL, "shield", "RejectNonPublicPeer", emphasis=True)
    d.card(1074, 432, 318, 136, "8. Manual 3xx Guard", ["Drops cross-origin headers;", "blocks HTTPS→HTTP downgrade."], AMBER, "git-branch", "internal/crawl/crawl.go")

    d.card(48, 702, 318, 138, "9. Response Classifier", ["Detects WAF, CAPTCHA, login,", "402 paywall or thin JS shell."], CORAL, "filter", "internal/classify")
    d.card(390, 702, 318, 138, "FINAL Challenge Stop", ["CAPTCHA / WAF / 402 halts.", "Never retried on another node."], CORAL, "stop", "challenge_final.go", emphasis=True)
    d.card(732, 702, 318, 138, "10. Adapter / MD Fallback", ["Site adapter first; on empty", "200 OK tries .md companion."], VIOLET, "file-code", "extract · llms_scrape.go", emphasis=True)
    d.card(1074, 702, 318, 138, "11. Chromium Escalation", ["Thin JS shell when renderMode", "allows: sandboxed Chrome CDP."], VIOLET, "browser", "internal/browser")

    # 3 extra-wide cards (w=432, gap=24) in Stage 4
    d.card(48, 972, 432, 130, "12. Generic Content Extractors", ["HTML→Markdown, pure-Go PDF / poppler,", "RSS/Atom, OpenAPI specs & notebooks."], CYAN, "code", "docformat · pdftext")
    d.card(504, 972, 432, 130, "13. Hostile-Text Sanitizer", ["Strips hidden text & unsafe URL schemes;", "flags suspected prompt injection."], CORAL, "eye-off", "SanitizeMarkdown", emphasis=True)
    d.card(960, 972, 432, 130, "14. 40 KB Cap & Artifact Paging", ["Returns clean MD + nextCall cursor.", "Slices re-run SanitizeMarkdownPageSlice."], EMERALD, "check", "artifactpage · artifactsearch", emphasis=True)

    # Stage 1 flows
    d.flow("M207,168 L207,144 L1233,144 L1233,168", "HIT / 304 -> skip to step 14", 720, 144, EMERALD, dashed_slow=True)
    d.flow("M366,235 L390,235", "miss", 378, 206, CYAN)
    d.flow("M708,235 L732,235", "ok", 720, 206, CORAL)
    d.flow("M1050,235 L1074,235", "turn", 1062, 206, CYAN)

    # Stage 1 -> Stage 2
    d.flow("M1233,302 L1233,360 Q1233,372 1221,372 L219,372 Q207,372 207,384 L207,432", "allowed (robots_disallowed stops here)", 700, 372, EMERALD)

    # Stage 2 flows
    d.flow("M366,500 L390,500", "none", 378, 470, VIOLET)
    d.flow("M708,500 L732,500", "fetch", 720, 470, VIOLET)
    d.flow("M1050,500 L1074,500", "3xx", 1062, 470, AMBER)
    d.flow("M1310,432 L1310,348 Q1310,338 1300,338 L558,338 Q548,338 548,328 L548,302", "hop re-checks URL + lock + robots + DNS", 930, 338, AMBER, dashed_slow=True)
    d.flow("M207,568 L207,590 Q207,598 217,598 L850,598 Q860,598 860,588 L860,568", "twin API fetch (same robots & SSRF)", 534, 598, VIOLET)

    # Stage 2 -> Stage 3
    d.flow("M891,568 L891,630 Q891,642 879,642 L219,642 Q207,642 207,654 L207,702", "HTTP response", 550, 642, CYAN)

    # Stage 3 flows
    d.flow("M366,771 L390,771", "stop", 378, 742, CORAL)
    d.flow("M207,840 L207,862 Q207,870 217,870 L881,870 Q891,870 891,860 L891,840", "200 OK -> extract", 548, 870, EMERALD)
    d.flow("M1050,771 L1074,771", "JS", 1062, 742, VIOLET)

    # Stage 3 -> Stage 4
    d.flow("M891,840 L891,904 Q891,914 881,914 L730,914 Q720,914 720,924 L720,972", "adapter / MD", 806, 914, VIOLET)
    d.flow("M1233,840 L1233,914 Q1233,922 1223,922 L274,922 Q264,922 264,932 L264,972", "rendered DOM", 1060, 922, CYAN)

    # Stage 4 flows
    d.flow("M480,1037 L504,1037", "MD", 492, 1008, CYAN)
    d.flow("M936,1037 L960,1037", "safe", 948, 1008, EMERALD)

    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 05 — Declarative YAML Adapter Pipeline (1440 x 960)
# ─────────────────────────────────────────────────────────────────────────────
def build_05() -> str:
    d = Diagram(
        1440,
        960,
        "05 · Declarative YAML Adapter Pipeline (491 Pure-Data Adapters)",
        "Zero code in YAML — compiled into compiled.json.gz, lazily decoded via 64-entry LRU, and run in bounded linear time",
        "491 ADAPTERS · 397 LIVE",
        "Build-time compilation and runtime lazy-decoding pipeline for 491 declarative YAML site adapters executing in the 3-stage DSL v2 engine.",
        legend=[
            (AMBER, "Build & CI Regen"),
            (VIOLET, "Lazy Screen & Decode"),
            (CYAN, "DSL v2 3-Stage Engine"),
            (CORAL, "Safety Caps"),
            (EMERALD, "Sanitized Output"),
        ],
    )

    d.zone(28, 134, 416, 704, "Build / Regen Time (generate.sh)", AMBER, "code")
    d.zone(512, 134, 416, 704, "Runtime Match & Lazy Decode", VIOLET, "zap")
    d.zone(996, 134, 416, 704, "3-Stage Bounded DSL v2 Engine", CYAN, "layers")

    d.card(48, 184, 376, 136, "491 adapter.yaml + Fixtures", ["One folder per site or platform.", "YAML rejects anchors, aliases & tags."], AMBER, "file-code", "internal/extract/adapters/*/*")
    d.card(48, 372, 376, 136, "Compiler & Schema Validator", ["Checks JSON Schema, route order,", "regex bounds & golden fixtures."], AMBER, "check", "compile-adapters.mjs · adaptercompile", emphasis=True)
    d.card(48, 560, 376, 136, "Embedded Compiled Bundle", ["Gzipped JSON embedded into Go &", "WASI — zero disk or network loads."], VIOLET, "archive", "manifests/compiled.json.gz", emphasis=True)
    d.note(48, 742, 376, "397 work · 46 key · 25 blocked · 11 robots · 12 broken", EMERALD, "check")

    d.card(532, 184, 376, 136, "Host & Path Router", ["Exact site routes first; generic", "platforms (Shopify, Discourse) after."], VIOLET, "radar", "ResolveDeclarativeTwin")
    d.card(532, 372, 376, 136, "64 KiB Fast Probe Screen", ["Runs probeContains in first 64 KiB", "BEFORE decoding full spec or DOM."], CORAL, "filter", "dsl/lazy_screen.go", emphasis=True)
    d.card(532, 560, 376, 136, "64-Entry Lazy LRU Cache", ["Specs stay raw JSON until first hit", "to protect Cloudflare's 128 MiB cap."], VIOLET, "database", "dsl/lazy.go", emphasis=True)
    d.note(532, 742, 376, "Error pages & empty shells rejected pre-emit", CORAL, "stop")

    d.card(1016, 184, 376, 136, "Stage 1 · Source Readers", ["JSON, HTML DOM, 512 KiB hydration,", "XML/RSS, CSV/TSV in linear scans."], CYAN, "archive", "dsl/readers_*.go")
    d.card(1016, 372, 376, 136, "Stage 2 · Ops & Variants", ["Transforms, collections (<=2,000),", "variants[].when & fallback branch."], CYAN, "git-branch", "dsl/ops_*.go · collections.go", emphasis=True)
    d.card(1016, 560, 376, 136, "Stage 3 · Sanitized Emitter", ["Sanitizes every title, table cell,", "Markdown body, link & JSON record."], EMERALD, "check", "dsl/emitter.go", emphasis=True)
    d.note(1016, 742, 376, "Receives URL + text only — zero secrets or net", CORAL, "shield")

    d.flow("M236,320 L236,372", "validate", 282, 346, AMBER)
    d.flow("M236,508 L236,560", "embed gzip", 290, 534, VIOLET)
    d.flow("M424,628 L468,628 Q478,628 478,618 L478,262 Q478,252 488,252 L532,252", "load index", 478, 444, VIOLET)
    d.flow("M720,320 L720,372", "candidate", 772, 346, VIOLET)
    d.flow("M720,508 L720,560", "screen pass", 776, 534, CORAL)
    d.flow("M908,628 L952,628 Q962,628 962,618 L962,262 Q962,252 972,252 L1016,252", "decoded spec", 962, 444, CYAN)
    d.flow("M1204,320 L1204,372", "values", 1246, 346, CYAN)
    d.flow("M1204,508 L1204,560", "vars + rows", 1260, 534, EMERALD)

    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 06 — Sandboxed Chromium & OS Privilege-Drop Confinement (1440 x 1100)
# ─────────────────────────────────────────────────────────────────────────────
def build_06() -> str:
    d = Diagram(
        1440,
        1100,
        "06 · Sandboxed Chromium & OS Privilege-Drop Confinement",
        "Untrusted JavaScript and browser sub-requests never see hub secrets, TCP debug ports, or private networks",
        "FAIL-CLOSED · UID 65532",
        "Defense-in-depth confinement showing root-to-65532 privilege drop, seccomp-sandboxed Chromium over stdio pipes, pre-script challenge aborts, and loopback CONNECT proxy.",
        legend=[
            (AMBER, "Startup & Lockdown"),
            (CORAL, "Hard Security Gate"),
            (VIOLET, "Chromium Process"),
            (CYAN, "Loopback Proxy"),
            (EMERALD, "Public Egress"),
        ],
    )

    d.zone(28, 130, 404, 814, "1 · OS Startup & UID Isolation", AMBER, "lock")
    d.zone(496, 130, 448, 814, "2 · Headless Chromium Sandbox", CORAL, "browser")
    d.zone(1008, 130, 404, 814, "3 · Network Confinement", CYAN, "shield")

    d.card(48, 178, 364, 138, "Root Startup (Only If Needed)", ["Starts UID 0 strictly for HAOS", "/data/options.json or port bind."], AMBER, "key", "cmd/edgefetch/main.go")
    d.card(48, 364, 364, 138, "Secret File Lockdown", ["Locks /data 0700 & options 0600", "so worker cannot read tokens."], CORAL, "lock", "internal/priv/priv_linux.go", emphasis=True)
    d.card(48, 550, 364, 152, "Irreversible Privilege Drop", ["1. PR_SET_NO_NEW_PRIVS = 1", "2. setgid/setuid → 65532", "3. PR_SET_DUMPABLE = 0 (last)"], CORAL, "shield", "internal/priv/priv_linux.go", emphasis=True)
    d.card(48, 750, 364, 138, "All-in-One Container Split", ["Hub UID 1000 spawns worker via", "env -i as UID 65532 (zero keys)."], AMBER, "server", "all-in-one-entrypoint.sh")

    d.card(516, 178, 408, 138, "Allowlisted Env & Stdio CDP", ["Minimal child env (zero tokens).", "DevTools over inherited pipes."], VIOLET, "terminal", "browser_process.go")
    d.card(516, 364, 408, 138, "Namespace + Seccomp Sandbox", ["Linux namespaces via seccomp", "profile. Fails closed if blocked."], CORAL, "shield", "chromium-sandbox.json", emphasis=True)
    d.card(516, 550, 408, 138, "Pre-Script Challenge & Trackers", ["Aborts Turnstile/WAF before JS", "runs; EasyPrivacy blocks trackers."], CORAL, "stop", "challenge_guard.go · trackerlist", emphasis=True)
    d.card(516, 750, 408, 138, "Zero Direct Network Flags", ["Disables DNS prefetch, QUIC,", "WebRTC & loopback proxy bypass."], VIOLET, "eye-off", "browser_choice.go")

    d.card(1028, 178, 364, 140, "127.0.0.1 CONNECT Proxy", ["Every navigation, XHR & asset", "routes through the Go node."], CYAN, "network", "internal/browser/proxy.go", emphasis=True)
    d.card(1028, 366, 364, 154, "Post-DNS Peer Gate", ["Blocks loopback, RFC 1918,", "CGNAT, 169.254.169.254, NAT64,", "6to4, Teredo & own Hub."], CORAL, "shield", "RejectNonPublicPeer", emphasis=True)
    d.card(1028, 568, 364, 136, "Public Internet Only", ["Verified public IPv4/IPv6 only.", "16 MiB DOM cap protects CDP."], EMERALD, "globe", "2000::/3 IPv6 allowlist")
    d.card(1028, 752, 364, 136, "Post-Navigation Re-Check", ["Re-checks final URL + robots;", "custom-header browser restarts."], AMBER, "clock", "action_navigation.go")

    d.flow("M230,316 L230,364", "config read", 282, 340, AMBER)
    d.flow("M230,502 L230,550", "0600 locked", 282, 526, CORAL)
    d.flow("M230,750 L230,702", "env -i", 272, 726, AMBER)

    d.flow("M412,626 L454,626 Q464,626 464,616 L464,256 Q464,246 474,246 L516,246", "UID 65532", 464, 444, CORAL)

    d.flow("M720,316 L720,364", "stdio pipes", 776, 340, VIOLET)
    d.flow("M720,502 L720,550", "sandboxed", 772, 526, CORAL)
    d.flow("M720,688 L720,750", "forced proxy", 776, 719, VIOLET)

    d.flow("M924,818 L966,818 Q976,818 976,808 L976,258 Q976,248 986,248 L1028,248", "all egress", 976, 534, CYAN)

    d.flow("M1210,318 L1210,366", "resolve IP", 1262, 342, CYAN)
    d.flow("M1210,520 L1210,568", "public only", 1266, 544, EMERALD)
    d.flow("M1210,752 L1210,704", "re-verify", 1262, 728, AMBER)

    d.note(28, 978, 1384, "Verified in CI on every PR: AppArmor enforce, UID 65532, /data unreadable, Chromium rendered with seccomp sandbox ON.", EMERALD, "check")
    return d.render()


# ─────────────────────────────────────────────────────────────────────────────
# 07 — Storage, Tenant Isolation & Vault AAD Cryptography (1440 x 1100)
# ─────────────────────────────────────────────────────────────────────────────
def build_07() -> str:
    d = Diagram(
        1440,
        1100,
        "07 · Storage, Tenant Isolation & Vault AAD Cryptography",
        "Strict public vs private/<userId>/ key separation, SHA-256 upload verification, and row-bound AES-GCM encryption",
        "TENANT ISOLATION · AAD CRYPTO",
        "Shows how both the Cloudflare Hub (R2, D1, Workflows) and self-hosted Go Hub enforce callerinput.IsPrivate, SHA-256 verification, and AAD-bound vault encryption.",
        legend=[
            (AMBER, "Principal"),
            (EMERALD, "Public Shared"),
            (ROSE, "Private / Vault"),
            (ORANGE, "Cloudflare Store"),
            (CYAN, "Go Disk Store"),
            (CORAL, "Tamper Gate"),
        ],
    )

    d.zone(28, 130, 396, 810, "Caller Identity & Isolation", AMBER, "users")
    d.zone(492, 130, 456, 476, "Cloudflare Storage (R2 + D1 + WF)", ORANGE, "cloud")
    d.zone(492, 646, 456, 294, "Self-Hosted Go Hub Store", CYAN, "server")
    d.zone(1016, 130, 396, 810, "Integrity & Vault Crypto", ROSE, "lock")

    # Zone 1 (cards width 336 leaves clean right lane x=380..424 for the private bypass wire)
    d.card(44, 178, 336, 134, "Caller Authentication", ["Static token, hashed named keys,", "or OAuth 2.1 + rotating refresh."], AMBER, "key", "oauth.ts · internal/hub/hubauth")
    d.card(44, 360, 336, 152, "Single Isolation Gate", ["IsPrivate forces private mode on", "caller headers, cookies, API keys,", "MCP servers, or non-owner user."], CORAL, "eye-off", "internal/callerinput", emphasis=True)
    d.card(44, 566, 336, 134, "Public Namespace", ["Shared cache under raw/ & tmp/,", "keyed by SHA-256 + pipeline."], EMERALD, "globe", "internal/storagekeys")
    d.card(44, 754, 336, 134, "Private Tenant Namespace", ["Strict private/<userId>/ prefix.", "Other tenants get identical 404."], ROSE, "lock", "private/<userId>/", emphasis=True)

    # Zone 2 (Cloudflare)
    d.card(512, 176, 416, 114, "R2 ARTIFACTS Bucket", ["Gzipped blobs, md:<sha256> &", "1 MiB artifact-sets-v1 blocks."], ORANGE, "archive", "storage.ts · artifact-set.ts")
    d.card(512, 320, 200, 138, "D1 META DB", ["Cache, verified_at,", "OAuth, keys & vault."], ORANGE, "database", "d1-schema.ts", title_size=14.6, body_size=12.4)
    d.card(728, 320, 200, 138, "D1 SEARCH", ["Quoted FTS5 MATCH;", "atomic batch replace."], ORANGE, "search", "search-store.ts", title_size=14.6, body_size=12.4)
    d.card(512, 486, 416, 102, "Durable Workflows", ["CrawlWorkflow & IngestWorkflow state."], ORANGE, "clock", "crawl-job.ts · ingest.ts")

    # Zone 3 (Go Hub)
    d.card(512, 692, 416, 106, "Go Hub Data Directory", ["Content-addressed files & 1 MiB sets."], CYAN, "archive", "internal/hub/hubstore")
    d.card(512, 816, 416, 106, "Embedded BM25 Index", ["Shared lookup path for paging & search."], CYAN, "search", "artifactpage · artifactsearch")

    # Zone 4 (Integrity & Vault)
    d.card(1036, 178, 356, 148, "Node SHA-256 Gate", ["Worker decompresses & hashes", "uploads itself before verified_at.", "Bad claim never deletes old blob."], CORAL, "shield", "artifact-upload.ts", emphasis=True)
    d.card(1036, 376, 356, 138, "Artifact Set Validation", ["Accepts set:<index> only if same", "jobNonce uploaded every block."], CORAL, "check", "internal/artifactset")
    d.card(1036, 564, 356, 152, "AAD-Bound AES-GCM Vault", ["Binds ciphertext to (userId,", "rowId, origin/secretName).", "Row swap fails decryption."], ROSE, "lock", "mcpfed/vault_envelope.go", emphasis=True)
    d.card(1036, 766, 356, 126, "Log Query Redaction", ["Strips URL queries before writing", "activity logs or fetch history."], AMBER, "eye-off", "hub/src/activity-log.ts")

    # Flows Zone 1 (private wire routes cleanly down right gutter x=406 outside Public Namespace)
    d.flow("M212,312 L212,360", "principal", 260, 336, AMBER)
    d.flow("M212,512 L212,566", "public", 168, 539, EMERALD)
    d.flow("M380,452 L400,452 Q408,452 408,460 L408,776 Q408,784 400,784 L380,784", "private", 408, 728, ROSE)

    # Zone 1 -> 2 & 3
    d.flow("M380,633 L448,633 Q458,633 458,623 L458,243 Q458,233 468,233 L512,233", "raw/ · tmp/", 458, 434, EMERALD)
    d.flow("M380,828 L448,828 Q458,828 458,818 L458,755 Q458,745 468,745 L512,745", "private/", 458, 788, ROSE)

    # Zone 2 internals
    d.flow("M612,290 L612,320", "meta", 644, 305, ORANGE)
    d.flow("M828,290 L828,320", "index", 862, 305, ORANGE)
    d.flow("M612,458 L612,486", "state", 646, 472, ORANGE)

    # Zone 2 -> Zone 4 (routed cleanly outside D1 SEARCH)
    d.flow("M928,233 L1036,233", "verify", 982, 206, CORAL, bidi=True)
    d.flow("M928,262 L964,262 Q974,262 974,272 L974,435 Q974,445 984,445 L1036,445", "blocks", 982, 362, CORAL)
    d.flow("M612,458 L612,470 L968,470 Q978,470 978,480 L978,630 Q978,640 988,640 L1036,640", "vault rows", 982, 558, ROSE, bidi=True)
    d.flow("M928,868 L978,868 Q988,868 988,858 L988,829 L1036,829", "strip query", 982, 804, AMBER)

    d.note(28, 976, 1384, "Core invariant: VAULT_MASTER_KEY and CALLER_TOKEN can never be overridden via /admin secret overrides.", ROSE, "shield")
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
