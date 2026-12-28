#!/bin/sh
# Regenerate all Obelo desktop packaging binary icon assets from source SVGs.
#
# Inputs (in packaging/assets/):
#   - obelo-icon.svg        -> obelo.ico (Windows multi-resolution icon)
#   - obelo-macos-icon.svg  -> AppIcon.icns (macOS Big Sur+ app icon)
#   - menubar-template.svg  -> MenuBarIconTemplate{,@2x,@3x}.png (macOS status bar)
#
# Prerequisites:
#   - python3 (required; standard library only — packs .ico, validates outputs,
#     and provides a built-in supersampled SVG rasterizer fallback)
#   - SVG rasterizer (optional, auto-detected in order; falls back to python3):
#       rsvg-convert (brew install librsvg / apt install librsvg2-bin)
#       resvg
#       inkscape
#       magick (ImageMagick 7)
#     Override with: OBELO_SVG_RENDERER=rsvg-convert|resvg|inkscape|magick|python
#   - iconutil (macOS built-in, required for native AppIcon.icns generation;
#     on non-macOS hosts falls back to a pure-Python .icns container packer)

set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)

ICON_SVG="$SCRIPT_DIR/obelo-icon.svg"
MACOS_SVG="$SCRIPT_DIR/obelo-macos-icon.svg"
MENUBAR_SVG="$SCRIPT_DIR/menubar-template.svg"

for src in "$ICON_SVG" "$MACOS_SVG" "$MENUBAR_SVG"; do
    if [ ! -f "$src" ]; then
        printf 'error: missing source SVG: %s\n' "$src" >&2
        exit 1
    fi
done

if ! command -v python3 >/dev/null 2>&1; then
    printf 'error: python3 is required to generate packaging icons\n' >&2
    exit 1
fi

# Detect preferred SVG rasterizer unless explicitly overridden.
RENDERER="${OBELO_SVG_RENDERER:-auto}"
if [ "$RENDERER" = "auto" ]; then
    if command -v rsvg-convert >/dev/null 2>&1; then
        RENDERER="rsvg-convert"
    elif command -v resvg >/dev/null 2>&1; then
        RENDERER="resvg"
    elif command -v inkscape >/dev/null 2>&1; then
        RENDERER="inkscape"
    elif command -v magick >/dev/null 2>&1; then
        RENDERER="magick"
    else
        RENDERER="python"
    fi
fi

printf 'Using SVG renderer: %s\n' "$RENDERER"

WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/obelo-icons.XXXXXX")
cleanup() {
    rm -rf "$WORK_DIR"
}
trap cleanup EXIT INT TERM

# Helper Python module for analytical SVG rasterization, PNG normalization,
# Windows .ico packing (DIB for <=128px + PNG for 256px), and Linux .icns fallback.
HELPER_PY="$WORK_DIR/icon_helper.py"
cat <<'PY' > "$HELPER_PY"
import math
import os
import re
import struct
import sys
import xml.etree.ElementTree as ET
import zlib


def parse_hex_color(value):
    s = value.strip()
    if s.startswith("#"):
        s = s[1:]
    if len(s) == 3:
        s = "".join(c * 2 for c in s)
    if len(s) == 6:
        return (int(s[0:2], 16), int(s[2:4], 16), int(s[4:6], 16), 1.0)
    if len(s) == 8:
        return (int(s[0:2], 16), int(s[2:4], 16), int(s[4:6], 16), int(s[6:8], 16) / 255.0)
    raise ValueError(f"Unsupported color: {value!r}")


def parse_percent_or_float(value):
    s = value.strip()
    if s.endswith("%"):
        return float(s[:-1]) / 100.0
    return float(s)


def parse_points(attr):
    nums = [float(x) for x in re.findall(r"[-+]?(?:\d*\.\d+|\d+)(?:[eE][-+]?\d+)?", attr)]
    if len(nums) % 2 != 0 or len(nums) < 6:
        raise ValueError(f"Invalid polygon points: {attr!r}")
    return [(nums[i], nums[i + 1]) for i in range(0, len(nums), 2)]


