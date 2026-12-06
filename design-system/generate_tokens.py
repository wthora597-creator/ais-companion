#!/usr/bin/env python3
"""
Generate platform design tokens, SVG symbol modules, Windows .ico, and Android vector drawables
from design-system/tokens.json and design-system/bionic-symbols.json.
Zero external dependencies (Python 3 stdlib only).
"""
from __future__ import annotations

import json
import math
import struct
import zlib
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DS = ROOT / "design-system"


def load_tokens() -> dict:
    return json.loads((DS / "tokens.json").read_text(encoding="utf-8"))


def load_symbols() -> dict:
    return json.loads((DS / "bionic-symbols.json").read_text(encoding="utf-8"))


def resolve_ref(tokens: dict, value):
    if isinstance(value, str) and value.startswith("{") and value.endswith("}"):
        cur = tokens
        for part in value[1:-1].split("."):
            cur = cur[part]
        return cur
    return value


def camel_to_kebab(name: str) -> str:
    out = []
    for ch in name:
        if ch.isupper():
            out.append("-" + ch.lower())
        else:
            out.append(ch)
    return "".join(out)


def generate_desktop_css(tokens: dict) -> str:
    f = tokens["foundation"]
    s = tokens["semantic"]
    c = tokens["components"]
    p = tokens["platformOverrides"]["desktop"]

    lines = [
        "/* AUTO-GENERATED from design-system/tokens.json — DO NOT EDIT MANUALLY */",
        ":root {",
        "  /* Foundation: Color */",
    ]
    for k, v in f["color"].items():
        lines.append(f"  --mb-f-{camel_to_kebab(k)}: {v};")
    lines.append("")
    lines.append("  /* Semantic Tokens */")
    for k, v in s.items():
        lines.append(f"  --mb-{camel_to_kebab(k)}: {resolve_ref(tokens, v)};")
    lines.append("")
    lines.append("  /* Typography */")
    t = f["typography"]
    lines.append(f"  --mb-font-display: {t['familyDisplay']};")
    lines.append(f"  --mb-font-body: {t['familyBody']};")
    lines.append(f"  --mb-font-mono: {t['familyMono']};")
    lines.append(f"  --mb-text-editorial-xl: {t['sizeEditorialXl']}px;")
    lines.append(f"  --mb-text-editorial-lg: {t['sizeEditorialLg']}px;")
    lines.append(f"  --mb-text-section: {t['sizeSection']}px;")
    lines.append(f"  --mb-text-body: {p['bodySize']}px;")
    lines.append(f"  --mb-text-caption: {t['sizeCaption']}px;")
    lines.append(f"  --mb-text-micro: {t['sizeMicro']}px;")
    lines.append(f"  --mb-leading-tight: {t['lineHeightTight']};")
    lines.append(f"  --mb-leading-normal: {t['lineHeightNormal']};")
    lines.append(f"  --mb-leading-relaxed: {t['lineHeightRelaxed']};")
    lines.append(f"  --mb-tracking-editorial: {t['trackingEditorial']};")
    lines.append(f"  --mb-tracking-index: {t['trackingIndex']};")
    lines.append("")
    lines.append("  /* Spacing & Geometry */")
    for k, v in f["spacing"].items():
        lines.append(f"  --mb-space-{k}: {v}px;")
    for k, v in f["radius"].items():
        lines.append(f"  --mb-radius-{k}: {v}px;")
    lines.append("")
    lines.append("  /* Engraved Borders & Shallow Relief */")
    b = f["border"]
    lines.append(f"  --mb-border-groove: {b['groove']};")
    lines.append(f"  --mb-border-etched: {b['etched']};")
    lines.append(f"  --mb-border-etched-strong: {b['etchedStrong']};")
    lines.append(f"  --mb-border-accent: {b['accent']};")
    lines.append(f"  --mb-border-accent-strong: {b['accentStrong']};")
    lines.append(f"  --mb-border-cavity: {b['cavityBottom']};")
    e = f["elevation"]
    lines.append(f"  --mb-relief-sm: {e['reliefSm']};")
    lines.append(f"  --mb-relief-md: {e['reliefMd']};")
    lines.append(f"  --mb-relief-sugilite: {e['reliefSugilite']};")
    lines.append(f"  --mb-recessed: {e['recessed']};")
    lines.append(f"  --mb-gleam-pulse: {e['gleamPulse']};")
    lines.append("")
    lines.append("  /* Mechanical Rhythm Motion */")
    m = f["motion"]
    lines.append(f"  --mb-dur-snap: {m['durationSnapMs']}ms;")
    lines.append(f"  --mb-dur-transition: {m['durationTransitionMs']}ms;")
    lines.append(f"  --mb-dur-gleam: {m['durationGleamMs']}ms;")
    lines.append(f"  --mb-ease-mechanical: {m['easingMechanical']};")
    lines.append(f"  --mb-ease-decel: {m['easingDecel']};")
    lines.append("")
    lines.append("  /* Desktop Component Metrics */")
    lines.append(f"  --mb-rail-width: {c['navRailWidth']}px;")
    lines.append(f"  --mb-rail-compact-width: {c['navRailCompactWidth']}px;")
    lines.append(f"  --mb-control-height: {c['controlHeightDesktop']}px;")
    lines.append(f"  --mb-input-height: {c['inputHeightDesktop']}px;")
    lines.append(f"  --mb-outer-pad: {p['outerPadding']}px;")
    lines.append("}")
    lines.append("")
    return "\n".join(lines)


