from __future__ import annotations

import argparse
import base64
import hashlib
import json
import math
from pathlib import Path
import shutil
import struct
import zipfile
import zlib

ROOT = Path(__file__).resolve().parents[1]
SRC_EXTENSIONS = ROOT / "extensions"
EXPECTED_VERSION = "1.3.0"
EXPECTED_FIREFOX_ID = "keepalive@ais-companion.local"
EXPECTED_CHROME_ID = "fcfaijebhjnofkikoamkedmabfmmfgam"
FIREFOX_XPI_NAME = "ais-companion-keepalive.xpi"

# AIS Companion 1.2.0 Material 3 Google Blue palette
COLOR_PRIMARY = (0x0B, 0x57, 0xD0)   # #0b57d0
COLOR_ACCENT = (0x1A, 0x73, 0xE8)    # #1a73e8
COLOR_TONAL = (0xD3, 0xE3, 0xFD)     # #d3e3fd
COLOR_BG_LIGHT = (0xF8, 0xFA, 0xFD)  # #f8fafd

DETERMINISTIC_ZIP_TIME = (2026, 1, 1, 0, 0, 0)
FIREFOX_XPI_ENTRIES = (
    "manifest.json",
    "background.js",
    "popup.html",
    "popup.js",
    "icons/icon.svg",
)
CHROME_COPY_ENTRIES = (
    "background.js",
    "popup.html",
    "popup.js",
    "安装说明.txt",
)
ICON_SIZES = (16, 32, 48, 128)


def derive_chromium_extension_id(pub_key_b64: str) -> str:
    der_bytes = base64.b64decode(pub_key_b64)
    digest_hex = hashlib.sha256(der_bytes).hexdigest()[:32]
    table = str.maketrans("0123456789abcdef", "abcdefghijklmnop")
    return digest_hex.translate(table)


def _png_chunk(tag: bytes, payload: bytes) -> bytes:
    crc = zlib.crc32(tag + payload) & 0xFFFFFFFF
    return struct.pack(">I", len(payload)) + tag + payload + struct.pack(">I", crc)


def _rounded_rect_sdf(nx: float, ny: float, half_extent: float, corner_radius: float) -> float:
    qx = abs(nx) - (half_extent - corner_radius)
    qy = abs(ny) - (half_extent - corner_radius)
    outside = math.hypot(max(qx, 0.0), max(qy, 0.0))
    inside = min(max(qx, qy), 0.0)
    return outside + inside - corner_radius


def _sample_m3_icon_rgba(nx: float, ny: float) -> tuple[float, float, float, float]:
    """Sample normalized coordinates nx, ny in [-1.0, 1.0] using Material 3 Google Blue palette."""
    dist_badge = _rounded_rect_sdf(nx, ny, 0.875, 0.44)
    if dist_badge > 0.0:
        return (0.0, 0.0, 0.0, 0.0)

    # Diagonal gradient from #1a73e8 (top-left) to #0b57d0 (bottom-right)
    grad_t = min(1.0, max(0.0, (nx + ny + 1.75) / 3.5))
    r = COLOR_ACCENT[0] * (1.0 - grad_t) + COLOR_PRIMARY[0] * grad_t
    g = COLOR_ACCENT[1] * (1.0 - grad_t) + COLOR_PRIMARY[1] * grad_t
    b = COLOR_ACCENT[2] * (1.0 - grad_t) + COLOR_PRIMARY[2] * grad_t

    # Tonal circular keepalive ring (#d3e3fd) with upper-left gap
    rad = math.hypot(nx, ny)
    angle = math.atan2(ny, nx)
    in_arc_gap = -2.75 < angle < -2.15
    if not in_arc_gap and abs(rad - 0.59) <= 0.068:
        mix = 0.82
        r = r * (1.0 - mix) + COLOR_TONAL[0] * mix
        g = g * (1.0 - mix) + COLOR_TONAL[1] * mix
        b = b * (1.0 - mix) + COLOR_TONAL[2] * mix

    # Crisp 4-point Gemini/AI sparkle star in #f8fafd
    ax = abs(nx)
    ay = abs(ny)
    star_metric = (ax ** 0.58) + (ay ** 0.58)
    if star_metric <= 0.56:
        r, g, b = float(COLOR_BG_LIGHT[0]), float(COLOR_BG_LIGHT[1]), float(COLOR_BG_LIGHT[2])
    elif math.hypot(nx - 0.37, ny + 0.37) <= 0.075:
        r, g, b = float(COLOR_TONAL[0]), float(COLOR_TONAL[1]), float(COLOR_TONAL[2])

    return (r, g, b, 255.0)