def parse_svg_path_subpaths(d):
    """Parse SVG path data supporting M, L, A (circular arcs), Z into analytical subpaths."""
    tokens = re.findall(r"[MLAZmlaz]|[-+]?(?:\d*\.\d+|\d+)(?:[eE][-+]?\d+)?", d)
    subpaths = []
    idx = 0
    cx = cy = 0.0
    sx = sy = 0.0
    cmds = []
    cmd = None

    def flush():
        nonlocal cmds
        if not cmds:
            return
        # Detect a closed 2-arc 180-degree circle subpath: M p0 A r r 0 _ _ p1 A r r 0 _ _ p0 Z
        if (
            len(cmds) == 3
            and cmds[0][0] == "M"
            and cmds[1][0] == "A"
            and cmds[2][0] == "A"
            and abs(cmds[1][1] - cmds[1][2]) < 1e-6
            and abs(cmds[2][1] - cmds[2][2]) < 1e-6
            and abs(cmds[1][1] - cmds[2][1]) < 1e-6
        ):
            x0, y0 = cmds[0][1], cmds[0][2]
            x1, y1 = cmds[1][6], cmds[1][7]
            x2, y2 = cmds[2][6], cmds[2][7]
            r = cmds[1][1]
            if math.hypot(x2 - x0, y2 - y0) < 1e-4 and abs(math.hypot(x1 - x0, y1 - y0) - 2.0 * r) < 1e-3:
                subpaths.append(("circle", (x0 + x1) * 0.5, (y0 + y1) * 0.5, r))
                cmds = []
                return
        pts = []
        for item in cmds:
            if item[0] in ("M", "L"):
                pts.append((item[1], item[2]))
            else:
                raise ValueError(f"Unsupported path command in subpath: {item!r}")
        if len(pts) >= 3:
            subpaths.append(("polygon", pts))
        cmds = []

    while idx < len(tokens):
        tok = tokens[idx]
        if tok.isalpha():
            cmd = tok
            idx += 1
            if cmd in ("Z", "z"):
                cx, cy = sx, sy
                flush()
                cmd = None
            continue
        if cmd in ("M", "m"):
            x = float(tokens[idx])
            y = float(tokens[idx + 1])
            idx += 2
            if cmd == "m":
                x += cx
                y += cy
            flush()
            cx, cy = x, y
            sx, sy = x, y
            cmds.append(("M", cx, cy))
            cmd = "L" if cmd == "M" else "l"
        elif cmd in ("L", "l"):
            x = float(tokens[idx])
            y = float(tokens[idx + 1])
            idx += 2
            if cmd == "l":
                x += cx
                y += cy
            cx, cy = x, y
            cmds.append(("L", cx, cy))
        elif cmd in ("A", "a"):
            rx = float(tokens[idx])
            ry = float(tokens[idx + 1])
            rot = float(tokens[idx + 2])
            large = int(float(tokens[idx + 3]))
            sweep = int(float(tokens[idx + 4]))
            x = float(tokens[idx + 5])
            y = float(tokens[idx + 6])
            idx += 7
            if cmd == "a":
                x += cx
                y += cy
            cx, cy = x, y
            cmds.append(("A", rx, ry, rot, large, sweep, cx, cy))
        else:
            raise ValueError(f"Unsupported SVG path command: {cmd!r}")
    flush()
    return subpaths


def point_in_polygon(x, y, pts):
    inside = False
    n = len(pts)
    x1, y1 = pts[-1]
    for i in range(n):
        x2, y2 = pts[i]
        if (y1 > y) != (y2 > y):
            x_int = x1 + (y - y1) * (x2 - x1) / (y2 - y1)
            if x < x_int:
                inside = not inside
        x1, y1 = x2, y2
    return inside


def dist_point_to_segment(px, py, ax, ay, bx, by):
    dx = bx - ax
    dy = by - ay
    denom = dx * dx + dy * dy
    if denom == 0.0:
        return math.hypot(px - ax, py - ay)
    t = ((px - ax) * dx + (py - ay) * dy) / denom
    if t < 0.0:
        t = 0.0
    elif t > 1.0:
        t = 1.0
    return math.hypot(px - (ax + t * dx), py - (ay + t * dy))


def polygon_edge_distance(x, y, pts):
    best = float("inf")
    ax, ay = pts[-1]
    for bx, by in pts:
        d = dist_point_to_segment(x, y, ax, ay, bx, by)
        if d < best:
            best = d
        ax, ay = bx, by
    return best