def generate_desktop_symbols_ts(symbols: dict) -> str:
    payload = json.dumps(symbols["symbols"], ensure_ascii=False, indent=2)
    return (
        "// AUTO-GENERATED from design-system/bionic-symbols.json — DO NOT EDIT MANUALLY\n"
        "export interface BionicElement {\n"
        "  tag: 'path' | 'circle' | 'line' | 'polygon' | 'rect';\n"
        "  attrs: Record<string, string>;\n"
        "}\n\n"
        "export interface BionicSymbolSpec {\n"
        "  id: string;\n"
        "  index?: string;\n"
        "  title: string;\n"
        "  motif?: string;\n"
        "  viewBox: string;\n"
        "  elements: BionicElement[];\n"
        "}\n\n"
        f"export const BIONIC_SYMBOLS: Record<string, BionicSymbolSpec> = {payload};\n"
    )


def hex_to_kotlin_color(hex_str: str) -> str:
    h = hex_str.lstrip("#")
    if len(h) == 6:
        return f"Color(0xFF{h.upper()})"
    if len(h) == 8:
        return f"Color(0x{h.upper()})"
    raise ValueError(f"Unsupported color: {hex_str}")


def generate_android_tokens_kt(tokens: dict) -> str:
    f = tokens["foundation"]["color"]
    s = tokens["semantic"]
    r = tokens["foundation"]["radius"]
    m = tokens["foundation"]["motion"]
    p = tokens["platformOverrides"]["mobile"]

    def sem_color(key: str) -> str:
        val = resolve_ref(tokens, s[key])
        if val.startswith("#"):
            return hex_to_kotlin_color(val)
        return val

    return f"""// AUTO-GENERATED from design-system/tokens.json — DO NOT EDIT MANUALLY
package app.ais.local.companion.ui.theme

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp

object MineralColors {{
    // Foundation Matte Ceramic Scale (70%)
    val Charcoal950 = {hex_to_kotlin_color(f['charcoal950'])}
    val Charcoal900 = {hex_to_kotlin_color(f['charcoal900'])}
    val Charcoal850 = {hex_to_kotlin_color(f['charcoal850'])}
    val Ceramic800 = {hex_to_kotlin_color(f['ceramic800'])}
    val Ceramic700 = {hex_to_kotlin_color(f['ceramic700'])}
    val Ceramic600 = {hex_to_kotlin_color(f['ceramic600'])}
    val Ceramic500 = {hex_to_kotlin_color(f['ceramic500'])}

    // Brand Sugilite Mineral Scale (10%)
    val Sugilite700 = {hex_to_kotlin_color(f['sugilite700'])}
    val Sugilite600 = {hex_to_kotlin_color(f['sugilite600'])}
    val Sugilite500 = {hex_to_kotlin_color(f['sugilite500'])}
    val Sugilite400 = {hex_to_kotlin_color(f['sugilite400'])}
    val MistViolet300 = {hex_to_kotlin_color(f['mistViolet300'])}
    val MistViolet200 = {hex_to_kotlin_color(f['mistViolet200'])}
    val BrandSurface = Color(0x2974518F)
    val BrandGleam = Color(0x42B39ACB)

    // Bone White & Mineral Ash Ink (20%)
    val Bone100 = {hex_to_kotlin_color(f['bone100'])}
    val Bone200 = {hex_to_kotlin_color(f['bone200'])}
    val Ash400 = {hex_to_kotlin_color(f['ash400'])}
    val Ash500 = {hex_to_kotlin_color(f['ash500'])}

    // Independent Semantic Status Colors
    val StatusOk = {sem_color('statusOk')}
    val StatusOkText = {sem_color('statusOkText')}
    val StatusOkSurface = {sem_color('statusOkSurface')}

    val StatusWarn = {sem_color('statusWarn')}
    val StatusWarnText = {sem_color('statusWarnText')}
    val StatusWarnSurface = {sem_color('statusWarnSurface')}

    val StatusError = {sem_color('statusError')}
    val StatusErrorText = {sem_color('statusErrorText')}
    val StatusErrorSurface = {sem_color('statusErrorSurface')}

    val StatusIdle = {sem_color('statusIdle')}
    val StatusIdleText = {sem_color('statusIdleText')}
    val StatusIdleSurface = {sem_color('statusIdleSurface')}

    // Engraved Grooves & Chamfer Highlights
    val Groove = Color(0x16E7E3E8)
    val Etched = Color(0x26E7E3E8)
    val ReliefTopEdge = Color(0x18E7E3E8)
    val CavityEdge = Color(0x9E08070B)
    val AccentRim = Color(0x6BB39ACB)
}}

object MineralMetrics {{
    val RadiusXs = {r['xs']}.dp
    val RadiusSm = {r['sm']}.dp
    val RadiusMd = {r['md']}.dp
    val RadiusLg = {r['lg']}.dp

    val OuterPadding = {p['outerPadding']}.dp
    val SectionGap = {p['sectionGap']}.dp
    val MinTouchTarget = {p['minTouchTargetDp']}.dp
    val BottomBarHeight = {p['bottomBarHeightDp']}.dp
    val NavRailThreshold = {p['navRailThresholdDp']}.dp

    const val DurationSnapMs = {m['durationSnapMs']}
    const val DurationTransitionMs = {m['durationTransitionMs']}
    const val DurationGleamMs = {m['durationGleamMs']}
}}
"""


