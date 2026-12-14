#!/usr/bin/env python3
"""
Потоковая сборка @2x Retina 60 FPS 100% lossless (VP8L) анимированного превью
.github/assets/preview.webp напрямую из @2x скриншотов панели, плюс утилиты
сглаживания тёмных градиентов (float32 + TPDF дизеринг) и ресайза PNG.
"""
import json
import os
import random
import struct
import sys
from PIL import Image, ImageDraw, ImageFilter, _webp

CUR_PATH = [
    (6.4, 2.0),
    (6.4, 18.9),
    (10.4, 15.1),
    (12.9, 20.9),
    (15.7, 19.7),
    (13.2, 13.9),
    (18.6, 13.9),
]
STAGE_FALLBACK_Y = {
    "dashboard-dark": 145,
    "config-dark": 182,
    "proxies-dark": 266,
    "services-dark": 499,
}
COVER_BG_SPOTS = [
    (0.14, 0.12, 0.48, 0.65, 4.0, 23.0, 29.0),
    (0.78, 0.58, 0.59, 0.81, 4.5, 25.0, 31.0),
    (0.42, 0.96, 0.39, 0.56, 7.0, 7.0, 8.0),
]
STUDIO_BG_SPOTS = [
    (0.50, 0.48, 0.54, 0.58, 4.5, 22.5, 28.0),
    (0.16, 0.14, 0.42, 0.50, 2.5, 13.0, 17.0),
]


def build_tpdf_tile(size=64, seed=42, scale=0.85):
    rng = random.Random(seed)
    return [(rng.random() - rng.random()) * scale for _ in range(size * size)]


def sample_radial_spots(sw, sh, spots):
    rp, gp, bp = [], [], []
    for y in range(sh):
        fy = (y + 0.5) / sh
        for x in range(sw):
            fx = (x + 0.5) / sw
            rv, gv, bv = 7.0, 9.0, 12.0
            for cx, cy, rx, ry, dr, dg, db in spots:
                dx = (fx - cx) / rx
                dy = (fy - cy) / ry
                d2 = dx * dx + dy * dy
                if d2 < 1.0:
                    weight = (1.0 - d2) ** 2
                    rv += dr * weight
                    gv += dg * weight
                    bv += db * weight
            rp.append(rv)
            gp.append(gv)
            bp.append(bv)
    return rp, gp, bp


def unpack_float_channel(img_f):
    count = img_f.width * img_f.height
    return struct.unpack(f"<{count}f", img_f.tobytes())


def clamp_byte(val):
    if val < 0:
        return 0
    if val > 255:
        return 255
    return val


