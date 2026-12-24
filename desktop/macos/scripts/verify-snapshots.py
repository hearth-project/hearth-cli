#!/usr/bin/env python3
"""Deterministic PNG verification gate for Hearth macOS snapshots.

Verifies every expected snapshot exists, is non-empty, has a valid PNG header
and chunk CRCs, decompresses without truncation, meets minimum expected
dimensions, is not a blank/solid-color render, and differentiates light/dark
and online/offline states. Uses only the Python 3 standard library.
"""

from __future__ import annotations

import hashlib
import math
import pathlib
import struct
import sys
import zlib

PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"

# Expected snapshots: (filename, min_width, min_height, min_bytes)
# Dimensions use 1x logical point minimums so both 1x headless CI runners and
# 2x Retina macOS machines pass cleanly.
EXPECTED_SNAPSHOTS: list[tuple[str, int, int, int]] = [
    ("icon.png", 1024, 1024, 10_000),
    ("menu-light.png", 350, 440, 4_000),
    ("menu-dark.png", 350, 440, 4_000),
    ("menu-light-open.png", 350, 500, 4_000),
    ("menu-dark-open.png", 350, 500, 4_000),
    ("menu-light-expired.png", 300, 200, 4_000),
    ("menu-dark-expired.png", 300, 200, 4_000),
    ("menu-light-offline.png", 350, 440, 4_000),
    ("menu-dark-offline.png", 350, 440, 4_000),
    ("native-overview-light.png", 900, 760, 8_000),
    ("native-overview-dark.png", 900, 760, 8_000),
    ("native-overview-offline-light.png", 900, 760, 8_000),
    ("native-overview-offline-dark.png", 900, 760, 8_000),
    ("native-machines-light.png", 900, 760, 8_000),
    ("native-machines-dark.png", 900, 760, 8_000),
    ("native-machines-offline-light.png", 900, 760, 8_000),
    ("native-machines-offline-dark.png", 900, 760, 8_000),
    ("native-machines-offline-empty-light.png", 900, 760, 4_000),
    ("native-machines-offline-empty-dark.png", 900, 760, 4_000),
    ("native-machine-detail-light.png", 900, 1140, 8_000),
    ("native-machine-detail-dark.png", 900, 1140, 8_000),
    ("native-library-light.png", 900, 760, 8_000),
    ("native-library-dark.png", 900, 760, 8_000),
    ("native-teams-light.png", 900, 760, 8_000),
    ("native-teams-dark.png", 900, 760, 8_000),
    ("native-settings-light.png", 900, 760, 8_000),
    ("native-settings-dark.png", 900, 760, 8_000),
    ("sheet-invite-search-light.png", 320, 200, 4_000),
    ("sheet-invite-search-dark.png", 320, 200, 4_000),
    ("sheet-invite-none-light.png", 320, 180, 3_000),
    ("sheet-invite-none-dark.png", 320, 180, 3_000),
    ("sheet-invite-code-new-light.png", 320, 180, 3_000),
    ("sheet-invite-code-new-dark.png", 320, 180, 3_000),
    ("sheet-invite-code-light.png", 320, 200, 4_000),
    ("sheet-invite-code-dark.png", 320, 200, 4_000),
    ("sheet-repo-prefix-light.png", 320, 200, 4_000),
    ("sheet-repo-prefix-dark.png", 320, 200, 4_000),
    ("sheet-share-light.png", 320, 200, 4_000),
    ("sheet-share-dark.png", 320, 200, 4_000),
    ("admin-dashboard-light.png", 900, 760, 8_000),
    ("admin-dashboard-dark.png", 900, 760, 8_000),
    ("admin-users-light.png", 900, 760, 8_000),
    ("admin-users-dark.png", 900, 760, 8_000),
    ("admin-invites-light.png", 900, 760, 8_000),
    ("admin-invites-dark.png", 900, 760, 8_000),
    ("admin-teams-light.png", 900, 760, 8_000),
    ("admin-teams-dark.png", 900, 760, 8_000),
    ("admin-settings-light.png", 900, 760, 8_000),
    ("admin-settings-dark.png", 900, 760, 8_000),
    ("admin-maintenance-light.png", 900, 760, 8_000),
    ("admin-maintenance-dark.png", 900, 760, 8_000),
    ("admin-audit-light.png", 900, 760, 8_000),
    ("admin-audit-dark.png", 900, 760, 8_000),
    ("admin-error-light.png", 900, 760, 4_000),
    ("admin-error-dark.png", 900, 760, 4_000),
]