# --- Pure-Python PNG-in-ICO Brand Icon Renderer (AIS Monolith Bloom) ---

def _blend(buf: bytearray, w: int, h: int, x: int, y: int, rgba: tuple[int, int, int, float]):
    if x < 0 or y < 0 or x >= w or y >= h:
        return
    r, g, b, a = rgba
    if a <= 0.0:
        return
    idx = (y * w + x) * 4
    dr, dg, db, da = buf[idx], buf[idx + 1], buf[idx + 2], buf[idx + 3] / 255.0
    out_a = a + da * (1.0 - a)
    if out_a <= 1e-6:
        return
    buf[idx] = int(min(255, (r * a + dr * da * (1.0 - a)) / out_a))
    buf[idx + 1] = int(min(255, (g * a + dg * da * (1.0 - a)) / out_a))
    buf[idx + 2] = int(min(255, (b * a + db * da * (1.0 - a)) / out_a))
    buf[idx + 3] = int(min(255, out_a * 255.0))


def _dist_seg(px: float, py: float, x1: float, y1: float, x2: float, y2: float) -> float:
    dx, dy = x2 - x1, y2 - y1
    l2 = dx * dx + dy * dy
    if l2 == 0.0:
        return math.hypot(px - x1, py - y1)
    t = max(0.0, min(1.0, ((px - x1) * dx + (py - y1) * dy) / l2))
    return math.hypot(px - (x1 + t * dx), py - (y1 + t * dy))