def eval_radial_gradient(t, stops):
    if t <= stops[0][0]:
        return stops[0][1:]
    if t >= stops[-1][0]:
        return stops[-1][1:]
    for i in range(len(stops) - 1):
        t0, r0, g0, b0, a0 = stops[i]
        t1, r1, g1, b1, a1 = stops[i + 1]
        if t <= t1:
            u = 0.0 if t1 == t0 else (t - t0) / (t1 - t0)
            return (
                r0 + (r1 - r0) * u,
                g0 + (g1 - g0) * u,
                b0 + (b1 - b0) * u,
                a0 + (a1 - a0) * u,
            )
    return stops[-1][1:]


def load_svg_scene(svg_path):
    tree = ET.parse(svg_path)
    root = tree.getroot()
    vb = root.attrib.get("viewBox")
    if not vb:
        raise ValueError(f"SVG {svg_path} missing viewBox")
    vx, vy, vw, vh = [float(x) for x in re.split(r"[\s,]+", vb.strip())]

    gradients = {}
    shapes = []

    def local_name(tag):
        return tag.split("}", 1)[-1]

    for elem in root.iter():
        tag = local_name(elem.tag)
        if tag == "radialGradient":
            gid = elem.attrib.get("id")
            if not gid:
                continue
            stops = []
            for child in elem:
                if local_name(child.tag) == "stop":
                    off = parse_percent_or_float(child.attrib.get("offset", "0"))
                    r, g, b, a = parse_hex_color(child.attrib.get("stop-color", "#000000"))
                    so = float(child.attrib.get("stop-opacity", "1"))
                    stops.append((off, float(r), float(g), float(b), a * so))
            stops.sort(key=lambda s: s[0])
            gradients[gid] = stops

    for elem in root:
        tag = local_name(elem.tag)
        if tag == "defs":
            continue
        fill = elem.attrib.get("fill", "#000000").strip()
        fill_opacity = float(elem.attrib.get("fill-opacity", "1"))
        if fill.startswith("url(#") and fill.endswith(")"):
            gid = fill[5:-1]
            paint = ("radial", gradients[gid], fill_opacity)
        else:
            r, g, b, a = parse_hex_color(fill)
            paint = ("solid", float(r), float(g), float(b), a * fill_opacity)

        if tag == "circle":
            cx = float(elem.attrib["cx"])
            cy = float(elem.attrib["cy"])
            r = float(elem.attrib["r"])
            shapes.append(("circle", cx, cy, r, paint))
        elif tag == "polygon":
            pts = parse_points(elem.attrib["points"])
            xs = [p[0] for p in pts]
            ys = [p[1] for p in pts]
            shapes.append(("polygon", pts, (min(xs), min(ys), max(xs), max(ys)), paint))
        elif tag == "path":
            subpaths = parse_svg_path_subpaths(elem.attrib["d"])
            fill_rule = elem.attrib.get("fill-rule", "nonzero").strip()
            shapes.append(("path", subpaths, fill_rule, paint))

    return (vx, vy, vw, vh), shapes


def eval_sample(x, y, shapes):
    """Evaluate premultiplied sRGB (r*a, g*a, b*a, a) at SVG point (x, y)."""
    cr = cg = cb = ca = 0.0
    for shape in shapes:
        kind = shape[0]
        hit = False
        sr = sg = sb = sa = 0.0
        if kind == "circle":
            _, cx, cy, r, paint = shape
            dx = x - cx
            dy = y - cy
            d2 = dx * dx + dy * dy
            if d2 <= r * r:
                hit = True
                if paint[0] == "solid":
                    _, sr, sg, sb, sa = paint
                else:
                    _, stops, fop = paint
                    t = math.sqrt(d2) / r if r > 0 else 0.0
                    sr, sg, sb, sa = eval_radial_gradient(t, stops)
                    sa *= fop
        elif kind == "polygon":
            _, pts, (minx, miny, maxx, maxy), paint = shape
            if minx <= x <= maxx and miny <= y <= maxy and point_in_polygon(x, y, pts):
                hit = True
                _, sr, sg, sb, sa = paint
        elif kind == "path":
            _, subpaths, fill_rule, paint = shape
            count = 0
            for sp in subpaths:
                if sp[0] == "circle":
                    _, cx, cy, r = sp
                    dx = x - cx
                    dy = y - cy
                    if dx * dx + dy * dy <= r * r:
                        count += 1
                elif sp[0] == "polygon":
                    if point_in_polygon(x, y, sp[1]):
                        count += 1
            if (fill_rule == "evenodd" and (count & 1) == 1) or (fill_rule != "evenodd" and count > 0):
                hit = True
                _, sr, sg, sb, sa = paint

        if hit and sa > 0.0:
            if sa >= 1.0:
                cr, cg, cb, ca = sr, sg, sb, 1.0
            else:
                inv = 1.0 - sa
                cr = sr * sa + cr * inv
                cg = sg * sa + cg * inv
                cb = sb * sa + cb * inv
                ca = sa + ca * inv
    return cr, cg, cb, ca


