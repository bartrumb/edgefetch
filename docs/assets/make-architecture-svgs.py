#!/usr/bin/env python3
"""Generate 7 pure-vector, light/dark-aware, paused-by-default architectural SVGs in docs/assets/arch/.

Visual & layout guarantees:
  - 1080px viewBox width across all diagrams so laptop docs columns render near 1:1 scale.
  - Minimum typography floor: >=14.5px body text and >=13.5px monospace chips (enforced in Card).
  - Light and dark themes via CSS custom properties (@media (prefers-color-scheme: light) +
    :root[data-theme="light"]), zero <script> tags, and zero <filter>/<feDropShadow>.
  - Flow animations are paused by default (animation-play-state: paused, <animateMotion begin="indefinite">)
    and activate only when a host adds class "animate-flow" on the SVG root.
  - Built-in bounding-box collision check fails generation if any edge-label pill overlaps any card,
    zone header pill, or another edge-label pill.

Usage:
    python3 docs/assets/make-architecture-svgs.py
"""
from __future__ import annotations

import html
import json
import math
import re
from pathlib import Path
from typing import Sequence

OUT_DIR = Path(__file__).resolve().parent / "arch"
LIVE_STATUS_PATH = Path(__file__).resolve().parents[1] / "adapters" / "live-status.json"


def _load_adapter_counts() -> tuple[int, int, int, int, int, int]:
    data = json.loads(LIVE_STATUS_PATH.read_text(encoding="utf-8"))
    summary = data.get("summary") or {}
    total = int(data.get("total") or len(data.get("adapters") or {}))
    works = int(summary.get("works") or 0)
    needs_key = int(summary.get("needs_key") or 0)
    blocked = int(summary.get("blocked_by_site") or 0)
    robots = int(summary.get("robots") or 0)
    broken = int(summary.get("broken") or 0)
    return total, works, needs_key, blocked, robots, broken


ADAPTER_TOTAL, ADAPTER_WORKS, ADAPTER_KEY, ADAPTER_BLOCKED, ADAPTER_ROBOTS, ADAPTER_BROKEN = _load_adapter_counts()

# Semantic accent palette (accessible on both dark #0B111A and light #F8FAFC backgrounds)
AMBER = "#D97706"    # Callers, Entrypoints, Triggers, CLI Modes
ORANGE = "#EA580C"   # Cloudflare Edge / Worker / Durable Object
CYAN = "#0284C7"     # Control Plane, Core Engine, HTTP/1.1 & Data Pipeline
VIOLET = "#7C3AED"   # WASI WASM, Declarative DSL v2 / Adapters, AI/LLM
EMERALD = "#059669"  # Worker Nodes, Verified Outputs, Public Web, Clean MD
ROSE = "#DB2777"     # Identity, OAuth 2.1, Tenant Isolation, Vault Crypto
CORAL = "#DC2626"    # Security Gates (SSRF, Seccomp, Priv Drop, Stop)
SLATE = "#64748B"    # Neutral metadata

PALETTE = [AMBER, ORANGE, CYAN, VIOLET, EMERALD, ROSE, CORAL]

FONT_SANS = "'Schibsted Grotesk','Segoe UI Variable Display','Segoe UI',system-ui,-apple-system,sans-serif"
FONT_MONO = "'IBM Plex Mono',ui-monospace,SFMono-Regular,Menlo,Consolas,monospace"

BODY_MIN_PX = 14.5
MONO_MIN_PX = 13.5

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
    k = 0.60 if mono else (0.56 if bold else 0.51)
    return len(text) * font_size * k


def icon_svg(name: str, cx: float, cy: float, size: float, color: str, stroke_w: float = 2.0) -> str:
    s = size / 24.0
    tx = round(cx - size / 2.0, 1)
    ty = round(cy - size / 2.0, 1)
    return (
        f'<g transform="translate({tx} {ty}) scale({s:.3f})" '
        f'fill="none" stroke="{color}" stroke-width="{stroke_w:.2f}" '
        f'stroke-linecap="round" stroke-linejoin="round">{ICONS[name]}</g>'
    )


def approx_path_len(d: str) -> float:
    pts = [float(x) for x in re.findall(r"-?\d+(?:\.\d+)?", d)]
    if len(pts) < 4:
        return 180.0
    total = sum(math.hypot(pts[i + 2] - pts[i], pts[i + 3] - pts[i + 1]) for i in range(0, len(pts) - 3, 2))
    return max(80.0, total)