def _draw_line(buf: bytearray, size: int, p1, p2, width: float, rgb: tuple[int, int, int], alpha: float = 1.0):
    scale = size / 48.0
    x1, y1 = p1[0] * scale, p1[1] * scale
    x2, y2 = p2[0] * scale, p2[1] * scale
    half = max(0.65, (width * scale) / 2.0)
    min_x = max(0, int(min(x1, x2) - half - 2))
    max_x = min(size - 1, int(max(x1, x2) + half + 2))
    min_y = max(0, int(min(y1, y2) - half - 2))
    max_y = min(size - 1, int(max(y1, y2) + half + 2))
    for y in range(min_y, max_y + 1):
        for x in range(min_x, max_x + 1):
            d = _dist_seg(x + 0.5, y + 0.5, x1, y1, x2, y2)
            cov = max(0.0, min(1.0, half + 0.65 - d)) * alpha
            if cov > 0:
                _blend(buf, size, size, x, y, (rgb[0], rgb[1], rgb[2], cov))


def _draw_circle(buf: bytearray, size: int, cx: float, cy: float, r: float, rgb: tuple[int, int, int], fill: bool = True, stroke: float = 1.2, alpha: float = 1.0):
    scale = size / 48.0
    sx, sy, sr = cx * scale, cy * scale, r * scale
    half = max(0.6, (stroke * scale) / 2.0)
    pad = sr + half + 2
    for y in range(max(0, int(sy - pad)), min(size, int(sy + pad) + 1)):
        for x in range(max(0, int(sx - pad)), min(size, int(sx + pad) + 1)):
            d = math.hypot(x + 0.5 - sx, y + 0.5 - sy)
            if fill:
                cov = max(0.0, min(1.0, sr + 0.55 - d)) * alpha
            else:
                cov = max(0.0, min(1.0, half + 0.55 - abs(d - sr))) * alpha
            if cov > 0:
                _blend(buf, size, size, x, y, (rgb[0], rgb[1], rgb[2], cov))


def _point_in_oct(px: float, py: float, m: float, cut: float) -> float:
    """Signed distance approximation for chamfered octagon inside [m, 48-m]."""
    cx, cy = 24.0, 24.0
    ax, ay = abs(px - cx), abs(py - cy)
    half = 24.0 - m
    d_box = max(ax - half, ay - half)
    d_diag = ((ax + ay) - (2.0 * half - cut)) / math.sqrt(2.0)
    return max(d_box, d_diag)


def _render_brand_png(size: int) -> bytes:
    buf = bytearray(size * size * 4)
    scale = size / 48.0
    # 1. Matte ash-black chamfered ceramic monolith base (#1C1B20 with subtle top chamfer)
    for y in range(size):
        for x in range(size):
            px, py = (x + 0.5) / scale, (y + 0.5) / scale
            sd = _point_in_oct(px, py, 2.0, 9.5) * scale
            cov = max(0.0, min(1.0, 0.55 - sd))
            if cov > 0:
                # Subtle ceramic curvature luminance
                t = max(0.0, min(1.0, py / 48.0))
                r = int(38 - t * 12)
                g = int(35 - t * 10)
                b = int(44 - t * 14)
                _blend(buf, size, size, x, y, (r, g, b, cov))
                # Fine etched perimeter rim
                rim = max(0.0, min(1.0, 1.15 - abs(sd + 1.0 * scale)))
                if rim > 0:
                    _blend(buf, size, size, x, y, (179, 154, 203, rim * 0.42))

    bone = (231, 227, 232)
    sugilite = (116, 81, 143)
    mist = (179, 154, 203)

    # 2. Stem + lateral bionic branches
    _draw_line(buf, size, (24, 39), (24, 22), 2.1, bone, 0.92)
    _draw_line(buf, size, (18.5, 39), (29.5, 39), 1.8, bone, 0.72)
    _draw_line(buf, size, (24, 28), (14, 20), 1.9, bone, 0.88)
    _draw_line(buf, size, (14, 20), (14, 13.5), 1.9, bone, 0.88)
    _draw_line(buf, size, (24, 28), (34, 20), 1.9, bone, 0.88)
    _draw_line(buf, size, (34, 20), (34, 13.5), 1.9, bone, 0.88)
    _draw_line(buf, size, (24, 22), (24, 10.5), 2.2, mist, 1.0)

    # 3. Calibrated reticle ring
    _draw_circle(buf, size, 24, 22, 7.2, sugilite, fill=False, stroke=1.2, alpha=0.85)

    # 4. Central Sugilite crystal diamond
    for y in range(size):
        for x in range(size):
            px, py = (x + 0.5) / scale, (y + 0.5) / scale
            d_dia = (abs(px - 24.0) + abs(py - 22.0) - 4.6) * scale
            cov = max(0.0, min(1.0, 0.55 - d_dia))
            if cov > 0:
                _blend(buf, size, size, x, y, (sugilite[0], sugilite[1], sugilite[2], cov))
            rim = max(0.0, min(1.0, 0.9 - abs(d_dia)))
            if rim > 0:
                _blend(buf, size, size, x, y, (mist[0], mist[1], mist[2], rim * 0.95))

    # 5. Terminal mineral nodes
    _draw_circle(buf, size, 24, 10.2, 2.7, mist, fill=True, alpha=1.0)
    _draw_circle(buf, size, 14, 12.8, 2.3, bone, fill=True, alpha=0.95)
    _draw_circle(buf, size, 34, 12.8, 2.3, bone, fill=True, alpha=0.95)
    _draw_circle(buf, size, 24, 22, 1.5, bone, fill=True, alpha=0.95)

    # Encode PNG
    raw = bytearray()
    stride = size * 4
    for y in range(size):
        raw.append(0)
        raw.extend(buf[y * stride : (y + 1) * stride])

    def chunk(tag: bytes, data: bytes) -> bytes:
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF)

    ihdr = struct.pack(">IIBBBBB", size, size, 8, 6, 0, 0, 0)
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", zlib.compress(bytes(raw), 9)) + chunk(b"IEND", b"")