def is_near_edge(x, y, shapes, margin):
    for shape in shapes:
        kind = shape[0]
        if kind == "circle":
            _, cx, cy, r, paint = shape
            if paint[0] == "radial":
                # Smoothly fading gradient; only check outer boundary if opaque there
                continue
            d = math.hypot(x - cx, y - cy)
            if abs(d - r) <= margin:
                return True
        elif kind == "polygon":
            _, pts, (minx, miny, maxx, maxy), _ = shape
            if (minx - margin) <= x <= (maxx + margin) and (miny - margin) <= y <= (maxy + margin):
                if polygon_edge_distance(x, y, pts) <= margin:
                    return True
        elif kind == "path":
            _, subpaths, _, _ = shape
            for sp in subpaths:
                if sp[0] == "circle":
                    _, cx, cy, r = sp
                    if abs(math.hypot(x - cx, y - cy) - r) <= margin:
                        return True
                elif sp[0] == "polygon":
                    if polygon_edge_distance(x, y, sp[1]) <= margin:
                        return True
    return False


def encode_png_rgba(width, height, rgba_bytes):
    def chunk(tag, data):
        return (
            struct.pack(">I", len(data))
            + tag
            + data
            + struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF)
        )

    stride = width * 4
    raw = bytearray((stride + 1) * height)
    pos = 0
    for y in range(height):
        raw[pos] = 0  # Filter type 0 (None)
        pos += 1
        row_start = y * stride
        raw[pos : pos + stride] = rgba_bytes[row_start : row_start + stride]
        pos += stride

    ihdr = struct.pack(">IIBBBBB", width, height, 8, 6, 0, 0, 0)
    srgb = b"\x00"  # Perceptual rendering intent
    idat = zlib.compress(bytes(raw), 9)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", ihdr)
        + chunk(b"sRGB", srgb)
        + chunk(b"IDAT", idat)
        + chunk(b"IEND", b"")
    )


def render_svg_to_png(svg_path, size, out_path):
    (vx, vy, vw, vh), shapes = load_svg_scene(svg_path)
    sx_step = vw / size
    sy_step = vh / size
    margin = max(sx_step, sy_step) * 1.15
    ss = 16 if size <= 64 else 8
    inv_ss2 = 1.0 / (ss * ss)
    offsets = [(i + 0.5) / ss for i in range(ss)]

    # Fast bounding box for all shapes so outer transparent regions skip quickly
    buf = bytearray(size * size * 4)

    for py in range(size):
        cy_svg = vy + (py + 0.5) * sy_step
        row_off = py * size * 4
        for px in range(size):
            cx_svg = vx + (px + 0.5) * sx_step
            if is_near_edge(cx_svg, cy_svg, shapes, margin):
                ar = ag = ab = aa = 0.0
                base_x = vx + px * sx_step
                base_y = vy + py * sy_step
                for oy in offsets:
                    sy_p = base_y + oy * sy_step
                    for ox in offsets:
                        r, g, b, a = eval_sample(base_x + ox * sx_step, sy_p, shapes)
                        ar += r
                        ag += g
                        ab += b
                        aa += a
                ar *= inv_ss2
                ag *= inv_ss2
                ab *= inv_ss2
                aa *= inv_ss2
            else:
                ar, ag, ab, aa = eval_sample(cx_svg, cy_svg, shapes)

            off = row_off + px * 4
            if aa <= 1e-6:
                continue
            alpha_u8 = int(round(max(0.0, min(1.0, aa)) * 255.0))
            if alpha_u8 == 0:
                continue
            r_u8 = int(round(max(0.0, min(255.0, ar / aa))))
            g_u8 = int(round(max(0.0, min(255.0, ag / aa))))
            b_u8 = int(round(max(0.0, min(255.0, ab / aa))))
            buf[off] = r_u8
            buf[off + 1] = g_u8
            buf[off + 2] = b_u8
            buf[off + 3] = alpha_u8

    with open(out_path, "wb") as f:
        f.write(encode_png_rgba(size, size, bytes(buf)))