def render_dithered_bg(width, height, spots, shadow_f=None):
    sw, sh = max(16, width // 8), max(16, height // 8)
    rp, gp, bp = sample_radial_spots(sw, sh, spots)
    channels = []
    for data in (rp, gp, bp):
        img_f = Image.new("F", (sw, sh))
        img_f.putdata(data)
        upscaled = img_f.resize((width, height), Image.Resampling.BICUBIC)
        channels.append(unpack_float_channel(upscaled))

    sh_vals = unpack_float_channel(shadow_f) if shadow_f is not None else None
    rd, gd, bd = channels
    dither = build_tpdf_tile(64, seed=42, scale=0.85)
    out = bytearray(width * height * 3)
    idx = 0
    for y in range(height):
        row_d = (y & 63) * 64
        row_i = y * width
        for x in range(width):
            pos = row_i + x
            att = 1.0 - sh_vals[pos] if sh_vals is not None else 1.0
            noise = dither[row_d + (x & 63)]
            out[idx] = clamp_byte(int(rd[pos] * att + noise + 0.5))
            out[idx + 1] = clamp_byte(int(gd[pos] * att + noise + 0.5))
            out[idx + 2] = clamp_byte(int(bd[pos] * att + noise + 0.5))
            idx += 3
    return Image.frombytes("RGB", (width, height), bytes(out))


def build_window_shadow_float(width, height, w_panel, h_panel, pad, dsf):
    sw, sh = max(16, width // 4), max(16, height // 4)
    mask = Image.new("L", (sw, sh), 0)
    ox = round(pad / 4)
    oy = round((pad + 6 * dsf) / 4)
    pw = round(w_panel / 4)
    ph = round(h_panel / 4)
    ImageDraw.Draw(mask).rounded_rectangle(
        [ox, oy, ox + pw, oy + ph], radius=max(2, round(14 * dsf / 4)), fill=190
    )
    blurred = mask.filter(ImageFilter.GaussianBlur(max(2.0, 14.0 * dsf / 4.0)))
    scaled = blurred.point(lambda v: v / 255.0, mode="F")
    return scaled.resize((width, height), Image.Resampling.BICUBIC)


def build_studio_frame(w_panel, h_panel, pad, dsf):
    width = w_panel + pad * 2
    height = h_panel + pad * 2
    shadow_f = build_window_shadow_float(width, height, w_panel, h_panel, pad, dsf)
    bg = render_dithered_bg(width, height, STUDIO_BG_SPOTS, shadow_f=shadow_f).convert("RGBA")

    win_mask = Image.new("L", (w_panel, h_panel), 0)
    ImageDraw.Draw(win_mask).rounded_rectangle(
        [0, 0, w_panel - 1, h_panel - 1], radius=12 * dsf, fill=255
    )

    border = Image.new("RGBA", (width, height), (0, 0, 0, 0))
    ImageDraw.Draw(border).rounded_rectangle(
        [pad - dsf, pad - dsf, pad + w_panel + dsf - 1, pad + h_panel + dsf - 1],
        radius=13 * dsf,
        outline=(148, 163, 184, 58),
        width=max(1, dsf),
    )
    return bg, win_mask, border


def build_cursor_sprite(size=52):
    aa, cpad = 4, round(size * 0.24)
    scale = size * aa / 24.0
    box = (size + 2 * cpad) * aa
    pts = [
        ((x + cpad * 24.0 / size) * scale, (y + cpad * 24.0 / size) * scale)
        for x, y in CUR_PATH
    ]
    csh = Image.new("L", (box, box), 0)
    ImageDraw.Draw(csh).polygon([(x, y + 2 * scale) for x, y in pts], fill=125)
    cur = Image.new("RGBA", (box, box), (0, 0, 0, 0))
    cur.paste((0, 0, 0, 255), (0, 0), csh.filter(ImageFilter.GaussianBlur(2.4 * scale)))
    mask = Image.new("L", (box, box), 0)
    ImageDraw.Draw(mask).polygon(pts, fill=255)
    rim = mask.filter(ImageFilter.MaxFilter(2 * max(1, round(1.1 * scale)) + 1))
    cur.paste((255, 255, 255, 255), (0, 0), rim)
    cur.paste((12, 14, 18, 255), (0, 0), mask)
    sprite = cur.resize((box // aa, box // aa), Image.Resampling.LANCZOS)
    return sprite, round(6.4 / 24 * size) + cpad, round(2.0 / 24 * size) + cpad


def render_single_pulse(age, total, dsf):
    t = age / total
    alpha = round(205 * (1 - t))
    if alpha <= 0:
        return None
    aa = 3
    radius = (7 + 23 * (1 - (1 - t) ** 2)) * dsf
    rad_px = round(radius * aa)
    stroke = max(aa, round(2.2 * dsf * aa * (1 - 0.3 * t)))
    dim = 2 * rad_px + 2 * stroke
    ring = Image.new("RGBA", (dim, dim), (0, 0, 0, 0))
    ImageDraw.Draw(ring).ellipse(
        [stroke // 2, stroke // 2, dim - stroke // 2, dim - stroke // 2],
        outline=(41, 194, 240, alpha),
        width=stroke,
    )
    return ring.resize((dim // aa, dim // aa), Image.Resampling.LANCZOS)


def build_pulse_sprites(dsf, total=20):
    return [render_single_pulse(age, total, dsf) for age in range(total)]


def is_active_cyan(rgb):
    r, g, b = rgb[:3]
    return b > 180 and g > 140 and r < 100


def detect_active_y(img, fallback_y, dsf):
    x_start = 244 * dsf
    x_end = min(256 * dsf, img.width)
    ys = [
        y
        for y in range(50 * dsf, max(60 * dsf, img.height - 100 * dsf))
        if any(is_active_cyan(img.getpixel((x, y))) for x in range(x_start, x_end))
    ]
    if ys:
        return round((min(ys) + max(ys)) / 2)
    return fallback_y * dsf


def ease_in_out_cubic(t):
    if t < 0.5:
        return 4 * t * t * t
    return 1 - ((-2 * t + 2) ** 3) / 2


def resolve_stage_source(shots_dir, name):
    src_png = os.path.join(shots_dir, f"{name}.png")
    if os.path.exists(src_png):
        return src_png
    return os.path.join(shots_dir, f"{name}.webp")


def load_nav_coords(shots_dir):
    coords_path = os.path.join(shots_dir, "nav-coords.json")
    if not os.path.exists(coords_path):
        return {}
    with open(coords_path, "r", encoding="utf-8") as fh:
        return json.load(fh)


def load_stages(shots_dir):
    first = Image.open(resolve_stage_source(shots_dir, "dashboard-dark"))
    w_panel, h_panel = first.size
    dsf = 2 if w_panel >= 2000 else 1
    pad = 22 * dsf
    bg, win_mask, border = build_studio_frame(w_panel, h_panel, pad, dsf)
    names = list(STAGE_FALLBACK_Y.keys()) + ["dashboard-light"]
    stages, nav_y = {}, {}
    for name in names:
        src = Image.open(resolve_stage_source(shots_dir, name)).convert("RGBA")
        if src.size != (w_panel, h_panel):
            src = src.resize((w_panel, h_panel), Image.Resampling.LANCZOS)
        if name in STAGE_FALLBACK_Y:
            nav_y[name] = detect_active_y(src, STAGE_FALLBACK_Y[name], dsf)
        frame = bg.copy()
        frame.paste(src, (pad, pad), win_mask)
        stages[name] = Image.alpha_composite(frame, border).convert("RGB")
    return stages, nav_y, (w_panel, h_panel, pad, dsf)


def clamp_box(box, width, height):
    x0 = max(0, box[0])
    y0 = max(0, box[1])
    x1 = min(width, box[2])
    y1 = min(height, box[3])
    return (x0, y0, x1, y1)


class StreamingTimelineEncoder:
    def __init__(self, stages, pad, dsf):
        self.stages = stages
        self.pad = pad
        self.dsf = dsf
        self.size = next(iter(stages.values())).size
        self.cursor, self.tip_dx, self.tip_dy = build_cursor_sprite(26 * dsf)
        self.pulses = build_pulse_sprites(dsf, total=20)
        self.enc = _webp.WebPAnimEncoder(
            self.size, 0, 0, False, 90, 180, False, False
        )
        self.current_stage = None
        self.work = None
        self.timestamp = 0
        self.frame_count = 0
        self.step = 0

    def next_frame_ms(self):
        ms = 16 if self.step % 3 == 2 else 17
        self.step += 1
        return ms

    def ensure_stage(self, stage_name):
        if stage_name != self.current_stage:
            self.current_stage = stage_name
            self.work = self.stages[stage_name].copy()

    def dirty_bounds(self, cx, cy, ring, rx, ry):
        x0, y0 = cx, cy
        x1, y1 = cx + self.cursor.width, cy + self.cursor.height
        if ring is not None:
            x0 = min(x0, rx)
            y0 = min(y0, ry)
            x1 = max(x1, rx + ring.width)
            y1 = max(y1, ry + ring.height)
        return clamp_box((x0, y0, x1, y1), self.size[0], self.size[1])

    def emit_frame(self, stage_name, mx, my, dur_ms, pulse_age=None):
        self.ensure_stage(stage_name)
        px, py = self.pad + round(mx), self.pad + round(my)
        cx, cy = px - self.tip_dx, py - self.tip_dy
        ring = None
        rx, ry = 0, 0
        if pulse_age is not None and 0 <= pulse_age < len(self.pulses):
            ring = self.pulses[pulse_age]
            if ring is not None:
                rx, ry = px - ring.width // 2, py - ring.height // 2

        box = self.dirty_bounds(cx, cy, ring, rx, ry)
        patch = self.work.crop(box)
        if ring is not None:
            self.work.paste(ring, (rx, ry), ring)
        self.work.paste(self.cursor, (cx, cy), self.cursor)
        self.enc.add(self.work.getim(), self.timestamp, True, 75, 100, 2)
        self.work.paste(patch, (box[0], box[1]))
        self.timestamp += dur_ms
        self.frame_count += 1

    def hold(self, stage_name, pos, ms):
        self.emit_frame(stage_name, pos[0], pos[1], ms)

    def glide_click(self, from_stage, to_stage, p0, p1, move_frames=44):
        dx_off = (24 if abs(p1[1] - p0[1]) > 30 * self.dsf else 8) * self.dsf
        dy_off = (12 if abs(p1[0] - p0[0]) > 40 * self.dsf else 0) * self.dsf
        ctrl_x = (p0[0] + p1[0]) / 2 + dx_off
        ctrl_y = (p0[1] + p1[1]) / 2 - dy_off
        for i in range(1, move_frames + 1):
            t = ease_in_out_cubic(i / move_frames)
            u = 1 - t
            x = u * u * p0[0] + 2 * u * t * ctrl_x + t * t * p1[0]
            y = u * u * p0[1] + 2 * u * t * ctrl_y + t * t * p1[1]
            self.emit_frame(from_stage, x, y, self.next_frame_ms())
        for age in range(len(self.pulses)):
            self.emit_frame(to_stage, p1[0], p1[1], self.next_frame_ms(), pulse_age=age)

    def finish(self, out_webp):
        self.enc.add(None, self.timestamp, True, 75, 100, 0)
        data = self.enc.assemble("", "", "")
        if data is None:
            raise OSError("WebPAnimEncoder returned None")
        os.makedirs(os.path.dirname(os.path.abspath(out_webp)), exist_ok=True)
        with open(out_webp, "wb") as fh:
            fh.write(data)
        return len(data)


def resolve_point(coords, key, fallback):
    pt = coords.get(key)
    if isinstance(pt, list) and len(pt) == 2:
        return (round(pt[0]), round(pt[1]))
    return fallback


def encode_timeline(stages, nav_y, geom, coords, out_webp):
    w_panel, h_panel, pad, dsf = geom
    tb = StreamingTimelineEncoder(stages, pad, dsf)
    p_start = (round(w_panel * 0.44), round(h_panel * 0.38))
    p_cfg = resolve_point(coords, "config", (104 * dsf, nav_y["config-dark"]))
    p_prx = resolve_point(coords, "proxies", (104 * dsf, nav_y["proxies-dark"]))
    p_svc = resolve_point(coords, "services", (104 * dsf, nav_y["services-dark"]))
    p_dash = resolve_point(coords, "dashboard", (104 * dsf, nav_y["dashboard-dark"]))
    p_theme = resolve_point(coords, "theme", (96 * dsf, h_panel - 95 * dsf))

    tb.hold("dashboard-dark", p_start, 1100)
    tb.glide_click("dashboard-dark", "config-dark", p_start, p_cfg, 44)
    tb.hold("config-dark", p_cfg, 1050)
    tb.glide_click("config-dark", "proxies-dark", p_cfg, p_prx, 36)
    tb.hold("proxies-dark", p_prx, 1150)
    tb.glide_click("proxies-dark", "services-dark", p_prx, p_svc, 44)
    tb.hold("services-dark", p_svc, 1150)
    tb.glide_click("services-dark", "dashboard-dark", p_svc, p_dash, 46)
    tb.hold("dashboard-dark", p_dash, 750)
    tb.glide_click("dashboard-dark", "dashboard-light", p_dash, p_theme, 44)
    tb.hold("dashboard-light", p_theme, 1100)
    tb.glide_click("dashboard-light", "dashboard-dark", p_theme, p_theme, 14)
    tb.hold("dashboard-dark", p_theme, 550)
    sz = tb.finish(out_webp)
    return tb.frame_count, tb.size, sz


def resize_png_under_limit(src_png, dst_png, width, height, max_bytes=1024 * 1024):
    os.makedirs(os.path.dirname(os.path.abspath(dst_png)), exist_ok=True)
    img = Image.open(src_png).convert("RGB")
    resized = img.resize((width, height), Image.Resampling.LANCZOS)
    resized.save(dst_png, format="PNG", optimize=True, compress_level=9)
    size = os.path.getsize(dst_png)
    if size >= max_bytes:
        quantized = resized.quantize(colors=256, method=Image.Quantize.FASTOCTREE)
        quantized.save(dst_png, format="PNG", optimize=True, compress_level=9)
        size = os.path.getsize(dst_png)
    print(
        f"render-preview-webp: resized PNG {width}x{height} -> {dst_png} ({size / 1024:.1f} KB)"
    )


def render_cover_bg_png(dst_png, width, height):
    os.makedirs(os.path.dirname(os.path.abspath(dst_png)), exist_ok=True)
    bg = render_dithered_bg(width, height, COVER_BG_SPOTS)
    bg.save(dst_png, format="PNG", compress_level=6)


def dispatch_utility_mode(argv):
    if len(argv) >= 2 and argv[1] == "--resize-png":
        if len(argv) != 6:
            sys.exit(
                "Usage: render-preview-webp.py --resize-png <src-png> <dst-png> <width> <height>"
            )
        resize_png_under_limit(argv[2], argv[3], int(argv[4]), int(argv[5]))
        return True
    if len(argv) >= 2 and argv[1] == "--render-dark-bg":
        if len(argv) != 5:
            sys.exit(
                "Usage: render-preview-webp.py --render-dark-bg <dst-png> <width> <height>"
            )
        render_cover_bg_png(argv[2], int(argv[3]), int(argv[4]))
        return True
    return False


def main():
    if dispatch_utility_mode(sys.argv):
        return
    if len(sys.argv) < 3:
        sys.exit("Usage: render-preview-webp.py <shots-dir> <out-webp>")
    shots_dir, out_webp = sys.argv[1], sys.argv[2]
    stages, nav_y, geom = load_stages(shots_dir)
    coords = load_nav_coords(shots_dir)
    n_frames, (w_out, h_out), sz = encode_timeline(stages, nav_y, geom, coords, out_webp)
    print(
        f"render-preview-webp: {n_frames} frames {w_out}x{h_out} (60fps lossless VP8L) -> {out_webp} ({sz / 1024 / 1024:.2f} MB)"
    )


if __name__ == "__main__":
    main()