def write_windows_ico(dest: Path):
    sizes = [16, 24, 32, 48, 64, 256]
    pngs = [_render_brand_png(sz) for sz in sizes]
    header = struct.pack("<HHH", 0, 1, len(sizes))
    offset = 6 + 16 * len(sizes)
    entries = bytearray()
    for sz, png in zip(sizes, pngs):
        dim = 0 if sz == 256 else sz
        entries.extend(struct.pack("<BBBBHHII", dim, dim, 0, 0, 1, 32, len(png), offset))
        offset += len(png)
    dest.parent.mkdir(parents=True, exist_ok=True)
    dest.write_bytes(header + bytes(entries) + b"".join(pngs))


def write_android_drawables(res_dir: Path):
    drawable = res_dir / "drawable"
    mipmap = res_dir / "mipmap-anydpi-v26"
    drawable.mkdir(parents=True, exist_ok=True)
    mipmap.mkdir(parents=True, exist_ok=True)

    (drawable / "ic_launcher_background.xml").write_text(
        """<?xml version="1.0" encoding="utf-8"?>
<vector xmlns:android="http://schemas.android.com/apk/res/android"
    android:width="108dp"
    android:height="108dp"
    android:viewportWidth="108"
    android:viewportHeight="108">
    <path android:fillColor="#1C1B20" android:pathData="M0,0h108v108h-108z" />
    <path
        android:fillColor="#00000000"
        android:strokeColor="#2A2830"
        android:strokeWidth="1"
        android:pathData="M54,10 L90,26 L98,62 L82,94 L26,94 L10,62 L18,26 Z" />
</vector>
""",
        encoding="utf-8",
    )

    (drawable / "ic_launcher_foreground.xml").write_text(
        """<?xml version="1.0" encoding="utf-8"?>
<vector xmlns:android="http://schemas.android.com/apk/res/android"
    android:width="108dp"
    android:height="108dp"
    android:viewportWidth="108"
    android:viewportHeight="108">
    <!-- Octagonal Ceramic Monolith Frame -->
    <path
        android:fillColor="#222027"
        android:strokeColor="#6BB39ACB"
        android:strokeWidth="1.6"
        android:pathData="M38,22 L70,22 L86,38 L86,70 L70,86 L38,86 L22,70 L22,38 Z" />
    <!-- Primary Bionic Stem & Branches -->
    <path
        android:strokeColor="#E7E3E8"
        android:strokeWidth="2.4"
        android:strokeLineCap="square"
        android:pathData="M54,77 L54,51 M46,77 L62,77 M54,60 L38,47 L38,37 M54,60 L70,47 L70,37" />
    <!-- Central Sugilite Conduit -->
    <path
        android:strokeColor="#B39ACB"
        android:strokeWidth="2.5"
        android:strokeLineCap="square"
        android:pathData="M54,51 L54,32" />
    <!-- Calibrated Ring -->
    <path
        android:fillColor="#00000000"
        android:strokeColor="#74518F"
        android:strokeWidth="1.5"
        android:pathData="M54,41 A10,10 0 1,1 53.99,41 Z" />
    <!-- Central Sugilite Mineral Diamond -->
    <path
        android:fillColor="#74518F"
        android:strokeColor="#B39ACB"
        android:strokeWidth="1.8"
        android:pathData="M54,44 L61,51 L54,58 L47,51 Z" />
    <!-- Terminal Mineral Nodes -->
    <path android:fillColor="#B39ACB" android:pathData="M54,28.5 A3.5,3.5 0 1,1 53.99,28.5 Z" />
    <path android:fillColor="#E7E3E8" android:pathData="M38,33.5 A3,3 0 1,1 37.99,33.5 Z" />
    <path android:fillColor="#E7E3E8" android:pathData="M70,33.5 A3,3 0 1,1 69.99,33.5 Z" />
    <path android:fillColor="#E7E3E8" android:pathData="M54,49 A2,2 0 1,1 53.99,49 Z" />
</vector>
""",
        encoding="utf-8",
    )

    (drawable / "ic_stat_ais_bloom.xml").write_text(
        """<?xml version="1.0" encoding="utf-8"?>
<vector xmlns:android="http://schemas.android.com/apk/res/android"
    android:width="24dp"
    android:height="24dp"
    android:viewportWidth="24"
    android:viewportHeight="24">
    <path
        android:fillColor="#00000000"
        android:strokeColor="#FFFFFF"
        android:strokeWidth="1.6"
        android:strokeLineCap="square"
        android:pathData="M12,20 L12,5 M9,20 L15,20 M12,14 L6,9.5 L6,6.5 M12,14 L18,9.5 L18,6.5" />
    <path
        android:fillColor="#FFFFFF"
        android:pathData="M12,8.5 L15,11.5 L12,14.5 L9,11.5 Z" />
    <path android:fillColor="#FFFFFF" android:pathData="M12,3.2 A1.5,1.5 0 1,1 11.99,3.2 Z" />
    <path android:fillColor="#FFFFFF" android:pathData="M6,5 A1.3,1.3 0 1,1 5.99,5 Z" />
    <path android:fillColor="#FFFFFF" android:pathData="M18,5 A1.3,1.3 0 1,1 17.99,5 Z" />
</vector>
""",
        encoding="utf-8",
    )

    adaptive_xml = """<?xml version="1.0" encoding="utf-8"?>
<adaptive-icon xmlns:android="http://schemas.android.com/apk/res/android">
    <background android:drawable="@drawable/ic_launcher_background" />
    <foreground android:drawable="@drawable/ic_launcher_foreground" />
    <monochrome android:drawable="@drawable/ic_stat_ais_bloom" />
</adaptive-icon>
"""
    (mipmap / "ic_launcher.xml").write_text(adaptive_xml, encoding="utf-8")
    (mipmap / "ic_launcher_round.xml").write_text(adaptive_xml, encoding="utf-8")


def main():
    tokens = load_tokens()
    symbols = load_symbols()

    desktop_design = ROOT / "desktop-ui" / "src" / "design"
    desktop_design.mkdir(parents=True, exist_ok=True)
    (desktop_design / "tokens.css").write_text(generate_desktop_css(tokens), encoding="utf-8")
    (desktop_design / "symbols.ts").write_text(generate_desktop_symbols_ts(symbols), encoding="utf-8")

    android_theme = ROOT / "android" / "app" / "src" / "main" / "java" / "app" / "ais" / "local" / "companion" / "ui" / "theme"
    android_theme.mkdir(parents=True, exist_ok=True)
    (android_theme / "MineralTokens.kt").write_text(generate_android_tokens_kt(tokens), encoding="utf-8")

    write_windows_ico(ROOT / "windows" / "ais-companion.ico")
    write_android_drawables(ROOT / "android" / "app" / "src" / "main" / "res")
    print("Generated Mineral Bloom design tokens, symbols, Windows .ico, and Android drawables.")


if __name__ == "__main__":
    main()