def decode_png_rgba(png_bytes):
    """Minimal pure-stdlib PNG decoder for 8-bit non-interlaced RGBA/RGB PNGs."""
    if png_bytes[:8] != b"\x89PNG\r\n\x1a\n":
        raise ValueError("Not a PNG file")
    pos = 8
    width = height = bit_depth = color_type = interlace = None
    idat_chunks = []
    while pos < len(png_bytes):
        length = struct.unpack(">I", png_bytes[pos : pos + 4])[0]
        ctype = png_bytes[pos + 4 : pos + 8]
        data = png_bytes[pos + 8 : pos + 8 + length]
        pos += 12 + length
        if ctype == b"IHDR":
            width, height, bit_depth, color_type, _, _, interlace = struct.unpack(">IIBBBBB", data)
        elif ctype == b"IDAT":
            idat_chunks.append(data)
        elif ctype == b"IEND":
            break
    if bit_depth != 8 or interlace != 0 or color_type not in (2, 6):
        return None
    bpp = 4 if color_type == 6 else 3
    stride = width * bpp
    raw = zlib.decompress(b"".join(idat_chunks))
    out = bytearray(width * height * 4)
    prev = bytearray(stride)
    rpos = 0
    for y in range(height):
        ftype = raw[rpos]
        rpos += 1
        cur = bytearray(raw[rpos : rpos + stride])
        rpos += stride
        if ftype == 1:
            for i in range(bpp, stride):
                cur[i] = (cur[i] + cur[i - bpp]) & 0xFF
        elif ftype == 2:
            for i in range(stride):
                cur[i] = (cur[i] + prev[i]) & 0xFF
        elif ftype == 3:
            for i in range(stride):
                left = cur[i - bpp] if i >= bpp else 0
                cur[i] = (cur[i] + ((left + prev[i]) >> 1)) & 0xFF
        elif ftype == 4:
            for i in range(stride):
                a = cur[i - bpp] if i >= bpp else 0
                b = prev[i]
                c = prev[i - bpp] if i >= bpp else 0
                p = a + b - c
                pa = abs(p - a)
                pb = abs(p - b)
                pc = abs(p - c)
                pr = a if (pa <= pb and pa <= pc) else (b if pb <= pc else c)
                cur[i] = (cur[i] + pr) & 0xFF
        elif ftype != 0:
            raise ValueError(f"Unsupported PNG filter type: {ftype}")
        prev = cur
        if bpp == 4:
            out[y * width * 4 : (y + 1) * width * 4] = cur
        else:
            dst = y * width * 4
            for x in range(width):
                out[dst + x * 4] = cur[x * 3]
                out[dst + x * 4 + 1] = cur[x * 3 + 1]
                out[dst + x * 4 + 2] = cur[x * 3 + 2]
                out[dst + x * 4 + 3] = 255
    return width, height, bytes(out)