def render_m3_icon_png(size: int) -> bytes:
    grid = 3 if size <= 32 else 2
    inv_sub = 1.0 / grid
    rows = bytearray()

    for py in range(size):
        rows.append(0)  # PNG filter type 0 (None)
        for px in range(size):
            acc_r = acc_g = acc_b = acc_a = 0.0
            for sy in range(grid):
                ny = ((py + (sy + 0.5) * inv_sub) / size) * 2.0 - 1.0
                for sx in range(grid):
                    nx = ((px + (sx + 0.5) * inv_sub) / size) * 2.0 - 1.0
                    sr, sg, sb, sa = _sample_m3_icon_rgba(nx, ny)
                    if sa > 0.0:
                        alpha_w = sa / 255.0
                        acc_r += sr * alpha_w
                        acc_g += sg * alpha_w
                        acc_b += sb * alpha_w
                        acc_a += sa
            samples = float(grid * grid)
            final_a = acc_a / samples
            if final_a <= 0.5:
                rows.extend((0, 0, 0, 0))
            else:
                norm = final_a / 255.0
                out_r = min(255, max(0, round((acc_r / samples) / norm)))
                out_g = min(255, max(0, round((acc_g / samples) / norm)))
                out_b = min(255, max(0, round((acc_b / samples) / norm)))
                out_a = min(255, max(0, round(final_a)))
                rows.extend((out_r, out_g, out_b, out_a))

    ihdr = struct.pack(">IIBBBBB", size, size, 8, 6, 0, 0, 0)
    idat = zlib.compress(bytes(rows), level=9)
    return (
        b"\x89PNG\r\n\x1a\n"
        + _png_chunk(b"IHDR", ihdr)
        + _png_chunk(b"IDAT", idat)
        + _png_chunk(b"IEND", b"")
    )


def verify_source_extensions() -> tuple[dict, dict]:
    ff_dir = SRC_EXTENSIONS / "firefox"
    ce_dir = SRC_EXTENSIONS / "chrome-edge"

    ff_manifest = json.loads((ff_dir / "manifest.json").read_text(encoding="utf-8"))
    ce_manifest = json.loads((ce_dir / "manifest.json").read_text(encoding="utf-8"))

    if ff_manifest.get("version") != EXPECTED_VERSION:
        raise ValueError(f"Firefox manifest version mismatch: {ff_manifest.get('version')!r}")
    if ce_manifest.get("version") != EXPECTED_VERSION:
        raise ValueError(f"Chrome/Edge manifest version mismatch: {ce_manifest.get('version')!r}")

    gecko_id = ff_manifest.get("browser_specific_settings", {}).get("gecko", {}).get("id")
    if gecko_id != EXPECTED_FIREFOX_ID:
        raise ValueError(f"Firefox Gecko ID mismatch: expected {EXPECTED_FIREFOX_ID!r}, got {gecko_id!r}")

    derived_id = derive_chromium_extension_id(str(ce_manifest.get("key", "")))
    if derived_id != EXPECTED_CHROME_ID:
        raise ValueError(f"Chrome/Edge derived ID mismatch: expected {EXPECTED_CHROME_ID!r}, got {derived_id!r}")

    for shared_file in ("background.js", "popup.html", "popup.js"):
        ff_bytes = (ff_dir / shared_file).read_bytes()
        ce_bytes = (ce_dir / shared_file).read_bytes()
        if ff_bytes != ce_bytes:
            raise ValueError(f"Shared extension file {shared_file} differs between firefox and chrome-edge")

    return ff_manifest, ce_manifest