CHANNELS_BY_COLOR_TYPE = {
    0: 1,  # Grayscale
    2: 3,  # RGB
    3: 1,  # Indexed-color
    4: 2,  # Grayscale + alpha
    6: 4,  # RGBA
}

DISTINCT_PAIRS: list[tuple[str, str, str]] = [
    ("menu-light.png", "menu-dark.png", "light vs dark menu"),
    ("menu-light.png", "menu-light-offline.png", "online vs offline menu (light)"),
    ("menu-dark.png", "menu-dark-offline.png", "online vs offline menu (dark)"),
    ("native-overview-light.png", "native-overview-offline-light.png", "online vs offline overview (light)"),
    ("native-overview-dark.png", "native-overview-offline-dark.png", "online vs offline overview (dark)"),
    ("native-machines-light.png", "native-machines-offline-light.png", "online vs offline machines (light)"),
    ("native-machines-dark.png", "native-machines-offline-dark.png", "online vs offline machines (dark)"),
    ("native-machines-offline-light.png", "native-machines-offline-empty-light.png", "cached vs empty offline machines (light)"),
    ("native-machines-offline-dark.png", "native-machines-offline-empty-dark.png", "cached vs empty offline machines (dark)"),
]

# Menu list snapshots must stay strictly contained within the 356pt popover width
# with intact outer left/right canvas margins (regression guard against long-tag overflow).
MENU_CONTAINMENT_SNAPSHOTS: set[str] = {
    "menu-light.png",
    "menu-dark.png",
    "menu-light-open.png",
    "menu-dark-open.png",
    "menu-light-offline.png",
    "menu-dark-offline.png",
}
STRESS_MENU_SNAPSHOTS: list[str] = [
    "stress-long-tags-light.png",
    "stress-long-tags-dark.png",
    "stress-long-tags-light-open.png",
    "stress-long-tags-dark-open.png",
    "stress-long-tags-light-offline.png",
    "stress-long-tags-dark-offline.png",
]
MENU_LOGICAL_WIDTH = 356
MENU_MARGIN_MAX_CHANNEL_DIFF = 8


def _paeth(a: int, b: int, c: int) -> int:
    p = a + b - c
    pa = abs(p - a)
    pb = abs(p - b)
    pc = abs(p - c)
    if pa <= pb and pa <= pc:
        return a
    if pb <= pc:
        return b
    return c