def rgba_to_ico_dib(width, height, rgba):
    """Build a 32-bit BGRA BITMAPINFOHEADER + bottom-up XOR bitmap + 1bpp AND mask."""
    and_stride = ((width + 31) // 32) * 4
    xor_bytes = bytearray(width * height * 4)
    and_bytes = bytearray(and_stride * height)

    for y in range(height):
        src_y = height - 1 - y
        src_row = src_y * width * 4
        dst_xor_row = y * width * 4
        dst_and_row = y * and_stride
        for x in range(width):
            r = rgba[src_row + x * 4]
            g = rgba[src_row + x * 4 + 1]
            b = rgba[src_row + x * 4 + 2]
            a = rgba[src_row + x * 4 + 3]
            dst = dst_xor_row + x * 4
            xor_bytes[dst] = b
            xor_bytes[dst + 1] = g
            xor_bytes[dst + 2] = r
            xor_bytes[dst + 3] = a
            if a == 0:
                and_bytes[dst_and_row + (x >> 3)] |= 0x80 >> (x & 7)

    bi_size_image = len(xor_bytes) + len(and_bytes)
    header = struct.pack(
        "<IiiHHIIiiII",
        40,              # biSize
        width,           # biWidth
        height * 2,      # biHeight (XOR + AND)
        1,               # biPlanes
        32,              # biBitCount
        0,               # biCompression (BI_RGB)
        bi_size_image,   # biSizeImage
        0, 0, 0, 0,      # pels/colors
    )
    return header + bytes(xor_bytes) + bytes(and_bytes)


def pack_ico(out_path, png_paths):
    entries = []
    for path in png_paths:
        with open(path, "rb") as f:
            png_data = f.read()
        decoded = decode_png_rgba(png_data)
        if decoded is None:
            raise ValueError(f"Unsupported PNG format for ICO packing: {path}")
        w, h, rgba = decoded
        if w != h:
            raise ValueError(f"ICO frame must be square: {path} ({w}x{h})")
        # Standard Windows compatibility: 32-bit BGRA DIB for <256px, PNG for 256px.
        payload = png_data if w >= 256 else rgba_to_ico_dib(w, h, rgba)
        entries.append((w, h, payload))

    header = struct.pack("<HHH", 0, 1, len(entries))
    offset = 6 + 16 * len(entries)
    dir_bytes = bytearray()
    body_bytes = bytearray()
    for w, h, payload in entries:
        bw = 0 if w >= 256 else w
        bh = 0 if h >= 256 else h
        dir_bytes += struct.pack("<BBBBHHII", bw, bh, 0, 0, 1, 32, len(payload), offset)
        body_bytes += payload
        offset += len(payload)

    with open(out_path, "wb") as f:
        f.write(header + bytes(dir_bytes) + bytes(body_bytes))


def normalize_template_png(png_path):
    """Ensure macOS template PNGs have pure #000000 RGB channels and clean alpha."""
    with open(png_path, "rb") as f:
        png_data = f.read()
    decoded = decode_png_rgba(png_data)
    if decoded is None:
        return
    w, h, rgba = decoded
    clean = bytearray(w * h * 4)
    for i in range(0, len(rgba), 4):
        a = rgba[i + 3]
        if a > 0:
            clean[i] = 0
            clean[i + 1] = 0
            clean[i + 2] = 0
            clean[i + 3] = a
    with open(png_path, "wb") as f:
        f.write(encode_png_rgba(w, h, bytes(clean)))


def pack_icns_fallback(iconset_dir, out_path):
    """Cross-platform fallback .icns packer used when macOS iconutil is unavailable."""
    mapping = [
        ("icp4", "icon_16x16.png"),
        ("ic11", "icon_16x16@2x.png"),
        ("icp5", "icon_32x32.png"),
        ("ic12", "icon_32x32@2x.png"),
        ("ic07", "icon_128x128.png"),
        ("ic13", "icon_128x128@2x.png"),
        ("ic08", "icon_256x256.png"),
        ("ic14", "icon_256x256@2x.png"),
        ("ic09", "icon_512x512.png"),
        ("ic10", "icon_512x512@2x.png"),
    ]
    chunks = bytearray()
    for ostype, filename in mapping:
        with open(os.path.join(iconset_dir, filename), "rb") as f:
            data = f.read()
        chunks += ostype.encode("ascii") + struct.pack(">I", len(data) + 8) + data
    total = 8 + len(chunks)
    with open(out_path, "wb") as f:
        f.write(b"icns" + struct.pack(">I", total) + bytes(chunks))


def main():
    cmd = sys.argv[1]
    if cmd == "render":
        render_svg_to_png(sys.argv[2], int(sys.argv[3]), sys.argv[4])
    elif cmd == "pack-ico":
        pack_ico(sys.argv[2], sys.argv[3:])
    elif cmd == "normalize-template":
        normalize_template_png(sys.argv[2])
    elif cmd == "pack-icns":
        pack_icns_fallback(sys.argv[2], sys.argv[3])
    else:
        raise SystemExit(f"Unknown helper command: {cmd}")


if __name__ == "__main__":
    main()
PY

render_svg() {
    svg="$1"
    size="$2"
    out="$3"
    case "$RENDERER" in
        rsvg-convert)
            rsvg-convert -w "$size" -h "$size" "$svg" -o "$out"
            ;;
        resvg)
            resvg -w "$size" -h "$size" "$svg" "$out"
            ;;
        inkscape)
            inkscape "$svg" --export-type=png --export-width="$size" --export-height="$size" --export-filename="$out" >/dev/null 2>&1
            ;;
        magick)
            magick -background none -density 384 "$svg" -resize "${size}x${size}" PNG32:"$out"
            ;;
        python)
            python3 "$HELPER_PY" render "$svg" "$size" "$out"
            ;;
        *)
            printf 'error: unsupported OBELO_SVG_RENDERER=%s\n' "$RENDERER" >&2
            exit 1
            ;;
    esac
}