def rects_overlap(a: tuple[float, float, float, float], b: tuple[float, float, float, float], pad: float = 1.0) -> bool:
    ax1, ay1, ax2, ay2 = a
    bx1, by1, bx2, by2 = b
    return ax1 < bx2 - pad and ax2 > bx1 + pad and ay1 < by2 - pad and ay2 > by1 + pad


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
        # Collision tracking: (name, (x1, y1, x2, y2))
        self._card_boxes: list[tuple[str, tuple[float, float, float, float]]] = []
        self._zone_pill_boxes: list[tuple[str, tuple[float, float, float, float]]] = []
        self._label_boxes: list[tuple[str, tuple[float, float, float, float]]] = []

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
        pill_w = min(w - 28, est_width(title, 14.5, bold=True) + 52)
        px, py, ph = x + 14, y - 16, 32
        self._zone_pill_boxes.append((f"zone:{title}", (px, py, px + pill_w, py + ph)))
        self._zones.append(
            f'<g class="zone">'
            f'<rect x="{x:.0f}" y="{y:.0f}" width="{w:.0f}" height="{h:.0f}" rx="16" '
            f'fill="rgba({r},{g},{b},0.07)" stroke="{color}" stroke-opacity="0.52" stroke-width="1.6"{dash}/>'
            f'<rect x="{px:.0f}" y="{py:.0f}" width="{pill_w:.0f}" height="{ph}" rx="16" '
            f'class="pill-bg" stroke="{color}" stroke-opacity="0.9" stroke-width="1.5"/>'
            f'{icon_svg(icon, px + 18, y, 16, color, 2.0)}'
            f'<text x="{px + 34:.0f}" y="{y + 5:.0f}" font-family="{FONT_SANS}" font-size="14.5" font-weight="700" '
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
        body_size: float = BODY_MIN_PX,
        emphasis: bool = False,
    ) -> None:
        assert body_size >= BODY_MIN_PX, f"Card '{title}' body_size {body_size} < {BODY_MIN_PX}px floor"
        r, g, b = hex_to_rgb(color)
        sw = 2.0 if emphasis else 1.4
        so = 0.88 if emphasis else 0.56
        card_cls = "card-bg-emph" if emphasis else "card-bg"
        self._card_boxes.append((f"card:{title}", (x, y, x + w, y + h)))

        chip_h = 26 if chip else 0
        chip_bottom_pad = 10 if chip else 0
        top_pad = 28 if h >= 92 else 25
        line_step = 19.5 if h >= 104 else 18.0
        last_baseline = top_pad + len(lines) * line_step
        max_allowed = h - (chip_h + chip_bottom_pad + 10 if chip else 8)
        if lines and last_baseline > max_allowed:
            line_step = max(16.0, (max_allowed - top_pad) / max(1, len(lines)))
            last_baseline = top_pad + len(lines) * line_step
            if last_baseline > max_allowed + 2:
                raise ValueError(
                    f"Card '{title}' too short ({h}px) for {len(lines)} lines + chip='{chip}' "
                    f"(need ~{last_baseline + chip_h + chip_bottom_pad + 10:.0f}px)"
                )

        ib_size = 36 if h >= 92 else 32
        ib_x = x + 12
        ib_y = y + (13 if h >= 92 else round((h - ib_size) / 2.0))

        parts = [
            f'<g class="card" aria-label="{esc(title)}">',
            f'<rect x="{x:.0f}" y="{y:.0f}" width="{w:.0f}" height="{h:.0f}" rx="12" '
            f'class="{card_cls}" stroke="{color}" stroke-opacity="{so}" stroke-width="{sw}"/>',
            f'<rect x="{x + 14:.0f}" y="{y:.0f}" width="{max(24, w - 28):.0f}" height="2.5" rx="1.2" '
            f'fill="{color}" fill-opacity="{0.95 if emphasis else 0.6}"/>',
            f'<rect x="{ib_x:.0f}" y="{ib_y:.0f}" width="{ib_size}" height="{ib_size}" rx="8" '
            f'fill="rgba({r},{g},{b},0.16)" stroke="{color}" stroke-opacity="0.55" stroke-width="1.3"/>',
            icon_svg(icon, ib_x + ib_size / 2.0, ib_y + ib_size / 2.0, 18 if ib_size == 36 else 16, color, 2.0),
        ]

        tx = ib_x + ib_size + 10
        avail_w = (x + w - 12) - tx
        ts = title_size
        if est_width(title, ts, bold=True) > avail_w:
            ts = max(14.5, ts * avail_w / est_width(title, ts, bold=True))

        ty = y + top_pad
        parts.append(
            f'<text x="{tx:.0f}" y="{ty:.0f}" font-family="{FONT_SANS}" font-size="{ts:.1f}" '
            f'font-weight="700" class="fg-title">{esc(title)}</text>'
        )

        line_y = ty + line_step + 2
        for ln in lines:
            parts.append(
                f'<text x="{tx:.0f}" y="{line_y:.0f}" font-family="{FONT_SANS}" font-size="{body_size:.1f}" '
                f'font-weight="500" class="fg-body">{esc(ln)}</text>'
            )
            line_y += line_step

        if chip:
            chip_y = y + h - chip_h - chip_bottom_pad
            chip_x = x + 12
            max_chip_w = w - 24
            cs = MONO_MIN_PX
            chip_w = min(max_chip_w, est_width(chip, cs, mono=True) + 18)
            parts.append(
                f'<rect x="{chip_x:.0f}" y="{chip_y:.0f}" width="{chip_w:.0f}" height="{chip_h}" rx="6" '
                f'class="chip-bg" stroke="{color}" stroke-opacity="0.48" stroke-width="1.1"/>'
            )
            parts.append(
                f'<text x="{chip_x + 9:.0f}" y="{chip_y + 18:.0f}" font-family="{FONT_MONO}" font-size="{cs:.1f}" '
                f'font-weight="600" fill="{color}">{esc(chip)}</text>'
            )

        parts.append("</g>")
        self._cards.append("".join(parts))

    def flow(
        self,
        d: str,
        label: str = "",
        lx: float = 0,
        ly: float = 0,
        color: str = CYAN,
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
            dur = round(max(1.8, min(5.0, approx_path_len(d) / 140.0)), 2)

        dash = "7 7" if dashed_slow else "10 6"
        cls = "flow-line slow" if dashed_slow else "flow-line"
        self._flows.append(
            f'<g>'
            f'<path d="{d}" fill="none" stroke="{color}" stroke-opacity="0.16" stroke-width="{stroke_w + 3.6:.1f}" stroke-linecap="round" stroke-linejoin="round"/>'
            f'<path d="{d}" fill="none" stroke="{color}" stroke-width="{stroke_w:.1f}" stroke-dasharray="{dash}" stroke-linecap="round" stroke-linejoin="round" class="{cls}"{marker_start}{marker_end}/>'
            f'</g>'
        )

        # Paused by default: begin="indefinite" keeps <animateMotion> valid XML with zero idle motion.
        self._packets.append(
            f'<circle class="packet" r="4.2" fill="#FFFFFF" stroke="{color}" stroke-width="2.1">'
            f'<animateMotion dur="{dur:.2f}s" begin="indefinite" repeatCount="indefinite" calcMode="linear">'
            f'<mpath href="#{pid}"/></animateMotion></circle>'
        )

        if label:
            fs = 13.5
            pw = est_width(label, fs, bold=True) + 20
            ph = 26
            if pill_align == "left":
                px = lx
            elif pill_align == "right":
                px = lx - pw
            else:
                px = lx - pw / 2.0
            py = ly - ph / 2.0
            tx = px + pw / 2.0
            self._label_boxes.append((f"label:{label}", (px, py, px + pw, py + ph)))
            self._labels.append(
                f'<g class="edge-label">'
                f'<rect x="{px:.0f}" y="{py:.0f}" width="{pw:.0f}" height="{ph}" rx="7" '
                f'class="pill-bg" stroke="{color}" stroke-opacity="0.88" stroke-width="1.3"/>'
                f'<text x="{tx:.0f}" y="{py + 18:.0f}" text-anchor="middle" font-family="{FONT_SANS}" font-size="{fs:.1f}" font-weight="700" fill="{color}">{esc(label)}</text>'
                f'</g>'
            )

    def note(self, x: float, y: float, w: float, text: str, color: str = SLATE, icon: str = "check") -> None:
        r, g, b = hex_to_rgb(color)
        self._card_boxes.append((f"note:{text}", (x, y, x + w, y + 40)))
        self._notes.append(
            f'<g>'
            f'<rect x="{x:.0f}" y="{y:.0f}" width="{w:.0f}" height="40" rx="10" '
            f'fill="rgba({r},{g},{b},0.09)" stroke="{color}" stroke-opacity="0.48" stroke-width="1.2"/>'
            f'{icon_svg(icon, x + 20, y + 20, 16, color, 2.0)}'
            f'<text x="{x + 36:.0f}" y="{y + 25:.0f}" font-family="{FONT_SANS}" font-size="{BODY_MIN_PX:.1f}" font-weight="600" class="fg-body">{esc(text)}</text>'
            f'</g>'
        )

    def _check_collisions(self) -> None:
        errors: list[str] = []
        for lname, lbox in self._label_boxes:
            for cname, cbox in self._card_boxes:
                if rects_overlap(lbox, cbox):
                    errors.append(f"{lname} {lbox} overlaps {cname} {cbox}")
            for zname, zbox in self._zone_pill_boxes:
                if rects_overlap(lbox, zbox):
                    errors.append(f"{lname} {lbox} overlaps {zname} {zbox}")
        for i in range(len(self._label_boxes)):
            for j in range(i + 1, len(self._label_boxes)):
                n1, b1 = self._label_boxes[i]
                n2, b2 = self._label_boxes[j]
                if rects_overlap(b1, b2):
                    errors.append(f"{n1} {b1} overlaps {n2} {b2}")
        if errors:
            raise RuntimeError(f"Collision(s) detected in '{self.title}':\n  " + "\n  ".join(errors))

    def render(self) -> str:
        self._check_collisions()
        markers = "".join(
            f'<marker id="arr-{c.lstrip("#").upper()}" viewBox="0 0 12 12" refX="10" refY="6" '
            f'markerWidth="10" markerHeight="10" markerUnits="userSpaceOnUse" orient="auto-start-reverse">'
            f'<path d="M 1 1.5 L 11 6 L 1 10.5 L 3.2 6 z" fill="{c}"/></marker>'
            for c in PALETTE
        )
        badge_w = est_width(self.badge, MONO_MIN_PX, bold=True, mono=True) + 26
        bx = self.w - 24 - badge_w

        legend_xml = ""
        if self.legend:
            lx = 28.0
            ly = self.h - 20.0
            items = []
            for color, label in self.legend:
                items.append(f'<circle cx="{lx:.0f}" cy="{ly - 4:.0f}" r="4.5" fill="{color}"/>')
                items.append(
                    f'<line x1="{lx + 9:.0f}" y1="{ly - 4:.0f}" x2="{lx + 26:.0f}" y2="{ly - 4:.0f}" '
                    f'stroke="{color}" stroke-width="2.2" stroke-dasharray="5 4" class="flow-line"/>'
                )
                items.append(
                    f'<text x="{lx + 33:.0f}" y="{ly + 1:.0f}" font-family="{FONT_SANS}" font-size="13.5" font-weight="600" class="fg-body">{esc(label)}</text>'
                )
                lx += 33 + est_width(label, 13.5, bold=True) + 18
            legend_xml = (
                f'<line x1="24" y1="{self.h - 44}" x2="{self.w - 24}" y2="{self.h - 44}" class="divider" stroke-width="1"/>'
                + "".join(items)
            )

        return f'''<svg xmlns="http://www.w3.org/2000/svg" width="{self.w}" height="{self.h}" viewBox="0 0 {self.w} {self.h}" text-rendering="geometricPrecision" shape-rendering="geometricPrecision" role="img" aria-labelledby="title desc">
  <title id="title">{esc(self.title)}</title>
  <desc id="desc">{esc(self.desc)}</desc>
  <defs>
    <pattern id="dotgrid" width="32" height="32" patternUnits="userSpaceOnUse">
      <circle cx="1.5" cy="1.5" r="1.1" class="grid-dot" opacity="0.45"/>
    </pattern>
    {markers}
    {"".join(self._defs)}
    <style>
      :root {{
        --bg: #0B111A;
        --border: #233247;
        --divider: #1E2C40;
        --card-bg: #111C2D;
        --card-bg-emph: #15243A;
        --chip-bg: #070D16;
        --pill-bg: #0B111A;
        --fg-title: #F8FAFC;
        --fg-body: #CBD5E1;
        --grid-dot: #233247;
        --badge-bg: #0F1C2E;
        --badge-fg: #7DD3FC;
      }}
      @media (prefers-color-scheme: light) {{
        :root:not([data-theme="dark"]) {{
          --bg: #F8FAFC;
          --border: #CBD5E1;
          --divider: #E2E8F0;
          --card-bg: #FFFFFF;
          --card-bg-emph: #F1F5F9;
          --chip-bg: #F1F5F9;
          --pill-bg: #FFFFFF;
          --fg-title: #0F172A;
          --fg-body: #334155;
          --grid-dot: #CBD5E1;
          --badge-bg: #EFF6FF;
          --badge-fg: #0369A1;
        }}
      }}
      :root[data-theme="light"] {{
        --bg: #F8FAFC;
        --border: #CBD5E1;
        --divider: #E2E8F0;
        --card-bg: #FFFFFF;
        --card-bg-emph: #F1F5F9;
        --chip-bg: #F1F5F9;
        --pill-bg: #FFFFFF;
        --fg-title: #0F172A;
        --fg-body: #334155;
        --grid-dot: #CBD5E1;
        --badge-bg: #EFF6FF;
        --badge-fg: #0369A1;
      }}
      .canvas-bg {{ fill: var(--bg); }}
      .canvas-border {{ stroke: var(--border); }}
      .divider {{ stroke: var(--divider); }}
      .card-bg {{ fill: var(--card-bg); }}
      .card-bg-emph {{ fill: var(--card-bg-emph); }}
      .chip-bg {{ fill: var(--chip-bg); }}
      .pill-bg {{ fill: var(--pill-bg); }}
      .fg-title {{ fill: var(--fg-title); }}
      .fg-body {{ fill: var(--fg-body); }}
      .grid-dot {{ fill: var(--grid-dot); }}
      .badge-bg {{ fill: var(--badge-bg); }}
      .badge-fg {{ fill: var(--badge-fg); }}
      .flow-line, .flow-line.slow {{
        animation: ef-flow 1.6s linear infinite;
        animation-play-state: paused;
      }}
      .animate-flow .flow-line {{ animation-play-state: running; }}
      .animate-flow .flow-line.slow {{ animation-duration: 2.6s; animation-play-state: running; }}
      .packet {{ opacity: 0; }}
      .animate-flow .packet {{ opacity: 1; }}
      @keyframes ef-flow {{ to {{ stroke-dashoffset: -32; }} }}
      @media (prefers-reduced-motion: reduce) {{
        .flow-line, .flow-line.slow {{ animation: none !important; }}
        .packet {{ display: none !important; }}
      }}
    </style>
  </defs>

  <rect width="{self.w}" height="{self.h}" rx="14" class="canvas-bg"/>
  <rect x="1" y="1" width="{self.w - 2}" height="{self.h - 2}" rx="14" fill="url(#dotgrid)" class="canvas-border" stroke-width="1.5"/>
  <line x1="24" y1="88" x2="{self.w - 24}" y2="88" class="divider" stroke-width="1.2"/>

  <text x="24" y="42" font-family="{FONT_SANS}" font-size="22" font-weight="800" class="fg-title">{esc(self.title)}</text>
  <text x="24" y="69" font-family="{FONT_SANS}" font-size="{BODY_MIN_PX:.1f}" font-weight="500" class="fg-body">{esc(self.subtitle)}</text>

  <rect x="{bx:.0f}" y="24" width="{badge_w:.0f}" height="34" rx="17" class="badge-bg" stroke="#0284C7" stroke-opacity="0.65" stroke-width="1.4"/>
  <text x="{bx + badge_w / 2:.0f}" y="46" text-anchor="middle" font-family="{FONT_MONO}" font-size="{MONO_MIN_PX:.1f}" font-weight="700" class="badge-fg">{esc(self.badge)}</text>

  <g class="zones">{"".join(self._zones)}</g>
  <g class="flows">{"".join(self._flows)}</g>
  <g class="cards">{"".join(self._cards)}</g>
  <g class="packets">{"".join(self._packets)}</g>
  <g class="notes">{"".join(self._notes)}</g>
  <g class="labels">{"".join(self._labels)}</g>
  <g class="legend">{legend_xml}</g>
</svg>
'''


# 01 — Build Targets, Runtime Modes & WASI Boundary (1080 x 980)
def build_01() -> str:
    d = Diagram(
        1080,
        980,
        "01 · Build Targets & WASI Boundary",
        "One Go core compiled to the native binary and Cloudflare Workers WASI reactor",
        "SINGLE GO ENGINE",
        "Shows how cmd/edgefetch native modes and cmd/edgefetch-wasm share one Go core across the linear-memory WASI bridge.",
        legend=[
            (AMBER, "Native Modes"),
            (CYAN, "Shared Go Core"),
            (VIOLET, "WASI RPC"),
            (ORANGE, "Cloudflare"),
            (EMERALD, "Outbound WSS"),
        ],
    )

    d.zone(24, 124, 312, 710, "Native Binary (CGO_ENABLED=0)", AMBER, "terminal")
    d.card(40, 162, 280, 112, "CLI & Stdio MCP", ["scrape, map, doctor, init", "8 local stdio MCP tools."], AMBER, "terminal", "cmd/edgefetch")
    d.card(40, 290, 280, 112, "HTTP Server & Hub", ["--mode=server (/fetch)", "--mode=hub (/v1, /mcp)."], CYAN, "server", "internal/hub/")
    d.card(40, 418, 280, 118, "Worker Node (Agent)", ["Zero inbound ports.", "Outbound wss:// + Chrome."], EMERALD, "bot", "internal/agent/", emphasis=True)
    d.card(40, 552, 280, 118, "OS & Network Layer", ["Mozilla roots, UID drop,", "HTTP/1.1 origin, CDP."], CORAL, "shield", "priv · browser · crawl")
    d.note(40, 696, 280, "Single static Go binary", AMBER, "check")

    d.zone(384, 124, 312, 710, "Shared Go Core (Native+WASI)", CYAN, "cpu")
    d.card(400, 162, 280, 118, "Extraction & Adapters", [f"{ADAPTER_TOTAL} YAML adapters, DSL v2,", "HTML to MD & PDF text."], VIOLET, "file-code", "extract · dsl · pdftext", emphasis=True)
    d.card(400, 296, 280, 118, "Policy & Classification", ["WAF/CAPTCHA/402 checks,", "public IP & IsPrivate rules."], CORAL, "shield", "classify · publichost", emphasis=True)
    d.card(400, 430, 280, 118, "MCP & Artifact Paging", ["20 hub tools, AAD prep,", "cursor-based search."], ROSE, "lock", "mcpfed · mcpserver")
    d.card(400, 564, 280, 118, "Domain Engines", ["agentloop, jobs, company,", "catalog & search fusion."], CYAN, "layers", "agentloop · jobs")
    d.note(400, 696, 280, "No net/http, tls or x509", CORAL, "eye-off")

    d.zone(744, 124, 312, 710, "Cloudflare Hub (128 MiB)", ORANGE, "cloud")
    d.card(760, 162, 280, 112, "Edge Gateway", ["Route dispatch, auth,", "admin & rate limits."], ORANGE, "zap", "hub/src/index.ts", emphasis=True)
    d.card(760, 290, 280, 112, "WASM Linear Bridge", ["Singleton WASI, 4 MiB in;", "evicts >64 MiB memory."], VIOLET, "code", "wasm-bridge.ts")
    d.card(760, 418, 280, 118, "WASI Reactor", ["48 MiB Go heap limit.", "Runs same Go core."], VIOLET, "wasm", "cmd/edgefetch-wasm", emphasis=True)
    d.card(760, 552, 280, 118, "WebCrypto + DO/D1/R2", ["AES-GCM outside WASM,", "AgentHubDO, D1 & R2."], ORANGE, "database", "storage · agent-hub-do")
    d.note(760, 696, 280, "Never fetches web pages", ORANGE, "shield")

    d.flow("M320,218 L400,218", "", 0, 0, AMBER)
    d.flow("M320,346 L400,346", "", 0, 0, CYAN)
    d.flow("M320,477 L400,477", "", 0, 0, EMERALD)
    d.flow("M320,611 L400,611", "", 0, 0, CORAL, dashed_slow=True)

    d.flow("M900,274 L900,290", "", 0, 0, VIOLET)
    d.flow("M900,402 L900,418", "", 0, 0, VIOLET, bidi=True)
    d.flow("M900,536 L900,552", "", 0, 0, ORANGE, bidi=True)

    d.flow("M760,468 L680,224", "", 0, 0, VIOLET)
    d.flow("M760,478 L680,364", "", 0, 0, VIOLET)
    d.flow("M760,488 L680,504", "", 0, 0, ROSE)

    d.flow(
        "M180,536 L180,874 L900,874 L900,670",
        "Outbound-only TLS 1.2+ WebSocket (/agent/ws) · zero inbound ports",
        540,
        874,
        EMERALD,
        bidi=True,
        dur=4.0,
    )
    return d.render()


# 02 — Functional Go Package Map (4 cmd/ + 54 internal/) (1080 x 1220)
def build_02() -> str:
    d = Diagram(
        1080,
        1220,
        "02 · Functional Go Package Map (58 Packages)",
        "Grouped by responsibility (workflows sit above crawl/extract); boundaries checked by go list",
        "58 PACKAGES · GO LIST",
        "Functional grouping of all 4 cmd/ targets and 54 internal/ packages verified by TestArchitectureDocCoversAllPackages and TestArchitectureImportBoundaries.",
        legend=[
            (AMBER, "Entrypoints"),
            (ORANGE, "Hub Control"),
            (ROSE, "Workflows"),
            (EMERALD, "Fleet & WS"),
            (CYAN, "Crawl & Net"),
            (CORAL, "Browser"),
            (VIOLET, "Extract & Leaves"),
        ],
    )

    d.zone(24, 124, 1032, 108, "1 · Entrypoints & Build Tools (4 cmd/ packages)", AMBER, "terminal")
    d.card(40, 148, 240, 70, "cmd/edgefetch", ["CLI, MCP, node, hub."], AMBER, "terminal")
    d.card(294, 148, 240, 70, "cmd/edgefetch-wasm", ["WASI reactor target."], VIOLET, "wasm")
    d.card(548, 148, 240, 70, "cmd/adaptercompile", ["YAML compiler CLI."], VIOLET, "file-code")
    d.card(802, 148, 240, 70, "cmd/adapterrecord", ["Fixture capture CLI."], AMBER, "radar")

    d.zone(24, 276, 1032, 108, "2 · Hub Control Plane, Auth & MCP Federation (11 packages)", ORANGE, "server")
    d.card(40, 300, 324, 70, "hub · hubauth · hubstore", ["Go Hub HTTP/MCP & disk."], ORANGE, "server")
    d.card(378, 300, 324, 70, "hubrules · mcpserver · mcpfed", ["Policies, schemas & vault."], ROSE, "lock")
    d.card(716, 300, 324, 70, "hubpages · hubevent · compat · tenant · callerinput", ["Pages, audit, shims, privacy."], ORANGE, "users")

    d.zone(24, 428, 1032, 108, "3 · Domain Workflows & Search (6 packages)", ROSE, "layers")
    d.card(40, 452, 324, 70, "agentloop", ["Multi-step LLM research."], ROSE, "bot")
    d.card(378, 452, 324, 70, "websearch · rerank", ["RRF fusion & reranking."], ROSE, "search")
    d.card(716, 452, 324, 70, "jobs · company · catalog", ["ATS, profiles & stores."], ROSE, "layers")

    d.zone(24, 580, 1032, 108, "4 · Fleet Scheduling & Wire Transport (6 packages)", EMERALD, "network")
    d.card(40, 604, 324, 70, "agent · fleet", ["Outbound node & slots."], EMERALD, "bot")
    d.card(378, 604, 324, 70, "nodecall · noderequest", ["Nonces & job envelopes."], EMERALD, "zap")
    d.card(716, 604, 324, 70, "ws · uploadclaim", ["TLS 1.2+ WS & uploads."], EMERALD, "network")

    d.zone(24, 732, 1032, 108, "5 · Crawl, Politeness & Network Security (11 packages)", CYAN, "globe")
    d.card(40, 756, 324, 70, "crawl · crawljob · fetchtool", ["Batch fetch & redirects."], CYAN, "globe")
    d.card(378, 756, 324, 70, "politeness · publichost · socks5", ["Locks, robots & dial hook."], CORAL, "shield")
    d.card(716, 756, 324, 70, "botauth · fallbackroots · weburl · pathpattern · hostgaps", ["RFC 9421, roots, URLs."], CYAN, "key")

    d.zone(24, 884, 1032, 108, "6 · Headless Browser & Classifiers (3 packages)", CORAL, "browser")
    d.card(40, 908, 324, 70, "internal/browser", ["Stdio CDP & CONNECT proxy."], CORAL, "browser")
    d.card(378, 908, 324, 70, "internal/trackerlist", ["EasyPrivacy subresource block."], CORAL, "filter")
    d.card(716, 908, 324, 70, "internal/classify", ["WAF, CAPTCHA, 402 & JS."], CORAL, "stop")

    d.zone(24, 1036, 1032, 118, "7 · Adapters, Extractors & Shared Leaves (17 packages)", VIOLET, "file-code")
    d.card(40, 1060, 240, 80, "extract · dsl · adaptercompile", [f"{ADAPTER_TOTAL} YAML & 64-LRU."], VIOLET, "file-code")
    d.card(294, 1060, 240, 80, "pdftext · docformat · charset", ["PDF, feeds, OpenAPI."], VIOLET, "archive")
    d.card(548, 1060, 240, 80, "htmlquote · inlinebody · passages · pagechange · ingest", ["Clean, cap & BM25."], VIOLET, "search")
    d.card(802, 1060, 240, 80, "storagekeys · artifact* · priv · release · otel · otlp · errorreport", ["Blobs, UID, OTLP."], ROSE, "database")

    # Route inter-group arrows on right side (x>=760) to stay completely clear of Zone Header Pills (left side).
    d.flow("M880,232 L880,276", "", 0, 0, AMBER)
    d.flow("M880,384 L880,428", "", 0, 0, ORANGE)
    d.flow("M880,536 L880,580", "", 0, 0, ROSE)
    d.flow("M880,688 L880,732", "", 0, 0, EMERALD)
    d.flow("M880,840 L880,884", "", 0, 0, CYAN)
    d.flow("M880,992 L880,1036", "", 0, 0, CORAL)

    return d.render()


# 03 — Cloudflare Hub <-> AgentHubDO <-> Go Node (1080 x 900)
def build_03() -> str:
    d = Diagram(
        1080,
        900,
        "03 · Hub ↔ AgentHubDO ↔ Go Node",
        "Secrets, OAuth, storage, and LLM keys stay on the Hub — nodes fetch public pages only",
        "OUTBOUND WSS · ZERO PORTS",
        "Shows Path A (high-level relay) and Path B (batch dispatch) between callers, Cloudflare Workers, AgentHubDO, and Go worker nodes.",
        legend=[
            (AMBER, "Caller"),
            (ORANGE, "Hub"),
            (CYAN, "Path A: Relay"),
            (VIOLET, "Path B: Dispatch"),
            (EMERALD, "WS Control"),
            (CORAL, "Public Web"),
        ],
    )

    d.zone(20, 124, 212, 700, "Callers", AMBER, "users")
    d.zone(268, 124, 412, 700, "Cloudflare Hub", ORANGE, "cloud")
    d.zone(724, 124, 198, 700, "Go Node (NAT)", EMERALD, "bot")
    d.zone(956, 124, 104, 700, "Web", CORAL, "globe")

    d.card(34, 178, 184, 122, "AI MCP Clients", ["Claude, ChatGPT,", "Gemini, Cursor."], AMBER, "bot", "/mcp (OAuth)")
    d.card(34, 342, 184, 122, "REST & SDKs", ["TS, Python, Go", "and curl clients."], AMBER, "code", "/v1/* · /fetch")
    d.card(34, 506, 184, 122, "Admin Console", ["Fleet, keys, vault", "and audit logs."], AMBER, "shield", "/admin")

    d.card(284, 166, 164, 120, "Edge Gateway", ["Auth, scopes,", "cache lookup."], ORANGE, "zap", "index.ts", emphasis=True)
    d.card(504, 166, 160, 120, "AgentHubDO", ["Sticky host 30m,", "1-4 job slots."], ORANGE, "cpu", "agent-hub-do", emphasis=True)

    d.card(284, 326, 164, 120, "Path A: Relay", ["/v1/scrape, /map,", "/jobs, /interact."], CYAN, "git-branch", "node-relay.ts", emphasis=True)
    d.card(504, 326, 160, 120, "Keyed APIs", ["Search, Cohere,", "BYO-LLM keys."], ROSE, "key", "web-search.ts")

    d.card(284, 486, 164, 120, "Path B: Dispatch", ["Raw /fetch &", "artifact sets."], VIOLET, "layers", "fetch-dispatch")
    d.card(504, 486, 160, 120, "Artifact Gate", ["jobNonce check,", "SHA-256 hash."], ROSE, "lock", "artifact-upload")

    d.card(284, 646, 380, 108, "R2 + D1 Storage & Workflows", ["R2 blobs & 1 MiB blocks · D1 META & FTS5."], ORANGE, "database", "storage.ts · crawl-job.ts")
    d.note(284, 768, 380, "No node? 503 no_agents — never Worker IP.", CORAL, "stop")

    d.card(736, 166, 174, 120, "WS Client", ["wss://hub/agent/ws", "1 MiB frames."], EMERALD, "network", "ws/client.go", emphasis=True)
    d.card(736, 326, 174, 120, "Relay Hub", ["Runs tools in Go", "off hub keys."], CYAN, "server", "agent/relay.go", emphasis=True)
    d.card(736, 486, 174, 120, "Batch Runner", ["Up to 4 hosts,", "PUT gzip to R2."], VIOLET, "bot", "agent/agent.go")
    d.card(736, 646, 174, 108, "Fetch + CDP", ["robots.txt, SSRF,", f"{ADAPTER_TOTAL} adapters."], CORAL, "shield", "crawl · browser")

    d.card(966, 290, 84, 150, "APIs", ["Keyed", "hub", "only."], ROSE, "key")
    d.card(966, 520, 84, 180, "Sites", ["Public", "HTTPS", "only."], CORAL, "globe")

    d.flow("M218,226 L284,226", "", 0, 0, AMBER, bidi=True)
    d.flow("M218,386 L284,386", "", 0, 0, AMBER, bidi=True)
    d.flow("M218,566 L284,566", "", 0, 0, AMBER)

    # Clear 56px gutter between Edge Gateway / AgentHubDO (x=448..504)
    d.flow("M448,226 L504,226", "", 0, 0, ORANGE)
    d.flow("M448,386 L504,386", "", 0, 0, ROSE)
    d.flow("M366,286 L366,326", "", 0, 0, CYAN)
    d.flow("M366,606 L366,646", "", 0, 0, ORANGE, bidi=True)
    d.flow("M584,606 L584,646", "", 0, 0, ROSE)

    d.flow("M736,226 L664,226", "", 0, 0, EMERALD, bidi=True)
    d.flow("M664,386 L736,386", "", 0, 0, CYAN, bidi=True)
    d.flow("M664,546 L736,546", "", 0, 0, VIOLET, bidi=True)
    d.flow("M910,690 L966,610", "", 0, 0, CORAL, bidi=True)
    d.flow("M664,340 L702,340 L702,150 L1008,150 L1008,290", "Hub-only APIs", 1052, 215, ROSE, pill_align="right")

    return d.render()


# 04 — Life of a Scrape Request & Adapter-First Pipeline (1080 x 1160)
def build_04() -> str:
    d = Diagram(
        1080,
        1160,
        "04 · Scrape Request & Adapter-First Pipeline",
        "Manual redirect hops, adapter priority, post-DNS peer checks, and final challenge stops",
        "ADAPTER FIRST · POST-DNS GUARDED",
        "Decision flow tracing a scrape URL from cache check through robots.txt, post-DNS peer validation, adapters, challenge stops, Chromium, and sanitization.",
        legend=[
            (AMBER, "Redirect"),
            (CYAN, "Cache / HTTP"),
            (CORAL, "Guard / Stop"),
            (VIOLET, "Adapter / JS"),
            (EMERALD, "Output"),
        ],
    )

    d.zone(24, 124, 1000, 184, "Stage 1 · Cache, URL Pre-Check & Host Politeness", CYAN, "clock")
    d.zone(24, 356, 1000, 184, "Stage 2 · Adapter Routing, Post-DNS Fetch & Redirects", ORANGE, "globe")
    d.zone(24, 588, 1000, 184, "Stage 3 · Classification, Challenge Stop & Fallback", VIOLET, "file-code")
    d.zone(24, 820, 1000, 196, "Stage 4 · Generic Extractors, Sanitization & Paging", EMERALD, "check")

    # Stage 1: 4 cards x 232 (gap 13)
    d.card(38, 162, 232, 128, "1. Cache & ETag", ["pipelineVersion key.", "304 in ~35 ms."], CYAN, "database", "cache")
    d.card(284, 162, 232, 128, "2. PublicHTTPS", ["https://:443 only;", "no IP literals."], CORAL, "lock", "PublicHTTPS")
    d.card(530, 162, 232, 128, "3. Host Lock", ["1/host channel lock,", "pacing & penalty."], CYAN, "clock", "politeness")
    d.card(776, 162, 232, 128, "4. robots.txt", ["1 MiB file · 4 MiB", "scan + Content-Signal."], CORAL, "shield", "robots.go", emphasis=True)

    # Stage 2
    d.card(38, 394, 232, 128, "5. API Twin?", ["Maps URL to official", "JSON/XML/CSV API."], VIOLET, "zap", "ResolveTwin")
    d.card(284, 394, 232, 128, "6. HTML Adapter?", ["Site adapter check", "before fallback."], VIOLET, "file-code", "HTMLAdapter", emphasis=True)
    d.card(530, 394, 232, 128, "7. HTTP + Dial Hook", ["RejectNonPublicPeer", "AFTER DNS lookup."], CORAL, "shield", "HTTP/1.1 def.", emphasis=True)
    d.card(776, 394, 232, 128, "8. Manual 3xx", ["Strips auth headers;", "blocks downgrade."], AMBER, "git-branch", "crawl.go")

    # Stage 3
    d.card(38, 626, 232, 128, "9. Classifier", ["WAF, CAPTCHA, login,", "402 or thin JS shell."], CORAL, "filter", "classify")
    d.card(284, 626, 232, 128, "FINAL Stop", ["Never retried on", "another node."], CORAL, "stop", "challenge_final", emphasis=True)
    d.card(530, 626, 232, 128, "10. Adapter / MD", ["Site adapter first;", "then .md companion."], VIOLET, "file-code", "llms_scrape", emphasis=True)
    d.card(776, 626, 232, 128, "11. Chromium JS", ["Thin JS shell when", "renderMode allows."], VIOLET, "browser", "browser")

    # Stage 4: 3 wide cards x 312 (gap 18)
    d.card(38, 862, 312, 134, "12. Generic Extractors", ["HTML→MD, bounded PDF,", "RSS/Atom, OpenAPI."], CYAN, "code", "docformat · pdftext")
    d.card(368, 862, 312, 134, "13. Sanitizer", ["Strips hidden text, escapes", "< outside fences, flags PI."], CORAL, "eye-off", "SanitizeMarkdown", emphasis=True)
    d.card(698, 862, 312, 134, "14. Store & Return", ["40 KB cap + nextCall.", "Slices re-sanitized."], EMERALD, "check", "artifactpage", emphasis=True)

    # Outer right-margin bypass p1 from Card 1 (Cache HIT/304) directly down to Card 14 (Store & Return)!
    d.flow(
        "M154,162 L154,104 L1052,104 L1052,929 L1010,929",
        "Cache HIT / 304 → skip to step 14",
        720,
        104,
        EMERALD,
        dashed_slow=True,
    )

    # Sequential intra-stage connectors (no cramped 1-word gutter pills!)
    d.flow("M270,226 L284,226", "", 0, 0, CYAN)
    d.flow("M516,226 L530,226", "", 0, 0, CORAL)
    d.flow("M762,226 L776,226", "", 0, 0, CYAN)

    d.flow("M892,290 L892,332 L154,332 L154,394", "robots allowed", 720, 332, EMERALD)

    d.flow("M270,458 L284,458", "", 0, 0, VIOLET)
    d.flow("M516,458 L530,458", "", 0, 0, VIOLET)
    d.flow("M762,458 L776,458", "", 0, 0, AMBER)
    d.flow("M892,522 L892,564 L154,564 L154,626", "HTTP response", 720, 564, CYAN)

    d.flow("M270,690 L284,690", "", 0, 0, CORAL)
    d.flow("M154,754 L154,796 L646,796 L646,754", "200 OK → extract", 514, 796, EMERALD, pill_align="left")
    d.flow("M762,690 L776,690", "", 0, 0, VIOLET)

    d.flow("M646,754 L646,842 L524,842 L524,862", "", 0, 0, VIOLET)
    d.flow("M892,754 L892,806 L194,806 L194,862", "", 0, 0, CYAN)

    d.flow("M350,929 L368,929", "", 0, 0, CYAN)
    d.flow("M680,929 L698,929", "", 0, 0, EMERALD)

    d.note(24, 1044, 1000, "Redirect hops (step 8) loop back to step 2 (URL + lock + robots + post-DNS peer check).", AMBER, "git-branch")
    return d.render()


# 05 — Declarative YAML Adapter Pipeline (1080 x 840)
def build_05() -> str:
    d = Diagram(
        1080,
        840,
        "05 · Declarative YAML Adapter Pipeline",
        "YAML definitions compiled into compiled.json.gz, lazily decoded via 64-entry LRU",
        f"{ADAPTER_TOTAL} ADAPTERS · {ADAPTER_WORKS} KEYLESS",
        f"Build-time compilation and runtime lazy-decoding pipeline for {ADAPTER_TOTAL} declarative YAML site adapters executing in the 3-stage DSL v2 engine.",
        legend=[
            (AMBER, "Build / Regen"),
            (VIOLET, "Lazy Decode"),
            (CYAN, "DSL v2 Engine"),
            (CORAL, "Safety Caps"),
            (EMERALD, "Output"),
        ],
    )

    d.zone(24, 128, 316, 616, "Build / Regen (generate.sh)", AMBER, "code")
    d.zone(382, 128, 316, 616, "Match & Lazy Decode", VIOLET, "zap")
    d.zone(740, 128, 316, 616, "3-Stage DSL v2 Engine", CYAN, "layers")

    d.card(40, 174, 284, 130, f"{ADAPTER_TOTAL} adapter.yaml", ["Pure data; rejects YAML", "anchors, aliases & tags."], AMBER, "file-code", "adapters/*/*")
    d.card(40, 344, 284, 130, "Compiler & Validator", ["Schema, route order,", "regex & golden checks."], AMBER, "check", "adaptercompile", emphasis=True)
    d.card(40, 514, 284, 130, "Embedded Bundle", ["Gzipped JSON built into", "Go & WASI binaries."], VIOLET, "archive", "compiled.json.gz", emphasis=True)
    d.note(40, 678, 284, f"{ADAPTER_WORKS} work · {ADAPTER_KEY} key · {ADAPTER_BLOCKED} WAF", EMERALD, "check")

    d.card(398, 174, 284, 130, "Host & Path Router", ["Exact sites first; generic", "platforms fallback after."], VIOLET, "radar", "ResolveTwin")
    d.card(398, 344, 284, 130, "64 KiB Probe Screen", ["Checks probeContains", "before full decode."], CORAL, "filter", "lazy_screen.go", emphasis=True)
    d.card(398, 514, 284, 130, "64-Entry Lazy LRU", ["Raw JSON until first hit", "for 128 MiB isolates."], VIOLET, "database", "dsl/lazy.go", emphasis=True)
    d.note(398, 678, 284, f"{ADAPTER_ROBOTS} robots · {ADAPTER_BROKEN} broken", CORAL, "stop")

    d.card(756, 174, 284, 130, "1 · Source Readers", ["JSON, HTML DOM, 512 KiB", "hydration, RSS, CSV."], CYAN, "archive", "readers_*.go")
    d.card(756, 344, 284, 130, "2 · Ops & Variants", ["Transforms, <=2,000 rows,", "variants[].when."], CYAN, "git-branch", "ops_*.go", emphasis=True)
    d.card(756, 514, 284, 130, "3 · Sanitized Emitter", ["Cleans titles, cells,", "links & JSON records."], EMERALD, "check", "emitter.go", emphasis=True)
    d.note(756, 678, 284, "No secrets or net access", CORAL, "shield")

    d.flow("M182,304 L182,344", "", 0, 0, AMBER)
    d.flow("M182,474 L182,514", "", 0, 0, VIOLET)
    d.flow("M324,579 L362,579 L362,239 L398,239", "", 0, 0, VIOLET)
    d.flow("M540,304 L540,344", "", 0, 0, VIOLET)
    d.flow("M540,474 L540,514", "", 0, 0, CORAL)
    d.flow("M682,579 L720,579 L720,239 L756,239", "", 0, 0, CYAN)
    d.flow("M898,304 L898,344", "", 0, 0, CYAN)
    d.flow("M898,474 L898,514", "", 0, 0, EMERALD)

    return d.render()


# 06 — Chromium Confinement & OS Privilege Drop (1080 x 920)
def build_06() -> str:
    d = Diagram(
        1080,
        920,
        "06 · Chromium Confinement & Privilege Drop",
        "Untrusted JS and browser requests never see hub secrets, debug ports, or private networks",
        "UID 65532 · STDIO CDP",
        "Confinement layers showing root-to-65532 privilege drop, inner Chromium userns sandbox vs container MAC fallback, and loopback CONNECT proxy.",
        legend=[
            (AMBER, "Startup"),
            (CORAL, "Security Gate"),
            (VIOLET, "Chromium"),
            (CYAN, "Loopback Proxy"),
            (EMERALD, "Public Web"),
        ],
    )

    d.zone(24, 128, 316, 628, "1 · OS Startup & UID Drop", AMBER, "lock")
    d.zone(382, 128, 316, 628, "2 · Browser Isolation", CORAL, "browser")
    d.zone(740, 128, 316, 628, "3 · Network Proxy Gate", CYAN, "shield")

    d.card(40, 174, 284, 124, "Root Startup (HAOS)", ["Only to lock /data secrets", "or bind a privileged port."], AMBER, "key", "cmd/edgefetch")
    d.card(40, 326, 284, 134, "Irreversible Drop", ["NO_NEW_PRIVS=1, UID 65532,", "PR_SET_DUMPABLE=0 last."], CORAL, "shield", "priv_linux.go", emphasis=True)
    d.card(40, 488, 284, 140, "All-in-One Split", ["No hub secrets (worker", "token only; scrubbed", "before Chrome)."], AMBER, "server", "all-in-one.sh")

    d.card(398, 174, 284, 124, "Scrubbed Env & Pipes", ["Minimal env (no tokens).", "CDP over stdio pipes."], VIOLET, "terminal", "browser_process")
    d.card(398, 326, 284, 134, "Inner userns Sandbox", ["On with seccomp profile;", "off shares UID 65532."], CORAL, "shield", "chromium-sandbox", emphasis=True)
    d.card(398, 488, 284, 140, "Container MAC & Guards", ["AppArmor/seccomp, pre-JS", "challenge abort, no QUIC", "or WebRTC."], CORAL, "stop", "challenge_guard", emphasis=True)

    d.card(756, 174, 284, 124, "127.0.0.1 Proxy", ["All navigation, XHR &", "assets route via Go."], CYAN, "network", "browser/proxy.go", emphasis=True)
    d.card(756, 326, 284, 134, "Post-DNS Peer Gate", ["Blocks RFC 1918, CGNAT,", "metadata, IPv6 non-global."], CORAL, "shield", "RejectNonPublic", emphasis=True)
    d.card(756, 488, 284, 140, "Public Internet Only", ["Verified public IPs;", "re-checks final URL +", "robots post-navigate."], EMERALD, "globe", "2000::/3 IPv6")

    d.note(24, 788, 1032, "CI verifies AppArmor enforce, UID 65532, unreadable /data, and seccomp sandbox ON on every code PR.", EMERALD, "check")

    d.flow("M182,298 L182,326", "", 0, 0, AMBER)
    d.flow("M182,488 L182,460", "", 0, 0, AMBER)
    d.flow("M324,393 L362,393 L362,236 L398,236", "", 0, 0, CORAL)
    d.flow("M540,298 L540,326", "", 0, 0, VIOLET)
    d.flow("M540,460 L540,488", "", 0, 0, CORAL)
    d.flow("M682,558 L720,558 L720,236 L756,236", "", 0, 0, CYAN)
    d.flow("M898,298 L898,326", "", 0, 0, CYAN)
    d.flow("M898,460 L898,488", "", 0, 0, EMERALD)

    return d.render()


# 07 — Storage, Tenant Isolation & Vault AAD Cryptography (1080 x 920)
def build_07() -> str:
    d = Diagram(
        1080,
        920,
        "07 · Storage, Tenant Isolation & Vault Crypto",
        "Public vs private/<userId>/ namespaces, SHA-256 upload checks, and AAD-bound AES-256-GCM",
        "PER-TENANT KEYS · AES-256-GCM AAD",
        "Shows how both the Cloudflare Hub and self-hosted Go Hub enforce callerinput.IsPrivate, SHA-256 verification, and AAD-bound vault encryption.",
        legend=[
            (AMBER, "Principal"),
            (EMERALD, "Public"),
            (ROSE, "Private / Vault"),
            (ORANGE, "CF Store"),
            (CYAN, "Go Store"),
            (CORAL, "Hash Gate"),
        ],
    )

    d.zone(24, 128, 316, 628, "Identity & Namespace", AMBER, "users")
    d.zone(382, 128, 316, 628, "Cloudflare & Go Storage", ORANGE, "database")
    d.zone(740, 128, 316, 628, "Integrity & Vault Crypto", ROSE, "lock")

    d.card(40, 174, 284, 124, "Caller Auth", ["Token, named keys, or", "OAuth 2.1 + rotating RT."], AMBER, "key", "oauth · hubauth")
    d.card(40, 326, 284, 134, "IsPrivate Gate", ["Forces private on headers,", "cookies, keys, non-owner."], CORAL, "eye-off", "callerinput", emphasis=True)
    d.card(40, 488, 284, 140, "Separate Prefixes", ["raw/ & tmp/ (shared) vs", "private/<userId>/ (404", "on cross-tenant read)."], ROSE, "lock", "storagekeys", emphasis=True)

    d.card(398, 174, 284, 124, "R2 Blobs & Blocks", ["Gzipped md:<sha256> and", "1 MiB artifact sets."], ORANGE, "archive", "storage.ts")
    d.card(398, 326, 284, 134, "D1 META & FTS5", ["Cache, vault, OAuth and", "quoted FTS5 search."], ORANGE, "database", "d1-schema.ts")
    d.card(398, 488, 284, 140, "Go Hub Disk Store", ["Content-addressed files", "and embedded BM25", "collection index."], CYAN, "server", "hub/hubstore")

    d.card(756, 174, 284, 124, "SHA-256 Upload Gate", ["Decompresses & hashes", "before marking verified."], CORAL, "shield", "artifact-upload", emphasis=True)
    d.card(756, 326, 284, 134, "AES-256-GCM Vault", ["HKDF-SHA256 + AAD on", "(userId, rowId, origin)."], ROSE, "lock", "vault_envelope", emphasis=True)
    d.card(756, 488, 284, 140, "Activity Redaction", ["Strips URL query params", "before writing activity", "or fetch history logs."], AMBER, "eye-off", "activity-log.ts")

    d.note(24, 788, 1032, "VAULT_MASTER_KEY must be high-entropy random bytes (openssl rand -hex 32) and cannot be overridden in /admin.", ROSE, "shield")

    d.flow("M182,298 L182,326", "", 0, 0, AMBER)
    d.flow("M182,460 L182,488", "", 0, 0, ROSE)
    d.flow("M324,558 L362,558 L362,236 L398,236", "", 0, 0, EMERALD)
    d.flow("M324,578 L398,578", "", 0, 0, CYAN)
    d.flow("M682,236 L756,236", "", 0, 0, CORAL, bidi=True)
    d.flow("M682,393 L756,393", "", 0, 0, ROSE, bidi=True)
    d.flow("M682,558 L756,558", "", 0, 0, AMBER)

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