def build_firefox_xpi(ff_src_dir: Path, xpi_dest: Path) -> Path:
    xpi_dest.parent.mkdir(parents=True, exist_ok=True)
    tmp_xpi = xpi_dest.with_suffix(".xpi.tmp")
    try:
        with zipfile.ZipFile(tmp_xpi, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as zf:
            for rel_name in FIREFOX_XPI_ENTRIES:
                src_file = ff_src_dir / rel_name
                if not src_file.is_file():
                    raise FileNotFoundError(f"Missing required Firefox extension file: {src_file}")
                info = zipfile.ZipInfo(rel_name, date_time=DETERMINISTIC_ZIP_TIME)
                info.compress_type = zipfile.ZIP_DEFLATED
                info.create_system = 3
                info.external_attr = 0o100644 << 16
                zf.writestr(info, src_file.read_bytes(), compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)
        tmp_xpi.replace(xpi_dest)
    finally:
        if tmp_xpi.exists():
            tmp_xpi.unlink()
    return xpi_dest


def pack_all(dest_dir: Path | str | None = None) -> dict[str, object]:
    _, ce_manifest = verify_source_extensions()
    ff_src = SRC_EXTENSIONS / "firefox"
    ce_src = SRC_EXTENSIONS / "chrome-edge"

    canonical_xpi = build_firefox_xpi(ff_src, ff_src / FIREFOX_XPI_NAME)
    target_root = Path(dest_dir).resolve() if dest_dir is not None else SRC_EXTENSIONS.resolve()

    if target_root != SRC_EXTENSIONS.resolve():
        # Never recursively delete a caller-provided output path.
        for directory in (target_root, target_root / "firefox", target_root / "chrome-edge"):
            if directory.is_symlink() or getattr(directory, "is_junction", lambda: False)():
                raise ValueError("Refusing linked extension staging directory")
        if target_root.exists() and any(p.is_symlink() or getattr(p, "is_junction", lambda: False)() for p in target_root.rglob("*")):
            raise ValueError("Unexpected link in extension staging directory")
        ff_out = target_root / "firefox"
        ce_out = target_root / "chrome-edge"
        (ff_out / "icons").mkdir(parents=True, exist_ok=True)
        (ce_out / "icons").mkdir(parents=True, exist_ok=True)

        for rel_name in (*FIREFOX_XPI_ENTRIES, "安装说明.txt"):
            shutil.copyfile(ff_src / rel_name, ff_out / rel_name)
        shutil.copyfile(canonical_xpi, ff_out / FIREFOX_XPI_NAME)

        for rel_name in CHROME_COPY_ENTRIES:
            shutil.copyfile(ce_src / rel_name, ce_out / rel_name)

        icon_map: dict[str, str] = {}
        for sz in ICON_SIZES:
            rel_icon = f"icons/icon{sz}.png"
            (ce_out / rel_icon).write_bytes(render_m3_icon_png(sz))
            icon_map[str(sz)] = rel_icon

        staged_ce_manifest = dict(ce_manifest)
        staged_ce_manifest["icons"] = icon_map
        action_cfg = dict(staged_ce_manifest.get("action", {}))
        action_cfg["default_icon"] = icon_map
        staged_ce_manifest["action"] = action_cfg
        (ce_out / "manifest.json").write_text(
            json.dumps(staged_ce_manifest, ensure_ascii=False, indent=2) + "\n",
            encoding="utf-8",
        )

    return {
        "version": EXPECTED_VERSION,
        "firefox_id": EXPECTED_FIREFOX_ID,
        "chrome_extension_id": EXPECTED_CHROME_ID,
        "firefox_xpi": str(canonical_xpi),
        "staged_dir": str(target_root),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Package AIS Companion v1.3.0 browser keepalive extensions.")
    parser.add_argument("--output", type=Path, default=None, help="Optional staging directory for packaged extensions")
    args = parser.parse_args()
    summary = pack_all(args.output)
    print(json.dumps(summary, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