# 1. Windows multi-resolution obelo.ico (16, 24, 32, 48, 64, 128, 256)
ICO_DIR="$WORK_DIR/ico"
mkdir -p "$ICO_DIR"
for sz in 16 24 32 48 64 128 256; do
    render_svg "$ICON_SVG" "$sz" "$ICO_DIR/icon_${sz}.png"
done
python3 "$HELPER_PY" pack-ico "$SCRIPT_DIR/obelo.ico" \
    "$ICO_DIR/icon_16.png" \
    "$ICO_DIR/icon_24.png" \
    "$ICO_DIR/icon_32.png" \
    "$ICO_DIR/icon_48.png" \
    "$ICO_DIR/icon_64.png" \
    "$ICO_DIR/icon_128.png" \
    "$ICO_DIR/icon_256.png"
printf 'Generated %s\n' "$SCRIPT_DIR/obelo.ico"

# 2. macOS menu bar template PNGs (18x18, 36x36 @2x, 54x54 @3x)
render_svg "$MENUBAR_SVG" 18 "$SCRIPT_DIR/MenuBarIconTemplate.png"
render_svg "$MENUBAR_SVG" 36 "$SCRIPT_DIR/MenuBarIconTemplate@2x.png"
render_svg "$MENUBAR_SVG" 54 "$SCRIPT_DIR/MenuBarIconTemplate@3x.png"
for tpl in \
    "$SCRIPT_DIR/MenuBarIconTemplate.png" \
    "$SCRIPT_DIR/MenuBarIconTemplate@2x.png" \
    "$SCRIPT_DIR/MenuBarIconTemplate@3x.png"; do
    python3 "$HELPER_PY" normalize-template "$tpl"
    printf 'Generated %s\n' "$tpl"
done

# 3. macOS AppIcon.icns (all 10 standard .iconset resolutions)
ICONSET_DIR="${OBELO_ICONSET_OUT:-$WORK_DIR/AppIcon.iconset}"
mkdir -p "$ICONSET_DIR"
render_svg "$MACOS_SVG" 16   "$ICONSET_DIR/icon_16x16.png"
render_svg "$MACOS_SVG" 32   "$ICONSET_DIR/icon_16x16@2x.png"
cp -f "$ICONSET_DIR/icon_16x16@2x.png" "$ICONSET_DIR/icon_32x32.png"
render_svg "$MACOS_SVG" 64   "$ICONSET_DIR/icon_32x32@2x.png"
render_svg "$MACOS_SVG" 128  "$ICONSET_DIR/icon_128x128.png"
render_svg "$MACOS_SVG" 256  "$ICONSET_DIR/icon_128x128@2x.png"
cp -f "$ICONSET_DIR/icon_128x128@2x.png" "$ICONSET_DIR/icon_256x256.png"
render_svg "$MACOS_SVG" 512  "$ICONSET_DIR/icon_256x256@2x.png"
cp -f "$ICONSET_DIR/icon_256x256@2x.png" "$ICONSET_DIR/icon_512x512.png"
render_svg "$MACOS_SVG" 1024 "$ICONSET_DIR/icon_512x512@2x.png"

if [ "${OBELO_SKIP_ICNS:-0}" = "1" ]; then
    printf 'Staged iconset at %s (OBELO_SKIP_ICNS=1)\n' "$ICONSET_DIR"
elif command -v iconutil >/dev/null 2>&1; then
    iconutil -c icns "$ICONSET_DIR" -o "$SCRIPT_DIR/AppIcon.icns"
    printf 'Generated %s (via iconutil)\n' "$SCRIPT_DIR/AppIcon.icns"
else
    python3 "$HELPER_PY" pack-icns "$ICONSET_DIR" "$SCRIPT_DIR/AppIcon.icns"
    printf 'Generated %s (via python fallback; run on macOS with iconutil for release builds)\n' "$SCRIPT_DIR/AppIcon.icns"
fi