def _unfilter_scanlines(raw: bytes, width: int, height: int, bpp: int, stride: int, *, full: bool = False) -> list[bytes]:
    """Reconstruct scanlines (sampled up to ~120 rows unless full=True)."""
    rows: list[bytes] = []
    prev = bytearray(stride)
    pos = 0
    step = 1 if full else max(1, height // 120)
    for y in range(height):
        filt = raw[pos]
        pos += 1
        src = raw[pos : pos + stride]
        pos += stride
        cur = bytearray(stride)
        if filt == 0:
            cur[:] = src
        elif filt == 1:
            for i in range(stride):
                left = cur[i - bpp] if i >= bpp else 0
                cur[i] = (src[i] + left) & 0xFF
        elif filt == 2:
            for i in range(stride):
                cur[i] = (src[i] + prev[i]) & 0xFF
        elif filt == 3:
            for i in range(stride):
                left = cur[i - bpp] if i >= bpp else 0
                cur[i] = (src[i] + ((left + prev[i]) >> 1)) & 0xFF
        elif filt == 4:
            for i in range(stride):
                left = cur[i - bpp] if i >= bpp else 0
                up = prev[i]
                up_left = prev[i - bpp] if i >= bpp else 0
                cur[i] = (src[i] + _paeth(left, up, up_left)) & 0xFF
        else:
            raise ValueError(f"unsupported PNG filter type {filt} on row {y}")
        if y % step == 0:
            rows.append(bytes(cur))
        prev = cur
    return rows


def _verify_menu_margins(rows: list[bytes], width: int, height: int, channels: int) -> None:
    if width not in (MENU_LOGICAL_WIDTH, MENU_LOGICAL_WIDTH * 2):
        raise ValueError(
            f"menu popover width {width}px != expected {MENU_LOGICAL_WIDTH}px (1x) or {MENU_LOGICAL_WIDTH * 2}px (2x)"
        )
    if channels < 3:
        return
    scale = width // MENU_LOGICAL_WIDTH
    y_start = 66 * scale
    y_end = height - 50 * scale
    if y_end <= y_start:
        return
    ref_y = 64 * scale
    ref_x = 4 * scale
    ref = rows[ref_y][ref_x * channels : ref_x * channels + 3]

    max_diff_left = 0
    max_diff_right = 0
    for y in range(y_start, y_end, scale):
        row = rows[y]
        for x in range(2 * scale, 7 * scale):
            px = row[x * channels : x * channels + 3]
            d = max(abs(px[0] - ref[0]), abs(px[1] - ref[1]), abs(px[2] - ref[2]))
            if d > max_diff_left:
                max_diff_left = d
        for x in range(width - 7 * scale, width - 2 * scale):
            px = row[x * channels : x * channels + 3]
            d = max(abs(px[0] - ref[0]), abs(px[1] - ref[1]), abs(px[2] - ref[2]))
            if d > max_diff_right:
                max_diff_right = d

    if max_diff_left > MENU_MARGIN_MAX_CHANNEL_DIFF or max_diff_right > MENU_MARGIN_MAX_CHANNEL_DIFF:
        raise ValueError(
            f"menu horizontal overflow/clipping detected in outer 14pt canvas margins "
            f"(max_diff_left={max_diff_left}, max_diff_right={max_diff_right} > {MENU_MARGIN_MAX_CHANNEL_DIFF})"
        )


def verify_png(
    path: pathlib.Path,
    min_w: int,
    min_h: int,
    min_bytes: int,
    *,
    check_menu_containment: bool = False,
) -> tuple[int, int, int, str]:
    if not path.is_file():
        raise ValueError("file is missing")
    data = path.read_bytes()
    size = len(data)
    if size < min_bytes:
        raise ValueError(f"file too small ({size} bytes < {min_bytes} bytes)")
    if not data.startswith(PNG_SIGNATURE):
        raise ValueError("invalid PNG magic header")

    offset = 8
    ihdr: tuple[int, int, int, int, int, int, int] | None = None
    idat_parts: list[bytes] = []
    saw_iend = False
    chunk_index = 0

    while offset < size:
        if offset + 12 > size:
            raise ValueError(f"truncated chunk header at byte {offset}")
        length = struct.unpack(">I", data[offset : offset + 4])[0]
        chunk_type = data[offset + 4 : offset + 8]
        data_start = offset + 8
        data_end = data_start + length
        crc_end = data_end + 4
        if crc_end > size:
            raise ValueError(f"truncated chunk {chunk_type!r} (expected {length} bytes)")
        chunk_data = data[data_start:data_end]
        expected_crc = struct.unpack(">I", data[data_end:crc_end])[0]
        actual_crc = zlib.crc32(chunk_type + chunk_data) & 0xFFFFFFFF
        if actual_crc != expected_crc:
            raise ValueError(f"CRC mismatch in chunk {chunk_type!r}")

        if chunk_index == 0:
            if chunk_type != b"IHDR" or length != 13:
                raise ValueError("first PNG chunk must be 13-byte IHDR")
            ihdr = struct.unpack(">IIBBBBB", chunk_data)
        elif chunk_type == b"IDAT":
            idat_parts.append(chunk_data)
        elif chunk_type == b"IEND":
            if length != 0:
                raise ValueError("IEND chunk must have length 0")
            saw_iend = True
            offset = crc_end
            break

        offset = crc_end
        chunk_index += 1

    if ihdr is None:
        raise ValueError("missing IHDR chunk")
    if not saw_iend:
        raise ValueError("missing IEND chunk (truncated PNG)")
    if offset != size:
        raise ValueError(f"trailing {size - offset} bytes after IEND")
    if not idat_parts:
        raise ValueError("missing IDAT image data")

    width, height, bit_depth, color_type, compression, filter_method, interlace = ihdr
    if compression != 0 or filter_method != 0:
        raise ValueError(f"unexpected PNG compression/filter ({compression}/{filter_method})")
    if width < min_w or height < min_h:
        raise ValueError(f"dimensions {width}x{height} below minimum {min_w}x{min_h}")
    if color_type not in CHANNELS_BY_COLOR_TYPE:
        raise ValueError(f"unsupported PNG color_type {color_type}")
    if interlace not in (0, 1):
        raise ValueError(f"unsupported PNG interlace method {interlace}")

    try:
        raw = zlib.decompress(b"".join(idat_parts))
    except zlib.error as exc:
        raise ValueError(f"corrupt IDAT zlib stream: {exc}") from exc

    channels = CHANNELS_BY_COLOR_TYPE[color_type]
    if interlace == 0:
        stride = math.ceil(width * channels * bit_depth / 8)
        expected_len = height * (1 + stride)
        if len(raw) != expected_len:
            raise ValueError(f"decompressed IDAT length {len(raw)} != expected {expected_len}")

        if bit_depth == 8:
            bpp = channels
            sampled_rows = _unfilter_scanlines(raw, width, height, bpp, stride, full=check_menu_containment)
            distinct_pixels: set[bytes] = set()
            pixel_step = max(1, width // 120)
            row_step = max(1, len(sampled_rows) // 120)
            for row in sampled_rows[::row_step]:
                for x in range(0, width, pixel_step):
                    px = row[x * bpp : (x + 1) * bpp]
                    distinct_pixels.add(px)
                    if len(distinct_pixels) >= 8:
                        break
                if len(distinct_pixels) >= 8:
                    break
            if len(distinct_pixels) < 8:
                raise ValueError(f"render appears blank or nearly solid ({len(distinct_pixels)} distinct sampled pixels)")
            if check_menu_containment:
                _verify_menu_margins(sampled_rows, width, height, channels)

    digest = hashlib.sha256(data).hexdigest()
    return width, height, size, digest


def main(argv: list[str]) -> int:
    if len(argv) >= 3 and argv[1] == "--check-menu":
        errors: list[str] = []
        print(f"Verifying menu horizontal containment on {len(argv) - 2} snapshot(s):")
        for raw_path in argv[2:]:
            path = pathlib.Path(raw_path)
            try:
                w, h, size, digest = verify_png(
                    path,
                    MENU_LOGICAL_WIDTH,
                    440,
                    4_000,
                    check_menu_containment=True,
                )
                print(f"  OK  {path.name:<42} {w:4d}x{h:<4d}  {size:8d} B  sha256:{digest[:12]}")
            except ValueError as exc:
                msg = f"{path}: {exc}"
                errors.append(msg)
                print(f"::error::Menu containment check failed: {msg}", file=sys.stderr)
        if errors:
            print(f"\nFAILED: {len(errors)} menu containment check(s) failed.", file=sys.stderr)
            return 1
        print(f"\nPASSED: all {len(argv) - 2} menu snapshot(s) verified (exact 356pt width, unclipped outer margins).")
        return 0

    if len(argv) != 2:
        print(f"usage: {argv[0]} <snapshot-dir> | --check-menu <menu.png> [...]", file=sys.stderr)
        return 2

    snap_dir = pathlib.Path(argv[1])
    if not snap_dir.is_dir():
        print(f"::error::Snapshot directory does not exist: {snap_dir}", file=sys.stderr)
        return 1

    errors: list[str] = []
    digests: dict[str, str] = {}

    print(f"Verifying {len(EXPECTED_SNAPSHOTS)} expected snapshots in {snap_dir}:")
    for name, min_w, min_h, min_bytes in EXPECTED_SNAPSHOTS:
        path = snap_dir / name
        try:
            w, h, size, digest = verify_png(
                path,
                min_w,
                min_h,
                min_bytes,
                check_menu_containment=(name in MENU_CONTAINMENT_SNAPSHOTS),
            )
            digests[name] = digest
            print(f"  OK  {name:<42} {w:4d}x{h:<4d}  {size:8d} B  sha256:{digest[:12]}")
        except ValueError as exc:
            msg = f"{name}: {exc}"
            errors.append(msg)
            print(f"::error::Snapshot verification failed: {msg}", file=sys.stderr)

    for left, right, label in DISTINCT_PAIRS:
        if left in digests and right in digests and digests[left] == digests[right]:
            msg = f"{label}: {left} and {right} are byte-identical"
            errors.append(msg)
            print(f"::error::Snapshot differentiation failed: {msg}", file=sys.stderr)

    print(f"\nVerifying {len(STRESS_MENU_SNAPSHOTS)} long-tag menu containment snapshots:")
    for name in STRESS_MENU_SNAPSHOTS:
        path = snap_dir / name
        try:
            w, h, size, digest = verify_png(
                path,
                MENU_LOGICAL_WIDTH,
                440,
                4_000,
                check_menu_containment=True,
            )
            print(f"  OK  {name:<42} {w:4d}x{h:<4d}  {size:8d} B  sha256:{digest[:12]}")
        except ValueError as exc:
            msg = f"{name}: {exc}"
            errors.append(msg)
            print(f"::error::Stress snapshot verification failed: {msg}", file=sys.stderr)

    if errors:
        print(f"\nFAILED: {len(errors)} snapshot check(s) failed.", file=sys.stderr)
        return 1

    print(f"\nPASSED: all {len(EXPECTED_SNAPSHOTS)} snapshots + {len(STRESS_MENU_SNAPSHOTS)} long-tag stress snapshots verified (header, CRCs, IDAT, dimensions, non-blank, state diffs, 356pt containment).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
